package world

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	pbi "grain_game/proto/gen/inner"
)

const (
	MeshCellStateActive      = "active"
	MeshCellStateDraining    = "draining"
	MeshCellStateHandingOver = "handing_over"
	MeshCellStateSplitting   = "splitting"
	MeshCellStateMerging     = "merging"

	MeshSplitAxisX = "x"
	MeshSplitAxisY = "y"

	MinMeshCellSizeCm       int32 = cellSize
	DefaultWorldHalfCm      int32 = 51200
	DefaultOverworldSceneID       = "overworld"
)

var (
	ErrMeshCellNotFound      = errors.New("mesh cell not found")
	ErrMeshCellNotSplittable = errors.New("mesh cell cannot be split further")
	ErrMeshSplitInvalidAxis  = errors.New("invalid mesh split axis")
	ErrMeshSplitOutOfBounds  = errors.New("mesh split coordinate out of bounds or unaligned")
	ErrMeshMergeNotAdjacent  = errors.New("mesh cells are not mergeable adjacent rectangles")
	ErrMeshInvalidSlot       = errors.New("mesh target slot required")
)

// MeshCell describes a single axis-aligned spatial authority rectangle [MinX, MaxX) x [MinY, MaxY)
// hosted by an explicit World mesh slot (SlotID) and guarded by a monotonic CellEpoch.
type MeshCell struct {
	CellID      string
	WorldID     string
	SceneID     string
	MinX        int32
	MinY        int32
	MaxX        int32
	MaxY        int32
	SlotID      string
	CellEpoch   uint64
	State       string
	ParentID    string
	SplitAxis   string
	SplitCoord  int32
	EntityCount uint32
}

// Contains reports whether spatial point p falls inside this cell.
// Cells use half-open intervals [Min, Max), with inclusive upper edge when Max matches the world outer bound.
func (c MeshCell) Contains(p Point, worldHalfCm int32) bool {
	if worldHalfCm <= 0 {
		worldHalfCm = DefaultWorldHalfCm
	}
	inX := p.X >= c.MinX && (p.X < c.MaxX || (c.MaxX >= worldHalfCm && p.X <= c.MaxX))
	inY := p.Y >= c.MinY && (p.Y < c.MaxY || (c.MaxY >= worldHalfCm && p.Y <= c.MaxY))
	return inX && inY
}

// IntersectsBox reports whether this cell overlaps the closed query rectangle [lo.X, hi.X] x [lo.Y, hi.Y].
func (c MeshCell) IntersectsBox(lo, hi Point) bool {
	return c.MinX <= hi.X && c.MaxX >= lo.X && c.MinY <= hi.Y && c.MaxY >= lo.Y
}

func (c MeshCell) Width() int32  { return c.MaxX - c.MinX }
func (c MeshCell) Height() int32 { return c.MaxY - c.MinY }

// CenterRegion returns a deterministic region coordinate representing this cell for telemetry/broadcast keys.
func (c MeshCell) CenterRegion() Point {
	mid := Point{X: c.MinX + c.Width()/2, Y: c.MinY + c.Height()/2}
	return mid.Region()
}

// ActorName returns the canonical Grain Actor name for a mesh-hosted RegionActor.
func (c MeshCell) ActorName() string {
	sceneID := c.SceneID
	if sceneID == "" {
		sceneID = DefaultOverworldSceneID
	}
	return fmt.Sprintf("%s:%s:%s", c.WorldID, sceneID, c.CellID)
}

func (c MeshCell) ToProto() *pbi.MeshCellProto {
	return &pbi.MeshCellProto{
		CellId:      c.CellID,
		WorldId:     c.WorldID,
		SceneId:     c.SceneID,
		MinX:        c.MinX,
		MinY:        c.MinY,
		MaxX:        c.MaxX,
		MaxY:        c.MaxY,
		SlotId:      c.SlotID,
		CellEpoch:   c.CellEpoch,
		State:       c.State,
		ParentId:    c.ParentID,
		SplitAxis:   c.SplitAxis,
		SplitCoord:  c.SplitCoord,
		EntityCount: c.EntityCount,
	}
}

func MeshCellFromProto(pb *pbi.MeshCellProto) MeshCell {
	if pb == nil {
		return MeshCell{}
	}
	return MeshCell{
		CellID:      pb.CellId,
		WorldID:     pb.WorldId,
		SceneID:     pb.SceneId,
		MinX:        pb.MinX,
		MinY:        pb.MinY,
		MaxX:        pb.MaxX,
		MaxY:        pb.MaxY,
		SlotID:      pb.SlotId,
		CellEpoch:   pb.CellEpoch,
		State:       pb.State,
		ParentID:    pb.ParentId,
		SplitAxis:   pb.SplitAxis,
		SplitCoord:  pb.SplitCoord,
		EntityCount: pb.EntityCount,
	}
}

