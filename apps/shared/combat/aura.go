package combat

import (
	"time"

	"grain_game/apps/shared/world"
)

// AuraDef 定义一等公民光环发射器（支持单位跟随光环与地面固定法阵光环）。
type AuraDef struct {
	AuraID             uint32
	AuraGroup          string        // 同类光环互斥分组（配合 HighestMagnitudeWins 实现高等级压制与无缝顶替）
	RadiusCm           int32         // 影响半径（cm）
	ScanInterval       time.Duration // 差集扫描间隔（默认 250ms）
	LingerDuration     time.Duration // 出圈粘滞宽限期（默认 500ms，防边界横跳闪烁）
	IncludeSelf        bool
	Filter             TargetFilter // Filter.Relation == FilterParty 时走 O(N) 小队直连短路
	DisableOnOwnerDead bool
	DisableOnBreak     bool // 宿主被施加 ActionNoPassive（破坏）时暂停并回收光环
	ChildEffectID      string
	ChildEffect        *EffectDef
}

// AuraMember 追踪受单个光环影响的成员状态（Active / Lingering）。
type AuraMember struct {
	TargetID          world.ID
	ChildEffectInstID uint64
	Lingering         bool
	LingerUntil       time.Time
}

// AuraInstance 为运行中的光环发射器实例（归属单一 CombatActor 无锁持有）。
type AuraInstance struct {
	InstanceID         uint64
	Def                AuraDef
	OwnerID            world.ID
	ParentEffectInstID uint64
	ZonePos            *world.Point // 非空表示固定地面法阵光环；空表示跟随 OwnerID 移动
	NextScanAt         time.Time
	Members            map[world.ID]*AuraMember
}

// RegisterAura 注册只读光环模板。
func (c *Engine) RegisterAura(def AuraDef) {
	if def.AuraID == 0 {
		return
	}
	if def.ScanInterval <= 0 {
		def.ScanInterval = DefaultAuraScanInterval
	}
	if def.LingerDuration <= 0 {
		def.LingerDuration = DefaultAuraLingerDuration
	}
	c.auraDefs[def.AuraID] = def
}

// SetPartyMembers 为单位设置当前小队/团队成员列表，支撑百人团战小队光环 O(N) 直连短路。
func (c *Engine) SetPartyMembers(unitID world.ID, members []world.ID) {
	if c.parties == nil {
		c.parties = make(map[world.ID]map[world.ID]bool)
	}
	if len(members) == 0 {
		delete(c.parties, unitID)
		return
	}
	set := make(map[world.ID]bool, len(members))
	for _, m := range members {
		set[m] = true
	}
	c.parties[unitID] = set
}

func (c *Engine) arePartyMembers(a, b world.ID) bool {
	if a == b {
		return true
	}
	if c.parties == nil {
		return false
	}
	if s := c.parties[a]; s != nil && s[b] {
		return true
	}
	if s := c.parties[b]; s != nil && s[a] {
		return true
	}
	return false
}

// SpawnAura 激活一个光环发射器（可挂在单位宿主 Buff 上，也可锚定在固定地面法阵坐标上）。
func (c *Engine) SpawnAura(ownerID world.ID, auraID uint32, parentEffectInstID uint64, zonePos *world.Point, now time.Time) (uint64, bool) {
	def, ok := c.auraDefs[auraID]
	if !ok {
		return 0, false
	}
	c.nextSpatialID++
	var zp *world.Point
	if zonePos != nil {
		cp := *zonePos
		zp = &cp
	}
	inst := &AuraInstance{
		InstanceID:         c.nextSpatialID,
		Def:                def,
		OwnerID:            ownerID,
		ParentEffectInstID: parentEffectInstID,
		ZonePos:            zp,
		NextScanAt:         now, // 立即执行首帧扫描
		Members:            make(map[world.ID]*AuraMember),
	}
	c.auras = append(c.auras, inst)
	c.scanSingleAura(inst, now)
	inst.NextScanAt = now.Add(def.ScanInterval)
	return inst.InstanceID, true
}

// RemoveAura 彻底卸载光环并同一帧批量回收全部托管子 Buff（零残留）。
func (c *Engine) RemoveAura(auraInstID uint64, now time.Time) {
	for i, a := range c.auras {
		if a == nil || a.InstanceID != auraInstID {
			continue
		}
		c.clearAuraMembers(a, now)
		c.auras = append(c.auras[:i], c.auras[i+1:]...)
		return
	}
}

