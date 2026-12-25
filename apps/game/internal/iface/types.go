package iface

import (
	"errors"
	"strings"
)

type EquipSlot string

const (
	SlotNone      EquipSlot = ""
	SlotWeapon    EquipSlot = "weapon"
	SlotArmor     EquipSlot = "armor"
	SlotBoots     EquipSlot = "boots"
	SlotAccessory EquipSlot = "accessory"
)

type CurrencyType string

const (
	CurrencyGold CurrencyType = "gold"
	CurrencyGems CurrencyType = "gems"
)

const (
	AchievementFirstKill  = "first_kill"
	AchievementFirstEquip = "first_equip"
)

var (
	ErrInsufficientFunds   = errors.New("insufficient currency balance")
	ErrInvalidAmount       = errors.New("amount must be positive")
	ErrMountNotOwned       = errors.New("mount not owned")
	ErrAchievementNotFound = errors.New("achievement not defined")
	ErrAchievementUnlocked = errors.New("achievement already unlocked")
	ErrQuestNotFound       = errors.New("quest not defined")
	ErrQuestNotAccepted    = errors.New("quest not accepted")
	ErrQuestNotCompleted   = errors.New("quest objective not completed")
	ErrQuestAlreadyClaimed = errors.New("quest reward already claimed")
)

type QuestDef struct {
	QuestID            string
	Title              string
	TargetNPCTemplate  uint32
	RequiredKills      int32
	RewardGold         int64
	RewardItemTemplate uint64
	RewardItemCount    int32
}

type QuestProgress struct {
	QuestID   string `json:"questId"`
	Accepted  bool   `json:"accepted"`
	Kills     int32  `json:"kills"`
	Completed bool   `json:"completed"`
	Claimed   bool   `json:"claimed"`
}

type MountDef struct {
	MountID      uint32
	Name         string
	SpeedBonusCm uint32
}

type AchievementDef struct {
	ID         string
	Title      string
	RewardGold int64
}

type AttrProfile struct {
	MaxHP         int32
	Attack        int32
	Defense       int32
	SpeedCm       uint32
	AttackSpeedMs uint32
	RadiusCm      uint32
	WeaponModel   uint32
	Faction       uint32
	MountID       uint32
	CurrentHP     int32
	HasCurrentHP  bool
}

func DefaultAttrProfile() AttrProfile {
	return AttrProfile{
		MaxHP:         1000,
		Attack:        50,
		Defense:       20,
		SpeedCm:       600,
		AttackSpeedMs: 1000,
		RadiusCm:      40,
		WeaponModel:   1,
		Faction:       1,
	}
}

func DefaultQuestDefs() map[string]QuestDef {
	return map[string]QuestDef{
		"q_frontier_hunt": {
			QuestID:            "q_frontier_hunt",
			Title:              "Clear Frontier Patrol",
			TargetNPCTemplate:  1,
			RequiredKills:      2,
			RewardGold:         500,
			RewardItemTemplate: TplFrontierGreatsword,
			RewardItemCount:    1,
		},
	}
}

func DefaultMountDefs() map[uint32]MountDef {
	return map[uint32]MountDef{
		1: {MountID: 1, Name: "Frontier Steed", SpeedBonusCm: 300},
		2: {MountID: 2, Name: "Armored Warhorse", SpeedBonusCm: 420},
	}
}

func DefaultAchievementDefs() map[string]AchievementDef {
	return map[string]AchievementDef{
		AchievementFirstKill:  {ID: AchievementFirstKill, Title: "First Blood", RewardGold: 100},
		AchievementFirstEquip: {ID: AchievementFirstEquip, Title: "Armed and Ready", RewardGold: 100},
	}
}

// EncodeBsonKey escapes MongoDB reserved map key characters ('.' and '$') while leaving normal keys untouched.
func EncodeBsonKey(k string) string {
	if !strings.ContainsAny(k, ".$%") {
		return k
	}
	return strings.NewReplacer("%", "%25", ".", "%2E", "$", "%24").Replace(k)
}

// DecodeBsonKey reverses EncodeBsonKey.
func DecodeBsonKey(k string) string {
	if !strings.Contains(k, "%") {
		return k
	}
	return strings.NewReplacer("%24", "$", "%2E", ".", "%25", "%").Replace(k)
}
