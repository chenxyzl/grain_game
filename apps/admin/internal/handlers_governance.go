package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"grain_game/apps/shared/security"
)

// --- 实名认证与个人安全中心 ---

// handleAuthLogin 执行双维度限流（IP 20次/分 + 用户名 8次/分）、密码与 TOTP 校验，并签发 Redis 会话与 CSRF Token。
func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		TOTPCode string `json:"totpCode"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username and password required"})
		return
	}
	now := s.now()
	ip := clientIP(r)
	if s.opts.Limiter != nil {
		if ok, retry, err := s.opts.Limiter.Allow(r.Context(), "login:ip:"+ip, 20, time.Minute, now); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "rate limiter unavailable"})
			return
		} else if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many login attempts from this IP"})
			return
		}
		if ok, retry, err := s.opts.Limiter.Allow(r.Context(), "login:user:"+strings.ToLower(username), 8, time.Minute, now); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "rate limiter unavailable"})
			return
		} else if !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many login attempts for this account"})
			return
		}
	}

	user, err := s.idp.Authenticate(r.Context(), username, req.Password, req.TOTPCode, now)
	if err != nil {
		auditP := &Principal{OperatorType: "human", Username: username}
		s.recordAudit(r, auditP, "auth", "login", username, "idp="+s.idp.Name(), "", "", "", err)
		switch {
		case errors.Is(err, ErrMFARequired):
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error(), "code": "MFA_CODE_REQUIRED"})
		case errors.Is(err, ErrInvalidTOTP):
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error(), "code": "INVALID_TOTP"})
		case errors.Is(err, ErrAccountDisabled):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error(), "code": "ACCOUNT_DISABLED"})
		case errors.Is(err, ErrInvalidCredentials):
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error(), "code": "INVALID_CREDENTIALS"})
		default:
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "authentication unavailable"})
		}
		return
	}

	roleMap, err := s.loadRoleMap(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "failed to load RBAC roles"})
		return
	}
	sess, err := s.issueSessionCookie(w, r, user)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "failed to create session"})
		return
	}
	loginAt := now
	user.LastLoginAt = &loginAt
	user.UpdatedAt = now
	_ = s.opts.Store.UpdateUser(r.Context(), user)

	permSet, permList := ResolvePermissions(user.Roles, roleMap)
	p := &Principal{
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
	}
	s.recordAudit(r, p, "auth", "login", user.Username, "idp="+s.idp.Name(), "", "", "", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":                  p,
		"approvalGoldThreshold": s.opts.ApprovalGoldThreshold,
		"allPermissions":        AllPermissions(),
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p != nil && p.SessionID != "" {
		_ = s.opts.Sessions.DeleteSession(r.Context(), p.SessionID, p.ID)
	}
	s.clearSessionCookie(w, r)
	s.recordAudit(r, p, "auth", "logout", p.Username, "", "", "", "", nil)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":                  p,
		"approvalGoldThreshold": s.opts.ApprovalGoldThreshold,
		"allPermissions":        AllPermissions(),
	})
}

// handleAuthChangePassword 校验旧密码与新密码强度，更新哈希并清除首登改密标记，同时吊销所有旧会话并轮换当前会话。
func (s *Server) handleAuthChangePassword(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p.OperatorType != "human" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only human accounts can change passwords"})
		return
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if err := ValidatePassword(req.NewPassword); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.CurrentPassword == req.NewPassword {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new password must differ from current password"})
		return
	}
	user, err := s.opts.Store.GetUserByID(r.Context(), p.ID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "account not found"})
		return
	}
	ok, err := security.VerifyPassword(req.CurrentPassword, user.PasswordHash)
	if err != nil || !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "current password is incorrect"})
		return
	}
	hash, err := security.HashPassword(req.NewPassword, security.DefaultArgon2Params())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		return
	}
	user.PasswordHash = hash
	user.MustChangePassword = false
	user.PermVersion++
	user.UpdatedAt = s.now()
	if err := s.opts.Store.UpdateUser(r.Context(), user); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// Revoke all prior sessions and rotate to a fresh session for the current browser.
	_ = s.opts.Sessions.RevokeUserSessions(r.Context(), user.ID)
	sess, err := s.issueSessionCookie(w, r, user)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "password updated; please sign in again"})
		return
	}
	s.recordAudit(r, p, "auth", "change_password", user.Username, "", "", "", "", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"csrfToken":          sess.CSRFToken,
		"mustChangePassword": false,
	})
}

func (s *Server) handleAuthMFASetup(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p.OperatorType != "human" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only human accounts can enroll MFA"})
		return
	}
	user, err := s.opts.Store.GetUserByID(r.Context(), p.ID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "account not found"})
		return
	}
	secret, err := GenerateTOTPSecret()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate TOTP secret"})
		return
	}
	user.TOTPSecret = secret
	user.TOTPEnabled = false
	user.UpdatedAt = s.now()
	if err := s.opts.Store.UpdateUser(r.Context(), user); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	uri := TOTPProvisioningURI("GrainFrontierAdmin", user.Username, secret)
	s.recordAudit(r, p, "auth", "mfa_setup", user.Username, "", "", "", "", nil)
	writeJSON(w, http.StatusOK, map[string]string{
		"secret":     secret,
		"otpauthUri": uri,
	})
}

func (s *Server) handleAuthMFAEnable(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p.OperatorType != "human" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only human accounts can enable MFA"})
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	user, err := s.opts.Store.GetUserByID(r.Context(), p.ID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "account not found"})
		return
	}
	if user.TOTPSecret == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "call /api/auth/mfa/setup first"})
		return
	}
	if !VerifyTOTPCode(user.TOTPSecret, req.Code, s.now()) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid TOTP verification code"})
		return
	}
	user.TOTPEnabled = true
	user.UpdatedAt = s.now()
	if err := s.opts.Store.UpdateUser(r.Context(), user); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.recordAudit(r, p, "auth", "mfa_enable", user.Username, "", "", "", "", nil)
	writeJSON(w, http.StatusOK, map[string]bool{"totpEnabled": true})
}

func (s *Server) handleAuthMFADisable(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p.OperatorType != "human" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only human accounts can disable MFA"})
		return
	}
	if s.opts.RequireMFA {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "MFA is enforced by server security policy"})
		return
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	user, err := s.opts.Store.GetUserByID(r.Context(), p.ID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "account not found"})
		return
	}
	ok, err := security.VerifyPassword(req.Password, user.PasswordHash)
	if err != nil || !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid password"})
		return
	}
	if user.TOTPEnabled && !VerifyTOTPCode(user.TOTPSecret, req.Code, s.now()) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid TOTP code"})
		return
	}
	user.TOTPSecret = ""
	user.TOTPEnabled = false
	user.UpdatedAt = s.now()
	if err := s.opts.Store.UpdateUser(r.Context(), user); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.recordAudit(r, p, "auth", "mfa_disable", user.Username, "", "", "", "", nil)
	writeJSON(w, http.StatusOK, map[string]bool{"totpEnabled": false})
}

// --- 管理员实名账号管理（需 admin:user_manage 权限） ---

// handleAdminListUsers 返回全部管理员列表（密码哈希与 TOTP 密钥已通过 json:"-" 脱敏）。
func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.opts.Store.ListUsers(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	var req struct {
		Username           string   `json:"username"`
		DisplayName        string   `json:"displayName"`
		Password           string   `json:"password"`
		Roles              []string `json:"roles"`
		AllowedServers     []string `json:"allowedServers"`
		MustChangePassword *bool    `json:"mustChangePassword"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	username := strings.TrimSpace(req.Username)
	if len(username) < 3 || len(username) > 48 || strings.ContainsAny(username, " \t\r\n") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username must be 3-48 non-whitespace characters"})
		return
	}
	if err := ValidatePassword(req.Password); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	roles, err := s.validateRoleNames(r.Context(), req.Roles)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	hash, err := security.HashPassword(req.Password, security.DefaultArgon2Params())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		return
	}
	id, err := NewEntityID("usr_")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	now := s.now()
	mustChange := true
	if req.MustChangePassword != nil {
		mustChange = *req.MustChangePassword
	}
	display := strings.TrimSpace(req.DisplayName)
	if display == "" {
		display = username
	}
	servers := NormalizeServers(req.AllowedServers)
	if len(servers) == 0 {
		servers = []string{"*"}
	}
	u := &AdminUser{
		ID:                 id,
		Username:           username,
		UsernameLower:      strings.ToLower(username),
		DisplayName:        display,
		PasswordHash:       hash,
		Roles:              roles,
		AllowedServers:     servers,
		Enabled:            true,
		MustChangePassword: mustChange,
		PermVersion:        1,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	err = s.opts.Store.CreateUser(r.Context(), u)
	s.recordAudit(r, p, "admin", "create_admin_user", u.Username, "roles="+strings.Join(roles, ","), "", "", "", err)
	if errors.Is(err, ErrAlreadyExists) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "username already exists"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

// handleAdminUpdateUser 更新管理员显示名、角色、区服范围或启停状态；
// 禁止禁用自身或移除最后一个启用的 super_admin，变更权限/禁用时立即递增 PermVersion 并踢下线。
func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	target, err := s.opts.Store.GetUserByID(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "admin user not found"})
		return
	}
	var req struct {
		DisplayName    *string  `json:"displayName"`
		Roles          []string `json:"roles"`
		AllowedServers []string `json:"allowedServers"`
		Enabled        *bool    `json:"enabled"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	wasSuper := slices.Contains(target.Roles, RoleSuperAdmin) && target.Enabled
	revokeSessions := false

	if req.DisplayName != nil {
		if d := strings.TrimSpace(*req.DisplayName); d != "" {
			target.DisplayName = d
		}
	}
	if req.Roles != nil {
		roles, err := s.validateRoleNames(r.Context(), req.Roles)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		target.Roles = roles
		revokeSessions = true
	}
	if req.AllowedServers != nil {
		servers := NormalizeServers(req.AllowedServers)
		if len(servers) == 0 {
			servers = []string{"*"}
		}
		target.AllowedServers = servers
		revokeSessions = true
	}
	if req.Enabled != nil {
		if target.ID == p.ID && !*req.Enabled {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot disable your own account"})
			return
		}
		target.Enabled = *req.Enabled
		if !*req.Enabled {
			revokeSessions = true
		}
	}
	stillSuper := slices.Contains(target.Roles, RoleSuperAdmin) && target.Enabled
	if wasSuper && !stillSuper {
		if ok, err := s.hasAnotherActiveSuperAdmin(r.Context(), target.ID); err != nil || !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot remove or disable the last active super_admin"})
			return
		}
	}
	if revokeSessions {
		target.PermVersion++
	}
	target.UpdatedAt = s.now()
	err = s.opts.Store.UpdateUser(r.Context(), target)
	if err == nil && revokeSessions {
		_ = s.opts.Sessions.RevokeUserSessions(r.Context(), target.ID)
	}
	s.recordAudit(r, p, "admin", "update_admin_user", target.Username, "roles="+strings.Join(target.Roles, ",")+" enabled="+strconv.FormatBool(target.Enabled), "", "", "", err)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, target)
}

func (s *Server) handleAdminResetPassword(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	target, err := s.opts.Store.GetUserByID(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "admin user not found"})
		return
	}
	var req struct {
		NewPassword string `json:"newPassword"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if err := ValidatePassword(req.NewPassword); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	hash, err := security.HashPassword(req.NewPassword, security.DefaultArgon2Params())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to hash password"})
		return
	}
	target.PasswordHash = hash
	target.MustChangePassword = true
	target.PermVersion++
	target.UpdatedAt = s.now()
	err = s.opts.Store.UpdateUser(r.Context(), target)
	if err == nil {
		_ = s.opts.Sessions.RevokeUserSessions(r.Context(), target.ID)
	}
	s.recordAudit(r, p, "admin", "reset_admin_password", target.Username, "", "", "", "", err)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "userId": target.ID})
}

