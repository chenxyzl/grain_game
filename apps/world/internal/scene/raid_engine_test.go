package scene

import (
	"errors"
	"math"
	"testing"
	"time"

	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
)

func reloadM02TablesForSceneTest(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		table.ResetForTest()
		combat.ResetCatalogForTest()
	})
	if err := table.Reload("../../../../table"); err != nil {
		t.Fatalf("table.Reload failed: %v", err)
	}
}

func TestM02RaidCatalogAndScaling5_10_20(t *testing.T) {
	reloadM02TablesForSceneTest(t)

	catalog := LoadRaidCatalog()
	if len(catalog) != 6 {
		t.Fatalf("expected 6 raids (5/10/20 x normal/heroic), got %d", len(catalog))
	}

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	r5n, err := NewRaidInstanceState("inst_5n", "raid_crypt_5n", now)
	if err != nil {
		t.Fatalf("NewRaidInstanceState 5n failed: %v", err)
	}
	r10n, err := NewRaidInstanceState("inst_10n", "raid_bastion_10n", now)
	if err != nil {
		t.Fatalf("NewRaidInstanceState 10n failed: %v", err)
	}
	r20h, err := NewRaidInstanceState("inst_20h", "raid_throne_20h", now)
	if err != nil {
		t.Fatalf("NewRaidInstanceState 20h failed: %v", err)
	}

	s5 := r5n.SnapshotProto(now)
	s10 := r10n.SnapshotProto(now)
	s20 := r20h.SnapshotProto(now)
	if !(s5.BossMaxHp < s10.BossMaxHp && s10.BossMaxHp < s20.BossMaxHp) {
		t.Fatalf("expected BossMaxHp monotonic scaling 5n < 10n < 20h, got %d, %d, %d", s5.BossMaxHp, s10.BossMaxHp, s20.BossMaxHp)
	}
	if !(s5.BossMaxPoise < s10.BossMaxPoise && s10.BossMaxPoise < s20.BossMaxPoise) {
		t.Fatalf("expected BossMaxPoise monotonic scaling 5n < 10n < 20h, got %d, %d, %d", s5.BossMaxPoise, s10.BossMaxPoise, s20.BossMaxPoise)
	}

	// 校验 5 人本成员上限，第 6 人必须返回 ErrRaidFull
	for i := uint64(1); i <= 5; i++ {
		if err := r5n.JoinMember(1000+i, 2000, 200, 60, now); err != nil {
			t.Fatalf("JoinMember %d failed: %v", i, err)
		}
	}
	if err := r5n.JoinMember(1006, 2000, 200, 60, now); !errors.Is(err, errcode.ErrRaidFull) {
		t.Fatalf("expected ErrRaidFull on 6th member, got %v", err)
	}
	if r5n.MemberCount() != 5 {
		t.Fatalf("expected 5 members, got %d", r5n.MemberCount())
	}
}

