package iface

import (
	"context"

	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// ClientCall carries per-request server context and cross-service hooks
// for external client RPC handlers registered on a PlayerActor's ClientDispatcher.
type ClientCall struct {
	ServerID          string
	TraceID           string
	RefreshStats      func() *pbi.AttrSnapshot
	SyncAttr          func(ctx context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)
	ApplyCombatEffect func(ctx context.Context, req CombatItemEffectRequest) (*CombatItemEffectReply, error)
	SyncCombatLoadout func(ctx context.Context) error
	IsInCombat        func(ctx context.Context) bool
	SwitchWeapon      func(ctx context.Context, req *ret.SwitchWeapon_Request) (*ret.SwitchWeapon_Reply, error)
	RaidProxy         RaidProxy
	BattlefieldProxy  BattlefieldProxy
	RecordForgeSink   func(ctx context.Context, txID, bizType string, goldSpent int64) error
}
