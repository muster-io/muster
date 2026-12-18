// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/metrics"
)

func (f *fakeDB) AttachmentUpgradeInProgress(_ context.Context, liveSince time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.olderReplicaRefresh.After(liveSince), f.call("AttachmentUpgradeInProgress")
}

func (f *fakeDB) CountAttachedGroups(_ context.Context, arg dbgen.CountAttachedGroupsParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("CountAttachedGroups"); err != nil || arg.OrgID != orgID {
		return 0, err
	}
	return f.attachedTo(arg.ID), nil
}

// attachedTo counts the Alert Groups attached to the Alert Group id.
func (f *fakeDB) attachedTo(id int64) int64 {
	var n int64
	for _, g := range f.groups {
		if g.AttachedToID.Valid && g.AttachedToID.Int64 == id {
			n++
		}
	}
	return n
}

func (f *fakeDB) PeekAttachedTo(_ context.Context, arg dbgen.PeekAttachedToParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("PeekAttachedTo"); err != nil {
		return 0, err
	}
	g := f.groups[arg.ID]
	if g == nil || arg.OrgID != orgID {
		return 0, pgx.ErrNoRows
	}
	return g.AttachedToID.Int64, nil
}

func (f *fakeDB) ListTimelineGroups(_ context.Context, arg dbgen.ListTimelineGroupsParams) (
	[]dbgen.ListTimelineGroupsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListTimelineGroups"); err != nil || arg.OrgID != orgID {
		return nil, err
	}
	var out []dbgen.ListTimelineGroupsRow
	for _, id := range arg.Ids {
		if g := f.groups[id]; g != nil {
			out = append(out, dbgen.ListTimelineGroupsRow{ID: g.ID, PublicID: g.PublicID, Number: g.Number,
				Title: g.Title})
		}
	}
	return out, nil
}

// The callers of Attach and Detach: Bob, a Responder, and the Service account robot, both with alert-groups:attach,
// through the UI and the API.
var (
	attacher      = append(slices.Clone(responder), PermissionAttach)
	bobAttacher   = Caller{Actor: audit.User(bobID, "SRAAAAAAAAAAB0"), Transport: audit.TransportUI, Permissions: attacher}
	robotAttacher = Caller{Actor: audit.ServiceAccount(robotID, "SAAAAAAAAAAA20").Via(32, "ci"),
		Transport: audit.TransportAPI, Permissions: attacher}
)

// resolveRow sets an Alert Group resolved by the system directly.
func resolveRow(g *dbgen.LockGroupsRow) {
	g.Status, g.ResolvedAt, g.ResolvedByKind, g.ResolveReason = "resolved", ts(t0), txt(ResolvedBySystem), txt("resolved")
}

// attachChecks are the refusals of Attach in the order of C-37.FR-2.
var attachChecks = []string{CodeAttachToItself, CodeAlreadyResolved, CodeAlreadyAttached, CodeHasAttachedGroups,
	CodeMainResolved, CodeMainIsAttached, CodeAttachLimitReached}

// attachScene is the request of a refusal test, the Alert Group g and its main Alert Group m, with the Alert Groups
// that make a check fail: spare, a main Alert Group g is attached to; child, attached to g; top, the main Alert Group
// of m; full, attached to m.
type attachScene struct {
	g, m, spare, child, top, full *dbgen.LockGroupsRow
}

// attachFailures make each check of attachChecks fail on a scene; itself comes first, so that the others apply to the
// main Alert Group it makes.
var attachFailures = map[string]func(h *harness, s *attachScene){
	CodeAttachToItself:     func(_ *harness, s *attachScene) { s.m = s.g },
	CodeAlreadyResolved:    func(_ *harness, s *attachScene) { resolveRow(s.g) },
	CodeAlreadyAttached:    func(_ *harness, s *attachScene) { s.g.AttachedToID = i8(s.spare.ID) },
	CodeHasAttachedGroups:  func(_ *harness, s *attachScene) { s.child.AttachedToID = i8(s.g.ID) },
	CodeMainResolved:       func(_ *harness, s *attachScene) { resolveRow(s.m) },
	CodeMainIsAttached:     func(_ *harness, s *attachScene) { s.m.AttachedToID = i8(s.top.ID) },
	CodeAttachLimitReached: func(h *harness, s *attachScene) { h.svc.attachMax = 1; s.full.AttachedToID = i8(s.m.ID) },
}

// TestAttachRefusals is C-37.FR-2 and C-37.AC-4, table-driven over every check alone and every pair of failed checks:
// the Attach is refused with the code of the first that fails in the order of FR-2, writes nothing, logs
// command_refused and counts refused; main_is_attached names the main Alert Group of the main one, as
// related_alert_group and in its message, so that the person attaches to it instead.
func TestAttachRefusals(t *testing.T) {
	run := func(t *testing.T, failing ...string) {
		h := newHarness(t)
		h.people()
		s := &attachScene{g: h.firing(t, "g"), m: h.firing(t, "m"), spare: h.firing(t, "spare"),
			child: h.firing(t, "child"), top: h.firing(t, "top"), full: h.firing(t, "full")}
		for _, c := range attachChecks {
			if slices.Contains(failing, c) {
				attachFailures[c](h, s)
			}
		}
		want := attachChecks[slices.IndexFunc(attachChecks, func(c string) bool { return slices.Contains(failing, c) })]
		refused := metrics.Commands.With(string(CommandAttach), "ui", "refused")
		entries, audits, before, attachedTo := len(h.db.entries), len(h.db.audit), refused.Get(), s.g.AttachedToID
		_, err := h.svc.Attach(t.Context(), bobAttacher, s.g.PublicID, s.m.PublicID)
		if code(err) != want {
			t.Fatalf("%v: refused with %v, want %s", failing, err, want)
		}
		if len(h.db.entries) != entries || len(h.db.audit) != audits || refused.Get() != before+1 {
			t.Errorf("a refusal wrote %d entries, %d audit entries, counted %d", len(h.db.entries)-entries,
				len(h.db.audit)-audits, refused.Get()-before)
		}
		if !strings.Contains(h.log.String(), `"event":"command_refused","command":"attach","group":"`+s.g.PublicID+
			`","actor":"SRAAAAAAAAAAB0","transport":"ui","code":"`+want+`"`) {
			t.Errorf("log %s", h.log)
		}
		if s.g.AttachedToID != attachedTo {
			t.Errorf("a refusal attached #%d to %v", s.g.Number, s.g.AttachedToID)
		}
		r, _ := errors.AsType[*RefusedError](err)
		switch want {
		case CodeMainIsAttached:
			if r.Related == nil || r.Related.Number != s.top.Number || r.Related.PublicID != s.top.PublicID ||
				r.Detail() != "#2 is attached to #5 itself; attach to #5 instead." {
				t.Errorf("main_is_attached names %+v: %q", r.Related, r.Detail())
			}
		case CodeAttachLimitReached:
			if r.Detail() != "#2 has 1 attached Alert Groups, as many as alert_group.attach_max allows." {
				t.Errorf("attach_limit_reached says %q", r.Detail())
			}
		case CodeAttachToItself:
			if r.Detail() != "An Alert Group cannot be attached to itself." {
				t.Errorf("attach_to_itself says %q", r.Detail())
			}
		}
	}
	for i, a := range attachChecks {
		t.Run(a, func(t *testing.T) { run(t, a) })
		for _, b := range attachChecks[i+1:] {
			t.Run(a+"+"+b, func(t *testing.T) { run(t, a, b) })
		}
	}
}

