package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// AdminHandler executes GM (player/character/item/mail) and Ops (kick/broadcast/online summary)
// operations against Game's authoritative stores and services.
type AdminHandler struct {
	charStore CharacterStore
	online    *OnlineSessionManager
	gameplay  *GameplayHub
	kick      func(accountID identity.AccountID, reason string)
	leave     func(charID identity.CharacterID, connGen int64)
	broadcast func(rpcID ret.Rpc_Id, data []byte)
}

func NewAdminHandler(charStore CharacterStore, online *OnlineSessionManager, gameplay *GameplayHub) *AdminHandler {
	return &AdminHandler{
		charStore: charStore,
		online:    online,
		gameplay:  gameplay,
	}
}

func okReply(v any) *pbi.AdminReply {
	raw, err := json.Marshal(v)
	if err != nil {
		return &pbi.AdminReply{Code: 500, Msg: err.Error()}
	}
	return &pbi.AdminReply{Code: 0, Payload: raw}
}

func errReply(code int32, msg string) *pbi.AdminReply {
	return &pbi.AdminReply{Code: code, Msg: msg}
}

// Handle dispatches a single AdminCommand and returns an AdminReply.
func (h *AdminHandler) Handle(ctx context.Context, cmd *pbi.AdminCommand) *pbi.AdminReply {
	if cmd == nil || strings.TrimSpace(cmd.Action) == "" {
		return errReply(400, "action required")
	}
	switch cmd.Action {
	case "list_characters":
		return h.handleListCharacters(ctx, cmd.Payload)
	case "get_character":
		return h.handleGetCharacter(ctx, cmd.Payload)
	case "delete_character":
		return h.handleDeleteCharacter(ctx, cmd.Payload)
	case "grant_item":
		return h.handleGrantItem(ctx, cmd.RequestId, cmd.Payload)
	case "revoke_item":
		return h.handleRevokeItem(ctx, cmd.Payload)
	case "adjust_gold":
		return h.handleAdjustGold(ctx, cmd.RequestId, cmd.Payload)
	case "send_mail":
		return h.handleSendMail(ctx, cmd.RequestId, cmd.Payload)
	case "send_global_mail":
		return h.handleSendGlobalMail(ctx, cmd.RequestId, cmd.Payload)
	case "list_mails":
		return h.handleListMails(ctx, cmd.Payload)
	case "delete_mail":
		return h.handleDeleteMail(ctx, cmd.Payload)
	case "online_summary":
		return h.handleOnlineSummary()
	case "kick_account":
		return h.handleKickAccount(cmd.Payload)
	case "kick_all":
		return h.handleKickAll(cmd.Payload)
	case "broadcast_notice":
		return h.handleBroadcastNotice(cmd.Payload)
	default:
		return errReply(404, "unknown admin action: "+cmd.Action)
	}
}

