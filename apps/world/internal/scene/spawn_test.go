package scene

import (
	"errors"
	"testing"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestSpawnAtSavedLocationAndSafeFallback(t *testing.T) {
	s := New()
	s.half = 6400
	now := time.Now()

	// Valid saved coordinate restores exact position
	rep, err := s.move(&pbi.SceneMove{
		Uid: 101, Revision: 1, SpeedCm: 600,
		Input:    &ret.Move_Request{},
		HasSpawn: true, SpawnX: -1200, SpawnY: 500,
	}, now)
	if err != nil || rep.X != -1200 || rep.Y != 500 {
		t.Fatalf("expected restored spawn (-1200,500), got (%d,%d) err=%v", rep.GetX(), rep.GetY(), err)
	}

	// Out-of-bounds saved coordinate falls back safely to origin area
	rep2, err := s.move(&pbi.SceneMove{
		Uid: 102, Revision: 1, SpeedCm: 600,
		Input:    &ret.Move_Request{},
		HasSpawn: true, SpawnX: 99999, SpawnY: -99999,
	}, now)
	if err != nil || rep2.X < -6400 || rep2.X > 6400 || rep2.Y < -6400 || rep2.Y > 6400 {
		t.Fatalf("expected safe fallback within bounds, got (%d,%d) err=%v", rep2.GetX(), rep2.GetY(), err)
	}

	// Occupied saved coordinate falls back safely without overlapping entity 101
	rep3, err := s.move(&pbi.SceneMove{
		Uid: 103, Revision: 1, SpeedCm: 600,
		Input:    &ret.Move_Request{},
		HasSpawn: true, SpawnX: -1200, SpawnY: 500,
	}, now)
	if err != nil || (rep3.X == -1200 && rep3.Y == 500) {
		t.Fatalf("expected fallback away from occupied spawn, got (%d,%d) err=%v", rep3.GetX(), rep3.GetY(), err)
	}
}

func TestRegionSolveSavedSpawnNearbyAndOriginFallback(t *testing.T) {
	now := time.Unix(1000, 0)
	frame := frameNumber(now)
	r := &regionActor{
		capacity: 128,
		policy:   policy{half: 25600, safe: 256, low: point{X: -3200, Y: -3200}, high: point{X: 3200, Y: 3200}},
		bodies:   make(map[world.ID]*pbi.SpatialBody),
	}

	// 1. Fresh spawn at saved non-zero coordinate far from origin (> 10000cm).
	v1, err := r.solve(&pbi.RegionOp{
		Token: "tok-1",
		Phase: pbi.RegionOp_SOLVE,
		Frame: frame,
		Input: &pbi.SceneMove{
			Uid: 201, Revision: 1, SpeedCm: 600,
			Input:    &ret.Move_Request{},
			HasSpawn: true, SpawnX: 18000, SpawnY: 1200,
		},
	}, now)
	if err != nil || !v1.Ok || v1.Result == nil || v1.Result.X != 18000 || v1.Result.Y != 1200 {
		t.Fatalf("expected exact saved spawn (18000,1200), got v=%+v err=%v", v1, err)
	}
	r.bodies[identity(v1.Bodies[0])] = v1.Bodies[0]
	r.index = nil

	// 2. Second player spawning at the same occupied far saved coordinate must see player 201
	//    (proving grid.Visit centered on saved coord) and spawn nearby without overlapping.
	v2, err := r.solve(&pbi.RegionOp{
		Token: "tok-2",
		Phase: pbi.RegionOp_SOLVE,
		Frame: frame,
		Input: &pbi.SceneMove{
			Uid: 202, Revision: 1, SpeedCm: 600,
			Input:    &ret.Move_Request{},
			HasSpawn: true, SpawnX: 18000, SpawnY: 1200,
		},
	}, now)
	if err != nil || !v2.Ok || v2.Result == nil {
		t.Fatalf("expected nearby spawn for occupied coord, got v=%+v err=%v", v2, err)
	}
	if v2.Result.X == 18000 && v2.Result.Y == 1200 {
		t.Fatalf("expected player 202 not to overlap player 201 at (18000,1200)")
	}
	if len(v2.Result.Nearby) != 1 || v2.Result.Nearby[0].Id != 201 {
		t.Fatalf("expected player 202 to observe nearby player 201, got %+v", v2.Result.Nearby)
	}

	// 3. Out-of-bounds saved coordinate must signal errSpawnFallback so Avatar retries clean origin spawn.
	_, err = r.solve(&pbi.RegionOp{
		Token: "tok-3",
		Phase: pbi.RegionOp_SOLVE,
		Frame: frame,
		Input: &pbi.SceneMove{
			Uid: 203, Revision: 1, SpeedCm: 600,
			Input:    &ret.Move_Request{},
			HasSpawn: true, SpawnX: 99999, SpawnY: -99999,
		},
	}, now)
	if !errors.Is(err, errSpawnFallback) {
		t.Fatalf("expected errSpawnFallback for out-of-bounds saved coord, got err=%v", err)
	}
}