// TestAttachTakesTheMainStatus is C-37.FR-4, C-37.FR-1, C-37.FR-15 and C-37.AC-1, table-driven over the statuses of
// the main Alert Group and of the Alert Group: the Alert Group takes the main one's status with its Owner and Snooze
// end, even when that ends its own acknowledgement or Snooze; taking an acknowledged or snoozed status clears its
// Assignees with assignees_changed and ends Unclaimed, while one that stays firing keeps both; an acknowledged status
// sets its first acknowledgement, when it has none, to the main one's Owner (journal D764). The Alert Group records
// attached, Quiet without Mentions, by Bob through the UI, naming the main Alert Group and the Owner it lost; the main
// Alert Group records alert_group_attached, the system entry of the same name, naming the Alert Group; one Audit log
// entry alert_group.attached names both; the main Alert Group is locked first, and nothing else of it changes.
func TestAttachTakesTheMainStatus(t *testing.T) {
	until := t0.Add(3 * time.Hour)
	type want struct {
		status        Status
		owner         int64
		ackedAt       time.Time
		snoozeUntil   *time.Time
		noEnd         bool
		snoozedBy     int64
		snoozedByRobt bool
		firstBy       int64
		firstAt       time.Time
		previous      int64
		assignees     bool
	}
	cases := []struct {
		name  string
		main  func(h *harness, m *dbgen.LockGroupsRow)
		group func(h *harness, g *dbgen.LockGroupsRow)
		want  want
	}{
		{"firing to a firing one keeps its assignees and unclaimed", func(*harness, *dbgen.LockGroupsRow) {},
			func(*harness, *dbgen.LockGroupsRow) {}, want{status: StatusFiring, assignees: true}},
		{"acknowledged to a firing one ends its acknowledgement", func(*harness, *dbgen.LockGroupsRow) {},
			func(h *harness, g *dbgen.LockGroupsRow) { h.acknowledge(g) },
			want{status: StatusFiring, previous: owner}},
		{"snoozed to a firing one ends its snooze", func(*harness, *dbgen.LockGroupsRow) {},
			func(h *harness, g *dbgen.LockGroupsRow) { h.snooze(g, until, false) }, want{status: StatusFiring}},
		{"firing to an acknowledged one", func(_ *harness, m *dbgen.LockGroupsRow) {
			m.Status, m.OwnerUserID, m.AcknowledgedAt = "acknowledged", i8(bobID), ts(t0)
		}, func(*harness, *dbgen.LockGroupsRow) {},
			want{status: StatusAcknowledged, owner: bobID, ackedAt: t0.Add(time.Minute), firstBy: bobID,
				firstAt: t0.Add(time.Minute)}},
		{"acknowledged by Alice to one acknowledged by Bob keeps her first acknowledgement",
			func(_ *harness, m *dbgen.LockGroupsRow) {
				m.Status, m.OwnerUserID, m.AcknowledgedAt = "acknowledged", i8(bobID), ts(t0)
			}, func(h *harness, g *dbgen.LockGroupsRow) {
				h.acknowledge(g)
				g.FirstAcknowledgedAt, g.FirstAcknowledgedByUserID = ts(t0), i8(owner)
			}, want{status: StatusAcknowledged, owner: bobID, ackedAt: t0.Add(time.Minute), firstBy: owner,
				firstAt: t0, previous: owner}},
		{"acknowledged by Bob to one acknowledged by Bob keeps its acknowledgement",
			func(_ *harness, m *dbgen.LockGroupsRow) {
				m.Status, m.OwnerUserID, m.AcknowledgedAt = "acknowledged", i8(bobID), ts(t0)
			}, func(_ *harness, g *dbgen.LockGroupsRow) {
				g.Status, g.OwnerUserID, g.AcknowledgedAt = "acknowledged", i8(bobID), ts(t0.Add(-time.Hour))
				g.FirstAcknowledgedAt, g.FirstAcknowledgedByUserID = ts(t0.Add(-time.Hour)), i8(bobID)
			}, want{status: StatusAcknowledged, owner: bobID, ackedAt: t0.Add(-time.Hour), firstBy: bobID,
				firstAt: t0.Add(-time.Hour)}},
		{"acknowledged to one the robot snoozed", func(_ *harness, m *dbgen.LockGroupsRow) {
			m.Status, m.SnoozeUntil, m.SnoozedByServiceAccountID = "snoozed", ts(until), i8(robotID)
		}, func(h *harness, g *dbgen.LockGroupsRow) { h.acknowledge(g) },
			want{status: StatusSnoozed, snoozeUntil: &until, snoozedBy: robotID, snoozedByRobt: true, previous: owner}},
		{"firing to one snoozed with no end", func(_ *harness, m *dbgen.LockGroupsRow) {
			m.Status, m.SnoozeNoEnd, m.SnoozedByUserID = "snoozed", true, i8(owner)
		}, func(*harness, *dbgen.LockGroupsRow) {}, want{status: StatusSnoozed, noEnd: true, snoozedBy: owner}},
		{"snoozed to one snoozed for longer", func(_ *harness, m *dbgen.LockGroupsRow) {
			m.Status, m.SnoozeUntil, m.SnoozedByUserID = "snoozed", ts(until), i8(bobID)
		}, func(h *harness, g *dbgen.LockGroupsRow) { h.snooze(g, t0.Add(time.Hour), false) },
			want{status: StatusSnoozed, snoozeUntil: &until, snoozedBy: bobID}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			m, g := h.firing(t, "main"), h.firing(t, "g")
			c.main(h, m)
			c.group(h, g)
			if g.Status == "firing" {
				g.Unclaimed = true
				h.db.pages.assignees = append(h.db.pages.assignees, &fakeAssignee{group: g.ID, run: 1, user: owner})
			}
			from := Status(g.Status)
			mainBefore := *m
			h.clock.Set(t0.Add(time.Minute))
			r, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID)
			if err != nil {
				t.Fatal(err)
			}
			w := c.want
			if Status(g.Status) != w.status || g.OwnerUserID.Int64 != w.owner || !g.AttachedToID.Valid ||
				g.AttachedToID.Int64 != m.ID || r.Outcome != OutcomeDone || r.Group.Status != w.status {
				t.Errorf("after attach: %s owned by %v attached to %v, result %+v", g.Status, g.OwnerUserID,
					g.AttachedToID, r)
			}
			if w.status == StatusAcknowledged && (!g.AcknowledgedAt.Time.Equal(w.ackedAt) ||
				!g.FirstAcknowledgedAt.Time.Equal(w.firstAt) || g.FirstAcknowledgedByUserID.Int64 != w.firstBy) {
				t.Errorf("acknowledged at %v, first %v by %v", g.AcknowledgedAt, g.FirstAcknowledgedAt,
					g.FirstAcknowledgedByUserID)
			}
			if w.status != StatusAcknowledged && (g.AcknowledgedAt.Valid || g.OwnerUserID.Valid) {
				t.Errorf("acknowledgement left: %v %v", g.AcknowledgedAt, g.OwnerUserID)
			}
			snoozer := g.SnoozedByUserID.Int64
			if w.snoozedByRobt {
				snoozer = g.SnoozedByServiceAccountID.Int64
			}
			if (w.snoozeUntil == nil) == g.SnoozeUntil.Valid || g.SnoozeNoEnd != w.noEnd || snoozer != w.snoozedBy ||
				(w.snoozeUntil != nil && !g.SnoozeUntil.Time.Equal(*w.snoozeUntil)) ||
				(w.status != StatusSnoozed && (g.SnoozedByUserID.Valid || g.SnoozedByServiceAccountID.Valid)) {
				t.Errorf("snooze %v no end %v by %v/%v", g.SnoozeUntil, g.SnoozeNoEnd, g.SnoozedByUserID,
					g.SnoozedByServiceAccountID)
			}
			kept := slices.ContainsFunc(h.db.pages.assignees, func(a *fakeAssignee) bool { return a.group == g.ID })
			cleared := slices.Contains(h.events(g), string(EventAssigneesChanged))
			if w.assignees != kept || w.assignees != g.Unclaimed || (from == StatusFiring && w.assignees == cleared) {
				t.Errorf("assignees kept %v, cleared %v, unclaimed %v", kept, cleared, g.Unclaimed)
			}
			e := h.only(t, g, EventAttached)
			if e.Kind != "status" || e.Loudness.String != "quiet" || len(e.Mentions) != 0 ||
				e.FromStatus.String != string(from) || e.ToStatus.String != string(w.status) ||
				e.OwnerUserID.Int64 != w.owner || e.PreviousOwnerUserID.Int64 != w.previous ||
				e.OtherAlertGroupID != i8(m.ID) || e.ActorUserID != i8(bobID) || e.Transport != "ui" ||
				e.SystemEvent.Valid {
				t.Errorf("attached %+v", e.InsertTimelineEntryParams)
			}
			me := h.last(t, m)
			if me.Kind != "system" || me.Event.String != string(EventAlertGroupAttached) ||
				me.SystemEvent.String != string(SystemAlertGroupAttached) || me.Loudness.String != "quiet" ||
				len(me.Mentions) != 0 || me.OtherAlertGroupID != i8(g.ID) || me.ActorUserID != i8(bobID) ||
				me.Transport != "ui" {
				t.Errorf("alert_group_attached %+v", me.InsertTimelineEntryParams)
			}
			if len(h.db.audit) != 1 || h.db.audit[0].Action != ActionAttached ||
				h.db.audit[0].ResourcePublicID.String != g.PublicID || h.db.audit[0].Transport != "ui" ||
				h.db.audit[0].ActorUserID != i8(bobID) ||
				!strings.Contains(string(h.db.audit[0].Details), `"main_alert_group":"`+m.PublicID+`"`) ||
				!strings.Contains(string(h.db.audit[0].Details), `"main_alert_group_number":1`) {
				t.Errorf("audit %+v", h.db.audit)
			}
			if n := len(h.db.locked); !slices.Equal(h.db.locked[n-2], []int64{m.ID}) ||
				!slices.Equal(h.db.locked[n-1], []int64{g.ID}) {
				t.Errorf("locked %v, want the main alert group first", h.db.locked)
			}
			if m.Status != mainBefore.Status || m.OwnerUserID != mainBefore.OwnerUserID ||
				m.SnoozeUntil != mainBefore.SnoozeUntil || m.AttachedToID.Valid {
				t.Errorf("the main alert group changed: %+v", m)
			}
			if r.Group.AttachedTo == nil || *r.Group.AttachedTo != (GroupRef{PublicID: m.PublicID, Number: m.Number,
				Title: m.Title}) || r.Group.AttachedCount != 0 {
				t.Errorf("the read names %+v, %d attached", r.Group.AttachedTo, r.Group.AttachedCount)
			}
			v, err := h.svc.Get(t.Context(), m.PublicID)
			if err != nil || v.AttachedCount != 1 || v.AttachedTo != nil || slices.Contains(v.Allowed(bobAttacher),
				CommandAttach) {
				t.Errorf("the main alert group reads %d attached, %+v, %v", v.AttachedCount, v.AttachedTo, err)
			}
		})
	}
}

