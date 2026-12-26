package combat

import (
	"math"
	"time"
)

// AttrModifierDef 定义一条属性修饰模板。
type AttrModifierDef struct {
	Attr     AttrKey
	Op       AttrModOp
	Value    int64 // FlatAdd/FinalFlat/Override 为实际数值；PctAdd/PctMul/SlowMax/DamageReduceMax 为万分比
	Priority int32 // AttrOpOverride 仲裁优先级
}

// ActiveAttrMod 为已挂入属性管线的运行态修饰项（绑定 EffectInstID 与当前层数）。
type ActiveAttrMod struct {
	EffectInstID uint64
	Def          AttrModifierDef
	Stacks       int32
}

// ShieldEntry 表示单位护盾队列中的一个独立护盾实例。
type ShieldEntry struct {
	EffectInstID uint64
	Type         ShieldType
	Remaining    int32
	ExpiresAt    time.Time
}

// AttrPipeline 维护单单位的无锁分层属性计算与护盾队列：
//   - 通用公式：Final = ((Base + sum(FlatAdd)) * (1 + sum(PctAdd)) * prod(PctMul)) + sum(FinalFlat)
//   - 移速减速：不可叠加，取最强 SlowMax + 全局保底最低移速 DefaultMinMoveSpeedCm
//   - 百分比减伤：不可叠加，取最高值 DamageReduceMax（上限 DefaultMaxDamageReduceBps）
//   - 护盾消耗：按剩余过期时间最短（Soonest-to-Expire First）优先消耗匹配系别护盾
type AttrPipeline struct {
	Base      [AttrCount]int64
	Final     [AttrCount]int64
	Dirty     bool
	Modifiers []ActiveAttrMod
	Shields   []ShieldEntry
}

// InitDefaults 初始化战斗单位的默认派生属性基值。
func (p *AttrPipeline) InitDefaults(maxHP, attack, defense, moveSpeed int32) {
	if moveSpeed <= 0 {
		moveSpeed = DefaultMoveSpeedCm
	}
	p.Base[AttrMaxHP] = int64(maxHP)
	p.Base[AttrAttack] = int64(attack)
	p.Base[AttrDefense] = int64(defense)
	p.Base[AttrMoveSpeed] = int64(moveSpeed)
	p.Base[AttrCritChanceBps] = 0
	p.Base[AttrCritMultBps] = int64(DefaultCritMultiplierBps)
	p.Base[AttrDodgeChanceBps] = 0
	p.Base[AttrDamageBonusBps] = 0
	p.Base[AttrDamageTakenBps] = int64(BpsBase)
	p.Base[AttrDamageReduceBps] = 0
	p.Base[AttrTenacityBps] = 0
	p.Base[AttrHealReceivedBps] = int64(DefaultHealReceivedBps)
	p.Base[AttrThreatMulBps] = int64(DefaultThreatMulBps)
	p.Base[AttrStaminaRegenBps] = int64(BpsBase)
	p.Base[AttrPoiseRegenBps] = int64(BpsBase)
	p.Dirty = true
}

func (p *AttrPipeline) SetBase(k AttrKey, v int64) {
	if k >= AttrCount {
		return
	}
	if p.Base[k] != v {
		p.Base[k] = v
		p.Dirty = true
	}
}

func (p *AttrPipeline) AddModifiers(effectInstID uint64, mods []AttrModifierDef, stacks int32) {
	if len(mods) == 0 {
		return
	}
	if stacks <= 0 {
		stacks = 1
	}
	for _, m := range mods {
		p.Modifiers = append(p.Modifiers, ActiveAttrMod{
			EffectInstID: effectInstID,
			Def:          m,
			Stacks:       stacks,
		})
	}
	p.Dirty = true
}

