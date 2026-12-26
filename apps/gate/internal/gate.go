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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenxyzl/aconn"
	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/gate/internal/constant"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/security"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	defaultGateDrainTimeout = 10 * time.Second
	drainPollInterval       = 20 * time.Millisecond
	drainNoticeChannel      = "system"
	drainNoticeText         = "server draining for maintenance, please reconnect"
	// KCPMigrateProbeSessionID is the deterministic session ID registered on Gate's KCP migration
	// listener when kcpKey is configured, enabling Robot/ops Wi-Fi<->5G migration health probes.
	KCPMigrateProbeSessionID uint64 = 0x677261696E6D6967
	kcpMigrateBufSize               = 4096
	kcpMigrateAckPrefix             = "mig-ok:"
)

var _ grain.Actor = (*GateServer)(nil)

// GateServer 是网关核心 Grain Actor，统一托管：
// 1. 单个多协议 aconn.Server（同时承载 WebSocket/WSS、TCP+TLS、KCP/UDP+AES-256，零底层写锁）；
// 2. 跨协议在线连接登记、同账号顶号踢旧与 DirectPush 实时下行推送；
// 3. 来自 World 的 AOI 区域批次缓存（areaCache）以及 etcd 端点注册与定时连接统计。
type GateServer struct {
	grain.BaseActor
	cache              areaCache
	interest           *regionInterestTracker
	aoiPolicy          AOIPolicy
	lastInterestSync   time.Time
	lastInterestVer    uint64
	path               string
	host               string
	port               string
	tlsCert            string
	tlsKey             string
	tlsConfig          *tls.Config
	publicHost         string
	tcpPort            string
	kcpPort            string
	kcpMigratePort     string
	kcpKey             string
	kcpDataShards      int
	kcpParityShards    int
	verifier           TicketVerifier
	leaseCheckInterval time.Duration
	statsLogInterval   time.Duration
	serverID           string
	handshakeTimeout   time.Duration
	drainTimeout       time.Duration
	maxConnections     int64
	rateLimit          RateLimitPolicy
	allowGuest         atomic.Bool
	directMove         bool
	started            atomic.Bool
	draining           atomic.Bool
	activeConns        atomic.Int64
	inFlightRPCs       atomic.Int64
	disabledRPCs       atomic.Pointer[map[int32]struct{}]
	transportSrv       atomic.Pointer[aconn.Server]
	tlsCancel          context.CancelFunc
	lastStatsLog       time.Time
	formalMu           sync.Mutex
	formalConns        map[identity.AccountID]*activeFormalConn
	charSockets        map[identity.CharacterID]*socket
	kcpMigrator        atomic.Pointer[security.MigratingPacketConn]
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
	drainTimeout := opts.DrainTimeout
	if drainTimeout <= 0 {
		drainTimeout = defaultGateDrainTimeout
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
		kcpMigratePort:     opts.KCPMigratePort,
		kcpKey:             opts.KCPKey,
		kcpDataShards:      opts.KCPDataShards,
		kcpParityShards:    opts.KCPParityShards,
		verifier:           opts.Verifier,
		leaseCheckInterval: opts.LeaseCheckInterval,
		statsLogInterval:   statsInterval,
		serverID:           opts.ServerID,
		handshakeTimeout:   timeout,
		drainTimeout:       drainTimeout,
		maxConnections:     int64(opts.MaxConnections),
		rateLimit:          opts.RateLimit,
		directMove:         opts.DirectMove,
		aoiPolicy:          opts.AOI.normalized(),
		interest:           newRegionInterestTracker(opts.ServerID),
	}
	g.allowGuest.Store(opts.AllowGuest)
	return g
}