// TestDetachKeepsTheStatus is C-37.FR-8 and C-37.AC-6: detaching an Alert Group attached to a main Alert Group
// acknowledged by Bob keeps it acknowledged by Bob, with its Snooze and Owner as they were, records detached on it and
// alert_group_detached on the main Alert Group, by the person, with one Audit log entry alert_group.detached naming
// both; the main Alert Group is locked first. Detach of an Alert Group that is not attached is refused with
// not_attached.
func TestDetachKeepsTheStatus(t *testing.T) {
	h := newHarness(t)
	h.people()
	m, g := h.firing(t, "main"), h.firing(t, "g")
	m.Status, m.OwnerUserID, m.AcknowledgedAt = "acknowledged", i8(bobID), ts(t0)
	if _, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(time.Hour)
	done := metrics.Commands.With(string(CommandDetach), "api", "done")
	before := done.Get()
	r, err := h.svc.Detach(t.Context(), robotAttacher, g.PublicID)
	if err != nil {
		t.Fatal(err)
	}
	if g.Status != "acknowledged" || g.OwnerUserID != i8(bobID) || g.AttachedToID.Valid || r.Group.AttachedTo != nil ||
		r.Group.Status != StatusAcknowledged || done.Get() != before+1 {
		t.Errorf("after detach: %s by %v attached to %v, counted %d", g.Status, g.OwnerUserID, g.AttachedToID,
			done.Get()-before)
	}
	e := h.last(t, g)
	if e.Event.String != string(EventDetached) || e.Kind != "status" || e.Loudness.String != "quiet" ||
		len(e.Mentions) != 0 || e.FromStatus.String != "acknowledged" || e.ToStatus.String != "acknowledged" ||
		e.OwnerUserID != i8(bobID) || e.OtherAlertGroupID != i8(m.ID) || e.ActorServiceAccountID != i8(robotID) ||
		e.Transport != "api" || e.TokenName.String != "ci" {
		t.Errorf("detached %+v", e.InsertTimelineEntryParams)
	}
	me := h.last(t, m)
	if me.Event.String != string(EventAlertGroupDetached) || me.SystemEvent.String != string(SystemAlertGroupDetached) ||
		me.Kind != "system" || me.Loudness.String != "quiet" || me.OtherAlertGroupID != i8(g.ID) ||
		me.ActorServiceAccountID != i8(robotID) {
		t.Errorf("alert_group_detached %+v", me.InsertTimelineEntryParams)
	}
	if n := len(h.db.audit); n != 2 || h.db.audit[1].Action != ActionDetached ||
		h.db.audit[1].ResourcePublicID.String != g.PublicID || h.db.audit[1].ActorServiceAccountID != i8(robotID) ||
		!strings.Contains(string(h.db.audit[1].Details), `"main_alert_group":"`+m.PublicID+`"`) {
		t.Errorf("audit %+v", h.db.audit)
	}
	if n := len(h.db.locked); !slices.Equal(h.db.locked[n-2], []int64{m.ID}) ||
		!slices.Equal(h.db.locked[n-1], []int64{g.ID}) {
		t.Errorf("locked %v, want the main alert group first", h.db.locked)
	}
	if v, err := h.svc.Get(t.Context(), m.PublicID); err != nil || v.AttachedCount != 0 {
		t.Errorf("the main alert group reads %d attached: %v", v.AttachedCount, err)
	}
	entries := len(h.db.entries)
	if _, err := h.svc.Detach(t.Context(), bobAttacher, g.PublicID); code(err) != CodeNotAttached ||
		len(h.db.entries) != entries {
		t.Errorf("detach of a detached alert group = %v", err)
	}
	if _, err := h.svc.Detach(t.Context(), bobAttacher, m.PublicID); code(err) != CodeNotAttached {
		t.Errorf("detach of the main alert group = %v", err)
	}
}