func (h *AdminHandler) handleListCharacters(ctx context.Context, raw []byte) *pbi.AdminReply {
	var req struct {
		AccountID int64  `json:"accountId"`
		ServerID  string `json:"serverId"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.AccountID <= 0 {
		return errReply(400, "valid accountId required")
	}
	chars, err := h.charStore.ListByAccount(ctx, identity.AccountID(req.AccountID), req.ServerID)
	if err != nil {
		return errReply(503, err.Error())
	}
	type charView struct {
		CharacterID int64  `json:"characterId"`
		AccountID   int64  `json:"accountId"`
		Name        string `json:"name"`
		ServerID    string `json:"serverId"`
		MapID       string `json:"mapId"`
		SceneID     string `json:"sceneId"`
		PosX        int32  `json:"posX"`
		PosY        int32  `json:"posY"`
		SaveVersion int64  `json:"saveVersion"`
		Gold        int64  `json:"gold"`
		Deleted     bool   `json:"deleted"`
	}
	out := make([]charView, 0, len(chars))
	for _, c := range chars {
		gold := c.GetGold()
		if h.gameplay != nil {
			rt := h.gameplay.Runtime(identity.CharacterID(c.GetId()), c.GetName())
			gold = rt.Wallet.Balance(CurrencyGold)
		}
		out = append(out, charView{
			CharacterID: c.GetId(),
			AccountID:   c.GetOwner(),
			Name:        c.GetName(),
			ServerID:    c.GetServerId(),
			MapID:       c.GetMapId(),
			SceneID:     c.GetSceneId(),
			PosX:        c.GetPosX(),
			PosY:        c.GetPosY(),
			SaveVersion: c.GetSaveVersion(),
			Gold:        gold,
			Deleted:     c.GetDeleted(),
		})
	}
	return okReply(map[string]any{"characters": out})
}

func inventoryView(inv *InventoryState) InventorySnapshot {
	bag, eq := inv.ListBagAndEquipped()
	return InventorySnapshot{Bag: bag, Equipped: eq}
}

func (h *AdminHandler) handleGetCharacter(ctx context.Context, raw []byte) *pbi.AdminReply {
	var req struct {
		CharacterID int64 `json:"characterId"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.CharacterID <= 0 {
		return errReply(400, "valid characterId required")
	}
	charID := identity.CharacterID(req.CharacterID)
	c, err := h.charStore.FindByID(ctx, charID)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return errReply(404, "character not found")
		}
		return errReply(503, err.Error())
	}
	res := map[string]any{
		"characterId": c.GetId(),
		"accountId":   c.GetOwner(),
		"name":        c.GetName(),
		"serverId":    c.GetServerId(),
		"mapId":       c.GetMapId(),
		"sceneId":     c.GetSceneId(),
		"posX":        c.GetPosX(),
		"posY":        c.GetPosY(),
		"saveVersion": c.GetSaveVersion(),
		"deleted":     c.GetDeleted(),
		"deletedAt":   c.GetDeletedAt(),
	}
	if h.online != nil {
		isOnline := false
		for _, st := range h.online.ListActive() {
			if st.CharacterID == charID {
				isOnline = true
				res["connGen"] = st.ConnGen
				res["sessionId"] = string(st.SessionID)
				break
			}
		}
		res["online"] = isOnline
	}
	if h.gameplay != nil {
		rt := h.gameplay.Runtime(charID, c.GetName())
		res["gold"] = rt.Wallet.Balance(CurrencyGold)
		res["gems"] = rt.Wallet.Balance(CurrencyGems)
		res["inventory"] = inventoryView(rt.Inventory)
		if list, mErr := h.gameplay.Mail().ListHeaders(ctx, uint64(charID), 0, 1, time.Time{}, c.GetServerId()); mErr == nil {
			res["mailUnread"] = list.UnreadCount
			res["mailUnclaimed"] = list.UnclaimedCount
			res["mailTotal"] = list.Total
		}
	}
	return okReply(res)
}

func (h *AdminHandler) handleDeleteCharacter(ctx context.Context, raw []byte) *pbi.AdminReply {
	var req struct {
		CharacterID int64  `json:"characterId"`
		Reason      string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.CharacterID <= 0 {
		return errReply(400, "valid characterId required")
	}
	charID := identity.CharacterID(req.CharacterID)
	c, err := h.charStore.SoftDelete(ctx, charID, time.Now().UTC())
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return errReply(404, "character not found")
		}
		return errReply(503, err.Error())
	}
	owner := identity.AccountID(c.GetOwner())
	var connGen int64
	if h.online != nil {
		if st, ok := h.online.ForceEvict(owner); ok {
			connGen = st.ConnGen
		}
	}
	if h.leave != nil {
		h.leave(charID, connGen)
	}
	if h.kick != nil {
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			reason = "character_deleted"
		}
		h.kick(owner, reason)
	}
	return okReply(map[string]any{
		"characterId": c.GetId(),
		"accountId":   c.GetOwner(),
		"deleted":     true,
		"deletedAt":   c.GetDeletedAt(),
	})
}

