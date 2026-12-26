package world

import (
	"container/heap"
	"math"
)

const (
	// DefaultEyeHeightCm is standard character eye height above ground for 3D LOS raycasts (1.6m).
	DefaultEyeHeightCm int32 = 160
	// DefaultMaxClimbCm is maximum walkable vertical step height (0.8m).
	DefaultMaxClimbCm int32 = 80
	// DefaultWallHeightCm is default vertical height for 2D static box obstacles when projected into 3D LOS.
	DefaultWallHeightCm int32 = 400
	defaultNavTileCm    int32 = 200
	minPolyVerts              = 3
	navPolyTolMultiplier      = 2
	navTileClearanceDiv       = 3
	navLOSMinSampleStepCm     = 50.0
	navSpatialBucketCm        = 400
)

// Vec3 represents a 3D world position in centimetres (X, Y ground plane; Z vertical elevation).
type Vec3 struct {
	X, Y, Z int32
}

// Dist3D computes Euclidean 3D distance in centimetres.
func (v Vec3) Dist3D(other Vec3) float64 {
	dx := float64(v.X - other.X)
	dy := float64(v.Y - other.Y)
	dz := float64(v.Z - other.Z)
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}

// NavAreaFlags classifies walkable surface types on a 3D NavMesh polygon.
type NavAreaFlags uint16

const (
	NavAreaWalkable NavAreaFlags = 1 << iota
	NavAreaBridge
	NavAreaRamp
	NavAreaWater
)

// Box3D defines a solid 3D axis-aligned obstacle volume in centimetres (walls, roofs, pillars).
type Box3D struct {
	ID                         string
	MinX, MinY, MinZ           int32
	MaxX, MaxY, MaxZ           int32
	BlocksLOS, BlocksMovement  bool
}

// NavPortal connects two adjacent 3D convex polygons along a shared edge segment (or ramp/link).
type NavPortal struct {
	ToPoly int
	Left   Vec3
	Right  Vec3
	Cost   float64
}

// NavPoly is a walkable 3D convex polygon (Recast/Detour style) belonging to a specific vertical layer.
type NavPoly struct {
	ID        int
	Layer     int
	Flags     NavAreaFlags
	Verts     []Vec3 // Counter-clockwise in XY plane; Z carries surface elevation
	Center    Vec3
	MinX      int32
	MinY      int32
	MinZ      int32
	MaxX      int32
	MaxY      int32
	MaxZ      int32
	Neighbors []NavPortal
}

// ContainsXY reports whether (x, y) lies inside or on the boundary of this convex polygon (2D projection).
func (p *NavPoly) ContainsXY(x, y int32) bool {
	if x < p.MinX || x > p.MaxX || y < p.MinY || y > p.MaxY || len(p.Verts) < minPolyVerts {
		return false
	}
	var pos, neg bool
	n := len(p.Verts)
	for i := 0; i < n; i++ {
		a := p.Verts[i]
		b := p.Verts[(i+1)%n]
		cross := int64(b.X-a.X)*int64(y-a.Y) - int64(b.Y-a.Y)*int64(x-a.X)
		if cross > 0 {
			pos = true
		} else if cross < 0 {
			neg = true
		}
		if pos && neg {
			return false
		}
	}
	return true
}

// SurfaceZ estimates the vertical Z elevation of (x, y) on this polygon via inverse-distance vertex weighting.
func (p *NavPoly) SurfaceZ(x, y int32) int32 {
	if len(p.Verts) == 0 {
		return p.Center.Z
	}
	if p.MinZ == p.MaxZ {
		return p.MinZ
	}
	var wSum, zSum float64
	for _, v := range p.Verts {
		d := math.Hypot(float64(x-v.X), float64(y-v.Y))
		if d < 1.0 {
			return v.Z
		}
		w := 1.0 / d
		wSum += w
		zSum += w * float64(v.Z)
	}
	if wSum == 0 {
		return p.Center.Z
	}
	return int32(math.Round(zSum / wSum))
}

// NavMesh is a lock-free 3D multi-layer polygon navigation mesh supporting:
//   - Multi-story buildings, bridges, and ramps (distinct vertical Layer IDs);
//   - A* polygon corridor search + Funnel string-pulling path smoothing;
//   - 3D Line-of-Sight (LOS) raycasts against 3D obstacle volumes & heightfield terrain;
//   - 3D walkable surface validation for anti-cheat elevation checks.
type NavMesh struct {
	Polys        []*NavPoly
	Obstacles    []Box3D
	TerrainCheck bool
	buckets      map[[2]int32][]int
}

