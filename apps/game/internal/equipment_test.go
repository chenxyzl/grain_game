package internal

import (
	"context"
	"errors"
	"testing"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestInventoryEquipmentConservationRelogAndBystanderAppearanceSync(t *testing.T) {
	templates := map[uint64]iface.ItemTemplate{
		iface.TplIronSword:          {TemplateID: iface.TplIronSword, Name: "Iron Sword", Slot: iface.SlotWeapon, BindType: iface.BindOnEquip, MaxStack: 1, BonusAttack: 30, WeaponModel: 2},
		iface.TplFrontierGreatsword: {TemplateID: iface.TplFrontierGreatsword, Name: "Dragon Greatsword", Slot: iface.SlotWeapon, BindType: iface.BindOnEquip, MaxStack: 1, BonusAttack: 85, WeaponModel: 9},
		iface.TplScoutArmor:         {TemplateID: iface.TplScoutArmor, Name: "Steel Armor", Slot: iface.SlotArmor, BindType: iface.BindOnEquip, MaxStack: 1, BonusMaxHP: 400, BonusDefense: 25},
		iface.TplRangerBoots:        {TemplateID: iface.TplRangerBoots, Name: "Swift Boots", Slot: iface.SlotBoots, BindType: iface.BindOnEquip, MaxStack: 1, BonusSpeedCm: 80},
	}
	store := NewMemoryCharacterStore()
	ctx := context.Background()
	created, err := store.Create(ctx, 7001, "s1", "EquipHero", "req-eq-1")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(created.GetId())
	created.SetStarterInit(true)
	_, _ = store.SaveCharacterDirty(ctx, created, created.GetSaveVersion())

	p := newCustomBagTestPlayer(charID, 20, templates)
	cache := NewCharacterCache(store, 7001, charID)
	if _, err := cache.Load(ctx); err != nil {
		t.Fatal(err)
	}
	p.loaded = false
	p.BindCharacter(cache)

	bagMod := giface.GetMust[iface.IBag](p)
	equipMod := giface.GetMust[iface.IEquip](p)
	attrMod := giface.GetMust[iface.IAttr](p)

	const (
		w1 identity.ItemUID = 1000000000101
		w2 identity.ItemUID = 1000000000102
		a1 identity.ItemUID = 1000000000201
		b1 identity.ItemUID = 1000000000301
	)
	_ = bagMod.AddItem(iface.BagItem{UID: w1, TemplateID: iface.TplIronSword, Count: 1})
	_ = bagMod.AddItem(iface.BagItem{UID: w2, TemplateID: iface.TplFrontierGreatsword, Count: 1})
	_ = bagMod.AddItem(iface.BagItem{UID: a1, TemplateID: iface.TplScoutArmor, Count: 1})
	_ = bagMod.AddItem(iface.BagItem{UID: b1, TemplateID: iface.TplRangerBoots, Count: 1})
	totalItems := func(b iface.IBag, e iface.IEquip) int { return b.TotalBagCount() + e.TotalEquipped() }
	if totalItems(bagMod, equipMod) != 4 {
		t.Fatalf("expected 4 items, got %d", totalItems(bagMod, equipMod))
	}

	var bystanderObserved ret.Move_Nearby
	pushToAvatar := func(_ context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
		bystanderObserved = ret.Move_Nearby{
			Id:          snap.Uid,
			SpeedCm:     snap.SpeedCm,
			Revision:    snap.Revision,
			WeaponModel: snap.WeaponModel,
		}
		return &pbi.AttrSyncReply{Applied: true, Revision: snap.Revision, CurrentHp: 1000}, nil
	}
	equipAndSync := func(uid identity.ItemUID) error {
		if _, err := equipMod.Equip(uid); err != nil {
			return err
		}
		attrMod.Recompute(0, false)
		_, err := attrMod.SyncWithRetry(ctx, 3, time.Millisecond, pushToAvatar)
		return err
	}

	// 1. Equip Iron Sword + Steel Armor + Swift Boots
	for _, uid := range []identity.ItemUID{w1, a1, b1} {
		if err := equipAndSync(uid); err != nil {
			t.Fatal(err)
		}
	}

	// 2. Repeated equip requests (serialized in PlayerActor mailbox) MUST NOT duplicate items!
	for range 8 {
		if _, err := equipMod.Equip(w1); !errors.Is(err, iface.ErrAlreadyEquipped) {
			t.Fatalf("expected ErrAlreadyEquipped, got %v", err)
		}
	}
	if totalItems(bagMod, equipMod) != 4 {
		t.Fatalf("item duplication detected: total=%d", totalItems(bagMod, equipMod))
	}

	// 3. Swap weapon w1 -> w2: total items remains 4, bystander sees WeaponModel=9 and bumped Revision!
	if err := equipAndSync(w2); err != nil {
		t.Fatal(err)
	}
	if totalItems(bagMod, equipMod) != 4 {
		t.Fatalf("item count changed on swap: %d", totalItems(bagMod, equipMod))
	}
	base := iface.DefaultAttrProfile()
	profBefore := equipMod.ComputeProfile(base)
	if profBefore.MaxHP != 1400 || profBefore.Attack != 135 || profBefore.Defense != 45 || profBefore.SpeedCm != 680 || profBefore.WeaponModel != 9 {
		t.Fatalf("unexpected derived stats: %+v", profBefore)
	}
	if bystanderObserved.WeaponModel != 9 || bystanderObserved.SpeedCm != 680 || bystanderObserved.Revision != attrMod.SyncedRevision() {
		t.Fatalf("bystander did not observe updated appearance: %+v", &bystanderObserved)
	}

	// 4. Persist & Relog -> fresh Player bound to reloaded Character produces identical stats & item conservation!
	if err := p.Save(ctx, SaveDirty); err != nil {
		t.Fatal(err)
	}
	p2 := newCustomBagTestPlayer(charID, 20, templates)
	cache2 := NewCharacterCache(store, 7001, charID)
	if _, err := cache2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	p2.loaded = false
	p2.BindCharacter(cache2)
	bag2 := giface.GetMust[iface.IBag](p2)
	equip2 := giface.GetMust[iface.IEquip](p2)
	profAfter := equip2.ComputeProfile(base)
	if profAfter != profBefore || totalItems(bag2, equip2) != 4 {
		t.Fatalf("relog stats mismatch: before=%+v after=%+v items=%d", profBefore, profAfter, totalItems(bag2, equip2))
	}
}
