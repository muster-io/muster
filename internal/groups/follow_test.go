// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	auditdb "github.com/muster-io/muster/internal/audit/dbgen"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/metrics"
)

func (f *fakeDB) ListAttachedGroups(_ context.Context, arg dbgen.ListAttachedGroupsParams) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListAttachedGroups"); err != nil || arg.OrgID != orgID {
		return nil, err
	}
	var out []int64
	for _, g := range f.groups {
		if g.AttachedToID.Valid && g.AttachedToID.Int64 == arg.ID {
			out = append(out, g.ID)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (f *fakeDB) ListAttachedGroupsOf(_ context.Context, arg dbgen.ListAttachedGroupsOfParams) (
	[]dbgen.ListAttachedGroupsOfRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListAttachedGroupsOf"); err != nil || arg.OrgID != orgID {
		return nil, err
	}
	var out []dbgen.ListAttachedGroupsOfRow
	for _, g := range f.groups {
		if g.AttachedToID.Valid && slices.Contains(arg.Ids, g.AttachedToID.Int64) {
			out = append(out, dbgen.ListAttachedGroupsOfRow{ID: g.ID, AttachedToID: g.AttachedToID.Int64})
		}
	}
	slices.SortFunc(out, func(a, b dbgen.ListAttachedGroupsOfRow) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

// pair is a main Alert Group m with the Alert Group g attached to it, both firing on the Route db with one warning
// Alert each — ma and ga — published at t0, and the timers that g's own Publication set removed, as S-204's Attach
// removes them, so that any timer of g is one that following set.
type pair struct {
	m, g   *dbgen.LockGroupsRow
	ma, ga int64
}

func (h *harness) pair(t *testing.T) pair {
	t.Helper()
	p := pair{ma: h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "main"}),
		ga: h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "g"})}
	h.changes(t, ingest.ChangeFired, p.ma, p.ga)
	p.m, p.g = h.groupOf(t, p.ma), h.groupOf(t, p.ga)
	h.publish(t, p.m, t0)
	h.publish(t, p.g, t0)
	p.g.AttachedToID = i8(p.m.ID)
	h.clearTimers(p.g)
	return p
}

// clearTimers removes the timers of g.
func (h *harness) clearTimers(g *dbgen.LockGroupsRow) {
	for _, k := range []string{TimerAckTimeout, TimerReminder, TimerSnoozeEnd, TimerGracePeriodEnd} {
		delete(h.db.timers, timerKey(g.ID, k))
	}
}

// ownTimers are the kinds of the timers g has.
func (h *harness) ownTimers(g *dbgen.LockGroupsRow) []string {
	var out []string
	for _, k := range []string{TimerAckTimeout, TimerReminder, TimerSnoozeEnd, TimerGracePeriodEnd} {
		if _, ok := h.db.timers[timerKey(g.ID, k)]; ok {
			out = append(out, k)
		}
	}
	return out
}

// followed are the status_followed entries of g.
func (h *harness) followed(g *dbgen.LockGroupsRow) []*fakeEntry {
	var out []*fakeEntry
	for _, e := range h.entriesOf(g) {
		if e.Event.String == string(EventStatusFollowed) {
			out = append(out, e)
		}
	}
	return out
}