// TestDetachStartsOver is C-37.FR-8, FR-6, C-37.AC-5 and C-17.FR-1 in the dispatcher: a firing Alert Group whose chains
// ran Unclaimed before it was attached, detached by a person or by the system after its main Alert Group resolved by
// itself, starts its chains over at their first step in a new start of its chains and is no longer Unclaimed; where no
// chain applies, its ack timeout starts over from the Detach instead. A Detach that also ends the keeping back that it
// had only through its main Alert Group starts them once, at its release: one new start, one ack timeout.
func TestDetachStartsOver(t *testing.T) {
	for _, c := range []struct {
		name   string
		chains int
		kept   bool
		detach func(t *testing.T, h *harness, m, g *dbgen.LockGroupsRow)
	}{
		{"by a person", 1, false, func(t *testing.T, h *harness, _, g *dbgen.LockGroupsRow) { h.detach(t, g) }},
		{"by a person, no chain applying", 0, false,
			func(t *testing.T, h *harness, _, g *dbgen.LockGroupsRow) { h.detach(t, g) }},
		{"by the system", 1, false, func(t *testing.T, h *harness, _, _ *dbgen.LockGroupsRow) { h.resolve(t, 1) }},
		{"by the system, no chain applying", 0, false,
			func(t *testing.T, h *harness, _, _ *dbgen.LockGroupsRow) { h.resolve(t, 1) }},
		{"ending the keeping back", 1, true,
			func(t *testing.T, h *harness, _, g *dbgen.LockGroupsRow) { h.detach(t, g) }},
		{"ending the keeping back, no chain applying", 0, true,
			func(t *testing.T, h *harness, _, g *dbgen.LockGroupsRow) { h.detach(t, g) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			h.paging()
			f := h.withChains()
			f.n = c.chains
			keep := &fakeKeep{}
			h.svc.SetKeepBack(keep)
			m, g := h.firing(t, "m"), h.firing(t, "x")
			h.publish(t, m, t0)
			h.publish(t, g, t0)
			g.Unclaimed = c.chains > 0
			h.attach(t, g, m)
			if c.kept {
				m.KeptBack, h.db.maint().kept[m.ID] = true, []int64{71}
				g.KeptBack, h.db.maint().kept[g.ID] = true, []int64{71}
			}
			h.clock.Advance(time.Hour)
			from, gen, upserts := len(f.calls), g.ChainGeneration, h.db.upserts[timerKey(g.ID, TimerAckTimeout)]
			c.detach(t, h, m, g)
			got, d := f.sinceOf(from, g.ID), (*time.Time)(nil)
			if c.chains == 0 {
				d, _ = h.ackTimer(g)
			}
			switch {
			case g.AttachedToID.Valid || g.Status != "firing" || g.KeptBack:
				t.Errorf("detached: attached %v, %s, kept back %v", g.AttachedToID, g.Status, g.KeptBack)
			case !slices.Equal(got, []string{"start all"}) || g.ChainGeneration != gen+1 || g.Unclaimed:
				t.Errorf("calls %q, generation %d from %d, unclaimed %v", got, g.ChainGeneration, gen, g.Unclaimed)
			case c.chains == 0 && (d == nil || !d.Equal(t0.Add(time.Hour+15*time.Minute)) ||
				h.db.upserts[timerKey(g.ID, TimerAckTimeout)] != upserts+1):
				t.Errorf("ack timeout %v, set %d times", d, h.db.upserts[timerKey(g.ID, TimerAckTimeout)]-upserts)
			case c.chains > 0 && g.AckTimeoutStartedAt.Valid:
				t.Errorf("an ack timeout beside the chains from %v", g.AckTimeoutStartedAt)
			}
			if c.kept && h.maintenanceEntries(g)[len(h.maintenanceEntries(g))-1] !=
				endedBy(true, "71", CauseDetached) {
				t.Errorf("the release %v", h.maintenanceEntries(g))
			}
		})
	}
}

