package anticheat

import (
	"encoding/json"
	"testing"
	"time"

	"grain_game/apps/shared/world"
)

func TestAntiCheatMovementFlyTeleportEconomyRiskScoringAndReplay(t *testing.T) {
	nm := world.NewNavMesh(false)
	nm.AddQuadPoly(0, world.NavAreaWalkable, -2000, -2000, 2000, 2000, 0)

	det := NewCharacterDetector(1001, Policy{
		AuditThreshold:    30,
		ThrottleThreshold: 65,
		KickThreshold:     100,
		MaxGoldPerMinute:  10000,
		MaxTradesPerMin:   3,
	}, nm)

	t0 := time.Unix(1700000000, 0).UTC()

	// 1. Legal movement: 50cm in 100ms at speed 600cm/s -> 0 risk score.
	r1 := det.InspectMove(world.Vec3{X: 0, Y: 0, Z: 0}, 600, t0)
	r2 := det.InspectMove(world.Vec3{X: 50, Y: 0, Z: 0}, 600, t0.Add(100*time.Millisecond))
	if r1.Violation != "" || r2.Violation != "" || det.Score() != 0 {
		t.Fatalf("expected clean score for legal move, got r1=%+v r2=%+v", r1, r2)
	}

	// 2. Fly hack: levitating at Z=500 above ground -> ViolationFlyOrClip (+45, triggers AuditLog).
	rFly := det.InspectMove(world.Vec3{X: 80, Y: 0, Z: 500}, 600, t0.Add(200*time.Millisecond))
	if rFly.Violation != ViolationFlyOrClip || rFly.Action != RiskActionAuditLog {
		t.Fatalf("expected fly hack AuditLog, got %+v", rFly)
	}

	// 3. Teleport hack: jumping 1500cm in 100ms -> ViolationTeleport (+60 -> total 105, triggers Kick!).
	rTP := det.InspectMove(world.Vec3{X: 1580, Y: 0, Z: 0}, 600, t0.Add(300*time.Millisecond))
	if rTP.Violation != ViolationTeleport || rTP.Action != RiskActionKick {
		t.Fatalf("expected teleport escalation to RiskActionKick, got %+v", rTP)
	}

	// 4. Economy anomaly on fresh detector: burst gold + rapid trade laundering.
	econDet := NewCharacterDetector(2002, Policy{MaxGoldPerMinute: 10000, MaxTradesPerMin: 2}, nil)
	if a := econDet.InspectGoldGain(6000, t0); a.Violation != "" {
		t.Fatalf("expected 6000 gold below cap, got %+v", a)
	}
	if a := econDet.InspectGoldGain(6000, t0.Add(10*time.Second)); a.Violation != ViolationGoldBurst {
		t.Fatalf("expected 12000 gold/min to flag ViolationGoldBurst, got %+v", a)
	}
	econDet.InspectTrade(3001, t0.Add(11*time.Second))
	econDet.InspectTrade(3002, t0.Add(12*time.Second))
	if a := econDet.InspectTrade(3003, t0.Add(13*time.Second)); a.Violation != ViolationRapidTradeLoop || a.Action != RiskActionThrottle {
		t.Fatalf("expected 3rd trade/min to flag ViolationRapidTradeLoop + Throttle, got %+v", a)
	}

	// 5. Export deterministic replay JSON evidence stream.
	raw, err := det.ExportReplayJSON()
	if err != nil {
		t.Fatalf("export replay: %v", err)
	}
	var entries []ReplayEntry
	if err := json.Unmarshal(raw, &entries); err != nil || len(entries) < 5 {
		t.Fatalf("expected >=5 chronological replay entries, got len=%d err=%v", len(entries), err)
	}
	if entries[0].Seq >= entries[len(entries)-1].Seq {
		t.Fatalf("expected strictly monotonic replay sequence numbers")
	}
}