func TestM02RaidBossPhasesBurstParryShieldPillarAndHealSpring(t *testing.T) {
	reloadM02TablesForSceneTest(t)

	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	r, err := NewRaidInstanceState("inst_5n_mech", "raid_crypt_5n", t0)
	if err != nil {
		t.Fatalf("NewRaidInstanceState failed: %v", err)
	}
	const tankID uint64 = 2001
	const dpsID uint64 = 2002
	if err := r.JoinMember(tankID, 2000, 250, 80, t0); err != nil {
		t.Fatal(err)
	}
	if err := r.JoinMember(dpsID, 1800, 300, 60, t0); err != nil {
		t.Fatal(err)
	}

	// 1. P1 burst 红光连打：主 T 开启卸势弹反（ActionInputParry），免伤并反削 Boss 180 定力
	_, _, _, _, poiseBefore, _, _ := r.Engine.UnitCombatState(r.BossID)
	tBurst := t0.Add(12 * time.Second)
	if _, err := r.PerformMemberAction(tankID, combat.ActionInput{Type: combat.ActionInputParry}, tBurst.Add(-50*time.Millisecond)); err != nil {
		t.Fatalf("tank parry action failed: %v", err)
	}
	tankHPBefore, _, _, _ := r.Engine.UnitStatus(world.ID{Number: tankID})
	out := r.Tick(tBurst)
	if out.MechanicFired != table.BossMechBurst || out.ParriedCount != 1 {
		t.Fatalf("expected burst parried=1, got %+v", out)
	}
	tankHPAfter, _, _, _ := r.Engine.UnitStatus(world.ID{Number: tankID})
	_, _, _, _, poiseAfter, _, _ := r.Engine.UnitCombatState(r.BossID)
	if tankHPAfter != tankHPBefore {
		t.Fatalf("expected parrying tank to take 0 burst damage, before=%d after=%d", tankHPBefore, tankHPAfter)
	}
	if poiseAfter >= poiseBefore {
		t.Fatalf("expected Boss poise reduced by parry, before=%d after=%d", poiseBefore, poiseAfter)
	}

	// 2. 下一次未弹反的 burst 命中主 T 扣血，然后使用显式场景机关 heal_spring 有限回血，并验证冷却拒绝连点
	tBurst2 := tBurst.Add(12 * time.Second)
	out2 := r.Tick(tBurst2)
	if out2.MechanicFired != table.BossMechBurst || out2.ParriedCount != 0 {
		t.Fatalf("expected unparried burst, got %+v", out2)
	}
	tankHPDamaged, _, _, _ := r.Engine.UnitStatus(world.ID{Number: tankID})
	if tankHPDamaged >= tankHPBefore {
		t.Fatalf("expected unparried burst to damage tank, before=%d after=%d", tankHPBefore, tankHPDamaged)
	}
	springOut, err := r.InteractMechanism(tankID, table.RaidMechHealSpring, tBurst2.Add(100*time.Millisecond))
	if err != nil {
		t.Fatalf("InteractMechanism heal_spring failed: %v", err)
	}
	if springOut.Healed <= 0 {
		t.Fatalf("expected heal_spring to heal tank, got %+v", springOut)
	}
	if _, err := r.InteractMechanism(tankID, table.RaidMechHealSpring, tBurst2.Add(200*time.Millisecond)); !errors.Is(err, errcode.ErrRaidMechanismOnCooldown) {
		t.Fatalf("expected ErrRaidMechanismOnCooldown on repeated heal_spring, got %v", err)
	}

	// 3. 压低 Boss 血量至 <=50%，触发 P2 shield_wall 获得护盾，再用破盾符柱 break_pillar 破盾削韧
	_, bossMaxHP, _, _ := r.Engine.UnitStatus(r.BossID)
	r.DamageBoss(dpsID, bossMaxHP*55/100, tBurst2.Add(500*time.Millisecond))
	tPhase2 := tBurst2.Add(600 * time.Millisecond)
	p2Out := r.Tick(tPhase2)
	if !p2Out.PhaseChanged || p2Out.NewPhase != 2 {
		t.Fatalf("expected transition to P2, got %+v", p2Out)
	}
	snapP2 := r.SnapshotProto(tPhase2)
	if snapP2.BossShield <= 0 {
		t.Fatalf("expected P2 shield_wall to grant BossShield > 0, got %+v", snapP2)
	}
	// 先打一小下，确认护盾优先吸收伤害
	_, absorbed, _ := r.DamageBoss(dpsID, 200, tPhase2.Add(100*time.Millisecond))
	if absorbed != 200 {
		t.Fatalf("expected boss shield to absorb 200 damage, got %d", absorbed)
	}
	// 激活破盾符柱：直接击碎剩余护盾并削减 Boss 定力
	pillarOut, err := r.InteractMechanism(dpsID, table.RaidMechBreakPillar, tPhase2.Add(200*time.Millisecond))
	if err != nil {
		t.Fatalf("InteractMechanism break_pillar failed: %v", err)
	}
	if pillarOut.BossShieldBroken <= 0 || pillarOut.BossPoiseDamaged <= 0 {
		t.Fatalf("expected break_pillar to break shield & damage poise, got %+v", pillarOut)
	}
	if snapAfterPillar := r.SnapshotProto(tPhase2.Add(250 * time.Millisecond)); snapAfterPillar.BossShield != 0 {
		t.Fatalf("expected BossShield == 0 after break_pillar, got %d", snapAfterPillar.BossShield)
	}
	if _, err := r.InteractMechanism(dpsID, table.RaidMechBreakPillar, tPhase2.Add(300*time.Millisecond)); !errors.Is(err, errcode.ErrRaidMechanismOnCooldown) {
		t.Fatalf("expected ErrRaidMechanismOnCooldown on repeated break_pillar, got %v", err)
	}
}

