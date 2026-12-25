// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package maintenance holds the Maintenance windows of C-34: a window covers one Integration, one Route or one Team
// from its start to its end, with a reason and maintenance.urgent_passes, and is planned, active or ended by the
// business clock, read from its start and its end on every read. A window is opened from now or planned, changed,
// closed early and deleted by the rules of C-34.FR-3 within maintenance.limits (limits.go); every change is recorded in
// the Audit log with a before/after diff and announced with the live hint of its object. The package imports none of
// the domains of its objects: it reads their names and whether they exist with its own queries, and closes the windows
// of an object its domain deletes through the interface that domain declares (CloseOnDelete).
//
// The start and the end of a window are timer rows that the timer worker of any replica claims on the business clock
// (timers.go): the start leaves a work row keep_back and the end a release row in open_group_updates for the Alert
// Groups the window covers, as do an early close, a change that can only release and the deletion of its object.
//
// Lock order. A creation reads its object FOR SHARE before it inserts the window, so that the deletion of the object,
// which locks it first and then reads its windows, either sees the window or makes the creation wait and then find
// the object deleted. A change, a close, a deletion and a timer lock the window alone, FOR UPDATE; whatever queues the
// release of a window stamps its released_at under that lock first.
package maintenance

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/maintenance/dbgen"
	"github.com/muster-io/muster/internal/publicid"
)

// The Audit log actions and resource type of Maintenance windows (C-34.FR-5). Opening a window is created, its change
// and its early close are updated, and the deletion of a planned window is deleted.
const (
	ActionCreated  = "maintenance_window.created"
	ActionUpdated  = "maintenance_window.updated"
	ActionDeleted  = "maintenance_window.deleted"
	ResourceWindow = "maintenance_window"
)

// The objects a window covers, as object_type names them. Each is also the type of the live hint of its object.
const (
	ObjectIntegration = "integration"
	ObjectRoute       = "route"
	ObjectTeam        = "team"
)

// The states of a window at the business clock (C-34.FR-1).
const (
	StatePlanned = "planned"
	StateActive  = "active"
	StateEnded   = "ended"
)

// The codes of FieldError, as the API names them.
const (
	CodeOutOfRange    = "out_of_range"
	CodeUnknownID     = "unknown_id"
	CodeUnsupported   = "unsupported"
	CodeTooLong       = "too_long"
	CodeObjectBuiltin = "maintenance_object_builtin"
)

// MaxReasonLength is the longest reason, in characters.
const MaxReasonLength = 2000

// MaxActiveWindows is the most active windows the maintenance of one object names, the earliest start first.
const MaxActiveWindows = 500

var (
	// ErrNotFound is a window that does not exist in the Organization.
	ErrNotFound = errors.New("no such maintenance window")
	// ErrVersionMismatch is an If-Match that names another version of the window.
	ErrVersionMismatch = errors.New("the maintenance window changed since it was read")
	// ErrEnded is a change, a close or a deletion of a window that has ended (maintenance_window_ended).
	ErrEnded = errors.New("the maintenance window has ended")
	// ErrActive is the deletion of an active window, which is closed instead (maintenance_window_active).
	ErrActive = errors.New("the maintenance window is active: close it instead")
	// ErrNotStarted is the close of a planned window, which is deleted instead (maintenance_window_planned).
	ErrNotStarted = errors.New("the maintenance window has not started: delete it instead")
)

// FieldError is a field of a request that is not valid, at a JSON pointer of the request body, with a stable code of
// the validation-failed problem.
type FieldError struct {
	Pointer string
	Code    string
	Detail  string
}

func (e *FieldError) Error() string { return e.Pointer + ": " + e.Detail }

// Object is the Integration, Route or Team a window covers.
type Object struct {
	Type     string
	ID       int64
	PublicID string
	Name     string
}

// Actor is who opened a window: a User or a Service account, deactivated once deleted.
type Actor struct {
	Kind        string
	PublicID    string
	Name        string
	Login       string
	Deactivated bool
}

// Window is a Maintenance window as the API reads it, with its state at the business clock of the read.
type Window struct {
	ID           int64
	PublicID     string
	Object       Object
	Start        time.Time
	End          time.Time
	Reason       string
	UrgentPasses bool
	State        string
	CreatedBy    Actor
	CreatedAt    time.Time
	// ClosedAt is the early close, which set End to the same time; nil for none.
	ClosedAt *time.Time
	// KeptBackCount is the number of Alert Groups the window keeps back (alert_group_maintenance_windows).
	KeptBackCount int64
	Version       int64
}

