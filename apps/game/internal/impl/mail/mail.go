package mail

import (
	"time"

	"grain_game/apps/game/internal/iface"
)

var _ iface.IMails = (*Mails)(nil)

// Mails is the PlayerActor mail module (lock-free; relies on OnInit lifecycle guarantee).
// Persistent mail storage lives in MongoDB via MailService (supporting offline & global mail);
// this module owns per-sender player-mail rate-limit tracking inside the owning PlayerActor.
type Mails struct {
	iface.BasePlayerModule[iface.NoModel]
	sendHits []time.Time
}

func (m *Mails) OnInit() {
	m.sendHits = make([]time.Time, 0, 8)
}

func (m *Mails) CheckSendRate(now time.Time, max int, window time.Duration) bool {
	if max <= 0 || window <= 0 {
		return true
	}
	cutoff := now.Add(-window)
	kept := m.sendHits[:0]
	for _, ts := range m.sendHits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= max {
		m.sendHits = kept
		return false
	}
	m.sendHits = append(kept, now)
	return true
}
