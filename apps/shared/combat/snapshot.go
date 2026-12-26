package combat

import (
	"slices"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

// ExportSnapshot serializes the entire live Combat Engine state (all units, HP, stats, positions,
// learned skills, targets, active cooldowns, active buffs, cast deduplication keys, dead states,
// NPC respawn deadlines, and scene instances) for lossless live World handover.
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
			MaxHp:      u.Stats.MaxHP,
			CurrentHp:  u.Stats.CurrentHP,
			Attack:     u.Stats.Attack,
			Defense:    u.Stats.Defense,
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
		if len(u.Buffs) > 0 {
			us.Buffs = make([]*pbi.CombatBuffSnapshot, 0, len(u.Buffs))
			for _, b := range u.Buffs {
				us.Buffs = append(us.Buffs, &pbi.CombatBuffSnapshot{
					SkillId:           b.SkillID,
					AttackBonus:       b.AttackBonus,
					ExpiresAtUnixNano: b.ExpiresAt.UnixNano(),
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
				tags := make([]string, 0, len(ef.Def.GrantedTags))
				for _, gt := range ef.Def.GrantedTags {
					tags = append(tags, string(gt))
				}
				us.GasEffects = append(us.GasEffects, &pbi.CombatGASEffectSnapshot{
					EffectId:          ef.Def.EffectID,
					SourceUid:         ef.SourceID.Number,
					SourceNpc:         ef.SourceID.NPC,
					GrantedTags:       tags,
					Stacks:            ef.Stacks,
					AttackDelta:       ef.Def.AttackDelta,
					DefenseDelta:      ef.Def.DefenseDelta,
					PeriodicDamage:    ef.Def.PeriodicDamage,
					PeriodicHeal:      ef.Def.PeriodicHeal,
					TickPeriodNano:    ef.Def.TickPeriod.Nanoseconds(),
					ExpiresAtUnixNano: ef.ExpiresAt.UnixNano(),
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

// ImportSnapshot replaces all live combat units from a transferred CombatSnapshot,
// returning any pending NPC respawn deadlines so the receiving CombatActor can re-arm ScheduleOnce timers.
func (c *Engine) ImportSnapshot(snap *pbi.CombatSnapshot) map[uint64]time.Time {
	deadlines := make(map[uint64]time.Time)
	if snap == nil {
		return deadlines
	}
	units := make(map[world.ID]*Unit, len(snap.Units))
	for _, us := range snap.Units {
		if us == nil {
			continue
		}
		id := world.ID{Number: us.Uid, NPC: us.Npc}
		u := &Unit{
			ID:  id,
			Pos: world.Point{X: us.X, Y: us.Y},
			Stats: UnitStats{
				MaxHP:     us.MaxHp,
				CurrentHP: us.CurrentHp,
				Attack:    us.Attack,
				Defense:   us.Defense,
			},
			Faction:    us.Faction,
			InSafeZone: us.InSafeZone,
			Learned:    make(map[uint32]bool, len(us.LearnedSkills)),
			Cooldowns:  make(map[uint32]time.Time, len(us.Cooldowns)),
			SeenCasts:  make(map[string]bool, len(us.SeenCasts)),
			Dead:       us.Dead,
		}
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
		if len(us.Buffs) > 0 {
			u.Buffs = make([]ActiveBuff, 0, len(us.Buffs))
			for _, b := range us.Buffs {
				u.Buffs = append(u.Buffs, ActiveBuff{
					SkillID:     b.SkillId,
					AttackBonus: b.AttackBonus,
					ExpiresAt:   time.Unix(0, b.ExpiresAtUnixNano).UTC(),
				})
			}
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
					u.Tags.Add(gt)
				}
				ef := ActiveEffect{
					Def: GameplayEffectDef{
						EffectID:       gs.EffectId,
						GrantedTags:    tags,
						AttackDelta:    gs.AttackDelta,
						DefenseDelta:   gs.DefenseDelta,
						PeriodicDamage: gs.PeriodicDamage,
						PeriodicHeal:   gs.PeriodicHeal,
						TickPeriod:     time.Duration(gs.TickPeriodNano),
					},
					SourceID:  world.ID{Number: gs.SourceUid, NPC: gs.SourceNpc},
					Stacks:    gs.Stacks,
					ExpiresAt: time.Unix(0, gs.ExpiresAtUnixNano).UTC(),
				}
				if gs.NextTickAtUnixNano > 0 {
					ef.NextTickAt = time.Unix(0, gs.NextTickAtUnixNano).UTC()
				}
				u.Effects = append(u.Effects, ef)
			}
		}
		if id.NPC && u.Dead && us.NpcRespawnAtUnixNano > 0 {
			deadlines[id.Number] = time.Unix(0, us.NpcRespawnAtUnixNano).UTC()
		}
		units[id] = u
	}
	c.units = units
	return deadlines
}
