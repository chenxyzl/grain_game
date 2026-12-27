package combat

import (
	"math"
	"time"

	"grain_game/apps/shared/world"
)

// DRState 记录 Boss 或 PvP 玩家在 10 秒窗口内的同类型控制递减状态（100% -> 50% -> 免疫）。
type DRState struct {
	Count   uint8
	ResetAt time.Time
}

// triggerRuntime 保存单个触发器的内置冷却与剩余次数状态。
type triggerRuntime struct {
	NextReadyAt time.Time
	ProcCount   int32
}

// ActiveEffect 是挂载在单位上的统一运行态 Buff/Debuff/被动/架势/援护实例。
type ActiveEffect struct {
	InstanceID        uint64
	Def               EffectDef
	SourceID          world.ID
	AppliedAt         time.Time
	ExpiresAt         time.Time
	NextTickAt        time.Time
	Stacks            int32
	LayerExpiries     []time.Time // StackPolicyStackIndependentTimer 专用独立层过期队列
	Suppressed        bool        // StackPolicyHighestMagnitudeWins 被更强来源挂起但继续走计时
	SnapshotAttack    int32
	SnapshotCritBps   int32
	SnapshotDmgBonus  int32
	TriggerStates     map[int]*triggerRuntime
	FromAuraID        uint64 // 非 0 表示由光环托管的子效果
	FromLoadout       bool   // true 表示由当前激活武器心法/奇穴挂载的无限效果
}

// ApplyEffectOutcome 汇报单次效果施加的权威结果。
type ApplyEffectOutcome struct {
	Applied       bool
	InstanceID    uint64
	ImmuneReason  string
	Damage        int32
	Healed        int32
	ShieldAdded   int32
	PoiseDamaged  int32
	Broken        bool
	Dispelled     int
	Interrupted   bool
	TargetDead    bool
}

const (
	ImmuneReasonInvulnerable = "immune_invulnerable"
	ImmuneReasonCC           = "immune_cc"
	ImmuneReasonUnstoppable  = "immune_unstoppable"
	ImmuneReasonTag          = "immune_tag"
	ImmuneReasonDR           = "immune_dr"
	ImmuneReasonPoiseHitstun = "immune_poise_hitstun"
)

// ApplyEffectByID 从引擎注册目录按 ID 施加效果。
func (c *Engine) ApplyEffectByID(sourceID, targetID world.ID, effectID string, now time.Time) (ApplyEffectOutcome, error) {
	def, ok := c.effects[effectID]
	if !ok {
		return ApplyEffectOutcome{}, ErrEffectNotFound
	}
	return c.ApplyEffectDef(sourceID, targetID, def, now)
}

// ApplyEffect 兼容便捷入口，返回是否成功施加。
func (c *Engine) ApplyEffect(sourceID, targetID world.ID, def EffectDef, now time.Time) (bool, error) {
	out, err := c.ApplyEffectDef(sourceID, targetID, def, now)
	return out.Applied, err
}

