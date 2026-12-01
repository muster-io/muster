// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/metrics"
)

// Kept back (C-34.FR-6 to FR-10, FR-13): while Maintenance windows keep an Alert Group back it is ingested, grouped
// and changes status as usual; what is held is delivery's and the chains' (S-192, S-193). Whether windows keep it back is
// decided by KeepBack, which internal/maintenance implements and internal/runtime wires, since groups imports no
// maintenance (ADR-0016). Only its creation, a move to another Route and the start of a window that covers it make an
// Alert Group kept back; an Alert or a Team that joins it and a rise to Urgent only release it (C-34.FR-8). The
// dispatcher asks KeepBack after each transition that can change the answer: becoming kept back is recorded as
// maintenance_started in the change that caused it, so that its rendering is already kept back, and the release as
// maintenance_ended, a system transition of its own right after it, with Muster as the actor.

// MaintenanceCause is why an Alert Group stopped being kept back, the cause of its maintenance_ended (C-34.FR-13):
// MaintenanceEndedCause of the API. The causes of a window's own moments are recorded by the batches of its work rows;
// a release at an Alert Group's own moment names one of them when a window that kept it back is no longer active.
type MaintenanceCause string

// The causes of maintenance_ended, in the order a release names the first that applies.
const (
	CauseWindowEnded       MaintenanceCause = "window_ended"
	CauseWindowClosed      MaintenanceCause = "window_closed"
	CauseWindowChanged     MaintenanceCause = "window_changed"
	CauseWindowDeleted     MaintenanceCause = "window_deleted"
	CauseUrgent            MaintenanceCause = "urgent"
	CauseTeamJoined        MaintenanceCause = "team_joined"
	CauseIntegrationJoined MaintenanceCause = "integration_joined"
	CauseMoved             MaintenanceCause = "moved"
)

// Decision is what KeepBack decides for an Alert Group at the business clock: whether the rules of C-34.FR-6 to FR-9
// keep it back and by which windows, by id in ascending order — the active windows of every rule that holds: of its
// Route; of each Integration of its Alerts, when every one is in a window; of each of its Teams, when every one is.
// UrgentPass is set when the rules hold but the Alert Group is Urgent and every one of those windows lets Urgent Alert
// Groups through; UncoveredTeams are its Teams in no active window, by id.
type Decision struct {
	KeptBack       bool
	Windows        []int64
	UrgentPass     bool
	UncoveredTeams []int64
}

// KeepBack decides whether Maintenance windows keep the Alert Group g back, in the caller's transaction tx, where g is
// locked and carries the change being made: its Route, the Integrations of its Alerts, its Severity level. With no
// window active in the Organization it answers at once, with one index probe; when windows keep g back it reads them
// under their row lock, the object of each first, and counts a window whose release was queued as no longer active.
type KeepBack interface {
	Decide(ctx context.Context, tx DBTX, g *Group) (Decision, error)
}

// SetKeepBack fills the decision of the dispatcher, before anything changes an Alert Group; nil keeps none back.
func (s *Service) SetKeepBack(k KeepBack) {
	s.d.keepBack = k
}

// maintenanceQueries are the queries of the state "kept back".
type maintenanceQueries interface {
	DeleteGroupMaintenanceWindows(ctx context.Context, arg dbgen.DeleteGroupMaintenanceWindowsParams) error
	AddGroupMaintenanceWindows(ctx context.Context, arg dbgen.AddGroupMaintenanceWindowsParams) error
	ListKeptBackWindows(ctx context.Context, arg dbgen.ListKeptBackWindowsParams) ([]dbgen.ListKeptBackWindowsRow, error)
	ListGroupsMaintenanceWindows(ctx context.Context, arg dbgen.ListGroupsMaintenanceWindowsParams) (
		[]dbgen.ListGroupsMaintenanceWindowsRow, error)
	ListWindowRefs(ctx context.Context, arg dbgen.ListWindowRefsParams) ([]dbgen.ListWindowRefsRow, error)
}

// keepBackState is what of an Alert Group the decision reads, as it was before a transition.
type keepBackState struct {
	route  int64
	urgent bool
}

func keepBackStateOf(g *Group) keepBackState {
	return keepBackState{route: g.RouteID, urgent: g.Urgent}
}

