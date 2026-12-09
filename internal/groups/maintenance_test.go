// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/live"
	"github.com/muster-io/muster/internal/metrics"
)

// fakeMaintenance is alert_group_maintenance_windows of the fake database: the windows that keep each Alert Group
// back, by id, with the state of each window as ListKeptBackWindows reads it, active by default, and the names of the
// windows.
type fakeMaintenance struct {
	kept   map[int64][]int64
	states map[int64]dbgen.ListKeptBackWindowsRow
	refs   map[int64]dbgen.ListWindowRefsRow
	// named are the Integrations, by public_id, that an Internal alert of each Alert Group names by its integration
	// label.
	named map[int64]string
	// created are the Alert Groups saved as created kept back (alert_groups.created_kept_back), by id.
	created []int64
}

func (f *fakeDB) maint() *fakeMaintenance {
	if f.maintenance.kept == nil {
		f.maintenance = fakeMaintenance{kept: map[int64][]int64{}, states: map[int64]dbgen.ListKeptBackWindowsRow{},
			refs: map[int64]dbgen.ListWindowRefsRow{}, named: map[int64]string{}}
	}
	return &f.maintenance
}

// covered lists, by id after afterID, at most lim open Alert Groups for which cover holds.
func (f *fakeDB) covered(name string, org, afterID int64, lim int32, cover func(g *dbgen.LockGroupsRow) bool) (
	[]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call(name); err != nil {
		return nil, err
	}
	var out []int64
	for _, g := range f.sortedGroups() {
		if org == orgID && g.Status != "resolved" && g.ID > afterID && cover(g) {
			out = append(out, g.ID)
		}
	}
	return out[:min(len(out), int(lim))], nil
}

func (f *fakeDB) ListCoveredRouteGroupsAfter(_ context.Context, arg dbgen.ListCoveredRouteGroupsAfterParams) (
	[]int64, error) {
	return f.covered("ListCoveredRouteGroupsAfter", arg.OrgID, arg.AfterID, arg.Lim, func(g *dbgen.LockGroupsRow) bool {
		return g.RouteID == arg.RouteID
	})
}

func (f *fakeDB) ListCoveredIntegrationGroupsAfter(_ context.Context,
	arg dbgen.ListCoveredIntegrationGroupsAfterParams) ([]int64, error) {
	return f.covered("ListCoveredIntegrationGroupsAfter", arg.OrgID, arg.AfterID, arg.Lim,
		func(g *dbgen.LockGroupsRow) bool {
			return slices.Contains(g.IntegrationIds, arg.IntegrationID) ||
				f.maint().named[g.ID] == arg.IntegrationPublicID
		})
}

func (f *fakeDB) ListCoveredTeamGroupsAfter(_ context.Context, arg dbgen.ListCoveredTeamGroupsAfterParams) ([]int64,
	error) {
	return f.covered("ListCoveredTeamGroupsAfter", arg.OrgID, arg.AfterID, arg.Lim, func(g *dbgen.LockGroupsRow) bool {
		return slices.ContainsFunc(f.teamsOf().groups[g.ID], func(t fakeGroupTeam) bool { return t.team == arg.TeamID })
	})
}

func (f *fakeDB) ListKeptBackGroupsAfter(_ context.Context, arg dbgen.ListKeptBackGroupsAfterParams) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListKeptBackGroupsAfter"); err != nil {
		return nil, err
	}
	var out []int64
	for g, windows := range f.maint().kept {
		if arg.OrgID == orgID && g > arg.AfterID && slices.Contains(windows, arg.MaintenanceWindowID) {
			out = append(out, g)
		}
	}
	slices.Sort(out)
	return out[:min(len(out), int(arg.Lim))], nil
}

func (f *fakeDB) WindowKeepsBack(_ context.Context, arg dbgen.WindowKeepsBackParams) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("WindowKeepsBack"); err != nil {
		return false, err
	}
	for _, windows := range f.maint().kept {
		if arg.OrgID == orgID && slices.Contains(windows, arg.MaintenanceWindowID) {
			return true, nil
		}
	}
	return false, nil
}

// fakeWindows are the effects of the Maintenance windows of the fake: the windows by id as the batches read them, and
// the lines the starts and ends logged, as public_id/affected and public_id/cause/affected.
type fakeWindows struct {
	windows map[int64]MaintenanceWindow
	err     error
	reads   int
	started []string
	ended   []string
}

func (f *fakeWindows) Window(_ context.Context, _ DBTX, id int64) (MaintenanceWindow, bool, error) {
	f.reads++
	w, ok := f.windows[id]
	return w, ok, f.err
}

func (f *fakeWindows) Started(_ context.Context, w MaintenanceWindow, affected int64) {
	f.started = append(f.started, fmt.Sprintf("%s/%d", w.PublicID, affected))
}

func (f *fakeWindows) Ended(_ context.Context, w MaintenanceWindow, cause MaintenanceCause, affected int64) {
	f.ended = append(f.ended, fmt.Sprintf("%s/%s/%d", w.PublicID, cause, affected))
}

func (f *fakeDB) DeleteGroupMaintenanceWindows(_ context.Context, arg dbgen.DeleteGroupMaintenanceWindowsParams) (
	int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DeleteGroupMaintenanceWindows"); err != nil {
		return 0, err
	}
	m := f.maint()
	before := len(m.kept[arg.AlertGroupID])
	m.kept[arg.AlertGroupID] = slices.DeleteFunc(m.kept[arg.AlertGroupID], func(id int64) bool {
		return !slices.Contains(arg.Keep, id)
	})
	return int64(before - len(m.kept[arg.AlertGroupID])), nil
}

func (f *fakeDB) AddGroupMaintenanceWindows(_ context.Context, arg dbgen.AddGroupMaintenanceWindowsParams) (int64,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("AddGroupMaintenanceWindows"); err != nil {
		return 0, err
	}
	m := f.maint()
	var added int64
	for _, id := range arg.WindowIds {
		if !slices.Contains(m.kept[arg.AlertGroupID], id) {
			m.kept[arg.AlertGroupID] = append(m.kept[arg.AlertGroupID], id)
			added++
		}
	}
	slices.Sort(m.kept[arg.AlertGroupID])
	return added, nil
}

func (f *fakeDB) ListKeptBackWindows(_ context.Context, arg dbgen.ListKeptBackWindowsParams) (
	[]dbgen.ListKeptBackWindowsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListKeptBackWindows"); err != nil {
		return nil, err
	}
	m := f.maint()
	var out []dbgen.ListKeptBackWindowsRow
	for _, id := range m.kept[arg.AlertGroupID] {
		r, ok := m.states[id]
		if !ok {
			r = dbgen.ListKeptBackWindowsRow{ID: id, StartsAt: t0.Add(-time.Hour), EndsAt: t0.Add(10 * time.Hour)}
		}
		out = append(out, r)
	}
	return out, nil
}

func (f *fakeDB) ListGroupsMaintenanceWindows(_ context.Context, arg dbgen.ListGroupsMaintenanceWindowsParams) (
	[]dbgen.ListGroupsMaintenanceWindowsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListGroupsMaintenanceWindows"); err != nil {
		return nil, err
	}
	m := f.maint()
	var out []dbgen.ListGroupsMaintenanceWindowsRow
	for _, g := range arg.AlertGroupIds {
		for _, id := range m.kept[g] {
			r := m.refs[id]
			out = append(out, dbgen.ListGroupsMaintenanceWindowsRow{AlertGroupID: g, ID: id, PublicID: r.PublicID,
				ObjectType: r.ObjectType, StartsAt: r.StartsAt, EndsAt: r.EndsAt, ObjectPublicID: r.ObjectPublicID,
				ObjectName: r.ObjectName})
		}
	}
	return out, nil
}

func (f *fakeDB) ListWindowRefs(_ context.Context, arg dbgen.ListWindowRefsParams) ([]dbgen.ListWindowRefsRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListWindowRefs"); err != nil {
		return nil, err
	}
	m := f.maint()
	var out []dbgen.ListWindowRefsRow
	for _, id := range arg.Ids {
		if r, ok := m.refs[id]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

// fakeKeep is the decision of the Maintenance windows: decide answers for an Alert Group as the change left it, none
// kept back when nil; calls counts the decisions.
type fakeKeep struct {
	calls  int
	err    error
	decide func(g *Group) Decision
}

func (k *fakeKeep) Decide(_ context.Context, _ DBTX, g *Group) (Decision, error) {
	k.calls++
	if k.err != nil {
		return Decision{}, k.err
	}
	if k.decide == nil {
		return Decision{}, nil
	}
	return k.decide(g), nil
}

// keptBy is a decision that keeps an Alert Group back by the windows.
func keptBy(windows ...int64) func(*Group) Decision {
	return func(*Group) Decision { return Decision{KeptBack: true, Windows: windows} }
}

// window names the window id in the fake, active over [t0-1h, t0+10h], on the Route db.
func (h *harness) window(id int64, publicID string) {
	h.db.maint().refs[id] = dbgen.ListWindowRefsRow{ID: id, PublicID: publicID, ObjectType: "route",
		StartsAt: t0.Add(-time.Hour), EndsAt: t0.Add(10 * time.Hour), ObjectPublicID: "RTDBAAAAAAAAAA",
		ObjectName: "db"}
}

// maintenanceEntries are the maintenance_started and maintenance_ended entries of an Alert Group as
// event/kind/system_event/loudness/mentions/window/cause/team.
func (h *harness) maintenanceEntries(g *dbgen.LockGroupsRow) []string {
	var out []string
	for _, e := range h.entriesOf(g) {
		if ev := Event(e.Event.String); ev != EventMaintenanceStarted && ev != EventMaintenanceEnded {
			continue
		}
		mentions := ""
		for _, m := range e.Mentions {
			mentions += m
		}
		out = append(out, e.Event.String+"/"+e.Kind+"/"+e.SystemEvent.String+"/"+e.Loudness.String+"/"+mentions+"/"+
			idOf(e.MaintenanceWindowID)+"/"+e.Cause.String+"/"+idOf(e.TeamID)+"/"+e.ActorKind+"/"+e.Transport)
	}
	return out
}

func idOf(v pgtype.Int8) string {
	if !v.Valid {
		return ""
	}
	return strconv.FormatInt(v.Int64, 10)
}

// keptBackCount is muster_maintenance_kept_back_total of the Route db.
func keptBackCount() uint64 { return metrics.MaintenanceKeptBack.With("RTDBAAAAAAAAAA").Get() }

// TestKeptBackAtCreation is C-34.FR-6, FR-8, FR-13, C-34.AC-3 and C-34.FR-22 in the dispatcher: an Alert Group that the
// windows keep back when it is created records created and then a Quiet maintenance_started of the kind system,
// without Mentions, by Muster, naming the first of its windows, in the same change: it is stored kept back with its
// windows, rendered once kept back with both events, and counted in muster_maintenance_kept_back_total by its Route
// once the Snapshot committed. Its read names the windows. One that no window keeps back records nothing more and is
// not counted.
func TestKeptBackAtCreation(t *testing.T) {
	h := newHarness(t)
	keep := &fakeKeep{decide: keptBy(71, 72)}
	h.svc.SetKeepBack(keep)
	h.window(71, "MW0000000000K1")
	h.window(72, "MW0000000000K2")
	var got []Rendering
	h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
		got = append(got, r)
		return nil
	})
	before := keptBackCount()
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	if !g.KeptBack || !slices.Equal(h.db.maint().kept[g.ID], []int64{71, 72}) || keep.calls != 1 {
		t.Errorf("kept back %v by %v, %d decisions", g.KeptBack, h.db.maint().kept[g.ID], keep.calls)
	}
	// It is stored as created kept back, which keeps it out of every Storm count once released (C-34.FR-12).
	if !slices.Equal(h.db.maint().created, []int64{g.ID}) {
		t.Errorf("created kept back %v, want %d", h.db.maint().created, g.ID)
	}
	if !slices.Equal(h.events(g), []string{"created", "maintenance_started"}) {
		t.Errorf("events %v", h.events(g))
	}
	if got := h.maintenanceEntries(g); !slices.Equal(got,
		[]string{"maintenance_started/system/maintenance_started/quiet//71///system/system"}) {
		t.Errorf("entries %v", got)
	}
	if len(got) != 1 || !got[0].KeptBack || got[0].Cause != "" || len(got[0].Events) != 2 ||
		got[0].Events[0].Event != EventCreated || got[0].Events[1].Event != EventMaintenanceStarted ||
		got[0].Events[1].Window != 71 || got[0].Events[1].Loudness != Quiet {
		t.Errorf("renderings %+v", got)
	}
	if n := keptBackCount() - before; n != 1 {
		t.Errorf("counted %d", n)
	}
	v, err := h.svc.Get(t.Context(), g.PublicID)
	if err != nil || !v.KeptBack || len(v.MaintenanceWindows) != 2 || v.MaintenanceWindows[0].PublicID !=
		"MW0000000000K1" || v.MaintenanceWindows[1].Object.PublicID != "RTDBAAAAAAAAAA" ||
		!v.MaintenanceWindows[0].End.Equal(t0.Add(10*time.Hour)) {
		t.Errorf("read %+v, %v", v.MaintenanceWindows, err)
	}
	// The Timeline names the window of maintenance_started.
	page, err := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Kinds: []Kind{KindSystem}, Limit: 10})
	if err != nil || len(page.Entries) != 1 || page.Entries[0].Window == nil ||
		page.Entries[0].Window.PublicID != "MW0000000000K1" || page.Entries[0].Cause != nil {
		t.Errorf("timeline %+v, %v", page.Entries, err)
	}

	// No window keeps it back: nothing more, not counted, its read not kept back with no window.
	keep.decide = nil
	before = keptBackCount()
	b := h.alert(2, "warning", map[string]string{"alertname": "B", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, b)
	gb := h.groupOf(t, b)
	if gb.KeptBack || !slices.Equal(h.events(gb), []string{"created"}) || keptBackCount() != before ||
		slices.Contains(h.db.maint().created, gb.ID) {
		t.Errorf("not kept back: %v %v, created kept back %v", gb.KeptBack, h.events(gb), h.db.maint().created)
	}
	if v, err := h.svc.Get(t.Context(), gb.PublicID); err != nil || v.KeptBack || v.MaintenanceWindows == nil ||
		len(v.MaintenanceWindows) != 0 {
		t.Errorf("read %+v, %v", v.MaintenanceWindows, err)
	}
	if h.db.calls["ListGroupsMaintenanceWindows"] != 1 {
		t.Errorf("read the windows %d times", h.db.calls["ListGroupsMaintenanceWindows"])
	}
}