// ApplyEffectDef 施加统一 EffectDef，依次执行免疫/霸体/DR/韧性/互斥驱散/叠层/状态挂载/触发器与反应检测。
func (c *Engine) ApplyEffectDef(sourceID, targetID world.ID, rawDef EffectDef, now time.Time) (ApplyEffectOutcome, error) {
	target, ok := c.units[targetID]
	if !ok {
		return ApplyEffectOutcome{}, ErrUnitNotFound
	}
	if target.Dead {
		return ApplyEffectOutcome{}, ErrInvalidTarget
	}
	c.pruneExpiredEffects(target, now)

	def := c.expandEffectPreset(rawDef)

	// 1. 无敌 / 全免控 / 单标签精细免疫 / 霸体完全免疫 / 定力免疫轻硬直判定。
	if reason := c.checkEffectImmunity(target, def); reason != "" {
		return ApplyEffectOutcome{Applied: false, ImmuneReason: reason}, nil
	}

	// 2. 互斥驱散（CancelTags）。
	if len(def.CancelTags) > 0 {
		for _, ct := range def.CancelTags {
			c.DispelByTagAt(targetID, ct, now)
		}
	}

	// 3. 进战标记（负面/敌对效果触发双方进战）。
	if def.Hostile && sourceID != targetID {
		c.markInCombat(target, now)
		if src := c.units[sourceID]; src != nil {
			c.markInCombat(src, now)
		}
	}

	// 4. 瞬时效果直接执行算子与 OnApply 触发器，不常驻 Buff 槽。
	if def.DurationType == DurationInstant || (def.Duration <= 0 && def.DurationType != DurationInfinite && def.InstantOp != nil && def.ActionFlags == ActionNone && def.DefenseFlags == DefenseNone && len(def.AttrModifiers) == 0 && len(def.GrantedTags) == 0 && def.Motion == nil && def.Behavior == BehaviorNone && len(def.SkillModifiers) == 0 && len(def.SkillOverrides) == 0 && def.AuraID == 0) {
		out := ApplyEffectOutcome{Applied: true}
		if def.InstantOp != nil {
			c.executeInstantOp(sourceID, target, *def.InstantOp, nil, now, &out)
		}
		if def.ThreatOp != nil {
			c.applyThreatOp(sourceID, target, *def.ThreatOp)
		}
		if len(def.Triggers) > 0 && !target.Dead {
			c.runInlineApplyTriggers(sourceID, target, def.Triggers, now)
		}
		return out, nil
	}

	// 5. 控制递减（DR：10s 窗口三档 100% -> 50% -> 0%，仅 Boss 与 PvP 玩家启用，非 Boss 怪物不引入）。
	effectiveDur := def.Duration
	if def.DurationType == DurationTimed && def.DRGroup != DRGroupNone && target.drEnabled() {
		factorBps := c.consumeDR(target, def.DRGroup, effectiveDur, now)
		if factorBps <= 0 {
			return ApplyEffectOutcome{Applied: false, ImmuneReason: ImmuneReasonDR}, nil
		}
		effectiveDur = time.Duration(int64(effectiveDur) * int64(factorBps) / int64(BpsBase))
	}

	// 6. 韧性缩减控制时长（上限 75%，AffectedByTenacity==false 如击飞/击落/压制跳过韧性）。
	if def.DurationType == DurationTimed && effectiveDur > 0 && def.isAffectedByTenacity() {
		tenacity := target.Attrs.Get(AttrTenacityBps)
		if tenacity > 0 {
			if tenacity > int64(DefaultMaxTenacityBps) {
				tenacity = int64(DefaultMaxTenacityBps)
			}
			effectiveDur = time.Duration(int64(effectiveDur) * (int64(BpsBase) - tenacity) / int64(BpsBase))
		}
	}

	// 7. 同组叠层 / 刷新 / 独立层计时 / 延长 / 强弱挂起（HighestMagnitudeWins）。
	out := ApplyEffectOutcome{Applied: true}
	if def.EffectID != "" {
		handled, instID := c.tryStackExisting(sourceID, target, def, effectiveDur, now)
		if handled {
			out.InstanceID = instID
			if def.InstantOp != nil {
				c.executeInstantOp(sourceID, target, *def.InstantOp, nil, now, &out)
			}
			if def.ThreatOp != nil {
				c.applyThreatOp(sourceID, target, *def.ThreatOp)
			}
			return out, nil
		}
	}

	// 单单位最大活跃 Buff 保护。
	if len(target.Effects) >= DefaultMaxActiveEffects {
		c.removeEffectAt(target, 0, false, now)
	}

	c.nextEffectInstID++
	inst := ActiveEffect{
		InstanceID: c.nextEffectInstID,
		Def:        def,
		SourceID:   sourceID,
		AppliedAt:  now,
		Stacks:     1,
	}
	if def.DurationType != DurationInfinite && effectiveDur > 0 {
		inst.ExpiresAt = now.Add(effectiveDur)
		if def.StackPolicy == StackPolicyStackIndependentTimer {
			inst.LayerExpiries = []time.Time{inst.ExpiresAt}
		}
	}
	if def.TickPeriod > 0 {
		inst.NextTickAt = now.Add(def.TickPeriod)
	}
	if src := c.units[sourceID]; src != nil {
		inst.SnapshotAttack = int32(src.Attrs.Get(AttrAttack))
		inst.SnapshotCritBps = int32(src.Attrs.Get(AttrCritChanceBps))
		inst.SnapshotDmgBonus = int32(src.Attrs.Get(AttrDamageBonusBps))
	}

	// HighestMagnitudeWins 仲裁：若已有更高优先级同类效果，新实例以 Suppressed 挂起态入槽；否则压制旧弱实例。
	if def.StackPolicy == StackPolicyHighestMagnitudeWins && def.EffectID != "" {
		strongerExists := false
		for i := range target.Effects {
			ef := &target.Effects[i]
			if !sameStackGroup(ef, def, sourceID) {
				continue
			}
			if ef.Def.MagnitudePriority > def.MagnitudePriority {
				strongerExists = true
			} else if !ef.Suppressed {
				c.deactivateEffectState(target, ef, now)
				ef.Suppressed = true
			}
		}
		inst.Suppressed = strongerExists
	}

	target.Effects = append(target.Effects, inst)
	idx := len(target.Effects) - 1
	ef := &target.Effects[idx]
	out.InstanceID = ef.InstanceID

	if !ef.Suppressed {
		c.activateEffectState(sourceID, target, ef, effectiveDur, now)
	}

	// 瞬时附带算子（例如“伤害 + 击退”或“获得护盾 + 反伤”）。
	if def.InstantOp != nil {
		c.executeInstantOp(sourceID, target, *def.InstantOp, ef, now, &out)
	}
	if def.ThreatOp != nil {
		c.applyThreatOp(sourceID, target, *def.ThreatOp)
	}

	// 施加瞬间打断读条（ActionBreakChannel 或 CC 打断）。
	if def.ActionFlags&ActionBreakChannel != 0 || target.Tags.HasTag(TagStateCC) {
		if target.ActiveCast != nil && (target.ActiveCast.Phase == CastPhaseWindup || target.ActiveCast.Phase == CastPhaseChannel) {
			if sk, exists := c.skills[target.ActiveCast.SkillID]; exists && (sk.InterruptibleByCC || def.ActionFlags&ActionBreakChannel != 0) {
				interruptedSchool := sk.School
				c.interruptActiveCast(target)
				out.Interrupted = true
				c.emitCombatEvent(CombatEventContext{
					Event:             TriggerOnInterruptSuccess,
					SourceID:          sourceID,
					TargetID:          target.ID,
					InterruptedSchool: interruptedSchool,
					Now:               now,
				})
			}
		}
	}

	// 触发 OnApply 与单位 TagReaction（如仁王混沌双属性异常）。
	if !target.Dead {
		c.runInlineApplyTriggers(sourceID, target, def.Triggers, now)
		c.evaluateUnitTagReactions(sourceID, target, now)
	}
	return out, nil
}

