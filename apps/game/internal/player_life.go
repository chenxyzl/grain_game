package internal

import (
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/utils"
	"grain_game/proto/gen/ret"
)

const playerTickPanicEvictReason = "tick_panic_discard"

func (p *Player) onTick() {
	defer utils.Recover(func(e any, trace string) {
		if err, ok := e.(*ret.Error); ok {
			p.safeLogger().Warn("tick catch err code", "code", err.Code, "des", err.Des)
		} else {
			p.safeLogger().Error("tick unexpected panic: evicting player actor without saving dirty memory",
				"charId", p.CharID(),
				"err", e,
				"trace", trace,
			)
			p.EvictDiscardMemory(playerTickPanicEvictReason)
		}
	})
	now := p.now()
	p.CheckPeriodicResets(now, false, true)
	nowUnix := now.Unix()
	for m := range p.RangeModules() {
		m.OnTickFun(nowUnix)
	}
	p.FlushRedDots()
	// Last step of every tick: trigger incremental dirty save when saveInterval has elapsed.
	// On error, lastSaveAt is not advanced so the next tick retries automatically.
	if p.onFlush != nil && (p.saveInterval <= 0 || p.lastSaveAt.IsZero() || now.Sub(p.lastSaveAt) >= p.saveInterval) {
		if err := p.onFlush(iface.SaveDirty); err == nil {
			p.lastSaveAt = now
		}
	}
	// Self-scheduled Tick messages would otherwise reset Grain's idle timer indefinitely.
	// Reclaim idle offline PlayerActors explicitly so PreStop performs SaveAll and frees memory.
	if p.idleTimeout > 0 && !p.lastActiveAt.IsZero() && now.Sub(p.lastActiveAt) >= p.idleTimeout {
		p.RequestStop()
	}
}
