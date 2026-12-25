package bag

import (
	"context"
	"errors"
	"fmt"
	"time"

	"grain_game/apps/game/internal/iface"
	pbi "grain_game/proto/gen/inner"
)

const (
	txPrefixItemUse  = "item_use:"
	txPrefixLootGold = "loot_gold:"
	txPrefixLootGems = "loot_gems:"
	attrSyncAttempts = 3
)

// EquipItemHandler handles using an equipment item from the bag by equipping it directly.
type EquipItemHandler struct{}

func (EquipItemHandler) SelfConsumes() bool { return true }

func (EquipItemHandler) Validate(u *iface.ItemUseContext) error {
	if u.Equip == nil {
		return errors.New("equip module unavailable")
	}
	if u.Count != 1 {
		return iface.ErrItemNotBatchUsable
	}
	if !u.Template.IsEquippable() {
		return iface.ErrItemNotEquippable
	}
	return nil
}

func (EquipItemHandler) Execute(u *iface.ItemUseContext) (*iface.ItemUseResult, error) {
	slot, err := u.Equip.Equip(u.Item.UID)
	if err != nil {
		return nil, err
	}
	snap := refreshAndSyncAttr(u.Ctx, u.Call, u.Attr)
	if u.Ach != nil {
		_, _ = u.Ach.Unlock(iface.AchievementFirstEquip, u.Now)
	}
	return &iface.ItemUseResult{
		EffectType:     iface.EffectEquip,
		EquippedSlot:   slot,
		MaxHP:          snap.GetMaxHp(),
		CurrentHP:      snap.GetCurrentHp(),
		ConsumedCount:  1,
		RemainingCount: 0,
	}, nil
}

// HealItemHandler restores HP through World CombatActor and synchronizes the updated HP snapshot.
type HealItemHandler struct{}

func (HealItemHandler) SelfConsumes() bool { return false }

func (HealItemHandler) Validate(u *iface.ItemUseContext) error {
	if u.Template.UseEffect.HealAmount <= 0 {
		return iface.ErrItemNotUsable
	}
	if u.Call == nil || u.Call.ApplyCombatEffect == nil {
		return iface.ErrCombatEffectUnavailable
	}
	return nil
}

func (HealItemHandler) Execute(u *iface.ItemUseContext) (*iface.ItemUseResult, error) {
	totalHeal := u.Template.UseEffect.HealAmount * u.Count
	rep, err := u.Call.ApplyCombatEffect(u.Ctx, iface.CombatItemEffectRequest{
		HealAmount:     totalHeal,
		EffectSourceID: uint32(u.Template.TemplateID),
	})
	if err != nil {
		return nil, err
	}
	refreshAndSyncAttr(u.Ctx, u.Call, u.Attr)
	return &iface.ItemUseResult{
		EffectType: iface.EffectHeal,
		Healed:     rep.Healed,
		CurrentHP:  rep.CurrentHP,
		MaxHP:      rep.MaxHP,
	}, nil
}

// BuffItemHandler applies a timed combat buff through World CombatActor.
type BuffItemHandler struct{}

func (BuffItemHandler) SelfConsumes() bool { return false }

func (BuffItemHandler) Validate(u *iface.ItemUseContext) error {
	if u.Template.UseEffect.BuffDurationSec <= 0 || u.Template.UseEffect.BuffAttackBonus <= 0 {
		return iface.ErrItemNotUsable
	}
	if u.Call == nil || u.Call.ApplyCombatEffect == nil {
		return iface.ErrCombatEffectUnavailable
	}
	return nil
}

func (BuffItemHandler) Execute(u *iface.ItemUseContext) (*iface.ItemUseResult, error) {
	rep, err := u.Call.ApplyCombatEffect(u.Ctx, iface.CombatItemEffectRequest{
		BuffAttackBonus: u.Template.UseEffect.BuffAttackBonus,
		BuffDurationSec: u.Template.UseEffect.BuffDurationSec,
		EffectSourceID:  uint32(u.Template.TemplateID),
	})
	if err != nil {
		return nil, err
	}
	return &iface.ItemUseResult{
		EffectType:  iface.EffectBuff,
		BuffApplied: rep.BuffApplied,
		CurrentHP:   rep.CurrentHP,
		MaxHP:       rep.MaxHP,
	}, nil
}

// GrantCurrencyHandler credits gold or gems to the character's IWallet (supports batch use).
type GrantCurrencyHandler struct{}

func (GrantCurrencyHandler) SelfConsumes() bool { return false }

func (GrantCurrencyHandler) Validate(u *iface.ItemUseContext) error {
	if u.Wallet == nil {
		return errors.New("wallet module unavailable")
	}
	eff := u.Template.UseEffect
	if eff.CurrencyAmount <= 0 || (eff.Currency != iface.CurrencyGold && eff.Currency != iface.CurrencyGems) {
		return iface.ErrItemNotUsable
	}
	return nil
}

func (GrantCurrencyHandler) Execute(u *iface.ItemUseContext) (*iface.ItemUseResult, error) {
	eff := u.Template.UseEffect
	total := eff.CurrencyAmount * int64(u.Count)
	txID := fmt.Sprintf("%s%d:%d", txPrefixItemUse, u.Item.UID, u.Now.UnixNano())
	if _, err := u.Wallet.Credit(txID, eff.Currency, total); err != nil {
		return nil, err
	}
	res := &iface.ItemUseResult{EffectType: iface.EffectGrantCurrency}
	switch eff.Currency {
	case iface.CurrencyGold:
		res.GoldDelta = total
	case iface.CurrencyGems:
		res.GemsDelta = total
	}
	return res, nil
}

// LootBoxHandler validates capacity across all target sub-bags (accounting for the freed slot
// when consuming the entire stack) before atomically granting all bundled items and currencies.
type LootBoxHandler struct{}