// alertsJoined is whether the change brought Alerts into the Alert Group: added, a Replacement or a Reopen. Any of
// them may come from an Integration outside every window, or be an Internal alert about one, whose Integration is the
// built-in one whatever Integration its integration label names (C-34.FR-22), so the Integrations of the Alert Group
// alone cannot tell.
func alertsJoined(entries []entry) bool {
	return slices.ContainsFunc(entries, func(e entry) bool {
		return e.Event == EventAlertsAdded || e.Event == EventAlertReplaced || e.Event == EventReopened
	})
}

// errKeptBack and errNotKeptBack are the preconditions of the two transitions: an Alert Group already as decided is
// skipped.
var (
	errKeptBack    = errors.New("the alert group is already kept back")
	errNotKeptBack = errors.New("the alert group is not kept back")
)

// maintenanceStarted is the system transition by which Maintenance windows start to keep an Alert Group back
// (C-34.FR-8, FR-13): it records the windows and the Quiet maintenance_started naming the first of them.
type maintenanceStarted struct {
	orgID   int64
	windows []int64
}

func (*maintenanceStarted) precondition(g *Group) error {
	if g.KeptBack {
		return errKeptBack
	}
	return nil
}

func (t *maintenanceStarted) apply(ctx context.Context, q Queries, g *Group, c *change) error {
	if err := setWindows(ctx, q, t.orgID, g, t.windows); err != nil {
		return err
	}
	g.KeptBack = true
	c.add(entry{Event: EventMaintenanceStarted, System: SystemMaintenanceStarted, Window: firstWindow(t.windows)})
	return nil
}

// maintenanceEnded is the system transition by which Maintenance windows stop keeping an Alert Group back
// (C-34.FR-8, FR-13): it forgets the windows and records maintenance_ended with its cause, the window it names and,
// for team_joined, the Team; the row of its status decides whether it is Loud.
type maintenanceEnded struct {
	orgID  int64
	cause  MaintenanceCause
	window *int64
	team   *int64
}

func (*maintenanceEnded) precondition(g *Group) error {
	if !g.KeptBack {
		return errNotKeptBack
	}
	return nil
}

func (t *maintenanceEnded) apply(ctx context.Context, q Queries, g *Group, c *change) error {
	if err := setWindows(ctx, q, t.orgID, g, nil); err != nil {
		return err
	}
	g.KeptBack = false
	c.add(entry{Event: EventMaintenanceEnded, Variant: endedVariant(g.Status), System: SystemMaintenanceEnded,
		Cause: t.cause, Window: t.window, TeamID: t.team})
	return nil
}

// setWindows makes windows, by id, the windows that keep g back.
func setWindows(ctx context.Context, q Queries, orgID int64, g *Group, windows []int64) error {
	keep := windows
	if keep == nil {
		keep = []int64{}
	}
	if err := q.DeleteGroupMaintenanceWindows(ctx, dbgen.DeleteGroupMaintenanceWindowsParams{OrgID: orgID,
		AlertGroupID: g.ID, Keep: keep}); err != nil {
		return fmt.Errorf("forget the maintenance windows of alert group #%d: %w", g.Number, err)
	}
	if len(windows) == 0 {
		return nil
	}
	if err := q.AddGroupMaintenanceWindows(ctx, dbgen.AddGroupMaintenanceWindowsParams{OrgID: orgID,
		AlertGroupID: g.ID, WindowIds: windows}); err != nil {
		return fmt.Errorf("record the maintenance windows of alert group #%d: %w", g.Number, err)
	}
	return nil
}

// firstWindow is the first of the windows, which an entry names; nil for none.
func firstWindow(windows []int64) *int64 {
	if len(windows) == 0 {
		return nil
	}
	return &windows[0]
}

