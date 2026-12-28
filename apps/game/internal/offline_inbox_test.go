package internal

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenxyzl/grain"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/testkit"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestOfflineInboxDeferredGrantGoldRevokeBagFullFallbackAndCrashReplay(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	charStore := NewMemoryCharacterStore()
	mailStore := NewMemoryMailStore()
	mailSvc := NewMailService(mailStore, MailServiceOptions{Now: func() time.Time { return now }})
	inboxStore := NewMemoryOfflineInboxStore()
	inboxSvc, err := NewOfflineInboxService(inboxStore, OfflineInboxOptions{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := NewOfflineInboxService(nil, OfflineInboxOptions{}); !errors.Is(err, ErrOfflineInboxUnavailable) {
		t.Fatalf("expected ErrOfflineInboxUnavailable for nil store, got %v", err)
	}

	ch, err := charStore.Create(ctx, 5001, "s1", "OfflineHero", "req-offline-hero")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(ch.GetId())

	// 1. Enqueue item grant + positive gold + idempotent duplicate while player is offline.
	op1, created, err := inboxSvc.Enqueue(ctx, &OfflineOpRecord{
		CharID:         int64(charID),
		OpType:         OfflineOpGrantItem,
		IdempotencyKey: "off-grant-sword-1",
		TemplateID:     iface.TplFrontierGreatsword,
		Count:          1,
		Reason:         "season reward",
	})
	if err != nil || !created || op1.ID == 0 {
		t.Fatalf("enqueue grant failed: op=%+v created=%v err=%v", op1, created, err)
	}
	op1Dup, createdDup, err := inboxSvc.Enqueue(ctx, &OfflineOpRecord{
		CharID:         int64(charID),
		OpType:         OfflineOpGrantItem,
		IdempotencyKey: "off-grant-sword-1",
		TemplateID:     iface.TplFrontierGreatsword,
		Count:          1,
	})
	if err != nil || createdDup || op1Dup.ID != op1.ID {
		t.Fatalf("expected idempotent enqueue deduplication, got op=%+v created=%v err=%v", op1Dup, createdDup, err)
	}
	op2, created, err := inboxSvc.Enqueue(ctx, &OfflineOpRecord{
		CharID:         int64(charID),
		OpType:         OfflineOpAdjustGold,
		IdempotencyKey: "off-gold-1",
		Delta:          500,
	})
	if err != nil || !created {
		t.Fatalf("enqueue gold failed: op=%+v err=%v", op2, err)
	}
	// Invalid debit exceeding balance should mark failed rather than looping forever on login.
	opBadDebit, _, err := inboxSvc.Enqueue(ctx, &OfflineOpRecord{
		CharID:         int64(charID),
		OpType:         OfflineOpAdjustGold,
		IdempotencyKey: "off-gold-overdraft",
		Delta:          -999999,
	})
	if err != nil {
		t.Fatal(err)
	}

	if pending, _ := inboxSvc.CountPending(ctx, charID); pending != 3 {
		t.Fatalf("expected 3 pending offline ops, got %d", pending)
	}

	// 2. Player logs in -> ConsumeForPlayer drains all ops and persists Character.
	p := NewPlayer()
	cache := NewCharacterCache(charStore, 5001, charID)
	if _, err := cache.Load(ctx); err != nil {
		t.Fatal(err)
	}
	p.BindCharacter(cache)
	if err := p.Save(ctx, iface.SaveDirty); err != nil {
		t.Fatal(err)
	}

	rep, err := inboxSvc.ConsumeForPlayer(ctx, p, mailSvc)
	if err != nil {
		t.Fatalf("ConsumeForPlayer failed: %v", err)
	}
	if rep.Applied != 2 || rep.Failed != 1 || rep.FallbackMail != 0 {
		t.Fatalf("unexpected consume report: %+v", rep)
	}
	if pending, _ := inboxSvc.CountPending(ctx, charID); pending != 0 {
		t.Fatalf("expected 0 pending after drain, got %d", pending)
	}
	if got := inboxStore.Get(opBadDebit.ID).Status; got != OfflineStatusFailed {
		t.Fatalf("expected overdraft debit status=failed, got %s", got)
	}

	// Verify persisted Character has starter gold (200) + 500 = 700 and exactly 1 Frontier Greatsword.
	bagMod := giface.GetMust[iface.IBag](p)
	walletMod := giface.GetMust[iface.IWallet](p)
	if walletMod.Balance(iface.CurrencyGold) != 700 {
		t.Fatalf("expected gold=700, got %d", walletMod.Balance(iface.CurrencyGold))
	}
	if bagMod.CountByTemplate(iface.TplFrontierGreatsword) != 1 {
		t.Fatalf("expected 1 Frontier Greatsword, got %d", bagMod.CountByTemplate(iface.TplFrontierGreatsword))
	}

	// 3. Crash-recovery replay: simulate crash AFTER p.Save(SaveDirty) and BEFORE MarkConsumed
	// by resetting op1 & op2 back to pending in store, reloading a fresh Player, and draining again!
	inboxStore.mu.Lock()
	inboxStore.ops[op1.ID].Status = OfflineStatusPending
	inboxStore.ops[op2.ID].Status = OfflineStatusPending
	inboxStore.mu.Unlock()

	pReload := NewPlayer()
	cacheReload := NewCharacterCache(charStore, 5001, charID)
	if _, err := cacheReload.Load(ctx); err != nil {
		t.Fatal(err)
	}
	pReload.BindCharacter(cacheReload)
	repReplay, err := inboxSvc.ConsumeForPlayer(ctx, pReload, mailSvc)
	if err != nil || repReplay.Applied != 2 {
		t.Fatalf("crash-replay drain failed: rep=%+v err=%v", repReplay, err)
	}
	if giface.GetMust[iface.IWallet](pReload).Balance(iface.CurrencyGold) != 700 {
		t.Fatalf("crash-replay double-credited gold: %d", giface.GetMust[iface.IWallet](pReload).Balance(iface.CurrencyGold))
	}
	if giface.GetMust[iface.IBag](pReload).CountByTemplate(iface.TplFrontierGreatsword) != 1 {
		t.Fatalf("crash-replay double-granted sword: %d", giface.GetMust[iface.IBag](pReload).CountByTemplate(iface.TplFrontierGreatsword))
	}

	// 4. Bag-full fallback to system mail on login consumption!
	pSmall := newCustomBagTestPlayer(charID, 1, map[uint64]iface.ItemTemplate{
		iface.TplIronSword: {TemplateID: iface.TplIronSword, Name: "Iron Sword", BagType: iface.BagMain, Slot: iface.SlotWeapon, MaxStack: 1},
	})
	_ = giface.GetMust[iface.IBag](pSmall).AddItem(iface.BagItem{UID: 90001, TemplateID: iface.TplIronSword, Count: 1})
	opFallback, _, err := inboxSvc.Enqueue(ctx, &OfflineOpRecord{
		CharID:         int64(charID),
		OpType:         OfflineOpGrantItem,
		IdempotencyKey: "off-bagfull-1",
		TemplateID:     iface.TplIronSword,
		Count:          1,
		Reason:         "overflow gift",
	})
	if err != nil {
		t.Fatal(err)
	}
	repFB, err := inboxSvc.ConsumeForPlayer(ctx, pSmall, mailSvc)
	if err != nil || repFB.FallbackMail != 1 {
		t.Fatalf("expected 1 bag-full mail fallback, got rep=%+v err=%v", repFB, err)
	}
	if st := inboxStore.Get(opFallback.ID).Status; st != OfflineStatusFallbackMail {
		t.Fatalf("expected fallback_mail status, got %s", st)
	}
	hdrs, err := mailSvc.ListHeaders(ctx, uint64(charID), 0, 10, now, "s1")
	if err != nil || hdrs.Total != 1 || hdrs.UnclaimedCount != 1 {
		t.Fatalf("expected fallback mail delivered to mailbox, got %+v err=%v", hdrs, err)
	}
}

type combatProbeActor struct {
	grain.BaseActor
	upserts *atomic.Int32
}

func (a *combatProbeActor) Receive(_ grain.Context) {
	if a.upserts != nil {
		a.upserts.Add(1)
	}
}

func TestAdminOfflineZeroActivationAndEphemeralAdminReclaim(t *testing.T) {
	ctx := context.Background()
	charStore := NewMemoryCharacterStore()
	mailStore := NewMemoryMailStore()
	mailSvc := NewMailService(mailStore, MailServiceOptions{})
	inboxStore := NewMemoryOfflineInboxStore()
	inboxSvc, err := NewOfflineInboxService(inboxStore, OfflineInboxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	hub := NewGameplayHub(mailSvc)
	svc := &Services{
		charStore:    charStore,
		gameplay:     hub,
		offlineInbox: inboxSvc,
	}

	var playerStarts atomic.Int32
	var playerStops atomic.Int32
	var combatUpserts atomic.Int32

	sys := testkit.StartGrainSystem(t, "",
		grain.WithKind(common.PlayerKind, func() grain.Actor {
			playerStarts.Add(1)
			actor := svc.NewPlayer()
			p := actor.(*Player)
			p.ephemeralIdleTTL = 1200 * time.Millisecond
			origStop := p.onIdleStop
			p.onIdleStop = func() {
				playerStops.Add(1)
				if origStop != nil {
					origStop()
					return
				}
				if s := p.System(); s != nil && p.Self() != nil {
					s.Poison(p.Self())
				}
			}
			return actor
		}),
		grain.WithKind(common.AdminKind, svc.NewAdminActor),
		grain.WithKind(common.CombatKind, func() grain.Actor {
			return &combatProbeActor{upserts: &combatUpserts}
		}),
	)
	svc.AttachSystem(sys)

	ch, err := charStore.Create(ctx, 6001, "s1", "SleepyHero", "req-sleepy-1")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(ch.GetId())

	adminRef, err := sys.ClusterRef(common.AdminKind, common.AdminSingletonName)
	if err != nil {
		t.Fatal(err)
	}
	call := func(action, reqID string, body any) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		askCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rep, err := grain.Ask[*pbi.AdminReply](askCtx, adminRef, &pbi.AdminCommand{
			Action: action, Operator: "gm_bob", RequestId: reqID, Payload: raw,
		})
		if err != nil {
			t.Fatalf("action %s ask failed: %v", action, err)
		}
		if rep.Code != 0 {
			t.Fatalf("action %s failed: code=%d msg=%s", action, rep.Code, rep.Msg)
		}
		var out map[string]any
		_ = json.Unmarshal(rep.Payload, &out)
		return out
	}

	// 1. Offline get_character, grant_item (normal -> offline_inbox), grant_item (viaMail -> mail),
	//    and adjust_gold (+400 -> offline_inbox) MUST NOT activate PlayerActor!
	det := call(AdminActionGetCharacter, "", map[string]any{"characterId": int64(charID)})
	if det["online"] != false || det["name"] != "SleepyHero" {
		t.Fatalf("unexpected offline get_character: %+v", det)
	}
	g1 := call(AdminActionGrantItem, "off-gm-item-1", map[string]any{
		"characterId": int64(charID), "templateId": iface.TplHealthPotion, "count": 4, "reason": "offline gift",
	})
	if g1["delivered"] != AdminDeliveryOfflineInbox {
		t.Fatalf("expected offline_inbox delivery, got %+v", g1)
	}
	g2 := call(AdminActionGrantItem, "off-gm-mail-1", map[string]any{
		"characterId": int64(charID), "templateId": iface.TplFrontierGreatsword, "count": 1, "viaMail": true,
	})
	if g2["delivered"] != AdminDeliveryMail {
		t.Fatalf("expected mail delivery for viaMail=true, got %+v", g2)
	}
	goldAdd := call(AdminActionAdjustGold, "off-gm-gold-1", map[string]any{
		"characterId": int64(charID), "delta": 400, "reason": "compensation",
	})
	if goldAdd["delivered"] != AdminDeliveryOfflineInbox {
		t.Fatalf("expected offline_inbox delivery for offline positive gold, got %+v", goldAdd)
	}
	det2 := call(AdminActionGetCharacter, "", map[string]any{"characterId": int64(charID)})
	if det2["pendingOfflineOps"].(float64) != 2 || det2["mailUnclaimed"].(float64) != 1 {
		t.Fatalf("expected 2 pending offline ops and 1 unclaimed mail, got %+v", det2)
	}
	if playerStarts.Load() != 0 {
		t.Fatalf("offline GM read/grants must NOT activate PlayerActor, got starts=%d", playerStarts.Load())
	}

	// 2. Player logs in via PlayerPrepare -> PlayerActor activates ONCE and drains offline_inbox!
	pRef, err := sys.ClusterRef(common.PlayerKind, FormalActorName(charID))
	if err != nil {
		t.Fatal(err)
	}
	prepCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	snap, err := grain.Ask[*pbi.AttrSnapshot](prepCtx, pRef, &pbi.PlayerPrepare{
		AccountId:      6001,
		CharacterId:    int64(charID),
		ServerId:       "s1",
		ConnGen:        1,
		LeaseUntilUnix: time.Now().Add(time.Minute).Unix(),
	})
	if err != nil || snap == nil {
		t.Fatalf("PlayerPrepare failed: snap=%+v err=%v", snap, err)
	}
	if playerStarts.Load() != 1 {
		t.Fatalf("expected exactly 1 PlayerActor start on login, got %d", playerStarts.Load())
	}
	if pending, _ := inboxSvc.CountPending(ctx, charID); pending != 0 {
		t.Fatalf("expected offline_inbox drained on login, pending=%d", pending)
	}
	persisted, err := charStore.FindByID(ctx, charID)
	if err != nil || persisted.GetWallet() == nil || persisted.GetWallet().GetGold() != 600 {
		t.Fatalf("expected starter 200 + offline 400 = 600 gold persisted after login, got %+v err=%v", persisted, err)
	}

	// 3. Player logs out cleanly -> PlayerActor stops and Services marks character offline.
	flushCtx, cancelFlush := context.WithTimeout(ctx, 5*time.Second)
	defer cancelFlush()
	if _, err := grain.Ask[*pbi.PlayerFlushReply](flushCtx, pRef, &pbi.PlayerFlush{
		CharacterId: int64(charID),
		Reason:      FlushReasonLeaveWorld,
	}); err != nil {
		t.Fatalf("PlayerFlush failed: %v", err)
	}
	if svc.IsCharOnline(charID) {
		t.Fatal("expected Services.IsCharOnline=false after leave_world")
	}

	// Wait briefly for actor stop after leave_world.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && playerStops.Load() < 1 {
		time.Sleep(10 * time.Millisecond)
	}
	combatBeforeAdmin := combatUpserts.Load()

	// 4. Forced offline debit (delta < 0) wakes PlayerActor in lightweight loadModeAdmin:
	//    persists immediately, MUST NOT touch CombatActor, and immediately reclaims PlayerActor!
	deduct := call(AdminActionAdjustGold, "off-gm-debit-1", map[string]any{
		"characterId": int64(charID), "delta": -150, "reason": "chargeback",
	})
	if deduct["balance"].(float64) != 450 {
		t.Fatalf("expected balance=450 after forced debit, got %+v", deduct)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && playerStops.Load() < 2 {
		time.Sleep(25 * time.Millisecond)
	}
	if playerStops.Load() < 2 {
		t.Fatalf("expected ephemeral offline admin PlayerActor to reclaim within ephemeralIdleTTL, stops=%d", playerStops.Load())
	}
	time.Sleep(30 * time.Millisecond)
	if combatUpserts.Load() != combatBeforeAdmin {
		t.Fatalf("ephemeral admin load must NOT register into CombatActor: before=%d after=%d", combatBeforeAdmin, combatUpserts.Load())
	}
}

type failOnceMailStore struct {
	*MemoryMailStore
	failClaim atomic.Bool
}

func (f *failOnceMailStore) ClaimAttachments(ctx context.Context, toUID, mailID uint64, now time.Time) (*MailRecord, error) {
	if f.failClaim.Swap(false) {
		return nil, errors.New("simulated crash before mail claim finalization")
	}
	return f.MemoryMailStore.ClaimAttachments(ctx, toUID, mailID, now)
}

func TestMailCreatedAtFilterOfflineZeroBadgeReadAndTwoPhaseClaimCrashRecovery(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)

	baseStore := NewMemoryMailStore()
	mailStore := &failOnceMailStore{MemoryMailStore: baseStore}
	onlineMap := map[uint64]bool{}
	var pushes []*ret.NewMailNotify

	mailSvc := NewMailService(mailStore, MailServiceOptions{
		Now:               func() time.Time { return now },
		IsRecipientOnline: func(toUID uint64) bool { return onlineMap[toUID] },
		OnNewMail:         func(_ uint64, n *ret.NewMailNotify) { pushes = append(pushes, n) },
	})

	const uid uint64 = 8801

	// 1. Sending system mails to an OFFLINE recipient triggers ZERO CountBadges DB reads and ZERO pushes!
	for i := range 5 {
		if _, err := mailSvc.SendSystemMail(ctx, &MailRecord{
			ToUID:   uid,
			Title:   "Offline Gift",
			Content: "Waiting for login",
			Gold:    int64(10 + i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if baseStore.badgeQueryCount.Load() != 0 || len(pushes) != 0 {
		t.Fatalf("expected 0 badge queries and 0 pushes for offline recipient, got queries=%d pushes=%d",
			baseStore.badgeQueryCount.Load(), len(pushes))
	}

	// Mark recipient ONLINE -> next mail triggers 1 lightweight CountBadges query and 1 push!
	onlineMap[uid] = true
	if _, err := mailSvc.SendSystemMail(ctx, &MailRecord{
		ToUID:   uid,
		Title:   "Online Gift",
		Content: "Instant push",
		Gold:    50,
	}); err != nil {
		t.Fatal(err)
	}
	if baseStore.badgeQueryCount.Load() != 1 || len(pushes) != 1 || pushes[0].UnreadCount != 6 {
		t.Fatalf("expected 1 badge query and 1 push (unread=6) for online recipient, got queries=%d pushes=%+v",
			baseStore.badgeQueryCount.Load(), pushes)
	}

	// 2. Global mail creation-time filter via PlayerActor ListMailHeaders RPC (using Character.createdAt)!
	oldCutoff := now.Add(-2 * time.Hour)
	if _, err := mailSvc.PublishGlobalMail(ctx, &GlobalMailRecord{
		Title:          "Veterans Only",
		Content:        "Created before cutoff",
		MaxAccountTime: &oldCutoff,
		Gold:           999,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mailSvc.PublishGlobalMail(ctx, &GlobalMailRecord{
		Title:    "All Heroes",
		Content:  "Eligible for new characters",
		ServerID: "s1",
		Gold:     100,
	}); err != nil {
		t.Fatal(err)
	}

	charStore := NewMemoryCharacterStore()
	ch, err := charStore.Create(ctx, 8801, "s1", "NewHero", "req-new-hero")
	if err != nil {
		t.Fatal(err)
	}
	// Pin createdAt to `now` (newer than oldCutoff).
	charID := identity.CharacterID(ch.GetId())
	charStore.mu.Lock()
	charStore.byID[charID].SetCreatedAt(now.Unix())
	charStore.mu.Unlock()

	p := NewPlayer()
	mailSvc.RegisterPlayerRPCs(p)
	cache := NewCharacterCache(charStore, 8801, charID)
	if _, err := cache.Load(ctx); err != nil {
		t.Fatal(err)
	}
	p.BindCharacter(cache)

	queriesBeforeList := baseStore.badgeQueryCount.Load()
	reqBytes, _ := proto.Marshal(&ret.ListMailHeaders_Request{Offset: 0, Limit: 20})
	listRep := p.DispatchClientRPC(ctx, &iface.ClientCall{ServerID: "s1"}, &ret.ReqPack{
		Sn: 1, RpcId: int32(ret.Rpc_ListMailHeaders), Data: reqBytes,
	})
	if listRep.Code != 0 {
		t.Fatalf("ListMailHeaders RPC failed: %+v", listRep)
	}
	var hdrs ret.ListMailHeaders_Reply
	if err := proto.Unmarshal(listRep.Data, &hdrs); err != nil {
		t.Fatal(err)
	}
	if hdrs.Total != 1 || hdrs.Headers[0].Title != "All Heroes" {
		t.Fatalf("expected only 'All Heroes' after createdAt filter, got %+v", &hdrs)
	}
	// ListHeaders sync must NOT trigger redundant CountBadges queries!
	if baseStore.badgeQueryCount.Load() != queriesBeforeList {
		t.Fatalf("ListHeaders global sync caused redundant badge queries: before=%d after=%d",
			queriesBeforeList, baseStore.badgeQueryCount.Load())
	}

	// 3. Two-phase ClaimMail crash-recovery:
	//    (a) If savePlayer fails, mail stays unclaimed (zero reward loss).
	//    (b) If savePlayer succeeds and process crashes BEFORE MailStore.ClaimAttachments,
	//        replaying ClaimMail after reload finalizes claimed=true with ZERO duplicate items/gold
	//        even if the player's bag is now full!
	itemMail, err := mailSvc.SendSystemMail(ctx, &MailRecord{
		ToUID:   uint64(charID),
		Title:   "Crash Safety Mail",
		Content: "Must not lose or duplicate",
		Gold:    250,
		Gems:    30,
		Items:   []MailAttachmentItem{{TemplateID: iface.TplFrontierGreatsword, Count: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// (a) Simulated savePlayer failure leaves mail unclaimed.
	if _, err := mailSvc.ClaimMail(ctx, uint64(charID), itemMail.ID,
		giface.GetMust[iface.IBag](p), giface.GetMust[iface.IWallet](p),
		func(context.Context) error { return errors.New("mongo save failed") },
	); err == nil {
		t.Fatal("expected ClaimMail error when savePlayer fails")
	}
	if mCheck, _ := baseStore.GetMail(ctx, uint64(charID), itemMail.ID); mCheck.Claimed {
		t.Fatal("mail must remain unclaimed when Character save fails")
	}

	// Reload clean player so failed in-memory dirty state is discarded cleanly.
	pClean := NewPlayer()
	cacheClean := NewCharacterCache(charStore, 8801, charID)
	if _, err := cacheClean.Load(ctx); err != nil {
		t.Fatal(err)
	}
	pClean.BindCharacter(cacheClean)
	if err := pClean.Save(ctx, iface.SaveDirty); err != nil {
		t.Fatal(err)
	}
	goldBefore := giface.GetMust[iface.IWallet](pClean).Balance(iface.CurrencyGold)

	// (b) Save succeeds, then MailStore.ClaimAttachments fails (simulated crash between Phase 1 and Phase 2).
	mailStore.failClaim.Store(true)
	if _, err := mailSvc.ClaimMail(ctx, uint64(charID), itemMail.ID,
		giface.GetMust[iface.IBag](pClean), giface.GetMust[iface.IWallet](pClean),
		func(c context.Context) error { return pClean.Save(c, iface.SaveDirty) },
	); err == nil {
		t.Fatal("expected simulated crash error on Phase 2 ClaimAttachments")
	}
	if mCheck, _ := baseStore.GetMail(ctx, uint64(charID), itemMail.ID); mCheck.Claimed {
		t.Fatal("mail should still be unclaimed after simulated Phase 2 crash")
	}

	// Reload fresh PlayerActor from store (simulating server restart) and replay ClaimMail!
	pRestart := NewPlayer()
	cacheRestart := NewCharacterCache(charStore, 8801, charID)
	if _, err := cacheRestart.Load(ctx); err != nil {
		t.Fatal(err)
	}
	pRestart.BindCharacter(cacheRestart)
	repClaim, err := mailSvc.ClaimMail(ctx, uint64(charID), itemMail.ID,
		giface.GetMust[iface.IBag](pRestart), giface.GetMust[iface.IWallet](pRestart),
		func(c context.Context) error { return pRestart.Save(c, iface.SaveDirty) },
	)
	if err != nil || repClaim.MailId != itemMail.ID {
		t.Fatalf("crash-recovery ClaimMail replay failed: rep=%+v err=%v", repClaim, err)
	}
	if mCheck, _ := baseStore.GetMail(ctx, uint64(charID), itemMail.ID); !mCheck.Claimed {
		t.Fatal("mail must be marked claimed after replay")
	}
	if gotGold := giface.GetMust[iface.IWallet](pRestart).Balance(iface.CurrencyGold); gotGold != goldBefore+250 {
		t.Fatalf("crash-recovery duplicated gold: before=%d after=%d", goldBefore, gotGold)
	}
	if gotGems := giface.GetMust[iface.IWallet](pRestart).Balance(iface.CurrencyGems); gotGems != 30 {
		t.Fatalf("crash-recovery duplicated gems: %d", gotGems)
	}
	if gotSwords := giface.GetMust[iface.IBag](pRestart).CountByTemplate(iface.TplFrontierGreatsword); gotSwords != 1 {
		t.Fatalf("crash-recovery duplicated sword: %d", gotSwords)
	}
}

// TestAdminHandlerOfflineZeroActivationUnit verifies offline-first GM routing without requiring etcd:
// offline get_character, grant_item (normal & viaMail), and positive adjust_gold MUST NOT invoke
// execPlayerOp, whereas offline negative adjust_gold, revoke_item, and delete_character still route
// through PlayerActor to preserve single-writer balance/state validation.
func TestAdminHandlerOfflineZeroActivationUnit(t *testing.T) {
	ctx := context.Background()
	charStore := NewMemoryCharacterStore()
	mailStore := NewMemoryMailStore()
	mailSvc := NewMailService(mailStore, MailServiceOptions{})
	inboxStore := NewMemoryOfflineInboxStore()
	inboxSvc, err := NewOfflineInboxService(inboxStore, OfflineInboxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	online := NewOnlineSessionManager(OnlineOptions{})

	ch, err := charStore.Create(ctx, 9001, "s1", "OfflineUnitHero", "req-unit-off")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(ch.GetId())

	var routed []string
	h := NewAdminHandler(charStore, online, NewGameplayHub(mailSvc), inboxSvc)
	h.execPlayerOp = func(_ context.Context, target identity.CharacterID, op *pbi.PlayerAdminOp) *pbi.AdminReply {
		routed = append(routed, op.Action)
		return okReply(map[string]any{"characterId": int64(target), "accountId": int64(9001), "routed": true})
	}

	call := func(action, reqID string, body any) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		rep := h.Handle(ctx, &pbi.AdminCommand{Action: action, Operator: "gm_unit", RequestId: reqID, Payload: raw})
		if rep.Code != 0 {
			t.Fatalf("action %s failed: %+v", action, rep)
		}
		var out map[string]any
		_ = json.Unmarshal(rep.Payload, &out)
		return out
	}

	// 1. Offline read-only get_character -> zero PlayerActor routing.
	det := call(AdminActionGetCharacter, "", map[string]any{"characterId": int64(charID)})
	if det["online"] != false || det["name"] != "OfflineUnitHero" {
		t.Fatalf("unexpected offline get_character: %+v", det)
	}

	// 2. Offline grant_item (default) -> offline_inbox, zero PlayerActor routing.
	g1 := call(AdminActionGrantItem, "unit-grant-1", map[string]any{
		"characterId": int64(charID), "templateId": iface.TplHealthPotion, "count": 2,
	})
	if g1["delivered"] != AdminDeliveryOfflineInbox {
		t.Fatalf("expected offline_inbox delivery, got %+v", g1)
	}

	// 3. Offline grant_item (viaMail=true) -> mail, zero PlayerActor routing.
	g2 := call(AdminActionGrantItem, "unit-grant-mail-1", map[string]any{
		"characterId": int64(charID), "templateId": iface.TplIronSword, "count": 1, "viaMail": true,
	})
	if g2["delivered"] != AdminDeliveryMail {
		t.Fatalf("expected mail delivery, got %+v", g2)
	}

	// 4. Offline positive adjust_gold -> offline_inbox, zero PlayerActor routing.
	goldPos := call(AdminActionAdjustGold, "unit-gold-pos", map[string]any{
		"characterId": int64(charID), "delta": 300,
	})
	if goldPos["delivered"] != AdminDeliveryOfflineInbox {
		t.Fatalf("expected offline_inbox delivery for positive offline gold, got %+v", goldPos)
	}
	if len(routed) != 0 {
		t.Fatalf("offline read/grants/positive-gold must not wake PlayerActor, routed=%v", routed)
	}

	// 5. Offline get_character reflects pending offline ops and unclaimed mail.
	det2 := call(AdminActionGetCharacter, "", map[string]any{"characterId": int64(charID)})
	if det2["pendingOfflineOps"].(float64) != 2 || det2["mailUnclaimed"].(float64) != 1 {
		t.Fatalf("expected 2 pending offline ops and 1 unclaimed mail, got %+v", det2)
	}

	// 6. Offline punitive/maintenance ops (negative gold, revoke_item, delete_character) still route to PlayerActor.
	call(AdminActionAdjustGold, "unit-gold-neg", map[string]any{"characterId": int64(charID), "delta": -50})
	call(AdminActionRevokeItem, "", map[string]any{"characterId": int64(charID), "templateId": iface.TplHealthPotion, "count": 1})
	call(AdminActionDeleteCharacter, "", map[string]any{"characterId": int64(charID)})
	if len(routed) != 3 {
		t.Fatalf("expected 3 routed single-writer ops (debit/revoke/delete), got %v", routed)
	}
}

// TestEphemeralAdminPreStopSkipsRedundantFullSave verifies that an ephemeral admin-loaded
// offline PlayerActor skips redundant ReplaceOne in PreStop when already cleanly saved,
// but still runs SaveAll if dirty changes remain unsaved.
func TestEphemeralAdminPreStopSkipsRedundantFullSave(t *testing.T) {
	p := newBoundTestPlayer(9991, "CleanAdminHero", 1, true)
	p.ephemeralAdmin = true

	var flushCalls int
	p.onFlush = func(mode iface.SaveMode) error {
		flushCalls++
		return nil
	}

	// Clean document -> PreStop skips redundant SaveAll.
	p.PreStop()
	if flushCalls != 0 {
		t.Fatalf("expected 0 SaveAll calls for clean ephemeral admin actor, got %d", flushCalls)
	}

	// Dirty document -> PreStop still performs SaveAll safety net.
	_, _ = giface.GetMust[iface.IWallet](p).Credit("dirty-tx", iface.CurrencyGold, 10)
	p.PreStop()
	if flushCalls != 1 {
		t.Fatalf("expected 1 SaveAll safety-net call for dirty ephemeral admin actor, got %d", flushCalls)
	}
}

func TestMongoOfflineInboxStoreIntegration(t *testing.T) {
	uri := os.Getenv("GRAIN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("set GRAIN_TEST_MONGO_URI for isolated MongoDB offline_inbox store test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())
	db := client.Database("gt_off_" + primitive.NewObjectID().Hex()[:12])
	defer db.Drop(context.Background())

	store, err := NewMongoOfflineInboxStore(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	svc, err := NewOfflineInboxService(store, OfflineInboxOptions{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}

	const charID identity.CharacterID = 95271
	rec1, created1, err := svc.Enqueue(ctx, &OfflineOpRecord{
		CharID:         int64(charID),
		OpType:         OfflineOpGrantItem,
		IdempotencyKey: "mongo-off-item-1",
		Operator:       "gm_mongo",
		TemplateID:     iface.TplFrontierGreatsword,
		Count:          1,
	})
	if err != nil || !created1 || rec1.ID == 0 {
		t.Fatalf("mongo Enqueue 1 failed: rec=%+v created=%v err=%v", rec1, created1, err)
	}
	rec1Dup, createdDup, err := svc.Enqueue(ctx, &OfflineOpRecord{
		CharID:         int64(charID),
		OpType:         OfflineOpGrantItem,
		IdempotencyKey: "mongo-off-item-1",
		TemplateID:     iface.TplFrontierGreatsword,
		Count:          1,
	})
	if err != nil || createdDup || rec1Dup.ID != rec1.ID {
		t.Fatalf("mongo idempotent Enqueue failed: rec=%+v created=%v err=%v", rec1Dup, createdDup, err)
	}
	if _, _, err := svc.Enqueue(ctx, &OfflineOpRecord{
		CharID:         int64(charID),
		OpType:         OfflineOpAdjustGold,
		IdempotencyKey: "mongo-off-gold-1",
		Delta:          888,
	}); err != nil {
		t.Fatal(err)
	}

	if pending, err := svc.CountPending(ctx, charID); err != nil || pending != 2 {
		t.Fatalf("expected 2 pending in mongo, got %d err=%v", pending, err)
	}

	p := newBoundTestPlayer(charID, "MongoOfflineHero", 1, true)
	rep, err := svc.ConsumeForPlayer(ctx, p, nil)
	if err != nil || rep.Applied != 2 {
		t.Fatalf("mongo ConsumeForPlayer failed: rep=%+v err=%v", rep, err)
	}
	if pending, err := svc.CountPending(ctx, charID); err != nil || pending != 0 {
		t.Fatalf("expected 0 pending after mongo consume, got %d err=%v", pending, err)
	}
	if giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold) != 888 {
		t.Fatalf("expected 888 gold from mongo offline_inbox, got %d", giface.GetMust[iface.IWallet](p).Balance(iface.CurrencyGold))
	}
	if giface.GetMust[iface.IBag](p).CountByTemplate(iface.TplFrontierGreatsword) != 1 {
		t.Fatalf("expected 1 Frontier Greatsword from mongo offline_inbox")
	}
}
