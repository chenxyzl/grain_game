package trade

import (
	"context"
	"strconv"
	"strings"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/economy"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	pbi "grain_game/proto/gen/inner"
)

// AuctionShardActor 独占单个 (scopeID, shard) 拍卖行分片的挂单与成交状态（无锁）。
type AuctionShardActor struct {
	grain.BaseActor
	store  TradeStore
	ledger *economy.LedgerService
	shard  *AuctionShard
	rpc    *rpcx.Dispatcher[rpcx.ServiceCall]
}

func NewAuctionShardActor(store TradeStore, ledger *economy.LedgerService) grain.Actor {
	return &AuctionShardActor{store: store, ledger: ledger}
}

func (a *AuctionShardActor) Started() error {
	scopeID, shardIdx, ok := common.ParseAuctionShardActorName(a.Self().Name())
	if !ok {
		scopeID, shardIdx = common.DefaultTradeScope, 0
	}
	shard := NewAuctionShard(scopeID, shardIdx, nil)
	shard.SetLedger(a.ledger)
	if a.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), actorLoadTimeout)
		err := shard.AttachStore(ctx, a.store)
		cancel()
		if err != nil && a.Logger() != nil {
			a.Logger().Error("auction shard store load failed", "scope", scopeID, "shard", shardIdx, "err", err)
		}
	}
	a.shard = shard
	a.rpc = newAuctionShardRPCDispatcher(shard)
	return nil
}

func (a *AuctionShardActor) PreStop() {
	if a.shard != nil {
		ctx, cancel := context.WithTimeout(context.Background(), actorFlushTimeout)
		defer cancel()
		_ = a.shard.Flush(ctx)
	}
}

func (a *AuctionShardActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(rpcx.DispatchServiceRPC(context.Background(), a.rpc, env, nil))
	}
}

// TradeSessionActor 独占一对玩家之间的面对面担保交易会话（无锁）。
type TradeSessionActor struct {
	grain.BaseActor
	store   TradeStore
	ledger  *economy.LedgerService
	session *TradeSession
	rpc     *rpcx.Dispatcher[rpcx.ServiceCall]
}

func NewTradeSessionActor(store TradeStore, ledger *economy.LedgerService) grain.Actor {
	return &TradeSessionActor{store: store, ledger: ledger}
}

func parseTradeSessionPair(actorName string) (identity.CharacterID, identity.CharacterID) {
	rest := strings.TrimPrefix(strings.TrimSpace(actorName), tradeSessionPrefix)
	aStr, bStr, ok := strings.Cut(rest, tradeSessionSep)
	if !ok {
		return 0, 0
	}
	a, _ := strconv.ParseInt(aStr, 10, 64)
	b, _ := strconv.ParseInt(bStr, 10, 64)
	return identity.CharacterID(a), identity.CharacterID(b)
}

func (a *TradeSessionActor) Started() error {
	session := NewTradeSession()
	session.SetLedger(a.ledger)
	if a.store != nil {
		charA, charB := parseTradeSessionPair(a.Self().Name())
		ctx, cancel := context.WithTimeout(context.Background(), actorLoadTimeout)
		err := session.AttachStore(ctx, a.store, charA, charB)
		cancel()
		if err != nil && a.Logger() != nil {
			a.Logger().Error("trade session store load failed", "actor", a.Self().Name(), "err", err)
		}
	}
	a.session = session
	a.rpc = newTradeSessionRPCDispatcher(session)
	return nil
}

func (a *TradeSessionActor) PreStop() {
	if a.session != nil {
		ctx, cancel := context.WithTimeout(context.Background(), actorFlushTimeout)
		defer cancel()
		_ = a.session.Flush(ctx)
	}
}

func (a *TradeSessionActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(rpcx.DispatchServiceRPC(context.Background(), a.rpc, env, nil))
	}
}
