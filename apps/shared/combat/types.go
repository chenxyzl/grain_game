// Package combat 提供无锁权威战斗引擎，实现六大正交原子状态层、动作打铁与定力破防、
// 统一 Effect/Modifier 引擎、残心/杀意/技能链、TagReaction 状态反应、动态 SkillModifier 改写、
// 500ms 固定 Tick 延迟补偿与全状态热移交快照。
// Engine 由单一 World CombatActor 独占持有，全程零业务锁。
package combat

import (
	"errors"
	"time"
)

// Faction 阵营标识常量。
const (
	FactionDawn    uint32 = 1 // 守望联盟
	FactionEmber   uint32 = 2 // 灰烬部落
	FactionHostile uint32 = 3 // 敌对野外单位
)

// 内置默认技能 ID（与 table/技能.xlsx 及客户端快捷栏保持单一数据源）。
const (
	SkillIDSlash     uint32 = 1
	SkillIDBattleCry uint32 = 2
	SkillIDMend      uint32 = 3
	SkillIDPyroblast uint32 = 4
)

// 通用战斗数值与时序常量（严禁业务代码散落魔法数字）。
const (
	BpsBase                    int32 = 10000 // 万分比基数（10000 = 100%）
	DefaultCritMultiplierBps   int32 = 15000 // 默认暴击倍率 150%
	DefaultBlockReduceBps      int32 = 5000  // 默认正面普通格挡减伤 50%
	DefaultBackstabBonusBps    int32 = 13000 // 默认背刺增伤 130%
	DefaultGroundProtectBps    int32 = 5000  // 默认倒地扫地保护减伤 50%
	DefaultMaxTenacityBps      int32 = 7500  // 韧性缩减控制时长上限 75%
	DefaultMaxDamageReduceBps  int32 = 9000  // 百分比减伤封顶 90%（取最高值规则）
	DefaultDRSecondBps         int32 = 5000  // DR 第 2 次控制时长 50%
	DefaultDRImmuneCount       uint8 = 2     // DR 第 3 次（Count>=2）直接免疫
	DefaultTauntTopBonusBps    int32 = 11000 // 嘲讽复制第一仇恨 + 10%
	DefaultThreatMulBps        int32 = 10000 // 默认仇恨倍率 100%
	DefaultHealReceivedBps     int32 = 10000 // 默认受治疗效率 100%
	DefaultMinMoveSpeedCm      int32 = 120   // 全局保底最低移速（cm/s）
	DefaultMoveSpeedCm         int32 = 400   // 单位默认基础移速（cm/s）
	DefaultAOEMaxTargets       int   = 10    // AOE 默认目标上限 10 人
	DefaultMaxTriggerDepth     int   = 8     // 事件触发器最大递归深度熔断阈值
	DefaultMaxActiveEffects    int   = 128   // 单单位最大活跃 Effect 上限
	DefaultMaxStamina          int32 = 100   // 默认通用精力上限
	DefaultStaminaRegenPerSec  int32 = 25    // 默认精力每秒回复
	DefaultMaxPoise            int32 = 100   // 默认定力/架势上限
	DefaultPoiseRegenPerSec    int32 = 15    // 默认定力每秒回复
	DefaultMaxEmpower          int32 = 4     // 默认杀意/战意最大档位（1..4）
	DefaultGravityCmPerSec2    int32 = 1800  // 默认垂直重力加速度（cm/s^2）
	DefaultMinDamage           int32 = 1
	DefaultCounterMinDamage    int32 = 5
	DefaultCounterDefenseDiv   int32 = 2
	DefaultBackstabCosThresh         = 0.5 // 背刺角度阈值（目标背后 ±60°）
	DefaultFrontBlockCosThresh       = 0.0 // 正面格挡角度阈值（目标前方 ±90°）

	// 动作交互与碰撞调优常量
	DefaultBlockMinStaminaCost   int32 = 10
	DefaultBlockPoiseCostDiv     int32 = 2
	DefaultTauntMinBaseThreat    int32 = 10
	DefaultShadowstepBehindCm    int32 = 120
	DefaultWallCollisionRadiusCm int32 = 35
	DefaultMotionLOSEyeHeightCm  int32 = 50
	DefaultParryStaminaCost      int32 = 12
	DefaultParryStaminaReward    int32 = 15
	DefaultParryPoiseCounter     int32 = 120
	DefaultCounterStaminaCost    int32 = 15
	DefaultCounterPoiseThrust    int32 = 240
	DefaultCounterPoiseSweep     int32 = 240
	DefaultCounterPoiseBurst     int32 = 300
	DefaultCounterSweepJumpZCm   int32 = 120
	DefaultDodgeStaminaCost      int32 = 20
	DefaultDodgeDistanceCm       int32 = 300
	DefaultDodgeSpeedCmPerSec    int32 = 1000
	DefaultTechRollStaminaCost   int32 = 25
	DefaultBossMaxHPThreshold    int32 = 2000
	DefaultBossMaxPoise          int32 = 600
	DefaultSlamDownFallbackVelZ        = -2000.0
	DefaultAirborneMinZCm        int32 = 10

	DefaultDodgeIFrameDuration = 300 * time.Millisecond

	DefaultAuraScanInterval    = 250 * time.Millisecond
	DefaultAuraLingerDuration  = 500 * time.Millisecond
	DefaultGazeFacingCosThresh = 0.0 // 目标朝向面对施法者 ±90° 时判定看眼命中
	DefaultTetherInterceptCm   = int32(80)
	DefaultProjectileHitRadCm  = int32(60)
	DefaultObstacleBlockRadCm    = int32(80)
	DefaultObstacleMaxHP         = int32(300)
	DefaultZonePurgeRadiusCm     = int32(400)
	DefaultChainMaxJumps         = 3
	DefaultChainJumpRangeCm      = int32(600)
	DefaultProjectileSpeedCmSec  = 1500.0
	DefaultProjectileRangeCm     = 1500.0
	DefaultReflectMinRangeCm     = 1200.0
	DefaultReflectMinDuration    = 2 * time.Second
	DefaultProjectileExpireSlack = 200 * time.Millisecond
	DefaultZoneDuration          = 5 * time.Second
	DefaultZoneTickPeriod        = 500 * time.Millisecond
	DefaultObstacleDuration      = 6 * time.Second
	DefaultTetherDuration        = 6 * time.Second

	// 系统内置 EffectID 命名常量（零魔法字符串）
	SysEffectIDBroken        = "sys_broken"
	SysEffectIDParryWindow   = "sys_parry_window"
	SysEffectIDBlocking      = "sys_blocking"
	SysEffectIDDodgeIFrame   = "sys_dodge_iframe"
	SysEffectIDTechRollInv   = "sys_tech_roll_invuln"
	SysEffectIDCounterThrust = "sys_counter_thrust"
	SysEffectIDCounterSweep  = "sys_counter_sweep"
	SysEffectIDCounterBurst  = "sys_counter_burst"
	SysEffectIDBattleCry     = "skill_battle_cry"
	SysEffectPrefixSkillBuff = "skill_buff_"
	SysEffectPrefixItemBuff  = "item_buff_"
	DefaultWildMonsterName   = "WildMonster"

	DefaultDRWindow            = 10 * time.Second       // Boss / PvP 同类型 DR 10 秒窗口
	DefaultInCombatDuration    = 5 * time.Second        // 默认脱战计时 5 秒
	DefaultInputBufferWindow   = 200 * time.Millisecond // 无 GCD 动作 200ms 预输入缓冲
	DefaultKiPulseWindow       = 800 * time.Millisecond // 仁王残心精力回收窗口 800ms
	DefaultStaminaRegenDelay   = 1 * time.Second        // 消耗精力后 1 秒开始自动回复
	DefaultPoiseRegenDelay     = 3 * time.Second        // 停止受削韧后 3 秒开始回定力
	DefaultParryWindow         = 280 * time.Millisecond // 网游校准精准弹反窗
	DefaultParryMissCooldown   = 300 * time.Millisecond // 空挥弹反惩罚冷却
	DefaultTechRollInvuln      = 400 * time.Millisecond // 倒地受身短暂无敌帧
	DefaultBrokenDuration      = 3 * time.Second        // 破防/失衡默认持续时长
	DefaultCleanseUnstoppable  = 1500 * time.Millisecond
	DefaultMonsterMaxHP        = int32(240)
	DefaultMonsterAttack       = int32(35)
	DefaultMonsterDefense      = int32(5)
	DefaultMonsterAggroCm      = int32(800)
	DefaultMonsterLeashCm      = int32(2500)
	DefaultMonsterRespawnMs    = int32(3000)
	DefaultPatrolMonsterCnt    = 16
	dynamicRingBaseRadiusCm    = 4000.0
	dynamicRingRadiusStepCm    = 250.0
	dynamicRingMaxOffset       = 4
)

