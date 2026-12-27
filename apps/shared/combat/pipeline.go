package combat

import (
	"math"
	"time"

	"grain_game/apps/shared/world"
)

// isFromBehind 判断攻击者是否位于目标背后（目标朝向与“目标→攻击者”向量点积 < -DefaultBackstabCosThresh）。
func isFromBehind(source, target *Unit) bool {
	if source == nil || target == nil || source.ID == target.ID {
		return false
	}
	dx := float64(source.Pos.X - target.Pos.X)
	dy := float64(source.Pos.Y - target.Pos.Y)
	l := math.Hypot(dx, dy)
	if l < 1e-6 {
		return false
	}
	fx := math.Cos(target.Yaw)
	fy := math.Sin(target.Yaw)
	dot := (dx/l)*fx + (dy/l)*fy
	return dot < -DefaultBackstabCosThresh
}

// isFromFront 判断攻击者是否位于目标正面（±90°）。
func isFromFront(source, target *Unit) bool {
	if source == nil || target == nil || source.ID == target.ID {
		return true
	}
	dx := float64(source.Pos.X - target.Pos.X)
	dy := float64(source.Pos.Y - target.Pos.Y)
	l := math.Hypot(dx, dy)
	if l < 1e-6 {
		return true
	}
	fx := math.Cos(target.Yaw)
	fy := math.Sin(target.Yaw)
	dot := (dx/l)*fx + (dy/l)*fy
	return dot >= DefaultFrontBlockCosThresh
}

