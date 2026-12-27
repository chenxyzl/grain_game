package table

import (
	"fmt"
	"strconv"
	"strings"
)

type CombatEffectElem struct {
	id                string `json:"id"`
	name              string `json:"name"`
	durationType      string `json:"durationType"`
	durationMs        int32  `json:"durationMs"`
	tickPeriodMs      int32  `json:"tickPeriodMs"`
	preset            string `json:"preset"`
	grantedTags       string `json:"grantedTags"`
	cancelTags        string `json:"cancelTags"`
	instantOpKind     string `json:"instantOpKind"`
	damageSchool      string `json:"damageSchool"`
	opBaseValue       int32  `json:"opBaseValue"`
	opScaleAttr       string `json:"opScaleAttr"`
	opScaleBps        int32  `json:"opScaleBps"`
	periodicOpKind    string `json:"periodicOpKind"`
	periodicValue     int32  `json:"periodicValue"`
	attrModSpec       string `json:"attrModSpec"`
	motionSpec        string `json:"motionSpec"`
	skillModSpec      string `json:"skillModSpec"`
	triggerSpec       string `json:"triggerSpec"`
	stackScope        string `json:"stackScope"`
	stackPolicy       string `json:"stackPolicy"`
	maxStacks         int32  `json:"maxStacks"`
	magnitudePriority int32  `json:"magnitudePriority"`
	syncScope         string `json:"syncScope"`
	auraId            uint32 `json:"auraId"`
	hostile           bool   `json:"hostile"`
	isSceneMechanism  bool   `json:"isSceneMechanism"`
}

type combatEffectTable struct {
	rowLoader[string, *CombatEffectElem] `in:"-"`
}

func (x *combatEffectTable) afterLoad() error {
	var firstErr error
	x.Range(func(k string, v *CombatEffectElem) bool {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("combat effect %q has empty id or name", k)
			return false
		}
		switch v.GetDurationType() {
		case CombatDurInstant, CombatDurTimed, CombatDurInfinite:
		default:
			firstErr = fmt.Errorf("combat effect %q has invalid durationType %q", k, v.GetDurationType())
			return false
		}
		if v.GetDurationMs() < 0 || v.GetTickPeriodMs() < 0 {
			firstErr = fmt.Errorf("combat effect %q has negative duration/tickPeriod", k)
			return false
		}
		return true
	})
	return firstErr
}

// ParseTriggerEdges 解析 triggerSpec 中声明的子效果引用与 ICD（格式：event:target:icdMs:subId1,subId2;...）。
func ParseTriggerEdges(spec string) (allSubIDs []string, zeroICDSubIDs []string) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	for _, entry := range strings.Split(spec, ";") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, ":")
		if len(parts) < 4 {
			continue
		}
		icdMs, _ := strconv.Atoi(strings.TrimSpace(parts[2]))
		for _, sub := range strings.Split(parts[3], ",") {
			sub = strings.TrimSpace(sub)
			if sub == "" {
				continue
			}
			allSubIDs = append(allSubIDs, sub)
			if icdMs <= 0 {
				zeroICDSubIDs = append(zeroICDSubIDs, sub)
			}
		}
	}
	return allSubIDs, zeroICDSubIDs
}

func (x *combatEffectTable) check(root *Table) error {
	// 1. 外键校验：Preset、Aura、Trigger SubEffectIDs、SkillMod ExtraHit
	zeroAdj := make(map[string][]string)
	var firstErr error
	x.Range(func(k string, v *CombatEffectElem) bool {
		if p := strings.TrimSpace(v.GetPreset()); p != "" {
			if root.StatePresetTable == nil || root.StatePresetTable.GetById(p) == nil {
				firstErr = fmt.Errorf("combat effect %q references missing state preset %q", k, p)
				return false
			}
		}
		if aid := v.GetAuraId(); aid > 0 {
			if root.AuraTable == nil || root.AuraTable.GetById(aid) == nil {
				firstErr = fmt.Errorf("combat effect %q references missing auraId=%d", k, aid)
				return false
			}
		}
		allSubs, zeroSubs := ParseTriggerEdges(v.GetTriggerSpec())
		for _, subID := range allSubs {
			if x.GetById(subID) == nil {
				firstErr = fmt.Errorf("combat effect %q trigger references missing subEffectId %q", k, subID)
				return false
			}
		}
		if len(zeroSubs) > 0 {
			zeroAdj[k] = append(zeroAdj[k], zeroSubs...)
		}
		// 校验 skillModSpec 中 extra_hit / extra_self 引用的效果存在
		if sm := strings.TrimSpace(v.GetSkillModSpec()); sm != "" {
			for _, entry := range strings.Split(sm, ";") {
				for _, token := range strings.Split(entry, "|") {
					token = strings.TrimSpace(token)
					var refList string
					switch {
					case strings.HasPrefix(token, CombatSkillModExtraHitPrefix):
						refList = strings.TrimPrefix(token, CombatSkillModExtraHitPrefix)
					case strings.HasPrefix(token, CombatSkillModExtraSelfPrefix):
						refList = strings.TrimPrefix(token, CombatSkillModExtraSelfPrefix)
					default:
						continue
					}
					for _, eid := range strings.Split(refList, ",") {
						eid = strings.TrimSpace(eid)
						if eid != "" && x.GetById(eid) == nil {
							firstErr = fmt.Errorf("combat effect %q skillMod references missing effect %q", k, eid)
							return false
						}
					}
				}
			}
		}
		return true
	})
	if firstErr != nil {
		return firstErr
	}

	// 2. 0-ICD 静态触发环检测（DFS 三色标记，防止配置级死循环）
	const (
		colorWhite uint8 = 0
		colorGray  uint8 = 1
		colorBlack uint8 = 2
	)
	color := make(map[string]uint8, len(zeroAdj))
	var dfs func(node string) error
	dfs = func(node string) error {
		color[node] = colorGray
		for _, nxt := range zeroAdj[node] {
			if color[nxt] == colorGray {
				return fmt.Errorf("combat effect 0-ICD trigger cycle detected involving %q -> %q", node, nxt)
			}
			if color[nxt] == colorWhite {
				if err := dfs(nxt); err != nil {
					return err
				}
			}
		}
		color[node] = colorBlack
		return nil
	}
	for node := range zeroAdj {
		if color[node] == colorWhite {
			if err := dfs(node); err != nil {
				return err
			}
		}
	}
	return nil
}
