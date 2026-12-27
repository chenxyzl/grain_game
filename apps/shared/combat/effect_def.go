package combat

import "time"

// StatePresetDef 预置原子状态组合配方（对应 docs/skill-system.md 30 种常见效果）。
type StatePresetDef struct {
	ID                 StatePresetID
	ActionFlags        ActionFlag
	DefenseFlags       DefenseFlag
	Behavior           BehaviorType
	BehaviorPriority   int32
	CueAnim            CueAnimOverride
	GrantedTags        []GameplayTag
	DRGroup            DRGroup
	AffectedByTenacity bool
	DispelCategory     DispelCategory
	DispelLevel        DispelLevel
	AttrModifiers      []AttrModifierDef
	WakeOnTakeDamage   bool
}

const (
	hardCCActionFlags = ActionNoMove | ActionNoTurn | ActionNoBasicAttack | ActionNoCastActive | ActionNoUseItem | ActionBreakChannel
)

var defaultStatePresets = map[StatePresetID]StatePresetDef{
	PresetHitstun: {
		ID:                 PresetHitstun,
		ActionFlags:        ActionNoMove | ActionNoTurn | ActionNoBasicAttack | ActionNoCastActive,
		CueAnim:            CueAnimHitstun,
		GrantedTags:        []GameplayTag{TagStateHitstun},
		DRGroup:            DRGroupNone, // 轻受击硬直不进入 DR 递减
		AffectedByTenacity: false,
		DispelCategory:     DispelNone,
		DispelLevel:        DispelLevelNone,
	},
	PresetStun: {
		ID:                 PresetStun,
		ActionFlags:        hardCCActionFlags,
		CueAnim:            CueAnimStun,
		GrantedTags:        []GameplayTag{TagStateStunned},
		DRGroup:            DRGroupStun,
		AffectedByTenacity: true,
		DispelCategory:     DispelCCHard,
		DispelLevel:        DispelLevelNormal,
	},
	PresetRoot: {
		ID:                 PresetRoot,
		ActionFlags:        ActionNoMove | ActionNoCastMovement,
		GrantedTags:        []GameplayTag{TagStateRooted},
		DRGroup:            DRGroupRoot,
		AffectedByTenacity: true,
		DispelCategory:     DispelCCSoft,
		DispelLevel:        DispelLevelNormal,
	},
	PresetNoJump: {
		ID:                 PresetNoJump,
		ActionFlags:        ActionNoJump,
		GrantedTags:        []GameplayTag{TagStateNoJump},
		DRGroup:            DRGroupNone,
		AffectedByTenacity: true,
		DispelCategory:     DispelCCSoft,
		DispelLevel:        DispelLevelNormal,
	},
	PresetGrounded: {
		ID:                 PresetGrounded,
		ActionFlags:        ActionNoCastMovement,
		GrantedTags:        []GameplayTag{TagStateGrounded},
		DRGroup:            DRGroupNone,
		AffectedByTenacity: true,
		DispelCategory:     DispelCCSoft,
		DispelLevel:        DispelLevelNormal,
	},
	PresetSilence: {
		ID:                 PresetSilence,
		ActionFlags:        ActionNoCastActive | ActionBreakChannel,
		GrantedTags:        []GameplayTag{TagStateSilenced},
		DRGroup:            DRGroupSilence,
		AffectedByTenacity: true,
		DispelCategory:     DispelMagic,
		DispelLevel:        DispelLevelNormal,
	},
	PresetDisarm: {
		ID:                 PresetDisarm,
		ActionFlags:        ActionNoBasicAttack,
		GrantedTags:        []GameplayTag{TagStateDisarmed},
		DRGroup:            DRGroupNone,
		AffectedByTenacity: true,
		DispelCategory:     DispelCCSoft,
		DispelLevel:        DispelLevelNormal,
	},
	PresetBlind: {
		ID:                 PresetBlind,
		DefenseFlags:       DefenseBlind,
		GrantedTags:        []GameplayTag{TagStateBlinded},
		DRGroup:            DRGroupNone,
		AffectedByTenacity: true,
		DispelCategory:     DispelMagic,
		DispelLevel:        DispelLevelNormal,
	},
	PresetSlow: {
		ID:                 PresetSlow,
		GrantedTags:        []GameplayTag{TagStateSlowed},
		DRGroup:            DRGroupNone,
		AffectedByTenacity: true,
		DispelCategory:     DispelSlow,
		DispelLevel:        DispelLevelNormal,
	},
	PresetFreeze: {
		ID:                 PresetFreeze,
		ActionFlags:        hardCCActionFlags,
		CueAnim:            CueAnimFreeze,
		GrantedTags:        []GameplayTag{TagStateFrozen, TagStatusFrozen, TagDebuffElementFrost},
		DRGroup:            DRGroupStun,
		AffectedByTenacity: true,
		DispelCategory:     DispelMagic,
		DispelLevel:        DispelLevelNormal,
	},
	PresetPetrify: {
		ID:                 PresetPetrify,
		ActionFlags:        hardCCActionFlags,
		CueAnim:            CueAnimPetrify,
		GrantedTags:        []GameplayTag{TagStatePetrified},
		DRGroup:            DRGroupStun,
		AffectedByTenacity: true,
		DispelCategory:     DispelCurse,
		DispelLevel:        DispelLevelNormal,
	},
	PresetSleep: {
		ID:                 PresetSleep,
		ActionFlags:        hardCCActionFlags,
		Behavior:           BehaviorSleep,
		BehaviorPriority:   BehaviorPrioritySleep,
		CueAnim:            CueAnimSleep,
		GrantedTags:        []GameplayTag{TagStateSleeping},
		DRGroup:            DRGroupIncapacitate,
		AffectedByTenacity: true,
		DispelCategory:     DispelMagic,
		DispelLevel:        DispelLevelNormal,
		WakeOnTakeDamage:   true, // 护盾吸收伤害时依然惊醒（监听 RawDamage > 0）
	},
	PresetKnockup: {
		ID:                 PresetKnockup,
		ActionFlags:        hardCCActionFlags,
		CueAnim:            CueAnimAirborne,
		GrantedTags:        []GameplayTag{TagStateKnockup, TagStatusAirborne},
		DRGroup:            DRGroupDisplacement,
		AffectedByTenacity: false,
		DispelCategory:     DispelNone,
		DispelLevel:        DispelLevelNone,
	},
	PresetAirSlam: {
		ID:                 PresetAirSlam,
		ActionFlags:        hardCCActionFlags | ActionNoJump,
		CueAnim:            CueAnimSlamDown,
		GrantedTags:        []GameplayTag{TagStateAirSlam},
		DRGroup:            DRGroupDisplacement,
		AffectedByTenacity: false,
		DispelCategory:     DispelNone,
		DispelLevel:        DispelLevelNone,
	},
	PresetKnockdown: {
		ID:                 PresetKnockdown,
		ActionFlags:        hardCCActionFlags,
		CueAnim:            CueAnimKnockdown,
		GrantedTags:        []GameplayTag{TagStateKnockdown},
		DRGroup:            DRGroupDisplacement,
		AffectedByTenacity: true,
		DispelCategory:     DispelNone,
		DispelLevel:        DispelLevelNone,
	},
	PresetKnockback: {
		ID:                 PresetKnockback,
		ActionFlags:        hardCCActionFlags,
		CueAnim:            CueAnimKnockback,
		GrantedTags:        []GameplayTag{TagStateKnockback},
		DRGroup:            DRGroupDisplacement,
		AffectedByTenacity: false,
		DispelCategory:     DispelNone,
		DispelLevel:        DispelLevelNone,
	},
	PresetPull: {
		ID:                 PresetPull,
		GrantedTags:        []GameplayTag{TagStatePulled},
		DRGroup:            DRGroupNone,
		AffectedByTenacity: false,
		DispelCategory:     DispelNone,
		DispelLevel:        DispelLevelNone,
	},
	PresetTaunt: {
		ID:                 PresetTaunt,
		ActionFlags:        ActionNoMove | ActionNoTurn | ActionNoCastActive | ActionNoUseItem | ActionBreakChannel,
		Behavior:           BehaviorTaunt,
		BehaviorPriority:   BehaviorPriorityTaunt,
		GrantedTags:        []GameplayTag{TagStateTaunted},
		DRGroup:            DRGroupIncapacitate,
		AffectedByTenacity: true,
		DispelCategory:     DispelCCHard,
		DispelLevel:        DispelLevelNormal,
	},
	PresetFear: {
		ID:                 PresetFear,
		ActionFlags:        hardCCActionFlags,
		Behavior:           BehaviorFear,
		BehaviorPriority:   BehaviorPriorityFear,
		GrantedTags:        []GameplayTag{TagStateFeared},
		DRGroup:            DRGroupIncapacitate,
		AffectedByTenacity: true,
		DispelCategory:     DispelMagic,
		DispelLevel:        DispelLevelNormal,
	},
	PresetCharm: {
		ID:                 PresetCharm,
		ActionFlags:        hardCCActionFlags,
		Behavior:           BehaviorCharm,
		BehaviorPriority:   BehaviorPriorityCharm,
		GrantedTags:        []GameplayTag{TagStateCharmed},
		DRGroup:            DRGroupIncapacitate,
		AffectedByTenacity: true,
		DispelCategory:     DispelMagic,
		DispelLevel:        DispelLevelNormal,
	},
	PresetSuppression: {
		ID:                 PresetSuppression,
		ActionFlags:        hardCCActionFlags | ActionNoCastCleanse,
		GrantedTags:        []GameplayTag{TagStateSuppressed},
		DRGroup:            DRGroupNone,
		AffectedByTenacity: false,
		DispelCategory:     DispelNone,
		DispelLevel:        DispelLevelNone,
	},
	PresetPolymorph: {
		ID:                 PresetPolymorph,
		ActionFlags:        ActionNoBasicAttack | ActionNoCastActive | ActionNoUseItem | ActionBreakChannel,
		Behavior:           BehaviorPolymorph,
		BehaviorPriority:   BehaviorPriorityPolymorph,
		GrantedTags:        []GameplayTag{TagStatePolymorphed},
		DRGroup:            DRGroupIncapacitate,
		AffectedByTenacity: true,
		DispelCategory:     DispelMagic,
		DispelLevel:        DispelLevelNormal,
	},
	PresetBroken: {
		ID:                 PresetBroken,
		ActionFlags:        ActionNoMove | ActionNoTurn | ActionNoBasicAttack | ActionNoCastActive | ActionBreakChannel,
		CueAnim:            CueAnimBroken,
		GrantedTags:        []GameplayTag{TagStateBroken, TagStatusExecutable},
		DRGroup:            DRGroupNone,
		AffectedByTenacity: false,
		DispelCategory:     DispelNone,
		DispelLevel:        DispelLevelNone,
		AttrModifiers: []AttrModifierDef{
			{Attr: AttrDamageTakenBps, Op: AttrOpPctMul, Value: 13000}, // 破防承伤 +30%
		},
	},
	PresetConfusion: {
		ID:                 PresetConfusion,
		GrantedTags:        []GameplayTag{TagDebuffConfusion},
		DRGroup:            DRGroupNone,
		AffectedByTenacity: false,
		DispelCategory:     DispelCurse,
		DispelLevel:        DispelLevelNormal,
		AttrModifiers: []AttrModifierDef{
			{Attr: AttrDamageTakenBps, Op: AttrOpPctMul, Value: 13500},  // 混沌承伤 +35%
			{Attr: AttrStaminaRegenBps, Op: AttrOpOverride, Value: 0},   // 精力回复停滞
			{Attr: AttrPoiseRegenBps, Op: AttrOpOverride, Value: 0},     // 定力回复停滞
		},
	},
	PresetParry: {
		ID:             PresetParry,
		DefenseFlags:   DefensePerfectParry,
		GrantedTags:    []GameplayTag{TagBuffParry},
		DispelCategory: DispelNone,
		DispelLevel:    DispelLevelNone,
	},
	PresetEvade: {
		ID:             PresetEvade,
		DefenseFlags:   DefenseEvade,
		GrantedTags:    []GameplayTag{TagBuffEvade},
		DispelCategory: DispelNone,
		DispelLevel:    DispelLevelNone,
	},
	PresetUnstoppable: {
		ID:             PresetUnstoppable,
		DefenseFlags:   DefenseUnstoppable,
		GrantedTags:    []GameplayTag{TagBuffUnstoppable},
		DispelCategory: DispelNone,
		DispelLevel:    DispelLevelNone,
	},
	PresetStasis: {
		ID:             PresetStasis,
		ActionFlags:    hardCCActionFlags | ActionNoCastCleanse,
		DefenseFlags:   DefenseUntargetable | DefenseInvulnerable,
		CueAnim:        CueAnimStasis,
		GrantedTags:    []GameplayTag{TagStateStasis},
		DispelCategory: DispelNone,
		DispelLevel:    DispelLevelNone,
	},
	PresetGuardLink: {
		ID:             PresetGuardLink,
		GrantedTags:    []GameplayTag{TagBuffGuardLink},
		DispelCategory: DispelNone,
		DispelLevel:    DispelLevelNone,
	},
	PresetStealth: {
		ID:             PresetStealth,
		DefenseFlags:   DefenseStealth | DefenseNoUnitCollision,
		GrantedTags:    []GameplayTag{TagBuffStealth},
		DispelCategory: DispelNone,
		DispelLevel:    DispelLevelNone,
	},
	PresetAntiHeal: {
		ID:             PresetAntiHeal,
		GrantedTags:    []GameplayTag{TagDebuffAntiHeal},
		DispelCategory: DispelCurse,
		DispelLevel:    DispelLevelNormal,
		AttrModifiers: []AttrModifierDef{
			{Attr: AttrHealReceivedBps, Op: AttrOpPctMul, Value: 6000}, // 重伤治疗效率 ×0.6
		},
	},
	PresetHealBlock: {
		ID:             PresetHealBlock,
		DefenseFlags:   DefenseHealBlock,
		GrantedTags:    []GameplayTag{TagDebuffAntiHeal},
		DispelCategory: DispelCurse,
		DispelLevel:    DispelLevelNormal,
	},
}

