package bag

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/identity"
)

const (
	expiredSweepIntervalSec       = 10
	defaultBagCapacity      int32 = 40
	cooldownPrefixTemplate        = "tpl:"

	itemEventAdd     = "item_add"
	itemEventRemove  = "item_remove"
	itemEventUse     = "item_use"
	itemEventDiscard = "item_discard"
	itemEventExpire  = "item_expire"
)

var _ iface.IBag = (*Bag)(nil)

type stackKey struct {
	bagType    iface.BagType
	templateID uint64
	bound      bool
	expireAt   int64
}

// Bag manages a character's partitioned inventory containers (BagMain / BagMaterial / BagQuest),
// item classification, stacking/splitting/sorting, timed expiry, persistent cooldowns, and
// pluggable ItemUseHandler execution directly on its auto-bound *player_model.CharBag.
// Owned exclusively by one PlayerActor and therefore lock-free.
type Bag struct {
	iface.BasePlayerModule[model.CharBag]
	Templates         map[uint64]iface.ItemTemplate
	DefaultCapacities map[iface.BagType]int32
	MaxCapacities     map[iface.BagType]int32
	Registry          *UseRegistry
	NowFn             func() time.Time

	equip         iface.IEquip
	wallet        iface.IWallet
	mount         iface.IMount
	attr          iface.IAttr
	hasTimedItems bool
	lastSweepUnix int64
}

func (m *Bag) OnInit() {
	if m.DefaultCapacities == nil {
		m.DefaultCapacities = iface.DefaultBagCapacities()
	}
	if m.MaxCapacities == nil {
		m.MaxCapacities = iface.MaxBagCapacities()
	}
	if m.Registry == nil {
		m.Registry = NewDefaultUseRegistry()
	}
}

func (m *Bag) OnStarted() {
	ent := m.GetEntity()
	m.equip, _ = giface.Get[iface.IEquip](ent)
	m.wallet, _ = giface.Get[iface.IWallet](ent)
	m.mount, _ = giface.Get[iface.IMount](ent)
	m.attr, _ = giface.Get[iface.IAttr](ent)
}

func (m *Bag) OnLoad(isNew bool) {
	m.hasTimedItems = false
	m.Data().GetItems().Range(func(_ int64, it *model.CharItem) bool {
		if it != nil && it.GetExpireAt() > 0 {
			m.hasTimedItems = true
			return false
		}
		return true
	})
	if !isNew {
		return
	}
	_ = m.AddItem(iface.BagItem{UID: idgen.NextItemUID(), TemplateID: iface.TplIronSword, Count: 1})
	_ = m.AddItem(iface.BagItem{UID: idgen.NextItemUID(), TemplateID: iface.TplScoutArmor, Count: 1})
	_ = m.AddItem(iface.BagItem{UID: idgen.NextItemUID(), TemplateID: iface.TplRangerBoots, Count: 1})
}

func (m *Bag) OnTickFun(nowUnix int64) {
	if !m.hasTimedItems {
		return
	}
	if nowUnix-m.lastSweepUnix < expiredSweepIntervalSec {
		return
	}
	m.lastSweepUnix = nowUnix
	m.SweepExpired(nowUnix)
}

func (m *Bag) now() time.Time {
	if m.NowFn != nil {
		return m.NowFn()
	}
	return time.Now().UTC()
}

func (m *Bag) templates() map[uint64]iface.ItemTemplate {
	if m.Templates != nil {
		return m.Templates
	}
	return iface.ActiveItemTemplates()
}

func (m *Bag) Template(templateID uint64) (iface.ItemTemplate, bool) {
	tpl, ok := m.templates()[templateID]
	return tpl, ok
}

func (m *Bag) RegisterCategoryHandler(cat iface.ItemCategory, h iface.ItemUseHandler) {
	m.Registry.RegisterCategory(cat, h)
}

func (m *Bag) RegisterSubTypeHandler(subType iface.ItemSubType, h iface.ItemUseHandler) {
	m.Registry.RegisterSubType(subType, h)
}

func (m *Bag) RegisterUseHandler(effect iface.ItemUseEffectType, h iface.ItemUseHandler) {
	m.Registry.RegisterEffect(effect, h)
}

func (m *Bag) resolveItemBagType(it *model.CharItem) iface.BagType {
	if bt := iface.BagType(it.GetBagType()); iface.IsValidBagType(bt) {
		return bt
	}
	if tpl, ok := m.templates()[it.GetTemplateId()]; ok {
		return tpl.ResolvedBagType()
	}
	return iface.BagMain
}

