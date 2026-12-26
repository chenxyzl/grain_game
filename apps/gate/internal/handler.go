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
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/utils"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

var (
	errGateAuthUnavailable = errors.New("auth verifier unavailable")
	errGateConnRejected    = errors.New("connection rejected")
	errGateOverloaded      = errors.New("gate connection limit reached or draining")
	errGateRateFlood       = errors.New("connection closed due to rate limit flood")
)

const (
	codeRateLimitExceeded = 429
	msgRateLimitExceeded  = "rate limit exceeded"
)

// formalConnState 维护正式登录连接的握手超时器、已认证会话、限流器、租约复核与 AOI 订阅清理句柄。
type formalConnState struct {
	sock      *socket
	verified  *VerifiedSession
	sess      *grain.ActorRef
	limiter   *connRateLimiter
	authed    atomic.Bool
	rejected  bool
	slotHeld  bool
	hsTimer   *time.Timer
	stopLease context.CancelFunc
	stopWatch func()
}

func (st *formalConnState) stopArea() {
	if st.stopWatch != nil {
		st.stopWatch()
		st.stopWatch = nil
	}
}

type guestConnState struct {
	uid       string
	sock      *socket
	sess      *grain.ActorRef
	limiter   *connRateLimiter
	joined    bool
	slotHeld  bool
	stopWatch func()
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
	if !g.acquireConnSlot() {
		return errGateOverloaded
	}
	now := time.Now()
	if gu, ok := c.UserData().(guestUpgrade); ok {
		sys := g.system()
		if sys == nil {
			g.releaseConnSlot()
			return errGateAuthUnavailable
		}
		sess, err := sys.Spawn(func() grain.Actor { return &session{player: gu.player, isDisabled: g.IsRPCDisabled} }, grain.WithKindName(common.SessionKind))
		if err != nil {
			g.releaseConnSlot()
			return err
		}
		c.SetUserData(&guestConnState{
			uid:      gu.uid,
			sock:     &socket{conn: c},
			sess:     sess,
			limiter:  newConnRateLimiter(g.rateLimit, now),
			slotHeld: true,
		})
		metrics.Connections.Inc()
		return nil
	}
	if g.verifier == nil {
		g.releaseConnSlot()
		return errGateAuthUnavailable
	}
	st := &formalConnState{
		sock:     &socket{conn: c},
		limiter:  newConnRateLimiter(g.rateLimit, now),
		slotHeld: true,
	}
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
	metrics.Connections.Inc()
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
	if allowed, kick := st.limiter.Allow(req.RpcId, time.Now()); !allowed {
		metrics.RateLimited.Inc()
		_ = st.sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: codeRateLimitExceeded, Msg: msgRateLimitExceeded})
		if kick {
			return errGateRateFlood
		}
		return nil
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
			go func() {
				defer close(done)
				st.sock.watch(watch, &g.cache, g.interest, g.notifyInterestChanged, uid, g.aoiPolicy, opt.AcceptPacked, opt.AcceptZstd)
			}()
			st.stopWatch = func() { cancel(); <-done }
		}
		return nil
	}
	g.inFlightRPCs.Add(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	reply, err := grain.Ask[*ret.ReplyPack](ctx, st.sess, req)
	cancel()
	g.inFlightRPCs.Add(-1)
	if err != nil {
		return err
	}
	if reply.Code == 0 && req.RpcId == int32(ret.Rpc_Move) {
		st.joined = true
		if uid, err := strconv.ParseUint(st.uid, 10, 63); err == nil && g.interest != nil {
			var mv ret.Move_Reply
			if proto.Unmarshal(reply.Data, &mv) == nil {
				if g.interest.UpdateWatcher(uid, world.Point{X: mv.X, Y: mv.Y}) {
					g.notifyInterestChanged()
				}
			}
		}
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
		sys := g.system()
		if sys == nil {
			return errGateAuthUnavailable
		}
		sess, err := sys.Spawn(func() grain.Actor {
			return &session{auth: verified, directMove: g.directMove, isDisabled: g.IsRPCDisabled}
		}, grain.WithKindName(common.SessionKind))
		if err != nil {
			return err
		}
		st.sess = sess
		g.registerFormalConn(verified.AccountID, verified.ConnGen, c)
		leaseCtx, stopLease := context.WithCancel(c.Context())
		st.stopLease = stopLease
		go g.monitorSessionLease(leaseCtx, verified, c)
		return nil
	}

	req := &ret.ReqPack{}
	if err := proto.Unmarshal(data, req); err != nil {
		return err
	}
	if allowed, kick := st.limiter.Allow(req.RpcId, time.Now()); !allowed {
		metrics.RateLimited.Inc()
		_ = st.sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: codeRateLimitExceeded, Msg: msgRateLimitExceeded})
		if kick {
			if g.system() != nil {
				g.Logger().Warn("gate connection closed due to rate limit flood", "accountId", st.verified.AccountID, "rpcId", req.RpcId)
			}
			return errGateRateFlood
		}
		return nil
	}
	if req.RpcId == int32(ret.Rpc_AuthHandshake) {
		return st.sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: 400, Msg: "already authenticated"})
	}
	if req.RpcId == int32(ret.Rpc_WatchArea) {
		opt := new(ret.WatchArea_Request)
		ack := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
		charID := st.verified.CharacterID()
		if charID <= 0 {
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
			uid := uint64(charID)
			watch, cancel := context.WithCancel(c.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				st.sock.watch(watch, &g.cache, g.interest, g.notifyInterestChanged, uid, g.aoiPolicy, opt.AcceptPacked, opt.AcceptZstd)
			}()
			st.stopWatch = func() { cancel(); <-done }
		}
		return nil
	}
	if req.RpcId == int32(ret.Rpc_LeaveWorld) {
		st.stopArea()
		if charID := st.verified.CharacterID(); charID > 0 {
			if g.interest != nil && g.interest.RemoveWatcher(uint64(charID)) {
				g.notifyInterestChanged()
			}
			g.unbindCharSocket(charID, st.sock)
		}
	}
	g.inFlightRPCs.Add(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	reply, err := grain.Ask[*ret.ReplyPack](ctx, st.sess, req)
	cancel()
	g.inFlightRPCs.Add(-1)
	if err != nil {
		return err
	}
	if req.RpcId == int32(ret.Rpc_Move) && reply.Code == 0 && g.interest != nil {
		if charID := st.verified.CharacterID(); charID > 0 {
			var mv ret.Move_Reply
			if proto.Unmarshal(reply.Data, &mv) == nil {
				if g.interest.UpdateWatcher(uint64(charID), world.Point{X: mv.X, Y: mv.Y}) {
					g.notifyInterestChanged()
				}
			}
		}
	}
	if req.RpcId == int32(ret.Rpc_SelectCharacter) && reply.Code == 0 {
		if charID := st.verified.CharacterID(); charID > 0 {
			g.bindCharSocket(charID, st.sock)
		}
	}
	return st.sock.send(reply)
}

