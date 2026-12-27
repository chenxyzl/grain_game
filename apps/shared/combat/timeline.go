package combat

import (
	"math"
	"time"

	"grain_game/apps/shared/world"
)

// ActiveCast 追踪无 GCD 动作技能施法状态机（Windup -> Impact -> CancelWindow / Recovery -> Idle）。
type ActiveCast struct {
	CastID        string
	SkillID       uint32
	TargetID      world.ID
	Phase         CastPhase
	StartedAt     time.Time
	ImpactAt      time.Time
	CancelAt      time.Time
	RecoveryAt    time.Time
	ClientRTT     time.Duration
	Impacted      bool
	Empowered     bool
}

// BufferedCastInput 200ms 单槽动作预输入缓冲。
type BufferedCastInput struct {
	SkillID   uint32
	CastID    string
	ClientRTT time.Duration
	ExpiresAt time.Time
}

// ActionInput 描述高频动作输入（弹反/格挡/闪避/残心/受身/取消读条/反制）。
type ActionInput struct {
	Type      ActionInputType
	AimYaw    float64
	ClientRTT time.Duration
}

// ActionOutcome 汇报动作输入执行结果。
type ActionOutcome struct {
	Success         bool
	StaminaRestored int32
	ZonePurged      bool
	ParryWindowEnd  time.Time
}

// resolvedSkill 聚合基础 SkillDef 与单位身上生效的 SkillModifier / SkillOverride 改写结果。
type resolvedSkill struct {
	Def             SkillDef
	Delivery        *DeliveryDef
	Cooldown        time.Duration
	RangeCm         int32
	StaminaCost     int32
	DamagePctAddBps int32
	PoisePctAddBps  int32
	ExtraHit        []EffectDef
	ExtraSelf       []EffectDef
}

// resolveSkillForUnit 解析临时变招替换（SkillOverride）并聚合所有生效的 SkillModifier。
func (c *Engine) resolveSkillForUnit(u *Unit, skillID uint32) (resolvedSkill, bool) {
	effectiveID := skillID
	if u != nil {
		// 扫描 SkillOverride（后挂载优先生效）
		for i := len(u.Effects) - 1; i >= 0; i-- {
			ef := &u.Effects[i]
			if ef.Suppressed || len(ef.Def.SkillOverrides) == 0 {
				continue
			}
			for _, ov := range ef.Def.SkillOverrides {
				if ov.SlotSkillID == skillID && ov.OverrideSkillID != 0 {
					effectiveID = ov.OverrideSkillID
					goto foundOverride
				}
			}
		}
	}
foundOverride:
	def, ok := c.skills[effectiveID]
	if !ok {
		return resolvedSkill{}, false
	}
	rs := resolvedSkill{
		Def:         def,
		Delivery:    def.Delivery,
		Cooldown:    def.Cooldown,
		RangeCm:     def.RangeCm,
		StaminaCost: def.StaminaCost,
	}
	if u == nil {
		return rs, true
	}
	var cdPctBps, stamPctBps int32
	for i := range u.Effects {
		ef := &u.Effects[i]
		if ef.Suppressed || len(ef.Def.SkillModifiers) == 0 {
			continue
		}
		for _, mod := range ef.Def.SkillModifiers {
			if !skillModifierMatches(mod, def) {
				continue
			}
			rs.Cooldown += time.Duration(mod.CooldownDeltaMs) * time.Millisecond
			cdPctBps += mod.CooldownPctBps
			rs.RangeCm += mod.RangeDeltaCm
			stamPctBps += mod.StaminaCostPctBps
			rs.DamagePctAddBps += mod.DamagePctAddBps
			rs.PoisePctAddBps += mod.PoiseDamagePctAddBps
			if len(mod.ExtraHitEffects) > 0 {
				rs.ExtraHit = append(rs.ExtraHit, mod.ExtraHitEffects...)
			}
			if len(mod.ExtraSelfEffects) > 0 {
				rs.ExtraSelf = append(rs.ExtraSelf, mod.ExtraSelfEffects...)
			}
			if mod.OverrideDelivery != nil {
				rs.Delivery = mod.OverrideDelivery
			}
		}
	}
	if cdPctBps != 0 {
		rs.Cooldown = time.Duration(int64(rs.Cooldown) * int64(BpsBase+cdPctBps) / int64(BpsBase))
	}
	if rs.Cooldown < 0 {
		rs.Cooldown = 0
	}
	if rs.RangeCm < 0 {
		rs.RangeCm = 0
	}
	if stamPctBps != 0 {
		rs.StaminaCost = int32(int64(rs.StaminaCost) * int64(BpsBase+stamPctBps) / int64(BpsBase))
	}
	if rs.StaminaCost < 0 {
		rs.StaminaCost = 0
	}
	return rs, true
}

