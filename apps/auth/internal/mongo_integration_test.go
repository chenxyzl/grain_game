package internal

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"grain_game/apps/shared/security"
)

func TestMongoStoreIntegration(t *testing.T) {
	uri := os.Getenv("GRAIN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("set GRAIN_TEST_MONGO_URI for isolated MongoDB auth store test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())

	dbName := "grain_test_auth_" + primitive.NewObjectID().Hex()
	defer func() {
		if err := client.Database(dbName).Drop(ctx); err != nil {
			t.Error(err)
		}
	}()

	store, err := NewMongoStore(ctx, client, dbName)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(store, NewMemoryRateLimiter(), ServiceOptions{Argon2: fastArgon2(), Tickets: NewMemoryTicketStore()})

	acc, err := svc.Register(ctx, "MongoUser", "StrongPass123!", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Register(ctx, "mongouser", "StrongPass123!", "127.0.0.1"); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("expected duplicate error, got %v", err)
	}
	res, err := svc.Login(ctx, "mongouser", "StrongPass123!", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ValidateSession(ctx, res.SessionToken); err != nil {
		t.Fatal(err)
	}
	if err := svc.BanAccount(ctx, acc.ID, "audit", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ValidateSession(ctx, res.SessionToken); err == nil {
		t.Fatal("expected revoked session after ban")
	}
	if err := svc.UnbanAccount(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(ctx, "MongoUser", "StrongPass123!", "127.0.0.1"); err != nil {
		t.Fatalf("expected login after unban: %v", err)
	}
}

func TestRedisRateLimiterIntegration(t *testing.T) {
	addr := os.Getenv("GRAIN_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set GRAIN_TEST_REDIS_ADDR for isolated Redis rate limiter test")
	}
	pool := &redis.Pool{
		MaxIdle: 2,
		Dial: func() (redis.Conn, error) {
			return redis.Dial("tcp", addr)
		},
	}
	defer pool.Close()

	prefix := "grain_test_rl_" + primitive.NewObjectID().Hex()
	rl := security.NewRedisRateLimiter(pool, prefix, ErrStoreUnavailable, false)
	ctx := context.Background()
	if err := rl.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		ok, _, err := rl.Allow(ctx, "k1", 2, 2*time.Second, time.Now())
		if err != nil || !ok {
			t.Fatalf("attempt %d expected allowed, ok=%v err=%v", i, ok, err)
		}
	}
	ok, retry, err := rl.Allow(ctx, "k1", 2, 2*time.Second, time.Now())
	if err != nil || ok || retry <= 0 {
		t.Fatalf("expected rate limited with positive retry, ok=%v retry=%v err=%v", ok, retry, err)
	}
}
