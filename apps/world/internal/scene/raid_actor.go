package scene

import (
	"context"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/errcode"
	pbi "grain_game/proto/gen/inner"
)

const raidTickInterval = 50 * time.Millisecond

// raidActor 是 World 侧无锁隔离团本实例 Actor（寻址名 "raid:<instanceID>"），
// 独占持有一套 RaidInstanceState 与隔离 combat.Engine，基于 ScheduleOnce 驱动 20Hz 多阶段 Boss AI。
type raidActor struct {
	grain.BaseActor
	worldID    string
	state      *RaidInstanceState
	cancelTick context.CancelFunc
}

// NewRaidActorForWorld creates an isolated lock-free RaidActor for the given World scope.
func NewRaidActorForWorld(worldID string) grain.Actor {
	return &raidActor{worldID: worldID}
}

func (a *raidActor) Started() error {
	return nil
}

func (a *raidActor) PreStop() {
	a.stopTick()
}

func (a *raidActor) stopTick() {
	if a.cancelTick != nil {
		a.cancelTick()
		a.cancelTick = nil
	}
}

func (a *raidActor) shouldTick() bool {
	return a.state != nil && !a.state.cleared && a.state.MemberCount() > 0
}

func (a *raidActor) ensureTicking() {
	if !a.shouldTick() {
		a.stopTick()
		return
	}
	if a.cancelTick != nil {
		return
	}
	if cancel, err := a.ScheduleOnce(raidTickInterval, &pbi.RaidTick{}); err == nil {
		a.cancelTick = cancel
	}
}

func (a *raidActor) notifyBossCleared(charIDs []uint64) {
	sys := a.System()
	if sys == nil || a.state == nil {
		return
	}
	for _, cid := range charIDs {
		pRef, err := sys.ClusterRef(common.PlayerKind, common.FormalCharActorName(int64(cid)))
		if err != nil {
			continue
		}
		pRef.Tell(&pbi.CombatPlayerEvent{
			Kind:       pbi.CombatPlayerEvent_RAID_BOSS_CLEARED,
			CharId:     cid,
			RaidId:     a.state.Template.ID,
			InstanceId: a.state.InstanceID,
		})
	}
}

func raidErrReply(err error) *pbi.RaidOpReply {
	if be, ok := errcode.As(err); ok {
		return &pbi.RaidOpReply{Ok: false, Code: be.Code, Msg: be.Error()}
	}
	return &pbi.RaidOpReply{Ok: false, Code: codeBadRequest, Msg: err.Error()}
}

func (a *raidActor) Receive(ctx grain.Context) {
	now := time.Now().UTC()
	switch msg := ctx.Message().(type) {
	case *pbi.RaidTick:
		a.cancelTick = nil
		if a.state != nil {
			out := a.state.Tick(now)
			if out.NewlyCleared && len(out.ClearedMembers) > 0 {
				a.notifyBossCleared(out.ClearedMembers)
			}
		}
		// 仅在实例仍活跃（未通关且有在线成员）时续订下一拍，
		// 无人或通关后立即停拍，让 grain.WithIdleTimeout 正常回收空闲团本 Actor。
		a.ensureTicking()

	case *pbi.RaidCreateReq:
		st, err := NewRaidInstanceState(msg.InstanceId, msg.RaidId, now)
		if err != nil {
			ctx.Reply(raidErrReply(err))
			return
		}
		if err := st.JoinMember(msg.LeaderCharId, msg.MaxHp, msg.Attack, msg.Defense, now); err != nil {
			ctx.Reply(raidErrReply(err))
			return
		}
		a.state = st
		a.ensureTicking()
		ctx.Reply(&pbi.RaidOpReply{Ok: true, Instance: a.state.SnapshotProto(now)})

	case *pbi.RaidJoinReq:
		if a.state == nil {
			if msg.RaidId == "" {
				ctx.Reply(raidErrReply(errcode.ErrRaidInstanceNotFound))
				return
			}
			st, err := NewRaidInstanceState(msg.InstanceId, msg.RaidId, now)
			if err != nil {
				ctx.Reply(raidErrReply(err))
				return
			}
			a.state = st
		}
		if err := a.state.JoinMember(msg.CharId, msg.MaxHp, msg.Attack, msg.Defense, now); err != nil {
			ctx.Reply(raidErrReply(err))
			return
		}
		a.ensureTicking()
		ctx.Reply(&pbi.RaidOpReply{Ok: true, Instance: a.state.SnapshotProto(now)})

	case *pbi.RaidLeaveReq:
		if a.state != nil {
			a.state.LeaveMember(msg.CharId)
		}
		if !a.shouldTick() {
			a.stopTick()
		}
		ctx.Reply(&pbi.RaidOpReply{Ok: true})

	case *pbi.RaidStateReq:
		if a.state == nil {
			ctx.Reply(raidErrReply(errcode.ErrRaidInstanceNotFound))
			return
		}
		ctx.Reply(&pbi.RaidOpReply{Ok: true, Instance: a.state.SnapshotProto(now)})

	case *pbi.RaidInteractMechanismReq:
		if a.state == nil {
			ctx.Reply(raidErrReply(errcode.ErrRaidInstanceNotFound))
			return
		}
		out, err := a.state.InteractMechanism(msg.CharId, msg.MechanismId, now)
		if err != nil {
			ctx.Reply(raidErrReply(err))
			return
		}
		ctx.Reply(&pbi.RaidOpReply{
			Ok:               true,
			Instance:         a.state.SnapshotProto(now),
			Healed:           out.Healed,
			BossShieldBroken: out.BossShieldBroken,
			BossPoiseDamaged: out.BossPoiseDamaged,
		})
	}
}
