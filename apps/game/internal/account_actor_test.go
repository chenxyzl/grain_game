package internal

import (
	"context"
	"errors"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type fakeSpawner struct {
	mu           sync.Mutex
	inWorld      map[identity.CharacterID]bool
	leaveCalls   map[identity.CharacterID]int
	enterErr     error
	entryDenied  bool
}

func newFakeSpawner() *fakeSpawner {
	return &fakeSpawner{
		inWorld:    make(map[identity.CharacterID]bool),
		leaveCalls: make(map[identity.CharacterID]int),
	}
}

func (f *fakeSpawner) EnterWorld(_ context.Context, charID identity.CharacterID, _ uint32, _ int64, _ SpawnTarget) (*ret.Move_Reply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enterErr != nil {
		// Simulate partial entity creation before returning error so we verify cleanup runs!
		f.inWorld[charID] = true
		return nil, f.enterErr
	}
	f.inWorld[charID] = true
	return &ret.Move_Reply{X: 0, Y: 0, Epoch: 1, EntryDenied: f.entryDenied, WorldHalfCm: 6400}, nil
}

func (f *fakeSpawner) LeaveWorld(_ context.Context, charID identity.CharacterID, _ int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.inWorld, charID)
	f.leaveCalls[charID]++
	return nil
}

