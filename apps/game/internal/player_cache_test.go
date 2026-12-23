package internal

import (
	"context"
	"errors"
	"testing"
	"time"

	"grain_game/apps/shared/identity"
)

type flakySaveStore struct {
	CharacterStore
	failNext bool
}

func (f *flakySaveStore) SaveLocation(ctx context.Context, owner identity.AccountID, id identity.CharacterID, expectedVersion int64, mapID, sceneID string, x, y int32) (int64, error) {
	if f.failNext {
		return 0, errors.New("transient mongo timeout")
	}
	return f.CharacterStore.SaveLocation(ctx, owner, id, expectedVersion, mapID, sceneID, x, y)
}

func TestCharacterCacheWriteBehindFlushAndErrorPreservation(t *testing.T) {
	base := NewMemoryCharacterStore()
	flaky := &flakySaveStore{CharacterStore: base}
	ctx := context.Background()
	c, err := base.Create(ctx, 55, "s1", "CachedHero", "req-cache")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(c.GetId())
	cache := NewCharacterCache(flaky, 55, charID, 5*time.Second)

	if _, err := cache.Load(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cache.MarkLocationDirty(DefaultMapID, DefaultSceneID, -400, 300)
	if !cache.IsDirty() {
		t.Fatal("expected cache dirty after move")
	}

	// Transient DB error MUST preserve dirty flag!
	flaky.failNext = true
	if err := cache.FlushIfDue(ctx, now, true); err == nil || !cache.IsDirty() {
		t.Fatalf("expected error and preserved dirty flag, err=%v dirty=%v", err, cache.IsDirty())
	}

	// Next tick succeeds and persists (-400, 300) with version 2!
	flaky.failNext = false
	if err := cache.FlushIfDue(ctx, now.Add(6*time.Second), false); err != nil || cache.IsDirty() {
		t.Fatalf("flush retry failed: err=%v dirty=%v", err, cache.IsDirty())
	}
	persisted, err := base.FindOwned(ctx, 55, charID, "s1")
	if err != nil || persisted.GetPosX() != -400 || persisted.GetPosY() != 300 || persisted.GetSaveVersion() != 2 {
		t.Fatalf("unexpected persisted state: %+v %v", persisted, err)
	}
}
