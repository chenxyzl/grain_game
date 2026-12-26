// Package combat 提供共享的技能、增益 Buff、冷却、伤害、阵营/安全区 PvP 守卫、敌对 NPC 反击与死亡复活规则。
// Engine 由单一 World CombatActor 独占持有，天然无锁。
package combat

import (
	"errors"
	"math"
	"time"

	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
)

const (
	FactionDawn    uint32 = 1 // 守望联盟 (Blue)
	FactionEmber   uint32 = 2 // 灰烬部落 (Red)
	FactionHostile uint32 = 3 // 敌对野外单位 (Orange-Red)
)

var (
	ErrUnitNotFound    = errors.New("combat unit not found")
	ErrSkillNotFound   = errors.New("skill not defined")
	ErrSkillNotLearned = errors.New("skill not learned")
	ErrCasterDead      = errors.New("caster is dead")
	ErrInvalidTarget   = errors.New("invalid or dead target")
	ErrFriendlyTarget  = errors.New("cannot attack friendly faction")
	ErrSafeZoneNoPvP   = errors.New("pvp disabled in safe zone")
	ErrOutOfRange      = errors.New("target out of skill range")
	ErrOnCooldown      = errors.New("skill is on cooldown")
	ErrDuplicateCast   = errors.New("duplicate cast request")
	ErrNotDead         = errors.New("unit is not dead")
	ErrFullHP          = errors.New("unit is already at full hp")
)

type UnitStats struct {
	MaxHP     int32
	CurrentHP int32
	Attack    int32
	Defense   int32
}

type SkillDef struct {
	SkillID             uint32
	Name                string
	RangeCm             int32
	Cooldown            time.Duration
	BaseDamage          int32
	HealAmount          int32
	BuffAttackBonus     int32
	BuffDuration        time.Duration
	SelfOnly            bool
	WindupDuration      time.Duration
	RecoveryDuration    time.Duration
	InterruptibleByMove bool
	InterruptibleByCC   bool
	RequireLOS          bool
	BlockedByTags       []GameplayTag
	Effects             []GameplayEffectDef
}

type ActiveBuff struct {
	SkillID     uint32
	AttackBonus int32
	ExpiresAt   time.Time
}

type Unit struct {
	ID         world.ID
	Pos        world.Point
	Z          int32
	Stats      UnitStats
	Faction    uint32
	InSafeZone bool
	Learned    map[uint32]bool
	Target     *world.ID
	Cooldowns  map[uint32]time.Time
	Buffs      []ActiveBuff
	Tags       TagContainer
	Effects    []ActiveEffect
	ActiveCast *ActiveCast
	SeenCasts  map[string]bool
	Dead       bool
}

type CastResult struct {
	CasterID      world.ID
	TargetID      world.ID
	SkillID       uint32
	Damage        int32
	Healed        int32
	TargetHP      int32
	TargetMaxHP   int32
	TargetDead    bool
	BuffApplied   bool
	CasterHP      int32
	CasterMaxHP   int32
	CounterDamage int32
	CasterDead    bool
}

type Engine struct {
	skills  map[uint32]SkillDef
	units   map[world.ID]*Unit
	rewind  *RewindBuffer
	navMesh *world.NavMesh
}

func NewEngine() *Engine {
	return &Engine{
		skills: make(map[uint32]SkillDef),
		units:  make(map[world.ID]*Unit),
		rewind: NewRewindBuffer(),
	}
}

// SetNavMesh attaches a 3D NavMesh used for 3D Line-of-Sight (LOS) skill checks.
func (c *Engine) SetNavMesh(nm *world.NavMesh) {
	c.navMesh = nm
}

// Rewind exposes the 500ms fixed-tick history buffer owned by this Engine.
func (c *Engine) Rewind() *RewindBuffer {
	if c.rewind == nil {
		c.rewind = NewRewindBuffer()
	}
	return c.rewind
}

// RecordHistoryFrame snapshots all unit positions into the 500ms lag-compensation ring at server time now.
func (c *Engine) RecordHistoryFrame(now time.Time) {
	rb := c.Rewind()
	for _, u := range c.units {
		if u == nil {
			continue
		}
		rb.Record(u.ID, u.Pos, u.Z, u.Dead, now)
	}
}