// ObjectMaintenance is the maintenance of one object: its active windows and the Alert Groups they keep back.
type ObjectMaintenance struct {
	Windows       []Window
	KeptBackCount int64
}

// ObjectInput names the object of a window by its type and public_id.
type ObjectInput struct {
	Type string
	ID   string
}

// Input is what createMaintenanceWindow and updateMaintenanceWindow write. A nil Reason or UrgentPasses keeps the
// stored value on an update and is empty or off on a creation.
type Input struct {
	Object       ObjectInput
	Start        time.Time
	End          time.Time
	Reason       *string
	UrgentPasses *bool
}

// ListFilter selects a page of windows, the latest start first: of ObjectType, of the object ObjectID, in State at
// the business clock, after the position After; an empty filter is not applied.
type ListFilter struct {
	ObjectType string
	ObjectID   string
	State      string
	After      *Position
	Limit      int
}

// Position is the place of a window in the list: its start and its id.
type Position struct {
	Start time.Time `json:"s"`
	ID    int64     `json:"i"`
}

// Page is a page of windows; Next, the position to continue after, is nil on the last page.
type Page struct {
	Windows []Window
	Next    *Position
}

// Requester is who asks for a change and how: the actor and the Transport of the Audit log entry, and the client
// address.
type Requester struct {
	Actor     audit.Actor
	Transport audit.Transport
	Address   netip.Addr
}

// DBTX is the pool or transaction the queries run in.
type DBTX = dbgen.DBTX

// Pool is the main pool: the queries, and the transactions of a change.
type Pool interface {
	DBTX
	db.Beginner
}

// Queries are the queries of the package, with the insert of the Audit log and the live hint.
type Queries interface {
	ListWindows(ctx context.Context, arg dbgen.ListWindowsParams) ([]dbgen.ListWindowsRow, error)
	ListActiveWindows(ctx context.Context, arg dbgen.ListActiveWindowsParams) ([]dbgen.ListActiveWindowsRow, error)
	GetWindow(ctx context.Context, arg dbgen.GetWindowParams) (dbgen.GetWindowRow, error)
	LockWindow(ctx context.Context, arg dbgen.LockWindowParams) (int64, error)
	InsertWindow(ctx context.Context, arg dbgen.InsertWindowParams) error
	UpdateWindow(ctx context.Context, arg dbgen.UpdateWindowParams) error
	DeleteWindow(ctx context.Context, arg dbgen.DeleteWindowParams) error
	LockIntegration(ctx context.Context, arg dbgen.LockIntegrationParams) (dbgen.LockIntegrationRow, error)
	LockRoute(ctx context.Context, arg dbgen.LockRouteParams) (dbgen.LockRouteRow, error)
	LockTeam(ctx context.Context, arg dbgen.LockTeamParams) (dbgen.LockTeamRow, error)
	SetWindowTimer(ctx context.Context, arg dbgen.SetWindowTimerParams) error
	DeleteWindowTimers(ctx context.Context, arg dbgen.DeleteWindowTimersParams) error
	LockWindowByID(ctx context.Context, arg dbgen.LockWindowByIDParams) (dbgen.LockWindowByIDRow, error)
	ReleaseWindow(ctx context.Context, arg dbgen.ReleaseWindowParams) error
	InsertWindowUpdate(ctx context.Context, arg dbgen.InsertWindowUpdateParams) error
	NotifyWorkers(ctx context.Context, channel string) error
	LockIntegrationWindows(ctx context.Context, arg dbgen.LockIntegrationWindowsParams) ([]string, error)
	LockRouteWindows(ctx context.Context, arg dbgen.LockRouteWindowsParams) ([]string, error)
	LockTeamWindows(ctx context.Context, arg dbgen.LockTeamWindowsParams) ([]string, error)
	GetRetentionAuditLogDays(ctx context.Context, orgID int64) (int64, error)
	DeleteEndedWindows(ctx context.Context, arg dbgen.DeleteEndedWindowsParams) (int64, error)
	CountKeptBack(ctx context.Context, arg dbgen.CountKeptBackParams) (int64, error)
	audit.Store
	Notify(ctx context.Context, h db.Hint) error
}

