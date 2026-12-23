package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gomodule/redigo/redis"
	"grain_game/apps/shared/identity"
)

var (
	ErrTicketInvalid        = errors.New("ticket is invalid or already consumed")
	ErrTicketExpired        = errors.New("ticket has expired")
	ErrTicketWrongServer    = errors.New("ticket target server mismatch")
	ErrTicketWrongTransport = errors.New("ticket transport mismatch")
	ErrServerNotFound       = errors.New("target server not found")
)

// Ticket represents a short-lived one-time gate admission ticket stored by SHA-256 hash.
type Ticket struct {
	TicketHash   string             `json:"-"`
	AccountID    identity.AccountID `json:"accountId"`
	SessionID    identity.SessionID `json:"sessionId"`
	TokenVersion int64              `json:"tokenVersion"`
	ServerID     string             `json:"serverId"`
	Transport    string             `json:"transport,omitempty"`
	ExpiresAt    time.Time          `json:"expiresAt"`
	CreatedAt    time.Time          `json:"createdAt"`
}

func (t Ticket) String() string {
	return fmt.Sprintf("Ticket{AccountID:%d, SessionID:%q, ServerID:%q, Transport:%q}", t.AccountID, t.SessionID, t.ServerID, t.Transport)
}

// TicketStore provides atomic single-use storage for admission tickets.
type TicketStore interface {
	Ping(ctx context.Context) error
	StoreTicket(ctx context.Context, t *Ticket, ttl time.Duration) error
	ConsumeTicket(ctx context.Context, ticketHash string, now time.Time) (*Ticket, error)
	Close() error
}

// MemoryTicketStore is an in-memory atomic TicketStore for tests.
type MemoryTicketStore struct {
	mu          sync.Mutex
	unavailable atomic.Bool
	tickets     map[string]*Ticket
}

func NewMemoryTicketStore() *MemoryTicketStore {
	return &MemoryTicketStore{tickets: make(map[string]*Ticket)}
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
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *t
	m.tickets[t.TicketHash] = &cp
	return nil
}

func (m *MemoryTicketStore) ConsumeTicket(_ context.Context, ticketHash string, now time.Time) (*Ticket, error) {
	if m.unavailable.Load() {
		return nil, ErrStoreUnavailable
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tickets[ticketHash]
	if !ok {
		return nil, ErrTicketInvalid
	}
	delete(m.tickets, ticketHash)
	if !now.Before(t.ExpiresAt) {
		return nil, ErrTicketExpired
	}
	cp := *t
	return &cp, nil
}

func (m *MemoryTicketStore) Close() error { return nil }

var consumeTicketScript = redis.NewScript(1, `
local val = redis.call("GET", KEYS[1])
if not val then
    return nil
end
redis.call("DEL", KEYS[1])
return val
`)

// RedisTicketStore stores ticket digests in Redis with atomic single-use consumption.
type RedisTicketStore struct {
	pool   *redis.Pool
	prefix string
}

func NewRedisTicketStore(pool *redis.Pool, prefix string) *RedisTicketStore {
	return &RedisTicketStore{pool: pool, prefix: prefix}
}

func (r *RedisTicketStore) Ping(context.Context) error {
	conn := r.pool.Get()
	defer conn.Close()
	if _, err := redis.String(conn.Do("PING")); err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

func (r *RedisTicketStore) StoreTicket(_ context.Context, t *Ticket, ttl time.Duration) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	ms := ttl.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	conn := r.pool.Get()
	defer conn.Close()
	if _, err := conn.Do("SET", r.prefix+":"+t.TicketHash, raw, "PX", ms); err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

func (r *RedisTicketStore) ConsumeTicket(_ context.Context, ticketHash string, now time.Time) (*Ticket, error) {
	conn := r.pool.Get()
	defer conn.Close()
	raw, err := redis.Bytes(consumeTicketScript.Do(conn, r.prefix+":"+ticketHash))
	if errors.Is(err, redis.ErrNil) {
		return nil, ErrTicketInvalid
	}
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	var t Ticket
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, ErrTicketInvalid
	}
	t.TicketHash = ticketHash
	if !now.Before(t.ExpiresAt) {
		return nil, ErrTicketExpired
	}
	return &t, nil
}

func (r *RedisTicketStore) Close() error { return nil }
