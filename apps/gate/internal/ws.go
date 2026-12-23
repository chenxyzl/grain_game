package internal

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"grain_game/apps/gate/internal/constant"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/netframe"
	"grain_game/apps/shared/utils"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenxyzl/grain"
	"github.com/gobwas/ws"
	kcp "github.com/xtaci/kcp-go/v5"
	"google.golang.org/protobuf/proto"
)

var _ grain.Actor = (*WebsocketServer)(nil)

type WebsocketServer struct {
	grain.BaseActor
	cache              areaCache
	path               string
	host               string
	port               string
	tlsCert            string
	tlsKey             string
	publicHost         string
	tcpPort            string
	kcpPort            string
	kcpKey             string
	kcpDataShards      int
	kcpParityShards    int
	verifier           TicketVerifier
	revalidator        SessionRevalidator
	leaseCheckInterval time.Duration
	statsLogInterval   time.Duration
	serverID           string
	handshakeTimeout   time.Duration
	allowGuest         atomic.Bool
	directMove         bool
	localHandler       LocalAccountHandler
	localAvatar        LocalAvatarHandler
	started            atomic.Bool
	wsConns            atomic.Int64
	tcpConns           atomic.Int64
	kcpConns           atomic.Int64
	lnMu               sync.Mutex
	server             *http.Server
	tcpLn              net.Listener
	kcpLn              *kcp.Listener
	statsCancel        context.CancelFunc
	sessions           *utils.RWMap[string, io.Closer]
	formalMu           sync.Mutex
	formalConns        map[identity.AccountID]*activeFormalConn
	charSockets        map[identity.CharacterID]*socket
}

type activeFormalConn struct {
	connGen int64
	conn    io.Closer
}

func (wss *WebsocketServer) bindCharSocket(charID identity.CharacterID, sock *socket) {
	if charID <= 0 || sock == nil {
		return
	}
	wss.formalMu.Lock()
	if wss.charSockets == nil {
		wss.charSockets = make(map[identity.CharacterID]*socket)
	}
	wss.charSockets[charID] = sock
	wss.formalMu.Unlock()
}

func (wss *WebsocketServer) unbindCharSocket(charID identity.CharacterID, sock *socket) {
	if charID <= 0 {
		return
	}
	wss.formalMu.Lock()
	if wss.charSockets[charID] == sock {
		delete(wss.charSockets, charID)
	}
	wss.formalMu.Unlock()
}

// DeliverDirectPush sends a server-initiated push (e.g. NewMail 10003 or ChatPush 10063)
// to the recipient character if connected to this Gate.
func (wss *WebsocketServer) DeliverDirectPush(msg *pbi.DirectPush) bool {
	if msg == nil {
		return false
	}
	if msg.RecipientCharId == 0 {
		wss.formalMu.Lock()
		targets := make([]*socket, 0, len(wss.charSockets))
		for _, s := range wss.charSockets {
			targets = append(targets, s)
		}
		wss.formalMu.Unlock()
		for _, s := range targets {
			_ = s.send(&ret.ReplyPack{Sn: 0, RpcId: msg.RpcId, Data: msg.Data})
		}
		return len(targets) > 0
	}
	if msg.RecipientCharId < 0 {
		return false
	}
	wss.formalMu.Lock()
	sock := wss.charSockets[identity.CharacterID(msg.RecipientCharId)]
	wss.formalMu.Unlock()
	if sock == nil {
		return false
	}
	return sock.send(&ret.ReplyPack{Sn: 0, RpcId: msg.RpcId, Data: msg.Data}) == nil
}

