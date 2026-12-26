package scene

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/testkit"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestGhostOverlapReadOnlyCollisionVisibilityAndZeroAdmissionImpact(t *testing.T) {
	now := time.Now().UTC()
	frame := frameNumber(now)
	east := &regionActor{
		worldID:  "s1",
		capacity: 128,
		policy: policy{
			half:             limit,
			safe:             256,
			low:              point{X: -3200, Y: -3200},
			high:             point{X: 3200, Y: 3200},
			ghostOverlapCm:   defaultGhostOverlapCm,
			hysteresisCm:     defaultHysteresisCm,
			lockFreeCrossing: true,
		},
		bodies: map[world.ID]*pbi.SpatialBody{
			{Number: 101}: {Uid: 101, X: 100, Y: 5000, Epoch: 1, Speed: 600, Revision: 1, Credit: 200, Updated: now.UnixNano()},
		},
	}
	east.feed.key = point{X: 0, Y: 0}

	// Replicate a read-only ghost across X=0 border from West (-1, 0) at (-20, 5000).
	east.applyGhostSync(&pbi.GhostSync{
		SourceKey: "r:-1:0",
		Changed: []*pbi.SpatialBody{
			{Uid: 201, X: -20, Y: 5000, Epoch: 2, Speed: 600, Revision: 1, Updated: now.UnixNano()},
		},
	}, now)

	// Ghost must NOT appear in authoritative bodies and must NOT count toward cell occupancy.
	if len(east.bodies) != 1 {
		t.Fatalf("ghost must not pollute authoritative bodies, got %d", len(east.bodies))
	}
	s := east.spatial(now)
	if !s.ghosts[world.ID{Number: 201}] {
		t.Fatal("expected ghost 201 indexed in Scene as read-only ghost")
	}
	if s.cells[point{X: -20, Y: 5000}.Cell()].count != 0 {
		t.Fatalf("expected ghost 201 not to consume cell admission capacity, got %d", s.cells[point{X: -20, Y: 5000}.Cell()].count)
	}

	// Local player 101 walking west toward ghost 201 at (-20, 5000) MUST collide (blocked) and see ghost 201 in Nearby!
	rep, owner := east.localStepWithOwner(&pbi.SceneMove{
		Uid: 101, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: -120, Dy: 0},
	}, frame, now)
	if rep == nil || !rep.Blocked || !owner.hasOwner {
		t.Fatalf("expected collision with remote border ghost 201, got rep=%+v owner=%+v", rep, owner)
	}
	foundGhost := false
	for _, n := range rep.Nearby {
		if n.Id == 201 {
			foundGhost = true
		}
	}
	if !foundGhost {
		t.Fatalf("expected remote border ghost 201 visible in Nearby, got %+v", rep.Nearby)
	}

	// Stale older-Epoch GhostSync must be ignored.
	east.applyGhostSync(&pbi.GhostSync{
		SourceKey: "r:-1:0",
		Changed:   []*pbi.SpatialBody{{Uid: 201, X: -999, Y: 5000, Epoch: 1, Updated: now.UnixNano()}},
	}, now)
	if east.remoteGhosts[world.ID{Number: 201}].body.X != -20 {
		t.Fatalf("stale older-epoch ghost overwrote newer ghost: %+v", east.remoteGhosts[world.ID{Number: 201}].body)
	}

	// Removal from wrong sourceKey must be ignored; matching sourceKey removes ghost cleanly.
	east.applyGhostSync(&pbi.GhostSync{SourceKey: "r:9:9", Removed: []*pbi.SpatialBody{{Uid: 201}}}, now)
	if east.remoteGhosts[world.ID{Number: 201}] == nil {
		t.Fatal("wrong sourceKey should not remove ghost")
	}
	east.applyGhostSync(&pbi.GhostSync{SourceKey: "r:-1:0", Removed: []*pbi.SpatialBody{{Uid: 201}}}, now)
	if east.remoteGhosts[world.ID{Number: 201}] != nil || s.ghosts[world.ID{Number: 201}] {
		t.Fatal("matching sourceKey failed to remove ghost")
	}

	// Stale ghost TTL sweep cleans orphaned ghosts from crashed neighbor regions.
	east.applyGhostSync(&pbi.GhostSync{
		SourceKey: "r:-1:0",
		Changed:   []*pbi.SpatialBody{{Uid: 202, X: -50, Y: 5000, Epoch: 1, Updated: now.UnixNano()}},
	}, now)
	east.sweepRemoteGhosts(now.Add(ghostStaleTTL + time.Second))
	if len(east.remoteGhosts) != 0 {
		t.Fatalf("expected stale ghost swept after TTL, remaining=%d", len(east.remoteGhosts))
	}
}

