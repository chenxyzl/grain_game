// Package hotscript provides a lock-free, sandboxed hot-reloadable rule & activity logic engine
// (atomic.Pointer bundle swap, SHA-256 verification, rollback-on-failure, bounded execution budget).
package hotscript

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"
)

const (
	MaxEvalSteps      = 256
	MaxEvalDepth      = 16
	MaxBundleRules    = 512
	shortVersionChars = 12
)

// OpKind identifies safe declarative rule expression operations.
type OpKind string

const (
	OpAnd     OpKind = "and"
	OpOr      OpKind = "or"
	OpNot     OpKind = "not"
	OpEq      OpKind = "eq"
	OpNeq     OpKind = "neq"
	OpGt      OpKind = "gt"
	OpGte     OpKind = "gte"
	OpLt      OpKind = "lt"
	OpLte     OpKind = "lte"
	OpIn      OpKind = "in"
	OpHasTag  OpKind = "has_tag"
)

var (
	ErrDigestMismatch   = errors.New("hotscript: bundle SHA-256 digest mismatch")
	ErrInvalidRule      = errors.New("hotscript: invalid rule bundle")
	ErrEvalBudgetExceed = errors.New("hotscript: sandbox evaluation budget exceeded")
	ErrEvalDepthExceed  = errors.New("hotscript: sandbox recursion depth exceeded")
	ErrBundleTooLarge   = errors.New("hotscript: bundle exceeds max rule limit")
)

// Expr is a declarative AST node compiled and validated at hot-reload time.
type Expr struct {
	Op       OpKind   `json:"op"`
	Field    string   `json:"field,omitempty"`
	IntVal   int64    `json:"intVal,omitempty"`
	StrVal   string   `json:"strVal,omitempty"`
	StrList  []string `json:"strList,omitempty"`
	Children []*Expr  `json:"children,omitempty"`
}

// Action describes a pure, side-effect-free rule outcome returned to game systems (reward multiplier, drop bonus, discount).
type Action struct {
	Kind       string `json:"kind"` // e.g. "reward_multiplier_bp", "grant_bonus_item", "shop_discount_bp"
	TargetID   uint64 `json:"targetId,omitempty"`
	Value      int64  `json:"value"`
	Priority   int    `json:"priority,omitempty"`
}

// Rule pairs an identifier, trigger hook, condition AST, and resulting actions.
type Rule struct {
	ID      string   `json:"id"`
	Hook    string   `json:"hook"` // e.g. "quest_reward", "monster_drop", "activity_login"
	Enabled bool     `json:"enabled"`
	When    *Expr    `json:"when,omitempty"`
	Actions []Action `json:"actions"`
}

// BundleSource is the JSON payload distributed via etcd / Ops hot-reload.
type BundleSource struct {
	Version string `json:"version"`
	Rules   []Rule `json:"rules"`
}

// CompiledBundle is an immutable, pre-validated rule snapshot indexed by Hook for O(1) lookup.
type CompiledBundle struct {
	Version      string
	SHA256       string
	LoadedAtUnix int64
	byHook       map[string][]Rule
}

// EvalContext provides read-only sandbox inputs (no I/O, no mutation, no arbitrary reflection).
type EvalContext struct {
	Ints map[string]int64
	Strs map[string]string
	Tags []string
}

// Engine holds the active CompiledBundle behind an atomic.Pointer for lock-free concurrent reads
// and atomic zero-downtime hot-reloads with automatic rollback on invalid bundles.
type Engine struct {
	active atomic.Pointer[CompiledBundle]
}

var defaultEngine = NewEngine()

// Default returns the process-wide lock-free hot-script rule engine (matching table.ActiveRelease pattern).
func Default() *Engine {
	return defaultEngine
}

func NewEngine() *Engine {
	return &Engine{}
}

// Active returns the currently active compiled bundle metadata (nil before first load).
func (e *Engine) Active() *CompiledBundle {
	return e.active.Load()
}

