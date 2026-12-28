package forge

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/table"
)

var _ iface.IForge = (*Forge)(nil)

// P6 M03 打造、强化保底与洗练命名常量（严禁魔法数字）。
const (
	forgeBpsBase            int32 = 10000
	enhanceBaseGold         int64 = 120
	enhanceGoldPerLevel     int64 = 80
	enhanceBaseMaterialCnt  int32 = 1
	enhanceMaterialTierStep int32 = 3
	enhanceFailBlessingGain int32 = 35
	enhanceRateTier1MaxLv   int32 = 2
	enhanceRateTier2MaxLv   int32 = 5
	enhanceRateTier3MaxLv   int32 = 8
	enhanceRateTier4MaxLv   int32 = 11
	enhanceRateTier1Bps     int32 = 10000 // +0 -> +3 100%
	enhanceRateTier2Bps     int32 = 8000  // +3 -> +6 80%
	enhanceRateTier3Bps     int32 = 6000  // +6 -> +9 60%
	enhanceRateTier4Bps     int32 = 4500  // +9 -> +12 45%
	enhanceRateTier5Bps     int32 = 3000  // +12 -> +15 30%

	reforgeGoldCost      int64 = 200
	reforgeMaterialCount int32 = 2
	reforgeDefaultSlots  int32 = 2
	reforgeBootsSlots    int32 = 1
)

type forgeRecipeEntry struct {
	ID               string
	Name             string
	OutputTemplateID uint64
	GoldCost         int64
	MaterialID       uint64
	MaterialCount    int32
	AffixSlots       int32
	PoolTag          string
	BoundOnCraft     bool
}

type affixPoolEntry struct {
	ID       string
	Name     string
	PoolTag  string
	EffectID string
	Weight   int32
	Rarity   int32
	Desc     string
}

var canonicalForgeRecipes = []forgeRecipeEntry{
	{ID: "craft_frontier_sword", Name: "锻造·边境大剑", OutputTemplateID: iface.TplFrontierGreatsword, GoldCost: 400, MaterialID: iface.TplWolfPelt, MaterialCount: 3, AffixSlots: 2, PoolTag: table.ForgePoolWeapon, BoundOnCraft: true},
	{ID: "craft_scout_armor", Name: "缝制·斥候皮甲", OutputTemplateID: iface.TplScoutArmor, GoldCost: 300, MaterialID: iface.TplWolfPelt, MaterialCount: 2, AffixSlots: 2, PoolTag: table.ForgePoolArmor, BoundOnCraft: true},
	{ID: "craft_ranger_boots", Name: "制革·游侠战靴", OutputTemplateID: iface.TplRangerBoots, GoldCost: 250, MaterialID: iface.TplWolfPelt, MaterialCount: 2, AffixSlots: 1, PoolTag: table.ForgePoolBoots, BoundOnCraft: true},
	{ID: "craft_guardian_ring", Name: "精铸·守护指环", OutputTemplateID: iface.TplGuardianRing, GoldCost: 500, MaterialID: iface.TplWolfPelt, MaterialCount: 4, AffixSlots: 2, PoolTag: table.ForgePoolAccessory, BoundOnCraft: true},
}

