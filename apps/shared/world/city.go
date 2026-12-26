package world

import (
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/table"
	pbi "grain_game/proto/gen/inner"
)

// City load levels, overflow states, and dynamic service identifiers (zero magic strings).
const (
	CityLoadIdle    = "idle"
	CityLoadBusy    = "busy"
	CityLoadCrowded = "crowded"
	CityLoadFull    = "full"

	CityOverflowIdle    = "idle"
	CityOverflowActive  = "active"
	CityOverflowClosing = "closing"

	DefaultCityOverflowHighPct    = 85
	DefaultCityOverflowLowPct     = 70
	DefaultCityOverflowCloseDelay = 5 * time.Minute

	CityIDDawnCapital  = "city_dawn"
	CityIDEmberCitadel = "city_ember"
	CityIDFreeHarbor   = "city_harbor"

	TownIDMorningbreeze = "town_morningbreeze"
	TownIDForgeOutpost  = "town_forge_outpost"
	TownIDTideVillage   = "town_tide_village"
)

// CityServiceType identifies a city-exclusive business service that can temporarily open
// in nearby satellite towns when the parent capital city enters overflow relief mode.
type CityServiceType string

const (
	CityServiceAuction  CityServiceType = "auction"
	CityServiceMail     CityServiceType = "mail"
	CityServiceStorage  CityServiceType = "storage"
	CityServiceTeleport CityServiceType = "teleport"
	CityServiceQuest    CityServiceType = "quest"
)

// CityZone defines a non-combat capital city with high capacity and linked overflow satellite towns.
type CityZone struct {
	CityID       string
	Name         string
	MinX, MinY   int32
	MaxX, MaxY   int32
	Spawn        Point
	Capacity     uint32
	SatelliteIDs []string
}

func (c CityZone) Contains(p Point) bool {
	return p.X >= c.MinX && p.X < c.MaxX && p.Y >= c.MinY && p.Y < c.MaxY
}

// SatelliteTown defines a peripheral town that dynamically unlocks core city services
// whenever its parent capital city hits the overflow hysteresis high watermark.
type SatelliteTown struct {
	TownID           string
	Name             string
	ParentCityID     string
	MinX, MinY       int32
	MaxX, MaxY       int32
	Spawn            Point
	OverflowServices []CityServiceType
}

func (t SatelliteTown) Contains(p Point) bool {
	return p.X >= t.MinX && p.X < t.MaxX && p.Y >= t.MinY && p.Y < t.MaxY
}

func (t SatelliteTown) SupportsService(svc CityServiceType) bool {
	return slices.Contains(t.OverflowServices, svc)
}

// CityCatalog is an immutable definition of multi-center capital cities and their overflow satellite towns.
type CityCatalog struct {
	Cities     []CityZone
	Satellites []SatelliteTown
}

func cityCatalogFromTable() *CityCatalog {
	tbl := table.Get()
	if tbl == nil || tbl.CityTable == nil {
		return nil
	}
	var rows []*table.CityElem
	tbl.CityTable.Range(func(_ uint32, elem *table.CityElem) bool {
		if elem != nil {
			rows = append(rows, elem)
		}
		return true
	})
	if len(rows) == 0 {
		return nil
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].GetId() < rows[j].GetId() })

	var cities []CityZone
	var sats []SatelliteTown
	satByParent := make(map[string][]string)
	for _, r := range rows {
		cid := strings.TrimSpace(r.GetCityId())
		cx, cy := r.GetCenterX(), r.GetCenterY()
		hw, hh := r.GetHalfW(), r.GetHalfH()
		switch strings.TrimSpace(r.GetKind()) {
		case table.CityKindCapital:
			cities = append(cities, CityZone{
				CityID:   cid,
				Name:     r.GetName(),
				MinX:     cx - hw,
				MinY:     cy - hh,
				MaxX:     cx + hw,
				MaxY:     cy + hh,
				Spawn:    Point{X: cx, Y: cy},
				Capacity: r.GetCapacity(),
			})
		case table.CityKindSatellite:
			parent := strings.TrimSpace(r.GetParentCityId())
			var svcs []CityServiceType
			for _, part := range strings.Split(r.GetServices(), ",") {
				if s := strings.TrimSpace(part); s != "" {
					svcs = append(svcs, CityServiceType(s))
				}
			}
			sats = append(sats, SatelliteTown{
				TownID:           cid,
				Name:             r.GetName(),
				ParentCityID:     parent,
				MinX:             cx - hw,
				MinY:             cy - hh,
				MaxX:             cx + hw,
				MaxY:             cy + hh,
				Spawn:            Point{X: cx, Y: cy},
				OverflowServices: svcs,
			})
			satByParent[parent] = append(satByParent[parent], cid)
		}
	}
	if len(cities) == 0 {
		return nil
	}
	for i := range cities {
		cities[i].SatelliteIDs = satByParent[cities[i].CityID]
	}
	return &CityCatalog{Cities: cities, Satellites: sats}
}