func (wss *WebsocketServer) registerFormalConn(accountID identity.AccountID, connGen int64, conn io.Closer) (evicted bool) {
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

func (wss *WebsocketServer) unregisterFormalConn(accountID identity.AccountID, conn io.Closer) {
	wss.formalMu.Lock()
	defer wss.formalMu.Unlock()
	if cur := wss.formalConns[accountID]; cur != nil && cur.conn == conn {
		delete(wss.formalConns, accountID)
	}
}

// KickAccount closes any local formal connection (WS, TCP, or KCP) for accountID with connGen < newConnGen.
// When accountID == 0, all local formal connections are closed (e.g., Ops maintenance kick-all).
func (wss *WebsocketServer) KickAccount(accountID identity.AccountID, newConnGen int64) {
	if accountID == 0 {
		wss.formalMu.Lock()
		all := make([]io.Closer, 0, len(wss.formalConns))
		for id, cur := range wss.formalConns {
			if cur != nil && cur.conn != nil {
				all = append(all, cur.conn)
			}
			delete(wss.formalConns, id)
		}
		wss.formalMu.Unlock()
		for _, c := range all {
			_ = c.Close()
		}
		return
	}
	wss.formalMu.Lock()
	cur := wss.formalConns[accountID]
	var toClose io.Closer
	if cur != nil && (newConnGen <= 0 || cur.connGen < newConnGen) {
		toClose = cur.conn
		delete(wss.formalConns, accountID)
	}
	wss.formalMu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
}

// monitorSessionLease periodically verifies session expiry, Game lease renewal, and Auth revocation.
// Any failure immediately closes the client connection so revoked or banned accounts stop playing.
func (wss *WebsocketServer) monitorSessionLease(ctx context.Context, verified *VerifiedSession, conn io.Closer) {
	interval := wss.leaseCheckInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !verified.ExpiresAt.IsZero() && !time.Now().Before(verified.ExpiresAt) {
				_ = conn.Close()
				return
			}
			if wss.revalidator != nil {
				chkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				err := wss.revalidator.Revalidate(chkCtx, verified)
				cancel()
				if err != nil {
					_ = conn.Close()
					return
				}
			}
			if sys := wss.system(); sys != nil && verified.CharacterID > 0 {
				accRef, err := sys.ClusterRef(common.AccountKind, strconv.FormatInt(int64(verified.AccountID), 10))
				if err != nil {
					_ = conn.Close()
					return
				}
				askCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				rep, err := grain.Ask[*pbi.SessionLeaseReply](askCtx, accRef, &pbi.SessionLeaseRenew{
					AccountId:   int64(verified.AccountID),
					CharacterId: int64(verified.CharacterID),
					SessionId:   string(verified.SessionID),
					ConnGen:     verified.ConnGen,
				})
				cancel()
				if err != nil || rep == nil || !rep.Ok {
					_ = conn.Close()
					return
				}
			}
		}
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
	statsInterval := opts.StatsLogInterval
	if statsInterval <= 0 {
		statsInterval = 30 * time.Second
	}
	srv := &WebsocketServer{
		path:               path,
		host:               host,
		port:               port,
		tlsCert:            opts.TLSCert,
		tlsKey:             opts.TLSKey,
		publicHost:         opts.PublicHost,
		tcpPort:            opts.TCPPort,
		kcpPort:            opts.KCPPort,
		kcpKey:             opts.KCPKey,
		kcpDataShards:      opts.KCPDataShards,
		kcpParityShards:    opts.KCPParityShards,
		verifier:           opts.Verifier,
		revalidator:        opts.Revalidator,
		leaseCheckInterval: opts.LeaseCheckInterval,
		statsLogInterval:   statsInterval,
		serverID:           opts.ServerID,
		handshakeTimeout:   timeout,
		directMove:         opts.DirectMove,
		localHandler:       opts.LocalHandler,
		localAvatar:        opts.LocalAvatar,
		sessions:           utils.NewRWMap[string, io.Closer](),
	}
	srv.allowGuest.Store(opts.AllowGuest)
	return srv
}

// ConnectionStats returns the current active connection counts (total, ws, tcp, kcp).
func (wss *WebsocketServer) ConnectionStats() (total, wsCount, tcpCount, kcpCount int64) {
	wsCount = wss.wsConns.Load()
	tcpCount = wss.tcpConns.Load()
	kcpCount = wss.kcpConns.Load()
	total = wsCount + tcpCount + kcpCount
	return total, wsCount, tcpCount, kcpCount
}

func (wss *WebsocketServer) trackConn(transport string) func() {
	var counter *atomic.Int64
	switch transport {
	case "tcp":
		counter = &wss.tcpConns
	case "kcp":
		counter = &wss.kcpConns
	default:
		counter = &wss.wsConns
	}
	counter.Add(1)
	metrics.Connections.Inc()
	return func() {
		counter.Add(-1)
		metrics.Connections.Dec()
	}
}

// LogConnectionStats logs the total and per-transport active connection counts.
func (wss *WebsocketServer) LogConnectionStats(logger *slog.Logger) {
	if logger == nil {
		return
	}
	total, wsCount, tcpCount, kcpCount := wss.ConnectionStats()
	logger.Info("gate connection stats",
		"total", total,
		"ws", wsCount,
		"tcp", tcpCount,
		"kcp", kcpCount,
	)
}

func (wss *WebsocketServer) advertiseHostPort(bound net.Addr) string {
	host, port, err := net.SplitHostPort(bound.String())
	if err != nil {
		return bound.String()
	}
	if wss.publicHost != "" {
		host = wss.publicHost
	}
	return net.JoinHostPort(host, port)
}

