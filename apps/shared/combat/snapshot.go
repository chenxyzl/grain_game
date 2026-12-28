package combat

import (
	"math"
	"slices"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

const yawMilliScale = 1000.0

// ExportSnapshot 导出单轨全量战斗快照以支持 World 无损热移交（E02 Live Handover）：
// 覆盖单位资源（精力/定力/杀意）、活跃 Effect（含原子位/属性修饰/独立层计时/挂起态）、
// 控制递减 DR、强制物理运动（浮空/击落/击退）、光环发射器（含成员与粘滞宽限）、法阵、实体墙与双端连线。
func (c *Engine) ExportSnapshot(worldID string, combatEpoch uint64, npcRespawnDeadlines map[uint64]time.Time, instances []*pbi.CombatInstanceSnapshot) *pbi.CombatSnapshot {
	snap := &pbi.CombatSnapshot{
		WorldId:     worldID,
		CombatEpoch: combatEpoch,
		Units:       make([]*pbi.CombatUnitSnapshot, 0, len(c.units)),
		Instances:   instances,
	}
	for _, u := range c.units {
		if u == nil {
			continue
		}
		us := &pbi.CombatUnitSnapshot{
			Uid:                 u.ID.Number,
			Npc:                 u.ID.NPC,
			X:                   u.Pos.X,
			Y:                   u.Pos.Y,
			Z:                   u.Z,
			YawMilli:            int32(math.Round(u.Yaw * yawMilliScale)),
			MaxHp:               int32(u.Attrs.Base[AttrMaxHP]),
			CurrentHp:           u.Stats.CurrentHP,
			Attack:              int32(u.Attrs.Base[AttrAttack]),
			Defense:             int32(u.Attrs.Base[AttrDefense]),
			Faction:             u.Faction,
			InSafeZone:          u.InSafeZone,
			Dead:                u.Dead,
			UnitKind:            uint32(u.Kind),
			Stamina:             u.Resources.Stamina,
			MaxStamina:          u.Resources.MaxStamina,
			Poise:               u.Resources.Poise,
			MaxPoise:            u.Resources.MaxPoise,
			Empower:             u.Resources.Empower,
			InCombat:            u.InCombat,
			CombatUntilUnixNano: u.CombatUntil.UnixNano(),
		}
		if len(u.Learned) > 0 {
			us.LearnedSkills = make([]uint32, 0, len(u.Learned))
			for sid, ok := range u.Learned {
				if ok {
					us.LearnedSkills = append(us.LearnedSkills, sid)
				}
			}
			slices.Sort(us.LearnedSkills)
		}
		if u.Target != nil {
			us.HasTarget = true
			us.TargetUid = u.Target.Number
			us.TargetNpc = u.Target.NPC
		}
		if len(u.Cooldowns) > 0 {
			us.Cooldowns = make([]*pbi.CombatCooldownSnapshot, 0, len(u.Cooldowns))
			for sid, readyAt := range u.Cooldowns {
				us.Cooldowns = append(us.Cooldowns, &pbi.CombatCooldownSnapshot{
					SkillId:         sid,
					ReadyAtUnixNano: readyAt.UnixNano(),
				})
			}
		}
		if len(u.SeenCasts) > 0 {
			us.SeenCasts = make([]string, 0, len(u.SeenCasts))
			for cid, seen := range u.SeenCasts {
				if seen {
					us.SeenCasts = append(us.SeenCasts, cid)
				}
			}
			slices.Sort(us.SeenCasts)
		}
		if len(u.Effects) > 0 {
			us.Effects = make([]*pbi.CombatEffectSnapshot, 0, len(u.Effects))
			for _, ef := range u.Effects {
				tags := make([]string, 0, len(ef.Def.GrantedTags))
				for _, gt := range ef.Def.GrantedTags {
					tags = append(tags, string(gt))
				}
				immTags := make([]string, 0, len(ef.Def.ImmuneTags))
				for _, it := range ef.Def.ImmuneTags {
					immTags = append(immTags, string(it))
				}
				attrMods := make([]*pbi.CombatAttrModSnapshot, 0, len(ef.Def.AttrModifiers))
				for _, am := range ef.Def.AttrModifiers {
					attrMods = append(attrMods, &pbi.CombatAttrModSnapshot{
						Attr:     uint32(am.Attr),
						Op:       uint32(am.Op),
						Value:    am.Value,
						Priority: am.Priority,
					})
				}
				var periodicDmg, periodicHeal int32
				if ef.Def.PeriodicOp != nil {
					if ef.Def.PeriodicOp.Kind == InstantOpDamage {
						periodicDmg = ef.Def.PeriodicOp.BaseValue
					} else if ef.Def.PeriodicOp.Kind == InstantOpHeal {
						periodicHeal = ef.Def.PeriodicOp.BaseValue
					}
				}
				var layerExps []int64
				if len(ef.LayerExpiries) > 0 {
					layerExps = make([]int64, len(ef.LayerExpiries))
					for i, t := range ef.LayerExpiries {
						layerExps[i] = t.UnixNano()
					}
				}
				var expNano, tickNano int64
				if !ef.ExpiresAt.IsZero() {
					expNano = ef.ExpiresAt.UnixNano()
				}
				if !ef.NextTickAt.IsZero() {
					tickNano = ef.NextTickAt.UnixNano()
				}
				us.Effects = append(us.Effects, &pbi.CombatEffectSnapshot{
					InstanceId:            ef.InstanceID,
					EffectId:              ef.Def.EffectID,
					Preset:                string(ef.Def.Preset),
					SourceUid:             ef.SourceID.Number,
					SourceNpc:             ef.SourceID.NPC,
					DurationType:          uint32(ef.Def.DurationType),
					ActionFlags:           uint64(ef.Def.ActionFlags),
					DefenseFlags:          uint64(ef.Def.DefenseFlags),
					Behavior:              uint32(ef.Def.Behavior),
					BehaviorPriority:      ef.Def.BehaviorPriority,
					CueAnim:               uint32(ef.Def.CueAnim),
					GrantedTags:           tags,
					ImmuneTags:            immTags,
					AttrMods:              attrMods,
					Stacks:                ef.Stacks,
					PeriodicDamage:        periodicDmg,
					PeriodicHeal:          periodicHeal,
					TickPeriodNano:        ef.Def.TickPeriod.Nanoseconds(),
					ExpiresAtUnixNano:     expNano,
					NextTickAtUnixNano:    tickNano,
					Suppressed:            ef.Suppressed,
					MagnitudePriority:     ef.Def.MagnitudePriority,
					StackScope:            uint32(ef.Def.StackScope),
					StackPolicy:           uint32(ef.Def.StackPolicy),
					AuraId:                ef.Def.AuraID,
					FromAuraId:            ef.FromAuraID,
					LayerExpiriesUnixNano: layerExps,
					FromLoadout:           ef.FromLoadout,
				})
			}
		}
		if len(u.DRStates) > 0 {
			us.DrStates = make([]*pbi.CombatDRSnapshot, 0, len(u.DRStates))
			for grp, st := range u.DRStates {
				us.DrStates = append(us.DrStates, &pbi.CombatDRSnapshot{
					Group:           uint32(grp),
					Count:           uint32(st.Count),
					ResetAtUnixNano: st.ResetAt.UnixNano(),
				})
			}
		}
		if motions := u.Motion.Active(); len(motions) > 0 {
			us.Motions = make([]*pbi.CombatMotionSnapshot, 0, len(motions))
			for _, m := range motions {
				var expNano int64
				if !m.ExpiresAt.IsZero() {
					expNano = m.ExpiresAt.UnixNano()
				}
				us.Motions = append(us.Motions, &pbi.CombatMotionSnapshot{
					EffectInstId:      m.EffectInstID,
					SourceUid:         m.SourceID.Number,
					SourceNpc:         m.SourceID.NPC,
					MotionType:        uint32(m.Def.Type),
					Priority:          m.Priority,
					VelX:              m.VelX,
					VelY:              m.VelY,
					VelZ:              m.VelZ,
					RemainingDist:     m.RemainingDist,
					Gravity:           m.Def.GravityCmPerSec,
					CenterX:           m.Center.X,
					CenterY:           m.Center.Y,
					StartedAtUnixNano: m.StartedAt.UnixNano(),
					ExpiresAtUnixNano: expNano,
				})
			}
		}
		if u.Loadout != nil {
			us.Loadout = WeaponLoadoutToProto(u.ID.Number, *u.Loadout)
		}
		if !u.SwitchCooldownUntil.IsZero() {
			us.SwitchCooldownUntilUnixNano = u.SwitchCooldownUntil.UnixNano()
		}
		if u.ID.NPC && u.Dead && npcRespawnDeadlines != nil {
			if dl, ok := npcRespawnDeadlines[u.ID.Number]; ok && !dl.IsZero() {
				us.NpcRespawnAtUnixNano = dl.UnixNano()
			}
		}
		snap.Units = append(snap.Units, us)
	}

	// 导出活跃光环实例（含成员与粘滞宽限时间）
	for _, a := range c.auras {
		if a == nil {
			continue
		}
		as := &pbi.CombatAuraSnapshot{
			InstanceId:         a.InstanceID,
			AuraId:             a.Def.AuraID,
			OwnerUid:           a.OwnerID.Number,
			OwnerNpc:           a.OwnerID.NPC,
			ParentEffectInstId: a.ParentEffectInstID,
			NextScanAtUnixNano: a.NextScanAt.UnixNano(),
		}
		if a.ZonePos != nil {
			as.HasZonePos = true
			as.ZoneX = a.ZonePos.X
			as.ZoneY = a.ZonePos.Y
		}
		for _, m := range a.Members {
			if m == nil {
				continue
			}
			var lingerNano int64
			if !m.LingerUntil.IsZero() {
				lingerNano = m.LingerUntil.UnixNano()
			}
			as.Members = append(as.Members, &pbi.CombatAuraMemberSnapshot{
				TargetUid:           m.TargetID.Number,
				TargetNpc:           m.TargetID.NPC,
				ChildEffectInstId:   m.ChildEffectInstID,
				Lingering:           m.Lingering,
				LingerUntilUnixNano: lingerNano,
			})
		}
		snap.Auras = append(snap.Auras, as)
	}

	// 导出活跃地面法阵
	for _, z := range c.zones {
		if z == nil {
			continue
		}
		ft := make([]string, len(z.FieldTags))
		for i, t := range z.FieldTags {
			ft[i] = string(t)
		}
		snap.Zones = append(snap.Zones, &pbi.CombatZoneSnapshot{
			Id:                 z.ID,
			OwnerUid:           z.OwnerID.Number,
			OwnerNpc:           z.OwnerID.NPC,
			Faction:            z.Faction,
			CenterX:            z.Center.X,
			CenterY:            z.Center.Y,
			RadiusCm:           z.RadiusCm,
			FieldTags:          ft,
			TickPeriodNano:     z.TickPeriod.Nanoseconds(),
			NextTickAtUnixNano: z.NextTickAt.UnixNano(),
			ExpiresAtUnixNano:  z.ExpiresAt.UnixNano(),
			AuraInstId:         z.AuraInstID,
		})
	}

	// 导出动态实体墙
	for _, obs := range c.obstacles {
		if obs == nil {
			continue
		}
		snap.Obstacles = append(snap.Obstacles, &pbi.CombatObstacleSnapshot{
			Id:                obs.ID,
			OwnerUid:          obs.OwnerID.Number,
			OwnerNpc:          obs.OwnerID.NPC,
			CenterX:           obs.Center.X,
			CenterY:           obs.Center.Y,
			RadiusCm:          obs.RadiusCm,
			Hp:                obs.HP,
			MaxHp:             obs.MaxHP,
			ExpiresAtUnixNano: obs.ExpiresAt.UnixNano(),
		})
	}

	// 导出双端连线
	for _, t := range c.tethers {
		if t == nil {
			continue
		}
		snap.Tethers = append(snap.Tethers, &pbi.CombatTetherSnapshot{
			Id:                t.ID,
			SourceUid:         t.SourceID.Number,
			SourceNpc:         t.SourceID.NPC,
			TargetUid:         t.TargetID.Number,
			TargetNpc:         t.TargetID.NPC,
			TetherId:          t.Def.TetherID,
			BreakDistanceCm:   t.Def.BreakDistanceCm,
			Interceptable:     t.Def.Interceptable,
			InterceptRadiusCm: t.Def.InterceptRadiusCm,
			ExpiresAtUnixNano: t.ExpiresAt.UnixNano(),
		})
	}

	return snap
}

// ImportSnapshot 将迁移来的单轨全态战斗快照无损恢复到新 World 节点的 Combat Engine 中。
func (c *Engine) ImportSnapshot(snap *pbi.CombatSnapshot) map[uint64]time.Time {
	deadlines := make(map[uint64]time.Time)
	if snap == nil {
		return deadlines
	}
	units := make(map[world.ID]*Unit, len(snap.Units))
	now := c.lastTickAt
	if now.IsZero() {
		now = time.Now().UTC()
	}

	for _, us := range snap.Units {
		if us == nil {
			continue
		}
		id := world.ID{Number: us.Uid, NPC: us.Npc}
		kind := UnitKind(us.UnitKind)
		if us.UnitKind == 0 && id.NPC {
			kind = inferMonsterKind(id.Number, us.MaxHp)
		}
		maxStam := us.MaxStamina
		if maxStam <= 0 {
			maxStam = DefaultMaxStamina
		}
		maxPoise := us.MaxPoise
		if maxPoise <= 0 {
			maxPoise = DefaultMaxPoise
			if kind == UnitKindBoss {
				maxPoise = DefaultBossMaxPoise
			}
		}
		res := NewCombatResources(maxStam, maxPoise, DefaultMaxEmpower)
		if us.MaxStamina > 0 {
			res.Stamina = us.Stamina
		}
		if us.MaxPoise > 0 {
			res.Poise = us.Poise
		}
		res.Empower = us.Empower

		u := &Unit{
			ID:              id,
			Kind:            kind,
			Pos:             world.Point{X: us.X, Y: us.Y},
			Z:               us.Z,
			Yaw:             float64(us.YawMilli) / yawMilliScale,
			Stats:           UnitStats{MaxHP: us.MaxHp, CurrentHP: us.CurrentHp, Attack: us.Attack, Defense: us.Defense},
			Resources:       res,
			Faction:         us.Faction,
			InSafeZone:      us.InSafeZone,
			InCombat:        us.InCombat,
			Learned:         make(map[uint32]bool, len(us.LearnedSkills)),
			Cooldowns:       make(map[uint32]time.Time, len(us.Cooldowns)),
			ActionCooldowns: make(map[ActionInputType]time.Time),
			SeenCasts:       make(map[string]bool, len(us.SeenCasts)),
			Dead:            us.Dead,
		}
		if us.InCombat && us.CombatUntilUnixNano > 0 {
			u.CombatUntil = time.Unix(0, us.CombatUntilUnixNano).UTC()
			u.Tags.Add(TagStateCombat)
		}
		u.Attrs.InitDefaults(us.MaxHp, us.Attack, us.Defense, DefaultMoveSpeedCm)
		for _, sid := range us.LearnedSkills {
			u.Learned[sid] = true
		}
		if us.HasTarget {
			t := world.ID{Number: us.TargetUid, NPC: us.TargetNpc}
			u.Target = &t
		}
		for _, cd := range us.Cooldowns {
			u.Cooldowns[cd.SkillId] = time.Unix(0, cd.ReadyAtUnixNano).UTC()
		}
		for _, cid := range us.SeenCasts {
			u.SeenCasts[cid] = true
		}
		if len(us.DrStates) > 0 {
			u.DRStates = make(map[DRGroup]DRState, len(us.DrStates))
			for _, dr := range us.DrStates {
				u.DRStates[DRGroup(dr.Group)] = DRState{
					Count:   uint8(dr.Count),
					ResetAt: time.Unix(0, dr.ResetAtUnixNano).UTC(),
				}
			}
		}
		if len(us.Effects) > 0 {
			u.Effects = make([]ActiveEffect, 0, len(us.Effects))
			for _, gs := range us.Effects {
				if gs == nil {
					continue
				}
				tags := make([]GameplayTag, len(gs.GrantedTags))
				for i, t := range gs.GrantedTags {
					tags[i] = GameplayTag(t)
				}
				immTags := make([]GameplayTag, len(gs.ImmuneTags))
				for i, t := range gs.ImmuneTags {
					immTags[i] = GameplayTag(t)
				}
				mods := make([]AttrModifierDef, len(gs.AttrMods))
				for i, am := range gs.AttrMods {
					mods[i] = AttrModifierDef{
						Attr:     AttrKey(am.Attr),
						Op:       AttrModOp(am.Op),
						Value:    am.Value,
						Priority: am.Priority,
					}
				}
				var periodic *InstantOpDef
				if gs.PeriodicDamage > 0 {
					periodic = &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: gs.PeriodicDamage}
				} else if gs.PeriodicHeal > 0 {
					periodic = &InstantOpDef{Kind: InstantOpHeal, BaseValue: gs.PeriodicHeal}
				}
				var exp time.Time
				if gs.ExpiresAtUnixNano > 0 {
					exp = time.Unix(0, gs.ExpiresAtUnixNano).UTC()
				}
				var nextTick time.Time
				if gs.NextTickAtUnixNano > 0 {
					nextTick = time.Unix(0, gs.NextTickAtUnixNano).UTC()
				}
				var layerExps []time.Time
				if len(gs.LayerExpiriesUnixNano) > 0 {
					layerExps = make([]time.Time, len(gs.LayerExpiriesUnixNano))
					for i, n := range gs.LayerExpiriesUnixNano {
						layerExps[i] = time.Unix(0, n).UTC()
					}
				}
				instID := gs.InstanceId
				if instID == 0 {
					c.nextEffectInstID++
					instID = c.nextEffectInstID
				} else if instID > c.nextEffectInstID {
					c.nextEffectInstID = instID
				}
				ef := ActiveEffect{
					InstanceID: instID,
					Def: EffectDef{
						EffectID:          gs.EffectId,
						Preset:            StatePresetID(gs.Preset),
						DurationType:      EffectDurationType(gs.DurationType),
						ActionFlags:       ActionFlag(gs.ActionFlags),
						DefenseFlags:      DefenseFlag(gs.DefenseFlags),
						Behavior:          BehaviorType(gs.Behavior),
						BehaviorPriority:  gs.BehaviorPriority,
						CueAnim:           CueAnimOverride(gs.CueAnim),
						GrantedTags:       tags,
						ImmuneTags:        immTags,
						AttrModifiers:     mods,
						PeriodicOp:        periodic,
						TickPeriod:        time.Duration(gs.TickPeriodNano),
						MagnitudePriority: gs.MagnitudePriority,
						StackScope:        StackScope(gs.StackScope),
						StackPolicy:       StackPolicy(gs.StackPolicy),
						AuraID:            gs.AuraId,
					},
					SourceID:      world.ID{Number: gs.SourceUid, NPC: gs.SourceNpc},
					Stacks:        max(int32(1), gs.Stacks),
					ExpiresAt:     exp,
					NextTickAt:    nextTick,
					Suppressed:    gs.Suppressed,
					FromAuraID:    gs.FromAuraId,
					FromLoadout:   gs.FromLoadout,
					LayerExpiries: layerExps,
				}
				u.Effects = append(u.Effects, ef)
				if !ef.Suppressed {
					// 恢复状态位/标签/属性修饰；不重复 SpawnAura，由下方 snap.Auras 精确无损恢复
					c.restoreEffectStateWithoutAura(u, &u.Effects[len(u.Effects)-1])
				}
			}
		}
		if len(us.Motions) > 0 {
			for _, ms := range us.Motions {
				if ms == nil {
					continue
				}
				var exp time.Time
				if ms.ExpiresAtUnixNano > 0 {
					exp = time.Unix(0, ms.ExpiresAtUnixNano).UTC()
				}
				u.Motion.motions = append(u.Motion.motions, ActiveMotion{
					EffectInstID:  ms.EffectInstId,
					SourceID:      world.ID{Number: ms.SourceUid, NPC: ms.SourceNpc},
					Def:           MotionDef{Type: MotionType(ms.MotionType), GravityCmPerSec: ms.Gravity},
					Priority:      ms.Priority,
					VelX:          ms.VelX,
					VelY:          ms.VelY,
					VelZ:          ms.VelZ,
					RemainingDist: ms.RemainingDist,
					StartedAt:     time.Unix(0, ms.StartedAtUnixNano).UTC(),
					LastSteppedAt: now,
					ExpiresAt:     exp,
					Center:        world.Point{X: ms.CenterX, Y: ms.CenterY},
				})
			}
		}
		u.Attrs.Recompute()
		u.Stats.MaxHP = int32(u.Attrs.Get(AttrMaxHP))
		if us.Loadout != nil {
			ld := WeaponLoadoutFromProto(us.Loadout)
			u.Loadout = &ld
		}
		if us.SwitchCooldownUntilUnixNano > 0 {
			u.SwitchCooldownUntil = time.Unix(0, us.SwitchCooldownUntilUnixNano).UTC()
		}
		if id.NPC && u.Dead && us.NpcRespawnAtUnixNano > 0 {
			deadlines[id.Number] = time.Unix(0, us.NpcRespawnAtUnixNano).UTC()
		}
		units[id] = u
	}
	c.units = units

	// 恢复光环实例及成员/粘滞计时
	c.auras = c.auras[:0]
	for _, as := range snap.Auras {
		if as == nil {
			continue
		}
		def, ok := c.auraDefs[as.AuraId]
		if !ok {
			def = AuraDef{AuraID: as.AuraId, ScanInterval: DefaultAuraScanInterval, LingerDuration: DefaultAuraLingerDuration}
		}
		if as.InstanceId > c.nextSpatialID {
			c.nextSpatialID = as.InstanceId
		}
		var zp *world.Point
		if as.HasZonePos {
			p := world.Point{X: as.ZoneX, Y: as.ZoneY}
			zp = &p
		}
		inst := &AuraInstance{
			InstanceID:         as.InstanceId,
			Def:                def,
			OwnerID:            world.ID{Number: as.OwnerUid, NPC: as.OwnerNpc},
			ParentEffectInstID: as.ParentEffectInstId,
			ZonePos:            zp,
			NextScanAt:         time.Unix(0, as.NextScanAtUnixNano).UTC(),
			Members:            make(map[world.ID]*AuraMember, len(as.Members)),
		}
		for _, m := range as.Members {
			if m == nil {
				continue
			}
			tid := world.ID{Number: m.TargetUid, NPC: m.TargetNpc}
			var lu time.Time
			if m.LingerUntilUnixNano > 0 {
				lu = time.Unix(0, m.LingerUntilUnixNano).UTC()
			}
			inst.Members[tid] = &AuraMember{
				TargetID:          tid,
				ChildEffectInstID: m.ChildEffectInstId,
				Lingering:         m.Lingering,
				LingerUntil:       lu,
			}
		}
		c.auras = append(c.auras, inst)
	}

	// 恢复地面法阵
	c.zones = c.zones[:0]
	for _, zs := range snap.Zones {
		if zs == nil {
			continue
		}
		if zs.Id > c.nextSpatialID {
			c.nextSpatialID = zs.Id
		}
		ft := make([]GameplayTag, len(zs.FieldTags))
		for i, t := range zs.FieldTags {
			ft[i] = GameplayTag(t)
		}
		c.zones = append(c.zones, &GroundZone{
			ID:         zs.Id,
			OwnerID:    world.ID{Number: zs.OwnerUid, NPC: zs.OwnerNpc},
			Faction:    zs.Faction,
			Center:     world.Point{X: zs.CenterX, Y: zs.CenterY},
			RadiusCm:   zs.RadiusCm,
			FieldTags:  ft,
			TickPeriod: time.Duration(zs.TickPeriodNano),
			NextTickAt: time.Unix(0, zs.NextTickAtUnixNano).UTC(),
			ExpiresAt:  time.Unix(0, zs.ExpiresAtUnixNano).UTC(),
			AuraInstID: zs.AuraInstId,
		})
	}

	// 恢复动态实体墙
	c.obstacles = c.obstacles[:0]
	for _, os := range snap.Obstacles {
		if os == nil {
			continue
		}
		if os.Id > c.nextSpatialID {
			c.nextSpatialID = os.Id
		}
		c.obstacles = append(c.obstacles, &DynamicObstacle{
			ID:        os.Id,
			OwnerID:   world.ID{Number: os.OwnerUid, NPC: os.OwnerNpc},
			Center:    world.Point{X: os.CenterX, Y: os.CenterY},
			RadiusCm:  os.RadiusCm,
			HP:        os.Hp,
			MaxHP:     os.MaxHp,
			ExpiresAt: time.Unix(0, os.ExpiresAtUnixNano).UTC(),
		})
	}

	// 恢复双端连线
	c.tethers = c.tethers[:0]
	for _, ts := range snap.Tethers {
		if ts == nil {
			continue
		}
		if ts.Id > c.nextSpatialID {
			c.nextSpatialID = ts.Id
		}
		c.tethers = append(c.tethers, &TetherInstance{
			ID:       ts.Id,
			SourceID: world.ID{Number: ts.SourceUid, NPC: ts.SourceNpc},
			TargetID: world.ID{Number: ts.TargetUid, NPC: ts.TargetNpc},
			Def: TetherDef{
				TetherID:          ts.TetherId,
				BreakDistanceCm:   ts.BreakDistanceCm,
				Interceptable:     ts.Interceptable,
				InterceptRadiusCm: ts.InterceptRadiusCm,
			},
			ExpiresAt: time.Unix(0, ts.ExpiresAtUnixNano).UTC(),
		})
	}

	return deadlines
}

