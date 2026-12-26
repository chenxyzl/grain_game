package combat

import (
	"testing"
	"time"

	"grain_game/apps/shared/world"
)

func TestServerRewind500msInterpolationAnd250msAntiCheatClamp(t *testing.T) {
	eng := NewEngine()
	sk := dmgSkill(10, "SnipeArrow", 500, time.Second, 80)
	sk.RequireLOS = true
	eng.RegisterSkill(sk)

	caster := world.ID{Number: 1}
	target := world.ID{Number: 2}
	eng.UpsertUnit(caster, world.Point{X: 0, Y: 0}, 500, 20, 5)
	eng.UpsertUnit(target, world.Point{X: 300, Y: 0}, 500, 10, 5)
	eng.SetUnitFaction(caster, FactionDawn)
	eng.SetUnitFaction(target, FactionEmber)
	_ = eng.LearnSkill(caster, 10)
	_ = eng.SelectTarget(caster, target)

	base := time.Unix(1700000000, 0).UTC()
	for i := 0; i <= 10; i++ {
		ts := base.Add(time.Duration(i) * RewindTickPeriod)
		eng.UpdateUnitPositionAt(target, world.Point{X: 300 + int32(i*50), Y: 0}, 0, false, ts)
	}
	now := base.Add(500 * time.Millisecond)

	if _, err := eng.CastSkillWithLagComp(caster, 10, "cast-0", 0, now); err != ErrOutOfRange {
		t.Fatalf("expected ErrOutOfRange without lag comp, got %v", err)
	}
	if _, err := eng.CastSkillWithLagComp(caster, 10, "cast-1", 400*time.Millisecond, now); err != ErrOutOfRange {
		t.Fatalf("expected ErrOutOfRange at 200ms rewind (X=600), got %v", err)
	}

	eng.UpdateUnitPositionAt(caster, world.Point{X: 150, Y: 0}, 0, false, now)
	res, err := eng.CastSkillWithLagComp(caster, 10, "cast-2", 400*time.Millisecond, now)
	if err != nil || res.Damage <= 0 {
		t.Fatalf("expected lag-compensated hit at 200ms rewind, got res=%+v err=%v", res, err)
	}

	eng.UpdateUnitPositionAt(caster, world.Point{X: 0, Y: 0}, 0, false, now.Add(2*time.Second))
	base2 := now.Add(2 * time.Second)
	for i := 0; i <= 10; i++ {
		ts := base2.Add(time.Duration(i) * RewindTickPeriod)
		eng.UpdateUnitPositionAt(target, world.Point{X: 300 + int32(i*50), Y: 0}, 0, false, ts)
	}
	now2 := base2.Add(500 * time.Millisecond)
	if _, err := eng.CastSkillWithLagComp(caster, 10, "cast-spoof", 1000*time.Millisecond, now2); err != ErrOutOfRange {
		t.Fatalf("expected anti-cheat 250ms rewind clamp to reject spoofed 1000ms RTT, got %v", err)
	}
}