// Store runs the queries alone, in one transaction, or in a caller's transaction tx (On): a timer's or the deletion
// of an object.
type Store interface {
	Queries
	InTx(ctx context.Context, f func(Queries) error) error
	On(tx DBTX) Queries
}

// NewStore is the Store over the main pool.
func NewStore(p Pool) Store {
	return pgStore{pgQueries: queriesOver(p), pool: p}
}

type pgQueries struct {
	*dbgen.Queries
	audit.Store
	exec DBTX
}

func queriesOver(d DBTX) pgQueries {
	return pgQueries{Queries: dbgen.New(d), Store: audit.NewStore(d), exec: d}
}

func (q pgQueries) Notify(ctx context.Context, h db.Hint) error {
	return db.NotifyHint(ctx, q.exec, h)
}

type pgStore struct {
	pgQueries
	pool Pool
}

// Window retention can cascade to timers and open group updates.
func (s pgStore) DeleteEndedWindows(ctx context.Context, arg dbgen.DeleteEndedWindowsParams) (int64, error) {
	return db.WriteOne(ctx, s.pool, func(tx pgx.Tx) (int64, error) {
		return dbgen.New(tx).DeleteEndedWindows(ctx, arg)
	})
}

func (s pgStore) InTx(ctx context.Context, f func(Queries) error) error {
	return db.Write(ctx, s.pool, func(tx pgx.Tx) error { return f(queriesOver(tx)) })
}

func (pgStore) On(tx DBTX) Queries { return queriesOver(tx) }

// Config is what a Service needs: the Organization, the Store, the Audit log writer and the business clock, which
// decides the state of the windows and dates the rows.
type Config struct {
	OrgID    int64
	Store    Store
	Audit    *audit.Writer
	Business clock.Clock
}

// Service holds the Maintenance windows of the Organization.
type Service struct {
	orgID  int64
	store  Store
	audit  *audit.Writer
	clock  clock.Clock
	limits Limits
}

// New returns the Service of the Organization in cfg, with the built-in maintenance.limits.
func New(cfg Config) *Service {
	return &Service{orgID: cfg.OrgID, store: cfg.Store, audit: cfg.Audit, clock: cfg.Business, limits: DefaultLimits}
}

// now is the business clock's now as the database stores it: in UTC, to the microsecond.
func (s *Service) now() time.Time {
	return s.clock.Now().UTC().Truncate(time.Microsecond)
}

// StateAt is the state at now of a window from start to end, closed early or not (C-34.FR-1): a closed window, whose
// end its close set to the time of the close, is ended at once.
func StateAt(start, end time.Time, closed bool, now time.Time) string {
	switch {
	case closed:
		return StateEnded
	case now.Before(start):
		return StatePlanned
	case now.Before(end):
		return StateActive
	}
	return StateEnded
}

// windowRow is a row of a window as every read gives it.
type windowRow struct {
	ID                       int64
	PublicID                 string
	ObjectType               string
	StartsAt                 time.Time
	EndsAt                   time.Time
	Reason                   string
	UrgentPasses             bool
	CreatedAt                time.Time
	ClosedAt                 pgtype.Timestamptz
	Version                  int64
	KeptBackCount            int64
	ObjectPublicID           string
	ObjectName               string
	ByUserPublicID           pgtype.Text
	ByUserName               pgtype.Text
	ByUserLogin              pgtype.Text
	ByUserStatus             pgtype.Text
	ByServiceAccountPublicID pgtype.Text
	ByServiceAccountName     pgtype.Text
	ByServiceAccountStatus   pgtype.Text
}

// windowOf is the window of r with its state at now.
func windowOf(r windowRow, now time.Time) Window {
	w := Window{ID: r.ID, PublicID: r.PublicID, Start: r.StartsAt.UTC(), End: r.EndsAt.UTC(), Reason: r.Reason,
		UrgentPasses: r.UrgentPasses, CreatedAt: r.CreatedAt.UTC(), Version: r.Version, KeptBackCount: r.KeptBackCount,
		Object: Object{Type: r.ObjectType, PublicID: r.ObjectPublicID, Name: r.ObjectName}}
	w.State = StateAt(w.Start, w.End, r.ClosedAt.Valid, now)
	if r.ClosedAt.Valid {
		closed := r.ClosedAt.Time.UTC()
		w.ClosedAt = &closed
	}
	if r.ByUserPublicID.Valid {
		w.CreatedBy = Actor{Kind: string(audit.ActorUser), PublicID: r.ByUserPublicID.String, Name: r.ByUserName.String,
			Login: r.ByUserLogin.String, Deactivated: r.ByUserStatus.String == "deleted"}
	} else {
		w.CreatedBy = Actor{Kind: string(audit.ActorServiceAccount), PublicID: r.ByServiceAccountPublicID.String,
			Name: r.ByServiceAccountName.String, Deactivated: r.ByServiceAccountStatus.String == "deleted"}
	}
	return w
}

