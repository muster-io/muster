// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
)

// without are the seven Loud events but m: a Route on which only that event is Quiet.
func without(m Mention) []string {
	return slices.DeleteFunc(slices.Clone(allLoud), func(e string) bool { return e == string(m) })
}

// only is the entry of g of the event, which the change made exactly once.
func (h *harness) only(t *testing.T, g *dbgen.LockGroupsRow, event Event) *fakeEntry {
	t.Helper()
	var matching []*fakeEntry
	for _, e := range h.entriesOf(g) {
		if e.Event.String == string(event) {
			matching = append(matching, e)
		}
	}
	if len(matching) != 1 {
		t.Fatalf("%d %s entries in %v", len(matching), event, h.events(g))
	}
	return matching[0]
}

// loudnessCase is a row of C-36.FR-2 made through the dispatcher: its event, the Loud event that governs it (none for
// a row that stays Loud on every Route), whether it is about the Owner, its Mentions as Table gives them, and run,
// which makes it on the Route db.
type loudnessCase struct {
	name     string
	event    Event
	by       Mention
	owner    bool
	mentions []string
	run      func(t *testing.T, h *harness) *dbgen.LockGroupsRow
}

// ackAt fires the ack_timeout timer of a firing Alert Group published at t0 at the offset at.
func ackAt(at time.Duration) func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
	return func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
		h.paging()
		g := h.firing(t, "x")
		h.publish(t, g, t0)
		h.clock.Set(t0.Add(at))
		h.fire(t, g, TimerAckTimeout)
		return g
	}
}

// reminded acknowledges a published Alert Group as Bob at t0 and runs its timers until the offset until, its Reminders
// reaching their Destinations; collapse fires its reminder timer at 13 hours instead, for a notices_missed.
func reminded(until time.Duration, collapse bool) func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
	return func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
		var asked []int64
		h.people()
		h.paging()
		h.db.routes[2].timers.AutoUnacknowledge = true
		h.svc.SetReminderReached(reachedAll(&asked))
		g := h.acknowledgedBy(t, bob, "x")
		if collapse {
			h.clock.Set(t0.Add(until))
			h.fire(t, g, TimerReminder)
			return g
		}
		h.runUntil(t, g, t0.Add(until))
		return g
	}
}

