package internal

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/testkit"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type npcSyncEvent struct {
	id    uint64
	hp    int32
	maxHP int32
	dead  bool
}

type recordingNPCActor struct {
	grain.BaseActor
	mu     *sync.Mutex
	events *[]npcSyncEvent
}

func (a *recordingNPCActor) Receive(ctx grain.Context) {
	if ns, ok := ctx.Message().(*pbi.NPCSync); ok {
		a.mu.Lock()
		*a.events = append(*a.events, npcSyncEvent{id: ns.Uid, hp: ns.Hp, maxHP: ns.MaxHp, dead: ns.Dead})
		a.mu.Unlock()
	}
}

// testCombatActor runs the CombatKind Grain protocol against shared/combat and shared/world
// over a real etcd-backed Grain cluster without violating Go's apps/world/internal boundary.
type testCombatActor struct {
	grain.BaseActor
	eng          *combat.Engine
	instances    *world.InstanceManager
	respawnDelay time.Duration
	npcCancels   map[uint64]context.CancelFunc
}

func (a *testCombatActor) Started() error {
	a.eng = combat.NewDefaultEngine()
	safeRect := world.DefaultSafeZoneRect()
	cities := world.DefaultCityCatalog()
	a.eng.SetSafeZoneChecker(func(p world.Point) bool {
		return world.IsInSafeZone(p, safeRect, cities)
	})
	a.instances = world.NewInstanceManager(nil)
	a.instances.RegisterMap(world.MapTemplate{MapID: "main", Name: "Overworld", HalfCm: 6400, MaxPlayers: 1000, IsInstance: false})
	a.instances.RegisterMap(world.MapTemplate{MapID: "crypt", Name: "Crypt Dungeon", HalfCm: 6400, MaxPlayers: 5, IsInstance: true})
	_, _ = a.instances.CreateInstance("w1", "main", "overworld")
	a.npcCancels = make(map[uint64]context.CancelFunc)
	return nil
}

func (a *testCombatActor) PreStop() {
	for id, cancel := range a.npcCancels {
		cancel()
		delete(a.npcCancels, id)
	}
}

func (a *testCombatActor) notifyNPC(npcID uint64, hp, maxHP int32, dead bool) {
	if ref, err := a.System().ClusterRef(common.NPCKind, strconv.FormatUint(npcID, 10)); err == nil {
		ref.Tell(&pbi.NPCSync{Uid: npcID, Hp: hp, MaxHp: maxHP, Dead: dead})
	}
}

