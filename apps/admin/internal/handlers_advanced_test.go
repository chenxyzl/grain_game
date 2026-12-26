package internal

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"grain_game/apps/shared/anticheat"
	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/economy"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/identity"
)

type testLedgerStore struct {
	txs []*economy.LedgerTx
}

func (m *testLedgerStore) CommitTxAndOutbox(_ context.Context, tx *economy.LedgerTx, _ []*economy.OutboxEvent) error {
	m.txs = append(m.txs, tx)
	return nil
}

func (m *testLedgerStore) ListDueOutbox(_ context.Context, _ time.Time, _ int) ([]*economy.OutboxEvent, error) {
	return nil, nil
}

func (m *testLedgerStore) MarkOutboxAcked(_ context.Context, _ string, _ time.Time) error {
	return nil
}

func (m *testLedgerStore) MarkOutboxRetry(_ context.Context, _ string, _ int, _ time.Time, _ string, _ bool) error {
	return nil
}

func (m *testLedgerStore) ListAllTxs(_ context.Context) ([]*economy.LedgerTx, error) {
	return m.txs, nil
}

func (m *testLedgerStore) CountOutboxByStatus(_ context.Context) (int64, int64, error) {
	return 0, 0, nil
}

func TestAdvancedGovernanceHandlers(t *testing.T) {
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
		states: map[string]string{"s1": "online"},
	}
	cluster := &stubClusterBackend{}
	evLog, err := eventlog.New(eventlog.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("eventlog init: %v", err)
	}
	t.Cleanup(func() { _ = evLog.Close() })

	// Seed an anti-cheat alert with a deterministic replay payload.
	evLog.Behavior(eventlog.BehaviorEvent{
		Event:    anticheat.BehaviorEventAlert,
		CharID:   88001,
		ServerID: "s1",
		Detail:   `speed_hack_detected`,
		Extra: map[string]any{
			"reason": "speed_hack_detected",
			"score":  1450,
			"replay": `{"frames":[{"seq":1,"dx":600,"dy":0}]}`,
		},
	})

	ledgerStore := &testLedgerStore{
		txs: []*economy.LedgerTx{
			{
				TxID:    "tx-mint-1",
				BizType: "quest_reward",
				Entries: []economy.LedgerLine{
					{Account: economy.AccountSystemFaucet, Currency: economy.CurrencyGold, Delta: -500},
					{Account: economy.AccountPrefixPlayer + "88001", Currency: economy.CurrencyGold, Delta: 500},
				},
			},
			{
				TxID:    "tx-tax-1",
				BizType: "auction_tax",
				Entries: []economy.LedgerLine{
					{Account: economy.AccountPrefixPlayer + "88001", Currency: economy.CurrencyGold, Delta: -50},
					{Account: economy.AccountSystemSink, Currency: economy.CurrencyGold, Delta: 50},
				},
			},
		},
	}
	ledgerSvc, err := economy.NewLedgerService(ledgerStore, nil)
	if err != nil {
		t.Fatalf("ledger init: %v", err)
	}

	srv, err := NewServer(ServerOptions{
		Store:                 store,
		Sessions:              sessions,
		Limiter:               limiter,
		Auth:                  auth,
		Cluster:               cluster,
		Ledger:                ledgerSvc,
		Events:                evLog,
		SessionSecret:         "unit-test-hmac-secret-key",
		SessionIdleTTL:        30 * time.Minute,
		SessionMaxTTL:         8 * time.Hour,
		RequireMFA:            false,
		ApprovalGoldThreshold: 10000,
	})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	cli := newTestClient(t, ts.URL)
	if r, raw := cli.login("superadmin", "InitPass#2026", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %d %v", r.StatusCode, raw)
	}
	r, raw := cli.do(http.MethodPost, "/api/auth/change-password", map[string]string{
		"currentPassword": "InitPass#2026",
		"newPassword":     "StrongPass#2026",
	}, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("change-password failed: %d %s", r.StatusCode, string(raw))
	}
	var cpResp struct {
		CSRFToken string `json:"csrfToken"`
	}
	_ = json.Unmarshal(raw, &cpResp)
	cli.csrf = cpResp.CSRFToken

	// 1. HotScript reload + status + SHA256 mismatch guard
	bundleJSON := `{"version":"v-test-1","rules":[{"id":"r_vip_bonus","hook":"monster_drop","enabled":true,"when":{"op":"gte","field":"level","intVal":10},"actions":[{"kind":"reward_multiplier_bp","value":15000}]}]}`
	r, raw = cli.do(http.MethodPost, "/api/ops/hotscript/reload", map[string]any{
		"target":         "all",
		"bundleJson":     bundleJSON,
		"expectedSha256": "deadbeef",
		"reason":         "bad sha check",
	}, nil)
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on sha mismatch, got %d %s", r.StatusCode, string(raw))
	}

	r, raw = cli.do(http.MethodPost, "/api/ops/hotscript/reload", map[string]any{
		"target":     "all",
		"bundleJson": bundleJSON,
		"reason":     "unit test push",
	}, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on hotscript reload, got %d %s", r.StatusCode, string(raw))
	}
	cluster.mu.Lock()
	lastCfg := cluster.lastOpsCfg
	cluster.mu.Unlock()
	if lastCfg == nil || !lastCfg.HasReloadHotscript || lastCfg.HotscriptSha256 == "" {
		t.Fatalf("expected OpsRuntimeConfig hotscript broadcast, got %+v", lastCfg)
	}

	r, raw = cli.do(http.MethodGet, "/api/ops/hotscript/status", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("hotscript status failed: %d %s", r.StatusCode, string(raw))
	}
	var hsStatus struct {
		Loaded  bool   `json:"loaded"`
		Version string `json:"version"`
		SHA256  string `json:"sha256"`
	}
	if err := json.Unmarshal(raw, &hsStatus); err != nil {
		t.Fatalf("unmarshal hotscript status: %v", err)
	}
	if !hsStatus.Loaded || hsStatus.Version != "v-test-1" || hsStatus.SHA256 == "" {
		t.Fatalf("unexpected hotscript status: %+v", hsStatus)
	}

	// 2. Economy double-entry ledger reconciliation
	r, raw = cli.do(http.MethodGet, "/api/ops/economy/reconcile", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("economy reconcile failed: %d %s", r.StatusCode, string(raw))
	}
	var rec economy.ReconcileReport
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatalf("unmarshal reconcile: %v", err)
	}
	if !rec.Balanced || rec.TxCount != 2 {
		t.Fatalf("expected balanced reconcile with 2 txs, got %+v", rec)
	}
	goldRep := rec.Currencies[economy.CurrencyGold]
	if goldRep.PlayerAndEscrow != 450 || goldRep.Discrepancy != 0 {
		t.Fatalf("unexpected gold conservation report: %+v", goldRep)
	}

	// 3. Anti-cheat alerts & replay stream query
	r, raw = cli.do(http.MethodGet, "/api/ops/anticheat/alerts?charId=88001&limit=10", nil, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("anticheat alerts failed: %d %s", r.StatusCode, string(raw))
	}
	var alertResp struct {
		Alerts []eventlog.BehaviorEvent `json:"alerts"`
	}
	if err := json.Unmarshal(raw, &alertResp); err != nil {
		t.Fatalf("unmarshal alerts: %v", err)
	}
	if len(alertResp.Alerts) != 1 || alertResp.Alerts[0].CharID != 88001 || alertResp.Alerts[0].Detail != "speed_hack_detected" {
		t.Fatalf("unexpected alerts response: %+v", alertResp)
	}

	// 4. GM emergency evict-discard-memory
	r, raw = cli.do(http.MethodPost, "/api/gm/characters/88001/evict-discard", map[string]any{
		"reason": "suspected memory corruption",
	}, nil)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("evict-discard failed: %d %s", r.StatusCode, string(raw))
	}
	cluster.mu.Lock()
	foundEvict := false
	for _, act := range cluster.calls {
		if act == gmActionEvictDiscardMemory {
			foundEvict = true
			break
		}
	}
	cluster.mu.Unlock()
	if !foundEvict {
		t.Fatalf("expected %s forwarded to GameAdminCall, calls=%v", gmActionEvictDiscardMemory, cluster.calls)
	}
}
