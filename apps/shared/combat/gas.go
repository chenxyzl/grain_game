package combat

import (
	"errors"
	"strings"
	"time"

	"grain_game/apps/shared/world"
)

// GameplayTag is a strongly-typed hierarchical gameplay state/effect tag (GAS pattern).
type GameplayTag string

const (
	TagStateCC           GameplayTag = "state.cc"
	TagStateStunned      GameplayTag = "state.cc.stunned"
	TagStateSilenced     GameplayTag = "state.cc.silenced"
	TagStateRooted       GameplayTag = "state.cc.rooted"
	TagStateInvulnerable GameplayTag = "state.invulnerable"
	TagStateCasting      GameplayTag = "state.casting"

	TagBuffBattleCry GameplayTag = "buff.battle_cry"
	TagBuffShield    GameplayTag = "buff.shield"
	TagDebuffBleed   GameplayTag = "debuff.bleed"
	TagDebuffBurn    GameplayTag = "debuff.burn"

	TagImmuneControl GameplayTag = "immune.cc"
	TagImmuneFire    GameplayTag = "immune.fire"
	TagImmuneDamage  GameplayTag = "immune.damage"
)

// Matches reports whether t equals other or is a hierarchical child of other (e.g. "state.cc.stunned" matches "state.cc").
func (t GameplayTag) Matches(other GameplayTag) bool {
	if t == other {
		return true
	}
	return strings.HasPrefix(string(t), string(other)+".")
}

// StackPolicy defines how re-applying the same GameplayEffect behaves.
type StackPolicy uint8

const (
	StackPolicyNone    StackPolicy = iota // Independent instances
	StackPolicyRefresh                    // Single stack; refreshes duration
	StackPolicyAdd                        // Increments stacks up to MaxStacks and refreshes duration
)

// CastPhase tracks the GAS 3-phase skill execution lifecycle (Windup -> Impact -> Recovery).
type CastPhase uint8

const (
	CastPhaseIdle CastPhase = iota
	CastPhaseWindup
	CastPhaseRecovery
	CastPhaseInterrupted
)

var (
	ErrBlockedByTag     = errors.New("action blocked by gameplay tag")
	ErrAlreadyCasting   = errors.New("caster is already executing a skill")
	ErrLineOfSightBlock = errors.New("target blocked by 3d line of sight")
)

// GameplayEffectDef is a data-driven GAS effect template (buff/debuff/CC/DoT/HoT/immunity/dispel).
type GameplayEffectDef struct {
	EffectID       string
	GrantedTags    []GameplayTag
	CancelTags     []GameplayTag // Automatically dispels existing effects matching any of these tags
	BlockedByImm   []GameplayTag // Target holding any of these tags is immune to this effect
	Duration       time.Duration
	TickPeriod     time.Duration // >0 triggers periodic DoT/HoT ticks
	PeriodicDamage int32
	PeriodicHeal   int32
	AttackDelta    int32
	DefenseDelta   int32
	StackPolicy    StackPolicy
	MaxStacks      int32
}

// ActiveEffect is a live GAS GameplayEffect instance attached to a Unit.
type ActiveEffect struct {
	Def        GameplayEffectDef
	SourceID   world.ID
	Stacks     int32
	ExpiresAt  time.Time
	NextTickAt time.Time
}

// ActiveCast tracks an in-flight multi-phase skill cast (Windup -> Impact -> Recovery).
type ActiveCast struct {
	CastID     string
	SkillID    uint32
	TargetID   world.ID
	Phase      CastPhase
	StartedAt  time.Time
	ImpactAt   time.Time
	RecoveryAt time.Time
	ClientRTT  time.Duration
	Impacted   bool
}

// TagContainer is a lock-free reference-counted gameplay tag bag owned by a single Unit.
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

