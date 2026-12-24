// Package security provides shared cryptographic primitives and Redis fixed-window
// rate limiting for Auth and Admin services without duplicating security-sensitive logic.
package security

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gomodule/redigo/redis"
	"golang.org/x/crypto/argon2"
	"grain_game/apps/shared/config"
)

// Argon2Params defines Argon2id password hashing cost parameters.
type Argon2Params struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
	KeyLen  uint32
	SaltLen uint32
}

// DefaultArgon2Params follows OWASP Argon2id guidance for interactive logins.
func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		Memory:  64 * 1024,
		Time:    1,
		Threads: 4,
		KeyLen:  32,
		SaltLen: 16,
	}
}

// HashPassword hashes a plaintext password with a random per-password salt using Argon2id PHC encoding.
func HashPassword(password string, p Argon2Params) (string, error) {
	if p.Memory == 0 || p.Time == 0 || p.Threads == 0 || p.KeyLen == 0 || p.SaltLen == 0 {
		p = DefaultArgon2Params()
	}
	salt := make([]byte, p.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	sum := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		p.Memory,
		p.Time,
		p.Threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(sum),
	), nil
}

// VerifyPassword compares a plaintext password against an Argon2id PHC string in constant time.
func VerifyPassword(password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false, errors.New("unsupported password hash format")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("unsupported argon2 version")
	}
	var memory, iterations uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil || memory == 0 || iterations == 0 || threads == 0 {
		return false, errors.New("invalid argon2 parameters")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false, errors.New("invalid argon2 salt")
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 {
		return false, errors.New("invalid argon2 digest")
	}
	got := argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// DummyVerify runs an Argon2id derivation to equalize timing when an account does not exist.
func DummyVerify(password string, p Argon2Params) {
	if p.Memory == 0 || p.Time == 0 || p.Threads == 0 || p.KeyLen == 0 {
		p = DefaultArgon2Params()
	}
	var salt [16]byte
	_ = argon2.IDKey([]byte(password), salt[:], p.Time, p.Memory, p.Threads, p.KeyLen)
}

// RandomHex returns n cryptographically random bytes encoded as lowercase hex.
func RandomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// HashSHA256Hex computes a lowercase hex SHA-256 digest for safely storing opaque tokens and API keys.
func HashSHA256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// EqualConstantTime compares two non-empty secrets in constant time.
func EqualConstantTime(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

var fixedWindowRateLimitScript = redis.NewScript(1, `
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

// RedisRateLimiter implements atomic fixed-window rate limiting backed by Redis Lua.
type RedisRateLimiter struct {
	pool           *redis.Pool
	prefix         string
	unavailableErr error
	ownsPool       bool
}

func NewRedisRateLimiter(pool *redis.Pool, prefix string, unavailableErr error, ownsPool bool) *RedisRateLimiter {
	if unavailableErr == nil {
		unavailableErr = errors.New("rate limiter store unavailable")
	}
	return &RedisRateLimiter{
		pool:           pool,
		prefix:         prefix,
		unavailableErr: unavailableErr,
		ownsPool:       ownsPool,
	}
}

func (r *RedisRateLimiter) Ping(context.Context) error {
	conn := r.pool.Get()
	defer conn.Close()
	if _, err := redis.String(conn.Do("PING")); err != nil {
		return r.unavailableErr
	}
	return nil
}

func (r *RedisRateLimiter) Allow(_ context.Context, key string, limit int, window time.Duration, _ time.Time) (bool, time.Duration, error) {
	conn := r.pool.Get()
	defer conn.Close()
	res, err := redis.Int64s(fixedWindowRateLimitScript.Do(conn, r.prefix+":"+key, window.Milliseconds()))
	if err != nil || len(res) != 2 {
		return false, 0, r.unavailableErr
	}
	if int(res[0]) > limit {
		return false, time.Duration(res[1]) * time.Millisecond, nil
	}
	return true, 0, nil
}

func (r *RedisRateLimiter) Close() error {
	if !r.ownsPool || r.pool == nil {
		return nil
	}
	return r.pool.Close()
}

// OpenRedisPool creates a Redis pool from layered private configuration and verifies connectivity via PING.
func OpenRedisPool() (*redis.Pool, error) {
	addr, user, password := config.Redis()
	if addr == "" {
		return nil, errors.New("Redis configuration required")
	}
	pool := &redis.Pool{
		MaxIdle:     3,
		MaxActive:   16,
		IdleTimeout: time.Minute,
		Dial: func() (redis.Conn, error) {
			return redis.Dial("tcp", addr,
				redis.DialUsername(user),
				redis.DialPassword(password),
				redis.DialConnectTimeout(time.Second),
				redis.DialReadTimeout(time.Second),
				redis.DialWriteTimeout(time.Second),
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
