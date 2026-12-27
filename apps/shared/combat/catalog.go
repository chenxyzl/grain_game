package combat

import (
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/table"
)

// 配表 DSL 解析命名常量（单一数据源，严禁魔法字符串/数字）。
const (
	// 常用消耗品与天赋前缀常量（与 table/战斗效果.xlsx 及 table/效果.xlsx 保持一致）
	EffectIDPotionHeal = "eff_potion_heal"
	EffectIDFuryElixir = "eff_fury_elixir"
	EffectIDSlashDmg   = "eff_slash_dmg"
	EffectIDBattleCry  = "eff_battle_cry"
	EffectIDMendSelf   = "eff_mend_self"
	EffectIDPyroblast  = "eff_pyroblast_dmg"
	EffectPrefixTalent = "eff_talent_"

	// 技能施法模式标识
	specCastInstant  = "instant"
	specCastCastTime = "cast_time"
	specCastChannel  = "channel"
	specCastPassive  = "passive"

	// 伤害/技能系别标识
	specSchoolPhysical  = "physical"
	specSchoolFire      = "fire"
	specSchoolFrost     = "frost"
	specSchoolLightning = "lightning"
	specSchoolShadow    = "shadow"
	specSchoolHoly      = "holy"
	specSchoolTrue      = "true"

	// 攻击形态标识
	specAttackNormal = "normal"
	specAttackThrust = "thrust"
	specAttackSweep  = "sweep"
	specAttackGrab   = "grab"
	specAttackBurst  = "burst"

	// 属性槽位标识
	specAttrMaxHP        = "max_hp"
	specAttrAttack       = "attack"
	specAttrDefense      = "defense"
	specAttrMoveSpeed    = "move_speed"
	specAttrCritChance   = "crit_chance"
	specAttrCritMult     = "crit_mult"
	specAttrDodgeChance  = "dodge_chance"
	specAttrDamageBonus  = "damage_bonus"
	specAttrDamageTaken  = "damage_taken"
	specAttrDamageReduce = "damage_reduce"
	specAttrTenacity     = "tenacity"
	specAttrHealReceived = "heal_received"
	specAttrThreatMul    = "threat_mul"
	specAttrStaminaRegen = "stamina_regen"
	specAttrPoiseRegen   = "poise_regen"

	// 属性修饰运算标识
	specOpFlat      = "flat"
	specOpPctAdd    = "pct_add"
	specOpPctMul    = "pct_mul"
	specOpFinalFlat = "final_flat"
	specOpOverride  = "override"
	specOpSlowMax   = "slow_max"
	specOpDRMax     = "dr_max"

	// 叠层域 / 叠层策略 / 同步范围标识
	specScopeTarget = "target"
	specScopeCaster = "caster"

	specPolicyIndependent   = "independent"
	specPolicyRefresh       = "refresh"
	specPolicyStackRefresh  = "stack_refresh"
	specPolicyStackIndep    = "stack_independent"
	specPolicyExtend        = "extend"
	specPolicyHighestWins   = "highest_wins"

	specSyncSelf        = "self"
	specSyncTargetParty = "target_party"
	specSyncAOIAll      = "aoi_all"

	// 强制运动类型标识
	specMotionPull      = "pull"
	specMotionKnockdown = "knockdown"
	specMotionKnockback = "knockback"
	specMotionAirborne  = "airborne"
	specMotionDash      = "dash"
	specMotionSlamDown  = "slam_down"
	specMotionAttach    = "attach"

	// 技能改写器令牌前缀
	specModSkill      = "skill"
	specModTag        = "tag"
	specModCD         = "cd"
	specModCDPct      = "cd_pct"
	specModRange      = "range"
	specModStaminaPct = "stamina_pct"
	specModDmgPct     = "dmg_pct"
	specModPoisePct   = "poise_pct"
	specModExtraHit   = "extra_hit"
	specModExtraSelf  = "extra_self"

	// 触发器事件与目标标识
	specEvOnApply      = "on_apply"
	specEvOnExpire     = "on_expire"
	specEvOnDispel     = "on_dispel"
	specEvOnHitDealt   = "on_hit_dealt"
	specEvOnTakeDamage = "on_take_damage"
	specEvOnCrit       = "on_crit"
	specEvOnKill       = "on_kill"
	specEvOnWall       = "on_wall_collide"
	specEvOnLand       = "on_land"
	specEvOnParry      = "on_parry"
	specEvOnEvade      = "on_evade"
	specEvOnInterrupt  = "on_interrupt"
	specEvOnBreak      = "on_break"

	specTgtSelf     = "self"
	specTgtAttacker = "attacker"
	specTgtVictim   = "victim"
	specTgtSource   = "source"

	// 空间投送类型标识
	specDelivProjectile = "projectile"
	specDelivCircle     = "circle"
	specDelivSector     = "sector"
	specDelivRect       = "rect"
	specDelivZone       = "zone"
	specDelivChain      = "chain"
	specDelivObstacle   = "obstacle"

	// 分隔符与布尔字面量常量
	specSepSemi  = ";"
	specSepPipe  = "|"
	specSepColon = ":"
	specSepComma = ","
	specBoolOne  = "1"
	specBoolTrue = "true"

	// 缺省数值常量（与 table 初始消耗品配表一致）
	defaultPotionHealValue    int32 = 250
	defaultFuryElixirAtkBonus int64 = 35
	defaultFuryElixirDurMs    int32 = 30000
	defaultSlashDmgValue      int32 = 120
	defaultBattleCryAtkBonus  int64 = 40
	defaultBattleCryDurMs     int32 = 8000
	defaultMendHealValue      int32 = 200
	defaultPyroblastDmgValue  int32 = 220
)

