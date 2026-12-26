package trade

import (
	"context"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	"grain_game/proto/gen/ret"
)

var errUnsupportedTradeActorRPC = rpcx.BadRequest("trade rpc not supported by target actor")

type unsupportedTradeRPC struct{}

func (unsupportedTradeRPC) ListAuction(context.Context, rpcx.ServiceCall, *ret.ListAuction_Request) (*ret.ListAuction_Reply, error) {
	return nil, errUnsupportedTradeActorRPC
}
func (unsupportedTradeRPC) CancelAuction(context.Context, rpcx.ServiceCall, *ret.CancelAuction_Request) (*ret.CancelAuction_Reply, error) {
	return nil, errUnsupportedTradeActorRPC
}
func (unsupportedTradeRPC) BuyoutAuction(context.Context, rpcx.ServiceCall, *ret.BuyoutAuction_Request) (*ret.BuyoutAuction_Reply, error) {
	return nil, errUnsupportedTradeActorRPC
}
func (unsupportedTradeRPC) DirectTrade(context.Context, rpcx.ServiceCall, *ret.DirectTrade_Request) (*ret.DirectTrade_Reply, error) {
	return nil, errUnsupportedTradeActorRPC
}

// --- AuctionShardActor RPC ---

type auctionShardRPC struct {
	unsupportedTradeRPC
	shard *AuctionShard
}

var _ rpcx.TradeServiceServer[rpcx.ServiceCall] = auctionShardRPC{}

func newAuctionShardRPCDispatcher(shard *AuctionShard) *rpcx.Dispatcher[rpcx.ServiceCall] {
	d := rpcx.NewDispatcher[rpcx.ServiceCall]()
	rpcx.BindTradeService(d, auctionShardRPC{shard: shard})
	return d
}

func (a auctionShardRPC) ListAuction(_ context.Context, call rpcx.ServiceCall, req *ret.ListAuction_Request) (*ret.ListAuction_Reply, error) {
	if req.ItemUid <= 0 || req.PriceGold <= 0 {
		return nil, rpcx.BadRequest("item_uid and positive price_gold required")
	}
	l, err := a.shard.ListAuction(call.CharacterID, identity.ItemUID(req.ItemUid), req.PriceGold)
	if err != nil {
		return nil, err
	}
	return &ret.ListAuction_Reply{ListingId: l.ListingID}, nil
}

func (a auctionShardRPC) CancelAuction(_ context.Context, call rpcx.ServiceCall, req *ret.CancelAuction_Request) (*ret.CancelAuction_Reply, error) {
	if req.ListingId == "" {
		return nil, rpcx.BadRequest("listing_id required")
	}
	if err := a.shard.CancelListing(call.CharacterID, req.ListingId); err != nil {
		return nil, err
	}
	return &ret.CancelAuction_Reply{}, nil
}

func (a auctionShardRPC) BuyoutAuction(_ context.Context, call rpcx.ServiceCall, req *ret.BuyoutAuction_Request) (*ret.BuyoutAuction_Reply, error) {
	if req.ListingId == "" {
		return nil, rpcx.BadRequest("listing_id required")
	}
	if err := a.shard.Buyout(call.CharacterID, req.ListingId); err != nil {
		return nil, err
	}
	return &ret.BuyoutAuction_Reply{}, nil
}

// --- TradeSessionActor RPC ---

type tradeSessionRPC struct {
	unsupportedTradeRPC
	session *TradeSession
}

var _ rpcx.TradeServiceServer[rpcx.ServiceCall] = tradeSessionRPC{}

func newTradeSessionRPCDispatcher(session *TradeSession) *rpcx.Dispatcher[rpcx.ServiceCall] {
	d := rpcx.NewDispatcher[rpcx.ServiceCall]()
	rpcx.BindTradeService(d, tradeSessionRPC{session: session})
	return d
}

func (t tradeSessionRPC) DirectTrade(_ context.Context, call rpcx.ServiceCall, req *ret.DirectTrade_Request) (*ret.DirectTrade_Reply, error) {
	if req.PartnerId <= 0 {
		return nil, rpcx.BadRequest("partner_id required")
	}
	myItems := make([]identity.ItemUID, len(req.MyItems))
	for i, id := range req.MyItems {
		myItems[i] = identity.ItemUID(id)
	}
	partnerItems := make([]identity.ItemUID, len(req.PartnerItems))
	for i, id := range req.PartnerItems {
		partnerItems[i] = identity.ItemUID(id)
	}
	if err := t.session.DirectTrade(call.CharacterID, identity.CharacterID(req.PartnerId), myItems, req.MyGold, partnerItems, req.PartnerGold); err != nil {
		return nil, err
	}
	return &ret.DirectTrade_Reply{}, nil
}
