package internal

import (
	"context"
	"errors"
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
	// Serialized debits of 200 each from 1000 (as processed by PlayerActor) -> EXACTLY 5 succeed, balance never goes negative!
	okDebits := 0
	for i := range 10 {
		if _, err := w.Debit("debit-"+string(rune('a'+i)), CurrencyGold, 200); err == nil {
			okDebits++
		} else if !errors.Is(err, ErrInsufficientFunds) {
			t.Fatalf("unexpected debit error: %v", err)
		}
	}
	if okDebits != 5 || w.Balance(CurrencyGold) != 0 {
		t.Fatalf("wallet consistency violated: okDebits=%d balance=%d", okDebits, w.Balance(CurrencyGold))
	}
	// Replaying an already-applied debit txID is idempotent and does not error or double-debit
	if bal, err := w.Debit("debit-a", CurrencyGold, 200); err != nil || bal != 0 {
		t.Fatalf("duplicate debit replay failed: bal=%d err=%v", bal, err)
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

	// Achievement unlocks EXACTLY ONCE across repeated unlock attempts and credits reward gold once
	ach := NewAchievementTracker(map[string]AchievementDef{"first_cross": {ID: "first_cross", Title: "Border Walker", RewardGold: 250}})
	unlocked := 0
	now := time.Now().UTC()
	for range 12 {
		if ok, err := ach.Unlock("first_cross", w, now); err == nil && ok {
			unlocked++
		} else if !errors.Is(err, ErrAchievementUnlocked) {
			t.Fatalf("unexpected achievement unlock error: %v", err)
		}
	}
	if unlocked != 1 || w.Balance(CurrencyGold) != 250 {
		t.Fatalf("achievement unlock violated once-only invariant: unlocked=%d gold=%d", unlocked, w.Balance(CurrencyGold))
	}
}
