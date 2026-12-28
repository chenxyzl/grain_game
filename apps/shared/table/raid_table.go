package table

import (
	"fmt"
	"strings"
)

// RaidElem 定义 5/10/20 人 × 普通/英雄 去奶妈机制团本模板。
type RaidElem struct {
	id                 string `json:"id"`
	name               string `json:"name"`
	raidSize           int32  `json:"raidSize"`
	difficulty         string `json:"difficulty"`
	bossMonsterId      uint64 `json:"bossMonsterId"`
	bossName           string `json:"bossName"`
	hpScaleBps         int32  `json:"hpScaleBps"`
	atkScaleBps        int32  `json:"atkScaleBps"`
	poiseScaleBps      int32  `json:"poiseScaleBps"`
	enrageSec          int32  `json:"enrageSec"`
	mechanisms         string `json:"mechanisms"`
	springCooldownSec  int32  `json:"springCooldownSec"`
	pillarCooldownSec  int32  `json:"pillarCooldownSec"`
	rewardGold         int64  `json:"rewardGold"`
	rewardMaterialId   uint64 `json:"rewardMaterialId"`
	rewardMaterialCnt  int32  `json:"rewardMaterialCnt"`
}

type raidTable struct {
	rowLoader[string, *RaidElem] `in:"-"`
}

func isValidRaidSize(sz int32) bool {
	return sz == RaidSize5 || sz == RaidSize10 || sz == RaidSize20
}

func isValidRaidDifficulty(diff string) bool {
	return diff == RaidDiffNormal || diff == RaidDiffHeroic
}

func isValidRaidMechanism(mech string) bool {
	return mech == RaidMechHealSpring || mech == RaidMechBreakPillar
}

func (x *raidTable) afterLoad() error {
	var firstErr error
	x.Range(func(k string, v *RaidElem) bool {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v.GetName()) == "" || strings.TrimSpace(v.GetBossName()) == "" {
			firstErr = fmt.Errorf("raid %q has empty id, name, or bossName", k)
			return false
		}
		if !isValidRaidSize(v.GetRaidSize()) {
			firstErr = fmt.Errorf("raid %q has invalid raidSize %d (only 5/10/20 allowed)", k, v.GetRaidSize())
			return false
		}
		diff := strings.TrimSpace(v.GetDifficulty())
		if !isValidRaidDifficulty(diff) {
			firstErr = fmt.Errorf("raid %q has invalid difficulty %q (only %q or %q allowed)", k, diff, RaidDiffNormal, RaidDiffHeroic)
			return false
		}
		if v.GetHpScaleBps() <= 0 || v.GetAtkScaleBps() <= 0 || v.GetPoiseScaleBps() <= 0 || v.GetEnrageSec() <= 0 {
			firstErr = fmt.Errorf("raid %q has non-positive scale or enrageSec", k)
			return false
		}
		if v.GetRewardGold() < 0 || v.GetRewardMaterialCnt() < 0 {
			firstErr = fmt.Errorf("raid %q has negative reward values", k)
			return false
		}
		for _, m := range splitCSVTrim(v.GetMechanisms()) {
			if !isValidRaidMechanism(m) {
				firstErr = fmt.Errorf("raid %q has unknown scene mechanism %q", k, m)
				return false
			}
		}
		return true
	})
	return firstErr
}

func (x *raidTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k string, v *RaidElem) bool {
		if root.MonsterTable == nil || root.MonsterTable.GetById(v.GetBossMonsterId()) == nil {
			firstErr = fmt.Errorf("raid %q references missing bossMonsterId=%d", k, v.GetBossMonsterId())
			return false
		}
		if mid := v.GetRewardMaterialId(); mid > 0 {
			if root.ItemTable == nil || root.ItemTable.GetById(mid) == nil {
				firstErr = fmt.Errorf("raid %q references missing rewardMaterialId=%d", k, mid)
				return false
			}
		}
		return true
	})
	return firstErr
}
