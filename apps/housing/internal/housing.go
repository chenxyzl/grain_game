// Package housing implements open-world land plots, estates, building/furniture
// placement, blueprint snapshots, and cross-region footprint reservations & projections.
package housing

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/world"
)

var (
	ErrPlotNotFound       = errors.New("plot not found")
	ErrPlotAlreadyClaimed = errors.New("plot already claimed")
	ErrEstateNotFound     = errors.New("estate not found")
	ErrNoEditPermission   = errors.New("character lacks edit permission on estate")
	ErrNoVisitPermission  = errors.New("character lacks visit permission on estate")
	ErrOutOfPlotBounds    = errors.New("structure exceeds plot boundaries")
	ErrStructureOverlap   = errors.New("structure overlaps an existing placement")
	ErrStructureNotFound  = errors.New("structure not found")
	ErrReservationFailed  = errors.New("cross-region footprint reservation failed")
)

type AccessLevel uint8

const (
	AccessNone AccessLevel = iota
	AccessVisit
	AccessEdit
)

// Plot defines a claimable land parcel in world coordinates (may span multiple Regions).
type Plot struct {
	PlotID     string
	WorldID    string
	SceneID    string
	MinX, MinY int32
	MaxX, MaxY int32
}

// StructureKind differentiates buildings from interior/exterior furniture.
type StructureKind string

const (
	KindBuilding  StructureKind = "building"
	KindFurniture StructureKind = "furniture"
)

// Placement is an authoritative building or furniture item placed inside an Estate.
type Placement struct {
	ID         string        `json:"id"`
	Kind       StructureKind `json:"kind"`
	TemplateID uint32        `json:"templateId"`
	MinX       int32         `json:"minX"`
	MinY       int32         `json:"minY"`
	MaxX       int32         `json:"maxX"`
	MaxY       int32         `json:"maxY"`
	RotDeg     int32         `json:"rotDeg"`
}

// Blueprint is a reusable layout relative to plot origin (MinX, MinY).
type Blueprint struct {
	Name  string      `json:"name"`
	Items []Placement `json:"items"`
}

// Estate is the authoritative record for a claimed plot, existing independently of owner online status.
type Estate struct {
	EstateID     string                       `json:"estateId"`
	Plot         Plot                         `json:"plot"`
	Owner        identity.CharacterID         `json:"owner"`
	OwnerOnline  bool                         `json:"-"`
	PublicVisit  bool                         `json:"publicVisit"`
	ACL          map[identity.CharacterID]AccessLevel `json:"acl"`
	Version      uint64                       `json:"version"`
	Placements   map[string]Placement         `json:"placements"`
	UpdatedAt    time.Time                    `json:"updatedAt"`
}

// HousingService manages Plot ownership index and EstateActor state.
type HousingService struct {
	mu           sync.RWMutex
	plots        map[string]Plot
	plotToEstate map[string]string
	estates      map[string]*Estate
	ownerIndex   map[identity.CharacterID][]string
	seq          atomic.Uint64
	now          func() time.Time
}

func NewHousingService(now func() time.Time) *HousingService {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &HousingService{
		plots:        make(map[string]Plot),
		plotToEstate: make(map[string]string),
		estates:      make(map[string]*Estate),
		ownerIndex:   make(map[identity.CharacterID][]string),
		now:          now,
	}
}

func (h *HousingService) RegisterPlot(p Plot) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.plots[p.PlotID] = p
}

// ClaimPlot atomically awards a plot to at most ONE claimant under concurrency.
func (h *HousingService) ClaimPlot(plotID string, claimant identity.CharacterID) (*Estate, error) {
	if claimant <= 0 {
		return nil, ErrNoEditPermission
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	plot, ok := h.plots[plotID]
	if !ok {
		return nil, ErrPlotNotFound
	}
	if _, taken := h.plotToEstate[plotID]; taken {
		return nil, ErrPlotAlreadyClaimed
	}
	estateID := fmt.Sprintf("estate_%d", h.seq.Add(1))
	est := &Estate{
		EstateID:    estateID,
		Plot:        plot,
		Owner:       claimant,
		OwnerOnline: true,
		PublicVisit: true,
		ACL:         make(map[identity.CharacterID]AccessLevel),
		Version:     1,
		Placements:  make(map[string]Placement),
		UpdatedAt:   h.now(),
	}
	h.plotToEstate[plotID] = estateID
	h.estates[estateID] = est
	h.ownerIndex[claimant] = append(h.ownerIndex[claimant], estateID)
	return cloneEstate(est), nil
}

// SetOwnerOnline simulates the estate owner going offline/online without unloading the estate.
func (h *HousingService) SetOwnerOnline(estateID string, online bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if est, ok := h.estates[estateID]; ok {
		est.OwnerOnline = online
	}
}

func (h *HousingService) GrantAccess(estateID string, actor, grantee identity.CharacterID, level AccessLevel) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	est, ok := h.estates[estateID]
	if !ok {
		return ErrEstateNotFound
	}
	if est.Owner != actor {
		return ErrNoEditPermission
	}
	if level == AccessNone {
		delete(est.ACL, grantee)
	} else {
		est.ACL[grantee] = level
	}
	return nil
}

