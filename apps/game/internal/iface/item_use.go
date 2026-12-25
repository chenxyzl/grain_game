package iface

import (
	"context"
	"time"

	"grain_game/apps/shared/identity"
)

// CombatItemEffectRequest carries consumable healing or buff parameters to World CombatActor.
type CombatItemEffectRequest struct {
	HealAmount      int32
	BuffAttackBonus int32
	BuffDurationSec int32
	EffectSourceID  uint32
}

// CombatItemEffectReply reports the authoritative combat effect outcome from World CombatActor.
type CombatItemEffectReply struct {
	Healed      int32
	CurrentHP   int32
	MaxHP       int32
	BuffApplied bool
}

// ItemUseRequest specifies the item instance and optional parameters for Bag.UseItem.
type ItemUseRequest struct {
	ItemUID  identity.ItemUID
	Count    int32
	TargetID uint64
	Param    string
}

// ItemUseContext supplies validated item metadata and sibling module interfaces to an ItemUseHandler.
type ItemUseContext struct {
	Ctx      context.Context
	Call     *ClientCall
	Player   IPlayer
	Bag      IBag
	Equip    IEquip
	Wallet   IWallet
	Mount    IMount
	Ach      IAchievement
	Attr     IAttr
	Now      time.Time
	Item     BagItem
	Template ItemTemplate
	Count    int32
	TargetID uint64
	Param    string
}

// ItemUseResult summarizes all side effects produced by using an item.
type ItemUseResult struct {
	ItemUID         identity.ItemUID
	TemplateID      uint64
	ConsumedCount   int32
	RemainingCount  int32
	EffectType      ItemUseEffectType
	EquippedSlot    EquipSlot
	Healed          int32
	CurrentHP       int32
	MaxHP           int32
	BuffApplied     bool
	GoldDelta       int64
	GemsDelta       int64
	UnlockedMountID uint32
	ExpandedBagType BagType
	NewBagCapacity  int32
	GrantedItems    []BagItem
	CooldownGroup   string
	CooldownEndMs   int64
}

// ItemUseHandler defines a stateless two-phase strategy for using a specific item effect or category.
//   - Validate(u) MUST be side-effect free and reject invalid preconditions before any item deduction.
//   - Execute(u) applies the gameplay effect; if SelfConsumes() is false and Execute returns an error,
//     Bag atomically rolls back the item deduction and skips cooldown recording.
//   - SelfConsumes() returns true when the handler takes ownership of moving/consuming the item itself
//     (e.g., equipping moves the item from Bag to Equip slot).
type ItemUseHandler interface {
	SelfConsumes() bool
	Validate(u *ItemUseContext) error
	Execute(u *ItemUseContext) (*ItemUseResult, error)
}
