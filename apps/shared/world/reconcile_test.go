package world

import (
	"math/rand"
	"testing"
	"time"
)

func TestMovePredictionReconciliationUnderLatencyJitterAndCrossRegionDenial(t *testing.T) {
	pred := NewMovePredictor(6400)
	rng := rand.New(rand.NewSource(42))

	type delayedReply struct {
		deliverAt int
		authX     int32
		authY     int32
		ackSeq    uint64
		blocked   bool
		denied    bool
	}
	var serverPos Point
	var queue []delayedReply

	// Simulate 30 ticks with variable latency (1..4 ticks) and jitter, plus cross-region denial at X < -400.
	for tick := 1; tick <= 30; tick++ {
		if tick <= 20 {
			in := pred.ApplyLocal(-30, 0)
			// Server evaluates immediately, reply arrives with random jitter delay
			nextX := serverPos.X + in.Dx
			denied := nextX < -400
			if !denied {
				serverPos.X = nextX
			}
			delay := 1 + rng.Intn(4)
			queue = append(queue, delayedReply{
				deliverAt: tick + delay,
				authX:     serverPos.X,
				authY:     serverPos.Y,
				ackSeq:    in.Seq,
				blocked:   denied,
				denied:    denied,
			})
		}
		// Deliver all replies due at this tick (including potentially out-of-order arrivals!)
		rem := queue[:0]
		for _, rep := range queue {
			if rep.deliverAt <= tick {
				pred.Reconcile(rep.authX, rep.authY, rep.ackSeq, rep.blocked, rep.denied)
			} else {
				rem = append(rem, rep)
			}
		}
		queue = rem
	}
	// Drain any remaining delayed replies
	for _, rep := range queue {
		pred.Reconcile(rep.authX, rep.authY, rep.ackSeq, rep.blocked, rep.denied)
	}
	if pred.PredPos != serverPos || pred.AuthPos != serverPos || pred.PendingCount() != 0 {
		t.Fatalf("failed to converge after jitter+denial: pred=%+v auth=%+v server=%+v pending=%d", pred.PredPos, pred.AuthPos, serverPos, pred.PendingCount())
	}

	// Verify RemoteInterpolator smoothly interpolates between timestamped snapshots
	interp := NewRemoteInterpolator(100 * time.Millisecond)
	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	interp.Push(t0, Point{X: 0, Y: 0})
	interp.Push(t0.Add(200*time.Millisecond), Point{X: 200, Y: -100})
	mid := interp.Sample(t0.Add(200 * time.Millisecond)) // renderTime = t0 + 100ms -> exact midpoint!
	if mid.X != 100 || mid.Y != -50 {
		t.Fatalf("expected midpoint (100,-50), got %+v", mid)
	}
}