// keepBackAfter decides, after the transition that made the change c of g, whether Maintenance windows keep g back,
// when the change can alter it (C-34.FR-8): a creation (from is empty) and a move to another Route may make it kept
// back, which records maintenance_started in c; for an Alert Group kept back, any Alert that joined, a Team that
// joined or a rise to Urgent may release it, and so may a move, which it returns as the transition to run once the
// change is recorded. One still kept back takes the windows that keep it back now, without an entry. kept is what the
// decision reads as it was before the transition; after collects what runs once the transaction committed.
func (d *dispatcher) keepBackAfter(ctx context.Context, q Queries, g *Group, from Status, kept keepBackState,
	c *change, after *committed) (transition, error) {
	if d.keepBack == nil {
		return nil, nil
	}
	created, moved := from == "", g.RouteID != kept.route
	rose := g.Urgent && !kept.urgent
	teamJoined := slices.ContainsFunc(c.entries, func(e entry) bool { return e.Event == EventTeamJoined })
	joined := alertsJoined(c.entries)
	if !created && !moved && (!g.KeptBack || (!rose && !teamJoined && !joined)) {
		return nil, nil
	}
	dec, err := d.keepBack.Decide(ctx, q.DB(), g)
	if err != nil {
		return nil, fmt.Errorf("decide whether maintenance windows keep alert group #%d back: %w", g.Number, err)
	}
	switch {
	case dec.KeptBack && !g.KeptBack:
		if err := (&maintenanceStarted{orgID: d.orgID, windows: dec.Windows}).apply(ctx, q, g, c); err != nil {
			return nil, err
		}
		return nil, d.countKeptBack(ctx, q, g, after)
	case dec.KeptBack:
		return nil, setWindows(ctx, q, d.orgID, g, dec.Windows)
	case g.KeptBack:
		return d.release(ctx, q, g, dec, ownMoment{rose: rose, moved: moved, joined: joined, entries: c.entries},
			after)
	}
	return nil, nil
}

// ownMoment is what an Alert Group's own moment changed, which the cause of its release reads.
type ownMoment struct {
	rose, moved, joined bool
	entries             []entry
}

// release is the maintenance_ended of g, which the decision dec no longer keeps back, with the first cause that
// applies (C-34.FR-13): a window that kept it back and no longer keeps anything back at the business clock — ended,
// closed early, or closed with its deleted object — then a rise to Urgent that every window lets through, a Team that
// joined, Alerts that joined, which may be of an Integration outside every window or about one, and a move. The entry
// names that window, or else the first that kept it back, and for team_joined the first Team that joined outside every
// window. A release that none of them explains breaks an invariant of the decision; it is recorded with the cause
// urgent all the same and logged once the transaction committed (after).
func (d *dispatcher) release(ctx context.Context, q Queries, g *Group, dec Decision, why ownMoment,
	after *committed) (transition, error) {
	rows, err := q.ListKeptBackWindows(ctx, dbgen.ListKeptBackWindowsParams{OrgID: d.orgID, AlertGroupID: g.ID})
	if err != nil {
		return nil, fmt.Errorf("read the maintenance windows of alert group #%d: %w", g.Number, err)
	}
	t := &maintenanceEnded{orgID: d.orgID}
	if len(rows) > 0 {
		t.window = &rows[0].ID
	}
	now := d.clock.Now().UTC()
	for _, r := range rows {
		if cause, gone := windowCause(r, now); gone {
			t.cause, t.window = cause, &r.ID
			return t, nil
		}
	}
	switch {
	case dec.UrgentPass && why.rose:
		t.cause = CauseUrgent
	case slices.ContainsFunc(why.entries, func(e entry) bool { return e.Event == EventTeamJoined }):
		t.cause, t.team = CauseTeamJoined, joinedTeam(why.entries, dec.UncoveredTeams)
	case why.joined:
		t.cause = CauseIntegrationJoined
	case why.moved:
		t.cause = CauseMoved
	default:
		// Invariant: never reached. keepBackAfter decides at an Alert Group's own moment only after a creation, a move,
		// a rise to Urgent, or an Alert or a Team that joined, and each but the rise has its cause above. With every
		// window that kept it back still active, a rise changes nothing the rules read but the urgency: they hold as
		// before, so it stays kept back or passes as Urgent. Failing here would fail every retry of the Snapshot behind
		// the change the same way and stop its Integration's Snapshots, so the release is recorded and logged instead.
		// Its cause is urgent: the rise is the only change left that can lead here, and it is a cause whose mark
		// names no window's end (C-34.FR-18), while every window is still active; every cause behaves the same
		// otherwise (C-34.FR-13).
		t.cause = CauseUrgent
		group, windows := g.PublicID, len(rows)
		after.add(func(ctx context.Context) {
			d.log.Log(ctx, logging.MaintenanceReleaseUnexplained, logging.F("group", group),
				logging.F("windows", windows), logging.F("cause", string(CauseUrgent)))
		})
	}
	return t, nil
}

