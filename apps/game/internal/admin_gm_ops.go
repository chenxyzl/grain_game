package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/mongo"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
)

func (h *AdminHandler) handleEvictDiscardMemory(ctx context.Context, cmd *pbi.AdminCommand) *pbi.AdminReply {
	var req struct {
		CharacterID int64  `json:"characterId"`
		Reason      string `json:"reason"`
	}
	if err := json.Unmarshal(cmd.Payload, &req); err != nil || req.CharacterID <= 0 {
		return errReply(400, "valid characterId required")
	}
	charID := identity.CharacterID(req.CharacterID)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = AdminActionEvictDiscardMemory
	}
	// If character is offline, do not wake a cold PlayerActor unnecessarily.
	if !h.isCharOnline(charID) {
		return okReply(map[string]any{
			"characterId": req.CharacterID,
			"evicted":     false,
			"saved":       false,
			"note":        "character is not currently online",
		})
	}
	rep := h.routePlayerOp(ctx, charID, cmd)
	if rep == nil || rep.Code != 0 {
		return rep
	}
	if h.leave != nil {
		h.leave(charID, 0)
	}
	return rep
}

func (h *AdminHandler) handleDeleteCharacter(ctx context.Context, cmd *pbi.AdminCommand) *pbi.AdminReply {
	var req struct {
		CharacterID int64  `json:"characterId"`
		Reason      string `json:"reason"`
	}
	if err := json.Unmarshal(cmd.Payload, &req); err != nil || req.CharacterID <= 0 {
		return errReply(400, "valid characterId required")
	}
	charID := identity.CharacterID(req.CharacterID)
	rep := h.routePlayerOp(ctx, charID, cmd)
	if rep == nil || rep.Code != 0 {
		return rep
	}
	var res struct {
		AccountID int64 `json:"accountId"`
	}
	_ = json.Unmarshal(rep.Payload, &res)
	owner := identity.AccountID(res.AccountID)
	var connGen int64
	if owner > 0 {
		if h.evictAccount != nil {
			if _, cg, ok := h.evictAccount(ctx, owner, req.Reason); ok {
				connGen = cg
			}
		}
		if h.online != nil {
			if st, ok := h.online.ForceEvict(owner); ok && connGen == 0 {
				connGen = st.ConnGen
			}
		}
	}
	if h.leave != nil {
		h.leave(charID, connGen)
	}
	if h.kick != nil && owner > 0 {
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			reason = "character_deleted"
		}
		h.kick(owner, reason)
	}
	return rep
}

func (h *AdminHandler) handleGrantItem(ctx context.Context, cmd *pbi.AdminCommand) *pbi.AdminReply {
	var req struct {
		CharacterID int64  `json:"characterId"`
		TemplateID  uint64 `json:"templateId"`
		Count       int32  `json:"count"`
		Reason      string `json:"reason"`
		ViaMail     bool   `json:"viaMail"`
	}
	if err := json.Unmarshal(cmd.Payload, &req); err != nil || req.CharacterID <= 0 || req.TemplateID == 0 || req.Count <= 0 {
		return errReply(400, "characterId, templateId, and positive count required")
	}
	charID := identity.CharacterID(req.CharacterID)
	reqID := strings.TrimSpace(cmd.RequestId)
	if reqID == "" {
		reqID = fmt.Sprintf("gm_grant_%d_%d_%d", req.CharacterID, req.TemplateID, time.Now().UnixNano())
	}

	// Explicit viaMail always delivers directly through MailService without activating PlayerActor.
	if req.ViaMail {
		if h.gameplay == nil || h.gameplay.Mail() == nil {
			return errReply(503, "gameplay hub unavailable")
		}
		if h.charStore != nil {
			if _, err := h.charStore.FindByID(ctx, charID); err != nil {
				if errors.Is(err, mongo.ErrNoDocuments) {
					return errReply(404, "character not found")
				}
				return errReply(503, err.Error())
			}
		}
		content := strings.TrimSpace(req.Reason)
		if content == "" {
			content = offlineGrantMailContentDef
		}
		sent, err := h.gameplay.Mail().SendSystemMail(ctx, &MailRecord{
			ToUID:          uint64(charID),
			Title:          offlineGrantMailTitle,
			Content:        content,
			Items:          []MailAttachmentItem{{TemplateID: req.TemplateID, Count: req.Count}},
			IdempotencyKey: reqID,
		})
		if err != nil {
			return errReply(500, err.Error())
		}
		return okReply(map[string]any{
			"characterId": req.CharacterID,
			"templateId":  req.TemplateID,
			"count":       req.Count,
			"delivered":   AdminDeliveryMail,
			"mailId":      sent.ID,
		})
	}

	// When target character is offline and offline_inbox is configured, enqueue without waking PlayerActor!
	if !h.isCharOnline(charID) && h.offlineInbox != nil {
		if h.charStore != nil {
			if _, err := h.charStore.FindByID(ctx, charID); err != nil {
				if errors.Is(err, mongo.ErrNoDocuments) {
					return errReply(404, "character not found")
				}
				return errReply(503, err.Error())
			}
		}
		rec, created, err := h.offlineInbox.Enqueue(ctx, &OfflineOpRecord{
			CharID:         req.CharacterID,
			OpType:         OfflineOpGrantItem,
			IdempotencyKey: reqID,
			Operator:       cmd.Operator,
			Reason:         strings.TrimSpace(req.Reason),
			TemplateID:     req.TemplateID,
			Count:          req.Count,
		})
		if err != nil {
			return errReply(500, err.Error())
		}
		return okReply(map[string]any{
			"characterId": req.CharacterID,
			"templateId":  req.TemplateID,
			"count":       req.Count,
			"delivered":   AdminDeliveryOfflineInbox,
			"opId":        rec.ID,
			"idempotent":  !created,
		})
	}
	return h.routePlayerOp(ctx, charID, cmd)
}

