package internal

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"grain_game/apps/shared/security"
)

func TestTicketLifecycleConcurrentConsumeAndSecurity(t *testing.T) {
	const adminSecret = "Adm1n-Ticket-Secret"
	const internalSecret = "Int3rnal-Gate-Secret"
	tickets := NewMemoryTicketStore()
	store := NewMemoryStore()
	limiter := NewMemoryRateLimiter()
	clock := &testClock{now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	logBuf := &lockedBuffer{}
	logger := newTestTextLogger(logBuf)

	svc := NewService(store, limiter, ServiceOptions{
		SessionTTL: 2 * time.Hour,
		TicketTTL:  30 * time.Second,
		Argon2:     fastArgon2(),
		Tickets: tickets,
		Directory: NewStaticGateDirectory(map[string]string{
			"s1": "wss://127.0.0.1:8444/ws",
			"s2": "wss://127.0.0.1:8445/ws",
		}),
		Now:    clock.Now,
		Logger: logger,
	})
	srv := startTLSHandler(t, NewHTTPServer(svc, adminSecret, logger).WithInternalToken(internalSecret).Handler())
	client := srv.Client()

	// List servers (public metadata only, never raw Gate addresses)
	resp, raw := doJSON(t, client, http.MethodGet, srv.URL+"/v1/servers", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"s1"`) || !strings.Contains(string(raw), `"s2"`) {
		t.Fatalf("unexpected servers list: %d %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), "127.0.0.1") || strings.Contains(string(raw), "8444") {
		t.Fatalf("servers list leaked raw Gate URL: %s", raw)
	}

	// Register + login
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/accounts", map[string]string{"username": "ticket_user", "password": "TicketPassword123!"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register failed: %d", resp.StatusCode)
	}
	resp, raw = doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "ticket_user", "password": "TicketPassword123!"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %d", resp.StatusCode)
	}
	var loginOut LoginResult
	_ = json.Unmarshal(raw, &loginOut)
	authHdr := map[string]string{"Authorization": "Bearer " + loginOut.SessionToken}
	intHdr := map[string]string{"X-Internal-Token": internalSecret}

	// Unknown server rejected
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/tickets", map[string]string{"serverId": "unknown"}, authHdr)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown server, got %d", resp.StatusCode)
	}

	// Issue ticket for s1
	issue := func(serverID string) IssueTicketResult {
		r, b := doJSON(t, client, http.MethodPost, srv.URL+"/v1/tickets", map[string]string{"serverId": serverID}, authHdr)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("issue ticket failed: %d %s", r.StatusCode, b)
		}
		var out IssueTicketResult
		_ = json.Unmarshal(b, &out)
		return out
	}

	t1 := issue("s1")
	if t1.Ticket == "" || t1.Transport != "ws" || t1.Endpoint != "wss://127.0.0.1:8444/ws" {
		t.Fatalf("unexpected ticket result: %+v", t1)
	}

	// Internal endpoint requires internal token
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/internal/tickets/consume", map[string]string{"ticket": t1.Ticket, "serverId": "s1"}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without internal token, got %d", resp.StatusCode)
	}

	// Concurrent consume of same ticket -> ONLY ONE succeeds
	var okCount atomic.Int32
	var rejectCount atomic.Int32
	var connGen atomic.Int64
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, b := doJSON(t, client, http.MethodPost, srv.URL+"/v1/internal/tickets/consume", map[string]string{"ticket": t1.Ticket, "serverId": "s1"}, intHdr)
			switch r.StatusCode {
			case http.StatusOK:
				var c ConsumedTicket
				_ = json.Unmarshal(b, &c)
				connGen.Store(c.ConnGen)
				okCount.Add(1)
			case http.StatusUnauthorized:
				rejectCount.Add(1)
			default:
				t.Errorf("unexpected status %d: %s", r.StatusCode, b)
			}
		}()
	}
	wg.Wait()
	if okCount.Load() != 1 || rejectCount.Load() != 15 || connGen.Load() != 1 {
		t.Fatalf("concurrent consume invariant violated: ok=%d reject=%d gen=%d", okCount.Load(), rejectCount.Load(), connGen.Load())
	}

	// Wrong server rejected with 403 AND consumes ticket so replay on right server also fails
	t2 := issue("s1")
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/internal/tickets/consume", map[string]string{"ticket": t2.Ticket, "serverId": "s2"}, intHdr)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong server, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/internal/tickets/consume", map[string]string{"ticket": t2.Ticket, "serverId": "s1"}, intHdr)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replay after wrong-server attempt, got %d", resp.StatusCode)
	}

	// Expired ticket rejected with 401
	t3 := issue("s1")
	clock.Advance(31 * time.Second)
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/internal/tickets/consume", map[string]string{"ticket": t3.Ticket, "serverId": "s1"}, intHdr)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired ticket, got %d", resp.StatusCode)
	}

	// Session revoked after ticket issued -> consume fails with 401
	t4 := issue("s1")
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/logout", nil, authHdr)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout failed: %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/internal/tickets/consume", map[string]string{"ticket": t4.Ticket, "serverId": "s1"}, intHdr)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when session revoked before consume, got %d", resp.StatusCode)
	}

	// Ticket store unavailable -> 503
	tickets.SetUnavailable(true)
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/healthz", nil, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 healthz when ticket store down, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/internal/tickets/consume", map[string]string{"ticket": "abc", "serverId": "s1"}, intHdr)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 consume when ticket store down, got %d", resp.StatusCode)
	}

	// Verify no raw ticket leaked into logs
	logs := logBuf.String()
	for _, secret := range []string{t1.Ticket, t2.Ticket, t3.Ticket, t4.Ticket, internalSecret} {
		if strings.Contains(logs, secret) {
			t.Fatalf("ticket/internal secret leaked into logs: %q", secret)
		}
	}
}

func TestRedisTicketStoreIntegration(t *testing.T) {
	addr := os.Getenv("GRAIN_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set GRAIN_TEST_REDIS_ADDR for isolated Redis ticket store test")
	}
	pool := &redis.Pool{
		MaxIdle: 4,
		Dial:    func() (redis.Conn, error) { return redis.Dial("tcp", addr) },
	}
	defer pool.Close()

	store := NewRedisTicketStore(pool, "grain_test_ticket_"+primitive.NewObjectID().Hex())
	ctx := context.Background()
	now := time.Now().UTC()
	hash := security.HashSHA256Hex("redis-one-time-ticket")
	if err := store.StoreTicket(ctx, &Ticket{
		TicketHash:   hash,
		AccountID:    42,
		SessionID:    "sess_redis_1",
		TokenVersion: 1,
		ServerID:     "s1",
		ExpiresAt:    now.Add(10 * time.Second),
		CreatedAt:    now,
	}, 10*time.Second); err != nil {
		t.Fatal(err)
	}

	var okCount atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tk, err := store.ConsumeTicket(ctx, hash, now); err == nil && tk.AccountID == 42 {
				okCount.Add(1)
			}
		}()
	}
	wg.Wait()
	if okCount.Load() != 1 {
		t.Fatalf("expected atomic Redis consume to succeed once, got %d", okCount.Load())
	}
}
