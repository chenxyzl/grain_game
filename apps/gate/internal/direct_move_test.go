package internal

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type stubDirectAvatar struct {
	mu          sync.Mutex
	minGen      int64
	moves       int
	x           int32
	epoch       uint64
	entryDenied bool
	routeDown   bool
}

func (a *stubDirectAvatar) HandleDirectMove(_ context.Context, m *pbi.SceneMove) (*ret.Move_Reply, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.routeDown {
		return nil, errors.New("avatar route unavailable")
	}
	if m.ConnGen < a.minGen {
		return nil, errors.New("stale connection generation")
	}
	if m.ConnGen > a.minGen {
		a.minGen = m.ConnGen
	}
	a.moves++
	if a.entryDenied {
		return &ret.Move_Reply{X: a.x, Epoch: a.epoch, EntryDenied: true, Blocked: true}, nil
	}
	prevNeg := a.x < 0
	a.x += m.Input.Dx
	if prevNeg != (a.x < 0) {
		a.epoch++
	}
	return &ret.Move_Reply{X: a.x, Epoch: a.epoch, RegionNode: 2}, nil
}

func TestGateDirectMoveRoutingGenerationAdmissionMigrationAndRollback(t *testing.T) {
	verifier := newStubTicketVerifier()
	local := &stubLocalAccount{}
	avatar := &stubDirectAvatar{epoch: 1}
	_, wssURL := startWSSGate(t, WSOptions{
		Verifier:     verifier,
		ServerID:     "s1",
		AllowGuest:   false,
		DirectMove:   true,
		LocalHandler: local,
		LocalAvatar:  avatar,
	})
	verifier.add("t-direct", stubTicket{
		accountID: 801,
		sessionID: "sess_801",
		serverID:  "s1",
		expiresAt: time.Now().Add(time.Minute),
	})
	conn := dialWSS(t, wssURL)
	if rep := sendRPC(t, conn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-direct"}); rep.Code != 0 {
		t.Fatalf("handshake failed: %d", rep.Code)
	}
	if rep := sendRPC(t, conn, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
		t.Fatalf("select failed: %d", rep.Code)
	}

	// 1. Move goes DIRECTLY to Avatar (bypasses Player HandleCharacter!), migrates across X<0!
	rep := sendRPC(t, conn, 3, ret.Rpc_Move, &ret.Move_Request{Dx: -100})
	if rep.Code != 0 {
		t.Fatalf("direct move failed: %d %s", rep.Code, rep.Msg)
	}
	var mv ret.Move_Reply
	_ = proto.Unmarshal(rep.Data, &mv)
	if mv.X != -100 || mv.Epoch != 2 || avatar.moves != 1 || local.lastChar != 0 {
		t.Fatalf("expected direct Avatar move bypassing Player, mv=%+v avatarMoves=%d playerLastChar=%d", &mv, avatar.moves, local.lastChar)
	}

	// 2. Low-frequency RPC (GetUserInfo) STILL goes through Player, not Avatar
	if rep := sendRPC(t, conn, 4, ret.Rpc_GetUserInfo, nil); rep.Code != 0 || local.lastChar != 9001 {
		t.Fatalf("expected GetUserInfo via Player, code=%d lastChar=%d", rep.Code, local.lastChar)
	}

	// 3. Admission denial propagates intact from Avatar
	avatar.mu.Lock()
	avatar.entryDenied = true
	avatar.mu.Unlock()
	rep = sendRPC(t, conn, 5, ret.Rpc_Move, &ret.Move_Request{Dx: -40})
	if rep.Code != 0 {
		t.Fatalf("expected 0 code with entryDenied flag, got %d", rep.Code)
	}
	_ = proto.Unmarshal(rep.Data, &mv)
	if !mv.EntryDenied || !mv.Blocked {
		t.Fatalf("expected EntryDenied=true, got %+v", &mv)
	}
	avatar.mu.Lock()
	avatar.entryDenied = false
	avatar.mu.Unlock()

	// 4. Stale ConnGen rejected by Avatar
	avatar.mu.Lock()
	avatar.minGen = 99
	avatar.mu.Unlock()
	rep = sendRPC(t, conn, 6, ret.Rpc_Move, &ret.Move_Request{Dx: 10})
	if rep.Code != 503 {
		t.Fatalf("expected 503 when Avatar rejects stale connGen, got %d", rep.Code)
	}
	avatar.mu.Lock()
	avatar.minGen = 1
	avatar.mu.Unlock()

	// 5. Invalidated / unavailable route returns 503 cleanly
	avatar.mu.Lock()
	avatar.routeDown = true
	avatar.mu.Unlock()
	rep = sendRPC(t, conn, 7, ret.Rpc_Move, &ret.Move_Request{Dx: 10})
	if rep.Code != 503 {
		t.Fatalf("expected 503 on route down, got %d", rep.Code)
	}

	// 6. Rollback mode (DirectMove: false) routes Move back through Player!
	local2 := &stubLocalAccount{}
	avatar2 := &stubDirectAvatar{epoch: 1}
	_, wssURL2 := startWSSGate(t, WSOptions{
		Verifier:     verifier,
		ServerID:     "s1",
		AllowGuest:   false,
		DirectMove:   false,
		LocalHandler: local2,
		LocalAvatar:  avatar2,
	})
	verifier.add("t-rollback", stubTicket{
		accountID: 802,
		sessionID: "sess_802",
		serverID:  "s1",
		expiresAt: time.Now().Add(time.Minute),
	})
	conn2 := dialWSS(t, wssURL2)
	_ = sendRPC(t, conn2, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-rollback"})
	_ = sendRPC(t, conn2, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001})
	if rep := sendRPC(t, conn2, 3, ret.Rpc_Move, &ret.Move_Request{Dx: 20}); rep.Code != 0 {
		t.Fatalf("rollback move failed: %d", rep.Code)
	}
	if avatar2.moves != 0 || local2.lastChar != 9001 {
		t.Fatalf("expected rollback Move via Player, avatarMoves=%d playerLastChar=%d", avatar2.moves, local2.lastChar)
	}
}

