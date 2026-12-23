package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"go.mongodb.org/mongo-driver/mongo"
	"google.golang.org/protobuf/proto"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func isImmediateFlushRPC(rpcID int32) bool {
	switch ret.Rpc_Id(rpcID) {
	case ret.Rpc_ClaimMail, ret.Rpc_ClaimAllMails, ret.Rpc_SendPlayerMail,
		ret.Rpc_ClaimQuestReward, ret.Rpc_ClaimSeasonReward,
		ret.Rpc_EquipItem, ret.Rpc_UnequipItem:
		return true
	default:
		return false
	}
}

func (s *Services) NewPlayer() grain.Actor {
	p := NewPlayer()
	var syncer *AttrSyncer
	var cache *CharacterCache
	var activeRT *CharacterRuntime
	getSyncer := func(uid uint64) *AttrSyncer {
		if syncer == nil {
			syncer = NewAttrSyncer(uid, DefaultAttrProfile())
		}
		return syncer
	}
	ensureLoaded := func(ctx context.Context, owner identity.AccountID, charID identity.CharacterID, allowDeleted bool) (*model.Character, *CharacterRuntime, bool, error) {
		if cache == nil {
			cache = NewCharacterCache(s.charStore, owner, charID)
		}
		var (
			c   *model.Character
			err error
		)
		if allowDeleted {
			c, err = cache.LoadAllowDeleted(ctx)
		} else {
			c, err = cache.Load(ctx)
		}
		if err != nil {
			return nil, nil, false, err
		}
		if owner > 0 && identity.AccountID(c.GetOwner()) != owner {
			return nil, nil, false, mongo.ErrNoDocuments
		}
		if s.gameplay == nil {
			return c, nil, false, nil
		}
		if activeRT == nil {
			activeRT = s.gameplay.NewCharacterRuntime(charID, c.GetName(), c.GetFaction())
		} else {
			s.gameplay.ConfigureRuntime(activeRT, c.GetName(), c.GetFaction())
		}
		firstInit := cache.HydrateRuntime(activeRT)
		if !firstInit {
			s.gameplay.RefreshRuntimeStats(activeRT)
		}
		return c, activeRT, firstInit, nil
	}
	saveCache := func(ctx context.Context, mode SaveMode) error {
		if cache == nil {
			return nil
		}
		if activeRT != nil {
			cache.SyncFromRuntime(activeRT)
		}
		return cache.Save(ctx, mode)
	}
	p.onFlush = func(mode SaveMode) error {
		if cache == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err := saveCache(ctx, mode)
		if err != nil {
			if logger := p.Logger(); logger != nil {
				logger.Error("player save failed", "actor", p.Self().Name(), "mode", mode, "err", err)
			}
		}
		return err
	}

	// MoveSync receives periodic/throttled movement position updates from Gate/World.
	// Movement updates only dirty the cached coordinates and flush on the tick schedule.
	p.Handle(func(_ grain.Context, sync *pbi.MoveSync) {
		if sync == nil || sync.Move == nil || sync.CharacterId <= 0 {
			return
		}
		charID := identity.CharacterID(sync.CharacterId)
		if p.Self().Name() != FormalActorName(charID) {
			return
		}
		if s.gameplay != nil {
			s.gameplay.SyncMovement(charID, sync.Move)
		}
		if !sync.Move.Blocked && !sync.Move.EntryDenied {
			reqCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if c, _, _, err := ensureLoaded(reqCtx, identity.AccountID(sync.AccountId), charID, false); err == nil && c != nil {
				cache.MarkLocationDirty(c.GetMapId(), c.GetSceneId(), sync.Move.X, sync.Move.Y)
			}
		}
	})

	// PlayerPrepare wakes this PlayerActor on SelectCharacter so persisted character data
	// is hydrated solely by its owning actor before returning the authoritative AttrSnapshot.
	p.HandleAsk(func(_ grain.Context, prep *pbi.PlayerPrepare) (*pbi.AttrSnapshot, error) {
		if prep == nil || prep.CharacterId <= 0 {
			return nil, errors.New("invalid character prepare request")
		}
		charID := identity.CharacterID(prep.CharacterId)
		if p.Self().Name() != FormalActorName(charID) {
			return nil, errors.New("character actor mismatch")
		}
		reqCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, rt, firstInit, err := ensureLoaded(reqCtx, identity.AccountID(prep.AccountId), charID, false)
		if err != nil {
			return nil, err
		}
		if rt != nil {
			if prep.HasSpawn {
				s.gameplay.SyncMovement(charID, &ret.Move_Reply{
					X:         prep.SpawnX,
					Y:         prep.SpawnY,
					NonCombat: prep.NonCombat,
				})
			}
			if firstInit {
				if flushErr := saveCache(reqCtx, SaveDirty); flushErr != nil && p.Logger() != nil {
					p.Logger().Error("initial character starter flush failed", "charId", charID, "err", flushErr)
				}
			}
			return s.gameplay.RefreshRuntimeStats(rt), nil
		}
		return getSyncer(uint64(charID)).Snapshot(), nil
	})

	// PlayerFlush forces an immediate incremental save (used on logout, grace expiry, and kick).
	p.HandleAsk(func(_ grain.Context, req *pbi.PlayerFlush) (*pbi.PlayerFlushReply, error) {
		if req != nil && req.CharacterId > 0 && p.Self().Name() != FormalActorName(identity.CharacterID(req.CharacterId)) {
			return &pbi.PlayerFlushReply{Ok: false, Msg: "character actor mismatch"}, nil
		}
		reqCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := saveCache(reqCtx, SaveDirty); err != nil {
			return &pbi.PlayerFlushReply{Ok: false, Msg: err.Error()}, nil
		}
		return &pbi.PlayerFlushReply{Ok: true}, nil
	})

	// PlayerAdminOp executes single-character GM reads/mutations strictly inside the owning PlayerActor.
	p.HandleAsk(func(_ grain.Context, op *pbi.PlayerAdminOp) (*pbi.AdminReply, error) {
		if op == nil || op.CharacterId <= 0 {
			return errReply(400, "valid characterId required"), nil
		}
		charID := identity.CharacterID(op.CharacterId)
		if p.Self().Name() != FormalActorName(charID) {
			return errReply(403, "character actor mismatch"), nil
		}
		reqCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		return s.execPlayerAdminOp(reqCtx, ensureLoaded, saveCache, op), nil
	})

	p.HandleAsk(func(_ grain.Context, pull *pbi.AttrPullRequest) (*pbi.AttrSnapshot, error) {
		if pull == nil || pull.Uid == 0 {
			return nil, nil
		}
		if s.gameplay != nil {
			charID := identity.CharacterID(pull.Uid)
			reqCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if _, rt, _, err := ensureLoaded(reqCtx, 0, charID, false); err == nil && rt != nil {
				return s.gameplay.RefreshRuntimeStats(rt), nil
			}
			return getSyncer(pull.Uid).Snapshot(), nil
		}
		return getSyncer(pull.Uid).Snapshot(), nil
	})
	p.HandleAsk(func(_ grain.Context, r *ret.ReqPack) (*ret.ReplyPack, error) {
		if strings.HasPrefix(p.Self().Name(), "c:") {
			return &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId, Code: 403, Msg: "verified character envelope required"}, nil
		}
		uid, err := strconv.ParseUint(p.Self().Name(), 10, 63)
		if err != nil {
			return nil, err
		}
		if r.RpcId == int32(ret.Rpc_Move) {
			return p.move(uid, r), nil
		}
		return s.dispatch(uid, r), nil
	})
	p.HandleAsk(func(_ grain.Context, env *pbi.CharacterRPC) (*ret.ReplyPack, error) {
		if env == nil || env.Req == nil {
			return &ret.ReplyPack{Code: 400, Msg: "invalid request"}, nil
		}
		charID := identity.CharacterID(env.CharacterId)
		if charID <= 0 || env.AccountId <= 0 || p.Self().Name() != FormalActorName(charID) {
			return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 403, Msg: "character identity mismatch"}, nil
		}
		reqCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		c, rt, _, err := ensureLoaded(reqCtx, identity.AccountID(env.AccountId), charID, false)
		if err != nil {
			return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 403, Msg: "character not found or forbidden"}, nil
		}
		if s.online != nil {
			if err := s.online.CheckWrite(identity.AccountID(env.AccountId), charID, env.ConnGen); err != nil {
				return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 401, Msg: err.Error()}, nil
			}
		}
		if env.Req.RpcId == int32(ret.Rpc_Move) {
			var snap *pbi.AttrSnapshot
			if rt != nil {
				snap = rt.Syncer.Snapshot()
			}
			rep := p.moveWithSnapshot(uint64(charID), env.ConnGen, snap, env.Req)
			if rep.Code == 0 && len(rep.Data) > 0 {
				var mv ret.Move_Reply
				if proto.Unmarshal(rep.Data, &mv) == nil {
					if s.gameplay != nil {
						s.gameplay.SyncMovement(charID, &mv)
					}
					if !mv.Blocked && !mv.EntryDenied {
						cache.MarkLocationDirty(c.GetMapId(), c.GetSceneId(), mv.X, mv.Y)
					}
				}
			}
			return rep, nil
		}
		pushAttr := func(pushCtx context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
			ref, refErr := p.System().ClusterRef(common.AvatarKind, p.Self().Name())
			if refErr != nil {
				return nil, refErr
			}
			return p.AskContext[*pbi.AttrSyncReply](pushCtx, ref, snap)
		}
		var goldBefore, gemsBefore int64
		if rt != nil {
			goldBefore = rt.Wallet.Balance(CurrencyGold)
			gemsBefore = rt.Wallet.Balance(CurrencyGems)
		}
		rep := s.dispatchFormal(reqCtx, c, rt, env.Req, pushAttr)
		if rep != nil && rep.Code == 0 && rt != nil {
			cache.SyncFromRuntime(rt)
			goldAfter := rt.Wallet.Balance(CurrencyGold)
			gemsAfter := rt.Wallet.Balance(CurrencyGems)
			// Immediate synchronous incremental save for currency mutations & high-value asset RPCs;
			// normal state changes wait for the tick-end incremental save.
			if goldAfter != goldBefore || gemsAfter != gemsBefore || isImmediateFlushRPC(env.Req.RpcId) {
				if flushErr := cache.Save(reqCtx, SaveDirty); flushErr != nil && p.Logger() != nil {
					p.Logger().Error("immediate character save failed", "charId", charID, "rpcId", env.Req.RpcId, "err", flushErr)
				}
			}
		}
		return rep, nil
	})
	return p
}

