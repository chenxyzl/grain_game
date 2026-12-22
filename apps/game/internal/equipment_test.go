package internal

import (
	"context"
	"errors"
	"sync"
	"testing"

	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestInventoryEquipmentConservationRelogAndBystanderAppearanceSync(t *testing.T) {
	templates := map[uint64]ItemTemplate{
		101: {TemplateID: 101, Name: "Iron Sword", Slot: SlotWeapon, MaxStack: 1, BonusAttack: 30, WeaponModel: 2},
		102: {TemplateID: 102, Name: "Dragon Greatsword", Slot: SlotWeapon, MaxStack: 1, BonusAttack: 85, WeaponModel: 9},
		201: {TemplateID: 201, Name: "Steel Armor", Slot: SlotArmor, MaxStack: 1, BonusMaxHP: 400, BonusDefense: 25},
		301: {TemplateID: 301, Name: "Swift Boots", Slot: SlotBoots, MaxStack: 1, BonusSpeedCm: 80},
	}
	inv := NewInventoryState(20, templates)
	_ = inv.AddItem(BagItem{UID: "w1", TemplateID: 101, Count: 1})
	_ = inv.AddItem(BagItem{UID: "w2", TemplateID: 102, Count: 1})
	_ = inv.AddItem(BagItem{UID: "a1", TemplateID: 201, Count: 1})
	_ = inv.AddItem(BagItem{UID: "b1", TemplateID: 301, Count: 1})
	if inv.TotalUniqueItems() != 4 {
		t.Fatalf("expected 4 items, got %d", inv.TotalUniqueItems())
	}

	base := DefaultAttrProfile()
	syncer := NewAttrSyncer(7001, base)

	// Simulated Avatar + AOI bystander observation
	var bystanderMu sync.Mutex
	var bystanderObserved ret.Move_Nearby
	pushToAvatar := func(_ context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
		bystanderMu.Lock()
		bystanderObserved = ret.Move_Nearby{
			Id:          snap.Uid,
			SpeedCm:     snap.SpeedCm,
			Revision:    snap.Revision,
			WeaponModel: snap.WeaponModel,
		}
		bystanderMu.Unlock()
		return &pbi.AttrSyncReply{Applied: true, Revision: snap.Revision, CurrentHp: 1000}, nil
	}

	// 1. Equip Iron Sword + Steel Armor + Swift Boots
	ctx := context.Background()
	if _, err := EquipAndSync(ctx, inv, base, "w1", syncer, pushToAvatar); err != nil {
		t.Fatal(err)
	}
	if _, err := EquipAndSync(ctx, inv, base, "a1", syncer, pushToAvatar); err != nil {
		t.Fatal(err)
	}
	if _, err := EquipAndSync(ctx, inv, base, "b1", syncer, pushToAvatar); err != nil {
		t.Fatal(err)
	}
	// 2. Repeated / concurrent equip of the same item MUST NOT duplicate items!
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = inv.Equip("w1")
		}()
	}
	wg.Wait()
	if _, err := inv.Equip("w1"); !errors.Is(err, ErrAlreadyEquipped) {
		t.Fatalf("expected ErrAlreadyEquipped, got %v", err)
	}
	if inv.TotalUniqueItems() != 4 {
		t.Fatalf("item duplication detected: total=%d", inv.TotalUniqueItems())
	}

	// 3. Swap weapon w1 -> w2: total items remains 4, bystander sees WeaponModel=9 and bumped Revision!
	if _, err := EquipAndSync(ctx, inv, base, "w2", syncer, pushToAvatar); err != nil {
		t.Fatal(err)
	}
	if inv.TotalUniqueItems() != 4 {
		t.Fatalf("item count changed on swap: %d", inv.TotalUniqueItems())
	}
	profBefore := inv.ComputeProfile(base)
	if profBefore.MaxHP != 1400 || profBefore.Attack != 135 || profBefore.Defense != 45 || profBefore.SpeedCm != 680 || profBefore.WeaponModel != 9 {
		t.Fatalf("unexpected derived stats: %+v", profBefore)
	}
	if bystanderObserved.WeaponModel != 9 || bystanderObserved.SpeedCm != 680 || bystanderObserved.Revision != syncer.SyncedRevision() {
		t.Fatalf("bystander did not observe updated appearance: %+v", &bystanderObserved)
	}

	// 4. Persist & Relog -> restored InventoryState produces identical stats & item conservation!
	raw, err := inv.MarshalSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	relogged := NewInventoryState(20, templates)
	if err := relogged.UnmarshalSnapshot(raw); err != nil {
		t.Fatal(err)
	}
	profAfter := relogged.ComputeProfile(base)
	if profAfter != profBefore || relogged.TotalUniqueItems() != 4 {
		t.Fatalf("relog stats mismatch: before=%+v after=%+v items=%d", profBefore, profAfter, relogged.TotalUniqueItems())
	}
}
