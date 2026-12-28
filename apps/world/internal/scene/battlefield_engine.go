package scene

import (
	"math"
	"strings"
	"time"

	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/world"
	"grain_game/proto/gen/ret"
)

// P6 M04 帮会战与阵营据点攻防战命名常量（严禁魔法数字与魔法字符串）。
const (
	BattleModeGuildWar     = "guild_war"
	BattleModeFactionSiege = "faction_siege"

	bfArenaMinX           int32 = -4000
	bfArenaMaxX           int32 = 4000
	bfArenaMinY           int32 = -2500
	bfArenaMaxY           int32 = 2500
	bfGateWallHalfThickCm int32 = 80  // 中央城墙厚度区间 X in [-80..80]
	bfGateDoorHalfWidthCm int32 = 140 // 狭窄隘口城门净宽 280cm (2.8m)，恰好由 2 名半径 70cm 坦克并排封死
	bfUnitRadiusCm        int32 = 70  // 战斗区角色碰撞体半径 70cm（双人中心距 < 140cm 阻挡）
	bfGateZoneHalfXCm     int32 = 220
	bfGateZoneHalfYCm     int32 = 220
	bfDawnSpawnX          int32 = -3400
	bfEmberSpawnX         int32 = 3400
	bfSpawnRowSpacingCm   int32 = 160
	bfSpawnColSpacingCm   int32 = 160
	bfSpawnCols           int32 = 10

	bfStrongholdWestID       = "cp_west"
	bfStrongholdGateID       = "cp_gate"
	bfStrongholdEastID       = "cp_east"
	bfStrongholdWestX  int32 = -2200
	bfStrongholdGateX  int32 = 0
	bfStrongholdEastX  int32 = 2200
	bfStrongholdY      int32 = 0
	bfCaptureRadiusCm  int32 = 500
	bfCaptureThreshold int32 = 100
	bfCapturePerUnit   int32 = 10
	bfCaptureMaxStep   int32 = 30
	bfSidePointRate    int32 = 15
	bfGatePointRate    int32 = 25

	bfMaxPlayers        int32 = 100
	bfMaxPerFaction     int32 = 50
	bfPartySize               = 5
	bfDefaultMaxHP      int32 = 2200
	bfDefaultAttack     int32 = 210
	bfDefaultDefense    int32 = 75
	bfScoreTickInterval       = 1 * time.Second
	bfPhaseStepDuration       = 1200 * time.Millisecond
	bfPhaseStepEffectID       = "sys_bf_phase_step"
	bfPhaseStepCooldown       = 4 * time.Second
)

var bfMemberDefaultSkills = []uint32{1, 2, 1010002, 1010101, 1020102, 1030101, 2010001}

// BattlefieldModeDef 是战场模式只读元数据（帮会战 / 阵营攻防战）。
type BattlefieldModeDef struct {
	ModeID         string
	Name           string
	MaxPlayers     int32
	TargetScore    int32
	DurationSec    int32
	WinGold        int64
	LoseGold       int64
	WinSeasonScore int64
	LoseSeason     int64
	WinGuildHonor  int64
	LoseGuildHonor int64
}

var canonicalBattlefieldModes = []BattlefieldModeDef{
	{
		ModeID:         BattleModeGuildWar,
		Name:           "帮会据点争霸战 (50v50 · 三据点隘口堵门)",
		MaxPlayers:     bfMaxPlayers,
		TargetScore:    1000,
		DurationSec:    600,
		WinGold:        1200,
		LoseGold:       400,
		WinSeasonScore: 250,
		LoseSeason:     80,
		WinGuildHonor:  300,
		LoseGuildHonor: 100,
	},
	{
		ModeID:         BattleModeFactionSiege,
		Name:           "阵营关隘攻防战 (50v50 · 守望 vs 灰烬)",
		MaxPlayers:     bfMaxPlayers,
		TargetScore:    1000,
		DurationSec:    600,
		WinGold:        1000,
		LoseGold:       350,
		WinSeasonScore: 200,
		LoseSeason:     60,
		WinGuildHonor:  200,
		LoseGuildHonor: 80,
	},
}