func skillModifierMatches(mod SkillModifierDef, def SkillDef) bool {
	if mod.TargetSkillID != 0 && mod.TargetSkillID == def.SkillID {
		return true
	}
	if mod.TargetAbilityTag != "" {
		for _, tag := range def.AbilityTags {
			if tag.Matches(mod.TargetAbilityTag) {
				return true
			}
		}
	}
	return false
}

// checkSkillActionGate 校验原子能力禁止位、解控白名单与打断封系（SchoolLockout）。
func (c *Engine) checkSkillActionGate(caster *Unit, def SkillDef, now time.Time) error {
	// 打断封系校验
	if caster.SchoolLockouts != nil {
		if until, ok := caster.SchoolLockouts[def.School]; ok && now.Before(until) {
			return ErrSchoolLocked
		}
	}

	// 计算技能受哪些原子禁止位拦截
	var requiredClear ActionFlag
	isCleanse := false
	isMovement := false
	isBasic := false
	for _, tag := range def.AbilityTags {
		switch {
		case tag.Matches(TagAbilityCleanse):
			isCleanse = true
		case tag.Matches(TagAbilityMovement):
			isMovement = true
		case tag.Matches(TagAbilityBasicAttack):
			isBasic = true
		}
	}
	if isBasic {
		requiredClear |= ActionNoBasicAttack
	} else {
		requiredClear |= ActionNoCastActive
	}
	if isMovement {
		requiredClear |= ActionNoCastMovement
	}
	// 应用技能级解控白名单（IgnoreStates，例如解控技能忽略 ActionNoCastActive）
	requiredClear &^= def.IgnoreStates
	// 压制/金身（ActionNoCastCleanse）不可被常规解控白名单绕过
	if isCleanse {
		requiredClear |= ActionNoCastCleanse
	}

	if caster.State.HasAnyAction(requiredClear) {
		return ErrBlockedByState
	}
	if len(def.BlockedByTags) > 0 && caster.Tags.HasAny(def.BlockedByTags) {
		return ErrBlockedByTag
	}
	return nil
}

func (c *Engine) interruptActiveCast(u *Unit) {
	if u == nil || u.ActiveCast == nil {
		return
	}
	u.ActiveCast.Phase = CastPhaseInterrupted
	u.Tags.Remove(TagStateCasting)
	u.ActiveCast = nil
}

// OnUnitMoved 通知引擎单位发生主动位移，打断标记了 InterruptibleByMove 的读条。
func (c *Engine) OnUnitMoved(id world.ID) {
	u, ok := c.units[id]
	if !ok || u.ActiveCast == nil || u.ActiveCast.Phase != CastPhaseWindup {
		return
	}
	if sk, exists := c.skills[u.ActiveCast.SkillID]; exists && sk.InterruptibleByMove {
		c.interruptActiveCast(u)
	}
}

