package internal

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenxyzl/aconn"
	"github.com/chenxyzl/grain"
	"grain_game/apps/gate/internal/constant"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/utils"
	pbi "grain_game/proto/gen/inner"
)

var _ grain.Actor = (*GateServer)(nil)

// GateServer is Gate's Grain Actor managing AOI cache, cluster routing/eviction/push,
// etcd endpoint publication, and a single multi-protocol aconn.Server (WS/WSS + TCP/TLS + KCP).
type GateServer struct {
	grain.BaseActor
	cache              areaCache
	path               string
	host               string
	port               string
	tlsCert            string
	tlsKey             string
	tlsConfig          *tls.Config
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
	transportSrv       atomic.Pointer[aconn.Server]
	statsCancel        atomic.Pointer[context.CancelFunc]
	sessions           *utils.RWMap[string, io.Closer]
	formalMu           sync.Mutex
	formalConns        map[identity.AccountID]*activeFormalConn
	charSockets        map[identity.CharacterID]*socket
}

type activeFormalConn struct {
	connGen int64
	conn    io.Closer
}

func NewGateServer(path, host, port string, opts GateOptions) *GateServer {
	if path == "" {
		path = "/ws"
	}
	timeout := opts.HandshakeTimeout
	if timeout <= 0 {
		timeout = defaultHandshakeTimeout
	}
	statsInterval := opts.StatsLogInterval
	if statsInterval <= 0 {
		statsInterval = 30 * time.Second
	}
	g := &GateServer{
		path:               path,
		host:               host,
		port:               port,
		tlsCert:            opts.TLSCert,
		tlsKey:             opts.TLSKey,
		tlsConfig:          opts.TLSConfig,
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
	g.allowGuest.Store(opts.AllowGuest)
	return g
}

// StartServer starts a single aconn.Server hosting all configured transports (WS/WSS, TCP/TLS, KCP).
// Used by Started() in production and directly by unit tests (no httptest or raw socket boilerplate).
func (g *GateServer) StartServer(ctx context.Context) (*aconn.Server, error) {
	wsAddr := net.JoinHostPort(g.host, g.port)
	wsOpts := []aconn.WSOption{
		aconn.WithWSRoute("/readyz", g.handleReadyz),
		aconn.WithWSUpgradeHook(g.wsUpgradeHook),
	}
	if g.tlsConfig != nil {
		wsOpts = append(wsOpts, aconn.WithWSTLS(g.tlsConfig))
	} else if g.tlsCert != "" && g.tlsKey != "" {
		wsOpts = append(wsOpts, aconn.WithWSTLSFiles(g.tlsCert, g.tlsKey))
	}

	srvOpts := []aconn.ServerOption{
		aconn.WithWS(wsAddr, g.path, wsOpts...),
		aconn.WithMaxPacketSize(aconn.DefaultMaxPacketSize),
		aconn.WithReadTimeout(aconn.DefaultReadTimeout),
		aconn.WithWriteTimeout(aconn.DefaultWriteTimeout),
		aconn.WithSendQueueSize(aconn.DefaultSendQueueSize),
	}
	if g.tcpPort != "" {
		var tcpOpts []aconn.TCPOption
		if g.tlsConfig != nil {
			tcpOpts = append(tcpOpts, aconn.WithTCPTLS(g.tlsConfig))
		} else if g.tlsCert != "" && g.tlsKey != "" {
			tcpOpts = append(tcpOpts, aconn.WithTCPTLSFiles(g.tlsCert, g.tlsKey))
		}
		srvOpts = append(srvOpts, aconn.WithTCP(net.JoinHostPort(g.host, g.tcpPort), tcpOpts...))
	}
	if g.kcpPort != "" {
		srvOpts = append(srvOpts, aconn.WithKCP(
			net.JoinHostPort(g.host, g.kcpPort),
			aconn.WithKCPKey(g.kcpKey),
			aconn.WithKCPFEC(g.kcpDataShards, g.kcpParityShards),
		))
	}

	srv := aconn.NewServer(g.ConnectionHandler(), srvOpts...)
	if err := srv.Start(ctx); err != nil {
		return nil, err
	}
	g.transportSrv.Store(srv)
	return srv, nil
}

func (g *GateServer) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	sys := g.system()
	if sys == nil || !ready(sys.Members()) {
		http.Error(w, "waiting for world", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type guestUpgrade struct {
	uid    string
	player grain.ActorRef
}

func (g *GateServer) wsUpgradeHook(r *http.Request) (any, int, error) {
	// Tickets must never be passed in URL query strings.
	if r.URL.Query().Has("ticket") {
		return nil, http.StatusBadRequest, errors.New("ticket must be sent in WebSocket first frame")
	}
	if rawGuestKey := r.URL.Query().Get(constant.ParamToken); rawGuestKey != "" {
		if !g.allowGuest.Load() {
			return nil, http.StatusUnauthorized, errors.New("guest login disabled")
		}
		id := guestID(rawGuestKey)
		if id == "" {
			return nil, http.StatusUnauthorized, errors.New("guest key required")
		}
		sys := g.system()
		if sys == nil {
			return nil, http.StatusServiceUnavailable, errors.New("game unavailable")
		}
		player, err := sys.ClusterRef(common.PlayerKind, id)
		if err != nil {
			return nil, http.StatusServiceUnavailable, errors.New("game unavailable")
		}
		return guestUpgrade{uid: id, player: player}, 0, nil
	}
	if g.verifier == nil {
		return nil, http.StatusServiceUnavailable, errors.New("auth verifier unavailable")
	}
	return nil, 0, nil
}

func (g *GateServer) bindCharSocket(charID identity.CharacterID, sock *socket) {
	if charID <= 0 || sock == nil {
		return
	}
	g.formalMu.Lock()
	if g.charSockets == nil {
		g.charSockets = make(map[identity.CharacterID]*socket)
	}
	g.charSockets[charID] = sock
	g.formalMu.Unlock()
}

func (g *GateServer) unbindCharSocket(charID identity.CharacterID, sock *socket) {
	if charID <= 0 {
		return
	}
	g.formalMu.Lock()
	if g.charSockets[charID] == sock {
		delete(g.charSockets, charID)
	}
	g.formalMu.Unlock()
}

// DeliverDirectPush sends a server-initiated push (e.g. NewMail 10003 or ChatPush 10063)
// to the recipient character if connected to this Gate.
func (g *GateServer) DeliverDirectPush(msg *pbi.DirectPush) bool {
	if msg == nil {
		return false
	}
	if msg.RecipientCharId == 0 {
		g.formalMu.Lock()
		targets := make([]*socket, 0, len(g.charSockets))
		for _, s := range g.charSockets {
			targets = append(targets, s)
		}
		g.formalMu.Unlock()
		for _, s := range targets {
			_ = s.sendReply(0, msg.RpcId, msg.Data)
		}
		return len(targets) > 0
	}
	if msg.RecipientCharId < 0 {
		return false
	}
	g.formalMu.Lock()
	sock := g.charSockets[identity.CharacterID(msg.RecipientCharId)]
	g.formalMu.Unlock()
	if sock == nil {
		return false
	}
	return sock.sendReply(0, msg.RpcId, msg.Data) == nil
}

func (g *GateServer) registerFormalConn(accountID identity.AccountID, connGen int64, conn io.Closer) (evicted bool) {
	g.formalMu.Lock()
	if g.formalConns == nil {
		g.formalConns = make(map[identity.AccountID]*activeFormalConn)
	}
	prev := g.formalConns[accountID]
	if prev != nil && connGen > 0 && connGen < prev.connGen {
		g.formalMu.Unlock()
		_ = conn.Close()
		return false
	}
	g.formalConns[accountID] = &activeFormalConn{connGen: connGen, conn: conn}
	g.formalMu.Unlock()
	if prev != nil && prev.conn != conn {
		_ = prev.conn.Close()
		evicted = true
	}
	if sys := g.system(); sys != nil && connGen > 0 {
		sys.PublishGlobal(&pbi.SessionKick{
			AccountId:  int64(accountID),
			NewConnGen: connGen,
			Reason:     "superseded",
		})
	}
	return evicted
}

func (g *GateServer) unregisterFormalConn(accountID identity.AccountID, conn io.Closer) {
	g.formalMu.Lock()
	defer g.formalMu.Unlock()
	if cur := g.formalConns[accountID]; cur != nil && cur.conn == conn {
		delete(g.formalConns, accountID)
	}
}

// KickAccount closes any local formal connection (WS, TCP, or KCP) for accountID with connGen < newConnGen.
// When accountID == 0, all local formal connections are closed (e.g., Ops maintenance kick-all).
func (g *GateServer) KickAccount(accountID identity.AccountID, newConnGen int64) {
	if accountID == 0 {
		g.formalMu.Lock()
		all := make([]io.Closer, 0, len(g.formalConns))
		for id, cur := range g.formalConns {
			if cur != nil && cur.conn != nil {
				all = append(all, cur.conn)
			}
			delete(g.formalConns, id)
		}
		g.formalMu.Unlock()
		for _, c := range all {
			_ = c.Close()
		}
		return
	}
	g.formalMu.Lock()
	cur := g.formalConns[accountID]
	var toClose io.Closer
	if cur != nil && (newConnGen <= 0 || cur.connGen < newConnGen) {
		toClose = cur.conn
		delete(g.formalConns, accountID)
	}
	g.formalMu.Unlock()
	if toClose != nil {
		_ = toClose.Close()
	}
}

// monitorSessionLease periodically verifies session expiry, Game lease renewal, and Auth revocation.
func (g *GateServer) monitorSessionLease(ctx context.Context, verified *VerifiedSession, conn io.Closer) {
	interval := g.leaseCheckInterval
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
			if g.revalidator != nil {
				chkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				err := g.revalidator.Revalidate(chkCtx, verified)
				cancel()
				if err != nil {
					_ = conn.Close()
					return
				}
			}
			if sys := g.system(); sys != nil && verified.CharacterID > 0 {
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

func (g *GateServer) system() *grain.System {
	if !g.started.Load() {
		return nil
	}
	return g.System()
}

// ConnectionStats returns the current active authenticated connection counts (total, ws, tcp, kcp).
func (g *GateServer) ConnectionStats() (total, wsCount, tcpCount, kcpCount int64) {
	wsCount = g.wsConns.Load()
	tcpCount = g.tcpConns.Load()
	kcpCount = g.kcpConns.Load()
	total = wsCount + tcpCount + kcpCount
	return total, wsCount, tcpCount, kcpCount
}

func (g *GateServer) trackConn(transport aconn.Transport) func() {
	var counter *atomic.Int64
	switch transport {
	case aconn.TransportTCP:
		counter = &g.tcpConns
	case aconn.TransportKCP:
		counter = &g.kcpConns
	default:
		counter = &g.wsConns
	}
	counter.Add(1)
	metrics.Connections.Inc()
	return func() {
		counter.Add(-1)
		metrics.Connections.Dec()
	}
}

// LogConnectionStats logs the total and per-transport active connection counts.
func (g *GateServer) LogConnectionStats(logger *slog.Logger) {
	if logger == nil {
		return
	}
	total, wsCount, tcpCount, kcpCount := g.ConnectionStats()
	logger.Info("gate connection stats",
		"total", total,
		"ws", wsCount,
		"tcp", tcpCount,
		"kcp", kcpCount,
	)
}

func (g *GateServer) advertiseHostPort(bound net.Addr) string {
	host, port, err := net.SplitHostPort(bound.String())
	if err != nil {
		return bound.String()
	}
	if g.publicHost != "" {
		host = g.publicHost
	}
	return net.JoinHostPort(host, port)
}

func (g *GateServer) Started() {
	g.started.Store(true)
	g.Logger().Info("gate server starting...")
	srv, err := g.StartServer(context.Background())
	if err != nil {
		panic(fmt.Errorf("gate server start failed: %v", err))
	}

	wsAddr := srv.Addr(aconn.TransportWS)
	if err = g.System().SetNodeExtData(config.Get().GetGate().GetWsSubKey(), wsAddr.String()); err != nil {
		_ = srv.Shutdown(context.Background())
		panic(errors.Join(err, errors.New("gate server set node ext data fail")))
	}

	useTLS := g.tlsConfig != nil || (g.tlsCert != "" && g.tlsKey != "")
	wsScheme := "ws"
	if useTLS {
		wsScheme = "wss"
	}
	epRecord := common.GateEndpointRecord{
		ServerID: g.serverID,
		WS:       wsScheme + "://" + g.advertiseHostPort(wsAddr) + g.path,
	}
	if epRecord.ServerID == "" {
		epRecord.ServerID = config.Get().GetApp()
	}
	if tcpBound := srv.Addr(aconn.TransportTCP); tcpBound != nil {
		tcpScheme := "tcp"
		if useTLS {
			tcpScheme = "tls"
		}
		epRecord.TCP = tcpScheme + "://" + g.advertiseHostPort(tcpBound)
		g.Logger().Info("gate tcp listener ready", "tcp.addr", tcpBound, "tls", useTLS)
	}
	if kcpBound := srv.Addr(aconn.TransportKCP); kcpBound != nil {
		epRecord.KCP = "kcp://" + g.advertiseHostPort(kcpBound)
		g.Logger().Info("gate kcp listener ready", "kcp.addr", kcpBound, "encrypted", g.kcpKey != "", "fecData", g.kcpDataShards, "fecParity", g.kcpParityShards)
	}
	if rawEP, err := json.Marshal(epRecord); err == nil {
		if err = g.System().SetNodeExtData(common.GateEndpointsExtKey, string(rawEP)); err != nil {
			panic(errors.Join(err, errors.New("gate server set endpoints ext data fail")))
		}
	}

	statsCtx, statsCancel := context.WithCancel(context.Background())
	g.statsCancel.Store(&statsCancel)
	go func() {
		ticker := time.NewTicker(g.statsLogInterval)
		defer ticker.Stop()
		for {
			select {
			case <-statsCtx.Done():
				return
			case <-ticker.C:
				g.LogConnectionStats(g.Logger())
			}
		}
	}()

	g.System().Subscribe(g.Self(), &pbi.RegionBatch{})
	g.System().Subscribe(g.Self(), &pbi.SessionKick{})
	g.System().Subscribe(g.Self(), &pbi.DirectPush{})
	g.System().Subscribe(g.Self(), &pbi.OpsRuntimeConfig{})
	if _, err := g.ScheduleRepeated(time.Second, time.Second, &pbi.AreaFlush{}); err != nil {
		panic(err)
	}
	g.Logger().Info("gate server started", "ws.addr", wsAddr, "ws.path", g.path, "tls", useTLS, "allowGuest", g.allowGuest.Load(), "serverId", epRecord.ServerID)
}

func (g *GateServer) PreStop() {
	g.System().Unsubscribe(g.Self(), &pbi.RegionBatch{})
	g.System().Unsubscribe(g.Self(), &pbi.SessionKick{})
	g.System().Unsubscribe(g.Self(), &pbi.DirectPush{})
	g.System().Unsubscribe(g.Self(), &pbi.OpsRuntimeConfig{})
	if cancelPtr := g.statsCancel.Swap(nil); cancelPtr != nil {
		(*cancelPtr)()
	}
	if srv := g.transportSrv.Swap(nil); srv != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(shutCtx)
		cancel()
	}
	for _, conn := range g.sessions.All() {
		_ = conn.Close()
	}
}

func (g *GateServer) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.RegionBatch:
		g.cache.accept(msg, time.Now())
	case *pbi.AreaFlush:
		g.cache.expire(time.Now())
	case *pbi.SessionKick:
		g.KickAccount(identity.AccountID(msg.AccountId), msg.NewConnGen)
	case *pbi.DirectPush:
		g.DeliverDirectPush(msg)
	case *pbi.OpsRuntimeConfig:
		if msg != nil && (msg.Target == "" || msg.Target == "all" || msg.Target == "gate") {
			if msg.HasAllowGuest {
				g.allowGuest.Store(msg.AllowGuest)
				if g.system() != nil {
					g.Logger().Warn("ops runtime config updated gate allowGuest", "allowGuest", msg.AllowGuest)
				}
			}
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
