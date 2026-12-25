package internal

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/chenxyzl/arank"
	"github.com/chenxyzl/grain"
	"github.com/gomodule/redigo/redis"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/mongo_helper"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type Services struct {
	client         *mongo.Client
	pool           *redis.Pool
	board          *arank.Service
	players        *mongo.Collection // legacy guests only
	characters     *mongo.Collection
	charStore      CharacterStore
	schedulerStore SchedulerStore
	transferStore  TransferStore
	gameplay       *GameplayHub
	offlineInbox   *OfflineInboxService
	onlineChars    sync.Map // identity.CharacterID -> int64 (leaseUntilUnix; 0 means unbounded until offline)
	sys            *grain.System
	publish        func(msg proto.Message)
}

// MarkCharOnline records a character's active online lease in the lock-free node presence cache.
func (s *Services) MarkCharOnline(charID identity.CharacterID, leaseUntilUnix int64) {
	if s == nil || charID <= 0 {
		return
	}
	if _, loaded := s.onlineChars.Swap(charID, leaseUntilUnix); !loaded {
		metrics.OnlinePlayers.Inc()
	}
}

// MarkCharOffline removes a character from the lock-free node presence cache.
func (s *Services) MarkCharOffline(charID identity.CharacterID) {
	if s == nil || charID <= 0 {
		return
	}
	if _, loaded := s.onlineChars.LoadAndDelete(charID); loaded {
		metrics.OnlinePlayers.Dec()
	}
}

// Ping verifies MongoDB and Redis connectivity for /readyz readiness probes.
func (s *Services) Ping(ctx context.Context) error {
	if s == nil {
		return errors.New("services not initialized")
	}
	if s.client != nil {
		if err := s.client.Ping(ctx, nil); err != nil {
			return err
		}
	}
	if s.pool != nil {
		conn, err := s.pool.GetContext(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		if _, err := conn.Do("PING"); err != nil {
			return err
		}
	}
	return nil
}

// IsCharOnline reports whether charID is currently known to be online (lock-free O(1) read).
func (s *Services) IsCharOnline(charID identity.CharacterID) bool {
	if s == nil || charID <= 0 {
		return false
	}
	raw, ok := s.onlineChars.Load(charID)
	if !ok {
		return false
	}
	leaseUntil, _ := raw.(int64)
	if leaseUntil > 0 && time.Now().UTC().Unix() >= leaseUntil {
		s.onlineChars.Delete(charID)
		return false
	}
	return true
}

func (s *Services) mailService() *MailService {
	if s == nil || s.gameplay == nil {
		return nil
	}
	return s.gameplay.Mail()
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
	}
	s.pool = &redis.Pool{MaxIdle: 3, MaxActive: 10, IdleTimeout: time.Minute, DialContext: func(ctx context.Context) (redis.Conn, error) {
		return redis.DialContext(ctx, "tcp", addr, redis.DialUsername(ru), redis.DialPassword(rp), redis.DialConnectTimeout(time.Second), redis.DialReadTimeout(time.Second), redis.DialWriteTimeout(time.Second))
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
	inboxStore, err := NewMongoOfflineInboxStore(ctx, client.Database(app))
	if err != nil {
		s.Close()
		return nil, err
	}
	schedStore, err := NewMongoSchedulerStore(ctx, client.Database(app))
	if err != nil {
		s.Close()
		return nil, err
	}
	s.schedulerStore = schedStore
	offlineInbox, err := NewOfflineInboxService(inboxStore, OfflineInboxOptions{})
	if err != nil {
		s.Close()
		return nil, err
	}
	s.offlineInbox = offlineInbox
	transferStore, err := NewMongoTransferStore(ctx, client.Database(app))
	if err != nil {
		s.Close()
		return nil, err
	}
	s.transferStore = transferStore
	mailSvc := NewMailService(mailStore, MailServiceOptions{
		IsRecipientOnline: func(toUID uint64) bool {
			return s.IsCharOnline(identity.CharacterID(toUID))
		},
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
	s.board, err = newBoard(ctx, s.pool, app)
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

const (
	attendanceBoard = 1
	seasonBoard     = 2
)

func newBoard(ctx context.Context, pool *redis.Pool, app string) (*arank.Service, error) {
	return arank.New(ctx, arank.Options{GetConn: pool.GetContext, KeyPrefix: app + ":rank", Configs: func() ([]arank.Config, error) {
		return []arank.Config{
			{ID: attendanceBoard, ZoneTag: "global", MaxRank: 100},
			{ID: seasonBoard, ZoneTag: "global", MaxRank: 100},
		}, nil
	}})
}

func (s *Services) NewSeasonRankActor() grain.Actor {
	return NewSeasonRankActor(s.board, s.mailService())
}

// NewSchedulerActor constructs the cluster-wide singleton SchedulerActor wired with built-in
// periodic tasks (e.g. weekly season leaderboard settlement).
func (s *Services) NewSchedulerActor() grain.Actor {
	return NewSchedulerActor(s.schedulerStore, gameclock.Default(), ScheduledTask{
		Name:           TaskNameSeasonWeeklySettle,
		Kind:           ScheduleKindWeekly,
		CatchUpOnStart: false,
		Run: func(ctx context.Context, cycleKey string) (string, error) {
			if s.sys == nil {
				return "", errors.New("grain system not attached")
			}
			ref, err := s.sys.ClusterRef(common.SeasonRankKind, common.SeasonRankSingletonName)
			if err != nil {
				return "", err
			}
			rep, err := grain.Ask[*pbi.SeasonSettleReply](ctx, ref, &pbi.SeasonSettle{
				CycleKey: cycleKey,
				TopLimit: maxSeasonLimit,
			})
			if err != nil {
				return "", err
			}
			if rep == nil || !rep.Ok {
				msg := "season settle failed"
				if rep != nil && rep.Msg != "" {
					msg = rep.Msg
				}
				return "", errors.New(msg)
			}
			return fmt.Sprintf("settled=%d", rep.SettledCount), nil
		},
	})
}

func (s *Services) Close() {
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
	s.sys = sys
	s.publish = func(msg proto.Message) {
		sys.PublishGlobal(msg)
	}
	if s.gameplay != nil {
		s.gameplay.AttachSystem(sys)
		s.gameplay.SetPlayerDamageNotifier(func(ctx context.Context, worldID string, charID identity.CharacterID) {
			pRef, pErr := sys.ClusterRef(common.PlayerKind, FormalActorName(charID))
			if pErr != nil {
				return
			}
			if snap, sErr := grain.Ask[*pbi.AttrSnapshot](ctx, pRef, &pbi.AttrPullRequest{Uid: uint64(charID)}); sErr == nil && snap != nil {
				if aRef, aErr := sys.ClusterRef(common.WorldScopedKind(worldID, common.AvatarKind), FormalActorName(charID)); aErr == nil {
					aRef.Tell(snap)
				}
			}
		})
		s.gameplay.SetPlayerTeleporter(func(ctx context.Context, worldID string, charID identity.CharacterID, x, y int32, snap *pbi.AttrSnapshot) (*ret.Move_Reply, error) {
			ref, err := sys.ClusterRef(common.WorldScopedKind(worldID, common.AvatarKind), FormalActorName(charID))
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
