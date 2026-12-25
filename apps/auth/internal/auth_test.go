package internal

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/security"
)

func fastArgon2() security.Argon2Params {
	return security.Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newTestTextLogger(buf *lockedBuffer) *slog.Logger {
	return slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func startTLSHandler(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func newTestHTTPSAuth(t *testing.T, adminToken string, opts ServiceOptions) (*httptest.Server, *MemoryStore, *MemoryRateLimiter, *testClock, *lockedBuffer) {
	t.Helper()
	store := NewMemoryStore()
	limiter := NewMemoryRateLimiter()
	clock := &testClock{now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	logBuf := &lockedBuffer{}
	logger := newTestTextLogger(logBuf)

	opts.Argon2 = fastArgon2()
	opts.Now = clock.Now
	opts.Logger = logger
	if opts.Tickets == nil {
		opts.Tickets = NewMemoryTicketStore()
	}
	svc := NewService(store, limiter, opts)
	srv := startTLSHandler(t, NewHTTPServer(svc, adminToken, logger).Handler())
	return srv, store, limiter, clock, logBuf
}

func doJSON(t *testing.T, client *http.Client, method, url string, body any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, data
}

func TestAuthHTTPSLifecycleAndCredentialSafety(t *testing.T) {
	const adminSecret = "Adm1n-Sup3r-Secr3t-Token-Value"
	const userPass = "S3cure-P@ssw0rd-98765"
	srv, store, _, clock, logBuf := newTestHTTPSAuth(t, adminSecret, ServiceOptions{SessionTTL: time.Hour})
	client := srv.Client()

	// Verify HTTPS / TLS 1.2+ transport
	resp, _ := doJSON(t, client, http.MethodGet, srv.URL+"/healthz", nil, nil)
	if resp.StatusCode != http.StatusNoContent || resp.TLS == nil || resp.TLS.Version < tls.VersionTLS12 {
		t.Fatalf("expected HTTPS TLS>=1.2 204 healthz, got status=%d tls=%v", resp.StatusCode, resp.TLS)
	}

	// Reject weak password & bad username
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/accounts", map[string]string{"username": "ab", "password": userPass}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for short username, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/accounts", map[string]string{"username": "Alice_01", "password": "short"}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for short password, got %d", resp.StatusCode)
	}

	// Register account
	resp, raw := doJSON(t, client, http.MethodPost, srv.URL+"/v1/accounts", map[string]string{"username": "Alice_01", "password": userPass}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 register, got %d: %s", resp.StatusCode, raw)
	}
	var regOut struct {
		AccountID identity.AccountID `json:"accountId"`
		Username  string             `json:"username"`
	}
	if err := json.Unmarshal(raw, &regOut); err != nil || regOut.AccountID <= 0 || regOut.Username != "Alice_01" {
		t.Fatalf("unexpected register response: %s", raw)
	}
	if strings.Contains(string(raw), "argon2") || strings.Contains(string(raw), userPass) {
		t.Fatalf("register response leaked credential: %s", raw)
	}

	// Case-insensitive uniqueness enforcement
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/accounts", map[string]string{"username": "alice_01", "password": userPass}, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for duplicate username, got %d", resp.StatusCode)
	}

	// Verify credential storage safety in store
	storedAcc, err := store.GetAccountByID(context.Background(), regOut.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(storedAcc.PasswordHash, "$argon2id$") || strings.Contains(storedAcc.PasswordHash, userPass) {
		t.Fatalf("password hash not properly hashed: %q", storedAcc.PasswordHash)
	}
	if strings.Contains(storedAcc.String(), storedAcc.PasswordHash) || strings.Contains(storedAcc.String(), "argon2id") {
		t.Fatalf("Account.String() leaked hash: %s", storedAcc.String())
	}

	// Wrong password and unknown account both yield generic 401
	respBadPass, rawBadPass := doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "Alice_01", "password": "wrong-password-1"}, nil)
	respUnknown, rawUnknown := doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "NoSuchUser", "password": "wrong-password-1"}, nil)
	if respBadPass.StatusCode != http.StatusUnauthorized || respUnknown.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad login, got %d and %d", respBadPass.StatusCode, respUnknown.StatusCode)
	}
	if string(rawBadPass) != string(rawUnknown) {
		t.Fatalf("error responses differ (enumeration risk): %s vs %s", rawBadPass, rawUnknown)
	}

	// Valid login (case-insensitive username)
	resp, raw = doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "alice_01", "password": userPass}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 login, got %d: %s", resp.StatusCode, raw)
	}
	var loginOut LoginResult
	if err := json.Unmarshal(raw, &loginOut); err != nil || loginOut.SessionToken == "" || loginOut.SessionID == "" || loginOut.AccountID != regOut.AccountID {
		t.Fatalf("unexpected login response: %s", raw)
	}

	// Verify raw session token is NOT stored in plaintext
	if _, err := store.GetSessionByTokenHash(context.Background(), loginOut.SessionToken); err == nil {
		t.Fatal("raw session token must not be stored directly")
	}
	storedSess, err := store.GetSessionByTokenHash(context.Background(), security.HashSHA256Hex(loginOut.SessionToken))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(storedSess.String(), storedSess.TokenHash) || strings.Contains(storedSess.String(), loginOut.SessionToken) {
		t.Fatalf("Session.String() leaked secret: %s", storedSess.String())
	}

	// Validate session succeeds
	authHeader := map[string]string{"Authorization": "Bearer " + loginOut.SessionToken}
	resp, raw = doJSON(t, client, http.MethodGet, srv.URL+"/v1/session", nil, authHeader)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 session check, got %d: %s", resp.StatusCode, raw)
	}

	// Reject credentials passed in URL query parameters
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/v1/session?token="+loginOut.SessionToken, nil, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when token in query, got %d", resp.StatusCode)
	}

	// Logout revokes session
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/logout", nil, authHeader)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 logout, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/v1/session", nil, authHeader)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", resp.StatusCode)
	}

	// Session expiration
	resp, raw = doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "Alice_01", "password": userPass}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("re-login failed: %d", resp.StatusCode)
	}
	var login2 LoginResult
	_ = json.Unmarshal(raw, &login2)
	clock.Advance(61 * time.Minute)
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/v1/session", nil, map[string]string{"Authorization": "Bearer " + login2.SessionToken})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after expiry, got %d", resp.StatusCode)
	}

	// Log redaction check across the entire flow
	logs := logBuf.String()
	for _, secret := range []string{userPass, storedAcc.PasswordHash, loginOut.SessionToken, login2.SessionToken, adminSecret} {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret leaked into logs: %q\nlogs:\n%s", secret, logs)
		}
	}
}

