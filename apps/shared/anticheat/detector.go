// Package anticheat provides lock-free movement & economy anomaly risk scoring and
// deterministic per-character behavior replay ring buffers for anti-cheat enforcement & audit.
package anticheat

import (
	"encoding/json"
	"math"
	"time"

	"grain_game/apps/shared/world"
)

const (
	DefaultAuditScoreThreshold    = 30
	DefaultThrottleScoreThreshold = 65
	DefaultKickScoreThreshold     = 100
	DefaultReplayBufferCapacity   = 128

	// Movement risk thresholds.
	defaultSpeedToleranceRatio = 1.25 // Allow 25% jitter margin before flagging sustained speedhack
	defaultTeleportStepCm      = 450.0
	minAllowedStepCm           = 60.0
	teleportDistMultiplier     = 2.5
	fallbackMoveDeltaSec       = 0.05
	scoreSpeedHack             = 25
	scoreTeleportHack          = 60
	scoreFlyHack               = 45
	scoreEconomyBurst          = 40
	scoreRapidTradeLoop        = 35

	// Deterministic replay event type tags.
	ReplayEventMove      = "move"
	ReplayEventGold      = "gold"
	ReplayEventTrade     = "trade"
	ReplayEventViolation = "violation"
	BehaviorEventAlert   = "anticheat_alert"

	// Economy sliding window thresholds.
	defaultGoldWindow        = time.Minute
	defaultMaxGoldPerMinute  = int64(50000)
	defaultMaxTradesPerMin   = 15
	scoreDecayHalfLife       = 5 * time.Minute
)

// ViolationKind identifies the specific anti-cheat anomaly category.
type ViolationKind string

const (
	ViolationSpeedHack      ViolationKind = "movement.speed_hack"
	ViolationTeleport       ViolationKind = "movement.teleport"
	ViolationFlyOrClip      ViolationKind = "movement.fly_or_clip"
	ViolationGoldBurst      ViolationKind = "economy.gold_burst"
	ViolationRapidTradeLoop ViolationKind = "economy.rapid_trade_loop"
)

// RiskAction is the graduated enforcement response emitted by the detector.
type RiskAction uint8

const (
	RiskActionNone RiskAction = iota
	RiskActionAuditLog
	RiskActionThrottle
	RiskActionKick
)

// Policy configures anti-cheat scoring thresholds and economy anomaly limits.
type Policy struct {
	AuditThreshold    int
	ThrottleThreshold int
	KickThreshold     int
	MaxGoldPerMinute  int64
	MaxTradesPerMin   int
	SpeedTolerance    float64
	TeleportStepCm    float64
	ReplayCapacity    int
}

func (p Policy) normalized() Policy {
	if p.AuditThreshold <= 0 {
		p.AuditThreshold = DefaultAuditScoreThreshold
	}
	if p.ThrottleThreshold <= 0 {
		p.ThrottleThreshold = DefaultThrottleScoreThreshold
	}
	if p.KickThreshold <= 0 {
		p.KickThreshold = DefaultKickScoreThreshold
	}
	if p.MaxGoldPerMinute <= 0 {
		p.MaxGoldPerMinute = defaultMaxGoldPerMinute
	}
	if p.MaxTradesPerMin <= 0 {
		p.MaxTradesPerMin = defaultMaxTradesPerMin
	}
	if p.SpeedTolerance <= 1.0 {
		p.SpeedTolerance = defaultSpeedToleranceRatio
	}
	if p.TeleportStepCm <= 0 {
		p.TeleportStepCm = defaultTeleportStepCm
	}
	if p.ReplayCapacity <= 0 {
		p.ReplayCapacity = DefaultReplayBufferCapacity
	}
	return p
}

// ReplayEntry captures an immutable deterministic movement or economic event for offline replay & ban review.
type ReplayEntry struct {
	Seq       uint64        `json:"seq"`
	At        time.Time     `json:"at"`
	EventType string        `json:"eventType"` // "move" | "gold" | "trade" | "violation"
	Pos       world.Vec3    `json:"pos,omitempty"`
	SpeedCm   uint32        `json:"speedCm,omitempty"`
	GoldDelta int64         `json:"goldDelta,omitempty"`
	PeerID    int64         `json:"peerId,omitempty"`
	Violation ViolationKind `json:"violation,omitempty"`
	Score     int           `json:"score"`
}

