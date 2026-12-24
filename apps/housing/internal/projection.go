package housing

import (
	"errors"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/world"
)

// RegionProjection 持有单个 Region 本地已提交庄园建筑的碰撞与 AOI 投影（由所属 RegionActor 独占无锁）：
// 支持跨区建造前的两阶段占地预留（Reserve/Release），以及按单调版本号幂等应用布局投影（防旧版本覆盖）。
type RegionProjection struct {
	coord        world.Point
	unavailable  bool
	reserved     map[string]Placement // reservationToken -> footprint
	committedVer map[string]uint64    // estateID -> latest applied version
	estateItems  map[string][]Placement
	statics      *world.StaticMap
}

func NewRegionProjection(coord world.Point) *RegionProjection {
	return &RegionProjection{
		coord:        coord,
		reserved:     make(map[string]Placement),
		committedVer: make(map[string]uint64),
		estateItems:  make(map[string][]Placement),
		statics:      world.NewStaticMap(),
	}
}

func (r *RegionProjection) SetUnavailable(down bool) {
	r.unavailable = down
}

func (r *RegionProjection) Reserve(token string, p Placement) error {
	if r.unavailable {
		return ErrReservationFailed
	}
	for _, existing := range r.reserved {
		if rectsOverlap(p.MinX, p.MinY, p.MaxX, p.MaxY, existing.MinX, existing.MinY, existing.MaxX, existing.MaxY) {
			return ErrStructureOverlap
		}
	}
	for _, list := range r.estateItems {
		for _, existing := range list {
			if existing.ID != p.ID && rectsOverlap(p.MinX, p.MinY, p.MaxX, p.MaxY, existing.MinX, existing.MinY, existing.MaxX, existing.MaxY) {
				return ErrStructureOverlap
			}
		}
	}
	r.reserved[token] = p
	return nil
}

func (r *RegionProjection) Release(token string) {
	delete(r.reserved, token)
}

// ApplyProjection updates this Region's collision & visible projection if version is newer.
func (r *RegionProjection) ApplyProjection(estateID string, version uint64, items []Placement) error {
	if r.unavailable {
		return ErrReservationFailed
	}
	if version < r.committedVer[estateID] {
		return nil
	}
	for _, prev := range r.estateItems[estateID] {
		r.statics.RemoveByID(estateID + ":" + prev.ID)
	}
	var kept []Placement
	for _, it := range items {
		for _, reg := range AffectedRegions(it) {
			if reg == r.coord {
				kept = append(kept, it)
				r.statics.Add(world.StaticObstacle{
					ID:   estateID + ":" + it.ID,
					Kind: world.ObstacleBox,
					X:    it.MinX, Y: it.MinY, MaxX: it.MaxX, MaxY: it.MaxY,
				})
				break
			}
		}
	}
	r.estateItems[estateID] = kept
	r.committedVer[estateID] = version
	return nil
}

func (r *RegionProjection) SegmentBlocked(a, b world.Point, radius int32) bool {
	return r.statics.SegmentBlocked(a, b, radius)
}

func (r *RegionProjection) VisibleStructures(estateID string) []Placement {
	return append([]Placement(nil), r.estateItems[estateID]...)
}

func (r *RegionProjection) ReservedCount() int {
	return len(r.reserved)
}

func (r *RegionProjection) VersionOf(estateID string) uint64 {
	return r.committedVer[estateID]
}

// ResetForRestart simulates a Region process restart losing all in-memory projections.
func (r *RegionProjection) ResetForRestart() {
	r.reserved = make(map[string]Placement)
	r.committedVer = make(map[string]uint64)
	r.estateItems = make(map[string][]Placement)
	r.statics = world.NewStaticMap()
}

// CrossRegionHousingCoordinator coordinates footprint reserve -> commit -> project -> compensate
// across all affected Regions for a single authoritative Estate record.
type CrossRegionHousingCoordinator struct {
	Housing *HousingService
	Regions map[world.Point]*RegionProjection
}

func (c *CrossRegionHousingCoordinator) PlaceCrossRegion(estateID string, actor identity.CharacterID, p Placement, token string) (uint64, error) {
	if err := c.Housing.PreviewPlacement(estateID, actor, p); err != nil {
		return 0, err
	}
	touched := AffectedRegions(p)
	reserved := make([]*RegionProjection, 0, len(touched))
	releaseAll := func() {
		for _, reg := range reserved {
			reg.Release(token)
		}
	}
	for _, coord := range touched {
		reg, ok := c.Regions[coord]
		if !ok {
			releaseAll()
			return 0, ErrReservationFailed
		}
		if err := reg.Reserve(token, p); err != nil {
			releaseAll()
			return 0, err
		}
		reserved = append(reserved, reg)
	}
	ver, err := c.Housing.Place(estateID, actor, p)
	releaseAll()
	if err != nil {
		return 0, err
	}
	_ = c.SyncEstateProjections(estateID)
	return ver, nil
}

func (c *CrossRegionHousingCoordinator) DemolishCrossRegion(estateID string, actor identity.CharacterID, placementID string) (uint64, error) {
	ver, err := c.Housing.Demolish(estateID, actor, placementID)
	if err != nil {
		return 0, err
	}
	_ = c.SyncEstateProjections(estateID)
	return ver, nil
}

func (c *CrossRegionHousingCoordinator) SyncEstateProjections(estateID string) error {
	est, err := c.Housing.VisitEstate(estateID, 0)
	if errors.Is(err, ErrNoVisitPermission) {
		if rawEst, ok := c.Housing.estates[estateID]; ok {
			est = cloneEstate(rawEst)
			err = nil
		}
	}
	if err != nil {
		return err
	}
	items := make([]Placement, 0, len(est.Placements))
	for _, p := range est.Placements {
		items = append(items, p)
	}
	plotBox := Placement{MinX: est.Plot.MinX, MinY: est.Plot.MinY, MaxX: est.Plot.MaxX, MaxY: est.Plot.MaxY}
	var firstErr error
	for _, coord := range AffectedRegions(plotBox) {
		if reg, ok := c.Regions[coord]; ok {
			if err := reg.ApplyProjection(est.EstateID, est.Version, items); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
