// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/metrics"
)

// TestResolution is C-09.FR-3, C-09.FR-10 and C-06.FR-4: an Alert resolving while others fire is an alert_resolved;
// when the last one resolves the system resolves the Alert Group with that Alert's reason, keeps the status to return
// to and sets the Reopen window with its timer.
func TestResolution(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, a, b)
	g := h.groupOf(t, a)
	h.acknowledge(g)
	h.clock.Advance(10 * time.Minute)
	h.resolve(t, a)
	if g.Status != "acknowledged" || g.FiringAlertCount != 1 || g.ResolvedAlertCount != 1 ||
		h.last(t, g).Event.String != "alert_resolved" {
		t.Fatalf("one of two resolved: %+v", g)
	}
	h.db.alerts[b].Status = "resolved"
	out, err := h.svc.AlertChanges(t.Context(), nil, []ingest.AlertChange{{Kind: ingest.ChangeResolved, AlertID: b,
		Reason: "integration_deleted", ReasonText: "Integration lab deleted"}})
	if err != nil {
		t.Fatal(err)
	}
	out.Committed(t.Context())
	e := h.last(t, g)
	if g.Status != "resolved" || g.ResolvedByKind.String != "system" || g.ResolveReason.String != "integration_deleted" ||
		g.ResolveReasonText.String != "Integration lab deleted" || !g.ResolvedAt.Time.Equal(h.clock.Now()) ||
		g.OwnerUserID.Valid || g.AcknowledgedAt.Valid || g.PriorStatus.String != "acknowledged" ||
		g.PriorOwnerUserID.Int64 != 9 || !g.ReopenDeadline.Time.Equal(h.clock.Now().Add(15*time.Minute)) {
		t.Errorf("resolved %+v", g)
	}
	if e.Event.String != "resolved" || e.Reason.String != "integration_deleted" || e.FromStatus.String != "acknowledged" ||
		e.ToStatus.String != "resolved" || !slices.Equal(e.Fingerprints, []string{fingerprintOf(b)}) {
		t.Errorf("entry %+v", e.InsertTimelineEntryParams)
	}
	if d, ok := h.db.timers[timerKey(g.ID, TimerReopenWindowEnd)]; !ok || !d.Equal(*timeOf(g.ReopenDeadline)) ||
		h.db.notified != 1 {
		t.Errorf("timers %v, notified %d", h.db.timers, h.db.notified)
	}
	scrape := metricsText(t)
	if !strings.Contains(scrape, `muster_alert_groups_resolved_total{route="RTDBAAAAAAAAAA",by="system"}`) ||
		!strings.Contains(scrape, `muster_alert_group_time_to_resolve_seconds_bucket{route="RTDBAAAAAAAAAA",le="600"} `) {
		t.Errorf("metrics: %s", scrape)
	}
}

// TestNoReopenWindow: a Route without a Reopen window, and an Alert Group moved to the Default route, resolve without
// one; a resolved Alert of a person-resolved Alert Group ends its membership only.
func TestNoReopenWindow(t *testing.T) {
	h := newHarness(t)
	h.db.routes[3].ReopenWindowSeconds = 0
	a := h.alert(3, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	h.resolve(t, a)
	if g := h.groupOf(t, a); g.Status != "resolved" || g.ReopenDeadline.Valid || g.PriorStatus.Valid {
		t.Errorf("no window: %+v", g)
	}
	b := h.alert(2, "warning", map[string]string{"alertname": "B", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, b)
	gb := h.groupOf(t, b)
	gb.RouteID, gb.MovedFromRouteID = 1, i8(2)
	h.resolve(t, b)
	if gb.Status != "resolved" || gb.ReopenDeadline.Valid || len(h.db.timers) != 0 {
		t.Errorf("moved: %+v", gb)
	}
	c := h.alert(2, "warning", map[string]string{"alertname": "C", "cluster": "x", "n": "1"})
	d := h.alert(2, "warning", map[string]string{"alertname": "C", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, c, d)
	gc := h.groupOf(t, c)
	gc.Status, gc.ResolvedAt, gc.ResolvedByKind, gc.ResolvedByUserID = "resolved", ts(t0), txt("user"), i8(9)
	h.resolve(t, c, d)
	if gc.ResolvedByKind.String != "user" || gc.FiringAlertCount != 0 || h.last(t, gc).Event.String != "alert_resolved" {
		t.Errorf("person-resolved: %+v %v", gc, h.events(gc))
	}
}

// TestReopen is C-09.FR-4, C-09.AC-1, AC-22 and AC-2: within the Reopen window an Alert with the same Route and
// Group key values — one of its own or another fingerprint — reopens the same #N into its prior status with its
// Reopen count increased; after the window a new #N starts.
func TestReopen(t *testing.T) {
	h := newHarness(t)
	j1 := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "b", "pod": "j1"})
	h.changes(t, ingest.ChangeFired, j1)
	g := h.groupOf(t, j1)
	h.resolve(t, j1)
	h.clock.Advance(8 * time.Minute)
	out := h.refire(t, j1)
	e := h.last(t, g)
	if g.Status != "firing" || g.ReopenCount != 1 || g.Number != 1 || len(h.db.groups) != 1 || g.ResolvedAt.Valid ||
		g.ReopenDeadline.Valid || g.PriorStatus.Valid || e.Event.String != "reopened" || e.Loudness.String != "loud" ||
		!slices.Equal(e.Mentions, []string{"reopen"}) || e.FromStatus.String != "resolved" ||
		!slices.Equal(out.AlertGroups, []int64{1}) || len(h.db.timers) != 0 {
		t.Fatalf("reopened %+v, entry %+v", g, e.InsertTimelineEntryParams)
	}
	if !strings.Contains(metricsText(t), `muster_alert_groups_reopened_total{route="RTDBAAAAAAAAAA"}`) {
		t.Error("reopen not counted")
	}
	// Another fingerprint with the same key reopens it too.
	h.resolve(t, j1)
	h.clock.Advance(time.Minute)
	j2 := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "b", "pod": "j2"})
	h.changes(t, ingest.ChangeFired, j2)
	if h.groupOf(t, j2) != g || g.ReopenCount != 2 || len(h.db.groups) != 1 {
		t.Fatalf("another fingerprint: %+v", g)
	}
	// After the window a new #N starts.
	h.resolve(t, j1, j2)
	h.clock.Advance(16 * time.Minute)
	j3 := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "b", "pod": "j3"})
	h.changes(t, ingest.ChangeFired, j3)
	if n := h.groupOf(t, j3); n == g || n.Number != 2 || n.Status != "firing" {
		t.Errorf("after the window: #%d", n.Number)
	}
}