var canonicalAffixPool = []affixPoolEntry{
	{ID: "af_wpn_keen", Name: "锋芒", PoolTag: table.ForgePoolWeapon, EffectID: "eff_affix_keen_edge", Weight: 40, Rarity: 2, Desc: "攻击力 +25"},
	{ID: "af_wpn_slash", Name: "连斩", PoolTag: table.ForgePoolWeapon, EffectID: "eff_affix_slash_haste", Weight: 35, Rarity: 3, Desc: "斩击冷却 -0.4s，伤害 +25%"},
	{ID: "af_wpn_charge", Name: "远袭", PoolTag: table.ForgePoolWeapon, EffectID: "eff_affix_charge_reach", Weight: 25, Rarity: 3, Desc: "烈焰冲锋射程 +3m，伤害 +20%"},
	{ID: "af_arm_bastion", Name: "磐石", PoolTag: table.ForgePoolArmor, EffectID: "eff_affix_iron_bastion", Weight: 55, Rarity: 2, Desc: "最大生命 +240，防御 +18"},
	{ID: "af_arm_frost", Name: "严寒", PoolTag: table.ForgePoolArmor, EffectID: "eff_affix_frost_burst", Weight: 45, Rarity: 3, Desc: "极寒新星冷却 -1.5s，伤害 +30%"},
	{ID: "af_boot_swift", Name: "疾行", PoolTag: table.ForgePoolBoots, EffectID: "eff_affix_swift_stride", Weight: 60, Rarity: 2, Desc: "移动速度 +50cm/s"},
	{ID: "af_boot_bastion", Name: "固步", PoolTag: table.ForgePoolBoots, EffectID: "eff_affix_iron_bastion", Weight: 40, Rarity: 2, Desc: "最大生命 +240，防御 +18"},
	{ID: "af_acc_keen", Name: "锐意", PoolTag: table.ForgePoolAccessory, EffectID: "eff_affix_keen_edge", Weight: 35, Rarity: 2, Desc: "攻击力 +25"},
	{ID: "af_acc_slash", Name: "瞬刃", PoolTag: table.ForgePoolAccessory, EffectID: "eff_affix_slash_haste", Weight: 35, Rarity: 3, Desc: "斩击冷却 -0.4s，伤害 +25%"},
	{ID: "af_acc_frost", Name: "霜华", PoolTag: table.ForgePoolAccessory, EffectID: "eff_affix_frost_burst", Weight: 30, Rarity: 3, Desc: "极寒新星冷却 -1.5s，伤害 +30%"},
}

func listForgeRecipes() []forgeRecipeEntry {
	if tbl := table.Get(); tbl != nil && tbl.ForgeRecipeTable != nil {
		var out []forgeRecipeEntry
		tbl.ForgeRecipeTable.Range(func(_ string, r *table.ForgeRecipeElem) bool {
			out = append(out, forgeRecipeEntry{
				ID:               strings.TrimSpace(r.GetId()),
				Name:             r.GetName(),
				OutputTemplateID: r.GetOutputTemplateId(),
				GoldCost:         r.GetGoldCost(),
				MaterialID:       r.GetMaterialId(),
				MaterialCount:    r.GetMaterialCount(),
				AffixSlots:       r.GetAffixSlots(),
				PoolTag:          strings.TrimSpace(r.GetPoolTag()),
				BoundOnCraft:     r.GetBoundOnCraft(),
			})
			return true
		})
		slices.SortFunc(out, func(a, b forgeRecipeEntry) int {
			return strings.Compare(a.ID, b.ID)
		})
		if len(out) > 0 {
			return out
		}
	}
	cp := make([]forgeRecipeEntry, len(canonicalForgeRecipes))
	copy(cp, canonicalForgeRecipes)
	return cp
}

func lookupForgeRecipe(id string) (forgeRecipeEntry, bool) {
	id = strings.TrimSpace(id)
	for _, r := range listForgeRecipes() {
		if r.ID == id {
			return r, true
		}
	}
	return forgeRecipeEntry{}, false
}

func listAffixPool() []affixPoolEntry {
	if tbl := table.Get(); tbl != nil && tbl.AffixPoolTable != nil {
		var out []affixPoolEntry
		tbl.AffixPoolTable.Range(func(_ string, a *table.AffixPoolElem) bool {
			out = append(out, affixPoolEntry{
				ID:       strings.TrimSpace(a.GetId()),
				Name:     a.GetName(),
				PoolTag:  strings.TrimSpace(a.GetPoolTag()),
				EffectID: strings.TrimSpace(a.GetEffectId()),
				Weight:   a.GetWeight(),
				Rarity:   a.GetRarity(),
				Desc:     a.GetDesc(),
			})
			return true
		})
		slices.SortFunc(out, func(a, b affixPoolEntry) int {
			return strings.Compare(a.ID, b.ID)
		})
		if len(out) > 0 {
			return out
		}
	}
	cp := make([]affixPoolEntry, len(canonicalAffixPool))
	copy(cp, canonicalAffixPool)
	return cp
}

