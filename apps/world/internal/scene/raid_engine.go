package scene

import (
	"math"
	"slices"
	"strings"
	"time"

	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
	"grain_game/proto/gen/ret"
)

// M02 团本机制与多阶段 Boss AI 命名常量（零魔法数字）。
const (
	raidBossSpawnX            int32 = 0
	raidBossSpawnY            int32 = 0
	raidMemberSpawnRadiusCm   int32 = 700
	raidBossDefaultHP         int32 = 5000
	raidBossDefaultAtk        int32 = 95
	raidBossDefaultDef        int32 = 25
	raidBossDefaultPoise      int32 = 600
	raidBpsBase               int32 = 10000
	raidEnrageAtkMultiplier   int32 = 3
	raidBurstParryPoiseBreak  int32 = 180
	raidBurstBaseDamage       int32 = 260
	raidGazeBaseDamage        int32 = 220
	raidGazeStunDuration            = 2500 * time.Millisecond
	raidSplitRadiusCm         int32 = 500
	raidSplitTotalDamage      int32 = 900
	raidTetherDuration              = 8 * time.Second
	raidTetherBreakDistCm     int32 = 1600
	raidTetherInterceptCm     int32 = 160
	raidCorruptZoneRadiusCm   int32 = 450
	raidCorruptZoneDuration         = 14 * time.Second
	raidCorruptZoneTick             = 2 * time.Second
	raidCorruptZoneTickDmg    int32 = 90
	raidShieldWallPct               = 15 // Boss 开启护盾屏障获得 15% MaxHP 护盾
	raidHealSpringPct               = 30 // 灵泉晶柱显式场景机关：恢复 30% MaxHP
	raidBreakPillarPoisePct         = 35 // 破盾符柱显式场景机关：击碎护盾并削减 35% 最大定力
	raidDefaultSpringCD             = 60 * time.Second
	raidDefaultPillarCD             = 35 * time.Second
	raidDefaultMemberMaxHP    int32 = 1500
	raidDefaultMemberAtk      int32 = 180
	raidDefaultMemberDef      int32 = 60
	raidGazeFacingCosThresh         = 0.35 // cos(~69 deg): 正面面向 Boss 判定阈值
)

var raidMemberDefaultSkills = []uint32{1, 2, 3, 4, 1010002, 1010101, 1020102, 1030101, 2010001}

// RaidTemplateDef 是单个 5/10/20 人 × 普通/英雄团本的只读配置快照。
type RaidTemplateDef struct {
	ID                string
	Name              string
	RaidSize          int32
	Difficulty        string
	BossMonsterID     uint64
	BossName          string
	HPScaleBps        int32
	AtkScaleBps       int32
	PoiseScaleBps     int32
	EnrageSec         int32
	Mechanisms        []string
	SpringCooldown    time.Duration
	PillarCooldown    time.Duration
	RewardGold        int64
	RewardMaterialID  uint64
	RewardMaterialCnt int32
	Phases            []BossPhaseDef
}

// BossPhaseDef 是 Boss 单个阶段的触发血量与机制循环配置。
type BossPhaseDef struct {
	ID           string
	PhaseIndex   int32
	HPTriggerPct int32
	MechanicType string
	SkillID      uint32
	Interval     time.Duration
	BannerText   string
}

// RaidMechanismRuntime 记录单个显式场景机关的冷却状态（严格遵守去奶妈红线 isSceneMechanism=true）。
type RaidMechanismRuntime struct {
	ID               string
	Name             string
	IsSceneMechanism bool
	Cooldown         time.Duration
	ReadyAt          time.Time
}

// RaidMechanismOutcome 汇报一次交互场景机关的权威结果。
type RaidMechanismOutcome struct {
	MechanismID      string
	Healed           int32
	BossShieldBroken int32
	BossPoiseDamaged int32
}

// RaidTickOutcome 汇报一次 20Hz 团本 Tick 产生的阶段切换、机制触发、团灭重置或击杀结果。
type RaidTickOutcome struct {
	PhaseChanged    bool
	NewPhase        int32
	MechanicFired   string
	ParriedCount    int
	Wiped           bool
	NewlyCleared    bool
	ClearedMembers  []uint64
}

type raidMember struct {
	CharID  uint64
	MaxHP   int32
	Attack  int32
	Defense int32
	Spawn   world.Point
}

// RaidInstanceState 封装单个隔离团本实例的完整状态机（归属单一 World RaidActor 全程无锁）。
type RaidInstanceState struct {
	InstanceID string
	Template   RaidTemplateDef
	Engine     *combat.Engine
	BossID     world.ID

	members        map[uint64]*raidMember
	memberOrder    []uint64
	startedAt      time.Time
	enraged        bool
	cleared        bool
	wipeCount      int32
	currentPhase   int32
	phaseBanner    string
	activeMechanic string
	nextMechAt     time.Time
	bossShield     int32
	mechanisms     map[string]*RaidMechanismRuntime
	mechOrder      []string
}

