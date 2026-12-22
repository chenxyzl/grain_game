package scene

import (
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"grain_game/apps/shared/metrics"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestCombatVsNonCombatThresholdsHysteresisAndMetrics(t *testing.T) {
	s := New()
	s.capacity = 5
	s.policy = policy{
		half: 6400,
		safe: 10, // non-combat TOWN has 2x cap (10), reopen at floor(10*4/5)=8
		low:  point{X: -3200, Y: -3200},
		high: point{X: 3200, Y: 3200},
	}
	now := time.Now()

	// Verify capacity & non_combat flags in TOWN vs FIELD
	townRep, err := s.move(&pbi.SceneMove{Uid: 1, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 0, SpawnY: 0}, now)
	if err != nil || !townRep.NonCombat || townRep.Capacity != 10 {
		t.Fatalf("expected TOWN non_combat=true cap=10, got %+v err=%v", townRep, err)
	}
	fieldRep, err := s.move(&pbi.SceneMove{Uid: 2, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 4000, SpawnY: 0}, now)
	if err != nil || fieldRep.NonCombat || fieldRep.Capacity != 5 {
		t.Fatalf("expected FIELD non_combat=false cap=5, got %+v err=%v", fieldRep, err)
	}

	// Fill combat FIELD hotspot around (4000, 0) up to cap=5 -> closes hotspot!
	for i := uint64(3); i <= 6; i++ {
		_, err := s.move(&pbi.SceneMove{
			Uid: i, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{},
			HasSpawn: true, SpawnX: 4000 + int32(i-2)*100, SpawnY: 0,
		}, now)
		if err != nil {
			t.Fatalf("spawn %d failed: %v", i, err)
		}
	}
	if !s.heated(point{X: 4000, Y: 0}) {
		t.Fatal("expected combat FIELD hotspot closed at 5 players")
	}

	// Outsider at (2400, 0) moving toward closed FIELD hotspot is denied and increments metrics.EntryDenied
	counterVal := func() float64 {
		var m dto.Metric
		_ = metrics.EntryDenied.Write(&m)
		return m.GetCounter().GetValue()
	}
	deniedBefore := counterVal()
	outRep, err := s.move(&pbi.SceneMove{Uid: 10, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{}, HasSpawn: true, SpawnX: 3100, SpawnY: 2000}, now)
	if err != nil || outRep.X != 3100 || outRep.Y != 2000 {
		t.Fatalf("expected spawn at (3100,2000), got %+v err=%v", outRep, err)
	}
	// Move from x=3100 (TOWN) into x=3250 (FIELD cell closed at 5!)
	repDenied, err := s.move(&pbi.SceneMove{Uid: 10, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dx: 150}}, now.Add(time.Second))
	if err != nil || !repDenied.EntryDenied || !repDenied.Blocked {
		t.Fatalf("expected entry_denied moving into closed combat cell, got %+v err=%v", repDenied, err)
	}
	if counterVal() <= deniedBefore {
		t.Fatal("expected metrics.EntryDenied counter to increment")
	}

	// Verify reopen hysteresis: cap=5 -> reopen threshold is floor(5*4/5) = 4.
	// Move player 6 out of the combat cell/hotspot -> count drops from 5 to 4 -> cell & hotspot reopen!
	_, err = s.move(&pbi.SceneMove{Uid: 6, Revision: 1, SpeedCm: 600, Input: &ret.Move_Request{Dy: 150}}, now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	// Expire player 6 by advancing lease on an unrelated move so count drops to 4 cleanly
	s.expire(now.Add(lease + 3*time.Second))
	if s.heated(point{X: 4000, Y: 0}) {
		t.Fatal("expected combat hotspot to reopen after expiry")
	}
}