// BeginCast 发起无 GCD 动作技能施法：
//   - 若处于后摇取消窗口（now >= CancelAt），自动取消后摇衔接新技能；
//   - 若正在读条或未到取消点，自动暂存至 200ms 预输入缓冲（InputBuffer）在可用瞬间无缝触发；
//   - 瞬发技能立即执行判定并返回 (*CastResult, nil)。
func (c *Engine) BeginCast(casterID world.ID, skillID uint32, castID string, clientRTT time.Duration, now time.Time) (*CastResult, error) {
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
	def := rs.Def
	if !caster.Learned[skillID] && !caster.Learned[def.SkillID] {
		return nil, ErrSkillNotLearned
	}

	// 检查当前是否正在施法：若处于后摇取消窗内则立即取消后摇；否则写入 200ms 预输入缓冲或报忙。
	if caster.ActiveCast != nil {
		ac := caster.ActiveCast
		if ac.Phase == CastPhaseRecovery && !ac.CancelAt.IsZero() && !now.Before(ac.CancelAt) {
			c.interruptActiveCast(caster)
		} else if ac.Phase == CastPhaseWindup || ac.Phase == CastPhaseRecovery || ac.Phase == CastPhaseChannel {
			caster.InputBuffer = &BufferedCastInput{
				SkillID:   skillID,
				CastID:    castID,
				ClientRTT: clientRTT,
				ExpiresAt: now.Add(DefaultInputBufferWindow),
			}
			return nil, ErrAlreadyCasting
		}
	}

	if err := c.checkSkillActionGate(caster, def, now); err != nil {
		return nil, err
	}
	if castID != "" && caster.SeenCasts[castID] {
		return nil, ErrDuplicateCast
	}
	if readyAt, ok := caster.Cooldowns[def.SkillID]; ok && now.Before(readyAt) {
		return nil, ErrOnCooldown
	}
	if rs.StaminaCost > 0 && caster.Resources.Stamina < rs.StaminaCost {
		return nil, ErrInsufficientStam
	}

	if def.WindupDuration <= 0 {
		res, err := c.executeResolvedSkill(caster, rs, castID, clientRTT, now)
		if err != nil {
			return nil, err
		}
		if def.RecoveryDuration > 0 {
			cancelAt := time.Time{}
			if def.CancelWindow > 0 && def.CancelWindow < def.RecoveryDuration {
				cancelAt = now.Add(def.CancelWindow)
			}
			caster.ActiveCast = &ActiveCast{
				CastID:     castID,
				SkillID:    def.SkillID,
				TargetID:   res.TargetID,
				Phase:      CastPhaseRecovery,
				StartedAt:  now,
				ImpactAt:   now,
				CancelAt:   cancelAt,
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
	cancelAt := time.Time{}
	if def.CancelWindow > 0 {
		cancelAt = now.Add(def.WindupDuration + def.CancelWindow)
	}
	caster.ActiveCast = &ActiveCast{
		CastID:     castID,
		SkillID:    def.SkillID,
		TargetID:   targetID,
		Phase:      CastPhaseWindup,
		StartedAt:  now,
		ImpactAt:   now.Add(def.WindupDuration),
		CancelAt:   cancelAt,
		RecoveryAt: now.Add(def.WindupDuration + def.RecoveryDuration),
		ClientRTT:  clientRTT,
	}
	caster.Tags.Add(TagStateCasting)
	return nil, nil
}

// PerformAction 执行高频动作输入（弹反/格挡/闪避无敌帧/残心回精净化/倒地受身/取消读条）。
func (c *Engine) PerformAction(unitID world.ID, in ActionInput, now time.Time) (ActionOutcome, error) {
	u, ok := c.units[unitID]
	if !ok {
		return ActionOutcome{}, ErrUnitNotFound
	}
	if u.Dead {
		return ActionOutcome{}, ErrCasterDead
	}
	c.pruneExpiredEffects(u, now)

	switch in.Type {
	case ActionInputParry:
		if readyAt, ok := u.ActionCooldowns[ActionInputParry]; ok && now.Before(readyAt) {
			return ActionOutcome{}, ErrOnCooldown
		}
		if u.State.HasAnyAction(ActionNoCastActive | ActionNoBasicAttack) {
			return ActionOutcome{}, ErrBlockedByState
		}
		if !u.Resources.SpendStamina(DefaultParryStaminaCost, false, now) {
			return ActionOutcome{}, ErrInsufficientStam
		}
		// 网游 RTT 校准弹反窗（280ms + RTT 补偿）
		_, endAt := c.Rewind().CalibrateDefensiveWindow(unitID, now, DefaultParryWindow, in.ClientRTT)
		u.ActionCooldowns[ActionInputParry] = now.Add(DefaultParryMissCooldown)
		_, _ = c.ApplyEffectDef(unitID, unitID, EffectDef{
			EffectID:     SysEffectIDParryWindow,
			DurationType: DurationTimed,
			Duration:     endAt.Sub(now),
			Preset:       PresetParry,
			StackPolicy:  StackPolicyRefreshDuration,
			SyncScope:    SyncScopeAOIAll,
			Triggers: []EffectTriggerDef{
				{
					Event:  TriggerOnParrySuccess,
					Target: TriggerTargetSelf,
					InlineSubEffects: []EffectDef{{
						DurationType: DurationInstant,
						InstantOp:    &InstantOpDef{Kind: InstantOpRestoreStamina, BaseValue: DefaultParryStaminaReward},
					}},
				},
				{
					Event:  TriggerOnParrySuccess,
					Target: TriggerTargetAttacker,
					InlineSubEffects: []EffectDef{{
						DurationType: DurationInstant,
						InstantOp:    &InstantOpDef{Kind: InstantOpPoiseDamage, BaseValue: DefaultParryPoiseCounter},
					}},
				},
			},
		}, now)
		u.ParryResetOnSuccess = true
		return ActionOutcome{Success: true, ParryWindowEnd: endAt}, nil

	case ActionInputCounterThrust:
		if u.State.HasAnyAction(ActionNoCastActive | ActionNoBasicAttack) {
			return ActionOutcome{}, ErrBlockedByState
		}
		if !u.Resources.SpendStamina(DefaultCounterStaminaCost, false, now) {
			return ActionOutcome{}, ErrInsufficientStam
		}
		_, endAt := c.Rewind().CalibrateDefensiveWindow(unitID, now, DefaultParryWindow, in.ClientRTT)
		_, _ = c.ApplyEffectDef(unitID, unitID, EffectDef{
			EffectID:     SysEffectIDCounterThrust,
			DurationType: DurationTimed,
			Duration:     endAt.Sub(now),
			GrantedTags:  []GameplayTag{TagBuffCounterThrust},
			StackPolicy:  StackPolicyRefreshDuration,
			SyncScope:    SyncScopeAOIAll,
		}, now)
		return ActionOutcome{Success: true, ParryWindowEnd: endAt}, nil

	case ActionInputCounterSweep:
		if u.State.HasAnyAction(ActionNoJump | ActionNoMove) {
			return ActionOutcome{}, ErrBlockedByState
		}
		if !u.Resources.SpendStamina(DefaultCounterStaminaCost, false, now) {
			return ActionOutcome{}, ErrInsufficientStam
		}
		_, endAt := c.Rewind().CalibrateDefensiveWindow(unitID, now, DefaultParryWindow, in.ClientRTT)
		u.Z = world.TerrainHeightCm(u.Pos.X, u.Pos.Y) + DefaultCounterSweepJumpZCm
		_, _ = c.ApplyEffectDef(unitID, unitID, EffectDef{
			EffectID:     SysEffectIDCounterSweep,
			DurationType: DurationTimed,
			Duration:     endAt.Sub(now),
			GrantedTags:  []GameplayTag{TagBuffCounterSweep, TagStatusAirborne},
			StackPolicy:  StackPolicyRefreshDuration,
			SyncScope:    SyncScopeAOIAll,
		}, now)
		return ActionOutcome{Success: true, ParryWindowEnd: endAt}, nil

	case ActionInputCounterBurst:
		if u.State.HasAnyAction(ActionNoCastActive | ActionNoBasicAttack) {
			return ActionOutcome{}, ErrBlockedByState
		}
		if !u.Resources.SpendStamina(DefaultCounterStaminaCost, false, now) {
			return ActionOutcome{}, ErrInsufficientStam
		}
		_, endAt := c.Rewind().CalibrateDefensiveWindow(unitID, now, DefaultParryWindow, in.ClientRTT)
		_, _ = c.ApplyEffectDef(unitID, unitID, EffectDef{
			EffectID:     SysEffectIDCounterBurst,
			DurationType: DurationTimed,
			Duration:     endAt.Sub(now),
			GrantedTags:  []GameplayTag{TagBuffCounterBurst},
			StackPolicy:  StackPolicyRefreshDuration,
			SyncScope:    SyncScopeAOIAll,
		}, now)
		// 若当前锁定目标正在读条 AttackFormBurst 红光大招，妖反直接强断并暴削其定力！
		if u.Target != nil {
			if tgt := c.units[*u.Target]; tgt != nil && !tgt.Dead && tgt.ActiveCast != nil && tgt.ActiveCast.Phase == CastPhaseWindup {
				if sk, ok := c.skills[tgt.ActiveCast.SkillID]; ok && sk.AttackForm == AttackFormBurst {
					c.interruptActiveCast(tgt)
					if tgt.Resources.DamagePoise(DefaultCounterPoiseBurst, now) {
						c.triggerUnitBroken(unitID, tgt, now)
					}
					c.emitCombatEvent(CombatEventContext{
						Event:             TriggerOnInterruptSuccess,
						SourceID:          unitID,
						TargetID:          tgt.ID,
						InterruptedSchool: sk.School,
						Now:               now,
					})
				}
			}
		}
		return ActionOutcome{Success: true, ParryWindowEnd: endAt}, nil

	case ActionInputBlockStart:
		if u.State.HasAction(ActionNoBasicAttack) {
			return ActionOutcome{}, ErrBlockedByState
		}
		_, _ = c.ApplyEffectDef(unitID, unitID, EffectDef{
			EffectID:     SysEffectIDBlocking,
			DurationType: DurationInfinite,
			DefenseFlags: DefenseBlocking,
			StackPolicy:  StackPolicyRefreshDuration,
			SyncScope:    SyncScopeAOIAll,
		}, now)
		return ActionOutcome{Success: true}, nil

	case ActionInputBlockEnd:
		for i := len(u.Effects) - 1; i >= 0; i-- {
			if u.Effects[i].Def.EffectID == SysEffectIDBlocking {
				c.removeEffectAt(u, i, false, now)
			}
		}
		return ActionOutcome{Success: true}, nil

	case ActionInputDodge:
		if u.State.HasAnyAction(ActionNoMove | ActionNoCastMovement) {
			return ActionOutcome{}, ErrBlockedByState
		}
		if !u.Resources.SpendStamina(DefaultDodgeStaminaCost, false, now) {
			return ActionOutcome{}, ErrInsufficientStam
		}
		u.Yaw = in.AimYaw
		_, _ = c.ApplyEffectDef(unitID, unitID, EffectDef{
			EffectID:     SysEffectIDDodgeIFrame,
			DurationType: DurationTimed,
			Duration:     DefaultDodgeIFrameDuration,
			Preset:       PresetEvade,
			DefenseFlags: DefenseNoUnitCollision,
			StackPolicy:  StackPolicyRefreshDuration,
			Motion: &MotionDef{
				Type:          MotionDash,
				DirMode:       MotionDirCasterFacing,
				DistanceCm:    DefaultDodgeDistanceCm,
				SpeedCmPerSec: DefaultDodgeSpeedCmPerSec,
				StopOnWall:    true,
			},
			SyncScope: SyncScopeAOIAll,
		}, now)
		return ActionOutcome{Success: true}, nil

	case ActionInputKiPulse:
		restored, ok := u.Resources.TriggerKiPulse(now)
		if !ok {
			return ActionOutcome{}, ErrNoKiPulseWindow
		}
		purged := c.PurgeGroundZones(u.Pos, DefaultZonePurgeRadiusCm, TagZoneCorrupt)
		c.zonePurgeCount += max(1, purged)
		return ActionOutcome{Success: true, StaminaRestored: restored, ZonePurged: true}, nil

	case ActionInputTechRoll:
		if !u.Tags.HasTag(TagStateKnockdown) && !u.Motion.HasType(MotionKnockdown) {
			return ActionOutcome{}, ErrNotKnockedDown
		}
		if !u.Resources.SpendStamina(DefaultTechRollStaminaCost, false, now) {
			return ActionOutcome{}, ErrInsufficientStam
		}
		// 受身：立即清除倒地态并赋予 0.4s 短无敌帧
		c.DispelByTagAt(unitID, TagStateKnockdown, now)
		u.Motion.RemoveByType(MotionKnockdown)
		_, _ = c.ApplyEffectDef(unitID, unitID, EffectDef{
			EffectID:     SysEffectIDTechRollInv,
			DurationType: DurationTimed,
			Duration:     DefaultTechRollInvuln,
			DefenseFlags: DefenseInvulnerable | DefenseNoUnitCollision,
			StackPolicy:  StackPolicyRefreshDuration,
			SyncScope:    SyncScopeAOIAll,
		}, now)
		return ActionOutcome{Success: true}, nil

	case ActionInputCancelCast:
		c.interruptActiveCast(u)
		u.InputBuffer = nil
		return ActionOutcome{Success: true}, nil
	}

	return ActionOutcome{}, ErrInvalidAction
}

// executeResolvedSkill 执行已校验完毕的技能效果列表、消耗、冷却与敌对 NPC 反击。
func (c *Engine) executeResolvedSkill(caster *Unit, rs resolvedSkill, castID string, clientRTT time.Duration, now time.Time) (*CastResult, error) {
	def := rs.Def
	useSpatialDelivery := rs.Delivery != nil && rs.Delivery.Type != DeliverySingleTarget
	var target *Unit
	if def.SelfOnly || useSpatialDelivery {
		target = caster
		if useSpatialDelivery && rs.Delivery.Filter.Relation == FilterEnemy && c.isUnitInSafeZone(caster) {
			return nil, ErrSafeZoneNoCombat
		}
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
		if c.isUnitInSafeZone(caster) || c.isUnitInSafeZone(target) {
			if !caster.ID.NPC && !target.ID.NPC {
				return nil, ErrSafeZoneNoPvP
			}
			return nil, ErrSafeZoneNoCombat
		}
		targetPos := target.Pos
		targetZ := target.Z
		if lagOffset := c.Rewind().EffectiveRewindOffset(caster.ID, clientRTT); lagOffset > 0 {
			if rewound, found := c.Rewind().RewindAt(target.ID, now, lagOffset); found {
				targetPos = rewound.Pos
				targetZ = rewound.Z
			}
		}
		if math.Hypot(float64(targetPos.X-caster.Pos.X), float64(targetPos.Y-caster.Pos.Y)) > float64(rs.RangeCm) {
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

	if rs.StaminaCost > 0 && !caster.Resources.SpendStamina(rs.StaminaCost, def.OpenKiPulse, now) {
		return nil, ErrInsufficientStam
	}
	if castID != "" {
		caster.SeenCasts[castID] = true
	}
	if rs.Cooldown > 0 {
		caster.Cooldowns[def.SkillID] = now.Add(rs.Cooldown)
	}

	// 杀意/战意强化判定
	empowered := false
	if def.EmpowerCost > 0 && caster.Resources.SpendEmpower(def.EmpowerCost) {
		empowered = true
	}
	if def.EmpowerGrant > 0 {
		caster.Resources.GrantEmpower(def.EmpowerGrant)
	}

	res := &CastResult{
		CasterID:  caster.ID,
		TargetID:  target.ID,
		SkillID:   def.SkillID,
		Empowered: empowered,
		HitstopMs: def.HitstopMs,
	}

	// 1. 施加自身效果（SelfEffects + SkillModifier.ExtraSelf）
	applyList := func(destID world.ID, defs []EffectDef, ids []string, isHit bool) {
		for _, ef := range defs {
			eff := c.decorateSkillEffect(ef, def, rs, isHit)
			if out, err := c.ApplyEffectDef(caster.ID, destID, eff, now); err == nil {
				c.mergeOutcome(res, out, destID == target.ID)
			}
		}
		for _, eid := range ids {
			if ef, ok := c.effects[eid]; ok {
				eff := c.decorateSkillEffect(ef, def, rs, isHit)
				if out, err := c.ApplyEffectDef(caster.ID, destID, eff, now); err == nil {
					c.mergeOutcome(res, out, destID == target.ID)
				}
			}
		}
	}

	applyList(caster.ID, def.SelfEffects, def.SelfEffectIDs, false)
	if len(rs.ExtraSelf) > 0 {
		applyList(caster.ID, rs.ExtraSelf, nil, false)
	}

	// 2. 施加目标效果：支持统一空间投送（AOE/Projectile/Zone/Chain/Obstacle）与经典单体目标
	if useSpatialDelivery {
		allHit := make([]EffectDef, 0, len(def.HitEffects)+len(def.HitEffectIDs)+len(rs.ExtraHit))
		for _, ef := range def.HitEffects {
			allHit = append(allHit, c.decorateSkillEffect(ef, def, rs, true))
		}
		for _, eid := range def.HitEffectIDs {
			if ef, ok := c.effects[eid]; ok {
				allHit = append(allHit, c.decorateSkillEffect(ef, def, rs, true))
			}
		}
		if empowered {
			for _, ef := range def.EmpoweredHitEffects {
				allHit = append(allHit, c.decorateSkillEffect(ef, def, rs, true))
			}
			for _, eid := range def.EmpoweredHitEffectIDs {
				if ef, ok := c.effects[eid]; ok {
					allHit = append(allHit, c.decorateSkillEffect(ef, def, rs, true))
				}
			}
		}
		for _, ef := range rs.ExtraHit {
			allHit = append(allHit, c.decorateSkillEffect(ef, def, rs, true))
		}
		dOut, dErr := c.ExecuteDelivery(caster.ID, caster.Pos, caster.Yaw, *rs.Delivery, allHit, now)
		if dErr != nil {
			return nil, dErr
		}
		res.Damage += dOut.TotalDamage
		if len(dOut.HitTargets) > 0 {
			res.TargetID = dOut.HitTargets[0]
			if first := c.units[res.TargetID]; first != nil {
				target = first
			}
		}
	} else if !target.Dead {
		applyList(target.ID, def.HitEffects, def.HitEffectIDs, true)
		if empowered {
			applyList(target.ID, def.EmpoweredHitEffects, def.EmpoweredHitEffectIDs, true)
		}
		if len(rs.ExtraHit) > 0 {
			applyList(target.ID, rs.ExtraHit, nil, true)
		}
	}

	// 3. 保持既有野外敌对 NPC 同步反击语义（未死且未受控时反击）
	if !def.SelfOnly && !useSpatialDelivery && res.Damage > 0 && !target.Dead && target.ID.NPC && target.Faction == FactionHostile && !caster.ID.NPC && !target.State.HasAction(ActionNoBasicAttack) {
		counter := max(DefaultCounterMinDamage, int32(target.Attrs.Get(AttrAttack))-int32(caster.Attrs.Get(AttrDefense))/DefaultCounterDefenseDiv)
		caster.Stats.CurrentHP -= counter
		if caster.Stats.CurrentHP <= 0 {
			caster.Stats.CurrentHP = 0
			caster.Dead = true
			c.interruptActiveCast(caster)
		}
		res.CounterDamage = counter
	}

	res.TargetHP = target.Stats.CurrentHP
	res.TargetMaxHP = target.Stats.MaxHP
	res.TargetDead = target.Dead
	res.CasterHP = caster.Stats.CurrentHP
	res.CasterMaxHP = caster.Stats.MaxHP
	res.CasterDead = caster.Dead
	return res, nil
}

func (c *Engine) decorateSkillEffect(ef EffectDef, sk SkillDef, rs resolvedSkill, isHit bool) EffectDef {
	if !isHit || ef.InstantOp == nil {
		return ef
	}
	op := *ef.InstantOp
	if op.Kind == InstantOpDamage {
		if op.AttackForm == AttackFormNormal && sk.AttackForm != AttackFormNormal {
			op.AttackForm = sk.AttackForm
		}
		op.BypassFlags |= sk.BypassFlags
		if op.PoiseDamage == 0 && sk.PoiseDamage > 0 {
			op.PoiseDamage = sk.PoiseDamage
		}
		if rs.PoisePctAddBps != 0 && op.PoiseDamage > 0 {
			op.PoiseDamage = int32(int64(op.PoiseDamage) * int64(BpsBase+rs.PoisePctAddBps) / int64(BpsBase))
		}
		if rs.DamagePctAddBps != 0 {
			op.BaseValue = int32(int64(op.BaseValue) * int64(BpsBase+rs.DamagePctAddBps) / int64(BpsBase))
			if op.ScaleBps > 0 {
				op.ScaleBps = int32(int64(op.ScaleBps) * int64(BpsBase+rs.DamagePctAddBps) / int64(BpsBase))
			}
		}
		if op.School == SchoolPhysical && sk.School != SchoolPhysical {
			op.School = sk.School
		}
		if sk.AllowBackstab {
			op.AllowBackstab = true
		}
	}
	ef.InstantOp = &op
	return ef
}

func (c *Engine) mergeOutcome(res *CastResult, out ApplyEffectOutcome, isTarget bool) {
	if out.InstanceID > 0 && out.Applied {
		res.BuffApplied = true
	}
	if isTarget {
		res.Damage += out.Damage
		res.Healed += out.Healed
		res.PoiseDamaged += out.PoiseDamaged
		if out.Broken {
			res.TargetBroken = true
		}
		if out.Interrupted {
			res.Interrupted = true
		}
	} else {
		res.Healed += out.Healed
	}
}