func (c *Engine) checkEffectImmunity(target *Unit, def EffectDef) string {
	if def.Hostile && target.State.HasDefense(DefenseInvulnerable) {
		return ImmuneReasonInvulnerable
	}
	if len(def.BlockedByImm) > 0 && target.Tags.HasAny(def.BlockedByImm) {
		return ImmuneReasonTag
	}
	// 轻受击硬直：拥有定力（Poise > 0）或霸体直接免疫。
	if def.Preset == PresetHitstun {
		if target.Resources.Poise > 0 || target.State.HasDefense(DefenseUnstoppable) {
			return ImmuneReasonPoiseHitstun
		}
	}
	// 全免控（ImmuneCC）拦截一切带 state.cc.* 标签的控制。
	isCC := false
	isHardOrDisp := false
	for _, gt := range def.GrantedTags {
		if gt.Matches(TagStateCC) {
			isCC = true
		}
		if gt.Matches(TagStateCCHard) || gt.Matches(TagStateCCDisplacement) || gt == TagStateSuppressed {
			isHardOrDisp = true
		}
		// 单标签精细免疫（例如 immune.displacement 仅免击退/击飞/击落）
		if gt.Matches(TagStateCCDisplacement) && target.Tags.HasTag(TagImmuneDisplacement) {
			return ImmuneReasonTag
		}
		if gt == TagStateSlowed && target.Tags.HasTag(TagImmuneSlow) {
			return ImmuneReasonTag
		}
	}
	if isCC && (target.State.HasDefense(DefenseImmuneCC) || target.Tags.HasTag(TagImmuneCC)) {
		return ImmuneReasonCC
	}
	// 霸体（完全免疫模式）：直接拒绝挂入硬控与强制位移（除非技能具备 BypassUnstoppable 如压制/抓投）。
	if isHardOrDisp && target.State.HasDefense(DefenseUnstoppable) && def.BypassFlags&BypassUnstoppable == 0 {
		return ImmuneReasonUnstoppable
	}
	return ""
}

