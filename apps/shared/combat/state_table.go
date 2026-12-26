package combat

import "grain_game/apps/shared/world"

// ActiveBehavior 记录一个正在参与行为接管仲裁的活跃条目（单槽互斥 + 优先级裁决）。
type ActiveBehavior struct {
	EffectInstID uint64
	Type         BehaviorType
	Priority     int32
	Seq          uint64
	SourceID     world.ID
}

// activeAnimEntry 记录活跃表现动画覆写条目（单槽优先级裁决）。
type activeAnimEntry struct {
	EffectInstID uint64
	Anim         CueAnimOverride
	Priority     int32
	Seq          uint64
}

// UnitStateTable 归属单一 CombatActor 无锁持有，以固定数组引用计数精确维护原子状态，
// 保证多控制叠加时短控过期绝不误删长控。
type UnitStateTable struct {
	actionRef   [64]uint16
	defenseRef  [64]uint16
	ActionMask  ActionFlag
	DefenseMask DefenseFlag

	behaviors []ActiveBehavior
	anims     []activeAnimEntry
	CueAnim   CueAnimOverride
	seqGen    uint64
}

// AddActionFlags 增加位掩码中所有置位的引用计数并刷新 ActionMask。
func (st *UnitStateTable) AddActionFlags(flags ActionFlag) {
	bits := uint64(flags)
	for i := uint(0); bits != 0 && i < 64; i++ {
		if bits&1 != 0 {
			st.actionRef[i]++
			st.ActionMask |= ActionFlag(1 << i)
		}
		bits >>= 1
	}
}

// RemoveActionFlags 减少位掩码引用计数，归零时清除对应位。
func (st *UnitStateTable) RemoveActionFlags(flags ActionFlag) {
	bits := uint64(flags)
	for i := uint(0); bits != 0 && i < 64; i++ {
		if bits&1 != 0 && st.actionRef[i] > 0 {
			st.actionRef[i]--
			if st.actionRef[i] == 0 {
				st.ActionMask &^= ActionFlag(1 << i)
			}
		}
		bits >>= 1
	}
}

// AddDefenseFlags 增加防御特权位引用计数并刷新 DefenseMask。
func (st *UnitStateTable) AddDefenseFlags(flags DefenseFlag) {
	bits := uint64(flags)
	for i := uint(0); bits != 0 && i < 64; i++ {
		if bits&1 != 0 {
			st.defenseRef[i]++
			st.DefenseMask |= DefenseFlag(1 << i)
		}
		bits >>= 1
	}
}

// RemoveDefenseFlags 减少防御特权位引用计数，归零时清除对应位。
func (st *UnitStateTable) RemoveDefenseFlags(flags DefenseFlag) {
	bits := uint64(flags)
	for i := uint(0); bits != 0 && i < 64; i++ {
		if bits&1 != 0 && st.defenseRef[i] > 0 {
			st.defenseRef[i]--
			if st.defenseRef[i] == 0 {
				st.DefenseMask &^= DefenseFlag(1 << i)
			}
		}
		bits >>= 1
	}
}

func (st *UnitStateTable) HasAction(flag ActionFlag) bool {
	return st.ActionMask&flag != 0
}

func (st *UnitStateTable) HasAnyAction(flags ActionFlag) bool {
	return st.ActionMask&flags != 0
}

func (st *UnitStateTable) HasDefense(flag DefenseFlag) bool {
	return st.DefenseMask&flag != 0
}

func (st *UnitStateTable) HasAnyDefense(flags DefenseFlag) bool {
	return st.DefenseMask&flags != 0
}

// AddBehavior 加入一个行为接管条目（按 Priority 降序、Seq 后到先得仲裁）。
func (st *UnitStateTable) AddBehavior(effectInstID uint64, bType BehaviorType, priority int32, sourceID world.ID) {
	if bType == BehaviorNone {
		return
	}
	if priority <= 0 {
		priority = defaultBehaviorPriority(bType)
	}
	st.seqGen++
	st.behaviors = append(st.behaviors, ActiveBehavior{
		EffectInstID: effectInstID,
		Type:         bType,
		Priority:     priority,
		Seq:          st.seqGen,
		SourceID:     sourceID,
	})
}

// RemoveBehavior 移除指定 Buff 关联的行为接管条目，低优先级未过期条目自动无缝接管。
func (st *UnitStateTable) RemoveBehavior(effectInstID uint64) {
	if len(st.behaviors) == 0 {
		return
	}
	kept := st.behaviors[:0]
	for _, b := range st.behaviors {
		if b.EffectInstID != effectInstID {
			kept = append(kept, b)
		}
	}
	st.behaviors = kept
}

// ActiveBehavior 返回当前仲裁胜出的唯一行为接管。
func (st *UnitStateTable) ActiveBehavior() (ActiveBehavior, bool) {
	if len(st.behaviors) == 0 {
		return ActiveBehavior{}, false
	}
	best := st.behaviors[0]
	for i := 1; i < len(st.behaviors); i++ {
		cand := st.behaviors[i]
		if cand.Priority > best.Priority || (cand.Priority == best.Priority && cand.Seq > best.Seq) {
			best = cand
		}
	}
	return best, true
}

// AddAnimOverride 登记表现动画覆写条目并更新最高优先级 CueAnim。
func (st *UnitStateTable) AddAnimOverride(effectInstID uint64, anim CueAnimOverride) {
	if anim == CueAnimNone {
		return
	}
	st.seqGen++
	st.anims = append(st.anims, activeAnimEntry{
		EffectInstID: effectInstID,
		Anim:         anim,
		Priority:     CueAnimPriority(anim),
		Seq:          st.seqGen,
	})
	st.recomputeAnim()
}

// RemoveAnimOverride 移除表现动画覆写并重算次优动画。
func (st *UnitStateTable) RemoveAnimOverride(effectInstID uint64) {
	if len(st.anims) == 0 {
		return
	}
	kept := st.anims[:0]
	for _, a := range st.anims {
		if a.EffectInstID != effectInstID {
			kept = append(kept, a)
		}
	}
	st.anims = kept
	st.recomputeAnim()
}

func (st *UnitStateTable) recomputeAnim() {
	if len(st.anims) == 0 {
		st.CueAnim = CueAnimNone
		return
	}
	best := st.anims[0]
	for i := 1; i < len(st.anims); i++ {
		cand := st.anims[i]
		if cand.Priority > best.Priority || (cand.Priority == best.Priority && cand.Seq > best.Seq) {
			best = cand
		}
	}
	st.CueAnim = best.Anim
}

func (st *UnitStateTable) Reset() {
	clear(st.actionRef[:])
	clear(st.defenseRef[:])
	st.ActionMask = ActionNone
	st.DefenseMask = DefenseNone
	st.behaviors = st.behaviors[:0]
	st.anims = st.anims[:0]
	st.CueAnim = CueAnimNone
}

func defaultBehaviorPriority(b BehaviorType) int32 {
	switch b {
	case BehaviorSleep:
		return BehaviorPrioritySleep
	case BehaviorFear:
		return BehaviorPriorityFear
	case BehaviorCharm:
		return BehaviorPriorityCharm
	case BehaviorTaunt:
		return BehaviorPriorityTaunt
	case BehaviorPolymorph:
		return BehaviorPriorityPolymorph
	case BehaviorMindControl:
		return BehaviorPriorityMindControl
	default:
		return 0
	}
}
