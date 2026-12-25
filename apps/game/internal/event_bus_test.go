package internal

import (
	"slices"
	"testing"
	"time"

	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
)

func TestPlayerEventBusLifecycleFreezeAndDomainFlows(t *testing.T) {
	p := NewPlayer()

	var (
		itemEvents     []iface.EventItemChanged
		currencyEvents []iface.EventCurrencyChanged
		equipEvents    []iface.EventEquipChanged
		mountEvents    []iface.EventMountChanged
		completed      []string
		claimed        []iface.EventQuestClaimed
		unlocked       []string
	)
	// Subscribe custom observers before BindCharacter/InitModules freezes the EventBus.
	giface.Subscribe(p, func(ev iface.EventItemChanged) { itemEvents = append(itemEvents, ev) })
	giface.Subscribe(p, func(ev iface.EventCurrencyChanged) { currencyEvents = append(currencyEvents, ev) })
	giface.Subscribe(p, func(ev iface.EventEquipChanged) { equipEvents = append(equipEvents, ev) })
	giface.Subscribe(p, func(ev iface.EventMountChanged) { mountEvents = append(mountEvents, ev) })
	giface.Subscribe(p, func(ev iface.EventQuestCompleted) { completed = append(completed, ev.QuestID) })
	giface.Subscribe(p, func(ev iface.EventQuestClaimed) { claimed = append(claimed, ev) })
	giface.Subscribe(p, func(ev iface.EventAchievementUnlocked) { unlocked = append(unlocked, ev.AchievementID) })

	ch := new(model.Character)
	ch.SetId(7701)
	ch.SetOwner(7701)
	ch.SetSchema(characterSchema)
	ch.SetSaveVersion(1)
	ch.EnsureBase().SetName("EventHero")
	ch.CleanDirty()
	cache := NewCharacterCache(nil, 7701, 7701)
	cache.Bind(ch)
	if !p.BindCharacter(cache) {
		t.Fatal("expected initial BindCharacter to report isNew=true")
	}

	// EventBus must be frozen once InitModules/BindCharacter finishes.
	if !p.EventBus().IsFrozen() {
		t.Fatal("expected Player EventBus to be frozen after InitModules")
	}
	var subscribePanicked bool
	func() {
		defer func() {
			if recover() != nil {
				subscribePanicked = true
			}
		}()
		giface.Subscribe(p, func(iface.EventLogin) {})
	}()
	if !subscribePanicked {
		t.Fatal("expected subscribing after InitModules to panic")
	}

	bagMod := giface.GetMust[iface.IBag](p)
	equipMod := giface.GetMust[iface.IEquip](p)
	questMod := giface.GetMust[iface.IQuest](p)
	mountMod := giface.GetMust[iface.IMount](p)
	walletMod := giface.GetMust[iface.IWallet](p)
	achMod := giface.GetMust[iface.IAchievement](p)

	// 1. Equip starter sword -> emits EventEquipChanged -> Achievement auto-unlocks first_equip (+100 gold).
	var swordUID identity.ItemUID
	for _, it := range bagMod.ListBag(iface.BagAll) {
		if it.TemplateID == iface.TplIronSword {
			swordUID = it.UID
			break
		}
	}
	if swordUID <= 0 {
		t.Fatal("starter iron sword missing")
	}
	if _, err := equipMod.Equip(swordUID); err != nil {
		t.Fatalf("equip failed: %v", err)
	}
	if len(equipEvents) != 1 || !equipEvents[0].Equipped || equipEvents[0].ItemUID != swordUID {
		t.Fatalf("expected EventEquipChanged(equipped=true), got %+v", equipEvents)
	}
	if !slices.Contains(unlocked, iface.AchievementFirstEquip) {
		t.Fatalf("expected AchievementFirstEquip auto-unlocked via EventEquipChanged, got %v", unlocked)
	}
	if walletMod.Balance(iface.CurrencyGold) != 300 {
		t.Fatalf("expected gold=300 (200 starter + 100 first_equip), got %d", walletMod.Balance(iface.CurrencyGold))
	}

	// 2. Accept quest and emit EventMonsterKilled x2 -> Quest drops wolf pelts + completes quest,
	//    and Achievement auto-unlocks first_kill (+100 gold).
	if _, err := questMod.Accept("q_frontier_hunt"); err != nil {
		t.Fatalf("accept quest failed: %v", err)
	}
	now := time.Now().UTC()
	giface.Emit(p, iface.EventMonsterKilled{
		KillEventID:  "ev-kill-1",
		TargetID:     1,
		NPCTemplate:  defaultMonsterNPCTemplate,
		DropTemplate: iface.TplWolfPelt,
		At:           now,
	})
	giface.Emit(p, iface.EventMonsterKilled{
		KillEventID:  "ev-kill-2",
		TargetID:     2,
		NPCTemplate:  defaultMonsterNPCTemplate,
		DropTemplate: iface.TplWolfPelt,
		At:           now,
	})
	if !slices.Equal(completed, []string{"q_frontier_hunt"}) {
		t.Fatalf("expected q_frontier_hunt completed via EventMonsterKilled, got %v", completed)
	}
	if !slices.Contains(unlocked, iface.AchievementFirstKill) {
		t.Fatalf("expected AchievementFirstKill auto-unlocked via EventMonsterKilled, got %v", unlocked)
	}
	if !slices.Equal(achMod.UnlockedIDs(), []string{iface.AchievementFirstEquip, iface.AchievementFirstKill}) {
		t.Fatalf("unexpected unlocked achievements: %v", achMod.UnlockedIDs())
	}
	if bagMod.CountByTemplate(iface.TplWolfPelt) != 2 {
		t.Fatalf("expected 2 wolf pelts dropped via EventMonsterKilled, got %d", bagMod.CountByTemplate(iface.TplWolfPelt))
	}

	// 3. Claim quest reward -> emits EventQuestClaimed, EventItemChanged, EventCurrencyChanged.
	if _, err := questMod.ClaimReward("q_frontier_hunt"); err != nil {
		t.Fatalf("claim quest reward failed: %v", err)
	}
	if len(claimed) != 1 || claimed[0].QuestID != "q_frontier_hunt" || claimed[0].RewardGold != 500 {
		t.Fatalf("expected EventQuestClaimed, got %+v", claimed)
	}
	if len(itemEvents) == 0 || len(currencyEvents) == 0 {
		t.Fatalf("expected item and currency events emitted, got items=%d currency=%d", len(itemEvents), len(currencyEvents))
	}

	// 4. Mount & Dismount -> emits EventMountChanged.
	if _, err := mountMod.Mount(1); err != nil {
		t.Fatalf("mount failed: %v", err)
	}
	mountMod.Dismount()
	if len(mountEvents) != 2 || !mountEvents[0].Mounted || mountEvents[0].MountID != 1 || mountEvents[1].Mounted || mountEvents[1].MountID != 1 {
		t.Fatalf("unexpected mount events: %+v", mountEvents)
	}
}

