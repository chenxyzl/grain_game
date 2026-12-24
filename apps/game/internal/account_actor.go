package internal

import (
	"context"
	"errors"
	"fmt"
	"strconv"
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

const formalBaseSpeedCm uint32 = 600

// FormalActorName 生成正式角色隔离的 Grain Actor 名称（前缀 "c:" 与游客 UID 彻底隔离）。
func FormalActorName(id identity.CharacterID) string {
	return "c:" + strconv.FormatInt(int64(id), 10)
}

// SpawnTarget specifies the validated initial spawn position and metadata for EnterWorld.
type SpawnTarget struct {
	HasSpawn bool
	X        int32
	Y        int32
	Faction  uint32
}

// WorldSpawner abstracts World Avatar entry and exit for character selection and cleanup.
type WorldSpawner interface {
	EnterWorld(ctx context.Context, charID identity.CharacterID, speedCm uint32, connGen int64, spawn SpawnTarget) (*ret.Move_Reply, error)
	LeaveWorld(ctx context.Context, charID identity.CharacterID, connGen int64) error
}

// AccountService 处理账号级选角前与退出世界 RPC（查角色列表、幂等创角、选角进图、显式退图），
// 每个账号由独立的 AccountActor 私有持有，保证同一账号创角/选角/顶号串行无锁执行。
type AccountService struct {
	store   CharacterStore
	spawner WorldSpawner
	online  *OnlineSessionManager
	// Optional hook invoked after EnterWorld and before binding succeeds (for fault-injection testing).
	postSpawn func(charID identity.CharacterID) error
}

func NewAccountService(store CharacterStore, spawner WorldSpawner) *AccountService {
	return &AccountService{
		store:   store,
		spawner: spawner,
		online:  NewOnlineSessionManager(OnlineOptions{}),
	}
}

func NewAccountServiceWithOnline(store CharacterStore, spawner WorldSpawner, online *OnlineSessionManager) *AccountService {
	if online == nil {
		online = NewOnlineSessionManager(OnlineOptions{})
	}
	return &AccountService{
		store:   store,
		spawner: spawner,
		online:  online,
	}
}

func toSummary(c *model.Character) *ret.CharacterSummary {
	var (
		name    string
		faction uint32
	)
	if b := c.GetBase(); b != nil {
		name = b.GetName()
		faction = b.GetFaction()
	}
	if faction == 0 {
		faction = 1
	}
	return &ret.CharacterSummary{
		CharacterId:   c.GetId(),
		Name:          name,
		SchemaVersion: int32(c.GetSchema()),
		Faction:       faction,
	}
}

// HandleAccountRPC dispatches pre-selection and world-exit RPCs using server-verified identity.
func (a *AccountService) HandleAccountRPC(ctx context.Context, rpc *pbi.AccountRPC) *pbi.AccountRPCReply {
	if rpc == nil || rpc.Req == nil {
		return &pbi.AccountRPCReply{Reply: &ret.ReplyPack{Code: 400, Msg: "invalid request"}}
	}
	reply := &ret.ReplyPack{Sn: rpc.Req.Sn, RpcId: rpc.Req.RpcId}
	out := &pbi.AccountRPCReply{Reply: reply}
	owner := identity.AccountID(rpc.AccountId)
	if owner <= 0 {
		reply.Code = 401
		reply.Msg = "unauthenticated account"
		return out
	}

	switch ret.Rpc_Id(rpc.Req.RpcId) {
	case ret.Rpc_ListCharacters:
		if rpc.BoundCharacterId != 0 {
			reply.Code = 400
			reply.Msg = "leave world before listing characters"
			return out
		}
		if len(rpc.Req.Data) != 0 {
			var body ret.ListCharacters_Request
			if proto.Unmarshal(rpc.Req.Data, &body) != nil {
				reply.Code = 400
				return out
			}
		}
		chars, err := a.store.ListByAccount(ctx, owner, rpc.ServerId)
		if err != nil {
			reply.Code = 503
			reply.Msg = "character store unavailable"
			return out
		}
		pbOut := &ret.ListCharacters_Reply{Characters: make([]*ret.CharacterSummary, 0, len(chars))}
		for _, c := range chars {
			pbOut.Characters = append(pbOut.Characters, toSummary(c))
		}
		raw, err := proto.Marshal(pbOut)
		if err != nil {
			reply.Code = 500
			return out
		}
		reply.Data = raw
		return out

	case ret.Rpc_CreateCharacter:
		if rpc.BoundCharacterId != 0 {
			reply.Code = 400
			reply.Msg = "leave world before creating character"
			return out
		}
		var body ret.CreateCharacter_Request
		if proto.Unmarshal(rpc.Req.Data, &body) != nil {
			reply.Code = 400
			return out
		}
		c, err := a.store.CreateWithFaction(ctx, owner, rpc.ServerId, body.Name, body.RequestId, body.Faction)
		if err != nil {
			switch {
			case errors.Is(err, errInvalidCharName):
				reply.Code = 400
				reply.Msg = "character name must be 2-24 visible characters"
			case errors.Is(err, errInvalidFaction):
				reply.Code = 400
				reply.Msg = "faction must be 1 (Dawn) or 2 (Ember)"
			case errors.Is(err, errRequestIDConflict):
				reply.Code = 409
				reply.Msg = "request_id conflict"
			case errors.Is(err, errCharacterLimit):
				reply.Code = 403
				reply.Msg = "character limit reached"
			default:
				reply.Code = 503
				reply.Msg = "character creation unavailable"
			}
			return out
		}
		raw, err := proto.Marshal(&ret.CreateCharacter_Reply{Character: toSummary(c)})
		if err != nil {
			reply.Code = 500
			return out
		}
		reply.Data = raw
		return out

	case ret.Rpc_SelectCharacter:
		if rpc.BoundCharacterId != 0 {
			reply.Code = 400
			reply.Msg = "character already bound"
			return out
		}
		var body ret.SelectCharacter_Request
		if proto.Unmarshal(rpc.Req.Data, &body) != nil || body.CharacterId <= 0 {
			reply.Code = 400
			reply.Msg = "invalid character_id"
			return out
		}
		charID := identity.CharacterID(body.CharacterId)
		c, err := a.store.FindOwned(ctx, owner, charID, rpc.ServerId)
		if err != nil {
			switch {
			case errors.Is(err, mongo.ErrNoDocuments), errors.Is(err, errWrongServer):
				reply.Code = 403
				reply.Msg = "character not found or forbidden"
			case errors.Is(err, errCharacterSchema):
				reply.Code = 500
				reply.Msg = "unsupported character schema"
			default:
				reply.Code = 503
				reply.Msg = "character lookup unavailable"
			}
			return out
		}
		if a.spawner == nil {
			reply.Code = 503
			reply.Msg = "world spawner unavailable"
			return out
		}
		evictChar, reusedAvatar, err := a.online.BeginSelect(owner, charID, identity.SessionID(rpc.SessionId), rpc.ConnGen)
		if err != nil {
			reply.Code = 409
			reply.Msg = "session superseded by newer connection"
			return out
		}
		if evictChar != 0 && evictChar != charID {
			_ = a.spawner.LeaveWorld(ctx, evictChar, rpc.ConnGen)
		}
		var (
			mapID, sceneID string
			posX, posY     int32
			charFaction    uint32
		)
		if b := c.GetBase(); b != nil {
			mapID, sceneID, posX, posY, charFaction = b.GetMapId(), b.GetSceneId(), b.GetPosX(), b.GetPosY(), b.GetFaction()
		}
		_, _, safeX, safeY, _ := SafeSpawnPoint(mapID, sceneID, posX, posY, DefaultBoundCm)
		if charFaction == 0 {
			charFaction = 1
		}
		spawn, err := a.spawner.EnterWorld(ctx, charID, formalBaseSpeedCm, rpc.ConnGen, SpawnTarget{HasSpawn: true, X: safeX, Y: safeY, Faction: charFaction})
		if err != nil {
			if !reusedAvatar {
				_ = a.spawner.LeaveWorld(ctx, charID, rpc.ConnGen)
			}
			reply.Code = 503
			reply.Msg = "world spawn failed"
			return out
		}
		if spawn == nil || spawn.EntryDenied {
			if !reusedAvatar {
				_ = a.spawner.LeaveWorld(ctx, charID, rpc.ConnGen)
			}
			reply.Code = 503
			reply.Msg = "spawn area denied entry"
			return out
		}
		if a.postSpawn != nil {
			if err := a.postSpawn(charID); err != nil {
				if !reusedAvatar {
					_ = a.spawner.LeaveWorld(ctx, charID, rpc.ConnGen)
				}
				reply.Code = 503
				reply.Msg = "world bind failed"
				return out
			}
		}
		if err := a.online.CommitSelect(owner, charID, identity.SessionID(rpc.SessionId), rpc.ConnGen); err != nil {
			if !reusedAvatar {
				_ = a.spawner.LeaveWorld(ctx, charID, rpc.ConnGen)
			}
			reply.Code = 409
			reply.Msg = "session superseded by newer connection"
			return out
		}
		raw, err := proto.Marshal(&ret.SelectCharacter_Reply{
			Character: toSummary(c),
			Spawn:     spawn,
		})
		if err != nil {
			_ = a.online.ExplicitLeave(owner, charID, rpc.ConnGen)
			if !reusedAvatar {
				_ = a.spawner.LeaveWorld(ctx, charID, rpc.ConnGen)
			}
			reply.Code = 500
			return out
		}
		reply.Data = raw
		out.BoundCharacterId = int64(charID)
		return out

	case ret.Rpc_LeaveWorld:
		if rpc.BoundCharacterId <= 0 {
			reply.Code = 400
			reply.Msg = "no character in world"
			return out
		}
		charID := identity.CharacterID(rpc.BoundCharacterId)
		if _, err := a.store.FindOwned(ctx, owner, charID, rpc.ServerId); err != nil {
			reply.Code = 403
			reply.Msg = "character not found or forbidden"
			return out
		}
		if err := a.online.ExplicitLeave(owner, charID, rpc.ConnGen); err != nil {
			reply.Code = 409
			reply.Msg = "session superseded by newer connection"
			return out
		}
		if a.spawner != nil {
			if err := a.spawner.LeaveWorld(ctx, charID, rpc.ConnGen); err != nil {
				reply.Code = 503
				reply.Msg = "leave world failed"
				return out
			}
		}
		raw, err := proto.Marshal(&ret.LeaveWorld_Reply{})
		if err != nil {
			reply.Code = 500
			return out
		}
		reply.Data = raw
		out.LeftWorld = true
		return out

	default:
		reply.Code = 404
		return out
	}
}

type accountActor struct {
	grain.BaseActor
	services    *Services
	online      *OnlineSessionManager
	leaseCancel context.CancelFunc
	graceCancel context.CancelFunc
}

func (s *Services) NewAccountActor() grain.Actor {
	return &accountActor{services: s}
}

func (a *accountActor) Started() {
	a.online = NewOnlineSessionManager(OnlineOptions{
		OnKick: func(accID identity.AccountID, newConnGen int64, reason string) {
			if sys := a.System(); sys != nil {
				sys.PublishGlobal(&pbi.SessionKick{
					AccountId:  int64(accID),
					NewConnGen: newConnGen,
					Reason:     reason,
				})
			}
		},
	})
}

func (a *accountActor) PreStop() {
	a.cancelTimers()
}

func (a *accountActor) cancelTimers() {
	if a.leaseCancel != nil {
		a.leaseCancel()
		a.leaseCancel = nil
	}
	if a.graceCancel != nil {
		a.graceCancel()
		a.graceCancel = nil
	}
}

func (a *accountActor) scheduleLeaseTimer(accID identity.AccountID, connGen int64) {
	if a.leaseCancel != nil {
		a.leaseCancel()
		a.leaseCancel = nil
	}
	if cancel, err := a.ScheduleOnce(a.online.LeaseTTL()+time.Second, &pbi.AccountTimerExpire{
		AccountId: int64(accID),
		ConnGen:   connGen,
		Kind:      "lease",
	}); err == nil {
		a.leaseCancel = cancel
	}
}

func (a *accountActor) scheduleGraceTimer(accID identity.AccountID, connGen int64) {
	if a.graceCancel != nil {
		a.graceCancel()
		a.graceCancel = nil
	}
	if cancel, err := a.ScheduleOnce(a.online.GracePeriod()+time.Second, &pbi.AccountTimerExpire{
		AccountId: int64(accID),
		ConnGen:   connGen,
		Kind:      "grace",
	}); err == nil {
		a.graceCancel = cancel
	}
}

func (a *accountActor) notifyAdminPresence(accID identity.AccountID, st *AccountOnlineState, offline bool) {
	sys := a.System()
	if sys == nil {
		return
	}
	ref, err := sys.ClusterRef(common.AdminKind, "global")
	if err != nil {
		return
	}
	upd := &pbi.OnlinePresenceUpdate{AccountId: int64(accID), Offline: offline}
	if st != nil {
		upd.CharacterId = int64(st.CharacterID)
		upd.SessionId = string(st.SessionID)
		upd.ConnGen = st.ConnGen
		upd.LeaseUntilUnix = st.LeaseUntil.Unix()
	}
	ref.Tell(upd)
}

func (a *accountActor) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.AccountRPC:
		expectedName := strconv.FormatInt(msg.AccountId, 10)
		if msg.AccountId <= 0 || a.Self().Name() != expectedName {
			ctx.Reply(&pbi.AccountRPCReply{Reply: &ret.ReplyPack{Sn: msg.GetReq().GetSn(), RpcId: msg.GetReq().GetRpcId(), Code: 403, Msg: "account mismatch"}})
			return
		}
		reqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		spawner := &grainWorldSpawner{actor: a}
		svc := NewAccountServiceWithOnline(a.services.charStore, spawner, a.online)
		rep := svc.HandleAccountRPC(reqCtx, msg)
		if rep != nil && rep.Reply != nil && rep.Reply.Code == 0 {
			accID := identity.AccountID(msg.AccountId)
			switch ret.Rpc_Id(msg.GetReq().GetRpcId()) {
			case ret.Rpc_SelectCharacter:
				if rep.BoundCharacterId > 0 {
					charID := identity.CharacterID(rep.BoundCharacterId)
					st := a.online.State(accID)
					var leaseUnix int64
					if st != nil {
						leaseUnix = st.LeaseUntil.Unix()
					}
					a.scheduleLeaseTimer(accID, msg.ConnGen)
					a.notifyAdminPresence(accID, st, false)
					prep := &pbi.PlayerPrepare{
						AccountId:      msg.AccountId,
						CharacterId:    rep.BoundCharacterId,
						ServerId:       msg.ServerId,
						ConnGen:        msg.ConnGen,
						LeaseUntilUnix: leaseUnix,
					}
					var out ret.SelectCharacter_Reply
					if proto.Unmarshal(rep.Reply.Data, &out) == nil && out.Spawn != nil {
						prep.HasSpawn = true
						prep.SpawnX = out.Spawn.X
						prep.SpawnY = out.Spawn.Y
						prep.NonCombat = out.Spawn.NonCombat
					}
					if pRef, pErr := a.System().ClusterRef(common.PlayerKind, FormalActorName(charID)); pErr == nil {
						if snap, sErr := a.AskContext[*pbi.AttrSnapshot](reqCtx, pRef, prep); sErr == nil && snap != nil {
							if aRef, aErr := a.System().ClusterRef(common.AvatarKind, FormalActorName(charID)); aErr == nil {
								_, _ = a.AskContext[*pbi.AttrSyncReply](reqCtx, aRef, snap)
							}
						}
					}
				}
			case ret.Rpc_LeaveWorld:
				if rep.LeftWorld && msg.BoundCharacterId > 0 {
					a.cancelTimers()
					a.notifyAdminPresence(accID, nil, true)
					charID := identity.CharacterID(msg.BoundCharacterId)
					if pRef, pErr := a.System().ClusterRef(common.PlayerKind, FormalActorName(charID)); pErr == nil {
						_, _ = a.AskContext[*pbi.PlayerFlushReply](reqCtx, pRef, &pbi.PlayerFlush{
							CharacterId: msg.BoundCharacterId,
							Reason:      "leave_world",
						})
					}
				}
			}
		}
		ctx.Reply(rep)

	case *pbi.SessionDisconnect:
		accID := identity.AccountID(msg.AccountId)
		charID := identity.CharacterID(msg.CharacterId)
		if a.online.OnDisconnect(accID, charID, msg.ConnGen) {
			a.scheduleGraceTimer(accID, msg.ConnGen)
			if charID > 0 {
				if pRef, err := a.System().ClusterRef(common.PlayerKind, FormalActorName(charID)); err == nil {
					pRef.Tell(&pbi.PlayerSessionSync{
						CharacterId:  msg.CharacterId,
						ConnGen:      msg.ConnGen,
						Disconnected: true,
					})
				}
			}
		}

	case *pbi.SessionLeaseRenew:
		accID := identity.AccountID(msg.AccountId)
		charID := identity.CharacterID(msg.CharacterId)
		until, err := a.online.RenewLease(accID, charID, msg.ConnGen)
		if err != nil {
			ctx.Reply(&pbi.SessionLeaseReply{Ok: false, Reason: err.Error()})
			return
		}
		a.scheduleLeaseTimer(accID, msg.ConnGen)
		a.notifyAdminPresence(accID, a.online.State(accID), false)
		if charID > 0 {
			if pRef, pErr := a.System().ClusterRef(common.PlayerKind, FormalActorName(charID)); pErr == nil {
				pRef.Tell(&pbi.PlayerSessionSync{
					CharacterId:    msg.CharacterId,
					ConnGen:        msg.ConnGen,
					LeaseUntilUnix: until.Unix(),
				})
			}
		}
		ctx.Reply(&pbi.SessionLeaseReply{Ok: true, ExpiresAtUnix: until.Unix()})

	case *pbi.AccountTimerExpire:
		reqCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		spawner := &grainWorldSpawner{actor: a}
		released := a.online.SweepExpired(reqCtx, spawner)
		if len(released) > 0 {
			a.cancelTimers()
			a.notifyAdminPresence(identity.AccountID(msg.AccountId), nil, true)
			for _, cid := range released {
				if pRef, err := a.System().ClusterRef(common.PlayerKind, FormalActorName(cid)); err == nil {
					_, _ = a.AskContext[*pbi.PlayerFlushReply](reqCtx, pRef, &pbi.PlayerFlush{
						CharacterId: int64(cid),
						Reason:      "session_expired",
					})
				}
			}
		}

	case *pbi.AccountForceEvict:
		accID := identity.AccountID(msg.AccountId)
		a.cancelTimers()
		if st, ok := a.online.ForceEvict(accID); ok {
			a.notifyAdminPresence(accID, nil, true)
			ctx.Reply(&pbi.AccountForceEvictReply{
				Evicted:     true,
				CharacterId: int64(st.CharacterID),
				ConnGen:     st.ConnGen,
			})
			return
		}
		ctx.Reply(&pbi.AccountForceEvictReply{Evicted: false})
	}
}

