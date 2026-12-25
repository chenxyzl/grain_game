package scene

import (
	"strconv"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// A repeated bootstrap is harmless: each NPC maintains a single timer chain.
func StartPatrols(sys *grain.System, count int) error {
	return StartPatrolsForWorld(sys, "", count)
}

// StartPatrolsForWorld starts patrol timers on NPC Actors scoped to worldID.
func StartPatrolsForWorld(sys *grain.System, worldID string, count int) error {
	npcKind := common.WorldScopedKind(worldID, common.NPCKind)
	for i := 1; i <= count; i++ {
		ref, err := sys.ClusterRef(npcKind, strconv.Itoa(i))
		if err != nil {
			return err
		}
		ref.Tell(&pbi.Patrol{Uid: uint64(i)})
	}
	return nil
}

func (b *behavior) ensureNPCAI(uid uint64, spawn world.Point) *NPCAgent {
	if b.ai != nil {
		return b.ai
	}
	maxHP := b.npcMaxHP
	if maxHP <= 0 {
		maxHP = 240
	}
	ai := NewNPCAgent(world.ID{Number: uid, NPC: true}, spawn, maxHP)
	ai.SpeedCm = 240
	ai.Waypoints = []world.Point{
		{X: spawn.X, Y: spawn.Y + 400},
		{X: spawn.X + 400, Y: spawn.Y + 400},
		{X: spawn.X + 400, Y: spawn.Y},
		spawn,
	}
	b.ai = ai
	return ai
}

func (b *behavior) refreshObserved(nearby []*ret.Move_Nearby) {
	if b.observed == nil {
		b.observed = make(map[world.ID]ObservedPlayer, len(nearby))
	} else {
		clear(b.observed)
	}
	for _, nb := range nearby {
		if nb == nil || nb.Npc {
			continue
		}
		id := world.ID{Number: nb.Id}
		b.observed[id] = ObservedPlayer{
			ID:   id,
			Pos:  world.Point{X: nb.X, Y: nb.Y},
			Dead: nb.MaxHp > 0 && nb.Hp <= 0,
		}
	}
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
		ai := b.ensureNPCAI(r.Uid, b.pos)
		ai.Pos = b.pos
		ai.Tick(4*framePeriod, time.Now().UTC(), b.observed, b.statics)
		d.Dx = ai.Pos.X - b.pos.X
		d.Dy = ai.Pos.Y - b.pos.Y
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
	authPos := world.Point{X: out.X, Y: out.Y}
	ai := b.ensureNPCAI(r.Uid, authPos)
	ai.Pos = authPos
	b.refreshObserved(out.Nearby)
}
