package internal

import (
	"context"
	"errors"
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

// OnlineSessionManager 实现单账号单在线角色、连接代次（ConnGen）顶号防回写、租约续期与断线重连宽限期。
// 由各自 AccountActor（或 AdminActor 全局在线视图）私有持有并配合 ScheduleOnce 定时器驱动，零锁、零后台扫表协程。
type OnlineSessionManager struct {
	opts   OnlineOptions
	states map[identity.AccountID]*AccountOnlineState
}

func NewOnlineSessionManager(opts OnlineOptions) *OnlineSessionManager {
	return &OnlineSessionManager{
		opts:   opts.withDefaults(),
		states: make(map[identity.AccountID]*AccountOnlineState),
	}
}

func (m *OnlineSessionManager) LeaseTTL() time.Duration    { return m.opts.LeaseTTL }
func (m *OnlineSessionManager) GracePeriod() time.Duration { return m.opts.GracePeriod }

// BeginSelect 校验连接代次并判定选角行为：旧连接直接拒绝；宽限期内或同角色高代次顶号复用现有 Avatar；
// 切换为该账号下另一角色时返回需清理的旧角色 ID 并触发踢旧通知。
func (m *OnlineSessionManager) BeginSelect(accountID identity.AccountID, charID identity.CharacterID, sessionID identity.SessionID, connGen int64) (evictChar identity.CharacterID, reusedAvatar bool, err error) {
	now := m.opts.Now()
	cur := m.states[accountID]
	if cur != nil {
		if connGen > 0 && connGen < cur.ConnGen {
			return 0, false, errStaleConnGen
		}
		if cur.CharacterID == charID && cur.GraceUntil != nil && now.Before(*cur.GraceUntil) {
			reusedAvatar = true
		} else if cur.CharacterID == charID && connGen > cur.ConnGen {
			reusedAvatar = true
			if m.opts.OnKick != nil {
				m.opts.OnKick(accountID, connGen, "superseded")
			}
		} else if cur.CharacterID != 0 && cur.CharacterID != charID {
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
// A delayed disconnect from a superseded connection generation is ignored.
func (m *OnlineSessionManager) OnDisconnect(accountID identity.AccountID, charID identity.CharacterID, connGen int64) (enteredGrace bool) {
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
func (m *OnlineSessionManager) ExplicitLeave(accountID identity.AccountID, charID identity.CharacterID, connGen int64) error {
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

	released := make([]identity.CharacterID, 0, len(toRelease))
	for _, item := range toRelease {
		if spawner != nil && item.char > 0 {
			_ = spawner.LeaveWorld(ctx, item.char, item.gen)
		}
		released = append(released, item.char)
	}
	return released
}

// UpsertPresence updates a presence record inside AdminActor's local online view.
func (m *OnlineSessionManager) UpsertPresence(st AccountOnlineState) {
	cp := st
	m.states[st.AccountID] = &cp
}

func (m *OnlineSessionManager) State(accountID identity.AccountID) *AccountOnlineState {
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

func (m *OnlineSessionManager) ListActive() []AccountOnlineState {
	out := make([]AccountOnlineState, 0, len(m.states))
	for _, st := range m.states {
		if st == nil {
			continue
		}
		out = append(out, *st)
	}
	return out
}

// FindByCharacter returns the active (non-expired) online session binding for charID, if any.
func (m *OnlineSessionManager) FindByCharacter(charID identity.CharacterID) (AccountOnlineState, bool) {
	if charID <= 0 {
		return AccountOnlineState{}, false
	}
	now := m.opts.Now()
	for _, st := range m.states {
		if st == nil || st.CharacterID != charID {
			continue
		}
		if st.GraceUntil != nil && !now.Before(*st.GraceUntil) {
			continue
		}
		if st.DisconnectedAt == nil && !st.LeaseUntil.IsZero() && !now.Before(st.LeaseUntil) {
			continue
		}
		return *st, true
	}
	return AccountOnlineState{}, false
}

// IsCharacterOnline reports whether charID currently holds an active online session or reconnect grace window.
func (m *OnlineSessionManager) IsCharacterOnline(charID identity.CharacterID) bool {
	_, ok := m.FindByCharacter(charID)
	return ok
}

func (m *OnlineSessionManager) ForceEvict(accountID identity.AccountID) (AccountOnlineState, bool) {
	cur, ok := m.states[accountID]
	if !ok || cur == nil {
		return AccountOnlineState{}, false
	}
	cp := *cur
	delete(m.states, accountID)
	return cp, true
}

func (m *OnlineSessionManager) ForceEvictAll() []AccountOnlineState {
	out := make([]AccountOnlineState, 0, len(m.states))
	for id, st := range m.states {
		if st != nil {
			out = append(out, *st)
		}
		delete(m.states, id)
	}
	return out
}
