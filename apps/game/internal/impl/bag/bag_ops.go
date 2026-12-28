package bag

import (
	"context"
	"slices"
	"sort"

	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/identity"
)

// Use validates ownership, lock, expiry, batch flag, cooldown, and handler preconditions,
// then executes the registered ItemUseHandler with atomic rollback on execution failure.
func (m *Bag) Use(ctx context.Context, call *iface.ClientCall, req iface.ItemUseRequest) (*iface.ItemUseResult, error) {
	if req.ItemUID <= 0 {
		return nil, iface.ErrItemNotFound
	}
	useCount := req.Count
	if useCount <= 0 {
		useCount = 1
	}
	bm := m.Data().GetItems()
	key := int64(req.ItemUID)
	ci := bm.Get(key)
	if ci == nil {
		return nil, iface.ErrItemNotFound
	}
	now := m.now()
	nowUnix := now.Unix()
	nowMs := now.UnixMilli()

	tpl, ok := m.templates()[ci.GetTemplateId()]
	if !ok {
		return nil, iface.ErrUnknownTemplate
	}
	itemSnap := m.toBagItem(ci)
	if itemSnap.IsExpired(nowUnix) {
		before := m.CountByTemplate(itemSnap.TemplateID)
		bm.Remove(key)
		m.emitItemLog(itemEventExpire, "", itemSnap.UID, itemSnap.TemplateID, -itemSnap.Count, before, before-itemSnap.Count)
		return nil, iface.ErrItemExpired
	}
	if itemSnap.Locked {
		return nil, iface.ErrItemLocked
	}
	if useCount > itemSnap.Count {
		return nil, iface.ErrInsufficientItems
	}
	if useCount > 1 && !tpl.HasFlag(iface.FlagBatchUsable) {
		return nil, iface.ErrItemNotBatchUsable
	}

	var cdGroup string
	if tpl.CooldownMs > 0 {
		cdGroup = m.cooldownKey(tpl)
		if endMs := m.CooldownEndMs(cdGroup); endMs > nowMs {
			return nil, iface.ErrItemOnCooldown
		}
	}

	handler, ok := m.Registry.Resolve(tpl)
	if !ok {
		return nil, iface.ErrItemNotUsable
	}

	useCtx := &iface.ItemUseContext{
		Ctx:      ctx,
		Call:     call,
		Player:   m.GetEntity(),
		Bag:      m,
		Equip:    m.equip,
		Wallet:   m.wallet,
		Mount:    m.mount,
		Attr:     m.attr,
		Now:      now,
		Item:     itemSnap,
		Template: tpl,
		Count:    useCount,
		TargetID: req.TargetID,
		Param:    req.Param,
	}
	if err := handler.Validate(useCtx); err != nil {
		return nil, err
	}

	beforeTotal := m.CountByTemplate(itemSnap.TemplateID)
	var (
		res       *iface.ItemUseResult
		err       error
		remaining int32
	)

	if handler.SelfConsumes() {
		res, err = handler.Execute(useCtx)
		if err != nil {
			return nil, err
		}
		if res == nil {
			res = &iface.ItemUseResult{}
		}
		remaining = res.RemainingCount
	} else {
		// Deduct before Execute so LootBox gets freed slot when consuming entire stack,
		// and rollback atomically if Execute returns an error (e.g. dead/full HP in World).
		remaining = itemSnap.Count - useCount
		if remaining == 0 {
			bm.Remove(key)
		} else {
			ci.SetCount(remaining)
		}
		res, err = handler.Execute(useCtx)
		if err != nil {
			m.restoreExactItem(itemSnap)
			return nil, err
		}
		if res == nil {
			res = &iface.ItemUseResult{}
		}
	}

	res.ItemUID = itemSnap.UID
	res.TemplateID = itemSnap.TemplateID
	if res.ConsumedCount == 0 {
		res.ConsumedCount = useCount
	}
	res.RemainingCount = remaining
	if res.EffectType == iface.EffectNone {
		res.EffectType = tpl.UseEffect.Type
	}
	if tpl.CooldownMs > 0 {
		endMs := nowMs + tpl.CooldownMs
		m.setCooldown(cdGroup, endMs)
		res.CooldownGroup = cdGroup
		res.CooldownEndMs = endMs
	}
	if !handler.SelfConsumes() {
		afterTotal := m.CountByTemplate(itemSnap.TemplateID)
		m.emitItemLog(itemEventUse, "", itemSnap.UID, itemSnap.TemplateID, -useCount, beforeTotal, afterTotal)
	}
	return res, nil
}