func TestGASSkillPhasesInterruptStackingImmunityDispelDoTAnd3DLOS(t *testing.T) {
	eng := NewEngine()
	statics := world.NewStaticMap(world.StaticObstacle{
		ID: "pillar", Kind: world.ObstacleBox, X: 200, Y: -100, MaxX: 300, MaxY: 100,
	})
	eng.SetNavMesh(world.BuildGridNavMesh(-200, -400, 600, 400, 200, statics, false))

	burnGE := EffectDef{
		EffectID:     "ge_burn",
		DurationType: DurationTimed,
		Duration:     3 * time.Second,
		TickPeriod:   time.Second,
		GrantedTags:  []GameplayTag{TagDebuffBurn},
		BlockedByImm: []GameplayTag{TagImmuneFire},
		PeriodicOp:   &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: 25},
		StackPolicy:  StackPolicyStackAndRefresh,
		MaxStacks:    3,
		Hostile:      true,
	}
	eng.RegisterSkill(SkillDef{
		SkillID:             20,
		Name:                "Pyroblast",
		School:              SchoolFire,
		RangeCm:             600,
		Cooldown:            2 * time.Second,
		WindupDuration:      400 * time.Millisecond,
		RecoveryDuration:    200 * time.Millisecond,
		InterruptibleByMove: true,
		InterruptibleByCC:   true,
		RequireLOS:          true,
		BlockedByTags:       []GameplayTag{TagStateStunned, TagStateSilenced},
		HitEffects: []EffectDef{
			{
				DurationType: DurationInstant,
				Hostile:      true,
				InstantOp:    &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: 100},
			},
			burnGE,
		},
	})

	caster := world.ID{Number: 10}
	target := world.ID{Number: 20}
	eng.UpsertUnit(caster, world.Point{X: 0, Y: 0}, 500, 20, 5)
	eng.UpsertUnit(target, world.Point{X: 400, Y: 0}, 500, 10, 5)
	eng.SetUnitFaction(caster, FactionDawn)
	eng.SetUnitFaction(target, FactionEmber)
	_ = eng.LearnSkill(caster, 20)
	_ = eng.SelectTarget(caster, target)

	t0 := time.Unix(1700000100, 0).UTC()

	// 1. Windup interrupted by movement -> zero damage dealt.
	res, err := eng.BeginCast(caster, 20, "pyro-move-cancel", 0, t0)
	if err != nil || res != nil {
		t.Fatalf("expected windup started with nil immediate result, got res=%+v err=%v", res, err)
	}
	eng.UpdateUnitPositionAt(caster, world.Point{X: 10, Y: 0}, 0, false, t0.Add(100*time.Millisecond))
	if impacts := eng.TickGAS(t0.Add(500 * time.Millisecond)); len(impacts) != 0 {
		t.Fatalf("expected movement-interrupted cast not to impact, got %+v", impacts)
	}

	// 2. Silenced caster blocked by atomic state (ActionNoCastActive).
	_, _ = eng.ApplyEffect(target, caster, EffectDef{
		EffectID:     "ge_silence",
		DurationType: DurationTimed,
		Duration:     2 * time.Second,
		Preset:       PresetSilence,
	}, t0.Add(600*time.Millisecond))
	if _, err := eng.BeginCast(caster, 20, "pyro-silenced", 0, t0.Add(700*time.Millisecond)); err != ErrBlockedByState {
		t.Fatalf("expected ErrBlockedByState while silenced, got %v", err)
	}
	if removed := eng.DispelByTag(caster, TagStateCC); removed != 1 {
		t.Fatalf("expected hierarchical DispelByTag(state.cc) to remove silence, got %d", removed)
	}

	// 3. 3D LOS check blocks Pyroblast across pillar.
	if _, err := eng.CastSkillWithLagComp(caster, 20, "pyro-los", 0, t0.Add(800*time.Millisecond)); err != ErrLineOfSightBlock {
		t.Fatalf("expected ErrLineOfSightBlock through pillar, got %v", err)
	}

	// 4. Move target out from behind pillar -> impact + periodic Burn DoT!
	t1 := t0.Add(1 * time.Second)
	eng.UpdateUnitPositionAt(target, world.Point{X: 400, Y: 250}, 0, false, t1)
	if _, err := eng.BeginCast(caster, 20, "pyro-hit", 0, t1); err != nil {
		t.Fatalf("begin clear-LOS cast: %v", err)
	}
	impacts := eng.TickGAS(t1.Add(400 * time.Millisecond))
	if len(impacts) != 1 || impacts[0].Damage <= 0 {
		t.Fatalf("expected impact after 400ms windup, got %+v", impacts)
	}
	hpAfterImpact, _, _, _ := eng.UnitStatus(target)
	_, _ = eng.ApplyEffect(caster, target, burnGE, t1.Add(500*time.Millisecond))
	_, _ = eng.ApplyEffect(caster, target, burnGE, t1.Add(600*time.Millisecond))
	_, _ = eng.ApplyEffect(caster, target, burnGE, t1.Add(700*time.Millisecond)) // capped at MaxStacks=3
	eng.TickGAS(t1.Add(1500 * time.Millisecond))
	hpAfterDoT, _, _, _ := eng.UnitStatus(target)
	if hpAfterImpact-hpAfterDoT != 75 {
		t.Fatalf("expected 3-stack burn tick of 75 damage, got %d (hp %d -> %d)", hpAfterImpact-hpAfterDoT, hpAfterImpact, hpAfterDoT)
	}

	// 5. Immunity tag blocks further burn application.
	_, _ = eng.ApplyEffect(target, target, EffectDef{
		EffectID:     "ge_fire_ward",
		DurationType: DurationTimed,
		Duration:     5 * time.Second,
		GrantedTags:  []GameplayTag{TagImmuneFire},
		CancelTags:   []GameplayTag{TagDebuffBurn},
	}, t1.Add(1600*time.Millisecond))
	if applied, _ := eng.ApplyEffect(caster, target, burnGE, t1.Add(1700*time.Millisecond)); applied {
		t.Fatalf("expected TagImmuneFire to block burn application")
	}
}

func TestCombatSnapshotPreservesGASEffectsAndTagsAcrossHandover(t *testing.T) {
	eng := NewEngine()
	u := world.ID{Number: 55}
	eng.UpsertUnit(u, world.Point{X: 100, Y: 200}, 500, 30, 10)
	now := time.Unix(1700000500, 0).UTC()
	shieldDef := EffectDef{
		EffectID:      "ge_shield",
		DurationType:  DurationTimed,
		Duration:      10 * time.Second,
		GrantedTags:   []GameplayTag{TagBuffShield, TagImmuneFire},
		AttrModifiers: []AttrModifierDef{{Attr: AttrDefense, Op: AttrOpFlatAdd, Value: 25}},
		StackPolicy:   StackPolicyStackAndRefresh,
		MaxStacks:     3,
	}
	if _, err := eng.ApplyEffect(u, u, shieldDef, now); err != nil {
		t.Fatalf("apply effect: %v", err)
	}
	_, _ = eng.ApplyEffect(u, u, shieldDef, now.Add(time.Second))

	snap := eng.ExportSnapshot("world-1", 3, nil, nil)
	restored := NewEngine()
	restored.ImportSnapshot(snap)

	ru := restored.units[u]
	if ru == nil || len(ru.Effects) != 1 || ru.Effects[0].Stacks != 2 {
		t.Fatalf("expected restored unit to retain 2-stack effect, got %+v", ru)
	}
	if !ru.Tags.HasTag(TagBuffShield) || !ru.Tags.HasTag(TagImmuneFire) {
		t.Fatalf("expected restored unit tags preserved after handover")
	}
}
