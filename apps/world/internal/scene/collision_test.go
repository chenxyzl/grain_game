package scene

import (
	"testing"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestTerrainHeightAndCrossBoundaryStaticCollision(t *testing.T) {
	// 1. Terrain height is flat 0 in central spawn plaza and smooth outside
	if h := world.TerrainHeightCm(0, 0); h != 0 {
		t.Fatalf("origin must be flat 0, got %d", h)
	}
	if h := world.TerrainHeightCm(2500, 2500); h == 0 {
		t.Fatal("expected non-zero terrain elevation outside plaza")
	}

	// 2. Build a Scene with a tree trunk and a building wall straddling the East/West Region boundary (X=0)!
	statics := world.NewStaticMap(
		world.StaticObstacle{ID: "tree_1", Kind: world.ObstacleCircle, X: 300, Y: 0, Radius: 30},
		// Cross-region wall spanning X in [-40, 40], Y in [100, 800] (leaves Y < 100 open as doorway!)
		world.StaticObstacle{ID: "border_wall", Kind: world.ObstacleBox, X: -40, Y: 100, MaxX: 40, MaxY: 800},
	)
	s := New()
	s.half = 6400
	s.SetStatics(statics)
	now := time.Now()

	// Spawn at (150, 0) and attempt to walk through tree at (300, 0) -> BLOCKED!
	_, err := s.move(&pbi.SceneMove{Uid: 1, Revision: 1, SpeedCm: 1000, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 150, SpawnY: 0}, now)
	if err != nil {
		t.Fatal(err)
	}
	repTree, err := s.move(&pbi.SceneMove{Uid: 1, Revision: 1, SpeedCm: 1000, Input: &ret.Move_Request{Dx: 150}}, now.Add(time.Second))
	if err != nil || !repTree.Blocked || repTree.X != 150 {
		t.Fatalf("expected tree collision block, got %+v err=%v", repTree, err)
	}

	// Spawn at East side of cross-region wall (100, 400) and attempt to tunnel to West side (-100, 400) -> BLOCKED!
	_, err = s.move(&pbi.SceneMove{Uid: 2, Revision: 1, SpeedCm: 1000, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 100, SpawnY: 400}, now)
	if err != nil {
		t.Fatal(err)
	}
	repWall, err := s.move(&pbi.SceneMove{Uid: 2, Revision: 1, SpeedCm: 1000, Input: &ret.Move_Request{Dx: -200}}, now.Add(time.Second))
	if err != nil || !repWall.Blocked || repWall.X != 100 {
		t.Fatalf("expected cross-boundary wall to prevent phasing, got %+v err=%v", repWall, err)
	}

	// Spawn at open doorway (100, -100) and cross East->West cleanly -> SUCCEEDS!
	_, err = s.move(&pbi.SceneMove{Uid: 3, Revision: 1, SpeedCm: 1000, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 100, SpawnY: -100}, now)
	if err != nil {
		t.Fatal(err)
	}
	repDoor, err := s.move(&pbi.SceneMove{Uid: 3, Revision: 1, SpeedCm: 1000, Input: &ret.Move_Request{Dx: -200}}, now.Add(time.Second))
	if err != nil || repDoor.Blocked || repDoor.X != -100 || repDoor.RegionX != -1 {
		t.Fatalf("expected doorway crossing to succeed, got %+v err=%v", repDoor, err)
	}
}
