package table

import (
	"fmt"
	"strings"
)

// AcupointElem 定义剑三式心法奇穴（1..6 重，每重 1..3 选 1 互斥，绑定 eff_acupoint_* 无限效果）。
type AcupointElem struct {
	id          string `json:"id"`
	martialId   string `json:"martialId"`
	tier        int32  `json:"tier"`
	slotIndex   int32  `json:"slotIndex"`
	name        string `json:"name"`
	description string `json:"description"`
	effectId    string `json:"effectId"`
}

type acupointTable struct {
	rowLoader[string, *AcupointElem] `in:"-"`
}

func (x *acupointTable) afterLoad() error {
	seenSlots := make(map[string]string)
	var firstErr error
	x.Range(func(k string, v *AcupointElem) bool {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("acupoint %q has empty id or name", k)
			return false
		}
		if v.GetTier() < AcupointMinTier || v.GetTier() > AcupointMaxTier {
			firstErr = fmt.Errorf("acupoint %q tier %d out of range [%d..%d]", k, v.GetTier(), AcupointMinTier, AcupointMaxTier)
			return false
		}
		if v.GetSlotIndex() < AcupointMinSlot || v.GetSlotIndex() > AcupointMaxSlot {
			firstErr = fmt.Errorf("acupoint %q slotIndex %d out of range [%d..%d]", k, v.GetSlotIndex(), AcupointMinSlot, AcupointMaxSlot)
			return false
		}
		martialID := strings.TrimSpace(v.GetMartialId())
		sk := fmt.Sprintf("%s:%d:%d", martialID, v.GetTier(), v.GetSlotIndex())
		if prev, dup := seenSlots[sk]; dup {
			firstErr = fmt.Errorf("acupoint %q duplicates slot (%s) already owned by %q", k, sk, prev)
			return false
		}
		seenSlots[sk] = k
		eid := strings.TrimSpace(v.GetEffectId())
		if !strings.HasPrefix(eid, EffectPrefixAcupoint) {
			firstErr = fmt.Errorf("acupoint %q effectId %q must start with %q", k, eid, EffectPrefixAcupoint)
			return false
		}
		return true
	})
	return firstErr
}

func (x *acupointTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k string, v *AcupointElem) bool {
		if root.MartialTable == nil || root.MartialTable.GetById(strings.TrimSpace(v.GetMartialId())) == nil {
			firstErr = fmt.Errorf("acupoint %q references missing martialId %q", k, v.GetMartialId())
			return false
		}
		if root.CombatEffectTable == nil {
			firstErr = fmt.Errorf("acupoint %q requires CombatEffectTable", k)
			return false
		}
		ef := root.CombatEffectTable.GetById(strings.TrimSpace(v.GetEffectId()))
		if ef == nil {
			firstErr = fmt.Errorf("acupoint %q references missing combat effect %q", k, v.GetEffectId())
			return false
		}
		if ef.GetDurationType() != CombatDurInfinite {
			firstErr = fmt.Errorf("acupoint %q effect %q must have durationType=%q, got %q", k, ef.GetId(), CombatDurInfinite, ef.GetDurationType())
			return false
		}
		return true
	})
	return firstErr
}
