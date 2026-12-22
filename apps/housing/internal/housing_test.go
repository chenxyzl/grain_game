package housing

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/world"
)

func TestC01PlotContentionOfflineVisitAndEditPermissions(t *testing.T) {
	svc := NewHousingService(nil)
	svc.RegisterPlot(Plot{PlotID: "plot_frontier_1", WorldID: "w1", SceneID: "overworld", MinX: -500, MinY: 200, MaxX: 500, MaxY: 1200})

	// 1. 16 characters race to claim the same plot -> EXACTLY ONE succeeds!
	var winners atomic.Int32
	var winnerID atomic.Int64
	var estateID atomic.Value
	var wg sync.WaitGroup
	for i := int64(1); i <= 16; i++ {
		wg.Add(1)
		go func(cid identity.CharacterID) {
			defer wg.Done()
			est, err := svc.ClaimPlot("plot_frontier_1", cid)
			if err == nil {
				winners.Add(1)
				winnerID.Store(int64(cid))
				estateID.Store(est.EstateID)
			}
		}(identity.CharacterID(i))
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("expected exactly 1 plot winner, got %d", winners.Load())
	}
	owner := identity.CharacterID(winnerID.Load())
	eid := estateID.Load().(string)
	other := owner + 100
	friend := owner + 200

	// 2. Owner goes offline -> estate remains visitable by public & authorized visitors!
	svc.SetOwnerOnline(eid, false)
	if est, err := svc.VisitEstate(eid, other); err != nil || est.Owner != owner {
		t.Fatalf("offline public visit failed: %+v %v", est, err)
	}
	// Make private -> unauthorized stranger rejected, granted visitor allowed
	_ = svc.SetPublicVisit(eid, owner, false)
	if _, err := svc.VisitEstate(eid, other); !errors.Is(err, ErrNoVisitPermission) {
		t.Fatalf("expected ErrNoVisitPermission for private estate, got %v", err)
	}
	_ = svc.GrantAccess(eid, owner, friend, AccessEdit)
	if _, err := svc.VisitEstate(eid, friend); err != nil {
		t.Fatalf("authorized friend visit failed: %v", err)
	}

	// 3. Edit permissions: unauthorized stranger rejected, authorized friend can edit while owner is offline!
	house := Placement{ID: "h1", Kind: KindBuilding, TemplateID: 1, MinX: -100, MinY: 300, MaxX: 100, MaxY: 500}
	if _, err := svc.Place(eid, other, house); !errors.Is(err, ErrNoEditPermission) {
		t.Fatalf("expected ErrNoEditPermission for stranger, got %v", err)
	}
	if ver, err := svc.Place(eid, friend, house); err != nil || ver != 2 {
		t.Fatalf("authorized friend edit failed: ver=%d err=%v", ver, err)
	}
}

func TestC02BuildingFurnitureBlueprintValidationAndRelog(t *testing.T) {
	svc := NewHousingService(nil)
	svc.RegisterPlot(Plot{PlotID: "p2", WorldID: "w1", SceneID: "overworld", MinX: 0, MinY: 0, MaxX: 1000, MaxY: 1000})
	est, err := svc.ClaimPlot("p2", 10)
	if err != nil {
		t.Fatal(err)
	}

	// Out-of-bounds rejected on preview and place
	oob := Placement{ID: "bad", Kind: KindBuilding, MinX: 900, MinY: 0, MaxX: 1200, MaxY: 200}
	if err := svc.PreviewPlacement(est.EstateID, 10, oob); !errors.Is(err, ErrOutOfPlotBounds) {
		t.Fatalf("expected ErrOutOfPlotBounds, got %v", err)
	}

	// Place building & furniture
	b1 := Placement{ID: "house1", Kind: KindBuilding, TemplateID: 10, MinX: 100, MinY: 100, MaxX: 400, MaxY: 400}
	f1 := Placement{ID: "table1", Kind: KindFurniture, TemplateID: 20, MinX: 500, MinY: 100, MaxX: 600, MaxY: 200}
	if _, err := svc.Place(est.EstateID, 10, b1); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Place(est.EstateID, 10, f1); err != nil {
		t.Fatal(err)
	}
	// Overlapping placement rejected!
	overlap := Placement{ID: "bad2", Kind: KindFurniture, MinX: 350, MinY: 350, MaxX: 550, MaxY: 550}
	if _, err := svc.Place(est.EstateID, 10, overlap); !errors.Is(err, ErrStructureOverlap) {
		t.Fatalf("expected ErrStructureOverlap, got %v", err)
	}
	// Move table1 cleanly
	f1Moved := f1
	f1Moved.MinX, f1Moved.MaxX = 600, 700
	if _, err := svc.Move(est.EstateID, 10, f1Moved); err != nil {
		t.Fatal(err)
	}
	// Export blueprint, demolish, re-apply blueprint, then serialize & restore (relog!)
	bp, err := svc.ExportBlueprint(est.EstateID, "Starter Manor")
	if err != nil || len(bp.Items) != 2 {
		t.Fatalf("export blueprint failed: %+v %v", bp, err)
	}
	if _, err := svc.Demolish(est.EstateID, 10, "table1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ApplyBlueprint(est.EstateID, 10, bp); err != nil {
		t.Fatal(err)
	}
	raw, err := svc.MarshalEstate(est.EstateID)
	if err != nil {
		t.Fatal(err)
	}
	relogged := NewHousingService(nil)
	restored, err := relogged.RestoreEstate(raw)
	if err != nil || len(restored.Placements) != 2 {
		t.Fatalf("relog layout mismatch: %+v %v", restored, err)
	}
}