func (s *Server) handleAdminResetMFA(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	target, err := s.opts.Store.GetUserByID(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "admin user not found"})
		return
	}
	target.TOTPSecret = ""
	target.TOTPEnabled = false
	target.PermVersion++
	target.UpdatedAt = s.now()
	err = s.opts.Store.UpdateUser(r.Context(), target)
	if err == nil {
		_ = s.opts.Sessions.RevokeUserSessions(r.Context(), target.ID)
	}
	s.recordAudit(r, p, "admin", "reset_admin_mfa", target.Username, "", "", "", "", err)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "userId": target.ID})
}

func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	if id == p.ID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot delete your own account"})
		return
	}
	target, err := s.opts.Store.GetUserByID(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "admin user not found"})
		return
	}
	if slices.Contains(target.Roles, RoleSuperAdmin) && target.Enabled {
		if ok, err := s.hasAnotherActiveSuperAdmin(r.Context(), target.ID); err != nil || !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot delete the last active super_admin"})
			return
		}
	}
	err = s.opts.Store.DeleteUser(r.Context(), target.ID)
	if err == nil {
		_ = s.opts.Sessions.RevokeUserSessions(r.Context(), target.ID)
	}
	s.recordAudit(r, p, "admin", "delete_admin_user", target.Username, "", "", "", "", err)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "userId": target.ID})
}

