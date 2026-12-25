package internal

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/identity"
)

type testClient struct {
	t      *testing.T
	base   string
	client *http.Client
	cookie *http.Cookie
	csrf   string
}

func newTestClient(t *testing.T, base string) *testClient {
	return &testClient{t: t, base: base, client: &http.Client{}}
}

func (c *testClient) do(method, path string, body any, headers map[string]string) (*http.Response, []byte) {
	c.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			c.t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, c.base+path, &buf)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	if c.csrf != "" && isMutatingMethod(method) {
		req.Header.Set(csrfHeaderName, c.csrf)
	}
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := c.client.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	for _, ck := range resp.Cookies() {
		if ck.Name == sessionCookieName {
			if ck.MaxAge < 0 {
				c.cookie = nil
			} else {
				c.cookie = ck
			}
		}
	}
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp, out.Bytes()
}

func (c *testClient) login(username, password, totp string) (*http.Response, map[string]any) {
	resp, raw := c.do(http.MethodPost, "/api/auth/login", map[string]string{
		"username": username,
		"password": password,
		"totpCode": totp,
	}, nil)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if resp.StatusCode == http.StatusOK {
		if user, ok := m["user"].(map[string]any); ok {
			if csrf, ok := user["csrfToken"].(string); ok {
				c.csrf = csrf
			}
		}
	}
	return resp, m
}

