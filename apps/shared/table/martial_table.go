package table

import (
	"fmt"
	"strconv"
	"strings"
)

// MartialElem 定义门派专属武学心法（支持不同门派共用同武器类型但拥有不同心法、技能组与易武连招）。
type MartialElem struct {
	id               string `json:"id"`
	name             string `json:"name"`
	sectId           string `json:"sectId"`
	weaponType       string `json:"weaponType"`
	weaponModel      uint32 `json:"weaponModel"`
	role             string `json:"role"`
	skillIds         string `json:"skillIds"`
	passiveEffectIds string `json:"passiveEffectIds"`
	switchSkillId    uint32 `json:"switchSkillId"`
	switchCooldownMs int32  `json:"switchCooldownMs"`
}

type martialTable struct {
	rowLoader[string, *MartialElem] `in:"-"`
}

func (x *martialTable) afterLoad() error {
	var firstErr error
	x.Range(func(k string, v *MartialElem) bool {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("martial %q has empty id or name", k)
			return false
		}
		if strings.TrimSpace(v.GetWeaponType()) == "" {
			firstErr = fmt.Errorf("martial %q has empty weaponType", k)
			return false
		}
		// 去奶妈静态守卫：所有心法定位仅允许 T（防御控场）或 D（输出破定），禁止任何奶妈定位
		role := strings.TrimSpace(v.GetRole())
		if role != MartialRoleTank && role != MartialRoleDPS {
			firstErr = fmt.Errorf("no-healer guard rejected martial %q (%s) with invalid role %q (only %q or %q allowed)",
				k, v.GetName(), role, MartialRoleTank, MartialRoleDPS)
			return false
		}
		if v.GetSwitchCooldownMs() < 0 {
			firstErr = fmt.Errorf("martial %q has negative switchCooldownMs", k)
			return false
		}
		return true
	})
	return firstErr
}

// ParseUint32CSV 解析逗号分隔的无符号 32 位技能 ID 列表。
func ParseUint32CSV(raw string) ([]uint32, error) {
	parts := splitCSVTrim(raw)
	if len(parts) == 0 {
		return nil, nil
	}
	out := make([]uint32, 0, len(parts))
	for _, s := range parts {
		n, err := strconv.ParseUint(s, 10, 32)
		if err != nil || n == 0 {
			return nil, fmt.Errorf("invalid uint32 id %q", s)
		}
		out = append(out, uint32(n))
	}
	return out, nil
}

func (x *martialTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k string, v *MartialElem) bool {
		if root.SectTable == nil || root.SectTable.GetById(strings.TrimSpace(v.GetSectId())) == nil {
			firstErr = fmt.Errorf("martial %q references missing sectId %q", k, v.GetSectId())
			return false
		}
		sids, err := ParseUint32CSV(v.GetSkillIds())
		if err != nil || len(sids) == 0 {
			firstErr = fmt.Errorf("martial %q has invalid or empty skillIds %q: %v", k, v.GetSkillIds(), err)
			return false
		}
		if root.SkillTable == nil {
			firstErr = fmt.Errorf("martial %q requires SkillTable", k)
			return false
		}
		for _, sid := range sids {
			if root.SkillTable.GetById(sid) == nil {
				firstErr = fmt.Errorf("martial %q references missing skillId=%d", k, sid)
				return false
			}
		}
		if sw := v.GetSwitchSkillId(); sw > 0 {
			if root.SkillTable.GetById(sw) == nil {
				firstErr = fmt.Errorf("martial %q references missing switchSkillId=%d", k, sw)
				return false
			}
		}
		for _, eid := range splitCSVTrim(v.GetPassiveEffectIds()) {
			if root.CombatEffectTable == nil {
				firstErr = fmt.Errorf("martial %q requires CombatEffectTable", k)
				return false
			}
			ef := root.CombatEffectTable.GetById(eid)
			if ef == nil {
				firstErr = fmt.Errorf("martial %q references missing passiveEffectId %q", k, eid)
				return false
			}
			if ef.GetDurationType() != CombatDurInfinite {
				firstErr = fmt.Errorf("martial %q passiveEffectId %q must have durationType=%q, got %q", k, eid, CombatDurInfinite, ef.GetDurationType())
				return false
			}
		}
		return true
	})
	return firstErr
}
