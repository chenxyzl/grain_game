package internal

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/table"
)

const (
	maxConditionDepth = 8
)

// ConditionContext carries the read-only evaluation context for a single PlayerActor.
type ConditionContext struct {
	Player iface.IPlayer
	Clock  *gameclock.Clock
	Now    time.Time
}

func (c ConditionContext) resolvedClock() *gameclock.Clock {
	if c.Clock != nil {
		return c.Clock
	}
	return gameclock.Default()
}

func (c ConditionContext) resolvedNow() time.Time {
	if !c.Now.IsZero() {
		return c.Now
	}
	return c.resolvedClock().Now()
}

// ConditionNode is a programmatic representation of a single or composite condition
// (mirrors table.ConditionElem so callers can evaluate either Excel rows or in-memory trees).
type ConditionNode struct {
	ID       int32
	Type     string
	Param1   int64
	Param2   int64
	StrParam string
	Children []ConditionNode
	ChildIDs []int32
}

// ConditionEvaluator evaluates one concrete condition type and returns nil on pass
// or a structured *errcode.BizError on failure.
type ConditionEvaluator func(engine *ConditionEngine, ctx ConditionContext, node ConditionNode, depth int) error

// ConditionEngine evaluates Excel-backed or programmatic condition trees without mutexes.
// Handlers are registered at startup and read-only during gameplay evaluation.
type ConditionEngine struct {
	evaluators map[string]ConditionEvaluator
}

func NewDefaultConditionEngine() *ConditionEngine {
	e := &ConditionEngine{
		evaluators: make(map[string]ConditionEvaluator, 10),
	}
	e.Register(table.CondTypeFaction, evalCondFaction)
	e.Register(table.CondTypeHasItem, evalCondHasItem)
	e.Register(table.CondTypeHasCurrency, evalCondHasCurrency)
	e.Register(table.CondTypeHasMount, evalCondHasMount)
	e.Register(table.CondTypeHasAchievement, evalCondHasAchievement)
	e.Register(table.CondTypeQuestCompleted, evalCondQuestCompleted)
	e.Register(table.CondTypeLogicDayGTE, evalCondLogicDayGTE)
	e.Register(table.CondTypeTimeWindow, evalCondTimeWindow)
	e.Register(table.CondTypeAll, evalCondAll)
	e.Register(table.CondTypeAny, evalCondAny)
	return e
}

// Register adds or replaces an evaluator for condType (call during initialization).
func (e *ConditionEngine) Register(condType string, fn ConditionEvaluator) {
	if e.evaluators == nil {
		e.evaluators = make(map[string]ConditionEvaluator)
	}
	e.evaluators[strings.TrimSpace(condType)] = fn
}

// EvalID looks up condID in the active ConditionTable snapshot and evaluates it against ctx.
func (e *ConditionEngine) EvalID(ctx ConditionContext, condID int32) error {
	return e.evalIDDepth(ctx, condID, 0)
}

// EvalNode evaluates a programmatic ConditionNode against ctx.
func (e *ConditionEngine) EvalNode(ctx ConditionContext, node ConditionNode) error {
	return e.evalNodeDepth(ctx, node, 0)
}

func (e *ConditionEngine) evalIDDepth(ctx ConditionContext, condID int32, depth int) error {
	if depth >= maxConditionDepth {
		return errcode.ErrConditionDepthExceeded
	}
	tbl := table.Get()
	if tbl == nil || tbl.ConditionTable == nil {
		return errcode.ErrConditionUnknown.WithParams(strconv.Itoa(int(condID)))
	}
	row := tbl.ConditionTable.GetById(condID)
	if row == nil {
		return errcode.ErrConditionUnknown.WithParams(strconv.Itoa(int(condID)))
	}
	node := ConditionNode{
		ID:       row.GetId(),
		Type:     row.GetCondType(),
		Param1:   row.GetParam1(),
		Param2:   row.GetParam2(),
		StrParam: row.GetStrParam(),
	}
	if list := row.GetParsedChildren(); list != nil && list.Len() > 0 {
		node.ChildIDs = make([]int32, 0, list.Len())
		list.Range(func(_ int, cid int32) bool {
			node.ChildIDs = append(node.ChildIDs, cid)
			return true
		})
	}
	return e.evalNodeDepth(ctx, node, depth)
}

func (e *ConditionEngine) evalNodeDepth(ctx ConditionContext, node ConditionNode, depth int) error {
	if depth >= maxConditionDepth {
		return errcode.ErrConditionDepthExceeded
	}
	if ctx.Player == nil {
		return errcode.ErrConditionNotMet.WithParams(node.Type, "nil_player")
	}
	fn, ok := e.evaluators[node.Type]
	if !ok {
		return errcode.ErrConditionUnknown.WithParams(node.Type)
	}
	return fn(e, ctx, node, depth)
}