func (LootBoxHandler) SelfConsumes() bool { return false }

func (LootBoxHandler) expandGrants(u *iface.ItemUseContext) []iface.BagItem {
	eff := u.Template.UseEffect
	if len(eff.LootItems) == 0 {
		return nil
	}
	grants := make([]iface.BagItem, 0, len(eff.LootItems))
	for _, g := range eff.LootItems {
		if g.TemplateID == 0 || g.Count <= 0 {
			continue
		}
		grants = append(grants, iface.BagItem{
			TemplateID: g.TemplateID,
			Count:      g.Count * u.Count,
			Bound:      g.Bound,
		})
	}
	return grants
}

func (h LootBoxHandler) Validate(u *iface.ItemUseContext) error {
	eff := u.Template.UseEffect
	if len(eff.LootItems) == 0 && eff.LootGold <= 0 && eff.LootGems <= 0 {
		return iface.ErrItemNotUsable
	}
	grants := h.expandGrants(u)
	if len(grants) > 0 {
		freedSlots := 0
		if u.Count == u.Item.Count {
			freedSlots = 1
		}
		if err := u.Bag.CanAddBatchWithFreed(grants, u.Item.BagType, freedSlots); err != nil {
			return err
		}
	}
	return nil
}

func (h LootBoxHandler) Execute(u *iface.ItemUseContext) (*iface.ItemUseResult, error) {
	eff := u.Template.UseEffect
	res := &iface.ItemUseResult{EffectType: iface.EffectLootBox}
	grants := h.expandGrants(u)
	if len(grants) > 0 {
		added, err := u.Bag.AddItemsBatch(grants)
		if err != nil {
			return nil, err
		}
		res.GrantedItems = added
	}
	if u.Wallet != nil {
		if eff.LootGold > 0 {
			delta := eff.LootGold * int64(u.Count)
			txID := fmt.Sprintf("%s%d:%d", txPrefixLootGold, u.Item.UID, u.Now.UnixNano())
			if _, err := u.Wallet.Credit(txID, iface.CurrencyGold, delta); err != nil {
				return nil, err
			}
			res.GoldDelta = delta
		}
		if eff.LootGems > 0 {
			delta := eff.LootGems * int64(u.Count)
			txID := fmt.Sprintf("%s%d:%d", txPrefixLootGems, u.Item.UID, u.Now.UnixNano())
			if _, err := u.Wallet.Credit(txID, iface.CurrencyGems, delta); err != nil {
				return nil, err
			}
			res.GemsDelta = delta
		}
	}
	return res, nil
}

// UnlockMountHandler validates mount definition & non-duplicate ownership before unlocking.
type UnlockMountHandler struct{}

func (UnlockMountHandler) SelfConsumes() bool { return false }

func (UnlockMountHandler) Validate(u *iface.ItemUseContext) error {
	if u.Mount == nil {
		return errors.New("mount module unavailable")
	}
	mountID := u.Template.UseEffect.MountID
	if mountID == 0 {
		return iface.ErrItemNotUsable
	}
	if _, ok := u.Mount.MountDef(mountID); !ok {
		return iface.ErrMountNotOwned
	}
	if u.Mount.HasMount(mountID) {
		return iface.ErrMountAlreadyOwned
	}
	return nil
}

func (UnlockMountHandler) Execute(u *iface.ItemUseContext) (*iface.ItemUseResult, error) {
	mountID := u.Template.UseEffect.MountID
	if err := u.Mount.Unlock(mountID); err != nil {
		return nil, err
	}
	return &iface.ItemUseResult{
		EffectType:      iface.EffectUnlockMount,
		UnlockedMountID: mountID,
	}, nil
}

// ExpandBagHandler permanently expands the capacity of a character sub-bag up to its configured ceiling.
type ExpandBagHandler struct{}

func (ExpandBagHandler) SelfConsumes() bool { return false }

func (ExpandBagHandler) Validate(u *iface.ItemUseContext) error {
	eff := u.Template.UseEffect
	targetBag := eff.ExpandBagType
	if targetBag == iface.BagAll {
		targetBag = iface.BagMain
	}
	if !iface.IsValidBagType(targetBag) || eff.ExpandSlots <= 0 {
		return iface.ErrItemNotUsable
	}
	if u.Bag.BagCapacity(targetBag) >= u.Bag.BagMaxCapacity(targetBag) {
		return iface.ErrBagCapacityMaxed
	}
	return nil
}

func (ExpandBagHandler) Execute(u *iface.ItemUseContext) (*iface.ItemUseResult, error) {
	eff := u.Template.UseEffect
	targetBag := eff.ExpandBagType
	if targetBag == iface.BagAll {
		targetBag = iface.BagMain
	}
	newCap, err := u.Bag.ExpandBag(targetBag, eff.ExpandSlots*u.Count)
	if err != nil {
		return nil, err
	}
	return &iface.ItemUseResult{
		EffectType:      iface.EffectExpandBag,
		ExpandedBagType: targetBag,
		NewBagCapacity:  newCap,
	}, nil
}

func refreshAndSyncAttr(ctx context.Context, call *iface.ClientCall, attr iface.IAttr) *pbi.AttrSnapshot {
	var snap *pbi.AttrSnapshot
	if call != nil && call.RefreshStats != nil {
		snap = call.RefreshStats()
	} else if attr != nil {
		snap = attr.Recompute(0, false)
	}
	if snap == nil {
		snap = &pbi.AttrSnapshot{}
	}
	if attr != nil && call != nil && call.SyncAttr != nil {
		_, _ = attr.SyncWithRetry(ctx, attrSyncAttempts, time.Millisecond, call.SyncAttr)
	}
	return snap
}
