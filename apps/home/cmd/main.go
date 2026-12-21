package main

import (
	"context"
	"grain_game/apps/home/internal"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/runner"
	pbi "grain_game/proto/gen/inner"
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
			grain.WithKind(common.PlayerKind, func() grain.Actor { return internal.NewPlayer() }),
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
		system.PublishGlobal(&pbi.HomeOnline_Notify{})
		//wait ctrl+c
		if err = runner.WaitStop(system); err != nil {
			system.Logger().Error("system stopped with error", "err", err)
			panic(err)
		}
		//
		system.Logger().Warn("system stopped successfully")
	})
}