// TestFollowEverySource is C-37.FR-5 and C-37.AC-3, table-driven over every source of a change of the main Alert
// Group: the Commands Acknowledge, a Takeover, Unacknowledge, Snooze, a Snooze moved, Unsnooze, the end of a Snooze, an
// auto-unacknowledge, a rise to critical that removes the acknowledgement (C-09.FR-9), new Alerts that remove it
// (C-36.FR-6) and an Owner disabled. Each makes the attached Alert Group take the main one's status, Owner and Snooze
// end with exactly one status_followed — a system transition by Muster through the Transport system, Quiet without
// Mentions, naming the main Alert Group, the Owner after it and the Owner it lost, and the reason of the main Alert
// Group's change where it has one — and no Audit log entry of its own; following an acknowledgement sets its first
// acknowledgement to the main Alert Group's Owner; following never sets a timer of its own, whatever status it takes,
// and its Assignees are cleared as its status leaves firing. The main Alert Group locks first, its attached one after.
func TestFollowEverySource(t *testing.T) {
	type want struct {
		from, to Status
		owner    int64
		previous int64
		until    time.Duration
		reason   string
		// causeUser and causeAccount are the person behind the change of the main Alert Group, none for the system.
		causeUser, causeAccount int64
	}
	cases := []struct {
		name   string
		before func(t *testing.T, h *harness, p pair)
		act    func(t *testing.T, h *harness, p pair)
		want   want
	}{
		{"acknowledge", nil, func(t *testing.T, h *harness, p pair) { h.ok(t)(h.svc.Acknowledge(t.Context(), bob, p.m.PublicID)) },
			want{from: StatusFiring, to: StatusAcknowledged, owner: bobID, causeUser: bobID}},
		{"takeover", func(t *testing.T, h *harness, p pair) {
			h.ok(t)(h.svc.Acknowledge(t.Context(), alice, p.m.PublicID))
		}, func(t *testing.T, h *harness, p pair) { h.ok(t)(h.svc.Acknowledge(t.Context(), bob, p.m.PublicID)) },
			want{from: StatusAcknowledged, to: StatusAcknowledged, owner: bobID, previous: owner, causeUser: bobID}},
		{"unacknowledge", ackedByBob, func(t *testing.T, h *harness, p pair) {
			h.ok(t)(h.svc.Unacknowledge(t.Context(), alice, p.m.PublicID))
		}, want{from: StatusAcknowledged, to: StatusFiring, previous: bobID, causeUser: owner}},
		{"snooze", ackedByBob, func(t *testing.T, h *harness, p pair) { h.snoozeFor(t, p.m, time.Hour) },
			want{from: StatusAcknowledged, to: StatusSnoozed, previous: bobID, until: time.Minute + time.Hour,
				causeUser: bobID}},
		{"a snooze moved", func(t *testing.T, h *harness, p pair) { h.snoozeFor(t, p.m, time.Hour) },
			func(t *testing.T, h *harness, p pair) { h.snoozeFor(t, p.m, 3*time.Hour) },
			want{from: StatusSnoozed, to: StatusSnoozed, until: time.Minute + 3*time.Hour, causeUser: bobID}},
		{"unsnooze by a service account", func(t *testing.T, h *harness, p pair) { h.snoozeFor(t, p.m, time.Hour) },
			func(t *testing.T, h *harness, p pair) { h.ok(t)(h.svc.Unsnooze(t.Context(), robot, p.m.PublicID)) },
			want{from: StatusSnoozed, to: StatusFiring, causeAccount: robotID}},
		{"the end of a snooze", func(t *testing.T, h *harness, p pair) { h.snoozeFor(t, p.m, time.Hour) },
			func(t *testing.T, h *harness, p pair) {
				h.clock.Set(t0.Add(time.Minute + time.Hour))
				h.fire(t, p.m, TimerSnoozeEnd)
			}, want{from: StatusSnoozed, to: StatusFiring, reason: "Snooze ended"}},
		{"auto-unacknowledge", func(t *testing.T, h *harness, p pair) {
			var asked []int64
			h.db.routes[2].timers.AutoUnacknowledge = true
			h.svc.SetReminderReached(reachedAll(&asked))
			ackedByBob(t, h, p)
		}, func(t *testing.T, h *harness, p pair) { h.runUntil(t, p.m, t0.Add(30*time.Hour)) },
			want{from: StatusAcknowledged, to: StatusFiring, previous: bobID, reason: ReasonNoAnswer}},
		{"a rise to critical", ackedByBob, func(t *testing.T, h *harness, _ pair) {
			h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A",
				"cluster": "main", "job": "rise"}))
		}, want{from: StatusAcknowledged, to: StatusFiring, previous: bobID, reason: "Became Urgent"}},
		{"a rise ends a snooze", func(t *testing.T, h *harness, p pair) { h.snoozeFor(t, p.m, time.Hour) },
			func(t *testing.T, h *harness, _ pair) {
				h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A",
					"cluster": "main", "job": "rise"}))
			}, want{from: StatusSnoozed, to: StatusFiring, reason: "Became Urgent"}},
		{"new alerts and a quiet rise", func(t *testing.T, h *harness, p pair) {
			h.db.routes[2].UrgentRiseRemovesAck = false
			h.db.routes[2].NewAlertsRemoveAck = true
			ackedByBob(t, h, p)
		}, func(t *testing.T, h *harness, _ pair) {
			h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A",
				"cluster": "main", "job": "more"}))
		}, want{from: StatusAcknowledged, to: StatusFiring, previous: bobID, reason: ReasonNewAlerts}},
		{"new alerts", func(t *testing.T, h *harness, p pair) {
			h.db.routes[2].NewAlertsRemoveAck = true
			ackedByBob(t, h, p)
		}, func(t *testing.T, h *harness, _ pair) {
			h.changes(t, ingest.ChangeFired, h.alert(2, "warning", map[string]string{"alertname": "A",
				"cluster": "main", "job": "more"}))
		}, want{from: StatusAcknowledged, to: StatusFiring, previous: bobID, reason: ReasonNewAlerts}},
		{"an owner disabled", ackedByBob, func(t *testing.T, h *harness, _ pair) {
			after, err := h.svc.ReleaseOwner(t.Context(), nil, bobID, ReasonOwnerDisabled)
			if err != nil {
				t.Fatal(err)
			}
			after(t.Context())
		}, want{from: StatusAcknowledged, to: StatusFiring, previous: bobID, reason: ReasonOwnerDisabled}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			h.paging()
			p := h.pair(t)
			h.db.pages.assignees = append(h.db.pages.assignees, &fakeAssignee{group: p.g.ID, run: 1, user: owner})
			h.clock.Set(t0.Add(time.Minute))
			if c.before != nil {
				c.before(t, h, p)
				h.clearTimers(p.g)
			}
			followedBefore, audits := len(h.followed(p.g)), len(h.db.audit)
			lockedBefore := len(h.db.lockOrder)
			c.act(t, h, p)
			w := c.want
			if Status(p.m.Status) != w.to || Status(p.g.Status) != w.to || p.g.OwnerUserID != p.m.OwnerUserID ||
				p.g.OwnerUserID.Int64 != w.owner || p.g.SnoozeUntil != p.m.SnoozeUntil ||
				p.g.SnoozedByUserID != p.m.SnoozedByUserID || !p.g.AttachedToID.Valid {
				t.Fatalf("main %s owned by %v until %v, attached %s owned by %v until %v by %v", p.m.Status,
					p.m.OwnerUserID, p.m.SnoozeUntil, p.g.Status, p.g.OwnerUserID, p.g.SnoozeUntil, p.g.SnoozedByUserID)
			}
			if w.until != 0 && !p.g.SnoozeUntil.Time.Equal(t0.Add(w.until)) {
				t.Errorf("the attached alert group snoozes until %v", p.g.SnoozeUntil)
			}
			fs := h.followed(p.g)
			if len(fs) != followedBefore+1 {
				t.Fatalf("%d status_followed entries, want one more than %d: %v", len(fs), followedBefore,
					h.events(p.g))
			}
			e := fs[len(fs)-1]
			if e.Kind != "status" || e.ActorKind != "system" || e.Transport != "system" || e.ActorUserID.Valid ||
				e.Loudness.String != "quiet" || len(e.Mentions) != 0 || Status(e.FromStatus.String) != w.from ||
				Status(e.ToStatus.String) != w.to || e.OwnerUserID.Int64 != w.owner ||
				e.PreviousOwnerUserID.Int64 != w.previous || e.OtherAlertGroupID != i8(p.m.ID) ||
				e.Reason.String != w.reason || (w.until != 0 && !e.SnoozeUntil.Time.Equal(t0.Add(w.until))) ||
				e.CausedByUserID.Int64 != w.causeUser || e.CausedByUserID.Valid != (w.causeUser != 0) ||
				e.CausedByServiceAccountID.Int64 != w.causeAccount ||
				e.CausedByServiceAccountID.Valid != (w.causeAccount != 0) {
				t.Errorf("status_followed %+v", e.InsertTimelineEntryParams)
			}
			if slices.ContainsFunc(h.db.audit[audits:], func(a auditdb.InsertAuditEntryParams) bool {
				return a.ResourcePublicID.String == p.g.PublicID
			}) {
				t.Errorf("following wrote an audit entry for the attached alert group: %+v", h.db.audit[audits:])
			}
			if w.to == StatusAcknowledged && (p.g.FirstAcknowledgedByUserID.Int64 != p.m.FirstAcknowledgedByUserID.Int64 ||
				!p.g.FirstAcknowledgedAt.Valid) {
				t.Errorf("first acknowledgement %v by %v, the main one's %v", p.g.FirstAcknowledgedAt,
					p.g.FirstAcknowledgedByUserID, p.m.FirstAcknowledgedByUserID)
			}
			if timers := h.ownTimers(p.g); len(timers) != 0 {
				t.Errorf("following set the timers %v of the attached alert group", timers)
			}
			if slices.Contains(h.events(p.g), string(EventUnacknowledged)) ||
				slices.Contains(h.events(p.g), string(EventSnoozeEnded)) {
				t.Errorf("the attached alert group changed by itself: %v", h.events(p.g))
			}
			cleared := !slices.ContainsFunc(h.db.pages.assignees, func(a *fakeAssignee) bool { return a.group == p.g.ID })
			if cleared != (p.g.Status != "firing" || slices.Contains(h.events(p.g), string(EventAssigneesChanged))) {
				t.Errorf("assignees cleared %v while %s", cleared, p.g.Status)
			}
			// The main Alert Group, locked by the change, before its attached one, which following locks after it.
			order := slices.Concat(h.db.lockOrder[lockedBefore:]...)
			if mi, gi := slices.Index(order, p.m.ID), slices.Index(order, p.g.ID); mi < 0 || gi < mi {
				t.Errorf("locked %v, want the main alert group first", h.db.lockOrder[lockedBefore:])
			}
		})
	}
}

