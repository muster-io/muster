// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	ingestdb "github.com/muster-io/muster/internal/ingest/dbgen"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/teams"
)

// maxRediscoveries bounds how often one transaction finds the Alert Group of a key again because a concurrent change
// resolved or reopened the one it found before taking the lock.
const maxRediscoveries = 5

// errNeedsCounter stops grouping that joins open Alert Groups without the counter row when, after their locks, an
// Alert Group it found needs a creation or a Reopen, or an Alert it places fires somewhere already: grouping starts
// again from its savepoint under the counter row.
var errNeedsCounter = errors.New("grouping needs the counter row")

// DBTX is the connection or transaction the lifecycle runs on: the Snapshot's, a timer's or the Leader's.
type DBTX = dbgen.DBTX

// Restamp records, through routing, that Alerts were grouped on another Route than the one routing stamped: the
// Default route, when their Route was deleted while the Snapshot waited for it.
type Restamp func(ctx context.Context, tx DBTX, alertIDs []int64, routeID int64) error

// Config is what a Service needs.
type Config struct {
	OrgID int64
	Store Store
	Audit *audit.Writer
	// Business is the business clock, which dates every change, window and deadline.
	Business clock.Clock
	// The runtime installs presentation capture after the Organization and
	// profiles have been bootstrapped. Only isolated development can use
	// the new document before the delivery switch.
	CapturePresentations bool
	Development          bool
	// Real dates the replica records checked during a rolling update.
	Real    clock.Clock
	Log     *logging.Logger
	Restamp Restamp
}

// Service is the Alert Group lifecycle of an Organization: the grouping Sink of Snapshot processing, the system
// transitions of timers, downtime and Route deletion, the Commands, and the reads of Alert Groups.
type Service struct {
	orgID   int64
	store   Store
	audit   *audit.Writer
	clock   clock.Clock
	real    clock.Clock
	log     *logging.Logger
	restamp Restamp
	queries func(dbgen.DBTX) Queries
	d       *dispatcher
	links   Linker
	// Capture runs after bootstrap on every replica. Only development
	// can select a new presentation while delivery still reads 0.2.5.
	capturePresentations, development bool
	// classifier classifies the firing Alerts of the open Alert Groups by their Teams when a Team or the Team label is
	// saved (C-25.FR-13), cached per replica as the Router's is, and classify gives it its queries in a transaction.
	classifier *teams.Classifier
	classify   func(Queries) teams.ClassifyQueries
	// finalEdits gives the final edits of the open Alert Group updates team_destinations; nil gives none.
	finalEdits FinalEdits
	// attachMax is alert_group.attach_max, AttachMax, which each Attach reads in its transaction (C-37.FR-16).
	attachMax int64
}

// New returns the Service of the Organization in cfg.
func New(cfg Config) *Service {
	s := &Service{orgID: cfg.OrgID, store: cfg.Store, audit: cfg.Audit, clock: cfg.Business, real: cfg.Real, log: cfg.Log,
		capturePresentations: cfg.CapturePresentations, development: cfg.Development,
		restamp: cfg.Restamp, queries: newQueries, classifier: teams.NewClassifier(cfg.OrgID),
		classify: classifyQueries, attachMax: AttachMax}
	s.d = &dispatcher{orgID: cfg.OrgID, clock: cfg.Business, log: cfg.Log, audit: cfg.Audit,
		routeIDs: s.routePublicID, captureThreads: cfg.Development}
	return s
}

// routePublicID names a Route, deleted or not, by its public_id.
func (s *Service) routePublicID(ctx context.Context, q Queries, id int64) (string, error) {
	r, err := q.GetRoutePolicy(ctx, dbgen.GetRoutePolicyParams{OrgID: s.orgID, ID: id})
	if err != nil {
		return "", fmt.Errorf("read route %d: %w", id, err)
	}
	return r.PublicID, nil
}

// AlertChanges is the grouping Sink (C-09.FR-3): in the Snapshot's transaction tx, after routing, the newly firing
// Alerts join the open Alert Group of their Route and Group key, reopen a system-resolved one inside its Reopen
// window or start a new one; Continuations, annotation changes and resolutions apply to the Alert Group each Alert
// fires in. Every firing, routed Alert belongs to an Alert Group: a listed Alert that fires in none — it fired before
// grouping existed, or a failure or a configuration change left it out — is grouped as if it had just fired. It
// returns the #N of the Alert Groups it created or changed, and what to count and log once the Snapshot committed.
//
// The counter row is taken only when an Alert Group must be created or reopened (schema.md): Alerts that join open
// Alert Groups lock those alone, so that the Snapshots of an Integration's lanes do not wait for each other on the
// Organization's one row. Such a join that finds, after its locks, that it needs the counter row after all rolls back
// to a savepoint and groups again with the counter row first, as a creation does, so that no lookup after an Alert
// Group lock ever waits for it.
func (s *Service) AlertChanges(ctx context.Context, tx ingestdb.DBTX, changes []ingest.AlertChange) (ingest.Routed,
	error) {
	if len(changes) > 0 {
		ctx = withSnapshot(ctx, changes[0].StoredSnapshotID, changes[0].ReceivedAt)
	}
	q := s.queries(tx)
	e := s.newEngine(q, tx)
	e.tryJoin = true
	// The engine's Alert Groups are the transaction's registry of lock, so that following and the endings of an
	// attachment change the Groups it holds (C-37.FR-3); the rollback to the savepoint releases the locks taken since,
	// and the redo starts with a registry of its own.
	err := e.changes(withHeld(ctx, e.groups), changes)
	if errors.Is(err, errNeedsCounter) {
		if err := q.RollbackGrouping(ctx); err != nil {
			return ingest.Routed{}, fmt.Errorf("roll grouping back: %w", err)
		}
		first := e
		e = s.newEngine(q, tx)
		err = e.changes(withHeld(ctx, e.groups), changes)
		// The restamp before the savepoint stays: the Alerts it moved are now on the Default route, which the redo
		// finds without moving them, so the Default route is still reported as having taken Alerts.
		if first.restamps && !e.restamps {
			e.restamps, e.defaultRoute = true, first.defaultRoute
		}
	}
	if err != nil {
		return ingest.Routed{}, err
	}
	return e.routed(), nil
}

