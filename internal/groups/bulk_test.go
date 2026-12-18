// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/metrics"
)

// outcomes are the outcome, code and message of each item.
func outcomes(items []BulkItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = string(it.Outcome) + " " + it.Code + " " + it.Message
	}
	return out
}

// TestBulkResolve is C-10.AC-11: a bulk Resolve of three Alert Groups, one already resolved, resolves two, refuses
// one with already_resolved and writes two Audit log entries; an unknown id fails with not found, in request order.
func TestBulkResolve(t *testing.T) {
	h := newHarness(t)
	h.people()
	a, b, c := h.firing(t, "a"), h.firing(t, "b"), h.firing(t, "c")
	if _, err := h.svc.Resolve(t.Context(), alice, c.PublicID, nil); err != nil {
		t.Fatal(err)
	}
	audits := len(h.db.audit)
	items, err := h.svc.Bulk(t.Context(), bobToken, BulkRequest{Command: CommandResolve,
		IDs: []string{a.PublicID, b.PublicID, c.PublicID, "AGZZZZZZZZZZZZ"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"done  ", "done  ", "refused already_resolved already resolved", "failed not_found not found"}
	if got := outcomes(items); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("outcomes %q", got)
	}
	if *items[0].Number != a.Number || *items[2].Number != c.Number || items[3].Number != nil ||
		items[3].PublicID != "AGZZZZZZZZZZZZ" {
		t.Errorf("items %+v", items)
	}
	if n := len(h.db.audit) - audits; n != 2 || h.db.audit[audits].Action != ActionResolved ||
		h.db.audit[audits].TokenName.String != "script" || h.db.audit[audits].Transport != "api" {
		t.Errorf("%d audit entries %+v", n, h.db.audit[audits:])
	}
	if a.Status != "resolved" || b.Status != "resolved" {
		t.Errorf("statuses %s %s", a.Status, b.Status)
	}
}

// TestBulkAcknowledge is C-10.AC-15 and C-10.AC-18: a bulk Acknowledge by Bob of three firing Alert Groups, one owned
// by Alice, acknowledges two and skips the third "skipped: owned by Alice" without a takeover; one Bob owns already
// is unchanged; a Service account is refused for every item with owner_must_be_user.
func TestBulkAcknowledge(t *testing.T) {
	h := newHarness(t)
	h.people()
	a, b, c, d := h.firing(t, "a"), h.firing(t, "b"), h.firing(t, "c"), h.firing(t, "d")
	if _, err := h.svc.Acknowledge(t.Context(), alice, c.PublicID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Acknowledge(t.Context(), bob, d.PublicID); err != nil {
		t.Fatal(err)
	}
	ids := []string{a.PublicID, b.PublicID, c.PublicID, d.PublicID}
	items, err := h.svc.Bulk(t.Context(), bob, BulkRequest{Command: CommandAcknowledge, IDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	want := "done  |done  |skipped owned_by_other skipped: owned by Alice|unchanged  "
	if got := strings.Join(outcomes(items), "|"); got != want {
		t.Errorf("outcomes %q", got)
	}
	if c.OwnerUserID != i8(owner) || a.OwnerUserID != i8(bobID) {
		t.Errorf("owners %v %v", c.OwnerUserID, a.OwnerUserID)
	}
	for _, g := range []*dbgen.LockGroupsRow{a, b, c, d} {
		for _, e := range h.entriesOf(g) {
			if e.Event.String == "takeover" {
				t.Errorf("a takeover on #%d", g.Number)
			}
		}
	}
	items, err = h.svc.Bulk(t.Context(), robot, BulkRequest{Command: CommandAcknowledge, IDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Outcome != BulkRefused || it.Code != CodeOwnerMustBeUser {
			t.Errorf("robot %+v", it)
		}
	}
	// The name of an Owner that cannot be read.
	h.db.fail["ListUserRefs"] = errBoom
	if _, err := h.svc.Bulk(t.Context(), bob, BulkRequest{Command: CommandAcknowledge, IDs: ids[2:3]}); !errors.Is(err,
		errBoom) {
		t.Errorf("owner name failing = %v", err)
	}
	delete(h.db.fail, "ListUserRefs")
	delete(h.db.users, owner)
	if items, err := h.svc.Bulk(t.Context(), bob, BulkRequest{Command: CommandAcknowledge, IDs: ids[2:3]}); err != nil ||
		items[0].Message != "skipped: owned by another user" {
		t.Errorf("an owner without a row = %v %+v", err, items)
	}
}

// TestBulkRequest covers C-10.AC-17 and C-10.FR-14. The Permission of the command is checked once for the whole
// request before the number of ids and the arguments. A Snooze needs its end.
func TestBulkRequest(t *testing.T) {
	h := newHarness(t)
	h.people()
	a := h.firing(t, "a")
	ids := []string{a.PublicID}
	future := h.clock.Now().Add(time.Hour)
	for _, c := range []struct {
		r    BulkRequest
		want string
	}{
		{BulkRequest{Command: CommandUnresolve, IDs: ids}, "/command invalid_format"},
		{BulkRequest{Command: CommandAddNote, IDs: ids}, "/command invalid_format"},
		{BulkRequest{Command: "nonsense", IDs: ids}, "/command invalid_format"},
		{BulkRequest{Command: CommandResolve}, "/alert_group_ids out_of_range"},
		{BulkRequest{Command: CommandResolve, IDs: make([]string, BulkMax+1)}, "/alert_group_ids out_of_range"},
		{BulkRequest{Command: CommandSnooze, IDs: ids}, "/snooze required"},
		{BulkRequest{Command: CommandSnooze, IDs: ids, Snooze: &SnoozeEnd{}}, "/snooze one_of_required"},
		{BulkRequest{Command: CommandSnooze, IDs: ids, Snooze: &SnoozeEnd{Until: ptr(t0.Add(-time.Hour))}},
			"/snooze/until out_of_range"},
		{BulkRequest{Command: CommandResolve, IDs: ids, Note: ptr("")}, "/note required"},
	} {
		if _, err := h.svc.Bulk(t.Context(), alice, c.r); code(err) != c.want {
			t.Errorf("%+v = %v, want %s", c.r, err, c.want)
		}
	}
	locks := h.db.calls["LockGroups"]
	if _, err := h.svc.Bulk(t.Context(), carol, BulkRequest{Command: CommandSnooze, IDs: ids}); code(err) !=
		CodeForbidden {
		t.Errorf("a viewer's bulk snooze without its end = %v", err)
	}
	_, err := h.svc.Bulk(t.Context(), carol, BulkRequest{Command: CommandResolve, IDs: ids})
	if f, ok := errors.AsType[*ForbiddenError](err); !ok || f.Permission != PermissionResolve ||
		h.db.calls["LockGroups"] != locks {
		t.Errorf("a viewer's bulk resolve = %v", err)
	}
	if !strings.Contains(h.log.String(), `"event":"command_refused","command":"resolve","group":"","actor":"SRAAAAAAAAAAB1"`) {
		t.Errorf("log %s", h.log)
	}
	if items, err := h.svc.Bulk(t.Context(), alice, BulkRequest{Command: CommandUnsnooze, IDs: ids,
		Note: ptr("ignored")}); err != nil || items[0].Code != CodeNotSnoozed {
		t.Errorf("a note on another command = %v %+v", err, items)
	}
	items, err := h.svc.Bulk(t.Context(), alice, BulkRequest{Command: CommandSnooze, IDs: ids,
		Snooze: &SnoozeEnd{Until: &future}})
	if err != nil || items[0].Outcome != BulkDone || !a.SnoozeUntil.Time.Equal(future) {
		t.Fatalf("bulk snooze = %v %+v", err, items)
	}
	items, err = h.svc.Bulk(t.Context(), alice, BulkRequest{Command: CommandUnsnooze, IDs: ids})
	if err != nil || items[0].Outcome != BulkDone || a.Status != "firing" {
		t.Errorf("bulk unsnooze = %v %+v", err, items)
	}
	h.db.fail["LockGroups"] = errBoom
	if _, err := h.svc.Bulk(t.Context(), alice, BulkRequest{Command: CommandResolve, IDs: ids}); !errors.Is(err,
		errBoom) {
		t.Errorf("a failing item = %v", err)
	}
}

// TestBulkAttach is C-37.FR-13, C-37.AC-11 and C-10.FR-14 revised for L2: a bulk Attach of three Alert Groups to a
// main one, one of them resolved, attaches two and refuses one with already_resolved, each item in the order of the
// request in a transaction of its own with its own Audit log entry and its #N, the main Alert Group recording
// alert_group_attached for each; with alert_group.attach_max reached the next item gets attach_limit_reached, the main
// Alert Group itself attach_to_itself, an attached main Alert Group main_is_attached, and an unknown id not_found. Every
// item is counted and logged as the single Attach is.
func TestBulkAttach(t *testing.T) {
	h := newHarness(t)
	h.people()
	m := h.firing(t, "main")
	a, b, c := h.firing(t, "a"), h.firing(t, "b"), h.firing(t, "c")
	if _, err := h.svc.Acknowledge(t.Context(), bob, m.PublicID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Resolve(t.Context(), alice, b.PublicID, nil); err != nil {
		t.Fatal(err)
	}
	audits := len(h.db.audit)
	done, refused := metrics.Commands.With(string(CommandAttach), "ui", "done"),
		metrics.Commands.With(string(CommandAttach), "ui", "refused")
	doneBefore, refusedBefore := done.Get(), refused.Get()
	items, err := h.svc.Bulk(t.Context(), bobAttacher, BulkRequest{Command: CommandAttach, Main: ptr(m.PublicID),
		IDs: []string{a.PublicID, b.PublicID, c.PublicID}})
	if err != nil {
		t.Fatal(err)
	}
	want := "done  |refused already_resolved already resolved|done  "
	if got := strings.Join(outcomes(items), "|"); got != want {
		t.Errorf("outcomes %q", got)
	}
	if *items[0].Number != a.Number || *items[1].Number != b.Number || *items[2].Number != c.Number {
		t.Errorf("numbers %+v", items)
	}
	if a.AttachedToID != i8(m.ID) || c.AttachedToID != i8(m.ID) || b.AttachedToID.Valid ||
		a.Status != "acknowledged" || a.OwnerUserID != i8(bobID) {
		t.Errorf("a %v %s, b %v, c %v", a.AttachedToID, a.Status, b.AttachedToID, c.AttachedToID)
	}
	if n := len(h.db.audit) - audits; n != 2 || h.db.audit[audits].Action != ActionAttached ||
		h.db.audit[audits+1].Action != ActionAttached || h.db.audit[audits].Transport != "ui" {
		t.Errorf("%d audit entries %+v", n, h.db.audit[audits:])
	}
	if got := h.events(m); slices.Index(got, string(EventAlertGroupAttached)) < 0 ||
		len(slices.DeleteFunc(got, func(e string) bool { return e != string(EventAlertGroupAttached) })) != 2 {
		t.Errorf("alert_group_attached on the main alert group: %v", h.events(m))
	}
	if done.Get() != doneBefore+2 || refused.Get() != refusedBefore+1 {
		t.Errorf("counted %d done, %d refused", done.Get()-doneBefore, refused.Get()-refusedBefore)
	}
	if !strings.Contains(h.log.String(), `"event":"command_refused","command":"attach","group":"`+b.PublicID) {
		t.Errorf("log %s", h.log)
	}

	// The limit, the main Alert Group itself, an attached main Alert Group and an unknown id.
	d, e := h.firing(t, "d"), h.firing(t, "e")
	h.svc.attachMax = 3
	items, err = h.svc.Bulk(t.Context(), bobAttacher, BulkRequest{Command: CommandAttach, Main: ptr(m.PublicID),
		IDs: []string{d.PublicID, e.PublicID, m.PublicID, "AGZZZZZZZZZZZZ"}})
	if err != nil {
		t.Fatal(err)
	}
	want = "done  |refused attach_limit_reached #" + strconv.FormatInt(m.Number, 10) +
		" has 3 attached Alert Groups, as many as alert_group.attach_max allows|refused attach_to_itself an Alert " +
		"Group cannot be attached to itself|failed not_found not found"
	if got := strings.Join(outcomes(items), "|"); got != want {
		t.Errorf("outcomes %q", got)
	}
	if items[2].Number == nil || *items[2].Number != m.Number || items[3].Number != nil || e.AttachedToID.Valid {
		t.Errorf("items %+v, e attached to %v", items, e.AttachedToID)
	}
	items, err = h.svc.Bulk(t.Context(), bobAttacher, BulkRequest{Command: CommandAttach, Main: ptr(a.PublicID),
		IDs: []string{e.PublicID}})
	if err != nil || items[0].Code != CodeMainIsAttached || *items[0].Number != e.Number {
		t.Errorf("attach to an attached main alert group = %v %+v", err, items)
	}
}

// TestBulkAttachDuringUpgrade checks the whole request once, before any item. Other bulk commands keep working.
func TestBulkAttachDuringUpgrade(t *testing.T) {
	h := newHarness(t)
	h.people()
	a, b, main := h.firing(t, "a"), h.firing(t, "b"), h.firing(t, "main")
	h.db.olderReplicaRefresh = t0
	r := BulkRequest{Command: CommandAttach, Main: &main.PublicID, IDs: []string{a.PublicID, b.PublicID}}
	ctx := t.Context()
	const query = "AttachmentUpgradeInProgress"
	if _, err := h.svc.Bulk(ctx, carol, r); code(err) != CodeForbidden || h.db.calls[query] != 0 {
		t.Fatalf("forbidden bulk attach: %v, %d replica checks", err, h.db.calls[query])
	}
	reads, entries := h.db.calls["GetGroupID"], len(h.db.entries)
	items, err := h.svc.Bulk(ctx, bobAttacher, r)
	if !errors.Is(err, ErrAttachmentUpgradeInProgress) || items != nil || h.db.calls[query] != 1 ||
		h.db.calls["GetGroupID"] != reads || len(h.db.audit) != 0 || len(h.db.entries) != entries ||
		a.AttachedToID.Valid || b.AttachedToID.Valid {
		t.Fatalf("bulk attach during upgrade: %v, %+v, %d replica checks", err, items, h.db.calls[query])
	}
	items, err = h.svc.Bulk(ctx, bobAttacher, BulkRequest{Command: CommandAcknowledge, IDs: r.IDs})
	if err != nil || !slices.Equal(outcomes(items), []string{"done  ", "done  "}) || h.db.calls[query] != 1 {
		t.Fatalf("bulk acknowledge during upgrade: %v, %+v, %d replica checks", err, items, h.db.calls[query])
	}
	h.db.olderReplicaRefresh = time.Time{}
	items, err = h.svc.Bulk(ctx, bobAttacher, r)
	if err != nil || !slices.Equal(outcomes(items), []string{"done  ", "done  "}) || h.db.calls[query] != 2 {
		t.Errorf("bulk attach after upgrade: %v, %+v, %d replica checks", err, items, h.db.calls[query])
	}
}

// A retry locks the new Owner before the main Alert Group and the item. The next item uses that Owner as its
// candidate without looking up the main Alert Group by public_id again (C-37.FR-3, FR-13).
func TestBulkAttachOwnerChange(t *testing.T) {
	h := newHarness(t)
	h.people()
	a, b, m := h.firing(t, "a"), h.firing(t, "b"), h.firing(t, "main")
	reads, locks := h.db.calls["GetGroupID"], len(h.db.locked)
	h.db.before["LockGroups"] = func() {
		h.acknowledge(m)
		h.db.before["LockActiveUser"] = func() {
			if len(h.db.locked) != locks+2 {
				t.Error("the retry did not lock the new owner before the pair")
			}
		}
	}
	items, err := h.svc.Bulk(t.Context(), bobAttacher, BulkRequest{Command: CommandAttach, Main: ptr(m.PublicID),
		IDs: []string{a.PublicID, b.PublicID}})
	if err != nil || strings.Join(outcomes(items), "|") != "done  |done  " || a.OwnerUserID != i8(owner) ||
		b.OwnerUserID != i8(owner) || len(h.db.audit) != 2 {
		t.Fatalf("bulk attach after an acknowledgement = %v %+v, owners %v %v, %d audit entries", err, items,
			a.OwnerUserID, b.OwnerUserID, len(h.db.audit))
	}
	if got := h.db.calls["GetGroupID"] - reads; got != 4 || h.db.calls["LockActiveUser"] != 2 {
		t.Errorf("%d lookups, %d owner locks", got, h.db.calls["LockActiveUser"])
	}
	got := h.db.locked[locks:]
	want := []int64{m.ID, a.ID, m.ID, a.ID, m.ID, b.ID}
	if len(got) != len(want) || !slices.Equal(slices.Concat(got...), want) {
		t.Errorf("locked %v, want %v", got, want)
	}
}

// PostgreSQL broke a deadlock after the item was locked. A retry that cannot find the item or the original main
// Alert Group fails without the number of the rolled-back attempt, even if the main one's public_id is reused.
func TestBulkAttachGoneAfterDeadlock(t *testing.T) {
	for _, gone := range []string{"item", "main"} {
		t.Run(gone, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			m, a, b := h.firing(t, "main"), h.firing(t, "a"), h.firing(t, "b")
			other := h.firing(t, "other")
			h.db.before["CountAttachedGroups"] = func() {
				h.db.fail["CountAttachedGroups"] = deadlock
				h.db.before["GetGroupID"] = func() {
					delete(h.db.fail, "CountAttachedGroups")
					if gone == "main" {
						delete(h.db.groups, m.ID)
						other.PublicID = m.PublicID
					} else {
						delete(h.db.groups, a.ID)
					}
				}
			}
			failed := metrics.Commands.With(string(CommandAttach), "ui", "failed")
			before := failed.Get()
			items, err := h.svc.Bulk(t.Context(), bobAttacher, BulkRequest{Command: CommandAttach, Main: ptr(m.PublicID),
				IDs: []string{a.PublicID, b.PublicID}})
			if err != nil || len(items) != 2 || items[0].Outcome != BulkFailed || items[0].Code != CodeNotFound ||
				items[0].Number != nil || a.AttachedToID.Valid {
				t.Fatalf("first item after a deadlock = %v %+v", err, items)
			}
			if gone == "main" {
				if items[1].Outcome != BulkFailed || items[1].Number != nil || b.AttachedToID.Valid ||
					len(h.db.audit) != 0 || failed.Get() != before+2 {
					t.Errorf("a different main alert group was used: %+v, %d failures", items, failed.Get()-before)
				}
			} else if items[1].Outcome != BulkDone || b.AttachedToID != i8(m.ID) || len(h.db.audit) != 1 ||
				failed.Get() != before+1 {
				t.Errorf("next item = %+v, %d failures", items[1], failed.Get()-before)
			}
		})
	}
}

// TestBulkAttachRequest is C-37.FR-13 and C-10.FR-14: the Permission alert-groups:attach is checked once for the whole
// request, before its arguments and any Alert Group; the main Alert Group is required with attach, refused with any
// other command, and found once before the items, an unknown or malformed one being a FieldError; Detach has no bulk
// form.
func TestBulkAttachRequest(t *testing.T) {
	h := newHarness(t)
	h.people()
	m, a := h.firing(t, "main"), h.firing(t, "a")
	ids := []string{a.PublicID}
	reads := h.db.calls["GetGroupID"]
	for _, c := range []Caller{alice, carol} {
		for _, main := range []*string{nil, &m.PublicID} {
			_, err := h.svc.Bulk(t.Context(), c, BulkRequest{Command: CommandAttach, IDs: ids, Main: main})
			if f, ok := errors.AsType[*ForbiddenError](err); !ok || f.Permission != PermissionAttach {
				t.Errorf("a bulk attach without alert-groups:attach by %s = %v", c.Actor.PublicID, err)
			}
		}
	}
	if h.db.calls["GetGroupID"] != reads {
		t.Error("a forbidden bulk attach read an alert group")
	}
	for _, c := range []struct {
		r    BulkRequest
		want string
	}{
		{BulkRequest{Command: CommandAttach, IDs: ids}, "/main_alert_group_id required"},
		{BulkRequest{Command: CommandAttach, IDs: nil, Main: ptr(m.PublicID)}, "/alert_group_ids out_of_range"},
		{BulkRequest{Command: CommandAttach, IDs: make([]string, BulkMax+1), Main: ptr(m.PublicID)}, "/alert_group_ids out_of_range"},
		{BulkRequest{Command: CommandAcknowledge, IDs: ids, Main: ptr(m.PublicID)}, "/main_alert_group_id unsupported"},
		{BulkRequest{Command: CommandSnooze, IDs: ids, Main: ptr(m.PublicID)}, "/main_alert_group_id unsupported"},
		{BulkRequest{Command: CommandAttach, IDs: ids, Main: ptr("AGZZZZZZZZZZZZ")}, "/main_alert_group_id unknown_id"},
		{BulkRequest{Command: CommandAttach, IDs: ids, Main: ptr("nonsense")}, "/main_alert_group_id unknown_id"},
		{BulkRequest{Command: CommandDetach, IDs: ids}, "/command invalid_format"},
	} {
		if _, err := h.svc.Bulk(t.Context(), bobAttacher, c.r); code(err) != c.want {
			t.Errorf("%+v = %v, want %s", c.r, err, c.want)
		}
	}
	if a.AttachedToID.Valid || len(h.db.audit) != 0 {
		t.Error("a refused bulk attach changed an alert group")
	}
	h.db.fail["GetGroupID"] = errBoom
	if _, err := h.svc.Bulk(t.Context(), bobAttacher, BulkRequest{Command: CommandAttach, IDs: ids,
		Main: ptr(m.PublicID)}); !errors.Is(err, errBoom) {
		t.Errorf("a failed read of the main alert group = %v", err)
	}
	delete(h.db.fail, "GetGroupID")
	h.db.fail["CountAttachedGroups"] = errBoom
	if _, err := h.svc.Bulk(t.Context(), bobAttacher, BulkRequest{Command: CommandAttach, IDs: ids,
		Main: ptr(m.PublicID)}); !errors.Is(err, errBoom) {
		t.Errorf("a failing item = %v", err)
	}
}

// TestBulkRefusesAttached is C-37.FR-9, C-37.AC-4 and C-10.FR-14 revised for L2: a bulk Acknowledge, Resolve, Snooze
// or Unsnooze that includes an attached Alert Group refuses that item with alert_group_attached, naming its main
// Alert Group, and goes on with the others.
func TestBulkRefusesAttached(t *testing.T) {
	h := newHarness(t)
	h.people()
	m := h.firing(t, "main")
	// An attached Alert Group that Alice owns must be refused before a bulk Acknowledge by Bob can skip it.
	h.acknowledge(m)
	future := h.clock.Now().Add(time.Hour)
	for _, c := range []BulkRequest{
		{Command: CommandAcknowledge}, {Command: CommandResolve}, {Command: CommandSnooze,
			Snooze: &SnoozeEnd{Until: &future}}, {Command: CommandUnsnooze},
	} {
		g, other := h.firing(t, "g-"+string(c.Command)), h.firing(t, "o-"+string(c.Command))
		if _, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID); err != nil {
			t.Fatal(err)
		}
		if c.Command == CommandUnsnooze {
			if _, err := h.svc.Snooze(t.Context(), bob, other.PublicID, SnoozeEnd{Until: &future}); err != nil {
				t.Fatal(err)
			}
		}
		c.IDs = []string{g.PublicID, other.PublicID}
		items, err := h.svc.Bulk(t.Context(), bob, c)
		if err != nil {
			t.Fatal(err)
		}
		if items[0].Outcome != BulkRefused || items[0].Code != CodeAlertGroupAttached ||
			!strings.Contains(items[0].Message, "#"+strconv.FormatInt(m.Number, 10)) || *items[0].Number != g.Number ||
			items[1].Outcome != BulkDone {
			t.Errorf("bulk %s = %+v", c.Command, items)
		}
	}
}

// TestBulkSnoozePreset is C-10.FR-18 and C-10.AC-22 for a bulk Snooze: the check of the Snooze at /snooze, and the end
// of a preset computed once before the first Alert Group, so that every Alert Group gets the same end even when the
// business clock passes the start of the working day in between; each has its own Audit log entry naming the preset.
func TestBulkSnoozePreset(t *testing.T) {
	h := newHarness(t)
	h.people()
	a, b := h.firing(t, "a"), h.firing(t, "b")
	ids := []string{a.PublicID, b.PublicID}
	future := h.clock.Now().Add(time.Hour)
	for _, c := range []struct {
		end  SnoozeEnd
		want string
	}{
		{SnoozeEnd{Preset: PresetTomorrow, Until: &future}, "/snooze one_of_required"},
		{SnoozeEnd{Until: &future, TimeZone: ptr("UTC")}, "/snooze/time_zone unsupported"},
		{SnoozeEnd{Preset: PresetWeekStart, TimeZone: ptr("Mars/Base")}, "/snooze/time_zone invalid_format"},
	} {
		if _, err := h.svc.Bulk(t.Context(), alice, BulkRequest{Command: CommandSnooze, IDs: ids,
			Snooze: &c.end}); code(err) != c.want {
			t.Errorf("%+v = %v, want %s", c.end, err, c.want)
		}
	}
	h.db.fail["GetListSettings"] = errBoom
	locks := h.db.calls["LockGroups"]
	if _, err := h.svc.Bulk(t.Context(), alice, BulkRequest{Command: CommandSnooze, IDs: ids,
		Snooze: &SnoozeEnd{Preset: PresetTomorrow}}); !errors.Is(err, errBoom) || h.db.calls["LockGroups"] != locks {
		t.Errorf("settings failing = %v", err)
	}
	delete(h.db.fail, "GetListSettings")
	// One second before 09:00 UTC; the clock passes 09:00 while the first Alert Group is locked.
	h.clock.Set(time.Date(2026, 10, 8, 8, 59, 59, 0, time.UTC))
	h.db.before["LockGroups"] = func() { h.clock.Advance(2 * time.Second) }
	end := &SnoozeEnd{Preset: PresetTomorrow, TimeZone: ptr("UTC")}
	audits, reads := len(h.db.audit), h.db.calls["GetListSettings"]
	items, err := h.svc.Bulk(t.Context(), bobToken, BulkRequest{Command: CommandSnooze, IDs: ids, Snooze: end})
	want := ts(time.Date(2026, 10, 8, 9, 0, 0, 0, time.UTC))
	if err != nil || strings.Join(outcomes(items), "|") != "done  |done  " || a.SnoozeUntil != want ||
		b.SnoozeUntil != want {
		t.Fatalf("bulk snooze = %v %+v, ends %v %v", err, items, a.SnoozeUntil, b.SnoozeUntil)
	}
	if _, pending := h.db.before["LockGroups"]; pending || !h.clock.Now().After(want.Time) {
		t.Error("the clock did not pass 09:00 during the bulk Snooze")
	}
	if n := h.db.calls["GetListSettings"] - reads; n != 1 || end.Until != nil {
		t.Errorf("%d reads of the settings, the request's end %v", n, end.Until)
	}
	if n := len(h.db.audit) - audits; n != 2 {
		t.Fatalf("%d audit entries", n)
	}
	for _, e := range h.db.audit[audits:] {
		if string(e.Details) != `{"no_end":false,"preset":"tomorrow","time_zone":"UTC","until":"2026-10-08T09:00:00Z"}` {
			t.Errorf("details %s", e.Details)
		}
	}
	// The week starts on the first day of the week of the Organization, in the caller's profile time zone.
	h.db.zones[bobID] = "Asia/Tokyo"
	if _, err := h.svc.Bulk(t.Context(), bobToken, BulkRequest{Command: CommandSnooze, IDs: ids,
		Snooze: &SnoozeEnd{Preset: PresetWeekStart}}); err != nil || a.SnoozeUntil != b.SnoozeUntil ||
		a.SnoozeUntil != ts(time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("week_start = %v %v %v", err, a.SnoozeUntil, b.SnoozeUntil)
	}
}

func TestBulkAttachCanonicalIDs(t *testing.T) {
	h := newHarness(t)
	h.people()
	main, child := h.firing(t, "main"), h.firing(t, "child")
	id := strings.ToLower(child.PublicID)
	items, err := h.svc.Bulk(t.Context(), bobAttacher, BulkRequest{Command: CommandAttach,
		Main: ptr(strings.ToLower(main.PublicID)), IDs: []string{id, id, "rt00000000000o"}})
	if err != nil || len(items) != 3 || items[0].Outcome != BulkDone || items[1].Outcome != BulkRefused ||
		items[0].PublicID != child.PublicID || items[1].PublicID != child.PublicID ||
		items[2].Outcome != BulkFailed || items[2].Code != CodeNotFound || items[2].PublicID != "RT000000000000" {
		t.Fatalf("bulk attach with lower-case ids: %+v, %v", items, err)
	}
}
