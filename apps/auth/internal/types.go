package internal

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"grain_game/apps/shared/identity"
)

type AccountStatus string

const (
	AccountStatusActive AccountStatus = "active"
	AccountStatusBanned AccountStatus = "banned"
)

var (
	ErrUsernameTaken      = errors.New("username already taken")
	ErrInvalidUsername    = errors.New("invalid username")
	ErrInvalidPassword    = errors.New("invalid password")
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrAccountBanned      = errors.New("account is banned")
	ErrAccountNotFound    = errors.New("account not found")
	ErrSessionNotFound    = errors.New("session not found")
	ErrSessionRevoked     = errors.New("session revoked")
	ErrSessionExpired     = errors.New("session expired")
	ErrRateLimited        = errors.New("rate limit exceeded")
	ErrStoreUnavailable   = errors.New("auth dependency unavailable")
)

// Account stores persistent Auth account state. PasswordHash is intentionally
// omitted from JSON, String, and slog representations.
type Account struct {
	ID            identity.AccountID `bson:"_id" json:"accountId"`
	Username      string             `bson:"username" json:"username"`
	UsernameLower string             `bson:"usernameLower" json:"-"`
	PasswordHash  string             `bson:"passwordHash" json:"-"`
	Status        AccountStatus      `bson:"status" json:"status"`
	BanReason     string             `bson:"banReason,omitempty" json:"banReason,omitempty"`
	BanUntil      *time.Time         `bson:"banUntil,omitempty" json:"banUntil,omitempty"`
	TokenVersion  int64              `bson:"tokenVersion" json:"-"`
	ConnGen       int64              `bson:"connGen" json:"-"`
	CreatedAt     time.Time          `bson:"createdAt" json:"createdAt"`
	UpdatedAt     time.Time          `bson:"updatedAt" json:"updatedAt"`
}

// IsBanned reports whether the account is currently under an active ban.
func (a *Account) IsBanned(now time.Time) bool {
	if a == nil || a.Status != AccountStatusBanned {
		return false
	}
	if a.BanUntil != nil && !now.Before(*a.BanUntil) {
		return false
	}
	return true
}

func (a Account) String() string {
	return fmt.Sprintf("Account{ID:%d, Username:%q, Status:%q, TokenVersion:%d}", a.ID, a.Username, a.Status, a.TokenVersion)
}

func (a Account) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int64("account_id", int64(a.ID)),
		slog.String("username", a.Username),
		slog.String("status", string(a.Status)),
	)
}

// Session stores an Auth login session. TokenHash is the SHA-256 digest of the
// opaque bearer token and is never serialized to JSON or logs.
type Session struct {
	SessionID    identity.SessionID `bson:"sessionId" json:"sessionId"`
	TokenHash    string             `bson:"tokenHash" json:"-"`
	AccountID    identity.AccountID `bson:"accountId" json:"accountId"`
	TokenVersion int64              `bson:"tokenVersion" json:"-"`
	Revoked      bool               `bson:"revoked" json:"revoked"`
	RevokedAt    *time.Time         `bson:"revokedAt,omitempty" json:"revokedAt,omitempty"`
	ExpiresAt    time.Time          `bson:"expiresAt" json:"expiresAt"`
	CreatedAt    time.Time          `bson:"createdAt" json:"createdAt"`
}

func (s Session) String() string {
	return fmt.Sprintf("Session{SessionID:%q, AccountID:%d, Revoked:%v}", s.SessionID, s.AccountID, s.Revoked)
}

func (s Session) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("session_id", string(s.SessionID)),
		slog.Int64("account_id", int64(s.AccountID)),
		slog.Bool("revoked", s.Revoked),
	)
}
