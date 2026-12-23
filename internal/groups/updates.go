// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/organization"
)

// The open Alert Group updates (C-26.FR-9, schema.md §5): a change of configuration that must reach the open Alert
// Groups of its scope after the save is one open_group_updates row, inserted in the transaction of the change. The
// worker of every replica claims a row with a lease on the real clock and walks the open Alert Groups of its scope by
// id, a batch at a time, each batch in a transaction of its own that checks the lease, changes the Alert Groups through
// the dispatcher as system transitions, and records how far it got; the transaction of the last batch deletes the
// row. A lost lease leaves the row to any replica, which goes on after the last batch that committed, and an Alert
// Group the change already reached is left as it is, so a row that runs twice changes nothing the second time
// (ADR-0007). The worker is not a Leader task.

// The kinds of open_group_updates rows: a changed Minimum severity or "Labels in the message" of a Route (C-29.FR-2),
// which routing writes, a changed button set of a Destination or of the Organization (C-28.FR-9), which destinations
// and organization write, the evaluation of the Teams of the open Alert Groups after a save of a Team or of the Team
// label (C-25.FR-13), which teams and organization write, and a changed Severity label, Team label, Instance labels,
// time zone, start of the working day or first day of the week of the Organization, or a renamed Team, whose values the
// Root messages show (C-29.FR-1 to FR-3), which organization and teams write, and the changed Destination entries of a
// Team, its deletion included (C-26.FR-6, C-25.FR-10), which teams writes; a changed language, Snooze durations or
// root_message or line template of a Route, which its Root messages show (C-12.FR-2, FR-3, C-10.FR-6), which routing
// writes, and a created, changed or deleted Link rule or Lookup table, from which the links of every Root message are
// computed (C-12.FR-9), which links writes; a changed display name or Account links of a User, and a renamed Service
// account, whom the footer of a Root message names (C-12.FR-12), which users, accountlinks and tokens write; the
// changed Connection of a Destination, whose identity space decides the footer of its Root messages (C-12.FR-12),
// which destinations writes; the start of a Maintenance window, and its end, early close, change that can only
// release and the deletion of its object (C-34.FR-16), which maintenance writes; and OpenGroupUpdatesChannel, the
// LISTEN/NOTIFY channel that wakes the workers of every replica when a row is inserted.
const (
	KindRouteMinimumSeverity        = "route_minimum_severity"
	KindRouteMessageLabels          = "route_message_labels"
	KindDestinationButtons          = "destination_buttons"
	KindOrganizationButtons         = "organization_buttons"
	KindTeamEvaluation              = "team_evaluation"
	KindOrganizationMessageSettings = "organization_message_settings"
	KindTeamName                    = "team_name"
	KindTeamDestinations            = "team_destinations"
	KindRouteMessageSettings        = "route_message_settings"
	KindOrganizationLinks           = "organization_links"
	KindUserName                    = "user_name"
	KindAccountLinks                = "account_links"
	KindServiceAccountName          = "service_account_name"
	KindDestinationConnection       = "destination_connection"
	KindMaintenanceWindowKeepBack   = "maintenance_window_keep_back"
	KindMaintenanceWindowRelease    = "maintenance_window_release"
	OpenGroupUpdatesChannel         = "muster_open_group_updates"
)

// updateKinds are the kinds of open_group_updates rows this version handles: a replica claims only these, so that a row
// of a kind a later version adds waits for a replica that knows it. The rows of a Maintenance window's moments,
// windowKinds, are claimed only by a worker that has the window's effects (UpdateWorker.Windows).
var (
	updateKinds = []string{KindRouteMinimumSeverity, KindRouteMessageLabels, KindDestinationButtons,
		KindOrganizationButtons, KindTeamEvaluation, KindOrganizationMessageSettings, KindTeamName,
		KindTeamDestinations, KindRouteMessageSettings, KindOrganizationLinks, KindUserName, KindAccountLinks,
		KindServiceAccountName, KindDestinationConnection}
	windowKinds = []string{KindMaintenanceWindowKeepBack, KindMaintenanceWindowRelease}
)

// The defaults of the worker: the lease of a claimed row, renewed with each batch, the open Alert Groups one batch
// takes, the longest wait between rounds, which bounds what a missed notification costs, the shortest one, and the
// first wait after a failed round.
const (
	UpdateLease          = time.Minute
	UpdateBatch          = 50
	UpdateMaxWait        = 30 * time.Second
	updateMinWait        = 100 * time.Millisecond
	updateFailureBackoff = time.Second
)

