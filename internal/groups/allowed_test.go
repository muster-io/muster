// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"slices"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
)

// TestAllowed is C-10.FR-16, C-10.AC-18, C-10.FR-7 and C-17.FR-10: allowed_commands by status for a Responder, the
// Owner, a Viewer and a Service account, Unresolve on a person-resolved Alert Group only while every precondition
// holds, still_on_it only for the Owner while a Reminder waits, and add_note in every status for every caller with
// alert-groups:note.
func TestAllowed(t *testing.T) {
	type cmds = []Command
	viewer := carol
	cases := []struct {
		name  string
		setup func(h *harness, g *dbgen.LockGroupsRow)
		c     Caller
		want  cmds
	}{
		{"firing, responder", nil, alice, cmds{CommandAcknowledge, CommandResolve, CommandSnooze, CommandAddNote}},
		{"firing, service account", nil, robot, cmds{CommandResolve, CommandSnooze, CommandAddNote}},
		{"firing, viewer", nil, viewer, cmds{}},
		{"acknowledged, owner", func(h *harness, g *dbgen.LockGroupsRow) { h.acknowledge(g) }, alice,
			cmds{CommandUnacknowledge, CommandResolve, CommandSnooze, CommandAddNote}},
		{"acknowledged, another user", func(h *harness, g *dbgen.LockGroupsRow) { h.acknowledge(g) }, bob,
			cmds{CommandAcknowledge, CommandUnacknowledge, CommandResolve, CommandSnooze, CommandAddNote}},
		{"acknowledged, service account", func(h *harness, g *dbgen.LockGroupsRow) { h.acknowledge(g) }, robot,
			cmds{CommandUnacknowledge, CommandResolve, CommandSnooze, CommandAddNote}},
		{"a reminder waits, owner", remindedOwner(false), alice,
			cmds{CommandUnacknowledge, CommandResolve, CommandSnooze, CommandStillOnIt, CommandAddNote}},
		{"a reminder waits, owner by token", remindedOwner(false), Caller{Actor: alice.Actor.Via(33, "script"),
			Transport: "api", Permissions: responder},
			cmds{CommandUnacknowledge, CommandResolve, CommandSnooze, CommandStillOnIt, CommandAddNote}},
		{"a reminder waits, another user", remindedOwner(false), bob,
			cmds{CommandAcknowledge, CommandUnacknowledge, CommandResolve, CommandSnooze, CommandAddNote}},
		{"a reminder waits, service account", remindedOwner(false), robot,
			cmds{CommandUnacknowledge, CommandResolve, CommandSnooze, CommandAddNote}},
		{"a reminder answered, owner", remindedOwner(true), alice,
			cmds{CommandUnacknowledge, CommandResolve, CommandSnooze, CommandAddNote}},
		{"snoozed, responder", func(h *harness, g *dbgen.LockGroupsRow) { h.snooze(g, t0.Add(time.Hour), false) },
			bob, cmds{CommandAcknowledge, CommandResolve, CommandSnooze, CommandUnsnooze, CommandAddNote}},
		{"resolved by the system", func(_ *harness, g *dbgen.LockGroupsRow) {
			g.Status, g.ResolvedAt, g.ResolvedByKind = "resolved", ts(t0), txt(ResolvedBySystem)
			g.ResolveReason = txt("resolved")
		}, alice, cmds{CommandAddNote}},
		{"resolved by a person, alerts firing", func(h *harness, g *dbgen.LockGroupsRow) {
			h.personResolve(g, time.Minute)
		}, alice, cmds{CommandUnresolve, CommandAddNote}},
		{"resolved by a person, viewer", func(h *harness, g *dbgen.LockGroupsRow) {
			h.personResolve(g, time.Minute)
		}, viewer, cmds{}},
		{"resolved by a person, no alert firing", func(h *harness, g *dbgen.LockGroupsRow) {
			h.personResolve(g, time.Minute)
			h.resolve(t, h.db.members[0].alert)
		}, alice, cmds{CommandAddNote}},
		{"resolved by a person, a newer open one", func(h *harness, g *dbgen.LockGroupsRow) {
			h.personResolve(g, time.Minute)
			b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
			h.changes(t, ingest.ChangeFired, b)
		}, alice, cmds{CommandAddNote}},
		{"resolved by a person, a Note only", func(h *harness, g *dbgen.LockGroupsRow) {
			h.personResolve(g, time.Minute)
		}, Caller{Actor: carol.Actor, Transport: carol.Transport, Permissions: []auth.Permission{PermissionNote}},
			cmds{CommandAddNote}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			g := h.firing(t, "x")
			if c.setup != nil {
				c.setup(h, g)
			}
			v, err := h.svc.Get(t.Context(), g.PublicID)
			if err != nil {
				t.Fatal(err)
			}
			if got := v.Allowed(c.c); !slices.Equal(got, c.want) {
				t.Errorf("get: allowed %v, want %v", got, c.want)
			}
			page := h.list(t, ListRequest{Filter: Filter{Statuses: []Status{StatusFiring, StatusAcknowledged,
				StatusSnoozed, StatusResolved}}})
			i := slices.IndexFunc(page.Groups, func(x View) bool { return x.PublicID == g.PublicID })
			if i < 0 {
				t.Fatalf("not listed: %v", numbers(page))
			}
			if got := page.Groups[i].Allowed(c.c); !slices.Equal(got, c.want) {
				t.Errorf("list: allowed %v, want %v", got, c.want)
			}
		})
	}
}

