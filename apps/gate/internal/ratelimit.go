package internal

import (
	"time"

	"grain_game/proto/gen/ret"
)

const (
	defaultGateRateRPS         = 30
	defaultGateRateBurst       = 60
	defaultGateRateMaxStrikes  = 5
	defaultSensitiveRPCCooldown = 200 * time.Millisecond
	strikeDecayWindow          = 5 * time.Second
)

// sensitiveRPCCooldowns lists write-heavy or abuse-prone RPCs subject to stricter per-RPC pacing.
var sensitiveRPCCooldowns = map[int32]time.Duration{
	int32(ret.Rpc_CreateCharacter): defaultSensitiveRPCCooldown,
	int32(ret.Rpc_SendPlayerMail):  defaultSensitiveRPCCooldown,
	int32(ret.Rpc_ClaimAllMails):   defaultSensitiveRPCCooldown,
	int32(ret.Rpc_CreateGuild):     defaultSensitiveRPCCooldown,
	int32(ret.Rpc_BuyoutAuction):   defaultSensitiveRPCCooldown,
}

// RateLimitPolicy configures the per-connection lock-free token bucket and flood strike threshold.
type RateLimitPolicy struct {
	RPS        int
	Burst      int
	MaxStrikes int
}

// connRateLimiter is owned exclusively by one connection's serial read loop (zero mutexes).
type connRateLimiter struct {
	rps        float64
	burst      float64
	tokens     float64
	lastRefill time.Time
	maxStrikes int
	strikes    int
	lastStrike time.Time
	rpcLastAt  map[int32]time.Time
}

func newConnRateLimiter(policy RateLimitPolicy, now time.Time) *connRateLimiter {
	if policy.RPS <= 0 {
		return nil // disabled when explicitly configured <= 0
	}
	burst := policy.Burst
	if burst < policy.RPS {
		burst = policy.RPS
	}
	maxStrikes := policy.MaxStrikes
	if maxStrikes <= 0 {
		maxStrikes = defaultGateRateMaxStrikes
	}
	return &connRateLimiter{
		rps:        float64(policy.RPS),
		burst:      float64(burst),
		tokens:     float64(burst),
		lastRefill: now,
		maxStrikes: maxStrikes,
	}
}

// Allow evaluates both the connection token bucket and per-RPC cooldown for rpcID.
// Returns (allowed, shouldDisconnect).
func (l *connRateLimiter) Allow(rpcID int32, now time.Time) (allowed bool, shouldKick bool) {
	if l == nil {
		return true, false
	}
	if rpcID == int32(ret.Rpc_Heartbeat) {
		return true, false
	}
	if elapsed := now.Sub(l.lastRefill).Seconds(); elapsed > 0 {
		l.tokens += elapsed * l.rps
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		l.lastRefill = now
	}
	if cooldown, sensitive := sensitiveRPCCooldowns[rpcID]; sensitive {
		if l.rpcLastAt == nil {
			l.rpcLastAt = make(map[int32]time.Time)
		}
		if prev, seen := l.rpcLastAt[rpcID]; seen && now.Sub(prev) < cooldown {
			return false, l.recordStrike(now)
		}
		l.rpcLastAt[rpcID] = now
	}
	if l.tokens < 1 {
		return false, l.recordStrike(now)
	}
	l.tokens--
	if !l.lastStrike.IsZero() && now.Sub(l.lastStrike) >= strikeDecayWindow {
		l.strikes = 0
	}
	return true, false
}

func (l *connRateLimiter) recordStrike(now time.Time) bool {
	if !l.lastStrike.IsZero() && now.Sub(l.lastStrike) >= strikeDecayWindow {
		l.strikes = 0
	}
	l.lastStrike = now
	l.strikes++
	return l.strikes >= l.maxStrikes
}