func (s *Server) validateRoleNames(ctx context.Context, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, errors.New("at least one role is required")
	}
	roleMap, err := s.loadRoleMap(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, len(names))
	for _, raw := range names {
		n := strings.TrimSpace(raw)
		if n == "" {
			continue
		}
		if _, ok := roleMap[n]; !ok {
			return nil, errors.New("unknown role: " + n)
		}
		if _, dup := seen[n]; !dup {
			seen[n] = struct{}{}
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("at least one valid role is required")
	}
	return out, nil
}

func (s *Server) hasAnotherActiveSuperAdmin(ctx context.Context, excludeID string) (bool, error) {
	users, err := s.opts.Store.ListUsers(ctx)
	if err != nil {
		return false, err
	}
	for _, u := range users {
		if u.ID != excludeID && u.Enabled && slices.Contains(u.Roles, RoleSuperAdmin) {
			return true, nil
		}
	}
	return false, nil
}

// --- RBAC Roles Management (admin:role_manage) ---

func (s *Server) handleAdminListRoles(w http.ResponseWriter, r *http.Request) {
	roles, err := s.opts.Store.ListRoles(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"roles":          roles,
		"allPermissions": AllPermissions(),
	})
}

func (s *Server) handleAdminUpsertRole(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	var req struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Permissions []string `json:"permissions"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		name = strings.TrimSpace(req.Name)
	}
	if len(name) < 2 || len(name) > 48 || strings.ContainsAny(name, " \t\r\n/") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid role name"})
		return
	}
	if name == RoleSuperAdmin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "super_admin role cannot be modified"})
		return
	}
	perms, ok := SanitizePermissions(req.Permissions)
	if !ok || len(perms) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid non-empty permissions required"})
		return
	}
	now := s.now()
	role := &AdminRole{
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		Permissions: perms,
		System:      false,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if existing, err := s.opts.Store.GetRole(r.Context(), name); err == nil {
		role.System = existing.System
		role.CreatedAt = existing.CreatedAt
	}
	err := s.opts.Store.UpsertRole(r.Context(), role)
	s.recordAudit(r, p, "admin", "upsert_role", name, "perms="+strings.Join(perms, ","), "", "", "", err)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, role)
}

func (s *Server) handleAdminDeleteRole(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	name := strings.TrimSpace(r.PathValue("name"))
	err := s.opts.Store.DeleteRole(r.Context(), name)
	s.recordAudit(r, p, "admin", "delete_role", name, "", "", "", "", err)
	if errors.Is(err, ErrSystemRole) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "role not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "name": name})
}

// --- Scoped Machine API Keys (admin:apikey_manage) ---

func (s *Server) handleAdminListAPIKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.opts.Store.ListAPIKeys(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"apiKeys": keys})
}

func (s *Server) handleAdminCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	var req struct {
		Name           string   `json:"name"`
		Scopes         []string `json:"scopes"`
		AllowedServers []string `json:"allowedServers"`
		ExpiresInDays  int      `json:"expiresInDays"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 64 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "API key name must be 2-64 characters"})
		return
	}
	scopes, ok := SanitizePermissions(req.Scopes)
	if !ok || len(scopes) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid non-empty scopes required"})
		return
	}
	id, err := NewEntityID("key_")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	rawKey, prefix, hash, err := GenerateAPIKey()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	now := s.now()
	var expiresAt *time.Time
	if req.ExpiresInDays > 0 {
		exp := now.Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
		expiresAt = &exp
	}
	servers := NormalizeServers(req.AllowedServers)
	if len(servers) == 0 {
		servers = []string{"*"}
	}
	k := &AdminAPIKey{
		ID:             id,
		Name:           name,
		KeyPrefix:      prefix,
		KeyHash:        hash,
		Scopes:         scopes,
		AllowedServers: servers,
		CreatedBy:      p.Username,
		ExpiresAt:      expiresAt,
		CreatedAt:      now,
	}
	err = s.opts.Store.CreateAPIKey(r.Context(), k)
	s.recordAudit(r, p, "admin", "create_api_key", name, "scopes="+strings.Join(scopes, ","), "", "", "", err)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"apiKey":       k,
		"plaintextKey": rawKey,
	})
}

