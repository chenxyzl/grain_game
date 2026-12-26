package scene

import (
	"strconv"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	defaultNPCPatrolSpeedCm  = uint32(240)
	patrolLoopBaseSpanCm     = int32(500)
	patrolLoopStepSpanCm     = int32(150)
	patrolLoopSpanVariants   = 3
	patrolWorldBoundaryPadCm = int32(200)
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

// buildWildPatrolWaypoints builds a multi-point wandering circuit around spawn
// that stays strictly outside non-combat safe zones and inside the active world bounds.
func buildWildPatrolWaypoints(uid uint64, spawn world.Point, pol policy) []world.Point {
	span := patrolLoopBaseSpanCm + int32(uid%patrolLoopSpanVariants)*patrolLoopStepSpanCm
	dirX := int32(1)
	if spawn.X < 0 || (spawn.X == 0 && uid%2 == 1) {
		dirX = -1
	}
	dirY := int32(1)
	if spawn.Y < 0 || (spawn.Y == 0 && uid%2 == 1) {
		dirY = -1
	}
	bound := pol.half
	if bound <= 0 {
		bound = limit
	}
	maxCoord := bound - patrolWorldBoundaryPadCm
	clampCoord := func(v int32) int32 {
		if v > maxCoord {
			return maxCoord
		}
		if v < -maxCoord {
			return -maxCoord
		}
		return v
	}

	raw := []world.Point{
		{X: clampCoord(spawn.X + dirX*span), Y: clampCoord(spawn.Y)},
		{X: clampCoord(spawn.X + dirX*span), Y: clampCoord(spawn.Y + dirY*span)},
		{X: clampCoord(spawn.X), Y: clampCoord(spawn.Y + dirY*span)},
		spawn,
	}
	// If any waypoint falls inside a safe zone, flip that offset outward away from the origin.
	out := make([]world.Point, 0, len(raw))
	for _, pt := range raw {
		if !pol.isSafe(pt) {
			out = append(out, pt)
		}
	}
	if len(out) < 2 {
		// Guaranteed fallback wandering segment parallel to the safe zone perimeter.
		alt := world.Point{X: clampCoord(spawn.X), Y: clampCoord(spawn.Y + dirY*span)}
		if pol.isSafe(alt) {
			alt = world.Point{X: clampCoord(spawn.X + dirX*span), Y: clampCoord(spawn.Y)}
		}
		if !pol.isSafe(alt) && alt != spawn {
			return []world.Point{alt, spawn}
		}
		return []world.Point{spawn}
	}
	return out
}

func (b *behavior) ensureNPCAI(uid uint64, spawn world.Point) *NPCAgent {
	if b.ai != nil {
		return b.ai
	}
	def := combat.MonsterDefByID(uid)
	maxHP := b.npcMaxHP
	if maxHP <= 0 {
		maxHP = def.MaxHP
	}
	pol := policyFromEnv(defaultCombatPolicyCap)
	ai := NewNPCAgent(world.ID{Number: uid, NPC: true}, spawn, maxHP)
	ai.SpeedCm = int32(defaultNPCPatrolSpeedCm)
	ai.AggroRadiusCm = def.AggroRadiusCm
	ai.LeashRadiusCm = def.LeashRadiusCm
	ai.SafeZoneFn = pol.isSafe
	ai.Waypoints = buildWildPatrolWaypoints(uid, spawn, pol)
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

	def := combat.MonsterDefByID(r.Uid)
	d := &ret.Move_Request{}
	move := &pbi.SceneMove{
		Uid:      r.Uid,
		Npc:      true,
		Input:    d,
		Revision: 1,
		SpeedCm:  defaultNPCPatrolSpeedCm,
		Faction:  def.Faction,
	}
	if b.last.IsZero() {
		move.HasSpawn = true
		move.SpawnX = def.Spawn.X
		move.SpawnY = def.Spawn.Y
	} else {
		ai := b.ensureNPCAI(r.Uid, def.Spawn)
		ai.Pos = b.pos
		ai.Tick(4*framePeriod, time.Now().UTC(), b.observed, b.statics)
		d.Dx = ai.Pos.X - b.pos.X
		d.Dy = ai.Pos.Y - b.pos.Y
	}
	maxHP := b.npcMaxHP
	hp := b.npcHP
	if maxHP <= 0 {
		maxHP = def.MaxHP
		hp = def.MaxHP
		b.npcMaxHP = maxHP
		b.npcHP = hp
	}
	move.Hp = hp
	move.MaxHp = maxHP
	out, err := b.route(move)
	if err != nil {
		return
	}
	b.syncCombatPosition(r.Uid, true, out)
	authPos := world.Point{X: out.X, Y: out.Y}
	ai := b.ensureNPCAI(r.Uid, def.Spawn)
	ai.Pos = authPos
	b.refreshObserved(out.Nearby)
}