// TestReopenPriorStatus is C-09.FR-4: a Reopen returns to acknowledged with the same Owner while that Owner is active,
// to snoozed while the Snooze end is ahead or without an end, and to firing otherwise.
func TestReopenPriorStatus(t *testing.T) {
	cases := []struct {
		name  string
		set   func(h *harness, g *dbgen.LockGroupsRow)
		after time.Duration
		want  string
	}{
		{"acknowledged", func(h *harness, g *dbgen.LockGroupsRow) { h.acknowledge(g) }, time.Minute, "acknowledged"},
		{"owner disabled meanwhile", func(h *harness, g *dbgen.LockGroupsRow) {
			h.acknowledge(g)
			r := h.db.users[9]
			r.Status = "disabled"
			h.db.users[9] = r
		}, time.Minute, "firing"},
		{"snoozed ahead", func(h *harness, g *dbgen.LockGroupsRow) { h.snooze(g, t0.Add(time.Hour), true) },
			time.Minute, "snoozed"},
		{"snooze ended meanwhile", func(h *harness, g *dbgen.LockGroupsRow) {
			h.snooze(g, t0.Add(5*time.Minute), false)
		}, 10 * time.Minute, "firing"},
		{"snoozed without an end", func(_ *harness, g *dbgen.LockGroupsRow) {
			g.Status, g.SnoozeNoEnd, g.SnoozedByServiceAccountID = "snoozed", true, i8(4)
		}, 10 * time.Minute, "snoozed"},
		{"snoozed by nobody", func(_ *harness, g *dbgen.LockGroupsRow) {
			g.Status, g.SnoozeUntil = "snoozed", ts(t0.Add(time.Hour))
		}, time.Minute, "firing"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
			h.changes(t, ingest.ChangeFired, a)
			g := h.groupOf(t, a)
			c.set(h, g)
			h.resolve(t, a)
			if g.SnoozeUntil.Valid || g.SnoozeNoEnd || g.OwnerUserID.Valid || g.SnoozedByUserID.Valid {
				t.Fatalf("the resolve kept a snooze or an owner: %+v", g)
			}
			h.clock.Advance(c.after)
			h.refire(t, a)
			if g.Status != c.want || h.last(t, g).ToStatus.String != c.want {
				t.Errorf("reopened into %s, want %s", g.Status, c.want)
			}
			switch c.want {
			case "acknowledged":
				if g.OwnerUserID.Int64 != 9 || !g.AcknowledgedAt.Time.Equal(h.clock.Now()) ||
					h.last(t, g).OwnerUserID.Int64 != 9 {
					t.Errorf("owner %+v", g)
				}
			case "snoozed":
				if !g.SnoozedByUserID.Valid && !g.SnoozedByServiceAccountID.Valid {
					t.Errorf("snoozer %+v", g)
				}
				if g.SnoozeNoEnd && g.SnoozeUntil.Valid {
					t.Errorf("a snooze without an end has an end: %+v", g)
				}
			}
		})
	}
}

// TestRise is C-09.FR-9, C-26.FR-8 and C-09.AC-12: a rise to critical in a Route whose Group key lacks severity makes
// a firing Alert Group Urgent with a Quiet urgency_raised; a snoozed one stays snoozed when the Snooze was set while
// Urgent; an acknowledged one keeps its Owner when the Route says so, and otherwise records the Loud urgency_raised
// mentioning its Owner and becomes firing, as Urgent is critical whatever critical_is_urgent held; a rise that leaves
// urgency unchanged is a Quiet severity_raised.
func TestRise(t *testing.T) {
	h := newHarness(t)
	g := h.rise(t, nil)
	if g.SeverityLevel != "critical" || !g.Urgent || g.Status != "firing" || h.last(t, g).Event.String != "urgency_raised" ||
		h.last(t, g).Loudness.String != "quiet" {
		t.Errorf("firing: %+v %v", g, h.events(g))
	}
	h = newHarness(t)
	g = h.rise(t, func(g *dbgen.LockGroupsRow) { h.snooze(g, t0.Add(time.Hour), true) })
	if g.Status != "snoozed" || h.last(t, g).Loudness.String != "quiet" {
		t.Errorf("snoozed while urgent: %+v", g)
	}
	h = newHarness(t)
	h.db.routes[2].UrgentRiseRemovesAck = false
	g = h.rise(t, func(g *dbgen.LockGroupsRow) { h.acknowledge(g) })
	if g.Status != "acknowledged" || g.OwnerUserID.Int64 != 9 || h.last(t, g).Loudness.String != "quiet" {
		t.Errorf("kept the acknowledgement: %+v", g)
	}
	h = newHarness(t)
	g = h.rise(t, func(g *dbgen.LockGroupsRow) { h.acknowledge(g) })
	if e := h.last(t, g); g.Status != "firing" || g.OwnerUserID.Valid || e.PreviousOwnerUserID.Int64 != 9 ||
		e.FromStatus.String != "acknowledged" || e.ToStatus.String != "firing" || e.Event.String != "urgency_raised" ||
		e.Loudness.String != "loud" || !slices.Equal(e.Mentions, []string{"owner", "rise_to_urgent"}) ||
		e.Reason.Valid || !g.Urgent {
		t.Errorf("removed the acknowledgement: %+v", e.InsertTimelineEntryParams)
	}
	// A rise of an Urgent one leaves urgency unchanged: the Minimum severity critical made it critical at creation, and
	// a later Alert at a level below never lowers it.
	h = newHarness(t)
	h.db.routes[2].MinimumSeverity = "critical"
	a := h.alert(2, "info", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g = h.groupOf(t, a)
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, b)
	if !g.Urgent || g.SeverityLevel != "critical" || h.last(t, g).Event.String != "alerts_added" ||
		h.db.alerts[a].SeverityLevel.String != "info" {
		t.Errorf("critical route: %+v %v", g, h.events(g))
	}
	// A lower or equal level changes nothing about the level.
	c := h.alert(2, "info", map[string]string{"alertname": "A", "cluster": "x", "n": "3"})
	h.changes(t, ingest.ChangeFired, c)
	if g.SeverityLevel != "critical" || h.last(t, g).Event.String != "alerts_added" {
		t.Errorf("a lower level: %s %v", g.SeverityLevel, h.events(g))
	}
}

