package combat

import (
	"testing"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

func TestCombatSnapshotLosslessHandoverRoundTrip(t *testing.T) {
	eng := NewDefaultEngine()
	now := time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC)

	pID := world.ID{Number: 1001}
	npcID := world.ID{Number: 1, NPC: true}
	npc1Spawn := MonsterSpawnPos(1)
	eng.UpsertUnit(pID, world.Point{X: npc1Spawn.X - 100, Y: npc1Spawn.Y}, 1000, 60, 10)
	eng.SetUnitFaction(pID, FactionDawn)
	_ = eng.LearnSkill(pID, 1)
	_ = eng.LearnSkill(pID, 2)
	_ = eng.SelectTarget(pID, npcID)

	// Cast BattleCry (buff + cooldown) and Slash (damage + cooldown + seen cast).
	if _, err := eng.CastSkill(pID, 2, "cast-buff-1", now); err != nil {
		t.Fatalf("cast buff failed: %v", err)
	}
	res, err := eng.CastSkill(pID, 1, "cast-slash-1", now.Add(100*time.Millisecond))
	if err != nil {
		t.Fatalf("cast slash failed: %v", err)
	}
	// Mark NPC 2 dead with a pending respawn deadline.
	npc2 := world.ID{Number: 2, NPC: true}
	eng.UpsertUnit(npc2, MonsterSpawnPos(2), 240, 35, 5)
	eng.units[npc2].Dead = true
	eng.units[npc2].Stats.CurrentHP = 0
	respawnAt := now.Add(2500 * time.Millisecond)

	snap := eng.ExportSnapshot("s1", 7, map[uint64]time.Time{2: respawnAt}, []*pbi.CombatInstanceSnapshot{
		{WorldId: "s1", MapId: "main", SceneId: "overworld"},
	})

	// Restore onto a brand-new Combat Engine (simulating new World node).
	eng2 := NewDefaultEngine()
	deadlines := eng2.ImportSnapshot(snap)

	if dl, ok := deadlines[2]; !ok || !dl.Equal(respawnAt) {
		t.Fatalf("expected NPC 2 respawn deadline %v, got %v (ok=%v)", respawnAt, dl, ok)
	}
	hp, maxHP, dead, ok := eng2.UnitStatus(npcID)
	if !ok || dead || hp != res.TargetHP || maxHP != res.TargetMaxHP {
		t.Fatalf("restored NPC 1 mismatch: hp=%d/%d dead=%v vs expected %d/%d", hp, maxHP, dead, res.TargetHP, res.TargetMaxHP)
	}
	// Duplicate castID must still be rejected on the new node.
	if _, err := eng2.CastSkill(pID, 1, "cast-slash-1", now.Add(2*time.Second)); err != ErrDuplicateCast {
		t.Fatalf("expected ErrDuplicateCast after handover, got %v", err)
	}
	// Active cooldown must still be enforced on the new node.
	if _, err := eng2.CastSkill(pID, 1, "cast-slash-2", now.Add(500*time.Millisecond)); err != ErrOnCooldown {
		t.Fatalf("expected ErrOnCooldown after handover, got %v", err)
	}
	// Active attack buff must still be present after handover.
	u2 := eng2.units[pID]
	if u2 == nil || len(u2.Buffs) != 1 || u2.Buffs[0].AttackBonus != 40 {
		t.Fatalf("expected active buff preserved across handover, got %+v", u2)
	}
}
