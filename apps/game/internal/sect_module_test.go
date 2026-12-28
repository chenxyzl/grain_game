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
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/meshctrl"
	"grain_game/apps/shared/rpcmeta"
	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func callPlayerRPC[Req proto.Message, Rep proto.Message](t *testing.T, hub *GameplayHub, p *Player, rpc int32, req Req, rep Rep) *ret.ReplyPack {
	t.Helper()
	raw, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal %v failed: %v", rpc, err)
	}
	out := hub.HandleRPC(context.Background(), p, common.DefaultWorldID, &ret.ReqPack{
		Sn:    1,
		RpcId: rpc,
		Data:  raw,
	}, nil)
	if out.Code == 0 && len(out.Data) > 0 {
		if err := proto.Unmarshal(out.Data, rep); err != nil {
			t.Fatalf("unmarshal %v reply failed: %v", rpc, err)
		}
	}
	return out
}

// TestM01SectModuleUnitDailyResetAndPersistence 零外部依赖端到端验证 M01 核心闭环：
// 1. 路由元信息：SwitchWeapon (11708) 为 ROUTE_AVATAR，其余 SectService RPC 为 ROUTE_PLAYER；
// 2. 跨门派拜师学习同武器不同心法（《无名剑法》+《九剑心经》）与坦克心法（《镇岳枪诀》）；
// 3. EquipMartials 强规则校验、SetAcupoint 剑三式互斥奇穴与预设方案保存/应用；
// 4. BuildCombatLoadout 与真实 combat.Engine 联动验证切武、奇穴热换、JoinSect 改换门派；
// 5. EventMonsterKilled 驱动门派日常进度 -> ClaimSectDaily 入账金币/声望（拒重领）-> IDailyResettable 跨天清零；
// 6. CharSect gsgen 嵌套脏追踪 BuildBson 与 BSON 重启无损恢复（且读盘不标脏）。
func TestM01SectModuleUnitDailyResetAndPersistence(t *testing.T) {
	t.Cleanup(func() {
		table.ResetForTest()
		combat.ResetCatalogForTest()
	})
	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("table.Reload failed: %v", err)
	}

	// 0. 校验 SectService 路由表声明（SwitchWeapon 必须直连 ROUTE_AVATAR）
	if spec, ok := rpcmeta.Lookup(int32(ret.Rpc_SwitchWeapon)); !ok || spec.Target != ret.RouteTarget_ROUTE_AVATAR {
		t.Fatalf("expected SwitchWeapon routed to ROUTE_AVATAR, got ok=%v spec=%+v", ok, spec)
	}
	if spec, ok := rpcmeta.Lookup(int32(ret.Rpc_SetAcupoint)); !ok || spec.Target != ret.RouteTarget_ROUTE_PLAYER {
		t.Fatalf("expected SetAcupoint routed to ROUTE_PLAYER, got ok=%v spec=%+v", ok, spec)
	}

	hub := newTestGameplayHub()
	p := newBoundTestPlayerWithHub(hub, 66001, "SwordHero", 1, true)
	p.Character().SetServerId(common.DefaultWorldID)

	// 1. GetSectProfile 自动初始化默认门派与主心法
	var prof ret.GetSectProfile_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_GetSectProfile), &ret.GetSectProfile_Request{}, &prof); rep.Code != 0 {
		t.Fatalf("GetSectProfile failed: %d %s", rep.Code, rep.Msg)
	}
	if prof.SectId != iface.DefaultSectID || prof.PrimaryMartialId != iface.DefaultPrimaryMartialID {
		t.Fatalf("unexpected default sect profile: %+v", &prof)
	}

	// 2. 跨门派拜师学习同武器不同心法（九剑心经，同属 sword）与坦克心法（镇岳枪诀，spear）
	var learnJJ ret.LearnMartialFromMaster_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_LearnMartialFromMaster), &ret.LearnMartialFromMaster_Request{MartialId: "ma_jiujian_sword"}, &learnJJ); rep.Code != 0 {
		t.Fatalf("LearnMartialFromMaster ma_jiujian_sword failed: %d %s", rep.Code, rep.Msg)
	}
	if learnJJ.SectId != "sect_jiujian" || learnJJ.WeaponType != "sword" {
		t.Fatalf("unexpected learn reply: %+v", &learnJJ)
	}
	var learnZY ret.LearnMartialFromMaster_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_LearnMartialFromMaster), &ret.LearnMartialFromMaster_Request{MartialId: "ma_zhenyue_spear"}, &learnZY); rep.Code != 0 {
		t.Fatalf("LearnMartialFromMaster ma_zhenyue_spear failed: %d %s", rep.Code, rep.Msg)
	}

	// 3. EquipMartials 校验规则：拒绝非主门派主心法、拒绝主副相同（均返回结构化 117xxx 业务错误码）；允许同武器双心法
	var eqBad ret.EquipMartials_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_EquipMartials), &ret.EquipMartials_Request{
		PrimaryMartialId:   "ma_jiujian_sword",
		SecondaryMartialId: "ma_wuming_sword",
	}, &eqBad); rep.Code != errcode.CodePrimaryMustMatchSect {
		t.Fatalf("expected CodePrimaryMustMatchSect(%d), got code=%d msg=%s", errcode.CodePrimaryMustMatchSect, rep.Code, rep.Msg)
	}
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_EquipMartials), &ret.EquipMartials_Request{
		PrimaryMartialId:   "ma_wuming_sword",
		SecondaryMartialId: "ma_wuming_sword",
	}, &eqBad); rep.Code != errcode.CodeDuplicateDualMartial {
		t.Fatalf("expected CodeDuplicateDualMartial(%d), got code=%d msg=%s", errcode.CodeDuplicateDualMartial, rep.Code, rep.Msg)
	}
	var eqOK ret.EquipMartials_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_EquipMartials), &ret.EquipMartials_Request{
		PrimaryMartialId:   "ma_wuming_sword",
		SecondaryMartialId: "ma_jiujian_sword",
	}, &eqOK); rep.Code != 0 {
		t.Fatalf("EquipMartials same-weapon dual martial failed: %d %s", rep.Code, rep.Msg)
	}

	// 4. 剑三式互斥奇穴 & 预设方案保存/应用
	var setAp ret.SetAcupoint_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_SetAcupoint), &ret.SetAcupoint_Request{
		MartialId:  "ma_wuming_sword",
		Tier:       1,
		AcupointId: "ap_wm_1_2",
	}, &setAp); rep.Code != 0 {
		t.Fatalf("SetAcupoint failed: %d %s", rep.Code, rep.Msg)
	}
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_SetAcupoint), &ret.SetAcupoint_Request{
		MartialId:  "ma_wuming_sword",
		Tier:       2,
		AcupointId: "ap_wm_1_1",
	}, &setAp); rep.Code == 0 {
		t.Fatal("expected mismatched acupoint tier to be rejected")
	}

	var savePr ret.SaveAcupointPreset_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_SaveAcupointPreset), &ret.SaveAcupointPreset_Request{
		PresetName: "PVP爆发",
		MartialId:  "ma_wuming_sword",
	}, &savePr); rep.Code != 0 {
		t.Fatalf("SaveAcupointPreset failed: %d %s", rep.Code, rep.Msg)
	}
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_SetAcupoint), &ret.SetAcupoint_Request{
		MartialId:  "ma_wuming_sword",
		Tier:       1,
		AcupointId: "ap_wm_1_1",
	}, &setAp); rep.Code != 0 {
		t.Fatalf("SetAcupoint back to 1_1 failed: %d %s", rep.Code, rep.Msg)
	}
	var applyPr ret.ApplyAcupointPreset_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_ApplyAcupointPreset), &ret.ApplyAcupointPreset_Request{
		PresetName: "PVP爆发",
	}, &applyPr); rep.Code != 0 {
		t.Fatalf("ApplyAcupointPreset failed: %d %s", rep.Code, rep.Msg)
	}
	if applyPr.Acupoints == nil || applyPr.Acupoints.Tiers[1] != "ap_wm_1_2" {
		t.Fatalf("expected preset to restore tier 1 to ap_wm_1_2, got %+v", &applyPr)
	}

	// 5. ISect.BuildCombatLoadout -> combat.Engine 联动验证
	sectMod := giface.GetMust[iface.ISect](p)
	loadout := sectMod.BuildCombatLoadout()
	if loadout.Primary.MartialID != "ma_wuming_sword" || loadout.Secondary.MartialID != "ma_jiujian_sword" {
		t.Fatalf("unexpected combat loadout: %+v", loadout)
	}
	eng := combat.NewDefaultEngine()
	t0 := time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)
	uid := world.ID{Number: 66001}
	eng.UpsertUnit(uid, world.Point{X: 0, Y: 0}, 2000, 200, 100)
	if err := eng.SyncUnitLoadout(uid, loadout, t0); err != nil {
		t.Fatalf("SyncUnitLoadout failed: %v", err)
	}
	swOut, err := eng.SwitchWeapon(uid, combat.WeaponSlotToggle, 0.5, t0.Add(100*time.Millisecond))
	if err != nil {
		t.Fatalf("engine SwitchWeapon failed: %v", err)
	}
	if swOut.ActiveSlot != combat.WeaponSlotSecondary || swOut.ActiveMartialID != "ma_jiujian_sword" || swOut.WeaponModel != 5 {
		t.Fatalf("unexpected SwitchWeapon outcome: %+v", swOut)
	}
	sectMod.SyncActiveSlot(swOut.ActiveSlot)
	if sectMod.ProfileSnapshot().ActiveSlot != combat.WeaponSlotSecondary {
		t.Fatal("expected ISect active slot updated to secondary")
	}

	// 6. 门派日常：击杀 3 只怪 -> ClaimSectDaily 入账金币与声望 -> 拒重领 -> IDailyResettable 跨天清零
	var claimRep ret.ClaimSectDaily_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_ClaimSectDaily), &ret.ClaimSectDaily_Request{}, &claimRep); rep.Code == 0 {
		t.Fatal("expected ClaimSectDaily to fail before completing target kills")
	}
	for i := 0; i < 3; i++ {
		giface.Emit(p, iface.EventMonsterKilled{TargetID: uint64(i + 1), NPCTemplate: 1, At: t0})
	}
	goldBefore := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold)
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_ClaimSectDaily), &ret.ClaimSectDaily_Request{}, &claimRep); rep.Code != 0 {
		t.Fatalf("ClaimSectDaily after 3 kills failed: %d %s", rep.Code, rep.Msg)
	}
	wantGold := prof.Daily.RewardGold
	wantRep := prof.Daily.RewardRep
	if claimRep.GoldGained != wantGold || claimRep.RepGained != wantRep || claimRep.TotalRep != wantRep {
		t.Fatalf("unexpected ClaimSectDaily rewards: got=%+v wantGold=%d wantRep=%d", &claimRep, wantGold, wantRep)
	}
	if got := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold); got != goldBefore+wantGold {
		t.Fatalf("expected wallet gold +%d, before=%d after=%d", wantGold, goldBefore, got)
	}
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_ClaimSectDaily), &ret.ClaimSectDaily_Request{}, &claimRep); rep.Code != errcode.CodeSectDailyAlreadyClaimed {
		t.Fatalf("expected CodeSectDailyAlreadyClaimed(%d), got code=%d msg=%s", errcode.CodeSectDailyAlreadyClaimed, rep.Code, rep.Msg)
	}

	// 反刷金验证：当日领完门派日常后改换门派，绝不可通过换门派重置 dailyClaimed 同日重复领奖！
	var joinMidDay ret.JoinSect_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_JoinSect), &ret.JoinSect_Request{SectId: "sect_zhenyue"}, &joinMidDay); rep.Code != 0 {
		t.Fatalf("JoinSect sect_zhenyue failed: %d %s", rep.Code, rep.Msg)
	}
	if joinMidDay.SectId != "sect_zhenyue" || joinMidDay.PrimaryMartialId != "ma_zhenyue_spear" || !joinMidDay.Daily.Claimed {
		t.Fatalf("expected JoinSect to keep Daily.Claimed=true on same day, got %+v", &joinMidDay)
	}
	for i := 0; i < 3; i++ {
		giface.Emit(p, iface.EventMonsterKilled{TargetID: uint64(10 + i), NPCTemplate: 1, At: t0})
	}
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_ClaimSectDaily), &ret.ClaimSectDaily_Request{}, &claimRep); rep.Code == 0 {
		t.Fatal("expected ClaimSectDaily after same-day sect switch to be REJECTED (anti-gold-farming)")
	}
	// 切回默认门派再做持久化校验
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_JoinSect), &ret.JoinSect_Request{SectId: iface.DefaultSectID}, &joinMidDay); rep.Code != 0 {
		t.Fatalf("JoinSect back to default failed: %d %s", rep.Code, rep.Msg)
	}
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_EquipMartials), &ret.EquipMartials_Request{
		PrimaryMartialId:   "ma_wuming_sword",
		SecondaryMartialId: "ma_jiujian_sword",
	}, &eqOK); rep.Code != 0 {
		t.Fatalf("re-equip dual martials failed: %d %s", rep.Code, rep.Msg)
	}

	sectMod.OnDailyReset(20261227, 20261228, time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC))
	snapAfterReset := sectMod.ProfileSnapshot()
	if snapAfterReset.Daily.Progress != 0 || snapAfterReset.Daily.Claimed {
		t.Fatalf("expected sect daily reset cleanly on new day, got %+v", snapAfterReset.Daily)
	}

	// 7. gsgen 持久化脏追踪 & BSON 编解码重启恢复校验（读盘不得标脏）
	ch := p.Character()
	if !ch.IsDirty() {
		t.Fatal("expected Character dirty after sect mutations")
	}
	delta := bson.M{}
	ch.BuildBson(delta, "")
	if len(delta) == 0 {
		t.Fatal("expected non-empty BuildBson delta with sect changes")
	}
	rawDoc, err := bson.Marshal(ch)
	if err != nil {
		t.Fatalf("bson.Marshal Character failed: %v", err)
	}
	var restored model.Character
	if err := bson.Unmarshal(rawDoc, &restored); err != nil {
		t.Fatalf("bson.Unmarshal Character failed: %v", err)
	}
	restored.CleanDirty()
	p2 := NewPlayer()
	cache2 := NewCharacterCache(nil, 66001, 66001)
	cache2.Bind(&restored)
	p2.BindCharacter(cache2)
	if restored.IsDirty() {
		t.Fatal("BindCharacter on restored Character with CharSect must keep document clean")
	}
	snap2 := giface.GetMust[iface.ISect](p2).ProfileSnapshot()
	if snap2.SectID != iface.DefaultSectID || snap2.SecondaryMartialID != "ma_jiujian_sword" || snap2.Reputation != wantRep {
		t.Fatalf("restored CharSect snapshot mismatch: %+v", snap2)
	}
	if snap2.Acupoints["ma_wuming_sword"][1] != "ap_wm_1_2" {
		t.Fatalf("restored acupoints mismatch: %+v", snap2.Acupoints)
	}

	// 8. JoinSect 改换门派至镇岳军府 -> 自动解锁并切换主心法为《镇岳枪诀》
	var joinRep ret.JoinSect_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_JoinSect), &ret.JoinSect_Request{SectId: "sect_zhenyue"}, &joinRep); rep.Code != 0 {
		t.Fatalf("JoinSect sect_zhenyue failed: %d %s", rep.Code, rep.Msg)
	}
	if joinRep.SectId != "sect_zhenyue" || joinRep.PrimaryMartialId != "ma_zhenyue_spear" {
		t.Fatalf("unexpected JoinSect reply: %+v", &joinRep)
	}
}

