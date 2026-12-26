package table

import (
	"fmt"
	"strings"
)

type MonsterElem struct {
	id             uint64 `json:"id"`
	name           string `json:"name"`
	maxHp          int32  `json:"maxHp"`
	attack         int32  `json:"attack"`
	defense        int32  `json:"defense"`
	spawnX         int32  `json:"spawnX"`
	spawnY         int32  `json:"spawnY"`
	faction        uint32 `json:"faction"`
	aggroRadiusCm  int32  `json:"aggroRadiusCm"`
	leashRadiusCm  int32  `json:"leashRadiusCm"`
	respawnDelayMs int32  `json:"respawnDelayMs"`
}

type monsterTable struct {
	rowLoader[uint64, *MonsterElem] `in:"-"`
}

func (x *monsterTable) afterLoad() error {
	var firstErr error
	x.Range(func(k uint64, v *MonsterElem) bool {
		if strings.TrimSpace(v.GetName()) == "" {
			firstErr = fmt.Errorf("monster %d has empty name", k)
			return false
		}
		if v.GetMaxHp() <= 0 || v.GetRespawnDelayMs() < 0 {
			firstErr = fmt.Errorf("monster %d has invalid hp/respawn", k)
			return false
		}
		return true
	})
	return firstErr
}

func (x *monsterTable) check(_ *Table) error { return nil }
