// Package gameclock provides a unified, lock-free game logic clock with realm timezone,
// configurable daily/weekly reset anchors (e.g. 05:00 local time), and a guarded
// non-production time offset for QA/testing cross-day and cross-week transitions.
package gameclock

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

const (
	DefaultTimezone           = "Asia/Shanghai"
	DefaultDailyResetHour     = 5
	DefaultDailyResetMinute   = 0
	DefaultWeeklyResetWeekday = time.Monday

	ISOWeekdayMonday = 1
	ISOWeekdaySunday = 7

	hoursPerDay    = 24
	minutesPerHour = 60
	daysPerWeek    = 7
	dayKeyYearMul  = 10000
	dayKeyMonthMul = 100
	weekKeyYearMul = 100
)

var (
	ErrInvalidTimezone      = errors.New("gameclock: invalid timezone")
	ErrInvalidResetHour     = errors.New("gameclock: daily reset hour must be in [0, 23]")
	ErrInvalidResetMinute   = errors.New("gameclock: daily reset minute must be in [0, 59]")
	ErrInvalidResetWeekday  = errors.New("gameclock: weekly reset weekday must be in [1, 7] (ISO Monday..Sunday)")
	ErrTimeOffsetNotAllowed = errors.New("gameclock: time offset is disabled in current environment")
)

// Options configures a Clock instance.
type Options struct {
	Timezone           string        // IANA timezone name (default "Asia/Shanghai")
	DailyResetHour     int           // [0, 23], default 5 when using DefaultOptions
	DailyResetMinute   int           // [0, 59], default 0
	WeeklyResetWeekday time.Weekday  // default time.Monday
	AllowTimeOffset    bool          // must be false in production; enables SetOffset/Advance for QA
	InitialOffset      time.Duration // optional initial logical time offset (requires AllowTimeOffset)
	BaseNow            func() time.Time
}

// DefaultOptions returns standard production defaults (Asia/Shanghai, 05:00 daily, Monday 05:00 weekly, offset disabled).
func DefaultOptions() Options {
	return Options{
		Timezone:           DefaultTimezone,
		DailyResetHour:     DefaultDailyResetHour,
		DailyResetMinute:   DefaultDailyResetMinute,
		WeeklyResetWeekday: DefaultWeeklyResetWeekday,
		AllowTimeOffset:    false,
	}
}

// ParseISOWeekday converts ISO-8601 weekday (1=Monday .. 7=Sunday) to time.Weekday.
func ParseISOWeekday(iso int) (time.Weekday, error) {
	if iso < ISOWeekdayMonday || iso > ISOWeekdaySunday {
		return time.Sunday, ErrInvalidResetWeekday
	}
	if iso == ISOWeekdaySunday {
		return time.Sunday, nil
	}
	return time.Weekday(iso), nil
}

// Clock computes logical game time, day/week keys, and next reset boundaries without mutexes.
type Clock struct {
	loc                *time.Location
	timezone           string
	dailyResetHour     int
	dailyResetMinute   int
	weeklyResetWeekday time.Weekday
	allowTimeOffset    bool
	baseNow            func() time.Time
	offsetNanos        atomic.Int64
}

var defaultClock atomic.Pointer[Clock]

func init() {
	c, err := New(DefaultOptions())
	if err != nil {
		// Fallback to fixed UTC+8 if tzdata is absent in minimal environments.
		c = &Clock{
			loc:                time.FixedZone(DefaultTimezone, 8*3600),
			timezone:           DefaultTimezone,
			dailyResetHour:     DefaultDailyResetHour,
			dailyResetMinute:   DefaultDailyResetMinute,
			weeklyResetWeekday: DefaultWeeklyResetWeekday,
			baseNow:            time.Now,
		}
	}
	defaultClock.Store(c)
}

// Default returns the process-wide logical Clock (never nil).
func Default() *Clock {
	return defaultClock.Load()
}

// SetDefault atomically replaces the process-wide logical Clock.
func SetDefault(c *Clock) {
	if c == nil {
		panic("gameclock: cannot set nil default clock")
	}
	defaultClock.Store(c)
}

// Now returns the current logical time from the default clock.
func Now() time.Time {
	return Default().Now()
}

// New constructs and validates a Clock from opts.
func New(opts Options) (*Clock, error) {
	tz := strings.TrimSpace(opts.Timezone)
	if tz == "" {
		tz = DefaultTimezone
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrInvalidTimezone, tz, err)
	}
	if opts.DailyResetHour < 0 || opts.DailyResetHour >= hoursPerDay {
		return nil, ErrInvalidResetHour
	}
	if opts.DailyResetMinute < 0 || opts.DailyResetMinute >= minutesPerHour {
		return nil, ErrInvalidResetMinute
	}
	if opts.WeeklyResetWeekday < time.Sunday || opts.WeeklyResetWeekday > time.Saturday {
		return nil, ErrInvalidResetWeekday
	}
	if opts.InitialOffset != 0 && !opts.AllowTimeOffset {
		return nil, ErrTimeOffsetNotAllowed
	}
	baseFn := opts.BaseNow
	if baseFn == nil {
		baseFn = time.Now
	}
	c := &Clock{
		loc:                loc,
		timezone:           tz,
		dailyResetHour:     opts.DailyResetHour,
		dailyResetMinute:   opts.DailyResetMinute,
		weeklyResetWeekday: opts.WeeklyResetWeekday,
		allowTimeOffset:    opts.AllowTimeOffset,
		baseNow:            baseFn,
	}
	if opts.InitialOffset != 0 {
		c.offsetNanos.Store(int64(opts.InitialOffset))
	}
	return c, nil
}

