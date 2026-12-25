package internal

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gomodule/redigo/redis"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/mongo_helper"
	"grain_game/apps/shared/redis_helper"
	"grain_game/apps/shared/security"
)

// RedisSessionStore 基于 Redis 存储管理员有状态会话，并维护用户活跃会话集合以实现 O(k) 实时踢下线。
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

// RevokeUserSessions 一次性删除指定管理员名下的所有活跃会话（禁用、改密、变更角色时调用）。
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

// OpenStores 从分层私有配置连接 MongoDB 与 Redis 并执行连通性校验。
// 生产 Admin 后台强依赖 MongoDB（治理数据）与 Redis（会话/限流），缺配置或连不通时显式报错，不回退内存 Mock。
func OpenStores() (*MongoAdminStore, *RedisSessionStore, *security.RedisRateLimiter, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, db, err := mongo_helper.Connect(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	store, err := NewMongoAdminStore(ctx, client, db.Name())
	if err != nil {
		_ = client.Disconnect(context.Background())
		return nil, nil, nil, err
	}
	pool, err := redis_helper.Connect()
	if err != nil {
		_ = store.Close()
		return nil, nil, nil, err
	}
	app := config.Get().GetApp()
	if app == "" {
		app = "grain_game"
	}
	sessions := NewRedisSessionStore(pool, app+":admin")
	limiter := security.NewRedisRateLimiter(pool, app+":admin:rl", ErrStoreUnavailable, false)
	return store, sessions, limiter, nil
}
