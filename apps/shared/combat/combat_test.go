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

func TestCombatSkillsBuffCooldownRangeDuplicateDeathAndRespawn(t *testing.T) {
	eng := NewEngine()
	eng.RegisterSkill(SkillDef{SkillID: 1, Name: "Slash", RangeCm: 300, Cooldown: 2 * time.Second, BaseDamage: 120})
	eng.RegisterSkill(SkillDef{SkillID: 2, Name: "BattleCry", SelfOnly: true, Cooldown: 10 * time.Second, BuffAttackBonus: 50, BuffDuration: 8 * time.Second})
	eng.RegisterSkill(SkillDef{SkillID: 3, Name: "Mend", SelfOnly: true, Cooldown: 5 * time.Second, HealAmount: 100})

	p1 := world.ID{Number: 1}
	p2 := world.ID{Number: 2}
	eng.UpsertUnit(p1, world.Point{X: 0, Y: 0}, 300, 40, 10)
	eng.SetUnitFaction(p1, FactionDawn)
	eng.UpsertUnit(p2, world.Point{X: 600, Y: 0}, 300, 20, 10)
	eng.SetUnitFaction(p2, FactionEmber)

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	// Unlearned skill rejected
	if _, err := eng.CastSkill(p1, 1, "c0", now); !errors.Is(err, ErrSkillNotLearned) {
		t.Fatalf("expected ErrSkillNotLearned, got %v", err)
	}
	_ = eng.LearnSkill(p1, 1)
	_ = eng.LearnSkill(p1, 2)
	_ = eng.SelectTarget(p1, p2)

	// Out-of-range (600 cm > 300 cm) rejected
	if _, err := eng.CastSkill(p1, 1, "c1", now); !errors.Is(err, ErrOutOfRange) {
		t.Fatalf("expected ErrOutOfRange, got %v", err)
	}

	// Move p2 within range (200 cm) and apply BattleCry (+50 attack buff)
	eng.UpdateUnitPosition(p2, world.Point{X: 200, Y: 0}, false)
	buffRes, err := eng.CastSkill(p1, 2, "buff-1", now)
	if err != nil || !buffRes.BuffApplied {
		t.Fatalf("battlecry failed: %+v %v", buffRes, err)
	}

	// Cast Slash: dmg = 120 + (40+50) - 10 = 200 -> p2 HP: 300 -> 100
	r1, err := eng.CastSkill(p1, 1, "slash-1", now)
	if err != nil || r1.Damage != 200 || r1.TargetHP != 100 || r1.TargetDead {
		t.Fatalf("first slash mismatch: %+v %v", r1, err)
	}

	// Duplicate castID rejected
	if _, err := eng.CastSkill(p1, 1, "slash-1", now.Add(3*time.Second)); !errors.Is(err, ErrDuplicateCast) {
		t.Fatalf("expected ErrDuplicateCast, got %v", err)
	}

	// Immediate recast rejected by cooldown
	if _, err := eng.CastSkill(p1, 1, "slash-2", now.Add(time.Second)); !errors.Is(err, ErrOnCooldown) {
		t.Fatalf("expected ErrOnCooldown, got %v", err)
	}

	// After cooldown expires, second Slash kills p2
	r2, err := eng.CastSkill(p1, 1, "slash-2", now.Add(2500*time.Millisecond))
	if err != nil || !r2.TargetDead || r2.TargetHP != 0 {
		t.Fatalf("expected target death, got %+v %v", r2, err)
	}

	// Dead unit cannot cast, and cannot be attacked again
	_ = eng.LearnSkill(p2, 1)
	_ = eng.SelectTarget(p2, p1)
	if _, err := eng.CastSkill(p2, 1, "dead-cast", now.Add(3*time.Second)); !errors.Is(err, ErrCasterDead) {
		t.Fatalf("expected ErrCasterDead, got %v", err)
	}
	if _, err := eng.CastSkill(p1, 1, "slash-3", now.Add(5*time.Second)); !errors.Is(err, ErrInvalidTarget) {
		t.Fatalf("expected ErrInvalidTarget on dead target, got %v", err)
	}

	// Respawn restores p2 to full HP at spawn point
	if err := eng.Respawn(p2, world.Point{X: 0, Y: 0}); err != nil {
		t.Fatal(err)
	}
	hp, maxHP, dead, ok := eng.UnitStatus(p2)
	if !ok || dead || hp != maxHP || hp != 300 {
		t.Fatalf("respawn state wrong: hp=%d max=%d dead=%v ok=%v", hp, maxHP, dead, ok)
	}
}

