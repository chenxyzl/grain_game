package combat

import (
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

