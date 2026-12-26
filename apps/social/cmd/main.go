package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/mongo_helper"
	"grain_game/apps/shared/runner"
	social "grain_game/apps/social/internal"
)

const (
	socialMongoInitTimeout = 10 * time.Second
	socialIndexTimeout     = 5 * time.Second
	socialActorIdleTimeout = 5 * time.Minute
)

func main() {
	runner.Run(func(logger *slog.Logger) {
		ctx, cancel := context.WithTimeout(context.Background(), socialMongoInitTimeout)
		client, db, err := mongo_helper.ConnectOptional(ctx)
		cancel()
		if err != nil {
			panic(err)
		}
		var store social.SocialStore
		if client != nil {
			defer func() { _ = client.Disconnect(context.Background()) }()
			mongoStore := social.NewMongoSocialStore(db)
			idxCtx, idxCancel := context.WithTimeout(context.Background(), socialIndexTimeout)
			idxErr := mongoStore.EnsureIndexes(idxCtx)
			idxCancel()
			if idxErr != nil {
				panic(idxErr)
			}
			store = mongoStore
		}
		system, err := runner.StartSystem(logger,
			grain.WithKind(common.FriendKind, func() grain.Actor { return social.NewFriendActor(store) }, grain.WithIdleTimeout(socialActorIdleTimeout)),
			grain.WithKind(common.PartyKind, social.NewPartyActor, grain.WithIdleTimeout(socialActorIdleTimeout)),
			grain.WithKind(common.GuildKind, func() grain.Actor { return social.NewGuildActor(store) }, grain.WithIdleTimeout(socialActorIdleTimeout)),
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
