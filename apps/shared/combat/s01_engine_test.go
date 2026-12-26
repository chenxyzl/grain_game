package combat

import (
	"errors"
	"math"
	"testing"
	"time"

	"grain_game/apps/shared/world"
)

func TestS01PresetsAtomicRefCountBehaviorAndAnimPriority(t *testing.T) {
	presets := DefaultStatePresets()
	if len(presets) < 30 {
		t.Fatalf("expected >= 30 standard presets, got %d", len(presets))
	}

	eng := NewEngine()
	u := world.ID{Number: 1}
	src := world.ID{Number: 2}
	eng.UpsertUnit(u, world.Point{X: 100, Y: 0}, 1000, 50, 10)
	eng.SetUnitKind(u, UnitKindNormalMonster) // no DR for clean timing check
	eng.UpsertUnit(src, world.Point{X: 0, Y: 0}, 1000, 50, 10)

	now := time.Unix(1700100000, 0).UTC()

	// 1. Short stun (1s) + Long freeze (3s): after 1.5s, ActionNoMove MUST remain set via refcount.
	_, _ = eng.ApplyEffectDef(src, u, EffectDef{EffectID: "short_stun", DurationType: DurationTimed, Duration: time.Second, Preset: PresetStun}, now)
	_, _ = eng.ApplyEffectDef(src, u, EffectDef{EffectID: "long_freeze", DurationType: DurationTimed, Duration: 3 * time.Second, Preset: PresetFreeze}, now)

	unit := eng.units[u]
	if unit.State.CueAnim != CueAnimFreeze {
		t.Fatalf("expected Freeze anim priority over Stun, got %v", unit.State.CueAnim)
	}
	eng.TickGAS(now.Add(1500 * time.Millisecond))
	if !unit.State.HasAction(ActionNoMove) || !unit.State.HasAction(ActionNoCastActive) {
		t.Fatalf("expected ActionNoMove/ActionNoCastActive retained after short stun expired")
	}
	if unit.State.CueAnim != CueAnimFreeze {
		t.Fatalf("expected Freeze anim still active, got %v", unit.State.CueAnim)
	}
	eng.TickGAS(now.Add(3500 * time.Millisecond))
	if unit.State.ActionMask != ActionNone || unit.State.CueAnim != CueAnimNone {
		t.Fatalf("expected clean state after all expired, got mask=%v anim=%v", unit.State.ActionMask, unit.State.CueAnim)
	}

	// 2. BehaviorOverride priority arbitration: Sleep(10) < Fear(20) < Taunt(30); removing Taunt falls back to Fear.
	_, _ = eng.ApplyEffectDef(src, u, EffectDef{EffectID: "b_sleep", DurationType: DurationTimed, Duration: 5 * time.Second, Preset: PresetSleep}, now)
	_, _ = eng.ApplyEffectDef(src, u, EffectDef{EffectID: "b_fear", DurationType: DurationTimed, Duration: 4 * time.Second, Preset: PresetFear}, now)
	tauntOut, _ := eng.ApplyEffectDef(src, u, EffectDef{EffectID: "b_taunt", DurationType: DurationTimed, Duration: 2 * time.Second, Preset: PresetTaunt}, now)

	active, ok := unit.State.ActiveBehavior()
	if !ok || active.Type != BehaviorTaunt {
		t.Fatalf("expected Taunt highest priority, got %+v ok=%v", active, ok)
	}
	eng.RemoveEffectByInstanceID(u, tauntOut.InstanceID, false, now.Add(500*time.Millisecond))
	active, ok = unit.State.ActiveBehavior()
	if !ok || active.Type != BehaviorFear {
		t.Fatalf("expected Fear seamless promotion after Taunt removed, got %+v ok=%v", active, ok)
	}
}

