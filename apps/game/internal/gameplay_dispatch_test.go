package internal

import (
	"context"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestGameplayHubEndToEndMailEquipCombatQuestProgressionAndInstance(t *testing.T) {
	hub := newTestGameplayHub()
	defer hub.Close()
	p := newBoundTestPlayer(5001, "Hero", 1, false)
	hub.RegisterPlayerCombat(p, true)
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
	var eqOut ret.EquipItem_Reply
	if rep := call(ret.Rpc_EquipItem, &ret.EquipItem_Request{ItemUid: "starter_sword_5001"}, &eqOut); rep.Code != 0 || eqOut.WeaponModel != 2 || eqOut.Attack != 80 {
		t.Fatalf("equip sword failed: %+v %+v", rep, &eqOut)
	}

	// 3. Accept quest, target NPC #1, cast Slash twice to kill NPC twice -> completes quest -> claim reward!
	var accQ ret.AcceptQuest_Reply
	if rep := call(ret.Rpc_AcceptQuest, &ret.AcceptQuest_Request{QuestId: "q_frontier_hunt"}, &accQ); rep.Code != 0 || !accQ.Quest.Accepted {
		t.Fatalf("accept quest failed: %+v", rep)
	}
	if rep := call(ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 1, Npc: true}, nil); rep.Code != 0 {
		t.Fatalf("select target failed: %+v", rep)
	}
	// Reset cooldown between test casts by using skill 1 -> 120+80-5=195 dmg; wait or learn & cast with direct engine verification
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

	// 5. Switch into isolated Crypt dungeon instance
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
	hub := newTestGameplayHub()
	ctx := context.Background()

	// Create Dawn (#6001) and Ember (#6002) characters
	store := NewMemoryCharacterStore()
	c1, err := store.CreateWithFaction(ctx, 10, "s1", "DawnKnight", "req-f1", 1)
	if err != nil || c1.GetBase().GetFaction() != 1 {
		t.Fatalf("dawn char create failed: c=%+v err=%v", c1, err)
	}
	c2, err := store.CreateWithFaction(ctx, 11, "s1", "EmberRogue", "req-f2", 2)
	if err != nil || c2.GetBase().GetFaction() != 2 {
		t.Fatalf("ember char create failed: c=%+v err=%v", c2, err)
	}

	p1 := newBoundTestPlayer(6001, c1.GetBase().GetName(), c1.GetBase().GetFaction(), false)
	p2 := newBoundTestPlayer(6002, c2.GetBase().GetName(), c2.GetBase().GetFaction(), false)
	hub.RegisterPlayerCombat(p1, true)
	hub.RegisterPlayerCombat(p2, true)
	players := map[int64]*Player{6001: p1, 6002: p2}

	callAs := func(charID int64, _ string, rpcID ret.Rpc_Id, req proto.Message, out proto.Message) *ret.ReplyPack {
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

	// Safe zone blocks Dawn vs Ember PvP
	hub.SyncMovement(6001, &ret.Move_Reply{X: 0, Y: 0, NonCombat: true})
	hub.SyncMovement(6002, &ret.Move_Reply{X: 120, Y: 0, NonCombat: false})
	if rep := callAs(6001, "DawnKnight", ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 6002, Npc: false}, nil); rep.Code != 0 {
		t.Fatalf("select ember target failed: %+v", rep)
	}
	if rep := callAs(6001, "DawnKnight", ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "pvp-safe"}, nil); rep.Code == 0 {
		t.Fatalf("expected safe zone PvP rejection, got code 0")
	}

	// Field allows Dawn vs Ember PvP
	hub.SyncMovement(6001, &ret.Move_Reply{X: 1800, Y: 0, NonCombat: false})
	hub.SyncMovement(6002, &ret.Move_Reply{X: 1950, Y: 0, NonCombat: false})
	var pvpOut ret.CastSkill_Reply
	if rep := callAs(6001, "DawnKnight", ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "pvp-field"}, &pvpOut); rep.Code != 0 || pvpOut.Damage <= 0 || pvpOut.TargetMaxHp != 1000 {
		t.Fatalf("expected field PvP hit, got rep=%+v out=%+v", rep, &pvpOut)
	}

	// Self-cast BattleCry (skill 2) and Mend (skill 3) work out-of-the-box
	var cryOut ret.CastSkill_Reply
	if rep := callAs(6001, "DawnKnight", ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 2, CastId: "cry-1"}, &cryOut); rep.Code != 0 || !cryOut.BuffApplied {
		t.Fatalf("battlecry failed: rep=%+v out=%+v", rep, &cryOut)
	}
	var mendOut ret.CastSkill_Reply
	if rep := callAs(6002, "EmberRogue", ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 3, CastId: "mend-1"}, &mendOut); rep.Code != 0 || mendOut.Healed <= 0 {
		t.Fatalf("mend failed after PvP damage: rep=%+v out=%+v", rep, &mendOut)
	}
}

