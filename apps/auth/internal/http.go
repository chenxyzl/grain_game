package internal

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/security"
)

const maxJSONBodyBytes = 4096

// HTTPServer wraps the Auth HTTP/HTTPS handlers and security policies.
type HTTPServer struct {
	svc           *Service
	adminToken    string
	internalToken string
	logger        *slog.Logger
}

func NewHTTPServer(svc *Service, adminToken string, logger *slog.Logger) *HTTPServer {
	return &HTTPServer{
		svc:        svc,
		adminToken: adminToken,
		logger:     NewRedactedLogger(logger),
	}
}

// WithInternalToken configures the shared secret required by internal Gate-to-Auth endpoints.
func (h *HTTPServer) WithInternalToken(token string) *HTTPServer {
	h.internalToken = token
	return h
}

// NewTLSHTTPServer builds an *http.Server enforcing TLS 1.2+ and conservative timeouts.
func NewTLSHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
}

// Handler 注册 Auth 全部公开、内部（Gate 核销票据）与管理（Admin 封禁/维护开关）HTTP 路由，
// 并挂载 rejectSensitiveQuery 中间件拦截通过 URL Query 误传密码或凭据的请求。
func (h *HTTPServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.handleHealth)
	mux.HandleFunc("GET /v1/servers", h.handleServers)
	mux.HandleFunc("POST /v1/accounts", h.handleRegister)
	mux.HandleFunc("POST /v1/login", h.handleLogin)
	mux.HandleFunc("POST /v1/logout", h.handleLogout)
	mux.HandleFunc("GET /v1/session", h.handleSession)
	mux.HandleFunc("POST /v1/queue", h.handleQueueEnqueue)
	mux.HandleFunc("GET /v1/queue", h.handleQueueStatus)
	mux.HandleFunc("DELETE /v1/queue", h.handleQueueLeave)
	mux.HandleFunc("POST /v1/tickets", h.handleIssueTicket)
	mux.HandleFunc("POST /v1/internal/tickets/consume", h.requireInternal(h.handleConsumeTicket))
	mux.HandleFunc("GET /v1/admin/accounts", h.requireAdmin(h.handleAdminLookupAccount))
	mux.HandleFunc("GET /v1/admin/accounts/{id}", h.requireAdmin(h.handleAdminGetAccount))
	mux.HandleFunc("POST /v1/admin/accounts/{id}/ban", h.requireAdmin(h.handleAdminBan))
	mux.HandleFunc("POST /v1/admin/accounts/{id}/unban", h.requireAdmin(h.handleAdminUnban))
	mux.HandleFunc("POST /v1/admin/accounts/{id}/revoke", h.requireAdmin(h.handleAdminRevokeAccount))
	mux.HandleFunc("POST /v1/admin/sessions/{sessionId}/revoke", h.requireAdmin(h.handleAdminRevokeSession))
	mux.HandleFunc("POST /v1/admin/servers/{id}/state", h.requireAdmin(h.handleAdminServerState))
	return h.rejectSensitiveQuery(mux)
}

// rejectSensitiveQuery 拒绝在 URL Query 中携带密码/令牌/票据等敏感字段的请求，防止凭据落入代理或访问日志。
func (h *HTTPServer) rejectSensitiveQuery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			for k := range r.URL.Query() {
				if isSensitiveKey(k) {
					h.logger.Warn("auth rejected sensitive query parameter", "path", r.URL.Path)
					writeError(w, http.StatusBadRequest, "secret_in_query", "credentials must not be sent in URL query")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (h *HTTPServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.Health(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "auth dependency unavailable")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPServer) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request")
		return
	}
	acc, err := h.svc.Register(r.Context(), req.Username, req.Password, clientIP(r))
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"accountId": acc.ID,
		"username":  acc.Username,
	})
}

