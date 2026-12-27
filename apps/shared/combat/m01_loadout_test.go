package combat

import (
	"testing"
	"time"

	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
)

// TestM01DualWeaponSameWeaponDifferentMartialsAcupointSwapAndSnapshotMigration 验证：
// 1. 同武器不同门派心法（《无名剑法》+《九剑心经》同属 sword）并存双槽；
// 2. 战中实时 SwitchWeapon 原子卸载旧心法奇穴 FromLoadout 效果、挂载新心法奇穴效果、不误伤独立天赋/Buff、切换 3D 武器外观并触发易武技；
// 3. 切武冷却与受控（ActionNoCastActive）强校验；
// 4. E02 ExportSnapshot -> ImportSnapshot 完整保留双武器 Loadout、激活槽位、切武 CD 与 FromLoadout 标记，跨节点迁移后仍可继续无缝切武。
func TestM01DualWeaponSameWeaponDifferentMartialsAcupointSwapAndSnapshotMigration(t *testing.T) {
	t.Cleanup(func() {
		table.ResetForTest()
		ResetCatalogForTest()
	})

	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("table.Reload real table dir failed: %v", err)
	}
	eng := NewDefaultEngine()
	t0 := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)

	hero := world.ID{Number: 9501}
	enemy := world.ID{Number: 9601}
	eng.UpsertUnit(hero, world.Point{X: 0, Y: 0}, 2000, 200, 100)
	eng.SetUnitFaction(hero, FactionDawn)
	eng.UpsertUnit(enemy, world.Point{X: 300, Y: 0}, 6000, 120, 50)
	eng.SetUnitFaction(enemy, FactionEmber)
	if err := eng.SelectTarget(hero, enemy); err != nil {
		t.Fatal(err)
	}

	// 额外挂载一个非 Loadout 的普通战斗 Buff，确保切武绝对不会误卸载它
	if _, err := eng.ApplyEffectByID(hero, hero, EffectIDBattleCry, t0); err != nil {
		t.Fatalf("apply non-loadout battlecry failed: %v", err)
	}

	loadout := WeaponLoadout{
		ActiveSlot: WeaponSlotPrimary,
		Primary: LoadoutSlot{
			MartialID:      "ma_wuming_sword",
			WeaponModel:    2,
			SkillIDs:       []uint32{1, 2, 1010002, 1030101},
			EffectIDs:      []string{"eff_acupoint_wm_t1_a", "eff_acupoint_wm_t2_a"},
			SwitchSkillID:  1,
			SwitchCooldown: DefaultWeaponSwitchCooldown,
		},
		Secondary: LoadoutSlot{
			MartialID:      "ma_jiujian_sword",
			WeaponModel:    5,
			SkillIDs:       []uint32{1, 4, 1010101, 2010001}, // 包含被动技能 2010001 以验证被动 SelfEffectIDs 的 FromLoadout 精确跨快照保真
			EffectIDs:      []string{"eff_acupoint_jj_t1_a"},
			SwitchSkillID:  1010101,
			SwitchCooldown: DefaultWeaponSwitchCooldown,
		},
	}
	if err := eng.SyncUnitLoadout(hero, loadout, t0); err != nil {
		t.Fatalf("SyncUnitLoadout failed: %v", err)
	}

	u := eng.units[hero]
	if !hasActiveEffect(u, "eff_acupoint_wm_t1_a", true) || !hasActiveEffect(u, "eff_acupoint_wm_t2_a", true) {
		t.Fatalf("expected primary acupoint effects mounted with FromLoadout=true, got %+v", effectIDs(u))
	}
	if !hasActiveEffect(u, EffectIDBattleCry, false) {
		t.Fatalf("expected non-loadout battlecry preserved, got %+v", effectIDs(u))
	}
	if hasActiveEffect(u, "eff_acupoint_jj_t1_a", true) {
		t.Fatal("secondary acupoint effect must NOT be active while primary slot is active")
	}

	// 1. 战中切武（主 -> 副）：验证原子热换奇穴效果、武器模型 2->5、触发副心法易武技 1010101
	out1, err := eng.SwitchWeapon(hero, WeaponSlotToggle, 0.25, t0.Add(100*time.Millisecond))
	if err != nil {
		t.Fatalf("SwitchWeapon primary->secondary failed: %v", err)
	}
	if out1.ActiveSlot != WeaponSlotSecondary || out1.ActiveMartialID != "ma_jiujian_sword" || out1.WeaponModel != 5 {
		t.Fatalf("unexpected SwitchWeapon outcome: %+v", out1)
	}
	if out1.SwitchSkillID != 1010101 || !out1.SwitchSkillTriggered {
		t.Fatalf("expected secondary switch skill 1010101 triggered, got %+v", out1)
	}
	if hasActiveEffect(u, "eff_acupoint_wm_t1_a", true) || hasActiveEffect(u, "eff_acupoint_wm_t2_a", true) {
		t.Fatalf("primary acupoints must be unmounted on weapon switch, got %+v", effectIDs(u))
	}
	if !hasActiveEffect(u, "eff_acupoint_jj_t1_a", true) {
		t.Fatalf("secondary acupoint eff_acupoint_jj_t1_a must be mounted, got %+v", effectIDs(u))
	}
	if !hasActiveEffect(u, EffectIDBattleCry, false) {
		t.Fatalf("non-loadout battlecry must survive weapon switch, got %+v", effectIDs(u))
	}

	// 2. 切武冷却内禁止连续切武
	if _, err := eng.SwitchWeapon(hero, WeaponSlotToggle, 0, t0.Add(500*time.Millisecond)); err != ErrWeaponSwitchCooldown {
		t.Fatalf("expected ErrWeaponSwitchCooldown during switch CD, got %v", err)
	}

	// 3. 同步独立 SkillProfile 不能把 FromLoadout 的奇穴效果清掉
	if err := eng.SyncUnitSkillProfile(hero, []uint32{1, 2, 3}, nil, nil, t0.Add(600*time.Millisecond)); err != nil {
		t.Fatalf("SyncUnitSkillProfile failed: %v", err)
	}
	if !hasActiveEffect(u, "eff_acupoint_jj_t1_a", true) {
		t.Fatalf("SyncUnitSkillProfile must preserve FromLoadout acupoint effect, got %+v", effectIDs(u))
	}

	// 4. 受控（眩晕 ActionNoCastActive）期间严格阻断切武
	tAfterCD := t0.Add(2 * time.Second)
	if _, err := eng.ApplyEffectByID(enemy, hero, "eff_flame_wall_stun", tAfterCD); err != nil {
		t.Fatalf("apply eff_flame_wall_stun failed: %v", err)
	}
	if _, err := eng.SwitchWeapon(hero, WeaponSlotToggle, 0, tAfterCD.Add(100*time.Millisecond)); err != ErrBlockedByState {
		t.Fatalf("expected ErrBlockedByState while stunned, got %v", err)
	}

	// 5. E02 CombatSnapshot 跨节点迁移保真验证：Loadout、ActiveSlot、FromLoadout 全部无损恢复
	snap := eng.ExportSnapshot("w1", 1, nil, nil)
	eng2 := NewDefaultEngine()
	eng2.ImportSnapshot(snap)
	u2 := eng2.units[hero]
	if u2 == nil || u2.Loadout == nil || u2.Loadout.ActiveSlot != WeaponSlotSecondary {
		t.Fatalf("expected restored unit with secondary slot active, got %+v", u2)
	}
	if !hasActiveEffect(u2, "eff_acupoint_jj_t1_a", true) || !hasActiveEffect(u2, "eff_holy_aura_host", true) {
		t.Fatalf("expected FromLoadout=true preserved across CombatSnapshot migration (including passive skill effect), got %+v", effectIDs(u2))
	}

	// 等眩晕过期后，在迁移后的新引擎上切回主武器《无名剑法》
	tClean := tAfterCD.Add(5 * time.Second)
	out2, err := eng2.SwitchWeapon(hero, WeaponSlotPrimary, 0, tClean)
	if err != nil {
		t.Fatalf("SwitchWeapon back to primary after snapshot migration failed: %v", err)
	}
	if out2.ActiveSlot != WeaponSlotPrimary || out2.ActiveMartialID != "ma_wuming_sword" || out2.WeaponModel != 2 {
		t.Fatalf("unexpected SwitchWeapon back outcome: %+v", out2)
	}
	if !hasActiveEffect(u2, "eff_acupoint_wm_t1_a", true) || hasActiveEffect(u2, "eff_acupoint_jj_t1_a", true) || hasActiveEffect(u2, "eff_holy_aura_host", true) {
		t.Fatalf("expected primary acupoint restored and secondary effects (incl. passive) cleanly unmounted after migration, got %+v", effectIDs(u2))
	}
}

func hasActiveEffect(u *Unit, effectID string, wantFromLoadout bool) bool {
	for i := range u.Effects {
		if u.Effects[i].Def.EffectID == effectID && u.Effects[i].FromLoadout == wantFromLoadout {
			return true
		}
	}
	return false
}

func effectIDs(u *Unit) []string {
	out := make([]string, 0, len(u.Effects))
	for i := range u.Effects {
		out = append(out, u.Effects[i].Def.EffectID)
	}
	return out
}