// windowCause is the cause of a window that no longer keeps anything back at now and true, or false while it is
// active: closed with its deleted object, closed early, ended, or released.
func windowCause(r dbgen.ListKeptBackWindowsRow, now time.Time) (MaintenanceCause, bool) {
	switch {
	case r.ClosedAt.Valid && r.ObjectDeleted:
		return CauseWindowDeleted, true
	case r.ClosedAt.Valid:
		return CauseWindowClosed, true
	case !r.EndsAt.After(now), r.ReleasedAt.Valid:
		return CauseWindowEnded, true
	}
	return "", false
}

// joinedTeam is the first Team, in the order they joined, that joined outside every window, or else the first that
// joined.
func joinedTeam(entries []entry, uncovered []int64) *int64 {
	var first *int64
	for _, e := range entries {
		if e.Event != EventTeamJoined || e.TeamID == nil {
			continue
		}
		if slices.Contains(uncovered, *e.TeamID) {
			return e.TeamID
		}
		if first == nil {
			first = e.TeamID
		}
	}
	return first
}

// countKeptBack counts g in muster_maintenance_kept_back_total by its Route once the transaction committed.
func (d *dispatcher) countKeptBack(ctx context.Context, q Queries, g *Group, after *committed) error {
	route, err := d.routeIDs(ctx, q, g.RouteID)
	if err != nil {
		return err
	}
	after.add(func(context.Context) { metrics.MaintenanceKeptBack.With(route).Inc() })
	return nil
}

// causeOf is the cause of the maintenance_ended among the recorded events, empty without one.
func causeOf(recorded []Recorded) MaintenanceCause {
	for _, e := range recorded {
		if e.Event == EventMaintenanceEnded {
			return e.Cause
		}
	}
	return ""
}

// WindowRef is a Maintenance window as the reads of an Alert Group name it: its public_id, its object and its span.
type WindowRef struct {
	PublicID string
	Object   WindowObject
	Start    time.Time
	End      time.Time
	id       int64
}

// WindowObject is the Integration, Route or Team a window covers.
type WindowObject struct {
	Type     string
	PublicID string
	Name     string
}

// groupWindows reads the windows that keep the Alert Groups ids back, each Alert Group's in id order; only those of
// kept, the ids of the Alert Groups that are kept back, are read.
func (s *Service) groupWindows(ctx context.Context, kept []int64) (map[int64][]WindowRef, error) {
	out := map[int64][]WindowRef{}
	if len(kept) == 0 {
		return out, nil
	}
	rows, err := s.store.ListGroupsMaintenanceWindows(ctx, dbgen.ListGroupsMaintenanceWindowsParams{OrgID: s.orgID,
		AlertGroupIds: kept})
	if err != nil {
		return nil, fmt.Errorf("read the maintenance windows of the alert groups: %w", err)
	}
	for _, r := range rows {
		out[r.AlertGroupID] = append(out[r.AlertGroupID], WindowRef{PublicID: r.PublicID, id: r.ID,
			Object: WindowObject{Type: r.ObjectType, PublicID: r.ObjectPublicID, Name: r.ObjectName},
			Start:  r.StartsAt.UTC(), End: r.EndsAt.UTC()})
	}
	return out, nil
}

// entryWindows names the windows of the maintenance_started and maintenance_ended entries; a window deleted since is
// left unnamed.
func (s *Service) entryWindows(ctx context.Context, entries []TimelineEntry) error {
	var ids []int64
	for _, e := range entries {
		if e.windowID != 0 {
			ids = append(ids, e.windowID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	rows, err := s.store.ListWindowRefs(ctx, dbgen.ListWindowRefsParams{OrgID: s.orgID, Ids: slices.Compact(ids)})
	if err != nil {
		return fmt.Errorf("read the maintenance windows of the timeline: %w", err)
	}
	refs := make(map[int64]WindowRef, len(rows))
	for _, r := range rows {
		refs[r.ID] = WindowRef{PublicID: r.PublicID, id: r.ID,
			Object: WindowObject{Type: r.ObjectType, PublicID: r.ObjectPublicID, Name: r.ObjectName},
			Start:  r.StartsAt.UTC(), End: r.EndsAt.UTC()}
	}
	for i := range entries {
		if ref, ok := refs[entries[i].windowID]; ok {
			entries[i].Window = &ref
		}
	}
	return nil
}
