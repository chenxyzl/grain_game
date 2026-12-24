package internal

import "errors"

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
