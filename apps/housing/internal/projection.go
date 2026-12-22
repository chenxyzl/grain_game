package housing

import (
	"errors"
	"sync"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/world"
)

// RegionProjection holds a Region's local collision & AOI view of committed estate structures.
type RegionProjection struct {
	mu           sync.RWMutex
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
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unavailable = down
}

func (r *RegionProjection) Reserve(token string, p Placement) error {
	r.mu.Lock()
	defer r.mu.Unlock()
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
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.reserved, token)
}

// ApplyProjection updates this Region's collision & visible projection if version is newer.
// Ignores stale versions cleanly; rebuilding after Region restart applies full committed state.
func (r *RegionProjection) ApplyProjection(estateID string, version uint64, items []Placement) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.unavailable {
		return ErrReservationFailed
	}
	if version < r.committedVer[estateID] {
		return nil
	}
	// Remove previous static colliders for this estate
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
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.statics.SegmentBlocked(a, b, radius)
}

func (r *RegionProjection) VisibleStructures(estateID string) []Placement {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Placement(nil), r.estateItems[estateID]...)
}

func (r *RegionProjection) ReservedCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.reserved)
}

func (r *RegionProjection) VersionOf(estateID string) uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.committedVer[estateID]
}

// ResetForRestart simulates a Region process restart losing all in-memory projections.
func (r *RegionProjection) ResetForRestart() {
	r.mu.Lock()
	defer r.mu.Unlock()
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

// PlaceCrossRegion executes two-phase footprint reservation across all touched Regions,
// commits the authoritative Estate record, projects collision/AOI to each Region, and
// releases partial reservations on any failure!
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

// DemolishCrossRegion deletes from the authoritative Estate and updates every affected Region projection.
func (c *CrossRegionHousingCoordinator) DemolishCrossRegion(estateID string, actor identity.CharacterID, placementID string) (uint64, error) {
	ver, err := c.Housing.Demolish(estateID, actor, placementID)
	if err != nil {
		return 0, err
	}
	_ = c.SyncEstateProjections(estateID)
	return ver, nil
}

// SyncEstateProjections pushes the latest committed Estate version to all Regions intersecting the Plot.
// Safe to retry and used to rebuild a Region after restart.
func (c *CrossRegionHousingCoordinator) SyncEstateProjections(estateID string) error {
	est, err := c.Housing.VisitEstate(estateID, 0)
	if errors.Is(err, ErrNoVisitPermission) {
		// Internal projection sync reads authoritative estate directly.
		c.Housing.mu.RLock()
		rawEst, ok := c.Housing.estates[estateID]
		if ok {
			est = cloneEstate(rawEst)
			err = nil
		}
		c.Housing.mu.RUnlock()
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