// ResolvePreset 返回标准预设定义。
func ResolvePreset(id StatePresetID) (StatePresetDef, bool) {
	p, ok := defaultStatePresets[id]
	return p, ok
}

// DefaultStatePresets 返回全部内置 30+ 种预设副本。
func DefaultStatePresets() map[StatePresetID]StatePresetDef {
	out := make(map[StatePresetID]StatePresetDef, len(defaultStatePresets))
	for k, v := range defaultStatePresets {
		out[k] = v
	}
	return out
}

// InstantOpDef 定义瞬时或周期跳动执行的动作算子。
type InstantOpDef struct {
	Kind             InstantOpKind
	School           DamageSchool
	BaseValue        int32
	ScaleAttr        AttrKey
	ScaleBps         int32 // 属性缩放万分比（如 14000 = 1.4x）
	CaptureMode      AttrCaptureMode
	GuaranteedCrit   bool
	NoReflect        bool // 防双反伤互弹死循环
	FixedDamage      bool // true 时直接以 BaseValue 为伤害基数，不再叠加施法者 Attack（用于援护转伤/固定反伤）
	ShieldType       ShieldType
	DispelCategory   DispelCategory
	DispelTag        GameplayTag
	DispelLevel      DispelLevel
	MaxDispelCount   int
	CooldownSkillIDs []uint32
	LockoutSchool    DamageSchool
	LockoutDuration  time.Duration
	Dismount         bool
	AllowBackstab    bool
	BypassFlags      BypassFlag
	AttackForm       AttackForm
	PoiseDamage      int32
	BlinkDistCm      int32
}

