package internal

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/rpcmeta"
	"grain_game/proto/gen/ret"
)

// stubBattlefieldProxy 仅存在于测试包内，用于零外部依赖验证 BattlefieldService 协议与 IBattlefield 状态机。
type stubBattlefieldProxy struct {
	joined  map[string]*ret.BattlefieldStateView
	leftIDs []string
}

func newStubBattlefieldProxy() *stubBattlefieldProxy {
	return &stubBattlefieldProxy{joined: make(map[string]*ret.BattlefieldStateView)}
}

func (s *stubBattlefieldProxy) JoinBattlefield(_ context.Context, battleID, modeID, _ string) (*iface.BattlefieldJoinResult, error) {
	st := &ret.BattlefieldStateView{
		BattleId:     battleID,
		ModeId:       modeID,
		ModeName:     "帮会据点争霸战",
		TargetScore:  1000,
		RemainingSec: 600,
		DawnPlayers:  1,
	}
	s.joined[battleID] = st
	return &iface.BattlefieldJoinResult{State: st, SpawnX: -3400, SpawnY: 0}, nil
}

func (s *stubBattlefieldProxy) LeaveBattlefield(_ context.Context, battleID string) error {
	delete(s.joined, battleID)
	s.leftIDs = append(s.leftIDs, battleID)
	return nil
}

func (s *stubBattlefieldProxy) GetBattlefieldState(_ context.Context, battleID string) (*ret.BattlefieldStateView, error) {
	st, ok := s.joined[battleID]
	if !ok {
		return nil, iface.ErrBattlefieldNotFound
	}
	return st, nil
}

func (s *stubBattlefieldProxy) MoveUnit(_ context.Context, battleID string, targetX, targetY int32, usePhaseStep bool) (*iface.BattlefieldMoveResult, error) {
	st, ok := s.joined[battleID]
	if !ok {
		return nil, iface.ErrBattlefieldNotFound
	}
	if !usePhaseStep && targetX == 250 {
		return nil, iface.ErrBattlefieldBlockedByGate
	}
	return &iface.BattlefieldMoveResult{
		Moved:         true,
		PhasedThrough: usePhaseStep,
		X:             targetX,
		Y:             targetY,
		State:         st,
	}, nil
}

