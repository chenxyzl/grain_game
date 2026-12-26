package combat

import (
	"time"

	"grain_game/apps/shared/world"
)

// CombatEventContext 承载一次本地无锁战斗事件派发载荷。
type CombatEventContext struct {
	Event             TriggerEvent
	SourceID          world.ID
	TargetID          world.ID
	SkillID           uint32
	School            DamageSchool
	RawDamage         int32
	ShieldAbsorbed    int32
	HPLoss            int32
	Crit              bool
	NoReflect         bool
	InterruptedSchool DamageSchool
	Now               time.Time
}

// emitCombatEvent 向相关单位上的活跃 Effect 触发器同步派发事件，自带 MaxTriggerDepth=8 递归熔断。
func (c *Engine) emitCombatEvent(ctx CombatEventContext) {
	if c.triggerDepth >= DefaultMaxTriggerDepth {
		c.triggerDepthExhaustedCount++
		return
	}
	c.triggerDepth++
	defer func() { c.triggerDepth-- }()

	// 根据事件类型决定在哪个宿主单位的 Effects 上扫描触发器。
	switch ctx.Event {
	case TriggerOnTakeDamage, TriggerOnWallCollide, TriggerOnLand, TriggerOnParrySuccess, TriggerOnEvadeHit, TriggerOnBreak:
		if u := c.units[ctx.TargetID]; u != nil {
			c.dispatchUnitTriggers(u, ctx)
		}
	case TriggerOnDealDamage, TriggerOnCrit, TriggerOnKill, TriggerOnInterruptSuccess:
		if u := c.units[ctx.SourceID]; u != nil {
			c.dispatchUnitTriggers(u, ctx)
		}
	default:
		if u := c.units[ctx.TargetID]; u != nil {
			c.dispatchUnitTriggers(u, ctx)
		}
	}
}

