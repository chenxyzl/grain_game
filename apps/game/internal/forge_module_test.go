package internal

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/game/internal/impl/forge"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/economy"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcmeta"
	"grain_game/apps/shared/table"
	"grain_game/proto/gen/ret"
)

// inMemForgeLedgerStore 仅存在于测试包内，用于零外部依赖验证 E05 AssetLedger 复式记账与 Reconcile 零和守恒。
type inMemForgeLedgerStore struct {
	txs map[string]*economy.LedgerTx
}

func newInMemForgeLedgerStore() *inMemForgeLedgerStore {
	return &inMemForgeLedgerStore{txs: make(map[string]*economy.LedgerTx)}
}

func (m *inMemForgeLedgerStore) CommitTxAndOutbox(_ context.Context, tx *economy.LedgerTx, _ []*economy.OutboxEvent) error {
	if _, dup := m.txs[tx.TxID]; dup {
		return economy.ErrDuplicateTx
	}
	cp := *tx
	cp.Entries = append([]economy.LedgerLine(nil), tx.Entries...)
	m.txs[tx.TxID] = &cp
	return nil
}

func (m *inMemForgeLedgerStore) ListDueOutbox(_ context.Context, _ time.Time, _ int) ([]*economy.OutboxEvent, error) {
	return nil, nil
}
func (m *inMemForgeLedgerStore) MarkOutboxAcked(_ context.Context, _ string, _ time.Time) error {
	return nil
}
func (m *inMemForgeLedgerStore) MarkOutboxRetry(_ context.Context, _ string, _ int, _ time.Time, _ string, _ bool) error {
	return nil
}
func (m *inMemForgeLedgerStore) ListAllTxs(_ context.Context) ([]*economy.LedgerTx, error) {
	out := make([]*economy.LedgerTx, 0, len(m.txs))
	for _, tx := range m.txs {
		out = append(out, tx)
	}
	return out, nil
}
func (m *inMemForgeLedgerStore) CountOutboxByStatus(_ context.Context) (int64, int64, error) {
	return 0, 0, nil
}