// executeInstantOp 统一执行瞬时/周期算子（伤害、治疗、护盾、削韧、驱散、冷却重置、下马、封系、空间位移、净化阵）。
func (c *Engine) executeInstantOp(
	sourceID world.ID,
	target *Unit,
	op InstantOpDef,
	hostEffect *ActiveEffect,
	now time.Time,
	out *ApplyEffectOutcome,
) {
	if target == nil || target.Dead {
		return
	}
	switch op.Kind {
	case InstantOpDamage:
		c.resolveDamage(sourceID, target, op, hostEffect, now, out)

	case InstantOpHeal:
		if target.State.HasDefense(DefenseHealBlock) {
			return
		}
		raw := c.evalScaledAmount(sourceID, target, op, hostEffect)
		if raw <= 0 {
			return
		}
		effHeal := int32(int64(raw) * target.Attrs.Get(AttrHealReceivedBps) / int64(BpsBase))
		if effHeal <= 0 {
			return
		}
		maxHP := int32(target.Attrs.Get(AttrMaxHP))
		target.Stats.MaxHP = maxHP
		before := target.Stats.CurrentHP
		target.Stats.CurrentHP = min(maxHP, target.Stats.CurrentHP+effHeal)
		out.Healed += target.Stats.CurrentHP - before

	case InstantOpShield:
		amt := c.evalScaledAmount(sourceID, target, op, hostEffect)
		if amt <= 0 {
			return
		}
		var instID uint64
		var exp time.Time
		if hostEffect != nil {
			instID = hostEffect.InstanceID
			exp = hostEffect.ExpiresAt
		} else {
			c.nextEffectInstID++
			instID = c.nextEffectInstID
		}
		target.Attrs.AddShield(instID, op.ShieldType, amt, exp)
		out.ShieldAdded += amt

	case InstantOpPoiseDamage:
		if op.BaseValue > 0 {
			out.PoiseDamaged += op.BaseValue
			if target.Resources.DamagePoise(op.BaseValue, now) {
				c.triggerUnitBroken(sourceID, target, now)
				out.Broken = true
			}
		}

	case InstantOpDispel:
		if op.DispelTag != "" {
			out.Dispelled += c.DispelByTagAt(target.ID, op.DispelTag, now)
		} else if op.DispelCategory != DispelNone {
			out.Dispelled += c.DispelByCategory(target.ID, op.DispelCategory, op.DispelLevel, op.MaxDispelCount, now)
		}

	case InstantOpResetCooldown:
		if target.Cooldowns != nil {
			if len(op.CooldownSkillIDs) == 0 {
				clear(target.Cooldowns)
			} else {
				for _, sid := range op.CooldownSkillIDs {
					delete(target.Cooldowns, sid)
				}
			}
		}

	case InstantOpRestoreStamina:
		target.Resources.RestoreStamina(op.BaseValue)

	case InstantOpGrantEmpower:
		target.Resources.GrantEmpower(op.BaseValue)

	case InstantOpDismount:
		target.Mounted = false
		target.ActiveMountID = 0

	case InstantOpSchoolLockout:
		if op.LockoutDuration > 0 {
			if target.SchoolLockouts == nil {
				target.SchoolLockouts = make(map[DamageSchool]time.Time)
			}
			until := now.Add(op.LockoutDuration)
			if prev, ok := target.SchoolLockouts[op.LockoutSchool]; !ok || until.After(prev) {
				target.SchoolLockouts[op.LockoutSchool] = until
			}
		}

	case InstantOpBlink:
		if op.BlinkDistCm > 0 {
			dx := int32(math.Round(math.Cos(target.Yaw) * float64(op.BlinkDistCm)))
			dy := int32(math.Round(math.Sin(target.Yaw) * float64(op.BlinkDistCm)))
			cand := world.Point{X: target.Pos.X + dx, Y: target.Pos.Y + dy}
			if !c.isSegmentWallBlocked(target.Pos, cand) {
				target.Pos = cand
			}
		}

	case InstantOpShadowstep:
		if src := c.units[sourceID]; src != nil && src.ID != target.ID {
			backX := target.Pos.X - int32(math.Round(math.Cos(target.Yaw)*float64(DefaultShadowstepBehindCm)))
			backY := target.Pos.Y - int32(math.Round(math.Sin(target.Yaw)*float64(DefaultShadowstepBehindCm)))
			cand := world.Point{X: backX, Y: backY}
			if !c.isSegmentWallBlocked(src.Pos, cand) {
				src.Pos = cand
				src.Yaw = target.Yaw
			}
		}

	case InstantOpSwapPosition:
		if src := c.units[sourceID]; src != nil && src.ID != target.ID {
			src.Pos, target.Pos = target.Pos, src.Pos
			src.Z, target.Z = target.Z, src.Z
		}

	case InstantOpZonePurge:
		rad := op.BaseValue
		if rad <= 0 {
			rad = DefaultZonePurgeRadiusCm
		}
		purged := c.PurgeGroundZones(target.Pos, rad, TagZoneCorrupt)
		c.zonePurgeCount += max(1, purged)
	}
}

func (c *Engine) evalScaledAmount(sourceID world.ID, target *Unit, op InstantOpDef, hostEffect *ActiveEffect) int32 {
	total := op.BaseValue
	if op.ScaleBps == 0 {
		return total
	}
	var attrVal int64
	if op.CaptureMode == CaptureSnapshot && hostEffect != nil && op.ScaleAttr == AttrAttack {
		attrVal = int64(hostEffect.SnapshotAttack)
	} else {
		// 护盾/治疗按自身属性缩放；伤害按施法者属性缩放
		owner := c.units[sourceID]
		if owner == nil || op.Kind == InstantOpShield {
			owner = target
		}
		if owner != nil {
			attrVal = owner.Attrs.Get(op.ScaleAttr)
		}
	}
	total += int32(attrVal * int64(op.ScaleBps) / int64(BpsBase))
	return total
}

