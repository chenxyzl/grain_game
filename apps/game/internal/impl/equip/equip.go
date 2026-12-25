package equip

import (
	"sort"
	"time"

	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
)

var _ iface.IEquip = (*Equip)(nil)

// Equip manages character equipment slots directly on its auto-bound *player_model.CharEquip
// and collaborates with IBag exclusively through its interface. Lock-free inside PlayerActor.
type Equip struct {
	iface.BasePlayerModule[model.CharEquip]
	bag iface.IBag
}

func (m *Equip) OnStarted() {
	m.bag = giface.GetMust[iface.IBag](m.GetEntity())
}

func (m *Equip) HasUID(uid identity.ItemUID) bool {
	if uid <= 0 {
		return false
	}
	found := false
	m.Data().GetSlots().Range(func(_ string, eq *model.CharItem) bool {
		if eq != nil && identity.ItemUID(eq.GetUid()) == uid {
			found = true
			return false
		}
		return true
	})
	return found
}

func (m *Equip) toBagItem(eq *model.CharItem) iface.BagItem {
	tpl, _ := m.bag.Template(eq.GetTemplateId())
	bt := iface.BagType(eq.GetBagType())
	if !iface.IsValidBagType(bt) {
		bt = tpl.ResolvedBagType()
	}
	return iface.BagItem{
		UID:        identity.ItemUID(eq.GetUid()),
		TemplateID: eq.GetTemplateId(),
		Count:      eq.GetCount(),
		BagType:    bt,
		Category:   tpl.ResolvedCategory(),
		SubType:    tpl.ResolvedSubType(),
		Quality:    tpl.Quality,
		Bound:      eq.GetBound(),
		Locked:     eq.GetLocked(),
		ExpireAt:   eq.GetExpireAt(),
		ObtainTime: eq.GetObtainTime(),
	}
}

func (m *Equip) Equip(itemUID identity.ItemUID) (iface.EquipSlot, error) {
	if itemUID <= 0 {
		return iface.SlotNone, iface.ErrItemNotFound
	}
	em := m.Data().GetSlots()
	var alreadySlot iface.EquipSlot
	em.Range(func(slot string, eq *model.CharItem) bool {
		if eq != nil && identity.ItemUID(eq.GetUid()) == itemUID {
			alreadySlot = iface.EquipSlot(slot)
			return false
		}
		return true
	})
	if alreadySlot != iface.SlotNone {
		return alreadySlot, iface.ErrAlreadyEquipped
	}
	item, ok := m.bag.GetItem(itemUID)
	if !ok {
		return iface.SlotNone, iface.ErrItemNotFound
	}
	if item.IsExpired(time.Now().UTC().Unix()) {
		return iface.SlotNone, iface.ErrItemExpired
	}
	tpl, ok := m.bag.Template(item.TemplateID)
	if !ok || !tpl.IsEquippable() {
		return iface.SlotNone, iface.ErrItemNotEquippable
	}
	taken, ok := m.bag.TakeItem(itemUID)
	if !ok {
		return iface.SlotNone, iface.ErrItemNotFound
	}
	slotKey := string(tpl.Slot)
	prev := em.Get(slotKey)
	ci := new(model.CharItem)
	ci.SetUid(int64(taken.UID))
	ci.SetTemplateId(taken.TemplateID)
	ci.SetCount(taken.Count)
	ci.SetBagType(int32(taken.BagType))
	ci.SetBound(taken.Bound || tpl.BindType == iface.BindOnEquip)
	ci.SetLocked(taken.Locked)
	ci.SetExpireAt(taken.ExpireAt)
	ci.SetObtainTime(taken.ObtainTime)
	em.Set(slotKey, ci)
	if prev != nil {
		_ = m.bag.PutBackItem(m.toBagItem(prev))
	}
	m.Emit(iface.EventEquipChanged{
		Slot:       tpl.Slot,
		ItemUID:    taken.UID,
		TemplateID: taken.TemplateID,
		Equipped:   true,
		At:         time.Now().UTC(),
	})
	return tpl.Slot, nil
}

func (m *Equip) Unequip(slot iface.EquipSlot) error {
	em := m.Data().GetSlots()
	slotKey := string(slot)
	eq := em.Get(slotKey)
	if eq == nil {
		return iface.ErrSlotEmpty
	}
	if err := m.bag.PutBackItem(m.toBagItem(eq)); err != nil {
		return err
	}
	em.Remove(slotKey)
	m.Emit(iface.EventEquipChanged{
		Slot:       slot,
		ItemUID:    identity.ItemUID(eq.GetUid()),
		TemplateID: eq.GetTemplateId(),
		Equipped:   false,
		At:         time.Now().UTC(),
	})
	return nil
}

func (m *Equip) RemoveEquipped(itemUID identity.ItemUID, templateID uint64, count int32) (int32, error) {
	em := m.Data().GetSlots()
	if itemUID > 0 {
		var matchedSlot string
		var matchedTpl uint64
		var removed int32
		em.Range(func(slot string, eq *model.CharItem) bool {
			if eq != nil && identity.ItemUID(eq.GetUid()) == itemUID {
				matchedSlot = slot
				matchedTpl = eq.GetTemplateId()
				removed = eq.GetCount()
				return false
			}
			return true
		})
		if matchedSlot == "" {
			return 0, iface.ErrItemNotFound
		}
		em.Remove(matchedSlot)
		m.Emit(iface.EventEquipChanged{
			Slot:       iface.EquipSlot(matchedSlot),
			ItemUID:    itemUID,
			TemplateID: matchedTpl,
			Equipped:   false,
			At:         time.Now().UTC(),
		})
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
			uid := identity.ItemUID(eq.GetUid())
			em.Remove(slot)
			m.Emit(iface.EventEquipChanged{
				Slot:       iface.EquipSlot(slot),
				ItemUID:    uid,
				TemplateID: templateID,
				Equipped:   false,
				At:         time.Now().UTC(),
			})
		}
	}
	if removed == 0 {
		return 0, iface.ErrItemNotFound
	}
	return removed, nil
}

func (m *Equip) ListEquipped() map[iface.EquipSlot]iface.BagItem {
	em := m.Data().GetSlots()
	out := make(map[iface.EquipSlot]iface.BagItem, em.Len())
	em.Range(func(slot string, eq *model.CharItem) bool {
		if eq != nil {
			out[iface.EquipSlot(slot)] = m.toBagItem(eq)
		}
		return true
	})
	return out
}

func (m *Equip) ComputeProfile(base iface.AttrProfile) iface.AttrProfile {
	out := base
	m.Data().GetSlots().Range(func(_ string, eq *model.CharItem) bool {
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
	return m.Data().GetSlots().Len()
}
