package internal

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pbi "grain_game/proto/gen/inner"
)

func TestD01WalletMountsAndAchievements(t *testing.T) {
	w := NewWallet()
	if _, err := w.Credit("tx-1", CurrencyGold, 1000); err != nil {
		t.Fatal(err)
	}
	// Duplicate credit tx-1 is idempotent
	if bal, err := w.Credit("tx-1", CurrencyGold, 1000); err != nil || bal != 1000 {
		t.Fatalf("duplicate credit broke balance: %d %v", bal, err)
	}
	// Concurrent debits of 200 each from 1000 -> EXACTLY 5 succeed, balance stays 0 (never negative!)
	var okDebits atomic.Int32
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := w.Debit("debit-"+string(rune('a'+i)), CurrencyGold, 200); err == nil {
				okDebits.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if okDebits.Load() != 5 || w.Balance(CurrencyGold) != 0 {
		t.Fatalf("wallet consistency violated: okDebits=%d balance=%d", okDebits.Load(), w.Balance(CurrencyGold))
	}

	// Mount speed bonus syncs to Avatar, dismount restores base speed
	mounts := NewMountManager(map[uint32]MountDef{1: {MountID: 1, Name: "Warhorse", SpeedBonusCm: 350}})
	base := DefaultAttrProfile()
	syncer := NewAttrSyncer(10, base)
	var avatarSpeed uint32
	push := func(_ context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
		avatarSpeed = snap.SpeedCm
		return &pbi.AttrSyncReply{Applied: true, Revision: snap.Revision, CurrentHp: 1000}, nil
	}
	if _, err := mounts.MountAndSync(context.Background(), 1, base, syncer, push); !errors.Is(err, ErrMountNotOwned) {
		t.Fatalf("expected ErrMountNotOwned, got %v", err)
	}
	_ = mounts.Unlock(1)
	if _, err := mounts.MountAndSync(context.Background(), 1, base, syncer, push); err != nil || avatarSpeed != 950 {
		t.Fatalf("mount speed sync failed: speed=%d err=%v", avatarSpeed, err)
	}
	if _, err := mounts.DismountAndSync(context.Background(), base, syncer, push); err != nil || avatarSpeed != 600 {
		t.Fatalf("dismount speed sync failed: speed=%d err=%v", avatarSpeed, err)
	}

	// Achievement unlocks EXACTLY ONCE under concurrency and credits reward gold once
	ach := NewAchievementTracker(map[string]AchievementDef{"first_cross": {ID: "first_cross", Title: "Border Walker", RewardGold: 250}})
	var unlocked atomic.Int32
	now := time.Now().UTC()
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, err := ach.Unlock("first_cross", w, now); err == nil && ok {
				unlocked.Add(1)
			}
		}()
	}
	wg.Wait()
	if unlocked.Load() != 1 || w.Balance(CurrencyGold) != 250 {
		t.Fatalf("achievement unlock violated once-only invariant: unlocked=%d gold=%d", unlocked.Load(), w.Balance(CurrencyGold))
	}
}
