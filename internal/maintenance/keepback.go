// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package maintenance

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/maintenance/dbgen"
)

// Which Alert Groups a window keeps back (C-34.FR-6 to FR-9): an Alert Group is kept back while at least one rule
// holds for it and the Urgent pass does not let it through. The rules are pure functions over the Alert Group's Route,
// the Integrations of its Alerts — the Integration an Internal alert names by its integration label in place of the
// built-in one (C-34.FR-22) — its Teams and the windows active at the business clock (decide); Decide reads them in the
// caller's transaction. groups declares the interface (groups.KeepBack) and internal/runtime wires this Service into it,
// so that groups imports no maintenance (ADR-0016).

// keepWindow is an active window as the rules read it: its id, its object and whether it lets Urgent Alert Groups
// through (maintenance.urgent_passes).
type keepWindow struct {
	ID           int64
	Object       string
	ObjectID     int64
	UrgentPasses bool
}

// facts are what the rules read of an Alert Group: its Route, the Integrations of its Alerts and its Teams, by id, and
// whether it is Urgent.
type facts struct {
	Route        int64
	Integrations []int64
	Teams        []int64
	Urgent       bool
}

// decide applies the rules to an Alert Group of facts f under the active windows ws (C-34.FR-6 to FR-9):
//   - a window of its Route keeps it back;
//   - the windows of the Integrations of its Alerts keep it back only while every one of those Integrations is in a
//     window, so that the maintenance of one Alertmanager never hides what another reports;
//   - the windows of its Teams keep it back only while every one of its Teams is in a window; an Alert Group without a
//     Team is never kept back by a Team's window, and the Team that owns its Route counts only when its Alerts belong
//     to it, since the Teams of an Alert Group are those of its Alerts;
//   - an Urgent Alert Group passes when every window of the rules that hold lets Urgent Alert Groups through.
//
// The windows that keep it back are those of every rule that holds, in id order.
func decide(f facts, ws []keepWindow) groups.Decision {
	of := func(object string, id int64) []int64 {
		var out []int64
		for _, w := range ws {
			if w.Object == object && w.ObjectID == id {
				out = append(out, w.ID)
			}
		}
		return out
	}
	var keeping []int64
	keeping = append(keeping, of(ObjectRoute, f.Route)...)
	keeping = append(keeping, every(f.Integrations, func(id int64) []int64 { return of(ObjectIntegration, id) })...)
	var uncovered []int64
	for _, t := range f.Teams {
		if len(of(ObjectTeam, t)) == 0 {
			uncovered = append(uncovered, t)
		}
	}
	keeping = append(keeping, every(f.Teams, func(id int64) []int64 { return of(ObjectTeam, id) })...)
	slices.Sort(keeping)
	keeping = slices.Compact(keeping)
	out := groups.Decision{UncoveredTeams: uncovered}
	if len(keeping) == 0 {
		return out
	}
	if f.Urgent && !slices.ContainsFunc(ws, func(w keepWindow) bool {
		return slices.Contains(keeping, w.ID) && !w.UrgentPasses
	}) {
		out.UrgentPass = true
		return out
	}
	out.KeptBack, out.Windows = true, keeping
	return out
}

// every is the windows of the objects ids when each of them has one, none when any has none or there is no object.
func every(ids []int64, windows func(int64) []int64) []int64 {
	var out []int64
	for _, id := range ids {
		ws := windows(id)
		if len(ws) == 0 {
			return nil
		}
		out = append(out, ws...)
	}
	return out
}

// Decide decides whether the Maintenance windows keep the Alert Group g back at the business clock, in the caller's
// transaction tx (groups.KeepBack). Before any other query it asks whether any window of the Organization is active,
// with one EXISTS on maintenance_windows_ends_at_idx, and with none it answers "not kept back" at once (C-34.FR-10).
// Otherwise it reads the Integrations of g's Internal alerts and its Teams, and the active windows of its Route,
// Integrations and Teams; the windows that would keep it back are then read again FOR SHARE, after their objects FOR
// KEY SHARE (share), and one whose release was queued meanwhile (released_at) keeps nothing back. The rules then apply
// again to every window read, those locked as they are under the lock and without those no longer active.
func (s *Service) Decide(ctx context.Context, tx groups.DBTX, g *groups.Group) (groups.Decision, error) {
	q := dbgen.New(tx)
	now := s.now()
	active, err := q.AnyActiveWindow(ctx, dbgen.AnyActiveWindowParams{OrgID: s.orgID, Now: now})
	if err != nil {
		return groups.Decision{}, fmt.Errorf("ask whether a maintenance window is active: %w", err)
	}
	if !active {
		return groups.Decision{}, nil
	}
	f, err := s.factsOf(ctx, q, g)
	if err != nil {
		return groups.Decision{}, err
	}
	rows, err := q.ListCoveringWindows(ctx, dbgen.ListCoveringWindowsParams{OrgID: s.orgID, Now: now, RouteID: f.Route,
		IntegrationIds: f.Integrations, TeamIds: f.Teams})
	if err != nil {
		return groups.Decision{}, fmt.Errorf("read the maintenance windows of alert group #%d: %w", g.Number, err)
	}
	ws := make([]keepWindow, len(rows))
	for i, r := range rows {
		ws[i] = keepWindow{ID: r.ID, Object: r.ObjectType, ObjectID: r.ObjectID, UrgentPasses: r.UrgentPasses}
	}
	d := decide(f, ws)
	if !d.KeptBack {
		return d, nil
	}
	locked, err := s.share(ctx, q, ws, d.Windows)
	if err != nil {
		return groups.Decision{}, err
	}
	return decide(f, underLock(ws, d.Windows, locked, now)), nil
}