func TestS01SlowMaxDamageReduceMaxAndShieldPriority(t *testing.T) {
	eng := NewEngine()
	attacker := world.ID{Number: 1}
	defender := world.ID{Number: 2}
	eng.UpsertUnit(attacker, world.Point{X: 0, Y: 0}, 1000, 100, 0)
	eng.SetUnitFaction(attacker, FactionDawn)
	eng.UpsertUnit(defender, world.Point{X: 100, Y: 0}, 1000, 20, 0)
	eng.SetUnitFaction(defender, FactionEmber)

	now := time.Unix(1700101000, 0).UTC()

	// 1. SlowMax: 30% + 50% slows take max 50% (400 -> 200), NOT additive 80%.
	_, _ = eng.ApplyEffectDef(attacker, defender, EffectDef{
		EffectID: "slow30", DurationType: DurationTimed, Duration: 5 * time.Second, Preset: PresetSlow,
		AttrModifiers: []AttrModifierDef{{Attr: AttrMoveSpeed, Op: AttrOpSlowMax, Value: 3000}},
	}, now)
	_, _ = eng.ApplyEffectDef(attacker, defender, EffectDef{
		EffectID: "slow50", DurationType: DurationTimed, Duration: 5 * time.Second, Preset: PresetSlow,
		AttrModifiers: []AttrModifierDef{{Attr: AttrMoveSpeed, Op: AttrOpSlowMax, Value: 5000}},
	}, now)
	if spd := eng.units[defender].Attrs.Get(AttrMoveSpeed); spd != 200 {
		t.Fatalf("expected SlowMax move speed 200, got %d", spd)
	}
	// Extreme 95% slow clamped to DefaultMinMoveSpeedCm (120).
	_, _ = eng.ApplyEffectDef(attacker, defender, EffectDef{
		EffectID: "slow95", DurationType: DurationTimed, Duration: 5 * time.Second, Preset: PresetSlow,
		AttrModifiers: []AttrModifierDef{{Attr: AttrMoveSpeed, Op: AttrOpSlowMax, Value: 9500}},
	}, now)
	if spd := eng.units[defender].Attrs.Get(AttrMoveSpeed); spd != int64(DefaultMinMoveSpeedCm) {
		t.Fatalf("expected floor move speed %d, got %d", DefaultMinMoveSpeedCm, spd)
	}

	// 2. DamageReduceMax: 30% + 50% reductions take max 50%, NOT additive 80%.
	_, _ = eng.ApplyEffectDef(defender, defender, EffectDef{
		EffectID: "dr30", DurationType: DurationTimed, Duration: 5 * time.Second,
		AttrModifiers: []AttrModifierDef{{Attr: AttrDamageReduceBps, Op: AttrOpDamageReduceMax, Value: 3000}},
	}, now)
	_, _ = eng.ApplyEffectDef(defender, defender, EffectDef{
		EffectID: "dr50", DurationType: DurationTimed, Duration: 5 * time.Second,
		AttrModifiers: []AttrModifierDef{{Attr: AttrDamageReduceBps, Op: AttrOpDamageReduceMax, Value: 5000}},
	}, now)
	if dr := eng.units[defender].Attrs.Get(AttrDamageReduceBps); dr != 5000 {
		t.Fatalf("expected DamageReduceMax 5000 bps, got %d", dr)
	}

	// 3. Shield soonest-to-expire first consumption.
	longSh, _ := eng.ApplyEffectDef(defender, defender, EffectDef{
		EffectID: "shield_long", DurationType: DurationTimed, Duration: 10 * time.Second,
		InstantOp: &InstantOpDef{Kind: InstantOpShield, ShieldType: ShieldAll, BaseValue: 100},
	}, now)
	shortSh, _ := eng.ApplyEffectDef(defender, defender, EffectDef{
		EffectID: "shield_short", DurationType: DurationTimed, Duration: 2 * time.Second,
		InstantOp: &InstantOpDef{Kind: InstantOpShield, ShieldType: ShieldAll, BaseValue: 60},
	}, now)
	_ = longSh
	_ = shortSh

	// Deal 200 raw before DR -> 50% DR = 100 damage -> consumes all 60 of shortSh + 40 of longSh -> 60 left on longSh, 0 HP loss!
	_, _ = eng.ApplyEffectDef(attacker, defender, EffectDef{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 100}, // +100 atk = 200 -> 50% DR = 100
	}, now)
	if rem := eng.units[defender].Attrs.TotalShield(); rem != 60 {
		t.Fatalf("expected 60 total shield remaining, got %d", rem)
	}
	if len(eng.units[defender].Attrs.Shields) != 1 || eng.units[defender].Attrs.Shields[0].EffectInstID != longSh.InstanceID {
		t.Fatalf("expected short shield consumed first leaving long shield, got %+v", eng.units[defender].Attrs.Shields)
	}
	if hp, _, _, _ := eng.UnitStatus(defender); hp != 1000 {
		t.Fatalf("expected 0 HP loss while shielded, got hp=%d", hp)
	}
}

