package internal

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/game/internal/impl/achievement"
	"grain_game/apps/game/internal/impl/attr"
	"grain_game/apps/game/internal/impl/bag"
	"grain_game/apps/game/internal/impl/base"
	"grain_game/apps/game/internal/impl/battlefield"
	"grain_game/apps/game/internal/impl/equip"
	"grain_game/apps/game/internal/impl/forge"
	"grain_game/apps/game/internal/impl/mail"
	"grain_game/apps/game/internal/impl/mount"
	"grain_game/apps/game/internal/impl/quest"
	"grain_game/apps/game/internal/impl/raid"
	"grain_game/apps/game/internal/impl/reddot"
	"grain_game/apps/game/internal/impl/sect"
	"grain_game/apps/game/internal/impl/skill"
	"grain_game/apps/game/internal/impl/wallet"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	defaultPlayerSaveBase    = 5 * time.Second  // 定时增量存盘基础间隔
	defaultPlayerSaveJitter  = 3 * time.Second  // 存盘间隔随机抖动上限，避免大并发玩家同时刷盘打爆 MongoDB
	defaultPlayerIdleTTL     = 5 * time.Minute  // 离线空闲超时，超过后主动 Poison 停止并触发 SaveAll 释放内存
	defaultEphemeralAdminTTL = 10 * time.Second // 离线管理操作临时激活后的快速回收超时
)

var _ iface.IPlayer = (*Player)(nil)

// Player 是单角色独占的业务根实体（PlayerActor），采用 BaseEntity + 9 个无锁 IPlayerModule 插件化架构：
// 所有模块统一嵌入 BasePlayerModule[M]（持久化模块自动绑定归属 gsgen 子模型，纯内存模块传 iface.NoModel），
// Tick 末尾节流增量落盘（SaveDirty），高价值资产立即落盘，下线/PreStop 触发全量兜底（SaveAll）。
type Player struct {
	*giface.BaseEntity[iface.IPlayer, iface.IPlayerModule]
	clientRPC           *rpcx.Dispatcher[*iface.ClientCall]
	cancelTick          context.CancelFunc
	onFlush             func(mode iface.SaveMode) error
	onIdleStop          func()
	onPanicKick         func(accountID identity.AccountID, reason string)
	onPushRedDot        func(notify *ret.RedDotNotify)
	saveInterval        time.Duration
	idleTimeout         time.Duration
	ephemeralIdleTTL    time.Duration
	lastSaveAt          time.Time
	lastActiveAt        time.Time
	clock               *gameclock.Clock
	nowFn               func() time.Time
	cache               *CharacterCache
	started             bool
	inited              bool
	loaded              bool
	curSceneID          string
	sessionConnGen      int64
	sessionLeaseUntil   time.Time
	sessionDisconnected bool
	ephemeralAdmin      bool
	discardOnStop       bool
}

func NewPlayer() *Player {
	jitter := time.Duration(rand.Int64N(int64(defaultPlayerSaveJitter) + 1))
	now := gameclock.Now()
	p := &Player{
		clientRPC:        rpcx.NewDispatcher[*iface.ClientCall](),
		saveInterval:     defaultPlayerSaveBase + jitter,
		idleTimeout:      defaultPlayerIdleTTL,
		ephemeralIdleTTL: defaultEphemeralAdminTTL,
		lastActiveAt:     now,
		curSceneID:       DefaultSceneID,
	}
	p.BaseEntity = giface.NewBaseEntity[iface.IPlayer, iface.IPlayerModule](p)
	p.EventBus().SetHooks(
		func(eventName string, recovered any, trace string) {
			p.safeLogger().Error("player domain event listener panic", "charId", p.CharID(), "event", eventName, "err", recovered, "trace", trace)
		},
		func(eventName string, depth int, maxDepth int) {
			p.safeLogger().Warn("player domain event dropped: max recursion depth exceeded", "charId", p.CharID(), "event", eventName, "depth", depth, "maxDepth", maxDepth)
		},
	)
	p.RegisterModule[iface.IBase](&base.Base{})
	p.RegisterModule[iface.IBag](&bag.Bag{})
	p.RegisterModule[iface.IEquip](&equip.Equip{})
	p.RegisterModule[iface.IWallet](&wallet.Wallet{})
	p.RegisterModule[iface.IQuest](&quest.Quest{})
	p.RegisterModule[iface.IMount](&mount.Mount{})
	p.RegisterModule[iface.IAchievement](&achievement.Achievement{})
	p.RegisterModule[iface.ISkill](&skill.Skill{})
	p.RegisterModule[iface.ISect](&sect.Sect{})
	p.RegisterModule[iface.IRaid](&raid.Raid{})
	p.RegisterModule[iface.IForge](&forge.Forge{})
	p.RegisterModule[iface.IBattlefield](&battlefield.Battlefield{})
	p.RegisterModule[iface.IAttr](&attr.Attr{})
	p.RegisterModule[iface.IMails](&mail.Mails{})
	p.RegisterModule[iface.IRedDot](&reddot.RedDot{})
	p.Handle(func(_ grain.Context, _ *pbi.Tick) {
		p.onTick()
	})
	return p
}

