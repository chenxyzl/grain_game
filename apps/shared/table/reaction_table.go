package table

import (
	"fmt"
	"strings"
)

type ReactionElem struct {
	id                    string `json:"id"`
	name                  string `json:"name"`
	triggerType           string `json:"triggerType"`
	requireTags           string `json:"requireTags"`
	requireDistinctPrefix string `json:"requireDistinctPrefix"`
	requireDistinctCount  int32  `json:"requireDistinctCount"`
	zoneFieldTag          string `json:"zoneFieldTag"`
	deliveryFinisherTag   string `json:"deliveryFinisherTag"`
	icdMs                 int32  `json:"icdMs"`
	consumeTags           string `json:"consumeTags"`
	resultEffectId        string `json:"resultEffectId"`
	appendHitEffectIds    string `json:"appendHitEffectIds"`
}

type reactionTable struct {
	rowLoader[string, *ReactionElem] `in:"-"`
}

func (x *reactionTable) afterLoad() error {
	var firstErr error
	x.Range(func(k string, v *ReactionElem) bool {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("reaction %q has empty id or name", k)
			return false
		}
		switch v.GetTriggerType() {
		case ReactionTypeUnitTags, ReactionTypeZoneDelivery:
		default:
			firstErr = fmt.Errorf("reaction %q has invalid triggerType %q", k, v.GetTriggerType())
			return false
		}
		return true
	})
	return firstErr
}

func (x *reactionTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k string, v *ReactionElem) bool {
		if resID := strings.TrimSpace(v.GetResultEffectId()); resID != "" {
			if root.CombatEffectTable == nil || root.CombatEffectTable.GetById(resID) == nil {
				firstErr = fmt.Errorf("reaction %q references missing resultEffectId %q", k, resID)
				return false
			}
		}
		for _, eid := range splitCSVTrim(v.GetAppendHitEffectIds()) {
			if root.CombatEffectTable == nil || root.CombatEffectTable.GetById(eid) == nil {
				firstErr = fmt.Errorf("reaction %q references missing appendHitEffectId %q", k, eid)
				return false
			}
		}
		return true
	})
	return firstErr
}

func splitCSVTrim(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