// loudnessCases are every row of C-36.FR-2: the governed rows, the rows about the Owner and the rows that stay Loud.
var loudnessCases = []loudnessCase{
	{"created", EventCreated, MentionNewAlertGroup, false, []string{"new_alert_group"},
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow { return h.firing(t, "x") }},
	{"destination joined while firing", EventDestinationJoined, MentionNewAlertGroup, false,
		[]string{"new_alert_group"}, func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			h.withReach()
			a := h.teamAlert("x", "", byLabel(payments))
			h.changes(t, ingest.ChangeFired, a)
			g := h.groupOf(t, a)
			h.published(g, destNotice)
			h.clock.Advance(time.Minute)
			h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
			return g
		}},
	{"alerts added while firing", EventAlertsAdded, MentionNewAlerts, false, []string{"new_alerts"},
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow { return h.join(t, nil) }},
	{"reopened into firing", EventReopened, MentionReopen, false, []string{"reopen"},
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow { return h.reopen(t, nil) }},
	{"ack timeout notice", EventAckTimeout, MentionAckTimeout, false, []string{"ack_timeout"}, ackAt(15 * time.Minute)},
	{"notices missed for ack timeout notices", EventNoticesMissed, MentionAckTimeout, false, []string{"ack_timeout"},
		ackAt(time.Hour)},
	{"snooze ended", EventSnoozeEnded, MentionSnoozeEnded, false, []string{"snooze_ended"},
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			g := h.join(t, func(g *dbgen.LockGroupsRow) { h.snooze(g, t0.Add(time.Hour), false) })
			h.clock.Advance(time.Hour)
			h.fire(t, g, TimerSnoozeEnd)
			return g
		}},
	{"urgency raised, ending the snooze", EventUrgencyRaised, MentionRiseToUrgent, false,
		[]string{"owner", "rise_to_urgent"}, func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			return h.rise(t, func(g *dbgen.LockGroupsRow) { h.snooze(g, t0.Add(time.Hour), false) })
		}},
	{"reopened into acknowledged", EventReopened, MentionReopen, true, []string{"owner"},
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			return h.reopen(t, func(g *dbgen.LockGroupsRow) { h.acknowledge(g) })
		}},
	{"urgency raised, removing the acknowledgement", EventUrgencyRaised, MentionRiseToUrgent, true,
		[]string{"owner", "rise_to_urgent"}, func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			return h.rise(t, func(g *dbgen.LockGroupsRow) { h.acknowledge(g) })
		}},
	{"alerts added, removing the acknowledgement", EventAlertsAdded, MentionNewAlerts, true,
		[]string{"owner", "new_alerts"}, func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			h.db.routes[2].NewAlertsRemoveAck = true
			return h.join(t, func(g *dbgen.LockGroupsRow) { h.acknowledge(g) })
		}},
	{"takeover", EventTakeover, "", false, []string{"previous_owner"},
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			h.people()
			g := h.firing(t, "x")
			h.acknowledge(g)
			h.clock.Advance(time.Minute)
			if _, err := h.do(bob, CommandAcknowledge, g); err != nil {
				t.Fatal(err)
			}
			return g
		}},
	{"reminder", EventReminder, "", false, []string{"owner"}, reminded(4*time.Hour, false)},
	{"auto-unacknowledged", EventAutoUnacknowledged, "", false, []string{"owner"}, reminded(28*time.Hour, false)},
	{"notices missed for reminders", EventNoticesMissed, "", false, []string{"owner"}, reminded(13*time.Hour, true)},
	{"unacknowledged, its owner disabled", EventUnacknowledged, "", false, nil,
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			g := h.firing(t, "x")
			h.acknowledge(g)
			h.clock.Advance(time.Minute)
			if _, err := h.svc.ReleaseOwner(t.Context(), nil, owner, ReasonOwnerDisabled); err != nil {
				t.Fatal(err)
			}
			return g
		}},
	{"paged by mention", EventPaged, "", false, []string{"paged"},
		func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			h.people()
			h.svc.SetPageTargets(&fakeTargets{targets: []PageTarget{{DestinationID: 11, Linked: []int64{owner}}}})
			return h.chainStep(t, ChainProgress{Pages: []StepPage{{ChainEntry: ChainEntry{Run: runID, Step: 1},
				People: []int64{owner}, Importance: "normal"}}})
		}},
}

// TestLoudEventsGovernTheRows is C-36.AC-3, C-36.FR-2 and C-36.FR-3, table-driven over every row of C-36.FR-2 made
// through the dispatcher: with its Loud event off the Route, a governed row is recorded Quiet without Mentions and a
// row about the Owner Loud with only owner; with it on, and on a Route with all seven, as the lifecycle event tables
// say; takeover, reminder, auto_unacknowledged, unacknowledged for a disabled Owner, notices_missed for Reminders and
// paged by Mention stay Loud with their Mentions on a Route that lists no Loud event. The re-render step gets each
// event with the loudness and Mentions of its entry.
func TestLoudEventsGovernTheRows(t *testing.T) {
	type setting struct {
		name string
		loud func(c loudnessCase) []string
		// quiet says whether the row is then recorded without its Loud event.
		quiet bool
	}
	settings := []setting{
		{"all seven", func(loudnessCase) []string { return slices.Clone(allLoud) }, false},
		{"its loud event on", func(c loudnessCase) []string {
			if c.by == "" {
				return []string{}
			}
			return []string{string(c.by)}
		}, false},
		{"its loud event off", func(c loudnessCase) []string { return without(c.by) }, true},
		{"none", func(loudnessCase) []string { return []string{} }, true},
	}
	for _, c := range loudnessCases {
		for _, s := range settings {
			t.Run(c.name+"/"+s.name, func(t *testing.T) {
				h := newHarness(t)
				h.db.routes[2].LoudEvents = s.loud(c)
				var rendered []Recorded
				h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
					rendered = append(rendered, r.Events...)
					return nil
				})
				g := c.run(t, h)
				e := h.only(t, g, c.event)
				loudness, mentions := Loud, c.mentions
				switch {
				case !s.quiet || c.by == "":
				case c.owner:
					mentions = slices.DeleteFunc(slices.Clone(mentions), func(m string) bool { return m == string(c.by) })
				default:
					loudness, mentions = Quiet, nil
				}
				if mentions == nil {
					mentions = []string{}
				}
				if e.Loudness.String != string(loudness) || !slices.Equal(e.Mentions, mentions) {
					t.Errorf("%s %v, want %s %v", e.Loudness.String, e.Mentions, loudness, mentions)
				}
				i := slices.IndexFunc(rendered, func(r Recorded) bool { return r.Seq == e.EventSeq.Int64 })
				if i < 0 {
					t.Fatalf("no rendering of seq %d in %+v", e.EventSeq.Int64, rendered)
				}
				var got []string
				for _, m := range rendered[i].Mentions {
					got = append(got, string(m))
				}
				if rendered[i].Loudness != loudness || !slices.Equal(orEmpty(got), mentions) {
					t.Errorf("rendered %+v, want %s %v", rendered[i], loudness, mentions)
				}
			})
		}
	}
}

