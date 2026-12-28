package internal

import (
	"context"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/rpcmeta"
	"grain_game/apps/shared/table"
	"grain_game/proto/gen/ret"
)

// stubRaidProxy 仅存在于测试包内，用于零外部依赖验证 RaidService 协议闭环与 IRaid 状态机。
type stubRaidProxy struct {
	instances map[string]*ret.RaidInstanceView
	leftIDs   []string
}

func newStubRaidProxy() *stubRaidProxy {
	return &stubRaidProxy{instances: make(map[string]*ret.RaidInstanceView)}
}

func (s *stubRaidProxy) CreateRaid(_ context.Context, instanceID, raidID string) (*ret.RaidInstanceView, error) {
	v := &ret.RaidInstanceView{
		InstanceId:         instanceID,
		RaidId:             raidID,
		RaidName:           raidID,
		RaidSize:           20,
		Difficulty:         table.RaidDiffHeroic,
		BossName:           "焚天魔尊·赤霄(英雄)",
		BossHp:             32500,
		BossMaxHp:          32500,
		BossPoise:          2040,
		BossMaxPoise:       2040,
		BossShield:         4800,
		CurrentPhase:       1,
		TotalPhases:        4,
		ActiveMechanic:     table.BossMechGaze,
		EnrageRemainingSec: 420,
		MemberCount:        1,
		AliveCount:         1,
	}
	s.instances[instanceID] = v
	return v, nil
}

func (s *stubRaidProxy) JoinRaid(_ context.Context, instanceID, raidID string) (*ret.RaidInstanceView, error) {
	v, ok := s.instances[instanceID]
	if !ok {
		return nil, iface.ErrRaidInstanceNotFound
	}
	v.MemberCount++
	v.AliveCount++
	if raidID != "" && v.RaidId == "" {
		v.RaidId = raidID
	}
	return v, nil
}

func (s *stubRaidProxy) LeaveRaid(_ context.Context, instanceID string) error {
	delete(s.instances, instanceID)
	s.leftIDs = append(s.leftIDs, instanceID)
	return nil
}

func (s *stubRaidProxy) GetRaidState(_ context.Context, instanceID string) (*ret.RaidInstanceView, error) {
	v, ok := s.instances[instanceID]
	if !ok {
		return nil, iface.ErrRaidInstanceNotFound
	}
	return v, nil
}

func (s *stubRaidProxy) InteractMechanism(_ context.Context, instanceID, mechanismID string) (*iface.RaidMechanismInteractReply, error) {
	v, ok := s.instances[instanceID]
	if !ok {
		return nil, iface.ErrRaidInstanceNotFound
	}
	rep := &iface.RaidMechanismInteractReply{Instance: v}
	switch mechanismID {
	case table.RaidMechHealSpring:
		rep.Healed = 450
	case table.RaidMechBreakPillar:
		rep.BossShieldBroken = v.BossShield
		v.BossShield = 0
		rep.BossPoiseDamaged = 714
	default:
		return nil, iface.ErrRaidMechanismNotFound
	}
	return rep, nil
}

func callRaidRPC[Req proto.Message, Rep proto.Message](t *testing.T, p *Player, proxy iface.RaidProxy, rpc int32, req Req, rep Rep) *ret.ReplyPack {
	t.Helper()
	raw, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal %v failed: %v", rpc, err)
	}
	call := &iface.ClientCall{
		ServerID:  common.DefaultWorldID,
		RaidProxy: proxy,
	}
	out := p.ClientDispatcher().Dispatch(context.Background(), call, &ret.ReqPack{
		Sn:    1,
		RpcId: rpc,
		Data:  raw,
	})
	if out.Code == 0 && len(out.Data) > 0 {
		if err := proto.Unmarshal(out.Data, rep); err != nil {
			t.Fatalf("unmarshal %v reply failed: %v", rpc, err)
		}
	}
	return out
}

