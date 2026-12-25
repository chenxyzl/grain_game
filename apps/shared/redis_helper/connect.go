package redis_helper

import (
	"context"
	"errors"
	"time"

	"github.com/gomodule/redigo/redis"
	"grain_game/apps/shared/config"
)

const (
	defaultMaxIdle     = 3
	defaultMaxActive   = 16
	defaultIdleTimeout = time.Minute
	defaultDialTimeout = time.Second
)

// Connect creates a Redis connection pool from layered private configuration (base/dev/release + secret/env)
// and verifies connectivity via PING without exposing credentials in errors.
func Connect() (*redis.Pool, error) {
	addr, user, password := config.Redis()
	if addr == "" {
		return nil, errors.New("Redis configuration required")
	}
	return Dial(addr, user, password)
}

// Dial creates a Redis connection pool for addr and verifies connectivity via PING.
func Dial(addr, user, password string) (*redis.Pool, error) {
	if addr == "" {
		return nil, errors.New("Redis address required")
	}
	pool := &redis.Pool{
		MaxIdle:     defaultMaxIdle,
		MaxActive:   defaultMaxActive,
		IdleTimeout: defaultIdleTimeout,
		DialContext: func(ctx context.Context) (redis.Conn, error) {
			return redis.DialContext(ctx, "tcp", addr,
				redis.DialUsername(user),
				redis.DialPassword(password),
				redis.DialConnectTimeout(defaultDialTimeout),
				redis.DialReadTimeout(defaultDialTimeout),
				redis.DialWriteTimeout(defaultDialTimeout),
			)
		},
	}
	conn := pool.Get()
	_, err := redis.String(conn.Do("PING"))
	_ = conn.Close()
	if err != nil {
		_ = pool.Close()
		return nil, errors.New("Redis ping failed")
	}
	return pool, nil
}