// TestQuietOnAnInformationalRoute is C-36.AC-2 and C-36.FR-3 in the dispatcher: on a Route whose loud_events is
// [new_alert_group], a new Alert Group records created Loud with new_alert_group, a new Alert joining it while it is
// firing records alerts_added Quiet without Mentions, a Reopen into firing is Quiet and a Reopen into acknowledged is
// Loud with owner alone; the rows of a Route that lists them all are those of L1.
func TestQuietOnAnInformationalRoute(t *testing.T) {
	h := newHarness(t)
	h.db.routes[2].LoudEvents = []string{"new_alert_group"}
	g := h.join(t, nil)
	var got []string
	for _, e := range h.entriesOf(g) {
		got = append(got, e.Event.String+"/"+e.Loudness.String+"/"+strings.Join(e.Mentions, ","))
	}
	if want := []string{"created/loud/new_alert_group", "alerts_added/quiet/"}; !slices.Equal(got, want) {
		t.Errorf("entries %v, want %v", got, want)
	}
	h = newHarness(t)
	h.db.routes[2].LoudEvents = []string{"new_alert_group"}
	firing := h.reopen(t, nil)
	if e := h.only(t, firing, EventReopened); e.Loudness.String != "quiet" || len(e.Mentions) != 0 {
		t.Errorf("reopened into firing %+v", e.InsertTimelineEntryParams)
	}
	h = newHarness(t)
	h.db.routes[2].LoudEvents = []string{"new_alert_group"}
	acked := h.reopen(t, func(g *dbgen.LockGroupsRow) { h.acknowledge(g) })
	if e := h.only(t, acked, EventReopened); e.Loudness.String != "loud" || !slices.Equal(e.Mentions,
		[]string{"owner"}) {
		t.Errorf("reopened into acknowledged %+v", e.InsertTimelineEntryParams)
	}
}

// TestLoudnessAtRecording is C-36.FR-4 and C-36.AC-4 in the dispatcher: the loudness is decided when an entry is
// recorded, from the Route's settings at that moment. A Reopen into firing recorded while the Route lists reopen stays
// Loud after the Route drops it; the next Reopen into firing is Quiet; listing it again makes the one after Loud.
func TestLoudnessAtRecording(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	cycle := func() {
		h.clock.Advance(time.Minute)
		h.resolve(t, a)
		h.clock.Advance(2 * time.Minute)
		h.refire(t, a)
	}
	cycle()
	h.db.routes[2].LoudEvents = without(MentionReopen)
	cycle()
	h.db.routes[2].LoudEvents = slices.Clone(allLoud)
	cycle()
	var got []string
	for _, e := range h.entriesOf(g) {
		if e.Event.String == string(EventReopened) {
			got = append(got, e.Loudness.String+"/"+strings.Join(e.Mentions, ","))
		}
	}
	if want := []string{"loud/reopen", "quiet/", "loud/reopen"}; !slices.Equal(got, want) {
		t.Errorf("reopens %v, want %v", got, want)
	}
}

// quietRoute is a harness whose Route db lists no Loud event and whose log lines name Routes without reading them, so
// that every read of the Route's policy it counts is one of grouping or of the loudness.
func quietRoute(t *testing.T) *harness {
	h := newHarness(t)
	h.db.routes[2].LoudEvents = []string{}
	h.svc.d.routeIDs = func(context.Context, Queries, int64) (string, error) { return "RTDBAAAAAAAAAA", nil }
	return h
}