// updateQueries are the queries of the open Alert Group updates.
type updateQueries interface {
	ClaimOpenGroupUpdate(ctx context.Context, arg dbgen.ClaimOpenGroupUpdateParams) (
		[]dbgen.ClaimOpenGroupUpdateRow, error)
	LockOpenGroupUpdate(ctx context.Context, arg dbgen.LockOpenGroupUpdateParams) (dbgen.LockOpenGroupUpdateRow, error)
	AdvanceOpenGroupUpdate(ctx context.Context, arg dbgen.AdvanceOpenGroupUpdateParams) error
	AdvanceWindowUpdate(ctx context.Context, arg dbgen.AdvanceWindowUpdateParams) error
	DeleteOpenGroupUpdate(ctx context.Context, arg dbgen.DeleteOpenGroupUpdateParams) error
	NextOpenGroupUpdate(ctx context.Context, arg dbgen.NextOpenGroupUpdateParams) (time.Time, error)
	ListOpenGroupsOfRouteAfter(ctx context.Context, arg dbgen.ListOpenGroupsOfRouteAfterParams) ([]int64, error)
	ListOpenGroupsOfDestinationAfter(ctx context.Context, arg dbgen.ListOpenGroupsOfDestinationAfterParams) ([]int64,
		error)
	ListOpenGroupsFollowingOrganizationAfter(ctx context.Context,
		arg dbgen.ListOpenGroupsFollowingOrganizationAfterParams) ([]int64, error)
	ListFiringLevels(ctx context.Context, arg dbgen.ListFiringLevelsParams) ([]dbgen.ListFiringLevelsRow, error)
	ListEvaluatedGroupsAfter(ctx context.Context, arg dbgen.ListEvaluatedGroupsAfterParams) ([]int64, error)
	ListOpenGroupsOfTeamAfter(ctx context.Context, arg dbgen.ListOpenGroupsOfTeamAfterParams) ([]int64, error)
	ListOpenGroupsAfter(ctx context.Context, arg dbgen.ListOpenGroupsAfterParams) ([]int64, error)
	ListOpenGroupsOfUserAfter(ctx context.Context, arg dbgen.ListOpenGroupsOfUserAfterParams) ([]int64, error)
	ListOpenGroupsOfServiceAccountAfter(ctx context.Context, arg dbgen.ListOpenGroupsOfServiceAccountAfterParams) (
		[]int64, error)
	LockTeamEvaluation(ctx context.Context, arg dbgen.LockTeamEvaluationParams) error
	GetTeamsStamp(ctx context.Context, orgID int64) (dbgen.GetTeamsStampRow, error)
	AddAlertTeams(ctx context.Context, arg dbgen.AddAlertTeamsParams) error
}

// update is a claimed open_group_updates row: its kind and the Route, the Destination, the Team, the User, the Service
// account or the Maintenance window its kind names, with their public_ids for the log lines.
type update struct {
	presentationWork  bool
	id                int64
	kind              string
	routeID           int64
	routePID          string
	destinationPID    string
	teamPID           string
	userPID           string
	serviceAccountPID string
	windowPID         string
}

// minimumSeverityChanged is the system transition of an open Alert Group whose Route's Minimum severity changed
// (C-26.FR-9, C-09.FR-9): its level is computed again from its firing Alerts, at alerts. A rise records the Quiet
// severity_raised or, when it reaches critical, the Quiet urgency_raised that removes nothing — a change of
// configuration never removes an acknowledgement or a Snooze — both with ReasonMinimumSeverity; a fall writes the level
// silently, as a falling Severity level does. An Alert Group already at that level is left as it is; changed says
// whether it was not.
type minimumSeverityChanged struct {
	route   *routeInfo
	alerts  organization.SeverityLevel
	changed bool
}

// errNotOpen is an Alert Group resolved since the batch listed it.
var errNotOpen = errors.New("the alert group is no longer open")

func (*minimumSeverityChanged) precondition(g *Group) error {
	if g.Status == StatusResolved {
		return errNotOpen
	}
	return nil
}

func (t *minimumSeverityChanged) apply(_ context.Context, _ Queries, g *Group, c *change) error {
	level := t.route.raise(t.alerts)
	if level == g.Severity && g.Urgent == urgentOf(level) {
		return nil
	}
	before := g.Severity
	g.Severity, g.Urgent, t.changed = level, urgentOf(level), true
	if !minimumRise(c, g, before) {
		c.written = true
	}
	return nil
}

// minimumRise records a rise of g from the level before to its level now that the Route's Minimum severity made rather
// than an Alert (C-26.FR-9, C-09.FR-9): the Quiet urgency_raised that removes nothing when it reaches critical, else the
// Quiet severity_raised, both with ReasonMinimumSeverity. A level that did not rise records nothing, as a falling
// Severity level does; it reports whether it recorded.
func minimumRise(c *change, g *Group, before organization.SeverityLevel) bool {
	switch {
	case rank(g.Severity) <= rank(before):
		return false
	case urgentOf(g.Severity) && !urgentOf(before):
		c.add(entry{Event: EventUrgencyRaised, Variant: VariantRemovesNone, From: g.Status, To: g.Status,
			Reason: ReasonMinimumSeverity})
	default:
		c.add(entry{Event: EventSeverityRaised, Reason: ReasonMinimumSeverity})
	}
	return true
}