func TestS01UnstoppableFullImmunityCleanseWhitelistAndSleepWakeThroughShield(t *testing.T) {
	eng := NewEngine()
	p := world.ID{Number: 10}
	e := world.ID{Number: 20}
	eng.UpsertUnit(p, world.Point{X: 0, Y: 0}, 1000, 50, 0)
	eng.SetUnitFaction(p, FactionDawn)
	eng.UpsertUnit(e, world.Point{X: 100, Y: 0}, 1000, 50, 0)
	eng.SetUnitFaction(e, FactionEmber)
	now := time.Unix(1700102000, 0).UTC()

	// 1. Unstoppable full immunity: rejects stun & knockback outright, does NOT consume DR.
	_, _ = eng.ApplyEffectDef(p, p, EffectDef{EffectID: "unstop", DurationType: DurationTimed, Duration: 2 * time.Second, Preset: PresetUnstoppable}, now)
	stunOut, _ := eng.ApplyEffectDef(e, p, EffectDef{EffectID: "stun1", DurationType: DurationTimed, Duration: 2 * time.Second, Preset: PresetStun}, now)
	if stunOut.Applied || stunOut.ImmuneReason != ImmuneReasonUnstoppable {
		t.Fatalf("expected Unstoppable full immunity rejection, got %+v", stunOut)
	}
	if pUnit := eng.units[p]; pUnit.DRStates != nil && pUnit.DRStates[DRGroupStun].Count != 0 {
		t.Fatalf("expected DR count untouched when rejected by Unstoppable, got %+v", pUnit.DRStates[DRGroupStun])
	}

	// Suppression with BypassUnstoppable penetrates Unstoppable!
	supOut, _ := eng.ApplyEffectDef(e, p, EffectDef{EffectID: "sup", DurationType: DurationTimed, Duration: time.Second, Preset: PresetSuppression, BypassFlags: BypassUnstoppable}, now)
	if !supOut.Applied {
		t.Fatalf("expected BypassUnstoppable suppression to apply, got %+v", supOut)
	}

	// Register Cleanse skill (ignores ActionNoCastActive, grants 1.5s Unstoppable + dispels CC).
	eng.RegisterSkill(SkillDef{
		SkillID:      50,
		Name:         "Cleanse",
		SelfOnly:     true,
		AbilityTags:  []GameplayTag{TagAbilityCleanse},
		IgnoreStates: ActionNoCastActive,
		SelfEffects: []EffectDef{
			{DurationType: DurationInstant, InstantOp: &InstantOpDef{Kind: InstantOpDispel, DispelTag: TagStateCC}},
			{EffectID: "cleanse_unstop", DurationType: DurationTimed, Duration: DefaultCleanseUnstoppable, Preset: PresetUnstoppable},
		},
	})
	_ = eng.LearnSkill(p, 50)

	// While suppressed (ActionNoCastCleanse), Cleanse is blocked!
	if _, err := eng.CastSkill(p, 50, "cl-sup", now); !errors.Is(err, ErrBlockedByState) {
		t.Fatalf("expected Cleanse blocked under Suppression, got %v", err)
	}
	eng.TickGAS(now.Add(2500 * time.Millisecond)) // Suppression + old Unstoppable expire

	// Under regular Stun, Cleanse succeeds via IgnoreStates whitelist and grants 1.5s Unstoppable!
	t1 := now.Add(3 * time.Second)
	_, _ = eng.ApplyEffectDef(e, p, EffectDef{EffectID: "stun_ok", DurationType: DurationTimed, Duration: 2 * time.Second, Preset: PresetStun}, t1)
	if _, err := eng.CastSkill(p, 50, "cl-ok", t1); err != nil {
		t.Fatalf("expected Cleanse usable under regular Stun, got %v", err)
	}
	if eng.units[p].State.HasAction(ActionNoMove) || !eng.units[p].State.HasDefense(DefenseUnstoppable) {
		t.Fatalf("expected Stun cleansed and 1.5s Unstoppable granted")
	}

	// 2. Sleep wakes on shield-absorbed damage (RawDamage > 0 even when HPLoss == 0)!
	t2 := t1.Add(3 * time.Second)
	_, _ = eng.ApplyEffectDef(e, e, EffectDef{
		EffectID: "e_shield", DurationType: DurationTimed, Duration: 10 * time.Second,
		InstantOp: &InstantOpDef{Kind: InstantOpShield, ShieldType: ShieldAll, BaseValue: 500},
	}, t2)
	_, _ = eng.ApplyEffectDef(p, e, EffectDef{EffectID: "e_sleep", DurationType: DurationTimed, Duration: 5 * time.Second, Preset: PresetSleep}, t2)
	if !eng.units[e].Tags.HasTag(TagStateSleeping) {
		t.Fatalf("expected enemy sleeping")
	}
	_, _ = eng.ApplyEffectDef(p, e, EffectDef{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 50},
	}, t2.Add(100*time.Millisecond))
	if eng.units[e].Tags.HasTag(TagStateSleeping) {
		t.Fatalf("expected Sleep woken up even when damage was fully absorbed by shield")
	}
	if hp, _, _, _ := eng.UnitStatus(e); hp != 1000 {
		t.Fatalf("expected HP still full after shield absorption, got %d", hp)
	}
}

func TestS01DR10sThreeTierBossVsNonBossAndHitstunNoDR(t *testing.T) {
	eng := NewEngine()
	src := world.ID{Number: 1}
	boss := world.ID{Number: 100, NPC: true}
	mob := world.ID{Number: 2, NPC: true}
	eng.UpsertUnit(src, world.Point{X: 0, Y: 0}, 1000, 50, 0)
	eng.UpsertUnit(boss, world.Point{X: 100, Y: 0}, 5000, 95, 25)
	eng.UpsertUnit(mob, world.Point{X: 100, Y: 0}, 500, 35, 5)
	if eng.units[boss].Kind != UnitKindBoss || eng.units[mob].Kind != UnitKindNormalMonster {
		t.Fatalf("unexpected unit kinds: boss=%v mob=%v", eng.units[boss].Kind, eng.units[mob].Kind)
	}

	now := time.Unix(1700103000, 0).UTC()
	stunDef := EffectDef{EffectID: "stun", DurationType: DurationTimed, Duration: 2 * time.Second, Preset: PresetStun, StackPolicy: StackPolicyIndependent}

	// Boss DR: 1st = 2s (100%), 2nd = 1s (50%), 3rd = immune (0%), different DRGroup (Root) unaffected, resets after 10s!
	o1, _ := eng.ApplyEffectDef(src, boss, stunDef, now)
	if !o1.Applied {
		t.Fatalf("expected 1st Boss stun applied")
	}
	if dur := eng.units[boss].Effects[0].ExpiresAt.Sub(now); dur != 2*time.Second {
		t.Fatalf("expected 1st Boss stun 2s, got %v", dur)
	}
	t2 := now.Add(2500 * time.Millisecond)
	o2, _ := eng.ApplyEffectDef(src, boss, stunDef, t2)
	if !o2.Applied {
		t.Fatalf("expected 2nd Boss stun applied")
	}
	if dur := eng.units[boss].Effects[0].ExpiresAt.Sub(t2); dur != time.Second {
		t.Fatalf("expected 2nd Boss stun halved to 1s, got %v", dur)
	}
	t3 := t2.Add(1500 * time.Millisecond)
	o3, _ := eng.ApplyEffectDef(src, boss, stunDef, t3)
	if o3.Applied || o3.ImmuneReason != ImmuneReasonDR {
		t.Fatalf("expected 3rd Boss stun immune by DR, got %+v", o3)
	}
	// Different DRGroup (Root) still lands full duration!
	rootOut, _ := eng.ApplyEffectDef(src, boss, EffectDef{EffectID: "root", DurationType: DurationTimed, Duration: 2 * time.Second, Preset: PresetRoot}, t3)
	if !rootOut.Applied {
		t.Fatalf("expected independent DRGroupRoot unaffected by DRGroupStun")
	}
	// After 10s window expires (t2 + 1s + 10s), Stun DR resets to 100%!
	tReset := t2.Add(12 * time.Second)
	o4, _ := eng.ApplyEffectDef(src, boss, stunDef, tReset)
	if !o4.Applied {
		t.Fatalf("expected Boss DR reset after 10s window, got %+v", o4)
	}

	// Non-Boss monster has NO DR: 4 consecutive stuns all apply full 2s!
	for i := range 4 {
		ts := now.Add(time.Duration(i*3) * time.Second)
		out, _ := eng.ApplyEffectDef(src, mob, stunDef, ts)
		if !out.Applied {
			t.Fatalf("expected non-boss monster stun #%d applied without DR, got %+v", i+1, out)
		}
	}

	// Hitstun blocked while Poise > 0, applies when Poise == 0, and NEVER touches DR.
	hitstunDef := EffectDef{EffectID: "hitstun", DurationType: DurationTimed, Duration: 250 * time.Millisecond, Preset: PresetHitstun}
	hs1, _ := eng.ApplyEffectDef(src, boss, hitstunDef, tReset.Add(3*time.Second))
	if hs1.Applied || hs1.ImmuneReason != ImmuneReasonPoiseHitstun {
		t.Fatalf("expected Hitstun immune while Poise>0, got %+v", hs1)
	}
	eng.units[boss].Resources.Poise = 0
	hs2, _ := eng.ApplyEffectDef(src, boss, hitstunDef, tReset.Add(3*time.Second))
	if !hs2.Applied {
		t.Fatalf("expected Hitstun applied when Poise==0, got %+v", hs2)
	}
}

