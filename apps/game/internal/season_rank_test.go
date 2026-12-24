package internal

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func TestD05SeasonRankArankReportDedupAndTopOrdering(t *testing.T) {
	addr := os.Getenv("GRAIN_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set GRAIN_TEST_REDIS_ADDR for arank season rank test")
	}
	pool := &redis.Pool{
		MaxIdle: 2,
		DialContext: func(ctx context.Context) (redis.Conn, error) {
			return redis.DialContext(ctx, "tcp", addr)
		},
	}
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prefix := "grain_test_season_" + primitive.NewObjectID().Hex()
	board, err := newBoard(ctx, pool, prefix)
	if err != nil {
		t.Fatalf("newBoard failed: %v", err)
	}
	svc := NewSeasonRankService(board)

	// 1. Duplicate reportID is deduplicated idempotently.
	score1, app1, err := svc.ReportScore(ctx, "rep-1", 1001, 50)
	if err != nil || !app1 || score1 != 50 {
		t.Fatalf("first report failed: score=%d applied=%v err=%v", score1, app1, err)
	}
	score1Dup, app1Dup, err := svc.ReportScore(ctx, "rep-1", 1001, 50)
	if err != nil || app1Dup || score1Dup != 50 {
		t.Fatalf("duplicate report not deduped: score=%d applied=%v err=%v", score1Dup, app1Dup, err)
	}

	// 2. Subsequent reports accumulate score and order Top descending via arank v1.0.1.
	if score2, app2, err := svc.ReportScore(ctx, "rep-2", 1002, 120); err != nil || !app2 || score2 != 120 {
		t.Fatalf("report 1002 failed: score=%d applied=%v err=%v", score2, app2, err)
	}
	if score1Next, app1Next, err := svc.ReportScore(ctx, "rep-3", 1001, 90); err != nil || !app1Next || score1Next != 140 {
		t.Fatalf("second report 1001 failed: score=%d applied=%v err=%v", score1Next, app1Next, err)
	}

	top, err := svc.Top(ctx, 10)
	if err != nil {
		t.Fatalf("Top failed: %v", err)
	}
	if len(top) != 2 || top[0].CharacterID != 1001 || top[0].Score != 140 || top[0].Rank != 1 ||
		top[1].CharacterID != 1002 || top[1].Score != 120 || top[1].Rank != 2 {
		t.Fatalf("unexpected arank season standings: %+v", top)
	}
}