// List lists a page of the windows, the latest start first, with their state at the business clock. A filter by an
// object that does not exist lists nothing.
func (s *Service) List(ctx context.Context, f ListFilter) (Page, error) {
	limit := min(max(f.Limit, 1), 500)
	now := s.now()
	p := dbgen.ListWindowsParams{OrgID: s.orgID, Now: now, PageSize: int32(limit) + 1}
	if f.ObjectType != "" {
		p.ObjectType = pgtype.Text{String: f.ObjectType, Valid: true}
	}
	if f.ObjectID != "" {
		objectType, id, ok := objectPublicID(f.ObjectType, f.ObjectID)
		if !ok {
			return Page{Windows: []Window{}}, nil
		}
		p.IntegrationPublicID, p.RoutePublicID, p.TeamPublicID = objectFilter(objectType, id)
	}
	if f.State != "" {
		p.State = pgtype.Text{String: f.State, Valid: true}
	}
	if f.After != nil {
		p.AfterStart = pgtype.Timestamptz{Time: f.After.Start, Valid: true}
		p.AfterID = pgtype.Int8{Int64: f.After.ID, Valid: true}
	}
	rows, err := s.store.ListWindows(ctx, p)
	if err != nil {
		return Page{}, fmt.Errorf("list the maintenance windows: %w", err)
	}
	page := Page{Windows: make([]Window, 0, min(len(rows), limit))}
	for i, r := range rows {
		if i == limit {
			last := rows[limit-1]
			page.Next = &Position{Start: last.StartsAt.UTC(), ID: last.ID}
			break
		}
		page.Windows = append(page.Windows, windowOf(windowRow(r), now))
	}
	return page, nil
}

// objectPublicID normalizes the public_id raw of an object of type objectType, or of any type when objectType is
// empty, and names its type, which the prefix of the id decides; false when it is not one.
func objectPublicID(objectType, raw string) (string, string, bool) {
	types := []string{ObjectIntegration, ObjectRoute, ObjectTeam}
	if objectType != "" {
		types = []string{objectType}
	}
	for _, t := range types {
		prefix, ok := objectPrefix(t)
		if !ok {
			continue
		}
		if id, err := publicid.Parse(prefix, raw); err == nil {
			return t, id, true
		}
	}
	return "", "", false
}

// objectFilter puts the public_id of an object of objectType in the filter parameter of its type and leaves the
// others null, so that the query resolves it in the object's own table.
func objectFilter(objectType, id string) (integration, route, team pgtype.Text) {
	v := pgtype.Text{String: id, Valid: true}
	switch objectType {
	case ObjectIntegration:
		return v, pgtype.Text{}, pgtype.Text{}
	case ObjectRoute:
		return pgtype.Text{}, v, pgtype.Text{}
	}
	return pgtype.Text{}, pgtype.Text{}, v
}

// objectPrefix is the public_id prefix of an object type.
func objectPrefix(objectType string) (publicid.Prefix, bool) {
	switch objectType {
	case ObjectIntegration:
		return publicid.Integration, true
	case ObjectRoute:
		return publicid.Route, true
	case ObjectTeam:
		return publicid.Team, true
	}
	return "", false
}

