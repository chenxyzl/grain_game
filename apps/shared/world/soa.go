package world

import "math"

const (
	// soaSpatialHashBuckets is a power-of-two flat hash table size for O(1) spatial queries without map allocation.
	soaSpatialHashBuckets = 1024
	soaSpatialHashMask    = soaSpatialHashBuckets - 1
	soaSpatialCellCm      = int32(200) // 2m cell pitch matches typical collision & AOI granularity
	soaNoSlot             = int32(-1)
	soaHashPrimeX         = uint32(73856093)
	soaHashPrimeY         = uint32(19349663)
)

// EntityFlags is a compact per-entity bitfield stored in SoASpace.
type EntityFlags uint8

const (
	EntityFlagNPC   EntityFlags = 1 << 0
	EntityFlagGhost EntityFlags = 1 << 1
	EntityFlagDead  EntityFlags = 1 << 2
)

// SoASpace stores hot spatial simulation components in tightly packed parallel slices (Structure of Arrays)
// backed by an intrusive flat spatial hash table (zero per-cell heap allocations, zero GC pointer scanning on numeric arrays).
// Lock-free: owned exclusively by a single Region Actor / Scene.
type SoASpace struct {
	IDs    []ID
	PosX   []int32
	PosY   []int32
	VelX   []int32
	VelY   []int32
	HP     []int32
	MaxHP  []int32
	Speed  []uint32
	Epoch  []uint64
	Flags  []EntityFlags

	slotByID map[ID]int32

	// Intrusive flat spatial hash: head[bucket] -> first slot index, next[slot] -> next slot in bucket (-1 terminates).
	head      [soaSpatialHashBuckets]int32
	next      []int32
	hashDirty bool
}

// NewSoASpace allocates a SoA spatial engine pre-sized for initialCap entities.
func NewSoASpace(initialCap int) *SoASpace {
	if initialCap < 16 {
		initialCap = 16
	}
	s := &SoASpace{
		IDs:       make([]ID, 0, initialCap),
		PosX:      make([]int32, 0, initialCap),
		PosY:      make([]int32, 0, initialCap),
		VelX:      make([]int32, 0, initialCap),
		VelY:      make([]int32, 0, initialCap),
		HP:        make([]int32, 0, initialCap),
		MaxHP:     make([]int32, 0, initialCap),
		Speed:     make([]uint32, 0, initialCap),
		Epoch:     make([]uint64, 0, initialCap),
		Flags:     make([]EntityFlags, 0, initialCap),
		slotByID:  make(map[ID]int32, initialCap),
		next:      make([]int32, 0, initialCap),
		hashDirty: true,
	}
	for i := range s.head {
		s.head[i] = soaNoSlot
	}
	return s
}

// Len returns the number of packed entities currently stored.
func (s *SoASpace) Len() int { return len(s.IDs) }

// Slot looks up the dense array slot index for id.
func (s *SoASpace) Slot(id ID) (int32, bool) {
	slot, ok := s.slotByID[id]
	return slot, ok
}

// Upsert inserts or updates an entity's hot components in O(1) time.
func (s *SoASpace) Upsert(id ID, x, y, vx, vy, hp, maxHP int32, speed uint32, epoch uint64, flags EntityFlags) int32 {
	if slot, ok := s.slotByID[id]; ok {
		if floorDiv(s.PosX[slot], soaSpatialCellCm) != floorDiv(x, soaSpatialCellCm) ||
			floorDiv(s.PosY[slot], soaSpatialCellCm) != floorDiv(y, soaSpatialCellCm) {
			s.hashDirty = true
		}
		s.PosX[slot] = x
		s.PosY[slot] = y
		s.VelX[slot] = vx
		s.VelY[slot] = vy
		s.HP[slot] = hp
		s.MaxHP[slot] = maxHP
		s.Speed[slot] = speed
		s.Epoch[slot] = epoch
		s.Flags[slot] = flags
		return slot
	}
	slot := int32(len(s.IDs))
	s.IDs = append(s.IDs, id)
	s.PosX = append(s.PosX, x)
	s.PosY = append(s.PosY, y)
	s.VelX = append(s.VelX, vx)
	s.VelY = append(s.VelY, vy)
	s.HP = append(s.HP, hp)
	s.MaxHP = append(s.MaxHP, maxHP)
	s.Speed = append(s.Speed, speed)
	s.Epoch = append(s.Epoch, epoch)
	s.Flags = append(s.Flags, flags)
	s.next = append(s.next, soaNoSlot)
	s.slotByID[id] = slot
	s.hashDirty = true
	return slot
}