func (h *HTTPServer) handleQueueEnqueue(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServerID string `json:"serverId"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request")
		return
	}
	st, err := h.svc.EnqueueServer(r.Context(), bearerToken(r), req.ServerID)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *HTTPServer) handleQueueStatus(w http.ResponseWriter, r *http.Request) {
	serverID := strings.TrimSpace(r.URL.Query().Get("serverId"))
	st, err := h.svc.QueueStatusFor(r.Context(), bearerToken(r), serverID)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *HTTPServer) handleQueueLeave(w http.ResponseWriter, r *http.Request) {
	serverID := strings.TrimSpace(r.URL.Query().Get("serverId"))
	if err := h.svc.LeaveQueue(r.Context(), bearerToken(r), serverID); err != nil {
		h.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPServer) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request")
		return
	}
	res, err := h.svc.Login(r.Context(), req.Username, req.Password, clientIP(r))
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPServer) handleLogout(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	if token == "" {
		var req struct {
			SessionToken string `json:"sessionToken"`
		}
		if r.ContentLength != 0 {
			if err := decodeJSON(r, &req); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request")
				return
			}
			token = req.SessionToken
		}
	}
	if token == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "session token required")
		return
	}
	if err := h.svc.Logout(r.Context(), token); err != nil {
		h.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPServer) handleSession(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "session token required")
		return
	}
	info, err := h.svc.ValidateSession(r.Context(), token)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *HTTPServer) handleServers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"servers": h.svc.ListServers(r.Context()),
	})
}

func (h *HTTPServer) handleIssueTicket(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "session token required")
		return
	}
	var req struct {
		ServerID  string `json:"serverId"`
		Transport string `json:"transport,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request")
		return
	}
	res, err := h.svc.IssueTicket(r.Context(), token, req.ServerID, req.Transport)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPServer) requireInternal(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.internalToken == "" {
			writeError(w, http.StatusForbidden, "internal_disabled", "internal endpoints are not enabled")
			return
		}
		supplied := r.Header.Get("X-Internal-Token")
		if !security.EqualConstantTime(supplied, h.internalToken) {
			h.logger.Warn("auth internal request unauthorized", "path", r.URL.Path, "ip", clientIP(r))
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid internal credentials")
			return
		}
		next(w, r)
	}
}

func (h *HTTPServer) handleConsumeTicket(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Ticket    string `json:"ticket"`
		ServerID  string `json:"serverId"`
		Transport string `json:"transport,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request")
		return
	}
	res, err := h.svc.ConsumeTicket(r.Context(), req.Ticket, req.ServerID, req.Transport)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *HTTPServer) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.adminToken == "" {
			writeError(w, http.StatusForbidden, "admin_disabled", "admin endpoints are not enabled")
			return
		}
		supplied := r.Header.Get("X-Admin-Token")
		if supplied == "" {
			supplied = bearerToken(r)
		}
		if !security.EqualConstantTime(supplied, h.adminToken) {
			h.logger.Warn("auth admin request unauthorized", "path", r.URL.Path, "ip", clientIP(r))
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid admin credentials")
			return
		}
		next(w, r)
	}
}

func (h *HTTPServer) handleAdminLookupAccount(w http.ResponseWriter, r *http.Request) {
	username := strings.TrimSpace(r.URL.Query().Get("username"))
	if username == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "username query parameter required")
		return
	}
	summary, err := h.svc.GetAccountSummaryByUsername(r.Context(), username)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (h *HTTPServer) handleAdminGetAccount(w http.ResponseWriter, r *http.Request) {
	id, err := ParseAccountID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_account_id", "invalid account ID")
		return
	}
	summary, err := h.svc.GetAccountSummaryByID(r.Context(), id)
	if err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (h *HTTPServer) handleAdminServerState(w http.ResponseWriter, r *http.Request) {
	serverID := strings.TrimSpace(r.PathValue("id"))
	if serverID == "" {
		writeError(w, http.StatusBadRequest, "invalid_server_id", "server ID required")
		return
	}
	var req struct {
		Status string `json:"status"`
		Notice string `json:"notice"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request")
		return
	}
	if err := h.svc.SetServerState(serverID, req.Status, req.Notice); err != nil {
		h.writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"serverId": serverID,
		"status":   req.Status,
		"notice":   req.Notice,
	})
}

