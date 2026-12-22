package internal

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"grain_game/apps/gate/internal/constant"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/utils"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenxyzl/grain"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"google.golang.org/protobuf/proto"
)

var _ grain.Actor = (*WebsocketServer)(nil)

type WebsocketServer struct {
	grain.BaseActor
	cache            areaCache
	path             string
	host             string
	port             string
	tlsCert          string
	tlsKey           string
	verifier         TicketVerifier
	serverID         string
	handshakeTimeout time.Duration
	allowGuest       bool
	directMove       bool
	localHandler     LocalAccountHandler
	localAvatar      LocalAvatarHandler
	started          atomic.Bool
	server           *http.Server
	sessions         *utils.RWMap[string, net.Conn]
	formalMu         sync.Mutex
	formalConns      map[identity.AccountID]*activeFormalConn
}

type activeFormalConn struct {
	connGen int64
	conn    net.Conn
}

func (wss *WebsocketServer) registerFormalConn(accountID identity.AccountID, connGen int64, conn net.Conn) (evicted bool) {
	wss.formalMu.Lock()
	if wss.formalConns == nil {
		wss.formalConns = make(map[identity.AccountID]*activeFormalConn)
	}
	prev := wss.formalConns[accountID]
	if prev != nil && connGen > 0 && connGen < prev.connGen {
		wss.formalMu.Unlock()
		_ = conn.Close()
		return false
	}
	wss.formalConns[accountID] = &activeFormalConn{connGen: connGen, conn: conn}
	wss.formalMu.Unlock()
	if prev != nil && prev.conn != conn {
		_ = prev.conn.Close()
		evicted = true
	}
	if sys := wss.system(); sys != nil && connGen > 0 {
		sys.PublishGlobal(&pbi.SessionKick{
			AccountId:  int64(accountID),
			NewConnGen: connGen,
			Reason:     "superseded",
		})
	}
	return evicted
}

func (wss *WebsocketServer) unregisterFormalConn(accountID identity.AccountID, conn net.Conn) {
	wss.formalMu.Lock()
	defer wss.formalMu.Unlock()
	if cur := wss.formalConns[accountID]; cur != nil && cur.conn == conn {
		delete(wss.formalConns, accountID)
	}
}

// KickAccount closes any local formal connection for accountID with connGen < newConnGen.
func (wss *WebsocketServer) KickAccount(accountID identity.AccountID, newConnGen int64) {
	wss.formalMu.Lock()
	cur := wss.formalConns[accountID]
	var toClose net.Conn
	if cur != nil && (newConnGen <= 0 || cur.connGen < newConnGen) {
		toClose = cur.conn
		delete(wss.formalConns, accountID)
	}
	wss.formalMu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
}

func (wss *WebsocketServer) system() *grain.System {
	if !wss.started.Load() {
		return nil
	}
	return wss.System()
}

func NewWebsocketServer(path, host, port string) *WebsocketServer {
	return NewWebsocketServerWithOptions(path, host, port, WSOptions{AllowGuest: true})
}

func NewWebsocketServerWithOptions(path, host, port string, opts WSOptions) *WebsocketServer {
	timeout := opts.HandshakeTimeout
	if timeout <= 0 {
		timeout = defaultHandshakeTimeout
	}
	return &WebsocketServer{
		path:             path,
		host:             host,
		port:             port,
		tlsCert:          opts.TLSCert,
		tlsKey:           opts.TLSKey,
		verifier:         opts.Verifier,
		serverID:         opts.ServerID,
		handshakeTimeout: timeout,
		allowGuest:       opts.AllowGuest,
		directMove:       opts.DirectMove,
		localHandler:     opts.LocalHandler,
		localAvatar:      opts.LocalAvatar,
		sessions:         utils.NewRWMap[string, net.Conn](),
	}
}

