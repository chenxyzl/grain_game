package table

import "fmt"

// Structured item template ID decimal layout: CC_SS_NNNN
//   - Category = id / 1_000_000          (1..99, 100万位大类)
//   - SubType  = id / 10_000             (CC*100 + SS, 全局唯一细分类)
//   - Seq      = id % 10_000             (0001..9999, 细分类内具体子ID)
const (
	ItemCategoryScale uint64 = 1_000_000
	ItemSubTypeScale  uint64 = 10_000
	ItemSubTypeMod    uint16 = uint16(ItemCategoryScale / ItemSubTypeScale) // 100
)

// ItemCategory values encoded at the millions digit of TemplateID.
const (
	ItemCatEquipment  uint8 = 1 // 1_xx_xxxx 装备
	ItemCatConsumable uint8 = 2 // 2_xx_xxxx 消耗品
	ItemCatMaterial   uint8 = 3 // 3_xx_xxxx 材料
	ItemCatQuest      uint8 = 4 // 4_xx_xxxx 任务道具
	ItemCatCurrency   uint8 = 5 // 5_xx_xxxx 货币（大资产统一ID预留）
)

// ItemSubType values encoded at tid / 10_000 (globally unique CC*100 + SS).
const (
	ItemSubWeapon        uint16 = 101 // 101_xxxx 武器
	ItemSubArmor         uint16 = 102 // 102_xxxx 防具
	ItemSubBoots         uint16 = 103 // 103_xxxx 战靴
	ItemSubAccessory     uint16 = 104 // 104_xxxx 饰品
	ItemSubPotion        uint16 = 201 // 201_xxxx 生命/恢复药水
	ItemSubElixir        uint16 = 202 // 202_xxxx 增益药剂
	ItemSubCurrencyPouch uint16 = 203 // 203_xxxx 货币袋
	ItemSubLootBox       uint16 = 204 // 204_xxxx 宝箱/补给箱
	ItemSubMountToken    uint16 = 205 // 205_xxxx 坐骑契约
	ItemSubBagExpansion  uint16 = 206 // 206_xxxx 背包扩容卷轴
	ItemSubCraftMaterial uint16 = 301 // 301_xxxx 打造材料
	ItemSubQuestToken    uint16 = 401 // 401_xxxx 任务信物
)

// ItemQuality / rarity tiers (aligned with table/别名.xlsx -> 品质).
const (
	ItemRareCommon    uint8 = 1 // 白
	ItemRareUncommon  uint8 = 2 // 绿
	ItemRareRare      uint8 = 3 // 蓝
	ItemRareEpic      uint8 = 4 // 紫
	ItemRareLegendary uint8 = 5 // 橙
)

// Logical sub-bag types (aligned with table/别名.xlsx -> 分包类型).
const (
	ItemBagAll      int32 = 0
	ItemBagMain     int32 = 1 // 主背包
	ItemBagMaterial int32 = 2 // 材料袋
	ItemBagQuest    int32 = 3 // 任务袋
)

// Bind policy values (aligned with table/别名.xlsx -> 绑定类型).
const (
	ItemBindNone     uint8 = 0 // 不绑定
	ItemBindOnPickup uint8 = 1 // 拾取绑定
	ItemBindOnEquip  uint8 = 2 // 装备绑定
)

// Expire mode values (aligned with table/别名.xlsx -> 过期类型).
const (
	ItemExpireNone      uint8 = 0 // 不限时
	ItemExpireDuration  uint8 = 1 // 时长过期（读取 timeLimitType1，单位秒）
	ItemExpireFixedTime uint8 = 2 // 固定时间点过期（读取 timeLimitType2）
)

// Effect type names (aligned with table/效果.xlsx -> effectType).
const (
	EffectTypeEquip         = "equip"
	EffectTypeHeal          = "heal"
	EffectTypeBuff          = "buff"
	EffectTypeGrantCurrency = "grant_currency"
	EffectTypeLootBox       = "loot_box"
	EffectTypeUnlockMount   = "unlock_mount"
	EffectTypeExpandBag     = "expand_bag"
)

func ItemCategoryOf(id uint64) uint8 {
	if id < ItemCategoryScale {
		return 0
	}
	return uint8(id / ItemCategoryScale)
}

func ItemSubTypeOf(id uint64) uint16 {
	if id < ItemCategoryScale {
		return 0
	}
	return uint16(id / ItemSubTypeScale)
}

func ItemSeqOf(id uint64) uint32 {
	return uint32(id % ItemSubTypeScale)
}

func MakeItemTemplateID(subType uint16, seq uint32) uint64 {
	return uint64(subType)*ItemSubTypeScale + uint64(seq)
}

// IsValidItemCategory reports whether cat is a recognized top-level item category.
func IsValidItemCategory(cat uint8) bool {
	return cat >= ItemCatEquipment && cat <= ItemCatCurrency
}

// ValidateItemTemplateID enforces the CC_SS_NNNN layout so typos (e.g. missing a zero) fail fast on table load.
func ValidateItemTemplateID(id uint64) error {
	if id < ItemCategoryScale {
		return fmt.Errorf("item template id %d must follow CC_SS_NNNN layout (>= %d)", id, ItemCategoryScale)
	}
	cat := ItemCategoryOf(id)
	if !IsValidItemCategory(cat) {
		return fmt.Errorf("item template id %d has unknown category %d", id, cat)
	}
	sub := ItemSubTypeOf(id)
	if sub%ItemSubTypeMod == 0 {
		return fmt.Errorf("item template id %d has zero subType offset (%d)", id, sub)
	}
	if ItemSeqOf(id) == 0 {
		return fmt.Errorf("item template id %d has zero sequence number", id)
	}
	return nil
}
