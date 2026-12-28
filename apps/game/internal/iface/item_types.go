package iface

import (
	"errors"

	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/table"
)

// ItemCategory defines the top-level classification encoded in the millions digit of TemplateID (tid / 1_000_000).
type ItemCategory uint8

const (
	ItemCategoryUnknown    ItemCategory = 0
	ItemCategoryEquipment  ItemCategory = ItemCategory(table.ItemCatEquipment)  // 1_xx_xxxx 装备
	ItemCategoryConsumable ItemCategory = ItemCategory(table.ItemCatConsumable) // 2_xx_xxxx 消耗品
	ItemCategoryMaterial   ItemCategory = ItemCategory(table.ItemCatMaterial)   // 3_xx_xxxx 材料
	ItemCategoryQuest      ItemCategory = ItemCategory(table.ItemCatQuest)      // 4_xx_xxxx 任务道具
	ItemCategoryCurrency   ItemCategory = ItemCategory(table.ItemCatCurrency)   // 5_xx_xxxx 货币
)

func (c ItemCategory) String() string {
	switch c {
	case ItemCategoryEquipment:
		return "equipment"
	case ItemCategoryConsumable:
		return "consumable"
	case ItemCategoryMaterial:
		return "material"
	case ItemCategoryQuest:
		return "quest"
	case ItemCategoryCurrency:
		return "currency"
	default:
		return "unknown"
	}
}

// ItemSubType is the globally unique fine-grained type encoded in TemplateID (tid / 10_000 = CC*100 + SS).
type ItemSubType uint16

const (
	SubTypeNone          ItemSubType = 0
	SubTypeWeapon        ItemSubType = ItemSubType(table.ItemSubWeapon)        // 101_xxxx 武器
	SubTypeArmor         ItemSubType = ItemSubType(table.ItemSubArmor)         // 102_xxxx 防具
	SubTypeBoots         ItemSubType = ItemSubType(table.ItemSubBoots)         // 103_xxxx 战靴
	SubTypeAccessory     ItemSubType = ItemSubType(table.ItemSubAccessory)     // 104_xxxx 饰品
	SubTypePotion        ItemSubType = ItemSubType(table.ItemSubPotion)        // 201_xxxx 生命药水
	SubTypeElixir        ItemSubType = ItemSubType(table.ItemSubElixir)        // 202_xxxx 增益药剂
	SubTypeCurrencyPouch ItemSubType = ItemSubType(table.ItemSubCurrencyPouch) // 203_xxxx 货币袋
	SubTypeLootBox       ItemSubType = ItemSubType(table.ItemSubLootBox)       // 204_xxxx 宝箱/补给箱
	SubTypeMountToken    ItemSubType = ItemSubType(table.ItemSubMountToken)    // 205_xxxx 坐骑契约
	SubTypeBagExpansion  ItemSubType = ItemSubType(table.ItemSubBagExpansion)  // 206_xxxx 背包扩容卷轴
	SubTypeCraftMaterial ItemSubType = ItemSubType(table.ItemSubCraftMaterial) // 301_xxxx 打造材料
	SubTypeQuestToken    ItemSubType = ItemSubType(table.ItemSubQuestToken)    // 401_xxxx 任务信物
)

// Built-in canonical structured TemplateIDs (CC_SS_NNNN).
const (
	TplIronSword          uint64 = 1010001
	TplFrontierGreatsword uint64 = 1010002
	TplScoutArmor         uint64 = 1020001
	TplRangerBoots        uint64 = 1030001
	TplGuardianRing       uint64 = 1040001
	TplHealthPotion       uint64 = 2010001
	TplFuryElixir         uint64 = 2020001
	TplGoldPouch          uint64 = 2030001
	TplSupplyChest        uint64 = 2040001
	TplWarhorseWhistle    uint64 = 2050001
	TplBagExpansionScroll uint64 = 2060001
	TplWolfPelt           uint64 = 3010001
	TplPatrolOrders       uint64 = 4010001
)