// Handler builds the HTTP/WSS handler for Gate (exposed for direct TLS/WSS testing).
func (wss *WebsocketServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		sys := wss.system()
		if sys == nil || !ready(sys.Members()) {
			http.Error(w, "waiting for world", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc(wss.path, wss.helpersHighLevelHandler)
	return mux
}

func (wss *WebsocketServer) Started() {
	wss.started.Store(true)
	wss.Logger().Info("websocket server start...")
	addr := net.JoinHostPort(wss.host, wss.port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		panic(fmt.Errorf("websocket server listen %q error: %v", addr, err))
	}

	if err = wss.System().SetNodeExtData(config.Get().GetGate().GetWsSubKey(), ln.Addr().String()); err != nil {
		_ = ln.Close()
		panic(errors.Join(err, errors.New("websocket server set node ext data fail")))
	}

	s := &http.Server{Handler: wss.Handler(), ReadHeaderTimeout: 5 * time.Second}
	useTLS := wss.tlsCert != "" && wss.tlsKey != ""
	if useTLS {
		s.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	wss.server = s
	go func() {
		var serveErr error
		if useTLS {
			serveErr = s.ServeTLS(ln, wss.tlsCert, wss.tlsKey)
		} else {
			serveErr = s.Serve(ln)
		}
		if serveErr != nil {
			if !errors.Is(serveErr, http.ErrServerClosed) {
				wss.Logger().Error("websocket server closed unexpectedly", "err", serveErr)
			} else {
				wss.Logger().Info("websocket server closed")
			}
		}
	}()
	wss.System().Subscribe(wss.Self(), &pbi.RegionBatch{})
	wss.System().Subscribe(wss.Self(), &pbi.SessionKick{})
	if _, err := wss.ScheduleRepeated(time.Second, time.Second, &pbi.AreaFlush{}); err != nil {
		panic(err)
	}
	wss.Logger().Info("websocket server start success", "websocket.addr", ln.Addr(), "websocket.wsPath", wss.path, "tls", useTLS, "allowGuest", wss.allowGuest)
}

func (wss *WebsocketServer) PreStop() {
	wss.System().Unsubscribe(wss.Self(), &pbi.RegionBatch{})
	wss.System().Unsubscribe(wss.Self(), &pbi.SessionKick{})
	if wss.server != nil {
		_ = wss.server.Close()
		wss.server = nil
		for _, conn := range wss.sessions.All() {
			_ = conn.Close()
		}
	}
}

func (wss *WebsocketServer) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.RegionBatch:
		wss.cache.accept(msg, time.Now())
	case *pbi.AreaFlush:
		wss.cache.expire(time.Now())
	case *pbi.SessionKick:
		wss.KickAccount(identity.AccountID(msg.AccountId), msg.NewConnGen)
	default:

	}
}

func (wss *WebsocketServer) helpersHighLevelHandler(w http.ResponseWriter, r *http.Request) {
	defer utils.Recover(func(e any, trace string) {
		if wss.system() != nil {
			wss.Logger().Error("sess closed with error", "err", e, "trace", trace)
		}
	})
	// Tickets must never be passed in URL query strings.
	if r.URL.Query().Has("ticket") {
		http.Error(w, "ticket must be sent in WebSocket first frame", http.StatusBadRequest)
		return
	}

	rawGuestKey := r.URL.Query().Get(constant.ParamToken)
	if rawGuestKey != "" {
		if !wss.allowGuest {
			http.Error(w, "guest login disabled", http.StatusUnauthorized)
			return
		}
		wss.handleGuestConnection(w, r, rawGuestKey)
		return
	}

	// Formal WSS first-frame ticket authentication.
	if wss.verifier == nil {
		http.Error(w, "auth verifier unavailable", http.StatusServiceUnavailable)
		return
	}
	conn, _, _, err := ws.UpgradeHTTP(r, w)
	if err != nil {
		return
	}
	defer conn.Close()
	sock := &socket{Conn: conn}

	verified, ok := wss.authenticateFirstFrame(r.Context(), conn, sock)
	if !ok {
		return
	}
	wss.registerFormalConn(verified.AccountID, verified.ConnGen, conn)
	defer wss.unregisterFormalConn(verified.AccountID, conn)
	metrics.Connections.Inc()
	defer metrics.Connections.Dec()

	var sess grain.ActorRef
	if sys := wss.system(); sys != nil {
		sess, err = sys.Spawn(func() grain.Actor { return &session{auth: verified, directMove: wss.directMove} }, grain.WithKindName(common.SessionKind))
		if err != nil {
			return
		}
		wss.sessions.Set(sess.ID(), conn)
		defer func() { wss.sessions.Delete(sess.ID()); sys.Poison(sess) }()
	}

	var stopWatch func()
	stopArea := func() {
		if stopWatch != nil {
			stopWatch()
			stopWatch = nil
		}
	}
	defer stopArea()

	leaveOnExit := func() {
		if verified.CharacterID <= 0 {
			return
		}
		if sys := wss.system(); sys != nil {
			if accRef, err := sys.ClusterRef(common.AccountKind, strconv.FormatInt(int64(verified.AccountID), 10)); err == nil {
				accRef.Tell(&pbi.SessionDisconnect{
					AccountId:   int64(verified.AccountID),
					CharacterId: int64(verified.CharacterID),
					SessionId:   string(verified.SessionID),
					ConnGen:     verified.ConnGen,
				})
			}
		} else if wss.localHandler != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = wss.localHandler.HandleAccount(ctx, &pbi.AccountRPC{
				AccountId:        int64(verified.AccountID),
				SessionId:        string(verified.SessionID),
				ConnGen:          verified.ConnGen,
				ServerId:         verified.ServerID,
				BoundCharacterId: int64(verified.CharacterID),
				Req:              &ret.ReqPack{RpcId: int32(ret.Rpc_LeaveWorld)},
			})
			cancel()
		}
		verified.CharacterID = 0
	}
	defer leaveOnExit()

	for {
		if conn.SetReadDeadline(time.Now().Add(30*time.Second)) != nil {
			return
		}
		data, op, err := wsutil.ReadClientData(struct {
			io.Reader
			io.Writer
		}{io.LimitReader(conn, 65537), sock})
		if err != nil || op != ws.OpBinary || len(data) > 65536 {
			return
		}
		req := &ret.ReqPack{}
		if proto.Unmarshal(data, req) != nil {
			return
		}
		if req.RpcId == int32(ret.Rpc_AuthHandshake) {
			if sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: 400, Msg: "already authenticated"}) != nil {
				return
			}
			continue
		}
		if req.RpcId == int32(ret.Rpc_WatchArea) {
			opt := new(ret.WatchArea_Request)
			ack := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
			if verified.CharacterID <= 0 {
				ack.Code = 403
				ack.Msg = "character not selected"
			} else if proto.Unmarshal(req.Data, opt) != nil {
				ack.Code = 400
			} else {
				stopArea()
			}
			if sock.send(ack) != nil {
				return
			}
			if ack.Code == 0 && opt.Enabled {
				uid := uint64(verified.CharacterID)
				watch, cancel := context.WithCancel(r.Context())
				done := make(chan struct{})
				go func() { defer close(done); sock.watch(watch, &wss.cache, uid) }()
				stopWatch = func() { cancel(); <-done }
			}
			continue
		}
		if req.RpcId == int32(ret.Rpc_LeaveWorld) {
			stopArea()
		}
		var reply *ret.ReplyPack
		if sess != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			reply, err = grain.Ask[*ret.ReplyPack](ctx, sess, req)
			cancel()
			if err != nil {
				return
			}
		} else {
			reply = wss.dispatchLocalFormal(r.Context(), verified, req)
		}
		if sock.send(reply) != nil {
			return
		}
	}
}

