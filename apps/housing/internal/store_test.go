package housing

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"grain_game/apps/housing/internal/mock"
)

func TestHousingPersistenceRestartAndDirtyFlush(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := mock.NewMemoryEstateStore()

	svc1 := NewHousingService(func() time.Time { return now })
	svc1.RegisterPlot(Plot{PlotID: "p1", WorldID: "w1", SceneID: "overworld", MinX: 0, MinY: 0, MaxX: 1000, MaxY: 1000})
	svc1.RegisterPlot(Plot{PlotID: "p2", WorldID: "w1", SceneID: "overworld", MinX: 1200, MinY: 0, MaxX: 2200, MaxY: 1000})
	if err := svc1.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}

	est, err := svc1.ClaimPlot("p1", 1001)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc1.GrantAccess(est.EstateID, 1001, 2002, AccessEdit); err != nil {
		t.Fatal(err)
	}
	if _, err := svc1.Place(est.EstateID, 2002, Placement{Kind: KindBuilding, TemplateID: 3001, MinX: 10, MinY: 10, MaxX: 110, MaxY: 110}); err != nil {
		t.Fatal(err)
	}
	set, _ := store.LastDelta["$set"].(bson.M)
	if set == nil || set["version"] != uint64(2) {
		t.Fatalf("expected incremental version delta, got %#v", store.LastDelta)
	}

	// Simulate transient DB write error: dirty state must be retained and persisted on Flush retry.
	store.FailOnSave = errors.New("transient db timeout")
	if err := svc1.SetPublicVisit(est.EstateID, 1001, false); err != nil {
		t.Fatal(err)
	}
	store.FailOnSave = nil
	if err := svc1.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	// Restart into a brand-new HousingService hydrated from store.
	svc2 := NewHousingService(func() time.Time { return now.Add(time.Minute) })
	svc2.RegisterPlot(Plot{PlotID: "p1", WorldID: "w1", SceneID: "overworld", MinX: 0, MinY: 0, MaxX: 1000, MaxY: 1000})
	svc2.RegisterPlot(Plot{PlotID: "p2", WorldID: "w1", SceneID: "overworld", MinX: 1200, MinY: 0, MaxX: 2200, MaxY: 1000})
	if err := svc2.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}

	// Private visit enforced after restart (stranger denied, granted friend allowed).
	if _, err := svc2.VisitEstate(est.EstateID, 9999); !errors.Is(err, ErrNoVisitPermission) {
		t.Fatalf("expected ErrNoVisitPermission after restart, got %v", err)
	}
	visited, err := svc2.VisitEstate(est.EstateID, 2002)
	if err != nil {
		t.Fatal(err)
	}
	if visited.Version != 2 || len(visited.Placements) != 1 {
		t.Fatalf("estate state lost across restart: %+v", visited)
	}

	// Claiming another plot after restart must not collide with existing estate IDs.
	est2, err := svc2.ClaimPlot("p2", 3003)
	if err != nil {
		t.Fatal(err)
	}
	if est2.EstateID == est.EstateID {
		t.Fatalf("estate ID collided after restart: %s", est2.EstateID)
	}

	// Verify sharded single-estate hydration loads ONLY its own EstateDoc (O(1) per EstateActor).
	sharded := NewHousingService(func() time.Time { return now.Add(2 * time.Minute) })
	if err := sharded.AttachStoreForEstate(ctx, store, est.EstateID); err != nil {
		t.Fatal(err)
	}
	if _, err := sharded.VisitEstate(est.EstateID, 2002); err != nil {
		t.Fatalf("expected sharded estate %s loaded, got %v", est.EstateID, err)
	}
	if _, err := sharded.VisitEstate(est2.EstateID, 3003); !errors.Is(err, ErrEstateNotFound) {
		t.Fatalf("sharded EstateActor must not hydrate unrelated estate %s, got %v", est2.EstateID, err)
	}

	// Verify ReclaimForTransfer exports blueprint, refunds plot+structures, releases plot, and is idempotent.
	bp, refund, reclaimed, err := sharded.ReclaimForTransfer(ctx, est.EstateID, 1001)
	if err != nil || !reclaimed || len(bp.Items) != 1 || refund != DefaultPlotClaimRefundGold+DefaultStructureRefundGold {
		t.Fatalf("unexpected ReclaimForTransfer result: bp=%+v refund=%d reclaimed=%v err=%v", bp, refund, reclaimed, err)
	}
	if _, _, reclaimedAgain, err := sharded.ReclaimForTransfer(ctx, est.EstateID, 1001); err != nil || reclaimedAgain {
		t.Fatalf("expected idempotent no-op on second ReclaimForTransfer, got reclaimed=%v err=%v", reclaimedAgain, err)
	}
	if _, err := sharded.VisitEstate(est.EstateID, 1001); !errors.Is(err, ErrEstateNotFound) {
		t.Fatalf("expected reclaimed estate removed, got %v", err)
	}
}
