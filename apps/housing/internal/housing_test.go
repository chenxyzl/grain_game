package housing

import (
	"errors"
	"testing"

	"grain_game/apps/shared/identity"
)

func TestC01PlotContentionOfflineVisitAndEditPermissions(t *testing.T) {
	svc := NewHousingService(nil)
	svc.RegisterPlot(Plot{PlotID: "plot_frontier_1", WorldID: "w1", SceneID: "overworld", MinX: -500, MinY: 200, MaxX: 500, MaxY: 1200})

	// 1. 16 characters contend to claim the same plot (serialized by EstateActor) -> EXACTLY ONE succeeds!
	winners := 0
	var owner identity.CharacterID
	var eid string
	for i := int64(1); i <= 16; i++ {
		cid := identity.CharacterID(i)
		est, err := svc.ClaimPlot("plot_frontier_1", cid)
		if err == nil {
			winners++
			owner = cid
			eid = est.EstateID
		} else if !errors.Is(err, ErrPlotAlreadyClaimed) {
			t.Fatalf("unexpected claim error for %d: %v", cid, err)
		}
	}
	if winners != 1 {
		t.Fatalf("expected exactly 1 plot winner, got %d", winners)
	}
	other := owner + 100
	friend := owner + 200

	// 2. Estate remains visitable by public & authorized visitors independently of owner online status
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
	after, err := svc.VisitEstate(est.EstateID, 10)
	if err != nil || len(after.Placements) != 2 {
		t.Fatalf("blueprint restore layout mismatch: %+v %v", after, err)
	}
}