// TestSnapshotFollowsBothNumbers includes Alert Groups changed indirectly by following and by ending the attachment.
func TestSnapshotFollowsBothNumbers(t *testing.T) {
	h := newHarness(t)
	h.people()
	p := h.pair(t)
	ackedByBob(t, h, p)
	want := []int64{p.m.Number, p.g.Number}
	slices.Sort(want)
	got := h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A",
		"cluster": "main", "job": "rise"}))
	if !slices.Equal(got.AlertGroups, want) {
		t.Errorf("status followed: changed %v, want %v", got.AlertGroups, want)
	}
	h.db.alerts[p.ga].Status = "resolved"
	if got := h.changes(t, ingest.ChangeResolved, p.ga); !slices.Equal(got.AlertGroups, want) {
		t.Errorf("own resolution: changed %v, want %v", got.AlertGroups, want)
	}
}

// ackedByBob acknowledges the main Alert Group of p by Bob, which its attached one follows.
func ackedByBob(t *testing.T, h *harness, p pair) {
	t.Helper()
	h.ok(t)(h.svc.Acknowledge(t.Context(), bob, p.m.PublicID))
}

// TestFollowTimeToAck: the main Alert Group and the one that follows it each observe their first acknowledgement
// after commit, with their own Route and start time. A Takeover and a later acknowledgement count neither again.
func TestFollowTimeToAck(t *testing.T) {
	h := newHarness(t)
	h.people()
	const mainRoute, route = "RTFOLLOWAAAAA1", "RTFOLLOWAAAAA2"
	h.db.routes[2].PublicID, h.db.routes[3].PublicID = mainRoute, route
	metrics.AlertGroupTimeToAck.With(mainRoute).Reset()
	metrics.AlertGroupTimeToAck.With(route).Reset()
	m := h.firing(t, "main")
	h.clock.Advance(time.Minute)
	a := h.alert(3, "warning", map[string]string{"cluster": "attached"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.ok(t)(h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID))
	h.clock.Advance(75 * time.Second)
	check := func(count, mainSum, sum string) {
		t.Helper()
		body := metricsText(t)
		for _, sample := range []string{`count{route="` + mainRoute + `"} ` + count, `sum{route="` + mainRoute + `"} ` + mainSum,
			`count{route="` + route + `"} ` + count, `sum{route="` + route + `"} ` + sum} {
			if !strings.Contains(body, "muster_alert_group_time_to_ack_seconds_"+sample+"\n") {
				t.Errorf("missing time to ack sample %s", sample)
			}
		}
	}
	var number int64
	_, after, err := h.svc.transact(t.Context(), bob, CommandAcknowledge, m.PublicID, args{}, &number)
	if err != nil {
		t.Fatal(err)
	}
	check("0", "0", "0")
	after.run(t.Context())
	check("1", "135", "75")
	h.clock.Advance(time.Minute)
	h.ok(t)(h.svc.Acknowledge(t.Context(), alice, m.PublicID))
	h.ok(t)(h.svc.Unacknowledge(t.Context(), alice, m.PublicID))
	h.ok(t)(h.svc.Acknowledge(t.Context(), alice, m.PublicID))
	if g.FirstAcknowledgedByUserID != i8(bobID) || g.OwnerUserID != i8(owner) || len(h.followed(g)) != 4 {
		t.Errorf("first by %v, owner %v, events %v", g.FirstAcknowledgedByUserID, g.OwnerUserID, h.events(g))
	}
	check("1", "135", "75")
}

// snoozeFor snoozes g by Bob for d from the clock.
func (h *harness) snoozeFor(t *testing.T, g *dbgen.LockGroupsRow, d time.Duration) {
	t.Helper()
	h.ok(t)(h.svc.Snooze(t.Context(), bob, g.PublicID, SnoozeEnd{Until: ptr(h.clock.Now().Add(d))}))
}

// ok fails the test on the error of a Command.
func (h *harness) ok(t *testing.T) func(Result, error) {
	t.Helper()
	return func(_ Result, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestFollowStartsNoChains is C-37.AC-3 with the chains: Unacknowledge of the main Alert Group makes the attached one
// firing without an Owner and starts none of its Escalation chains, nor its ack timeout, while the main Alert Group's
// own chains start over as at any return to firing.
func TestFollowStartsNoChains(t *testing.T) {
	h := newHarness(t)
	h.people()
	h.paging()
	chains := h.withChains()
	p := h.pair(t)
	ackedByBob(t, h, p)
	h.clearTimers(p.g)
	from := len(chains.calls)
	h.ok(t)(h.svc.Unacknowledge(t.Context(), alice, p.m.PublicID))
	var main, attached []string
	for _, c := range chains.calls[from:] {
		switch c.group {
		case p.m.ID:
			main = append(main, c.op)
		case p.g.ID:
			attached = append(attached, c.op)
		}
	}
	if p.g.Status != "firing" || p.g.OwnerUserID.Valid || len(attached) != 0 || !slices.Contains(main, "start") {
		t.Errorf("attached %s owned by %v, chain calls of the attached %v, of the main %v", p.g.Status,
			p.g.OwnerUserID, attached, main)
	}
	if timers := h.ownTimers(p.g); len(timers) != 0 || p.g.AckTimeoutStartedAt.Valid &&
		p.g.AckTimeoutStartedAt.Time.After(t0) {
		t.Errorf("the attached alert group started %v, ack timeout from %v", timers, p.g.AckTimeoutStartedAt)
	}
}

// TestFollowResolve is C-37.FR-6 and C-37.AC-5: the main Alert Group resolved by a person resolves the attached one,
// whose Alert still fires, with the same resolver, recording status_followed by the system, ends the attachment, sets
// resolved_with to the main Alert Group, which the read gives, and starts the Grace period of its own Route, whose end
// groups its Alert again as after any manual resolve; the main Alert Group records nothing for it. An Unresolve of
// either attaches nothing again, and clears resolved_with.
func TestFollowResolve(t *testing.T) {
	h := newHarness(t)
	h.people()
	h.paging()
	p := h.pair(t)
	ackedByBob(t, h, p)
	h.db.routes[2].GracePeriodSeconds = 600
	mainEvents := len(h.events(p.m))
	h.ok(t)(h.svc.Resolve(t.Context(), robot, p.m.PublicID, nil))
	g := p.g
	if g.Status != "resolved" || g.ResolvedByKind.String != ResolvedByUser || g.ResolvedByServiceAccountID != i8(robotID) ||
		g.ResolvedByUserID.Valid || g.ResolveReason.Valid || g.AttachedToID.Valid || g.ResolvedWithID != i8(p.m.ID) ||
		g.OwnerUserID.Valid {
		t.Fatalf("after the resolve %s by %s/%v/%v reason %v attached %v with %v", g.Status, g.ResolvedByKind.String,
			g.ResolvedByUserID, g.ResolvedByServiceAccountID, g.ResolveReason, g.AttachedToID, g.ResolvedWithID)
	}
	e := h.followed(g)[len(h.followed(g))-1]
	if e.ToStatus.String != "resolved" || e.FromStatus.String != "acknowledged" || e.ActorKind != "system" ||
		e.Loudness.String != "quiet" || e.OtherAlertGroupID != i8(p.m.ID) ||
		e.CausedByServiceAccountID != i8(robotID) || e.CausedByUserID.Valid || e.PreviousOwnerUserID != i8(bobID) {
		t.Errorf("status_followed %+v", e.InsertTimelineEntryParams)
	}
	// The Timeline names the resolver behind it, and the person behind the acknowledgement it followed before.
	page, err := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Ascending: true, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var causes []string
	for _, x := range page.Entries {
		if x.Event == string(EventStatusFollowed) && x.CausedBy != nil {
			causes = append(causes, x.CausedBy.Kind+" "+x.CausedBy.Name)
			if x.CausedBy.Kind == "service_account" && (x.PreviousOwner == nil || x.PreviousOwner.Name != "Bob") {
				t.Errorf("previous Owner on resolve: %+v", x.PreviousOwner)
			}
		}
	}
	if !slices.Equal(causes, []string{"user Bob", "service_account robot"}) {
		t.Errorf("caused by %v", causes)
	}
	if d, ok := h.db.timers[timerKey(g.ID, TimerGracePeriodEnd)]; !ok || !d.Equal(t0.Add(600*time.Second)) ||
		!g.GraceDeadline.Valid {
		t.Errorf("grace period %v %v", d, g.GraceDeadline)
	}
	if evs := h.events(p.m)[mainEvents:]; !slices.Equal(evs, []string{string(EventResolved)}) {
		t.Errorf("the main alert group recorded %v", evs)
	}
	v, err := h.svc.Get(t.Context(), g.PublicID)
	if err != nil || v.ResolvedWith == nil || *v.ResolvedWith != (GroupRef{PublicID: p.m.PublicID, Number: p.m.Number,
		Title: p.m.Title}) || v.AttachedTo != nil {
		t.Errorf("the read: with %+v attached %+v, %v", v.ResolvedWith, v.AttachedTo, err)
	}
	// The end of its Grace period groups its Alert again, as after any manual resolve.
	h.clock.Set(t0.Add(600 * time.Second))
	if _, err := h.svc.EndGracePeriod(t.Context(), nil, g.ID); err != nil {
		t.Fatal(err)
	}
	if again := h.groupOf(t, p.ga); again.ID == g.ID || again.FiringAgainAfterID != i8(g.ID) || again.AttachedToID.Valid {
		t.Errorf("its alert went to #%d after %v, attached %v", again.Number, again.FiringAgainAfterID,
			again.AttachedToID)
	}
	// Unresolve of the main Alert Group attaches nothing again.
	h.ok(t)(h.svc.Unresolve(t.Context(), bob, p.m.PublicID))
	if p.m.Status != "firing" || g.AttachedToID.Valid || h.db.attachedTo(p.m.ID) != 0 {
		t.Errorf("after the unresolve: main %s, attached %v", p.m.Status, g.AttachedToID)
	}
}

// TestUnresolveClearsResolvedWith: an Alert Group resolved with its main Alert Group, unresolved while an Alert still
// fires in it, is firing on its own: not attached again and no longer resolved with the main Alert Group, so that a
// later resolve of its own counts it on its own (C-37.FR-6, FR-14).
func TestUnresolveClearsResolvedWith(t *testing.T) {
	h := newHarness(t)
	h.people()
	p := h.pair(t)
	h.ok(t)(h.svc.Resolve(t.Context(), bob, p.m.PublicID, nil))
	if p.g.ResolvedWithID != i8(p.m.ID) {
		t.Fatalf("resolved with %v", p.g.ResolvedWithID)
	}
	h.ok(t)(h.svc.Unresolve(t.Context(), bob, p.g.PublicID))
	if p.g.Status != "firing" || p.g.ResolvedWithID.Valid || p.g.AttachedToID.Valid {
		t.Errorf("after the unresolve %s with %v attached %v", p.g.Status, p.g.ResolvedWithID, p.g.AttachedToID)
	}
}

// TestFollowSystemResolve is C-37.FR-6, FR-15 and C-37.AC-5: when the system resolves the main Alert Group while an
// Alert of the attached one still fires, the attached one is detached by the system with the reason "#{M} resolved by
// itself", keeps the status and Owner it followed and is no longer attached, and the main Alert Group records
// alert_group_detached naming it, both Quiet by Muster; a Reopen of the main Alert Group within its Reopen window
// attaches nothing again.
func TestFollowSystemResolve(t *testing.T) {
	h := newHarness(t)
	h.people()
	p := h.pair(t)
	ackedByBob(t, h, p)
	mainEvents := len(h.events(p.m))
	h.resolve(t, p.ma)
	g := p.g
	if p.m.Status != "resolved" || g.Status != "acknowledged" || g.OwnerUserID != i8(bobID) || g.AttachedToID.Valid ||
		g.ResolvedWithID.Valid {
		t.Fatalf("main %s, attached %s owned by %v attached %v with %v", p.m.Status, g.Status, g.OwnerUserID,
			g.AttachedToID, g.ResolvedWithID)
	}
	d := h.only(t, g, EventDetached)
	if d.Reason.String != "#1 resolved by itself" || d.ActorKind != "system" || d.Transport != "system" ||
		d.Loudness.String != "quiet" || len(d.Mentions) != 0 || d.OtherAlertGroupID != i8(p.m.ID) ||
		d.FromStatus.String != "acknowledged" || d.ToStatus.String != "acknowledged" || d.OwnerUserID != i8(bobID) {
		t.Errorf("detached %+v", d.InsertTimelineEntryParams)
	}
	if evs := h.events(p.m)[mainEvents:]; !slices.Equal(evs, []string{string(EventResolved),
		string(EventAlertGroupDetached)}) {
		t.Errorf("the main alert group recorded %v", evs)
	}
	md := h.last(t, p.m)
	if md.Kind != "system" || md.SystemEvent.String != string(SystemAlertGroupDetached) || md.ActorKind != "system" ||
		md.Loudness.String != "quiet" || md.OtherAlertGroupID != i8(g.ID) {
		t.Errorf("alert_group_detached %+v", md.InsertTimelineEntryParams)
	}
	if len(h.followed(g)) != 1 {
		t.Errorf("status_followed %v", h.events(g))
	}
	// A Reopen of the main Alert Group within its Reopen window attaches nothing again.
	h.refire(t, p.ma)
	if p.m.Status == "resolved" || g.AttachedToID.Valid || h.db.attachedTo(p.m.ID) != 0 {
		t.Errorf("after the reopen: main %s, attached %v", p.m.Status, g.AttachedToID)
	}
}

// TestOwnAlertsResolve is C-37.FR-6 and C-37.AC-5: an attached Alert Group whose own Alerts all resolve is resolved by
// the system as any other, with a Quiet resolved since it was attached, its attachment ends, and the main Alert Group
// records alert_group_detached naming it and no longer counts it; locked in one statement, the main Alert Group goes
// first even with a higher id. A Reopen of it attaches nothing again.
func TestOwnAlertsResolve(t *testing.T) {
	h := newHarness(t)
	h.people()
	// The attached Alert Group is created first, so that its id is the lower one.
	ga := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "g"})
	ma := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "main"})
	h.changes(t, ingest.ChangeFired, ga)
	h.changes(t, ingest.ChangeFired, ma)
	g, m := h.groupOf(t, ga), h.groupOf(t, ma)
	if g.ID > m.ID {
		t.Fatal("the attached alert group should have the lower id")
	}
	h.ok(t)(h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID))
	locked := len(h.db.lockOrder)
	h.resolve(t, ga)
	if g.Status != "resolved" || g.ResolvedByKind.String != ResolvedBySystem || g.AttachedToID.Valid ||
		m.Status != "firing" || h.db.attachedTo(m.ID) != 0 {
		t.Fatalf("attached %s by %s attached %v, main %s", g.Status, g.ResolvedByKind.String, g.AttachedToID, m.Status)
	}
	if r := h.only(t, g, EventResolved); r.Loudness.String != "quiet" || len(r.Mentions) != 0 {
		t.Errorf("resolved %+v", r.InsertTimelineEntryParams)
	}
	md := h.last(t, m)
	if md.SystemEvent.String != string(SystemAlertGroupDetached) || md.OtherAlertGroupID != i8(g.ID) ||
		md.ActorKind != "system" {
		t.Errorf("the main alert group recorded %+v", md.InsertTimelineEntryParams)
	}
	if order := h.db.lockOrder[locked]; !slices.Equal(order, []int64{m.ID, g.ID}) {
		t.Errorf("the snapshot locked %v, want the main alert group first", h.db.lockOrder[locked:])
	}
	h.refire(t, ga)
	if g.Status == "resolved" || g.AttachedToID.Valid {
		t.Errorf("after the reopen %s attached %v", g.Status, g.AttachedToID)
	}
}