// TestLoudnessReads is NFR-2 and C-36.FR-4 for the reads of the settings: grouping records the rows it governs —
// created, alerts_added, reopened, urgency_raised — with the Loud events it read with the Route's policy, without
// another query; the ack timeout with those of the timer policy it reads when it fires; a change that records a
// governed row without having read them — the end of a Snooze — reads the Route's once, and a failure of that read is
// returned; a change that records no governed row reads none.
func TestLoudnessReads(t *testing.T) {
	t.Run("grouping", func(t *testing.T) {
		h := quietRoute(t)
		a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
		snapshot := func(kind ingest.ChangeKind, ids ...int64) {
			t.Helper()
			h.clock.Advance(time.Minute)
			before := h.db.calls["GetRoutePolicy"]
			h.changes(t, kind, ids...)
			if n := h.db.calls["GetRoutePolicy"] - before; n != 0 {
				t.Errorf("%s read the route policy %d times", kind, n)
			}
		}
		snapshot(ingest.ChangeFired, a)
		g := h.groupOf(t, a)
		b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
		snapshot(ingest.ChangeFired, b)
		h.resolve(t, a, b)
		h.clock.Advance(time.Minute)
		h.db.alerts[a].Status = "firing"
		h.db.alerts[a].Episode++
		snapshot(ingest.ChangeFired, a)
		h.snooze(g, t0.Add(time.Hour), false)
		snapshot(ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x",
			"n": "3"}))
		want := []string{"created", "alerts_added", "resolved", "reopened", "alerts_added", "urgency_raised"}
		var got []string
		for _, e := range h.entriesOf(g) {
			got = append(got, e.Event.String)
			if e.Loudness.String != "quiet" {
				t.Errorf("%s is %s", e.Event.String, e.Loudness.String)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("entries %v, want %v", got, want)
		}
	})
	t.Run("new alerts that remove the acknowledgement", func(t *testing.T) {
		// The setting comes with the Route's policy that grouping reads, as the Loud events do (C-36.FR-6).
		h := quietRoute(t)
		h.db.routes[2].NewAlertsRemoveAck = true
		var before int
		g := h.join(t, func(g *dbgen.LockGroupsRow) {
			h.acknowledge(g)
			before = h.db.calls["GetRoutePolicy"]
		})
		if n := h.db.calls["GetRoutePolicy"] - before; n != 0 || g.Status != "firing" {
			t.Errorf("the removal read the route policy %d times, %s", n, g.Status)
		}
		if e := h.only(t, g, EventAlertsAdded); e.Loudness.String != "loud" || !slices.Equal(e.Mentions,
			[]string{"owner"}) {
			t.Errorf("alerts_added %+v", e.InsertTimelineEntryParams)
		}
	})
	t.Run("ack timeout", func(t *testing.T) {
		h := quietRoute(t)
		g := ackAt(15*time.Minute)(t, h)
		if n := h.db.calls["GetRoutePolicy"]; n != 0 {
			t.Errorf("the ack timeout read the route policy %d times", n)
		}
		if e := h.only(t, g, EventAckTimeout); e.Loudness.String != "quiet" {
			t.Errorf("ack_timeout %+v", e.InsertTimelineEntryParams)
		}
	})
	t.Run("the end of a snooze", func(t *testing.T) {
		h := quietRoute(t)
		g := h.join(t, func(g *dbgen.LockGroupsRow) { h.snooze(g, t0.Add(time.Hour), false) })
		h.clock.Advance(time.Hour)
		before := h.db.calls["GetRoutePolicy"]
		h.fire(t, g, TimerSnoozeEnd)
		if n := h.db.calls["GetRoutePolicy"] - before; n != 1 {
			t.Errorf("the end of a snooze read the route policy %d times", n)
		}
		if e := h.only(t, g, EventSnoozeEnded); e.Loudness.String != "quiet" || len(e.Mentions) != 0 {
			t.Errorf("snooze_ended %+v", e.InsertTimelineEntryParams)
		}
	})
	t.Run("a failed read", func(t *testing.T) {
		h := newHarness(t)
		g := h.join(t, func(g *dbgen.LockGroupsRow) { h.snooze(g, t0.Add(time.Hour), false) })
		h.clock.Advance(time.Hour)
		h.db.fail["GetRoutePolicy"] = errBoom
		if _, err := h.svc.EndSnooze(t.Context(), nil, g.ID); err == nil ||
			!strings.Contains(err.Error(), "read the loud events of the route") {
			t.Errorf("EndSnooze = %v", err)
		}
	})
	t.Run("no governed row", func(t *testing.T) {
		h := newHarness(t)
		h.people()
		g := h.firing(t, "x")
		h.clock.Advance(time.Minute)
		h.db.fail["GetRoutePolicy"] = errBoom
		var c change
		c.add(entry{Event: EventAcknowledged})
		c.add(entry{Event: EventReopened, Variant: VariantSnoozed})
		c.add(entry{System: SystemFallbackTemplateUsed})
		c.add(entry{Note: &noteEntry{}})
		grp, err := groupOf(*g)
		if err != nil {
			t.Fatal(err)
		}
		if loud, err := h.svc.d.loudness(t.Context(), h.db, grp, &c, false); err != nil || loud != nil {
			t.Errorf("loudness = %v, %v", loud, err)
		}
	})
}