func (m *Bag) toBagItem(it *model.CharItem) iface.BagItem {
	tpl := m.templates()[it.GetTemplateId()]
	bt := m.resolveItemBagType(it)
	return iface.BagItem{
		UID:             identity.ItemUID(it.GetUid()),
		TemplateID:      it.GetTemplateId(),
		Count:           it.GetCount(),
		BagType:         bt,
		Category:        tpl.ResolvedCategory(),
		SubType:         tpl.ResolvedSubType(),
		Quality:         tpl.Quality,
		Bound:           it.GetBound(),
		Locked:          it.GetLocked(),
		ExpireAt:        it.GetExpireAt(),
		ObtainTime:      it.GetObtainTime(),
		EnhanceLevel:    it.GetEnhanceLevel(),
		EnhanceBlessing: it.GetEnhanceBlessing(),
		AffixEffects:    it.AffixEffectsSlice(),
	}
}

func (m *Bag) BagCapacity(bagType iface.BagType) int32 {
	if !iface.IsValidBagType(bagType) {
		bagType = iface.BagMain
	}
	if persisted := m.Data().GetCapacities().Get(int32(bagType)); persisted > 0 {
		return persisted
	}
	if def := m.DefaultCapacities[bagType]; def > 0 {
		return def
	}
	return defaultBagCapacity
}

func (m *Bag) BagMaxCapacity(bagType iface.BagType) int32 {
	if !iface.IsValidBagType(bagType) {
		bagType = iface.BagMain
	}
	maxCap := m.MaxCapacities[bagType]
	curCap := m.BagCapacity(bagType)
	if maxCap < curCap {
		return curCap
	}
	return maxCap
}

func (m *Bag) ExpandBag(bagType iface.BagType, delta int32) (int32, error) {
	if !iface.IsValidBagType(bagType) {
		return 0, iface.ErrInvalidBagType
	}
	if delta <= 0 {
		return 0, iface.ErrInvalidAmount
	}
	cur := m.BagCapacity(bagType)
	maxCap := m.BagMaxCapacity(bagType)
	if cur >= maxCap {
		return cur, iface.ErrBagCapacityMaxed
	}
	next := min(cur+delta, maxCap)
	m.Data().GetCapacities().Set(int32(bagType), next)
	return next, nil
}

func (m *Bag) BagCount(bagType iface.BagType) int {
	bm := m.Data().GetItems()
	if bagType == iface.BagAll {
		return bm.Len()
	}
	count := 0
	bm.Range(func(_ int64, it *model.CharItem) bool {
		if it != nil && m.resolveItemBagType(it) == bagType {
			count++
		}
		return true
	})
	return count
}

func (m *Bag) TotalBagCount() int {
	return m.Data().GetItems().Len()
}

func (m *Bag) ListContainers() []iface.BagContainerInfo {
	used := make(map[iface.BagType]int32, 3)
	m.Data().GetItems().Range(func(_ int64, it *model.CharItem) bool {
		if it != nil {
			used[m.resolveItemBagType(it)]++
		}
		return true
	})
	types := iface.AllBagTypes()
	out := make([]iface.BagContainerInfo, 0, len(types))
	for _, bt := range types {
		out = append(out, iface.BagContainerInfo{
			BagType:     bt,
			Used:        used[bt],
			Capacity:    m.BagCapacity(bt),
			MaxCapacity: m.BagMaxCapacity(bt),
		})
	}
	return out
}

func (m *Bag) CountByTemplate(templateID uint64) int32 {
	var total int32
	m.Data().GetItems().Range(func(_ int64, it *model.CharItem) bool {
		if it != nil && it.GetTemplateId() == templateID {
			total += it.GetCount()
		}
		return true
	})
	return total
}

func (m *Bag) emitItemLog(event, txID string, itemUID identity.ItemUID, templateID uint64, delta, before, after int32) {
	ent := m.GetEntity()
	if ent == nil {
		return
	}
	eventlog.Default().Item(eventlog.ItemEvent{
		ServerID:   ent.ServerID(),
		AccountID:  int64(ent.AccountID()),
		CharID:     int64(ent.CharID()),
		TxID:       txID,
		Event:      event,
		ItemUID:    int64(itemUID),
		TemplateID: templateID,
		Delta:      delta,
		Before:     before,
		After:      after,
	})
	m.Emit(iface.EventItemChanged{
		Action:     event,
		TxID:       txID,
		ItemUID:    itemUID,
		TemplateID: templateID,
		Delta:      delta,
		Before:     before,
		After:      after,
	})
}