// RegisterModule 注册玩家模块并在启动/构造期立即校验 BasePlayerModule[M] 的子模型绑定（Fail-Fast），
// 同时通过零反射 rpcx.BindAuto 自动发现并绑定模块实现的 *ServiceServer 接口（零手动逐条注册）。
func (p *Player) RegisterModule[T giface.IModule[iface.IPlayer]](module T) {
	if binder, ok := any(module).(iface.IDataModuleBinder); ok {
		binder.ValidateDataBinding()
	}
	p.BaseEntity.RegisterModule[T](module)
	rpcx.BindAuto(p.clientRPC, module)
}

func (p *Player) gameClock() *gameclock.Clock {
	if p != nil && p.clock != nil {
		return p.clock
	}
	return gameclock.Default()
}

// SetClock overrides the logical clock used by this Player (primarily for deterministic cross-day/week tests).
func (p *Player) SetClock(c *gameclock.Clock) {
	p.clock = c
}

func (p *Player) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return p.gameClock().Now()
}

// CheckPeriodicResets checks persisted daily/weekly watermarks against the current logical clock.
//   - If the character crossed one or more logic days/weeks (online or offline), it advances watermarks
//     once to the current period, notifies IDailyResettable/IWeeklyResettable modules, and emits
//     EventDailyReset / EventWeeklyReset on the intra-player EventBus.
//   - When seedIfZero is true (real login / online tick), legacy zero watermarks are initialized without
//     firing spurious resets; when false (read-only BindCharacter), zero watermarks stay clean.
func (p *Player) CheckPeriodicResets(now time.Time, seedOnly bool, seedIfZero bool) iface.ResetTransition {
	if p == nil || !p.loaded || p.Character() == nil {
		return iface.ResetTransition{}
	}
	clk := p.gameClock()
	curDay := clk.LogicDayKey(now)
	curWeek := clk.LogicWeekKey(now)
	baseMod := giface.GetMust[iface.IBase](p)
	tr := baseMod.AdvanceResetWatermarks(curDay, curWeek, seedOnly, seedIfZero)
	if tr.DailyReset {
		for m := range p.RangeModules() {
			if r, ok := m.(iface.IDailyResettable); ok {
				r.OnDailyReset(tr.PrevDay, tr.CurDay, now)
			}
		}
		giface.Emit(p, iface.EventDailyReset{
			CharID:  p.CharID(),
			PrevDay: tr.PrevDay,
			CurDay:  tr.CurDay,
			At:      now,
		})
	}
	if tr.WeeklyReset {
		for m := range p.RangeModules() {
			if r, ok := m.(iface.IWeeklyResettable); ok {
				r.OnWeeklyReset(tr.PrevWeek, tr.CurWeek, now)
			}
		}
		giface.Emit(p, iface.EventWeeklyReset{
			CharID:   p.CharID(),
			PrevWeek: tr.PrevWeek,
			CurWeek:  tr.CurWeek,
			At:       now,
		})
	}
	return tr
}

// TouchActive 仅在收到真实玩家业务消息时刷新活跃时间，避免 1s 内部 Tick 阻止离线 PlayerActor 空闲回收。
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
	if p.started {
		if sys := p.System(); sys != nil && p.Self() != nil {
			sys.Poison(p.Self())
		}
	}
}

func (p *Player) safeLogger() *slog.Logger {
	if p != nil && p.started {
		if l := p.Logger(); l != nil {
			return l
		}
	}
	return slog.Default()
}

// InitModules guarantees OnInit -> OnStarted run exactly once before any module business call,
// then freezes the EventBus so business handlers cannot leak dynamic listeners at runtime.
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
	p.EventBus().Freeze()
}

