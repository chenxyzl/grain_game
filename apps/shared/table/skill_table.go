package table

import (
	"fmt"
	"strings"
)

type SkillElem struct {
	id                    uint32 `json:"id"`
	name                  string `json:"name"`
	castMode              string `json:"castMode"`
	school                string `json:"school"`
	attackForm            string `json:"attackForm"`
	abilityTags           string `json:"abilityTags"`
	rangeCm               int32  `json:"rangeCm"`
	cooldownMs            int32  `json:"cooldownMs"`
	staminaCost           int32  `json:"staminaCost"`
	openKiPulse           bool   `json:"openKiPulse"`
	empowerCost           int32  `json:"empowerCost"`
	poiseDamage           int32  `json:"poiseDamage"`
	selfOnly              bool   `json:"selfOnly"`
	windupMs              int32  `json:"windupMs"`
	cancelWindowMs        int32  `json:"cancelWindowMs"`
	recoveryMs            int32  `json:"recoveryMs"`
	hitstopMs             int32  `json:"hitstopMs"`
	interruptibleByMove   bool   `json:"interruptibleByMove"`
	interruptibleByCC     bool   `json:"interruptibleByCC"`
	requireLOS            bool   `json:"requireLOS"`
	deliverySpec          string `json:"deliverySpec"`
	hitEffectIds          string `json:"hitEffectIds"`
	selfEffectIds         string `json:"selfEffectIds"`
	empoweredHitEffectIds string `json:"empoweredHitEffectIds"`
}

type skillTable struct {
	rowLoader[uint32, *SkillElem] `in:"-"`
}

func (x *skillTable) afterLoad() error {
	var firstErr error
	x.Range(func(k uint32, v *SkillElem) bool {
		if strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("skill %d has empty name", k)
			return false
		}
		if v.GetRangeCm() < 0 || v.GetCooldownMs() < 0 || v.GetWindupMs() < 0 || v.GetRecoveryMs() < 0 || v.GetStaminaCost() < 0 {
			firstErr = fmt.Errorf("skill %d has negative range/timing/stamina field", k)
			return false
		}
		return true
	})
	return firstErr
}

func (x *skillTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k uint32, v *SkillElem) bool {
		if root.CombatEffectTable == nil {
			firstErr = fmt.Errorf("skill %d requires CombatEffectTable", k)
			return false
		}
		checkRefs := func(ids []string, isHit bool) bool {
			for _, eid := range ids {
				ef := root.CombatEffectTable.GetById(eid)
				if ef == nil {
					firstErr = fmt.Errorf("skill %d (%s) references missing combat effect %q", k, v.GetName(), eid)
					return false
				}
				// 去奶妈静态守卫：非 SelfOnly 技能严禁对队友/他者施加常规 Heal 效果（副本场景机关例外）
				if isHit && !v.GetSelfOnly() && !ef.GetIsSceneMechanism() &&
					(ef.GetInstantOpKind() == CombatOpHeal || ef.GetPeriodicOpKind() == CombatOpHeal) {
					firstErr = fmt.Errorf("no-healer guard rejected skill %d (%s) applying heal effect %q to non-self targets", k, v.GetName(), eid)
					return false
				}
			}
			return true
		}
		if !checkRefs(splitCSVTrim(v.GetHitEffectIds()), true) {
			return false
		}
		if !checkRefs(splitCSVTrim(v.GetSelfEffectIds()), false) {
			return false
		}
		if !checkRefs(splitCSVTrim(v.GetEmpoweredHitEffectIds()), true) {
			return false
		}
		return true
	})
	return firstErr
}
