package combat

import (
	"fmt"
	"time"

	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
)

// UnitStats 暴露给外部快照与状态同步的单位生命与基础战斗数值。
type UnitStats struct {
	MaxHP     int32
	CurrentHP int32
	Attack    int32
	Defense   int32
}

// Unit 代表由单一 CombatActor 无锁持有的权威战斗实体。
type Unit struct {
	ID                  world.ID
	Kind                UnitKind
	Pos                 world.Point
	Z                   int32
	Yaw                 float64
	Stats               UnitStats
	Attrs               AttrPipeline
	Resources           CombatResources
	State               UnitStateTable
	Motion              MotionController
	Tags                TagContainer
	Effects             []ActiveEffect
	DRStates            map[DRGroup]DRState
	Threat              map[world.ID]int32
	SchoolLockouts      map[DamageSchool]time.Time
	ReactionICD         map[string]time.Time
	ActionCooldowns     map[ActionInputType]time.Time
	ParryResetOnSuccess bool
	InCombat            bool
	CombatUntil         time.Time
	Mounted             bool
	ActiveMountID       uint32
	Faction             uint32
	InSafeZone          bool
	Learned             map[uint32]bool
	Target              *world.ID
	Cooldowns           map[uint32]time.Time
	ActiveCast          *ActiveCast
	InputBuffer         *BufferedCastInput
	SeenCasts           map[string]bool
	Dead                bool
}

func (u *Unit) drEnabled() bool {
	return u.Kind == UnitKindPlayer || u.Kind == UnitKindBoss
}

// CastResult 汇报一次技能判定的完整结果。
type CastResult struct {
	CasterID      world.ID
	TargetID      world.ID
	SkillID       uint32
	Damage        int32
	Healed        int32
	PoiseDamaged  int32
	TargetBroken  bool
	Interrupted   bool
	Empowered     bool
	HitstopMs     int32
	TargetHP      int32
	TargetMaxHP   int32
	TargetDead    bool
	BuffApplied   bool
	CasterHP      int32
	CasterMaxHP   int32
	CounterDamage int32
	CasterDead    bool
}

// Engine 是归属单一 World CombatActor 的无锁权威战斗引擎。
type Engine struct {
	skills                     map[uint32]SkillDef
	effects                    map[string]EffectDef
	auraDefs                   map[uint32]AuraDef
	reactions                  []TagReactionDef
	units                      map[world.ID]*Unit
	parties                    map[world.ID]map[world.ID]bool
	projectiles                []*SpatialProjectile
	zones                      []*GroundZone
	obstacles                  []*DynamicObstacle
	tethers                    []*TetherInstance
	auras                      []*AuraInstance
	rewind                     *RewindBuffer
	navMesh                    *world.NavMesh
	statics                    *world.StaticMap
	safeZoneFn                 func(world.Point) bool
	nextEffectInstID           uint64
	nextSpatialID              uint64
	lastTickAt                 time.Time
	triggerDepth               int
	triggerDepthExhaustedCount int
	zonePurgeCount             int
	auraPartyShortCircuitScans int
	auraSpatialScans           int
	rngState                   uint64
}

func NewEngine() *Engine {
	return &Engine{
		skills:   make(map[uint32]SkillDef),
		effects:  make(map[string]EffectDef),
		auraDefs: make(map[uint32]AuraDef),
		units:    make(map[world.ID]*Unit),
		rewind:   NewRewindBuffer(),
		rngState: 0x9e3779b97f4a7c15,
	}
}

func (c *Engine) nextRollBps() int32 {
	// 确定性无锁 xorshift64*，避免引入全局 rand 锁。
	x := c.rngState
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	c.rngState = x
	return int32((x * 2685821657736338717) % uint64(BpsBase))
}

func (c *Engine) SetSafeZoneChecker(fn func(world.Point) bool) {
	c.safeZoneFn = fn
	if fn == nil {
		return
	}
	for _, u := range c.units {
		if u != nil && fn(u.Pos) {
			u.InSafeZone = true
		}
	}
}