func poolTagForSlot(slot iface.EquipSlot) string {
	switch slot {
	case iface.SlotWeapon:
		return table.ForgePoolWeapon
	case iface.SlotArmor:
		return table.ForgePoolArmor
	case iface.SlotBoots:
		return table.ForgePoolBoots
	case iface.SlotAccessory:
		return table.ForgePoolAccessory
	default:
		return ""
	}
}

func enhanceSuccessRateBps(curLevel int32) int32 {
	switch {
	case curLevel <= enhanceRateTier1MaxLv:
		return enhanceRateTier1Bps
	case curLevel <= enhanceRateTier2MaxLv:
		return enhanceRateTier2Bps
	case curLevel <= enhanceRateTier3MaxLv:
		return enhanceRateTier3Bps
	case curLevel <= enhanceRateTier4MaxLv:
		return enhanceRateTier4Bps
	default:
		return enhanceRateTier5Bps
	}
}

func enhanceCostForLevel(curLevel int32) (goldCost int64, matCount int32) {
	goldCost = enhanceBaseGold + enhanceGoldPerLevel*int64(curLevel+1)
	matCount = enhanceBaseMaterialCnt + curLevel/enhanceMaterialTierStep
	return goldCost, matCount
}

// Forge 是 PlayerActor 独占的无锁装备打造/强化/洗练模块（纯行为模块 BasePlayerModule[iface.NoModel]）。
type Forge struct {
	iface.BasePlayerModule[iface.NoModel]
	bag    iface.IBag
	equip  iface.IEquip
	wallet iface.IWallet

	// RollBps 与 RollWeight 允许测试注入确定性随机源；生产默认走 math/rand/v2。
	RollBps    func() int32
	RollWeight func(totalWeight int32) int32
}

func (f *Forge) OnStarted() {
	ent := f.GetEntity()
	f.bag = giface.GetMust[iface.IBag](ent)
	f.equip = giface.GetMust[iface.IEquip](ent)
	f.wallet = giface.GetMust[iface.IWallet](ent)
}

func (f *Forge) rollBps() int32 {
	if f.RollBps != nil {
		return f.RollBps()
	}
	return int32(rand.IntN(int(forgeBpsBase)))
}

func (f *Forge) rollWeight(total int32) int32 {
	if total <= 1 {
		return 0
	}
	if f.RollWeight != nil {
		return f.RollWeight(total)
	}
	return int32(rand.IntN(int(total)))
}

func (f *Forge) rollDistinctAffixes(poolTag string, count int32) ([]string, error) {
	if count <= 0 {
		return nil, nil
	}
	if count > table.MaxItemAffixSlots {
		count = table.MaxItemAffixSlots
	}
	candidates := make([]affixPoolEntry, 0, 8)
	for _, entry := range listAffixPool() {
		if entry.PoolTag == poolTag {
			candidates = append(candidates, entry)
		}
	}
	if len(candidates) == 0 {
		return nil, iface.ErrForgePoolNotFound
	}
	picked := make([]string, 0, count)
	usedEff := make(map[string]bool, count)
	for int32(len(picked)) < count {
		var totalWeight int32
		avail := make([]affixPoolEntry, 0, len(candidates))
		for _, c := range candidates {
			if usedEff[c.EffectID] {
				continue
			}
			avail = append(avail, c)
			totalWeight += c.Weight
		}
		if len(avail) == 0 || totalWeight <= 0 {
			break
		}
		r := f.rollWeight(totalWeight)
		var acc int32
		chosen := avail[len(avail)-1]
		for _, c := range avail {
			acc += c.Weight
			if r < acc {
				chosen = c
				break
			}
		}
		usedEff[chosen.EffectID] = true
		picked = append(picked, chosen.EffectID)
	}
	slices.Sort(picked)
	return picked, nil
}