func (p *AttrPipeline) UpdateModifierStacks(effectInstID uint64, stacks int32) {
	if stacks <= 0 {
		stacks = 1
	}
	changed := false
	for i := range p.Modifiers {
		if p.Modifiers[i].EffectInstID == effectInstID && p.Modifiers[i].Stacks != stacks {
			p.Modifiers[i].Stacks = stacks
			changed = true
		}
	}
	if changed {
		p.Dirty = true
	}
}

func (p *AttrPipeline) RemoveModifiers(effectInstID uint64) {
	if len(p.Modifiers) == 0 {
		return
	}
	kept := p.Modifiers[:0]
	removed := false
	for _, m := range p.Modifiers {
		if m.EffectInstID == effectInstID {
			removed = true
			continue
		}
		kept = append(kept, m)
	}
	p.Modifiers = kept
	if removed {
		p.Dirty = true
	}
}

// Get 返回惰性重算后的最终属性值。
func (p *AttrPipeline) Get(k AttrKey) int64 {
	if k >= AttrCount {
		return 0
	}
	if p.Dirty {
		p.Recompute()
	}
	return p.Final[k]
}

// Recompute 执行全槽位确定性重算。
func (p *AttrPipeline) Recompute() {
	var (
		flatAdd     [AttrCount]int64
		pctAdd      [AttrCount]int64
		pctMul      [AttrCount]float64
		finalFlat   [AttrCount]int64
		hasOverride [AttrCount]bool
		overrideVal [AttrCount]int64
		overridePri [AttrCount]int32
		maxSlowBps  int64
		maxDRBps    int64
	)
	for i := range AttrCount {
		pctMul[i] = 1.0
	}
	for _, mod := range p.Modifiers {
		k := mod.Def.Attr
		if k >= AttrCount {
			continue
		}
		stacks := int64(mod.Stacks)
		if stacks <= 0 {
			stacks = 1
		}
		switch mod.Def.Op {
		case AttrOpFlatAdd:
			flatAdd[k] += mod.Def.Value * stacks
		case AttrOpPctAdd:
			pctAdd[k] += mod.Def.Value * stacks
		case AttrOpPctMul:
			factor := float64(mod.Def.Value) / float64(BpsBase)
			for range stacks {
				pctMul[k] *= factor
			}
		case AttrOpFinalFlat:
			finalFlat[k] += mod.Def.Value * stacks
		case AttrOpOverride:
			if !hasOverride[k] || mod.Def.Priority >= overridePri[k] {
				hasOverride[k] = true
				overrideVal[k] = mod.Def.Value
				overridePri[k] = mod.Def.Priority
			}
		case AttrOpSlowMax:
			// 减速不可叠加：取最强减速值（同效果若叠层按单效果强度取最大，不同来源间取 Max）
			v := mod.Def.Value * stacks
			if v > maxSlowBps {
				maxSlowBps = v
			}
		case AttrOpDamageReduceMax:
			// 百分比减伤不可叠加：取最高值
			v := mod.Def.Value
			if v > maxDRBps {
				maxDRBps = v
			}
		}
	}

	for k := AttrKey(0); k < AttrCount; k++ {
		if hasOverride[k] {
			p.Final[k] = overrideVal[k]
			continue
		}
		if k == AttrDamageReduceBps {
			baseDR := p.Base[k]
			if maxDRBps > baseDR {
				baseDR = maxDRBps
			}
			if baseDR < 0 {
				baseDR = 0
			}
			if baseDR > int64(DefaultMaxDamageReduceBps) {
				baseDR = int64(DefaultMaxDamageReduceBps)
			}
			p.Final[k] = baseDR
			continue
		}
		val := float64(p.Base[k]+flatAdd[k]) * (1.0 + float64(pctAdd[k])/float64(BpsBase)) * pctMul[k]
		out := int64(math.Round(val)) + finalFlat[k]

		switch k {
		case AttrMaxHP:
			if out < 1 {
				out = 1
			}
		case AttrMoveSpeed:
			if maxSlowBps > 0 {
				if maxSlowBps > int64(BpsBase) {
					maxSlowBps = int64(BpsBase)
				}
				out = out * (int64(BpsBase) - maxSlowBps) / int64(BpsBase)
			}
			if out < int64(DefaultMinMoveSpeedCm) {
				out = int64(DefaultMinMoveSpeedCm)
			}
		case AttrTenacityBps:
			if out < 0 {
				out = 0
			}
			if out > int64(DefaultMaxTenacityBps) {
				out = int64(DefaultMaxTenacityBps)
			}
		case AttrHealReceivedBps, AttrDamageTakenBps, AttrStaminaRegenBps, AttrPoiseRegenBps:
			if out < 0 {
				out = 0
			}
		}
		p.Final[k] = out
	}
	p.Dirty = false
}