// TestQuietCreatedStartsChains is C-36.FR-5 in the dispatcher: on a Route that lists no Loud event, a Quiet created
// still starts the Escalation chains at its first Publication and their Pages are Loud; the ack timeout runs where no
// chain runs, its notices Quiet, and ends Unclaimed as on any Route.
func TestQuietCreatedStartsChains(t *testing.T) {
	t.Run("chains", func(t *testing.T) {
		h := newHarness(t)
		h.db.routes[2].LoudEvents = []string{}
		f := h.withChains()
		g := h.firing(t, "x")
		if e := h.only(t, g, EventCreated); e.Loudness.String != "quiet" {
			t.Fatalf("created %+v", e.InsertTimelineEntryParams)
		}
		h.publish(t, g, t0)
		if got := f.since(0); !slices.Equal(got, []string{"start all"}) || g.ChainGeneration != 1 {
			t.Errorf("chains %v, generation %d", got, g.ChainGeneration)
		}
	})
	t.Run("ack timeout", func(t *testing.T) {
		h := newHarness(t)
		h.db.routes[2].LoudEvents = []string{}
		h.paging()
		g := h.firing(t, "x")
		h.publish(t, g, t0)
		h.runUntil(t, g, t0.Add(3*time.Hour))
		want := []timerEntry{
			{"ack_timeout", 15 * time.Minute, 1, 0, "quiet", ""},
			{"ack_timeout", 45 * time.Minute, 2, 0, "quiet", ""},
			{"ack_timeout", 105 * time.Minute, 3, 0, "quiet", ""},
			{"unclaimed", 105 * time.Minute, 0, 0, "quiet", ""},
		}
		if got := h.timerEntries(g); !slices.Equal(got, want) || !g.Unclaimed {
			t.Errorf("entries %v, want %v", got, want)
		}
	})
}

