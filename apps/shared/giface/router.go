package giface

import (
	"reflect"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
)

// Router 按 proto.Message 具体类型分发消息，借助 Go 1.27 泛型方法消除冗长的 type switch。
type Router struct {
	handlers map[reflect.Type]func(ctx grain.Context)
}

func NewRouter() *Router {
	return &Router{handlers: make(map[reflect.Type]func(ctx grain.Context))}
}

// Handle 注册单向消息处理函数（Tell/Notify），类型参数 Req 可由回调签名自动推导。
func (r *Router) Handle[Req proto.Message](fn func(ctx grain.Context, req Req)) {
	if fn == nil {
		panic("nil handler for message: " + reflect.TypeFor[Req]().String())
	}
	typ := reflect.TypeFor[Req]()
	if typ.Kind() == reflect.Interface {
		panic("handler message type must be concrete, got interface: " + typ.String())
	}
	r.register(typ, func(ctx grain.Context) {
		fn(ctx, ctx.Message().(Req))
	})
}

// HandleAsk 注册请求-应答处理函数（Ask），自动执行 ctx.Reply / ctx.ReplyError。
func (r *Router) HandleAsk[Req proto.Message, Resp proto.Message](fn func(ctx grain.Context, req Req) (Resp, error)) {
	if fn == nil {
		panic("nil ask handler for message: " + reflect.TypeFor[Req]().String())
	}
	r.Handle(func(ctx grain.Context, req Req) {
		resp, err := fn(ctx, req)
		if err != nil {
			ctx.ReplyError(err)
			return
		}
		if !isNilValue(resp) {
			ctx.Reply(resp)
		}
	})
}

func (r *Router) register(typ reflect.Type, fn func(ctx grain.Context)) {
	if r.handlers == nil {
		r.handlers = make(map[reflect.Type]func(ctx grain.Context))
	}
	if _, exists := r.handlers[typ]; exists {
		panic("duplicate handler for message: " + typ.String())
	}
	r.handlers[typ] = fn
}

// Dispatch 按消息实际类型分发至已注册的处理器，命中返回 true。
func (r *Router) Dispatch(ctx grain.Context) bool {
	if r == nil || len(r.handlers) == 0 || ctx == nil || ctx.Message() == nil {
		return false
	}
	fn, ok := r.handlers[reflect.TypeOf(ctx.Message())]
	if !ok {
		return false
	}
	fn(ctx)
	return true
}
