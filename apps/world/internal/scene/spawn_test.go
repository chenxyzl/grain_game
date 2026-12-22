package scene

import (
	"testing"
	"time"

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