// TestAttachLimit is C-37.FR-16 and C-37.AC-11: with alert_group.attach_max Alert Groups attached to a main one, the
// next Attach is refused with attach_limit_reached; the setting is read at the moment of each Attach, so a larger value
// lets the same Attach through afterwards and a smaller one refuses the next. Detached Alert Groups do not count.
func TestAttachLimit(t *testing.T) {
	h := newHarness(t)
	h.people()
	m := h.firing(t, "main")
	var gs []*dbgen.LockGroupsRow
	for _, c := range []string{"a", "b", "c", "d"} {
		gs = append(gs, h.firing(t, c))
	}
	attach := func(g *dbgen.LockGroupsRow) error {
		_, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID)
		return err
	}
	if h.svc.attachMax != AttachMax || AttachMax != 100 {
		t.Errorf("attach_max %d, %d", h.svc.attachMax, AttachMax)
	}
	h.svc.attachMax = 2
	if err := errors.Join(attach(gs[0]), attach(gs[1])); err != nil {
		t.Fatal(err)
	}
	if err := attach(gs[2]); code(err) != CodeAttachLimitReached {
		t.Fatalf("the third attach = %v", err)
	}
	h.svc.attachMax = 3
	if err := attach(gs[2]); err != nil {
		t.Fatalf("the third attach after attach_max rose = %v", err)
	}
	h.svc.attachMax = 2
	if err := attach(gs[3]); code(err) != CodeAttachLimitReached {
		t.Errorf("the fourth attach after attach_max fell = %v", err)
	}
	if _, err := h.svc.Detach(t.Context(), bobAttacher, gs[0].PublicID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Detach(t.Context(), bobAttacher, gs[1].PublicID); err != nil {
		t.Fatal(err)
	}
	if err := attach(gs[3]); err != nil {
		t.Errorf("an attach after two detaches = %v", err)
	}
}

// TestAttachPermissionAndLookups is C-37.FR-1, C-37.FR-2 and C-37.AC-4: Attach and Detach need alert-groups:attach,
// refused for a Viewer with forbidden before anything is read; a Service account may attach, its token named on the
// entries, and the Alert Group it attaches to an acknowledged main one is acknowledged by that main one's Owner; a main
// Alert Group or an Alert Group that does not exist in the Organization, or an id that is no Alert Group's, is not
// found, counted as failed.
func TestAttachPermissionAndLookups(t *testing.T) {
	h := newHarness(t)
	h.people()
	m, g := h.firing(t, "main"), h.firing(t, "g")
	locks := h.db.calls["LockGroups"]
	for _, c := range []Caller{carol, alice} {
		if _, err := h.svc.Attach(t.Context(), c, g.PublicID, m.PublicID); code(err) != CodeForbidden {
			t.Errorf("attach by %s = %v", c.Actor.PublicID, err)
		}
		if _, err := h.svc.Detach(t.Context(), c, g.PublicID); code(err) != CodeForbidden {
			t.Errorf("detach by %s = %v", c.Actor.PublicID, err)
		}
		_, err := h.svc.Attach(t.Context(), c, g.PublicID, m.PublicID)
		if f, ok := errors.AsType[*ForbiddenError](err); !ok || f.Permission != PermissionAttach {
			t.Errorf("forbidden %v", err)
		}
	}
	if h.db.calls["LockGroups"] != locks || len(h.db.audit) != 0 {
		t.Error("a forbidden attach read or wrote")
	}
	failed, detachFailed := metrics.Commands.With(string(CommandAttach), "api", "failed"),
		metrics.Commands.With(string(CommandDetach), "api", "failed")
	before, detachBefore := failed.Get(), detachFailed.Get()
	for _, ids := range [][2]string{{g.PublicID, "AGZZZZZZZZZZZZ"}, {"AGZZZZZZZZZZZZ", m.PublicID},
		{g.PublicID, "nonsense"}, {"nonsense", m.PublicID}} {
		if _, err := h.svc.Attach(t.Context(), robotAttacher, ids[0], ids[1]); !errors.Is(err, ErrNotFound) {
			t.Errorf("attach %s to %s = %v", ids[0], ids[1], err)
		}
	}
	if _, err := h.svc.Detach(t.Context(), robotAttacher, "AGZZZZZZZZZZZZ"); !errors.Is(err, ErrNotFound) {
		t.Errorf("detach of an unknown alert group = %v", err)
	}
	if failed.Get() != before+4 || detachFailed.Get() != detachBefore+1 {
		t.Errorf("counted %d and %d failed", failed.Get()-before, detachFailed.Get()-detachBefore)
	}
	m.Status, m.OwnerUserID, m.AcknowledgedAt = "acknowledged", i8(bobID), ts(t0)
	if _, err := h.svc.Attach(t.Context(), robotAttacher, g.PublicID, m.PublicID); err != nil {
		t.Fatal(err)
	}
	e := h.only(t, g, EventAttached)
	if g.Status != "acknowledged" || g.OwnerUserID != i8(bobID) || e.ActorServiceAccountID != i8(robotID) ||
		e.TokenName.String != "ci" || e.Transport != "api" || h.db.audit[0].TokenName.String != "ci" {
		t.Errorf("the robot's attach: %s by %v, entry %+v", g.Status, g.OwnerUserID, e.InsertTimelineEntryParams)
	}
	if !strings.Contains(h.log.String(), `"event":"command_executed","command":"attach","group":"`+g.PublicID+
		`","actor":"SAAAAAAAAAAA20","transport":"api","outcome":"done"`) {
		t.Errorf("log %s", h.log)
	}
	// Detach has no bulk form; the bulk Attach is TestBulkAttach's.
	if _, err := h.svc.Bulk(t.Context(), robotAttacher, BulkRequest{Command: CommandDetach,
		IDs: []string{g.PublicID}}); code(err) != "/command invalid_format" {
		t.Errorf("bulk detach = %v", err)
	}
}

