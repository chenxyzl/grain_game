package internal

import (
	"context"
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
