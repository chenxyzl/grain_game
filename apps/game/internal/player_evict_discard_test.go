package internal

import (
	"testing"
	"time"

	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/identity"
)

type panickingTickModule struct {
	iface.BasePlayerModule[iface.NoModel]
}

func (m *panickingTickModule) OnTickFun(_ int64) {
	panic("simulated corrupted memory in module tick")
}

func TestPlayerTickPanicAndEvictDiscardSkipsSaveAll(t *testing.T) {
	p := NewPlayer()
	var flushCalls []iface.SaveMode
	var kickedAcc identity.AccountID
	var kickedReason string
	stopCalled := false

	p.onFlush = func(mode iface.SaveMode) error {
		flushCalls = append(flushCalls, mode)
		return nil
	}
	p.onPanicKick = func(accountID identity.AccountID, reason string) {
		kickedAcc = accountID
		kickedReason = reason
	}
	p.onIdleStop = func() {
		stopCalled = true
	}

	store := NewMemoryCharacterStore()
	ch := new(model.Character)
	ch.SetId(88001)
	ch.SetOwner(7001)
	ch.SetSchema(characterSchema)
	ch.SetServerId("s1")
	ch.SetCreatedAt(time.Now().UTC().Unix())
	baseDoc := new(model.CharBase)
	baseDoc.SetName("SafeHero")
	baseDoc.SetFaction(1)
	ch.SetBase(baseDoc)
	ch.CleanDirty()
	store.byID[88001] = ch
	cache := NewCharacterCache(store, 7001, 88001)
	if _, err := cache.Load(t.Context()); err != nil {
		t.Fatalf("load char: %v", err)
	}
	p.RegisterModule[iface.IPlayerModule](&panickingTickModule{})
	p.BindCharacter(cache)

	// Trigger onTick -> panicking module fires -> must mark discardOnStop, kick session, and request stop.
	p.onTick()
	if !p.discardOnStop {
		t.Fatalf("expected discardOnStop=true after unexpected tick panic")
	}
	if kickedAcc != 7001 || kickedReason != playerTickPanicEvictReason {
		t.Fatalf("expected panic kick for account 7001, got acc=%d reason=%q", kickedAcc, kickedReason)
	}
	if !stopCalled {
		t.Fatalf("expected RequestStop called on tick panic")
	}

	// PreStop MUST strictly skip SaveAll so corrupted memory never overwrites MongoDB!
	p.PreStop()
	if len(flushCalls) != 0 {
		t.Fatalf("expected 0 flush calls when discardOnStop=true, got %v", flushCalls)
	}
}
