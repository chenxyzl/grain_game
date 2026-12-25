package internal

import (
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/rpcmeta"
	"grain_game/proto/gen/ret"
)

const (
	chatChannelPrivate = "private"
	chatChannelParty   = "party"
	chatChannelGuild   = "guild"

	generatedPartyIDPrefix = "p_"
	generatedGuildIDPrefix = "g_"
)

// resolveServiceRoute computes the sharded (TargetKind, ActorName) for every peripheral service RPC
// without any monolithic "global" singleton bottleneck.
func resolveServiceRoute(spec rpcmeta.RouteSpec, charID identity.CharacterID, serverID string, req *ret.ReqPack) (kind, actorName string, errCode int32, errMsg string) {
	rpcID := ret.Rpc_Id(req.RpcId)
	switch spec.Target {
	case ret.RouteTarget_ROUTE_ESTATE:
		return resolveEstateRoute(rpcID, serverID, req.Data)
	case ret.RouteTarget_ROUTE_FRIEND:
		return resolveFriendRoute(rpcID, charID, req.Data)
	case ret.RouteTarget_ROUTE_PARTY:
		return resolvePartyRoute(rpcID, req.Data)
	case ret.RouteTarget_ROUTE_GUILD:
		return resolveGuildRoute(rpcID, req.Data)
	case ret.RouteTarget_ROUTE_MATCH_POOL:
		return resolveMatchPoolRoute(rpcID, req.Data)
	case ret.RouteTarget_ROUTE_AUCTION_SHARD:
		return resolveAuctionShardRoute(rpcID, serverID, req.Data)
	case ret.RouteTarget_ROUTE_TRADE_SESSION:
		return resolveTradeSessionRoute(charID, req.Data)
	default:
		return "", "", 404, "unknown service route target"
	}
}

func resolveEstateRoute(rpcID ret.Rpc_Id, serverID string, raw []byte) (string, string, int32, string) {
	var routeKey string
	switch rpcID {
	case ret.Rpc_ClaimPlot:
		var m ret.ClaimPlot_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.PlotId) == "" {
			return "", "", 400, "plot_id required"
		}
		routeKey = m.PlotId
	case ret.Rpc_VisitEstate:
		var m ret.VisitEstate_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.EstateId) == "" {
			return "", "", 400, "estate_id required"
		}
		routeKey = m.EstateId
	case ret.Rpc_GrantEstateAccess:
		var m ret.GrantEstateAccess_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.EstateId) == "" {
			return "", "", 400, "estate_id required"
		}
		routeKey = m.EstateId
	case ret.Rpc_PlaceStructure:
		var m ret.PlaceStructure_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.EstateId) == "" {
			return "", "", 400, "estate_id required"
		}
		routeKey = m.EstateId
	case ret.Rpc_MoveStructure:
		var m ret.MoveStructure_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.EstateId) == "" {
			return "", "", 400, "estate_id required"
		}
		routeKey = m.EstateId
	case ret.Rpc_DemolishStructure:
		var m ret.DemolishStructure_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.EstateId) == "" {
			return "", "", 400, "estate_id required"
		}
		routeKey = m.EstateId
	case ret.Rpc_ApplyBlueprint:
		var m ret.ApplyBlueprint_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.EstateId) == "" {
			return "", "", 400, "estate_id required"
		}
		routeKey = m.EstateId
	default:
		return "", "", 404, "unsupported estate rpc"
	}
	return common.EstateKind, common.EstateActorName(serverID, routeKey), 0, ""
}

func resolveFriendRoute(rpcID ret.Rpc_Id, charID identity.CharacterID, raw []byte) (string, string, int32, string) {
	if rpcID == ret.Rpc_SendChat {
		var m ret.SendChat_Request
		if proto.Unmarshal(raw, &m) != nil {
			return "", "", 400, "invalid chat request"
		}
		switch strings.TrimSpace(m.Channel) {
		case chatChannelPrivate:
			return common.FriendKind, common.FriendActorName(int64(charID)), 0, ""
		case chatChannelParty:
			if strings.TrimSpace(m.GroupId) == "" {
				return "", "", 400, "group_id required for party chat"
			}
			return common.PartyKind, common.PartyActorName(m.GroupId), 0, ""
		case chatChannelGuild:
			if strings.TrimSpace(m.GroupId) == "" {
				return "", "", 400, "group_id required for guild chat"
			}
			return common.GuildKind, common.GuildActorName(m.GroupId), 0, ""
		default:
			return "", "", 400, "invalid chat channel"
		}
	}
	return common.FriendKind, common.FriendActorName(int64(charID)), 0, ""
}

