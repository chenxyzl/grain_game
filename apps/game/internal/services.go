package internal

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/chenxyzl/grain"
	"github.com/gomodule/redigo/redis"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/mongo_helper"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"rank"
)

type Services struct {
	client     *mongo.Client
	pool       *redis.Pool
	board      *rank.Service
	players    *mongo.Collection // legacy guests only
	characters *mongo.Collection
	charStore  CharacterStore
	online     *OnlineSessionManager
	gameplay   *GameplayHub
	publish    func(msg proto.Message)
}

func OpenServices() (*Services, error) {
	uri, user, password := config.Mongo()
	addr, ru, rp := config.Redis()
	if uri == "" || addr == "" {
		return nil, errors.New("MongoDB and Redis configuration required")
	}
	opts := options.Client().ApplyURI(uri)
	if user != "" {
		opts.SetAuth(options.Credential{Username: user, Password: password, AuthSource: "admin"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, opts)
	if err != nil {
		return nil, errors.New("invalid MongoDB configuration")
	}
	app := config.Get().GetApp()
	charCol := client.Database(app).Collection("character")
	s := &Services{
		client:     client,
		players:    client.Database(app).Collection("player"),
		characters: charCol,
		charStore:  NewMongoCharacterStore(charCol),
		online:     NewOnlineSessionManager(OnlineOptions{}),
	}
	s.pool = &redis.Pool{MaxIdle: 3, MaxActive: 10, IdleTimeout: time.Minute, Dial: func() (redis.Conn, error) {
		return redis.Dial("tcp", addr, redis.DialUsername(ru), redis.DialPassword(rp), redis.DialConnectTimeout(time.Second), redis.DialReadTimeout(time.Second), redis.DialWriteTimeout(time.Second))
	}}
	if err := client.Ping(ctx, nil); err != nil {
		s.Close()
		return nil, mongo_helper.FormatPingError(err)
	}
	if err := ensureCharacterIndexes(ctx, charCol); err != nil {
		s.Close()
		return nil, err
	}
	mailStore, err := NewMongoMailStore(ctx, client.Database(app))
	if err != nil {
		s.Close()
		return nil, err
	}
	mailSvc := NewMailService(mailStore, MailServiceOptions{
		OnNewMail: func(toUID uint64, notify *ret.NewMailNotify) {
			if s.publish == nil {
				return
			}
			if raw, mErr := proto.Marshal(notify); mErr == nil {
				s.publish(&pbi.DirectPush{
					RecipientCharId: int64(toUID),
					RpcId:           int32(ret.Rpc_NewMail),
					Data:            raw,
				})
			}
		},
	})
	s.gameplay = NewGameplayHub(mailSvc)
	s.board, err = newBoard(s.pool, app)
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

const attendanceBoard = 1

func newBoard(pool *redis.Pool, app string) (*rank.Service, error) {
	return rank.New(rank.Options{GetConn: pool.Get, KeyPrefix: app + ":rank", Configs: func() ([]rank.Config, error) {
		return []rank.Config{{ID: attendanceBoard, ZoneTag: "global", MaxRank: 100}}, nil
	}})
}

func (s *Services) Close() {
	if s.gameplay != nil {
		s.gameplay.Close()
	}
	_ = s.pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.client.Disconnect(ctx)
}

// AttachSystem binds the Grain system so Mail/Gameplay services can publish DirectPush notifications
// and push real-time NPC HP/death/respawn & PvP target HP updates to World.
func (s *Services) AttachSystem(sys *grain.System) {
	if sys == nil {
		return
	}
	s.publish = func(msg proto.Message) {
		sys.PublishGlobal(msg)
	}
	if s.gameplay != nil {
		s.gameplay.SetWorldSyncers(
			func(npcID uint64, hp, maxHP int32, dead bool) {
				if ref, err := sys.ClusterRef(common.NPCKind, strconv.FormatUint(npcID, 10)); err == nil {
					ref.Tell(&pbi.NPCSync{Uid: npcID, Hp: hp, MaxHp: maxHP, Dead: dead})
				}
			},
			func(ctx context.Context, charID identity.CharacterID) {
				pRef, pErr := sys.ClusterRef(common.PlayerKind, FormalActorName(charID))
				if pErr != nil {
					return
				}
				if snap, sErr := grain.Ask[*pbi.AttrSnapshot](ctx, pRef, &pbi.AttrPullRequest{Uid: uint64(charID)}); sErr == nil && snap != nil {
					if aRef, aErr := sys.ClusterRef(common.AvatarKind, FormalActorName(charID)); aErr == nil {
						aRef.Tell(snap)
					}
				}
			},
		)
		s.gameplay.SetPlayerTeleporter(func(ctx context.Context, charID identity.CharacterID, x, y int32, snap *pbi.AttrSnapshot) (*ret.Move_Reply, error) {
			ref, err := sys.ClusterRef(common.AvatarKind, FormalActorName(charID))
			if err != nil {
				return nil, err
			}
			msg := &pbi.SceneMove{
				Uid:      uint64(charID),
				Input:    &ret.Move_Request{},
				Revision: 1,
				SpeedCm:  600,
				HasSpawn: true,
				SpawnX:   x,
				SpawnY:   y,
				Teleport: true,
			}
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
			return grain.Ask[*ret.Move_Reply](ctx, ref, msg)
		})
	}
}

// StartOnlineSweeper periodically evicts expired reconnect grace windows and session leases from World.
func (s *Services) StartOnlineSweeper(ctx context.Context, sys interface {
	ClusterRef(kind, name string) (grain.ActorRef, error)
}) func() {
	if s.online == nil || sys == nil {
		return func() {}
	}
	return s.online.StartSweeper(ctx, 5*time.Second, &systemLeaveSpawner{sys: sys})
}

type systemLeaveSpawner struct {
	sys interface {
		ClusterRef(kind, name string) (grain.ActorRef, error)
	}
}

func (w *systemLeaveSpawner) EnterWorld(context.Context, identity.CharacterID, uint32, int64, SpawnTarget) (*ret.Move_Reply, error) {
	return nil, errors.New("not supported")
}

func (w *systemLeaveSpawner) LeaveWorld(ctx context.Context, charID identity.CharacterID, connGen int64) error {
	if pRef, pErr := w.sys.ClusterRef(common.PlayerKind, FormalActorName(charID)); pErr == nil {
		_, _ = grain.Ask[*pbi.PlayerFlushReply](ctx, pRef, &pbi.PlayerFlush{
			CharacterId: int64(charID),
			Reason:      "session_expired",
		})
	}
	ref, err := w.sys.ClusterRef(common.AvatarKind, FormalActorName(charID))
	if err != nil {
		return err
	}
	ref.Tell(&pbi.SceneLeave{Uid: uint64(charID), ConnGen: connGen})
	return nil
}
