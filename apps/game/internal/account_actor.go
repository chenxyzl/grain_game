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
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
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
	WorldID  string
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

type accountRPCCall struct {
	owner            identity.AccountID
	rpc              *pbi.AccountRPC
	boundCharacterID int64
	leftWorld        bool
}

// AccountService 处理账号级选角前与退出世界 RPC（查角色列表、幂等创角、选角进图、显式退图），
// 每个账号由独立的 AccountActor 私有持有，保证同一账号创角/选角/顶号串行无锁执行。
type AccountService struct {
	store   CharacterStore
	spawner WorldSpawner
	online  *OnlineSessionManager
	rpc     *rpcx.Dispatcher[*accountRPCCall]
	// Optional hook invoked after EnterWorld and before binding succeeds (for fault-injection testing).
	postSpawn func(charID identity.CharacterID) error
}

func NewAccountService(store CharacterStore, spawner WorldSpawner) *AccountService {
	return NewAccountServiceWithOnline(store, spawner, nil)
}

var _ rpcx.AccountServiceServer[*accountRPCCall] = (*AccountService)(nil)

func NewAccountServiceWithOnline(store CharacterStore, spawner WorldSpawner, online *OnlineSessionManager) *AccountService {
	if online == nil {
		online = NewOnlineSessionManager(OnlineOptions{})
	}
	a := &AccountService{
		store:   store,
		spawner: spawner,
		online:  online,
		rpc:     rpcx.NewDispatcher[*accountRPCCall](),
	}
	rpcx.BindAccountService(a.rpc, a)
	return a
}

func (a *AccountService) ListCharacters(ctx context.Context, call *accountRPCCall, _ *ret.ListCharacters_Request) (*ret.ListCharacters_Reply, error) {
	if call.rpc.BoundCharacterId != 0 {
		return nil, rpcx.BadRequest("leave world before listing characters")
	}
	chars, err := a.store.ListByAccount(ctx, call.owner, call.rpc.ServerId)
	if err != nil {
		return nil, rpcx.Unavailable("character store unavailable")
	}
	pbOut := &ret.ListCharacters_Reply{Characters: make([]*ret.CharacterSummary, 0, len(chars))}
	for _, c := range chars {
		pbOut.Characters = append(pbOut.Characters, toSummary(c))
	}
	return pbOut, nil
}

func (a *AccountService) CreateCharacter(ctx context.Context, call *accountRPCCall, body *ret.CreateCharacter_Request) (*ret.CreateCharacter_Reply, error) {
	if call.rpc.BoundCharacterId != 0 {
		return nil, rpcx.BadRequest("leave world before creating character")
	}
	c, err := a.store.CreateWithFaction(ctx, call.owner, call.rpc.ServerId, body.Name, body.RequestId, body.Faction)
	if err != nil {
		switch {
		case errors.Is(err, errInvalidCharName):
			return nil, rpcx.BadRequest("character name must be 2-24 visible characters")
		case errors.Is(err, errcode.ErrCharNameSensitive), errors.Is(err, errcode.ErrCharNameTaken):
			return nil, err
		case errors.Is(err, errInvalidFaction):
			return nil, rpcx.BadRequest("faction must be 1 (Dawn) or 2 (Ember)")
		case errors.Is(err, errRequestIDConflict):
			return nil, rpcx.Conflict("request_id conflict")
		case errors.Is(err, errCharacterLimit):
			return nil, rpcx.Forbidden("character limit reached")
		default:
			return nil, rpcx.Unavailable("character creation unavailable")
		}
	}
	return &ret.CreateCharacter_Reply{Character: toSummary(c)}, nil
}

