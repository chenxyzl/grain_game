package internal

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenxyzl/grain"
	"github.com/gomodule/redigo/redis"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/testkit"
	pbi "grain_game/proto/gen/inner"
)

type iResetSpyModule interface {
	iface.IPlayerModule
	iface.IDailyResettable
	iface.IWeeklyResettable
}

type resetSpyModule struct {
	iface.BasePlayerModule[iface.NoModel]
	dailyCalls  []iface.ResetTransition
	weeklyCalls []iface.ResetTransition
}

func (m *resetSpyModule) OnDailyReset(prevDay, curDay int32, _ time.Time) {
	m.dailyCalls = append(m.dailyCalls, iface.ResetTransition{DailyReset: true, PrevDay: prevDay, CurDay: curDay})
}

func (m *resetSpyModule) OnWeeklyReset(prevWeek, curWeek int32, _ time.Time) {
	m.weeklyCalls = append(m.weeklyCalls, iface.ResetTransition{WeeklyReset: true, PrevWeek: prevWeek, CurWeek: curWeek})
}

func TestPlayerOnlineAndOfflineDailyWeeklyResets(t *testing.T) {
	loc, err := time.LoadLocation(gameclock.DefaultTimezone)
	if err != nil {
		t.Fatal(err)
	}
	// Sunday 2026-12-27 23:00 (logic day 20261227, week 202652)
	start := time.Date(2026, 12, 27, 23, 0, 0, 0, loc)
	clk, err := gameclock.New(gameclock.Options{
		Timezone:           gameclock.DefaultTimezone,
		DailyResetHour:     5,
		DailyResetMinute:   0,
		WeeklyResetWeekday: time.Monday,
		AllowTimeOffset:    true,
		BaseNow:            func() time.Time { return start },
	})
	if err != nil {
		t.Fatal(err)
	}

	p := NewPlayer()
	p.SetClock(clk)
	spy := &resetSpyModule{}
	p.RegisterModule[iResetSpyModule](spy)

	var (
		dailyEvents  []iface.EventDailyReset
		weeklyEvents []iface.EventWeeklyReset
	)
	giface.Subscribe(p, func(ev iface.EventDailyReset) { dailyEvents = append(dailyEvents, ev) })
	giface.Subscribe(p, func(ev iface.EventWeeklyReset) { weeklyEvents = append(weeklyEvents, ev) })

	ch := new(model.Character)
	ch.SetId(8101)
	ch.SetOwner(8101)
	ch.SetSchema(characterSchema)
	ch.SetSaveVersion(1)
	ch.EnsureBase().SetName("ClockHero")
	ch.CleanDirty()
	cache := NewCharacterCache(nil, 8101, 8101)
	cache.Bind(ch)

	// 1. New character seeds watermarks to 20261227 / week 202652 without firing spurious resets.
	if !p.BindCharacter(cache) {
		t.Fatal("expected isNew=true")
	}
	baseMod := giface.GetMust[iface.IBase](p)
	if baseMod.LastDailyResetDay() != 20261227 || baseMod.LastWeeklyResetWeek() != clk.LogicWeekKey(start) {
		t.Fatalf("unexpected seeded watermarks: day=%d week=%d", baseMod.LastDailyResetDay(), baseMod.LastWeeklyResetWeek())
	}
	if len(spy.dailyCalls) != 0 || len(spy.weeklyCalls) != 0 || len(dailyEvents) != 0 || len(weeklyEvents) != 0 {
		t.Fatal("new character creation must not trigger spurious daily/weekly resets")
	}

	// 2. Online tick at Monday 04:59:00 -> still logic day 20261227, NO reset and clean stays clean.
	ch.CleanDirty()
	if err := clk.SetOffset(5*time.Hour + 59*time.Minute); err != nil {
		t.Fatal(err)
	}
	p.TouchActive()
	p.onTick()
	if ch.IsDirty() || len(spy.dailyCalls) != 0 || len(spy.weeklyCalls) != 0 {
		t.Fatalf("expected no reset before 05:00: dirty=%v daily=%d weekly=%d", ch.IsDirty(), len(spy.dailyCalls), len(spy.weeklyCalls))
	}

	// 3. Online tick crosses Monday 05:00:00 -> fires BOTH daily and weekly reset once!
	if err := clk.SetOffset(6 * time.Hour); err != nil {
		t.Fatal(err)
	}
	p.TouchActive()
	p.onTick()
	if len(spy.dailyCalls) != 1 || spy.dailyCalls[0].PrevDay != 20261227 || spy.dailyCalls[0].CurDay != 20261228 {
		t.Fatalf("expected 1 daily reset 20261227->20261228, got %+v", spy.dailyCalls)
	}
	if len(spy.weeklyCalls) != 1 || spy.weeklyCalls[0].CurWeek <= spy.weeklyCalls[0].PrevWeek {
		t.Fatalf("expected 1 weekly reset advancing week, got %+v", spy.weeklyCalls)
	}
	if len(dailyEvents) != 1 || len(weeklyEvents) != 1 {
		t.Fatalf("expected EventDailyReset & EventWeeklyReset emitted once, got daily=%d weekly=%d", len(dailyEvents), len(weeklyEvents))
	}
	if !ch.IsDirty() {
		t.Fatal("expected advancing reset watermarks to mark Character dirty")
	}

	// 4. Subsequent tick on the same logic day must be a clean no-op.
	ch.CleanDirty()
	p.onTick()
	if ch.IsDirty() || len(spy.dailyCalls) != 1 || len(spy.weeklyCalls) != 1 {
		t.Fatalf("duplicate reset triggered on same day: dirty=%v daily=%d weekly=%d", ch.IsDirty(), len(spy.dailyCalls), len(spy.weeklyCalls))
	}

	// 5. Simulate offline for 10 days (crosses multiple days and another week) -> lazy BindCharacter fires once!
	if err := clk.Advance(10 * 24 * time.Hour); err != nil {
		t.Fatal(err)
	}
	p2 := NewPlayer()
	p2.SetClock(clk)
	spy2 := &resetSpyModule{}
	p2.RegisterModule[iResetSpyModule](spy2)
	var offlineDaily, offlineWeekly int
	giface.Subscribe(p2, func(iface.EventDailyReset) { offlineDaily++ })
	giface.Subscribe(p2, func(iface.EventWeeklyReset) { offlineWeekly++ })

	cache2 := NewCharacterCache(nil, 8101, 8101)
	cache2.Bind(ch)
	if p2.BindCharacter(cache2) {
		t.Fatal("expected isNew=false for existing character")
	}
	if len(spy2.dailyCalls) != 1 || len(spy2.weeklyCalls) != 1 || offlineDaily != 1 || offlineWeekly != 1 {
		t.Fatalf("expected offline multi-day catch-up to fire exactly once: daily=%+v weekly=%+v ev=(%d,%d)",
			spy2.dailyCalls, spy2.weeklyCalls, offlineDaily, offlineWeekly)
	}
	if giface.GetMust[iface.IBase](p2).LastDailyResetDay() != clk.LogicDayKey(clk.Now()) {
		t.Fatalf("expected watermark advanced to %d, got %d", clk.LogicDayKey(clk.Now()), giface.GetMust[iface.IBase](p2).LastDailyResetDay())
	}
}

