package internal

import (
	"context"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/table"
	"grain_game/proto/gen/ret"
)

func TestCharSkillsModulePersistenceDirtySetAndRPCs(t *testing.T) {
	t.Cleanup(func() {
		table.ResetForTest()
		combat.ResetCatalogForTest()
	})
	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("table.Reload failed: %v", err)
	}

	// 1. 新角色创角自动学会基础技能 1..4，并产生 gsgen 增量脏数据
	hub := NewGameplayHub(nil)
	p := newBoundTestPlayerWithHub(hub, 9601, "SkillHero", 1, false)
	skillMod := giface.GetMust[iface.ISkill](p)
	for _, sid := range []uint32{combat.SkillIDSlash, combat.SkillIDBattleCry, combat.SkillIDMend, combat.SkillIDPyroblast} {
		if !skillMod.HasSkill(sid) || skillMod.SkillLevel(sid) != iface.DefaultSkillLevel {
			t.Fatalf("expected starter skill %d learned at lv1", sid)
		}
	}

	// 2. 通过 GameplayHub RPC 执行 LearnSkill / SetTalents / SaveSkillChain / GetSkillProfile
	ctx := context.Background()
	callRPC := func(rpcID ret.Rpc_Id, req proto.Message, out proto.Message) *ret.ReplyPack {
		t.Helper()
		raw, err := proto.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		rep := hub.HandleRPC(ctx, p, "w1", &ret.ReqPack{Sn: 1, RpcId: int32(rpcID), Data: raw}, nil)
		if out != nil && rep.Code == 0 {
			if err := proto.Unmarshal(rep.Data, out); err != nil {
				t.Fatal(err)
			}
		}
		return rep
	}

	// 学习烈焰冲锋 (1010101) 与 圣光守护光环 (2010001)
	var learnRep ret.LearnSkill_Reply
	if rep := callRPC(ret.Rpc_LearnSkill, &ret.LearnSkill_Request{SkillId: 1010101}, &learnRep); rep.Code != 0 || learnRep.SkillId != 1010101 {
		t.Fatalf("LearnSkill 1010101 failed: %+v", rep)
	}
	if rep := callRPC(ret.Rpc_LearnSkill, &ret.LearnSkill_Request{SkillId: 2010001}, &learnRep); rep.Code != 0 || learnRep.SkillId != 2010001 {
		t.Fatalf("LearnSkill 2010001 failed: %+v", rep)
	}
	// 不存在的技能 ID 必须拒绝
	if rep := callRPC(ret.Rpc_LearnSkill, &ret.LearnSkill_Request{SkillId: 999999}, nil); rep.Code == 0 {
		t.Fatal("expected unknown skill ID to be rejected")
	}

	// 激活天赋：非天赋前缀的普通/光环子效果必须拒绝，防止客户端越权白嫖常驻 Buff；合法天赋 eff_talent_flame_surge 成功激活
	if rep := callRPC(ret.Rpc_SetTalents, &ret.SetTalents_Request{TalentEffectIds: []string{"eff_slash_dmg"}}, nil); rep.Code == 0 {
		t.Fatal("expected non-talent instant effect to be rejected as talent")
	}
	if rep := callRPC(ret.Rpc_SetTalents, &ret.SetTalents_Request{TalentEffectIds: []string{"eff_holy_aura_child"}}, nil); rep.Code == 0 {
		t.Fatal("expected non-talent infinite aura child effect to be rejected as talent")
	}
	var talentRep ret.SetTalents_Reply
	if rep := callRPC(ret.Rpc_SetTalents, &ret.SetTalents_Request{TalentEffectIds: []string{"eff_talent_flame_surge"}}, &talentRep); rep.Code != 0 || len(talentRep.TalentEffectIds) != 1 || talentRep.TalentEffectIds[0] != "eff_talent_flame_surge" {
		t.Fatalf("SetTalents failed: rep=%+v body=%+v", rep, &talentRep)
	}

	// 保存自定义技能链：包含未学技能必须拒绝，已学技能成功保存
	if rep := callRPC(ret.Rpc_SaveSkillChain, &ret.SaveSkillChain_Request{Slot: 1, SkillIds: []uint32{1, 1020102}}, nil); rep.Code == 0 {
		t.Fatal("expected skill chain with unlearned skill to be rejected")
	}
	var chainRep ret.SaveSkillChain_Reply
	if rep := callRPC(ret.Rpc_SaveSkillChain, &ret.SaveSkillChain_Request{Slot: 1, SkillIds: []uint32{1, 1010101, 4}}, &chainRep); rep.Code != 0 || chainRep.Chain == nil || len(chainRep.Chain.SkillIds) != 3 {
		t.Fatalf("SaveSkillChain failed: rep=%+v body=%+v", rep, &chainRep)
	}

	// 记录长冷却并校验 GetSkillProfile 返回完整不可变快照
	futureCD := p.now().Add(2 * time.Minute).UnixMilli()
	skillMod.RecordLongCooldown(1010101, futureCD)
	var profileRep ret.GetSkillProfile_Reply
	if rep := callRPC(ret.Rpc_GetSkillProfile, &ret.GetSkillProfile_Request{}, &profileRep); rep.Code != 0 {
		t.Fatalf("GetSkillProfile failed: %+v", rep)
	}
	// 新角色默认拥有基础技能 1..4 + 无名剑宗默认主心法《无名剑法》技能 1010002，再加新学的 1010101 与 2010001 共 7 个
	if len(profileRep.Learned) != 7 || len(profileRep.TalentEffectIds) != 1 || len(profileRep.Chains) != 1 || profileRep.LongCooldowns[1010101] != futureCD {
		t.Fatalf("unexpected GetSkillProfile reply: %+v", &profileRep)
	}

	// 3. 校验 gsgen 脏路径 $set 与 BSON 持久化重启恢复
	ch := p.Character()
	if !ch.IsDirty() {
		t.Fatal("expected Character dirty after skill mutations")
	}
	delta := bson.M{}
	ch.BuildBson(delta, "")
	if setMap, ok := delta["$set"].(bson.M); !ok || len(setMap) == 0 {
		t.Fatalf("expected non-empty gsgen $set dirty map, got %#v", delta)
	}
	rawBSON, err := bson.Marshal(ch)
	if err != nil {
		t.Fatalf("bson.Marshal Character failed: %v", err)
	}

	// 模拟停服重启后从 BSON 加载新 PlayerActor
	var restored model.Character
	if err := bson.Unmarshal(rawBSON, &restored); err != nil {
		t.Fatalf("bson.Unmarshal Character failed: %v", err)
	}
	restored.CleanDirty()
	p2 := NewPlayer()
	cache2 := NewCharacterCache(nil, 8601, 9601)
	cache2.Bind(&restored)
	p2.BindCharacter(cache2)
	if restored.IsDirty() {
		t.Fatal("read-only BindCharacter must leave restored Character clean")
	}
	snap2 := giface.GetMust[iface.ISkill](p2).ProfileSnapshot(p2.now().UnixMilli())
	if snap2.Learned[1010101] != 1 {
		t.Fatalf("expected restored learned skill 1010101 lv1, got %+v", snap2.Learned)
	}
	if len(snap2.Talents) != 1 || snap2.Talents[0] != "eff_talent_flame_surge" {
		t.Fatalf("expected restored talent eff_talent_flame_surge, got %+v", snap2.Talents)
	}
	if len(snap2.Chains) != 1 || len(snap2.Chains[0].SkillIDs) != 3 || snap2.Chains[0].SkillIDs[1] != 1010101 {
		t.Fatalf("expected restored skill chain [1,1010101,4], got %+v", snap2.Chains)
	}
	if snap2.LongCooldowns[1010101] != futureCD {
		t.Fatalf("expected restored long cooldown %d, got %d", futureCD, snap2.LongCooldowns[1010101])
	}
}
