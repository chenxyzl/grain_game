package scene

import (
	"testing"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

func TestRegionInterestPruningZeroPushWhenUnsubscribedAndTTLExpiry(t *testing.T) {
	now := time.Now()
	reg := &regionActor{
		worldID:  "world-1",
		capacity: 16,
		policy:   policy{half: 6400, safe: 32, regionInterestPruning: true},
		feed:     areaFeed{key: point{X: 0, Y: 0}},
	}
	// Before any Gate reports interest, pruning stays passive so standalone tests/nodes keep working.
	if reg.shouldPruneBroadcast(now) {
		t.Fatalf("expected passive mode before any Gate reports interest")
	}

	// Gate 101 reports interest in a different region (r:2:0) -> r:0:0 must be pruned (0 push).
	reg.applyGateInterest(&pbi.RegionInterestSync{
		GateNodeId: 101,
		WorldId:    "world-1",
		RegionKeys: []string{world.CanonicalRegionKey(point{X: 2, Y: 0})},
	}, now)
	if !reg.shouldPruneBroadcast(now) {
		t.Fatalf("expected unsubscribed region r:0:0 to be pruned when live Gate only watches r:2:0")
	}

	// Gate 101 moves a player into r:0:0 neighborhood -> resumes publishing immediately.
	reg.applyGateInterest(&pbi.RegionInterestSync{
		GateNodeId: 101,
		WorldId:    "world-1",
		RegionKeys: []string{world.CanonicalRegionKey(point{X: 0, Y: 0}), world.CanonicalRegionKey(point{X: 1, Y: 0})},
	}, now.Add(time.Second))
	if reg.shouldPruneBroadcast(now.Add(time.Second)) {
		t.Fatalf("expected subscribed region r:0:0 to publish")
	}

	// Gate 101 unsubscribes r:0:0 (all players left) -> pruned again.
	reg.applyGateInterest(&pbi.RegionInterestSync{
		GateNodeId: 101,
		WorldId:    "world-1",
		RegionKeys: nil,
	}, now.Add(2*time.Second))
	if !reg.shouldPruneBroadcast(now.Add(2 * time.Second)) {
		t.Fatalf("expected empty subscription from live Gate to prune cold region")
	}

	// After gateInterestTTL passes with no heartbeat from Gate 101, stale Gate is purged cleanly.
	afterTTL := now.Add(2*time.Second + gateInterestTTL + time.Second)
	if reg.shouldPruneBroadcast(afterTTL) {
		t.Fatalf("expected expired Gate entry to be evicted cleanly")
	}
	if len(reg.knownGates) != 0 || len(reg.gateInterests) != 0 {
		t.Fatalf("expected empty gate tables after TTL expiry, got known=%d interested=%d", len(reg.knownGates), len(reg.gateInterests))
	}
}
