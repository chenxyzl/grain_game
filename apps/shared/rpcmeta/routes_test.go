package rpcmeta

import (
	"testing"

	"grain_game/proto/gen/ret"
)

func TestGeneratedRoutesIntegrity(t *testing.T) {
	all := All()
	if len(all) == 0 {
		t.Fatal("expected generated route specs")
	}
	seen := make(map[int32]string, len(all))
	for _, spec := range all {
		if spec.ID <= 0 {
			t.Fatalf("invalid rpc id: %+v", spec)
		}
		if prev, dup := seen[spec.ID]; dup {
			t.Fatalf("duplicate rpc id %d: %s vs %s", spec.ID, prev, spec.Name)
		}
		seen[spec.ID] = spec.Name
		if spec.TargetKind == "" {
			t.Fatalf("rpc %s (%d) missing TargetKind", spec.Name, spec.ID)
		}
		switch spec.Target {
		case ret.RouteTarget_ROUTE_ESTATE,
			ret.RouteTarget_ROUTE_FRIEND,
			ret.RouteTarget_ROUTE_PARTY,
			ret.RouteTarget_ROUTE_GUILD,
			ret.RouteTarget_ROUTE_MATCH_POOL,
			ret.RouteTarget_ROUTE_AUCTION_SHARD,
			ret.RouteTarget_ROUTE_TRADE_SESSION:
			if spec.ActorName == "global" {
				t.Fatalf("peripheral service rpc %s (%d) must not use singleton actor_name \"global\"", spec.Name, spec.ID)
			}
			if spec.RouteKeyField == "" {
				t.Fatalf("sharded peripheral service rpc %s (%d) must declare route_key_field", spec.Name, spec.ID)
			}
		}
		got, ok := Lookup(spec.ID)
		if !ok || got.Name != spec.Name {
			t.Fatalf("Lookup(%d) mismatch: got=%+v ok=%v", spec.ID, got, ok)
		}
	}

	// Spot-check critical generated metadata policies.
	if !IsImmediateFlush(int32(ret.Rpc_EquipItem)) || !IsImmediateFlush(int32(ret.Rpc_ClaimMail)) {
		t.Fatal("expected EquipItem and ClaimMail to require immediate flush")
	}
	if IsImmediateFlush(int32(ret.Rpc_GetInventory)) {
		t.Fatal("GetInventory should not require immediate flush")
	}
	if !IsRetryable(int32(ret.Rpc_GetUserInfo)) || !IsRetryable(int32(ret.Rpc_GetRank)) {
		t.Fatal("expected GetUserInfo and GetRank to be retryable")
	}
}
