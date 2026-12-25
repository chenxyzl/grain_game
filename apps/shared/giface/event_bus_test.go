package giface

import (
	"slices"
	"strings"
	"testing"
)

type testAlphaEvent struct {
	Value int
}

func (testAlphaEvent) EventName() string { return "test.alpha" }

type testBetaEvent struct {
	Label string
}

func (testBetaEvent) EventName() string { return "test.beta" }

func TestEventBusOrderTypeIsolationAndFreeze(t *testing.T) {
	bus := NewEventBus()
	var order []string
	var betaSeen []string

	bus.Subscribe(func(ev testAlphaEvent) {
		order = append(order, "first")
		if ev.Value != 42 {
			t.Fatalf("unexpected alpha value %d", ev.Value)
		}
	})
	bus.Subscribe(func(ev testAlphaEvent) {
		order = append(order, "second")
	})
	bus.Subscribe(func(ev testBetaEvent) {
		betaSeen = append(betaSeen, ev.Label)
	})

	if got := bus.SubscriberCount[testAlphaEvent](); got != 2 {
		t.Fatalf("expected 2 alpha subscribers, got %d", got)
	}
	if bus.IsFrozen() {
		t.Fatal("bus should not be frozen before Freeze()")
	}
	bus.Freeze()
	if !bus.IsFrozen() {
		t.Fatal("bus should report frozen after Freeze()")
	}

	if invoked := bus.Emit(testAlphaEvent{Value: 42}); invoked != 2 {
		t.Fatalf("expected 2 alpha invocations, got %d", invoked)
	}
	if !slices.Equal(order, []string{"first", "second"}) {
		t.Fatalf("expected registration order, got %v", order)
	}
	if len(betaSeen) != 0 {
		t.Fatalf("beta listener should not be triggered by alpha event: %v", betaSeen)
	}

	if invoked := bus.Emit(testBetaEvent{Label: "hello"}); invoked != 1 || !slices.Equal(betaSeen, []string{"hello"}) {
		t.Fatalf("unexpected beta dispatch: invoked=%d seen=%v", invoked, betaSeen)
	}

	// Subscribing after Freeze must fail fast with a panic.
	var panicked bool
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
			}
		}()
		bus.Subscribe(func(testAlphaEvent) {})
	}()
	if !panicked {
		t.Fatal("expected panic when subscribing to a frozen EventBus")
	}
}

func TestEventBusPanicIsolation(t *testing.T) {
	bus := NewEventBus()
	var (
		panicEvent string
		panicVal   any
		panicTrace string
		afterRan   bool
	)
	bus.SetHooks(
		func(eventName string, recovered any, trace string) {
			panicEvent = eventName
			panicVal = recovered
			panicTrace = trace
		},
		nil,
	)

	bus.Subscribe(func(testAlphaEvent) {
		panic("boom listener")
	})
	bus.Subscribe(func(ev testAlphaEvent) {
		afterRan = ev.Value == 7
	})

	invoked := bus.Emit(testAlphaEvent{Value: 7})
	if invoked != 2 {
		t.Fatalf("expected both listeners invoked despite first panicking, got %d", invoked)
	}
	if !afterRan {
		t.Fatal("expected sibling listener to still execute after first listener panicked")
	}
	if panicEvent != "test.alpha" || panicVal != "boom listener" || !strings.Contains(panicTrace, "TestEventBusPanicIsolation") {
		t.Fatalf("unexpected panic hook payload: event=%q val=%v trace=%q", panicEvent, panicVal, panicTrace)
	}
}

func TestEventBusMaxDepthGuardAndRecovery(t *testing.T) {
	bus := NewEventBus()
	bus.SetMaxDepth(3)

	var (
		count      int
		droppedEv  string
		droppedAt  int
		droppedMax int
	)
	bus.SetHooks(nil, func(eventName string, depth int, maxDepth int) {
		droppedEv = eventName
		droppedAt = depth
		droppedMax = maxDepth
	})

	bus.Subscribe(func(ev testAlphaEvent) {
		count++
		bus.Emit(testAlphaEvent{Value: ev.Value + 1})
	})

	bus.Emit(testAlphaEvent{Value: 1})
	if count != 3 {
		t.Fatalf("expected recursion capped at maxDepth=3, got %d", count)
	}
	if droppedEv != "test.alpha" || droppedAt != 4 || droppedMax != 3 {
		t.Fatalf("unexpected maxDepth hook: event=%q depth=%d max=%d", droppedEv, droppedAt, droppedMax)
	}

	// Depth must unwind cleanly so subsequent independent Emit calls still dispatch.
	count = 0
	bus.Emit(testAlphaEvent{Value: 100})
	if count != 3 {
		t.Fatalf("expected bus depth cleanly restored after unwind, got count=%d", count)
	}
}

func TestEventBusValidationPanics(t *testing.T) {
	bus := NewEventBus()

	assertPanic := func(name string, fn func()) {
		t.Helper()
		var ok bool
		func() {
			defer func() {
				if recover() != nil {
					ok = true
				}
			}()
			fn()
		}()
		if !ok {
			t.Fatalf("expected panic for %s", name)
		}
	}

	assertPanic("nil listener", func() {
		bus.Subscribe[testAlphaEvent](nil)
	})
	assertPanic("interface event type", func() {
		bus.Subscribe[Event](func(Event) {})
	})
	assertPanic("invalid maxDepth", func() {
		bus.SetMaxDepth(0)
	})
}

type eventTestEntity struct {
	*BaseEntity[*eventTestEntity, iEventTestModule]
}

type iEventTestModule interface {
	IModule[*eventTestEntity]
}

type eventTestModule struct {
	BaseModule[*eventTestEntity]
	received []int
}

func TestBaseEntityAndModuleEventBusIntegration(t *testing.T) {
	ent := &eventTestEntity{}
	ent.BaseEntity = NewBaseEntity[*eventTestEntity, iEventTestModule](ent)
	mod := &eventTestModule{}
	ent.RegisterModule[*eventTestModule](mod)

	mod.Subscribe(func(ev testAlphaEvent) {
		mod.received = append(mod.received, ev.Value)
	})
	ent.EventBus().Freeze()

	if n := Emit(ent, testAlphaEvent{Value: 99}); n != 1 {
		t.Fatalf("expected 1 subscriber invoked via giface.Emit, got %d", n)
	}
	if n := mod.Emit(testAlphaEvent{Value: 100}); n != 1 {
		t.Fatalf("expected 1 subscriber invoked via BaseModule.Emit, got %d", n)
	}
	if !slices.Equal(mod.received, []int{99, 100}) {
		t.Fatalf("unexpected received values: %v", mod.received)
	}
}
