package scene

import (
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"testing"
	"time"
)

func TestMirror(t *testing.T) {
	a := &regionActor{bodies: make(map[world.ID]*pbi.SpatialBody)}
	put := func(x int32) {
		b := &pbi.SpatialBody{Uid: 1, X: x}
		id := identity(b)
		a.log.record(a.bodies[id], b)
		a.bodies[id] = b
	}
	put(-100)
	m := new(mirror)
	first := a.delta(&pbi.RegionCursor{})
	if !first.Full || !m.merge(first) || len(m.bodies) != 1 {
		t.Fatal("missing snapshot")
	}
	if d := a.delta(m.cursor); d.Full || len(d.Changed)+len(d.Removed) != 0 {
		t.Fatal("unnecessary data")
	}
	put(-200)
	put(-300)
	d := a.delta(m.cursor)
	if d.Full || len(d.Changed) != 1 || d.Changed[0].X != -300 || !m.merge(d) || m.merge(first) {
		t.Fatal("delta order")
	}
	put(-11000)
	if !m.merge(a.delta(m.cursor)) || len(m.bodies) != 0 {
		t.Fatal("stale ghost")
	}
	for range historySize + 1 {
		put(-5)
	}
	if d := a.delta(m.cursor); !d.Full || !m.merge(d) || len(m.bodies) != 1 {
		t.Fatal("history recovery")
	}
	a.log = journal{}
	if d := a.delta(m.cursor); !d.Full || !m.merge(d) {
		t.Fatal("activation recovery")
	}
}
func TestInteriorFrame(t *testing.T) {
	now := time.Unix(100, 0)
	b := &pbi.SpatialBody{Uid: 7, X: 8000, Y: 8000, Epoch: 1, Speed: 600, Revision: 1, Updated: now.UnixNano()}
	a := &regionActor{capacity: 128, bodies: map[world.ID]*pbi.SpatialBody{identity(b): b}}
	r := &pbi.SceneMove{Uid: 7, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: 30}}
	now = now.Add(framePeriod)
	n := frameNumber(now)
	if out := a.localStep(r, n, now); out == nil || out.Blocked || out.X != 8030 {
		t.Fatal(out)
	}
	if out := a.localStep(r, n, now); out == nil || !out.Blocked {
		t.Fatal("double frame credit")
	}
	a.token = "other"
	a.until = now.Add(time.Second)
	if a.localStep(r, n, now) != nil {
		t.Fatal("lease bypass")
	}
}