func TestHysteresisSuppressesBoundaryPingPongWithoutLockOrMigration(t *testing.T) {
	now := time.Now().UTC()
	east := &regionActor{
		worldID:  "s1",
		capacity: 128,
		policy: policy{
			half:             limit,
			safe:             256,
			ghostOverlapCm:   defaultGhostOverlapCm,
			hysteresisCm:     300,
			lockFreeCrossing: true,
		},
		bodies: map[world.ID]*pbi.SpatialBody{
			{Number: 7}: {Uid: 7, X: 50, Y: 5000, Epoch: 1, Speed: 600, Revision: 1, Credit: 200, Updated: now.UnixNano()},
		},
	}
	east.feed.key = point{X: 0, Y: 0}

	// Oscillate repeatedly across X=0 within [-290, +50] (each step <= 150cm speed credit cap)
	// -> ZERO handover, ZERO Epoch bump, ZERO distributed LOCK!
	steps := []int32{-100, +90, -140, +130, -140, -140, +140, +140}
	curTime := now
	for i, dx := range steps {
		curTime = curTime.Add(500 * time.Millisecond)
		rep, owner := east.localStepWithOwner(&pbi.SceneMove{
			Uid: 7, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: dx, Dy: 0},
		}, frameNumber(curTime), curTime)
		if rep == nil || rep.Blocked {
			t.Fatalf("step %d (dx=%d) failed or fell back to lock path: rep=%+v", i, dx, rep)
		}
		if rep.Epoch != 1 {
			t.Fatalf("step %d (dx=%d, x=%d): hysteresis failed, Epoch jumped to %d", i, dx, rep.X, rep.Epoch)
		}
		if !owner.hasOwner || owner.rx != 0 || owner.ry != 0 {
			t.Fatalf("step %d: expected owner to remain East (0,0), got %+v", i, owner)
		}
	}

	// Verify exact hysteresis threshold on both legacy region and E02 dynamic MeshCell bounds.
	if east.exceedsHysteresis(point{X: -300, Y: 5000}) {
		t.Fatal("X=-300 is on hysteresis boundary and should not exceed yet")
	}
	if !east.exceedsHysteresis(point{X: -301, Y: 5000}) {
		t.Fatal("X=-301 must exceed 300cm hysteresis and trigger one-way handover")
	}

	meshCell := &regionActor{
		meshCellID: "split_a",
		boundsMinX: 0, boundsMaxX: 6400,
		boundsMinY: -6400, boundsMaxY: 6400,
		policy: policy{half: limit, hysteresisCm: 300, ghostOverlapCm: 1500, lockFreeCrossing: true},
	}
	if !meshCell.inHysteresisBand(point{X: 6550, Y: 0}) {
		t.Fatal("expected X=6550 inside dynamic MeshCell hysteresis band [6400, 6700)")
	}
	if !meshCell.exceedsHysteresis(point{X: 6700, Y: 0}) {
		t.Fatal("expected X=6700 to exceed dynamic MeshCell hysteresis band")
	}
}

