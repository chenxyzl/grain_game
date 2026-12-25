package internal

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/gameclock"
	pbi "grain_game/proto/gen/inner"
)

const (
	ScheduleKindDaily    = "daily"
	ScheduleKindWeekly   = "weekly"
	ScheduleKindInterval = "interval"

	RunStatusRunning   = "running"
	RunStatusCompleted = "completed"
	RunStatusFailed    = "failed"

	TaskNameSeasonWeeklySettle = "season_weekly_settle"

	cyclePrefixDay       = "day:"
	cyclePrefixWeek      = "week:"
	cyclePrefixInterval  = "interval:"
	cycleSuffixForce     = ":force:"
	schedulerExecTimeout = 10 * time.Second
	minScheduleDelay     = 50 * time.Millisecond
)

var (
	ErrSchedulerTaskNotFound = errors.New("scheduler: task not found")
	ErrSchedulerStoreNil     = errors.New("scheduler: store is required")
)

// ScheduledRunRecord persists one idempotent execution record for (TaskName, CycleKey).
type ScheduledRunRecord struct {
	ID          string    `bson:"_id"`
	TaskName    string    `bson:"taskName"`
	CycleKey    string    `bson:"cycleKey"`
	Status      string    `bson:"status"`
	StartedAt   time.Time `bson:"startedAt"`
	CompletedAt time.Time `bson:"completedAt,omitempty"`
	Detail      string    `bson:"detail,omitempty"`
	Error       string    `bson:"error,omitempty"`
}

// SchedulerStore persists idempotent task execution watermarks across cluster restarts.
type SchedulerStore interface {
	TryAcquire(ctx context.Context, taskName, cycleKey string, now time.Time) (bool, error)
	MarkCompleted(ctx context.Context, taskName, cycleKey, detail string, now time.Time) error
	MarkFailed(ctx context.Context, taskName, cycleKey, errMsg string, now time.Time) error
	ListRecent(ctx context.Context, taskName string, limit int) ([]ScheduledRunRecord, error)
}

// ScheduledTask defines a cluster-wide periodic job executed by the singleton SchedulerActor.
type ScheduledTask struct {
	Name           string
	Kind           string // ScheduleKindDaily | ScheduleKindWeekly | ScheduleKindInterval
	Interval       time.Duration
	CatchUpOnStart bool
	Run            func(ctx context.Context, cycleKey string) (detail string, err error)
}

type scheduledTaskState struct {
	def          ScheduledTask
	cancelTimer  context.CancelFunc
	lastCycleKey string
	lastStatus   string
	nextRunAt    time.Time
}

// SchedulerActor is a lock-free singleton Grain Actor that drives cluster-wide periodic tasks
// (such as weekly season rank settlement) using Grain ScheduleOnce timers and a persistent
// SchedulerStore to guarantee strictly-once idempotent execution across restarts.
type SchedulerActor struct {
	grain.BaseActor
	store SchedulerStore
	clock *gameclock.Clock
	defs  []ScheduledTask
	tasks map[string]*scheduledTaskState
}

func NewSchedulerActor(store SchedulerStore, clk *gameclock.Clock, tasks ...ScheduledTask) grain.Actor {
	copied := append([]ScheduledTask(nil), tasks...)
	return &SchedulerActor{
		store: store,
		clock: clk,
		defs:  copied,
	}
}

func (a *SchedulerActor) gameClock() *gameclock.Clock {
	if a.clock != nil {
		return a.clock
	}
	return gameclock.Default()
}

func (a *SchedulerActor) Started() error {
	if a.store == nil {
		return ErrSchedulerStoreNil
	}
	a.tasks = make(map[string]*scheduledTaskState, len(a.defs))
	now := a.gameClock().Now()
	for _, def := range a.defs {
		if strings.TrimSpace(def.Name) == "" || def.Run == nil {
			continue
		}
		if def.Kind == ScheduleKindInterval && def.Interval <= 0 {
			continue
		}
		st := &scheduledTaskState{def: def}
		a.tasks[def.Name] = st
		if def.CatchUpOnStart && (def.Kind == ScheduleKindDaily || def.Kind == ScheduleKindWeekly) {
			curCycle := a.cycleKeyFor(def, now)
			_, _, _ = a.executeTask(st, curCycle, now)
		}
		a.armNextTimer(st, now)
	}
	return nil
}

func (a *SchedulerActor) PreStop() {
	for _, st := range a.tasks {
		if st.cancelTimer != nil {
			st.cancelTimer()
			st.cancelTimer = nil
		}
	}
}

