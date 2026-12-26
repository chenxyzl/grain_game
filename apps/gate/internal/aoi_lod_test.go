package internal

import (
	"testing"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/world"
	"grain_game/proto/gen/ret"
)

func TestAOISchedulerThreeTierLODFrequenciesAndPriorityPromotion(t *testing.T) {
	sched := newAOIScheduler(AOIPolicy{BudgetBytesPerSec: 128 * 1024, MaxVisible: 128}, false)
	teammateID := world.ID{Number: 400}
	sched.SetPriorityEntities([]world.ID{teammateID})

	origin := world.Point{X: 0, Y: 0}
	counts := map[uint64]int{}

	// Run 20 ticks (1 second @ 20Hz); every entity moves 20cm per tick.
	for tick := 1; tick <= 20; tick++ {
		shift := int32(tick * 20)
		rows := []*ret.Move_Nearby{
			{Id: 100, X: 500 + shift, Y: 0, Hp: 100, MaxHp: 100},                 // Tier 0 (5m) -> 20Hz
			{Id: 200, X: 2500 + shift, Y: 0, Hp: 100, MaxHp: 100},                // Tier 1 (25m) -> 5Hz
			{Id: 300, X: 5500 + shift, Y: 0, Hp: 100, MaxHp: 100},                // Tier 2 (55m) -> 2Hz
			{Id: 400, X: 5500 + shift, Y: 200, Hp: 100, MaxHp: 100},              // Teammate at 55m -> promoted to Tier 0 (20Hz)
			{Id: 500, Npc: true, X: 5500 + shift, Y: -200, Hp: 5000, MaxHp: 5000}, // Boss NPC at 55m -> promoted to Tier 0 (20Hz)
		}
		d, _ := sched.step(origin, rows)
		if d == nil {
			continue
		}
		for _, e := range d.Entered {
			counts[e.Id]++
		}
		for _, u := range d.Updated {
			counts[u.Id]++
		}
	}

	if counts[100] != 20 {
		t.Fatalf("expected Tier 0 entity 100 to replicate at 20Hz (20 updates), got %d", counts[100])
	}
	if counts[400] != 20 {
		t.Fatalf("expected priority teammate 400 at 55m to be promoted to 20Hz, got %d", counts[400])
	}
	if counts[500] != 20 {
		t.Fatalf("expected Boss NPC 500 at 55m to be promoted to 20Hz, got %d", counts[500])
	}
	// Tick 1 Entered, then ticks 5, 9, 13, 17 -> 5 total updates (5Hz).
	if counts[200] != 5 {
		t.Fatalf("expected Tier 1 entity 200 to replicate at 5Hz (5 updates), got %d", counts[200])
	}
	// Tick 1 Entered, then tick 11 -> 2 total updates (2Hz).
	if counts[300] != 2 {
		t.Fatalf("expected Tier 2 entity 300 to replicate at 2Hz (2 updates), got %d", counts[300])
	}
}

func TestAOISchedulerBandwidthBudgetEnforcementAndStarvationFairness(t *testing.T) {
	// Tight 16 KB/s budget with 100 close-range fast-moving players using packed mode.
	const budgetBytesPerSec = 16384
	sched := newAOIScheduler(AOIPolicy{BudgetBytesPerSec: budgetBytesPerSec, MaxVisible: 128}, true)
	origin := world.Point{X: 0, Y: 0}

	seenUpdates := make(map[uint64]int, 100)
	totalSentBytes := 0
	totalDeferred := 0

	// Simulate 40 ticks (2 seconds @ 20Hz).
	for tick := 1; tick <= 40; tick++ {
		rows := make([]*ret.Move_Nearby, 0, 100)
		for i := 0; i < 100; i++ {
			rows = append(rows, &ret.Move_Nearby{
				Id:          uint64(1000 + i),
				X:           int32((i%10)*100 + tick*15),
				Y:           int32((i/10)*100 - 500),
				SpeedCm:     600,
				Revision:    uint64(tick),
				WeaponModel: 1,
				Faction:     1,
				Hp:          200,
				MaxHp:       200,
			})
		}
		d, deferred := sched.step(origin, rows)
		totalDeferred += deferred
		if d == nil {
			continue
		}
		if len(d.PackedSnapshot) == 0 || (d.PackedCodec != world.AOICodecBitPack && d.PackedCodec != world.AOICodecBitPackZstd) {
			t.Fatalf("expected packed AOI snapshot when acceptPacked=true, got codec=%d len=%d", d.PackedCodec, len(d.PackedSnapshot))
		}
		if len(d.Entered) != 0 || len(d.Updated) != 0 || len(d.Left) != 0 {
			t.Fatalf("expected legacy protobuf slices cleared when packed_snapshot is populated")
		}
		rawWire, err := proto.Marshal(d)
		if err != nil {
			t.Fatalf("marshal AreaDelta: %v", err)
		}
		totalSentBytes += len(rawWire)

		decoded, _, err := world.DecodeAreaDeltaPacked(d.PackedSnapshot, d.PackedCodec)
		if err != nil {
			t.Fatalf("decode packed snapshot at tick %d: %v", tick, err)
		}
		for _, e := range decoded.Entered {
			seenUpdates[e.Id]++
		}
		for _, u := range decoded.Updated {
			seenUpdates[u.Id]++
		}
	}

	// Verify bandwidth stayed bounded within 2s budget + initial burst allowance.
	maxAllowed := budgetBytesPerSec*2 + budgetBytesPerSec/2
	if totalSentBytes > maxAllowed {
		t.Fatalf("downlink bandwidth exceeded budget: sent=%dB maxAllowed=%dB", totalSentBytes, maxAllowed)
	}
	// Verify every one of the 100 entities received updates (zero starvation).
	if len(seenUpdates) != 100 {
		t.Fatalf("expected all 100 entities to be replicated without starvation, got %d", len(seenUpdates))
	}
	t.Logf("100 crowded players over 2s @ 16KB/s cap: totalSent=%dB deferred=%d", totalSentBytes, totalDeferred)

	// Under an extreme 4KB/s budget in legacy protobuf mode, verify deferred > 0 AND all 80 entities still converge without starvation.
	tightSched := newAOIScheduler(AOIPolicy{BudgetBytesPerSec: 4096, MaxVisible: 128}, false)
	tightSeen := make(map[uint64]int, 80)
	tightDeferred := 0
	for tick := 1; tick <= 40; tick++ {
		rows := make([]*ret.Move_Nearby, 0, 80)
		for i := 0; i < 80; i++ {
			rows = append(rows, &ret.Move_Nearby{
				Id: uint64(2000 + i), X: int32((i%8)*100 + tick*12), Y: int32((i / 8) * 100), Hp: 200, MaxHp: 200,
			})
		}
		d, def := tightSched.step(origin, rows)
		tightDeferred += def
		if d == nil {
			continue
		}
		for _, e := range d.Entered {
			tightSeen[e.Id]++
		}
		for _, u := range d.Updated {
			tightSeen[u.Id]++
		}
	}
	if tightDeferred == 0 {
		t.Fatalf("expected tight 4KB/s budget to defer excess updates")
	}
	if len(tightSeen) != 80 {
		t.Fatalf("expected starvation accumulator to deliver all 80 entities under tight budget, got %d", len(tightSeen))
	}
}