func (c *Engine) isUnitInSafeZone(u *Unit) bool {
	if u == nil {
		return false
	}
	if u.InSafeZone {
		return true
	}
	return c.safeZoneFn != nil && c.safeZoneFn(u.Pos)
}

func (c *Engine) SetNavMesh(nm *world.NavMesh) {
	c.navMesh = nm
}

func (c *Engine) SetStaticMap(sm *world.StaticMap) {
	c.statics = sm
}

func (c *Engine) isSegmentWallBlocked(from, to world.Point) bool {
	if c.isDynamicObstacleBlocking(from, to) {
		return true
	}
	if c.statics != nil && c.statics.SegmentBlocked(from, to, DefaultWallCollisionRadiusCm) {
		return true
	}
	if c.navMesh != nil {
		fz := world.TerrainHeightCm(from.X, from.Y)
		tz := world.TerrainHeightCm(to.X, to.Y)
		if !c.navMesh.HasLineOfSight(world.Vec3{X: from.X, Y: from.Y, Z: fz}, world.Vec3{X: to.X, Y: to.Y, Z: tz}, DefaultMotionLOSEyeHeightCm) {
			return true
		}
	}
	return false
}

func (c *Engine) Rewind() *RewindBuffer {
	if c.rewind == nil {
		c.rewind = NewRewindBuffer()
	}
	return c.rewind
}

func (c *Engine) RecordHistoryFrame(now time.Time) {
	rb := c.Rewind()
	for _, u := range c.units {
		if u == nil {
			continue
		}
		rb.Record(u.ID, u.Pos, u.Z, u.Dead, now)
	}
}

// NewDefaultEngine 从当前加载的 table/技能.xlsx 与 table/怪物.xlsx 构建统一无锁战斗引擎。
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
				eng.RegisterSkill(buildSkillFromTableRow(elem))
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
				eng.SetUnitKind(id, inferMonsterKind(elem.GetId(), elem.GetMaxHp()))
				return true
			})
		}
	}
	if !loadedSkills {
		eng.RegisterSkill(SkillDef{
			SkillID:  SkillIDSlash,
			Name:     "Slash",
			RangeCm:  500,
			Cooldown: 1500 * time.Millisecond,
			HitEffects: []EffectDef{{
				DurationType: DurationInstant,
				Hostile:      true,
				InstantOp:    &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 120},
			}},
		})
		eng.RegisterSkill(SkillDef{
			SkillID:  SkillIDBattleCry,
			Name:     "BattleCry",
			SelfOnly: true,
			Cooldown: 8 * time.Second,
			SelfEffects: []EffectDef{{
				EffectID:      SysEffectIDBattleCry,
				DurationType:  DurationTimed,
				Duration:      8 * time.Second,
				GrantedTags:   []GameplayTag{TagBuffBattleCry},
				AttrModifiers: []AttrModifierDef{{Attr: AttrAttack, Op: AttrOpFlatAdd, Value: 40}},
				StackPolicy:   StackPolicyRefreshDuration,
				SyncScope:     SyncScopeTargetAndParty,
			}},
		})
		eng.RegisterSkill(SkillDef{
			SkillID:  SkillIDMend,
			Name:     "Mend",
			SelfOnly: true,
			Cooldown: 5 * time.Second,
			SelfEffects: []EffectDef{{
				DurationType: DurationInstant,
				InstantOp:    &InstantOpDef{Kind: InstantOpHeal, BaseValue: 200},
			}},
		})
		eng.RegisterSkill(SkillDef{
			SkillID:             SkillIDPyroblast,
			Name:                "Pyroblast",
			School:              SchoolFire,
			RangeCm:             1200,
			Cooldown:            6 * time.Second,
			WindupDuration:      400 * time.Millisecond,
			RecoveryDuration:    200 * time.Millisecond,
			InterruptibleByMove: true,
			InterruptibleByCC:   true,
			RequireLOS:          true,
			HitEffects: []EffectDef{{
				DurationType: DurationInstant,
				Hostile:      true,
				InstantOp:    &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: 220},
			}},
		})
	}
	if !loadedMonsters {
		for _, d := range canonicalDefaultMonsters {
			id := world.ID{Number: d.ID, NPC: true}
			eng.UpsertUnit(id, d.Spawn, d.MaxHP, d.Attack, d.Defense)
			eng.SetUnitFaction(id, d.Faction)
			eng.SetUnitKind(id, d.Kind)
		}
	}
	return eng
}