// AddShield 挂载或刷新护盾实例。
func (p *AttrPipeline) AddShield(effectInstID uint64, sType ShieldType, amount int32, expiresAt time.Time) {
	if amount <= 0 {
		return
	}
	for i := range p.Shields {
		if p.Shields[i].EffectInstID == effectInstID {
			p.Shields[i].Remaining = amount
			p.Shields[i].ExpiresAt = expiresAt
			return
		}
	}
	p.Shields = append(p.Shields, ShieldEntry{
		EffectInstID: effectInstID,
		Type:         sType,
		Remaining:    amount,
		ExpiresAt:    expiresAt,
	})
}

// RemoveShield 移除指定 Buff 对应的护盾。
func (p *AttrPipeline) RemoveShield(effectInstID uint64) {
	if len(p.Shields) == 0 {
		return
	}
	kept := p.Shields[:0]
	for _, s := range p.Shields {
		if s.EffectInstID != effectInstID {
			kept = append(kept, s)
		}
	}
	p.Shields = kept
}

// TotalShield 返回当前全部有效护盾总量。
func (p *AttrPipeline) TotalShield() int32 {
	var sum int32
	for _, s := range p.Shields {
		if s.Remaining > 0 {
			sum += s.Remaining
		}
	}
	return sum
}

// AbsorbDamage 按“剩余过期时间最短优先”消耗匹配伤害系别的护盾，返回吸收量与被击破的 EffectInstID 列表。
func (p *AttrPipeline) AbsorbDamage(school DamageSchool, dmg int32, now time.Time) (absorbed int32, brokenEffects []uint64) {
	if dmg <= 0 || len(p.Shields) == 0 {
		return 0, nil
	}
	remaining := dmg
	for remaining > 0 {
		bestIdx := -1
		for i := range p.Shields {
			s := &p.Shields[i]
			if s.Remaining <= 0 {
				continue
			}
			if !s.ExpiresAt.IsZero() && !now.Before(s.ExpiresAt) {
				continue
			}
			if !shieldMatchesSchool(s.Type, school) {
				continue
			}
			if bestIdx < 0 || shieldExpiresBefore(s.ExpiresAt, p.Shields[bestIdx].ExpiresAt) {
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			break
		}
		s := &p.Shields[bestIdx]
		take := min(remaining, s.Remaining)
		s.Remaining -= take
		remaining -= take
		absorbed += take
		if s.Remaining == 0 {
			brokenEffects = append(brokenEffects, s.EffectInstID)
		}
	}
	// 清理已耗尽护盾
	kept := p.Shields[:0]
	for _, s := range p.Shields {
		if s.Remaining > 0 {
			kept = append(kept, s)
		}
	}
	p.Shields = kept
	return absorbed, brokenEffects
}

func shieldMatchesSchool(st ShieldType, school DamageSchool) bool {
	if school == SchoolTrue {
		return false
	}
	switch st {
	case ShieldAll:
		return true
	case ShieldPhysical:
		return school == SchoolPhysical
	case ShieldMagic:
		return school != SchoolPhysical
	default:
		return false
	}
}

func shieldExpiresBefore(a, b time.Time) bool {
	if a.IsZero() {
		return false
	}
	if b.IsZero() {
		return true
	}
	return a.Before(b)
}