func (h *AdminHandler) handleRevokeItem(ctx context.Context, cmd *pbi.AdminCommand) *pbi.AdminReply {
	var req struct {
		CharacterID int64 `json:"characterId"`
	}
	if err := json.Unmarshal(cmd.Payload, &req); err != nil || req.CharacterID <= 0 {
		return errReply(400, "valid characterId required")
	}
	return h.routePlayerOp(ctx, identity.CharacterID(req.CharacterID), cmd)
}

func (h *AdminHandler) handleAdjustGold(ctx context.Context, cmd *pbi.AdminCommand) *pbi.AdminReply {
	var req struct {
		CharacterID int64  `json:"characterId"`
		Delta       int64  `json:"delta"`
		Reason      string `json:"reason"`
	}
	if err := json.Unmarshal(cmd.Payload, &req); err != nil || req.CharacterID <= 0 || req.Delta == 0 {
		return errReply(400, "characterId and non-zero delta required")
	}
	charID := identity.CharacterID(req.CharacterID)
	// Positive offline gold rewards queue into offline_inbox without activating PlayerActor;
	// negative forced deductions still route through PlayerActor (ephemeral admin load + immediate reclaim)
	// so balance checks and confiscation take effect immediately.
	if req.Delta > 0 && !h.isCharOnline(charID) && h.offlineInbox != nil {
		if h.charStore != nil {
			if _, err := h.charStore.FindByID(ctx, charID); err != nil {
				if errors.Is(err, mongo.ErrNoDocuments) {
					return errReply(404, "character not found")
				}
				return errReply(503, err.Error())
			}
		}
		reqID := strings.TrimSpace(cmd.RequestId)
		if reqID == "" {
			reqID = fmt.Sprintf("gm_gold_%d_%d", req.CharacterID, time.Now().UnixNano())
		}
		rec, created, err := h.offlineInbox.Enqueue(ctx, &OfflineOpRecord{
			CharID:         req.CharacterID,
			OpType:         OfflineOpAdjustGold,
			IdempotencyKey: reqID,
			Operator:       cmd.Operator,
			Reason:         strings.TrimSpace(req.Reason),
			Delta:          req.Delta,
		})
		if err != nil {
			return errReply(500, err.Error())
		}
		return okReply(map[string]any{
			"characterId": req.CharacterID,
			"delta":       req.Delta,
			"delivered":   AdminDeliveryOfflineInbox,
			"opId":        rec.ID,
			"idempotent":  !created,
		})
	}
	return h.routePlayerOp(ctx, charID, cmd)
}