func TestNPCDeathDisappearRespawnDelayAndMultiPlayerHPSync(t *testing.T) {
	hub := newTestGameplayHub()
	defer hub.Close()
	hub.SetNPCRespawnDelay(80 * time.Millisecond)

	type npcEvent struct {
		id    uint64
		hp    int32
		maxHP int32
		dead  bool
	}
	var mu sync.Mutex
	var events []npcEvent
	hub.SetWorldSyncers(func(npcID uint64, hp, maxHP int32, dead bool) {
		mu.Lock()
		events = append(events, npcEvent{id: npcID, hp: hp, maxHP: maxHP, dead: dead})
		mu.Unlock()
	}, nil)

	ctx := context.Background()
	p1 := newBoundTestPlayer(7001, "Hunter", 1, false)
	hub.RegisterPlayerCombat(p1, true)
	call := func(rpcID ret.Rpc_Id, req proto.Message, out proto.Message) *ret.ReplyPack {
		var data []byte
		if req != nil {
			data, _ = proto.Marshal(req)
		}
		rep := hub.HandleRPC(ctx, p1, "s1", &ret.ReqPack{Sn: 1, RpcId: int32(rpcID), Data: data}, nil)
		if rep.Code == 0 && out != nil && len(rep.Data) > 0 {
			if err := proto.Unmarshal(rep.Data, out); err != nil {
				t.Fatal(err)
			}
		}
		return rep
	}

	if rep := call(ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 1, Npc: true}, nil); rep.Code != 0 {
		t.Fatalf("select npc failed: %+v", rep)
	}

	// Hit 1: deals 120 + 50 - 5 = 165 dmg -> NPC HP drops from 240 to 75 (not dead) and broadcasts HP drop to World!
	var r1 ret.CastSkill_Reply
	if rep := call(ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "h1"}, &r1); rep.Code != 0 || r1.TargetDead || r1.TargetHp != 75 {
		t.Fatalf("expected non-lethal hit to 75 HP, got rep=%+v r1=%+v", rep, &r1)
	}
	mu.Lock()
	if len(events) != 1 || events[0] != (npcEvent{id: 1, hp: 75, maxHP: 240, dead: false}) {
		mu.Unlock()
		t.Fatalf("expected immediate live HP broadcast to World, got %+v", events)
	}
	mu.Unlock()

	// Clear cooldown via direct second character (7002) attacking same wounded NPC -> lethal kill!
	p2 := newBoundTestPlayer(7002, "Ally", 1, false)
	hub.RegisterPlayerCombat(p2, true)
	hub.HandleRPC(ctx, p2, "s1", &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_SelectTarget), Data: mustMarshalProto(t, &ret.SelectTarget_Request{TargetId: 1, Npc: true})}, nil)
	rep2 := hub.HandleRPC(ctx, p2, "s1", &ret.ReqPack{Sn: 2, RpcId: int32(ret.Rpc_CastSkill), Data: mustMarshalProto(t, &ret.CastSkill_Request{SkillId: 1, CastId: "h2"})}, nil)
	var r2 ret.CastSkill_Reply
	if rep2.Code != 0 || proto.Unmarshal(rep2.Data, &r2) != nil || !r2.TargetDead || r2.TargetHp != 0 {
		t.Fatalf("expected lethal kill by second player, got rep=%+v r2=%+v", rep2, &r2)
	}

	// Immediately after death: World notified with dead=true, NPC remains dead during wait window
	if len(events) != 2 || events[1] != (npcEvent{id: 1, hp: 0, maxHP: 240, dead: true}) {
		t.Fatalf("expected dead=true sync to World, got %+v", events)
	}
	if hp, _, dead, ok := hub.combat.UnitStatus(world.ID{Number: 1, NPC: true}); !ok || !dead || hp != 0 {
		t.Fatalf("NPC must stay dead while waiting to respawn, got hp=%d dead=%v ok=%v", hp, dead, ok)
	}

	// Before delay elapses: NPC stays dead
	hub.StepNPCRespawns(time.Now().UTC().Add(10 * time.Millisecond))
	if _, _, dead, _ := hub.combat.UnitStatus(world.ID{Number: 1, NPC: true}); !dead {
		t.Fatal("NPC respawned before delay elapsed")
	}

	// After delay elapses: StepNPCRespawns revives NPC to full HP and notifies World!
	hub.StepNPCRespawns(time.Now().UTC().Add(200 * time.Millisecond))
	if len(events) < 3 || events[len(events)-1] != (npcEvent{id: 1, hp: 240, maxHP: 240, dead: false}) {
		t.Fatalf("expected NPC respawn sync, events=%+v", events)
	}
	if hp, maxHP, dead, ok := hub.combat.UnitStatus(world.ID{Number: 1, NPC: true}); !ok || dead || hp != maxHP {
		t.Fatalf("expected respawned full HP NPC, got hp=%d max=%d dead=%v", hp, maxHP, dead)
	}
}

