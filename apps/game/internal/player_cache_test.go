package internal

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
)

type flakySaveStore struct {
	CharacterStore
	failNext      bool
	saveCalls     int
	fullSaveCalls int
	lastDelta     bson.M
}

func (f *flakySaveStore) SaveCharacterDirty(ctx context.Context, doc *model.Character, expectedVersion int64) (int64, error) {
	f.saveCalls++
	if f.failNext {
		return 0, errors.New("transient mongo timeout")
	}
	delta := bson.M{}
	doc.BuildBson(delta, "")
	f.lastDelta = delta
	return f.CharacterStore.SaveCharacterDirty(ctx, doc, expectedVersion)
}

func (f *flakySaveStore) SaveCharacterFull(ctx context.Context, doc *model.Character, expectedVersion int64) (int64, error) {
	f.fullSaveCalls++
	if f.failNext {
		return 0, errors.New("transient mongo timeout")
	}
	return f.CharacterStore.SaveCharacterFull(ctx, doc, expectedVersion)
}

func TestCharacterCacheSaveDirtyErrorPreservationAndCleanSkip(t *testing.T) {
	base := NewMemoryCharacterStore()
	flaky := &flakySaveStore{CharacterStore: base}
	ctx := context.Background()
	c, err := base.Create(ctx, 55, "s1", "CachedHero", "req-cache")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(c.GetId())
	c.SetStarterInit(true)
	_, _ = base.SaveCharacterDirty(ctx, c, c.GetSaveVersion())

	cache := NewCharacterCache(flaky, 55, charID)
	if _, err := cache.Load(ctx); err != nil {
		t.Fatal(err)
	}
	p := NewPlayer()
	p.BindCharacter(cache)
	baseMod := giface.GetMust[iface.IBase](p)

	// Clean state must cause ZERO DB writes in SaveDirty mode.
	if err := p.Save(ctx, SaveDirty); err != nil || flaky.saveCalls != 0 {
		t.Fatalf("clean SaveDirty should skip DB write, err=%v calls=%d", err, flaky.saveCalls)
	}

	baseMod.UpdateLocation(DefaultMapID, DefaultSceneID, -400, 300)
	if !cache.IsDirty() {
		t.Fatal("expected cache dirty after move")
	}

	// Transient DB error MUST preserve dirty flag!
	flaky.failNext = true
	if err := p.Save(ctx, SaveDirty); err == nil || !cache.IsDirty() {
		t.Fatalf("expected error and preserved dirty flag, err=%v dirty=%v", err, cache.IsDirty())
	}

	// Next attempt succeeds and persists (-400, 300) with incremented version!
	flaky.failNext = false
	if err := p.Save(ctx, SaveDirty); err != nil || cache.IsDirty() {
		t.Fatalf("save retry failed: err=%v dirty=%v", err, cache.IsDirty())
	}
	persisted, err := base.FindOwned(ctx, 55, charID, "s1")
	if err != nil || persisted.GetBase().GetPosX() != -400 || persisted.GetBase().GetPosY() != 300 || persisted.GetSaveVersion() != 3 {
		t.Fatalf("unexpected persisted state: %+v %v", persisted, err)
	}
}