// O(1) structured TemplateID helpers (zero table lookup required).
func ItemCategoryOf(templateID uint64) ItemCategory {
	return ItemCategory(table.ItemCategoryOf(templateID))
}

func ItemSubTypeOf(templateID uint64) ItemSubType {
	return ItemSubType(table.ItemSubTypeOf(templateID))
}

func ItemSeqOf(templateID uint64) uint32 {
	return table.ItemSeqOf(templateID)
}

func MakeItemTemplateID(subType ItemSubType, seq uint32) uint64 {
	return table.MakeItemTemplateID(uint16(subType), seq)
}

// ItemQuality defines rarity tiers used for display, sorting, and drop rules.
type ItemQuality uint8

const (
	QualityCommon    ItemQuality = ItemQuality(table.ItemRareCommon)    // 白
	QualityUncommon  ItemQuality = ItemQuality(table.ItemRareUncommon)  // 绿
	QualityRare      ItemQuality = ItemQuality(table.ItemRareRare)      // 蓝
	QualityEpic      ItemQuality = ItemQuality(table.ItemRareEpic)      // 紫
	QualityLegendary ItemQuality = ItemQuality(table.ItemRareLegendary) // 橙
)

// BagType partitions character inventory into logical containers with independent capacities.
// BagAll (0) is used strictly as a query/sort filter meaning all sub-bags.
type BagType int32

const (
	BagAll      BagType = BagType(table.ItemBagAll)
	BagMain     BagType = BagType(table.ItemBagMain)     // 主背包（装备/消耗品等）
	BagMaterial BagType = BagType(table.ItemBagMaterial) // 材料袋（材料自动入袋）
	BagQuest    BagType = BagType(table.ItemBagQuest)    // 任务袋（任务道具自动入袋）
)

func AllBagTypes() []BagType {
	return []BagType{BagMain, BagMaterial, BagQuest}
}

func IsValidBagType(bt BagType) bool {
	return bt == BagMain || bt == BagMaterial || bt == BagQuest
}

func DefaultBagTypeForCategory(cat ItemCategory) BagType {
	switch cat {
	case ItemCategoryMaterial:
		return BagMaterial
	case ItemCategoryQuest:
		return BagQuest
	default:
		return BagMain
	}
}

func DefaultBagCapacities() map[BagType]int32 {
	return map[BagType]int32{
		BagMain:     40,
		BagMaterial: 60,
		BagQuest:    30,
	}
}

func MaxBagCapacities() map[BagType]int32 {
	return map[BagType]int32{
		BagMain:     120,
		BagMaterial: 200,
		BagQuest:    60,
	}
}

// ItemBindType controls when an item becomes soulbound to the character.
type ItemBindType uint8

const (
	BindNone     ItemBindType = ItemBindType(table.ItemBindNone)     // 永不绑定
	BindOnPickup ItemBindType = ItemBindType(table.ItemBindOnPickup) // 拾取/获得即绑定
	BindOnEquip  ItemBindType = ItemBindType(table.ItemBindOnEquip)  // 穿戴后绑定
)

// ItemFlags is a bitmask of behavioral capabilities for an item template.
type ItemFlags uint32

const (
	FlagTradeable    ItemFlags = 1 << 0 // 允许交易/拍卖/邮寄
	FlagDiscardable  ItemFlags = 1 << 1 // 允许玩家丢弃销毁
	FlagSellable     ItemFlags = 1 << 2 // 允许出售给 NPC 商店
	FlagBatchUsable  ItemFlags = 1 << 3 // 允许单次 UseItem count > 1 批量使用
	FlagCombatUsable ItemFlags = 1 << 4 // 允许在战斗状态下使用
)

// ItemExpireType controls lifetime computation for timed items.
type ItemExpireType uint8

