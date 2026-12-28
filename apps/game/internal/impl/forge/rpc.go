package forge

import (
	"context"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/table"
	"grain_game/proto/gen/ret"
)

var _ rpcx.ForgeServiceServer[*iface.ClientCall] = (*Forge)(nil)

func (f *Forge) toItemView(it iface.BagItem, slot iface.EquipSlot) *ret.BagItemView {
	tpl, _ := f.bag.Template(it.TemplateID)
	slotStr := ""
	if slot != iface.SlotNone {
		slotStr = string(slot)
	}
	return &ret.BagItemView{
		Uid:             int64(it.UID),
		TemplateId:      it.TemplateID,
		Count:           it.Count,
		Slot:            slotStr,
		BagType:         ret.BagType(it.BagType),
		Category:        ret.ItemCategory(it.Category),
		SubType:         uint32(it.SubType),
		Quality:         uint32(it.Quality),
		Bound:           it.Bound,
		Locked:          it.Locked,
		ExpireAt:        it.ExpireAt,
		ObtainTime:      it.ObtainTime,
		CooldownGroup:   tpl.CooldownGroup,
		EnhanceLevel:    it.EnhanceLevel,
		EnhanceBlessing: it.EnhanceBlessing,
		AffixEffects:    append([]string(nil), it.AffixEffects...),
	}
}

func (f *Forge) ListForgeRecipes(_ context.Context, _ *iface.ClientCall, _ *ret.ListForgeRecipes_Request) (*ret.ListForgeRecipes_Reply, error) {
	recipes := listForgeRecipes()
	rViews := make([]*ret.ForgeRecipeView, 0, len(recipes))
	for _, r := range recipes {
		rViews = append(rViews, &ret.ForgeRecipeView{
			RecipeId:         r.ID,
			Name:             r.Name,
			OutputTemplateId: r.OutputTemplateID,
			GoldCost:         r.GoldCost,
			MaterialId:       r.MaterialID,
			MaterialCount:    r.MaterialCount,
			AffixSlots:       r.AffixSlots,
			PoolTag:          r.PoolTag,
			BoundOnCraft:     r.BoundOnCraft,
		})
	}
	pool := listAffixPool()
	aViews := make([]*ret.AffixPoolView, 0, len(pool))
	for _, a := range pool {
		aViews = append(aViews, &ret.AffixPoolView{
			Id:       a.ID,
			Name:     a.Name,
			PoolTag:  a.PoolTag,
			EffectId: a.EffectID,
			Weight:   a.Weight,
			Rarity:   a.Rarity,
			Desc:     a.Desc,
		})
	}
	return &ret.ListForgeRecipes_Reply{
		Recipes:         rViews,
		Affixes:         aViews,
		MaxEnhanceLevel: table.MaxItemEnhanceLevel,
		MaxBlessing:     table.MaxEnhanceBlessing,
	}, nil
}

func (f *Forge) CraftEquipment(ctx context.Context, call *iface.ClientCall, req *ret.CraftEquipment_Request) (*ret.CraftEquipment_Reply, error) {
	recipe, ok := lookupForgeRecipe(req.RecipeId)
	if !ok {
		return nil, iface.ErrForgeRecipeNotFound
	}
	if err := f.bag.CanAdd(iface.BagItem{TemplateID: recipe.OutputTemplateID, Count: 1}); err != nil {
		return nil, iface.ErrForgeBagFull
	}
	affixes, err := f.rollDistinctAffixes(recipe.PoolTag, recipe.AffixSlots)
	if err != nil {
		return nil, err
	}
	txID := f.makeTxID(iface.TxPrefixForgeCraft, req.RequestId)
	if err := f.consumeGoldAndMaterial(ctx, call, txID, iface.ForgeBizCraft, recipe.GoldCost, recipe.MaterialID, recipe.MaterialCount); err != nil {
		return nil, err
	}
	uid := idgen.NextItemUID()
	crafted := iface.BagItem{
		UID:          uid,
		TemplateID:   recipe.OutputTemplateID,
		Count:        1,
		Bound:        recipe.BoundOnCraft,
		AffixEffects: affixes,
	}
	if err := f.bag.AddItem(crafted); err != nil {
		return nil, iface.ErrForgeBagFull
	}
	stored, _ := f.bag.GetItem(uid)
	return &ret.CraftEquipment_Reply{
		Item:          f.toItemView(stored, iface.SlotNone),
		GoldSpent:     recipe.GoldCost,
		MaterialSpent: recipe.MaterialCount,
		LedgerTxId:    txID,
	}, nil
}