// TestM01SectInCombatGuardAndSwitchWeaponIntegration 在真实 Grain+etcd 集群下验证：
// CombatActor 进入战斗状态后，SetAcupoint / ApplyAcupointPreset 严格被拒，而 SwitchWeapon 战中畅通。
func TestM01SectInCombatGuardAndSwitchWeaponIntegration(t *testing.T) {
	t.Cleanup(func() {
		table.ResetForTest()
		combat.ResetCatalogForTest()
	})
	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("table.Reload failed: %v", err)
	}

	hub, sys, _, _ := startCombatTestHub(t, time.Hour)
	p := newBoundTestPlayerWithHub(hub, 66002, "CombatGuardHero", 1, true)
	p.Character().SetServerId(common.DefaultWorldID)
	hub.RegisterPlayerCombat(p, true)

	var learnJJ ret.LearnMartialFromMaster_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_LearnMartialFromMaster), &ret.LearnMartialFromMaster_Request{MartialId: "ma_jiujian_sword"}, &learnJJ); rep.Code != 0 {
		t.Fatalf("LearnMartialFromMaster failed: %d %s", rep.Code, rep.Msg)
	}
	var eqOK ret.EquipMartials_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_EquipMartials), &ret.EquipMartials_Request{
		PrimaryMartialId:   "ma_wuming_sword",
		SecondaryMartialId: "ma_jiujian_sword",
	}, &eqOK); rep.Code != 0 {
		t.Fatalf("EquipMartials failed: %d %s", rep.Code, rep.Msg)
	}
	var savePr ret.SaveAcupointPreset_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_SaveAcupointPreset), &ret.SaveAcupointPreset_Request{
		PresetName: "P1",
		MartialId:  "ma_wuming_sword",
	}, &savePr); rep.Code != 0 {
		t.Fatalf("SaveAcupointPreset failed: %d %s", rep.Code, rep.Msg)
	}

	combatRef, err := meshctrl.CombatRef(sys, p.ServerID())
	if err != nil {
		t.Fatal(err)
	}
	// Place both units outside the ±3200cm safe zone so CastSkill can enter combat.
	combatRef.Tell(&pbi.CombatUpsertUnit{Uid: 66002, X: 3800, Y: 0, NonCombat: false, UpdatePosOnly: true})
	combatRef.Tell(&pbi.CombatUpsertUnit{Uid: 1, Npc: true, X: 3950, Y: 0, NonCombat: false, UpdatePosOnly: true})

	var selRep ret.SelectTarget_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_SelectTarget), &ret.SelectTarget_Request{TargetId: 1, Npc: true}, &selRep); rep.Code != 0 {
		t.Fatalf("SelectTarget failed: %d %s", rep.Code, rep.Msg)
	}
	var castRep ret.CastSkill_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_CastSkill), &ret.CastSkill_Request{SkillId: 1, CastId: "enter-combat"}, &castRep); rep.Code != 0 {
		t.Fatalf("CastSkill failed: %d %s", rep.Code, rep.Msg)
	}

	var setAp ret.SetAcupoint_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_SetAcupoint), &ret.SetAcupoint_Request{
		MartialId:  "ma_wuming_sword",
		Tier:       1,
		AcupointId: "ap_wm_1_2",
	}, &setAp); rep.Code == 0 {
		t.Fatal("expected SetAcupoint REJECTED while in combat")
	}
	var applyPr ret.ApplyAcupointPreset_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_ApplyAcupointPreset), &ret.ApplyAcupointPreset_Request{
		PresetName: "P1",
	}, &applyPr); rep.Code == 0 {
		t.Fatal("expected ApplyAcupointPreset REJECTED while in combat")
	}

	var swRep ret.SwitchWeapon_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_SwitchWeapon), &ret.SwitchWeapon_Request{TargetSlot: combat.WeaponSlotToggle, AimYaw: 0.5}, &swRep); rep.Code != 0 {
		t.Fatalf("SwitchWeapon in combat failed: %d %s", rep.Code, rep.Msg)
	}
	if swRep.ActiveSlot != combat.WeaponSlotSecondary || swRep.ActiveMartialId != "ma_jiujian_sword" || swRep.WeaponModel != 5 {
		t.Fatalf("unexpected SwitchWeapon reply: %+v", &swRep)
	}
}