// DefaultCityCatalog loads multi-center capital cities and overflow satellite towns from
// the active Excel table (table/主城.xlsx) when loaded, falling back to canonical built-in defaults in minimal unit tests.
func DefaultCityCatalog() *CityCatalog {
	if cat := cityCatalogFromTable(); cat != nil {
		return cat
	}
	allOverflowServices := []CityServiceType{
		CityServiceAuction,
		CityServiceMail,
		CityServiceStorage,
		CityServiceTeleport,
		CityServiceQuest,
	}
	return &CityCatalog{
		Cities: []CityZone{
			{
				CityID:       CityIDDawnCapital,
				Name:         "守望王都",
				MinX:         -3200,
				MinY:         -3200,
				MaxX:         3200,
				MaxY:         3200,
				Spawn:        Point{X: 0, Y: 0},
				Capacity:     256,
				SatelliteIDs: []string{TownIDMorningbreeze},
			},
			{
				CityID:       CityIDEmberCitadel,
				Name:         "灰烬要塞",
				MinX:         -28800,
				MinY:         -3200,
				MaxX:         -22400,
				MaxY:         3200,
				Spawn:        Point{X: -25600, Y: 0},
				Capacity:     256,
				SatelliteIDs: []string{TownIDForgeOutpost},
			},
			{
				CityID:       CityIDFreeHarbor,
				Name:         "自由商港",
				MinX:         22400,
				MinY:         -3200,
				MaxX:         28800,
				MaxY:         3200,
				Spawn:        Point{X: 25600, Y: 0},
				Capacity:     256,
				SatelliteIDs: []string{TownIDTideVillage},
			},
		},
		Satellites: []SatelliteTown{
			{
				TownID:           TownIDMorningbreeze,
				Name:             "晨风镇",
				ParentCityID:     CityIDDawnCapital,
				MinX:             4800,
				MinY:             -1600,
				MaxX:             8000,
				MaxY:             1600,
				Spawn:            Point{X: 6400, Y: 0},
				OverflowServices: allOverflowServices,
			},
			{
				TownID:           TownIDForgeOutpost,
				Name:             "熔炉哨站",
				ParentCityID:     CityIDEmberCitadel,
				MinX:             -20800,
				MinY:             -1600,
				MaxX:             -17600,
				MaxY:             1600,
				Spawn:            Point{X: -19200, Y: 0},
				OverflowServices: allOverflowServices,
			},
			{
				TownID:           TownIDTideVillage,
				Name:             "潮汐村",
				ParentCityID:     CityIDFreeHarbor,
				MinX:             17600,
				MinY:             -1600,
				MaxX:             20800,
				MaxY:             1600,
				Spawn:            Point{X: 19200, Y: 0},
				OverflowServices: allOverflowServices,
			},
		},
	}
}

var defaultCities = DefaultCityCatalog()

func (cat *CityCatalog) CityByID(id string) (CityZone, bool) {
	if cat == nil {
		return CityZone{}, false
	}
	for _, c := range cat.Cities {
		if c.CityID == id {
			return c, true
		}
	}
	return CityZone{}, false
}

