package iface

import (
	"context"
	"time"

	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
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
// Persistence ownership is isolated per module via BasePlayerModule[M]; IPlayer intentionally does
// NOT expose the raw root *model.Character so modules cannot bypass interfaces to mutate sibling data.
type IPlayer interface {
	giface.IEntity
	CharID() identity.CharacterID
	AccountID() identity.AccountID
	ServerID() string
	CreatedAt() time.Time
	MarkDeleted(now time.Time) bool
	Save(ctx context.Context, mode SaveMode) error
	ClientDispatcher() *rpcx.Dispatcher[*ClientCall]
}