// TestOnlyCreationAndMoveKeepBack is C-34.FR-8 and FR-7 in the dispatcher: an Alert Group that no window kept back at
// its creation is never kept back by Alerts that join it, a Team that joins it or a rise, whatever the windows say:
// the decision is not even asked; one released by a joining Team is not kept back again by a later Alert, Team or
// fall of its Severity level.
func TestOnlyCreationAndMoveKeepBack(t *testing.T) {
	h := newHarness(t)
	h.withTeams()
	keep := &fakeKeep{}
	h.svc.SetKeepBack(keep)
	a := h.teamAlert("x", "", byLabel(payments))
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	keep.decide = keptBy(71)
	h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
	c := h.alert(2, "critical", map[string]string{"alertname": "OOMKilled", "cluster": "x", "n": "c"})
	h.changes(t, ingest.ChangeFired, c)
	if g.KeptBack || keep.calls != 1 || len(h.maintenanceEntries(g)) != 0 || g.SeverityLevel != "critical" {
		t.Errorf("kept back %v after %d decisions, %v", g.KeptBack, keep.calls, h.maintenanceEntries(g))
	}

	// Kept back at its creation, released by a Team, then neither a Team nor a fall keeps it back again.
	h2 := newHarness(t)
	h2.withTeams()
	keep2 := &fakeKeep{decide: keptBy(71)}
	h2.svc.SetKeepBack(keep2)
	b := h2.teamAlert("y", "", byLabel(payments))
	h2.changes(t, ingest.ChangeFired, b)
	g2 := h2.groupOf(t, b)
	keep2.decide = func(*Group) Decision { return Decision{UncoveredTeams: []int64{search}} }
	h2.changes(t, ingest.ChangeFired, h2.teamAlert("y", "", byLabel(search)))
	keep2.decide = keptBy(71)
	calls := keep2.calls
	h2.changes(t, ingest.ChangeFired, h2.teamAlert("y", "", byLabel(checkout)))
	h2.resolve(t, b)
	if g2.KeptBack || keep2.calls != calls || len(h2.maintenanceEntries(g2)) != 2 {
		t.Errorf("kept back again: %v, %d decisions, %v", g2.KeptBack, keep2.calls-calls, h2.maintenanceEntries(g2))
	}
}

// TestReleaseCauses is C-34.FR-8, FR-9, FR-13, C-34.AC-8 and C-34.AC-12 in the dispatcher: at an Alert Group's own
// moment the dispatcher asks the windows whether an Alert Group kept back still is, and one that no longer is records
// maintenance_ended as a system transition of its own, after the change, with the first cause that applies — a window
// that kept it back and keeps nothing back any more (ended, closed early, closed with its deleted object), a rise to
// Urgent that every window lets through, a Team that joined outside every window, naming it, Alerts of an Integration
// outside every window — Loud with the Mentions of a new Alert Group while it fires and nobody owns it; the change is
// rendered kept back and the release no longer kept back, with its cause.
func TestReleaseCauses(t *testing.T) {
	type caseOf struct {
		name string
		// state is the state of the window 71 when set, answer what the decision answers after the change, and
		// trigger makes the change.
		state   *dbgen.ListKeptBackWindowsRow
		answer  Decision
		trigger func(t *testing.T, h *harness)
		want    string
	}
	rise := func(t *testing.T, h *harness) {
		h.changes(t, ingest.ChangeFired, h.alert(2, "critical",
			map[string]string{"alertname": "OOMKilled", "cluster": "x", "n": "c"}))
	}
	closed := pgtype.Timestamptz{Time: t0, Valid: true}
	for _, c := range []caseOf{
		{"a rise to Urgent that every window lets through", nil, Decision{UrgentPass: true}, rise, "71/urgent/"},
		{"a Team outside every window joined", nil, Decision{UncoveredTeams: []int64{search}},
			func(t *testing.T, h *harness) {
				h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(checkout), byLabel(search)))
			}, "71/team_joined/" + idOf(i8(search))},
		{"a Team joined, none named outside a window", nil, Decision{}, func(t *testing.T, h *harness) {
			h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
		}, "71/team_joined/" + idOf(i8(search))},
		{"an Alert of an Integration outside every window", nil, Decision{}, func(t *testing.T, h *harness) {
			a := h.alert(2, "warning", map[string]string{"alertname": "OOMKilled", "cluster": "x", "n": "i"})
			h.db.alerts[a].IntegrationID = 6
			h.changes(t, ingest.ChangeFired, a)
		}, "71/integration_joined/"},
		// An Internal alert about another Integration comes from the built-in Integration, as the first did: the
		// Integrations of the Alert Group stay the same, and the decision is asked all the same (C-34.FR-22).
		{"an Internal alert about an Integration outside every window", nil, Decision{},
			func(t *testing.T, h *harness) {
				h.changes(t, ingest.ChangeFired, h.alert(2, "warning", map[string]string{"alertname": "OOMKilled",
					"cluster": "x", "n": "h", "integration": "NTBBBBBBBBBBBB"}))
			}, "71/integration_joined/"},
		{"a window closed early", &dbgen.ListKeptBackWindowsRow{ID: 71, EndsAt: t0, ClosedAt: closed}, Decision{},
			rise, "71/window_closed/"},
		{"a window closed with its deleted object", &dbgen.ListKeptBackWindowsRow{ID: 71, EndsAt: t0,
			ClosedAt: closed, ObjectDeleted: true}, Decision{}, rise, "71/window_deleted/"},
		{"a window ended", &dbgen.ListKeptBackWindowsRow{ID: 71, EndsAt: t0}, Decision{UrgentPass: true}, rise,
			"71/window_ended/"},
		{"a window whose release was queued", &dbgen.ListKeptBackWindowsRow{ID: 71, EndsAt: t0.Add(time.Hour),
			ReleasedAt: closed}, Decision{}, rise, "71/window_ended/"},
		{"a rise to Urgent by an Alert that joined, no rule holding any more", nil, Decision{}, rise,
			"71/integration_joined/"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.withTeams()
			keep := &fakeKeep{decide: keptBy(71)}
			h.svc.SetKeepBack(keep)
			var got []Rendering
			h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
				got = append(got, r)
				return nil
			})
			a := h.teamAlert("x", "", byLabel(payments))
			h.changes(t, ingest.ChangeFired, a)
			g := h.groupOf(t, a)
			if c.state != nil {
				h.db.maint().states[71] = *c.state
			}
			got = nil
			h.clock.Advance(time.Minute)
			keep.decide = func(*Group) Decision { return c.answer }
			c.trigger(t, h)
			if keep.calls != 2 {
				t.Fatalf("%d decisions", keep.calls)
			}
			entries := h.maintenanceEntries(g)
			want := "maintenance_ended/system/maintenance_ended/loud/new_alert_group/" + c.want + "/system/system"
			if len(entries) != 2 || entries[1] != want || g.KeptBack || len(h.db.maint().kept[g.ID]) != 0 {
				t.Errorf("entries %v, kept back %v by %v; want %s", entries, g.KeptBack, h.db.maint().kept[g.ID],
					want)
			}
			if last := h.last(t, g); last.Event.String != "maintenance_ended" {
				t.Errorf("the release is not the last entry: %v", h.events(g))
			}
			if len(got) != 2 || !got[0].KeptBack || got[1].KeptBack || got[1].Cause == "" ||
				len(got[1].Events) != 1 || got[1].Cause != got[1].Events[0].Cause ||
				got[1].Events[0].Event != EventMaintenanceEnded ||
				got[1].Events[0].Loudness != Loud || got[1].Actor.Kind != audit.ActorSystem {
				t.Errorf("renderings %+v", got)
			}
		})
	}
}

// TestReleaseCauseOrder is the order of the causes of C-34.FR-13 at an Alert Group's own moment, with every window that
// kept it back still active: a rise to Urgent that the windows let through, then a Team that joined, then Alerts that
// joined, then a move; a rise that the windows do not let through, with nothing else changed, cannot release it: that
// broken invariant is recorded with the cause urgent naming the first window, never failed, and logged as
// maintenance_release_unexplained once the change committed.
func TestReleaseCauseOrder(t *testing.T) {
	h := newHarness(t)
	g := h.firing(t, "x")
	locked, err := lock(t.Context(), h.db, orgID, []int64{g.ID})
	if err != nil {
		t.Fatal(err)
	}
	grp := locked[g.ID]
	grp.KeptBack = true
	h.db.maint().kept[g.ID] = []int64{71}
	joinedID := search
	team := []entry{{Event: EventTeamJoined, TeamID: &joinedID}}
	for _, c := range []struct {
		name string
		dec  Decision
		why  ownMoment
		want MaintenanceCause
	}{
		{"urgent first", Decision{UrgentPass: true}, ownMoment{rose: true, moved: true, joined: true, entries: team},
			CauseUrgent},
		{"then a Team", Decision{}, ownMoment{rose: true, moved: true, joined: true, entries: team}, CauseTeamJoined},
		{"then Alerts", Decision{}, ownMoment{moved: true, joined: true}, CauseIntegrationJoined},
		{"then a move", Decision{UrgentPass: true}, ownMoment{moved: true}, CauseMoved},
	} {
		t.Run(c.name, func(t *testing.T) {
			var after committed
			tr, err := h.svc.d.release(t.Context(), h.db, grp, c.dec, c.why, &after)
			if ended, ok := tr.(*maintenanceEnded); err != nil || !ok || ended.cause != c.want ||
				ended.window == nil || *ended.window != 71 || len(after) != 0 {
				t.Errorf("release = %+v, %v, %d after; want %s", tr, err, len(after), c.want)
			}
		})
	}
	h.db.maint().kept[g.ID] = []int64{71, 72}
	h.log.Reset()
	var after committed
	tr, err := h.svc.d.release(t.Context(), h.db, grp, Decision{}, ownMoment{rose: true}, &after)
	if ended, ok := tr.(*maintenanceEnded); err != nil || !ok || ended.cause != CauseUrgent || ended.window == nil ||
		*ended.window != 71 || ended.team != nil {
		t.Fatalf("a rise the windows hold back released with %+v, %v", tr, err)
	}
	if h.log.Len() != 0 || len(after) != 1 {
		t.Fatalf("logged before the commit: %q, %d after", h.log.String(), len(after))
	}
	after.run(t.Context())
	line := h.log.String()
	for _, want := range []string{`"level":"WARN"`, `"event":"maintenance_release_unexplained"`,
		`"group":"` + grp.PublicID + `"`, `"windows":2`, `"cause":"urgent"`} {
		if !strings.Contains(line, want) {
			t.Errorf("log %q lacks %s", line, want)
		}
	}
}

// TestUnexplainedReleaseCompletes: a rise to Urgent alone — the raised Minimum severity of the Route, the one moment
// that changes nothing but the urgency — after which the decision no longer keeps the Alert Group back although every
// window is still active and none lets Urgent Alert Groups through, completes rather than failing on every retry: it
// records maintenance_ended with the cause urgent naming the first window, and logs maintenance_release_unexplained.
func TestUnexplainedReleaseCompletes(t *testing.T) {
	u := newUpdates(t)
	keep := &fakeKeep{decide: keptBy(71, 72)}
	u.svc.SetKeepBack(keep)
	g := u.firingOn(t, 2, "kb")
	keep.decide = func(*Group) Decision { return Decision{} }
	u.clock.Advance(time.Minute)
	u.log.Reset()
	u.request("critical")
	u.round(t, u.worker)
	entries := u.maintenanceEntries(g)
	want := "maintenance_ended/system/maintenance_ended/loud/new_alert_group/71/urgent//system/system"
	if len(entries) != 2 || entries[1] != want || g.KeptBack || len(u.db.maint().kept[g.ID]) != 0 {
		t.Errorf("entries %v, kept back %v by %v; want %s", entries, g.KeptBack, u.db.maint().kept[g.ID], want)
	}
	if line := u.log.String(); !strings.Contains(line, `"event":"maintenance_release_unexplained"`) ||
		!strings.Contains(line, `"group":"`+g.PublicID+`"`) || !strings.Contains(line, `"windows":2`) {
		t.Errorf("log %q", line)
	}
}

// TestStillKeptBack: an Alert Group that the windows still keep back after its own moment takes the windows that keep
// it back now, without an entry.
func TestStillKeptBack(t *testing.T) {
	h := newHarness(t)
	h.withTeams()
	keep := &fakeKeep{decide: keptBy(71)}
	h.svc.SetKeepBack(keep)
	a := h.teamAlert("x", "", byLabel(payments))
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	keep.decide = keptBy(72, 73)
	h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
	if !g.KeptBack || !slices.Equal(h.db.maint().kept[g.ID], []int64{72, 73}) || len(h.maintenanceEntries(g)) != 1 {
		t.Errorf("kept back %v by %v, %v", g.KeptBack, h.db.maint().kept[g.ID], h.maintenanceEntries(g))
	}
}

// TestKeptBackGoesOn is C-34.FR-10 and C-34.AC-11 in the dispatcher: while kept back an Alert Group is grouped as
// usual — Alerts join and resolve, the system resolves it — and a Snooze that ends makes it firing with snooze_ended,
// and Acknowledge and Snooze from a Command change it, each in the Timeline; only the Alert that joins asks the windows
// again, which still keep it back, and it stays kept back.
func TestKeptBackGoesOn(t *testing.T) {
	h := newHarness(t)
	h.people()
	keep := &fakeKeep{decide: keptBy(71)}
	h.svc.SetKeepBack(keep)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.clock.Advance(time.Minute)
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, b)
	if _, err := h.do(alice, CommandAcknowledge, g); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Unacknowledge(t.Context(), alice, g.PublicID); err != nil {
		t.Fatal(err)
	}
	until := h.clock.Now().Add(time.Hour)
	if _, err := h.svc.Snooze(t.Context(), alice, g.PublicID, SnoozeEnd{Until: &until}); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(time.Hour)
	if _, err := h.svc.EndSnooze(t.Context(), nil, g.ID); err != nil {
		t.Fatal(err)
	}
	h.resolve(t, a)
	h.resolve(t, b)
	want := []string{"created", "maintenance_started", "alerts_added", "acknowledged", "unacknowledged", "snoozed",
		"snooze_ended", "alert_resolved", "resolved"}
	if !slices.Equal(h.events(g), want) || g.Status != "resolved" || !g.KeptBack || keep.calls != 2 {
		t.Errorf("events %v, status %s, kept back %v, %d decisions", h.events(g), g.Status, g.KeptBack, keep.calls)
	}
}