const (
	ExpireNone      ItemExpireType = ItemExpireType(table.ItemExpireNone)      // 永不过期
	ExpireDuration  ItemExpireType = ItemExpireType(table.ItemExpireDuration)  // 获取时刻 + ExpireDurationSec 秒后过期
	ExpireFixedTime ItemExpireType = ItemExpireType(table.ItemExpireFixedTime) // 固定 Unix 秒级时间点过期
)

// ItemUseEffectType identifies an optional per-effect handler override in UseRegistry.
type ItemUseEffectType string

const (
	EffectNone          ItemUseEffectType = ""
	EffectEquip         ItemUseEffectType = table.EffectTypeEquip
	EffectHeal          ItemUseEffectType = table.EffectTypeHeal
	EffectBuff          ItemUseEffectType = table.EffectTypeBuff
	EffectGrantCurrency ItemUseEffectType = table.EffectTypeGrantCurrency
	EffectLootBox       ItemUseEffectType = table.EffectTypeLootBox
	EffectUnlockMount   ItemUseEffectType = table.EffectTypeUnlockMount
	EffectExpandBag     ItemUseEffectType = table.EffectTypeExpandBag
)

// ItemGrant describes a single reward item inside a loot box or reward bundle.
type ItemGrant struct {
	TemplateID uint64
	Count      int32
	Bound      bool
}

// ItemUseEffect holds structured parameters consumed by the registered ItemUseHandler.
type ItemUseEffect struct {
	Type           ItemUseEffectType
	CombatEffectID string // 统一关联 战斗效果.xlsx 的效果 ID（药水/药剂合流至 CombatEffect 管线）
	Currency       CurrencyType
	CurrencyAmount int64
	MountID        uint32
	ExpandBagType  BagType
	ExpandSlots    int32
	LootItems      []ItemGrant
	LootGold       int64
	LootGems       int64
}

// ItemTemplate is the immutable static definition of an item.
// Category and SubType are derived authoritatively from the CC_SS_NNNN TemplateID layout.
type ItemTemplate struct {
	TemplateID        uint64
	Name              string
	Category          ItemCategory
	SubType           ItemSubType
	Quality           ItemQuality
	BagType           BagType
	BindType          ItemBindType
	Flags             ItemFlags
	MaxStack          int32
	CooldownGroup     string
	CooldownMs        int64
	ExpireType        ItemExpireType
	ExpireDurationSec int64
	ExpireFixedUnix   int64
	Slot              EquipSlot
	BonusMaxHP        int32
	BonusAttack       int32
	BonusDefense      int32
	BonusSpeedCm      uint32
	WeaponModel       uint32
	UseEffect         ItemUseEffect
}

func (t ItemTemplate) ResolvedCategory() ItemCategory {
	if cat := ItemCategoryOf(t.TemplateID); cat != ItemCategoryUnknown {
		return cat
	}
	return t.Category
}

func (t ItemTemplate) ResolvedSubType() ItemSubType {
	if sub := ItemSubTypeOf(t.TemplateID); sub != SubTypeNone {
		return sub
	}
	return t.SubType
}

func (t ItemTemplate) ResolvedBagType() BagType {
	if IsValidBagType(t.BagType) {
		return t.BagType
	}
	return DefaultBagTypeForCategory(t.ResolvedCategory())
}

func (t ItemTemplate) EffectiveMaxStack() int32 {
	if t.MaxStack <= 0 {
		return 1
	}
	return t.MaxStack
}

func (t ItemTemplate) IsStackable() bool {
	return t.EffectiveMaxStack() > 1
}

func (t ItemTemplate) IsEquippable() bool {
	return t.ResolvedCategory() == ItemCategoryEquipment && t.Slot != SlotNone
}

func (t ItemTemplate) HasFlag(f ItemFlags) bool {
	return t.Flags&f != 0
}

