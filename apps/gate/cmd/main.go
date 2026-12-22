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
		port := os.Getenv("GRAIN_GATE_PORT")
		if port == "" {
			port = "8080"
		}
		opts := buildWSOptions()
		_, err = system.Spawn(func() grain.Actor {
			return internal.NewWebsocketServerWithOptions(config.Get().GetGate().GetWsPath(), "127.0.0.1", port, opts)
		}, grain.WithKindName(common.WsServerKind))
		if err != nil {
			system.Logger().Error("failed to spawn websocket server", "err", err)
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

func buildWSOptions() internal.WSOptions {
	serverID := os.Getenv("GRAIN_GATE_SERVER_ID")
	if serverID == "" {
		serverID = config.Get().GetApp()
	}
	opts := internal.WSOptions{
		TLSCert:    os.Getenv("GRAIN_GATE_TLS_CERT"),
		TLSKey:     os.Getenv("GRAIN_GATE_TLS_KEY"),
		ServerID:   serverID,
		DirectMove: true,
	}
	if raw, ok := os.LookupEnv("GRAIN_GATE_DIRECT_MOVE"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			opts.DirectMove = b
		}
	}
	if raw := os.Getenv("GRAIN_GATE_HANDSHAKE_TIMEOUT"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			opts.HandshakeTimeout = d
		}
	}
	if authURL := os.Getenv("GRAIN_AUTH_URL"); authURL != "" {
		authCfg := config.Auth()
		var clientOpts []authclient.Option
		clientOpts = append(clientOpts, authclient.WithInternalToken(authCfg.InternalToken))
		if caPath := os.Getenv("GRAIN_AUTH_CA_CERT"); caPath != "" {
			caOpt, err := authclient.WithCACertFile(caPath)
			if err != nil {
				panic(err)
			}
			clientOpts = append(clientOpts, caOpt)
		}
		client, err := authclient.New(authURL, clientOpts...)
		if err != nil {
			panic(err)
		}
		opts.Verifier = client
		opts.AllowGuest = false
	} else {
		opts.AllowGuest = true
	}
	if cfgAllow := config.GateAllowGuest(); cfgAllow != nil {
		opts.AllowGuest = *cfgAllow
	}
	if raw, ok := os.LookupEnv("GRAIN_GATE_ALLOW_GUEST"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			opts.AllowGuest = b
		}
	}
	return opts
}
