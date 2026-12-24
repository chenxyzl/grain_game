package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Domain errors shared by Admin storage and HTTP handlers.
var (
	ErrNotFound           = errors.New("not found")
	ErrAlreadyExists      = errors.New("already exists")
	ErrSystemRole         = errors.New("built-in system role cannot be deleted")
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrAccountDisabled    = errors.New("admin account is disabled")
	ErrMFARequired        = errors.New("MFA TOTP code required")
	ErrInvalidTOTP        = errors.New("invalid TOTP code")
	ErrSelfApproval       = errors.New("approver must be different from requester")
	ErrApprovalConflict   = errors.New("approval ticket is no longer pending or has expired")
	ErrStoreUnavailable   = errors.New("admin store unavailable")
)

// AdminStore persists real-name admin users, RBAC roles, scoped API keys, and Maker-Checker approvals.
type AdminStore interface {
	Ping(ctx context.Context) error
	EnsureBuiltInRoles(ctx context.Context, roles []AdminRole) error

	CountUsers(ctx context.Context) (int64, error)
	CreateUser(ctx context.Context, user *AdminUser) error
	GetUserByID(ctx context.Context, id string) (*AdminUser, error)
	GetUserByUsername(ctx context.Context, username string) (*AdminUser, error)
	ListUsers(ctx context.Context) ([]AdminUser, error)
	UpdateUser(ctx context.Context, user *AdminUser) error
	DeleteUser(ctx context.Context, id string) error

	ListRoles(ctx context.Context) ([]AdminRole, error)
	GetRole(ctx context.Context, name string) (*AdminRole, error)
	UpsertRole(ctx context.Context, role *AdminRole) error
	DeleteRole(ctx context.Context, name string) error

	CreateAPIKey(ctx context.Context, key *AdminAPIKey) error
	GetAPIKeyByHash(ctx context.Context, keyHash string) (*AdminAPIKey, error)
	ListAPIKeys(ctx context.Context) ([]AdminAPIKey, error)
	RevokeAPIKey(ctx context.Context, id string, now time.Time) error
	TouchAPIKey(ctx context.Context, id string, now time.Time) error

	CreateApproval(ctx context.Context, ticket *ApprovalTicket) error
	GetApproval(ctx context.Context, id string) (*ApprovalTicket, error)
	ListApprovals(ctx context.Context, status ApprovalStatus, limit int) ([]ApprovalTicket, error)
	// ClaimApprovalForExecution atomically transitions a pending, non-expired ticket to approved
	// only when requesterId != approverID, guaranteeing single execution under concurrent approvals.
	ClaimApprovalForExecution(ctx context.Context, id, approverID, approverName, comment string, now time.Time) (*ApprovalTicket, error)
	CompleteApproval(ctx context.Context, id string, status ApprovalStatus, result json.RawMessage, errMsg string, now time.Time) error
	RejectApproval(ctx context.Context, id, approverID, approverName, comment string, now time.Time) (*ApprovalTicket, error)
	CancelApproval(ctx context.Context, id, requesterID string, now time.Time) (*ApprovalTicket, error)

	Close() error
}

// SessionStore persists stateful human operator sessions in Redis with immediate revocation.
type SessionStore interface {
	Ping(ctx context.Context) error
	CreateSession(ctx context.Context, sess *AdminSession, idleTTL time.Duration) error
	GetSession(ctx context.Context, sid string) (*AdminSession, error)
	TouchSession(ctx context.Context, sess *AdminSession, idleTTL time.Duration) error
	DeleteSession(ctx context.Context, sid, userID string) error
	RevokeUserSessions(ctx context.Context, userID string) error
	Close() error
}

// RateLimiter enforces login brute-force protection across IP and username dimensions.
type RateLimiter interface {
	Allow(ctx context.Context, key string, limit int, window time.Duration, now time.Time) (bool, time.Duration, error)
	Close() error
}