// TestKeptBackReopenAndGrace is C-34.FR-10 with C-09.FR-4, FR-5 and FR-12 in the dispatcher: the Reopen window and
// the Grace period apply to a kept-back Alert Group as to any other. Resolved by the system, it keeps its Reopen window
// and its timer; an Alert that fires again within the window reopens the same #N with the usual Loud reopened, asks
// the windows again, which still keep it back, and it stays kept back without another maintenance_started (C-34.FR-11
// keeps the Thread reply back in delivery); once the timer ends the window, a new Alert of its key starts a new #N,
// decided as any creation. Resolved by a person, it starts its Grace period; a new Alert of its key within it starts
// a new Alert Group at once, kept back at its creation, and the Grace period's end moves the Alerts still firing into
// that one, which stays kept back.
func TestKeptBackReopenAndGrace(t *testing.T) {
	h := newHarness(t)
	h.people()
	keep := &fakeKeep{decide: keptBy(71)}
	h.svc.SetKeepBack(keep)
	j1 := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "b", "pod": "j1"})
	h.changes(t, ingest.ChangeFired, j1)
	g := h.groupOf(t, j1)
	h.resolve(t, j1)
	deadline := h.clock.Now().Add(15 * time.Minute)
	if d, ok := h.db.timers[timerKey(g.ID, TimerReopenWindowEnd)]; g.Status != "resolved" || !g.KeptBack ||
		!g.ReopenDeadline.Time.Equal(deadline) || !ok || !d.Equal(deadline) {
		t.Fatalf("resolved %s, kept back %v, reopen deadline %v, timer %v", g.Status, g.KeptBack,
			g.ReopenDeadline, h.db.timers)
	}
	h.clock.Advance(8 * time.Minute)
	h.refire(t, j1)
	e := h.last(t, g)
	if h.groupOf(t, j1) != g || g.Status != "firing" || g.ReopenCount != 1 || g.Number != 1 || len(h.db.groups) != 1 ||
		g.ReopenDeadline.Valid || e.Event.String != "reopened" || e.Loudness.String != "loud" ||
		!slices.Equal(e.Mentions, []string{"reopen"}) || e.FromStatus.String != "resolved" ||
		e.ToStatus.String != "firing" {
		t.Fatalf("reopened %+v, entry %+v", g, e.InsertTimelineEntryParams)
	}
	if _, ok := h.db.timers[timerKey(g.ID, TimerReopenWindowEnd)]; ok {
		t.Errorf("the reopen window timer outlived the reopen: %v", h.db.timers)
	}
	want := []string{"created", "maintenance_started", "resolved", "reopened"}
	if !slices.Equal(h.events(g), want) || !g.KeptBack || !slices.Equal(h.db.maint().kept[g.ID], []int64{71}) ||
		len(h.maintenanceEntries(g)) != 1 || keep.calls != 2 {
		t.Errorf("events %v, kept back %v by %v, %v, %d decisions", h.events(g), g.KeptBack,
			h.db.maint().kept[g.ID], h.maintenanceEntries(g), keep.calls)
	}
	// The timer ends the Reopen window; a new Alert of the key then starts a new #N, kept back at its creation.
	h.resolve(t, j1)
	h.clock.Advance(15 * time.Minute)
	if err := h.svc.EndReopenWindow(t.Context(), nil, g.ID); err != nil || g.ReopenDeadline.Valid ||
		g.PriorStatus.Valid || !g.KeptBack {
		t.Fatalf("end of the reopen window: %v, deadline %v, kept back %v", err, g.ReopenDeadline, g.KeptBack)
	}
	j2 := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "b", "pod": "j2"})
	h.changes(t, ingest.ChangeFired, j2)
	if n := h.groupOf(t, j2); n == g || n.Number != 2 || n.Status != "firing" || !n.KeptBack || g.ReopenCount != 1 ||
		!slices.Equal(h.events(n), []string{"created", "maintenance_started"}) || keep.calls != 3 {
		t.Errorf("after the window: #%d %s, kept back %v, events %v, %d decisions", n.Number, n.Status, n.KeptBack,
			h.events(n), keep.calls)
	}

	// The Grace period.
	a := h.alert(2, "warning", map[string]string{"alertname": "G", "cluster": "x", "n": "1"})
	b := h.alert(2, "warning", map[string]string{"alertname": "G", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, a, b)
	gg := h.groupOf(t, a)
	calls := keep.calls
	if _, err := h.do(alice, CommandResolve, gg); err != nil {
		t.Fatal(err)
	}
	grace := h.clock.Now().Add(15 * time.Minute)
	if d := h.db.timers[timerKey(gg.ID, TimerGracePeriodEnd)]; gg.Status != "resolved" || !gg.KeptBack ||
		gg.GraceDeadline != ts(grace) || !d.Equal(grace) || gg.FiringAlertCount != 2 {
		t.Fatalf("resolved by a person %s, kept back %v, grace %v, timer %v", gg.Status, gg.KeptBack,
			gg.GraceDeadline, d)
	}
	c := h.alert(2, "warning", map[string]string{"alertname": "G", "cluster": "x", "n": "3"})
	h.changes(t, ingest.ChangeFired, c)
	n := h.groupOf(t, c)
	if n == gg || n.Status != "firing" || !n.KeptBack || gg.FiringAlertCount != 2 || keep.calls != calls+1 ||
		!slices.Equal(h.events(n), []string{"created", "maintenance_started"}) {
		t.Fatalf("a new alert within the grace period: #%d %s, kept back %v, events %v", n.Number, n.Status,
			n.KeptBack, h.events(n))
	}
	if out, err := h.svc.EndGracePeriod(t.Context(), nil, gg.ID); err != nil || out.AlertGroups != nil ||
		!gg.GraceDeadline.Valid {
		t.Fatalf("early: %v %+v", err, out)
	}
	h.clock.Advance(15 * time.Minute)
	out, err := h.svc.EndGracePeriod(t.Context(), nil, gg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.groupOf(t, a) != n || h.groupOf(t, b) != n || n.FiringAlertCount != 3 || gg.FiringAlertCount != 0 ||
		gg.GraceDeadline.Valid || !slices.Equal(out.AlertGroups, []int64{n.Number}) {
		t.Errorf("tails: %+v, out %+v", n, out)
	}
	want = []string{"created", "maintenance_started", "alerts_added"}
	if !slices.Equal(h.events(n), want) || !n.KeptBack || !slices.Equal(h.db.maint().kept[n.ID], []int64{71}) ||
		len(h.maintenanceEntries(n)) != 1 || keep.calls != calls+2 {
		t.Errorf("events %v, kept back %v by %v, %d decisions", h.events(n), n.KeptBack, h.db.maint().kept[n.ID],
			keep.calls-calls)
	}
}

// TestMoveAndKeepBack is C-34.FR-6, FR-8, FR-15, FR-19 and C-34.AC-15: moving the open Alert Groups of a Route to the
// Default route releases one that a window of the Route kept back, with the cause moved, and starts its chains over
// once it was published, unless a window of the Default route keeps it back, whose windows it then takes without an
// entry; one not kept back that a window of the Default route covers becomes kept back with maintenance_started, is
// counted, and its chains stop as at a start-over.
func TestMoveAndKeepBack(t *testing.T) {
	by := Requester{Actor: audit.User(1, "SRAAAAAAAAAAAA"), Transport: audit.TransportUI}
	for _, c := range []struct {
		name   string
		before func(*Group) Decision
		after  func(*Group) Decision
		want   []string
		kept   []int64
		chains []string
	}{
		{"released", keptBy(71), nil, []string{"maintenance_started", "maintenance_ended/moved"}, nil,
			[]string{"start all"}},
		{"kept back by the Default route's window", keptBy(71), keptBy(81), []string{"maintenance_started"},
			[]int64{81}, nil},
		{"kept back by the move", nil, keptBy(81), []string{"maintenance_started"}, []int64{81},
			[]string{"start all", "stop started_over"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			f := h.withChains()
			keep := &fakeKeep{decide: c.before}
			h.svc.SetKeepBack(keep)
			a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
			h.changes(t, ingest.ChangeFired, a)
			g := h.groupOf(t, a)
			h.publish(t, g, t0)
			keep.decide = c.after
			before := metrics.MaintenanceKeptBack.With("RTDEFAAAAAAAAA").Get()
			if n, err := h.svc.MoveOpenAlertGroups(t.Context(), by, "RTDBAAAAAAAAAA"); err != nil || n != 1 {
				t.Fatalf("moved %d, %v", n, err)
			}
			var got []string
			for _, e := range h.entriesOf(g) {
				if ev := Event(e.Event.String); ev == EventMaintenanceStarted {
					got = append(got, e.Event.String)
				} else if ev == EventMaintenanceEnded {
					got = append(got, e.Event.String+"/"+e.Cause.String)
				}
			}
			if !slices.Equal(got, c.want) || g.KeptBack != (c.kept != nil) ||
				!slices.Equal(h.db.maint().kept[g.ID], c.kept) {
				t.Errorf("entries %v, kept back %v by %v", got, g.KeptBack, h.db.maint().kept[g.ID])
			}
			if got := f.since(0); !slices.Equal(got, c.chains) {
				t.Errorf("chains %q, want %q", got, c.chains)
			}
			counted := metrics.MaintenanceKeptBack.With("RTDEFAAAAAAAAA").Get() - before
			if (counted == 1) != (c.before == nil) {
				t.Errorf("counted %d on the Default route", counted)
			}
			// Only a creation marks an Alert Group created kept back, never the move that keeps it back.
			if slices.Contains(h.db.maint().created, g.ID) != (c.before != nil) {
				t.Errorf("created kept back %v", h.db.maint().created)
			}
		})
	}
}

// TestMaintenanceTransitions covers the two transitions as the batches of a window's moments run them: each skips an
// Alert Group already as decided, and maintenance_ended takes the row of its status.
func TestMaintenanceTransitions(t *testing.T) {
	h := newHarness(t)
	g := h.firing(t, "x")
	locked, err := lock(t.Context(), h.db, orgID, []int64{g.ID})
	if err != nil {
		t.Fatal(err)
	}
	grp := locked[g.ID]
	var after committed
	if err := h.svc.d.dispatch(t.Context(), h.db, grp, System, &maintenanceEnded{orgID: orgID,
		cause: CauseWindowEnded}, &after); !errors.Is(err, errNotKeptBack) {
		t.Errorf("ended while not kept back = %v", err)
	}
	if err := h.svc.d.dispatch(t.Context(), h.db, grp, System, &maintenanceStarted{orgID: orgID,
		windows: []int64{5}}, &after); err != nil || !g.KeptBack {
		t.Fatalf("started = %v", err)
	}
	if err := h.svc.d.dispatch(t.Context(), h.db, grp, System, &maintenanceStarted{orgID: orgID,
		windows: []int64{5}}, &after); !errors.Is(err, errKeptBack) {
		t.Errorf("started twice = %v", err)
	}
	if v := endedVariant(StatusResolved); v != VariantResolved {
		t.Errorf("resolved variant %s", v)
	}
	if w := firstWindow(nil); w != nil {
		t.Errorf("first of none %v", *w)
	}
	if c := causeOf(nil); c != "" {
		t.Errorf("cause of nothing %q", c)
	}
	if team := joinedTeam([]entry{{Event: EventTeamJoined}}, nil); team != nil {
		t.Errorf("a team_joined without a team named %d", *team)
	}
}

// TestKeepBackFailures: a decision or a write of the windows that fails fails the change.
func TestKeepBackFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		fail  string
		keep  *fakeKeep
		after func(*Group) Decision
	}{
		{"the decision", "", &fakeKeep{err: errBoom}, nil},
		{"forgetting the windows", "DeleteGroupMaintenanceWindows", &fakeKeep{decide: keptBy(7)}, nil},
		{"recording the windows", "AddGroupMaintenanceWindows", &fakeKeep{decide: keptBy(7)}, nil},
		{"naming the route of the count", "GetRoutePolicy", &fakeKeep{decide: keptBy(7)}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.svc.SetKeepBack(c.keep)
			if c.fail != "" {
				h.db.fail[c.fail] = errBoom
			}
			if _, err := h.apply(ingest.ChangeFired, h.alert(2, "warning",
				map[string]string{"alertname": "A", "cluster": "x"})); !errors.Is(err, errBoom) {
				t.Errorf("err = %v", err)
			}
		})
	}
	// The windows of a release that cannot be read fail it, and so do the reads of the windows of an Alert Group.
	h := newHarness(t)
	keep := &fakeKeep{decide: keptBy(7)}
	h.svc.SetKeepBack(keep)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	keep.decide = nil
	h.db.fail["ListKeptBackWindows"] = errBoom
	if _, err := h.apply(ingest.ChangeFired, h.alert(2, "critical",
		map[string]string{"alertname": "A", "cluster": "x", "n": "2"})); !errors.Is(err, errBoom) {
		t.Errorf("release = %v", err)
	}
	h.db.fail["ListGroupsMaintenanceWindows"] = errBoom
	if _, err := h.svc.Get(t.Context(), g.PublicID); !errors.Is(err, errBoom) {
		t.Errorf("get = %v", err)
	}
	h.db.fail["ListWindowRefs"] = errBoom
	if _, err := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Limit: 10}); !errors.Is(err, errBoom) {
		t.Errorf("timeline = %v", err)
	}
}

// windowUpdates is the harness of the rows of a Maintenance window's moments: the Alert Groups of newUpdates — of the
// Route db (2), acknowledged, snoozed and firing, and one of the Route net (3) — a worker with the effects of the
// windows, the decision of the windows, and the renderings of the re-render step.
type windowUpdates struct {
	*updates
	fx         *fakeWindows
	keep       *fakeKeep
	renderings []Rendering
}

func newWindowUpdates(t *testing.T) *windowUpdates {
	t.Helper()
	w := &windowUpdates{updates: newUpdates(t), fx: &fakeWindows{windows: map[int64]MaintenanceWindow{}},
		keep: &fakeKeep{}}
	w.svc.SetKeepBack(w.keep)
	w.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
		w.renderings = append(w.renderings, r)
		return nil
	})
	w.worker.Windows = w.fx
	w.db.hints = nil
	return w
}

// window adds the window id on the object of objectType, objectID, to the effects: active, its release not queued,
// changed last now.
func (w *windowUpdates) window(id int64, objectType string, objectID int64, objectPublicID string) {
	w.fx.windows[id] = MaintenanceWindow{ID: id, PublicID: windowPublicID(id), ObjectType: objectType,
		ObjectID: objectID, ObjectPublicID: objectPublicID, Active: true, ChangedAt: w.clock.Now()}
}

// released makes the window id end, its release queued.
func (w *windowUpdates) released(id int64) {
	m := w.fx.windows[id]
	m.Active, m.Released = false, true
	w.fx.windows[id] = m
}

// row inserts the work row of a moment of the window, as maintenance does.
func (w *windowUpdates) row(kind string, window int64, cause MaintenanceCause) {
	w.db.updates = append(w.db.updates, &fakeUpdate{id: w.db.id(), kind: kind, windowID: window, cause: string(cause),
		requested: w.clock.Now()})
}

// keptBack makes g kept back by the windows, as an earlier decision left it.
func (w *windowUpdates) keptBack(g *dbgen.LockGroupsRow, windows ...int64) {
	g.KeptBack = true
	w.db.maint().kept[g.ID] = windows
}

// started is the maintenance_started entry of an Alert Group naming the window, and ended the maintenance_ended entry
// naming the window 71 with the cause, as maintenanceEntries writes them.
func started(window string) string {
	return "maintenance_started/system/maintenance_started/quiet//" + window + "///system/system"
}

func ended(loud bool, cause MaintenanceCause) string {
	if loud {
		return "maintenance_ended/system/maintenance_ended/loud/new_alert_group/71/" + string(cause) + "//system/system"
	}
	return "maintenance_ended/system/maintenance_ended/quiet//71/" + string(cause) + "//system/system"
}

