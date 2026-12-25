package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"grain_game/apps/shared/security"
)

// 后台认证、RBAC 与审批流共用的领域错误定义。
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

// AdminStore 抽象持久化存储接口（生产实现为 MongoDB），管理实名管理员、RBAC 角色、API Key 与双人审批单。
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
	// ClaimApprovalForExecution 以原子条件更新将待审且未过期的工单置为 approved，
	// 并硬约束 requesterId != approverID，确保并发审批场景下仅执行一次且禁止自审。
	ClaimApprovalForExecution(ctx context.Context, id, approverID, approverName, comment string, now time.Time) (*ApprovalTicket, error)
	CompleteApproval(ctx context.Context, id string, status ApprovalStatus, result json.RawMessage, errMsg string, now time.Time) error
	RejectApproval(ctx context.Context, id, approverID, approverName, comment string, now time.Time) (*ApprovalTicket, error)
	CancelApproval(ctx context.Context, id, requesterID string, now time.Time) (*ApprovalTicket, error)

	CreateTransferApp(ctx context.Context, app *TransferApplication) error
	GetTransferApp(ctx context.Context, id string) (*TransferApplication, error)
	ListTransferApps(ctx context.Context, filter TransferAppFilter) ([]TransferApplication, error)
	ClaimTransferAppForExecution(ctx context.Context, id, reviewerID, reviewerName, comment, transferID string, now time.Time) (*TransferApplication, error)
	CompleteTransferApp(ctx context.Context, id string, status TransferAppStatus, transferID, errMsg string, now time.Time) error
	RejectTransferApp(ctx context.Context, id, reviewerID, reviewerName, comment string, now time.Time) (*TransferApplication, error)
	CancelTransferApp(ctx context.Context, id, operatorName, reason string, now time.Time) (*TransferApplication, error)

	Close() error
}

// SessionStore 抽象有状态管理员会话存储（生产实现为 Redis），支持秒级吊销指定用户的全部会话。
type SessionStore interface {
	Ping(ctx context.Context) error
	CreateSession(ctx context.Context, sess *AdminSession, idleTTL time.Duration) error
	GetSession(ctx context.Context, sid string) (*AdminSession, error)
	TouchSession(ctx context.Context, sess *AdminSession, idleTTL time.Duration) error
	DeleteSession(ctx context.Context, sid, userID string) error
	RevokeUserSessions(ctx context.Context, userID string) error
	Close() error
}

// RateLimiter 抽象登录防爆破限流器（按 IP 与用户名双维度限流）。
type RateLimiter interface {
	Allow(ctx context.Context, key string, limit int, window time.Duration, now time.Time) (bool, time.Duration, error)
	Close() error
}

// BootstrapAdminStore 负责冷启动初始化：
// 1. 幂等写入内置 RBAC 角色（不覆盖已有角色）；
// 2. 仅当 admin_users 集合为空时，根据配置创建首个 super_admin（标记首次登录强制改密）；
// 3. 库中一旦存在管理员账号，后续重启绝不覆盖密码，避免配置文件残留成为长期后门。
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
	hash, err := security.HashPassword(password, security.DefaultArgon2Params())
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

// BreakGlassResetPassword 为宿主机特权 CLI 应急恢复通道（严禁暴露 HTTP 接口）：
// 重置或重建指定 super_admin 的密码、清空 TOTP 绑定、强制下次登录改密并吊销该账号所有在线会话。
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
	hash, err := security.HashPassword(newPassword, security.DefaultArgon2Params())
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
