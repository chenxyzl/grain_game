package iface

import (
	"context"

	"grain_game/apps/shared/identity"
)

type IBag interface {
	IPlayerModule

	// Static catalog & pluggable handler registry (Effect override -> SubType -> Category).
	Template(templateID uint64) (ItemTemplate, bool)
	RegisterCategoryHandler(cat ItemCategory, h ItemUseHandler)
	RegisterSubTypeHandler(subType ItemSubType, h ItemUseHandler)
	RegisterUseHandler(effect ItemUseEffectType, h ItemUseHandler)

	// Per-sub-bag capacity & atomic pre-check.
	BagCount(bagType BagType) int
	TotalBagCount() int
	BagCapacity(bagType BagType) int32
	BagMaxCapacity(bagType BagType) int32
	ExpandBag(bagType BagType, delta int32) (int32, error)
	ListContainers() []BagContainerInfo
	CanAdd(item BagItem) error
	CanAddBatch(items []BagItem) error
	CanAddBatchWithFreed(items []BagItem, freedBag BagType, freedSlots int) error

	// Item addition, batch grant, idempotency, and removal.
	AddItem(item BagItem) error
	AddItemsBatch(items []BagItem) ([]BagItem, error)
	// AddItemIdempotent grants item at most once for a non-empty txID (persisted in CharBag.seenGrantTx).
	// Returns (added=false, err=nil) when txID was already processed; does not record txID on failure (e.g. ErrBagFull).
	AddItemIdempotent(txID string, item BagItem) (added bool, err error)
	HasGrantTx(txID string) bool
	MarkGrantTx(txID string)
	RemoveItem(itemUID identity.ItemUID, templateID uint64, count int32) (int32, error)

	// Player-facing item operations.
	Use(ctx context.Context, call *ClientCall, req ItemUseRequest) (*ItemUseResult, error)
	Discard(itemUID identity.ItemUID, count int32) (removed int32, remaining int32, err error)
	Split(itemUID identity.ItemUID, splitCount int32) (source BagItem, created BagItem, err error)
	SetLocked(itemUID identity.ItemUID, locked bool) error
	Sort(bagType BagType) (items []BagItem, mergedStacks int32)

	// Lifecycle & cooldown introspection.
	SweepExpired(nowUnix int64) int
	Cooldowns() map[string]int64
	CooldownEndMs(group string) int64

	// Queries & Equip/Forge collaboration.
	ListBag(bagType BagType) []BagItem
	GetItem(uid identity.ItemUID) (BagItem, bool)
	CountByTemplate(templateID uint64) int32
	TakeItem(uid identity.ItemUID) (BagItem, bool)
	PutBackItem(item BagItem) error
	UpdateBagItemMeta(uid identity.ItemUID, enhanceLevel, enhanceBlessing int32, affixEffects []string) (BagItem, bool)
}
