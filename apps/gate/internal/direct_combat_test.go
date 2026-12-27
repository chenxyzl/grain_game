package internal

import (
	"sync"
	"testing"
	"time"

	"github.com/chenxyzl/aconn"
	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type testDirectCombatAvatarState struct {
	mu           sync.Mutex
	minGen       int64
	combatCalls  int
	lastRPCID    int32
	lastActionTp uint32
}

type testDirectCombatAvatarActor struct {
	grain.BaseActor
	st *testDirectCombatAvatarState
}

func (a *testDirectCombatAvatarActor) Receive(ctx grain.Context) {
	msg, ok := ctx.Message().(*pbi.AvatarCombatRPC)
	if !ok || msg == nil || msg.Req == nil {
		return
	}
	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	if msg.ConnGen > 0 && msg.ConnGen < a.st.minGen {
		ctx.Reply(&ret.ReplyPack{Sn: msg.Req.Sn, RpcId: msg.Req.RpcId, Code: 403, Msg: "stale connection generation"})
		return
	}
	if msg.ConnGen > a.st.minGen {
		a.st.minGen = msg.ConnGen
	}
	a.st.combatCalls++
	a.st.lastRPCID = msg.Req.RpcId
	switch msg.Req.RpcId {
	case int32(ret.Rpc_CombatAction):
		var in ret.CombatAction_Request
		_ = proto.Unmarshal(msg.Req.Data, &in)
		a.st.lastActionTp = in.ActionType
		raw, _ := proto.Marshal(&ret.CombatAction_Reply{Ok: true, Stamina: 88, MaxStamina: 100, DefenseMask: 1 << 3})
		ctx.Reply(&ret.ReplyPack{Sn: msg.Req.Sn, RpcId: msg.Req.RpcId, Code: 0, Data: raw})
	case int32(ret.Rpc_CastSkill):
		raw, _ := proto.Marshal(&ret.CastSkill_Reply{TargetId: 1, TargetNpc: true, Damage: 150, HitstopMs: 50, PoiseDamaged: 40})
		ctx.Reply(&ret.ReplyPack{Sn: msg.Req.Sn, RpcId: msg.Req.RpcId, Code: 0, Data: raw})
	case int32(ret.Rpc_SelectTarget):
		var in ret.SelectTarget_Request
		_ = proto.Unmarshal(msg.Req.Data, &in)
		raw, _ := proto.Marshal(&ret.SelectTarget_Reply{TargetId: in.TargetId, Npc: in.Npc})
		ctx.Reply(&ret.ReplyPack{Sn: msg.Req.Sn, RpcId: msg.Req.RpcId, Code: 0, Data: raw})
	case int32(ret.Rpc_SwitchWeapon):
		var in ret.SwitchWeapon_Request
		_ = proto.Unmarshal(msg.Req.Data, &in)
		raw, _ := proto.Marshal(&ret.SwitchWeapon_Reply{
			ActiveSlot:           1,
			ActiveMartialId:      "ma_jiujian_sword",
			WeaponModel:          5,
			SwitchSkillId:        1010101,
			SwitchSkillTriggered: true,
			CooldownMs:           1500,
		})
		ctx.Reply(&ret.ReplyPack{Sn: msg.Req.Sn, RpcId: msg.Req.RpcId, Code: 0, Data: raw})
	default:
		ctx.Reply(&ret.ReplyPack{Sn: msg.Req.Sn, RpcId: msg.Req.RpcId, Code: 0})
	}
}

func TestS04GateDirectAvatarCombatRoutingConnGenRollbackAndEventPush(t *testing.T) {
	verifier := newStubTicketVerifier()
	st := &testClusterState{}
	avState := &testDirectCombatAvatarState{}
	tg := startWSSGate(t, GateOptions{
		Verifier:   verifier,
		ServerID:   "s1",
		AllowGuest: false,
		DirectMove: true,
	},
		grain.WithKind(common.AccountKind, func() grain.Actor { return &testAccountActor{st: st} }),
		grain.WithKind(common.PlayerKind, func() grain.Actor { return &testPlayerActor{st: st} }),
		grain.WithKind(common.WorldScopedKind("s1", common.AvatarKind), func() grain.Actor { return &testDirectCombatAvatarActor{st: avState} }),
	)
	verifier.add("t-s04-combat", stubTicket{
		accountID: 901,
		sessionID: "sess_901",
		serverID:  "s1",
		expiresAt: time.Now().Add(time.Minute),
	})

	conn := dialWSS(t, tg.wssURL)
	if rep := sendRPC(t, conn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-s04-combat"}); rep.Code != 0 {
		t.Fatalf("handshake failed: %d", rep.Code)
	}
	if rep := sendRPC(t, conn, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
		t.Fatalf("select failed: %d", rep.Code)
	}

	// 1. 高频战斗 RPC（SelectTarget / CastSkill / CombatAction）直达 AvatarKind，PlayerKind 零介入！
	if rep := sendRPC(t, conn, 3, ret.Rpc_SelectTarget, &ret.SelectTarget_Request{TargetId: 1, Npc: true}); rep.Code != 0 {
		t.Fatalf("direct SelectTarget failed: %d %s", rep.Code, rep.Msg)
	}
	repCast := sendRPC(t, conn, 4, ret.Rpc_CastSkill, &ret.CastSkill_Request{SkillId: 1, CastId: "c-1", AimYaw: 0.5})
	if repCast.Code != 0 {
		t.Fatalf("direct CastSkill failed: %d %s", repCast.Code, repCast.Msg)
	}
	var castBody ret.CastSkill_Reply
	_ = proto.Unmarshal(repCast.Data, &castBody)
	if castBody.Damage != 150 || castBody.HitstopMs != 50 {
		t.Fatalf("unexpected direct CastSkill body: %+v", &castBody)
	}
	repAct := sendRPC(t, conn, 5, ret.Rpc_CombatAction, &ret.CombatAction_Request{ActionType: 0, AimYaw: 1.0})
	if repAct.Code != 0 {
		t.Fatalf("direct CombatAction failed: %d %s", repAct.Code, repAct.Msg)
	}
	var actBody ret.CombatAction_Reply
	_ = proto.Unmarshal(repAct.Data, &actBody)
	if !actBody.Ok || actBody.DefenseMask != 1<<3 {
		t.Fatalf("unexpected direct CombatAction body: %+v", &actBody)
	}

	repSwitch := sendRPC(t, conn, 55, ret.Rpc_SwitchWeapon, &ret.SwitchWeapon_Request{TargetSlot: 2, AimYaw: 0.75})
	if repSwitch.Code != 0 {
		t.Fatalf("direct SwitchWeapon failed: %d %s", repSwitch.Code, repSwitch.Msg)
	}
	var swBody ret.SwitchWeapon_Reply
	_ = proto.Unmarshal(repSwitch.Data, &swBody)
	if swBody.ActiveSlot != 1 || swBody.ActiveMartialId != "ma_jiujian_sword" || swBody.WeaponModel != 5 || !swBody.SwitchSkillTriggered {
		t.Fatalf("unexpected direct SwitchWeapon body: %+v", &swBody)
	}

	st.mu.Lock()
	playerLast := st.lastChar
	st.mu.Unlock()
	avState.mu.Lock()
	avCalls := avState.combatCalls
	avState.mu.Unlock()
	if avCalls != 4 || playerLast != 0 {
		t.Fatalf("expected 4 direct Avatar combat calls (incl. SwitchWeapon) and 0 Player calls, got avatar=%d playerLast=%d", avCalls, playerLast)
	}

	// 2. 低频技能养成 RPC（GetSkillProfile）仍严格路由至 PlayerKind（ROUTE_PLAYER）
	if rep := sendRPC(t, conn, 6, ret.Rpc_GetSkillProfile, &ret.GetSkillProfile_Request{}); rep.Code != 0 {
		t.Fatalf("GetSkillProfile via Player failed: %d", rep.Code)
	}
	st.mu.Lock()
	playerLast = st.lastChar
	st.mu.Unlock()
	if playerLast != 9001 {
		t.Fatalf("expected GetSkillProfile routed to Player 9001, got %d", playerLast)
	}

	// 3. 过期 ConnGen 严格被 AvatarActor 拒绝（防旧连接重放战斗指令）
	avState.mu.Lock()
	avState.minGen = 99
	avState.mu.Unlock()
	if rep := sendRPC(t, conn, 7, ret.Rpc_CombatAction, &ret.CombatAction_Request{ActionType: 3}); rep.Code != 403 {
		t.Fatalf("expected 403 stale conn_gen rejection from AvatarActor, got %d %s", rep.Code, rep.Msg)
	}
	avState.mu.Lock()
	avState.minGen = 1
	avState.mu.Unlock()

	// 4. CombatEventPush (10709) 经 Gate DirectPush 实时推送至客户端
	pushRaw, _ := proto.Marshal(&ret.CombatEventPush{
		ServerTsMs: uint64(time.Now().UnixMilli()),
		Events: []*ret.CombatEventItem{{
			Kind:       2,
			SourceId:   9001,
			TargetId:   9001,
			HitstopMs:  45,
			ActionMask: 1,
		}},
	})
	if !tg.gate.DeliverDirectPush(&pbi.DirectPush{
		RecipientCharId: 9001,
		RpcId:           int32(ret.Rpc_CombatEventPush),
		Data:            pushRaw,
	}) {
		t.Fatal("expected Gate DeliverDirectPush to deliver CombatEventPush")
	}
	frame, err := conn.ReadPacket(time.Now().Add(2*time.Second), aconn.DefaultMaxPacketSize)
	if err != nil {
		t.Fatalf("read CombatEventPush frame failed: %v", err)
	}
	var pushReply ret.ReplyPack
	if err := proto.Unmarshal(frame, &pushReply); err != nil {
		t.Fatalf("unmarshal ReplyPack failed: %v", err)
	}
	if pushReply.Sn != 0 || pushReply.RpcId != int32(ret.Rpc_CombatEventPush) {
		t.Fatalf("unexpected push ReplyPack header: %+v", &pushReply)
	}
	var pushBody ret.CombatEventPush
	if err := proto.Unmarshal(pushReply.Data, &pushBody); err != nil || len(pushBody.Events) != 1 || pushBody.Events[0].HitstopMs != 45 {
		t.Fatalf("unexpected CombatEventPush body: %+v err=%v", &pushBody, err)
	}

	// 5. 回滚模式（DirectMove: false）下 CastSkill/CombatAction 回退至 PlayerKind
	st2 := &testClusterState{}
	avState2 := &testDirectCombatAvatarState{}
	tg2 := startWSSGate(t, GateOptions{
		Verifier:   verifier,
		ServerID:   "s1",
		AllowGuest: false,
		DirectMove: false,
	},
		grain.WithKind(common.AccountKind, func() grain.Actor { return &testAccountActor{st: st2} }),
		grain.WithKind(common.PlayerKind, func() grain.Actor { return &testPlayerActor{st: st2} }),
		grain.WithKind(common.WorldScopedKind("s1", common.AvatarKind), func() grain.Actor { return &testDirectCombatAvatarActor{st: avState2} }),
	)
	verifier.add("t-s04-rb", stubTicket{
		accountID: 902,
		sessionID: "sess_902",
		serverID:  "s1",
		expiresAt: time.Now().Add(time.Minute),
	})
	conn2 := dialWSS(t, tg2.wssURL)
	_ = sendRPC(t, conn2, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-s04-rb"})
	_ = sendRPC(t, conn2, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001})
	if rep := sendRPC(t, conn2, 3, ret.Rpc_CombatAction, &ret.CombatAction_Request{ActionType: 0}); rep.Code != 0 {
		t.Fatalf("rollback CombatAction failed: %d", rep.Code)
	}
	st2.mu.Lock()
	last2 := st2.lastChar
	st2.mu.Unlock()
	avState2.mu.Lock()
	avCalls2 := avState2.combatCalls
	avState2.mu.Unlock()
	if avCalls2 != 0 || last2 != 9001 {
		t.Fatalf("expected rollback CombatAction via Player 9001, avatar=%d playerLast=%d", avCalls2, last2)
	}
}
