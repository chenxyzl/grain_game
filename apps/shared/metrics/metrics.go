// Package metrics exposes process state without per-player labels.
package metrics

import (
	"context"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/chenxyzl/grain"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func counter(name, help string) prometheus.Counter {
	return promauto.NewCounter(prometheus.CounterOpts{Name: "grain_" + name + "_total", Help: help})
}

var (
	Batches     = counter("area_batches", "Region batches published")
	Pushes      = counter("area_pushes", "Client AOI pushes sent")
	Queued      = counter("lease_waits", "Queued region acquisitions")
	Rejected    = counter("lease_rejections", "Queue overflow or deadline reached")
	Retry       = counter("safe_retries", "Reissued idempotent player RPCs")
	Failures    = counter("unavailable", "Session replies with status 503")
	Bytes        = counter("ws_bytes", "Outgoing WebSocket protobuf bytes")
	EntryDenied  = counter("entry_denied", "Movements rejected by cell capacity or closed hotspot")
	Hotspots     = counter("hotspot_activations", "Hotspot admission checks triggered")
	Migrations   = counter("region_migrations", "Cross-region entity migrations committed")
	RateLimited  = counter("gate_rate_limited", "Gate client RPCs rejected by per-connection token bucket")
	ConnRejected = counter("gate_conn_rejected", "Gate connections rejected due to capacity cap or draining")
	Connections  = promauto.NewGauge(prometheus.GaugeOpts{Name: "grain_connections", Help: "Open connections"})
	Frame       = promauto.NewHistogram(prometheus.HistogramOpts{Name: "grain_frame_seconds", Help: "Region frame mailbox processing, excluding deferred border work", Buckets: []float64{.0001, .001, .005, .01, .02, .05, .1, .5}})
)

func Start(system *grain.System) func() {
	addr := os.Getenv("GRAIN_METRICS_ADDR")
	if addr == "" {
		return func() {}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		panic(err)
	}
	reg := prometheus.NewRegistry()
	for name, f := range map[string]func() int{"actors": system.ActorCount, "pending_asks": system.PendingAskCount, "members": func() int { return len(system.Members()) }} {
		reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "grain_" + name, Help: "Current " + name}, func() float64 { return float64(f()) }))
	}
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(prometheus.Gatherers{reg, prometheus.DefaultGatherer}, promhttp.HandlerOpts{}))
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second, WriteTimeout: 5 * time.Second}
	go func() {
		if err := server.Serve(ln); err != nil && err != http.ErrServerClosed {
			system.Logger().Error("metrics server stopped", "err", err)
		}
	}()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}
}
