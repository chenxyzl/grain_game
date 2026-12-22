// Package identity defines identifiers shared across service boundaries.
package identity

// AccountID comes from Auth. CharacterID is assigned by Game.
// Both use the positive BSON int64 range.
type AccountID int64
type CharacterID int64

// SessionID identifies a login, not a bearer credential.
type SessionID string

// EntityID is scoped to a running scene. NPCs have their own number space.
type EntityID struct {
	Number uint64
	NPC    bool
}
