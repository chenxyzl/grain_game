package internal

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// AdminHandler executes GM (player/character/item/mail) and Ops (kick/broadcast/online summary)
// operations against Game's authoritative stores and services.
// Single-character operations are routed through execPlayerOp (in production, via Grain RPC to
// the owning PlayerActor) so no external actor mutates character state directly.
type AdminHandler struct {
	charStore    CharacterStore
	online       *OnlineSessionManager
	gameplay     *GameplayHub
	kick         func(accountID identity.AccountID, reason string)
	leave        func(charID identity.CharacterID, connGen int64)
	broadcast    func(rpcID ret.Rpc_Id, data []byte)
	execPlayerOp func(ctx context.Context, charID identity.CharacterID, op *pbi.PlayerAdminOp) *pbi.AdminReply
	flushPlayer  func(ctx context.Context, charID identity.CharacterID, reason string)
	evictAccount func(ctx context.Context, accountID identity.AccountID, reason string) (identity.CharacterID, int64, bool)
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
		return h.handleGetCharacter(ctx, cmd)
	case "delete_character":
		return h.handleDeleteCharacter(ctx, cmd)
	case "grant_item":
		return h.handleGrantItem(ctx, cmd)
	case "revoke_item":
		return h.handleRevokeItem(ctx, cmd)
	case "adjust_gold":
		return h.handleAdjustGold(ctx, cmd)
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
		return h.handleKickAccount(ctx, cmd.Payload)
	case "kick_all":
		return h.handleKickAll(ctx, cmd.Payload)
	case "broadcast_notice":
		return h.handleBroadcastNotice(cmd.Payload)
	default:
		return errReply(404, "unknown admin action: "+cmd.Action)
	}
}

func (h *AdminHandler) routePlayerOp(ctx context.Context, charID identity.CharacterID, cmd *pbi.AdminCommand) *pbi.AdminReply {
	op := &pbi.PlayerAdminOp{
		CharacterId: int64(charID),
		Action:      cmd.Action,
		Operator:    cmd.Operator,
		RequestId:   cmd.RequestId,
		Payload:     cmd.Payload,
	}
	if h.execPlayerOp != nil {
		return h.execPlayerOp(ctx, charID, op)
	}
	// Standalone fallback for unit tests without a running Grain system:
	// instantiates a standard Player with all IPlayerModule implementations bound to CharacterCache.
	svc := &Services{
		charStore: h.charStore,
		gameplay:  h.gameplay,
	}
	p := NewPlayer()
	cache := NewCharacterCache(h.charStore, 0, charID)
	ensureLoaded := func(lCtx context.Context, _ identity.AccountID, _ identity.CharacterID, allowDeleted bool) (*model.Character, bool, error) {
		var (
			c   *model.Character
			err error
		)
		if allowDeleted {
			c, err = cache.LoadAllowDeleted(lCtx)
		} else {
			c, err = cache.Load(lCtx)
		}
		if err != nil {
			return nil, false, err
		}
		firstInit := p.BindCharacter(cache)
		return c, firstInit, nil
	}
	rep := svc.execPlayerAdminOp(ctx, p, ensureLoaded, op)
	if op.Action == "get_character" && rep != nil && rep.Code == 0 && h.online != nil {
		var m map[string]any
		if json.Unmarshal(rep.Payload, &m) == nil {
			for _, st := range h.online.ListActive() {
				if st.CharacterID == charID {
					m["online"] = true
					m["connGen"] = st.ConnGen
					m["sessionId"] = string(st.SessionID)
					return okReply(m)
				}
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
			Gold:        c.GetGold(),
			Deleted:     c.GetDeleted(),
		})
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
	return h.routePlayerOp(ctx, identity.CharacterID(req.CharacterID), cmd)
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
	}
	if err := json.Unmarshal(cmd.Payload, &req); err != nil || req.CharacterID <= 0 || req.TemplateID == 0 || req.Count <= 0 {
		return errReply(400, "characterId, templateId, and positive count required")
	}
	return h.routePlayerOp(ctx, identity.CharacterID(req.CharacterID), cmd)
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
		CharacterID int64 `json:"characterId"`
		Delta       int64 `json:"delta"`
	}
	if err := json.Unmarshal(cmd.Payload, &req); err != nil || req.CharacterID <= 0 || req.Delta == 0 {
		return errReply(400, "characterId and non-zero delta required")
	}
	return h.routePlayerOp(ctx, identity.CharacterID(req.CharacterID), cmd)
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
			h.flushPlayer(ctx, evictedChar, "gm_kick")
		}
		if h.leave != nil && evictedChar > 0 {
			h.leave(evictedChar, evictedGen)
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
				h.flushPlayer(ctx, st.CharacterID, "kick_all")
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

type gameAdminActor struct {
	grain.BaseActor
	services *Services
	online   *OnlineSessionManager
}

func (s *Services) NewAdminActor() grain.Actor {
	return &gameAdminActor{services: s}
}

func (a *gameAdminActor) Started() {
	a.online = NewOnlineSessionManager(OnlineOptions{})
}
func (*gameAdminActor) PreStop() {}

func (a *gameAdminActor) Receive(ctx grain.Context) {
	if upd, ok := ctx.Message().(*pbi.OnlinePresenceUpdate); ok {
		accID := identity.AccountID(upd.AccountId)
		if upd.Offline {
			a.online.ForceEvict(accID)
		} else {
			a.online.UpsertPresence(AccountOnlineState{
				AccountID:   accID,
				CharacterID: identity.CharacterID(upd.CharacterId),
				SessionID:   identity.SessionID(upd.SessionId),
				ConnGen:     upd.ConnGen,
				LeaseUntil:  time.Unix(upd.LeaseUntilUnix, 0).UTC(),
			})
		}
		return
	}
	cmd, ok := ctx.Message().(*pbi.AdminCommand)
	if !ok {
		return
	}
	h := NewAdminHandler(a.services.charStore, a.online, a.services.gameplay)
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
	h.execPlayerOp = func(opCtx context.Context, charID identity.CharacterID, op *pbi.PlayerAdminOp) *pbi.AdminReply {
		sys := a.System()
		if sys == nil {
			return errReply(503, "grain system unavailable")
		}
		ref, err := sys.ClusterRef(common.PlayerKind, FormalActorName(charID))
		if err != nil {
			return errReply(503, err.Error())
		}
		rep, err := a.AskContext[*pbi.AdminReply](opCtx, ref, op)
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
