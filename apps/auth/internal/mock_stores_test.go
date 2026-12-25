package internal

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/identity"
)

// MemoryStore provides an in-memory Store implementation for unit tests only.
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

// MemoryRateLimiter provides an in-memory fixed-window RateLimiter for unit tests only.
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

// MemoryTicketStore is a lock-free (sync.Map.LoadAndDelete) in-memory TicketStore for unit tests only.
type MemoryTicketStore struct {
	unavailable atomic.Bool
	tickets     sync.Map
}

func NewMemoryTicketStore() *MemoryTicketStore {
	return &MemoryTicketStore{}
}

func (m *MemoryTicketStore) SetUnavailable(down bool) {
	m.unavailable.Store(down)
}

func (m *MemoryTicketStore) Ping(context.Context) error {
	if m.unavailable.Load() {
		return ErrStoreUnavailable
	}
	return nil
}

func (m *MemoryTicketStore) StoreTicket(_ context.Context, t *Ticket, _ time.Duration) error {
	if m.unavailable.Load() {
		return ErrStoreUnavailable
	}
	cp := *t
	m.tickets.Store(t.TicketHash, &cp)
	return nil
}

func (m *MemoryTicketStore) ConsumeTicket(_ context.Context, ticketHash string, now time.Time) (*Ticket, error) {
	if m.unavailable.Load() {
		return nil, ErrStoreUnavailable
	}
	raw, ok := m.tickets.LoadAndDelete(ticketHash)
	if !ok {
		return nil, ErrTicketInvalid
	}
	t := raw.(*Ticket)
	if !now.Before(t.ExpiresAt) {
		return nil, ErrTicketExpired
	}
	cp := *t
	return &cp, nil
}

func (m *MemoryTicketStore) Close() error { return nil }

// MemoryLoginQueue provides an in-memory FIFO LoginQueue for unit tests only.
type MemoryLoginQueue struct {
	mu       sync.Mutex
	waiting  map[string][]identity.AccountID
	admitted map[string]map[identity.AccountID]time.Time
	active   map[string]int
}

func NewMemoryLoginQueue() *MemoryLoginQueue {
	return &MemoryLoginQueue{
		waiting:  make(map[string][]identity.AccountID),
		admitted: make(map[string]map[identity.AccountID]time.Time),
		active:   make(map[string]int),
	}
}

func (q *MemoryLoginQueue) Enqueue(_ context.Context, serverID string, accountID identity.AccountID, capacity int, _ time.Duration, now time.Time) (QueueStatus, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if exp, ok := q.admitted[serverID][accountID]; ok && now.Before(exp) {
		return QueueStatus{ServerID: serverID, Admitted: true, Total: len(q.waiting[serverID])}, nil
	}
	list := q.waiting[serverID]
	for i, id := range list {
		if id == accountID {
			return QueueStatus{ServerID: serverID, Queued: true, Position: i + 1, Ahead: i, Total: len(list)}, nil
		}
	}
	if capacity > 0 && len(list) >= capacity {
		return QueueStatus{ServerID: serverID, Total: len(list)}, ErrQueueFull
	}
	list = append(list, accountID)
	q.waiting[serverID] = list
	return QueueStatus{ServerID: serverID, Queued: true, Position: len(list), Ahead: len(list) - 1, Total: len(list)}, nil
}

func (q *MemoryLoginQueue) Status(_ context.Context, serverID string, accountID identity.AccountID, now time.Time) (QueueStatus, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.waiting[serverID]
	if exp, ok := q.admitted[serverID][accountID]; ok && now.Before(exp) {
		return QueueStatus{ServerID: serverID, Admitted: true, Total: len(list)}, nil
	}
	for i, id := range list {
		if id == accountID {
			return QueueStatus{ServerID: serverID, Queued: true, Position: i + 1, Ahead: i, Total: len(list)}, nil
		}
	}
	return QueueStatus{ServerID: serverID, Total: len(list)}, nil
}

func (q *MemoryLoginQueue) Leave(_ context.Context, serverID string, accountID identity.AccountID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.waiting[serverID]
	for i, id := range list {
		if id == accountID {
			q.waiting[serverID] = append(list[:i], list[i+1:]...)
			break
		}
	}
	return nil
}

func (q *MemoryLoginQueue) AdmitNext(_ context.Context, serverID string, slots int, admitTTL time.Duration, now time.Time) ([]identity.AccountID, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if slots <= 0 {
		return nil, nil
	}
	if admitTTL <= 0 {
		admitTTL = defaultQueueAdmitTTL
	}
	list := q.waiting[serverID]
	if len(list) == 0 {
		return nil, nil
	}
	if slots > len(list) {
		slots = len(list)
	}
	admitted := append([]identity.AccountID(nil), list[:slots]...)
	q.waiting[serverID] = list[slots:]
	if q.admitted[serverID] == nil {
		q.admitted[serverID] = make(map[identity.AccountID]time.Time)
	}
	exp := now.Add(admitTTL)
	for _, id := range admitted {
		q.admitted[serverID][id] = exp
	}
	return admitted, nil
}

func (q *MemoryLoginQueue) ConsumeAdmission(_ context.Context, serverID string, accountID identity.AccountID, now time.Time) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	exp, ok := q.admitted[serverID][accountID]
	if !ok {
		return false, nil
	}
	delete(q.admitted[serverID], accountID)
	return now.Before(exp), nil
}

func (q *MemoryLoginQueue) ActiveCount(_ context.Context, serverID string) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.active[serverID], nil
}

func (q *MemoryLoginQueue) SetActiveCount(_ context.Context, serverID string, count int) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.active[serverID] = count
	return nil
}