func (t ItemTemplate) ComputeExpireAt(nowUnix int64) int64 {
	switch t.ExpireType {
	case ExpireDuration:
		if t.ExpireDurationSec > 0 {
			return nowUnix + t.ExpireDurationSec
		}
	case ExpireFixedTime:
		if t.ExpireFixedUnix > 0 {
			return t.ExpireFixedUnix
		}
	}
	return 0
}

// BagItem is the immutable value snapshot of an item instance exposed across module boundaries.
type BagItem struct {
	UID             identity.ItemUID `json:"uid,string"`
	TemplateID      uint64           `json:"templateId"`
	Count           int32            `json:"count"`
	BagType         BagType          `json:"bagType"`
	Category        ItemCategory     `json:"category"`
	SubType         ItemSubType      `json:"subType"`
	Quality         ItemQuality      `json:"quality"`
	Bound           bool             `json:"bound,omitempty"`
	Locked          bool             `json:"locked,omitempty"`
	ExpireAt        int64            `json:"expireAt,omitempty"`
	ObtainTime      int64            `json:"obtainTime,omitempty"`
	EnhanceLevel    int32            `json:"enhanceLevel,omitempty"`
	EnhanceBlessing int32            `json:"enhanceBlessing,omitempty"`
	AffixEffects    []string         `json:"affixEffects,omitempty"`
}

const (
	// EnhanceBonusBpsPerLevel 定义每级装备强化对基础攻/防/血属性的加成万分比（+6%/级，最高 +15 级即 +90%）。
	EnhanceBonusBpsPerLevel int32 = 600
	EnhanceBpsBase          int32 = 10000
)

func (b BagItem) IsExpired(nowUnix int64) bool {
	return b.ExpireAt > 0 && nowUnix >= b.ExpireAt
}

// BagContainerInfo reports current usage and capacity limits for a logical sub-bag.
type BagContainerInfo struct {
	BagType     BagType `json:"bagType"`
	Used        int32   `json:"used"`
	Capacity    int32   `json:"capacity"`
	MaxCapacity int32   `json:"maxCapacity"`
}

type InventorySnapshot struct {
	Bag        []BagItem             `json:"bag"`
	Equipped   map[EquipSlot]BagItem `json:"equipped"`
	Containers []BagContainerInfo    `json:"containers,omitempty"`
}

var (
	ErrItemNotFound            = errors.New("item not found in bag")
	ErrUnknownTemplate         = errors.New("unknown item template")
	ErrInvalidItem             = errors.New("invalid item")
	ErrDuplicateItemUID        = errors.New("duplicate item UID")
	ErrItemNotEquippable       = errors.New("item is not equippable")
	ErrItemNotUsable           = errors.New("item cannot be used")
	ErrItemExpired             = errors.New("item has expired")
	ErrItemLocked              = errors.New("item is locked")
	ErrItemNotDiscardable      = errors.New("item cannot be discarded")
	ErrItemNotBatchUsable      = errors.New("item does not support batch use")
	ErrItemNotStackable        = errors.New("item cannot be split")
	ErrItemOnCooldown          = errors.New("item is on cooldown")
	ErrInsufficientItems       = errors.New("insufficient item count")
	ErrInvalidSplitCount       = errors.New("split count must be between 1 and count-1")
	ErrBagCapacityMaxed        = errors.New("bag capacity already at maximum")
	ErrInvalidBagType          = errors.New("invalid bag type")
	ErrMountAlreadyOwned       = errors.New("mount already owned")
	ErrCombatEffectUnavailable = errors.New("combat effect service unavailable")
	ErrAlreadyEquipped         = errors.New("item already equipped")
	ErrSlotEmpty               = errors.New("equipment slot is empty")
	ErrBagFull                 = errors.New("bag capacity exceeded")
)

