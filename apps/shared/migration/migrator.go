// Package migration provides a lock-free, generic lazy online document schema migration chain
// (v1 -> v2 -> ... -> currentVersion) with Fail-Closed protection against future schema versions
// during binary rollbacks.
package migration

import (
	"errors"
	"fmt"
)

var (
	ErrSchemaVersionTooNew      = errors.New("migration: document schema version is newer than binary supports")
	ErrSchemaVersionUnsupported = errors.New("migration: document schema version is below minimum supported version")
	ErrMigrationStepMissing     = errors.New("migration: contiguous migration step missing")
)

// StepFunc upgrades a document in place from version V to version V+1.
type StepFunc[T any] func(doc T) error

// Chain manages a contiguous sequence of idempotent schema upgrade steps up to currentVersion.
// Immutable after startup registration (zero mutexes).
type Chain[T any] struct {
	minVersion     int
	currentVersion int
	steps          map[int]StepFunc[T]
}

// NewChain constructs a migration chain supporting documents in [minVersion, currentVersion].
func NewChain[T any](minVersion, currentVersion int) *Chain[T] {
	if minVersion < 1 || currentVersion < minVersion {
		panic(fmt.Sprintf("migration: invalid version range [%d, %d]", minVersion, currentVersion))
	}
	return &Chain[T]{
		minVersion:     minVersion,
		currentVersion: currentVersion,
		steps:          make(map[int]StepFunc[T]),
	}
}

// AddStep registers an upgrade function from fromVersion to fromVersion+1.
func (c *Chain[T]) AddStep(fromVersion int, fn StepFunc[T]) *Chain[T] {
	if fn == nil {
		panic(fmt.Sprintf("migration: nil step for version %d", fromVersion))
	}
	if fromVersion < c.minVersion || fromVersion >= c.currentVersion {
		panic(fmt.Sprintf("migration: step version %d outside [%d, %d)", fromVersion, c.minVersion, c.currentVersion))
	}
	if _, dup := c.steps[fromVersion]; dup {
		panic(fmt.Sprintf("migration: duplicate step for version %d", fromVersion))
	}
	c.steps[fromVersion] = fn
	return c
}

// Validate verifies that every version in [minVersion, currentVersion) has a registered upgrade step.
func (c *Chain[T]) Validate() error {
	for v := c.minVersion; v < c.currentVersion; v++ {
		if c.steps[v] == nil {
			return fmt.Errorf("%w: %d -> %d", ErrMigrationStepMissing, v, v+1)
		}
	}
	return nil
}

// CurrentVersion returns the target schema version of this binary.
func (c *Chain[T]) CurrentVersion() int {
	return c.currentVersion
}

// Migrate upgrades doc lazily from docVersion up to currentVersion.
//   - docVersion == currentVersion: returns (false, currentVersion, nil) with zero mutations.
//   - docVersion > currentVersion: Fail-Closed with ErrSchemaVersionTooNew (protects rollback).
//   - docVersion < minVersion: fails with ErrSchemaVersionUnsupported.
func (c *Chain[T]) Migrate(doc T, docVersion int, setVersion func(T, int)) (migrated bool, finalVersion int, err error) {
	if docVersion == c.currentVersion {
		return false, docVersion, nil
	}
	if docVersion > c.currentVersion {
		return false, docVersion, fmt.Errorf("%w: doc=%d supported=%d", ErrSchemaVersionTooNew, docVersion, c.currentVersion)
	}
	if docVersion < c.minVersion {
		return false, docVersion, fmt.Errorf("%w: doc=%d min=%d", ErrSchemaVersionUnsupported, docVersion, c.minVersion)
	}
	v := docVersion
	for v < c.currentVersion {
		step := c.steps[v]
		if step == nil {
			return migrated, v, fmt.Errorf("%w: %d -> %d", ErrMigrationStepMissing, v, v+1)
		}
		if err := step(doc); err != nil {
			return migrated, v, fmt.Errorf("migration step %d->%d failed: %w", v, v+1, err)
		}
		v++
		if setVersion != nil {
			setVersion(doc, v)
		}
		migrated = true
	}
	return migrated, v, nil
}