func TestSchedulerStoreIdempotencyAndFailedReclaim(t *testing.T) {
	store := NewMemorySchedulerStore()
	ctx := context.Background()
	now := time.Now().UTC()

	// 1. First acquire succeeds, duplicate while running is rejected.
	ok, err := store.TryAcquire(ctx, "daily_job", "day:20261225", now)
	if err != nil || !ok {
		t.Fatalf("first TryAcquire failed: ok=%v err=%v", ok, err)
	}
	okDup, err := store.TryAcquire(ctx, "daily_job", "day:20261225", now)
	if err != nil || okDup {
		t.Fatalf("duplicate TryAcquire while running must fail: ok=%v err=%v", okDup, err)
	}

	// 2. Marking failed allows reclamation on retry.
	if err := store.MarkFailed(ctx, "daily_job", "day:20261225", "transient err", now); err != nil {
		t.Fatal(err)
	}
	okRetry, err := store.TryAcquire(ctx, "daily_job", "day:20261225", now.Add(time.Second))
	if err != nil || !okRetry {
		t.Fatalf("failed run should be reclaimable: ok=%v err=%v", okRetry, err)
	}

	// 3. Marking completed permanently locks out the cycle.
	if err := store.MarkCompleted(ctx, "daily_job", "day:20261225", "ok", now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	okAfterDone, err := store.TryAcquire(ctx, "daily_job", "day:20261225", now.Add(3*time.Second))
	if err != nil || okAfterDone {
		t.Fatalf("completed cycle must never re-acquire: ok=%v err=%v", okAfterDone, err)
	}
}

func TestClusterSchedulerActorCatchUpTriggerAndInterval(t *testing.T) {
	store := NewMemorySchedulerStore()
	loc, _ := time.LoadLocation(gameclock.DefaultTimezone)
	fixed := time.Date(2026, 12, 25, 10, 0, 0, 0, loc)
	clk, err := gameclock.New(gameclock.Options{
		Timezone:           gameclock.DefaultTimezone,
		DailyResetHour:     5,
		DailyResetMinute:   0,
		WeeklyResetWeekday: time.Monday,
		BaseNow:            func() time.Time { return fixed },
	})
	if err != nil {
		t.Fatal(err)
	}

	var dailyRuns atomic.Int32
	var weeklyRuns atomic.Int32
	var intervalRuns atomic.Int32
	failOnce := atomic.Bool{}
	failOnce.Store(true)

	sys := testkit.StartGrainSystem(t, "sched",
		grain.WithKind(common.SchedulerKind, func() grain.Actor {
			return NewSchedulerActor(store, clk,
				ScheduledTask{
					Name:           "daily_catchup",
					Kind:           ScheduleKindDaily,
					CatchUpOnStart: true,
					Run: func(_ context.Context, cycleKey string) (string, error) {
						dailyRuns.Add(1)
						return "caught:" + cycleKey, nil
					},
				},
				ScheduledTask{
					Name:           TaskNameSeasonWeeklySettle,
					Kind:           ScheduleKindWeekly,
					CatchUpOnStart: false,
					Run: func(_ context.Context, cycleKey string) (string, error) {
						weeklyRuns.Add(1)
						if failOnce.Swap(false) {
							return "", errors.New("temporary redis blip")
						}
						return "settled:" + cycleKey, nil
					},
				},
				ScheduledTask{
					Name:     "heartbeat_interval",
					Kind:     ScheduleKindInterval,
					Interval: 80 * time.Millisecond,
					Run: func(_ context.Context, _ string) (string, error) {
						intervalRuns.Add(1)
						return "tick", nil
					},
				},
			)
		}),
	)

	ref, err := sys.ClusterRef(common.SchedulerKind, common.SchedulerSingletonName)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Trigger status activates SchedulerActor -> daily_catchup runs immediately once.
	stRep, err := grain.Ask[*pbi.SchedulerStatusReply](ctx, ref, &pbi.SchedulerStatusReq{})
	if err != nil || len(stRep.Tasks) != 3 {
		t.Fatalf("unexpected scheduler status: rep=%+v err=%v", stRep, err)
	}
	if dailyRuns.Load() != 1 {
		t.Fatalf("expected daily_catchup to run once on start, got %d", dailyRuns.Load())
	}

	// 2. Manual trigger for daily_catchup on the same cycle is idempotently skipped.
	dupRep, err := grain.Ask[*pbi.SchedulerTriggerReply](ctx, ref, &pbi.SchedulerTriggerTask{
		TaskName: "daily_catchup",
	})
	if err != nil || !dupRep.Ok || dupRep.Executed || dailyRuns.Load() != 1 {
		t.Fatalf("expected duplicate daily trigger skipped, got rep=%+v runs=%d err=%v", dupRep, dailyRuns.Load(), err)
	}

	// 3. First trigger of weekly settle fails -> second trigger for same cycle reclaims and succeeds!
	failRep, err := grain.Ask[*pbi.SchedulerTriggerReply](ctx, ref, &pbi.SchedulerTriggerTask{
		TaskName: TaskNameSeasonWeeklySettle,
		CycleKey: "week:202652",
	})
	if err != nil || failRep.Ok || !failRep.Executed {
		t.Fatalf("expected first weekly trigger to fail cleanly, got rep=%+v err=%v", failRep, err)
	}
	okRep, err := grain.Ask[*pbi.SchedulerTriggerReply](ctx, ref, &pbi.SchedulerTriggerTask{
		TaskName: TaskNameSeasonWeeklySettle,
		CycleKey: "week:202652",
	})
	if err != nil || !okRep.Ok || !okRep.Executed || okRep.Detail != "settled:week:202652" {
		t.Fatalf("expected retry of failed weekly cycle to succeed, got rep=%+v err=%v", okRep, err)
	}
	// Third trigger for completed cycle is idempotently skipped; force=true runs a distinct forced key.
	skipRep, err := grain.Ask[*pbi.SchedulerTriggerReply](ctx, ref, &pbi.SchedulerTriggerTask{
		TaskName: TaskNameSeasonWeeklySettle,
		CycleKey: "week:202652",
	})
	if err != nil || !skipRep.Ok || skipRep.Executed || weeklyRuns.Load() != 2 {
		t.Fatalf("expected completed cycle skipped: rep=%+v runs=%d err=%v", skipRep, weeklyRuns.Load(), err)
	}

	// 4. Interval task fires automatically via ScheduleOnce without background goroutines.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && intervalRuns.Load() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if intervalRuns.Load() == 0 {
		t.Fatal("expected interval scheduled task to fire via ScheduleOnce")
	}
}