func (c *Engine) dispatchUnitTriggers(host *Unit, ctx CombatEventContext) {
	if host == nil || len(host.Effects) == 0 {
		return
	}
	// 快照实例 ID，避免触发器自身移除/新增 Buff 破坏遍历。
	instIDs := make([]uint64, len(host.Effects))
	for i := range host.Effects {
		instIDs[i] = host.Effects[i].InstanceID
	}
	for _, instID := range instIDs {
		idx := -1
		for i := range host.Effects {
			if host.Effects[i].InstanceID == instID {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		ef := &host.Effects[idx]
		if ef.Suppressed || len(ef.Def.Triggers) == 0 {
			continue
		}
		removed := c.runEffectSpecificTriggers(ef, ctx)
		if removed {
			c.RemoveEffectByInstanceID(host.ID, instID, false, ctx.Now)
		}
	}
}

func (c *Engine) runEffectSpecificTriggers(ef *ActiveEffect, ctx CombatEventContext) (removeHostEffect bool) {
	if ef == nil || len(ef.Def.Triggers) == 0 {
		return false
	}
	if c.triggerDepth > DefaultMaxTriggerDepth {
		c.triggerDepthExhaustedCount++
		return false
	}
	hostID := ctx.TargetID
	if ctx.Event == TriggerOnDealDamage || ctx.Event == TriggerOnCrit || ctx.Event == TriggerOnKill || ctx.Event == TriggerOnInterruptSuccess {
		hostID = ctx.SourceID
	}
	host := c.units[hostID]

	for i, tr := range ef.Def.Triggers {
		if tr.Event != ctx.Event {
			continue
		}
		// 伤害反射死循环守卫：带 noReflect 的反伤伤害不再触发任何标记了 NoReflect 的子效果（覆盖 Inline 与 SubEffectIDs）。
		if ctx.Event == TriggerOnTakeDamage && ctx.NoReflect && len(tr.SubEffectIDs)+len(tr.InlineSubEffects) > 0 {
			hasReflect := false
			for _, sub := range tr.InlineSubEffects {
				if sub.InstantOp != nil && sub.InstantOp.NoReflect {
					hasReflect = true
					break
				}
			}
			if !hasReflect {
				for _, subID := range tr.SubEffectIDs {
					if sub, ok := c.effects[subID]; ok && sub.InstantOp != nil && sub.InstantOp.NoReflect {
						hasReflect = true
						break
					}
				}
			}
			if hasReflect {
				continue
			}
		}
		if ctx.Event == TriggerOnTakeDamage {
			if tr.RequireHPLoss {
				if ctx.HPLoss <= 0 {
					continue
				}
			} else if ctx.RawDamage <= 0 {
				continue
			}
		}
		if len(tr.ConditionTargetTags) > 0 {
			tu := c.units[ctx.TargetID]
			if tu == nil || !tu.Tags.HasAny(tr.ConditionTargetTags) {
				continue
			}
		}
		if len(tr.ConditionCasterTags) > 0 {
			su := c.units[ctx.SourceID]
			if su == nil || !su.Tags.HasAny(tr.ConditionCasterTags) {
				continue
			}
		}
		if ef.TriggerStates == nil {
			ef.TriggerStates = make(map[int]*triggerRuntime)
		}
		rt := ef.TriggerStates[i]
		if rt == nil {
			rt = &triggerRuntime{}
			ef.TriggerStates[i] = rt
		}
		if tr.ICD > 0 && !rt.NextReadyAt.IsZero() && ctx.Now.Before(rt.NextReadyAt) {
			continue
		}
		if tr.MaxProcs > 0 && rt.ProcCount >= tr.MaxProcs {
			continue
		}
		if tr.ProcChanceBps > 0 && tr.ProcChanceBps < BpsBase {
			if c.nextRollBps() >= tr.ProcChanceBps {
				continue
			}
		}

		rt.ProcCount++
		if tr.ICD > 0 {
			rt.NextReadyAt = ctx.Now.Add(tr.ICD)
		}

		destID := resolveTriggerTarget(tr.Target, hostID, ef.SourceID, ctx)
		for _, subID := range tr.SubEffectIDs {
			_, _ = c.ApplyEffectByID(hostID, destID, subID, ctx.Now)
		}
		for _, subDef := range tr.InlineSubEffects {
			_, _ = c.ApplyEffectDef(hostID, destID, subDef, ctx.Now)
		}
		if tr.RemoveSelfOnTrigger || (tr.RemoveOnExhaust && tr.MaxProcs > 0 && rt.ProcCount >= tr.MaxProcs) {
			removeHostEffect = true
		}
		if host != nil && host.Dead {
			break
		}
	}
	return removeHostEffect
}

func (c *Engine) runInlineApplyTriggers(sourceID world.ID, target *Unit, triggers []EffectTriggerDef, now time.Time) {
	if len(triggers) == 0 || c.triggerDepth >= DefaultMaxTriggerDepth {
		return
	}
	c.triggerDepth++
	defer func() { c.triggerDepth-- }()

	ctx := CombatEventContext{
		Event:    TriggerOnApply,
		SourceID: sourceID,
		TargetID: target.ID,
		Now:      now,
	}
	for _, tr := range triggers {
		if tr.Event != TriggerOnApply {
			continue
		}
		if len(tr.ConditionTargetTags) > 0 && !target.Tags.HasAny(tr.ConditionTargetTags) {
			continue
		}
		if len(tr.ConditionCasterTags) > 0 {
			src := c.units[sourceID]
			if src == nil || !src.Tags.HasAny(tr.ConditionCasterTags) {
				continue
			}
		}
		destID := resolveTriggerTarget(tr.Target, target.ID, sourceID, ctx)
		for _, subID := range tr.SubEffectIDs {
			_, _ = c.ApplyEffectByID(sourceID, destID, subID, now)
		}
		for _, subDef := range tr.InlineSubEffects {
			_, _ = c.ApplyEffectDef(sourceID, destID, subDef, now)
		}
	}
}

func resolveTriggerTarget(t TriggerTarget, hostID, effectSourceID world.ID, ctx CombatEventContext) world.ID {
	switch t {
	case TriggerTargetAttacker:
		return ctx.SourceID
	case TriggerTargetVictim:
		return ctx.TargetID
	case TriggerTargetSource:
		return effectSourceID
	default:
		return hostID
	}
}

// evaluateUnitTagReactions 检查单位异常标签组合反应（如仁王混沌：任意 2 种 debuff.element.* 自动触发混沌）。
func (c *Engine) evaluateUnitTagReactions(sourceID world.ID, target *Unit, now time.Time) {
	if target == nil || target.Dead || len(c.reactions) == 0 || c.triggerDepth >= DefaultMaxTriggerDepth {
		return
	}
	c.triggerDepth++
	defer func() { c.triggerDepth-- }()

	for _, rx := range c.reactions {
		if rx.TriggerType != ReactionTriggerUnitTags {
			continue
		}
		if target.ReactionICD != nil {
			if readyAt, ok := target.ReactionICD[rx.ReactionID]; ok && now.Before(readyAt) {
				continue
			}
		}
		matched := true
		for _, req := range rx.RequireTags {
			if !target.Tags.HasTag(req) {
				matched = false
				break
			}
		}
		if matched && rx.RequireDistinctPref != "" && rx.RequireDistinctCount > 0 {
			if target.Tags.CountDistinctWithPrefix(rx.RequireDistinctPref) < rx.RequireDistinctCount {
				matched = false
			}
		}
		if !matched {
			continue
		}
		if rx.ICD > 0 {
			if target.ReactionICD == nil {
				target.ReactionICD = make(map[string]time.Time)
			}
			target.ReactionICD[rx.ReactionID] = now.Add(rx.ICD)
		}
		for _, ct := range rx.ConsumeTags {
			c.DispelByTagAt(target.ID, ct, now)
		}
		if rx.ResultEffect != nil {
			_, _ = c.ApplyEffectDef(sourceID, target.ID, *rx.ResultEffect, now)
		} else if rx.ResultEffectID != "" {
			_, _ = c.ApplyEffectByID(sourceID, target.ID, rx.ResultEffectID, now)
		}
	}
}
