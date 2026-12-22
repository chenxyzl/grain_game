package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
	housing "grain_game/apps/housing/internal"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/runner"
)

type estateActor struct {
	grain.BaseActor
	svc *housing.HousingService
}

func (*estateActor) Started()           {}
func (*estateActor) PreStop()           {}
func (*estateActor) Receive(grain.Context) {}

func main() {
	runner.Run(func(logger *slog.Logger) {
		svc := housing.NewHousingService(nil)
		opts := []grain.Option{
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),
			grain.WithKind(common.EstateKind, func() grain.Actor { return &estateActor{svc: svc} }, grain.WithIdleTimeout(5*time.Minute)),
		}
		system, err := grain.NewSystem(config.Get().GetApp(), opts...)
		if err != nil {
			panic(err)
		}
		system.Logger().Warn("housing system starting")
		if err = system.Start(context.Background()); err != nil {
			panic(err)
		}
		defer metrics.Start(system)()
		if err = runner.WaitStop(system); err != nil {
			panic(err)
		}
	})
}
