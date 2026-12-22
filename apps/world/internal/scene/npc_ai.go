package scene

import (
	"math"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

type NPCState uint8

const (
	NPCPatrol NPCState = iota
	NPCChase
	NPCReturn
	NPCDead
)

type ObservedPlayer struct {
	ID   world.ID
	Pos  world.Point
	Dead bool
}

// NPCAgent implements obstacle-aware patrol, aggro/threat tracking, cross-region chase,
// leashing/disengage, offline-target cleanup, death, and timed respawn.
type NPCAgent struct {
	ID              world.ID
	SpawnPos        world.Point
	Pos             world.Point
	Waypoints       []world.Point
	waypointIdx     int
	AggroRadiusCm   int32
	LeashRadiusCm   int32
	AttackRangeCm   int32
	SpeedCm         int32
	RespawnDelay    time.Duration
	Stats           AvatarStats
	State           NPCState
	Aggro           map[world.ID]int32
	Target          *world.ID
	DeadAt          time.Time
	KillCreditOwner *world.ID
}

func NewNPCAgent(id world.ID, spawn world.Point, maxHP int32) *NPCAgent {
	a := &NPCAgent{
		ID:            id,
		SpawnPos:      spawn,
		Pos:           spawn,
		AggroRadiusCm: 800,
		LeashRadiusCm: 2500,
		AttackRangeCm: 150,
		SpeedCm:       400,
		RespawnDelay:  10 * time.Second,
		State:         NPCPatrol,
		Aggro:         make(map[world.ID]int32),
	}
	a.Stats.ApplySnapshot(&pbi.AttrSnapshot{Uid: id.Number, Revision: 1, MaxHp: maxHP, Attack: 25, Defense: 5, SpeedCm: 400})
	return a
}

// OnDamaged applies combat damage, updates threat table, and triggers death if HP reaches 0.
func (n *NPCAgent) OnDamaged(attacker world.ID, dmg int32, now time.Time) (killed bool) {
	if n.State == NPCDead || dmg <= 0 {
		return false
	}
	n.Aggro[attacker] += dmg
	if n.State == NPCPatrol {
		n.State = NPCChase
	}
	n.pickHighestThreat()
	if n.Stats.TakeDamage(dmg) <= 0 {
		n.State = NPCDead
		n.DeadAt = now
		owner := attacker
		n.KillCreditOwner = &owner
		n.Aggro = make(map[world.ID]int32)
		n.Target = nil
		return true
	}
	return false
}

// OnTargetOffline removes a disconnected player from threat & target immediately.
func (n *NPCAgent) OnTargetOffline(playerID world.ID) {
	delete(n.Aggro, playerID)
	if n.Target != nil && *n.Target == playerID {
		n.Target = nil
		n.pickHighestThreat()
		if n.Target == nil && n.State == NPCChase {
			n.State = NPCReturn
		}
	}
}

func (n *NPCAgent) pickHighestThreat() {
	var bestID world.ID
	var bestThreat int32
	for id, threat := range n.Aggro {
		if threat > bestThreat {
			bestThreat = threat
			bestID = id
		}
	}
	if bestThreat > 0 {
		cp := bestID
		n.Target = &cp
	} else {
		n.Target = nil
	}
}

// Tick advances NPC state by dt, returning whether an attack landed on the current target.
func (n *NPCAgent) Tick(dt time.Duration, now time.Time, visible map[world.ID]ObservedPlayer, statics *world.StaticMap) (attacked *world.ID) {
	if n.State == NPCDead {
		if !now.Before(n.DeadAt.Add(n.RespawnDelay)) {
			n.State = NPCPatrol
			n.Pos = n.SpawnPos
			n.Aggro = make(map[world.ID]int32)
			n.Target = nil
			n.KillCreditOwner = nil
			n.Stats.Heal(n.Stats.MaxHP())
		}
		return nil
	}

	// Prune offline or dead players from aggro table
	for id := range n.Aggro {
		obs, ok := visible[id]
		if !ok || obs.Dead {
			delete(n.Aggro, id)
		}
	}
	if n.Target != nil {
		if obs, ok := visible[*n.Target]; !ok || obs.Dead {
			n.Target = nil
			n.pickHighestThreat()
		}
	}

	stepDist := float64(n.SpeedCm) * dt.Seconds()
	if stepDist < 1 {
		stepDist = 1
	}

	switch n.State {
	case NPCPatrol:
		// Proximity aggro check
		for _, obs := range visible {
			if obs.Dead || obs.ID.NPC {
				continue
			}
			if distPoint(n.Pos, obs.Pos) <= float64(n.AggroRadiusCm) {
				n.Aggro[obs.ID] += 1
				n.pickHighestThreat()
				n.State = NPCChase
				break
			}
		}
		if n.State == NPCPatrol && len(n.Waypoints) > 0 {
			wp := n.Waypoints[n.waypointIdx%len(n.Waypoints)]
			if distPoint(n.Pos, wp) <= stepDist {
				n.Pos = wp
				n.waypointIdx = (n.waypointIdx + 1) % len(n.Waypoints)
			} else {
				n.Pos = steerToward(n.Pos, wp, stepDist, statics)
			}
		}

	case NPCChase:
		if n.Target == nil {
			n.State = NPCReturn
			return nil
		}
		if distPoint(n.Pos, n.SpawnPos) > float64(n.LeashRadiusCm) {
			n.Aggro = make(map[world.ID]int32)
			n.Target = nil
			n.State = NPCReturn
			return nil
		}
		obs := visible[*n.Target]
		d := distPoint(n.Pos, obs.Pos)
		if d <= float64(n.AttackRangeCm) {
			cp := obs.ID
			return &cp
		}
		n.Pos = steerToward(n.Pos, obs.Pos, stepDist, statics)

	case NPCReturn:
		if distPoint(n.Pos, n.SpawnPos) <= stepDist {
			n.Pos = n.SpawnPos
			n.Stats.Heal(n.Stats.MaxHP())
			n.State = NPCPatrol
		} else {
			n.Pos = steerToward(n.Pos, n.SpawnPos, stepDist, statics)
		}
	}
	return nil
}

func distPoint(a, b world.Point) float64 {
	return math.Hypot(float64(b.X-a.X), float64(b.Y-a.Y))
}

// steerToward moves toward goal, trying angular avoidance offsets when a static obstacle blocks direct line.
func steerToward(from, goal world.Point, step float64, statics *world.StaticMap) world.Point {
	baseAngle := math.Atan2(float64(goal.Y-from.Y), float64(goal.X-from.X))
	for _, offset := range []float64{0, math.Pi / 4, -math.Pi / 4, math.Pi / 2, -math.Pi / 2} {
		ang := baseAngle + offset
		cand := world.Point{
			X: from.X + int32(math.Round(math.Cos(ang)*step)),
			Y: from.Y + int32(math.Round(math.Sin(ang)*step)),
		}
		if statics == nil || !statics.SegmentBlocked(from, cand, Radius) {
			return cand
		}
	}
	return from
}
