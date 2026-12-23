package internal

import (
	"context"
	"errors"
	"testing"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/game/internal/impl/achievement"
	"grain_game/apps/game/internal/impl/mount"
	"grain_game/apps/shared/giface"
	pbi "grain_game/proto/gen/inner"
)

func TestD01WalletMountsAndAchievements(t *testing.T) {
	p := newBoundTestPlayer(10, "ProgHero", 1, true)
	w := giface.GetMust[iface.IWallet](p)
	mounts := giface.GetMust[iface.IMount](p).(*mount.Mount)
	mounts.MountDefs = map[uint32]iface.MountDef{1: {MountID: 1, Name: "Warhorse", SpeedBonusCm: 350}}
	ach := giface.GetMust[iface.IAchievement](p).(*achievement.Achievement)
	ach.AchievementDefs = map[string]iface.AchievementDef{"first_cross": {ID: "first_cross", Title: "Border Walker", RewardGold: 250}}
	attrMod := giface.GetMust[iface.IAttr](p)

	if _, err := w.Credit("tx-1", iface.CurrencyGold, 1000); err != nil {
		t.Fatal(err)
	}
	// Duplicate credit tx-1 is idempotent
	if bal, err := w.Credit("tx-1", iface.CurrencyGold, 1000); err != nil || bal != 1000 {
		t.Fatalf("duplicate credit broke balance: %d %v", bal, err)
	}
	// Serialized debits of 200 each from 1000 -> EXACTLY 5 succeed, balance never goes negative!
	okDebits := 0
	for i := range 10 {
		if _, err := w.Debit("debit-"+string(rune('a'+i)), iface.CurrencyGold, 200); err == nil {
			okDebits++
		} else if !errors.Is(err, iface.ErrInsufficientFunds) {
			t.Fatalf("unexpected debit error: %v", err)
		}
	}
	if okDebits != 5 || w.Balance(iface.CurrencyGold) != 0 {
		t.Fatalf("wallet consistency violated: okDebits=%d balance=%d", okDebits, w.Balance(iface.CurrencyGold))
	}
	if bal, err := w.Debit("debit-a", iface.CurrencyGold, 200); err != nil || bal != 0 {
		t.Fatalf("duplicate debit replay failed: bal=%d err=%v", bal, err)
	}

	// Mount speed bonus syncs to Avatar, dismount restores base speed
	var avatarSpeed uint32
	push := func(_ context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
		avatarSpeed = snap.SpeedCm
		return &pbi.AttrSyncReply{Applied: true, Revision: snap.Revision, CurrentHp: 1000}, nil
	}
	if _, err := mounts.Mount(1); !errors.Is(err, iface.ErrMountNotOwned) {
		t.Fatalf("expected ErrMountNotOwned, got %v", err)
	}
	if err := mounts.Unlock(1); err != nil {
		t.Fatal(err)
	}
	if _, err := mounts.Mount(1); err != nil {
		t.Fatal(err)
	}
	attrMod.Recompute(0, false)
	if _, err := attrMod.SyncWithRetry(context.Background(), 3, time.Millisecond, push); err != nil || avatarSpeed != 950 {
		t.Fatalf("mount speed sync failed: speed=%d err=%v", avatarSpeed, err)
	}
	mounts.Dismount()
	attrMod.Recompute(0, false)
	if _, err := attrMod.SyncWithRetry(context.Background(), 3, time.Millisecond, push); err != nil || avatarSpeed != 600 {
		t.Fatalf("dismount speed sync failed: speed=%d err=%v", avatarSpeed, err)
	}

	// Achievement unlocks EXACTLY ONCE across repeated attempts and credits reward gold once
	unlocked := 0
	now := time.Now().UTC()
	for range 12 {
		if ok, err := ach.Unlock("first_cross", now); err == nil && ok {
			unlocked++
		} else if !errors.Is(err, iface.ErrAchievementUnlocked) {
			t.Fatalf("unexpected achievement unlock error: %v", err)
		}
	}
	if unlocked != 1 || w.Balance(iface.CurrencyGold) != 250 {
		t.Fatalf("achievement unlock violated once-only invariant: unlocked=%d gold=%d", unlocked, w.Balance(iface.CurrencyGold))
	}
}