func (m *Bag) HasGrantTx(txID string) bool {
	if txID == "" {
		return false
	}
	return m.Data().GetSeenGrantTx().Get(iface.EncodeBsonKey(txID))
}

func (m *Bag) MarkGrantTx(txID string) {
	if txID == "" {
		return
	}
	key := iface.EncodeBsonKey(txID)
	st := m.Data().GetSeenGrantTx()
	if !st.Get(key) {
		st.Set(key, true)
	}
}

func (m *Bag) normalizeIncoming(item iface.BagItem, nowUnix int64) (iface.BagItem, iface.ItemTemplate, error) {
	if item.Count <= 0 {
		return iface.BagItem{}, iface.ItemTemplate{}, iface.ErrInvalidItem
	}
	if item.UID < 0 {
		return iface.BagItem{}, iface.ItemTemplate{}, iface.ErrInvalidItem
	}
	tpl, ok := m.templates()[item.TemplateID]
	if !ok {
		return iface.BagItem{}, iface.ItemTemplate{}, iface.ErrUnknownTemplate
	}
	out := item
	out.BagType = tpl.ResolvedBagType()
	out.Category = tpl.ResolvedCategory()
	out.SubType = tpl.ResolvedSubType()
	out.Quality = tpl.Quality
	if tpl.BindType == iface.BindOnPickup {
		out.Bound = true
	}
	if out.ObtainTime <= 0 {
		out.ObtainTime = nowUnix
	}
	if out.ExpireAt <= 0 {
		out.ExpireAt = tpl.ComputeExpireAt(out.ObtainTime)
	}
	if out.IsExpired(nowUnix) {
		return iface.BagItem{}, iface.ItemTemplate{}, iface.ErrItemExpired
	}
	return out, tpl, nil
}

func (m *Bag) CanAdd(item iface.BagItem) error {
	return m.CanAddBatchWithFreed([]iface.BagItem{item}, iface.BagAll, 0)
}

func (m *Bag) CanAddBatch(items []iface.BagItem) error {
	return m.CanAddBatchWithFreed(items, iface.BagAll, 0)
}

// CanAddBatchWithFreed atomically verifies whether all items can fit into their resolved sub-bags
// considering existing stack absorption, multi-stack splitting, duplicate UIDs, and any slots freed
// simultaneously (e.g. consuming the last item of a stack when opening a loot box).
func (m *Bag) CanAddBatchWithFreed(items []iface.BagItem, freedBag iface.BagType, freedSlots int) error {
	if len(items) == 0 {
		return nil
	}
	nowUnix := m.now().Unix()
	bm := m.Data().GetItems()

	// Snapshot current slot usage per BagType and remaining stack headroom per stackKey.
	usedByBag := make(map[iface.BagType]int32, 3)
	freeSpaceByKey := make(map[stackKey]int64)
	bm.Range(func(_ int64, it *model.CharItem) bool {
		if it == nil {
			return true
		}
		bt := m.resolveItemBagType(it)
		usedByBag[bt]++
		if tpl, ok := m.templates()[it.GetTemplateId()]; ok && tpl.IsStackable() {
			rem := int64(tpl.EffectiveMaxStack()) - int64(it.GetCount())
			if rem > 0 {
				sk := stackKey{
					bagType:    bt,
					templateID: it.GetTemplateId(),
					bound:      it.GetBound(),
					expireAt:   it.GetExpireAt(),
				}
				freeSpaceByKey[sk] += rem
			}
		}
		return true
	})
	if iface.IsValidBagType(freedBag) && freedSlots > 0 {
		usedByBag[freedBag] = max(int32(0), usedByBag[freedBag]-int32(freedSlots))
	}

	seenBatchUIDs := make(map[identity.ItemUID]struct{})
	for _, raw := range items {
		norm, tpl, err := m.normalizeIncoming(raw, nowUnix)
		if err != nil {
			return err
		}
		if norm.UID > 0 {
			if _, dup := seenBatchUIDs[norm.UID]; dup {
				return iface.ErrDuplicateItemUID
			}
			if bm.Get(int64(norm.UID)) != nil {
				return iface.ErrDuplicateItemUID
			}
			if m.equip != nil && m.equip.HasUID(norm.UID) {
				return iface.ErrDuplicateItemUID
			}
			seenBatchUIDs[norm.UID] = struct{}{}
		}
		maxStack := int64(tpl.EffectiveMaxStack())
		remaining := int64(norm.Count)
		sk := stackKey{
			bagType:    norm.BagType,
			templateID: norm.TemplateID,
			bound:      norm.Bound,
			expireAt:   norm.ExpireAt,
		}
		if tpl.IsStackable() {
			if avail := freeSpaceByKey[sk]; avail > 0 {
				absorb := min(avail, remaining)
				freeSpaceByKey[sk] -= absorb
				remaining -= absorb
			}
		}
		if remaining > 0 {
			neededSlots := int32((remaining + maxStack - 1) / maxStack)
			usedByBag[norm.BagType] += neededSlots
			if usedByBag[norm.BagType] > m.BagCapacity(norm.BagType) {
				return iface.ErrBagFull
			}
			if tpl.IsStackable() {
				tail := remaining % maxStack
				if tail > 0 {
					freeSpaceByKey[sk] += maxStack - tail
				}
			}
		}
	}
	return nil
}