func callBattlefieldRPC[Req proto.Message, Rep proto.Message](t *testing.T, p *Player, proxy iface.BattlefieldProxy, rpc int32, req Req, rep Rep) *ret.ReplyPack {
	t.Helper()
	raw, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal %v failed: %v", rpc, err)
	}
	call := &iface.ClientCall{
		ServerID:         common.DefaultWorldID,
		BattlefieldProxy: proxy,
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

// TestM04BattlefieldModuleRPCAndIdempotentSettlement 零外部依赖验证 M04 PlayerActor IBattlefield 模块：
// 1. BattlefieldService (12000..12004) 路由元数据均为 ROUTE_PLAYER；
// 2. ListBattlefields 返回帮会战与阵营攻防战 2 种模式；
// 3. JoinBattlefield -> 换场自动退出旧战场 -> MoveBattlefieldUnit（堵门拒绝 & 潜行穿人成功）-> LeaveBattlefield；
// 4. OnBattlefieldSettled 严格幂等发放战利品金币（同一 battleID 重放绝不双倍刷金）。
func TestM04BattlefieldModuleRPCAndIdempotentSettlement(t *testing.T) {
	for _, rpcID := range []int32{
		int32(ret.Rpc_ListBattlefields),
		int32(ret.Rpc_JoinBattlefield),
		int32(ret.Rpc_LeaveBattlefield),
		int32(ret.Rpc_GetBattlefieldState),
		int32(ret.Rpc_MoveBattlefieldUnit),
	} {
		spec, ok := rpcmeta.Lookup(rpcID)
		if !ok || spec.Target != ret.RouteTarget_ROUTE_PLAYER {
			t.Fatalf("expected rpc %d routed to ROUTE_PLAYER, got ok=%v spec=%+v", rpcID, ok, spec)
		}
	}

	hub := newTestGameplayHub()
	p := newBoundTestPlayerWithHub(hub, 69001, "SiegeCaptain", 1, true)
	proxy := newStubBattlefieldProxy()

	// 1. ListBattlefields
	var listRep ret.ListBattlefields_Reply
	if rep := callBattlefieldRPC(t, p, proxy, int32(ret.Rpc_ListBattlefields), &ret.ListBattlefields_Request{}, &listRep); rep.Code != 0 {
		t.Fatalf("ListBattlefields failed: %d %s", rep.Code, rep.Msg)
	}
	if len(listRep.Modes) != 2 {
		t.Fatalf("expected 2 battlefield modes, got %d", len(listRep.Modes))
	}

	// 2. JoinBattlefield -> 切到第二个战场自动 Leave 旧战场防幽灵占坑
	var join1 ret.JoinBattlefield_Reply
	if rep := callBattlefieldRPC(t, p, proxy, int32(ret.Rpc_JoinBattlefield), &ret.JoinBattlefield_Request{
		BattleId: "bf_1",
		ModeId:   iface.BattleModeGuildWar,
	}, &join1); rep.Code != 0 {
		t.Fatalf("JoinBattlefield bf_1 failed: %d %s", rep.Code, rep.Msg)
	}
	var join2 ret.JoinBattlefield_Reply
	if rep := callBattlefieldRPC(t, p, proxy, int32(ret.Rpc_JoinBattlefield), &ret.JoinBattlefield_Request{
		BattleId: "bf_2",
		ModeId:   iface.BattleModeFactionSiege,
	}, &join2); rep.Code != 0 {
		t.Fatalf("JoinBattlefield bf_2 failed: %d %s", rep.Code, rep.Msg)
	}
	if len(proxy.leftIDs) != 1 || proxy.leftIDs[0] != "bf_1" {
		t.Fatalf("expected switching battlefield to auto-leave bf_1, got leftIDs=%v", proxy.leftIDs)
	}

	// 3. MoveBattlefieldUnit: 堵门拦截 -> 潜行穿人成功
	var mvBlocked ret.MoveBattlefieldUnit_Reply
	if rep := callBattlefieldRPC(t, p, proxy, int32(ret.Rpc_MoveBattlefieldUnit), &ret.MoveBattlefieldUnit_Request{
		TargetX:      250,
		TargetY:      0,
		UsePhaseStep: false,
	}, &mvBlocked); rep.Code != errcode.CodeBattlefieldBlockedByGate {
		t.Fatalf("expected CodeBattlefieldBlockedByGate(%d), got code=%d msg=%s", errcode.CodeBattlefieldBlockedByGate, rep.Code, rep.Msg)
	}
	var mvPhased ret.MoveBattlefieldUnit_Reply
	if rep := callBattlefieldRPC(t, p, proxy, int32(ret.Rpc_MoveBattlefieldUnit), &ret.MoveBattlefieldUnit_Request{
		TargetX:      250,
		TargetY:      0,
		UsePhaseStep: true,
	}, &mvPhased); rep.Code != 0 || !mvPhased.Moved || !mvPhased.PhasedThrough {
		t.Fatalf("expected phased move success, got code=%d reply=%+v", rep.Code, &mvPhased)
	}

	// 4. 战局结算幂等发奖：首次发放 1200G 且清空 activeBattleID，重复投递同一 battleID 不重复发金！
	bfMod := giface.GetMust[iface.IBattlefield](p)
	goldBefore := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold)
	if !bfMod.OnBattlefieldSettled("bf_2", true, 1200, 250, 300) {
		t.Fatal("expected first OnBattlefieldSettled to reward gold")
	}
	if bfMod.ActiveBattleID() != "" {
		t.Fatalf("expected activeBattleID cleared after settlement, got %q", bfMod.ActiveBattleID())
	}
	if got := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold); got != goldBefore+1200 {
		t.Fatalf("expected gold +1200 after victory, before=%d after=%d", goldBefore, got)
	}
	if bfMod.OnBattlefieldSettled("bf_2", true, 1200, 250, 300) {
		t.Fatal("duplicate OnBattlefieldSettled for same battleID MUST be ignored")
	}
	if got := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold); got != goldBefore+1200 {
		t.Fatalf("duplicate settlement MUST NOT mint extra gold, got=%d", got)
	}

	var stAfter ret.GetBattlefieldState_Reply
	if rep := callBattlefieldRPC(t, p, proxy, int32(ret.Rpc_GetBattlefieldState), &ret.GetBattlefieldState_Request{}, &stAfter); rep.Code != 0 || stAfter.InBattlefield {
		t.Fatalf("expected InBattlefield=false after settlement, got code=%d inBF=%v", rep.Code, stAfter.InBattlefield)
	}
}