// CompiledCatalog 为全服只读共享、通过 atomic.Pointer 无锁热切换的战斗配表编译快照。
type CompiledCatalog struct {
	SourceTable *table.Table
	Presets     map[StatePresetID]StatePresetDef
	Effects     map[string]EffectDef
	Auras       map[uint32]AuraDef
	Reactions   []TagReactionDef
	Skills      map[uint32]SkillDef
}

var activeCatalog atomic.Pointer[CompiledCatalog]

// ActiveCatalog 返回与当前 table.Get() 同步的最新只读编译目录（无锁 atomic.Pointer，检测配表热更自动重编）。
func ActiveCatalog() *CompiledCatalog {
	tbl := table.Get()
	cur := activeCatalog.Load()
	if cur != nil && cur.SourceTable == tbl {
		return cur
	}
	var next *CompiledCatalog
	if tbl != nil && tbl.SkillTable != nil && tbl.CombatEffectTable != nil {
		next = CompileCatalog(tbl)
	} else {
		next = canonicalDefaultCatalog()
	}
	activeCatalog.Store(next)
	return next
}

// ResetCatalogForTest 仅供测试清理缓存的目录快照。
func ResetCatalogForTest() {
	activeCatalog.Store(nil)
}

// CompileCatalog 将三层配置表（状态预设/战斗效果/光环/状态反应/技能）一次性编译为运行期只读快照。
func CompileCatalog(tbl *table.Table) *CompiledCatalog {
	cat := &CompiledCatalog{
		SourceTable: tbl,
		Presets:     DefaultStatePresets(),
		Effects:     make(map[string]EffectDef),
		Auras:       make(map[uint32]AuraDef),
		Skills:      make(map[uint32]SkillDef),
	}
	if tbl == nil {
		return cat
	}

	// 1. 状态预设表（合并覆盖内置默认预设，保留内置 WakeOnTakeDamage / AttrModifiers 默认语义）
	if tbl.StatePresetTable != nil {
		tbl.StatePresetTable.Range(func(id string, elem *table.StatePresetElem) bool {
			if elem == nil {
				return true
			}
			pid := StatePresetID(strings.TrimSpace(id))
			p := cat.Presets[pid]
			p.ID = pid
			p.ActionFlags = ActionFlag(elem.GetActionFlags())
			p.DefenseFlags = DefenseFlag(elem.GetDefenseFlags())
			p.Behavior = BehaviorType(elem.GetBehavior())
			if p.Behavior != BehaviorNone && p.BehaviorPriority == 0 {
				p.BehaviorPriority = defaultBehaviorPriority(p.Behavior)
			}
			p.CueAnim = CueAnimOverride(elem.GetCueAnim())
			if tags := parseTagList(elem.GetGrantedTags()); len(tags) > 0 {
				p.GrantedTags = tags
			}
			p.DRGroup = DRGroup(elem.GetDrGroup())
			p.AffectedByTenacity = elem.GetAffectedByTenacity()
			p.DispelCategory = DispelCategory(elem.GetDispelCategory())
			p.DispelLevel = DispelLevel(elem.GetDispelLevel())
			cat.Presets[pid] = p
			return true
		})
	}

	// 2. 战斗效果表第一遍：解析全部基础字段（skillModSpec 的 extra_hit / extra_self 在第二遍回填）
	type pendingSkillMod struct {
		effectID string
		rawSpec  string
	}
	var pendingMods []pendingSkillMod
	if tbl.CombatEffectTable != nil {
		tbl.CombatEffectTable.Range(func(id string, elem *table.CombatEffectElem) bool {
			if elem == nil {
				return true
			}
			def := compileEffectElem(elem)
			cat.Effects[id] = def
			if strings.TrimSpace(elem.GetSkillModSpec()) != "" {
				pendingMods = append(pendingMods, pendingSkillMod{effectID: id, rawSpec: elem.GetSkillModSpec()})
			}
			return true
		})
	}
	// 2.5 第二遍解析 skillModSpec（引用同表其他 EffectDef）
	for _, pm := range pendingMods {
		def := cat.Effects[pm.effectID]
		if mods := parseSkillModSpec(pm.rawSpec, cat.Effects); len(mods) > 0 {
			def.SkillModifiers = mods
			cat.Effects[pm.effectID] = def
		}
	}

	// 3. 光环表
	if tbl.AuraTable != nil {
		tbl.AuraTable.Range(func(id uint32, elem *table.AuraElem) bool {
			if elem == nil {
				return true
			}
			scanInt := time.Duration(elem.GetScanIntervalMs()) * time.Millisecond
			if scanInt <= 0 {
				scanInt = DefaultAuraScanInterval
			}
			linger := time.Duration(elem.GetLingerMs()) * time.Millisecond
			if linger <= 0 {
				linger = DefaultAuraLingerDuration
			}
			auraDef := AuraDef{
				AuraID:             elem.GetId(),
				AuraGroup:          strings.TrimSpace(elem.GetAuraGroup()),
				RadiusCm:           elem.GetRadiusCm(),
				ScanInterval:       scanInt,
				LingerDuration:     linger,
				IncludeSelf:        elem.GetIncludeSelf(),
				DisableOnOwnerDead: elem.GetDisableOnOwnerDead(),
				DisableOnBreak:     elem.GetDisableOnBreak(),
				ChildEffectID:      strings.TrimSpace(elem.GetChildEffectId()),
				Filter: TargetFilter{
					Relation:    parseTargetRelation(elem.GetFilterRelation()),
					MaxTargets:  int(elem.GetMaxTargets()),
					IncludeSelf: elem.GetIncludeSelf(),
				},
			}
			if child, ok := cat.Effects[auraDef.ChildEffectID]; ok {
				cp := child
				auraDef.ChildEffect = &cp
			}
			cat.Auras[id] = auraDef
			return true
		})
	}

	// 4. 状态反应表
	if tbl.ReactionTable != nil {
		tbl.ReactionTable.Range(func(_ string, elem *table.ReactionElem) bool {
			if elem == nil {
				return true
			}
			rx := TagReactionDef{
				ReactionID:           strings.TrimSpace(elem.GetId()),
				Name:                 strings.TrimSpace(elem.GetName()),
				TriggerType:          parseReactionType(elem.GetTriggerType()),
				RequireTags:          parseTagList(elem.GetRequireTags()),
				RequireDistinctPref:  GameplayTag(strings.TrimSpace(elem.GetRequireDistinctPrefix())),
				RequireDistinctCount: int(elem.GetRequireDistinctCount()),
				ZoneFieldTag:         GameplayTag(strings.TrimSpace(elem.GetZoneFieldTag())),
				DeliveryFinisherTag:  GameplayTag(strings.TrimSpace(elem.GetDeliveryFinisherTag())),
				ICD:                  time.Duration(elem.GetIcdMs()) * time.Millisecond,
				ConsumeTags:          parseTagList(elem.GetConsumeTags()),
				ResultEffectID:       strings.TrimSpace(elem.GetResultEffectId()),
			}
			for _, eid := range parseCSVStrings(elem.GetAppendHitEffectIds()) {
				if ef, ok := cat.Effects[eid]; ok {
					rx.AppendHitEffects = append(rx.AppendHitEffects, ef)
				}
			}
			cat.Reactions = append(cat.Reactions, rx)
			return true
		})
	}

	// 5. 技能表
	if tbl.SkillTable != nil {
		tbl.SkillTable.Range(func(id uint32, elem *table.SkillElem) bool {
			if elem == nil {
				return true
			}
			cat.Skills[id] = compileSkillElem(elem)
			return true
		})
	}

	return cat
}

