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
		if reply := a.localStep(ctx.Message().(*pbi.RegionOp).Input, n, now); reply != nil {
			reply.RegionNode = a.System().NodeID()
			v.Result = reply
		}
		ctx.Reply(v)
	}
	a.waiting = nil
}

// The region mailbox serializes interior inputs without remote coordination.
// A live border transaction takes precedence. Missing or expired bodies must
// rejoin through the normal spawn path.
func (a *regionActor) localStep(input *pbi.SceneMove, n uint64, now time.Time) *ret.Move_Reply {
	if !valid(input) || a.token != "" && now.Before(a.until) {
		return nil
	}
	b := a.bodies[world.ID{Number: input.Uid, NPC: input.Npc}]
	if b == nil || now.Sub(time.Unix(0, b.Updated)) >= lease {
		return nil
	}
	const margin = 3800
	if a.meshCellID != "" && a.boundsMaxX > a.boundsMinX && a.boundsMaxY > a.boundsMinY {
		if b.X-margin < a.boundsMinX || b.X+margin >= a.boundsMaxX || b.Y-margin < a.boundsMinY || b.Y+margin >= a.boundsMaxY {
			return nil
		}
	} else {
		lo := point{X: b.X - margin, Y: b.Y - margin}
		hi := point{X: b.X + margin, Y: b.Y + margin}
		if lo.Region() != hi.Region() {
			return nil
		}
	}
	s := a.spatial(now)
	tick := frameTime(n)
	if tick.Before(time.Unix(0, b.Updated)) {
		tick = time.Unix(0, b.Updated)
	}
	reply, err := s.advance(input, tick)
	if err != nil {
		return nil
	}
	p := s.players[identity(b)]
	body := &pbi.SpatialBody{
		Uid: b.Uid, Npc: b.Npc, X: p.Position.X, Y: p.Position.Y,
		Epoch: p.Epoch, Revision: p.revision, Speed: p.speed, Credit: p.credit, Updated: p.last.UnixNano(),
		WeaponModel: p.weaponModel, Faction: p.faction, Hp: p.hp, MaxHp: p.maxHP, MountId: p.mountID,
	}
	a.log.record(b, body)
	a.bodies[p.ID] = body
	a.updateZones(s, point{X: b.X, Y: b.Y}, p.Position)
	return reply
}
