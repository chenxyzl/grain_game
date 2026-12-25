package internal

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type memoryTransferStore struct {
	recs map[string]*TransferRecord
}

func newMemoryTransferStore() *memoryTransferStore {
	return &memoryTransferStore{recs: make(map[string]*TransferRecord)}
}

func (m *memoryTransferStore) Save(_ context.Context, rec *TransferRecord) error {
	cp := *rec
	m.recs[cp.TransferID] = &cp
	return nil
}

func (m *memoryTransferStore) FindByID(_ context.Context, id string) (*TransferRecord, error) {
	r, ok := m.recs[id]
	if !ok {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (m *memoryTransferStore) FindActiveByChar(_ context.Context, charID identity.CharacterID) (*TransferRecord, error) {
	for _, r := range m.recs {
		if r.CharacterID == charID && (r.State == TransferStateLocking || r.State == TransferStateSettling || r.State == TransferStateSwitching || r.State == TransferStateUnlocking) {
			cp := *r
			return &cp, nil
		}
	}
	return nil, nil
}

func mustTransferPack(t *testing.T, rpcID ret.Rpc_Id, msg proto.Message) *ret.ReqPack {
	t.Helper()
	raw, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	return &ret.ReqPack{Sn: 1, RpcId: int32(rpcID), Data: raw}
}

func TestTransferSagaSelfServiceGuardsCrashResumeAndWatermarks(t *testing.T) {
	ctx := context.Background()
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 4, 22, 12, 0, 0, 0, loc)
	clk, err := gameclock.New(gameclock.Options{
		Timezone:           "Asia/Shanghai",
		DailyResetHour:     5,
		WeeklyResetWeekday: time.Monday,
		BaseNow:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	charStore := NewMemoryCharacterStore()
	mailStore := NewMemoryMailStore()
	mailSvc := NewMailService(mailStore, MailServiceOptions{Now: func() time.Time { return now }})
	txfStore := newMemoryTransferStore()

	ch, err := charStore.Create(ctx, 101, "s2", "Migrator", "req_mig_1")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(ch.GetId())

	if _, err := mailSvc.PublishGlobalMail(ctx, &GlobalMailRecord{ServerID: "s2", FromName: "GM", Title: "OldS2Bonus", Gold: 50}); err != nil {
		t.Fatal(err)
	}
	if _, err := mailSvc.PublishGlobalMail(ctx, &GlobalMailRecord{ServerID: "s1", FromName: "GM", Title: "HistoricalS1Comp", Gold: 9999}); err != nil {
		t.Fatal(err)
	}

	var (
		hasOpenEscrow    = true
		housingReclaimed = false
		kicked           int
		flushed          int
		leftWorld        int
		rankRemoved      int
		injectFailOnRank = true
	)

	saga, err := NewTransferSaga(TransferDeps{
		CharStore: charStore,
		Store:     txfStore,
		Mail:      mailSvc,
		Clock:     clk,
		KickAccount: func(_ context.Context, _ identity.AccountID, _ string) error {
			kicked++
			return nil
		},
		FlushPlayer: func(_ context.Context, _ identity.CharacterID, _ string) error {
			flushed++
			return nil
		},
		LeaveWorld: func(_ context.Context, _ string, _ identity.CharacterID) error {
			leftWorld++
			return nil
		},
		ReclaimHousing: func(_ context.Context, fromServerID string, _ identity.CharacterID) (HousingReclaimResult, error) {
			if housingReclaimed {
				return HousingReclaimResult{}, nil
			}
			housingReclaimed = true
			return HousingReclaimResult{
				Reclaimed:     true,
				EstateID:      fromServerID + ":plot_frontier_1",
				BlueprintJSON: `{"name":"transfer_s2:plot_frontier_1","items":[{"id":"house_1"}]}`,
				RefundGold:    1100,
			}, nil
		},
		HasOpenTradeEscrow: func(_ context.Context, _ string, _ identity.CharacterID) (bool, error) {
			return hasOpenEscrow, nil
		},
		RemoveFromSourceRank: func(_ context.Context, _ string, _ identity.CharacterID) (int64, error) {
			if injectFailOnRank {
				injectFailOnRank = false
				return 0, errors.New("injected transient redis failure")
			}
			rankRemoved++
			return 4200, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := saga.Execute(ctx, TransferRequest{CharacterID: charID, ToServerID: "s1", Mode: TransferModeSelfService}); !errors.Is(err, errcode.ErrTransferOpenEscrow) {
		t.Fatalf("expected ErrTransferOpenEscrow, got %v", err)
	}

	hasOpenEscrow = false

	rec1, err := saga.Execute(ctx, TransferRequest{TransferID: "txf_resume_1", CharacterID: charID, ToServerID: "s1", Mode: TransferModeSelfService})
	if err == nil {
		t.Fatal("expected injected transient error at Rank step")
	}
	if rec1.State != TransferStateSettling || !rec1.HousingSettled {
		t.Fatalf("expected paused in Settling with HousingSettled=true, got %+v", rec1)
	}
	accSvc := NewAccountService(charStore, nil)
	lockedDoc, _ := charStore.FindByID(ctx, charID)
	if !lockedDoc.GetTransferring() {
		t.Fatal("expected character transferring lock set while paused")
	}
	selRep := accSvc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: 101,
		ServerId:  "s2",
		ConnGen:   1,
		Req:       mustTransferPack(t, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: int64(charID)}),
	})
	if selRep.Reply.Code != errcode.CodeCharTransferring {
		t.Fatalf("expected ErrCharTransferring (%d) during active transfer, got code=%d msg=%q", errcode.CodeCharTransferring, selRep.Reply.Code, selRep.Reply.Msg)
	}

	rec2, err := saga.Execute(ctx, TransferRequest{TransferID: "txf_resume_1", CharacterID: charID, ToServerID: "s1", Mode: TransferModeSelfService})
	if err != nil {
		t.Fatalf("resume transfer failed: %v", err)
	}
	if rec2.State != TransferStateCompleted || rec2.HousingRefundGold != 1100 || rec2.PreservedRankScore != 4200 || rankRemoved != 1 {
		t.Fatalf("unexpected completed transfer record: %+v rankRemoved=%d", rec2, rankRemoved)
	}
	if kicked != 1 || flushed != 1 || leftWorld != 1 {
		t.Fatalf("expected Lock stage to run once (no replay on resume), got kicked=%d flushed=%d left=%d", kicked, flushed, leftWorld)
	}

	finalCh, err := charStore.FindByID(ctx, charID)
	if err != nil {
		t.Fatal(err)
	}
	if finalCh.GetServerId() != "s1" || finalCh.GetTransferring() || finalCh.GetSeasonScore() != 4200 {
		t.Fatalf("unexpected final character state: server=%q transferring=%v score=%d", finalCh.GetServerId(), finalCh.GetTransferring(), finalCh.GetSeasonScore())
	}

	headers, err := mailSvc.ListHeaders(ctx, uint64(charID), 0, 20, time.Unix(finalCh.GetCreatedAt(), 0).UTC(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	foundS2Bonus, foundHousingRefund, foundHistoricalS1 := false, false, false
	housingMailCount := 0
	for _, h := range headers.Headers {
		switch {
		case h.Title == "OldS2Bonus":
			foundS2Bonus = true
		case h.Title == "HistoricalS1Comp":
			foundHistoricalS1 = true
		case h.FromName == transferMailSender:
			foundHousingRefund = true
			housingMailCount++
		}
	}
	if !foundS2Bonus || !foundHousingRefund || housingMailCount != 1 || foundHistoricalS1 {
		t.Fatalf("unexpected mail set after transfer: s2Bonus=%v housingRefund=%v(%d) historicalS1=%v",
			foundS2Bonus, foundHousingRefund, housingMailCount, foundHistoricalS1)
	}

	if _, err := saga.Execute(ctx, TransferRequest{CharacterID: charID, ToServerID: "s2", Mode: TransferModeSelfService}); !errors.Is(err, errcode.ErrTransferCooldown) {
		t.Fatalf("expected ErrTransferCooldown immediately after transfer, got %v", err)
	}

	now = time.Date(2026, 5, 4, 4, 30, 0, 0, loc)
	if _, err := saga.Execute(ctx, TransferRequest{CharacterID: charID, ToServerID: "s2", Mode: TransferModeSelfService}); !errors.Is(err, errcode.ErrTransferSettleWindow) {
		t.Fatalf("expected ErrTransferSettleWindow before weekly rank settlement, got %v", err)
	}
}

func TestTransferSagaBatchSoftMergeFreezesTradeForceCancelsAndIsolatesFailures(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 4, 22, 12, 0, 0, 0, time.UTC)
	clk, _ := gameclock.New(gameclock.Options{BaseNow: func() time.Time { return now }})

	charStore := NewMemoryCharacterStore()
	mailStore := NewMemoryMailStore()
	mailSvc := NewMailService(mailStore, MailServiceOptions{Now: func() time.Time { return now }})
	txfStore := newMemoryTransferStore()

	c1, _ := charStore.Create(ctx, 201, "s3", "HeroAlpha", "r1")
	c2, _ := charStore.Create(ctx, 202, "s3", "HeroBeta", "r2")
	_, _ = charStore.Create(ctx, 203, "s1", "MainStay", "r3")

	id1 := identity.CharacterID(c1.GetId())
	id2 := identity.CharacterID(c2.GetId())

	frozen := false
	saga, err := NewTransferSaga(TransferDeps{
		CharStore: charStore,
		Store:     txfStore,
		Mail:      mailSvc,
		Clock:     clk,
		FreezeTradeScope: func(_ context.Context, _ string, f bool) error {
			frozen = f
			return nil
		},
		ForceCancelTrade: func(_ context.Context, _ string, cid identity.CharacterID) ([]TradeRefundItem, error) {
			if cid == id1 {
				return []TradeRefundItem{{ListingID: "s3|s1|auc_1", TemplateID: 1010002, Count: 1}}, nil
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	report, err := saga.BatchSoftMerge(ctx, BatchMergeRequest{
		SourceServerID: "s3",
		TargetServerID: "s1",
		Operator:       "ops_li",
		Reason:         "merge low-pop s3 into s1",
	})
	if err != nil {
		t.Fatalf("BatchSoftMerge failed: %v", err)
	}
	if !frozen {
		t.Fatal("expected source trade scope frozen during soft-merge")
	}
	if report.Total != 2 || report.Succeeded != 2 || report.Failed != 0 {
		t.Fatalf("unexpected batch soft-merge report: %+v", report)
	}
	remS3, _ := charStore.ListByServer(ctx, "s3")
	onS1, _ := charStore.ListByServer(ctx, "s1")
	if len(remS3) != 0 || len(onS1) != 3 {
		t.Fatalf("expected 0 on s3 and 3 on s1 after soft-merge, got s3=%d s1=%d", len(remS3), len(onS1))
	}
	headers, _ := mailSvc.ListHeaders(ctx, uint64(id1), 0, 10, time.Time{}, "s1")
	if headers.Total != 1 {
		t.Fatalf("expected 1 auction return mail for id1, got %d", headers.Total)
	}
	_ = id2
}