func setupTestAdminServer(t *testing.T, requireMFA bool) (*httptest.Server, *mockAdminStore, *mockSessionStore, *stubAuthBackend, *stubClusterBackend) {
	t.Helper()
	store := newMockAdminStore()
	sessions := newMockSessionStore()
	limiter := newMockRateLimiter()
	if err := BootstrapAdminStore(context.Background(), store, "superadmin", "InitPass#2026", nil); err != nil {
		t.Fatalf("bootstrap failed: %v", err)
	}
	auth := &stubAuthBackend{
		accounts: map[identity.AccountID]*authclient.AccountSummary{
			1001: {AccountID: 1001, Username: "alice"},
		},
		states: map[string]string{"s1": "online", "s2": "online"},
	}
	cluster := &stubClusterBackend{}
	evLog, err := eventlog.New(eventlog.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("eventlog init: %v", err)
	}
	t.Cleanup(func() { _ = evLog.Close() })

	srv, err := NewServer(ServerOptions{
		Store:                 store,
		Sessions:              sessions,
		Limiter:               limiter,
		Auth:                  auth,
		Cluster:               cluster,
		SessionSecret:         "unit-test-hmac-secret-key",
		SessionIdleTTL:        30 * time.Minute,
		SessionMaxTTL:         8 * time.Hour,
		RequireMFA:            requireMFA,
		ApprovalGoldThreshold: 10000,
		Events:                evLog,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, store, sessions, auth, cluster
}

func TestBootstrapIdempotencyAndOnboardingAndMFA(t *testing.T) {
	ts, store, sessions, _, _ := setupTestAdminServer(t, true)

	// Re-running bootstrap with different credentials MUST NOT overwrite existing super_admin.
	if err := BootstrapAdminStore(context.Background(), store, "superadmin", "HijackPass#9999", nil); err != nil {
		t.Fatalf("second bootstrap should succeed as no-op: %v", err)
	}

	cli := newTestClient(t, ts.URL)
	// Wrong password fails.
	if r, _ := cli.login("superadmin", "HijackPass#9999", ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for overwritten bootstrap password, got %d", r.StatusCode)
	}

	// Unauthenticated access rejected.
	if r, _ := cli.do(http.MethodGet, "/api/ops/overview", nil, nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without session, got %d", r.StatusCode)
	}

	// Initial login succeeds with mustChangePassword=true.
	r, body := cli.login("superadmin", "InitPass#2026", "")
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 login, got %d: %v", r.StatusCode, body)
	}

	// Onboarding gate blocks business API until password is changed.
	if r, raw := cli.do(http.MethodGet, "/api/ops/overview", nil, nil); r.StatusCode != http.StatusPreconditionRequired || !strings.Contains(string(raw), "MUST_CHANGE_PASSWORD") {
		t.Fatalf("expected 428 MUST_CHANGE_PASSWORD, got %d %s", r.StatusCode, string(raw))
	}

	// CSRF protection blocks mutation without token.
	if r, _ := cli.do(http.MethodPost, "/api/auth/change-password", map[string]string{
		"currentPassword": "InitPass#2026",
		"newPassword":     "StrongPass#2026",
	}, map[string]string{csrfHeaderName: ""}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF mismatch, got %d", r.StatusCode)
	}

	// Change password rotates session & CSRF token.
	oldCookie := cli.cookie
	r, raw := cli.do(http.MethodPost, "/api/auth/change-password", map[string]string{
		"currentPassword": "InitPass#2026",
		"newPassword":     "StrongPass#2026",
	}, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 change-password, got %d %s", r.StatusCode, string(raw))
	}
	var cpResp struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.Unmarshal(raw, &cpResp)
	cli.csrf = cpResp.CSRFToken

	// Old session cookie is immediately revoked.
	stale := newTestClient(t, ts.URL)
	stale.cookie = oldCookie
	if r, _ := stale.do(http.MethodGet, "/api/auth/me", nil, nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for revoked old cookie, got %d", r.StatusCode)
	}

	// Since requireMFA=true, business API still returns 428 MFA_REQUIRED until TOTP enrolled.
	if r, raw := cli.do(http.MethodGet, "/api/ops/overview", nil, nil); r.StatusCode != http.StatusPreconditionRequired || !strings.Contains(string(raw), "MFA_REQUIRED") {
		t.Fatalf("expected 428 MFA_REQUIRED, got %d %s", r.StatusCode, string(raw))
	}

	// Enroll TOTP MFA.
	r, raw = cli.do(http.MethodPost, "/api/auth/mfa/setup", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("mfa setup failed: %d %s", r.StatusCode, string(raw))
	}
	var setupResp struct {
		Secret     string `json:"secret"`
		OTPAuthURI string `json:"otpauthUri"`
	}
	_ = json.Unmarshal(raw, &setupResp)
	if setupResp.Secret == "" || !strings.HasPrefix(setupResp.OTPAuthURI, "otpauth://totp/") {
		t.Fatalf("invalid mfa setup response: %+v", setupResp)
	}
	code, err := GenerateTOTPCode(setupResp.Secret, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if r, raw := cli.do(http.MethodPost, "/api/auth/mfa/enable", map[string]string{"code": code}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("mfa enable failed: %d %s", r.StatusCode, string(raw))
	}

	// Now business API succeeds.
	if r, raw := cli.do(http.MethodGet, "/api/ops/overview", nil, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 overview after MFA enrollment, got %d %s", r.StatusCode, string(raw))
	}

	// Fresh login requires valid TOTP code.
	cli2 := newTestClient(t, ts.URL)
	if r, _ := cli2.login("superadmin", "StrongPass#2026", ""); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without TOTP, got %d", r.StatusCode)
	}
	if r, _ := cli2.login("superadmin", "StrongPass#2026", "000000"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 with invalid TOTP, got %d", r.StatusCode)
	}
	if r, _ := cli2.login("superadmin", "StrongPass#2026", code); r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with valid TOTP, got %d", r.StatusCode)
	}

	// Break-glass CLI reset clears MFA, forces password change, and revokes all sessions.
	if _, err := BreakGlassResetPassword(context.Background(), store, sessions, "superadmin", "Recovered#2026!"); err != nil {
		t.Fatalf("break-glass reset failed: %v", err)
	}
	if r, _ := cli2.do(http.MethodGet, "/api/auth/me", nil, nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after break-glass session revocation, got %d", r.StatusCode)
	}
	cli3 := newTestClient(t, ts.URL)
	if r, _ := cli3.login("superadmin", "Recovered#2026!", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 login after break-glass reset, got %d", r.StatusCode)
	}
}