func (s *Services) execPlayerAdminOp(
	ctx context.Context,
	ensureLoaded func(ctx context.Context, owner identity.AccountID, charID identity.CharacterID, allowDeleted bool) (*model.Character, *CharacterRuntime, bool, error),
	saveCache func(ctx context.Context, mode SaveMode) error,
	op *pbi.PlayerAdminOp,
) *pbi.AdminReply {
	charID := identity.CharacterID(op.CharacterId)
	c, rt, _, err := ensureLoaded(ctx, 0, charID, true)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return errReply(404, "character not found")
		}
		return errReply(503, err.Error())
	}

	switch op.Action {
	case "get_character":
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
		if s.online != nil {
			isOnline := false
			for _, st := range s.online.ListActive() {
				if st.CharacterID == charID {
					isOnline = true
					res["connGen"] = st.ConnGen
					res["sessionId"] = string(st.SessionID)
					break
				}
			}
			res["online"] = isOnline
		}
		if rt != nil {
			res["gold"] = rt.Wallet.Balance(CurrencyGold)
			res["gems"] = rt.Wallet.Balance(CurrencyGems)
			res["inventory"] = inventoryView(rt.Inventory)
			if s.gameplay != nil {
				if list, mErr := s.gameplay.Mail().ListHeaders(ctx, uint64(charID), 0, 1, time.Time{}, c.GetServerId()); mErr == nil {
					res["mailUnread"] = list.UnreadCount
					res["mailUnclaimed"] = list.UnclaimedCount
					res["mailTotal"] = list.Total
				}
			}
		} else {
			res["gold"] = c.GetGold()
			res["gems"] = c.GetGems()
		}
		return okReply(res)

	case "delete_character":
		if !c.GetDeleted() {
			c.SetDeleted(true)
			c.SetDeletedAt(time.Now().UTC().Unix())
			if err := saveCache(ctx, SaveDirty); err != nil {
				return errReply(503, err.Error())
			}
		}
		return okReply(map[string]any{
			"characterId": c.GetId(),
			"accountId":   c.GetOwner(),
			"deleted":     true,
			"deletedAt":   c.GetDeletedAt(),
		})

	case "grant_item":
		if rt == nil || s.gameplay == nil {
			return errReply(503, "gameplay hub unavailable")
		}
		var req struct {
			CharacterID int64  `json:"characterId"`
			TemplateID  uint64 `json:"templateId"`
			Count       int32  `json:"count"`
			Reason      string `json:"reason"`
			ViaMail     bool   `json:"viaMail"`
		}
		if err := json.Unmarshal(op.Payload, &req); err != nil || req.TemplateID == 0 || req.Count <= 0 {
			return errReply(400, "characterId, templateId, and positive count required")
		}
		reqID := op.RequestId
		if reqID == "" {
			reqID = fmt.Sprintf("gm_grant_%d_%d_%d", op.CharacterId, req.TemplateID, time.Now().UnixNano())
		}
		delivered := "bag"
		if !req.ViaMail {
			addErr := rt.Inventory.AddItem(BagItem{
				UID:        reqID,
				TemplateID: req.TemplateID,
				Count:      req.Count,
			})
			if addErr != nil {
				if errors.Is(addErr, ErrBagFull) {
					req.ViaMail = true
				} else {
					return errReply(400, addErr.Error())
				}
			}
		}
		if req.ViaMail {
			delivered = "mail"
			content := strings.TrimSpace(req.Reason)
			if content == "" {
				content = "Items granted by Game Master."
			}
			if _, mailErr := s.gameplay.Mail().SendSystemMail(ctx, &MailRecord{
				ToUID:          uint64(charID),
				Title:          "GM Item Grant",
				Content:        content,
				Items:          []MailAttachmentItem{{TemplateID: req.TemplateID, Count: req.Count}},
				IdempotencyKey: reqID,
			}); mailErr != nil {
				return errReply(500, mailErr.Error())
			}
		} else {
			if err := saveCache(ctx, SaveDirty); err != nil {
				return errReply(503, err.Error())
			}
		}
		return okReply(map[string]any{
			"characterId": op.CharacterId,
			"templateId":  req.TemplateID,
			"count":       req.Count,
			"delivered":   delivered,
			"inventory":   inventoryView(rt.Inventory),
		})

	case "revoke_item":
		if rt == nil {
			return errReply(503, "gameplay hub unavailable")
		}
		var req struct {
			CharacterID int64  `json:"characterId"`
			ItemUID     string `json:"itemUid"`
			TemplateID  uint64 `json:"templateId"`
			Count       int32  `json:"count"`
			Reason      string `json:"reason"`
		}
		if err := json.Unmarshal(op.Payload, &req); err != nil {
			return errReply(400, "valid characterId required")
		}
		removed, remErr := rt.Inventory.RemoveItem(strings.TrimSpace(req.ItemUID), req.TemplateID, req.Count)
		if remErr != nil {
			return errReply(404, remErr.Error())
		}
		if err := saveCache(ctx, SaveDirty); err != nil {
			return errReply(503, err.Error())
		}
		return okReply(map[string]any{
			"characterId": op.CharacterId,
			"removed":     removed,
			"inventory":   inventoryView(rt.Inventory),
		})

	case "adjust_gold":
		if rt == nil {
			return errReply(503, "gameplay hub unavailable")
		}
		var req struct {
			CharacterID int64  `json:"characterId"`
			Delta       int64  `json:"delta"`
			Reason      string `json:"reason"`
		}
		if err := json.Unmarshal(op.Payload, &req); err != nil || req.Delta == 0 {
			return errReply(400, "characterId and non-zero delta required")
		}
		reqID := op.RequestId
		if reqID == "" {
			reqID = fmt.Sprintf("gm_gold_%d_%d", op.CharacterId, time.Now().UnixNano())
		}
		var (
			bal    int64
			adjErr error
		)
		if req.Delta > 0 {
			bal, adjErr = rt.Wallet.Credit(reqID, CurrencyGold, req.Delta)
		} else {
			bal, adjErr = rt.Wallet.Debit(reqID, CurrencyGold, -req.Delta)
		}
		if adjErr != nil {
			return errReply(400, adjErr.Error())
		}
		if err := saveCache(ctx, SaveDirty); err != nil {
			return errReply(503, err.Error())
		}
		return okReply(map[string]any{
			"characterId": op.CharacterId,
			"delta":       req.Delta,
			"balance":     bal,
		})

	default:
		return errReply(404, "unknown player admin op: "+op.Action)
	}
}