func (a *testCombatActor) Receive(ctx grain.Context) {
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
	case *pbi.CombatSelectTarget:
		if err := a.eng.SelectTarget(world.ID{Number: msg.Uid}, world.ID{Number: msg.TargetId, NPC: msg.Npc}); err != nil {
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
		if err := a.eng.Respawn(targetID, combat.MonsterSpawnPos(msg.NpcId)); err == nil {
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
		uid := world.ID{Number: msg.Uid, NPC: msg.Npc}
		hp, maxHP, dead, ok := a.eng.UnitStatus(uid)
		ctx.Reply(&pbi.CombatUnitStatusReply{Ok: ok, Hp: hp, MaxHp: maxHP, Dead: dead, InCombat: a.eng.IsInCombat(uid)})
	case *pbi.CombatSyncLoadout:
		uid := world.ID{Number: msg.Uid}
		loadout := combat.WeaponLoadout{
			ActiveSlot: msg.ActiveSlot,
		}
		if msg.Primary != nil {
			loadout.Primary = combat.LoadoutSlot{
				MartialID:      msg.Primary.MartialId,
				WeaponModel:    msg.Primary.WeaponModel,
				SkillIDs:       append([]uint32(nil), msg.Primary.SkillIds...),
				EffectIDs:      append([]string(nil), msg.Primary.EffectIds...),
				SwitchSkillID:  msg.Primary.SwitchSkillId,
				SwitchCooldown: time.Duration(msg.Primary.SwitchCooldownMs) * time.Millisecond,
			}
		}
		if msg.Secondary != nil {
			loadout.Secondary = combat.LoadoutSlot{
				MartialID:      msg.Secondary.MartialId,
				WeaponModel:    msg.Secondary.WeaponModel,
				SkillIDs:       append([]uint32(nil), msg.Secondary.SkillIds...),
				EffectIDs:      append([]string(nil), msg.Secondary.EffectIds...),
				SwitchSkillID:  msg.Secondary.SwitchSkillId,
				SwitchCooldown: time.Duration(msg.Secondary.SwitchCooldownMs) * time.Millisecond,
			}
		}
		if err := a.eng.SyncUnitLoadout(uid, loadout, time.Now().UTC()); err != nil {
			if ctx.Sender() != nil {
				ctx.Reply(&pbi.CombatOpReply{Ok: false, Msg: err.Error()})
			}
			return
		}
		if ctx.Sender() != nil {
			ctx.Reply(&pbi.CombatOpReply{Ok: true})
		}
	case *pbi.CombatSwitchWeaponReq:
		out, err := a.eng.SwitchWeapon(world.ID{Number: msg.Uid}, msg.TargetSlot, float64(msg.AimYaw), time.Now().UTC())
		if err != nil {
			ctx.Reply(&pbi.CombatSwitchWeaponReply{Ok: false, Msg: err.Error()})
			return
		}
		ctx.Reply(&pbi.CombatSwitchWeaponReply{
			Ok: true,
			Result: &ret.SwitchWeapon_Reply{
				ActiveSlot:           out.ActiveSlot,
				ActiveMartialId:      out.ActiveMartialID,
				WeaponModel:          out.WeaponModel,
				SwitchSkillId:        out.SwitchSkillID,
				SwitchSkillTriggered: out.SwitchSkillTriggered,
				CooldownMs:           out.CooldownMs,
			},
		})
	case *pbi.CombatSyncSkillProfile:
		uid := world.ID{Number: msg.Uid}
		longCDs := make(map[uint32]time.Time, len(msg.LongCooldownReadyAtMs))
		for sid, tsMs := range msg.LongCooldownReadyAtMs {
			if tsMs > 0 {
				longCDs[sid] = time.UnixMilli(tsMs).UTC()
			}
		}
		if err := a.eng.SyncUnitSkillProfile(uid, msg.LearnedSkillIds, msg.TalentEffectIds, longCDs, time.Now().UTC()); err != nil {
			if ctx.Sender() != nil {
				ctx.Reply(&pbi.CombatOpReply{Ok: false, Msg: err.Error()})
			}
			return
		}
		if ctx.Sender() != nil {
			ctx.Reply(&pbi.CombatOpReply{Ok: true})
		}
	case *pbi.CombatApplyEffectByID:
		res, err := a.eng.ApplyConsumableEffectByID(
			world.ID{Number: msg.Uid},
			msg.EffectId,
			time.Now().UTC(),
		)
		if err != nil {
			ctx.Reply(&pbi.CombatApplyEffectReply{Ok: false, Msg: err.Error()})
			return
		}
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
			ctx.Reply(&pbi.InstanceSwitchReply{Ok: false, Msg: "instance creation failed"})
			return
		}
		if err = a.instances.SwitchInstance(worldID, world.ID{Number: msg.Uid}, msg.FromSceneId, target.SceneID, world.Point{}); err != nil {
			ctx.Reply(&pbi.InstanceSwitchReply{Ok: false, Msg: err.Error()})
			return
		}
		ctx.Reply(&pbi.InstanceSwitchReply{Ok: true, WorldId: target.WorldID, MapId: target.MapID, SceneId: target.SceneID})
	}
}

