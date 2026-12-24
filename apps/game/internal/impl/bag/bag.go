package bag

import (
	"errors"
	"fmt"
	"sort"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/giface"
)

var _ iface.IBag = (*Bag)(nil)

// Bag manages a character's bag slots directly on *player_model.Character.
// Owned exclusively by one PlayerActor and therefore lock-free.
type Bag struct {
	iface.BasePlayerModule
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
	id := m.GetEntity().CharID()
	_ = m.AddItem(iface.BagItem{UID: fmt.Sprintf("starter_sword_%d", id), TemplateID: 101, Count: 1})
	_ = m.AddItem(iface.BagItem{UID: fmt.Sprintf("starter_armor_%d", id), TemplateID: 201, Count: 1})
	_ = m.AddItem(iface.BagItem{UID: fmt.Sprintf("starter_boots_%d", id), TemplateID: 301, Count: 1})
}

func (m *Bag) bagMap(create bool) *gsmodel.DMap[string, *model.CharItem] {
	c := m.GetEntity().Character()
	if c == nil {
		return nil
	}
	bm := c.GetBag()
	if bm == nil && create {
		bm = gsmodel.NewDMap[string, *model.CharItem]()
		c.SetBag(bm)
	}
	return bm
}

func (m *Bag) Template(templateID uint64) (iface.ItemTemplate, bool) {
	tpl, ok := m.Templates[templateID]
	return tpl, ok
}

func (m *Bag) BagCount() int {
	bm := m.bagMap(false)
	if bm == nil {
		return 0
	}
	return bm.Len()
}

func (m *Bag) HasFreeSlots(need int) bool {
	return m.BagCount()+need <= m.Capacity
}

func (m *Bag) templateCount(templateID uint64) int32 {
	bm := m.bagMap(false)
	if bm == nil {
		return 0
	}
	var total int32
	bm.Range(func(_ string, it *model.CharItem) bool {
		if it != nil && it.GetTemplateId() == templateID {
			total += it.GetCount()
		}
		return true
	})
	return total
}

func (m *Bag) emitItemLog(event, itemUID string, templateID uint64, delta, before, after int32) {
	ch := m.GetEntity().Character()
	if ch == nil {
		return
	}
	eventlog.Default().Item(eventlog.ItemEvent{
		ServerID:   ch.GetServerId(),
		AccountID:  ch.GetOwner(),
		CharID:     ch.GetId(),
		Event:      event,
		ItemUID:    itemUID,
		TemplateID: templateID,
		Delta:      delta,
		Before:     before,
		After:      after,
	})
}

func (m *Bag) AddItem(item iface.BagItem) error {
	if item.UID == "" || item.Count <= 0 {
		return errors.New("invalid item")
	}
	tpl, ok := m.Templates[item.TemplateID]
	if !ok {
		return errors.New("unknown item template")
	}
	key := iface.EncodeBsonKey(item.UID)
	bm := m.bagMap(false)
	if bm != nil && bm.Get(key) != nil {
		return errors.New("duplicate item UID")
	}
	if m.equip != nil && m.equip.HasUID(item.UID) {
		return errors.New("duplicate item UID")
	}
	before := m.templateCount(item.TemplateID)
	if tpl.MaxStack > 1 && bm != nil {
		var stacked bool
		bm.Range(func(_ string, existing *model.CharItem) bool {
			if existing != nil && existing.GetTemplateId() == item.TemplateID && existing.GetCount()+item.Count <= tpl.MaxStack {
				existing.SetCount(existing.GetCount() + item.Count)
				stacked = true
				return false
			}
			return true
		})
		if stacked {
			m.emitItemLog("item_add", item.UID, item.TemplateID, item.Count, before, before+item.Count)
			return nil
		}
	}
	if m.BagCount() >= m.Capacity {
		return iface.ErrBagFull
	}
	bm = m.bagMap(true)
	ci := new(model.CharItem)
	ci.SetUid(item.UID)
	ci.SetTemplateId(item.TemplateID)
	ci.SetCount(item.Count)
	bm.Set(key, ci)
	m.emitItemLog("item_add", item.UID, item.TemplateID, item.Count, before, before+item.Count)
	return nil
}

func (m *Bag) RemoveItem(itemUID string, templateID uint64, count int32) (int32, error) {
	bm := m.bagMap(false)
	if itemUID != "" {
		key := iface.EncodeBsonKey(itemUID)
		if bm != nil {
			if it := bm.Get(key); it != nil {
				tplID := it.GetTemplateId()
				before := m.templateCount(tplID)
				if count <= 0 || count >= it.GetCount() {
					removed := it.GetCount()
					bm.Remove(key)
					m.emitItemLog("item_remove", itemUID, tplID, -removed, before, before-removed)
					return removed, nil
				}
				it.SetCount(it.GetCount() - count)
				m.emitItemLog("item_remove", itemUID, tplID, -count, before, before-count)
				return count, nil
			}
		}
		if m.equip != nil {
			removed, err := m.equip.RemoveEquipped(itemUID, 0, count)
			if err == nil && removed > 0 {
				m.emitItemLog("item_remove", itemUID, templateID, -removed, removed, 0)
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
	if bm != nil {
		var keys []string
		bm.Range(func(k string, _ *model.CharItem) bool {
			keys = append(keys, k)
			return true
		})
		sort.Strings(keys)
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
	}
	if removed < count && m.equip != nil {
		if eqRemoved, err := m.equip.RemoveEquipped("", templateID, count-removed); err == nil {
			removed += eqRemoved
		}
	}
	if removed == 0 {
		return 0, iface.ErrItemNotFound
	}
	after := m.templateCount(templateID)
	m.emitItemLog("item_remove", "", templateID, -removed, before, after)
	return removed, nil
}

func (m *Bag) ListBag() []iface.BagItem {
	bm := m.bagMap(false)
	if bm == nil {
		return nil
	}
	out := make([]iface.BagItem, 0, bm.Len())
	bm.Range(func(_ string, it *model.CharItem) bool {
		if it != nil {
			out = append(out, iface.BagItem{
				UID:        it.GetUid(),
				TemplateID: it.GetTemplateId(),
				Count:      it.GetCount(),
			})
		}
		return true
	})
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out
}

func (m *Bag) GetItem(uid string) (iface.BagItem, bool) {
	bm := m.bagMap(false)
	if bm == nil {
		return iface.BagItem{}, false
	}
	it := bm.Get(iface.EncodeBsonKey(uid))
	if it == nil {
		return iface.BagItem{}, false
	}
	return iface.BagItem{UID: it.GetUid(), TemplateID: it.GetTemplateId(), Count: it.GetCount()}, true
}

func (m *Bag) TakeItem(uid string) (iface.BagItem, bool) {
	bm := m.bagMap(false)
	if bm == nil {
		return iface.BagItem{}, false
	}
	key := iface.EncodeBsonKey(uid)
	it := bm.Get(key)
	if it == nil {
		return iface.BagItem{}, false
	}
	out := iface.BagItem{UID: it.GetUid(), TemplateID: it.GetTemplateId(), Count: it.GetCount()}
	bm.Remove(key)
	return out, true
}

func (m *Bag) PutBackItem(item iface.BagItem) error {
	if m.BagCount() >= m.Capacity {
		return iface.ErrBagFull
	}
	bm := m.bagMap(true)
	ci := new(model.CharItem)
	ci.SetUid(item.UID)
	ci.SetTemplateId(item.TemplateID)
	ci.SetCount(item.Count)
	bm.Set(iface.EncodeBsonKey(item.UID), ci)
	return nil
}