func (wss *WebsocketServer) dispatchLocalFormal(ctx context.Context, verified *VerifiedSession, req *ret.ReqPack) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	if req.RpcId == int32(ret.Rpc_Heartbeat) {
		if len(req.Data) > 0 {
			reply.Code = 400
		}
		return reply
	}
	if wss.localHandler == nil {
		reply.Code = 403
		reply.Msg = "character not selected"
		return reply
	}
	if isAccountRPC(req.RpcId) {
		out := wss.localHandler.HandleAccount(ctx, &pbi.AccountRPC{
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
	if wss.directMove && req.RpcId == int32(ret.Rpc_Move) && wss.localAvatar != nil {
		var input ret.Move_Request
		if proto.Unmarshal(req.Data, &input) != nil {
			reply.Code = 400
			return reply
		}
		out, err := wss.localAvatar.HandleDirectMove(ctx, &pbi.SceneMove{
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
	return wss.localHandler.HandleCharacter(ctx, &pbi.CharacterRPC{
		AccountId:   int64(verified.AccountID),
		CharacterId: int64(verified.CharacterID),
		SessionId:   string(verified.SessionID),
		ConnGen:     verified.ConnGen,
		Req:         req,
	})
}

func (wss *WebsocketServer) handleGuestConnection(w http.ResponseWriter, r *http.Request, rawGuestKey string) {
	id := guestID(rawGuestKey)
	if id == "" {
		http.Error(w, "guest key required", http.StatusUnauthorized)
		return
	}
	sys := wss.system()
	if sys == nil {
		http.Error(w, "game unavailable", http.StatusServiceUnavailable)
		return
	}
	player, err := sys.ClusterRef(common.PlayerKind, id)
	if err != nil {
		http.Error(w, "game unavailable", http.StatusServiceUnavailable)
		return
	}
	conn, _, _, err := ws.UpgradeHTTP(r, w)
	if err != nil {
		return
	}
	defer conn.Close()
	sock := &socket{Conn: conn}
	var stop func()
	defer func() {
		if stop != nil {
			stop()
		}
	}()
	joined := false
	sess, err := wss.System().Spawn(func() grain.Actor { return &session{player: player} }, grain.WithKindName(common.SessionKind))
	if err != nil {
		return
	}
	metrics.Connections.Inc()
	defer metrics.Connections.Dec()
	wss.sessions.Set(sess.ID(), conn)
	defer func() { wss.sessions.Delete(sess.ID()); wss.System().Poison(sess) }()
	for {
		if conn.SetReadDeadline(time.Now().Add(30*time.Second)) != nil {
			return
		}
		data, op, err := wsutil.ReadClientData(struct {
			io.Reader
			io.Writer
		}{io.LimitReader(conn, 65537), sock})
		if err != nil || op != ws.OpBinary || len(data) > 65536 {
			return
		}
		req := &ret.ReqPack{}
		if proto.Unmarshal(data, req) != nil {
			return
		}
		if req.RpcId == int32(ret.Rpc_WatchArea) {
			opt := new(ret.WatchArea_Request)
			ack := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
			if proto.Unmarshal(req.Data, opt) != nil || opt.Enabled && !joined {
				ack.Code = 400
			} else if stop != nil {
				stop()
				stop = nil
			}
			if sock.send(ack) != nil {
				return
			}
			if ack.Code == 0 && opt.Enabled {
				uid, _ := strconv.ParseUint(id, 10, 63)
				watch, cancel := context.WithCancel(r.Context())
				done := make(chan struct{})
				go func() { defer close(done); sock.watch(watch, &wss.cache, uid) }()
				stop = func() { cancel(); <-done }
			}
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		reply, err := grain.Ask[*ret.ReplyPack](ctx, sess, req)
		cancel()
		if err != nil {
			return
		}
		if reply.Code == 0 && req.RpcId == int32(ret.Rpc_Move) {
			joined = true
		}
		if sock.send(reply) != nil {
			return
		}
	}
}

func ready(nodes []grain.NodeInfo) bool {
	for _, kind := range []string{common.PlayerKind, common.AvatarKind, common.EastKind, common.WestKind} {
		if !slices.ContainsFunc(nodes, func(n grain.NodeInfo) bool { return slices.Contains(n.Kinds, kind) }) {
			return false
		}
	}
	return true
}
