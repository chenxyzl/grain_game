package internal

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"grain_game/apps/shared/common"
	"grain_game/apps/shared/security"
)

func TestAuthScopedEndpointsAndTransportBoundTickets(t *testing.T) {
	store := NewMemoryStore()
	limiter := NewMemoryRateLimiter()
	svc := NewService(store, limiter, ServiceOptions{
		Argon2:  fastArgon2(),
		Tickets: NewMemoryTicketStore(),
		Directory: NewStaticGateDirectory(map[string]string{
			"s1": "wss://10.0.0.1:8444/ws|tls://10.0.0.1:8445|kcp://10.0.0.1:8446",
			"s2": "wss://10.0.0.2:9444/ws",
		}),
	})
	const internalSecret = "int-ep-secret"
	srv := startTLSHandler(t, NewHTTPServer(svc, "", nil).WithInternalToken(internalSecret).Handler())
	client := srv.Client()

	// 1. GET /v1/servers must NEVER leak raw Gate IPs, ports, or URLs.
	resp, raw := doJSON(t, client, http.MethodGet, srv.URL+"/v1/servers", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("servers status=%d", resp.StatusCode)
	}
	body := string(raw)
	for _, forbidden := range []string{"10.0.0.1", "10.0.0.2", "8444", "8445", "8446", "9444", "wss://", "tls://", "kcp://"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("GET /v1/servers leaked raw endpoint data %q in %s", forbidden, body)
		}
	}
	var listResp struct {
		Servers []ServerEntry `json:"servers"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil || len(listResp.Servers) != 2 {
		t.Fatalf("unexpected servers response: %s", body)
	}
	if listResp.Servers[0].ServerID != "s1" || len(listResp.Servers[0].Transports) != 3 {
		t.Fatalf("unexpected s1 metadata: %+v", listResp.Servers[0])
	}
	if listResp.Servers[1].ServerID != "s2" || len(listResp.Servers[1].Transports) != 1 || listResp.Servers[1].Transports[0] != "ws" {
		t.Fatalf("unexpected s2 metadata: %+v", listResp.Servers[1])
	}

	// Register & login
	_, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/accounts", map[string]string{"username": "multi_user", "password": "StrongPass123!"}, nil)
	_, loginRaw := doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "multi_user", "password": "StrongPass123!"}, nil)
	var loginOut LoginResult
	_ = json.Unmarshal(loginRaw, &loginOut)
	authHdr := map[string]string{"Authorization": "Bearer " + loginOut.SessionToken}
	intHdr := map[string]string{"X-Internal-Token": internalSecret}

	// 2. Requesting tcp returns ONLY tcp endpoint, never ws/kcp.
	resp, raw = doJSON(t, client, http.MethodPost, srv.URL+"/v1/tickets", map[string]string{"serverId": "s1", "transport": "tcp"}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tcp ticket failed: %d %s", resp.StatusCode, raw)
	}
	if strings.Contains(string(raw), "8444") || strings.Contains(string(raw), "8446") {
		t.Fatalf("tcp ticket leaked non-requested endpoints: %s", raw)
	}
	var tkTCP IssueTicketResult
	_ = json.Unmarshal(raw, &tkTCP)
	if tkTCP.Transport != "tcp" || tkTCP.Endpoint != "tls://10.0.0.1:8445" {
		t.Fatalf("unexpected tcp ticket: %+v", tkTCP)
	}

	// 3. Consuming tcp ticket over ws is rejected with 403 AND consumes ticket (prevents replay).
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/internal/tickets/consume", map[string]string{
		"ticket": tkTCP.Ticket, "serverId": "s1", "transport": "ws",
	}, intHdr)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong transport, got %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/internal/tickets/consume", map[string]string{
		"ticket": tkTCP.Ticket, "serverId": "s1", "transport": "tcp",
	}, intHdr)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replay after wrong transport, got %d", resp.StatusCode)
	}

	// 4. Requesting kcp returns ONLY kcp endpoint, and consuming with kcp succeeds.
	resp, raw = doJSON(t, client, http.MethodPost, srv.URL+"/v1/tickets", map[string]string{"serverId": "s1", "transport": "kcp"}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("kcp ticket failed: %d %s", resp.StatusCode, raw)
	}
	var tkKCP IssueTicketResult
	_ = json.Unmarshal(raw, &tkKCP)
	if tkKCP.Transport != "kcp" || tkKCP.Endpoint != "kcp://10.0.0.1:8446" {
		t.Fatalf("unexpected kcp ticket: %+v", tkKCP)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/internal/tickets/consume", map[string]string{
		"ticket": tkKCP.Ticket, "serverId": "s1", "transport": "kcp",
	}, intHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 consuming kcp ticket over kcp, got %d", resp.StatusCode)
	}

	// 5. Fallback: requesting kcp on s2 (which only supports ws) cleanly falls back to ws.
	resp, raw = doJSON(t, client, http.MethodPost, srv.URL+"/v1/tickets", map[string]string{"serverId": "s2", "transport": "kcp"}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fallback ticket failed: %d %s", resp.StatusCode, raw)
	}
	var tkFB IssueTicketResult
	_ = json.Unmarshal(raw, &tkFB)
	if tkFB.Transport != "ws" || tkFB.Endpoint != "wss://10.0.0.2:9444/ws" {
		t.Fatalf("expected fallback to ws on s2, got %+v", tkFB)
	}

	// 6. Invalid transport -> HTTP 400
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/tickets", map[string]string{"serverId": "s1", "transport": "ftp"}, authHdr)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid transport, got %d", resp.StatusCode)
	}
}

func TestAuthAdminLookupAndServerMaintenanceMode(t *testing.T) {
	store := NewMemoryStore()
	limiter := NewMemoryRateLimiter()
	svc := NewService(store, limiter, ServiceOptions{
		Argon2:  fastArgon2(),
		Tickets: NewMemoryTicketStore(),
		Directory: NewStaticGateDirectory(map[string]string{
			"s1": "wss://10.0.0.1:8444/ws|tls://10.0.0.1:8445",
		}),
	})
	const adminSecret = "auth-admin-maint-secret"
	srv := startTLSHandler(t, NewHTTPServer(svc, adminSecret, nil).Handler())
	client := srv.Client()
	adminHdr := map[string]string{"X-Admin-Token": adminSecret}

	// Register & login
	_, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/accounts", map[string]string{"username": "gm_target", "password": "StrongPass123!"}, nil)
	_, loginRaw := doJSON(t, client, http.MethodPost, srv.URL+"/v1/login", map[string]string{"username": "gm_target", "password": "StrongPass123!"}, nil)
	var loginOut LoginResult
	_ = json.Unmarshal(loginRaw, &loginOut)
	authHdr := map[string]string{"Authorization": "Bearer " + loginOut.SessionToken}

	// Admin lookup by username & ID returns sanitized summary (no passwordHash)
	resp, raw := doJSON(t, client, http.MethodGet, srv.URL+"/v1/admin/accounts?username=gm_target", nil, adminHdr)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"gm_target"`) || strings.Contains(string(raw), "argon2") {
		t.Fatalf("unexpected admin lookup: %d %s", resp.StatusCode, raw)
	}

	// Switch s1 to maintenance -> /v1/servers shows maintenance + notice, /v1/tickets rejects with 503!
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/admin/servers/s1/state", map[string]string{
		"status": "maintenance", "notice": "Scheduled upgrade",
	}, adminHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set server maintenance failed: %d", resp.StatusCode)
	}
	resp, raw = doJSON(t, client, http.MethodGet, srv.URL+"/v1/servers", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"maintenance"`) || !strings.Contains(string(raw), `"Scheduled upgrade"`) {
		t.Fatalf("expected maintenance status in /v1/servers, got %d %s", resp.StatusCode, raw)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/tickets", map[string]string{"serverId": "s1", "transport": "tcp"}, authHdr)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 during maintenance, got %d", resp.StatusCode)
	}

	// Restore s1 to online -> ticket issuance succeeds again!
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/admin/servers/s1/state", map[string]string{"status": "online"}, adminHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore server online failed: %d", resp.StatusCode)
	}
	resp, _ = doJSON(t, client, http.MethodPost, srv.URL+"/v1/tickets", map[string]string{"serverId": "s1", "transport": "tcp"}, authHdr)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after restoring online, got %d", resp.StatusCode)
	}
}

func newMemoryEtcdGateDirectory(prefix string) *EtcdGateDirectory {
	return &EtcdGateDirectory{
		prefix: prefix,
		logger: security.NewRedactedLogger(nil),
		nodes:  make(map[string]common.GateEndpointRecord),
	}
}

func TestEtcdGateDirectoryRandomSelectionAndLiveUpdates(t *testing.T) {
	dir := newMemoryEtcdGateDirectory("/grain_game/member_ext/gate_endpoints/")
	g1, _ := json.Marshal(common.GateEndpointRecord{
		ServerID: "s1",
		WS:       "wss://gate-1:8444/ws",
		TCP:      "tls://gate-1:8445",
		KCP:      "kcp://gate-1:8446",
	})
	g2, _ := json.Marshal(common.GateEndpointRecord{
		ServerID: "s1",
		WS:       "wss://gate-2:8444/ws",
		TCP:      "tls://gate-2:8445",
		KCP:      "kcp://gate-2:8446",
	})
	dir.ApplyEvent("/grain_game/member_ext/gate_endpoints/1", g1, false)
	dir.ApplyEvent("/grain_game/member_ext/gate_endpoints/2", g2, false)

	ctx := context.Background()
	servers, err := dir.ListServers(ctx)
	if err != nil || len(servers) != 1 || servers[0].ServerID != "s1" || len(servers[0].Transports) != 3 {
		t.Fatalf("unexpected etcd servers: %+v err=%v", servers, err)
	}

	// Random selection across 2 live Gates should hit both over 64 draws.
	seen := map[string]int{}
	for range 64 {
		tr, ep, err := dir.PickEndpoint(ctx, "s1", "tcp")
		if err != nil || tr != "tcp" {
			t.Fatalf("pick failed: tr=%q ep=%q err=%v", tr, ep, err)
		}
		seen[ep]++
	}
	if seen["tls://gate-1:8445"] == 0 || seen["tls://gate-2:8445"] == 0 {
		t.Fatalf("expected random spread across both gates, got %v", seen)
	}

	// Simulate Gate 1 lease expiration (DELETE event) -> only Gate 2 returned.
	dir.ApplyEvent("/grain_game/member_ext/gate_endpoints/1", nil, true)
	for range 16 {
		tr, ep, err := dir.PickEndpoint(ctx, "s1", "kcp")
		if err != nil || tr != "kcp" || ep != "kcp://gate-2:8446" {
			t.Fatalf("expected only gate-2 after gate-1 delete, got tr=%q ep=%q err=%v", tr, ep, err)
		}
	}
}
