package iface

import (
	"sync/atomic"

	"grain_game/apps/shared/table"
)

type compiledItemCatalog struct {
	source    *table.Table
	templates map[uint64]ItemTemplate
}

var (
	defaultCatalogCache = DefaultItemTemplates()
	tableCatalogCache   atomic.Pointer[compiledItemCatalog]
)

// BuildItemTemplatesFromTable compiles read-only Excel tables (物品.xlsx + 效果.xlsx + 掉落包.xlsx)
// into a fast lookup map of ItemTemplate definitions.
func BuildItemTemplatesFromTable(tbl *table.Table) map[uint64]ItemTemplate {
	if tbl == nil || tbl.ItemTable == nil {
		return nil
	}
	out := make(map[uint64]ItemTemplate, tbl.ItemTable.Len())
	tbl.ItemTable.Range(func(id uint64, elem *table.ItemElem) bool {
		if elem == nil {
			return true
		}
		tpl := ItemTemplate{
			TemplateID:        id,
			Name:              elem.GetName(),
			Category:          ItemCategory(elem.GetCategory()),
			SubType:           ItemSubType(elem.GetSubType()),
			Quality:           ItemQuality(elem.GetRare()),
			BagType:           BagType(elem.GetBagType()),
			BindType:          ItemBindType(elem.GetBindType()),
			Flags:             ItemFlags(elem.GetFlags()),
			MaxStack:          elem.GetStackNum(),
			CooldownGroup:     elem.GetCooldownGroup(),
			CooldownMs:        elem.GetCooldownMs(),
			ExpireType:        ItemExpireType(elem.GetLimitTimeType()),
			ExpireDurationSec: elem.GetLimitTime1(),
			Slot:              EquipSlot(elem.GetSlot()),
			BonusMaxHP:        elem.GetBonusMaxHp(),
			BonusAttack:       elem.GetBonusAttack(),
			BonusDefense:      elem.GetBonusDefense(),
			BonusSpeedCm:      elem.GetBonusSpeedCm(),
			WeaponModel:       elem.GetWeaponModel(),
		}
		if t := elem.GetLimitTime2Format(); t != nil {
			tpl.ExpireFixedUnix = t.Unix()
		}
		if effID := elem.GetEffectId(); effID > 0 && tbl.EffectTable != nil {
			if eff := tbl.EffectTable.GetById(effID); eff != nil {
				tpl.UseEffect = buildUseEffect(eff, tbl.DropTable)
			}
		}
		out[id] = tpl
		return true
	})
	return out
}

func buildUseEffect(eff *table.EffectElem, drops interface{ GetById(int32) *table.DropElem }) ItemUseEffect {
	ue := ItemUseEffect{
		Type: ItemUseEffectType(eff.GetEffectType()),
	}
	switch ue.Type {
	case EffectHeal:
		ue.HealAmount = int32(eff.GetParam1())
	case EffectBuff:
		ue.BuffAttackBonus = int32(eff.GetParam1())
		ue.BuffDurationSec = int32(eff.GetParam2())
	case EffectGrantCurrency:
		ue.Currency = CurrencyType(eff.GetStrParam())
		ue.CurrencyAmount = eff.GetParam1()
	case EffectExpandBag:
		ue.ExpandBagType = BagType(eff.GetParam1())
		ue.ExpandSlots = int32(eff.GetParam2())
	case EffectUnlockMount:
		ue.MountID = uint32(eff.GetParam1())
	case EffectLootBox:
		if drops != nil {
			if drop := drops.GetById(int32(eff.GetParam1())); drop != nil {
				ue.LootGold = drop.GetGold()
				ue.LootGems = drop.GetGems()
				if items := drop.GetParsedItems(); items != nil {
					grants := make([]ItemGrant, 0, items.Len())
					items.Range(func(_ int, it *table.DropEntry) bool {
						if it != nil {
							grants = append(grants, ItemGrant{
								TemplateID: it.GetTemplateId(),
								Count:      it.GetCount(),
								Bound:      it.GetBound(),
							})
						}
						return true
					})
					ue.LootItems = grants
				}
			}
		}
	}
	return ue
}

// ActiveItemTemplates returns the live read-only item catalog.
// When table.Reload() has loaded Excel tables, it returns the compiled Excel snapshot
// (automatically refreshing with zero locks whenever table.Reload() swaps in a newer Table);
// otherwise it falls back to DefaultItemTemplates().
func ActiveItemTemplates() map[uint64]ItemTemplate {
	cur := table.Get()
	if cur == nil {
		return defaultCatalogCache
	}
	if cached := tableCatalogCache.Load(); cached != nil && cached.source == cur {
		return cached.templates
	}
	compiled := BuildItemTemplatesFromTable(cur)
	if len(compiled) == 0 {
		return defaultCatalogCache
	}
	tableCatalogCache.Store(&compiledItemCatalog{
		source:    cur,
		templates: compiled,
	})
	return compiled
}
