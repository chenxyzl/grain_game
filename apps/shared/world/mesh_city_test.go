package world

import (
	"testing"
	"time"
)

func TestMeshTopologySplitMergeAndLockFreeDirectory(t *testing.T) {
	ResetMeshDirectory()
	defer ResetMeshDirectory()

	topo := NewInitialMeshTopology("s1", 51200, "slot-a", "slot-b")
	if !PublishMeshTopology(topo) {
		t.Fatal("expected initial topology publish to succeed")
	}
	// Stale/equal epoch must be rejected.
	if PublishMeshTopology(topo) {
		t.Fatal("expected duplicate topology epoch to be rejected")
	}

	got := ActiveMeshTopology("s1")
	if got == nil || len(got.Cells) != 2 {
		t.Fatalf("unexpected topology: %+v", got)
	}
	if cell, ok := got.ResolvePoint(Point{X: 100, Y: 0}); !ok || cell.SlotID != "slot-a" {
		t.Fatalf("expected east point on slot-a, got %+v (%v)", cell, ok)
	}
	if cell, ok := got.ResolvePoint(Point{X: -100, Y: 0}); !ok || cell.SlotID != "slot-b" {
		t.Fatalf("expected west point on slot-b, got %+v (%v)", cell, ok)
	}
	if cell, ok := got.ResolvePoint(Point{X: 51200, Y: 51200}); !ok || cell.SlotID != "slot-a" {
		t.Fatalf("expected outer world corner to resolve cleanly, got %+v (%v)", cell, ok)
	}

	// Dynamic BSP split of east cell across slot-a and slot-c.
	parent, childA, childB, err := got.PlanSplit("east", "slot-c", "", 0)
	if err != nil {
		t.Fatalf("PlanSplit failed: %v", err)
	}
	if parent.CellID != "east" || childA.SlotID != "slot-a" || childB.SlotID != "slot-c" {
		t.Fatalf("unexpected split result: parent=%+v a=%+v b=%+v", parent, childA, childB)
	}
	if childA.MaxY != childB.MinY && childA.MaxX != childB.MinX {
		t.Fatalf("split children must share an exact boundary: a=%+v b=%+v", childA, childB)
	}

	next := got.Clone()
	next.TopologyEpoch++
	next.Cells = []MeshCell{got.Cells[0], childA, childB}
	if !PublishMeshTopology(next) {
		t.Fatal("expected bumped topology publish to succeed")
	}

	// Re-merge the split children back onto slot-c.
	_, _, merged, err := next.PlanMerge(childA.CellID, childB.CellID, "slot-c")
	if err != nil {
		t.Fatalf("PlanMerge failed: %v", err)
	}
	if merged.CellID != "east" || merged.MinX != parent.MinX || merged.MaxX != parent.MaxX || merged.MinY != parent.MinY || merged.MaxY != parent.MaxY || merged.SlotID != "slot-c" {
		t.Fatalf("unexpected merged cell: %+v vs parent %+v", merged, parent)
	}

	// Proto round-trip.
	rt := MeshTopologyFromProto(next.ToProto())
	if rt == nil || rt.TopologyEpoch != next.TopologyEpoch || len(rt.Cells) != len(next.Cells) {
		t.Fatalf("proto round-trip mismatch: %+v", rt)
	}
}

