package combat

import (
	"strconv"
	"strings"
	"time"

	"grain_game/apps/shared/table"
)

func parseCSVStrings(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, s := range strings.Split(raw, specSepComma) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parseTagList(raw string) []GameplayTag {
	strs := parseCSVStrings(raw)
	if len(strs) == 0 {
		return nil
	}
	out := make([]GameplayTag, 0, len(strs))
	for _, s := range strs {
		out = append(out, GameplayTag(s))
	}
	return out
}

func parseDurationType(s string) EffectDurationType {
	switch strings.TrimSpace(s) {
	case table.CombatDurTimed:
		return DurationTimed
	case table.CombatDurInfinite:
		return DurationInfinite
	default:
		return DurationInstant
	}
}

func parseCastMode(s string) SkillCastMode {
	switch strings.TrimSpace(s) {
	case specCastCastTime:
		return CastModeCastTime
	case specCastChannel:
		return CastModeChannel
	case specCastPassive:
		return CastModePassive
	default:
		return CastModeInstant
	}
}

func parseDamageSchool(s string) DamageSchool {
	switch strings.TrimSpace(s) {
	case specSchoolFire:
		return SchoolFire
	case specSchoolFrost:
		return SchoolFrost
	case specSchoolLightning:
		return SchoolLightning
	case specSchoolShadow:
		return SchoolShadow
	case specSchoolHoly:
		return SchoolHoly
	case specSchoolTrue:
		return SchoolTrue
	default:
		return SchoolPhysical
	}
}

func parseAttackForm(s string) AttackForm {
	switch strings.TrimSpace(s) {
	case specAttackThrust:
		return AttackFormThrust
	case specAttackSweep:
		return AttackFormSweep
	case specAttackGrab:
		return AttackFormGrab
	case specAttackBurst:
		return AttackFormBurst
	default:
		return AttackFormNormal
	}
}

func parseInstantOpKind(s string) InstantOpKind {
	switch strings.TrimSpace(s) {
	case table.CombatOpDamage:
		return InstantOpDamage
	case table.CombatOpHeal:
		return InstantOpHeal
	case table.CombatOpShield:
		return InstantOpShield
	case table.CombatOpPoiseDamage:
		return InstantOpPoiseDamage
	case table.CombatOpDispel:
		return InstantOpDispel
	case table.CombatOpDismount:
		return InstantOpDismount
	case table.CombatOpSchoolLockout:
		return InstantOpSchoolLockout
	default:
		return InstantOpNone
	}
}

func parseAttrKey(s string) (AttrKey, bool) {
	switch strings.TrimSpace(s) {
	case specAttrMaxHP:
		return AttrMaxHP, true
	case specAttrAttack:
		return AttrAttack, true
	case specAttrDefense:
		return AttrDefense, true
	case specAttrMoveSpeed:
		return AttrMoveSpeed, true
	case specAttrCritChance:
		return AttrCritChanceBps, true
	case specAttrCritMult:
		return AttrCritMultBps, true
	case specAttrDodgeChance:
		return AttrDodgeChanceBps, true
	case specAttrDamageBonus:
		return AttrDamageBonusBps, true
	case specAttrDamageTaken:
		return AttrDamageTakenBps, true
	case specAttrDamageReduce:
		return AttrDamageReduceBps, true
	case specAttrTenacity:
		return AttrTenacityBps, true
	case specAttrHealReceived:
		return AttrHealReceivedBps, true
	case specAttrThreatMul:
		return AttrThreatMulBps, true
	case specAttrStaminaRegen:
		return AttrStaminaRegenBps, true
	case specAttrPoiseRegen:
		return AttrPoiseRegenBps, true
	default:
		return 0, false
	}
}

func parseAttrModOp(s string) (AttrModOp, bool) {
	switch strings.TrimSpace(s) {
	case specOpFlat:
		return AttrOpFlatAdd, true
	case specOpPctAdd:
		return AttrOpPctAdd, true
	case specOpPctMul:
		return AttrOpPctMul, true
	case specOpFinalFlat:
		return AttrOpFinalFlat, true
	case specOpOverride:
		return AttrOpOverride, true
	case specOpSlowMax:
		return AttrOpSlowMax, true
	case specOpDRMax:
		return AttrOpDamageReduceMax, true
	default:
		return 0, false
	}
}

func parseAttrModSpec(raw string) []AttrModifierDef {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []AttrModifierDef
	for _, entry := range strings.Split(raw, specSepSemi) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, specSepColon)
		if len(parts) < 3 {
			continue
		}
		attr, okA := parseAttrKey(parts[0])
		op, okO := parseAttrModOp(parts[1])
		val, errV := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
		if !okA || !okO || errV != nil {
			continue
		}
		out = append(out, AttrModifierDef{Attr: attr, Op: op, Value: val})
	}
	return out
}

