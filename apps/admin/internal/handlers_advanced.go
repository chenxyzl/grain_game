package internal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"grain_game/apps/shared/anticheat"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/hotscript"
	pbi "grain_game/proto/gen/inner"
)

const (
	gmActionEvictDiscardMemory = "evict_discard_memory"
)

// handleGMEvictDiscardMemory forcefully kicks an online character and discards its in-memory
// PlayerActor state without invoking SaveAll, preventing suspected memory corruption from overwriting MongoDB.
func (s *Server) handleGMEvictDiscardMemory(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	charID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || charID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid character id"})
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSONBody(r, &req)
	body := map[string]any{
		"characterId": charID,
		"reason":      strings.TrimSpace(req.Reason),
	}
	detail, _ := json.Marshal(body)
	raw, callErr := s.callGame(r.Context(), p.Username, gmActionEvictDiscardMemory, r.Header.Get("X-Request-Id"), body)
	s.recordAudit(r, p, "gm", gmActionEvictDiscardMemory, strconv.FormatInt(charID, 10), string(detail), req.Reason, "", "", callErr)
	if callErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": callErr.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// handleOpsHotScriptStatus returns the active compiled hot-reloadable rule bundle metadata.
func (s *Server) handleOpsHotScriptStatus(w http.ResponseWriter, _ *http.Request) {
	active := hotscript.Default().Active()
	if active == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"loaded":  false,
			"version": "",
			"sha256":  "",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"loaded":       true,
		"version":      active.Version,
		"sha256":       active.SHA256,
		"loadedAtUnix": active.LoadedAtUnix,
	})
}

// handleOpsHotScriptReload validates a declarative HotScript JSON bundle, updates the local sandbox,
// and broadcasts it cluster-wide to all OpsAgent nodes via OpsRuntimeConfig.
func (s *Server) handleOpsHotScriptReload(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	var req struct {
		Target         string `json:"target"`
		BundleJSON     string `json:"bundleJson"`
		ExpectedSHA256 string `json:"expectedSha256"`
		Reason         string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil || strings.TrimSpace(req.BundleJSON) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bundleJson required"})
		return
	}
	raw := []byte(req.BundleJSON)
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	expected := strings.TrimSpace(req.ExpectedSHA256)
	if expected != "" && expected != digest {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expectedSha256 mismatch"})
		return
	}
	compiled, err := hotscript.Default().ReloadJSON(raw, digest)
	if err != nil {
		s.recordAudit(r, p, "ops", "hotscript_reload", "cluster", "", req.Reason, "", "", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = common.OpsTargetAll
	}
	var pubErr error
	if s.opts.Cluster != nil {
		pubErr = s.opts.Cluster.PublishOpsConfig(&pbi.OpsRuntimeConfig{
			Target:             target,
			HasReloadHotscript: true,
			HotscriptJson:      raw,
			HotscriptSha256:    digest,
		})
	}
	detail, _ := json.Marshal(map[string]any{"target": target, "version": compiled.Version, "sha256": compiled.SHA256})
	s.recordAudit(r, p, "ops", "hotscript_reload", target, string(detail), req.Reason, "", "", pubErr)
	if pubErr != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": pubErr.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"version":      compiled.Version,
		"sha256":       compiled.SHA256,
		"loadedAtUnix": compiled.LoadedAtUnix,
		"target":       target,
	})
}

// handleOpsEconomyReconcile runs a real-time global double-entry asset conservation audit across all currencies.
func (s *Server) handleOpsEconomyReconcile(w http.ResponseWriter, r *http.Request) {
	if s.opts.Ledger == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "economy ledger store unavailable"})
		return
	}
	rep, err := s.opts.Ledger.Reconcile(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// handleOpsAntiCheatAlerts returns recent anti-cheat movement/economy alerts and deterministic replay streams
// tailed from the standalone JSONL behavior event log.
func (s *Server) handleOpsAntiCheatAlerts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var charID int64
	if raw := strings.TrimSpace(q.Get("charId")); raw != "" {
		charID, _ = strconv.ParseInt(raw, 10, 64)
	}
	limit := 50
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	var events []eventlog.BehaviorEvent
	if s.opts.Events != nil {
		events = s.opts.Events.ReadBehaviorFiltered(eventlog.BehaviorFilter{
			Event:  anticheat.BehaviorEventAlert,
			CharID: charID,
			Limit:  limit,
		})
	} else {
		events = []eventlog.BehaviorEvent{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": events})
}
