package internal

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	pbi "grain_game/proto/gen/inner"
)

func (s *Server) handleOpsMeshTopology(w http.ResponseWriter, r *http.Request) {
	if s.opts.Cluster == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster backend unavailable"})
		return
	}
	worldID := strings.TrimSpace(r.URL.Query().Get("worldId"))
	topo, err := s.opts.Cluster.MeshTopology(r.Context(), worldID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, topo)
}

// handleOpsMeshDrainSlot triggers a live lossless handover of all Region cells and CombatActor
// hosted on fromSlotId onto toSlotId (or any healthy standby slot) for zero-downtime World upgrades.
func (s *Server) handleOpsMeshDrainSlot(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if s.opts.Cluster == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster backend unavailable"})
		return
	}
	var req struct {
		WorldID    string `json:"worldId"`
		FromSlotID string `json:"fromSlotId"`
		ToSlotID   string `json:"toSlotId"`
		Reason     string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil || strings.TrimSpace(req.FromSlotID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "fromSlotId required"})
		return
	}
	pbReq := &pbi.MeshDrainSlotReq{
		WorldId:    strings.TrimSpace(req.WorldID),
		FromSlotId: strings.TrimSpace(req.FromSlotID),
		ToSlotId:   strings.TrimSpace(req.ToSlotID),
	}
	rep, err := s.opts.Cluster.MeshDrainSlot(r.Context(), pbReq)
	detail, _ := json.Marshal(req)
	auditErr := err
	if auditErr == nil && (rep == nil || !rep.Ok) {
		msg := "drain failed"
		if rep != nil && rep.Msg != "" {
			msg = rep.Msg
		}
		auditErr = fmt.Errorf("%s", msg)
	}
	s.recordAudit(r, p, "ops", "mesh_drain_slot", pbReq.FromSlotId, string(detail), req.Reason, "", "", auditErr)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if rep == nil || !rep.Ok {
		writeJSON(w, http.StatusConflict, rep)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleOpsMeshSplitCell(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if s.opts.Cluster == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster backend unavailable"})
		return
	}
	var req struct {
		WorldID      string `json:"worldId"`
		CellID       string `json:"cellId"`
		TargetSlotID string `json:"targetSlotId"`
		Axis         string `json:"axis"`
		SplitCoord   int32  `json:"splitCoord"`
		Reason       string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil || strings.TrimSpace(req.CellID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cellId required"})
		return
	}
	pbReq := &pbi.MeshSplitCellReq{
		WorldId:      strings.TrimSpace(req.WorldID),
		CellId:       strings.TrimSpace(req.CellID),
		TargetSlotId: strings.TrimSpace(req.TargetSlotID),
		Axis:         strings.TrimSpace(req.Axis),
		SplitCoord:   req.SplitCoord,
	}
	rep, err := s.opts.Cluster.MeshSplitCell(r.Context(), pbReq)
	detail, _ := json.Marshal(req)
	auditErr := err
	if auditErr == nil && (rep == nil || !rep.Ok) {
		msg := "split failed"
		if rep != nil && rep.Msg != "" {
			msg = rep.Msg
		}
		auditErr = fmt.Errorf("%s", msg)
	}
	s.recordAudit(r, p, "ops", "mesh_split_cell", pbReq.CellId, string(detail), req.Reason, "", "", auditErr)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if rep == nil || !rep.Ok {
		writeJSON(w, http.StatusConflict, rep)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleOpsMeshMergeCells(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if s.opts.Cluster == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster backend unavailable"})
		return
	}
	var req struct {
		WorldID      string `json:"worldId"`
		CellAID      string `json:"cellAId"`
		CellBID      string `json:"cellBId"`
		TargetSlotID string `json:"targetSlotId"`
		Reason       string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil || strings.TrimSpace(req.CellAID) == "" || strings.TrimSpace(req.CellBID) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cellAId and cellBId required"})
		return
	}
	pbReq := &pbi.MeshMergeCellsReq{
		WorldId:      strings.TrimSpace(req.WorldID),
		CellAId:      strings.TrimSpace(req.CellAID),
		CellBId:      strings.TrimSpace(req.CellBID),
		TargetSlotId: strings.TrimSpace(req.TargetSlotID),
	}
	rep, err := s.opts.Cluster.MeshMergeCells(r.Context(), pbReq)
	detail, _ := json.Marshal(req)
	auditErr := err
	if auditErr == nil && (rep == nil || !rep.Ok) {
		msg := "merge failed"
		if rep != nil && rep.Msg != "" {
			msg = rep.Msg
		}
		auditErr = fmt.Errorf("%s", msg)
	}
	s.recordAudit(r, p, "ops", "mesh_merge_cells", pbReq.CellAId+"+"+pbReq.CellBId, string(detail), req.Reason, "", "", auditErr)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if rep == nil || !rep.Ok {
		writeJSON(w, http.StatusConflict, rep)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleOpsCityStatus(w http.ResponseWriter, r *http.Request) {
	if s.opts.Cluster == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster backend unavailable"})
		return
	}
	worldID := strings.TrimSpace(r.URL.Query().Get("worldId"))
	status, err := s.opts.Cluster.CityStatus(r.Context(), worldID)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, status)
}