// ListBattlefieldModes 返回全部可用战场模式快照。
func ListBattlefieldModes() []BattlefieldModeDef {
	cp := make([]BattlefieldModeDef, len(canonicalBattlefieldModes))
	copy(cp, canonicalBattlefieldModes)
	return cp
}

// LookupBattlefieldMode 按模式 ID 查找战场配置。
func LookupBattlefieldMode(modeID string) (BattlefieldModeDef, bool) {
	modeID = strings.TrimSpace(modeID)
	if modeID == "" {
		modeID = BattleModeGuildWar
	}
	for _, m := range canonicalBattlefieldModes {
		if m.ModeID == modeID {
			return m, true
		}
	}
	return BattlefieldModeDef{}, false
}

// StrongholdRuntime 保存单个据点的占领归属与实时争夺进度。
type StrongholdRuntime struct {
	ID              string
	Name            string
	Pos             world.Point
	RadiusCm        int32
	OwnerFaction    uint32 // 0=Neutral, FactionDawn(1), FactionEmber(2)
	CaptureProgress int32  // -100 (Ember) .. 0 .. +100 (Dawn)
	ScorePerSec     int32
	DawnPresent     int32
	EmberPresent    int32
}

// BattlefieldSettlementEntry 描述战局结算时单个参战角色的奖励与荣誉明细。
type BattlefieldSettlementEntry struct {
	CharID           uint64
	Faction          uint32
	GuildID          string
	Won              bool
	RewardGold       int64
	SeasonScoreDelta int64
	GuildHonor       int64
}

// BattlefieldMoveOutcome 汇报战场内一次权威移动（含城门堵门阻挡与无碰撞穿人破阵）的结果。
type BattlefieldMoveOutcome struct {
	Moved         bool
	PhasedThrough bool
	Pos           world.Point
}

// BattlefieldTickOutcome 汇报一次 20Hz 战场 Tick 的积分推进与结算触发结果。
type BattlefieldTickOutcome struct {
	ScoreTicked   bool
	NewlySettled  bool
	WinnerFaction uint32
	Settlements   []BattlefieldSettlementEntry
}

// BattlefieldSyncScopeReport 汇总百人团战下 SyncScope Buff 裁剪与小队光环直连收益。
type BattlefieldSyncScopeReport struct {
	TotalUnits            int
	RawEffectInstances    int
	VisibleToObserver     int
	PrunedRatio           float64
	PartyAuraShortCircuit int
	SpatialAuraScans      int
}

type bfFighter struct {
	CharID       uint64
	Faction      uint32
	GuildID      string
	Pos          world.Point
	MaxHP        int32
	Attack       int32
	Defense      int32
	PhaseReadyAt time.Time
}

// BattlefieldState 封装单场 50v50 帮会战/阵营据点攻防战的完整无锁状态机（归属单一 World BattlefieldActor）。
type BattlefieldState struct {
	BattleID string
	Mode     BattlefieldModeDef
	Engine   *combat.Engine

	fighters      map[uint64]*bfFighter
	fighterOrder  []uint64
	dawnCount     int32
	emberCount    int32
	strongholds   []*StrongholdRuntime
	dawnScore     int32
	emberScore    int32
	startedAt     time.Time
	lastScoreTick time.Time
	finished      bool
	winnerFaction uint32
}