// TestConfigurationEdits is C-08.FR-8, C-09.AC-8 and C-26.FR-9: raising a Route's Minimum severity to critical
// changes the status of none of its open Alert Groups, also when a new Alert joins at the same level before the
// change reached them: the rise the Minimum severity makes is the Quiet urgency_raised that removes nothing, with its
// reason, and a rise to warning the Quiet severity_raised with it.
func TestConfigurationEdits(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.acknowledge(g)
	h.db.routes[2].MinimumSeverity = "critical"
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, b)
	es := h.entriesOf(g)
	e := es[len(es)-2]
	if g.Status != "acknowledged" || g.OwnerUserID.Int64 != 9 || g.SeverityLevel != "critical" || !g.Urgent ||
		e.Event.String != "urgency_raised" || e.Loudness.String != "quiet" || e.Reason.String != ReasonMinimumSeverity ||
		StatusReasonCode(e.Reason.String) != ReasonCodeMinimumSeverity || es[len(es)-1].Event.String != "alerts_added" {
		t.Errorf("an edit changed the status: %+v %v", g, h.events(g))
	}
	h = newHarness(t)
	c := h.alert(2, "info", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, c)
	g = h.groupOf(t, c)
	h.snooze(g, t0.Add(time.Hour), false)
	h.db.routes[2].MinimumSeverity = "warning"
	d := h.alert(2, "info", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, d)
	es = h.entriesOf(g)
	if e := es[len(es)-2]; g.Status != "snoozed" || g.SeverityLevel != "warning" || g.Urgent ||
		e.Event.String != "severity_raised" || e.Reason.String != ReasonMinimumSeverity {
		t.Errorf("a rise to warning by the edit: %+v %v", g, h.events(g))
	}
}

// TestMinimumSeverityBeforeTheWorker is C-26.FR-9 and C-09.FR-9 for a change of the Minimum severity that the worker
// of open_group_updates has not applied when a critical Alert joins: a raised one gives its Quiet entry and nothing
// Loud, keeping the acknowledgement; a lowered one falls silently first, so the critical join is the Loud rise to
// Urgent that removes the acknowledgement.
func TestMinimumSeverityBeforeTheWorker(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.acknowledge(g)
	h.db.routes[2].MinimumSeverity = "critical"
	h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x",
		"n": "2"}))
	if got := h.events(g); g.Status != "acknowledged" || g.SeverityLevel != "critical" ||
		!slices.Equal(got[1:], []string{"urgency_raised", "alerts_added"}) ||
		h.entriesOf(g)[1].Loudness.String != "quiet" || h.entriesOf(g)[1].Reason.String != ReasonMinimumSeverity {
		t.Errorf("raised: %+v %v", g, got)
	}

	h = newHarness(t)
	h.db.routes[2].MinimumSeverity = "critical"
	a = h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g = h.groupOf(t, a)
	h.acknowledge(g)
	h.db.routes[2].MinimumSeverity = "none"
	h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x",
		"n": "2"}))
	e := h.last(t, g)
	if g.Status != "firing" || g.OwnerUserID.Valid || g.SeverityLevel != "critical" || !g.Urgent ||
		e.Event.String != "urgency_raised" || e.Loudness.String != "loud" || e.Reason.Valid ||
		!slices.Equal(e.Mentions, []string{"owner", "rise_to_urgent"}) {
		t.Errorf("lowered: %+v %v", g, h.events(g))
	}
}

// TestUrgencyHeals is the rolling update from 0.1 (C-26.FR-10): an Alert Group that a 0.1 replica stored critical but
// not Urgent is Urgent again after its next change.
func TestUrgencyHeals(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	g.Urgent = false
	h.db.alerts[a].Annotations = []byte(`{"summary":"changed"}`)
	h.changes(t, ingest.ChangeAnnotations, a)
	if !g.Urgent || g.SeverityLevel != "critical" {
		t.Errorf("healed %+v %v", g, h.events(g))
	}
}