func (s *Services) dispatchFormal(ctx context.Context, c interface {
	GetId() int64
	GetName() string
	GetServerId() string
	GetFaction() uint32
}, rt *CharacterRuntime, r *ret.ReqPack, pushAttr func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	switch ret.Rpc_Id(r.RpcId) {
	case ret.Rpc_GetUserInfo:
		if len(r.Data) != 0 {
			reply.Code = 400
			return reply
		}
		raw, err := proto.Marshal(&ret.GetUserInfo_Reply{Base: &ret.GetUserInfo_Base{Uid: uint64(c.GetId()), Name: c.GetName()}})
		if err != nil {
			reply.Code = 500
			return reply
		}
		reply.Data = raw
		return reply
	case ret.Rpc_GetRank:
		if len(r.Data) != 0 {
			reply.Code = 400
			return reply
		}
		if s.board == nil {
			reply.Code = 503
			return reply
		}
		rows, err := s.board.GetRankList(attendanceBoard, 1, 10)
		if err != nil {
			reply.Code = 503
			return reply
		}
		list := &ret.GetRank_Reply{}
		for _, row := range rows {
			list.Entries = append(list.Entries, &ret.GetRank_Entry{Uid: row.Uid, Days: row.Score, Position: row.Rank})
		}
		raw, err := proto.Marshal(list)
		if err != nil {
			reply.Code = 500
			return reply
		}
		reply.Data = raw
		return reply
	default:
		if s.gameplay != nil && rt != nil {
			s.gameplay.ConfigureRuntime(rt, c.GetName(), c.GetFaction())
			return s.gameplay.HandleRPC(ctx, rt, c.GetServerId(), r, pushAttr)
		}
		reply.Code = 404
		return reply
	}
}