func (m *Bag) restoreExactItem(snap iface.BagItem) {
	bm := m.Data().GetItems()
	key := int64(snap.UID)
	if existing := bm.Get(key); existing != nil {
		existing.SetCount(snap.Count)
		return
	}
	ci := new(model.CharItem)
	ci.SetUid(key)
	ci.SetTemplateId(snap.TemplateID)
	ci.SetCount(snap.Count)
	ci.SetBagType(int32(snap.BagType))
	ci.SetBound(snap.Bound)
	ci.SetLocked(snap.Locked)
	ci.SetExpireAt(snap.ExpireAt)
	ci.SetObtainTime(snap.ObtainTime)
	if snap.EnhanceLevel > 0 {
		ci.SetEnhanceLevel(snap.EnhanceLevel)
	}
	if snap.EnhanceBlessing > 0 {
		ci.SetEnhanceBlessing(snap.EnhanceBlessing)
	}
	if len(snap.AffixEffects) > 0 {
		ci.ReplaceAffixEffects(snap.AffixEffects)
	}
	bm.Set(key, ci)
	if snap.ExpireAt > 0 {
		m.hasTimedItems = true
	}
}

func (m *Bag) Discard(itemUID identity.ItemUID, count int32) (int32, int32, error) {
	if itemUID <= 0 {
		return 0, 0, iface.ErrItemNotFound
	}
	bm := m.Data().GetItems()
	key := int64(itemUID)
	ci := bm.Get(key)
	if ci == nil {
		return 0, 0, iface.ErrItemNotFound
	}
	tpl, ok := m.templates()[ci.GetTemplateId()]
	if !ok {
		return 0, 0, iface.ErrUnknownTemplate
	}
	if ci.GetLocked() {
		return 0, ci.GetCount(), iface.ErrItemLocked
	}
	if !tpl.HasFlag(iface.FlagDiscardable) {
		return 0, ci.GetCount(), iface.ErrItemNotDiscardable
	}
	cur := ci.GetCount()
	removeCnt := count
	if removeCnt <= 0 {
		removeCnt = cur
	}
	if removeCnt > cur {
		return 0, cur, iface.ErrInsufficientItems
	}
	before := m.CountByTemplate(ci.GetTemplateId())
	remaining := cur - removeCnt
	if remaining == 0 {
		bm.Remove(key)
	} else {
		ci.SetCount(remaining)
	}
	m.emitItemLog(itemEventDiscard, "", itemUID, ci.GetTemplateId(), -removeCnt, before, before-removeCnt)
	return removeCnt, remaining, nil
}