func TestS01StackPoliciesIndependentTimerDecayAndHighestMagnitudePromotion(t *testing.T) {
	eng := NewEngine()
	src := world.ID{Number: 1}
	u := world.ID{Number: 2}
	eng.UpsertUnit(src, world.Point{}, 500, 50, 0)
	eng.UpsertUnit(u, world.Point{}, 500, 50, 0)
	now := time.Unix(1700104000, 0).UTC()

	// 1. StackIndependentTimer: layer 1 expires at +2s, layer 2 expires at +3s.
	indDef := EffectDef{
		EffectID: "bleed_ind", DurationType: DurationTimed, Duration: 2 * time.Second,
		StackPolicy: StackPolicyStackIndependentTimer, MaxStacks: 3,
		AttrModifiers: []AttrModifierDef{{Attr: AttrDefense, Op: AttrOpFlatAdd, Value: -5}},
	}
	_, _ = eng.ApplyEffectDef(src, u, indDef, now)
	_, _ = eng.ApplyEffectDef(src, u, indDef, now.Add(time.Second))
	if eng.units[u].Effects[0].Stacks != 2 {
		t.Fatalf("expected 2 independent stacks, got %d", eng.units[u].Effects[0].Stacks)
	}
	eng.TickGAS(now.Add(2500 * time.Millisecond))
	if len(eng.units[u].Effects) != 1 || eng.units[u].Effects[0].Stacks != 1 {
		t.Fatalf("expected 1 layer remaining after first layer expired, got %+v", eng.units[u].Effects)
	}
	eng.TickGAS(now.Add(3500 * time.Millisecond))
	if len(eng.units[u].Effects) != 0 {
		t.Fatalf("expected all independent layers expired, got %+v", eng.units[u].Effects)
	}

	// 2. HighestMagnitudeWins: Lv3 (+15 atk) suppressed by Lv5 (+25 atk); when Lv5 expires, Lv3 seamlessly promotes!
	lv3 := EffectDef{
		EffectID: "aura_might", DurationType: DurationTimed, Duration: 10 * time.Second,
		StackPolicy: StackPolicyHighestMagnitudeWins, MagnitudePriority: 3,
		AttrModifiers: []AttrModifierDef{{Attr: AttrAttack, Op: AttrOpFlatAdd, Value: 15}},
	}
	lv5 := EffectDef{
		EffectID: "aura_might", DurationType: DurationTimed, Duration: 2 * time.Second,
		StackPolicy: StackPolicyHighestMagnitudeWins, MagnitudePriority: 5,
		AttrModifiers: []AttrModifierDef{{Attr: AttrAttack, Op: AttrOpFlatAdd, Value: 25}},
	}
	t1 := now.Add(5 * time.Second)
	_, _ = eng.ApplyEffectDef(src, u, lv3, t1)
	if atk := eng.units[u].Attrs.Get(AttrAttack); atk != 65 {
		t.Fatalf("expected Lv3 attack 65, got %d", atk)
	}
	_, _ = eng.ApplyEffectDef(src, u, lv5, t1)
	if atk := eng.units[u].Attrs.Get(AttrAttack); atk != 75 {
		t.Fatalf("expected Lv5 attack 75 suppressing Lv3, got %d", atk)
	}
	eng.TickGAS(t1.Add(3 * time.Second)) // Lv5 expires -> Lv3 promotes seamlessly!
	if atk := eng.units[u].Attrs.Get(AttrAttack); atk != 65 {
		t.Fatalf("expected Lv3 seamlessly promoted to attack 65, got %d", atk)
	}

	// 3. ExpireDecayOne: 2 stacks expire -> decays to 1 stack and resets timer.
	decayDef := EffectDef{
		EffectID: "conqueror", DurationType: DurationTimed, Duration: 2 * time.Second,
		StackPolicy: StackPolicyStackAndRefresh, ExpirePolicy: ExpireDecayOne, MaxStacks: 3,
	}
	t2 := t1.Add(15 * time.Second)
	_, _ = eng.ApplyEffectDef(src, u, decayDef, t2)
	_, _ = eng.ApplyEffectDef(src, u, decayDef, t2)
	eng.TickGAS(t2.Add(2100 * time.Millisecond))
	if len(eng.units[u].Effects) != 1 || eng.units[u].Effects[0].Stacks != 1 {
		t.Fatalf("expected ExpireDecayOne to decay 2 -> 1 stack, got %+v", eng.units[u].Effects)
	}
}

