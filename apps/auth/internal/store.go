package internal

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/identity"
)

// Store abstracts Auth account and session persistence.
type Store interface {
	Ping(ctx context.Context) error
	CreateAccount(ctx context.Context, usernameLower, displayName, passwordHash string, now time.Time) (*Account, error)
	GetAccountByUsername(ctx context.Context, usernameLower string) (*Account, error)
	GetAccountByID(ctx context.Context, id identity.AccountID) (*Account, error)
	CreateSession(ctx context.Context, s *Session) error
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (*Session, error)
	GetSessionByID(ctx context.Context, sessionID identity.SessionID) (*Session, error)
	RevokeSessionByTokenHash(ctx context.Context, tokenHash string, now time.Time) error
	RevokeSessionByID(ctx context.Context, sessionID identity.SessionID, now time.Time) error
	NextConnGen(ctx context.Context, id identity.AccountID) (int64, error)
	BanAccount(ctx context.Context, id identity.AccountID, reason string, until *time.Time, now time.Time) error
	UnbanAccount(ctx context.Context, id identity.AccountID, now time.Time) error
	RevokeAccountSessions(ctx context.Context, id identity.AccountID, now time.Time) error
	Close() error
}

// RateLimiter enforces fixed-window rate limits per key.
type RateLimiter interface {
	Ping(ctx context.Context) error
	Allow(ctx context.Context, key string, limit int, window time.Duration, now time.Time) (allowed bool, retryAfter time.Duration, err error)
	Close() error
}

// MemoryStore provides an in-memory Store implementation for deterministic unit tests.
type MemoryStore struct {
	mu          sync.RWMutex
	unavailable atomic.Bool
	byID        map[identity.AccountID]*Account
	byUser      map[string]identity.AccountID
	byTokenHash map[string]*Session
	bySessionID map[identity.SessionID]string
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		byID:        make(map[identity.AccountID]*Account),
		byUser:      make(map[string]identity.AccountID),
		byTokenHash: make(map[string]*Session),
		bySessionID: make(map[identity.SessionID]string),
	}
}

func (m *MemoryStore) SetUnavailable(down bool) {
	m.unavailable.Store(down)
}

func (m *MemoryStore) checkAvailable() error {
	if m.unavailable.Load() {
		return ErrStoreUnavailable
	}
	return nil
}

func (m *MemoryStore) Ping(context.Context) error {
	return m.checkAvailable()
}

