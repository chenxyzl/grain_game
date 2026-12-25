package table_test

import (
	"os"
	"path/filepath"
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
		tbl.ConditionTable == nil || tbl.ConstTable == nil || tbl.MailTable == nil {
		t.Fatalf("expected all 6 tables loaded, got %+v", tbl)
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
		for _, name := range []string{"别名.xlsx", "物品.xlsx", "效果.xlsx", "掉落包.xlsx", "条件.xlsx", "常量.xlsx", "邮件.xlsx"} {
			raw, err := os.ReadFile(filepath.Join("../../../table", name))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tmp, name), raw, 0o600); err != nil {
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
