package scene

import (
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"testing"
	"time"
)

func TestMovement(t *testing.T) {
	s := New()
	now := time.Now()
	move := func(id uint64, dx int32) *ret.Move_Reply {
		t.Helper()
		out, err := s.move(&pbi.SceneMove{Uid: id, SpeedCm: 800, Revision: 1, Input: &ret.Move_Request{Dx: dx}}, now)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if move(1, 0).X != 0 || move(2, 0).X != 100 {
		t.Fatal("spawn overlap")
	}
	now = now.Add(time.Second)
	if !move(1, 200).Blocked {
		t.Fatal("crossed occupied path")
	}
	if m := move(1, 20); m.Blocked || m.X != 20 {
		t.Fatal("tangent contact")
	}
	if !move(2, -1).Blocked || move(2, 1).Blocked {
		t.Fatal("contact resolution")
	}
	if !move(1, -1000).Blocked {
		t.Fatal("speed limit")
	}
	now = now.Add(lease)
	if move(3, 0).X != 0 || len(s.players) != 1 {
		t.Fatal("expired bodies")
	}
}
func TestCrowd(t *testing.T) {
	s := New()
	now := time.Now()
	for i := range 100 {
		r := &pbi.SceneMove{Uid: uint64(i), SpeedCm: 600, Revision: 2, Input: &ret.Move_Request{}}
		if _, err := s.move(r, now); err != nil {
			t.Fatal(err)
		}
		r.Revision = 1
		r.SpeedCm = 1000
		if _, err := s.move(r, now); err != nil || s.players[world.ID{Number: r.Uid}].speed != 600 {
			t.Fatal("stale stats")
		}
	}
	for id, a := range s.players {
		if !s.free(id, a.Position, a.Position) {
			t.Fatal("overlap")
		}
	}
}

func TestBorderAndNPC(t *testing.T) {
	s := New()
	now := time.Now()
	move := func(npc bool, x int32) *ret.Move_Reply {
		t.Helper()
		now = now.Add(time.Second)
		m, err := s.move(&pbi.SceneMove{Uid: 42, Npc: npc, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: x}}, now)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	move(false, 0)
	move(true, 0)
	if m := move(false, -1); m.Blocked || m.RegionX != -1 || m.Epoch != 2 || len(m.Nearby) != 1 || !m.Nearby[0].Npc {
		t.Fatal(m)
	}
	if m := move(true, -100); !m.Blocked || m.X != 100 || m.Epoch != 1 {
		t.Fatal(m)
	}
	if m := move(false, -150); m.Blocked {
		t.Fatal(m)
	}
	if m := move(true, -101); m.Blocked || m.RegionX != -1 || m.Epoch != 2 || len(m.Nearby) != 1 || m.Nearby[0].Npc {
		t.Fatal(m)
	}
	if m := move(true, 1); m.Blocked || m.RegionX != 0 || m.Epoch != 3 {
		t.Fatal(m)
	}
	now = now.Add(lease)
	if m := move(false, 0); len(m.Nearby) != 0 || len(s.grid) != 1 {
		t.Fatal("stale spatial index")
	}
}

func TestIsolation(t *testing.T) {
	s := New()
	s.capacity = 2
	now := time.Now()
	move := func(id uint64, dx int32) *ret.Move_Reply {
		now = now.Add(time.Second)
		out, err := s.move(&pbi.SceneMove{Uid: id, SpeedCm: 600, Revision: 1, Input: &ret.Move_Request{Dx: dx}}, now)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	move(1, 0)
	if !move(2, 0).Isolated {
		t.Fatal("did not close")
	}
	if m := move(3, 0); m.X != 3200 {
		t.Fatal("overflow spawn", m)
	}
	if m := move(3, -100); !m.EntryDenied || !m.Blocked || m.X != 3200 {
		t.Fatal("entry allowed", m)
	}
	if m := move(2, 50); m.Blocked || !m.Isolated {
		t.Fatal("resident blocked", m)
	}
	if m := move(1, -100); m.Blocked {
		t.Fatal("cannot exit", m)
	}
	if m := move(3, -100); m.Blocked || m.X != 3100 {
		t.Fatal("failed to reopen", m)
	}
	now = now.Add(lease)
	if move(4, 0).Isolated || len(s.cells) != 1 {
		t.Fatal("expired occupancy")
	}
}
func TestReopenThreshold(t *testing.T) {
	s := New()
	s.capacity = 10
	for range 10 {
		s.change(point{}, 1)
	}
	s.change(point{}, -1)
	if !s.cells[point{}].closed {
		t.Fatal("reopened too early")
	}
	s.change(point{}, -1)
	if s.cells[point{}].closed {
		t.Fatal("did not reopen")
	}
}
