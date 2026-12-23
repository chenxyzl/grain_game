package iface

import (
	"time"
)

// IMails is the PlayerActor mail module interface (lock-free, owns per-sender rate window).
type IMails interface {
	IPlayerModule
	CheckSendRate(now time.Time, max int, window time.Duration) bool
}
