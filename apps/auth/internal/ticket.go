package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// Ticket 表示 Auth 签发的一次性入服票据（仅在 Redis 存储 SHA-256 摘要，并强绑定 serverId 与 transport 防串服/串协议）。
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

var consumeTicketScript = redis.NewScript(1, `
local val = redis.call("GET", KEYS[1])
if not val then
    return nil
end
redis.call("DEL", KEYS[1])
return val
`)

// RedisTicketStore 利用 Redis Lua 原子 GET+DEL 脚本实现票据单次消费，确保并发握手仅一次成功。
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
