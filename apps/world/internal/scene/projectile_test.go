package scene

import (
	"errors"
	"testing"
	"time"

	"grain_game/apps/shared/world"
)

func TestProjectileCrossRegionHandoffDedupRetryCancelAndInstanceIsolation(t *testing.T) {
	eastAddr := world.RegionAddress{WorldID: "w1", SceneID: "inst_1", Coord: world.Point{X: 0, Y: 0}}
	westAddr := world.RegionAddress{WorldID: "w1", SceneID: "inst_1", Coord: world.Point{X: -1, Y: 0}}
	otherInstAddr := world.RegionAddress{WorldID: "w1", SceneID: "inst_2", Coord: world.Point{X: -1, Y: 0}}

	east := NewRegionProjectileManager(eastAddr)
	west := NewRegionProjectileManager(westAddr)
	otherInst := NewRegionProjectileManager(otherInstAddr)

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	caster := world.ID{Number: 1}
	victimA := world.ID{Number: 2}
	victimB := world.ID{Number: 3}
	victimOtherInst := world.ID{Number: 4}

	// Piercing fireball moving West (-400 cm/s) across X=0 from East (100,0) into West (-300,0)
	bolt := &Projectile{
		ID:        "bolt-1",
		WorldID:   "w1",
		SceneID:   "inst_1",
		Owner:     caster,
		Pos:       world.Point{X: 100, Y: 0},
		VelX:      -400,
		RadiusCm:  60,
		Damage:    75,
		MaxHits:   0, // piercing
		ExpiresAt: now.Add(3 * time.Second),
	}
	if err := east.Spawn(bolt, now); err != nil {
		t.Fatal(err)
	}
	// Reject spawning into wrong instance!
	if err := otherInst.Spawn(bolt, now); !errors.Is(err, ErrInstanceMismatch) {
		t.Fatalf("expected ErrInstanceMismatch, got %v", err)
	}

	targets := []ProjectileTarget{
		{ID: victimA, WorldID: "w1", SceneID: "inst_1", Pos: world.Point{X: 60, Y: 0}, Radius: 40},
		{ID: victimB, WorldID: "w1", SceneID: "inst_1", Pos: world.Point{X: -140, Y: 0}, Radius: 40},
		{ID: victimOtherInst, WorldID: "w1", SceneID: "inst_2", Pos: world.Point{X: 60, Y: 0}, Radius: 40},
	}

	// Step 1 (100ms): moves from x=100 -> x=60 (still East). Hits victimA ONLY (NOT victimOtherInst!).
	h1 := east.Step(100*time.Millisecond, now.Add(100*time.Millisecond), targets, nil)
	if len(h1) != 1 || h1[0].TargetID != victimA {
		t.Fatalf("expected single hit on victimA in inst_1, got %+v", h1)
	}

	// Step 2 (500ms): moves x=60 -> x=-140 (crosses into West!). First handoff attempt FAILS (transient outage).
	var captured *Projectile
	failOnce := true
	handoff := func(dest world.Point, p *Projectile) error {
		if dest != westAddr.Coord {
			t.Fatalf("unexpected dest region %+v", dest)
		}
		if failOnce {
			failOnce = false
			return errors.New("network timeout")
		}
		captured = p.Clone()
		_, err := west.AcceptHandoff(p, now.Add(700*time.Millisecond))
		return err
	}
	hFail := east.Step(500*time.Millisecond, now.Add(600*time.Millisecond), targets, handoff)
	if len(hFail) != 0 || east.ActiveCount() != 1 || west.ActiveCount() != 0 {
		t.Fatalf("failed handoff must not settle hits or drop projectile: hits=%+v east=%d west=%d", hFail, east.ActiveCount(), west.ActiveCount())
	}

	// Step 3 (retry): succeeds, transfers to West, removes from East.
	_ = east.Step(0, now.Add(700*time.Millisecond), targets, handoff)
	if east.ActiveCount() != 0 || west.ActiveCount() != 1 {
		t.Fatalf("handoff retry did not transfer cleanly: east=%d west=%d", east.ActiveCount(), west.ActiveCount())
	}

	// Duplicate handoff retry with same MigrationEpoch is deduplicated on West!
	if accepted, err := west.AcceptHandoff(captured, now.Add(700*time.Millisecond)); err != nil || accepted {
		t.Fatalf("duplicate handoff retry must be ignored: accepted=%v err=%v", accepted, err)
	}
	// Cross-instance handoff is rejected!
	if _, err := otherInst.AcceptHandoff(captured, now.Add(700*time.Millisecond)); !errors.Is(err, ErrInstanceMismatch) {
		t.Fatalf("cross-instance handoff must fail: %v", err)
	}

	// West steps at x=-140: hits victimB once, and does NOT double-hit victimA even if victimA is moved right onto x=-140!
	targets[0].Pos = world.Point{X: -140, Y: 0}
	hWest := west.Step(0, now.Add(750*time.Millisecond), targets, nil)
	if len(hWest) != 1 || hWest[0].TargetID != victimB {
		t.Fatalf("expected only victimB hit (victimA deduped across handoff), got %+v", hWest)
	}

	// Cancel stops projectile and prevents resurrection on retry; lifetime expiry removes expired AoE
	west.Cancel("bolt-1")
	if west.ActiveCount() != 0 {
		t.Fatal("cancel failed")
	}
	captured.MigrationEpoch++
	if accepted, _ := west.AcceptHandoff(captured, now.Add(800*time.Millisecond)); accepted {
		t.Fatal("canceled projectile must not resurrect on retry")
	}

	// AoE lifetime expiry
	aoe := &Projectile{ID: "aoe-1", WorldID: "w1", SceneID: "inst_1", Owner: caster, Pos: world.Point{X: 0, Y: 0}, RadiusCm: 200, Damage: 30, IsAoE: true, ExpiresAt: now.Add(1 * time.Second)}
	_ = east.Spawn(aoe, now)
	_ = east.Step(0, now.Add(2*time.Second), targets, nil)
	if east.ActiveCount() != 0 {
		t.Fatal("expected expired AoE removed")
	}
}
