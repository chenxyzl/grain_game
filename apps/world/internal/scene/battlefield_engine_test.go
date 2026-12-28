package scene

import (
	"errors"
	"testing"
	"time"

	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/world"
)

// TestM04BattlefieldGateBlockingPhaseStepAndStrongholdSettlement 验证 M04 核心机制：
// 1. 中央 2.8m 狭窄城门：实体墙不可穿墙（即便开启无碰撞）；敌方双 T 并排站位封死城门时，普通移动被敌方碰撞体挡回（堵门特色）；
// 2. 潜行破阵：激活 usePhaseStep (DefenseNoUnitCollision) 可无视敌方堵门碰撞体穿人绕后；
// 3. 三据点占领与胜负结算：占领西关+中路累计积分至 1000 触发 NewlySettled，胜负双方产出差异化金币/赛季分/帮会荣誉。
func TestM04BattlefieldGateBlockingPhaseStepAndStrongholdSettlement(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	bf, err := NewBattlefieldState("gw_test_1", BattleModeGuildWar, t0)
	if err != nil {
		t.Fatalf("NewBattlefieldState failed: %v", err)
	}

	const dawnAttacker uint64 = 5001
	const dawnCapper uint64 = 5002
	const emberTank1 uint64 = 6001
	const emberTank2 uint64 = 6002

	if _, err := bf.JoinFighter(dawnAttacker, combat.FactionDawn, "guild_dawn", 2200, 220, 80, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := bf.JoinFighter(dawnCapper, combat.FactionDawn, "guild_dawn", 2200, 220, 80, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := bf.JoinFighter(emberTank1, combat.FactionEmber, "guild_ember", 3200, 150, 140, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := bf.JoinFighter(emberTank2, combat.FactionEmber, "guild_ember", 3200, 150, 140, t0); err != nil {
		t.Fatal(err)
	}

	// 1. 实体墙段严禁穿越（即使开启 usePhaseStep 也必须拦截），包括从门洞边缘斜向擦角穿墙
	bf.SetFighterPos(dawnAttacker, world.Point{X: -300, Y: 500}, t0)
	if _, err := bf.MoveUnit(dawnAttacker, world.Point{X: 300, Y: 500}, true, t0.Add(50*time.Millisecond)); !errors.Is(err, errcode.ErrBattlefieldBlockedByGate) {
		t.Fatalf("expected solid fortress wall to block even with phase step, got err=%v", err)
	}
	bf.SetFighterPos(dawnAttacker, world.Point{X: 0, Y: 0}, t0)
	if _, err := bf.MoveUnit(dawnAttacker, world.Point{X: 160, Y: 280}, true, t0.Add(60*time.Millisecond)); !errors.Is(err, errcode.ErrBattlefieldBlockedByGate) {
		t.Fatalf("expected diagonal wall corner clip to be blocked, got err=%v", err)
	}

	// 2. 双 T 堵死 2.8m 狭窄隘口城门：Ember Tank1 在 (0, -70)，Tank2 在 (0, 70)
	bf.SetFighterPos(emberTank1, world.Point{X: 0, Y: -70}, t0)
	bf.SetFighterPos(emberTank2, world.Point{X: 0, Y: 70}, t0)
	bf.SetFighterPos(dawnAttacker, world.Point{X: -250, Y: 0}, t0)

	snapGate := bf.SnapshotProto(t0)
	if snapGate.GateBlockers != 2 {
		t.Fatalf("expected 2 gate blockers sealing doorway, got %d", snapGate.GateBlockers)
	}

	// 普通冲锋穿过城门必须被敌方碰撞体挡住（战术堵门特色）
	if _, err := bf.MoveUnit(dawnAttacker, world.Point{X: 250, Y: 0}, false, t0.Add(100*time.Millisecond)); !errors.Is(err, errcode.ErrBattlefieldBlockedByGate) {
		t.Fatalf("expected enemy gate blockers to block normal movement, got err=%v", err)
	}

	// 3. 开启潜行穿步 (DefenseNoUnitCollision) 成功穿过敌方双 T 防线绕后破阵！
	mv, err := bf.MoveUnit(dawnAttacker, world.Point{X: 250, Y: 0}, true, t0.Add(150*time.Millisecond))
	if err != nil {
		t.Fatalf("expected phase step to pass gate blockers, got err=%v", err)
	}
	if !mv.Moved || !mv.PhasedThrough || mv.Pos.X != 250 || mv.Pos.Y != 0 {
		t.Fatalf("unexpected phase-through move outcome: %+v", mv)
	}

	// 4. 据点占领与积分结算：Dawn 占领西关 (-2200,0) 与东营 (2200,0)，把双 Ember 移出中路让 Dawn 快速累计 1000 分获胜
	bf.SetFighterPos(dawnCapper, world.Point{X: bfStrongholdWestX, Y: 0}, t0.Add(200*time.Millisecond))
	bf.SetFighterPos(dawnAttacker, world.Point{X: bfStrongholdEastX, Y: 0}, t0.Add(200*time.Millisecond))
	bf.SetFighterPos(emberTank1, world.Point{X: 3400, Y: 0}, t0.Add(200*time.Millisecond))
	bf.SetFighterPos(emberTank2, world.Point{X: 3400, Y: 200}, t0.Add(200*time.Millisecond))

	var settled BattlefieldTickOutcome
	cur := t0
	for sec := 1; sec <= 60; sec++ {
		cur = t0.Add(time.Duration(sec) * time.Second)
		out := bf.Tick(cur)
		if out.NewlySettled {
			settled = out
			break
		}
	}
	if !settled.NewlySettled || settled.WinnerFaction != combat.FactionDawn || len(settled.Settlements) != 4 {
		t.Fatalf("expected Dawn victory settlement for 4 fighters, got %+v", settled)
	}
	var dawnWonCnt, emberLoseCnt int
	for _, s := range settled.Settlements {
		if s.Faction == combat.FactionDawn && s.Won && s.RewardGold == bf.Mode.WinGold && s.SeasonScoreDelta == bf.Mode.WinSeasonScore && s.GuildHonor == bf.Mode.WinGuildHonor {
			dawnWonCnt++
		}
		if s.Faction == combat.FactionEmber && !s.Won && s.RewardGold == bf.Mode.LoseGold && s.GuildHonor == bf.Mode.LoseGuildHonor {
			emberLoseCnt++
		}
	}
	if dawnWonCnt != 2 || emberLoseCnt != 2 {
		t.Fatalf("unexpected settlement distribution: dawnWon=%d emberLose=%d entries=%+v", dawnWonCnt, emberLoseCnt, settled.Settlements)
	}
	// 结算后再次加入必须被拒绝
	if _, err := bf.JoinFighter(9999, combat.FactionDawn, "", 2000, 200, 50, cur.Add(time.Second)); !errors.Is(err, errcode.ErrBattlefieldAlreadyFinished) {
		t.Fatalf("expected ErrBattlefieldAlreadyFinished after settlement, got %v", err)
	}
}

// TestM04Battlefield100PlayerMassBattleSyncScopeAndAura 百人团战（50v50）压测与 P5 优化收益验证：
// 1. 满编 100 名参战者（50 Dawn vs 50 Ember，第 101 人报满）；
// 2. 20 支 5 人小队同时激活小队守护光环，验证小队 O(N) 直连短路（0 空间扫描开销）；
// 3. 在 50 名聚集敌方中释放 AOE 技能，验证 AOE 默认 10 人上限严格生效；
// 4. 全场 100 人同时挂载 SelfOnly / TargetAndParty / AOIAll 三级 Buff，验证 SyncScope 裁剪率 >= 50%。
func TestM04Battlefield100PlayerMassBattleSyncScopeAndAura(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 12, 30, 0, 0, time.UTC)
	bf, err := NewBattlefieldState("gw_100p_stress", BattleModeFactionSiege, t0)
	if err != nil {
		t.Fatal(err)
	}

	// 注册小队守护光环（FilterParty -> 走 O(N) 小队直连短路，子 Buff 使用 SyncScopeTargetAndParty）
	const testPartyAuraID uint32 = 90001
	bf.Engine.RegisterEffect(combat.EffectDef{
		EffectID:     "eff_bf_party_guard_child",
		DurationType: combat.DurationInfinite,
		AttrModifiers: []combat.AttrModifierDef{
			{Attr: combat.AttrDamageReduceBps, Op: combat.AttrOpDamageReduceMax, Value: 1500},
		},
		SyncScope: combat.SyncScopeTargetAndParty,
	})
	bf.Engine.RegisterAura(combat.AuraDef{
		AuraID:         testPartyAuraID,
		RadiusCm:       1500,
		ScanInterval:   250 * time.Millisecond,
		LingerDuration: 500 * time.Millisecond,
		IncludeSelf:    true,
		Filter:         combat.TargetFilter{Relation: combat.FilterParty},
		ChildEffectID:  "eff_bf_party_guard_child",
	})

	// 1. 填充 50 Dawn + 50 Ember = 100 人，并校验第 101 人被拒
	for i := uint64(0); i < 50; i++ {
		if _, err := bf.JoinFighter(10000+i, combat.FactionDawn, "g_dawn", 3000, 220, 80, t0); err != nil {
			t.Fatalf("join dawn %d failed: %v", i, err)
		}
		if _, err := bf.JoinFighter(20000+i, combat.FactionEmber, "g_ember", 3000, 220, 80, t0); err != nil {
			t.Fatalf("join ember %d failed: %v", i, err)
		}
	}
	if _, err := bf.JoinFighter(30001, combat.FactionDawn, "", 3000, 220, 80, t0); !errors.Is(err, errcode.ErrBattlefieldFull) {
		t.Fatalf("expected ErrBattlefieldFull on 101st player, got %v", err)
	}
	if bf.MemberCount() != 100 {
		t.Fatalf("expected 100 fighters, got %d", bf.MemberCount())
	}

	// 2. 全员集结中路隘口混战区，为 20 名小队长开启小队光环，并为全员挂载 SelfOnly + AOIAll 效果
	for i := uint64(0); i < 50; i++ {
		dawnID := 10000 + i
		emberID := 20000 + i
		bf.SetFighterPos(dawnID, world.Point{X: -120 - int32(i%5)*20, Y: int32(i/5-5) * 30}, t0)
		bf.SetFighterPos(emberID, world.Point{X: 120 + int32(i%5)*20, Y: int32(i/5-5) * 30}, t0)

		for _, cid := range []uint64{dawnID, emberID} {
			uid := world.ID{Number: cid}
			_, _ = bf.Engine.ApplyEffectDef(uid, uid, combat.EffectDef{
				EffectID:     "eff_bf_self_focus",
				DurationType: combat.DurationTimed,
				Duration:     30 * time.Second,
				SyncScope:    combat.SyncScopeSelfOnly,
			}, t0)
			_, _ = bf.Engine.ApplyEffectDef(uid, uid, combat.EffectDef{
				EffectID:     "eff_bf_banner_visible",
				DurationType: combat.DurationTimed,
				Duration:     30 * time.Second,
				SyncScope:    combat.SyncScopeAOIAll,
			}, t0)
		}
		// 每支 5 人小队第 1 人开启小队光环
		if i%uint64(bfPartySize) == 0 {
			bf.Engine.SpawnAura(world.ID{Number: dawnID}, testPartyAuraID, 0, nil, t0)
			bf.Engine.SpawnAura(world.ID{Number: emberID}, testPartyAuraID, 0, nil, t0)
		}
	}

	// 3. 推进 20 帧（1 秒 20Hz 百人团战），验证小队光环 O(N) 直连短路 + 无竞态
	cur := t0
	for tick := 1; tick <= 20; tick++ {
		cur = t0.Add(time.Duration(tick) * 50 * time.Millisecond)
		_ = bf.Tick(cur)
	}

	// 4. 在 50 名密集敌军中央释放大范围 CircleAOE（未显式设 MaxTargets -> 启用 DefaultAOEMaxTargets=10）
	aoeOut, err := bf.Engine.ExecuteDelivery(world.ID{Number: 10000}, world.Point{X: 150, Y: 0}, 0, combat.DeliveryDef{
		Type:     combat.DeliveryCircleAOE,
		RadiusCm: 800,
		Filter:   combat.TargetFilter{Relation: combat.FilterEnemy},
	}, []combat.EffectDef{{
		EffectID:     "eff_bf_aoe_test",
		DurationType: combat.DurationInstant,
		InstantOp: &combat.InstantOpDef{
			Kind:      combat.InstantOpDamage,
			BaseValue: 180,
			School:    combat.SchoolFire,
		},
	}}, cur)
	if err != nil {
		t.Fatalf("100-player AOE ExecuteDelivery failed: %v", err)
	}
	if len(aoeOut.HitTargets) != combat.DefaultAOEMaxTargets {
		t.Fatalf("expected AOE in 50-enemy clump capped at DefaultAOEMaxTargets(%d), got %d hits", combat.DefaultAOEMaxTargets, len(aoeOut.HitTargets))
	}

	// 5. 测量百人团战 SyncScope 三级 Buff 裁剪收益与小队光环直连次数
	rep := bf.MeasureSyncScopePruning(10000)
	if rep.TotalUnits != 100 {
		t.Fatalf("expected 100 units in report, got %+v", rep)
	}
	if rep.PartyAuraShortCircuit == 0 || rep.SpatialAuraScans != 0 {
		t.Fatalf("expected party auras to use O(N) short-circuit exclusively, got %+v", rep)
	}
	// 全场 100 人每人 3 个效果 (SelfOnly + TargetAndParty + AOIAll = 300 实例)：
	// 观察者 10000 仅需看到自己 3 个 + 4 名队友各 2 个 + 95 名路人各 1 个 = 106 个，裁剪率高达 64.7%！
	if rep.PrunedRatio < 0.50 {
		t.Fatalf("expected SyncScope pruning ratio >= 50%% in 100-player battle, got %.2f%% (%+v)", rep.PrunedRatio*100, rep)
	}
	t.Logf("100-player mass battle stats: rawEffects=%d visibleToObserver=%d pruned=%.1f%% partyAuraShortCircuit=%d spatialScans=%d aoeHits=%d",
		rep.RawEffectInstances, rep.VisibleToObserver, rep.PrunedRatio*100, rep.PartyAuraShortCircuit, rep.SpatialAuraScans, len(aoeOut.HitTargets))
}
