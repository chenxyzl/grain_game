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
	"grain_game/apps/shared/mongo_helper"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/runner"
	pbi "grain_game/proto/gen/inner"
)

type estateActor struct {
	grain.BaseActor
	store housing.EstateStore
	svc   *housing.HousingService
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func (e *estateActor) Started() error {
	svc := housing.NewHousingService(nil)
	svc.RegisterPlot(housing.Plot{PlotID: "plot_frontier_1", WorldID: "w1", SceneID: "overworld", MinX: -600, MinY: 200, MaxX: 600, MaxY: 1400})
	svc.RegisterPlot(housing.Plot{PlotID: "plot_frontier_2", WorldID: "w1", SceneID: "overworld", MinX: 800, MinY: 200, MaxX: 2000, MaxY: 1400})
	if e.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := svc.AttachStore(ctx, e.store); err != nil && e.Logger() != nil {
			e.Logger().Error("housing store load failed", "err", err)
		}
	}
	e.svc = svc
	e.rpc = housing.NewRPCDispatcher(svc)
	return nil
}
func (e *estateActor) PreStop() {
	if e.svc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = e.svc.Flush(ctx)
	}
}
func (e *estateActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(housing.DispatchServiceRPC(e.rpc, env))
	}
}

func main() {
	runner.Run(func(logger *slog.Logger) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		client, db, err := mongo_helper.ConnectOptional(ctx)
		cancel()
		if err != nil {
			panic(err)
		}
		var store housing.EstateStore
		if client != nil {
			defer func() { _ = client.Disconnect(context.Background()) }()
			store = housing.NewMongoEstateStore(db)
		}
		opts := []grain.Option{
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),
			grain.WithKind(common.EstateKind, func() grain.Actor { return &estateActor{store: store} }, grain.WithIdleTimeout(5*time.Minute)),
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