// TestOwnAlertsResolveTogether: when a Snapshot resolves both Alert Groups, the attached one resolves by its own
// Alerts before the main one resolves (C-37.FR-6). Neither id order gives it a Detach or starts its timers over.
func TestOwnAlertsResolveTogether(t *testing.T) {
	for _, first := range []string{"main", "attached"} {
		t.Run(first+" created first", func(t *testing.T) {
			h := newHarness(t)
			h.people()
			h.paging()
			ma := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "main"})
			ga := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "attached"})
			if first == "attached" {
				h.changes(t, ingest.ChangeFired, ga, ma)
			} else {
				h.changes(t, ingest.ChangeFired, ma, ga)
			}
			m, g := h.groupOf(t, ma), h.groupOf(t, ga)
			if (m.ID < g.ID) != (first == "main") {
				t.Fatalf("main id %d, attached id %d", m.ID, g.ID)
			}
			h.publish(t, g, t0)
			h.ok(t)(h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID))
			h.ok(t)(h.svc.Acknowledge(t.Context(), bob, m.PublicID))
			locked, me, ge := len(h.db.lockOrder), len(h.events(m)), len(h.events(g))
			clear(h.db.upserts)
			h.resolve(t, ma, ga)
			if order := h.db.lockOrder[locked:]; len(order) != 1 || !slices.Equal(order[0], []int64{m.ID, g.ID}) {
				t.Errorf("locked %v, want the main alert group first", order)
			}
			for _, row := range []*dbgen.LockGroupsRow{m, g} {
				if row.Status != "resolved" || row.ResolvedByKind.String != ResolvedBySystem || row.AttachedToID.Valid ||
					row.ResolvedWithID.Valid || row.PriorOwnerUserID != i8(bobID) || row.FiringAlertCount != 0 {
					t.Errorf("#%d: status %s by %s, attached %v with %v, prior owner %v, firing %d", row.Number,
						row.Status, row.ResolvedByKind.String, row.AttachedToID, row.ResolvedWithID, row.PriorOwnerUserID,
						row.FiringAlertCount)
				}
			}
			if got := h.events(g)[ge:]; !slices.Equal(got, []string{"resolved"}) {
				t.Errorf("attached alert group recorded %v", got)
			}
			if r := h.only(t, g, EventResolved); r.Loudness.String != "quiet" || len(r.Mentions) != 0 {
				t.Errorf("resolved %+v", r.InsertTimelineEntryParams)
			}
			if got := h.events(m)[me:]; !slices.Equal(got, []string{"alert_group_detached", "resolved"}) {
				t.Errorf("main alert group recorded %v", got)
			}
			if d := h.only(t, m, EventAlertGroupDetached); d.OtherAlertGroupID != i8(g.ID) || d.ActorKind != "system" {
				t.Errorf("alert_group_detached %+v", d.InsertTimelineEntryParams)
			}
			if len(h.db.upserts) != 2 || h.db.upserts[timerKey(m.ID, TimerReopenWindowEnd)] != 1 ||
				h.db.upserts[timerKey(g.ID, TimerReopenWindowEnd)] != 1 {
				t.Errorf("timers set %v, want only the two Reopen windows", h.db.upserts)
			}
		})
	}
}