func (h *HousingService) SetPublicVisit(estateID string, actor identity.CharacterID, public bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	est, ok := h.estates[estateID]
	if !ok {
		return ErrEstateNotFound
	}
	if est.Owner != actor {
		return ErrNoEditPermission
	}
	est.PublicVisit = public
	return nil
}

// VisitEstate works even when the estate owner is offline, enforcing visit permissions.
func (h *HousingService) VisitEstate(estateID string, visitor identity.CharacterID) (*Estate, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	est, ok := h.estates[estateID]
	if !ok {
		return nil, ErrEstateNotFound
	}
	if est.Owner != visitor && !est.PublicVisit && est.ACL[visitor] < AccessVisit {
		return nil, ErrNoVisitPermission
	}
	return cloneEstate(est), nil
}

func (h *HousingService) canEditLocked(est *Estate, actor identity.CharacterID) bool {
	return est.Owner == actor || est.ACL[actor] >= AccessEdit
}

func (h *HousingService) validatePlacementLocked(est *Estate, p Placement, ignoreID string) error {
	if p.MinX >= p.MaxX || p.MinY >= p.MaxY {
		return ErrOutOfPlotBounds
	}
	if p.MinX < est.Plot.MinX || p.MaxX > est.Plot.MaxX || p.MinY < est.Plot.MinY || p.MaxY > est.Plot.MaxY {
		return ErrOutOfPlotBounds
	}
	for id, other := range est.Placements {
		if id == ignoreID {
			continue
		}
		if rectsOverlap(p.MinX, p.MinY, p.MaxX, p.MaxY, other.MinX, other.MinY, other.MaxX, other.MaxY) {
			return ErrStructureOverlap
		}
	}
	return nil
}

func rectsOverlap(ax0, ay0, ax1, ay1, bx0, by0, bx1, by1 int32) bool {
	return ax0 < bx1 && ax1 > bx0 && ay0 < by1 && ay1 > by0
}

// PreviewPlacement checks bounds & overlap without mutating estate state.
func (h *HousingService) PreviewPlacement(estateID string, actor identity.CharacterID, p Placement) error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	est, ok := h.estates[estateID]
	if !ok {
		return ErrEstateNotFound
	}
	if !h.canEditLocked(est, actor) {
		return ErrNoEditPermission
	}
	return h.validatePlacementLocked(est, p, p.ID)
}

// Place validates edit permission, plot bounds, and non-overlap, then commits the structure.
func (h *HousingService) Place(estateID string, actor identity.CharacterID, p Placement) (uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	est, ok := h.estates[estateID]
	if !ok {
		return 0, ErrEstateNotFound
	}
	if !h.canEditLocked(est, actor) {
		return 0, ErrNoEditPermission
	}
	if p.ID == "" {
		p.ID = fmt.Sprintf("st_%d", h.seq.Add(1))
	}
	if err := h.validatePlacementLocked(est, p, ""); err != nil {
		return 0, err
	}
	est.Placements[p.ID] = p
	est.Version++
	est.UpdatedAt = h.now()
	return est.Version, nil
}

// Move relocates an existing structure atomically after checking bounds and overlap.
func (h *HousingService) Move(estateID string, actor identity.CharacterID, p Placement) (uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	est, ok := h.estates[estateID]
	if !ok {
		return 0, ErrEstateNotFound
	}
	if !h.canEditLocked(est, actor) {
		return 0, ErrNoEditPermission
	}
	if _, exists := est.Placements[p.ID]; !exists {
		return 0, ErrStructureNotFound
	}
	if err := h.validatePlacementLocked(est, p, p.ID); err != nil {
		return 0, err
	}
	est.Placements[p.ID] = p
	est.Version++
	est.UpdatedAt = h.now()
	return est.Version, nil
}

