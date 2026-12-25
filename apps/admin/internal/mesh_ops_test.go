package internal

import (
	"net/http"
	"strings"
	"testing"
)

func TestOpsMeshAndCityEndpointsAuthAndAudit(t *testing.T) {
	ts, _, _, _, _ := setupTestAdminServer(t, false)
	cli := newTestClient(t, ts.URL)

	if r, _ := cli.login("superadmin", "InitPass#2026", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %d", r.StatusCode)
	}
	if r, raw := cli.do(http.MethodPost, "/api/auth/change-password", map[string]string{
		"currentPassword": "InitPass#2026",
		"newPassword":     "New#Super2026!",
	}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("change-password failed: %d %s", r.StatusCode, string(raw))
	}
	if r, _ := cli.login("superadmin", "New#Super2026!", ""); r.StatusCode != http.StatusOK {
		t.Fatalf("re-login failed: %d", r.StatusCode)
	}

	// 1. Query mesh topology & city status.
	if r, body := cli.do(http.MethodGet, "/api/ops/mesh/topology?worldId=s1", nil, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("GET mesh topology failed: %d %s", r.StatusCode, string(body))
	}
	if r, body := cli.do(http.MethodGet, "/api/ops/cities/status?worldId=s1", nil, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("GET city status failed: %d %s", r.StatusCode, string(body))
	}

	// 2. Drain World slot, split cell, and merge cells -> all succeed and write audit entries.
	if r, body := cli.do(http.MethodPost, "/api/ops/mesh/drain", map[string]any{
		"worldId":    "s1",
		"fromSlotId": "slot-v1",
		"toSlotId":   "slot-v2",
		"reason":     "hotfix world upgrade",
	}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("POST mesh drain failed: %d %s", r.StatusCode, string(body))
	}

	if r, body := cli.do(http.MethodPost, "/api/ops/mesh/split", map[string]any{
		"worldId":      "s1",
		"cellId":       "root",
		"targetSlotId": "slot-v2",
		"axis":         "x",
		"reason":       "hotspot split",
	}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("POST mesh split failed: %d %s", r.StatusCode, string(body))
	}

	if r, body := cli.do(http.MethodPost, "/api/ops/mesh/merge", map[string]any{
		"worldId":      "s1",
		"cellAId":      "root_a",
		"cellBId":      "root_b",
		"targetSlotId": "slot-v2",
		"reason":       "hotspot cooled down",
	}, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("POST mesh merge failed: %d %s", r.StatusCode, string(body))
	}

	// 3. Verify audit trail recorded mesh_drain_slot.
	r, body := cli.do(http.MethodGet, "/api/audit?action=mesh_drain_slot", nil, nil)
	if r.StatusCode != http.StatusOK || !strings.Contains(string(body), "mesh_drain_slot") {
		t.Fatalf("expected audit log for mesh_drain_slot, got %d %s", r.StatusCode, string(body))
	}
}
