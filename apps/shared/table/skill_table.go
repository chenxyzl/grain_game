package table

import (
	"fmt"
	"strings"
)

type SkillElem struct {
	id                  uint32 `json:"id"`
	name                string `json:"name"`
	rangeCm             int32  `json:"rangeCm"`
	cooldownMs          int32  `json:"cooldownMs"`
	baseDamage          int32  `json:"baseDamage"`
	healAmount          int32  `json:"healAmount"`
	buffAttackBonus     int32  `json:"buffAttackBonus"`
	buffDurationMs      int32  `json:"buffDurationMs"`
	selfOnly            bool   `json:"selfOnly"`
	windupMs            int32  `json:"windupMs"`
	recoveryMs          int32  `json:"recoveryMs"`
	interruptibleByMove bool   `json:"interruptibleByMove"`
	interruptibleByCC   bool   `json:"interruptibleByCC"`
	requireLOS          bool   `json:"requireLOS"`
}

type skillTable struct {
	rowLoader[uint32, *SkillElem] `in:"-"`
}

func (x *skillTable) afterLoad() error {
	var firstErr error
	x.Range(func(k uint32, v *SkillElem) bool {
		if strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("skill %d has empty name", k)
			return false
		}
		if v.GetRangeCm() < 0 || v.GetCooldownMs() < 0 || v.GetWindupMs() < 0 || v.GetRecoveryMs() < 0 {
			firstErr = fmt.Errorf("skill %d has negative range/timing field", k)
			return false
		}
		return true
	})
	return firstErr
}

func (x *skillTable) check(_ *Table) error { return nil }
