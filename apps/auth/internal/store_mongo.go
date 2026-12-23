package internal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gomodule/redigo/redis"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/mongo_helper"
)

// MongoStore persists Auth accounts and sessions in MongoDB.
type MongoStore struct {
	client   *mongo.Client
	accounts *mongo.Collection
	sessions *mongo.Collection
}

// NewMongoStore initializes collections and unique/TTL indexes on the given database.
func NewMongoStore(ctx context.Context, client *mongo.Client, dbName string) (*MongoStore, error) {
	db := client.Database(dbName)
	s := &MongoStore{
		client:   client,
		accounts: db.Collection("account"),
		sessions: db.Collection("auth_session"),
	}
	if err := s.ensureIndexes(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *MongoStore) ensureIndexes(ctx context.Context) error {
	_, err := s.accounts.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "usernameLower", Value: 1}},
		Options: options.Index().SetUnique(true).SetName("uniq_username_lower"),
	})
	if err != nil {
		return fmt.Errorf("create account index: %w", err)
	}
	_, err = s.sessions.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "tokenHash", Value: 1}},
			Options: options.Index().SetUnique(true).SetName("uniq_token_hash"),
		},
		{
			Keys:    bson.D{{Key: "sessionId", Value: 1}},
			Options: options.Index().SetUnique(true).SetName("uniq_session_id"),
		},
		{
			Keys:    bson.D{{Key: "accountId", Value: 1}},
			Options: options.Index().SetName("idx_session_account"),
		},
		{
			Keys:    bson.D{{Key: "expiresAt", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(0).SetName("ttl_session_expires"),
		},
	})
	if err != nil {
		return fmt.Errorf("create session indexes: %w", err)
	}
	return nil
}

