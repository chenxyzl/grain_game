package scene

import (
	"errors"
	"math"
	"sync"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

var (
	ErrUnitNotFound    = errors.New("combat unit not found")
	ErrSkillNotFound   = errors.New("skill not defined")
	ErrSkillNotLearned = errors.New("skill not learned")
	ErrCasterDead      = errors.New("caster is dead")
	ErrInvalidTarget   = errors.New("invalid or dead target")
	ErrOutOfRange      = errors.New("target out of skill range")
	ErrOnCooldown      = errors.New("skill is on cooldown")
	ErrDuplicateCast   = errors.New("duplicate cast request")
	ErrNotDead         = errors.New("unit is not dead")
)

type SkillDef struct {
	SkillID         uint32
	Name            string
	RangeCm         int32
	Cooldown        time.Duration
	BaseDamage      int32
	HealAmount      int32
	BuffAttackBonus int32
	BuffDuration    time.Duration
	SelfOnly        bool
}

type ActiveBuff struct {
	SkillID     uint32
	AttackBonus int32
	ExpiresAt   time.Time
}

type CombatUnit struct {
	ID        world.ID
	Pos       world.Point
	Stats     AvatarStats
	Learned   map[uint32]bool
	Target    *world.ID
	Cooldowns map[uint32]time.Time
	Buffs     []ActiveBuff
	SeenCasts map[string]bool
	Dead      bool
}

type CastResult struct {
	CasterID    world.ID
	TargetID    world.ID
	SkillID     uint32
	Damage      int32
	Healed      int32
	TargetHP    int32
	TargetDead  bool
	BuffApplied bool
}

// CombatEngine executes authoritative skill learning, targeting, casting, buffs,
// cooldowns, damage, death, and respawn inside a Region/Scene.
type CombatEngine struct {
	mu     sync.Mutex
	skills map[uint32]SkillDef
	units  map[world.ID]*CombatUnit
}

func NewCombatEngine() *CombatEngine {
	return &CombatEngine{
		skills: make(map[uint32]SkillDef),
		units:  make(map[world.ID]*CombatUnit),
	}
}

func (c *CombatEngine) RegisterSkill(def SkillDef) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.skills[def.SkillID] = def
}

func (c *CombatEngine) UpsertUnit(id world.ID, pos world.Point, snap *pbi.AttrSnapshot) *CombatUnit {
	c.mu.Lock()
	defer c.mu.Unlock()
	u, ok := c.units[id]
	if !ok {
		u = &CombatUnit{
			ID:        id,
			Learned:   make(map[uint32]bool),
			Cooldowns: make(map[uint32]time.Time),
			SeenCasts: make(map[string]bool),
		}
		c.units[id] = u
	}
	u.Pos = pos
	if snap != nil {
		u.Stats.ApplySnapshot(snap)
	}
	return u
}

func (c *CombatEngine) SetPosition(id world.ID, pos world.Point) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if u, ok := c.units[id]; ok {
		u.Pos = pos
	}
}

func (c *CombatEngine) LearnSkill(id world.ID, skillID uint32) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.skills[skillID]; !ok {
		return ErrSkillNotFound
	}
	u, ok := c.units[id]
	if !ok {
		return ErrUnitNotFound
	}
	u.Learned[skillID] = true
	return nil
}

func (c *CombatEngine) SelectTarget(id, targetID world.ID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	u, ok := c.units[id]
	if !ok {
		return ErrUnitNotFound
	}
	if _, ok := c.units[targetID]; !ok {
		return ErrInvalidTarget
	}
	t := targetID
	u.Target = &t
	return nil
}

func (c *CombatEngine) CastSkill(casterID world.ID, skillID uint32, castID string, now time.Time) (*CastResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	caster, ok := c.units[casterID]
	if !ok {
		return nil, ErrUnitNotFound
	}
	if caster.Dead {
		return nil, ErrCasterDead
	}
	def, ok := c.skills[skillID]
	if !ok {
		return nil, ErrSkillNotFound
	}
	if !caster.Learned[skillID] {
		return nil, ErrSkillNotLearned
	}
	if castID != "" {
		if caster.SeenCasts[castID] {
			return nil, ErrDuplicateCast
		}
	}
	if readyAt, ok := caster.Cooldowns[skillID]; ok && now.Before(readyAt) {
		return nil, ErrOnCooldown
	}

	var target *CombatUnit
	if def.SelfOnly {
		target = caster
	} else {
		if caster.Target == nil {
			return nil, ErrInvalidTarget
		}
		target = c.units[*caster.Target]
		if target == nil || target.Dead {
			return nil, ErrInvalidTarget
		}
		dist := math.Hypot(float64(target.Pos.X-caster.Pos.X), float64(target.Pos.Y-caster.Pos.Y))
		if dist > float64(def.RangeCm) {
			return nil, ErrOutOfRange
		}
	}

	if castID != "" {
		caster.SeenCasts[castID] = true
	}
	if def.Cooldown > 0 {
		caster.Cooldowns[skillID] = now.Add(def.Cooldown)
	}

	res := &CastResult{
		CasterID: casterID,
		TargetID: target.ID,
		SkillID:  skillID,
	}

	// Prune expired buffs & sum active attack bonus
	effAttack := caster.Stats.Attack()
	kept := caster.Buffs[:0]
	for _, b := range caster.Buffs {
		if now.Before(b.ExpiresAt) {
			kept = append(kept, b)
			effAttack += b.AttackBonus
		}
	}
	caster.Buffs = kept

	if def.BuffDuration > 0 {
		target.Buffs = append(target.Buffs, ActiveBuff{
			SkillID:     skillID,
			AttackBonus: def.BuffAttackBonus,
			ExpiresAt:   now.Add(def.BuffDuration),
		})
		res.BuffApplied = true
	}
	if def.HealAmount > 0 {
		before := target.Stats.CurrentHP()
		after := target.Stats.Heal(def.HealAmount)
		res.Healed = after - before
	}
	if def.BaseDamage > 0 {
		dmg := def.BaseDamage + effAttack - target.Stats.Defense()
		if dmg < 1 {
			dmg = 1
		}
		after := target.Stats.TakeDamage(dmg)
		res.Damage = dmg
		res.TargetHP = after
		if after <= 0 {
			target.Dead = true
			res.TargetDead = true
		}
	} else {
		res.TargetHP = target.Stats.CurrentHP()
	}
	return res, nil
}

func (c *CombatEngine) Respawn(id world.ID, spawnPos world.Point) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	u, ok := c.units[id]
	if !ok {
		return ErrUnitNotFound
	}
	if !u.Dead {
		return ErrNotDead
	}
	u.Dead = false
	u.Pos = spawnPos
	u.Buffs = nil
	u.Stats.Heal(u.Stats.MaxHP())
	return nil
}

func (c *CombatEngine) UnitStatus(id world.ID) (hp, maxHP int32, dead bool, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	u, exists := c.units[id]
	if !exists {
		return 0, 0, false, false
	}
	return u.Stats.CurrentHP(), u.Stats.MaxHP(), u.Dead, true
}
