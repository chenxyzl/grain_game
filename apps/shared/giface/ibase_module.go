package giface

import (
	"grain_game/apps/shared/utils"
	"reflect"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
)

// IModule 是挂载到实体 E 上的通用模块接口。
type IModule[E IEntity] interface {
	init(entity E)
	GetEntity() E
}

// BaseModule 提供强类型实体绑定、跨模块泛型查询以及向所属实体注册消息处理器的能力。
type BaseModule[E IEntity] struct {
	entity E
}

func (m *BaseModule[E]) init(entity E) {
	m.entity = entity
}

func (m *BaseModule[E]) GetEntity() E {
	return m.entity
}

// GetModule 获取同实体上注册的 T 类型模块。
func (m *BaseModule[E]) GetModule[T IModule[E]]() (T, bool) {
	return getModuleByType[T](m.entity)
}

// GetModuleMust 获取同实体上注册的 T 类型模块，未找到时 panic(*ret.Error)。
func (m *BaseModule[E]) GetModuleMust[T IModule[E]]() T {
	mod, ok := m.GetModule[T]()
	utils.MustTrue(ok, "module not found: "+reflect.TypeFor[T]().String())
	return mod
}

// Handle 向所属实体的路由器注册单向消息处理器。
func (m *BaseModule[E]) Handle[Req proto.Message](fn func(ctx grain.Context, req Req)) {
	r := m.mustRouter()
	r.Handle(fn)
}

// HandleAsk 向所属实体的路由器注册请求-应答消息处理器。
func (m *BaseModule[E]) HandleAsk[Req proto.Message, Resp proto.Message](fn func(ctx grain.Context, req Req) (Resp, error)) {
	r := m.mustRouter()
	r.HandleAsk(fn)
}

// Subscribe 向所属实体的领域事件总线注册强类型事件监听器（仅限 OnStarted 阶段调用）。
func (m *BaseModule[E]) Subscribe[Ev Event](fn func(Ev)) {
	b := m.mustEventBus()
	b.Subscribe(fn)
}

// Emit 向所属实体的领域事件总线同步派发强类型领域事件。
func (m *BaseModule[E]) Emit[Ev Event](ev Ev) int {
	if isNilValue(m.entity) {
		return 0
	}
	b := m.entity.getEventBus()
	if b == nil {
		return 0
	}
	return b.Emit(ev)
}

func (m *BaseModule[E]) mustRouter() *Router {
	if isNilValue(m.entity) {
		panic("module entity not initialized")
	}
	r := m.entity.getRouter()
	if r == nil {
		panic("entity router is nil")
	}
	return r
}

func (m *BaseModule[E]) mustEventBus() *EventBus {
	if isNilValue(m.entity) {
		panic("module entity not initialized")
	}
	b := m.entity.getEventBus()
	if b == nil {
		panic("entity event bus is nil")
	}
	return b
}