func (f *Forge) EnhanceEquipment(ctx context.Context, call *iface.ClientCall, req *ret.EnhanceEquipment_Request) (*ret.EnhanceEquipment_Reply, error) {
	uid := identity.ItemUID(req.ItemUid)
	item, slot, isEquipped, _, err := f.locateEquipment(uid)
	if err != nil {
		return nil, err
	}
	if item.EnhanceLevel >= table.MaxItemEnhanceLevel {
		return nil, iface.ErrForgeMaxEnhanceReached
	}
	goldCost, matCount := enhanceCostForLevel(item.EnhanceLevel)
	txID := f.makeTxID(iface.TxPrefixForgeEnhance, req.RequestId)
	if err := f.consumeGoldAndMaterial(ctx, call, txID, iface.ForgeBizEnhance, goldCost, iface.TplWolfPelt, matCount); err != nil {
		return nil, err
	}

	rateBps := enhanceSuccessRateBps(item.EnhanceLevel)
	guaranteed := item.EnhanceBlessing >= table.MaxEnhanceBlessing
	succeeded := guaranteed || f.rollBps() < rateBps

	nextLv := item.EnhanceLevel
	nextBlessing := item.EnhanceBlessing
	if succeeded {
		nextLv++
		nextBlessing = 0
	} else {
		// 失败绝不碎装、绝不掉级，累计祝福值直至满 100 保底必成
		nextBlessing = min(table.MaxEnhanceBlessing, item.EnhanceBlessing+enhanceFailBlessingGain)
	}

	var updated iface.BagItem
	if isEquipped {
		slot, updated, _ = f.equip.UpdateEquippedItemMeta(uid, nextLv, nextBlessing, item.AffixEffects)
		if call != nil && call.RefreshStats != nil {
			call.RefreshStats()
		}
	} else {
		updated, _ = f.bag.UpdateBagItemMeta(uid, nextLv, nextBlessing, item.AffixEffects)
	}
	return &ret.EnhanceEquipment_Reply{
		Succeeded:            succeeded,
		GuaranteedByBlessing: guaranteed,
		Item:                 f.toItemView(updated, slot),
		GoldSpent:            goldCost,
		MaterialSpent:        matCount,
		SuccessRateBps:       rateBps,
		LedgerTxId:           txID,
	}, nil
}

func (f *Forge) ReforgeAffixes(ctx context.Context, call *iface.ClientCall, req *ret.ReforgeAffixes_Request) (*ret.ReforgeAffixes_Reply, error) {
	uid := identity.ItemUID(req.ItemUid)
	item, slot, isEquipped, tpl, err := f.locateEquipment(uid)
	if err != nil {
		return nil, err
	}
	if item.Locked {
		return nil, iface.ErrForgeItemLocked
	}
	poolTag := poolTagForSlot(tpl.Slot)
	if poolTag == "" {
		return nil, iface.ErrForgePoolNotFound
	}
	targetSlots := int32(len(item.AffixEffects))
	if targetSlots <= 0 {
		if tpl.Slot == iface.SlotBoots {
			targetSlots = reforgeBootsSlots
		} else {
			targetSlots = reforgeDefaultSlots
		}
	}
	newAffixes, err := f.rollDistinctAffixes(poolTag, targetSlots)
	if err != nil {
		return nil, err
	}
	txID := f.makeTxID(iface.TxPrefixForgeReforge, req.RequestId)
	if err := f.consumeGoldAndMaterial(ctx, call, txID, iface.ForgeBizReforge, reforgeGoldCost, iface.TplWolfPelt, reforgeMaterialCount); err != nil {
		return nil, err
	}

	var updated iface.BagItem
	if isEquipped {
		slot, updated, _ = f.equip.UpdateEquippedItemMeta(uid, item.EnhanceLevel, item.EnhanceBlessing, newAffixes)
		if call != nil && call.SyncCombatLoadout != nil {
			_ = call.SyncCombatLoadout(ctx)
		}
	} else {
		updated, _ = f.bag.UpdateBagItemMeta(uid, item.EnhanceLevel, item.EnhanceBlessing, newAffixes)
	}
	return &ret.ReforgeAffixes_Reply{
		Item:          f.toItemView(updated, slot),
		GoldSpent:     reforgeGoldCost,
		MaterialSpent: reforgeMaterialCount,
		LedgerTxId:    txID,
	}, nil
}