// TestLoudnessOf covers the resolver alone: settings never read list every Loud event, so a governed row keeps the row
// of L1; a notices_missed without the Mentions of its notices is no governed case; a row no Loud event governs keeps
// its loudness and Mentions on a Route that lists none.
func TestLoudnessOf(t *testing.T) {
	created := rowOf(EventCreated, VariantAny)
	if l, ms := loudnessOf(created, entry{Event: EventCreated}, nil); l != Loud ||
		!slices.Equal(ms, []Mention{MentionNewAlertGroup}) {
		t.Errorf("unread settings: %s %v", l, ms)
	}
	none := loudOf(nil)
	if l, ms := loudnessOf(created, entry{Event: EventCreated}, none); l != Quiet || ms != nil {
		t.Errorf("no loud event: %s %v", l, ms)
	}
	missed := rowOf(EventNoticesMissed, VariantAny)
	if l, ms := loudnessOf(missed, entry{Event: EventNoticesMissed}, none); l != Loud || len(ms) != 0 {
		t.Errorf("notices_missed without mentions: %s %v", l, ms)
	}
	if governs(entry{Event: EventNoticesMissed}) || !governs(entry{Event: EventNoticesMissed,
		Mentions: []Mention{MentionAckTimeout}}) || governs(entry{Event: EventNoticesMissed,
		Mentions: []Mention{MentionOwner}}) {
		t.Error("governs notices_missed")
	}
	resolved := rowOf(EventResolved, VariantAny)
	if l, ms := loudnessOf(resolved, entry{Event: EventResolved}, none); l != Quiet || ms != nil {
		t.Errorf("resolved: %s %v", l, ms)
	}
	// A row about the Owner keeps its own copy of the Mentions: the table is never changed.
	raised := rowOf(EventUrgencyRaised, VariantRemoves)
	l, ms := loudnessOf(raised, entry{Event: EventUrgencyRaised, Variant: VariantRemoves, From: StatusAcknowledged},
		none)
	if l != Loud || !slices.Equal(ms, []Mention{MentionOwner}) ||
		!slices.Equal(rowOf(EventUrgencyRaised, VariantRemoves).Mentions,
			[]Mention{MentionOwner, MentionRiseToUrgent}) {
		t.Errorf("urgency_raised removing the acknowledgement: %s %v", l, ms)
	}
	// The removal by new Alerts mentions the Owner whatever the Route lists, and new_alerts where it lists it
	// (C-36.FR-6, C-36.AC-3).
	removal := rowOf(EventAlertsAdded, VariantRemoves)
	for _, c := range []struct {
		loud *loudSettings
		want []Mention
	}{
		{none, []Mention{MentionOwner}},
		{loudOf([]string{"reopen", "rise_to_urgent"}), []Mention{MentionOwner}},
		{loudOf([]string{"new_alerts"}), []Mention{MentionOwner, MentionNewAlerts}},
		{nil, []Mention{MentionOwner, MentionNewAlerts}},
	} {
		e := entry{Event: EventAlertsAdded, Variant: VariantRemoves, From: StatusAcknowledged}
		if l, ms := loudnessOf(removal, e, c.loud); l != Loud || !slices.Equal(ms, c.want) || !governs(e) {
			t.Errorf("alerts_added removing the acknowledgement on %+v: %s %v", c.loud, l, ms)
		}
	}
}

// TestMaintenanceEndedLoudOnEveryRoute is C-34.FR-13 and C-36.FR-2: maintenance_ended is on the always-Loud list, so
// that on a Route that lists no Loud event, where created is Quiet, the release of a firing Alert Group that nobody
// owns is still Loud with the Mentions of a new Alert Group; maintenance_started is Quiet there as everywhere.
func TestMaintenanceEndedLoudOnEveryRoute(t *testing.T) {
	h := newHarness(t)
	h.withTeams()
	h.db.routes[2].LoudEvents = []string{}
	keep := &fakeKeep{decide: keptBy(71)}
	h.svc.SetKeepBack(keep)
	a := h.teamAlert("x", "", byLabel(payments))
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	keep.decide = func(*Group) Decision { return Decision{UncoveredTeams: []int64{search}} }
	h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
	var got []string
	for _, ev := range []Event{EventCreated, EventMaintenanceStarted, EventMaintenanceEnded} {
		e := h.only(t, g, ev)
		got = append(got, e.Event.String+"/"+e.Loudness.String+"/"+strings.Join(e.Mentions, ","))
	}
	if want := []string{"created/quiet/", "maintenance_started/quiet/",
		"maintenance_ended/loud/new_alert_group"}; !slices.Equal(got, want) {
		t.Errorf("entries %v, want %v", got, want)
	}
}

