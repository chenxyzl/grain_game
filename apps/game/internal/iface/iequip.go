package iface

type IEquip interface {
	IPlayerModule
	Equip(itemUID string) (EquipSlot, error)
	Unequip(slot EquipSlot) error
	RemoveEquipped(itemUID string, templateID uint64, count int32) (int32, error)
	HasUID(uid string) bool
	ListEquipped() map[EquipSlot]BagItem
	ComputeProfile(base AttrProfile) AttrProfile
	TotalEquipped() int
}
