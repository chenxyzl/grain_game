package iface

import "grain_game/apps/shared/identity"

type IEquip interface {
	IPlayerModule
	Equip(itemUID identity.ItemUID) (EquipSlot, error)
	Unequip(slot EquipSlot) error
	RemoveEquipped(itemUID identity.ItemUID, templateID uint64, count int32) (int32, error)
	HasUID(uid identity.ItemUID) bool
	GetEquippedByUID(uid identity.ItemUID) (EquipSlot, BagItem, bool)
	UpdateEquippedItemMeta(uid identity.ItemUID, enhanceLevel, enhanceBlessing int32, affixEffects []string) (EquipSlot, BagItem, bool)
	ListEquipped() map[EquipSlot]BagItem
	EquippedAffixEffects() []string
	ComputeProfile(base AttrProfile) AttrProfile
	TotalEquipped() int
}
