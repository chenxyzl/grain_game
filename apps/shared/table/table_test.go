package table_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
	"grain_game/apps/shared/table"
)

func TestReloadRealExcelTablesSplitSheetsAliasesIDSegmentsAndCrossChecks(t *testing.T) {
	t.Cleanup(table.ResetForTest)

	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("Reload real table dir failed: %v", err)
	}
	tbl := table.Get()
	if tbl == nil || tbl.ItemTable == nil || tbl.EffectTable == nil || tbl.DropTable == nil ||
		tbl.ConditionTable == nil || tbl.ConstTable == nil || tbl.MailTable == nil ||
		tbl.StatePresetTable == nil || tbl.CombatEffectTable == nil || tbl.AuraTable == nil ||
		tbl.ReactionTable == nil || tbl.SkillTable == nil {
		t.Fatalf("expected all tables loaded, got %+v", tbl)
	}
	if tbl.StatePresetTable.Len() < 8 || tbl.CombatEffectTable.Len() < 15 || tbl.AuraTable.Len() < 1 || tbl.ReactionTable.Len() < 2 || tbl.SkillTable.Len() < 9 {
		t.Fatalf("unexpected combat table counts: presets=%d effects=%d auras=%d reactions=%d skills=%d",
			tbl.StatePresetTable.Len(), tbl.CombatEffectTable.Len(), tbl.AuraTable.Len(), tbl.ReactionTable.Len(), tbl.SkillTable.Len())
	}
	if healEff := tbl.EffectTable.GetById(2); healEff == nil || healEff.GetCombatEffectId() != "eff_potion_heal" {
		t.Fatalf("expected effect 2 linked to eff_potion_heal, got %+v", healEff)
	}
	if furyEff := tbl.EffectTable.GetById(3); furyEff == nil || furyEff.GetCombatEffectId() != "eff_fury_elixir" {
		t.Fatalf("expected effect 3 linked to eff_fury_elixir, got %+v", furyEff)
	}
	if tbl.ConditionTable.Len() < 8 || tbl.ConstTable.GetInt64(table.ConstStarterGold, 0) != 200 || tbl.MailTable.GetById(1) == nil {
		t.Fatalf("unexpected condition/const/mail table contents: cond=%d gold=%d mail1=%+v",
			tbl.ConditionTable.Len(), tbl.ConstTable.GetInt64(table.ConstStarterGold, 0), tbl.MailTable.GetById(1))
	}

	// 1. Split sheet merging across 物品-装备 (5) + 物品-消耗品 (6) + 物品-材料 (1) + 物品-任务 (1) = 13 items!
	if got := tbl.ItemTable.Len(); got != 13 {
		t.Fatalf("expected 13 merged items across split sheets, got %d", got)
	}

	// 2. Category & SubType are derived automatically from CC_SS_NNNN id without Excel columns!
	ring := tbl.ItemTable.GetById(1040001)
	if ring == nil || ring.GetName() != "Guardian Ring" ||
		ring.GetCategory() != table.ItemCatEquipment ||
		ring.GetSubType() != table.ItemSubAccessory ||
		ring.GetRare() != table.ItemRareEpic || ring.GetBagType() != table.ItemBagMain || ring.GetBindType() != table.ItemBindOnEquip || ring.GetSlot() != "accessory" {
		t.Fatalf("unexpected ring loaded from 物品-装备: %+v", ring)
	}
	pelt := tbl.ItemTable.GetById(3010001)
	if pelt == nil || pelt.GetCategory() != table.ItemCatMaterial || pelt.GetSubType() != table.ItemSubCraftMaterial || pelt.GetBagType() != table.ItemBagMaterial || pelt.GetStackNum() != 20 {
		t.Fatalf("unexpected pelt loaded from 物品-材料: %+v", pelt)
	}
	orders := tbl.ItemTable.GetById(4010001)
	if orders == nil || orders.GetCategory() != table.ItemCatQuest || orders.GetSubType() != table.ItemSubQuestToken || orders.GetBagType() != table.ItemBagQuest || orders.GetBindType() != table.ItemBindOnPickup || orders.GetFlags() != 0 {
		t.Fatalf("unexpected quest item loaded from 物品-任务: %+v", orders)
	}

	// 3. EffectTable + DropTable linkage
	chest := tbl.ItemTable.GetById(2040001)
	if chest == nil || chest.GetCategory() != table.ItemCatConsumable || chest.GetSubType() != table.ItemSubLootBox || chest.GetEffectId() != 6 {
		t.Fatalf("unexpected chest: %+v", chest)
	}
	eff := tbl.EffectTable.GetById(6)
	if eff == nil || eff.GetEffectType() != table.EffectTypeLootBox || eff.GetParam1() != 1 {
		t.Fatalf("unexpected loot_box effect: %+v", eff)
	}
	drop := tbl.DropTable.GetById(1)
	if drop == nil || drop.GetGold() != 150 || drop.GetParsedItems() == nil || drop.GetParsedItems().Len() != 1 {
		t.Fatalf("unexpected drop bundle: %+v", drop)
	}
	firstDrop := drop.GetParsedItems().Get(0)
	if firstDrop.GetTemplateId() != 2010001 || firstDrop.GetCount() != 2 || firstDrop.GetBound() {
		t.Fatalf("unexpected drop entry: %+v", firstDrop)
	}

	// 4. Failed Reload must NOT corrupt the currently active atomic snapshot!
	if err := table.Reload(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected error loading missing directory")
	}
	if table.Get() != tbl {
		t.Fatal("failed Reload replaced active Table snapshot")
	}
}

