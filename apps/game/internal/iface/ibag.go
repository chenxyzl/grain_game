package iface

import "grain_game/apps/shared/identity"

type IBag interface {
	IPlayerModule
	AddItem(item BagItem) error
	// AddItemIdempotent grants item at most once for a non-empty txID (persisted in CharBag.seenGrantTx).
	// Returns (added=false, err=nil) when txID was already processed; does not record txID on failure (e.g. ErrBagFull).
	AddItemIdempotent(txID string, item BagItem) (added bool, err error)
	HasGrantTx(txID string) bool
	MarkGrantTx(txID string)
	RemoveItem(itemUID identity.ItemUID, templateID uint64, count int32) (int32, error)
	HasFreeSlots(need int) bool
	ListBag() []BagItem
	GetItem(uid identity.ItemUID) (BagItem, bool)
	TakeItem(uid identity.ItemUID) (BagItem, bool)
	PutBackItem(item BagItem) error
	Template(templateID uint64) (ItemTemplate, bool)
	BagCount() int
}
