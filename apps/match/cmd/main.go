package main

import (
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
	match "grain_game/apps/match/internal"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/runner"
)

const matchPoolIdleTimeout = 5 * time.Minute

func main() {
	runner.Run(func(logger *slog.Logger) {
		system, err := runner.StartSystem(logger,
			grain.WithKind(common.MatchPoolKind, match.NewMatchPoolActor, grain.WithIdleTimeout(matchPoolIdleTimeout)),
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