// NewDefaultEngine creates a pre-configured combat engine driven by the active Excel tables
// (table/技能.xlsx & table/怪物.xlsx) when loaded, falling back to canonical built-in defaults in minimal unit tests.
func NewDefaultEngine() *Engine {
	eng := NewEngine()
	loadedSkills := false
	loadedMonsters := false
	if tbl := table.Get(); tbl != nil {
		if tbl.SkillTable != nil {
			tbl.SkillTable.Range(func(_ uint32, elem *table.SkillElem) bool {
				if elem == nil {
					return true
				}
				loadedSkills = true
				eng.RegisterSkill(SkillDef{
					SkillID:             elem.GetId(),
					Name:                elem.GetName(),
					RangeCm:             elem.GetRangeCm(),
					Cooldown:            time.Duration(elem.GetCooldownMs()) * time.Millisecond,
					BaseDamage:          elem.GetBaseDamage(),
					HealAmount:          elem.GetHealAmount(),
					BuffAttackBonus:     elem.GetBuffAttackBonus(),
					BuffDuration:        time.Duration(elem.GetBuffDurationMs()) * time.Millisecond,
					SelfOnly:            elem.GetSelfOnly(),
					WindupDuration:      time.Duration(elem.GetWindupMs()) * time.Millisecond,
					RecoveryDuration:    time.Duration(elem.GetRecoveryMs()) * time.Millisecond,
					InterruptibleByMove: elem.GetInterruptibleByMove(),
					InterruptibleByCC:   elem.GetInterruptibleByCC(),
					RequireLOS:          elem.GetRequireLOS(),
				})
				return true
			})
		}
		if tbl.MonsterTable != nil {
			tbl.MonsterTable.Range(func(_ uint64, elem *table.MonsterElem) bool {
				if elem == nil {
					return true
				}
				loadedMonsters = true
				id := world.ID{Number: elem.GetId(), NPC: true}
				eng.UpsertUnit(id, world.Point{X: elem.GetSpawnX(), Y: elem.GetSpawnY()}, elem.GetMaxHp(), elem.GetAttack(), elem.GetDefense())
				eng.SetUnitFaction(id, elem.GetFaction())
				return true
			})
		}
	}
	if !loadedSkills {
		eng.RegisterSkill(SkillDef{SkillID: 1, Name: "Slash", RangeCm: 500, Cooldown: 1500 * time.Millisecond, BaseDamage: 120})
		eng.RegisterSkill(SkillDef{SkillID: 2, Name: "BattleCry", SelfOnly: true, Cooldown: 8 * time.Second, BuffAttackBonus: 40, BuffDuration: 8 * time.Second})
		eng.RegisterSkill(SkillDef{SkillID: 3, Name: "Mend", SelfOnly: true, Cooldown: 5 * time.Second, HealAmount: 200})
		eng.RegisterSkill(SkillDef{SkillID: 4, Name: "Pyroblast", RangeCm: 1200, Cooldown: 6 * time.Second, BaseDamage: 220, WindupDuration: 400 * time.Millisecond, RecoveryDuration: 200 * time.Millisecond, InterruptibleByMove: true, InterruptibleByCC: true, RequireLOS: true})
	}
	if !loadedMonsters {
		for i := uint64(1); i <= 8; i++ {
			pos := world.Point{X: int32(150 * i), Y: 0}
			eng.UpsertUnit(world.ID{Number: i, NPC: true}, pos, 240, 35, 5)
			eng.SetUnitFaction(world.ID{Number: i, NPC: true}, FactionHostile)
		}
	}
	return eng
}

func (c *Engine) RegisterSkill(def SkillDef) {
	c.skills[def.SkillID] = def
}

func (c *Engine) UpsertUnit(id world.ID, pos world.Point, maxHP, attack, defense int32) *Unit {
	u, ok := c.units[id]
	if !ok {
		faction := FactionDawn
		if id.NPC {
			faction = FactionHostile
		}
		u = &Unit{
			ID:        id,
			Stats:     UnitStats{MaxHP: maxHP, CurrentHP: maxHP, Attack: attack, Defense: defense},
			Faction:   faction,
			Learned:   make(map[uint32]bool),
			Cooldowns: make(map[uint32]time.Time),
			SeenCasts: make(map[string]bool),
		}
		c.units[id] = u
	} else {
		u.Stats.MaxHP = maxHP
		u.Stats.Attack = attack
		u.Stats.Defense = defense
		if u.Stats.CurrentHP > maxHP {
			u.Stats.CurrentHP = maxHP
		}
	}
	u.Pos = pos
	return u
}

