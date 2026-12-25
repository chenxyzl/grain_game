package iface

import (
	"context"

	pbi "grain_game/proto/gen/inner"
)

// ClientCall carries per-request server context and cross-service hooks
// for external client RPC handlers registered on a PlayerActor's ClientDispatcher.
type ClientCall struct {
	ServerID          string
	TraceID           string
	RefreshStats      func() *pbi.AttrSnapshot
	SyncAttr          func(ctx context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)
	ApplyCombatEffect func(ctx context.Context, req CombatItemEffectRequest) (*CombatItemEffectReply, error)
}
