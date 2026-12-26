package internal

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/economy"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/security"
	pbi "grain_game/proto/gen/inner"
)

//go:embed all:ui/dist
var uiFS embed.FS

const (
	sessionCookieName     = "grain_admin_session"
	csrfHeaderName        = "X-CSRF-Token"
	defaultSessionIdleTTL = 30 * time.Minute
	defaultSessionMaxTTL  = 8 * time.Hour
	defaultApprovalGold   = int64(10000)
	approvalTicketTTL     = 24 * time.Hour
)

// ClusterNodeInfo summarizes a live Grain cluster member discovered via etcd.
type ClusterNodeInfo struct {
	NodeID uint64   `json:"nodeId"`
	Addr   string   `json:"addr"`
	Kinds  []string `json:"kinds"`
}

// GateEndpointView summarizes a live Gate node's multi-protocol endpoints registered in etcd.
type GateEndpointView struct {
	Key string                    `json:"key"`
	Rec common.GateEndpointRecord `json:"endpoints"`
}

// TableNodeAckView summarizes a live node's active configuration table version ACK registered in etcd.
type TableNodeAckView struct {
	Key string                    `json:"key"`
	Ack common.TableNodeAckRecord `json:"ack"`
}

// ClusterBackend abstracts Grain/etcd RPCs for Game GM commands and Ops runtime broadcasts.
type ClusterBackend interface {
	GameAdminCall(ctx context.Context, cmd *pbi.AdminCommand) (*pbi.AdminReply, error)
	PublishOpsConfig(cfg *pbi.OpsRuntimeConfig) error
	ClusterNodes(ctx context.Context) ([]ClusterNodeInfo, error)
	GateEndpoints(ctx context.Context) ([]GateEndpointView, error)
	TableVersions(ctx context.Context) ([]TableNodeAckView, error)
	MeshTopology(ctx context.Context, worldID string) (*pbi.MeshTopologySnapshot, error)
	MeshDrainSlot(ctx context.Context, req *pbi.MeshDrainSlotReq) (*pbi.MeshDrainSlotReply, error)
	MeshSplitCell(ctx context.Context, req *pbi.MeshSplitCellReq) (*pbi.MeshSplitCellReply, error)
	MeshMergeCells(ctx context.Context, req *pbi.MeshMergeCellsReq) (*pbi.MeshMergeCellsReply, error)
	CityStatus(ctx context.Context, worldID string) (*pbi.CityOverflowUpdate, error)
}

// AuthBackend abstracts Auth admin HTTPS operations.
type AuthBackend interface {
	ListServers(ctx context.Context) ([]authclient.ServerEntry, error)
	AdminGetAccountByID(ctx context.Context, id identity.AccountID) (*authclient.AccountSummary, error)
	AdminGetAccountByUsername(ctx context.Context, username string) (*authclient.AccountSummary, error)
	AdminBanAccount(ctx context.Context, id identity.AccountID, reason string, durationSeconds int64) error
	AdminUnbanAccount(ctx context.Context, id identity.AccountID) error
	AdminRevokeAccount(ctx context.Context, id identity.AccountID) error
	AdminSetServerState(ctx context.Context, serverID, status, notice string) error
}

// ServerOptions configures the unified GM, Ops, and Governance HTTP console.
type ServerOptions struct {
	Store                 AdminStore
	Sessions              SessionStore
	Limiter               RateLimiter
	IdP                   IdentityProvider
	Auth                  AuthBackend
	Cluster               ClusterBackend
	Ledger                *economy.LedgerService
	MetricsTargets        []string
	SessionSecret         string
	SessionIdleTTL        time.Duration
	SessionMaxTTL         time.Duration
	RequireMFA            bool
	ApprovalGoldThreshold int64
	SecureCookie          bool
	Logger                *slog.Logger
	Events                *eventlog.Logger
	Now                   func() time.Time
}

// Server 统一承载实名认证、RBAC 安全治理、Maker-Checker 双人审批、GM/Ops 业务接口与内嵌 Vue 3 SPA。
// 内部不维护任何内存态业务切片与锁，所有状态均下沉至 MongoDB/Redis 与独立 JSONL 审计日志。
type Server struct {
	opts   ServerOptions
	idp    IdentityProvider
	events *eventlog.Logger
	httpCl *http.Client
	now    func() time.Time
}

