package internal

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
)

type stubAuthBackend struct {
	mu       sync.Mutex
	accounts map[identity.AccountID]*authclient.AccountSummary
	states   map[string]string
}

func (a *stubAuthBackend) ListServers(context.Context) ([]authclient.ServerEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := a.states["s1"]
	if st == "" {
		st = "online"
	}
	return []authclient.ServerEntry{{ServerID: "s1", Status: st, Transports: []string{"kcp", "tcp", "ws"}}}, nil
}

func (a *stubAuthBackend) AdminGetAccountByID(_ context.Context, id identity.AccountID) (*authclient.AccountSummary, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.accounts[id], nil
}

func (a *stubAuthBackend) AdminGetAccountByUsername(_ context.Context, username string) (*authclient.AccountSummary, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, acc := range a.accounts {
		if acc.Username == username {
			return acc, nil
		}
	}
	return nil, authclient.ErrUnauthorized
}

func (a *stubAuthBackend) AdminBanAccount(_ context.Context, id identity.AccountID, reason string, _ int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if acc := a.accounts[id]; acc != nil {
		acc.Banned = true
		acc.BanReason = reason
	}
	return nil
}

func (a *stubAuthBackend) AdminUnbanAccount(_ context.Context, id identity.AccountID) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if acc := a.accounts[id]; acc != nil {
		acc.Banned = false
		acc.BanReason = ""
	}
	return nil
}

func (a *stubAuthBackend) AdminRevokeAccount(context.Context, identity.AccountID) error { return nil }

func (a *stubAuthBackend) AdminSetServerState(_ context.Context, serverID, status, _ string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.states == nil {
		a.states = map[string]string{}
	}
	a.states[serverID] = status
	return nil
}

type stubClusterBackend struct {
	mu          sync.Mutex
	actions     []string
	lastOpsCfg  *pbi.OpsRuntimeConfig
}

func (c *stubClusterBackend) GameAdminCall(_ context.Context, cmd *pbi.AdminCommand) (*pbi.AdminReply, error) {
	c.mu.Lock()
	c.actions = append(c.actions, cmd.Action)
	c.mu.Unlock()
	out, _ := json.Marshal(map[string]any{"ok": true, "action": cmd.Action})
	return &pbi.AdminReply{Code: 0, Payload: out}, nil
}

func (c *stubClusterBackend) PublishOpsConfig(cfg *pbi.OpsRuntimeConfig) error {
	c.mu.Lock()
	c.lastOpsCfg = cfg
	c.mu.Unlock()
	return nil
}

func (c *stubClusterBackend) ClusterNodes(context.Context) ([]ClusterNodeInfo, error) {
	return []ClusterNodeInfo{{NodeID: 1, Addr: "127.0.0.1:4001", Kinds: []string{"gate"}}}, nil
}

func (c *stubClusterBackend) GateEndpoints(context.Context) ([]GateEndpointView, error) {
	return []GateEndpointView{{
		Key: "/grain_game_dev/member_ext/gate_endpoints/1",
		Rec: common.GateEndpointRecord{ServerID: "s1", WS: "wss://127.0.0.1:8444/ws", TCP: "tls://127.0.0.1:8445", KCP: "kcp://127.0.0.1:8446"},
	}}, nil
}