var canonicalRaidTemplates = []RaidTemplateDef{
	{
		ID: "raid_crypt_5n", Name: "霜渊地穴(5人普通)", RaidSize: table.RaidSize5, Difficulty: table.RaidDiffNormal,
		BossMonsterID: 100, BossName: "霜渊领主·寒骸", HPScaleBps: 10000, AtkScaleBps: 10000, PoiseScaleBps: 10000, EnrageSec: 360,
		Mechanisms: []string{table.RaidMechHealSpring, table.RaidMechBreakPillar}, SpringCooldown: 45 * time.Second, PillarCooldown: 30 * time.Second,
		RewardGold: 800, RewardMaterialID: 3010001, RewardMaterialCnt: 3,
		Phases: []BossPhaseDef{
			{ID: "bp_5n_p1", PhaseIndex: 1, HPTriggerPct: 100, MechanicType: table.BossMechBurst, SkillID: 1, Interval: 12 * time.Second, BannerText: "P1 寒骸挥刃：注意卸势弹反红光连打！"},
			{ID: "bp_5n_p2", PhaseIndex: 2, HPTriggerPct: 50, MechanicType: table.BossMechShieldWall, SkillID: 1020102, Interval: 16 * time.Second, BannerText: "P2 寒冰护盾：请迅速激活破盾符柱击碎Boss护盾！"},
		},
	},
	{
		ID: "raid_crypt_5h", Name: "霜渊地穴(5人英雄)", RaidSize: table.RaidSize5, Difficulty: table.RaidDiffHeroic,
		BossMonsterID: 100, BossName: "霜渊领主·寒骸(英雄)", HPScaleBps: 16000, AtkScaleBps: 13000, PoiseScaleBps: 14000, EnrageSec: 300,
		Mechanisms: []string{table.RaidMechHealSpring, table.RaidMechBreakPillar}, SpringCooldown: 60 * time.Second, PillarCooldown: 35 * time.Second,
		RewardGold: 1400, RewardMaterialID: 3010001, RewardMaterialCnt: 6,
		Phases: []BossPhaseDef{
			{ID: "bp_5h_p1", PhaseIndex: 1, HPTriggerPct: 100, MechanicType: table.BossMechBurst, SkillID: 1, Interval: 10 * time.Second, BannerText: "P1 寒骸红光危招：连续打铁弹反削减定力！"},
			{ID: "bp_5h_p2", PhaseIndex: 2, HPTriggerPct: 70, MechanicType: table.BossMechGaze, SkillID: 1020102, Interval: 12 * time.Second, BannerText: "P2 凛冬凝视：立即背对Boss躲避看眼石化！"},
			{ID: "bp_5h_p3", PhaseIndex: 3, HPTriggerPct: 35, MechanicType: table.BossMechShieldWall, SkillID: 4, Interval: 14 * time.Second, BannerText: "P3 终焉霜甲：破盾符柱破盾后全力处决！"},
		},
	},
	{
		ID: "raid_bastion_10n", Name: "镇岳古堡(10人普通)", RaidSize: table.RaidSize10, Difficulty: table.RaidDiffNormal,
		BossMonsterID: 100, BossName: "铁壁统帅·镇渊", HPScaleBps: 22000, AtkScaleBps: 12000, PoiseScaleBps: 16000, EnrageSec: 420,
		Mechanisms: []string{table.RaidMechHealSpring, table.RaidMechBreakPillar}, SpringCooldown: 60 * time.Second, PillarCooldown: 30 * time.Second,
		RewardGold: 1800, RewardMaterialID: 3010001, RewardMaterialCnt: 8,
		Phases: []BossPhaseDef{
			{ID: "bp_10n_p1", PhaseIndex: 1, HPTriggerPct: 100, MechanicType: table.BossMechBurst, SkillID: 1, Interval: 12 * time.Second, BannerText: "P1 铁壁重击：主T正面卸势稳住仇恨！"},
			{ID: "bp_10n_p2", PhaseIndex: 2, HPTriggerPct: 70, MechanicType: table.BossMechSplit, SkillID: 1010101, Interval: 15 * time.Second, BannerText: "P2 陨铁裂地：全团向点名目标集合分摊！"},
			{ID: "bp_10n_p3", PhaseIndex: 3, HPTriggerPct: 35, MechanicType: table.BossMechTether, SkillID: 1030101, Interval: 14 * time.Second, BannerText: "P3 锁链点名：副T立即穿线抢断连线！"},
		},
	},
	{
		ID: "raid_bastion_10h", Name: "镇岳古堡(10人英雄)", RaidSize: table.RaidSize10, Difficulty: table.RaidDiffHeroic,
		BossMonsterID: 100, BossName: "铁壁统帅·镇渊(英雄)", HPScaleBps: 32000, AtkScaleBps: 15500, PoiseScaleBps: 22000, EnrageSec: 360,
		Mechanisms: []string{table.RaidMechHealSpring, table.RaidMechBreakPillar}, SpringCooldown: 75 * time.Second, PillarCooldown: 40 * time.Second,
		RewardGold: 2800, RewardMaterialID: 3010001, RewardMaterialCnt: 12,
		Phases: []BossPhaseDef{
			{ID: "bp_10h_p1", PhaseIndex: 1, HPTriggerPct: 100, MechanicType: table.BossMechBurst, SkillID: 1, Interval: 10 * time.Second, BannerText: "P1 破军红光：双T交替弹反打铁！"},
			{ID: "bp_10h_p2", PhaseIndex: 2, HPTriggerPct: 75, MechanicType: table.BossMechTether, SkillID: 1030101, Interval: 12 * time.Second, BannerText: "P2 死锁双链：副T及时穿线截断连线！"},
			{ID: "bp_10h_p3", PhaseIndex: 3, HPTriggerPct: 50, MechanicType: table.BossMechCorruptZone, SkillID: 1020102, Interval: 14 * time.Second, BannerText: "P3 常世浊域：请立即使用[C]残心净化地面常世阵！"},
			{ID: "bp_10h_p4", PhaseIndex: 4, HPTriggerPct: 25, MechanicType: table.BossMechShieldWall, SkillID: 4, Interval: 12 * time.Second, BannerText: "P4 不屈金身：激活破盾符柱打破Boss护盾！"},
		},
	},
	{
		ID: "raid_throne_20n", Name: "赤焰王座(20人普通)", RaidSize: table.RaidSize20, Difficulty: table.RaidDiffNormal,
		BossMonsterID: 100, BossName: "焚天魔尊·赤霄", HPScaleBps: 45000, AtkScaleBps: 14000, PoiseScaleBps: 25000, EnrageSec: 480,
		Mechanisms: []string{table.RaidMechHealSpring, table.RaidMechBreakPillar}, SpringCooldown: 60 * time.Second, PillarCooldown: 35 * time.Second,
		RewardGold: 3200, RewardMaterialID: 3010001, RewardMaterialCnt: 15,
		Phases: []BossPhaseDef{
			{ID: "bp_20n_p1", PhaseIndex: 1, HPTriggerPct: 100, MechanicType: table.BossMechSplit, SkillID: 1010101, Interval: 14 * time.Second, BannerText: "P1 焚天陨落：20人分队集合分摊！"},
			{ID: "bp_20n_p2", PhaseIndex: 2, HPTriggerPct: 65, MechanicType: table.BossMechTether, SkillID: 1030101, Interval: 13 * time.Second, BannerText: "P2 赤霄业火链：副T穿线抢断避免减员！"},
			{ID: "bp_20n_p3", PhaseIndex: 3, HPTriggerPct: 30, MechanicType: table.BossMechCorruptZone, SkillID: 1020102, Interval: 14 * time.Second, BannerText: "P3 焦土常世：全团残心清场冲刺击杀！"},
		},
	},
	{
		ID: "raid_throne_20h", Name: "赤焰王座(20人英雄)", RaidSize: table.RaidSize20, Difficulty: table.RaidDiffHeroic,
		BossMonsterID: 100, BossName: "焚天魔尊·赤霄(英雄)", HPScaleBps: 65000, AtkScaleBps: 18500, PoiseScaleBps: 34000, EnrageSec: 420,
		Mechanisms: []string{table.RaidMechHealSpring, table.RaidMechBreakPillar}, SpringCooldown: 90 * time.Second, PillarCooldown: 45 * time.Second,
		RewardGold: 5000, RewardMaterialID: 3010001, RewardMaterialCnt: 25,
		Phases: []BossPhaseDef{
			{ID: "bp_20h_p1", PhaseIndex: 1, HPTriggerPct: 100, MechanicType: table.BossMechGaze, SkillID: 4, Interval: 10 * time.Second, BannerText: "P1 魔尊赤瞳：立刻转身背对Boss躲避看眼！"},
			{ID: "bp_20h_p2", PhaseIndex: 2, HPTriggerPct: 75, MechanicType: table.BossMechSplit, SkillID: 1010101, Interval: 12 * time.Second, BannerText: "P2 灭世分摊：近战远程分组集合分摊！"},
			{ID: "bp_20h_p3", PhaseIndex: 3, HPTriggerPct: 50, MechanicType: table.BossMechCorruptZone, SkillID: 1020102, Interval: 12 * time.Second, BannerText: "P3 炼狱常世：迅速[C]残心净化并活用灵泉晶柱！"},
			{ID: "bp_20h_p4", PhaseIndex: 4, HPTriggerPct: 25, MechanicType: table.BossMechShieldWall, SkillID: 1030101, Interval: 10 * time.Second, BannerText: "P4 赤霄不灭体：破盾符柱破盾+全员红光打铁处决！"},
		},
	},
}

