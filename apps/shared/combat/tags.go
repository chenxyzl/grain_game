package combat

import "strings"

// GameplayTag 强类型层级游戏标签（支持父子前缀匹配，如 "state.cc.hard.stun" 匹配 "state.cc"）。
type GameplayTag string

const (
	// 控制与状态层级标签
	TagStateHitstun        GameplayTag = "state.hitstun"
	TagStateCC             GameplayTag = "state.cc"
	TagStateCCHard         GameplayTag = "state.cc.hard"
	TagStateCCSoft         GameplayTag = "state.cc.soft"
	TagStateCCDisplacement GameplayTag = "state.cc.displacement"

	TagStateStunned     GameplayTag = "state.cc.hard.stun"
	TagStateFrozen      GameplayTag = "state.cc.hard.freeze"
	TagStatePetrified   GameplayTag = "state.cc.hard.petrify"
	TagStateSleeping    GameplayTag = "state.cc.hard.sleep"
	TagStateKnockdown   GameplayTag = "state.cc.hard.knockdown"
	TagStateTaunted     GameplayTag = "state.cc.hard.taunt"
	TagStateFeared      GameplayTag = "state.cc.hard.fear"
	TagStateCharmed     GameplayTag = "state.cc.hard.charm"
	TagStatePolymorphed GameplayTag = "state.cc.hard.polymorph"
	TagStateSuppressed  GameplayTag = "state.cc.suppress"

	TagStateRooted   GameplayTag = "state.cc.soft.root"
	TagStateNoJump   GameplayTag = "state.cc.soft.no_jump"
	TagStateGrounded GameplayTag = "state.cc.soft.ground"
	TagStateSilenced GameplayTag = "state.cc.soft.silence"
	TagStateDisarmed GameplayTag = "state.cc.soft.disarm"
	TagStateBlinded  GameplayTag = "state.cc.soft.blind"
	TagStateSlowed   GameplayTag = "state.cc.soft.slow"

	TagStateKnockup   GameplayTag = "state.cc.displacement.knockup"
	TagStateAirSlam   GameplayTag = "state.cc.displacement.slam"
	TagStateKnockback GameplayTag = "state.cc.displacement.knockback"
	TagStatePulled    GameplayTag = "state.cc.displacement.pull"

	TagStateBroken       GameplayTag = "state.broken"
	TagStateStasis       GameplayTag = "state.stasis"
	TagStateInvulnerable GameplayTag = "state.invulnerable"
	TagStateCasting      GameplayTag = "state.casting"
	TagStateCombat       GameplayTag = "state.combat"

	// 特殊语义状态标签
	TagStatusAirborne   GameplayTag = "status.airborne"
	TagStatusFrozen     GameplayTag = "status.frozen"
	TagStatusExecutable GameplayTag = "status.executable"

	// 增益 / 减益 / 元素异常标签
	TagBuffBattleCry   GameplayTag = "buff.battle_cry"
	TagBuffShield      GameplayTag = "buff.shield"
	TagBuffUnstoppable GameplayTag = "state.buff.unstoppable"
	TagBuffParry         GameplayTag = "state.buff.parry"
	TagBuffEvade         GameplayTag = "state.buff.evade"
	TagBuffCounterThrust GameplayTag = "state.buff.counter.thrust"
	TagBuffCounterSweep  GameplayTag = "state.buff.counter.sweep"
	TagBuffCounterBurst  GameplayTag = "state.buff.counter.burst"
	TagBuffStealth     GameplayTag = "state.buff.stealth"
	TagBuffGuardLink   GameplayTag = "buff.guard_link"

	TagDebuffBleed            GameplayTag = "debuff.bleed"
	TagDebuffBurn             GameplayTag = "debuff.burn"
	TagDebuffAntiHeal         GameplayTag = "debuff.antiheal"
	TagDebuffConfusion        GameplayTag = "debuff.confusion"
	TagDebuffElementPrefix    GameplayTag = "debuff.element"
	TagDebuffElementFire      GameplayTag = "debuff.element.fire"
	TagDebuffElementFrost     GameplayTag = "debuff.element.frost"
	TagDebuffElementLightning GameplayTag = "debuff.element.lightning"
	TagDebuffElementShadow    GameplayTag = "debuff.element.shadow"

	// 免疫标签（支持单标签精细免疫）
	TagImmuneCC           GameplayTag = "immune.cc"
	TagImmuneDisplacement GameplayTag = "immune.displacement"
	TagImmuneSlow         GameplayTag = "immune.slow"
	TagImmuneFire         GameplayTag = "immune.fire"
	TagImmuneDamage       GameplayTag = "immune.damage"

	// 技能分类标签
	TagAbilityBasicAttack GameplayTag = "ability.basic_attack"
	TagAbilityMovement    GameplayTag = "ability.movement"
	TagAbilityCleanse     GameplayTag = "ability.cleanse"
	TagAbilityHeavyHit    GameplayTag = "ability.heavy_hit"
	TagAbilityElementFire GameplayTag = "ability.element.fire"

	// GW2 风格领域与终结技标签
	TagFieldFire          GameplayTag = "field.fire"
	TagFieldIce           GameplayTag = "field.ice"
	TagFieldSmoke         GameplayTag = "field.smoke"
	TagZoneCorrupt        GameplayTag = "zone.corrupt"
	TagFinisherProjectile GameplayTag = "finisher.projectile"
	TagFinisherBlast      GameplayTag = "finisher.blast"
	TagFinisherWhirl      GameplayTag = "finisher.whirl"
)

// Matches 判断 t 是否等于 other 或为 other 的层级子标签。
func (t GameplayTag) Matches(other GameplayTag) bool {
	if t == other {
		return true
	}
	if other == "" {
		return false
	}
	return strings.HasPrefix(string(t), string(other)+".")
}

// TagContainer 归属单一 Unit 的无锁引用计数标签容器。
type TagContainer struct {
	counts map[GameplayTag]int
}

func (tc *TagContainer) Add(tag GameplayTag) {
	if tag == "" {
		return
	}
	if tc.counts == nil {
		tc.counts = make(map[GameplayTag]int)
	}
	tc.counts[tag]++
}

func (tc *TagContainer) Remove(tag GameplayTag) {
	if tc.counts == nil {
		return
	}
	if c := tc.counts[tag]; c <= 1 {
		delete(tc.counts, tag)
	} else {
		tc.counts[tag] = c - 1
	}
}

func (tc *TagContainer) HasTag(target GameplayTag) bool {
	if tc == nil || len(tc.counts) == 0 || target == "" {
		return false
	}
	if tc.counts[target] > 0 {
		return true
	}
	for held, cnt := range tc.counts {
		if cnt > 0 && held.Matches(target) {
			return true
		}
	}
	return false
}

func (tc *TagContainer) HasAny(tags []GameplayTag) bool {
	for _, t := range tags {
		if tc.HasTag(t) {
			return true
		}
	}
	return false
}

// CountDistinctWithPrefix 统计容器内匹配 prefix 的去重子标签数（用于仁王混沌双属性异常检测）。
func (tc *TagContainer) CountDistinctWithPrefix(prefix GameplayTag) int {
	if tc == nil || len(tc.counts) == 0 || prefix == "" {
		return 0
	}
	n := 0
	for held, cnt := range tc.counts {
		if cnt > 0 && held != prefix && held.Matches(prefix) {
			n++
		}
	}
	return n
}

func (tc *TagContainer) Clear() {
	clear(tc.counts)
}
