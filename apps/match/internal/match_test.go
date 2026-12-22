package match

import (
	"errors"
	"testing"
	"time"

	"grain_game/apps/shared/world"
)

func TestD03MatchCancelTimeoutDisconnectSettlementAndRecycle(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	mgr := world.NewInstanceManager(func() time.Time { return now })
	mgr.RegisterMap(world.MapTemplate{MapID: "arena_1", Name: "Arena", HalfCm: 6400, MaxPlayers: 4, IsInstance: true})
	mgr.RegisterMap(world.MapTemplate{MapID: "crypt_1", Name: "Crypt", HalfCm: 6400, MaxPlayers: 4, IsInstance: true})

	svc := NewMatchService(mgr, "w1", 10*time.Second, func() time.Time { return now })

	// 1. Cancel before match formed
	if m, err := svc.Enqueue(1, ModeArena, "arena_1"); err != nil || m != nil {
		t.Fatalf("enqueue 1 failed: %+v %v", m, err)
	}
	if err := svc.CancelQueue(1); err != nil {
		t.Fatal(err)
	}
	if err := svc.CancelQueue(1); !errors.Is(err, ErrNotQueued) {
		t.Fatalf("expected ErrNotQueued, got %v", err)
	}

	// 2. Queue timeout sweep removes stale waiters
	_, _ = svc.Enqueue(2, ModeArena, "arena_1")
	now = now.Add(11 * time.Second)
	if expired := svc.SweepTimeouts(); len(expired) != 1 || expired[0] != 2 {
		t.Fatalf("expected player 2 timed out, got %v", expired)
	}

	// 3. Disconnect removes queued player cleanly
	_, _ = svc.Enqueue(3, ModeDungeon, "crypt_1")
	svc.OnDisconnect(3)
	if err := svc.CancelQueue(3); !errors.Is(err, ErrNotQueued) {
		t.Fatal("disconnected player should be removed from queue")
	}

	// 4. Form Arena match -> isolated instance created -> settle once -> instance recycled!
	_, _ = svc.Enqueue(10, ModeArena, "arena_1")
	rec, err := svc.Enqueue(11, ModeArena, "arena_1")
	if err != nil || rec == nil || rec.Status != MatchActive {
		t.Fatalf("match formation failed: %+v %v", rec, err)
	}
	if inst, ok := mgr.GetInstance("w1", rec.SceneID); !ok || inst.EntityCount() != 2 {
		t.Fatalf("expected active instance with 2 players, ok=%v", ok)
	}
	settled, err := svc.SettleMatch(rec.MatchID, 10)
	if err != nil || settled.Status != MatchSettled || settled.Winner != 10 {
		t.Fatalf("settlement failed: %+v %v", settled, err)
	}
	// Duplicate settle rejected
	if _, err := svc.SettleMatch(rec.MatchID, 11); !errors.Is(err, ErrAlreadySettled) {
		t.Fatalf("expected ErrAlreadySettled, got %v", err)
	}
	// Recycled instance no longer exists!
	if _, ok := mgr.GetInstance("w1", rec.SceneID); ok {
		t.Fatal("match instance was not recycled after settlement")
	}

	// 5. All players disconnecting from an active Dungeon cancels & recycles its instance!
	_, _ = svc.Enqueue(20, ModeDungeon, "crypt_1")
	dRec, err := svc.Enqueue(21, ModeDungeon, "crypt_1")
	if err != nil || dRec == nil {
		t.Fatalf("dungeon match failed: %v", err)
	}
	svc.OnDisconnect(20)
	svc.OnDisconnect(21)
	if _, ok := mgr.GetInstance("w1", dRec.SceneID); ok {
		t.Fatal("abandoned dungeon instance was not recycled")
	}
}