// RiskAssessment is returned on every movement or economic inspection.
type RiskAssessment struct {
	CharID     int64
	Violation  ViolationKind
	ScoreDelta int
	TotalScore int
	Action     RiskAction
}

type econSample struct {
	at     time.Time
	amount int64
}

// CharacterDetector maintains lock-free per-character anti-cheat state and a deterministic replay ring buffer.
// Owned exclusively by its PlayerActor / AvatarActor (0 business locks).
type CharacterDetector struct {
	charID       int64
	policy       Policy
	navMesh      *world.NavMesh
	score        int
	lastDecayAt  time.Time
	hasLastMove  bool
	lastPos      world.Vec3
	lastMoveAt   time.Time
	goldWindow   []econSample
	tradeWindow  []time.Time
	seq          uint64
	replay       []ReplayEntry
	replayHead   int
	replayCount  int
}

func NewCharacterDetector(charID int64, policy Policy, navMesh *world.NavMesh) *CharacterDetector {
	p := policy.normalized()
	return &CharacterDetector{
		charID:  charID,
		policy:  p,
		navMesh: navMesh,
		replay:  make([]ReplayEntry, p.ReplayCapacity),
	}
}

func (d *CharacterDetector) appendReplay(e ReplayEntry) {
	d.seq++
	e.Seq = d.seq
	d.replay[d.replayHead] = e
	d.replayHead = (d.replayHead + 1) % len(d.replay)
	if d.replayCount < len(d.replay) {
		d.replayCount++
	}
}

// ExportReplayJSON returns the chronological deterministic replay event stream as JSON for GM/security audit.
func (d *CharacterDetector) ExportReplayJSON() ([]byte, error) {
	out := make([]ReplayEntry, 0, d.replayCount)
	start := (d.replayHead - d.replayCount + len(d.replay)) % len(d.replay)
	for i := 0; i < d.replayCount; i++ {
		out = append(out, d.replay[(start+i)%len(d.replay)])
	}
	return json.Marshal(out)
}

func (d *CharacterDetector) decayScore(now time.Time) {
	if d.score <= 0 {
		d.lastDecayAt = now
		return
	}
	if d.lastDecayAt.IsZero() {
		d.lastDecayAt = now
		return
	}
	elapsed := now.Sub(d.lastDecayAt)
	if elapsed >= scoreDecayHalfLife {
		halvings := int(elapsed / scoreDecayHalfLife)
		for i := 0; i < halvings && d.score > 0; i++ {
			d.score /= 2
		}
		d.lastDecayAt = now
	}
}

func (d *CharacterDetector) actionForScore() RiskAction {
	switch {
	case d.score >= d.policy.KickThreshold:
		return RiskActionKick
	case d.score >= d.policy.ThrottleThreshold:
		return RiskActionThrottle
	case d.score >= d.policy.AuditThreshold:
		return RiskActionAuditLog
	default:
		return RiskActionNone
	}
}

// Score returns the current decayed risk score.
func (d *CharacterDetector) Score() int { return d.score }

