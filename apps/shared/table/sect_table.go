package table

import (
	"fmt"
	"strings"
)

// SectElem 定义门派归属、掌门 NPC、初始默认心法与每日门派日常任务配置。
type SectElem struct {
	id               string `json:"id"`
	name             string `json:"name"`
	masterNpcName    string `json:"masterNpcName"`
	defaultMartialId string `json:"defaultMartialId"`
	dailyQuestId     string `json:"dailyQuestId"`
	dailyTitle       string `json:"dailyTitle"`
	dailyTargetCount int32  `json:"dailyTargetCount"`
	dailyRewardGold  int64  `json:"dailyRewardGold"`
	dailyRewardRep   int64  `json:"dailyRewardRep"`
}

type sectTable struct {
	rowLoader[string, *SectElem] `in:"-"`
}

func (x *sectTable) afterLoad() error {
	var firstErr error
	x.Range(func(k string, v *SectElem) bool {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("sect %q has empty id or name", k)
			return false
		}
		if strings.TrimSpace(v.GetMasterNpcName()) == "" || strings.TrimSpace(v.GetDefaultMartialId()) == "" {
			firstErr = fmt.Errorf("sect %q missing masterNpcName or defaultMartialId", k)
			return false
		}
		if strings.TrimSpace(v.GetDailyQuestId()) == "" || v.GetDailyTargetCount() <= 0 {
			firstErr = fmt.Errorf("sect %q has invalid daily quest config", k)
			return false
		}
		return true
	})
	return firstErr
}

func (x *sectTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k string, v *SectElem) bool {
		if root.MartialTable == nil {
			firstErr = fmt.Errorf("sect %q requires MartialTable", k)
			return false
		}
		m := root.MartialTable.GetById(strings.TrimSpace(v.GetDefaultMartialId()))
		if m == nil {
			firstErr = fmt.Errorf("sect %q references missing defaultMartialId %q", k, v.GetDefaultMartialId())
			return false
		}
		if strings.TrimSpace(m.GetSectId()) != strings.TrimSpace(k) {
			firstErr = fmt.Errorf("sect %q defaultMartialId %q belongs to %q", k, m.GetId(), m.GetSectId())
			return false
		}
		return true
	})
	return firstErr
}