// TestWindowStart is C-34.FR-8, FR-13, FR-16, FR-22, C-34.AC-9 and C-34.AC-17 in the worker: the keep_back row of a
// window on the Route db walks its open Alert Groups by id, two a batch here, each batch deciding them all before it
// takes any membership lock; each that the windows now keep back records the Quiet maintenance_started naming the
// window, as a system transition by Muster, is rendered kept back and counted by its Route; the snoozed one, which
// another window already kept back, gains the window without an entry; the Alert Group of another Route is not walked.
// The first batch adds to affected_count and moves the cursor, the last deletes the row, and the start is logged once
// after it committed with the count of the row. A second run of the start records nothing more and logs a count of 0.
func TestWindowStart(t *testing.T) {
	w := newWindowUpdates(t)
	w.worker.Batch = 2
	w.window(72, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.keptBack(w.snoozed, 71)
	var seen []int
	w.keep.decide = func(g *Group) Decision {
		seen = append(seen, len(w.db.reach.locks))
		return Decision{KeptBack: g.RouteID == 2, Windows: []int64{71, 72}}
	}
	before := keptBackCount()
	w.row(KindMaintenanceWindowKeepBack, 72, "")
	w.db.before["AdvanceWindowUpdate"] = func() {
		if len(w.fx.started) != 0 {
			t.Error("logged before the last batch")
		}
	}
	if next := w.round(t, w.worker); next != UpdateMaxWait || len(w.db.updates) != 0 {
		t.Fatalf("next %v, rows %d", next, len(w.db.updates))
	}
	for name, g := range map[string]*dbgen.LockGroupsRow{"acknowledged": w.acked, "firing": w.firing} {
		if got := w.maintenanceEntries(g); !g.KeptBack || !slices.Equal(got, []string{started("72")}) ||
			!slices.Equal(w.db.maint().kept[g.ID], []int64{71, 72}) {
			t.Errorf("%s: kept back %v by %v, %v", name, g.KeptBack, w.db.maint().kept[g.ID], got)
		}
	}
	if len(w.maintenanceEntries(w.snoozed)) != 0 || !w.snoozed.KeptBack ||
		!slices.Equal(w.db.maint().kept[w.snoozed.ID], []int64{71, 72}) {
		t.Errorf("the snoozed one: %v by %v", w.maintenanceEntries(w.snoozed), w.db.maint().kept[w.snoozed.ID])
	}
	if w.elsewhere.KeptBack || w.keep.calls != 3 || !slices.Equal(seen, []int{0, 0, 1}) {
		t.Errorf("another route's kept back %v; %d decisions with membership locks %v", w.elsewhere.KeptBack,
			w.keep.calls, seen)
	}
	if n := keptBackCount() - before; n != 2 {
		t.Errorf("counted %d", n)
	}
	if w.db.calls["AdvanceWindowUpdate"] != 1 || w.db.calls["ListCoveredRouteGroupsAfter"] != 2 ||
		!slices.Equal(w.fx.started, []string{"MW000000000072/2"}) || len(w.fx.ended) != 0 || w.fx.reads != 2 {
		t.Errorf("calls %v, started %v, ended %v, %d reads", w.db.calls, w.fx.started, w.fx.ended, w.fx.reads)
	}
	if len(w.renderings) != 3 || !w.renderings[0].KeptBack || len(w.renderings[0].Events) != 1 ||
		w.renderings[0].Events[0].Event != EventMaintenanceStarted || w.renderings[0].Events[0].Window != 72 ||
		w.renderings[0].Events[0].Loudness != Quiet || w.renderings[0].Actor.Kind != audit.ActorSystem {
		t.Errorf("renderings %+v", w.renderings)
	}
	// The snoozed one, whose windows changed while it stayed kept back, is rendered again without an event, so that the
	// time on its Root messages follows, and hinted.
	if r := w.renderings[1]; r.Group.ID != w.snoozed.ID || !r.KeptBack || !r.Configuration || len(r.Events) != 0 ||
		w.hintsOf(live.HintAlertGroup, w.snoozed) != 1 {
		t.Errorf("the snoozed one rendered %+v, %d hints", r, w.hintsOf(live.HintAlertGroup, w.snoozed))
	}
	if !strings.Contains(w.log.String(), `"event":"open_group_update_done","kind":"maintenance_window_keep_back",`+
		`"maintenance_window":"MW000000000072","alert_groups":2`) {
		t.Errorf("log %s", w.log)
	}

	// The start runs again: every Alert Group is already as decided, and nothing is rendered again.
	entries, hints := len(w.db.entries), len(w.db.hints)
	w.row(KindMaintenanceWindowKeepBack, 72, "")
	w.round(t, w.worker)
	if len(w.db.entries) != entries || keptBackCount()-before != 2 || len(w.renderings) != 3 ||
		len(w.db.hints) != hints || !slices.Equal(w.fx.started, []string{"MW000000000072/2", "MW000000000072/0"}) {
		t.Errorf("a second run: %d entries, %d renderings, %d hints, started %v", len(w.db.entries)-entries,
			len(w.renderings), len(w.db.hints)-hints, w.fx.started)
	}

	// Only the start of a window that covers it makes an Alert Group kept back: the firing one, which the rules would
	// keep back only by the window 71 of its Route, passed while Urgent, since another Team or Integration of it is in
	// no window, stays as it is, unnamed, uncounted and without the window; the acknowledged one, which the starting
	// window keeps back among others, starts.
	for _, c := range []struct {
		name, objectType string
		setup            func(w *windowUpdates)
	}{
		{"a Team", WindowOfTeam, func(w *windowUpdates) {
			w.db.teamsOf().groups[w.acked.ID] = []fakeGroupTeam{{fakeAlertTeam: fakeAlertTeam{team: 5}}}
			w.db.teamsOf().groups[w.firing.ID] = []fakeGroupTeam{{fakeAlertTeam: fakeAlertTeam{team: 5}},
				{fakeAlertTeam: fakeAlertTeam{team: search}}}
		}},
		{"an Integration", WindowOfIntegration, func(w *windowUpdates) {
			w.snoozed.IntegrationIds, w.elsewhere.IntegrationIds = []int64{6}, []int64{6}
			w.acked.IntegrationIds, w.firing.IntegrationIds = []int64{5}, []int64{5, 9}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWindowUpdates(t)
			w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
			w.window(80, c.objectType, 5, "NTAAAAAAAAAAAA")
			c.setup(w)
			w.keep.decide = func(g *Group) Decision {
				if g.ID == w.acked.ID {
					return Decision{KeptBack: true, Windows: []int64{71, 80}}
				}
				return Decision{KeptBack: true, Windows: []int64{71}}
			}
			before := keptBackCount()
			w.row(KindMaintenanceWindowKeepBack, 80, "")
			w.round(t, w.worker)
			if got := w.maintenanceEntries(w.firing); w.firing.KeptBack || len(got) != 0 ||
				len(w.db.maint().kept[w.firing.ID]) != 0 {
				t.Errorf("the firing one: kept back %v by %v, %v", w.firing.KeptBack, w.db.maint().kept[w.firing.ID],
					got)
			}
			if got := w.maintenanceEntries(w.acked); !w.acked.KeptBack || !slices.Equal(got, []string{started("80")}) ||
				!slices.Equal(w.db.maint().kept[w.acked.ID], []int64{71, 80}) {
				t.Errorf("the acknowledged one: kept back %v by %v, %v", w.acked.KeptBack,
					w.db.maint().kept[w.acked.ID], got)
			}
			if n := keptBackCount() - before; n != 1 || w.keep.calls != 2 || len(w.renderings) != 1 ||
				!slices.Equal(w.fx.started, []string{"MW000000000080/1"}) {
				t.Errorf("counted %d, %d decisions, %d renderings, started %v", n, w.keep.calls, len(w.renderings),
					w.fx.started)
			}
		})
	}
}

// TestWindowStartObjects is C-34.FR-6, FR-7, FR-8 and FR-22 in the worker: the keep_back row of a window on an
// Integration walks the open Alert Groups with an Alert of it, those whose Internal alert names it by its integration
// label included, and of a window on a Team those with the Team among their Teams; a resolved one is never walked.
func TestWindowStartObjects(t *testing.T) {
	for _, c := range []struct {
		name, objectType string
		setup            func(w *windowUpdates)
		want             []func(w *windowUpdates) *dbgen.LockGroupsRow
	}{
		{"an Integration", WindowOfIntegration, func(w *windowUpdates) {
			w.acked.IntegrationIds, w.snoozed.IntegrationIds, w.elsewhere.IntegrationIds = []int64{6}, []int64{6},
				[]int64{9}
			w.db.maint().named[w.elsewhere.ID] = "NTAAAAAAAAAAAA"
			w.db.maint().named[w.snoozed.ID] = "NTBBBBBBBBBBBB"
		}, []func(w *windowUpdates) *dbgen.LockGroupsRow{
			func(w *windowUpdates) *dbgen.LockGroupsRow { return w.firing },
			func(w *windowUpdates) *dbgen.LockGroupsRow { return w.elsewhere },
		}},
		{"a Team", WindowOfTeam, func(w *windowUpdates) {
			w.db.teamsOf().groups[w.acked.ID] = []fakeGroupTeam{{fakeAlertTeam: fakeAlertTeam{team: 5}}}
			w.db.teamsOf().groups[w.firing.ID] = []fakeGroupTeam{{fakeAlertTeam: fakeAlertTeam{team: search}},
				{fakeAlertTeam: fakeAlertTeam{team: 5}}}
		}, []func(w *windowUpdates) *dbgen.LockGroupsRow{
			func(w *windowUpdates) *dbgen.LockGroupsRow { return w.acked },
			func(w *windowUpdates) *dbgen.LockGroupsRow { return w.firing },
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWindowUpdates(t)
			w.window(80, c.objectType, 5, "NTAAAAAAAAAAAA")
			c.setup(w)
			resolved := w.firingOn(t, 2, "gone")
			resolved.Status, resolved.IntegrationIds = "resolved", []int64{5}
			w.db.teamsOf().groups[resolved.ID] = []fakeGroupTeam{{fakeAlertTeam: fakeAlertTeam{team: 5}}}
			w.keep.decide, w.keep.calls = keptBy(80), 0
			w.row(KindMaintenanceWindowKeepBack, 80, "")
			w.round(t, w.worker)
			var want, got []int64
			for _, g := range c.want {
				want = append(want, g(w).ID)
			}
			for _, g := range []*dbgen.LockGroupsRow{w.acked, w.snoozed, w.firing, w.elsewhere, resolved} {
				if g.KeptBack {
					got = append(got, g.ID)
				}
			}
			if !slices.Equal(got, want) || w.keep.calls != len(want) ||
				!slices.Equal(w.fx.started, []string{fmt.Sprintf("MW000000000080/%d", len(want))}) {
				t.Errorf("kept back %v, want %v; %d decisions, started %v", got, want, w.keep.calls, w.fx.started)
			}
		})
	}
}

// TestWindowStartNotActive is C-34.FR-16 in the worker: a keep_back row whose window keeps nothing back any more —
// closed or ended before the row was claimed, or its release queued — is deleted without deciding or changing an Alert
// Group, and the start is logged with a count of 0; a row whose window is gone is deleted without a line.
func TestWindowStartNotActive(t *testing.T) {
	w := newWindowUpdates(t)
	w.window(72, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.released(72)
	w.keep.decide = keptBy(72)
	w.row(KindMaintenanceWindowKeepBack, 72, "")
	w.row(KindMaintenanceWindowRelease, 73, CauseWindowEnded)
	w.round(t, w.worker)
	if len(w.db.updates) != 0 || w.keep.calls != 0 || w.db.calls["ListCoveredRouteGroupsAfter"] != 0 ||
		len(w.db.entries) != w.initialEntries() || !slices.Equal(w.fx.started, []string{"MW000000000072/0"}) ||
		len(w.fx.ended) != 0 {
		t.Errorf("rows %d, %d decisions, calls %v, started %v, ended %v", len(w.db.updates), w.keep.calls,
			w.db.calls, w.fx.started, w.fx.ended)
	}
}

// initialEntries are the Timeline entries newUpdates recorded.
func (w *windowUpdates) initialEntries() int {
	n := 0
	for _, e := range w.db.entries {
		if ev := Event(e.Event.String); ev != EventMaintenanceStarted && ev != EventMaintenanceEnded {
			n++
		}
	}
	return n
}

// TestWindowRelease is C-34.FR-8, FR-13, FR-16, C-34.AC-4 and C-34.AC-9 in the worker: the release row of a window
// whose end, early close or object's deletion queued its release walks the Alert Groups it keeps back, decided again
// before any membership lock: the snoozed one, which another window still keeps back, stays so with that window alone,
// without an entry; the others record maintenance_ended with the row's cause naming the window, Loud with the Mentions
// of a new Alert Group for the firing one nobody owns and Quiet for the acknowledged one and the one whose Alerts
// resolved; the last batch finds no Alert Group listing the window, deletes the row and logs the end once, with the
// count.
func TestWindowRelease(t *testing.T) {
	for _, cause := range []MaintenanceCause{CauseWindowEnded, CauseWindowClosed, CauseWindowDeleted} {
		t.Run(string(cause), func(t *testing.T) {
			w := newWindowUpdates(t)
			w.worker.Batch = 3
			w.window(71, WindowOfTeam, 5, "TMAAAAAAAAAAAA")
			w.released(71)
			resolved := w.firingOn(t, 2, "gone")
			resolved.Status = "resolved"
			w.keptBack(w.acked, 71)
			w.keptBack(w.snoozed, 71, 72)
			w.keptBack(w.firing, 71)
			w.keptBack(resolved, 71)
			var seen []int
			w.keep.decide = func(g *Group) Decision {
				seen = append(seen, len(w.db.reach.locks))
				if g.ID == w.snoozed.ID {
					return Decision{KeptBack: true, Windows: []int64{72}}
				}
				return Decision{}
			}
			w.row(KindMaintenanceWindowRelease, 71, cause)
			w.round(t, w.worker)
			for _, c := range []struct {
				g    *dbgen.LockGroupsRow
				want []string
			}{
				{w.acked, []string{ended(false, cause)}},
				{w.firing, []string{ended(true, cause)}},
				{resolved, []string{ended(false, cause)}},
				{w.snoozed, nil},
			} {
				if got := w.maintenanceEntries(c.g); !slices.Equal(got, c.want) || c.g.KeptBack != (c.want == nil) {
					t.Errorf("#%d: %v, kept back %v; want %v", c.g.Number, got, c.g.KeptBack, c.want)
				}
			}
			if !slices.Equal(w.db.maint().kept[w.snoozed.ID], []int64{72}) || len(w.db.maint().kept[w.acked.ID]) != 0 {
				t.Errorf("windows %v", w.db.maint().kept)
			}
			// The snoozed one, kept back by the window left, is rendered again without an event and hinted.
			if got := w.renderingsOf(w.snoozed); len(got) != 1 || !got[0].Configuration || len(got[0].Events) != 0 ||
				!got[0].KeptBack || w.hintsOf(live.HintAlertGroup, w.snoozed) != 1 {
				t.Errorf("the snoozed one rendered %+v, %d hints", got, w.hintsOf(live.HintAlertGroup, w.snoozed))
			}
			if !slices.Equal(seen, []int{0, 0, 0, 1}) || len(w.db.updates) != 0 ||
				w.db.calls["WindowKeepsBack"] != 1 || len(w.fx.started) != 0 ||
				!slices.Equal(w.fx.ended, []string{"MW000000000071/" + string(cause) + "/3"}) {
				t.Errorf("membership locks %v, rows %d, calls %v, started %v, ended %v", seen, len(w.db.updates),
					w.db.calls, w.fx.started, w.fx.ended)
			}
		})
	}
}

// releasedCount is muster_maintenance_released_total of the Route db with the outcome.
func releasedCount(outcome string) uint64 {
	return metrics.MaintenanceReleased.With("RTDBAAAAAAAAAA", outcome).Get()
}

// TestReleaseRendering is C-34.FR-17 to FR-19, FR-22, C-34.AC-13, C-34.AC-17 and C-26.FR-5 in the dispatcher, as the
// batch of a window's release row runs it, after the window's end: the rendering of each release hands delivery a
// Release with the cause, the end of the window — its ends_at, which a change that leaves the window running does not
// name — whether the Alert Group resolved, whether it was
// published before and whether its maintenance_ended is Loud; each release is counted in
// muster_maintenance_released_total by the Route and its outcome — resolved, updated for one published before,
// published for one never published — once the batch committed. One published before and firing records, in the same
// change, a Loud destination_joined with new_alert_group in each Destination its reach gained meanwhile, here by a rise
// to critical; one never published records none, as its Destinations are part of its first Publication. Every other
// rendering hands no Release.
func TestReleaseRendering(t *testing.T) {
	w := newWindowUpdates(t)
	w.withReach()
	w.worker.Batch = 5
	w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.released(71)
	end := w.clock.Now().Add(-5 * time.Minute)
	w.db.maint().refs[71] = dbgen.ListWindowRefsRow{ID: 71, PublicID: "MW000000000071", ObjectType: "route",
		StartsAt: end.Add(-time.Hour), EndsAt: end, ObjectPublicID: "RTDBAAAAAAAAAA", ObjectName: "db"}
	resolved := w.firingOn(t, 2, "gone")
	resolved.Status = "resolved"
	w.published(w.firing, destNotice)
	w.firing.SeverityLevel = "critical"
	for _, g := range []*dbgen.LockGroupsRow{w.acked, w.firing, resolved} {
		w.keptBack(g, 71)
	}
	w.renderings = nil
	before := map[string]uint64{}
	for _, o := range metrics.MaintenanceReleasedOutcomes {
		before[o] = releasedCount(o)
	}
	w.row(KindMaintenanceWindowRelease, 71, CauseWindowEnded)
	w.round(t, w.worker)
	releases := map[int64]Release{}
	for _, r := range w.renderings {
		if r.Released != nil {
			releases[r.Group.ID] = *r.Released
		} else if causeOf(r.Events) != "" {
			t.Errorf("a rendering of maintenance_ended without a Release: %+v", r)
		}
	}
	for _, c := range []struct {
		g    *dbgen.LockGroupsRow
		want Release
	}{
		{w.acked, Release{Cause: CauseWindowEnded, End: &end}},
		{w.firing, Release{Cause: CauseWindowEnded, End: &end, Published: true, Loud: true}},
		{resolved, Release{Cause: CauseWindowEnded, End: &end, Resolved: true}},
	} {
		got, ok := releases[c.g.ID]
		if !ok || got.Cause != c.want.Cause || got.End == nil || !got.End.Equal(end) || got.Resolved != c.want.Resolved ||
			got.Published != c.want.Published || got.Loud != c.want.Loud {
			t.Errorf("#%d: release %+v, want %+v", c.g.Number, got, c.want)
		}
	}
	for o, want := range map[string]uint64{"published": 1, "updated": 1, "resolved": 1} {
		if got := releasedCount(o) - before[o]; got != want {
			t.Errorf("released %s: counted %d, want %d", o, got, want)
		}
	}
	joined := w.joinedEntries(w.firing)
	if len(joined) != 1 || joined[0].DestinationID.Int64 != destCritical || joined[0].Loudness.String != string(Loud) ||
		!slices.Equal(joined[0].Mentions, []string{"new_alert_group"}) {
		t.Errorf("destination_joined of the alert group published before: %v", w.events(w.firing))
	}
	if n := len(w.joinedEntries(w.acked)) + len(w.joinedEntries(resolved)); n != 0 {
		t.Errorf("%d destination_joined of the alert groups never published or resolved", n)
	}
	for _, r := range w.renderings {
		if r.Group.ID == w.firing.ID && r.Released != nil {
			if j := r.Joined(); len(j) != 1 || j[destCritical].Destination == nil {
				t.Errorf("the release renders the joined destinations %v", j)
			}
		}
	}

	// A change that lets Urgent Alert Groups through leaves its window running: its release names no window's end.
	w2 := newWindowUpdates(t)
	w2.window(72, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w2.db.maint().refs[72] = dbgen.ListWindowRefsRow{ID: 72, PublicID: "MW000000000072", EndsAt: t0.Add(time.Hour)}
	w2.keptBack(w2.firing, 72)
	w2.firing.Urgent = true
	w2.keep.decide = func(*Group) Decision { return Decision{UrgentPass: true} }
	w2.renderings = nil
	w2.row(KindMaintenanceWindowRelease, 72, CauseWindowChanged)
	w2.round(t, w2.worker)
	var changed *Release
	for _, r := range w2.renderings {
		if r.Released != nil {
			changed = r.Released
		}
	}
	if changed == nil || changed.End != nil || changed.Cause != CauseWindowChanged {
		t.Errorf("the release of a changed window %+v", changed)
	}
}

// TestReleaseWithoutWindowEnd is C-34.FR-18 as revised in the dispatcher: an Alert Group that a rise to Urgent
// releases, at its own moment, hands delivery a Release without an end, whose mark names no time, Loud while it fires
// and nobody owns it; a window whose end cannot be read fails the release.
func TestReleaseWithoutWindowEnd(t *testing.T) {
	h := newHarness(t)
	keep := &fakeKeep{decide: keptBy(7)}
	h.svc.SetKeepBack(keep)
	var renderings []Rendering
	h.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
		renderings = append(renderings, r)
		return nil
	})
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	keep.decide = func(g *Group) Decision { return Decision{UrgentPass: g.Urgent} }
	renderings = nil
	h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x",
		"n": "2"}))
	var rel *Release
	for _, r := range renderings {
		if r.Released != nil {
			rel = r.Released
		}
	}
	if rel == nil || rel.Cause != CauseUrgent || rel.End != nil || rel.Published || rel.Resolved || !rel.Loud {
		t.Errorf("the release by a rise to urgent %+v", rel)
	}
	if windowEnded(CauseUrgent) || windowEnded(CauseMoved) || windowEnded(CauseWindowChanged) ||
		!windowEnded(CauseWindowDeleted) {
		t.Error("the causes of a window's end")
	}

	w := newWindowUpdates(t)
	w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.released(71)
	w.keptBack(w.firing, 71)
	w.db.fail["ListWindowRefs"] = errBoom
	w.row(KindMaintenanceWindowRelease, 71, CauseWindowEnded)
	if _, err := w.worker.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !w.firing.KeptBack {
		t.Error("released although the end of its window could not be read")
	}
}

