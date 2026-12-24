package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/mongo_helper"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/runner"
	trade "grain_game/apps/trade/internal"
	pbi "grain_game/proto/gen/inner"
)

type tradeActor struct {
	grain.BaseActor
	store trade.TradeStore
	svc   *trade.TradeService
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func (a *tradeActor) Started() error {
	svc := trade.NewTradeService(nil)
	if a.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := svc.AttachStore(ctx, a.store); err != nil && a.Logger() != nil {
			a.Logger().Error("trade store load failed", "err", err)
		}
	}
	a.svc = svc
	a.rpc = trade.NewRPCDispatcher(svc)
	return nil
}
func (a *tradeActor) PreStop() {
	if a.svc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = a.svc.Flush(ctx)
	}
}
func (a *tradeActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(trade.DispatchServiceRPC(a.rpc, env))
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
		var store trade.TradeStore
		if client != nil {
			defer func() { _ = client.Disconnect(context.Background()) }()
			store = trade.NewMongoTradeStore(db)
		}
		system, err := grain.NewSystem(
			config.Get().GetApp(),
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),
			grain.WithKind(common.TradeKind, func() grain.Actor { return &tradeActor{store: store} }, grain.WithIdleTimeout(5*time.Minute)),
		)
		if err != nil {
			panic(err)
		}
		if err = system.Start(context.Background()); err != nil {
			panic(err)
		}
		defer metrics.Start(system)()
		if err = runner.WaitStop(system); err != nil {
			panic(err)
		}
	})
}
