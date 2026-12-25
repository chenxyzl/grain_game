package main

import (
	"context"
	"grain_game/apps/gate/internal"
	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/runner"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
)

func main() {
	runner.Run(func(logger *slog.Logger) {
		//system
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
		//start
		system.Logger().Warn("system starting")
		if err = system.Start(context.Background()); err != nil {
			panic(err)
		}
		system.Logger().Warn("system started successfully")
		defer metrics.Start(system)()
		//
		gateCfg := config.GateConfig()
		host := gateCfg.Host
		if host == "" {
			host = "127.0.0.1"
		}
		port := gateCfg.Port
		if port == "" {
			port = "8080"
		}
		opts := buildGateOptions(gateCfg)
		_, err = system.Spawn(func() grain.Actor {
			return internal.NewGateServer(config.Get().GetGate().GetWsPath(), host, port, opts)
		}, grain.WithKindName(common.GateKind))
		if err != nil {
			system.Logger().Error("failed to spawn gate server", "err", err)
			_ = system.Shutdown(context.Background())
			panic(err)
		}
		//wait ctrl+c
		if err = runner.WaitStop(system); err != nil {
			system.Logger().Error("system stopped with error", "err", err)
			panic(err)
		}
		//
		system.Logger().Warn("system stopped successfully")
	})
}

func buildGateOptions(gateCfg config.GateSettings) internal.GateOptions {
	serverID := gateCfg.ServerID
	if serverID == "" {
		serverID = config.Get().GetApp()
	}
	directMove := true
	if gateCfg.DirectMove != nil {
		directMove = *gateCfg.DirectMove
	}
	opts := internal.GateOptions{
		TLSCert:        gateCfg.TLSCert,
		TLSKey:         gateCfg.TLSKey,
		PublicHost:     gateCfg.PublicHost,
		TCPPort:        gateCfg.TCPPort,
		KCPPort:        gateCfg.KCPPort,
		KCPKey:         gateCfg.KCPKey,
		ServerID:       serverID,
		DirectMove:     directMove,
		MaxConnections: gateCfg.MaxConnections,
		RateLimit: internal.RateLimitPolicy{
			RPS:        gateCfg.RateLimitRPS,
			Burst:      gateCfg.RateLimitBurst,
			MaxStrikes: gateCfg.RateLimitMaxStrikes,
		},
	}
	if gateCfg.DrainTimeout != "" {
		if d, err := time.ParseDuration(gateCfg.DrainTimeout); err == nil && d > 0 {
			opts.DrainTimeout = d
		}
	}
	if gateCfg.KCPFEC != "" {
		if dStr, pStr, ok := strings.Cut(gateCfg.KCPFEC, ","); ok {
			if d, err1 := strconv.Atoi(strings.TrimSpace(dStr)); err1 == nil && d >= 0 {
				if p, err2 := strconv.Atoi(strings.TrimSpace(pStr)); err2 == nil && p >= 0 {
					opts.KCPDataShards = d
					opts.KCPParityShards = p
				}
			}
		}
	}
	if gateCfg.HandshakeTimeout != "" {
		if d, err := time.ParseDuration(gateCfg.HandshakeTimeout); err == nil && d > 0 {
			opts.HandshakeTimeout = d
		}
	}
	if gateCfg.LeaseInterval != "" {
		if d, err := time.ParseDuration(gateCfg.LeaseInterval); err == nil && d > 0 {
			opts.LeaseCheckInterval = d
		}
	}
	if gateCfg.StatsInterval != "" {
		if d, err := time.ParseDuration(gateCfg.StatsInterval); err == nil && d > 0 {
			opts.StatsLogInterval = d
		}
	}
	if gateCfg.AllowGuest != nil {
		opts.AllowGuest = *gateCfg.AllowGuest
	}
	if gateCfg.AuthURL != "" {
		authCfg := config.Auth()
		var clientOpts []authclient.Option
		clientOpts = append(clientOpts, authclient.WithInternalToken(authCfg.InternalToken))
		if gateCfg.AuthCACert != "" {
			caOpt, err := authclient.WithCACertFile(gateCfg.AuthCACert)
			if err != nil {
				panic(err)
			}
			clientOpts = append(clientOpts, caOpt)
		}
		client, err := authclient.New(gateCfg.AuthURL, clientOpts...)
		if err != nil {
			panic(err)
		}
		opts.Verifier = client
		// Enabling formal Auth disables guest access unless explicitly overridden by GRAIN_GATE_ALLOW_GUEST.
		if _, explicit := os.LookupEnv("GRAIN_GATE_ALLOW_GUEST"); !explicit {
			opts.AllowGuest = false
		}
	}
	return opts
}