func startCombatTestHub(t *testing.T, respawnDelay time.Duration) (*GameplayHub, *grain.System, *sync.Mutex, *[]npcSyncEvent) {
	t.Helper()
	var mu sync.Mutex
	var events []npcSyncEvent
	sys := testkit.StartGrainSystem(t, "",
		grain.WithKind(common.CombatKind, func() grain.Actor {
			return &testCombatActor{respawnDelay: respawnDelay}
		}),
		grain.WithKind(common.WorldScopedKind(common.DefaultWorldID, common.CombatKind), func() grain.Actor {
			return &testCombatActor{respawnDelay: respawnDelay}
		}),
		grain.WithKind(common.NPCKind, func() grain.Actor {
			return &recordingNPCActor{mu: &mu, events: &events}
		}),
	)
	hub := newTestGameplayHub()
	hub.AttachSystem(sys)
	return hub, sys, &mu, &events
}

func waitCombatUnitRegistered(t *testing.T, sys *grain.System, uid uint64, npc bool) {
	t.Helper()
	ref, err := sys.ClusterRef(common.CombatKind, combatActorName)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		st, err := grain.Ask[*pbi.CombatUnitStatusReply](ctx, ref, &pbi.CombatUnitStatusReq{Uid: uid, Npc: npc})
		cancel()
		if err == nil && st != nil && st.Ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for combat unit uid=%d npc=%v", uid, npc)
}

