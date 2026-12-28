package table

import (
	"fmt"
	"strings"
)

// AffixPoolElem 定义装备随机/洗练词条池条目，直接关联 战斗效果.xlsx 的无限效果 eff_affix_*。
type AffixPoolElem struct {
	id       string `json:"id"`
	name     string `json:"name"`
	poolTag  string `json:"poolTag"`
	effectId string `json:"effectId"`
	weight   int32  `json:"weight"`
	rarity   int32  `json:"rarity"`
	desc     string `json:"desc"`
}

type affixPoolTable struct {
	rowLoader[string, *AffixPoolElem] `in:"-"`
}

func (x *affixPoolTable) afterLoad() error {
	var firstErr error
	x.Range(func(k string, v *AffixPoolElem) bool {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("affix pool entry %q has empty id or name", k)
			return false
		}
		tag := strings.TrimSpace(v.GetPoolTag())
		if !isValidForgePoolTag(tag) {
			firstErr = fmt.Errorf("affix pool entry %q has invalid poolTag %q", k, tag)
			return false
		}
		eid := strings.TrimSpace(v.GetEffectId())
		if !strings.HasPrefix(eid, EffectPrefixAffix) {
			firstErr = fmt.Errorf("affix pool entry %q effectId %q must start with %q", k, eid, EffectPrefixAffix)
			return false
		}
		if v.GetWeight() <= 0 {
			firstErr = fmt.Errorf("affix pool entry %q weight must be > 0", k)
			return false
		}
		return true
	})
	return firstErr
}

func (x *affixPoolTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k string, v *AffixPoolElem) bool {
		eid := strings.TrimSpace(v.GetEffectId())
		if root.CombatEffectTable == nil {
			firstErr = fmt.Errorf("affix pool entry %q requires CombatEffectTable", k)
			return false
		}
		ef := root.CombatEffectTable.GetById(eid)
		if ef == nil {
			firstErr = fmt.Errorf("affix pool entry %q references missing combatEffectId %q", k, eid)
			return false
		}
		if strings.TrimSpace(ef.GetDurationType()) != CombatDurInfinite {
			firstErr = fmt.Errorf("affix pool entry %q effect %q must have durationType=%q", k, eid, CombatDurInfinite)
			return false
		}
		// 去奶妈红线静态守卫：装备词条严禁附带治疗操作
		if strings.TrimSpace(ef.GetInstantOpKind()) == CombatOpHeal || strings.TrimSpace(ef.GetPeriodicOpKind()) == CombatOpHeal {
			firstErr = fmt.Errorf("affix pool entry %q effect %q violates no-healer rule", k, eid)
			return false
		}
		return true
	})
	return firstErr
}