// TestAttachEventsQuiet is C-37.FR-15 and C-36.FR-2: the five rows of Attach and Detach are Quiet rows, which no Loud
// event governs, so they are in none of the lists of loudness.go (TestEveryLoudRowSaysWhichItIs fails a listed Quiet
// row); Attach and Detach record theirs Quiet without Mentions both on a Route with all seven Loud events and on one
// with none, without reading the Route's Loud events.
func TestAttachEventsQuiet(t *testing.T) {
	for _, e := range []Event{EventAttached, EventAlertGroupAttached, EventStatusFollowed, EventDetached,
		EventAlertGroupDetached} {
		if governs(entry{Event: e}) || rowOf(e, VariantAny).Loudness != Quiet {
			t.Errorf("%s is governed or loud", e)
		}
		for _, loud := range []*loudSettings{nil, loudOf(nil), loudOf(allLoud)} {
			if l, ms := loudnessOf(rowOf(e, VariantAny), entry{Event: e}, loud); l != Quiet || ms != nil {
				t.Errorf("%s on %+v: %s %v", e, loud, l, ms)
			}
		}
	}
	for _, events := range [][]string{allLoud, {}} {
		h := newHarness(t)
		h.people()
		h.db.routes[2].LoudEvents = events
		m, g := h.firing(t, "main"), h.firing(t, "g")
		reads := h.db.calls["GetRoutePolicy"]
		if _, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID); err != nil {
			t.Fatal(err)
		}
		if _, err := h.svc.Detach(t.Context(), bobAttacher, g.PublicID); err != nil {
			t.Fatal(err)
		}
		if h.db.calls["GetRoutePolicy"] != reads {
			t.Errorf("attach and detach read the route's loud events %d times", h.db.calls["GetRoutePolicy"]-reads)
		}
		for _, c := range []struct {
			g     *dbgen.LockGroupsRow
			event Event
		}{{g, EventAttached}, {m, EventAlertGroupAttached}, {g, EventDetached}, {m, EventAlertGroupDetached}} {
			if e := h.only(t, c.g, c.event); e.Loudness.String != "quiet" || len(e.Mentions) != 0 {
				t.Errorf("%s on a route with %v: %s %v", c.event, events, e.Loudness.String, e.Mentions)
			}
		}
	}
}

// TestAttachedIsQuiet is C-37.FR-7 and reference.md Loud and Quiet in the resolver: every row of Table, recorded on an
// attached Alert Group, is Quiet without Mentions — the rows about the Owner and the Loud rows of every Route
// included — whatever the Route's Loud events, which are not read; on an Alert Group that is not attached each row
// keeps what loudnessOf gives it. Through the dispatcher, a Takeover of the main Alert Group, Loud on it with the
// previous Owner, is followed Quietly, and a Reminder that the attached Alert Group's own timer still sends before S-204
// stops it is Quiet without the Owner's Mention, without reading the Route's Loud events.
func TestAttachedIsQuiet(t *testing.T) {
	for _, r := range Table {
		e := entry{Event: r.Event, Variant: r.Variant, From: StatusAcknowledged, Mentions: r.Mentions}
		for _, loud := range []*loudSettings{nil, loudOf(nil), loudOf(allLoud)} {
			if l, ms := loudnessFor(r, e, loud, true); l != Quiet || ms != nil {
				t.Errorf("%s/%s attached on %+v: %s %v", r.Event, r.Variant, loud, l, ms)
			}
			l, ms := loudnessFor(r, e, loud, false)
			if wl, wms := loudnessOf(r, e, loud); l != wl || !slices.Equal(ms, wms) {
				t.Errorf("%s/%s not attached on %+v: %s %v, want %s %v", r.Event, r.Variant, loud, l, ms, wl, wms)
			}
		}
	}
	h := newHarness(t)
	h.people()
	h.paging()
	var asked []int64
	h.svc.SetReminderReached(reachedAll(&asked))
	p := h.pair(t)
	h.ok(t)(h.svc.Acknowledge(t.Context(), alice, p.m.PublicID))
	h.ok(t)(h.svc.Acknowledge(t.Context(), bob, p.m.PublicID))
	if e := h.only(t, p.m, EventTakeover); e.Loudness.String != "loud" || len(e.Mentions) == 0 {
		t.Errorf("the takeover of the main alert group %s %v", e.Loudness.String, e.Mentions)
	}
	fs := h.followed(p.g)
	if e := fs[len(fs)-1]; e.Loudness.String != "quiet" || len(e.Mentions) != 0 || e.PreviousOwnerUserID != i8(owner) {
		t.Errorf("the followed takeover %+v", e.InsertTimelineEntryParams)
	}
	// The attached Alert Group's own Reminder, set before it was attached, comes due.
	h.db.timers[timerKey(p.g.ID, TimerReminder)] = t0.Add(4 * time.Hour)
	h.clock.Set(t0.Add(4 * time.Hour))
	reads := h.db.calls["GetRoutePolicy"]
	h.fire(t, p.g, TimerReminder)
	if e := h.only(t, p.g, EventReminder); e.Loudness.String != "quiet" || len(e.Mentions) != 0 ||
		h.db.calls["GetRoutePolicy"] != reads {
		t.Errorf("the reminder of the attached alert group %s %v, %d reads", e.Loudness.String, e.Mentions,
			h.db.calls["GetRoutePolicy"]-reads)
	}
}
