package table

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/chenxyzl/gsgen/gsmodel"
)

const (
	CondTypeFaction        = "faction"
	CondTypeHasItem        = "has_item"
	CondTypeHasCurrency    = "has_currency"
	CondTypeHasMount       = "has_mount"
	CondTypeHasAchievement = "has_achievement"
	CondTypeQuestCompleted = "quest_completed"
	CondTypeLogicDayGTE    = "logic_day_gte"
	CondTypeTimeWindow     = "time_window"
	CondTypeAll            = "all"
	CondTypeAny            = "any"

	condChildSep     = "&"
	condCurrencyGold = "gold"
	condCurrencyGems = "gems"
)

type ConditionElem struct {
	id             int32                 `json:"id"`
	name           string                `json:"name"`
	des            string                `json:"des"`
	condType       string                `json:"condType"`
	param1         int64                 `json:"param1"`
	param2         int64                 `json:"param2"`
	strParam       string                `json:"strParam"`
	childrenRaw    string                `json:"children"`
	parsedChildren *gsmodel.AList[int32] `json:"-"`
}

type conditionTable struct {
	rowLoader[int32, *ConditionElem] `in:"-"`
}

func isValidCondType(t string) bool {
	switch t {
	case CondTypeFaction,
		CondTypeHasItem,
		CondTypeHasCurrency,
		CondTypeHasMount,
		CondTypeHasAchievement,
		CondTypeQuestCompleted,
		CondTypeLogicDayGTE,
		CondTypeTimeWindow,
		CondTypeAll,
		CondTypeAny:
		return true
	default:
		return false
	}
}

func (x *conditionTable) afterLoad() error {
	var firstErr error
	x.Range(func(k int32, v *ConditionElem) bool {
		ct := strings.TrimSpace(v.GetCondType())
		if !isValidCondType(ct) {
			firstErr = fmt.Errorf("condition %d has unknown condType %q", k, ct)
			return false
		}
		v.setCondType(ct)
		children := gsmodel.NewAList[int32]()
		raw := strings.TrimSpace(v.GetChildrenRaw())
		if raw != "" {
			for _, part := range strings.Split(raw, condChildSep) {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				cid, err := strconv.ParseInt(part, 10, 32)
				if err != nil || cid <= 0 {
					firstErr = fmt.Errorf("condition %d has invalid child id %q", k, part)
					return false
				}
				children.Append(int32(cid))
			}
		}
		if (ct == CondTypeAll || ct == CondTypeAny) && children.Len() == 0 {
			firstErr = fmt.Errorf("composite condition %d (%s) requires at least one child", k, ct)
			return false
		}
		v.setParsedChildren(children)
		return true
	})
	return firstErr
}

func (x *conditionTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k int32, v *ConditionElem) bool {
		switch v.GetCondType() {
		case CondTypeHasItem:
			tid := uint64(v.GetParam1())
			if v.GetParam1() <= 0 || v.GetParam2() <= 0 {
				firstErr = fmt.Errorf("condition %d (%s) requires positive param1(templateId) and param2(count)", k, CondTypeHasItem)
				return false
			}
			if root.ItemTable == nil || root.ItemTable.GetById(tid) == nil {
				firstErr = fmt.Errorf("condition %d references missing item templateId=%d", k, tid)
				return false
			}
		case CondTypeHasCurrency:
			cur := strings.TrimSpace(v.GetStrParam())
			if cur != condCurrencyGold && cur != condCurrencyGems {
				firstErr = fmt.Errorf("condition %d (%s) has invalid currency %q", k, CondTypeHasCurrency, cur)
				return false
			}
			if v.GetParam1() < 0 {
				firstErr = fmt.Errorf("condition %d (%s) has negative amount %d", k, CondTypeHasCurrency, v.GetParam1())
				return false
			}
		case CondTypeAll, CondTypeAny:
			if list := v.GetParsedChildren(); list != nil {
				list.Range(func(_ int, childID int32) bool {
					if x.GetById(childID) == nil {
						firstErr = fmt.Errorf("condition %d references missing child conditionId=%d", k, childID)
						return false
					}
					return true
				})
			}
		}
		if firstErr != nil {
			return false
		}
		if err := x.detectCycle(k, make(map[int32]bool)); err != nil {
			firstErr = err
			return false
		}
		return true
	})
	return firstErr
}

func (x *conditionTable) detectCycle(id int32, visiting map[int32]bool) error {
	if visiting[id] {
		return fmt.Errorf("condition %d contains cyclic reference", id)
	}
	v := x.GetById(id)
	if v == nil {
		return nil
	}
	children := v.GetParsedChildren()
	if children == nil || children.Len() == 0 {
		return nil
	}
	visiting[id] = true
	defer delete(visiting, id)
	var cycleErr error
	children.Range(func(_ int, childID int32) bool {
		if err := x.detectCycle(childID, visiting); err != nil {
			cycleErr = err
			return false
		}
		return true
	})
	return cycleErr
}