func (m *Bag) Split(itemUID identity.ItemUID, splitCount int32) (iface.BagItem, iface.BagItem, error) {
	if itemUID <= 0 {
		return iface.BagItem{}, iface.BagItem{}, iface.ErrItemNotFound
	}
	bm := m.Data().GetItems()
	key := int64(itemUID)
	ci := bm.Get(key)
	if ci == nil {
		return iface.BagItem{}, iface.BagItem{}, iface.ErrItemNotFound
	}
	tpl, ok := m.templates()[ci.GetTemplateId()]
	if !ok {
		return iface.BagItem{}, iface.BagItem{}, iface.ErrUnknownTemplate
	}
	if ci.GetExpireAt() > 0 && m.now().Unix() >= ci.GetExpireAt() {
		return iface.BagItem{}, iface.BagItem{}, iface.ErrItemExpired
	}
	if ci.GetLocked() {
		return iface.BagItem{}, iface.BagItem{}, iface.ErrItemLocked
	}
	if !tpl.IsStackable() {
		return iface.BagItem{}, iface.BagItem{}, iface.ErrItemNotStackable
	}
	cur := ci.GetCount()
	if splitCount <= 0 || splitCount >= cur {
		return iface.BagItem{}, iface.BagItem{}, iface.ErrInvalidSplitCount
	}
	bt := m.resolveItemBagType(ci)
	if int32(m.BagCount(bt)) >= m.BagCapacity(bt) {
		return iface.BagItem{}, iface.BagItem{}, iface.ErrBagFull
	}

	ci.SetCount(cur - splitCount)
	newUID := idgen.NextItemUID()
	created := new(model.CharItem)
	created.SetUid(int64(newUID))
	created.SetTemplateId(ci.GetTemplateId())
	created.SetCount(splitCount)
	created.SetBagType(int32(bt))
	created.SetBound(ci.GetBound())
	created.SetLocked(false)
	created.SetExpireAt(ci.GetExpireAt())
	created.SetObtainTime(ci.GetObtainTime())
	bm.Set(int64(newUID), created)

	return m.toBagItem(ci), m.toBagItem(created), nil
}

func (m *Bag) SetLocked(itemUID identity.ItemUID, locked bool) error {
	if itemUID <= 0 {
		return iface.ErrItemNotFound
	}
	ci := m.Data().GetItems().Get(int64(itemUID))
	if ci == nil {
		return iface.ErrItemNotFound
	}
	if ci.GetLocked() != locked {
		ci.SetLocked(locked)
	}
	return nil
}

// Sort sweeps expired items, merges fragmented compatible stacks inside the target bag(s),
// and returns the deterministically sorted item view.
func (m *Bag) Sort(bagType iface.BagType) ([]iface.BagItem, int32) {
	m.SweepExpired(m.now().Unix())
	bm := m.Data().GetItems()

	// Group compatible stackable entries (never merge locked items into unlocked ones or across expiry/bind).
	type groupKey struct {
		stackKey
		locked bool
	}
	groups := make(map[groupKey][]int64)
	bm.Range(func(k int64, it *model.CharItem) bool {
		if it == nil {
			return true
		}
		bt := m.resolveItemBagType(it)
		if bagType != iface.BagAll && bt != bagType {
			return true
		}
		tpl, ok := m.templates()[it.GetTemplateId()]
		if !ok || !tpl.IsStackable() {
			return true
		}
		gk := groupKey{
			stackKey: stackKey{
				bagType:    bt,
				templateID: it.GetTemplateId(),
				bound:      it.GetBound(),
				expireAt:   it.GetExpireAt(),
			},
			locked: it.GetLocked(),
		}
		groups[gk] = append(groups[gk], k)
		return true
	})

	var mergedStacks int32
	for gk, uids := range groups {
		if len(uids) <= 1 {
			continue
		}
		slices.Sort(uids)
		maxStack := m.templates()[gk.templateID].EffectiveMaxStack()
		var total int32
		for _, k := range uids {
			if it := bm.Get(k); it != nil {
				total += it.GetCount()
			}
		}
		rem := total
		for _, k := range uids {
			it := bm.Get(k)
			if it == nil {
				continue
			}
			if rem <= 0 {
				bm.Remove(k)
				mergedStacks++
				continue
			}
			want := min(rem, maxStack)
			if it.GetCount() != want {
				it.SetCount(want)
			}
			rem -= want
		}
	}

	items := m.ListBag(bagType)
	sortItemsDeterministic(items)
	return items, mergedStacks
}

func sortItemsDeterministic(items []iface.BagItem) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.BagType != b.BagType {
			return a.BagType < b.BagType
		}
		if a.Category != b.Category {
			return a.Category < b.Category
		}
		if a.Quality != b.Quality {
			return a.Quality > b.Quality // 高品质排前面
		}
		if a.TemplateID != b.TemplateID {
			return a.TemplateID < b.TemplateID
		}
		// 限时道具排在永久道具前且快过期的优先展示
		if (a.ExpireAt > 0) != (b.ExpireAt > 0) {
			return a.ExpireAt > 0
		}
		if a.ExpireAt != b.ExpireAt {
			return a.ExpireAt < b.ExpireAt
		}
		return a.UID < b.UID
	})
}

