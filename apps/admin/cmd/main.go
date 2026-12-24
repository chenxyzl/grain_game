package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/admin/internal"
	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/runner"
)

func main() {
	runner.Run(func(logger *slog.Logger) {
		adminCfg := config.Admin()
		authCfg := config.Auth()
		if adminCfg.Addr == "" {
			adminCfg.Addr = "127.0.0.1:8450"
		}

		system, err := grain.NewSystem(
			config.Get().GetApp(),
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),
		)
		if err != nil {
			panic(err)
		}
		if err = system.Start(context.Background()); err != nil {
			panic(err)
		}
		defer func() { _ = system.Shutdown(context.Background()) }()

		clusterBackend, err := internal.NewGrainClusterBackend(system, config.Get().GetEtcd().ToList(), config.Get().GetApp())
		if err != nil {
			panic(err)
		}
		defer clusterBackend.Close()

		var authBackend internal.AuthBackend
		if adminCfg.AuthURL != "" {
			var opts []authclient.Option
			opts = append(opts, authclient.WithAdminToken(authCfg.AdminToken))
			if adminCfg.AuthCACert != "" {
				caOpt, err := authclient.WithCACertFile(adminCfg.AuthCACert)
				if err != nil {
					panic(err)
				}
				opts = append(opts, caOpt)
			}
			ac, err := authclient.New(adminCfg.AuthURL, opts...)
			if err != nil {
				panic(err)
			}
			authBackend = ac
		}

		var targets []string
		for _, t := range strings.Split(adminCfg.MetricsTargets, ",") {
			if s := strings.TrimSpace(t); s != "" {
				targets = append(targets, s)
			}
		}

		evCfg := config.EventLog()
		evLog, err := eventlog.New(eventlog.Options{
			Dir:        evCfg.Dir,
			MaxSizeMB:  evCfg.MaxSizeMB,
			MaxBackups: evCfg.MaxBackups,
			MaxAgeDays: evCfg.MaxAgeDays,
			Mirror:     logger,
		})
		if err != nil {
			panic(err)
		}
		defer evLog.Close()

		console := internal.NewServer(internal.ServerOptions{
			GMToken:        adminCfg.GMToken,
			OpsToken:       adminCfg.OpsToken,
			Auth:           authBackend,
			Cluster:        clusterBackend,
			MetricsTargets: targets,
			Logger:         logger,
			Events:         evLog,
		})

		srv := &http.Server{
			Addr:              adminCfg.Addr,
			Handler:           console.Handler(),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      15 * time.Second,
		}
		useTLS := adminCfg.TLSCert != "" && adminCfg.TLSKey != ""
		if useTLS {
			srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		}

		errCh := make(chan error, 1)
		go func() {
			logger.Warn("admin & ops console starting", "addr", adminCfg.Addr, "tls", useTLS)
			var serveErr error
			if useTLS {
				serveErr = srv.ListenAndServeTLS(adminCfg.TLSCert, adminCfg.TLSKey)
			} else {
				serveErr = srv.ListenAndServe()
			}
			if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				errCh <- serveErr
			}
			close(errCh)
		}()

		signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		select {
		case <-signals.Done():
			logger.Warn("admin & ops console shutting down")
		case err := <-errCh:
			if err != nil {
				logger.Error("admin & ops console failed", "err", err)
				panic(err)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		logger.Warn("admin & ops console stopped")
	})
}
