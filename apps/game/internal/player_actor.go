package internal

import (
	"context"
	"math/rand/v2"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/game/internal/impl/achievement"
	"grain_game/apps/game/internal/impl/attr"
	"grain_game/apps/game/internal/impl/bag"
	"grain_game/apps/game/internal/impl/base"
	"grain_game/apps/game/internal/impl/equip"
	"grain_game/apps/game/internal/impl/mail"
	"grain_game/apps/game/internal/impl/mount"
	"grain_game/apps/game/internal/impl/quest"
	"grain_game/apps/game/internal/impl/wallet"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/utils"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	defaultPlayerSaveBase   = 5 * time.Second
	defaultPlayerSaveJitter = 3 * time.Second
	defaultPlayerIdleTTL    = 5 * time.Minute
)

var _ iface.IPlayer = (*Player)(nil)

type Player struct {
	*giface.BaseEntity[iface.IPlayer, iface.IPlayerModule]
	cancelTick   context.CancelFunc
	onFlush      func(mode iface.SaveMode) error
	onIdleStop   func()
	saveInterval time.Duration
	idleTimeout  time.Duration
	lastSaveAt   time.Time
	lastActiveAt time.Time
	nowFn        func() time.Time
	cache        *CharacterCache
	inited              bool
	loaded              bool
	curSceneID          string
	sessionConnGen      int64
	sessionLeaseUntil   time.Time
	sessionDisconnected bool
}

func NewPlayer() *Player {
	jitter := time.Duration(rand.Int64N(int64(defaultPlayerSaveJitter) + 1))
	now := time.Now()
	p := &Player{
		saveInterval: defaultPlayerSaveBase + jitter,
		idleTimeout:  defaultPlayerIdleTTL,
		lastActiveAt: now,
		nowFn:        time.Now,
		curSceneID:   DefaultSceneID,
	}
	p.BaseEntity = giface.NewBaseEntity[iface.IPlayer, iface.IPlayerModule](p)
	p.RegisterModule[iface.IBase](&base.Base{})
	p.RegisterModule[iface.IBag](&bag.Bag{})
	p.RegisterModule[iface.IEquip](&equip.Equip{})
	p.RegisterModule[iface.IWallet](&wallet.Wallet{})
	p.RegisterModule[iface.IQuest](&quest.Quest{})
	p.RegisterModule[iface.IMount](&mount.Mount{})
	p.RegisterModule[iface.IAchievement](&achievement.Achievement{})
	p.RegisterModule[iface.IAttr](&attr.Attr{})
	p.RegisterModule[iface.IMails](&mail.Mails{})
	p.Handle(func(_ grain.Context, _ *pbi.Tick) {
		p.onTick()
	})
	return p
}

func (p *Player) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

// TouchActive records real business activity so internal self-ticks do not keep
// offline PlayerActors alive forever.
func (p *Player) TouchActive() {
	p.lastActiveAt = p.now()
}

// RequestStop cancels the periodic tick and poisons this actor so PreStop runs SaveAll
// and memory is cleanly reclaimed.
func (p *Player) RequestStop() {
	if p.cancelTick != nil {
		p.cancelTick()
		p.cancelTick = nil
	}
	if p.onIdleStop != nil {
		p.onIdleStop()
		return
	}
	if sys := p.System(); sys != nil && p.Self() != nil {
		sys.Poison(p.Self())
	}
}

// InitModules guarantees OnInit -> OnStarted run exactly once before any module business call.
func (p *Player) InitModules() {
	if p.inited {
		return
	}
	p.inited = true
	for m := range p.RangeModules() {
		m.OnInit()
	}
	for m := range p.RangeModules() {
		m.OnStarted()
	}
}

// BindCharacter attaches the loaded CharacterCache and runs OnLoad(isNew) once across all modules.
func (p *Player) BindCharacter(cache *CharacterCache) (isNew bool) {
	p.InitModules()
	p.cache = cache
	if p.loaded || cache == nil || cache.Character() == nil {
		return false
	}
	p.loaded = true
	ch := cache.Character()
	isNew = !ch.GetStarterInit()
	for m := range p.RangeModules() {
		m.OnLoad(isNew)
	}
	if isNew {
		ch.SetStarterInit(true)
	}
	return isNew
}

func (p *Player) CharID() identity.CharacterID {
	if p.cache != nil {
		if ch := p.cache.Character(); ch != nil {
			return identity.CharacterID(ch.GetId())
		}
		return p.cache.charID
	}
	return 0
}

func (p *Player) Character() *model.Character {
	if p.cache == nil {
		return nil
	}
	return p.cache.Character()
}

func (p *Player) Save(ctx context.Context, mode iface.SaveMode) error {
	if p.cache == nil {
		return nil
	}
	return p.cache.Save(ctx, mode)
}

func (p *Player) Started() {
	p.InitModules()
	p.lastActiveAt = p.now()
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
		_ = p.onFlush(iface.SaveAll)
	}
}

func (p *Player) Receive(ctx grain.Context) {
	defer utils.Recover(func(e any, trace string) {
		if err, ok := e.(*ret.Error); ok {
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
