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
	pbi "grain_game/proto/gen/inner"
)

type estateActor struct {
	grain.BaseActor
	svc *housing.HousingService
}

func (e *estateActor) Started() {
	svc := housing.NewHousingService(nil)
	svc.RegisterPlot(housing.Plot{PlotID: "plot_frontier_1", WorldID: "w1", SceneID: "overworld", MinX: -600, MinY: 200, MaxX: 600, MaxY: 1400})
	svc.RegisterPlot(housing.Plot{PlotID: "plot_frontier_2", WorldID: "w1", SceneID: "overworld", MinX: 800, MinY: 200, MaxX: 2000, MaxY: 1400})
	e.svc = svc
}
func (*estateActor) PreStop() {}
func (e *estateActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(housing.HandleServiceRPC(e.svc, env))
	}
}

func main() {
	runner.Run(func(logger *slog.Logger) {
		opts := []grain.Option{
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),
			grain.WithKind(common.EstateKind, func() grain.Actor { return &estateActor{} }, grain.WithIdleTimeout(5*time.Minute)),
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