// TestMinimumSeverityRule is C-26.FR-8 and C-26.AC-7 for the Alerts that join, resolve and reopen: the Severity level
// is the highest of the firing Alerts raised to the Route's Minimum severity, Urgent exactly when critical.
func TestMinimumSeverityRule(t *testing.T) {
	// Joined: a critical Alert raises a group of the Minimum severity warning; its resolution lowers it to warning, not
	// to the info of the Alert left; a Reopen of info Alerts takes warning.
	h := newHarness(t)
	h.db.routes[2].MinimumSeverity = "warning"
	a := h.alert(2, "info", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	b := h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, b)
	if e := h.last(t, g); g.SeverityLevel != "critical" || !g.Urgent || e.Event.String != "urgency_raised" ||
		e.Reason.Valid {
		t.Errorf("joined critical: %+v %v", g, h.events(g))
	}
	h.resolve(t, b)
	if g.SeverityLevel != "warning" || g.Urgent {
		t.Errorf("after the critical alert resolved: %+v", g)
	}
	h.resolve(t, a)
	h.clock.Advance(time.Minute)
	h.refire(t, a)
	if g.Status != "firing" || g.SeverityLevel != "warning" || g.Urgent || h.last(t, g).Event.String != "reopened" {
		t.Errorf("reopened %+v %v", g, h.events(g))
	}
	// A resolution after the Minimum severity was raised, before the worker of open_group_updates reached the Alert
	// Group: the level rises to the Minimum severity with its Quiet entry, recorded before the alert_resolved of the
	// same change, and the acknowledgement stays.
	for _, c := range []struct{ minimum, event string }{{"critical", "urgency_raised"}, {"warning", "severity_raised"}} {
		h := newHarness(t)
		x := h.alert(2, "info", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
		y := h.alert(2, "info", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
		h.changes(t, ingest.ChangeFired, x, y)
		g := h.groupOf(t, x)
		h.acknowledge(g)
		h.db.routes[2].MinimumSeverity = c.minimum
		h.resolve(t, x)
		es := h.entriesOf(g)
		if len(es) < 2 || es[len(es)-1].Event.String != "alert_resolved" || es[len(es)-2].Event.String != c.event ||
			es[len(es)-2].Loudness.String != "quiet" || es[len(es)-2].Reason.String != ReasonMinimumSeverity ||
			g.SeverityLevel != c.minimum || g.Urgent != (c.minimum == "critical") || g.Status != "acknowledged" {
			t.Errorf("a resolution under the minimum %s: %+v %v", c.minimum, g, h.events(g))
		}
	}
}

// TestEndReopenWindow is the timer reopen_window_end (C-09.FR-12): once due it forgets the prior status, without a
// Timeline entry; before its deadline, or for an Alert Group without a window, it changes nothing.
func TestEndReopenWindow(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.resolve(t, a)
	entries := len(h.entriesOf(g))
	if err := h.svc.EndReopenWindow(t.Context(), nil, g.ID); err != nil || !g.ReopenDeadline.Valid {
		t.Fatalf("early: %v, %+v", err, g)
	}
	h.clock.Advance(15 * time.Minute)
	if err := h.svc.EndReopenWindow(t.Context(), nil, g.ID); err != nil || g.ReopenDeadline.Valid ||
		g.PriorStatus.Valid || len(h.entriesOf(g)) != entries {
		t.Errorf("due: %v, %+v", err, g)
	}
	if err := h.svc.EndReopenWindow(t.Context(), nil, 999); err != nil {
		t.Errorf("unknown: %v", err)
	}
	h.refire(t, a)
	if g.Status != "resolved" || len(h.db.groups) != 2 {
		t.Error("reopened after the window ended")
	}
	for _, q := range []string{"LockGroups", "SaveGroup"} {
		h := newHarness(t)
		a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
		h.changes(t, ingest.ChangeFired, a)
		h.resolve(t, a)
		h.clock.Advance(time.Hour)
		h.db.fail[q] = errBoom
		if err := h.svc.EndReopenWindow(t.Context(), nil, h.groupOf(t, a).ID); !errors.Is(err, errBoom) {
			t.Errorf("%s failing = %v", q, err)
		}
	}
}

// personResolve resolves an Alert Group as a person does from S-032, its Alerts still firing, with a Grace period.
func (h *harness) personResolve(g *dbgen.LockGroupsRow, grace time.Duration) {
	g.Status, g.ResolvedAt, g.ResolvedByKind, g.ResolvedByUserID = "resolved", ts(h.clock.Now()), txt("user"), i8(9)
	g.GraceDeadline = ts(h.clock.Now().Add(grace))
}

// TestGracePeriod is C-09.FR-5 and C-09.FR-12: within the Grace period a new Alert with the same key starts a new
// Alert Group at once; when it ends, the Alerts still firing join that open Alert Group and leave the resolved one.
func TestGracePeriod(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, a, b)
	g := h.groupOf(t, a)
	h.personResolve(g, 15*time.Minute)
	c := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "3"})
	h.changes(t, ingest.ChangeFired, c)
	n := h.groupOf(t, c)
	if n == g || n.Status != "firing" || g.FiringAlertCount != 2 {
		t.Fatalf("a new alert within the grace period joined #%d", n.Number)
	}
	if out, err := h.svc.EndGracePeriod(t.Context(), nil, g.ID); err != nil || out.AlertGroups != nil ||
		!g.GraceDeadline.Valid {
		t.Fatalf("early: %v %+v", err, out)
	}
	h.clock.Advance(15 * time.Minute)
	out, err := h.svc.EndGracePeriod(t.Context(), nil, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.groupOf(t, a) != n || h.groupOf(t, b) != n || n.FiringAlertCount != 3 || g.FiringAlertCount != 0 ||
		g.GraceDeadline.Valid || !slices.Equal(out.AlertGroups, []int64{n.Number}) ||
		h.last(t, n).Event.String != "alerts_added" {
		t.Errorf("tails: %+v %v", n, h.events(n))
	}
	moved := 0
	for _, m := range h.db.members {
		if m.group == g.ID && m.state == "moved" && m.movedTo == n.ID {
			moved++
		}
	}
	if moved != 2 {
		t.Errorf("%d memberships moved", moved)
	}
	// Running it again changes nothing.
	if out, err := h.svc.EndGracePeriod(t.Context(), nil, g.ID); err != nil || out.AlertGroups != nil {
		t.Errorf("twice: %v %+v", err, out)
	}
}

