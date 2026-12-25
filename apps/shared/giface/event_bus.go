package giface

import (
	"fmt"
	"grain_game/apps/shared/utils"
	"reflect"
)

const (
	// DefaultMaxEventDepth limits synchronous nested Emit chains to prevent accidental infinite recursion.
	DefaultMaxEventDepth = 8
)

// Event is the marker interface implemented by all strongly-typed intra-actor domain events.
// EventName must return a stable semantic constant (e.g. "player.monster_killed").
type Event interface {
	EventName() string
}

type eventListener struct {
	fn func(ev any)
}

// EventBus is a single-actor, lock-free, strongly-typed synchronous domain event bus.
//   - Subscriptions are registered during actor/module initialization (OnStarted) and locked via Freeze()
//     so business handlers cannot leak dynamic listeners at runtime.
//   - Emit dispatches synchronously in registration order without spawning goroutines.
//   - Built-in recursion depth protection (DefaultMaxEventDepth) and per-listener panic isolation
//     prevent cyclic event cascades or a faulty subscriber from breaking sibling listeners.
type EventBus struct {
	listeners  map[reflect.Type][]eventListener
	maxDepth   int
	depth      int
	frozen     bool
	onPanic    func(eventName string, recovered any, trace string)
	onMaxDepth func(eventName string, depth int, maxDepth int)
}

func NewEventBus() *EventBus {
	return &EventBus{
		listeners: make(map[reflect.Type][]eventListener),
		maxDepth:  DefaultMaxEventDepth,
	}
}

// SetMaxDepth configures the maximum synchronous Emit nesting depth (must be >= 1).
func (b *EventBus) SetMaxDepth(maxDepth int) {
	if maxDepth < 1 {
		panic(fmt.Sprintf("event bus maxDepth must be >= 1, got %d", maxDepth))
	}
	b.maxDepth = maxDepth
}

// SetHooks installs optional observability callbacks for subscriber panics and max-depth drops.
func (b *EventBus) SetHooks(
	onPanic func(eventName string, recovered any, trace string),
	onMaxDepth func(eventName string, depth int, maxDepth int),
) {
	b.onPanic = onPanic
	b.onMaxDepth = onMaxDepth
}

// Freeze locks the subscriber registry so subsequent Subscribe calls fail fast with a panic.
func (b *EventBus) Freeze() {
	b.frozen = true
}

// IsFrozen reports whether the subscriber registry has been frozen.
func (b *EventBus) IsFrozen() bool {
	return b != nil && b.frozen
}

// Subscribe registers a strongly-typed listener for concrete event type E.
// Panics if the bus is frozen, fn is nil, or E is an interface type.
func (b *EventBus) Subscribe[E Event](fn func(E)) {
	if b == nil {
		panic("event bus is nil")
	}
	if b.frozen {
		panic("event bus is frozen; register subscribers during OnStarted before Freeze")
	}
	if fn == nil {
		panic("nil event listener for: " + reflect.TypeFor[E]().String())
	}
	typ := reflect.TypeFor[E]()
	if typ.Kind() == reflect.Interface {
		panic("event type must be concrete, got interface: " + typ.String())
	}
	if b.listeners == nil {
		b.listeners = make(map[reflect.Type][]eventListener)
	}
	b.listeners[typ] = append(b.listeners[typ], eventListener{
		fn: func(raw any) {
			fn(raw.(E))
		},
	})
}

// Emit synchronously dispatches ev to all subscribers of concrete type E in registration order.
// Returns the number of subscribers invoked (excluding any dropped due to max-depth guard).
func (b *EventBus) Emit[E Event](ev E) int {
	if b == nil || len(b.listeners) == 0 {
		return 0
	}
	typ := reflect.TypeFor[E]()
	list := b.listeners[typ]
	if len(list) == 0 {
		return 0
	}
	maxDepth := b.maxDepth
	if maxDepth <= 0 {
		maxDepth = DefaultMaxEventDepth
	}
	if b.depth >= maxDepth {
		if b.onMaxDepth != nil {
			b.onMaxDepth(ev.EventName(), b.depth+1, maxDepth)
		}
		return 0
	}
	b.depth++
	defer func() { b.depth-- }()

	eventName := ev.EventName()
	invoked := 0
	for _, l := range list {
		invoked++
		b.invokeListener(eventName, l.fn, ev)
	}
	return invoked
}

func (b *EventBus) invokeListener(eventName string, fn func(any), ev any) {
	defer utils.Recover(func(e any, trace string) {
		if b.onPanic != nil {
			b.onPanic(eventName, e, trace)
		}
	})
	fn(ev)
}

// SubscriberCount returns the number of registered subscribers for event type E.
func (b *EventBus) SubscriberCount[E Event]() int {
	if b == nil || len(b.listeners) == 0 {
		return 0
	}
	return len(b.listeners[reflect.TypeFor[E]()])
}

// Subscribe registers a listener for event type E on entity's intra-actor EventBus.
func Subscribe[E Event](entity IEntity, fn func(E)) {
	if isNilValue(entity) {
		panic("entity is nil")
	}
	bus := entity.getEventBus()
	if bus == nil {
		panic("entity event bus is nil")
	}
	bus.Subscribe(fn)
}

// Emit synchronously dispatches ev on entity's intra-actor EventBus.
func Emit[E Event](entity IEntity, ev E) int {
	if isNilValue(entity) {
		return 0
	}
	bus := entity.getEventBus()
	if bus == nil {
		return 0
	}
	return bus.Emit(ev)
}
