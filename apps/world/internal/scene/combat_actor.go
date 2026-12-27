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

const (
	defaultWorldNPCRespawnDelay = 3 * time.Second
	combatNavHalfCm             = int32(6400)
	combatNavTileCm             = int32(400)
	defaultCombatPolicyCap      = 128
)

var defaultPlayerSkillIDs = []uint32{
	combat.SkillIDSlash,
	combat.SkillIDBattleCry,
	combat.SkillIDMend,
	combat.SkillIDPyroblast,
}

// combatActor 是 World 侧无锁权威战斗与副本管理 Actor：
// 私有持有 *combat.Engine 与 *world.InstanceManager，使用 Actor ScheduleOnce 定时器驱动 NPC 复活，
// 彻底消除跨协程战斗锁与野 goroutine（time.AfterFunc）。
type pushedMaskPair struct {
	action  combat.ActionFlag
	defense combat.DefenseFlag
}

type combatActor struct {
	grain.BaseActor
	worldID             string
	meshSlotID          string
	combatEpoch         uint64
	handoverID          string
	handingOver         bool
	handoverCommitted   bool
	handoverPending     []grain.Context
	eng                 *combat.Engine
	instances           *world.InstanceManager
	respawnDelay        time.Duration
	npcCancels          map[uint64]context.CancelFunc
	npcRespawnDeadlines map[uint64]time.Time
	lastPushedMasks     map[uint64]pushedMaskPair
	stopGASTick         context.CancelFunc
}

func NewCombatActor() grain.Actor {
	return NewCombatActorForWorld("", defaultWorldNPCRespawnDelay)
}

func NewCombatActorWithRespawnDelay(delay time.Duration) grain.Actor {
	return NewCombatActorForWorld("", delay)
}

func NewCombatActorForWorld(worldID string, delay time.Duration) grain.Actor {
	return NewCombatActorForWorldSlot(worldID, "", delay)
}

func NewCombatActorForWorldSlot(worldID, slotID string, delay time.Duration) grain.Actor {
	if delay <= 0 {
		delay = defaultWorldNPCRespawnDelay
	}
	return &combatActor{worldID: worldID, meshSlotID: slotID, respawnDelay: delay}
}

func (a *combatActor) Started() error {
	a.eng = combat.NewDefaultEngine()
	pol := policyFromEnv(defaultCombatPolicyCap)
	a.eng.SetSafeZoneChecker(pol.isSafe)
	a.eng.SetNavMesh(world.BuildGridNavMesh(-combatNavHalfCm, -combatNavHalfCm, combatNavHalfCm, combatNavHalfCm, combatNavTileCm, world.DefaultStaticMap(), true))
	a.instances = world.NewInstanceManager(nil)
	a.instances.RegisterMap(world.MapTemplate{MapID: "main", Name: "Overworld", HalfCm: 6400, MaxPlayers: 1000, IsInstance: false})
	a.instances.RegisterMap(world.MapTemplate{MapID: "crypt", Name: "Crypt Dungeon", HalfCm: 6400, MaxPlayers: 5, IsInstance: true})
	wID := a.worldID
	if wID == "" {
		wID = common.DefaultWorldID
	}
	_, _ = a.instances.CreateInstance(wID, "main", "overworld")
	a.npcCancels = make(map[uint64]context.CancelFunc)
	a.npcRespawnDeadlines = make(map[uint64]time.Time)
	a.lastPushedMasks = make(map[uint64]pushedMaskPair)
	if cancel, err := a.ScheduleRepeated(combat.RewindTickPeriod, combat.RewindTickPeriod, &pbi.CombatGASEngineTick{}); err == nil {
		a.stopGASTick = cancel
	}
	return nil
}

