package internal

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
)

//go:embed all:ui/dist
var uiFS embed.FS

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

// ClusterBackend abstracts Grain/etcd RPCs for Game GM commands and Ops runtime broadcasts.
type ClusterBackend interface {
	GameAdminCall(ctx context.Context, cmd *pbi.AdminCommand) (*pbi.AdminReply, error)
	PublishOpsConfig(cfg *pbi.OpsRuntimeConfig) error
	ClusterNodes(ctx context.Context) ([]ClusterNodeInfo, error)
	GateEndpoints(ctx context.Context) ([]GateEndpointView, error)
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

// AuditEntry records every GM and Ops administrative action.
type AuditEntry struct {
	ID       int64     `json:"id"`
	Time     time.Time `json:"time"`
	Role     string    `json:"role"` // "gm" | "ops"
	Operator string    `json:"operator"`
	Action   string    `json:"action"`
	Target   string    `json:"target"`
	Detail   string    `json:"detail,omitempty"`
	OK       bool      `json:"ok"`
	Error    string    `json:"error,omitempty"`
}

// AuditLog stores a bounded in-memory audit trail and mirrors entries to slog.
type AuditLog struct {
	mu      sync.Mutex
	seq     atomic.Int64
	max     int
	entries []AuditEntry
	logger  *slog.Logger
}

func NewAuditLog(max int, logger *slog.Logger) *AuditLog {
	if max <= 0 {
		max = 500
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &AuditLog{max: max, logger: logger}
}

func (a *AuditLog) Record(role, operator, action, target, detail string, err error) {
	if operator == "" {
		operator = "anonymous_" + role
	}
	entry := AuditEntry{
		ID:       a.seq.Add(1),
		Time:     time.Now().UTC(),
		Role:     role,
		Operator: operator,
		Action:   action,
		Target:   target,
		Detail:   detail,
		OK:       err == nil,
	}
	if err != nil {
		entry.Error = err.Error()
	}
	a.mu.Lock()
	a.entries = append(a.entries, entry)
	if len(a.entries) > a.max {
		a.entries = a.entries[len(a.entries)-a.max:]
	}
	a.mu.Unlock()
	a.logger.Info("admin audit",
		"role", entry.Role,
		"operator", entry.Operator,
		"action", entry.Action,
		"target", entry.Target,
		"ok", entry.OK,
	)
}

func (a *AuditLog) List(role string, limit int) []AuditEntry {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]AuditEntry, 0, limit)
	for i := len(a.entries) - 1; i >= 0 && len(out) < limit; i-- {
		e := a.entries[i]
		if role != "" && e.Role != role {
			continue
		}
		out = append(out, e)
	}
	return out
}

// ServerOptions configures the unified GM & Ops Console HTTP server.
type ServerOptions struct {
	GMToken        string
	OpsToken       string
	Auth           AuthBackend
	Cluster        ClusterBackend
	MetricsTargets []string
	Logger         *slog.Logger
}

// Server serves both the GM Management Console (/api/gm/*) and Ops Console (/api/ops/*)
// plus the embedded Web UI (/).
type Server struct {
	opts   ServerOptions
	audit  *AuditLog
	httpCl *http.Client
}

func NewServer(opts ServerOptions) *Server {
	return &Server{
		opts:   opts,
		audit:  NewAuditLog(500, opts.Logger),
		httpCl: &http.Client{Timeout: 3 * time.Second},
	}
}

