package iface

import (
	"context"
	"time"

	pbi "grain_game/proto/gen/inner"
)

type IAttr interface {
	IPlayerModule
	Snapshot() *pbi.AttrSnapshot
	Update(next AttrProfile) *pbi.AttrSnapshot
	Recompute(currentHP int32, hasCurrentHP bool) *pbi.AttrSnapshot
	SyncWithRetry(ctx context.Context, maxAttempts int, backoff time.Duration, push func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) (*pbi.AttrSyncReply, error)
	SyncedRevision() uint64
}