func TestSeasonRewardTiersAndIdempotentSettlement(t *testing.T) {
	if SeasonRewardGoldForRank(1) != seasonRewardTop1Gold ||
		SeasonRewardGoldForRank(3) != seasonRewardTop3Gold ||
		SeasonRewardGoldForRank(10) != seasonRewardTop10Gold ||
		SeasonRewardGoldForRank(50) != seasonRewardTop100Gold ||
		SeasonRewardGoldForRank(101) != 0 {
		t.Fatal("unexpected season reward tier values")
	}

	addr := os.Getenv("GRAIN_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set GRAIN_TEST_REDIS_ADDR for arank season settlement test")
	}
	pool := &redis.Pool{
		MaxIdle: 2,
		DialContext: func(ctx context.Context) (redis.Conn, error) {
			return redis.DialContext(ctx, "tcp", addr)
		},
	}
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prefix := "grain_test_season_settle_" + primitive.NewObjectID().Hex()
	board, err := newBoard(ctx, pool, prefix)
	if err != nil {
		t.Fatalf("newBoard failed: %v", err)
	}
	svc := NewSeasonRankService(board)
	_, _, _ = svc.ReportScore(ctx, "r1", 2001, 500)
	_, _, _ = svc.ReportScore(ctx, "r2", 2002, 300)

	mailStore := NewMemoryMailStore()
	mailSvc := NewMailService(mailStore, MailServiceOptions{})

	// First settlement delivers ranked mails.
	n1, err := svc.Settle(ctx, "week:202652", 10, mailSvc)
	if err != nil || n1 != 2 {
		t.Fatalf("first settle failed: n=%d err=%v", n1, err)
	}
	// Replay settlement for same cycle must NOT create duplicate mails.
	n2, err := svc.Settle(ctx, "week:202652", 10, mailSvc)
	if err != nil || n2 != 2 {
		t.Fatalf("replay settle failed: n=%d err=%v", n2, err)
	}
	h1, err := mailSvc.ListHeaders(ctx, 2001, 0, 10, time.Time{}, "")
	if err != nil || len(h1.Headers) != 1 {
		t.Fatalf("expected 1 rank-1 settlement mail, got %+v err=%v", h1, err)
	}
	m1, err := mailStore.GetMail(ctx, 2001, h1.Headers[0].MailId)
	if err != nil || m1.Gold != seasonRewardTop1Gold {
		t.Fatalf("expected rank-1 mail gold=%d, got %+v err=%v", seasonRewardTop1Gold, m1, err)
	}
	h2, err := mailSvc.ListHeaders(ctx, 2002, 0, 10, time.Time{}, "")
	if err != nil || len(h2.Headers) != 1 {
		t.Fatalf("expected 1 rank-2 settlement mail, got %+v err=%v", h2, err)
	}
	m2, err := mailStore.GetMail(ctx, 2002, h2.Headers[0].MailId)
	if err != nil || m2.Gold != seasonRewardTop3Gold {
		t.Fatalf("expected rank-2 mail gold=%d, got %+v err=%v", seasonRewardTop3Gold, m2, err)
	}
}