func TestS01MotionKnockbackWallStunAirSlamKnockdownTechRollAndPullSum(t *testing.T) {
	eng := NewEngine()
	statics := world.NewStaticMap(world.StaticObstacle{
		ID: "wall", Kind: world.ObstacleBox, X: 250, Y: -200, MaxX: 350, MaxY: 200,
	})
	eng.SetStaticMap(statics)

	caster := world.ID{Number: 1}
	target := world.ID{Number: 2}
	eng.UpsertUnit(caster, world.Point{X: 0, Y: 0}, 1000, 50, 0)
	eng.UpsertUnit(target, world.Point{X: 150, Y: 0}, 1000, 50, 0)
	eng.SetUnitKind(target, UnitKindNormalMonster)
	eng.units[target].Mounted = true
	now := time.Unix(1700105000, 0).UTC()

	// 1. Knockback hits wall -> OnWallCollide triggers Wall-Slam Stun!
	_, _ = eng.ApplyEffectDef(caster, target, EffectDef{
		EffectID: "kb_wall", DurationType: DurationTimed, Duration: 500 * time.Millisecond, Preset: PresetKnockback,
		Motion: &MotionDef{Type: MotionKnockback, DirMode: MotionDirAwayFromSource, SpeedCmPerSec: 1200, DistanceCm: 400, StopOnWall: true},
		Triggers: []EffectTriggerDef{{
			Event:  TriggerOnWallCollide,
			Target: TriggerTargetSelf,
			InlineSubEffects: []EffectDef{{
				EffectID: "wall_stun", DurationType: DurationTimed, Duration: 2 * time.Second, Preset: PresetStun,
			}},
		}},
	}, now)
	eng.TickGAS(now.Add(50 * time.Millisecond))
	eng.TickGAS(now.Add(150 * time.Millisecond))
	if !eng.units[target].Tags.HasTag(TagStateStunned) {
		t.Fatalf("expected OnWallCollide to apply Wall-Slam Stun")
	}

	// 2. Knockup (Airborne) -> AirSlam (击落) -> OnLand applies Knockdown + NoJump + Dismount -> TechRoll!
	t1 := now.Add(3 * time.Second)
	eng.UpdateUnitPositionAt(target, world.Point{X: 0, Y: 0}, 0, false, t1)
	_, _ = eng.ApplyEffectDef(caster, target, EffectDef{
		EffectID: "knockup", DurationType: DurationTimed, Duration: 2 * time.Second, Preset: PresetKnockup,
		Motion: &MotionDef{Type: MotionAirborne, InitVelZCmSec: 900, GravityCmPerSec: 1800, OverlapPolicy: MotionOverlapExtend},
	}, t1)
	eng.TickGAS(t1.Add(100 * time.Millisecond))
	if eng.units[target].Z <= 0 {
		t.Fatalf("expected target airborne with Z>0, got Z=%d", eng.units[target].Z)
	}
	// AirSlam interrupts Airborne and slams target down -> OnLand applies Knockdown + NoJump!
	_, _ = eng.ApplyEffectDef(caster, target, EffectDef{
		EffectID: "air_slam", DurationType: DurationTimed, Duration: time.Second, Preset: PresetAirSlam,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 50, Dismount: true},
		Motion:    &MotionDef{Type: MotionSlamDown, InitVelZCmSec: -2500},
		Triggers: []EffectTriggerDef{{
			Event:  TriggerOnLand,
			Target: TriggerTargetSelf,
			InlineSubEffects: []EffectDef{
				{EffectID: "kd", DurationType: DurationTimed, Duration: 2 * time.Second, Preset: PresetKnockdown, Motion: &MotionDef{Type: MotionKnockdown}},
				{EffectID: "nojump", DurationType: DurationTimed, Duration: 5 * time.Second, Preset: PresetNoJump},
			},
		}},
	}, t1.Add(150*time.Millisecond))
	if eng.units[target].Mounted {
		t.Fatalf("expected target dismounted by AirSlam")
	}
	eng.TickGAS(t1.Add(250 * time.Millisecond))
	if !eng.units[target].Tags.HasTag(TagStateKnockdown) || !eng.units[target].State.HasAction(ActionNoJump) {
		t.Fatalf("expected Knockdown + NoJump after AirSlam landing")
	}

	// TechRoll cancels Knockdown and grants 0.4s Invulnerability!
	if _, err := eng.PerformAction(target, ActionInput{Type: ActionInputTechRoll}, t1.Add(300*time.Millisecond)); err != nil {
		t.Fatalf("TechRoll failed: %v", err)
	}
	if eng.units[target].Tags.HasTag(TagStateKnockdown) || !eng.units[target].State.HasDefense(DefenseInvulnerable) {
		t.Fatalf("expected TechRoll to clear Knockdown and grant brief invulnerability")
	}
}

