package opsagent

import (
	"strings"
	"testing"

	"grain_game/apps/shared/common"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/table"
	pbi "grain_game/proto/gen/inner"
)

func TestAgentApplyOpsConfigTableReloadAndPreservesOldSnapshotOnError(t *testing.T) {
	t.Cleanup(func() {
		table.ResetForTest()
		_ = runner.SetLogLevel("info")
	})
	tableDir := "../../../table"
	digest, count, err := table.ComputeDirDigest(tableDir)
	if err != nil {
		t.Fatalf("ComputeDirDigest failed: %v", err)
	}
	if digest == "" || count == 0 {
		t.Fatalf("expected non-empty digest & files, got digest=%q count=%d", digest, count)
	}

	agent := New(Options{
		Role:              common.OpsTargetGame,
		EnableTableReload: true,
		DefaultTableDir:   func() string { return tableDir },
	})

	// 1. Mismatched target ("gate") is ignored.
	if _, reloaded := agent.ApplyOpsConfig(&pbi.OpsRuntimeConfig{
		Target:         common.OpsTargetGate,
		HasReloadTable: true,
		TableVersion:   "ignored",
	}); reloaded {
		t.Fatal("expected gate-targeted broadcast to be ignored by game agent")
	}

	// 2. Dynamic log level + verified table reload succeeds and updates ActiveRelease.
	ack, reloaded := agent.ApplyOpsConfig(&pbi.OpsRuntimeConfig{
		Target:         common.OpsTargetGame,
		HasLogLevel:    true,
		LogLevel:       "debug",
		HasReloadTable: true,
		TableVersion:   "rel-2026.04.19",
		TableSha256:    digest,
	})
	if !reloaded {
		t.Fatal("expected table reload to execute")
	}
	if runner.LogLevel() != "debug" {
		t.Fatalf("expected log level debug, got %q", runner.LogLevel())
	}
	if ack.LastError != "" || ack.Version != "rel-2026.04.19" || ack.SHA256 != digest || ack.FileCount != count || ack.Role != common.OpsTargetGame {
		t.Fatalf("unexpected success ACK: %+v", ack)
	}
	prevSnap := table.Get()
	if prevSnap == nil {
		t.Fatal("expected active table snapshot after verified reload")
	}

	// 3. Wrong SHA-256 fails fast, preserves previous snapshot pointer & ActiveRelease, and reports LastError in ACK.
	failAck, reloaded := agent.ApplyOpsConfig(&pbi.OpsRuntimeConfig{
		Target:         common.OpsTargetAll,
		HasReloadTable: true,
		TableVersion:   "rel-bad",
		TableSha256:    strings.Repeat("0", 64),
	})
	if !reloaded {
		t.Fatal("expected failed reload attempt to still emit ACK")
	}
	if !strings.Contains(failAck.LastError, table.ErrTableDigestMismatch.Error()) {
		t.Fatalf("expected digest mismatch error in ACK, got %q", failAck.LastError)
	}
	if failAck.Version != "rel-2026.04.19" || failAck.SHA256 != digest {
		t.Fatalf("expected failed ACK to keep previous active version/sha256, got %+v", failAck)
	}
	if table.Get() != prevSnap {
		t.Fatal("expected previous Table snapshot pointer to remain untouched on failed reload")
	}
	if cur := table.ActiveRelease(); cur == nil || cur.Version != "rel-2026.04.19" || cur.SHA256 != digest {
		t.Fatalf("expected ActiveRelease unchanged after mismatch, got %+v", cur)
	}
}
