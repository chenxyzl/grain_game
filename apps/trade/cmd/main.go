package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/economy"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/mongo_helper"
	"grain_game/apps/shared/runner"
	trade "grain_game/apps/trade/internal"
)

const (
	tradeMongoInitTimeout       = 10 * time.Second
	auctionShardIdleTimeout     = 5 * time.Minute
	tradeSessionIdleTimeout     = 2 * time.Minute
)

func main() {
	runner.Run(func(logger *slog.Logger) {
		ctx, cancel := context.WithTimeout(context.Background(), tradeMongoInitTimeout)
		client, db, err := mongo_helper.ConnectOptional(ctx)
		cancel()
		if err != nil {
			panic(err)
		}
		var store trade.TradeStore
		var ledger *economy.LedgerService
		if client != nil {
			defer func() { _ = client.Disconnect(context.Background()) }()
			store = trade.NewMongoTradeStore(db)
			lCtx, lCancel := context.WithTimeout(context.Background(), tradeMongoInitTimeout)
			lStore, lErr := economy.NewMongoStore(lCtx, db)
			lCancel()
			if lErr == nil {
				if lSvc, svcErr := economy.NewLedgerService(lStore, nil); svcErr == nil {
					ledger = lSvc
				}
			}
		}
		system, err := runner.StartSystem(logger,
			grain.WithKind(common.AuctionShardKind, func() grain.Actor { return trade.NewAuctionShardActor(store, ledger) }, grain.WithIdleTimeout(auctionShardIdleTimeout)),
			grain.WithKind(common.TradeSessionKind, func() grain.Actor { return trade.NewTradeSessionActor(store, ledger) }, grain.WithIdleTimeout(tradeSessionIdleTimeout)),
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
