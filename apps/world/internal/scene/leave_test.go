package scene

import (
	"testing"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

func TestParseActorIDAndLeaveRemove(t *testing.T) {
	if id, err := parseActorID("12345"); err != nil || id != 12345 {
		t.Fatalf("guest actor id: got %d %v", id, err)
	}
	if id, err := parseActorID("c:9001"); err != nil || id != 9001 {
		t.Fatalf("formal actor id: got %d %v", id, err)
	}
	if _, err := parseActorID("c:notanumber"); err == nil {
		t.Fatal("expected parse error for invalid actor name")
	}

	// Verify Region LOCK + APPLY Remove=true + RELEASE immediately evicts an entity.
	r := &regionActor{bodies: make(map[world.ID]*pbi.SpatialBody)}
	now := time.Now()
	const tok = "leave-tok-1"
	if v := r.handle(&pbi.RegionOp{Token: tok, Phase: pbi.RegionOp_LOCK, Input: &pbi.SceneMove{Uid: 9001}}, now); !v.Ok {
		t.Fatal("lock failed")
	}
	body := &pbi.SpatialBody{Uid: 9001, X: 100, Y: 200, Epoch: 1, Revision: 1, Speed: 600, Updated: now.UnixNano()}
	if v := r.handle(&pbi.RegionOp{Token: tok, Phase: pbi.RegionOp_APPLY, Body: body}, now); !v.Ok {
		t.Fatal("spawn apply failed")
	}
	if len(r.bodies) != 1 {
		t.Fatalf("expected 1 body after spawn, got %d", len(r.bodies))
	}
	if v := r.handle(&pbi.RegionOp{Token: tok, Phase: pbi.RegionOp_APPLY, Body: &pbi.SpatialBody{Uid: 9001}, Remove: true}, now.Add(time.Millisecond)); !v.Ok {
		t.Fatal("leave apply failed")
	}
	r.handle(&pbi.RegionOp{Token: tok, Phase: pbi.RegionOp_RELEASE}, now.Add(2*time.Millisecond))
	if len(r.bodies) != 0 {
		t.Fatalf("expected 0 bodies after leave remove, got %d", len(r.bodies))
	}
}