// applyMinimumSeverity applies the Minimum severity of the Route routeID, as it is now, to its open Alert Groups ids,
// locked in id order, in the transaction of q, and returns how many it changed; after collects what runs once the
// transaction committed.
func (s *Service) applyMinimumSeverity(ctx context.Context, q Queries, routeID int64, ids []int64,
	after *committed) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	r, err := q.GetRoutePolicy(ctx, dbgen.GetRoutePolicyParams{OrgID: s.orgID, ID: routeID})
	if err != nil {
		return 0, fmt.Errorf("read route %d: %w", routeID, err)
	}
	route := policyOf(r)
	locked, err := lock(ctx, q, s.orgID, ids)
	if err != nil {
		return 0, err
	}
	// A rise joins Destinations under the membership locks of the Route and the Alert Group's Teams: taken up front,
	// in id order, with those of the Alert Groups attached to a kept-back one, which its release by the rise changes
	// with it (shareWithAttached), so that no dispatch takes a Route's or a Team's lock below one the batch holds.
	open := make([]*Group, 0, len(locked))
	for _, id := range ids {
		if g := locked[id]; g != nil && g.RouteID == routeID && g.Status != StatusResolved {
			open = append(open, g)
		}
	}
	if ctx, err = s.shareWithAttached(ctx, q, open, nil); err != nil {
		return 0, err
	}
	levels, err := firingLevels(ctx, q, s.orgID, ids)
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, id := range ids {
		g := locked[id]
		if g == nil || g.RouteID != routeID {
			continue
		}
		t := &minimumSeverityChanged{route: route, alerts: levels[id]}
		if err := s.d.dispatch(ctx, q, g, System, t, after); errors.Is(err, errNotOpen) {
			continue
		} else if err != nil {
			return 0, err
		}
		if t.changed {
			changed++
		}
	}
	return changed, nil
}

// rerender runs the re-render step of the dispatcher, without a lifecycle event, on the open Alert Groups ids, locked
// in id order in the transaction of q and then walked in the order (Route, id), after a change of a button set
// (C-28.FR-9), of a Route's "Labels in the message" (C-29.FR-2), language, Snooze durations or templates, of the Link
// rules or Lookup tables, of the name or Account links of the user a footer names or of a Destination's Connection
// (C-12.FR-12), or of what else the Root messages show (evaluateAndRerender, KindTeamName): delivery edits, Quietly,
// each Root message whose Desired state the change changed and leaves the others, whose hashes are unchanged, so that
// a second run changes nothing. The walks list, besides the open Alert Groups, the resolved ones whose final edit
// still waits, with a pending delivery, of which delivery edits only those pending deliveries, so that the final edit
// shows the change and a final edit that went out is not sent again. The Alert Groups themselves do not change, so
// nothing is saved and no live-update hint is sent. Only when the re-render changed a Desired state of an Alert Group
// is a Route template that failed recorded, as the dispatcher records it, with the Alert Group's live-update hint, so
// that a second run, which changes no Desired state, records nothing. It returns how many Alert Groups had a Desired
// state changed; after collects what runs once the transaction committed.
func (s *Service) rerender(ctx context.Context, q Queries, ids []int64, after *committed) (int, error) {
	changed, err := s.rerenderIDs(ctx, q, ids, rerendering{}, after)
	return len(changed), err
}

// teamDestinations runs the re-render step, without a lifecycle event, on the open Alert Groups ids that have the Team
// team, after a change of the Team's Destination entries or its deletion (C-26.FR-6, C-25.FR-10): with grows, the
// Team's entry of a Destination the change added or changed, delivery publishes each Quietly in that Destination when
// that entry reaches it now and it is not there (Rendering.Grows); then it gives the final edit to each of its
// deliveries that an entry of the Team reached and no entry names any more (FinalEdits). A second run finds every
// delivery in place and changes nothing. It returns how many Alert Groups it changed; after collects what runs once
// the transaction committed.
func (s *Service) teamDestinations(ctx context.Context, q Queries, team int64, grows *Growth, ids []int64,
	after *committed) (int, error) {
	changed, err := s.rerenderIDs(ctx, q, ids, rerendering{team: team, grows: grows}, after)
	return len(changed), err
}

// rerendering is how rerenderIDs renders: for the Team team, with its final edits after each rendering, and what the
// change may add to the reach (Rendering.Grows); teams are the Teams whose membership locks it takes up front besides
// those of the Alert Groups, as those an evaluation will bring.
type rerendering struct {
	team  int64
	grows *Growth
	teams []int64
	// attached are the Alert Groups attached to the kept-back ones of the walk, whose membership locks are taken up
	// front with the others, as a Team that joins one may release them with it (evaluateAndRerender).
	attached []*Group
}

// rerenderIDs is rerender, returning the Alert Groups that had a Desired state changed, by id. With a Team, it is
// teamDestinations: each rendering may grow the reach by grows, and the final edits of the Team's Destinations follow
// it.
func (s *Service) rerenderIDs(ctx context.Context, q Queries, ids []int64, how rerendering, after *committed) (
	[]int64, error) {
	if len(ids) == 0 || s.d.rerender == nil {
		return nil, nil
	}
	locked, err := lock(ctx, q, s.orgID, ids)
	if err != nil {
		return nil, err
	}
	// The re-render step takes the membership lock of each Alert Group's Route shared, then those of its Teams; the
	// Alert Groups go in the order (Route, id), and every lock is taken up front, the Routes' in id order and then the
	// Teams' in id order, as the deletion of a Destination takes them exclusively, so that the walk never takes a lock
	// below one it holds. A resolved Alert Group the walk listed has a final edit that still waits: it is rendered too,
	// and delivery edits only its pending deliveries; a change of a Team's Destination entries leaves it out, as it
	// neither grows nor ends the reach of a resolved Alert Group.
	open := make([]*Group, 0, len(locked))
	for _, g := range locked {
		if g != nil && (g.Status != StatusResolved || how.team == 0) {
			open = append(open, g)
		}
	}
	slices.SortFunc(open, func(a, b *Group) int {
		return cmp.Or(cmp.Compare(a.RouteID, b.RouteID), cmp.Compare(a.ID, b.ID))
	})
	if err := s.shareMemberships(ctx, q, slices.Concat(open, how.attached), how.teams); err != nil {
		return nil, err
	}
	now := s.d.clock.Now().UTC()
	var changedIDs []int64
	for _, g := range open {
		failures, changed, err := s.d.render(ctx, q, g, System, nil,
			rendering{configuration: true, grows: how.grows}, after)
		if err != nil {
			return nil, fmt.Errorf("re-render alert group #%d: %w", g.Number, err)
		}
		if how.team != 0 && s.finalEdits != nil {
			n, err := s.finalEdits.FinalEditsFor(ctx, q.DB(), g, how.team)
			if err != nil {
				return nil, fmt.Errorf("give the final edits of team %d to alert group #%d: %w", how.team, g.Number,
					err)
			}
			changed = changed || n > 0
		}
		if !changed {
			continue
		}
		changedIDs = append(changedIDs, g.ID)
		if len(failures) == 0 {
			continue
		}
		if err := s.d.recordFallbacks(ctx, q, g, failures, now); err != nil {
			return nil, err
		}
		if err := s.d.hint(ctx, q, g, g.Status); err != nil {
			return nil, err
		}
	}
	return changedIDs, nil
}