// LoadRaidCatalog 从活跃 Excel 配表加载全部 5/10/20 人 × 普通/英雄团本定义（未加载配表时回退内置标准目录）。
func LoadRaidCatalog() []RaidTemplateDef {
	if tbl := table.Get(); tbl != nil && tbl.RaidTable != nil {
		phasesByRaid := make(map[string][]BossPhaseDef)
		if tbl.BossPhaseTable != nil {
			tbl.BossPhaseTable.Range(func(_ string, p *table.BossPhaseElem) bool {
				rid := strings.TrimSpace(p.GetRaidId())
				phasesByRaid[rid] = append(phasesByRaid[rid], BossPhaseDef{
					ID:           p.GetId(),
					PhaseIndex:   p.GetPhaseIndex(),
					HPTriggerPct: p.GetHpTriggerPct(),
					MechanicType: strings.TrimSpace(p.GetMechanicType()),
					SkillID:      p.GetSkillId(),
					Interval:     time.Duration(p.GetIntervalSec()) * time.Second,
					BannerText:   p.GetBannerText(),
				})
				return true
			})
		}
		var out []RaidTemplateDef
		tbl.RaidTable.Range(func(_ string, r *table.RaidElem) bool {
			rid := strings.TrimSpace(r.GetId())
			ps := phasesByRaid[rid]
			slices.SortFunc(ps, func(a, b BossPhaseDef) int {
				return int(a.PhaseIndex - b.PhaseIndex)
			})
			var mechs []string
			for _, m := range strings.Split(r.GetMechanisms(), ",") {
				if m = strings.TrimSpace(m); m != "" {
					mechs = append(mechs, m)
				}
			}
			spCD := time.Duration(r.GetSpringCooldownSec()) * time.Second
			if spCD <= 0 {
				spCD = raidDefaultSpringCD
			}
			plCD := time.Duration(r.GetPillarCooldownSec()) * time.Second
			if plCD <= 0 {
				plCD = raidDefaultPillarCD
			}
			out = append(out, RaidTemplateDef{
				ID:                rid,
				Name:              r.GetName(),
				RaidSize:          r.GetRaidSize(),
				Difficulty:        strings.TrimSpace(r.GetDifficulty()),
				BossMonsterID:     r.GetBossMonsterId(),
				BossName:          r.GetBossName(),
				HPScaleBps:        r.GetHpScaleBps(),
				AtkScaleBps:       r.GetAtkScaleBps(),
				PoiseScaleBps:     r.GetPoiseScaleBps(),
				EnrageSec:         r.GetEnrageSec(),
				Mechanisms:        mechs,
				SpringCooldown:    spCD,
				PillarCooldown:    plCD,
				RewardGold:        r.GetRewardGold(),
				RewardMaterialID:  r.GetRewardMaterialId(),
				RewardMaterialCnt: r.GetRewardMaterialCnt(),
				Phases:            ps,
			})
			return true
		})
		slices.SortFunc(out, func(a, b RaidTemplateDef) int {
			if a.RaidSize != b.RaidSize {
				return int(a.RaidSize - b.RaidSize)
			}
			if a.Difficulty != b.Difficulty {
				return strings.Compare(a.Difficulty, b.Difficulty)
			}
			return strings.Compare(a.ID, b.ID)
		})
		if len(out) > 0 {
			return out
		}
	}
	cp := make([]RaidTemplateDef, len(canonicalRaidTemplates))
	copy(cp, canonicalRaidTemplates)
	return cp
}