func compileEffectElem(elem *table.CombatEffectElem) EffectDef {
	def := EffectDef{
		EffectID:          strings.TrimSpace(elem.GetId()),
		Name:              strings.TrimSpace(elem.GetName()),
		DurationType:      parseDurationType(elem.GetDurationType()),
		Duration:          time.Duration(elem.GetDurationMs()) * time.Millisecond,
		TickPeriod:        time.Duration(elem.GetTickPeriodMs()) * time.Millisecond,
		Preset:            StatePresetID(strings.TrimSpace(elem.GetPreset())),
		GrantedTags:       parseTagList(elem.GetGrantedTags()),
		CancelTags:        parseTagList(elem.GetCancelTags()),
		AttrModifiers:     parseAttrModSpec(elem.GetAttrModSpec()),
		Motion:            parseMotionSpec(elem.GetMotionSpec()),
		Triggers:          parseTriggerSpec(elem.GetTriggerSpec()),
		StackScope:        parseStackScope(elem.GetStackScope()),
		StackPolicy:       parseStackPolicy(elem.GetStackPolicy()),
		MaxStacks:         elem.GetMaxStacks(),
		MagnitudePriority: elem.GetMagnitudePriority(),
		SyncScope:         parseSyncScope(elem.GetSyncScope()),
		AuraID:            elem.GetAuraId(),
		Hostile:           elem.GetHostile(),
	}
	school := parseDamageSchool(elem.GetDamageSchool())
	if kind := parseInstantOpKind(elem.GetInstantOpKind()); kind != InstantOpNone {
		op := &InstantOpDef{
			Kind:      kind,
			School:    school,
			BaseValue: elem.GetOpBaseValue(),
			ScaleBps:  elem.GetOpScaleBps(),
		}
		if attr, ok := parseAttrKey(elem.GetOpScaleAttr()); ok {
			op.ScaleAttr = attr
		}
		if kind == InstantOpDismount {
			op.Dismount = true
		}
		def.InstantOp = op
	}
	if pKind := parseInstantOpKind(elem.GetPeriodicOpKind()); pKind != InstantOpNone {
		def.PeriodicOp = &InstantOpDef{
			Kind:      pKind,
			School:    school,
			BaseValue: elem.GetPeriodicValue(),
		}
	}
	return def
}