// NewBattlefieldState 创建隔离的无锁战场状态机，初始化 3 座据点与中央 2.8m 狭窄隘口城门地形。
func NewBattlefieldState(battleID, modeID string, now time.Time) (*BattlefieldState, error) {
	mode, ok := LookupBattlefieldMode(modeID)
	if !ok {
		return nil, errcode.ErrBattlefieldModeNotFound
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	eng := combat.NewEngine()
	eng.SyncCatalog(combat.ActiveCatalog())
	// 战场全域均为战斗区（保留角色碰撞体堵门特色，不受安全区限制）
	eng.SetSafeZoneChecker(func(world.Point) bool { return false })

	st := &BattlefieldState{
		BattleID:      battleID,
		Mode:          mode,
		Engine:        eng,
		fighters:      make(map[uint64]*bfFighter, mode.MaxPlayers),
		startedAt:     now,
		lastScoreTick: now,
		strongholds: []*StrongholdRuntime{
			{
				ID:          bfStrongholdWestID,
				Name:        "西关哨塔",
				Pos:         world.Point{X: bfStrongholdWestX, Y: bfStrongholdY},
				RadiusCm:    bfCaptureRadiusCm,
				ScorePerSec: bfSidePointRate,
			},
			{
				ID:          bfStrongholdGateID,
				Name:        "中路隘口",
				Pos:         world.Point{X: bfStrongholdGateX, Y: bfStrongholdY},
				RadiusCm:    bfCaptureRadiusCm,
				ScorePerSec: bfGatePointRate,
			},
			{
				ID:          bfStrongholdEastID,
				Name:        "东营烽火",
				Pos:         world.Point{X: bfStrongholdEastX, Y: bfStrongholdY},
				RadiusCm:    bfCaptureRadiusCm,
				ScorePerSec: bfSidePointRate,
			},
		},
	}
	return st, nil
}

// JoinFighter 将角色按阵营加入战场，自动按 5 人小队编组以启用 P5 小队光环 O(N) 直连短路。
func (b *BattlefieldState) JoinFighter(charID uint64, faction uint32, guildID string, maxHP, atk, def int32, now time.Time) (world.Point, error) {
	if b.finished {
		return world.Point{}, errcode.ErrBattlefieldAlreadyFinished
	}
	if charID == 0 {
		return world.Point{}, errcode.ErrBattlefieldNotInMatch
	}
	if existing, ok := b.fighters[charID]; ok {
		return existing.Pos, nil
	}
	if faction != combat.FactionDawn && faction != combat.FactionEmber {
		if b.dawnCount <= b.emberCount {
			faction = combat.FactionDawn
		} else {
			faction = combat.FactionEmber
		}
	}
	if int32(len(b.fighters)) >= b.Mode.MaxPlayers {
		return world.Point{}, errcode.ErrBattlefieldFull
	}
	if faction == combat.FactionDawn && b.dawnCount >= bfMaxPerFaction {
		return world.Point{}, errcode.ErrBattlefieldFull
	}
	if faction == combat.FactionEmber && b.emberCount >= bfMaxPerFaction {
		return world.Point{}, errcode.ErrBattlefieldFull
	}
	if maxHP <= 0 {
		maxHP = bfDefaultMaxHP
	}
	if atk <= 0 {
		atk = bfDefaultAttack
	}
	if def <= 0 {
		def = bfDefaultDefense
	}

	var idx int32
	var baseX int32
	if faction == combat.FactionDawn {
		idx = b.dawnCount
		baseX = bfDawnSpawnX
		b.dawnCount++
	} else {
		idx = b.emberCount
		baseX = bfEmberSpawnX
		b.emberCount++
	}
	row := idx / bfSpawnCols
	col := idx % bfSpawnCols
	offsetX := row * bfSpawnRowSpacingCm
	if faction == combat.FactionEmber {
		offsetX = -offsetX
	}
	spawn := world.Point{
		X: baseX + offsetX,
		Y: (col - bfSpawnCols/2) * bfSpawnColSpacingCm,
	}

	b.fighters[charID] = &bfFighter{
		CharID:  charID,
		Faction: faction,
		GuildID: strings.TrimSpace(guildID),
		Pos:     spawn,
		MaxHP:   maxHP,
		Attack:  atk,
		Defense: def,
	}
	b.fighterOrder = append(b.fighterOrder, charID)
	if len(b.fighters) == 1 && b.dawnScore == 0 && b.emberScore == 0 {
		b.startedAt = now
		b.lastScoreTick = now
	}

	uid := world.ID{Number: charID}
	b.Engine.UpsertUnit(uid, spawn, maxHP, atk, def)
	b.Engine.SetUnitFaction(uid, faction)
	b.Engine.UpdateUnitPosition(uid, spawn, false)
	for _, sid := range bfMemberDefaultSkills {
		_ = b.Engine.LearnSkill(uid, sid)
	}
	b.rebuildFactionParties(faction)
	return spawn, nil
}

// LeaveFighter 将角色移出战场并重建所属阵营小队编组。
func (b *BattlefieldState) LeaveFighter(charID uint64) {
	f, ok := b.fighters[charID]
	if !ok {
		return
	}
	faction := f.Faction
	delete(b.fighters, charID)
	if faction == combat.FactionDawn && b.dawnCount > 0 {
		b.dawnCount--
	} else if faction == combat.FactionEmber && b.emberCount > 0 {
		b.emberCount--
	}
	for i, id := range b.fighterOrder {
		if id == charID {
			b.fighterOrder = append(b.fighterOrder[:i], b.fighterOrder[i+1:]...)
			break
		}
	}
	b.rebuildFactionParties(faction)
}

func (b *BattlefieldState) rebuildFactionParties(faction uint32) {
	var factionIDs []world.ID
	for _, cid := range b.fighterOrder {
		if f := b.fighters[cid]; f != nil && f.Faction == faction {
			factionIDs = append(factionIDs, world.ID{Number: cid})
		}
	}
	for start := 0; start < len(factionIDs); start += bfPartySize {
		end := min(start+bfPartySize, len(factionIDs))
		group := factionIDs[start:end]
		for _, uid := range group {
			b.Engine.SetPartyMembers(uid, group)
		}
	}
}

// MemberCount 返回当前战场内在场人数。
func (b *BattlefieldState) MemberCount() int {
	return len(b.fighters)
}

// Finished 返回战场是否已结束结算。
func (b *BattlefieldState) Finished() bool {
	return b.finished
}

// SetFighterPos 直接设定参战者坐标（供战术部署或单测构造隘口堵门阵型使用）。
func (b *BattlefieldState) SetFighterPos(charID uint64, pos world.Point, now time.Time) {
	f, ok := b.fighters[charID]
	if !ok {
		return
	}
	f.Pos = clampArenaPos(pos)
	b.Engine.UpdateUnitPositionAt(world.ID{Number: charID}, f.Pos, 0, false, now)
}

func clampArenaPos(p world.Point) world.Point {
	if p.X < bfArenaMinX {
		p.X = bfArenaMinX
	} else if p.X > bfArenaMaxX {
		p.X = bfArenaMaxX
	}
	if p.Y < bfArenaMinY {
		p.Y = bfArenaMinY
	} else if p.Y > bfArenaMaxY {
		p.Y = bfArenaMaxY
	}
	return p
}

// segmentIntersectsAABB 使用 Liang-Barsky 精确检测线段 ab 是否与轴对齐矩形 [minX..maxX, minY..maxY] 相交。
func segmentIntersectsAABB(a, b world.Point, minX, maxX, minY, maxY float64) bool {
	ax, ay := float64(a.X), float64(a.Y)
	dx, dy := float64(b.X-a.X), float64(b.Y-a.Y)
	tMin, tMax := 0.0, 1.0
	clip := func(p, q float64) bool {
		if math.Abs(p) < 1e-9 {
			return q >= 0
		}
		r := q / p
		if p < 0 {
			if r > tMax {
				return false
			}
			if r > tMin {
				tMin = r
			}
		} else {
			if r < tMin {
				return false
			}
			if r < tMax {
				tMax = r
			}
		}
		return true
	}
	if !clip(-dx, ax-minX) || !clip(dx, maxX-ax) || !clip(-dy, ay-minY) || !clip(dy, maxY-ay) {
		return false
	}
	return tMin <= tMax
}

// hitsGateStaticWall 判断从 from 到 to 的线段是否撞击中央城墙南北两段实心墙体（严格按角色半径 70cm 膨胀 AABB，杜绝斜向擦角穿墙）。
func hitsGateStaticWall(from, to world.Point) bool {
	wallMinX := float64(-bfGateWallHalfThickCm - bfUnitRadiusCm)
	wallMaxX := float64(bfGateWallHalfThickCm + bfUnitRadiusCm)
	passableHalfY := float64(bfGateDoorHalfWidthCm - bfUnitRadiusCm)
	// 北侧城墙: Y in [passableHalfY+1 .. arenaMaxY]
	if segmentIntersectsAABB(from, to, wallMinX, wallMaxX, passableHalfY+1, float64(bfArenaMaxY)) {
		return true
	}
	// 南侧城墙: Y in [arenaMinY .. -(passableHalfY+1)]
	if segmentIntersectsAABB(from, to, wallMinX, wallMaxX, float64(bfArenaMinY), -(passableHalfY + 1)) {
		return true
	}
	return false
}

// distPointToSegmentCm 计算点 p 到线段 ab 的最短距离（厘米）。
func distPointToSegmentCm(p, a, b world.Point) float64 {
	ax, ay := float64(a.X), float64(a.Y)
	bx, by := float64(b.X), float64(b.Y)
	px, py := float64(p.X), float64(p.Y)
	dx, dy := bx-ax, by-ay
	lenSq := dx*dx + dy*dy
	if lenSq <= 1e-6 {
		return math.Hypot(px-ax, py-ay)
	}
	t := ((px-ax)*dx + (py-ay)*dy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	projX := ax + t*dx
	projY := ay + t*dy
	return math.Hypot(px-projX, py-projY)
}

// MoveUnit 执行战场内权威移动：
// 1. 严格拦截越界与中央城墙实心段；
// 2. 在战斗区完整执行角色碰撞体堵门（敌人双人封门时无穿人状态的敌方无法穿过）；
// 3. 当角色持有 DefenseNoUnitCollision（或激活 usePhaseStep 潜行穿步）时可无视敌方堵门碰撞体绕后破阵。
func (b *BattlefieldState) MoveUnit(charID uint64, target world.Point, usePhaseStep bool, now time.Time) (BattlefieldMoveOutcome, error) {
	if b.finished {
		return BattlefieldMoveOutcome{}, errcode.ErrBattlefieldAlreadyFinished
	}
	f, ok := b.fighters[charID]
	if !ok {
		return BattlefieldMoveOutcome{}, errcode.ErrBattlefieldNotInMatch
	}
	uid := world.ID{Number: charID}
	_, _, dead, exists := b.Engine.UnitStatus(uid)
	if !exists || dead {
		return BattlefieldMoveOutcome{}, errcode.ErrBattlefieldNotInMatch
	}
	target = clampArenaPos(target)

	// 实体城墙永远不可穿墙（即使开启 NoUnitCollision 也只能从 2.8m 门洞穿人，不能穿实体墙）
	if hitsGateStaticWall(f.Pos, target) {
		return BattlefieldMoveOutcome{Moved: false, Pos: f.Pos}, errcode.ErrBattlefieldBlockedByGate
	}

	// 先检查是否被定身/眩晕（ActionNoMove），受控状态下直接拦截且绝不白耗潜行穿步冷却
	actMask, defMask, _, _, _, _, _ := b.Engine.UnitCombatState(uid)
	if actMask&combat.ActionNoMove != 0 {
		return BattlefieldMoveOutcome{Moved: false, Pos: f.Pos}, errcode.ErrBattlefieldBlockedByGate
	}

	if usePhaseStep && (f.PhaseReadyAt.IsZero() || !now.Before(f.PhaseReadyAt)) {
		f.PhaseReadyAt = now.Add(bfPhaseStepCooldown)
		_, _ = b.Engine.ApplyEffectDef(uid, uid, combat.EffectDef{
			EffectID:     bfPhaseStepEffectID,
			DurationType: combat.DurationTimed,
			Duration:     bfPhaseStepDuration,
			DefenseFlags: combat.DefenseNoUnitCollision,
			SyncScope:    combat.SyncScopeAOIAll,
		}, now)
		_, defMask, _, _, _, _, _ = b.Engine.UnitCombatState(uid)
	}
	hasNoCollision := defMask&combat.DefenseNoUnitCollision != 0

	// 战斗区角色碰撞体堵门检测：检查移动路径是否撞击存活敌方碰撞体（直径 2 * 70cm = 140cm）
	collidedEnemy := false
	minClearDist := float64(bfUnitRadiusCm * 2)
	for _, otherID := range b.fighterOrder {
		if otherID == charID {
			continue
		}
		other := b.fighters[otherID]
		if other == nil || other.Faction == f.Faction {
			continue
		}
		_, _, oDead, oExists := b.Engine.UnitStatus(world.ID{Number: otherID})
		if !oExists || oDead {
			continue
		}
		if distPointToSegmentCm(other.Pos, f.Pos, target) < minClearDist {
			collidedEnemy = true
			break
		}
	}
	if collidedEnemy && !hasNoCollision {
		return BattlefieldMoveOutcome{Moved: false, Pos: f.Pos}, errcode.ErrBattlefieldBlockedByGate
	}

	f.Pos = target
	b.Engine.UpdateUnitPositionAt(uid, target, 0, false, now)
	return BattlefieldMoveOutcome{
		Moved:         true,
		PhasedThrough: collidedEnemy && hasNoCollision,
		Pos:           target,
	}, nil
}

// Tick 以 20Hz 推进战场隔离战斗引擎，并按 1s 节拍推进 3 据点占领进度、积分累计与胜负结算。
func (b *BattlefieldState) Tick(now time.Time) BattlefieldTickOutcome {
	var out BattlefieldTickOutcome
	b.Engine.TickGAS(now)
	if b.finished || len(b.fighters) == 0 {
		return out
	}

	for !now.Before(b.lastScoreTick.Add(bfScoreTickInterval)) {
		b.lastScoreTick = b.lastScoreTick.Add(bfScoreTickInterval)
		out.ScoreTicked = true
		b.stepStrongholdsAndScore()
		if b.checkAndFinalize(b.lastScoreTick, &out) {
			return out
		}
	}
	return out
}

func (b *BattlefieldState) stepStrongholdsAndScore() {
	for _, sh := range b.strongholds {
		var dawnCnt, emberCnt int32
		rSq := int64(sh.RadiusCm) * int64(sh.RadiusCm)
		for _, cid := range b.fighterOrder {
			f := b.fighters[cid]
			if f == nil {
				continue
			}
			_, _, dead, ok := b.Engine.UnitStatus(world.ID{Number: cid})
			if !ok || dead {
				continue
			}
			dx := int64(f.Pos.X - sh.Pos.X)
			dy := int64(f.Pos.Y - sh.Pos.Y)
			if dx*dx+dy*dy <= rSq {
				if f.Faction == combat.FactionDawn {
					dawnCnt++
				} else if f.Faction == combat.FactionEmber {
					emberCnt++
				}
			}
		}
		sh.DawnPresent = dawnCnt
		sh.EmberPresent = emberCnt

		diff := dawnCnt - emberCnt
		if diff != 0 {
			delta := diff * bfCapturePerUnit
			if delta > bfCaptureMaxStep {
				delta = bfCaptureMaxStep
			} else if delta < -bfCaptureMaxStep {
				delta = -bfCaptureMaxStep
			}
			sh.CaptureProgress += delta
			if sh.CaptureProgress >= bfCaptureThreshold {
				sh.CaptureProgress = bfCaptureThreshold
				sh.OwnerFaction = combat.FactionDawn
			} else if sh.CaptureProgress <= -bfCaptureThreshold {
				sh.CaptureProgress = -bfCaptureThreshold
				sh.OwnerFaction = combat.FactionEmber
			} else if sh.OwnerFaction == combat.FactionDawn && sh.CaptureProgress <= 0 {
				sh.OwnerFaction = 0
			} else if sh.OwnerFaction == combat.FactionEmber && sh.CaptureProgress >= 0 {
				sh.OwnerFaction = 0
			}
		}

		switch sh.OwnerFaction {
		case combat.FactionDawn:
			b.dawnScore += sh.ScorePerSec
		case combat.FactionEmber:
			b.emberScore += sh.ScorePerSec
		}
	}
}

func (b *BattlefieldState) checkAndFinalize(now time.Time, out *BattlefieldTickOutcome) bool {
	var winner uint32
	if b.dawnScore >= b.Mode.TargetScore && b.dawnScore >= b.emberScore {
		winner = combat.FactionDawn
	} else if b.emberScore >= b.Mode.TargetScore {
		winner = combat.FactionEmber
	} else if int32(now.Sub(b.startedAt).Seconds()) >= b.Mode.DurationSec {
		if b.dawnScore >= b.emberScore {
			winner = combat.FactionDawn
		} else {
			winner = combat.FactionEmber
		}
	}
	if winner == 0 {
		return false
	}
	b.finished = true
	b.winnerFaction = winner
	out.NewlySettled = true
	out.WinnerFaction = winner
	out.Settlements = make([]BattlefieldSettlementEntry, 0, len(b.fighterOrder))
	for _, cid := range b.fighterOrder {
		f := b.fighters[cid]
		if f == nil {
			continue
		}
		won := f.Faction == winner
		gold := b.Mode.LoseGold
		season := b.Mode.LoseSeason
		honor := b.Mode.LoseGuildHonor
		if won {
			gold = b.Mode.WinGold
			season = b.Mode.WinSeasonScore
			honor = b.Mode.WinGuildHonor
		}
		out.Settlements = append(out.Settlements, BattlefieldSettlementEntry{
			CharID:           cid,
			Faction:          f.Faction,
			GuildID:          f.GuildID,
			Won:              won,
			RewardGold:       gold,
			SeasonScoreDelta: season,
			GuildHonor:       honor,
		})
	}
	return true
}

func (b *BattlefieldState) countGateBlockers() int32 {
	var cnt int32
	for _, cid := range b.fighterOrder {
		f := b.fighters[cid]
		if f == nil {
			continue
		}
		_, _, dead, ok := b.Engine.UnitStatus(world.ID{Number: cid})
		if !ok || dead {
			continue
		}
		if f.Pos.X >= -bfGateZoneHalfXCm && f.Pos.X <= bfGateZoneHalfXCm &&
			f.Pos.Y >= -bfGateZoneHalfYCm && f.Pos.Y <= bfGateZoneHalfYCm {
			cnt++
		}
	}
	return cnt
}

// MeasureSyncScopePruning 统计百人团战场景下 SyncScope 三级 Buff 同步裁剪率与小队光环 O(N) 直连次数。
func (b *BattlefieldState) MeasureSyncScopePruning(observerCharID uint64) BattlefieldSyncScopeReport {
	obs := world.ID{Number: observerCharID}
	var rawTotal, visibleTotal int
	for _, cid := range b.fighterOrder {
		uid := world.ID{Number: cid}
		rawTotal += len(b.Engine.VisibleEffectsForObserver(uid, uid))
		visibleTotal += len(b.Engine.VisibleEffectsForObserver(uid, obs))
	}
	partyShort, spatial := b.Engine.AuraScanStats()
	var prunedRatio float64
	if rawTotal > 0 {
		prunedRatio = float64(rawTotal-visibleTotal) / float64(rawTotal)
	}
	return BattlefieldSyncScopeReport{
		TotalUnits:            len(b.fighterOrder),
		RawEffectInstances:    rawTotal,
		VisibleToObserver:     visibleTotal,
		PrunedRatio:           prunedRatio,
		PartyAuraShortCircuit: partyShort,
		SpatialAuraScans:      spatial,
	}
}

// SnapshotProto 导出不可变战场态势 Protobuf 视图供客户端 HUD 渲染。
func (b *BattlefieldState) SnapshotProto(now time.Time) *ret.BattlefieldStateView {
	remSec := b.Mode.DurationSec - int32(now.Sub(b.startedAt).Seconds())
	if remSec < 0 || b.finished {
		remSec = 0
	}
	shViews := make([]*ret.StrongholdView, 0, len(b.strongholds))
	for _, sh := range b.strongholds {
		shViews = append(shViews, &ret.StrongholdView{
			Id:              sh.ID,
			Name:            sh.Name,
			X:               sh.Pos.X,
			Y:               sh.Pos.Y,
			RadiusCm:        sh.RadiusCm,
			OwnerFaction:    sh.OwnerFaction,
			CaptureProgress: sh.CaptureProgress,
			ScorePerSec:     sh.ScorePerSec,
			DawnPresent:     sh.DawnPresent,
			EmberPresent:    sh.EmberPresent,
		})
	}
	return &ret.BattlefieldStateView{
		BattleId:      b.BattleID,
		ModeId:        b.Mode.ModeID,
		ModeName:      b.Mode.Name,
		DawnScore:     b.dawnScore,
		EmberScore:    b.emberScore,
		TargetScore:   b.Mode.TargetScore,
		RemainingSec:  remSec,
		DawnPlayers:   b.dawnCount,
		EmberPlayers:  b.emberCount,
		GateBlockers:  b.countGateBlockers(),
		Finished:      b.finished,
		WinnerFaction: b.winnerFaction,
		Strongholds:   shViews,
	}
}