func equalSecret(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.Handle("GET /", s.spaHandler())

	// --- GM 游戏管理后台（玩家账号、角色、道具、金币、邮件） ---
	mux.HandleFunc("GET /api/gm/accounts", s.requireGM(s.handleGMLookupAccount))
	mux.HandleFunc("GET /api/gm/accounts/{id}", s.requireGM(s.handleGMGetAccount))
	mux.HandleFunc("POST /api/gm/accounts/{id}/lock", s.requireGM(s.handleGMLockAccount))
	mux.HandleFunc("POST /api/gm/accounts/{id}/unlock", s.requireGM(s.handleGMUnlockAccount))
	mux.HandleFunc("POST /api/gm/accounts/{id}/kick", s.requireGM(s.handleGMKickAccount))
	mux.HandleFunc("GET /api/gm/accounts/{id}/characters", s.requireGM(s.handleGMListCharacters))
	mux.HandleFunc("GET /api/gm/characters/{id}", s.requireGM(s.handleGMGetCharacter))
	mux.HandleFunc("POST /api/gm/characters/{id}/delete", s.requireGM(s.handleGMDeleteCharacter))
	mux.HandleFunc("POST /api/gm/characters/{id}/items/grant", s.requireGM(s.handleGMGrantItem))
	mux.HandleFunc("POST /api/gm/characters/{id}/items/revoke", s.requireGM(s.handleGMRevokeItem))
	mux.HandleFunc("POST /api/gm/characters/{id}/gold", s.requireGM(s.handleGMAdjustGold))
	mux.HandleFunc("GET /api/gm/characters/{id}/mails", s.requireGM(s.handleGMListMails))
	mux.HandleFunc("DELETE /api/gm/characters/{id}/mails/{mailId}", s.requireGM(s.handleGMDeleteMail))
	mux.HandleFunc("POST /api/gm/mails/send", s.requireGM(s.handleGMSendMail))
	mux.HandleFunc("POST /api/gm/mails/global", s.requireGM(s.handleGMSendGlobalMail))
	mux.HandleFunc("GET /api/gm/audit", s.requireGM(s.handleAudit("gm")))

	// --- Ops 游戏运维后台（集群拓扑、区服维护开关、全服广播/踢人、热区/游客动态调控、指标） ---
	mux.HandleFunc("GET /api/ops/overview", s.requireOps(s.handleOpsOverview))
	mux.HandleFunc("POST /api/ops/servers/{id}/state", s.requireOps(s.handleOpsServerState))
	mux.HandleFunc("POST /api/ops/broadcast", s.requireOps(s.handleOpsBroadcast))
	mux.HandleFunc("POST /api/ops/kick-all", s.requireOps(s.handleOpsKickAll))
	mux.HandleFunc("POST /api/ops/runtime-config", s.requireOps(s.handleOpsRuntimeConfig))
	mux.HandleFunc("GET /api/ops/metrics", s.requireOps(s.handleOpsMetrics))
	mux.HandleFunc("GET /api/ops/audit", s.requireOps(s.handleAudit("")))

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
		// SPA history fallback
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

func (s *Server) requireGM(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opts.GMToken == "" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "GM console token not configured"})
			return
		}
		tok := r.Header.Get("X-GM-Token")
		if !equalSecret(tok, s.opts.GMToken) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid GM token"})
			return
		}
		next(w, r)
	}
}

func (s *Server) requireOps(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opts.OpsToken == "" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Ops console token not configured"})
			return
		}
		tok := r.Header.Get("X-Ops-Token")
		if !equalSecret(tok, s.opts.OpsToken) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid Ops token"})
			return
		}
		next(w, r)
	}
}

func operatorOf(r *http.Request) string {
	op := strings.TrimSpace(r.Header.Get("X-Operator"))
	if len(op) > 64 {
		op = op[:64]
	}
	return op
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

// --- GM Handlers ---

func (s *Server) handleGMLookupAccount(w http.ResponseWriter, r *http.Request) {
	if s.opts.Auth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth backend unavailable"})
		return
	}
	username := strings.TrimSpace(r.URL.Query().Get("username"))
	if username == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username required"})
		return
	}
	acc, err := s.opts.Auth.AdminGetAccountByUsername(r.Context(), username)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, acc)
}

func (s *Server) handleGMGetAccount(w http.ResponseWriter, r *http.Request) {
	if s.opts.Auth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth backend unavailable"})
		return
	}
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid accountId"})
		return
	}
	acc, err := s.opts.Auth.AdminGetAccountByID(r.Context(), identity.AccountID(id))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, acc)
}

func (s *Server) handleGMLockAccount(w http.ResponseWriter, r *http.Request) {
	if s.opts.Auth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth backend unavailable"})
		return
	}
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid accountId"})
		return
	}
	var req struct {
		Reason          string `json:"reason"`
		DurationSeconds int64  `json:"durationSeconds"`
	}
	_ = decodeJSONBody(r, &req)
	err = s.opts.Auth.AdminBanAccount(r.Context(), identity.AccountID(id), req.Reason, req.DurationSeconds)
	if err == nil && s.opts.Cluster != nil {
		_, _ = s.callGame(r.Context(), operatorOf(r), "kick_account", "", map[string]any{"accountId": id, "reason": "account_locked"})
	}
	s.audit.Record("gm", operatorOf(r), "lock_account", strconv.FormatInt(id, 10), req.Reason, err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accountId": id, "locked": true, "durationSeconds": req.DurationSeconds})
}

func (s *Server) handleGMUnlockAccount(w http.ResponseWriter, r *http.Request) {
	if s.opts.Auth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth backend unavailable"})
		return
	}
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid accountId"})
		return
	}
	err = s.opts.Auth.AdminUnbanAccount(r.Context(), identity.AccountID(id))
	s.audit.Record("gm", operatorOf(r), "unlock_account", strconv.FormatInt(id, 10), "", err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accountId": id, "locked": false})
}