func (cat *CityCatalog) SatelliteByID(id string) (SatelliteTown, bool) {
	if cat == nil {
		return SatelliteTown{}, false
	}
	for _, s := range cat.Satellites {
		if s.TownID == id {
			return s, true
		}
	}
	return SatelliteTown{}, false
}

func (cat *CityCatalog) CityAt(p Point) (CityZone, bool) {
	if cat == nil {
		return CityZone{}, false
	}
	for _, c := range cat.Cities {
		if c.Contains(p) {
			return c, true
		}
	}
	return CityZone{}, false
}

func (cat *CityCatalog) IsInAnyCity(p Point) bool {
	_, ok := cat.CityAt(p)
	return ok
}

func (cat *CityCatalog) SatelliteAt(p Point) (SatelliteTown, bool) {
	if cat == nil {
		return SatelliteTown{}, false
	}
	for _, s := range cat.Satellites {
		if s.Contains(p) {
			return s, true
		}
	}
	return SatelliteTown{}, false
}

// ComputeCityLoadLevel classifies city occupancy into idle/busy/crowded/full.
func ComputeCityLoadLevel(pop, capacity uint32) string {
	if capacity == 0 {
		return CityLoadIdle
	}
	pct := (pop * 100) / capacity
	switch {
	case pop >= capacity:
		return CityLoadFull
	case pct >= DefaultCityOverflowHighPct:
		return CityLoadCrowded
	case pct >= 50:
		return CityLoadBusy
	default:
		return CityLoadIdle
	}
}

// CityRuntimeState holds the live population and hysteresis overflow state for a single city.
type CityRuntimeState struct {
	CityID        string
	Population    uint32
	Capacity      uint32
	LoadLevel     string
	OverflowState string // CityOverflowIdle | CityOverflowActive | CityOverflowClosing
	CloseAtUnix   int64
}

func (s CityRuntimeState) IsSatelliteOpen() bool {
	return s.OverflowState == CityOverflowActive || s.OverflowState == CityOverflowClosing
}

// CityOverflowTracker is a single-actor lock-free hysteresis state machine managing
// satellite-town overflow service activation and graceful countdown closure.
// Supports aggregating population reports across multiple split MeshCells covering the same city.
type CityOverflowTracker struct {
	worldID    string
	catalog    *CityCatalog
	highPct    int
	lowPct     int
	closeDelay time.Duration
	version    uint64
	states     map[string]*CityRuntimeState
	byReporter map[string]map[string]uint32 // cityID -> reporterID -> population
}

func NewCityOverflowTracker(worldID string, catalog *CityCatalog, highPct, lowPct int, closeDelay time.Duration) *CityOverflowTracker {
	if catalog == nil {
		catalog = defaultCities
	}
	if highPct <= 0 || highPct > 100 {
		highPct = DefaultCityOverflowHighPct
	}
	if lowPct <= 0 || lowPct >= highPct {
		lowPct = DefaultCityOverflowLowPct
		if lowPct >= highPct {
			lowPct = max(1, highPct-15)
		}
	}
	if closeDelay <= 0 {
		closeDelay = DefaultCityOverflowCloseDelay
	}
	states := make(map[string]*CityRuntimeState, len(catalog.Cities))
	byReporter := make(map[string]map[string]uint32, len(catalog.Cities))
	for _, c := range catalog.Cities {
		states[c.CityID] = &CityRuntimeState{
			CityID:        c.CityID,
			Capacity:      c.Capacity,
			LoadLevel:     CityLoadIdle,
			OverflowState: CityOverflowIdle,
		}
		byReporter[c.CityID] = make(map[string]uint32)
	}
	return &CityOverflowTracker{
		worldID:    worldID,
		catalog:    catalog,
		highPct:    highPct,
		lowPct:     lowPct,
		closeDelay: closeDelay,
		states:     states,
		byReporter: byReporter,
	}
}

