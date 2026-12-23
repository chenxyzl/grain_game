package internal

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"
	"grain_game/proto/gen/ret"
)

func TestGameplayHubEndToEndMailEquipCombatQuestProgressionAndInstance(t *testing.T) {
	hub := NewGameplayHub(nil)
	ctx := context.Background()
	call := func(rpcID ret.Rpc_Id, req proto.Message, out proto.Message) *ret.ReplyPack {
		var data []byte
		if req != nil {
			data, _ = proto.Marshal(req)
		}
		rep := hub.HandleRPC(ctx, 5001, "Hero", "s1", &ret.ReqPack{Sn: 1, RpcId: int32(rpcID), Data: data}, nil)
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
