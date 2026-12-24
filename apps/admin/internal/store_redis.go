package internal

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gomodule/redigo/redis"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/mongo_helper"
)

var adminRateLimitScript = redis.NewScript(1, `
local current = redis.call("INCR", KEYS[1])
if current == 1 then
    redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
local ttl = redis.call("PTTL", KEYS[1])
if ttl < 0 then
    redis.call("PEXPIRE", KEYS[1], ARGV[1])
    ttl = tonumber(ARGV[1])
end
return {current, ttl}
`)

// RedisSessionStore manages stateful admin sessions in Redis with O(k) per-user revocation.
type RedisSessionStore struct {
	pool   *redis.Pool
	prefix string
}

func NewRedisSessionStore(pool *redis.Pool, prefix string) *RedisSessionStore {
	return &RedisSessionStore{pool: pool, prefix: prefix}
}

func (s *RedisSessionStore) sessKey(sid string) string    { return s.prefix + ":sess:" + sid }
func (s *RedisSessionStore) userKey(userID string) string { return s.prefix + ":usess:" + userID }

func (s *RedisSessionStore) Ping(context.Context) error {
	conn := s.pool.Get()
	defer conn.Close()
	if _, err := redis.String(conn.Do("PING")); err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

func (s *RedisSessionStore) CreateSession(_ context.Context, sess *AdminSession, idleTTL time.Duration) error {
	raw, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	ttlSec := int64(idleTTL.Seconds())
	if ttlSec < 60 {
		ttlSec = 60
	}
	maxSec := int64(time.Until(sess.ExpiresAt).Seconds())
	if maxSec > 0 && maxSec < ttlSec {
		ttlSec = maxSec
	}
	conn := s.pool.Get()
	defer conn.Close()
	if _, err := conn.Do("SET", s.sessKey(sess.ID), raw, "EX", ttlSec); err != nil {
		return ErrStoreUnavailable
	}
	_, _ = conn.Do("SADD", s.userKey(sess.UserID), sess.ID)
	if maxSec > 0 {
		_, _ = conn.Do("EXPIRE", s.userKey(sess.UserID), maxSec+300)
	}
	return nil
}

func (s *RedisSessionStore) GetSession(_ context.Context, sid string) (*AdminSession, error) {
	conn := s.pool.Get()
	defer conn.Close()
	raw, err := redis.Bytes(conn.Do("GET", s.sessKey(sid)))
	if errors.Is(err, redis.ErrNil) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	var sess AdminSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return nil, ErrNotFound
	}
	if time.Now().UTC().After(sess.ExpiresAt) {
		_ = s.DeleteSession(context.Background(), sid, sess.UserID)
		return nil, ErrNotFound
	}
	return &sess, nil
}

func (s *RedisSessionStore) TouchSession(ctx context.Context, sess *AdminSession, idleTTL time.Duration) error {
	return s.CreateSession(ctx, sess, idleTTL)
}

func (s *RedisSessionStore) DeleteSession(_ context.Context, sid, userID string) error {
	conn := s.pool.Get()
	defer conn.Close()
	_, _ = conn.Do("DEL", s.sessKey(sid))
	if userID != "" {
		_, _ = conn.Do("SREM", s.userKey(userID), sid)
	}
	return nil
}

func (s *RedisSessionStore) RevokeUserSessions(_ context.Context, userID string) error {
	conn := s.pool.Get()
	defer conn.Close()
	sids, err := redis.Strings(conn.Do("SMEMBERS", s.userKey(userID)))
	if err != nil && !errors.Is(err, redis.ErrNil) {
		return ErrStoreUnavailable
	}
	if len(sids) > 0 {
		args := make([]any, 0, len(sids)+1)
		for _, sid := range sids {
			args = append(args, s.sessKey(sid))
		}
		args = append(args, s.userKey(userID))
		_, _ = conn.Do("DEL", args...)
	} else {
		_, _ = conn.Do("DEL", s.userKey(userID))
	}
	return nil
}

func (s *RedisSessionStore) Close() error {
	return s.pool.Close()
}

// RedisRateLimiter implements fixed-window rate limiting backed by Redis.
type RedisRateLimiter struct {
	pool   *redis.Pool
	prefix string
}

func NewRedisRateLimiter(pool *redis.Pool, prefix string) *RedisRateLimiter {
	return &RedisRateLimiter{pool: pool, prefix: prefix}
}

func (r *RedisRateLimiter) Allow(_ context.Context, key string, limit int, window time.Duration, _ time.Time) (bool, time.Duration, error) {
	conn := r.pool.Get()
	defer conn.Close()
	res, err := redis.Int64s(adminRateLimitScript.Do(conn, r.prefix+":"+key, window.Milliseconds()))
	if err != nil || len(res) != 2 {
		return false, 0, ErrStoreUnavailable
	}
	if int(res[0]) > limit {
		return false, time.Duration(res[1]) * time.Millisecond, nil
	}
	return true, 0, nil
}

func (r *RedisRateLimiter) Close() error {
	// Shared pool is closed by RedisSessionStore.Close().
	return nil
}

// OpenStores connects to MongoDB and Redis using layered private configuration.
// Production Admin requires both MongoDB (users/roles/apiKeys/approvals) and Redis (sessions/rate-limiting).
func OpenStores() (*MongoAdminStore, *RedisSessionStore, *RedisRateLimiter, error) {
	uri, user, password := config.Mongo()
	addr, ru, rp := config.Redis()
	if uri == "" || addr == "" {
		return nil, nil, nil, errors.New("MongoDB and Redis configuration required for Admin console")
	}
	opts := options.Client().ApplyURI(uri)
	if user != "" {
		opts.SetAuth(options.Credential{Username: user, Password: password, AuthSource: "admin"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, opts)
	if err != nil {
		return nil, nil, nil, errors.New("invalid MongoDB configuration")
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, nil, nil, mongo_helper.FormatPingError(err)
	}
	app := config.Get().GetApp()
	if app == "" {
		app = "grain_game"
	}
	store, err := NewMongoAdminStore(ctx, client, app)
	if err != nil {
		_ = client.Disconnect(context.Background())
		return nil, nil, nil, err
	}
	pool := &redis.Pool{
		MaxIdle:     3,
		MaxActive:   16,
		IdleTimeout: time.Minute,
		Dial: func() (redis.Conn, error) {
			return redis.Dial("tcp", addr,
				redis.DialUsername(ru),
				redis.DialPassword(rp),
				redis.DialConnectTimeout(time.Second),
				redis.DialReadTimeout(time.Second),
				redis.DialWriteTimeout(time.Second),
			)
		},
	}
	sessions := NewRedisSessionStore(pool, app+":admin")
	if err := sessions.Ping(ctx); err != nil {
		_ = store.Close()
		_ = sessions.Close()
		return nil, nil, nil, errors.New("Redis ping failed")
	}
	limiter := NewRedisRateLimiter(pool, app+":admin:rl")
	return store, sessions, limiter, nil
}
