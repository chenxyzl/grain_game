package internal

import (
	"context"
	"errors"
	"testing"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/game/internal/impl/quest"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
)

func TestQuestKillDropRewardSaveAndIdempotentClaim(t *testing.T) {
	templates := map[uint64]iface.ItemTemplate{
		iface.TplWolfPelt:           {TemplateID: iface.TplWolfPelt, Name: "Wolf Pelt", BagType: iface.BagMaterial, MaxStack: 10},
		iface.TplFrontierGreatsword: {TemplateID: iface.TplFrontierGreatsword, Name: "Frontier Blade", BagType: iface.BagMain, Slot: iface.SlotWeapon, MaxStack: 1, BonusAttack: 45, WeaponModel: 5},
	}
	defs := map[string]iface.QuestDef{
		"q_frontier_hunt": {
			QuestID:            "q_frontier_hunt",
			Title:              "Clear Frontier Patrol",
			TargetNPCTemplate:  10,
			RequiredKills:      2,
			RewardGold:         500,
			RewardItemTemplate: iface.TplFrontierGreatsword,
			RewardItemCount:    1,
		},
	}
	store := NewMemoryCharacterStore()
	ctx := context.Background()
	created, err := store.Create(ctx, 200, "s1", "QuestHero", "req-q-1")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(created.GetId())
	created.SetStarterInit(true)
	_, _ = store.SaveCharacterDirty(ctx, created, created.GetSaveVersion())

	p := newCustomBagTestPlayer(charID, 20, templates)
	cache := NewCharacterCache(store, 200, charID)
	if _, err := cache.Load(ctx); err != nil {
		t.Fatal(err)
	}
	p.loaded = false
	p.BindCharacter(cache)

	ql := giface.GetMust[iface.IQuest](p).(*quest.Quest)
	ql.QuestDefs = defs
	w := giface.GetMust[iface.IWallet](p)

	// 1. Accept quest
	if _, err := ql.Accept("q_frontier_hunt"); err != nil {
		t.Fatal(err)
	}
	if _, err := ql.ClaimReward("q_frontier_hunt"); !errors.Is(err, iface.ErrQuestNotCompleted) {
		t.Fatalf("expected ErrQuestNotCompleted, got %v", err)
	}

	// 2. Kill #1 + duplicate replay of kill #1 -> only 1 drop, 1 kill counted!
	dropped1, comp1 := ql.RecordKill("kill-1", 10, iface.TplWolfPelt)
	dropped1Dup, comp1Dup := ql.RecordKill("kill-1", 10, iface.TplWolfPelt)
	if !dropped1 || dropped1Dup || len(comp1) != 0 || len(comp1Dup) != 0 {
		t.Fatalf("kill 1 dedupe failed: d1=%v d1dup=%v c1=%v", dropped1, dropped1Dup, comp1)
	}

	// 3. Kill #2 completes quest
	dropped2, comp2 := ql.RecordKill("kill-2", 10, iface.TplWolfPelt)
	if !dropped2 || len(comp2) != 1 || comp2[0] != "q_frontier_hunt" {
		t.Fatalf("kill 2 should complete quest: d2=%v c2=%v", dropped2, comp2)
	}

	// 4. Repeated ClaimReward retries -> EXACTLY ONE succeeds, gold granted ONCE!
	claimedCount := 0
	for range 8 {
		if _, err := ql.ClaimReward("q_frontier_hunt"); err == nil {
			claimedCount++
		} else if !errors.Is(err, iface.ErrQuestAlreadyClaimed) {
			t.Fatalf("unexpected claim error: %v", err)
		}
	}
	if claimedCount != 1 || w.Balance(iface.CurrencyGold) != 500 {
		t.Fatalf("claim idempotency violated: claimed=%d gold=%d", claimedCount, w.Balance(iface.CurrencyGold))
	}

	// 5. Persist & reload (reconnect) -> cannot re-claim reward or re-credit old kills!
	if err := p.Save(ctx, SaveDirty); err != nil {
		t.Fatal(err)
	}
	p2 := newCustomBagTestPlayer(charID, 20, templates)
	cache2 := NewCharacterCache(store, 200, charID)
	if _, err := cache2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	p2.loaded = false
	p2.BindCharacter(cache2)
	ql2 := giface.GetMust[iface.IQuest](p2).(*quest.Quest)
	ql2.QuestDefs = defs
	w2 := giface.GetMust[iface.IWallet](p2)

	if _, err := ql2.ClaimReward("q_frontier_hunt"); !errors.Is(err, iface.ErrQuestAlreadyClaimed) {
		t.Fatalf("expected ErrQuestAlreadyClaimed after reconnect, got %v", err)
	}
	if w2.Balance(iface.CurrencyGold) != 500 {
		t.Fatalf("gold duplicated after reconnect: %d", w2.Balance(iface.CurrencyGold))
	}
}