func TestRegionInterestTrackerNineGridAndMeshCellPruning(t *testing.T) {
	tracker := newRegionInterestTracker("world-e03")
	if tracker.HasWatchers() {
		t.Fatalf("expected no watchers initially")
	}
	if !tracker.UpdateWatcher(1, world.Point{X: 100, Y: 100}) {
		t.Fatalf("expected first watcher registration to mark interest changed")
	}
	if !tracker.HasWatchers() {
		t.Fatalf("expected HasWatchers=true")
	}
	// Same region movement should not churn interest set.
	if tracker.UpdateWatcher(1, world.Point{X: 500, Y: 500}) {
		t.Fatalf("expected same-region movement not to trigger interest rebuild")
	}
	// Own region (0,0) and adjacent (1,0), (-1,-1) must be subscribed; far region (5,5) must be pruned.
	if !tracker.InterestedIn(world.CanonicalRegionKey(world.Point{X: 0, Y: 0})) ||
		!tracker.InterestedIn(world.CanonicalRegionKey(world.Point{X: 1, Y: 0})) ||
		!tracker.InterestedIn(world.CanonicalRegionKey(world.Point{X: -1, Y: -1})) {
		t.Fatalf("expected 3x3 neighbor regions to be subscribed")
	}
	if tracker.InterestedIn(world.CanonicalRegionKey(world.Point{X: 5, Y: 5})) {
		t.Fatalf("expected far region (5,5) to be pruned")
	}

	keys, ver1 := tracker.ActiveKeys()
	if len(keys) != 9 || ver1 == 0 {
		t.Fatalf("expected 9 region keys in 3x3 grid, got %d (ver=%d)", len(keys), ver1)
	}

	// Removing last watcher clears interest set completely.
	if !tracker.RemoveWatcher(1) {
		t.Fatalf("expected RemoveWatcher to mark changed")
	}
	if tracker.HasWatchers() {
		t.Fatalf("expected HasWatchers=false after removal")
	}
	keysAfter, ver2 := tracker.ActiveKeys()
	if len(keysAfter) != 0 || ver2 <= ver1 {
		t.Fatalf("expected empty keys after removal, got %v (ver %d -> %d)", keysAfter, ver1, ver2)
	}

	// Dynamic MeshTopology BSP split refresh must immediately update MeshCell interest keys.
	topo1 := &world.MeshTopology{
		WorldID:       "world-e03",
		TopologyEpoch: 1,
		Cells: []world.MeshCell{
			{CellID: "cell-root", MinX: -6400, MinY: -6400, MaxX: 6400, MaxY: 6400},
		},
	}
	world.PublishMeshTopology(topo1)
	defer world.PublishMeshTopology(&world.MeshTopology{WorldID: "world-e03"})
	tracker.UpdateWatcher(2, world.Point{X: 100, Y: 100})
	if !tracker.InterestedIn(world.CanonicalMeshCellKey("cell-root")) {
		t.Fatalf("expected cell-root subscribed")
	}
	topo2 := &world.MeshTopology{
		WorldID:       "world-e03",
		TopologyEpoch: 2,
		Cells: []world.MeshCell{
			{CellID: "cell-west", MinX: -6400, MinY: -6400, MaxX: 0, MaxY: 6400},
			{CellID: "cell-east", MinX: 0, MinY: -6400, MaxX: 6400, MaxY: 6400},
		},
	}
	world.PublishMeshTopology(topo2)
	if !tracker.RefreshTopology(topo2) {
		t.Fatalf("expected RefreshTopology after BSP split to mark interest changed")
	}
	if !tracker.InterestedIn(world.CanonicalMeshCellKey("cell-east")) || !tracker.InterestedIn(world.CanonicalMeshCellKey("cell-west")) {
		t.Fatalf("expected both split cells within 80m view radius to be subscribed")
	}
}