// TestSnapshotDispatchOrder: only a main Alert Group whose attached ones still have changes moves in the order.
// An attached Alert Group whose main one has no changes keeps its place.
func TestSnapshotDispatchOrder(t *testing.T) {
	e := &engine{groups: map[int64]*Group{}, batches: map[int64]*batch{}}
	ids := []int64{1, 2, 3, 4, 5, 6, 7}
	for _, id := range ids {
		e.groups[id] = &Group{ID: id}
		e.batchOf(id)
	}
	e.groups[3].AttachedToID = ptr(int64(1))
	e.groups[4].AttachedToID = ptr(int64(2))
	e.groups[5].AttachedToID = ptr(int64(9))
	e.groups[7].AttachedToID = ptr(int64(1))
	if got := e.dispatchOrder(ids); !slices.Equal(got, []int64{3, 4, 2, 5, 6, 7, 1}) {
		t.Errorf("dispatch order %v", got)
	}
}

// TestOwnResolveSharesTheMainStorm: a Snapshot that resolves the last Alert of an attached Alert Group of the Route net
// shares up front, besides the Storm of net, the Storm of the Route db of its main Alert Group, which records
// alert_group_detached in it; a Snapshot without an attachment shares only the Storms of the Routes it changes.
func TestOwnResolveSharesTheMainStorm(t *testing.T) {
	h := newHarness(t)
	h.people()
	ma := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "main"})
	ga := h.alert(3, "warning", map[string]string{"alertname": "A", "cluster": "g"})
	h.changes(t, ingest.ChangeFired, ma, ga)
	m, g := h.groupOf(t, ma), h.groupOf(t, ga)
	h.ok(t)(h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID))
	h.db.storms = nil
	h.resolve(t, ga)
	if !slices.Equal(h.db.storms, []stormLock{{route: 2}, {route: 3}}) || g.Status != "resolved" {
		t.Errorf("shared %+v, %s", h.db.storms, g.Status)
	}
	h.db.storms = nil
	h.resolve(t, ma)
	if !slices.Equal(h.db.storms, []stormLock{{route: 2}}) {
		t.Errorf("without an attachment shared %+v", h.db.storms)
	}
}

