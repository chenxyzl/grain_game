package internal

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/chenxyzl/aconn"
	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/utils"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

var (
	errGateAuthUnavailable = errors.New("auth verifier unavailable")
	errGateConnRejected    = errors.New("connection rejected")
)

// formalConnState 维护正式登录连接的握手超时器、已认证会话、租约复核与 AOI 订阅清理句柄。
type formalConnState struct {
	sock        *socket
	verified    *VerifiedSession
	sess        grain.ActorRef
	authed      atomic.Bool
	rejected    bool
	hsTimer     *time.Timer
	stopLease   context.CancelFunc
	stopWatch   func()
	releaseConn func()
}

func (st *formalConnState) stopArea() {
	if st.stopWatch != nil {
		st.stopWatch()
		st.stopWatch = nil
	}
}

type guestConnState struct {
	uid         string
	sock        *socket
	sess        grain.ActorRef
	joined      bool
	stopWatch   func()
	releaseConn func()
}

func (st *guestConnState) stopArea() {
	if st.stopWatch != nil {
		st.stopWatch()
		st.stopWatch = nil
	}
}

// ConnectionHandler 返回供 WS/WSS、TCP+TLS 与 KCP 共用的统一连接生命周期回调。
func (g *GateServer) ConnectionHandler() aconn.Handler {
	return aconn.HandlerFuncs{
		Open:   g.onConnOpen,
		Packet: g.onConnPacket,
		Close:  g.onConnClose,
	}
}

// onConnOpen 在新连接建立时初始化状态：正式连接必须启动握手超时定时器，超时未完成首帧票据认证则强制断连。
func (g *GateServer) onConnOpen(c aconn.Conn) error {
	if gu, ok := c.UserData().(guestUpgrade); ok {
		sys := g.system()
		if sys == nil {
			return errGateAuthUnavailable
		}
		sess, err := sys.Spawn(func() grain.Actor { return &session{player: gu.player} }, grain.WithKindName(common.SessionKind))
		if err != nil {
			return err
		}
		g.sessions.Set(sess.ID(), c)
		c.SetUserData(&guestConnState{
			uid:         gu.uid,
			sock:        &socket{conn: c},
			sess:        sess,
			releaseConn: g.trackConn(c.Transport()),
		})
		return nil
	}
	if g.verifier == nil {
		return errGateAuthUnavailable
	}
	st := &formalConnState{sock: &socket{conn: c}}
	timeout := g.handshakeTimeout
	if timeout <= 0 {
		timeout = defaultHandshakeTimeout
	}
	st.hsTimer = time.AfterFunc(timeout, func() {
		if !st.authed.Load() {
			_ = c.Close()
		}
	})
	c.SetUserData(st)
	return nil
}

func (g *GateServer) onConnPacket(c aconn.Conn, data []byte) (retErr error) {
	defer utils.Recover(func(e any, trace string) {
		if g.system() != nil {
			g.Logger().Error("sess closed with error", "transport", c.Transport(), "err", e, "trace", trace)
		}
		retErr = errGateConnRejected
	})
	switch st := c.UserData().(type) {
	case *guestConnState:
		return g.onGuestPacket(c, st, data)
	case *formalConnState:
		return g.onFormalPacket(c, st, data)
	default:
		return errGateConnRejected
	}
}