// TestWindowChanged is C-34.FR-9, FR-13 and C-34.AC-12 in the worker: urgent_passes turned on in an active window
// leaves a release row window_changed, which releases at once the Urgent Alert Groups that every window keeping them
// back lets through, with maintenance_ended window_changed; one that another window that does not let them through
// still keeps back stays so, and so does one that is not Urgent. The window is not released, so the last batch asks no
// more, and the row logs nothing.
func TestWindowChanged(t *testing.T) {
	w := newWindowUpdates(t)
	w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.keptBack(w.firing, 71)
	w.keptBack(w.acked, 71, 72)
	w.keptBack(w.snoozed, 71)
	w.firing.Urgent, w.acked.Urgent = true, true
	w.keep.decide = func(g *Group) Decision {
		switch {
		case g.ID == w.acked.ID:
			return Decision{KeptBack: true, Windows: []int64{71, 72}}
		case g.Urgent:
			return Decision{UrgentPass: true}
		}
		return Decision{KeptBack: true, Windows: []int64{71}}
	}
	w.row(KindMaintenanceWindowRelease, 71, CauseWindowChanged)
	w.round(t, w.worker)
	if got := w.maintenanceEntries(w.firing); !slices.Equal(got, []string{ended(true, CauseWindowChanged)}) {
		t.Errorf("the urgent one: %v", got)
	}
	if !w.acked.KeptBack || !w.snoozed.KeptBack || len(w.maintenanceEntries(w.acked)) != 0 ||
		len(w.maintenanceEntries(w.snoozed)) != 0 || !slices.Equal(w.db.maint().kept[w.acked.ID], []int64{71, 72}) {
		t.Errorf("the others: %v %v", w.acked.KeptBack, w.snoozed.KeptBack)
	}
	for _, g := range []*dbgen.LockGroupsRow{w.acked, w.snoozed} {
		if got := w.renderingsOf(g); len(got) != 1 || !got[0].Configuration || len(got[0].Events) != 0 {
			t.Errorf("#%d rendered %+v", g.Number, got)
		}
	}
	if w.db.calls["WindowKeepsBack"] != 0 || len(w.fx.ended) != 0 || len(w.db.updates) != 0 {
		t.Errorf("calls %v, ended %v", w.db.calls, w.fx.ended)
	}
}

// renderingsOf are the renderings of the Alert Group g, in their order.
func (w *windowUpdates) renderingsOf(g *dbgen.LockGroupsRow) []Rendering {
	var out []Rendering
	for _, r := range w.renderings {
		if r.Group.ID == g.ID {
			out = append(out, r)
		}
	}
	return out
}

// TestWindowEndMoved is C-34.FR-11, FR-8 and FR-16 in the worker: the end of an active window, extended or brought
// forward without ending it, leaves a release row window_changed whose batches walk every Alert Group the window keeps
// back, two a batch here, and render each again once, without a lifecycle event and as a change of configuration, so
// that delivery edits only, Quietly, the time on its Root messages, with the live-update hint of each — the resolved one
// it still lists included —; nothing is released, recorded or saved, nothing is Loud, the window's end is not logged
// and the row is deleted. A change of the window while the row walked, which found the row waiting and inserted none,
// makes the next batch walk again from the first Alert Group for that change.
func TestWindowEndMoved(t *testing.T) {
	setup := func(t *testing.T) (*windowUpdates, []*dbgen.LockGroupsRow) {
		w := newWindowUpdates(t)
		w.worker.Batch = 2
		w.window(71, WindowOfTeam, 5, "TMAAAAAAAAAAAA")
		resolved := w.firingOn(t, 2, "gone")
		resolved.Status = "resolved"
		w.keptBack(w.acked, 71)
		w.keptBack(w.snoozed, 71, 72)
		w.keptBack(w.firing, 71)
		w.keptBack(resolved, 71)
		w.keep.decide = func(g *Group) Decision {
			return Decision{KeptBack: true, Windows: slices.Clone(w.db.maint().kept[g.ID])}
		}
		w.renderings, w.db.hints = nil, nil
		w.db.calls = map[string]int{}
		return w, []*dbgen.LockGroupsRow{w.acked, w.snoozed, w.firing, resolved}
	}
	t.Run("walked once", func(t *testing.T) {
		w, kept := setup(t)
		entries := len(w.db.entries)
		w.row(KindMaintenanceWindowRelease, 71, CauseWindowChanged)
		w.round(t, w.worker)
		for _, g := range kept {
			got := w.renderingsOf(g)
			if len(got) != 1 || !got[0].Configuration || !got[0].KeptBack || len(got[0].Events) != 0 ||
				got[0].Cause != "" || got[0].Actor.Kind != audit.ActorSystem || !g.KeptBack ||
				w.hintsOf(live.HintAlertGroup, g) != 1 {
				t.Errorf("#%d: kept back %v, rendered %+v, %d hints", g.Number, g.KeptBack, got,
					w.hintsOf(live.HintAlertGroup, g))
			}
		}
		if len(w.renderings) != 4 || len(w.db.entries) != entries || w.db.calls["SaveGroup"] != 0 ||
			w.hintsOf(live.HintAlertGroups, nil) != 0 || w.db.calls["AdvanceWindowUpdate"] != 2 ||
			w.db.calls["WindowKeepsBack"] != 0 || len(w.fx.ended) != 0 || len(w.db.updates) != 0 {
			t.Errorf("%d renderings, %d entries, calls %v, ended %v, rows %d", len(w.renderings),
				len(w.db.entries)-entries, w.db.calls, w.fx.ended, len(w.db.updates))
		}
	})
	t.Run("attached to a main Alert Group kept back by the same window", func(t *testing.T) {
		w, _ := setup(t)
		w.people()
		m, g := w.firing, w.elsewhere
		w.attach(t, g, m)
		w.renderings, w.db.hints = nil, nil
		entries := len(w.db.entries)
		w.row(KindMaintenanceWindowRelease, 71, CauseWindowChanged)
		w.round(t, w.worker)
		for _, group := range []*dbgen.LockGroupsRow{m, g} {
			got := w.renderingsOf(group)
			if len(got) != 1 || !got[0].Configuration || !got[0].KeptBack || len(got[0].Events) != 0 ||
				w.hintsOf(live.HintAlertGroup, group) != 1 {
				t.Errorf("#%d: %d renderings for the new end, %d hints", group.Number, len(got),
					w.hintsOf(live.HintAlertGroup, group))
			}
		}
		if len(w.db.entries) != entries || !slices.Equal(w.db.maint().kept[g.ID], []int64{71}) {
			t.Errorf("new entries %d, windows %v", len(w.db.entries)-entries, w.db.maint().kept[g.ID])
		}
	})
	t.Run("changed again while it walked", func(t *testing.T) {
		w, kept := setup(t)
		w.row(KindMaintenanceWindowRelease, 71, CauseWindowChanged)
		w.db.before["AdvanceWindowUpdate"] = func() {
			m := w.fx.windows[71]
			m.ChangedAt = m.ChangedAt.Add(time.Minute)
			w.fx.windows[71] = m
		}
		w.round(t, w.worker)
		for i, g := range kept {
			want := 1
			if i < 2 {
				want = 2
			}
			if got := len(w.renderingsOf(g)); got != want || w.hintsOf(live.HintAlertGroup, g) != want {
				t.Errorf("#%d rendered %d times, %d hints; want %d", g.Number, got, w.hintsOf(live.HintAlertGroup, g),
					want)
			}
		}
		if w.db.calls["AdvanceWindowUpdate"] != 3 || len(w.db.updates) != 0 {
			t.Errorf("calls %v, rows %d", w.db.calls, len(w.db.updates))
		}
	})
}