// InspectMove validates a player movement step against speed caps, teleport jumps, and 3D NavMesh elevation.
func (d *CharacterDetector) InspectMove(pos world.Vec3, maxSpeedCm uint32, now time.Time) RiskAssessment {
	d.decayScore(now)
	res := RiskAssessment{CharID: d.charID, TotalScore: d.score, Action: d.actionForScore()}

	d.appendReplay(ReplayEntry{
		At:        now,
		EventType: ReplayEventMove,
		Pos:       pos,
		SpeedCm:   maxSpeedCm,
		Score:     d.score,
	})

	// 1. 3D NavMesh fly/clip validation.
	if d.navMesh != nil {
		if walkable, _ := d.navMesh.ValidatePoint3D(pos, world.DefaultMaxClimbCm); !walkable {
			d.score += scoreFlyHack
			res.Violation = ViolationFlyOrClip
			res.ScoreDelta = scoreFlyHack
			res.TotalScore = d.score
			res.Action = d.actionForScore()
			d.appendReplay(ReplayEntry{At: now, EventType: ReplayEventViolation, Pos: pos, Violation: ViolationFlyOrClip, Score: d.score})
			d.hasLastMove = true
			d.lastPos = pos
			d.lastMoveAt = now
			return res
		}
	}

	// 2. Teleport & sustained speed-hack check.
	if d.hasLastMove {
		dt := now.Sub(d.lastMoveAt).Seconds()
		dist := math.Hypot(float64(pos.X-d.lastPos.X), float64(pos.Y-d.lastPos.Y))
		if dt <= 0 {
			dt = fallbackMoveDeltaSec
		}
		allowedDist := float64(maxSpeedCm) * dt * d.policy.SpeedTolerance
		if allowedDist < minAllowedStepCm {
			allowedDist = minAllowedStepCm
		}
		if dist >= d.policy.TeleportStepCm && dist > allowedDist*teleportDistMultiplier {
			d.score += scoreTeleportHack
			res.Violation = ViolationTeleport
			res.ScoreDelta = scoreTeleportHack
			res.TotalScore = d.score
			res.Action = d.actionForScore()
			d.appendReplay(ReplayEntry{At: now, EventType: ReplayEventViolation, Pos: pos, Violation: ViolationTeleport, Score: d.score})
		} else if dist > allowedDist {
			d.score += scoreSpeedHack
			res.Violation = ViolationSpeedHack
			res.ScoreDelta = scoreSpeedHack
			res.TotalScore = d.score
			res.Action = d.actionForScore()
			d.appendReplay(ReplayEntry{At: now, EventType: ReplayEventViolation, Pos: pos, Violation: ViolationSpeedHack, Score: d.score})
		}
	}

	d.hasLastMove = true
	d.lastPos = pos
	d.lastMoveAt = now
	return res
}

// InspectGoldGain tracks sliding-window currency inflows to flag botting/gold-farming anomalies.
func (d *CharacterDetector) InspectGoldGain(delta int64, now time.Time) RiskAssessment {
	d.decayScore(now)
	res := RiskAssessment{CharID: d.charID, TotalScore: d.score, Action: d.actionForScore()}
	if delta <= 0 {
		return res
	}
	cutoff := now.Add(-defaultGoldWindow)
	kept := d.goldWindow[:0]
	var sum int64
	for _, s := range d.goldWindow {
		if !s.at.Before(cutoff) {
			kept = append(kept, s)
			sum += s.amount
		}
	}
	kept = append(kept, econSample{at: now, amount: delta})
	sum += delta
	d.goldWindow = kept

	d.appendReplay(ReplayEntry{At: now, EventType: ReplayEventGold, GoldDelta: delta, Score: d.score})
	if sum > d.policy.MaxGoldPerMinute {
		d.score += scoreEconomyBurst
		res.Violation = ViolationGoldBurst
		res.ScoreDelta = scoreEconomyBurst
		res.TotalScore = d.score
		res.Action = d.actionForScore()
		d.appendReplay(ReplayEntry{At: now, EventType: ReplayEventViolation, GoldDelta: delta, Violation: ViolationGoldBurst, Score: d.score})
	}
	return res
}

// InspectTrade detects abnormally rapid trade/mail laundering loops within a 1-minute window.
func (d *CharacterDetector) InspectTrade(peerID int64, now time.Time) RiskAssessment {
	d.decayScore(now)
	res := RiskAssessment{CharID: d.charID, TotalScore: d.score, Action: d.actionForScore()}
	cutoff := now.Add(-defaultGoldWindow)
	kept := d.tradeWindow[:0]
	for _, ts := range d.tradeWindow {
		if !ts.Before(cutoff) {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now)
	d.tradeWindow = kept

	d.appendReplay(ReplayEntry{At: now, EventType: ReplayEventTrade, PeerID: peerID, Score: d.score})
	if len(d.tradeWindow) > d.policy.MaxTradesPerMin {
		d.score += scoreRapidTradeLoop
		res.Violation = ViolationRapidTradeLoop
		res.ScoreDelta = scoreRapidTradeLoop
		res.TotalScore = d.score
		res.Action = d.actionForScore()
		d.appendReplay(ReplayEntry{At: now, EventType: ReplayEventViolation, PeerID: peerID, Violation: ViolationRapidTradeLoop, Score: d.score})
	}
	return res
}