// shareMemberships takes, before the changes of the open Alert Groups open, the membership locks their re-render steps
// take shared: those of their Routes, in id order, then those of their Teams and of the Teams extra, in id order.
func (s *Service) shareMemberships(ctx context.Context, q Queries, open []*Group, extra []int64) error {
	if len(open) == 0 {
		return nil
	}
	ids := make([]int64, len(open))
	var routes []int64
	for i, g := range open {
		ids[i] = g.ID
		if !slices.Contains(routes, g.RouteID) {
			routes = append(routes, g.RouteID)
		}
	}
	for _, id := range slices.Sorted(slices.Values(routes)) {
		if err := q.ShareRouteMembership(ctx, dbgen.ShareRouteMembershipParams{
			LockClass: db.RouteMembershipLockClass, RouteID: id}); err != nil {
			return fmt.Errorf("lock the destinations of route %d: %w", id, err)
		}
	}
	rows, err := q.ListGroupsTeamIDs(ctx, dbgen.ListGroupsTeamIDsParams{OrgID: s.orgID, AlertGroupIds: ids})
	if err != nil {
		return fmt.Errorf("read the teams of the alert groups: %w", err)
	}
	teams := slices.Clone(extra)
	for _, r := range rows {
		if !slices.Contains(teams, r.TeamID) {
			teams = append(teams, r.TeamID)
		}
	}
	return shareTeams(ctx, q, slices.Compact(slices.Sorted(slices.Values(teams))))
}

// shareWithAttached is shareMemberships for a walk that may release the kept-back Alert Groups open at their own
// moment — a rise to Urgent, a Team that joins — whose attached Alert Groups are released with them in the same
// transaction (followKeptBack, C-37.FR-7): the Alert Groups attached to the kept-back main ones among open are read in
// one statement, locked after them (attachedOfBatch) and share their memberships with the others, up front. It returns
// ctx for the changes, which carries them for following.
func (s *Service) shareWithAttached(ctx context.Context, q Queries, open []*Group, extra []int64) (context.Context,
	error) {
	ctx, attached, err := s.keptBackAttached(ctx, q, open)
	if err != nil {
		return ctx, err
	}
	return ctx, s.shareMemberships(ctx, q, slices.Concat(open, attached), extra)
}

// keptBackAttached reads and locks the Alert Groups attached to the kept-back main Alert Groups among open, which the
// walk holds locked already (attachedOfBatch), and returns them with ctx, which carries them for following.
func (s *Service) keptBackAttached(ctx context.Context, q Queries, open []*Group) (context.Context, []*Group, error) {
	var mains []*Group
	for _, g := range open {
		if g.KeptBack && g.AttachedToID == nil {
			mains = append(mains, g)
		}
	}
	return s.attachedOfBatch(ctx, q, mains)
}

// evaluateAndRerender runs the re-render step on the open Alert Groups ids (rerender), then evaluates their Teams again
// (evaluateTeams), in the transaction of q, after a change of the Organization's settings that the Root messages show:
// its Severity label, Team label, Instance labels, time zone, start of the working day or first day of the week
// (C-29.FR-1 to FR-3, C-10.FR-18). The Alerts are classified first (classifyTeams), so that the re-render step takes
// the Routes' locks in one ascending pass and then the Teams' — those of the Alert Groups and those the evaluation will
// bring — in another, before anything is rendered, as the dispatcher's other walks take them. A Team that a new Team label
// brings then joins with a Quiet team_joined, which renders its Alert Group again in the same transaction: delivery
// stores the later Desired state over the earlier one before any worker sees either, so each Root message is still
// edited once, whichever of this row and the team_evaluation row of the same save runs first. A rename of a Team needs
// no evaluation (KindTeamName): the classification is per Team, so new Team matchers saved with the name can bring only
// that Team, which the Alert Groups the rename walks already have. It returns how many Alert Groups had a Desired state
// changed or a Team joined, each counted once; after collects what runs once the transaction committed.
func (s *Service) evaluateAndRerender(ctx context.Context, q Queries, ids []int64, after *committed) (int, error) {
	ev, err := s.classifyTeams(ctx, q, ids)
	if err != nil {
		return 0, err
	}
	// A Team that joins a kept-back Alert Group may release it with its attached ones (followKeptBack): their locks are
	// taken after the batch's and their memberships shared with the others' (C-37.FR-3).
	ctx, attached, err := s.keptBackAttached(ctx, q, ev.open)
	if err != nil {
		return 0, err
	}
	changed, err := s.rerenderIDs(ctx, q, ids, rerendering{teams: ev.teams(), attached: attached}, after)
	if err != nil {
		return 0, err
	}
	joined, err := s.joinTeams(ctx, q, ev, after)
	if err != nil {
		return 0, err
	}
	return len(slices.Compact(slices.Sorted(slices.Values(append(changed, joined...))))), nil
}

