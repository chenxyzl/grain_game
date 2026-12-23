package iface

type IBag interface {
	IPlayerModule
	AddItem(item BagItem) error
	RemoveItem(itemUID string, templateID uint64, count int32) (int32, error)
	HasFreeSlots(need int) bool
	ListBag() []BagItem
	GetItem(uid string) (BagItem, bool)
	TakeItem(uid string) (BagItem, bool)
	PutBackItem(item BagItem) error
	Template(templateID uint64) (ItemTemplate, bool)
	BagCount() int
}
