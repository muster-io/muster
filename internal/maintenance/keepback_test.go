// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package maintenance

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/maintenance/dbgen"
)

// CountKeptBack counts, in the fake, keptBack Alert Groups per window, each Alert Group once (keptBackOf).
func (f *fakeStore) CountKeptBack(_ context.Context, p dbgen.CountKeptBackParams) (int64, error) {
	if err := f.fail["CountKeptBack"]; err != nil {
		return 0, err
	}
	seen := map[int64]bool{}
	for _, id := range p.Ids {
		for _, g := range keptBackOf[id] {
			seen[g] = true
		}
	}
	return int64(len(seen)), nil
}

// keptBackOf are the Alert Groups each window of the fake keeps back, by window id.
var keptBackOf = map[int64][]int64{}

// The ids of the objects of the rules' tests.
const (
	routeA, routeB             = 1, 2
	integrationX, integrationY = 11, 12
	teamP, teamQ               = 21, 22
)

func win(id int64, object string, objectID int64, urgent bool) keepWindow {
	return keepWindow{ID: id, Object: object, ObjectID: objectID, UrgentPasses: urgent}
}

// TestKeepBackRules is C-34.FR-6, FR-7, FR-9 and C-34.AC-7, AC-8, AC-12 over the pure rules, table-driven: a window of
// the Route keeps an Alert Group back; the windows of the Integrations of its Alerts only while every one of them is
// in a window; the windows of its Teams only while every one of its Teams is, never one without a Team, and the Team
// that owns its Route counts only through its Alerts; an Urgent Alert Group passes only when every window that would
// keep it back lets Urgent ones through; the windows that keep it back are those of every rule that holds, in id order.
func TestKeepBackRules(t *testing.T) {
	route := func(ints, teams []int64, urgent bool) facts {
		return facts{Route: routeA, Integrations: ints, Teams: teams, Urgent: urgent}
	}
	for _, c := range []struct {
		name       string
		f          facts
		ws         []keepWindow
		kept       []int64
		urgentPass bool
		uncovered  []int64
	}{
		{"a window of its Route", route([]int64{integrationX}, nil, false),
			[]keepWindow{win(1, ObjectRoute, routeA, false)}, []int64{1}, false, nil},
		{"a window of another Route", route([]int64{integrationX}, nil, false),
			[]keepWindow{win(1, ObjectRoute, routeB, false)}, nil, false, nil},
		{"every Integration of its Alerts in a window", route([]int64{integrationX}, nil, false),
			[]keepWindow{win(2, ObjectIntegration, integrationX, false)}, []int64{2}, false, nil},
		{"an Integration outside a window", route([]int64{integrationX, integrationY}, nil, false),
			[]keepWindow{win(2, ObjectIntegration, integrationX, false)}, nil, false, nil},
		{"both Integrations in windows", route([]int64{integrationX, integrationY}, nil, false),
			[]keepWindow{win(3, ObjectIntegration, integrationY, false), win(2, ObjectIntegration, integrationX, false)},
			[]int64{2, 3}, false, nil},
		{"no Integration", route(nil, nil, false), []keepWindow{win(2, ObjectIntegration, integrationX, false)}, nil,
			false, nil},
		{"payments alone", route([]int64{integrationX}, []int64{teamP}, false),
			[]keepWindow{win(4, ObjectTeam, teamP, false)}, []int64{4}, false, nil},
		{"payments and analytics, analytics outside a window",
			route([]int64{integrationX}, []int64{teamP, teamQ}, false),
			[]keepWindow{win(4, ObjectTeam, teamP, false)}, nil, false, []int64{teamQ}},
		{"both Teams in windows", route([]int64{integrationX}, []int64{teamP, teamQ}, false),
			[]keepWindow{win(4, ObjectTeam, teamP, false), win(5, ObjectTeam, teamQ, false)}, []int64{4, 5}, false,
			nil},
		{"no Team, a window of the Team that owns its Route", route([]int64{integrationX}, nil, false),
			[]keepWindow{win(4, ObjectTeam, teamP, false)}, nil, false, nil},
		{"overlapping rules", route([]int64{integrationX}, []int64{teamP}, false),
			[]keepWindow{win(1, ObjectRoute, routeA, false), win(2, ObjectIntegration, integrationX, false),
				win(4, ObjectTeam, teamP, false), win(6, ObjectRoute, routeA, true)}, []int64{1, 2, 4, 6}, false, nil},
		{"Urgent through the one window, which lets it through", route([]int64{integrationX}, nil, true),
			[]keepWindow{win(1, ObjectRoute, routeA, true)}, nil, true, nil},
		{"Urgent under two windows, one of which keeps it back", route([]int64{integrationX}, nil, true),
			[]keepWindow{win(1, ObjectRoute, routeA, true), win(6, ObjectRoute, routeA, false)}, []int64{1, 6}, false,
			nil},
		{"not Urgent under a window that lets Urgent through", route([]int64{integrationX}, nil, false),
			[]keepWindow{win(1, ObjectRoute, routeA, true)}, []int64{1}, false, nil},
		{"Urgent, a window that lets it through and one of no rule that holds",
			route([]int64{integrationX, integrationY}, nil, true),
			[]keepWindow{win(1, ObjectRoute, routeA, true), win(2, ObjectIntegration, integrationX, false)}, nil, true,
			nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := decide(c.f, c.ws)
			if d.KeptBack != (c.kept != nil) || !slices.Equal(d.Windows, c.kept) || d.UrgentPass != c.urgentPass ||
				!slices.Equal(d.UncoveredTeams, c.uncovered) {
				t.Errorf("decision %+v, want kept back by %v, urgent pass %v, uncovered %v", d, c.kept, c.urgentPass,
					c.uncovered)
			}
		})
	}
}

