package internal

import (
	"errors"
	"testing"
)

func TestQuestKillDropRewardSaveAndIdempotentClaim(t *testing.T) {
	templates := map[uint64]ItemTemplate{
		501: {TemplateID: 501, Name: "Wolf Pelt", MaxStack: 10},
		601: {TemplateID: 601, Name: "Frontier Blade", Slot: SlotWeapon, MaxStack: 1, BonusAttack: 45, WeaponModel: 5},
	}
	defs := map[string]QuestDef{
		"q_frontier_hunt": {
			QuestID:            "q_frontier_hunt",
			Title:              "Clear Frontier Patrol",
			TargetNPCTemplate:  10,
			RequiredKills:      2,
			RewardGold:         500,
			RewardItemTemplate: 601,
			RewardItemCount:    1,
		},
	}
	inv := NewInventoryState(20, templates)
	ql := NewQuestLog(defs)

	// 1. Accept quest
	if _, err := ql.Accept("q_frontier_hunt"); err != nil {
		t.Fatal(err)
	}
	// Cannot claim before completion
	if err := ql.ClaimReward("q_frontier_hunt", inv, nil); !errors.Is(err, ErrQuestNotCompleted) {
		t.Fatalf("expected ErrQuestNotCompleted, got %v", err)
	}

	// 2. Kill #1 + duplicate replay of kill #1 -> only 1 drop, 1 kill counted!
	dropped1, comp1 := ql.RecordKill("kill-1", 10, 501, inv)
	dropped1Dup, comp1Dup := ql.RecordKill("kill-1", 10, 501, inv)
	if !dropped1 || dropped1Dup || len(comp1) != 0 || len(comp1Dup) != 0 {
		t.Fatalf("kill 1 dedupe failed: d1=%v d1dup=%v c1=%v", dropped1, dropped1Dup, comp1)
	}

	// 3. Kill #2 completes quest
	dropped2, comp2 := ql.RecordKill("kill-2", 10, 501, inv)
	if !dropped2 || len(comp2) != 1 || comp2[0] != "q_frontier_hunt" {
		t.Fatalf("kill 2 should complete quest: d2=%v c2=%v", dropped2, comp2)
	}

	// 4. Repeated ClaimReward retries (serialized in PlayerActor) -> EXACTLY ONE succeeds, gold granted ONCE!
	var gold int64
	claimedCount := 0
	for range 8 {
		if err := ql.ClaimReward("q_frontier_hunt", inv, func(g int64) { gold += g }); err == nil {
			claimedCount++
		} else if !errors.Is(err, ErrQuestAlreadyClaimed) {
			t.Fatalf("unexpected claim error: %v", err)
		}
	}
	if claimedCount != 1 || gold != 500 {
		t.Fatalf("claim idempotency violated: claimed=%d gold=%d", claimedCount, gold)
	}

	// 5. Persist & reload (reconnect) -> cannot re-claim reward or re-credit old kills!
	rawQ, err := ql.MarshalSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	rawInv, err := inv.MarshalSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	reloadedQ := NewQuestLog(defs)
	if err := reloadedQ.UnmarshalSnapshot(rawQ); err != nil {
		t.Fatal(err)
	}
	reloadedInv := NewInventoryState(20, templates)
	if err := reloadedInv.UnmarshalSnapshot(rawInv); err != nil {
		t.Fatal(err)
	}
	if err := reloadedQ.ClaimReward("q_frontier_hunt", reloadedInv, func(g int64) { gold += g }); !errors.Is(err, ErrQuestAlreadyClaimed) {
		t.Fatalf("expected ErrQuestAlreadyClaimed after reconnect, got %v", err)
	}
	if gold != 500 {
		t.Fatalf("gold duplicated after reconnect: %d", gold)
	}
}
