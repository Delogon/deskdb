package jobs

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule says when a recurring job runs. Times are in UTC unless the
// schedule was parsed with ParseScheduleIn.
type Schedule interface {
	// Next returns the first run strictly after t.
	Next(t time.Time) time.Time
}

// ParseSchedule reads a five-field cron expression ("minute hour
// day-of-month month day-of-week") or one of the shorthands @hourly, @daily,
// @weekly, @monthly and "@every <duration>". Fields accept *, numbers,
// ranges (1-5), lists (1,15) and steps (*/10, 0-30/5). Day of week runs from
// 0 (Sunday) to 6; 7 is Sunday too. As in classic cron, when both the day of
// the month and the day of the week are restricted, either one matching is
// enough.
func ParseSchedule(spec string) (Schedule, error) {
	return ParseScheduleIn(spec, time.UTC)
}

// ParseScheduleIn is ParseSchedule with the cron fields read as wall-clock
// time in loc, so "0 9 * * 1-5" means nine in the morning there, summer and
// winter. A time that the change to summer time skips does not happen that
// day, so it does not run; a time that the change back repeats runs once. "@every"
// intervals do not depend on loc.
func ParseScheduleIn(spec string, loc *time.Location) (Schedule, error) {
	if loc == nil {
		loc = time.UTC
	}
	spec = strings.TrimSpace(spec)
	switch spec {
	case "@hourly":
		spec = "0 * * * *"
	case "@daily", "@midnight":
		spec = "0 0 * * *"
	case "@weekly":
		spec = "0 0 * * 0"
	case "@monthly":
		spec = "0 0 1 * *"
	}
	if rest, ok := strings.CutPrefix(spec, "@every "); ok {
		d, err := time.ParseDuration(strings.TrimSpace(rest))
		if err != nil || d < time.Second {
			return nil, fmt.Errorf("schedule %q: @every needs a duration of at least 1s", spec)
		}
		return every(d), nil
	}

	fields := strings.Fields(spec)
	if len(fields) != 5 {
		return nil, fmt.Errorf("schedule %q: want five fields: minute hour day-of-month month day-of-week", spec)
	}
	c := cron{loc: loc}
	var err error
	if c.minute, err = parseField(fields[0], 0, 59); err != nil {
		return nil, fmt.Errorf("schedule %q: minute: %w", spec, err)
	}
	if c.hour, err = parseField(fields[1], 0, 23); err != nil {
		return nil, fmt.Errorf("schedule %q: hour: %w", spec, err)
	}
	if c.dom, err = parseField(fields[2], 1, 31); err != nil {
		return nil, fmt.Errorf("schedule %q: day of month: %w", spec, err)
	}
	if c.month, err = parseField(fields[3], 1, 12); err != nil {
		return nil, fmt.Errorf("schedule %q: month: %w", spec, err)
	}
	if c.dow, err = parseField(fields[4], 0, 7); err != nil {
		return nil, fmt.Errorf("schedule %q: day of week: %w", spec, err)
	}
	if c.dow&(1<<7) != 0 {
		c.dow |= 1 << 0
	}
	c.domAny = fields[2] == "*"
	c.dowAny = fields[4] == "*"
	return c, nil
}

type every time.Duration

// Next aligns runs to multiples of the interval since the Unix epoch, so
// they do not drift with the moment the schedule was registered.
func (e every) Next(t time.Time) time.Time {
	d := time.Duration(e)
	return t.UTC().Truncate(d).Add(d)
}

type cron struct {
	minute, hour, dom, month, dow uint64
	domAny, dowAny                bool
	// loc is the time zone the fields are read in.
	loc *time.Location
}

func (c cron) Next(t time.Time) time.Time {
	loc := c.loc
	if loc == nil {
		loc = time.UTC
	}
	// Every zone's offset is a whole number of minutes, so truncating the
	// instant truncates the wall clock too.
	t = t.In(loc).Truncate(time.Minute).Add(time.Minute)
	// Every valid expression matches within a few years; 8 covers the rarest
	// case, February 29th on a given weekday.
	limit := t.AddDate(8, 0, 0)
	// jump moves to a later wall-clock time. Around a change of the clocks
	// the wall clock can land on or before where it was, so it always moves
	// on by at least a minute.
	jump := func(to time.Time) time.Time {
		if !to.After(t) {
			return t.Add(time.Minute)
		}
		return to
	}
	for t.Before(limit) {
		if c.month&(bit(int(t.Month()))) == 0 {
			t = jump(time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc))
			continue
		}
		if !c.dayMatches(t) {
			t = jump(time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc))
			continue
		}
		if c.hour&(bit(t.Hour())) == 0 {
			t = jump(time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc))
			continue
		}
		if c.minute&(bit(t.Minute())) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		if repeated(t) {
			// The clocks went back and this wall-clock time already ran.
			t = t.Add(time.Minute)
			continue
		}
		return t.UTC()
	}
	// An impossible date such as February 30th never runs.
	return time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
}

// repeated reports whether the wall-clock time of t already happened an hour
// earlier, as it does once a year where the clocks go back.
func repeated(t time.Time) bool {
	before := t.Add(-time.Hour)
	return before.Day() == t.Day() && before.Hour() == t.Hour() && before.Minute() == t.Minute()
}

func (c cron) dayMatches(t time.Time) bool {
	dom := c.dom&(bit(t.Day())) != 0
	dow := c.dow&(bit(int(t.Weekday()))) != 0
	switch {
	case c.domAny && c.dowAny:
		return true
	case c.domAny:
		return dow
	case c.dowAny:
		return dom
	default:
		return dom || dow
	}
}

// bit is the set bit for one value of a field.
func bit(v int) uint64 { return 1 << v }

func parseField(field string, lo, hi int) (uint64, error) {
	var bits uint64
	for part := range strings.SplitSeq(field, ",") {
		rangePart, stepPart, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepPart)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("bad step in %q", part)
			}
			step = n
		}
		from, to := lo, hi
		switch {
		case rangePart == "*":
		case strings.Contains(rangePart, "-"):
			a, b, _ := strings.Cut(rangePart, "-")
			var err1, err2 error
			from, err1 = strconv.Atoi(a)
			to, err2 = strconv.Atoi(b)
			if err1 != nil || err2 != nil || from > to {
				return 0, fmt.Errorf("bad range %q", part)
			}
		default:
			n, err := strconv.Atoi(rangePart)
			if err != nil {
				return 0, fmt.Errorf("bad value %q", part)
			}
			from = n
			if hasStep {
				to = hi
			} else {
				to = n
			}
		}
		if from < lo || to > hi {
			return 0, fmt.Errorf("%q is outside %d-%d", part, lo, hi)
		}
		for v := from; v <= to; v += step {
			bits |= bit(v)
		}
	}
	return bits, nil
}
