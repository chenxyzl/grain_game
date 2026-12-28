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

	// P6 M02 5/10/20 人 × 普通/英雄 去奶妈机制团本与多阶段 Boss AI 配表常量
	RaidSize5      = int32(5)
	RaidSize10     = int32(10)
	RaidSize20     = int32(20)
	RaidDiffNormal = "normal"
	RaidDiffHeroic = "heroic"

	BossMechBurst       = "burst"        // 红光危招连打（可用卸势弹反/霸体/闪避应对）
	BossMechGaze        = "gaze"         // FF14 风格看眼（背对 Boss 躲避）
	BossMechTether      = "tether"       // 双端连线（需副 T 穿线抢断或拉断）
	BossMechSplit       = "split"        // 集合分摊（需队友集合分摊巨额伤害）
	BossMechCorruptZone = "corrupt_zone" // 铺设常世领域（需残心 ZonePurge 净化）
	BossMechShieldWall  = "shield_wall"  // 护盾屏障（需交互破盾符柱机关破盾削韧）

	RaidMechHealSpring  = "heal_spring"  // 灵泉晶柱（显式 isSceneMechanism=true 有限回血，去奶妈合规）
	RaidMechBreakPillar = "break_pillar" // 破盾符柱（削减 Boss 护盾与定力条触发破防处决）

	// P6 M03 装备打造、强化精炼与随机词条配表常量
	EffectPrefixAffix   = "eff_affix_"
	ForgePoolWeapon     = "weapon"
	ForgePoolArmor      = "armor"
	ForgePoolBoots      = "boots"
	ForgePoolAccessory  = "accessory"
	MaxItemEnhanceLevel = int32(15)
	MaxItemAffixSlots   = int32(3)
	MaxEnhanceBlessing  = int32(100)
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
