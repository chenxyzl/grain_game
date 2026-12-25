package scene

import (
	"context"
	"strconv"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const defaultWorldNPCRespawnDelay = 3 * time.Second

// combatActor 是 World 侧无锁权威战斗与副本管理 Actor：
// 私有持有 *combat.Engine 与 *world.InstanceManager，使用 Actor ScheduleOnce 定时器驱动 NPC 复活，
// 彻底消除跨协程战斗锁与野 goroutine（time.AfterFunc）。
type combatActor struct {
	grain.BaseActor
	worldID      string
	eng          *combat.Engine
	instances    *world.InstanceManager
	respawnDelay time.Duration
	npcCancels   map[uint64]context.CancelFunc
}

func NewCombatActor() grain.Actor {
	return NewCombatActorForWorld("", defaultWorldNPCRespawnDelay)
}

func NewCombatActorWithRespawnDelay(delay time.Duration) grain.Actor {
	return NewCombatActorForWorld("", delay)
}

func NewCombatActorForWorld(worldID string, delay time.Duration) grain.Actor {
	if delay <= 0 {
		delay = defaultWorldNPCRespawnDelay
	}
	return &combatActor{worldID: worldID, respawnDelay: delay}
}

func (a *combatActor) Started() error {
	a.eng = combat.NewDefaultEngine()
	a.instances = world.NewInstanceManager(nil)
	a.instances.RegisterMap(world.MapTemplate{MapID: "main", Name: "Overworld", HalfCm: 6400, MaxPlayers: 1000, IsInstance: false})
	a.instances.RegisterMap(world.MapTemplate{MapID: "crypt", Name: "Crypt Dungeon", HalfCm: 6400, MaxPlayers: 5, IsInstance: true})
	wID := a.worldID
	if wID == "" {
		wID = common.DefaultWorldID
	}
	_, _ = a.instances.CreateInstance(wID, "main", "overworld")
	a.npcCancels = make(map[uint64]context.CancelFunc)
	return nil
}

func (a *combatActor) PreStop() {
	for id, cancel := range a.npcCancels {
		cancel()
		delete(a.npcCancels, id)
	}
}

func (a *combatActor) notifyNPC(npcID uint64, hp, maxHP int32, dead bool) {
	sys := a.System()
	if sys == nil {
		return
	}
	if ref, err := sys.ClusterRef(common.WorldScopedKind(a.worldID, common.NPCKind), strconv.FormatUint(npcID, 10)); err == nil {
		ref.Tell(&pbi.NPCSync{Uid: npcID, Hp: hp, MaxHp: maxHP, Dead: dead})
	}
}

func (a *combatActor) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.CombatUpsertUnit:
		id := world.ID{Number: msg.Uid, NPC: msg.Npc}
		if msg.UpdatePosOnly {
			if _, _, _, ok := a.eng.UnitStatus(id); !ok && msg.Npc {
				a.eng.UpsertUnit(id, world.Point{X: msg.X, Y: msg.Y}, 240, 35, 5)
				a.eng.SetUnitFaction(id, combat.FactionHostile)
			} else {
				a.eng.UpdateUnitPosition(id, world.Point{X: msg.X, Y: msg.Y}, msg.NonCombat)
			}
			return
		}
		if msg.UpdateStatsOnly {
			a.eng.UpdateUnitStats(id, msg.MaxHp, msg.Attack, msg.Defense)
			if msg.Faction > 0 {
				a.eng.SetUnitFaction(id, msg.Faction)
			}
			return
		}
		if _, _, _, exists := a.eng.UnitStatus(id); !exists {
			a.eng.UpsertUnit(id, world.Point{X: msg.X, Y: msg.Y}, msg.MaxHp, msg.Attack, msg.Defense)
			if msg.Faction > 0 {
				a.eng.SetUnitFaction(id, msg.Faction)
			}
			if !msg.Npc {
				_ = a.eng.LearnSkill(id, 1)
				_ = a.eng.LearnSkill(id, 2)
				_ = a.eng.LearnSkill(id, 3)
			}
		} else {
			a.eng.UpdateUnitStats(id, msg.MaxHp, msg.Attack, msg.Defense)
			if msg.Faction > 0 {
				a.eng.SetUnitFaction(id, msg.Faction)
			}
		}

	case *pbi.CombatLearnSkill:
		err := a.eng.LearnSkill(world.ID{Number: msg.Uid}, msg.SkillId)
		if err != nil {
			ctx.Reply(&pbi.CombatOpReply{Ok: false, Msg: err.Error()})
			return
		}
		ctx.Reply(&pbi.CombatOpReply{Ok: true})

	case *pbi.CombatSelectTarget:
		err := a.eng.SelectTarget(world.ID{Number: msg.Uid}, world.ID{Number: msg.TargetId, NPC: msg.Npc})
		if err != nil {
			ctx.Reply(&pbi.CombatOpReply{Ok: false, Msg: err.Error()})
			return
		}
		ctx.Reply(&pbi.CombatOpReply{Ok: true})

	case *pbi.CombatCastSkill:
		res, err := a.eng.CastSkill(world.ID{Number: msg.Uid}, msg.SkillId, msg.CastId, time.Now().UTC())
		if err != nil {
			ctx.Reply(&pbi.CombatCastReply{Ok: false, Msg: err.Error()})
			return
		}
		if res.TargetID.NPC && res.Damage > 0 {
			if res.TargetDead {
				a.notifyNPC(res.TargetID.Number, 0, res.TargetMaxHP, true)
				if prev, ok := a.npcCancels[res.TargetID.Number]; ok {
					prev()
				}
				if cancel, sErr := a.ScheduleOnce(a.respawnDelay, &pbi.CombatNPCRespawnTick{NpcId: res.TargetID.Number}); sErr == nil {
					a.npcCancels[res.TargetID.Number] = cancel
				}
			} else {
				a.notifyNPC(res.TargetID.Number, res.TargetHP, res.TargetMaxHP, false)
			}
		}
		ctx.Reply(&pbi.CombatCastReply{
			Ok: true,
			Result: &ret.CastSkill_Reply{
				TargetId: res.TargetID.Number, TargetNpc: res.TargetID.NPC,
				Damage: res.Damage, Healed: res.Healed, TargetHp: res.TargetHP,
				TargetMaxHp: res.TargetMaxHP, TargetDead: res.TargetDead, BuffApplied: res.BuffApplied,
				CasterHp: res.CasterHP, CasterMaxHp: res.CasterMaxHP,
				CounterDamage: res.CounterDamage, CasterDead: res.CasterDead,
			},
		})

	case *pbi.CombatNPCRespawnTick:
		delete(a.npcCancels, msg.NpcId)
		targetID := world.ID{Number: msg.NpcId, NPC: true}
		spawnPos := world.Point{X: int32(150 * msg.NpcId), Y: 0}
		if err := a.eng.Respawn(targetID, spawnPos); err == nil {
			hp, maxHP, _, _ := a.eng.UnitStatus(targetID)
			a.notifyNPC(msg.NpcId, hp, maxHP, false)
		}

	case *pbi.CombatRespawn:
		uid := world.ID{Number: msg.Uid}
		pos := world.Point{X: msg.X, Y: msg.Y}
		if err := a.eng.Respawn(uid, pos); err != nil {
			ctx.Reply(&pbi.CombatRespawnReply{Ok: false, Msg: err.Error()})
			return
		}
		a.eng.UpdateUnitPosition(uid, pos, true)
		hp, maxHP, _, _ := a.eng.UnitStatus(uid)
		ctx.Reply(&pbi.CombatRespawnReply{Ok: true, Hp: hp, MaxHp: maxHP})

	case *pbi.CombatUnitStatusReq:
		hp, maxHP, dead, ok := a.eng.UnitStatus(world.ID{Number: msg.Uid, NPC: msg.Npc})
		ctx.Reply(&pbi.CombatUnitStatusReply{Ok: ok, Hp: hp, MaxHp: maxHP, Dead: dead})

	case *pbi.CombatApplyItemEffect:
		res, err := a.eng.ApplyItemEffect(
			world.ID{Number: msg.Uid},
			msg.EffectSourceId,
			msg.HealAmount,
			msg.BuffAttackBonus,
			time.Duration(msg.BuffDurationSec)*time.Second,
			time.Now().UTC(),
		)
		if err != nil {
			ctx.Reply(&pbi.CombatApplyItemEffectReply{Ok: false, Msg: err.Error()})
			return
		}
		ctx.Reply(&pbi.CombatApplyItemEffectReply{
			Ok:          true,
			Healed:      res.Healed,
			Hp:          res.CurrentHP,
			MaxHp:       res.MaxHP,
			BuffApplied: res.BuffApplied,
		})

	case *pbi.InstanceSwitchReq:
		worldID := msg.WorldId
		if worldID == "" {
			worldID = "w1"
		}
		var target *world.SceneInstance
		var err error
		if msg.ToSceneId != "" {
			var ok bool
			target, ok = a.instances.GetInstance(worldID, msg.ToSceneId)
			if !ok {
				target, err = a.instances.CreateInstance(worldID, msg.MapId, msg.ToSceneId)
			}
		} else {
			target, err = a.instances.CreateInstance(worldID, msg.MapId, "")
		}
		if err != nil || target == nil {
			errMsg := "instance creation failed"
			if err != nil {
				errMsg = err.Error()
			}
			ctx.Reply(&pbi.InstanceSwitchReply{Ok: false, Msg: errMsg})
			return
		}
		if err = a.instances.SwitchInstance(worldID, world.ID{Number: msg.Uid}, msg.FromSceneId, target.SceneID, world.Point{}); err != nil {
			ctx.Reply(&pbi.InstanceSwitchReply{Ok: false, Msg: err.Error()})
			return
		}
		ctx.Reply(&pbi.InstanceSwitchReply{
			Ok:      true,
			WorldId: target.WorldID,
			MapId:   target.MapID,
			SceneId: target.SceneID,
		})
	}
}