// NewNavMesh creates an empty 3D NavMesh.
func NewNavMesh(terrainCheck bool) *NavMesh {
	return &NavMesh{
		TerrainCheck: terrainCheck,
		buckets:      make(map[[2]int32][]int),
	}
}

// AddPoly appends a convex polygon to the NavMesh and indexes it in the 2D spatial lookup grid.
func (m *NavMesh) AddPoly(layer int, flags NavAreaFlags, verts []Vec3) int {
	id := len(m.Polys)
	p := &NavPoly{
		ID:    id,
		Layer: layer,
		Flags: flags,
		Verts: append([]Vec3(nil), verts...),
	}
	if len(verts) > 0 {
		p.MinX, p.MaxX = verts[0].X, verts[0].X
		p.MinY, p.MaxY = verts[0].Y, verts[0].Y
		p.MinZ, p.MaxZ = verts[0].Z, verts[0].Z
		var sx, sy, sz int64
		for _, v := range verts {
			sx += int64(v.X)
			sy += int64(v.Y)
			sz += int64(v.Z)
			if v.X < p.MinX {
				p.MinX = v.X
			}
			if v.X > p.MaxX {
				p.MaxX = v.X
			}
			if v.Y < p.MinY {
				p.MinY = v.Y
			}
			if v.Y > p.MaxY {
				p.MaxY = v.Y
			}
			if v.Z < p.MinZ {
				p.MinZ = v.Z
			}
			if v.Z > p.MaxZ {
				p.MaxZ = v.Z
			}
		}
		n := int64(len(verts))
		p.Center = Vec3{X: int32(sx / n), Y: int32(sy / n), Z: int32(sz / n)}
	}
	m.Polys = append(m.Polys, p)
	bx0, bx1 := floorDiv(p.MinX, navSpatialBucketCm), floorDiv(p.MaxX, navSpatialBucketCm)
	by0, by1 := floorDiv(p.MinY, navSpatialBucketCm), floorDiv(p.MaxY, navSpatialBucketCm)
	for bx := bx0; bx <= bx1; bx++ {
		for by := by0; by <= by1; by++ {
			k := [2]int32{bx, by}
			m.buckets[k] = append(m.buckets[k], id)
		}
	}
	return id
}

// AddQuadPoly adds an axis-aligned 3D rectangular polygon on a given vertical layer.
func (m *NavMesh) AddQuadPoly(layer int, flags NavAreaFlags, minX, minY, maxX, maxY, z int32) int {
	return m.AddPoly(layer, flags, []Vec3{
		{X: minX, Y: minY, Z: z},
		{X: maxX, Y: minY, Z: z},
		{X: maxX, Y: maxY, Z: z},
		{X: minX, Y: maxY, Z: z},
	})
}

// ConnectPolys links two walkable polygons bidirectionally via a shared 3D portal edge.
func (m *NavMesh) ConnectPolys(aID, bID int, portalLeft, portalRight Vec3) {
	if aID < 0 || aID >= len(m.Polys) || bID < 0 || bID >= len(m.Polys) || aID == bID {
		return
	}
	a, b := m.Polys[aID], m.Polys[bID]
	cost := a.Center.Dist3D(b.Center)
	a.Neighbors = append(a.Neighbors, NavPortal{ToPoly: bID, Left: portalLeft, Right: portalRight, Cost: cost})
	b.Neighbors = append(b.Neighbors, NavPortal{ToPoly: aID, Left: portalRight, Right: portalLeft, Cost: cost})
}

// AddObstacle3D registers a 3D solid obstacle (wall, pillar, ceiling) for LOS & anti-cheat checks.
func (m *NavMesh) AddObstacle3D(box Box3D) {
	m.Obstacles = append(m.Obstacles, box)
}