// TestGracePeriodStartsAgain: tails with no open Alert Group of their key start a new one marked as firing again
// after the manual resolve, or reopen a system-resolved one inside its window; a deleted Route sends them to the
// Default route; an Alert Group without tails only ends its Grace period.
func TestGracePeriodStartsAgain(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.personResolve(g, 0)
	out, err := h.svc.EndGracePeriod(t.Context(), nil, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	n := h.groupOf(t, a)
	if out.Committed != nil {
		out.Committed(t.Context())
	}
	if n == g || n.FiringAgainAfterID.Int64 != g.ID || n.Number != 2 || h.events(n)[0] != "created" {
		t.Errorf("firing again: %+v", n)
	}
	v, err := h.svc.Get(t.Context(), n.PublicID)
	if err != nil || len(v.Notices) != 1 || v.Notices[0].Kind != NoticeFiringAgainAfterManualResolve ||
		*v.Notices[0].ResolvedNumber != 1 {
		t.Errorf("notice %+v, %v", v.Notices, err)
	}
	// A system-resolved Alert Group of the key inside its window reopens.
	b := h.alert(2, "warning", map[string]string{"alertname": "B", "cluster": "x", "n": "1"})
	c := h.alert(2, "warning", map[string]string{"alertname": "B", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, b)
	gb := h.groupOf(t, b)
	h.changes(t, ingest.ChangeFired, c)
	h.resolve(t, c)
	if gb.Status != "firing" {
		t.Fatal("setup")
	}
	h.resolve(t, b)
	h.db.alerts[b].Status = "firing"
	for _, m := range h.db.members {
		if m.alert == b {
			m.state, m.ended, m.group = "firing", nil, gb.ID
		}
	}
	// b fires on as the tail of another, person-resolved Alert Group.
	other := h.alert(2, "warning", map[string]string{"alertname": "B", "cluster": "other"})
	h.changes(t, ingest.ChangeFired, other)
	go1 := h.groupOf(t, other)
	for _, m := range h.db.members {
		if m.alert == b && m.state == "firing" {
			m.group = go1.ID
		}
	}
	h.personResolve(go1, 0)
	if _, err := h.svc.EndGracePeriod(t.Context(), nil, go1.ID); err != nil {
		t.Fatal(err)
	}
	if h.groupOf(t, b) != gb || gb.Status != "firing" || gb.ReopenCount != 1 {
		t.Errorf("reopen: %+v %v", gb, h.events(gb))
	}
	// A deleted Route sends the tails to the Default route.
	d := h.alert(3, "warning", map[string]string{"alertname": "D", "cluster": "z"})
	h.changes(t, ingest.ChangeFired, d)
	gd := h.groupOf(t, d)
	h.personResolve(gd, 0)
	h.db.routes[3].deleted = true
	if _, err := h.svc.EndGracePeriod(t.Context(), nil, gd.ID); err != nil {
		t.Fatal(err)
	}
	if nd := h.groupOf(t, d); nd.RouteID != 1 || len(h.restamps) != 1 {
		t.Errorf("deleted route: %+v %v", nd, h.restamps)
	}
	// No tails: the Grace period ends.
	e := h.alert(2, "warning", map[string]string{"alertname": "E", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, e)
	ge := h.groupOf(t, e)
	h.resolve(t, e)
	h.personResolve(ge, 0)
	if out, err := h.svc.EndGracePeriod(t.Context(), nil, ge.ID); err != nil || ge.GraceDeadline.Valid ||
		out.AlertGroups != nil {
		t.Errorf("no tails: %v %+v", err, ge)
	}
	if _, err := h.svc.EndGracePeriod(t.Context(), nil, 999); err != nil {
		t.Errorf("unknown: %v", err)
	}
}

// TestGracePeriodFailures: every query error of the Grace period end reaches the timer.
func TestGracePeriodFailures(t *testing.T) {
	for _, q := range []string{"PeekGroup", "EnsureCounter", "LockCounter", "LockGroups", "ListGroupFiringAlerts", "LockRoutes",
		"FindOpenGroup", "MoveMemberships", "InsertMemberships", "SaveGroup", "NextNumber"} {
		t.Run(q, func(t *testing.T) {
			h := newHarness(t)
			a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
			h.changes(t, ingest.ChangeFired, a)
			g := h.groupOf(t, a)
			h.personResolve(g, 0)
			h.db.fail[q] = errBoom
			if _, err := h.svc.EndGracePeriod(t.Context(), nil, g.ID); !errors.Is(err, errBoom) {
				t.Errorf("%s failing = %v", q, err)
			}
		})
	}
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.personResolve(g, 0)
	h.db.alerts[a].Labels = []byte("{")
	if _, err := h.svc.EndGracePeriod(t.Context(), nil, g.ID); err == nil {
		t.Error("bad labels")
	}
	// A target that keeps changing under the lock gives up.
	h = newHarness(t)
	a = h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g = h.groupOf(t, a)
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, b)
	h.personResolve(g, 0)
	c := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "3"})
	h.changes(t, ingest.ChangeFired, c)
	open := h.groupOf(t, c)
	// The open target is moved whenever it is locked and back whenever it is looked up.
	var move, back func()
	move = func() {
		open.MovedFromRouteID = i8(9)
		h.db.before["LockGroups"] = move
	}
	back = func() {
		open.MovedFromRouteID = pgtype.Int8{}
		h.db.before["FindOpenGroup"] = back
	}
	h.db.before["LockGroups"], h.db.before["FindOpenGroup"] = move, back
	if _, err := h.svc.EndGracePeriod(t.Context(), nil, g.ID); err == nil {
		t.Error("unstable targets")
	}
}