// SetPosition updates only coordinates in O(1), flagging the flat spatial hash only when crossing a 2m cell.
func (s *SoASpace) SetPosition(id ID, x, y int32) bool {
	slot, ok := s.slotByID[id]
	if !ok {
		return false
	}
	if floorDiv(s.PosX[slot], soaSpatialCellCm) != floorDiv(x, soaSpatialCellCm) ||
		floorDiv(s.PosY[slot], soaSpatialCellCm) != floorDiv(y, soaSpatialCellCm) {
		s.hashDirty = true
	}
	s.PosX[slot] = x
	s.PosY[slot] = y
	return true
}

// Remove deletes an entity in O(1) using swap-with-last compaction so arrays stay 100% dense.
func (s *SoASpace) Remove(id ID) bool {
	slot, ok := s.slotByID[id]
	if !ok {
		return false
	}
	last := int32(len(s.IDs) - 1)
	if slot != last {
		movedID := s.IDs[last]
		s.IDs[slot] = movedID
		s.PosX[slot] = s.PosX[last]
		s.PosY[slot] = s.PosY[last]
		s.VelX[slot] = s.VelX[last]
		s.VelY[slot] = s.VelY[last]
		s.HP[slot] = s.HP[last]
		s.MaxHP[slot] = s.MaxHP[last]
		s.Speed[slot] = s.Speed[last]
		s.Epoch[slot] = s.Epoch[last]
		s.Flags[slot] = s.Flags[last]
		s.slotByID[movedID] = slot
	}
	s.IDs = s.IDs[:last]
	s.PosX = s.PosX[:last]
	s.PosY = s.PosY[:last]
	s.VelX = s.VelX[:last]
	s.VelY = s.VelY[:last]
	s.HP = s.HP[:last]
	s.MaxHP = s.MaxHP[:last]
	s.Speed = s.Speed[:last]
	s.Epoch = s.Epoch[:last]
	s.Flags = s.Flags[:last]
	s.next = s.next[:last]
	delete(s.slotByID, id)
	s.hashDirty = true
	return true
}

func soaHashBucket(cx, cy int32) uint32 {
	return (uint32(cx)*soaHashPrimeX ^ uint32(cy)*soaHashPrimeY) & soaSpatialHashMask
}

// RebuildHash rebuilds the intrusive flat spatial hash in a single linear pass with 0 heap allocations.
func (s *SoASpace) RebuildHash() {
	for i := range s.head {
		s.head[i] = soaNoSlot
	}
	for i := int32(0); i < int32(len(s.IDs)); i++ {
		b := soaHashBucket(floorDiv(s.PosX[i], soaSpatialCellCm), floorDiv(s.PosY[i], soaSpatialCellCm))
		s.next[i] = s.head[b]
		s.head[b] = i
	}
	s.hashDirty = false
}