func (h *HTTPServer) handleAdminBan(w http.ResponseWriter, r *http.Request) {
	id, err := ParseAccountID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_account_id", "invalid account ID")
		return
	}
	var req struct {
		Reason          string `json:"reason"`
		DurationSeconds int64  `json:"durationSeconds"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid JSON request")
			return
		}
	}
	if req.DurationSeconds < 0 {
		writeError(w, http.StatusBadRequest, "invalid_duration", "durationSeconds must be non-negative")
		return
	}
	if err := h.svc.BanAccount(r.Context(), id, req.Reason, time.Duration(req.DurationSeconds)*time.Second); err != nil {
		h.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPServer) handleAdminUnban(w http.ResponseWriter, r *http.Request) {
	id, err := ParseAccountID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_account_id", "invalid account ID")
		return
	}
	if err := h.svc.UnbanAccount(r.Context(), id); err != nil {
		h.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPServer) handleAdminRevokeAccount(w http.ResponseWriter, r *http.Request) {
	id, err := ParseAccountID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_account_id", "invalid account ID")
		return
	}
	if err := h.svc.RevokeAccountSessions(r.Context(), id); err != nil {
		h.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPServer) handleAdminRevokeSession(w http.ResponseWriter, r *http.Request) {
	sid := identity.SessionID(strings.TrimSpace(r.PathValue("sessionId")))
	if sid == "" {
		writeError(w, http.StatusBadRequest, "invalid_session_id", "invalid session ID")
		return
	}
	if err := h.svc.RevokeSession(r.Context(), sid); err != nil {
		h.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *HTTPServer) writeServiceError(w http.ResponseWriter, err error) {
	var rl RateLimitError
	if errors.As(err, &rl) {
		sec := int(rl.RetryAfter.Seconds())
		if sec < 1 {
			sec = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(sec))
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
		return
	}
	switch {
	case errors.Is(err, ErrInvalidUsername):
		writeError(w, http.StatusBadRequest, "invalid_username", "username must be 3-32 ASCII letters, digits, _, -, or .")
	case errors.Is(err, ErrInvalidPassword):
		writeError(w, http.StatusBadRequest, "invalid_password", "password must be 8-128 bytes")
	case errors.Is(err, ErrUsernameTaken):
		writeError(w, http.StatusConflict, "username_taken", "username already exists")
	case errors.Is(err, ErrInvalidCredentials):
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
	case errors.Is(err, ErrAccountBanned):
		writeError(w, http.StatusForbidden, "account_banned", "account is banned")
	case errors.Is(err, ErrSessionNotFound), errors.Is(err, ErrSessionRevoked), errors.Is(err, ErrSessionExpired):
		writeError(w, http.StatusUnauthorized, "invalid_session", "session is invalid or expired")
	case errors.Is(err, ErrTicketInvalid):
		writeError(w, http.StatusUnauthorized, "ticket_invalid", "ticket is invalid or already consumed")
	case errors.Is(err, ErrTicketExpired):
		writeError(w, http.StatusUnauthorized, "ticket_expired", "ticket has expired")
	case errors.Is(err, ErrTicketWrongServer):
		writeError(w, http.StatusForbidden, "ticket_wrong_server", "ticket target server mismatch")
	case errors.Is(err, ErrTicketWrongTransport):
		writeError(w, http.StatusForbidden, "ticket_wrong_transport", "ticket transport protocol mismatch")
	case errors.Is(err, ErrInvalidTransport):
		writeError(w, http.StatusBadRequest, "invalid_transport", "transport must be ws, tcp, or kcp")
	case errors.Is(err, ErrTransportUnavailable):
		writeError(w, http.StatusServiceUnavailable, "gate_unavailable", "no gate endpoint available for server")
	case errors.Is(err, ErrServerMaintenance):
		writeError(w, http.StatusServiceUnavailable, "server_maintenance", "server is under maintenance")
	case errors.Is(err, ErrInvalidServerState):
		writeError(w, http.StatusBadRequest, "invalid_server_state", "status must be online, busy, or maintenance")
	case errors.Is(err, ErrServerNotFound):
		writeError(w, http.StatusBadRequest, "server_not_found", "unknown target server")
	case errors.Is(err, ErrQueueFull):
		writeError(w, http.StatusServiceUnavailable, "queue_full", "login queue is full")
	case errors.Is(err, ErrQueueUnavailable):
		writeError(w, http.StatusServiceUnavailable, "queue_unavailable", "login queue unavailable")
	case errors.Is(err, ErrAccountNotFound):
		writeError(w, http.StatusNotFound, "account_not_found", "account not found")
	case errors.Is(err, ErrStoreUnavailable):
		writeError(w, http.StatusServiceUnavailable, "unavailable", "auth dependency unavailable")
	default:
		var qErr QueueRequiredError
		if errors.As(err, &qErr) {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"code":     "server_queue_required",
				"message":  qErr.Error(),
				"serverId": qErr.Status.ServerID,
				"position": qErr.Status.Position,
				"ahead":    qErr.Status.Ahead,
				"total":    qErr.Status.Total,
			})
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxJSONBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{
		"code":    code,
		"message": msg,
	})
}

func bearerToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