func compileSkillElem(elem *table.SkillElem) SkillDef {
	return SkillDef{
		SkillID:               elem.GetId(),
		Name:                  strings.TrimSpace(elem.GetName()),
		CastMode:              parseCastMode(elem.GetCastMode()),
		School:                parseDamageSchool(elem.GetSchool()),
		AttackForm:            parseAttackForm(elem.GetAttackForm()),
		AbilityTags:           parseTagList(elem.GetAbilityTags()),
		RangeCm:               elem.GetRangeCm(),
		Cooldown:              time.Duration(elem.GetCooldownMs()) * time.Millisecond,
		StaminaCost:           elem.GetStaminaCost(),
		OpenKiPulse:           elem.GetOpenKiPulse(),
		EmpowerCost:           elem.GetEmpowerCost(),
		PoiseDamage:           elem.GetPoiseDamage(),
		SelfOnly:              elem.GetSelfOnly(),
		WindupDuration:        time.Duration(elem.GetWindupMs()) * time.Millisecond,
		CancelWindow:          time.Duration(elem.GetCancelWindowMs()) * time.Millisecond,
		RecoveryDuration:      time.Duration(elem.GetRecoveryMs()) * time.Millisecond,
		HitstopMs:             elem.GetHitstopMs(),
		InterruptibleByMove:   elem.GetInterruptibleByMove(),
		InterruptibleByCC:     elem.GetInterruptibleByCC(),
		RequireLOS:            elem.GetRequireLOS(),
		Delivery:              parseDeliverySpec(elem.GetDeliverySpec()),
		HitEffectIDs:          parseCSVStrings(elem.GetHitEffectIds()),
		SelfEffectIDs:         parseCSVStrings(elem.GetSelfEffectIds()),
		EmpoweredHitEffectIDs: parseCSVStrings(elem.GetEmpoweredHitEffectIds()),
	}
}