func TestGameplayHubEndToEndMailEquipCombatQuestProgressionAndInstance(t *testing.T) {
	hub, sys, _, _ := startCombatTestHub(t, 3*time.Second)
	p := newBoundTestPlayerWithHub(hub, 5001, "Hero", 1, false)
	hub.RegisterPlayerCombat(p, true)
	waitCombatUnitRegistered(t, sys, 5001, false)

	ctx := context.Background()
	call := func(rpcID ret.Rpc_Id, req proto.Message, out proto.Message) *ret.ReplyPack {
		var data []byte
		if req != nil {
			data, _ = proto.Marshal(req)
		}
		rep := hub.HandleRPC(ctx, p, "s1", &ret.ReqPack{Sn: 1, RpcId: int32(rpcID), Data: data}, nil)
		if rep.Code == 0 && out != nil && len(rep.Data) > 0 {
			if err := proto.Unmarshal(rep.Data, out); err != nil {
				t.Fatal(err)
			}
		}
		return rep
	}

	// 1. Welcome mail auto-delivered -> list headers -> claim all -> gold increases by 100
	var headers ret.ListMailHeaders_Reply
	if rep := call(ret.Rpc_ListMailHeaders, &ret.ListMailHeaders_Request{}, &headers); rep.Code != 0 || headers.Total != 1 || headers.UnclaimedCount != 1 {
		t.Fatalf("list headers failed: rep=%+v hdrs=%+v", rep, &headers)
	}
	var claimAll ret.ClaimAllMails_Reply
	if rep := call(ret.Rpc_ClaimAllMails, &ret.ClaimAllMails_Request{}, &claimAll); rep.Code != 0 || claimAll.TotalGold != 100 {
		t.Fatalf("claim all failed: rep=%+v out=%+v", rep, &claimAll)
	}

	// 2. Get inventory & equip starter sword -> boosts attack & unlocks first_equip achievement!
	var invOut ret.GetInventory_Reply
	if rep := call(ret.Rpc_GetInventory, &ret.GetInventory_Request{}, &invOut); rep.Code != 0 || len(invOut.Bag) < 3 {
		t.Fatalf("get inventory failed: %+v %+v", rep, &invOut)
	}
	var swordUID int64
	for _, it := range invOut.Bag {
		if it.TemplateId == iface.TplIronSword {
			swordUID = it.Uid
			break
		}
	}
	if swordUID <= 0 {
		t.Fatalf("expected positive 63-bit starter sword UID in bag: %+v", invOut.Bag)
	}
	var eqOut ret.EquipItem_Reply
	if rep := call(ret.Rpc_EquipItem, &ret.EquipItem_Request{ItemUid: swordUID}, &eqOut); rep.Code != 0 || eqOut.WeaponModel != 2 || eqOut.Attack != 80 {
		t.Fatalf("equip sword failed: %+v %+v", rep, &eqOut)
	}

	// 3. Accept quest, move into wild outside safe zone near NPC #1, cast Slash through real World CombatActor!
	npc1Spawn := combat.MonsterSpawnPos(1)
	hub.SyncMovement("", 5001, &ret.Move_Reply{X: npc1Spawn.X - 100, Y: npc1Spawn.Y, NonCombat: false})
	waitCombatUnitRegistered(t, sys, 5001, false)
	var accQ ret.AcceptQuest_Reply
	if rep := call(ret.Rpc_AcceptQuest, &ret.AcceptQuest_Request{QuestId: "q_frontier_hunt"}, &accQ); rep.Code != 0 || !accQ.Quest.Accepted {
		t.Fatalf("accept quest failed: %+v", rep)
	}
	if rep := call(ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 1, Npc: true}, nil); rep.Code != 0 {
		t.Fatalf("select target failed: %+v", rep)
	}
	var c1 ret.CastSkill_Reply
	if rep := call(ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "cast-1"}, &c1); rep.Code != 0 || c1.Damage <= 0 {
		t.Fatalf("cast 1 failed: %+v %+v", rep, &c1)
	}

	// 4. Mount toggle boosts speed and dismount restores it
	var mOn ret.ToggleMount_Reply
	if rep := call(ret.Rpc_ToggleMount, &ret.ToggleMount_Request{MountId: 1}, &mOn); rep.Code != 0 || mOn.ActiveMount != 1 || mOn.SpeedCm != 900 {
		t.Fatalf("mount failed: %+v %+v", rep, &mOn)
	}
	var mOff ret.ToggleMount_Reply
	if rep := call(ret.Rpc_ToggleMount, &ret.ToggleMount_Request{MountId: 0}, &mOff); rep.Code != 0 || mOff.ActiveMount != 0 || mOff.SpeedCm != 600 {
		t.Fatalf("dismount failed: %+v %+v", rep, &mOff)
	}

	// 5. Switch into isolated Crypt dungeon instance via World CombatActor
	var sw ret.SwitchInstance_Reply
	if rep := call(ret.Rpc_SwitchInstance, &ret.SwitchInstance_Request{MapId: "crypt"}, &sw); rep.Code != 0 || sw.MapId != "crypt" || sw.SceneId == "" {
		t.Fatalf("switch instance failed: %+v %+v", rep, &sw)
	}

	// 6. Progression reflects starter gold (200) + welcome mail (100) + first_equip achievement (100) = 400 gold!
	var prog ret.GetProgression_Reply
	if rep := call(ret.Rpc_GetProgression, &ret.GetProgression_Request{}, &prog); rep.Code != 0 || prog.Gold != 400 {
		t.Fatalf("unexpected progression: %+v %+v", rep, &prog)
	}
}