// NewServer 构造无业务锁的 Admin 控制台服务，显式校验 Store/Sessions 依赖，拒绝静默注入内存 Mock。
func NewServer(opts ServerOptions) (*Server, error) {
	if opts.Store == nil {
		return nil, errors.New("admin server requires non-nil AdminStore")
	}
	if opts.Sessions == nil {
		return nil, errors.New("admin server requires non-nil SessionStore")
	}
	if opts.SessionIdleTTL <= 0 {
		opts.SessionIdleTTL = defaultSessionIdleTTL
	}
	if opts.SessionMaxTTL <= 0 {
		opts.SessionMaxTTL = defaultSessionMaxTTL
	}
	if opts.ApprovalGoldThreshold <= 0 {
		opts.ApprovalGoldThreshold = defaultApprovalGold
	}
	idp := opts.IdP
	if idp == nil {
		idp = NewLocalIdentityProvider(opts.Store)
	}
	ev := opts.Events
	if ev == nil {
		ev, _ = eventlog.New(eventlog.Options{Mirror: opts.Logger})
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &Server{
		opts:   opts,
		idp:    idp,
		events: ev,
		httpCl: &http.Client{Timeout: 3 * time.Second},
		now:    nowFn,
	}, nil
}

type principalCtxKey struct{}

func principalFrom(r *http.Request) *Principal {
	if p, ok := r.Context().Value(principalCtxKey{}).(*Principal); ok {
		return p
	}
	return nil
}

func (s *Server) recordAudit(r *http.Request, p *Principal, domain, action, target, detail, reason, approvalID, approver string, err error) {
	ev := eventlog.AuditEvent{
		Role:       domain,
		Action:     action,
		Target:     target,
		Detail:     detail,
		Reason:     reason,
		ApprovalID: approvalID,
		Approver:   approver,
		OK:         err == nil,
	}
	if r != nil {
		ev.RemoteIP = clientIP(r)
	}
	if p != nil {
		ev.OperatorType = p.OperatorType
		ev.OperatorID = p.ID
		ev.Operator = p.Username
		ev.Roles = p.Roles
	}
	if err != nil {
		ev.Error = err.Error()
	}
	s.events.Audit(ev)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.Handle("GET /", s.spaHandler())

	// --- 实名认证与个人安全中心 ---
	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/logout", s.requireAuth(false, s.handleAuthLogout))
	mux.HandleFunc("GET /api/auth/me", s.requireAuth(false, s.handleAuthMe))
	mux.HandleFunc("POST /api/auth/change-password", s.requireAuth(false, s.handleAuthChangePassword))
	mux.HandleFunc("POST /api/auth/mfa/setup", s.requireAuth(false, s.handleAuthMFASetup))
	mux.HandleFunc("POST /api/auth/mfa/enable", s.requireAuth(false, s.handleAuthMFAEnable))
	mux.HandleFunc("POST /api/auth/mfa/disable", s.requireAuth(false, s.handleAuthMFADisable))

	// --- 系统治理（管理员账号、RBAC 角色、Scoped API Key、Maker-Checker 审批） ---
	mux.HandleFunc("GET /api/admin/users", s.requirePerm(PermAdminUserManage, s.handleAdminListUsers))
	mux.HandleFunc("POST /api/admin/users", s.requirePerm(PermAdminUserManage, s.handleAdminCreateUser))
	mux.HandleFunc("PUT /api/admin/users/{id}", s.requirePerm(PermAdminUserManage, s.handleAdminUpdateUser))
	mux.HandleFunc("POST /api/admin/users/{id}/reset-password", s.requirePerm(PermAdminUserManage, s.handleAdminResetPassword))
	mux.HandleFunc("POST /api/admin/users/{id}/reset-mfa", s.requirePerm(PermAdminUserManage, s.handleAdminResetMFA))
	mux.HandleFunc("DELETE /api/admin/users/{id}", s.requirePerm(PermAdminUserManage, s.handleAdminDeleteUser))

	mux.HandleFunc("GET /api/admin/roles", s.requirePerm(PermAdminRoleManage, s.handleAdminListRoles))
	mux.HandleFunc("POST /api/admin/roles", s.requirePerm(PermAdminRoleManage, s.handleAdminUpsertRole))
	mux.HandleFunc("PUT /api/admin/roles/{name}", s.requirePerm(PermAdminRoleManage, s.handleAdminUpsertRole))
	mux.HandleFunc("DELETE /api/admin/roles/{name}", s.requirePerm(PermAdminRoleManage, s.handleAdminDeleteRole))

	mux.HandleFunc("GET /api/admin/api-keys", s.requirePerm(PermAdminAPIKeyManage, s.handleAdminListAPIKeys))
	mux.HandleFunc("POST /api/admin/api-keys", s.requirePerm(PermAdminAPIKeyManage, s.handleAdminCreateAPIKey))
	mux.HandleFunc("DELETE /api/admin/api-keys/{id}", s.requirePerm(PermAdminAPIKeyManage, s.handleAdminRevokeAPIKey))

	mux.HandleFunc("GET /api/admin/approvals", s.requireAuth(true, s.handleAdminListApprovals))
	mux.HandleFunc("POST /api/admin/approvals/{id}/approve", s.requirePerm(PermAdminApprovalReview, s.handleAdminApproveTicket))
	mux.HandleFunc("POST /api/admin/approvals/{id}/reject", s.requirePerm(PermAdminApprovalReview, s.handleAdminRejectTicket))
	mux.HandleFunc("POST /api/admin/approvals/{id}/cancel", s.requireAuth(true, s.handleAdminCancelTicket))

	// --- GM 游戏管理后台（按原子权限细粒度鉴权） ---
	mux.HandleFunc("GET /api/gm/accounts", s.requirePerm(PermPlayerRead, s.handleGMLookupAccount))
	mux.HandleFunc("GET /api/gm/accounts/{id}", s.requirePerm(PermPlayerRead, s.handleGMGetAccount))
	mux.HandleFunc("POST /api/gm/accounts/{id}/lock", s.requirePerm(PermPlayerModerate, s.handleGMLockAccount))
	mux.HandleFunc("POST /api/gm/accounts/{id}/unlock", s.requirePerm(PermPlayerModerate, s.handleGMUnlockAccount))
	mux.HandleFunc("POST /api/gm/accounts/{id}/kick", s.requirePerm(PermPlayerModerate, s.handleGMKickAccount))
	mux.HandleFunc("GET /api/gm/accounts/{id}/characters", s.requirePerm(PermPlayerRead, s.handleGMListCharacters))
	mux.HandleFunc("GET /api/gm/characters/{id}", s.requirePerm(PermPlayerRead, s.handleGMGetCharacter))
	mux.HandleFunc("POST /api/gm/characters/{id}/delete", s.requirePerm(PermPlayerDelete, s.handleGMDeleteCharacter))
	mux.HandleFunc("POST /api/gm/characters/{id}/evict-discard", s.requirePerm(PermPlayerModerate, s.handleGMEvictDiscardMemory))
	mux.HandleFunc("POST /api/gm/characters/{id}/items/grant", s.requirePerm(PermPlayerAssetGrant, s.handleGMGrantItem))
	mux.HandleFunc("POST /api/gm/characters/{id}/items/revoke", s.requirePerm(PermPlayerAssetGrant, s.handleGMRevokeItem))
	mux.HandleFunc("POST /api/gm/characters/{id}/gold", s.requirePerm(PermPlayerAssetGrant, s.handleGMAdjustGold))
	mux.HandleFunc("GET /api/gm/characters/{id}/mails", s.requirePerm(PermPlayerRead, s.handleGMListMails))
	mux.HandleFunc("DELETE /api/gm/characters/{id}/mails/{mailId}", s.requirePerm(PermMailSendDirect, s.handleGMDeleteMail))
	mux.HandleFunc("POST /api/gm/mails/send", s.requirePerm(PermMailSendDirect, s.handleGMSendMail))
	mux.HandleFunc("POST /api/gm/mails/global", s.requirePerm(PermMailSendBroadcast, s.handleGMSendGlobalMail))

	// --- 客服转服申请与后台审批（支持免费/付费订单门户与批量审批） ---
	mux.HandleFunc("POST /api/transfer/applications", s.requirePerm(PermTransferApply, s.handleSubmitTransferApp))
	mux.HandleFunc("GET /api/transfer/applications", s.requireAuth(true, s.handleListTransferApps))
	mux.HandleFunc("GET /api/transfer/applications/{id}", s.requireAuth(true, s.handleGetTransferApp))
	mux.HandleFunc("POST /api/transfer/applications/{id}/cancel", s.requirePerm(PermTransferApply, s.handleCancelTransferApp))
	mux.HandleFunc("POST /api/ops/transfer/applications/{id}/approve", s.requirePerm(PermTransferReview, s.handleApproveTransferApp))
	mux.HandleFunc("POST /api/ops/transfer/applications/{id}/reject", s.requirePerm(PermTransferReview, s.handleRejectTransferApp))
	mux.HandleFunc("POST /api/ops/transfer/applications/batch-approve", s.requirePerm(PermTransferReview, s.handleBatchApproveTransferApps))

	// --- Ops 游戏运维后台 ---
	mux.HandleFunc("GET /api/ops/overview", s.requirePerm(PermOpsClusterRead, s.handleOpsOverview))
	mux.HandleFunc("POST /api/ops/servers/{id}/state", s.requirePerm(PermOpsMaintenance, s.handleOpsServerState))
	mux.HandleFunc("POST /api/ops/broadcast", s.requirePerm(PermOpsMaintenance, s.handleOpsBroadcast))
	mux.HandleFunc("POST /api/ops/kick-all", s.requirePerm(PermOpsMaintenance, s.handleOpsKickAll))
	mux.HandleFunc("POST /api/ops/runtime-config", s.requirePerm(PermOpsRuntimeConfig, s.handleOpsRuntimeConfig))
	mux.HandleFunc("POST /api/ops/tables/reload", s.requirePerm(PermOpsRuntimeConfig, s.handleOpsReloadTables))
	mux.HandleFunc("GET /api/ops/tables/versions", s.requirePerm(PermOpsClusterRead, s.handleOpsTableVersions))
	mux.HandleFunc("GET /api/ops/mesh/topology", s.requirePerm(PermOpsClusterRead, s.handleOpsMeshTopology))
	mux.HandleFunc("POST /api/ops/mesh/drain", s.requirePerm(PermOpsRuntimeConfig, s.handleOpsMeshDrainSlot))
	mux.HandleFunc("POST /api/ops/mesh/split", s.requirePerm(PermOpsRuntimeConfig, s.handleOpsMeshSplitCell))
	mux.HandleFunc("POST /api/ops/mesh/merge", s.requirePerm(PermOpsRuntimeConfig, s.handleOpsMeshMergeCells))
	mux.HandleFunc("GET /api/ops/cities/status", s.requirePerm(PermOpsClusterRead, s.handleOpsCityStatus))
	mux.HandleFunc("GET /api/ops/hotscript/status", s.requirePerm(PermOpsClusterRead, s.handleOpsHotScriptStatus))
	mux.HandleFunc("POST /api/ops/hotscript/reload", s.requirePerm(PermOpsRuntimeConfig, s.handleOpsHotScriptReload))
	mux.HandleFunc("GET /api/ops/economy/reconcile", s.requirePerm(PermOpsClusterRead, s.handleOpsEconomyReconcile))
	mux.HandleFunc("GET /api/ops/anticheat/alerts", s.requirePerm(PermAuditRead, s.handleOpsAntiCheatAlerts))
	mux.HandleFunc("POST /api/ops/transfer/character", s.requirePerm(PermOpsMaintenance, s.handleOpsTransferCharacter))
	mux.HandleFunc("POST /api/ops/transfer/soft-merge", s.requirePerm(PermOpsMaintenance, s.handleOpsSoftMerge))
	mux.HandleFunc("GET /api/ops/metrics", s.requirePerm(PermOpsClusterRead, s.handleOpsMetrics))

	// --- 审计日志查询 ---
	mux.HandleFunc("GET /api/audit", s.requirePerm(PermAuditRead, s.handleAuditQuery))

	return mux
}

func (s *Server) spaHandler() http.Handler {
	sub, err := fs.Sub(uiFS, "ui/dist")
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "Vue admin bundle unavailable", http.StatusInternalServerError)
		})
	}
	fileServer := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		clean := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if clean == "" || clean == "." {
			clean = "index.html"
		}
		if f, err := sub.Open(clean); err == nil {
			_ = f.Close()
			if clean == "index.html" {
				w.Header().Set("Cache-Control", "no-store")
			}
			fileServer.ServeHTTP(w, r)
			return
		}
		raw, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(raw)
	})
}