// RemoveAurasByParentEffect 当宿主 Buff 被移除或过期时，立即批量回收绑定的光环。
func (c *Engine) RemoveAurasByParentEffect(parentEffectInstID uint64, now time.Time) {
	if parentEffectInstID == 0 || len(c.auras) == 0 {
		return
	}
	kept := c.auras[:0]
	for _, a := range c.auras {
		if a != nil && a.ParentEffectInstID == parentEffectInstID {
			c.clearAuraMembers(a, now)
			continue
		}
		kept = append(kept, a)
	}
	c.auras = kept
}

func (c *Engine) clearAuraMembers(a *AuraInstance, now time.Time) {
	if a == nil || len(a.Members) == 0 {
		return
	}
	for uid, mem := range a.Members {
		if mem != nil && mem.ChildEffectInstID != 0 {
			c.RemoveEffectByInstanceID(uid, mem.ChildEffectInstID, false, now)
		}
		delete(a.Members, uid)
	}
}

func (c *Engine) tickAuras(now time.Time) {
	if len(c.auras) == 0 {
		return
	}
	kept := c.auras[:0]
	for _, a := range c.auras {
		if a == nil {
			continue
		}
		owner := c.units[a.OwnerID]
		// 单位跟随光环：检查宿主死亡或被破坏（DisableOnBreak）
		if a.ZonePos == nil {
			if owner == nil {
				c.clearAuraMembers(a, now)
				continue
			}
			if owner.Dead && a.Def.DisableOnOwnerDead {
				c.clearAuraMembers(a, now)
				kept = append(kept, a)
				continue
			}
			if a.Def.DisableOnBreak && owner.State.HasAction(ActionNoPassive) {
				c.clearAuraMembers(a, now)
				kept = append(kept, a)
				continue
			}
		}

		// 检查粘滞期到期的成员（精确逐帧清理，不拖到下个扫描周期）
		for uid, mem := range a.Members {
			if mem.Lingering && !now.Before(mem.LingerUntil) {
				c.RemoveEffectByInstanceID(uid, mem.ChildEffectInstID, false, now)
				delete(a.Members, uid)
			}
		}

		// 按 ScanInterval 执行增量 Diff 扫描
		if !now.Before(a.NextScanAt) {
			c.scanSingleAura(a, now)
			a.NextScanAt = now.Add(a.Def.ScanInterval)
		}
		kept = append(kept, a)
	}
	c.auras = kept
}

func (c *Engine) scanSingleAura(a *AuraInstance, now time.Time) {
	var origin world.Point
	var owner *Unit
	if a.ZonePos != nil {
		origin = *a.ZonePos
		owner = c.units[a.OwnerID]
	} else {
		owner = c.units[a.OwnerID]
		if owner == nil || (owner.Dead && a.Def.DisableOnOwnerDead) {
			c.clearAuraMembers(a, now)
			return
		}
		origin = owner.Pos
	}

	inRange := c.queryAuraCandidates(a, owner, origin)

	// 1. 仍在圈内或新入圈成员
	for _, tgt := range inRange {
		if mem, exists := a.Members[tgt.ID]; exists {
			// 已在圈内：零重复挂载、零多余同步包；若正处粘滞宽限期则无缝恢复 Active
			if mem.Lingering {
				mem.Lingering = false
				mem.LingerUntil = time.Time{}
			}
			continue
		}
		// 新入圈：挂载一次 Infinite 子效果
		childDef, ok := c.resolveAuraChildEffect(a.Def)
		if !ok {
			continue
		}
		out, err := c.ApplyEffectDef(a.OwnerID, tgt.ID, childDef, now)
		if err == nil && out.Applied && out.InstanceID != 0 {
			for i := range tgt.Effects {
				if tgt.Effects[i].InstanceID == out.InstanceID {
					tgt.Effects[i].FromAuraID = a.InstanceID
					break
				}
			}
			a.Members[tgt.ID] = &AuraMember{
				TargetID:          tgt.ID,
				ChildEffectInstID: out.InstanceID,
			}
		}
	}

	// 2. 离开范围成员：启动 Linger 粘滞宽限（默认 500ms）而非立即闪烁删除
	inRangeSet := make(map[world.ID]bool, len(inRange))
	for _, tgt := range inRange {
		inRangeSet[tgt.ID] = true
	}
	for uid, mem := range a.Members {
		if inRangeSet[uid] {
			continue
		}
		tgt := c.units[uid]
		if tgt == nil || tgt.Dead {
			if tgt != nil {
				c.RemoveEffectByInstanceID(uid, mem.ChildEffectInstID, false, now)
			}
			delete(a.Members, uid)
			continue
		}
		if !mem.Lingering {
			if a.Def.LingerDuration <= 0 {
				c.RemoveEffectByInstanceID(uid, mem.ChildEffectInstID, false, now)
				delete(a.Members, uid)
			} else {
				mem.Lingering = true
				mem.LingerUntil = now.Add(a.Def.LingerDuration)
			}
		}
	}
}

