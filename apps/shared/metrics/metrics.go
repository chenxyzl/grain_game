// Package metrics exposes process-level Prometheus metrics, internal-only pprof endpoints,
// and standardized /healthz + /readyz probes without per-player high-cardinality labels.
package metrics

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	SaveStatusOK       = "ok"
	SaveStatusConflict = "conflict"
	SaveStatusError    = "error"
	SaveModeLabelAll   = "all"
	SaveModeLabelDirty = "dirty"
	DBStatusOK         = "ok"
	DBStatusError      = "error"

	readyProbeTimeout = 2 * time.Second
)

func counter(name, help string) prometheus.Counter {
	return promauto.NewCounter(prometheus.CounterOpts{Name: "grain_" + name + "_total", Help: help})
}

var (
	Batches       = counter("area_batches", "Region batches published")
	Pushes        = counter("area_pushes", "Client AOI pushes sent")
	Queued        = counter("lease_waits", "Queued region acquisitions")
	Rejected      = counter("lease_rejections", "Queue overflow or deadline reached")
	Retry         = counter("safe_retries", "Reissued idempotent player RPCs")
	Failures      = counter("unavailable", "Session replies with status 503")
	Bytes         = counter("ws_bytes", "Outgoing WebSocket protobuf bytes")
	EntryDenied          = counter("entry_denied", "Movements rejected by cell capacity or closed hotspot")
	Hotspots             = counter("hotspot_activations", "Hotspot admission checks triggered")
	Migrations           = counter("region_migrations", "Cross-region entity migrations committed")
	GhostSyncs           = counter("ghost_syncs", "Async read-only ghost entity sync batches pushed to neighbor regions")
	GhostHandovers       = counter("ghost_handovers", "Lock-free one-way ghost authority handovers committed across boundaries")
	HysteresisSuppressed = counter("hysteresis_suppressed", "Boundary crossing ping-pongs suppressed within hysteresis band")
	BatchesPruned        = counter("area_batches_pruned", "World region batches pruned because no Gate subscribed to the region")
	GateBatchesPruned    = counter("gate_area_batches_pruned", "Incoming region batches dropped by Gate because no local watcher subscribed")
	AOIBudgetDeferred    = counter("aoi_budget_deferred", "AOI entity updates deferred to subsequent ticks by per-connection bandwidth budget")
	AOIPackedBytesSaved  = counter("aoi_packed_bytes_saved", "Outgoing bytes saved by quantized bit-packed and zstd AOI snapshots")
	KCPMigrations        = counter("kcp_migrations", "Seamless KCP/UDP Wi-Fi/5G connection address migrations completed")
	AntiCheatAlerts      = counter("anticheat_alerts", "Anti-cheat risk events flagged by movement or economy detectors")
	OTLPSpansExported    = counter("otlp_spans_exported", "OpenTelemetry OTLP spans exported across services")
	RateLimited          = counter("gate_rate_limited", "Gate client RPCs rejected by per-connection token bucket")
	ConnRejected  = counter("gate_conn_rejected", "Gate connections rejected due to capacity cap or draining")
	Connections   = promauto.NewGauge(prometheus.GaugeOpts{Name: "grain_connections", Help: "Open connections"})
	OnlinePlayers = promauto.NewGauge(prometheus.GaugeOpts{Name: "grain_online_players", Help: "Currently online bound player characters"})
	Frame         = promauto.NewHistogram(prometheus.HistogramOpts{Name: "grain_frame_seconds", Help: "Region frame mailbox processing, excluding deferred border work", Buckets: []float64{.0001, .001, .005, .01, .02, .05, .1, .5}})

	RPCRequests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "grain_rpc_requests_total",
		Help: "External client RPC requests partitioned by service, rpc_id, and reply code",
	}, []string{"service", "rpc_id", "code"})
	RPCDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "grain_rpc_duration_seconds",
		Help:    "External client RPC latency histogram partitioned by service and rpc_id",
		Buckets: []float64{.0005, .002, .005, .01, .025, .05, .1, .25, .5, 1, 3},
	}, []string{"service", "rpc_id"})

	DBOps = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "grain_db_ops_total",
		Help: "Storage operations partitioned by store, op, and status",
	}, []string{"store", "op", "status"})
	DBDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "grain_db_duration_seconds",
		Help:    "Storage operation latency partitioned by store and op",
		Buckets: []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 3},
	}, []string{"store", "op"})

	PlayerSaves = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "grain_player_save_total",
		Help: "Character persistence writes partitioned by save mode (all/dirty) and status (ok/conflict/error)",
	}, []string{"mode", "status"})
)