func (s *Server) handleAdminRevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	err := s.opts.Store.RevokeAPIKey(r.Context(), id, s.now())
	s.recordAudit(r, p, "admin", "revoke_api_key", id, "", "", "", "", err)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "API key not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "id": id})
}

// --- 高危操作 Maker-Checker 双人审批中心 ---

// submitApproval 将高危操作参数快照落库为 pending 审批单并返回 202 Accepted，等待另一名复核员审批后再执行。
func (s *Server) submitApproval(w http.ResponseWriter, r *http.Request, domain, action, target, serverID, summary, reason string, payload any) {
	p := principalFrom(r)
	raw, err := json.Marshal(payload)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	id, err := NewEntityID("apr_")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	now := s.now()
	ticket := &ApprovalTicket{
		ID:            id,
		Action:        action,
		Domain:        domain,
		Target:        target,
		ServerID:      serverID,
		Payload:       raw,
		Summary:       summary,
		Reason:        reason,
		Status:        ApprovalPending,
		RequesterID:   p.ID,
		RequesterName: p.Username,
		CreatedAt:     now,
		UpdatedAt:     now,
		ExpiresAt:     now.Add(approvalTicketTTL),
	}
	err = s.opts.Store.CreateApproval(r.Context(), ticket)
	s.recordAudit(r, p, domain, "request_approval:"+action, target, summary, reason, id, "", err)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"approvalRequired": true,
		"ticket":           ticket,
	})
}

