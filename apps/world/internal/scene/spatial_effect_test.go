package scene

import (
	"testing"
	"time"

	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestS02RegionSpatialEffectCrossRegionHandoffObstacleAndPassThrough(t *testing.T) {
	now := time.Unix(1700205000, 0).UTC()

	// 1. Cross-region projectile handoff dedup, HitSet preservation, cancel tombstone & instance isolation
	east := NewRegionSpatialEffectManager("w1:overworld")
	west := NewRegionSpatialEffectManager("w1:overworld")
	dungeon := NewRegionSpatialEffectManager("w1:crypt_1")

	proj := &RegionProjectile{
		ID:            "proj-1",
		InstanceKey:   "w1:overworld",
		OwnerID:       world.ID{Number: 1},
		Faction:       combat.FactionDawn,
		Pos:           world.Point{X: -10, Y: 0},
		VelX:          1000,
		HitRadiusCm:   60,
		PierceLeft:    2,
		Interceptable: true,
		ExpiresAt:     now.Add(5 * time.Second),
	}
	if err := east.SpawnProjectile(proj); err != nil {
		t.Fatal(err)
	}
	victim := world.ID{Number: 50, NPC: true}
	if first, _ := east.RecordProjectileHit("proj-1", victim); !first {
		t.Fatalf("expected first hit on victim")
	}

	handoff, ok := east.ExportProjectileForHandoff("proj-1")
	if !ok || handoff.TransferVersion != 1 {
		t.Fatalf("expected transfer version 1, got %+v ok=%v", handoff, ok)
	}
	// Cross-instance isolation rejects dungeon import!
	if err := dungeon.ImportProjectileFromHandoff(handoff); err != errSpatialCrossInstance {
		t.Fatalf("expected errSpatialCrossInstance, got %v", err)
	}
	if err := west.ImportProjectileFromHandoff(handoff); err != nil {
		t.Fatalf("west import failed: %v", err)
	}
	// Duplicate handoff with same version rejected!
	if err := west.ImportProjectileFromHandoff(handoff); err != errSpatialStaleHandoff {
		t.Fatalf("expected errSpatialStaleHandoff on duplicate delivery, got %v", err)
	}
	// HitSet preserved across region handoff: same victim NOT hit twice!
	if first, _ := west.RecordProjectileHit("proj-1", victim); first {
		t.Fatalf("expected cross-region HitSet to prevent duplicate damage")
	}
	// Cancel tombstone prevents resurrection!
	west.CancelProjectile("proj-1")
	handoff.TransferVersion = 2
	if err := west.ImportProjectileFromHandoff(handoff); err != errSpatialCancelled {
		t.Fatalf("expected errSpatialCancelled tombstone, got %v", err)
	}

	// 2. Scene dynamic obstacle (冰墙/盾墙) blocks movement until destroyed, while NoUnitCollision passes through units!
	s := New()
	p1 := world.ID{Number: 1}
	p2 := world.ID{Number: 2}
	_, _ = s.move(&pbi.SceneMove{Uid: p1.Number, Revision: 1, SpeedCm: 800, HasSpawn: true, SpawnX: 0, SpawnY: 0, Input: &ret.Move_Request{}}, now)
	_, _ = s.move(&pbi.SceneMove{Uid: p2.Number, Revision: 1, SpeedCm: 400, HasSpawn: true, SpawnX: 90, SpawnY: 0, Input: &ret.Move_Request{}}, now)

	// Without NoUnitCollision, p1 is body-blocked by p2 at X=90 (combat doorway tactical blocking!).
	repBlocked, err := s.move(&pbi.SceneMove{Uid: p1.Number, Revision: 1, SpeedCm: 400, Input: &ret.Move_Request{Dx: 100, Dy: 0}}, now.Add(time.Second))
	if err != nil || !repBlocked.Blocked {
		t.Fatalf("expected tactical player body-blocking without NoUnitCollision, got %+v err=%v", repBlocked, err)
	}
	// With NoUnitCollision (DefenseNoUnitCollision), p1 passes cleanly past p2 to X=180 (clear of p2 at X=90)!
	repPass, err := s.move(&pbi.SceneMove{Uid: p1.Number, Revision: 1, SpeedCm: 800, NoUnitCollision: true, Input: &ret.Move_Request{Dx: 180, Dy: 0}}, now.Add(2*time.Second))
	if err != nil || repPass.Blocked || repPass.X != 180 {
		t.Fatalf("expected NoUnitCollision to pass through unit, got %+v err=%v", repPass, err)
	}

	// Dynamic Ice Wall at (280, 0) blocks even NoUnitCollision until destroyed!
	_ = s.SpatialEffects().SpawnObstacle(&RegionObstacle{
		ID: "ice_wall_1", Center: world.Point{X: 280, Y: 0}, RadiusCm: 60, HP: 200, MaxHP: 200, ExpiresAt: now.Add(30 * time.Second),
	})
	repWall, err := s.move(&pbi.SceneMove{Uid: p1.Number, Revision: 1, SpeedCm: 800, NoUnitCollision: true, Input: &ret.Move_Request{Dx: 100, Dy: 0}}, now.Add(3*time.Second))
	if err != nil || !repWall.Blocked {
		t.Fatalf("expected dynamic Ice Wall to block movement, got %+v err=%v", repWall, err)
	}
	if !s.SpatialEffects().DamageObstacle("ice_wall_1", 250) {
		t.Fatalf("expected Ice Wall destroyed")
	}
	repAfter, err := s.move(&pbi.SceneMove{Uid: p1.Number, Revision: 1, SpeedCm: 800, Input: &ret.Move_Request{Dx: 100, Dy: 0}}, now.Add(4*time.Second))
	if err != nil || repAfter.Blocked || repAfter.X != 280 {
		t.Fatalf("expected passage cleared after Ice Wall destroyed, got %+v err=%v", repAfter, err)
	}

	// 3. NPCAgent unified ThreatOp (Taunt CopyTopPlusPct & ClearAll)
	npc := NewNPCAgent(world.ID{Number: 10, NPC: true}, world.Point{X: 3800, Y: 0}, 1000)
	dps := world.ID{Number: 1}
	tank := world.ID{Number: 2}
	npc.OnDamaged(dps, 500, now)
	if npc.Target == nil || *npc.Target != dps {
		t.Fatalf("expected DPS top threat")
	}
	npc.ApplyThreatOp(tank, combat.ThreatOpDef{Kind: combat.ThreatOpCopyTopPlusPct, Value: 1000})
	if npc.Target == nil || *npc.Target != tank || npc.ThreatOf(tank) != 550 {
		t.Fatalf("expected Tank taunt threat 550 (+10%%) taking aggro, got target=%v threat=%d", npc.Target, npc.ThreatOf(tank))
	}
	npc.ApplyThreatOp(tank, combat.ThreatOpDef{Kind: combat.ThreatOpClearAll})
	if npc.Target == nil || *npc.Target != dps {
		t.Fatalf("expected aggro back to DPS after tank cleared threat")
	}
}
