// Package identity defines identifiers shared across service boundaries.
package identity

// AccountID comes from Auth. CharacterID and ItemUID are assigned by Game.
// All use the positive 63-bit BSON int64 range (1..math.MaxInt64) for native
// compatibility with MongoDB BSON Int64, Godot GDScript int, and SQL BIGINT.
type AccountID int64
type CharacterID int64
type ItemUID int64

// SessionID identifies a login, not a bearer credential.
type SessionID string

// EntityID is scoped to a running scene. NPCs have their own number space.
type EntityID struct {
	Number uint64
	NPC    bool
}
