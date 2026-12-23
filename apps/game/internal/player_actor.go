package internal

import (
	"context"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/game/internal/impl/bag"
	"grain_game/apps/game/internal/impl/base"
	"grain_game/apps/game/internal/impl/mail"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/utils"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"time"

	"github.com/chenxyzl/grain"
)

var _ iface.IPlayer = (*Player)(nil)

type Player struct {
	*giface.BaseEntity[iface.IPlayer, iface.IPlayerModule]
	cancelTick   context.CancelFunc
	onFlush      func(mode SaveMode) error
	saveInterval time.Duration
	lastSaveAt   time.Time
}

func NewPlayer() *Player {
	p := &Player{
		saveInterval: 5 * time.Second,
	}
	p.BaseEntity = giface.NewBaseEntity[iface.IPlayer, iface.IPlayerModule](p)
	p.RegisterModule[iface.IBase](&base.Base{})
	p.RegisterModule[iface.IBag](&bag.Bag{})
	p.RegisterModule[iface.IMails](&mail.Mails{})
	p.Handle(func(_ grain.Context, _ *pbi.Tick) {
		p.onTick()
	})
	return p
}

func (p *Player) Started() {
	//todo load db?
	//
	for m := range p.RangeModules() {
		m.OnInit()
	}
	for m := range p.RangeModules() {
		m.OnStarted()
	}
	//
	cancelTick, err := p.ScheduleRepeated(time.Second, time.Second, &pbi.Tick{})
	if err != nil {
		p.Logger().Error("schedule player tick failed", "err", err)
	} else {
		p.cancelTick = cancelTick
	}
}

func (p *Player) PreStop() {
	if p.cancelTick != nil {
		p.cancelTick()
		p.cancelTick = nil
	}
	for m := range p.RangeModules() {
		m.OnPreStop()
	}
	if p.onFlush != nil {
		_ = p.onFlush(SaveAll)
	}
}

func (p *Player) Receive(ctx grain.Context) {
	defer utils.Recover(func(e any, trace string) {
		if err, ok := e.(*ret.Error); ok {
			//todo send err code to client
			p.Logger().Warn("receive catch err code", "code", err.Code, "des", err.Des)
		} else {
			p.Logger().Error("receive unexpect panic", "err", e)
		}
	})
	if p.Dispatch(ctx) {
		return
	}
	if ctx.Sender() != nil && ctx.Sender().Kind() == common.SessionKind {
		//todo 外部rpc分发
	} else {
		//todo 内部rpc分发
	}
}
