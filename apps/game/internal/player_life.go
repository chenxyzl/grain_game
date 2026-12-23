package internal

import (
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/utils"
	"grain_game/proto/gen/ret"
	"time"
)

func (p *Player) onTick() {
	defer utils.Recover(func(e any, trace string) {
		if err, ok := e.(*ret.Error); ok {
			p.Logger().Warn("tick catch err code", "code", err.Code, "des", err.Des)
		} else {
			//todo 应该踢下线，避免错误扩大
			p.Logger().Error("tick unexpect panic", "err", e)
		}
	})
	now := time.Now()
	nowUnix := now.Unix()
	for m := range p.RangeModules() {
		m.OnTickFun(nowUnix)
	}
	// Last step of every tick: trigger incremental dirty save when saveInterval has elapsed.
	// On error, lastSaveAt is not advanced so the next tick retries automatically.
	if p.onFlush != nil && (p.saveInterval <= 0 || p.lastSaveAt.IsZero() || now.Sub(p.lastSaveAt) >= p.saveInterval) {
		if err := p.onFlush(iface.SaveDirty); err == nil {
			p.lastSaveAt = now
		}
	}
	//todo check cross day?
	//todo check cross week?
}
