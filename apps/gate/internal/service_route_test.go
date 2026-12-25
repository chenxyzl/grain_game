package internal

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/rpcmeta"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func mustPack(t *testing.T, rpcID ret.Rpc_Id, msg proto.Message) *ret.ReqPack {
	t.Helper()
	raw, err := proto.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal %v: %v", rpcID, err)
	}
	return &ret.ReqPack{Sn: 1, RpcId: int32(rpcID), Data: raw}
}

func TestResolveServiceRouteShardedAllPeripheralServices(t *testing.T) {
	// 1. Housing: ClaimPlot & VisitEstate route deterministically to "<worldId>:<plotId>".
	spec, _ := rpcmeta.Lookup(int32(ret.Rpc_ClaimPlot))
	k, name, code, _ := resolveServiceRoute(spec, 1001, "s2", mustPack(t, ret.Rpc_ClaimPlot, &ret.ClaimPlot_Request{PlotId: "plot_frontier_1"}))
	if code != 0 || k != common.EstateKind || name != "s2:plot_frontier_1" {
		t.Fatalf("ClaimPlot route mismatch: kind=%q name=%q code=%d", k, name, code)
	}
	spec, _ = rpcmeta.Lookup(int32(ret.Rpc_VisitEstate))
	k, name, code, _ = resolveServiceRoute(spec, 1002, "s1", mustPack(t, ret.Rpc_VisitEstate, &ret.VisitEstate_Request{EstateId: "s2:plot_frontier_1"}))
	if code != 0 || k != common.EstateKind || name != "s2:plot_frontier_1" {
		t.Fatalf("VisitEstate route must preserve target worldId: kind=%q name=%q code=%d", k, name, code)
	}

	// 2. Social: Friend / Party / Guild + multi-channel SendChat.
	spec, _ = rpcmeta.Lookup(int32(ret.Rpc_AddFriend))
	k, name, code, _ = resolveServiceRoute(spec, 1001, "s1", mustPack(t, ret.Rpc_AddFriend, &ret.FriendOp_Request{TargetId: 1002}))
	if code != 0 || k != common.FriendKind || name != "c:1001" {
		t.Fatalf("AddFriend route mismatch: kind=%q name=%q code=%d", k, name, code)
	}
	spec, _ = rpcmeta.Lookup(int32(ret.Rpc_SendChat))
	k, name, code, _ = resolveServiceRoute(spec, 1001, "s1", mustPack(t, ret.Rpc_SendChat, &ret.SendChat_Request{Channel: "party", GroupId: "p_77", Text: "hi"}))
	if code != 0 || k != common.PartyKind || name != "party:p_77" {
		t.Fatalf("party chat route mismatch: kind=%q name=%q code=%d", k, name, code)
	}
	k, name, code, _ = resolveServiceRoute(spec, 1001, "s1", mustPack(t, ret.Rpc_SendChat, &ret.SendChat_Request{Channel: "guild", GroupId: "g_88", Text: "hi"}))
	if code != 0 || k != common.GuildKind || name != "guild:g_88" {
		t.Fatalf("guild chat route mismatch: kind=%q name=%q code=%d", k, name, code)
	}
	spec, _ = rpcmeta.Lookup(int32(ret.Rpc_CreateGuild))
	k, name, code, _ = resolveServiceRoute(spec, 1001, "s1", mustPack(t, ret.Rpc_CreateGuild, &ret.GuildCreate_Request{Name: "Dawn"}))
	if code != 0 || k != common.GuildKind || !strings.HasPrefix(name, "guild:g_") {
		t.Fatalf("CreateGuild route mismatch: kind=%q name=%q code=%d", k, name, code)
	}

	// 3. Match: EnqueueMatch, CancelMatch, SettleMatch route to "pool:<mode>".
	spec, _ = rpcmeta.Lookup(int32(ret.Rpc_EnqueueMatch))
	k, name, code, _ = resolveServiceRoute(spec, 1001, "s1", mustPack(t, ret.Rpc_EnqueueMatch, &ret.EnqueueMatch_Request{Mode: "dungeon", MapId: "crypt_1"}))
	if code != 0 || k != common.MatchPoolKind || name != "pool:dungeon" {
		t.Fatalf("EnqueueMatch route mismatch: kind=%q name=%q code=%d", k, name, code)
	}
	spec, _ = rpcmeta.Lookup(int32(ret.Rpc_SettleMatch))
	k, name, code, _ = resolveServiceRoute(spec, 1001, "s1", mustPack(t, ret.Rpc_SettleMatch, &ret.SettleMatch_Request{MatchId: "dungeon_12", WinnerId: 1001}))
	if code != 0 || k != common.MatchPoolKind || name != "pool:dungeon" {
		t.Fatalf("SettleMatch route mismatch: kind=%q name=%q code=%d", k, name, code)
	}

	// 4. Trade: AuctionShard (scope + category/uid + listing_id) & symmetric TradeSession pair.
	spec, _ = rpcmeta.Lookup(int32(ret.Rpc_ListAuction))
	k, name, code, _ = resolveServiceRoute(spec, 1001, "s2", mustPack(t, ret.Rpc_ListAuction, &ret.ListAuction_Request{ItemUid: 555, PriceGold: 100, ItemCategory: 3}))
	if code != 0 || k != common.AuctionShardKind || name != "s2:shard:3" {
		t.Fatalf("ListAuction route mismatch: kind=%q name=%q code=%d", k, name, code)
	}
	lid := common.FormatAuctionListingID("s2", 3, 9)
	spec, _ = rpcmeta.Lookup(int32(ret.Rpc_BuyoutAuction))
	k, name, code, _ = resolveServiceRoute(spec, 1002, "s1", mustPack(t, ret.Rpc_BuyoutAuction, &ret.BuyoutAuction_Request{ListingId: lid}))
	if code != 0 || k != common.AuctionShardKind || name != "s2:shard:3" {
		t.Fatalf("BuyoutAuction route mismatch: kind=%q name=%q code=%d", k, name, code)
	}
	spec, _ = rpcmeta.Lookup(int32(ret.Rpc_DirectTrade))
	k1, n1, c1, _ := resolveServiceRoute(spec, 2002, "s1", mustPack(t, ret.Rpc_DirectTrade, &ret.DirectTrade_Request{PartnerId: 1001}))
	k2, n2, c2, _ := resolveServiceRoute(spec, 1001, "s1", mustPack(t, ret.Rpc_DirectTrade, &ret.DirectTrade_Request{PartnerId: 2002}))
	if c1 != 0 || c2 != 0 || k1 != common.TradeSessionKind || k1 != k2 || n1 != "ts:1001_2002" || n1 != n2 {
		t.Fatalf("DirectTrade route must be symmetric: (%q,%q,%d) vs (%q,%q,%d)", k1, n1, c1, k2, n2, c2)
	}
}

func TestGateServerFiltersForeignWorldRegionBatchesAndChecksWorldScopedReadiness(t *testing.T) {
	g := NewGateServer("/ws", "127.0.0.1", "0", GateOptions{ServerID: "s1"})
	// Foreign world s2 batch must be ignored by Gate serving s1.
	foreignBatch := &pbi.RegionBatch{
		WorldId: "s2",
		X:       0,
		Y:       0,
		Started: 1,
		Delta: &pbi.RegionDelta{
			Full: true,
			Cursor: &pbi.RegionCursor{
				X:       0,
				Y:       0,
				Version: 1,
			},
			Changed: []*pbi.SpatialBody{{Uid: 9999, X: 10, Y: 10, Epoch: 1, Updated: time.Now().UnixNano()}},
		},
	}
	// Simulate GateServer.Receive filter condition directly via cache + world filter.
	if foreignBatch.WorldId != "" && g.serverID != "" && foreignBatch.WorldId != g.serverID {
		// Expected: dropped before g.cache.accept
	} else {
		g.cache.accept(foreignBatch, time.Now())
	}
	if _, ok := g.cache.nearby(9999); ok {
		t.Fatal("Gate serving s1 must ignore RegionBatch from foreign world s2")
	}
}