func mustMarshal(t *testing.T, msg proto.Message) []byte {
	t.Helper()
	if msg == nil {
		return nil
	}
	b, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAccountCharacterLifecycleIdempotencyOwnershipAndCleanup(t *testing.T) {
	store := NewMemoryCharacterStore()
	spawner := newFakeSpawner()
	svc := NewAccountService(store, spawner)
	ctx := context.Background()

	// 1. Empty character list for account 100
	rep := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 100,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_ListCharacters)},
	})
	if rep.Reply.Code != 0 {
		t.Fatalf("list failed: %+v", rep.Reply)
	}
	var listOut ret.ListCharacters_Reply
	_ = proto.Unmarshal(rep.Reply.Data, &listOut)
	if len(listOut.Characters) != 0 {
		t.Fatalf("expected 0 characters, got %d", len(listOut.Characters))
	}

	// 2. Reject invalid character name
	rep = svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 100,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 2, RpcId: int32(ret.Rpc_CreateCharacter), Data: mustMarshal(t, &ret.CreateCharacter_Request{Name: "A"})},
	})
	if rep.Reply.Code != 400 {
		t.Fatalf("expected 400 for short name, got %d", rep.Reply.Code)
	}

	// 3. Create character with idempotency request_id -> retry returns SAME character ID
	createReq := mustMarshal(t, &ret.CreateCharacter_Request{Name: "HeroOne", RequestId: "req-1"})
	rep1 := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 100,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 3, RpcId: int32(ret.Rpc_CreateCharacter), Data: createReq},
	})
	if rep1.Reply.Code != 0 {
		t.Fatalf("create failed: %+v", rep1.Reply)
	}
	var c1 ret.CreateCharacter_Reply
	_ = proto.Unmarshal(rep1.Reply.Data, &c1)

	repRetry := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 100,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 4, RpcId: int32(ret.Rpc_CreateCharacter), Data: createReq},
	})
	if repRetry.Reply.Code != 0 {
		t.Fatalf("idempotent retry failed: %+v", repRetry.Reply)
	}
	var c1Retry ret.CreateCharacter_Reply
	_ = proto.Unmarshal(repRetry.Reply.Data, &c1Retry)
	if c1.Character.CharacterId != c1Retry.Character.CharacterId {
		t.Fatalf("idempotent retry created duplicate character: %d vs %d", c1.Character.CharacterId, c1Retry.Character.CharacterId)
	}

	// 4. Reusing same request_id with DIFFERENT name returns 409 conflict
	repConflict := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 100,
		ServerId:  "s1",
		Req: &ret.ReqPack{Sn: 5, RpcId: int32(ret.Rpc_CreateCharacter), Data: mustMarshal(t, &ret.CreateCharacter_Request{
			Name:      "DifferentName",
			RequestId: "req-1",
		})},
	})
	if repConflict.Reply.Code != 409 {
		t.Fatalf("expected 409 on request_id conflict, got %d", repConflict.Reply.Code)
	}

	// 5. Cross-account select is rejected with 403 and never touches spawner
	selectC1 := mustMarshal(t, &ret.SelectCharacter_Request{CharacterId: c1.Character.CharacterId})
	repWrongOwner := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 200,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 6, RpcId: int32(ret.Rpc_SelectCharacter), Data: selectC1},
	})
	if repWrongOwner.Reply.Code != 403 || repWrongOwner.BoundCharacterId != 0 {
		t.Fatalf("expected 403 for cross-account select, got %+v", repWrongOwner)
	}

	// 6. Wrong server select is rejected with 403
	repWrongSrv := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 100,
		ServerId:  "s2",
		Req:       &ret.ReqPack{Sn: 7, RpcId: int32(ret.Rpc_SelectCharacter), Data: selectC1},
	})
	if repWrongSrv.Reply.Code != 403 || repWrongSrv.BoundCharacterId != 0 {
		t.Fatalf("expected 403 for wrong-server select, got %+v", repWrongSrv)
	}

	// 7. Spawn error triggers LeaveWorld cleanup and keeps character unbound
	charID := identity.CharacterID(c1.Character.CharacterId)
	spawner.enterErr = errors.New("region unavailable")
	repFail := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 100,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 8, RpcId: int32(ret.Rpc_SelectCharacter), Data: selectC1},
	})
	if repFail.Reply.Code != 503 || repFail.BoundCharacterId != 0 || spawner.inWorld[charID] || spawner.leaveCalls[charID] != 1 {
		t.Fatalf("spawn failure cleanup failed: rep=%+v inWorld=%v leaves=%d", repFail, spawner.inWorld[charID], spawner.leaveCalls[charID])
	}
	spawner.enterErr = nil

	// 8. EntryDenied spawn triggers LeaveWorld cleanup
	spawner.entryDenied = true
	repDenied := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 100,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 9, RpcId: int32(ret.Rpc_SelectCharacter), Data: selectC1},
	})
	if repDenied.Reply.Code != 503 || repDenied.BoundCharacterId != 0 || spawner.inWorld[charID] || spawner.leaveCalls[charID] != 2 {
		t.Fatalf("entry denied cleanup failed: rep=%+v inWorld=%v leaves=%d", repDenied, spawner.inWorld[charID], spawner.leaveCalls[charID])
	}
	spawner.entryDenied = false

	// 9. Post-spawn bind failure triggers LeaveWorld cleanup
	svc.postSpawn = func(identity.CharacterID) error { return errors.New("bind aborted") }
	repBindFail := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 100,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 10, RpcId: int32(ret.Rpc_SelectCharacter), Data: selectC1},
	})
	if repBindFail.Reply.Code != 503 || repBindFail.BoundCharacterId != 0 || spawner.inWorld[charID] || spawner.leaveCalls[charID] != 3 {
		t.Fatalf("post-spawn failure cleanup failed: rep=%+v inWorld=%v leaves=%d", repBindFail, spawner.inWorld[charID], spawner.leaveCalls[charID])
	}
	svc.postSpawn = nil

	// 10. Retry SelectCharacter now succeeds and binds character
	repOK := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 100,
		ServerId:  "s1",
		Req:       &ret.ReqPack{Sn: 11, RpcId: int32(ret.Rpc_SelectCharacter), Data: selectC1},
	})
	if repOK.Reply.Code != 0 || repOK.BoundCharacterId != int64(charID) || !spawner.inWorld[charID] {
		t.Fatalf("select failed after cleanup: %+v", repOK)
	}
	var selOut ret.SelectCharacter_Reply
	_ = proto.Unmarshal(repOK.Reply.Data, &selOut)
	if selOut.Character.Name != "HeroOne" || selOut.Spawn == nil || selOut.Spawn.WorldHalfCm != 6400 {
		t.Fatalf("unexpected select reply: %+v", &selOut)
	}

	// 11. Selecting again while already bound is rejected
	repDupSel := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId:        100,
		ServerId:         "s1",
		BoundCharacterId: int64(charID),
		Req:              &ret.ReqPack{Sn: 12, RpcId: int32(ret.Rpc_SelectCharacter), Data: selectC1},
	})
	if repDupSel.Reply.Code != 400 {
		t.Fatalf("expected 400 when already bound, got %d", repDupSel.Reply.Code)
	}

	// 12. LeaveWorld cleanly removes entity and unbinds
	repLeave := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId:        100,
		ServerId:         "s1",
		BoundCharacterId: int64(charID),
		Req:              &ret.ReqPack{Sn: 13, RpcId: int32(ret.Rpc_LeaveWorld)},
	})
	if repLeave.Reply.Code != 0 || !repLeave.LeftWorld || spawner.inWorld[charID] {
		t.Fatalf("leave world failed: %+v inWorld=%v", repLeave, spawner.inWorld[charID])
	}
}
