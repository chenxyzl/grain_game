package table

import (
	"fmt"
	"strings"
)

// ForgeRecipeElem 定义装备打造配方（消耗金币与打造材料，产出带随机词条槽位的装备）。
type ForgeRecipeElem struct {
	id               string `json:"id"`
	name             string `json:"name"`
	outputTemplateId uint64 `json:"outputTemplateId"`
	goldCost         int64  `json:"goldCost"`
	materialId       uint64 `json:"materialId"`
	materialCount    int32  `json:"materialCount"`
	affixSlots       int32  `json:"affixSlots"`
	poolTag          string `json:"poolTag"`
	boundOnCraft     bool   `json:"boundOnCraft"`
}

type forgeRecipeTable struct {
	rowLoader[string, *ForgeRecipeElem] `in:"-"`
}

func isValidForgePoolTag(tag string) bool {
	switch tag {
	case ForgePoolWeapon, ForgePoolArmor, ForgePoolBoots, ForgePoolAccessory:
		return true
	default:
		return false
	}
}

func (x *forgeRecipeTable) afterLoad() error {
	var firstErr error
	x.Range(func(k string, v *ForgeRecipeElem) bool {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("forge recipe %q has empty id or name", k)
			return false
		}
		if v.GetOutputTemplateId() == 0 || ItemCategoryOf(v.GetOutputTemplateId()) != ItemCatEquipment {
			firstErr = fmt.Errorf("forge recipe %q outputTemplateId=%d must be an equipment template (category=%d)", k, v.GetOutputTemplateId(), ItemCatEquipment)
			return false
		}
		if v.GetGoldCost() < 0 {
			firstErr = fmt.Errorf("forge recipe %q has negative goldCost %d", k, v.GetGoldCost())
			return false
		}
		if v.GetMaterialId() == 0 || v.GetMaterialCount() <= 0 {
			firstErr = fmt.Errorf("forge recipe %q must specify positive materialId and materialCount", k)
			return false
		}
		if v.GetAffixSlots() < 0 || v.GetAffixSlots() > MaxItemAffixSlots {
			firstErr = fmt.Errorf("forge recipe %q affixSlots %d out of range [0..%d]", k, v.GetAffixSlots(), MaxItemAffixSlots)
			return false
		}
		tag := strings.TrimSpace(v.GetPoolTag())
		if v.GetAffixSlots() > 0 && !isValidForgePoolTag(tag) {
			firstErr = fmt.Errorf("forge recipe %q has invalid poolTag %q", k, tag)
			return false
		}
		return true
	})
	return firstErr
}

func (x *forgeRecipeTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k string, v *ForgeRecipeElem) bool {
		if root.ItemTable == nil || root.ItemTable.GetById(v.GetOutputTemplateId()) == nil {
			firstErr = fmt.Errorf("forge recipe %q references missing outputTemplateId=%d", k, v.GetOutputTemplateId())
			return false
		}
		if root.ItemTable.GetById(v.GetMaterialId()) == nil {
			firstErr = fmt.Errorf("forge recipe %q references missing materialId=%d", k, v.GetMaterialId())
			return false
		}
		if v.GetAffixSlots() > 0 {
			tag := strings.TrimSpace(v.GetPoolTag())
			hasPool := false
			if root.AffixPoolTable != nil {
				root.AffixPoolTable.Range(func(_ string, ap *AffixPoolElem) bool {
					if strings.TrimSpace(ap.GetPoolTag()) == tag {
						hasPool = true
						return false
					}
					return true
				})
			}
			if !hasPool {
				firstErr = fmt.Errorf("forge recipe %q references empty affix poolTag %q", k, tag)
				return false
			}
		}
		return true
	})
	return firstErr
}