// 强类型错误常量。
var (
	ErrUnitNotFound     = errors.New("combat unit not found")
	ErrSkillNotFound    = errors.New("skill not defined")
	ErrSkillNotLearned  = errors.New("skill not learned")
	ErrEffectNotFound   = errors.New("combat effect not defined")
	ErrCasterDead       = errors.New("caster is dead")
	ErrInvalidTarget    = errors.New("invalid or dead target")
	ErrFriendlyTarget   = errors.New("cannot attack friendly faction")
	ErrSafeZoneNoPvP    = errors.New("pvp disabled in safe zone")
	ErrSafeZoneNoCombat = errors.New("combat disabled in safe zone")
	ErrOutOfRange       = errors.New("target out of skill range")
	ErrOnCooldown       = errors.New("skill is on cooldown")
	ErrDuplicateCast    = errors.New("duplicate cast request")
	ErrNotDead          = errors.New("unit is not dead")
	ErrFullHP           = errors.New("unit is already at full hp")
	ErrBlockedByTag     = errors.New("action blocked by gameplay tag")
	ErrBlockedByState   = errors.New("action blocked by atomic state")
	ErrSchoolLocked     = errors.New("skill school locked by interrupt")
	ErrAlreadyCasting   = errors.New("caster is already executing a skill")
	ErrLineOfSightBlock = errors.New("target blocked by 3d line of sight")
	ErrInsufficientStam = errors.New("insufficient stamina")
	ErrNotKnockedDown   = errors.New("unit is not knocked down")
	ErrNoKiPulseWindow  = errors.New("no active ki pulse window")
)

