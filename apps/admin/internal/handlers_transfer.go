package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// handleSubmitTransferApp accepts a player transfer application from the Customer Service page
// or an external paid transfer portal (via Scoped API Key with transfer:apply permission).
func (s *Server) handleSubmitTransferApp(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	var req struct {
		AccountID      int64                 `json:"accountId"`
		CharacterID    int64                 `json:"characterId"`
		CharacterName  string                `json:"characterName"`
		SourceServerID string                `json:"sourceServerId"`
		TargetServerID string                `json:"targetServerId"`
		Channel        string                `json:"channel"`
		OrderID        string                `json:"orderId"`
		PaymentStatus  TransferPaymentStatus `json:"paymentStatus"`
		FeeCents       int64                 `json:"feeCents"`
		Currency       string                `json:"currency"`
		Note           string                `json:"note"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	req.SourceServerID = strings.TrimSpace(req.SourceServerID)
	req.TargetServerID = strings.TrimSpace(req.TargetServerID)
	req.OrderID = strings.TrimSpace(req.OrderID)
	if req.CharacterID <= 0 || req.SourceServerID == "" || req.TargetServerID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "characterId, sourceServerId, and targetServerId required"})
		return
	}
	if req.SourceServerID == req.TargetServerID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sourceServerId and targetServerId must differ"})
		return
	}
	if req.FeeCents < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "feeCents cannot be negative"})
		return
	}
	if req.PaymentStatus == "" {
		if req.FeeCents > 0 {
			req.PaymentStatus = PaymentUnpaid
		} else {
			req.PaymentStatus = PaymentFree
		}
	}
	if !validPaymentStatus(req.PaymentStatus) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid paymentStatus (free|unpaid|paid|refunded)"})
		return
	}
	if req.PaymentStatus == PaymentPaid && req.OrderID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "orderId required when paymentStatus is paid"})
		return
	}
	if !p.CanAccessServer(req.SourceServerID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "source server outside operator scope"})
		return
	}
	id, err := NewEntityID("txa_")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	now := s.now()
	app := &TransferApplication{
		ID:             id,
		AccountID:      req.AccountID,
		CharacterID:    req.CharacterID,
		CharacterName:  strings.TrimSpace(req.CharacterName),
		SourceServerID: req.SourceServerID,
		TargetServerID: req.TargetServerID,
		Channel:        normalizeTransferChannel(req.Channel),
		OrderID:        req.OrderID,
		PaymentStatus:  req.PaymentStatus,
		FeeCents:       req.FeeCents,
		Currency:       strings.TrimSpace(req.Currency),
		Note:           strings.TrimSpace(req.Note),
		Status:         TransferAppPending,
		ApplicantID:    p.ID,
		ApplicantName:  p.Username,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	err = s.opts.Store.CreateTransferApp(r.Context(), app)
	s.recordAudit(r, p, "transfer", "submit_application", fmt.Sprintf("char:%d:%s->%s", app.CharacterID, app.SourceServerID, app.TargetServerID), app.OrderID, app.Note, app.ID, "", err)
	if errors.Is(err, ErrAlreadyExists) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "an active transfer application or orderId already exists"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"application": app})
}

func (s *Server) handleListTransferApps(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if !p.HasPerm(PermTransferApply) && !p.HasPerm(PermTransferReview) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "transfer:apply or transfer:review permission required"})
		return
	}
	q := r.URL.Query()
	var charID int64
	if raw := strings.TrimSpace(q.Get("characterId")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid characterId"})
			return
		}
		charID = n
	}
	limit := defaultTransferAppLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	list, err := s.opts.Store.ListTransferApps(r.Context(), TransferAppFilter{
		Status:         TransferAppStatus(strings.TrimSpace(q.Get("status"))),
		SourceServerID: strings.TrimSpace(q.Get("sourceServerId")),
		TargetServerID: strings.TrimSpace(q.Get("targetServerId")),
		CharacterID:    charID,
		OrderID:        strings.TrimSpace(q.Get("orderId")),
		Limit:          limit,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"applications": list})
}

func (s *Server) handleGetTransferApp(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if !p.HasPerm(PermTransferApply) && !p.HasPerm(PermTransferReview) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "transfer:apply or transfer:review permission required"})
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	app, err := s.opts.Store.GetTransferApp(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "transfer application not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"application": app})
}

func (s *Server) handleCancelTransferApp(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSONBody(r, &req)
	app, err := s.opts.Store.CancelTransferApp(r.Context(), id, p.Username, strings.TrimSpace(req.Reason), s.now())
	s.recordAudit(r, p, "transfer", "cancel_application", id, req.Reason, req.Reason, id, "", err)
	switch {
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "transfer application not found"})
	case errors.Is(err, ErrTransferAppConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"application": app})
	}
}

func (s *Server) executeTransferApp(ctx context.Context, r *http.Request, p *Principal, id, comment string) (*TransferApplication, int, error) {
	transferID, err := NewEntityID("txf_")
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	app, err := s.opts.Store.ClaimTransferAppForExecution(ctx, id, p.ID, p.Username, comment, transferID, s.now())
	if err != nil {
		s.recordAudit(r, p, "transfer", "approve_application", id, comment, "", id, p.Username, err)
		switch {
		case errors.Is(err, ErrNotFound):
			return nil, http.StatusNotFound, err
		case errors.Is(err, ErrTransferAppUnpaid):
			return nil, http.StatusPaymentRequired, err
		case errors.Is(err, ErrTransferAppConflict):
			return nil, http.StatusConflict, err
		default:
			return nil, http.StatusInternalServerError, err
		}
	}
	raw, execErr := s.callGame(ctx, p.Username, "transfer_character", app.TransferID, map[string]any{
		"characterId":    app.CharacterID,
		"targetServerId": app.TargetServerID,
		"mode":           "self_service",
		"reason":         fmt.Sprintf("application:%s order:%s %s", app.ID, app.OrderID, comment),
	})
	execAt := s.now()
	if execErr != nil {
		_ = s.opts.Store.CompleteTransferApp(ctx, app.ID, TransferAppFailed, app.TransferID, execErr.Error(), execAt)
		app.Status = TransferAppFailed
		app.Error = execErr.Error()
		app.ExecutedAt = &execAt
		s.recordAudit(r, p, "transfer", "approve_application", fmt.Sprintf("char:%d:%s->%s", app.CharacterID, app.SourceServerID, app.TargetServerID), comment, app.Note, app.ID, p.Username, execErr)
		return app, http.StatusBadGateway, execErr
	}
	var gameRes struct {
		TransferID string `json:"transferId"`
	}
	if json.Unmarshal(raw, &gameRes) == nil && gameRes.TransferID != "" {
		app.TransferID = gameRes.TransferID
	}
	_ = s.opts.Store.CompleteTransferApp(ctx, app.ID, TransferAppCompleted, app.TransferID, "", execAt)
	app.Status = TransferAppCompleted
	app.Error = ""
	app.ExecutedAt = &execAt
	s.recordAudit(r, p, "transfer", "approve_application", fmt.Sprintf("char:%d:%s->%s", app.CharacterID, app.SourceServerID, app.TargetServerID), comment, app.Note, app.ID, p.Username, nil)
	return app, http.StatusOK, nil
}

func (s *Server) handleApproveTransferApp(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Comment string `json:"comment"`
	}
	_ = decodeJSONBody(r, &req)
	app, status, err := s.executeTransferApp(r.Context(), r, p, id, strings.TrimSpace(req.Comment))
	if err != nil {
		resp := map[string]any{"error": err.Error()}
		if app != nil {
			resp["application"] = app
		}
		writeJSON(w, status, resp)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"application": app})
}

func (s *Server) handleRejectTransferApp(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Comment string `json:"comment"`
	}
	_ = decodeJSONBody(r, &req)
	comment := strings.TrimSpace(req.Comment)
	app, err := s.opts.Store.RejectTransferApp(r.Context(), id, p.ID, p.Username, comment, s.now())
	s.recordAudit(r, p, "transfer", "reject_application", id, comment, "", id, p.Username, err)
	switch {
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "transfer application not found"})
	case errors.Is(err, ErrTransferAppConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"application": app})
	}
}

func (s *Server) handleBatchApproveTransferApps(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	var req struct {
		ApplicationIDs []string `json:"applicationIds"`
		SourceServerID string   `json:"sourceServerId"`
		TargetServerID string   `json:"targetServerId"`
		Limit          int      `json:"limit"`
		Comment        string   `json:"comment"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	ids := make([]string, 0, len(req.ApplicationIDs))
	for _, raw := range req.ApplicationIDs {
		if id := strings.TrimSpace(raw); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		limit := req.Limit
		if limit <= 0 || limit > defaultBatchApproveMaxItems {
			limit = defaultBatchApproveMaxItems
		}
		matched, err := s.opts.Store.ListTransferApps(r.Context(), TransferAppFilter{
			Status:         TransferAppPending,
			SourceServerID: strings.TrimSpace(req.SourceServerID),
			TargetServerID: strings.TrimSpace(req.TargetServerID),
			Limit:          limit,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		for _, a := range matched {
			ids = append(ids, a.ID)
		}
	}
	type batchItem struct {
		ID          string            `json:"id"`
		CharacterID int64             `json:"characterId,omitempty"`
		Status      TransferAppStatus `json:"status,omitempty"`
		TransferID  string            `json:"transferId,omitempty"`
		Error       string            `json:"error,omitempty"`
	}
	results := make([]batchItem, 0, len(ids))
	succeeded, failed := 0, 0
	comment := strings.TrimSpace(req.Comment)
	for _, id := range ids {
		app, _, err := s.executeTransferApp(r.Context(), r, p, id, comment)
		item := batchItem{ID: id}
		if app != nil {
			item.CharacterID = app.CharacterID
			item.Status = app.Status
			item.TransferID = app.TransferID
		}
		if err != nil {
			item.Error = err.Error()
			failed++
		} else {
			succeeded++
		}
		results = append(results, item)
	}
	s.recordAudit(r, p, "transfer", "batch_approve_applications", fmt.Sprintf("total=%d ok=%d fail=%d", len(ids), succeeded, failed), comment, "", "", p.Username, nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"total":     len(ids),
		"succeeded": succeeded,
		"failed":    failed,
		"results":   results,
	})
}