// metricsText is the scrape of the Leader's series and every replica's.
func metricsText(t *testing.T) string {
	t.Helper()
	rec := httptest.NewRecorder()
	metrics.Handler(func() bool { return true }).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(),
		http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

// TestRiseAfterAnEdit is C-09.FR-9 and C-26.FR-8: once the Route's Minimum severity made an Alert Group critical, a
// critical Alert joining it leaves urgency unchanged and records nothing about the level, keeping the acknowledgement.
func TestRiseAfterAnEdit(t *testing.T) {
	h := newHarness(t)
	h.db.routes[2].MinimumSeverity = "critical"
	a := h.alert(2, "info", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.acknowledge(g)
	b := h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, b)
	if g.Status != "acknowledged" || !g.Urgent || g.SeverityLevel != "critical" ||
		h.last(t, g).Event.String != "alerts_added" {
		t.Errorf("after the edit: %+v %v", g, h.events(g))
	}
}

// TestLevelFollowsFiringAlerts is C-08.FR-6: the Severity level is the highest of the Alerts still firing, lowered with
// the alert_resolved that changes it, and a Reopen takes the level of its new Alerts; a later rise to critical makes
// the Alert Group Urgent again.
func TestLevelFollowsFiringAlerts(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	b := h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, a, b)
	g := h.groupOf(t, a)
	if g.SeverityLevel != "critical" || !g.Urgent {
		t.Fatalf("created %+v", g)
	}
	h.resolve(t, b)
	if g.SeverityLevel != "warning" || g.Urgent || h.last(t, g).Event.String != "alert_resolved" {
		t.Errorf("after the critical alert resolved: %+v", g)
	}
	h.refire(t, b)
	if g.SeverityLevel != "critical" || !g.Urgent || h.last(t, g).Event.String != "urgency_raised" {
		t.Errorf("critical again: %+v %v", g, h.events(g))
	}
	h.resolve(t, a, b)
	h.clock.Advance(time.Minute)
	c := h.alert(2, "info", map[string]string{"alertname": "A", "cluster": "x", "n": "3"})
	h.changes(t, ingest.ChangeFired, c)
	if g.Status != "firing" || g.SeverityLevel != "info" || g.Urgent || h.last(t, g).Event.String != "reopened" {
		t.Errorf("reopened %+v %v", g, h.events(g))
	}
	d := h.alert(2, "info", map[string]string{"alertname": "A", "cluster": "x", "n": "4"})
	h.changes(t, ingest.ChangeFired, d)
	h.db.fail["ListGroupFiringAlerts"] = errBoom
	h.db.alerts[c].Status = "resolved"
	if _, err := h.apply(ingest.ChangeResolved, c); !errors.Is(err, errBoom) {
		t.Errorf("the level without the firing alerts = %v", err)
	}
}

// TestGracePeriodRace: a tail that resolved after the Grace period end looked but before it locked stays in the
// resolved Alert Group.
func TestGracePeriodRace(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, a, b)
	g := h.groupOf(t, a)
	h.personResolve(g, 0)
	h.db.before["LockGroups"] = func() {
		for _, m := range h.db.members {
			if m.alert == b {
				m.state, m.reason, m.text = "resolved", "resolved", "resolved"
			}
		}
	}
	if _, err := h.svc.EndGracePeriod(t.Context(), nil, g.ID); err != nil {
		t.Fatal(err)
	}
	if n := h.groupOf(t, a); n == g || h.groupOf(t, b) != g || n.FiringAlertCount != 1 || g.GraceDeadline.Valid {
		t.Errorf("moved %+v, source %+v", n, g)
	}
	// Ended meanwhile by another replica: nothing changes.
	c := h.alert(2, "warning", map[string]string{"alertname": "C", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, c)
	gc := h.groupOf(t, c)
	h.personResolve(gc, 0)
	h.db.before["LockGroups"] = func() { gc.GraceDeadline = pgtype.Timestamptz{} }
	if _, err := h.svc.EndGracePeriod(t.Context(), nil, gc.ID); err != nil || h.groupOf(t, c) != gc {
		t.Errorf("ended twice: %v", err)
	}
}

// removing is a harness whose Route db has "New Alerts remove the acknowledgement" on (route.new_alerts_remove_ack).
func removing(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.db.routes[2].NewAlertsRemoveAck = true
	return h
}

// entryLine is an entry as the tests of the removal compare it: event, loudness, Mentions, the status it changed and
// the previous Owner.
func entryLine(e *fakeEntry) string {
	return e.Event.String + "/" + e.Loudness.String + "/" + strings.Join(e.Mentions, ",") + "/" + e.FromStatus.String +
		">" + e.ToStatus.String + "/" + strconv.FormatInt(e.PreviousOwnerUserID.Int64, 10)
}

