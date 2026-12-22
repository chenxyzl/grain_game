package internal

import (
	"context"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type genSpawner struct {
	mu          sync.Mutex
	inWorld     map[identity.CharacterID]int
	enterCalls  map[identity.CharacterID]int
	leaveCalls  map[identity.CharacterID]int
	lastGen     map[identity.CharacterID]int64
}

func newGenSpawner() *genSpawner {
	return &genSpawner{
		inWorld:    make(map[identity.CharacterID]int),
		enterCalls: make(map[identity.CharacterID]int),
		leaveCalls: make(map[identity.CharacterID]int),
		lastGen:    make(map[identity.CharacterID]int64),
	}
}

func (g *genSpawner) EnterWorld(_ context.Context, charID identity.CharacterID, _ uint32, connGen int64, _ SpawnTarget) (*ret.Move_Reply, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if connGen > 0 && connGen < g.lastGen[charID] {
		return nil, errStaleConnGen
	}
	if connGen > g.lastGen[charID] {
		g.lastGen[charID] = connGen
	}
	g.inWorld[charID] = 1 // single entity per character, never duplicated!
	g.enterCalls[charID]++
	return &ret.Move_Reply{X: 120, Y: -80, Epoch: 2, Radius: 40, WorldHalfCm: 6400}, nil
}

func (g *genSpawner) LeaveWorld(_ context.Context, charID identity.CharacterID, connGen int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if connGen > 0 && connGen < g.lastGen[charID] {
		return errStaleConnGen
	}
	delete(g.inWorld, charID)
	g.leaveCalls[charID]++
	return nil
}

func TestSingleOnlineCharacterEvictionLeaseAndGraceReconnect(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var kicked []int64
	online := NewOnlineSessionManager(OnlineOptions{
		LeaseTTL:    30 * time.Second,
		GracePeriod: 20 * time.Second,
		Now:         func() time.Time { return now },
		OnKick: func(_ identity.AccountID, newGen int64, _ string) {
			kicked = append(kicked, newGen)
		},
	})
	store := NewMemoryCharacterStore()
	spawner := newGenSpawner()
	svc := NewAccountServiceWithOnline(store, spawner, online)
	ctx := context.Background()

	// Create 2 characters for account 77
	cA, err := store.Create(ctx, 77, "s1", "Alpha", "rA")
	if err != nil {
		t.Fatal(err)
	}
	cB, err := store.Create(ctx, 77, "s1", "Beta", "rB")
	if err != nil {
		t.Fatal(err)
	}
	idA := identity.CharacterID(cA.GetId())
	idB := identity.CharacterID(cB.GetId())

	// 1. ConnGen 1 selects Alpha
	rep := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 77, SessionId: "s1", ConnGen: 1, ServerId: "s1",
		Req: &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_SelectCharacter), Data: mustMarshal(t, &ret.SelectCharacter_Request{CharacterId: int64(idA)})},
	})
	if rep.Reply.Code != 0 || rep.BoundCharacterId != int64(idA) {
		t.Fatalf("conn1 select Alpha failed: %+v", rep)
	}
	if err := online.CheckWrite(77, idA, 1); err != nil {
		t.Fatalf("conn1 write should succeed: %v", err)
	}

	// 2. ConnGen 2 (顶号) selects Beta -> kicks conn1, leaves Alpha, spawns Beta!
	rep = svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 77, SessionId: "s2", ConnGen: 2, ServerId: "s1",
		Req: &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_SelectCharacter), Data: mustMarshal(t, &ret.SelectCharacter_Request{CharacterId: int64(idB)})},
	})
	if rep.Reply.Code != 0 || rep.BoundCharacterId != int64(idB) {
		t.Fatalf("conn2 select Beta failed: %+v", rep)
	}
	if len(kicked) != 1 || kicked[0] != 2 {
		t.Fatalf("expected kick notification for gen 2, got %v", kicked)
	}
	if spawner.inWorld[idA] != 0 || spawner.inWorld[idB] != 1 {
		t.Fatalf("expected only Beta in world, got A=%d B=%d", spawner.inWorld[idA], spawner.inWorld[idB])
	}

	// 3. Stale ConnGen 1 CANNOT write, CANNOT leave, and delayed disconnect CANNOT clear ConnGen 2!
	if err := online.CheckWrite(77, idA, 1); err == nil {
		t.Fatal("stale conn1 must not write")
	}
	if err := online.CheckWrite(77, idB, 1); err == nil {
		t.Fatal("stale conn1 must not write Beta")
	}
	staleLeave := svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 77, SessionId: "s1", ConnGen: 1, ServerId: "s1", BoundCharacterId: int64(idB),
		Req: &ret.ReqPack{Sn: 2, RpcId: int32(ret.Rpc_LeaveWorld)},
	})
	if staleLeave.Reply.Code != 409 {
		t.Fatalf("expected 409 on stale leave, got %d", staleLeave.Reply.Code)
	}
	if online.OnDisconnect(77, idA, 1) || online.OnDisconnect(77, idB, 1) {
		t.Fatal("delayed disconnect from stale conn1 must be ignored")
	}
	if err := online.CheckWrite(77, idB, 2); err != nil {
		t.Fatalf("conn2 must remain unaffected by conn1 delayed exit: %v", err)
	}

	// 4. ConnGen 2 disconnects -> enters 20s grace period; Avatar stays in world!
	if !online.OnDisconnect(77, idB, 2) {
		t.Fatal("conn2 disconnect should enter grace period")
	}
	now = now.Add(10 * time.Second)
	if released := online.SweepExpired(ctx, spawner); len(released) != 0 || spawner.inWorld[idB] != 1 {
		t.Fatalf("expected Beta kept alive during grace period, released=%v", released)
	}

	// 5. Reconnect within grace period with ConnGen 3 selecting Beta -> reuses Avatar, NO LeaveWorld called, NO duplicate entity!
	leavesBefore := spawner.leaveCalls[idB]
	rep = svc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 77, SessionId: "s3", ConnGen: 3, ServerId: "s1",
		Req: &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_SelectCharacter), Data: mustMarshal(t, &ret.SelectCharacter_Request{CharacterId: int64(idB)})},
	})
	if rep.Reply.Code != 0 || spawner.leaveCalls[idB] != leavesBefore || spawner.inWorld[idB] != 1 {
		t.Fatalf("expected Avatar reuse on grace reconnect, rep=%+v leaves=%d", rep, spawner.leaveCalls[idB])
	}
	var selOut ret.SelectCharacter_Reply
	_ = proto.Unmarshal(rep.Reply.Data, &selOut)
	if selOut.Spawn == nil || selOut.Spawn.X != 120 || selOut.Spawn.Y != -80 {
		t.Fatalf("expected restored position on reconnect, got %+v", selOut.Spawn)
	}

	// 6. Lease renewal succeeds for gen 3, fails for stale gen 2
	if _, err := online.RenewLease(77, idB, 2); err == nil {
		t.Fatal("stale gen 2 lease renew must fail")
	}
	now = now.Add(20 * time.Second)
	if _, err := online.RenewLease(77, idB, 3); err != nil {
		t.Fatalf("valid gen 3 lease renew failed: %v", err)
	}

	// 7. Disconnect and let grace period expire -> SweepExpired releases Avatar!
	if !online.OnDisconnect(77, idB, 3) {
		t.Fatal("conn3 disconnect should enter grace")
	}
	now = now.Add(25 * time.Second)
	released := online.SweepExpired(ctx, spawner)
	if len(released) != 1 || released[0] != idB || spawner.inWorld[idB] != 0 {
		t.Fatalf("expected Beta released after grace expiry, released=%v inWorld=%d", released, spawner.inWorld[idB])
	}
}