func (h *AdminHandler) handleSendMail(ctx context.Context, reqID string, raw []byte) *pbi.AdminReply {
	var req struct {
		ToCharacterID uint64               `json:"toCharacterId"`
		Title         string               `json:"title"`
		Content       string               `json:"content"`
		Gold          int64                `json:"gold"`
		Items         []MailAttachmentItem `json:"items"`
		TTLDays       int                  `json:"ttlDays"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.ToCharacterID == 0 || strings.TrimSpace(req.Title) == "" {
		return errReply(400, "toCharacterId and title required")
	}
	if h.gameplay == nil {
		return errReply(503, "gameplay hub unavailable")
	}
	rec := &MailRecord{
		ToUID:          req.ToCharacterID,
		Title:          strings.TrimSpace(req.Title),
		Content:        req.Content,
		Gold:           req.Gold,
		Items:          req.Items,
		IdempotencyKey: reqID,
	}
	if req.TTLDays > 0 {
		rec.ExpireAt = time.Now().UTC().Add(time.Duration(req.TTLDays) * 24 * time.Hour)
	}
	sent, err := h.gameplay.Mail().SendSystemMail(ctx, rec)
	if err != nil {
		return errReply(400, err.Error())
	}
	return okReply(map[string]any{"mailId": sent.ID, "toCharacterId": sent.ToUID})
}

func (h *AdminHandler) handleSendGlobalMail(ctx context.Context, raw []byte) *pbi.AdminReply {
	var req struct {
		ServerID string               `json:"serverId"`
		Title    string               `json:"title"`
		Content  string               `json:"content"`
		Gold     int64                `json:"gold"`
		Items    []MailAttachmentItem `json:"items"`
		TTLDays  int                  `json:"ttlDays"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || strings.TrimSpace(req.Title) == "" {
		return errReply(400, "title required")
	}
	if h.gameplay == nil {
		return errReply(503, "gameplay hub unavailable")
	}
	gm := &GlobalMailRecord{
		ServerID: strings.TrimSpace(req.ServerID),
		Title:    strings.TrimSpace(req.Title),
		Content:  req.Content,
		Gold:     req.Gold,
		Items:    req.Items,
	}
	if req.TTLDays > 0 {
		gm.ExpireAt = time.Now().UTC().Add(time.Duration(req.TTLDays) * 24 * time.Hour)
	}
	created, err := h.gameplay.Mail().PublishGlobalMail(ctx, gm)
	if err != nil {
		return errReply(400, err.Error())
	}
	return okReply(map[string]any{"globalMailId": created.GlobalID, "serverId": created.ServerID})
}

func (h *AdminHandler) handleDeleteMail(ctx context.Context, raw []byte) *pbi.AdminReply {
	var req struct {
		CharacterID uint64 `json:"characterId"`
		MailID      uint64 `json:"mailId"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.CharacterID == 0 || req.MailID == 0 {
		return errReply(400, "characterId and mailId required")
	}
	if h.gameplay == nil {
		return errReply(503, "gameplay hub unavailable")
	}
	if err := h.gameplay.Mail().DeleteMail(ctx, req.CharacterID, req.MailID); err != nil {
		return errReply(400, err.Error())
	}
	return okReply(map[string]any{"deleted": true, "mailId": req.MailID})
}

func (h *AdminHandler) buildTransferSaga() (*TransferSaga, error) {
	if h.transferStore == nil {
		return nil, errors.New("transfer store unavailable")
	}
	var mailSvc *MailService
	if h.gameplay != nil {
		mailSvc = h.gameplay.Mail()
	}
	return NewTransferSaga(TransferDeps{
		CharStore: h.charStore,
		Store:     h.transferStore,
		Mail:      mailSvc,
		KickAccount: func(ctx context.Context, accID identity.AccountID, reason string) error {
			if h.evictAccount != nil {
				_, _, _ = h.evictAccount(ctx, accID, reason)
			}
			if h.online != nil {
				_, _ = h.online.ForceEvict(accID)
			}
			if h.kick != nil {
				h.kick(accID, reason)
			}
			return nil
		},
		FlushPlayer: func(ctx context.Context, charID identity.CharacterID, reason string) error {
			if h.flushPlayer != nil {
				h.flushPlayer(ctx, charID, reason)
			}
			return nil
		},
		LeaveWorld: func(_ context.Context, _ string, charID identity.CharacterID) error {
			if h.leave != nil {
				h.leave(charID, 0)
			}
			return nil
		},
	})
}

func (h *AdminHandler) handleTransferCharacter(ctx context.Context, cmd *pbi.AdminCommand) *pbi.AdminReply {
	var req struct {
		CharacterID    int64  `json:"characterId"`
		TargetServerID string `json:"targetServerId"`
		Mode           string `json:"mode"`
		Reason         string `json:"reason"`
	}
	if err := json.Unmarshal(cmd.Payload, &req); err != nil || req.CharacterID <= 0 || strings.TrimSpace(req.TargetServerID) == "" {
		return errReply(400, "characterId and targetServerId required")
	}
	saga, err := h.buildTransferSaga()
	if err != nil {
		return errReply(503, err.Error())
	}
	mode := TransferMode(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = TransferModeSoftMerge
	}
	rec, err := saga.Execute(ctx, TransferRequest{
		TransferID:  cmd.RequestId,
		CharacterID: identity.CharacterID(req.CharacterID),
		ToServerID:  req.TargetServerID,
		Mode:        mode,
		Operator:    cmd.Operator,
		Reason:      req.Reason,
	})
	if err != nil {
		return errReply(409, err.Error())
	}
	return okReply(rec)
}

func (h *AdminHandler) handleSoftMergeServer(ctx context.Context, cmd *pbi.AdminCommand) *pbi.AdminReply {
	var req BatchMergeRequest
	if err := json.Unmarshal(cmd.Payload, &req); err != nil || strings.TrimSpace(req.SourceServerID) == "" || strings.TrimSpace(req.TargetServerID) == "" {
		return errReply(400, "sourceServerId and targetServerId required")
	}
	saga, err := h.buildTransferSaga()
	if err != nil {
		return errReply(503, err.Error())
	}
	req.Operator = cmd.Operator
	report, err := saga.BatchSoftMerge(ctx, req)
	if err != nil {
		return errReply(500, err.Error())
	}
	return okReply(report)
}