// firingLevels are the highest Severity levels of the firing Alerts of the Alert Groups ids, info for one without any.
func firingLevels(ctx context.Context, q Queries, orgID int64, ids []int64) (map[int64]organization.SeverityLevel,
	error) {
	rows, err := q.ListFiringLevels(ctx, dbgen.ListFiringLevelsParams{OrgID: orgID, AlertGroupIds: ids})
	if err != nil {
		return nil, fmt.Errorf("read the levels of the alerts firing in the alert groups: %w", err)
	}
	out := make(map[int64]organization.SeverityLevel, len(ids))
	for _, id := range ids {
		out[id] = organization.SeverityInfo
	}
	for _, r := range rows {
		out[r.AlertGroupID] = organization.SeverityLevel(r.SeverityLevel)
	}
	return out, nil
}

// claimUpdate leases the earliest open_group_updates row of kinds that is free under l, in a short transaction; false
// when there is none.
func (s *Service) claimUpdate(ctx context.Context, l db.Lease, kinds []string) (update, bool, error) {
	var rows []dbgen.ClaimOpenGroupUpdateRow
	now := l.Clocks.Real.Now().UTC()
	err := s.store.InTx(ctx, func(q Queries) error {
		var err error
		rows, err = q.ClaimOpenGroupUpdate(ctx, dbgen.ClaimOpenGroupUpdateParams{OrgID: s.orgID, Owner: l.Owner,
			Now: now, LeaseUntil: now.Add(l.Duration), Kinds: kinds})
		return err
	})
	if err != nil {
		return update{}, false, fmt.Errorf("claim an open alert group update: %w", err)
	}
	if len(rows) == 0 {
		return update{}, false, nil
	}
	r := rows[0]
	return update{id: r.ID, kind: r.Kind, presentationWork: r.PresentationWork, routeID: r.RouteID.Int64, routePID: r.RoutePublicID,
		destinationPID: r.DestinationPublicID, teamPID: r.TeamPublicID, userPID: r.UserPublicID,
		serviceAccountPID: r.ServiceAccountPublicID, windowPID: r.MaintenanceWindowPublicID}, true, nil
}

// batchOutcome is what one batch of a claimed row did: how many Alert Groups it changed, whether it was the last,
// and whether the lease was lost to another replica, which then did nothing.
type batchOutcome struct {
	changed int
	done    bool
	lost    bool
}

