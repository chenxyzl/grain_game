package combat

import (
	"math"

	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
)

// MonsterDef 定义野外怪物/Boss 的权威出生坐标、战斗属性与 AI 半径。
type MonsterDef struct {
	ID             uint64
	Name           string
	Kind           UnitKind
	MaxHP          int32
	Attack         int32
	Defense        int32
	MaxPoise       int32
	Spawn          world.Point
	Faction        uint32
	AggroRadiusCm  int32
	LeashRadiusCm  int32
	RespawnDelayMs int32
}

const bossMonsterMinID uint64 = 100

// canonicalDefaultMonsters 与 table/怪物.xlsx 保持一致（全部位于 ±3200cm 安全区外、±6400cm 边界内）。
var canonicalDefaultMonsters = []MonsterDef{
	// East wilds (X > 3200)
	{ID: 1, Name: "FrontierRaider_1", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: 3800, Y: 600}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 2, Name: "FrontierRaider_2", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: 4200, Y: -800}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 3, Name: "FrontierRaider_3", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: 3900, Y: 2200}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 4, Name: "FrontierRaider_4", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: 4600, Y: -2400}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 5, Name: "WildWolf_1", Kind: UnitKindNormalMonster, MaxHP: 260, Attack: 38, Defense: 6, MaxPoise: 100, Spawn: world.Point{X: 4400, Y: 3600}, Faction: FactionHostile, AggroRadiusCm: 850, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 6, Name: "WildWolf_2", Kind: UnitKindNormalMonster, MaxHP: 260, Attack: 38, Defense: 6, MaxPoise: 100, Spawn: world.Point{X: 3600, Y: -3800}, Faction: FactionHostile, AggroRadiusCm: 850, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	// West wilds (X < -3200)
	{ID: 7, Name: "FrontierRaider_5", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: -3800, Y: 500}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 8, Name: "FrontierRaider_6", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: -4200, Y: -900}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 9, Name: "FrontierRaider_7", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: -4600, Y: 2200}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 10, Name: "FrontierRaider_8", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: -4000, Y: -2600}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 11, Name: "WildWolf_3", Kind: UnitKindNormalMonster, MaxHP: 260, Attack: 38, Defense: 6, MaxPoise: 100, Spawn: world.Point{X: -4800, Y: 3800}, Faction: FactionHostile, AggroRadiusCm: 850, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 12, Name: "WildWolf_4", Kind: UnitKindNormalMonster, MaxHP: 260, Attack: 38, Defense: 6, MaxPoise: 100, Spawn: world.Point{X: -3800, Y: -4000}, Faction: FactionHostile, AggroRadiusCm: 850, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	// North wilds (Y > 3200)
	{ID: 13, Name: "FrontierScout_1", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: 1200, Y: 4000}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 14, Name: "FrontierScout_2", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: -1400, Y: 4200}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	// South wilds (Y < -3200)
	{ID: 15, Name: "FrontierScout_3", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: 1400, Y: -4000}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	{ID: 16, Name: "FrontierScout_4", Kind: UnitKindNormalMonster, MaxHP: 240, Attack: 35, Defense: 5, MaxPoise: 100, Spawn: world.Point{X: -1200, Y: -4200}, Faction: FactionHostile, AggroRadiusCm: 800, LeashRadiusCm: 2500, RespawnDelayMs: 3000},
	// Wild Boss (Southeast Wastes)
	{ID: 100, Name: "WastelandColossus", Kind: UnitKindBoss, MaxHP: 5000, Attack: 95, Defense: 25, MaxPoise: 600, Spawn: world.Point{X: 4800, Y: 4600}, Faction: FactionHostile, AggroRadiusCm: 1200, LeashRadiusCm: 3500, RespawnDelayMs: 30000},
}

// DefaultMonsterDefs 返回内置野外怪物定义副本。
func DefaultMonsterDefs() []MonsterDef {
	out := make([]MonsterDef, len(canonicalDefaultMonsters))
	copy(out, canonicalDefaultMonsters)
	return out
}

func inferMonsterKind(npcID uint64, maxHP int32) UnitKind {
	if npcID >= bossMonsterMinID || maxHP >= DefaultBossMaxHPThreshold {
		return UnitKindBoss
	}
	return UnitKindNormalMonster
}

// MonsterDefByID 优先读取已加载的 table/怪物.xlsx，缺省回退至内置定义或安全区外环形点。
func MonsterDefByID(npcID uint64) MonsterDef {
	if tbl := table.Get(); tbl != nil && tbl.MonsterTable != nil {
		if elem := tbl.MonsterTable.GetById(npcID); elem != nil {
			fac := elem.GetFaction()
			if fac == 0 {
				fac = FactionHostile
			}
			aggro := elem.GetAggroRadiusCm()
			if aggro <= 0 {
				aggro = DefaultMonsterAggroCm
			}
			leash := elem.GetLeashRadiusCm()
			if leash <= 0 {
				leash = DefaultMonsterLeashCm
			}
			respawn := elem.GetRespawnDelayMs()
			if respawn <= 0 {
				respawn = DefaultMonsterRespawnMs
			}
			kind := inferMonsterKind(elem.GetId(), elem.GetMaxHp())
			poise := DefaultMaxPoise
			if kind == UnitKindBoss {
				poise = DefaultBossMaxPoise
			}
			return MonsterDef{
				ID:             elem.GetId(),
				Name:           elem.GetName(),
				Kind:           kind,
				MaxHP:          elem.GetMaxHp(),
				Attack:         elem.GetAttack(),
				Defense:        elem.GetDefense(),
				MaxPoise:       poise,
				Spawn:          world.Point{X: elem.GetSpawnX(), Y: elem.GetSpawnY()},
				Faction:        fac,
				AggroRadiusCm:  aggro,
				LeashRadiusCm:  leash,
				RespawnDelayMs: respawn,
			}
		}
	}
	for _, d := range canonicalDefaultMonsters {
		if d.ID == npcID {
			return d
		}
	}
	angle := float64(npcID) * (2.0 * math.Pi / float64(DefaultPatrolMonsterCnt))
	radius := dynamicRingBaseRadiusCm + float64(npcID%dynamicRingMaxOffset)*dynamicRingRadiusStepCm
	x := int32(math.Round(math.Cos(angle) * radius))
	y := int32(math.Round(math.Sin(angle) * radius))
	if world.DefaultSafeZoneRect().Contains(world.Point{X: x, Y: y}) {
		if x >= 0 {
			x = world.DefaultSafeRectMaxCm + 600
		} else {
			x = world.DefaultSafeRectMinCm - 600
		}
	}
	return MonsterDef{
		ID:             npcID,
		Name:           DefaultWildMonsterName,
		Kind:           UnitKindNormalMonster,
		MaxHP:          DefaultMonsterMaxHP,
		Attack:         DefaultMonsterAttack,
		Defense:        DefaultMonsterDefense,
		MaxPoise:       DefaultMaxPoise,
		Spawn:          world.Point{X: x, Y: y},
		Faction:        FactionHostile,
		AggroRadiusCm:  DefaultMonsterAggroCm,
		LeashRadiusCm:  DefaultMonsterLeashCm,
		RespawnDelayMs: DefaultMonsterRespawnMs,
	}
}

// MonsterSpawnPos 返回 npcID 对应的权威野外出生点。
func MonsterSpawnPos(npcID uint64) world.Point {
	return MonsterDefByID(npcID).Spawn
}