func BenchmarkMoveRoutingHopComparison(b *testing.B) {
	reqData, _ := proto.Marshal(&ret.Move_Request{Dx: 20})
	req := &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_Move), Data: reqData}
	avatar := &stubDirectAvatar{epoch: 1}
	local := &stubLocalAccount{}
	ctx := context.Background()

	b.Run("DirectGateToAvatar", func(b *testing.B) {
		wss := NewWebsocketServerWithOptions("/ws", "127.0.0.1", "0", WSOptions{DirectMove: true, LocalHandler: local, LocalAvatar: avatar})
		v := &VerifiedSession{AccountID: 1, CharacterID: 9001, ConnGen: 1}
		b.ResetTimer()
		for b.Loop() {
			_ = wss.dispatchLocalFormal(ctx, v, req)
		}
	})
	b.Run("ViaPlayerToAvatar", func(b *testing.B) {
		// Simulate the extra Player hop (envelope + unmarshal + avatar call)
		wss := NewWebsocketServerWithOptions("/ws", "127.0.0.1", "0", WSOptions{DirectMove: false, LocalHandler: &twoHopPlayer{avatar: avatar}})
		v := &VerifiedSession{AccountID: 1, CharacterID: 9001, ConnGen: 1}
		b.ResetTimer()
		for b.Loop() {
			_ = wss.dispatchLocalFormal(ctx, v, req)
		}
	})
}

type twoHopPlayer struct {
	avatar *stubDirectAvatar
}

func (p *twoHopPlayer) HandleAccount(context.Context, *pbi.AccountRPC) *pbi.AccountRPCReply {
	return nil
}

func (p *twoHopPlayer) HandleCharacter(ctx context.Context, rpc *pbi.CharacterRPC) *ret.ReplyPack {
	rawEnv, _ := proto.Marshal(rpc)
	var decoded pbi.CharacterRPC
	_ = proto.Unmarshal(rawEnv, &decoded)
	var input ret.Move_Request
	_ = proto.Unmarshal(decoded.Req.Data, &input)
	out, _ := p.avatar.HandleDirectMove(ctx, &pbi.SceneMove{Uid: uint64(decoded.CharacterId), Input: &input, Revision: 1, SpeedCm: 600, ConnGen: decoded.ConnGen})
	rawOut, _ := proto.Marshal(out)
	return &ret.ReplyPack{Sn: rpc.Req.Sn, RpcId: rpc.Req.RpcId, Data: rawOut}
}
