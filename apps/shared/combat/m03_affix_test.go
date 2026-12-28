package combat

import (
	"testing"
	"time"

	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
)

// TestM03EquipmentAffixSkillModifierSwitchAndSnapshot 验证 P6 M03 装备词条实时同步至 CombatActor：
// 1. 穿戴带 eff_affix_slash_haste / eff_affix_keen_edge 的装备后，通过 SyncUnitLoadout 立即改写技能 1 冷却与伤害并提升攻击力；
// 2. 战中 SwitchWeapon 切换主/副心法期间，装备词条效果全程保留且不误伤；
// 3. 卸下装备（清空 AffixEffectIDs）后，SkillModifier 与 AttrModifiers 立即原子卸载恢复基础值；
// 4. E02 ExportSnapshot / ImportSnapshot 无损保留 AffixEffectIDs 与已挂载词条效果。
func TestM03EquipmentAffixSkillModifierSwitchAndSnapshot(t *testing.T) {
	t.Cleanup(func() {
		table.ResetForTest()
		ResetCatalogForTest()
	})
	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("table.Reload failed: %v", err)
	}

	eng := NewDefaultEngine()
	eng.SetSafeZoneChecker(func(world.Point) bool { return false })
	t0 := time.Date(2026, 12, 28, 11, 10, 0, 0, time.UTC)

	hero := world.ID{Number: 93001}
	dummy := world.ID{Number: 93002, NPC: true}
	eng.UpsertUnit(hero, world.Point{X: 0, Y: 0}, 2000, 150, 50)
	eng.SetUnitFaction(hero, FactionDawn)
	eng.UpsertUnit(dummy, world.Point{X: 150, Y: 0}, 50000, 10, 0)
	eng.SetUnitFaction(dummy, FactionHostile)
	_ = eng.SelectTarget(hero, dummy)

	baseLoadout := WeaponLoadout{
		ActiveSlot: WeaponSlotPrimary,
		Primary: LoadoutSlot{
			MartialID:   "ma_wuming_sword",
			WeaponModel: 2,
			SkillIDs:    []uint32{1, 1010101},
		},
		Secondary: LoadoutSlot{
			MartialID:   "ma_jiujian_sword",
			WeaponModel: 5,
			SkillIDs:    []uint32{1, 1030101},
		},
	}

	// 1. 无词条基线：施放技能 1 记录基础伤害与冷却
	if err := eng.SyncUnitLoadout(hero, baseLoadout, t0); err != nil {
		t.Fatalf("SyncUnitLoadout base failed: %v", err)
	}
	baseCastAt := t0.Add(10 * time.Millisecond)
	baseRes, err := eng.CastSkill(hero, 1, "base-slash", baseCastAt)
	if err != nil {
		t.Fatalf("base CastSkill 1 failed: %v", err)
	}
	baseCD := eng.units[hero].Cooldowns[1].Sub(baseCastAt)
	baseAtk := eng.units[hero].Attrs.Get(AttrAttack)

	// 2. 挂载装备词条：eff_affix_keen_edge (+25 atk) + eff_affix_slash_haste (skill 1 cd -400ms, dmg +25%)
	affixLoadout := baseLoadout
	affixLoadout.AffixEffectIDs = []string{"eff_affix_keen_edge", "eff_affix_slash_haste"}
	t1 := t0.Add(5 * time.Second)
	if err := eng.SyncUnitLoadout(hero, affixLoadout, t1); err != nil {
		t.Fatalf("SyncUnitLoadout with affixes failed: %v", err)
	}
	boostedAtk := eng.units[hero].Attrs.Get(AttrAttack)
	if boostedAtk != baseAtk+25 {
		t.Fatalf("expected eff_affix_keen_edge +25 attack, base=%d boosted=%d", baseAtk, boostedAtk)
	}
	affixCastAt := t1.Add(10 * time.Millisecond)
	affixRes, err := eng.CastSkill(hero, 1, "affix-slash", affixCastAt)
	if err != nil {
		t.Fatalf("affix CastSkill 1 failed: %v", err)
	}
	affixCD := eng.units[hero].Cooldowns[1].Sub(affixCastAt)
	if affixRes.Damage <= baseRes.Damage {
		t.Fatalf("expected eff_affix_slash_haste + keen_edge to boost skill 1 damage, base=%d affix=%d", baseRes.Damage, affixRes.Damage)
	}
	if affixCD >= baseCD {
		t.Fatalf("expected eff_affix_slash_haste to reduce skill 1 cooldown, base=%v affix=%v", baseCD, affixCD)
	}

	// 3. 战中切换至副心法后，装备词条依然保留生效
	t2 := t1.Add(3 * time.Second)
	if _, err := eng.SwitchWeapon(hero, WeaponSlotSecondary, 0.2, t2); err != nil {
		t.Fatalf("SwitchWeapon failed: %v", err)
	}
	if got := eng.units[hero].Attrs.Get(AttrAttack); got != boostedAtk {
		t.Fatalf("expected affix attack bonus preserved across weapon switch, want=%d got=%d", boostedAtk, got)
	}

	// 4. E02 快照热移交无损保留 AffixEffectIDs 与词条效果
	snap := eng.ExportSnapshot("world-1", 7, nil, nil)
	eng2 := NewDefaultEngine()
	eng2.SetSafeZoneChecker(func(world.Point) bool { return false })
	_ = eng2.ImportSnapshot(snap)
	u2 := eng2.units[hero]
	if u2 == nil || u2.Loadout == nil || len(u2.Loadout.AffixEffectIDs) != 2 {
		t.Fatalf("expected AffixEffectIDs preserved in E02 snapshot, got unit=%+v", u2)
	}
	if got := u2.Attrs.Get(AttrAttack); got != boostedAtk {
		t.Fatalf("expected affix attack preserved after snapshot restore, want=%d got=%d", boostedAtk, got)
	}

	// 5. 卸下装备（AffixEffectIDs 置空）后立即卸载词条并恢复基线攻击与技能冷却
	t3 := t2.Add(5 * time.Second)
	if err := eng2.SyncUnitLoadout(hero, baseLoadout, t3); err != nil {
		t.Fatalf("SyncUnitLoadout clear affixes failed: %v", err)
	}
	if got := eng2.units[hero].Attrs.Get(AttrAttack); got != baseAtk {
		t.Fatalf("expected attack restored to base %d after unequip, got %d", baseAtk, got)
	}
	unequipCastAt := t3.Add(10 * time.Millisecond)
	if _, err := eng2.CastSkill(hero, 1, "after-unequip-slash", unequipCastAt); err != nil {
		t.Fatalf("CastSkill after unequip failed: %v", err)
	}
	unequipCD := eng2.units[hero].Cooldowns[1].Sub(unequipCastAt)
	if unequipCD != baseCD {
		t.Fatalf("expected skill 1 cooldown restored to %v after unequip, got %v", baseCD, unequipCD)
	}
}
