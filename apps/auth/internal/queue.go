package internal

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/gomodule/redigo/redis"
	"grain_game/apps/shared/identity"
)

const (
	defaultQueueCapacity    = 10000
	defaultQueueTTL         = 5 * time.Minute
	defaultQueueAdmitTTL    = 2 * time.Minute
	queueKeyPrefixWaiting   = "queue:wait:"
	queueKeyPrefixAdmitted  = "queue:admit:"
	queueKeyPrefixOnlineCnt = "queue:online:"
)

var (
	ErrQueueFull        = errors.New("login queue is full")
	ErrQueueUnavailable = errors.New("login queue unavailable")
)

// QueueRequiredError is returned by IssueTicket when the target server has reached QueueMaxOnline
// and the account must wait in the FIFO login queue before receiving a Gate ticket.
type QueueRequiredError struct {
	Status QueueStatus
}

func (e QueueRequiredError) Error() string {
	return fmt.Sprintf("server full, queued at position %d/%d", e.Status.Position, e.Status.Total)
}

// QueueStatus reports an account's current FIFO queue position or admission state for a server.
type QueueStatus struct {
	ServerID string `json:"serverId"`
	Queued   bool   `json:"queued"`
	Admitted bool   `json:"admitted"`
	Position int    `json:"position"` // 1-indexed position when queued; 0 when admitted or not queued
	Ahead    int    `json:"ahead"`
	Total    int    `json:"total"`
}

// LoginQueue manages FIFO admission queuing per serverId during peak load / launch surges.
type LoginQueue interface {
	Enqueue(ctx context.Context, serverID string, accountID identity.AccountID, capacity int, ttl time.Duration, now time.Time) (QueueStatus, error)
	Status(ctx context.Context, serverID string, accountID identity.AccountID, now time.Time) (QueueStatus, error)
	Leave(ctx context.Context, serverID string, accountID identity.AccountID) error
	AdmitNext(ctx context.Context, serverID string, slots int, admitTTL time.Duration, now time.Time) ([]identity.AccountID, error)
	ConsumeAdmission(ctx context.Context, serverID string, accountID identity.AccountID, now time.Time) (bool, error)
	ActiveCount(ctx context.Context, serverID string) (int, error)
	SetActiveCount(ctx context.Context, serverID string, count int) error
}

// RedisLoginQueue implements LoginQueue using Redis ZSET (FIFO by enqueue timestamp) + per-account
// admission keys with TTL, requiring zero user-space mutexes.
type RedisLoginQueue struct {
	pool   *redis.Pool
	prefix string
}

func NewRedisLoginQueue(pool *redis.Pool, prefix string) *RedisLoginQueue {
	return &RedisLoginQueue{pool: pool, prefix: prefix}
}

func (q *RedisLoginQueue) waitKey(serverID string) string {
	return q.prefix + ":" + queueKeyPrefixWaiting + serverID
}

func (q *RedisLoginQueue) admitKey(serverID string, accountID identity.AccountID) string {
	return q.prefix + ":" + queueKeyPrefixAdmitted + serverID + ":" + strconv.FormatInt(int64(accountID), 10)
}

func (q *RedisLoginQueue) onlineKey(serverID string) string {
	return q.prefix + ":" + queueKeyPrefixOnlineCnt + serverID
}

var enqueueQueueScript = redis.NewScript(2, `
local waitKey = KEYS[1]
local admitKey = KEYS[2]
local member = ARGV[1]
local score = tonumber(ARGV[2])
local capacity = tonumber(ARGV[3])
local ttlSec = tonumber(ARGV[4])

if redis.call("EXISTS", admitKey) == 1 then
    local total = redis.call("ZCARD", waitKey)
    return {1, 0, total}
end

local rank = redis.call("ZRANK", waitKey, member)
if rank then
    local total = redis.call("ZCARD", waitKey)
    redis.call("EXPIRE", waitKey, ttlSec)
    return {0, rank + 1, total}
end

local total = redis.call("ZCARD", waitKey)
if capacity > 0 and total >= capacity then
    return {-1, 0, total}
end

redis.call("ZADD", waitKey, "NX", score, member)
redis.call("EXPIRE", waitKey, ttlSec)
rank = redis.call("ZRANK", waitKey, member)
total = redis.call("ZCARD", waitKey)
return {0, rank + 1, total}
`)