// ThreatOpDef 定义仇恨操作算子。
type ThreatOpDef struct {
	Kind  ThreatOpKind
	Value int32 // AddFlat 为绝对值；CopyTopPlusPct/ReducePct 为万分比
}

// GuardLinkDef 定义 T 援护队友转伤配置。
type GuardLinkDef struct {
	RedirectRatioBps int32 // 转移给 T 的比例（万分比，如 5000 = 50%）
	MaxRangeCm       int32 // 超过该距离援护暂不生效
}

// SkillModifierDef 定义动态技能改写器（天赋/装备词条/套装/架势无需复制技能 ID）。
type SkillModifierDef struct {
	TargetSkillID        uint32      // 非 0 精确匹配技能 ID
	TargetAbilityTag     GameplayTag // 非空按技能标签匹配（如 ability.element.fire）
	CooldownDeltaMs      int32
	CooldownPctBps       int32 // 冷却百分比增减（如 -2000 = 减少 20%）
	RangeDeltaCm         int32
	StaminaCostPctBps    int32
	DamagePctAddBps      int32
	PoiseDamagePctAddBps int32
	ExtraHitEffects      []EffectDef
	ExtraSelfEffects     []EffectDef
	OverrideDelivery     *DeliveryDef // 动态覆盖技能投送方式（如单体改扇形/三连弹道）
}

