package table

import (
	"fmt"
	"strings"
)

type AuraElem struct {
	id                 uint32 `json:"id"`
	name               string `json:"name"`
	auraGroup          string `json:"auraGroup"`
	radiusCm           int32  `json:"radiusCm"`
	scanIntervalMs     int32  `json:"scanIntervalMs"`
	lingerMs           int32  `json:"lingerMs"`
	includeSelf        bool   `json:"includeSelf"`
	filterRelation     string `json:"filterRelation"`
	maxTargets         int32  `json:"maxTargets"`
	disableOnOwnerDead bool   `json:"disableOnOwnerDead"`
	disableOnBreak     bool   `json:"disableOnBreak"`
	childEffectId      string `json:"childEffectId"`
}

type auraTable struct {
	rowLoader[uint32, *AuraElem] `in:"-"`
}

func (x *auraTable) afterLoad() error {
	var firstErr error
	x.Range(func(k uint32, v *AuraElem) bool {
		if strings.TrimSpace(v.GetName()) == "" || v.GetRadiusCm() <= 0 {
			firstErr = fmt.Errorf("aura %d has empty name or non-positive radiusCm", k)
			return false
		}
		if strings.TrimSpace(v.GetChildEffectId()) == "" {
			firstErr = fmt.Errorf("aura %d missing childEffectId", k)
			return false
		}
		return true
	})
	return firstErr
}

func (x *auraTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k uint32, v *AuraElem) bool {
		if root.CombatEffectTable == nil {
			firstErr = fmt.Errorf("aura %d requires CombatEffectTable", k)
			return false
		}
		child := root.CombatEffectTable.GetById(v.GetChildEffectId())
		if child == nil {
			firstErr = fmt.Errorf("aura %d references missing childEffectId %q", k, v.GetChildEffectId())
			return false
		}
		if child.GetDurationType() != CombatDurInfinite {
			firstErr = fmt.Errorf("aura %d childEffect %q must have durationType=%q, got %q", k, child.GetId(), CombatDurInfinite, child.GetDurationType())
			return false
		}
		// 去奶妈静态守卫：友方/小队光环严禁携带持续治疗或瞬时群奶算子（副本场景机关例外）
		rel := strings.TrimSpace(v.GetFilterRelation())
		isFriendlyAura := rel == CombatFilterParty || rel == CombatFilterFriendly
		if isFriendlyAura && !child.GetIsSceneMechanism() &&
			(child.GetInstantOpKind() == CombatOpHeal || child.GetPeriodicOpKind() == CombatOpHeal) {
			firstErr = fmt.Errorf("no-healer guard rejected friendly aura %d (%s) with heal child effect %q", k, v.GetName(), child.GetId())
			return false
		}
		return true
	})
	return firstErr
}
