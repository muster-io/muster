// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package maintenance

import (
	"fmt"
	"time"
)

// Limits is maintenance.limits (P-92): how long a window lasts at most and how far ahead of now it starts at most.
type Limits struct {
	MaxLength time.Duration
	MaxAhead  time.Duration
}

// DefaultLimits are the built-in maintenance.limits: a window lasts at most 7 days and starts at most 90 days ahead.
var DefaultLimits = Limits{MaxLength: 7 * 24 * time.Hour, MaxAhead: 90 * 24 * time.Hour}

// StartGrace is maintenance.start_grace: how far before the business clock's now a start is taken as "from now", the
// time it takes to fill the form: such a window starts at the second it was opened, and an earlier start is a planned start in the past.
const StartGrace = 5 * time.Minute

// start is the start of a window that is opened from now or planned at the business clock's now: for a start within
// StartGrace before it or later up to now, the window opens now and starts at the second it was opened, now truncated
// to the second, so that a client that sends back the start it read, in RFC 3339 without fractions, sends the same
// instant; the start itself when it is later. A planned start in the past or further ahead than MaxAhead is an
// out_of_range FieldError at /start. The end is judged from the start this returns.
func (l Limits) start(start, now time.Time) (time.Time, error) {
	switch {
	case start.Before(now.Add(-StartGrace)):
		return time.Time{}, &FieldError{Pointer: "/start", Code: CodeOutOfRange,
			Detail: "A planned start may not be in the past."}
	case !start.After(now):
		return now.Truncate(time.Second), nil
	case start.Sub(now) > l.MaxAhead:
		return time.Time{}, &FieldError{Pointer: "/start", Code: CodeOutOfRange,
			Detail: fmt.Sprintf("A Maintenance window starts at most %s ahead.", days(l.MaxAhead))}
	}
	return start, nil
}

// end checks the end of a window that starts at start, at the business clock's now: it is after the start and after
// now, and at most MaxLength after the start, or it is an out_of_range FieldError at /end.
func (l Limits) end(start, end, now time.Time) error {
	switch {
	case !end.After(start):
		return &FieldError{Pointer: "/end", Code: CodeOutOfRange, Detail: "The end is not after the start."}
	case !end.After(now):
		return &FieldError{Pointer: "/end", Code: CodeOutOfRange,
			Detail: "A Maintenance window may not end in the past; close it to end it now."}
	case end.Sub(start) > l.MaxLength:
		return &FieldError{Pointer: "/end", Code: CodeOutOfRange,
			Detail: fmt.Sprintf("A Maintenance window lasts at most %s.", days(l.MaxLength))}
	}
	return nil
}

// days names a whole number of days, or else hours, for a detail.
func days(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		if n := int(d / (24 * time.Hour)); n != 1 {
			return fmt.Sprintf("%d days", n)
		}
		return "1 day"
	}
	return d.String()
}