// queryAuraCandidates 在 FilterParty 时走小队直连 O(N) 短路（跳过全图空间扫描），其他模式走统一 TargetSelector。
func (c *Engine) queryAuraCandidates(a *AuraInstance, owner *Unit, origin world.Point) []*Unit {
	r2 := float64(a.Def.RadiusCm) * float64(a.Def.RadiusCm)
	maxT := a.Def.Filter.MaxTargets
	if maxT <= 0 {
		maxT = DefaultAOEMaxTargets
	}

	if a.Def.Filter.Relation == FilterParty {
		c.auraPartyShortCircuitScans++
		out := make([]*Unit, 0, maxT)
		if a.Def.IncludeSelf && owner != nil && !owner.Dead {
			dx := float64(owner.Pos.X - origin.X)
			dy := float64(owner.Pos.Y - origin.Y)
			if dx*dx+dy*dy <= r2 {
				out = append(out, owner)
			}
		}
		if c.parties != nil {
			for mid := range c.parties[a.OwnerID] {
				if len(out) >= maxT {
					break
				}
				if mid == a.OwnerID {
					continue
				}
				u := c.units[mid]
				if u == nil || u.Dead {
					continue
				}
				dx := float64(u.Pos.X - origin.X)
				dy := float64(u.Pos.Y - origin.Y)
				if dx*dx+dy*dy <= r2 {
					out = append(out, u)
				}
			}
		}
		return out
	}

	c.auraSpatialScans++
	filter := a.Def.Filter
	filter.IncludeSelf = a.Def.IncludeSelf
	return c.SelectTargets(a.OwnerID, origin, 0, DeliveryDef{
		Type:     DeliveryCircleAOE,
		RadiusCm: a.Def.RadiusCm,
		Filter:   filter,
	})
}

func (c *Engine) resolveAuraChildEffect(def AuraDef) (EffectDef, bool) {
	var child EffectDef
	if def.ChildEffect != nil {
		child = *def.ChildEffect
	} else if def.ChildEffectID != "" {
		found, ok := c.effects[def.ChildEffectID]
		if !ok {
			return EffectDef{}, false
		}
		child = found
	} else {
		return EffectDef{}, false
	}
	// 光环子效果生命周期始终为 Infinite（由父光环统一托管，禁止周期续命闪烁）
	child.DurationType = DurationInfinite
	child.Duration = 0
	if def.AuraGroup != "" {
		child.EffectID = def.AuraGroup
		child.StackScope = StackScopeByTarget
		child.StackPolicy = StackPolicyHighestMagnitudeWins
	}
	return child, true
}

// VisibleEffectsForObserver 实现百人团战 Buff 三级同步裁剪（SyncScopeSelfOnly / TargetAndParty / AOIAll）。
func (c *Engine) VisibleEffectsForObserver(targetID, observerID world.ID) []ActiveEffect {
	tgt := c.units[targetID]
	if tgt == nil || len(tgt.Effects) == 0 {
		return nil
	}
	isSelf := targetID == observerID
	isParty := !isSelf && c.arePartyMembers(targetID, observerID)
	isSelected := false
	if !isSelf && !isParty {
		if obs := c.units[observerID]; obs != nil && obs.Target != nil && *obs.Target == targetID {
			isSelected = true
		}
	}

	out := make([]ActiveEffect, 0, len(tgt.Effects))
	for _, ef := range tgt.Effects {
		if ef.Suppressed {
			continue
		}
		switch ef.Def.SyncScope {
		case SyncScopeSelfOnly:
			if isSelf {
				out = append(out, ef)
			}
		case SyncScopeTargetAndParty:
			if isSelf || isParty || isSelected {
				out = append(out, ef)
			}
		default: // SyncScopeAOIAll
			out = append(out, ef)
		}
	}
	return out
}

// AuraScanStats 返回小队直连短路扫描次数与常规空间扫描次数（用于监控指标与单测断言）。
func (c *Engine) AuraScanStats() (partyShortCircuit, spatial int) {
	return c.auraPartyShortCircuitScans, c.auraSpatialScans
}
