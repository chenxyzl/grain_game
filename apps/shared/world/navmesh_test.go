package world

import "testing"

func TestNavMeshMultiLayerBridgePathAndNoLayerBleed(t *testing.T) {
	nm := NewNavMesh(false)
	// Layer 0 (Ground, Z=0): west ground [0..400], underpass [400..800], east ground [800..1200].
	gWest := nm.AddQuadPoly(0, NavAreaWalkable, 0, 0, 400, 400, 0)
	gMid := nm.AddQuadPoly(0, NavAreaWalkable, 400, 0, 800, 400, 0)
	gEast := nm.AddQuadPoly(0, NavAreaWalkable, 800, 0, 1200, 400, 0)
	nm.ConnectPolys(gWest, gMid, Vec3{400, 0, 0}, Vec3{400, 400, 0})
	nm.ConnectPolys(gMid, gEast, Vec3{800, 0, 0}, Vec3{800, 400, 0})

	// Layer 1 (Elevated Bridge, Z=400) directly above underpass [400..800], accessed only via north ramp!
	ramp := nm.AddPoly(1, NavAreaRamp, []Vec3{
		{0, 400, 0},
		{400, 400, 400},
		{400, 600, 400},
		{0, 600, 0},
	})
	bridge := nm.AddQuadPoly(1, NavAreaBridge, 400, 0, 800, 600, 400)
	nm.ConnectPolys(gWest, ramp, Vec3{0, 400, 0}, Vec3{400, 400, 0})
	nm.ConnectPolys(ramp, bridge, Vec3{400, 400, 400}, Vec3{400, 600, 400})

	// Path from ground (100,100,0) to top of bridge (600,200,400) MUST go up the ramp (Y >= 400), never teleport vertically through underpass.
	path, ok := nm.FindPath(Vec3{100, 100, 0}, Vec3{600, 200, 400})
	if !ok || len(path) < 3 {
		t.Fatalf("expected multi-layer path via ramp, got ok=%v path=%v", ok, path)
	}
	passedRamp := false
	for _, wp := range path {
		if wp.Y >= 400 {
			passedRamp = true
		}
	}
	if !passedRamp {
		t.Fatalf("expected path to traverse north ramp onto bridge layer, got %v", path)
	}
	if path[len(path)-1].Z != 400 {
		t.Fatalf("expected final waypoint on bridge Z=400, got %+v", path[len(path)-1])
	}

	// Verify 3D anti-cheat elevation check rejects levitation at Z=200 (between Z=0 ground and Z=400 bridge).
	if valid, _ := nm.ValidatePoint3D(Vec3{600, 200, 200}, 60); valid {
		t.Fatalf("expected mid-air levitation between underpass and bridge to be rejected")
	}
	if valid, z := nm.ValidatePoint3D(Vec3{600, 200, 410}, 60); !valid || z != 400 {
		t.Fatalf("expected legal bridge position snapped to Z=400, got valid=%v z=%d", valid, z)
	}
}

func TestNavMesh3DLineOfSightWallsAndStaticMapDetour(t *testing.T) {
	// Build grid NavMesh with a solid wall across X=400..500, Y=-400..400, leaving an opening at Y=400..800.
	statics := NewStaticMap(StaticObstacle{
		ID: "fort_wall", Kind: ObstacleBox, X: 400, Y: -400, MaxX: 500, MaxY: 400,
	})
	nm := BuildGridNavMesh(-200, -600, 1000, 1000, 200, statics, false)

	// LOS directly through the wall must be blocked.
	if nm.HasLineOfSight(Vec3{100, 0, 0}, Vec3{800, 0, 0}, DefaultEyeHeightCm) {
		t.Fatalf("expected 3D wall to block line of sight")
	}
	// LOS through the open doorway (Y=700) must succeed.
	if !nm.HasLineOfSight(Vec3{100, 700, 0}, Vec3{800, 700, 0}, DefaultEyeHeightCm) {
		t.Fatalf("expected clear line of sight through open doorway")
	}
	// Firing from an elevated tower (Z=500 > wall MaxZ=400) over the wall must have clear LOS.
	if !nm.HasLineOfSight(Vec3{100, 0, 500}, Vec3{800, 0, 500}, DefaultEyeHeightCm) {
		t.Fatalf("expected elevated tower LOS above wall top to succeed")
	}

	// Pathfinding from west to east must detour around the wall without clipping inside.
	path, ok := nm.FindPath(Vec3{100, 0, 0}, Vec3{800, 0, 0})
	if !ok || len(path) < 3 {
		t.Fatalf("expected valid detour path around wall, got ok=%v path=%v", ok, path)
	}
	for _, wp := range path {
		if wp.X > 400 && wp.X < 500 && wp.Y > -400 && wp.Y < 400 {
			t.Fatalf("path clipped through solid wall at %+v", wp)
		}
	}
}
