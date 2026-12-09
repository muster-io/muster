// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import "slices"

// The loudness of the rows of the lifecycle event tables on a Route (C-36.FR-2 to FR-4, ADR-0005). Table keeps the
// loudness and Mentions of L1 as the default of every row: what a Route that lists all seven Loud events records, and
// what every row that no Loud event governs records on any Route. The rows below are listed once: those that a Loud
// event of the Route (route.loud_events) governs, the rows about the Owner among them, and the Loud rows that stay Loud
// on every Route. A Quiet row of Table is Quiet on every Route, as a Route only makes rows Quiet; every Loud row of
// Table is in exactly one of the three lists, so a new Loud lifecycle event must say which it is (loudness_test.go).

// loudSettings are the Loud events of the Alert Group's Route (route.loud_events, C-36.FR-1) as a change read them in
// its transaction: names of the MentionEvent schema. A nil *loudSettings is the sentinel "never read", which lists
// every Loud event, the table of L1; a read Route with no Loud event is a non-nil value whose events are empty, which
// lists none. Unlike delivery's lists, which takes the Route's list itself, a nil here does not mean "none".
type loudSettings struct {
	events []string
}

// loudOf are the settings of a Route whose loud_events are events; nil or empty events list no Loud event.
func loudOf(events []string) *loudSettings {
	return &loudSettings{events: events}
}

// lists reports whether the Route lists the Loud event m. Settings never read (nil) list every one, the table of L1:
// the dispatcher reads them before it records a row they govern (dispatcher.loudness), so only rows no Loud event
// governs are recorded without them.
func (l *loudSettings) lists(m Mention) bool {
	return l == nil || slices.Contains(l.events, string(m))
}

// rowCase is a row of Table as the Loud events see it: its event and variant and, where one row stands for two cases
// that they treat apart, which one: what an urgency_raised that removes something removes, a Snooze or the
// acknowledgement (the status it leaves), and what a notices_missed stands for, ack timeout notices or Reminders (the
// Mention of those notices).
type rowCase struct {
	Event   Event
	Variant Variant
	Of      string
}

// The cases of the rows that stand for two.
const (
	caseSnooze          = string(StatusSnoozed)
	caseAcknowledgement = string(StatusAcknowledged)
	caseAckTimeouts     = string(MentionAckTimeout)
	caseReminders       = string(MentionOwner)
)

// casesOf are the cases of a row of Table: two for urgency_raised (removes) and notices_missed, one otherwise.
func casesOf(r Row) []rowCase {
	switch {
	case r.Event == EventUrgencyRaised && r.Variant == VariantRemoves:
		return []rowCase{{r.Event, r.Variant, caseSnooze}, {r.Event, r.Variant, caseAcknowledgement}}
	case r.Event == EventNoticesMissed:
		return []rowCase{{r.Event, r.Variant, caseAckTimeouts}, {r.Event, r.Variant, caseReminders}}
	}
	return []rowCase{{Event: r.Event, Variant: r.Variant}}
}

// caseOf is the case of the entry e of the row r.
func caseOf(r Row, e entry) rowCase {
	c := rowCase{Event: r.Event, Variant: r.Variant}
	switch {
	case r.Event == EventUrgencyRaised && r.Variant == VariantRemoves:
		c.Of = string(e.From)
	case r.Event == EventNoticesMissed && len(e.Mentions) > 0:
		c.Of = string(e.Mentions[0])
	}
	return c
}

// governed is a case of a row and the Loud event that governs it.
type governed struct {
	rowCase
	By Mention
}

// governedRows are the rows of C-36.FR-2 that a Loud event governs: as Table says where the Route lists the event,
// Quiet without Mentions where it does not (C-36.FR-3). urgency_raised governed here is the one that ends a Snooze;
// notices_missed the one that stands for ack timeout notices.
var governedRows = []governed{
	{rowCase{EventCreated, VariantAny, ""}, MentionNewAlertGroup},
	{rowCase{EventDestinationJoined, VariantFiring, ""}, MentionNewAlertGroup},
	{rowCase{EventAlertsAdded, VariantFiring, ""}, MentionNewAlerts},
	{rowCase{EventReopened, VariantFiring, ""}, MentionReopen},
	{rowCase{EventAckTimeout, VariantAny, ""}, MentionAckTimeout},
	{rowCase{EventNoticesMissed, VariantAny, caseAckTimeouts}, MentionAckTimeout},
	{rowCase{EventSnoozeEnded, VariantAny, ""}, MentionSnoozeEnded},
	{rowCase{EventUrgencyRaised, VariantRemoves, caseSnooze}, MentionRiseToUrgent},
}

