package iface

import (
	"errors"
	"strings"

	"grain_game/apps/shared/identity"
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

var (
	ErrItemNotFound        = errors.New("item not found in bag")
	ErrItemNotEquippable   = errors.New("item is not equippable")
	ErrAlreadyEquipped     = errors.New("item already equipped")
	ErrSlotEmpty           = errors.New("equipment slot is empty")
	ErrBagFull             = errors.New("bag capacity exceeded")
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

type ItemTemplate struct {
	TemplateID   uint64
	Name         string
	Slot         EquipSlot
	MaxStack     int32
	BonusMaxHP   int32
	BonusAttack  int32
	BonusDefense int32
	BonusSpeedCm uint32
	WeaponModel  uint32
}

type BagItem struct {
	UID        identity.ItemUID `json:"uid,string"`
	TemplateID uint64           `json:"templateId"`
	Count      int32            `json:"count"`
}

type InventorySnapshot struct {
	Bag      []BagItem             `json:"bag"`
	Equipped map[EquipSlot]BagItem `json:"equipped"`
}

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

func DefaultItemTemplates() map[uint64]ItemTemplate {
	return map[uint64]ItemTemplate{
		101: {TemplateID: 101, Name: "Iron Sword", Slot: SlotWeapon, MaxStack: 1, BonusAttack: 30, WeaponModel: 2},
		102: {TemplateID: 102, Name: "Frontier Greatsword", Slot: SlotWeapon, MaxStack: 1, BonusAttack: 75, WeaponModel: 5},
		201: {TemplateID: 201, Name: "Scout Armor", Slot: SlotArmor, MaxStack: 1, BonusMaxHP: 300, BonusDefense: 20},
		301: {TemplateID: 301, Name: "Ranger Boots", Slot: SlotBoots, MaxStack: 1, BonusSpeedCm: 80},
		501: {TemplateID: 501, Name: "Wolf Pelt", MaxStack: 20},
		601: {TemplateID: 601, Name: "Health Potion", MaxStack: 20},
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
			RewardItemTemplate: 102,
			RewardItemCount:    1,
		},
	}
}

func DefaultMountDefs() map[uint32]MountDef {
	return map[uint32]MountDef{
		1: {MountID: 1, Name: "Frontier Steed", SpeedBonusCm: 300},
	}
}

func DefaultAchievementDefs() map[string]AchievementDef {
	return map[string]AchievementDef{
		"first_kill":  {ID: "first_kill", Title: "First Blood", RewardGold: 100},
		"first_equip": {ID: "first_equip", Title: "Armed and Ready", RewardGold: 100},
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