func evalCondFaction(_ *ConditionEngine, ctx ConditionContext, node ConditionNode, _ int) error {
	baseMod, ok := giface.Get[iface.IBase](ctx.Player)
	if !ok || int64(baseMod.GetFaction()) != node.Param1 {
		return errcode.ErrConditionNotMet.WithParams(table.CondTypeFaction, strconv.FormatInt(node.Param1, 10))
	}
	return nil
}

func evalCondHasItem(_ *ConditionEngine, ctx ConditionContext, node ConditionNode, _ int) error {
	bagMod, ok := giface.Get[iface.IBag](ctx.Player)
	if !ok {
		return errcode.ErrConditionNotMet.WithParams(table.CondTypeHasItem, strconv.FormatInt(node.Param1, 10))
	}
	need := int32(node.Param2)
	if need <= 0 {
		need = 1
	}
	if bagMod.CountByTemplate(uint64(node.Param1)) < need {
		return errcode.ErrConditionNotMet.WithParams(
			table.CondTypeHasItem,
			strconv.FormatInt(node.Param1, 10),
			strconv.FormatInt(int64(need), 10),
		)
	}
	return nil
}

func evalCondHasCurrency(_ *ConditionEngine, ctx ConditionContext, node ConditionNode, _ int) error {
	walletMod, ok := giface.Get[iface.IWallet](ctx.Player)
	if !ok {
		return errcode.ErrConditionNotMet.WithParams(table.CondTypeHasCurrency, node.StrParam)
	}
	cur := iface.CurrencyType(strings.TrimSpace(node.StrParam))
	if walletMod.Balance(cur) < node.Param1 {
		return errcode.ErrConditionNotMet.WithParams(table.CondTypeHasCurrency, string(cur), strconv.FormatInt(node.Param1, 10))
	}
	return nil
}

func evalCondHasMount(_ *ConditionEngine, ctx ConditionContext, node ConditionNode, _ int) error {
	mountMod, ok := giface.Get[iface.IMount](ctx.Player)
	if !ok || !mountMod.HasMount(uint32(node.Param1)) {
		return errcode.ErrConditionNotMet.WithParams(table.CondTypeHasMount, strconv.FormatInt(node.Param1, 10))
	}
	return nil
}

func evalCondHasAchievement(_ *ConditionEngine, ctx ConditionContext, node ConditionNode, _ int) error {
	achMod, ok := giface.Get[iface.IAchievement](ctx.Player)
	if !ok || !slices.Contains(achMod.UnlockedIDs(), strings.TrimSpace(node.StrParam)) {
		return errcode.ErrConditionNotMet.WithParams(table.CondTypeHasAchievement, node.StrParam)
	}
	return nil
}

func evalCondQuestCompleted(_ *ConditionEngine, ctx ConditionContext, node ConditionNode, _ int) error {
	questMod, ok := giface.Get[iface.IQuest](ctx.Player)
	if !ok {
		return errcode.ErrConditionNotMet.WithParams(table.CondTypeQuestCompleted, node.StrParam)
	}
	target := strings.TrimSpace(node.StrParam)
	for _, qp := range questMod.List() {
		if qp.QuestID == target && qp.Completed {
			return nil
		}
	}
	return errcode.ErrConditionNotMet.WithParams(table.CondTypeQuestCompleted, target)
}

func evalCondLogicDayGTE(_ *ConditionEngine, ctx ConditionContext, node ConditionNode, _ int) error {
	curDay := ctx.resolvedClock().LogicDayKey(ctx.resolvedNow())
	if int64(curDay) < node.Param1 {
		return errcode.ErrConditionNotMet.WithParams(table.CondTypeLogicDayGTE, strconv.FormatInt(node.Param1, 10))
	}
	return nil
}

func evalCondTimeWindow(_ *ConditionEngine, ctx ConditionContext, node ConditionNode, _ int) error {
	nowUnix := ctx.resolvedNow().UTC().Unix()
	if (node.Param1 > 0 && nowUnix < node.Param1) || (node.Param2 > 0 && nowUnix > node.Param2) {
		return errcode.ErrConditionNotMet.WithParams(
			table.CondTypeTimeWindow,
			strconv.FormatInt(node.Param1, 10),
			strconv.FormatInt(node.Param2, 10),
		)
	}
	return nil
}

func evalCondAll(e *ConditionEngine, ctx ConditionContext, node ConditionNode, depth int) error {
	for _, cid := range node.ChildIDs {
		if err := e.evalIDDepth(ctx, cid, depth+1); err != nil {
			return err
		}
	}
	for _, child := range node.Children {
		if err := e.evalNodeDepth(ctx, child, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func evalCondAny(e *ConditionEngine, ctx ConditionContext, node ConditionNode, depth int) error {
	var lastErr error
	for _, cid := range node.ChildIDs {
		err := e.evalIDDepth(ctx, cid, depth+1)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	for _, child := range node.Children {
		err := e.evalNodeDepth(ctx, child, depth+1)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return lastErr
	}
	return errcode.ErrConditionNotMet.WithParams(table.CondTypeAny)
}