func (g *GateServer) onGuestPacket(c aconn.Conn, st *guestConnState, data []byte) error {
	req := &ret.ReqPack{}
	if err := proto.Unmarshal(data, req); err != nil {
		return err
	}
	if req.RpcId == int32(ret.Rpc_WatchArea) {
		opt := new(ret.WatchArea_Request)
		ack := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
		if proto.Unmarshal(req.Data, opt) != nil || (opt.Enabled && !st.joined) {
			ack.Code = 400
		} else {
			st.stopArea()
		}
		if err := st.sock.send(ack); err != nil {
			return err
		}
		if ack.Code == 0 && opt.Enabled {
			uid, _ := strconv.ParseUint(st.uid, 10, 63)
			watch, cancel := context.WithCancel(c.Context())
			done := make(chan struct{})
			go func() { defer close(done); st.sock.watch(watch, &g.cache, uid) }()
			st.stopWatch = func() { cancel(); <-done }
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	reply, err := grain.Ask[*ret.ReplyPack](ctx, st.sess, req)
	cancel()
	if err != nil {
		return err
	}
	if reply.Code == 0 && req.RpcId == int32(ret.Rpc_Move) {
		st.joined = true
	}
	return st.sock.send(reply)
}

func (g *GateServer) onFormalPacket(c aconn.Conn, st *formalConnState, data []byte) error {
	if st.rejected {
		return errGateConnRejected
	}
	if !st.authed.Load() {
		if st.hsTimer != nil {
			st.hsTimer.Stop()
		}
		verified, authed := g.authenticateFirstFrame(c.Context(), string(c.Transport()), data, st.sock)
		if !authed {
			st.rejected = true
			// Allow the single-writer loop (and KCP ARQ 10ms tick) to flush the rejection reply before closing.
			time.AfterFunc(30*time.Millisecond, func() { _ = c.Close() })
			return nil
		}
		st.verified = verified
		st.authed.Store(true)
		g.registerFormalConn(verified.AccountID, verified.ConnGen, c)
		leaseCtx, stopLease := context.WithCancel(c.Context())
		st.stopLease = stopLease
		go g.monitorSessionLease(leaseCtx, verified, c)
		st.releaseConn = g.trackConn(c.Transport())
		if sys := g.system(); sys != nil {
			sess, err := sys.Spawn(func() grain.Actor {
				return &session{auth: verified, directMove: g.directMove}
			}, grain.WithKindName(common.SessionKind))
			if err != nil {
				return err
			}
			st.sess = sess
			g.sessions.Set(sess.ID(), c)
		}
		return nil
	}

	req := &ret.ReqPack{}
	if err := proto.Unmarshal(data, req); err != nil {
		return err
	}
	if req.RpcId == int32(ret.Rpc_AuthHandshake) {
		return st.sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: 400, Msg: "already authenticated"})
	}
	if req.RpcId == int32(ret.Rpc_WatchArea) {
		opt := new(ret.WatchArea_Request)
		ack := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
		if st.verified.CharacterID <= 0 {
			ack.Code = 403
			ack.Msg = "character not selected"
		} else if proto.Unmarshal(req.Data, opt) != nil {
			ack.Code = 400
		} else {
			st.stopArea()
		}
		if err := st.sock.send(ack); err != nil {
			return err
		}
		if ack.Code == 0 && opt.Enabled {
			uid := uint64(st.verified.CharacterID)
			watch, cancel := context.WithCancel(c.Context())
			done := make(chan struct{})
			go func() { defer close(done); st.sock.watch(watch, &g.cache, uid) }()
			st.stopWatch = func() { cancel(); <-done }
		}
		return nil
	}
	if req.RpcId == int32(ret.Rpc_LeaveWorld) {
		st.stopArea()
		g.unbindCharSocket(st.verified.CharacterID, st.sock)
	}
	var (
		reply *ret.ReplyPack
		err   error
	)
	if st.sess != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		reply, err = grain.Ask[*ret.ReplyPack](ctx, st.sess, req)
		cancel()
		if err != nil {
			return err
		}
	} else {
		reply = g.dispatchLocalFormal(c.Context(), st.verified, req)
	}
	if req.RpcId == int32(ret.Rpc_SelectCharacter) && reply.Code == 0 && st.verified.CharacterID > 0 {
		g.bindCharSocket(st.verified.CharacterID, st.sock)
	}
	return st.sock.send(reply)
}