func (a *SchedulerActor) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.SchedulerBootstrap:
		// Activation no-op: Started() has already initialized catch-up and timers.
	case *pbi.SchedulerTick:
		if msg == nil {
			return
		}
		st, ok := a.tasks[msg.TaskName]
		if !ok {
			return
		}
		now := a.gameClock().Now()
		cycleKey := strings.TrimSpace(msg.CycleKey)
		if cycleKey == "" {
			cycleKey = a.cycleKeyFor(st.def, now)
		}
		_, _, _ = a.executeTask(st, cycleKey, now)
		a.armNextTimer(st, now)
	case *pbi.SchedulerTriggerTask:
		if msg == nil || strings.TrimSpace(msg.TaskName) == "" {
			ctx.Reply(&pbi.SchedulerTriggerReply{Ok: false, Msg: "task_name required"})
			return
		}
		st, ok := a.tasks[msg.TaskName]
		if !ok {
			ctx.Reply(&pbi.SchedulerTriggerReply{Ok: false, Msg: ErrSchedulerTaskNotFound.Error()})
			return
		}
		now := a.gameClock().Now()
		cycleKey := strings.TrimSpace(msg.CycleKey)
		if cycleKey == "" {
			cycleKey = a.cycleKeyFor(st.def, now)
		}
		if msg.Force {
			cycleKey += cycleSuffixForce + strconv.FormatInt(now.UTC().UnixNano(), 10)
		}
		executed, detail, err := a.executeTask(st, cycleKey, now)
		if err != nil {
			ctx.Reply(&pbi.SchedulerTriggerReply{
				Ok:       false,
				Executed: executed,
				CycleKey: cycleKey,
				Detail:   detail,
				Msg:      err.Error(),
			})
			return
		}
		ctx.Reply(&pbi.SchedulerTriggerReply{
			Ok:       true,
			Executed: executed,
			CycleKey: cycleKey,
			Detail:   detail,
		})
	case *pbi.SchedulerStatusReq:
		names := make([]string, 0, len(a.tasks))
		for name := range a.tasks {
			names = append(names, name)
		}
		sort.Strings(names)
		rep := &pbi.SchedulerStatusReply{
			Tasks: make([]*pbi.SchedulerTaskState, 0, len(names)),
		}
		for _, name := range names {
			st := a.tasks[name]
			var nextUnix int64
			if !st.nextRunAt.IsZero() {
				nextUnix = st.nextRunAt.UTC().Unix()
			}
			rep.Tasks = append(rep.Tasks, &pbi.SchedulerTaskState{
				TaskName:     st.def.Name,
				ScheduleKind: st.def.Kind,
				LastCycleKey: st.lastCycleKey,
				LastStatus:   st.lastStatus,
				NextRunUnix:  nextUnix,
			})
		}
		ctx.Reply(rep)
	}
}

func (a *SchedulerActor) cycleKeyFor(def ScheduledTask, t time.Time) string {
	clk := a.gameClock()
	switch def.Kind {
	case ScheduleKindDaily:
		return fmt.Sprintf("%s%d", cyclePrefixDay, clk.LogicDayKey(t))
	case ScheduleKindWeekly:
		return fmt.Sprintf("%s%d", cyclePrefixWeek, clk.LogicWeekKey(t))
	default:
		return fmt.Sprintf("%s%d", cyclePrefixInterval, t.UTC().Unix())
	}
}

func (a *SchedulerActor) armNextTimer(st *scheduledTaskState, now time.Time) {
	if st.cancelTimer != nil {
		st.cancelTimer()
		st.cancelTimer = nil
	}
	clk := a.gameClock()
	var nextAt time.Time
	switch st.def.Kind {
	case ScheduleKindDaily:
		nextAt = clk.NextDailyReset(now)
	case ScheduleKindWeekly:
		nextAt = clk.NextWeeklyReset(now)
	case ScheduleKindInterval:
		if st.def.Interval <= 0 {
			return
		}
		nextAt = now.Add(st.def.Interval)
	default:
		return
	}
	delay := nextAt.Sub(now)
	if delay < minScheduleDelay {
		delay = minScheduleDelay
	}
	nextCycle := a.cycleKeyFor(st.def, nextAt)
	cancel, err := a.ScheduleOnce(delay, &pbi.SchedulerTick{
		TaskName: st.def.Name,
		CycleKey: nextCycle,
	})
	if err != nil {
		a.Logger().Warn("scheduler failed to arm next timer", "task", st.def.Name, "err", err)
		return
	}
	st.cancelTimer = cancel
	st.nextRunAt = nextAt
}

func (a *SchedulerActor) executeTask(st *scheduledTaskState, cycleKey string, now time.Time) (bool, string, error) {
	opCtx, cancel := context.WithTimeout(context.Background(), schedulerExecTimeout)
	defer cancel()

	acquired, err := a.store.TryAcquire(opCtx, st.def.Name, cycleKey, now.UTC())
	if err != nil {
		a.Logger().Warn("scheduler acquire failed", "task", st.def.Name, "cycle", cycleKey, "err", err)
		return false, "", err
	}
	if !acquired {
		return false, "", nil
	}
	st.lastCycleKey = cycleKey
	st.lastStatus = RunStatusRunning

	detail, runErr := st.def.Run(opCtx, cycleKey)
	finishAt := a.gameClock().Now().UTC()
	if runErr != nil {
		st.lastStatus = RunStatusFailed
		_ = a.store.MarkFailed(opCtx, st.def.Name, cycleKey, runErr.Error(), finishAt)
		a.Logger().Error("scheduled task failed", "task", st.def.Name, "cycle", cycleKey, "err", runErr)
		return true, detail, runErr
	}
	st.lastStatus = RunStatusCompleted
	if err := a.store.MarkCompleted(opCtx, st.def.Name, cycleKey, detail, finishAt); err != nil {
		a.Logger().Warn("scheduler mark completed failed", "task", st.def.Name, "cycle", cycleKey, "err", err)
	}
	a.Logger().Info("scheduled task completed", "task", st.def.Name, "cycle", cycleKey, "detail", detail)
	return true, detail, nil
}