func TestGameplayHubFactionPvPSafeZoneAndQuestGreatswordLoop(t *testing.T) {
	hub, sys, _, _ := startCombatTestHub(t, 3*time.Second)
	ctx := context.Background()

	store := NewMemoryCharacterStore()
	c1, err := store.CreateWithFaction(ctx, 10, "s1", "DawnKnight", "req-f1", 1)
	if err != nil || c1.GetBase().GetFaction() != 1 {
		t.Fatalf("dawn char create failed: c=%+v err=%v", c1, err)
	}
	c2, err := store.CreateWithFaction(ctx, 11, "s1", "EmberRogue", "req-f2", 2)
	if err != nil || c2.GetBase().GetFaction() != 2 {
		t.Fatalf("ember char create failed: c=%+v err=%v", c2, err)
	}

	p1 := newBoundTestPlayerWithHub(hub, 6001, c1.GetBase().GetName(), c1.GetBase().GetFaction(), false)
	p2 := newBoundTestPlayerWithHub(hub, 6002, c2.GetBase().GetName(), c2.GetBase().GetFaction(), false)
	hub.RegisterPlayerCombat(p1, true)
	hub.RegisterPlayerCombat(p2, true)
	waitCombatUnitRegistered(t, sys, 6001, false)
	waitCombatUnitRegistered(t, sys, 6002, false)
	players := map[int64]*Player{6001: p1, 6002: p2}

	callAs := func(charID int64, rpcID ret.Rpc_Id, req proto.Message, out proto.Message) *ret.ReplyPack {
		var data []byte
		if req != nil {
			data, _ = proto.Marshal(req)
		}
		rep := hub.HandleRPC(ctx, players[charID], "s1", &ret.ReqPack{Sn: 1, RpcId: int32(rpcID), Data: data}, nil)
		if rep.Code == 0 && out != nil && len(rep.Data) > 0 {
			if err := proto.Unmarshal(rep.Data, out); err != nil {
				t.Fatal(err)
			}
		}
		return rep
	}

	// Safe zone blocks Dawn vs Ember PvP and also blocks PvE attacks from safe zone
	hub.SyncMovement("", 6001, &ret.Move_Reply{X: 0, Y: 0, NonCombat: true})
	hub.SyncMovement("", 6002, &ret.Move_Reply{X: 120, Y: 0, NonCombat: true})
	if rep := callAs(6001, ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 6002, Npc: false}, nil); rep.Code != 0 {
		t.Fatalf("select ember target failed: %+v", rep)
	}
	if rep := callAs(6001, ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "pvp-safe"}, nil); rep.Code == 0 {
		t.Fatalf("expected safe zone PvP rejection, got code 0")
	}

	// Field outside ±3200cm safe zone allows Dawn vs Ember PvP
	hub.SyncMovement("", 6001, &ret.Move_Reply{X: 3800, Y: 0, NonCombat: false})
	hub.SyncMovement("", 6002, &ret.Move_Reply{X: 3950, Y: 0, NonCombat: false})
	// Barrier Ask ensures async position updates are processed by CombatActor before CastSkill.
	waitCombatUnitRegistered(t, sys, 6002, false)
	var pvpOut ret.CastSkill_Reply
	if rep := callAs(6001, ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "pvp-field"}, &pvpOut); rep.Code != 0 || pvpOut.Damage <= 0 || pvpOut.TargetMaxHp != 1000 {
		t.Fatalf("expected field PvP hit, got rep=%+v out=%+v", rep, &pvpOut)
	}

	// Self-cast BattleCry (skill 2) and Mend (skill 3) work out-of-the-box
	var cryOut ret.CastSkill_Reply
	if rep := callAs(6001, ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 2, CastId: "cry-1"}, &cryOut); rep.Code != 0 || !cryOut.BuffApplied {
		t.Fatalf("battlecry failed: rep=%+v out=%+v", rep, &cryOut)
	}
	var mendOut ret.CastSkill_Reply
	if rep := callAs(6002, ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 3, CastId: "mend-1"}, &mendOut); rep.Code != 0 || mendOut.Healed <= 0 {
		t.Fatalf("mend failed after PvP damage: rep=%+v out=%+v", rep, &mendOut)
	}
}

