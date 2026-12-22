package internal

import (
	"context"
	"errors"

	"grain_game/apps/shared/identity"
)

const (
	DefaultMapID   = "main"
	DefaultSceneID = "overworld"
	DefaultBoundCm = 51200
)

var (
	errSaveVersionConflict = errors.New("stale character save version")
)

var allowedMaps = map[string]bool{
	DefaultMapID: true,
}

// SavedLocation holds a character's persisted spatial coordinates and save version.
type SavedLocation struct {
	MapID       string
	SceneID     string
	X           int32
	Y           int32
	SaveVersion int64
}

// SafeSpawnPoint validates a persisted map and coordinates against worldHalfCm,
// safely falling back to the default origin spawn point on invalid maps or out-of-bounds locations.
func SafeSpawnPoint(mapID, sceneID string, x, y, worldHalfCm int32) (safeMap, safeScene string, safeX, safeY int32, fellBack bool) {
	if worldHalfCm <= 0 {
		worldHalfCm = DefaultBoundCm
	}
	if mapID == "" {
		mapID = DefaultMapID
	}
	if sceneID == "" {
		sceneID = DefaultSceneID
	}
	if !allowedMaps[mapID] {
		return DefaultMapID, DefaultSceneID, 0, 0, true
	}
	if x < -worldHalfCm || x > worldHalfCm || y < -worldHalfCm || y > worldHalfCm {
		return DefaultMapID, DefaultSceneID, 0, 0, true
	}
	return mapID, sceneID, x, y, false
}

// PersistCharacterLocation saves a character's location using optimistic concurrency
// on saveVersion so an older snapshot can never overwrite a newer save.
func PersistCharacterLocation(ctx context.Context, store CharacterStore, owner identity.AccountID, id identity.CharacterID, expectedVersion int64, mapID, sceneID string, x, y int32) (int64, error) {
	if mapID == "" {
		mapID = DefaultMapID
	}
	if sceneID == "" {
		sceneID = DefaultSceneID
	}
	return store.SaveLocation(ctx, owner, id, expectedVersion, mapID, sceneID, x, y)
}
