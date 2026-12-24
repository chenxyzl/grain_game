package idgen

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"grain_game/apps/shared/testkit"
)

func TestGenerator63BitPropertiesAndParse(t *testing.T) {
	g, err := New(17, 209, 0)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	const n = 2048
	seen := make(map[int64]struct{}, n)
	var prev int64
	for i := 0; i < n; i++ {
		id := g.Next()
		if id <= 0 || uint64(id) > math.MaxInt64 {
			t.Fatalf("id out of positive 63-bit range: %d", id)
		}
		if id <= prev {
			t.Fatalf("id not strictly monotonic: prev=%d cur=%d", prev, id)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate id: %d", id)
		}
		seen[id] = struct{}{}
		if ParseZoneID(id) != 17 || ParseNodeID(id) != 209 {
			t.Fatalf("parsed fields mismatch: zone=%d node=%d", ParseZoneID(id), ParseNodeID(id))
		}
		if ts := ParseTimeMs(id); ts < Epoch {
			t.Fatalf("parsed timestamp below epoch: %d", ts)
		}
		prev = id
	}
}

func TestGeneratorConcurrentUniqueness(t *testing.T) {
	g, err := New(3, 255, 0)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	const goroutines = 8
	const perG = 400
	ch := make(chan int64, goroutines*perG)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perG; j++ {
				ch <- g.Next()
			}
		}()
	}
	wg.Wait()
	close(ch)

	seen := make(map[int64]struct{}, goroutines*perG)
	for id := range ch {
		if id <= 0 {
			t.Fatalf("non-positive id: %d", id)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("concurrent duplicate id: %d", id)
		}
		seen[id] = struct{}{}
	}
	if len(seen) != goroutines*perG {
		t.Fatalf("expected %d unique ids, got %d", goroutines*perG, len(seen))
	}
}

func TestGeneratorRestartWatermarkAndBounds(t *testing.T) {
	futureWatermark := time.Now().UnixMilli() + 5000
	g, err := New(1, 33, futureWatermark)
	if err != nil {
		t.Fatalf("New with watermark failed: %v", err)
	}
	id := g.Next()
	if ts := ParseTimeMs(id); ts <= futureWatermark {
		t.Fatalf("expected timestamp > watermark %d, got %d", futureWatermark, ts)
	}
	if _, err := New(ZoneMax+1, 1, 0); err == nil {
		t.Fatal("expected error when zoneID exceeds ZoneMax")
	}
	if _, err := New(0, NodeMax+1, 0); err == nil {
		t.Fatal("expected error when nodeID exceeds NodeMax")
	}
	// Grain NodeID 1 and 33 must never collide (full 8-bit preservation, no truncation).
	gN1, err := New(0, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	gN33, err := New(0, 33, 0)
	if err != nil {
		t.Fatal(err)
	}
	idN1, idN33 := gN1.Next(), gN33.Next()
	if idN1 == idN33 || ParseNodeID(idN1) != 1 || ParseNodeID(idN33) != 33 {
		t.Fatalf("node 1 vs 33 collision or truncation: %d(%d) vs %d(%d)", idN1, ParseNodeID(idN1), idN33, ParseNodeID(idN33))
	}
	// Distinct zones with identical nodeID never collide.
	gZ1, _ := New(1, 5, 0)
	gZ2, _ := New(2, 5, 0)
	id1, id2 := gZ1.Next(), gZ2.Next()
	if id1 == id2 || ParseZoneID(id1) != 1 || ParseZoneID(id2) != 2 {
		t.Fatalf("cross-zone isolation failed: id1=%d(z=%d) id2=%d(z=%d)", id1, ParseZoneID(id1), id2, ParseZoneID(id2))
	}
}

func TestEtcdWatermarkPersistenceAcrossRestart(t *testing.T) {
	eps := testkit.EtcdEndpoints(t)
	prefix := testkit.NewTestAppName("idgen")
	ctx := context.Background()

	w1, err := StartEtcdWatermark(ctx, EtcdWatermarkConfig{
		Endpoints:     eps,
		Prefix:        prefix,
		ZoneID:        7,
		NodeID:        33,
		WatermarkLead: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("start watermark 1: %v", err)
	}
	id1 := w1.Generator().Next()
	beforeCloseMark := w1.Generator().CurrentWatermarkMs()
	if err := w1.Close(ctx); err != nil {
		t.Fatalf("close watermark 1: %v", err)
	}

	// Simulate immediate restart on the same Grain NodeID 33 -> restored watermark advances past previous close.
	w2, err := StartEtcdWatermark(ctx, EtcdWatermarkConfig{
		Endpoints:     eps,
		Prefix:        prefix,
		ZoneID:        7,
		NodeID:        33,
		WatermarkLead: 500 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("start watermark 2: %v", err)
	}
	defer func() { _ = w2.Close(context.Background()) }()

	id2 := w2.Generator().Next()
	if id2 <= id1 || ParseTimeMs(id2) <= beforeCloseMark || ParseNodeID(id2) != 33 || ParseZoneID(id2) != 7 {
		t.Fatalf("expected restart ID strictly after watermark: id1=%d id2=%d ts2=%d beforeClose=%d", id1, id2, ParseTimeMs(id2), beforeCloseMark)
	}
}