// TestM02RaidModuleWeeklyLockoutAndPersistence 零外部依赖端到端验证 M02 PlayerActor IRaid 模块：
// 1. RaidService (11800..11807) 路由元数据均为 ROUTE_PLAYER；
// 2. ListRaids 返回 5/10/20 人 × 普通/英雄 共 6 个团本；
// 3. CreateRaid -> GetRaidState -> InteractRaidMechanism(break_pillar/heal_spring) -> LeaveRaid 全链路；
// 4. 周常奖励防刷锁：击杀前拒领 -> RecordBossClear 后领一次金币+材料 -> 重复领拒返回 CodeRaidRewardAlreadyClaimed -> OnWeeklyReset 清空周常 CD；
// 5. CharRaidProgress gsgen 嵌套脏追踪 BuildBson 与 BSON 重启恢复无损且读盘不标脏。
func TestM02RaidModuleWeeklyLockoutAndPersistence(t *testing.T) {
	t.Cleanup(func() {
		table.ResetForTest()
	})
	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("table.Reload failed: %v", err)
	}

	// 1. 路由元数据校验
	for _, rpcID := range []int32{
		int32(ret.Rpc_ListRaids),
		int32(ret.Rpc_CreateRaid),
		int32(ret.Rpc_JoinRaid),
		int32(ret.Rpc_LeaveRaid),
		int32(ret.Rpc_GetRaidState),
		int32(ret.Rpc_InteractRaidMechanism),
		int32(ret.Rpc_ClaimRaidWeeklyReward),
		int32(ret.Rpc_GetRaidProgress),
	} {
		spec, ok := rpcmeta.Lookup(rpcID)
		if !ok || spec.Target != ret.RouteTarget_ROUTE_PLAYER {
			t.Fatalf("expected rpc %d routed to ROUTE_PLAYER, got ok=%v spec=%+v", rpcID, ok, spec)
		}
	}

	hub := newTestGameplayHub()
	p := newBoundTestPlayerWithHub(hub, 67001, "RaidLeader", 1, true)
	p.Character().SetServerId(common.DefaultWorldID)
	proxy := newStubRaidProxy()

	// 2. ListRaids 返回全部 6 个团本
	var listRep ret.ListRaids_Reply
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_ListRaids), &ret.ListRaids_Request{}, &listRep); rep.Code != 0 {
		t.Fatalf("ListRaids failed: %d %s", rep.Code, rep.Msg)
	}
	if len(listRep.Raids) != 6 {
		t.Fatalf("expected 6 raids in catalog, got %d", len(listRep.Raids))
	}

	// 3. CreateRaid -> 再次 CreateRaid 自动离开旧实例防幽灵成员 -> GetRaidState -> InteractRaidMechanism -> LeaveRaid
	var createFirst ret.CreateRaid_Reply
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_CreateRaid), &ret.CreateRaid_Request{RaidId: "raid_crypt_5n"}, &createFirst); rep.Code != 0 {
		t.Fatalf("CreateRaid first failed: %d %s", rep.Code, rep.Msg)
	}
	var createRep ret.CreateRaid_Reply
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_CreateRaid), &ret.CreateRaid_Request{RaidId: "raid_throne_20h"}, &createRep); rep.Code != 0 {
		t.Fatalf("CreateRaid failed: %d %s", rep.Code, rep.Msg)
	}
	if len(proxy.leftIDs) != 1 || proxy.leftIDs[0] != createFirst.Instance.InstanceId {
		t.Fatalf("expected creating second raid to leave previous instance %q first, got leftIDs=%v", createFirst.Instance.InstanceId, proxy.leftIDs)
	}
	if createRep.Instance == nil || createRep.Instance.RaidId != "raid_throne_20h" || createRep.Instance.InstanceId == "" {
		t.Fatalf("unexpected CreateRaid reply: %+v", &createRep)
	}

	var stateRep ret.GetRaidState_Reply
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_GetRaidState), &ret.GetRaidState_Request{}, &stateRep); rep.Code != 0 {
		t.Fatalf("GetRaidState failed: %d %s", rep.Code, rep.Msg)
	}
	if !stateRep.InRaid || stateRep.Instance == nil || stateRep.Instance.InstanceId != createRep.Instance.InstanceId {
		t.Fatalf("unexpected GetRaidState reply: %+v", &stateRep)
	}

	var mechRep ret.InteractRaidMechanism_Reply
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_InteractRaidMechanism), &ret.InteractRaidMechanism_Request{
		MechanismId: table.RaidMechBreakPillar,
	}, &mechRep); rep.Code != 0 {
		t.Fatalf("InteractRaidMechanism break_pillar failed: %d %s", rep.Code, rep.Msg)
	}
	if mechRep.BossShieldBroken != 4800 || mechRep.BossPoiseDamaged != 714 {
		t.Fatalf("unexpected InteractRaidMechanism reply: %+v", &mechRep)
	}

	var leaveRep ret.LeaveRaid_Reply
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_LeaveRaid), &ret.LeaveRaid_Request{}, &leaveRep); rep.Code != 0 || !leaveRep.Left {
		t.Fatalf("LeaveRaid failed: code=%d left=%v", rep.Code, leaveRep.Left)
	}
	var stateAfterLeave ret.GetRaidState_Reply
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_GetRaidState), &ret.GetRaidState_Request{}, &stateAfterLeave); rep.Code != 0 || stateAfterLeave.InRaid {
		t.Fatalf("expected InRaid=false after LeaveRaid, got code=%d inRaid=%v", rep.Code, stateAfterLeave.InRaid)
	}

	// 4. 周常奖励防刷锁：击杀前拒领 -> Boss 击杀回流 -> 领一次金币与材料 -> 拒重复领 -> 跨周重置
	var claimRep ret.ClaimRaidWeeklyReward_Reply
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_ClaimRaidWeeklyReward), &ret.ClaimRaidWeeklyReward_Request{
		RaidId: "raid_throne_20h",
	}, &claimRep); rep.Code != errcode.CodeRaidNotCleared {
		t.Fatalf("expected CodeRaidNotCleared(%d) before boss kill, got code=%d msg=%s", errcode.CodeRaidNotCleared, rep.Code, rep.Msg)
	}

	raidMod := giface.GetMust[iface.IRaid](p)
	raidMod.RecordBossClear("raid_throne_20h", time.Date(2026, 12, 28, 14, 0, 0, 0, time.UTC).Unix())

	goldBefore := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold)
	matBefore := giface.GetMust[iface.IBag](p).CountByTemplate(3010001)
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_ClaimRaidWeeklyReward), &ret.ClaimRaidWeeklyReward_Request{
		RaidId: "raid_throne_20h",
	}, &claimRep); rep.Code != 0 {
		t.Fatalf("ClaimRaidWeeklyReward failed: %d %s", rep.Code, rep.Msg)
	}
	if claimRep.GoldGained != 5000 || claimRep.MaterialId != 3010001 || claimRep.MaterialCount != 25 {
		t.Fatalf("unexpected weekly reward for raid_throne_20h: %+v", &claimRep)
	}
	if got := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold); got != goldBefore+5000 {
		t.Fatalf("expected wallet gold +%d, before=%d after=%d", 5000, goldBefore, got)
	}
	if got := giface.GetMust[iface.IBag](p).CountByTemplate(3010001); got != matBefore+25 {
		t.Fatalf("expected bag material +25, before=%d after=%d", matBefore, got)
	}
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_ClaimRaidWeeklyReward), &ret.ClaimRaidWeeklyReward_Request{
		RaidId: "raid_throne_20h",
	}, &claimRep); rep.Code != errcode.CodeRaidRewardAlreadyClaimed {
		t.Fatalf("expected CodeRaidRewardAlreadyClaimed(%d) on duplicate claim, got code=%d msg=%s", errcode.CodeRaidRewardAlreadyClaimed, rep.Code, rep.Msg)
	}

	// 5. GetRaidProgress & gsgen 持久化脏追踪 + BSON 重启恢复校验
	var progRep ret.GetRaidProgress_Reply
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_GetRaidProgress), &ret.GetRaidProgress_Request{}, &progRep); rep.Code != 0 {
		t.Fatalf("GetRaidProgress failed: %d %s", rep.Code, rep.Msg)
	}
	if progRep.TotalClears != 1 || len(progRep.WeeklyClears) != 1 || !progRep.WeeklyClears[0].RewardClaimed {
		t.Fatalf("unexpected GetRaidProgress reply: %+v", &progRep)
	}

	ch := p.Character()
	if !ch.IsDirty() {
		t.Fatal("expected Character dirty after raid progress mutations")
	}
	delta := bson.M{}
	ch.BuildBson(delta, "")
	if len(delta) == 0 {
		t.Fatal("expected non-empty BuildBson delta with CharRaidProgress changes")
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
	cache2 := NewCharacterCache(nil, 67001, 67001)
	cache2.Bind(&restored)
	p2.BindCharacter(cache2)
	if restored.IsDirty() {
		t.Fatal("BindCharacter on restored Character with CharRaidProgress must keep document clean")
	}
	snap2 := giface.GetMust[iface.IRaid](p2).ProgressSnapshot()
	if snap2.TotalClears != 1 || len(snap2.WeeklyClears) != 1 || snap2.WeeklyClears[0].RaidID != "raid_throne_20h" || !snap2.WeeklyClears[0].RewardClaimed {
		t.Fatalf("restored CharRaidProgress mismatch: %+v", snap2)
	}

	// 6. OnWeeklyReset 跨周清空周常锁定，下周击杀后可重新领取周常奖励
	raidMod.OnWeeklyReset(202652, 202701, time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC))
	snapReset := raidMod.ProgressSnapshot()
	if len(snapReset.WeeklyClears) != 0 || snapReset.WeeklyResetWeek != 202701 || snapReset.TotalClears != 1 {
		t.Fatalf("unexpected post-weekly-reset snapshot: %+v", snapReset)
	}
	raidMod.RecordBossClear("raid_throne_20h", time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC).Unix())
	if rep := callRaidRPC(t, p, proxy, int32(ret.Rpc_ClaimRaidWeeklyReward), &ret.ClaimRaidWeeklyReward_Request{
		RaidId: "raid_throne_20h",
	}, &claimRep); rep.Code != 0 {
		t.Fatalf("expected weekly reward claimable again in new week, got code=%d msg=%s", rep.Code, rep.Msg)
	}
}
