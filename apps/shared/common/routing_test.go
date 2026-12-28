package common

import "testing"

func TestWorldScopedKindAndShardedActorAddressing(t *testing.T) {
	if got := WorldScopedKind("", AvatarKind); got != AvatarKind {
		t.Fatalf("empty worldID should keep base kind, got %q", got)
	}
	if got := WorldScopedKind("s2", AvatarKind); got != "s2:avatar" {
		t.Fatalf("expected s2:avatar, got %q", got)
	}

	// Estate sharding
	est := EstateActorName("s2", "plot_frontier_1")
	if est != "s2:plot_frontier_1" {
		t.Fatalf("unexpected estate actor name: %q", est)
	}
	if EstateActorName("s1", est) != est {
		t.Fatalf("already-scoped estate ID must be preserved")
	}
	if w, p := ParseEstateActorName(est); w != "s2" || p != "plot_frontier_1" {
		t.Fatalf("ParseEstateActorName mismatch: w=%q p=%q", w, p)
	}

	// Social sharding
	if got := FriendActorName(1001); got != "c:1001" {
		t.Fatalf("unexpected friend actor name: %q", got)
	}
	if got := PartyActorName("p_1"); got != "party:p_1" || ParsePartyActorName(got) != "p_1" {
		t.Fatalf("unexpected party actor round-trip: %q", got)
	}
	if got := GuildActorName("g_9"); got != "guild:g_9" || ParseGuildActorName(got) != "g_9" {
		t.Fatalf("unexpected guild actor round-trip: %q", got)
	}

	// Match pool sharding
	mid := FormatMatchID("dungeon", 42)
	if mid != "dungeon_42" || ModeFromMatchID(mid) != "dungeon" || MatchPoolActorName(ModeFromMatchID(mid)) != "pool:dungeon" {
		t.Fatalf("unexpected match routing for %q", mid)
	}

	// Auction shard & trade session sharding
	shard := AuctionShardForItem(2, 9999)
	actor := AuctionShardActorName("s1", shard)
	if scope, gotShard, ok := ParseAuctionShardActorName(actor); !ok || scope != "s1" || gotShard != shard {
		t.Fatalf("ParseAuctionShardActorName failed: actor=%q scope=%q shard=%d ok=%v", actor, scope, gotShard, ok)
	}
	lid := FormatAuctionListingID("s1", shard, 7)
	if scope, gotShard, ok := ParseAuctionListingRoute(lid); !ok || scope != "s1" || gotShard != shard {
		t.Fatalf("ParseAuctionListingRoute failed: lid=%q scope=%q shard=%d ok=%v", lid, scope, gotShard, ok)
	}
	if TradeSessionActorName(2002, 1001) != "ts:1001_2002" || TradeSessionActorName(1001, 2002) != "ts:1001_2002" {
		t.Fatalf("expected symmetric TradeSessionActorName")
	}
	if CombatRegionActorName("") != CombatOverworldActorName || CombatRegionActorName("r_0_0") != "region:r_0_0" || CombatRegionActorName("region:r_0_0") != "region:r_0_0" {
		t.Fatalf("unexpected CombatRegionActorName results")
	}
	if RaidActorName("inst_42") != "raid:inst_42" || RaidActorName("raid:inst_42") != "raid:inst_42" {
		t.Fatalf("unexpected RaidActorName results")
	}
	if BattlefieldActorName("gw_1") != "bf:gw_1" || BattlefieldActorName("bf:gw_1") != "bf:gw_1" {
		t.Fatalf("unexpected BattlefieldActorName results")
	}
}