func (a *AccountService) SelectCharacter(ctx context.Context, call *accountRPCCall, body *ret.SelectCharacter_Request) (*ret.SelectCharacter_Reply, error) {
	if call.rpc.BoundCharacterId != 0 {
		return nil, rpcx.BadRequest("character already bound")
	}
	if body.CharacterId <= 0 {
		return nil, rpcx.BadRequest("invalid character_id")
	}
	charID := identity.CharacterID(body.CharacterId)
	c, err := a.store.FindOwned(ctx, call.owner, charID, call.rpc.ServerId)
	if err != nil {
		switch {
		case errors.Is(err, mongo.ErrNoDocuments), errors.Is(err, errWrongServer):
			return nil, rpcx.Forbidden("character not found or forbidden")
		case errors.Is(err, errCharacterSchema):
			return nil, rpcx.Internal("unsupported character schema")
		default:
			return nil, rpcx.Unavailable("character lookup unavailable")
		}
	}
	if c.GetTransferring() {
		return nil, errcode.ErrCharTransferring
	}
	if a.spawner == nil {
		return nil, rpcx.Unavailable("world spawner unavailable")
	}
	evictChar, reusedAvatar, err := a.online.BeginSelect(call.owner, charID, identity.SessionID(call.rpc.SessionId), call.rpc.ConnGen)
	if err != nil {
		return nil, rpcx.Conflict("session superseded by newer connection")
	}
	if evictChar != 0 && evictChar != charID {
		_ = a.spawner.LeaveWorld(ctx, evictChar, call.rpc.ConnGen)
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
	worldID := c.GetServerId()
	if worldID == "" {
		worldID = call.rpc.ServerId
	}
	spawn, err := a.spawner.EnterWorld(ctx, charID, formalBaseSpeedCm, call.rpc.ConnGen, SpawnTarget{WorldID: worldID, HasSpawn: true, X: safeX, Y: safeY, Faction: charFaction})
	if err != nil {
		if !reusedAvatar {
			_ = a.spawner.LeaveWorld(ctx, charID, call.rpc.ConnGen)
		}
		return nil, rpcx.Unavailable("world spawn failed")
	}
	if spawn == nil || spawn.EntryDenied {
		if !reusedAvatar {
			_ = a.spawner.LeaveWorld(ctx, charID, call.rpc.ConnGen)
		}
		return nil, rpcx.Unavailable("spawn area denied entry")
	}
	if a.postSpawn != nil {
		if err := a.postSpawn(charID); err != nil {
			if !reusedAvatar {
				_ = a.spawner.LeaveWorld(ctx, charID, call.rpc.ConnGen)
			}
			return nil, rpcx.Unavailable("world bind failed")
		}
	}
	if err := a.online.CommitSelect(call.owner, charID, identity.SessionID(call.rpc.SessionId), call.rpc.ConnGen); err != nil {
		if !reusedAvatar {
			_ = a.spawner.LeaveWorld(ctx, charID, call.rpc.ConnGen)
		}
		return nil, rpcx.Conflict("session superseded by newer connection")
	}
	call.boundCharacterID = int64(charID)
	return &ret.SelectCharacter_Reply{
		Character: toSummary(c),
		Spawn:     spawn,
	}, nil
}

func (a *AccountService) LeaveWorld(ctx context.Context, call *accountRPCCall, _ *ret.LeaveWorld_Request) (*ret.LeaveWorld_Reply, error) {
	if call.rpc.BoundCharacterId <= 0 {
		return nil, rpcx.BadRequest("no character in world")
	}
	charID := identity.CharacterID(call.rpc.BoundCharacterId)
	if _, err := a.store.FindOwned(ctx, call.owner, charID, call.rpc.ServerId); err != nil {
		return nil, rpcx.Forbidden("character not found or forbidden")
	}
	if err := a.online.ExplicitLeave(call.owner, charID, call.rpc.ConnGen); err != nil {
		return nil, rpcx.Conflict("session superseded by newer connection")
	}
	if a.spawner != nil {
		if err := a.spawner.LeaveWorld(ctx, charID, call.rpc.ConnGen); err != nil {
			return nil, rpcx.Unavailable("leave world failed")
		}
	}
	call.leftWorld = true
	return &ret.LeaveWorld_Reply{}, nil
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
	owner := identity.AccountID(rpc.AccountId)
	if owner <= 0 {
		return &pbi.AccountRPCReply{
			Reply: &ret.ReplyPack{Sn: rpc.Req.Sn, RpcId: rpc.Req.RpcId, Code: 401, Msg: "unauthenticated account"},
		}
	}
	call := &accountRPCCall{owner: owner, rpc: rpc}
	reply := a.rpc.Dispatch(ctx, call, rpc.Req)
	return &pbi.AccountRPCReply{
		Reply:            reply,
		BoundCharacterId: call.boundCharacterID,
		LeftWorld:        call.leftWorld,
	}
}

type accountActor struct {
	grain.BaseActor
	services    *Services
	online      *OnlineSessionManager
	serverID    string
	leaseCancel context.CancelFunc
	graceCancel context.CancelFunc
}

func (s *Services) NewAccountActor() grain.Actor {
	return &accountActor{services: s}
}

func (a *accountActor) Started() error {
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
	return nil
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

func (a *accountActor) notifyAdminPresence(accID identity.AccountID, charID identity.CharacterID, st *AccountOnlineState, offline bool) {
	if offline {
		a.services.MarkCharOffline(charID)
	} else if st != nil {
		a.services.MarkCharOnline(st.CharacterID, st.LeaseUntil.Unix())
	}
	sys := a.System()
	if sys == nil {
		return
	}
	ref, err := sys.ClusterRef(common.AdminKind, common.AdminSingletonName)
	if err != nil {
		return
	}
	upd := &pbi.OnlinePresenceUpdate{
		AccountId:   int64(accID),
		CharacterId: int64(charID),
		Offline:     offline,
	}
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
		spawner := &grainWorldSpawner{actor: a, worldID: msg.ServerId}
		svc := NewAccountServiceWithOnline(a.services.charStore, spawner, a.online)
		rep := svc.HandleAccountRPC(reqCtx, msg)
		if rep != nil && rep.Reply != nil && rep.Reply.Code == 0 {
			accID := identity.AccountID(msg.AccountId)
			switch ret.Rpc_Id(msg.GetReq().GetRpcId()) {
			case ret.Rpc_SelectCharacter:
				if rep.BoundCharacterId > 0 {
					a.serverID = msg.ServerId
					charID := identity.CharacterID(rep.BoundCharacterId)
					st := a.online.State(accID)
					var leaseUnix int64
					if st != nil {
						leaseUnix = st.LeaseUntil.Unix()
					}
					a.scheduleLeaseTimer(accID, msg.ConnGen)
					a.notifyAdminPresence(accID, charID, st, false)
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
					if snap, sErr := askPlayerWithReactivationRetry[*pbi.AttrSnapshot](reqCtx, a.System(), charID, prep); sErr == nil && snap != nil {
						if aRef, aErr := a.System().ClusterRef(common.WorldScopedKind(msg.ServerId, common.AvatarKind), FormalActorName(charID)); aErr == nil {
							_, _ = a.AskContext[*pbi.AttrSyncReply](reqCtx, aRef, snap)
						}
					}
				}
			case ret.Rpc_LeaveWorld:
				if rep.LeftWorld && msg.BoundCharacterId > 0 {
					a.cancelTimers()
					charID := identity.CharacterID(msg.BoundCharacterId)
					a.notifyAdminPresence(accID, charID, nil, true)
					if pRef, pErr := a.System().ClusterRef(common.PlayerKind, FormalActorName(charID)); pErr == nil {
						_, _ = a.AskContext[*pbi.PlayerFlushReply](reqCtx, pRef, &pbi.PlayerFlush{
							CharacterId: msg.BoundCharacterId,
							Reason:      FlushReasonLeaveWorld,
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
		a.notifyAdminPresence(accID, charID, a.online.State(accID), false)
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
		spawner := &grainWorldSpawner{actor: a, worldID: a.serverID}
		released := a.online.SweepExpired(reqCtx, spawner)
		if len(released) > 0 {
			a.cancelTimers()
			for _, cid := range released {
				a.notifyAdminPresence(identity.AccountID(msg.AccountId), cid, nil, true)
				if pRef, err := a.System().ClusterRef(common.PlayerKind, FormalActorName(cid)); err == nil {
					_, _ = a.AskContext[*pbi.PlayerFlushReply](reqCtx, pRef, &pbi.PlayerFlush{
						CharacterId: int64(cid),
						Reason:      FlushReasonSessionExpired,
					})
				}
			}
		}

	case *pbi.AccountForceEvict:
		accID := identity.AccountID(msg.AccountId)
		a.cancelTimers()
		if st, ok := a.online.ForceEvict(accID); ok {
			a.notifyAdminPresence(accID, st.CharacterID, nil, true)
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
	actor   *accountActor
	worldID string
}

func (g *grainWorldSpawner) EnterWorld(ctx context.Context, charID identity.CharacterID, speedCm uint32, connGen int64, spawn SpawnTarget) (*ret.Move_Reply, error) {
	worldID := spawn.WorldID
	if worldID == "" {
		worldID = g.worldID
	}
	ref, err := g.actor.System().ClusterRef(common.WorldScopedKind(worldID, common.AvatarKind), FormalActorName(charID))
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
	ref, err := g.actor.System().ClusterRef(common.WorldScopedKind(g.worldID, common.AvatarKind), FormalActorName(charID))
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