func TestRBACServerScopeAPIKeyAndMakerCheckerConcurrency(t *testing.T) {
	ts, _, _, auth, cluster := setupTestAdminServer(t, false)

	// 1. Super admin logs in and completes initial password change.
	super := newTestClient(t, ts.URL)
	if r, _ := super.login("superadmin", "InitPass#2026", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("superadmin login failed: %d", r.StatusCode)
	}
	r, raw := super.do(http.MethodPost, "/api/auth/change-password", map[string]string{
		"currentPassword": "InitPass#2026",
		"newPassword":     "SuperAdmin#2026!",
	}, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("change-password failed: %d %s", r.StatusCode, string(raw))
	}
	var cp struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.Unmarshal(raw, &cp)
	super.csrf = cp.CSRFToken

	// 2. Super admin creates real-name GM, Ops (scoped to s1), and Approver accounts.
	mustFalse := false
	createUser := func(username, pass string, roles, servers []string) string {
		r, raw := super.do(http.MethodPost, "/api/admin/users", map[string]any{
			"username":           username,
			"displayName":        username,
			"password":           pass,
			"roles":              roles,
			"allowedServers":     servers,
			"mustChangePassword": &mustFalse,
		}, nil)
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create user %s failed: %d %s", username, r.StatusCode, string(raw))
		}
		var u AdminUser
		_ = json.Unmarshal(raw, &u)
		return u.ID
	}
	gmID := createUser("gm_zhang", "GmPass#2026!", []string{RoleGMSenior}, []string{"*"})
	opsID := createUser("ops_li", "OpsPass#2026!", []string{RoleOpsOperator}, []string{"s1"})
	_ = createUser("checker_wang", "CheckPass#2026!", []string{RoleApprover}, []string{"*"})
	_ = opsID

	// 3. RBAC & Server Scope isolation checks.
	gm := newTestClient(t, ts.URL)
	if r, _ := gm.login("gm_zhang", "GmPass#2026!", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("gm login failed: %d", r.StatusCode)
	}
	// GM can read & grant items, but CANNOT manage admin users or runtime config.
	if r, _ := gm.do(http.MethodGet, "/api/gm/accounts?username=alice", nil, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("gm lookup account failed: %d", r.StatusCode)
	}
	if r, _ := gm.do(http.MethodGet, "/api/admin/users", nil, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for GM accessing admin users, got %d", r.StatusCode)
	}
	if r, _ := gm.do(http.MethodPost, "/api/ops/runtime-config", map[string]any{"target": "all"}, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for GM accessing ops runtime-config, got %d", r.StatusCode)
	}

	// Ops scoped to s1 can operate on s1, denied on s2.
	ops := newTestClient(t, ts.URL)
	if r, _ := ops.login("ops_li", "OpsPass#2026!", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("ops login failed: %d", r.StatusCode)
	}
	if r, _ := ops.do(http.MethodPost, "/api/ops/servers/s1/state", map[string]any{"status": "busy", "notice": "peak"}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("ops s1 state update failed: %d", r.StatusCode)
	}
	if r, _ := ops.do(http.MethodPost, "/api/ops/servers/s2/state", map[string]any{"status": "busy", "notice": "peak"}, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for ops accessing out-of-scope s2, got %d", r.StatusCode)
	}

	// 4. Scoped M2M API Key check + revocation.
	r, raw = super.do(http.MethodPost, "/api/admin/api-keys", map[string]any{
		"name":           "ci-monitor",
		"scopes":         []string{PermOpsClusterRead},
		"allowedServers": []string{"s1"},
		"expiresInDays":  7,
	}, nil)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create api key failed: %d %s", r.StatusCode, string(raw))
	}
	var keyResp struct {
		APIKey       AdminAPIKey `json:"apiKey"`
		PlaintextKey string      `json:"plaintextKey"`
	}
	_ = json.Unmarshal(raw, &keyResp)
	if !strings.HasPrefix(keyResp.PlaintextKey, "gak_") {
		t.Fatalf("unexpected api key format: %q", keyResp.PlaintextKey)
	}
	bot := newTestClient(t, ts.URL)
	if r, _ := bot.do(http.MethodGet, "/api/ops/overview", nil, map[string]string{"Authorization": "Bearer " + keyResp.PlaintextKey}); r.StatusCode != http.StatusOK {
		t.Fatalf("scoped api key should read overview, got %d", r.StatusCode)
	}
	if r, _ := bot.do(http.MethodGet, "/api/gm/accounts?username=alice", nil, map[string]string{"Authorization": "Bearer " + keyResp.PlaintextKey}); r.StatusCode != http.StatusForbidden {
		t.Fatalf("scoped api key without player:read must be 403, got %d", r.StatusCode)
	}
	if r, _ := super.do(http.MethodDelete, "/api/admin/api-keys/"+keyResp.APIKey.ID, nil, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("revoke api key failed: %d", r.StatusCode)
	}
	if r, _ := bot.do(http.MethodGet, "/api/ops/overview", nil, map[string]string{"Authorization": "Bearer " + keyResp.PlaintextKey}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked api key must be 401, got %d", r.StatusCode)
	}

	// 5. Maker-Checker approval workflow + concurrent approval single-execution guard.
	// Small gold adjustment (< 10000) executes immediately.
	if r, _ := gm.do(http.MethodPost, "/api/gm/characters/9001/gold", map[string]any{"delta": 500, "reason": "small_fix"}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("small gold adjustment should execute directly, got %d", r.StatusCode)
	}
	if cluster.goldExecs.Load() != 1 {
		t.Fatalf("expected 1 gold execution, got %d", cluster.goldExecs.Load())
	}

	// Large gold adjustment (>= 10000) enters Maker-Checker pending queue (202 Accepted).
	r, raw = gm.do(http.MethodPost, "/api/gm/characters/9001/gold", map[string]any{"delta": 50000, "reason": "vip_compensation"}, nil)
	if r.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 approval required for large gold, got %d %s", r.StatusCode, string(raw))
	}
	var apprResp struct {
		ApprovalRequired bool           `json:"approvalRequired"`
		Ticket           ApprovalTicket `json:"ticket"`
	}
	_ = json.Unmarshal(raw, &apprResp)
	if !apprResp.ApprovalRequired || apprResp.Ticket.Status != ApprovalPending {
		t.Fatalf("unexpected approval ticket response: %+v", apprResp)
	}
	// Has NOT executed yet.
	if cluster.goldExecs.Load() != 1 {
		t.Fatalf("high-risk gold should not execute before approval, got %d", cluster.goldExecs.Load())
	}

	// Self-approval by requester (even if granted approval_review) is forbidden.
	r, raw = super.do(http.MethodPost, "/api/gm/mails/global", map[string]any{"serverId": "s1", "title": "Global", "gold": 500, "reason": "event"}, nil)
	if r.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 for global mail, got %d %s", r.StatusCode, string(raw))
	}
	var globalAppr struct {
		Ticket ApprovalTicket `json:"ticket"`
	}
	_ = json.Unmarshal(raw, &globalAppr)
	if r, _ := super.do(http.MethodPost, "/api/admin/approvals/"+globalAppr.Ticket.ID+"/approve", map[string]string{"comment": "self"}, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 self-approval block, got %d", r.StatusCode)
	}

	// Concurrent approval by a separate checker guarantees exactly-once execution!
	checker := newTestClient(t, ts.URL)
	if r, _ := checker.login("checker_wang", "CheckPass#2026!", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("checker login failed: %d", r.StatusCode)
	}
	var wg sync.WaitGroup
	var okCount, conflictCount atomic.Int32
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cl := newTestClient(t, ts.URL)
			cl.cookie = checker.cookie
			cl.csrf = checker.csrf
			resp, _ := cl.do(http.MethodPost, "/api/admin/approvals/"+apprResp.Ticket.ID+"/approve", map[string]string{"comment": "verified"}, nil)
			switch resp.StatusCode {
			case http.StatusOK:
				okCount.Add(1)
			case http.StatusConflict:
				conflictCount.Add(1)
			}
		}()
	}
	wg.Wait()
	if okCount.Load() != 1 || conflictCount.Load() != 7 {
		t.Fatalf("expected exactly 1 approval execution and 7 conflicts, got ok=%d conflict=%d", okCount.Load(), conflictCount.Load())
	}
	if cluster.goldExecs.Load() != 2 {
		t.Fatalf("expected exactly 2 total gold executions (1 small + 1 approved), got %d", cluster.goldExecs.Load())
	}

	// Maintenance state change triggers approval; after checker approves, auth state switches to maintenance.
	r, raw = ops.do(http.MethodPost, "/api/ops/servers/s1/state", map[string]any{"status": "maintenance", "notice": "patching", "reason": "release"}, nil)
	if r.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 for maintenance toggle, got %d %s", r.StatusCode, string(raw))
	}
	var maintAppr struct {
		Ticket ApprovalTicket `json:"ticket"`
	}
	_ = json.Unmarshal(raw, &maintAppr)
	if r, raw := checker.do(http.MethodPost, "/api/admin/approvals/"+maintAppr.Ticket.ID+"/approve", map[string]string{"comment": "go"}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("checker approve maintenance failed: %d %s", r.StatusCode, string(raw))
	}
	if auth.states["s1"] != "maintenance" {
		t.Fatalf("expected s1 state maintenance after approval, got %q", auth.states["s1"])
	}

	// 6. Ops cluster table hot-reload broadcast, version ACK query, and logLevel hot-update.
	r, raw = ops.do(http.MethodPost, "/api/ops/tables/reload", map[string]any{
		"target":   "game",
		"version":  "v2026.04.19",
		"sha256":   strings.Repeat("a", 64),
		"tableDir": "/srv/tables/v2026.04.19",
		"reason":   "hotfix drop rate",
	}, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("ops table reload broadcast failed: %d %s", r.StatusCode, string(raw))
	}
	cluster.mu.Lock()
	lastCfg := cluster.lastOpsCfg
	cluster.mu.Unlock()
	if lastCfg == nil || !lastCfg.HasReloadTable || lastCfg.Target != "game" || lastCfg.TableVersion != "v2026.04.19" || lastCfg.TableSha256 != strings.Repeat("a", 64) {
		t.Fatalf("unexpected broadcasted OpsRuntimeConfig for table reload: %+v", lastCfg)
	}
	r, raw = ops.do(http.MethodGet, "/api/ops/tables/versions", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("ops table versions query failed: %d %s", r.StatusCode, string(raw))
	}
	var verResp struct {
		Nodes []TableNodeAckView `json:"nodes"`
	}
	_ = json.Unmarshal(raw, &verResp)
	if len(verResp.Nodes) != 1 || verResp.Nodes[0].Ack.Version != "v1.0.0" {
		t.Fatalf("unexpected table versions response: %+v", verResp)
	}
	if r, raw = ops.do(http.MethodPost, "/api/ops/runtime-config", map[string]any{
		"target":   "all",
		"logLevel": "debug",
		"reason":   "trace spike",
	}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("ops runtime-config logLevel failed: %d %s", r.StatusCode, string(raw))
	}
	cluster.mu.Lock()
	lastCfg = cluster.lastOpsCfg
	cluster.mu.Unlock()
	if lastCfg == nil || !lastCfg.HasLogLevel || lastCfg.LogLevel != "debug" {
		t.Fatalf("expected HasLogLevel=true LogLevel=debug, got %+v", lastCfg)
	}
	if r, _ := gm.do(http.MethodPost, "/api/ops/tables/reload", map[string]any{"version": "x"}, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for GM triggering table reload, got %d", r.StatusCode)
	}

	// 6b. Ops batch soft-merge requires Maker-Checker approval, flips sourceServerId to maintenance, then invokes Game soft_merge_server.
	r, raw = ops.do(http.MethodPost, "/api/ops/transfer/soft-merge", map[string]any{
		"sourceServerId": "s1",
		"targetServerId": "s2",
		"ratePerSec":     50,
		"reason":         "consolidate s1 into s2",
	}, nil)
	if r.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 approval required for soft-merge, got %d %s", r.StatusCode, string(raw))
	}
	var mergeAppr struct {
		Ticket ApprovalTicket `json:"ticket"`
	}
	_ = json.Unmarshal(raw, &mergeAppr)
	if r, raw := checker.do(http.MethodPost, "/api/admin/approvals/"+mergeAppr.Ticket.ID+"/approve", map[string]string{"comment": "approved merge"}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("checker approve soft-merge failed: %d %s", r.StatusCode, string(raw))
	}
	if auth.states["s1"] != "maintenance" {
		t.Fatalf("expected s1 switched to maintenance on soft-merge execution, got %q", auth.states["s1"])
	}
	cluster.mu.Lock()
	foundSoftMergeCall := false
	for _, act := range cluster.calls {
		if act == "soft_merge_server" {
			foundSoftMergeCall = true
		}
	}
	cluster.mu.Unlock()
	if !foundSoftMergeCall {
		t.Fatal("expected Game AdminActor soft_merge_server command after approval")
	}

	// 6c. Customer Service / Paid Web Portal transfer application -> Admin single/batch review & reject flow.
	r, raw = super.do(http.MethodPost, "/api/admin/api-keys", map[string]any{
		"name":          "cs-paid-transfer-portal",
		"scopes":        []string{PermTransferApply},
		"expiresInDays": 7,
	}, nil)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create cs portal api key failed: %d %s", r.StatusCode, string(raw))
	}
	var csKeyResp struct {
		PlaintextKey string `json:"plaintextKey"`
	}
	_ = json.Unmarshal(raw, &csKeyResp)
	csAuth := map[string]string{"Authorization": "Bearer " + csKeyResp.PlaintextKey}

	r, raw = bot.do(http.MethodPost, "/api/transfer/applications", map[string]any{
		"accountId":      5001,
		"characterId":    9101,
		"characterName":  "UnpaidHero",
		"sourceServerId": "s2",
		"targetServerId": "s1",
		"channel":        "web_paid",
		"paymentStatus":  "unpaid",
		"feeCents":       6800,
		"currency":       "CNY",
	}, csAuth)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("submit unpaid transfer app failed: %d %s", r.StatusCode, string(raw))
	}
	var unpaidApp struct {
		Application TransferApplication `json:"application"`
	}
	_ = json.Unmarshal(raw, &unpaidApp)
	if r, _ := ops.do(http.MethodPost, "/api/ops/transfer/applications/"+unpaidApp.Application.ID+"/approve", map[string]string{"comment": "try"}, nil); r.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected 402 Payment Required approving unpaid app, got %d", r.StatusCode)
	}
	if r, _ := ops.do(http.MethodPost, "/api/ops/transfer/applications/"+unpaidApp.Application.ID+"/reject", map[string]string{"comment": "payment not received"}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("reject unpaid app failed: %d", r.StatusCode)
	}

	r, raw = bot.do(http.MethodPost, "/api/transfer/applications", map[string]any{
		"accountId":      5002,
		"characterId":    9102,
		"characterName":  "PaidHeroA",
		"sourceServerId": "s2",
		"targetServerId": "s1",
		"channel":        "web_paid",
		"paymentStatus":  "paid",
		"orderId":        "ORD-2026-0001",
		"feeCents":       6800,
		"currency":       "CNY",
	}, csAuth)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("submit paid app A failed: %d %s", r.StatusCode, string(raw))
	}
	var paidAppA struct {
		Application TransferApplication `json:"application"`
	}
	_ = json.Unmarshal(raw, &paidAppA)
	if r, _ := bot.do(http.MethodPost, "/api/transfer/applications", map[string]any{
		"characterId":    9109,
		"sourceServerId": "s2",
		"targetServerId": "s1",
		"paymentStatus":  "paid",
		"orderId":        "ORD-2026-0001",
		"feeCents":       6800,
	}, csAuth); r.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 duplicate orderId, got %d", r.StatusCode)
	}

	r, raw = bot.do(http.MethodPost, "/api/transfer/applications", map[string]any{
		"accountId":      5003,
		"characterId":    9103,
		"characterName":  "PaidHeroB",
		"sourceServerId": "s2",
		"targetServerId": "s1",
		"channel":        "cs_portal",
		"paymentStatus":  "free",
		"note":           "VIP ticket",
	}, csAuth)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("submit app B failed: %d %s", r.StatusCode, string(raw))
	}
	var paidAppB struct {
		Application TransferApplication `json:"application"`
	}
	_ = json.Unmarshal(raw, &paidAppB)

	if r, _ := bot.do(http.MethodPost, "/api/ops/transfer/applications/"+paidAppA.Application.ID+"/approve", map[string]string{}, csAuth); r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for transfer:apply key approving application, got %d", r.StatusCode)
	}

	r, raw = ops.do(http.MethodPost, "/api/ops/transfer/applications/batch-approve", map[string]any{
		"applicationIds": []string{paidAppA.Application.ID, paidAppB.Application.ID},
		"comment":        "daily batch transfer",
	}, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("batch approve transfer apps failed: %d %s", r.StatusCode, string(raw))
	}
	var batchResp struct {
		Total     int `json:"total"`
		Succeeded int `json:"succeeded"`
		Failed    int `json:"failed"`
	}
	_ = json.Unmarshal(raw, &batchResp)
	if batchResp.Total != 2 || batchResp.Succeeded != 2 || batchResp.Failed != 0 {
		t.Fatalf("unexpected batch approve result: %+v", batchResp)
	}
	r, raw = bot.do(http.MethodGet, "/api/transfer/applications/"+paidAppA.Application.ID, nil, csAuth)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("get transfer app status failed: %d %s", r.StatusCode, string(raw))
	}
	var statusResp struct {
		Application TransferApplication `json:"application"`
	}
	_ = json.Unmarshal(raw, &statusResp)
	if statusResp.Application.Status != TransferAppCompleted || statusResp.Application.TransferID == "" {
		t.Fatalf("expected completed application with transferId, got %+v", statusResp.Application)
	}

	// 7. Disabling GM immediately revokes active GM session.
	disabled := false
	if r, raw := super.do(http.MethodPut, "/api/admin/users/"+gmID, map[string]any{"enabled": &disabled}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("disable gm failed: %d %s", r.StatusCode, string(raw))
	}
	if r, _ := gm.do(http.MethodGet, "/api/gm/accounts?username=alice", nil, nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 immediately after GM disabled, got %d", r.StatusCode)
	}

	// 8. Audit log records real-name operators, approval linkage, table reload, and leaks zero secrets.
	r, raw = super.do(http.MethodGet, "/api/audit?limit=100", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("audit query failed: %d %s", r.StatusCode, string(raw))
	}
	var auditResp struct {
		Entries []eventlog.AuditEvent `json:"entries"`
	}
	_ = json.Unmarshal(raw, &auditResp)
	if len(auditResp.Entries) < 10 {
		t.Fatalf("expected >=10 real-name audit entries, got %d", len(auditResp.Entries))
	}
	foundApprovedGold := false
	foundTableReload := false
	for _, e := range auditResp.Entries {
		if strings.Contains(e.Detail, "Pass#") || strings.Contains(e.Detail, "gak_") {
			t.Fatalf("secret leaked in audit entry: %+v", e)
		}
		if e.Action == "adjust_gold" && e.ApprovalID == apprResp.Ticket.ID && e.Operator == "gm_zhang" && e.Approver == "checker_wang" {
			foundApprovedGold = true
		}
		if e.Action == "table_reload" && e.Operator == "ops_li" && e.OK {
			foundTableReload = true
		}
	}
	if !foundApprovedGold {
		t.Fatalf("expected Maker-Checker linked audit entry for approved gold adjustment")
	}
	if !foundTableReload {
		t.Fatalf("expected audit entry for ops table_reload")
	}
}