// requireAuth 完成双轨认证并在 enforceOnboarding=true 时强制拦截未改密或未绑定 MFA 的账号。
func (s *Server) requireAuth(enforceOnboarding bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, status, code, msg := s.authenticate(r)
		if p == nil {
			resp := map[string]string{"error": msg}
			if code != "" {
				resp["code"] = code
			}
			writeJSON(w, status, resp)
			return
		}
		if enforceOnboarding && p.OperatorType == "human" {
			if p.MustChangePassword {
				writeJSON(w, http.StatusPreconditionRequired, map[string]string{
					"error": "initial password change required before accessing console APIs",
					"code":  "MUST_CHANGE_PASSWORD",
				})
				return
			}
			if s.opts.RequireMFA && !p.TOTPEnabled {
				writeJSON(w, http.StatusPreconditionRequired, map[string]string{
					"error": "MFA (TOTP) enrollment required by security policy",
					"code":  "MFA_REQUIRED",
				})
				return
			}
		}
		ctx := context.WithValue(r.Context(), principalCtxKey{}, p)
		next(w, r.WithContext(ctx))
	}
}

// requirePerm 在 requireAuth 基础上校验调用主体是否具备指定原子权限码，缺失时返回 403。
func (s *Server) requirePerm(perm string, next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(true, func(w http.ResponseWriter, r *http.Request) {
		p := principalFrom(r)
		if !p.HasPerm(perm) {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error":    "missing required permission: " + perm,
				"required": perm,
			})
			return
		}
		next(w, r)
	})
}