// UnitKind 区分玩家、普通怪、精英怪与 Boss（用于 DR 递减与处决模式判定）。
type UnitKind uint8

const (
	UnitKindPlayer UnitKind = iota
	UnitKindNormalMonster
	UnitKindEliteMonster
	UnitKindBoss
)

// ActionFlag 第 1 层原子能力禁止位（uint64 位掩码 + 引用计数，逻辑 OR 生效）。
type ActionFlag uint64

const (
	ActionNone           ActionFlag = 0
	ActionNoMove         ActionFlag = 1 << iota // 禁止自主移动
	ActionNoTurn                                // 禁止自主转向
	ActionNoJump                                // 封轻功 / 禁跳
	ActionNoMount                               // 禁骑乘
	ActionNoBasicAttack                         // 禁普攻（缴械）
	ActionNoCastActive                          // 禁主动技能（沉默）
	ActionNoCastMovement                        // 禁位移技能（定身/缚足）
	ActionNoCastCleanse                         // 禁解控技能（压制/金身）
	ActionNoUseItem                             // 禁使用道具（禁物）
	ActionNoPassive                             // 禁被动效果（破坏 Break）
	ActionBreakChannel                          // 施加瞬间打断读条/引导
)

// DefenseFlag 第 4 层原子交互与防御特权位（uint64 位掩码 + 引用计数，逻辑 OR 生效）。
type DefenseFlag uint64

const (
	DefenseNone            DefenseFlag = 0
	DefenseUntargetable    DefenseFlag = 1 << iota // 不可选中
	DefenseInvulnerable                            // 完全无敌（免伤免控）
	DefenseEvade                                   // 闪避无敌帧（触发 OnEvadeHit）
	DefensePerfectParry                            // 精准弹反打铁窗（触发 OnParrySuccess）
	DefenseBlocking                                // 普通举盾格挡
	DefenseUnstoppable                             // 霸体（完全免疫硬控与强制位移）
	DefenseImmuneCC                                // 全控制免疫（硬控+软控全拒）
	DefenseImmunePhysical                          // 物理免伤
	DefenseImmuneMagic                             // 法术免伤
	DefenseImmuneTrue                              // 真伤免伤
	DefenseStealth                                 // 隐身/潜行
	DefenseTrueSight                               // 真视
	DefenseUndying                                 // 锁血不死（HP >= 1）
	DefenseNoUnitCollision                         // 穿人破堵门
	DefenseIgnoreTerrain                           // 穿墙位移态
	DefenseHealBlock                               // 禁疗
	DefenseBlind                                   // 致盲（普攻必 Miss）
	DefenseGroundProtect                           // 倒地扫地保护
)

