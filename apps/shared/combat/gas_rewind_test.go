package combat

import (
	"testing"
	"time"

	"grain_game/apps/shared/world"
)

func TestServerRewind500msInterpolationAnd250msAntiCheatClamp(t *testing.T) {
	eng := NewEngine()
	eng.RegisterSkill(SkillDef{
		SkillID:    10,
		Name:       "SnipeArrow",
		RangeCm:    500,
		Cooldown:   time.Second,
		BaseDamage: 80,
		RequireLOS: true,
	})
	caster := world.ID{Number: 1}
	target := world.ID{Number: 2}
	eng.UpsertUnit(caster, world.Point{X: 0, Y: 0}, 500, 20, 5)
	eng.UpsertUnit(target, world.Point{X: 300, Y: 0}, 500, 10, 5)
	eng.SetUnitFaction(caster, FactionDawn)
	eng.SetUnitFaction(target, FactionEmber)
	_ = eng.LearnSkill(caster, 10)
	_ = eng.SelectTarget(caster, target)

	base := time.Unix(1700000000, 0).UTC()
	// Record 11 fixed 20Hz ticks (500ms): target sprints from X=300 to X=800 (+50cm per 50ms).
	for i := 0; i <= 10; i++ {
		ts := base.Add(time.Duration(i) * RewindTickPeriod)
		eng.UpdateUnitPositionAt(target, world.Point{X: 300 + int32(i*50), Y: 0}, 0, false, ts)
	}
	now := base.Add(500 * time.Millisecond) // target is currently at X=800 (out of 500cm range!)

	// Without lag compensation (RTT=0), target at X=800 is out of range.
	if _, err := eng.CastSkillWithLagComp(caster, 10, "cast-0", 0, now); err != ErrOutOfRange {
		t.Fatalf("expected ErrOutOfRange without lag comp, got %v", err)
	}

	// With client RTT=400ms (one-way lag=200ms <= 250ms cap), rewound target at t=300ms was at X=600 -> still out of 500cm range.
	if _, err := eng.CastSkillWithLagComp(caster, 10, "cast-1", 400*time.Millisecond, now); err != ErrOutOfRange {
		t.Fatalf("expected ErrOutOfRange at 200ms rewind (X=600), got %v", err)
	}

	// Move caster closer to X=150 so target at t=300ms (X=600) is 450cm away (in range!), while live target at X=800 is 650cm away.
	eng.UpdateUnitPositionAt(caster, world.Point{X: 150, Y: 0}, 0, false, now)
	res, err := eng.CastSkillWithLagComp(caster, 10, "cast-2", 400*time.Millisecond, now)
	if err != nil || res.Damage <= 0 {
		t.Fatalf("expected lag-compensated hit at 200ms rewind, got res=%+v err=%v", res, err)
	}

	// Anti-cheat clamp test: attacker spoofs RTT=1000ms (half=500ms -> clamped to MaxLagCompensationWindow=250ms, X=550).
	// Move caster to X=0: at 500ms ago target was X=300 (in range), but clamped 250ms ago target was X=550 (out of 500cm range!).
	eng.UpdateUnitPositionAt(caster, world.Point{X: 0, Y: 0}, 0, false, now.Add(2*time.Second))
	// Refresh ring up to now+2s with target moving again from 300..800.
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

	burnGE := GameplayEffectDef{
		EffectID:       "ge_burn",
		GrantedTags:    []GameplayTag{TagDebuffBurn},
		BlockedByImm:   []GameplayTag{TagImmuneFire},
		Duration:       3 * time.Second,
		TickPeriod:     time.Second,
		PeriodicDamage: 25,
		StackPolicy:    StackPolicyAdd,
		MaxStacks:      3,
	}
	eng.RegisterSkill(SkillDef{
		SkillID:             20,
		Name:                "Pyroblast",
		RangeCm:             600,
		Cooldown:            2 * time.Second,
		BaseDamage:          100,
		WindupDuration:      400 * time.Millisecond,
		RecoveryDuration:    200 * time.Millisecond,
		InterruptibleByMove: true,
		InterruptibleByCC:   true,
		RequireLOS:          true,
		BlockedByTags:       []GameplayTag{TagStateStunned, TagStateSilenced},
		Effects:             []GameplayEffectDef{burnGE},
	})

	caster := world.ID{Number: 10}
	target := world.ID{Number: 20}
	eng.UpsertUnit(caster, world.Point{X: 0, Y: 0}, 500, 20, 5)
	eng.UpsertUnit(target, world.Point{X: 400, Y: 0}, 500, 10, 5) // behind pillar!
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

	// 2. Silenced caster blocked by GameplayTag.
	_, _ = eng.ApplyEffect(target, caster, GameplayEffectDef{
		EffectID:    "ge_silence",
		GrantedTags: []GameplayTag{TagStateSilenced},
		Duration:    2 * time.Second,
	}, t0.Add(600*time.Millisecond))
	if _, err := eng.BeginCast(caster, 20, "pyro-silenced", 0, t0.Add(700*time.Millisecond)); err != ErrBlockedByTag {
		t.Fatalf("expected ErrBlockedByTag while silenced, got %v", err)
	}
	// Cleanse CC tag via hierarchical parent TagStateCC!
	if removed := eng.DispelByTag(caster, TagStateCC); removed != 1 {
		t.Fatalf("expected hierarchical DispelByTag(state.cc) to remove silence, got %d", removed)
	}

	// 3. 3D LOS check blocks Pyroblast across pillar.
	if _, err := eng.CastSkillWithLagComp(caster, 20, "pyro-los", 0, t0.Add(800*time.Millisecond)); err != ErrLineOfSightBlock {
		t.Fatalf("expected ErrLineOfSightBlock through pillar, got %v", err)
	}

	// 4. Move target out from behind pillar (Y=250), cast completes after windup -> impact + periodic Burn DoT!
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
	// Stack burn twice more (total 3 stacks -> 75 damage per tick).
	_, _ = eng.ApplyEffect(caster, target, burnGE, t1.Add(500*time.Millisecond))
	_, _ = eng.ApplyEffect(caster, target, burnGE, t1.Add(600*time.Millisecond))
	_, _ = eng.ApplyEffect(caster, target, burnGE, t1.Add(700*time.Millisecond)) // capped at MaxStacks=3
	eng.TickGAS(t1.Add(1500 * time.Millisecond))
	hpAfterDoT, _, _, _ := eng.UnitStatus(target)
	if hpAfterImpact-hpAfterDoT != 75 {
		t.Fatalf("expected 3-stack burn tick of 75 damage, got %d (hp %d -> %d)", hpAfterImpact-hpAfterDoT, hpAfterImpact, hpAfterDoT)
	}

	// 5. Immunity tag blocks further burn application.
	_, _ = eng.ApplyEffect(target, target, GameplayEffectDef{
		EffectID:    "ge_fire_ward",
		GrantedTags: []GameplayTag{TagImmuneFire},
		CancelTags:  []GameplayTag{TagDebuffBurn},
		Duration:    5 * time.Second,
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
	_, err := eng.ApplyEffect(u, u, GameplayEffectDef{
		EffectID:    "ge_shield",
		GrantedTags: []GameplayTag{TagBuffShield, TagImmuneFire},
		Duration:    10 * time.Second,
		DefenseDelta: 25,
		StackPolicy: StackPolicyAdd,
		MaxStacks:   3,
	}, now)
	if err != nil {
		t.Fatalf("apply effect: %v", err)
	}
	_, _ = eng.ApplyEffect(u, u, GameplayEffectDef{
		EffectID:    "ge_shield",
		GrantedTags: []GameplayTag{TagBuffShield, TagImmuneFire},
		Duration:    10 * time.Second,
		DefenseDelta: 25,
		StackPolicy: StackPolicyAdd,
		MaxStacks:   3,
	}, now.Add(time.Second))

	snap := eng.ExportSnapshot("world-1", 3, nil, nil)
	restored := NewEngine()
	restored.ImportSnapshot(snap)

	ru := restored.units[u]
	if ru == nil || len(ru.Effects) != 1 || ru.Effects[0].Stacks != 2 {
		t.Fatalf("expected restored unit to retain 2-stack GAS effect, got %+v", ru)
	}
	if !ru.Tags.HasTag(TagBuffShield) || !ru.Tags.HasTag(TagImmuneFire) {
		t.Fatalf("expected restored unit tags preserved after handover")
	}
}