func parseMotionSpec(raw string) *MotionDef {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, specSepColon)
	var mt MotionType
	dirMode := MotionDirAwayFromSource
	overlap := MotionOverlapOverride
	switch strings.TrimSpace(parts[0]) {
	case specMotionPull:
		mt = MotionPull
		dirMode = MotionDirTowardSource
		overlap = MotionOverlapVectorSum
	case specMotionKnockdown:
		mt = MotionKnockdown
	case specMotionKnockback:
		mt = MotionKnockback
	case specMotionAirborne:
		mt = MotionAirborne
		overlap = MotionOverlapExtend
	case specMotionDash:
		mt = MotionDash
		dirMode = MotionDirCasterFacing
	case specMotionSlamDown:
		mt = MotionSlamDown
	case specMotionAttach:
		mt = MotionAttach
	default:
		return nil
	}
	def := &MotionDef{
		Type:          mt,
		Priority:      defaultMotionPriority(mt),
		DirMode:       dirMode,
		OverlapPolicy: overlap,
	}
	if len(parts) >= 2 {
		if v, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil {
			def.SpeedCmPerSec = int32(v)
		}
	}
	if len(parts) >= 3 {
		if v, err := strconv.Atoi(strings.TrimSpace(parts[2])); err == nil {
			if mt == MotionAirborne || mt == MotionSlamDown {
				def.InitVelZCmSec = int32(v)
			} else {
				def.DistanceCm = int32(v)
			}
		}
	}
	if len(parts) >= 4 {
		p3 := strings.TrimSpace(parts[3])
		def.StopOnWall = p3 == specBoolOne || strings.EqualFold(p3, specBoolTrue)
	}
	return def
}

func parseSkillModSpec(raw string, effects map[string]EffectDef) []SkillModifierDef {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []SkillModifierDef
	for _, entry := range strings.Split(raw, specSepSemi) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		var mod SkillModifierDef
		hasRule := false
		for _, tok := range strings.Split(entry, specSepPipe) {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			k, v, ok := strings.Cut(tok, specSepColon)
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			switch k {
			case specModSkill:
				if id, err := strconv.ParseUint(v, 10, 32); err == nil {
					mod.TargetSkillID = uint32(id)
					hasRule = true
				}
			case specModTag:
				mod.TargetAbilityTag = GameplayTag(v)
				hasRule = true
			case specModCD:
				if n, err := strconv.Atoi(v); err == nil {
					mod.CooldownDeltaMs = int32(n)
				}
			case specModCDPct:
				if n, err := strconv.Atoi(v); err == nil {
					mod.CooldownPctBps = int32(n)
				}
			case specModRange:
				if n, err := strconv.Atoi(v); err == nil {
					mod.RangeDeltaCm = int32(n)
				}
			case specModStaminaPct:
				if n, err := strconv.Atoi(v); err == nil {
					mod.StaminaCostPctBps = int32(n)
				}
			case specModDmgPct:
				if n, err := strconv.Atoi(v); err == nil {
					mod.DamagePctAddBps = int32(n)
				}
			case specModPoisePct:
				if n, err := strconv.Atoi(v); err == nil {
					mod.PoiseDamagePctAddBps = int32(n)
				}
			case specModExtraHit:
				for _, eid := range parseCSVStrings(v) {
					if ef, exists := effects[eid]; exists {
						mod.ExtraHitEffects = append(mod.ExtraHitEffects, ef)
					}
				}
			case specModExtraSelf:
				for _, eid := range parseCSVStrings(v) {
					if ef, exists := effects[eid]; exists {
						mod.ExtraSelfEffects = append(mod.ExtraSelfEffects, ef)
					}
				}
			}
		}
		if hasRule {
			out = append(out, mod)
		}
	}
	return out
}

func parseTriggerEvent(s string) TriggerEvent {
	switch strings.TrimSpace(s) {
	case specEvOnApply:
		return TriggerOnApply
	case specEvOnExpire:
		return TriggerOnExpire
	case specEvOnDispel:
		return TriggerOnDispel
	case specEvOnHitDealt:
		return TriggerOnDealDamage
	case specEvOnTakeDamage:
		return TriggerOnTakeDamage
	case specEvOnCrit:
		return TriggerOnCrit
	case specEvOnKill:
		return TriggerOnKill
	case specEvOnWall:
		return TriggerOnWallCollide
	case specEvOnLand:
		return TriggerOnLand
	case specEvOnParry:
		return TriggerOnParrySuccess
	case specEvOnEvade:
		return TriggerOnEvadeHit
	case specEvOnInterrupt:
		return TriggerOnInterruptSuccess
	case specEvOnBreak:
		return TriggerOnBreak
	default:
		return TriggerNone
	}
}

func parseTriggerTarget(s string) TriggerTarget {
	switch strings.TrimSpace(s) {
	case specTgtAttacker:
		return TriggerTargetAttacker
	case specTgtVictim:
		return TriggerTargetVictim
	case specTgtSource:
		return TriggerTargetSource
	default:
		return TriggerTargetSelf
	}
}

func parseTriggerSpec(raw string) []EffectTriggerDef {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []EffectTriggerDef
	for _, entry := range strings.Split(raw, specSepSemi) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, specSepColon)
		if len(parts) < 4 {
			continue
		}
		ev := parseTriggerEvent(parts[0])
		if ev == TriggerNone {
			continue
		}
		icdMs, _ := strconv.Atoi(strings.TrimSpace(parts[2]))
		subs := parseCSVStrings(parts[3])
		if len(subs) == 0 {
			continue
		}
		out = append(out, EffectTriggerDef{
			Event:        ev,
			Target:       parseTriggerTarget(parts[1]),
			ICD:          time.Duration(icdMs) * time.Millisecond,
			SubEffectIDs: subs,
		})
	}
	return out
}