type grainWorldSpawner struct {
	actor *accountActor
}

func (g *grainWorldSpawner) EnterWorld(ctx context.Context, charID identity.CharacterID, speedCm uint32, connGen int64, spawn SpawnTarget) (*ret.Move_Reply, error) {
	ref, err := g.actor.System().ClusterRef(common.AvatarKind, FormalActorName(charID))
	if err != nil {
		if logger := g.actor.Logger(); logger != nil {
			logger.Warn("enter world cluster ref failed", "charId", charID, "err", err)
		}
		return nil, err
	}
	rep, err := g.actor.AskContext[*ret.Move_Reply](ctx, ref, &pbi.SceneMove{
		Uid:      uint64(charID),
		Input:    &ret.Move_Request{Dx: 0, Dy: 0},
		Revision: 1,
		SpeedCm:  speedCm,
		ConnGen:  connGen,
		HasSpawn: spawn.HasSpawn,
		SpawnX:   spawn.X,
		SpawnY:   spawn.Y,
		Faction:  spawn.Faction,
	})
	if err != nil {
		if logger := g.actor.Logger(); logger != nil {
			logger.Warn("enter world ask failed", "charId", charID, "spawnX", spawn.X, "spawnY", spawn.Y, "connGen", connGen, "err", err)
		}
		return nil, err
	}
	return rep, nil
}

func (g *grainWorldSpawner) LeaveWorld(ctx context.Context, charID identity.CharacterID, connGen int64) error {
	ref, err := g.actor.System().ClusterRef(common.AvatarKind, FormalActorName(charID))
	if err != nil {
		return err
	}
	rep, err := g.actor.AskContext[*pbi.SceneLeaveReply](ctx, ref, &pbi.SceneLeave{
		Uid:     uint64(charID),
		ConnGen: connGen,
	})
	if err != nil {
		return err
	}
	if !rep.Ok {
		return fmt.Errorf("world leave rejected for character %d", charID)
	}
	return nil
}
