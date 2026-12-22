package scene

import (
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"testing"
	"time"
)

func TestPersistentSpatialIndex(t *testing.T) {
	now := time.Now()
	a := &regionActor{capacity: 4, bodies: make(map[world.ID]*pbi.SpatialBody)}
	idx := a.spatial(now)
	a.token = "a"
	a.until = now.Add(time.Second)
	apply := func(x int32, remove bool) {
		b := &pbi.SpatialBody{Uid: 1, X: x, Epoch: 1, Updated: now.UnixNano()}
		if !a.handle(&pbi.RegionOp{Phase: pbi.RegionOp_APPLY, Body: b, Remove: remove, Token: "a"}, now).Ok {
			t.Fatal("apply")
		}
	}
	apply(0, false)
	apply(3200, false)
	if a.spatial(now) != idx || len(idx.grid) != 1 || idx.cells[point{X: 1}].count != 1 || len(idx.cells) != 1 {
		t.Fatal("stale membership")
	}
	apply(3200, true)
	if len(idx.players)+len(idx.hot)+len(idx.cells)+len(idx.grid) != 0 {
		t.Fatal("failed to remove")
	}
	apply(0, false)
	a.spatial(now.Add(lease))
	if len(a.bodies)+len(idx.players)+len(idx.grid) != 0 {
		t.Fatal("failed to expire")
	}
}