// TestAllowedAttach is C-37.FR-1, C-37.FR-2 and C-10.FR-16 as revised: a caller with alert-groups:attach, a User or a
// Service account, is offered attach on an open Alert Group that is not attached and has none attached to it, after
// add_note, as CommandName orders them; an attached Alert Group offers only add_note and detach, whatever its status;
// a main Alert Group, a resolved one and a caller without the Permission are offered neither. The read of the Alert
// Group carries them; the list's items read the attachment from S-206.
func TestAllowedAttach(t *testing.T) {
	type cmds = []Command
	attached := func(h *harness, g *dbgen.LockGroupsRow) { g.AttachedToID = i8(h.firing(t, "main").ID) }
	cases := []struct {
		name  string
		setup func(h *harness, g *dbgen.LockGroupsRow)
		c     Caller
		want  cmds
	}{
		{"firing, attacher", nil, bobAttacher,
			cmds{CommandAcknowledge, CommandResolve, CommandSnooze, CommandAddNote, CommandAttach}},
		{"firing, service account", nil, robotAttacher,
			cmds{CommandResolve, CommandSnooze, CommandAddNote, CommandAttach}},
		{"firing, responder without the permission", nil, bob,
			cmds{CommandAcknowledge, CommandResolve, CommandSnooze, CommandAddNote}},
		{"acknowledged, attacher", func(h *harness, g *dbgen.LockGroupsRow) { h.acknowledge(g) }, bobAttacher,
			cmds{CommandAcknowledge, CommandUnacknowledge, CommandResolve, CommandSnooze, CommandAddNote,
				CommandAttach}},
		{"snoozed, attacher", func(h *harness, g *dbgen.LockGroupsRow) { h.snooze(g, t0.Add(time.Hour), false) },
			bobAttacher, cmds{CommandAcknowledge, CommandResolve, CommandSnooze, CommandUnsnooze, CommandAddNote,
				CommandAttach}},
		{"resolved, attacher", func(_ *harness, g *dbgen.LockGroupsRow) { resolveRow(g) }, bobAttacher,
			cmds{CommandAddNote}},
		{"a main alert group, attacher", func(h *harness, g *dbgen.LockGroupsRow) {
			h.firing(t, "child").AttachedToID = i8(g.ID)
		}, bobAttacher, cmds{CommandAcknowledge, CommandResolve, CommandSnooze, CommandAddNote}},
		{"attached and firing, attacher", attached, bobAttacher, cmds{CommandAddNote, CommandDetach}},
		{"attached and acknowledged, owner", func(h *harness, g *dbgen.LockGroupsRow) {
			attached(h, g)
			h.acknowledge(g)
		}, Caller{Actor: alice.Actor, Transport: alice.Transport, Permissions: attacher},
			cmds{CommandAddNote, CommandDetach}},
		{"attached, service account", attached, robotAttacher, cmds{CommandAddNote, CommandDetach}},
		{"attached, responder without the permission", attached, bob, cmds{CommandAddNote}},
		{"attached, viewer", attached, carol, cmds{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			g := h.firing(t, "x")
			if c.setup != nil {
				c.setup(h, g)
			}
			v, err := h.svc.Get(t.Context(), g.PublicID)
			if err != nil {
				t.Fatal(err)
			}
			if got := v.Allowed(c.c); !slices.Equal(got, c.want) {
				t.Errorf("allowed %v, want %v", got, c.want)
			}
		})
	}
}

// TestOwnerAndSnoozeInReads is C-09.FR-1: getAlertGroup and the items of listAlertGroups carry the Owner, the Snooze
// end and who set the Snooze as the Commands set them.
func TestOwnerAndSnoozeInReads(t *testing.T) {
	h := newHarness(t)
	h.people()
	a, b := h.firing(t, "a"), h.firing(t, "b")
	if _, err := h.svc.Acknowledge(t.Context(), bob, a.PublicID); err != nil {
		t.Fatal(err)
	}
	until := h.clock.Now().Add(time.Hour)
	if _, err := h.svc.Snooze(t.Context(), robot, b.PublicID, SnoozeEnd{Until: &until}); err != nil {
		t.Fatal(err)
	}
	page := h.list(t, ListRequest{})
	for _, v := range page.Groups {
		switch v.PublicID {
		case a.PublicID:
			if v.Owner == nil || v.Owner.Name != "Bob" || v.Owner.Login != "bob" || v.SnoozedBy != nil {
				t.Errorf("a = %+v", v)
			}
		case b.PublicID:
			if v.Owner != nil || v.SnoozeUntil == nil || !v.SnoozeUntil.Equal(until) || v.SnoozedBy == nil ||
				v.SnoozedBy.Kind != "service_account" || v.SnoozedBy.Name != "robot" {
				t.Errorf("b = %+v", v)
			}
		}
	}
	v, err := h.svc.Get(t.Context(), b.PublicID)
	if err != nil || v.SnoozedBy == nil || v.SnoozedBy.Name != "robot" || v.SnoozeUntil == nil {
		t.Errorf("get b = %v %+v", err, v)
	}
}

// remindedOwner acknowledges an Alert Group as Alice with a Reminder sent at t0, answered after it when answered.
func remindedOwner(answered bool) func(h *harness, g *dbgen.LockGroupsRow) {
	return func(h *harness, g *dbgen.LockGroupsRow) {
		h.acknowledge(g)
		g.RemindersSent, g.LastReminderAt = 1, ts(t0)
		if answered {
			g.OwnerAnsweredAt = ts(t0.Add(time.Minute))
		}
	}
}