const defaultCityReporterID = "_default"

// UpdatePopulation updates a city's population using the default single-reporter slot.
func (tr *CityOverflowTracker) UpdatePopulation(cityID string, pop uint32, now time.Time) (changed bool, st CityRuntimeState) {
	return tr.UpdateReporterPopulation(cityID, defaultCityReporterID, pop, now)
}

// UpdateReporterPopulation records a per-region/per-cell population contribution for cityID,
// sums all active reporters covering that city, and advances the overflow hysteresis state machine.
// Reporting pop == 0 removes that reporter's contribution (used on cell handover/merge commit).
func (tr *CityOverflowTracker) UpdateReporterPopulation(cityID, reporterID string, pop uint32, now time.Time) (changed bool, st CityRuntimeState) {
	cur, ok := tr.states[cityID]
	if !ok {
		return false, CityRuntimeState{}
	}
	rid := strings.TrimSpace(reporterID)
	if rid == "" {
		rid = defaultCityReporterID
	}
	reps := tr.byReporter[cityID]
	if reps == nil {
		reps = make(map[string]uint32)
		tr.byReporter[cityID] = reps
	}
	if pop == 0 {
		delete(reps, rid)
	} else {
		reps[rid] = pop
	}
	var total uint32
	for _, v := range reps {
		total += v
	}

	prev := *cur
	cur.Population = total
	cur.LoadLevel = ComputeCityLoadLevel(total, cur.Capacity)
	pct := 0
	if cur.Capacity > 0 {
		pct = int((total * 100) / cur.Capacity)
	}
	switch cur.OverflowState {
	case CityOverflowIdle:
		if pct >= tr.highPct {
			cur.OverflowState = CityOverflowActive
			cur.CloseAtUnix = 0
		}
	case CityOverflowActive:
		if pct <= tr.lowPct {
			cur.OverflowState = CityOverflowClosing
			cur.CloseAtUnix = now.Add(tr.closeDelay).Unix()
		}
	case CityOverflowClosing:
		if pct >= tr.highPct {
			// Load rebounded during countdown: cancel closing immediately.
			cur.OverflowState = CityOverflowActive
			cur.CloseAtUnix = 0
		} else if cur.CloseAtUnix > 0 && now.Unix() >= cur.CloseAtUnix {
			cur.OverflowState = CityOverflowIdle
			cur.CloseAtUnix = 0
		}
	}
	if *cur != prev {
		tr.version++
		return true, *cur
	}
	return false, *cur
}

// Tick evaluates pending closing countdowns so satellite towns close cleanly even without new population reports.
func (tr *CityOverflowTracker) Tick(now time.Time) bool {
	changed := false
	nowUnix := now.Unix()
	for _, cur := range tr.states {
		if cur.OverflowState == CityOverflowClosing && cur.CloseAtUnix > 0 && nowUnix >= cur.CloseAtUnix {
			cur.OverflowState = CityOverflowIdle
			cur.CloseAtUnix = 0
			changed = true
		}
	}
	if changed {
		tr.version++
	}
	return changed
}

// Snapshot builds a protobuf CityOverflowUpdate ready for cluster broadcast.
func (tr *CityOverflowTracker) Snapshot(now time.Time) *pbi.CityOverflowUpdate {
	entries := make([]*pbi.CityOverflowEntry, 0, len(tr.catalog.Cities))
	for _, c := range tr.catalog.Cities {
		st := tr.states[c.CityID]
		entries = append(entries, &pbi.CityOverflowEntry{
			CityId:        st.CityID,
			Population:    st.Population,
			Capacity:      st.Capacity,
			LoadLevel:     st.LoadLevel,
			OverflowState: st.OverflowState,
			CloseAtUnix:   st.CloseAtUnix,
		})
	}
	return &pbi.CityOverflowUpdate{
		WorldId:       tr.worldID,
		Version:       tr.version,
		Entries:       entries,
		UpdatedAtUnix: now.Unix(),
	}
}