func TestCharacterUnifiedIncrementalDeltaRestartHydrationAndOptimisticLock(t *testing.T) {
	base := NewMemoryCharacterStore()
	spy := &flakySaveStore{CharacterStore: base}
	ctx := context.Background()

	created, err := base.CreateWithFaction(ctx, 77, "s1", "PersistHero", "req-persist", 2)
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(created.GetId())

	// 1. First session: Player loads Character, OnLoad(isNew=true) grants starter kit directly on Character!
	cache1 := NewCharacterCache(spy, 77, charID)
	if _, err := cache1.Load(ctx); err != nil {
		t.Fatal(err)
	}
	p1 := NewPlayer()
	if !p1.BindCharacter(cache1) {
		t.Fatal("expected first BindCharacter to initialize starter kit")
	}
	if err := p1.Save(ctx, SaveDirty); err != nil {
		t.Fatalf("initial starter save failed: %v", err)
	}

	base1 := giface.GetMust[iface.IBase](p1)
	bag1 := giface.GetMust[iface.IBag](p1)
	equip1 := giface.GetMust[iface.IEquip](p1)
	wallet1 := giface.GetMust[iface.IWallet](p1)
	quest1 := giface.GetMust[iface.IQuest](p1)
	mount1 := giface.GetMust[iface.IMount](p1)
	ach1 := giface.GetMust[iface.IAchievement](p1)

	// Equip starter sword, unlock achievement, complete & claim quest, mount steed, move to (-800, 450)
	var swordUID identity.ItemUID
	for _, it := range bag1.ListBag(iface.BagAll) {
		if it.TemplateID == iface.TplIronSword {
			swordUID = it.UID
			break
		}
	}
	if swordUID <= 0 {
		t.Fatal("starter sword missing")
	}
	if _, err := equip1.Equip(swordUID); err != nil {
		t.Fatal(err)
	}
	// Equip emits EventEquipChanged which auto-unlocks AchievementFirstEquip via EventBus.
	if _, err := ach1.Unlock(iface.AchievementFirstEquip, time.Now().UTC()); !errors.Is(err, iface.ErrAchievementUnlocked) {
		t.Fatalf("expected AchievementFirstEquip auto-unlocked via EventBus, got %v", err)
	}
	if _, err := quest1.Accept("q_frontier_hunt"); err != nil {
		t.Fatal(err)
	}
	quest1.RecordKill("kill-1", 1, iface.TplWolfPelt)
	quest1.RecordKill("kill-2", 1, iface.TplWolfPelt)
	if _, err := quest1.ClaimReward("q_frontier_hunt"); err != nil {
		t.Fatal(err)
	}
	if _, err := mount1.Mount(1); err != nil {
		t.Fatal(err)
	}
	base1.UpdateLocation(DefaultMapID, DefaultSceneID, -800, 450)
	if err := p1.Save(ctx, SaveDirty); err != nil {
		t.Fatalf("save after gameplay mutations failed: %v", err)
	}

	// 2. Single currency mutation directly on IWallet must emit ONLY incremental gold & seenWalletTx delta!
	if _, err := wallet1.Credit("gm_bonus_1", iface.CurrencyGold, 50); err != nil {
		t.Fatal(err)
	}
	if err := p1.Save(ctx, SaveDirty); err != nil {
		t.Fatalf("save after gold credit failed: %v", err)
	}
	setOps, _ := spy.lastDelta["$set"].(bson.M)
	if setOps["wallet.gold"] != int64(850) {
		t.Fatalf("expected incremental wallet.gold=850 in $set, got %#v", spy.lastDelta)
	}
	for _, unexpected := range []string{"base", "base.posX", "base.posY", "bag", "equip", "quests", "base.name"} {
		if _, exists := setOps[unexpected]; exists {
			t.Fatalf("incremental gold save unexpectedly rewrote %q: %#v", unexpected, setOps)
		}
	}

	// 3. Simulate full server restart -> brand new Player binds reloaded Character directly with ZERO diff/copy!
	cache2 := NewCharacterCache(spy, 77, charID)
	ch2, err := cache2.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p2 := NewPlayer()
	if p2.BindCharacter(cache2) {
		t.Fatal("expected restart BindCharacter to skip starter re-grant")
	}
	wallet2 := giface.GetMust[iface.IWallet](p2)
	mount2 := giface.GetMust[iface.IMount](p2)
	quest2 := giface.GetMust[iface.IQuest](p2)
	ach2 := giface.GetMust[iface.IAchievement](p2)
	attr2 := giface.GetMust[iface.IAttr](p2)
	snap2 := attr2.Snapshot()

	if wallet2.Balance(iface.CurrencyGold) != 850 {
		t.Fatalf("expected restored gold=850, got %d", wallet2.Balance(iface.CurrencyGold))
	}
	if ch2.GetBase().GetPosX() != -800 || ch2.GetBase().GetPosY() != 450 {
		t.Fatalf("expected restored pos (-800,450), got (%d,%d)", ch2.GetBase().GetPosX(), ch2.GetBase().GetPosY())
	}
	if mount2.ActiveMount() != 1 || snap2.MountId != 1 || snap2.WeaponModel != 2 {
		t.Fatalf("expected restored mount=1 and weaponModel=2, got mount=%d snap=%+v", mount2.ActiveMount(), snap2)
	}
	if _, err := quest2.ClaimReward("q_frontier_hunt"); !errors.Is(err, iface.ErrQuestAlreadyClaimed) {
		t.Fatalf("expected ErrQuestAlreadyClaimed after restart, got %v", err)
	}
	if _, err := ach2.Unlock("first_equip", time.Now().UTC()); !errors.Is(err, iface.ErrAchievementUnlocked) {
		t.Fatalf("expected ErrAchievementUnlocked after restart, got %v", err)
	}

	// 4. Optimistic lock split-brain guard: stale p1 cannot overwrite newer p2!
	giface.GetMust[iface.IBase](p2).UpdateLocation(DefaultMapID, DefaultSceneID, 1200, -300)
	if err := p2.Save(ctx, SaveDirty); err != nil {
		t.Fatalf("p2 save failed: %v", err)
	}
	base1.UpdateLocation(DefaultMapID, DefaultSceneID, 9999, 9999)
	if err := p1.Save(ctx, SaveDirty); !errors.Is(err, errSaveVersionConflict) {
		t.Fatalf("expected errSaveVersionConflict for stale writer, got %v", err)
	}
	finalDoc, _ := base.FindByID(ctx, charID)
	if finalDoc.GetBase().GetPosX() != 1200 || finalDoc.GetBase().GetPosY() != -300 {
		t.Fatalf("stale writer overwrote newer position: (%d,%d)", finalDoc.GetBase().GetPosX(), finalDoc.GetBase().GetPosY())
	}
}