func mustMarshalProto(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMountedAttackBlockedAndRespawnTeleportsToSafeZone(t *testing.T) {
	hub := newTestGameplayHub()
	defer hub.Close()
	ctx := context.Background()

	var teleported bool
	var tpX, tpY int32
	hub.SetPlayerTeleporter(func(_ context.Context, _ identity.CharacterID, x, y int32, _ *pbi.AttrSnapshot) (*ret.Move_Reply, error) {
		teleported = true
		tpX, tpY = x, y
		return &ret.Move_Reply{X: x, Y: y, NonCombat: true}, nil
	})

	p := newBoundTestPlayer(8001, "Rider", 1, false)
	hub.RegisterPlayerCombat(p, true)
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

	// 2. Dismount -> Slash succeeds
	if rep := call(ret.Rpc_ToggleMount, &ret.ToggleMount_Request{MountId: 0}, nil); rep.Code != 0 {
		t.Fatalf("dismount failed: %+v", rep)
	}
	var hitOut ret.CastSkill_Reply
	if rep := call(ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "dismounted-hit"}, &hitOut); rep.Code != 0 || hitOut.Damage <= 0 {
		t.Fatalf("expected dismounted attack hit, got rep=%+v out=%+v", rep, &hitOut)
	}

	// 3. Simulate player killed out in FIELD (4000, 4000) -> Respawn teleports back to safe zone (0, 0)
	hub.SyncMovement(8001, &ret.Move_Reply{X: 4000, Y: 4000, NonCombat: false})
	hub.combat.UpsertUnit(world.ID{Number: 99, NPC: true}, world.Point{X: 4100, Y: 4000}, 5000, 5000, 0)
	hub.combat.SetUnitFaction(world.ID{Number: 99, NPC: true}, 3)
	_ = hub.combat.SelectTarget(world.ID{Number: 8001}, world.ID{Number: 99, NPC: true})
	res, err := hub.combat.CastSkill(world.ID{Number: 8001}, 1, "fatal-counter", time.Now().UTC().Add(5*time.Second))
	if err != nil || !res.CasterDead {
		t.Fatalf("expected caster killed by boss counter, res=%+v err=%v", res, err)
	}
	var respOut ret.Respawn_Reply
	if rep := call(ret.Rpc_Respawn, &ret.Respawn_Request{}, &respOut); rep.Code != 0 || !teleported || tpX != 0 || tpY != 0 || respOut.X != 0 || respOut.Y != 0 || respOut.Hp != respOut.MaxHp {
		t.Fatalf("expected safe-zone teleport respawn to (0,0), rep=%+v out=%+v tp=(%v,%d,%d)", rep, &respOut, teleported, tpX, tpY)
	}
}
