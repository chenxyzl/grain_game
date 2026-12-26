package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	AdminActionListCharacters  = "list_characters"
	AdminActionGetCharacter    = "get_character"
	AdminActionDeleteCharacter = "delete_character"
	AdminActionGrantItem       = "grant_item"
	AdminActionRevokeItem      = "revoke_item"
	AdminActionAdjustGold      = "adjust_gold"
	AdminActionSendMail        = "send_mail"
	AdminActionSendGlobalMail  = "send_global_mail"
	AdminActionListMails       = "list_mails"
	AdminActionDeleteMail      = "delete_mail"
	AdminActionOnlineSummary   = "online_summary"
	AdminActionKickAccount     = "kick_account"
	AdminActionKickAll           = "kick_all"
	AdminActionBroadcastNotice   = "broadcast_notice"
	AdminActionTransferCharacter  = "transfer_character"
	AdminActionSoftMergeServer    = "soft_merge_server"
	AdminActionEvictDiscardMemory = "evict_discard_memory"

	AdminDeliveryBag          = "bag"
	AdminDeliveryMail         = "mail"
	AdminDeliveryOfflineInbox = "offline_inbox"
	AdminDeliveryIdempotent   = "idempotent"
)

// AdminHandler 承载 Game 侧 GM 与 Ops 管理命令（查档/注销/发回收道具/改金币/邮件/踢人/全服公告）。
// 严格遵守单写者与离线零激活原则：
// - 在线单角色读写经 execPlayerOp 路由至目标 PlayerActor 串行执行；
// - 离线只读查档直接经只读 getter 读取 CharacterStore（禁止调用任何 setter）；
// - 离线正向发奖/加金币/邮件发道具直接落盘 mail 或 offline_inbox，不拉起离线 PlayerActor；
// - 离线强制扣除/回收/删角经轻量 PlayerAdminOp 串行处理并立即回收 Actor 内存。
type AdminHandler struct {
	charStore     CharacterStore
	online        *OnlineSessionManager
	gameplay      *GameplayHub
	offlineInbox  *OfflineInboxService
	transferStore TransferStore
	kick          func(accountID identity.AccountID, reason string)
	leave        func(charID identity.CharacterID, connGen int64)
	broadcast    func(rpcID ret.Rpc_Id, data []byte)
	execPlayerOp func(ctx context.Context, charID identity.CharacterID, op *pbi.PlayerAdminOp) *pbi.AdminReply
	flushPlayer  func(ctx context.Context, charID identity.CharacterID, reason string)
	evictAccount func(ctx context.Context, accountID identity.AccountID, reason string) (identity.CharacterID, int64, bool)
}

func NewAdminHandler(charStore CharacterStore, online *OnlineSessionManager, gameplay *GameplayHub, offlineInbox *OfflineInboxService) *AdminHandler {
	return &AdminHandler{
		charStore:    charStore,
		online:       online,
		gameplay:     gameplay,
		offlineInbox: offlineInbox,
	}
}

func (h *AdminHandler) isCharOnline(charID identity.CharacterID) bool {
	return h.online != nil && h.online.IsCharacterOnline(charID)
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
	case AdminActionListCharacters:
		return h.handleListCharacters(ctx, cmd.Payload)
	case AdminActionGetCharacter:
		return h.handleGetCharacter(ctx, cmd)
	case AdminActionDeleteCharacter:
		return h.handleDeleteCharacter(ctx, cmd)
	case AdminActionEvictDiscardMemory:
		return h.handleEvictDiscardMemory(ctx, cmd)
	case AdminActionGrantItem:
		return h.handleGrantItem(ctx, cmd)
	case AdminActionRevokeItem:
		return h.handleRevokeItem(ctx, cmd)
	case AdminActionAdjustGold:
		return h.handleAdjustGold(ctx, cmd)
	case AdminActionSendMail:
		return h.handleSendMail(ctx, cmd.RequestId, cmd.Payload)
	case AdminActionSendGlobalMail:
		return h.handleSendGlobalMail(ctx, cmd.Payload)
	case AdminActionListMails:
		return h.handleListMails(ctx, cmd.Payload)
	case AdminActionDeleteMail:
		return h.handleDeleteMail(ctx, cmd.Payload)
	case AdminActionOnlineSummary:
		return h.handleOnlineSummary()
	case AdminActionKickAccount:
		return h.handleKickAccount(ctx, cmd.Payload)
	case AdminActionKickAll:
		return h.handleKickAll(ctx, cmd.Payload)
	case AdminActionBroadcastNotice:
		return h.handleBroadcastNotice(cmd.Payload)
	case AdminActionTransferCharacter:
		return h.handleTransferCharacter(ctx, cmd)
	case AdminActionSoftMergeServer:
		return h.handleSoftMergeServer(ctx, cmd)
	default:
		return errReply(404, "unknown admin action: "+cmd.Action)
	}
}