// ApplyEffect applies a data-driven GameplayEffectDef onto target with immunity, stacking, and mutual-exclusion dispel.
func (c *Engine) ApplyEffect(sourceID, targetID world.ID, def GameplayEffectDef, now time.Time) (applied bool, err error) {
	target, ok := c.units[targetID]
	if !ok {
		return false, ErrUnitNotFound
	}
	if target.Dead {
		return false, ErrInvalidTarget
	}
	c.pruneExpiredEffects(target, now)

	// Immunity check.
	if len(def.BlockedByImm) > 0 && target.Tags.HasAny(def.BlockedByImm) {
		return false, nil
	}

	// Mutual exclusion / dispel cancel tags.
	if len(def.CancelTags) > 0 {
		for _, ct := range def.CancelTags {
			c.DispelByTag(targetID, ct)
		}
	}

	// Stacking / refresh check.
	if def.StackPolicy != StackPolicyNone && def.EffectID != "" {
		for i := range target.Effects {
			ef := &target.Effects[i]
			if ef.Def.EffectID == def.EffectID {
				ef.ExpiresAt = now.Add(def.Duration)
				if def.StackPolicy == StackPolicyAdd {
					maxS := def.MaxStacks
					if maxS <= 0 {
						maxS = 1
					}
					if ef.Stacks < maxS {
						ef.Stacks++
					}
				}
				return true, nil
			}
		}
	}

	inst := ActiveEffect{
		Def:       def,
		SourceID:  sourceID,
		Stacks:    1,
		ExpiresAt: now.Add(def.Duration),
	}
	if def.TickPeriod > 0 {
		inst.NextTickAt = now.Add(def.TickPeriod)
	}
	for _, tag := range def.GrantedTags {
		target.Tags.Add(tag)
	}
	target.Effects = append(target.Effects, inst)

	// Interrupt active casting if newly granted CC tag interrupts the cast.
	if target.ActiveCast != nil && target.ActiveCast.Phase == CastPhaseWindup {
		if sk, exists := c.skills[target.ActiveCast.SkillID]; exists && sk.InterruptibleByCC && target.Tags.HasTag(TagStateCC) {
			c.interruptActiveCast(target)
		}
	}
	return true, nil
}

// DispelByTag removes all active effects on targetID that grant any tag matching tag.
func (c *Engine) DispelByTag(targetID world.ID, tag GameplayTag) int {
	target, ok := c.units[targetID]
	if !ok || len(target.Effects) == 0 {
		return 0
	}
	removed := 0
	kept := target.Effects[:0]
	for _, ef := range target.Effects {
		matched := false
		for _, gt := range ef.Def.GrantedTags {
			if gt.Matches(tag) {
				matched = true
				break
			}
		}
		if matched {
			for _, gt := range ef.Def.GrantedTags {
				target.Tags.Remove(gt)
			}
			removed++
		} else {
			kept = append(kept, ef)
		}
	}
	target.Effects = kept
	return removed
}

func (c *Engine) pruneExpiredEffects(u *Unit, now time.Time) {
	if len(u.Effects) == 0 {
		return
	}
	kept := u.Effects[:0]
	for _, ef := range u.Effects {
		if !ef.ExpiresAt.IsZero() && !now.Before(ef.ExpiresAt) {
			for _, gt := range ef.Def.GrantedTags {
				u.Tags.Remove(gt)
			}
			continue
		}
		kept = append(kept, ef)
	}
	u.Effects = kept
}

func (c *Engine) interruptActiveCast(u *Unit) {
	if u == nil || u.ActiveCast == nil {
		return
	}
	u.ActiveCast.Phase = CastPhaseInterrupted
	u.Tags.Remove(TagStateCasting)
	u.ActiveCast = nil
}

// OnUnitMoved notifies GAS that unit moved, interrupting windup casts marked InterruptibleByMove.
func (c *Engine) OnUnitMoved(id world.ID) {
	u, ok := c.units[id]
	if !ok || u.ActiveCast == nil || u.ActiveCast.Phase != CastPhaseWindup {
		return
	}
	if sk, exists := c.skills[u.ActiveCast.SkillID]; exists && sk.InterruptibleByMove {
		c.interruptActiveCast(u)
	}
}