// underLock is the windows ws as the rules read them once the windows ids are locked: each of ids as locked holds it
// now, or is left out when it is no longer active at now; the other windows of ws, which keep nothing back, as read.
// The windows that cover a Team without keeping the Alert Group back so still count, and UncoveredTeams names only
// the Teams that no active window covers.
func underLock(ws []keepWindow, ids []int64, locked []dbgen.ShareWindowsRow, now time.Time) []keepWindow {
	out := make([]keepWindow, 0, len(ws))
	for _, w := range ws {
		if !slices.Contains(ids, w.ID) {
			out = append(out, w)
		}
	}
	for _, r := range locked {
		if r.ReleasedAt.Valid || r.ClosedAt.Valid || now.Before(r.StartsAt) || !now.Before(r.EndsAt) {
			continue
		}
		out = append(out, keepWindow{ID: r.ID, Object: r.ObjectType, ObjectID: r.ObjectID,
			UrgentPasses: r.UrgentPasses})
	}
	return out
}

// factsOf reads what the rules need of g in the transaction of q: its Route and Urgency as the change left them, the
// Integrations of its Alerts — those of its Internal alerts by their integration label — and its Teams.
func (s *Service) factsOf(ctx context.Context, q *dbgen.Queries, g *groups.Group) (facts, error) {
	f := facts{Route: g.RouteID, Urgent: g.Urgent, Integrations: slices.Clone(g.IntegrationIDs)}
	if f.Integrations == nil {
		f.Integrations = []int64{}
	}
	builtin, err := q.ListBuiltinIntegrations(ctx, dbgen.ListBuiltinIntegrationsParams{OrgID: s.orgID,
		Ids: f.Integrations})
	if err != nil {
		return facts{}, fmt.Errorf("read the integrations of alert group #%d: %w", g.Number, err)
	}
	for _, b := range builtin {
		named, err := q.ListInternalAlertIntegrations(ctx, dbgen.ListInternalAlertIntegrationsParams{OrgID: s.orgID,
			AlertGroupID: g.ID, BuiltinID: b})
		if err != nil {
			return facts{}, fmt.Errorf("read the integrations of the internal alerts of alert group #%d: %w", g.Number,
				err)
		}
		f.Integrations = slices.DeleteFunc(f.Integrations, func(id int64) bool { return id == b })
		f.Integrations = append(f.Integrations, named...)
	}
	slices.Sort(f.Integrations)
	f.Integrations = slices.Compact(f.Integrations)
	if f.Teams, err = q.ListAlertGroupTeams(ctx, dbgen.ListAlertGroupTeamsParams{OrgID: s.orgID,
		AlertGroupID: g.ID}); err != nil {
		return facts{}, fmt.Errorf("read the teams of alert group #%d: %w", g.Number, err)
	}
	if f.Teams == nil {
		f.Teams = []int64{}
	}
	return f, nil
}

// share locks the windows ids of ws FOR SHARE and returns them as they are under the lock, after the objects they
// cover FOR KEY SHARE: the Integrations, then the Routes, then the Teams, each in id order (lock order: object, then
// window). The deletion of an object locks it and then its windows FOR UPDATE (CloseOnDelete), and never waits for a
// decision in a cycle: an Integration's deletion locks it FOR UPDATE, which waits for the FOR KEY SHARE here, so the
// two serialize at the Integration. A Route's and a Team's deletion lock their row FOR NO KEY UPDATE, which the FOR
// KEY SHARE lets through; the order holds by what the change of an Alert Group takes around the decision: grouping
// holds the Route's row FOR SHARE before it, a Route with open Alert Groups is not deleted, and a Team's deletion
// closes the Team's windows before it takes the Team's membership lock, which the re-render takes shared after the
// decision.
func (s *Service) share(ctx context.Context, q *dbgen.Queries, ws []keepWindow, ids []int64) (
	[]dbgen.ShareWindowsRow, error) {
	objects := map[string][]int64{}
	for _, w := range ws {
		if slices.Contains(ids, w.ID) && !slices.Contains(objects[w.Object], w.ObjectID) {
			objects[w.Object] = append(objects[w.Object], w.ObjectID)
		}
	}
	for _, o := range []struct {
		kind  string
		share func(context.Context, []int64) ([]int64, error)
	}{
		{ObjectIntegration, func(ctx context.Context, ids []int64) ([]int64, error) {
			return q.ShareIntegrations(ctx, dbgen.ShareIntegrationsParams{OrgID: s.orgID, Ids: ids})
		}},
		{ObjectRoute, func(ctx context.Context, ids []int64) ([]int64, error) {
			return q.ShareRoutes(ctx, dbgen.ShareRoutesParams{OrgID: s.orgID, Ids: ids})
		}},
		{ObjectTeam, func(ctx context.Context, ids []int64) ([]int64, error) {
			return q.ShareTeams(ctx, dbgen.ShareTeamsParams{OrgID: s.orgID, Ids: ids})
		}},
	} {
		if len(objects[o.kind]) == 0 {
			continue
		}
		if _, err := o.share(ctx, slices.Sorted(slices.Values(objects[o.kind]))); err != nil {
			return nil, fmt.Errorf("lock the %ss of the maintenance windows: %w", o.kind, err)
		}
	}
	rows, err := q.ShareWindows(ctx, dbgen.ShareWindowsParams{OrgID: s.orgID, Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("lock the maintenance windows: %w", err)
	}
	return rows, nil
}