// Active is the maintenance of the object objectID of objectType: its windows active at the business clock, the
// earliest start first and at most MaxActiveWindows of them, and the Alert Groups they keep back. An object that does
// not exist has none.
func (s *Service) Active(ctx context.Context, objectType, objectID string) (ObjectMaintenance, error) {
	objectType, id, ok := objectPublicID(objectType, objectID)
	if !ok {
		return ObjectMaintenance{Windows: []Window{}}, nil
	}
	now := s.now()
	p := dbgen.ListActiveWindowsParams{OrgID: s.orgID, Now: now, PageSize: MaxActiveWindows}
	p.IntegrationPublicID, p.RoutePublicID, p.TeamPublicID = objectFilter(objectType, id)
	rows, err := s.store.ListActiveWindows(ctx, p)
	if err != nil {
		return ObjectMaintenance{}, fmt.Errorf("list the active maintenance windows of the %s %s: %w", objectType, id,
			err)
	}
	out := ObjectMaintenance{Windows: make([]Window, 0, len(rows))}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		out.Windows = append(out.Windows, windowOf(windowRow(r), now))
		ids = append(ids, r.ID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	// An Alert Group that two windows of the object keep back counts once.
	if out.KeptBackCount, err = s.store.CountKeptBack(ctx, dbgen.CountKeptBackParams{OrgID: s.orgID,
		Ids: ids}); err != nil {
		return ObjectMaintenance{}, fmt.Errorf("count the alert groups kept back by the %s %s: %w", objectType, id,
			err)
	}
	return out, nil
}

// Get reads the window publicID with its state at the business clock; an unknown one is ErrNotFound.
func (s *Service) Get(ctx context.Context, publicID string) (Window, error) {
	return s.get(ctx, s.store, publicID, s.now())
}

// get reads the window publicID with its state at now.
func (s *Service) get(ctx context.Context, q Queries, publicID string, now time.Time) (Window, error) {
	id, err := publicid.Parse(publicid.MaintenanceWindow, publicID)
	if err != nil {
		return Window{}, ErrNotFound
	}
	r, err := q.GetWindow(ctx, dbgen.GetWindowParams{OrgID: s.orgID, PublicID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return Window{}, ErrNotFound
	}
	if err != nil {
		return Window{}, fmt.Errorf("read the maintenance window %s: %w", id, err)
	}
	return windowOf(windowRow(r), now), nil
}

// lock locks the window publicID for a change and reads it with its state at the business clock's now, which it
// returns; now is taken once the lock is held, so that a request that waited for a concurrent change judges the window
// at the time it got it. A non-nil version must be its current one.
func (s *Service) lock(ctx context.Context, q Queries, publicID string, version *int64) (Window, time.Time, error) {
	id, err := publicid.Parse(publicid.MaintenanceWindow, publicID)
	if err != nil {
		return Window{}, time.Time{}, ErrNotFound
	}
	if _, err := q.LockWindow(ctx, dbgen.LockWindowParams{OrgID: s.orgID, PublicID: id}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Window{}, time.Time{}, ErrNotFound
		}
		return Window{}, time.Time{}, fmt.Errorf("lock the maintenance window %s: %w", id, err)
	}
	now := s.now()
	w, err := s.get(ctx, q, id, now)
	if err != nil {
		return Window{}, time.Time{}, err
	}
	if version != nil && *version != w.Version {
		return Window{}, time.Time{}, ErrVersionMismatch
	}
	return w, now, nil
}

// checkReason refuses a reason that is too long.
func checkReason(reason *string) error {
	if reason != nil && utf8.RuneCountInString(*reason) > MaxReasonLength {
		return &FieldError{Pointer: "/reason", Code: CodeTooLong,
			Detail: fmt.Sprintf("The reason is longer than %d characters.", MaxReasonLength)}
	}
	return nil
}

// lockObject reads the object of a new window FOR SHARE: an Integration, a Route or a Team of the Organization that is
// not deleted, or an unknown_id FieldError at /object/id; the built-in "Muster" Integration is a
// maintenance_object_builtin FieldError there, so that Muster's own health is never kept back (C-34.FR-3).
func (s *Service) lockObject(ctx context.Context, q Queries, in ObjectInput) (Object, error) {
	unknown := &FieldError{Pointer: "/object/id", Code: CodeUnknownID, Detail: "No such " + objectWord(in.Type) + "."}
	_, id, ok := objectPublicID(in.Type, in.ID)
	if !ok {
		return Object{}, unknown
	}
	var (
		o       = Object{Type: in.Type}
		builtin bool
		err     error
	)
	switch in.Type {
	case ObjectIntegration:
		var r dbgen.LockIntegrationRow
		r, err = q.LockIntegration(ctx, dbgen.LockIntegrationParams{OrgID: s.orgID, PublicID: id})
		o.ID, o.PublicID, o.Name, builtin = r.ID, r.PublicID, r.Name, r.Builtin
	case ObjectRoute:
		var r dbgen.LockRouteRow
		r, err = q.LockRoute(ctx, dbgen.LockRouteParams{OrgID: s.orgID, PublicID: id})
		o.ID, o.PublicID, o.Name = r.ID, r.PublicID, r.Name
	default:
		var r dbgen.LockTeamRow
		r, err = q.LockTeam(ctx, dbgen.LockTeamParams{OrgID: s.orgID, PublicID: id})
		o.ID, o.PublicID, o.Name = r.ID, r.PublicID, r.Name
	}
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Object{}, unknown
	case err != nil:
		return Object{}, fmt.Errorf("read the %s %s: %w", in.Type, id, err)
	case builtin:
		return Object{}, &FieldError{Pointer: "/object/id", Code: CodeObjectBuiltin,
			Detail: "The built-in Muster Integration cannot have a Maintenance window: Muster's own health is never " +
				"kept back."}
	}
	return o, nil
}