// TestWindowChangedAfterItEnded is C-34.FR-13 and FR-16 in the worker: a release row window_changed whose window keeps
// nothing back any more — closed or ended while the row waited, its release queued — is deleted without deciding,
// releasing or rendering an Alert Group and without asking whether one still lists the window, so that the release
// row of that end releases them with its own cause; nothing is logged.
func TestWindowChangedAfterItEnded(t *testing.T) {
	w := newWindowUpdates(t)
	w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.released(71)
	w.keptBack(w.acked, 71)
	w.keep.decide = func(*Group) Decision { return Decision{} }
	w.renderings = nil
	w.row(KindMaintenanceWindowRelease, 71, CauseWindowChanged)
	w.round(t, w.worker)
	if !w.acked.KeptBack || len(w.maintenanceEntries(w.acked)) != 0 || w.keep.calls != 0 || len(w.renderings) != 0 ||
		w.db.calls["WindowKeepsBack"] != 0 || len(w.db.updates) != 0 || len(w.fx.ended) != 0 {
		t.Errorf("kept back %v, %d decisions, %d renderings, calls %v, rows %d, ended %v", w.acked.KeptBack,
			w.keep.calls, len(w.renderings), w.db.calls, len(w.db.updates), w.fx.ended)
	}
	w.row(KindMaintenanceWindowRelease, 71, CauseWindowClosed)
	w.round(t, w.worker)
	if got := w.maintenanceEntries(w.acked); !slices.Equal(got, []string{ended(false, CauseWindowClosed)}) {
		t.Errorf("released by the close: %v", got)
	}
}

// TestWindowChangedLeavesAnotherEnd is C-34.FR-13 and FR-16 in the worker: an Alert Group kept back by two Team
// windows, one of which ended — its release queued, its release row not yet at the Alert Group — is not released by a
// release row window_changed of the other, although the decision, which counts the ended window as no longer active,
// no longer keeps it back: it stays kept back by both windows, without an entry, a rendering or a hint. The release row
// of the ended window then releases it with its own cause, naming it. An Urgent Alert Group that every window keeping it
// back lets through is still released by the row window_changed, naming the changed window.
func TestWindowChangedLeavesAnotherEnd(t *testing.T) {
	w := newWindowUpdates(t)
	w.window(71, WindowOfTeam, 5, "TMAAAAAAAAAAAA")
	w.window(72, WindowOfTeam, 6, "TMBBBBBBBBBBBB")
	w.released(71)
	w.keptBack(w.acked, 71, 72)
	w.keptBack(w.firing, 72)
	w.firing.Urgent = true
	w.keep.decide = func(g *Group) Decision {
		if g.Urgent {
			return Decision{UrgentPass: true}
		}
		return Decision{UncoveredTeams: []int64{5}}
	}
	w.renderings, w.db.hints = nil, nil
	w.row(KindMaintenanceWindowRelease, 72, CauseWindowChanged)
	w.round(t, w.worker)
	if !w.acked.KeptBack || len(w.maintenanceEntries(w.acked)) != 0 ||
		!slices.Equal(w.db.maint().kept[w.acked.ID], []int64{71, 72}) || len(w.renderingsOf(w.acked)) != 0 ||
		w.hintsOf(live.HintAlertGroup, w.acked) != 0 {
		t.Errorf("the one the ended window kept back: kept back %v by %v, %v, %d renderings, %d hints",
			w.acked.KeptBack, w.db.maint().kept[w.acked.ID], w.maintenanceEntries(w.acked),
			len(w.renderingsOf(w.acked)), w.hintsOf(live.HintAlertGroup, w.acked))
	}
	urgent := "maintenance_ended/system/maintenance_ended/loud/new_alert_group/72/window_changed//system/system"
	if got := w.maintenanceEntries(w.firing); w.firing.KeptBack || !slices.Equal(got, []string{urgent}) {
		t.Errorf("the urgent one: kept back %v, %v", w.firing.KeptBack, got)
	}
	if len(w.db.updates) != 0 || w.db.calls["WindowKeepsBack"] != 0 || len(w.fx.ended) != 0 {
		t.Errorf("rows %d, calls %v, ended %v", len(w.db.updates), w.db.calls, w.fx.ended)
	}

	w.row(KindMaintenanceWindowRelease, 71, CauseWindowEnded)
	w.round(t, w.worker)
	if got := w.maintenanceEntries(w.acked); w.acked.KeptBack || !slices.Equal(got, []string{ended(false,
		CauseWindowEnded)}) || len(w.db.maint().kept[w.acked.ID]) != 0 {
		t.Errorf("released by the end: kept back %v by %v, %v", w.acked.KeptBack, w.db.maint().kept[w.acked.ID], got)
	}
	if len(w.db.updates) != 0 || w.db.calls["WindowKeepsBack"] != 1 ||
		!slices.Equal(w.fx.ended, []string{"MW000000000071/window_ended/1"}) {
		t.Errorf("rows %d, calls %v, ended %v", len(w.db.updates), w.db.calls, w.fx.ended)
	}
}

// TestWindowReleaseWalksAgain is C-34.FR-16 in the worker: when the last batch of the release row of a released
// window finds an Alert Group that still lists the window — kept back by it by a creation or a move while the walk ran
// — it moves the cursor back to the first Alert Group and walks again, so that the row is deleted only once none
// does, and the end is logged once with every Alert Group it released.
func TestWindowReleaseWalksAgain(t *testing.T) {
	w := newWindowUpdates(t)
	w.worker.Batch = 2
	w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.released(71)
	w.keptBack(w.acked, 71)
	w.keptBack(w.snoozed, 71)
	w.db.before["WindowKeepsBack"] = func() { w.keptBack(w.elsewhere, 71) }
	w.row(KindMaintenanceWindowRelease, 71, CauseWindowEnded)
	w.round(t, w.worker)
	for _, g := range []*dbgen.LockGroupsRow{w.acked, w.snoozed, w.elsewhere} {
		if g.KeptBack || len(w.maintenanceEntries(g)) != 1 {
			t.Errorf("#%d: kept back %v, %v", g.Number, g.KeptBack, w.maintenanceEntries(g))
		}
	}
	if w.db.calls["WindowKeepsBack"] != 2 || w.db.calls["AdvanceWindowUpdate"] != 2 || len(w.db.updates) != 0 ||
		!slices.Equal(w.fx.ended, []string{"MW000000000071/window_ended/3"}) {
		t.Errorf("calls %v, rows %d, ended %v", w.db.calls, len(w.db.updates), w.fx.ended)
	}
}

// TestWindowRowLeaseLost is ADR-0007 for the rows of a window's moments: a replica whose lease ran out after a batch
// committed leaves the row to another, which goes on after that batch with the count it stored, so that the start is
// logged once, by the replica that ran the last batch, with every Alert Group the start kept back.
func TestWindowRowLeaseLost(t *testing.T) {
	w := newWindowUpdates(t)
	w.window(72, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.keep.decide = keptBy(72)
	w.row(KindMaintenanceWindowKeepBack, 72, "")
	claimed, ok, err := w.svc.claimUpdate(t.Context(), w.worker.Lease, w.worker.kinds())
	if err != nil || !ok || claimed.windowPID != "MW000000000072" {
		t.Fatalf("claim = %+v, %v, %v", claimed, ok, err)
	}
	if out, err := w.svc.updateBatch(t.Context(), w.worker.Lease, claimed, 2, w.fx); err != nil || out.done ||
		out.changed != 2 {
		t.Fatalf("the first batch = %+v, %v", out, err)
	}
	w.real.Advance(UpdateLease)
	b := w.workerOf("replica-b")
	b.Windows = w.fx
	w.round(t, b)
	if out, err := w.svc.updateBatch(t.Context(), w.worker.Lease, claimed, 2, w.fx); err != nil || !out.lost {
		t.Errorf("the first replica after its lease = %+v, %v", out, err)
	}
	if !w.acked.KeptBack || !w.snoozed.KeptBack || !w.firing.KeptBack || len(w.db.updates) != 0 ||
		!slices.Equal(w.fx.started, []string{"MW000000000072/3"}) {
		t.Errorf("kept back %v %v %v, rows %d, started %v", w.acked.KeptBack, w.snoozed.KeptBack, w.firing.KeptBack,
			len(w.db.updates), w.fx.started)
	}
}

// TestWindowKinds: a worker claims the rows of a window's moments only with the windows' effects, so that one without
// leaves them to another replica.
func TestWindowKinds(t *testing.T) {
	w := newWindowUpdates(t)
	w.window(72, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.row(KindMaintenanceWindowKeepBack, 72, "")
	without := w.workerOf("replica-b")
	if next := w.round(t, without); next != UpdateMaxWait || len(w.db.updates) != 1 || w.fx.reads != 0 {
		t.Errorf("without the effects: next %v, rows %d", next, len(w.db.updates))
	}
	w.round(t, w.worker)
	if len(w.db.updates) != 0 || w.fx.reads != 1 {
		t.Errorf("with the effects: rows %d, reads %d", len(w.db.updates), w.fx.reads)
	}
}

// TestWindowStaleAndUndecided: a release row removes the window from an Alert Group that lists it although it is no
// longer kept back, without an entry, so that the walk ends; without a decision of the windows a start keeps nothing
// back and a release releases every Alert Group the window keeps back.
func TestWindowStaleAndUndecided(t *testing.T) {
	w := newWindowUpdates(t)
	w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.released(71)
	w.db.maint().kept[w.acked.ID] = []int64{71}
	w.keptBack(w.firing, 71)
	w.svc.SetKeepBack(nil)
	w.row(KindMaintenanceWindowRelease, 71, CauseWindowEnded)
	w.round(t, w.worker)
	if len(w.db.maint().kept[w.acked.ID]) != 0 || len(w.maintenanceEntries(w.acked)) != 0 || w.firing.KeptBack ||
		!slices.Equal(w.fx.ended, []string{"MW000000000071/window_ended/1"}) {
		t.Errorf("windows %v, kept back %v, ended %v", w.db.maint().kept, w.firing.KeptBack, w.fx.ended)
	}
	w.window(72, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.row(KindMaintenanceWindowKeepBack, 72, "")
	w.round(t, w.worker)
	if w.acked.KeptBack || w.firing.KeptBack || !slices.Equal(w.fx.started, []string{"MW000000000072/0"}) {
		t.Errorf("started %v", w.fx.started)
	}
}

// TestWindowBatchFailures: a step of a batch of a window's row that fails fails the batch, which is logged and runs
// again once its lease runs out; a row of a window's moment without the effects or without its window fails too.
func TestWindowBatchFailures(t *testing.T) {
	for _, c := range []struct {
		name, fail string
		kind       string
		objectType string
		setup      func(w *windowUpdates)
	}{
		{"the window", "", KindMaintenanceWindowKeepBack, WindowOfRoute, func(w *windowUpdates) { w.fx.err = errBoom }},
		{"an unknown object", "", KindMaintenanceWindowKeepBack, "cluster", nil},
		{"the walk of a Route", "ListCoveredRouteGroupsAfter", KindMaintenanceWindowKeepBack, WindowOfRoute, nil},
		{"the walk of a release", "ListKeptBackGroupsAfter", KindMaintenanceWindowRelease, WindowOfRoute, nil},
		{"the lock", "LockGroups", KindMaintenanceWindowKeepBack, WindowOfRoute, nil},
		{"the decision", "", KindMaintenanceWindowKeepBack, WindowOfRoute, func(w *windowUpdates) {
			w.keep.err = errBoom
		}},
		{"the windows of one kept back", "AddGroupMaintenanceWindows", KindMaintenanceWindowKeepBack, WindowOfRoute,
			func(w *windowUpdates) { w.keptBack(w.acked, 71) }},
		{"the windows of one still kept back", "AddGroupMaintenanceWindows", KindMaintenanceWindowRelease,
			WindowOfRoute, nil},
		{"a stale listing", "DeleteGroupMaintenanceWindows", KindMaintenanceWindowRelease, WindowOfRoute,
			func(w *windowUpdates) { w.acked.KeptBack = false }},
		{"the membership locks of a start", "ShareRouteMembership", KindMaintenanceWindowKeepBack, WindowOfRoute, nil},
		{"the membership locks of a release", "ShareRouteMembership", KindMaintenanceWindowRelease, WindowOfRoute,
			func(w *windowUpdates) { w.keep.decide = nil }},
		{"the start", "InsertTimelineEntry", KindMaintenanceWindowKeepBack, WindowOfRoute, nil},
		{"the release", "InsertTimelineEntry", KindMaintenanceWindowRelease, WindowOfRoute,
			func(w *windowUpdates) { w.keep.decide = nil }},
		{"the decision of a release", "", KindMaintenanceWindowRelease, WindowOfRoute, func(w *windowUpdates) {
			w.keep.err = errBoom
		}},
		{"the windows of a release", "", KindMaintenanceWindowRelease, WindowOfRoute, func(w *windowUpdates) {
			w.keep.decide = nil
			w.db.before["ShareRouteMembership"] = func() { w.db.fail["DeleteGroupMaintenanceWindows"] = errBoom }
		}},
		{"the re-render of one still kept back", "", KindMaintenanceWindowRelease, WindowOfRoute,
			func(w *windowUpdates) {
				w.svc.SetRerender(func(context.Context, DBTX, Rendering) error { return errBoom })
			}},
		{"the fallback of one still kept back", "InsertTimelineEntry", KindMaintenanceWindowRelease, WindowOfRoute,
			func(w *windowUpdates) {
				w.svc.SetRerender(func(_ context.Context, _ DBTX, r Rendering) error {
					r.Fallback(TemplateFailure{Detail: "root_message"})
					r.Changed()
					return nil
				})
			}},
		{"the hint of one still kept back", "Notify", KindMaintenanceWindowRelease, WindowOfRoute, nil},
		{"the count", "GetRoutePolicy", KindMaintenanceWindowKeepBack, WindowOfRoute, nil},
		{"the progress", "AdvanceWindowUpdate", KindMaintenanceWindowKeepBack, WindowOfRoute,
			func(w *windowUpdates) { w.worker.Batch = 1 }},
		{"the question of the last batch", "WindowKeepsBack", KindMaintenanceWindowRelease, WindowOfRoute,
			func(w *windowUpdates) { w.released(71) }},
		{"the deletion of the row", "DeleteOpenGroupUpdate", KindMaintenanceWindowKeepBack, WindowOfRoute, nil},
		{"no effects", "", KindMaintenanceWindowKeepBack, WindowOfRoute, func(w *windowUpdates) {
			w.db.updates[0].windowID = 0
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWindowUpdates(t)
			w.window(71, c.objectType, 2, "RTDBAAAAAAAAAA")
			w.keptBack(w.acked, 71)
			w.keep.decide = func(g *Group) Decision {
				if g.ID == w.acked.ID && c.kind == KindMaintenanceWindowRelease {
					return Decision{KeptBack: true, Windows: []int64{72}}
				}
				return keptBy(71)(g)
			}
			cause := MaintenanceCause("")
			if c.kind == KindMaintenanceWindowRelease {
				cause = CauseWindowClosed
			}
			w.row(c.kind, 71, cause)
			if c.setup != nil {
				c.setup(w)
			}
			if c.fail != "" {
				w.db.fail[c.fail] = errBoom
			}
			w.log.Reset()
			w.round(t, w.worker)
			if !strings.Contains(w.log.String(), `"event":"open_group_update_failed"`) || len(w.db.updates) != 1 ||
				len(w.fx.started)+len(w.fx.ended) != 0 {
				t.Errorf("log %s, rows %d, started %v, ended %v", w.log, len(w.db.updates), w.fx.started, w.fx.ended)
			}
		})
	}
	// A row of a window's moment that a worker without the effects ran fails.
	w := newWindowUpdates(t)
	w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.row(KindMaintenanceWindowKeepBack, 71, "")
	claimed, _, _ := w.svc.claimUpdate(t.Context(), w.worker.Lease, w.worker.kinds())
	if _, err := w.svc.updateBatch(t.Context(), w.worker.Lease, claimed, 2, nil); err == nil ||
		!strings.Contains(err.Error(), "no handler for the kind") {
		t.Errorf("without the effects = %v", err)
	}
}

// attach attaches g to the main Alert Group m by Bob, and detach detaches it by Bob, through the Commands.
func (h *harness) attach(t *testing.T, g, m *dbgen.LockGroupsRow) {
	t.Helper()
	if _, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID); err != nil {
		t.Fatalf("attach #%d to #%d: %v", g.Number, m.Number, err)
	}
}

func (h *harness) detach(t *testing.T, g *dbgen.LockGroupsRow) {
	t.Helper()
	if _, err := h.svc.Detach(t.Context(), bobAttacher, g.PublicID); err != nil {
		t.Fatalf("detach #%d: %v", g.Number, err)
	}
}

// endedBy is the maintenance_ended entry naming the window with the cause, Loud with the Mentions of new_alert_group
// or Quiet, as maintenanceEntries writes it.
func endedBy(loud bool, window string, cause MaintenanceCause) string {
	if loud {
		return "maintenance_ended/system/maintenance_ended/loud/new_alert_group/" + window + "/" + string(cause) +
			"//system/system"
	}
	return "maintenance_ended/system/maintenance_ended/quiet//" + window + "/" + string(cause) + "//system/system"
}

// TestAttachedKeptBackWithTheMain is C-34.FR-8 and FR-13 as revised (journal D768, D770), C-37.FR-7, FR-8 and
// C-37.AC-13 in the worker and the Commands, with a window 71 on the Route db of the main Alert Group m (the firing one
// of the Route db) only and a window 75 on the Route net of the Alert Group g (the one of the Route net) only:
//   - attached to m, which 71 keeps back, g is kept back with it by 71, recording a Quiet maintenance_started without
//     Mentions naming 71, counted by its Route; the end of 71 releases g with m in the same round, Quietly, with the
//     cause window_ended, and starts none of its chains, while m's maintenance_ended is Loud;
//   - kept back by 75 and attached to m, which no window keeps back, g records a Quiet maintenance_ended with the cause
//     attached naming 75; the start of 75 again keeps nothing back while it is attached; detached while 75 is still
//     active, it is kept back again with maintenance_started naming 75 and starts no chain until 75 ends, whose release
//     is Loud, firing and nobody's;
//   - kept back only through m and detached, it records maintenance_ended with the cause detached, Loud since it is
//     firing, nobody owns it and it is no longer attached, and its chains start over once;
//   - kept back by 75 and attached to m kept back by 71, it records no event and takes m's window.
//
// renderingOf is the last rendering of g among rs that records the event e, nil for none.
func renderingOf(rs []Rendering, g *dbgen.LockGroupsRow, e Event) *Rendering {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i].Group.ID == g.ID && slices.ContainsFunc(rs[i].Events, func(x Recorded) bool { return x.Event == e }) {
			return &rs[i]
		}
	}
	return nil
}