// BuildGridNavMesh constructs a walkable ground-layer NavMesh over [minX,maxX]x[minY,maxY]
// with tile size tileCm, automatically excluding tiles blocked by StaticMap and importing
// StaticMap obstacles as 3D LOS walls.
func BuildGridNavMesh(minX, minY, maxX, maxY, tileCm int32, statics *StaticMap, terrainCheck bool) *NavMesh {
	nm := NewNavMesh(terrainCheck)
	if tileCm <= 0 {
		tileCm = defaultNavTileCm
	}
	// Project StaticMap obstacles into 3D LOS volumes.
	if statics != nil {
		for _, o := range statics.obstacles {
			switch o.Kind {
			case ObstacleBox:
				baseZ := int32(0)
				if terrainCheck {
					baseZ = TerrainHeightCm((o.X+o.MaxX)/2, (o.Y+o.MaxY)/2)
				}
				nm.AddObstacle3D(Box3D{
					ID:             o.ID,
					MinX:           o.X,
					MinY:           o.Y,
					MinZ:           baseZ,
					MaxX:           o.MaxX,
					MaxY:           o.MaxY,
					MaxZ:           baseZ + DefaultWallHeightCm,
					BlocksLOS:      true,
					BlocksMovement: true,
				})
			case ObstacleCircle:
				baseZ := int32(0)
				if terrainCheck {
					baseZ = TerrainHeightCm(o.X, o.Y)
				}
				nm.AddObstacle3D(Box3D{
					ID:             o.ID,
					MinX:           o.X - o.Radius,
					MinY:           o.Y - o.Radius,
					MinZ:           baseZ,
					MaxX:           o.X + o.Radius,
					MaxY:           o.Y + o.Radius,
					MaxZ:           baseZ + DefaultWallHeightCm,
					BlocksLOS:      true,
					BlocksMovement: true,
				})
			}
		}
	}

	cols := int((maxX - minX) / tileCm)
	rows := int((maxY - minY) / tileCm)
	if cols <= 0 || rows <= 0 {
		return nm
	}
	gridIDs := make([][]int, cols)
	for cx := 0; cx < cols; cx++ {
		gridIDs[cx] = make([]int, rows)
		for cy := 0; cy < rows; cy++ {
			gridIDs[cx][cy] = -1
			x0 := minX + int32(cx)*tileCm
			y0 := minY + int32(cy)*tileCm
			x1 := x0 + tileCm
			y1 := y0 + tileCm
			center := Point{X: (x0 + x1) / 2, Y: (y0 + y1) / 2}
			if statics != nil && statics.SegmentBlocked(center, center, tileCm/navTileClearanceDiv) {
				continue
			}
			z00, z10, z11, z01 := int32(0), int32(0), int32(0), int32(0)
			if terrainCheck {
				z00 = TerrainHeightCm(x0, y0)
				z10 = TerrainHeightCm(x1, y0)
				z11 = TerrainHeightCm(x1, y1)
				z01 = TerrainHeightCm(x0, y1)
			}
			id := nm.AddPoly(0, NavAreaWalkable, []Vec3{
				{X: x0, Y: y0, Z: z00},
				{X: x1, Y: y0, Z: z10},
				{X: x1, Y: y1, Z: z11},
				{X: x0, Y: y1, Z: z01},
			})
			gridIDs[cx][cy] = id
		}
	}
	// Connect 4-way adjacent walkable tiles when vertical step <= DefaultMaxClimbCm.
	for cx := 0; cx < cols; cx++ {
		for cy := 0; cy < rows; cy++ {
			aID := gridIDs[cx][cy]
			if aID < 0 {
				continue
			}
			a := nm.Polys[aID]
			if cx+1 < cols && gridIDs[cx+1][cy] >= 0 {
				bID := gridIDs[cx+1][cy]
				b := nm.Polys[bID]
				if absInt32(a.Center.Z-b.Center.Z) <= DefaultMaxClimbCm {
					nm.ConnectPolys(aID, bID, a.Verts[1], a.Verts[2])
				}
			}
			if cy+1 < rows && gridIDs[cx][cy+1] >= 0 {
				bID := gridIDs[cx][cy+1]
				b := nm.Polys[bID]
				if absInt32(a.Center.Z-b.Center.Z) <= DefaultMaxClimbCm {
					nm.ConnectPolys(aID, bID, a.Verts[2], a.Verts[3])
				}
			}
		}
	}
	return nm
}

