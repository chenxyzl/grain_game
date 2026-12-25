package gameclock

import (
	"errors"
	"testing"
	"time"
)

func TestGameClockLogicDayAndWeekBoundaries(t *testing.T) {
	loc, err := time.LoadLocation(DefaultTimezone)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 28, 4, 59, 59, 0, loc) // Monday 04:59:59 -> still Sunday 2026-12-27 logic day & prev week
	clk, err := New(Options{
		Timezone:           DefaultTimezone,
		DailyResetHour:     5,
		DailyResetMinute:   0,
		WeeklyResetWeekday: time.Monday,
		AllowTimeOffset:    true,
		BaseNow:            func() time.Time { return base },
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := clk.LogicDayKey(base); got != 20261227 {
		t.Fatalf("expected 04:59:59 to belong to 20261227, got %d", got)
	}
	prevWeek := clk.LogicWeekKey(base)

	// Crossing 05:00:00 on Monday advances both LogicDayKey and LogicWeekKey.
	exactReset := time.Date(2026, 12, 28, 5, 0, 0, 0, loc)
	if got := clk.LogicDayKey(exactReset); got != 20261228 {
		t.Fatalf("expected 05:00:00 to enter 20261228, got %d", got)
	}
	curWeek := clk.LogicWeekKey(exactReset)
	if curWeek <= prevWeek {
		t.Fatalf("expected Monday 05:00 to advance week key: prev=%d cur=%d", prevWeek, curWeek)
	}

	// NextDailyReset and NextWeeklyReset must align strictly after the instant.
	if nextDaily := clk.NextDailyReset(base); !nextDaily.Equal(exactReset) {
		t.Fatalf("expected NextDailyReset=%v, got %v", exactReset, nextDaily)
	}
	if nextDailyAfter := clk.NextDailyReset(exactReset); !nextDailyAfter.Equal(time.Date(2026, 12, 29, 5, 0, 0, 0, loc)) {
		t.Fatalf("expected NextDailyReset after 05:00 to be tomorrow 05:00, got %v", nextDailyAfter)
	}
	if nextWeekly := clk.NextWeeklyReset(base); !nextWeekly.Equal(exactReset) {
		t.Fatalf("expected NextWeeklyReset=%v, got %v", exactReset, nextWeekly)
	}
	if nextWeeklyAfter := clk.NextWeeklyReset(exactReset); !nextWeeklyAfter.Equal(time.Date(2027, 1, 4, 5, 0, 0, 0, loc)) {
		t.Fatalf("expected NextWeeklyReset after Monday 05:00 to be next Monday 05:00, got %v", nextWeeklyAfter)
	}
}

func TestGameClockMonotonicAcrossMultiYearAndCustomWeekday(t *testing.T) {
	loc, _ := time.LoadLocation(DefaultTimezone)
	for _, wd := range []time.Weekday{time.Monday, time.Wednesday, time.Sunday} {
		clk, err := New(Options{
			Timezone:           DefaultTimezone,
			DailyResetHour:     5,
			DailyResetMinute:   0,
			WeeklyResetWeekday: wd,
		})
		if err != nil {
			t.Fatal(err)
		}
		cur := time.Date(2024, 1, 1, 6, 0, 0, 0, loc)
		prevDay := clk.LogicDayKey(cur)
		prevWeek := clk.LogicWeekKey(cur)
		for range 1500 {
			cur = cur.AddDate(0, 0, 1)
			d := clk.LogicDayKey(cur)
			w := clk.LogicWeekKey(cur)
			if d <= prevDay {
				t.Fatalf("LogicDayKey not monotonic on %v: prev=%d cur=%d", cur, prevDay, d)
			}
			if w < prevWeek {
				t.Fatalf("LogicWeekKey regressed for weekday=%v on %v: prev=%d cur=%d", wd, cur, prevWeek, w)
			}
			prevDay = d
			prevWeek = w
		}
	}
}

func TestGameClockTimeOffsetGuard(t *testing.T) {
	prodClk, err := New(DefaultOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err := prodClk.SetOffset(24 * time.Hour); !errors.Is(err, ErrTimeOffsetNotAllowed) {
		t.Fatalf("expected ErrTimeOffsetNotAllowed in prod clock, got %v", err)
	}
	if err := prodClk.Advance(time.Hour); !errors.Is(err, ErrTimeOffsetNotAllowed) {
		t.Fatalf("expected ErrTimeOffsetNotAllowed on Advance, got %v", err)
	}
	if _, err := New(Options{Timezone: DefaultTimezone, DailyResetHour: 5, WeeklyResetWeekday: time.Monday, AllowTimeOffset: false, InitialOffset: time.Hour}); !errors.Is(err, ErrTimeOffsetNotAllowed) {
		t.Fatalf("expected ErrTimeOffsetNotAllowed when InitialOffset set with AllowTimeOffset=false, got %v", err)
	}

	loc, _ := time.LoadLocation(DefaultTimezone)
	fixed := time.Date(2026, 12, 25, 10, 0, 0, 0, loc)
	qaClk, err := New(Options{
		Timezone:           DefaultTimezone,
		DailyResetHour:     5,
		WeeklyResetWeekday: time.Monday,
		AllowTimeOffset:    true,
		BaseNow:            func() time.Time { return fixed },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := qaClk.Advance(24 * time.Hour); err != nil {
		t.Fatal(err)
	}
	if got := qaClk.LogicDayKey(qaClk.Now()); got != 20261226 {
		t.Fatalf("expected advanced logic day 20261226, got %d", got)
	}
	qaClk.ResetOffset()
	if got := qaClk.LogicDayKey(qaClk.Now()); got != 20261225 {
		t.Fatalf("expected reset logic day 20261225, got %d", got)
	}
}

func TestParseISOWeekday(t *testing.T) {
	if wd, err := ParseISOWeekday(1); err != nil || wd != time.Monday {
		t.Fatalf("expected Monday, got %v %v", wd, err)
	}
	if wd, err := ParseISOWeekday(7); err != nil || wd != time.Sunday {
		t.Fatalf("expected Sunday, got %v %v", wd, err)
	}
	if _, err := ParseISOWeekday(0); !errors.Is(err, ErrInvalidResetWeekday) {
		t.Fatalf("expected ErrInvalidResetWeekday for 0, got %v", err)
	}
	if _, err := ParseISOWeekday(8); !errors.Is(err, ErrInvalidResetWeekday) {
		t.Fatalf("expected ErrInvalidResetWeekday for 8, got %v", err)
	}
}