// alertRow is an Alert as grouping reads it.
type alertRow struct {
	ID                                int64
	IntegrationID                     int64
	IntegrationPublicID, GeneratorURL string
	EndedAt                           *time.Time
	Fingerprint                       string
	Labels                            map[string]string
	Annotations                       map[string]string
	Conflicts                         []string
	Firing                            bool
	StartsAt                          time.Time
	Episode                           int64
	RouteID                           int64
	Severity                          organization.SeverityLevel
	// noTeams says that the Alert fired in this Snapshot and that routing recorded no Team and no value of the Team
	// label that names no Team on it, in this transaction and under the shared lock of the evaluation of the Teams,
	// which it holds until the commit: the Teams the Alert brings are known to be none without reading them.
	noTeams bool
}

// membership is the firing membership of an Alert in an Alert Group.
type membership struct {
	ID          int64
	GroupID     int64
	AlertID     int64
	StartsAt    time.Time
	Annotations map[string]string
}

// routeInfo is the policy of a Route that grouping and the system transitions use. Minimum is its Minimum severity
// (route.minimum_severity) as a Severity level, info for none; Loud its Loud events (route.loud_events), read with
// the rest of the policy so that the rows grouping records take their loudness without another read (C-36.FR-2), as
// NewAlertsRemoveAck is (route.new_alerts_remove_ack, C-36.FR-6). RemovesAck is route.urgent_rise_removes_ack.
type routeInfo struct {
	ID                 int64
	PublicID           string
	IsDefault          bool
	Minimum            organization.SeverityLevel
	Key                []string
	ReopenWindow       time.Duration
	Grace              time.Duration
	RemovesAck         bool
	Loud               []string
	NewAlertsRemoveAck bool
}

// loud are the Loud events of the Route as the dispatcher reads them.
func (r *routeInfo) loud() *loudSettings { return loudOf(r.Loud) }

// loudEvents are the Loud events of the Route of a new Alert Group, read with its Route FOR SHARE (loudReader).
func (t *creation) loudEvents() *loudSettings { return t.slot.route.loud() }

// loudEvents are the Loud events of the Route of the Alert Group, read with its policy (loudReader).
func (t *snapshotChange) loudEvents() *loudSettings { return t.route.loud() }

// slot is the newly firing Alerts of one Route and Group key values, and where they go: an open Alert Group, a
// Reopen of a system-resolved one, or a new one (target 0).
type slot struct {
	route  *routeInfo
	values map[string]string
	sha    []byte
	joins  []*alertRow
	target int64
	reopen bool
}

// batch is what one transaction changes in one existing Alert Group.
type batch struct {
	slot      *slot
	continued []*alertRow
	annotated []*alertRow
	resolved  []resolution
	members   map[int64]*membership
}

// resolution is an Alert that resolved, with its reason.
type resolution struct {
	alert  *alertRow
	member *membership
	reason string
	text   string
}

// engine applies the changes of one transaction to the Alert Groups. It takes its locks in one order — the Routes
// FOR SHARE, the counter row when Alerts are grouped, the Alert Groups by id, then the active Storms of the Routes of
// the Alert Groups it changes or creates, by Route id — so that two transactions never wait for each other; a
// concurrent change found after the lock costs another lookup.
type engine struct {
	s   *Service
	q   Queries
	tx  dbgen.DBTX
	now time.Time

	// instance are the Instance labels of the Organization once read, which instanceRead marks.
	instance      []string
	instanceRead  bool
	routes        map[int64]*routeInfo
	defaultRoute  *routeInfo
	policies      map[int64]*routeInfo
	counterLocked bool
	// recheck reads again, under the counter row, where the Alerts to group fire.
	recheck bool
	// tryJoin lets placement find open Alert Groups without the counter row, and joining marks that it did: the
	// Alert Groups are locked without it, after a savepoint, and anything that turns out to need it is errNeedsCounter.
	tryJoin, joining bool

	alerts map[int64]*alertRow
	firing map[int64]*membership
	// listed are the Alerts handed over only as listed, which grouping takes when they fire in no Alert Group.
	listed   map[int64]bool
	slots    []*slot
	groups   map[int64]*Group
	batches  map[int64]*batch
	members  map[int64][]dbgen.ListGroupFiringAlertsRow
	after    committed
	restamps bool
	// source is the person-resolved Alert Group whose Grace period ends, and tails the memberships of the Alerts
	// still firing in it, by Alert, which leave it for the Alert Group that takes them.
	source *Group
	tails  map[int64]int64
}

