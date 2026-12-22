package iface

import (
	"grain_game/apps/shared/giface"
)

type IPlayerModule interface {
	giface.IModule[IPlayer]
	OnInit() //注: init中不要调用其他模块的方法，因为还没初始化完成
	OnStarted()
	OnPreStop()
	OnTickFun(nowUnix int64)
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

func (b *BasePlayerModule) OnPreStop() {}

func (b *BasePlayerModule) OnTickFun(nowUnix int64) {}

func (b *BasePlayerModule) OnCrossDay(natural bool, daysUnix ...int64) {}

func (b *BasePlayerModule) OnCrossWeek(natural bool, daysUnix ...int64) {}

func (b *BasePlayerModule) OnlineFun(nowUnix int64) {}

func (b *BasePlayerModule) OfflineFun(nowUnix int64) {}
