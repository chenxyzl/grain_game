package scene

import (
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/world"
	"grain_game/proto/gen/ret"
	"time"

	"github.com/chenxyzl/grain"
	pbi "grain_game/proto/gen/inner"
)

const framePeriod = 50 * time.Millisecond

func frameNumber(t time.Time) uint64 { return uint64(t.UnixNano() / int64(framePeriod)) }
func frameTime(n uint64) time.Time   { return time.Unix(0, int64(n)*int64(framePeriod)) }

type stepOwner struct {
	hasOwner bool
	cellID   string
	rx, ry   int32
}

// Align active inputs to the next world frame without keeping idle regions awake.
func (a *regionActor) enqueue(ctx grain.Context, now time.Time) {
	if len(a.waiting) == 0 {
		a.frame = frameNumber(now) + 1
		if _, err := a.ScheduleOnce(frameTime(a.frame).Sub(now), &pbi.FrameTick{}); err != nil {
			ctx.ReplyError(err)
			return
		}
	}
	a.waiting = append(a.waiting, ctx)
}
func (a *regionActor) flush(now time.Time) {
	defer func() { metrics.Frame.Observe(time.Since(now).Seconds()) }()
	n := max(a.frame, frameNumber(now))
	for _, ctx := range a.waiting {
		v := &pbi.RegionView{Ok: true, Frame: n}
		if reply, owner := a.localStepWithOwner(ctx.Message().(*pbi.RegionOp).Input, n, now); reply != nil {
			if reply.RegionNode == 0 && a.System() != nil {
				reply.RegionNode = a.System().NodeID()
			}
			v.Result = reply
			if owner.hasOwner {
				v.HasOwner = true
				v.OwnerCellId = owner.cellID
				v.OwnerRx = owner.rx
				v.OwnerRy = owner.ry
			}
		}
		ctx.Reply(v)
	}
	a.waiting = nil
}

// localStep executes a single interior (or lock-free E01 ghost/hysteresis boundary) movement step.
func (a *regionActor) localStep(input *pbi.SceneMove, n uint64, now time.Time) *ret.Move_Reply {
	rep, _ := a.localStepWithOwner(input, n, now)
	return rep
}

// localStepWithOwner serializes moves inside the owning Region mailbox without distributed locks.
// When E01 lockFreeCrossing is enabled:
//   - Remote read-only Ghosts in a.index provide border collision & visibility without multi-region LOCK;
//   - Crossings within +hysteresisCm stay owned locally (eliminating boundary ping-pong);
//   - Crossings past +hysteresisCm execute a single-hop lock-free GhostHandoverReq and downgrade local state to Ghost.
func (a *regionActor) localStepWithOwner(input *pbi.SceneMove, n uint64, now time.Time) (*ret.Move_Reply, stepOwner) {
	if !valid(input) || a.token != "" && now.Before(a.until) {
		return nil, stepOwner{}
	}
	id := world.ID{Number: input.Uid, NPC: input.Npc}
	b := a.bodies[id]
	if b == nil || now.Sub(time.Unix(0, b.Updated)) >= lease {
		return nil, stepOwner{}
	}
	if !a.policy.lockFreeCrossing {
		const margin = 3800
		if a.meshCellID != "" && a.boundsMaxX > a.boundsMinX && a.boundsMaxY > a.boundsMinY {
			if b.X-margin < a.boundsMinX || b.X+margin >= a.boundsMaxX || b.Y-margin < a.boundsMinY || b.Y+margin >= a.boundsMaxY {
				return nil, stepOwner{}
			}
		} else {
			lo := point{X: b.X - margin, Y: b.Y - margin}
			hi := point{X: b.X + margin, Y: b.Y + margin}
			if lo.Region() != hi.Region() {
				return nil, stepOwner{}
			}
		}
	}
	s := a.spatial(now)
	tick := frameTime(n)
	if tick.Before(time.Unix(0, b.Updated)) {
		tick = time.Unix(0, b.Updated)
	}
	reply, err := s.advance(input, tick)
	if err != nil {
		return nil, stepOwner{}
	}
	p := s.players[id]
	nextEpoch := p.Epoch
	if a.policy.lockFreeCrossing {
		// Under E01 hysteresis crossing, Epoch only advances on committed authority handover.
		nextEpoch = b.Epoch
		p.Epoch = b.Epoch
		reply.Epoch = b.Epoch
	}
	body := &pbi.SpatialBody{
		Uid: b.Uid, Npc: b.Npc, X: p.Position.X, Y: p.Position.Y,
		Epoch: nextEpoch, Revision: p.revision, Speed: p.speed, Credit: p.credit, Updated: p.last.UnixNano(),
		WeaponModel: p.weaponModel, Faction: p.faction, Hp: p.hp, MaxHp: p.maxHP, MountId: p.mountID,
		Z: p.z, Yaw: p.yaw, ActionMask: p.actionMask, DefenseMask: p.defenseMask,
		Poise: p.poise, MaxPoise: p.maxPoise, Stamina: p.stamina, MaxStamina: p.maxStamina,
	}
	a.log.record(b, body)
	a.bodies[id] = body
	a.updateZones(s, point{X: b.X, Y: b.Y}, p.Position)

	owner := stepOwner{hasOwner: true, cellID: a.meshCellID, rx: a.feed.key.X, ry: a.feed.key.Y}
	if !a.policy.lockFreeCrossing {
		return reply, owner
	}

	nextPos := point{X: body.X, Y: body.Y}
	if a.exceedsHysteresis(nextPos) && a.safeSystem() != nil {
		if hoRep, ok := a.executeLockFreeHandover(b, body, now); ok {
			reply.Epoch = b.Epoch + 1
			reply.RegionNode = hoRep.TargetNode
			return reply, stepOwner{
				hasOwner: true,
				cellID:   hoRep.TargetCellId,
				rx:       hoRep.TargetRx,
				ry:       hoRep.TargetRy,
			}
		} else {
			// Roll back failed/denied handover cleanly onto previous authoritative snapshot.
			s.put(b)
			a.log.record(body, b)
			a.bodies[id] = b
			a.updateZones(s, nextPos, point{X: b.X, Y: b.Y})
			reply.Blocked = true
			if hoRep != nil && hoRep.EntryDenied {
				reply.EntryDenied = true
			}
			reply.X = b.X
			reply.Y = b.Y
			reply.Epoch = b.Epoch
			a.syncEntityGhosts(b)
			return reply, owner
		}
	}

	if a.inHysteresisBand(nextPos) {
		metrics.HysteresisSuppressed.Inc()
	}
	a.syncEntityGhosts(body)
	return reply, owner
}