// BehaviorType 第 2 层行为接管枚举（单槽互斥 + 优先级仲裁）。
type BehaviorType uint8

const (
	BehaviorNone BehaviorType = iota
	BehaviorSleep
	BehaviorFear
	BehaviorCharm
	BehaviorTaunt
	BehaviorPolymorph
	BehaviorMindControl
)

// 行为接管默认优先级常量。
const (
	BehaviorPrioritySleep       int32 = 10
	BehaviorPriorityFear        int32 = 20
	BehaviorPriorityCharm       int32 = 25
	BehaviorPriorityTaunt       int32 = 30
	BehaviorPriorityPolymorph   int32 = 35
	BehaviorPriorityMindControl int32 = 50
)

// MotionType 第 3 层强制物理运动通道类型。
type MotionType uint8

const (
	MotionNone MotionType = iota
	MotionPull      // 持续牵引/漩涡（XY 矢量叠加，优先级 20）
	MotionKnockdown // 倒地态（可受身，优先级 30）
	MotionKnockback // 水平击退（撞墙触发 OnWallCollide，优先级 40）
	MotionAirborne  // 垂直击飞抛物线（可刷新连招，落地 OnLand，优先级 50）
	MotionDash      // 自身冲锋/闪避位移（优先级 60）
	MotionSlamDown  // 空中击落下砸（强制中断浮空，落地 OnLand，优先级 75）
	MotionAttach    // 抓取/处决锁位（最高独占，优先级 100）
)

// 运动通道默认优先级常量。
const (
	MotionPriorityPull      int32 = 20
	MotionPriorityKnockdown int32 = 30
	MotionPriorityKnockback int32 = 40
	MotionPriorityAirborne  int32 = 50
	MotionPriorityDash      int32 = 60
	MotionPrioritySlamDown  int32 = 75
	MotionPriorityAttach    int32 = 100
)

// MotionOverlapPolicy 同通道重复施加运动时的仲裁策略。
type MotionOverlapPolicy uint8

const (
	MotionOverlapOverride  MotionOverlapPolicy = iota // 后到覆盖
	MotionOverlapVectorSum                            // 矢量叠加（用于牵引漩涡）
	MotionOverlapExtend                               // 刷新/延长浮空（用于浮空连招）
)

// MotionDirMode 强制位移方向计算模式。
type MotionDirMode uint8

const (
	MotionDirAwayFromSource MotionDirMode = iota // 远离来源（击退）
	MotionDirTowardSource                        // 朝向来源（牵引）
	MotionDirCasterFacing                        // 沿施法者朝向（冲锋）
	MotionDirFixedVector                         // 固定方向向量
)

// CueAnimOverride 第 6 层表现动画单槽优先级覆写枚举。
type CueAnimOverride uint8

const (
	CueAnimNone CueAnimOverride = iota
	CueAnimHitstun
	CueAnimSleep
	CueAnimBroken
	CueAnimStun
	CueAnimKnockback
	CueAnimKnockdown
	CueAnimAirborne
	CueAnimSlamDown
	CueAnimPetrify
	CueAnimFreeze
	CueAnimStasis
)

// CueAnimPriority 返回动画覆写的裁决优先级。
func CueAnimPriority(a CueAnimOverride) int32 {
	switch a {
	case CueAnimStasis:
		return 100
	case CueAnimFreeze:
		return 90
	case CueAnimPetrify:
		return 85
	case CueAnimSlamDown:
		return 75
	case CueAnimAirborne:
		return 70
	case CueAnimKnockdown:
		return 65
	case CueAnimKnockback:
		return 60
	case CueAnimStun:
		return 50
	case CueAnimBroken:
		return 45
	case CueAnimSleep:
		return 40
	case CueAnimHitstun:
		return 20
	default:
		return 0
	}
}