func TestLockFreeGhostHandoverEndToEndAndPingPongSuppression(t *testing.T) {
	const worldID = "s_e01"
	appName := fmt.Sprintf("e01_ghost_%d", time.Now().UnixNano())

	t.Setenv("GRAIN_WORLD_LOCKFREE_CROSSING", "true")
	t.Setenv("GRAIN_WORLD_HYSTERESIS_CM", "300")
	t.Setenv("GRAIN_WORLD_GHOST_OVERLAP_CM", "1500")

	eastSys := testkit.StartGrainSystem(t, appName,
		append([]grain.Option{
			grain.WithKind(common.WorldScopedKind(worldID, common.AvatarKind), func() grain.Actor { return NewAvatarForWorld(worldID) }),
		}, OptionsForWorld(worldID, "east", 128)...)...,
	)
	_ = testkit.StartGrainSystem(t, appName, OptionsForWorld(worldID, "west", 128)...)
	testkit.WaitKind(t, eastSys, common.WorldScopedKind(worldID, common.EastKind))
	testkit.WaitKind(t, eastSys, common.WorldScopedKind(worldID, common.WestKind))
	testkit.WaitKind(t, eastSys, common.WorldScopedKind(worldID, common.AvatarKind))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	av1, err := eastSys.ClusterRef(common.WorldScopedKind(worldID, common.AvatarKind), "c:1001")
	if err != nil {
		t.Fatalf("resolve avatar 1001 failed: %v", err)
	}
	// Spawn on East at (100, 4000) (outside central safe zone so collisions & border crossing are crisp).
	mv0, err := grain.Ask[*ret.Move_Reply](ctx, av1, &pbi.SceneMove{
		Uid: 1001, Revision: 1, SpeedCm: 600, ConnGen: 1,
		Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 100, SpawnY: 4000,
	})
	if err != nil || mv0.X != 100 {
		t.Fatalf("spawn 1001 failed: mv=%+v err=%v", mv0, err)
	}
	initialNode := mv0.RegionNode

	// Step into West geometric side (-100) within 300cm hysteresis in two legal <=150cm steps -> stays on East node, Epoch remains 1!
	for _, dx := range []int32{-100, -100} {
		time.Sleep(250 * time.Millisecond)
		mvHyst, err := grain.Ask[*ret.Move_Reply](ctx, av1, &pbi.SceneMove{
			Uid: 1001, Revision: 1, SpeedCm: 600, ConnGen: 1,
			Input: &ret.Move_Request{Dx: dx, Dy: 0},
		})
		if err != nil || mvHyst.Blocked || mvHyst.Epoch != 1 || mvHyst.RegionNode != initialNode {
			t.Fatalf("expected hysteresis suppression for dx=%d (Epoch=1, same node), got mv=%+v err=%v", dx, mvHyst, err)
		}
	}

	// Step past -300cm to -360cm in two legal <=150cm steps -> lock-free one-way GhostHandover switches authority to West node (Epoch=2)!
	time.Sleep(250 * time.Millisecond)
	mvMid, err := grain.Ask[*ret.Move_Reply](ctx, av1, &pbi.SceneMove{
		Uid: 1001, Revision: 1, SpeedCm: 600, ConnGen: 1,
		Input: &ret.Move_Request{Dx: -130, Dy: 0},
	})
	if err != nil || mvMid.Blocked || mvMid.X != -230 || mvMid.Epoch != 1 || mvMid.RegionNode != initialNode {
		t.Fatalf("expected still inside 300cm hysteresis at X=-230 (Epoch=1, same node), got mv=%+v err=%v", mvMid, err)
	}
	time.Sleep(250 * time.Millisecond)
	mvCross, err := grain.Ask[*ret.Move_Reply](ctx, av1, &pbi.SceneMove{
		Uid: 1001, Revision: 1, SpeedCm: 600, ConnGen: 1,
		Input: &ret.Move_Request{Dx: -130, Dy: 0},
	})
	if err != nil || mvCross.Blocked || mvCross.X != -360 || mvCross.Epoch != 2 || mvCross.RegionNode == initialNode {
		t.Fatalf("expected lock-free handover to West at X=-360 (Epoch=2, new node), got mv=%+v err=%v", mvCross, err)
	}
}

func TestRegionSolveWithReadOnlyRemoteGhostsDoesNotPanic(t *testing.T) {
	now := time.Now()
	reg := &regionActor{
		capacity: 16,
		policy:   policy{half: 6400, safe: 32, ghostOverlapCm: 1500, hysteresisCm: 300, lockFreeCrossing: true},
		feed:     areaFeed{key: point{X: 0, Y: 0}},
		bodies:   make(map[world.ID]*pbi.SpatialBody),
	}
	// Inject a read-only remote ghost into spatial index without placing it in authoritative a.bodies.
	reg.applyGhostSync(&pbi.GhostSync{
		SourceKey: world.CanonicalRegionKey(point{X: -1, Y: 0}),
		Changed: []*pbi.SpatialBody{
			{Uid: 9001, X: -40, Y: 0, Epoch: 1, Speed: 600, Revision: 1, Updated: now.UnixNano()},
		},
	}, now)
	_ = reg.spatial(now)

	// Calling solve() when a read-only ghost resides in index.grid must never nil-dereference a.bodies[id].
	view, err := reg.solve(&pbi.RegionOp{
		Frame: 1,
		Input: &pbi.SceneMove{
			Uid: 9002, Revision: 1, SpeedCm: 600,
			Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 200, SpawnY: 0,
		},
	}, now)
	if err != nil || view == nil || view.Result == nil || view.Result.Blocked {
		t.Fatalf("expected solve() with remote ghost in grid to succeed cleanly, got view=%+v err=%v", view, err)
	}
}