// ObserveRPC records RPC request count and latency without high-cardinality labels.
func ObserveRPC(service string, rpcID int32, code int32, dur time.Duration) {
	idStr := strconv.FormatInt(int64(rpcID), 10)
	codeStr := strconv.FormatInt(int64(code), 10)
	RPCRequests.WithLabelValues(service, idStr, codeStr).Inc()
	RPCDuration.WithLabelValues(service, idStr).Observe(dur.Seconds())
}

// ObserveDB records a MongoDB/Redis operation count and latency.
func ObserveDB(store, op string, err error, dur time.Duration) {
	status := DBStatusOK
	if err != nil {
		status = DBStatusError
	}
	DBOps.WithLabelValues(store, op, status).Inc()
	DBDuration.WithLabelValues(store, op).Observe(dur.Seconds())
}

// RecordPlayerSave increments character save counters by mode and outcome.
func RecordPlayerSave(modeLabel, status string) {
	PlayerSaves.WithLabelValues(modeLabel, status).Inc()
}

// ReadinessCheck validates a service dependency (DB, Redis, etcd, drain state) for /readyz.
type ReadinessCheck struct {
	Name  string
	Check func(ctx context.Context) error
}

// Option configures the internal management HTTP server (/metrics, /healthz, /readyz, /debug/pprof).
type Option func(*serverConfig)

type serverConfig struct {
	addr        string
	enablePprof bool
	checks      []ReadinessCheck
	logger      *slog.Logger
}

// WithAddr overrides GRAIN_METRICS_ADDR (primarily for tests).
func WithAddr(addr string) Option {
	return func(c *serverConfig) { c.addr = addr }
}

// WithPprof explicitly enables or disables /debug/pprof/* endpoints.
func WithPprof(enabled bool) Option {
	return func(c *serverConfig) { c.enablePprof = enabled }
}

// WithReadinessCheck registers a named dependency check executed on GET /readyz.
func WithReadinessCheck(name string, fn func(ctx context.Context) error) Option {
	return func(c *serverConfig) {
		if fn != nil {
			c.checks = append(c.checks, ReadinessCheck{Name: name, Check: fn})
		}
	}
}

// WithLogger sets the logger used for management HTTP server lifecycle errors.
func WithLogger(l *slog.Logger) Option {
	return func(c *serverConfig) { c.logger = l }
}

func pprofEnabledByEnv() bool {
	if raw, ok := os.LookupEnv("GRAIN_PPROF_ENABLED"); ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(raw)); err == nil {
			return b
		}
	}
	return true
}

// NewHandler builds the internal management HTTP handler (/metrics, /healthz, /readyz, optional /debug/pprof/*).
func NewHandler(system *grain.System, opts ...Option) http.Handler {
	cfg := serverConfig{
		enablePprof: pprofEnabledByEnv(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	reg := prometheus.NewRegistry()
	if system != nil {
		for name, f := range map[string]func() int{
			"actors":       system.ActorCount,
			"pending_asks": system.PendingAskCount,
			"members":      func() int { return len(system.Members()) },
		} {
			reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "grain_" + name, Help: "Current " + name}, func() float64 { return float64(f()) }))
		}
	}

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(prometheus.Gatherers{reg, prometheus.DefaultGatherer}, promhttp.HandlerOpts{}))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), readyProbeTimeout)
		defer cancel()
		for _, chk := range cfg.checks {
			if err := chk.Check(ctx); err != nil {
				http.Error(w, "not ready: "+chk.Name+": "+err.Error(), http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})

	if cfg.enablePprof {
		mux.HandleFunc("/debug/pprof/", pprof.Index)
		mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	}
	return mux
}

// Start launches the internal management HTTP server when GRAIN_METRICS_ADDR (or WithAddr) is non-empty.
func Start(system *grain.System, opts ...Option) func() {
	cfg := serverConfig{
		addr:        os.Getenv("GRAIN_METRICS_ADDR"),
		enablePprof: pprofEnabledByEnv(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.addr == "" {
		return func() {}
	}
	ln, err := net.Listen("tcp", cfg.addr)
	if err != nil {
		panic(err)
	}
	handler := NewHandler(system, opts...)
	// Keep WriteTimeout generous (60s) so /debug/pprof/profile?seconds=30 does not time out.
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, WriteTimeout: 60 * time.Second}
	logFn := func(msg string, args ...any) {
		if system != nil && system.Logger() != nil {
			system.Logger().Error(msg, args...)
		} else if cfg.logger != nil {
			cfg.logger.Error(msg, args...)
		} else {
			slog.Default().Error(msg, args...)
		}
	}
	go func() {
		if err := server.Serve(ln); err != nil && err != http.ErrServerClosed {
			logFn("metrics server stopped", "err", err)
		}
	}()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}
}
