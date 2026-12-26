package scene

import (
	"context"
	"testing"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/testkit"
	pbi "grain_game/proto/gen/inner"
)

func TestWorldCombatActorAndNPCAgentIntegrationOverEtcd(t *testing.T) {
	opts := append([]grain.Option{
		grain.WithKind(common.CombatKind, func() grain.Actor {
			return NewCombatActorWithRespawnDelay(100 * time.Millisecond)
		}),
		grain.WithKind(common.NPCKind, NewNPC),
	}, Options("", 128)...)
	sys := testkit.StartGrainSystem(t, "", opts...)

	// Start patrol NPC #1 (uses wired NPCAgent) and verify CombatActor kill + ScheduleOnce respawn works end-to-end.
	if err := StartPatrols(sys, 1); err != nil {
		t.Fatalf("StartPatrols failed: %v", err)
	}
	cRef, err := sys.ClusterRef(common.CombatKind, "overworld")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	npcSpawn := combat.MonsterSpawnPos(1)
	cRef.Tell(&pbi.CombatUpsertUnit{Uid: 501, X: npcSpawn.X - 100, Y: npcSpawn.Y, MaxHp: 1000, Attack: 300, Defense: 10, Faction: 1})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, err := grain.Ask[*pbi.CombatUnitStatusReply](ctx, cRef, &pbi.CombatUnitStatusReq{Uid: 501})
		if err == nil && st != nil && st.Ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	selRep, err := grain.Ask[*pbi.CombatOpReply](ctx, cRef, &pbi.CombatSelectTarget{Uid: 501, TargetId: 1, Npc: true})
	if err != nil || !selRep.Ok {
		t.Fatalf("select NPC failed: rep=%+v err=%v", selRep, err)
	}
	castRep, err := grain.Ask[*pbi.CombatCastReply](ctx, cRef, &pbi.CombatCastSkill{Uid: 501, SkillId: 1, CastId: "world-kill-1"})
	if err != nil || !castRep.Ok || !castRep.Result.TargetDead {
		t.Fatalf("expected lethal NPC kill via World CombatActor: rep=%+v err=%v", castRep, err)
	}

	// Verify ScheduleOnce respawn brings NPC #1 back alive with full HP.
	respawnDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(respawnDeadline) {
		st, err := grain.Ask[*pbi.CombatUnitStatusReply](ctx, cRef, &pbi.CombatUnitStatusReq{Uid: 1, Npc: true})
		if err == nil && st != nil && st.Ok && !st.Dead && st.Hp == st.MaxHp {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for World CombatActor ScheduleOnce NPC respawn")
}