func buildSkillFromTableRow(elem *table.SkillElem) SkillDef {
	def := SkillDef{
		SkillID:             elem.GetId(),
		Name:                elem.GetName(),
		RangeCm:             elem.GetRangeCm(),
		Cooldown:            time.Duration(elem.GetCooldownMs()) * time.Millisecond,
		SelfOnly:            elem.GetSelfOnly(),
		WindupDuration:      time.Duration(elem.GetWindupMs()) * time.Millisecond,
		RecoveryDuration:    time.Duration(elem.GetRecoveryMs()) * time.Millisecond,
		InterruptibleByMove: elem.GetInterruptibleByMove(),
		InterruptibleByCC:   elem.GetInterruptibleByCC(),
		RequireLOS:          elem.GetRequireLOS(),
	}
	if elem.GetBaseDamage() > 0 {
		def.HitEffects = append(def.HitEffects, EffectDef{
			DurationType: DurationInstant,
			Hostile:      true,
			InstantOp:    &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: elem.GetBaseDamage()},
		})
	}
	if elem.GetHealAmount() > 0 {
		ef := EffectDef{
			DurationType: DurationInstant,
			InstantOp:    &InstantOpDef{Kind: InstantOpHeal, BaseValue: elem.GetHealAmount()},
		}
		if def.SelfOnly {
			def.SelfEffects = append(def.SelfEffects, ef)
		} else {
			def.HitEffects = append(def.HitEffects, ef)
		}
	}
	if elem.GetBuffDurationMs() > 0 && elem.GetBuffAttackBonus() != 0 {
		ef := EffectDef{
			EffectID:      fmt.Sprintf("%s%d", SysEffectPrefixSkillBuff, elem.GetId()),
			DurationType:  DurationTimed,
			Duration:      time.Duration(elem.GetBuffDurationMs()) * time.Millisecond,
			GrantedTags:   []GameplayTag{TagBuffBattleCry},
			AttrModifiers: []AttrModifierDef{{Attr: AttrAttack, Op: AttrOpFlatAdd, Value: int64(elem.GetBuffAttackBonus())}},
			StackPolicy:   StackPolicyRefreshDuration,
			SyncScope:     SyncScopeTargetAndParty,
		}
		if def.SelfOnly {
			def.SelfEffects = append(def.SelfEffects, ef)
		} else {
			def.HitEffects = append(def.HitEffects, ef)
		}
	}
	return def
}

func (c *Engine) RegisterSkill(def SkillDef) {
	c.skills[def.SkillID] = def
}

func (c *Engine) RegisterEffect(def EffectDef) {
	if def.EffectID != "" {
		c.effects[def.EffectID] = def
	}
}

func (c *Engine) RegisterReaction(def TagReactionDef) {
	c.reactions = append(c.reactions, def)
}