// authenticate 按人机分离双轨解析调用主体：
// 1. 携带 Authorization: Bearer 时走 Scoped M2M API Key 校验（无状态，免 CSRF）；
// 2. 否则走 HMAC 签名 HttpOnly 会话 Cookie + Redis 状态校验，写请求强校验 X-CSRF-Token，
//    并比对 user.PermVersion 确保改角色/禁用/改密后的旧会话秒级失效。
func (s *Server) authenticate(r *http.Request) (*Principal, int, string, string) {
	now := s.now()
	// 1. Machine-to-Machine Scoped API Key via Authorization: Bearer gak_...
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(authz, "Bearer ") {
		rawKey := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		if rawKey == "" {
			return nil, http.StatusUnauthorized, "INVALID_API_KEY", "empty bearer token"
		}
		key, err := s.opts.Store.GetAPIKeyByHash(r.Context(), security.HashSHA256Hex(rawKey))
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, http.StatusUnauthorized, "INVALID_API_KEY", "invalid API key"
			}
			return nil, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "authentication store unavailable"
		}
		if key.Revoked {
			return nil, http.StatusUnauthorized, "API_KEY_REVOKED", "API key has been revoked"
		}
		if key.ExpiresAt != nil && now.After(*key.ExpiresAt) {
			return nil, http.StatusUnauthorized, "API_KEY_EXPIRED", "API key has expired"
		}
		permSet := make(map[string]struct{}, len(key.Scopes))
		permList := make([]string, 0, len(key.Scopes))
		for _, sc := range key.Scopes {
			if ValidPermission(sc) {
				permSet[sc] = struct{}{}
				permList = append(permList, sc)
			}
		}
		_ = s.opts.Store.TouchAPIKey(r.Context(), key.ID, now)
		return &Principal{
			OperatorType:   "service",
			ID:             key.ID,
			Username:       "svc:" + key.Name,
			DisplayName:    key.Name,
			Roles:          []string{"api_key"},
			Permissions:    permSet,
			PermissionList: permList,
			AllowedServers: key.AllowedServers,
		}, 0, "", ""
	}

	// 2. Human stateful session via signed HttpOnly cookie + CSRF validation on mutating requests.
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie == nil || strings.TrimSpace(cookie.Value) == "" {
		return nil, http.StatusUnauthorized, "UNAUTHENTICATED", "login required"
	}
	sid, ok := VerifySessionID(s.opts.SessionSecret, cookie.Value)
	if !ok {
		return nil, http.StatusUnauthorized, "INVALID_SESSION", "invalid session signature"
	}
	sess, err := s.opts.Sessions.GetSession(r.Context(), sid)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, http.StatusUnauthorized, "SESSION_EXPIRED", "session expired or revoked"
		}
		return nil, http.StatusServiceUnavailable, "SESSION_STORE_UNAVAILABLE", "session store unavailable"
	}
	if now.After(sess.ExpiresAt) {
		_ = s.opts.Sessions.DeleteSession(r.Context(), sess.ID, sess.UserID)
		return nil, http.StatusUnauthorized, "SESSION_EXPIRED", "session expired"
	}
	// CSRF protection for all mutating browser requests.
	if isMutatingMethod(r.Method) {
		if !security.EqualConstantTime(r.Header.Get(csrfHeaderName), sess.CSRFToken) {
			return nil, http.StatusForbidden, "CSRF_MISMATCH", "missing or invalid X-CSRF-Token"
		}
	}
	user, err := s.opts.Store.GetUserByID(r.Context(), sess.UserID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			_ = s.opts.Sessions.DeleteSession(r.Context(), sess.ID, sess.UserID)
			return nil, http.StatusUnauthorized, "SESSION_INVALID", "admin account no longer exists"
		}
		return nil, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "admin store unavailable"
	}
	if !user.Enabled || user.PermVersion != sess.PermVersion {
		_ = s.opts.Sessions.DeleteSession(r.Context(), sess.ID, sess.UserID)
		return nil, http.StatusUnauthorized, "SESSION_REVOKED", "session invalidated; please sign in again"
	}
	roleMap, err := s.loadRoleMap(r.Context())
	if err != nil {
		return nil, http.StatusServiceUnavailable, "STORE_UNAVAILABLE", "failed to load RBAC roles"
	}
	permSet, permList := ResolvePermissions(user.Roles, roleMap)
	sess.LastActiveAt = now
	_ = s.opts.Sessions.TouchSession(r.Context(), sess, s.opts.SessionIdleTTL)

	return &Principal{
		OperatorType:       "human",
		ID:                 user.ID,
		Username:           user.Username,
		DisplayName:        user.DisplayName,
		Roles:              user.Roles,
		Permissions:        permSet,
		PermissionList:     permList,
		AllowedServers:     user.AllowedServers,
		MustChangePassword: user.MustChangePassword,
		TOTPEnabled:        user.TOTPEnabled,
		RequireMFA:         s.opts.RequireMFA,
		SessionID:          sess.ID,
		CSRFToken:          sess.CSRFToken,
	}, 0, "", ""
}