func (s *MongoStore) Ping(ctx context.Context) error {
	if err := s.client.Ping(ctx, nil); err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

func (s *MongoStore) CreateAccount(ctx context.Context, usernameLower, displayName, passwordHash string, now time.Time) (*Account, error) {
	for range 3 {
		id, err := GenerateAccountID()
		if err != nil {
			return nil, err
		}
		acc := &Account{
			ID:            id,
			Username:      displayName,
			UsernameLower: usernameLower,
			PasswordHash:  passwordHash,
			Status:        AccountStatusActive,
			TokenVersion:  1,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		_, err = s.accounts.InsertOne(ctx, acc)
		if mongo.IsDuplicateKeyError(err) {
			// Distinguish username collision from extremely rare _id collision.
			existing := s.accounts.FindOne(ctx, bson.M{"usernameLower": usernameLower})
			if existing.Err() == nil {
				return nil, ErrUsernameTaken
			}
			continue
		}
		if err != nil {
			return nil, ErrStoreUnavailable
		}
		return acc, nil
	}
	return nil, ErrStoreUnavailable
}

func (s *MongoStore) GetAccountByUsername(ctx context.Context, usernameLower string) (*Account, error) {
	var acc Account
	err := s.accounts.FindOne(ctx, bson.M{"usernameLower": usernameLower}).Decode(&acc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	return &acc, nil
}

func (s *MongoStore) GetAccountByID(ctx context.Context, id identity.AccountID) (*Account, error) {
	var acc Account
	err := s.accounts.FindOne(ctx, bson.M{"_id": id}).Decode(&acc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	return &acc, nil
}

func (s *MongoStore) CreateSession(ctx context.Context, sess *Session) error {
	if _, err := s.sessions.InsertOne(ctx, sess); err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

func (s *MongoStore) GetSessionByTokenHash(ctx context.Context, tokenHash string) (*Session, error) {
	var sess Session
	err := s.sessions.FindOne(ctx, bson.M{"tokenHash": tokenHash}).Decode(&sess)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrSessionNotFound
	}
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	return &sess, nil
}

func (s *MongoStore) GetSessionByID(ctx context.Context, sessionID identity.SessionID) (*Session, error) {
	var sess Session
	err := s.sessions.FindOne(ctx, bson.M{"sessionId": sessionID}).Decode(&sess)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrSessionNotFound
	}
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	return &sess, nil
}

func (s *MongoStore) NextConnGen(ctx context.Context, id identity.AccountID) (int64, error) {
	var acc Account
	err := s.accounts.FindOneAndUpdate(
		ctx,
		bson.M{"_id": id},
		bson.M{"$inc": bson.M{"connGen": 1}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&acc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return 0, ErrAccountNotFound
	}
	if err != nil {
		return 0, ErrStoreUnavailable
	}
	return acc.ConnGen, nil
}

func (s *MongoStore) RevokeSessionByTokenHash(ctx context.Context, tokenHash string, now time.Time) error {
	res, err := s.sessions.UpdateOne(ctx, bson.M{"tokenHash": tokenHash}, bson.M{"$set": bson.M{"revoked": true, "revokedAt": now}})
	if err != nil {
		return ErrStoreUnavailable
	}
	if res.MatchedCount == 0 {
		return ErrSessionNotFound
	}
	return nil
}

func (s *MongoStore) RevokeSessionByID(ctx context.Context, sessionID identity.SessionID, now time.Time) error {
	res, err := s.sessions.UpdateOne(ctx, bson.M{"sessionId": sessionID}, bson.M{"$set": bson.M{"revoked": true, "revokedAt": now}})
	if err != nil {
		return ErrStoreUnavailable
	}
	if res.MatchedCount == 0 {
		return ErrSessionNotFound
	}
	return nil
}

func (s *MongoStore) BanAccount(ctx context.Context, id identity.AccountID, reason string, until *time.Time, now time.Time) error {
	update := bson.M{
		"$set": bson.M{
			"status":    AccountStatusBanned,
			"banReason": reason,
			"updatedAt": now,
		},
		"$inc": bson.M{"tokenVersion": 1},
	}
	if until != nil {
		update["$set"].(bson.M)["banUntil"] = *until
	} else {
		update["$unset"] = bson.M{"banUntil": ""}
	}
	res, err := s.accounts.UpdateOne(ctx, bson.M{"_id": id}, update)
	if err != nil {
		return ErrStoreUnavailable
	}
	if res.MatchedCount == 0 {
		return ErrAccountNotFound
	}
	_, err = s.sessions.UpdateMany(ctx, bson.M{"accountId": id, "revoked": false}, bson.M{"$set": bson.M{"revoked": true, "revokedAt": now}})
	if err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

func (s *MongoStore) UnbanAccount(ctx context.Context, id identity.AccountID, now time.Time) error {
	res, err := s.accounts.UpdateOne(ctx, bson.M{"_id": id}, bson.M{
		"$set":   bson.M{"status": AccountStatusActive, "updatedAt": now},
		"$unset": bson.M{"banReason": "", "banUntil": ""},
	})
	if err != nil {
		return ErrStoreUnavailable
	}
	if res.MatchedCount == 0 {
		return ErrAccountNotFound
	}
	return nil
}

func (s *MongoStore) RevokeAccountSessions(ctx context.Context, id identity.AccountID, now time.Time) error {
	res, err := s.accounts.UpdateOne(ctx, bson.M{"_id": id}, bson.M{
		"$set": bson.M{"updatedAt": now},
		"$inc": bson.M{"tokenVersion": 1},
	})
	if err != nil {
		return ErrStoreUnavailable
	}
	if res.MatchedCount == 0 {
		return ErrAccountNotFound
	}
	_, err = s.sessions.UpdateMany(ctx, bson.M{"accountId": id, "revoked": false}, bson.M{"$set": bson.M{"revoked": true, "revokedAt": now}})
	if err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

func (s *MongoStore) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.client.Disconnect(ctx)
}

var rateLimitScript = redis.NewScript(1, `
local current = redis.call("INCR", KEYS[1])
if current == 1 then
    redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
local ttl = redis.call("PTTL", KEYS[1])
if ttl < 0 then
    redis.call("PEXPIRE", KEYS[1], ARGV[1])
    ttl = tonumber(ARGV[1])
end
return {current, ttl}
`)

// RedisRateLimiter implements fixed-window rate limiting backed by Redis.
type RedisRateLimiter struct {
	pool   *redis.Pool
	prefix string
}

func NewRedisRateLimiter(pool *redis.Pool, prefix string) *RedisRateLimiter {
	return &RedisRateLimiter{pool: pool, prefix: prefix}
}

func (r *RedisRateLimiter) Ping(context.Context) error {
	conn := r.pool.Get()
	defer conn.Close()
	if _, err := redis.String(conn.Do("PING")); err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

func (r *RedisRateLimiter) Allow(_ context.Context, key string, limit int, window time.Duration, _ time.Time) (bool, time.Duration, error) {
	conn := r.pool.Get()
	defer conn.Close()
	res, err := redis.Int64s(rateLimitScript.Do(conn, r.prefix+":"+key, window.Milliseconds()))
	if err != nil || len(res) != 2 {
		return false, 0, ErrStoreUnavailable
	}
	if int(res[0]) > limit {
		return false, time.Duration(res[1]) * time.Millisecond, nil
	}
	return true, 0, nil
}

func (r *RedisRateLimiter) Close() error {
	return r.pool.Close()
}

// OpenStores connects to MongoDB and Redis using private configuration.
func OpenStores() (*MongoStore, *RedisRateLimiter, *RedisTicketStore, error) {
	uri, user, password := config.Mongo()
	addr, ru, rp := config.Redis()
	if uri == "" || addr == "" {
		return nil, nil, nil, errors.New("MongoDB and Redis configuration required for Auth")
	}
	opts := options.Client().ApplyURI(uri)
	if user != "" {
		opts.SetAuth(options.Credential{Username: user, Password: password, AuthSource: "admin"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, opts)
	if err != nil {
		return nil, nil, nil, errors.New("invalid MongoDB configuration")
	}
	if err := client.Ping(ctx, nil); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, nil, nil, mongo_helper.FormatPingError(err)
	}
	app := config.Get().GetApp()
	store, err := NewMongoStore(ctx, client, app)
	if err != nil {
		_ = client.Disconnect(context.Background())
		return nil, nil, nil, err
	}
	pool := &redis.Pool{
		MaxIdle:     3,
		MaxActive:   16,
		IdleTimeout: time.Minute,
		Dial: func() (redis.Conn, error) {
			return redis.Dial("tcp", addr,
				redis.DialUsername(ru),
				redis.DialPassword(rp),
				redis.DialConnectTimeout(time.Second),
				redis.DialReadTimeout(time.Second),
				redis.DialWriteTimeout(time.Second),
			)
		},
	}
	limiter := NewRedisRateLimiter(pool, app+":auth:rl")
	if err := limiter.Ping(ctx); err != nil {
		_ = store.Close()
		_ = limiter.Close()
		return nil, nil, nil, errors.New("Redis ping failed")
	}
	tickets := NewRedisTicketStore(pool, app+":auth:ticket")
	return store, limiter, tickets, nil
}
