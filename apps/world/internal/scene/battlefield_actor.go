package scene

import (
	"context"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

const battlefieldTickInterval = 50 * time.Millisecond

// battlefieldActor 是 World 侧无锁帮会战/阵营据点攻防战实例 Actor（寻址名 "bf:<battleID>"），
// 独占持有一套 BattlefieldState 与隔离 combat.Engine；仅在活跃参战期按 20Hz ScheduleOnce 驱动，
// 空闲或结算后立即停拍以支持 grain.WithIdleTimeout 自动回收。
type battlefieldActor struct {
	grain.BaseActor
	worldID    string
	state      *BattlefieldState
	cancelTick context.CancelFunc
}

// NewBattlefieldActorForWorld creates an isolated lock-free BattlefieldActor for the given World scope.
func NewBattlefieldActorForWorld(worldID string) grain.Actor {
	return &battlefieldActor{worldID: worldID}
}

func (a *battlefieldActor) Started() error {
	return nil
}

func (a *battlefieldActor) PreStop() {
	a.stopTick()
}

func (a *battlefieldActor) stopTick() {
	if a.cancelTick != nil {
		a.cancelTick()
		a.cancelTick = nil
	}
}

func (a *battlefieldActor) shouldTick() bool {
	return a.state != nil && !a.state.Finished() && a.state.MemberCount() > 0
}

func (a *battlefieldActor) ensureTicking() {
	if !a.shouldTick() {
		a.stopTick()
		return
	}
	if a.cancelTick != nil {
		return
	}
	if cancel, err := a.ScheduleOnce(battlefieldTickInterval, &pbi.BattlefieldTick{}); err == nil {
		a.cancelTick = cancel
	}
}

func (a *battlefieldActor) notifySettled(entries []BattlefieldSettlementEntry) {
	sys := a.System()
	if sys == nil || a.state == nil {
		return
	}
	for _, s := range entries {
		pRef, err := sys.ClusterRef(common.PlayerKind, common.FormalCharActorName(int64(s.CharID)))
		if err != nil {
			continue
		}
		pRef.Tell(&pbi.CombatPlayerEvent{
			Kind:             pbi.CombatPlayerEvent_BATTLEFIELD_SETTLED,
			CharId:           s.CharID,
			BattleId:         a.state.BattleID,
			Won:              s.Won,
			RewardGold:       s.RewardGold,
			SeasonScoreDelta: s.SeasonScoreDelta,
			GuildHonor:       s.GuildHonor,
		})
	}
}

func bfErrReply(err error) *pbi.BattlefieldOpReply {
	if be, ok := errcode.As(err); ok {
		return &pbi.BattlefieldOpReply{Ok: false, Code: be.Code, Msg: be.Error()}
	}
	return &pbi.BattlefieldOpReply{Ok: false, Code: codeBadRequest, Msg: err.Error()}
}

func (a *battlefieldActor) Receive(ctx grain.Context) {
	now := time.Now().UTC()
	switch msg := ctx.Message().(type) {
	case *pbi.BattlefieldTick:
		a.cancelTick = nil
		if a.state != nil {
			out := a.state.Tick(now)
			if out.NewlySettled && len(out.Settlements) > 0 {
				a.notifySettled(out.Settlements)
			}
		}
		a.ensureTicking()

	case *pbi.BattlefieldJoinReq:
		if a.state == nil {
			st, err := NewBattlefieldState(msg.BattleId, msg.ModeId, now)
			if err != nil {
				ctx.Reply(bfErrReply(err))
				return
			}
			a.state = st
		}
		spawn, err := a.state.JoinFighter(msg.CharId, msg.Faction, msg.GuildId, msg.MaxHp, msg.Attack, msg.Defense, now)
		if err != nil {
			ctx.Reply(bfErrReply(err))
			return
		}
		a.ensureTicking()
		ctx.Reply(&pbi.BattlefieldOpReply{
			Ok:    true,
			State: a.state.SnapshotProto(now),
			X:     spawn.X,
			Y:     spawn.Y,
		})

	case *pbi.BattlefieldLeaveReq:
		if a.state != nil {
			a.state.LeaveFighter(msg.CharId)
		}
		if !a.shouldTick() {
			a.stopTick()
		}
		ctx.Reply(&pbi.BattlefieldOpReply{Ok: true})

	case *pbi.BattlefieldStateReq:
		if a.state == nil {
			ctx.Reply(bfErrReply(errcode.ErrBattlefieldNotFound))
			return
		}
		ctx.Reply(&pbi.BattlefieldOpReply{Ok: true, State: a.state.SnapshotProto(now)})

	case *pbi.BattlefieldMoveReq:
		if a.state == nil {
			ctx.Reply(bfErrReply(errcode.ErrBattlefieldNotFound))
			return
		}
		res, err := a.state.MoveUnit(msg.CharId, worldPoint(msg.TargetX, msg.TargetY), msg.UsePhaseStep, now)
		if err != nil {
			ctx.Reply(bfErrReply(err))
			return
		}
		ctx.Reply(&pbi.BattlefieldOpReply{
			Ok:            true,
			State:         a.state.SnapshotProto(now),
			Moved:         res.Moved,
			PhasedThrough: res.PhasedThrough,
			X:             res.Pos.X,
			Y:             res.Pos.Y,
		})
	}
}

func worldPoint(x, y int32) world.Point {
	return world.Point{X: x, Y: y}
}