func (c *Engine) UpsertUnit(id world.ID, pos world.Point, maxHP, attack, defense int32) *Unit {
	u, ok := c.units[id]
	if !ok {
		faction := FactionDawn
		kind := UnitKindPlayer
		poise := DefaultMaxPoise
		if id.NPC {
			faction = FactionHostile
			kind = inferMonsterKind(id.Number, maxHP)
			if kind == UnitKindBoss {
				poise = DefaultBossMaxPoise
			}
		}
		u = &Unit{
			ID:              id,
			Kind:            kind,
			Stats:           UnitStats{MaxHP: maxHP, CurrentHP: maxHP, Attack: attack, Defense: defense},
			Resources:       NewCombatResources(DefaultMaxStamina, poise, DefaultMaxEmpower),
			Faction:         faction,
			Learned:         make(map[uint32]bool),
			Cooldowns:       make(map[uint32]time.Time),
			ActionCooldowns: make(map[ActionInputType]time.Time),
			SeenCasts:       make(map[string]bool),
		}
		u.Attrs.InitDefaults(maxHP, attack, defense, DefaultMoveSpeedCm)
		u.Attrs.Recompute()
		c.units[id] = u
	} else {
		u.Attrs.SetBase(AttrMaxHP, int64(maxHP))
		u.Attrs.SetBase(AttrAttack, int64(attack))
		u.Attrs.SetBase(AttrDefense, int64(defense))
		c.clampHPToMax(u)
	}
	u.Pos = pos
	if c.safeZoneFn != nil {
		u.InSafeZone = c.safeZoneFn(pos)
	}
	return u
}

func (c *Engine) UpdateUnitStats(id world.ID, maxHP, attack, defense int32) {
	u, ok := c.units[id]
	if !ok {
		return
	}
	u.Attrs.SetBase(AttrMaxHP, int64(maxHP))
	u.Attrs.SetBase(AttrAttack, int64(attack))
	u.Attrs.SetBase(AttrDefense, int64(defense))
	c.clampHPToMax(u)
}

func (c *Engine) SetUnitKind(id world.ID, kind UnitKind) {
	if u, ok := c.units[id]; ok {
		u.Kind = kind
	}
}

