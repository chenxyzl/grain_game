package combat

import (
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
	Loadout             *WeaponLoadout
	SwitchCooldownUntil time.Time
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
	syncedCatalog              *CompiledCatalog
	presets                    map[StatePresetID]StatePresetDef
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
		presets:  DefaultStatePresets(),
		skills:   make(map[uint32]SkillDef),
		effects:  make(map[string]EffectDef),
		auraDefs: make(map[uint32]AuraDef),
		units:    make(map[world.ID]*Unit),
		rewind:   NewRewindBuffer(),
		rngState: 0x9e3779b97f4a7c15,
	}
}

// SyncCatalog 从只读 CompiledCatalog 原子刷新引擎的预设、效果、光环、状态反应与技能目录（单 Actor 无锁）。
func (c *Engine) SyncCatalog(cat *CompiledCatalog) {
	if cat == nil {
		return
	}
	c.syncedCatalog = cat
	c.presets = make(map[StatePresetID]StatePresetDef, len(cat.Presets))
	for k, v := range cat.Presets {
		c.presets[k] = v
	}
	c.effects = make(map[string]EffectDef, len(cat.Effects))
	for k, v := range cat.Effects {
		c.effects[k] = v
	}
	c.auraDefs = make(map[uint32]AuraDef, len(cat.Auras))
	for k, v := range cat.Auras {
		c.auraDefs[k] = v
	}
	c.reactions = append([]TagReactionDef(nil), cat.Reactions...)
	c.skills = make(map[uint32]SkillDef, len(cat.Skills))
	for k, v := range cat.Skills {
		c.skills[k] = v
	}
}

// ReloadFromTable 重新从当前 ActiveCatalog() 刷新技能/效果/光环/状态反应目录，支持运行期无停服热更。
func (c *Engine) ReloadFromTable() {
	c.SyncCatalog(ActiveCatalog())
}