func TestReloadRejectsBrokenForeignKeyAndMalformedTemplateID(t *testing.T) {
	t.Cleanup(table.ResetForTest)

	copyTables := func(t *testing.T) string {
		t.Helper()
		tmp := t.TempDir()
		entries, err := os.ReadDir("../../../table")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".xlsx") {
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
		return tmp
	}

	// 1. Corrupt 物品-消耗品 row 7 effectId (col V) to non-existent 999 -> check() MUST reject!
	tmpFK := copyTables(t)
	itemPath := filepath.Join(tmpFK, "物品.xlsx")
	f, err := excelize.OpenFile(itemPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("物品-消耗品", "V7", 999); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := table.Reload(tmpFK); err == nil {
		t.Fatal("expected Reload to reject item referencing missing effectId=999")
	}

	// 2. Designer typo (missing a zero: 101001 instead of 1010001) -> ValidateItemTemplateID MUST reject!
	tmpTypo := copyTables(t)
	itemPath2 := filepath.Join(tmpTypo, "物品.xlsx")
	f2, err := excelize.OpenFile(itemPath2)
	if err != nil {
		t.Fatal(err)
	}
	if err := f2.SetCellValue("物品-装备", "A7", 101001); err != nil {
		t.Fatal(err)
	}
	if err := f2.Save(); err != nil {
		t.Fatal(err)
	}
	_ = f2.Close()
	if err := table.Reload(tmpTypo); err == nil {
		t.Fatal("expected Reload to reject malformed item template ID 101001")
	}
}

func TestReloadVerifiedSHA256AndPreservesOldSnapshotOnMismatch(t *testing.T) {
	t.Cleanup(table.ResetForTest)

	dir := "../../../table"
	sha1, count1, err := table.ComputeDirDigest(dir)
	if err != nil {
		t.Fatalf("ComputeDirDigest failed: %v", err)
	}
	sha2, count2, err := table.ComputeDirDigest(dir)
	if err != nil {
		t.Fatalf("second ComputeDirDigest failed: %v", err)
	}
	if sha1 != sha2 || count1 != count2 || count1 == 0 {
		t.Fatalf("expected deterministic digest, got (%s,%d) vs (%s,%d)", sha1, count1, sha2, count2)
	}

	meta, err := table.ReloadVerified(dir, "v1.2.3", sha1)
	if err != nil {
		t.Fatalf("ReloadVerified(valid) failed: %v", err)
	}
	if meta.Version != "v1.2.3" || meta.SHA256 != sha1 || meta.FileCount != count1 {
		t.Fatalf("unexpected release meta: %+v", meta)
	}
	prevSnap := table.Get()
	if prevSnap == nil {
		t.Fatal("expected active Table snapshot")
	}

	// Wrong SHA-256 must fail fast and leave previous Table + ActiveRelease intact.
	if _, err := table.ReloadVerified(dir, "v1.2.4", strings.Repeat("f", 64)); !errors.Is(err, table.ErrTableDigestMismatch) {
		t.Fatalf("expected ErrTableDigestMismatch, got %v", err)
	}
	if table.Get() != prevSnap {
		t.Fatal("expected previous snapshot pointer preserved on SHA-256 mismatch")
	}
	if active := table.ActiveRelease(); active == nil || active.Version != "v1.2.3" || active.SHA256 != sha1 {
		t.Fatalf("expected ActiveRelease preserved on SHA-256 mismatch, got %+v", active)
	}
}

func TestMonsterTableRejectsSafeZoneSpawnAndLoadsWildRoster(t *testing.T) {
	t.Cleanup(table.ResetForTest)

	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("Reload real table dir failed: %v", err)
	}
	tbl := table.Get()
	if tbl == nil || tbl.MonsterTable == nil || tbl.MonsterTable.Len() < 17 {
		t.Fatalf("expected >=17 wild monsters loaded from 怪物.xlsx, got %+v", tbl)
	}

	tmp := t.TempDir()
	entries, err := os.ReadDir("../../../table")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".xlsx") {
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
	// Move monster #1 into central capital safe zone (0, 0) -> check() MUST reject!
	mPath := filepath.Join(tmp, "怪物.xlsx")
	f, err := excelize.OpenFile(mPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("怪物", "F7", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCellValue("怪物", "G7", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if err := table.Reload(tmp); err == nil {
		t.Fatal("expected table.Reload to reject monster spawning inside capital safe zone")
	}
}

func TestCombatTablesFailFastChecks(t *testing.T) {
	t.Cleanup(table.ResetForTest)

	copyAll := func(t *testing.T) string {
		t.Helper()
		tmp := t.TempDir()
		entries, err := os.ReadDir("../../../table")
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".xlsx") {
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
		return tmp
	}
	mutateCell := func(t *testing.T, dir, file, sheet, cell string, val any) {
		t.Helper()
		p := filepath.Join(dir, file)
		f, err := excelize.OpenFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetCellValue(sheet, cell, val); err != nil {
			t.Fatal(err)
		}
		if err := f.Save(); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}

	// 1. Missing CombatEffect FK in 技能.xlsx (col V = hitEffectIds, row 7 = skill 1)
	tmp1 := copyAll(t)
	mutateCell(t, tmp1, "技能.xlsx", "技能", "V7", "eff_missing_fk")
	if err := table.Reload(tmp1); err == nil || !strings.Contains(err.Error(), "missing combat effect") {
		t.Fatalf("expected missing combat effect FK error, got %v", err)
	}

	// 2. Missing StatePreset FK in 战斗效果.xlsx (col F = preset, row 7 = eff_slash_dmg)
	tmp2 := copyAll(t)
	mutateCell(t, tmp2, "战斗效果.xlsx", "战斗效果", "F7", "preset_missing_fk")
	if err := table.Reload(tmp2); err == nil || !strings.Contains(err.Error(), "missing state preset") {
		t.Fatalf("expected missing state preset FK error, got %v", err)
	}

	// 3. 0-ICD trigger cycle in 战斗效果.xlsx (col S = triggerSpec, row 7 eff_slash_dmg <-> row 10 eff_pyroblast_dmg)
	tmp3 := copyAll(t)
	mutateCell(t, tmp3, "战斗效果.xlsx", "战斗效果", "S7", "on_hit_dealt:self:0:eff_pyroblast_dmg")
	mutateCell(t, tmp3, "战斗效果.xlsx", "战斗效果", "S10", "on_hit_dealt:self:0:eff_slash_dmg")
	if err := table.Reload(tmp3); err == nil || !strings.Contains(err.Error(), "0-ICD trigger cycle") {
		t.Fatalf("expected 0-ICD trigger cycle error, got %v", err)
	}

	// 4. Aura child effect must be infinite (光环.xlsx col L = childEffectId, row 7 = aura 60001)
	tmp4 := copyAll(t)
	mutateCell(t, tmp4, "光环.xlsx", "光环", "L7", "eff_battle_cry")
	if err := table.Reload(tmp4); err == nil || !strings.Contains(err.Error(), `durationType="infinite"`) {
		t.Fatalf("expected aura child infinite duration error, got %v", err)
	}

	// 5. No-healer static guard: non-selfOnly player skill with heal effect MUST be rejected (col V = hitEffectIds, row 7 = skill 1)
	tmp5 := copyAll(t)
	mutateCell(t, tmp5, "技能.xlsx", "技能", "V7", "eff_mend_self")
	if err := table.Reload(tmp5); err == nil || !strings.Contains(err.Error(), "no-healer guard") {
		t.Fatalf("expected no-healer guard error on skill, got %v", err)
	}

	// 6. No-healer static guard: friendly aura with periodic heal effect MUST be rejected when isSceneMechanism == false
	// Row 29 of 战斗效果.xlsx is eff_holy_aura_child; col N = periodicOpKind, col O = periodicValue.
	tmp6 := copyAll(t)
	mutateCell(t, tmp6, "战斗效果.xlsx", "战斗效果", "N29", "heal")
	mutateCell(t, tmp6, "战斗效果.xlsx", "战斗效果", "O29", 50)
	if err := table.Reload(tmp6); err == nil || !strings.Contains(err.Error(), "no-healer guard") {
		t.Fatalf("expected no-healer guard error on friendly aura, got %v", err)
	}

	// 7. M01 No-healer static guard on 心法.xlsx (col F = role, row 7 = ma_wuming_sword -> "H" MUST be rejected)
	tmp7 := copyAll(t)
	mutateCell(t, tmp7, "心法.xlsx", "心法", "F7", "H")
	if err := table.Reload(tmp7); err == nil || !strings.Contains(err.Error(), "no-healer guard") {
		t.Fatalf("expected no-healer guard error on healer martial role, got %v", err)
	}

	// 8. M01 Acupoint prefix & FK guard on 奇穴.xlsx (col G = effectId, row 7 = ap_wm_1_1)
	tmp8 := copyAll(t)
	mutateCell(t, tmp8, "奇穴.xlsx", "奇穴", "G7", "eff_slash_dmg")
	if err := table.Reload(tmp8); err == nil || !strings.Contains(err.Error(), "must start with") {
		t.Fatalf("expected acupoint effectId prefix guard error, got %v", err)
	}

	// 9. M02 Raid size guard on 副本.xlsx (col C = raidSize, row 7 -> 15 MUST be rejected; only 5/10/20 allowed)
	tmp9 := copyAll(t)
	mutateCell(t, tmp9, "副本.xlsx", "副本", "C7", 15)
	if err := table.Reload(tmp9); err == nil || !strings.Contains(err.Error(), "invalid raidSize") {
		t.Fatalf("expected raid size guard error, got %v", err)
	}

	// 10. M02 Boss phase mechanic guard on Boss阶段.xlsx (col E = mechanicType, row 7 -> "heal_party" MUST be rejected)
	tmp10 := copyAll(t)
	mutateCell(t, tmp10, "Boss阶段.xlsx", "Boss阶段", "E7", "heal_party")
	if err := table.Reload(tmp10); err == nil || !strings.Contains(err.Error(), "unknown mechanicType") {
		t.Fatalf("expected boss phase mechanicType guard error, got %v", err)
	}

	// 11. M03 Forge recipe output guard on 打造配方.xlsx (col C = outputTemplateId, row 7 -> 3010001 material MUST be rejected)
	tmp11 := copyAll(t)
	mutateCell(t, tmp11, "打造配方.xlsx", "打造配方", "C7", 3010001)
	if err := table.Reload(tmp11); err == nil || !strings.Contains(err.Error(), "must be an equipment template") {
		t.Fatalf("expected forge recipe equipment output guard error, got %v", err)
	}

	// 12. M03 Affix pool prefix guard on 词条池.xlsx (col D = effectId, row 7 -> eff_slash_dmg MUST be rejected)
	tmp12 := copyAll(t)
	mutateCell(t, tmp12, "词条池.xlsx", "词条池", "D7", "eff_slash_dmg")
	if err := table.Reload(tmp12); err == nil || !strings.Contains(err.Error(), "must start with") {
		t.Fatalf("expected affix pool effectId prefix guard error, got %v", err)
	}
}