func (c *Engine) consumeDR(target *Unit, group DRGroup, baseDur time.Duration, now time.Time) int32 {
	if target.DRStates == nil {
		target.DRStates = make(map[DRGroup]DRState)
	}
	st := target.DRStates[group]
	if !st.ResetAt.IsZero() && !now.Before(st.ResetAt) {
		st = DRState{}
	}
	switch st.Count {
	case 0:
		target.DRStates[group] = DRState{Count: 1, ResetAt: now.Add(baseDur + DefaultDRWindow)}
		return BpsBase
	case 1:
		halfDur := baseDur / 2
		target.DRStates[group] = DRState{Count: 2, ResetAt: now.Add(halfDur + DefaultDRWindow)}
		return DefaultDRSecondBps
	default:
		// 第 3 次起直接免疫，并维持窗口期。
		return 0
	}
}

func sameStackGroup(ef *ActiveEffect, def EffectDef, sourceID world.ID) bool {
	if ef.Def.EffectID == "" || ef.Def.EffectID != def.EffectID {
		return false
	}
	if def.StackScope == StackScopeByCaster {
		return ef.SourceID == sourceID
	}
	return true
}

func (c *Engine) tryStackExisting(sourceID world.ID, target *Unit, def EffectDef, effectiveDur time.Duration, now time.Time) (bool, uint64) {
	if def.StackPolicy == StackPolicyIndependent || def.StackPolicy == StackPolicyHighestMagnitudeWins {
		return false, 0
	}
	for i := range target.Effects {
		ef := &target.Effects[i]
		if !sameStackGroup(ef, def, sourceID) {
			continue
		}
		maxS := def.MaxStacks
		if maxS <= 0 {
			maxS = 1
		}
		switch def.StackPolicy {
		case StackPolicyRefreshDuration:
			if def.DurationType != DurationInfinite && effectiveDur > 0 {
				ef.ExpiresAt = now.Add(effectiveDur)
			}
			return true, ef.InstanceID

		case StackPolicyStackAndRefresh:
			if ef.Stacks < maxS {
				ef.Stacks++
				if !ef.Suppressed {
					target.Attrs.UpdateModifierStacks(ef.InstanceID, ef.Stacks)
				}
			}
			if def.DurationType != DurationInfinite && effectiveDur > 0 {
				ef.ExpiresAt = now.Add(effectiveDur)
			}
			return true, ef.InstanceID

		case StackPolicyStackIndependentTimer:
			exp := now.Add(effectiveDur)
			if len(ef.LayerExpiries) < int(maxS) {
				ef.LayerExpiries = append(ef.LayerExpiries, exp)
			} else {
				// 替换最早到期的一层
				oldest := 0
				for j := 1; j < len(ef.LayerExpiries); j++ {
					if ef.LayerExpiries[j].Before(ef.LayerExpiries[oldest]) {
						oldest = j
					}
				}
				ef.LayerExpiries[oldest] = exp
			}
			ef.Stacks = int32(len(ef.LayerExpiries))
			if exp.After(ef.ExpiresAt) {
				ef.ExpiresAt = exp
			}
			if !ef.Suppressed {
				target.Attrs.UpdateModifierStacks(ef.InstanceID, ef.Stacks)
			}
			return true, ef.InstanceID

		case StackPolicyExtendDuration:
			if def.DurationType != DurationInfinite && effectiveDur > 0 {
				nextExp := ef.ExpiresAt.Add(effectiveDur)
				if def.MaxDuration > 0 {
					capExp := now.Add(def.MaxDuration)
					if nextExp.After(capExp) {
						nextExp = capExp
					}
				}
				ef.ExpiresAt = nextExp
			}
			return true, ef.InstanceID
		}
	}
	return false, 0
}

