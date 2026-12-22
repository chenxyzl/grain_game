package world

import (
	"math"
	"sync"
)

// TerrainHeightCm computes deterministic ground height in centimetres for (x, y).
// The central spawn plaza (radius <= 12 m) stays flat at 0 cm; beyond it gentle
// hills rise and fall smoothly so server and client share identical elevation.
func TerrainHeightCm(x, y int32) int32 {
	fx, fy := float64(x)/100.0, float64(y)/100.0
	dist := math.Hypot(fx, fy)
	if dist <= 12.0 {
		return 0
	}
	blend := math.Min(1.0, (dist-12.0)/12.0)
	h := (math.Sin(fx*0.09)*math.Cos(fy*0.09) + 0.5*math.Sin((fx+fy)*0.05)) * 120.0 * blend
	return int32(math.Round(h))
}

// ObstacleKind distinguishes circular tree trunks from axis-aligned building/wall boxes.
type ObstacleKind uint8

const (
	ObstacleCircle ObstacleKind = iota
	ObstacleBox
)

// StaticObstacle defines a solid collider in world centimetres.
type StaticObstacle struct {
	ID     string
	Kind   ObstacleKind
	X, Y   int32 // Center for circle; min corner for box
	MaxX   int32 // Max X for box
	MaxY   int32 // Max Y for box
	Radius int32 // Radius for circle
}

// StaticMap holds static terrain/building colliders (and dynamic estate projections in C03).
type StaticMap struct {
	mu        sync.RWMutex
	obstacles []StaticObstacle
}

func NewStaticMap(obs ...StaticObstacle) *StaticMap {
	cp := append([]StaticObstacle(nil), obs...)
	return &StaticMap{obstacles: cp}
}

func (m *StaticMap) Add(o StaticObstacle) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.obstacles = append(m.obstacles, o)
}

func (m *StaticMap) RemoveByID(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.obstacles[:0]
	for _, o := range m.obstacles {
		if o.ID != id {
			out = append(out, o)
		}
	}
	m.obstacles = out
}

// SegmentBlocked returns true if an entity of radius r moving along segment a->b
// intersects any static obstacle. Prevents tunneling across region boundaries.
func (m *StaticMap) SegmentBlocked(a, b Point, r int32) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, o := range m.obstacles {
		switch o.Kind {
		case ObstacleCircle:
			if segmentIntersectsCircle(a, b, Point{X: o.X, Y: o.Y}, o.Radius+r) {
				return true
			}
		case ObstacleBox:
			if segmentIntersectsAABB(a, b, o.X-r, o.Y-r, o.MaxX+r, o.MaxY+r) {
				return true
			}
		}
	}
	return false
}

func segmentIntersectsCircle(a, b, c Point, combinedRadius int32) bool {
	dx, dy := float64(b.X-a.X), float64(b.Y-a.Y)
	d2 := dx*dx + dy*dy
	t := 0.0
	if d2 > 0 {
		t = max(0, min(1, (float64(c.X-a.X)*dx+float64(c.Y-a.Y)*dy)/d2))
	}
	cx := float64(a.X) + t*dx - float64(c.X)
	cy := float64(a.Y) + t*dy - float64(c.Y)
	rr := float64(combinedRadius)
	return cx*cx+cy*cy < rr*rr
}

// Slab intersection test for segment a->b against [minX,maxX] x [minY,maxY].
func segmentIntersectsAABB(a, b Point, minX, minY, maxX, maxY int32) bool {
	tmin, tmax := 0.0, 1.0
	checkAxis := func(p0, p1, lo, hi float64) bool {
		d := p1 - p0
		if d == 0 {
			return p0 > lo && p0 < hi
		}
		t1 := (lo - p0) / d
		t2 := (hi - p0) / d
		if t1 > t2 {
			t1, t2 = t2, t1
		}
		if t1 > tmin {
			tmin = t1
		}
		if t2 < tmax {
			tmax = t2
		}
		return tmin < tmax
	}
	if !checkAxis(float64(a.X), float64(b.X), float64(minX), float64(maxX)) {
		return false
	}
	if !checkAxis(float64(a.Y), float64(b.Y), float64(minY), float64(maxY)) {
		return false
	}
	return tmax > 0 && tmin < 1
}

// DefaultStaticMap returns the canonical decorative gate pillars and trees matching client/main.gd.
func DefaultStaticMap() *StaticMap {
	var obs []StaticObstacle
	// Four ornamental gate pairs around (±700, ±700) cm with pillars at x±160 cm (leaving origin clear)
	for _, gx := range []int32{-700, 700} {
		for _, gy := range []int32{-700, 700} {
			for _, side := range []int32{-160, 160} {
				px := gx + side
				obs = append(obs, StaticObstacle{
					ID:   "gate_pillar",
					Kind: ObstacleBox,
					X:    px - 20, Y: gy - 20, MaxX: px + 20, MaxY: gy + 20,
				})
			}
		}
	}
	return NewStaticMap(obs...)
}