// objectWord names an object type in a detail.
func objectWord(objectType string) string {
	switch objectType {
	case ObjectIntegration:
		return "Integration"
	case ObjectRoute:
		return "Route"
	}
	return "Team"
}

// createdBy are the columns of the maker of a window: the User, else the Service account.
func createdBy(a audit.Actor) (pgtype.Int8, pgtype.Int8, error) {
	switch a.Kind {
	case audit.ActorUser:
		return pgtype.Int8{Int64: a.ID, Valid: true}, pgtype.Int8{}, nil
	case audit.ActorServiceAccount:
		return pgtype.Int8{}, pgtype.Int8{Int64: a.ID, Valid: true}, nil
	case audit.ActorSystem, audit.ActorBootstrap, audit.ActorCLI:
	}
	return pgtype.Int8{}, pgtype.Int8{}, fmt.Errorf("a maintenance window is opened by a user or a service account, "+
		"not by the actor %s", a.Kind)
}

// objectColumns are the object columns of a window: exactly the one of its type.
func objectColumns(o Object) (integration, route, team pgtype.Int8) {
	id := pgtype.Int8{Int64: o.ID, Valid: true}
	switch o.Type {
	case ObjectIntegration:
		return id, pgtype.Int8{}, pgtype.Int8{}
	case ObjectRoute:
		return pgtype.Int8{}, id, pgtype.Int8{}
	}
	return pgtype.Int8{}, pgtype.Int8{}, id
}

// Create opens a window from now or plans one (C-34.FR-1, FR-3): a start no earlier than StartGrace before the
// business clock's now opens it now, at the second it was opened; a later one plans it. Its object, its span and its
// reason are checked first, each refusal a FieldError at its field. The timers of its start and its end are set in the
// same transaction, the start of a window opened from now due at once.
func (s *Service) Create(ctx context.Context, r Requester, in Input) (Window, error) {
	if err := checkReason(in.Reason); err != nil {
		return Window{}, err
	}
	byUser, bySA, err := createdBy(r.Actor)
	if err != nil {
		return Window{}, err
	}
	var created Window
	err = s.store.InTx(ctx, func(q Queries) error {
		o, err := s.lockObject(ctx, q, in.Object)
		if err != nil {
			return err
		}
		now := s.now()
		start, err := s.limits.start(in.Start.UTC().Truncate(time.Microsecond), now)
		if err != nil {
			return err
		}
		end := in.End.UTC().Truncate(time.Microsecond)
		if err := s.limits.end(start, end, now); err != nil {
			return err
		}
		var reason string
		if in.Reason != nil {
			reason = *in.Reason
		}
		urgent := in.UrgentPasses != nil && *in.UrgentPasses
		integration, route, team := objectColumns(o)
		id := publicid.New(publicid.MaintenanceWindow)
		if err := q.InsertWindow(ctx, dbgen.InsertWindowParams{OrgID: s.orgID, PublicID: id, ObjectType: o.Type,
			IntegrationID: integration, RouteID: route, TeamID: team, StartsAt: start, EndsAt: end, Reason: reason,
			UrgentPasses: urgent, CreatedByUserID: byUser, CreatedByServiceAccountID: bySA,
			Now: now}); err != nil {
			return fmt.Errorf("create the maintenance window: %w", err)
		}
		if created, err = s.get(ctx, q, id, now); err != nil {
			return err
		}
		if err := s.setTimers(ctx, q, created, true, now); err != nil {
			return err
		}
		return s.record(ctx, q, r, ActionCreated, created, audit.Created(viewOf(created)))
	})
	if err != nil {
		return Window{}, err
	}
	return created, nil
}

