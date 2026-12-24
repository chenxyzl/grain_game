package trade

import (
	"context"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type tradeRPC struct{ svc *TradeService }

var _ rpcx.TradeServiceServer[rpcx.ServiceCall] = tradeRPC{}

// NewRPCDispatcher builds the strongly-typed external RPC dispatcher owned by the TradeActor.
func NewRPCDispatcher(svc *TradeService) *rpcx.Dispatcher[rpcx.ServiceCall] {
	d := rpcx.NewDispatcher[rpcx.ServiceCall]()
	rpcx.BindTradeService(d, tradeRPC{svc: svc})
	return d
}

// DispatchServiceRPC dispatches a verified Gate ServiceRPC envelope through d.
func DispatchServiceRPC(d *rpcx.Dispatcher[rpcx.ServiceCall], env *pbi.ServiceRPC) *ret.ReplyPack {
	return rpcx.DispatchServiceRPC(context.Background(), d, env, nil)
}

func (t tradeRPC) ListAuction(_ context.Context, call rpcx.ServiceCall, req *ret.ListAuction_Request) (*ret.ListAuction_Reply, error) {
	if req.ItemUid <= 0 || req.PriceGold <= 0 {
		return nil, rpcx.BadRequest("item_uid and positive price_gold required")
	}
	l, err := t.svc.ListAuction(call.CharacterID, identity.ItemUID(req.ItemUid), req.PriceGold)
	if err != nil {
		return nil, err
	}
	return &ret.ListAuction_Reply{ListingId: l.ListingID}, nil
}

func (t tradeRPC) CancelAuction(_ context.Context, call rpcx.ServiceCall, req *ret.CancelAuction_Request) (*ret.CancelAuction_Reply, error) {
	if req.ListingId == "" {
		return nil, rpcx.BadRequest("listing_id required")
	}
	if err := t.svc.CancelListing(call.CharacterID, req.ListingId); err != nil {
		return nil, err
	}
	return &ret.CancelAuction_Reply{}, nil
}

func (t tradeRPC) BuyoutAuction(_ context.Context, call rpcx.ServiceCall, req *ret.BuyoutAuction_Request) (*ret.BuyoutAuction_Reply, error) {
	if req.ListingId == "" {
		return nil, rpcx.BadRequest("listing_id required")
	}
	if err := t.svc.Buyout(call.CharacterID, req.ListingId); err != nil {
		return nil, err
	}
	return &ret.BuyoutAuction_Reply{}, nil
}

func (t tradeRPC) DirectTrade(_ context.Context, call rpcx.ServiceCall, req *ret.DirectTrade_Request) (*ret.DirectTrade_Reply, error) {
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
	if err := t.svc.DirectTrade(call.CharacterID, identity.CharacterID(req.PartnerId), myItems, req.MyGold, partnerItems, req.PartnerGold); err != nil {
		return nil, err
	}
	return &ret.DirectTrade_Reply{}, nil
}