func (h *AdminHandler) routePlayerOp(ctx context.Context, charID identity.CharacterID, cmd *pbi.AdminCommand) *pbi.AdminReply {
	if h.execPlayerOp == nil {
		return errReply(503, "player actor router unavailable")
	}
	op := &pbi.PlayerAdminOp{
		CharacterId: int64(charID),
		Action:      cmd.Action,
		Operator:    cmd.Operator,
		RequestId:   cmd.RequestId,
		Payload:     cmd.Payload,
	}
	rep := h.execPlayerOp(ctx, charID, op)
	if op.Action == AdminActionGetCharacter && rep != nil && rep.Code == 0 && h.online != nil {
		var m map[string]any
		if json.Unmarshal(rep.Payload, &m) == nil {
			if st, ok := h.online.FindByCharacter(charID); ok {
				m["online"] = true
				m["connGen"] = st.ConnGen
				m["sessionId"] = string(st.SessionID)
				return okReply(m)
			}
		}
	}
	return rep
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
		view := charView{
			CharacterID: c.GetId(),
			AccountID:   c.GetOwner(),
			ServerID:    c.GetServerId(),
			SaveVersion: c.GetSaveVersion(),
			Deleted:     c.GetDeleted(),
		}
		if b := c.GetBase(); b != nil {
			view.Name = b.GetName()
			view.MapID = b.GetMapId()
			view.SceneID = b.GetSceneId()
			view.PosX = b.GetPosX()
			view.PosY = b.GetPosY()
		}
		if w := c.GetWallet(); w != nil {
			view.Gold = w.GetGold()
		}
		out = append(out, view)
	}
	return okReply(map[string]any{"characters": out})
}

func (h *AdminHandler) handleGetCharacter(ctx context.Context, cmd *pbi.AdminCommand) *pbi.AdminReply {
	var req struct {
		CharacterID int64 `json:"characterId"`
	}
	if err := json.Unmarshal(cmd.Payload, &req); err != nil || req.CharacterID <= 0 {
		return errReply(400, "valid characterId required")
	}
	charID := identity.CharacterID(req.CharacterID)
	if h.isCharOnline(charID) {
		return h.routePlayerOp(ctx, charID, cmd)
	}
	return h.handleGetOfflineCharacter(ctx, charID)
}

// handleGetOfflineCharacter serves read-only snapshots for offline characters directly from
// CharacterStore using getters only (never calling any setter and never waking PlayerActor).
func (h *AdminHandler) handleGetOfflineCharacter(ctx context.Context, charID identity.CharacterID) *pbi.AdminReply {
	if h.charStore == nil {
		return errReply(503, "character store unavailable")
	}
	c, err := h.charStore.FindByID(ctx, charID)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return errReply(404, "character not found")
		}
		return errReply(503, err.Error())
	}
	res := buildOfflineCharacterSnapshot(c)
	if h.gameplay != nil && h.gameplay.Mail() != nil {
		var createdAt time.Time
		if ts := c.GetCreatedAt(); ts > 0 {
			createdAt = time.Unix(ts, 0).UTC()
		}
		if list, mErr := h.gameplay.Mail().ListHeaders(ctx, uint64(charID), 0, 1, createdAt, c.GetServerId()); mErr == nil {
			res["mailUnread"] = list.UnreadCount
			res["mailUnclaimed"] = list.UnclaimedCount
			res["mailTotal"] = list.Total
		}
	}
	if h.offlineInbox != nil {
		if pending, pErr := h.offlineInbox.CountPending(ctx, charID); pErr == nil {
			res["pendingOfflineOps"] = pending
		}
	}
	return okReply(res)
}