// TestFollowEdges: an attached Alert Group already in its main Alert Group's state records nothing; one found resolved
// while still attached, or attached to another main Alert Group, is not followed; the main Alert Group of an attached
// one that resolves by its own Alerts, gone meanwhile, records nothing; and a failure of any step of following or of
// an ending fails the change, which then rolls back.
func TestFollowEdges(t *testing.T) {
	t.Run("nothing to follow", func(t *testing.T) {
		h := newHarness(t)
		h.people()
		p := h.pair(t)
		p.g.Status, p.g.OwnerUserID, p.g.AcknowledgedAt = "acknowledged", i8(bobID), ts(t0)
		ackedByBob(t, h, p)
		other := h.firing(t, "other")
		other.AttachedToID, other.Status = i8(p.m.ID), "resolved"
		h.ok(t)(h.svc.Unacknowledge(t.Context(), bob, p.m.PublicID))
		if len(h.followed(p.g)) != 1 || len(h.followed(other)) != 0 || other.Status != "resolved" {
			t.Errorf("followed %v and %v", h.events(p.g), h.events(other))
		}
	})
	t.Run("a main alert group gone", func(t *testing.T) {
		h := newHarness(t)
		h.people()
		p := h.pair(t)
		p.g.AttachedToID = i8(999)
		h.resolve(t, p.ga)
		if p.g.Status != "resolved" || p.g.AttachedToID.Valid {
			t.Errorf("%s attached %v", p.g.Status, p.g.AttachedToID)
		}
	})
	resolveMain := func(t *testing.T, h *harness, p pair) error {
		_, err := h.svc.Resolve(t.Context(), bob, p.m.PublicID, nil)
		return err
	}
	// skip is how many calls of the query pass before the one that fails: the main Alert Group's own come first.
	for _, c := range []struct {
		name, query string
		skip        int
		act         func(t *testing.T, h *harness, p pair) error
	}{
		{"listing the attached ones", "ListAttachedGroups", 0, acknowledgeMain},
		{"locking them", "LockGroups", 1, acknowledgeMain},
		{"saving one", "SaveGroup", 1, acknowledgeMain},
		{"reading the route of one resolved with it", "GetRoutePolicy", 1, resolveMain},
		{"its grace period", "UpsertTimer", 1, resolveMain},
		{"recording the detach on the main one", "InsertTimelineEntry", 2, func(_ *testing.T, h *harness, p pair) error {
			h.db.alerts[p.ma].Status = "resolved"
			_, err := h.apply(ingest.ChangeResolved, p.ma)
			return err
		}},
		{"locking the main one of an own resolve", "LockGroups", 1, func(_ *testing.T, h *harness, p pair) error {
			// The snapshot's statement saw the attachment late: the main one is locked after it, and fails.
			q := &staleLocks{fakeDB: h.db}
			h.svc.queries = func(dbgen.DBTX) Queries { return q }
			h.db.alerts[p.ga].Status = "resolved"
			_, err := h.apply(ingest.ChangeResolved, p.ga)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			p := h.pair(t)
			n := 0
			var hook func()
			hook = func() {
				if n == c.skip {
					h.db.fail[c.query] = errBoom
					return
				}
				n++
				h.db.before[c.query] = hook
			}
			h.db.before[c.query] = hook
			if err := c.act(t, h, p); !errors.Is(err, errBoom) {
				t.Errorf("failing = %v", err)
			}
		})
	}
}

