package internal

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func TestI05AuthLoginQueueFIFOAdmissionAndTicketGating(t *testing.T) {
	store := NewMemoryStore()
	limiter := NewMemoryRateLimiter()
	tickets := NewMemoryTicketStore()
	queue := NewMemoryLoginQueue()
	dir := NewStaticGateDirectory(map[string]string{
		"s1": "wss://gate1.example.com/ws",
	})
	svc := NewService(store, limiter, ServiceOptions{
		Tickets:        tickets,
		Directory:      dir,
		Queue:          queue,
		QueueMaxOnline: 100,
		QueueCapacity:  2,
		QueueTTL:       5 * time.Minute,
	})
	srv := NewHTTPServer(svc, "admin-secret", nil).WithInternalToken("internal-secret")
	h := srv.Handler()

	registerAndLogin := func(username string) string {
		t.Helper()
		ctx := context.Background()
		if _, err := svc.Register(ctx, username, "StrongPass#123", "127.0.0.1"); err != nil {
			t.Fatal(err)
		}
		res, err := svc.Login(ctx, username, "StrongPass#123", "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		return res.SessionToken
	}

	tok1 := registerAndLogin("queue_user_1")
	tok2 := registerAndLogin("queue_user_2")
	tok3 := registerAndLogin("queue_user_3")

	// Server reaches QueueMaxOnline (100/100) -> IssueTicket returns 429 server_queue_required with FIFO position!
	if err := queue.SetActiveCount(context.Background(), "s1", 100); err != nil {
		t.Fatal(err)
	}

	issue := func(tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/tickets", bytes.NewBufferString(`{"serverId":"s1","transport":"ws"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	r1 := issue(tok1)
	if r1.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 queue required for user 1, got %d body=%s", r1.Code, r1.Body.String())
	}
	var q1 map[string]any
	_ = json.Unmarshal(r1.Body.Bytes(), &q1)
	if q1["code"] != "server_queue_required" || int(q1["position"].(float64)) != 1 {
		t.Fatalf("unexpected queue response 1: %+v", q1)
	}

	r2 := issue(tok2)
	if r2.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 queue required for user 2, got %d", r2.Code)
	}
	var q2 map[string]any
	_ = json.Unmarshal(r2.Body.Bytes(), &q2)
	if int(q2["position"].(float64)) != 2 || int(q2["ahead"].(float64)) != 1 {
		t.Fatalf("expected user 2 at position 2 (1 ahead), got %+v", q2)
	}

	// QueueCapacity=2 -> 3rd user gets 503 queue_full!
	r3 := issue(tok3)
	if r3.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 queue_full for user 3, got %d body=%s", r3.Code, r3.Body.String())
	}

	// Poll GET /v1/queue for user 2 -> position 2.
	pollReq := httptest.NewRequest(http.MethodGet, "/v1/queue?serverId=s1", nil)
	pollReq.Header.Set("Authorization", "Bearer "+tok2)
	pollRR := httptest.NewRecorder()
	h.ServeHTTP(pollRR, pollReq)
	if pollRR.Code != http.StatusOK {
		t.Fatalf("GET /v1/queue failed: %d %s", pollRR.Code, pollRR.Body.String())
	}
	var st2 QueueStatus
	_ = json.Unmarshal(pollRR.Body.Bytes(), &st2)
	if !st2.Queued || st2.Position != 2 {
		t.Fatalf("expected user 2 queued at pos 2, got %+v", st2)
	}

	// Admit 1 slot -> user 1 is promoted in FIFO order and receives a real ticket!
	admitted, err := queue.AdmitNext(context.Background(), "s1", 1, time.Minute, time.Now().UTC())
	if err != nil || len(admitted) != 1 {
		t.Fatalf("AdmitNext failed: admitted=%v err=%v", admitted, err)
	}
	r1Admitted := issue(tok1)
	if r1Admitted.Code != http.StatusOK {
		t.Fatalf("expected admitted user 1 to receive 200 ticket, got %d body=%s", r1Admitted.Code, r1Admitted.Body.String())
	}

	// User 2 voluntarily leaves via DELETE /v1/queue.
	delReq := httptest.NewRequest(http.MethodDelete, "/v1/queue?serverId=s1", nil)
	delReq.Header.Set("Authorization", "Bearer "+tok2)
	delRR := httptest.NewRecorder()
	h.ServeHTTP(delRR, delReq)
	if delRR.Code != http.StatusNoContent {
		t.Fatalf("DELETE /v1/queue failed: %d", delRR.Code)
	}
}

func TestRedisLoginQueueIntegration(t *testing.T) {
	addr := os.Getenv("GRAIN_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set GRAIN_TEST_REDIS_ADDR for Redis login queue integration test")
	}
	pool := &redis.Pool{
		MaxIdle: 2,
		DialContext: func(ctx context.Context) (redis.Conn, error) {
			return redis.DialContext(ctx, "tcp", addr)
		},
	}
	defer pool.Close()

	q := NewRedisLoginQueue(pool, "grain_test_queue_"+primitive.NewObjectID().Hex())
	ctx := context.Background()
	now := time.Now().UTC()

	st1, err := q.Enqueue(ctx, "s1", 1001, 10, time.Minute, now)
	if err != nil || !st1.Queued || st1.Position != 1 {
		t.Fatalf("enqueue 1001 failed: %+v err=%v", st1, err)
	}
	st2, err := q.Enqueue(ctx, "s1", 1002, 10, time.Minute, now.Add(time.Millisecond))
	if err != nil || !st2.Queued || st2.Position != 2 {
		t.Fatalf("enqueue 1002 failed: %+v err=%v", st2, err)
	}
	admitted, err := q.AdmitNext(ctx, "s1", 1, time.Minute, now.Add(2*time.Millisecond))
	if err != nil || len(admitted) != 1 || admitted[0] != 1001 {
		t.Fatalf("AdmitNext FIFO mismatch: %+v err=%v", admitted, err)
	}
	ok, err := q.ConsumeAdmission(ctx, "s1", 1001, now.Add(3*time.Millisecond))
	if err != nil || !ok {
		t.Fatalf("ConsumeAdmission first attempt failed: ok=%v err=%v", ok, err)
	}
	okDup, err := q.ConsumeAdmission(ctx, "s1", 1001, now.Add(4*time.Millisecond))
	if err != nil || okDup {
		t.Fatalf("ConsumeAdmission second attempt must return false: ok=%v err=%v", okDup, err)
	}
}
