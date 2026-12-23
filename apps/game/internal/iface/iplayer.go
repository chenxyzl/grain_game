package iface

import (
	"context"

	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
)

// SaveMode defines how character persistence writes to MongoDB.
// Zero value (SaveAll) performs a full-document ReplaceOne; any non-zero value (SaveDirty)
// performs an incremental dirty-field UpdateOne.
type SaveMode uint8

const (
	SaveAll   SaveMode = iota // 0: full-document ReplaceOne guarded by saveVersion
	SaveDirty                 // 1: incremental dirty-field UpdateOne guarded by saveVersion
)

// IPlayer exposes the minimal authoritative entity contract to all IPlayerModule implementations.
type IPlayer interface {
	giface.IEntity
	CharID() identity.CharacterID
	Character() *model.Character
	Save(ctx context.Context, mode SaveMode) error
}