func (s *Server) handleAdminListApprovals(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	status := ApprovalStatus(strings.TrimSpace(r.URL.Query().Get("status")))
	limit := 100
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 {
			limit = n
		}
	}
	tickets, err := s.opts.Store.ListApprovals(r.Context(), status, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// Operators without review or audit read privileges only see their own submitted tickets.
	if !p.HasPerm(PermAdminApprovalReview) && !p.HasPerm(PermAuditRead) {
		filtered := make([]ApprovalTicket, 0, len(tickets))
		for _, t := range tickets {
			if t.RequesterID == p.ID {
				filtered = append(filtered, t)
			}
		}
		tickets = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"tickets": tickets})
}

// handleAdminApproveTicket 由另一名拥有 admin:approval_review 权限的复核员批准工单：
// 先通过 MongoDB 原子条件更新抢占执行权（硬防自审与并发重放），再调用下游集群执行并固化双人实名审计记录。
func (s *Server) handleAdminApproveTicket(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Comment string `json:"comment"`
	}
	_ = decodeJSONBody(r, &req)
	now := s.now()

	ticket, err := s.opts.Store.ClaimApprovalForExecution(r.Context(), id, p.ID, p.Username, strings.TrimSpace(req.Comment), now)
	if err != nil {
		s.recordAudit(r, p, "admin", "approve_ticket", id, req.Comment, "", id, p.Username, err)
		switch {
		case errors.Is(err, ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "approval ticket not found"})
		case errors.Is(err, ErrSelfApproval):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Maker-Checker violation: cannot approve your own request"})
		case errors.Is(err, ErrApprovalConflict):
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}

	result, execErr := s.executeApprovedTicket(r.Context(), ticket)
	execAt := s.now()
	if execErr != nil {
		_ = s.opts.Store.CompleteApproval(r.Context(), ticket.ID, ApprovalFailed, nil, execErr.Error(), execAt)
		ticket.Status = ApprovalFailed
		ticket.Error = execErr.Error()
		ticket.ExecutedAt = &execAt
	} else {
		_ = s.opts.Store.CompleteApproval(r.Context(), ticket.ID, ApprovalExecuted, result, "", execAt)
		ticket.Status = ApprovalExecuted
		ticket.Result = result
		ticket.ExecutedAt = &execAt
	}
	// Audit logs both requester and approver with approvalId linkage.
	auditPrincipal := &Principal{
		OperatorType: p.OperatorType,
		ID:           ticket.RequesterID,
		Username:     ticket.RequesterName,
		Roles:        p.Roles,
	}
	s.recordAudit(r, auditPrincipal, ticket.Domain, ticket.Action, ticket.Target, ticket.Summary, ticket.Reason, ticket.ID, p.Username, execErr)
	if execErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": execErr.Error(), "ticket": ticket})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticket, "result": result})
}

