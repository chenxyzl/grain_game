package scene

import (
	"testing"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestTownAndHotspot(t *testing.T) {
	t.Setenv("GRAIN_SAFE_CAP", "4")
	t.Setenv("GRAIN_SAFE_RECT", "-3200,-3200,3200,3200")
	s := New()
	s.capacity = 2
	s.policy = policyFromEnv(2)
	if s.capAt(point{X: 3200}) != 2 || s.capAt(point{}) != 4 {
		t.Fatal("town boundary")
	}
	now := time.Now()
	add := func(n uint64, x, y int32) {
		id := world.ID{Number: n}
		a := &avatar{Entity: world.Entity{ID: id}, last: now}
		s.place(a, point{X: x, Y: y})
		s.players[id] = a
	}
	add(1, -100, -100)
	add(2, -100, 100)
	add(3, 100, -100)
	if s.heated(point{}) {
		t.Fatal("town closed early")
	}
	add(4, 100, 100)
	if !s.heated(point{}) || s.cells[point{}].closed {
		t.Fatal("missed four-region crowd")
	}
	// Move a fifth player across the outer edge of the union.
	x := int32(0)
	for s.heated(point{X: x}) {
		x += 100
	}
	add(5, x, 0)
	m, err := s.move(&pbi.SceneMove{Uid: 5, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: -100}}, now.Add(time.Second))
	if err != nil || !m.EntryDenied || !m.Blocked {
		t.Fatal(m, err)
	}
}
func TestRegionLeaseAndRecovery(t *testing.T) {
	a := &regionActor{bodies: map[world.ID]*pbi.SpatialBody{}}
	now := time.Now()
	if !a.handle(&pbi.RegionOp{Token: "a"}, now).Ok || a.handle(&pbi.RegionOp{Token: "b"}, now).Ok {
		t.Fatal("concurrent lock")
	}
	now = now.Add(5 * time.Second)
	if !a.handle(&pbi.RegionOp{Token: "b"}, now).Ok || a.handle(&pbi.RegionOp{Token: "a", Phase: pbi.RegionOp_APPLY}, now).Ok {
		t.Fatal("stale owner")
	}
	if !a.handle(&pbi.RegionOp{Token: "b", Phase: pbi.RegionOp_RELEASE}, now).Ok {
		t.Fatal("unlock")
	}
}
