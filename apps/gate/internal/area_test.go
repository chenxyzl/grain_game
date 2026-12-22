package internal

import (
	"grain_game/proto/gen/ret"
	"testing"
)

func TestAreaDelta(t *testing.T) {
	v := new(areaView)
	a := &ret.Move_Nearby{Id: 1}
	b := &ret.Move_Nearby{Id: 1, Npc: true}
	d := v.diff([]*ret.Move_Nearby{a, b})
	if !d.Initial || d.Sequence != 1 || len(d.Entered) != 2 {
		t.Fatal(d)
	}
	if v.diff([]*ret.Move_Nearby{b, a}) != nil {
		t.Fatal("unchanged")
	}
	d = v.diff([]*ret.Move_Nearby{{Id: 1, SpeedCm: 900}})
	if d.Initial || d.Sequence != 2 || len(d.Updated) != 1 || len(d.Left) != 1 || !d.Left[0].Npc {
		t.Fatal(d)
	}
}
