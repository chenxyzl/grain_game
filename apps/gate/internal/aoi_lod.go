package internal

import (
	"math"
	"slices"
	"sort"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/world"
	"grain_game/proto/gen/ret"
)

const (
	aoiTickInterval           = 50 * time.Millisecond // 20Hz base scheduler tick
	aoiTicksPerSecond         = int64(time.Second / aoiTickInterval)
	defaultAOIBudgetBytesSec  = 24576 // 24 KB/s default per-connection AOI downlink budget
	defaultAOIMaxVisible      = 128
	aoiMaxViewRadiusCm        = int32(8000) // 80m max AOI visibility radius
	aoiTier0MaxDistCm         = int64(1500) // 0..15m: 20Hz high-precision
	aoiTier1MaxDistCm         = int64(4000) // 15..40m: 5Hz standard
	aoiTier2MaxDistCm         = int64(8000) // 40..80m: 2Hz distant crowd

	aoiTier0IntervalTicks uint64 = 1  // 20Hz
	aoiTier1IntervalTicks uint64 = 4  // 5Hz
	aoiTier2IntervalTicks uint64 = 10 // 2Hz

	aoiWeightTier0       int32 = 100
	aoiWeightTier1       int32 = 35
	aoiWeightTier2       int32 = 10
	aoiPriorityRelBonus  int32 = 80
	aoiStarvationPerTick int32 = 25

	aoiEstBytesLegacyEntry = 48
	aoiEstBytesPackedEntry = 16
	aoiEstBytesTier2Packed = 9
	aoiEstBytesLeftEntry   = 10
	aoiFrameHeaderOverhead = 24
	aoiBossMaxHPThreshold  = int32(1000)
	aoiTier2MinMoveDeltaCm = 10.0
	aoiNeighborGridCount   = 9
	aoiBurstDivisor        = 4
	aoiMinBurstTicks       = 2
	aoiDefaultNearbyRadius = int32(1000)
)

// AOITier classifies an entity's replication frequency and payload fidelity.
type AOITier uint8

const (
	AOITier0 AOITier = iota // 0-15m or priority entity (teammate / combat target / boss): 20Hz
	AOITier1                // 15-40m: 5Hz
	AOITier2                // 40-80m distant crowd: 2Hz position+heading lite
)

// AOIPolicy configures E03 Gate-side AOI interest pruning, LOD scheduling, and per-client bandwidth budgeting.
type AOIPolicy struct {
	BudgetBytesPerSec int
	MaxVisible        int
	RegionPruning     bool
}

func (p AOIPolicy) normalized() AOIPolicy {
	if p.BudgetBytesPerSec <= 0 {
		p.BudgetBytesPerSec = defaultAOIBudgetBytesSec
	}
	if p.MaxVisible <= 0 {
		p.MaxVisible = defaultAOIMaxVisible
	}
	return p
}

// regionInterestTracker aggregates the union of active Regions (+ 3x3 neighbors) and MeshCells
// watched by all online connections on this Gate node (shared connection infrastructure).
type regionInterestTracker struct {
	mu          sync.RWMutex
	worldID     string
	topoEpoch   uint64
	watchers    map[uint64]world.Point // watcher uid -> last observed world position (cm)
	watcherCell map[uint64]string      // watcher uid -> last observed dynamic MeshCell ID (when meshing active)
	keys        map[string]struct{}    // cached union of canonical keys ("r:x:y" / "m:cellId")
	sorted      []string
	version     uint64
}

func newRegionInterestTracker(worldID string) *regionInterestTracker {
	return &regionInterestTracker{
		worldID:     worldID,
		watchers:    make(map[uint64]world.Point),
		watcherCell: make(map[uint64]string),
		keys:        make(map[string]struct{}),
	}
}

