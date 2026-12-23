package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
	match "grain_game/apps/match/internal"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

type matchActor struct {
	grain.BaseActor
	svc *match.MatchService
}

func (*matchActor) Started() {}
func (*matchActor) PreStop() {}
func (a *matchActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(match.HandleServiceRPC(a.svc, env))
	}
}

func main() {
	runner.Run(func(logger *slog.Logger) {
		mgr := world.NewInstanceManager(nil)
		mgr.RegisterMap(world.MapTemplate{MapID: "arena_1", Name: "Arena", HalfCm: 6400, MaxPlayers: 4, IsInstance: true})
		mgr.RegisterMap(world.MapTemplate{MapID: "crypt_1", Name: "Crypt", HalfCm: 6400, MaxPlayers: 5, IsInstance: true})
		svc := match.NewMatchService(mgr, "w1", 30*time.Second, nil)

		system, err := grain.NewSystem(
			config.Get().GetApp(),
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),
			grain.WithKind(common.MatchKind, func() grain.Actor { return &matchActor{svc: svc} }, grain.WithIdleTimeout(5*time.Minute)),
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