func TestAttachedKeptBackWithTheMain(t *testing.T) {
	setup := func(t *testing.T) (*windowUpdates, *fakeChains, *dbgen.LockGroupsRow, *dbgen.LockGroupsRow) {
		w := newWindowUpdates(t)
		w.people()
		chains := w.withChains()
		for id, route := range map[int64]int64{71: 2, 75: 3} {
			w.window(id, WindowOfRoute, route, "RTAAAAAAAAAAAA")
			x := w.fx.windows[id]
			x.Active = false
			w.fx.windows[id] = x
		}
		m, g := w.firing, w.elsewhere
		w.publish(t, m, t0)
		w.publish(t, g, t0)
		return w, chains, m, g
	}
	// starts runs the start of the window id on its Route, which keeps back the open Alert Groups of the Route while it
	// is active, and ends its end, which keeps none back any more.
	starts := func(t *testing.T, w *windowUpdates, id int64) {
		t.Helper()
		x := w.fx.windows[id]
		x.Active = true
		w.fx.windows[id] = x
		w.keep.decide = func(g *Group) Decision {
			var ws []int64
			if g.RouteID == 2 && w.fx.windows[71].Active {
				ws = append(ws, 71)
			}
			if g.RouteID == 3 && w.fx.windows[75].Active {
				ws = append(ws, 75)
			}
			return Decision{KeptBack: len(ws) > 0, Windows: ws}
		}
		w.row(KindMaintenanceWindowKeepBack, id, "")
		w.round(t, w.worker)
	}
	ends := func(t *testing.T, w *windowUpdates, id int64) {
		t.Helper()
		w.released(id)
		w.row(KindMaintenanceWindowRelease, id, CauseWindowEnded)
		w.round(t, w.worker)
	}
	gChains := func(f *fakeChains, g *dbgen.LockGroupsRow) []string {
		var out []string
		for _, c := range f.calls {
			if c.group == g.ID {
				out = append(out, c.op+" "+cmp.Or(c.stop.Command, map[bool]string{true: "all"}[c.start.All]))
			}
		}
		return out
	}

	t.Run("with a kept-back main alert group", func(t *testing.T) {
		w, chains, m, g := setup(t)
		starts(t, w, 71)
		net := metrics.MaintenanceKeptBack.With("RTNETAAAAAAAAA")
		before := net.Get()
		w.attach(t, g, m)
		if !slices.ContainsFunc(w.renderingsOf(g), func(r Rendering) bool {
			return slices.ContainsFunc(r.Events, func(e Recorded) bool {
				return e.Event == EventMaintenanceStarted && e.BySystem
			})
		}) {
			t.Error("the rendering of the attach did not name the system for maintenance_started")
		}
		if got := w.maintenanceEntries(g); !g.KeptBack || !slices.Equal(got, []string{started("71")}) ||
			!slices.Equal(w.db.maint().kept[g.ID], []int64{71}) || net.Get()-before != 1 {
			t.Errorf("attached: kept back %v by %v, %v, counted %d", g.KeptBack, w.db.maint().kept[g.ID], got,
				net.Get()-before)
		}
		if got := gChains(chains, g); !slices.Equal(got, []string{"start all", "stop started_over"}) {
			t.Errorf("chains of g %v", got)
		}
		// The start of 75 on its own Route keeps nothing back while it is attached.
		starts(t, w, 75)
		if !slices.Equal(w.db.maint().kept[g.ID], []int64{71}) || len(w.maintenanceEntries(g)) != 1 {
			t.Errorf("after the start of its own window: %v, %v", w.db.maint().kept[g.ID], w.maintenanceEntries(g))
		}
		x := w.fx.windows[75]
		x.Active = false
		w.fx.windows[75] = x
		rounds := w.db.calls["LockOpenGroupUpdate"]
		ends(t, w, 71)
		if got := w.maintenanceEntries(g); g.KeptBack || !slices.Equal(got, []string{started("71"),
			endedBy(false, "71", CauseWindowEnded)}) || len(w.db.maint().kept[g.ID]) != 0 {
			t.Errorf("after the end: kept back %v by %v, %v", g.KeptBack, w.db.maint().kept[g.ID], got)
		}
		if got := w.maintenanceEntries(m); m.KeptBack || got[len(got)-1] != endedBy(true, "71", CauseWindowEnded) {
			t.Errorf("the main alert group: %v", got)
		}
		// Its release is rendered as one of an attached Alert Group, Quiet: delivery publishes its line Quietly and
		// sends no reply of the end (C-37.FR-7, S-205).
		if r := renderingOf(w.renderings, g, EventMaintenanceEnded); r == nil || !r.Attached || r.Released == nil ||
			r.Released.Loud || r.Released.Cause != CauseWindowEnded {
			t.Errorf("the release of g rendered %+v", r)
		}
		if w.db.calls["LockOpenGroupUpdate"]-rounds != 1 {
			t.Errorf("released in %d batches", w.db.calls["LockOpenGroupUpdate"]-rounds)
		}
		// The three of the Route db and g, released with m, are counted.
		if got := w.fx.ended; len(got) == 0 || got[len(got)-1] != windowPublicID(71)+"/window_ended/4" {
			t.Errorf("ended %v", got)
		}
		if got := gChains(chains, g); !slices.Equal(got, []string{"start all", "stop started_over"}) {
			t.Errorf("chains of g after the end %v", got)
		}
	})

	t.Run("kept back by its own window", func(t *testing.T) {
		w, chains, m, g := setup(t)
		starts(t, w, 75)
		if !g.KeptBack {
			t.Fatal("not kept back by its own window")
		}
		w.attach(t, g, m)
		if got := w.maintenanceEntries(g); g.KeptBack || !slices.Equal(got, []string{started("75"),
			endedBy(false, "75", CauseAttached)}) || len(w.db.maint().kept[g.ID]) != 0 {
			t.Errorf("attached: kept back %v by %v, %v", g.KeptBack, w.db.maint().kept[g.ID], got)
		}
		e := w.last(t, g)
		if e.ActorKind != "system" || e.Loudness.String != "quiet" || len(e.Mentions) != 0 {
			t.Errorf("maintenance_ended %+v", e.InsertTimelineEntryParams)
		}
		// The Attach is rendered with its release to follow, and the release as one of an attached Alert Group, so
		// that delivery sends the attached reply and no reply of the end (C-37.FR-7, S-205).
		if r := renderingOf(w.renderings, g, EventAttached); r == nil || !r.Releases || !r.Attached || !r.KeptBack {
			t.Errorf("the attach rendered %+v", r)
		}
		if r := renderingOf(w.renderings, g, EventMaintenanceEnded); r == nil || !r.Attached || r.Releases ||
			r.Released == nil || r.Released.Cause != CauseAttached || r.Released.Loud {
			t.Errorf("the release rendered %+v", r)
		}
		// Detached while 75 is still active: kept back again, and no chain starts until 75 ends.
		w.detach(t, g)
		if got := w.maintenanceEntries(g); !g.KeptBack || got[len(got)-1] != started("75") ||
			!slices.Equal(w.db.maint().kept[g.ID], []int64{75}) {
			t.Errorf("detached: kept back %v by %v, %v", g.KeptBack, w.db.maint().kept[g.ID], got)
		}
		// Its chains stopped when 75 kept it back, and neither the Attach nor the Detach started them.
		if got := gChains(chains, g); !slices.Equal(got, []string{"start all", "stop started_over"}) ||
			g.ChainGeneration != 1 {
			t.Errorf("chains of g after the detach %v, generation %d", got, g.ChainGeneration)
		}
		w.clock.Advance(time.Hour)
		ends(t, w, 75)
		if got := w.maintenanceEntries(g); g.KeptBack || got[len(got)-1] != endedBy(true, "75", CauseWindowEnded) {
			t.Errorf("after its window: %v", got)
		}
		if got := gChains(chains, g); !slices.Equal(got, []string{"start all", "stop started_over", "start all"}) ||
			g.ChainGeneration != 2 {
			t.Errorf("chains of g after its window %v, generation %d", got, g.ChainGeneration)
		}
	})

	t.Run("kept back only through the main alert group", func(t *testing.T) {
		w, chains, m, g := setup(t)
		w.attach(t, g, m)
		starts(t, w, 71)
		if !g.KeptBack || !slices.Equal(w.maintenanceEntries(g), []string{started("71")}) {
			t.Fatalf("not kept back with the main alert group: %v", w.maintenanceEntries(g))
		}
		w.clock.Advance(time.Minute)
		w.detach(t, g)
		if got := w.maintenanceEntries(g); g.KeptBack || got[len(got)-1] != endedBy(true, "71", CauseDetached) ||
			len(w.db.maint().kept[g.ID]) != 0 {
			t.Errorf("detached: kept back %v by %v, %v", g.KeptBack, w.db.maint().kept[g.ID], got)
		}
		// One start-over, at the release, with one new start of its chains.
		if got := gChains(chains, g); !slices.Equal(got, []string{"start all", "stop started_over", "start all"}) ||
			g.ChainGeneration != 2 {
			t.Errorf("chains of g %v, generation %d", got, g.ChainGeneration)
		}
		var r *Release
		for _, x := range w.renderings {
			if x.Group.ID == g.ID && x.Released != nil {
				r = x.Released
			}
		}
		if r == nil || r.Cause != CauseDetached || r.End != nil || !r.Loud || !r.Published {
			t.Errorf("the release rendered %+v", r)
		}
		// The Detach is rendered attached, with its release to follow, so that delivery sends its detached reply; the
		// release is no longer an attached Alert Group's, whose reply of C-34.FR-19 is sent (S-205).
		if x := renderingOf(w.renderings, g, EventDetached); x == nil || !x.Releases || !x.Attached || !x.KeptBack {
			t.Errorf("the detach rendered %+v", x)
		}
		if x := renderingOf(w.renderings, g, EventMaintenanceEnded); x == nil || x.Attached || x.Releases {
			t.Errorf("the release rendered %+v", x)
		}
		if !m.KeptBack {
			t.Error("the main alert group released")
		}
	})

	t.Run("detached while its own window and the main alert group's keep it back", func(t *testing.T) {
		w, chains, m, g := setup(t)
		starts(t, w, 71)
		w.attach(t, g, m)
		starts(t, w, 75)
		entries := len(w.maintenanceEntries(g))
		w.detach(t, g)
		if !g.KeptBack || len(w.maintenanceEntries(g)) != entries ||
			!slices.Equal(w.db.maint().kept[g.ID], []int64{75}) {
			t.Errorf("detached: kept back %v by %v, %v", g.KeptBack, w.db.maint().kept[g.ID], w.maintenanceEntries(g))
		}
		if got := gChains(chains, g); !slices.Equal(got, []string{"start all", "stop started_over"}) {
			t.Errorf("chains of g %v", got)
		}
	})

	t.Run("kept back by another window than the main alert group's", func(t *testing.T) {
		w, _, m, g := setup(t)
		starts(t, w, 71)
		starts(t, w, 75)
		entries := len(w.maintenanceEntries(g))
		w.attach(t, g, m)
		if !g.KeptBack || len(w.maintenanceEntries(g)) != entries ||
			!slices.Equal(w.db.maint().kept[g.ID], []int64{71}) {
			t.Errorf("attached: kept back %v by %v, %v", g.KeptBack, w.db.maint().kept[g.ID], w.maintenanceEntries(g))
		}
		v, err := w.svc.Get(t.Context(), g.PublicID)
		if err != nil || len(v.MaintenanceWindows) != 1 || v.MaintenanceWindows[0].id != 71 {
			t.Errorf("the read names %+v: %v", v.MaintenanceWindows, err)
		}
	})
}