func TestNPCDeathDisappearRespawnDelayAndMultiPlayerHPSync(t *testing.T) {
	hub, sys, mu, events := startCombatTestHub(t, 120*time.Millisecond)
	ctx := context.Background()

	p1 := newBoundTestPlayerWithHub(hub, 7001, "Hunter", 1, false)
	p2 := newBoundTestPlayerWithHub(hub, 7002, "Ally", 1, false)
	hub.RegisterPlayerCombat(p1, true)
	hub.RegisterPlayerCombat(p2, true)
	waitCombatUnitRegistered(t, sys, 7001, false)
	waitCombatUnitRegistered(t, sys, 7002, false)

	call := func(p *Player, rpcID ret.Rpc_Id, req proto.Message, out proto.Message) *ret.ReplyPack {
		var data []byte
		if req != nil {
			data, _ = proto.Marshal(req)
		}
		rep := hub.HandleRPC(ctx, p, "s1", &ret.ReqPack{Sn: 1, RpcId: int32(rpcID), Data: data}, nil)
		if rep.Code == 0 && out != nil && len(rep.Data) > 0 {
			if err := proto.Unmarshal(rep.Data, out); err != nil {
				t.Fatal(err)
			}
		}
		return rep
	}

	npc1Spawn := combat.MonsterSpawnPos(1)
	hub.SyncMovement("", 7001, &ret.Move_Reply{X: npc1Spawn.X - 100, Y: npc1Spawn.Y, NonCombat: false})
	hub.SyncMovement("", 7002, &ret.Move_Reply{X: npc1Spawn.X + 100, Y: npc1Spawn.Y, NonCombat: false})
	waitCombatUnitRegistered(t, sys, 7002, false)

	if rep := call(p1, ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 1, Npc: true}, nil); rep.Code != 0 {
		t.Fatalf("select npc failed: %+v", rep)
	}

	// Hit 1: deals 120 + 50 - 5 = 165 dmg -> NPC HP drops from 240 to 75 and broadcasts NPCSync to World NPCKind!
	var r1 ret.CastSkill_Reply
	if rep := call(p1, ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "h1"}, &r1); rep.Code != 0 || r1.TargetDead || r1.TargetHp != 75 {
		t.Fatalf("expected non-lethal hit to 75 HP, got rep=%+v r1=%+v", rep, &r1)
	}
	waitEvent := func(want npcSyncEvent) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			for _, ev := range *events {
				if ev == want {
					mu.Unlock()
					return
				}
			}
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		got := append([]npcSyncEvent(nil), (*events)...)
		mu.Unlock()
		t.Fatalf("timed out waiting for NPCSync %+v; got %+v", want, got)
	}
	waitEvent(npcSyncEvent{id: 1, hp: 75, maxHP: 240, dead: false})

	// Second player attacks wounded NPC -> lethal kill -> CombatActor notifies dead=true and schedules ScheduleOnce respawn!
	if rep := call(p2, ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 1, Npc: true}, nil); rep.Code != 0 {
		t.Fatalf("p2 select npc failed: %+v", rep)
	}
	var r2 ret.CastSkill_Reply
	if rep := call(p2, ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "h2"}, &r2); rep.Code != 0 || !r2.TargetDead || r2.TargetHp != 0 {
		t.Fatalf("expected lethal kill by second player, got rep=%+v r2=%+v", rep, &r2)
	}
	waitEvent(npcSyncEvent{id: 1, hp: 0, maxHP: 240, dead: true})

	// After ScheduleOnce respawn delay (120ms), World CombatActor revives NPC to full HP and notifies NPCKind!
	waitEvent(npcSyncEvent{id: 1, hp: 240, maxHP: 240, dead: false})
	cRef, _ := sys.ClusterRef(common.CombatKind, combatActorName)
	st, err := grain.Ask[*pbi.CombatUnitStatusReply](ctx, cRef, &pbi.CombatUnitStatusReq{Uid: 1, Npc: true})
	if err != nil || !st.Ok || st.Dead || st.Hp != st.MaxHp {
		t.Fatalf("expected respawned full HP NPC, got st=%+v err=%v", st, err)
	}
}