// MeshTopology is an immutable point-in-time Dynamic Server Meshing routing table for one WorldID.
type MeshTopology struct {
	WorldID       string
	TopologyEpoch uint64
	CombatSlotID  string
	CombatEpoch   uint64
	WorldHalfCm   int32
	Cells         []MeshCell
	ActiveSlots   []string
	DrainingSlots []string
	UpdatedAtUnix int64
}

// NewInitialMeshTopology creates a clean initial single-root or east/west two-cell topology for worldID.
func NewInitialMeshTopology(worldID string, worldHalfCm int32, eastSlot, westSlot string) *MeshTopology {
	if worldHalfCm <= 0 {
		worldHalfCm = DefaultWorldHalfCm
	}
	now := time.Now().UTC().Unix()
	var cells []MeshCell
	activeSet := make(map[string]struct{})
	if eastSlot != "" && westSlot != "" && eastSlot != westSlot {
		cells = []MeshCell{
			{
				CellID:    "west",
				WorldID:   worldID,
				SceneID:   DefaultOverworldSceneID,
				MinX:      -worldHalfCm,
				MinY:      -worldHalfCm,
				MaxX:      0,
				MaxY:      worldHalfCm,
				SlotID:    westSlot,
				CellEpoch: 1,
				State:     MeshCellStateActive,
			},
			{
				CellID:    "east",
				WorldID:   worldID,
				SceneID:   DefaultOverworldSceneID,
				MinX:      0,
				MinY:      -worldHalfCm,
				MaxX:      worldHalfCm,
				MaxY:      worldHalfCm,
				SlotID:    eastSlot,
				CellEpoch: 1,
				State:     MeshCellStateActive,
			},
		}
		activeSet[eastSlot] = struct{}{}
		activeSet[westSlot] = struct{}{}
	} else {
		slot := eastSlot
		if slot == "" {
			slot = westSlot
		}
		cells = []MeshCell{
			{
				CellID:    "root",
				WorldID:   worldID,
				SceneID:   DefaultOverworldSceneID,
				MinX:      -worldHalfCm,
				MinY:      -worldHalfCm,
				MaxX:      worldHalfCm,
				MaxY:      worldHalfCm,
				SlotID:    slot,
				CellEpoch: 1,
				State:     MeshCellStateActive,
			},
		}
		if slot != "" {
			activeSet[slot] = struct{}{}
		}
	}
	active := make([]string, 0, len(activeSet))
	for s := range activeSet {
		active = append(active, s)
	}
	slices.Sort(active)
	combatSlot := eastSlot
	if combatSlot == "" {
		combatSlot = westSlot
	}
	return &MeshTopology{
		WorldID:       worldID,
		TopologyEpoch: 1,
		CombatSlotID:  combatSlot,
		CombatEpoch:   1,
		WorldHalfCm:   worldHalfCm,
		Cells:         cells,
		ActiveSlots:   active,
		UpdatedAtUnix: now,
	}
}

func (t *MeshTopology) Clone() *MeshTopology {
	if t == nil {
		return nil
	}
	cp := *t
	cp.Cells = slices.Clone(t.Cells)
	cp.ActiveSlots = slices.Clone(t.ActiveSlots)
	cp.DrainingSlots = slices.Clone(t.DrainingSlots)
	return &cp
}

func (t *MeshTopology) ToProto() *pbi.MeshTopologySnapshot {
	if t == nil {
		return nil
	}
	cells := make([]*pbi.MeshCellProto, 0, len(t.Cells))
	for _, c := range t.Cells {
		cells = append(cells, c.ToProto())
	}
	return &pbi.MeshTopologySnapshot{
		WorldId:       t.WorldID,
		TopologyEpoch: t.TopologyEpoch,
		CombatSlotId:  t.CombatSlotID,
		CombatEpoch:   t.CombatEpoch,
		Cells:         cells,
		ActiveSlots:   slices.Clone(t.ActiveSlots),
		DrainingSlots: slices.Clone(t.DrainingSlots),
		UpdatedAtUnix: t.UpdatedAtUnix,
	}
}