func (s *Services) dispatch(uid uint64, r *ret.ReqPack) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	// All three request types currently have empty payloads.
	if len(r.Data) != 0 {
		reply.Code = 400
		return reply
	}
	var out proto.Message
	switch ret.Rpc_Id(r.RpcId) {
	case ret.Rpc_GetUserInfo, ret.Rpc_CheckIn:
		check := r.RpcId == int32(ret.Rpc_CheckIn)
		data, err := s.load(uid, check)
		if err != nil {
			reply.Code = 503
			return reply
		}
		if check {
			_, err = s.board.UpdateScore(attendanceBoard, uid, data.GetDays(), nil)
			out = &ret.CheckIn_Reply{Days: data.GetDays(), RankPending: err != nil}
		} else {
			out = &ret.GetUserInfo_Reply{Base: &ret.GetUserInfo_Base{Uid: uid, Name: data.GetBase().GetName()}}
		}
	case ret.Rpc_GetRank:
		rows, err := s.board.GetRankList(attendanceBoard, 1, 10)
		if err != nil {
			reply.Code = 503
			return reply
		}
		list := &ret.GetRank_Reply{}
		for _, row := range rows {
			list.Entries = append(list.Entries, &ret.GetRank_Entry{Uid: row.Uid, Days: row.Score, Position: row.Rank})
		}
		out = list
	default:
		reply.Code = 404
		return reply
	}
	var err error
	reply.Data, err = proto.Marshal(out)
	if err != nil {
		reply.Code = 500
	}
	return reply
}