func (h *AdminHandler) handleGrantItem(ctx context.Context, reqID string, raw []byte) *pbi.AdminReply {
	var req struct {
		CharacterID int64  `json:"characterId"`
		TemplateID  uint64 `json:"templateId"`
		Count       int32  `json:"count"`
		Reason      string `json:"reason"`
		ViaMail     bool   `json:"viaMail"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.CharacterID <= 0 || req.TemplateID == 0 || req.Count <= 0 {
		return errReply(400, "characterId, templateId, and positive count required")
	}
	if h.gameplay == nil {
		return errReply(503, "gameplay hub unavailable")
	}
	charID := identity.CharacterID(req.CharacterID)
	rt := h.gameplay.Runtime(charID, "")
	if reqID == "" {
		reqID = fmt.Sprintf("gm_grant_%d_%d_%d", req.CharacterID, req.TemplateID, time.Now().UnixNano())
	}
	delivered := "bag"
	if !req.ViaMail {
		err := rt.Inventory.AddItem(BagItem{
			UID:        reqID,
			TemplateID: req.TemplateID,
			Count:      req.Count,
		})
		if err != nil {
			if errors.Is(err, ErrBagFull) {
				req.ViaMail = true
			} else {
				return errReply(400, err.Error())
			}
		}
	}
	if req.ViaMail {
		delivered = "mail"
		title := "GM Item Grant"
		content := strings.TrimSpace(req.Reason)
		if content == "" {
			content = "Items granted by Game Master."
		}
		if _, err := h.gameplay.Mail().SendSystemMail(ctx, &MailRecord{
			ToUID:          uint64(charID),
			Title:          title,
			Content:        content,
			Items:          []MailAttachmentItem{{TemplateID: req.TemplateID, Count: req.Count}},
			IdempotencyKey: reqID,
		}); err != nil {
			return errReply(500, err.Error())
		}
	}
	return okReply(map[string]any{
		"characterId": req.CharacterID,
		"templateId":  req.TemplateID,
		"count":       req.Count,
		"delivered":   delivered,
		"inventory":   inventoryView(rt.Inventory),
	})
}

func (h *AdminHandler) handleRevokeItem(_ context.Context, raw []byte) *pbi.AdminReply {
	var req struct {
		CharacterID int64  `json:"characterId"`
		ItemUID     string `json:"itemUid"`
		TemplateID  uint64 `json:"templateId"`
		Count       int32  `json:"count"`
		Reason      string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.CharacterID <= 0 {
		return errReply(400, "valid characterId required")
	}
	if h.gameplay == nil {
		return errReply(503, "gameplay hub unavailable")
	}
	rt := h.gameplay.Runtime(identity.CharacterID(req.CharacterID), "")
	removed, err := rt.Inventory.RemoveItem(strings.TrimSpace(req.ItemUID), req.TemplateID, req.Count)
	if err != nil {
		return errReply(404, err.Error())
	}
	return okReply(map[string]any{
		"characterId": req.CharacterID,
		"removed":     removed,
		"inventory":   inventoryView(rt.Inventory),
	})
}

func (h *AdminHandler) handleAdjustGold(_ context.Context, reqID string, raw []byte) *pbi.AdminReply {
	var req struct {
		CharacterID int64  `json:"characterId"`
		Delta       int64  `json:"delta"`
		Reason      string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.CharacterID <= 0 || req.Delta == 0 {
		return errReply(400, "characterId and non-zero delta required")
	}
	if h.gameplay == nil {
		return errReply(503, "gameplay hub unavailable")
	}
	rt := h.gameplay.Runtime(identity.CharacterID(req.CharacterID), "")
	if reqID == "" {
		reqID = fmt.Sprintf("gm_gold_%d_%d", req.CharacterID, time.Now().UnixNano())
	}
	var (
		bal int64
		err error
	)
	if req.Delta > 0 {
		bal, err = rt.Wallet.Credit(reqID, CurrencyGold, req.Delta)
	} else {
		bal, err = rt.Wallet.Debit(reqID, CurrencyGold, -req.Delta)
	}
	if err != nil {
		return errReply(400, err.Error())
	}
	return okReply(map[string]any{
		"characterId": req.CharacterID,
		"delta":       req.Delta,
		"balance":     bal,
	})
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

func (h *AdminHandler) handleSendGlobalMail(ctx context.Context, reqID string, raw []byte) *pbi.AdminReply {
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

func (h *AdminHandler) handleListMails(ctx context.Context, raw []byte) *pbi.AdminReply {
	var req struct {
		CharacterID uint64 `json:"characterId"`
		ServerID    string `json:"serverId"`
		Limit       int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.CharacterID == 0 {
		return errReply(400, "characterId required")
	}
	if h.gameplay == nil {
		return errReply(503, "gameplay hub unavailable")
	}
	if req.Limit <= 0 {
		req.Limit = 50
	}
	list, err := h.gameplay.Mail().ListHeaders(ctx, req.CharacterID, 0, req.Limit, time.Time{}, req.ServerID)
	if err != nil {
		return errReply(500, err.Error())
	}
	return okReply(map[string]any{
		"unread":    list.UnreadCount,
		"unclaimed": list.UnclaimedCount,
		"total":     list.Total,
		"headers":   list.Headers,
	})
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

func (h *AdminHandler) handleOnlineSummary() *pbi.AdminReply {
	if h.online == nil {
		return okReply(map[string]any{"onlineCount": 0, "sessions": []any{}})
	}
	active := h.online.ListActive()
	sort.Slice(active, func(i, j int) bool { return active[i].AccountID < active[j].AccountID })
	return okReply(map[string]any{
		"onlineCount": len(active),
		"sessions":    active,
	})
}

func (h *AdminHandler) handleKickAccount(raw []byte) *pbi.AdminReply {
	var req struct {
		AccountID int64  `json:"accountId"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.AccountID <= 0 {
		return errReply(400, "valid accountId required")
	}
	accID := identity.AccountID(req.AccountID)
	if h.online != nil {
		if st, ok := h.online.ForceEvict(accID); ok && h.leave != nil {
			h.leave(st.CharacterID, st.ConnGen)
		}
	}
	if h.kick != nil {
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			reason = "gm_kick"
		}
		h.kick(accID, reason)
	}
	return okReply(map[string]any{"kicked": true, "accountId": req.AccountID})
}

