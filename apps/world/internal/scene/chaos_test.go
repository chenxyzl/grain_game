package scene

import (
	"errors"
	"sync"
	"testing"

	"grain_game/apps/shared/world"
)

func TestC04ChaosCrossingPartitionAndNodeExit(t *testing.T) {
	coord := NewRegionShardCoordinator("world-east-1", "world-west-1", "world-standby-1")
	east := world.Point{X: 0, Y: 0}
	west := world.Point{X: -1, Y: 0}
	aEast, err := coord.Assign(east, "world-east-1")
	if err != nil {
		t.Fatal(err)
	}
	aWest, err := coord.Assign(west, "world-west-1")
	if err != nil {
		t.Fatal(err)
	}

	p := world.ID{Number: 1001}
	npc := world.ID{Number: 1, NPC: true}

	// Repeated boundary crossings between East and West
	for step := range 20 {
		if step%2 == 0 {
			if err := coord.CommitWrite("world-east-1", east, aEast.OwnerEpoch, p); err != nil {
				t.Fatal(err)
			}
			if err := coord.CommitWrite("world-east-1", east, aEast.OwnerEpoch, npc); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := coord.CommitWrite("world-west-1", west, aWest.OwnerEpoch, p); err != nil {
				t.Fatal(err)
			}
			if err := coord.CommitWrite("world-west-1", west, aWest.OwnerEpoch, npc); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Simulate West node crash/network partition -> Failover moves West to world-standby-1
	reassigned, elapsed, err := coord.FailoverNode("world-west-1")
	if err != nil || reassigned != 1 {
		t.Fatalf("failover failed: reassigned=%d err=%v", reassigned, err)
	}
	t.Logf("in-process failover reassigned=%d elapsed=%s", reassigned, elapsed)

	// Old crashed node attempting a delayed write MUST be rejected (zero double-writes!)
	if err := coord.CommitWrite("world-west-1", west, aWest.OwnerEpoch, p); !errors.Is(err, ErrStaleRegionOwner) {
		t.Fatalf("crashed old node must be fenced: got %v", err)
	}

	// New authoritative owner commits cleanly with zero ghost entities (only p and npc exist!)
	newWest, _ := coord.Assignment(west)
	if err := coord.CommitWrite(newWest.NodeID, west, newWest.OwnerEpoch, p); err != nil {
		t.Fatalf("new owner write failed: %v", err)
	}
	if coord.EntityCount() != 2 {
		t.Fatalf("expected exactly 2 entities (zero ghosts), got %d", coord.EntityCount())
	}
}

func TestC07HotspotIsolationRegionShardingSingleWriterAndRollback(t *testing.T) {
	coord := NewRegionShardCoordinator("world-1", "world-2", "world-hot-1")
	hotRegion := world.Point{X: 0, Y: 0}
	orig, err := coord.Assign(hotRegion, "world-1")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Failed migration to world-hot-1 rolls back cleanly to world-1 while rejecting stale writes!
	rolled, err := coord.MigrateRegion(hotRegion, "world-hot-1", true, func(from, to string, newEpoch uint64) error {
		// During migration, old writer is immediately fenced!
		if wErr := coord.CommitWrite(from, hotRegion, orig.OwnerEpoch, world.ID{Number: 1}); !errors.Is(wErr, ErrStaleRegionOwner) {
			t.Errorf("old writer was not fenced during migration: %v", wErr)
		}
		return errors.New("snapshot transfer interrupted")
	})
	if err == nil || rolled.NodeID != "world-1" || rolled.OwnerEpoch <= orig.OwnerEpoch {
		t.Fatalf("expected clean rollback to world-1 with bumped epoch, got %+v err=%v", rolled, err)
	}

	// 2. Successful hotspot isolation to dedicated world-hot-1
	isolated, err := coord.MigrateRegion(hotRegion, "world-hot-1", true, func(from, to string, newEpoch uint64) error {
		return nil
	})
	if err != nil || isolated.NodeID != "world-hot-1" || !isolated.Hotspot {
		t.Fatalf("hotspot isolation failed: %+v %v", isolated, err)
	}

	// 3. Concurrent write race between old node and new node -> ONLY new owner succeeds!
	var oldOK, newOK int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(2)
		go func(id uint64) {
			defer wg.Done()
			if coord.CommitWrite("world-1", hotRegion, rolled.OwnerEpoch, world.ID{Number: id}) == nil {
				mu.Lock()
				oldOK++
				mu.Unlock()
			}
		}(uint64(i + 1))
		go func(id uint64) {
			defer wg.Done()
			if coord.CommitWrite("world-hot-1", hotRegion, isolated.OwnerEpoch, world.ID{Number: id}) == nil {
				mu.Lock()
				newOK++
				mu.Unlock()
			}
		}(uint64(i + 1))
	}
	wg.Wait()
	if oldOK != 0 || newOK != 20 {
		t.Fatalf("single-writer invariant violated: oldOK=%d newOK=%d", oldOK, newOK)
	}
}