// TestNewAlertsRemoveAck is C-36.FR-6, C-36.FR-7 and C-36.AC-5 in the dispatcher: with new_alerts_remove_ack on, a new
// Alert joining an Alert Group acknowledged by Alice makes it firing without an Owner and records alerts_added that
// removes the acknowledgement — kind alerts, Loud with owner and new_alerts, from acknowledged to firing, Alice as the
// previous Owner, the reason "New Alerts arrived" with its code — as a system transition with the Transport system,
// nothing in the Audit log, logged as a status change; the first acknowledgement stays Alice's. One of its own Alerts
// that fires again removes it too. The re-render step gets the row.
func TestNewAlertsRemoveAck(t *testing.T) {
	h := removing(t)
	var rendered []Recorded
	h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
		rendered = append(rendered, r.Events...)
		return nil
	})
	first := t0.Add(-time.Hour)
	g := h.join(t, func(g *dbgen.LockGroupsRow) {
		h.acknowledge(g)
		g.FirstAcknowledgedAt, g.FirstAcknowledgedByUserID = ts(first), i8(owner)
	})
	e := h.only(t, g, EventAlertsAdded)
	if g.Status != "firing" || g.OwnerUserID.Valid || g.AcknowledgedAt.Valid || g.FirstAcknowledgedAt != ts(first) ||
		g.FirstAcknowledgedByUserID != i8(owner) {
		t.Errorf("alert group %+v", g)
	}
	if got := entryLine(e); got != "alerts_added/loud/owner,new_alerts/acknowledged>firing/9" || e.Kind != "alerts" ||
		e.Reason.String != ReasonNewAlerts || e.ActorKind != "system" || e.Transport != "system" ||
		e.ActorUserID.Valid || !slices.Equal(e.Fingerprints, []string{fingerprintOf(3)}) ||
		StatusReasonCode(e.Reason.String) != ReasonCodeNewAlerts {
		t.Errorf("entry %s %+v", got, e.InsertTimelineEntryParams)
	}
	if len(h.db.audit) != 0 {
		t.Errorf("audit log %+v", h.db.audit)
	}
	if !strings.Contains(h.log.String(), `"from":"acknowledged","to":"firing","reason":"alerts_added","transport":"system"`) {
		t.Errorf("no status change in %s", h.log)
	}
	if i := slices.IndexFunc(rendered, func(r Recorded) bool { return r.Event == EventAlertsAdded }); i < 0 ||
		rendered[i].Variant != VariantRemoves || rendered[i].Loudness != Loud || rendered[i].Reason != ReasonNewAlerts ||
		!slices.Equal(rendered[i].Mentions, []Mention{MentionOwner, MentionNewAlerts}) {
		t.Errorf("rendered %+v", rendered)
	}

	// One of its own Alerts firing again is a newly firing Alert too.
	h = removing(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, a, b)
	g = h.groupOf(t, a)
	h.resolve(t, a)
	h.acknowledge(g)
	h.clock.Advance(time.Minute)
	h.refire(t, a)
	if got := entryLine(h.last(t, g)); g.Status != "firing" ||
		got != "alerts_added/loud/owner,new_alerts/acknowledged>firing/9" {
		t.Errorf("its own alert again: %s %s", g.Status, got)
	}
}

// TestNewAlertsLeaveTheStatus is C-36.FR-6 and C-36.AC-7 in the dispatcher: with new_alerts_remove_ack on, a
// Replacement and a Continuation in an acknowledged Alert Group and a new Alert in a snoozed one leave the status as it
// was, and a Reopen into acknowledged keeps its Owner; with it off, new Alerts in an acknowledged Alert Group stay the
// Quiet alerts_added of L1 and the acknowledgement stays.
func TestNewAlertsLeaveTheStatus(t *testing.T) {
	cases := []struct {
		name string
		off  bool
		run  func(t *testing.T, h *harness) *dbgen.LockGroupsRow
		want string
		last string
	}{
		{"a replacement", false, func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "pod": "p1"})
			h.changes(t, ingest.ChangeFired, a)
			g := h.groupOf(t, a)
			h.acknowledge(g)
			h.clock.Advance(time.Minute)
			h.changes(t, ingest.ChangeFired, h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x",
				"pod": "p2"}))
			return g
		}, "acknowledged", "alert_replaced/quiet//>/0"},
		{"a continuation", false, func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
			h.changes(t, ingest.ChangeFired, a)
			g := h.groupOf(t, a)
			h.acknowledge(g)
			h.clock.Advance(time.Minute)
			h.db.alerts[a].StartsAt = t0.Add(time.Hour)
			h.changes(t, ingest.ChangeContinued, a)
			return g
		}, "acknowledged", "alert_continued/quiet//>/0"},
		{"a new alert in a snoozed alert group", false, func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			return h.join(t, func(g *dbgen.LockGroupsRow) { h.snooze(g, t0.Add(time.Hour), false) })
		}, "snoozed", "alerts_added/quiet//>/0"},
		{"a reopen into acknowledged", false, func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			return h.reopen(t, func(g *dbgen.LockGroupsRow) { h.acknowledge(g) })
		}, "acknowledged", "reopened/loud/owner/resolved>acknowledged/0"},
		{"the setting off", true, func(t *testing.T, h *harness) *dbgen.LockGroupsRow {
			return h.join(t, func(g *dbgen.LockGroupsRow) { h.acknowledge(g) })
		}, "acknowledged", "alerts_added/quiet//>/0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := removing(t)
			h.db.routes[2].NewAlertsRemoveAck = !c.off
			g := c.run(t, h)
			if got := entryLine(h.last(t, g)); g.Status != c.want || got != c.last {
				t.Errorf("%s with %s, want %s with %s", g.Status, got, c.want, c.last)
			}
			if c.want == "acknowledged" && g.OwnerUserID != i8(owner) {
				t.Errorf("the owner went: %+v", g)
			}
		})
	}
}