func (c *Engine) UpdateUnitStats(id world.ID, maxHP, attack, defense int32) {
	u, ok := c.units[id]
	if !ok {
		return
	}
	u.Stats.MaxHP = maxHP
	u.Stats.Attack = attack
	u.Stats.Defense = defense
	if u.Stats.CurrentHP > maxHP {
		u.Stats.CurrentHP = maxHP
	}
}

func (c *Engine) SetUnitFaction(id world.ID, faction uint32) {
	u, ok := c.units[id]
	if !ok {
		return
	}
	if faction == 0 {
		if id.NPC {
			faction = FactionHostile
		} else {
			faction = FactionDawn
		}
	}
	u.Faction = faction
}

func (c *Engine) UpdateUnitPosition(id world.ID, pos world.Point, inSafeZone bool) {
	c.UpdateUnitPositionAt(id, pos, world.TerrainHeightCm(pos.X, pos.Y), inSafeZone, time.Now())
}

// UpdateUnitPositionAt updates unit 3D coordinates, notifies GAS movement interrupt, and records lag-comp history.
func (c *Engine) UpdateUnitPositionAt(id world.ID, pos world.Point, z int32, inSafeZone bool, at time.Time) {
	u, ok := c.units[id]
	if !ok {
		return
	}
	moved := u.Pos != pos || u.Z != z
	u.Pos = pos
	u.Z = z
	u.InSafeZone = inSafeZone
	if moved {
		c.OnUnitMoved(id)
	}
	c.Rewind().Record(id, pos, z, u.Dead, at)
}

