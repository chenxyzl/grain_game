package table

import (
	"fmt"
	"strings"
)

// 战斗配表强类型字符串常量（供 table 校验与 combat 目录编译共享单一数据源）。
const (
	CombatDurInstant  = "instant"
	CombatDurTimed    = "timed"
	CombatDurInfinite = "infinite"

	CombatOpDamage        = "damage"
	CombatOpHeal          = "heal"
	CombatOpShield        = "shield"
	CombatOpPoiseDamage   = "poise_damage"
	CombatOpDispel        = "dispel"
	CombatOpDismount      = "dismount"
	CombatOpSchoolLockout = "school_lockout"

	CombatFilterEnemy    = "enemy"
	CombatFilterFriendly = "friendly"
	CombatFilterParty    = "party"
	CombatFilterSelf     = "self"
	CombatFilterAny      = "any"

	ReactionTypeUnitTags     = "unit_tags"
	ReactionTypeZoneDelivery = "zone_delivery"

	CombatSkillModExtraHitPrefix  = "extra_hit:"
	CombatSkillModExtraSelfPrefix = "extra_self:"

	// P6 M01 门派/心法/奇穴配表常量（严禁去奶妈红线外定位与魔法字面量）
	MartialRoleTank      = "T"
	MartialRoleDPS       = "D"
	EffectPrefixAcupoint = "eff_acupoint_"
	AcupointMinTier      = int32(1)
	AcupointMaxTier      = int32(6)
	AcupointMinSlot      = int32(1)
	AcupointMaxSlot      = int32(3)
)

type StatePresetElem struct {
	id                 string `json:"id"`
	name               string `json:"name"`
	actionFlags        uint64 `json:"actionFlags"`
	defenseFlags       uint64 `json:"defenseFlags"`
	behavior           uint8  `json:"behavior"`
	cueAnim            uint8  `json:"cueAnim"`
	grantedTags        string `json:"grantedTags"`
	drGroup            uint8  `json:"drGroup"`
	affectedByTenacity bool   `json:"affectedByTenacity"`
	dispelCategory     uint8  `json:"dispelCategory"`
	dispelLevel        uint8  `json:"dispelLevel"`
}

type statePresetTable struct {
	rowLoader[string, *StatePresetElem] `in:"-"`
}

func (x *statePresetTable) afterLoad() error {
	var firstErr error
	x.Range(func(k string, v *StatePresetElem) bool {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("state preset %q has empty id or name", k)
			return false
		}
		return true
	})
	return firstErr
}

func (x *statePresetTable) check(_ *Table) error { return nil }
