package world

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestWorldMapSceneInstanceIsolationSwitchAndRecycle(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	mgr := NewInstanceManager(func() time.Time { return now })
	mgr.RegisterMap(MapTemplate{MapID: "main", Name: "Overworld", HalfCm: 51200, MaxPlayers: 1000, IsInstance: false})
	mgr.RegisterMap(MapTemplate{MapID: "crypt", Name: "Crypt Dungeon", HalfCm: 6400, MaxPlayers: 5, IsInstance: true})

	inst1, err := mgr.CreateInstance("w1", "crypt", "")
	if err != nil {
		t.Fatal(err)
	}
	inst2, err := mgr.CreateInstance("w1", "crypt", "")
	if err != nil {
		t.Fatal(err)
	}
	if inst1.SceneID == inst2.SceneID {
		t.Fatal("expected distinct instance IDs")
	}

	// Verify RegionAddress isolates instances at the exact same coordinates
	a1 := inst1.RegionAddr(Point{X: 100, Y: 100})
	a2 := inst2.RegionAddr(Point{X: 100, Y: 100})
	if a1.String() == a2.String() {
		t.Fatalf("region addresses collided across instances: %s", a1)
	}
	if parsed, err := ParseRegionAddress(a1.String()); err != nil || parsed != a1 {
		t.Fatalf("ParseRegionAddress failed: %+v %v", parsed, err)
	}

	// Place Player 1 in inst1 and Player 2 in inst2 at IDENTICAL coordinates (100, 100)
	p1 := ID{Number: 1001}
	p2 := ID{Number: 2002}
	if err := inst1.Enter(p1, Point{X: 100, Y: 100}, now); err != nil {
		t.Fatal(err)
	}
	if err := inst2.Enter(p2, Point{X: 100, Y: 100}, now); err != nil {
		t.Fatal(err)
	}
	var canceled atomic.Int32
	if err := inst2.Subscribe(p2.Number, func() { canceled.Add(1) }); err != nil {
		t.Fatal(err)
	}

	// Players in separate instances MUST NOT see each other!
	if near := inst1.Nearby(p1, 1000); len(near) != 0 {
		t.Fatalf("inst1 leaked entity from inst2: %+v", near)
	}
	if near := inst2.Nearby(p2, 1000); len(near) != 0 {
		t.Fatalf("inst2 leaked entity from inst1: %+v", near)
	}

	// Switch Player 2 from inst2 into inst1 at (200, 100): cancels old sub, now mutually visible!
	if err := mgr.SwitchInstance("w1", p2, inst2.SceneID, inst1.SceneID, Point{X: 200, Y: 100}); err != nil {
		t.Fatal(err)
	}
	if canceled.Load() != 1 || inst2.EntityCount() != 0 || inst2.SubscriberCount() != 0 {
		t.Fatalf("switch failed to clean old instance: canceled=%d ent=%d sub=%d", canceled.Load(), inst2.EntityCount(), inst2.SubscriberCount())
	}
	if near := inst1.Nearby(p1, 1000); len(near) != 1 || near[0].ID != p2 {
		t.Fatalf("expected p1 to see p2 after switch, got %+v", near)
	}

	// Idle recycle removes empty inst2 cleanly
	now = now.Add(2 * time.Minute)
	recycled := mgr.RecycleIdle(time.Minute)
	if len(recycled) != 1 || recycled[0] != inst2.SceneID {
		t.Fatalf("expected inst2 recycled, got %v", recycled)
	}
	if _, ok := mgr.GetInstance("w1", inst2.SceneID); ok {
		t.Fatal("recycled instance still present")
	}

	// Explicit recycle on inst1 with active subscribers cancels ALL subscriptions with zero leaks
	var sub1Canceled, sub2Canceled atomic.Int32
	_ = inst1.Subscribe(p1.Number, func() { sub1Canceled.Add(1) })
	_ = inst1.Subscribe(p2.Number, func() { sub2Canceled.Add(1) })
	if err := mgr.RecycleInstance("w1", inst1.SceneID); err != nil {
		t.Fatal(err)
	}
	if sub1Canceled.Load() != 1 || sub2Canceled.Load() != 1 || inst1.SubscriberCount() != 0 || inst1.EntityCount() != 0 {
		t.Fatalf("recycle left lingering state: s1=%d s2=%d subs=%d ents=%d", sub1Canceled.Load(), sub2Canceled.Load(), inst1.SubscriberCount(), inst1.EntityCount())
	}
	if err := inst1.Enter(p1, Point{}, now); err != ErrInstanceClosed {
		t.Fatalf("expected ErrInstanceClosed on recycled instance, got %v", err)
	}
}
