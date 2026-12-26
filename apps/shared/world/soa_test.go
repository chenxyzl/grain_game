package world

import "testing"

func TestSoASpaceDenseCompactionSpatialHashAndCollision(t *testing.T) {
	soa := NewSoASpace(32)
	id1 := ID{Number: 1}
	id2 := ID{Number: 2}
	id3 := ID{Number: 3, NPC: true}

	soa.Upsert(id1, 0, 0, 100, 0, 100, 100, 600, 1, 0)
	soa.Upsert(id2, 200, 0, 0, 0, 100, 100, 600, 1, 0)
	soa.Upsert(id3, 1500, 1500, 0, 0, 240, 240, 400, 1, EntityFlagNPC)

	if soa.Len() != 3 {
		t.Fatalf("expected 3 entities, got %d", soa.Len())
	}

	// Swept collision from (0,0) -> (250,0) must hit id2 at (200,0) with combinedRadius=80.
	if !soa.SegmentBlocked(id1, 0, 0, 250, 0, 80, false) {
		t.Fatalf("expected swept segment to collide with entity 2")
	}
	// With skipPlayerVsPlayer=true (capital city mode), player-vs-player collision is skipped.
	if soa.SegmentBlocked(id1, 0, 0, 250, 0, 80, true) {
		t.Fatalf("expected skipPlayerVsPlayer to bypass player-vs-player collision")
	}

	// QueryRadius 500cm around (0,0) should find id1 and id2, excluding far id3.
	found := map[ID]bool{}
	soa.QueryRadius(0, 0, 500, func(slot int32) bool {
		found[soa.IDs[slot]] = true
		return true
	})
	if !found[id1] || !found[id2] || found[id3] {
		t.Fatalf("unexpected radius query result: %+v", found)
	}

	// Swap-remove id1 -> arrays stay compact with len=2 and id3 moved cleanly into slot 0.
	if !soa.Remove(id1) {
		t.Fatalf("expected remove id1 to succeed")
	}
	if soa.Len() != 2 {
		t.Fatalf("expected len=2 after swap-remove, got %d", soa.Len())
	}
	if slot, ok := soa.Slot(id3); !ok || soa.IDs[slot] != id3 || soa.PosX[slot] != 1500 {
		t.Fatalf("expected id3 slot remapped cleanly after swap-remove, got slot=%d ok=%v", slot, ok)
	}

	// Integrate velocities on remaining entities (add velocity to id2 and tick 0.5s).
	soa.Upsert(id2, 200, 0, 400, -200, 100, 100, 600, 2, 0)
	soa.IntegrateVelocities(0.5)
	s2, _ := soa.Slot(id2)
	if soa.PosX[s2] != 400 || soa.PosY[s2] != -100 {
		t.Fatalf("expected integrated position (400,-100), got (%d,%d)", soa.PosX[s2], soa.PosY[s2])
	}
}

func TestSoASpaceUpsertAcrossZeroAxisMarksHashDirty(t *testing.T) {
	soa := NewSoASpace(16)
	mover := ID{Number: 1}
	probe := ID{Number: 2}

	// Start mover at X=-100 (floorDiv=-1, truncDiv=0) and rebuild spatial hash.
	soa.Upsert(mover, -100, 0, 0, 0, 100, 100, 600, 1, 0)
	soa.RebuildHash()

	// Move mover via Upsert to X=+100 (floorDiv=0, truncDiv=0): hash MUST be marked dirty!
	soa.Upsert(mover, 100, 0, 0, 0, 100, 100, 600, 2, 0)
	if !soa.SegmentBlocked(probe, 80, 0, 120, 0, 80, false) {
		t.Fatalf("expected collision at X=+100 after Upsert crossed X=0 from -100")
	}
}

func BenchmarkSoASpaceCollisionQuery(b *testing.B) {
	soa := NewSoASpace(500)
	for i := 0; i < 500; i++ {
		soa.Upsert(ID{Number: uint64(i + 1)}, int32((i%25)*120), int32((i/25)*120), 0, 0, 100, 100, 600, 1, 0)
	}
	soa.RebuildHash()
	self := ID{Number: 1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = soa.SegmentBlocked(self, 0, 0, 90, 0, 80, false)
	}
}
