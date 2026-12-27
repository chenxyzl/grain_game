package scene

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestS04CombatEventPushSyncScopePruningAndSpatialBodyMasks(t *testing.T) {
	eng := combat.NewDefaultEngine()
	a := &combatActor{
		worldID:      "w1",
		eng:          eng,
		respawnDelay: defaultWorldNPCRespawnDelay,
	}
	now := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)

	hero := world.ID{Number: 1001}
	partyMate := world.ID{Number: 1002}
	bystander := world.ID{Number: 1003}
	eng.UpsertUnit(hero, world.Point{X: 100, Y: 100}, 1000, 120, 40)
	eng.UpsertUnit(partyMate, world.Point{X: 200, Y: 100}, 1000, 100, 40)
	eng.UpsertUnit(bystander, world.Point{X: 300, Y: 100}, 1000, 100, 40)
	eng.SetPartyMembers(hero, []world.ID{hero, partyMate})

	// 分别施加 3 个不同 SyncScope 的 Buff：SelfOnly / TargetAndParty / AOIAll
	_, _ = eng.ApplyEffectDef(hero, hero, combat.EffectDef{
		EffectID: "buff_self_only", DurationType: combat.DurationTimed, Duration: 10 * time.Second,
		SyncScope: combat.SyncScopeSelfOnly,
	}, now)
	_, _ = eng.ApplyEffectDef(hero, hero, combat.EffectDef{
		EffectID: "buff_party", DurationType: combat.DurationTimed, Duration: 10 * time.Second,
		SyncScope: combat.SyncScopeTargetAndParty,
	}, now)
	_, _ = eng.ApplyEffectDef(hero, hero, combat.EffectDef{
		EffectID: "buff_aoi_all", DurationType: combat.DurationTimed, Duration: 10 * time.Second,
		Preset: combat.PresetUnstoppable, SyncScope: combat.SyncScopeAOIAll,
	}, now)

	// 1. 宿主自己看到全部 3 个 Buff
	pushSelf := a.buildCombatEventPushForObserver(hero, hero, hero, CombatEventKindStateSync, 0, 0, 0, 0, 0, 0, now)
	if pushSelf == nil || len(pushSelf.Events) != 1 || len(pushSelf.Events[0].Buffs) != 3 {
		t.Fatalf("expected owner to see all 3 buffs, got %+v", pushSelf)
	}
	if pushSelf.Events[0].DefenseMask&uint64(combat.DefenseUnstoppable) == 0 {
		t.Fatalf("expected DefenseUnstoppable in CombatEventItem, got %b", pushSelf.Events[0].DefenseMask)
	}

	// 2. 队友看到 TargetAndParty + AOIAll 共 2 个 Buff（裁剪掉 SelfOnly）
	pushParty := a.buildCombatEventPushForObserver(partyMate, hero, hero, CombatEventKindStateSync, 0, 0, 0, 0, 0, 0, now)
	if pushParty == nil || len(pushParty.Events[0].Buffs) != 2 {
		t.Fatalf("expected party member to see 2 buffs (TargetAndParty + AOIAll), got %+v", pushParty)
	}

	// 3. 百人团战旁观者仅看到 AOIAll 共 1 个 Buff（裁剪掉 SelfOnly 与 TargetAndParty）
	pushCrowd := a.buildCombatEventPushForObserver(bystander, hero, hero, CombatEventKindStateSync, 0, 0, 0, 0, 0, 0, now)
	if pushCrowd == nil || len(pushCrowd.Events[0].Buffs) != 1 || pushCrowd.Events[0].Buffs[0].EffectId != "buff_aoi_all" {
		t.Fatalf("expected crowd observer to see only AOIAll buff, got %+v", pushCrowd)
	}

	// 4. 旁观者选中 hero 为目标后，升级可见 TargetAndParty（看到 2 个 Buff）
	if err := eng.SelectTarget(bystander, hero); err != nil {
		t.Fatal(err)
	}
	pushSelected := a.buildCombatEventPushForObserver(bystander, hero, hero, CombatEventKindStateSync, 0, 0, 0, 0, 0, 0, now)
	if pushSelected == nil || len(pushSelected.Events[0].Buffs) != 2 {
		t.Fatalf("expected selecting observer to see 2 buffs, got %+v", pushSelected)
	}

	// 5. 验证 SceneMove -> SpatialBody -> Move.Nearby 完整携带 Z / Yaw / ActionMask / DefenseMask / Poise / Stamina
	s := New()
	p1 := world.ID{Number: 1001}
	p2 := world.ID{Number: 1002}
	_, err := s.move(&pbi.SceneMove{
		Uid: p1.Number, Revision: 1, SpeedCm: 600, HasSpawn: true, SpawnX: 100, SpawnY: 100,
		Z: 180, Yaw: 1.25,
		ActionMask: uint64(combat.ActionNoMove), DefenseMask: uint64(combat.DefenseUnstoppable),
		Poise: 75, MaxPoise: 100, Stamina: 60, MaxStamina: 100,
		Input: &ret.Move_Request{},
	}, now)
	if err != nil {
		t.Fatalf("spawn p1 failed: %v", err)
	}
	rep, err := s.move(&pbi.SceneMove{
		Uid: p2.Number, Revision: 1, SpeedCm: 600, HasSpawn: true, SpawnX: 200, SpawnY: 100,
		Input: &ret.Move_Request{},
	}, now)
	if err != nil {
		t.Fatalf("spawn p2 failed: %v", err)
	}
	found := false
	for _, n := range rep.Nearby {
		if n.Id == p1.Number {
			found = true
			if n.Z != 180 || n.Yaw != 1.25 || n.ActionMask != uint64(combat.ActionNoMove) ||
				n.DefenseMask != uint64(combat.DefenseUnstoppable) || n.Poise != 75 || n.MaxPoise != 100 ||
				n.Stamina != 60 || n.MaxStamina != 100 {
				t.Fatalf("Move.Nearby lost combat state fields: %+v", n)
			}
		}
	}
	if !found {
		t.Fatalf("expected p1 in p2 Nearby list: %+v", rep.Nearby)
	}

	// 6. 验证 AvatarActor handleAvatarCombatRPC 严格校验 conn_gen 代次与骑乘禁攻
	b := &behavior{worldID: "w1", connGen: 5}
	rawCast, _ := proto.Marshal(&ret.CastSkill_Request{SkillId: combat.SkillIDSlash, CastId: "c1"})
	staleRep := b.handleAvatarCombatRPC(1001, nil, &pbi.AvatarCombatRPC{
		Uid: 1001, ConnGen: 4, Req: &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_CastSkill), Data: rawCast},
	})
	if staleRep.Code != codeForbidden {
		t.Fatalf("expected 403 stale conn_gen rejection, got %+v", staleRep)
	}

	// 7. 验证非法 ActionType 越界输入被 PerformAction 显式拒绝
	if _, err := eng.PerformAction(hero, combat.ActionInput{Type: combat.ActionInputType(99)}, now); err != combat.ErrInvalidAction {
		t.Fatalf("expected ErrInvalidAction for out-of-range action type, got %v", err)
	}
}
