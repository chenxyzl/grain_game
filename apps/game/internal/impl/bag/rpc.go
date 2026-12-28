package bag

import (
	"context"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

var _ rpcx.InventoryServiceServer[*iface.ClientCall] = (*Bag)(nil)

func (m *Bag) toBagItemView(it iface.BagItem, slot string) *ret.BagItemView {
	tpl := m.templates()[it.TemplateID]
	return &ret.BagItemView{
		Uid:             int64(it.UID),
		TemplateId:      it.TemplateID,
		Count:           it.Count,
		Slot:            slot,
		BagType:         ret.BagType(it.BagType),
		Category:        ret.ItemCategory(it.Category),
		SubType:         uint32(it.SubType),
		Quality:         uint32(it.Quality),
		Bound:           it.Bound,
		Locked:          it.Locked,
		ExpireAt:        it.ExpireAt,
		ObtainTime:      it.ObtainTime,
		CooldownGroup:   tpl.CooldownGroup,
		EnhanceLevel:    it.EnhanceLevel,
		EnhanceBlessing: it.EnhanceBlessing,
		AffixEffects:    append([]string(nil), it.AffixEffects...),
	}
}

func (m *Bag) toContainerViews() []*ret.BagContainerView {
	infos := m.ListContainers()
	out := make([]*ret.BagContainerView, 0, len(infos))
	for _, c := range infos {
		out = append(out, &ret.BagContainerView{
			BagType:     ret.BagType(c.BagType),
			Used:        c.Used,
			Capacity:    c.Capacity,
			MaxCapacity: c.MaxCapacity,
		})
	}
	return out
}

func (m *Bag) GetInventory(_ context.Context, _ *iface.ClientCall, req *ret.GetInventory_Request) (*ret.GetInventory_Reply, error) {
	m.SweepExpired(m.now().Unix())
	var snap *pbi.AttrSnapshot
	if m.attr != nil {
		snap = m.attr.Recompute(0, false)
	} else {
		snap = &pbi.AttrSnapshot{}
	}
	filterBag := iface.BagAll
	if req != nil && req.BagType != ret.BagType_BAG_TYPE_UNSPECIFIED {
		filterBag = iface.BagType(req.BagType)
	}
	rep := &ret.GetInventory_Reply{
		MaxHp:       snap.MaxHp,
		Attack:      snap.Attack,
		Defense:     snap.Defense,
		SpeedCm:     snap.SpeedCm,
		WeaponModel: snap.WeaponModel,
		Containers:  m.toContainerViews(),
		CooldownsMs: m.Cooldowns(),
	}
	for _, it := range m.ListBag(filterBag) {
		rep.Bag = append(rep.Bag, m.toBagItemView(it, ""))
	}
	if m.equip != nil {
		for slot, it := range m.equip.ListEquipped() {
			rep.Equipped = append(rep.Equipped, m.toBagItemView(it, string(slot)))
		}
	}
	return rep, nil
}

func (m *Bag) EquipItem(ctx context.Context, call *iface.ClientCall, req *ret.EquipItem_Request) (*ret.EquipItem_Reply, error) {
	if req.ItemUid <= 0 {
		return nil, rpcx.BadRequest("item_uid required")
	}
	if m.equip == nil {
		return nil, rpcx.Unavailable("equip module unavailable")
	}
	slot, err := m.equip.Equip(identity.ItemUID(req.ItemUid))
	if err != nil {
		return nil, err
	}
	snap := m.refreshAndSync(ctx, call)
	return &ret.EquipItem_Reply{
		Slot:        string(slot),
		MaxHp:       snap.MaxHp,
		Attack:      snap.Attack,
		Defense:     snap.Defense,
		SpeedCm:     snap.SpeedCm,
		WeaponModel: snap.WeaponModel,
	}, nil
}

func (m *Bag) UnequipItem(ctx context.Context, call *iface.ClientCall, req *ret.UnequipItem_Request) (*ret.UnequipItem_Reply, error) {
	if req.Slot == "" {
		return nil, rpcx.BadRequest("slot required")
	}
	if m.equip == nil {
		return nil, rpcx.Unavailable("equip module unavailable")
	}
	if err := m.equip.Unequip(iface.EquipSlot(req.Slot)); err != nil {
		return nil, err
	}
	snap := m.refreshAndSync(ctx, call)
	return &ret.UnequipItem_Reply{
		MaxHp:       snap.MaxHp,
		Attack:      snap.Attack,
		Defense:     snap.Defense,
		SpeedCm:     snap.SpeedCm,
		WeaponModel: snap.WeaponModel,
	}, nil
}

func (m *Bag) UseItem(ctx context.Context, call *iface.ClientCall, req *ret.UseItem_Request) (*ret.UseItem_Reply, error) {
	if req.ItemUid <= 0 {
		return nil, rpcx.BadRequest("item_uid required")
	}
	res, err := m.Use(ctx, call, iface.ItemUseRequest{
		ItemUID:  identity.ItemUID(req.ItemUid),
		Count:    req.Count,
		TargetID: req.TargetId,
		Param:    req.Param,
	})
	if err != nil {
		return nil, err
	}
	granted := make([]*ret.BagItemView, 0, len(res.GrantedItems))
	for _, g := range res.GrantedItems {
		granted = append(granted, m.toBagItemView(g, ""))
	}
	return &ret.UseItem_Reply{
		ItemUid:         int64(res.ItemUID),
		TemplateId:      res.TemplateID,
		ConsumedCount:   res.ConsumedCount,
		RemainingCount:  res.RemainingCount,
		EffectType:      string(res.EffectType),
		EquippedSlot:    string(res.EquippedSlot),
		Healed:          res.Healed,
		CurrentHp:       res.CurrentHP,
		MaxHp:           res.MaxHP,
		BuffApplied:     res.BuffApplied,
		GoldDelta:       res.GoldDelta,
		GemsDelta:       res.GemsDelta,
		UnlockedMountId: res.UnlockedMountID,
		ExpandedBagType: ret.BagType(res.ExpandedBagType),
		NewBagCapacity:  res.NewBagCapacity,
		GrantedItems:    granted,
		CooldownGroup:   res.CooldownGroup,
		CooldownEndMs:   res.CooldownEndMs,
	}, nil
}

func (m *Bag) DiscardItem(_ context.Context, _ *iface.ClientCall, req *ret.DiscardItem_Request) (*ret.DiscardItem_Reply, error) {
	if req.ItemUid <= 0 {
		return nil, rpcx.BadRequest("item_uid required")
	}
	removed, remaining, err := m.Discard(identity.ItemUID(req.ItemUid), req.Count)
	if err != nil {
		return nil, err
	}
	return &ret.DiscardItem_Reply{
		ItemUid:        req.ItemUid,
		RemovedCount:   removed,
		RemainingCount: remaining,
	}, nil
}

func (m *Bag) SplitItem(_ context.Context, _ *iface.ClientCall, req *ret.SplitItem_Request) (*ret.SplitItem_Reply, error) {
	if req.ItemUid <= 0 || req.SplitCount <= 0 {
		return nil, rpcx.BadRequest("item_uid and positive split_count required")
	}
	src, created, err := m.Split(identity.ItemUID(req.ItemUid), req.SplitCount)
	if err != nil {
		return nil, err
	}
	return &ret.SplitItem_Reply{
		Source:  m.toBagItemView(src, ""),
		Created: m.toBagItemView(created, ""),
	}, nil
}

func (m *Bag) LockItem(_ context.Context, _ *iface.ClientCall, req *ret.LockItem_Request) (*ret.LockItem_Reply, error) {
	if req.ItemUid <= 0 {
		return nil, rpcx.BadRequest("item_uid required")
	}
	if err := m.SetLocked(identity.ItemUID(req.ItemUid), req.Locked); err != nil {
		return nil, err
	}
	return &ret.LockItem_Reply{
		ItemUid: req.ItemUid,
		Locked:  req.Locked,
	}, nil
}

func (m *Bag) SortBag(_ context.Context, _ *iface.ClientCall, req *ret.SortBag_Request) (*ret.SortBag_Reply, error) {
	bt := iface.BagAll
	if req != nil && req.BagType != ret.BagType_BAG_TYPE_UNSPECIFIED {
		bt = iface.BagType(req.BagType)
	}
	items, merged := m.Sort(bt)
	views := make([]*ret.BagItemView, 0, len(items))
	for _, it := range items {
		views = append(views, m.toBagItemView(it, ""))
	}
	return &ret.SortBag_Reply{
		Bag:          views,
		Containers:   m.toContainerViews(),
		MergedStacks: merged,
	}, nil
}

func (m *Bag) refreshAndSync(ctx context.Context, call *iface.ClientCall) *pbi.AttrSnapshot {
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