// updateBatch runs the next batch of at most limit open Alert Groups of the claimed row u in one transaction that
// still holds its lease under l: it changes them, then deletes the row when the batch was the last, or records the
// last Alert Group it reached and renews the lease. The rows of a Maintenance window's moments run through the
// window's effects fx (windowBatch).
func (s *Service) updateBatch(ctx context.Context, l db.Lease, u update, limit int, fx WindowEffects) (batchOutcome,
	error) {
	var out batchOutcome
	var after committed
	err := s.store.InTx(ctx, func(q Queries) error {
		// A main Alert Group can release an attached one before the walk reaches that same row.
		ctx := withHeld(ctx, nil)
		out, after = batchOutcome{}, nil
		waitForSnapshots := func() error {
			if err := q.LockTeamEvaluation(ctx, dbgen.LockTeamEvaluationParams{
				LockClass: db.TeamEvaluationLockClass, OrgID: s.orgID}); err != nil {
				return fmt.Errorf("wait for the snapshots in flight: %w", err)
			}
			return nil
		}
		if u.presentationWork {
			// Any marked row can acquire a Team label revision after claim.
			// A Snapshot shares the evaluation lock before taking a Route,
			// and a save locks Routes before presentation work. Wait first
			// to avoid holding the last lock while waiting for the first.
			if err := waitForSnapshots(); err != nil {
				return err
			}
			if _, err := dbgen.New(q.DB()).LockPresentationWork(ctx, s.orgID); err != nil {
				return err
			}
		}
		row, err := q.LockOpenGroupUpdate(ctx, dbgen.LockOpenGroupUpdateParams{OrgID: s.orgID, ID: u.id,
			Owner: l.Owner, Now: l.Clocks.Real.Now().UTC()})
		if errors.Is(err, pgx.ErrNoRows) {
			out.lost = true
			return nil
		}
		if err != nil {
			return fmt.Errorf("check the lease: %w", err)
		}
		if row.PresentationWork {
			if !u.presentationWork || row.RouteID.Int64 != u.routeID {
				out.lost = true
				return nil
			}
			out, err = s.presentationBatch(ctx, q, dbgen.New(q.DB()), l, row, limit, &after)
			return err
		}
		if slices.Contains(windowKinds, row.Kind) {
			out, err = s.windowBatch(ctx, q, fx, l, row, limit, &after)
			return err
		}
		if evaluationBarrier(row.Kind) {
			// The lock order of these batches: the claimed open_group_updates row, the lock of the evaluation of the
			// Teams exclusively, then the list of the batch, the Alert Groups in id order (LockGroups), and the
			// Routes' Destinations shared in the re-render step. A Snapshot takes this lock shared before anything of
			// its own (routing) and holds it until it commits, so the batch waits for the Snapshots in flight, which
			// hold none of its rows, before it lists: an Alert Group that such a Snapshot creates or changes, with the
			// Teams, settings or names it read before the save, is in the list. A Snapshot that starts later waits for
			// the batch before it locks anything, and then reads what the save wrote.
			if err := waitForSnapshots(); err != nil {
				return err
			}
		}
		var ids []int64
		lim := int32(limit) //nolint:gosec // G115: a batch is UpdateBatch or the small one of a test
		switch row.Kind {
		case KindRouteMinimumSeverity:
			if ids, err = q.ListOpenGroupsOfRouteAfter(ctx, dbgen.ListOpenGroupsOfRouteAfterParams{OrgID: s.orgID,
				RouteID: row.RouteID.Int64, AfterID: row.AfterAlertGroupID, Lim: lim}); err != nil {
				return fmt.Errorf("list the open alert groups of route %d: %w", row.RouteID.Int64, err)
			}
			if out.changed, err = s.applyMinimumSeverity(ctx, q, row.RouteID.Int64, ids, &after); err != nil {
				return err
			}
		case KindRouteMessageLabels, KindRouteMessageSettings:
			if ids, err = q.ListOpenGroupsOfRouteAfter(ctx, dbgen.ListOpenGroupsOfRouteAfterParams{OrgID: s.orgID,
				RouteID: row.RouteID.Int64, AfterID: row.AfterAlertGroupID, Lim: lim}); err != nil {
				return fmt.Errorf("list the open alert groups of route %d: %w", row.RouteID.Int64, err)
			}
			if out.changed, err = s.rerender(ctx, q, ids, &after); err != nil {
				return err
			}
		case KindDestinationButtons, KindDestinationConnection:
			// A Destination's Connection decides the identity space of its footers, so a new one edits each open
			// Root message whose footer reads otherwise there once into the new space's footer. The batch needs no
			// barrier, as for a button set: a Snapshot locks its Alert Group before it reads the Destination, so the
			// batch waits for one that read the old Connection, and an Alert Group a Snapshot creates meanwhile is
			// rendered whole, the footer of every space included.
			if ids, err = q.ListOpenGroupsOfDestinationAfter(ctx, dbgen.ListOpenGroupsOfDestinationAfterParams{
				OrgID: s.orgID, DestinationID: row.DestinationID.Int64, AfterID: row.AfterAlertGroupID,
				Lim: lim}); err != nil {
				return fmt.Errorf("list the open alert groups of destination %d: %w", row.DestinationID.Int64, err)
			}
			if out.changed, err = s.rerender(ctx, q, ids, &after); err != nil {
				return err
			}
		case KindOrganizationButtons:
			if ids, err = q.ListOpenGroupsFollowingOrganizationAfter(ctx,
				dbgen.ListOpenGroupsFollowingOrganizationAfterParams{OrgID: s.orgID, AfterID: row.AfterAlertGroupID,
					Lim: lim}); err != nil {
				return fmt.Errorf("list the open alert groups that follow the organization's buttons: %w", err)
			}
			if out.changed, err = s.rerender(ctx, q, ids, &after); err != nil {
				return err
			}
		case KindOrganizationLinks:
			if ids, err = q.ListOpenGroupsAfter(ctx, dbgen.ListOpenGroupsAfterParams{OrgID: s.orgID,
				AfterID: row.AfterAlertGroupID, Lim: lim}); err != nil {
				return fmt.Errorf("list the open alert groups: %w", err)
			}
			if out.changed, err = s.rerender(ctx, q, ids, &after); err != nil {
				return err
			}
		case KindUserName, KindAccountLinks:
			// The scope CHECK gives these rows their User; one without would have nothing to render and is done.
			if row.UserID.Valid {
				if ids, err = q.ListOpenGroupsOfUserAfter(ctx, dbgen.ListOpenGroupsOfUserAfterParams{OrgID: s.orgID,
					UserID: row.UserID, AfterID: row.AfterAlertGroupID, Lim: lim}); err != nil {
					return fmt.Errorf("list the open alert groups of user %d: %w", row.UserID.Int64, err)
				}
			}
			if out.changed, err = s.rerender(ctx, q, ids, &after); err != nil {
				return err
			}
		case KindServiceAccountName:
			if row.ServiceAccountID.Valid {
				if ids, err = q.ListOpenGroupsOfServiceAccountAfter(ctx,
					dbgen.ListOpenGroupsOfServiceAccountAfterParams{OrgID: s.orgID,
						ServiceAccountID: row.ServiceAccountID, AfterID: row.AfterAlertGroupID, Lim: lim}); err != nil {
					return fmt.Errorf("list the open alert groups of service account %d: %w",
						row.ServiceAccountID.Int64, err)
				}
			}
			if out.changed, err = s.rerender(ctx, q, ids, &after); err != nil {
				return err
			}
		case KindTeamEvaluation:
			if ids, err = q.ListEvaluatedGroupsAfter(ctx, dbgen.ListEvaluatedGroupsAfterParams{OrgID: s.orgID,
				AfterID: row.AfterAlertGroupID, Lim: lim}); err != nil {
				return fmt.Errorf("list the open alert groups: %w", err)
			}
			var joined []int64
			if joined, err = s.evaluateTeams(ctx, q, ids, &after); err != nil {
				return err
			}
			out.changed = len(joined)
		case KindOrganizationMessageSettings:
			if ids, err = q.ListEvaluatedGroupsAfter(ctx, dbgen.ListEvaluatedGroupsAfterParams{OrgID: s.orgID,
				AfterID: row.AfterAlertGroupID, Lim: lim}); err != nil {
				return fmt.Errorf("list the open alert groups: %w", err)
			}
			if out.changed, err = s.evaluateAndRerender(ctx, q, ids, &after); err != nil {
				return err
			}
		case KindTeamName:
			// A row whose Team is gone (team_id set to null by its deletion) has nothing left to render: it is done.
			if row.TeamID.Valid {
				if ids, err = q.ListOpenGroupsOfTeamAfter(ctx, dbgen.ListOpenGroupsOfTeamAfterParams{OrgID: s.orgID,
					TeamID: row.TeamID.Int64, AfterID: row.AfterAlertGroupID, Lim: lim}); err != nil {
					return fmt.Errorf("list the open alert groups of team %d: %w", row.TeamID.Int64, err)
				}
			}
			if out.changed, err = s.rerender(ctx, q, ids, &after); err != nil {
				return err
			}
		case KindTeamDestinations:
			// The Team's membership lock orders the save against the Snapshots, which take it shared before they
			// read the Team's entries: a Snapshot that read them before the save committed before the save, and its
			// Alert Group is in the list; one after it reads what the save wrote. The batch needs no barrier.
			if row.TeamID.Valid {
				if ids, err = q.ListOpenGroupsOfTeamAfter(ctx, dbgen.ListOpenGroupsOfTeamAfterParams{OrgID: s.orgID,
					TeamID: row.TeamID.Int64, AfterID: row.AfterAlertGroupID, Lim: lim}); err != nil {
					return fmt.Errorf("list the open alert groups of team %d: %w", row.TeamID.Int64, err)
				}
			}
			// A row with a Destination may add the Team's entry of it to the reach; one without, of a change that
			// only removed entries or of the Team's deletion, only gives the final edits.
			var grows *Growth
			if row.DestinationID.Valid {
				grows = &Growth{Team: row.TeamID.Int64, Destination: row.DestinationID.Int64,
					WebhookReachChecked: row.WebhookReachChecked}
			}
			if out.changed, err = s.teamDestinations(ctx, q, row.TeamID.Int64, grows, ids, &after); err != nil {
				return err
			}
		default:
			return fmt.Errorf("no handler for the kind %q", row.Kind)
		}
		if len(ids) < limit {
			out.done = true
			if err := q.DeleteOpenGroupUpdate(ctx, dbgen.DeleteOpenGroupUpdateParams{OrgID: s.orgID,
				ID: u.id}); err != nil {
				return fmt.Errorf("delete the done open alert group update: %w", err)
			}
			return nil
		}
		if err := q.AdvanceOpenGroupUpdate(ctx, dbgen.AdvanceOpenGroupUpdateParams{OrgID: s.orgID, ID: u.id,
			AfterAlertGroupID: ids[len(ids)-1],
			LeaseUntil:        l.Clocks.Real.Now().UTC().Add(l.Duration)}); err != nil {
			return fmt.Errorf("record the progress of the open alert group update: %w", err)
		}
		return nil
	})
	if err != nil {
		return batchOutcome{}, err
	}
	after.run(ctx)
	return out, nil
}