// UpdateWatcher registers or refreshes a watcher's world position and rebuilds the active Region interest set
// whenever the watcher enters/exits, crosses a 256m Region, crosses a dynamic MeshCell, or observes a new MeshTopology epoch.
func (t *regionInterestTracker) UpdateWatcher(uid uint64, pos world.Point) (changed bool) {
	if uid == 0 {
		return false
	}
	reg := pos.Region()
	topo := world.ActiveMeshTopology(t.worldID)
	var topoEpoch uint64
	var cellID string
	if topo != nil {
		topoEpoch = topo.TopologyEpoch
		if mc, ok := topo.ResolvePoint(pos); ok {
			cellID = mc.CellID
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	prev, ok := t.watchers[uid]
	prevCell := t.watcherCell[uid]
	if ok && prev.Region() == reg && prevCell == cellID && t.topoEpoch == topoEpoch {
		return false
	}
	t.watchers[uid] = pos
	t.watcherCell[uid] = cellID
	t.topoEpoch = topoEpoch
	return t.rebuildLocked(topo)
}

// RefreshTopology rebuilds active MeshCell interest keys immediately when a new MeshTopologySnapshot arrives.
func (t *regionInterestTracker) RefreshTopology(topo *world.MeshTopology) (changed bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if topo != nil {
		t.topoEpoch = topo.TopologyEpoch
		for uid, pos := range t.watchers {
			if mc, ok := topo.ResolvePoint(pos); ok {
				t.watcherCell[uid] = mc.CellID
			}
		}
	}
	return t.rebuildLocked(topo)
}

// RemoveWatcher unregisters a watcher when WatchArea stops or the connection closes.
func (t *regionInterestTracker) RemoveWatcher(uid uint64) (changed bool) {
	if uid == 0 {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.watchers[uid]; !ok {
		return false
	}
	delete(t.watchers, uid)
	delete(t.watcherCell, uid)
	return t.rebuildLocked(world.ActiveMeshTopology(t.worldID))
}

func (t *regionInterestTracker) rebuildLocked(topo *world.MeshTopology) bool {
	next := make(map[string]struct{}, len(t.watchers)*aoiNeighborGridCount)
	for _, pos := range t.watchers {
		centerReg := pos.Region()
		for _, k := range world.NeighborRegionKeys(centerReg) {
			next[k] = struct{}{}
		}
		if topo != nil {
			// Include the watcher's own MeshCell and any MeshCells within max AOI view radius.
			minX := pos.X - aoiMaxViewRadiusCm
			maxX := pos.X + aoiMaxViewRadiusCm
			minY := pos.Y - aoiMaxViewRadiusCm
			maxY := pos.Y + aoiMaxViewRadiusCm
			for _, cell := range topo.Cells {
				if cell.MaxX >= minX && cell.MinX <= maxX && cell.MaxY >= minY && cell.MinY <= maxY {
					next[world.CanonicalMeshCellKey(cell.CellID)] = struct{}{}
				}
			}
		}
	}
	sorted := make([]string, 0, len(next))
	for k := range next {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	if !slices.Equal(sorted, t.sorted) {
		t.keys = next
		t.sorted = sorted
		t.version++
		return true
	}
	return false
}

// ActiveKeys returns a snapshot copy of all canonical Region/MeshCell keys currently subscribed by this Gate.
func (t *regionInterestTracker) ActiveKeys() ([]string, uint64) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]string, len(t.sorted))
	copy(out, t.sorted)
	return out, t.version
}

// HasWatchers reports whether at least one client connection is actively watching AOI on this Gate.
func (t *regionInterestTracker) HasWatchers() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.watchers) > 0
}

// InterestedIn checks whether key belongs to the Gate's currently active Region/MeshCell interest set.
func (t *regionInterestTracker) InterestedIn(key string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if len(t.watchers) == 0 {
		return false
	}
	_, ok := t.keys[key]
	return ok
}

// aoiEntityTrack stores per-connection replication state for one observed neighbor entity (connection-private, lock-free).
type aoiEntityTrack struct {
	sent           *ret.Move_Nearby
	lastSentTick   uint64
	starvation     int32
	lastX, lastY   int32
	heading        uint8
}

// aoiScheduler implements per-connection 3-tier LOD frequency scheduling, priority accumulator,
// downlink bandwidth token bucket, and optional quantized bit-packed + zstd encoding (lock-free).
type aoiScheduler struct {
	policy        AOIPolicy
	acceptPacked  bool
	acceptZstd    bool
	tick          uint64
	seq           uint64
	initialized   bool
	budgetBytes   int64
	maxBurstBytes int64
	bytesPerTick  int64
	tracks        map[world.ID]*aoiEntityTrack
	priorityIDs   map[world.ID]bool // teammates / combat targets promoted to Tier 0
}

func newAOIScheduler(policy AOIPolicy, acceptPacked bool) *aoiScheduler {
	return newAOISchedulerWithZstd(policy, acceptPacked, true)
}