func (c *Engine) activateEffectState(sourceID world.ID, target *Unit, ef *ActiveEffect, effectiveDur time.Duration, now time.Time) {
	def := ef.Def
	target.State.AddActionFlags(def.ActionFlags)
	target.State.AddDefenseFlags(def.DefenseFlags)
	target.State.AddBehavior(ef.InstanceID, def.Behavior, def.BehaviorPriority, sourceID)
	target.State.AddAnimOverride(ef.InstanceID, def.CueAnim)
	for _, gt := range def.GrantedTags {
		target.Tags.Add(gt)
	}
	for _, it := range def.ImmuneTags {
		target.Tags.Add(it)
	}
	if len(def.AttrModifiers) > 0 {
		target.Attrs.AddModifiers(ef.InstanceID, def.AttrModifiers, ef.Stacks)
		c.clampHPToMax(target)
	}
	if def.Motion != nil {
		var srcPos world.Point
		var casterYaw float64
		if src := c.units[sourceID]; src != nil {
			srcPos = src.Pos
			casterYaw = src.Yaw
		}
		target.Motion.AddMotion(ef.InstanceID, sourceID, srcPos, target.Pos, casterYaw, *def.Motion, now, effectiveDur)
	}
	if def.AuraID > 0 {
		c.SpawnAura(target.ID, def.AuraID, ef.InstanceID, nil, now)
	}
}

func (c *Engine) deactivateEffectState(target *Unit, ef *ActiveEffect, now time.Time) {
	def := ef.Def
	target.State.RemoveActionFlags(def.ActionFlags)
	target.State.RemoveDefenseFlags(def.DefenseFlags)
	target.State.RemoveBehavior(ef.InstanceID)
	target.State.RemoveAnimOverride(ef.InstanceID)
	for _, gt := range def.GrantedTags {
		target.Tags.Remove(gt)
	}
	for _, it := range def.ImmuneTags {
		target.Tags.Remove(it)
	}
	if len(def.AttrModifiers) > 0 {
		target.Attrs.RemoveModifiers(ef.InstanceID)
		c.clampHPToMax(target)
	}
	target.Attrs.RemoveShield(ef.InstanceID)
	target.Motion.RemoveByEffect(ef.InstanceID)
	if def.AuraID > 0 {
		c.RemoveAurasByParentEffect(ef.InstanceID, now)
	}
}