// acknowledgeMain acknowledges the main Alert Group of p by Bob and returns the error.
func acknowledgeMain(t *testing.T, h *harness, p pair) error {
	_, err := h.svc.Acknowledge(t.Context(), bob, p.m.PublicID)
	return err
}

// TestFollowLeavesTheMainAlertGroup is C-37.FR-7: the main Alert Group's computations read only its own Alerts, so a
// critical Alert of an attached Alert Group changes neither its Severity level nor its urgency, and following an
// acknowledgement changes nothing of the main Alert Group beyond the Command.
// TestResultCountsTheFollowers is the Result a press is answered from (C-37.FR-11): a Command on a main Alert Group
// counts the attached Alert Groups that took its change in its transaction — none for one that changed nothing, or an
// Alert Group with none attached — and says whether an Acknowledge was a Takeover; a resolve by a person counts those
// it resolved with it.
func TestResultCountsTheFollowers(t *testing.T) {
	h := newHarness(t)
	h.people()
	p := h.pair(t)
	third := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "third"})
	h.changes(t, ingest.ChangeFired, third)
	g3 := h.groupOf(t, third)
	h.publish(t, g3, t0)
	g3.AttachedToID = i8(p.m.ID)
	check := func(name string, res Result, err error, attached int, takeover bool) {
		t.Helper()
		if err != nil || res.Attached != attached || res.Takeover != takeover || res.Group.Number != p.m.Number {
			t.Errorf("%s: %d attached, takeover %v, #%d, %v", name, res.Attached, res.Takeover, res.Group.Number, err)
		}
	}
	res, err := h.svc.Acknowledge(t.Context(), bob, p.m.PublicID)
	check("acknowledge", res, err, 2, false)
	res, err = h.svc.Acknowledge(t.Context(), bob, p.m.PublicID)
	check("acknowledge by the owner", res, err, 0, false)
	res, err = h.svc.Acknowledge(t.Context(), alice, p.m.PublicID)
	check("takeover", res, err, 2, true)
	res, err = h.svc.Unacknowledge(t.Context(), alice, p.m.PublicID)
	check("unacknowledge", res, err, 2, false)
	res, err = h.svc.Resolve(t.Context(), bob, p.m.PublicID, nil)
	check("resolve", res, err, 2, false)
	if p.g.AttachedToID.Valid || g3.AttachedToID.Valid || p.g.Status != "resolved" || g3.Status != "resolved" {
		t.Errorf("after the resolve: %s attached %v, %s attached %v", p.g.Status, p.g.AttachedToID, g3.Status,
			g3.AttachedToID)
	}
	other := h.alert(2, "warning", map[string]string{"alertname": "B", "cluster": "alone"})
	h.changes(t, ingest.ChangeFired, other)
	res, err = h.svc.Acknowledge(t.Context(), bob, h.groupOf(t, other).PublicID)
	if err != nil || res.Attached != 0 {
		t.Errorf("an alert group with none attached counts %d, %v", res.Attached, err)
	}
}

