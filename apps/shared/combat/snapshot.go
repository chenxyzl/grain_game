package combat

import (
	"slices"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

// ExportSnapshot 导出单轨全量战斗快照以支持 World 无损热移交（E02 Live Handover）。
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
			Uid:        u.ID.Number,
			Npc:        u.ID.NPC,
			X:          u.Pos.X,
			Y:          u.Pos.Y,
			MaxHp:      int32(u.Attrs.Base[AttrMaxHP]),
			CurrentHp:  u.Stats.CurrentHP,
			Attack:     int32(u.Attrs.Base[AttrAttack]),
			Defense:    int32(u.Attrs.Base[AttrDefense]),
			Faction:    u.Faction,
			InSafeZone: u.InSafeZone,
			Dead:       u.Dead,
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
			us.GasEffects = make([]*pbi.CombatGASEffectSnapshot, 0, len(u.Effects))
			for _, ef := range u.Effects {
				tags := make([]string, 0, len(ef.Def.GrantedTags)+len(ef.Def.ImmuneTags))
				for _, gt := range ef.Def.GrantedTags {
					tags = append(tags, string(gt))
				}
				for _, it := range ef.Def.ImmuneTags {
					tags = append(tags, string(it))
				}
				var atkDelta, defDelta, periodicDmg, periodicHeal int32
				for _, am := range ef.Def.AttrModifiers {
					if am.Op == AttrOpFlatAdd {
						if am.Attr == AttrAttack {
							atkDelta += int32(am.Value)
						} else if am.Attr == AttrDefense {
							defDelta += int32(am.Value)
						}
					}
				}
				if ef.Def.PeriodicOp != nil {
					if ef.Def.PeriodicOp.Kind == InstantOpDamage {
						periodicDmg = ef.Def.PeriodicOp.BaseValue
					} else if ef.Def.PeriodicOp.Kind == InstantOpHeal {
						periodicHeal = ef.Def.PeriodicOp.BaseValue
					}
				}
				us.GasEffects = append(us.GasEffects, &pbi.CombatGASEffectSnapshot{
					EffectId:           ef.Def.EffectID,
					SourceUid:          ef.SourceID.Number,
					SourceNpc:          ef.SourceID.NPC,
					GrantedTags:        tags,
					Stacks:             ef.Stacks,
					AttackDelta:        atkDelta,
					DefenseDelta:       defDelta,
					PeriodicDamage:     periodicDmg,
					PeriodicHeal:       periodicHeal,
					TickPeriodNano:     ef.Def.TickPeriod.Nanoseconds(),
					ExpiresAtUnixNano:  ef.ExpiresAt.UnixNano(),
					NextTickAtUnixNano: ef.NextTickAt.UnixNano(),
				})
			}
		}
		if u.ID.NPC && u.Dead && npcRespawnDeadlines != nil {
			if dl, ok := npcRespawnDeadlines[u.ID.Number]; ok && !dl.IsZero() {
				us.NpcRespawnAtUnixNano = dl.UnixNano()
			}
		}
		snap.Units = append(snap.Units, us)
	}
	return snap
}

// ImportSnapshot 将迁移来的单轨战斗快照无损恢复到新 World 节点的 Combat Engine 中。
func (c *Engine) ImportSnapshot(snap *pbi.CombatSnapshot) map[uint64]time.Time {
	deadlines := make(map[uint64]time.Time)
	if snap == nil {
		return deadlines
	}
	units := make(map[world.ID]*Unit, len(snap.Units))
	now := time.Now().UTC()
	for _, us := range snap.Units {
		if us == nil {
			continue
		}
		id := world.ID{Number: us.Uid, NPC: us.Npc}
		kind := UnitKindPlayer
		poise := DefaultMaxPoise
		if id.NPC {
			kind = inferMonsterKind(id.Number, us.MaxHp)
			if kind == UnitKindBoss {
				poise = DefaultBossMaxPoise
			}
		}
		u := &Unit{
			ID:              id,
			Kind:            kind,
			Pos:             world.Point{X: us.X, Y: us.Y},
			Z:               world.TerrainHeightCm(us.X, us.Y),
			Stats:           UnitStats{MaxHP: us.MaxHp, CurrentHP: us.CurrentHp, Attack: us.Attack, Defense: us.Defense},
			Resources:       NewCombatResources(DefaultMaxStamina, poise, DefaultMaxEmpower),
			Faction:         us.Faction,
			InSafeZone:      us.InSafeZone,
			Learned:         make(map[uint32]bool, len(us.LearnedSkills)),
			Cooldowns:       make(map[uint32]time.Time, len(us.Cooldowns)),
			ActionCooldowns: make(map[ActionInputType]time.Time),
			SeenCasts:       make(map[string]bool, len(us.SeenCasts)),
			Dead:            us.Dead,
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
		if len(us.GasEffects) > 0 {
			u.Effects = make([]ActiveEffect, 0, len(us.GasEffects))
			for _, gs := range us.GasEffects {
				if gs == nil {
					continue
				}
				tags := make([]GameplayTag, 0, len(gs.GrantedTags))
				for _, t := range gs.GrantedTags {
					gt := GameplayTag(t)
					tags = append(tags, gt)
				}
				var mods []AttrModifierDef
				if gs.AttackDelta != 0 {
					mods = append(mods, AttrModifierDef{Attr: AttrAttack, Op: AttrOpFlatAdd, Value: int64(gs.AttackDelta)})
				}
				if gs.DefenseDelta != 0 {
					mods = append(mods, AttrModifierDef{Attr: AttrDefense, Op: AttrOpFlatAdd, Value: int64(gs.DefenseDelta)})
				}
				var periodic *InstantOpDef
				if gs.PeriodicDamage > 0 {
					periodic = &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: gs.PeriodicDamage}
				} else if gs.PeriodicHeal > 0 {
					periodic = &InstantOpDef{Kind: InstantOpHeal, BaseValue: gs.PeriodicHeal}
				}
				durType := DurationTimed
				var exp time.Time
				if gs.ExpiresAtUnixNano > 0 {
					exp = time.Unix(0, gs.ExpiresAtUnixNano).UTC()
				} else {
					durType = DurationInfinite
				}
				c.nextEffectInstID++
				ef := ActiveEffect{
					InstanceID: c.nextEffectInstID,
					Def: EffectDef{
						EffectID:      gs.EffectId,
						DurationType:  durType,
						GrantedTags:   tags,
						AttrModifiers: mods,
						PeriodicOp:    periodic,
						TickPeriod:    time.Duration(gs.TickPeriodNano),
					},
					SourceID:  world.ID{Number: gs.SourceUid, NPC: gs.SourceNpc},
					Stacks:    max(int32(1), gs.Stacks),
					ExpiresAt: exp,
				}
				if gs.NextTickAtUnixNano > 0 {
					ef.NextTickAt = time.Unix(0, gs.NextTickAtUnixNano).UTC()
				}
				u.Effects = append(u.Effects, ef)
				c.activateEffectState(ef.SourceID, u, &u.Effects[len(u.Effects)-1], exp.Sub(now), now)
			}
		}
		u.Attrs.Recompute()
		if id.NPC && u.Dead && us.NpcRespawnAtUnixNano > 0 {
			deadlines[id.Number] = time.Unix(0, us.NpcRespawnAtUnixNano).UTC()
		}
		units[id] = u
	}
	c.units = units
	return deadlines
}
