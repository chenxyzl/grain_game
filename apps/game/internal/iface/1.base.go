package iface

import (
	"grain_game/apps/shared/giface"
)

// IPlayerModule 定义 PlayerActor 下所有单角色玩法模块的统一生命周期契约：
// BaseEntity 严格保证进入任何业务方法前已完成 OnInit -> OnStarted，并在绑定角色文档后执行 OnLoad(isNew)；
// 各实现模块直接读写归属的 *player_model.Character 字段，严禁散落冗余 ensureInit() 防御代码，
// 跨模块协作一律通过 giface.GetMust[iface.IXxx](m.GetEntity()) 调用，禁止实现包之间互相 import。
type IPlayerModule interface {
	giface.IModule[IPlayer]
	OnInit()                              // 仅初始化本模块内存容器与只读配置，禁止调用其他模块
	OnStarted()                           // 所有模块均已完成 OnInit，可安全缓存同级模块引用
	OnLoad(isNew bool)                    // 绑定 *model.Character 后调用一次（isNew=true 时初始化新手资产）
	OnPreStop()                           // Player.PreStop 执行最终 SaveAll 全量兜底前调用
	OnTickFun(nowUnix int64)              // 每次 Tick 末尾在检查定时 SaveDirty 前调用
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