// ServeTCP accepts raw TCP or TCP+TLS connections and runs the unified formal Gate protocol.
func (wss *WebsocketServer) ServeTCP(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) && wss.system() != nil {
				wss.Logger().Error("tcp server closed unexpectedly", "err", err)
			}
			return
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(30 * time.Second)
		}
		pkt := netframe.NewLengthPrefixedConn(conn, "tcp")
		go wss.serveFormalConn(context.Background(), pkt)
	}
}

// ServeKCP accepts KCP/UDP sessions, tunes low-latency turbo parameters, and runs the unified formal Gate protocol.
func (wss *WebsocketServer) ServeKCP(ln *kcp.Listener) {
	for {
		sess, err := ln.AcceptKCP()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) && wss.system() != nil {
				wss.Logger().Error("kcp server closed unexpectedly", "err", err)
			}
			return
		}
		netframe.ConfigureKCP(sess)
		pkt := netframe.NewLengthPrefixedConn(sess, "kcp")
		go wss.serveFormalConn(context.Background(), pkt)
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
	wsScheme := "ws"
	if useTLS {
		wsScheme = "wss"
	}
	epRecord := common.GateEndpointRecord{
		ServerID: wss.serverID,
		WS:       wsScheme + "://" + wss.advertiseHostPort(ln.Addr()) + wss.path,
	}
	if epRecord.ServerID == "" {
		epRecord.ServerID = config.Get().GetApp()
	}

	wss.lnMu.Lock()
	wss.server = s
	wss.lnMu.Unlock()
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
	if wss.tcpPort != "" {
		tcpAddr := net.JoinHostPort(wss.host, wss.tcpPort)
		tcpLn, tcpTLS, err := listenTCP(tcpAddr, wss.tlsCert, wss.tlsKey)
		if err != nil {
			panic(fmt.Errorf("gate tcp listen %q error: %v", tcpAddr, err))
		}
		wss.lnMu.Lock()
		wss.tcpLn = tcpLn
		wss.lnMu.Unlock()
		go wss.ServeTCP(tcpLn)
		tcpScheme := "tcp"
		if tcpTLS {
			tcpScheme = "tls"
		}
		epRecord.TCP = tcpScheme + "://" + wss.advertiseHostPort(tcpLn.Addr())
		wss.Logger().Info("gate tcp server start success", "tcp.addr", tcpLn.Addr(), "tls", tcpTLS)
	}
	if wss.kcpPort != "" {
		kcpAddr := net.JoinHostPort(wss.host, wss.kcpPort)
		kcpLn, err := listenKCP(kcpAddr, wss.kcpKey, wss.kcpDataShards, wss.kcpParityShards)
		if err != nil {
			panic(fmt.Errorf("gate kcp listen %q error: %v", kcpAddr, err))
		}
		wss.lnMu.Lock()
		wss.kcpLn = kcpLn
		wss.lnMu.Unlock()
		go wss.ServeKCP(kcpLn)
		epRecord.KCP = "kcp://" + wss.advertiseHostPort(kcpLn.Addr())
		wss.Logger().Info("gate kcp server start success", "kcp.addr", kcpLn.Addr(), "encrypted", wss.kcpKey != "", "fecData", wss.kcpDataShards, "fecParity", wss.kcpParityShards)
	}
	if rawEP, err := json.Marshal(epRecord); err == nil {
		if err = wss.System().SetNodeExtData(common.GateEndpointsExtKey, string(rawEP)); err != nil {
			panic(errors.Join(err, errors.New("gate server set endpoints ext data fail")))
		}
	}
	statsCtx, statsCancel := context.WithCancel(context.Background())
	wss.lnMu.Lock()
	wss.statsCancel = statsCancel
	wss.lnMu.Unlock()
	go func() {
		ticker := time.NewTicker(wss.statsLogInterval)
		defer ticker.Stop()
		for {
			select {
			case <-statsCtx.Done():
				return
			case <-ticker.C:
				wss.LogConnectionStats(wss.Logger())
			}
		}
	}()
	wss.System().Subscribe(wss.Self(), &pbi.RegionBatch{})
	wss.System().Subscribe(wss.Self(), &pbi.SessionKick{})
	wss.System().Subscribe(wss.Self(), &pbi.DirectPush{})
	wss.System().Subscribe(wss.Self(), &pbi.OpsRuntimeConfig{})
	if _, err := wss.ScheduleRepeated(time.Second, time.Second, &pbi.AreaFlush{}); err != nil {
		panic(err)
	}
	wss.Logger().Info("websocket server start success", "websocket.addr", ln.Addr(), "websocket.wsPath", wss.path, "tls", useTLS, "allowGuest", wss.allowGuest.Load(), "serverId", epRecord.ServerID)
}

