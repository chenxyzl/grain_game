package internal

import (
	"context"
	"errors"
	"sync"
	"time"

	"grain_game/apps/shared/identity"
)

var (
	errStaleConnGen   = errors.New("stale connection generation")
	errLeaseExpired   = errors.New("session lease expired")
	errNotBoundOnline = errors.New("character not actively bound")
)

// OnlineOptions configures single-online-character lease and reconnect grace durations.
type OnlineOptions struct {
	LeaseTTL    time.Duration
	GracePeriod time.Duration
	Now         func() time.Time
	OnKick      func(accountID identity.AccountID, newConnGen int64, reason string)
}

func (o OnlineOptions) withDefaults() OnlineOptions {
	if o.LeaseTTL <= 0 {
		o.LeaseTTL = 30 * time.Second
	}
	if o.GracePeriod <= 0 {
		o.GracePeriod = 30 * time.Second
	}
	if o.Now == nil {
		o.Now = func() time.Time { return time.Now().UTC() }
	}
	return o
}

// AccountOnlineState tracks the single active character binding for an account.
type AccountOnlineState struct {
	AccountID      identity.AccountID
	CharacterID    identity.CharacterID
	SessionID      identity.SessionID
	ConnGen        int64
	LeaseUntil     time.Time
	DisconnectedAt *time.Time
	GraceUntil     *time.Time
}

// OnlineSessionManager enforces one active online character per account,
// connection-generation eviction, leases, explicit logout, and reconnect grace windows.
type OnlineSessionManager struct {
	mu     sync.Mutex
	opts   OnlineOptions
	states map[identity.AccountID]*AccountOnlineState
}

func NewOnlineSessionManager(opts OnlineOptions) *OnlineSessionManager {
	return &OnlineSessionManager{
		opts:   opts.withDefaults(),
		states: make(map[identity.AccountID]*AccountOnlineState),
	}
}

// BeginSelect validates connGen and determines whether this selection replaces an older
// character binding or reuses an existing Avatar within the reconnect grace window.
func (m *OnlineSessionManager) BeginSelect(accountID identity.AccountID, charID identity.CharacterID, sessionID identity.SessionID, connGen int64) (evictChar identity.CharacterID, reusedAvatar bool, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.opts.Now()
	cur := m.states[accountID]
	if cur != nil {
		if connGen > 0 && connGen < cur.ConnGen {
			return 0, false, errStaleConnGen
		}
		if cur.CharacterID == charID && cur.GraceUntil != nil && now.Before(*cur.GraceUntil) {
			// Reconnecting to the same character within grace period: reuse Avatar!
			reusedAvatar = true
		} else if cur.CharacterID == charID && connGen > cur.ConnGen {
			// Same character evicted by newer login (顶号): reuse Avatar under new gen and kick old conn!
			reusedAvatar = true
			if m.opts.OnKick != nil {
				m.opts.OnKick(accountID, connGen, "superseded")
			}
		} else if cur.CharacterID != 0 && cur.CharacterID != charID {
			// Switching to another character (after eviction or during grace): leave old character first!
			evictChar = cur.CharacterID
			if connGen > cur.ConnGen && m.opts.OnKick != nil {
				m.opts.OnKick(accountID, connGen, "superseded")
			}
		}
	}
	return evictChar, reusedAvatar, nil
}

// CommitSelect records the active online binding after World spawn/refresh succeeds.
func (m *OnlineSessionManager) CommitSelect(accountID identity.AccountID, charID identity.CharacterID, sessionID identity.SessionID, connGen int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.states[accountID]
	if cur != nil && connGen > 0 && connGen < cur.ConnGen {
		return errStaleConnGen
	}
	now := m.opts.Now()
	m.states[accountID] = &AccountOnlineState{
		AccountID:   accountID,
		CharacterID: charID,
		SessionID:   sessionID,
		ConnGen:     connGen,
		LeaseUntil:  now.Add(m.opts.LeaseTTL),
	}
	return nil
}

// CheckWrite validates that an in-world write/move comes from the latest connection generation
// and holds an unexpired lease for the bound character.
func (m *OnlineSessionManager) CheckWrite(accountID identity.AccountID, charID identity.CharacterID, connGen int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.states[accountID]
	if cur == nil {
		return errNotBoundOnline
	}
	if connGen > 0 && connGen < cur.ConnGen {
		return errStaleConnGen
	}
	if cur.CharacterID != charID {
		return errNotBoundOnline
	}
	now := m.opts.Now()
	if cur.DisconnectedAt != nil {
		return errStaleConnGen
	}
	if !now.Before(cur.LeaseUntil) {
		return errLeaseExpired
	}
	return nil
}