// AttrKey 属性管线强类型槽位索引（固定数组零分配）。
type AttrKey uint8

const (
	AttrMaxHP AttrKey = iota
	AttrAttack
	AttrDefense
	AttrMoveSpeed
	AttrCritChanceBps   // 暴击率（万分比）
	AttrCritMultBps     // 暴击倍率（万分比，默认 15000）
	AttrDodgeChanceBps  // 闪避率（万分比）
	AttrDamageBonusBps  // 造成伤害加成（万分比）
	AttrDamageTakenBps  // 受到伤害倍率（万分比，10000=1.0）
	AttrDamageReduceBps // 百分比减伤（特殊聚合：DamageReduceMax 不可叠加取最高值）
	AttrTenacityBps     // 韧性（万分比，上限 7500）
	AttrHealReceivedBps // 受治疗效率（万分比，默认 10000）
	AttrThreatMulBps    // 仇恨倍率（万分比，默认 10000）
	AttrStaminaRegenBps // 精力回复倍率（万分比，默认 10000）
	AttrPoiseRegenBps   // 定力回复倍率（万分比，默认 10000）
	AttrCount
)

// AttrModOp 属性修饰运算类型。
type AttrModOp uint8

const (
	AttrOpFlatAdd         AttrModOp = iota // 基础加法累加
	AttrOpPctAdd                           // 百分比加法累加（万分比）
	AttrOpPctMul                           // 独立乘区连乘（万分比，10000=1.0）
	AttrOpFinalFlat                        // 最终固定加减
	AttrOpOverride                         // 最高优先级直接覆写（如变形锁速）
	AttrOpSlowMax                          // 移速减速专用：不可叠加，取最强减速 + 保底移速
	AttrOpDamageReduceMax                  // 减伤专用：不可叠加，取最高减伤值
)

// DamageSchool 伤害/技能系别（用于免伤与打断封系 SchoolLockout）。
type DamageSchool uint8

const (
	SchoolPhysical DamageSchool = iota
	SchoolFire
	SchoolFrost
	SchoolLightning
	SchoolShadow
	SchoolHoly
	SchoolTrue
)

// ShieldType 护盾可吸收的伤害系别。
type ShieldType uint8

const (
	ShieldAll ShieldType = iota
	ShieldPhysical
	ShieldMagic
)

// AttackForm 动作博弈攻击形态枚举（打铁/识破/跳踩/抓投/红光破招）。
type AttackForm uint8

const (
	AttackFormNormal AttackForm = iota // 常规挥砍（可格挡/弹反）
	AttackFormThrust                   // 突刺危招（可识破）
	AttackFormSweep                    // 下段横扫（跳跃 Z>0 免疫、可踩头）
	AttackFormGrab                     // 抓投危招（无视格挡/弹反，须闪避）
	AttackFormBurst                    // 红光蓄力（可妖反/打断）
)

// BypassFlag 攻击穿透标记位。
type BypassFlag uint32

const (
	BypassNone        BypassFlag = 0
	BypassBlock       BypassFlag = 1 << iota // 无视普通格挡
	BypassParry                              // 无视精准弹反（红光不可卸势）
	BypassUnstoppable                        // 无视普通霸体（抓投/压制）
	BypassShield                             // 穿透护盾直接扣血
)

// FinisherMode 多人副本防坑队友的双模式处决。
type FinisherMode uint8

const (
	FinisherFullLock    FinisherMode = iota // 1v1 / 小怪锁位处决演出
	FinisherOpenStagger                     // Boss 战开放失衡倒地窗口，不无敌防坑队友
)

// SyncScope 百人团战 Buff 三级同步可见范围。
type SyncScope uint8

const (
	SyncScopeSelfOnly SyncScope = iota
	SyncScopeTargetAndParty
	SyncScopeAOIAll
)

// EffectDurationType 统一 Effect 生命周期类型。
type EffectDurationType uint8

const (
	DurationInstant EffectDurationType = iota
	DurationTimed
	DurationInfinite
)

// StackScope Buff 叠层分组维度。
type StackScope uint8

const (
	StackScopeByTarget StackScope = iota // 目标全局共享同一组
	StackScopeByCaster                   // 按 (EffectID, SourceID) 独立分组
)

