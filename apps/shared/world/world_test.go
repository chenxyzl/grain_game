package world

import "testing"

func TestGrid(t *testing.T) {
	g := make(Grid)
	e := Entity{ID: ID{Number: 1}}
	for _, tc := range []struct {
		x, region int32
		epoch     uint64
	}{{0, 0, 1}, {-1, -1, 2}, {-25600, -1, 2}, {-25601, -2, 3}, {25600, 1, 4}} {
		g.Place(&e, Point{X: tc.x})
		if len(g) != 1 || e.Position.Region().X != tc.region || e.Epoch != tc.epoch {
			t.Fatalf("wrong membership %+v", e)
		}
		found := 0
		g.Visit(e.Position, e.Position, 0, func(id ID) bool { found++; return id == e.ID })
		if found != 1 {
			t.Fatal("entity missing")
		}
	}
	g.Remove(e)
	if len(g) != 0 {
		t.Fatal("stale grid entry")
	}
}