func parseStackScope(s string) StackScope {
	if strings.TrimSpace(s) == specScopeCaster {
		return StackScopeByCaster
	}
	return StackScopeByTarget
}

func parseStackPolicy(s string) StackPolicy {
	switch strings.TrimSpace(s) {
	case specPolicyIndependent:
		return StackPolicyIndependent
	case specPolicyStackRefresh:
		return StackPolicyStackAndRefresh
	case specPolicyStackIndep:
		return StackPolicyStackIndependentTimer
	case specPolicyExtend:
		return StackPolicyExtendDuration
	case specPolicyHighestWins:
		return StackPolicyHighestMagnitudeWins
	default:
		return StackPolicyRefreshDuration
	}
}

func parseSyncScope(s string) SyncScope {
	switch strings.TrimSpace(s) {
	case specSyncSelf:
		return SyncScopeSelfOnly
	case specSyncAOIAll:
		return SyncScopeAOIAll
	default:
		return SyncScopeTargetAndParty
	}
}

func parseTargetRelation(s string) TargetFilterRelation {
	switch strings.TrimSpace(s) {
	case table.CombatFilterFriendly:
		return FilterFriendly
	case table.CombatFilterParty:
		return FilterParty
	case table.CombatFilterSelf:
		return FilterSelf
	case table.CombatFilterAny:
		return FilterAny
	default:
		return FilterEnemy
	}
}

func parseReactionType(s string) ReactionTriggerType {
	if strings.TrimSpace(s) == table.ReactionTypeZoneDelivery {
		return ReactionTriggerZoneDelivery
	}
	return ReactionTriggerUnitTags
}

func parseDeliverySpec(raw string) *DeliveryDef {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, specSepColon)
	atoi32 := func(idx int) int32 {
		if idx >= len(parts) {
			return 0
		}
		v, _ := strconv.Atoi(strings.TrimSpace(parts[idx]))
		return int32(v)
	}
	strAt := func(idx int) string {
		if idx >= len(parts) {
			return ""
		}
		return strings.TrimSpace(parts[idx])
	}

	switch strAt(0) {
	case specDelivProjectile:
		return &DeliveryDef{
			Type:          DeliveryProjectile,
			SpeedCmPerSec: atoi32(1),
			LengthCm:      atoi32(2),
			RadiusCm:      atoi32(3),
			PierceCount:   int(atoi32(4)),
			Interceptable: true,
			FinisherTag:   GameplayTag(strAt(5)),
			Filter:        TargetFilter{Relation: FilterEnemy},
		}
	case specDelivCircle:
		return &DeliveryDef{
			Type:        DeliveryCircleAOE,
			RadiusCm:    atoi32(1),
			FinisherTag: GameplayTag(strAt(4)),
			Filter: TargetFilter{
				Relation:   parseTargetRelation(strAt(2)),
				MaxTargets: int(atoi32(3)),
			},
		}
	case specDelivSector:
		halfAngle, _ := strconv.ParseFloat(strAt(2), 64)
		return &DeliveryDef{
			Type:         DeliverySectorAOE,
			RadiusCm:     atoi32(1),
			HalfAngleDeg: halfAngle,
			FinisherTag:  GameplayTag(strAt(5)),
			Filter: TargetFilter{
				Relation:   parseTargetRelation(strAt(3)),
				MaxTargets: int(atoi32(4)),
			},
		}
	case specDelivRect:
		return &DeliveryDef{
			Type:        DeliveryRectAOE,
			LengthCm:    atoi32(1),
			WidthCm:     atoi32(2),
			FinisherTag: GameplayTag(strAt(5)),
			Filter: TargetFilter{
				Relation:   parseTargetRelation(strAt(3)),
				MaxTargets: int(atoi32(4)),
			},
		}
	case specDelivZone:
		return &DeliveryDef{
			Type:       DeliveryGroundZone,
			RadiusCm:   atoi32(1),
			Duration:   time.Duration(atoi32(2)) * time.Millisecond,
			TickPeriod: time.Duration(atoi32(3)) * time.Millisecond,
			FieldTags:  parseTagList(strAt(5)),
			Filter:     TargetFilter{Relation: parseTargetRelation(strAt(4))},
		}
	case specDelivChain:
		return &DeliveryDef{
			Type:        DeliveryChain,
			MaxJumps:    int(atoi32(1)),
			JumpRangeCm: atoi32(2),
			Filter:      TargetFilter{Relation: parseTargetRelation(strAt(3))},
		}
	case specDelivObstacle:
		return &DeliveryDef{
			Type:          DeliveryObstacle,
			RadiusCm:      atoi32(1),
			Duration:      time.Duration(atoi32(2)) * time.Millisecond,
			ObstacleMaxHP: atoi32(3),
		}
	default:
		return nil
	}
}
