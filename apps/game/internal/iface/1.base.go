package iface

import (
	"grain_game/apps/shared/giface"
)

// NoModel 表示模块不拥有角色内持久化子模型（如纯内存派生模块 Attr、限流模块 Mails）。
// 模块可写作 iface.BasePlayerModule[iface.NoModel] 或 iface.BasePlayerModule[struct{}]。
type NoModel = struct{}

// IPlayerModule 定义 PlayerActor 下所有单角色玩法模块的统一生命周期契约：
// BaseEntity 严格保证进入任何业务方法前已完成 OnInit -> OnStarted，并在绑定角色文档后自动完成
// 子模型数据注入与容器初始化，再执行 OnLoad(isNew)；
// 所有模块统一嵌入 BasePlayerModule[M]（持久化模块传 model.CharXxx，纯内存模块传 NoModel），
// 持久化模块通过 m.Data() 强类型读写归属子模型（严禁通过 iface 对外暴露子模型指针），
// 跨模块协作一律通过 giface.GetMust[iface.IXxx](m.GetEntity()) 调用，
// 禁止实现包之间互相 import，严禁散落冗余 ensureInit() 防御代码。
type IPlayerModule interface {
	giface.IModule[IPlayer]
	OnInit()                              // 仅初始化本模块内存容器与只读配置，禁止调用其他模块或访问 Data()
	OnStarted()                           // 所有模块均已完成 OnInit，可安全缓存同级模块引用
	OnLoad(isNew bool)                    // 完成子模型自动绑定后调用一次（isNew=true 时初始化新手资产）
	OnPreStop()                           // Player.PreStop 执行最终 SaveAll 全量兜底前调用
	OnTickFun(nowUnix int64)              // 每次 Tick 末尾在检查定时 SaveDirty 前调用
	OnCrossDay(natural bool, daysUnix ...int64)
	OnCrossWeek(natural bool, daysUnix ...int64)
	OnlineFun(nowUnix int64)
	OfflineFun(nowUnix int64)
}

func (b *BasePlayerModule[M]) OnInit() {}

func (b *BasePlayerModule[M]) OnStarted() {}

func (b *BasePlayerModule[M]) OnLoad(isNew bool) {}

func (b *BasePlayerModule[M]) OnPreStop() {}

func (b *BasePlayerModule[M]) OnTickFun(nowUnix int64) {}

func (b *BasePlayerModule[M]) OnCrossDay(natural bool, daysUnix ...int64) {}

func (b *BasePlayerModule[M]) OnCrossWeek(natural bool, daysUnix ...int64) {}

func (b *BasePlayerModule[M]) OnlineFun(nowUnix int64) {}

func (b *BasePlayerModule[M]) OfflineFun(nowUnix int64) {}
