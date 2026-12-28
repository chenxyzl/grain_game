package scene

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/meshctrl"
	"grain_game/apps/shared/testkit"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestCityNoPlayerCollisionHighCapacityAndStaticWallIntact(t *testing.T) {
	s := New()
	s.policy = policy{
		half:                  limit,
		safe:                  256,
		low:                   point{X: -3200, Y: -3200},
		high:                  point{X: 3200, Y: 3200},
		statics: world.NewStaticMap(
			world.StaticObstacle{ID: "city_tree", Kind: world.ObstacleCircle, X: 300, Y: 300, Radius: 40},
		),
		cities:                world.DefaultCityCatalog(),
		cityNoPlayerCollision: true,
		cityBroadcastInterval: 200 * time.Millisecond,
	}
	now := time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)

	// 1. Inside capital city (0,0), two players must be able to walk through each other without blocking.
	if rep, err := s.move(&pbi.SceneMove{Uid: 1, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 0, SpawnY: 0}, now); err != nil || rep.X != 0 {
		t.Fatalf("spawn p1 failed: rep=%+v err=%v", rep, err)
	}
	if rep, err := s.move(&pbi.SceneMove{Uid: 2, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 50, SpawnY: 0}, now); err != nil || rep.X != 50 {
		t.Fatalf("spawn p2 failed: rep=%+v err=%v", rep, err)
	}
	repWalk, err := s.move(&pbi.SceneMove{Uid: 2, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: -50, Dy: 0}}, now.Add(time.Second))
	if err != nil || repWalk.Blocked || repWalk.X != 0 || !repWalk.NonCombat {
		t.Fatalf("expected player-vs-player pass-through inside capital city, got rep=%+v err=%v", repWalk, err)
	}

	// 2. Peripheral capital city (Ember Citadel at -25600, 0) is also recognized as non-combat high-capacity safe zone.
	repEmber, err := s.move(&pbi.SceneMove{Uid: 3, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: -25600, SpawnY: 0}, now)
	if err != nil || !repEmber.NonCombat || repEmber.Capacity != 256 {
		t.Fatalf("expected Ember Citadel non-combat capacity 256, got rep=%+v err=%v", repEmber, err)
	}

	// 3. Static building/tree collider inside safe zone MUST still block movement.
	if _, err := s.move(&pbi.SceneMove{Uid: 4, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 150, SpawnY: 300}, now); err != nil {
		t.Fatalf("spawn p4 failed: %v", err)
	}
	repTree, err := s.move(&pbi.SceneMove{Uid: 4, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: 150, Dy: 0}}, now.Add(time.Second))
	if err != nil || !repTree.Blocked {
		t.Fatalf("expected static tree collider to block even with cityNoPlayerCollision, got rep=%+v err=%v", repTree, err)
	}

	// 4. Outside capital cities (wilderness at 8000, 0), player-vs-player collision remains active.
	if _, err := s.move(&pbi.SceneMove{Uid: 5, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 8000, SpawnY: 0}, now); err != nil {
		t.Fatalf("spawn p5 failed: %v", err)
	}
	if _, err := s.move(&pbi.SceneMove{Uid: 6, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 8100, SpawnY: 0}, now); err != nil {
		t.Fatalf("spawn p6 failed: %v", err)
	}
	repWild, err := s.move(&pbi.SceneMove{Uid: 6, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: -100, Dy: 0}}, now.Add(time.Second))
	if err != nil || !repWild.Blocked || repWild.NonCombat {
		t.Fatalf("expected wilderness player collision active, got rep=%+v err=%v", repWild, err)
	}
}

