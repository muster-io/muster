// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/muster-io/muster/internal/db"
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

// The causes of maintenance_ended, in the order a release names the first that applies; then the causes of an Attach
// to a main Alert Group that no window keeps back and of a Detach that decides an Alert Group no longer kept back by
// its own windows (C-34.FR-13 as revised, C-37.FR-7, FR-8).
const (
	CauseWindowEnded       MaintenanceCause = "window_ended"
	CauseWindowClosed      MaintenanceCause = "window_closed"
	CauseWindowChanged     MaintenanceCause = "window_changed"
	CauseWindowDeleted     MaintenanceCause = "window_deleted"
	CauseUrgent            MaintenanceCause = "urgent"
	CauseTeamJoined        MaintenanceCause = "team_joined"
	CauseIntegrationJoined MaintenanceCause = "integration_joined"
	CauseMoved             MaintenanceCause = "moved"
	CauseAttached          MaintenanceCause = "attached"
	CauseDetached          MaintenanceCause = "detached"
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
	DeleteGroupMaintenanceWindows(ctx context.Context, arg dbgen.DeleteGroupMaintenanceWindowsParams) (int64, error)
	AddGroupMaintenanceWindows(ctx context.Context, arg dbgen.AddGroupMaintenanceWindowsParams) (int64, error)
	ListKeptBackWindows(ctx context.Context, arg dbgen.ListKeptBackWindowsParams) ([]dbgen.ListKeptBackWindowsRow, error)
	ListGroupsMaintenanceWindows(ctx context.Context, arg dbgen.ListGroupsMaintenanceWindowsParams) (
		[]dbgen.ListGroupsMaintenanceWindowsRow, error)
	ListWindowRefs(ctx context.Context, arg dbgen.ListWindowRefsParams) ([]dbgen.ListWindowRefsRow, error)
	ListCoveredRouteGroupsAfter(ctx context.Context, arg dbgen.ListCoveredRouteGroupsAfterParams) ([]int64, error)
	ListCoveredIntegrationGroupsAfter(ctx context.Context, arg dbgen.ListCoveredIntegrationGroupsAfterParams) ([]int64,
		error)
	ListCoveredTeamGroupsAfter(ctx context.Context, arg dbgen.ListCoveredTeamGroupsAfterParams) ([]int64, error)
	ListKeptBackGroupsAfter(ctx context.Context, arg dbgen.ListKeptBackGroupsAfterParams) ([]int64, error)
	WindowKeepsBack(ctx context.Context, arg dbgen.WindowKeepsBackParams) (bool, error)
	ListAttachedGroupsOf(ctx context.Context, arg dbgen.ListAttachedGroupsOfParams) (
		[]dbgen.ListAttachedGroupsOfRow, error)
}

// keepBackState is what of an Alert Group the decision reads, as it was before a transition, with whether windows kept
// it back, which its attached Alert Groups follow (followKeptBack).
type keepBackState struct {
	route    int64
	urgent   bool
	keptBack bool
}