func canonicalDefaultCatalog() *CompiledCatalog {
	cat := &CompiledCatalog{
		Presets: DefaultStatePresets(),
		Effects: map[string]EffectDef{
			EffectIDSlashDmg: {
				EffectID:     EffectIDSlashDmg,
				Name:         "Slash",
				DurationType: DurationInstant,
				Hostile:      true,
				InstantOp:    &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: defaultSlashDmgValue},
			},
			EffectIDBattleCry: {
				EffectID:      EffectIDBattleCry,
				Name:          "BattleCry",
				DurationType:  DurationTimed,
				Duration:      time.Duration(defaultBattleCryDurMs) * time.Millisecond,
				GrantedTags:   []GameplayTag{TagBuffBattleCry},
				AttrModifiers: []AttrModifierDef{{Attr: AttrAttack, Op: AttrOpFlatAdd, Value: defaultBattleCryAtkBonus}},
				StackPolicy:   StackPolicyRefreshDuration,
				SyncScope:     SyncScopeTargetAndParty,
			},
			EffectIDMendSelf: {
				EffectID:     EffectIDMendSelf,
				Name:         "Mend",
				DurationType: DurationInstant,
				InstantOp:    &InstantOpDef{Kind: InstantOpHeal, School: SchoolHoly, BaseValue: defaultMendHealValue},
			},
			EffectIDPyroblast: {
				EffectID:     EffectIDPyroblast,
				Name:         "Pyroblast",
				DurationType: DurationInstant,
				Hostile:      true,
				InstantOp:    &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: defaultPyroblastDmgValue},
			},
			EffectIDPotionHeal: {
				EffectID:     EffectIDPotionHeal,
				Name:         "Health Potion",
				DurationType: DurationInstant,
				InstantOp:    &InstantOpDef{Kind: InstantOpHeal, School: SchoolHoly, BaseValue: defaultPotionHealValue},
			},
			EffectIDFuryElixir: {
				EffectID:      EffectIDFuryElixir,
				Name:          "Fury Elixir",
				DurationType:  DurationTimed,
				Duration:      time.Duration(defaultFuryElixirDurMs) * time.Millisecond,
				GrantedTags:   []GameplayTag{TagBuffBattleCry},
				AttrModifiers: []AttrModifierDef{{Attr: AttrAttack, Op: AttrOpFlatAdd, Value: defaultFuryElixirAtkBonus}},
				StackPolicy:   StackPolicyRefreshDuration,
				SyncScope:     SyncScopeTargetAndParty,
			},
		},
		Auras: make(map[uint32]AuraDef),
		Skills: map[uint32]SkillDef{
			SkillIDSlash: {
				SkillID:      SkillIDSlash,
				Name:         "Slash",
				RangeCm:      500,
				Cooldown:     1500 * time.Millisecond,
				AbilityTags:  []GameplayTag{TagAbilityBasicAttack},
				HitEffectIDs: []string{EffectIDSlashDmg},
			},
			SkillIDBattleCry: {
				SkillID:       SkillIDBattleCry,
				Name:          "BattleCry",
				SelfOnly:      true,
				Cooldown:      8 * time.Second,
				SelfEffectIDs: []string{EffectIDBattleCry},
			},
			SkillIDMend: {
				SkillID:       SkillIDMend,
				Name:          "Mend",
				SelfOnly:      true,
				Cooldown:      5 * time.Second,
				SelfEffectIDs: []string{EffectIDMendSelf},
			},
			SkillIDPyroblast: {
				SkillID:             SkillIDPyroblast,
				Name:                "Pyroblast",
				CastMode:            CastModeCastTime,
				School:              SchoolFire,
				AbilityTags:         []GameplayTag{TagAbilityElementFire},
				RangeCm:             1200,
				Cooldown:            6 * time.Second,
				WindupDuration:      400 * time.Millisecond,
				RecoveryDuration:    200 * time.Millisecond,
				InterruptibleByMove: true,
				InterruptibleByCC:   true,
				RequireLOS:          true,
				HitEffectIDs:        []string{EffectIDPyroblast},
			},
		},
	}
	return cat
}

