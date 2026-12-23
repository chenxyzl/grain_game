package scene

import (
	"strconv"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// A repeated bootstrap is harmless: each NPC maintains a single timer chain.
func StartPatrols(sys *grain.System, count int) error {
	for i := 1; i <= count; i++ {
		ref, err := sys.ClusterRef(common.NPCKind, strconv.Itoa(i))
		if err != nil {
			return err
		}
		ref.Tell(&pbi.Patrol{Uid: uint64(i)})
	}
	return nil
}
func (b *behavior) patrol(r *pbi.Patrol) {
	if !b.npc || b.patrolling || b.scheduled && !r.Tick {
		return
	}
	b.scheduled = false
	b.patrolling = true
	defer func() {
		b.patrolling = false
		if _, err := b.ScheduleOnce(4*framePeriod, &pbi.Patrol{Uid: r.Uid, Tick: true}); err != nil {
			b.Logger().Warn("patrol stopped", "err", err)
		} else {
			b.scheduled = true
		}
	}()
	if b.busy || b.npcDead {
		return
	}
	b.busy = true
	defer func() { b.busy = false }()
	d := &ret.Move_Request{}
	if !b.last.IsZero() {
		dirs := [4][2]int32{{0, 40}, {40, 0}, {0, -40}, {-40, 0}}
		dir := dirs[b.leg]
		d.Dx, d.Dy = dir[0], dir[1]
	}
	maxHP := b.npcMaxHP
	hp := b.npcHP
	if maxHP <= 0 {
		maxHP = 240
		hp = 240
	}
	out, err := b.route(&pbi.SceneMove{Uid: r.Uid, Npc: true, Input: d, Revision: 1, SpeedCm: 240, Faction: 3, Hp: hp, MaxHp: maxHP})
	if err != nil {
		return
	}
	b.steps++
	if out.Blocked || b.steps >= 10 {
		b.leg = (b.leg + 1) % 4
		b.steps = 0
	}
}