func TestC03CrossRegionReservationProjectionFailureCompensationAndRestartRebuild(t *testing.T) {
	svc := NewHousingService(nil)
	// Plot straddles East (0,0) and West (-1,0) Regions across X=0!
	svc.RegisterPlot(Plot{PlotID: "border_plot", WorldID: "w1", SceneID: "overworld", MinX: -600, MinY: 200, MaxX: 600, MaxY: 1200})
	est, err := svc.ClaimPlot("border_plot", 42)
	if err != nil {
		t.Fatal(err)
	}
	east := NewRegionProjection(world.Point{X: 0, Y: 0})
	west := NewRegionProjection(world.Point{X: -1, Y: 0})
	coord := &CrossRegionHousingCoordinator{
		Housing: svc,
		Regions: map[world.Point]*RegionProjection{
			{X: 0, Y: 0}:  east,
			{X: -1, Y: 0}: west,
		},
	}

	// Building spans X in [-200, 200], Y in [300, 700] -> touches BOTH West (-1,0) and East (0,0)!
	hall := Placement{ID: "grand_hall", Kind: KindBuilding, TemplateID: 99, MinX: -200, MinY: 300, MaxX: 200, MaxY: 700}

	// 1. Simulate West Region unavailable during reserve -> MUST fail and compensate (release East reservation)!
	west.SetUnavailable(true)
	if _, err := coord.PlaceCrossRegion(est.EstateID, 42, hall, "tok-fail"); !errors.Is(err, ErrReservationFailed) {
		t.Fatalf("expected ErrReservationFailed when west down, got %v", err)
	}
	if east.ReservedCount() != 0 || west.ReservedCount() != 0 {
		t.Fatalf("compensation leaked reservation: east=%d west=%d", east.ReservedCount(), west.ReservedCount())
	}
	west.SetUnavailable(false)

	// 2. Commit succeeds -> BOTH East and West project AOI & static collision identically!
	ver, err := coord.PlaceCrossRegion(est.EstateID, 42, hall, "tok-ok")
	if err != nil || ver != 2 {
		t.Fatalf("cross-region place failed: ver=%d err=%v", ver, err)
	}
	if len(east.VisibleStructures(est.EstateID)) != 1 || len(west.VisibleStructures(est.EstateID)) != 1 {
		t.Fatalf("both regions must project grand_hall: east=%d west=%d", len(east.VisibleStructures(est.EstateID)), len(west.VisibleStructures(est.EstateID)))
	}
	// Walking through the building across X=0 is blocked on BOTH East and West collision views!
	if !east.SegmentBlocked(world.Point{X: 250, Y: 500}, world.Point{X: -250, Y: 500}, 40) ||
		!west.SegmentBlocked(world.Point{X: 250, Y: 500}, world.Point{X: -250, Y: 500}, 40) {
		t.Fatal("cross-region building collision must block movement on both regions")
	}

	// 3. West Region restarts (loses memory) -> SyncEstateProjections rebuilds West from committed Estate version!
	west.ResetForRestart()
	if west.SegmentBlocked(world.Point{X: 250, Y: 500}, world.Point{X: -250, Y: 500}, 40) {
		t.Fatal("expected empty projection immediately after restart")
	}
	if err := coord.SyncEstateProjections(est.EstateID); err != nil {
		t.Fatal(err)
	}
	if west.VersionOf(est.EstateID) != ver || !west.SegmentBlocked(world.Point{X: 250, Y: 500}, world.Point{X: -250, Y: 500}, 40) {
		t.Fatalf("west rebuild failed: ver=%d", west.VersionOf(est.EstateID))
	}

	// 4. Demolish removes collision & AOI from BOTH Regions!
	if _, err := coord.DemolishCrossRegion(est.EstateID, 42, "grand_hall"); err != nil {
		t.Fatal(err)
	}
	if east.SegmentBlocked(world.Point{X: 250, Y: 500}, world.Point{X: -250, Y: 500}, 40) ||
		west.SegmentBlocked(world.Point{X: 250, Y: 500}, world.Point{X: -250, Y: 500}, 40) {
		t.Fatal("demolish failed to clear collision across regions")
	}
}