func parseCSVStrings(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, s := range strings.Split(raw, specSepComma) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parseTagList(raw string) []GameplayTag {
	strs := parseCSVStrings(raw)
	if len(strs) == 0 {
		return nil
	}
	out := make([]GameplayTag, 0, len(strs))
	for _, s := range strs {
		out = append(out, GameplayTag(s))
	}
	return out
}

func parseDurationType(s string) EffectDurationType {
	switch strings.TrimSpace(s) {
	case table.CombatDurTimed:
		return DurationTimed
	case table.CombatDurInfinite:
		return DurationInfinite
	default:
		return DurationInstant
	}
}

func parseCastMode(s string) SkillCastMode {
	switch strings.TrimSpace(s) {
	case specCastCastTime:
		return CastModeCastTime
	case specCastChannel:
		return CastModeChannel
	case specCastPassive:
		return CastModePassive
	default:
		return CastModeInstant
	}
}

func parseDamageSchool(s string) DamageSchool {
	switch strings.TrimSpace(s) {
	case specSchoolFire:
		return SchoolFire
	case specSchoolFrost:
		return SchoolFrost
	case specSchoolLightning:
		return SchoolLightning
	case specSchoolShadow:
		return SchoolShadow
	case specSchoolHoly:
		return SchoolHoly
	case specSchoolTrue:
		return SchoolTrue
	default:
		return SchoolPhysical
	}
}

func parseAttackForm(s string) AttackForm {
	switch strings.TrimSpace(s) {
	case specAttackThrust:
		return AttackFormThrust
	case specAttackSweep:
		return AttackFormSweep
	case specAttackGrab:
		return AttackFormGrab
	case specAttackBurst:
		return AttackFormBurst
	default:
		return AttackFormNormal
	}
}

func parseInstantOpKind(s string) InstantOpKind {
	switch strings.TrimSpace(s) {
	case table.CombatOpDamage:
		return InstantOpDamage
	case table.CombatOpHeal:
		return InstantOpHeal
	case table.CombatOpShield:
		return InstantOpShield
	case table.CombatOpPoiseDamage:
		return InstantOpPoiseDamage
	case table.CombatOpDispel:
		return InstantOpDispel
	case table.CombatOpDismount:
		return InstantOpDismount
	case table.CombatOpSchoolLockout:
		return InstantOpSchoolLockout
	default:
		return InstantOpNone
	}
}

func parseAttrKey(s string) (AttrKey, bool) {
	switch strings.TrimSpace(s) {
	case specAttrMaxHP:
		return AttrMaxHP, true
	case specAttrAttack:
		return AttrAttack, true
	case specAttrDefense:
		return AttrDefense, true
	case specAttrMoveSpeed:
		return AttrMoveSpeed, true
	case specAttrCritChance:
		return AttrCritChanceBps, true
	case specAttrCritMult:
		return AttrCritMultBps, true
	case specAttrDodgeChance:
		return AttrDodgeChanceBps, true
	case specAttrDamageBonus:
		return AttrDamageBonusBps, true
	case specAttrDamageTaken:
		return AttrDamageTakenBps, true
	case specAttrDamageReduce:
		return AttrDamageReduceBps, true
	case specAttrTenacity:
		return AttrTenacityBps, true
	case specAttrHealReceived:
		return AttrHealReceivedBps, true
	case specAttrThreatMul:
		return AttrThreatMulBps, true
	case specAttrStaminaRegen:
		return AttrStaminaRegenBps, true
	case specAttrPoiseRegen:
		return AttrPoiseRegenBps, true
	default:
		return 0, false
	}
}

func parseAttrModOp(s string) (AttrModOp, bool) {
	switch strings.TrimSpace(s) {
	case specOpFlat:
		return AttrOpFlatAdd, true
	case specOpPctAdd:
		return AttrOpPctAdd, true
	case specOpPctMul:
		return AttrOpPctMul, true
	case specOpFinalFlat:
		return AttrOpFinalFlat, true
	case specOpOverride:
		return AttrOpOverride, true
	case specOpSlowMax:
		return AttrOpSlowMax, true
	case specOpDRMax:
		return AttrOpDamageReduceMax, true
	default:
		return 0, false
	}
}

func parseAttrModSpec(raw string) []AttrModifierDef {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []AttrModifierDef
	for _, entry := range strings.Split(raw, specSepSemi) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, specSepColon)
		if len(parts) < 3 {
			continue
		}
		attr, okA := parseAttrKey(parts[0])
		op, okO := parseAttrModOp(parts[1])
		val, errV := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
		if !okA || !okO || errV != nil {
			continue
		}
		out = append(out, AttrModifierDef{Attr: attr, Op: op, Value: val})
	}
	return out
}

func parseMotionSpec(raw string) *MotionDef {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, specSepColon)
	var mt MotionType
	dirMode := MotionDirAwayFromSource
	overlap := MotionOverlapOverride
	switch strings.TrimSpace(parts[0]) {
	case specMotionPull:
		mt = MotionPull
		dirMode = MotionDirTowardSource
		overlap = MotionOverlapVectorSum
	case specMotionKnockdown:
		mt = MotionKnockdown
	case specMotionKnockback:
		mt = MotionKnockback
	case specMotionAirborne:
		mt = MotionAirborne
		overlap = MotionOverlapExtend
	case specMotionDash:
		mt = MotionDash
		dirMode = MotionDirCasterFacing
	case specMotionSlamDown:
		mt = MotionSlamDown
	case specMotionAttach:
		mt = MotionAttach
	default:
		return nil
	}
	def := &MotionDef{
		Type:          mt,
		Priority:      defaultMotionPriority(mt),
		DirMode:       dirMode,
		OverlapPolicy: overlap,
	}
	if len(parts) >= 2 {
		if v, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil {
			def.SpeedCmPerSec = int32(v)
		}
	}
	if len(parts) >= 3 {
		if v, err := strconv.Atoi(strings.TrimSpace(parts[2])); err == nil {
			if mt == MotionAirborne || mt == MotionSlamDown {
				def.InitVelZCmSec = int32(v)
			} else {
				def.DistanceCm = int32(v)
			}
		}
	}
	if len(parts) >= 4 {
		p3 := strings.TrimSpace(parts[3])
		def.StopOnWall = p3 == specBoolOne || strings.EqualFold(p3, specBoolTrue)
	}
	return def
}