// BootstrapAdminStore seeds built-in RBAC roles idempotently and, ONLY when admin_users is empty,
// creates the initial super_admin account with MustChangePassword=true.
// Once any admin user exists, subsequent restarts never overwrite credentials from config.
func BootstrapAdminStore(ctx context.Context, store AdminStore, username, password string, logger *slog.Logger) error {
	if store == nil {
		return ErrStoreUnavailable
	}
	now := time.Now().UTC()
	if err := store.EnsureBuiltInRoles(ctx, BuiltInRoles(now)); err != nil {
		return fmt.Errorf("seed built-in admin roles: %w", err)
	}
	count, err := store.CountUsers(ctx)
	if err != nil {
		return fmt.Errorf("count admin users: %w", err)
	}
	if count > 0 {
		return nil
	}
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return errors.New("no admin users exist in MongoDB; configure admin.bootstrapUsername and admin.bootstrapPassword (or GRAIN_ADMIN_BOOTSTRAP_USERNAME / GRAIN_ADMIN_BOOTSTRAP_PASSWORD) for first-time initialization")
	}
	if err := ValidatePassword(password); err != nil {
		return fmt.Errorf("invalid bootstrap password: %w", err)
	}
	hash, err := HashPassword(password, DefaultArgon2Params())
	if err != nil {
		return fmt.Errorf("hash bootstrap password: %w", err)
	}
	id, err := NewEntityID("usr_")
	if err != nil {
		return err
	}
	u := &AdminUser{
		ID:                 id,
		Username:           username,
		UsernameLower:      strings.ToLower(username),
		DisplayName:        "Super Administrator",
		PasswordHash:       hash,
		Roles:              []string{RoleSuperAdmin},
		AllowedServers:     []string{"*"},
		Enabled:            true,
		MustChangePassword: true,
		PermVersion:        1,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	if err := store.CreateUser(ctx, u); err != nil {
		if errors.Is(err, ErrAlreadyExists) {
			return nil
		}
		return fmt.Errorf("create bootstrap super_admin: %w", err)
	}
	if logger != nil {
		logger.Warn("bootstrapped initial super_admin account (must change password on first login)", "username", username, "userId", id)
	}
	return nil
}

// BreakGlassResetPassword resets (or recreates) a super_admin's password, clears TOTP MFA,
// forces password change on next login, and revokes all active sessions.
// Intended exclusively for privileged host CLI emergency recovery (never exposed over HTTP).
func BreakGlassResetPassword(ctx context.Context, store AdminStore, sessions SessionStore, username, newPassword string) (*AdminUser, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, errors.New("username required")
	}
	if err := ValidatePassword(newPassword); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if err := store.EnsureBuiltInRoles(ctx, BuiltInRoles(now)); err != nil {
		return nil, err
	}
	hash, err := HashPassword(newPassword, DefaultArgon2Params())
	if err != nil {
		return nil, err
	}
	u, err := store.GetUserByUsername(ctx, username)
	if errors.Is(err, ErrNotFound) {
		id, idErr := NewEntityID("usr_")
		if idErr != nil {
			return nil, idErr
		}
		u = &AdminUser{
			ID:                 id,
			Username:           username,
			UsernameLower:      strings.ToLower(username),
			DisplayName:        "Super Administrator",
			PasswordHash:       hash,
			Roles:              []string{RoleSuperAdmin},
			AllowedServers:     []string{"*"},
			Enabled:            true,
			MustChangePassword: true,
			PermVersion:        1,
			CreatedAt:          now,
			UpdatedAt:          now,
		}
		if err := store.CreateUser(ctx, u); err != nil {
			return nil, err
		}
		return u, nil
	}
	if err != nil {
		return nil, err
	}
	u.PasswordHash = hash
	u.Enabled = true
	u.MustChangePassword = true
	u.TOTPSecret = ""
	u.TOTPEnabled = false
	u.PermVersion++
	u.UpdatedAt = now
	if err := store.UpdateUser(ctx, u); err != nil {
		return nil, err
	}
	if sessions != nil {
		_ = sessions.RevokeUserSessions(ctx, u.ID)
	}
	return u, nil
}
