package iface

import "errors"

// 技能养成与技能链配置常量（严禁魔法数字）。
const (
	DefaultSkillLevel   uint32 = 1
	MaxSkillLevel       uint32 = 10
	MaxSkillChainSlots  uint32 = 4
	MaxSkillChainLength int    = 6
	MaxActiveTalents    int    = 8
	LongCooldownMinMs   int64  = 30_000 // >= 30s 的长冷却技能写入 CharSkills 持久化防下线洗 CD
)

var (
	ErrSkillNotDefined       = errors.New("skill not defined in combat catalog")
	ErrSkillAlreadyMaxLevel  = errors.New("skill already at max level")
	ErrTalentNotDefined      = errors.New("talent effect not defined in combat catalog")
	ErrTalentNotInfinite     = errors.New("talent effect must have infinite duration")
	ErrTalentNotAllowed      = errors.New("effect is not an equippable player talent")
	ErrTooManyTalents        = errors.New("active talents exceed max limit")
	ErrInvalidSkillChainSlot = errors.New("invalid skill chain slot")
	ErrSkillChainTooLong     = errors.New("skill chain exceeds max length")
	ErrSkillChainUnlearned   = errors.New("skill chain contains unlearned skill")
)

// SkillChainSnapshot 是单个自定义技能链槽位的不可变值快照（禁止泄漏可变模型指针）。
type SkillChainSnapshot struct {
	Slot     uint32
	SkillIDs []uint32
}

// SkillProfileSnapshot 是角色技能档案的不可变值快照，用于 RPC 返回与向 World CombatActor 同步。
type SkillProfileSnapshot struct {
	Learned       map[uint32]uint32
	LearnedIDs    []uint32
	Talents       []string
	Chains        []SkillChainSnapshot
	LongCooldowns map[uint32]int64 // skillID -> readyAtUnixMs
}

// ISkill 归属 PlayerActor 独占的无锁技能养成模块（自动绑定 *player_model.CharSkills）。
type ISkill interface {
	IPlayerModule
	EnsureStarterSkills()
	LearnSkill(skillID uint32) (uint32, error)
	UpgradeSkill(skillID uint32) (uint32, error)
	HasSkill(skillID uint32) bool
	SkillLevel(skillID uint32) uint32
	SetTalents(talentEffectIDs []string) ([]string, error)
	SaveSkillChain(slot uint32, skillIDs []uint32) (SkillChainSnapshot, error)
	RecordLongCooldown(skillID uint32, readyAtUnixMs int64)
	PruneExpiredCooldowns(nowUnixMs int64)
	ProfileSnapshot(nowUnixMs int64) SkillProfileSnapshot
}