// QueryAABB invokes fn(slot) for every entity in flat spatial hash buckets overlapping [minX..maxX] x [minY..maxY].
// Exact bounds filtering is performed directly on dense PosX/PosY arrays.
func (s *SoASpace) QueryAABB(minX, minY, maxX, maxY int32, fn func(slot int32) bool) {
	if len(s.IDs) == 0 {
		return
	}
	if s.hashDirty {
		s.RebuildHash()
	}
	cx0, cx1 := floorDiv(minX, soaSpatialCellCm), floorDiv(maxX, soaSpatialCellCm)
	cy0, cy1 := floorDiv(minY, soaSpatialCellCm), floorDiv(maxY, soaSpatialCellCm)

	// Guard against duplicate bucket visits when query spans more buckets than hash table width.
	spanCells := int64(cx1-cx0+1) * int64(cy1-cy0+1)
	if spanCells > soaSpatialHashBuckets/2 {
		// Direct cache-friendly linear scan over dense arrays beats hash probing for huge queries.
		for i := int32(0); i < int32(len(s.IDs)); i++ {
			x, y := s.PosX[i], s.PosY[i]
			if x >= minX && x <= maxX && y >= minY && y <= maxY {
				if !fn(i) {
					return
				}
			}
		}
		return
	}

	var visited [soaSpatialHashBuckets / 64]uint64
	for cx := cx0; cx <= cx1; cx++ {
		for cy := cy0; cy <= cy1; cy++ {
			b := soaHashBucket(cx, cy)
			word, bit := b>>6, uint64(1)<<(b&63)
			if visited[word]&bit != 0 {
				continue
			}
			visited[word] |= bit
			for slot := s.head[b]; slot != soaNoSlot; slot = s.next[slot] {
				x, y := s.PosX[slot], s.PosY[slot]
				if x >= minX && x <= maxX && y >= minY && y <= maxY {
					if !fn(slot) {
						return
					}
				}
			}
		}
	}
}

// QueryRadius visits all entities within radiusCm of (centerX, centerY) with zero allocations.
func (s *SoASpace) QueryRadius(centerX, centerY, radiusCm int32, fn func(slot int32) bool) {
	r2 := int64(radiusCm) * int64(radiusCm)
	s.QueryAABB(centerX-radiusCm, centerY-radiusCm, centerX+radiusCm, centerY+radiusCm, func(slot int32) bool {
		dx := int64(s.PosX[slot] - centerX)
		dy := int64(s.PosY[slot] - centerY)
		if dx*dx+dy*dy <= r2 {
			return fn(slot)
		}
		return true
	})
}

// SegmentBlocked performs zero-allocation swept-circle collision testing along (ax,ay)->(bx,by)
// directly against the dense PosX/PosY arrays.
func (s *SoASpace) SegmentBlocked(self ID, ax, ay, bx, by, combinedRadius int32, skipPlayerVsPlayer bool) bool {
	minX, maxX := min(ax, bx)-combinedRadius, max(ax, bx)+combinedRadius
	minY, maxY := min(ay, by)-combinedRadius, max(ay, by)+combinedRadius
	dx, dy := float64(bx-ax), float64(by-ay)
	d2 := dx*dx + dy*dy
	rr := float64(combinedRadius) * float64(combinedRadius)
	blocked := false
	s.QueryAABB(minX, minY, maxX, maxY, func(slot int32) bool {
		id := s.IDs[slot]
		if id == self {
			return true
		}
		if skipPlayerVsPlayer && !self.NPC && !id.NPC {
			return true
		}
		px := float64(s.PosX[slot] - ax)
		py := float64(s.PosY[slot] - ay)
		t := 0.0
		if d2 > 0 {
			t = max(0, min(1, (px*dx+py*dy)/d2))
		}
		rx := px - t*dx
		ry := py - t*dy
		if rx*rx+ry*ry < rr {
			blocked = true
			return false
		}
		return true
	})
	return blocked
}

// IntegrateVelocities advances all non-ghost entities by dtSeconds in a tight cache-linear loop.
func (s *SoASpace) IntegrateVelocities(dtSeconds float64) {
	if dtSeconds <= 0 {
		return
	}
	for i := range s.IDs {
		if s.Flags[i]&(EntityFlagGhost|EntityFlagDead) != 0 {
			continue
		}
		vx, vy := s.VelX[i], s.VelY[i]
		if vx == 0 && vy == 0 {
			continue
		}
		nx := s.PosX[i] + int32(math.Round(float64(vx)*dtSeconds))
		ny := s.PosY[i] + int32(math.Round(float64(vy)*dtSeconds))
		if floorDiv(s.PosX[i], soaSpatialCellCm) != floorDiv(nx, soaSpatialCellCm) ||
			floorDiv(s.PosY[i], soaSpatialCellCm) != floorDiv(ny, soaSpatialCellCm) {
			s.hashDirty = true
		}
		s.PosX[i] = nx
		s.PosY[i] = ny
	}
}
