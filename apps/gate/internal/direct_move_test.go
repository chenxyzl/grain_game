package internal

import (
	"testing"
	"time"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/proto/gen/ret"
)

func TestGateDirectMoveRoutingGenerationAdmissionMigrationAndRollback(t *testing.T) {
	verifier := newStubTicketVerifier()
	st := &testClusterState{}
	avatar := &testAvatarState{epoch: 1}
	tg := startWSSGate(t, GateOptions{
		Verifier:   verifier,
		ServerID:   "s1",
		AllowGuest: false,
		DirectMove: true,
	},
		grain.WithKind(common.AccountKind, func() grain.Actor { return &testAccountActor{st: st} }),
		grain.WithKind(common.PlayerKind, func() grain.Actor { return &testPlayerActor{st: st} }),
		grain.WithKind(common.WorldScopedKind("s1", common.AvatarKind), func() grain.Actor { return &testAvatarActor{st: avatar} }),
	)
	verifier.add("t-direct", stubTicket{
		accountID: 801,
		sessionID: "sess_801",
		serverID:  "s1",
		expiresAt: time.Now().Add(time.Minute),
	})
	conn := dialWSS(t, tg.wssURL)
	if rep := sendRPC(t, conn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-direct"}); rep.Code != 0 {
		t.Fatalf("handshake failed: %d", rep.Code)
	}
	if rep := sendRPC(t, conn, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
		t.Fatalf("select failed: %d", rep.Code)
	}

	// 1. Move goes DIRECTLY to Grain AvatarKind (bypasses PlayerKind!), migrates across X<0!
	rep := sendRPC(t, conn, 3, ret.Rpc_Move, &ret.Move_Request{Dx: -100})
	if rep.Code != 0 {
		t.Fatalf("direct move failed: %d %s", rep.Code, rep.Msg)
	}
	var mv ret.Move_Reply
	_ = proto.Unmarshal(rep.Data, &mv)
	st.mu.Lock()
	playerLast := st.lastChar
	st.mu.Unlock()
	avatar.mu.Lock()
	avMoves := avatar.moves
	avatar.mu.Unlock()
	if mv.X != -100 || mv.Epoch != 2 || avMoves != 1 || playerLast != 0 {
		t.Fatalf("expected direct Avatar move bypassing Player, mv=%+v avatarMoves=%d playerLastChar=%d", &mv, avMoves, playerLast)
	}

	// 2. Low-frequency RPC (GetUserInfo) STILL goes through PlayerKind, not AvatarKind
	if rep := sendRPC(t, conn, 4, ret.Rpc_GetUserInfo, nil); rep.Code != 0 {
		t.Fatalf("expected GetUserInfo via Player, code=%d", rep.Code)
	}
	st.mu.Lock()
	playerLast = st.lastChar
	st.mu.Unlock()
	if playerLast != 9001 {
		t.Fatalf("expected GetUserInfo via Player, lastChar=%d", playerLast)
	}

	// 3. Admission denial propagates intact from AvatarKind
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

	// 4. Stale ConnGen rejected by AvatarKind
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

	// 6. Rollback mode (DirectMove: false) routes Move back through PlayerKind!
	st2 := &testClusterState{}
	avatar2 := &testAvatarState{epoch: 1}
	tg2 := startWSSGate(t, GateOptions{
		Verifier:   verifier,
		ServerID:   "s1",
		AllowGuest: false,
		DirectMove: false,
	},
		grain.WithKind(common.AccountKind, func() grain.Actor { return &testAccountActor{st: st2} }),
		grain.WithKind(common.PlayerKind, func() grain.Actor { return &testPlayerActor{st: st2} }),
		grain.WithKind(common.WorldScopedKind("s1", common.AvatarKind), func() grain.Actor { return &testAvatarActor{st: avatar2} }),
	)
	verifier.add("t-rollback", stubTicket{
		accountID: 802,
		sessionID: "sess_802",
		serverID:  "s1",
		expiresAt: time.Now().Add(time.Minute),
	})
	conn2 := dialWSS(t, tg2.wssURL)
	_ = sendRPC(t, conn2, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-rollback"})
	_ = sendRPC(t, conn2, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001})
	if rep := sendRPC(t, conn2, 3, ret.Rpc_Move, &ret.Move_Request{Dx: 20}); rep.Code != 0 {
		t.Fatalf("rollback move failed: %d", rep.Code)
	}
	st2.mu.Lock()
	last2 := st2.lastChar
	st2.mu.Unlock()
	avatar2.mu.Lock()
	avMoves2 := avatar2.moves
	avatar2.mu.Unlock()
	if avMoves2 != 0 || last2 != 9001 {
		t.Fatalf("expected rollback Move via Player, avatarMoves=%d playerLastChar=%d", avMoves2, last2)
	}
}