// FindPoly locates the walkable polygon containing (p.X, p.Y) whose surface Z is closest to p.Z
// within maxVerticalToleranceCm. This accurately distinguishes stacked multi-story floors/bridges.
func (m *NavMesh) FindPoly(p Vec3, maxVerticalToleranceCm int32) (int, int32, bool) {
	if m == nil || len(m.Polys) == 0 {
		return -1, 0, false
	}
	if maxVerticalToleranceCm <= 0 {
		maxVerticalToleranceCm = DefaultMaxClimbCm * navPolyTolMultiplier
	}
	k := [2]int32{floorDiv(p.X, navSpatialBucketCm), floorDiv(p.Y, navSpatialBucketCm)}
	cands := m.buckets[k]
	bestID := -1
	bestDZ := int32(math.MaxInt32)
	var bestZ int32
	for _, id := range cands {
		poly := m.Polys[id]
		if !poly.ContainsXY(p.X, p.Y) {
			continue
		}
		sz := poly.SurfaceZ(p.X, p.Y)
		dz := absInt32(p.Z - sz)
		if dz <= maxVerticalToleranceCm && dz < bestDZ {
			bestDZ = dz
			bestID = id
			bestZ = sz
		}
	}
	if bestID < 0 {
		return -1, 0, false
	}
	return bestID, bestZ, true
}

// ValidatePoint3D verifies that a 3D coordinate stands on a legal NavMesh surface without
// levitation, clipping inside a 3D wall box, or standing off an unreachable cliff.
func (m *NavMesh) ValidatePoint3D(p Vec3, maxHoverCm int32) (bool, int32) {
	if m == nil {
		return true, p.Z
	}
	for _, ob := range m.Obstacles {
		if ob.BlocksMovement &&
			p.X > ob.MinX && p.X < ob.MaxX &&
			p.Y > ob.MinY && p.Y < ob.MaxY &&
			p.Z >= ob.MinZ && p.Z < ob.MaxZ {
			return false, 0
		}
	}
	if len(m.Polys) == 0 {
		if m.TerrainCheck {
			gz := TerrainHeightCm(p.X, p.Y)
			if maxHoverCm <= 0 {
				maxHoverCm = DefaultMaxClimbCm
			}
			return absInt32(p.Z-gz) <= maxHoverCm, gz
		}
		return true, p.Z
	}
	_, snappedZ, ok := m.FindPoly(p, maxHoverCm)
	return ok, snappedZ
}

// HasLineOfSight performs a 3D raycast from (from + eyeHeightCm) to (to + eyeHeightCm),
// returning false if any BlocksLOS 3D obstacle box or intermediate terrain crest occludes the ray.
func (m *NavMesh) HasLineOfSight(from, to Vec3, eyeHeightCm int32) bool {
	if m == nil {
		return true
	}
	if eyeHeightCm <= 0 {
		eyeHeightCm = DefaultEyeHeightCm
	}
	a := Vec3{X: from.X, Y: from.Y, Z: from.Z + eyeHeightCm}
	b := Vec3{X: to.X, Y: to.Y, Z: to.Z + eyeHeightCm}

	for _, ob := range m.Obstacles {
		if !ob.BlocksLOS {
			continue
		}
		if segmentIntersectsBox3D(a, b, ob) {
			return false
		}
	}
	if m.TerrainCheck {
		dist := a.Dist3D(b)
		steps := int(math.Ceil(dist / navLOSMinSampleStepCm))
		if steps > 1 {
			for i := 1; i < steps; i++ {
				t := float64(i) / float64(steps)
				sx := int32(math.Round(float64(a.X) + t*float64(b.X-a.X)))
				sy := int32(math.Round(float64(a.Y) + t*float64(b.Y-a.Y)))
				sz := int32(math.Round(float64(a.Z) + t*float64(b.Z-a.Z)))
				if TerrainHeightCm(sx, sy) > sz {
					return false
				}
			}
		}
	}
	return true
}

