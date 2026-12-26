package hotscript

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
)

func TestHotScriptReloadVerificationRollbackAndSandboxLimits(t *testing.T) {
	eng := NewEngine()

	bundleV1 := []byte(`{
		"version": "event-2026-winter-v1",
		"rules": [
			{
				"id": "winter_double_drop",
				"hook": "monster_drop",
				"enabled": true,
				"when": {
					"op": "and",
					"children": [
						{"op": "gte", "field": "level", "intVal": 10},
						{"op": "has_tag", "strVal": "event.winter"}
					]
				},
				"actions": [
					{"kind": "reward_multiplier_bp", "value": 20000}
				]
			}
		]
	}`)
	sum1 := sha256.Sum256(bundleV1)
	sha1 := hex.EncodeToString(sum1[:])

	// Wrong digest must be rejected.
	if _, err := eng.ReloadJSON(bundleV1, "0000deadbeef"); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got %v", err)
	}
	// Valid load succeeds.
	comp, err := eng.ReloadJSON(bundleV1, sha1)
	if err != nil || comp.Version != "event-2026-winter-v1" {
		t.Fatalf("expected v1 loaded, got comp=%+v err=%v", comp, err)
	}

	// Evaluate matching context -> receives 2x reward multiplier (20000 bp).
	actions, err := eng.EvalHook("monster_drop", EvalContext{
		Ints: map[string]int64{"level": 15},
		Tags: []string{"event.winter"},
	})
	if err != nil || len(actions) != 1 || actions[0].Value != 20000 {
		t.Fatalf("expected matching rule action 20000bp, got actions=%+v err=%v", actions, err)
	}

	// Non-matching context (level 5) -> 0 actions.
	actions, err = eng.EvalHook("monster_drop", EvalContext{
		Ints: map[string]int64{"level": 5},
		Tags: []string{"event.winter"},
	})
	if err != nil || len(actions) != 0 {
		t.Fatalf("expected 0 actions for level 5, got %+v err=%v", actions, err)
	}

	// Broken bundle reload (unknown op) MUST fail and keep v1 active untouched!
	badBundle := []byte(`{"version":"v2-broken","rules":[{"id":"r1","hook":"monster_drop","enabled":true,"when":{"op":"exec_shell","field":"x"}}]}`)
	if _, err := eng.ReloadJSON(badBundle, ""); !errors.Is(err, ErrInvalidRule) {
		t.Fatalf("expected ErrInvalidRule for unknown op, got %v", err)
	}
	if eng.Active().Version != "event-2026-winter-v1" {
		t.Fatalf("expected failed hot-reload to preserve v1 snapshot, got %q", eng.Active().Version)
	}

	// Excessively deep AST (> MaxEvalDepth) must be rejected at compile time.
	deep := &Expr{Op: OpEq, Field: "a", IntVal: 1}
	for i := 0; i < MaxEvalDepth+2; i++ {
		deep = &Expr{Op: OpNot, Children: []*Expr{deep}}
	}
	if err := validateExpr(deep, 0); !errors.Is(err, ErrEvalDepthExceed) {
		t.Fatalf("expected ErrEvalDepthExceed for overly deep expression, got %v", err)
	}
}
