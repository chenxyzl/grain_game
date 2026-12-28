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
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/rpcmeta"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/traceid"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type playerLoadMode uint8

const (
	loadModeEnterWorld playerLoadMode = iota
	loadModeAdmin
)

const (
	FlushReasonLeaveWorld         = "leave_world"
	FlushReasonSessionExpired     = "session_expired"
	FlushReasonGMKick             = "gm_kick"
	FlushReasonKickAll            = "kick_all"
	playerReactivateMaxAttempts   = 20
	playerReactivateInitBackoff   = 20 * time.Millisecond
	playerReactivateMaxBackoff    = 100 * time.Millisecond
	playerReactivateBackoffFactor = 2
	errSubstrActorStopped         = "actor stopped"
	errSubstrMailboxUnavailable   = "mailbox unavailable"
)

func isTransientActorStoppedErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, errSubstrActorStopped) || strings.Contains(msg, errSubstrMailboxUnavailable)
}

// askPlayerWithReactivationRetry resolves PlayerKind and sends an Ask, retrying briefly when
// a just-poisoned PlayerActor is still completing cluster deregistration before fresh activation.
func askPlayerWithReactivationRetry[Resp proto.Message](ctx context.Context, sys *grain.System, charID identity.CharacterID, req proto.Message) (Resp, error) {
	var zero Resp
	if sys == nil {
		return zero, errors.New("grain system unavailable")
	}
	name := FormalActorName(charID)
	var lastErr error
	backoff := playerReactivateInitBackoff
	for attempt := range playerReactivateMaxAttempts {
		ref, err := sys.ClusterRef(common.PlayerKind, name)
		if err != nil {
			lastErr = err
		} else {
			rep, askErr := grain.Ask[Resp](ctx, ref, req)
			if askErr == nil {
				return rep, nil
			}
			lastErr = askErr
		}
		if !isTransientActorStoppedErr(lastErr) || attempt == playerReactivateMaxAttempts-1 {
			break
		}
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < playerReactivateMaxBackoff {
			backoff = min(backoff*playerReactivateBackoffFactor, playerReactivateMaxBackoff)
		}
	}
	return zero, lastErr
}

type playerCheckInRPC struct {
	services *Services
}

var _ rpcx.CheckInServiceServer[*iface.ClientCall] = playerCheckInRPC{}

func (r playerCheckInRPC) CheckIn(_ context.Context, _ *iface.ClientCall, _ *ret.CheckIn_Request) (*ret.CheckIn_Reply, error) {
	return nil, rpcx.NotImplemented("check-in not enabled for formal character")
}

func (r playerCheckInRPC) GetRank(ctx context.Context, _ *iface.ClientCall, _ *ret.GetRank_Request) (*ret.GetRank_Reply, error) {
	if r.services == nil || r.services.board == nil {
		return nil, rpcx.Unavailable("rank board unavailable")
	}
	rows, err := r.services.board.GetRankList(ctx, attendanceBoard, 1, 10)
	if err != nil {
		return nil, rpcx.Unavailable("rank board unavailable")
	}
	list := &ret.GetRank_Reply{}
	for _, row := range rows {
		list.Entries = append(list.Entries, &ret.GetRank_Entry{Uid: row.UID, Days: row.Score, Position: row.Rank})
	}
	return list, nil
}