func resolvePartyRoute(rpcID ret.Rpc_Id, raw []byte) (string, string, int32, string) {
	var m ret.PartyOp_Request
	if len(raw) > 0 && proto.Unmarshal(raw, &m) != nil {
		return "", "", 400, "invalid party request"
	}
	pid := strings.TrimSpace(m.PartyId)
	if rpcID == ret.Rpc_CreateParty {
		if pid == "" {
			pid = generatedPartyIDPrefix + strconv.FormatInt(int64(idgen.Next()), 10)
		}
		return common.PartyKind, common.PartyActorName(pid), 0, ""
	}
	if pid == "" {
		return "", "", 400, "party_id required"
	}
	return common.PartyKind, common.PartyActorName(pid), 0, ""
}

func resolveGuildRoute(rpcID ret.Rpc_Id, raw []byte) (string, string, int32, string) {
	switch rpcID {
	case ret.Rpc_CreateGuild:
		var m ret.GuildCreate_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.Name) == "" {
			return "", "", 400, "guild name required"
		}
		gid := generatedGuildIDPrefix + strconv.FormatInt(int64(idgen.Next()), 10)
		return common.GuildKind, common.GuildActorName(gid), 0, ""
	case ret.Rpc_JoinGuild:
		var m ret.GuildJoin_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.GuildId) == "" {
			return "", "", 400, "guild_id required"
		}
		return common.GuildKind, common.GuildActorName(m.GuildId), 0, ""
	case ret.Rpc_ManageGuild:
		var m ret.GuildManage_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.GuildId) == "" {
			return "", "", 400, "guild_id required"
		}
		return common.GuildKind, common.GuildActorName(m.GuildId), 0, ""
	default:
		return "", "", 404, "unsupported guild rpc"
	}
}

func resolveMatchPoolRoute(rpcID ret.Rpc_Id, raw []byte) (string, string, int32, string) {
	switch rpcID {
	case ret.Rpc_EnqueueMatch:
		var m ret.EnqueueMatch_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.Mode) == "" {
			return "", "", 400, "mode required"
		}
		return common.MatchPoolKind, common.MatchPoolActorName(m.Mode), 0, ""
	case ret.Rpc_CancelMatch:
		var m ret.CancelMatch_Request
		if len(raw) > 0 && proto.Unmarshal(raw, &m) != nil {
			return "", "", 400, "invalid cancel match request"
		}
		return common.MatchPoolKind, common.MatchPoolActorName(m.Mode), 0, ""
	case ret.Rpc_SettleMatch:
		var m ret.SettleMatch_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.MatchId) == "" {
			return "", "", 400, "match_id required"
		}
		return common.MatchPoolKind, common.MatchPoolActorName(common.ModeFromMatchID(m.MatchId)), 0, ""
	default:
		return "", "", 404, "unsupported match rpc"
	}
}

func resolveAuctionShardRoute(rpcID ret.Rpc_Id, serverID string, raw []byte) (string, string, int32, string) {
	switch rpcID {
	case ret.Rpc_ListAuction:
		var m ret.ListAuction_Request
		if proto.Unmarshal(raw, &m) != nil || m.ItemUid <= 0 {
			return "", "", 400, "item_uid required"
		}
		scope := strings.TrimSpace(m.ScopeId)
		if scope == "" {
			scope = strings.TrimSpace(serverID)
		}
		shard := common.AuctionShardForItem(m.ItemCategory, m.ItemUid)
		return common.AuctionShardKind, common.AuctionShardActorName(scope, shard), 0, ""
	case ret.Rpc_CancelAuction:
		var m ret.CancelAuction_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.ListingId) == "" {
			return "", "", 400, "listing_id required"
		}
		scope, shard, ok := common.ParseAuctionListingRoute(m.ListingId)
		if !ok {
			return "", "", 400, "invalid sharded listing_id"
		}
		return common.AuctionShardKind, common.AuctionShardActorName(scope, shard), 0, ""
	case ret.Rpc_BuyoutAuction:
		var m ret.BuyoutAuction_Request
		if proto.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.ListingId) == "" {
			return "", "", 400, "listing_id required"
		}
		scope, shard, ok := common.ParseAuctionListingRoute(m.ListingId)
		if !ok {
			return "", "", 400, "invalid sharded listing_id"
		}
		return common.AuctionShardKind, common.AuctionShardActorName(scope, shard), 0, ""
	default:
		return "", "", 404, "unsupported auction rpc"
	}
}

func resolveTradeSessionRoute(charID identity.CharacterID, raw []byte) (string, string, int32, string) {
	var m ret.DirectTrade_Request
	if proto.Unmarshal(raw, &m) != nil || m.PartnerId <= 0 {
		return "", "", 400, "partner_id required"
	}
	return common.TradeSessionKind, common.TradeSessionActorName(int64(charID), m.PartnerId), 0, ""
}