func (c *Engine) resolveDamage(
	sourceID world.ID,
	target *Unit,
	op InstantOpDef,
	hostEffect *ActiveEffect,
	now time.Time,
	out *ApplyEffectOutcome,
) {
	if target.Dead {
		return
	}
	// 1. 免疫与系别免伤判定
	if target.State.HasDefense(DefenseInvulnerable) || target.Tags.HasTag(TagImmuneDamage) || target.Tags.HasTag(TagStateInvulnerable) {
		out.ImmuneReason = ImmuneReasonInvulnerable
		return
	}
	switch op.School {
	case SchoolPhysical:
		if target.State.HasDefense(DefenseImmunePhysical) {
			out.ImmuneReason = ImmuneReasonTag
			return
		}
	case SchoolTrue:
		if target.State.HasDefense(DefenseImmuneTrue) {
			out.ImmuneReason = ImmuneReasonTag
			return
		}
	default:
		if target.State.HasDefense(DefenseImmuneMagic) {
			out.ImmuneReason = ImmuneReasonTag
			return
		}
	}

	source := c.units[sourceID]

	// 2. AttackForm 动作形态克制：识破突刺、空中跳踩下段、妖反红光蓄力、闪避无敌帧、精准弹反打铁！
	if op.AttackForm == AttackFormThrust && target.Tags.HasTag(TagBuffCounterThrust) {
		if source != nil && !source.Dead {
			if source.Resources.DamagePoise(DefaultCounterPoiseThrust, now) {
				c.triggerUnitBroken(target.ID, source, now)
			}
		}
		c.emitCombatEvent(CombatEventContext{Event: TriggerOnParrySuccess, SourceID: sourceID, TargetID: target.ID, School: op.School, Now: now})
		return
	}
	if op.AttackForm == AttackFormSweep {
		if target.Tags.HasTag(TagBuffCounterSweep) {
			if source != nil && !source.Dead {
				if source.Resources.DamagePoise(DefaultCounterPoiseSweep, now) {
					c.triggerUnitBroken(target.ID, source, now)
				}
			}
			c.emitCombatEvent(CombatEventContext{Event: TriggerOnParrySuccess, SourceID: sourceID, TargetID: target.ID, School: op.School, Now: now})
			return
		}
		groundZ := world.TerrainHeightCm(target.Pos.X, target.Pos.Y)
		if target.Z > groundZ+DefaultAirborneMinZCm || target.Tags.HasTag(TagStatusAirborne) {
			return
		}
	}
	if op.AttackForm == AttackFormBurst && target.Tags.HasTag(TagBuffCounterBurst) {
		if source != nil && !source.Dead {
			if source.Resources.DamagePoise(DefaultCounterPoiseBurst, now) {
				c.triggerUnitBroken(target.ID, source, now)
			}
		}
		c.emitCombatEvent(CombatEventContext{Event: TriggerOnParrySuccess, SourceID: sourceID, TargetID: target.ID, School: op.School, Now: now})
		return
	}
	if target.State.HasDefense(DefenseEvade) {
		c.emitCombatEvent(CombatEventContext{
			Event:    TriggerOnEvadeHit,
			SourceID: sourceID,
			TargetID: target.ID,
			School:   op.School,
			Now:      now,
		})
		return
	}
	if target.State.HasDefense(DefensePerfectParry) &&
		op.BypassFlags&BypassParry == 0 &&
		op.AttackForm != AttackFormSweep &&
		op.AttackForm != AttackFormGrab &&
		op.AttackForm != AttackFormBurst {
		// 精准弹反（打铁成功）：0 伤 + 立即重置自身弹反 CD 迎接下一刀 + 触发 OnParrySuccess
		if target.ParryResetOnSuccess && target.ActionCooldowns != nil {
			delete(target.ActionCooldowns, ActionInputParry)
		}
		c.emitCombatEvent(CombatEventContext{
			Event:    TriggerOnParrySuccess,
			SourceID: sourceID,
			TargetID: target.ID,
			School:   op.School,
			Now:      now,
		})
		return
	}

	// 3. 致盲与闪避圆桌
	if source != nil && source.State.HasDefense(DefenseBlind) && hostEffect == nil && op.School == SchoolPhysical && op.BypassFlags == BypassNone {
		return
	}
	if dodgeBps := target.Attrs.Get(AttrDodgeChanceBps); dodgeBps > 0 && !op.GuaranteedCrit {
		if int64(c.nextRollBps()) < dodgeBps {
			return
		}
	}

	// 4. 计算基础攻击/防御/增伤/暴击/朝向背刺/普通格挡
	var baseVal int64
	if op.ScaleBps > 0 {
		baseVal = int64(c.evalScaledAmount(sourceID, target, op, hostEffect))
	} else {
		// 未显式配置缩放系数时，沿用经典公式 BaseDamage + Attack（固定伤害/援护转伤/周期 DoT 直接使用 BaseValue）
		baseVal = int64(op.BaseValue)
		if !op.FixedDamage && hostEffect == nil && source != nil {
			baseVal += source.Attrs.Get(AttrAttack)
		}
	}

	// 伤害加成
	if source != nil {
		dmgBonus := source.Attrs.Get(AttrDamageBonusBps)
		if op.CaptureMode == CaptureSnapshot && hostEffect != nil {
			dmgBonus = int64(hostEffect.SnapshotDmgBonus)
		}
		if dmgBonus != 0 {
			baseVal = baseVal * (int64(BpsBase) + dmgBonus) / int64(BpsBase)
		}
	}

	// 护甲减免（真伤与周期 DoT 不再二次减防）
	if op.School != SchoolTrue && hostEffect == nil {
		effDef := target.Attrs.Get(AttrDefense)
		baseVal -= effDef
	}
	if baseVal < int64(DefaultMinDamage) {
		baseVal = int64(DefaultMinDamage)
	}

	// 朝向判定（背刺 vs 正面格挡）
	fromBehind := isFromBehind(source, target)
	fromFront := isFromFront(source, target)
	if fromBehind && op.AllowBackstab && hostEffect == nil {
		baseVal = baseVal * int64(DefaultBackstabBonusBps) / int64(BpsBase)
	}

	// 暴击判定
	crit := op.GuaranteedCrit
	if !crit && source != nil {
		critChance := source.Attrs.Get(AttrCritChanceBps)
		if op.CaptureMode == CaptureSnapshot && hostEffect != nil {
			critChance = int64(hostEffect.SnapshotCritBps)
		}
		if critChance > 0 && int64(c.nextRollBps()) < critChance {
			crit = true
		}
	}
	if crit {
		critMult := int64(DefaultCritMultiplierBps)
		if source != nil && source.Attrs.Get(AttrCritMultBps) > 0 {
			critMult = source.Attrs.Get(AttrCritMultBps)
		}
		baseVal = baseVal * critMult / int64(BpsBase)
	}

	// 正面普通格挡（耗精力 + 减伤 50%，背刺/BypassBlock/Sweep/Grab 穿透；精力打空触发破防！）
	if target.State.HasDefense(DefenseBlocking) &&
		fromFront && !fromBehind &&
		op.BypassFlags&BypassBlock == 0 &&
		op.AttackForm != AttackFormSweep &&
		op.AttackForm != AttackFormGrab {
		blockCost := max(DefaultBlockMinStaminaCost, op.PoiseDamage/DefaultBlockPoiseCostDiv)
		if target.Resources.SpendStamina(blockCost, false, now) {
			baseVal = baseVal * int64(BpsBase-DefaultBlockReduceBps) / int64(BpsBase)
		} else {
			target.Resources.Stamina = 0
			c.triggerUnitBroken(sourceID, target, now)
			out.Broken = true
		}
	}

	// 承伤倍率（如破防 +30%、混沌 +35%）与百分比减伤（DamageReduceMax 不可叠加取最高值）
	takenBps := target.Attrs.Get(AttrDamageTakenBps)
	if takenBps > 0 && takenBps != int64(BpsBase) {
		baseVal = baseVal * takenBps / int64(BpsBase)
	}
	drBps := target.Attrs.Get(AttrDamageReduceBps)
	if drBps > 0 && op.School != SchoolTrue {
		baseVal = baseVal * (int64(BpsBase) - drBps) / int64(BpsBase)
	}
	// 倒地扫地保护
	if target.State.HasDefense(DefenseGroundProtect) {
		baseVal = baseVal * int64(BpsBase-DefaultGroundProtectBps) / int64(BpsBase)
	}

	rawDmg := max(DefaultMinDamage, int32(baseVal))

	// 5. 援护转伤（GuardLink：将部分承伤分流给坦克 T，走 T 的减伤与护盾且防递归）
	if !op.NoReflect {
		if linkEff := c.findActiveGuardLink(target); linkEff != nil {
			if protector := c.units[linkEff.SourceID]; protector != nil && !protector.Dead && protector.ID != target.ID {
				maxRange := linkEff.Def.GuardLink.MaxRangeCm
				dist := math.Hypot(float64(protector.Pos.X-target.Pos.X), float64(protector.Pos.Y-target.Pos.Y))
				if maxRange <= 0 || dist <= float64(maxRange) {
					ratio := linkEff.Def.GuardLink.RedirectRatioBps
					if ratio > 0 && ratio < BpsBase {
						redirected := int32(int64(rawDmg) * int64(ratio) / int64(BpsBase))
						if redirected > 0 {
							rawDmg -= redirected
							var pOut ApplyEffectOutcome
							c.resolveDamage(sourceID, protector, InstantOpDef{
								Kind:        InstantOpDamage,
								School:      op.School,
								BaseValue:   redirected,
								NoReflect:   true,
								FixedDamage: true,
								BypassFlags: BypassBlock | BypassParry,
							}, nil, now, &pOut)
						}
					}
				}
			}
		}
	}

	// 6. 护盾吸收（按剩余过期时间最短优先消耗）
	var absorbed int32
	if op.BypassFlags&BypassShield == 0 {
		absorbed, _ = target.Attrs.AbsorbDamage(op.School, rawDmg, now)
	}
	hpLoss := rawDmg - absorbed
	if hpLoss < 0 {
		hpLoss = 0
	}

	// 7. 扣血与锁血不死（DefenseUndying）
	if hpLoss > 0 {
		target.Stats.CurrentHP -= hpLoss
		if target.State.HasDefense(DefenseUndying) && target.Stats.CurrentHP < 1 {
			target.Stats.CurrentHP = 1
		}
		if target.Stats.CurrentHP <= 0 {
			target.Stats.CurrentHP = 0
			target.Dead = true
			out.TargetDead = true
			c.interruptActiveCast(target)
		}
	}
	out.Damage += rawDmg

	// 8. 强制下马
	if op.Dismount && !target.Dead {
		target.Mounted = false
		target.ActiveMountID = 0
	}

	// 9. 破定削韧（PoiseDamage）
	if op.PoiseDamage > 0 && !target.Dead {
		out.PoiseDamaged += op.PoiseDamage
		if target.Resources.DamagePoise(op.PoiseDamage, now) {
			c.triggerUnitBroken(sourceID, target, now)
			out.Broken = true
		}
	}

	// 10. 进战（InCombat）与纯伤害仇恨（去奶妈化无治疗分摊）
	c.markInCombat(target, now)
	if source != nil && source.ID != target.ID {
		c.markInCombat(source, now)
		threatMul := source.Attrs.Get(AttrThreatMulBps)
		if threatMul <= 0 {
			threatMul = int64(BpsBase)
		}
		threatDelta := int32(int64(rawDmg) * threatMul / int64(BpsBase))
		c.addThreat(target, sourceID, threatDelta)
	}

	// 11. 战斗事件总线派发（睡眠监听 RawDamage > 0：护盾吸收伤害时依然惊醒！）
	evCtx := CombatEventContext{
		Event:          TriggerOnTakeDamage,
		SourceID:       sourceID,
		TargetID:       target.ID,
		School:         op.School,
		RawDamage:      rawDmg,
		ShieldAbsorbed: absorbed,
		HPLoss:         hpLoss,
		Crit:           crit,
		NoReflect:      op.NoReflect,
		Now:            now,
	}
	c.emitCombatEvent(evCtx)

	dealCtx := evCtx
	dealCtx.Event = TriggerOnDealDamage
	c.emitCombatEvent(dealCtx)

	if crit {
		critCtx := evCtx
		critCtx.Event = TriggerOnCrit
		c.emitCombatEvent(critCtx)
	}
	if out.TargetDead {
		killCtx := evCtx
		killCtx.Event = TriggerOnKill
		c.emitCombatEvent(killCtx)
	}
}