// TestDecideUnderLock: once the windows that would keep an Alert Group back are locked, the rules apply again to every
// window read, each locked one as the lock found it and without those no longer active. Here the window of its Route,
// the only one that kept it back, was released meanwhile: it is not kept back, and of its Teams only analytics, in no
// window, is uncovered, as payments' window still covers payments; a locked window that now lets Urgent Alert Groups
// through counts as it is now.
func TestDecideUnderLock(t *testing.T) {
	now := t0.Add(time.Minute)
	f := facts{Route: routeA, Integrations: []int64{integrationX}, Teams: []int64{teamP, teamQ}}
	ws := []keepWindow{win(1, ObjectRoute, routeA, false), win(4, ObjectTeam, teamP, false)}
	if d := decide(f, ws); !d.KeptBack || !slices.Equal(d.Windows, []int64{1}) {
		t.Fatalf("before the lock: %+v", d)
	}
	row := func(id int64, released bool, urgent bool) dbgen.ShareWindowsRow {
		r := dbgen.ShareWindowsRow{ID: id, ObjectType: ObjectRoute, ObjectID: routeA, UrgentPasses: urgent,
			StartsAt: t0, EndsAt: t0.Add(time.Hour)}
		r.ReleasedAt.Time, r.ReleasedAt.Valid = now, released
		return r
	}
	d := decide(f, underLock(ws, []int64{1}, []dbgen.ShareWindowsRow{row(1, true, false)}, now))
	if d.KeptBack || d.UrgentPass || !slices.Equal(d.UncoveredTeams, []int64{teamQ}) {
		t.Errorf("released meanwhile: %+v, want not kept back with analytics alone uncovered", d)
	}
	f.Urgent = true
	if d := decide(f, underLock(ws, []int64{1}, []dbgen.ShareWindowsRow{row(1, false, true)}, now)); d.KeptBack ||
		!d.UrgentPass {
		t.Errorf("let through meanwhile: %+v", d)
	}
}

// TestObjectKeptBackCount is C-34.FR-21: the maintenance of an object counts the Alert Groups its active windows keep
// back, each once however many of them keep it back; a window's own read counts its own.
func TestObjectKeptBackCount(t *testing.T) {
	s, store, _ := newService(t)
	a, err := s.Create(t.Context(), byAdmin, input(ObjectRoute, routeDatabases, t0, t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Create(t.Context(), byAdmin, input(ObjectRoute, routeDatabases, t0, t0.Add(2*time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	keptBackOf = map[int64][]int64{a.ID: {100, 101}, b.ID: {101, 102}}
	t.Cleanup(func() { keptBackOf = map[int64][]int64{} })
	m, err := s.Active(t.Context(), ObjectRoute, routeDatabases)
	if err != nil || len(m.Windows) != 2 || m.KeptBackCount != 3 {
		t.Errorf("maintenance %d windows, %d kept back, %v", len(m.Windows), m.KeptBackCount, err)
	}
	if m, err := s.Active(t.Context(), ObjectTeam, teamPayments); err != nil || m.KeptBackCount != 0 {
		t.Errorf("an object without a window: %+v, %v", m, err)
	}
	store.fail["CountKeptBack"] = errBoom
	if _, err := s.Active(t.Context(), ObjectRoute, routeDatabases); !errors.Is(err, errBoom) {
		t.Errorf("a failed count = %v", err)
	}
}

// keepBackIsTheInterface: the Service is what groups decides through (ADR-0016).
var _ groups.KeepBack = (*Service)(nil)
