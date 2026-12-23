package equip

import (
	"sort"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
)

var _ iface.IEquip = (*Equip)(nil)

// Equip manages character equipment slots directly on *player_model.Character
// and collaborates with IBag exclusively through its interface. Lock-free inside PlayerActor.
type Equip struct {
	iface.BasePlayerModule
	bag iface.IBag
}

func (m *Equip) OnStarted() {
	m.bag = giface.GetMust[iface.IBag](m.GetEntity())
}

func (m *Equip) equipMap(create bool) *gsmodel.DMap[string, *model.CharItem] {
	c := m.GetEntity().Character()
	if c == nil {
		return nil
	}
	em := c.GetEquipped()
	if em == nil && create {
		em = gsmodel.NewDMap[string, *model.CharItem]()
		c.SetEquipped(em)
	}
	return em
}

func (m *Equip) HasUID(uid string) bool {
	em := m.equipMap(false)
	if em == nil {
		return false
	}
	found := false
	em.Range(func(_ string, eq *model.CharItem) bool {
		if eq != nil && eq.GetUid() == uid {
			found = true
			return false
		}
		return true
	})
	return found
}

func (m *Equip) Equip(itemUID string) (iface.EquipSlot, error) {
	if em := m.equipMap(false); em != nil {
		var alreadySlot iface.EquipSlot
		em.Range(func(slot string, eq *model.CharItem) bool {
			if eq != nil && eq.GetUid() == itemUID {
				alreadySlot = iface.EquipSlot(slot)
				return false
			}
			return true
		})
		if alreadySlot != iface.SlotNone {
			return alreadySlot, iface.ErrAlreadyEquipped
		}
	}
	item, ok := m.bag.GetItem(itemUID)
	if !ok {
		return iface.SlotNone, iface.ErrItemNotFound
	}
	tpl, ok := m.bag.Template(item.TemplateID)
	if !ok || tpl.Slot == iface.SlotNone {
		return iface.SlotNone, iface.ErrItemNotEquippable
	}
	taken, ok := m.bag.TakeItem(itemUID)
	if !ok {
		return iface.SlotNone, iface.ErrItemNotFound
	}
	em := m.equipMap(true)
	slotKey := string(tpl.Slot)
	prev := em.Get(slotKey)
	ci := new(model.CharItem)
	ci.SetUid(taken.UID)
	ci.SetTemplateId(taken.TemplateID)
	ci.SetCount(taken.Count)
	em.Set(slotKey, ci)
	if prev != nil {
		_ = m.bag.PutBackItem(iface.BagItem{
			UID:        prev.GetUid(),
			TemplateID: prev.GetTemplateId(),
			Count:      prev.GetCount(),
		})
	}
	return tpl.Slot, nil
}

func (m *Equip) Unequip(slot iface.EquipSlot) error {
	em := m.equipMap(false)
	if em == nil {
		return iface.ErrSlotEmpty
	}
	slotKey := string(slot)
	eq := em.Get(slotKey)
	if eq == nil {
		return iface.ErrSlotEmpty
	}
	if !m.bag.HasFreeSlots(1) {
		return iface.ErrBagFull
	}
	if err := m.bag.PutBackItem(iface.BagItem{
		UID:        eq.GetUid(),
		TemplateID: eq.GetTemplateId(),
		Count:      eq.GetCount(),
	}); err != nil {
		return err
	}
	em.Remove(slotKey)
	return nil
}

func (m *Equip) RemoveEquipped(itemUID string, templateID uint64, count int32) (int32, error) {
	em := m.equipMap(false)
	if em == nil {
		return 0, iface.ErrItemNotFound
	}
	if itemUID != "" {
		var matchedSlot string
		var removed int32
		em.Range(func(slot string, eq *model.CharItem) bool {
			if eq != nil && eq.GetUid() == itemUID {
				matchedSlot = slot
				removed = eq.GetCount()
				return false
			}
			return true
		})
		if matchedSlot == "" {
			return 0, iface.ErrItemNotFound
		}
		em.Remove(matchedSlot)
		return removed, nil
	}
	var slots []string
	em.Range(func(slot string, _ *model.CharItem) bool {
		slots = append(slots, slot)
		return true
	})
	sort.Strings(slots)
	var removed int32
	for _, slot := range slots {
		if removed >= count {
			break
		}
		eq := em.Get(slot)
		if eq != nil && eq.GetTemplateId() == templateID {
			removed += eq.GetCount()
			em.Remove(slot)
		}
	}
	if removed == 0 {
		return 0, iface.ErrItemNotFound
	}
	return removed, nil
}

func (m *Equip) ListEquipped() map[iface.EquipSlot]iface.BagItem {
	em := m.equipMap(false)
	out := make(map[iface.EquipSlot]iface.BagItem)
	if em == nil {
		return out
	}
	em.Range(func(slot string, eq *model.CharItem) bool {
		if eq != nil {
			out[iface.EquipSlot(slot)] = iface.BagItem{
				UID:        eq.GetUid(),
				TemplateID: eq.GetTemplateId(),
				Count:      eq.GetCount(),
			}
		}
		return true
	})
	return out
}

func (m *Equip) ComputeProfile(base iface.AttrProfile) iface.AttrProfile {
	out := base
	em := m.equipMap(false)
	if em == nil {
		return out
	}
	em.Range(func(_ string, eq *model.CharItem) bool {
		if eq == nil {
			return true
		}
		tpl, ok := m.bag.Template(eq.GetTemplateId())
		if !ok {
			return true
		}
		out.MaxHP += tpl.BonusMaxHP
		out.Attack += tpl.BonusAttack
		out.Defense += tpl.BonusDefense
		out.SpeedCm += tpl.BonusSpeedCm
		if tpl.Slot == iface.SlotWeapon && tpl.WeaponModel > 0 {
			out.WeaponModel = tpl.WeaponModel
		}
		return true
	})
	return out
}

func (m *Equip) TotalEquipped() int {
	em := m.equipMap(false)
	if em == nil {
		return 0
	}
	return em.Len()
}