// SkillOverrideDef 定义临时键位变招替换（如弹反成功/破定处决/架势切换）。
type SkillOverrideDef struct {
	SlotSkillID     uint32
	OverrideSkillID uint32
}

// EffectTriggerDef 定义挂载在 Effect 上的本地事件总线触发器。
type EffectTriggerDef struct {
	Event               TriggerEvent
	ConditionTargetTags []GameplayTag
	ConditionCasterTags []GameplayTag
	RequireHPLoss       bool // false=护盾吸伤仍触发（睡眠默认）；true=仅真实扣血触发
	ProcChanceBps       int32
	ICD                 time.Duration
	MaxProcs            int32
	RemoveSelfOnTrigger bool
	RemoveOnExhaust     bool
	Target              TriggerTarget
	SubEffectIDs        []string
	InlineSubEffects    []EffectDef
}

// EffectDef 是统一的效果/Buff/Debuff/被动/架势/技能改写模板（彻底取代旧 ActiveBuff + GameplayEffectDef 双轨）。
type EffectDef struct {
	EffectID           string
	Name               string
	DurationType       EffectDurationType
	Duration           time.Duration
	MaxDuration        time.Duration // ExtendDuration 叠层策略上限
	TickPeriod         time.Duration // >0 表示周期效果（DoT / HoT / 脉冲）
	Preset             StatePresetID
	ActionFlags        ActionFlag
	DefenseFlags       DefenseFlag
	Behavior           BehaviorType
	BehaviorPriority   int32
	Motion             *MotionDef
	CueAnim            CueAnimOverride
	CueID              uint32
	GrantedTags        []GameplayTag
	ImmuneTags         []GameplayTag // 单标签精细免疫（挂入后赋予目标的免疫标签）
	BlockedByImm       []GameplayTag // 目标持有任一标签时直接免疫本效果
	CancelTags         []GameplayTag // 施加瞬间互斥驱散目标已有匹配标签的效果
	BypassFlags        BypassFlag    // 如 BypassUnstoppable 允许压制/抓投突破普通霸体
	InstantOp          *InstantOpDef
	PeriodicOp         *InstantOpDef
	ThreatOp           *ThreatOpDef
	AttrModifiers      []AttrModifierDef
	SkillModifiers     []SkillModifierDef
	SkillOverrides     []SkillOverrideDef
	GuardLink          *GuardLinkDef
	StackScope         StackScope
	StackPolicy        StackPolicy
	MaxStacks          int32
	MagnitudePriority  int32 // HighestMagnitudeWins 仲裁优先级
	ExpirePolicy       ExpirePolicy
	DRGroup            DRGroup
	AffectedByTenacity *bool // nil 时继承 Preset；显式设置覆盖 Preset
	DispelCategory     DispelCategory
	DispelLevel        DispelLevel
	SyncScope          SyncScope
	AuraID             uint32
	Triggers           []EffectTriggerDef
	Hostile            bool // 标记负面/敌对效果（用于进战判定与无敌过滤）
}

