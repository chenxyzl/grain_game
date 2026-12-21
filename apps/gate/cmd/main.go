package main

import (
	"context"
	"grain_game/apps/gate/internal"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/runner"
	"log/slog"

	"github.com/chenxyzl/grain"
)

func main() {
	runner.Run(func(logger *slog.Logger) {
		//system
		system, err := grain.NewSystem(
			config.Get().GetApp(),
			grain.WithLogger(logger),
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
		//
		_, err = system.Spawn(func() grain.Actor {
			return internal.NewWebsocketServer(config.Get().GetGate().GetWspath(), "127.0.0.1", "0")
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
