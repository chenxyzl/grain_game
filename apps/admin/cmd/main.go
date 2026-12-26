package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"grain_game/apps/admin/internal"
	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/economy"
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
		logger = security.NewRedactedLogger(logger)
		adminCfg := config.Admin()
		authCfg := config.Auth()
		if adminCfg.Addr == "" {
			adminCfg.Addr = "127.0.0.1:8450"
		}

		evLog, err := eventlog.OpenFromConfig(logger)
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

		idleTTL := config.ParseDurationOr(adminCfg.SessionIdleTTL, 30*time.Minute)
		maxTTL := config.ParseDurationOr(adminCfg.SessionMaxTTL, 8*time.Hour)

		system, err := runner.StartSystem(logger)
		if err != nil {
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

		var ledgerSvc *economy.LedgerService
		if db := store.Database(); db != nil {
			lCtx, lCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if lStore, lErr := economy.NewMongoStore(lCtx, db); lErr == nil {
				ledgerSvc, _ = economy.NewLedgerService(lStore, nil)
			}
			lCancel()
		}

		useTLS := adminCfg.TLSCert != "" && adminCfg.TLSKey != ""
		console, err := internal.NewServer(internal.ServerOptions{
			Store:                 store,
			Sessions:              sessions,
			Limiter:               limiter,
			Auth:                  authBackend,
			Cluster:               clusterBackend,
			Ledger:                ledgerSvc,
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

		if err := runner.ServeHTTP(runner.HTTPServerOptions{
			Name:    "admin governance console",
			Addr:    adminCfg.Addr,
			Handler: console.Handler(),
			TLSCert: adminCfg.TLSCert,
			TLSKey:  adminCfg.TLSKey,
			Logger:  logger,
			StartFields: []any{
				"requireMfa", adminCfg.RequireMFA,
				"approvalGoldThreshold", adminCfg.ApprovalGoldThreshold,
			},
		}); err != nil {
			panic(err)
		}
	})
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
