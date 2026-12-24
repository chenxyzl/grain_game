package equip

import (
	"context"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

var _ rpcx.InventoryServiceServer[*iface.ClientCall] = (*Equip)(nil)

func (m *Equip) GetInventory(_ context.Context, _ *iface.ClientCall, _ *ret.GetInventory_Request) (*ret.GetInventory_Reply, error) {
	var snap *pbi.AttrSnapshot
	if m.attr != nil {
		snap = m.attr.Recompute(0, false)
	} else {
		snap = &pbi.AttrSnapshot{}
	}
	rep := &ret.GetInventory_Reply{
		MaxHp: snap.MaxHp, Attack: snap.Attack, Defense: snap.Defense,
		SpeedCm: snap.SpeedCm, WeaponModel: snap.WeaponModel,
	}
	for _, it := range m.bag.ListBag() {
		rep.Bag = append(rep.Bag, &ret.BagItemView{Uid: int64(it.UID), TemplateId: it.TemplateID, Count: it.Count})
	}
	for slot, it := range m.ListEquipped() {
		rep.Equipped = append(rep.Equipped, &ret.BagItemView{Uid: int64(it.UID), TemplateId: it.TemplateID, Count: it.Count, Slot: string(slot)})
	}
	return rep, nil
}

func (m *Equip) EquipItem(ctx context.Context, call *iface.ClientCall, req *ret.EquipItem_Request) (*ret.EquipItem_Reply, error) {
	if req.ItemUid <= 0 {
		return nil, rpcx.BadRequest("item_uid required")
	}
	slot, err := m.Equip(identity.ItemUID(req.ItemUid))
	if err != nil {
		return nil, err
	}
	snap := m.refreshAndSync(ctx, call)
	if m.ach != nil {
		_, _ = m.ach.Unlock("first_equip", time.Now().UTC())
	}
	return &ret.EquipItem_Reply{
		Slot: string(slot), MaxHp: snap.MaxHp, Attack: snap.Attack,
		Defense: snap.Defense, SpeedCm: snap.SpeedCm, WeaponModel: snap.WeaponModel,
	}, nil
}

func (m *Equip) UnequipItem(ctx context.Context, call *iface.ClientCall, req *ret.UnequipItem_Request) (*ret.UnequipItem_Reply, error) {
	if req.Slot == "" {
		return nil, rpcx.BadRequest("slot required")
	}
	if err := m.Unequip(iface.EquipSlot(req.Slot)); err != nil {
		return nil, err
	}
	snap := m.refreshAndSync(ctx, call)
	return &ret.UnequipItem_Reply{
		MaxHp: snap.MaxHp, Attack: snap.Attack, Defense: snap.Defense,
		SpeedCm: snap.SpeedCm, WeaponModel: snap.WeaponModel,
	}, nil
}

func (m *Equip) refreshAndSync(ctx context.Context, call *iface.ClientCall) *pbi.AttrSnapshot {
	var snap *pbi.AttrSnapshot
	if call != nil && call.RefreshStats != nil {
		snap = call.RefreshStats()
	} else if m.attr != nil {
		snap = m.attr.Recompute(0, false)
	} else {
		snap = &pbi.AttrSnapshot{}
	}
	if m.attr != nil && call != nil && call.SyncAttr != nil {
		_, _ = m.attr.SyncWithRetry(ctx, 3, time.Millisecond, call.SyncAttr)
	}
	return snap
}