func (m *MemoryStore) CreateAccount(_ context.Context, usernameLower, displayName, passwordHash string, now time.Time) (*Account, error) {
	if err := m.checkAvailable(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.byUser[usernameLower]; exists {
		return nil, ErrUsernameTaken
	}
	var id identity.AccountID
	for range 3 {
		candidate, err := GenerateAccountID()
		if err != nil {
			return nil, err
		}
		if _, exists := m.byID[candidate]; !exists {
			id = candidate
			break
		}
	}
	if id == 0 {
		return nil, ErrStoreUnavailable
	}
	acc := &Account{
		ID:            id,
		Username:      displayName,
		UsernameLower: usernameLower,
		PasswordHash:  passwordHash,
		Status:        AccountStatusActive,
		TokenVersion:  1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	m.byID[id] = cloneAccount(acc)
	m.byUser[usernameLower] = id
	return cloneAccount(acc), nil
}

func (m *MemoryStore) GetAccountByUsername(_ context.Context, usernameLower string) (*Account, error) {
	if err := m.checkAvailable(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.byUser[usernameLower]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return cloneAccount(m.byID[id]), nil
}

func (m *MemoryStore) GetAccountByID(_ context.Context, id identity.AccountID) (*Account, error) {
	if err := m.checkAvailable(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	acc, ok := m.byID[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return cloneAccount(acc), nil
}

func (m *MemoryStore) CreateSession(_ context.Context, s *Session) error {
	if err := m.checkAvailable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := cloneSession(s)
	m.byTokenHash[cp.TokenHash] = cp
	m.bySessionID[cp.SessionID] = cp.TokenHash
	return nil
}

func (m *MemoryStore) GetSessionByTokenHash(_ context.Context, tokenHash string) (*Session, error) {
	if err := m.checkAvailable(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.byTokenHash[tokenHash]
	if !ok {
		return nil, ErrSessionNotFound
	}
	return cloneSession(s), nil
}

func (m *MemoryStore) GetSessionByID(_ context.Context, sessionID identity.SessionID) (*Session, error) {
	if err := m.checkAvailable(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	hash, ok := m.bySessionID[sessionID]
	if !ok {
		return nil, ErrSessionNotFound
	}
	return cloneSession(m.byTokenHash[hash]), nil
}

func (m *MemoryStore) NextConnGen(_ context.Context, id identity.AccountID) (int64, error) {
	if err := m.checkAvailable(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	acc, ok := m.byID[id]
	if !ok {
		return 0, ErrAccountNotFound
	}
	acc.ConnGen++
	return acc.ConnGen, nil
}

func (m *MemoryStore) RevokeSessionByTokenHash(_ context.Context, tokenHash string, now time.Time) error {
	if err := m.checkAvailable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.byTokenHash[tokenHash]
	if !ok {
		return ErrSessionNotFound
	}
	t := now
	s.Revoked = true
	s.RevokedAt = &t
	return nil
}

func (m *MemoryStore) RevokeSessionByID(_ context.Context, sessionID identity.SessionID, now time.Time) error {
	if err := m.checkAvailable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	hash, ok := m.bySessionID[sessionID]
	if !ok {
		return ErrSessionNotFound
	}
	s := m.byTokenHash[hash]
	t := now
	s.Revoked = true
	s.RevokedAt = &t
	return nil
}

func (m *MemoryStore) BanAccount(_ context.Context, id identity.AccountID, reason string, until *time.Time, now time.Time) error {
	if err := m.checkAvailable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	acc, ok := m.byID[id]
	if !ok {
		return ErrAccountNotFound
	}
	acc.Status = AccountStatusBanned
	acc.BanReason = reason
	if until != nil {
		u := *until
		acc.BanUntil = &u
	} else {
		acc.BanUntil = nil
	}
	acc.TokenVersion++
	acc.UpdatedAt = now
	t := now
	for _, s := range m.byTokenHash {
		if s.AccountID == id && !s.Revoked {
			s.Revoked = true
			s.RevokedAt = &t
		}
	}
	return nil
}

func (m *MemoryStore) UnbanAccount(_ context.Context, id identity.AccountID, now time.Time) error {
	if err := m.checkAvailable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	acc, ok := m.byID[id]
	if !ok {
		return ErrAccountNotFound
	}
	acc.Status = AccountStatusActive
	acc.BanReason = ""
	acc.BanUntil = nil
	acc.UpdatedAt = now
	return nil
}

func (m *MemoryStore) RevokeAccountSessions(_ context.Context, id identity.AccountID, now time.Time) error {
	if err := m.checkAvailable(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	acc, ok := m.byID[id]
	if !ok {
		return ErrAccountNotFound
	}
	acc.TokenVersion++
	acc.UpdatedAt = now
	t := now
	for _, s := range m.byTokenHash {
		if s.AccountID == id && !s.Revoked {
			s.Revoked = true
			s.RevokedAt = &t
		}
	}
	return nil
}

func (m *MemoryStore) Close() error { return nil }

func cloneAccount(a *Account) *Account {
	if a == nil {
		return nil
	}
	cp := *a
	if a.BanUntil != nil {
		u := *a.BanUntil
		cp.BanUntil = &u
	}
	return &cp
}

func cloneSession(s *Session) *Session {
	if s == nil {
		return nil
	}
	cp := *s
	if s.RevokedAt != nil {
		t := *s.RevokedAt
		cp.RevokedAt = &t
	}
	return &cp
}

type rateBucket struct {
	count   int
	resetAt time.Time
}

// MemoryRateLimiter provides an in-memory fixed-window RateLimiter for unit tests.
type MemoryRateLimiter struct {
	mu          sync.Mutex
	unavailable atomic.Bool
	buckets     map[string]*rateBucket
}

func NewMemoryRateLimiter() *MemoryRateLimiter {
	return &MemoryRateLimiter{buckets: make(map[string]*rateBucket)}
}

func (r *MemoryRateLimiter) SetUnavailable(down bool) {
	r.unavailable.Store(down)
}

func (r *MemoryRateLimiter) Ping(context.Context) error {
	if r.unavailable.Load() {
		return ErrStoreUnavailable
	}
	return nil
}

func (r *MemoryRateLimiter) Allow(_ context.Context, key string, limit int, window time.Duration, now time.Time) (bool, time.Duration, error) {
	if r.unavailable.Load() {
		return false, 0, ErrStoreUnavailable
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	b, ok := r.buckets[key]
	if !ok || !now.Before(b.resetAt) {
		b = &rateBucket{count: 0, resetAt: now.Add(window)}
		r.buckets[key] = b
	}
	if b.count >= limit {
		rem := b.resetAt.Sub(now)
		if rem < 0 {
			rem = 0
		}
		return false, rem, nil
	}
	b.count++
	return true, 0, nil
}

func (r *MemoryRateLimiter) Close() error { return nil }