func TestS01ParryContinuousDeflectKiPulseChaosSkillModifierInputBufferGuardLinkAndRecursionGuard(t *testing.T) {
	eng := NewEngine()
	hero := world.ID{Number: 1}
	tank := world.ID{Number: 2}
	enemy := world.ID{Number: 3}

	eng.UpsertUnit(hero, world.Point{X: 0, Y: 0}, 1000, 100, 0)
	eng.SetUnitFaction(hero, FactionDawn)
	eng.SetUnitYaw(hero, 0) // facing +X

	eng.UpsertUnit(tank, world.Point{X: 50, Y: 50}, 2000, 40, 0)
	eng.SetUnitFaction(tank, FactionDawn)

	eng.UpsertUnit(enemy, world.Point{X: 150, Y: 0}, 1000, 100, 0)
	eng.SetUnitFaction(enemy, FactionEmber)
	eng.SetUnitYaw(enemy, 0) // also facing +X -> hero at X=0 is BEHIND enemy!

	now := time.Unix(1700106000, 0).UTC()

	// 1. Continuous Parry (打铁): 0 damage, damages attacker's Poise, resets Parry CD for 2nd consecutive deflect!
	if _, err := eng.PerformAction(hero, ActionInput{Type: ActionInputParry, ClientRTT: 80 * time.Millisecond}, now); err != nil {
		t.Fatalf("parry 1 failed: %v", err)
	}
	_, _ = eng.ApplyEffectDef(enemy, hero, EffectDef{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, AttackForm: AttackFormNormal, BaseValue: 100},
	}, now.Add(50*time.Millisecond))
	if hp, _, _, _ := eng.UnitStatus(hero); hp != 1000 {
		t.Fatalf("expected 0 damage on Perfect Parry, got hp=%d", hp)
	}
	if eng.units[enemy].Resources.Poise != 0 || !eng.units[enemy].Tags.HasTag(TagStatusExecutable) {
		t.Fatalf("expected parry counter to break enemy poise and grant status.executable, poise=%d", eng.units[enemy].Resources.Poise)
	}
	// Parry CD immediately reset -> can perform 2nd Parry right away (continuous 打铁)!
	if _, err := eng.PerformAction(hero, ActionInput{Type: ActionInputParry}, now.Add(80*time.Millisecond)); err != nil {
		t.Fatalf("expected continuous 2nd Parry without cooldown lock, got %v", err)
	}
	// Sweep attack bypassed when airborne (Z > 0)!
	eng.units[hero].Z = 120
	_, _ = eng.ApplyEffectDef(enemy, hero, EffectDef{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, AttackForm: AttackFormSweep, BaseValue: 100},
	}, now.Add(100*time.Millisecond))
	if hp, _, _, _ := eng.UnitStatus(hero); hp != 1000 {
		t.Fatalf("expected airborne hero to evade AttackFormSweep, got hp=%d", hp)
	}
	eng.units[hero].Z = 0

	// 2. Ki Pulse (残心) + ZonePurge
	eng.units[hero].Resources.Stamina = 100
	if !eng.units[hero].Resources.SpendStamina(40, true, now.Add(200*time.Millisecond)) {
		t.Fatalf("spend stamina failed")
	}
	kpOut, err := eng.PerformAction(hero, ActionInput{Type: ActionInputKiPulse}, now.Add(800*time.Millisecond))
	if err != nil || !kpOut.ZonePurged || kpOut.StaminaRestored < 25 {
		t.Fatalf("expected Ki Pulse to restore ~70%%+ stamina and purge zone, got %+v err=%v", kpOut, err)
	}

	// 3. TagReaction: Nioh Chaos (2 distinct debuff.element.* -> Confusion)
	eng.RegisterReaction(TagReactionDef{
		ReactionID:           "rx_chaos",
		Name:                 "Chaos",
		TriggerType:          ReactionTriggerUnitTags,
		RequireDistinctPref:  TagDebuffElementPrefix,
		RequireDistinctCount: 2,
		ICD:                  10 * time.Second,
		ResultEffect: &EffectDef{
			EffectID: "ef_chaos", DurationType: DurationTimed, Duration: 8 * time.Second, Preset: PresetConfusion,
		},
	})
	tRx := now.Add(2 * time.Second)
	_, _ = eng.ApplyEffectDef(hero, enemy, EffectDef{EffectID: "burn_el", DurationType: DurationTimed, Duration: 5 * time.Second, GrantedTags: []GameplayTag{TagDebuffElementFire}}, tRx)
	_, _ = eng.ApplyEffectDef(hero, enemy, EffectDef{EffectID: "shock_el", DurationType: DurationTimed, Duration: 5 * time.Second, GrantedTags: []GameplayTag{TagDebuffElementLightning}}, tRx)
	if !eng.units[enemy].Tags.HasTag(TagDebuffConfusion) || eng.units[enemy].Attrs.Get(AttrStaminaRegenBps) != 0 {
		t.Fatalf("expected Chaos reaction triggered with halted regen")
	}

	// 4. SkillModifier + SkillOverride + 200ms InputBuffer + Backstab bypassing Block + GuardLink
	eng.RegisterSkill(SkillDef{
		SkillID:          101,
		Name:             "QuickSlash",
		RangeCm:          300,
		Cooldown:         2 * time.Second,
		RecoveryDuration: 300 * time.Millisecond,
		CancelWindow:     150 * time.Millisecond,
		AllowBackstab:    true,
		HitEffects: []EffectDef{{
			DurationType: DurationInstant, Hostile: true,
			InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 100},
		}},
	})
	eng.RegisterSkill(SkillDef{
		SkillID:  102,
		Name:     "FollowUp",
		RangeCm:  300,
		Cooldown: time.Second,
		HitEffects: []EffectDef{{
			DurationType: DurationInstant, Hostile: true,
			InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 50},
		}},
	})
	_ = eng.LearnSkill(hero, 101)
	_ = eng.LearnSkill(hero, 102)
	_ = eng.SelectTarget(hero, enemy)

	// Talent dynamically boosts QuickSlash range +200cm and appends Slow!
	_, _ = eng.ApplyEffectDef(hero, hero, EffectDef{
		EffectID: "talent_boost", DurationType: DurationInfinite,
		SkillModifiers: []SkillModifierDef{{
			TargetSkillID: 101, RangeDeltaCm: 200, CooldownDeltaMs: -1000,
			ExtraHitEffects: []EffectDef{{
				EffectID: "mod_slow", DurationType: DurationTimed, Duration: 3 * time.Second, Preset: PresetSlow,
				AttrModifiers: []AttrModifierDef{{Attr: AttrMoveSpeed, Op: AttrOpSlowMax, Value: 4000}},
			}},
		}},
	}, tRx)

	// GuardLink: tank redirects 50% of enemy damage? Let's test tank protecting hero!
	_, _ = eng.ApplyEffectDef(tank, hero, EffectDef{
		EffectID: "guard_link", DurationType: DurationTimed, Duration: 10 * time.Second, Preset: PresetGuardLink,
		GuardLink: &GuardLinkDef{RedirectRatioBps: 5000, MaxRangeCm: 500},
	}, tRx)
	_, _ = eng.ApplyEffectDef(enemy, hero, EffectDef{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 100}, // 100+100=200 -> 100 hero, 100 tank
	}, tRx.Add(500*time.Millisecond))
	heroHP, _, _, _ := eng.UnitStatus(hero)
	tankHP, _, _, _ := eng.UnitStatus(tank)
	if heroHP != 900 || tankHP != 1900 {
		t.Fatalf("expected GuardLink 50%% split (hero 900, tank 1900), got hero=%d tank=%d", heroHP, tankHP)
	}

	// Enemy blocks facing +X; hero stands behind at X=0 -> Backstab bypasses block & applies 130% bonus + Talent ExtraHit Slow!
	eng.DispelByTag(enemy, TagStateBroken)
	eng.DispelByTag(enemy, TagDebuffConfusion)
	_, _ = eng.PerformAction(enemy, ActionInput{Type: ActionInputBlockStart}, tRx.Add(600*time.Millisecond))
	tCast := tRx.Add(700 * time.Millisecond)
	rBack, err := eng.BeginCast(hero, 101, "bs-1", 0, tCast)
	if err != nil || rBack == nil || rBack.Damage != 260 { // (100+100)*1.3 = 260 (bypassed block!)
		t.Fatalf("expected backstab damage 260 bypassing front block, got res=%+v err=%v", rBack, err)
	}
	if !eng.units[enemy].Tags.HasTag(TagStateSlowed) {
		t.Fatalf("expected SkillModifier ExtraHit slow applied on enemy")
	}

	// 200ms InputBuffer: queue FollowUp during Recovery before CancelWindow -> auto-fires at CancelWindow!
	if _, err := eng.BeginCast(hero, 102, "buf-follow", 0, tCast.Add(50*time.Millisecond)); !errors.Is(err, ErrAlreadyCasting) {
		t.Fatalf("expected ErrAlreadyCasting while buffering, got %v", err)
	}
	impacts := eng.TickGAS(tCast.Add(160 * time.Millisecond))
	if len(impacts) != 1 || impacts[0].SkillID != 102 {
		t.Fatalf("expected buffered FollowUp auto-executed at CancelWindow, got %+v", impacts)
	}

	// 5. Interrupt + SchoolLockout
	eng.RegisterSkill(SkillDef{
		SkillID: 201, Name: "FireCast", School: SchoolFire, RangeCm: 600, WindupDuration: 500 * time.Millisecond, InterruptibleByCC: true,
		HitEffects: []EffectDef{{DurationType: DurationInstant, Hostile: true, InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: 100}}},
	})
	_ = eng.LearnSkill(enemy, 201)
	_ = eng.SelectTarget(enemy, hero)
	// Hero equips interrupt-punish passive: OnInterruptSuccess -> Lock Fire school 4s!
	_, _ = eng.ApplyEffectDef(hero, hero, EffectDef{
		EffectID: "interrupt_punish", DurationType: DurationInfinite,
		Triggers: []EffectTriggerDef{{
			Event: TriggerOnInterruptSuccess, Target: TriggerTargetVictim,
			InlineSubEffects: []EffectDef{{
				DurationType: DurationInstant,
				InstantOp:    &InstantOpDef{Kind: InstantOpSchoolLockout, LockoutSchool: SchoolFire, LockoutDuration: 4 * time.Second},
			}},
		}},
	}, tCast.Add(200*time.Millisecond))
	tInt := tCast.Add(300 * time.Millisecond)
	_, _ = eng.BeginCast(enemy, 201, "enemy-fire-1", 0, tInt)
	intOut, _ := eng.ApplyEffectDef(hero, enemy, EffectDef{
		EffectID: "kick", DurationType: DurationTimed, Duration: 200 * time.Millisecond, ActionFlags: ActionBreakChannel,
	}, tInt.Add(100*time.Millisecond))
	if !intOut.Interrupted {
		t.Fatalf("expected enemy FireCast interrupted")
	}
	if _, err := eng.BeginCast(enemy, 201, "enemy-fire-2", 0, tInt.Add(500*time.Millisecond)); !errors.Is(err, ErrSchoolLocked) {
		t.Fatalf("expected ErrSchoolLocked for 4s after Fire interrupt, got %v", err)
	}

	// 6. Trigger recursion depth guard (MaxTriggerDepth = 8) & noReflect anti-loop!
	thorns := EffectDef{
		EffectID: "thorns", DurationType: DurationTimed, Duration: 10 * time.Second,
		Triggers: []EffectTriggerDef{{
			Event: TriggerOnTakeDamage, Target: TriggerTargetAttacker,
			InlineSubEffects: []EffectDef{{
				DurationType: DurationInstant, Hostile: true,
				InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 10, NoReflect: true},
			}},
		}},
	}
	tLoop := tInt.Add(5 * time.Second)
	eng.units[hero].Stats.CurrentHP = 1000
	eng.units[enemy].Stats.CurrentHP = 1000
	_, _ = eng.ApplyEffectDef(hero, hero, thorns, tLoop)
	_, _ = eng.ApplyEffectDef(enemy, enemy, thorns, tLoop)
	// Hero hits Enemy -> Enemy thorns hits Hero ONCE -> Hero thorns skips because NoReflect=true (no infinite loop!).
	_, _ = eng.ApplyEffectDef(hero, enemy, EffectDef{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 20},
	}, tLoop)
	if hHP, _, _, _ := eng.UnitStatus(hero); hHP <= 0 || math.Abs(float64(1000-hHP)) > 300 {
		t.Fatalf("expected thorns to fire once without infinite reflect loop, heroHP=%d", hHP)
	}
}