// LookupRaidTemplate 按团本 ID 查找团本配置。
func LookupRaidTemplate(raidID string) (RaidTemplateDef, bool) {
	raidID = strings.TrimSpace(raidID)
	for _, r := range LoadRaidCatalog() {
		if r.ID == raidID {
			return r, true
		}
	}
	return RaidTemplateDef{}, false
}

// NewRaidInstanceState 创建拥有独立隔离 combat.Engine 的无锁团本状态机。
func NewRaidInstanceState(instanceID, raidID string, now time.Time) (*RaidInstanceState, error) {
	tpl, ok := LookupRaidTemplate(raidID)
	if !ok {
		return nil, errcode.ErrRaidNotFound
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	eng := combat.NewEngine()
	eng.SyncCatalog(combat.ActiveCatalog())
	// 团本竞技场全面允许战斗（隔离实例，不含大世界野外怪物且不套用安全区限制）
	eng.SetSafeZoneChecker(func(world.Point) bool { return false })

	bossID := world.ID{Number: tpl.BossMonsterID, NPC: true}
	st := &RaidInstanceState{
		InstanceID: instanceID,
		Template:   tpl,
		Engine:     eng,
		BossID:     bossID,
		members:    make(map[uint64]*raidMember, tpl.RaidSize),
		mechanisms: make(map[string]*RaidMechanismRuntime, len(tpl.Mechanisms)),
	}
	st.initMechanisms()
	st.spawnBoss(now)
	return st, nil
}

func (r *RaidInstanceState) initMechanisms() {
	r.mechanisms = make(map[string]*RaidMechanismRuntime, len(r.Template.Mechanisms))
	r.mechOrder = r.mechOrder[:0]
	for _, mid := range r.Template.Mechanisms {
		switch mid {
		case table.RaidMechHealSpring:
			r.mechanisms[mid] = &RaidMechanismRuntime{
				ID:               mid,
				Name:             "灵泉晶柱 (场景机关有限回血)",
				IsSceneMechanism: true,
				Cooldown:         r.Template.SpringCooldown,
			}
			r.mechOrder = append(r.mechOrder, mid)
		case table.RaidMechBreakPillar:
			r.mechanisms[mid] = &RaidMechanismRuntime{
				ID:               mid,
				Name:             "破盾符柱 (击碎Boss护盾并削减定力)",
				IsSceneMechanism: true,
				Cooldown:         r.Template.PillarCooldown,
			}
			r.mechOrder = append(r.mechOrder, mid)
		}
	}
}

func (r *RaidInstanceState) scaledBossStats() (maxHP, attack, defense, maxPoise int32) {
	base := combat.MonsterDefByID(r.Template.BossMonsterID)
	bHP := base.MaxHP
	if bHP <= 0 {
		bHP = raidBossDefaultHP
	}
	bAtk := base.Attack
	if bAtk <= 0 {
		bAtk = raidBossDefaultAtk
	}
	bDef := base.Defense
	if bDef <= 0 {
		bDef = raidBossDefaultDef
	}
	bPoise := base.MaxPoise
	if bPoise <= 0 {
		bPoise = raidBossDefaultPoise
	}
	maxHP = max(int32(1000), int32(int64(bHP)*int64(r.Template.HPScaleBps)/int64(raidBpsBase)))
	attack = max(int32(20), int32(int64(bAtk)*int64(r.Template.AtkScaleBps)/int64(raidBpsBase)))
	defense = bDef
	maxPoise = max(int32(200), int32(int64(bPoise)*int64(r.Template.PoiseScaleBps)/int64(raidBpsBase)))
	return
}

func (r *RaidInstanceState) spawnBoss(now time.Time) {
	maxHP, atk, def, maxPoise := r.scaledBossStats()
	r.Engine.UpsertUnit(r.BossID, world.Point{X: raidBossSpawnX, Y: raidBossSpawnY}, maxHP, atk, def)
	r.Engine.SetUnitKind(r.BossID, combat.UnitKindBoss)
	r.Engine.SetUnitFaction(r.BossID, combat.FactionHostile)
	r.Engine.SetUnitMaxPoise(r.BossID, maxPoise)
	_ = r.Engine.ResetUnitFull(r.BossID, world.Point{X: raidBossSpawnX, Y: raidBossSpawnY})
	r.Engine.UpdateUnitPosition(r.BossID, world.Point{X: raidBossSpawnX, Y: raidBossSpawnY}, false)
	r.bossShield = 0
	r.enraged = false
	r.startedAt = now
	r.enterPhase(1, now)
}

func (r *RaidInstanceState) phaseByIndex(idx int32) (BossPhaseDef, bool) {
	for _, p := range r.Template.Phases {
		if p.PhaseIndex == idx {
			return p, true
		}
	}
	return BossPhaseDef{}, false
}

func (r *RaidInstanceState) enterPhase(idx int32, now time.Time) {
	r.currentPhase = idx
	if p, ok := r.phaseByIndex(idx); ok {
		r.activeMechanic = p.MechanicType
		r.phaseBanner = p.BannerText
		r.nextMechAt = now.Add(p.Interval)
	} else {
		r.activeMechanic = table.BossMechBurst
		r.phaseBanner = ""
		r.nextMechAt = now.Add(12 * time.Second)
	}
}

// JoinMember 将角色加入隔离团本实例并校验 5/10/20 人规模上限。
func (r *RaidInstanceState) JoinMember(charID uint64, maxHP, atk, def int32, now time.Time) error {
	if charID == 0 {
		return errcode.ErrRaidNotInInstance
	}
	if _, exists := r.members[charID]; exists {
		return nil
	}
	if int32(len(r.members)) >= r.Template.RaidSize {
		return errcode.ErrRaidFull
	}
	if maxHP <= 0 {
		maxHP = raidDefaultMemberMaxHP
	}
	if atk <= 0 {
		atk = raidDefaultMemberAtk
	}
	if def <= 0 {
		def = raidDefaultMemberDef
	}
	angle := float64(len(r.members)) * (2.0 * math.Pi / float64(max(int32(1), r.Template.RaidSize)))
	spawn := world.Point{
		X: int32(math.Round(math.Cos(angle) * float64(raidMemberSpawnRadiusCm))),
		Y: int32(math.Round(math.Sin(angle) * float64(raidMemberSpawnRadiusCm))),
	}
	r.members[charID] = &raidMember{CharID: charID, MaxHP: maxHP, Attack: atk, Defense: def, Spawn: spawn}
	r.memberOrder = append(r.memberOrder, charID)

	uid := world.ID{Number: charID}
	r.Engine.UpsertUnit(uid, spawn, maxHP, atk, def)
	r.Engine.SetUnitFaction(uid, combat.FactionDawn)
	r.Engine.UpdateUnitPosition(uid, spawn, false)
	// 默认朝向 Boss 方向
	r.Engine.SetUnitYaw(uid, math.Atan2(float64(-spawn.Y), float64(-spawn.X)))
	for _, sid := range raidMemberDefaultSkills {
		_ = r.Engine.LearnSkill(uid, sid)
	}
	_ = r.Engine.SelectTarget(uid, r.BossID)
	r.syncPartyGraph()
	return nil
}

// LeaveMember 将角色移出团本实例。
func (r *RaidInstanceState) LeaveMember(charID uint64) {
	if _, ok := r.members[charID]; !ok {
		return
	}
	delete(r.members, charID)
	for i, id := range r.memberOrder {
		if id == charID {
			r.memberOrder = append(r.memberOrder[:i], r.memberOrder[i+1:]...)
			break
		}
	}
	r.syncPartyGraph()
}

func (r *RaidInstanceState) syncPartyGraph() {
	ids := make([]world.ID, 0, len(r.memberOrder))
	for _, cid := range r.memberOrder {
		ids = append(ids, world.ID{Number: cid})
	}
	for _, uid := range ids {
		r.Engine.SetPartyMembers(uid, ids)
	}
}

// MemberCount 返回当前团本内成员数量。
func (r *RaidInstanceState) MemberCount() int {
	return len(r.members)
}

// SetMemberPosYaw 更新团本内成员站位与朝向（用于看眼背对、分摊集合、副 T 穿线抢断）。
func (r *RaidInstanceState) SetMemberPosYaw(charID uint64, pos world.Point, yaw float64, now time.Time) {
	if _, ok := r.members[charID]; !ok {
		return
	}
	uid := world.ID{Number: charID}
	r.Engine.UpdateUnitPositionAt(uid, pos, 0, false, now)
	r.Engine.SetUnitYaw(uid, yaw)
}

// DamageBoss 对团本 Boss 造成伤害（优先消耗 Boss 护盾屏障，护盾击破后削减真实血量）。
func (r *RaidInstanceState) DamageBoss(attackerCharID uint64, rawDamage int32, now time.Time) (actualHP int32, shieldAbsorbed int32, bossDead bool) {
	if r.cleared || rawDamage <= 0 {
		hp, _, dead, _ := r.Engine.UnitStatus(r.BossID)
		return hp, 0, dead
	}
	remaining := rawDamage
	if r.bossShield > 0 {
		if r.bossShield >= remaining {
			r.bossShield -= remaining
			shieldAbsorbed = remaining
			remaining = 0
		} else {
			shieldAbsorbed = r.bossShield
			remaining -= r.bossShield
			r.bossShield = 0
		}
	}
	if remaining > 0 {
		_, bossDead = r.Engine.ForceDamageUnitDirect(world.ID{Number: attackerCharID}, r.BossID, remaining, now)
	}
	hp, _, dead, _ := r.Engine.UnitStatus(r.BossID)
	return hp, shieldAbsorbed, dead
}

// PerformMemberAction 转发团员动作指令（弹反/闪避/仁王残心净化常世/倒地受身）至隔离战斗引擎。
func (r *RaidInstanceState) PerformMemberAction(charID uint64, in combat.ActionInput, now time.Time) (combat.ActionOutcome, error) {
	if _, ok := r.members[charID]; !ok {
		return combat.ActionOutcome{}, errcode.ErrRaidNotInInstance
	}
	return r.Engine.PerformAction(world.ID{Number: charID}, in, now)
}

// InteractMechanism 交互显式场景机关（isSceneMechanism == true）：灵泉晶柱有限回血 / 破盾符柱破盾削韧。
func (r *RaidInstanceState) InteractMechanism(charID uint64, mechanismID string, now time.Time) (RaidMechanismOutcome, error) {
	if _, ok := r.members[charID]; !ok {
		return RaidMechanismOutcome{}, errcode.ErrRaidNotInInstance
	}
	mechanismID = strings.TrimSpace(mechanismID)
	mech, ok := r.mechanisms[mechanismID]
	if !ok || !mech.IsSceneMechanism {
		return RaidMechanismOutcome{}, errcode.ErrRaidMechanismNotFound
	}
	if !mech.ReadyAt.IsZero() && now.Before(mech.ReadyAt) {
		return RaidMechanismOutcome{}, errcode.ErrRaidMechanismOnCooldown
	}
	mech.ReadyAt = now.Add(mech.Cooldown)

	out := RaidMechanismOutcome{MechanismID: mechanismID}
	switch mechanismID {
	case table.RaidMechHealSpring:
		// 显式场景机关有限回血：为全部存活团员恢复 30% MaxHP（严格受禁疗标签制约）
		for _, cid := range r.memberOrder {
			uid := world.ID{Number: cid}
			_, maxHP, dead, exists := r.Engine.UnitStatus(uid)
			if !exists || dead {
				continue
			}
			healAmt := max(int32(100), maxHP*raidHealSpringPct/100)
			h := r.Engine.ApplySceneMechanismHeal(uid, healAmt, now)
			if cid == charID {
				out.Healed = h
			}
		}
	case table.RaidMechBreakPillar:
		// 破盾符柱：击碎 Boss 当前全部护盾并削减 35% 最大定力，定力打空自动触发失衡破防
		if r.bossShield > 0 {
			out.BossShieldBroken = r.bossShield
			r.bossShield = 0
		}
		_, _, _, _, _, maxPoise, exists := r.Engine.UnitCombatState(r.BossID)
		if exists && maxPoise > 0 {
			poiseDmg := max(int32(100), maxPoise*raidBreakPillarPoisePct/100)
			_, _ = r.Engine.DamageUnitPoise(r.BossID, poiseDmg, now)
			out.BossPoiseDamaged = poiseDmg
		}
	}
	return out, nil
}

// Tick 以 20Hz 推进隔离战斗引擎、检查 Boss 击杀/团灭重置、狂暴计时、多阶段切换与机制循环。
func (r *RaidInstanceState) Tick(now time.Time) RaidTickOutcome {
	var out RaidTickOutcome
	r.Engine.TickGAS(now)
	if r.cleared || len(r.members) == 0 {
		return out
	}

	bossHP, bossMaxHP, bossDead, _ := r.Engine.UnitStatus(r.BossID)
	if bossDead || bossHP <= 0 {
		r.cleared = true
		out.NewlyCleared = true
		out.ClearedMembers = append([]uint64(nil), r.memberOrder...)
		return out
	}

	// 全团灭检测与自动重置
	alive := r.aliveMemberIDs()
	if len(alive) == 0 {
		r.resetOnWipe(now)
		out.Wiped = true
		return out
	}

	// 狂暴计时检查
	if !r.enraged && now.Sub(r.startedAt) >= time.Duration(r.Template.EnrageSec)*time.Second {
		r.enraged = true
		r.phaseBanner = "Boss 已进入狂暴状态！攻击力大幅提升！"
	}

	// 多阶段血量触发检测
	hpPct := int32(int64(bossHP) * 100 / max(int64(1), int64(bossMaxHP)))
	for _, p := range r.Template.Phases {
		if p.PhaseIndex > r.currentPhase && hpPct <= p.HPTriggerPct {
			r.enterPhase(p.PhaseIndex, now)
			out.PhaseChanged = true
			out.NewPhase = p.PhaseIndex
			// 切阶段瞬间立刻执行一次该阶段标志性机制（如 P2 护盾屏障或常世领域）
			if p.MechanicType == table.BossMechShieldWall || p.MechanicType == table.BossMechCorruptZone {
				r.fireBossMechanic(p.MechanicType, alive, now, &out)
			}
			break
		}
	}

	// 阶段机制周期触发
	if !now.Before(r.nextMechAt) {
		p, ok := r.phaseByIndex(r.currentPhase)
		interval := 12 * time.Second
		mech := r.activeMechanic
		if ok {
			interval = p.Interval
			mech = p.MechanicType
		}
		r.nextMechAt = now.Add(interval)
		r.fireBossMechanic(mech, alive, now, &out)
	}
	return out
}

func (r *RaidInstanceState) fireBossMechanic(mech string, alive []uint64, now time.Time, out *RaidTickOutcome) {
	if len(alive) == 0 {
		return
	}
	out.MechanicFired = mech
	atkMult := int32(1)
	if r.enraged {
		atkMult = raidEnrageAtkMultiplier
	}
	primaryTarget := r.pickPrimaryTarget(alive)
	switch mech {
	case table.BossMechBurst:
		// 红光危招连打：若主 T 开启 DefensePerfectParry 卸势弹反，免疫伤害并反削 Boss 180 定力
		_, defMask, _, _, _, _, _ := r.Engine.UnitCombatState(primaryTarget)
		if defMask&combat.DefensePerfectParry != 0 {
			out.ParriedCount++
			_, _ = r.Engine.DamageUnitPoise(r.BossID, raidBurstParryPoiseBreak, now)
			return
		}
		dmg := max(int32(50), int32(int64(raidBurstBaseDamage)*int64(r.Template.AtkScaleBps)/int64(raidBpsBase))) * atkMult
		_, _ = r.Engine.ForceDamageUnitDirect(r.BossID, primaryTarget, dmg, now)

	case table.BossMechGaze:
		// FF14 看眼机制：检查每位存活成员朝向是否正对 Boss；背对 Boss 完美躲避，正对吃石化+伤害
		dmg := max(int32(40), int32(int64(raidGazeBaseDamage)*int64(r.Template.AtkScaleBps)/int64(raidBpsBase))) * atkMult
		for _, cid := range alive {
			uid := world.ID{Number: cid}
			snap, ok := r.Engine.UnitVisualState(uid)
			if !ok {
				continue
			}
			dx := float64(raidBossSpawnX - snap.Pos.X)
			dy := float64(raidBossSpawnY - snap.Pos.Y)
			dist := math.Hypot(dx, dy)
			if dist > 1.0 {
				cosAngle := (math.Cos(snap.Yaw)*dx + math.Sin(snap.Yaw)*dy) / dist
				if cosAngle < raidGazeFacingCosThresh {
					continue // 背对 Boss，成功躲避看眼！
				}
			}
			_, _ = r.Engine.ForceDamageUnitDirect(r.BossID, uid, dmg, now)
			_, _ = r.Engine.ApplyEffectDef(r.BossID, uid, combat.EffectDef{
				EffectID:     "sys_raid_gaze_petrify",
				Preset:       combat.PresetStun,
				DurationType: combat.DurationTimed,
				Duration:     raidGazeStunDuration,
				ActionFlags:  combat.ActionNoMove | combat.ActionNoCastActive | combat.ActionNoBasicAttack,
				CueAnim:      combat.CueAnimStun,
			}, now)
		}

	case table.BossMechTether:
		// FF14 双端连线：锁定队伍末尾 DPS，允许副 T 穿线抢断
		target := world.ID{Number: alive[len(alive)-1]}
		r.Engine.CreateTether(r.BossID, target, combat.TetherDef{
			TetherID:          "tether_raid_boss",
			Duration:          raidTetherDuration,
			BreakDistanceCm:   raidTetherBreakDistCm,
			Interceptable:     true,
			InterceptRadiusCm: raidTetherInterceptCm,
		}, now)

	case table.BossMechSplit:
		// 集合分摊：以点名目标为中心 5m 半径，所有集合队友均摊巨额总伤
		anchor := world.ID{Number: alive[len(alive)-1]}
		snap, ok := r.Engine.UnitVisualState(anchor)
		if !ok {
			return
		}
		totalDmg := max(int32(300), int32(int64(raidSplitTotalDamage)*int64(r.Template.AtkScaleBps)/int64(raidBpsBase))) * atkMult
		_, _ = r.Engine.ExecuteDelivery(r.BossID, snap.Pos, 0, combat.DeliveryDef{
			Type:        combat.DeliveryCircleAOE,
			RadiusCm:    raidSplitRadiusCm,
			SplitDamage: true,
			Filter:      combat.TargetFilter{Relation: combat.FilterEnemy, MaxTargets: int(r.Template.RaidSize)},
		}, []combat.EffectDef{{
			EffectID:     "sys_raid_split_dmg",
			DurationType: combat.DurationInstant,
			InstantOp: &combat.InstantOpDef{
				Kind:      combat.InstantOpDamage,
				BaseValue: totalDmg,
				School:    combat.SchoolTrue,
			},
		}}, now)

	case table.BossMechCorruptZone:
		// 铺设常世领域（带 zone.corrupt 标签，玩家释放残心 KiPulse 可立即 ZonePurge 净化）
		snap, ok := r.Engine.UnitVisualState(primaryTarget)
		origin := world.Point{X: raidBossSpawnX, Y: raidBossSpawnY}
		if ok {
			origin = snap.Pos
		}
		_, _ = r.Engine.ExecuteDelivery(r.BossID, origin, 0, combat.DeliveryDef{
			Type:       combat.DeliveryGroundZone,
			RadiusCm:   raidCorruptZoneRadiusCm,
			Duration:   raidCorruptZoneDuration,
			TickPeriod: raidCorruptZoneTick,
			FieldTags:  []combat.GameplayTag{combat.TagZoneCorrupt},
			Filter:     combat.TargetFilter{Relation: combat.FilterEnemy},
		}, []combat.EffectDef{{
			EffectID:     "sys_raid_corrupt_tick",
			DurationType: combat.DurationInstant,
			InstantOp: &combat.InstantOpDef{
				Kind:      combat.InstantOpDamage,
				BaseValue: raidCorruptZoneTickDmg * atkMult,
				School:    combat.SchoolShadow,
			},
		}}, now)

	case table.BossMechShieldWall:
		// Boss 护盾屏障：获得 15% 最大生命值护盾，需破盾符柱机关破盾削韧
		_, bossMaxHP, _, _ := r.Engine.UnitStatus(r.BossID)
		r.bossShield = max(int32(500), bossMaxHP*raidShieldWallPct/100)
	}
}

func (r *RaidInstanceState) pickPrimaryTarget(alive []uint64) world.ID {
	bestID := world.ID{Number: alive[0]}
	bestThreat := r.Engine.UnitThreat(r.BossID, bestID)
	for _, cid := range alive[1:] {
		uid := world.ID{Number: cid}
		if th := r.Engine.UnitThreat(r.BossID, uid); th > bestThreat {
			bestThreat = th
			bestID = uid
		}
	}
	return bestID
}

func (r *RaidInstanceState) aliveMemberIDs() []uint64 {
	out := make([]uint64, 0, len(r.memberOrder))
	for _, cid := range r.memberOrder {
		_, _, dead, ok := r.Engine.UnitStatus(world.ID{Number: cid})
		if ok && !dead {
			out = append(out, cid)
		}
	}
	return out
}

func (r *RaidInstanceState) resetOnWipe(now time.Time) {
	r.wipeCount++
	r.Engine.ClearSpatialHazards()
	r.spawnBoss(now)
	for _, mech := range r.mechanisms {
		mech.ReadyAt = time.Time{}
	}
	for _, cid := range r.memberOrder {
		if m := r.members[cid]; m != nil {
			_ = r.Engine.ResetUnitFull(world.ID{Number: cid}, m.Spawn)
		}
	}
}

// SnapshotProto 导出当前团本运行态不可变 Protobuf 视图供客户端 HUD 展示。
func (r *RaidInstanceState) SnapshotProto(now time.Time) *ret.RaidInstanceView {
	bossHP, bossMaxHP, _, _ := r.Engine.UnitStatus(r.BossID)
	_, _, _, _, bossPoise, bossMaxPoise, _ := r.Engine.UnitCombatState(r.BossID)
	remEnrage := int32(r.Template.EnrageSec) - int32(now.Sub(r.startedAt).Seconds())
	if remEnrage < 0 {
		remEnrage = 0
	}
	mechs := make([]*ret.RaidMechanismView, 0, len(r.mechOrder))
	for _, mid := range r.mechOrder {
		m := r.mechanisms[mid]
		var cdRem int64
		if !m.ReadyAt.IsZero() && now.Before(m.ReadyAt) {
			cdRem = m.ReadyAt.Sub(now).Milliseconds()
		}
		mechs = append(mechs, &ret.RaidMechanismView{
			MechanismId:         m.ID,
			Name:                m.Name,
			IsSceneMechanism:    m.IsSceneMechanism,
			CooldownRemainingMs: cdRem,
		})
	}
	return &ret.RaidInstanceView{
		InstanceId:         r.InstanceID,
		RaidId:             r.Template.ID,
		RaidName:           r.Template.Name,
		RaidSize:           r.Template.RaidSize,
		Difficulty:         r.Template.Difficulty,
		BossName:           r.Template.BossName,
		BossHp:             bossHP,
		BossMaxHp:          bossMaxHP,
		BossPoise:          bossPoise,
		BossMaxPoise:       bossMaxPoise,
		BossShield:         r.bossShield,
		CurrentPhase:       r.currentPhase,
		TotalPhases:        int32(len(r.Template.Phases)),
		ActiveMechanic:     r.activeMechanic,
		PhaseBanner:        r.phaseBanner,
		EnrageRemainingSec: remEnrage,
		Enraged:            r.enraged,
		Cleared:            r.cleared,
		WipeCount:          r.wipeCount,
		MemberCount:        int32(len(r.members)),
		AliveCount:         int32(len(r.aliveMemberIDs())),
		Mechanisms:         mechs,
	}
}