func (s *Services) NewPlayer() grain.Actor {
	p := NewPlayer()
	if s.gameplay != nil {
		s.gameplay.BindPlayerRPCs(p)
	}
	p.onPanicKick = func(accountID identity.AccountID, reason string) {
		if !p.started {
			return
		}
		if sys := p.System(); sys != nil {
			sys.PublishGlobal(&pbi.SessionKick{
				AccountId:  int64(accountID),
				NewConnGen: 0,
				Reason:     reason,
			})
		}
	}
	rpcx.BindCheckInService(p.ClientDispatcher(), playerCheckInRPC{services: s})
	var cache *CharacterCache
	var combatRegistered bool

	ensureLoaded := func(ctx context.Context, owner identity.AccountID, charID identity.CharacterID, allowDeleted bool, mode playerLoadMode) (*model.Character, bool, error) {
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
			return nil, false, err
		}
		if owner > 0 && identity.AccountID(c.GetOwner()) != owner {
			return nil, false, mongo.ErrNoDocuments
		}
		firstInit := p.BindCharacter(cache)
		// Only register into World CombatActor during real world-entry/gameplay loads;
		// ephemeral admin inspections/mutations must never pollute World combat state.
		if mode == loadModeEnterWorld && s.gameplay != nil && !combatRegistered {
			combatRegistered = true
			s.gameplay.RegisterPlayerCombat(p, firstInit)
		}
		return c, firstInit, nil
	}

	p.onFlush = func(mode iface.SaveMode) error {
		if cache == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err := p.Save(ctx, mode)
		if err != nil {
			if logger := p.Logger(); logger != nil {
				logger.Error("player save failed", "actor", p.Self().Name(), "mode", mode, "err", err)
			}
		}
		return err
	}
	p.onPushRedDot = func(notify *ret.RedDotNotify) {
		if notify == nil || s.publish == nil || p.CharID() <= 0 {
			return
		}
		if raw, mErr := proto.Marshal(notify); mErr == nil {
			s.publish(&pbi.DirectPush{
				RecipientCharId: int64(p.CharID()),
				RpcId:           int32(ret.Rpc_RedDotPush),
				Data:            raw,
			})
		}
	}

	// MoveSync receives periodic/throttled movement position updates from Gate/World.
	// Movement updates only dirty the cached coordinates and save on the tick schedule.
	p.Handle(func(_ grain.Context, sync *pbi.MoveSync) {
		if sync == nil || sync.Move == nil || sync.CharacterId <= 0 {
			return
		}
		charID := identity.CharacterID(sync.CharacterId)
		if p.Self().Name() != FormalActorName(charID) {
			return
		}
		p.TouchActive()
		if s.gameplay != nil {
			s.gameplay.SyncMovement(p.ServerID(), charID, sync.Move)
		}
		if !sync.Move.Blocked && !sync.Move.EntryDenied {
			reqCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if c, _, err := ensureLoaded(reqCtx, identity.AccountID(sync.AccountId), charID, false, loadModeEnterWorld); err == nil && c != nil {
				baseMod := giface.GetMust[iface.IBase](p)
				baseMod.UpdateLocation(baseMod.GetMapId(), baseMod.GetSceneId(), sync.Move.X, sync.Move.Y)
			}
		}
	})

	// PlayerPrepare wakes this PlayerActor on SelectCharacter so persisted character data
	// is loaded solely by its owning actor before returning the authoritative AttrSnapshot.
	p.HandleAsk(func(_ grain.Context, prep *pbi.PlayerPrepare) (*pbi.AttrSnapshot, error) {
		if prep == nil || prep.CharacterId <= 0 {
			return nil, errors.New("invalid character prepare request")
		}
		charID := identity.CharacterID(prep.CharacterId)
		if p.Self().Name() != FormalActorName(charID) {
			return nil, errors.New("character actor mismatch")
		}
		p.TouchActive()
		p.ClearEphemeralAdmin()
		if prep.ConnGen > 0 {
			p.sessionConnGen = prep.ConnGen
			p.sessionDisconnected = false
			if prep.LeaseUntilUnix > 0 {
				p.sessionLeaseUntil = time.Unix(prep.LeaseUntilUnix, 0).UTC()
			}
		}
		s.MarkCharOnline(charID, prep.LeaseUntilUnix)
		reqCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, firstInit, err := ensureLoaded(reqCtx, identity.AccountID(prep.AccountId), charID, false, loadModeEnterWorld)
		if err != nil {
			return nil, err
		}
		if s.offlineInbox != nil {
			if _, drainErr := s.offlineInbox.ConsumeForPlayer(reqCtx, p, s.mailService()); drainErr != nil && p.Logger() != nil {
				p.Logger().Warn("drain offline inbox on login failed", "charId", charID, "err", drainErr)
			}
		}
		if !firstInit {
			p.CheckPeriodicResets(p.now(), false, true)
		}
		giface.Emit(p, iface.EventLogin{
			CharID:    charID,
			AccountID: identity.AccountID(prep.AccountId),
			ServerID:  p.ServerID(),
			IsNew:     firstInit,
			At:        p.now().UTC(),
		})
		if s.gameplay != nil {
			if score := p.Character().GetSeasonScore(); score > 0 {
				if sRef, ok := s.gameplay.seasonRef(); ok {
					sRef.Tell(&pbi.SeasonReportScore{
						ReportId:    fmt.Sprintf("reenter:%s:%d:%d", p.ServerID(), charID, score),
						CharacterId: int64(charID),
						Delta:       score,
					})
				}
			}
			if prep.HasSpawn {
				s.gameplay.SyncMovement(p.ServerID(), charID, &ret.Move_Reply{
					X:         prep.SpawnX,
					Y:         prep.SpawnY,
					NonCombat: prep.NonCombat,
				})
			}
			if firstInit {
				if flushErr := p.Save(reqCtx, iface.SaveDirty); flushErr != nil && p.Logger() != nil {
					p.Logger().Error("initial character starter save failed", "charId", charID, "err", flushErr)
				}
			}
			return s.gameplay.RefreshPlayerStats(p), nil
		}
		return giface.GetMust[iface.IAttr](p).Snapshot(), nil
	})

	// PlayerSessionSync receives lease renewal or disconnect state from AccountActor (lock-free).
	p.Handle(func(_ grain.Context, sync *pbi.PlayerSessionSync) {
		if sync == nil || sync.CharacterId <= 0 || p.Self().Name() != FormalActorName(identity.CharacterID(sync.CharacterId)) {
			return
		}
		if sync.ConnGen > 0 && sync.ConnGen < p.sessionConnGen {
			return
		}
		if sync.ConnGen > p.sessionConnGen {
			p.sessionConnGen = sync.ConnGen
		}
		if sync.Disconnected {
			p.sessionDisconnected = true
			return
		}
		p.sessionDisconnected = false
		if sync.LeaseUntilUnix > 0 {
			p.sessionLeaseUntil = time.Unix(sync.LeaseUntilUnix, 0).UTC()
		}
	})

	// CombatPlayerEvent asynchronously delivers authoritative World combat side-effects
	// (monster kills for drops/quests/season rank, long cooldown persistence, HP resync)
	// back to the owning PlayerActor when high-frequency combat bypasses Game via ROUTE_AVATAR.
	p.Handle(func(_ grain.Context, ev *pbi.CombatPlayerEvent) {
		if ev == nil || ev.CharId <= 0 || !p.loaded {
			return
		}
		charID := identity.CharacterID(ev.CharId)
		if p.Self().Name() != FormalActorName(charID) {
			return
		}
		switch ev.Kind {
		case pbi.CombatPlayerEvent_KILL_MONSTER:
			killID := ev.EventId
			if killID == "" {
				killID = fmt.Sprintf("kill:%d:%d:%d", charID, ev.TargetId, p.now().UnixNano())
			}
			giface.Emit(p, iface.EventMonsterKilled{
				KillEventID:  killID,
				TargetID:     ev.TargetId,
				NPCTemplate:  defaultMonsterNPCTemplate,
				DropTemplate: iface.TplWolfPelt,
				At:           p.now().UTC(),
			})
		case pbi.CombatPlayerEvent_LONG_COOLDOWN:
			if ev.SkillId > 0 && ev.ReadyAtMs > 0 {
				giface.GetMust[iface.ISkill](p).RecordLongCooldown(ev.SkillId, ev.ReadyAtMs)
			}
		case pbi.CombatPlayerEvent_HP_SYNC:
			if s.gameplay != nil {
				s.gameplay.RefreshPlayerStats(p)
			}
		case pbi.CombatPlayerEvent_WEAPON_SWITCHED:
			giface.GetMust[iface.ISect](p).SyncActiveSlot(ev.ActiveSlot)
		case pbi.CombatPlayerEvent_RAID_BOSS_CLEARED:
			giface.GetMust[iface.IRaid](p).RecordBossClear(ev.RaidId, p.now().Unix())
		case pbi.CombatPlayerEvent_BATTLEFIELD_SETTLED:
			rewarded := giface.GetMust[iface.IBattlefield](p).OnBattlefieldSettled(ev.BattleId, ev.Won, ev.RewardGold, ev.SeasonScoreDelta, ev.GuildHonor)
			if rewarded && ev.SeasonScoreDelta > 0 && s.gameplay != nil {
				s.gameplay.ReportBattlefieldSeasonScore(p.CharID(), ev.BattleId, ev.SeasonScoreDelta)
			}
		}
	})

	// PlayerDrainOfflineInbox lets an online PlayerActor immediately consume newly queued offline_inbox records.
	p.Handle(func(_ grain.Context, msg *pbi.PlayerDrainOfflineInbox) {
		if msg == nil || msg.CharacterId <= 0 || !p.loaded || s.offlineInbox == nil {
			return
		}
		charID := identity.CharacterID(msg.CharacterId)
		if p.Self().Name() != FormalActorName(charID) {
			return
		}
		reqCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if _, err := s.offlineInbox.ConsumeForPlayer(reqCtx, p, s.mailService()); err != nil && p.Logger() != nil {
			p.Logger().Warn("drain offline inbox failed", "charId", charID, "err", err)
		}
	})

	// PlayerFlush triggers an immediate incremental save (used on logout, grace expiry, and kick).
	// On explicit offline reasons it also requests actor stop so PreStop runs SaveAll and frees memory.
	p.HandleAsk(func(_ grain.Context, req *pbi.PlayerFlush) (*pbi.PlayerFlushReply, error) {
		if req != nil && req.CharacterId > 0 && p.Self().Name() != FormalActorName(identity.CharacterID(req.CharacterId)) {
			return &pbi.PlayerFlushReply{Ok: false, Msg: "character actor mismatch"}, nil
		}
		reqCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := p.Save(reqCtx, iface.SaveDirty); err != nil {
			return &pbi.PlayerFlushReply{Ok: false, Msg: err.Error()}, nil
		}
		if req != nil {
			switch req.Reason {
			case FlushReasonLeaveWorld, FlushReasonSessionExpired, FlushReasonGMKick, FlushReasonKickAll:
				if req.CharacterId > 0 {
					s.MarkCharOffline(identity.CharacterID(req.CharacterId))
				}
				p.RequestStop()
			}
		}
		return &pbi.PlayerFlushReply{Ok: true}, nil
	})

	// PlayerAdminOp executes single-character GM reads/mutations strictly inside the owning PlayerActor.
	// Uses lightweight loadModeAdmin (never registers World CombatActor) and immediately reclaims
	// ephemeral offline actors after saving instead of holding memory until idleTimeout.
	p.HandleAsk(func(_ grain.Context, op *pbi.PlayerAdminOp) (*pbi.AdminReply, error) {
		if op == nil || op.CharacterId <= 0 {
			return errReply(400, "valid characterId required"), nil
		}
		charID := identity.CharacterID(op.CharacterId)
		if p.Self().Name() != FormalActorName(charID) {
			return errReply(403, "character actor mismatch"), nil
		}
		p.TouchActive()
		reqCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		loadAdmin := func(ctx context.Context, owner identity.AccountID, cid identity.CharacterID, allowDeleted bool) (*model.Character, bool, error) {
			return ensureLoaded(ctx, owner, cid, allowDeleted, loadModeAdmin)
		}
		rep := s.execPlayerAdminOp(reqCtx, p, loadAdmin, op)
		if !p.IsOnlineSession() {
			p.MarkEphemeralAdmin()
		}
		return rep, nil
	})

	p.HandleAsk(func(_ grain.Context, pull *pbi.AttrPullRequest) (*pbi.AttrSnapshot, error) {
		if pull == nil || pull.Uid == 0 {
			return nil, nil
		}
		charID := identity.CharacterID(pull.Uid)
		reqCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, _, err := ensureLoaded(reqCtx, 0, charID, false, loadModeEnterWorld); err == nil {
			var snap *pbi.AttrSnapshot
			if s.gameplay != nil {
				snap = s.gameplay.RefreshPlayerStats(p)
			} else {
				snap = giface.GetMust[iface.IAttr](p).Snapshot()
			}
			if snap != nil {
				snap = proto.CloneOf(snap)
				baseMod := giface.GetMust[iface.IBase](p)
				snap.HasPos = true
				snap.PosX = baseMod.GetPosX()
				snap.PosY = baseMod.GetPosY()
			}
			return snap, nil
		}
		p.InitModules()
		return giface.GetMust[iface.IAttr](p).Snapshot(), nil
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
			return p.moveWithSnapshot(uid, 0, nil, r), nil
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
		p.TouchActive()
		reqCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _, err := ensureLoaded(reqCtx, identity.AccountID(env.AccountId), charID, false, loadModeEnterWorld)
		if err != nil {
			return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 403, Msg: "character not found or forbidden"}, nil
		}
		if p.sessionConnGen > 0 {
			if env.ConnGen > 0 && env.ConnGen < p.sessionConnGen {
				return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 401, Msg: errStaleConnGen.Error()}, nil
			}
			if p.sessionDisconnected {
				return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 401, Msg: errStaleConnGen.Error()}, nil
			}
			if !p.sessionLeaseUntil.IsZero() && !time.Now().UTC().Before(p.sessionLeaseUntil) {
				return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 401, Msg: errLeaseExpired.Error()}, nil
			}
		}
		if env.Req.RpcId == int32(ret.Rpc_Move) {
			snap := giface.GetMust[iface.IAttr](p).Snapshot()
			rep := p.moveWithSnapshot(uint64(charID), env.ConnGen, snap, env.Req)
			if rep.Code == 0 && len(rep.Data) > 0 {
				var mv ret.Move_Reply
				if proto.Unmarshal(rep.Data, &mv) == nil {
					if s.gameplay != nil {
						s.gameplay.SyncMovement(p.ServerID(), charID, &mv)
					}
					if !mv.Blocked && !mv.EntryDenied {
						baseMod := giface.GetMust[iface.IBase](p)
						baseMod.UpdateLocation(baseMod.GetMapId(), baseMod.GetSceneId(), mv.X, mv.Y)
					}
				}
			}
			return rep, nil
		}
		pushAttr := func(pushCtx context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
			ref, refErr := p.System().ClusterRef(common.WorldScopedKind(p.ServerID(), common.AvatarKind), p.Self().Name())
			if refErr != nil {
				return nil, refErr
			}
			return p.AskContext[*pbi.AttrSyncReply](pushCtx, ref, snap)
		}
		walletMod := giface.GetMust[iface.IWallet](p)
		goldBefore := walletMod.Balance(iface.CurrencyGold)
		gemsBefore := walletMod.Balance(iface.CurrencyGems)

		var call *iface.ClientCall
		if s.gameplay != nil {
			call = s.gameplay.NewClientCall(p, p.ServerID(), pushAttr)
		} else {
			call = &iface.ClientCall{ServerID: p.ServerID(), SyncAttr: pushAttr}
		}
		call.TraceID = env.TraceId
		if env.TraceId != "" {
			reqCtx = traceid.WithContext(reqCtx, env.TraceId)
		}
		rep := p.DispatchClientRPC(reqCtx, call, env.Req)
		if rep != nil && rep.Code == 0 {
			p.FlushRedDots()
			goldAfter := walletMod.Balance(iface.CurrencyGold)
			gemsAfter := walletMod.Balance(iface.CurrencyGems)
			// Immediate synchronous incremental save for currency mutations & high-value asset RPCs;
			// normal state changes wait for the tick-end incremental save.
			if goldAfter != goldBefore || gemsAfter != gemsBefore || rpcmeta.IsImmediateFlush(env.Req.RpcId) {
				if flushErr := p.Save(reqCtx, iface.SaveDirty); flushErr != nil && p.Logger() != nil {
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
	p *Player,
	ensureLoaded func(ctx context.Context, owner identity.AccountID, charID identity.CharacterID, allowDeleted bool) (*model.Character, bool, error),
	op *pbi.PlayerAdminOp,
) *pbi.AdminReply {
	charID := identity.CharacterID(op.CharacterId)
	c, _, err := ensureLoaded(ctx, 0, charID, true)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return errReply(404, "character not found")
		}
		return errReply(503, err.Error())
	}
	baseMod := giface.GetMust[iface.IBase](p)
	bagMod := giface.GetMust[iface.IBag](p)
	equipMod := giface.GetMust[iface.IEquip](p)
	walletMod := giface.GetMust[iface.IWallet](p)

	switch op.Action {
	case AdminActionGetCharacter:
		res := map[string]any{
			"characterId": c.GetId(),
			"accountId":   c.GetOwner(),
			"name":        baseMod.GetName(),
			"serverId":    baseMod.GetServerId(),
			"mapId":       baseMod.GetMapId(),
			"sceneId":     baseMod.GetSceneId(),
			"posX":        baseMod.GetPosX(),
			"posY":        baseMod.GetPosY(),
			"saveVersion": c.GetSaveVersion(),
			"deleted":     c.GetDeleted(),
			"deletedAt":   c.GetDeletedAt(),
			"gold":        walletMod.Balance(iface.CurrencyGold),
			"gems":        walletMod.Balance(iface.CurrencyGems),
			"inventory": iface.InventorySnapshot{
				Bag:        bagMod.ListBag(iface.BagAll),
				Equipped:   equipMod.ListEquipped(),
				Containers: bagMod.ListContainers(),
			},
		}
		if p.IsOnlineSession() {
			res["online"] = true
			res["connGen"] = p.sessionConnGen
		} else {
			res["online"] = false
		}
		if s.gameplay != nil {
			if list, mErr := s.gameplay.Mail().ListHeaders(ctx, uint64(charID), 0, 1, p.CreatedAt(), baseMod.GetServerId()); mErr == nil {
				res["mailUnread"] = list.UnreadCount
				res["mailUnclaimed"] = list.UnclaimedCount
				res["mailTotal"] = list.Total
			}
		}
		if s.offlineInbox != nil {
			if pending, pErr := s.offlineInbox.CountPending(ctx, charID); pErr == nil {
				res["pendingOfflineOps"] = pending
			}
		}
		return okReply(res)

	case AdminActionDeleteCharacter:
		if baseMod.MarkDeleted(time.Now().UTC()) {
			if err := p.Save(ctx, iface.SaveDirty); err != nil {
				return errReply(503, err.Error())
			}
		}
		return okReply(map[string]any{
			"characterId": c.GetId(),
			"accountId":   c.GetOwner(),
			"deleted":     true,
			"deletedAt":   c.GetDeletedAt(),
		})

	case AdminActionGrantItem:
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
		reqID := strings.TrimSpace(op.RequestId)
		if reqID == "" {
			reqID = fmt.Sprintf("gm_grant_%d_%d_%d", op.CharacterId, req.TemplateID, time.Now().UnixNano())
		}
		if bagMod.HasGrantTx(reqID) {
			return okReply(map[string]any{
				"characterId": op.CharacterId,
				"templateId":  req.TemplateID,
				"count":       req.Count,
				"delivered":   AdminDeliveryIdempotent,
				"idempotent":  true,
				"inventory": iface.InventorySnapshot{
					Bag:        bagMod.ListBag(iface.BagAll),
					Equipped:   equipMod.ListEquipped(),
					Containers: bagMod.ListContainers(),
				},
			})
		}
		delivered := AdminDeliveryBag
		if !req.ViaMail {
			_, addErr := bagMod.AddItemIdempotent(reqID, iface.BagItem{
				UID:        idgen.NextItemUID(),
				TemplateID: req.TemplateID,
				Count:      req.Count,
			})
			if addErr != nil {
				if errors.Is(addErr, iface.ErrBagFull) {
					req.ViaMail = true
				} else {
					return errReply(400, addErr.Error())
				}
			}
		}
		if req.ViaMail {
			if s.gameplay == nil {
				return errReply(503, "gameplay hub unavailable")
			}
			delivered = AdminDeliveryMail
			content := strings.TrimSpace(req.Reason)
			if content == "" {
				content = offlineGrantMailContentDef
			}
			if _, mailErr := s.gameplay.Mail().SendSystemMail(ctx, &MailRecord{
				ToUID:          uint64(charID),
				Title:          offlineGrantMailTitle,
				Content:        content,
				Items:          []MailAttachmentItem{{TemplateID: req.TemplateID, Count: req.Count}},
				IdempotencyKey: reqID,
			}); mailErr != nil {
				return errReply(500, mailErr.Error())
			}
			// Record grant tx on Character too so later retries after freeing bag space cannot double-grant into bag.
			bagMod.MarkGrantTx(reqID)
			if err := p.Save(ctx, iface.SaveDirty); err != nil {
				return errReply(503, err.Error())
			}
		} else {
			if err := p.Save(ctx, iface.SaveDirty); err != nil {
				return errReply(503, err.Error())
			}
		}
		return okReply(map[string]any{
			"characterId": op.CharacterId,
			"templateId":  req.TemplateID,
			"count":       req.Count,
			"delivered":   delivered,
			"inventory": iface.InventorySnapshot{
				Bag:        bagMod.ListBag(iface.BagAll),
				Equipped:   equipMod.ListEquipped(),
				Containers: bagMod.ListContainers(),
			},
		})

	case AdminActionRevokeItem:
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
		var itemUID identity.ItemUID
		if rawUID := strings.TrimSpace(req.ItemUID); rawUID != "" {
			parsed, pErr := strconv.ParseInt(rawUID, 10, 64)
			if pErr != nil || parsed <= 0 {
				return errReply(400, "invalid itemUid")
			}
			itemUID = identity.ItemUID(parsed)
		}
		removed, remErr := bagMod.RemoveItem(itemUID, req.TemplateID, req.Count)
		if remErr != nil {
			return errReply(404, remErr.Error())
		}
		if err := p.Save(ctx, iface.SaveDirty); err != nil {
			return errReply(503, err.Error())
		}
		return okReply(map[string]any{
			"characterId": op.CharacterId,
			"removed":     removed,
			"inventory": iface.InventorySnapshot{
				Bag:        bagMod.ListBag(iface.BagAll),
				Equipped:   equipMod.ListEquipped(),
				Containers: bagMod.ListContainers(),
			},
		})

	case AdminActionAdjustGold:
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
			bal, adjErr = walletMod.Credit(reqID, iface.CurrencyGold, req.Delta)
		} else {
			bal, adjErr = walletMod.Debit(reqID, iface.CurrencyGold, -req.Delta)
		}
		if adjErr != nil {
			return errReply(400, adjErr.Error())
		}
		if err := p.Save(ctx, iface.SaveDirty); err != nil {
			return errReply(503, err.Error())
		}
		return okReply(map[string]any{
			"characterId": op.CharacterId,
			"delta":       req.Delta,
			"balance":     bal,
		})

	case AdminActionEvictDiscardMemory:
		reason := strings.TrimSpace(op.Operator)
		if reason == "" {
			reason = AdminActionEvictDiscardMemory
		}
		p.EvictDiscardMemory("gm:" + reason)
		return okReply(map[string]any{
			"characterId": op.CharacterId,
			"evicted":     true,
			"saved":       false,
		})

	default:
		return errReply(404, "unknown player admin op: "+op.Action)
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
			rankCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, err = s.board.UpdateScore(rankCtx, attendanceBoard, uid, data.GetDays(), nil)
			cancel()
			out = &ret.CheckIn_Reply{Days: data.GetDays(), RankPending: err != nil}
		} else {
			out = &ret.GetUserInfo_Reply{Base: &ret.GetUserInfo_Base{Uid: uid, Name: data.GetBase().GetName()}}
		}
	case ret.Rpc_GetRank:
		rankCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		rows, err := s.board.GetRankList(rankCtx, attendanceBoard, 1, 10)
		cancel()
		if err != nil {
			reply.Code = 503
			return reply
		}
		list := &ret.GetRank_Reply{}
		for _, row := range rows {
			list.Entries = append(list.Entries, &ret.GetRank_Entry{Uid: row.UID, Days: row.Score, Position: row.Rank})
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
func (p *Player) moveWithSnapshot(uid uint64, connGen int64, snap *pbi.AttrSnapshot, r *ret.ReqPack) *ret.ReplyPack {
	result := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	input := new(ret.Move_Request)
	if proto.Unmarshal(r.Data, input) != nil {
		result.Code = 400
		return result
	}
	ref, err := p.System().ClusterRef(common.WorldScopedKind(p.ServerID(), common.AvatarKind), p.Self().Name())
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