func (m *Bag) AddItemIdempotent(txID string, item iface.BagItem) (bool, error) {
	if txID != "" && m.HasGrantTx(txID) {
		return false, nil
	}
	if _, err := m.addItemsWithTx(txID, []iface.BagItem{item}); err != nil {
		return false, err
	}
	if txID != "" {
		m.MarkGrantTx(txID)
	}
	return true, nil
}

func (m *Bag) AddItem(item iface.BagItem) error {
	_, err := m.addItemsWithTx("", []iface.BagItem{item})
	return err
}

func (m *Bag) AddItemsBatch(items []iface.BagItem) ([]iface.BagItem, error) {
	return m.addItemsWithTx("", items)
}

func (m *Bag) addItemsWithTx(txID string, items []iface.BagItem) ([]iface.BagItem, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if err := m.CanAddBatch(items); err != nil {
		return nil, err
	}
	nowUnix := m.now().Unix()
	bm := m.Data().GetItems()
	added := make([]iface.BagItem, 0, len(items))

	for _, raw := range items {
		norm, tpl, err := m.normalizeIncoming(raw, nowUnix)
		if err != nil {
			return nil, err
		}
		before := m.CountByTemplate(norm.TemplateID)
		maxStack := tpl.EffectiveMaxStack()
		remaining := norm.Count
		var primaryUID identity.ItemUID

		// 1. Absorb into existing compatible stacks in ascending UID order.
		if tpl.IsStackable() {
			existingUIDs := make([]int64, 0)
			bm.Range(func(k int64, it *model.CharItem) bool {
				if it != nil &&
					it.GetTemplateId() == norm.TemplateID &&
					m.resolveItemBagType(it) == norm.BagType &&
					it.GetBound() == norm.Bound &&
					it.GetExpireAt() == norm.ExpireAt &&
					it.GetCount() < maxStack {
					existingUIDs = append(existingUIDs, k)
				}
				return true
			})
			slices.Sort(existingUIDs)
			for _, k := range existingUIDs {
				if remaining <= 0 {
					break
				}
				existing := bm.Get(k)
				if existing == nil {
					continue
				}
				space := maxStack - existing.GetCount()
				if space <= 0 {
					continue
				}
				fill := min(space, remaining)
				existing.SetCount(existing.GetCount() + fill)
				remaining -= fill
				if primaryUID == 0 {
					primaryUID = identity.ItemUID(k)
				}
				snap := m.toBagItem(existing)
				snap.Count = fill
				added = append(added, snap)
			}
		}

		// 2. Allocate new slots for remaining count (splitting automatically by maxStack).
		usedExplicitUID := false
		for remaining > 0 {
			chunk := min(remaining, maxStack)
			uid := identity.ItemUID(0)
			if norm.UID > 0 && !usedExplicitUID {
				uid = norm.UID
				usedExplicitUID = true
			} else {
				uid = idgen.NextItemUID()
			}
			ci := new(model.CharItem)
			ci.SetUid(int64(uid))
			ci.SetTemplateId(norm.TemplateID)
			ci.SetCount(chunk)
			ci.SetBagType(int32(norm.BagType))
			ci.SetBound(norm.Bound)
			ci.SetLocked(norm.Locked)
			ci.SetExpireAt(norm.ExpireAt)
			ci.SetObtainTime(norm.ObtainTime)
			if norm.EnhanceLevel > 0 {
				ci.SetEnhanceLevel(norm.EnhanceLevel)
			}
			if norm.EnhanceBlessing > 0 {
				ci.SetEnhanceBlessing(norm.EnhanceBlessing)
			}
			if len(norm.AffixEffects) > 0 {
				ci.ReplaceAffixEffects(norm.AffixEffects)
			}
			bm.Set(int64(uid), ci)
			if norm.ExpireAt > 0 {
				m.hasTimedItems = true
			}
			if primaryUID == 0 {
				primaryUID = uid
			}
			added = append(added, m.toBagItem(ci))
			remaining -= chunk
		}

		m.emitItemLog(itemEventAdd, txID, primaryUID, norm.TemplateID, norm.Count, before, before+norm.Count)
	}
	return added, nil
}

