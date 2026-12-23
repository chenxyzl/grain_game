package internal

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
)

func TestD05SeasonRankDuplicateReportRolloverAndRewardIdempotency(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	svc := NewSeasonRankService(nil, func() time.Time { return now })

	// 1. Report scores with duplicate reportID -> counted once
	s1, score1, app1 := svc.ReportScore("rep-1", 1001, 50)
	_, score1Dup, app1Dup := svc.ReportScore("rep-1", 1001, 50)
	if s1 != 1 || score1 != 50 || !app1 || app1Dup || score1Dup != 50 {
		t.Fatalf("duplicate report not deduped: s=%d sc=%d app=%v dup=%v", s1, score1, app1, app1Dup)
	}
	now = now.Add(time.Second)
	svc.ReportScore("rep-2", 1002, 120)

	// Active season cannot claim reward yet
	p1 := newBoundTestPlayer(1002, "Champion", 1, true)
	w := giface.GetMust[iface.IWallet](p1)
	if _, err := svc.ClaimSeasonReward(1, 1002, w); !errors.Is(err, ErrSeasonNotClosed) {
		t.Fatalf("expected ErrSeasonNotClosed, got %v", err)
	}

	// 2. Rollover season 1 -> 2
	closed, next := svc.RolloverSeason()
	if closed != 1 || next != 2 {
		t.Fatalf("rollover mismatch: closed=%d next=%d", closed, next)
	}
	if top2, err := svc.Top(2, 10); err != nil || len(top2) != 0 {
		t.Fatalf("season 2 must start empty: %+v %v", top2, err)
	}
	top1, err := svc.Top(1, 10)
	if err != nil || len(top1) != 2 || top1[0].CharacterID != 1002 || top1[1].CharacterID != 1001 {
		t.Fatalf("season 1 standings mismatch: %+v %v", top1, err)
	}

	// 3a. SeasonRankService concurrency check for #2 (1001) without sharing lock-free player wallet
	var claims1001 atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if reward, err := svc.ClaimSeasonReward(1, 1001, nil); err == nil && reward == 500 {
				claims1001.Add(1)
			}
		}()
	}
	wg.Wait()
	if claims1001.Load() != 1 {
		t.Fatalf("season service concurrent claim violated once-only invariant: claims=%d", claims1001.Load())
	}

	// 3b. Serialized PlayerActor reward claim for #1 (1002) -> succeeds EXACTLY ONCE, grants 1000 gold!
	claims1002 := 0
	for range 8 {
		if reward, err := svc.ClaimSeasonReward(1, 1002, w); err == nil && reward == 1000 {
			claims1002++
		} else if !errors.Is(err, ErrSeasonRewardClaimed) {
			t.Fatalf("unexpected claim error: %v", err)
		}
	}
	if claims1002 != 1 || w.Balance(iface.CurrencyGold) != 1000 {
		t.Fatalf("season reward idempotency violated: claims=%d gold=%d", claims1002, w.Balance(iface.CurrencyGold))
	}
}