func (s *Server) loadRoleMap(ctx context.Context) (map[string]AdminRole, error) {
	roles, err := s.opts.Store.ListRoles(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[string]AdminRole, len(roles))
	for _, r := range roles {
		m[r.Name] = r
	}
	return m, nil
}

func (s *Server) issueSessionCookie(w http.ResponseWriter, r *http.Request, user *AdminUser) (*AdminSession, error) {
	now := s.now()
	sid, err := security.RandomHex(24)
	if err != nil {
		return nil, err
	}
	csrf, err := security.RandomHex(24)
	if err != nil {
		return nil, err
	}
	sess := &AdminSession{
		ID:           sid,
		UserID:       user.ID,
		Username:     user.Username,
		CSRFToken:    csrf,
		PermVersion:  user.PermVersion,
		RemoteIP:     clientIP(r),
		UserAgent:    truncateString(r.UserAgent(), 160),
		CreatedAt:    now,
		LastActiveAt: now,
		ExpiresAt:    now.Add(s.opts.SessionMaxTTL),
	}
	if err := s.opts.Sessions.CreateSession(r.Context(), sess, s.opts.SessionIdleTTL); err != nil {
		return nil, err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    SignSessionID(s.opts.SessionSecret, sess.ID),
		Path:     "/",
		HttpOnly: true,
		Secure:   s.opts.SecureCookie || r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.opts.SessionMaxTTL.Seconds()),
	})
	return sess, nil
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.opts.SecureCookie || r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

func (s *Server) callGame(ctx context.Context, operator, action, reqID string, body any) (json.RawMessage, error) {
	if s.opts.Cluster == nil {
		return nil, errors.New("cluster backend unavailable")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	rep, err := s.opts.Cluster.GameAdminCall(ctx, &pbi.AdminCommand{
		Action:    action,
		Operator:  operator,
		RequestId: reqID,
		Payload:   raw,
	})
	if err != nil {
		return nil, err
	}
	if rep == nil {
		return nil, errors.New("empty game admin reply")
	}
	if rep.Code != 0 {
		return nil, errors.New(rep.Msg)
	}
	return json.RawMessage(rep.Payload), nil
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func clientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if first, _, ok := strings.Cut(xff, ","); ok {
			return strings.TrimSpace(first)
		}
		return xff
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

func parsePositiveID(raw string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("positive integer ID required")
	}
	return id, nil
}

func decodeJSONBody(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 32768))
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeRawJSON(w http.ResponseWriter, status int, raw json.RawMessage) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