func MeshTopologyFromProto(pb *pbi.MeshTopologySnapshot) *MeshTopology {
	if pb == nil || strings.TrimSpace(pb.WorldId) == "" {
		return nil
	}
	cells := make([]MeshCell, 0, len(pb.Cells))
	var maxHalf int32
	for _, c := range pb.Cells {
		mc := MeshCellFromProto(c)
		cells = append(cells, mc)
		for _, v := range []int32{mc.MinX, mc.MinY, mc.MaxX, mc.MaxY} {
			if v < 0 {
				v = -v
			}
			if v > maxHalf {
				maxHalf = v
			}
		}
	}
	if maxHalf == 0 {
		maxHalf = DefaultWorldHalfCm
	}
	slices.SortFunc(cells, func(a, b MeshCell) int {
		return cmp.Compare(a.CellID, b.CellID)
	})
	return &MeshTopology{
		WorldID:       pb.WorldId,
		TopologyEpoch: pb.TopologyEpoch,
		CombatSlotID:  pb.CombatSlotId,
		CombatEpoch:   pb.CombatEpoch,
		WorldHalfCm:   maxHalf,
		Cells:         cells,
		ActiveSlots:   slices.Clone(pb.ActiveSlots),
		DrainingSlots: slices.Clone(pb.DrainingSlots),
		UpdatedAtUnix: pb.UpdatedAtUnix,
	}
}

func (t *MeshTopology) CellByID(cellID string) (MeshCell, bool) {
	if t == nil {
		return MeshCell{}, false
	}
	for _, c := range t.Cells {
		if c.CellID == cellID {
			return c, true
		}
	}
	return MeshCell{}, false
}

// ResolvePoint locates the single authoritative MeshCell covering spatial point p.
func (t *MeshTopology) ResolvePoint(p Point) (MeshCell, bool) {
	if t == nil {
		return MeshCell{}, false
	}
	for _, c := range t.Cells {
		if c.Contains(p, t.WorldHalfCm) {
			return c, true
		}
	}
	return MeshCell{}, false
}

// CellsInBox returns all MeshCells intersecting [lo, hi], sorted deterministically by CellID
// to guarantee deadlock-free multi-cell lock acquisition ordering.
func (t *MeshTopology) CellsInBox(lo, hi Point) []MeshCell {
	if t == nil {
		return nil
	}
	out := make([]MeshCell, 0, 4)
	for _, c := range t.Cells {
		if c.IntersectsBox(lo, hi) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b MeshCell) int {
		return cmp.Compare(a.CellID, b.CellID)
	})
	return out
}

// PlanSplit computes a valid cell-aligned BSP split of cellID into two child MeshCells.
// Child A retains parent's SlotID; Child B is assigned targetSlot (or parent's SlotID if empty).
func (t *MeshTopology) PlanSplit(cellID, targetSlot, axis string, splitCoord int32) (parent, childA, childB MeshCell, err error) {
	parent, ok := t.CellByID(cellID)
	if !ok {
		return MeshCell{}, MeshCell{}, MeshCell{}, ErrMeshCellNotFound
	}
	ax := strings.ToLower(strings.TrimSpace(axis))
	if ax == "" {
		if parent.Width() >= parent.Height() {
			ax = MeshSplitAxisX
		} else {
			ax = MeshSplitAxisY
		}
	}
	if ax != MeshSplitAxisX && ax != MeshSplitAxisY {
		return MeshCell{}, MeshCell{}, MeshCell{}, ErrMeshSplitInvalidAxis
	}
	var lo, hi int32
	if ax == MeshSplitAxisX {
		lo, hi = parent.MinX, parent.MaxX
	} else {
		lo, hi = parent.MinY, parent.MaxY
	}
	if hi-lo < 2*MinMeshCellSizeCm {
		return MeshCell{}, MeshCell{}, MeshCell{}, ErrMeshCellNotSplittable
	}
	if splitCoord == 0 {
		mid := lo + (hi-lo)/2
		// Align split coordinate to MinMeshCellSizeCm grid boundary.
		splitCoord = floor(mid, MinMeshCellSizeCm) * MinMeshCellSizeCm
		if splitCoord <= lo {
			splitCoord = lo + MinMeshCellSizeCm
		}
		if splitCoord >= hi {
			splitCoord = hi - MinMeshCellSizeCm
		}
	}
	if splitCoord <= lo || splitCoord >= hi || splitCoord%MinMeshCellSizeCm != 0 {
		return MeshCell{}, MeshCell{}, MeshCell{}, ErrMeshSplitOutOfBounds
	}
	slotB := strings.TrimSpace(targetSlot)
	if slotB == "" {
		slotB = parent.SlotID
	}
	if slotB == "" {
		return MeshCell{}, MeshCell{}, MeshCell{}, ErrMeshInvalidSlot
	}
	nextEpoch := parent.CellEpoch + 1
	childA = MeshCell{
		CellID:     parent.CellID + "_a",
		WorldID:    parent.WorldID,
		SceneID:    parent.SceneID,
		MinX:       parent.MinX,
		MinY:       parent.MinY,
		MaxX:       parent.MaxX,
		MaxY:       parent.MaxY,
		SlotID:     parent.SlotID,
		CellEpoch:  nextEpoch,
		State:      MeshCellStateActive,
		ParentID:   parent.CellID,
		SplitAxis:  ax,
		SplitCoord: splitCoord,
	}
	childB = childA
	childB.CellID = parent.CellID + "_b"
	childB.SlotID = slotB
	if ax == MeshSplitAxisX {
		childA.MaxX = splitCoord
		childB.MinX = splitCoord
	} else {
		childA.MaxY = splitCoord
		childB.MinY = splitCoord
	}
	return parent, childA, childB, nil
}