func (c *Engine) findActiveGuardLink(target *Unit) *ActiveEffect {
	for i := range target.Effects {
		ef := &target.Effects[i]
		if !ef.Suppressed && ef.Def.GuardLink != nil {
			return ef
		}
	}
	return nil
}

func (c *Engine) triggerUnitBroken(sourceID world.ID, target *Unit, now time.Time) {
	if target == nil || target.Dead {
		return
	}
	// 清空普通霸体并挂载破防/失衡态（Boss 走 OpenStagger 开放虚弱窗口不无敌防坑队友）
	c.DispelByTagAt(target.ID, TagBuffUnstoppable, now)
	_, _ = c.ApplyEffectDef(sourceID, target.ID, EffectDef{
		EffectID:     SysEffectIDBroken,
		DurationType: DurationTimed,
		Duration:     DefaultBrokenDuration,
		Preset:       PresetBroken,
		StackPolicy:  StackPolicyRefreshDuration,
		SyncScope:    SyncScopeAOIAll,
	}, now)
	c.emitCombatEvent(CombatEventContext{
		Event:    TriggerOnBreak,
		SourceID: sourceID,
		TargetID: target.ID,
		Now:      now,
	})
}

func (c *Engine) applyThreatOp(sourceID world.ID, target *Unit, op ThreatOpDef) {
	if target == nil || sourceID == target.ID {
		return
	}
	if target.Threat == nil {
		target.Threat = make(map[world.ID]int32)
	}
	switch op.Kind {
	case ThreatOpAddFlat:
		c.addThreat(target, sourceID, op.Value)
	case ThreatOpCopyTopPlusPct:
		var top int32
		for _, v := range target.Threat {
			if v > top {
				top = v
			}
		}
		bonusBps := op.Value
		if bonusBps <= 0 {
			bonusBps = DefaultTauntTopBonusBps - BpsBase
		}
		desired := int32(int64(max(DefaultTauntMinBaseThreat, top)) * int64(BpsBase+bonusBps) / int64(BpsBase))
		if desired > target.Threat[sourceID] {
			target.Threat[sourceID] = desired
		}
	case ThreatOpClearAll:
		delete(target.Threat, sourceID)
	case ThreatOpReducePct:
		if cur := target.Threat[sourceID]; cur > 0 {
			rem := cur * (BpsBase - op.Value) / BpsBase
			if rem <= 0 {
				delete(target.Threat, sourceID)
			} else {
				target.Threat[sourceID] = rem
			}
		}
	}
}

func (c *Engine) addThreat(target *Unit, sourceID world.ID, delta int32) {
	if target == nil || delta <= 0 {
		return
	}
	if target.Threat == nil {
		target.Threat = make(map[world.ID]int32)
	}
	target.Threat[sourceID] += delta
}

func (c *Engine) markInCombat(u *Unit, now time.Time) {
	if u == nil || u.Dead {
		return
	}
	if !u.InCombat {
		u.InCombat = true
		u.Tags.Add(TagStateCombat)
	}
	u.CombatUntil = now.Add(DefaultInCombatDuration)
}
