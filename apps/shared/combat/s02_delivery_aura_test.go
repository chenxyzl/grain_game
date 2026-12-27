package combat

import (
	"math"
	"testing"
	"time"

	"grain_game/apps/shared/world"
)

func TestS02DeliveryAOECap10SplitGazeChainAndZoneReaction(t *testing.T) {
	eng := NewEngine()
	caster := world.ID{Number: 1}
	eng.UpsertUnit(caster, world.Point{X: 0, Y: 0}, 1000, 100, 0)
	eng.SetUnitFaction(caster, FactionDawn)

	// 1. Spawn 15 enemies inside radius 500 -> DefaultAOEMaxTargets caps at 10!
	for i := uint64(10); i < 25; i++ {
		eid := world.ID{Number: i, NPC: true}
		eng.UpsertUnit(eid, world.Point{X: int32((i - 9) * 20), Y: 0}, 1000, 20, 0)
		eng.SetUnitFaction(eid, FactionHostile)
	}
	now := time.Unix(1700200000, 0).UTC()
	out, err := eng.ExecuteDelivery(caster, world.Point{X: 0, Y: 0}, 0, DeliveryDef{
		Type:     DeliveryCircleAOE,
		RadiusCm: 500,
		Filter:   TargetFilter{Relation: FilterEnemy}, // MaxTargets=0 -> defaults to 10
	}, []EffectDef{{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: 100, FixedDamage: true},
	}}, now)
	if err != nil || len(out.HitTargets) != DefaultAOEMaxTargets {
		t.Fatalf("expected AOE capped at %d targets, got %d (err=%v)", DefaultAOEMaxTargets, len(out.HitTargets), err)
	}

	// 2. SplitDamage (集合分摊): 400 damage split across 4 enemies = 100 each!
	eng2 := NewEngine()
	c2 := world.ID{Number: 1}
	eng2.UpsertUnit(c2, world.Point{X: 0, Y: 0}, 1000, 0, 0)
	eng2.SetUnitFaction(c2, FactionHostile)
	for i := uint64(1); i <= 4; i++ {
		pid := world.ID{Number: 100 + i}
		eng2.UpsertUnit(pid, world.Point{X: int32(i * 50), Y: 0}, 1000, 10, 0)
		eng2.SetUnitFaction(pid, FactionDawn)
	}
	_, err = eng2.ExecuteDelivery(c2, world.Point{X: 0, Y: 0}, 0, DeliveryDef{
		Type: DeliveryCircleAOE, RadiusCm: 500, SplitDamage: true,
		Filter: TargetFilter{Relation: FilterEnemy},
	}, []EffectDef{{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: 400, FixedDamage: true},
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	for i := uint64(1); i <= 4; i++ {
		if hp, _, _, _ := eng2.UnitStatus(world.ID{Number: 100 + i}); hp != 900 {
			t.Fatalf("expected 400 split across 4 = 100 dmg (hp=900), got hp=%d", hp)
		}
	}

	// 3. FF14 Gaze (看眼朝向判定): facing Boss -> petrified; turning back -> completely evaded!
	pFacing := world.ID{Number: 101}
	pTurned := world.ID{Number: 102}
	eng2.SetUnitYaw(pFacing, math.Pi) // facing -X toward Boss at (0,0)
	eng2.SetUnitYaw(pTurned, 0)       // facing +X away from Boss at (0,0)
	gazeOut, err := eng2.ExecuteDelivery(c2, world.Point{X: 0, Y: 0}, 0, DeliveryDef{
		Type: DeliveryCircleAOE, RadiusCm: 500,
		Filter: TargetFilter{Relation: FilterEnemy, RequireTargetFacingSource: true},
	}, []EffectDef{{
		EffectID: "gaze_petrify", DurationType: DurationTimed, Duration: 3 * time.Second, Preset: PresetPetrify,
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !eng2.units[pFacing].Tags.HasTag(TagStatePetrified) {
		t.Fatalf("expected facing player petrified by Gaze, hit=%+v", gazeOut.HitTargets)
	}
	if eng2.units[pTurned].Tags.HasTag(TagStatePetrified) {
		t.Fatalf("expected turned-away player to dodge Gaze")
	}

	// 4. DeliveryChain: jumps across 3 chained targets within jump range.
	chainOut, err := eng2.ExecuteDelivery(c2, world.Point{X: 0, Y: 0}, 0, DeliveryDef{
		Type: DeliveryChain, MaxJumps: 3, JumpRangeCm: 200,
		Filter: TargetFilter{Relation: FilterEnemy},
	}, []EffectDef{{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolLightning, BaseValue: 50, FixedDamage: true},
	}}, now)
	if err != nil || len(chainOut.HitTargets) != 3 {
		t.Fatalf("expected 3 chain jumps, got %d (err=%v)", len(chainOut.HitTargets), err)
	}

	// 5. GW2 Zone × Delivery 领域联携:
	// (a) Projectile arrow passing through Fire Field appends Burn!
	// (b) Blast Finisher inside Smoke Field grants Group Stealth to allies!
	eng3 := NewEngine()
	mage := world.ID{Number: 1}
	archer := world.ID{Number: 2}
	enemy := world.ID{Number: 3}
	eng3.UpsertUnit(mage, world.Point{X: 0, Y: 0}, 1000, 50, 0)
	eng3.SetUnitFaction(mage, FactionDawn)
	eng3.UpsertUnit(archer, world.Point{X: 50, Y: 0}, 1000, 50, 0)
	eng3.SetUnitFaction(archer, FactionDawn)
	eng3.UpsertUnit(enemy, world.Point{X: 400, Y: 0}, 1000, 50, 0)
	eng3.SetUnitFaction(enemy, FactionEmber)

	eng3.RegisterReaction(TagReactionDef{
		ReactionID:          "rx_fire_arrow",
		TriggerType:         ReactionTriggerZoneDelivery,
		ZoneFieldTag:        TagFieldFire,
		DeliveryFinisherTag: TagFinisherProjectile,
		AppendHitEffects: []EffectDef{{
			EffectID: "fire_arrow_burn", DurationType: DurationTimed, Duration: 4 * time.Second,
			GrantedTags: []GameplayTag{TagDebuffBurn}, Hostile: true,
		}},
	})
	eng3.RegisterReaction(TagReactionDef{
		ReactionID:          "rx_smoke_stealth",
		TriggerType:         ReactionTriggerZoneDelivery,
		ZoneFieldTag:        TagFieldSmoke,
		DeliveryFinisherTag: TagFinisherBlast,
		ResultEffect: &EffectDef{
			EffectID: "group_stealth", DurationType: DurationTimed, Duration: 3 * time.Second, Preset: PresetStealth,
		},
	})

	// Mage lays Fire Field at (200,0) & Smoke Field at (0,0)
	_, _ = eng3.ExecuteDelivery(mage, world.Point{X: 200, Y: 0}, 0, DeliveryDef{
		Type: DeliveryGroundZone, RadiusCm: 100, Duration: 5 * time.Second, FieldTags: []GameplayTag{TagFieldFire},
	}, nil, now)
	_, _ = eng3.ExecuteDelivery(mage, world.Point{X: 0, Y: 0}, 0, DeliveryDef{
		Type: DeliveryGroundZone, RadiusCm: 150, Duration: 5 * time.Second, FieldTags: []GameplayTag{TagFieldSmoke},
	}, nil, now)

	// Archer shoots arrow from (50,0) toward +X through Fire Field -> hits enemy at (400,0) with Burn!
	_, _ = eng3.ExecuteDelivery(archer, world.Point{X: 50, Y: 0}, 0, DeliveryDef{
		Type: DeliveryProjectile, SpeedCmPerSec: 1500, LengthCm: 600, RadiusCm: 60,
		Interceptable: true, FinisherTag: TagFinisherProjectile,
		Filter: TargetFilter{Relation: FilterEnemy},
	}, []EffectDef{{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolPhysical, BaseValue: 60, FixedDamage: true},
	}}, now)
	for step := 1; step <= 8; step++ {
		eng3.TickGAS(now.Add(time.Duration(step*50) * time.Millisecond))
	}
	if !eng3.units[enemy].Tags.HasTag(TagDebuffBurn) {
		t.Fatalf("expected arrow passing through Fire Field to apply Burn via GW2 Zone×Delivery reaction")
	}

	// Mage casts Blast Finisher inside Smoke Field -> both Mage and Archer gain Stealth!
	_, _ = eng3.ExecuteDelivery(mage, world.Point{X: 0, Y: 0}, 0, DeliveryDef{
		Type: DeliveryCircleAOE, RadiusCm: 150, FinisherTag: TagFinisherBlast,
		Filter: TargetFilter{Relation: FilterEnemy},
	}, nil, now.Add(500*time.Millisecond))
	if !eng3.units[mage].State.HasDefense(DefenseStealth) || !eng3.units[archer].State.HasDefense(DefenseStealth) {
		t.Fatalf("expected Smoke Field × Blast Finisher to grant Group Stealth to allies")
	}
}

func TestS02ProjectileInterceptReflectObstacleTetherAndKiPulsePurge(t *testing.T) {
	eng := NewEngine()
	a := world.ID{Number: 1}
	b := world.ID{Number: 2}
	tank := world.ID{Number: 3}
	eng.UpsertUnit(a, world.Point{X: 0, Y: 0}, 1000, 50, 0)
	eng.SetUnitFaction(a, FactionDawn)
	eng.UpsertUnit(b, world.Point{X: 400, Y: 0}, 1000, 50, 0)
	eng.SetUnitFaction(b, FactionEmber)
	eng.UpsertUnit(tank, world.Point{X: 200, Y: 200}, 2000, 40, 0)
	eng.SetUnitFaction(tank, FactionDawn)

	now := time.Unix(1700201000, 0).UTC()

	// 1. Projectile Reflect (斗转星移): B shoots at A, A reflects projectile back to hit B!
	_, _ = eng.ExecuteDelivery(b, world.Point{X: 400, Y: 0}, math.Pi, DeliveryDef{
		Type: DeliveryProjectile, SpeedCmPerSec: 1000, LengthCm: 600, RadiusCm: 60, Interceptable: true,
		Filter: TargetFilter{Relation: FilterEnemy},
	}, []EffectDef{{
		DurationType: DurationInstant, Hostile: true,
		InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: 120, FixedDamage: true},
	}}, now)
	eng.TickGAS(now.Add(150 * time.Millisecond)) // projectile moves to ~X=250
	reflected := eng.InterceptProjectiles(a, world.Point{X: 200, Y: 0}, 150, true, now.Add(150*time.Millisecond))
	if reflected != 1 {
		t.Fatalf("expected 1 projectile reflected, got %d", reflected)
	}
	for s := 4; s <= 12; s++ {
		eng.TickGAS(now.Add(time.Duration(s*50) * time.Millisecond))
	}
	if hpB, _, _, _ := eng.UnitStatus(b); hpB != 880 {
		t.Fatalf("expected reflected projectile to hit original caster B (hp=880), got hp=%d", hpB)
	}

	// 2. SpawnObstacle (冰墙): blocks movement/projectiles until destroyed!
	obsOut, _ := eng.ExecuteDelivery(a, world.Point{X: 200, Y: 0}, 0, DeliveryDef{
		Type: DeliveryObstacle, RadiusCm: 80, ObstacleMaxHP: 200, Duration: 10 * time.Second,
	}, nil, now.Add(time.Second))
	if !eng.isSegmentWallBlocked(world.Point{X: 0, Y: 0}, world.Point{X: 400, Y: 0}) {
		t.Fatalf("expected SpawnObstacle ice wall to block segment")
	}
	if !eng.DamageObstacle(obsOut.ObstacleID, 250) {
		t.Fatalf("expected ice wall destroyed at 0 HP")
	}
	if eng.isSegmentWallBlocked(world.Point{X: 0, Y: 0}, world.Point{X: 400, Y: 0}) {
		t.Fatalf("expected path clear after ice wall destroyed")
	}

	// 3. FF14 Tether: tank intercepts tether by walking across line, then breaks tether by pulling past BreakDistanceCm!
	tTether := now.Add(2 * time.Second)
	eng.CreateTether(b, a, TetherDef{
		TetherID: "boss_tether", BreakDistanceCm: 500, Duration: 5 * time.Second,
		Interceptable: true, InterceptRadiusCm: 80,
		OnBreakEffects: []EffectDef{{
			EffectID: "tether_broken_buff", DurationType: DurationTimed, Duration: 3 * time.Second,
			GrantedTags: []GameplayTag{TagBuffBattleCry},
		}},
	}, tTether)
	// Tank walks onto the line (200, 0) -> intercepts tether from A!
	eng.UpdateUnitPositionAt(tank, world.Point{X: 200, Y: 0}, 0, false, tTether.Add(50*time.Millisecond))
	eng.TickGAS(tTether.Add(100 * time.Millisecond))
	if len(eng.tethers) != 1 || eng.tethers[0].TargetID != tank {
		t.Fatalf("expected tank to intercept tether, got %+v", eng.tethers)
	}
	// Tank runs to (-200, 0): distance to B(400,0) = 600 >= 500 -> breaks tether cleanly!
	eng.UpdateUnitPositionAt(tank, world.Point{X: -200, Y: 0}, 0, false, tTether.Add(150*time.Millisecond))
	eng.TickGAS(tTether.Add(200 * time.Millisecond))
	if len(eng.tethers) != 0 || !eng.units[tank].Tags.HasTag(TagBuffBattleCry) {
		t.Fatalf("expected tether broken cleanly at 600cm with OnBreakEffect applied")
	}

	// 4. KiPulse purges corrupt GroundZone (仁王常世祓除)
	tZone := tTether.Add(time.Second)
	_, _ = eng.ExecuteDelivery(b, world.Point{X: 50, Y: 0}, 0, DeliveryDef{
		Type: DeliveryGroundZone, RadiusCm: 150, Duration: 10 * time.Second, FieldTags: []GameplayTag{TagZoneCorrupt},
	}, nil, tZone)
	if len(eng.zones) != 1 {
		t.Fatalf("expected 1 corrupt zone active")
	}
	eng.units[a].Resources.Stamina = 100
	eng.units[a].Resources.SpendStamina(30, true, tZone)
	if _, err := eng.PerformAction(a, ActionInput{Type: ActionInputKiPulse}, tZone.Add(300*time.Millisecond)); err != nil {
		t.Fatalf("ki pulse failed: %v", err)
	}
	if len(eng.zones) != 0 {
		t.Fatalf("expected KiPulse to purge corrupt GroundZone, remaining=%d", len(eng.zones))
	}
}

func TestS02AuraPartyShortCircuitLingerSeamlessPromotionOwnerDeathSyncScopeAndSnapshot(t *testing.T) {
	eng := NewEngine()
	pal3 := world.ID{Number: 1}
	pal5 := world.ID{Number: 2}
	ally := world.ID{Number: 3}
	bystander := world.ID{Number: 4}

	eng.UpsertUnit(pal3, world.Point{X: 0, Y: 0}, 1000, 50, 20)
	eng.SetUnitFaction(pal3, FactionDawn)
	eng.UpsertUnit(pal5, world.Point{X: 0, Y: 0}, 1000, 50, 20)
	eng.SetUnitFaction(pal5, FactionDawn)
	eng.UpsertUnit(ally, world.Point{X: 200, Y: 0}, 1000, 50, 20)
	eng.SetUnitFaction(ally, FactionDawn)
	eng.UpsertUnit(bystander, world.Point{X: 200, Y: 50}, 1000, 50, 20)
	eng.SetUnitFaction(bystander, FactionDawn)

	// Party: pal3, pal5, ally (bystander is NOT in party!)
	party := []world.ID{pal3, pal5, ally}
	eng.SetPartyMembers(pal3, party)
	eng.SetPartyMembers(pal5, party)
	eng.SetPartyMembers(ally, party)

	eng.RegisterAura(AuraDef{
		AuraID: 6001, AuraGroup: "aura.guard", RadiusCm: 500,
		ScanInterval: 250 * time.Millisecond, LingerDuration: 500 * time.Millisecond,
		IncludeSelf: true, Filter: TargetFilter{Relation: FilterParty},
		DisableOnOwnerDead: true, DisableOnBreak: true,
		ChildEffect: &EffectDef{
			MagnitudePriority: 3, SyncScope: SyncScopeTargetAndParty,
			AttrModifiers: []AttrModifierDef{{Attr: AttrDefense, Op: AttrOpFlatAdd, Value: 30}},
		},
	})
	eng.RegisterAura(AuraDef{
		AuraID: 6002, AuraGroup: "aura.guard", RadiusCm: 500,
		ScanInterval: 250 * time.Millisecond, LingerDuration: 500 * time.Millisecond,
		IncludeSelf: true, Filter: TargetFilter{Relation: FilterParty},
		DisableOnOwnerDead: true, DisableOnBreak: true,
		ChildEffect: &EffectDef{
			MagnitudePriority: 5, SyncScope: SyncScopeTargetAndParty,
			AttrModifiers: []AttrModifierDef{{Attr: AttrDefense, Op: AttrOpFlatAdd, Value: 60}},
		},
	})

	now := time.Unix(1700202000, 0).UTC()

	// 1. Mount Lv3 aura on pal3 -> party short-circuit O(N) scan (0 spatial scans!), bystander excluded!
	_, _ = eng.ApplyEffectDef(pal3, pal3, EffectDef{EffectID: "host_aura_3", DurationType: DurationInfinite, AuraID: 6001, SyncScope: SyncScopeAOIAll}, now)
	partyScans, spatialScans := eng.AuraScanStats()
	if partyScans == 0 || spatialScans != 0 {
		t.Fatalf("expected party short-circuit scan (party=%d, spatial=%d)", partyScans, spatialScans)
	}
	if def := eng.units[ally].Attrs.Get(AttrDefense); def != 50 { // 20 + 30
		t.Fatalf("expected ally defense 50 from Lv3 aura, got %d", def)
	}
	if def := eng.units[bystander].Attrs.Get(AttrDefense); def != 20 {
		t.Fatalf("expected non-party bystander unaffected, got %d", def)
	}

	// 2. Mount Lv5 aura on pal5 -> suppresses Lv3 (ally defense 20+60=80).
	_, _ = eng.ApplyEffectDef(pal5, pal5, EffectDef{EffectID: "host_aura_5", DurationType: DurationInfinite, AuraID: 6002, SyncScope: SyncScopeAOIAll}, now)
	if def := eng.units[ally].Attrs.Get(AttrDefense); def != 80 {
		t.Fatalf("expected Lv5 aura defense 80, got %d", def)
	}

	// 3. Linger (500ms sticky): ally steps outside pal5's 500cm radius -> stays 80 during linger, returns inside -> ZERO flicker!
	eng.UpdateUnitPositionAt(pal5, world.Point{X: -400, Y: 0}, 0, false, now.Add(260*time.Millisecond)) // dist to ally(200,0) = 600 > 500
	eng.TickGAS(now.Add(260 * time.Millisecond))
	if def := eng.units[ally].Attrs.Get(AttrDefense); def != 80 {
		t.Fatalf("expected Lv5 aura preserved during 500ms linger, got %d", def)
	}
	// Step back inside before 500ms expires -> seamlessly cancels linger!
	eng.UpdateUnitPositionAt(pal5, world.Point{X: 0, Y: 0}, 0, false, now.Add(550*time.Millisecond))
	eng.TickGAS(now.Add(550 * time.Millisecond))
	eng.TickGAS(now.Add(900 * time.Millisecond))
	if def := eng.units[ally].Attrs.Get(AttrDefense); def != 80 {
		t.Fatalf("expected Lv5 aura seamlessly kept after re-entering within linger, got %d", def)
	}

	// 4. SyncScope 3-tier visibility pruning: SelfOnly / TargetAndParty / AOIAll
	_, _ = eng.ApplyEffectDef(ally, ally, EffectDef{EffectID: "self_hidden", DurationType: DurationInfinite, SyncScope: SyncScopeSelfOnly}, now.Add(time.Second))
	_, _ = eng.ApplyEffectDef(ally, ally, EffectDef{EffectID: "aoi_glow", DurationType: DurationInfinite, SyncScope: SyncScopeAOIAll}, now.Add(time.Second))

	selfVis := eng.VisibleEffectsForObserver(ally, ally)
	partyVis := eng.VisibleEffectsForObserver(ally, pal3)
	bystanderVis := eng.VisibleEffectsForObserver(ally, bystander)
	if len(selfVis) != 3 { // aura Lv5 + self_hidden + aoi_glow (Lv3 is Suppressed!)
		t.Fatalf("expected 3 visible effects for self, got %d", len(selfVis))
	}
	if len(partyVis) != 2 { // aura Lv5 (TargetAndParty) + aoi_glow
		t.Fatalf("expected 2 visible effects for party member, got %d", len(partyVis))
	}
	if len(bystanderVis) != 1 || bystanderVis[0].Def.EffectID != "aoi_glow" {
		t.Fatalf("expected only AOIAll effect visible to unselected bystander, got %+v", bystanderVis)
	}

	// 5. E02 full-state CombatSnapshot round-trip preserves Auras, Members, DR, InCombat, Zones, Obstacles, Tethers!
	eng.units[ally].InCombat = true
	eng.units[ally].CombatUntil = now.Add(10 * time.Second)
	snap := eng.ExportSnapshot("w1", 9, nil, nil)
	restored := NewEngine()
	restored.RegisterAura(eng.auraDefs[6001])
	restored.RegisterAura(eng.auraDefs[6002])
	restored.SetPartyMembers(pal3, party)
	restored.SetPartyMembers(pal5, party)
	restored.SetPartyMembers(ally, party)
	restored.ImportSnapshot(snap)
	if len(restored.auras) != 2 || restored.units[ally].Attrs.Get(AttrDefense) != 80 || !restored.units[ally].InCombat {
		t.Fatalf("expected restored snapshot to preserve 2 auras, defense 80, and InCombat")
	}

	// 6. Owner death immediately cleans Lv5 aura -> Lv3 promotes in the SAME tick (80 -> 50)!
	restored.units[pal5].Dead = true
	restored.TickGAS(now.Add(1200 * time.Millisecond))
	if def := restored.units[ally].Attrs.Get(AttrDefense); def != 50 {
		t.Fatalf("expected Lv3 seamlessly promoted to defense 50 immediately when pal5 dies, got %d", def)
	}
}

func TestS02SkillDeliveryOverrideSafeZoneGuardAndZoneReactionICD(t *testing.T) {
	eng := NewEngine()
	eng.SetSafeZoneChecker(func(p world.Point) bool { return p.X < 0 })

	hero := world.ID{Number: 1}
	eWild1 := world.ID{Number: 2, NPC: true}
	eWild2 := world.ID{Number: 3, NPC: true}
	eSafe := world.ID{Number: 4, NPC: true}

	eng.UpsertUnit(hero, world.Point{X: -100, Y: 0}, 1000, 100, 0) // inside safe zone
	eng.SetUnitFaction(hero, FactionDawn)
	eng.UpsertUnit(eWild1, world.Point{X: 100, Y: 0}, 1000, 20, 0)
	eng.SetUnitFaction(eWild1, FactionHostile)
	eng.UpsertUnit(eWild2, world.Point{X: 200, Y: 0}, 1000, 20, 0)
	eng.SetUnitFaction(eWild2, FactionHostile)
	eng.UpsertUnit(eSafe, world.Point{X: -50, Y: 0}, 1000, 20, 0) // inside safe zone
	eng.SetUnitFaction(eSafe, FactionHostile)

	// Base skill is single-target; talent SkillModifier overrides its Delivery into CircleAOE!
	eng.RegisterSkill(SkillDef{
		SkillID: 700, Name: "FrostBolt", RangeCm: 500, Cooldown: time.Second,
		HitEffects: []EffectDef{{
			DurationType: DurationInstant, Hostile: true,
			InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolFrost, BaseValue: 100, FixedDamage: true},
		}},
	})
	_ = eng.LearnSkill(hero, 700)
	now := time.Unix(1700209000, 0).UTC()

	_, _ = eng.ApplyEffectDef(hero, hero, EffectDef{
		EffectID: "talent_aoe_override", DurationType: DurationInfinite,
		SkillModifiers: []SkillModifierDef{{
			TargetSkillID: 700,
			OverrideDelivery: &DeliveryDef{
				Type: DeliveryCircleAOE, RadiusCm: 400,
				Filter: TargetFilter{Relation: FilterEnemy},
			},
		}},
	}, now)

	// 1. Caster inside safe zone -> offensive AOE blocked with ErrSafeZoneNoCombat!
	if _, err := eng.CastSkill(hero, 700, "aoe-safe", now); err != ErrSafeZoneNoCombat {
		t.Fatalf("expected ErrSafeZoneNoCombat from safe zone, got %v", err)
	}

	// 2. Move hero outside safe zone -> hits both wild enemies, skips enemy sheltered inside safe zone!
	eng.UpdateUnitPositionAt(hero, world.Point{X: 50, Y: 0}, 0, false, now)
	res, err := eng.CastSkill(hero, 700, "aoe-wild", now)
	if err != nil || res.Damage != 200 {
		t.Fatalf("expected OverrideDelivery AOE hitting 2 wild enemies for 200 total damage, got res=%+v err=%v", res, err)
	}
	if hpSafe, _, _, _ := eng.UnitStatus(eSafe); hpSafe != 1000 {
		t.Fatalf("expected enemy inside safe zone protected from AOE, got hp=%d", hpSafe)
	}

	// 3. ZoneDelivery reaction ICD prevents double-firing inside cooldown window!
	eng.RegisterReaction(TagReactionDef{
		ReactionID: "rx_icd_test", TriggerType: ReactionTriggerZoneDelivery,
		ZoneFieldTag: TagFieldFire, DeliveryFinisherTag: TagFinisherBlast,
		ICD: 3 * time.Second,
		AppendHitEffects: []EffectDef{{
			EffectID: "rx_bonus", DurationType: DurationInstant, Hostile: true,
			InstantOp: &InstantOpDef{Kind: InstantOpDamage, School: SchoolFire, BaseValue: 50, FixedDamage: true},
		}},
	})
	_, _ = eng.ExecuteDelivery(hero, world.Point{X: 100, Y: 0}, 0, DeliveryDef{
		Type: DeliveryGroundZone, RadiusCm: 200, Duration: 10 * time.Second, FieldTags: []GameplayTag{TagFieldFire},
	}, nil, now)
	d1, _ := eng.ExecuteDelivery(hero, world.Point{X: 100, Y: 0}, 0, DeliveryDef{
		Type: DeliveryCircleAOE, RadiusCm: 200, FinisherTag: TagFinisherBlast, Filter: TargetFilter{Relation: FilterEnemy},
	}, nil, now.Add(100*time.Millisecond))
	d2, _ := eng.ExecuteDelivery(hero, world.Point{X: 100, Y: 0}, 0, DeliveryDef{
		Type: DeliveryCircleAOE, RadiusCm: 200, FinisherTag: TagFinisherBlast, Filter: TargetFilter{Relation: FilterEnemy},
	}, nil, now.Add(500*time.Millisecond))
	if d1.ReactionsFire != 1 || d2.ReactionsFire != 0 {
		t.Fatalf("expected ZoneDelivery reaction ICD to fire once then block, got d1=%d d2=%d", d1.ReactionsFire, d2.ReactionsFire)
	}
}
