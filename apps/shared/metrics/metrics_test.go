package metrics

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsHandlerHealthzReadyzPprofAndFineGrainedMetrics(t *testing.T) {
	ObserveRPC("gate", 10601, 0, 12*time.Millisecond)
	ObserveDB("mongo", "character_save_dirty", nil, 3*time.Millisecond)
	RecordPlayerSave(SaveModeLabelDirty, SaveStatusOK)
	RecordPlayerSave(SaveModeLabelDirty, SaveStatusConflict)
	OnlinePlayers.Set(42)

	var readyErr error
	h := NewHandler(nil,
		WithPprof(true),
		WithReadinessCheck("db", func(context.Context) error { return readyErr }),
	)

	// 1. /healthz -> 204
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("expected /healthz 204, got %d", rr.Code)
	}

	// 2. /readyz -> 204 when healthy, 503 when dependency fails
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rr.Code != http.StatusNoContent {
		t.Fatalf("expected /readyz 204, got %d", rr.Code)
	}
	readyErr = errors.New("ping timeout")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "db") {
		t.Fatalf("expected /readyz 503 mentioning db, got %d body=%q", rr.Code, rr.Body.String())
	}

	// 3. /debug/pprof/ -> 200 when enabled, 404 when disabled
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected /debug/pprof/ 200, got %d", rr.Code)
	}
	hNoPprof := NewHandler(nil, WithPprof(false))
	rr = httptest.NewRecorder()
	hNoPprof.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected /debug/pprof/ 404 when disabled, got %d", rr.Code)
	}

	// 4. /metrics exports new RPC/DB/PlayerSave/OnlinePlayers families
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rr.Body.String()
	for _, want := range []string{
		"grain_rpc_requests_total",
		"grain_rpc_duration_seconds",
		"grain_db_ops_total",
		"grain_player_save_total",
		"grain_online_players",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected metric %q in /metrics output", want)
		}
	}
}