// A rolling update blocks Attach after its Permission check. The replica's record expires on the real clock.
func TestAttachDuringUpgrade(t *testing.T) {
	h := newHarness(t)
	h.people()
	g, m := h.firing(t, "g"), h.firing(t, "main")
	realClock := clock.NewManual(t0)
	h.svc.real = realClock
	h.db.olderReplicaRefresh = realClock.Now()
	h.clock.Advance(time.Hour)
	ctx := t.Context()
	attach := func(c Caller) error {
		_, err := h.svc.Attach(ctx, c, g.PublicID, m.PublicID)
		return err
	}
	const query = "AttachmentUpgradeInProgress"
	if err := attach(carol); code(err) != CodeForbidden || h.db.calls[query] != 0 {
		t.Fatalf("forbidden attach: %v, %d replica checks", err, h.db.calls[query])
	}
	reads, entries := h.db.calls["GetGroupID"], len(h.db.entries)
	realClock.Advance(keyring.LiveExpiry - time.Second)
	if err := attach(bobAttacher); !errors.Is(err, ErrAttachmentUpgradeInProgress) || h.db.calls[query] != 1 ||
		h.db.calls["GetGroupID"] != reads || len(h.db.audit) != 0 || len(h.db.entries) != entries || g.AttachedToID.Valid {
		t.Fatalf("attach during upgrade: %v, %d replica checks, %v", err, h.db.calls[query], g.AttachedToID)
	}
	if _, err := h.svc.Acknowledge(ctx, bobAttacher, m.PublicID); err != nil || h.db.calls[query] != 1 {
		t.Fatalf("acknowledge during upgrade: %v, %d replica checks", err, h.db.calls[query])
	}
	realClock.Advance(time.Second)
	h.db.fail[query] = errBoom
	if err := attach(bobAttacher); !errors.Is(err, errBoom) || g.AttachedToID.Valid {
		t.Fatalf("failed replica check: %v, %v", err, g.AttachedToID)
	}
	delete(h.db.fail, query)
	if err := attach(bobAttacher); err != nil || g.AttachedToID != i8(m.ID) {
		t.Fatalf("attach at expiry: %v, %v", err, g.AttachedToID)
	}
	h.db.olderReplicaRefresh = realClock.Now()
	if _, err := h.svc.Detach(ctx, bobAttacher, g.PublicID); err != nil || g.AttachedToID.Valid || h.db.calls[query] != 3 {
		t.Errorf("detach during upgrade: %v, %v, %d replica checks", err, g.AttachedToID, h.db.calls[query])
	}
}

// deadlock is the error PostgreSQL ends a transaction with to break a deadlock.
var deadlock = &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}

// TestAttachRunsAgainAfterADeadlock is C-37.FR-3 on the fake: two Attaches that cross lock the pair in opposite orders,
// and PostgreSQL ends one of them; that one runs again and succeeds, up to three runs; a deadlock in every run returns
// the error of the last, and a Detach whose Alert Group was attached to another main Alert Group between its unlocked
// read and its locks runs again and detaches it from that one.
func TestAttachRunsAgainAfterADeadlock(t *testing.T) {
	h := newHarness(t)
	h.people()
	m, g := h.firing(t, "main"), h.firing(t, "g")
	h.db.before["CountAttachedGroups"] = func() {
		h.db.fail["CountAttachedGroups"] = deadlock
		h.db.before["GetGroupID"] = func() { delete(h.db.fail, "CountAttachedGroups") }
	}
	reads := h.db.calls["GetGroupID"]
	if _, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID); err != nil ||
		!g.AttachedToID.Valid || h.db.calls["GetGroupID"]-reads != 4 {
		t.Errorf("attach after a deadlock = %v, %d reads", err, h.db.calls["GetGroupID"]-reads)
	}
	other := h.firing(t, "other")
	h.db.fail["CountAttachedGroups"] = deadlock
	reads = h.db.calls["GetGroupID"]
	failed, done := metrics.Commands.With(string(CommandAttach), "ui", "failed"),
		metrics.Commands.With(string(CommandAttach), "ui", "done")
	failedBefore, doneBefore := failed.Get(), done.Get()
	if _, err := h.svc.Attach(t.Context(), bobAttacher, other.PublicID, m.PublicID); !errors.Is(err, deadlock) ||
		h.db.calls["GetGroupID"]-reads != 6 || other.AttachedToID.Valid {
		t.Errorf("attach in a deadlock = %v after %d reads", err, h.db.calls["GetGroupID"]-reads)
	}
	if failed.Get() != failedBefore+1 || done.Get() != doneBefore {
		t.Errorf("an attach out of retries counted %d failed, %d done", failed.Get()-failedBefore,
			done.Get()-doneBefore)
	}
	delete(h.db.fail, "CountAttachedGroups")

	// g is attached to m; it is detached and attached to second between the Detach's read and its locks.
	second := h.firing(t, "second")
	h.db.before["LockGroups"] = func() { g.AttachedToID = i8(second.ID) }
	if _, err := h.svc.Detach(t.Context(), bobAttacher, g.PublicID); err != nil || g.AttachedToID.Valid {
		t.Fatalf("detach after a change of main = %v", err)
	}
	if h.last(t, second).Event.String != string(EventAlertGroupDetached) ||
		h.last(t, m).Event.String == string(EventAlertGroupDetached) {
		t.Errorf("detached from %v and %v", h.events(m), h.events(second))
	}

	// A main Alert Group that changes under every run of a Detach: the error after the last, counted as failed.
	g.AttachedToID = i8(m.ID)
	var flip func()
	flip = func() {
		if g.AttachedToID == i8(m.ID) {
			g.AttachedToID = i8(second.ID)
		} else {
			g.AttachedToID = i8(m.ID)
		}
		h.db.before["LockGroups"] = func() { h.db.before["LockGroups"] = flip }
	}
	h.db.before["LockGroups"] = flip
	detachFailed := metrics.Commands.With(string(CommandDetach), "ui", "failed")
	before := detachFailed.Get()
	if _, err := h.svc.Detach(t.Context(), bobAttacher, g.PublicID); !errors.Is(err, errMainChanged) ||
		detachFailed.Get() != before+1 || !g.AttachedToID.Valid {
		t.Errorf("detach whose main alert group keeps changing = %v, counted %d", err, detachFailed.Get()-before)
	}
}