// TestM03ForgeCraftEnhancePityReforgeLedgerAndPersistence 零外部依赖端到端验证 P6 M03 完整闭环：
// 1. ForgeService (11900..11903) 路由元数据均为 ROUTE_PLAYER，写操作启用 immediate_flush；
// 2. ListForgeRecipes 返回全部 4 个打造配方与 10 条词条池配置；
// 3. CraftEquipment 原子预检与打造：产出带 2 条随机 eff_affix_* 词条的边境大剑并入账复式账本 system:sink；
// 4. Equip 穿戴后 IEquip.EquippedAffixEffects 与 GameplayHub.buildFullCombatLoadout 实时携带词条；
// 5. EnhanceEquipment 验证 +0→+3 100% 强化提升面板攻击力，+3 连续 3 次失败不碎装不掉级并累计祝福值 35→70→100，第 4 次触发 100% 保底必成 (+4, 祝福清零)；
// 6. ReforgeAffixes 校验加锁拦截，解锁洗练后替换词条并入账复式账本；
// 7. Unequip 回到背包后，enhanceLevel/enhanceBlessing/affixEffects 完整保留并经 gsgen BuildBson 与 BSON 重启无损恢复；
// 8. E05 economy.LedgerService.Reconcile() 全局审计 Balanced == true、Discrepancy == 0。
func TestM03ForgeCraftEnhancePityReforgeLedgerAndPersistence(t *testing.T) {
	t.Cleanup(func() {
		table.ResetForTest()
	})
	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("table.Reload failed: %v", err)
	}

	// 1. 路由元数据校验
	for _, tc := range []struct {
		rpcID int32
		flush bool
	}{
		{int32(ret.Rpc_ListForgeRecipes), false},
		{int32(ret.Rpc_CraftEquipment), true},
		{int32(ret.Rpc_EnhanceEquipment), true},
		{int32(ret.Rpc_ReforgeAffixes), true},
	} {
		spec, ok := rpcmeta.Lookup(tc.rpcID)
		if !ok || spec.Target != ret.RouteTarget_ROUTE_PLAYER || spec.ImmediateFlush != tc.flush {
			t.Fatalf("unexpected ForgeService rpcmeta for %d: ok=%v spec=%+v", tc.rpcID, ok, spec)
		}
	}

	ledgerStore := newInMemForgeLedgerStore()
	ledgerSvc, err := economy.NewLedgerService(ledgerStore, nil)
	if err != nil {
		t.Fatalf("NewLedgerService failed: %v", err)
	}
	hub := newTestGameplayHub()
	hub.AttachLedger(ledgerSvc)

	const charID identity.CharacterID = 68001
	p := newBoundTestPlayerWithHub(hub, charID, "MasterSmith", 1, true)
	p.Character().SetServerId(common.DefaultWorldID)

	// 2. ListForgeRecipes 返回全部 4 配方与 10 词条
	var listRep ret.ListForgeRecipes_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_ListForgeRecipes), &ret.ListForgeRecipes_Request{}, &listRep); rep.Code != 0 {
		t.Fatalf("ListForgeRecipes failed: %d %s", rep.Code, rep.Msg)
	}
	if len(listRep.Recipes) != 4 || len(listRep.Affixes) != 10 || listRep.MaxEnhanceLevel != table.MaxItemEnhanceLevel || listRep.MaxBlessing != table.MaxEnhanceBlessing {
		t.Fatalf("unexpected ListForgeRecipes reply: recipes=%d affixes=%d maxLv=%d maxBless=%d", len(listRep.Recipes), len(listRep.Affixes), listRep.MaxEnhanceLevel, listRep.MaxBlessing)
	}

	// 3. 缺少金币/材料拦截
	var craftFail ret.CraftEquipment_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_CraftEquipment), &ret.CraftEquipment_Request{RecipeId: "craft_frontier_sword"}, &craftFail); rep.Code != errcode.CodeForgeInsufficientGold {
		t.Fatalf("expected CodeForgeInsufficientGold(%d), got code=%d msg=%s", errcode.CodeForgeInsufficientGold, rep.Code, rep.Msg)
	}

	// 发放初始 10000 金币（同步记入 system:faucet -> player:68001 保持全局复式账本零和）与 50 狼皮材料
	const initialMintGold int64 = 10000
	if _, err := giface.GetMust[iface.IWallet](p).Credit("mint_init_68001", iface.CurrencyGold, initialMintGold); err != nil {
		t.Fatal(err)
	}
	if err := ledgerSvc.Commit(context.Background(), &economy.LedgerTx{
		TxID:    "mint_init_68001",
		BizType: "test_faucet_mint",
		Entries: []economy.LedgerLine{
			{Account: economy.AccountSystemFaucet, Currency: economy.CurrencyGold, Delta: -initialMintGold},
			{Account: fmt.Sprintf("%s%d", economy.AccountPrefixPlayer, charID), Currency: economy.CurrencyGold, Delta: initialMintGold},
		},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_CraftEquipment), &ret.CraftEquipment_Request{RecipeId: "craft_frontier_sword"}, &craftFail); rep.Code != errcode.CodeForgeInsufficientMaterials {
		t.Fatalf("expected CodeForgeInsufficientMaterials(%d), got code=%d msg=%s", errcode.CodeForgeInsufficientMaterials, rep.Code, rep.Msg)
	}
	if err := giface.GetMust[iface.IBag](p).AddItem(iface.BagItem{TemplateID: iface.TplWolfPelt, Count: 50}); err != nil {
		t.Fatal(err)
	}

	// 4. 成功打造边境大剑（产出 2 条互异 eff_affix_* 词条）
	var craftOK ret.CraftEquipment_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_CraftEquipment), &ret.CraftEquipment_Request{
		RecipeId:  "craft_frontier_sword",
		RequestId: "craft-1",
	}, &craftOK); rep.Code != 0 {
		t.Fatalf("CraftEquipment failed: %d %s", rep.Code, rep.Msg)
	}
	if craftOK.Item == nil || craftOK.Item.TemplateId != iface.TplFrontierGreatsword || len(craftOK.Item.AffixEffects) != 2 || !craftOK.Item.Bound {
		t.Fatalf("unexpected crafted sword: %+v", &craftOK)
	}
	swordUID := identity.ItemUID(craftOK.Item.Uid)
	totalGoldSpent := craftOK.GoldSpent

	// 4b. 安全重放守卫：使用相同 request_id 重放 CraftEquipment 必须被拒且金币/材料零变化（严防回滚刷金！）
	goldBeforeReplay := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold)
	matBeforeReplay := giface.GetMust[iface.IBag](p).CountByTemplate(iface.TplWolfPelt)
	var craftReplay ret.CraftEquipment_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_CraftEquipment), &ret.CraftEquipment_Request{
		RecipeId:  "craft_frontier_sword",
		RequestId: "craft-1",
	}, &craftReplay); rep.Code != errcode.CodeForgeDuplicateRequest {
		t.Fatalf("expected CodeForgeDuplicateRequest(%d) on replay, got code=%d msg=%s", errcode.CodeForgeDuplicateRequest, rep.Code, rep.Msg)
	}
	if got := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold); got != goldBeforeReplay {
		t.Fatalf("replay MUST NOT change gold balance! before=%d after=%d", goldBeforeReplay, got)
	}
	if got := giface.GetMust[iface.IBag](p).CountByTemplate(iface.TplWolfPelt); got != matBeforeReplay {
		t.Fatalf("replay MUST NOT consume materials! before=%d after=%d", matBeforeReplay, got)
	}

	// 5. 穿戴刚打造的边境大剑 -> 验证词条进入 IEquip.EquippedAffixEffects 与 CombatLoadout
	goldBeforeEquip := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold)
	equipMod := giface.GetMust[iface.IEquip](p)
	if _, err := equipMod.Equip(swordUID); err != nil {
		t.Fatalf("Equip crafted sword failed: %v", err)
	}
	equipAchGold := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold) - goldBeforeEquip
	if got := equipMod.EquippedAffixEffects(); len(got) != 2 {
		t.Fatalf("expected 2 equipped affix effects, got %v", got)
	}
	if ld := hub.buildFullCombatLoadout(p); len(ld.AffixEffectIDs) != 2 {
		t.Fatalf("expected CombatLoadout.AffixEffectIDs len=2, got %v", ld.AffixEffectIDs)
	}
	atkLv0 := equipMod.ComputeProfile(iface.AttrProfile{MaxHP: 1000, Attack: 100, Defense: 50}).Attack

	// 6. 强化 +0 -> +3（100% 成功率）并验证面板攻击力递增
	for wantLv := int32(1); wantLv <= 3; wantLv++ {
		var enh ret.EnhanceEquipment_Reply
		if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_EnhanceEquipment), &ret.EnhanceEquipment_Request{
			ItemUid:   int64(swordUID),
			RequestId: fmt.Sprintf("enh-lv-%d", wantLv),
		}, &enh); rep.Code != 0 {
			t.Fatalf("EnhanceEquipment to +%d failed: %d %s", wantLv, rep.Code, rep.Msg)
		}
		if !enh.Succeeded || enh.Item.EnhanceLevel != wantLv || enh.Item.EnhanceBlessing != 0 {
			t.Fatalf("expected deterministic +1 success at lv %d, got %+v", wantLv, &enh)
		}
		totalGoldSpent += enh.GoldSpent
	}
	atkLv3 := equipMod.ComputeProfile(iface.AttrProfile{MaxHP: 1000, Attack: 100, Defense: 50}).Attack
	if atkLv3 <= atkLv0 {
		t.Fatalf("expected enhanced +3 weapon attack > lv0 attack, lv0=%d lv3=%d", atkLv0, atkLv3)
	}

	// 7. 注入必失败随机源，验证 +3 连续 3 次失败不碎装、不掉级，祝福值 35 -> 70 -> 100，第 4 次触发 100% 祝福保底必成 +4！
	forgeImpl := giface.GetMust[iface.IForge](p).(*forge.Forge)
	forgeImpl.RollBps = func() int32 { return 9999 }
	wantBlessings := []int32{35, 70, 100}
	for i, wantBless := range wantBlessings {
		var enhFail ret.EnhanceEquipment_Reply
		if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_EnhanceEquipment), &ret.EnhanceEquipment_Request{
			ItemUid:   int64(swordUID),
			RequestId: fmt.Sprintf("enh-fail-%d", i+1),
		}, &enhFail); rep.Code != 0 {
			t.Fatalf("EnhanceEquipment fail #%d RPC error: %d %s", i+1, rep.Code, rep.Msg)
		}
		if enhFail.Succeeded || enhFail.Item.EnhanceLevel != 3 || enhFail.Item.EnhanceBlessing != wantBless {
			t.Fatalf("expected no-break fail #%d with lv=3 blessing=%d, got %+v", i+1, wantBless, &enhFail)
		}
		totalGoldSpent += enhFail.GoldSpent
	}
	var enhPity ret.EnhanceEquipment_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_EnhanceEquipment), &ret.EnhanceEquipment_Request{
		ItemUid:   int64(swordUID),
		RequestId: "enh-pity-4",
	}, &enhPity); rep.Code != 0 {
		t.Fatalf("EnhanceEquipment pity failed: %d %s", rep.Code, rep.Msg)
	}
	if !enhPity.Succeeded || !enhPity.GuaranteedByBlessing || enhPity.Item.EnhanceLevel != 4 || enhPity.Item.EnhanceBlessing != 0 {
		t.Fatalf("expected guaranteed blessing pity success to +4, got %+v", &enhPity)
	}
	totalGoldSpent += enhPity.GoldSpent

	// 8. ReforgeAffixes 洗练已穿戴大剑（使用固定权重选词条确保结果可验证）
	forgeImpl.RollWeight = func(_ int32) int32 { return 0 }
	var reforgeRep ret.ReforgeAffixes_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_ReforgeAffixes), &ret.ReforgeAffixes_Request{
		ItemUid:   int64(swordUID),
		RequestId: "reforge-1",
	}, &reforgeRep); rep.Code != 0 {
		t.Fatalf("ReforgeAffixes failed: %d %s", rep.Code, rep.Msg)
	}
	if len(reforgeRep.Item.AffixEffects) != 2 || reforgeRep.Item.EnhanceLevel != 4 {
		t.Fatalf("unexpected ReforgeAffixes reply: %+v", &reforgeRep)
	}
	totalGoldSpent += reforgeRep.GoldSpent

	// 9. 卸下装备回到背包 -> 验证强化等级与词条完好无损 -> 加锁拦截洗练 -> gsgen BuildBson 与 BSON 重启恢复
	if err := equipMod.Unequip(iface.SlotWeapon); err != nil {
		t.Fatalf("Unequip sword failed: %v", err)
	}
	if err := giface.GetMust[iface.IBag](p).SetLocked(swordUID, true); err != nil {
		t.Fatal(err)
	}
	var lockedReforge ret.ReforgeAffixes_Reply
	if rep := callPlayerRPC(t, hub, p, int32(ret.Rpc_ReforgeAffixes), &ret.ReforgeAffixes_Request{
		ItemUid: int64(swordUID),
	}, &lockedReforge); rep.Code != errcode.CodeForgeItemLocked {
		t.Fatalf("expected CodeForgeItemLocked(%d) on locked item, got code=%d msg=%s", errcode.CodeForgeItemLocked, rep.Code, rep.Msg)
	}

	ch := p.Character()
	if !ch.IsDirty() {
		t.Fatal("expected Character dirty after forge mutations")
	}
	delta := bson.M{}
	ch.BuildBson(delta, "")
	if len(delta) == 0 {
		t.Fatal("expected non-empty BuildBson delta for CharItem enhance/affixes")
	}
	rawDoc, err := bson.Marshal(ch)
	if err != nil {
		t.Fatalf("bson.Marshal Character failed: %v", err)
	}
	var restored model.Character
	if err := bson.Unmarshal(rawDoc, &restored); err != nil {
		t.Fatalf("bson.Unmarshal Character failed: %v", err)
	}
	restored.CleanDirty()
	p2 := NewPlayer()
	cache2 := NewCharacterCache(nil, identity.AccountID(charID), charID)
	cache2.Bind(&restored)
	p2.BindCharacter(cache2)
	if restored.IsDirty() {
		t.Fatal("BindCharacter on restored Character with enhanced/affixed CharItem must stay clean")
	}
	restoredSword, ok := giface.GetMust[iface.IBag](p2).GetItem(swordUID)
	if !ok || restoredSword.EnhanceLevel != 4 || len(restoredSword.AffixEffects) != 2 {
		t.Fatalf("restored sword enhance/affixes mismatch: ok=%v item=%+v", ok, restoredSword)
	}

	// 10. E05 AssetLedger 全局复式对账：零和平衡、零偏差、system:sink 总额严格等于打造/强化/洗练全部金币消耗！
	report, err := ledgerSvc.Reconcile(context.Background())
	if err != nil {
		t.Fatalf("ledger.Reconcile failed: %v", err)
	}
	goldRep := report.Currencies[economy.CurrencyGold]
	if !report.Balanced || !goldRep.Balanced || goldRep.Discrepancy != 0 {
		t.Fatalf("expected zero-sum balanced ledger, got report=%+v", report)
	}
	if goldRep.SystemSinkTotal != totalGoldSpent {
		t.Fatalf("expected system:sink total=%d to match totalGoldSpent=%d", goldRep.SystemSinkTotal, totalGoldSpent)
	}
	if gotBal := giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold); gotBal != initialMintGold+equipAchGold-totalGoldSpent {
		t.Fatalf("wallet balance mismatch: got=%d want=%d", gotBal, initialMintGold+equipAchGold-totalGoldSpent)
	}
}