func (a *combatActor) PreStop() {
	if a.stopGASTick != nil {
		a.stopGASTick()
		a.stopGASTick = nil
	}
	for _, pctx := range a.handoverPending {
		pctx.ReplyError(errMeshRedirect)
	}
	a.handoverPending = nil
	for id, cancel := range a.npcCancels {
		cancel()
		delete(a.npcCancels, id)
	}
	clear(a.npcRespawnDeadlines)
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

func (a *combatActor) pushCombatStateIfChanged(id world.ID) {
	if a.eng == nil || id.NPC {
		return
	}
	act, def, _, _, _, _, ok := a.eng.UnitCombatState(id)
	if !ok {
		return
	}
	cur := pushedMaskPair{action: act, defense: def}
	if prev, seen := a.lastPushedMasks[id.Number]; seen && prev == cur {
		return
	}
	a.lastPushedMasks[id.Number] = cur
	a.pushCombatState(id)
}

func (a *combatActor) pushCombatState(id world.ID) {
	sys := a.System()
	if sys == nil || a.eng == nil || id.NPC {
		return
	}
	act, def, stam, maxStam, poise, maxPoise, ok := a.eng.UnitCombatState(id)
	if !ok {
		return
	}
	actorName := "c:" + strconv.FormatUint(id.Number, 10)
	if ref, err := sys.ClusterRef(common.WorldScopedKind(a.worldID, common.AvatarKind), actorName); err == nil {
		ref.Tell(&pbi.CombatStateSync{
			Uid:         id.Number,
			Npc:         false,
			ActionMask:  uint64(act),
			DefenseMask: uint64(def),
			Stamina:     stam,
			MaxStamina:  maxStam,
			Poise:       poise,
			MaxPoise:    maxPoise,
		})
	}
}

func (a *combatActor) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.CombatGASEngineTick:
		if a.handingOver || a.handoverCommitted || a.eng == nil {
			return
		}
		a.eng.SyncCatalogIfUpdated()
		now := time.Now().UTC()
		a.eng.RecordHistoryFrame(now)
		a.eng.TickGAS(now)
		for uid := range a.lastPushedMasks {
			a.pushCombatStateIfChanged(world.ID{Number: uid})
		}
		return

	case *pbi.CombatHandoverExportReq:
		if msg == nil || msg.HandoverId == "" {
			ctx.Reply(&pbi.CombatHandoverExportReply{Ok: false, Msg: "handover_id required"})
			return
		}
		if a.handingOver && a.handoverID != msg.HandoverId {
			ctx.Reply(&pbi.CombatHandoverExportReply{Ok: false, Msg: errHandoverConflict.Error()})
			return
		}
		a.handingOver = true
		a.handoverID = msg.HandoverId
		instList := a.instances.ListInstances()
		instSnaps := make([]*pbi.CombatInstanceSnapshot, 0, len(instList))
		for _, inst := range instList {
			instSnaps = append(instSnaps, &pbi.CombatInstanceSnapshot{
				WorldId: inst.WorldID,
				MapId:   inst.MapID,
				SceneId: inst.SceneID,
			})
		}
		snap := a.eng.ExportSnapshot(a.worldID, msg.NextEpoch, a.npcRespawnDeadlines, instSnaps)
		ctx.Reply(&pbi.CombatHandoverExportReply{Ok: true, Snapshot: snap})
		return

	case *pbi.CombatHandoverImportReq:
		if msg == nil || msg.Snapshot == nil {
			ctx.Reply(&pbi.RegionHandoverAck{Ok: false, Msg: "combat snapshot required"})
			return
		}
		for id, cancel := range a.npcCancels {
			cancel()
			delete(a.npcCancels, id)
		}
		clear(a.npcRespawnDeadlines)
		deadlines := a.eng.ImportSnapshot(msg.Snapshot)
		for _, inst := range msg.Snapshot.Instances {
			if inst != nil && inst.MapId != "" && inst.SceneId != "" {
				_, _ = a.instances.CreateInstance(inst.WorldId, inst.MapId, inst.SceneId)
			}
		}
		now := time.Now().UTC()
		for npcID, dl := range deadlines {
			rem := dl.Sub(now)
			if rem < 10*time.Millisecond {
				rem = 10 * time.Millisecond
			}
			a.npcRespawnDeadlines[npcID] = dl
			if cancel, sErr := a.ScheduleOnce(rem, &pbi.CombatNPCRespawnTick{NpcId: npcID}); sErr == nil {
				a.npcCancels[npcID] = cancel
			}
		}
		if msg.Snapshot.CombatEpoch > a.combatEpoch {
			a.combatEpoch = msg.Snapshot.CombatEpoch
		}
		a.handingOver = false
		a.handoverID = ""
		a.handoverCommitted = false
		ctx.Reply(&pbi.RegionHandoverAck{Ok: true})
		return

	case *pbi.CombatHandoverCommitReq:
		if msg == nil || !a.handingOver || msg.HandoverId != a.handoverID {
			ctx.Reply(&pbi.RegionHandoverAck{Ok: false, Msg: "no matching active combat handover"})
			return
		}
		for id, cancel := range a.npcCancels {
			cancel()
			delete(a.npcCancels, id)
		}
		clear(a.npcRespawnDeadlines)
		pending := a.handoverPending
		a.handoverPending = nil
		for _, pctx := range pending {
			pctx.ReplyError(errMeshRedirect)
		}
		a.handoverCommitted = true
		ctx.Reply(&pbi.RegionHandoverAck{Ok: true})
		if sys := a.System(); sys != nil && a.Self() != nil {
			sys.Poison(a.Self())
		}
		return

	case *pbi.CombatHandoverAbortReq:
		if msg == nil || !a.handingOver || msg.HandoverId != a.handoverID {
			ctx.Reply(&pbi.RegionHandoverAck{Ok: true, Msg: "already clean"})
			return
		}
		pending := a.handoverPending
		a.handoverPending = nil
		a.handingOver = false
		a.handoverID = ""
		ctx.Reply(&pbi.RegionHandoverAck{Ok: true})
		for _, pctx := range pending {
			a.handleCombatMsg(pctx)
		}
		return
	}

	if a.handoverCommitted {
		ctx.ReplyError(errMeshRedirect)
		return
	}
	if a.handingOver {
		a.handoverPending = append(a.handoverPending, ctx)
		return
	}
	a.handleCombatMsg(ctx)
}