func parseSkillModSpec(raw string, effects map[string]EffectDef) []SkillModifierDef {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []SkillModifierDef
	for _, entry := range strings.Split(raw, specSepSemi) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		var mod SkillModifierDef
		hasRule := false
		for _, tok := range strings.Split(entry, specSepPipe) {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			k, v, ok := strings.Cut(tok, specSepColon)
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			switch k {
			case specModSkill:
				if id, err := strconv.ParseUint(v, 10, 32); err == nil {
					mod.TargetSkillID = uint32(id)
					hasRule = true
				}
			case specModTag:
				mod.TargetAbilityTag = GameplayTag(v)
				hasRule = true
			case specModCD:
				if n, err := strconv.Atoi(v); err == nil {
					mod.CooldownDeltaMs = int32(n)
				}
			case specModCDPct:
				if n, err := strconv.Atoi(v); err == nil {
					mod.CooldownPctBps = int32(n)
				}
			case specModRange:
				if n, err := strconv.Atoi(v); err == nil {
					mod.RangeDeltaCm = int32(n)
				}
			case specModStaminaPct:
				if n, err := strconv.Atoi(v); err == nil {
					mod.StaminaCostPctBps = int32(n)
				}
			case specModDmgPct:
				if n, err := strconv.Atoi(v); err == nil {
					mod.DamagePctAddBps = int32(n)
				}
			case specModPoisePct:
				if n, err := strconv.Atoi(v); err == nil {
					mod.PoiseDamagePctAddBps = int32(n)
				}
			case specModExtraHit:
				for _, eid := range parseCSVStrings(v) {
					if ef, exists := effects[eid]; exists {
						mod.ExtraHitEffects = append(mod.ExtraHitEffects, ef)
					}
				}
			case specModExtraSelf:
				for _, eid := range parseCSVStrings(v) {
					if ef, exists := effects[eid]; exists {
						mod.ExtraSelfEffects = append(mod.ExtraSelfEffects, ef)
					}
				}
			}
		}
		if hasRule {
			out = append(out, mod)
		}
	}
	return out
}

func parseTriggerEvent(s string) TriggerEvent {
	switch strings.TrimSpace(s) {
	case specEvOnApply:
		return TriggerOnApply
	case specEvOnExpire:
		return TriggerOnExpire
	case specEvOnDispel:
		return TriggerOnDispel
	case specEvOnHitDealt:
		return TriggerOnDealDamage
	case specEvOnTakeDamage:
		return TriggerOnTakeDamage
	case specEvOnCrit:
		return TriggerOnCrit
	case specEvOnKill:
		return TriggerOnKill
	case specEvOnWall:
		return TriggerOnWallCollide
	case specEvOnLand:
		return TriggerOnLand
	case specEvOnParry:
		return TriggerOnParrySuccess
	case specEvOnEvade:
		return TriggerOnEvadeHit
	case specEvOnInterrupt:
		return TriggerOnInterruptSuccess
	case specEvOnBreak:
		return TriggerOnBreak
	default:
		return TriggerNone
	}
}

func parseTriggerTarget(s string) TriggerTarget {
	switch strings.TrimSpace(s) {
	case specTgtAttacker:
		return TriggerTargetAttacker
	case specTgtVictim:
		return TriggerTargetVictim
	case specTgtSource:
		return TriggerTargetSource
	default:
		return TriggerTargetSelf
	}
}

func parseTriggerSpec(raw string) []EffectTriggerDef {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []EffectTriggerDef
	for _, entry := range strings.Split(raw, specSepSemi) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, specSepColon)
		if len(parts) < 4 {
			continue
		}
		ev := parseTriggerEvent(parts[0])
		if ev == TriggerNone {
			continue
		}
		icdMs, _ := strconv.Atoi(strings.TrimSpace(parts[2]))
		subs := parseCSVStrings(parts[3])
		if len(subs) == 0 {
			continue
		}
		out = append(out, EffectTriggerDef{
			Event:        ev,
			Target:       parseTriggerTarget(parts[1]),
			ICD:          time.Duration(icdMs) * time.Millisecond,
			SubEffectIDs: subs,
		})
	}
	return out
}

func parseStackScope(s string) StackScope {
	if strings.TrimSpace(s) == specScopeCaster {
		return StackScopeByCaster
	}
	return StackScopeByTarget
}