func (c *Engine) LearnSkill(id world.ID, skillID uint32) error {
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

func (c *Engine) SelectTarget(id, targetID world.ID) error {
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

func (c *Engine) CastSkill(casterID world.ID, skillID uint32, castID string, now time.Time) (*CastResult, error) {
	return c.CastSkillWithLagComp(casterID, skillID, castID, 0, now)
}

// CastSkillWithLagComp executes a skill with optional 500ms server-rewind lag compensation
// (clamped to MaxLagCompensationWindow = 250ms), GAS tag gating/effects, and 3D NavMesh LOS checks.
func (c *Engine) CastSkillWithLagComp(casterID world.ID, skillID uint32, castID string, clientRTT time.Duration, now time.Time) (*CastResult, error) {
	caster, ok := c.units[casterID]
	if !ok {
		return nil, ErrUnitNotFound
	}
	if caster.Dead {
		return nil, ErrCasterDead
	}
	c.pruneExpiredEffects(caster, now)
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
	var target *Unit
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
		if caster.ID == target.ID {
			return nil, ErrFriendlyTarget
		}
		if caster.Faction != 0 && target.Faction != 0 && caster.Faction == target.Faction {
			return nil, ErrFriendlyTarget
		}
		if !caster.ID.NPC && !target.ID.NPC && (caster.InSafeZone || target.InSafeZone) {
			return nil, ErrSafeZoneNoPvP
		}
		targetPos := target.Pos
		targetZ := target.Z
		if lagOffset := c.Rewind().EffectiveRewindOffset(casterID, clientRTT); lagOffset > 0 {
			if rewound, found := c.Rewind().RewindAt(target.ID, now, lagOffset); found {
				targetPos = rewound.Pos
				targetZ = rewound.Z
			}
		}
		if math.Hypot(float64(targetPos.X-caster.Pos.X), float64(targetPos.Y-caster.Pos.Y)) > float64(def.RangeCm) {
			return nil, ErrOutOfRange
		}
		if def.RequireLOS && c.navMesh != nil {
			from := world.Vec3{X: caster.Pos.X, Y: caster.Pos.Y, Z: caster.Z}
			to := world.Vec3{X: targetPos.X, Y: targetPos.Y, Z: targetZ}
			if !c.navMesh.HasLineOfSight(from, to, world.DefaultEyeHeightCm) {
				return nil, ErrLineOfSightBlock
			}
		}
	}
	if castID != "" {
		caster.SeenCasts[castID] = true
	}
	if def.Cooldown > 0 {
		caster.Cooldowns[skillID] = now.Add(def.Cooldown)
	}
	res := &CastResult{CasterID: casterID, TargetID: target.ID, SkillID: skillID}
	effAtk := caster.Stats.Attack
	kept := caster.Buffs[:0]
	for _, b := range caster.Buffs {
		if now.Before(b.ExpiresAt) {
			kept = append(kept, b)
			effAtk += b.AttackBonus
		}
	}
	caster.Buffs = kept
	for _, ef := range caster.Effects {
		effAtk += ef.Def.AttackDelta * ef.Stacks
	}
	effDef := target.Stats.Defense
	for _, ef := range target.Effects {
		effDef += ef.Def.DefenseDelta * ef.Stacks
	}
	if def.BuffDuration > 0 {
		target.Buffs = append(target.Buffs, ActiveBuff{SkillID: skillID, AttackBonus: def.BuffAttackBonus, ExpiresAt: now.Add(def.BuffDuration)})
		res.BuffApplied = true
	}
	if def.HealAmount > 0 {
		before := target.Stats.CurrentHP
		target.Stats.CurrentHP = min(target.Stats.MaxHP, target.Stats.CurrentHP+def.HealAmount)
		res.Healed = target.Stats.CurrentHP - before
	}
	if def.BaseDamage > 0 && !target.Tags.HasTag(TagImmuneDamage) && !target.Tags.HasTag(TagStateInvulnerable) {
		dmg := max(int32(1), def.BaseDamage+effAtk-effDef)
		target.Stats.CurrentHP -= dmg
		if target.Stats.CurrentHP <= 0 {
			target.Stats.CurrentHP = 0
			target.Dead = true
			res.TargetDead = true
			c.interruptActiveCast(target)
		}
		res.Damage = dmg
		if !target.Dead && target.ID.NPC && target.Faction == FactionHostile && !caster.ID.NPC {
			counter := max(int32(5), target.Stats.Attack-caster.Stats.Defense/2)
			caster.Stats.CurrentHP -= counter
			if caster.Stats.CurrentHP <= 0 {
				caster.Stats.CurrentHP = 0
				caster.Dead = true
				c.interruptActiveCast(caster)
			}
			res.CounterDamage = counter
		}
	}
	if !target.Dead && len(def.Effects) > 0 {
		for _, ge := range def.Effects {
			if applied, _ := c.ApplyEffect(casterID, target.ID, ge, now); applied {
				res.BuffApplied = true
			}
		}
	}
	res.TargetHP = target.Stats.CurrentHP
	res.TargetMaxHP = target.Stats.MaxHP
	res.CasterHP = caster.Stats.CurrentHP
	res.CasterMaxHP = caster.Stats.MaxHP
	res.CasterDead = caster.Dead
	return res, nil
}

func (c *Engine) Respawn(id world.ID, spawnPos world.Point) error {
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
	u.Stats.CurrentHP = u.Stats.MaxHP
	return nil
}

type ItemEffectResult struct {
	Healed      int32
	CurrentHP   int32
	MaxHP       int32
	BuffApplied bool
}

// ApplyItemEffect applies consumable healing and/or an attack buff to an alive combat unit.
func (c *Engine) ApplyItemEffect(id world.ID, sourceID uint32, healAmount, buffAttackBonus int32, buffDuration time.Duration, now time.Time) (*ItemEffectResult, error) {
	u, ok := c.units[id]
	if !ok {
		return nil, ErrUnitNotFound
	}
	if u.Dead {
		return nil, ErrCasterDead
	}
	if healAmount > 0 && buffDuration <= 0 && u.Stats.CurrentHP >= u.Stats.MaxHP {
		return nil, ErrFullHP
	}
	res := &ItemEffectResult{MaxHP: u.Stats.MaxHP}
	if healAmount > 0 {
		before := u.Stats.CurrentHP
		u.Stats.CurrentHP = min(u.Stats.MaxHP, u.Stats.CurrentHP+healAmount)
		res.Healed = u.Stats.CurrentHP - before
	}
	if buffDuration > 0 && buffAttackBonus > 0 {
		u.Buffs = append(u.Buffs, ActiveBuff{
			SkillID:     sourceID,
			AttackBonus: buffAttackBonus,
			ExpiresAt:   now.Add(buffDuration),
		})
		res.BuffApplied = true
	}
	res.CurrentHP = u.Stats.CurrentHP
	return res, nil
}

func (c *Engine) UnitStatus(id world.ID) (hp, maxHP int32, dead bool, ok bool) {
	u, exists := c.units[id]
	if !exists {
		return 0, 0, false, false
	}
	return u.Stats.CurrentHP, u.Stats.MaxHP, u.Dead, true
}

// IsOffensiveSkillID reports whether a built-in skill ID is an offensive (non-self-only) skill.
func IsOffensiveSkillID(skillID uint32) bool {
	return skillID == 1
}
