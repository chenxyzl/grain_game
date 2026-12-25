package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/chenxyzl/grain"
	"github.com/spf13/cobra"
	"grain_game/apps/admin/internal"
	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/security"
)

func main() {
	var resetSuperAdmin string
	runner.RunWithSetup(func(cmd *cobra.Command) {
		cmd.Flags().StringVar(&resetSuperAdmin, "reset-superadmin", "", "Break-glass host CLI: reset or recreate super_admin password (reads GRAIN_ADMIN_RESET_PASSWORD) and exit")
	}, func(logger *slog.Logger) {
		adminCfg := config.Admin()
		authCfg := config.Auth()
		if adminCfg.Addr == "" {
			adminCfg.Addr = "127.0.0.1:8450"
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

		store, sessions, limiter, err := internal.OpenStores()
		if err != nil {
			panic(err)
		}
		defer store.Close()
		defer sessions.Close()
		defer limiter.Close()

		// 宿主机特权 CLI 应急恢复通道（Break-Glass）：重置超管密码并写入 cli 审计日志后直接退出，不开放 HTTP 后门。
		if strings.TrimSpace(resetSuperAdmin) != "" {
			newPass := os.Getenv("GRAIN_ADMIN_RESET_PASSWORD")
			if newPass == "" {
				panic("GRAIN_ADMIN_RESET_PASSWORD environment variable is required for --reset-superadmin")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			u, err := internal.BreakGlassResetPassword(ctx, store, sessions, resetSuperAdmin, newPass)
			evLog.Audit(eventlog.AuditEvent{
				OperatorType: "cli",
				Operator:     "host-cli",
				Role:         "admin",
				Action:       "break_glass_reset_superadmin",
				Target:       resetSuperAdmin,
				OK:           err == nil,
				Error:        errString(err),
			})
			if err != nil {
				panic(err)
			}
			fmt.Printf("Break-glass super_admin reset succeeded for %s (id=%s); must change password on next login.\n", u.Username, u.ID)
			return
		}

		// 幂等冷启动引导：补齐内置 RBAC 角色，仅当 admin_users 集合为空时创建首个 super_admin（绝不覆盖已有密码）。
		bootCtx, bootCancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := internal.BootstrapAdminStore(bootCtx, store, adminCfg.BootstrapUsername, adminCfg.BootstrapPassword, logger); err != nil {
			bootCancel()
			panic(err)
		}
		bootCancel()

		sessionSecret := strings.TrimSpace(adminCfg.SessionSecret)
		if sessionSecret == "" {
			var genErr error
			sessionSecret, genErr = security.RandomHex(32)
			if genErr != nil {
				panic(genErr)
			}
			logger.Warn("admin.sessionSecret not configured; using ephemeral per-process secret (set admin.sessionSecret in secret.toml for session persistence across restarts)")
		}

		idleTTL := parseDurationOr(adminCfg.SessionIdleTTL, 30*time.Minute)
		maxTTL := parseDurationOr(adminCfg.SessionMaxTTL, 8*time.Hour)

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
		defer metrics.Start(system, metrics.WithLogger(logger))()

		clusterBackend := internal.NewGrainClusterBackend(system)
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

		useTLS := adminCfg.TLSCert != "" && adminCfg.TLSKey != ""
		console, err := internal.NewServer(internal.ServerOptions{
			Store:                 store,
			Sessions:              sessions,
			Limiter:               limiter,
			Auth:                  authBackend,
			Cluster:               clusterBackend,
			MetricsTargets:        targets,
			SessionSecret:         sessionSecret,
			SessionIdleTTL:        idleTTL,
			SessionMaxTTL:         maxTTL,
			RequireMFA:            adminCfg.RequireMFA,
			ApprovalGoldThreshold: adminCfg.ApprovalGoldThreshold,
			SecureCookie:          useTLS,
			Logger:                logger,
			Events:                evLog,
		})
		if err != nil {
			panic(err)
		}

		srv := &http.Server{
			Addr:              adminCfg.Addr,
			Handler:           console.Handler(),
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      15 * time.Second,
		}
		if useTLS {
			certReloader, err := security.NewCertReloader(adminCfg.TLSCert, adminCfg.TLSKey, security.DefaultCertReloadInterval, logger)
			if err != nil {
				panic(err)
			}
			tlsCtx, tlsCancel := context.WithCancel(context.Background())
			defer tlsCancel()
			certReloader.Start(tlsCtx)
			srv.TLSConfig = certReloader.TLSConfig()
		}

		errCh := make(chan error, 1)
		go func() {
			logger.Warn("admin governance console starting",
				"addr", adminCfg.Addr,
				"tls", useTLS,
				"tlsHotReload", useTLS,
				"requireMfa", adminCfg.RequireMFA,
				"approvalGoldThreshold", adminCfg.ApprovalGoldThreshold,
			)
			var serveErr error
			if useTLS {
				serveErr = srv.ListenAndServeTLS("", "")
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
			logger.Warn("admin governance console shutting down")
		case err := <-errCh:
			if err != nil {
				logger.Error("admin governance console failed", "err", err)
				panic(err)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		logger.Warn("admin governance console stopped")
	})
}

func parseDurationOr(raw string, fallback time.Duration) time.Duration {
	if s := strings.TrimSpace(raw); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			return d
		}
	}
	return fallback
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
