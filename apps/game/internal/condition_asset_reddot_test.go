package internal

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/table"
	"grain_game/proto/gen/ret"
)

func TestConditionEngineWithRealExcelTables(t *testing.T) {
	t.Cleanup(table.ResetForTest)
	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("table.Reload failed: %v", err)
	}

	p := newBoundTestPlayer(8301, "CondHero", 1, false)
	eng := NewDefaultConditionEngine()
	cctx := ConditionContext{Player: p, Clock: gameclock.Default()}

	// 1. Faction=1 (id=1), Gold>=100 (id=2, starter=200), Mount=1 (id=4, starter unlocked) all pass!
	for _, cid := range []int32{1, 2, 4} {
		if err := eng.EvalID(cctx, cid); err != nil {
			t.Fatalf("expected condition %d to pass, got %v", cid, err)
		}
	}

	// 2. Has 2 Wolf Pelts (id=3) & composite AND (id=100 = 2&3) fail with structured ErrConditionNotMet!
	if err := eng.EvalID(cctx, 3); !errors.Is(err, errcode.ErrConditionNotMet) {
		t.Fatalf("expected ErrConditionNotMet for condition 3, got %v", err)
	}
	if err := eng.EvalID(cctx, 100); !errors.Is(err, errcode.ErrConditionNotMet) {
		t.Fatalf("expected ErrConditionNotMet for AND condition 100, got %v", err)
	}

	// 3. Composite OR (id=101 = faction 1 OR first_kill) passes because faction==1!
	if err := eng.EvalID(cctx, 101); err != nil {
		t.Fatalf("expected OR condition 101 to pass, got %v", err)
	}

	// 4. Grant 2 Wolf Pelts -> id=3 and AND id=100 now pass!
	bagMod := giface.GetMust[iface.IBag](p)
	if err := bagMod.AddItem(iface.BagItem{TemplateID: iface.TplWolfPelt, Count: 2}); err != nil {
		t.Fatal(err)
	}
	if err := eng.EvalID(cctx, 100); err != nil {
		t.Fatalf("expected AND condition 100 to pass after adding pelts, got %v", err)
	}

	// 5. LogicDayGTE & TimeWindow programmatic nodes + unknown condition error
	loc, _ := time.LoadLocation(gameclock.DefaultTimezone)
	fixedNow := time.Date(2026, 12, 25, 12, 0, 0, 0, loc)
	cctx.Now = fixedNow
	if err := eng.EvalNode(cctx, ConditionNode{Type: table.CondTypeLogicDayGTE, Param1: 20261225}); err != nil {
		t.Fatalf("expected logic_day_gte pass, got %v", err)
	}
	if err := eng.EvalNode(cctx, ConditionNode{Type: table.CondTypeLogicDayGTE, Param1: 20261226}); !errors.Is(err, errcode.ErrConditionNotMet) {
		t.Fatalf("expected logic_day_gte fail, got %v", err)
	}
	if err := eng.EvalID(cctx, 99999); !errors.Is(err, errcode.ErrConditionUnknown) {
		t.Fatalf("expected ErrConditionUnknown for missing id, got %v", err)
	}
}