func TestS01AttackFormCountersAndAttrRounding(t *testing.T) {
	eng := NewEngine()
	hero := world.ID{Number: 1}
	boss := world.ID{Number: 100, NPC: true}
	eng.UpsertUnit(hero, world.Point{X: 0, Y: 0}, 1000, 100, 0)
	eng.SetUnitFaction(hero, FactionDawn)
	eng.UpsertUnit(boss, world.Point{X: 150, Y: 0}, 5000, 95, 0)
	eng.SetUnitFaction(boss, FactionHostile)

	now := time.Unix(1700108000, 0).UTC()

	// 1. AttrPipeline IEEE-754 rounding: 100 * 1.3 = 130 (not truncated to 129).
	_, _ = eng.ApplyEffectDef(hero, hero, EffectDef{
		EffectID: "pct_mul_test", DurationType: DurationTimed, Duration: 5 * time.Second,
		AttrModifiers: []AttrModifierDef{{Attr: AttrAttack, Op: AttrOpPctMul, Value: 13000}},
	}, now)
	if atk := eng.units[hero].Attrs.Get(AttrAttack); atk != 130 {
		t.Fatalf("expected rounded attack 130, got %d", atk)
	}

	// 2. CounterThrust (识破) counters AttackFormThrust -> 0 damage & heavy poise shred on boss.
	eng.units[boss].Resources.Poise = 200
	if _, err := eng.PerformAction(hero, ActionInput{Type: ActionInputCounterThrust}, now); err != nil {
		t.Fatalf("counter thrust failed: %v", err)
	}
	_, _ = eng.ApplyEffectDef(boss, hero, EffectDef{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, AttackForm: AttackFormThrust, BaseValue: 150},
	}, now.Add(50*time.Millisecond))
	if hp, _, _, _ := eng.UnitStatus(hero); hp != 1000 {
		t.Fatalf("expected 0 damage when CounterThrust counters Thrust, got hp=%d", hp)
	}
	if eng.units[boss].Resources.Poise != 0 || !eng.units[boss].Tags.HasTag(TagStatusExecutable) {
		t.Fatalf("expected CounterThrust to break boss poise, poise=%d", eng.units[boss].Resources.Poise)
	}

	// 3. CounterSweep (踩头) counters AttackFormSweep -> 0 damage & heavy poise shred.
	t2 := now.Add(5 * time.Second)
	eng.units[boss].Resources.Poise = 200
	if _, err := eng.PerformAction(hero, ActionInput{Type: ActionInputCounterSweep}, t2); err != nil {
		t.Fatalf("counter sweep failed: %v", err)
	}
	_, _ = eng.ApplyEffectDef(boss, hero, EffectDef{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, AttackForm: AttackFormSweep, BaseValue: 150},
	}, t2.Add(50*time.Millisecond))
	if hp, _, _, _ := eng.UnitStatus(hero); hp != 1000 || eng.units[boss].Resources.Poise != 0 {
		t.Fatalf("expected CounterSweep to negate Sweep and break poise, hp=%d poise=%d", hp, eng.units[boss].Resources.Poise)
	}

	// 4. CounterBurst (妖反) interrupts Boss AttackFormBurst windup & breaks poise!
	t3 := t2.Add(5 * time.Second)
	eng.units[boss].Resources.Poise = 250
	eng.RegisterSkill(SkillDef{
		SkillID: 900, Name: "BossRedBurst", AttackForm: AttackFormBurst, RangeCm: 500, WindupDuration: 600 * time.Millisecond,
		HitEffects: []EffectDef{{DurationType: DurationInstant, Hostile: true, InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 400}}},
	})
	_ = eng.LearnSkill(boss, 900)
	_ = eng.SelectTarget(boss, hero)
	_ = eng.SelectTarget(hero, boss)
	if _, err := eng.BeginCast(boss, 900, "boss-burst-1", 0, t3); err != nil {
		t.Fatalf("begin boss burst: %v", err)
	}
	if _, err := eng.PerformAction(hero, ActionInput{Type: ActionInputCounterBurst}, t3.Add(150*time.Millisecond)); err != nil {
		t.Fatalf("counter burst failed: %v", err)
	}
	if eng.units[boss].ActiveCast != nil {
		t.Fatalf("expected CounterBurst to interrupt BossRedBurst windup")
	}
	if eng.units[boss].Resources.Poise != 0 {
		t.Fatalf("expected CounterBurst to shred boss poise to 0, got %d", eng.units[boss].Resources.Poise)
	}
}