func (f *Forge) makeTxID(prefix, reqID string) string {
	reqID = strings.TrimSpace(reqID)
	if reqID != "" {
		return prefix + reqID
	}
	return fmt.Sprintf("%s%d", prefix, idgen.Next())
}

func (f *Forge) countConsumableMaterial(templateID uint64) int32 {
	nowUnix := time.Now().UTC().Unix()
	var total int32
	for _, it := range f.bag.ListBag(iface.BagAll) {
		if it.TemplateID != templateID || it.Locked || it.IsExpired(nowUnix) {
			continue
		}
		total += it.Count
	}
	return total
}

// consumeGoldAndMaterial 执行原子两阶段预检与扣减（防重放、跳过加锁/过期材料、失败精确回滚），并写入复式账本 system:sink。
func (f *Forge) consumeGoldAndMaterial(ctx context.Context, call *iface.ClientCall, txID, bizType string, goldCost int64, matID uint64, matCount int32) error {
	// 重放守卫：相同 request_id 派生的 txID 若已执行过，直接拒绝，严禁误触回滚刷金或二次扣料
	if txID != "" && f.wallet.HasTx(txID) {
		return iface.ErrForgeDuplicateRequest
	}
	if goldCost > 0 && f.wallet.Balance(iface.CurrencyGold) < goldCost {
		return iface.ErrForgeInsufficientGold
	}
	if matID > 0 && matCount > 0 && f.countConsumableMaterial(matID) < matCount {
		return iface.ErrForgeInsufficientMaterials
	}
	debitedGold := false
	if goldCost > 0 {
		before := f.wallet.Balance(iface.CurrencyGold)
		after, err := f.wallet.Debit(txID, iface.CurrencyGold, goldCost)
		if err != nil {
			return iface.ErrForgeInsufficientGold
		}
		debitedGold = before-after == goldCost
	}
	if matID > 0 && matCount > 0 {
		if _, err := f.bag.RemoveItem(0, matID, matCount); err != nil {
			if debitedGold {
				_, _ = f.wallet.Credit(txID+":rb_gold", iface.CurrencyGold, goldCost)
			}
			return iface.ErrForgeInsufficientMaterials
		}
	}
	if debitedGold && call != nil && call.RecordForgeSink != nil {
		if err := call.RecordForgeSink(ctx, txID, bizType, goldCost); err != nil {
			// 复式账本落账失败时完整回滚已扣减的玩家货币与材料，严格保证经济守恒
			if matID > 0 && matCount > 0 {
				_ = f.bag.AddItem(iface.BagItem{TemplateID: matID, Count: matCount})
			}
			_, _ = f.wallet.Credit(txID+":rb_ledger", iface.CurrencyGold, goldCost)
			return iface.ErrForgeLedgerFailed
		}
	}
	return nil
}

func (f *Forge) locateEquipment(uid identity.ItemUID) (item iface.BagItem, slot iface.EquipSlot, isEquipped bool, tpl iface.ItemTemplate, err error) {
	if uid <= 0 {
		return iface.BagItem{}, iface.SlotNone, false, iface.ItemTemplate{}, iface.ErrItemNotFound
	}
	if eqSlot, eqItem, ok := f.equip.GetEquippedByUID(uid); ok {
		item, slot, isEquipped = eqItem, eqSlot, true
	} else if bagItem, ok := f.bag.GetItem(uid); ok {
		item = bagItem
	} else {
		return iface.BagItem{}, iface.SlotNone, false, iface.ItemTemplate{}, iface.ErrItemNotFound
	}
	t, ok := f.bag.Template(item.TemplateID)
	if !ok || !t.IsEquippable() {
		return iface.BagItem{}, iface.SlotNone, false, iface.ItemTemplate{}, iface.ErrForgeItemNotEquippable
	}
	return item, slot, isEquipped, t, nil
}
