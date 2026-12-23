package internal

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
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
	cache := NewCharacterCache(flaky, 55, charID)

	if _, err := cache.Load(ctx); err != nil {
		t.Fatal(err)
	}
	// Clean state must cause ZERO DB writes in SaveDirty mode.
	if err := cache.Save(ctx, SaveDirty); err != nil || flaky.saveCalls != 0 {
		t.Fatalf("clean SaveDirty should skip DB write, err=%v calls=%d", err, flaky.saveCalls)
	}

	cache.MarkLocationDirty(DefaultMapID, DefaultSceneID, -400, 300)
	if !cache.IsDirty() {
		t.Fatal("expected cache dirty after move")
	}

	// Transient DB error MUST preserve dirty flag!
	flaky.failNext = true
	if err := cache.Save(ctx, SaveDirty); err == nil || !cache.IsDirty() {
		t.Fatalf("expected error and preserved dirty flag, err=%v dirty=%v", err, cache.IsDirty())
	}

	// Next attempt succeeds and persists (-400, 300) with version 2!
	flaky.failNext = false
	if err := cache.Save(ctx, SaveDirty); err != nil || cache.IsDirty() {
		t.Fatalf("save retry failed: err=%v dirty=%v", err, cache.IsDirty())
	}
	persisted, err := base.FindOwned(ctx, 55, charID, "s1")
	if err != nil || persisted.GetPosX() != -400 || persisted.GetPosY() != 300 || persisted.GetSaveVersion() != 2 {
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

	// 1. First session: load, hydrate starter kit, mutate inventory/equipment/quest/wallet/mount/location
	hub1 := NewGameplayHub(nil)
	defer hub1.Close()
	cache1 := NewCharacterCache(spy, 77, charID)
	ch1, err := cache1.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rt1 := hub1.NewCharacterRuntime(charID, ch1.GetName(), ch1.GetFaction())
	if !cache1.HydrateRuntime(rt1) {
		t.Fatal("expected first hydration to capture starter kit")
	}
	if err := cache1.Save(ctx, SaveDirty); err != nil {
		t.Fatalf("initial starter save failed: %v", err)
	}

	// Equip starter sword, unlock achievement, complete & claim quest, mount steed, move to (-800, 450)
	if _, err := rt1.Inventory.Equip("starter_sword_" + created.GetName()); err == nil {
		t.Fatal("unexpected equip by name")
	}
	bagBefore, _ := rt1.Inventory.ListBagAndEquipped()
	var swordUID string
	for _, it := range bagBefore {
		if it.TemplateID == 101 {
			swordUID = it.UID
			break
		}
	}
	if swordUID == "" {
		t.Fatal("starter sword missing")
	}
	if _, err := rt1.Inventory.Equip(swordUID); err != nil {
		t.Fatal(err)
	}
	if _, err := rt1.Achievements.Unlock("first_equip", rt1.Wallet, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := rt1.Quests.Accept("q_frontier_hunt"); err != nil {
		t.Fatal(err)
	}
	rt1.Quests.RecordKill("kill-1", 1, 501, rt1.Inventory)
	rt1.Quests.RecordKill("kill-2", 1, 501, rt1.Inventory)
	if err := rt1.Quests.ClaimReward("q_frontier_hunt", rt1.Inventory, func(g int64) {
		_, _ = rt1.Wallet.Credit("quest_gold:q_frontier_hunt", CurrencyGold, g)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt1.Mounts.MountAndSync(ctx, 1, DefaultAttrProfile(), rt1.Syncer, func(_ context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
		return &pbi.AttrSyncReply{Applied: true, Revision: snap.Revision}, nil
	}); err != nil {
		t.Fatal(err)
	}
	cache1.MarkLocationDirty(DefaultMapID, DefaultSceneID, -800, 450)
	cache1.SyncFromRuntime(rt1)
	if err := cache1.Save(ctx, SaveDirty); err != nil {
		t.Fatalf("save after gameplay mutations failed: %v", err)
	}

	// 2. Single currency mutation must emit ONLY incremental gold & seenWalletTx delta (not posX/bag/quests!)
	if _, err := rt1.Wallet.Credit("gm_bonus_1", CurrencyGold, 50); err != nil {
		t.Fatal(err)
	}
	cache1.SyncFromRuntime(rt1)
	if err := cache1.Save(ctx, SaveDirty); err != nil {
		t.Fatalf("save after gold credit failed: %v", err)
	}
	setOps, _ := spy.lastDelta["$set"].(bson.M)
	if setOps["gold"] != int64(850) {
		t.Fatalf("expected incremental gold=850 in $set, got %#v", spy.lastDelta)
	}
	for _, unexpected := range []string{"posX", "posY", "bag", "equipped", "quests", "name"} {
		if _, exists := setOps[unexpected]; exists {
			t.Fatalf("incremental gold save unexpectedly rewrote %q: %#v", unexpected, setOps)
		}
	}

	// 3. Simulate full server restart -> brand new hub & cache restore every persisted field!
	hub2 := NewGameplayHub(nil)
	defer hub2.Close()
	cache2 := NewCharacterCache(spy, 77, charID)
	ch2, err := cache2.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rt2 := hub2.NewCharacterRuntime(charID, ch2.GetName(), ch2.GetFaction())
	if cache2.HydrateRuntime(rt2) {
		t.Fatal("expected restart hydration to restore existing state, not re-initialize starter kit")
	}
	snap2 := hub2.RefreshRuntimeStats(rt2)

	if rt2.Wallet.Balance(CurrencyGold) != 850 {
		t.Fatalf("expected restored gold=850, got %d", rt2.Wallet.Balance(CurrencyGold))
	}
	if ch2.GetPosX() != -800 || ch2.GetPosY() != 450 {
		t.Fatalf("expected restored pos (-800,450), got (%d,%d)", ch2.GetPosX(), ch2.GetPosY())
	}
	if rt2.Mounts.ActiveMount() != 1 || snap2.MountId != 1 || snap2.WeaponModel != 2 {
		t.Fatalf("expected restored mount=1 and weaponModel=2, got mount=%d snap=%+v", rt2.Mounts.ActiveMount(), snap2)
	}
	if err := rt2.Quests.ClaimReward("q_frontier_hunt", rt2.Inventory, nil); !errors.Is(err, ErrQuestAlreadyClaimed) {
		t.Fatalf("expected ErrQuestAlreadyClaimed after restart, got %v", err)
	}
	if _, err := rt2.Achievements.Unlock("first_equip", rt2.Wallet, time.Now().UTC()); !errors.Is(err, ErrAchievementUnlocked) {
		t.Fatalf("expected ErrAchievementUnlocked after restart, got %v", err)
	}

	// 4. Optimistic lock split-brain guard: stale cache1 cannot overwrite newer cache2!
	cache2.MarkLocationDirty(DefaultMapID, DefaultSceneID, 1200, -300)
	if err := cache2.Save(ctx, SaveDirty); err != nil {
		t.Fatalf("cache2 save failed: %v", err)
	}
	cache1.MarkLocationDirty(DefaultMapID, DefaultSceneID, 9999, 9999)
	if err := cache1.Save(ctx, SaveDirty); !errors.Is(err, errSaveVersionConflict) {
		t.Fatalf("expected errSaveVersionConflict for stale writer, got %v", err)
	}
	finalDoc, _ := base.FindByID(ctx, charID)
	if finalDoc.GetPosX() != 1200 || finalDoc.GetPosY() != -300 {
		t.Fatalf("stale writer overwrote newer position: (%d,%d)", finalDoc.GetPosX(), finalDoc.GetPosY())
	}
}

type orderProbeModule struct {
	iface.BasePlayerModule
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
	cache2.MarkLocationDirty(DefaultMapID, DefaultSceneID, 999, 999)
	if err := cache2.Save(ctx, SaveAll); !errors.Is(err, errSaveVersionConflict) {
		t.Fatalf("expected errSaveVersionConflict on stale SaveAll, got %v", err)
	}
	persisted2, _ := base.FindByID(ctx, charID)
	if persisted2.GetPosX() != 0 || persisted2.GetPosY() != 0 || persisted2.GetSaveVersion() != 2 {
		t.Fatalf("stale SaveAll corrupted persisted character: %+v", persisted2)
	}
}