// Demolish removes a structure and increments estate version.
func (h *HousingService) Demolish(estateID string, actor identity.CharacterID, placementID string) (uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	est, ok := h.estates[estateID]
	if !ok {
		return 0, ErrEstateNotFound
	}
	if !h.canEditLocked(est, actor) {
		return 0, ErrNoEditPermission
	}
	if _, exists := est.Placements[placementID]; !exists {
		return 0, ErrStructureNotFound
	}
	delete(est.Placements, placementID)
	est.Version++
	est.UpdatedAt = h.now()
	return est.Version, nil
}

// ExportBlueprint exports the current layout relative to plot origin.
func (h *HousingService) ExportBlueprint(estateID, name string) (Blueprint, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	est, ok := h.estates[estateID]
	if !ok {
		return Blueprint{}, ErrEstateNotFound
	}
	bp := Blueprint{Name: name, Items: make([]Placement, 0, len(est.Placements))}
	for _, p := range est.Placements {
		rel := p
		rel.MinX -= est.Plot.MinX
		rel.MaxX -= est.Plot.MinX
		rel.MinY -= est.Plot.MinY
		rel.MaxY -= est.Plot.MinY
		bp.Items = append(bp.Items, rel)
	}
	return bp, nil
}

// ApplyBlueprint validates all blueprint items atomically before applying them.
func (h *HousingService) ApplyBlueprint(estateID string, actor identity.CharacterID, bp Blueprint) (uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	est, ok := h.estates[estateID]
	if !ok {
		return 0, ErrEstateNotFound
	}
	if !h.canEditLocked(est, actor) {
		return 0, ErrNoEditPermission
	}
	next := make(map[string]Placement, len(bp.Items))
	for i, rel := range bp.Items {
		abs := rel
		abs.ID = fmt.Sprintf("bp_%d_%d", h.seq.Add(1), i)
		abs.MinX += est.Plot.MinX
		abs.MaxX += est.Plot.MinX
		abs.MinY += est.Plot.MinY
		abs.MaxY += est.Plot.MinY
		if abs.MinX >= abs.MaxX || abs.MinY >= abs.MaxY ||
			abs.MinX < est.Plot.MinX || abs.MaxX > est.Plot.MaxX ||
			abs.MinY < est.Plot.MinY || abs.MaxY > est.Plot.MaxY {
			return 0, ErrOutOfPlotBounds
		}
		for _, prev := range next {
			if rectsOverlap(abs.MinX, abs.MinY, abs.MaxX, abs.MaxY, prev.MinX, prev.MinY, prev.MaxX, prev.MaxY) {
				return 0, ErrStructureOverlap
			}
		}
		next[abs.ID] = abs
	}
	est.Placements = next
	est.Version++
	est.UpdatedAt = h.now()
	return est.Version, nil
}

func (h *HousingService) MarshalEstate(estateID string) ([]byte, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	est, ok := h.estates[estateID]
	if !ok {
		return nil, ErrEstateNotFound
	}
	return json.Marshal(est)
}

func (h *HousingService) RestoreEstate(raw []byte) (*Estate, error) {
	var est Estate
	if err := json.Unmarshal(raw, &est); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if est.ACL == nil {
		est.ACL = make(map[identity.CharacterID]AccessLevel)
	}
	if est.Placements == nil {
		est.Placements = make(map[string]Placement)
	}
	h.plots[est.Plot.PlotID] = est.Plot
	h.plotToEstate[est.Plot.PlotID] = est.EstateID
	h.estates[est.EstateID] = &est
	return cloneEstate(&est), nil
}

func cloneEstate(e *Estate) *Estate {
	cp := *e
	cp.ACL = make(map[identity.CharacterID]AccessLevel, len(e.ACL))
	for k, v := range e.ACL {
		cp.ACL[k] = v
	}
	cp.Placements = make(map[string]Placement, len(e.Placements))
	for k, v := range e.Placements {
		cp.Placements[k] = v
	}
	return &cp
}

// AffectedRegions returns all Region grid coordinates touched by a placement box.
func AffectedRegions(p Placement) []world.Point {
	lo := (world.Point{X: p.MinX, Y: p.MinY}).Region()
	hi := (world.Point{X: p.MaxX - 1, Y: p.MaxY - 1}).Region()
	var out []world.Point
	for rx := lo.X; rx <= hi.X; rx++ {
		for ry := lo.Y; ry <= hi.Y; ry++ {
			out = append(out, world.Point{X: rx, Y: ry})
		}
	}
	return out
}