func TestAuthBanUnbanAndRevocation(t *testing.T) {
	const adminSecret = "Adm1n-Token-Ban-Test"
	srv, _, _, clock, logBuf := newTestHTTPSAuth(t, adminSecret, ServiceOptions{SessionTTL: 2 * time.Hour})
	client := srv.Client()

	resp, raw := doJSON(t, client, http.MethodPost, srv.URL+"/v1/accounts", map[string]string{"username": "bob_player", "password": "BobPassword123!"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register failed: %d %s", resp.StatusCode, raw)
	}
	var reg struct {
		AccountID identity.AccountID `json:"accountId"`
	}
	_ = json.Unmarshal(raw, &reg)

	// Create two sessions
	login := func() LoginResult {
		r, b := doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "bob_player", "password": "BobPassword123!"}, nil)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("login failed: %d %s", r.StatusCode, b)
		}
		var out LoginResult
		_ = json.Unmarshal(b, &out)
		return out
	}
	s1 := login()
	s2 := login()

	// Admin auth required
	banURL := fmt.Sprintf("%s/v1/admin/accounts/%d/ban", srv.URL, reg.AccountID)
	resp, _ = doJSON(t, client, http.MethodPost, banURL, map[string]any{"reason": "cheating"}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without admin token, got %d", resp.StatusCode)
	}

	adminHdr := map[string]string{"X-Admin-Token": adminSecret}

	// Revoke single session s1 -> s1 rejected, s2 still valid
	resp, _ = doJSON(t, client, http.MethodPost, fmt.Sprintf("%s/v1/admin/sessions/%s/revoke", srv.URL, s1.SessionID), nil, adminHdr)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke single session failed: %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/v1/session", nil, map[string]string{"Authorization": "Bearer " + s1.SessionToken})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected s1 revoked, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/v1/session", nil, map[string]string{"Authorization": "Bearer " + s2.SessionToken})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected s2 still active, got %d", resp.StatusCode)
	}

	// Temporary ban for 60s -> s2 immediately invalidated and login returns 403
	resp, _ = doJSON(t, client, http.MethodPost, banURL, map[string]any{"reason": "temp", "durationSeconds": 60}, adminHdr)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("ban failed: %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/v1/session", nil, map[string]string{"Authorization": "Bearer " + s2.SessionToken})
	if resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected s2 rejected on ban, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "bob_player", "password": "BobPassword123!"}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 login while banned, got %d", resp.StatusCode)
	}

	// After temporary ban expires, login works again, but old s2 stays revoked
	clock.Advance(61 * time.Second)
	s3 := login()
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/v1/session", nil, map[string]string{"Authorization": "Bearer " + s2.SessionToken})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected old s2 to stay revoked after ban expiry, got %d", resp.StatusCode)
	}

	// Account-wide revoke invalidates s3
	resp, _ = doJSON(t, client, http.MethodPost, fmt.Sprintf("%s/v1/admin/accounts/%d/revoke", srv.URL, reg.AccountID), nil, adminHdr)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke account sessions failed: %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/v1/session", nil, map[string]string{"Authorization": "Bearer " + s3.SessionToken})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected s3 revoked after account revoke, got %d", resp.StatusCode)
	}

	// Permanent ban + explicit unban
	resp, _ = doJSON(t, client, http.MethodPost, banURL, map[string]any{"reason": "perm"}, adminHdr)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("perm ban failed: %d", resp.StatusCode)
	}
	clock.Advance(24 * time.Hour)
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "bob_player", "password": "BobPassword123!"}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 during permanent ban, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodPost, fmt.Sprintf("%s/v1/admin/accounts/%d/unban", srv.URL, reg.AccountID), nil, adminHdr)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("unban failed: %d", resp.StatusCode)
	}
	_ = login()

	if strings.Contains(logBuf.String(), adminSecret) {
		t.Fatal("admin token leaked in logs")
	}
}