func TestM02RaidGazeSplitTetherCorruptZoneKiPulseWipeAndKill(t *testing.T) {
	reloadM02TablesForSceneTest(t)

	t0 := time.Date(2026, 12, 28, 13, 0, 0, 0, time.UTC)

	// A. 验证 20 人英雄 P1 看眼(gaze)：正对吃伤害+石化，背对完美躲避；P2 分摊(split)；P3 常世(corrupt_zone)+残心净化
	r20, err := NewRaidInstanceState("inst_20h_mech", "raid_throne_20h", t0)
	if err != nil {
		t.Fatal(err)
	}
	const facingChar uint64 = 3001
	const awayChar uint64 = 3002
	const stackChar uint64 = 3003
	for _, cid := range []uint64{facingChar, awayChar, stackChar} {
		if err := r20.JoinMember(cid, 3000, 300, 60, t0); err != nil {
			t.Fatal(err)
		}
	}
	// Boss 在 (0,0)：facingChar 在 (500,0) 朝向 π (面向 Boss)；awayChar 在 (500,0) 朝向 0 (背对 Boss)
	r20.SetMemberPosYaw(facingChar, world.Point{X: 500, Y: 0}, math.Pi, t0)
	r20.SetMemberPosYaw(awayChar, world.Point{X: 500, Y: 0}, 0, t0)
	r20.SetMemberPosYaw(stackChar, world.Point{X: 500, Y: 0}, 0, t0)

	tGaze := t0.Add(10 * time.Second)
	gazeOut := r20.Tick(tGaze)
	if gazeOut.MechanicFired != table.BossMechGaze {
		t.Fatalf("expected gaze mechanic, got %+v", gazeOut)
	}
	faceHP, _, _, _ := r20.Engine.UnitStatus(world.ID{Number: facingChar})
	awayHP, _, _, _ := r20.Engine.UnitStatus(world.ID{Number: awayChar})
	if faceHP >= 3000 {
		t.Fatalf("expected facing member to take gaze damage, hp=%d", faceHP)
	}
	if awayHP != 3000 {
		t.Fatalf("expected facing-away member to dodge gaze completely, hp=%d", awayHP)
	}
	actMask, _, _, _, _, _, _ := r20.Engine.UnitCombatState(world.ID{Number: facingChar})
	if actMask&combat.ActionNoMove == 0 {
		t.Fatalf("expected facing member stunned (ActionNoMove) by gaze, mask=%d", actMask)
	}

	// B. 验证 P2 集合分摊(split)：3人站在一起分摊总伤，单人承伤应显著低于总伤且均分
	_, bossMaxHP20, _, _ := r20.Engine.UnitStatus(r20.BossID)
	r20.DamageBoss(awayChar, bossMaxHP20*30/100, tGaze.Add(100*time.Millisecond))
	tP2 := tGaze.Add(200 * time.Millisecond)
	if out := r20.Tick(tP2); !out.PhaseChanged || out.NewPhase != 2 {
		t.Fatalf("expected P2 transition, got %+v", out)
	}
	// 确认三人都集合在 (500, 0)
	awayBeforeSplit, _, _, _ := r20.Engine.UnitStatus(world.ID{Number: awayChar})
	stackBeforeSplit, _, _, _ := r20.Engine.UnitStatus(world.ID{Number: stackChar})
	tSplit := tP2.Add(12 * time.Second)
	if out := r20.Tick(tSplit); out.MechanicFired != table.BossMechSplit {
		t.Fatalf("expected split mechanic, got %+v", out)
	}
	awayAfterSplit, _, _, _ := r20.Engine.UnitStatus(world.ID{Number: awayChar})
	stackAfterSplit, _, _, _ := r20.Engine.UnitStatus(world.ID{Number: stackChar})
	awayDmg := awayBeforeSplit - awayAfterSplit
	stackDmg := stackBeforeSplit - stackAfterSplit
	if awayDmg <= 0 || stackDmg <= 0 {
		t.Fatalf("expected split damage shared across grouped teammates, awayDmg=%d stackDmg=%d", awayDmg, stackDmg)
	}
	if awayDmg != stackDmg {
		t.Fatalf("expected equal split damage between grouped teammates, awayDmg=%d stackDmg=%d", awayDmg, stackDmg)
	}

	// C. 验证 P3 常世领域(corrupt_zone) + 玩家残心(ActionInputKiPulse)净化常世
	r20.DamageBoss(awayChar, bossMaxHP20*25/100, tSplit.Add(100*time.Millisecond))
	tP3 := tSplit.Add(200 * time.Millisecond)
	p3Out := r20.Tick(tP3)
	if !p3Out.PhaseChanged || p3Out.NewPhase != 3 || p3Out.MechanicFired != table.BossMechCorruptZone {
		t.Fatalf("expected P3 corrupt_zone immediately on phase entry, got %+v", p3Out)
	}
	if got := r20.Engine.ActiveCorruptZoneCount(); got < 1 {
		t.Fatalf("expected >=1 active corrupt zone, got %d", got)
	}
	// 玩家在常世点位施放带 OpenKiPulse=true 的技能（1030101 惊鸿击落）耗精力打开 800ms 残心窗口，随后立即残心净化常世阵
	r20.SetMemberPosYaw(awayChar, world.Point{X: 500, Y: 0}, math.Pi, tP3.Add(50*time.Millisecond))
	if _, err := r20.Engine.CastSkill(world.ID{Number: awayChar}, 1030101, "raid-open-ki", tP3.Add(100*time.Millisecond)); err != nil {
		t.Fatalf("cast skill 1030101 to open KiPulse window failed: %v", err)
	}
	kpOut, err := r20.PerformMemberAction(awayChar, combat.ActionInput{Type: combat.ActionInputKiPulse}, tP3.Add(250*time.Millisecond))
	if err != nil {
		t.Fatalf("KiPulse purge corrupt zone failed: %v", err)
	}
	if !kpOut.ZonePurged || r20.Engine.ActiveCorruptZoneCount() != 0 {
		t.Fatalf("expected KiPulse to purge corrupt zone to 0, out=%+v remain=%d", kpOut, r20.Engine.ActiveCorruptZoneCount())
	}

	// D. 验证 10 人本双端连线(tether) + 团灭自动重置 + 击杀 Boss 产出 NewlyCleared
	r10, err := NewRaidInstanceState("inst_10n_tether", "raid_bastion_10n", t0)
	if err != nil {
		t.Fatal(err)
	}
	const m1 uint64 = 4001
	const m2 uint64 = 4002
	_ = r10.JoinMember(m1, 2000, 200, 50, t0)
	_ = r10.JoinMember(m2, 2000, 200, 50, t0)
	_, bossMaxHP10, _, _ := r10.Engine.UnitStatus(r10.BossID)
	// 打进 P3 (<=35%) 触发 tether
	r10.DamageBoss(m1, bossMaxHP10*70/100, t0.Add(100*time.Millisecond))
	t10P3 := t0.Add(200 * time.Millisecond)
	_ = r10.Tick(t10P3) // enters P2 (<=70%)
	_ = r10.Tick(t10P3.Add(50 * time.Millisecond)) // enters P3 (<=35%)
	tTether := t10P3.Add(15 * time.Second)
	tOut := r10.Tick(tTether)
	if tOut.MechanicFired != table.BossMechTether || r10.Engine.ActiveTetherCount() < 1 {
		t.Fatalf("expected P3 tether created, out=%+v activeTethers=%d", tOut, r10.Engine.ActiveTetherCount())
	}

	// E. 模拟全团灭：击杀所有成员 -> Tick 触发自动重置（Boss 满血、阶段回 P1、连线清除、成员复活、WipeCount=1）
	tWipe := tTether.Add(100 * time.Millisecond)
	r10.Engine.ForceDamageUnitDirect(r10.BossID, world.ID{Number: m1}, 99999, tWipe)
	r10.Engine.ForceDamageUnitDirect(r10.BossID, world.ID{Number: m2}, 99999, tWipe)
	wipeOut := r10.Tick(tWipe.Add(50 * time.Millisecond))
	if !wipeOut.Wiped {
		t.Fatalf("expected Wiped=true on full party wipe, got %+v", wipeOut)
	}
	snapReset := r10.SnapshotProto(tWipe.Add(100 * time.Millisecond))
	if snapReset.WipeCount != 1 || snapReset.CurrentPhase != 1 || snapReset.BossHp != snapReset.BossMaxHp || snapReset.AliveCount != 2 {
		t.Fatalf("unexpected post-wipe reset snapshot: %+v", snapReset)
	}
	if r10.Engine.ActiveTetherCount() != 0 {
		t.Fatalf("expected hazards cleared after wipe, activeTethers=%d", r10.Engine.ActiveTetherCount())
	}

	// F. 击杀 Boss -> Tick 返回 NewlyCleared=true 且携带全部在场成员 ID
	tKill := tWipe.Add(200 * time.Millisecond)
	_, _, dead := r10.DamageBoss(m1, bossMaxHP10*2, tKill)
	if !dead {
		t.Fatal("expected Boss dead after lethal damage")
	}
	killOut := r10.Tick(tKill.Add(50 * time.Millisecond))
	if !killOut.NewlyCleared || len(killOut.ClearedMembers) != 2 {
		t.Fatalf("expected NewlyCleared=true with 2 members, got %+v", killOut)
	}
	// 再次 Tick 不重复触发 NewlyCleared
	if again := r10.Tick(tKill.Add(100 * time.Millisecond)); again.NewlyCleared {
		t.Fatal("expected NewlyCleared emitted only once")
	}
}