// SweepExpired removes all items whose ExpireAt <= nowUnix and logs item_expire events.
func (m *Bag) SweepExpired(nowUnix int64) int {
	bm := m.Data().GetItems()
	var expiredKeys []int64
	hasRemainingTimed := false
	bm.Range(func(k int64, it *model.CharItem) bool {
		if it == nil {
			return true
		}
		exp := it.GetExpireAt()
		if exp > 0 {
			if nowUnix >= exp {
				expiredKeys = append(expiredKeys, k)
			} else {
				hasRemainingTimed = true
			}
		}
		return true
	})
	m.hasTimedItems = hasRemainingTimed
	if len(expiredKeys) == 0 {
		return 0
	}
	slices.Sort(expiredKeys)
	for _, k := range expiredKeys {
		it := bm.Get(k)
		if it == nil {
			continue
		}
		tplID := it.GetTemplateId()
		cnt := it.GetCount()
		before := m.CountByTemplate(tplID)
		bm.Remove(k)
		m.emitItemLog(itemEventExpire, "", identity.ItemUID(k), tplID, -cnt, before, before-cnt)
	}
	return len(expiredKeys)
}

func (m *Bag) ListBag(bagType iface.BagType) []iface.BagItem {
	bm := m.Data().GetItems()
	if bm.Len() == 0 {
		return nil
	}
	out := make([]iface.BagItem, 0, bm.Len())
	bm.Range(func(_ int64, it *model.CharItem) bool {
		if it == nil {
			return true
		}
		bi := m.toBagItem(it)
		if bagType != iface.BagAll && bi.BagType != bagType {
			return true
		}
		out = append(out, bi)
		return true
	})
	sortItemsDeterministic(out)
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
	return m.toBagItem(it), true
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
	out := m.toBagItem(it)
	bm.Remove(key)
	return out, true
}

func (m *Bag) PutBackItem(item iface.BagItem) error {
	bt := item.BagType
	if !iface.IsValidBagType(bt) {
		if tpl, ok := m.templates()[item.TemplateID]; ok {
			bt = tpl.ResolvedBagType()
		} else {
			bt = iface.BagMain
		}
	}
	if int32(m.BagCount(bt)) >= m.BagCapacity(bt) {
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
	ci.SetBagType(int32(bt))
	ci.SetBound(item.Bound)
	ci.SetLocked(item.Locked)
	ci.SetExpireAt(item.ExpireAt)
	ci.SetObtainTime(item.ObtainTime)
	if item.EnhanceLevel > 0 {
		ci.SetEnhanceLevel(item.EnhanceLevel)
	}
	if item.EnhanceBlessing > 0 {
		ci.SetEnhanceBlessing(item.EnhanceBlessing)
	}
	if len(item.AffixEffects) > 0 {
		ci.ReplaceAffixEffects(item.AffixEffects)
	}
	m.Data().GetItems().Set(int64(uid), ci)
	if item.ExpireAt > 0 {
		m.hasTimedItems = true
	}
	return nil
}

// UpdateBagItemMeta updates enhancement level, blessing pity, and affix effects on an existing bag item.
func (m *Bag) UpdateBagItemMeta(uid identity.ItemUID, enhanceLevel, enhanceBlessing int32, affixEffects []string) (iface.BagItem, bool) {
	if uid <= 0 {
		return iface.BagItem{}, false
	}
	ci := m.Data().GetItems().Get(int64(uid))
	if ci == nil {
		return iface.BagItem{}, false
	}
	ci.SetEnhanceLevel(enhanceLevel)
	ci.SetEnhanceBlessing(enhanceBlessing)
	ci.ReplaceAffixEffects(affixEffects)
	return m.toBagItem(ci), true
}