// StackPolicy Buff 6 种叠层策略。
type StackPolicy uint8

const (
	StackPolicyIndependent          StackPolicy = iota // 独立实例共存
	StackPolicyRefreshDuration                         // 不叠层仅刷新时长
	StackPolicyStackAndRefresh                         // 叠层并刷新总时长
	StackPolicyStackIndependentTimer                   // 每层独立过期计时队列
	StackPolicyExtendDuration                          // 累加剩余时长（带上限）
	StackPolicyHighestMagnitudeWins                    // 高优生效、低优 Suppressed 挂起无缝顶替
)

// ExpirePolicy Buff 到期掉层策略。
type ExpirePolicy uint8

const (
	ExpireAll ExpirePolicy = iota // 到期整组清除
	ExpireDecayOne                // 到期减 1 层并重置单层计时
)

// AttrCaptureMode DoT/HoT 属性捕获模式。
type AttrCaptureMode uint8

const (
	CaptureDynamic  AttrCaptureMode = iota // 每跳实时读取施法者属性
	CaptureSnapshot                        // 挂入瞬间快照锁死施法者属性
)

// DRGroup 同类型控制递减分组（仅 Boss 与 PvP 玩家启用，10s 窗口 100% -> 50% -> 免疫）。
type DRGroup uint8

const (
	DRGroupNone DRGroup = iota
	DRGroupStun         // 眩晕 / 冰冻 / 石化
	DRGroupRoot         // 定身 / 缠绕
	DRGroupSilence      // 沉默
	DRGroupIncapacitate // 睡眠 / 恐惧 / 魅惑 / 嘲讽 / 变形
	DRGroupDisplacement // 击飞 / 击落 / 击退 / 倒地
)

// DispelCategory 驱散分类。
type DispelCategory uint8

const (
	DispelNone DispelCategory = iota
	DispelMagic
	DispelPoison
	DispelCurse
	DispelCCHard
	DispelCCSoft
	DispelSlow
)

// DispelLevel 驱散等级（1 普通 / 2 强力 / 3 不可驱散）。
type DispelLevel uint8

const (
	DispelLevelNormal DispelLevel = 1
	DispelLevelStrong DispelLevel = 2
	DispelLevelNone   DispelLevel = 3
)

// TriggerEvent 本地无锁战斗事件总线触发时机。
type TriggerEvent uint8

const (
	TriggerNone TriggerEvent = iota
	TriggerOnApply
	TriggerOnExpire
	TriggerOnDispel
	TriggerOnDealDamage
	TriggerOnTakeDamage
	TriggerOnCrit
	TriggerOnKill
	TriggerOnWallCollide
	TriggerOnLand
	TriggerOnParrySuccess
	TriggerOnEvadeHit
	TriggerOnInterruptSuccess
	TriggerOnBreak
)

// TriggerTarget 触发子效果的目标指向。
type TriggerTarget uint8

const (
	TriggerTargetSelf     TriggerTarget = iota // Buff 宿主自身
	TriggerTargetAttacker                      // 攻击者 / 事件发起方
	TriggerTargetVictim                        // 受击者 / 事件目标方
	TriggerTargetSource                        // Buff 原始施加者
)

// InstantOpKind 瞬时算子类型。
type InstantOpKind uint8

const (
	InstantOpNone InstantOpKind = iota
	InstantOpDamage
	InstantOpHeal
	InstantOpShield
	InstantOpPoiseDamage
	InstantOpDispel
	InstantOpResetCooldown
	InstantOpRestoreStamina
	InstantOpGrantEmpower
	InstantOpDismount
	InstantOpSchoolLockout
	InstantOpBlink
	InstantOpShadowstep
	InstantOpSwapPosition
	InstantOpZonePurge
)

// ThreatOpKind 仇恨操作类型。
type ThreatOpKind uint8

const (
	ThreatOpNone ThreatOpKind = iota
	ThreatOpAddFlat
	ThreatOpCopyTopPlusPct // 嘲讽：复制第一仇恨 + 百分比
	ThreatOpClearAll       // 脱战清仇恨
	ThreatOpReducePct
)

// SkillCastMode 技能施法模式（无 GCD 动作节奏）。
type SkillCastMode uint8