func (g *GateServer) onConnClose(c aconn.Conn, _ error) {
	switch st := c.UserData().(type) {
	case *guestConnState:
		if st.slotHeld {
			g.releaseConnSlot()
			metrics.Connections.Dec()
		}
		st.stopArea()
		if g.interest != nil {
			if uid, err := strconv.ParseUint(st.uid, 10, 63); err == nil && g.interest.RemoveWatcher(uid) {
				g.notifyInterestChanged()
			}
		}
		if st.sess != nil {
			if sys := g.system(); sys != nil {
				sys.Poison(st.sess)
			}
		}
	case *formalConnState:
		if st.slotHeld {
			g.releaseConnSlot()
			metrics.Connections.Dec()
		}
		if st.hsTimer != nil {
			st.hsTimer.Stop()
		}
		st.stopArea()
		if st.stopLease != nil {
			st.stopLease()
		}
		if st.verified != nil {
			if charID := st.verified.CharacterID(); charID > 0 {
				if g.interest != nil && g.interest.RemoveWatcher(uint64(charID)) {
					g.notifyInterestChanged()
				}
				g.unbindCharSocket(charID, st.sock)
				if sys := g.system(); sys != nil {
					if accRef, err := sys.ClusterRef(common.AccountKind, strconv.FormatInt(int64(st.verified.AccountID), 10)); err == nil {
						accRef.Tell(&pbi.SessionDisconnect{
							AccountId:   int64(st.verified.AccountID),
							CharacterId: int64(charID),
							SessionId:   string(st.verified.SessionID),
							ConnGen:     st.verified.ConnGen,
						})
					}
				}
				st.verified.SetCharacterID(0)
			}
			g.unregisterFormalConn(st.verified.AccountID, c)
		}
		if st.sess != nil {
			if sys := g.system(); sys != nil {
				sys.Poison(st.sess)
			}
		}
	}
}
