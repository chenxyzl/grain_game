package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"grain_game/apps/auth/internal"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/security"
)

func parseServerMap(raw string) map[string]string {
	out := make(map[string]string)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		id, url, ok := strings.Cut(entry, "=")
		id = strings.TrimSpace(id)
		url = strings.TrimSpace(url)
		if ok && id != "" && url != "" {
			out[id] = url
		}
	}
	return out
}

func main() {
	runner.Run(func(logger *slog.Logger) {
		safeLog := internal.NewRedactedLogger(logger)
		cfg := config.Auth()
		if cfg.Addr == "" {
			cfg.Addr = "127.0.0.1:8443"
		}
		if cfg.TLSCert == "" || cfg.TLSKey == "" {
			panic("auth TLS certificate and key are required (auth.tlsCert / auth.tlsKey or GRAIN_AUTH_TLS_CERT / GRAIN_AUTH_TLS_KEY)")
		}
		store, limiter, tickets, redisQueue, err := internal.OpenStores()
		if err != nil {
			panic(err)
		}
		defer store.Close()
		defer limiter.Close()
		defer tickets.Close()

		gateSource := strings.ToLower(strings.TrimSpace(cfg.GateSource))
		if gateSource == "" {
			gateSource = "etcd"
		}
		var dir internal.GateDirectory
		switch gateSource {
		case "static":
			dir = internal.NewStaticGateDirectory(parseServerMap(cfg.Servers))
			safeLog.Warn("auth gate discovery configured", "source", "static")
		case "etcd":
			prefix := cfg.EtcdPrefix
			if prefix == "" {
				prefix = "/" + config.Get().GetApp() + "/member_ext/" + common.GateEndpointsExtKey + "/"
			}
			etcdDir, err := internal.NewEtcdGateDirectory(config.Get().GetEtcd().ToList(), prefix, safeLog)
			if err != nil {
				panic(err)
			}
			dir = etcdDir
			safeLog.Warn("auth gate discovery configured", "source", "etcd", "prefix", prefix)
		default:
			panic("invalid auth.gateSource / GRAIN_AUTH_GATE_SOURCE (want etcd or static): " + gateSource)
		}
		defer dir.Close()

		var queueTTL time.Duration
		if cfg.QueueTTL != "" {
			if d, err := time.ParseDuration(cfg.QueueTTL); err == nil && d > 0 {
				queueTTL = d
			}
		}
		var loginQueue internal.LoginQueue
		if cfg.QueueMaxOnline > 0 {
			loginQueue = redisQueue
		}
		svc := internal.NewService(store, limiter, internal.ServiceOptions{
			Tickets:        tickets,
			Directory:      dir,
			Queue:          loginQueue,
			QueueMaxOnline: cfg.QueueMaxOnline,
			QueueCapacity:  cfg.QueueCapacity,
			QueueTTL:       queueTTL,
			Logger:         safeLog,
		})
		handler := internal.NewHTTPServer(svc, cfg.AdminToken, safeLog).WithInternalToken(cfg.InternalToken).Handler()
		srv := internal.NewTLSHTTPServer(cfg.Addr, handler)
		certReloader, err := security.NewCertReloader(cfg.TLSCert, cfg.TLSKey, security.DefaultCertReloadInterval, safeLog)
		if err != nil {
			panic(err)
		}
		tlsCtx, tlsCancel := context.WithCancel(context.Background())
		defer tlsCancel()
		certReloader.Start(tlsCtx)
		srv.TLSConfig = certReloader.TLSConfig()
		defer metrics.Start(nil, metrics.WithReadinessCheck("auth_deps", svc.Health), metrics.WithLogger(safeLog))()

		errCh := make(chan error, 1)
		go func() {
			safeLog.Warn("auth HTTPS server starting", "addr", cfg.Addr, "tlsHotReload", true)
			if err := srv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
			close(errCh)
		}()

		signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		select {
		case <-signals.Done():
			safeLog.Warn("auth HTTPS server shutting down")
		case err := <-errCh:
			if err != nil {
				safeLog.Error("auth HTTPS server failed", "err", err)
				panic(err)
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			safeLog.Error("auth HTTPS server shutdown error", "err", err)
			panic(err)
		}
		safeLog.Warn("auth HTTPS server stopped successfully")
	})
}
