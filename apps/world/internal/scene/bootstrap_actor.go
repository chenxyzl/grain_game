package scene

import (
	"context"
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

const (
	meshRegisterMaxAttempts    = 20
	meshRegisterRetryDelay     = 500 * time.Millisecond
	meshRegisterAskTimeout     = 3 * time.Second
	patrolRefreshTickInterval  = 2 * time.Second
)

// WorldBootstrapOptions configures the node-local lock-free WorldBootstrapActor.
type WorldBootstrapOptions struct {
	WorldID     string
	MeshSlot    string
	PatrolCount int
	Logger      *slog.Logger
}

// WorldBootstrapActor 收口 World 进程启动后的网格槽位注册重试与巡逻 NPC 周期保活，
// 全程基于 Actor ScheduleOnce 定时器驱动，彻底消除 cmd/main.go 中的裸 goroutine 与 time.NewTicker。
type WorldBootstrapActor struct {
	grain.BaseActor
	opts          WorldBootstrapOptions
	meshAttempts  int
	meshDone      bool
	cancelMesh    context.CancelFunc
	cancelPatrol  context.CancelFunc
}

// NewWorldBootstrapActor creates a node-local WorldBootstrapActor.
func NewWorldBootstrapActor(opts WorldBootstrapOptions) grain.Actor {
	return &WorldBootstrapActor{opts: opts}
}

func (a *WorldBootstrapActor) Started() error {
	if a.opts.MeshSlot != "" {
		a.scheduleMeshRetry(0)
	}
	if a.opts.PatrolCount > 0 {
		a.schedulePatrolRefresh(patrolRefreshTickInterval)
	}
	return nil
}

func (a *WorldBootstrapActor) PreStop() {
	if a.cancelMesh != nil {
		a.cancelMesh()
		a.cancelMesh = nil
	}
	if a.cancelPatrol != nil {
		a.cancelPatrol()
		a.cancelPatrol = nil
	}
}

func (a *WorldBootstrapActor) scheduleMeshRetry(delay time.Duration) {
	if a.cancelMesh != nil {
		a.cancelMesh()
		a.cancelMesh = nil
	}
	if delay <= 0 {
		if a.Self() != nil {
			a.Self().Tell(&pbi.WorldBootstrapMeshTick{})
		}
		return
	}
	if cancel, err := a.ScheduleOnce(delay, &pbi.WorldBootstrapMeshTick{}); err == nil {
		a.cancelMesh = cancel
	}
}

func (a *WorldBootstrapActor) schedulePatrolRefresh(delay time.Duration) {
	if a.cancelPatrol != nil {
		a.cancelPatrol()
		a.cancelPatrol = nil
	}
	if cancel, err := a.ScheduleOnce(delay, &pbi.WorldBootstrapPatrolTick{}); err == nil {
		a.cancelPatrol = cancel
	}
}

func (a *WorldBootstrapActor) Receive(ctx grain.Context) {
	switch ctx.Message().(type) {
	case *pbi.WorldBootstrapMeshTick:
		a.cancelMesh = nil
		a.tryRegisterMeshSlot()
	case *pbi.WorldBootstrapPatrolTick:
		a.cancelPatrol = nil
		if a.opts.PatrolCount > 0 && a.System() != nil {
			if err := StartPatrolsForWorld(a.System(), a.opts.WorldID, a.opts.PatrolCount); err != nil && a.opts.Logger != nil {
				a.opts.Logger.Warn("patrol refresh failed", "err", err)
			}
			a.schedulePatrolRefresh(patrolRefreshTickInterval)
		}
	}
}

func (a *WorldBootstrapActor) tryRegisterMeshSlot() {
	if a.meshDone || a.opts.MeshSlot == "" || a.System() == nil {
		return
	}
	a.meshAttempts++
	sys := a.System()
	if ctrlRef, err := sys.ClusterRef(common.MeshControllerKind, common.MeshControllerSingletonName); err == nil {
		regCtx, cancel := context.WithTimeout(context.Background(), meshRegisterAskTimeout)
		rep, askErr := grain.Ask[*pbi.MeshRegisterSlotReply](regCtx, ctrlRef, &pbi.MeshRegisterSlotReq{
			WorldId: a.opts.WorldID,
			SlotId:  a.opts.MeshSlot,
			NodeId:  sys.NodeID(),
		})
		cancel()
		if askErr == nil && rep != nil && rep.Ok && rep.Topology != nil {
			a.meshDone = true
			world.PublishMeshTopology(world.MeshTopologyFromProto(rep.Topology))
			if a.opts.Logger != nil {
				a.opts.Logger.Warn("registered world mesh slot", "worldId", a.opts.WorldID, "meshSlot", a.opts.MeshSlot, "topologyEpoch", rep.Topology.TopologyEpoch)
			}
			return
		}
		if a.meshAttempts >= meshRegisterMaxAttempts {
			if a.opts.Logger != nil {
				a.opts.Logger.Error("world mesh slot registration exhausted retries", "worldId", a.opts.WorldID, "meshSlot", a.opts.MeshSlot, "err", askErr)
			}
			return
		}
	} else if a.meshAttempts >= meshRegisterMaxAttempts {
		if a.opts.Logger != nil {
			a.opts.Logger.Error("world mesh controller ref unavailable", "worldId", a.opts.WorldID, "meshSlot", a.opts.MeshSlot, "err", err)
		}
		return
	}
	a.scheduleMeshRetry(meshRegisterRetryDelay)
}
