package internal

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
	"grain_game/proto/gen/ret"
)

func TestProductionMailSystemFullLifecycleConcurrencyAndEdgeCases(t *testing.T) {
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	var pushMu sync.Mutex
	var pushes []*ret.NewMailNotify

	store := NewMemoryMailStore()
	svc := NewMailService(store, MailServiceOptions{
		MailboxCapacity: 3,
		DefaultTTL:      24 * time.Hour,
		PlayerRateMax:   2,
		PlayerRateWin:   time.Minute,
		Now:             func() time.Time { return now },
		OnNewMail: func(_ uint64, notify *ret.NewMailNotify) {
			pushMu.Lock()
			pushes = append(pushes, notify)
			pushMu.Unlock()
		},
	})
	templates := map[uint64]iface.ItemTemplate{
		iface.TplIronSword:    {TemplateID: iface.TplIronSword, Name: "Iron Sword", BagType: iface.BagMain, Slot: iface.SlotWeapon, MaxStack: 1, BonusAttack: 30, WeaponModel: 2},
		iface.TplHealthPotion: {TemplateID: iface.TplHealthPotion, Name: "Potion", BagType: iface.BagMain, MaxStack: 1},
	}
	const uidA, uidB uint64 = 1001, 2002
	pA := newCustomBagTestPlayer(1001, 2, templates) // small 2-slot bag to test bag-full protection!
	pB := newCustomBagTestPlayer(2002, 10, templates)
	invA := giface.GetMust[iface.IBag](pA)
	walletA := giface.GetMust[iface.IWallet](pA)
	mailA := giface.GetMust[iface.IMails](pA)
	walletB := giface.GetMust[iface.IWallet](pB)
	mailB := giface.GetMust[iface.IMails](pB)
	_, _ = walletB.Credit("init", iface.CurrencyGold, 500)

	ctx := context.Background()

	// 1. System mail delivery with idempotency + push notification
	m1, err := svc.SendSystemMail(ctx, &MailRecord{
		ToUID:          uidA,
		Title:          "Launch Gift",
		Content:        "Welcome to Grain Frontier",
		Gold:           300,
		Gems:           50,
		Items:          []MailAttachmentItem{{TemplateID: iface.TplIronSword, Count: 1}},
		IdempotencyKey: "launch-gift-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Duplicate idempotencyKey returns SAME mail without pushing twice
	m1Dup, err := svc.SendSystemMail(ctx, &MailRecord{
		ToUID:          uidA,
		Title:          "Launch Gift",
		Content:        "Welcome to Grain Frontier",
		Gold:           300,
		IdempotencyKey: "launch-gift-1",
	})
	if err != nil || m1Dup.ID != m1.ID {
		t.Fatalf("idempotent mail failed: %d vs %d err=%v", m1.ID, m1Dup.ID, err)
	}
	pushMu.Lock()
	if len(pushes) != 1 || pushes[0].UnreadCount != 1 || pushes[0].UnclaimedCount != 1 {
		t.Fatalf("unexpected new mail push: %+v", pushes)
	}
	pushMu.Unlock()

	// 2. Cross-player authorization: uidB CANNOT read, claim, get, or delete uidA's mail!
	if _, err := svc.ReadMail(ctx, uidB, m1.ID); !errors.Is(err, ErrMailNotFound) {
		t.Fatalf("expected ErrMailNotFound for cross-player read, got %v", err)
	}
	if _, err := svc.ClaimMail(ctx, uidB, m1.ID, invA, walletB, nil); !errors.Is(err, ErrMailNotFound) {
		t.Fatalf("expected ErrMailNotFound for cross-player claim, got %v", err)
	}
	if err := svc.DeleteMail(ctx, uidB, m1.ID); !errors.Is(err, ErrMailNotFound) {
		t.Fatalf("expected ErrMailNotFound for cross-player delete, got %v", err)
	}

	// 3. Cannot delete mail with unclaimed attachments!
	if err := svc.DeleteMail(ctx, uidA, m1.ID); !errors.Is(err, ErrMailUnclaimedAttachments) {
		t.Fatalf("expected ErrMailUnclaimedAttachments, got %v", err)
	}

	// 4a. Storage-layer concurrency: 16 goroutines racing on atomic ClaimAttachments -> EXACTLY ONE succeeds!
	raceMail, err := svc.SendSystemMail(ctx, &MailRecord{
		ToUID: uidA, Title: "Store Atomic Check", Content: "Race test", Gold: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var storeClaimOK atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.ClaimAttachments(ctx, uidA, raceMail.ID, now); err == nil {
				storeClaimOK.Add(1)
			}
		}()
	}
	wg.Wait()
	if storeClaimOK.Load() != 1 {
		t.Fatalf("store-level atomic ClaimAttachments failed: ok=%d", storeClaimOK.Load())
	}
	_ = svc.DeleteMail(ctx, uidA, raceMail.ID)

	// 4b. PlayerActor serialized retries on ClaimMail -> EXACTLY ONE credits gold/gems/items!
	claimOK := 0
	for range 8 {
		if _, err := svc.ClaimMail(ctx, uidA, m1.ID, invA, walletA, nil); err == nil {
			claimOK++
		} else if !errors.Is(err, ErrMailAlreadyClaimed) {
			t.Fatalf("unexpected ClaimMail error: %v", err)
		}
	}
	if claimOK != 1 || walletA.Balance(iface.CurrencyGold) != 300 || walletA.Balance(iface.CurrencyGems) != 50 || invA.TotalBagCount() != 1 {
		t.Fatalf("claim violated once-only invariant: ok=%d gold=%d gems=%d items=%d",
			claimOK, walletA.Balance(iface.CurrencyGold), walletA.Balance(iface.CurrencyGems), invA.TotalBagCount())
	}

	// 5. Global broadcast mail lazy pull + targeting filter + no duplicate on re-list
	maxOld := now.Add(-time.Hour)
	_, err = svc.PublishGlobalMail(ctx, &GlobalMailRecord{
		Title:          "Old Veterans Only",
		Content:        "Excluded for new accounts",
		MaxAccountTime: &maxOld,
		Gold:           999,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.PublishGlobalMail(ctx, &GlobalMailRecord{
		Title:    "Maintenance Compensation",
		Content:  "Sorry for downtime",
		ServerID: "s1",
		Gold:     100,
		Items:    []MailAttachmentItem{{TemplateID: iface.TplHealthPotion, Count: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	hdrs, err := svc.ListHeaders(ctx, uidA, 0, 20, now, "s1")
	if err != nil || hdrs.Total != 2 || hdrs.UnclaimedCount != 1 {
		t.Fatalf("global mail sync mismatch: %+v err=%v", hdrs, err)
	}
	// Re-listing does NOT duplicate global mail
	hdrs2, err := svc.ListHeaders(ctx, uidA, 0, 20, now, "s1")
	if err != nil || hdrs2.Total != 2 {
		t.Fatalf("re-list duplicated global mail: %+v", hdrs2)
	}

	// 6. Bag-full protection on ClaimAllMails: add 2 more mails with items (bag capacity=2, already 1 item in bag -> only 1 more fits!)
	_, err = svc.SendSystemMail(ctx, &MailRecord{
		ToUID: uidA, Title: "Reward 2", Content: "Item 2", Items: []MailAttachmentItem{{TemplateID: iface.TplHealthPotion, Count: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	batchRep, err := svc.ClaimAllMails(ctx, uidA, invA, walletA, nil)
	if err != nil || len(batchRep.ClaimedMailIds) != 1 || len(batchRep.SkippedMailIds) != 1 {
		t.Fatalf("expected 1 claimed and 1 skipped due to bag full, got %+v err=%v", batchRep, err)
	}
	// Skipped mail MUST still be unclaimed so freeing bag space lets player claim it cleanly!
	pABig := newCustomBagTestPlayer(1001, 10, templates)
	invBig := giface.GetMust[iface.IBag](pABig)
	if _, err := svc.ClaimMail(ctx, uidA, batchRep.SkippedMailIds[0], invBig, walletA, nil); err != nil {
		t.Fatalf("claiming previously skipped mail failed: %v", err)
	}

	// 7. DeleteReadMails removes all read+claimed mails while keeping unread ones
	deletedIDs, err := svc.DeleteReadMails(ctx, uidA)
	if err != nil || len(deletedIDs) != 3 {
		t.Fatalf("expected 3 read+claimed mails deleted, got %v err=%v", deletedIDs, err)
	}

	// 8. Player-to-player mail: self-send rejected, gold transferred atomically, rate-limited after 2 sends
	if _, err := svc.SendPlayerMail(ctx, uidB, "Bob", uidB, "Self", "No", 0, "r0", walletB, mailB); !errors.Is(err, ErrMailSelfSend) {
		t.Fatalf("expected ErrMailSelfSend, got %v", err)
	}
	pm1, err := svc.SendPlayerMail(ctx, uidB, "Bob", uidA, "Gift 1", "Enjoy", 150, "pm-1", walletB, mailB)
	if err != nil || walletB.Balance(iface.CurrencyGold) != 350 {
		t.Fatalf("player mail 1 failed: %v bal=%d", err, walletB.Balance(iface.CurrencyGold))
	}
	_, err = svc.SendPlayerMail(ctx, uidB, "Bob", uidA, "Gift 2", "Enjoy", 50, "pm-2", walletB, mailB)
	if err != nil || walletB.Balance(iface.CurrencyGold) != 300 {
		t.Fatalf("player mail 2 failed: %v", err)
	}
	if _, err := svc.SendPlayerMail(ctx, uidB, "Bob", uidA, "Gift 3", "Spam", 10, "pm-3", walletB, mailB); !errors.Is(err, ErrMailRateLimited) {
		t.Fatalf("expected ErrMailRateLimited on 3rd player mail, got %v", err)
	}
	if walletB.Balance(iface.CurrencyGold) != 300 {
		t.Fatalf("rate-limited mail must not debit gold: %d", walletB.Balance(iface.CurrencyGold))
	}

	// 9. Mailbox capacity auto-eviction & full-box protection:
	// uidA currently has 2 unread mails with gold (pm1, pm2). Fill 3rd slot with an unread mail with gold -> 4th player mail fails with ErrMailboxFull!
	now = now.Add(2 * time.Minute) // reset player rate window
	_, _ = svc.SendPlayerMail(ctx, uidB, "Bob", uidA, "Gift 3", "Full", 10, "pm-4", walletB, mailB)
	if _, err := svc.SendPlayerMail(ctx, uidB, "Bob", uidA, "Gift 4", "Overflow", 20, "pm-5", walletB, mailB); !errors.Is(err, ErrMailboxFull) {
		t.Fatalf("expected ErrMailboxFull when all 3 slots have unclaimed gold, got %v", err)
	}
	if walletB.Balance(iface.CurrencyGold) != 290 {
		t.Fatalf("failed full-box mail must not lose sender gold: %d", walletB.Balance(iface.CurrencyGold))
	}

	// 10. Protobuf HandleMailRPC round-trip (GetMails 10002, ListMailHeaders, ReadMail, ClaimMail)
	getReq, _ := proto.Marshal(&ret.GetMails_Request{Uids: []uint64{pm1.ID}})
	rep := svc.HandleMailRPC(ctx, uidA, "Alice", "s1", invBig, walletA, mailA, &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_GetMails), Data: getReq})
	if rep.Code != 0 {
		t.Fatalf("HandleMailRPC GetMails failed: %+v", rep)
	}
	var gmOut ret.GetMails_Reply
	_ = proto.Unmarshal(rep.Data, &gmOut)
	if len(gmOut.Mails) != 1 || gmOut.Mails[0].Title != "Gift 1" {
		t.Fatalf("unexpected GetMails reply: %+v", &gmOut)
	}

	// 11. Expired mail cannot be claimed
	now = now.Add(48 * time.Hour)
	if _, err := svc.ClaimMail(ctx, uidA, pm1.ID, invBig, walletA, nil); !errors.Is(err, ErrMailExpired) {
		t.Fatalf("expected ErrMailExpired after 48h, got %v", err)
	}
}

func TestMongoMailStoreIntegration(t *testing.T) {
	uri := os.Getenv("GRAIN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("set GRAIN_TEST_MONGO_URI for isolated MongoDB mail store test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())
	db := client.Database("gt_mail_" + primitive.NewObjectID().Hex()[:12])
	defer db.Drop(ctx)

	store, err := NewMongoMailStore(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewMailService(store, MailServiceOptions{})
	m, err := svc.SendSystemMail(ctx, &MailRecord{
		ToUID: 777, Title: "Mongo Mail", Content: "Persisted", Gold: 250, IdempotencyKey: "m-idem-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if unread, unclaimed, err := store.CountBadges(ctx, 777, time.Now().UTC()); err != nil || unread != 1 || unclaimed != 1 {
		t.Fatalf("mongo CountBadges failed: unread=%d unclaimed=%d err=%v", unread, unclaimed, err)
	}
	pMongo := newBoundTestPlayer(777, "MongoMailHero", 1, true)
	w := giface.GetMust[iface.IWallet](pMongo)
	if _, err := svc.ClaimMail(ctx, 777, m.ID, nil, w, nil); err != nil || w.Balance(iface.CurrencyGold) != 250 {
		t.Fatalf("mongo mail claim failed: err=%v gold=%d", err, w.Balance(iface.CurrencyGold))
	}
	if unread, unclaimed, err := store.CountBadges(ctx, 777, time.Now().UTC()); err != nil || unread != 0 || unclaimed != 0 {
		t.Fatalf("mongo CountBadges after claim failed: unread=%d unclaimed=%d err=%v", unread, unclaimed, err)
	}
	if _, err := svc.ClaimMail(ctx, 777, m.ID, nil, w, nil); !errors.Is(err, ErrMailAlreadyClaimed) {
		t.Fatalf("expected ErrMailAlreadyClaimed on second mongo claim, got %v", err)
	}
}