func TestAuthRateLimitAndDependencyUnavailable(t *testing.T) {
	srv, store, limiter, clock, _ := newTestHTTPSAuth(t, "", ServiceOptions{
		LoginIPLimit:      3,
		LoginAccountLimit: 2,
		RegisterIPLimit:   2,
		RateWindow:        time.Minute,
	})
	client := srv.Client()

	// Admin endpoints disabled when adminToken is empty
	resp, _ := doJSON(t, client, http.MethodPost, srv.URL+"/v1/admin/accounts/1/ban", nil, map[string]string{"X-Admin-Token": "anything"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when admin token unconfigured, got %d", resp.StatusCode)
	}

	// Register account
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/accounts", map[string]string{"username": "carol", "password": "CarolPassword123!"}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register failed: %d", resp.StatusCode)
	}

	// Login rate limit hits after 2 attempts for same account
	for i := range 2 {
		r, _ := doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "carol", "password": "WrongPassword123!"}, nil)
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i, r.StatusCode)
		}
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "carol", "password": "CarolPassword123!"}, nil)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d header=%q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}

	// Advance window -> login succeeds again
	clock.Advance(61 * time.Second)
	resp, raw := doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "carol", "password": "CarolPassword123!"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after window reset, got %d: %s", resp.StatusCode, raw)
	}
	var loginOut LoginResult
	_ = json.Unmarshal(raw, &loginOut)

	// Store unavailable -> fail closed with 503
	store.SetUnavailable(true)
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/healthz", nil, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 healthz when store down, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "carol", "password": "CarolPassword123!"}, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 login when store down, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/v1/session", nil, map[string]string{"Authorization": "Bearer " + loginOut.SessionToken})
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 session when store down, got %d", resp.StatusCode)
	}
	store.SetUnavailable(false)

	// Rate limiter unavailable -> fail closed with 503
	limiter.SetUnavailable(true)
	resp, _ = doJSON(t, client, http.MethodGet, srv.URL+"/healthz", nil, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 healthz when limiter down, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "carol", "password": "CarolPassword123!"}, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 login when limiter down, got %d", resp.StatusCode)
	}
}

func TestAuthConcurrentRegistrationUniqueness(t *testing.T) {
	srv, _, _, _, _ := newTestHTTPSAuth(t, "", ServiceOptions{RegisterIPLimit: 100})
	client := srv.Client()

	var created atomic.Int32
	var conflict atomic.Int32
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := "RaceUser"
			if i%2 == 1 {
				name = "raceuser"
			}
			resp, _ := doJSON(t, client, http.MethodPost, srv.URL+"/v1/accounts", map[string]string{
				"username": name,
				"password": "RacePassword123!",
			}, nil)
			switch resp.StatusCode {
			case http.StatusCreated:
				created.Add(1)
			case http.StatusConflict:
				conflict.Add(1)
			default:
				t.Errorf("unexpected status %d", resp.StatusCode)
			}
		}(i)
	}
	wg.Wait()
	if created.Load() != 1 || conflict.Load() != 15 {
		t.Fatalf("expected exactly 1 created and 15 conflicts, got created=%d conflict=%d", created.Load(), conflict.Load())
	}
}

func TestRedactLoggerHandler(t *testing.T) {
	var buf lockedBuffer
	base := slog.New(slog.NewTextHandler(&buf, nil))
	logger := security.NewRedactedLogger(base)
	logger.Info("sensitive event",
		"password", "plain-pass",
		"sessionToken", "raw-token-abc",
		"ticket", "raw-ticket-xyz",
		"session_id", "sess_public_123",
		slog.Group("nested", slog.String("authorization", "Bearer secret-jwt")),
	)
	out := buf.String()
	for _, secret := range []string{"plain-pass", "raw-token-abc", "raw-ticket-xyz", "secret-jwt"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked into redacted log: %s", secret, out)
		}
	}
	if !strings.Contains(out, "sess_public_123") || !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("expected public session_id and [REDACTED] marker in log: %s", out)
	}
}