func (s *Service) newEngine(q Queries, tx dbgen.DBTX) *engine {
	return &engine{s: s, q: q, tx: tx, now: s.clock.Now().UTC(), routes: map[int64]*routeInfo{},
		policies: map[int64]*routeInfo{}, alerts: map[int64]*alertRow{}, firing: map[int64]*membership{},
		groups: map[int64]*Group{}, batches: map[int64]*batch{}, members: map[int64][]dbgen.ListGroupFiringAlertsRow{}}
}

// changes applies the Alert changes of a Snapshot.
func (e *engine) changes(ctx context.Context, changes []ingest.AlertChange) error {
	ids, err := e.handed(ctx, changes)
	if err != nil || len(ids) == 0 {
		return err
	}
	if err := e.loadAlerts(ctx, ids, firedIn(changes)); err != nil {
		return err
	}
	var fired []*alertRow
	seen := map[int64]bool{}
	for _, c := range changes {
		a := e.alerts[c.AlertID]
		if a == nil || !a.Firing || seen[a.ID] || e.firing[a.ID] != nil {
			continue
		}
		if c.Kind == ingest.ChangeFired || (c.Kind == ingest.ChangeListed && a.RouteID != 0) {
			seen[a.ID] = true
			fired = append(fired, a)
		}
	}
	e.recheck = true
	if err := e.place(ctx, fired); err != nil {
		return err
	}
	if err := e.lockAll(ctx); err != nil {
		return err
	}
	if e.joining {
		// An Alert that fires in an Alert Group after all was grouped by another transaction after this one read
		// where it fires; under the counter row, unplace takes it out.
		for _, s := range e.slots {
			for _, a := range s.joins {
				if e.firing[a.ID] != nil {
					return errNeedsCounter
				}
			}
		}
	}
	for _, c := range changes {
		e.member(c)
	}
	return e.apply(ctx)
}

// handed are the Alerts of the changes that grouping reads: those of every change, and the listed ones that fire in
// no Alert Group, which it groups.
func (e *engine) handed(ctx context.Context, changes []ingest.AlertChange) ([]int64, error) {
	changed, listed := map[int64]bool{}, map[int64]bool{}
	for _, c := range changes {
		if c.Kind == ingest.ChangeListed {
			listed[c.AlertID] = true
		} else {
			changed[c.AlertID] = true
		}
	}
	for id := range changed {
		delete(listed, id)
	}
	ids := slices.Sorted(maps.Keys(changed))
	if len(listed) == 0 {
		return ids, nil
	}
	only := slices.Sorted(maps.Keys(listed))
	ms, err := e.q.ListFiringMemberships(ctx, dbgen.ListFiringMembershipsParams{OrgID: e.s.orgID, AlertIds: only})
	if err != nil {
		return nil, fmt.Errorf("read where the listed alerts fire: %w", err)
	}
	for _, m := range ms {
		delete(listed, m.AlertID)
	}
	e.listed = listed
	return append(ids, slices.Sorted(maps.Keys(listed))...), nil
}

// firedIn are the Alerts that fire in the changes: their first firing, or a firing after a resolve, which routing
// classified by their Teams in the Snapshot's transaction.
func firedIn(changes []ingest.AlertChange) map[int64]bool {
	out := map[int64]bool{}
	for _, c := range changes {
		if c.Kind == ingest.ChangeFired {
			out[c.AlertID] = true
		}
	}
	return out
}

// loadAlerts reads the Alerts and where they fire; of those that fired, whether they bring no Team (alertRow.noTeams).
func (e *engine) loadAlerts(ctx context.Context, ids []int64, fired map[int64]bool) error {
	rows, err := e.q.ListChangedAlerts(ctx, dbgen.ListChangedAlertsParams{OrgID: e.s.orgID, Ids: ids})
	if err != nil {
		return fmt.Errorf("read the changed alerts: %w", err)
	}
	for _, r := range rows {
		a := &alertRow{ID: r.ID, IntegrationID: r.IntegrationID, Fingerprint: r.Fingerprint,
			IntegrationPublicID: r.IntegrationPublicID, GeneratorURL: r.GeneratorUrl.String,
			Conflicts: r.StaticLabelConflicts, Firing: r.Status == "firing", StartsAt: r.StartsAt.UTC(),
			Episode: r.Episode, RouteID: r.RouteID.Int64, Severity: severityOf(r.SeverityLevel),
			noTeams: r.NoTeams && fired[r.ID]}
		if err := readLabels(r.Labels, r.Annotations, a); err != nil {
			return err
		}
		e.alerts[a.ID] = a
	}
	return e.loadFiring(ctx, ids)
}