// Update changes the window publicID (C-34.FR-3); a non-nil version must be its current one (If-Match). A planned
// window changes in every field but its object, by the rules of a creation; an active one changes only its end, its
// reason and urgent_passes, so a different start is an unsupported FieldError at /start; an ended one is ErrEnded. The
// object never changes: another one is an unsupported FieldError at /object. A change that changes nothing writes
// nothing and keeps the version. A change of the span moves the timers in the same transaction, both of a planned
// window and the end of an active one. An active window whose urgent_passes is turned on, a change that can only
// release, or whose end moves, which the Root messages of the Alert Groups it keeps back show, queues a release row
// with the cause window_changed under its lock (C-34.FR-9, FR-11, FR-16). Its batches release only the Urgent Alert
// Groups that every window keeping them back lets through, none for a moved end, which stays later than now; they leave
// an Alert Group that another window stopped keeping back to the release row of that window, and render the others
// again (internal/groups).
func (s *Service) Update(ctx context.Context, r Requester, publicID string, version *int64, in Input) (Window,
	error) {
	if err := checkReason(in.Reason); err != nil {
		return Window{}, err
	}
	var updated Window
	err := s.store.InTx(ctx, func(q Queries) error {
		before, now, err := s.lock(ctx, q, publicID, version)
		if err != nil {
			return err
		}
		if before.State == StateEnded {
			return ErrEnded
		}
		if err := sameObject(before.Object, in.Object); err != nil {
			return err
		}
		next := before
		start, end := in.Start.UTC().Truncate(time.Microsecond), in.End.UTC().Truncate(time.Microsecond)
		if before.State == StateActive {
			if !start.Equal(before.Start) {
				return &FieldError{Pointer: "/start", Code: CodeUnsupported,
					Detail: "The Maintenance window is active: only its end, its reason and whether it lets Urgent " +
						"Alert Groups through may change."}
			}
		} else if start, err = s.limits.start(start, now); err != nil {
			return err
		}
		if err := s.limits.end(start, end, now); err != nil {
			return err
		}
		next.Start, next.End = start, end
		if in.Reason != nil {
			next.Reason = *in.Reason
		}
		if in.UrgentPasses != nil {
			next.UrgentPasses = *in.UrgentPasses
		}
		if len(audit.Diff(viewOf(before), viewOf(next))) == 0 {
			updated = before
			return nil
		}
		if updated, err = s.write(ctx, q, before, next, now); err != nil {
			return err
		}
		if !updated.Start.Equal(before.Start) || !updated.End.Equal(before.End) {
			if err := s.setTimers(ctx, q, updated, before.State == StatePlanned, now); err != nil {
				return err
			}
		}
		if before.State == StateActive && (!updated.End.Equal(before.End) ||
			(!before.UrgentPasses && updated.UrgentPasses)) {
			if err := s.queue(ctx, q, updated.ID, UpdateRelease, CauseChanged, now); err != nil {
				return err
			}
		}
		return s.record(ctx, q, r, ActionUpdated, updated, audit.Diff(viewOf(before), viewOf(updated)))
	})
	if err != nil {
		return Window{}, err
	}
	return updated, nil
}

// sameObject refuses an input that names another object than the window's: the object of a window never changes.
func sameObject(o Object, in ObjectInput) error {
	if in.Type != o.Type {
		return &FieldError{Pointer: "/object/type", Code: CodeUnsupported,
			Detail: "The object of a Maintenance window never changes: open a new window for another one."}
	}
	if _, id, ok := objectPublicID(in.Type, in.ID); !ok || id != o.PublicID {
		return &FieldError{Pointer: "/object/id", Code: CodeUnsupported,
			Detail: "The object of a Maintenance window never changes: open a new window for another one."}
	}
	return nil
}

