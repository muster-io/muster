// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/metrics"
)

// fakeMaintenance is alert_group_maintenance_windows of the fake database: the windows that keep each Alert Group
// back, by id, with the state of each window as ListKeptBackWindows reads it, active by default, and the names of the
// windows.
type fakeMaintenance struct {
	kept   map[int64][]int64
	states map[int64]dbgen.ListKeptBackWindowsRow
	refs   map[int64]dbgen.ListWindowRefsRow
}

func (f *fakeDB) maint() *fakeMaintenance {
	if f.maintenance.kept == nil {
		f.maintenance = fakeMaintenance{kept: map[int64][]int64{}, states: map[int64]dbgen.ListKeptBackWindowsRow{},
			refs: map[int64]dbgen.ListWindowRefsRow{}}
	}
	return &f.maintenance
}

func (f *fakeDB) DeleteGroupMaintenanceWindows(_ context.Context, arg dbgen.DeleteGroupMaintenanceWindowsParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DeleteGroupMaintenanceWindows"); err != nil {
		return err
	}
	m := f.maint()
	m.kept[arg.AlertGroupID] = slices.DeleteFunc(m.kept[arg.AlertGroupID], func(id int64) bool {
		return !slices.Contains(arg.Keep, id)
	})
	return nil
}

func (f *fakeDB) AddGroupMaintenanceWindows(_ context.Context, arg dbgen.AddGroupMaintenanceWindowsParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("AddGroupMaintenanceWindows"); err != nil {
		return err
	}
	m := f.maint()
	for _, id := range arg.WindowIds {
		if !slices.Contains(m.kept[arg.AlertGroupID], id) {
			m.kept[arg.AlertGroupID] = append(m.kept[arg.AlertGroupID], id)
		}
	}
	slices.Sort(m.kept[arg.AlertGroupID])
	return nil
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
	if gb.KeptBack || !slices.Equal(h.events(gb), []string{"created"}) || keptBackCount() != before {
		t.Errorf("not kept back: %v %v", gb.KeptBack, h.events(gb))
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

// TestMoveAndKeepBack is C-34.FR-6, FR-8 and C-34.AC-15: moving the open Alert Groups of a Route to the Default route
// releases one that a window of the Route kept back, with the cause moved, unless a window of the Default route keeps
// it back, whose windows it then takes without an entry; one not kept back that a window of the Default route covers
// becomes kept back with maintenance_started and is counted.
func TestMoveAndKeepBack(t *testing.T) {
	by := Requester{Actor: audit.User(1, "SRAAAAAAAAAAAA"), Transport: audit.TransportUI}
	for _, c := range []struct {
		name   string
		before func(*Group) Decision
		after  func(*Group) Decision
		want   []string
		kept   []int64
	}{
		{"released", keptBy(71), nil, []string{"maintenance_started", "maintenance_ended/moved"}, nil},
		{"kept back by the Default route's window", keptBy(71), keptBy(81), []string{"maintenance_started"},
			[]int64{81}},
		{"kept back by the move", nil, keptBy(81), []string{"maintenance_started"}, []int64{81}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			keep := &fakeKeep{decide: c.before}
			h.svc.SetKeepBack(keep)
			a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
			h.changes(t, ingest.ChangeFired, a)
			g := h.groupOf(t, a)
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
			counted := metrics.MaintenanceKeptBack.With("RTDEFAAAAAAAAA").Get() - before
			if (counted == 1) != (c.before == nil) {
				t.Errorf("counted %d on the Default route", counted)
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