func TestDungeonInstanceNoPlayerCollisionAndStaticObstacleIntact(t *testing.T) {
	s := New()
	s.SetInstanceMode(true)
	s.policy = policy{
		half: limit,
		safe: 256,
		low:  point{X: -3200, Y: -3200},
		high: point{X: 3200, Y: 3200},
		statics: world.NewStaticMap(
			world.StaticObstacle{ID: "boss_pillar", Kind: world.ObstacleCircle, X: 8200, Y: 0, Radius: 40},
		),
		cityNoPlayerCollision: true,
	}
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	// 1. 副本战斗区 (8000, 0) 内：两名玩家可自由重叠/穿行（无玩家间碰撞，杜绝集合分摊互相卡位）
	if _, err := s.move(&pbi.SceneMove{Uid: 101, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 8000, SpawnY: 0}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.move(&pbi.SceneMove{Uid: 102, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 8100, SpawnY: 0}, now); err != nil {
		t.Fatal(err)
	}
	repPass, err := s.move(&pbi.SceneMove{Uid: 102, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: -100, Dy: 0}}, now.Add(time.Second))
	if err != nil || repPass.Blocked || repPass.X != 8000 {
		t.Fatalf("expected dungeon instance players to have NO player-vs-player collision, got rep=%+v err=%v", repPass, err)
	}

	// 2. 副本内静态柱子/墙体仍严格阻挡玩家穿墙
	repPillar, err := s.move(&pbi.SceneMove{Uid: 102, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: 200, Dy: 0}}, now.Add(2*time.Second))
	if err != nil || !repPillar.Blocked {
		t.Fatalf("expected static dungeon pillar to still block player movement, got rep=%+v err=%v", repPillar, err)
	}
}

func TestRegionBroadcastIntervalSlowsInCityOnlyRegions(t *testing.T) {
	r := &regionActor{
		policy: policy{
			cities:                world.DefaultCityCatalog(),
			cityBroadcastInterval: 200 * time.Millisecond,
		},
		bodies: map[world.ID]*pbi.SpatialBody{
			{Number: 1}: {Uid: 1, X: 100, Y: 0},
		},
	}
	if got := r.broadcastInterval(); got != 200*time.Millisecond {
		t.Fatalf("expected 200ms broadcast interval for city-only region, got %v", got)
	}
	// Adding a wilderness player switches broadcast back to 100ms (2*framePeriod) for combat responsiveness.
	r.bodies[world.ID{Number: 2}] = &pbi.SpatialBody{Uid: 2, X: 9000, Y: 0}
	if got := r.broadcastInterval(); got != 2*framePeriod {
		t.Fatalf("expected 100ms broadcast interval when wilderness player present, got %v", got)
	}
}

func TestRegionSnapshotSplitPartitionAndMergeAppend(t *testing.T) {
	now := time.Now().UTC()
	src := &regionActor{
		worldID:    "s1",
		sceneID:    "overworld",
		meshCellID: "root",
		capacity:   128,
		policy:     policy{half: 51200, safe: 256},
		bodies: map[world.ID]*pbi.SpatialBody{
			{Number: 101}: {Uid: 101, X: -1500, Y: 200, Epoch: 3, Updated: now.UnixNano()},
			{Number: 102}: {Uid: 102, X: 1800, Y: -300, Epoch: 4, Updated: now.UnixNano()},
		},
		zones: []*pbi.SpatialZone{
			{X: -1600, Y: 0, Disk: true},
			{X: 1600, Y: 0, Disk: true},
		},
	}
	src.feed.started = 777
	src.log.version = 42

	topo := world.NewInitialMeshTopology("s1", 51200, "slot-a", "")
	_, childA, childB, err := topo.PlanSplit("root", "slot-b", world.MeshSplitAxisX, 0)
	if err != nil {
		t.Fatalf("PlanSplit failed: %v", err)
	}

	// Export split snapshots -> strictly partitioned across X=0 with journal/started continuity.
	snaps := src.exportSnapshots(&pbi.RegionHandoverExportReq{
		HandoverId:   "ho-split-1",
		NextEpoch:    childA.CellEpoch,
		SplitTargets: []*pbi.MeshCellProto{childA.ToProto(), childB.ToProto()},
	}, now)
	if len(snaps) != 2 {
		t.Fatalf("expected 2 split snapshots, got %d", len(snaps))
	}
	if len(snaps[0].Bodies) != 1 || snaps[0].Bodies[0].Uid != 101 || len(snaps[0].Closed) != 1 {
		t.Fatalf("unexpected left split snapshot: %+v", snaps[0])
	}
	if len(snaps[1].Bodies) != 1 || snaps[1].Bodies[0].Uid != 102 || len(snaps[1].Closed) != 1 {
		t.Fatalf("unexpected right split snapshot: %+v", snaps[1])
	}

	// Import into two separate child regionActors and verify lossless merge-append back into one!
	dstA := &regionActor{capacity: 128, policy: src.policy}
	dstB := &regionActor{capacity: 128, policy: src.policy}
	dstA.applyImport(&pbi.RegionHandoverImportReq{HandoverId: "ho-split-1", Snapshot: snaps[0]})
	dstB.applyImport(&pbi.RegionHandoverImportReq{HandoverId: "ho-split-1", Snapshot: snaps[1]})
	if dstA.log.version != 42 || dstA.feed.started <= 777 || dstB.meshEpoch != childB.CellEpoch {
		t.Fatalf("journal/feed/epoch not preserved or bumped: A=%d/%d B_epoch=%d", dstA.log.version, dstA.feed.started, dstB.meshEpoch)
	}

	merged := &regionActor{capacity: 128, policy: src.policy}
	merged.applyImport(&pbi.RegionHandoverImportReq{HandoverId: "ho-merge-1", Snapshot: snaps[0], MergeAppend: false})
	merged.applyImport(&pbi.RegionHandoverImportReq{HandoverId: "ho-merge-1", Snapshot: snaps[1], MergeAppend: true})
	if len(merged.bodies) != 2 || len(merged.zones) != 2 {
		t.Fatalf("expected 2 bodies and 2 zones after merge append, got %d / %d", len(merged.bodies), len(merged.zones))
	}
}