// ExpandPreset 将内置默认 Preset 展开合并进 EffectDef 副本。
func (d EffectDef) ExpandPreset() EffectDef {
	return expandEffectPresetFromMap(d, defaultStatePresets)
}

func (c *Engine) expandEffectPreset(d EffectDef) EffectDef {
	if len(c.presets) > 0 {
		return expandEffectPresetFromMap(d, c.presets)
	}
	return expandEffectPresetFromMap(d, defaultStatePresets)
}

func expandEffectPresetFromMap(d EffectDef, presets map[StatePresetID]StatePresetDef) EffectDef {
	out := d
	if out.Preset == PresetNone {
		return out
	}
	p, ok := presets[out.Preset]
	if !ok {
		p, ok = defaultStatePresets[out.Preset]
		if !ok {
			return out
		}
	}
	out.ActionFlags |= p.ActionFlags
	out.DefenseFlags |= p.DefenseFlags
	if out.Behavior == BehaviorNone {
		out.Behavior = p.Behavior
		out.BehaviorPriority = p.BehaviorPriority
	}
	if out.CueAnim == CueAnimNone {
		out.CueAnim = p.CueAnim
	}
	if len(p.GrantedTags) > 0 {
		merged := make([]GameplayTag, 0, len(p.GrantedTags)+len(out.GrantedTags))
		merged = append(merged, p.GrantedTags...)
		merged = append(merged, out.GrantedTags...)
		out.GrantedTags = merged
	}
	if len(p.AttrModifiers) > 0 {
		merged := make([]AttrModifierDef, 0, len(p.AttrModifiers)+len(out.AttrModifiers))
		merged = append(merged, p.AttrModifiers...)
		merged = append(merged, out.AttrModifiers...)
		out.AttrModifiers = merged
	}
	if out.DRGroup == DRGroupNone {
		out.DRGroup = p.DRGroup
	}
	if out.AffectedByTenacity == nil {
		v := p.AffectedByTenacity
		out.AffectedByTenacity = &v
	}
	if out.DispelCategory == DispelNone {
		out.DispelCategory = p.DispelCategory
	}
	if out.DispelLevel == 0 {
		out.DispelLevel = p.DispelLevel
	}
	if p.WakeOnTakeDamage {
		out.Triggers = append(append([]EffectTriggerDef(nil), out.Triggers...), EffectTriggerDef{
			Event:               TriggerOnTakeDamage,
			RequireHPLoss:       false, // 护盾完全吸收时依然惊醒
			RemoveSelfOnTrigger: true,
		})
	}
	if p.DRGroup != DRGroupNone || out.ActionFlags != ActionNone {
		out.Hostile = true
	}
	return out
}

