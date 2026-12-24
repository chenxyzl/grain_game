package bag

import (
	"errors"
	"slices"
	"sort"

	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/identity"
)

var _ iface.IBag = (*Bag)(nil)

// Bag manages a character's bag slots directly on its auto-bound *player_model.CharBag
// using 63-bit Snowflake ItemUIDs as native int64 BSON map keys (zero string escaping).
// Owned exclusively by one PlayerActor and therefore lock-free.
type Bag struct {
	iface.BasePlayerModule[model.CharBag]
	Capacity  int
	Templates map[uint64]iface.ItemTemplate
	equip     iface.IEquip
}

func (m *Bag) OnInit() {
	if m.Capacity <= 0 {
		m.Capacity = 40
	}
	if m.Templates == nil {
		m.Templates = iface.DefaultItemTemplates()
	}
}

func (m *Bag) OnStarted() {
	m.equip, _ = giface.Get[iface.IEquip](m.GetEntity())
}

func (m *Bag) OnLoad(isNew bool) {
	if !isNew {
		return
	}
	_ = m.AddItem(iface.BagItem{UID: idgen.NextItemUID(), TemplateID: 101, Count: 1})
	_ = m.AddItem(iface.BagItem{UID: idgen.NextItemUID(), TemplateID: 201, Count: 1})
	_ = m.AddItem(iface.BagItem{UID: idgen.NextItemUID(), TemplateID: 301, Count: 1})
}

func (m *Bag) Template(templateID uint64) (iface.ItemTemplate, bool) {
	tpl, ok := m.Templates[templateID]
	return tpl, ok
}

func (m *Bag) BagCount() int {
	return m.Data().GetItems().Len()
}

func (m *Bag) HasFreeSlots(need int) bool {
	return m.BagCount()+need <= m.Capacity
}

func (m *Bag) templateCount(templateID uint64) int32 {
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

func (m *Bag) AddItemIdempotent(txID string, item iface.BagItem) (bool, error) {
	if txID != "" && m.HasGrantTx(txID) {
		return false, nil
	}
	if err := m.addItemWithTx(txID, item); err != nil {
		return false, err
	}
	if txID != "" {
		m.MarkGrantTx(txID)
	}
	return true, nil
}

func (m *Bag) AddItem(item iface.BagItem) error {
	return m.addItemWithTx("", item)
}

func (m *Bag) addItemWithTx(txID string, item iface.BagItem) error {
	if item.Count <= 0 {
		return errors.New("invalid item")
	}
	if item.UID < 0 {
		return errors.New("invalid item UID")
	}
	tpl, ok := m.Templates[item.TemplateID]
	if !ok {
		return errors.New("unknown item template")
	}
	bm := m.Data().GetItems()
	if item.UID > 0 {
		if bm.Get(int64(item.UID)) != nil {
			return errors.New("duplicate item UID")
		}
		if m.equip != nil && m.equip.HasUID(item.UID) {
			return errors.New("duplicate item UID")
		}
	}
	before := m.templateCount(item.TemplateID)
	if tpl.MaxStack > 1 {
		var stackedUID identity.ItemUID
		bm.Range(func(k int64, existing *model.CharItem) bool {
			if existing != nil && existing.GetTemplateId() == item.TemplateID && existing.GetCount()+item.Count <= tpl.MaxStack {
				existing.SetCount(existing.GetCount() + item.Count)
				stackedUID = identity.ItemUID(k)
				return false
			}
			return true
		})
		if stackedUID > 0 {
			m.emitItemLog("item_add", txID, stackedUID, item.TemplateID, item.Count, before, before+item.Count)
			return nil
		}
	}
	if bm.Len() >= m.Capacity {
		return iface.ErrBagFull
	}
	uid := item.UID
	if uid == 0 {
		uid = idgen.NextItemUID()
	}
	ci := new(model.CharItem)
	ci.SetUid(int64(uid))
	ci.SetTemplateId(item.TemplateID)
	ci.SetCount(item.Count)
	bm.Set(int64(uid), ci)
	m.emitItemLog("item_add", txID, uid, item.TemplateID, item.Count, before, before+item.Count)
	return nil
}

func (m *Bag) RemoveItem(itemUID identity.ItemUID, templateID uint64, count int32) (int32, error) {
	bm := m.Data().GetItems()
	if itemUID > 0 {
		key := int64(itemUID)
		if it := bm.Get(key); it != nil {
			tplID := it.GetTemplateId()
			before := m.templateCount(tplID)
			if count <= 0 || count >= it.GetCount() {
				removed := it.GetCount()
				bm.Remove(key)
				m.emitItemLog("item_remove", "", itemUID, tplID, -removed, before, before-removed)
				return removed, nil
			}
			it.SetCount(it.GetCount() - count)
			m.emitItemLog("item_remove", "", itemUID, tplID, -count, before, before-count)
			return count, nil
		}
		if m.equip != nil {
			removed, err := m.equip.RemoveEquipped(itemUID, 0, count)
			if err == nil && removed > 0 {
				m.emitItemLog("item_remove", "", itemUID, templateID, -removed, removed, 0)
			}
			return removed, err
		}
		return 0, iface.ErrItemNotFound
	}
	if templateID == 0 || count <= 0 {
		return 0, errors.New("itemUid or positive templateId+count required")
	}
	before := m.templateCount(templateID)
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
	after := m.templateCount(templateID)
	m.emitItemLog("item_remove", "", 0, templateID, -removed, before, after)
	return removed, nil
}

func (m *Bag) ListBag() []iface.BagItem {
	bm := m.Data().GetItems()
	if bm.Len() == 0 {
		return nil
	}
	out := make([]iface.BagItem, 0, bm.Len())
	bm.Range(func(_ int64, it *model.CharItem) bool {
		if it != nil {
			out = append(out, iface.BagItem{
				UID:        identity.ItemUID(it.GetUid()),
				TemplateID: it.GetTemplateId(),
				Count:      it.GetCount(),
			})
		}
		return true
	})
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out
}

func (m *Bag) GetItem(uid identity.ItemUID) (iface.BagItem, bool) {
	if uid <= 0 {
		return iface.BagItem{}, false
	}
	it := m.Data().GetItems().Get(int64(uid))
	if it == nil {
		return iface.BagItem{}, false
	}
	return iface.BagItem{UID: identity.ItemUID(it.GetUid()), TemplateID: it.GetTemplateId(), Count: it.GetCount()}, true
}

func (m *Bag) TakeItem(uid identity.ItemUID) (iface.BagItem, bool) {
	if uid <= 0 {
		return iface.BagItem{}, false
	}
	bm := m.Data().GetItems()
	key := int64(uid)
	it := bm.Get(key)
	if it == nil {
		return iface.BagItem{}, false
	}
	out := iface.BagItem{UID: identity.ItemUID(it.GetUid()), TemplateID: it.GetTemplateId(), Count: it.GetCount()}
	bm.Remove(key)
	return out, true
}

func (m *Bag) PutBackItem(item iface.BagItem) error {
	bm := m.Data().GetItems()
	if bm.Len() >= m.Capacity {
		return iface.ErrBagFull
	}
	uid := item.UID
	if uid <= 0 {
		uid = idgen.NextItemUID()
	}
	ci := new(model.CharItem)
	ci.SetUid(int64(uid))
	ci.SetTemplateId(item.TemplateID)
	ci.SetCount(item.Count)
	bm.Set(int64(uid), ci)
	return nil
}