// TestKeptBackFollowsTheMain is C-34.FR-8 as revised and C-37.FR-3 and FR-7 in the batches of a window's moments and
// at the main Alert Group's own moments: the attached Alert Groups of the main Alert Groups a batch changes are read
// in one statement and locked after them; a window that starts to keep m back among others gives its attached Alert
// Group the windows, rendering it again; the end of one of them leaves both kept back by the other; one that is listed
// by the release of a window that its main Alert Group no longer keeps it back by is released with the batch, so the
// walk ends; a release of m at its own moment — it became Urgent — releases g with the cause urgent.
func TestKeptBackFollowsTheMain(t *testing.T) {
	w := newWindowUpdates(t)
	w.people()
	w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	w.window(72, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	m, g := w.firing, w.elsewhere
	w.attach(t, g, m)
	active := []int64{71}
	w.keep.decide = func(x *Group) Decision {
		if x.RouteID != 2 {
			return Decision{}
		}
		return Decision{KeptBack: len(active) > 0, Windows: slices.Clone(active)}
	}
	w.row(KindMaintenanceWindowKeepBack, 71, "")
	w.round(t, w.worker)
	if !g.KeptBack || w.db.calls["ListAttachedGroupsOf"] != 1 || w.db.calls["ListAttachedGroups"] != 0 {
		t.Fatalf("kept back %v, read the attached ones %v", g.KeptBack, w.db.calls)
	}
	// The three of the Route db and g, which followed m, are counted.
	if !slices.Equal(w.fx.started, []string{windowPublicID(71) + "/4"}) {
		t.Errorf("started %v", w.fx.started)
	}
	// 72 starts: m stays kept back by both, and g takes them, rendered again without an event.
	active = []int64{71, 72}
	renderings := len(w.renderings)
	w.row(KindMaintenanceWindowKeepBack, 72, "")
	w.round(t, w.worker)
	if !slices.Equal(w.db.maint().kept[g.ID], []int64{71, 72}) || len(w.maintenanceEntries(g)) != 1 {
		t.Errorf("after 72: %v, %v", w.db.maint().kept[g.ID], w.maintenanceEntries(g))
	}
	var again bool
	for _, r := range w.renderings[renderings:] {
		again = again || (r.Group.ID == g.ID && r.Configuration && len(r.Events) == 0 && r.KeptBack)
	}
	if !again {
		t.Error("g not rendered again for its windows")
	}
	// 71 ends: both stay kept back by 72. A second Alert Group attached to m, listed with g, takes m's windows read
	// once for the batch.
	g2 := w.firingOn(t, 3, "g2")
	w.attach(t, g2, m)
	if !slices.Equal(w.db.maint().kept[g2.ID], []int64{71, 72}) {
		t.Fatalf("g2 attached: %v", w.db.maint().kept[g2.ID])
	}
	active = []int64{72}
	w.released(71)
	w.row(KindMaintenanceWindowRelease, 71, CauseWindowEnded)
	reads := w.db.calls["ListKeptBackWindows"]
	w.round(t, w.worker)
	if n := w.db.calls["ListKeptBackWindows"] - reads; n != 1 || !slices.Equal(w.db.maint().kept[g2.ID], []int64{72}) {
		t.Errorf("read the windows of m %d times; g2 by %v", n, w.db.maint().kept[g2.ID])
	}
	w.db.maint().kept[g2.ID], g2.KeptBack, g2.AttachedToID = nil, false, pgtype.Int8{}
	if !g.KeptBack || !m.KeptBack || !slices.Equal(w.db.maint().kept[g.ID], []int64{72}) || len(w.db.updates) != 0 {
		t.Errorf("after 71: kept back %v by %v, rows %d", g.KeptBack, w.db.maint().kept[g.ID], len(w.db.updates))
	}
	// g lists 72 while m no longer keeps it back, as no path leaves it: the release of 72 releases it in its batch.
	w.db.maint().kept[m.ID], m.KeptBack = nil, false
	for _, x := range []*dbgen.LockGroupsRow{w.acked, w.snoozed} {
		w.db.maint().kept[x.ID], x.KeptBack = nil, false
	}
	active = nil
	w.released(72)
	w.row(KindMaintenanceWindowRelease, 72, CauseWindowEnded)
	w.round(t, w.worker)
	if got := w.maintenanceEntries(g); g.KeptBack || got[len(got)-1] != endedBy(false, "72", CauseWindowEnded) ||
		len(w.db.updates) != 0 {
		t.Errorf("the left one: kept back %v, %v, rows %d", g.KeptBack, got, len(w.db.updates))
	}
	if want := []string{windowPublicID(71) + "/window_ended/0", windowPublicID(72) + "/window_ended/1"}; !slices.Equal(
		w.fx.ended, want) {
		t.Errorf("ended %v, want %v", w.fx.ended, want)
	}
	// At m's own moments: kept back by a move, released when it becomes Urgent through every window, g with it.
	h := newHarness(t)
	h.people()
	keep := &fakeKeep{decide: keptBy(71)}
	h.svc.SetKeepBack(keep)
	m = h.firing(t, "m")
	keep.decide = nil
	g = h.firingOn(t, 3, "g")
	h.attach(t, g, m)
	if !g.KeptBack || !slices.Equal(h.maintenanceEntries(g), []string{started("71")}) {
		t.Fatalf("attached to m kept back at its creation: %v", h.maintenanceEntries(g))
	}
	// An Alert that joins m while another window covers it too gives g both windows, without an event.
	keep.decide = keptBy(71, 72)
	h.changes(t, ingest.ChangeFired, h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "m",
		"n": "1"}))
	if !slices.Equal(h.db.maint().kept[g.ID], []int64{71, 72}) || len(h.maintenanceEntries(g)) != 1 {
		t.Errorf("after m's windows changed: %v, %v", h.db.maint().kept[g.ID], h.maintenanceEntries(g))
	}
	keep.decide = func(*Group) Decision { return Decision{UrgentPass: true} }
	h.changes(t, ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "m",
		"n": "2"}))
	if got := h.maintenanceEntries(g); g.KeptBack || got[len(got)-1] != endedBy(false, "71", CauseUrgent) ||
		h.db.calls["ListAttachedGroups"] == 0 {
		t.Errorf("released with m at its own moment: %v, %v", got, h.db.calls)
	}
}

// TestWalkSharesTheAttachedUpFront is C-37.FR-3 and FR-7 in the walk of a raised Minimum severity: m, kept back by a
// window, becomes Urgent and every window lets it through, so its release releases g, attached to it, of another
// Route, in the same transaction; the walk read g with one statement and shared the membership lock of g's Route up
// front, before it saved any change, so that no dispatch takes a membership lock below one the walk holds.
func TestWalkSharesTheAttachedUpFront(t *testing.T) {
	w := newWindowUpdates(t)
	w.people()
	w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
	m, g := w.firing, w.elsewhere
	w.attach(t, g, m)
	w.keep.decide = func(x *Group) Decision { return Decision{KeptBack: x.RouteID == 2, Windows: []int64{71}} }
	w.row(KindMaintenanceWindowKeepBack, 71, "")
	w.round(t, w.worker)
	if !g.KeptBack {
		t.Fatal("g not kept back with m")
	}
	w.keep.decide = func(x *Group) Decision {
		if x.Urgent {
			return Decision{UrgentPass: true}
		}
		return Decision{KeptBack: true, Windows: []int64{71}}
	}
	locks, single, reads := len(w.db.reach.locks), w.db.calls["ListAttachedGroups"], w.db.calls["ListAttachedGroupsOf"]
	var atSave []int64
	w.db.before["SaveGroup"] = func() { atSave = slices.Clone(w.db.reach.locks[locks:]) }
	w.clock.Advance(time.Minute)
	w.request("critical")
	w.round(t, w.worker)
	if got := w.maintenanceEntries(g); g.KeptBack || m.KeptBack || got[len(got)-1] != endedBy(false, "71", CauseUrgent) {
		t.Errorf("released with m: kept back %v, %v", g.KeptBack, got)
	}
	if !slices.Contains(atSave, 3) || w.db.calls["ListAttachedGroupsOf"]-reads != 1 ||
		w.db.calls["ListAttachedGroups"] != single {
		t.Errorf("route locks before the first save %v; read the attached ones %d and %d times", atSave,
			w.db.calls["ListAttachedGroupsOf"]-reads, w.db.calls["ListAttachedGroups"]-single)
	}
}

// TestAttachedReleaseNamesTeam: both entries name the Team outside the window that joined the main Alert Group.
func TestAttachedReleaseNamesTeam(t *testing.T) {
	h := newHarness(t)
	h.people()
	h.withTeams()
	keep := &fakeKeep{decide: keptBy(71)}
	h.svc.SetKeepBack(keep)
	a := h.teamAlert("x", "", byLabel(payments))
	h.changes(t, ingest.ChangeFired, a)
	m, g := h.groupOf(t, a), h.firingOn(t, 3, "elsewhere")
	h.attach(t, g, m)
	keep.decide = func(*Group) Decision { return Decision{UncoveredTeams: []int64{search}} }
	h.changes(t, ingest.ChangeFired, h.teamAlert("x", "", byLabel(search)))
	for _, group := range []*dbgen.LockGroupsRow{m, g} {
		e := h.last(t, group)
		if group.KeptBack || e.Event.String != string(EventMaintenanceEnded) ||
			e.Cause.String != string(CauseTeamJoined) || e.TeamID != i8(search) {
			t.Errorf("#%d: %v", group.Number, h.maintenanceEntries(group))
		}
	}
}

// TestAttachedInTheSameWalk: changing the main Alert Group releases the attached one before the walk reaches
// it. Its own change must keep the release, including the event sequence it advanced.
func TestAttachedInTheSameWalk(t *testing.T) {
	for _, walk := range []string{"minimum severity", "move"} {
		t.Run(walk, func(t *testing.T) {
			w := newWindowUpdates(t)
			w.people()
			m, g := w.firing, w.firingOn(t, 2, "later")
			w.keptBack(m, 71)
			w.attach(t, g, m)
			if !g.KeptBack {
				t.Fatal("the attached alert group is not kept back")
			}
			before := g.EventSeq
			if walk == "move" {
				by := Requester{Actor: audit.System, Transport: audit.TransportSystem}
				if _, err := w.svc.MoveOpenAlertGroups(t.Context(), by, "RTDBAAAAAAAAAA"); err != nil {
					t.Fatal(err)
				}
			} else {
				w.keep.decide = func(x *Group) Decision { return Decision{UrgentPass: x.Urgent} }
				w.request("critical")
				w.round(t, w.worker)
			}
			if g.KeptBack || m.KeptBack || len(w.db.maint().kept[g.ID]) != 0 || g.EventSeq != before+2 {
				t.Errorf("kept back %v and %v, windows %v, sequence %d after %d: %v", m.KeptBack, g.KeptBack,
					w.db.maint().kept[g.ID], g.EventSeq, before, w.events(g))
			}
		})
	}
}

// TestAttachedKeepBackFailures: a read of the windows or of the attached Alert Groups that fails fails the change that
// needed it, so that it runs again.
func TestAttachedKeepBackFailures(t *testing.T) {
	for _, c := range []struct {
		name, fail string
		mainKept   bool
		act        func(t *testing.T, h *harness, g, m *dbgen.LockGroupsRow) error
	}{
		{"the windows of a kept-back main alert group", "ListKeptBackWindows", true,
			func(t *testing.T, h *harness, g, m *dbgen.LockGroupsRow) error {
				_, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID)
				return err
			}},
		{"the windows of a release by an attach", "ListKeptBackWindows", false,
			func(t *testing.T, h *harness, g, m *dbgen.LockGroupsRow) error {
				g.KeptBack, h.db.maint().kept[g.ID] = true, []int64{75}
				_, err := h.svc.Attach(t.Context(), bobAttacher, g.PublicID, m.PublicID)
				return err
			}},
		{"the decision of a detach", "", true, func(t *testing.T, h *harness, g, m *dbgen.LockGroupsRow) error {
			h.attach(t, g, m)
			h.svc.SetKeepBack(&fakeKeep{err: errBoom})
			_, err := h.svc.Detach(t.Context(), bobAttacher, g.PublicID)
			return err
		}},
		{"the attached alert groups of a release", "ListAttachedGroups", true,
			func(t *testing.T, h *harness, g, m *dbgen.LockGroupsRow) error {
				h.attach(t, g, m)
				h.svc.SetKeepBack(&fakeKeep{decide: func(*Group) Decision { return Decision{UrgentPass: true} }})
				h.db.fail["ListAttachedGroups"] = errBoom
				_, err := h.apply(ingest.ChangeFired, h.alert(2, "critical", map[string]string{"alertname": "A",
					"cluster": "m", "n": "2"}))
				return err
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.people()
			keep := &fakeKeep{}
			if c.mainKept {
				keep.decide = keptBy(71)
			}
			h.svc.SetKeepBack(keep)
			m := h.firing(t, "m")
			keep.decide = nil
			g := h.firingOn(t, 3, "g")
			if c.fail == "ListKeptBackWindows" {
				h.db.fail[c.fail] = errBoom
			}
			if err := c.act(t, h, g, m); !errors.Is(err, errBoom) {
				t.Errorf("err = %v", err)
			}
		})
	}
	// The batch fails on a read of the attached Alert Groups of its main ones, and on the lock of them.
	for _, fail := range []string{"ListAttachedGroupsOf", "LockGroups"} {
		t.Run("the batch: "+fail, func(t *testing.T) {
			w := newWindowUpdates(t)
			w.people()
			w.window(71, WindowOfRoute, 2, "RTDBAAAAAAAAAA")
			w.attach(t, w.elsewhere, w.firing)
			w.keep.decide = func(x *Group) Decision { return Decision{KeptBack: x.RouteID == 2, Windows: []int64{71}} }
			w.row(KindMaintenanceWindowKeepBack, 71, "")
			if fail == "LockGroups" {
				// The lock after the read of the attached Alert Groups fails.
				w.db.before["ListAttachedGroupsOf"] = func() { w.db.fail["LockGroups"] = errBoom }
			} else {
				w.db.fail[fail] = errBoom
			}
			w.log.Reset()
			w.round(t, w.worker)
			if !strings.Contains(w.log.String(), `"event":"open_group_update_failed"`) || len(w.db.updates) != 1 {
				t.Errorf("log %s, rows %d", w.log, len(w.db.updates))
			}
		})
	}
}
