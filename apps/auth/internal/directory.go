package internal

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"grain_game/apps/shared/common"
)

var (
	ErrInvalidTransport     = errors.New("unsupported transport protocol")
	ErrTransportUnavailable = errors.New("no gate endpoint available for server")
)

// NormalizeTransport canonicalizes client transport identifiers to "ws", "tcp", or "kcp".
func NormalizeTransport(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "ws", "wss":
		return "ws", nil
	case "tcp", "tls":
		return "tcp", nil
	case "kcp":
		return "kcp", nil
	default:
		return "", ErrInvalidTransport
	}
}

// GateDirectory 抽象 Gate 端点发现机制（默认 etcd 动态监听并随机负载，公网 SLB 场景切为 static 模式）。
// ListServers 仅汇总支持协议列表，绝不对外暴露原始节点地址。
type GateDirectory interface {
	ListServers(ctx context.Context) ([]ServerEntry, error)
	PickEndpoint(ctx context.Context, serverID, requestedTransport string) (transport, endpoint string, err error)
	Close() error
}

func endpointForTransport(rec common.GateEndpointRecord, transport string) string {
	switch transport {
	case "ws":
		return rec.WS
	case "tcp":
		return rec.TCP
	case "kcp":
		return rec.KCP
	default:
		return ""
	}
}

