package scene

import (
	"errors"
	"testing"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

func TestCombatSkillsBuffCooldownRangeDuplicateDeathAndRespawn(t *testing.T) {
	eng := NewCombatEngine()
	eng.RegisterSkill(SkillDef{SkillID: 1, Name: "Slash", RangeCm: 300, Cooldown: 2 * time.Second, BaseDamage: 120})
	eng.RegisterSkill(SkillDef{SkillID: 2, Name: "BattleCry", SelfOnly: true, Cooldown: 10 * time.Second, BuffAttackBonus: 50, BuffDuration: 8 * time.Second})
	eng.RegisterSkill(SkillDef{SkillID: 3, Name: "Mend", SelfOnly: true, Cooldown: 5 * time.Second, HealAmount: 100})

	p1 := world.ID{Number: 1}
	p2 := world.ID{Number: 2}
	eng.UpsertUnit(p1, world.Point{X: 0, Y: 0}, &pbi.AttrSnapshot{Uid: 1, Revision: 1, MaxHp: 300, Attack: 40, Defense: 10, SpeedCm: 600})
	eng.UpsertUnit(p2, world.Point{X: 600, Y: 0}, &pbi.AttrSnapshot{Uid: 2, Revision: 1, MaxHp: 300, Attack: 20, Defense: 10, SpeedCm: 600})

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	// Unlearned skill rejected
	if _, err := eng.CastSkill(p1, 1, "c0", now); !errors.Is(err, ErrSkillNotLearned) {
		t.Fatalf("expected ErrSkillNotLearned, got %v", err)
	}
	_ = eng.LearnSkill(p1, 1)
	_ = eng.LearnSkill(p1, 2)
	_ = eng.SelectTarget(p1, p2)

	// Out-of-range (600 cm > 300 cm) rejected!
	if _, err := eng.CastSkill(p1, 1, "c1", now); !errors.Is(err, ErrOutOfRange) {
		t.Fatalf("expected ErrOutOfRange, got %v", err)
	}

	// Move p2 within range (200 cm) and apply BattleCry (+50 attack buff)
	eng.SetPosition(p2, world.Point{X: 200, Y: 0})
	buffRes, err := eng.CastSkill(p1, 2, "buff-1", now)
	if err != nil || !buffRes.BuffApplied {
		t.Fatalf("battlecry failed: %+v %v", buffRes, err)
	}

	// Cast Slash: dmg = 120 + (40+50) - 10 = 200 -> p2 HP: 300 -> 100
	r1, err := eng.CastSkill(p1, 1, "slash-1", now)
	if err != nil || r1.Damage != 200 || r1.TargetHP != 100 || r1.TargetDead {
		t.Fatalf("first slash mismatch: %+v %v", r1, err)
	}

	// Duplicate castID rejected!
	if _, err := eng.CastSkill(p1, 1, "slash-1", now.Add(3*time.Second)); !errors.Is(err, ErrDuplicateCast) {
		t.Fatalf("expected ErrDuplicateCast, got %v", err)
	}

	// Immediate recast rejected by cooldown!
	if _, err := eng.CastSkill(p1, 1, "slash-2", now.Add(time.Second)); !errors.Is(err, ErrOnCooldown) {
		t.Fatalf("expected ErrOnCooldown, got %v", err)
	}

	// After cooldown expires, second Slash kills p2!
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