func parseStackPolicy(s string) StackPolicy {
	switch strings.TrimSpace(s) {
	case specPolicyIndependent:
		return StackPolicyIndependent
	case specPolicyStackRefresh:
		return StackPolicyStackAndRefresh
	case specPolicyStackIndep:
		return StackPolicyStackIndependentTimer
	case specPolicyExtend:
		return StackPolicyExtendDuration
	case specPolicyHighestWins:
		return StackPolicyHighestMagnitudeWins
	default:
		return StackPolicyRefreshDuration
	}
}

func parseSyncScope(s string) SyncScope {
	switch strings.TrimSpace(s) {
	case specSyncSelf:
		return SyncScopeSelfOnly
	case specSyncAOIAll:
		return SyncScopeAOIAll
	default:
		return SyncScopeTargetAndParty
	}
}

func parseTargetRelation(s string) TargetFilterRelation {
	switch strings.TrimSpace(s) {
	case table.CombatFilterFriendly:
		return FilterFriendly
	case table.CombatFilterParty:
		return FilterParty
	case table.CombatFilterSelf:
		return FilterSelf
	case table.CombatFilterAny:
		return FilterAny
	default:
		return FilterEnemy
	}
}

func parseReactionType(s string) ReactionTriggerType {
	if strings.TrimSpace(s) == table.ReactionTypeZoneDelivery {
		return ReactionTriggerZoneDelivery
	}
	return ReactionTriggerUnitTags
}

func parseDeliverySpec(raw string) *DeliveryDef {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, specSepColon)
	atoi32 := func(idx int) int32 {
		if idx >= len(parts) {
			return 0
		}
		v, _ := strconv.Atoi(strings.TrimSpace(parts[idx]))
		return int32(v)
	}
	strAt := func(idx int) string {
		if idx >= len(parts) {
			return ""
		}
		return strings.TrimSpace(parts[idx])
	}

	switch strAt(0) {
	case specDelivProjectile:
		return &DeliveryDef{
			Type:          DeliveryProjectile,
			SpeedCmPerSec: atoi32(1),
			LengthCm:      atoi32(2),
			RadiusCm:      atoi32(3),
			PierceCount:   int(atoi32(4)),
			Interceptable: true,
			FinisherTag:   GameplayTag(strAt(5)),
			Filter:        TargetFilter{Relation: FilterEnemy},
		}
	case specDelivCircle:
		return &DeliveryDef{
			Type:        DeliveryCircleAOE,
			RadiusCm:    atoi32(1),
			FinisherTag: GameplayTag(strAt(4)),
			Filter: TargetFilter{
				Relation:   parseTargetRelation(strAt(2)),
				MaxTargets: int(atoi32(3)),
			},
		}
	case specDelivSector:
		halfAngle, _ := strconv.ParseFloat(strAt(2), 64)
		return &DeliveryDef{
			Type:         DeliverySectorAOE,
			RadiusCm:     atoi32(1),
			HalfAngleDeg: halfAngle,
			FinisherTag:  GameplayTag(strAt(5)),
			Filter: TargetFilter{
				Relation:   parseTargetRelation(strAt(3)),
				MaxTargets: int(atoi32(4)),
			},
		}
	case specDelivRect:
		return &DeliveryDef{
			Type:        DeliveryRectAOE,
			LengthCm:    atoi32(1),
			WidthCm:     atoi32(2),
			FinisherTag: GameplayTag(strAt(5)),
			Filter: TargetFilter{
				Relation:   parseTargetRelation(strAt(3)),
				MaxTargets: int(atoi32(4)),
			},
		}
	case specDelivZone:
		return &DeliveryDef{
			Type:       DeliveryGroundZone,
			RadiusCm:   atoi32(1),
			Duration:   time.Duration(atoi32(2)) * time.Millisecond,
			TickPeriod: time.Duration(atoi32(3)) * time.Millisecond,
			FieldTags:  parseTagList(strAt(5)),
			Filter:     TargetFilter{Relation: parseTargetRelation(strAt(4))},
		}
	case specDelivChain:
		return &DeliveryDef{
			Type:        DeliveryChain,
			MaxJumps:    int(atoi32(1)),
			JumpRangeCm: atoi32(2),
			Filter:      TargetFilter{Relation: parseTargetRelation(strAt(3))},
		}
	case specDelivObstacle:
		return &DeliveryDef{
			Type:          DeliveryObstacle,
			RadiusCm:      atoi32(1),
			Duration:      time.Duration(atoi32(2)) * time.Millisecond,
			ObstacleMaxHP: atoi32(3),
		}
	default:
		return nil
	}
}