func TestMongoSchedulerStoreIntegration(t *testing.T) {
	uri := os.Getenv("GRAIN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("set GRAIN_TEST_MONGO_URI for MongoDB scheduler store test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatalf("connect mongo failed: %v", err)
	}
	defer func() { _ = client.Disconnect(context.Background()) }()
	dbName := "grain_test_sched_" + primitive.NewObjectID().Hex()
	db := client.Database(dbName)
	defer func() { _ = db.Drop(context.Background()) }()

	store, err := NewMongoSchedulerStore(ctx, db)
	if err != nil {
		t.Fatalf("NewMongoSchedulerStore failed: %v", err)
	}
	now := time.Now().UTC()
	if ok, err := store.TryAcquire(ctx, TaskNameSeasonWeeklySettle, "week:202652", now); err != nil || !ok {
		t.Fatalf("first TryAcquire failed: ok=%v err=%v", ok, err)
	}
	if ok, err := store.TryAcquire(ctx, TaskNameSeasonWeeklySettle, "week:202652", now); err != nil || ok {
		t.Fatalf("concurrent duplicate TryAcquire must be rejected: ok=%v err=%v", ok, err)
	}
	if err := store.MarkFailed(ctx, TaskNameSeasonWeeklySettle, "week:202652", "boom", now); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.TryAcquire(ctx, TaskNameSeasonWeeklySettle, "week:202652", now.Add(time.Second)); err != nil || !ok {
		t.Fatalf("failed cycle must be reclaimable: ok=%v err=%v", ok, err)
	}
	if err := store.MarkCompleted(ctx, TaskNameSeasonWeeklySettle, "week:202652", "settled=5", now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.TryAcquire(ctx, TaskNameSeasonWeeklySettle, "week:202652", now.Add(3*time.Second)); err != nil || ok {
		t.Fatalf("completed cycle must remain locked: ok=%v err=%v", ok, err)
	}
	recent, err := store.ListRecent(ctx, TaskNameSeasonWeeklySettle, 5)
	if err != nil || len(recent) != 1 || recent[0].Status != RunStatusCompleted || recent[0].Detail != "settled=5" {
		t.Fatalf("unexpected recent runs: %+v err=%v", recent, err)
	}
}
