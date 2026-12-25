package internal

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/table"
	pbi "grain_game/proto/gen/inner"
)

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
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
	p := principalFrom(r)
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
		_, _ = s.callGame(r.Context(), p.Username, "kick_account", "", map[string]any{"accountId": id, "reason": "account_locked"})
	}
	s.recordAudit(r, p, "gm", "lock_account", strconv.FormatInt(id, 10), "duration="+strconv.FormatInt(req.DurationSeconds, 10), req.Reason, "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accountId": id, "locked": true, "durationSeconds": req.DurationSeconds})
}

func (s *Server) handleGMUnlockAccount(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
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
	s.recordAudit(r, p, "gm", "unlock_account", strconv.FormatInt(id, 10), "", "", "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accountId": id, "locked": false})
}

func (s *Server) handleGMKickAccount(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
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
	res, err := s.callGame(r.Context(), p.Username, "kick_account", "", map[string]any{"accountId": id, "reason": req.Reason})
	s.recordAudit(r, p, "gm", "kick_account", strconv.FormatInt(id, 10), "", req.Reason, "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMListCharacters(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid accountId"})
		return
	}
	serverID := strings.TrimSpace(r.URL.Query().Get("serverId"))
	if serverID != "" && !p.CanAccessServer(serverID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "server scope denied: " + serverID})
		return
	}
	res, err := s.callGame(r.Context(), p.Username, "list_characters", "", map[string]any{
		"accountId": id,
		"serverId":  serverID,
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMGetCharacter(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId"})
		return
	}
	res, err := s.callGame(r.Context(), p.Username, "get_character", "", map[string]any{"characterId": id})
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

// handleGMDeleteCharacter 提交角色软注销申请（高危不可逆操作，强制走 Maker-Checker 双人审批）。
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
	// Destructive character soft-deletion always requires Maker-Checker dual approval.
	s.submitApproval(
		w, r, "gm", "delete_character", strconv.FormatInt(id, 10), "",
		fmt.Sprintf("注销角色 %d", id),
		req.Reason,
		map[string]any{"characterId": id, "reason": req.Reason},
	)
}

func (s *Server) handleGMGrantItem(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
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
	res, err := s.callGame(r.Context(), p.Username, "grant_item", req.RequestID, map[string]any{
		"characterId": id,
		"templateId":  req.TemplateID,
		"count":       req.Count,
		"reason":      req.Reason,
		"viaMail":     req.ViaMail,
	})
	s.recordAudit(r, p, "gm", "grant_item", strconv.FormatInt(id, 10),
		fmt.Sprintf("tpl=%d x%d viaMail=%v", req.TemplateID, req.Count, req.ViaMail), req.Reason, "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMRevokeItem(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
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
	res, err := s.callGame(r.Context(), p.Username, "revoke_item", "", map[string]any{
		"characterId": id,
		"itemUid":     req.ItemUID,
		"templateId":  req.TemplateID,
		"count":       req.Count,
		"reason":      req.Reason,
	})
	s.recordAudit(r, p, "gm", "revoke_item", strconv.FormatInt(id, 10),
		fmt.Sprintf("uid=%s tpl=%d x%d", req.ItemUID, req.TemplateID, req.Count), req.Reason, "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

// handleGMAdjustGold 调整角色金币；当单次绝对值达到 ApprovalGoldThreshold 时自动转入双人审批队列。
func (s *Server) handleGMAdjustGold(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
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
	payload := map[string]any{
		"characterId": id,
		"delta":       req.Delta,
		"reason":      req.Reason,
	}
	if absInt64(req.Delta) >= s.opts.ApprovalGoldThreshold {
		s.submitApproval(
			w, r, "gm", "adjust_gold", strconv.FormatInt(id, 10), "",
			fmt.Sprintf("大额金币变更 character=%d delta=%+d (阈值 %d)", id, req.Delta, s.opts.ApprovalGoldThreshold),
			req.Reason,
			payload,
		)
		return
	}
	res, err := s.callGame(r.Context(), p.Username, "adjust_gold", req.RequestID, payload)
	s.recordAudit(r, p, "gm", "adjust_gold", strconv.FormatInt(id, 10),
		fmt.Sprintf("delta=%+d", req.Delta), req.Reason, "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMListMails(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId"})
		return
	}
	serverID := strings.TrimSpace(r.URL.Query().Get("serverId"))
	if serverID != "" && !p.CanAccessServer(serverID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "server scope denied: " + serverID})
		return
	}
	res, err := s.callGame(r.Context(), p.Username, "list_mails", "", map[string]any{
		"characterId": uint64(id),
		"serverId":    serverID,
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMDeleteMail(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id, err := parsePositiveID(r.PathValue("id"))
	mailID, err2 := parsePositiveID(r.PathValue("mailId"))
	if err != nil || err2 != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId or mailId"})
		return
	}
	res, err := s.callGame(r.Context(), p.Username, "delete_mail", "", map[string]any{
		"characterId": uint64(id),
		"mailId":      uint64(mailID),
	})
	s.recordAudit(r, p, "gm", "delete_mail", strconv.FormatInt(id, 10), "mailId="+strconv.FormatInt(mailID, 10), "", "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

func (s *Server) handleGMSendMail(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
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
		Reason    string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.Gold >= s.opts.ApprovalGoldThreshold {
		s.submitApproval(
			w, r, "gm", "send_mail", strconv.FormatUint(req.ToCharacterID, 10), "",
			fmt.Sprintf("大额附件定向邮件 to=%d gold=%d title=%q", req.ToCharacterID, req.Gold, req.Title),
			req.Reason,
			req,
		)
		return
	}
	res, err := s.callGame(r.Context(), p.Username, "send_mail", req.RequestID, req)
	s.recordAudit(r, p, "gm", "send_mail", strconv.FormatUint(req.ToCharacterID, 10),
		fmt.Sprintf("title=%q gold=%d", req.Title, req.Gold), req.Reason, "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

// handleGMSendGlobalMail 发布全服广播邮件；先校验操作员区服范围，再强制提交 Maker-Checker 双人审批。
func (s *Server) handleGMSendGlobalMail(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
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
		Reason    string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if req.ServerID != "" && !p.CanAccessServer(req.ServerID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "server scope denied: " + req.ServerID})
		return
	}
	// Global broadcast mail always requires Maker-Checker approval.
	s.submitApproval(
		w, r, "gm", "send_global_mail", req.ServerID, req.ServerID,
		fmt.Sprintf("全服广播邮件 server=%s gold=%d title=%q", req.ServerID, req.Gold, req.Title),
		req.Reason,
		req,
	)
}

// --- Ops Handlers ---

func (s *Server) handleOpsOverview(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	out := map[string]any{
		"time": s.now(),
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
		if onlineRaw, err := s.callGame(r.Context(), p.Username, "online_summary", "", map[string]any{}); err == nil {
			out["online"] = onlineRaw
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleOpsServerState 切换区服对外状态；进入 maintenance 停服维护模式属于高危操作需经双人审批，恢复开服可直接生效。
func (s *Server) handleOpsServerState(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if s.opts.Auth == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth backend unavailable"})
		return
	}
	serverID := strings.TrimSpace(r.PathValue("id"))
	if !p.CanAccessServer(serverID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "server scope denied: " + serverID})
		return
	}
	var req struct {
		Status string `json:"status"`
		Notice string `json:"notice"`
		Reason string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.Status), "maintenance") {
		s.submitApproval(
			w, r, "ops", "set_server_state", serverID, serverID,
			fmt.Sprintf("切换区服 %s 进入维护模式 (%s)", serverID, req.Notice),
			req.Reason,
			map[string]any{"serverId": serverID, "status": "maintenance", "notice": req.Notice},
		)
		return
	}
	err := s.opts.Auth.AdminSetServerState(r.Context(), serverID, req.Status, req.Notice)
	s.recordAudit(r, p, "ops", "set_server_state", serverID, req.Status+" "+req.Notice, req.Reason, "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"serverId": serverID, "status": req.Status, "notice": req.Notice})
}

func (s *Server) handleOpsBroadcast(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	var req struct {
		Text   string `json:"text"`
		Sender string `json:"sender"`
	}
	if err := decodeJSONBody(r, &req); err != nil || strings.TrimSpace(req.Text) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "text required"})
		return
	}
	res, err := s.callGame(r.Context(), p.Username, "broadcast_notice", "", req)
	s.recordAudit(r, p, "ops", "broadcast_notice", "all", req.Text, "", "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeRawJSON(w, http.StatusOK, res)
}

// handleOpsKickAll 提交全服优雅清场踢人申请（高危运维操作，强制走 Maker-Checker 双人审批）。
func (s *Server) handleOpsKickAll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSONBody(r, &req)
	// Global maintenance kick-all always requires Maker-Checker approval.
	s.submitApproval(
		w, r, "ops", "kick_all", "all", "",
		fmt.Sprintf("全服优雅清场踢人 (reason=%s)", req.Reason),
		req.Reason,
		req,
	)
}

func (s *Server) handleOpsRuntimeConfig(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if s.opts.Cluster == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster backend unavailable"})
		return
	}
	var req struct {
		Target         string   `json:"target"` // "gate" | "world" | "game" | "all"
		AllowGuest     *bool    `json:"allowGuest"`
		CellCap        *int32   `json:"cellCap"`
		SafeCap        *int32   `json:"safeCap"`
		DisabledRpcIds *[]int32 `json:"disabledRpcIds"`
		LogLevel       *string  `json:"logLevel"`
		Reason         string   `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if strings.TrimSpace(req.Target) == "" {
		req.Target = common.OpsTargetAll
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
	if req.DisabledRpcIds != nil {
		msg.HasDisabledRpcIds = true
		msg.DisabledRpcIds = *req.DisabledRpcIds
	}
	if req.LogLevel != nil {
		msg.HasLogLevel = true
		msg.LogLevel = strings.TrimSpace(*req.LogLevel)
	}
	err := s.opts.Cluster.PublishOpsConfig(msg)
	detail, _ := json.Marshal(req)
	s.recordAudit(r, p, "ops", "runtime_config", req.Target, string(detail), req.Reason, "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"applied": true, "target": req.Target})
}

func (s *Server) handleOpsReloadTables(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if s.opts.Cluster == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster backend unavailable"})
		return
	}
	var req struct {
		Target   string `json:"target"`
		Version  string `json:"version"`
		SHA256   string `json:"sha256"`
		TableDir string `json:"tableDir"`
		Reason   string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = common.OpsTargetGame
	}
	version := strings.TrimSpace(req.Version)
	shaHex := strings.TrimSpace(req.SHA256)
	tableDir := strings.TrimSpace(req.TableDir)
	if shaHex == "" {
		probeDir := tableDir
		if probeDir == "" {
			probeDir = config.TableDir()
		}
		if computed, _, err := table.ComputeDirDigest(probeDir); err == nil {
			shaHex = computed
		}
	}
	if version == "" {
		version = table.ShortVersionFromSHA(shaHex)
	}
	msg := &pbi.OpsRuntimeConfig{
		Target:         target,
		HasReloadTable: true,
		TableVersion:   version,
		TableSha256:    shaHex,
		TableDir:       tableDir,
	}
	err := s.opts.Cluster.PublishOpsConfig(msg)
	detail, _ := json.Marshal(map[string]string{
		"target":   target,
		"version":  version,
		"sha256":   shaHex,
		"tableDir": tableDir,
	})
	s.recordAudit(r, p, "ops", "table_reload", target, string(detail), req.Reason, "", "", err)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"broadcasted": true,
		"target":      target,
		"version":     version,
		"sha256":      shaHex,
		"tableDir":    tableDir,
	})
}

func (s *Server) handleOpsTableVersions(w http.ResponseWriter, r *http.Request) {
	if s.opts.Cluster == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster backend unavailable"})
		return
	}
	nodes, err := s.opts.Cluster.TableVersions(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
}

// handleOpsTransferCharacter 提交单角色转服审批单（Maker-Checker 双人审批）。
func (s *Server) handleOpsTransferCharacter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CharacterID    int64  `json:"characterId"`
		TargetServerID string `json:"targetServerId"`
		Mode           string `json:"mode"`
		Reason         string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil || req.CharacterID <= 0 || strings.TrimSpace(req.TargetServerID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "characterId and targetServerId required"})
		return
	}
	req.TargetServerID = strings.TrimSpace(req.TargetServerID)
	s.submitApproval(
		w, r, "ops", "transfer_character", strconv.FormatInt(req.CharacterID, 10), req.TargetServerID,
		fmt.Sprintf("角色转服 char=%d -> %s", req.CharacterID, req.TargetServerID),
		req.Reason,
		req,
	)
}

// handleOpsSoftMerge 提交源服批量软合服审批单（Maker-Checker 双人审批：先将源服切维护，再批量驱动统一转服状态机）。
func (s *Server) handleOpsSoftMerge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SourceServerID string `json:"sourceServerId"`
		TargetServerID string `json:"targetServerId"`
		RatePerSec     int    `json:"ratePerSec"`
		Reason         string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil || strings.TrimSpace(req.SourceServerID) == "" || strings.TrimSpace(req.TargetServerID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceServerId and targetServerId required"})
		return
	}
	req.SourceServerID = strings.TrimSpace(req.SourceServerID)
	req.TargetServerID = strings.TrimSpace(req.TargetServerID)
	if req.SourceServerID == req.TargetServerID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceServerId and targetServerId must differ"})
		return
	}
	s.submitApproval(
		w, r, "ops", "soft_merge_server", req.SourceServerID+"->"+req.TargetServerID, req.SourceServerID,
		fmt.Sprintf("批量软合服 %s -> %s (rate=%d/s)", req.SourceServerID, req.TargetServerID, req.RatePerSec),
		req.Reason,
		req,
	)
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

// handleAuditQuery 直接尾读独立 JSONL 审计日志文件（audit.log），支持按域/操作人/动作/目标多维过滤。
func (s *Server) handleAuditQuery(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 100
	if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	entries := s.events.ReadAuditFiltered(eventlog.AuditFilter{
		Role:     strings.TrimSpace(q.Get("role")),
		Operator: strings.TrimSpace(q.Get("operator")),
		Action:   strings.TrimSpace(q.Get("action")),
		Target:   strings.TrimSpace(q.Get("target")),
		Limit:    limit,
	})
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}