// loadFiring reads the firing memberships of the Alerts.
func (e *engine) loadFiring(ctx context.Context, ids []int64) error {
	ms, err := e.q.ListFiringMemberships(ctx, dbgen.ListFiringMembershipsParams{OrgID: e.s.orgID, AlertIds: ids})
	if err != nil {
		return fmt.Errorf("read where the alerts fire: %w", err)
	}
	clear(e.firing)
	for _, m := range ms {
		var annotations map[string]string
		if err := json.Unmarshal(m.Annotations, &annotations); err != nil {
			return fmt.Errorf("read the annotations of membership %d: %w", m.ID, err)
		}
		e.firing[m.AlertID] = &membership{ID: m.ID, GroupID: m.AlertGroupID, AlertID: m.AlertID,
			StartsAt: m.StartsAt.UTC(), Annotations: annotations}
	}
	return nil
}

// place finds where each newly firing Alert goes: its Route, locked FOR SHARE, or the Default route when it was
// deleted meanwhile; its Group key values; and the Alert Group of that Route and key.
func (e *engine) place(ctx context.Context, fired []*alertRow) error {
	if len(fired) == 0 {
		return nil
	}
	var ids []int64
	for _, a := range fired {
		ids = append(ids, a.RouteID)
	}
	if err := e.lockRoutes(ctx, ids); err != nil {
		return err
	}
	var moved []int64
	for _, a := range fired {
		r := e.routes[a.RouteID]
		if r == nil {
			d, err := e.lockDefault(ctx)
			if err != nil {
				return err
			}
			if a.RouteID != d.ID {
				moved = append(moved, a.ID)
			}
			r, a.RouteID = d, d.ID
		}
		e.slotOf(r, a)
	}
	if len(moved) > 0 && e.s.restamp != nil {
		if err := e.s.restamp(ctx, e.tx, moved, e.defaultRoute.ID); err != nil {
			return fmt.Errorf("route the alerts of a deleted route to the default route: %w", err)
		}
		e.restamps = true
	}
	// Grouping may start or reopen an Alert Group, which makes it open: the counter row comes before any Alert
	// Group lock, so that the lookups below see what another transaction made open, and no lookup after a lock has
	// to take it out of order. When every slot finds an open Alert Group without it, grouping joins them without the
	// counter row from a savepoint, and lockAll checks them once locked.
	if !e.counterLocked && e.tryJoin {
		if err := e.discover(ctx); err != nil {
			return err
		}
		if !slices.ContainsFunc(e.slots, func(s *slot) bool { return s.target == 0 || s.reopen }) {
			if err := e.q.SavepointGrouping(ctx); err != nil {
				return fmt.Errorf("mark the start of grouping: %w", err)
			}
			e.joining = true
			return nil
		}
	}
	if !e.counterLocked {
		if err := e.lockCounter(ctx); err != nil {
			return err
		}
	}
	if e.recheck {
		if err := e.unplace(ctx); err != nil {
			return err
		}
	}
	return e.discover(ctx)
}

// unplace takes out of the slots the Alerts that fire in an Alert Group after all: another transaction grouped them
// after this one read where they fire, and committed before this one took the counter row, which every grouping
// takes. A listed Alert taken out is forgotten, so that its Alert Group is neither locked nor changed.
func (e *engine) unplace(ctx context.Context) error {
	if err := e.loadFiring(ctx, e.alertIDs()); err != nil {
		return err
	}
	slots := e.slots[:0]
	for _, s := range e.slots {
		s.joins = slices.DeleteFunc(s.joins, func(a *alertRow) bool {
			if e.firing[a.ID] == nil {
				return false
			}
			if e.listed[a.ID] {
				delete(e.alerts, a.ID)
				delete(e.firing, a.ID)
			}
			return true
		})
		if len(s.joins) > 0 {
			slots = append(slots, s)
		}
	}
	e.slots = slots
	return nil
}

// slotOf adds a to the slot of its Route and Group key values.
func (e *engine) slotOf(r *routeInfo, a *alertRow) {
	values, sha := keyOf(r.Key, a.Labels)
	for _, s := range e.slots {
		if s.route.ID == r.ID && bytes.Equal(s.sha, sha) {
			s.joins = append(s.joins, a)
			return
		}
	}
	e.slots = append(e.slots, &slot{route: r, values: values, sha: sha, joins: []*alertRow{a}})
}

// lockRoutes locks the Routes that are not deleted FOR SHARE (C-09.FR-19, C-08.FR-9).
func (e *engine) lockRoutes(ctx context.Context, ids []int64) error {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	rows, err := e.q.LockRoutes(ctx, dbgen.LockRoutesParams{OrgID: e.s.orgID, Ids: ids})
	if err != nil {
		return fmt.Errorf("lock the routes: %w", err)
	}
	for _, r := range rows {
		e.routes[r.ID] = policyOf(dbgen.GetRoutePolicyRow(r))
		e.policies[r.ID] = e.routes[r.ID]
	}
	return nil
}