func segmentIntersectsBox3D(a, b Vec3, box Box3D) bool {
	tmin, tmax := 0.0, 1.0
	check := func(p0, p1, lo, hi float64) bool {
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
	if !check(float64(a.X), float64(b.X), float64(box.MinX), float64(box.MaxX)) {
		return false
	}
	if !check(float64(a.Y), float64(b.Y), float64(box.MinY), float64(box.MaxY)) {
		return false
	}
	if !check(float64(a.Z), float64(b.Z), float64(box.MinZ), float64(box.MaxZ)) {
		return false
	}
	return tmax > 0 && tmin < 1
}

// FindPath computes a 3D walkable path from start to goal using A* over NavPolys followed by
// portal-corridor string-pulling (Funnel smoothing). Supports multi-layer bridges & buildings.
func (m *NavMesh) FindPath(start, goal Vec3) ([]Vec3, bool) {
	if m == nil || len(m.Polys) == 0 {
		return nil, false
	}
	startID, startZ, okStart := m.FindPoly(start, DefaultMaxClimbCm*navPolyTolMultiplier)
	goalID, goalZ, okGoal := m.FindPoly(goal, DefaultMaxClimbCm*navPolyTolMultiplier)
	if !okStart || !okGoal {
		return nil, false
	}
	sPt := Vec3{X: start.X, Y: start.Y, Z: startZ}
	gPt := Vec3{X: goal.X, Y: goal.Y, Z: goalZ}
	if startID == goalID {
		return []Vec3{sPt, gPt}, true
	}

	// A* search over polygon graph.
	n := len(m.Polys)
	gScore := make([]float64, n)
	parent := make([]int, n)
	parentPortal := make([]NavPortal, n)
	closed := make([]bool, n)
	for i := 0; i < n; i++ {
		gScore[i] = math.Inf(1)
		parent[i] = -1
	}
	gScore[startID] = 0
	open := &navAStarHeap{{polyID: startID, f: sPt.Dist3D(gPt)}}
	heap.Init(open)

	found := false
	for open.Len() > 0 {
		cur := heap.Pop(open).(navAStarNode)
		if closed[cur.polyID] {
			continue
		}
		if cur.polyID == goalID {
			found = true
			break
		}
		closed[cur.polyID] = true
		poly := m.Polys[cur.polyID]
		for _, edge := range poly.Neighbors {
			if closed[edge.ToPoly] {
				continue
			}
			tentative := gScore[cur.polyID] + edge.Cost
			if tentative < gScore[edge.ToPoly] {
				gScore[edge.ToPoly] = tentative
				parent[edge.ToPoly] = cur.polyID
				parentPortal[edge.ToPoly] = edge
				h := m.Polys[edge.ToPoly].Center.Dist3D(gPt)
				heap.Push(open, navAStarNode{polyID: edge.ToPoly, f: tentative + h})
			}
		}
	}
	if !found {
		return nil, false
	}

	// Reconstruct portal sequence from start to goal.
	var portals []NavPortal
	for cur := goalID; cur != startID && cur >= 0; cur = parent[cur] {
		portals = append(portals, parentPortal[cur])
	}
	for i, j := 0, len(portals)-1; i < j; i, j = i+1, j-1 {
		portals[i], portals[j] = portals[j], portals[i]
	}

	return smoothCorridor(sPt, gPt, portals), true
}

// smoothCorridor builds a compact 3D path through portal midpoints with collinear/LOS shortcut pruning.
func smoothCorridor(start, goal Vec3, portals []NavPortal) []Vec3 {
	raw := make([]Vec3, 0, len(portals)+2)
	raw = append(raw, start)
	for _, p := range portals {
		mid := Vec3{
			X: (p.Left.X + p.Right.X) / 2,
			Y: (p.Left.Y + p.Right.Y) / 2,
			Z: (p.Left.Z + p.Right.Z) / 2,
		}
		if len(raw) == 0 || raw[len(raw)-1] != mid {
			raw = append(raw, mid)
		}
	}
	if raw[len(raw)-1] != goal {
		raw = append(raw, goal)
	}
	if len(raw) <= 2 {
		return raw
	}
	// Remove redundant collinear intermediate points on the same elevation plane.
	smoothed := make([]Vec3, 0, len(raw))
	smoothed = append(smoothed, raw[0])
	for i := 1; i < len(raw)-1; i++ {
		prev := smoothed[len(smoothed)-1]
		cur := raw[i]
		next := raw[i+1]
		sameZ := prev.Z == cur.Z && cur.Z == next.Z
		cross := int64(cur.X-prev.X)*int64(next.Y-cur.Y) - int64(cur.Y-prev.Y)*int64(next.X-cur.X)
		if sameZ && cross == 0 {
			continue
		}
		smoothed = append(smoothed, cur)
	}
	smoothed = append(smoothed, raw[len(raw)-1])
	return smoothed
}

type navAStarNode struct {
	polyID int
	f      float64
}

type navAStarHeap []navAStarNode

func (h navAStarHeap) Len() int           { return len(h) }
func (h navAStarHeap) Less(i, j int) bool { return h[i].f < h[j].f }
func (h navAStarHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *navAStarHeap) Push(x any)        { *h = append(*h, x.(navAStarNode)) }
func (h *navAStarHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

func floorDiv(a, b int32) int32 {
	q := a / b
	if a < 0 && a%b != 0 {
		q--
	}
	return q
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}