// PlanMerge validates that cellAID and cellBID share an exact boundary edge and computes their merged rectangle.
func (t *MeshTopology) PlanMerge(cellAID, cellBID, targetSlot string) (a, b, merged MeshCell, err error) {
	if cellAID == cellBID {
		return MeshCell{}, MeshCell{}, MeshCell{}, ErrMeshMergeNotAdjacent
	}
	var okA, okB bool
	a, okA = t.CellByID(cellAID)
	b, okB = t.CellByID(cellBID)
	if !okA || !okB {
		return MeshCell{}, MeshCell{}, MeshCell{}, ErrMeshCellNotFound
	}
	if a.SceneID != b.SceneID || a.WorldID != b.WorldID {
		return MeshCell{}, MeshCell{}, MeshCell{}, ErrMeshMergeNotAdjacent
	}
	slot := strings.TrimSpace(targetSlot)
	if slot == "" {
		slot = a.SlotID
	}
	if slot == "" {
		return MeshCell{}, MeshCell{}, MeshCell{}, ErrMeshInvalidSlot
	}
	adjacentX := a.MinY == b.MinY && a.MaxY == b.MaxY && (a.MaxX == b.MinX || b.MaxX == a.MinX)
	adjacentY := a.MinX == b.MinX && a.MaxX == b.MaxX && (a.MaxY == b.MinY || b.MaxY == a.MinY)
	if !adjacentX && !adjacentY {
		return MeshCell{}, MeshCell{}, MeshCell{}, ErrMeshMergeNotAdjacent
	}
	mergedID := a.ParentID
	if mergedID == "" || mergedID != b.ParentID {
		mergedID = fmt.Sprintf("m_%d_%d_%d_%d", min(a.MinX, b.MinX), min(a.MinY, b.MinY), max(a.MaxX, b.MaxX), max(a.MaxY, b.MaxY))
	}
	merged = MeshCell{
		CellID:    mergedID,
		WorldID:   a.WorldID,
		SceneID:   a.SceneID,
		MinX:      min(a.MinX, b.MinX),
		MinY:      min(a.MinY, b.MinY),
		MaxX:      max(a.MaxX, b.MaxX),
		MaxY:      max(a.MaxY, b.MaxY),
		SlotID:    slot,
		CellEpoch: max(a.CellEpoch, b.CellEpoch) + 1,
		State:     MeshCellStateActive,
	}
	return a, b, merged, nil
}

// ============================================================================
// Lock-free cluster-wide MeshDirectory (copy-on-write atomic.Pointer)
// ============================================================================

type meshDirMap map[string]*MeshTopology

var globalMeshDir atomic.Pointer[meshDirMap]

// PublishMeshTopology atomically updates the process-local lock-free topology snapshot for worldID,
// ignoring stale snapshots whose TopologyEpoch is not strictly newer than the installed snapshot.
func PublishMeshTopology(topo *MeshTopology) bool {
	if topo == nil || strings.TrimSpace(topo.WorldID) == "" {
		return false
	}
	cp := topo.Clone()
	for {
		oldPtr := globalMeshDir.Load()
		var oldMap meshDirMap
		if oldPtr != nil {
			oldMap = *oldPtr
			if cur := oldMap[cp.WorldID]; cur != nil && cp.TopologyEpoch <= cur.TopologyEpoch {
				return false
			}
		}
		next := make(meshDirMap, len(oldMap)+1)
		for k, v := range oldMap {
			next[k] = v
		}
		next[cp.WorldID] = cp
		if globalMeshDir.CompareAndSwap(oldPtr, &next) {
			return true
		}
	}
}

// ActiveMeshTopology returns the latest lock-free MeshTopology snapshot for worldID, or nil if unset.
func ActiveMeshTopology(worldID string) *MeshTopology {
	ptr := globalMeshDir.Load()
	if ptr == nil {
		return nil
	}
	return (*ptr)[strings.TrimSpace(worldID)]
}

// ResetMeshDirectory clears the process-local topology cache (primarily for deterministic unit tests).
func ResetMeshDirectory() {
	globalMeshDir.Store(nil)
}
