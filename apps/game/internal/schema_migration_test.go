package internal

import (
	"errors"
	"testing"

	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/migration"
)

func TestMigrateCharacterSchemaCurrentNoOpAndFailClosed(t *testing.T) {
	// 1. Current schemaVersion -> zero-mutation no-op (keeps clean doc clean).
	ch := new(model.Character)
	ch.SetId(1001)
	ch.SetOwner(2001)
	ch.SetSchema(characterSchema)
	ch.CleanDirty()

	upgraded, err := MigrateCharacterSchema(ch)
	if err != nil {
		t.Fatalf("MigrateCharacterSchema(current) failed: %v", err)
	}
	if upgraded {
		t.Fatal("expected upgraded=false at current schemaVersion")
	}
	if ch.IsDirty() {
		t.Fatal("expected zero dirty bits on current-version no-op")
	}

	// 2. Future schemaVersion (rollback scenario) -> Fail-Closed with errCharacterSchema & ErrSchemaVersionTooNew.
	future := new(model.Character)
	future.SetId(1002)
	future.SetSchema(characterSchema + 1)
	if _, err := MigrateCharacterSchema(future); !errors.Is(err, errCharacterSchema) || !errors.Is(err, migration.ErrSchemaVersionTooNew) {
		t.Fatalf("expected errCharacterSchema + ErrSchemaVersionTooNew, got %v", err)
	}

	// 3. Below minimum supported schemaVersion -> Fail-Closed with errCharacterSchema & ErrSchemaVersionUnsupported.
	legacy := new(model.Character)
	legacy.SetId(1003)
	legacy.SetSchema(0)
	if _, err := MigrateCharacterSchema(legacy); !errors.Is(err, errCharacterSchema) || !errors.Is(err, migration.ErrSchemaVersionUnsupported) {
		t.Fatalf("expected errCharacterSchema + ErrSchemaVersionUnsupported, got %v", err)
	}
}

func TestMigrateCharacterWithMultiStepChainMarksDirtyForLazyPersist(t *testing.T) {
	chain := migration.NewChain[*model.Character](1, 3)
	chain.AddStep(1, func(c *model.Character) error {
		c.EnsureBase().SetFaction(2)
		return nil
	})
	chain.AddStep(2, func(c *model.Character) error {
		w := c.GetWallet()
		if w == nil {
			w = new(model.CharWallet)
			c.SetWallet(w)
		}
		w.SetGold(w.GetGold() + 500)
		return nil
	})
	if err := chain.Validate(); err != nil {
		t.Fatalf("chain.Validate failed: %v", err)
	}

	ch := new(model.Character)
	ch.SetId(1004)
	ch.SetOwner(2004)
	ch.SetSchema(1)
	ch.EnsureBase().SetName("LazyHero")
	w := new(model.CharWallet)
	w.SetGold(100)
	ch.SetWallet(w)
	ch.CleanDirty()

	upgraded, err := migrateCharacterWithChain(chain, ch)
	if err != nil {
		t.Fatalf("migrateCharacterWithChain failed: %v", err)
	}
	if !upgraded {
		t.Fatal("expected upgraded=true for v1 -> v3")
	}
	if ch.GetSchema() != 3 {
		t.Fatalf("expected schemaVersion=3, got %d", ch.GetSchema())
	}
	if ch.GetBase().GetFaction() != 2 || ch.GetWallet().GetGold() != 600 {
		t.Fatalf("expected migrated fields faction=2 gold=600, got faction=%d gold=%d", ch.GetBase().GetFaction(), ch.GetWallet().GetGold())
	}
	if !ch.IsDirty() {
		t.Fatal("expected migrated Character document to remain dirty so PlayerActor SaveCharacterDirty persists it lazily")
	}

	// Verify BindCharacter preserves dirty bits from lazy migration (does NOT wipe them with CleanDirty).
	p := NewPlayer()
	cache := NewCharacterCache(nil, 2004, 1004)
	cache.Bind(ch)
	p.BindCharacter(cache)
	if !ch.IsDirty() {
		t.Fatal("expected BindCharacter to preserve dirty bits produced by lazy schema migration")
	}
}
