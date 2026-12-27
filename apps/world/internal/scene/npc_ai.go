package scene

import (
	"math"
	"time"

	"grain_game/apps/shared/combat"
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

// NPCAgent 实现野外怪物/NPC 的有限状态机（巡逻/追击/脱战回位/死亡刷新）：
// 支持静态避障寻路、仇恨表追踪、跨 Region 追击、超距脱战满血回位、掉线目标清理与定时重生。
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
	SafeZoneFn      func(world.Point) bool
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

// ApplyThreatOp 将统一战斗仇恨算子（嘲讽复制第一仇恨 +10%、脱战清仇、减仇）同步到 NPC 仇恨表。
func (n *NPCAgent) ApplyThreatOp(source world.ID, op combat.ThreatOpDef) {
	if n.State == NPCDead {
		return
	}
	if n.Aggro == nil {
		n.Aggro = make(map[world.ID]int32)
	}
	switch op.Kind {
	case combat.ThreatOpAddFlat:
		if op.Value > 0 {
			n.Aggro[source] += op.Value
			if n.State == NPCPatrol {
				n.State = NPCChase
			}
			n.pickHighestThreat()
		}
	case combat.ThreatOpCopyTopPlusPct:
		var top int32
		for _, v := range n.Aggro {
			if v > top {
				top = v
			}
		}
		bonusBps := op.Value
		if bonusBps <= 0 {
			bonusBps = combat.DefaultTauntTopBonusBps - combat.BpsBase
		}
		desired := int32(int64(max(combat.DefaultTauntMinBaseThreat, top)) * int64(combat.BpsBase+bonusBps) / int64(combat.BpsBase))
		if desired > n.Aggro[source] {
			n.Aggro[source] = desired
		}
		if n.State == NPCPatrol {
			n.State = NPCChase
		}
		n.pickHighestThreat()
	case combat.ThreatOpClearAll:
		delete(n.Aggro, source)
		if n.Target != nil && *n.Target == source {
			n.Target = nil
			n.pickHighestThreat()
			if n.Target == nil && n.State == NPCChase {
				n.State = NPCReturn
			}
		}
	case combat.ThreatOpReducePct:
		if cur := n.Aggro[source]; cur > 0 {
			rem := cur * (combat.BpsBase - op.Value) / combat.BpsBase
			if rem <= 0 {
				delete(n.Aggro, source)
			} else {
				n.Aggro[source] = rem
			}
			n.pickHighestThreat()
		}
	}
}

func (n *NPCAgent) ThreatOf(source world.ID) int32 {
	if n.Aggro == nil {
		return 0
	}
	return n.Aggro[source]
}

func (n *NPCAgent) IsInCombat() bool {
	return n.State == NPCChase && len(n.Aggro) > 0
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

	// Prune offline, dead, or safe-zone-protected players from aggro table
	for id := range n.Aggro {
		obs, ok := visible[id]
		if !ok || obs.Dead || (n.SafeZoneFn != nil && n.SafeZoneFn(obs.Pos)) {
			delete(n.Aggro, id)
		}
	}
	if n.Target != nil {
		if obs, ok := visible[*n.Target]; !ok || obs.Dead || (n.SafeZoneFn != nil && n.SafeZoneFn(obs.Pos)) {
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
		// Proximity aggro check (never aggro players sheltered inside a safe zone)
		for _, obs := range visible {
			if obs.Dead || obs.ID.NPC {
				continue
			}
			if n.SafeZoneFn != nil && n.SafeZoneFn(obs.Pos) {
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
				if n.SafeZoneFn == nil || !n.SafeZoneFn(wp) {
					n.Pos = wp
				}
				n.waypointIdx = (n.waypointIdx + 1) % len(n.Waypoints)
			} else {
				n.Pos = steerTowardGuarded(n.Pos, wp, stepDist, statics, n.SafeZoneFn)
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
		nextPos := steerTowardGuarded(n.Pos, obs.Pos, stepDist, statics, n.SafeZoneFn)
		if nextPos == n.Pos && n.SafeZoneFn != nil {
			// Target stands across a safe-zone border: disengage cleanly instead of stalling on the boundary.
			n.Aggro = make(map[world.ID]int32)
			n.Target = nil
			n.State = NPCReturn
			return nil
		}
		n.Pos = nextPos

	case NPCReturn:
		if distPoint(n.Pos, n.SpawnPos) <= stepDist {
			n.Pos = n.SpawnPos
			n.Stats.Heal(n.Stats.MaxHP())
			n.State = NPCPatrol
		} else {
			n.Pos = steerTowardGuarded(n.Pos, n.SpawnPos, stepDist, statics, n.SafeZoneFn)
		}
	}
	return nil
}

func distPoint(a, b world.Point) float64 {
	return math.Hypot(float64(b.X-a.X), float64(b.Y-a.Y))
}

// steerToward moves toward goal, trying angular avoidance offsets when a static obstacle blocks direct line.
func steerToward(from, goal world.Point, step float64, statics *world.StaticMap) world.Point {
	return steerTowardGuarded(from, goal, step, statics, nil)
}

func steerTowardGuarded(from, goal world.Point, step float64, statics *world.StaticMap, isSafe func(world.Point) bool) world.Point {
	baseAngle := math.Atan2(float64(goal.Y-from.Y), float64(goal.X-from.X))
	for _, offset := range []float64{0, math.Pi / 4, -math.Pi / 4, math.Pi / 2, -math.Pi / 2} {
		ang := baseAngle + offset
		cand := world.Point{
			X: from.X + int32(math.Round(math.Cos(ang)*step)),
			Y: from.Y + int32(math.Round(math.Sin(ang)*step)),
		}
		if isSafe != nil && isSafe(cand) {
			continue
		}
		if statics == nil || !statics.SegmentBlocked(from, cand, Radius) {
			return cand
		}
	}
	return from
}

// StepAlongNavMesh advances an NPC by stepDist along a 3D NavMesh A* path toward goal3D,
// supporting multi-layer bridges/buildings and obstacle detouring without getting stuck in local minima.
func (n *NPCAgent) StepAlongNavMesh(nav *world.NavMesh, curZ int32, goal3D world.Vec3, stepDist float64) (world.Vec3, bool) {
	cur := world.Vec3{X: n.Pos.X, Y: n.Pos.Y, Z: curZ}
	if nav == nil {
		return cur, false
	}
	path, ok := nav.FindPath(cur, goal3D)
	if !ok || len(path) < 2 {
		return cur, false
	}
	remaining := stepDist
	pos := path[0]
	for i := 1; i < len(path) && remaining > 0; i++ {
		wp := path[i]
		d := pos.Dist3D(wp)
		if d <= remaining {
			pos = wp
			remaining -= d
		} else {
			ratio := remaining / d
			pos = world.Vec3{
				X: int32(math.Round(float64(pos.X) + ratio*float64(wp.X-pos.X))),
				Y: int32(math.Round(float64(pos.Y) + ratio*float64(wp.Y-pos.Y))),
				Z: int32(math.Round(float64(pos.Z) + ratio*float64(wp.Z-pos.Z))),
			}
			remaining = 0
		}
	}
	n.Pos = world.Point{X: pos.X, Y: pos.Y}
	return pos, true
}