func (g *GateServer) onConnClose(c aconn.Conn, _ error) {
	switch st := c.UserData().(type) {
	case *guestConnState:
		st.stopArea()
		if st.sess != nil {
			g.sessions.Delete(st.sess.ID())
			if sys := g.system(); sys != nil {
				sys.Poison(st.sess)
			}
		}
		if st.releaseConn != nil {
			st.releaseConn()
		}
	case *formalConnState:
		if st.hsTimer != nil {
			st.hsTimer.Stop()
		}
		st.stopArea()
		if st.stopLease != nil {
			st.stopLease()
		}
		if st.verified != nil {
			if st.verified.CharacterID > 0 {
				g.unbindCharSocket(st.verified.CharacterID, st.sock)
				if sys := g.system(); sys != nil {
					if accRef, err := sys.ClusterRef(common.AccountKind, strconv.FormatInt(int64(st.verified.AccountID), 10)); err == nil {
						accRef.Tell(&pbi.SessionDisconnect{
							AccountId:   int64(st.verified.AccountID),
							CharacterId: int64(st.verified.CharacterID),
							SessionId:   string(st.verified.SessionID),
							ConnGen:     st.verified.ConnGen,
						})
					}
				} else if g.localHandler != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					_ = g.localHandler.HandleAccount(ctx, &pbi.AccountRPC{
						AccountId:        int64(st.verified.AccountID),
						SessionId:        string(st.verified.SessionID),
						ConnGen:          st.verified.ConnGen,
						ServerId:         st.verified.ServerID,
						BoundCharacterId: int64(st.verified.CharacterID),
						Req:              &ret.ReqPack{RpcId: int32(ret.Rpc_LeaveWorld)},
					})
					cancel()
				}
				st.verified.CharacterID = 0
			}
			g.unregisterFormalConn(st.verified.AccountID, c)
		}
		if st.sess != nil {
			g.sessions.Delete(st.sess.ID())
			if sys := g.system(); sys != nil {
				sys.Poison(st.sess)
			}
		}
		if st.releaseConn != nil {
			st.releaseConn()
		}
	}
}

func (g *GateServer) dispatchLocalFormal(ctx context.Context, verified *VerifiedSession, req *ret.ReqPack) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	if req.RpcId == int32(ret.Rpc_Heartbeat) {
		if len(req.Data) > 0 {
			reply.Code = 400
		}
		return reply
	}
	if g.localHandler == nil {
		reply.Code = 403
		reply.Msg = "character not selected"
		return reply
	}
	if isAccountRPC(req.RpcId) {
		out := g.localHandler.HandleAccount(ctx, &pbi.AccountRPC{
			AccountId:        int64(verified.AccountID),
			SessionId:        string(verified.SessionID),
			ConnGen:          verified.ConnGen,
			ServerId:         verified.ServerID,
			BoundCharacterId: int64(verified.CharacterID),
			Req:              req,
		})
		if out == nil || out.Reply == nil {
			reply.Code = 503
			return reply
		}
		if out.BoundCharacterId > 0 {
			verified.CharacterID = identity.CharacterID(out.BoundCharacterId)
		} else if out.LeftWorld {
			verified.CharacterID = 0
		}
		return out.Reply
	}
	if verified.CharacterID <= 0 {
		reply.Code = 403
		reply.Msg = "character not selected"
		return reply
	}
	if g.directMove && req.RpcId == int32(ret.Rpc_Move) && g.localAvatar != nil {
		var input ret.Move_Request
		if proto.Unmarshal(req.Data, &input) != nil {
			reply.Code = 400
			return reply
		}
		out, err := g.localAvatar.HandleDirectMove(ctx, &pbi.SceneMove{
			Uid:      uint64(verified.CharacterID),
			Input:    &input,
			Revision: 1,
			SpeedCm:  600,
			ConnGen:  verified.ConnGen,
		})
		if err != nil || out == nil {
			reply.Code = 503
			if err != nil {
				reply.Msg = err.Error()
			}
			return reply
		}
		raw, err := proto.Marshal(out)
		if err != nil {
			reply.Code = 500
			return reply
		}
		reply.Data = raw
		return reply
	}
	return g.localHandler.HandleCharacter(ctx, &pbi.CharacterRPC{
		AccountId:   int64(verified.AccountID),
		CharacterId: int64(verified.CharacterID),
		SessionId:   string(verified.SessionID),
		ConnGen:     verified.ConnGen,
		Req:         req,
	})
}
