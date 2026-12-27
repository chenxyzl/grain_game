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