func (a *combatActor) handleCombatMsg(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.CombatUpsertUnit:
		id := world.ID{Number: msg.Uid, NPC: msg.Npc}
		if msg.UpdatePosOnly {
			if _, _, _, ok := a.eng.UnitStatus(id); !ok && msg.Npc {
				def := combat.MonsterDefByID(msg.Uid)
				a.eng.UpsertUnit(id, world.Point{X: msg.X, Y: msg.Y}, def.MaxHP, def.Attack, def.Defense)
				a.eng.SetUnitFaction(id, def.Faction)
				a.eng.UpdateUnitPosition(id, world.Point{X: msg.X, Y: msg.Y}, msg.NonCombat)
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
			if msg.NonCombat {
				a.eng.UpdateUnitPosition(id, world.Point{X: msg.X, Y: msg.Y}, true)
			}
			if !msg.Npc {
				for _, sid := range defaultPlayerSkillIDs {
					_ = a.eng.LearnSkill(id, sid)
				}
			}
		} else {
			a.eng.UpdateUnitStats(id, msg.MaxHp, msg.Attack, msg.Defense)
			if msg.Faction > 0 {
				a.eng.SetUnitFaction(id, msg.Faction)
			}
		}

	case *pbi.CombatSyncSkillProfile:
		uid := world.ID{Number: msg.Uid}
		now := time.Now().UTC()
		longCDs := make(map[uint32]time.Time, len(msg.LongCooldownReadyAtMs))
		for sid, tsMs := range msg.LongCooldownReadyAtMs {
			if tsMs > 0 {
				longCDs[sid] = time.UnixMilli(tsMs).UTC()
			}
		}
		if err := a.eng.SyncUnitSkillProfile(uid, msg.LearnedSkillIds, msg.TalentEffectIds, longCDs, now); err != nil {
			if ctx.Sender() != nil {
				ctx.Reply(&pbi.CombatOpReply{Ok: false, Msg: err.Error()})
			}
			return
		}
		a.pushCombatStateIfChanged(uid)
		if ctx.Sender() != nil {
			ctx.Reply(&pbi.CombatOpReply{Ok: true})
		}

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
					a.npcRespawnDeadlines[res.TargetID.Number] = time.Now().UTC().Add(a.respawnDelay)
				}
			} else {
				a.notifyNPC(res.TargetID.Number, res.TargetHP, res.TargetMaxHP, false)
			}
		}
		a.pushCombatStateIfChanged(res.CasterID)
		if !res.TargetID.NPC {
			a.pushCombatStateIfChanged(res.TargetID)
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
		delete(a.npcRespawnDeadlines, msg.NpcId)
		targetID := world.ID{Number: msg.NpcId, NPC: true}
		spawnPos := combat.MonsterSpawnPos(msg.NpcId)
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
		a.pushCombatStateIfChanged(uid)
		hp, maxHP, _, _ := a.eng.UnitStatus(uid)
		ctx.Reply(&pbi.CombatRespawnReply{Ok: true, Hp: hp, MaxHp: maxHP})

	case *pbi.CombatUnitStatusReq:
		hp, maxHP, dead, ok := a.eng.UnitStatus(world.ID{Number: msg.Uid, NPC: msg.Npc})
		ctx.Reply(&pbi.CombatUnitStatusReply{Ok: ok, Hp: hp, MaxHp: maxHP, Dead: dead})

	case *pbi.CombatApplyEffectByID:
		uid := world.ID{Number: msg.Uid}
		res, err := a.eng.ApplyConsumableEffectByID(uid, msg.EffectId, time.Now().UTC())
		if err != nil {
			ctx.Reply(&pbi.CombatApplyEffectReply{Ok: false, Msg: err.Error()})
			return
		}
		a.pushCombatStateIfChanged(uid)
		ctx.Reply(&pbi.CombatApplyEffectReply{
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