// TestAttachFailures: a query of Attach or Detach that fails fails the Command, which is neither counted as done nor
// logged as executed; a read of the Alert Group after a committed Attach that fails returns its error.
func TestAttachFailures(t *testing.T) {
	for _, q := range []string{"GetGroupID", "ShareTeamEvaluation", "LockGroups", "CountAttachedGroups", "GetGroupRef",
		"PeekAttachedTo", "InsertTimelineEntry", "SaveGroup"} {
		t.Run(q, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			m, g, top := h.firing(t, "main"), h.firing(t, "g"), h.firing(t, "top")
			fail := errors.New("down")
			h.db.fail[q] = fail
			var err error
			switch q {
			case "GetGroupRef":
				m.AttachedToID = i8(top.ID)
				_, err = h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID)
			case "PeekAttachedTo":
				_, err = h.svc.Detach(t.Context(), bobAttacher, g.PublicID)
			default:
				_, err = h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID)
			}
			if !errors.Is(err, fail) || strings.Contains(h.log.String(), "command_executed") {
				t.Errorf("%s fails: %v", q, err)
			}
		})
	}
	t.Run("the locks of a detach", func(t *testing.T) {
		h := newHarness(t)
		h.people()
		m, g := h.firing(t, "main"), h.firing(t, "g")
		g.AttachedToID = i8(m.ID)
		fail := errors.New("down")
		h.db.fail["LockGroups"] = fail
		if _, err := h.svc.Detach(t.Context(), bobAttacher, g.PublicID); !errors.Is(err, fail) {
			t.Errorf("detach whose lock of the main alert group fails = %v", err)
		}
		delete(h.db.fail, "LockGroups")
		h.db.before["LockGroups"] = func() {
			h.db.before["LockGroups"] = func() { h.db.fail["LockGroups"] = fail }
		}
		if _, err := h.svc.Detach(t.Context(), bobAttacher, g.PublicID); !errors.Is(err, fail) ||
			!g.AttachedToID.Valid {
			t.Errorf("detach whose lock of the alert group fails = %v", err)
		}
	})
	t.Run("the read after it", func(t *testing.T) {
		h := newHarness(t)
		h.people()
		m, g := h.firing(t, "main"), h.firing(t, "g")
		fail := errors.New("down")
		h.db.fail["GetGroup"] = fail
		if _, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID); !errors.Is(err, fail) ||
			!g.AttachedToID.Valid || !strings.Contains(h.log.String(), `"command_executed","command":"attach"`) {
			t.Errorf("attach whose read fails = %v", err)
		}
	})
	t.Run("an alert group gone", func(t *testing.T) {
		h := newHarness(t)
		h.people()
		m, g := h.firing(t, "main"), h.firing(t, "g")
		h.db.before["LockGroups"] = func() { delete(h.db.groups, m.ID) }
		if _, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID); !errors.Is(err, ErrNotFound) {
			t.Errorf("attach to a main alert group gone = %v", err)
		}
		h.db.groups[m.ID] = m
		h.db.before["PeekAttachedTo"] = func() { delete(h.db.groups, g.ID) }
		if _, err := h.svc.Detach(t.Context(), bobAttacher, g.PublicID); !errors.Is(err, ErrNotFound) {
			t.Errorf("detach of an alert group gone = %v", err)
		}
	})
}