func TestGMAndOpsConsoleSeparationAuthAuditAndUI(t *testing.T) {
	auth := &stubAuthBackend{
		accounts: map[identity.AccountID]*authclient.AccountSummary{
			1001: {AccountID: 1001, Username: "hero_one"},
		},
		states: map[string]string{},
	}
	evLog, err := eventlog.New(eventlog.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer evLog.Close()
	cluster := &stubClusterBackend{}
	srv := NewServer(ServerOptions{
		GMToken:  "gm-secret-tok",
		OpsToken: "ops-secret-tok",
		Auth:     auth,
		Cluster:  cluster,
		Events:   evLog,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	req := func(method, path, hdrKey, hdrVal string, body any) *http.Response {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		httpReq, err := http.NewRequest(method, ts.URL+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		if hdrKey != "" {
			httpReq.Header.Set(hdrKey, hdrVal)
		}
		httpReq.Header.Set("X-Operator", "tester")
		resp, err := ts.Client().Do(httpReq)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Embedded Vue 3 SPA serves index.html cleanly at /
	resp := req(http.MethodGet, "/", "", "", nil)
	var htmlBuf bytes.Buffer
	_, _ = htmlBuf.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(htmlBuf.String(), `<div id="app">`) {
		t.Fatalf("Vue SPA index.html failed: status=%d body=%s", resp.StatusCode, htmlBuf.String())
	}

	// 2. Role isolation: Ops token rejected on GM endpoint; GM token rejected on Ops endpoint!
	resp = req(http.MethodGet, "/api/gm/accounts?username=hero_one", "X-GM-Token", "ops-secret-tok", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when using ops token on gm endpoint, got %d", resp.StatusCode)
	}
	resp = req(http.MethodGet, "/api/ops/overview", "X-Ops-Token", "gm-secret-tok", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 when using gm token on ops endpoint, got %d", resp.StatusCode)
	}

	// 3. GM flows: lookup, lock, unlock, grant item, revoke item, send mail, delete character
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/gm/accounts?username=hero_one", nil},
		{http.MethodPost, "/api/gm/accounts/1001/lock", map[string]any{"reason": "cheat", "durationSeconds": 600}},
		{http.MethodPost, "/api/gm/accounts/1001/unlock", map[string]any{}},
		{http.MethodPost, "/api/gm/characters/9001/items/grant", map[string]any{"templateId": 601, "count": 5}},
		{http.MethodPost, "/api/gm/characters/9001/items/revoke", map[string]any{"templateId": 601, "count": 2}},
		{http.MethodPost, "/api/gm/characters/9001/gold", map[string]any{"delta": 1000}},
		{http.MethodPost, "/api/gm/mails/send", map[string]any{"toCharacterId": 9001, "title": "Reward", "gold": 100}},
		{http.MethodPost, "/api/gm/mails/global", map[string]any{"serverId": "s1", "title": "Event", "gold": 50}},
		{http.MethodPost, "/api/gm/characters/9001/delete", map[string]any{"reason": "request"}},
	} {
		r := req(tc.method, tc.path, "X-GM-Token", "gm-secret-tok", tc.body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GM %s %s failed: %d", tc.method, tc.path, r.StatusCode)
		}
	}

	// 4. Ops flows: overview, maintenance mode, broadcast, kick-all, runtime config
	allowFalse := false
	capVal := int32(25)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/ops/overview", nil},
		{http.MethodPost, "/api/ops/servers/s1/state", map[string]any{"status": "maintenance", "notice": "upgrading"}},
		{http.MethodPost, "/api/ops/broadcast", map[string]any{"text": "Restarting soon"}},
		{http.MethodPost, "/api/ops/kick-all", map[string]any{"reason": "maintenance"}},
		{http.MethodPost, "/api/ops/runtime-config", map[string]any{"target": "all", "allowGuest": &allowFalse, "cellCap": &capVal}},
	} {
		r := req(tc.method, tc.path, "X-Ops-Token", "ops-secret-tok", tc.body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("Ops %s %s failed: %d", tc.method, tc.path, r.StatusCode)
		}
	}
	if cluster.lastOpsCfg == nil || !cluster.lastOpsCfg.HasAllowGuest || cluster.lastOpsCfg.AllowGuest || cluster.lastOpsCfg.CellCap != 25 {
		t.Fatalf("unexpected ops runtime config broadcast: %+v", cluster.lastOpsCfg)
	}
	if auth.states["s1"] != "maintenance" {
		t.Fatalf("expected s1 state maintenance, got %q", auth.states["s1"])
	}

	// 5. Audit log recorded both GM and Ops mutations cleanly
	r := req(http.MethodGet, "/api/ops/audit", "X-Ops-Token", "ops-secret-tok", nil)
	var auditResp struct {
		Entries []AuditEntry `json:"entries"`
	}
	_ = json.NewDecoder(r.Body).Decode(&auditResp)
	r.Body.Close()
	if len(auditResp.Entries) < 10 {
		t.Fatalf("expected >=10 audit entries, got %d", len(auditResp.Entries))
	}
	for _, e := range auditResp.Entries {
		if strings.Contains(e.Detail, "secret") {
			t.Fatalf("secret leaked in audit entry: %+v", e)
		}
	}
}