func (d EffectDef) isAffectedByTenacity() bool {
	if d.AffectedByTenacity == nil {
		return false
	}
	return *d.AffectedByTenacity
}

// SkillDef 是完全数据驱动的技能定义（无历史扁平 BaseDamage/HealAmount/BuffAttackBonus 字段）。
type SkillDef struct {
	SkillID               uint32
	Name                  string
	CastMode              SkillCastMode
	School                DamageSchool
	AttackForm            AttackForm
	BypassFlags           BypassFlag
	AbilityTags           []GameplayTag
	IgnoreStates          ActionFlag // 解控特权白名单（如解控技忽略 ActionNoCastActive）
	BlockedByTags         []GameplayTag
	RangeCm               int32
	Cooldown              time.Duration
	StaminaCost           int32
	OpenKiPulse           bool // 消耗精力后开启 800ms 残心回收窗
	EmpowerCost           int32
	EmpowerGrant          int32
	PoiseDamage           int32
	WindupDuration        time.Duration
	CancelWindow          time.Duration // 后摇允许提前取消的时间点
	RecoveryDuration      time.Duration
	HitstopMs             int32
	SelfOnly              bool
	RequireLOS            bool
	InterruptibleByMove   bool
	InterruptibleByCC     bool
	AllowBackstab         bool
	ThreatMulBps          int32
	FinisherMode          FinisherMode
	Delivery              *DeliveryDef // nil 或 DeliverySingleTarget 时走单体目标；非空时自动经 ExecuteDelivery 投送
	HitEffects            []EffectDef
	SelfEffects           []EffectDef
	EmpoweredHitEffects   []EffectDef
	HitEffectIDs          []string
	SelfEffectIDs         []string
	EmpoweredHitEffectIDs []string
}

// TagReactionDef 定义状态反应配方（同时支持单位异常反应如混沌/碎冰 与 GW2 Zone×Delivery 领域联携）。
type TagReactionDef struct {
	ReactionID           string
	Name                 string
	TriggerType          ReactionTriggerType
	RequireTags          []GameplayTag // 需要同时持有的精确/父级标签
	RequireDistinctPref  GameplayTag   // 匹配该前缀的去重子标签数 >= RequireDistinctCount（如 debuff.element >= 2 → 混沌）
	RequireDistinctCount int
	ZoneFieldTag         GameplayTag
	DeliveryFinisherTag  GameplayTag
	ICD                  time.Duration
	ConsumeTags          []GameplayTag // 触发后可选消耗源标签（如碎冰消耗 status.frozen）
	ResultEffect         *EffectDef
	ResultEffectID       string
	AppendHitEffects     []EffectDef
}