// lockDefault locks the Default route FOR SHARE.
func (e *engine) lockDefault(ctx context.Context) (*routeInfo, error) {
	if e.defaultRoute != nil {
		return e.defaultRoute, nil
	}
	r, err := e.q.LockDefaultRoute(ctx, e.s.orgID)
	if err != nil {
		return nil, fmt.Errorf("lock the default route: %w", err)
	}
	e.defaultRoute = policyOf(dbgen.GetRoutePolicyRow(r))
	e.routes[r.ID], e.policies[r.ID] = e.defaultRoute, e.defaultRoute
	return e.defaultRoute, nil
}

// policy is the policy of a Route, deleted or not.
func (e *engine) policy(ctx context.Context, id int64) (*routeInfo, error) {
	if p := e.policies[id]; p != nil {
		return p, nil
	}
	r, err := e.q.GetRoutePolicy(ctx, dbgen.GetRoutePolicyParams{OrgID: e.s.orgID, ID: id})
	if err != nil {
		return nil, fmt.Errorf("read route %d: %w", id, err)
	}
	p := policyOf(r)
	e.policies[id] = p
	return p, nil
}

// policyOf is the policy of a Route as GetRoutePolicy reads it.
func policyOf(r dbgen.GetRoutePolicyRow) *routeInfo {
	return &routeInfo{ID: r.ID, PublicID: r.PublicID, IsDefault: r.IsDefault, Minimum: minimumOf(r.MinimumSeverity),
		Key: r.GroupKey, ReopenWindow: seconds(r.ReopenWindowSeconds), Grace: seconds(r.GracePeriodSeconds),
		RemovesAck: r.UrgentRiseRemovesAck, Loud: r.LoudEvents, NewAlertsRemoveAck: r.NewAlertsRemoveAck}
}