func (c *Engine) removeEffectAt(target *Unit, idx int, naturalExpire bool, now time.Time) {
	if idx < 0 || idx >= len(target.Effects) {
		return
	}
	ef := target.Effects[idx]
	wasSuppressed := ef.Suppressed
	if !wasSuppressed {
		c.deactivateEffectState(target, &ef, now)
	}
	// 删除槽位
	copy(target.Effects[idx:], target.Effects[idx+1:])
	target.Effects = target.Effects[:len(target.Effects)-1]

	// HighestMagnitudeWins：若移除的是生效项，同一帧无缝唤醒次高优先级 Suppressed 实例。
	if !wasSuppressed && ef.Def.StackPolicy == StackPolicyHighestMagnitudeWins && ef.Def.EffectID != "" {
		bestIdx := -1
		for i := range target.Effects {
			cand := &target.Effects[i]
			if !cand.Suppressed || !sameStackGroup(cand, ef.Def, ef.SourceID) {
				continue
			}
			if bestIdx < 0 || cand.Def.MagnitudePriority > target.Effects[bestIdx].Def.MagnitudePriority {
				bestIdx = i
			}
		}
		if bestIdx >= 0 {
			promoted := &target.Effects[bestIdx]
			promoted.Suppressed = false
			remDur := time.Duration(0)
			if !promoted.ExpiresAt.IsZero() {
				remDur = promoted.ExpiresAt.Sub(now)
			}
			c.activateEffectState(promoted.SourceID, target, promoted, remDur, now)
		}
	}

	// 触发到期或驱散事件（如冰冻到期转减速、痛苦无常被驱散反伤）。
	if !target.Dead && len(ef.Def.Triggers) > 0 {
		ev := TriggerOnDispel
		if naturalExpire {
			ev = TriggerOnExpire
		}
		c.runEffectSpecificTriggers(&ef, CombatEventContext{
			Event:    ev,
			SourceID: ef.SourceID,
			TargetID: target.ID,
			Now:      now,
		})
	}
}

// RemoveEffectByInstanceID 按运行态实例 ID 精准移除 Buff。
func (c *Engine) RemoveEffectByInstanceID(targetID world.ID, instID uint64, naturalExpire bool, now time.Time) bool {
	target, ok := c.units[targetID]
	if !ok {
		return false
	}
	for i := range target.Effects {
		if target.Effects[i].InstanceID == instID {
			c.removeEffectAt(target, i, naturalExpire, now)
			return true
		}
	}
	return false
}

// DispelByTag 移除目标身上授予了匹配 tag 的所有效果（优先复用引擎逻辑时钟）。
func (c *Engine) DispelByTag(targetID world.ID, tag GameplayTag) int {
	now := c.lastTickAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return c.DispelByTagAt(targetID, tag, now)
}

// DispelByTagAt 在指定逻辑时间 now 移除目标身上授予了匹配 tag 的所有效果。
func (c *Engine) DispelByTagAt(targetID world.ID, tag GameplayTag, now time.Time) int {
	target, ok := c.units[targetID]
	if !ok || len(target.Effects) == 0 {
		return 0
	}
	removed := 0
	for i := len(target.Effects) - 1; i >= 0; i-- {
		ef := target.Effects[i]
		matched := false
		for _, gt := range ef.Def.GrantedTags {
			if gt.Matches(tag) {
				matched = true
				break
			}
		}
		if matched {
			c.removeEffectAt(target, i, false, now)
			removed++
		}
	}
	return removed
}

// DispelByCategory 按驱散分类、等级与最大条数精准驱散（如解控/魔法净化）。
func (c *Engine) DispelByCategory(targetID world.ID, cat DispelCategory, level DispelLevel, maxCount int, now time.Time) int {
	target, ok := c.units[targetID]
	if !ok || len(target.Effects) == 0 || cat == DispelNone {
		return 0
	}
	if level == 0 {
		level = DispelLevelNormal
	}
	removed := 0
	for i := len(target.Effects) - 1; i >= 0; i-- {
		if maxCount > 0 && removed >= maxCount {
			break
		}
		ef := target.Effects[i]
		if ef.Def.DispelCategory != cat {
			continue
		}
		effLevel := ef.Def.DispelLevel
		if effLevel == 0 {
			effLevel = DispelLevelNormal
		}
		if effLevel == DispelLevelNone || effLevel > level {
			continue
		}
		c.removeEffectAt(target, i, false, now)
		removed++
	}
	return removed
}