func (wss *WebsocketServer) PreStop() {
	wss.System().Unsubscribe(wss.Self(), &pbi.RegionBatch{})
	wss.System().Unsubscribe(wss.Self(), &pbi.SessionKick{})
	wss.System().Unsubscribe(wss.Self(), &pbi.DirectPush{})
	wss.System().Unsubscribe(wss.Self(), &pbi.OpsRuntimeConfig{})
	wss.lnMu.Lock()
	srv := wss.server
	wss.server = nil
	tcpLn := wss.tcpLn
	wss.tcpLn = nil
	kcpLn := wss.kcpLn
	wss.kcpLn = nil
	statsCancel := wss.statsCancel
	wss.statsCancel = nil
	wss.lnMu.Unlock()
	if statsCancel != nil {
		statsCancel()
	}
	if srv != nil {
		_ = srv.Close()
	}
	if tcpLn != nil {
		_ = tcpLn.Close()
	}
	if kcpLn != nil {
		_ = kcpLn.Close()
	}
	for _, conn := range wss.sessions.All() {
		_ = conn.Close()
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
	case *pbi.DirectPush:
		wss.DeliverDirectPush(msg)
	case *pbi.OpsRuntimeConfig:
		if msg != nil && (msg.Target == "" || msg.Target == "all" || msg.Target == "gate") {
			if msg.HasAllowGuest {
				wss.allowGuest.Store(msg.AllowGuest)
				if wss.system() != nil {
					wss.Logger().Warn("ops runtime config updated gate allowGuest", "allowGuest", msg.AllowGuest)
				}
			}
		}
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
		if !wss.allowGuest.Load() {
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
	wss.serveFormalConn(r.Context(), newWSPacketConn(conn))
}

func (wss *WebsocketServer) serveFormalConn(parentCtx context.Context, pkt netframe.PacketConn) {
	defer utils.Recover(func(e any, trace string) {
		if wss.system() != nil {
			wss.Logger().Error("sess closed with error", "transport", pkt.Transport(), "err", e, "trace", trace)
		}
	})
	defer pkt.Close()
	if wss.verifier == nil {
		return
	}
	sock := &socket{pkt: pkt}

	verified, ok := wss.authenticateFirstFrame(parentCtx, pkt, sock)
	if !ok {
		return
	}
	wss.registerFormalConn(verified.AccountID, verified.ConnGen, pkt)
	defer wss.unregisterFormalConn(verified.AccountID, pkt)
	leaseCtx, stopLease := context.WithCancel(parentCtx)
	defer stopLease()
	go wss.monitorSessionLease(leaseCtx, verified, pkt)
	releaseConn := wss.trackConn(pkt.Transport())
	defer releaseConn()

	var sess grain.ActorRef
	if sys := wss.system(); sys != nil {
		var err error
		sess, err = sys.Spawn(func() grain.Actor { return &session{auth: verified, directMove: wss.directMove} }, grain.WithKindName(common.SessionKind))
		if err != nil {
			return
		}
		wss.sessions.Set(sess.ID(), pkt)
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
		wss.unbindCharSocket(verified.CharacterID, sock)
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
		data, err := pkt.ReadPacket(time.Now().Add(30*time.Second), netframe.DefaultMaxPacketBytes)
		if err != nil {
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
				watch, cancel := context.WithCancel(parentCtx)
				done := make(chan struct{})
				go func() { defer close(done); sock.watch(watch, &wss.cache, uid) }()
				stopWatch = func() { cancel(); <-done }
			}
			continue
		}
		if req.RpcId == int32(ret.Rpc_LeaveWorld) {
			stopArea()
			wss.unbindCharSocket(verified.CharacterID, sock)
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
			reply = wss.dispatchLocalFormal(parentCtx, verified, req)
		}
		if req.RpcId == int32(ret.Rpc_SelectCharacter) && reply.Code == 0 && verified.CharacterID > 0 {
			wss.bindCharSocket(verified.CharacterID, sock)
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
	pkt := newWSPacketConn(conn)
	defer pkt.Close()
	sock := &socket{pkt: pkt}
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
	releaseConn := wss.trackConn("ws")
	defer releaseConn()
	wss.sessions.Set(sess.ID(), pkt)
	defer func() { wss.sessions.Delete(sess.ID()); wss.System().Poison(sess) }()
	for {
		data, err := pkt.ReadPacket(time.Now().Add(30*time.Second), netframe.DefaultMaxPacketBytes)
		if err != nil {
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
