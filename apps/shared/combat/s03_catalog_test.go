package combat

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
)

func TestS03ZeroCodeExcelCatalogAllSixDemoSkillsReactionsTalentsAndHotReload(t *testing.T) {
	t.Cleanup(func() {
		table.ResetForTest()
		ResetCatalogForTest()
	})

	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("table.Reload real table dir failed: %v", err)
	}
	eng := NewDefaultEngine()
	t0 := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	hero := world.ID{Number: 9001}
	ally := world.ID{Number: 9002}
	enemy := world.ID{Number: 9101}
	eng.UpsertUnit(hero, world.Point{X: 0, Y: 0}, 2000, 200, 100)
	eng.SetUnitFaction(hero, FactionDawn)
	eng.SetUnitYaw(hero, 0) // facing +X

	eng.UpsertUnit(ally, world.Point{X: 300, Y: 0}, 2000, 150, 100)
	eng.SetUnitFaction(ally, FactionDawn)
	eng.SetPartyMembers(hero, []world.ID{hero, ally})

	eng.UpsertUnit(enemy, world.Point{X: 500, Y: 0}, 5000, 150, 50)
	eng.SetUnitFaction(enemy, FactionEmber)
	eng.SetUnitKind(enemy, UnitKindBoss)

	// 1. 示范技能 5：圣光守护光环 (2010001 passive) — 经 SyncUnitSkillProfile 自动激活，队友获得 +25% 护甲 & 15% 减伤（去奶妈化）
	allyDefBefore := eng.units[ally].Attrs.Get(AttrDefense)
	if err := eng.SyncUnitSkillProfile(hero, []uint32{1, 2, 3, 4, 1030101, 1010002, 1010101, 1020102, 2010001}, nil, nil, t0); err != nil {
		t.Fatalf("SyncUnitSkillProfile failed: %v", err)
	}
	allyDefAfter := eng.units[ally].Attrs.Get(AttrDefense)
	if allyDefAfter <= allyDefBefore || eng.units[ally].Attrs.Get(AttrDamageReduceBps) != 1500 {
		t.Fatalf("expected passive Holy Guard Aura from Excel to buff ally defense (%d->%d) and dr_max=1500 (got %d)",
			allyDefBefore, allyDefAfter, eng.units[ally].Attrs.Get(AttrDamageReduceBps))
	}

	// 2. 示范技能 1：惊鸿击落 (1030101) — 弹道命中空中骑乘目标 -> 下马 + 击落砸地 -> 落地触发 OnLand -> 倒地 + 封轻功
	eng.units[enemy].Z = 200
	eng.units[enemy].Mounted = true
	eng.units[enemy].ActiveMountID = 1
	if err := eng.SelectTarget(hero, enemy); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CastSkill(hero, 1030101, "s03-air-slam", t0); err != nil {
		t.Fatalf("cast Air Slam failed: %v", err)
	}
	// 推进弹道命中（距离 500cm / 2600cm/s ≈ 192ms）并推进砸地（200cm / 2400cm/s ≈ 83ms）
	now := t0
	for i := 0; i < 12; i++ {
		now = now.Add(50 * time.Millisecond)
		eng.TickGAS(now)
	}
	if eng.units[enemy].Mounted {
		t.Fatal("expected Air Slam Excel effect to dismount target")
	}
	if eng.units[enemy].Z != world.TerrainHeightCm(eng.units[enemy].Pos.X, eng.units[enemy].Pos.Y) {
		t.Fatalf("expected Air Slam to slam enemy to ground, got Z=%d", eng.units[enemy].Z)
	}
	if !eng.units[enemy].Tags.HasTag(TagStateKnockdown) || !eng.units[enemy].State.HasAction(ActionNoJump) {
		t.Fatalf("expected OnLand trigger from Excel to apply KNOCKDOWN and NO_JUMP, tags=%+v actMask=%b",
			eng.units[enemy].Tags, eng.units[enemy].State.ActionMask)
	}

	// 3. 示范技能 2：卸势弹反 (1010002) — 挂入精准弹反窗，敌人挥砍触发 on_parry -> 暴削攻击者 320 定力
	now = now.Add(4 * time.Second)
	eng.TickGAS(now)
	eng.units[enemy].Pos = world.Point{X: 200, Y: 0}
	eng.units[enemy].Resources.Poise = DefaultBossMaxPoise
	eng.units[enemy].Learned[SkillIDSlash] = true
	_ = eng.SelectTarget(enemy, hero)
	poiseBefore := eng.units[enemy].Resources.Poise
	if _, err := eng.CastSkill(hero, 1010002, "s03-parry", now); err != nil {
		t.Fatalf("cast Parry skill failed: %v", err)
	}
	if !eng.units[hero].State.HasDefense(DefensePerfectParry) {
		t.Fatal("expected Excel parry skill to grant DefensePerfectParry")
	}
	if _, err := eng.CastSkill(enemy, SkillIDSlash, "s03-enemy-slash", now.Add(50*time.Millisecond)); err != nil {
		t.Fatalf("enemy slash failed: %v", err)
	}
	if eng.units[enemy].Resources.Poise >= poiseBefore-200 {
		t.Fatalf("expected Excel on_parry trigger to shred enemy poise by 320, before=%d after=%d",
			poiseBefore, eng.units[enemy].Resources.Poise)
	}

	// 4. 示范技能 3 + 6：烈焰冲锋 (1010101) + 天赋炽热突袭 (eff_talent_flame_surge) + 壁咚眩晕 + 灼烧
	// 推进 11s 越过 Boss 10 秒位移类 DR 递减窗口（Step 2 已施加击落+倒地两次位移控制）
	now = now.Add(11 * time.Second)
	eng.TickGAS(now)
	eng.units[enemy].Pos = world.Point{X: 1150, Y: 0} // 超过基础射程 1000cm，但处于天赋 +300cm 后的 1300cm 射程内
	eng.units[enemy].Resources.Poise = DefaultBossMaxPoise
	// 放一面冰墙障碍物在敌人身后 (1300, 0) 验证壁咚眩晕
	_, _ = eng.ExecuteDelivery(hero, world.Point{X: 1300, Y: 0}, 0, DeliveryDef{
		Type: DeliveryObstacle, RadiusCm: 100, Duration: 5 * time.Second, ObstacleMaxHP: 500,
	}, nil, now)

	// 先激活天赋 eff_talent_flame_surge（CD -2500ms、射程 +300cm、伤害 +20%、追加减速 eff_frost_slow）
	if err := eng.SyncUnitSkillProfile(hero, []uint32{1, 2, 3, 4, 1030101, 1010002, 1010101, 1020102, 2010001}, []string{"eff_talent_flame_surge"}, nil, now); err != nil {
		t.Fatalf("SyncUnitSkillProfile with talent failed: %v", err)
	}
	if _, err := eng.CastSkill(hero, 1010101, "s03-flame-charge", now); err != nil {
		t.Fatalf("expected talent +300cm range to allow Flame Charge at 1150cm, got err=%v", err)
	}
	if !eng.units[hero].State.HasDefense(DefenseUnstoppable) {
		t.Fatal("expected Flame Charge to grant UNSTOPPABLE")
	}
	if !eng.units[enemy].Tags.HasTag(TagStateSlowed) {
		t.Fatal("expected talent eff_talent_flame_surge extra_hit to apply eff_frost_slow")
	}
	if !eng.units[enemy].Tags.HasTag(TagDebuffElementFire) {
		t.Fatal("expected Flame Charge to apply burn dot with debuff.element.fire")
	}
	// 验证天赋减 CD：12000 - 2500 = 9500ms
	if cdRemain := eng.units[hero].Cooldowns[1010101].Sub(now); cdRemain != 9500*time.Millisecond {
		t.Fatalf("expected talent-modified Flame Charge cooldown 9.5s, got %v", cdRemain)
	}
	// 推进击退撞墙 -> 触发 on_wall_collide -> eff_flame_wall_stun
	for i := 0; i < 8; i++ {
		now = now.Add(50 * time.Millisecond)
		eng.TickGAS(now)
	}
	if !eng.units[enemy].Tags.HasTag(TagStateStunned) {
		t.Fatalf("expected wall collision to trigger STUN from Excel, enemyPos=%+v tags=%+v", eng.units[enemy].Pos, eng.units[enemy].Tags)
	}

	// 5. 示范技能 4：极寒新星 (1020102) + 仁王混沌 (rx_chaos) + GW2 烟雾领域联携 (rx_smoke_stealth) + 冰冻到期转减速
	eng.units[enemy].Pos = world.Point{X: 300, Y: 0}
	eng.units[hero].Pos = world.Point{X: 0, Y: 0}
	// 先在英雄脚下放置一片烟雾领域（field.smoke），验证 极寒新星(finisher.blast) 触发 rx_smoke_stealth 群体隐身
	_, _ = eng.ExecuteDelivery(hero, world.Point{X: 0, Y: 0}, 0, DeliveryDef{
		Type: DeliveryGroundZone, RadiusCm: 400, Duration: 5 * time.Second, TickPeriod: 500 * time.Millisecond,
		FieldTags: []GameplayTag{TagFieldSmoke},
	}, nil, now)

	if _, err := eng.CastSkill(hero, 1020102, "s03-frost-nova", now); err != nil {
		t.Fatalf("cast Frost Nova failed: %v", err)
	}
	if !eng.units[enemy].Tags.HasTag(TagDebuffConfusion) {
		t.Fatalf("expected fire+frost to trigger Excel rx_chaos (CONFUSION), tags=%+v", eng.units[enemy].Tags)
	}
	if !eng.units[hero].State.HasDefense(DefenseStealth) {
		t.Fatalf("expected Frost Nova (finisher.blast) inside field.smoke to trigger Excel rx_smoke_stealth, defMask=%b", eng.units[hero].State.DefenseMask)
	}
	// 推进 2.1s 等待冰冻到期 -> on_expire 触发 eff_frost_slow
	eng.DispelByTagAt(enemy, TagStateSlowed, now)
	now = now.Add(2100 * time.Millisecond)
	eng.TickGAS(now)
	if !eng.units[enemy].Tags.HasTag(TagStateSlowed) {
		t.Fatalf("expected Frost Freeze on_expire to apply eff_frost_slow, tags=%+v", eng.units[enemy].Tags)
	}

	// 6. 消耗品合流测试：生命药水受禁疗与禁物约束，狂怒药剂走统一 Effect 管线
	eng.units[hero].Stats.CurrentHP = 1000
	if _, err := eng.ApplyConsumableEffectByID(hero, EffectIDFuryElixir, now); err != nil {
		t.Fatalf("ApplyConsumableEffectByID(fury_elixir) failed: %v", err)
	}
	if eng.units[hero].Attrs.Get(AttrAttack) < 235 {
		t.Fatalf("expected Fury Elixir to add +35 attack, got %d", eng.units[hero].Attrs.Get(AttrAttack))
	}
	// 施加禁疗状态后喝药水回复为 0
	_, _ = eng.ApplyEffectDef(enemy, hero, EffectDef{
		EffectID: "test_heal_block", DurationType: DurationTimed, Duration: 3 * time.Second, Preset: PresetHealBlock,
	}, now)
	resBlocked, err := eng.ApplyConsumableEffectByID(hero, EffectIDPotionHeal, now)
	if err != nil || resBlocked.Healed != 0 {
		t.Fatalf("expected DefenseHealBlock to suppress potion heal to 0, res=%+v err=%v", resBlocked, err)
	}

	// 7. 无锁原子目录热更：修改临时表目录中的 Slash 冷却时间 1500 -> 2500ms 并 Reload -> SyncCatalogIfUpdated 零锁生效
	tmp := t.TempDir()
	entries, err := os.ReadDir("../../../table")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".xlsx" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("../../../table", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, e.Name()), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	skPath := filepath.Join(tmp, "技能.xlsx")
	f, err := excelize.OpenFile(skPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("技能", "H7", 2500); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	if err := table.Reload(tmp); err != nil {
		t.Fatalf("hot reload failed: %v", err)
	}
	if !eng.SyncCatalogIfUpdated() {
		t.Fatal("expected SyncCatalogIfUpdated to detect hot-reloaded table")
	}
	if eng.skills[SkillIDSlash].Cooldown != 2500*time.Millisecond {
		t.Fatalf("expected hot-reloaded Slash cooldown 2500ms, got %v", eng.skills[SkillIDSlash].Cooldown)
	}
}
