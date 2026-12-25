package migration

import (
	"errors"
	"slices"
	"testing"
)

type sampleDoc struct {
	version int
	tags    []string
}

func TestMigrationChainSequentialUpgradeNoOpAndFailClosedRollback(t *testing.T) {
	chain := NewChain[*sampleDoc](1, 3).
		AddStep(1, func(d *sampleDoc) error {
			d.tags = append(d.tags, "v1_to_v2")
			return nil
		}).
		AddStep(2, func(d *sampleDoc) error {
			d.tags = append(d.tags, "v2_to_v3")
			return nil
		})
	if err := chain.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}

	// 1. Upgrade v1 -> v3 runs steps in strict order and updates version.
	d1 := &sampleDoc{version: 1}
	migrated, ver, err := chain.Migrate(d1, d1.version, func(d *sampleDoc, v int) { d.version = v })
	if err != nil || !migrated || ver != 3 || d1.version != 3 || !slices.Equal(d1.tags, []string{"v1_to_v2", "v2_to_v3"}) {
		t.Fatalf("unexpected v1->v3 migration: migrated=%v ver=%d doc=%+v err=%v", migrated, ver, d1, err)
	}

	// 2. Current version v3 is a zero-mutation no-op.
	migrated, ver, err = chain.Migrate(d1, d1.version, func(d *sampleDoc, v int) { d.version = v })
	if err != nil || migrated || ver != 3 || len(d1.tags) != 2 {
		t.Fatalf("expected current version no-op: migrated=%v ver=%d doc=%+v err=%v", migrated, ver, d1, err)
	}

	// 3. Future version v4 (binary rollback) fails closed with ErrSchemaVersionTooNew.
	dFuture := &sampleDoc{version: 4}
	if _, _, err := chain.Migrate(dFuture, dFuture.version, func(d *sampleDoc, v int) { d.version = v }); !errors.Is(err, ErrSchemaVersionTooNew) {
		t.Fatalf("expected ErrSchemaVersionTooNew, got %v", err)
	}

	// 4. Version 0 fails with ErrSchemaVersionUnsupported.
	dZero := &sampleDoc{version: 0}
	if _, _, err := chain.Migrate(dZero, dZero.version, func(d *sampleDoc, v int) { d.version = v }); !errors.Is(err, ErrSchemaVersionUnsupported) {
		t.Fatalf("expected ErrSchemaVersionUnsupported, got %v", err)
	}
}
