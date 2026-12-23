package combat

import (
	"errors"
	"testing"
	"time"

	"grain_game/apps/shared/world"
)

func TestFactionPvPSafeZoneAndHostileCounterAttack(t *testing.T) {
	eng := NewEngine()
	eng.RegisterSkill(SkillDef{SkillID: 1, Name: "Slash", RangeCm: 500, Cooldown: time.Second, BaseDamage: 100})
	eng.RegisterSkill(SkillDef{SkillID: 3, Name: "Mend", SelfOnly: true, Cooldown: time.Second, HealAmount: 200})

	pDawn1 := world.ID{Number: 101}
	pDawn2 := world.ID{Number: 102}
	pEmber := world.ID{Number: 201}
	npc := world.ID{Number: 1, NPC: true}

	eng.UpsertUnit(pDawn1, world.Point{X: 0, Y: 0}, 100, 40, 10)
	eng.SetUnitFaction(pDawn1, FactionDawn)
	eng.UpsertUnit(pDawn2, world.Point{X: 100, Y: 0}, 1000, 40, 10)
	eng.SetUnitFaction(pDawn2, FactionDawn)
	eng.UpsertUnit(pEmber, world.Point{X: 100, Y: 0}, 1000, 40, 10)
	eng.SetUnitFaction(pEmber, FactionEmber)
	eng.UpsertUnit(npc, world.Point{X: 150, Y: 0}, 500, 80, 5)
	eng.SetUnitFaction(npc, FactionHostile)

	_ = eng.LearnSkill(pDawn1, 1)
	_ = eng.LearnSkill(pDawn1, 3)

	now := time.Now().UTC()

	// 1. Friendly fire rejected (Dawn -> Dawn)
	if err := eng.SelectTarget(pDawn1, pDawn2); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CastSkill(pDawn1, 1, "ff-1", now); !errors.Is(err, ErrFriendlyTarget) {
		t.Fatalf("expected ErrFriendlyTarget, got %v", err)
	}

	// 2. PvP inside safe zone rejected (Dawn -> Ember while in TOWN)
	eng.UpdateUnitPosition(pDawn1, world.Point{X: 0, Y: 0}, true)
	eng.UpdateUnitPosition(pEmber, world.Point{X: 100, Y: 0}, false)
	if err := eng.SelectTarget(pDawn1, pEmber); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CastSkill(pDawn1, 1, "safe-1", now); !errors.Is(err, ErrSafeZoneNoPvP) {
		t.Fatalf("expected ErrSafeZoneNoPvP, got %v", err)
	}

	// 3. PvP outside safe zone succeeds (Dawn -> Ember in FIELD)
	eng.UpdateUnitPosition(pDawn1, world.Point{X: 2000, Y: 0}, false)
	eng.UpdateUnitPosition(pEmber, world.Point{X: 2100, Y: 0}, false)
	res, err := eng.CastSkill(pDawn1, 1, "pvp-1", now)
	if err != nil || res.Damage <= 0 || res.TargetHP >= 1000 || res.CounterDamage != 0 {
		t.Fatalf("expected field PvP hit without NPC counter, got res=%+v err=%v", res, err)
	}

	// 4. Hostile NPC retaliates; repeated hits kill caster and Respawn restores full HP
	eng.UpdateUnitPosition(npc, world.Point{X: 2150, Y: 0}, false)
	if err := eng.SelectTarget(pDawn1, npc); err != nil {
		t.Fatal(err)
	}
	r1, err := eng.CastSkill(pDawn1, 1, "npc-1", now.Add(2*time.Second))
	if err != nil || r1.CounterDamage <= 0 || r1.CasterHP >= 100 {
		t.Fatalf("expected NPC counter-attack damage, got r1=%+v err=%v", r1, err)
	}
	r2, err := eng.CastSkill(pDawn1, 1, "npc-2", now.Add(4*time.Second))
	if err != nil || !r2.CasterDead || r2.CasterHP != 0 {
		t.Fatalf("expected caster dead after second counter-attack, got r2=%+v err=%v", r2, err)
	}
	if err := eng.Respawn(pDawn1, world.Point{}); err != nil {
		t.Fatalf("respawn failed: %v", err)
	}
	hp, maxHP, dead, ok := eng.UnitStatus(pDawn1)
	if !ok || dead || hp != maxHP {
		t.Fatalf("expected full HP alive after respawn, got hp=%d max=%d dead=%v ok=%v", hp, maxHP, dead, ok)
	}
}
