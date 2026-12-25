package bag

import (
	"sort"

	"grain_game/apps/game/internal/iface"
)

// UseRegistry maps structured item types and optional effect overrides to stateless ItemUseHandler strategies.
// Resolution priority:
//  1. Exact UseEffect.Type override (RegisterEffect) — optional per-effect specialization
//  2. Fine-grained ItemSubType (RegisterSubType, derived from tid / 10_000) — primary consumable dispatch
//  3. Top-level ItemCategory (RegisterCategory, derived from tid / 1_000_000) — category fallback (e.g. all Equipment)
//
// Owned by a single PlayerActor and therefore lock-free.
type UseRegistry struct {
	byEffect   map[iface.ItemUseEffectType]iface.ItemUseHandler
	bySubType  map[iface.ItemSubType]iface.ItemUseHandler
	byCategory map[iface.ItemCategory]iface.ItemUseHandler
}

func NewUseRegistry() *UseRegistry {
	return &UseRegistry{
		byEffect:   make(map[iface.ItemUseEffectType]iface.ItemUseHandler),
		bySubType:  make(map[iface.ItemSubType]iface.ItemUseHandler),
		byCategory: make(map[iface.ItemCategory]iface.ItemUseHandler),
	}
}

// NewDefaultUseRegistry constructs a registry pre-populated with built-in Category & SubType handlers.
func NewDefaultUseRegistry() *UseRegistry {
	r := NewUseRegistry()
	// Category-level fallback: every 1_xx_xxxx equipment item equips directly.
	r.RegisterCategory(iface.ItemCategoryEquipment, EquipItemHandler{})
	// SubType-level primary handlers for 2_xx_xxxx consumables.
	r.RegisterSubType(iface.SubTypePotion, HealItemHandler{})
	r.RegisterSubType(iface.SubTypeElixir, BuffItemHandler{})
	r.RegisterSubType(iface.SubTypeCurrencyPouch, GrantCurrencyHandler{})
	r.RegisterSubType(iface.SubTypeLootBox, LootBoxHandler{})
	r.RegisterSubType(iface.SubTypeMountToken, UnlockMountHandler{})
	r.RegisterSubType(iface.SubTypeBagExpansion, ExpandBagHandler{})
	return r
}

func (r *UseRegistry) RegisterCategory(cat iface.ItemCategory, h iface.ItemUseHandler) {
	if cat == iface.ItemCategoryUnknown || h == nil {
		panic("bag: invalid category handler registration")
	}
	r.byCategory[cat] = h
}

func (r *UseRegistry) RegisterSubType(subType iface.ItemSubType, h iface.ItemUseHandler) {
	if subType == iface.SubTypeNone || h == nil {
		panic("bag: invalid subType handler registration")
	}
	r.bySubType[subType] = h
}

func (r *UseRegistry) RegisterEffect(effect iface.ItemUseEffectType, h iface.ItemUseHandler) {
	if effect == iface.EffectNone || h == nil {
		panic("bag: invalid effect handler registration")
	}
	r.byEffect[effect] = h
}

// Resolve finds the most specific handler for tpl:
// UseEffect.Type (override) -> ResolvedSubType (tid / 10_000) -> ResolvedCategory (tid / 1_000_000).
func (r *UseRegistry) Resolve(tpl iface.ItemTemplate) (iface.ItemUseHandler, bool) {
	if r == nil {
		return nil, false
	}
	if tpl.UseEffect.Type != iface.EffectNone {
		if h, ok := r.byEffect[tpl.UseEffect.Type]; ok {
			return h, true
		}
	}
	if sub := tpl.ResolvedSubType(); sub != iface.SubTypeNone {
		if h, ok := r.bySubType[sub]; ok {
			return h, true
		}
	}
	if cat := tpl.ResolvedCategory(); cat != iface.ItemCategoryUnknown {
		if h, ok := r.byCategory[cat]; ok {
			return h, true
		}
	}
	return nil, false
}

func (r *UseRegistry) RegisteredCategories() []iface.ItemCategory {
	out := make([]iface.ItemCategory, 0, len(r.byCategory))
	for k := range r.byCategory {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (r *UseRegistry) RegisteredSubTypes() []iface.ItemSubType {
	out := make([]iface.ItemSubType, 0, len(r.bySubType))
	for k := range r.bySubType {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (r *UseRegistry) RegisteredEffects() []iface.ItemUseEffectType {
	out := make([]iface.ItemUseEffectType, 0, len(r.byEffect))
	for k := range r.byEffect {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
