// Package rpcx provides a strongly-typed, lock-free external client RPC dispatcher
// shared by PlayerActor modules, AccountActor, and peripheral game services.
package rpcx

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/traceid"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// Error represents a structured external RPC error mapped directly onto ReplyPack.
type Error struct {
	Code int32
	Msg  string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Msg
}

func NewError(code int32, msg string) error { return &Error{Code: code, Msg: msg} }
func BadRequest(msg string) error           { return &Error{Code: 400, Msg: msg} }
func Unauthorized(msg string) error         { return &Error{Code: 401, Msg: msg} }
func Forbidden(msg string) error            { return &Error{Code: 403, Msg: msg} }
func NotFound(msg string) error             { return &Error{Code: 404, Msg: msg} }
func Conflict(msg string) error             { return &Error{Code: 409, Msg: msg} }
func Internal(msg string) error             { return &Error{Code: 500, Msg: msg} }
func NotImplemented(msg string) error       { return &Error{Code: 501, Msg: msg} }
func Unavailable(msg string) error          { return &Error{Code: 503, Msg: msg} }

// ServiceCall carries verified Gate-authenticated caller context for peripheral service RPCs.
type ServiceCall struct {
	AccountID   identity.AccountID
	CharacterID identity.CharacterID
	SessionID   identity.SessionID
	ConnGen     int64
	GateID      string
	TraceID     string
}

type rawHandler[C any] func(ctx context.Context, call C, raw []byte) (proto.Message, error)

// Dispatcher routes external ret.ReqPack messages by ret.Rpc_Id to strongly-typed handlers.
// Handlers are registered at init/startup time and dispatched serially inside the owning actor
// (or read-only across goroutines after freeze), requiring no mutexes.
type Dispatcher[C any] struct {
	serviceName string
	handlers    map[ret.Rpc_Id]rawHandler[C]
}

func NewDispatcher[C any]() *Dispatcher[C] {
	return &Dispatcher[C]{serviceName: "game", handlers: make(map[ret.Rpc_Id]rawHandler[C])}
}

// SetServiceName labels Prometheus RPC metrics emitted by this Dispatcher (call at init time).
func (d *Dispatcher[C]) SetServiceName(name string) {
	if d != nil && name != "" {
		d.serviceName = name
	}
}

func (d *Dispatcher[C]) register(id ret.Rpc_Id, h rawHandler[C]) {
	if id == ret.Rpc_Null {
		panic("rpcx: cannot register Rpc_Null")
	}
	if d.handlers == nil {
		d.handlers = make(map[ret.Rpc_Id]rawHandler[C])
	}
	if _, dup := d.handlers[id]; dup {
		panic(fmt.Sprintf("rpcx: duplicate handler for rpc %s (%d)", id.String(), id))
	}
	d.handlers[id] = h
}

// Has reports whether a handler is registered for id.
func (d *Dispatcher[C]) Has(id ret.Rpc_Id) bool {
	if d == nil {
		return false
	}
	_, ok := d.handlers[id]
	return ok
}

// Handle registers a strongly-typed request/reply handler for id with zero-reflection allocation.
func Handle[C any, Req any, ReqPtr interface {
	*Req
	proto.Message
}, Resp proto.Message](
	d *Dispatcher[C],
	id ret.Rpc_Id,
	fn func(ctx context.Context, call C, req ReqPtr) (Resp, error),
) {
	if fn == nil {
		panic(fmt.Sprintf("rpcx: nil handler for rpc %s (%d)", id.String(), id))
	}
	d.register(id, func(ctx context.Context, call C, raw []byte) (proto.Message, error) {
		var body Req
		reqPtr := ReqPtr(&body)
		if len(raw) > 0 {
			if err := proto.Unmarshal(raw, reqPtr); err != nil {
				return nil, BadRequest("invalid request payload")
			}
		}
		resp, err := fn(ctx, call, reqPtr)
		if err != nil {
			return nil, err
		}
		return resp, nil
	})
}

// Dispatch executes the handler registered for req.RpcId and returns a populated ReplyPack.
// Unstructured Go errors are mapped to code 409 (business conflict) with err.Error().
func (d *Dispatcher[C]) Dispatch(ctx context.Context, call C, req *ret.ReqPack) *ret.ReplyPack {
	if req == nil {
		return &ret.ReplyPack{Code: 400, Msg: "invalid request"}
	}
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	if d == nil {
		reply.Code = 404
		return reply
	}
	h, ok := d.handlers[ret.Rpc_Id(req.RpcId)]
	if !ok {
		reply.Code = 404
		return reply
	}
	start := time.Now()
	svcName := d.serviceName
	if svcName == "" {
		svcName = "rpc"
	}
	out, err := h(ctx, call, req.Data)
	if err != nil {
		if bizErr, ok := errcode.As(err); ok {
			reply.Code = bizErr.Code
			reply.Msg = bizErr.Msg
			if len(bizErr.Params) > 0 {
				reply.ErrParams = append([]string(nil), bizErr.Params...)
			}
			metrics.ObserveRPC(svcName, req.RpcId, reply.Code, time.Since(start))
			return reply
		}
		var rpcErr *Error
		if errors.As(err, &rpcErr) {
			reply.Code = rpcErr.Code
			reply.Msg = rpcErr.Msg
			metrics.ObserveRPC(svcName, req.RpcId, reply.Code, time.Since(start))
			return reply
		}
		reply.Code = 409
		reply.Msg = err.Error()
		metrics.ObserveRPC(svcName, req.RpcId, reply.Code, time.Since(start))
		return reply
	}
	if !isNilMessage(out) {
		raw, mErr := proto.Marshal(out)
		if mErr != nil {
			reply.Code = 500
			metrics.ObserveRPC(svcName, req.RpcId, reply.Code, time.Since(start))
			return reply
		}
		reply.Data = raw
	}
	metrics.ObserveRPC(svcName, req.RpcId, reply.Code, time.Since(start))
	return reply
}

// DispatchServiceRPC validates a Gate ServiceRPC envelope and dispatches it through d.
func DispatchServiceRPC(
	ctx context.Context,
	d *Dispatcher[ServiceCall],
	env *pbi.ServiceRPC,
	onVerified func(ServiceCall),
) *ret.ReplyPack {
	if env == nil || env.Req == nil {
		return &ret.ReplyPack{Code: 400, Msg: "invalid request"}
	}
	charID := identity.CharacterID(env.CharacterId)
	if charID <= 0 {
		return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 403, Msg: "character not selected"}
	}
	call := ServiceCall{
		AccountID:   identity.AccountID(env.AccountId),
		CharacterID: charID,
		SessionID:   identity.SessionID(env.SessionId),
		ConnGen:     env.ConnGen,
		GateID:      env.GateId,
		TraceID:     env.TraceId,
	}
	if env.TraceId != "" {
		ctx = traceid.WithContext(ctx, env.TraceId)
	}
	if onVerified != nil {
		onVerified(call)
	}
	return d.Dispatch(ctx, call, env.Req)
}

func isNilMessage(m proto.Message) bool {
	if m == nil {
		return true
	}
	rv := reflect.ValueOf(m)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}