func buildOfflineCharacterSnapshot(c *model.Character) map[string]any {
	var (
		name, mapID, sceneID string
		posX, posY           int32
		gold, gems           int64
	)
	if b := c.GetBase(); b != nil {
		name = b.GetName()
		mapID = b.GetMapId()
		sceneID = b.GetSceneId()
		posX = b.GetPosX()
		posY = b.GetPosY()
	}
	if mapID == "" {
		mapID = DefaultMapID
	}
	if sceneID == "" {
		sceneID = DefaultSceneID
	}
	if w := c.GetWallet(); w != nil {
		gold = w.GetGold()
		gems = w.GetGems()
	}
	templates := iface.ActiveItemTemplates()
	defaultCaps := iface.DefaultBagCapacities()
	maxCaps := iface.MaxBagCapacities()

	bagItems := make([]iface.BagItem, 0)
	usedByBag := make(map[iface.BagType]int32, len(iface.AllBagTypes()))
	if bagDoc := c.GetBag(); bagDoc != nil {
		if items := bagDoc.GetItems(); items != nil {
			items.Range(func(_ int64, it *model.CharItem) bool {
				if it == nil {
					return true
				}
				bt := iface.BagType(it.GetBagType())
				if !iface.IsValidBagType(bt) {
					if tpl, ok := templates[it.GetTemplateId()]; ok {
						bt = tpl.ResolvedBagType()
					} else {
						bt = iface.BagMain
					}
				}
				usedByBag[bt]++
				bagItems = append(bagItems, iface.BagItem{
					UID:        identity.ItemUID(it.GetUid()),
					TemplateID: it.GetTemplateId(),
					Count:      it.GetCount(),
					BagType:    bt,
					Bound:      it.GetBound(),
					Locked:     it.GetLocked(),
					ExpireAt:   it.GetExpireAt(),
					ObtainTime: it.GetObtainTime(),
				})
				return true
			})
		}
		sort.Slice(bagItems, func(i, j int) bool { return bagItems[i].UID < bagItems[j].UID })
	}

	containers := make([]iface.BagContainerInfo, 0, len(iface.AllBagTypes()))
	for _, bt := range iface.AllBagTypes() {
		capVal := defaultCaps[bt]
		if bagDoc := c.GetBag(); bagDoc != nil {
			if caps := bagDoc.GetCapacities(); caps != nil {
				if custom := caps.Get(int32(bt)); custom > 0 {
					capVal = custom
				}
			}
		}
		containers = append(containers, iface.BagContainerInfo{
			BagType:     bt,
			Used:        usedByBag[bt],
			Capacity:    capVal,
			MaxCapacity: maxCaps[bt],
		})
	}

	equipped := make(map[iface.EquipSlot]iface.BagItem)
	if eqDoc := c.GetEquip(); eqDoc != nil {
		if slots := eqDoc.GetSlots(); slots != nil {
			slots.Range(func(slot string, it *model.CharItem) bool {
				if it == nil {
					return true
				}
				equipped[iface.EquipSlot(slot)] = iface.BagItem{
					UID:        identity.ItemUID(it.GetUid()),
					TemplateID: it.GetTemplateId(),
					Count:      it.GetCount(),
					BagType:    iface.BagMain,
					Bound:      it.GetBound(),
					Locked:     it.GetLocked(),
					ExpireAt:   it.GetExpireAt(),
					ObtainTime: it.GetObtainTime(),
				}
				return true
			})
		}
	}

	return map[string]any{
		"characterId": c.GetId(),
		"accountId":   c.GetOwner(),
		"name":        name,
		"serverId":    c.GetServerId(),
		"mapId":       mapID,
		"sceneId":     sceneID,
		"posX":        posX,
		"posY":        posY,
		"saveVersion": c.GetSaveVersion(),
		"deleted":     c.GetDeleted(),
		"deletedAt":   c.GetDeletedAt(),
		"gold":        gold,
		"gems":        gems,
		"online":      false,
		"inventory": iface.InventorySnapshot{
			Bag:        bagItems,
			Equipped:   equipped,
			Containers: containers,
		},
	}
}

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
		req.Limit = defaultMailPageLimit
	}
	var createdAt time.Time
	serverID := strings.TrimSpace(req.ServerID)
	if h.charStore != nil {
		if ch, findErr := h.charStore.FindByID(ctx, identity.CharacterID(req.CharacterID)); findErr == nil && ch != nil {
			if ts := ch.GetCreatedAt(); ts > 0 {
				createdAt = time.Unix(ts, 0).UTC()
			}
			if serverID == "" {
				serverID = ch.GetServerId()
			}
		}
	}
	list, err := h.gameplay.Mail().ListHeaders(ctx, req.CharacterID, 0, req.Limit, createdAt, serverID)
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

