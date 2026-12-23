package trade

import (
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func HandleServiceRPC(svc *TradeService, env *pbi.ServiceRPC) *ret.ReplyPack {
	if env == nil || env.Req == nil {
		return &ret.ReplyPack{Code: 400, Msg: "invalid request"}
	}
	reply := &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId}
	actor := identity.CharacterID(env.CharacterId)
	if actor <= 0 {
		reply.Code = 403
		reply.Msg = "character not selected"
		return reply
	}
	var out proto.Message
	var err error
	switch ret.Rpc_Id(env.Req.RpcId) {
	case ret.Rpc_ListAuction:
		var req ret.ListAuction_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.ItemUid == "" || req.PriceGold <= 0 {
			reply.Code = 400
			return reply
		}
		var l *Listing
		l, err = svc.ListAuction(actor, req.ItemUid, req.PriceGold)
		if err == nil {
			out = &ret.ListAuction_Reply{ListingId: l.ListingID}
		}
	case ret.Rpc_CancelAuction:
		var req ret.CancelAuction_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.ListingId == "" {
			reply.Code = 400
			return reply
		}
		err = svc.CancelListing(actor, req.ListingId)
		out = &ret.CancelAuction_Reply{}
	case ret.Rpc_BuyoutAuction:
		var req ret.BuyoutAuction_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.ListingId == "" {
			reply.Code = 400
			return reply
		}
		err = svc.Buyout(actor, req.ListingId)
		out = &ret.BuyoutAuction_Reply{}
	case ret.Rpc_DirectTrade:
		var req ret.DirectTrade_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.PartnerId <= 0 {
			reply.Code = 400
			return reply
		}
		err = svc.DirectTrade(actor, identity.CharacterID(req.PartnerId), req.MyItems, req.MyGold, req.PartnerItems, req.PartnerGold)
		out = &ret.DirectTrade_Reply{}
	default:
		reply.Code = 404
		return reply
	}
	if err != nil {
		reply.Code = 409
		reply.Msg = err.Error()
		return reply
	}
	raw, mErr := proto.Marshal(out)
	if mErr != nil {
		reply.Code = 500
		return reply
	}
	reply.Data = raw
	return reply
}