func (s *Server) handleAdminRejectTicket(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Comment string `json:"comment"`
	}
	_ = decodeJSONBody(r, &req)
	ticket, err := s.opts.Store.RejectApproval(r.Context(), id, p.ID, p.Username, strings.TrimSpace(req.Comment), s.now())
	s.recordAudit(r, p, "admin", "reject_ticket", id, req.Comment, "", id, p.Username, err)
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "approval ticket not found"})
		case errors.Is(err, ErrSelfApproval):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Maker-Checker violation: cannot reject your own request (use cancel instead)"})
		case errors.Is(err, ErrApprovalConflict):
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticket})
}

func (s *Server) handleAdminCancelTicket(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	ticket, err := s.opts.Store.CancelApproval(r.Context(), id, p.ID, s.now())
	s.recordAudit(r, p, "admin", "cancel_ticket", id, "", "", id, "", err)
	if errors.Is(err, ErrApprovalConflict) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "ticket cannot be cancelled (not pending or not requester)"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket": ticket})
}

func (s *Server) executeApprovedTicket(ctx context.Context, t *ApprovalTicket) (json.RawMessage, error) {
	opTag := t.RequesterName + " (approved by " + t.ApproverName + ")"
	switch t.Action {
	case "delete_character", "adjust_gold", "send_mail", "send_global_mail", "kick_all", "transfer_character":
		var payload map[string]any
		if err := json.Unmarshal(t.Payload, &payload); err != nil {
			return nil, err
		}
		return s.callGame(ctx, opTag, t.Action, t.ID, payload)
	case "soft_merge_server":
		var payload map[string]any
		if err := json.Unmarshal(t.Payload, &payload); err != nil {
			return nil, err
		}
		srcServer, _ := payload["sourceServerId"].(string)
		if s.opts.Auth != nil && strings.TrimSpace(srcServer) != "" {
			if err := s.opts.Auth.AdminSetServerState(ctx, srcServer, "maintenance", "Server merging into target realm"); err != nil {
				return nil, fmt.Errorf("set source server %s maintenance: %w", srcServer, err)
			}
		}
		return s.callGame(ctx, opTag, t.Action, t.ID, payload)
	case "set_server_state":
		if s.opts.Auth == nil {
			return nil, errors.New("auth backend unavailable")
		}
		var req struct {
			ServerID string `json:"serverId"`
			Status   string `json:"status"`
			Notice   string `json:"notice"`
		}
		if err := json.Unmarshal(t.Payload, &req); err != nil {
			return nil, err
		}
		if err := s.opts.Auth.AdminSetServerState(ctx, req.ServerID, req.Status, req.Notice); err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(req)
		return raw, nil
	default:
		return nil, errors.New("unsupported approval action: " + t.Action)
	}
}