func TestLocalStepRespectsDynamicMeshCellBoundaryAndHandoverFreeze(t *testing.T) {
	now := time.Now().UTC()
	frame := frameNumber(now)
	// A split MeshCell covering X in [0, 12800), Y in [0, 25600) inside legacy Region (0,0).
	r := &regionActor{
		worldID:    "s1",
		sceneID:    "overworld",
		meshCellID: "split_left",
		boundsMinX: 0,
		boundsMaxX: 12800,
		boundsMinY: 0,
		boundsMaxY: 25600,
		capacity:   128,
		policy:     policy{half: 51200, safe: 256},
		bodies: map[world.ID]*pbi.SpatialBody{
			// Near dynamic split edge X=12800 (distance 1000cm < 3800cm margin) -> MUST return nil to force cross-cell transaction.
			{Number: 1}: {Uid: 1, X: 11800, Y: 10000, Speed: 600, Revision: 1, Credit: 150, Updated: now.UnixNano()},
			// Safely inside [3800, 9000) x [3800, 21800) -> localStep fast path succeeds!
			{Number: 2}: {Uid: 2, X: 6400, Y: 10000, Speed: 600, Revision: 1, Credit: 150, Updated: now.UnixNano()},
		},
	}

	if rep := r.localStep(&pbi.SceneMove{Uid: 1, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: 40}}, frame, now); rep != nil {
		t.Fatalf("expected localStep nil near dynamic BSP split boundary X=12800, got %+v", rep)
	}
	if rep := r.localStep(&pbi.SceneMove{Uid: 2, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: 40}}, frame, now); rep == nil || rep.X != 6440 {
		t.Fatalf("expected localStep fast path inside split cell interior, got %+v", rep)
	}

	// While handingOver == true, drain() must NOT touch queued waiters or mutate token.
	r.handingOver = true
	r.queue = []waiter{{deadline: now.Add(-time.Second)}}
	r.drain(now)
	if len(r.queue) != 1 {
		t.Fatalf("expected drain() to be no-op while handingOver, queue len=%d", len(r.queue))
	}
}