// The player owns derived stats. Only send simulation inputs to the scene.
// Revision 1 is the base profile until equipment modifiers are available.
func (p *Player) move(uid uint64, r *ret.ReqPack) *ret.ReplyPack {
	return p.moveWithGen(uid, 0, r)
}

func (p *Player) moveWithGen(uid uint64, connGen int64, r *ret.ReqPack) *ret.ReplyPack {
	return p.moveWithSnapshot(uid, connGen, nil, r)
}

func (p *Player) moveWithSnapshot(uid uint64, connGen int64, snap *pbi.AttrSnapshot, r *ret.ReqPack) *ret.ReplyPack {
	result := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	input := new(ret.Move_Request)
	if proto.Unmarshal(r.Data, input) != nil {
		result.Code = 400
		return result
	}
	ref, err := p.System().ClusterRef(common.AvatarKind, p.Self().Name())
	if err != nil {
		result.Code = 503
		return result
	}
	msg := &pbi.SceneMove{Uid: uid, Input: input, Revision: 1, SpeedCm: 600, ConnGen: connGen}
	if snap != nil {
		if snap.Revision > 0 {
			msg.Revision = snap.Revision
		}
		if snap.SpeedCm > 0 {
			msg.SpeedCm = snap.SpeedCm
		}
		msg.WeaponModel = snap.WeaponModel
		msg.Faction = snap.Faction
		msg.Hp = snap.CurrentHp
		msg.MaxHp = snap.MaxHp
		msg.MountId = snap.MountId
	}
	out, err := p.Ask[*ret.Move_Reply](ref, msg)
	if err != nil {
		result.Code = 503
		return result
	}
	result.Data, err = proto.Marshal(out)
	if err != nil {
		result.Code = 500
	}
	return result
}