// BindCharacter attaches the loaded CharacterCache, auto-binds every BasePlayerModule[M]
// to its dedicated sub-model on *model.Character, and runs OnLoad(isNew) once across all modules.
func (p *Player) BindCharacter(cache *CharacterCache) (isNew bool) {
	p.InitModules()
	p.cache = cache
	if cache == nil || cache.Character() == nil {
		return false
	}
	ch := cache.Character()
	// Always refresh module sub-model pointers on BindCharacter.
	// If ch was clean before auto-creating absent sub-model shells/containers, clear the
	// structural dirty bits while preserving gsgen parentLink so read-only loads cause zero DB writes.
	wasDirty := ch.IsDirty()
	for m := range p.RangeModules() {
		if binder, ok := m.(iface.IDataModuleBinder); ok {
			binder.BindData(ch)
		}
	}
	if !wasDirty {
		ch.CleanDirty()
	}
	if p.loaded {
		return false
	}
	p.loaded = true
	isNew = !ch.GetStarterInit()
	for m := range p.RangeModules() {
		m.OnLoad(isNew)
	}
	if isNew {
		ch.SetStarterInit(true)
		p.CheckPeriodicResets(p.now(), true, true)
	} else {
		p.CheckPeriodicResets(p.now(), false, false)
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

func (p *Player) AccountID() identity.AccountID {
	if p.cache != nil {
		if ch := p.cache.Character(); ch != nil {
			return identity.AccountID(ch.GetOwner())
		}
		return p.cache.owner
	}
	return 0
}

func (p *Player) ServerID() string {
	if ch := p.Character(); ch != nil {
		if sid := strings.TrimSpace(ch.GetServerId()); sid != "" {
			return sid
		}
	}
	if cfg := config.Get(); cfg != nil {
		if app := strings.TrimSpace(cfg.GetApp()); app != "" {
			return app
		}
	}
	return ""
}

func (p *Player) CreatedAt() time.Time {
	if ch := p.Character(); ch != nil {
		if ts := ch.GetCreatedAt(); ts > 0 {
			return time.Unix(ts, 0).UTC()
		}
	}
	return time.Time{}
}

func (p *Player) MarkDeleted(now time.Time) bool {
	ch := p.Character()
	if ch == nil || ch.GetDeleted() {
		return false
	}
	ch.SetDeleted(true)
	ch.SetDeletedAt(now.UTC().Unix())
	return true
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

func (p *Player) ClientDispatcher() *rpcx.Dispatcher[*iface.ClientCall] {
	return p.clientRPC
}

// DispatchClientRPC dispatches an authenticated external client ReqPack through the player's
// auto-bound rpcx.Dispatcher (ensuring module OnInit/OnStarted lifecycle hooks have run).
func (p *Player) DispatchClientRPC(ctx context.Context, call *iface.ClientCall, req *ret.ReqPack) *ret.ReplyPack {
	p.InitModules()
	return p.clientRPC.Dispatch(ctx, call, req)
}

func (p *Player) Started() error {
	p.started = true
	p.InitModules()
	p.lastActiveAt = p.now()
	cancelTick, err := p.ScheduleRepeated(time.Second, time.Second, &pbi.Tick{})
	if err != nil {
		p.Logger().Error("schedule player tick failed", "err", err)
	} else {
		p.cancelTick = cancelTick
	}
	return nil
}

// MarkEphemeralAdmin marks an offline PlayerActor loaded for GM maintenance so it reclaims
// after a short ephemeralIdleTTL instead of idling for the full 5-minute online window.
func (p *Player) MarkEphemeralAdmin() {
	p.ephemeralAdmin = true
	if p.ephemeralIdleTTL > 0 {
		p.idleTimeout = p.ephemeralIdleTTL
	}
}

// ClearEphemeralAdmin restores the standard online idle TTL when a real player logs in.
func (p *Player) ClearEphemeralAdmin() {
	p.ephemeralAdmin = false
	p.idleTimeout = defaultPlayerIdleTTL
}

// IsOnlineSession reports whether this PlayerActor currently backs an active player session.
func (p *Player) IsOnlineSession() bool {
	if p.sessionConnGen <= 0 || p.sessionDisconnected {
		return false
	}
	if !p.sessionLeaseUntil.IsZero() && !p.now().UTC().Before(p.sessionLeaseUntil) {
		return false
	}
	return true
}

// FlushRedDots coalesces dirty red-dot badge changes and pushes a single RedDotNotify
// when the player has an active online session.
func (p *Player) FlushRedDots() {
	if p == nil || !p.loaded || p.onPushRedDot == nil || !p.IsOnlineSession() {
		return
	}
	rd, ok := giface.Get[iface.IRedDot](p)
	if !ok {
		return
	}
	if notify := rd.FlushDirty(); notify != nil {
		p.onPushRedDot(notify)
	}
}

// EvictDiscardMemory marks this PlayerActor to skip PreStop SaveAll, kicks the active session
// offline, and stops the actor so potentially corrupted in-memory state can never overwrite MongoDB.
func (p *Player) EvictDiscardMemory(reason string) {
	if p == nil {
		return
	}
	p.discardOnStop = true
	p.safeLogger().Error("player actor evicting with memory discard (skipping SaveAll)",
		"charId", p.CharID(),
		"accountId", p.AccountID(),
		"reason", reason,
	)
	if accID := p.AccountID(); accID > 0 && p.onPanicKick != nil {
		p.onPanicKick(accID, reason)
	}
	p.RequestStop()
}

func (p *Player) PreStop() {
	if p.cancelTick != nil {
		p.cancelTick()
		p.cancelTick = nil
	}
	for m := range p.RangeModules() {
		m.OnPreStop()
	}
	if p.discardOnStop {
		p.safeLogger().Warn("player PreStop skipped SaveAll due to discardOnStop", "charId", p.CharID())
		return
	}
	if p.onFlush != nil {
		// Ephemeral admin-loaded offline actors already flushed their mutations via SaveDirty;
		// skip a redundant full ReplaceOne if the document is clean.
		if p.ephemeralAdmin {
			if ch := p.Character(); ch != nil && !ch.IsDirty() {
				return
			}
		}
		_ = p.onFlush(iface.SaveAll)
	}
}