type orderProbeModule struct {
	iface.BasePlayerModule[iface.NoModel]
	events *[]string
}

func (m *orderProbeModule) OnTickFun(_ int64) {
	*m.events = append(*m.events, "module_tick")
}

func (m *orderProbeModule) OnPreStop() {
	*m.events = append(*m.events, "module_prestop")
}

func TestPlayerTickSaveModeThrottleRetryAndPreStopSaveAll(t *testing.T) {
	p := NewPlayer()
	p.saveInterval = time.Minute // verify tick throttling after first success
	var events []string
	failFirst := true
	p.RegisterModule[*orderProbeModule](&orderProbeModule{events: &events})
	p.onFlush = func(mode SaveMode) error {
		if mode == SaveAll {
			events = append(events, "save_all")
			return nil
		}
		if failFirst {
			failFirst = false
			events = append(events, "save_dirty_err")
			return errors.New("transient error")
		}
		events = append(events, "save_dirty_ok")
		return nil
	}

	// Tick 1: fails -> does NOT advance lastSaveAt
	p.onTick()
	// Tick 2: retries immediately and succeeds -> advances lastSaveAt
	p.onTick()
	// Tick 3: throttled within saveInterval -> only module_tick runs
	p.onTick()
	// PreStop: always invokes SaveAll (0) last
	p.PreStop()

	want := []string{
		"module_tick", "save_dirty_err",
		"module_tick", "save_dirty_ok",
		"module_tick",
		"module_prestop", "save_all",
	}
	if len(events) != len(want) {
		t.Fatalf("unexpected lifecycle order: got %v want %v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("step %d mismatch: got %v want %v", i, events, want)
		}
	}
}

func TestCharacterCacheSaveAllEvenWhenCleanAndOptimisticLock(t *testing.T) {
	base := NewMemoryCharacterStore()
	spy := &flakySaveStore{CharacterStore: base}
	ctx := context.Background()

	c, err := base.Create(ctx, 88, "s1", "FullSaveHero", "req-full-save")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(c.GetId())

	cache1 := NewCharacterCache(spy, 88, charID)
	cache2 := NewCharacterCache(spy, 88, charID)
	if _, err := cache1.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := cache2.Load(ctx); err != nil {
		t.Fatal(err)
	}

	// Zero value SaveAll (0) MUST perform full-document ReplaceOne even when clean!
	if SaveAll != 0 {
		t.Fatalf("expected SaveAll == 0, got %d", SaveAll)
	}
	if cache1.IsDirty() {
		t.Fatal("expected clean cache right after load")
	}
	if err := cache1.Save(ctx, SaveAll); err != nil {
		t.Fatalf("Save(SaveAll) failed: %v", err)
	}
	if spy.fullSaveCalls != 1 || spy.saveCalls != 0 {
		t.Fatalf("expected 1 full save and 0 dirty saves, got full=%d dirty=%d", spy.fullSaveCalls, spy.saveCalls)
	}
	persisted, err := base.FindByID(ctx, charID)
	if err != nil || persisted.GetSaveVersion() != 2 {
		t.Fatalf("expected saveVersion=2 after SaveAll, got %+v %v", persisted, err)
	}

	// Stale cache2 (version=1) trying to Save(SaveAll) MUST be rejected by optimistic lock!
	cache2.Character().EnsureBase().SetPosX(999)
	if err := cache2.Save(ctx, SaveAll); !errors.Is(err, errSaveVersionConflict) {
		t.Fatalf("expected errSaveVersionConflict on stale SaveAll, got %v", err)
	}
	persisted2, _ := base.FindByID(ctx, charID)
	if persisted2.GetBase().GetPosX() != 0 || persisted2.GetBase().GetPosY() != 0 || persisted2.GetSaveVersion() != 2 {
		t.Fatalf("stale SaveAll corrupted persisted character: %+v", persisted2)
	}
}