// Location returns the clock's configured time.Location.
func (c *Clock) Location() *time.Location { return c.loc }

// Timezone returns the configured IANA timezone name.
func (c *Clock) Timezone() string { return c.timezone }

// Now returns the current logical game time in the realm timezone.
func (c *Clock) Now() time.Time {
	t := c.baseNow()
	if off := c.offsetNanos.Load(); off != 0 {
		t = t.Add(time.Duration(off))
	}
	return t.In(c.loc)
}

// Offset returns the currently active QA logical time offset.
func (c *Clock) Offset() time.Duration {
	return time.Duration(c.offsetNanos.Load())
}

// SetOffset sets the logical time offset (only permitted when AllowTimeOffset is true).
func (c *Clock) SetOffset(d time.Duration) error {
	if !c.allowTimeOffset {
		return ErrTimeOffsetNotAllowed
	}
	c.offsetNanos.Store(int64(d))
	return nil
}

// Advance adds delta to the logical time offset (only permitted when AllowTimeOffset is true).
func (c *Clock) Advance(delta time.Duration) error {
	if !c.allowTimeOffset {
		return ErrTimeOffsetNotAllowed
	}
	c.offsetNanos.Add(int64(delta))
	return nil
}

// ResetOffset clears the logical time offset back to 0.
func (c *Clock) ResetOffset() {
	c.offsetNanos.Store(0)
}

func (c *Clock) resetOffsetDuration() time.Duration {
	return time.Duration(c.dailyResetHour)*time.Hour + time.Duration(c.dailyResetMinute)*time.Minute
}

// shiftToLogicDay converts t into realm local time and shifts backwards by the daily reset anchor,
// so any moment before dailyResetHour:dailyResetMinute belongs to the previous logic day.
func (c *Clock) shiftToLogicDay(t time.Time) time.Time {
	local := t.In(c.loc)
	// Subtract calendar anchor time via wall-clock comparison to stay DST-safe.
	anchor := time.Date(local.Year(), local.Month(), local.Day(), c.dailyResetHour, c.dailyResetMinute, 0, 0, c.loc)
	if local.Before(anchor) {
		return time.Date(local.Year(), local.Month(), local.Day()-1, 0, 0, 0, 0, c.loc)
	}
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, c.loc)
}

// LogicDayKey returns the monotonic YYYYMMDD logical day key for t (e.g. 20261225).
func (c *Clock) LogicDayKey(t time.Time) int32 {
	d := c.shiftToLogicDay(t)
	return int32(d.Year()*dayKeyYearMul + int(d.Month())*dayKeyMonthMul + d.Day())
}

// LogicWeekKey returns the monotonic YYYYWW logical week key anchored on weeklyResetWeekday
// at dailyResetHour:dailyResetMinute.
func (c *Clock) LogicWeekKey(t time.Time) int32 {
	d := c.shiftToLogicDay(t)
	delta := (int(d.Weekday()) - int(c.weeklyResetWeekday) + daysPerWeek) % daysPerWeek
	weekStart := d.AddDate(0, 0, -delta)
	isoYear, isoWeek := weekStart.ISOWeek()
	return int32(isoYear*weekKeyYearMul + isoWeek)
}

// NextDailyReset returns the next wall-clock instant strictly after t at which LogicDayKey advances.
func (c *Clock) NextDailyReset(t time.Time) time.Time {
	local := t.In(c.loc)
	anchor := time.Date(local.Year(), local.Month(), local.Day(), c.dailyResetHour, c.dailyResetMinute, 0, 0, c.loc)
	if local.Before(anchor) {
		return anchor
	}
	return time.Date(local.Year(), local.Month(), local.Day()+1, c.dailyResetHour, c.dailyResetMinute, 0, 0, c.loc)
}

// NextWeeklyReset returns the next wall-clock instant strictly after t at which LogicWeekKey advances.
func (c *Clock) NextWeeklyReset(t time.Time) time.Time {
	d := c.shiftToLogicDay(t)
	delta := (int(d.Weekday()) - int(c.weeklyResetWeekday) + daysPerWeek) % daysPerWeek
	nextWeekStart := d.AddDate(0, 0, daysPerWeek-delta)
	return time.Date(
		nextWeekStart.Year(),
		nextWeekStart.Month(),
		nextWeekStart.Day(),
		c.dailyResetHour,
		c.dailyResetMinute,
		0,
		0,
		c.loc,
	)
}
