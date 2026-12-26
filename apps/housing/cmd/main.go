package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
	housing "grain_game/apps/housing/internal"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/mongo_helper"
	"grain_game/apps/shared/runner"
)

const (
	housingMongoInitTimeout = 10 * time.Second
	estateActorIdleTimeout  = 5 * time.Minute
)

func main() {
	runner.Run(func(logger *slog.Logger) {
		ctx, cancel := context.WithTimeout(context.Background(), housingMongoInitTimeout)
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
		system, err := runner.StartSystem(logger,
			grain.WithKind(common.EstateKind, func() grain.Actor { return housing.NewEstateActor(store) }, grain.WithIdleTimeout(estateActorIdleTimeout)),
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
