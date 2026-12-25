package meshctrl

import (
	"testing"
	"time"

	"grain_game/apps/shared/world"
)

func TestControllerSlotSelectionRollbackAndCityTracker(t *testing.T) {
	baseTime := time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)
	now := baseTime
	ctrl := NewActorWithOptions(Options{
		WorldHalfCm:            51200,
		CityOverflowHighPct:    85,
		CityOverflowLowPct:     70,
		CityOverflowCloseDelay: 3 * time.Minute,
		NowFn:                  func() time.Time { return now },
	}).(*ControllerActor)

	topo := world.NewInitialMeshTopology("s1", 51200, "slot-v1", "slot-v2")
	ctrl.topos["s1"] = topo

	// Auto target selection skips source slot and picks healthy peer.
	dst, err := ctrl.pickTargetSlot(topo, "slot-v1", "")
	if err != nil || dst != "slot-v2" {
		t.Fatalf("expected slot-v2 selected, got %q err=%v", dst, err)
	}
	// Self-drain rejected.
	if _, err := ctrl.pickTargetSlot(topo, "slot-v1", "slot-v1"); err == nil {
		t.Fatal("expected error when draining onto same slot")
	}
	// Unregistered target rejected.
	if _, err := ctrl.pickTargetSlot(topo, "slot-v1", "slot-ghost"); err == nil {
		t.Fatal("expected error for unregistered target slot")
	}

	// Abort rollback restores draining slot back to active.
	topo.DrainingSlots = append(topo.DrainingSlots, "slot-v1")
	topo.ActiveSlots = []string{"slot-v2"}
	ctrl.restoreSlotAfterAbort(topo, "slot-v1")
	if len(topo.DrainingSlots) != 0 || len(topo.ActiveSlots) != 2 {
		t.Fatalf("expected slot-v1 restored after abort, got active=%v draining=%v", topo.ActiveSlots, topo.DrainingSlots)
	}

	// City overflow tracker obeys custom close delay.
	tr := ctrl.cityTracker("s1")
	changed, st := tr.UpdatePopulation(world.CityIDDawnCapital, 220, now)
	if !changed || st.OverflowState != world.CityOverflowActive {
		t.Fatalf("expected overflow active, got changed=%v st=%+v", changed, st)
	}
	now = now.Add(time.Minute)
	changed, st = tr.UpdatePopulation(world.CityIDDawnCapital, 100, now)
	if !changed || st.OverflowState != world.CityOverflowClosing {
		t.Fatalf("expected overflow closing, got changed=%v st=%+v", changed, st)
	}
	now = now.Add(3 * time.Minute)
	if !tr.Tick(now) {
		t.Fatal("expected countdown tick to transition closing -> idle")
	}
}