func summarizeServers(byServer map[string][]common.GateEndpointRecord) []ServerEntry {
	out := make([]ServerEntry, 0, len(byServer))
	for id, recs := range byServer {
		tset := make(map[string]struct{}, 3)
		for _, rec := range recs {
			if rec.WS != "" {
				tset["ws"] = struct{}{}
			}
			if rec.TCP != "" {
				tset["tcp"] = struct{}{}
			}
			if rec.KCP != "" {
				tset["kcp"] = struct{}{}
			}
		}
		if len(tset) == 0 {
			continue
		}
		transports := make([]string, 0, len(tset))
		for tr := range tset {
			transports = append(transports, tr)
		}
		sort.Strings(transports)
		out = append(out, ServerEntry{
			ServerID:   id,
			Status:     "online",
			Transports: transports,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ServerID < out[j].ServerID })
	return out
}

// pickRandomEndpoint 按客户端请求协议优先随机挑选一个存活 Gate 端点；若该协议不可用则按 ws/tcp/kcp 顺序降级。
func pickRandomEndpoint(recs []common.GateEndpointRecord, requestedTransport string) (transport, endpoint string, err error) {
	norm, err := NormalizeTransport(requestedTransport)
	if err != nil {
		return "", "", err
	}
	order := []string{norm}
	for _, fb := range []string{"ws", "tcp", "kcp"} {
		if fb != norm {
			order = append(order, fb)
		}
	}
	for _, tr := range order {
		var matches []string
		for _, rec := range recs {
			if ep := endpointForTransport(rec, tr); ep != "" {
				matches = append(matches, ep)
			}
		}
		if len(matches) > 0 {
			return tr, matches[rand.IntN(len(matches))], nil
		}
	}
	return "", "", ErrTransportUnavailable
}

// parseStaticGateRecords parses one or more semicolon-separated Gate endpoint specs for a serverId.
// Example: "wss://s1.example.com/ws|tls://s1.example.com:8445|kcp://s1.example.com:8446"
func parseStaticGateRecords(serverID, raw string) []common.GateEndpointRecord {
	var out []common.GateEndpointRecord
	for _, gateSpec := range strings.Split(raw, ";") {
		gateSpec = strings.TrimSpace(gateSpec)
		if gateSpec == "" {
			continue
		}
		rec := common.GateEndpointRecord{ServerID: serverID}
		for _, part := range strings.Split(gateSpec, "|") {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			switch {
			case strings.HasPrefix(p, "wss://"), strings.HasPrefix(p, "ws://"):
				rec.WS = p
			case strings.HasPrefix(p, "tls://"), strings.HasPrefix(p, "tcp://"):
				rec.TCP = p
			case strings.HasPrefix(p, "kcp://"):
				rec.KCP = p
			default:
				if rec.WS == "" {
					rec.WS = p
				}
			}
		}
		if rec.WS != "" || rec.TCP != "" || rec.KCP != "" {
			out = append(out, rec)
		}
	}
	return out
}

// StaticGateDirectory serves fixed SLB / public domain Gate endpoints from GRAIN_AUTH_SERVERS.
type StaticGateDirectory struct {
	byServer map[string][]common.GateEndpointRecord
}

func NewStaticGateDirectory(servers map[string]string) *StaticGateDirectory {
	byServer := make(map[string][]common.GateEndpointRecord, len(servers))
	for id, raw := range servers {
		recs := parseStaticGateRecords(id, raw)
		if len(recs) > 0 {
			byServer[id] = recs
		}
	}
	return &StaticGateDirectory{byServer: byServer}
}

func (d *StaticGateDirectory) ListServers(_ context.Context) ([]ServerEntry, error) {
	return summarizeServers(d.byServer), nil
}

func (d *StaticGateDirectory) PickEndpoint(_ context.Context, serverID, requestedTransport string) (string, string, error) {
	recs, ok := d.byServer[serverID]
	if !ok || len(recs) == 0 {
		return "", "", ErrServerNotFound
	}
	return pickRandomEndpoint(recs, requestedTransport)
}

func (d *StaticGateDirectory) Close() error { return nil }

// EtcdGateDirectory dynamically discovers live Gate nodes from Grain's etcd member_ext keys
// (/<app>/member_ext/gate_endpoints/<memberId>) and picks a random Gate per ticket request.
type EtcdGateDirectory struct {
	client *clientv3.Client
	prefix string
	logger *slog.Logger

	mu     sync.RWMutex
	nodes  map[string]common.GateEndpointRecord // etcd key -> record
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewEtcdGateDirectory creates an etcd-backed GateDirectory watching /<app>/member_ext/gate_endpoints/.
func NewEtcdGateDirectory(endpoints []string, prefix string, logger *slog.Logger) (*EtcdGateDirectory, error) {
	if len(endpoints) == 0 {
		return nil, errors.New("etcd endpoints required for etcd gate discovery")
	}
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   endpoints,
		DialTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &EtcdGateDirectory{
		client: cli,
		prefix: prefix,
		logger: NewRedactedLogger(logger),
		nodes:  make(map[string]common.GateEndpointRecord),
		cancel: cancel,
	}
	// Best-effort initial snapshot (Gate may start shortly after Auth).
	initCtx, initCancel := context.WithTimeout(ctx, 3*time.Second)
	if err := d.refresh(initCtx); err != nil {
		d.logger.Warn("initial etcd gate discovery snapshot failed, watch will retry", "prefix", prefix, "err", err)
	}
	initCancel()

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.watchLoop(ctx)
	}()
	return d, nil
}

// newMemoryEtcdGateDirectory creates an in-memory EtcdGateDirectory without an etcd network client (for unit tests).
func newMemoryEtcdGateDirectory(prefix string) *EtcdGateDirectory {
	return &EtcdGateDirectory{
		prefix: prefix,
		logger: NewRedactedLogger(nil),
		nodes:  make(map[string]common.GateEndpointRecord),
	}
}

// ApplyEvent updates the local Gate endpoint cache from an etcd PUT or DELETE event.
func (d *EtcdGateDirectory) ApplyEvent(key string, val []byte, deleted bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if deleted {
		delete(d.nodes, key)
		return
	}
	var rec common.GateEndpointRecord
	if err := json.Unmarshal(val, &rec); err != nil || rec.ServerID == "" {
		return
	}
	d.nodes[key] = rec
}

func (d *EtcdGateDirectory) refresh(ctx context.Context) error {
	if d.client == nil {
		return nil
	}
	resp, err := d.client.Get(ctx, d.prefix, clientv3.WithPrefix())
	if err != nil {
		return err
	}
	next := make(map[string]common.GateEndpointRecord, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		var rec common.GateEndpointRecord
		if err := json.Unmarshal(kv.Value, &rec); err == nil && rec.ServerID != "" {
			next[string(kv.Key)] = rec
		}
	}
	d.mu.Lock()
	d.nodes = next
	d.mu.Unlock()
	return nil
}

func (d *EtcdGateDirectory) watchLoop(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		wch := d.client.Watch(ctx, d.prefix, clientv3.WithPrefix())
		for resp := range wch {
			if resp.Err() != nil {
				d.logger.Warn("etcd gate watch interrupted, refreshing", "err", resp.Err())
				break
			}
			for _, ev := range resp.Events {
				d.ApplyEvent(string(ev.Kv.Key), ev.Kv.Value, ev.Type == clientv3.EventTypeDelete)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
			rCtx, rCancel := context.WithTimeout(ctx, 3*time.Second)
			_ = d.refresh(rCtx)
			rCancel()
		}
	}
}

func (d *EtcdGateDirectory) snapshotByServer() map[string][]common.GateEndpointRecord {
	d.mu.RLock()
	defer d.mu.RUnlock()
	byServer := make(map[string][]common.GateEndpointRecord)
	for _, rec := range d.nodes {
		byServer[rec.ServerID] = append(byServer[rec.ServerID], rec)
	}
	return byServer
}

func (d *EtcdGateDirectory) ListServers(ctx context.Context) ([]ServerEntry, error) {
	byServer := d.snapshotByServer()
	if len(byServer) == 0 && d.client != nil {
		rCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = d.refresh(rCtx)
		cancel()
		byServer = d.snapshotByServer()
	}
	return summarizeServers(byServer), nil
}

func (d *EtcdGateDirectory) PickEndpoint(ctx context.Context, serverID, requestedTransport string) (string, string, error) {
	byServer := d.snapshotByServer()
	recs := byServer[serverID]
	if len(recs) == 0 && d.client != nil {
		rCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_ = d.refresh(rCtx)
		cancel()
		recs = d.snapshotByServer()[serverID]
	}
	if len(recs) == 0 {
		return "", "", ErrServerNotFound
	}
	return pickRandomEndpoint(recs, requestedTransport)
}

func (d *EtcdGateDirectory) Close() error {
	if d.cancel != nil {
		d.cancel()
	}
	d.wg.Wait()
	if d.client != nil {
		return d.client.Close()
	}
	return nil
}