func TestPlayerEventBusPanicDoesNotBreakSiblingModules(t *testing.T) {
	p := NewPlayer()
	// Register a panicking subscriber BEFORE modules run OnStarted.
	giface.Subscribe(p, func(iface.EventMonsterKilled) {
		panic("faulty observer")
	})

	ch := new(model.Character)
	ch.SetId(7702)
	ch.SetOwner(7702)
	ch.SetSchema(characterSchema)
	ch.SetSaveVersion(1)
	ch.EnsureBase().SetName("ResilientHero")
	ch.CleanDirty()
	cache := NewCharacterCache(nil, 7702, 7702)
	cache.Bind(ch)
	p.BindCharacter(cache)

	giface.Emit(p, iface.EventMonsterKilled{
		KillEventID:  "ev-panic-kill",
		TargetID:     1,
		NPCTemplate:  defaultMonsterNPCTemplate,
		DropTemplate: iface.TplWolfPelt,
		At:           time.Now().UTC(),
	})

	achMod := giface.GetMust[iface.IAchievement](p)
	if !slices.Contains(achMod.UnlockedIDs(), iface.AchievementFirstKill) {
		t.Fatalf("expected Achievement module to still unlock first_kill despite faulty sibling listener, got %v", achMod.UnlockedIDs())
	}
	if giface.GetMust[iface.IBag](p).CountByTemplate(iface.TplWolfPelt) != 1 {
		t.Fatal("expected Quest module to still grant loot despite faulty sibling listener")
	}
}