// evaluationBarrier reports whether the batches of a kind wait for the Snapshots in flight before they list their
// Alert Groups (updateBatch): those whose change a Snapshot that read the Teams, the Organization's settings, the
// names of the Teams or the Link rules and Lookup tables before the save could miss — the evaluation of the Teams, the
// Organization's message settings, the name of a Team and the links — and those of the user a footer names, since a
// Snapshot that reopens an Alert Group gives it back its Owner or who snoozed it, and renders their name and links,
// without a lock of their row; the outcome of a Page that makes someone an Assignee (SettlePage) takes the lock shared
// as a Snapshot does, for the same reason. The Commands that make the footer name someone — Acknowledge, Snooze and
// Resolve, whose final edit the walk reaches while it waits — lock that row FOR SHARE before the Alert Group
// (lockActive, sharePerson), and the changes of a name or of Account links lock it before they write their row, so
// those need no barrier. The kinds of a Route need none: grouping holds the Route FOR SHARE until the Snapshot
// commits, and its update takes it FOR UPDATE.
func evaluationBarrier(kind string) bool {
	switch kind {
	case KindTeamEvaluation, KindOrganizationMessageSettings, KindTeamName, KindOrganizationLinks, KindUserName,
		KindAccountLinks, KindServiceAccountName:
		return true
	}
	return false
}