func newAOISchedulerWithZstd(policy AOIPolicy, acceptPacked, acceptZstd bool) *aoiScheduler {
	p := policy.normalized()
	perTick := int64(p.BudgetBytesPerSec) / aoiTicksPerSecond
	if perTick < aoiFrameHeaderOverhead+aoiEstBytesLegacyEntry {
		perTick = aoiFrameHeaderOverhead + aoiEstBytesLegacyEntry
	}
	burst := int64(p.BudgetBytesPerSec) / aoiBurstDivisor
	if burst < perTick*aoiMinBurstTicks {
		burst = perTick * aoiMinBurstTicks
	}
	return &aoiScheduler{
		policy:        p,
		acceptPacked:  acceptPacked,
		acceptZstd:    acceptZstd,
		budgetBytes:   burst,
		maxBurstBytes: burst,
		bytesPerTick:  perTick,
		tracks:        make(map[world.ID]*aoiEntityTrack),
	}
}

// SetPriorityEntities marks teammates or active combat targets to always receive Tier 0 (20Hz) updates.
func (s *aoiScheduler) SetPriorityEntities(ids []world.ID) {
	if len(ids) == 0 {
		s.priorityIDs = nil
		return
	}
	m := make(map[world.ID]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	s.priorityIDs = m
}

func (s *aoiScheduler) classifyTier(origin world.Point, nb *ret.Move_Nearby) (AOITier, bool) {
	id := world.ID{Number: nb.Id, NPC: nb.Npc}
	isPriority := s.priorityIDs[id] || (nb.Npc && nb.MaxHp >= aoiBossMaxHPThreshold)
	if isPriority {
		return AOITier0, true
	}
	dx := int64(nb.X - origin.X)
	dy := int64(nb.Y - origin.Y)
	distSq := dx*dx + dy*dy
	if distSq <= aoiTier0MaxDistCm*aoiTier0MaxDistCm {
		return AOITier0, false
	}
	if distSq <= aoiTier1MaxDistCm*aoiTier1MaxDistCm {
		return AOITier1, false
	}
	return AOITier2, false
}

func tierInterval(tier AOITier) uint64 {
	switch tier {
	case AOITier0:
		return aoiTier0IntervalTicks
	case AOITier1:
		return aoiTier1IntervalTicks
	default:
		return aoiTier2IntervalTicks
	}
}

func tierWeight(tier AOITier) int32 {
	switch tier {
	case AOITier0:
		return aoiWeightTier0
	case AOITier1:
		return aoiWeightTier1
	default:
		return aoiWeightTier2
	}
}

type aoiCandidate struct {
	id       world.ID
	nb       *ret.Move_Nearby
	track    *aoiEntityTrack
	entered  bool
	tier     AOITier
	score    int32
	estBytes int64
	heading  uint8
}

// step runs one 50ms scheduler tick, selecting Entered/Updated/Left entities subject to
// 3-tier LOD intervals and the per-connection bandwidth budget.
// Returns (delta, deferredCount). When nothing needs sending, returns (nil, deferredCount).
func (s *aoiScheduler) step(origin world.Point, rows []*ret.Move_Nearby) (*ret.AreaDelta, int) {
	s.tick++
	s.budgetBytes += s.bytesPerTick
	if s.budgetBytes > s.maxBurstBytes {
		s.budgetBytes = s.maxBurstBytes
	}

	present := make(map[world.ID]*ret.Move_Nearby, len(rows))
	for _, r := range rows {
		if r == nil {
			continue
		}
		present[world.ID{Number: r.Id, NPC: r.Npc}] = r
	}

	// 1. Always emit Left immediately so departing entities never linger as ghosts.
	var left []*ret.Move_Nearby
	for id := range s.tracks {
		if present[id] == nil {
			left = append(left, &ret.Move_Nearby{Id: id.Number, Npc: id.NPC})
			delete(s.tracks, id)
		}
	}

	// 2. Gather eligible Entered / Updated candidates respecting LOD intervals and priority accumulator.
	candidates := make([]aoiCandidate, 0, len(present))
	for id, nb := range present {
		tier, isPriority := s.classifyTier(origin, nb)
		tr := s.tracks[id]
		if tr == nil {
			tr = &aoiEntityTrack{lastX: nb.X, lastY: nb.Y}
			s.tracks[id] = tr
		}
		heading := tr.heading
		if nb.X != tr.lastX || nb.Y != tr.lastY {
			heading = world.QuantizeHeading(nb.X-tr.lastX, nb.Y-tr.lastY)
		}

		isEntered := tr.sent == nil
		if !isEntered {
			if !aoiChangedForTier(tr.sent, nb, tier) {
				continue
			}
			interval := tierInterval(tier)
			if s.tick-tr.lastSentTick < interval {
				continue
			}
		}

		score := tierWeight(tier) + tr.starvation
		if isPriority {
			score += aoiPriorityRelBonus
		}
		if isEntered {
			score += aoiWeightTier0 // prioritize initial appearance so nearby entities pop in quickly
		}
		estBytes := int64(aoiEstBytesLegacyEntry)
		if s.acceptPacked {
			if tier == AOITier2 {
				estBytes = aoiEstBytesTier2Packed
			} else {
				estBytes = aoiEstBytesPackedEntry
			}
		}
		candidates = append(candidates, aoiCandidate{
			id:       id,
			nb:       nb,
			track:    tr,
			entered:  isEntered,
			tier:     tier,
			score:    score,
			estBytes: estBytes,
			heading:  heading,
		})
	}

	// Highest priority score first (deterministic tie-break by ID).
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		if candidates[i].id.NPC != candidates[j].id.NPC {
			return !candidates[i].id.NPC
		}
		return candidates[i].id.Number < candidates[j].id.Number
	})

	initial := !s.initialized
	if !initial && len(left) == 0 && len(candidates) == 0 {
		return nil, 0
	}

	budgetRemaining := s.budgetBytes - aoiFrameHeaderOverhead - int64(len(left)*aoiEstBytesLeftEntry)
	if initial && budgetRemaining < s.maxBurstBytes {
		// Allow initial frame burst so first view is responsive even on tight budgets.
		budgetRemaining = s.maxBurstBytes
	}

	delta := &ret.AreaDelta{
		Initial: initial,
		Left:    left,
	}
	packMeta := make(map[world.ID]world.AOIPackMeta, len(candidates))
	deferred := 0
	sentCount := 0

	for _, c := range candidates {
		if sentCount > 0 && budgetRemaining < c.estBytes {
			c.track.starvation += aoiStarvationPerTick
			deferred++
			continue
		}
		budgetRemaining -= c.estBytes
		sentCount++

		snapshot := cloneNearbyForTier(c.nb, c.tier)
		if c.entered {
			delta.Entered = append(delta.Entered, snapshot)
		} else {
			delta.Updated = append(delta.Updated, snapshot)
		}
		c.track.sent = snapshot
		c.track.lastSentTick = s.tick
		c.track.starvation = 0
		c.track.lastX = c.nb.X
		c.track.lastY = c.nb.Y
		c.track.heading = c.heading
		packMeta[c.id] = world.AOIPackMeta{
			Heading:   c.heading,
			Tier2Lite: c.tier == AOITier2,
		}
	}

	if deferred > 0 {
		metrics.AOIBudgetDeferred.Add(float64(deferred))
	}
	if !delta.Initial && len(delta.Entered) == 0 && len(delta.Updated) == 0 && len(delta.Left) == 0 {
		return nil, deferred
	}

	s.initialized = true
	s.seq++
	delta.Sequence = s.seq

	actualCost := int64(aoiFrameHeaderOverhead + len(delta.Left)*aoiEstBytesLeftEntry)
	if s.acceptPacked {
		legacySize := int64(proto.Size(delta))
		packed, codec, err := world.EncodeAreaDeltaPackedWithOptions(delta, origin.X, origin.Y, packMeta, s.acceptZstd)
		if err == nil {
			delta.Entered = nil
			delta.Updated = nil
			delta.Left = nil
			delta.PackedSnapshot = packed
			delta.PackedCodec = codec
			actualCost = int64(len(packed)) + aoiFrameHeaderOverhead
			if saved := legacySize - int64(len(packed)); saved > 0 {
				metrics.AOIPackedBytesSaved.Add(float64(saved))
			}
		}
	} else {
		actualCost = int64(proto.Size(delta))
	}

	s.budgetBytes -= actualCost
	if s.budgetBytes < -s.bytesPerTick {
		s.budgetBytes = -s.bytesPerTick
	}
	return delta, deferred
}

func aoiChangedForTier(prev, cur *ret.Move_Nearby, tier AOITier) bool {
	if tier == AOITier2 {
		// Distant Tier-2 crowd only replicates meaningful movement (>= aoiTier2MinMoveDeltaCm) to save bandwidth.
		dx := math.Abs(float64(cur.X - prev.X))
		dy := math.Abs(float64(cur.Y - prev.Y))
		return dx >= aoiTier2MinMoveDeltaCm || dy >= aoiTier2MinMoveDeltaCm
	}
	return !proto.Equal(prev, cur)
}

func cloneNearbyForTier(src *ret.Move_Nearby, tier AOITier) *ret.Move_Nearby {
	if tier == AOITier2 {
		return &ret.Move_Nearby{
			Id:  src.Id,
			Npc: src.Npc,
			X:   src.X,
			Y:   src.Y,
		}
	}
	return proto.Clone(src).(*ret.Move_Nearby)
}