// ReloadJSON verifies optional expectedSHA256, compiles and validates all rule ASTs (checking depth/opcodes),
// and atomically swaps the live snapshot. On any error, the previous snapshot remains completely untouched.
func (e *Engine) ReloadJSON(raw []byte, expectedSHA256 string) (*CompiledBundle, error) {
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if expectedSHA256 != "" && expectedSHA256 != digest {
		return nil, fmt.Errorf("%w: got %s want %s", ErrDigestMismatch, digest, expectedSHA256)
	}
	var src BundleSource
	if err := json.Unmarshal(raw, &src); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRule, err)
	}
	if len(src.Rules) > MaxBundleRules {
		return nil, ErrBundleTooLarge
	}
	byHook := make(map[string][]Rule)
	seenIDs := make(map[string]struct{}, len(src.Rules))
	for _, r := range src.Rules {
		if r.ID == "" || r.Hook == "" {
			return nil, fmt.Errorf("%w: rule missing id or hook", ErrInvalidRule)
		}
		if _, dup := seenIDs[r.ID]; dup {
			return nil, fmt.Errorf("%w: duplicate rule id %q", ErrInvalidRule, r.ID)
		}
		seenIDs[r.ID] = struct{}{}
		if r.When != nil {
			if err := validateExpr(r.When, 0); err != nil {
				return nil, err
			}
		}
		if r.Enabled {
			byHook[r.Hook] = append(byHook[r.Hook], r)
		}
	}
	ver := src.Version
	if ver == "" {
		ver = digest[:shortVersionChars]
	}
	compiled := &CompiledBundle{
		Version:      ver,
		SHA256:       digest,
		LoadedAtUnix: time.Now().UTC().Unix(),
		byHook:       byHook,
	}
	e.active.Store(compiled)
	return compiled, nil
}

func validateExpr(node *Expr, depth int) error {
	if depth > MaxEvalDepth {
		return ErrEvalDepthExceed
	}
	switch node.Op {
	case OpAnd, OpOr:
		if len(node.Children) == 0 {
			return fmt.Errorf("%w: %s requires children", ErrInvalidRule, node.Op)
		}
		for _, ch := range node.Children {
			if ch == nil {
				return fmt.Errorf("%w: nil child", ErrInvalidRule)
			}
			if err := validateExpr(ch, depth+1); err != nil {
				return err
			}
		}
		return nil
	case OpNot:
		if len(node.Children) != 1 || node.Children[0] == nil {
			return fmt.Errorf("%w: not requires exactly 1 child", ErrInvalidRule)
		}
		return validateExpr(node.Children[0], depth+1)
	case OpEq, OpNeq, OpGt, OpGte, OpLt, OpLte, OpIn:
		if node.Field == "" {
			return fmt.Errorf("%w: op %s requires field", ErrInvalidRule, node.Op)
		}
		return nil
	case OpHasTag:
		if node.StrVal == "" {
			return fmt.Errorf("%w: has_tag requires strVal", ErrInvalidRule)
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown op %q", ErrInvalidRule, node.Op)
	}
}

// EvalHook evaluates all enabled rules registered under hook against ctx within strict step/depth limits.
func (e *Engine) EvalHook(hook string, ctx EvalContext) ([]Action, error) {
	bundle := e.active.Load()
	if bundle == nil {
		return nil, nil
	}
	rules := bundle.byHook[hook]
	if len(rules) == 0 {
		return nil, nil
	}
	steps := 0
	var out []Action
	for _, r := range rules {
		matched := true
		if r.When != nil {
			var err error
			matched, err = evalExpr(r.When, ctx, 0, &steps)
			if err != nil {
				return nil, err
			}
		}
		if matched {
			out = append(out, r.Actions...)
		}
	}
	return out, nil
}

func evalExpr(node *Expr, ctx EvalContext, depth int, steps *int) (bool, error) {
	if depth > MaxEvalDepth {
		return false, ErrEvalDepthExceed
	}
	*steps++
	if *steps > MaxEvalSteps {
		return false, ErrEvalBudgetExceed
	}
	switch node.Op {
	case OpAnd:
		for _, ch := range node.Children {
			ok, err := evalExpr(ch, ctx, depth+1, steps)
			if err != nil || !ok {
				return false, err
			}
		}
		return true, nil
	case OpOr:
		for _, ch := range node.Children {
			ok, err := evalExpr(ch, ctx, depth+1, steps)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
		}
		return false, nil
	case OpNot:
		ok, err := evalExpr(node.Children[0], ctx, depth+1, steps)
		if err != nil {
			return false, err
		}
		return !ok, nil
	case OpEq:
		if node.StrVal != "" {
			return ctx.Strs[node.Field] == node.StrVal, nil
		}
		return ctx.Ints[node.Field] == node.IntVal, nil
	case OpNeq:
		if node.StrVal != "" {
			return ctx.Strs[node.Field] != node.StrVal, nil
		}
		return ctx.Ints[node.Field] != node.IntVal, nil
	case OpGt:
		return ctx.Ints[node.Field] > node.IntVal, nil
	case OpGte:
		return ctx.Ints[node.Field] >= node.IntVal, nil
	case OpLt:
		return ctx.Ints[node.Field] < node.IntVal, nil
	case OpLte:
		return ctx.Ints[node.Field] <= node.IntVal, nil
	case OpIn:
		return slices.Contains(node.StrList, ctx.Strs[node.Field]), nil
	case OpHasTag:
		return slices.Contains(ctx.Tags, node.StrVal), nil
	default:
		return false, fmt.Errorf("%w: %q", ErrInvalidRule, node.Op)
	}
}