func TestLiveWorldZeroDowntimeDrainSplitMergeEndToEnd(t *testing.T) {
	world.ResetMeshDirectory()
	world.ResetCityOverflowDirectory()
	defer world.ResetMeshDirectory()
	defer world.ResetCityOverflowDirectory()

	const worldID = "s_mesh"
	appName := fmt.Sprintf("mesh_e2e_%d", time.Now().UnixNano())

	// 1. Start Game control-plane node hosting MeshControllerKind.
	ctrlSys := testkit.StartGrainSystem(t, appName,
		grain.WithKind(common.MeshControllerKind, func() grain.Actor {
			return meshctrl.NewActorWithOptions(meshctrl.Options{
				WorldHalfCm:            51200,
				CityOverflowHighPct:    85,
				CityOverflowLowPct:     70,
				CityOverflowCloseDelay: 5 * time.Minute,
			})
		}),
	)

	// 2. Start World-v1 (slot-v1) hosting Avatar + slot-v1 Region & Combat.
	worldV1 := testkit.StartGrainSystem(t, appName,
		append([]grain.Option{
			grain.WithKind(common.WorldScopedKind(worldID, common.AvatarKind), func() grain.Actor { return NewAvatarForWorld(worldID) }),
			grain.WithKind(common.WorldScopedKind(worldID, common.NPCKind), func() grain.Actor { return NewNPCForWorld(worldID) }),
		}, OptionsForWorldMesh(worldID, "slot-v1", 128)...)...,
	)
	testkit.WaitKind(t, ctrlSys, common.WorldScopedKind(worldID, common.AvatarKind))
	testkit.WaitKind(t, ctrlSys, common.MeshSlotRegionKind(worldID, "slot-v1"))
	testkit.WaitKind(t, ctrlSys, common.MeshSlotCombatKind(worldID, "slot-v1"))
	testkit.WaitKind(t, worldV1, common.MeshControllerKind)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ctrlRef, err := ctrlSys.ClusterRef(common.MeshControllerKind, common.MeshControllerSingletonName)
	if err != nil {
		t.Fatalf("resolve MeshController failed: %v", err)
	}

	// Register slot-v1 -> becomes initial root owner + combat owner.
	reg1, err := grain.Ask[*pbi.MeshRegisterSlotReply](ctx, ctrlRef, &pbi.MeshRegisterSlotReq{
		WorldId: worldID, SlotId: "slot-v1", NodeId: worldV1.NodeID(),
	})
	if err != nil || !reg1.Ok || reg1.Topology.CombatSlotId != "slot-v1" {
		t.Fatalf("register slot-v1 failed: rep=%+v err=%v", reg1, err)
	}
	world.PublishMeshTopology(world.MeshTopologyFromProto(reg1.Topology))

	// Spawn two players on opposite sides of X=0 (for later BSP split test) and move player 1001.
	av1, err := ctrlSys.ClusterRef(common.WorldScopedKind(worldID, common.AvatarKind), "c:1001")
	if err != nil {
		t.Fatalf("resolve avatar 1001 failed: %v", err)
	}
	mv1, err := grain.Ask[*ret.Move_Reply](ctx, av1, &pbi.SceneMove{
		Uid: 1001, Revision: 1, SpeedCm: 600, ConnGen: 1,
		Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: -1200, SpawnY: 0,
	})
	if err != nil || mv1.X != -1200 {
		t.Fatalf("spawn p1001 on world-v1 failed: mv=%+v err=%v", mv1, err)
	}
	av2, err := ctrlSys.ClusterRef(common.WorldScopedKind(worldID, common.AvatarKind), "c:1002")
	if err != nil {
		t.Fatalf("resolve avatar 1002 failed: %v", err)
	}
	mv2, err := grain.Ask[*ret.Move_Reply](ctx, av2, &pbi.SceneMove{
		Uid: 1002, Revision: 1, SpeedCm: 600, ConnGen: 1,
		Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 1200, SpawnY: 0,
	})
	if err != nil || mv2.X != 1200 {
		t.Fatalf("spawn p1002 on world-v1 failed: mv=%+v err=%v", mv2, err)
	}

	// Perform live combat on World-v1 in the wild outside the safe zone (buff + slash damage on NPC #1).
	cRef1, err := meshctrl.CombatRef(ctrlSys, worldID)
	if err != nil {
		t.Fatalf("resolve combat on slot-v1 failed: %v", err)
	}
	npc1Spawn := combat.MonsterSpawnPos(1)
	cRef1.Tell(&pbi.CombatUpsertUnit{Uid: 1001, X: npc1Spawn.X - 100, Y: npc1Spawn.Y, MaxHp: 1000, Attack: 60, Defense: 10, Faction: combat.FactionDawn})
	if _, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatOpReply](ctx, ctrlSys, worldID, &pbi.CombatSelectTarget{Uid: 1001, TargetId: 1, Npc: true}); err != nil {
		t.Fatalf("select target failed: %v", err)
	}
	if rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatCastReply](ctx, ctrlSys, worldID, &pbi.CombatCastSkill{Uid: 1001, SkillId: 2, CastId: "handover-buff-1"}); err != nil || !rep.Ok {
		t.Fatalf("cast buff on v1 failed: rep=%+v err=%v", rep, err)
	}
	slashRep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatCastReply](ctx, ctrlSys, worldID, &pbi.CombatCastSkill{Uid: 1001, SkillId: 1, CastId: "handover-slash-1"})
	if err != nil || !slashRep.Ok || slashRep.Result.Damage <= 0 {
		t.Fatalf("cast slash on v1 failed: rep=%+v err=%v", slashRep, err)
	}
	expectedNPCHP := slashRep.Result.TargetHp

	// 3. Boot World-v2 (slot-v2) as hot upgrade node: zero hash churn on slot-v1!
	worldV2 := testkit.StartGrainSystem(t, appName,
		append([]grain.Option{
			grain.WithKind(common.WorldScopedKind(worldID, common.AvatarKind), func() grain.Actor { return NewAvatarForWorld(worldID) }),
			grain.WithKind(common.WorldScopedKind(worldID, common.NPCKind), func() grain.Actor { return NewNPCForWorld(worldID) }),
		}, OptionsForWorldMesh(worldID, "slot-v2", 128)...)...,
	)
	testkit.WaitKind(t, ctrlSys, common.MeshSlotRegionKind(worldID, "slot-v2"))
	testkit.WaitKind(t, ctrlSys, common.MeshSlotCombatKind(worldID, "slot-v2"))
	testkit.WaitKind(t, worldV1, common.MeshSlotRegionKind(worldID, "slot-v2"))
	testkit.WaitKind(t, worldV2, common.MeshControllerKind)
	reg2, err := grain.Ask[*pbi.MeshRegisterSlotReply](ctx, ctrlRef, &pbi.MeshRegisterSlotReq{
		WorldId: worldID, SlotId: "slot-v2", NodeId: worldV2.NodeID(),
	})
	if err != nil || !reg2.Ok {
		t.Fatalf("register slot-v2 failed: rep=%+v err=%v", reg2, err)
	}

	// 4. Execute zero-downtime live drain: slot-v1 -> slot-v2 (migrates Region + Combat losslessly).
	drainRep, err := grain.Ask[*pbi.MeshDrainSlotReply](ctx, ctrlRef, &pbi.MeshDrainSlotReq{
		WorldId: worldID, FromSlotId: "slot-v1", ToSlotId: "slot-v2",
	})
	if err != nil || !drainRep.Ok || drainRep.MigratedCells != 1 || !drainRep.CombatMigrated {
		t.Fatalf("live drain slot-v1 -> slot-v2 failed: rep=%+v err=%v", drainRep, err)
	}

	// 5. Gracefully shut down old World-v1 completely!
	shutCtx, shutCancel := context.WithTimeout(ctx, 5*time.Second)
	_ = worldV1.Shutdown(shutCtx)
	shutCancel()

	// 6. Verify player 1001 continues moving seamlessly on World-v2 from exact (-1200,0) with zero reset!
	time.Sleep(150 * time.Millisecond)
	mvAfter, err := grain.Ask[*ret.Move_Reply](ctx, av1, &pbi.SceneMove{
		Uid: 1001, Revision: 1, SpeedCm: 600, ConnGen: 1,
		Input: &ret.Move_Request{Dx: 40, Dy: 0},
	})
	if err != nil || mvAfter.Blocked || mvAfter.X != -1160 {
		t.Fatalf("expected seamless movement on world-v2 from -1200 to -1160, got mv=%+v err=%v", mvAfter, err)
	}

	// Verify Combat state (NPC HP + duplicate cast rejection) survived intact on World-v2!
	npcSt, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatUnitStatusReply](ctx, ctrlSys, worldID, &pbi.CombatUnitStatusReq{Uid: 1, Npc: true})
	if err != nil || !npcSt.Ok || npcSt.Hp != expectedNPCHP {
		t.Fatalf("expected NPC #1 HP %d preserved on world-v2, got st=%+v err=%v", expectedNPCHP, npcSt, err)
	}
	dupRep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatCastReply](ctx, ctrlSys, worldID, &pbi.CombatCastSkill{Uid: 1001, SkillId: 1, CastId: "handover-slash-1"})
	if err != nil || dupRep.Ok {
		t.Fatalf("expected duplicate cast_id still rejected on world-v2, got rep=%+v err=%v", dupRep, err)
	}

	// 7. Boot World-v3 (slot-v3) and perform live BSP Split of "root" across slot-v2 & slot-v3!
	worldV3 := testkit.StartGrainSystem(t, appName, OptionsForWorldMesh(worldID, "slot-v3", 128)...)
	if reg3, err := grain.Ask[*pbi.MeshRegisterSlotReply](ctx, ctrlRef, &pbi.MeshRegisterSlotReq{
		WorldId: worldID, SlotId: "slot-v3", NodeId: worldV3.NodeID(),
	}); err != nil || !reg3.Ok {
		t.Fatalf("register slot-v3 failed: rep=%+v err=%v", reg3, err)
	}

	splitRep, err := grain.Ask[*pbi.MeshSplitCellReply](ctx, ctrlRef, &pbi.MeshSplitCellReq{
		WorldId: worldID, CellId: "root", TargetSlotId: "slot-v3", Axis: world.MeshSplitAxisX, SplitCoord: 0,
	})
	if err != nil || !splitRep.Ok || len(splitRep.Topology.Cells) != 2 {
		t.Fatalf("dynamic BSP split failed: rep=%+v err=%v", splitRep, err)
	}

	// Both players on opposite sides of X=0 continue moving without loss!
	time.Sleep(150 * time.Millisecond)
	mvLeft, err := grain.Ask[*ret.Move_Reply](ctx, av1, &pbi.SceneMove{
		Uid: 1001, Revision: 1, SpeedCm: 600, ConnGen: 1,
		Input: &ret.Move_Request{Dx: -40, Dy: 0},
	})
	if err != nil || mvLeft.Blocked || mvLeft.X != -1200 {
		t.Fatalf("expected player 1001 continuous move on left split cell, got mv=%+v err=%v", mvLeft, err)
	}
	mvRight, err := grain.Ask[*ret.Move_Reply](ctx, av2, &pbi.SceneMove{
		Uid: 1002, Revision: 1, SpeedCm: 600, ConnGen: 1,
		Input: &ret.Move_Request{Dx: 40, Dy: 0},
	})
	if err != nil || mvRight.Blocked || mvRight.X != 1240 {
		t.Fatalf("expected player 1002 continuous move on right split cell, got mv=%+v err=%v", mvRight, err)
	}

	// 8. Re-merge root_a + root_b back onto slot-v3 and verify continuity!
	mergeRep, err := grain.Ask[*pbi.MeshMergeCellsReply](ctx, ctrlRef, &pbi.MeshMergeCellsReq{
		WorldId: worldID, CellAId: "root_a", CellBId: "root_b", TargetSlotId: "slot-v3",
	})
	if err != nil || !mergeRep.Ok || len(mergeRep.Topology.Cells) != 1 {
		t.Fatalf("dynamic cell merge failed: rep=%+v err=%v", mergeRep, err)
	}
	time.Sleep(150 * time.Millisecond)
	mvMerged, err := grain.Ask[*ret.Move_Reply](ctx, av2, &pbi.SceneMove{
		Uid: 1002, Revision: 1, SpeedCm: 600, ConnGen: 1,
		Input: &ret.Move_Request{Dx: -40, Dy: 0},
	})
	if err != nil || mvMerged.Blocked || mvMerged.X != 1200 {
		t.Fatalf("expected player 1002 continuous move after cell merge, got mv=%+v err=%v", mvMerged, err)
	}
}