func TestCityOverflowHysteresisAndSatelliteServiceGate(t *testing.T) {
	ResetCityOverflowDirectory()
	defer ResetCityOverflowDirectory()

	cat := DefaultCityCatalog()
	tr := NewCityOverflowTracker("s1", cat, 85, 70, 5*time.Minute)
	baseTime := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	// Inside capital city: always allowed.
	if ok, loc := IsCityServiceAvailableAt("s1", Point{X: 0, Y: 0}, CityServiceAuction); !ok || loc != CityIDDawnCapital {
		t.Fatalf("expected capital city service allowed, got ok=%v loc=%q", ok, loc)
	}
	// Inside satellite town before overflow: denied.
	if ok, _ := IsCityServiceAvailableAt("s1", Point{X: 6400, Y: 0}, CityServiceAuction); ok {
		t.Fatal("expected satellite town service denied before overflow")
	}

	// Reach 85% (218 / 256 = 85%) -> overflow active!
	changed, st := tr.UpdatePopulation(CityIDDawnCapital, 218, baseTime)
	if !changed || st.OverflowState != CityOverflowActive {
		t.Fatalf("expected overflow active at 85%%, got changed=%v state=%+v", changed, st)
	}
	PublishCityOverflow(tr.Snapshot(baseTime))
	if ok, loc := IsCityServiceAvailableAt("s1", Point{X: 6400, Y: 0}, CityServiceAuction); !ok || loc != TownIDMorningbreeze {
		t.Fatalf("expected satellite town auction open during overflow, got ok=%v loc=%q", ok, loc)
	}

	// Drop to 75% (still above 70% low watermark) -> remains Active (hysteresis prevents flapping).
	_, st = tr.UpdatePopulation(CityIDDawnCapital, 192, baseTime.Add(time.Minute))
	if st.OverflowState != CityOverflowActive {
		t.Fatalf("expected hysteresis to keep overflow active at 75%%, got %+v", st)
	}

	// Drop to 70% (179 / 256 = 69%) -> enters Closing with 5m countdown; satellite remains open during countdown.
	tCloseStart := baseTime.Add(2 * time.Minute)
	changed, st = tr.UpdatePopulation(CityIDDawnCapital, 179, tCloseStart)
	if !changed || st.OverflowState != CityOverflowClosing || st.CloseAtUnix != tCloseStart.Add(5*time.Minute).Unix() {
		t.Fatalf("expected closing countdown, got changed=%v state=%+v", changed, st)
	}
	PublishCityOverflow(tr.Snapshot(tCloseStart))
	if ok, _ := IsCityServiceAvailableAt("s1", Point{X: 6400, Y: 0}, CityServiceMail); !ok {
		t.Fatal("expected satellite town to remain open during closing countdown")
	}

	// Rebound to 86% during countdown -> cancels closing back to Active.
	changed, st = tr.UpdatePopulation(CityIDDawnCapital, 220, tCloseStart.Add(2*time.Minute))
	if !changed || st.OverflowState != CityOverflowActive || st.CloseAtUnix != 0 {
		t.Fatalf("expected rebound to cancel closing, got changed=%v state=%+v", changed, st)
	}

	// Drop below 70% again and advance past 5m countdown -> closes cleanly to Idle.
	tCloseStart2 := tCloseStart.Add(3 * time.Minute)
	tr.UpdatePopulation(CityIDDawnCapital, 100, tCloseStart2)
	if !tr.Tick(tCloseStart2.Add(5 * time.Minute)) {
		t.Fatal("expected Tick after countdown to close satellite overflow")
	}
	PublishCityOverflow(tr.Snapshot(tCloseStart2.Add(5 * time.Minute)))
	if ok, _ := IsCityServiceAvailableAt("s1", Point{X: 6400, Y: 0}, CityServiceAuction); ok {
		t.Fatal("expected satellite town service closed after countdown elapsed")
	}
}

func TestCityOverflowTrackerAggregatesSplitMeshReportersAndClearsOnCommit(t *testing.T) {
	tr := NewCityOverflowTracker("s1", DefaultCityCatalog(), 85, 70, 5*time.Minute)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	// City Dawn Capital split across two MeshCells: 120 + 110 = 230 / 256 (89% >= 85%) -> Active!
	_, st1 := tr.UpdateReporterPopulation(CityIDDawnCapital, "slot-a:s1:overworld:root_a", 120, now)
	if st1.Population != 120 || st1.OverflowState != CityOverflowIdle {
		t.Fatalf("expected 120 idle after first half report, got %+v", st1)
	}
	changed, st2 := tr.UpdateReporterPopulation(CityIDDawnCapital, "slot-b:s1:overworld:root_b", 110, now)
	if !changed || st2.Population != 230 || st2.OverflowState != CityOverflowActive {
		t.Fatalf("expected summed 230 active across split cells, got changed=%v st=%+v", changed, st2)
	}

	// Old cell clears its count to 0 on handover commit -> total drops to 110 (42% <= 70%) -> Closing!
	changed, st3 := tr.UpdateReporterPopulation(CityIDDawnCapital, "slot-a:s1:overworld:root_a", 0, now.Add(time.Minute))
	if !changed || st3.Population != 110 || st3.OverflowState != CityOverflowClosing {
		t.Fatalf("expected total 110 closing after old reporter cleared, got changed=%v st=%+v", changed, st3)
	}
}
