package combat

import (
	"math"
	"time"

	"grain_game/apps/shared/world"
)

const (
	// RewindTickPeriod is the fixed 20Hz simulation snapshot cadence (50ms).
	RewindTickPeriod = 50 * time.Millisecond
	// RewindHistoryWindow is the total server-side position history kept per unit (500ms).
	RewindHistoryWindow = 500 * time.Millisecond
	// RewindMaxSamples holds >= 550ms of 20Hz samples inside a fixed ring buffer (zero heap churn).
	RewindMaxSamples = 12
	// MaxLagCompensationRTT caps one-way rewind offset (250ms) to prevent artificial lag exploits.
	MaxLagCompensationWindow = 250 * time.Millisecond
	// DefaultRTTSmoothAlpha is the EWMA smoothing factor for per-unit RTT tracking.
	DefaultRTTSmoothAlpha = 0.25
)

// RewindSample records a unit's authoritative 3D position at a specific server timestamp.
type RewindSample struct {
	At   time.Time
	Pos  world.Point
	Z    int32
	Dead bool
}

// rewindRing stores the last RewindMaxSamples snapshots for one combat unit in a fixed-size ring.
type rewindRing struct {
	samples [RewindMaxSamples]RewindSample
	head    int // next write slot
	count   int
}

func (r *rewindRing) push(s RewindSample) {
	// Coalesce multiple updates within the same millisecond or overwrite oldest on wrap.
	if r.count > 0 {
		lastIdx := (r.head - 1 + RewindMaxSamples) % RewindMaxSamples
		if !s.At.After(r.samples[lastIdx].At) {
			r.samples[lastIdx] = s
			return
		}
	}
	r.samples[r.head] = s
	r.head = (r.head + 1) % RewindMaxSamples
	if r.count < RewindMaxSamples {
		r.count++
	}
}

// sampleAt linearly interpolates the unit's historical 3D position at targetTime.
func (r *rewindRing) sampleAt(targetTime time.Time) (RewindSample, bool) {
	if r.count == 0 {
		return RewindSample{}, false
	}
	oldestIdx := (r.head - r.count + RewindMaxSamples) % RewindMaxSamples
	newestIdx := (r.head - 1 + RewindMaxSamples) % RewindMaxSamples
	oldest := r.samples[oldestIdx]
	newest := r.samples[newestIdx]
	if !targetTime.After(oldest.At) {
		return oldest, true
	}
	if !targetTime.Before(newest.At) {
		return newest, true
	}
	for i := 0; i < r.count-1; i++ {
		a := r.samples[(oldestIdx+i)%RewindMaxSamples]
		b := r.samples[(oldestIdx+i+1)%RewindMaxSamples]
		if !targetTime.Before(a.At) && !targetTime.After(b.At) {
			span := b.At.Sub(a.At)
			if span <= 0 {
				return b, true
			}
			t := float64(targetTime.Sub(a.At)) / float64(span)
			return RewindSample{
				At: targetTime,
				Pos: world.Point{
					X: int32(math.Round(float64(a.Pos.X) + t*float64(b.Pos.X-a.Pos.X))),
					Y: int32(math.Round(float64(a.Pos.Y) + t*float64(b.Pos.Y-a.Pos.Y))),
				},
				Z:    int32(math.Round(float64(a.Z) + t*float64(b.Z-a.Z))),
				Dead: a.Dead,
			}, true
		}
	}
	return newest, true
}

// RewindBuffer maintains lock-free 500ms fixed-tick position histories and smoothed RTT per unit.
type RewindBuffer struct {
	rings       map[world.ID]*rewindRing
	smoothedRTT map[world.ID]time.Duration
}

func NewRewindBuffer() *RewindBuffer {
	return &RewindBuffer{
		rings:       make(map[world.ID]*rewindRing),
		smoothedRTT: make(map[world.ID]time.Duration),
	}
}

// Record stores a unit's authoritative 3D snapshot at server time at.
func (b *RewindBuffer) Record(id world.ID, pos world.Point, z int32, dead bool, at time.Time) {
	if b == nil {
		return
	}
	ring := b.rings[id]
	if ring == nil {
		ring = &rewindRing{}
		b.rings[id] = ring
	}
	ring.push(RewindSample{At: at, Pos: pos, Z: z, Dead: dead})
}

// ObserveRTT updates the unit's EWMA smoothed RTT, clamped against negative/extreme samples.
func (b *RewindBuffer) ObserveRTT(id world.ID, sample time.Duration) time.Duration {
	if b == nil {
		return 0
	}
	if sample < 0 {
		sample = 0
	}
	maxRTT := MaxLagCompensationWindow * 2
	if sample > maxRTT {
		sample = maxRTT
	}
	prev, ok := b.smoothedRTT[id]
	if !ok {
		b.smoothedRTT[id] = sample
		return sample
	}
	next := time.Duration(float64(prev)*(1-DefaultRTTSmoothAlpha) + float64(sample)*DefaultRTTSmoothAlpha)
	b.smoothedRTT[id] = next
	return next
}

// EffectiveRewindOffset returns the anti-cheat-clamped one-way lag compensation offset (<= 250ms).
func (b *RewindBuffer) EffectiveRewindOffset(id world.ID, overrideRTT time.Duration) time.Duration {
	rtt := overrideRTT
	if rtt <= 0 && b != nil {
		rtt = b.smoothedRTT[id]
	}
	if rtt <= 0 {
		return 0
	}
	half := rtt / 2
	if half > MaxLagCompensationWindow {
		return MaxLagCompensationWindow
	}
	return half
}

// RewindAt returns the interpolated historical 3D position of unit id at (now - rewindOffset),
// strictly clamping rewindOffset within [0, MaxLagCompensationWindow].
func (b *RewindBuffer) RewindAt(id world.ID, now time.Time, rewindOffset time.Duration) (RewindSample, bool) {
	if b == nil {
		return RewindSample{}, false
	}
	ring := b.rings[id]
	if ring == nil {
		return RewindSample{}, false
	}
	if rewindOffset < 0 {
		rewindOffset = 0
	}
	if rewindOffset > MaxLagCompensationWindow {
		rewindOffset = MaxLagCompensationWindow
	}
	return ring.sampleAt(now.Add(-rewindOffset))
}

// CalibrateDefensiveWindow 根据平滑 RTT 对弹反打铁/闪避无敌帧起止时间做网游延迟校准（上限 250ms）。
func (b *RewindBuffer) CalibrateDefensiveWindow(id world.ID, now time.Time, baseDuration, clientRTT time.Duration) (startAt, endAt time.Time) {
	offset := b.EffectiveRewindOffset(id, clientRTT)
	return now.Add(-offset), now.Add(baseDuration)
}
