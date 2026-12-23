package internal

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"

	pbi "grain_game/proto/gen/inner"
)

type EquipSlot string

const (
	SlotNone      EquipSlot = ""
	SlotWeapon    EquipSlot = "weapon"
	SlotArmor     EquipSlot = "armor"
	SlotBoots     EquipSlot = "boots"
	SlotAccessory EquipSlot = "accessory"
)

var (
	ErrItemNotFound     = errors.New("item not found in bag")
	ErrItemNotEquippable = errors.New("item is not equippable")
	ErrAlreadyEquipped  = errors.New("item already equipped")
	ErrSlotEmpty        = errors.New("equipment slot is empty")
	ErrBagFull          = errors.New("bag capacity exceeded")
)

// ItemTemplate defines immutable item properties and equipment stat bonuses.
type ItemTemplate struct {
	TemplateID    uint64
	Name          string
	Slot          EquipSlot
	MaxStack      int32
	BonusMaxHP    int32
	BonusAttack   int32
	BonusDefense  int32
	BonusSpeedCm  uint32
	WeaponModel   uint32
}

// BagItem is a concrete owned item instance in either bag or an equipment slot.
type BagItem struct {
	UID        string `json:"uid"`
	TemplateID uint64 `json:"templateId"`
	Count      int32  `json:"count"`
}

// InventorySnapshot is the JSON-serializable persistence payload for relog verification.
type InventorySnapshot struct {
	Bag      []BagItem            `json:"bag"`
	Equipped map[EquipSlot]BagItem `json:"equipped"`
}

// InventoryState owns a character's bag and equipped items with strict item conservation.
type InventoryState struct {
	mu        sync.Mutex
	capacity  int
	templates map[uint64]ItemTemplate
	bag       map[string]*BagItem
	equipped  map[EquipSlot]*BagItem
}

func NewInventoryState(capacity int, templates map[uint64]ItemTemplate) *InventoryState {
	if capacity <= 0 {
		capacity = 40
	}
	return &InventoryState{
		capacity:  capacity,
		templates: templates,
		bag:       make(map[string]*BagItem),
		equipped:  make(map[EquipSlot]*BagItem),
	}
}

// AddItem inserts an item into the bag (stacking stackable items or rejecting duplicate UIDs).
func (inv *InventoryState) AddItem(item BagItem) error {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	if item.UID == "" || item.Count <= 0 {
		return errors.New("invalid item")
	}
	tpl, ok := inv.templates[item.TemplateID]
	if !ok {
		return errors.New("unknown item template")
	}
	// Prevent duplicate UID across both bag and equipped slots.
	if _, exists := inv.bag[item.UID]; exists {
		return errors.New("duplicate item UID")
	}
	for _, eq := range inv.equipped {
		if eq.UID == item.UID {
			return errors.New("duplicate item UID")
		}
	}
	if tpl.MaxStack > 1 {
		for _, existing := range inv.bag {
			if existing.TemplateID == item.TemplateID && existing.Count+item.Count <= tpl.MaxStack {
				existing.Count += item.Count
				return nil
			}
		}
	}
	if len(inv.bag) >= inv.capacity {
		return ErrBagFull
	}
	cp := item
	inv.bag[item.UID] = &cp
	return nil
}

// RemoveItem revokes an item by exact itemUID or up to count units of templateID across bag and equipped slots.
func (inv *InventoryState) RemoveItem(itemUID string, templateID uint64, count int32) (int32, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	if itemUID != "" {
		if it, ok := inv.bag[itemUID]; ok {
			if count <= 0 || count >= it.Count {
				removed := it.Count
				delete(inv.bag, itemUID)
				return removed, nil
			}
			it.Count -= count
			return count, nil
		}
		for slot, eq := range inv.equipped {
			if eq.UID == itemUID {
				removed := eq.Count
				delete(inv.equipped, slot)
				return removed, nil
			}
		}
		return 0, ErrItemNotFound
	}
	if templateID == 0 || count <= 0 {
		return 0, errors.New("itemUid or positive templateId+count required")
	}
	var removed int32
	var bagUIDs []string
	for uid := range inv.bag {
		bagUIDs = append(bagUIDs, uid)
	}
	sort.Strings(bagUIDs)
	for _, uid := range bagUIDs {
		if removed >= count {
			break
		}
		it := inv.bag[uid]
		if it.TemplateID != templateID {
			continue
		}
		need := count - removed
		if it.Count <= need {
			removed += it.Count
			delete(inv.bag, uid)
		} else {
			it.Count -= need
			removed += need
		}
	}
	if removed < count {
		for slot, eq := range inv.equipped {
			if removed >= count {
				break
			}
			if eq.TemplateID == templateID {
				removed += eq.Count
				delete(inv.equipped, slot)
			}
		}
	}
	if removed == 0 {
		return 0, ErrItemNotFound
	}
	return removed, nil
}

