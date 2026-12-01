// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package maintenance

import (
	"errors"
	"testing"
	"time"
)

// TestLimitsOfTheStart is maintenance.limits (P-92) and C-34.FR-3 for the start: a start up to StartGrace before now
// opens the window from now, at now; an earlier one is a planned start in the past; a later one plans it, at most 90
// days ahead.
func TestLimitsOfTheStart(t *testing.T) {
	day := 24 * time.Hour
	for _, c := range []struct {
		name  string
		start time.Time
		want  time.Time
		error bool
	}{
		{"now", t0, t0, false},
		{"a minute ago, from now", t0.Add(-time.Minute), t0, false},
		{"at the grace", t0.Add(-StartGrace), t0, false},
		{"before the grace", t0.Add(-StartGrace - time.Microsecond), time.Time{}, true},
		{"a second ahead", t0.Add(time.Second), t0.Add(time.Second), false},
		{"90 days ahead", t0.Add(90 * day), t0.Add(90 * day), false},
		{"over 90 days ahead", t0.Add(90*day + time.Microsecond), time.Time{}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := DefaultLimits.start(c.start, t0)
			if c.error {
				fieldError(t, err, "/start", CodeOutOfRange)
				return
			}
			if err != nil || !got.Equal(c.want) {
				t.Errorf("start %s = %s, %v; want %s", c.start, got, err, c.want)
			}
		})
	}
}

// TestLimitsOfTheStartFromNowIsAWholeSecond: at a now with a fraction of a second, a start within StartGrace before it,
// or at it, opens the window at the second it was opened, which is not after now and within the grace; a later start
// keeps its fraction.
func TestLimitsOfTheStartFromNowIsAWholeSecond(t *testing.T) {
	now := t0.Add(1500*time.Millisecond + 250*time.Microsecond)
	for _, start := range []time.Time{now, now.Add(-time.Minute), now.Add(-StartGrace), t0.Add(time.Second)} {
		got, err := DefaultLimits.start(start, now)
		if err != nil || !got.Equal(t0.Add(time.Second)) || got.Nanosecond() != 0 {
			t.Errorf("start %s at %s = %s, %v; want %s", start.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
				got.Format(time.RFC3339Nano), err, t0.Add(time.Second))
		}
	}
	if got, err := DefaultLimits.start(now.Add(time.Millisecond), now); err != nil ||
		!got.Equal(now.Add(time.Millisecond)) {
		t.Errorf("a planned start a millisecond ahead = %s, %v", got.Format(time.RFC3339Nano), err)
	}
	// The end is judged from the whole-second start: 7 days from it is allowed, a microsecond more is not.
	if err := DefaultLimits.end(t0.Add(time.Second), t0.Add(time.Second+7*24*time.Hour), now); err != nil {
		t.Errorf("7 days from the second it was opened: %v", err)
	}
	fieldError(t, DefaultLimits.end(t0.Add(time.Second), t0.Add(time.Second+7*24*time.Hour+time.Microsecond), now),
		"/end", CodeOutOfRange)
}

// TestLimitsOfTheEnd is maintenance.limits (P-92) and C-34.FR-3 for the end: after the start and after now, and at
// most 7 days after the start.
func TestLimitsOfTheEnd(t *testing.T) {
	week := 7 * 24 * time.Hour
	for _, c := range []struct {
		name       string
		start, end time.Time
		ok         bool
	}{
		{"30 minutes", t0, t0.Add(30 * time.Minute), true},
		{"7 days", t0, t0.Add(week), true},
		{"7 days planned", t0.Add(time.Hour), t0.Add(time.Hour + week), true},
		{"over 7 days", t0, t0.Add(week + time.Microsecond), false},
		{"at the start", t0.Add(time.Hour), t0.Add(time.Hour), false},
		{"before the start", t0.Add(time.Hour), t0.Add(time.Minute), false},
		{"at now, of an active window", t0.Add(-time.Hour), t0, false},
		{"after now, of an active window", t0.Add(-time.Hour), t0.Add(time.Microsecond), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := DefaultLimits.end(c.start, c.end, t0)
			if c.ok && err != nil {
				t.Errorf("refused: %v", err)
			}
			if !c.ok {
				fieldError(t, err, "/end", CodeOutOfRange)
			}
		})
	}
}

// TestLimitsDetails: the details name the limits in days.
func TestLimitsDetails(t *testing.T) {
	l := Limits{MaxLength: 24 * time.Hour, MaxAhead: 36 * time.Hour}
	detail := func(err error) string {
		if f, ok := errors.AsType[*FieldError](err); ok {
			return f.Detail
		}
		return ""
	}
	_, err := l.start(t0.Add(37*time.Hour), t0)
	if got := detail(err); got != "A Maintenance window starts at most 36h0m0s ahead." {
		t.Errorf("start: %q", got)
	}
	if got := detail(l.end(t0, t0.Add(25*time.Hour), t0)); got != "A Maintenance window lasts at most 1 day." {
		t.Errorf("end: %q", got)
	}
	if got := detail(DefaultLimits.end(t0, t0.Add(8*24*time.Hour), t0)); got !=
		"A Maintenance window lasts at most 7 days." {
		t.Errorf("end: %q", got)
	}
}