// RecommendCity returns the CityID with the lowest occupancy ratio (preferring non-full cities).
func (cat *CityCatalog) RecommendCity(states map[string]CityRuntimeState) string {
	if cat == nil || len(cat.Cities) == 0 {
		return ""
	}
	bestID := cat.Cities[0].CityID
	bestRatio := 2.0
	for _, c := range cat.Cities {
		st, ok := states[c.CityID]
		ratio := 0.0
		if ok && st.Capacity > 0 {
			ratio = float64(st.Population) / float64(st.Capacity)
		}
		if ratio < bestRatio {
			bestRatio = ratio
			bestID = c.CityID
		}
	}
	return bestID
}

// ============================================================================
// Lock-free process-local CityOverflowDirectory (atomic.Pointer)
// ============================================================================

type CityOverflowSnapshot struct {
	WorldID       string
	Version       uint64
	States        map[string]CityRuntimeState
	UpdatedAtUnix int64
}

type cityOverflowDirMap map[string]*CityOverflowSnapshot

var globalCityOverflowDir atomic.Pointer[cityOverflowDirMap]

func CityOverflowFromProto(pb *pbi.CityOverflowUpdate) *CityOverflowSnapshot {
	if pb == nil || strings.TrimSpace(pb.WorldId) == "" {
		return nil
	}
	states := make(map[string]CityRuntimeState, len(pb.Entries))
	for _, e := range pb.Entries {
		states[e.CityId] = CityRuntimeState{
			CityID:        e.CityId,
			Population:    e.Population,
			Capacity:      e.Capacity,
			LoadLevel:     e.LoadLevel,
			OverflowState: e.OverflowState,
			CloseAtUnix:   e.CloseAtUnix,
		}
	}
	return &CityOverflowSnapshot{
		WorldID:       pb.WorldId,
		Version:       pb.Version,
		States:        states,
		UpdatedAtUnix: pb.UpdatedAtUnix,
	}
}

// PublishCityOverflow atomically updates the lock-free city overflow snapshot for worldID.
func PublishCityOverflow(pb *pbi.CityOverflowUpdate) bool {
	snap := CityOverflowFromProto(pb)
	if snap == nil {
		return false
	}
	for {
		oldPtr := globalCityOverflowDir.Load()
		var oldMap cityOverflowDirMap
		if oldPtr != nil {
			oldMap = *oldPtr
			if cur := oldMap[snap.WorldID]; cur != nil && snap.Version < cur.Version {
				return false
			}
		}
		next := make(cityOverflowDirMap, len(oldMap)+1)
		for k, v := range oldMap {
			next[k] = v
		}
		next[snap.WorldID] = snap
		if globalCityOverflowDir.CompareAndSwap(oldPtr, &next) {
			return true
		}
	}
}

func ActiveCityOverflow(worldID string) *CityOverflowSnapshot {
	ptr := globalCityOverflowDir.Load()
	if ptr == nil {
		return nil
	}
	return (*ptr)[strings.TrimSpace(worldID)]
}

func ResetCityOverflowDirectory() {
	globalCityOverflowDir.Store(nil)
}

// IsCityServiceAvailableAt verifies server-side whether a city-exclusive service (auction/mail/storage/teleport/quest)
// is currently permitted at position pos in worldID: either inside any capital city, OR inside a satellite town
// whose parent city is currently in active/closing overflow mode.
func IsCityServiceAvailableAt(worldID string, pos Point, svc CityServiceType) (allowed bool, locationID string) {
	if city, ok := defaultCities.CityAt(pos); ok {
		return true, city.CityID
	}
	town, ok := defaultCities.SatelliteAt(pos)
	if !ok || !town.SupportsService(svc) {
		return false, ""
	}
	snap := ActiveCityOverflow(worldID)
	if snap == nil {
		return false, ""
	}
	parentState, exists := snap.States[town.ParentCityID]
	if !exists || !parentState.IsSatelliteOpen() {
		return false, ""
	}
	return true, town.TownID
}
