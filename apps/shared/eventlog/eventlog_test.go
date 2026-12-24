package eventlog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestEventLogCategorySeparationJSONLAndAuditTail(t *testing.T) {
	dir := t.TempDir()
	l, err := New(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	l.Audit(AuditEvent{Role: "gm", Operator: "alice", Action: "adjust_gold", Target: "9001", Detail: "delta=100", OK: true})
	l.Audit(AuditEvent{Role: "ops", Operator: "bob", Action: "broadcast_notice", Target: "all", Detail: "maint", OK: true})
	l.Item(ItemEvent{ServerID: "s1", CharID: 9001, TxID: "tx_1", Event: "item_add", ItemUID: 1000000000001, TemplateID: 101, Delta: 1, Before: 0, After: 1, Reason: "quest_reward"})
	l.Currency(CurrencyEvent{ServerID: "s1", CharID: 9001, TxID: "tx_1", Currency: "gold", Delta: 200, Before: 100, After: 300, Reason: "quest_reward"})
	l.Behavior(BehaviorEvent{ServerID: "s1", CharID: 9001, Event: "quest_complete", Detail: "q_frontier_hunt"})

	// Verify each category writes valid JSONL to its own file for ELK/Filebeat shipping.
	for _, tc := range []struct {
		file     string
		wantText string
	}{
		{"audit.log", `"action":"adjust_gold"`},
		{"item.log", `"templateId":101`},
		{"currency.log", `"before":100,"after":300`},
		{"behavior.log", `"event":"quest_complete"`},
	} {
		raw, err := os.ReadFile(filepath.Join(dir, tc.file))
		if err != nil {
			t.Fatalf("read %s: %v", tc.file, err)
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if len(lines) == 0 {
			t.Fatalf("%s is empty", tc.file)
		}
		for _, line := range lines {
			var obj map[string]any
			if err := json.Unmarshal([]byte(line), &obj); err != nil {
				t.Fatalf("%s invalid JSON line %q: %v", tc.file, line, err)
			}
		}
		if !strings.Contains(string(raw), tc.wantText) {
			t.Fatalf("%s missing %q in %s", tc.file, tc.wantText, string(raw))
		}
	}

	// ReadAuditFiltered returns newest-first and supports role filtering across restarts.
	all := l.ReadAuditFiltered(AuditFilter{Limit: 10})
	if len(all) != 2 || all[0].Action != "broadcast_notice" || all[1].Action != "adjust_gold" {
		t.Fatalf("unexpected ReadAuditFiltered all: %+v", all)
	}
	gmOnly := l.ReadAuditFiltered(AuditFilter{Role: "gm", Limit: 10})
	if len(gmOnly) != 1 || gmOnly[0].Operator != "alice" {
		t.Fatalf("unexpected ReadAuditFiltered gm: %+v", gmOnly)
	}
}

func TestEventLogConcurrentWritesRaceFree(t *testing.T) {
	dir := t.TempDir()
	l, err := New(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 20 {
				l.Audit(AuditEvent{Role: "gm", Operator: "op", Action: "grant_item", Target: "9001", OK: true})
				l.Item(ItemEvent{CharID: int64(id), Event: "item_add", TemplateID: uint64(i + 1), Delta: 1, After: 1})
			}
		}(g)
	}
	wg.Wait()

	got := l.ReadAuditFiltered(AuditFilter{Role: "gm", Limit: 200})
	if len(got) != 160 {
		t.Fatalf("expected 160 audit entries, got %d", len(got))
	}
}
