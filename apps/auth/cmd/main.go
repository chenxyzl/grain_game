package main

import (
	"log/slog"
	"strings"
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
		safeLog := security.NewRedactedLogger(logger)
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

		queueTTL := config.ParseDurationOr(cfg.QueueTTL, 0)
		var loginQueue internal.LoginQueue
		if cfg.QueueMaxOnline > 0 {
			loginQueue = redisQueue
		}
		svc := internal.NewService(store, limiter, internal.ServiceOptions{
			Tickets:         tickets,
			Directory:       dir,
			Queue:           loginQueue,
			QueueMaxOnline:  cfg.QueueMaxOnline,
			QueueCapacity:   cfg.QueueCapacity,
			QueueTTL:        queueTTL,
			LoginIPLimit:    cfg.LoginIPLimit,
			RegisterIPLimit: cfg.RegisterIPLimit,
			Logger:          safeLog,
		})
		handler := internal.NewHTTPServer(svc, cfg.AdminToken, safeLog).WithInternalToken(cfg.InternalToken).Handler()
		defer metrics.Start(nil, metrics.WithReadinessCheck("auth_deps", svc.Health), metrics.WithLogger(safeLog))()

		if err := runner.ServeHTTP(runner.HTTPServerOptions{
			Name:         "auth HTTPS server",
			Addr:         cfg.Addr,
			Handler:      handler,
			TLSCert:      cfg.TLSCert,
			TLSKey:       cfg.TLSKey,
			RequireTLS:   true,
			ReadTimeout:  10 * time.Second,
			WriteTimeout: 10 * time.Second,
			Logger:       safeLog,
		}); err != nil {
			panic(err)
		}
	})
}