// TestAttachDetails: the Audit log details of Attach name the main Alert Group by public_id and #N.
func TestAttachDetails(t *testing.T) {
	var d map[string]any
	if err := json.Unmarshal(mustJSON(t, mainDetails(&Group{PublicID: "AGAAAAAAAAAAA1", Number: 1287})), &d); err != nil ||
		d["main_alert_group"] != "AGAAAAAAAAAAA1" || d["main_alert_group_number"] != float64(1287) {
		t.Errorf("details %v %v", d, err)
	}
	if copyTime(nil) != nil || copyID(nil) != nil {
		t.Error("copies of nil")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestAttachLocksOwner covers the order of C-03.FR-13 and C-37.FR-3. The prospective Owner is locked before the
// pair, and a Takeover or first acknowledgement between lookup and lock starts the transaction over.
func TestAttachLocksOwner(t *testing.T) {
	for _, takeover := range []bool{true, false} {
		h := newHarness(t)
		h.people()
		g, m := h.firing(t, "g"), h.firing(t, "main")
		wantLocks := 1
		if takeover {
			h.acknowledge(m)
			wantLocks++
		}
		locks := len(h.db.locked)
		h.db.before["LockGroups"] = func() {
			if got := h.db.calls["LockActiveUser"]; got != wantLocks-1 {
				t.Errorf("takeover %v: %d user locks before the main alert group", takeover, got)
			}
			m.Status, m.OwnerUserID, m.AcknowledgedAt = "acknowledged", i8(bobID), ts(t0)
			h.db.before["LockActiveUser"] = func() {
				h.db.before["LockGroups"] = func() {
					if len(h.db.locked) != locks+2 {
						t.Error("the second owner was locked out of order")
					}
				}
			}
		}
		if _, err := h.svc.Attach(t.Context(), robotAttacher, g.PublicID, m.PublicID); err != nil {
			t.Fatal(err)
		}
		if h.db.calls["LockActiveUser"] != wantLocks || len(h.db.locked) != locks+4 ||
			g.OwnerUserID != i8(bobID) || g.FirstAcknowledgedByUserID != i8(bobID) || len(h.db.audit) != 1 {
			t.Fatalf("takeover %v: %d user locks, locked %v, owner %v, first by %v, %d audit entries",
				takeover, h.db.calls["LockActiveUser"], h.db.locked[locks:], g.OwnerUserID,
				g.FirstAcknowledgedByUserID, len(h.db.audit))
		}
	}
}

// An inactive candidate is never copied to the attached Alert Group, even if every attempt finds the same Owner.
// A refusal on the locked pair takes precedence over a retry (C-37.FR-2).
func TestAttachInactiveOwner(t *testing.T) {
	h := newHarness(t)
	h.people()
	g, m := h.firing(t, "g"), h.firing(t, "main")
	h.acknowledge(m)
	u := h.db.users[owner]
	u.Status = "disabled"
	h.db.users[owner] = u
	attach := func() error {
		_, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID)
		return err
	}
	if err := attach(); !errors.Is(err, errOwnerChanged) || h.db.calls["LockActiveUser"] != 3 ||
		g.AttachedToID.Valid || g.OwnerUserID.Valid || len(h.db.audit) != 0 {
		t.Fatalf("attach with disabled owner: %v, %d locks, owner %v, %d audit entries", err,
			h.db.calls["LockActiveUser"], g.OwnerUserID, len(h.db.audit))
	}
	h.db.fail["LockActiveUser"] = errBoom
	if err := attach(); !errors.Is(err, errBoom) || h.db.calls["LockActiveUser"] != 4 {
		t.Fatalf("owner lock failure: %v, %d locks", err, h.db.calls["LockActiveUser"])
	}
	delete(h.db.fail, "LockActiveUser")
	resolveRow(g)
	if err := attach(); code(err) != CodeAlreadyResolved || h.db.calls["LockActiveUser"] != 5 {
		t.Fatalf("attach of a resolved alert group: %v, %d locks", err, h.db.calls["LockActiveUser"])
	}
}

// TestAttachTimeToAck checks that only the first acknowledgement contributes to the histogram, once both changes
// commit, on the Route of the attached Alert Group even when the main Alert Group has another Route.
func TestAttachTimeToAck(t *testing.T) {
	h := newHarness(t)
	h.people()
	const mainRoute, route = "RTATTACHAAAAA1", "RTATTACHAAAAA2"
	h.db.routes[2].PublicID, h.db.routes[3].PublicID = route, mainRoute
	metrics.AlertGroupTimeToAck.With(mainRoute).Reset()
	metrics.AlertGroupTimeToAck.With(route).Reset()
	a := h.alert(3, "warning", map[string]string{"alertname": "A", "cluster": "main"})
	h.changes(t, ingest.ChangeFired, a)
	m := h.groupOf(t, a)
	h.acknowledge(m)
	g, other := h.firing(t, "g"), h.firing(t, "other")
	h.clock.Advance(75 * time.Second)
	check := func(count, sum string) {
		t.Helper()
		body := metricsText(t)
		for _, sample := range []string{`count{route="` + mainRoute + `"} 0`, `count{route="` + route + `"} ` + count,
			`sum{route="` + route + `"} ` + sum} {
			if !strings.Contains(body, "muster_alert_group_time_to_ack_seconds_"+sample+"\n") {
				t.Errorf("missing time to ack sample %s", sample)
			}
		}
	}
	// The main Alert Group fails to save after the first acknowledgement has been queued.
	h.db.before["SaveGroup"] = func() {
		h.db.before["SaveGroup"] = func() { h.db.fail["SaveGroup"] = errBoom }
	}
	if _, err := h.svc.Attach(t.Context(), bobAttacher, other.PublicID, m.PublicID); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	check("0", "0")
	delete(h.db.fail, "SaveGroup")
	if _, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID); err != nil {
		t.Fatal(err)
	}
	check("1", "75")
	h.clock.Advance(time.Minute)
	if _, err := h.svc.Detach(t.Context(), bobAttacher, g.PublicID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID); err != nil {
		t.Fatal(err)
	}
	check("1", "75")
}

// TestMoveRetriesDeadlocks checks that a move that loses a deadlock with Attach repeats the whole transaction,
// including the Route locks. Other errors are returned immediately.
func TestMoveRetriesDeadlocks(t *testing.T) {
	h := newHarness(t)
	g := h.firing(t, "g")
	by := Requester{Actor: audit.System, Transport: audit.TransportSystem}
	move := func() (int, error) { return h.svc.MoveOpenAlertGroups(t.Context(), by, "RTDBAAAAAAAAAA") }
	h.db.fail["LockGroups"] = errBoom
	if _, err := move(); !errors.Is(err, errBoom) || h.db.calls["LockDefaultRoute"] != 1 {
		t.Fatalf("move: %v, %d attempts", err, h.db.calls["LockDefaultRoute"])
	}
	h.db.fail["LockGroups"] = deadlock
	if n, err := move(); !errors.Is(err, deadlock) || n != 0 || h.db.calls["LockDefaultRoute"] != 4 ||
		g.RouteID != 2 || len(h.db.audit) != 0 {
		t.Fatalf("move: %d, %v, %d attempts, route %d", n, err, h.db.calls["LockDefaultRoute"]-1, g.RouteID)
	}
	h.db.before["LockGroups"] = func() {
		h.db.before["LockDefaultRoute"] = func() { delete(h.db.fail, "LockGroups") }
	}
	if n, err := move(); err != nil || n != 1 || h.db.calls["LockDefaultRoute"] != 6 ||
		g.RouteID != 1 || len(h.db.audit) != 1 {
		t.Fatalf("move: %d, %v, %d attempts, route %d", n, err, h.db.calls["LockDefaultRoute"]-4, g.RouteID)
	}
}