// BeginCast initiates a GAS 3-phase skill execution (Windup -> Impact -> Recovery).
// When SkillDef.WindupDuration <= 0, the impact resolves immediately and returns (*CastResult, nil).
// When WindupDuration > 0, enters CastPhaseWindup and returns (nil, nil); subsequent TickGAS(now) executes the impact frame.
func (c *Engine) BeginCast(casterID world.ID, skillID uint32, castID string, clientRTT time.Duration, now time.Time) (*CastResult, error) {
	caster, ok := c.units[casterID]
	if !ok {
		return nil, ErrUnitNotFound
	}
	if caster.Dead {
		return nil, ErrCasterDead
	}
	c.pruneExpiredEffects(caster, now)
	if caster.ActiveCast != nil && (caster.ActiveCast.Phase == CastPhaseWindup || caster.ActiveCast.Phase == CastPhaseRecovery) {
		return nil, ErrAlreadyCasting
	}
	def, ok := c.skills[skillID]
	if !ok {
		return nil, ErrSkillNotFound
	}
	if !caster.Learned[skillID] {
		return nil, ErrSkillNotLearned
	}
	if len(def.BlockedByTags) > 0 && caster.Tags.HasAny(def.BlockedByTags) {
		return nil, ErrBlockedByTag
	}
	if castID != "" && caster.SeenCasts[castID] {
		return nil, ErrDuplicateCast
	}
	if readyAt, ok := caster.Cooldowns[skillID]; ok && now.Before(readyAt) {
		return nil, ErrOnCooldown
	}

	if def.WindupDuration <= 0 {
		res, err := c.CastSkillWithLagComp(casterID, skillID, castID, clientRTT, now)
		if err != nil {
			return nil, err
		}
		if def.RecoveryDuration > 0 {
			caster.ActiveCast = &ActiveCast{
				CastID:     castID,
				SkillID:    skillID,
				TargetID:   res.TargetID,
				Phase:      CastPhaseRecovery,
				StartedAt:  now,
				ImpactAt:   now,
				RecoveryAt: now.Add(def.RecoveryDuration),
				ClientRTT:  clientRTT,
				Impacted:   true,
			}
			caster.Tags.Add(TagStateCasting)
		}
		return res, nil
	}

	var targetID world.ID
	if def.SelfOnly {
		targetID = casterID
	} else {
		if caster.Target == nil {
			return nil, ErrInvalidTarget
		}
		targetID = *caster.Target
	}
	caster.ActiveCast = &ActiveCast{
		CastID:     castID,
		SkillID:    skillID,
		TargetID:   targetID,
		Phase:      CastPhaseWindup,
		StartedAt:  now,
		ImpactAt:   now.Add(def.WindupDuration),
		RecoveryAt: now.Add(def.WindupDuration + def.RecoveryDuration),
		ClientRTT:  clientRTT,
	}
	caster.Tags.Add(TagStateCasting)
	return nil, nil
}

// TickGAS advances all periodic GameplayEffects (DoT/HoT), expires stale effects, and executes
// windup-completed impact frames and recovery completions at server time now.
func (c *Engine) TickGAS(now time.Time) []*CastResult {
	var impacts []*CastResult
	for _, u := range c.units {
		if u == nil {
			continue
		}
		c.pruneExpiredEffects(u, now)

		// Process periodic DoT / HoT effects.
		if !u.Dead && len(u.Effects) > 0 {
			for i := range u.Effects {
				ef := &u.Effects[i]
				if ef.Def.TickPeriod <= 0 || ef.NextTickAt.IsZero() {
					continue
				}
				for !now.Before(ef.NextTickAt) && (ef.ExpiresAt.IsZero() || !ef.NextTickAt.After(ef.ExpiresAt)) {
					if ef.Def.PeriodicHeal > 0 {
						u.Stats.CurrentHP = min(u.Stats.MaxHP, u.Stats.CurrentHP+ef.Def.PeriodicHeal*ef.Stacks)
					}
					if ef.Def.PeriodicDamage > 0 && !u.Tags.HasTag(TagImmuneDamage) && !u.Tags.HasTag(TagStateInvulnerable) {
						dmg := ef.Def.PeriodicDamage * ef.Stacks
						u.Stats.CurrentHP -= dmg
						if u.Stats.CurrentHP <= 0 {
							u.Stats.CurrentHP = 0
							u.Dead = true
							c.interruptActiveCast(u)
							break
						}
					}
					ef.NextTickAt = ef.NextTickAt.Add(ef.Def.TickPeriod)
				}
			}
		}

		// Advance ActiveCast state machine (Windup -> Impact -> Recovery -> Idle).
		ac := u.ActiveCast
		if ac == nil {
			continue
		}
		if u.Dead {
			c.interruptActiveCast(u)
			continue
		}
		if ac.Phase == CastPhaseWindup && !now.Before(ac.ImpactAt) {
			ac.Impacted = true
			res, err := c.CastSkillWithLagComp(u.ID, ac.SkillID, ac.CastID, ac.ClientRTT, now)
			if err == nil && res != nil {
				impacts = append(impacts, res)
			}
			if ac.RecoveryAt.After(now) {
				ac.Phase = CastPhaseRecovery
			} else {
				u.Tags.Remove(TagStateCasting)
				u.ActiveCast = nil
			}
			continue
		}
		if ac.Phase == CastPhaseRecovery && !now.Before(ac.RecoveryAt) {
			u.Tags.Remove(TagStateCasting)
			u.ActiveCast = nil
		}
	}
	return impacts
}