func (c *Engine) pruneExpiredEffects(u *Unit, now time.Time) {
	if u == nil || len(u.Effects) == 0 {
		return
	}
	for i := len(u.Effects) - 1; i >= 0; i-- {
		ef := &u.Effects[i]
		if ef.Def.DurationType == DurationInfinite || ef.ExpiresAt.IsZero() {
			continue
		}
		// 独立层计时队列逐层过期
		if ef.Def.StackPolicy == StackPolicyStackIndependentTimer && len(ef.LayerExpiries) > 0 {
			kept := ef.LayerExpiries[:0]
			var latest time.Time
			for _, exp := range ef.LayerExpiries {
				if now.Before(exp) {
					kept = append(kept, exp)
					if exp.After(latest) {
						latest = exp
					}
				}
			}
			ef.LayerExpiries = kept
			if len(kept) == 0 {
				c.removeEffectAt(u, i, true, now)
			} else if int32(len(kept)) != ef.Stacks {
				ef.Stacks = int32(len(kept))
				ef.ExpiresAt = latest
				if !ef.Suppressed {
					u.Attrs.UpdateModifierStacks(ef.InstanceID, ef.Stacks)
				}
			}
			continue
		}

		if !now.Before(ef.ExpiresAt) {
			// ExpireDecayOne：到期减 1 层并重置单层计时
			if ef.Def.ExpirePolicy == ExpireDecayOne && ef.Stacks > 1 && ef.Def.Duration > 0 {
				ef.Stacks--
				ef.ExpiresAt = now.Add(ef.Def.Duration)
				if !ef.Suppressed {
					u.Attrs.UpdateModifierStacks(ef.InstanceID, ef.Stacks)
				}
				continue
			}
			c.removeEffectAt(u, i, true, now)
		}
	}
}

func (c *Engine) clampHPToMax(u *Unit) {
	maxHP := int32(u.Attrs.Get(AttrMaxHP))
	u.Stats.MaxHP = maxHP
	if u.Stats.CurrentHP > maxHP {
		u.Stats.CurrentHP = maxHP
	}
	u.Stats.Attack = int32(u.Attrs.Get(AttrAttack))
	u.Stats.Defense = int32(u.Attrs.Get(AttrDefense))
}

// tickPeriodicEffects 推进周期性 DoT / HoT 跳动。
func (c *Engine) tickPeriodicEffects(u *Unit, now time.Time) {
	if u.Dead || len(u.Effects) == 0 {
		return
	}
	// 复制实例 ID 列表以防回调中途增删 Effects 导致切片越界
	ids := make([]uint64, 0, len(u.Effects))
	for _, ef := range u.Effects {
		if !ef.Suppressed && ef.Def.TickPeriod > 0 && !ef.NextTickAt.IsZero() && !now.Before(ef.NextTickAt) {
			ids = append(ids, ef.InstanceID)
		}
	}
	for _, id := range ids {
		if u.Dead {
			break
		}
		var ef *ActiveEffect
		for i := range u.Effects {
			if u.Effects[i].InstanceID == id {
				ef = &u.Effects[i]
				break
			}
		}
		if ef == nil || ef.Suppressed || ef.Def.PeriodicOp == nil {
			continue
		}
		for !now.Before(ef.NextTickAt) && (ef.ExpiresAt.IsZero() || !ef.NextTickAt.After(ef.ExpiresAt)) {
			op := *ef.Def.PeriodicOp
			op.BaseValue = int32(math.Round(float64(op.BaseValue) * float64(ef.Stacks)))
			op.ScaleBps = op.ScaleBps * ef.Stacks
			var out ApplyEffectOutcome
			c.executeInstantOp(ef.SourceID, u, op, ef, ef.NextTickAt, &out)
			ef.NextTickAt = ef.NextTickAt.Add(ef.Def.TickPeriod)
			if u.Dead {
				break
			}
		}
	}
}
