package internal

import (
	"testing"
	"time"

	pbi "grain_game/proto/gen/inner"
)

func TestAreaCacheMeshCellMultiRegionAndHandoverStartedBump(t *testing.T) {
	var cache areaCache
	now := time.Now().UTC()

	// 1. A single MeshCell ("root") spanning multiple legacy 256m Regions must accept entities
	//    in Ember Citadel (-25600, 0) and Free Harbor (+25600, 0) without silently dropping them.
	cache.accept(&pbi.RegionBatch{
		X: 0, Y: 0, CellId: "root", Started: 1000, BaseVersion: 0, WorldId: "s1",
		Delta: &pbi.RegionDelta{
			Full:   true,
			Cursor: &pbi.RegionCursor{X: 0, Y: 0, Generation: "g1", Version: 1},
			Changed: []*pbi.SpatialBody{
				{Uid: 101, X: -25600, Y: 0, Epoch: 1, Updated: now.UnixNano()},
				{Uid: 102, X: -25500, Y: 0, Epoch: 1, Updated: now.UnixNano()},
				{Uid: 201, X: 25600, Y: 0, Epoch: 1, Updated: now.UnixNano()},
			},
		},
	}, now)

	near, ok := cache.nearby(101)
	if !ok || len(near) != 1 || near[0].Id != 102 {
		t.Fatalf("expected Ember Citadel peer 102 visible from 101 in multi-region MeshCell, got ok=%v near=%+v", ok, near)
	}
	if _, okHarbor := cache.nearby(201); !okHarbor {
		t.Fatal("expected Free Harbor player 201 retained in multi-region MeshCell")
	}

	// 2. Two small split MeshCells sharing the same CenterRegion (0,0) must not overwrite each other.
	cache.accept(&pbi.RegionBatch{
		X: 0, Y: 0, CellId: "city_left", Started: 2000, BaseVersion: 0, WorldId: "s1",
		Delta: &pbi.RegionDelta{
			Full:   true,
			Cursor: &pbi.RegionCursor{X: 0, Y: 0, Generation: "ga", Version: 1},
			Changed: []*pbi.SpatialBody{
				{Uid: 301, X: 1000, Y: 0, Epoch: 2, Updated: now.UnixNano()},
			},
		},
	}, now)
	cache.accept(&pbi.RegionBatch{
		X: 0, Y: 0, CellId: "city_right", Started: 2000, BaseVersion: 0, WorldId: "s1",
		Delta: &pbi.RegionDelta{
			Full:   true,
			Cursor: &pbi.RegionCursor{X: 0, Y: 0, Generation: "gb", Version: 1},
			Changed: []*pbi.SpatialBody{
				{Uid: 302, X: 1200, Y: 0, Epoch: 2, Updated: now.UnixNano()},
			},
		},
	}, now)
	nearSplit, okSplit := cache.nearby(301)
	if !okSplit || len(nearSplit) != 1 || nearSplit[0].Id != 302 {
		t.Fatalf("expected split sibling cell player 302 visible from 301, got ok=%v near=%+v", okSplit, nearSplit)
	}

	// 3. Handover cutover with bumped Started (> 1000) seamlessly replaces root replica.
	cache.accept(&pbi.RegionBatch{
		X: 0, Y: 0, CellId: "root", Started: 1001, BaseVersion: 0, WorldId: "s1",
		Delta: &pbi.RegionDelta{
			Full:   true,
			Cursor: &pbi.RegionCursor{X: 0, Y: 0, Generation: "g2", Version: 1},
			Changed: []*pbi.SpatialBody{
				{Uid: 101, X: -25560, Y: 0, Epoch: 1, Updated: now.Add(time.Second).UnixNano()},
			},
		},
	}, now.Add(time.Second))
	if _, okAfter := cache.nearby(101); !okAfter {
		t.Fatal("expected player 101 preserved after handover Started bump")
	}
}