// TestNewAlertsAfterTheRise is C-36.FR-6, C-36.AC-7 and C-09.FR-9: the rise to Urgent is checked first. A critical
// Alert joining an acknowledged warning Alert Group with urgent_rise_removes_ack on records alerts_added (acknowledged)
// and urgency_raised (removes), and no alerts_added (removes); with it off, the Alert removes the acknowledgement as a
// new Alert, and the Quiet urgency_raised of the rise that kept it follows from firing. A Minimum severity raised
// before the worker applied it records its urgency_raised before the new Alerts, from acknowledged.
func TestNewAlertsAfterTheRise(t *testing.T) {
	lines := func(h *harness, g *dbgen.LockGroupsRow) []string {
		var out []string
		for _, e := range h.entriesOf(g)[1:] {
			out = append(out, entryLine(e))
		}
		return out
	}
	h := removing(t)
	g := h.rise(t, func(g *dbgen.LockGroupsRow) { h.acknowledge(g) })
	if got, want := lines(h, g), []string{"alerts_added/quiet//>/0",
		"urgency_raised/loud/owner,rise_to_urgent/acknowledged>firing/9"}; g.Status != "firing" ||
		!slices.Equal(got, want) {
		t.Errorf("urgent_rise_removes_ack on: %s %v, want %v", g.Status, got, want)
	}
	h = removing(t)
	h.db.routes[2].UrgentRiseRemovesAck = false
	g = h.rise(t, func(g *dbgen.LockGroupsRow) { h.acknowledge(g) })
	if got, want := lines(h, g), []string{"alerts_added/loud/owner,new_alerts/acknowledged>firing/9",
		"urgency_raised/quiet//firing>firing/0"}; g.Status != "firing" || g.OwnerUserID.Valid || !g.Urgent ||
		!slices.Equal(got, want) {
		t.Errorf("urgent_rise_removes_ack off: %s %v, want %v", g.Status, got, want)
	}
	h = removing(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	h.changes(t, ingest.ChangeFired, a)
	g = h.groupOf(t, a)
	h.acknowledge(g)
	h.db.routes[2].MinimumSeverity = "critical"
	h.clock.Advance(time.Minute)
	h.changes(t, ingest.ChangeFired, h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x",
		"n": "2"}))
	if got, want := lines(h, g), []string{"urgency_raised/quiet//acknowledged>acknowledged/0",
		"alerts_added/loud/owner,new_alerts/acknowledged>firing/9"}; g.Status != "firing" || !slices.Equal(got, want) {
		t.Errorf("minimum severity: %s %v, want %v", g.Status, got, want)
	}
}

// TestAttachedOwnAlerts is C-37.FR-7 and C-37.AC-7 in the snapshot transition: an attached Alert Group still takes
// its own Alerts and its Severity level rises with them, but none of that changes its status. A new critical Alert
// joining an attached, acknowledged warning one records Quiet entries only, without Mentions, the Owner's included —
// urgency_raised as the row that removes nothing — and leaves it acknowledged by its Owner; one joining an attached
// Alert Group snoozed while not Urgent ends no Snooze; new Alerts on a Route that removes the acknowledgement for them
// remove none; a firing one that the rise brings into a Destination records destination_joined Quietly. The main Alert
// Group stays as it was.
func TestAttachedOwnAlerts(t *testing.T) {
	quiet := func(t *testing.T, h *harness, g *dbgen.LockGroupsRow, from int) {
		t.Helper()
		for _, e := range h.entriesOf(g)[from:] {
			if e.Event.Valid && (e.Loudness.String != "quiet" || len(e.Mentions) != 0) {
				t.Errorf("%s recorded %s with %v", e.Event.String, e.Loudness.String, e.Mentions)
			}
		}
	}
	t.Run("a critical alert joins an acknowledged one", func(t *testing.T) {
		h := newHarness(t)
		h.people()
		p := h.pair(t)
		ackedByBob(t, h, p)
		from, mainEvents := len(h.entriesOf(p.g)), len(h.events(p.m))
		h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "g",
			"job": "x"}))
		if p.g.Status != "acknowledged" || p.g.OwnerUserID != i8(bobID) || p.g.SeverityLevel != "critical" ||
			!p.g.Urgent {
			t.Fatalf("%s owned by %v at %s", p.g.Status, p.g.OwnerUserID, p.g.SeverityLevel)
		}
		e := h.only(t, p.g, EventUrgencyRaised)
		if e.FromStatus.String != "acknowledged" || e.ToStatus.String != "acknowledged" || e.PreviousOwnerUserID.Valid {
			t.Errorf("urgency_raised %+v", e.InsertTimelineEntryParams)
		}
		quiet(t, h, p.g, from)
		if len(h.events(p.m)) != mainEvents || p.m.SeverityLevel != "warning" {
			t.Errorf("the main alert group changed: %v", h.events(p.m)[mainEvents:])
		}
	})
	t.Run("a critical alert joins a snoozed one", func(t *testing.T) {
		h := newHarness(t)
		h.people()
		p := h.pair(t)
		h.snoozeFor(t, p.m, time.Hour)
		from := len(h.entriesOf(p.g))
		h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "g",
			"job": "x"}))
		if p.g.Status != "snoozed" || !p.g.SnoozeUntil.Valid || p.m.Status != "snoozed" {
			t.Errorf("attached %s until %v, main %s", p.g.Status, p.g.SnoozeUntil, p.m.Status)
		}
		quiet(t, h, p.g, from)
	})
	t.Run("new alerts on a route that removes the acknowledgement", func(t *testing.T) {
		h := newHarness(t)
		h.people()
		h.db.routes[2].NewAlertsRemoveAck = true
		p := h.pair(t)
		ackedByBob(t, h, p)
		from := len(h.entriesOf(p.g))
		h.changes(t, ingest.ChangeFired, h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "g",
			"job": "x"}))
		e := h.only(t, p.g, EventAlertsAdded)
		if p.g.Status != "acknowledged" || p.g.OwnerUserID != i8(bobID) || e.ToStatus.Valid || e.Reason.Valid {
			t.Errorf("%s owned by %v, alerts_added %+v", p.g.Status, p.g.OwnerUserID, e.InsertTimelineEntryParams)
		}
		quiet(t, h, p.g, from)
	})
	t.Run("a rise brings a firing one into a destination", func(t *testing.T) {
		h := newHarness(t)
		h.people()
		h.withReach()
		p := h.pair(t)
		h.published(p.g, destNotice)
		from := len(h.entriesOf(p.g))
		h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "g",
			"job": "x"}))
		joined := h.joinedEntries(p.g)
		if len(joined) != 1 || joined[0].DestinationID != i8(destCritical) || p.g.Status != "firing" {
			t.Fatalf("joined %v, %s", h.events(p.g), p.g.Status)
		}
		quiet(t, h, p.g, from)
	})
}