func (h *AdminHandler) handleKickAccount(ctx context.Context, raw []byte) *pbi.AdminReply {
	var req struct {
		AccountID int64  `json:"accountId"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.AccountID <= 0 {
		return errReply(400, "valid accountId required")
	}
	accID := identity.AccountID(req.AccountID)
	var evictedChar identity.CharacterID
	var evictedGen int64
	var evicted bool
	if h.evictAccount != nil {
		evictedChar, evictedGen, evicted = h.evictAccount(ctx, accID, req.Reason)
	}
	if h.online != nil {
		if st, ok := h.online.ForceEvict(accID); ok && !evicted {
			evictedChar, evictedGen, evicted = st.CharacterID, st.ConnGen, true
		}
	}
	if evicted {
		if h.flushPlayer != nil && evictedChar > 0 {
			h.flushPlayer(ctx, evictedChar, FlushReasonGMKick)
		}
		if h.leave != nil && evictedChar > 0 {
			h.leave(evictedChar, evictedGen)
		}
	}
	if h.kick != nil {
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			reason = FlushReasonGMKick
		}
		h.kick(accID, reason)
	}
	return okReply(map[string]any{"kicked": true, "accountId": req.AccountID})
}

func (h *AdminHandler) handleKickAll(ctx context.Context, raw []byte) *pbi.AdminReply {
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
		for _, st := range all {
			if h.evictAccount != nil {
				_, _, _ = h.evictAccount(ctx, st.AccountID, reason)
			}
			if h.flushPlayer != nil && st.CharacterID > 0 {
				h.flushPlayer(ctx, st.CharacterID, FlushReasonKickAll)
			}
			if h.leave != nil {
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

type gameAdminActor struct {
	grain.BaseActor
	services *Services
	online   *OnlineSessionManager
}

func (s *Services) NewAdminActor() grain.Actor {
	return &gameAdminActor{services: s}
}

func (a *gameAdminActor) Started() error {
	a.online = NewOnlineSessionManager(OnlineOptions{})
	return nil
}

func (a *gameAdminActor) Receive(ctx grain.Context) {
	if upd, ok := ctx.Message().(*pbi.OnlinePresenceUpdate); ok {
		accID := identity.AccountID(upd.AccountId)
		if upd.Offline {
			if evicted, had := a.online.ForceEvict(accID); had && evicted.CharacterID > 0 {
				a.services.MarkCharOffline(evicted.CharacterID)
			}
			if upd.CharacterId > 0 {
				a.services.MarkCharOffline(identity.CharacterID(upd.CharacterId))
			}
		} else {
			charID := identity.CharacterID(upd.CharacterId)
			a.online.UpsertPresence(AccountOnlineState{
				AccountID:   accID,
				CharacterID: charID,
				SessionID:   identity.SessionID(upd.SessionId),
				ConnGen:     upd.ConnGen,
				LeaseUntil:  time.Unix(upd.LeaseUntilUnix, 0).UTC(),
			})
			a.services.MarkCharOnline(charID, upd.LeaseUntilUnix)
		}
		return
	}
	cmd, ok := ctx.Message().(*pbi.AdminCommand)
	if !ok {
		return
	}
	h := NewAdminHandler(a.services.charStore, a.online, a.services.gameplay, a.services.offlineInbox)
	h.transferStore = a.services.transferStore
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
			var worldID string
			if a.services.charStore != nil {
				if ch, err := a.services.charStore.FindByID(context.Background(), charID); err == nil && ch != nil {
					worldID = ch.GetServerId()
				}
			}
			if ref, err := sys.ClusterRef(common.WorldScopedKind(worldID, common.AvatarKind), FormalActorName(charID)); err == nil {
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
	h.execPlayerOp = func(opCtx context.Context, charID identity.CharacterID, op *pbi.PlayerAdminOp) *pbi.AdminReply {
		sys := a.System()
		if sys == nil {
			return errReply(503, "grain system unavailable")
		}
		rep, err := askPlayerWithReactivationRetry[*pbi.AdminReply](opCtx, sys, charID, op)
		if err != nil {
			return errReply(503, err.Error())
		}
		return rep
	}
	h.flushPlayer = func(fCtx context.Context, charID identity.CharacterID, reason string) {
		if sys := a.System(); sys != nil && charID > 0 {
			if ref, err := sys.ClusterRef(common.PlayerKind, FormalActorName(charID)); err == nil {
				_, _ = a.AskContext[*pbi.PlayerFlushReply](fCtx, ref, &pbi.PlayerFlush{
					CharacterId: int64(charID),
					Reason:      reason,
				})
			}
		}
	}
	h.evictAccount = func(eCtx context.Context, accID identity.AccountID, reason string) (identity.CharacterID, int64, bool) {
		if sys := a.System(); sys != nil && accID > 0 {
			if ref, err := sys.ClusterRef(common.AccountKind, strconv.FormatInt(int64(accID), 10)); err == nil {
				if rep, askErr := a.AskContext[*pbi.AccountForceEvictReply](eCtx, ref, &pbi.AccountForceEvict{
					AccountId: int64(accID),
					Reason:    reason,
				}); askErr == nil && rep != nil && rep.Evicted {
					return identity.CharacterID(rep.CharacterId), rep.ConnGen, true
				}
			}
		}
		return 0, 0, false
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx.Reply(h.Handle(reqCtx, cmd))
}