func (s *Server) handleGMKickAccount(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid accountId"})
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSONBody(r, &req)
	if s.opts.Auth != nil {
		_ = s.opts.Auth.AdminRevokeAccount(r.Context(), identity.AccountID(id))
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "kick_account", "", map[string]any{"accountId": id, "reason": req.Reason})
	s.audit.Record("gm", operatorOf(r), "kick_account", strconv.FormatInt(id, 10), req.Reason, err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMListCharacters(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid accountId"})
		return
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "list_characters", "", map[string]any{
		"accountId": id,
		"serverId":  strings.TrimSpace(r.URL.Query().Get("serverId")),
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMGetCharacter(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId"})
		return
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "get_character", "", map[string]any{"characterId": id})
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMDeleteCharacter(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId"})
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSONBody(r, &req)
	res, err := s.callGame(r.Context(), operatorOf(r), "delete_character", "", map[string]any{"characterId": id, "reason": req.Reason})
	s.audit.Record("gm", operatorOf(r), "delete_character", strconv.FormatInt(id, 10), req.Reason, err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMGrantItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId"})
		return
	}
	var req struct {
		TemplateID uint64 `json:"templateId"`
		Count      int32  `json:"count"`
		Reason     string `json:"reason"`
		ViaMail    bool   `json:"viaMail"`
		RequestID  string `json:"requestId"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "grant_item", req.RequestID, map[string]any{
		"characterId": id,
		"templateId":  req.TemplateID,
		"count":       req.Count,
		"reason":      req.Reason,
		"viaMail":     req.ViaMail,
	})
	s.audit.Record("gm", operatorOf(r), "grant_item", strconv.FormatInt(id, 10),
		"tpl="+strconv.FormatUint(req.TemplateID, 10)+" x"+strconv.Itoa(int(req.Count))+" "+req.Reason, err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMRevokeItem(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId"})
		return
	}
	var req struct {
		ItemUID    string `json:"itemUid"`
		TemplateID uint64 `json:"templateId"`
		Count      int32  `json:"count"`
		Reason     string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "revoke_item", "", map[string]any{
		"characterId": id,
		"itemUid":     req.ItemUID,
		"templateId":  req.TemplateID,
		"count":       req.Count,
		"reason":      req.Reason,
	})
	s.audit.Record("gm", operatorOf(r), "revoke_item", strconv.FormatInt(id, 10),
		"uid="+req.ItemUID+" tpl="+strconv.FormatUint(req.TemplateID, 10)+" x"+strconv.Itoa(int(req.Count)), err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMAdjustGold(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId"})
		return
	}
	var req struct {
		Delta     int64  `json:"delta"`
		Reason    string `json:"reason"`
		RequestID string `json:"requestId"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "adjust_gold", req.RequestID, map[string]any{
		"characterId": id,
		"delta":       req.Delta,
		"reason":      req.Reason,
	})
	s.audit.Record("gm", operatorOf(r), "adjust_gold", strconv.FormatInt(id, 10),
		"delta="+strconv.FormatInt(req.Delta, 10)+" "+req.Reason, err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMListMails(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId"})
		return
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "list_mails", "", map[string]any{
		"characterId": uint64(id),
		"serverId":    strings.TrimSpace(r.URL.Query().Get("serverId")),
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMDeleteMail(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	mailID, err2 := parsePositiveID(r.PathValue("mailId"))
	if err != nil || err2 != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId or mailId"})
		return
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "delete_mail", "", map[string]any{
		"characterId": uint64(id),
		"mailId":      uint64(mailID),
	})
	s.audit.Record("gm", operatorOf(r), "delete_mail", strconv.FormatInt(id, 10), "mailId="+strconv.FormatInt(mailID, 10), err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMSendMail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ToCharacterID uint64 `json:"toCharacterId"`
		Title         string `json:"title"`
		Content       string `json:"content"`
		Gold          int64  `json:"gold"`
		Items         []struct {
			TemplateID uint64 `json:"templateId"`
			Count      int32  `json:"count"`
		} `json:"items"`
		TTLDays   int    `json:"ttlDays"`
		RequestID string `json:"requestId"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "send_mail", req.RequestID, req)
	s.audit.Record("gm", operatorOf(r), "send_mail", strconv.FormatUint(req.ToCharacterID, 10), req.Title, err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMSendGlobalMail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServerID string `json:"serverId"`
		Title    string `json:"title"`
		Content  string `json:"content"`
		Gold     int64  `json:"gold"`
		Items    []struct {
			TemplateID uint64 `json:"templateId"`
			Count      int32  `json:"count"`
		} `json:"items"`
		TTLDays   int    `json:"ttlDays"`
		RequestID string `json:"requestId"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "send_global_mail", req.RequestID, req)
	s.audit.Record("gm", operatorOf(r), "send_global_mail", req.ServerID, req.Title, err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

// --- Ops Handlers ---

func (s *Server) handleOpsOverview(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"time": time.Now().UTC(),
	}
	if s.opts.Auth != nil {
		if servers, err := s.opts.Auth.ListServers(r.Context()); err == nil {
			out["servers"] = servers
		}
	}
	if s.opts.Cluster != nil {
		if nodes, err := s.opts.Cluster.ClusterNodes(r.Context()); err == nil {
			out["nodes"] = nodes
		}
		if gates, err := s.opts.Cluster.GateEndpoints(r.Context()); err == nil {
			out["gateEndpoints"] = gates
		}
		if onlineRaw, err := s.callGame(r.Context(), operatorOf(r), "online_summary", "", map[string]any{}); err == nil {
			out["online"] = onlineRaw
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleOpsServerState(w http.ResponseWriter, r *http.Request) {
	if s.opts.Auth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth backend unavailable"})
		return
	}
	serverID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Status string `json:"status"`
		Notice string `json:"notice"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	err := s.opts.Auth.AdminSetServerState(r.Context(), serverID, req.Status, req.Notice)
	s.audit.Record("ops", operatorOf(r), "set_server_state", serverID, req.Status+" "+req.Notice, err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"serverId": serverID, "status": req.Status, "notice": req.Notice})
}

func (s *Server) handleOpsBroadcast(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text   string `json:"text"`
		Sender string `json:"sender"`
	}
	if err := decodeJSONBody(r, &req); err != nil || strings.TrimSpace(req.Text) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "text required"})
		return
	}
	res, err := s.callGame(r.Context(), operatorOf(r), "broadcast_notice", "", req)
	s.audit.Record("ops", operatorOf(r), "broadcast_notice", "all", req.Text, err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleOpsKickAll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSONBody(r, &req)
	res, err := s.callGame(r.Context(), operatorOf(r), "kick_all", "", req)
	s.audit.Record("ops", operatorOf(r), "kick_all", "all", req.Reason, err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleOpsRuntimeConfig(w http.ResponseWriter, r *http.Request) {
	if s.opts.Cluster == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster backend unavailable"})
		return
	}
	var req struct {
		Target     string `json:"target"` // "gate" | "world" | "all"
		AllowGuest *bool  `json:"allowGuest"`
		CellCap    *int32 `json:"cellCap"`
		SafeCap    *int32 `json:"safeCap"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.Target == "" {
		req.Target = "all"
	}
	msg := &pbi.OpsRuntimeConfig{Target: req.Target}
	if req.AllowGuest != nil {
		msg.HasAllowGuest = true
		msg.AllowGuest = *req.AllowGuest
	}
	if req.CellCap != nil {
		msg.HasCellCap = true
		msg.CellCap = *req.CellCap
	}
	if req.SafeCap != nil {
		msg.HasSafeCap = true
		msg.SafeCap = *req.SafeCap
	}
	err := s.opts.Cluster.PublishOpsConfig(msg)
	detail, _ := json.Marshal(req)
	s.audit.Record("ops", operatorOf(r), "runtime_config", req.Target, string(detail), err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"applied": true, "target": req.Target})
}

func (s *Server) handleOpsMetrics(w http.ResponseWriter, r *http.Request) {
	results := make(map[string]any, len(s.opts.MetricsTargets))
	for _, target := range s.opts.MetricsTargets {
		u := strings.TrimSpace(target)
		if u == "" {
			continue
		}
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			u = "http://" + u
		}
		if !strings.HasSuffix(u, "/metrics") {
			u = strings.TrimRight(u, "/") + "/metrics"
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
		if err != nil {
			results[target] = map[string]string{"error": err.Error()}
			continue
		}
		resp, err := s.httpCl.Do(req)
		if err != nil {
			results[target] = map[string]string{"error": err.Error()}
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32768))
		resp.Body.Close()
		var lines []string
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "grain_") {
				lines = append(lines, line)
			}
		}
		results[target] = lines
	}
	writeJSON(w, http.StatusOK, map[string]any{"targets": results})
}

func (s *Server) handleAudit(role string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := 50
		if q := r.URL.Query().Get("limit"); q != "" {
			if n, err := strconv.Atoi(q); err == nil && n > 0 {
				limit = n
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": s.audit.List(role, limit)})
	}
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
	dec := json.NewDecoder(io.LimitReader(r.Body, 16384))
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