// SyncCatalogIfUpdated 检测全局配表是否完成热更（O(1) 原子指针比对），有新快照时自动刷新引擎目录。
func (c *Engine) SyncCatalogIfUpdated() bool {
	if c.syncedCatalog == nil {
		return false
	}
	cur := ActiveCatalog()
	if cur == nil || cur == c.syncedCatalog {
		return false
	}
	c.SyncCatalog(cur)
	return true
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

// NewDefaultEngine 从当前加载的三层战斗配置表（ActiveCatalog）与 table/怪物.xlsx 构建统一无锁战斗引擎。
func NewDefaultEngine() *Engine {
	eng := NewEngine()
	eng.SyncCatalog(ActiveCatalog())

	loadedMonsters := false
	if tbl := table.Get(); tbl != nil && tbl.MonsterTable != nil {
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

// SetUnitMaxPoise 调整单位定力上限（供团本按 5/10/20 人 × 普通/英雄动态缩放 Boss 定力条）。
func (c *Engine) SetUnitMaxPoise(id world.ID, maxPoise int32) {
	if u, ok := c.units[id]; ok && maxPoise > 0 {
		u.Resources.MaxPoise = maxPoise
		u.Resources.Poise = maxPoise
	}
}

// DamageUnitPoise 直接削减目标定力并在打空时复用标准 triggerUnitBroken 触发破防失衡状态。
func (c *Engine) DamageUnitPoise(id world.ID, amount int32, now time.Time) (broken bool, remaining int32) {
	u, ok := c.units[id]
	if !ok || u.Dead || amount <= 0 {
		return false, 0
	}
	broken = u.Resources.DamagePoise(amount, now)
	if broken {
		c.triggerUnitBroken(id, u, now)
	}
	return broken, u.Resources.Poise
}

// ActiveCorruptZoneCount 返回当前场内带 zone.corrupt 标签的常世领域数量。
func (c *Engine) ActiveCorruptZoneCount() int {
	n := 0
	for _, z := range c.zones {
		if z == nil {
			continue
		}
		for _, tg := range z.FieldTags {
			if tg == TagZoneCorrupt {
				n++
				break
			}
		}
	}
	return n
}

// ActiveTetherCount 返回当前场内活跃双端连线数量。
func (c *Engine) ActiveTetherCount() int {
	return len(c.tethers)
}

// ClearSpatialHazards 清空场内所有地面法阵、连线与临时实体障碍（用于团本团灭重置）。
func (c *Engine) ClearSpatialHazards() {
	c.zones = c.zones[:0]
	c.tethers = c.tethers[:0]
	c.obstacles = c.obstacles[:0]
}

// ForceDamageUnitDirect 直接对目标扣血（用于团本脚本机制如护盾吸收后直伤或全团灭测试），走护盾吸收与死亡结算。
func (c *Engine) ForceDamageUnitDirect(sourceID, targetID world.ID, dmg int32, now time.Time) (actual int32, dead bool) {
	if dmg <= 0 {
		return 0, false
	}
	out, err := c.ApplyEffectDef(sourceID, targetID, EffectDef{
		EffectID:     "sys_raid_mech_dmg",
		DurationType: DurationInstant,
		InstantOp: &InstantOpDef{
			Kind:      InstantOpDamage,
			BaseValue: dmg,
			School:    SchoolTrue,
		},
	}, now)
	if err != nil {
		return 0, false
	}
	_, _, isDead, _ := c.UnitStatus(targetID)
	return out.Damage, isDead
}

// ApplySceneMechanismHeal 为显式场景机关（isSceneMechanism=true）提供有限比例回血（受禁疗标签约束）。
func (c *Engine) ApplySceneMechanismHeal(targetID world.ID, amount int32, now time.Time) int32 {
	if amount <= 0 {
		return 0
	}
	out, err := c.ApplyEffectDef(targetID, targetID, EffectDef{
		EffectID:     "sys_raid_scene_spring_heal",
		DurationType: DurationInstant,
		InstantOp: &InstantOpDef{
			Kind:      InstantOpHeal,
			BaseValue: amount,
		},
	}, now)
	if err != nil {
		return 0
	}
	return out.Healed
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

func (c *Engine) resetUnitToFull(u *Unit, spawnPos world.Point) {
	u.Dead = false
	u.Pos = spawnPos
	u.Z = world.TerrainHeightCm(spawnPos.X, spawnPos.Y)
	u.Effects = nil
	u.ActiveCast = nil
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
}

// ResetUnitFull 无条件将单位（无论存活或死亡）重置为满血/满定力/满精力并清除所有状态与仇恨（用于团本 Boss 脱战与团灭重置）。
func (c *Engine) ResetUnitFull(id world.ID, spawnPos world.Point) error {
	u, ok := c.units[id]
	if !ok {
		return ErrUnitNotFound
	}
	c.resetUnitToFull(u, spawnPos)
	return nil
}

func (c *Engine) Respawn(id world.ID, spawnPos world.Point) error {
	u, ok := c.units[id]
	if !ok {
		return ErrUnitNotFound
	}
	if !u.Dead {
		return ErrNotDead
	}
	c.resetUnitToFull(u, spawnPos)
	return nil
}

// ItemEffectResult 汇报消耗品生效结果。
type ItemEffectResult struct {
	Healed      int32
	CurrentHP   int32
	MaxHP       int32
	BuffApplied bool
}

// ApplyConsumableEffectByID 通过统一战斗效果目录执行消耗品药水/药剂效果（受 ActionNoUseItem 与 DefenseHealBlock 约束）。
func (c *Engine) ApplyConsumableEffectByID(id world.ID, effectID string, now time.Time) (*ItemEffectResult, error) {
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
	def, ok := c.effects[effectID]
	if !ok {
		return nil, ErrEffectNotFound
	}
	if def.DurationType == DurationInstant && def.InstantOp != nil && def.InstantOp.Kind == InstantOpHeal && u.Stats.CurrentHP >= u.Stats.MaxHP {
		return nil, ErrFullHP
	}
	out, err := c.ApplyEffectDef(id, id, def, now)
	if err != nil {
		return nil, err
	}
	return &ItemEffectResult{
		Healed:      out.Healed,
		CurrentHP:   u.Stats.CurrentHP,
		MaxHP:       u.Stats.MaxHP,
		BuffApplied: out.InstanceID > 0 && out.Applied,
	}, nil
}

// SyncUnitSkillProfile 从 PlayerActor 同步权威技能档案（已学技能、天赋/被动常驻效果、长冷却）。
func (c *Engine) SyncUnitSkillProfile(id world.ID, learnedSkillIDs []uint32, talentEffectIDs []string, longCooldownReadyAt map[uint32]time.Time, now time.Time) error {
	u, ok := c.units[id]
	if !ok {
		return ErrUnitNotFound
	}
	clear(u.Learned)
	wantedInfinite := make(map[string]bool, len(talentEffectIDs))
	orderedInfinite := make([]string, 0, len(talentEffectIDs))
	addInfinite := func(eid string) {
		if eid == "" || wantedInfinite[eid] {
			return
		}
		wantedInfinite[eid] = true
		orderedInfinite = append(orderedInfinite, eid)
	}
	for _, eid := range talentEffectIDs {
		addInfinite(eid)
	}
	for _, sid := range learnedSkillIDs {
		if sk, exists := c.skills[sid]; exists {
			u.Learned[sid] = true
			if sk.CastMode == CastModePassive {
				for _, eid := range sk.SelfEffectIDs {
					addInfinite(eid)
				}
			}
		}
	}
	// 回收旧的常驻天赋/被动效果（仅清理来自前一次同步的无限效果，不影响主动举盾或双武器心法/奇穴效果）
	mounted := make(map[string]bool, len(wantedInfinite))
	for i := len(u.Effects) - 1; i >= 0; i-- {
		ef := &u.Effects[i]
		if ef.Def.DurationType == DurationInfinite && ef.SourceID == id && ef.FromAuraID == 0 && !ef.FromLoadout && ef.Def.EffectID != SysEffectIDBlocking {
			if !wantedInfinite[ef.Def.EffectID] {
				c.removeEffectAt(u, i, false, now)
			} else {
				mounted[ef.Def.EffectID] = true
			}
		}
	}
	// 挂载当前尚未激活的天赋/被动效果（含被动光环宿主效果，保持确定性顺序且避免重复触发 OnApply）
	for _, eid := range orderedInfinite {
		if mounted[eid] {
			continue
		}
		if _, exists := c.effects[eid]; exists {
			_, _ = c.ApplyEffectByID(id, id, eid, now)
		}
	}
	// 同步长冷却（仅合并晚于当前记录的冷却到期时间）
	for sid, readyAt := range longCooldownReadyAt {
		if readyAt.After(now) {
			if cur, exists := u.Cooldowns[sid]; !exists || readyAt.After(cur) {
				u.Cooldowns[sid] = readyAt
			}
		}
	}
	return nil
}

// UnitCombatState 返回单位的原子状态位掩码与精力/定力快照，供 CombatActor 同步至 AvatarActor。
func (c *Engine) UnitCombatState(id world.ID) (actionMask ActionFlag, defenseMask DefenseFlag, stamina, maxStamina, poise, maxPoise int32, ok bool) {
	u, exists := c.units[id]
	if !exists {
		return 0, 0, 0, 0, 0, 0, false
	}
	return u.State.ActionMask, u.State.DefenseMask, u.Resources.Stamina, u.Resources.MaxStamina, u.Resources.Poise, u.Resources.MaxPoise, true
}

// UnitVisualSnapshot 返回用于 CombatEventPush 增量推送的单单位只读状态快照（含强制运动与动画覆写）。
type UnitVisualSnapshot struct {
	Pos          world.Point
	Z            int32
	Yaw          float64
	HP           int32
	MaxHP        int32
	ActionMask   ActionFlag
	DefenseMask  DefenseFlag
	Stamina      int32
	MaxStamina   int32
	Poise        int32
	MaxPoise     int32
	CueAnim      CueAnimOverride
	ActiveMotion *ActiveMotion
}

// UnitVisualState 返回单位的完整视觉与同步快照，供 CombatActor 生成按 SyncScope 裁剪的 CombatEventPush。
func (c *Engine) UnitVisualState(id world.ID) (UnitVisualSnapshot, bool) {
	u, exists := c.units[id]
	if !exists {
		return UnitVisualSnapshot{}, false
	}
	snap := UnitVisualSnapshot{
		Pos:         u.Pos,
		Z:           u.Z,
		Yaw:         u.Yaw,
		HP:          u.Stats.CurrentHP,
		MaxHP:       u.Stats.MaxHP,
		ActionMask:  u.State.ActionMask,
		DefenseMask: u.State.DefenseMask,
		Stamina:     u.Resources.Stamina,
		MaxStamina:  u.Resources.MaxStamina,
		Poise:       u.Resources.Poise,
		MaxPoise:    u.Resources.MaxPoise,
		CueAnim:     u.State.CueAnim,
	}
	if active := u.Motion.Active(); len(active) > 0 {
		// 选择最高优先级的活跃强制运动同步给客户端做快进插值
		best := active[0]
		for _, m := range active[1:] {
			if m.Priority > best.Priority {
				best = m
			}
		}
		cp := best
		snap.ActiveMotion = &cp
	}
	return snap, true
}

// NearbyPlayerIDs 返回以 center 为圆心、radiusCm 范围内的全部玩家单位 ID（不含 NPC），用于 CombatEventPush 扇出。
func (c *Engine) NearbyPlayerIDs(center world.Point, radiusCm int32) []world.ID {
	r2 := int64(radiusCm) * int64(radiusCm)
	var out []world.ID
	for _, u := range c.units {
		if u == nil || u.ID.NPC {
			continue
		}
		dx := int64(u.Pos.X - center.X)
		dy := int64(u.Pos.Y - center.Y)
		if dx*dx+dy*dy <= r2 {
			out = append(out, u.ID)
		}
	}
	return out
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
