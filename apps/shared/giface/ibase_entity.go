package giface

import (
	"grain_game/apps/shared/utils"
	"iter"
	"reflect"

	"github.com/chenxyzl/grain"
)

// IEntity 是挂载模块的 Actor 实体通用接口。
type IEntity interface {
	grain.Actor
	getModule(typ reflect.Type) (any, bool)
	getRouter() *Router
	getEventBus() *EventBus
}

// BaseEntity 是泛型实体基类：
//   - E 为业务实体接口（如 iface.IPlayer），注入给所有挂载模块
//   - M 为该实体所管理的模块公共接口（如 iface.IPlayerModule），按注册顺序维护
//
// 借助 Go 1.27 泛型方法，实体可直接调用 RegisterModule[T] / GetModule[T] / GetModuleMust[T]、
// 继承自 Router 的 Handle / HandleAsk / Dispatch，以及单 Actor 无锁 EventBus。
type BaseEntity[E IEntity, M IModule[E]] struct {
	grain.BaseActor
	Router
	eventBus  EventBus
	owner     E
	modules   map[reflect.Type]M
	modulesSl []M
}

func NewBaseEntity[E IEntity, M IModule[E]](owner E) *BaseEntity[E, M] {
	return &BaseEntity[E, M]{
		Router:   *NewRouter(),
		eventBus: *NewEventBus(),
		owner:    owner,
		modules:  make(map[reflect.Type]M),
	}
}

/*---------------------------------------actor life---------------------------------------*/

func (e *BaseEntity[E, M]) Receive(ctx grain.Context) {
	e.Dispatch(ctx)
}

func (e *BaseEntity[E, M]) getModule(typ reflect.Type) (any, bool) {
	if e == nil || e.modules == nil {
		return nil, false
	}
	v, ok := e.modules[typ]
	return v, ok
}

func (e *BaseEntity[E, M]) getRouter() *Router {
	if e == nil {
		return nil
	}
	return &e.Router
}

func (e *BaseEntity[E, M]) getEventBus() *EventBus {
	if e == nil {
		return nil
	}
	return &e.eventBus
}

// EventBus returns the actor-owned lock-free domain event bus.
func (e *BaseEntity[E, M]) EventBus() *EventBus {
	return e.getEventBus()
}

// RegisterModule 按类型 T（通常为模块接口类型，如 iface.IBag）注册模块。
// 重复注册、传入 nil 或未实现 M 时会 panic。
func (e *BaseEntity[E, M]) RegisterModule[T IModule[E]](module T) {
	if isNilValue(module) {
		panic("nil module: " + reflect.TypeFor[T]().String())
	}
	typ := reflect.TypeFor[T]()
	if e.modules == nil {
		e.modules = make(map[reflect.Type]M)
	}
	if _, ok := e.modules[typ]; ok {
		panic("duplicate module: " + typ.String())
	}
	m, ok := any(module).(M)
	if !ok {
		panic("module " + typ.String() + " does not implement " + reflect.TypeFor[M]().String())
	}
	module.init(e.owner)
	e.modules[typ] = m
	e.modulesSl = append(e.modulesSl, m)
}

// GetModule 获取已注册的 T 类型模块。
func (e *BaseEntity[E, M]) GetModule[T IModule[E]]() (T, bool) {
	return getModuleByType[T](e)
}

// GetModuleMust 获取已注册的 T 类型模块，未找到时 panic(*ret.Error)。
func (e *BaseEntity[E, M]) GetModuleMust[T IModule[E]]() T {
	mod, ok := e.GetModule[T]()
	utils.MustTrue(ok, "module not found: "+reflect.TypeFor[T]().String())
	return mod
}

// Modules 返回按注册顺序保存的模块列表。
func (e *BaseEntity[E, M]) Modules() []M {
	return e.modulesSl
}

// RangeModules 按注册顺序迭代所有模块。
func (e *BaseEntity[E, M]) RangeModules() iter.Seq[M] {
	return func(yield func(M) bool) {
		for _, m := range e.modulesSl {
			if !yield(m) {
				return
			}
		}
	}
}

// Get 通过实体接口按类型 T 获取模块（供仅持有 IEntity 接口的调用方使用）。
func Get[T any](entity IEntity) (T, bool) {
	return getModuleByType[T](entity)
}

// GetMust 通过实体接口按类型 T 获取模块，未找到时 panic(*ret.Error)。
func GetMust[T any](entity IEntity) T {
	mod, ok := Get[T](entity)
	utils.MustTrue(ok, "module not found: "+reflect.TypeFor[T]().String())
	return mod
}

func getModuleByType[T any](entity IEntity) (T, bool) {
	var zero T
	if isNilValue(entity) {
		return zero, false
	}
	v, ok := entity.getModule(reflect.TypeFor[T]())
	if !ok {
		return zero, false
	}
	mod, ok := v.(T)
	if !ok {
		return zero, false
	}
	return mod, true
}

func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
