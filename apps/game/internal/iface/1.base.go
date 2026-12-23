package iface

import (
	"grain_game/apps/shared/giface"
)

// IPlayerModule defines the lifecycle contract for every PlayerActor business module.
// The entity guarantees OnInit -> OnStarted before business methods run, and OnLoad once
// the persisted *player_model.Character is bound; modules must not write defensive ensureInit.
type IPlayerModule interface {
	giface.IModule[IPlayer]
	OnInit()                              // Initialize local memory/config only; do NOT call other modules here.
	OnStarted()                           // All modules have completed OnInit; safe to cache peer module refs.
	OnLoad(isNew bool)                    // Called once when *model.Character is bound (isNew=true grants starter data).
	OnPreStop()                           // Called before Player.PreStop performs final SaveAll.
	OnTickFun(nowUnix int64)              // Called every tick before Player checks periodic SaveDirty.
	OnCrossDay(natural bool, daysUnix ...int64)
	OnCrossWeek(natural bool, daysUnix ...int64)
	OnlineFun(nowUnix int64)
	OfflineFun(nowUnix int64)
}

type BasePlayerModule struct {
	giface.BaseModule[IPlayer]
}

func (b *BasePlayerModule) OnInit() {}

func (b *BasePlayerModule) OnStarted() {}

func (b *BasePlayerModule) OnLoad(isNew bool) {}

func (b *BasePlayerModule) OnPreStop() {}

func (b *BasePlayerModule) OnTickFun(nowUnix int64) {}

func (b *BasePlayerModule) OnCrossDay(natural bool, daysUnix ...int64) {}

func (b *BasePlayerModule) OnCrossWeek(natural bool, daysUnix ...int64) {}

func (b *BasePlayerModule) OnlineFun(nowUnix int64) {}

func (b *BasePlayerModule) OfflineFun(nowUnix int64) {}