const (
	CastModeInstant SkillCastMode = iota
	CastModeCastTime
	CastModeChannel
	CastModePassive
)

// ActionInputType 动作指令输入（对应高频 CombatAction RPC）。
type ActionInputType uint8

const (
	ActionInputParry ActionInputType = iota
	ActionInputBlockStart
	ActionInputBlockEnd
	ActionInputDodge
	ActionInputKiPulse
	ActionInputTechRoll
	ActionInputCancelCast
	ActionInputCounterThrust
	ActionInputCounterSweep
	ActionInputCounterBurst
)

// ReactionTriggerType 状态反应触发模式。
type ReactionTriggerType uint8

const (
	ReactionTriggerUnitTags     ReactionTriggerType = iota // 单位异常 Tag 组合（混沌/碎冰）
	ReactionTriggerZoneDelivery                            // GW2 风格 Zone × Delivery 领域终结技联携
)

// CastPhase 技能施法生命周期阶段。
type CastPhase uint8

const (
	CastPhaseIdle CastPhase = iota
	CastPhaseWindup
	CastPhaseChannel
	CastPhaseRecovery
	CastPhaseInterrupted
)

// TargetFilterRelation 目标阵营/组队过滤关系。
type TargetFilterRelation uint8

const (
	FilterEnemy TargetFilterRelation = iota
	FilterFriendly
	FilterParty // 小队/团队直连优化（O(N) 跳过全图空间扫描）
	FilterSelf
	FilterAny
)

// TargetSortOrder AOE 截断排序策略。
type TargetSortOrder uint8

const (
	SortNearest TargetSortOrder = iota
	SortLowestHP
	SortHighestThreat
)

// DeliveryType 投送载体类型（彻底解耦“怎么打到人”与“打中产生什么效果”）。
type DeliveryType uint8

const (
	DeliverySingleTarget DeliveryType = iota
	DeliveryCircleAOE
	DeliverySectorAOE
	DeliveryRectAOE
	DeliveryProjectile
	DeliveryGroundZone
	DeliveryChain
	DeliveryObstacle
)

// StatePresetID 30 种标准效果预设标识符（单一数据源）。
type StatePresetID string

const (
	PresetNone        StatePresetID = ""
	PresetHitstun     StatePresetID = "HITSTUN"
	PresetStun        StatePresetID = "STUN"
	PresetRoot        StatePresetID = "ROOT"
	PresetNoJump      StatePresetID = "NO_JUMP"
	PresetGrounded    StatePresetID = "GROUNDED"
	PresetSilence     StatePresetID = "SILENCE"
	PresetDisarm      StatePresetID = "DISARM"
	PresetBlind       StatePresetID = "BLIND"
	PresetSlow        StatePresetID = "SLOW"
	PresetFreeze      StatePresetID = "FREEZE"
	PresetPetrify     StatePresetID = "PETRIFY"
	PresetSleep       StatePresetID = "SLEEP"
	PresetKnockup     StatePresetID = "KNOCKUP"
	PresetAirSlam     StatePresetID = "AIR_SLAM"
	PresetKnockdown   StatePresetID = "KNOCKDOWN"
	PresetKnockback   StatePresetID = "KNOCKBACK"
	PresetPull        StatePresetID = "PULL"
	PresetTaunt       StatePresetID = "TAUNT"
	PresetFear        StatePresetID = "FEAR"
	PresetCharm       StatePresetID = "CHARM"
	PresetSuppression StatePresetID = "SUPPRESSION"
	PresetPolymorph   StatePresetID = "POLYMORPH"
	PresetBroken      StatePresetID = "BROKEN"
	PresetConfusion   StatePresetID = "CONFUSION"
	PresetParry       StatePresetID = "PARRY"
	PresetEvade       StatePresetID = "EVADE"
	PresetUnstoppable StatePresetID = "UNSTOPPABLE"
	PresetStasis      StatePresetID = "STASIS"
	PresetGuardLink   StatePresetID = "GUARD_LINK"
	PresetStealth     StatePresetID = "STEALTH"
	PresetAntiHeal    StatePresetID = "ANTI_HEAL"
	PresetHealBlock   StatePresetID = "HEAL_BLOCK"
)