func keepBackStateOf(g *Group) keepBackState {
	return keepBackState{route: g.RouteID, urgent: g.Urgent, keptBack: g.KeptBack}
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
// (C-34.FR-8, FR-13): it records the windows and the Quiet maintenance_started naming named, the window whose start
// keeps it back, or at its creation or move the first of the windows.
type maintenanceStarted struct {
	orgID   int64
	windows []int64
	named   *int64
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
	g.KeptBack, c.windows = true, t.windows
	c.add(entry{Event: EventMaintenanceStarted, System: SystemMaintenanceStarted, Window: t.named, BySystem: true})
	return nil
}

// maintenanceEnded is the system transition by which Maintenance windows stop keeping an Alert Group back
// (C-34.FR-8, FR-13): it forgets the windows and records maintenance_ended with its cause, the window it names and,
// for team_joined, the Team; the row of its status decides whether it is Loud. A window's end, early close or deletion
// gives the entry the end of that window, which the mark of a Root message first published then names (windowEnd,
// C-34.FR-18). The release is counted in
// muster_maintenance_released_total by the Route and its outcome once the transaction committed, through d and after,
// which a transition made outside a batch or an Alert Group's own moment leaves nil.
type maintenanceEnded struct {
	orgID  int64
	cause  MaintenanceCause
	window *int64
	team   *int64
	now    time.Time
	d      *dispatcher
	after  *committed
}

func (*maintenanceEnded) precondition(g *Group) error {
	if !g.KeptBack {
		return errNotKeptBack
	}
	return nil
}

func (t *maintenanceEnded) apply(ctx context.Context, q Queries, g *Group, c *change) error {
	end, err := t.windowEnd(ctx, q)
	if err != nil {
		return err
	}
	if err := setWindows(ctx, q, t.orgID, g, nil); err != nil {
		return err
	}
	g.KeptBack = false
	c.add(entry{Event: EventMaintenanceEnded, Variant: endedVariant(g.Status), System: SystemMaintenanceEnded,
		Cause: t.cause, Window: t.window, TeamID: t.team, WindowEnd: end})
	if t.d == nil {
		return nil
	}
	return t.d.countReleased(ctx, q, g, t.after)
}

// windowEnd is the end of the window whose end, early close or deletion released the Alert Group — its ends_at, which
// an early close and the deletion of its object set to the time of the close (C-34.FR-3), and which a batch that runs
// late still names — or nil when another cause released it, whose mark names no time (C-34.FR-18 as revised). A window
// no longer found ended at the release.
func (t *maintenanceEnded) windowEnd(ctx context.Context, q Queries) (*time.Time, error) {
	if !windowEnded(t.cause) || t.window == nil {
		return nil, nil
	}
	end := t.now.UTC()
	rows, err := q.ListWindowRefs(ctx, dbgen.ListWindowRefsParams{OrgID: t.orgID, Ids: []int64{*t.window}})
	if err != nil {
		return nil, fmt.Errorf("read the end of the maintenance window %d: %w", *t.window, err)
	}
	if len(rows) > 0 {
		end = rows[0].EndsAt.UTC()
	}
	return &end, nil
}

// windowEnded reports whether the cause of a maintenance_ended is a window's end, early close or deletion, whose mark
// and Thread reply say that a window ended (C-34.FR-18, FR-19 as revised); a change that lets Urgent Alert Groups
// through leaves its window running, and a rise to Urgent, a Team or an Integration that joined, a move, an Attach and
// a Detach end no window.
func windowEnded(cause MaintenanceCause) bool {
	switch cause {
	case CauseWindowEnded, CauseWindowClosed, CauseWindowDeleted:
		return true
	case CauseWindowChanged, CauseUrgent, CauseTeamJoined, CauseIntegrationJoined, CauseMoved, CauseAttached,
		CauseDetached:
	}
	return false
}

// Release is what the rendering of a maintenance_ended hands delivery (C-34.FR-17 to FR-19), whatever released the
// Alert Group — a window's moment in the batches of its work rows or the Alert Group's own moment — so that delivery
// decides the release from it alone: Cause, the cause of its maintenance_ended; End, the end of the window that
// released it, which the mark of a Root message first published at the release names, nil when no window's end
// released it and the mark names no time; Resolved, whether it resolved while kept back, which publishes nothing more
// (C-34.FR-17); Published, whether it was published before, which updates its Root messages with one Thread reply
// (C-34.FR-19) where an Alert Group never published has its first Publication with the mark (C-34.FR-18); and Loud,
// whether its maintenance_ended is Loud — firing and nobody owns it — as that Publication and that Thread reply are.
type Release struct {
	Cause     MaintenanceCause
	End       *time.Time
	Resolved  bool
	Published bool
	Loud      bool
}

// releaseOf is the Release of the change of g that recorded the lifecycle events recorded, nil when it recorded no
// maintenance_ended.
func releaseOf(g *Group, recorded []Recorded) *Release {
	for _, e := range recorded {
		if e.Event == EventMaintenanceEnded {
			return &Release{Cause: e.Cause, End: e.End, Resolved: g.Status == StatusResolved,
				Published: g.FirstPublishedAt != nil, Loud: e.Loudness == Loud}
		}
	}
	return nil
}

// releasedUnpublished reports whether the change of g that recorded the lifecycle events recorded released it open and
// never published: its first Publication follows and starts its ack timeout and its chains (MarkPublished), unless no
// Destination can publish it, when its chains start at the release (Rendering.Unreached, C-34.FR-18).
func releasedUnpublished(g *Group, recorded []Recorded) bool {
	r := releaseOf(g, recorded)
	return r != nil && !r.Resolved && !r.Published
}

// The outcomes of muster_maintenance_released_total (C-34.FR-22).
const (
	releasedPublished = "published"
	releasedUpdated   = "updated"
	releasedResolved  = "resolved"
)

// countReleased counts the release of g in muster_maintenance_released_total by its Route and its outcome once the
// transaction committed (after): resolved while kept back, published before the window, or published for the first time
// now.
func (d *dispatcher) countReleased(ctx context.Context, q Queries, g *Group, after *committed) error {
	if after == nil {
		return nil
	}
	route, err := d.routeIDs(ctx, q, g.RouteID)
	if err != nil {
		return err
	}
	outcome := releasedPublished
	switch {
	case g.Status == StatusResolved:
		outcome = releasedResolved
	case g.FirstPublishedAt != nil:
		outcome = releasedUpdated
	}
	after.add(func(context.Context) { metrics.MaintenanceReleased.With(route, outcome).Inc() })
	return nil
}

// setWindows makes windows, by id, the windows that keep g back.
func setWindows(ctx context.Context, q Queries, orgID int64, g *Group, windows []int64) error {
	_, err := changeWindows(ctx, q, orgID, g, windows)
	return err
}

// changeWindows is setWindows, reporting whether it changed the windows that keep g back.
func changeWindows(ctx context.Context, q Queries, orgID int64, g *Group, windows []int64) (bool, error) {
	keep := windows
	if keep == nil {
		keep = []int64{}
	}
	removed, err := q.DeleteGroupMaintenanceWindows(ctx, dbgen.DeleteGroupMaintenanceWindowsParams{OrgID: orgID,
		AlertGroupID: g.ID, Keep: keep})
	if err != nil {
		return false, fmt.Errorf("forget the maintenance windows of alert group #%d: %w", g.Number, err)
	}
	if len(windows) == 0 {
		return removed > 0, nil
	}
	added, err := q.AddGroupMaintenanceWindows(ctx, dbgen.AddGroupMaintenanceWindowsParams{OrgID: orgID,
		AlertGroupID: g.ID, WindowIds: windows})
	if err != nil {
		return false, fmt.Errorf("record the maintenance windows of alert group #%d: %w", g.Number, err)
	}
	return removed > 0 || added > 0, nil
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
// back, which records maintenance_started in c, and a creation kept back marks it created so (createdKeptBack), so
// that it counts toward no Storm even once released (C-34.FR-12); for an Alert Group kept back, any Alert that joined,
// a Team that joined or a rise to Urgent may release it, and so may a move, which it returns as the transition to run
// once the change is recorded. One still kept back takes the windows that keep it back now, without an entry. kept is
// what the decision reads as it was before the transition; after collects what runs once the transaction committed.
// An attached Alert Group is decided on its main Alert Group only (C-34.FR-8 as revised, journal D768): an Attach gives
// it the main Alert Group's keeping back (keepBackWithMain), a Detach decides it again by its own windows
// (keepBackDetached), and no other moment of its own decides it; its main Alert Group's changes reach it through
// followKeptBack.
func (d *dispatcher) keepBackAfter(ctx context.Context, q Queries, g *Group, from Status, kept keepBackState,
	c *change, after *committed) (transition, error) {
	switch {
	case d.keepBack == nil:
		return nil, nil
	case c.keepBackWith != nil:
		return d.keepBackWithMain(ctx, q, g, c.keepBackWith, c, after)
	case c.detached:
		return d.keepBackDetached(ctx, q, g, c, after)
	case g.AttachedToID != nil:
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
		if err := (&maintenanceStarted{orgID: d.orgID, windows: dec.Windows,
			named: firstWindow(dec.Windows)}).apply(ctx, q, g, c); err != nil {
			return nil, err
		}
		g.createdKeptBack = created
		return nil, d.countKeptBack(ctx, q, g, after)
	case dec.KeptBack:
		return nil, keepWindows(ctx, q, d.orgID, g, dec.Windows, c)
	case g.KeptBack:
		return d.release(ctx, q, g, dec, ownMoment{rose: rose, moved: moved, joined: joined, entries: c.entries},
			after)
	}
	return nil, nil
}

// keepWindows makes windows the windows that keep g back while it stays kept back, and records them in c when they
// changed, so that its attached Alert Groups take them (followKeptBack).
func keepWindows(ctx context.Context, q Queries, orgID int64, g *Group, windows []int64, c *change) error {
	changed, err := changeWindows(ctx, q, orgID, g, windows)
	if changed {
		c.windows, c.windowsChanged = windows, true
	}
	return err
}

// keepBackWithMain gives g, which the change c attaches to the main Alert Group m, m's keeping back (C-37.FR-7 and
// C-34.FR-8 as revised, journal D768): attached to a kept-back main Alert Group, it is kept back by m's windows,
// recording a Quiet maintenance_started naming m's first window in c — its chains stop as at an Attach (stopChains) —
// or, kept back already by its own, takes m's windows without an event; attached to one that no window keeps back, it
// is released, which it returns as the system transition maintenanceEnded with the cause attached, run once the
// Attach is recorded. Whatever windows cover its own Route, Integrations and Teams, it is not asked.
func (d *dispatcher) keepBackWithMain(ctx context.Context, q Queries, g, m *Group, c *change, after *committed) (
	transition, error) {
	if !m.KeptBack {
		if !g.KeptBack {
			return nil, nil
		}
		return d.releasedBy(ctx, q, g, CauseAttached, after)
	}
	windows, err := d.windowsOf(ctx, q, m)
	if err != nil {
		return nil, err
	}
	if g.KeptBack {
		return nil, setWindows(ctx, q, d.orgID, g, windows)
	}
	if err := (&maintenanceStarted{orgID: d.orgID, windows: windows,
		named: firstWindow(windows)}).apply(ctx, q, g, c); err != nil {
		return nil, err
	}
	return nil, d.countKeptBack(ctx, q, g, after)
}

// keepBackDetached decides again, after the Detach c of g, whether Maintenance windows keep it back, by its own Route,
// Integrations and Teams as at its creation (C-37.FR-8, C-34.FR-8 as revised, journal D770): kept back by a window
// that its main Alert Group did not keep it back by, it records maintenance_started in c; kept back still, it takes its
// own windows without an event; no longer kept back, it is released with the cause detached, which it returns as the
// system transition to run once the Detach is recorded — on an Alert Group no longer attached, so the release follows
// C-34.FR-13 as any other, and starts its chains over once (C-34.FR-19).
func (d *dispatcher) keepBackDetached(ctx context.Context, q Queries, g *Group, c *change, after *committed) (
	transition, error) {
	dec, err := d.keepBack.Decide(ctx, q.DB(), g)
	if err != nil {
		return nil, fmt.Errorf("decide whether maintenance windows keep alert group #%d back: %w", g.Number, err)
	}
	switch {
	case dec.KeptBack && !g.KeptBack:
		if err := (&maintenanceStarted{orgID: d.orgID, windows: dec.Windows,
			named: firstWindow(dec.Windows)}).apply(ctx, q, g, c); err != nil {
			return nil, err
		}
		return nil, d.countKeptBack(ctx, q, g, after)
	case dec.KeptBack:
		return nil, setWindows(ctx, q, d.orgID, g, dec.Windows)
	case g.KeptBack:
		return d.releasedBy(ctx, q, g, CauseDetached, after)
	}
	return nil, nil
}

// releasedBy is the release of g with the cause of an Attach or a Detach, naming the first window that kept it back.
func (d *dispatcher) releasedBy(ctx context.Context, q Queries, g *Group, cause MaintenanceCause, after *committed) (
	transition, error) {
	windows, err := d.windowsOf(ctx, q, g)
	if err != nil {
		return nil, err
	}
	return &maintenanceEnded{orgID: d.orgID, cause: cause, window: firstWindow(windows), now: d.clock.Now().UTC(),
		d: d, after: after}, nil
}

// windowsOf are the windows that keep g back, by id.
func (d *dispatcher) windowsOf(ctx context.Context, q Queries, g *Group) ([]int64, error) {
	rows, err := q.ListKeptBackWindows(ctx, dbgen.ListKeptBackWindowsParams{OrgID: d.orgID, AlertGroupID: g.ID})
	if err != nil {
		return nil, fmt.Errorf("read the maintenance windows of alert group #%d: %w", g.Number, err)
	}
	ids := make([]int64, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	return ids, nil
}

// attachedKey carries, in the transaction of a batch of a work row, its batchAttached (attachedOfBatch).
type attachedKey struct{}

// batchAttached is what a batch of a work row knows of the attached Alert Groups: those attached to each main Alert
// Group it may change, read once for the batch, by the main Alert Group's id, and how many of them following made kept
// back or released, which a batch of a window's moment adds to the Alert Groups it changed (affected_count).
type batchAttached struct {
	of       map[int64][]int64
	followed int
}

// batchOf is the batchAttached of the batch of ctx, nil outside one.
func batchOf(ctx context.Context) *batchAttached {
	b, _ := ctx.Value(attachedKey{}).(*batchAttached)
	return b
}

// attachedOf are the Alert Groups attached to m, by id: those the batch of ctx read for it, or else read now, under m's
// lock, which every Attach and Detach of one of them takes first (C-37.FR-3).
func (d *dispatcher) attachedOf(ctx context.Context, q Queries, m *Group) ([]int64, error) {
	if b := batchOf(ctx); b != nil {
		if ids, ok := b.of[m.ID]; ok {
			return ids, nil
		}
	}
	ids, err := q.ListAttachedGroups(ctx, dbgen.ListAttachedGroupsParams{OrgID: d.orgID, ID: m.ID})
	if err != nil {
		return nil, fmt.Errorf("list the alert groups attached to alert group #%d: %w", m.Number, err)
	}
	return ids, nil
}

// followKeptBack gives the Alert Groups attached to m the change c made to m's keeping back, in its transaction, each
// locked after m by id (C-34.FR-8, FR-13 as revised, C-37.FR-3, FR-7, journal D768): when m became kept back each
// records a Quiet maintenance_started naming m's window, kept back by m's windows; when m was released each records
// maintenance_ended with m's cause and window, Quiet as every event of an attached Alert Group, and starts none of its
// chains, since it is attached; when the windows that keep m back changed while it stays kept back, each takes them
// without an event and is rendered again (followWindows). This runs at S-191's moments — a move that keeps m back, a
// release of its own — and in the batches of a window's moments, which read the attached Alert Groups of their main
// ones at once (attachedOfBatch); m's creation, a change of an attached Alert Group and one that leaves m's keeping
// back as it was read nothing. from and kept are m's status and keeping back before the change, before whether it was
// attached. It returns how many attached Alert Groups it made kept back or released.
func (d *dispatcher) followKeptBack(ctx context.Context, q Queries, m *Group, from Status, kept keepBackState,
	before followState, c *change, after *committed) (int, error) {
	if from == "" || before.attachedTo != 0 || m.AttachedToID != nil ||
		(kept.keptBack == m.KeptBack && !c.windowsChanged) {
		return 0, nil
	}
	ids, err := d.attachedOf(ctx, q, m)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	if kept.keptBack && m.KeptBack {
		changed, err := d.followWindows(ctx, q, m, ids, c.windows)
		if err != nil {
			return 0, err
		}
		return 0, d.rerenderKept(ctx, q, changed, after)
	}
	locked, err := lock(ctx, q, d.orgID, ids)
	if err != nil {
		return 0, err
	}
	var named *int64
	var cause MaintenanceCause
	for _, e := range c.entries {
		if e.Event == EventMaintenanceStarted || e.Event == EventMaintenanceEnded {
			named, cause = e.Window, e.Cause
		}
	}
	n := 0
	for _, id := range slices.Sorted(slices.Values(ids)) {
		g := locked[id]
		switch {
		case g == nil || g.AttachedToID == nil || *g.AttachedToID != m.ID:
		case m.KeptBack && !g.KeptBack:
			t := &maintenanceStarted{orgID: d.orgID, windows: c.windows, named: named}
			if err := d.dispatch(ctx, q, g, System, t, after); err != nil {
				return n, err
			}
			if err := d.countKeptBack(ctx, q, g, after); err != nil {
				return n, err
			}
			n++
		case m.KeptBack:
			if err := setWindows(ctx, q, d.orgID, g, c.windows); err != nil {
				return n, err
			}
		case g.KeptBack:
			t := &maintenanceEnded{orgID: d.orgID, cause: cause, window: named, now: d.clock.Now().UTC(), d: d,
				after: after}
			if err := d.dispatch(ctx, q, g, System, t, after); err != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// followWindows makes windows the windows that keep back the Alert Groups ids attached to m, which m's keep it back by
// (C-37.FR-7), and returns them, locked after m, for the re-render of the time on their Root messages (rerenderKept).
// A window's end can change without its id changing. Also, attachedListed may already have set the new windows.
func (d *dispatcher) followWindows(ctx context.Context, q Queries, m *Group, ids, windows []int64) ([]*Group, error) {
	locked, err := lock(ctx, q, d.orgID, ids)
	if err != nil {
		return nil, err
	}
	var kept []*Group
	for _, id := range slices.Sorted(slices.Values(ids)) {
		g := locked[id]
		if g == nil || g.AttachedToID == nil || *g.AttachedToID != m.ID || !g.KeptBack {
			continue
		}
		if err := setWindows(ctx, q, d.orgID, g, windows); err != nil {
			return nil, err
		}
		kept = append(kept, g)
	}
	return kept, nil
}

// attachedOfBatch reads, in one statement, the Alert Groups attached to the main Alert Groups mains that a batch of a
// work row may change, locks them after them by id (C-37.FR-3) and returns them with ctx, which carries them for
// following (attachedOf) with the tally of what following changed (batchAttached), so that following them reads
// nothing per Alert Group and the batch can take their membership locks up front with the others.
func (s *Service) attachedOfBatch(ctx context.Context, q Queries, mains []*Group) (context.Context, []*Group, error) {
	of := make(map[int64][]int64, len(mains))
	ids := make([]int64, len(mains))
	for i, m := range mains {
		of[m.ID], ids[i] = nil, m.ID
	}
	ctx = context.WithValue(ctx, attachedKey{}, &batchAttached{of: of})
	if len(ids) == 0 {
		return ctx, nil, nil
	}
	rows, err := q.ListAttachedGroupsOf(ctx, dbgen.ListAttachedGroupsOfParams{OrgID: s.orgID, Ids: ids})
	if err != nil {
		return ctx, nil, fmt.Errorf("list the alert groups attached to the alert groups of the batch: %w", err)
	}
	if len(rows) == 0 {
		return ctx, nil, nil
	}
	attached := make([]int64, len(rows))
	for i, r := range rows {
		of[r.AttachedToID], attached[i] = append(of[r.AttachedToID], r.ID), r.ID
	}
	locked, err := lock(ctx, q, s.orgID, attached)
	if err != nil {
		return ctx, nil, err
	}
	out := make([]*Group, 0, len(locked))
	for _, id := range attached {
		if g := locked[id]; g != nil {
			out = append(out, g)
		}
	}
	return ctx, out, nil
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
	now := d.clock.Now().UTC()
	t := &maintenanceEnded{orgID: d.orgID, now: now, d: d, after: after}
	if len(rows) > 0 {
		t.window = &rows[0].ID
	}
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

// A window's moments (C-34.FR-8, FR-9, FR-11, FR-13, FR-16; schema.md §5): its start leaves a row
// maintenance_window_keep_back in open_group_updates, and its end, its early close, a change of an active window — of
// its end, or urgent_passes turned on — and the deletion of its object a row maintenance_window_release with that cause
// (internal/maintenance). The worker of every replica walks them as every kind (updates.go), 50 Alert Groups a batch by
// id, each batch in one transaction:
//
//   - the window, read through WindowEffects, which locks its object and then the window FOR SHARE, so that a close
//     waits for a running batch of the start, a batch after the close finds the window ended, and the deletion of the
//     object, which locks it before its windows, waits for the batch or the batch for it;
//   - the Alert Groups of the batch, locked in id order;
//   - KeepBack.Decide for each, which takes the objects of the windows that keep it back FOR KEY SHARE and then those
//     windows FOR SHARE, all before any membership lock, so that no deletion of a Team that holds its windows waits
//     for a membership lock this batch holds;
//   - the membership locks of the re-render, shared, up front, the Routes' then the Teams' in id order;
//   - the changes, as system transitions of the dispatcher with Muster as the actor;
//   - the Alert Groups that stay kept back while the windows that keep them back changed — a window that started or
//     stopped among them, or the end of one moved — rendered again without a lifecycle event, so that the time their
//     Root messages show while kept back follows (rerenderKept), with the live-update hint of each.
//
// An Alert Group already as decided is skipped, so a batch that runs twice records nothing more (ADR-0007).

// The objects of a Maintenance window, as MaintenanceWindow.ObjectType names them.
const (
	WindowOfIntegration = "integration"
	WindowOfRoute       = "route"
	WindowOfTeam        = "team"
)

// MaintenanceWindow is a Maintenance window as a batch of its work rows reads it under its lock: its id and public_id,
// its object by type, id and public_id, whether it keeps anything back at the business clock — started, neither ended
// nor closed, and its release not queued — whether its release was queued (released_at), whether it lets Urgent Alert
// Groups through, and when it last changed (updated_at).
type MaintenanceWindow struct {
	ID             int64
	PublicID       string
	ObjectType     string
	ObjectID       int64
	ObjectPublicID string
	Active         bool
	Released       bool
	UrgentPasses   bool
	ChangedAt      time.Time
}

// WindowEffects are what the batches of a window's work rows need of the window (C-34.FR-5, FR-16, FR-22), which
// internal/maintenance implements and internal/runtime wires, since groups imports no maintenance (ADR-0016).
type WindowEffects interface {
	// Window locks the window id in the batch's transaction tx, its object first and then the window FOR SHARE, and
	// reads it at the business clock; false when it no longer exists.
	Window(ctx context.Context, tx DBTX, id int64) (MaintenanceWindow, bool, error)
	// Started logs the start of the window w, once the last batch of its keep_back row committed, with the Alert Groups
	// its batches kept back.
	Started(ctx context.Context, w MaintenanceWindow, affected int64)
	// Ended logs the end of the window w by cause, once the last batch of its release row committed, with the Alert
	// Groups its batches stopped keeping back.
	Ended(ctx context.Context, w MaintenanceWindow, cause MaintenanceCause, affected int64)
}

// windowBatch runs, in the transaction of q, the next batch of at most limit Alert Groups of the claimed row of a
// window's moment, row, under the lease l: a keep_back row decides the open Alert Groups that the window's object
// covers (startWindow), a release row those that the window keeps back (releaseWindow). It then adds the Alert Groups
// it changed to the row's affected_count and moves the cursor and the lease on, or, with the last batch, deletes the
// row and logs the window's start or end once the transaction committed (after); a release row logs nothing for the
// cause window_changed. A keep_back row or a window_changed row whose window no longer keeps anything back — closed,
// ended or released — is done without a change: the release row of that end decides what the window kept back. The
// last batch of a release row of a released window walks again from the first Alert Group while one still lists the
// window, kept back by it by a creation or a move while the walk ran. A window_changed row covers the change of the
// window at its requested_at: one more change, which found the row waiting and inserted none (the window's updated_at
// differs), makes it walk again from the first Alert Group for that change, so that none keeps the end before it.
func (s *Service) windowBatch(ctx context.Context, q Queries, fx WindowEffects, l db.Lease,
	row dbgen.LockOpenGroupUpdateRow, limit int, after *committed) (batchOutcome, error) {
	var out batchOutcome
	if fx == nil || !row.MaintenanceWindowID.Valid {
		return out, fmt.Errorf("no handler for the kind %q", row.Kind)
	}
	// The registry of the batch's locks: the main Alert Group of an attached one that the batch locks is held with it,
	// and following changes the Groups the batch holds.
	ctx = withHeld(ctx, nil)
	w, found, err := fx.Window(ctx, q.DB(), row.MaintenanceWindowID.Int64)
	if err != nil {
		return out, err
	}
	keepBack := row.Kind == KindMaintenanceWindowKeepBack
	cause := MaintenanceCause(row.Cause.String)
	changed := !keepBack && cause == CauseWindowChanged
	from, covers := row.AfterAlertGroupID, row.RequestedAt
	lim := int32(limit) //nolint:gosec // G115: a batch is UpdateBatch or the small one of a test
	var ids []int64
	switch {
	case !found, !w.Active && (keepBack || changed):
	case keepBack:
		if ids, err = s.coveredGroups(ctx, q, w, from, lim); err != nil {
			return out, err
		}
		if out.changed, err = s.startWindow(ctx, q, w, ids, after); err != nil {
			return out, err
		}
	default:
		if changed && !w.ChangedAt.Equal(covers) {
			from, covers = 0, w.ChangedAt
		}
		if ids, err = q.ListKeptBackGroupsAfter(ctx, dbgen.ListKeptBackGroupsAfterParams{OrgID: s.orgID,
			MaintenanceWindowID: w.ID, AfterID: from, Lim: lim}); err != nil {
			return out, fmt.Errorf("list the alert groups that the maintenance window %s keeps back: %w", w.PublicID,
				err)
		}
		if out.changed, err = s.releaseWindow(ctx, q, w, cause, ids, after); err != nil {
			return out, err
		}
	}
	affected := row.AffectedCount + int32(out.changed) //nolint:gosec // G115: at most a batch
	advance := func(cursor int64) error {
		if err := q.AdvanceWindowUpdate(ctx, dbgen.AdvanceWindowUpdateParams{OrgID: s.orgID, ID: row.ID,
			AfterAlertGroupID: cursor, AffectedCount: affected, RequestedAt: covers,
			LeaseUntil: l.Clocks.Real.Now().UTC().Add(l.Duration)}); err != nil {
			return fmt.Errorf("record the progress of the maintenance window %s: %w", w.PublicID, err)
		}
		return nil
	}
	if len(ids) == limit {
		return out, advance(ids[len(ids)-1])
	}
	if found && !keepBack && !changed && w.Released {
		listed, err := q.WindowKeepsBack(ctx, dbgen.WindowKeepsBackParams{OrgID: s.orgID, MaintenanceWindowID: w.ID})
		if err != nil {
			return out, fmt.Errorf("ask whether the maintenance window %s still keeps an alert group back: %w",
				w.PublicID, err)
		}
		if listed {
			return out, advance(0)
		}
	}
	if err := q.DeleteOpenGroupUpdate(ctx, dbgen.DeleteOpenGroupUpdateParams{OrgID: s.orgID, ID: row.ID}); err != nil {
		return out, fmt.Errorf("delete the done open alert group update: %w", err)
	}
	out.done = true
	total := int64(affected)
	switch {
	case !found:
	case keepBack:
		after.add(func(ctx context.Context) { fx.Started(ctx, w, total) })
	case cause != CauseWindowChanged:
		after.add(func(ctx context.Context) { fx.Ended(ctx, w, cause, total) })
	}
	return out, nil
}

// coveredGroups lists, by id after the cursor afterID, at most lim open Alert Groups that the object of the window w
// covers: those of its Route; those with an Alert of its Integration, the Internal alerts that name it included; those
// with its Team among their Teams.
func (s *Service) coveredGroups(ctx context.Context, q Queries, w MaintenanceWindow, afterID int64, lim int32) (
	[]int64, error) {
	var (
		ids []int64
		err error
	)
	switch w.ObjectType {
	case WindowOfRoute:
		ids, err = q.ListCoveredRouteGroupsAfter(ctx, dbgen.ListCoveredRouteGroupsAfterParams{OrgID: s.orgID,
			RouteID: w.ObjectID, AfterID: afterID, Lim: lim})
	case WindowOfIntegration:
		ids, err = q.ListCoveredIntegrationGroupsAfter(ctx, dbgen.ListCoveredIntegrationGroupsAfterParams{
			OrgID: s.orgID, IntegrationID: w.ObjectID, IntegrationPublicID: w.ObjectPublicID, AfterID: afterID,
			Lim: lim})
	case WindowOfTeam:
		ids, err = q.ListCoveredTeamGroupsAfter(ctx, dbgen.ListCoveredTeamGroupsAfterParams{OrgID: s.orgID,
			TeamID: w.ObjectID, AfterID: afterID, Lim: lim})
	default:
		return nil, fmt.Errorf("the maintenance window %s covers an object of the unknown type %q", w.PublicID,
			w.ObjectType)
	}
	if err != nil {
		return nil, fmt.Errorf("list the open alert groups that the maintenance window %s covers: %w", w.PublicID, err)
	}
	return ids, nil
}

// decided is an Alert Group of a batch with what the windows decided for it.
type decided struct {
	g   *Group
	dec Decision
}

// decideAll locks the Alert Groups ids in id order and decides each that keep says to, in id order, before any change
// of the batch, so that every lock the decisions take precedes the membership locks of the changes.
func (s *Service) decideAll(ctx context.Context, q Queries, ids []int64, keep func(g *Group) bool) ([]decided,
	error) {
	locked, err := lock(ctx, q, s.orgID, ids)
	if err != nil {
		return nil, err
	}
	var out []decided
	for _, id := range ids {
		g := locked[id]
		if g == nil || !keep(g) {
			continue
		}
		d := decided{g: g}
		if s.d.keepBack != nil {
			if d.dec, err = s.d.keepBack.Decide(ctx, q.DB(), g); err != nil {
				return nil, fmt.Errorf("decide whether maintenance windows keep alert group #%d back: %w", g.Number,
					err)
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// startWindow decides at the start of the window w the open Alert Groups ids it covers (C-34.FR-8, FR-9, FR-13): one
// that the rules now keep back by w, among others, records the Quiet maintenance_started naming w, as a system
// transition, and is counted in muster_maintenance_kept_back_total by its Route once the transaction committed
// (after); one that other windows already keep back takes the windows that keep it back now, without an entry, and
// when they changed is rendered again with its live-update hint (rerenderKept). One that the rules would keep back only
// by other windows, those it passed while Urgent, say, since the rule of w does not hold for it, is left as it is:
// only the start of a window that covers it makes it kept back. An attached Alert Group is not decided: the start of a
// window on its own Route, Integrations or Teams keeps nothing back, and it follows its main Alert Group, which the
// batch reads with the Alert Groups attached to it (attachedOfBatch, followKeptBack, C-34.FR-8 as revised). It returns
// how many became kept back.
func (s *Service) startWindow(ctx context.Context, q Queries, w MaintenanceWindow, ids []int64, after *committed) (
	int, error) {
	all, err := s.decideAll(ctx, q, ids, func(g *Group) bool {
		return g.Status != StatusResolved && g.AttachedToID == nil
	})
	if err != nil {
		return 0, err
	}
	var (
		starts []decided
		open   []*Group
		kept   []decided
	)
	for _, d := range all {
		switch {
		case !d.dec.KeptBack:
		case d.g.KeptBack:
			moved, err := changeWindows(ctx, q, s.orgID, d.g, d.dec.Windows)
			if err != nil {
				return 0, err
			}
			if moved {
				kept = append(kept, d)
			}
		case slices.Contains(d.dec.Windows, w.ID):
			starts, open = append(starts, d), append(open, d.g)
		}
	}
	ctx, rerendered, err := s.followBatch(ctx, q, open, kept)
	if err != nil {
		return 0, err
	}
	for _, d := range starts {
		t := &maintenanceStarted{orgID: s.orgID, windows: d.dec.Windows, named: &w.ID}
		if err := s.d.dispatch(ctx, q, d.g, System, t, after); err != nil {
			return 0, err
		}
		if err := s.d.countKeptBack(ctx, q, d.g, after); err != nil {
			return 0, err
		}
	}
	return len(starts) + batchOf(ctx).followed, s.d.rerenderKept(ctx, q, rerendered, after)
}

// followBatch prepares the following of the main Alert Groups of a batch (C-37.FR-3, FR-7): those that the batch
// changes, changed, and those kept back whose windows or window ends changed, kept, whose attached Alert Groups take
// their windows now (followWindows). It reads and locks their attached Alert Groups once (attachedOfBatch), takes the
// membership locks of all of them, shared, up front, the Routes' then the Teams' in id order, and returns ctx for the
// changes, which carries the attached Alert Groups for following, with the Alert Groups to render again for their
// windows (rerenderKept): the kept ones and their attached ones.
func (s *Service) followBatch(ctx context.Context, q Queries, changed []*Group, kept []decided) (context.Context,
	[]*Group, error) {
	mains := slices.Clone(changed)
	rerendered := make([]*Group, 0, len(kept))
	for _, d := range kept {
		mains, rerendered = append(mains, d.g), append(rerendered, d.g)
	}
	ctx, attached, err := s.attachedOfBatch(ctx, q, mains)
	if err != nil {
		return ctx, nil, err
	}
	if len(attached) > 0 {
		for _, d := range kept {
			ids, err := s.d.attachedOf(ctx, q, d.g)
			if err != nil {
				return ctx, nil, err
			}
			if len(ids) == 0 {
				continue
			}
			moved, err := s.d.followWindows(ctx, q, d.g, ids, d.dec.Windows)
			if err != nil {
				return ctx, nil, err
			}
			rerendered = append(rerendered, moved...)
		}
	}
	return ctx, rerendered, s.shareMemberships(ctx, q, slices.Concat(mains, attached), nil)
}

// releaseWindow decides again, at the end, early close, change or deletion of the window w, the Alert Groups ids that
// it keeps back (C-34.FR-8, FR-9, FR-13, FR-16): one that other windows still keep back stays so with the windows left;
// the others record maintenance_ended with cause naming w, as a system transition, Loud when firing and nobody owns
// it. A change of w, which stays active, releases only an Urgent Alert Group that every window keeping it back lets
// through: one that the decision no longer keeps back for want of another window that stopped is left as it is, with
// its windows, for the release row of that window, so that its maintenance_ended names that window and its cause. One
// that stays kept back is rendered again with its live-update hint (rerenderKept) when its windows changed or the row
// is window_changed, whose change of w's end the time on its Root messages follows. A row of the window left on an
// Alert Group that is no longer kept back is removed, so that the walk ends. An attached Alert Group is not decided: it
// follows its main Alert Group, released with it in its transaction (followKeptBack), and one listed here takes its
// main Alert Group's windows now, so that it lists w only while its main Alert Group does and the walk ends; one whose
// main Alert Group no longer keeps it back is released with the batch. It returns how many stopped being kept back.
func (s *Service) releaseWindow(ctx context.Context, q Queries, w MaintenanceWindow, cause MaintenanceCause,
	ids []int64, after *committed) (int, error) {
	var stale, attached []*Group
	all, err := s.decideAll(ctx, q, ids, func(g *Group) bool {
		switch {
		case !g.KeptBack:
			stale = append(stale, g)
		case g.AttachedToID != nil:
			attached = append(attached, g)
		}
		return g.KeptBack && g.AttachedToID == nil
	})
	if err != nil {
		return 0, err
	}
	for _, g := range stale {
		if err := setWindows(ctx, q, s.orgID, g, nil); err != nil {
			return 0, err
		}
	}
	var releases []*Group
	var kept []decided
	for _, d := range all {
		if !d.dec.KeptBack {
			if cause == CauseWindowChanged && !d.dec.UrgentPass {
				continue
			}
			releases = append(releases, d.g)
			continue
		}
		moved, err := changeWindows(ctx, q, s.orgID, d.g, d.dec.Windows)
		if err != nil {
			return 0, err
		}
		if moved || cause == CauseWindowChanged {
			kept = append(kept, d)
		}
	}
	orphans, err := s.attachedListed(ctx, q, attached)
	if err != nil {
		return 0, err
	}
	ctx, rerendered, err := s.followBatch(ctx, q, slices.Concat(releases, orphans), kept)
	if err != nil {
		return 0, err
	}
	now := s.d.clock.Now().UTC()
	for _, g := range slices.Concat(releases, orphans) {
		t := &maintenanceEnded{orgID: s.orgID, cause: cause, window: &w.ID, now: now, d: s.d, after: after}
		if err := s.d.dispatch(ctx, q, g, System, t, after); err != nil {
			return 0, err
		}
	}
	return len(releases) + len(orphans) + batchOf(ctx).followed, s.d.rerenderKept(ctx, q, rerendered, after)
}

// attachedListed makes each kept-back attached Alert Group that the release of a window lists take the windows of its
// main Alert Group, which the batch's lock holds (C-37.FR-7): one whose main Alert Group still keeps it back lists the
// window only while its main Alert Group does, and is released with it. The windows of each main Alert Group are read
// once for the batch. It returns those whose main Alert Group no longer keeps them back, which the batch releases.
func (s *Service) attachedListed(ctx context.Context, q Queries, attached []*Group) ([]*Group, error) {
	var orphans []*Group
	windowsOf := map[int64][]int64{}
	for _, g := range attached {
		m := heldIn(ctx)[*g.AttachedToID]
		if m == nil || !m.KeptBack {
			orphans = append(orphans, g)
			continue
		}
		windows, ok := windowsOf[m.ID]
		if !ok {
			var err error
			if windows, err = s.d.windowsOf(ctx, q, m); err != nil {
				return nil, err
			}
			windowsOf[m.ID] = windows
		}
		if err := setWindows(ctx, q, s.orgID, g, windows); err != nil {
			return nil, err
		}
	}
	return orphans, nil
}

// rerenderKept runs the re-render step, without a lifecycle event and as a change of configuration, on the Alert
// Groups kept, locked by the batch with their membership locks taken, which windows still keep back while the windows
// that keep them back or the end of one changed (C-34.FR-11): delivery edits, Quietly, each Root message whose Desired
// state the change changed — the time of the mark "In a Maintenance window until {time}" — and publishes nothing, as
// for any change of a kept-back Alert Group, and leaves the others, whose hashes are unchanged. Nothing of the Alert
// Groups changes, so nothing is saved and nothing is recorded in their Timelines but a Route template that failed for a
// Root message it changed (recordFallbacks); each gets its live-update hint, whose page names its windows and their
// ends. The attached Alert Groups that take their main Alert Group's windows are rendered so too (followWindows).
func (d *dispatcher) rerenderKept(ctx context.Context, q Queries, kept []*Group, after *committed) error {
	now := d.clock.Now().UTC()
	for _, g := range kept {
		if d.rerender != nil {
			failures, changed, err := d.render(ctx, q, g, System, nil, rendering{configuration: true}, after)
			if err != nil {
				return fmt.Errorf("re-render alert group #%d: %w", g.Number, err)
			}
			if changed {
				if err := d.recordFallbacks(ctx, q, g, failures, now); err != nil {
					return err
				}
			}
		}
		if err := d.hint(ctx, q, g, g.Status); err != nil {
			return err
		}
	}
	return nil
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