func (c *Engine) restoreEffectStateWithoutAura(target *Unit, ef *ActiveEffect) {
	def := ef.Def
	target.State.AddActionFlags(def.ActionFlags)
	target.State.AddDefenseFlags(def.DefenseFlags)
	target.State.AddBehavior(ef.InstanceID, def.Behavior, def.BehaviorPriority, ef.SourceID)
	target.State.AddAnimOverride(ef.InstanceID, def.CueAnim)
	for _, gt := range def.GrantedTags {
		target.Tags.Add(gt)
	}
	for _, it := range def.ImmuneTags {
		target.Tags.Add(it)
	}
	if len(def.AttrModifiers) > 0 {
		target.Attrs.AddModifiers(ef.InstanceID, def.AttrModifiers, ef.Stacks)
	}
}

// WeaponLoadoutToProto 将引擎双武器心法配置编码为内部协议消息（供 PlayerActor 下发与 E02 快照复用）。
func WeaponLoadoutToProto(uid uint64, l WeaponLoadout) *pbi.CombatSyncLoadout {
	toSlot := func(s LoadoutSlot) *pbi.CombatLoadoutSlot {
		if s.MartialID == "" {
			return nil
		}
		return &pbi.CombatLoadoutSlot{
			MartialId:        s.MartialID,
			WeaponModel:      s.WeaponModel,
			SkillIds:         append([]uint32(nil), s.SkillIDs...),
			EffectIds:        append([]string(nil), s.EffectIDs...),
			SwitchSkillId:    s.SwitchSkillID,
			SwitchCooldownMs: int32(s.SwitchCooldown.Milliseconds()),
		}
	}
	return &pbi.CombatSyncLoadout{
		Uid:            uid,
		ActiveSlot:     l.ActiveSlot,
		Primary:        toSlot(l.Primary),
		Secondary:      toSlot(l.Secondary),
		AffixEffectIds: append([]string(nil), l.AffixEffectIDs...),
	}
}

// WeaponLoadoutFromProto 将内部协议双武器心法消息解码为引擎运行结构。
func WeaponLoadoutFromProto(m *pbi.CombatSyncLoadout) WeaponLoadout {
	if m == nil {
		return WeaponLoadout{}
	}
	fromSlot := func(s *pbi.CombatLoadoutSlot) LoadoutSlot {
		if s == nil {
			return LoadoutSlot{}
		}
		return LoadoutSlot{
			MartialID:      s.MartialId,
			WeaponModel:    s.WeaponModel,
			SkillIDs:       append([]uint32(nil), s.SkillIds...),
			EffectIDs:      append([]string(nil), s.EffectIds...),
			SwitchSkillID:  s.SwitchSkillId,
			SwitchCooldown: time.Duration(s.SwitchCooldownMs) * time.Millisecond,
		}
	}
	return WeaponLoadout{
		ActiveSlot:     m.ActiveSlot,
		Primary:        fromSlot(m.Primary),
		Secondary:      fromSlot(m.Secondary),
		AffixEffectIDs: append([]string(nil), m.AffixEffectIds...),
	}
}