// DefaultItemTemplates defines the built-in static item catalog matching table/物品.xlsx (CC_SS_NNNN).
func DefaultItemTemplates() map[uint64]ItemTemplate {
	const (
		equipFlags      = FlagTradeable | FlagDiscardable | FlagSellable
		consumableFlags = FlagTradeable | FlagDiscardable | FlagSellable | FlagCombatUsable
		batchBoxFlags   = FlagTradeable | FlagDiscardable | FlagSellable | FlagBatchUsable
		materialFlags   = FlagTradeable | FlagDiscardable | FlagSellable
		questFlags      = ItemFlags(0)
	)
	return map[uint64]ItemTemplate{
		TplIronSword: {
			TemplateID:  TplIronSword,
			Name:        "Iron Sword",
			Category:    ItemCategoryOf(TplIronSword),
			SubType:     ItemSubTypeOf(TplIronSword),
			Quality:     QualityCommon,
			BagType:     BagMain,
			BindType:    BindOnEquip,
			Flags:       equipFlags,
			MaxStack:    1,
			Slot:        SlotWeapon,
			BonusAttack: 30,
			WeaponModel: 2,
			UseEffect:   ItemUseEffect{Type: EffectEquip},
		},
		TplFrontierGreatsword: {
			TemplateID:  TplFrontierGreatsword,
			Name:        "Frontier Greatsword",
			Category:    ItemCategoryOf(TplFrontierGreatsword),
			SubType:     ItemSubTypeOf(TplFrontierGreatsword),
			Quality:     QualityRare,
			BagType:     BagMain,
			BindType:    BindOnEquip,
			Flags:       equipFlags,
			MaxStack:    1,
			Slot:        SlotWeapon,
			BonusAttack: 75,
			WeaponModel: 5,
			UseEffect:   ItemUseEffect{Type: EffectEquip},
		},
		TplScoutArmor: {
			TemplateID:   TplScoutArmor,
			Name:         "Scout Armor",
			Category:     ItemCategoryOf(TplScoutArmor),
			SubType:      ItemSubTypeOf(TplScoutArmor),
			Quality:      QualityUncommon,
			BagType:      BagMain,
			BindType:     BindOnEquip,
			Flags:        equipFlags,
			MaxStack:     1,
			Slot:         SlotArmor,
			BonusMaxHP:   300,
			BonusDefense: 20,
			UseEffect:    ItemUseEffect{Type: EffectEquip},
		},
		TplRangerBoots: {
			TemplateID:   TplRangerBoots,
			Name:         "Ranger Boots",
			Category:     ItemCategoryOf(TplRangerBoots),
			SubType:      ItemSubTypeOf(TplRangerBoots),
			Quality:      QualityUncommon,
			BagType:      BagMain,
			BindType:     BindOnEquip,
			Flags:        equipFlags,
			MaxStack:     1,
			Slot:         SlotBoots,
			BonusSpeedCm: 80,
			UseEffect:    ItemUseEffect{Type: EffectEquip},
		},
		TplGuardianRing: {
			TemplateID:   TplGuardianRing,
			Name:         "Guardian Ring",
			Category:     ItemCategoryOf(TplGuardianRing),
			SubType:      ItemSubTypeOf(TplGuardianRing),
			Quality:      QualityEpic,
			BagType:      BagMain,
			BindType:     BindOnEquip,
			Flags:        equipFlags,
			MaxStack:     1,
			Slot:         SlotAccessory,
			BonusMaxHP:   150,
			BonusAttack:  20,
			BonusDefense: 15,
			UseEffect:    ItemUseEffect{Type: EffectEquip},
		},
		TplWolfPelt: {
			TemplateID: TplWolfPelt,
			Name:       "Wolf Pelt",
			Category:   ItemCategoryOf(TplWolfPelt),
			SubType:    ItemSubTypeOf(TplWolfPelt),
			Quality:    QualityCommon,
			BagType:    BagMaterial,
			BindType:   BindNone,
			Flags:      materialFlags,
			MaxStack:   20,
		},
		TplHealthPotion: {
			TemplateID:    TplHealthPotion,
			Name:          "Health Potion",
			Category:      ItemCategoryOf(TplHealthPotion),
			SubType:       ItemSubTypeOf(TplHealthPotion),
			Quality:       QualityCommon,
			BagType:       BagMain,
			BindType:      BindNone,
			Flags:         consumableFlags,
			MaxStack:      20,
			CooldownGroup: "potion_hp",
			CooldownMs:    3000,
			UseEffect: ItemUseEffect{
				Type:           EffectHeal,
				CombatEffectID: combat.EffectIDPotionHeal,
			},
		},
		TplFuryElixir: {
			TemplateID:    TplFuryElixir,
			Name:          "Fury Elixir",
			Category:      ItemCategoryOf(TplFuryElixir),
			SubType:       ItemSubTypeOf(TplFuryElixir),
			Quality:       QualityRare,
			BagType:       BagMain,
			BindType:      BindNone,
			Flags:         consumableFlags,
			MaxStack:      20,
			CooldownGroup: "elixir_atk",
			CooldownMs:    10000,
			UseEffect: ItemUseEffect{
				Type:           EffectBuff,
				CombatEffectID: combat.EffectIDFuryElixir,
			},
		},
		TplGoldPouch: {
			TemplateID: TplGoldPouch,
			Name:       "Gold Pouch",
			Category:   ItemCategoryOf(TplGoldPouch),
			SubType:    ItemSubTypeOf(TplGoldPouch),
			Quality:    QualityUncommon,
			BagType:    BagMain,
			BindType:   BindOnPickup,
			Flags:      batchBoxFlags,
			MaxStack:   99,
			UseEffect: ItemUseEffect{
				Type:           EffectGrantCurrency,
				Currency:       CurrencyGold,
				CurrencyAmount: 100,
			},
		},
		TplSupplyChest: {
			TemplateID: TplSupplyChest,
			Name:       "Frontier Supply Chest",
			Category:   ItemCategoryOf(TplSupplyChest),
			SubType:    ItemSubTypeOf(TplSupplyChest),
			Quality:    QualityEpic,
			BagType:    BagMain,
			BindType:   BindOnPickup,
			Flags:      batchBoxFlags,
			MaxStack:   20,
			UseEffect: ItemUseEffect{
				Type:     EffectLootBox,
				LootGold: 150,
				LootItems: []ItemGrant{
					{TemplateID: TplHealthPotion, Count: 2},
				},
			},
		},
		TplWarhorseWhistle: {
			TemplateID: TplWarhorseWhistle,
			Name:       "Warhorse Whistle",
			Category:   ItemCategoryOf(TplWarhorseWhistle),
			SubType:    ItemSubTypeOf(TplWarhorseWhistle),
			Quality:    QualityEpic,
			BagType:    BagMain,
			BindType:   BindOnPickup,
			Flags:      FlagDiscardable,
			MaxStack:   1,
			UseEffect: ItemUseEffect{
				Type:    EffectUnlockMount,
				MountID: 2,
			},
		},
		TplBagExpansionScroll: {
			TemplateID: TplBagExpansionScroll,
			Name:       "Bag Expansion Scroll",
			Category:   ItemCategoryOf(TplBagExpansionScroll),
			SubType:    ItemSubTypeOf(TplBagExpansionScroll),
			Quality:    QualityRare,
			BagType:    BagMain,
			BindType:   BindOnPickup,
			Flags:      batchBoxFlags,
			MaxStack:   10,
			UseEffect: ItemUseEffect{
				Type:          EffectExpandBag,
				ExpandBagType: BagMain,
				ExpandSlots:   8,
			},
		},
		TplPatrolOrders: {
			TemplateID: TplPatrolOrders,
			Name:       "Frontier Patrol Orders",
			Category:   ItemCategoryOf(TplPatrolOrders),
			SubType:    ItemSubTypeOf(TplPatrolOrders),
			Quality:    QualityUncommon,
			BagType:    BagQuest,
			BindType:   BindOnPickup,
			Flags:      questFlags,
			MaxStack:   1,
		},
	}
}