func TestSafeZoneBlocksPvEAndDefaultMonstersStayOutsideSafeZone(t *testing.T) {
	safeRect := world.DefaultSafeZoneRect()
	cities := world.DefaultCityCatalog()
	isSafe := func(p world.Point) bool {
		return world.IsInSafeZone(p, safeRect, cities)
	}

	// 1. Every canonical default monster and dynamic ring spawn must reside outside safe zones.
	defs := DefaultMonsterDefs()
	if len(defs) < DefaultPatrolMonsterCnt {
		t.Fatalf("expected at least %d default wild monsters, got %d", DefaultPatrolMonsterCnt, len(defs))
	}
	for _, d := range defs {
		if isSafe(d.Spawn) {
			t.Fatalf("monster %d (%s) spawn %+v must not be inside safe zone", d.ID, d.Name, d.Spawn)
		}
	}
	for id := uint64(1); id <= 32; id++ {
		sp := MonsterSpawnPos(id)
		if isSafe(sp) {
			t.Fatalf("dynamic monster %d spawn %+v must not be inside safe zone", id, sp)
		}
	}

	// 2. SafeZoneChecker blocks BOTH PvP and PvE attacks when caster or target is in safe zone,
	// while still permitting SelfOnly skills (BattleCry/Mend).
	eng := NewDefaultEngine()
	eng.SetSafeZoneChecker(isSafe)

	playerID := world.ID{Number: 901}
	npc1 := world.ID{Number: 1, NPC: true}
	npcPos := MonsterSpawnPos(1)

	eng.UpsertUnit(playerID, world.Point{X: 0, Y: 0}, 1000, 50, 10)
	eng.SetUnitFaction(playerID, FactionDawn)
	for _, sid := range []uint32{SkillIDSlash, SkillIDBattleCry, SkillIDMend, SkillIDPyroblast} {
		if err := eng.LearnSkill(playerID, sid); err != nil {
			t.Fatal(err)
		}
	}
	if !IsOffensiveSkillID(SkillIDSlash) || !IsOffensiveSkillID(SkillIDPyroblast) || IsOffensiveSkillID(SkillIDBattleCry) || IsOffensiveSkillID(SkillIDMend) {
		t.Fatal("IsOffensiveSkillID classification mismatch")
	}

	now := time.Now().UTC()
	// Move player near safe-zone edge inside safe zone and pull NPC nearby: attack MUST fail with ErrSafeZoneNoCombat.
	eng.UpdateUnitPosition(playerID, world.Point{X: 3100, Y: npcPos.Y}, false)
	eng.UpdateUnitPosition(npc1, world.Point{X: 3350, Y: npcPos.Y}, false)
	if err := eng.SelectTarget(playerID, npc1); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.CastSkill(playerID, SkillIDSlash, "pve-safe-caster", now); !errors.Is(err, ErrSafeZoneNoCombat) {
		t.Fatalf("expected ErrSafeZoneNoCombat when caster is in safe zone, got %v", err)
	}
	if _, err := eng.CastSkill(playerID, SkillIDPyroblast, "pve-safe-pyro", now); !errors.Is(err, ErrSafeZoneNoCombat) {
		t.Fatalf("expected ErrSafeZoneNoCombat for Pyroblast in safe zone, got %v", err)
	}
	// Self-cast skill still works inside safe zone.
	if res, err := eng.CastSkill(playerID, SkillIDBattleCry, "safe-buff", now); err != nil || !res.BuffApplied {
		t.Fatalf("expected BattleCry allowed inside safe zone, got res=%+v err=%v", res, err)
	}

	// Step outside safe zone -> PvE attack succeeds cleanly.
	eng.UpdateUnitPosition(playerID, world.Point{X: 3500, Y: npcPos.Y}, false)
	if res, err := eng.CastSkill(playerID, SkillIDSlash, "pve-wild-ok", now.Add(2*time.Second)); err != nil || res.Damage <= 0 {
		t.Fatalf("expected wild PvE attack to succeed, got res=%+v err=%v", res, err)
	}
}