func TestAssetPipelineConsumePrecheckAndGrantOverflowFallbackAndIdempotency(t *testing.T) {
	t.Cleanup(table.ResetForTest)
	if err := table.Reload("../../../table"); err != nil {
		t.Fatalf("table.Reload failed: %v", err)
	}

	// 1. Atomic Consume precheck rejects partial affordability with ZERO mutations.
	p := newBoundTestPlayer(8302, "AssetHero", 1, false)
	walletMod := giface.GetMust[iface.IWallet](p)
	bagMod := giface.GetMust[iface.IBag](p)
	_ = bagMod.AddItem(iface.BagItem{TemplateID: iface.TplWolfPelt, Count: 3})

	// Lock the wolf pelt stack so precheck refuses to consume locked items.
	var peltUID = bagMod.ListBag(iface.BagMaterial)[0].UID
	if err := bagMod.SetLocked(peltUID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := ConsumeAssets(p, "tx-consume-locked", AssetBundle{
		Gold:  50,
		Items: []iface.BagItem{{TemplateID: iface.TplWolfPelt, Count: 2}},
	}, "craft"); !errors.Is(err, errcode.ErrAssetInsufficient) {
		t.Fatalf("expected ErrAssetInsufficient for locked item, got %v", err)
	}
	if walletMod.Balance(iface.CurrencyGold) != 200 || bagMod.CountByTemplate(iface.TplWolfPelt) != 3 {
		t.Fatalf("failed precheck mutated assets: gold=%d pelts=%d", walletMod.Balance(iface.CurrencyGold), bagMod.CountByTemplate(iface.TplWolfPelt))
	}

	// Unlock -> atomic consume deducts both gold and items cleanly.
	if err := bagMod.SetLocked(peltUID, false); err != nil {
		t.Fatal(err)
	}
	cres, err := ConsumeAssets(p, "tx-consume-ok", AssetBundle{
		Gold:  50,
		Items: []iface.BagItem{{TemplateID: iface.TplWolfPelt, Count: 2}},
	}, "craft")
	if err != nil || cres.GoldDebited != 50 || cres.ItemsRemoved != 2 {
		t.Fatalf("ConsumeAssets failed: res=%+v err=%v", cres, err)
	}
	if walletMod.Balance(iface.CurrencyGold) != 150 || bagMod.CountByTemplate(iface.TplWolfPelt) != 1 {
		t.Fatalf("unexpected post-consume balances: gold=%d pelts=%d", walletMod.Balance(iface.CurrencyGold), bagMod.CountByTemplate(iface.TplWolfPelt))
	}

	// 2. GrantAssets with DropTable ID #1 (150 gold + 2x HealthPotion) + idempotency.
	ctx := context.Background()
	gres, err := GrantAssets(ctx, p, "tx-drop-1", AssetBundle{DropIDs: []int32{1}}, AssetGrantOptions{Policy: OverflowDeny})
	if err != nil || gres.GoldCredited != 150 || len(gres.BagItems) != 1 || gres.Deduplicated {
		t.Fatalf("GrantAssets drop #1 failed: res=%+v err=%v", gres, err)
	}
	if walletMod.Balance(iface.CurrencyGold) != 300 || bagMod.CountByTemplate(iface.TplHealthPotion) != 2 {
		t.Fatalf("unexpected post-grant balances: gold=%d potions=%d", walletMod.Balance(iface.CurrencyGold), bagMod.CountByTemplate(iface.TplHealthPotion))
	}
	// Duplicate txID is idempotently skipped!
	gresDup, err := GrantAssets(ctx, p, "tx-drop-1", AssetBundle{DropIDs: []int32{1}}, AssetGrantOptions{Policy: OverflowDeny})
	if err != nil || !gresDup.Deduplicated || walletMod.Balance(iface.CurrencyGold) != 300 {
		t.Fatalf("expected deduplicated grant on replay: res=%+v gold=%d err=%v", gresDup, walletMod.Balance(iface.CurrencyGold), err)
	}

	// 3. Tight bag capacity (2 slots): OverflowDeny fails with 0 mutations; OverflowFallbackMail delivers overflow via MailTable #2!
	pTight := newCustomBagTestPlayer(8303, 2, nil)
	mailStore := NewMemoryMailStore()
	mailSvc := NewMailService(mailStore, MailServiceOptions{})

	// Non-stackable swords x3 into 2-slot bag: OverflowDeny refuses before crediting gold.
	_, err = GrantAssets(ctx, pTight, "tx-deny", AssetBundle{
		Gold: 500,
		Items: []iface.BagItem{
			{TemplateID: iface.TplIronSword, Count: 1},
			{TemplateID: iface.TplIronSword, Count: 1},
			{TemplateID: iface.TplIronSword, Count: 1},
		},
	}, AssetGrantOptions{Policy: OverflowDeny})
	if !errors.Is(err, errcode.ErrAssetBagFullOverflowDeny) {
		t.Fatalf("expected ErrAssetBagFullOverflowDeny, got %v", err)
	}
	if giface.GetMust[iface.IWallet](pTight).Balance(iface.CurrencyGold) != 0 || giface.GetMust[iface.IBag](pTight).BagCount(iface.BagMain) != 0 {
		t.Fatal("OverflowDeny must leave wallet and bag completely untouched")
	}

	// Same bundle with OverflowFallbackMail: 2 swords enter bag, 1 overflows to system mail (template #2), 500 gold credited!
	fbRes, err := GrantAssets(ctx, pTight, "tx-fallback", AssetBundle{
		Gold: 500,
		Items: []iface.BagItem{
			{TemplateID: iface.TplIronSword, Count: 1},
			{TemplateID: iface.TplIronSword, Count: 1},
			{TemplateID: iface.TplIronSword, Count: 1},
		},
	}, AssetGrantOptions{Policy: OverflowFallbackMail, Mail: mailSvc})
	if err != nil || len(fbRes.BagItems) != 2 || len(fbRes.OverflowItems) != 1 || fbRes.OverflowMailID == 0 || fbRes.GoldCredited != 500 {
		t.Fatalf("unexpected OverflowFallbackMail result: %+v err=%v", fbRes, err)
	}
	mailRec, err := mailStore.GetMail(ctx, 8303, fbRes.OverflowMailID)
	if err != nil || mailRec.Title != "Bag Full Overflow Delivery" || len(mailRec.Items) != 1 || mailRec.Items[0].TemplateID != iface.TplIronSword {
		t.Fatalf("unexpected overflow mail record: %+v err=%v", mailRec, err)
	}
}

func TestRedDotModuleCoalescedPushAndRPCAutoBinding(t *testing.T) {
	p := newBoundTestPlayer(8304, "RedDotHero", 1, false)
	var pushed []*ret.RedDotNotify
	p.onPushRedDot = func(n *ret.RedDotNotify) {
		pushed = append(pushed, n)
	}
	p.sessionConnGen = 1
	p.sessionLeaseUntil = time.Now().Add(time.Minute)

	rd := giface.GetMust[iface.IRedDot](p)
	// Clear initial starter bag/equip noise so we assert deterministic deltas.
	rd.FlushDirty()

	// 1. Accept & complete quest via EventMonsterKilled -> RED_DOT_QUEST_CLAIMABLE + RED_DOT_ACHIEVEMENT + RED_DOT_BAG_NEW all coalesce!
	questMod := giface.GetMust[iface.IQuest](p)
	if _, err := questMod.Accept("q_frontier_hunt"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	giface.Emit(p, iface.EventMonsterKilled{KillEventID: "rd-k1", TargetID: 1, NPCTemplate: 1, DropTemplate: iface.TplWolfPelt, At: now})
	giface.Emit(p, iface.EventMonsterKilled{KillEventID: "rd-k2", TargetID: 2, NPCTemplate: 1, DropTemplate: iface.TplWolfPelt, At: now})

	p.FlushRedDots()
	if len(pushed) != 1 {
		t.Fatalf("expected 1 coalesced RedDotNotify push, got %d", len(pushed))
	}
	dotMap := make(map[ret.RedDotType]int32, len(pushed[0].Dots))
	for _, d := range pushed[0].Dots {
		dotMap[d.Type] = d.Count
	}
	if dotMap[ret.RedDotType_RED_DOT_QUEST_CLAIMABLE] != 1 || dotMap[ret.RedDotType_RED_DOT_ACHIEVEMENT] < 1 {
		t.Fatalf("expected claimable quest & achievement badges in push, got %+v", dotMap)
	}

	// Second flush with no new changes emits nothing.
	p.FlushRedDots()
	if len(pushed) != 1 {
		t.Fatalf("expected no duplicate push when clean, got %d", len(pushed))
	}

	// 2. Claim quest -> RED_DOT_QUEST_CLAIMABLE drops back to 0 in delta push.
	if _, err := questMod.ClaimReward("q_frontier_hunt"); err != nil {
		t.Fatal(err)
	}
	p.FlushRedDots()
	if len(pushed) != 2 {
		t.Fatalf("expected second delta push after quest claim, got %d", len(pushed))
	}
	foundZero := false
	for _, d := range pushed[1].Dots {
		if d.Type == ret.RedDotType_RED_DOT_QUEST_CLAIMABLE && d.Count == 0 {
			foundZero = true
		}
	}
	if !foundZero {
		t.Fatalf("expected RED_DOT_QUEST_CLAIMABLE=0 in delta push, got %+v", pushed[1].Dots)
	}

	// 3. GetRedDots RPC (11500) is auto-bound via rpcx.BindAuto!
	rep := p.DispatchClientRPC(context.Background(), &iface.ClientCall{}, &ret.ReqPack{
		Sn:    1,
		RpcId: int32(ret.Rpc_GetRedDots),
	})
	if rep.Code != 0 {
		t.Fatalf("GetRedDots RPC failed: %+v", rep)
	}
	var out ret.GetRedDots_Reply
	if err := proto.Unmarshal(rep.Data, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Dots) == 0 {
		t.Fatal("expected non-empty GetRedDots snapshot")
	}
}

func TestRPCXDispatcherMapsBizErrorToReplyPack(t *testing.T) {
	d := rpcx.NewDispatcher[struct{}]()
	rpcx.Handle(d, ret.Rpc_GetRedDots, func(_ context.Context, _ struct{}, _ *ret.GetRedDots_Request) (*ret.GetRedDots_Reply, error) {
		return nil, errcode.ErrConditionNotMet.WithParams("faction", "1")
	})
	rep := d.Dispatch(context.Background(), struct{}{}, &ret.ReqPack{Sn: 9, RpcId: int32(ret.Rpc_GetRedDots)})
	if rep.Code != errcode.CodeConditionNotMet || rep.Msg != "condition not met" || !slices.Equal(rep.ErrParams, []string{"faction", "1"}) {
		t.Fatalf("unexpected ReplyPack for BizError: %+v", rep)
	}
}