func (m *Bag) RemoveItem(itemUID identity.ItemUID, templateID uint64, count int32) (int32, error) {
	bm := m.Data().GetItems()
	if itemUID > 0 {
		key := int64(itemUID)
		if it := bm.Get(key); it != nil {
			tplID := it.GetTemplateId()
			before := m.CountByTemplate(tplID)
			if count <= 0 || count >= it.GetCount() {
				removed := it.GetCount()
				bm.Remove(key)
				m.emitItemLog(itemEventRemove, "", itemUID, tplID, -removed, before, before-removed)
				return removed, nil
			}
			it.SetCount(it.GetCount() - count)
			m.emitItemLog(itemEventRemove, "", itemUID, tplID, -count, before, before-count)
			return count, nil
		}
		if m.equip != nil {
			removed, err := m.equip.RemoveEquipped(itemUID, 0, count)
			if err == nil && removed > 0 {
				m.emitItemLog(itemEventRemove, "", itemUID, templateID, -removed, removed, 0)
			}
			return removed, err
		}
		return 0, iface.ErrItemNotFound
	}
	if templateID == 0 || count <= 0 {
		return 0, errors.New("itemUid or positive templateId+count required")
	}
	before := m.CountByTemplate(templateID)
	var removed int32
	keys := make([]int64, 0, bm.Len())
	bm.Range(func(k int64, _ *model.CharItem) bool {
		keys = append(keys, k)
		return true
	})
	slices.Sort(keys)
	for _, k := range keys {
		if removed >= count {
			break
		}
		it := bm.Get(k)
		if it == nil || it.GetTemplateId() != templateID {
			continue
		}
		need := count - removed
		if it.GetCount() <= need {
			removed += it.GetCount()
			bm.Remove(k)
		} else {
			it.SetCount(it.GetCount() - need)
			removed += need
		}
	}
	if removed < count && m.equip != nil {
		if eqRemoved, err := m.equip.RemoveEquipped(0, templateID, count-removed); err == nil {
			removed += eqRemoved
		}
	}
	if removed == 0 {
		return 0, iface.ErrItemNotFound
	}
	after := m.CountByTemplate(templateID)
	m.emitItemLog(itemEventRemove, "", 0, templateID, -removed, before, after)
	return removed, nil
}

func (m *Bag) cooldownKey(tpl iface.ItemTemplate) string {
	if tpl.CooldownGroup != "" {
		return tpl.CooldownGroup
	}
	return fmt.Sprintf("%s%d", cooldownPrefixTemplate, tpl.TemplateID)
}

func (m *Bag) CooldownEndMs(group string) int64 {
	if group == "" {
		return 0
	}
	return m.Data().GetCooldowns().Get(iface.EncodeBsonKey(group))
}

func (m *Bag) Cooldowns() map[string]int64 {
	nowMs := m.now().UnixMilli()
	cdMap := m.Data().GetCooldowns()
	if cdMap.Len() == 0 {
		return nil
	}
	out := make(map[string]int64)
	cdMap.Range(func(k string, endMs int64) bool {
		if endMs > nowMs {
			out[iface.DecodeBsonKey(k)] = endMs
		}
		return true
	})
	return out
}

func (m *Bag) setCooldown(group string, endMs int64) {
	if group == "" || endMs <= 0 {
		return
	}
	m.Data().GetCooldowns().Set(iface.EncodeBsonKey(group), endMs)
}

