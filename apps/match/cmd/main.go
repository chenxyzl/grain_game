package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
	match "grain_game/apps/match/internal"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

type matchPoolActor struct {
	grain.BaseActor
	mode string
	svc  *match.MatchService
	rpc  *rpcx.Dispatcher[rpcx.ServiceCall]
}

func (a *matchPoolActor) Started() error {
	a.mode = common.ParseMatchPoolActorName(a.Self().Name())
	mgr := world.NewInstanceManager(nil)
	mgr.RegisterMap(world.MapTemplate{MapID: "arena_1", Name: "Arena", HalfCm: 6400, MaxPlayers: 4, IsInstance: true})
	mgr.RegisterMap(world.MapTemplate{MapID: "crypt_1", Name: "Crypt", HalfCm: 6400, MaxPlayers: 5, IsInstance: true})
	a.svc = match.NewMatchService(mgr, common.DefaultWorldID, 30*time.Second, nil)
	a.rpc = match.NewRPCDispatcher(a.svc)
	return nil
}
func (a *matchPoolActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(rpcx.DispatchServiceRPC(context.Background(), a.rpc, env, nil))
	}
}

func main() {
	runner.Run(func(logger *slog.Logger) {
		system, err := runner.StartSystem(logger,
			grain.WithKind(common.MatchPoolKind, func() grain.Actor { return &matchPoolActor{} }, grain.WithIdleTimeout(5*time.Minute)),
		)
		if err != nil {
			panic(err)
		}
		defer metrics.Start(system)()
		if err = runner.WaitStop(system); err != nil {
			panic(err)
		}
	})
}