func (h *AdminHandler) handleKickAll(raw []byte) *pbi.AdminReply {
	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(raw, &req)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "maintenance"
	}
	var evicted int
	if h.online != nil {
		all := h.online.ForceEvictAll()
		evicted = len(all)
		if h.leave != nil {
			for _, st := range all {
				h.leave(st.CharacterID, st.ConnGen)
			}
		}
	}
	if h.kick != nil {
		// accountId == 0 tells every Gate to close all formal connections.
		h.kick(0, reason)
	}
	return okReply(map[string]any{"evicted": evicted, "reason": reason})
}

func (h *AdminHandler) handleBroadcastNotice(raw []byte) *pbi.AdminReply {
	var req struct {
		Channel string `json:"channel"`
		Sender  string `json:"sender"`
		Text    string `json:"text"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || strings.TrimSpace(req.Text) == "" {
		return errReply(400, "text required")
	}
	if req.Channel == "" {
		req.Channel = "system"
	}
	if req.Sender == "" {
		req.Sender = "SYSTEM"
	}
	pushRaw, err := proto.Marshal(&ret.ChatPush{
		Channel:    req.Channel,
		FromId:     0,
		Text:       strings.TrimSpace(req.Text),
		SentAtUnix: time.Now().UTC().Unix(),
	})
	if err != nil {
		return errReply(500, err.Error())
	}
	if h.broadcast != nil {
		h.broadcast(ret.Rpc_ChatPush, pushRaw)
	}
	return okReply(map[string]any{"broadcasted": true, "text": strings.TrimSpace(req.Text)})
}

type gameAdminActor struct {
	grain.BaseActor
	services *Services
}

func (s *Services) NewAdminActor() grain.Actor {
	return &gameAdminActor{services: s}
}

func (*gameAdminActor) Started() {}
func (*gameAdminActor) PreStop() {}

func (a *gameAdminActor) Receive(ctx grain.Context) {
	cmd, ok := ctx.Message().(*pbi.AdminCommand)
	if !ok {
		return
	}
	h := NewAdminHandler(a.services.charStore, a.services.online, a.services.gameplay)
	h.kick = func(accountID identity.AccountID, reason string) {
		if sys := a.System(); sys != nil {
			sys.PublishGlobal(&pbi.SessionKick{
				AccountId:  int64(accountID),
				NewConnGen: 0, // <=0 forces eviction regardless of connGen
				Reason:     reason,
			})
		}
	}
	h.leave = func(charID identity.CharacterID, connGen int64) {
		if sys := a.System(); sys != nil && charID > 0 {
			if ref, err := sys.ClusterRef(common.AvatarKind, FormalActorName(charID)); err == nil {
				ref.Tell(&pbi.SceneLeave{Uid: uint64(charID), ConnGen: connGen})
			}
		}
	}
	h.broadcast = func(rpcID ret.Rpc_Id, data []byte) {
		if sys := a.System(); sys != nil {
			sys.PublishGlobal(&pbi.DirectPush{
				RecipientCharId: 0, // 0 = broadcast to all connected formal characters
				RpcId:           int32(rpcID),
				Data:            data,
			})
		}
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx.Reply(h.Handle(reqCtx, cmd))
}