// TestRenderedAttached is what delivery is told of an attachment (C-37.FR-7, FR-10): the renderings of an Alert Group
// attached before or after its change are marked Attached — the Attach, following, its own Alerts, the Detach — and
// those of its main Alert Group and of the Alert Group after its Detach are not; no release follows any of them.
func TestRenderedAttached(t *testing.T) {
	h := newHarness(t)
	h.people()
	m := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "main"})
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "g"})
	h.changes(t, ingest.ChangeFired, m, a)
	mg, g := h.groupOf(t, m), h.groupOf(t, a)
	h.publish(t, mg, t0)
	h.publish(t, g, t0)
	var rs []Rendering
	h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
		rs = append(rs, r)
		return nil
	})
	attached := func(g *dbgen.LockGroupsRow, e Event) bool {
		t.Helper()
		r := renderingOf(rs, g, e)
		if r == nil || r.Releases {
			t.Fatalf("%s of #%d rendered %+v", e, g.Number, r)
		}
		return r.Attached
	}
	h.ok(t)(h.svc.Attach(t.Context(), bobAttacher, g.PublicID, mg.PublicID))
	if !attached(g, EventAttached) || attached(mg, EventAlertGroupAttached) {
		t.Error("the attach")
	}
	h.ok(t)(h.svc.Acknowledge(t.Context(), bob, mg.PublicID))
	if !attached(g, EventStatusFollowed) || attached(mg, EventAcknowledged) {
		t.Error("following")
	}
	h.changes(t, ingest.ChangeFired, h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "g",
		"job": "more"}))
	if !attached(g, EventAlertsAdded) {
		t.Error("its own alerts")
	}
	h.ok(t)(h.svc.Detach(t.Context(), bobAttacher, g.PublicID))
	if !attached(g, EventDetached) || attached(mg, EventAlertGroupDetached) {
		t.Error("the detach")
	}
	h.ok(t)(h.svc.Unacknowledge(t.Context(), bob, g.PublicID))
	if attached(g, EventUnacknowledged) {
		t.Error("after the detach")
	}
}

func TestFollowLeavesTheMainAlertGroup(t *testing.T) {
	h := newHarness(t)
	h.people()
	p := h.pair(t)
	ackedByBob(t, h, p)
	h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "g",
		"job": "x"}))
	if p.g.SeverityLevel != "critical" || p.m.SeverityLevel != "warning" || p.m.Urgent || p.g.Status != "acknowledged" ||
		p.m.Status != "acknowledged" {
		t.Errorf("main %s/%v %s, attached %s %s", p.m.SeverityLevel, p.m.Urgent, p.m.Status, p.g.SeverityLevel,
			p.g.Status)
	}
	if strings.Contains(strings.Join(h.events(p.m), ","), "urgency_raised") {
		t.Errorf("the main alert group rose: %v", h.events(p.m))
	}
}

// A second alertname can change the main Alert Group's title without a status change (C-37.FR-7).
func TestAttachedLineFollowsTitle(t *testing.T) {
	h := newHarness(t)
	h.people()
	first := h.alert(3, "info", map[string]string{"alertname": "Latency", "cluster": "main"})
	other := h.alert(2, "warning", map[string]string{"alertname": "Error", "cluster": "g"})
	h.changes(t, ingest.ChangeFired, first, other)
	m, g := h.groupOf(t, first), h.groupOf(t, other)
	h.publish(t, m, t0)
	h.publish(t, g, t0)
	h.ok(t)(h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID))
	var lines int
	h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
		if r.Group.ID == g.ID {
			lines++
			if !r.Attached || !r.Configuration || len(r.Events) != 0 || r.Releases {
				t.Error("the change of title did more than refresh the attached line")
			}
		}
		return nil
	})
	for _, name := range []string{"Other", "Third"} {
		h.changes(t, ingest.ChangeFired, h.alert(3, "info", map[string]string{"alertname": name, "cluster": "main"}))
		if m.Title != "cluster=main" || lines != 1 {
			t.Fatalf("after %s: title %q, %d attached line renders", name, m.Title, lines)
		}
	}
}
