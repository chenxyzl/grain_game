// Package world provides actor-independent spatial identities and coordinates.
package world

import "grain_game/apps/shared/identity"

type ID = identity.EntityID
type Point struct{ X, Y int32 }

const (
	cellSize   = 3200
	regionSize = 8 * cellSize
)

func floor(n, size int32) int32 {
	q := n / size
	if n%size < 0 {
		q--
	}
	return q
}
func (p Point) Cell() Point   { return Point{floor(p.X, cellSize), floor(p.Y, cellSize)} }
func (p Point) Region() Point { return Point{floor(p.X, regionSize), floor(p.Y, regionSize)} }

type Entity struct {
	ID       ID
	Position Point
	Epoch    uint64
}

// Grid is owned by the scene mailbox. Visit must not mutate the index.
type Grid map[Point]map[ID]struct{}

func (g Grid) Remove(e Entity) {
	c := e.Position.Cell()
	delete(g[c], e.ID)
	if len(g[c]) == 0 {
		delete(g, c)
	}
}
func (g Grid) Place(e *Entity, to Point) {
	if e.Epoch == 0 {
		e.Epoch = 1
	} else {
		if e.Position.Region() != to.Region() {
			e.Epoch++
		}
		if e.Position.Cell() == to.Cell() {
			e.Position = to
			return
		}
		g.Remove(*e)
	}
	e.Position = to
	c := to.Cell()
	if g[c] == nil {
		g[c] = make(map[ID]struct{})
	}
	g[c][e.ID] = struct{}{}
}
func (g Grid) Visit(a, b Point, pad int32, visit func(ID) bool) {
	lo := Point{min(a.X, b.X) - pad, min(a.Y, b.Y) - pad}.Cell()
	hi := Point{max(a.X, b.X) + pad, max(a.Y, b.Y) + pad}.Cell()
	for x := lo.X; x <= hi.X; x++ {
		for y := lo.Y; y <= hi.Y; y++ {
			for id := range g[Point{x, y}] {
				if !visit(id) {
					return
				}
			}
		}
	}
}
