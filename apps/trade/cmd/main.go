package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/runner"
	trade "grain_game/apps/trade/internal"
	pbi "grain_game/proto/gen/inner"
)

type tradeActor struct {
	grain.BaseActor
	svc *trade.TradeService
}

func (*tradeActor) Started() {}
func (*tradeActor) PreStop() {}
func (a *tradeActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(trade.HandleServiceRPC(a.svc, env))
	}
}

func main() {
	runner.Run(func(logger *slog.Logger) {
		svc := trade.NewTradeService(nil)
		system, err := grain.NewSystem(
			config.Get().GetApp(),
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),
			grain.WithKind(common.TradeKind, func() grain.Actor { return &tradeActor{svc: svc} }, grain.WithIdleTimeout(5*time.Minute)),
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