func (q *RedisLoginQueue) Enqueue(_ context.Context, serverID string, accountID identity.AccountID, capacity int, ttl time.Duration, now time.Time) (QueueStatus, error) {
	conn := q.pool.Get()
	defer conn.Close()
	if ttl <= 0 {
		ttl = defaultQueueTTL
	}
	res, err := redis.Ints(enqueueQueueScript.Do(
		conn,
		q.waitKey(serverID),
		q.admitKey(serverID, accountID),
		strconv.FormatInt(int64(accountID), 10),
		now.UTC().UnixNano(),
		capacity,
		int(ttl.Seconds()),
	))
	if err != nil || len(res) < 3 {
		return QueueStatus{}, ErrQueueUnavailable
	}
	if res[0] == -1 {
		return QueueStatus{ServerID: serverID, Total: res[2]}, ErrQueueFull
	}
	if res[0] == 1 {
		return QueueStatus{ServerID: serverID, Admitted: true, Total: res[2]}, nil
	}
	pos := res[1]
	ahead := pos - 1
	if ahead < 0 {
		ahead = 0
	}
	return QueueStatus{
		ServerID: serverID,
		Queued:   true,
		Position: pos,
		Ahead:    ahead,
		Total:    res[2],
	}, nil
}

func (q *RedisLoginQueue) Status(_ context.Context, serverID string, accountID identity.AccountID, _ time.Time) (QueueStatus, error) {
	conn := q.pool.Get()
	defer conn.Close()
	total, err := redis.Int(conn.Do("ZCARD", q.waitKey(serverID)))
	if err != nil {
		return QueueStatus{}, ErrQueueUnavailable
	}
	admitted, err := redis.Int(conn.Do("EXISTS", q.admitKey(serverID, accountID)))
	if err != nil {
		return QueueStatus{}, ErrQueueUnavailable
	}
	if admitted == 1 {
		return QueueStatus{ServerID: serverID, Admitted: true, Total: total}, nil
	}
	rank, err := redis.Int(conn.Do("ZRANK", q.waitKey(serverID), strconv.FormatInt(int64(accountID), 10)))
	if errors.Is(err, redis.ErrNil) {
		return QueueStatus{ServerID: serverID, Total: total}, nil
	}
	if err != nil {
		return QueueStatus{}, ErrQueueUnavailable
	}
	return QueueStatus{
		ServerID: serverID,
		Queued:   true,
		Position: rank + 1,
		Ahead:    rank,
		Total:    total,
	}, nil
}

func (q *RedisLoginQueue) Leave(_ context.Context, serverID string, accountID identity.AccountID) error {
	conn := q.pool.Get()
	defer conn.Close()
	_, err := conn.Do("ZREM", q.waitKey(serverID), strconv.FormatInt(int64(accountID), 10))
	if err != nil {
		return ErrQueueUnavailable
	}
	return nil
}

func (q *RedisLoginQueue) AdmitNext(_ context.Context, serverID string, slots int, admitTTL time.Duration, _ time.Time) ([]identity.AccountID, error) {
	if slots <= 0 {
		return nil, nil
	}
	if admitTTL <= 0 {
		admitTTL = defaultQueueAdmitTTL
	}
	conn := q.pool.Get()
	defer conn.Close()
	raw, err := redis.Strings(conn.Do("ZPOPMIN", q.waitKey(serverID), slots))
	if err != nil {
		return nil, ErrQueueUnavailable
	}
	out := make([]identity.AccountID, 0, len(raw)/2)
	ms := admitTTL.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	for i := 0; i+1 < len(raw); i += 2 {
		id, pErr := strconv.ParseInt(raw[i], 10, 64)
		if pErr != nil || id <= 0 {
			continue
		}
		accID := identity.AccountID(id)
		if _, setErr := conn.Do("SET", q.admitKey(serverID, accID), "1", "PX", ms); setErr != nil {
			return out, ErrQueueUnavailable
		}
		out = append(out, accID)
	}
	return out, nil
}

var consumeAdmitScript = redis.NewScript(1, `
local v = redis.call("GET", KEYS[1])
if not v then
    return 0
end
redis.call("DEL", KEYS[1])
return 1
`)

func (q *RedisLoginQueue) ConsumeAdmission(_ context.Context, serverID string, accountID identity.AccountID, _ time.Time) (bool, error) {
	conn := q.pool.Get()
	defer conn.Close()
	ok, err := redis.Int(consumeAdmitScript.Do(conn, q.admitKey(serverID, accountID)))
	if err != nil {
		return false, ErrQueueUnavailable
	}
	return ok == 1, nil
}

func (q *RedisLoginQueue) ActiveCount(_ context.Context, serverID string) (int, error) {
	conn := q.pool.Get()
	defer conn.Close()
	n, err := redis.Int(conn.Do("GET", q.onlineKey(serverID)))
	if errors.Is(err, redis.ErrNil) {
		return 0, nil
	}
	if err != nil {
		return 0, ErrQueueUnavailable
	}
	return n, nil
}

func (q *RedisLoginQueue) SetActiveCount(_ context.Context, serverID string, count int) error {
	conn := q.pool.Get()
	defer conn.Close()
	if count < 0 {
		count = 0
	}
	_, err := conn.Do("SET", q.onlineKey(serverID), count)
	if err != nil {
		return ErrQueueUnavailable
	}
	return nil
}
