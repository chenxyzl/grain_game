package internal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"grain_game/proto/gen/ret"
)

func TestConnRateLimiterTokenBucketSensitiveCooldownAndFloodKick(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	rl := newConnRateLimiter(RateLimitPolicy{RPS: 2, Burst: 2, MaxStrikes: 3}, now)

	// Heartbeat always bypasses token bucket.
	for range 10 {
		if ok, kick := rl.Allow(int32(ret.Rpc_Heartbeat), now); !ok || kick {
			t.Fatalf("heartbeat should never be rate-limited: ok=%v kick=%v", ok, kick)
		}
	}

	// Burst of 2 normal RPCs succeeds.
	if ok, kick := rl.Allow(int32(ret.Rpc_Move), now); !ok || kick {
		t.Fatalf("1st move should pass: ok=%v kick=%v", ok, kick)
	}
	if ok, kick := rl.Allow(int32(ret.Rpc_Move), now); !ok || kick {
		t.Fatalf("2nd move should pass: ok=%v kick=%v", ok, kick)
	}

	// Next 2 exceed burst -> 429 rejected without disconnect; 3rd strike triggers disconnect!
	if ok, kick := rl.Allow(int32(ret.Rpc_Move), now); ok || kick {
		t.Fatalf("strike 1 should reject without kick: ok=%v kick=%v", ok, kick)
	}
	if ok, kick := rl.Allow(int32(ret.Rpc_Move), now); ok || kick {
		t.Fatalf("strike 2 should reject without kick: ok=%v kick=%v", ok, kick)
	}
	if ok, kick := rl.Allow(int32(ret.Rpc_Move), now); ok || !kick {
		t.Fatalf("strike 3 should reject WITH flood kick: ok=%v kick=%v", ok, kick)
	}

	// Sensitive RPC cooldown (SendPlayerMail) blocks rapid repeat even when tokens are full.
	rl2 := newConnRateLimiter(RateLimitPolicy{RPS: 20, Burst: 20, MaxStrikes: 5}, now)
	if ok, _ := rl2.Allow(int32(ret.Rpc_SendPlayerMail), now); !ok {
		t.Fatal("first SendPlayerMail should pass")
	}
	if ok, _ := rl2.Allow(int32(ret.Rpc_SendPlayerMail), now.Add(50*time.Millisecond)); ok {
		t.Fatal("rapid SendPlayerMail within cooldown should be rate limited")
	}
	if ok, _ := rl2.Allow(int32(ret.Rpc_SendPlayerMail), now.Add(defaultSensitiveRPCCooldown)); !ok {
		t.Fatal("SendPlayerMail after cooldown should pass")
	}
}

func TestGateMaxConnectionsAndGracefulDrain(t *testing.T) {
	g := NewGateServer("/ws", "127.0.0.1", "0", GateOptions{
		MaxConnections: 2,
		DrainTimeout:   200 * time.Millisecond,
	})

	// 1. MaxConnections circuit breaker admits exactly 2 slots and rejects 3rd until released.
	if !g.acquireConnSlot() || !g.acquireConnSlot() {
		t.Fatal("expected first 2 connection slots to succeed")
	}
	if g.acquireConnSlot() {
		t.Fatal("expected 3rd connection slot rejected when at MaxConnections")
	}
	g.releaseConnSlot()
	if !g.acquireConnSlot() {
		t.Fatal("expected connection slot available after release")
	}

	// 2. Drain marks draining (/readyz -> 503), rejects new slots, and waits for in-flight RPCs to complete.
	g.inFlightRPCs.Add(1)
	go func() {
		time.Sleep(60 * time.Millisecond)
		g.inFlightRPCs.Add(-1)
	}()

	start := time.Now()
	g.Drain(context.Background())
	elapsed := time.Since(start)
	if !g.IsDraining() {
		t.Fatal("expected gate draining flag true")
	}
	if elapsed < 45*time.Millisecond {
		t.Fatalf("expected Drain to wait for in-flight RPC completion, returned too early (%v)", elapsed)
	}
	if g.acquireConnSlot() {
		t.Fatal("draining gate must reject all new connection slots")
	}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	g.handleReadyz(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected /readyz 503 during drain, got %d", rr.Code)
	}
}