// StartServer 启动单个统一的 aconn.Server 同时承载 WS/WSS（含 /readyz）、TCP+TLS 与 KCP 协议接入。
func (g *GateServer) StartServer(ctx context.Context) (*aconn.Server, error) {
	tlsCfg := g.tlsConfig
	if tlsCfg == nil && g.tlsCert != "" && g.tlsKey != "" {
		var logger *slog.Logger
		if g.started.Load() {
			logger = g.Logger()
		}
		loadedTLS, stopTLS, err := security.StartServerTLS(g.tlsCert, g.tlsKey, security.DefaultCertReloadInterval, logger)
		if err != nil {
			return nil, err
		}
		g.tlsCancel = stopTLS
		tlsCfg = loadedTLS
	}

	wsAddr := net.JoinHostPort(g.host, g.port)
	wsOpts := []aconn.WSOption{
		aconn.WithWSRoute("/readyz", g.handleReadyz),
		aconn.WithWSUpgradeHook(g.wsUpgradeHook),
	}
	if tlsCfg != nil {
		wsOpts = append(wsOpts, aconn.WithWSTLS(tlsCfg))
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
		if tlsCfg != nil {
			tcpOpts = append(tcpOpts, aconn.WithTCPTLS(tlsCfg))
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
	if g.kcpMigratePort != "" {
		if err := g.startKCPMigrationListener(); err != nil {
			_ = srv.Shutdown(context.Background())
			return nil, err
		}
	}
	return srv, nil
}

// startKCPMigrationListener opens Gate's dedicated QUIC-style SessionID+HMAC UDP migration listener
// so mobile clients switching Wi-Fi <-> 5G seamlessly migrate peer addresses with zero reconnect.
func (g *GateServer) startKCPMigrationListener() error {
	rawConn, err := net.ListenPacket("udp", net.JoinHostPort(g.host, g.kcpMigratePort))
	if err != nil {
		return fmt.Errorf("gate kcp migration listen failed: %w", err)
	}
	mig := g.AttachKCPMigrator(rawConn)
	if g.kcpKey != "" {
		mig.RegisterSession(KCPMigrateProbeSessionID, []byte(g.kcpKey))
	}
	go func() {
		buf := make([]byte, kcpMigrateBufSize)
		for {
			n, vaddr, rErr := mig.ReadFrom(buf)
			if rErr != nil {
				return
			}
			reply := make([]byte, 0, len(kcpMigrateAckPrefix)+n)
			reply = append(reply, kcpMigrateAckPrefix...)
			reply = append(reply, buf[:n]...)
			_, _ = mig.WriteTo(reply, vaddr)
		}
	}()
	if g.started.Load() {
		g.Logger().Info("gate kcp migration listener ready", "addr", rawConn.LocalAddr().String())
	}
	return nil
}

func (g *GateServer) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	if g.draining.Load() {
		http.Error(w, "gate draining", http.StatusServiceUnavailable)
		return
	}
	sys := g.system()
	if sys == nil || !ready(sys.Members(), g.serverID) {
		http.Error(w, "waiting for world", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (g *GateServer) acquireConnSlot() bool {
	if g.draining.Load() {
		metrics.ConnRejected.Inc()
		return false
	}
	if g.maxConnections <= 0 {
		g.activeConns.Add(1)
		return true
	}
	for {
		cur := g.activeConns.Load()
		if cur >= g.maxConnections {
			metrics.ConnRejected.Inc()
			return false
		}
		if g.activeConns.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (g *GateServer) releaseConnSlot() {
	g.activeConns.Add(-1)
}

// IsDraining reports whether this Gate is currently draining connections before shutdown.
func (g *GateServer) IsDraining() bool {
	return g.draining.Load()
}

// Drain executes the ordered graceful shutdown sequence:
//  1. Mark draining (/readyz -> 503, reject new connections);
//  2. Clear etcd gate_endpoints advertisement so Auth stops routing new players here;
//  3. Notify connected players to reconnect;
//  4. Wait up to drainTimeout for all in-flight RPCs to complete before closing sockets.
func (g *GateServer) Drain(ctx context.Context) {
	if !g.draining.CompareAndSwap(false, true) {
		return
	}
	if sys := g.system(); sys != nil {
		clearCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = sys.SetNodeExtData(clearCtx, common.GateEndpointsExtKey, "")
		cancel()
	}
	if raw, err := proto.Marshal(&ret.ChatPush{
		Channel:    drainNoticeChannel,
		Text:       drainNoticeText,
		SentAtUnix: time.Now().UTC().Unix(),
	}); err == nil {
		g.DeliverDirectPush(&pbi.DirectPush{
			RecipientCharId: 0,
			RpcId:           int32(ret.Rpc_ChatPush),
			Data:            raw,
		})
	}
	deadline := time.Now().Add(g.drainTimeout)
	for g.inFlightRPCs.Load() > 0 && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(drainPollInterval):
		}
	}
}

type guestUpgrade struct {
	uid    string
	player *grain.ActorRef
}

func (g *GateServer) wsUpgradeHook(r *http.Request) (any, int, error) {
	if g.draining.Load() {
		metrics.ConnRejected.Inc()
		return nil, http.StatusServiceUnavailable, errors.New("gate draining")
	}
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

// monitorSessionLease periodically verifies session expiry and Game AccountActor lease renewal.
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
			if sys := g.system(); sys != nil {
				if charID := verified.CharacterID(); charID > 0 {
					accRef, err := sys.ClusterRef(common.AccountKind, strconv.FormatInt(int64(verified.AccountID), 10))
					if err != nil {
						_ = conn.Close()
						return
					}
					askCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
					rep, err := grain.Ask[*pbi.SessionLeaseReply](askCtx, accRef, &pbi.SessionLeaseRenew{
						AccountId:   int64(verified.AccountID),
						CharacterId: int64(charID),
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
}

func (g *GateServer) system() *grain.System {
	if !g.started.Load() {
		return nil
	}
	return g.System()
}

// ConnectionStats returns the current active connection counts from aconn.Server.
func (g *GateServer) ConnectionStats() aconn.Stats {
	if srv := g.transportSrv.Load(); srv != nil {
		return srv.Stats()
	}
	return aconn.Stats{}
}

// LogConnectionStats logs the total and per-transport active connection counts.
func (g *GateServer) LogConnectionStats(logger *slog.Logger) {
	if logger == nil {
		return
	}
	st := g.ConnectionStats()
	logger.Info("gate connection stats",
		"total", st.Total,
		"ws", st.WS,
		"tcp", st.TCP,
		"kcp", st.KCP,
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

func (g *GateServer) Started() error {
	g.started.Store(true)
	g.Logger().Info("gate server starting...")
	srv, err := g.StartServer(context.Background())
	if err != nil {
		return fmt.Errorf("gate server start failed: %w", err)
	}

	wsAddr := srv.Addr(aconn.TransportWS)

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
		if cfg := config.Get(); cfg != nil {
			epRecord.ServerID = cfg.GetApp()
		}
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
		extCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = g.System().SetNodeExtData(extCtx, common.GateEndpointsExtKey, string(rawEP))
		cancel()
		if err != nil {
			return errors.Join(err, errors.New("gate server set endpoints ext data fail"))
		}
	}

	g.lastStatsLog = time.Now()

	g.System().Subscribe(g.Self(), &pbi.RegionBatch{})
	g.System().Subscribe(g.Self(), &pbi.SessionKick{})
	g.System().Subscribe(g.Self(), &pbi.DirectPush{})
	g.System().Subscribe(g.Self(), &pbi.OpsRuntimeConfig{})
	g.System().Subscribe(g.Self(), &pbi.MeshTopologySnapshot{})
	g.System().Subscribe(g.Self(), &pbi.CityOverflowUpdate{})
	if _, err := g.ScheduleRepeated(time.Second, time.Second, &pbi.AreaFlush{}); err != nil {
		return err
	}
	g.Logger().Info("gate server started", "ws.addr", wsAddr, "ws.path", g.path, "tls", useTLS, "allowGuest", g.allowGuest.Load(), "serverId", epRecord.ServerID)
	return nil
}

func (g *GateServer) PreStop() {
	drainCtx, drainCancel := context.WithTimeout(context.Background(), g.drainTimeout)
	g.Drain(drainCtx)
	drainCancel()
	g.System().Unsubscribe(g.Self(), &pbi.RegionBatch{})
	g.System().Unsubscribe(g.Self(), &pbi.SessionKick{})
	g.System().Unsubscribe(g.Self(), &pbi.DirectPush{})
	g.System().Unsubscribe(g.Self(), &pbi.OpsRuntimeConfig{})
	g.System().Unsubscribe(g.Self(), &pbi.MeshTopologySnapshot{})
	g.System().Unsubscribe(g.Self(), &pbi.CityOverflowUpdate{})
	if mig := g.kcpMigrator.Swap(nil); mig != nil {
		_ = mig.Close()
	}
	if srv := g.transportSrv.Swap(nil); srv != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(shutCtx)
		cancel()
	}
	if g.tlsCancel != nil {
		g.tlsCancel()
		g.tlsCancel = nil
	}
}

func (g *GateServer) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.RegionBatch:
		if msg != nil && msg.WorldId != "" && g.serverID != "" && msg.WorldId != g.serverID {
			return
		}
		if g.aoiPolicy.RegionPruning && g.interest != nil && g.interest.HasWatchers() {
			if !g.interest.InterestedIn(replicaKey(msg)) {
				metrics.GateBatchesPruned.Inc()
				return
			}
		}
		g.cache.accept(msg, time.Now())
	case *pbi.RegionInterestSync:
		g.publishRegionInterest(time.Now())
	case *pbi.AreaFlush:
		now := time.Now()
		g.cache.expire(now)
		g.publishRegionInterest(now)
		if now.Sub(g.lastStatsLog) >= g.statsLogInterval {
			g.lastStatsLog = now
			g.LogConnectionStats(g.Logger())
		}
	case *pbi.SessionKick:
		g.KickAccount(identity.AccountID(msg.AccountId), msg.NewConnGen)
	case *pbi.DirectPush:
		g.DeliverDirectPush(msg)
	case *pbi.MeshTopologySnapshot:
		if msg != nil {
			topo := world.MeshTopologyFromProto(msg)
			world.PublishMeshTopology(topo)
			if g.interest != nil && g.interest.RefreshTopology(topo) {
				g.publishRegionInterest(time.Now())
			}
		}
	case *pbi.CityOverflowUpdate:
		if msg != nil {
			world.PublishCityOverflow(msg)
		}
	case *pbi.OpsRuntimeConfig:
		if msg != nil && (msg.Target == "" || msg.Target == common.OpsTargetAll || msg.Target == common.OpsTargetGate) {
			if msg.HasAllowGuest {
				g.allowGuest.Store(msg.AllowGuest)
				if g.system() != nil {
					g.Logger().Warn("ops runtime config updated gate allowGuest", "allowGuest", msg.AllowGuest)
				}
			}
			if msg.HasDisabledRpcIds {
				g.SetDisabledRPCs(msg.DisabledRpcIds)
				if g.system() != nil {
					g.Logger().Warn("ops runtime config updated gate disabled RPCs", "count", len(msg.DisabledRpcIds), "ids", msg.DisabledRpcIds)
				}
			}
			if msg.HasLogLevel {
				if err := runner.SetLogLevel(msg.LogLevel); err == nil && g.system() != nil {
					g.Logger().Warn("ops runtime config updated log level", "level", runner.LogLevel())
				}
			}
		}
	}
}

const (
	regionInterestHeartbeat = 2 * time.Second
)

// notifyInterestChanged wakes GateServer immediately to push RegionInterestSync when active regions change.
func (g *GateServer) notifyInterestChanged() {
	if !g.aoiPolicy.RegionPruning || !g.started.Load() {
		return
	}
	if self := g.Self(); self != nil {
		self.Tell(&pbi.RegionInterestSync{})
	}
}

// AttachKCPMigrator binds a QUIC-style MigratingPacketConn to GateServer and wires
// seamless Wi-Fi <-> 5G address migration telemetry into metrics.KCPMigrations.
func (g *GateServer) AttachKCPMigrator(raw net.PacketConn) *security.MigratingPacketConn {
	mig := security.NewMigratingPacketConn(raw, func(ev security.MigrationEvent) {
		metrics.KCPMigrations.Inc()
		if g.system() != nil {
			g.Logger().Info("gate kcp connection migrated",
				"sessionId", ev.SessionID,
				"oldAddr", ev.OldAddr,
				"newAddr", ev.NewAddr,
			)
		}
	})
	g.kcpMigrator.Store(mig)
	return mig
}

// KCPMigrator returns the attached KCP session migration wrapper, if enabled.
func (g *GateServer) KCPMigrator() *security.MigratingPacketConn {
	return g.kcpMigrator.Load()
}

// publishRegionInterest broadcasts this Gate's active Region (+ 3x3 neighbor) and MeshCell interest set
// to World Region actors when interest changes or periodically to refresh the World TTL.
func (g *GateServer) publishRegionInterest(now time.Time) {
	if !g.aoiPolicy.RegionPruning || g.interest == nil {
		return
	}
	sys := g.system()
	if sys == nil {
		return
	}
	keys, ver := g.interest.ActiveKeys()
	if ver == g.lastInterestVer && now.Sub(g.lastInterestSync) < regionInterestHeartbeat {
		return
	}
	g.lastInterestVer = ver
	g.lastInterestSync = now
	sys.PublishGlobal(&pbi.RegionInterestSync{
		GateNodeId: sys.NodeID(),
		WorldId:    g.serverID,
		RegionKeys: keys,
	})
}

// SetDisabledRPCs atomically replaces the live RPC circuit-breaker blocklist.
func (g *GateServer) SetDisabledRPCs(ids []int32) {
	if len(ids) == 0 {
		g.disabledRPCs.Store(nil)
		return
	}
	m := make(map[int32]struct{}, len(ids))
	for _, id := range ids {
		if id > 0 {
			m[id] = struct{}{}
		}
	}
	g.disabledRPCs.Store(&m)
}

// IsRPCDisabled checks whether rpcID is currently circuit-broken by Ops (lock-free).
func (g *GateServer) IsRPCDisabled(rpcID int32) bool {
	m := g.disabledRPCs.Load()
	if m == nil {
		return false
	}
	_, blocked := (*m)[rpcID]
	return blocked
}

func ready(nodes []grain.NodeInfo, serverID string) bool {
	hasKind := func(kind string) bool {
		return slices.ContainsFunc(nodes, func(n grain.NodeInfo) bool { return slices.Contains(n.Kinds, kind) })
	}
	if !hasKind(common.PlayerKind) || !hasKind(common.WorldScopedKind(serverID, common.AvatarKind)) {
		return false
	}
	if hasKind(common.WorldScopedKind(serverID, common.EastKind)) && hasKind(common.WorldScopedKind(serverID, common.WestKind)) {
		return true
	}
	// Dynamic Server Meshing mode: accept any active slot-pinned mesh_region host for this world.
	wID := strings.TrimSpace(serverID)
	if wID == "" {
		wID = common.DefaultWorldID
	}
	meshPrefix := wID + ":mesh:"
	meshSuffix := ":" + common.MeshRegionBaseKind
	return slices.ContainsFunc(nodes, func(n grain.NodeInfo) bool {
		return slices.ContainsFunc(n.Kinds, func(k string) bool {
			return strings.HasPrefix(k, meshPrefix) && strings.HasSuffix(k, meshSuffix)
		})
	})
}