// End closes the active window publicID early (C-34.FR-3): its end and its closed_at become the business clock's
// now, so it reads ended at once; under its lock its released_at is stamped, its timers are removed and a release row
// with the cause window_closed is queued (C-34.FR-16). A planned window is ErrNotStarted and an ended one ErrEnded.
func (s *Service) End(ctx context.Context, r Requester, publicID string) (Window, error) {
	var closed Window
	err := s.store.InTx(ctx, func(q Queries) error {
		before, now, err := s.lock(ctx, q, publicID, nil)
		if err != nil {
			return err
		}
		switch before.State {
		case StatePlanned:
			return ErrNotStarted
		case StateEnded:
			return ErrEnded
		}
		if closed, err = s.closeEarly(ctx, q, before, now, CauseClosed); err != nil {
			return err
		}
		return s.record(ctx, q, r, ActionUpdated, closed, audit.Diff(viewOf(before), viewOf(closed)))
	})
	if err != nil {
		return Window{}, err
	}
	return closed, nil
}

// Delete deletes the planned window publicID (C-34.FR-3); a non-nil version must be its current one. An active window
// is ErrActive, since it is closed and never deleted, so that the Alert Groups it kept back keep a window to name; an
// ended one is ErrEnded. Its timers go with it (ON DELETE CASCADE).
func (s *Service) Delete(ctx context.Context, r Requester, publicID string, version *int64) error {
	return s.store.InTx(ctx, func(q Queries) error {
		before, _, err := s.lock(ctx, q, publicID, version)
		if err != nil {
			return err
		}
		switch before.State {
		case StateActive:
			return ErrActive
		case StateEnded:
			return ErrEnded
		}
		if err := q.DeleteWindow(ctx, dbgen.DeleteWindowParams{OrgID: s.orgID, ID: before.ID}); err != nil {
			return fmt.Errorf("delete the maintenance window %s: %w", before.PublicID, err)
		}
		return s.record(ctx, q, r, ActionDeleted, before, deleted(viewOf(before)))
	})
}

// write stores next over the window before and reads it again.
func (s *Service) write(ctx context.Context, q Queries, before, next Window, now time.Time) (Window, error) {
	var closedAt pgtype.Timestamptz
	if next.ClosedAt != nil {
		closedAt = pgtype.Timestamptz{Time: *next.ClosedAt, Valid: true}
	}
	if err := q.UpdateWindow(ctx, dbgen.UpdateWindowParams{OrgID: s.orgID, ID: before.ID, StartsAt: next.Start,
		EndsAt: next.End, Reason: next.Reason, UrgentPasses: next.UrgentPasses, ClosedAt: closedAt,
		Now: now}); err != nil {
		return Window{}, fmt.Errorf("update the maintenance window %s: %w", before.PublicID, err)
	}
	return s.get(ctx, q, before.PublicID, now)
}

// record records a change of a window in the Audit log, with its object in the details, and announces its object
// with the object's live hint, whose page shows its windows.
func (s *Service) record(ctx context.Context, q Queries, r Requester, action string, w Window,
	diff []audit.Change) error {
	if err := s.audit.Record(ctx, q, audit.Entry{OrgID: s.orgID, Actor: r.Actor, Transport: r.Transport,
		Action: action, Resource: audit.Resource{Type: ResourceWindow, PublicID: w.PublicID, Name: w.Object.Name},
		Diff: diff, SourceAddress: r.Address, Details: map[string]any{"object_type": w.Object.Type,
			"object_id": w.Object.PublicID, "object_name": w.Object.Name}}); err != nil {
		return err
	}
	return q.Notify(ctx, db.Hint{OrgID: s.orgID, Type: w.Object.Type, ID: w.Object.PublicID})
}

// view is a window as its Audit log diff shows it.
type view struct {
	Object       objectView `json:"object"`
	Start        time.Time  `json:"start"`
	End          time.Time  `json:"end"`
	Reason       string     `json:"reason"`
	UrgentPasses bool       `json:"urgent_passes"`
	ClosedAt     *time.Time `json:"closed_at"`
}

// objectView is the object of a window in its Audit log diff.
type objectView struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

func viewOf(w Window) view {
	return view{Object: objectView{Type: w.Object.Type, ID: w.Object.PublicID}, Start: w.Start, End: w.End,
		Reason: w.Reason, UrgentPasses: w.UrgentPasses, ClosedAt: w.ClosedAt}
}

// deleted is the diff of a deletion: each value before, none after.
func deleted[T any](before T) []audit.Change {
	out := audit.Created(before)
	for i := range out {
		out[i].Before, out[i].After = out[i].After, nil
	}
	return out
}