func TestMountedAttackBlockedAndRespawnTeleportsToSafeZone(t *testing.T) {
	hub, sys, _, _ := startCombatTestHub(t, 3*time.Second)
	ctx := context.Background()

	var teleported bool
	var tpX, tpY int32
	hub.SetPlayerTeleporter(func(_ context.Context, _ string, _ identity.CharacterID, x, y int32, _ *pbi.AttrSnapshot) (*ret.Move_Reply, error) {
		teleported = true
		tpX, tpY = x, y
		return &ret.Move_Reply{X: x, Y: y, NonCombat: true}, nil
	})

	p := newBoundTestPlayerWithHub(hub, 8001, "Rider", 1, false)
	hub.RegisterPlayerCombat(p, true)
	waitCombatUnitRegistered(t, sys, 8001, false)

	call := func(rpcID ret.Rpc_Id, req proto.Message, out proto.Message) *ret.ReplyPack {
		var data []byte
		if req != nil {
			data, _ = proto.Marshal(req)
		}
		rep := hub.HandleRPC(ctx, p, "s1", &ret.ReqPack{Sn: 1, RpcId: int32(rpcID), Data: data}, nil)
		if rep.Code == 0 && out != nil && len(rep.Data) > 0 {
			if err := proto.Unmarshal(rep.Data, out); err != nil {
				t.Fatal(err)
			}
		}
		return rep
	}

	// 1. Mount Frontier Steed -> offensive Slash MUST be rejected while mounted!
	if rep := call(ret.Rpc_ToggleMount, &ret.ToggleMount_Request{MountId: 1}, nil); rep.Code != 0 {
		t.Fatalf("mount failed: %+v", rep)
	}
	if rep := call(ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 1, Npc: true}, nil); rep.Code != 0 {
		t.Fatalf("select target failed: %+v", rep)
	}
	if rep := call(ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "mounted-hit"}, nil); rep.Code != 409 || rep.Msg != "cannot attack while mounted" {
		t.Fatalf("expected mounted attack rejection, got %+v", rep)
	}

	// 2. Dismount & step outside safe zone -> Slash succeeds
	npc1Spawn := combat.MonsterSpawnPos(1)
	hub.SyncMovement("", 8001, &ret.Move_Reply{X: npc1Spawn.X - 100, Y: npc1Spawn.Y, NonCombat: false})
	waitCombatUnitRegistered(t, sys, 8001, false)
	if rep := call(ret.Rpc_ToggleMount, &ret.ToggleMount_Request{MountId: 0}, nil); rep.Code != 0 {
		t.Fatalf("dismount failed: %+v", rep)
	}
	var hitOut ret.CastSkill_Reply
	if rep := call(ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "dismounted-hit"}, &hitOut); rep.Code != 0 || hitOut.Damage <= 0 {
		t.Fatalf("expected dismounted attack hit, got rep=%+v out=%+v", rep, &hitOut)
	}

	// 3. Register lethal boss NPC in World CombatActor, get killed by counter-attack, then Respawn teleports to (0,0)!
	hub.SyncMovement("", 8001, &ret.Move_Reply{X: 4000, Y: 4000, NonCombat: false})
	cRef, _ := sys.ClusterRef(common.CombatKind, combatActorName)
	cRef.Tell(&pbi.CombatUpsertUnit{Uid: 99, Npc: true, X: 4100, Y: 4000, MaxHp: 5000, Attack: 5000, Defense: 0, Faction: 3})
	waitCombatUnitRegistered(t, sys, 99, true)
	if rep := call(ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 99, Npc: true}, nil); rep.Code != 0 {
		t.Fatalf("select boss failed: %+v", rep)
	}
	// Wait past Slash 1.5s cooldown so we cast a fresh lethal counter-attack through real CombatActor.
	time.Sleep(1600 * time.Millisecond)
	var fatalOut ret.CastSkill_Reply
	if rep := call(ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "fatal-counter"}, &fatalOut); rep.Code != 0 || !fatalOut.CasterDead {
		t.Fatalf("expected caster killed by boss counter, rep=%+v out=%+v", rep, &fatalOut)
	}
	var respOut ret.Respawn_Reply
	if rep := call(ret.Rpc_Respawn, &ret.Respawn_Request{}, &respOut); rep.Code != 0 || !teleported || tpX != 0 || tpY != 0 || respOut.X != 0 || respOut.Y != 0 || respOut.Hp != respOut.MaxHp {
		t.Fatalf("expected safe-zone teleport respawn to (0,0), rep=%+v out=%+v tp=(%v,%d,%d)", rep, &respOut, teleported, tpX, tpY)
	}
}
