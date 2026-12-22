package scene

import (
	"testing"
	"time"

	"grain_game/apps/shared/world"
)

func TestNPCAggroPathingCrossRegionChaseOfflineCleanupDeathAndRespawn(t *testing.T) {
	npc := NewNPCAgent(world.ID{Number: 1, NPC: true}, world.Point{X: 200, Y: 0}, 200)
	npc.Waypoints = []world.Point{{X: 400, Y: 0}, {X: 200, Y: 0}}
	npc.AggroRadiusCm = 500
	npc.LeashRadiusCm = 1200
	npc.RespawnDelay = 5 * time.Second

	statics := world.NewStaticMap(
		world.StaticObstacle{ID: "pillar", Kind: world.ObstacleCircle, X: 0, Y: 0, Radius: 40},
	)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	player := world.ID{Number: 100}

	// 1. Patrol advances when no player in aggro range
	npc.Tick(250*time.Millisecond, now, map[world.ID]ObservedPlayer{}, statics)
	if npc.State != NPCPatrol || npc.Pos.X <= 200 {
		t.Fatalf("expected patrol movement, state=%v pos=%+v", npc.State, npc.Pos)
	}

	// 2. Player enters aggro range across the West region boundary (-250, 0) -> NPC aggros and chases across X=0 around pillar!
	visible := map[world.ID]ObservedPlayer{
		player: {ID: player, Pos: world.Point{X: -250, Y: 0}},
	}
	for i := 1; i <= 12; i++ {
		npc.Tick(250*time.Millisecond, now.Add(time.Duration(i)*250*time.Millisecond), visible, statics)
	}
	if npc.State != NPCChase || npc.Pos.Region().X != -1 {
		t.Fatalf("expected NPC chasing into West region (-1), state=%v pos=%+v region=%+v", npc.State, npc.Pos, npc.Pos.Region())
	}

	// 3. Target goes offline -> aggro cleared immediately, NPC disengages and returns to spawn!
	npc.OnTargetOffline(player)
	if npc.State != NPCReturn || npc.Target != nil || len(npc.Aggro) != 0 {
		t.Fatalf("expected disengage on target offline, state=%v target=%v aggro=%v", npc.State, npc.Target, npc.Aggro)
	}
	for i := 1; i <= 15 && npc.State == NPCReturn; i++ {
		npc.Tick(250*time.Millisecond, now.Add(time.Duration(12+i)*250*time.Millisecond), map[world.ID]ObservedPlayer{}, statics)
	}
	if npc.State != NPCPatrol || npc.Pos != npc.SpawnPos {
		t.Fatalf("expected NPC returned to spawn & patrol, state=%v pos=%+v", npc.State, npc.Pos)
	}

	// 4. Player kills NPC -> NPCDead, then respawns after RespawnDelay at SpawnPos with full HP!
	tKill := now.Add(10 * time.Second)
	if killed := npc.OnDamaged(player, 250, tKill); !killed || npc.State != NPCDead || npc.KillCreditOwner == nil || *npc.KillCreditOwner != player {
		t.Fatalf("expected NPC death credited to player, killed=%v state=%v owner=%v", killed, npc.State, npc.KillCreditOwner)
	}
	// Before respawn delay -> stays dead
	npc.Tick(250*time.Millisecond, tKill.Add(3*time.Second), map[world.ID]ObservedPlayer{}, statics)
	if npc.State != NPCDead {
		t.Fatal("NPC respawned too early")
	}
	// After respawn delay -> respawns at SpawnPos with full HP
	npc.Tick(250*time.Millisecond, tKill.Add(6*time.Second), map[world.ID]ObservedPlayer{}, statics)
	if npc.State != NPCPatrol || npc.Pos != npc.SpawnPos || npc.Stats.CurrentHP() != 200 {
		t.Fatalf("NPC respawn failed: state=%v pos=%+v hp=%d", npc.State, npc.Pos, npc.Stats.CurrentHP())
	}
}