func (c *Engine) SetUnitYaw(id world.ID, yaw float64) {
	if u, ok := c.units[id]; ok {
		u.Yaw = yaw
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

func (c *Engine) UpdateUnitPositionAt(id world.ID, pos world.Point, z int32, inSafeZone bool, at time.Time) {
	u, ok := c.units[id]
	if !ok {
		return
	}
	moved := u.Pos != pos || u.Z != z
	u.Pos = pos
	u.Z = z
	if c.safeZoneFn != nil {
		u.InSafeZone = inSafeZone || c.safeZoneFn(pos)
	} else {
		u.InSafeZone = inSafeZone
	}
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

func (c *Engine) CastSkillWithLagComp(casterID world.ID, skillID uint32, castID string, clientRTT time.Duration, now time.Time) (*CastResult, error) {
	caster, ok := c.units[casterID]
	if !ok {
		return nil, ErrUnitNotFound
	}
	if caster.Dead {
		return nil, ErrCasterDead
	}
	c.pruneExpiredEffects(caster, now)
	rs, ok := c.resolveSkillForUnit(caster, skillID)
	if !ok {
		return nil, ErrSkillNotFound
	}
	if !caster.Learned[skillID] && !caster.Learned[rs.Def.SkillID] {
		return nil, ErrSkillNotLearned
	}
	if err := c.checkSkillActionGate(caster, rs.Def, now); err != nil {
		return nil, err
	}
	if castID != "" && caster.SeenCasts[castID] {
		return nil, ErrDuplicateCast
	}
	if readyAt, ok := caster.Cooldowns[rs.Def.SkillID]; ok && now.Before(readyAt) {
		return nil, ErrOnCooldown
	}
	return c.executeResolvedSkill(caster, rs, castID, clientRTT, now)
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
	u.Z = world.TerrainHeightCm(spawnPos.X, spawnPos.Y)
	u.Effects = nil
	u.State.Reset()
	u.Motion.Clear()
	u.Tags.Clear()
	u.Attrs.Modifiers = nil
	u.Attrs.Shields = nil
	u.Attrs.Dirty = true
	u.Attrs.Recompute()
	u.Stats.MaxHP = int32(u.Attrs.Get(AttrMaxHP))
	u.Stats.CurrentHP = u.Stats.MaxHP
	u.Resources.Stamina = u.Resources.MaxStamina
	u.Resources.Poise = u.Resources.MaxPoise
	u.InCombat = false
	u.CombatUntil = time.Time{}
	clear(u.Threat)
	return nil
}

// ItemEffectResult 汇报消耗品生效结果。
type ItemEffectResult struct {
	Healed      int32
	CurrentHP   int32
	MaxHP       int32
	BuffApplied bool
}

// ApplyItemEffect 将消耗品药水/药剂统一转入 EffectDef 管线执行（受 ActionNoUseItem 与 DefenseHealBlock 约束）。
func (c *Engine) ApplyItemEffect(id world.ID, sourceID uint32, healAmount, buffAttackBonus int32, buffDuration time.Duration, now time.Time) (*ItemEffectResult, error) {
	u, ok := c.units[id]
	if !ok {
		return nil, ErrUnitNotFound
	}
	if u.Dead {
		return nil, ErrCasterDead
	}
	c.pruneExpiredEffects(u, now)
	if u.State.HasAction(ActionNoUseItem) {
		return nil, ErrBlockedByState
	}
	if healAmount > 0 && buffDuration <= 0 && u.Stats.CurrentHP >= u.Stats.MaxHP {
		return nil, ErrFullHP
	}
	res := &ItemEffectResult{MaxHP: u.Stats.MaxHP}
	if healAmount > 0 {
		out, err := c.ApplyEffectDef(id, id, EffectDef{
			DurationType: DurationInstant,
			InstantOp:    &InstantOpDef{Kind: InstantOpHeal, BaseValue: healAmount},
		}, now)
		if err != nil {
			return nil, err
		}
		res.Healed = out.Healed
	}
	if buffDuration > 0 && buffAttackBonus > 0 {
		out, err := c.ApplyEffectDef(id, id, EffectDef{
			EffectID:      fmt.Sprintf("%s%d", SysEffectPrefixItemBuff, sourceID),
			DurationType:  DurationTimed,
			Duration:      buffDuration,
			AttrModifiers: []AttrModifierDef{{Attr: AttrAttack, Op: AttrOpFlatAdd, Value: int64(buffAttackBonus)}},
			StackPolicy:   StackPolicyRefreshDuration,
			SyncScope:     SyncScopeTargetAndParty,
		}, now)
		if err != nil {
			return nil, err
		}
		res.BuffApplied = out.Applied
	}
	res.CurrentHP = u.Stats.CurrentHP
	res.MaxHP = u.Stats.MaxHP
	return res, nil
}

// UnitCombatState 返回单位的原子状态位掩码与精力/定力快照，供 CombatActor 同步至 AvatarActor。
func (c *Engine) UnitCombatState(id world.ID) (actionMask ActionFlag, defenseMask DefenseFlag, stamina, maxStamina, poise, maxPoise int32, ok bool) {
	u, exists := c.units[id]
	if !exists {
		return 0, 0, 0, 0, 0, 0, false
	}
	return u.State.ActionMask, u.State.DefenseMask, u.Resources.Stamina, u.Resources.MaxStamina, u.Resources.Poise, u.Resources.MaxPoise, true
}

func (c *Engine) UnitStatus(id world.ID) (hp, maxHP int32, dead bool, ok bool) {
	u, exists := c.units[id]
	if !exists {
		return 0, 0, false, false
	}
	return u.Stats.CurrentHP, u.Stats.MaxHP, u.Dead, true
}

func (c *Engine) UnitThreat(targetID, sourceID world.ID) int32 {
	if u, ok := c.units[targetID]; ok && u.Threat != nil {
		return u.Threat[sourceID]
	}
	return 0
}

func (c *Engine) IsInCombat(id world.ID) bool {
	if u, ok := c.units[id]; ok {
		return u.InCombat
	}
	return false
}

// TickGAS 以固定 20Hz 推进所有单位的 Buff 过期/掉层、周期 DoT/HoT、强制物理运动（撞墙/落地事件）、
// 精力/定力回复、脱战计时、多阶段施法状态机与 200ms 预输入缓冲。
func (c *Engine) TickGAS(now time.Time) []*CastResult {
	var dt time.Duration
	if !c.lastTickAt.IsZero() && now.After(c.lastTickAt) {
		dt = now.Sub(c.lastTickAt)
	} else {
		dt = RewindTickPeriod
	}
	c.lastTickAt = now

	var impacts []*CastResult
	for _, u := range c.units {
		if u == nil {
			continue
		}
		c.pruneExpiredEffects(u, now)

		// 1. 脱战计时清理
		if u.InCombat && !u.CombatUntil.IsZero() && !now.Before(u.CombatUntil) {
			u.InCombat = false
			u.CombatUntil = time.Time{}
			u.Tags.Remove(TagStateCombat)
		}

		// 2. 周期 DoT / HoT 跳动
		c.tickPeriodicEffects(u, now)

		// 3. 精力与定力回复
		if !u.Dead {
			u.Resources.TickRegen(dt, now, u.Attrs.Get(AttrStaminaRegenBps), u.Attrs.Get(AttrPoiseRegenBps))
		}

		// 4. 强制物理运动步进（撞墙触发 OnWallCollide、落地触发 OnLand）
		if !u.Dead && len(u.Motion.Active()) > 0 {
			groundZ := world.TerrainHeightCm(u.Pos.X, u.Pos.Y)
			mRes := u.Motion.Step(&u.Pos, &u.Z, groundZ, dt, now, c.isSegmentWallBlocked)
			if mRes.WallCollided {
				c.emitCombatEvent(CombatEventContext{
					Event:    TriggerOnWallCollide,
					SourceID: u.ID,
					TargetID: u.ID,
					Now:      now,
				})
			}
			if mRes.Landed {
				c.emitCombatEvent(CombatEventContext{
					Event:    TriggerOnLand,
					SourceID: u.ID,
					TargetID: u.ID,
					Now:      now,
				})
				for _, eid := range mRes.EndedEffectIDs {
					c.RemoveEffectByInstanceID(u.ID, eid, true, now)
				}
			}
		}

		// 5. 推进施法状态机（Windup -> Impact -> Recovery -> Idle）
		ac := u.ActiveCast
		if ac != nil {
			if u.Dead {
				c.interruptActiveCast(u)
			} else if ac.Phase == CastPhaseWindup && !now.Before(ac.ImpactAt) {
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
			} else if ac.Phase == CastPhaseRecovery && !now.Before(ac.RecoveryAt) {
				u.Tags.Remove(TagStateCasting)
				u.ActiveCast = nil
			}
		}

		// 6. 消费 200ms 预输入缓冲（进入取消窗口或恢复空闲瞬间自动衔接下一招）
		if !u.Dead && u.InputBuffer != nil {
			if now.After(u.InputBuffer.ExpiresAt) {
				u.InputBuffer = nil
			} else {
				canFire := u.ActiveCast == nil ||
					(u.ActiveCast.Phase == CastPhaseRecovery && !u.ActiveCast.CancelAt.IsZero() && !now.Before(u.ActiveCast.CancelAt))
				if canFire {
					buf := u.InputBuffer
					u.InputBuffer = nil
					if res, err := c.BeginCast(u.ID, buf.SkillID, buf.CastID, buf.ClientRTT, now); err == nil && res != nil {
						impacts = append(impacts, res)
					}
				}
			}
		}

		// 7. 弹反成功后立即重置自身弹反惩罚冷却（支持连续打铁拼刀）
		if u.ParryResetOnSuccess && !u.State.HasDefense(DefensePerfectParry) {
			u.ParryResetOnSuccess = false
		}
	}

	// 8. 推进空间投送载体（弹道/法阵/动态墙/双端连线）与一等公民光环（Diff 扫描 + 粘滞清理）
	c.tickSpatialEntities(dt, now)
	c.tickAuras(now)

	return impacts
}

// IsOffensiveSkillID 判断技能是否为进攻型（非 SelfOnly）。
func IsOffensiveSkillID(skillID uint32) bool {
	if tbl := table.Get(); tbl != nil && tbl.SkillTable != nil {
		if elem := tbl.SkillTable.GetById(skillID); elem != nil {
			return !elem.GetSelfOnly()
		}
	}
	return skillID == SkillIDSlash || skillID == SkillIDPyroblast
}
