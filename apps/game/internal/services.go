package internal

import (
	"context"
	"errors"
	"time"

	"github.com/gomodule/redigo/redis"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"grain_game/apps/shared/config"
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
	if client.Ping(ctx, nil) != nil {
		s.Close()
		return nil, errors.New("MongoDB ping failed")
	}
	if err := ensureCharacterIndexes(ctx, charCol); err != nil {
		s.Close()
		return nil, err
	}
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
	_ = s.pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.client.Disconnect(ctx)
}