// discover finds the Alert Group of each slot in the order of C-09.FR-3: the open one, else one to reopen, else a
// new one. It runs under the counter row, which every creation and Reopen takes first, so no other transaction makes
// an Alert Group of these keys open until this one commits.
func (e *engine) discover(ctx context.Context) error {
	for _, s := range e.slots {
		if err := e.find(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// find looks up the target of a slot.
func (e *engine) find(ctx context.Context, s *slot) error {
	s.target, s.reopen = 0, false
	id, err := e.q.FindOpenGroup(ctx, dbgen.FindOpenGroupParams{OrgID: e.s.orgID, RouteID: s.route.ID,
		GroupKeySha256: s.sha})
	if err == nil {
		s.target = id
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("find the open alert group: %w", err)
	}
	id, err = e.q.FindReopenableGroup(ctx, dbgen.FindReopenableGroupParams{OrgID: e.s.orgID, RouteID: s.route.ID,
		GroupKeySha256: s.sha, Now: e.now})
	if err == nil {
		s.target, s.reopen = id, true
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("find an alert group to reopen: %w", err)
	}
	return nil
}

// lockCounter creates the Organization's counter row on first use and locks it.
func (e *engine) lockCounter(ctx context.Context) error {
	if err := e.q.EnsureCounter(ctx, e.s.orgID); err != nil {
		return fmt.Errorf("create the alert group counter: %w", err)
	}
	if _, err := e.q.LockCounter(ctx, e.s.orgID); err != nil {
		return fmt.Errorf("lock the alert group counter: %w", err)
	}
	e.counterLocked = true
	return nil
}

// lockAll locks the Alert Groups the transaction changes in id order, then checks that what it found before the
// lock still holds: an open target is still open, a target to reopen still inside its window, and every Alert
// still fires where it fired. What changed meanwhile is looked up again and locked too.
func (e *engine) lockAll(ctx context.Context) error {
	for range maxRediscoveries {
		var want []int64
		for _, s := range e.slots {
			if s.target != 0 {
				want = append(want, s.target)
			}
		}
		for _, m := range e.firing {
			want = append(want, m.GroupID)
		}
		var missing []int64
		for _, id := range want {
			if e.groups[id] == nil {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			locked, err := lock(ctx, e.q, e.s.orgID, missing)
			if err != nil {
				return err
			}
			for id, g := range locked {
				e.groups[id] = g
			}
			if err := e.loadFiring(ctx, e.alertIDs()); err != nil {
				return err
			}
		}
		stable := true
		for _, s := range e.slots {
			// A creation was decided under the counter row; an open or a reopenable target is checked now that it
			// is locked, and looked up again when a person resolved or moved it meanwhile.
			if s.target == 0 || e.valid(s) {
				continue
			}
			prev := s.target
			if err := e.find(ctx, s); err != nil {
				return err
			}
			if e.joining && (s.target == 0 || s.reopen) {
				return errNeedsCounter
			}
			if s.target != prev || (s.target != 0 && !e.valid(s)) {
				stable = false
			}
		}
		for _, m := range e.firing {
			if e.groups[m.GroupID] == nil {
				stable = false
			}
		}
		if stable && len(missing) == 0 {
			return nil
		}
	}
	return fmt.Errorf("the alert groups kept changing while grouping locked them")
}

// valid reports whether the locked target of a slot is still what the lookup found.
func (e *engine) valid(s *slot) bool {
	g := e.groups[s.target]
	if g == nil || g.RouteID != s.route.ID || !bytes.Equal(g.KeySHA, s.sha) || g.MovedFromRouteID != nil {
		return false
	}
	if s.reopen {
		return g.Status == StatusResolved && g.ReopenDeadline != nil && g.ReopenDeadline.After(e.now)
	}
	return g.Status != StatusResolved
}

// alertIDs are the Alerts the transaction knows.
func (e *engine) alertIDs() []int64 {
	ids := make([]int64, 0, len(e.alerts))
	for id := range e.alerts {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// batchOf is the batch of a locked Alert Group.
func (e *engine) batchOf(id int64) *batch {
	b := e.batches[id]
	if b == nil {
		b = &batch{members: map[int64]*membership{}}
		e.batches[id] = b
	}
	return b
}

// member adds a change of an Alert that fires in an Alert Group to that Alert Group's batch: a Continuation, an
// annotation change or a resolution (C-06.FR-3, FR-4, FR-11, FR-12). A resolution applies to the Alert Group where
// the fingerprint fires.
func (e *engine) member(c ingest.AlertChange) {
	a, m := e.alerts[c.AlertID], e.firing[c.AlertID]
	if a == nil || m == nil || e.groups[m.GroupID] == nil {
		return
	}
	b := e.batchOf(m.GroupID)
	b.members[a.ID] = m
	switch c.Kind {
	case ingest.ChangeContinued:
		b.continued = append(b.continued, a)
	case ingest.ChangeAnnotations:
		b.annotated = append(b.annotated, a)
	case ingest.ChangeResolved:
		b.resolved = append(b.resolved, resolution{alert: a, member: m, reason: c.Reason, text: c.ReasonText})
	case ingest.ChangeFired, ingest.ChangeListed:
	}
}

// apply changes the existing Alert Groups in dispatchOrder, then creates the new ones.
func (e *engine) apply(ctx context.Context) error {
	for _, s := range e.slots {
		if s.target != 0 {
			e.batchOf(s.target).slot = s
		}
	}
	targets := make([]int64, 0, len(e.batches))
	for id := range e.batches {
		targets = append(targets, id)
	}
	slices.Sort(targets)
	if err := e.lockStorms(ctx, targets); err != nil {
		return err
	}
	if err := e.loadMembers(ctx, targets); err != nil {
		return err
	}
	for _, id := range e.dispatchOrder(targets) {
		g := e.groups[id]
		policy, err := e.policy(ctx, g.RouteID)
		if err != nil {
			return err
		}
		if err := e.s.d.dispatch(ctx, e.q, g, System, &snapshotChange{e: e, b: e.batches[id], route: policy},
			&e.after); err != nil {
			return err
		}
	}
	for _, s := range e.slots {
		if s.target == 0 {
			if err := e.create(ctx, s); err != nil {
				return err
			}
		}
	}
	return nil
}

// dispatchOrder keeps id order except that a main Alert Group waits for the last of its attached Alert Groups
// changed by this Snapshot. Each must process its own Alerts while attached, so that one whose Alerts all resolve
// ends the attachment itself before the main one can detach it (C-37.FR-6, FR-7). All locks are already held.
func (e *engine) dispatchOrder(ids []int64) []int64 {
	if len(ids) < 2 {
		return ids
	}
	last := map[int64]int64{}
	for _, id := range ids {
		if m := e.groups[id].AttachedToID; m != nil && *m < id && e.batches[*m] != nil {
			last[*m] = id
		}
	}
	if len(last) == 0 {
		return ids
	}
	// Attachments are one level deep. Only a main id skipped earlier can be added after an attached one.
	ordered := ids[:0]
	for _, id := range ids {
		if _, waits := last[id]; waits {
			continue
		}
		ordered = append(ordered, id)
		if m := e.groups[id].AttachedToID; m != nil && last[*m] == id {
			ordered = append(ordered, *m)
		}
	}
	return ordered
}

// lockStorms locks the active Storm of every Route whose Alert Groups the transaction changes or creates, in Route id
// order, after the Routes and the Alert Groups and before the first dispatch (delivery's worker.go): FOR NO KEY UPDATE
// where it creates an Alert Group, whose creation updates the Storm in Enqueue (JoinStorm), FOR SHARE elsewhere, which
// Enqueue's own FOR SHARE then holds already. Taken lazily, per Alert Group in id order, two Storms could be taken in
// opposite orders by two Snapshots, or shared first and updated later while another transaction that shares the Storm
// waits for a Storm summary an earlier rendering locked. A Route without an active Storm has no row to lock: no other
// transaction can share the Storm this one may start, as it is not committed, and only a creation starts one, under
// the counter row this one holds.
func (e *engine) lockStorms(ctx context.Context, targets []int64) error {
	creates := map[int64]bool{}
	add := func(route int64, create bool) { creates[route] = creates[route] || create }
	for _, id := range targets {
		if g := e.groups[id]; g != nil {
			add(g.RouteID, false)
			// An attached Alert Group that resolves by its own Alerts makes its main Alert Group, which lock held with
			// it, record alert_group_detached and render (C-37.FR-6): its Route's Storm is shared here too. The
			// attached Alert Groups that following changes are read only once their main one changed; their Routes'
			// Storms are shared by the re-render then (schema.md §4.9).
			if g.AttachedToID != nil {
				if m := e.groups[*g.AttachedToID]; m != nil {
					add(m.RouteID, false)
				}
			}
		}
	}
	if e.source != nil {
		add(e.source.RouteID, false)
	}
	for _, s := range e.slots {
		add(s.route.ID, s.target == 0)
	}
	for _, id := range slices.Sorted(maps.Keys(creates)) {
		if creates[id] {
			if _, err := e.q.LockRouteStorm(ctx, dbgen.LockRouteStormParams{OrgID: e.s.orgID, RouteID: id}); err != nil {
				return fmt.Errorf("lock the storm of route %d: %w", id, err)
			}
			continue
		}
		if _, err := e.q.ShareRouteStorm(ctx, dbgen.ShareRouteStormParams{OrgID: e.s.orgID, RouteID: id}); err != nil {
			return fmt.Errorf("share the storm of route %d: %w", id, err)
		}
	}
	return nil
}

// loadMembers reads the Alerts firing in the Alert Groups that new Alerts join, for the Replacements.
func (e *engine) loadMembers(ctx context.Context, ids []int64) error {
	var joined []int64
	for _, id := range ids {
		if b := e.batches[id]; b.slot != nil && !b.slot.reopen {
			joined = append(joined, id)
		}
	}
	if len(joined) == 0 {
		return nil
	}
	rows, err := e.q.ListGroupFiringAlerts(ctx, dbgen.ListGroupFiringAlertsParams{OrgID: e.s.orgID,
		AlertGroupIds: joined})
	if err != nil {
		return fmt.Errorf("read the alerts firing in the alert groups: %w", err)
	}
	for _, r := range rows {
		e.members[r.AlertGroupID] = append(e.members[r.AlertGroupID], r)
	}
	return nil
}

// instanceLabels reads the Organization's Instance labels once per transaction.
func (e *engine) instanceLabels(ctx context.Context) ([]string, error) {
	if e.instanceRead {
		return e.instance, nil
	}
	labels, err := e.q.GetGroupingSettings(ctx, e.s.orgID)
	if err != nil {
		return nil, fmt.Errorf("read the grouping settings: %w", err)
	}
	e.instance, e.instanceRead = labels, true
	return labels, nil
}

// create starts a new Alert Group with the Alerts of a slot, with the next #N, as one `created` entry: its Severity
// level is the highest of its Alerts raised to its Route's Minimum severity (C-26.FR-8).
func (e *engine) create(ctx context.Context, s *slot) error {
	number, err := e.q.NextNumber(ctx, e.s.orgID)
	if err != nil {
		return fmt.Errorf("take the next alert group number: %w", err)
	}
	first := s.joins[0]
	title, fromKey := newTitle(first, s.route.Key, s.values)
	g := &Group{PublicID: publicid.New(publicid.AlertGroup), Number: number, RouteID: s.route.ID,
		KeyLabels: s.route.Key, KeyValues: s.values, KeySHA: s.sha, Title: title, TitleFromKey: fromKey,
		CommonLabels: first.Labels, CommonAnnots: first.Annotations, Severity: organization.SeverityInfo,
		CreatedAt: e.now, LastChangedAt: e.now, noTeams: true}
	if e.source != nil {
		g.FiringAgainAfterID = &e.source.ID
	}
	for _, a := range s.joins {
		g.joined(a)
		g.Severity = higher(g.Severity, a.Severity)
	}
	g.Severity = s.route.raise(g.Severity)
	g.Urgent = urgentOf(g.Severity)
	var mode dbgen.StartPresentationRow
	if e.s.capturePresentations {
		mode, err = e.q.StartPresentation(ctx, dbgen.StartPresentationParams{
			OrgID: e.s.orgID, Development: e.s.development, LiveSince: e.s.real.Now().Add(-keyring.LiveExpiry),
		})
		if err != nil {
			return fmt.Errorf("lock the presentation phase: %w", err)
		}
	}
	id, err := e.q.InsertGroup(ctx, dbgen.InsertGroupParams{OrgID: e.s.orgID, PublicID: g.PublicID,
		Number: g.Number, RouteID: g.RouteID, GroupKeyLabels: g.KeyLabels, GroupKeyValues: jsonOf(g.KeyValues),
		GroupKeySha256: g.KeySHA, Title: g.Title, TitleFromGroupKey: g.TitleFromKey, Summary: text(g.Summary),
		Description:  text(g.Description),
		CommonLabels: jsonOf(g.CommonLabels), CommonAnnotations: jsonOf(g.CommonAnnots),
		IntegrationIds: g.IntegrationIDs, SeverityLevel: string(g.Severity), Urgent: g.Urgent,
		FiringAgainAfterID: nullInt(g.FiringAgainAfterID), CreatedAt: e.now})
	if err != nil {
		return fmt.Errorf("create alert group #%d: %w", number, err)
	}
	if e.s.capturePresentations {
		if err := pinPresentation(ctx, e.q, e.s.orgID, id, mode.Legacy); err != nil {
			return err
		}
	}
	g.ID = id
	s.target = id
	e.groups[id] = g
	if err := e.s.d.dispatch(ctx, e.q, g, System, &creation{e: e, slot: s}, &e.after); err != nil {
		return err
	}
	return nil
}

// join inserts the memberships of Alerts that join g; the tails of a Grace period leave their Alert Group first, as
// an Alert fires in one Alert Group at a time.
func (e *engine) join(ctx context.Context, g *Group, alerts []*alertRow) error {
	if len(e.tails) > 0 {
		moved := dbgen.MoveMembershipsParams{OrgID: e.s.orgID, EndedAt: e.now}
		for _, a := range alerts {
			if id, ok := e.tails[a.ID]; ok {
				moved.Ids = append(moved.Ids, id)
				moved.MovedTos = append(moved.MovedTos, g.ID)
			}
		}
		if len(moved.Ids) > 0 {
			if err := e.q.MoveMemberships(ctx, moved); err != nil {
				return fmt.Errorf("move alerts into alert group #%d: %w", g.Number, err)
			}
		}
	}
	p := dbgen.InsertMembershipsParams{OrgID: e.s.orgID, JoinedAt: e.now}
	for _, a := range alerts {
		p.AlertGroupIds = append(p.AlertGroupIds, g.ID)
		p.AlertIds = append(p.AlertIds, a.ID)
		p.Episodes = append(p.Episodes, a.Episode)
		p.StartsAts = append(p.StartsAts, a.StartsAt)
		p.Annotations = append(p.Annotations, jsonOf(a.Annotations))
	}
	if err := e.q.InsertMemberships(ctx, p); err != nil {
		return fmt.Errorf("add alerts to alert group #%d: %w", g.Number, err)
	}
	g.FiringCount += int64(len(alerts))
	return nil
}

// routed is what the Sink returns: the Alert Groups it created or changed and, when Alerts of a deleted Route went to
// the Default route, that Route.
func (e *engine) routed() ingest.Routed {
	out := ingest.Routed{}
	if e.restamps {
		out.IDs, out.PublicIDs = []int64{e.defaultRoute.ID}, []string{e.defaultRoute.PublicID}
	}
	// Include changes that were not direct targets: following a main Alert Group, or recording the end
	// of an attachment on it. Each Alert Group occurs once in the transaction's registry.
	for _, g := range e.groups {
		if g.EventSeq != g.loadedEventSeq {
			out.AlertGroups = append(out.AlertGroups, g.Number)
		}
	}
	slices.Sort(out.AlertGroups)
	if len(e.after) > 0 {
		after := e.after
		out.Committed = func(ctx context.Context) { after.run(ctx) }
	}
	return out
}

// severityOf is the Severity level routing stamped, info when there is none.
func severityOf(t pgtype.Text) organization.SeverityLevel {
	if !t.Valid || t.String == "" {
		return organization.SeverityInfo
	}
	return organization.SeverityLevel(t.String)
}

// rank orders the Severity levels.
func rank(l organization.SeverityLevel) int {
	switch l {
	case organization.SeverityCritical:
		return 2
	case organization.SeverityWarning:
		return 1
	default:
		return 0
	}
}

// higher is the higher of two Severity levels.
func higher(a, b organization.SeverityLevel) organization.SeverityLevel {
	if rank(b) > rank(a) {
		return b
	}
	return a
}

// urgentOf is the urgency of an Alert Group at its Severity level: Urgent exactly when critical (C-26.FR-8), whatever
// routes.urgent and organizations.critical_is_urgent hold.
func urgentOf(level organization.SeverityLevel) bool {
	return level == organization.SeverityCritical
}

// raise is the Severity level of an Alert Group of the Route whose firing Alerts are at level: that level raised to
// the Route's Minimum severity, which never lowers it (C-26.FR-8).
func (r *routeInfo) raise(level organization.SeverityLevel) organization.SeverityLevel {
	return higher(level, r.Minimum)
}

// minimumOf is a Minimum severity as a Severity level: warning or critical, info for none.
func minimumOf(m string) organization.SeverityLevel {
	switch l := organization.SeverityLevel(m); l {
	case organization.SeverityWarning, organization.SeverityCritical:
		return l
	default:
		return organization.SeverityInfo
	}
}

// readLabels reads the labels and annotations of an Alert.
func readLabels(labels, annotations []byte, a *alertRow) error {
	if err := json.Unmarshal(labels, &a.Labels); err != nil {
		return fmt.Errorf("read the labels of alert %d: %w", a.ID, err)
	}
	if err := json.Unmarshal(annotations, &a.Annotations); err != nil {
		return fmt.Errorf("read the annotations of alert %d: %w", a.ID, err)
	}
	return nil
}

func seconds(s int64) time.Duration { return time.Duration(s) * time.Second }

// fingerprints are the fingerprints of Alerts, sorted.
func fingerprints(alerts []*alertRow) []string {
	out := make([]string, len(alerts))
	for i, a := range alerts {
		out[i] = a.Fingerprint
	}
	slices.Sort(out)
	return out
}

// conflicts are the Static label conflicts of Alerts, sorted and once each; nil without any.
func conflicts(alerts []*alertRow) []string {
	var out []string
	for _, a := range alerts {
		out = append(out, a.Conflicts...)
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, cmp.Compare)
	return slices.Compact(out)
}
