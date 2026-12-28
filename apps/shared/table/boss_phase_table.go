package table

import (
	"fmt"
	"slices"
	"strings"
)

// BossPhaseElem 定义团本 Boss 的多阶段血量触发点与阶段专属机制循环脚本。
type BossPhaseElem struct {
	id           string `json:"id"`
	raidId       string `json:"raidId"`
	phaseIndex   int32  `json:"phaseIndex"`
	hpTriggerPct int32  `json:"hpTriggerPct"`
	mechanicType string `json:"mechanicType"`
	skillId      uint32 `json:"skillId"`
	intervalSec  int32  `json:"intervalSec"`
	bannerText   string `json:"bannerText"`
}

type bossPhaseTable struct {
	rowLoader[string, *BossPhaseElem] `in:"-"`
}

func isValidBossMechanic(m string) bool {
	switch m {
	case BossMechBurst, BossMechGaze, BossMechTether, BossMechSplit, BossMechCorruptZone, BossMechShieldWall:
		return true
	default:
		return false
	}
}

func (x *bossPhaseTable) afterLoad() error {
	seenPhases := make(map[string]string)
	var firstErr error
	x.Range(func(k string, v *BossPhaseElem) bool {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v.GetRaidId()) == "" {
			firstErr = fmt.Errorf("boss phase %q has empty id or raidId", k)
			return false
		}
		if v.GetPhaseIndex() <= 0 {
			firstErr = fmt.Errorf("boss phase %q phaseIndex %d must be >= 1", k, v.GetPhaseIndex())
			return false
		}
		if v.GetHpTriggerPct() <= 0 || v.GetHpTriggerPct() > 100 {
			firstErr = fmt.Errorf("boss phase %q hpTriggerPct %d out of range (0..100]", k, v.GetHpTriggerPct())
			return false
		}
		mech := strings.TrimSpace(v.GetMechanicType())
		if !isValidBossMechanic(mech) {
			firstErr = fmt.Errorf("boss phase %q has unknown mechanicType %q", k, mech)
			return false
		}
		if v.GetIntervalSec() <= 0 {
			firstErr = fmt.Errorf("boss phase %q intervalSec must be > 0", k)
			return false
		}
		pk := fmt.Sprintf("%s:%d", strings.TrimSpace(v.GetRaidId()), v.GetPhaseIndex())
		if prev, dup := seenPhases[pk]; dup {
			firstErr = fmt.Errorf("boss phase %q duplicates raid phase (%s) owned by %q", k, pk, prev)
			return false
		}
		seenPhases[pk] = k
		return true
	})
	return firstErr
}

func (x *bossPhaseTable) check(root *Table) error {
	var firstErr error
	byRaid := make(map[string][]*BossPhaseElem)
	x.Range(func(k string, v *BossPhaseElem) bool {
		rid := strings.TrimSpace(v.GetRaidId())
		if root.RaidTable == nil || root.RaidTable.GetById(rid) == nil {
			firstErr = fmt.Errorf("boss phase %q references missing raidId %q", k, v.GetRaidId())
			return false
		}
		if sid := v.GetSkillId(); sid > 0 {
			if root.SkillTable == nil || root.SkillTable.GetById(sid) == nil {
				firstErr = fmt.Errorf("boss phase %q references missing skillId=%d", k, sid)
				return false
			}
		}
		byRaid[rid] = append(byRaid[rid], v)
		return true
	})
	if firstErr != nil {
		return firstErr
	}
	// 校验每个团本至少配置 1 个阶段、阶段序号从 1 起严格连续且触发血量严格递减
	if root.RaidTable != nil {
		root.RaidTable.Range(func(rid string, _ *RaidElem) bool {
			rid = strings.TrimSpace(rid)
			ps := byRaid[rid]
			if len(ps) == 0 {
				firstErr = fmt.Errorf("raid %q has no boss phases configured", rid)
				return false
			}
			slices.SortFunc(ps, func(a, b *BossPhaseElem) int {
				return int(a.GetPhaseIndex() - b.GetPhaseIndex())
			})
			prevHP := int32(101)
			for i, p := range ps {
				wantIdx := int32(i + 1)
				if p.GetPhaseIndex() != wantIdx {
					firstErr = fmt.Errorf("raid %q boss phases must be contiguous starting at 1, got %d at pos %d", rid, p.GetPhaseIndex(), wantIdx)
					return false
				}
				if p.GetHpTriggerPct() >= prevHP {
					firstErr = fmt.Errorf("raid %q boss phase %d hpTriggerPct=%d must be strictly less than previous phase %d", rid, p.GetPhaseIndex(), p.GetHpTriggerPct(), prevHP)
					return false
				}
				prevHP = p.GetHpTriggerPct()
			}
			return true
		})
	}
	return firstErr
}
