package main

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/mongo_helper"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/runner"
	trade "grain_game/apps/trade/internal"
	pbi "grain_game/proto/gen/inner"
)

type auctionShardActor struct {
	grain.BaseActor
	store trade.TradeStore
	svc   *trade.TradeService
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func (a *auctionShardActor) Started() error {
	scopeID, shard, ok := common.ParseAuctionShardActorName(a.Self().Name())
	if !ok {
		scopeID, shard = common.DefaultTradeScope, 0
	}
	svc := trade.NewTradeService(nil)
	svc.SetShardScope(scopeID, shard)
	if a.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := svc.AttachStoreForAuctionShard(ctx, a.store, scopeID, shard); err != nil && a.Logger() != nil {
			a.Logger().Error("auction shard store load failed", "scope", scopeID, "shard", shard, "err", err)
		}
	}
	a.svc = svc
	a.rpc = trade.NewRPCDispatcher(svc)
	return nil
}

func (a *auctionShardActor) PreStop() {
	if a.svc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = a.svc.Flush(ctx)
	}
}

func (a *auctionShardActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(trade.DispatchServiceRPC(a.rpc, env))
	}
}

type tradeSessionActor struct {
	grain.BaseActor
	store trade.TradeStore
	svc   *trade.TradeService
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func parseTradeSessionPair(actorName string) (identity.CharacterID, identity.CharacterID) {
	rest := strings.TrimPrefix(strings.TrimSpace(actorName), "ts:")
	aStr, bStr, ok := strings.Cut(rest, "_")
	if !ok {
		return 0, 0
	}
	a, _ := strconv.ParseInt(aStr, 10, 64)
	b, _ := strconv.ParseInt(bStr, 10, 64)
	return identity.CharacterID(a), identity.CharacterID(b)
}

func (a *tradeSessionActor) Started() error {
	svc := trade.NewTradeService(nil)
	if a.store != nil {
		charA, charB := parseTradeSessionPair(a.Self().Name())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := svc.AttachStoreForTradeSession(ctx, a.store, charA, charB); err != nil && a.Logger() != nil {
			a.Logger().Error("trade session store load failed", "actor", a.Self().Name(), "err", err)
		}
	}
	a.svc = svc
	a.rpc = trade.NewRPCDispatcher(svc)
	return nil
}

func (a *tradeSessionActor) PreStop() {
	if a.svc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = a.svc.Flush(ctx)
	}
}

func (a *tradeSessionActor) Receive(ctx grain.Context) {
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
			grain.WithKind(common.AuctionShardKind, func() grain.Actor { return &auctionShardActor{store: store} }, grain.WithIdleTimeout(5*time.Minute)),
			grain.WithKind(common.TradeSessionKind, func() grain.Actor { return &tradeSessionActor{store: store} }, grain.WithIdleTimeout(2*time.Minute)),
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