// nextUpdate is how long until a row of kinds can be claimed, at most limit: none when one is free, else until the end
// of the earliest lease still held.
func (s *Service) nextUpdate(ctx context.Context, l db.Lease, limit time.Duration, kinds []string) (time.Duration,
	error) {
	now := l.Clocks.Real.Now().UTC()
	next, err := s.store.NextOpenGroupUpdate(ctx, dbgen.NextOpenGroupUpdateParams{OrgID: s.orgID, Now: now,
		Kinds: kinds})
	if err != nil {
		return 0, fmt.Errorf("read the next open alert group update: %w", err)
	}
	if next.Year() <= 1 {
		return limit, nil
	}
	return min(limit, max(next.Sub(now), 0)), nil
}

// UpdateWorker runs the open Alert Group updates of this replica (C-26.FR-9).
type UpdateWorker struct {
	// Service is the Alert Group lifecycle of the Organization, set before Run.
	Service *Service
	// Lease names this replica in leased_by and carries the clocks: leases on the real clock.
	Lease db.Lease
	Log   *logging.Logger
	// MaxWait bounds the wait between rounds, and Batch the open Alert Groups of one batch; zero is the default.
	MaxWait time.Duration
	Batch   int
	// Windows are the effects of the Maintenance windows whose moments the rows maintenance_window_keep_back and
	// maintenance_window_release carry (C-34.FR-16), which internal/maintenance implements; nil claims none of them.
	Windows WindowEffects
	// Wait waits for d or until a wake arrives; nil waits on the real clock.
	Wait func(ctx context.Context, d time.Duration, wake <-chan struct{})

	once sync.Once
	wake chan struct{}
}

func (w *UpdateWorker) init() {
	w.once.Do(func() { w.wake = make(chan struct{}, 1) })
}

// Wake makes the worker run a round at once: a row was inserted, the development clock moved, or the LISTEN is back.
func (w *UpdateWorker) Wake() {
	w.init()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run runs the updates until ctx ends: a round at once, then a wait until a row can be claimed, between the minimum
// and MaxWait, or until woken; after a failed round, a backoff.
func (w *UpdateWorker) Run(ctx context.Context) {
	w.init()
	wait := w.Wait
	if wait == nil {
		wait = waitReal
	}
	failures := 0
	for ctx.Err() == nil {
		next, err := w.Round(ctx)
		d := max(next, updateMinWait)
		if err != nil {
			failures++
			d = db.Backoff(failures, updateFailureBackoff, w.maxWait(), rand.Float64)
		} else {
			failures = 0
		}
		wait(ctx, d, w.wake)
	}
}

func (w *UpdateWorker) maxWait() time.Duration {
	if w.MaxWait <= 0 {
		return UpdateMaxWait
	}
	return w.MaxWait
}

func (w *UpdateWorker) batch() int {
	if w.Batch <= 0 {
		return UpdateBatch
	}
	return w.Batch
}

// kinds are the kinds of rows the worker claims: those of the Maintenance windows only with their effects.
func (w *UpdateWorker) kinds() []string {
	if w.Windows == nil {
		return updateKinds
	}
	return slices.Concat(updateKinds, windowKinds)
}

func waitReal(ctx context.Context, d time.Duration, wake <-chan struct{}) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-wake:
	case <-t.C:
	}
}

// Round claims and runs every row that is free, one at a time, and returns how long until the next one can be
// claimed. A row that fails is logged and runs again on any replica once its lease runs out; the round goes on.
func (w *UpdateWorker) Round(ctx context.Context) (time.Duration, error) {
	kinds := w.kinds()
	for {
		u, ok, err := w.Service.claimUpdate(ctx, w.Lease, kinds)
		if err != nil {
			return 0, err
		}
		if !ok {
			break
		}
		w.run(ctx, u)
	}
	return w.Service.nextUpdate(ctx, w.Lease, w.maxWait(), kinds)
}

// run runs the batches of a claimed row until it is done, fails or its lease is lost.
func (w *UpdateWorker) run(ctx context.Context, u update) {
	scope := scopeOf(u)
	total := 0
	for {
		out, err := w.Service.updateBatch(ctx, w.Lease, u, w.batch(), w.Windows)
		if err != nil {
			if ctx.Err() == nil {
				w.Log.Log(ctx, logging.OpenGroupUpdateFailed, append(scope, logging.F("error", err.Error()))...)
			}
			return
		}
		total += out.changed
		if out.lost {
			return
		}
		if out.done {
			w.Log.Log(ctx, logging.OpenGroupUpdateDone, append(scope, logging.F("alert_groups", total))...)
			return
		}
	}
}

// scopeOf is the kind of a row and the scope its kind names, as its log lines carry them.
func scopeOf(u update) []logging.Field {
	out := []logging.Field{logging.F("kind", u.kind)}
	if u.routePID != "" {
		out = append(out, logging.F("route", u.routePID))
	}
	if u.destinationPID != "" {
		out = append(out, logging.F("destination", u.destinationPID))
	}
	if u.teamPID != "" {
		out = append(out, logging.F("team", u.teamPID))
	}
	if u.userPID != "" {
		out = append(out, logging.F("user", u.userPID))
	}
	if u.serviceAccountPID != "" {
		out = append(out, logging.F("service_account", u.serviceAccountPID))
	}
	if u.windowPID != "" {
		out = append(out, logging.F("maintenance_window", u.windowPID))
	}
	return out
}