// ownerRows are the rows about the Owner of C-36.FR-2, which mention the Owner because they end or return their
// acknowledgement: Loud with the Mention owner on every Route, their Loud event deciding only whether the
// Destinations' entries for it are mentioned too (ADR-0004, C-28.FR-4); a Reopen into acknowledged mentions only the
// Owner either way. The alerts_added that removes the acknowledgement is one of them, with new_alerts (C-36.FR-6).
var ownerRows = []governed{
	{rowCase{EventReopened, VariantAcknowledged, ""}, MentionReopen},
	{rowCase{EventUrgencyRaised, VariantRemoves, caseAcknowledgement}, MentionRiseToUrgent},
	{rowCase{EventAlertsAdded, VariantRemoves, ""}, MentionNewAlerts},
}

// alwaysLoudRows are the Loud rows that no Loud event governs, Loud with the Mentions of Table on every Route
// (C-36.FR-2): each is about one person, or comes from an Escalation chain that the Route or a Team names on purpose;
// the maintenance_ended of a firing Alert Group that nobody owns is Loud with the Mentions of a new Alert Group whatever
// released it, a change of configuration included, by the rule of C-34.FR-13 (ADR-0018 as amended).
var alwaysLoudRows = []rowCase{
	{EventTakeover, VariantAny, ""},
	{EventReminder, VariantAny, ""},
	{EventAutoUnacknowledged, VariantAny, ""},
	{EventUnacknowledged, VariantOwnerReleased, ""},
	{EventNoticesMissed, VariantAny, caseReminders},
	{EventPaged, VariantAny, ""},
	{EventMaintenanceEnded, VariantFiring, ""},
}

// governedBy is the Loud event that governs the case c in list, false when it governs none there.
func governedBy(list []governed, c rowCase) (Mention, bool) {
	for _, g := range list {
		if g.rowCase == c {
			return g.By, true
		}
	}
	return "", false
}

// governs reports whether a Loud event governs the entry e, whose loudness then needs the Route's Loud events.
func governs(e entry) bool {
	if e.Note != nil || e.Event == "" {
		return false
	}
	c := caseOf(rowOf(e.Event, e.Variant), e)
	_, plain := governedBy(governedRows, c)
	_, owner := governedBy(ownerRows, c)
	return plain || owner
}

// loudnessFor is the loudness and Mentions that the entry e of the row r is recorded with on an Alert Group that is
// attached, or not, and whose Route has the Loud events loud, in this order: every lifecycle event recorded on an
// attached Alert Group is Quiet without Mentions, the Owner's included, whatever its row and the Route's Loud events
// say, destination_joined included (C-37.FR-7, reference.md Loud and Quiet); any other is loudnessOf's.
func loudnessFor(r Row, e entry, loud *loudSettings, attached bool) (Loudness, []Mention) {
	if attached {
		return Quiet, nil
	}
	return loudnessOf(r, e, loud)
}

// loudnessOf is the loudness and Mentions that the entry e of the row r is recorded with on a Route whose Loud events
// are loud (C-36.FR-2, FR-3): those of Table — for a notices_missed, the Mentions of the notices it stands for — where
// no Loud event governs the row or the Route lists the one that does; Quiet without Mentions for a governed row whose
// Loud event the Route does not list; and for a row about the Owner whose Loud event it does not list, Loud with its
// Mentions but that Loud event's, the Owner's alone.
func loudnessOf(r Row, e entry, loud *loudSettings) (Loudness, []Mention) {
	ms := r.Mentions
	if r.Event == EventNoticesMissed {
		ms = e.Mentions
	}
	c := caseOf(r, e)
	if by, ok := governedBy(governedRows, c); ok && !loud.lists(by) {
		return Quiet, nil
	}
	if by, ok := governedBy(ownerRows, c); ok && !loud.lists(by) {
		return r.Loudness, slices.DeleteFunc(slices.Clone(ms), func(m Mention) bool { return m == by })
	}
	return r.Loudness, ms
}