// RenewLease extends the active lease when account, character, and connGen match.
func (m *OnlineSessionManager) RenewLease(accountID identity.AccountID, charID identity.CharacterID, connGen int64) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.states[accountID]
	if cur == nil || cur.CharacterID != charID {
		return time.Time{}, errNotBoundOnline
	}
	if connGen > 0 && connGen < cur.ConnGen {
		return time.Time{}, errStaleConnGen
	}
	now := m.opts.Now()
	if !now.Before(cur.LeaseUntil) {
		return time.Time{}, errLeaseExpired
	}
	cur.LeaseUntil = now.Add(m.opts.LeaseTTL)
	return cur.LeaseUntil, nil
}

// OnDisconnect puts the active binding into the reconnect grace period.
// A delayed disconnect from a superseded connection generation is ignored!
func (m *OnlineSessionManager) OnDisconnect(accountID identity.AccountID, charID identity.CharacterID, connGen int64) (enteredGrace bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.states[accountID]
	if cur == nil {
		return false
	}
	if connGen > 0 && connGen != cur.ConnGen {
		return false
	}
	if charID != 0 && cur.CharacterID != charID {
		return false
	}
	now := m.opts.Now()
	t := now
	g := now.Add(m.opts.GracePeriod)
	cur.DisconnectedAt = &t
	cur.GraceUntil = &g
	return true
}

// ExplicitLeave removes the active online binding immediately on LeaveWorld or logout.
// Rejects stale connGen so an evicted connection cannot tear down a newer session.
func (m *OnlineSessionManager) ExplicitLeave(accountID identity.AccountID, charID identity.CharacterID, connGen int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.states[accountID]
	if cur == nil {
		return nil
	}
	if connGen > 0 && connGen < cur.ConnGen {
		return errStaleConnGen
	}
	if charID != 0 && cur.CharacterID != charID {
		return errNotBoundOnline
	}
	delete(m.states, accountID)
	return nil
}

// SweepExpired releases any character whose reconnect grace window or active lease has expired.
func (m *OnlineSessionManager) SweepExpired(ctx context.Context, spawner WorldSpawner) []identity.CharacterID {
	m.mu.Lock()
	now := m.opts.Now()
	type expired struct {
		acc  identity.AccountID
		char identity.CharacterID
		gen  int64
	}
	var toRelease []expired
	for accID, st := range m.states {
		if st.GraceUntil != nil && !now.Before(*st.GraceUntil) {
			toRelease = append(toRelease, expired{acc: accID, char: st.CharacterID, gen: st.ConnGen})
			delete(m.states, accID)
		} else if st.DisconnectedAt == nil && !now.Before(st.LeaseUntil) {
			toRelease = append(toRelease, expired{acc: accID, char: st.CharacterID, gen: st.ConnGen})
			delete(m.states, accID)
		}
	}
	m.mu.Unlock()

	released := make([]identity.CharacterID, 0, len(toRelease))
	for _, item := range toRelease {
		if spawner != nil && item.char > 0 {
			_ = spawner.LeaveWorld(ctx, item.char, item.gen)
		}
		released = append(released, item.char)
	}
	return released
}

// State returns a snapshot of the account's current online state (nil if offline).
func (m *OnlineSessionManager) State(accountID identity.AccountID) *AccountOnlineState {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.states[accountID]
	if cur == nil {
		return nil
	}
	cp := *cur
	if cur.DisconnectedAt != nil {
		t := *cur.DisconnectedAt
		cp.DisconnectedAt = &t
	}
	if cur.GraceUntil != nil {
		g := *cur.GraceUntil
		cp.GraceUntil = &g
	}
	return &cp
}

// ListActive returns a snapshot of all currently tracked online sessions.
func (m *OnlineSessionManager) ListActive() []AccountOnlineState {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AccountOnlineState, 0, len(m.states))
	for _, st := range m.states {
		if st == nil {
			continue
		}
		cp := *st
		out = append(out, cp)
	}
	return out
}

// ForceEvict removes an account from online state (used by GM kick / character deletion).
func (m *OnlineSessionManager) ForceEvict(accountID identity.AccountID) (AccountOnlineState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.states[accountID]
	if !ok || cur == nil {
		return AccountOnlineState{}, false
	}
	cp := *cur
	delete(m.states, accountID)
	return cp, true
}

// ForceEvictAll removes all active online sessions (used by Ops maintenance kick-all).
func (m *OnlineSessionManager) ForceEvictAll() []AccountOnlineState {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AccountOnlineState, 0, len(m.states))
	for id, st := range m.states {
		if st != nil {
			out = append(out, *st)
		}
		delete(m.states, id)
	}
	return out
}

// StartSweeper launches a background goroutine that periodically releases expired
// reconnect grace windows and expired session leases until ctx is canceled.
func (m *OnlineSessionManager) StartSweeper(ctx context.Context, interval time.Duration, spawner WorldSpawner) func() {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	sweepCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-sweepCtx.Done():
				return
			case <-ticker.C:
				reqCtx, reqCancel := context.WithTimeout(sweepCtx, 4*time.Second)
				m.SweepExpired(reqCtx, spawner)
				reqCancel()
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