// Equip atomically moves an item from Bag to its EquipSlot, swapping any previously
// equipped item back to Bag. Repeated equip of an already-equipped item returns ErrAlreadyEquipped
// and never duplicates items.
func (inv *InventoryState) Equip(itemUID string) (EquipSlot, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	for slot, eq := range inv.equipped {
		if eq.UID == itemUID {
			return slot, ErrAlreadyEquipped
		}
	}
	item, ok := inv.bag[itemUID]
	if !ok {
		return SlotNone, ErrItemNotFound
	}
	tpl, ok := inv.templates[item.TemplateID]
	if !ok || tpl.Slot == SlotNone {
		return SlotNone, ErrItemNotEquippable
	}
	prev := inv.equipped[tpl.Slot]
	delete(inv.bag, itemUID)
	inv.equipped[tpl.Slot] = item
	if prev != nil {
		inv.bag[prev.UID] = prev
	}
	return tpl.Slot, nil
}

// Unequip atomically moves an equipped item back to the bag.
func (inv *InventoryState) Unequip(slot EquipSlot) error {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	eq, ok := inv.equipped[slot]
	if !ok {
		return ErrSlotEmpty
	}
	if len(inv.bag) >= inv.capacity {
		return ErrBagFull
	}
	delete(inv.equipped, slot)
	inv.bag[eq.UID] = eq
	return nil
}

// ComputeProfile deterministically derives character stats and weapon appearance from base + equipment.
func (inv *InventoryState) ComputeProfile(base AttrProfile) AttrProfile {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	out := base
	for _, eq := range inv.equipped {
		tpl := inv.templates[eq.TemplateID]
		out.MaxHP += tpl.BonusMaxHP
		out.Attack += tpl.BonusAttack
		out.Defense += tpl.BonusDefense
		out.SpeedCm += tpl.BonusSpeedCm
		if tpl.Slot == SlotWeapon && tpl.WeaponModel > 0 {
			out.WeaponModel = tpl.WeaponModel
		}
	}
	return out
}

// TotalUniqueItems returns the total count of unique item instances across bag + equipped (for conservation tests).
func (inv *InventoryState) TotalUniqueItems() int {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return len(inv.bag) + len(inv.equipped)
}

// HasFreeSlots reports whether the bag has room for at least need additional non-stackable slots.
func (inv *InventoryState) HasFreeSlots(need int) bool {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return len(inv.bag)+need <= inv.capacity
}

// ListBagAndEquipped returns snapshots of bag items and equipped items for RPC replies.
func (inv *InventoryState) ListBagAndEquipped() (bag []BagItem, equipped map[EquipSlot]BagItem) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	bag = make([]BagItem, 0, len(inv.bag))
	for _, it := range inv.bag {
		bag = append(bag, *it)
	}
	sort.Slice(bag, func(i, j int) bool { return bag[i].UID < bag[j].UID })
	equipped = make(map[EquipSlot]BagItem, len(inv.equipped))
	for slot, it := range inv.equipped {
		equipped[slot] = *it
	}
	return bag, equipped
}

// MarshalSnapshot serializes bag & equipped state for persistence.
func (inv *InventoryState) MarshalSnapshot() ([]byte, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	snap := InventorySnapshot{
		Bag:      make([]BagItem, 0, len(inv.bag)),
		Equipped: make(map[EquipSlot]BagItem, len(inv.equipped)),
	}
	for _, it := range inv.bag {
		snap.Bag = append(snap.Bag, *it)
	}
	sort.Slice(snap.Bag, func(i, j int) bool { return snap.Bag[i].UID < snap.Bag[j].UID })
	for slot, it := range inv.equipped {
		snap.Equipped[slot] = *it
	}
	return json.Marshal(snap)
}

// UnmarshalSnapshot restores bag & equipped state cleanly on relog.
func (inv *InventoryState) UnmarshalSnapshot(raw []byte) error {
	var snap InventorySnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	inv.mu.Lock()
	defer inv.mu.Unlock()
	inv.bag = make(map[string]*BagItem, len(snap.Bag))
	inv.equipped = make(map[EquipSlot]*BagItem, len(snap.Equipped))
	for _, it := range snap.Bag {
		cp := it
		inv.bag[cp.UID] = &cp
	}
	for slot, it := range snap.Equipped {
		cp := it
		inv.equipped[slot] = &cp
	}
	return nil
}

// RestoreFromItems replaces bag and equipped items directly from persisted model records.
func (inv *InventoryState) RestoreFromItems(bag []BagItem, equipped map[EquipSlot]BagItem) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	inv.bag = make(map[string]*BagItem, len(bag))
	inv.equipped = make(map[EquipSlot]*BagItem, len(equipped))
	for _, it := range bag {
		cp := it
		inv.bag[cp.UID] = &cp
	}
	for slot, it := range equipped {
		cp := it
		inv.equipped[slot] = &cp
	}
}

// EquipAndSync equips an item, recomputes derived attributes, updates AttrSyncer, and pushes to World Avatar.
func EquipAndSync(ctx context.Context, inv *InventoryState, base AttrProfile, itemUID string, syncer *AttrSyncer, push func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) (*pbi.AttrSyncReply, error) {
	if _, err := inv.Equip(itemUID); err != nil {
		return nil, err
	}
	profile := inv.ComputeProfile(base)
	syncer.Update(profile)
	return syncer.SyncWithRetry(ctx, 3, time.Millisecond, push)
}
