package table

import "fmt"

type EffectElem struct {
	id         int32  `json:"id"`
	name       string `json:"name"`
	des        string `json:"des"`
	effectType string `json:"effectType"`
	param1     int64  `json:"param1"`
	param2     int64  `json:"param2"`
	param3     int64  `json:"param3"`
	strParam   string `json:"strParam"`
}

type effectTable struct {
	rowLoader[int32, *EffectElem] `in:"-"`
}

func (x *effectTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k int32, v *EffectElem) bool {
		if v.GetEffectType() == EffectTypeLootBox {
			dropID := int32(v.GetParam1())
			if root.DropTable == nil || root.DropTable.GetById(dropID) == nil {
				firstErr = fmt.Errorf("effect %d (loot_box) references missing dropId=%d", k, dropID)
				return false
			}
		}
		return true
	})
	return firstErr
}
