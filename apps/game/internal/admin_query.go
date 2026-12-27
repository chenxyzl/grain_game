package internal

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/mongo"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
)

// 无状态只读查询方法组（仅读取持久化存储与只读快照，不持有可变状态，可安全下沉至并发只读 Worker 层）。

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

