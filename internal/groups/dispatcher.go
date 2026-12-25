// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package groups is the Alert Group lifecycle (C-09, ADR-0003, ADR-0004, ADR-0016): grouping of newly firing Alerts,
// the state machine with its system transitions, the Timeline with the lifecycle events, and the reads of one Alert
// Group. Every change of an Alert Group passes through the dispatcher; only this package writes alert_groups,
// alert_group_alerts, alert_group_teams, alert_group_assignees, timeline_entries, notes and alert_group_counters
// (lint 2).
package groups

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/logging"
	msg "github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/routing"
)

// Status is the status of an Alert Group (C-09.FR-1).
type Status string

// The four statuses of ADR-0004.
const (
	StatusFiring       Status = "firing"
	StatusAcknowledged Status = "acknowledged"
	StatusSnoozed      Status = "snoozed"
	StatusResolved     Status = "resolved"
)

// The kinds of who resolved an Alert Group.
const (
	ResolvedByUser   = "user"
	ResolvedBySystem = "system"
)

// The timer kinds of this capability.
const (
	TimerReopenWindowEnd = "reopen_window_end"
	TimerGracePeriodEnd  = "grace_period_end"
	TimerSnoozeEnd       = "snooze_end"
)

// TimersChannel is the LISTEN/NOTIFY channel that wakes the timer workers of every replica when a timer is set.
const TimersChannel = "muster_timers"

var (
	// ErrNotFound is an Alert Group that does not exist in the Organization.
	ErrNotFound = errors.New("no such alert group")
	// ErrRouteNotFound is a Route that does not exist in the Organization or is deleted.
	ErrRouteNotFound = errors.New("no such route")
	// ErrDefaultRoute is a move of the Default route's own Alert Groups.
	ErrDefaultRoute = errors.New("the default route has no alert groups to move")
)

// Queries are the queries of the package, with the insert of the Audit log.
type Queries interface {
	presentationQueries
	GetGroupingSettings(ctx context.Context, orgID int64) ([]string, error)
	ListChangedAlerts(ctx context.Context, arg dbgen.ListChangedAlertsParams) ([]dbgen.ListChangedAlertsRow, error)
	ListFiringMemberships(ctx context.Context, arg dbgen.ListFiringMembershipsParams) (
		[]dbgen.ListFiringMembershipsRow, error)
	LockRoutes(ctx context.Context, arg dbgen.LockRoutesParams) ([]dbgen.LockRoutesRow, error)
	LockDefaultRoute(ctx context.Context, orgID int64) (dbgen.LockDefaultRouteRow, error)
	GetRoutePolicy(ctx context.Context, arg dbgen.GetRoutePolicyParams) (dbgen.GetRoutePolicyRow, error)
	FindOpenGroup(ctx context.Context, arg dbgen.FindOpenGroupParams) (int64, error)
	FindReopenableGroup(ctx context.Context, arg dbgen.FindReopenableGroupParams) (int64, error)
	PeekGroup(ctx context.Context, arg dbgen.PeekGroupParams) (dbgen.PeekGroupRow, error)
	LockGroups(ctx context.Context, arg dbgen.LockGroupsParams) ([]dbgen.LockGroupsRow, error)
	EnsureCounter(ctx context.Context, orgID int64) error
	LockCounter(ctx context.Context, orgID int64) (int64, error)
	LockRouteStorm(ctx context.Context, arg dbgen.LockRouteStormParams) ([]int64, error)
	ShareRouteStorm(ctx context.Context, arg dbgen.ShareRouteStormParams) ([]int64, error)
	SavepointGrouping(ctx context.Context) error
	RollbackGrouping(ctx context.Context) error
	NextNumber(ctx context.Context, orgID int64) (int64, error)
	InsertGroup(ctx context.Context, arg dbgen.InsertGroupParams) (int64, error)
	SaveGroup(ctx context.Context, arg dbgen.SaveGroupParams) error
	IsActiveUser(ctx context.Context, arg dbgen.IsActiveUserParams) (bool, error)
	LockActiveUser(ctx context.Context, arg dbgen.LockActiveUserParams) ([]int64, error)
	ShareUser(ctx context.Context, arg dbgen.ShareUserParams) ([]int64, error)
	ShareServiceAccount(ctx context.Context, arg dbgen.ShareServiceAccountParams) ([]int64, error)
	ShareTeamEvaluation(ctx context.Context, arg dbgen.ShareTeamEvaluationParams) error
	GetUserTimeZone(ctx context.Context, arg dbgen.GetUserTimeZoneParams) (string, error)
	InsertMemberships(ctx context.Context, arg dbgen.InsertMembershipsParams) error
	ResolveMemberships(ctx context.Context, arg dbgen.ResolveMembershipsParams) error
	MoveMemberships(ctx context.Context, arg dbgen.MoveMembershipsParams) error
	UpdateMemberships(ctx context.Context, arg dbgen.UpdateMembershipsParams) error
	ListGroupFiringAlerts(ctx context.Context, arg dbgen.ListGroupFiringAlertsParams) (
		[]dbgen.ListGroupFiringAlertsRow, error)
	InsertTimelineEntry(ctx context.Context, arg dbgen.InsertTimelineEntryParams) error
	InsertNote(ctx context.Context, arg dbgen.InsertNoteParams) error
	ListJoinedDuringSnooze(ctx context.Context, arg dbgen.ListJoinedDuringSnoozeParams) ([]dbgen.ListJoinedDuringSnoozeRow, error)
	ListOwnedGroups(ctx context.Context, arg dbgen.ListOwnedGroupsParams) ([]int64, error)
	ListOpenGroupIDs(ctx context.Context, orgID int64) ([]int64, error)
	InsertDowntimeEntries(ctx context.Context, arg dbgen.InsertDowntimeEntriesParams) error
	GetTimerPolicy(ctx context.Context, arg dbgen.GetTimerPolicyParams) (dbgen.GetTimerPolicyRow, error)
	GetGroupTimer(ctx context.Context, arg dbgen.GetGroupTimerParams) (time.Time, error)
	GetLastReminderSeq(ctx context.Context, arg dbgen.GetLastReminderSeqParams) (int64, error)
	UpsertTimer(ctx context.Context, arg dbgen.UpsertTimerParams) error
	DeleteTimer(ctx context.Context, arg dbgen.DeleteTimerParams) error
	NotifyTimers(ctx context.Context, channel string) error
	LockRouteForMove(ctx context.Context, arg dbgen.LockRouteForMoveParams) (dbgen.LockRouteForMoveRow, error)
	ListOpenGroupsOfRoute(ctx context.Context, arg dbgen.ListOpenGroupsOfRouteParams) ([]int64, error)
	GetGroupRef(ctx context.Context, arg dbgen.GetGroupRefParams) (dbgen.GetGroupRefRow, error)
	GetSnapshotReceivedAt(ctx context.Context, arg dbgen.GetSnapshotReceivedAtParams) (time.Time, error)
	ListAlertTeams(ctx context.Context, arg dbgen.ListAlertTeamsParams) ([]dbgen.ListAlertTeamsRow, error)
	AddGroupTeams(ctx context.Context, arg dbgen.AddGroupTeamsParams) ([]int64, error)
	AddUnknownTeamValues(ctx context.Context, arg dbgen.AddUnknownTeamValuesParams) ([]string, error)
	ShareRouteMembership(ctx context.Context, arg dbgen.ShareRouteMembershipParams) error
	GetRouteDeliverToTeams(ctx context.Context, arg dbgen.GetRouteDeliverToTeamsParams) (bool, error)
	ListGroupTeamIDs(ctx context.Context, arg dbgen.ListGroupTeamIDsParams) ([]int64, error)
	ShareTeamMembership(ctx context.Context, arg dbgen.ShareTeamMembershipParams) error
	ListGroupsTeamIDs(ctx context.Context, arg dbgen.ListGroupsTeamIDsParams) ([]dbgen.ListGroupsTeamIDsRow, error)
	ListReachEntries(ctx context.Context, arg dbgen.ListReachEntriesParams) ([]dbgen.ListReachEntriesRow, error)
	SetChainGeneration(ctx context.Context, arg dbgen.SetChainGenerationParams) error
	attachQueries
	pageQueries
	assigneeQueries
	// Notify sends a live-update hint once the transaction commits.
	Notify(ctx context.Context, h db.Hint) error
	// DB is the connection or transaction the queries run on, which the re-render step writes through.
	DB() DBTX
	readQueries
	listQueries
	statisticsQueries
	retentionQueries
	updateQueries
	maintenanceQueries
	audit.Store
}

// Store runs the queries alone or in one transaction.
type Store interface {
	Queries
	InTx(ctx context.Context, f func(Queries) error) error
	// CustomPlans are the queries over a connection that plans each statement with its parameters, for the list,
	// whose optional filters a generic plan of a prepared statement could not use the indexes of.
	CustomPlans() Queries
	// ListSnapshot reads all batches of one page with the same snapshot and custom plans.
	ListSnapshot(ctx context.Context, read func(Store) error) error
}

// NewStore is the Store over the main pool.
func NewStore(pool *pgxpool.Pool) Store {
	return pgStore{Queries: newQueries(pool), pool: pool, custom: newQueries(customPlans{db: pool})}
}

type pgQueries struct {
	*dbgen.Queries
	audit.Store
	exec dbgen.DBTX
}

// newQueries are the queries over a pool or a transaction.
func newQueries(d dbgen.DBTX) Queries {
	return pgQueries{Queries: dbgen.New(d), Store: audit.NewStore(d), exec: d}
}

func (q pgQueries) DB() DBTX { return q.exec }

func (q pgQueries) Notify(ctx context.Context, h db.Hint) error {
	return db.NotifyHint(ctx, q.exec, h)
}

type pgStore struct {
	Queries
	pool   *pgxpool.Pool
	custom Queries
}

func (s pgStore) DeleteExpiredGroups(ctx context.Context, arg dbgen.DeleteExpiredGroupsParams) (int64, error) {
	return db.WriteOne(ctx, s.pool, func(tx pgx.Tx) (int64, error) {
		return dbgen.New(tx).DeleteExpiredGroups(ctx, arg)
	})
}

func (s pgStore) InTx(ctx context.Context, f func(Queries) error) error {
	return db.Write(ctx, s.pool, func(tx pgx.Tx) error { return f(newQueries(tx)) })
}

func (s pgStore) CustomPlans() Queries { return s.custom }

func (s pgStore) ListSnapshot(ctx context.Context, read func(Store) error) error {
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	return pgx.BeginTxFunc(ctx, s.pool, opts, func(tx pgx.Tx) error {
		s.Queries = newQueries(customPlans{db: tx})
		s.custom = s.Queries
		return read(s)
	})
}

// customPlans runs the statements of a pool as unnamed statements, which PostgreSQL plans with the parameters they
// are bound to, instead of the cached prepared statements whose generic plan ignores them: pgx takes a QueryExecMode
// as the first argument.
type customPlans struct {
	db dbgen.DBTX
}

func (c customPlans) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return c.db.Exec(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
}

func (c customPlans) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return c.db.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
}

func (c customPlans) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return c.db.QueryRow(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
}

// Actor is who changes an Alert Group and through which Transport. System transitions are made by Muster itself
// with the Transport system; a Command by a User or a Service account, named in Person with the token it used, from
// the client Address.
type Actor struct {
	Kind      audit.ActorKind
	Transport audit.Transport
	Person    audit.Actor
	Address   netip.Addr
	// Gateway is the Connection of the Notification gateway of the call a Command through the Transport gateway came
	// from, written to gateway_connection_id of its status entry; 0 for none.
	Gateway int64
}

// System is Muster as the actor of a system transition.
var System = Actor{Kind: audit.ActorSystem, Transport: audit.TransportSystem}

// Prior is the status an Alert Group returns to when it reopens within its Reopen window (C-09.FR-4).
type Prior struct {
	Status                  Status
	OwnerUserID             *int64
	SnoozeUntil             *time.Time
	SnoozeNoEnd             bool
	SnoozedWhileUrgent      bool
	SnoozedByUserID         *int64
	SnoozedByServiceAccount *int64
}

// Group is the working state of one alert_groups row while a transaction holds its lock.
type Group struct {
	ID       int64
	PublicID string
	Number   int64
	RouteID  int64
	// MovedFromRouteID is the deleted Route of an Alert Group moved to the Default route.
	MovedFromRouteID *int64
	KeyLabels        []string
	KeyValues        map[string]string
	KeySHA           []byte
	Title            string
	TitleFromKey     bool
	Summary          *string
	Description      *string
	CommonLabels     map[string]string
	CommonAnnots     map[string]string
	IntegrationIDs   []int64
	Status           Status
	Severity         organization.SeverityLevel
	Urgent           bool

	OwnerUserID         *int64
	AcknowledgedAt      *time.Time
	FirstAcknowledgedAt *time.Time
	// FirstAcknowledgedBy is the User of the first acknowledgement, set with FirstAcknowledgedAt (C-09.FR-27); nil
	// when a replica of an earlier version made it, or before the Timeline it was filled from was kept.
	FirstAcknowledgedBy     *int64
	SnoozeUntil             *time.Time
	SnoozeNoEnd             bool
	SnoozedWhileUrgent      bool
	SnoozedByUserID         *int64
	SnoozedByServiceAccount *int64

	FiringCount, ResolvedCount, ReopenCount int64

	ResolvedAt               *time.Time
	ResolvedByKind           *string
	ResolvedByUserID         *int64
	ResolvedByServiceAccount *int64
	ResolveReason            *string
	ResolveReasonText        *string

	ReopenDeadline     *time.Time
	Prior              *Prior
	GraceDeadline      *time.Time
	FiringAgainAfterID *int64

	EventSeq       int64
	loadedEventSeq int64 // EventSeq at the first lock, zero for a creation (engine.routed)
	CreatedAt      time.Time
	LastChangedAt  time.Time

	// FirstPublishedAt is the first Publication, where the ack timeout starts (C-17.FR-1); AckTimeoutStartedAt and
	// AckTimeoutNoticesSent the ack timeout that runs and its notices sent; Unclaimed is set after its last notice.
	FirstPublishedAt      *time.Time
	AckTimeoutStartedAt   *time.Time
	AckTimeoutNoticesSent int64
	Unclaimed             bool
	// RemindersSent, RemindersUnanswered and LastReminderAt are the Reminders of the acknowledgement, and
	// OwnerAnsweredAt when its Owner last answered one (C-17.FR-4, FR-5); RemindersSent counts those of the schedule
	// that came due while Maintenance windows kept it back too, which were not sent (C-34.FR-15).
	RemindersSent       int64
	RemindersUnanswered int64
	LastReminderAt      *time.Time
	OwnerAnsweredAt     *time.Time
	// ChainGeneration is the current start of its Escalation chains, raised by each start and start-over, 0 before the
	// first (C-32.FR-5).
	ChainGeneration int64
	// KeptBack says that Maintenance windows keep the Alert Group back (C-34.FR-6 to FR-9); the windows are the rows of
	// alert_group_maintenance_windows (maintenance.go).
	KeptBack bool
	// AttachedToID is the main Alert Group it is attached to, nil while it lives on its own (C-37.FR-1, attach.go);
	// ResolvedWithID the main Alert Group whose resolve by a person resolved it, nil otherwise (C-37.FR-6, follow.go).
	AttachedToID   *int64
	ResolvedWithID *int64

	// noTeams says that the Alert Group has no Team without reading them: this transaction created it, and no Team
	// joined it since (joinTeams). An Alert Group read from the database has it unset.
	noTeams bool
	// createdKeptBack says that this transaction created the Alert Group kept back (keepBackAfter), which SaveGroup
	// records in alert_groups.created_kept_back and never clears, so that it counts toward no Storm of its Route, even
	// once released (C-34.FR-12, C-11.FR-6). An Alert Group read from the database has it unset.
	createdKeptBack bool
}

// groupOf reads a locked row.
func groupOf(r dbgen.LockGroupsRow) (*Group, error) {
	g := &Group{
		ID: r.ID, PublicID: r.PublicID, Number: r.Number, RouteID: r.RouteID, MovedFromRouteID: int8Of(r.MovedFromRouteID),
		KeyLabels: r.GroupKeyLabels, KeySHA: r.GroupKeySha256, Title: r.Title, TitleFromKey: r.TitleFromGroupKey,
		Summary: textOf(r.Summary), Description: textOf(r.Description), IntegrationIDs: r.IntegrationIds, Status: Status(r.Status),
		Severity: organization.SeverityLevel(r.SeverityLevel), Urgent: r.Urgent, OwnerUserID: int8Of(r.OwnerUserID),
		AcknowledgedAt: timeOf(r.AcknowledgedAt), SnoozeUntil: timeOf(r.SnoozeUntil), SnoozeNoEnd: r.SnoozeNoEnd,
		SnoozedWhileUrgent: r.SnoozedWhileUrgent, SnoozedByUserID: int8Of(r.SnoozedByUserID),
		SnoozedByServiceAccount: int8Of(r.SnoozedByServiceAccountID), FiringCount: r.FiringAlertCount,
		ResolvedCount: r.ResolvedAlertCount, ReopenCount: r.ReopenCount, ResolvedAt: timeOf(r.ResolvedAt),
		ResolvedByKind: textOf(r.ResolvedByKind), ResolvedByUserID: int8Of(r.ResolvedByUserID),
		ResolvedByServiceAccount: int8Of(r.ResolvedByServiceAccountID), ResolveReason: textOf(r.ResolveReason),
		ResolveReasonText: textOf(r.ResolveReasonText), ReopenDeadline: timeOf(r.ReopenDeadline),
		GraceDeadline: timeOf(r.GraceDeadline), FiringAgainAfterID: int8Of(r.FiringAgainAfterID),
		EventSeq: r.EventSeq, loadedEventSeq: r.EventSeq, CreatedAt: r.CreatedAt, LastChangedAt: r.LastChangedAt,
		FirstAcknowledgedAt: timeOf(r.FirstAcknowledgedAt), FirstAcknowledgedBy: int8Of(r.FirstAcknowledgedByUserID),
		FirstPublishedAt: timeOf(r.FirstPublishedAt), AckTimeoutStartedAt: timeOf(r.AckTimeoutStartedAt),
		AckTimeoutNoticesSent: r.AckTimeoutNoticesSent,
		Unclaimed:             r.Unclaimed, RemindersSent: r.RemindersSent, RemindersUnanswered: r.RemindersUnanswered,
		LastReminderAt: timeOf(r.LastReminderAt), OwnerAnsweredAt: timeOf(r.OwnerAnsweredAt),
		ChainGeneration: r.ChainGeneration, KeptBack: r.KeptBack, AttachedToID: int8Of(r.AttachedToID),
		ResolvedWithID: int8Of(r.ResolvedWithID),
	}
	if r.PriorStatus.Valid {
		g.Prior = &Prior{Status: Status(r.PriorStatus.String), OwnerUserID: int8Of(r.PriorOwnerUserID),
			SnoozeUntil: timeOf(r.PriorSnoozeUntil), SnoozeNoEnd: r.PriorSnoozeNoEnd.Bool,
			SnoozedWhileUrgent: r.PriorSnoozedWhileUrgent.Bool, SnoozedByUserID: int8Of(r.PriorSnoozedByUserID),
			SnoozedByServiceAccount: int8Of(r.PriorSnoozedByServiceAccountID)}
	}
	for _, f := range []struct {
		raw  []byte
		into *map[string]string
	}{{r.GroupKeyValues, &g.KeyValues}, {r.CommonLabels, &g.CommonLabels}, {r.CommonAnnotations, &g.CommonAnnots}} {
		if err := json.Unmarshal(f.raw, f.into); err != nil {
			return nil, fmt.Errorf("read alert group %s: %w", r.PublicID, err)
		}
	}
	return g, nil
}

// saveParams are the columns a change writes back.
func (g *Group) saveParams(orgID int64) dbgen.SaveGroupParams {
	p := dbgen.SaveGroupParams{
		OrgID: orgID, ID: g.ID, RouteID: g.RouteID, MovedFromRouteID: nullInt(g.MovedFromRouteID), Title: g.Title,
		TitleFromGroupKey: g.TitleFromKey, Summary: text(g.Summary), Description: text(g.Description),
		CommonLabels:      jsonOf(g.CommonLabels),
		CommonAnnotations: jsonOf(g.CommonAnnots), IntegrationIds: g.IntegrationIDs, Status: string(g.Status),
		SeverityLevel: string(g.Severity), Urgent: g.Urgent, OwnerUserID: nullInt(g.OwnerUserID),
		AcknowledgedAt: timestamptz(g.AcknowledgedAt), SnoozeUntil: timestamptz(g.SnoozeUntil),
		SnoozeNoEnd: g.SnoozeNoEnd, SnoozedWhileUrgent: g.SnoozedWhileUrgent, SnoozedByUserID: nullInt(g.SnoozedByUserID),
		SnoozedByServiceAccountID: nullInt(g.SnoozedByServiceAccount), FiringAlertCount: g.FiringCount,
		ResolvedAlertCount: g.ResolvedCount, ReopenCount: g.ReopenCount, ResolvedAt: timestamptz(g.ResolvedAt),
		ResolvedByKind: text(g.ResolvedByKind), ResolvedByUserID: nullInt(g.ResolvedByUserID),
		ResolvedByServiceAccountID: nullInt(g.ResolvedByServiceAccount), ResolveReason: text(g.ResolveReason),
		ResolveReasonText: text(g.ResolveReasonText), ReopenDeadline: timestamptz(g.ReopenDeadline),
		GraceDeadline: timestamptz(g.GraceDeadline), EventSeq: g.EventSeq, LastChangedAt: g.LastChangedAt,
		FirstAcknowledgedAt:       timestamptz(g.FirstAcknowledgedAt),
		FirstAcknowledgedByUserID: nullInt(g.FirstAcknowledgedBy), FirstPublishedAt: timestamptz(g.FirstPublishedAt),
		AckTimeoutStartedAt: timestamptz(g.AckTimeoutStartedAt), AckTimeoutNoticesSent: g.AckTimeoutNoticesSent,
		Unclaimed: g.Unclaimed, RemindersSent: g.RemindersSent, RemindersUnanswered: g.RemindersUnanswered,
		LastReminderAt: timestamptz(g.LastReminderAt), OwnerAnsweredAt: timestamptz(g.OwnerAnsweredAt),
		ChainGeneration: g.ChainGeneration, KeptBack: g.KeptBack, CreatedKeptBack: g.createdKeptBack,
		AttachedToID: nullInt(g.AttachedToID), ResolvedWithID: nullInt(g.ResolvedWithID),
	}
	if g.Prior != nil {
		p.PriorStatus = pgtype.Text{String: string(g.Prior.Status), Valid: true}
		p.PriorOwnerUserID = nullInt(g.Prior.OwnerUserID)
		p.PriorSnoozeUntil = timestamptz(g.Prior.SnoozeUntil)
		p.PriorSnoozeNoEnd = pgtype.Bool{Bool: g.Prior.SnoozeNoEnd, Valid: true}
		p.PriorSnoozedWhileUrgent = pgtype.Bool{Bool: g.Prior.SnoozedWhileUrgent, Valid: true}
		p.PriorSnoozedByUserID = nullInt(g.Prior.SnoozedByUserID)
		p.PriorSnoozedByServiceAccountID = nullInt(g.Prior.SnoozedByServiceAccount)
	}
	return p
}

// entry is one Timeline entry a transition records: a lifecycle event of the table, or a system entry.
type entry struct {
	Event         Event
	Variant       Variant
	System        SystemEvent
	Reason        string
	From, To      Status
	OwnerUserID   *int64
	PreviousOwner *int64
	SnoozeUntil   *time.Time
	Fingerprints  []string
	alerts        []*alertRow
	ReplacedLabel string
	Conflicts     []string
	PeriodFrom    *time.Time
	PeriodTo      *time.Time
	Detail        string
	// NoticeNumber is the number of an ack timeout notice or Reminder, or of the last one a notices_missed stands for,
	// and MissedCount how many that notices_missed stands for.
	NoticeNumber *int64
	MissedCount  *int64
	// Mentions are the Mentions of a notices_missed: those of the notices it stands for.
	Mentions []Mention
	// Note is the Note of a note_added, written to notes instead of the Timeline entries.
	Note *noteEntry
	// TeamID, TeamRule and TeamMatcher are the Team of a team_joined, the rule that brought it and its Team matcher;
	// TeamValue is the value of the Team label of an unknown_team_value (C-25.FR-6, FR-7).
	TeamID      *int64
	TeamRule    string
	TeamMatcher string
	TeamValue   string
	// Destination is the Destination of a destination_joined (C-26.FR-5), or the outgoing webhook Destination of an
	// escalation_webhook (C-32.FR-13).
	Destination *JoinedDestination
	// Page is the Page of an event of the kind escalation: the people it names, its gateway and its reason
	// (C-32.FR-19, C-30.FR-7).
	Page *Page
	// Chain is the run, the chain and the step of an event of an Escalation chain, such as escalation_step_skipped.
	Chain *ChainEntry
	// Assignees are the Assignees after an assignees_changed, none once cleared (C-32.FR-12).
	Assignees *[]assigneeRecord
	// Window is the Maintenance window a maintenance_started or maintenance_ended names, by id, and Cause the cause of a
	// maintenance_ended (C-34.FR-13); WindowEnd is the end of the window whose end released the Alert Group, which the
	// rendering hands delivery for the mark of its Root messages (Release) and the Timeline does not record.
	Window    *int64
	Cause     MaintenanceCause
	WindowEnd *time.Time
	// Other is the other Alert Group of an event of Attach and Detach, by id: the main Alert Group of attached,
	// status_followed and detached, the attached one of alert_group_attached and alert_group_detached (C-37.FR-15).
	Other *int64
	// CausedBy is the User or the Service account whose Command on the main Alert Group a status_followed follows, the
	// person behind it and the resolver of a resolve, as its actor is Muster (C-37.FR-5, FR-6); empty for a change the
	// system made, whose reason the entry carries.
	CausedBy audit.Actor
	// BySystem records the entry with Muster as its actor through the Transport system whoever made the change: a
	// maintenance_started that an Attach or a Detach by a person records in its change is a system transition
	// (C-34.FR-13).
	BySystem bool
}

// change is what one transition does to a locked Alert Group: the entries it records and, for a status change, the
// reason it logs. A change without entries that still writes the row — the end of a Reopen window or of a Grace
// period — sets written; it records nothing and leaves the time of the last change. A Command names its Audit log
// action and details.
type change struct {
	entries []entry
	reason  string
	written bool
	action  string
	details map[string]any
	// configuration marks a change that a change of configuration made, which publishes Quietly (Rendering) and
	// starts no Escalation chain (ADR-0018).
	configuration bool
	// noChains marks a change that starts no Escalation chain without being a change of configuration for the
	// re-render: the first Publication that a change of configuration released (markPublished), and following.
	noChains bool
	// follows marks the change by which an attached Alert Group takes a status of its main Alert Group (follow.go):
	// besides its chains, it starts no ack timeout, Reminder or end of a Snooze of its own, while what leaving a status
	// stops still stops (C-37.FR-5).
	follows bool
	// keepBackWith is the main Alert Group of an Attach, whose keeping back the Alert Group takes (keepBackAfter,
	// C-37.FR-7); detached marks a Detach, by a person or the system, which decides it again by its own windows
	// (C-37.FR-8, C-34.FR-8).
	keepBackWith *Group
	detached     bool
	// windows are the Maintenance windows that keep the Alert Group back after a change that set them, by id, and
	// windowsChanged whether the change set others than it had while it stays kept back: what its attached Alert Groups
	// take with it (followKeptBack).
	windows        []int64
	windowsChanged bool
	// loud are the Loud events of the Alert Group's Route that the transition read with the rest of its policy in this
	// transaction, nil when it read none: the dispatcher then reads them once, only when an entry needs them
	// (loudness.go).
	loud *loudSettings
}

func (c *change) add(e entry) { c.entries = append(c.entries, e) }

// transition is one change of an Alert Group: its precondition on the locked row and the transition itself, which
// changes g and records what it did in c.
type transition interface {
	precondition(g *Group) error
	apply(ctx context.Context, q Queries, g *Group, c *change) error
}

// loudReader is a transition that read the policy of the Alert Group's Route in the transaction of the change, Loud
// events included: grouping, on the hot path of Snapshots, and the ack timeout. The dispatcher records with them, and
// reads them itself for any other transition that records a row they govern (dispatcher.loudness).
type loudReader interface {
	loudEvents() *loudSettings
}

// committed collects what runs once the transaction that changed Alert Groups committed: the counters and the log
// lines of status changes, which must not count a change that rolled back.
type committed []func(ctx context.Context)

func (c *committed) add(f func(ctx context.Context)) { *c = append(*c, f) }

// run calls every collected function.
func (c committed) run(ctx context.Context) {
	for _, f := range c {
		f(ctx)
	}
}

// Rendering is what the re-render step of the dispatcher hands to delivery (C-11.FR-1, FR-20), inside the
// dispatcher's transaction: the Alert Group as the change left it, who made the change, the lifecycle events it
// recorded in their order, and ReceivedAt, the receipt time of the Stored Snapshot behind it, nil when a Command, a
// timer or a person's change made it. After queues a function, such as a log line, to run once the transaction
// committed, never when it rolls back; Fallback reports a Route template that failed, which the dispatcher records
// in the Timeline once the re-render step returned. Both are nil outside the dispatcher. Changed, when set, is called
// for each delivery whose Desired state the re-render step changed: the re-render of a button set counts with it.
// Configuration marks a rendering that a change of configuration made, as the evaluation of the Teams of the open
// Alert Groups on a save (C-25.FR-13) and the re-render of a button set do: whatever its lifecycle events, it
// publishes Quietly and releases a held Urgent Alert Group Quietly (ADR-0018). Grows, when set, marks the re-render,
// without a lifecycle event, of a change of a Team's Destination entries that added or changed the Team's entry of one
// Destination (C-26.FR-6): delivery publishes the Alert Group Quietly in that Destination when that entry reaches it
// now and it has no delivery there, or one whose final edit was done, and nowhere else; it is a change of
// configuration too. Teams are the Teams of the
// Alert Group by id, from which, with its Severity level, the re-render step applies the reach (routing.Reach,
// C-26.FR-2); the Destinations the change joined are those of its destination_joined events, and a change of
// configuration records none (C-26.FR-5).
type Rendering struct {
	Group         *Group
	Actor         Actor
	Events        []Recorded
	ReceivedAt    *time.Time
	After         func(f func(ctx context.Context))
	Fallback      func(f TemplateFailure)
	Changed       func()
	Configuration bool
	Grows         *Growth
	Teams         []int64
	// Unreached, when set, reports that no Destination reaches the Alert Group, or only Broken ones, at creation,
	// release, Detach or a return to firing before Publication (C-32.FR-5, C-34.FR-18, C-37.FR-8). Its chains start at
	// once if it is firing, no window keeps it back and it is attached to no main Alert Group.
	Unreached func()
	// KeptBack is whether Maintenance windows keep the Alert Group back after the change (C-34.FR-6 to FR-9): the
	// creation and the move that make it kept back render it so, and the release renders it no longer kept back with
	// the Cause of its maintenance_ended (C-34.FR-13), empty for every other rendering, and the Release that delivery
	// decides it from (C-34.FR-17 to FR-19), nil for every other rendering.
	KeptBack bool
	Cause    MaintenanceCause
	Released *Release
	// Attached is whether the Alert Group was attached to a main Alert Group before or after the change: every event
	// recorded on it is then Quiet (C-37.FR-7), and its Root messages show only its line, so delivery sends the Thread
	// replies of attached and detached alone (C-37.FR-10). Releases is whether the release of the Alert Group, its
	// maintenance_ended, follows the change in its transaction, as after an Attach or a Detach that ends its keeping
	// back (C-37.FR-7, FR-8): what the change sends is not kept back then.
	Attached bool
	Releases bool
}

// Growth is what a change of a Team's Destination entries may add to the reach of the open Alert Groups that have the
// Team (C-26.FR-6): the Team's entry of the Destination it added or changed, by internal ids.
type Growth struct {
	Team, Destination int64
	// WebhookReachChecked is true when the Team save already evaluated the webhook's Severity condition.
	WebhookReachChecked bool
}

// Joined are the Destinations the change joined by its Alerts, each with its destination_joined event.
func (r Rendering) Joined() map[int64]Recorded {
	out := map[int64]Recorded{}
	for _, e := range r.Events {
		if e.Event == EventDestinationJoined && e.Destination != nil {
			out[e.Destination.ID] = e
		}
	}
	return out
}

// TemplateFailure is a Route template that failed while the re-render step rendered a message of the Alert Group,
// which then used the Fallback template (C-12.FR-6): its kind and what failed.
type TemplateFailure struct {
	Template string
	Detail   string
}

// Recorded is one lifecycle event that a change recorded: its row of the table with the loudness and Mentions it was
// recorded with — the row's, or Quiet without Mentions where the Alert Group's Route made a governed row Quiet
// (C-36.FR-2, FR-3), which delivery and outgoing webhook events follow — its number in the Alert Group, the
// fingerprints it names and its reason.
type Recorded struct {
	Thread       *msg.ThreadEventData `json:"-"`
	Seq          int64
	Event        Event
	Variant      Variant
	Loudness     Loudness
	Mentions     []Mention
	Fingerprints []string
	Reason       string
	BySystem     bool // this event has Muster as its actor, even in a change by a person
	// Destination is the Destination a destination_joined joined, or the only one an escalation_webhook is sent to;
	// Team is the Team a team_joined joined, 0 for none.
	Destination *JoinedDestination
	Team        int64
	// Page is the Page of an event of the kind escalation, which outgoing webhooks carry (C-15.FR-2).
	Page *Page
	// Chain is the run, the chain and the step of an event of an Escalation chain, which outgoing webhooks carry.
	Chain *ChainEntry
	// Window is the Maintenance window a maintenance_started or maintenance_ended names, by id, 0 for none, and Cause
	// the cause of a maintenance_ended (C-34.FR-13); End is the end of the window whose end released the Alert Group,
	// nil when another cause did (Release).
	Window int64
	Cause  MaintenanceCause
	End    *time.Time
}

// JoinedDestination is the Destination of a destination_joined: its internal id, public_id, name and type, and the
// entries of the reach that reached it, which delivery records on the delivery it creates.
type JoinedDestination struct {
	ID       int64
	PublicID string
	Name     string
	Type     string
	Entries  []routing.Reaching
}

// Rerender is the re-render step of the dispatcher: delivery's Enqueue, which writes through tx, the dispatcher's
// transaction.
type Rerender func(ctx context.Context, tx DBTX, r Rendering) error

// SetRerender fills the re-render step of the dispatcher, before anything changes an Alert Group.
func (s *Service) SetRerender(r Rerender) {
	s.d.rerender = func(ctx context.Context, q Queries, rd Rendering) error { return r(ctx, q.DB(), rd) }
}

// FinalEdits gives the final edit of C-11.FR-14 (C-26.FR-6, C-25.FR-10), in the transaction tx that re-rendered the
// open Alert Group g after a change of the Destination entries of its Team team, to each delivery of g whose entries
// hold an entry of the Team that no entry still names: neither an entry of its Route nor, while the Route delivers to
// the Teams, an entry of one of its Teams, met or not. It returns how many deliveries it changed. Delivery implements
// it; groups declares it, since it cannot import delivery.
type FinalEdits interface {
	FinalEditsFor(ctx context.Context, tx DBTX, g *Group, team int64) (int, error)
}

// SetFinalEdits fills the final edits of the open Alert Group updates team_destinations, before any runs.
func (s *Service) SetFinalEdits(f FinalEdits) {
	s.finalEdits = f
}

// snapshotKey carries, in the context of a Snapshot's transaction, the Stored Snapshot behind its changes.
type snapshotKey struct{}

// snapshotRef is the Stored Snapshot behind the changes of a transaction, with its receipt time once read.
type snapshotRef struct {
	id   int64
	at   *time.Time
	read bool
}

// withSnapshot marks ctx as the transaction of the Stored Snapshot id, received at receivedAt; a zero receivedAt
// leaves it to be read.
func withSnapshot(ctx context.Context, id int64, receivedAt time.Time) context.Context {
	if id == 0 {
		return ctx
	}
	ref := &snapshotRef{id: id}
	if !receivedAt.IsZero() {
		at := receivedAt.UTC()
		ref.at, ref.read = &at, true
	}
	return context.WithValue(ctx, snapshotKey{}, ref)
}

// receivedAt is the receipt time of the Stored Snapshot behind the changes of ctx, read once per transaction; nil
// outside a Snapshot's transaction.
func (d *dispatcher) receivedAt(ctx context.Context, q Queries) (*time.Time, error) {
	ref, _ := ctx.Value(snapshotKey{}).(*snapshotRef)
	if ref == nil {
		return nil, nil
	}
	if !ref.read {
		at, err := q.GetSnapshotReceivedAt(ctx, dbgen.GetSnapshotReceivedAtParams{OrgID: d.orgID, ID: ref.id})
		if err != nil {
			return nil, fmt.Errorf("read when the snapshot was received: %w", err)
		}
		at = at.UTC()
		ref.at, ref.read = &at, true
	}
	return ref.at, nil
}

// dispatcher is the one way an Alert Group changes (ADR-0004, ADR-0016): permission → precondition → transition → Audit
// log → Timeline → re-render, inside the caller's transaction, on a row the caller locked FOR NO KEY UPDATE
// (LockGroups), and the live-update hints of the change once the transaction commits. System transitions need no
// Permission and write no Audit log entry; a Command passes permit first and names its Audit log action in its change.
// Whatever path enters, moves or leaves a Snooze with an end, the dispatcher keeps its snooze_end timer with it;
// whatever path makes a published Alert Group firing, or stops it being firing, starts its ack timeout over or stops
// it, whatever path acknowledges it, hands it over or ends its acknowledgement starts its Reminders, continues or stops
// them, and any change by its Owner answers a Reminder (timers.go). After a transition that can change whether
// Maintenance windows keep it back — its creation, a move, Alerts or a Team that join it, a rise to Urgent — it asks
// KeepBack, records maintenance_started in the same change or runs maintenance_ended as a system transition of its own
// right after it (maintenance.go); an Attach takes the main Alert Group's keeping back, a Detach decides it again, and
// a change of a main Alert Group's keeping back reaches its attached Alert Groups in the same transaction
// (followKeptBack).
type dispatcher struct {
	captureThreads bool
	orgID          int64
	clock          clock.Clock
	log            *logging.Logger
	audit          *audit.Writer
	// rerender is the re-render step, delivery's Enqueue; nil when nothing delivers, as in some tests.
	rerender func(ctx context.Context, q Queries, r Rendering) error
	// routeIDs names Routes by public_id for the metrics and the log lines.
	routeIDs func(ctx context.Context, q Queries, id int64) (string, error)
	// reached is the answer rule's check whether a Reminder reached a Destination; nil counts none as reached.
	reached ReminderCheck
	// chains are the runs of the Escalation chains; nil runs none, and every Alert Group keeps its ack timeout.
	chains ChainRuns
	// pages finds the Destinations a Page by Mention goes to; nil Pages nobody by Mention.
	pages PageTargets
	// keepBack decides whether Maintenance windows keep an Alert Group back (maintenance.go); nil keeps none back.
	keepBack KeepBack
}

// dispatch runs t on the locked Alert Group g as actor and records what it did; after are the counters and log lines
// to run once the transaction committed.
func (d *dispatcher) dispatch(ctx context.Context, q Queries, g *Group, actor Actor, t transition,
	after *committed) error {
	if err := t.precondition(g); err != nil {
		return err
	}
	from, snoozeEnd, timersBefore := g.Status, snoozeTimerDeadline(g), timerStateOf(g)
	hadFirstAck := g.FirstAcknowledgedAt != nil
	kept, followed := keepBackStateOf(g), followStateOf(g)
	var c change
	now := d.clock.Now().UTC()
	if r, ok := t.(loudReader); ok {
		c.loud = r.loudEvents()
	}
	if err := t.apply(ctx, q, g, &c); err != nil {
		return err
	}
	if len(c.entries) == 0 && !c.written {
		return nil
	}
	// Every event recorded on an Alert Group attached before or after the change is Quiet (C-37.FR-7); its attachment
	// ends when it resolves by its own Alerts, which its main Alert Group then records (C-37.FR-6, endsAttachment).
	attached := followed.attachedTo != 0 || g.AttachedToID != nil
	ended := endsAttachment(g, followed)
	release, err := d.keepBackAfter(ctx, q, g, from, kept, &c, after)
	if err != nil {
		return err
	}
	if err := d.clearAssignees(ctx, q, g, from, &c); err != nil {
		return err
	}
	if joinsByAlerts(&c, g) {
		if err := d.joinDestinations(ctx, q, g, &c); err != nil {
			return err
		}
	}
	if err := d.syncSnoozeTimer(ctx, q, g, snoozeEnd, now, !c.follows); err != nil {
		return err
	}
	if err := d.syncTimers(ctx, q, g, timersBefore, &c, now, after); err != nil {
		return err
	}
	markAnswered(g, timersBefore, actor, now)
	if c.action != "" {
		if err := d.audit.Record(ctx, q, audit.Entry{OrgID: d.orgID, Actor: actor.Person, Transport: actor.Transport,
			Action: c.action, Resource: audit.Resource{Type: ResourceAlertGroup, PublicID: g.PublicID,
				Name: fmt.Sprintf("#%d", g.Number)}, Details: c.details, SourceAddress: actor.Address}); err != nil {
			return err
		}
	}
	var recorded []Recorded
	if len(c.entries) > 0 {
		loud, err := d.loudness(ctx, q, g, &c, attached)
		if err != nil {
			return err
		}
		if recorded, err = d.record(ctx, q, g, actor, now, c.entries, loud, attached); err != nil {
			return err
		}
		g.LastChangedAt = now
	}
	if err := q.SaveGroup(ctx, g.saveParams(d.orgID)); err != nil {
		return fmt.Errorf("save alert group #%d: %w", g.Number, err)
	}
	if err := d.stopChains(ctx, q, g, timersBefore, recorded, now, after); err != nil {
		return err
	}
	if d.rerender != nil {
		// A Detach can leave an unpublished Alert Group acknowledged or snoozed. It needs the same check of
		// its Destinations when it becomes firing again as at creation or release (C-32.FR-5, C-37.FR-8).
		how := rendering{configuration: c.configuration, attached: attached, releases: release != nil}
		unreached := false
		if g.Escalates() && g.FirstPublishedAt == nil && g.ChainGeneration == 0 && !c.noChains && !c.configuration &&
			(from != StatusFiring || c.detached || releasedUnpublished(g, recorded)) {
			how.unreached = func() { unreached = true }
		}
		failures, _, err := d.render(ctx, q, g, actor, recorded, how, after)
		if err != nil {
			return err
		}
		if err := d.recordFallbacks(ctx, q, g, failures, now); err != nil {
			return err
		}
		if unreached {
			if err := d.startUnreached(ctx, q, g, now, after); err != nil {
				return err
			}
		}
	}
	if err := d.hint(ctx, q, g, from); err != nil {
		return err
	}
	if err := d.hintUnclaimed(ctx, q, g, timersBefore); err != nil {
		return err
	}
	firstAck := !hadFirstAck && g.FirstAcknowledgedAt != nil
	if from != g.Status || firstAck {
		if err := d.observeStatus(ctx, q, g, from, c.reason, actor, firstAck, after); err != nil {
			return err
		}
	}
	if ended != 0 {
		if err := d.recordDetached(ctx, q, ended, []int64{g.ID}, after); err != nil {
			return err
		}
	}
	if err := d.follow(ctx, q, g, followed, &c, actor, after); err != nil {
		return err
	}
	n, err := d.followKeptBack(ctx, q, g, from, kept, followed, &c, after)
	if err != nil {
		return err
	}
	if b := batchOf(ctx); b != nil {
		b.followed += n
	}
	if release != nil {
		// The release is a system transition of its own after the change that caused it, so that it records and renders
		// Loud or Quiet by its own rule, whatever the change was (C-34.FR-13).
		return d.dispatch(ctx, q, g, System, release, after)
	}
	return nil
}

// rendering is how a change of configuration renders: whether it is one (Rendering.Configuration) and what it may add
// to the reach (Rendering.Grows); for a change the dispatcher made, whether the Alert Group was attached before or
// after it (Rendering.Attached) and whether its release follows it (Rendering.Releases).
type rendering struct {
	configuration bool
	grows         *Growth
	unreached     func()
	attached      bool
	releases      bool
}

// render runs the re-render step on g, changed by actor with the lifecycle events recorded, in the transaction of q,
// and returns the Route templates that failed, which the caller records (recordFallbacks), and whether it changed a
// Desired state; how marks a change of configuration (Rendering.Configuration, Rendering.Grows); after collects what
// runs once the transaction committed. The dispatcher calls it for every change, and the re-render of a changed button
// set without a lifecycle event (updates.go).
func (d *dispatcher) render(ctx context.Context, q Queries, g *Group, actor Actor, recorded []Recorded,
	how rendering, after *committed) ([]TemplateFailure, bool, error) {
	received, err := d.receivedAt(ctx, q)
	if err != nil {
		return nil, false, err
	}
	teams, err := d.teamIDs(ctx, q, g)
	if err != nil {
		return nil, false, err
	}
	var failures []TemplateFailure
	changed := false
	if err := d.rerender(ctx, q, Rendering{Group: g, Actor: actor, Events: recorded, ReceivedAt: received,
		After: after.add, Fallback: func(f TemplateFailure) { failures = append(failures, f) },
		Changed: func() { changed = true }, Configuration: how.configuration || how.grows != nil, Grows: how.grows,
		Teams: teams, Unreached: how.unreached, KeptBack: g.KeptBack, Cause: causeOf(recorded),
		Released: releaseOf(g, recorded), Attached: how.attached || g.AttachedToID != nil,
		Releases: how.releases}); err != nil {
		return nil, false, err
	}
	return failures, changed, nil
}

// teamIDs reads the Teams of g by id, in id order; an Alert Group known to have none (Group.noTeams) is not read.
func (d *dispatcher) teamIDs(ctx context.Context, q Queries, g *Group) ([]int64, error) {
	if g.noTeams {
		return []int64{}, nil
	}
	teams, err := q.ListGroupTeamIDs(ctx, dbgen.ListGroupTeamIDsParams{OrgID: d.orgID, AlertGroupID: g.ID})
	if err != nil {
		return nil, fmt.Errorf("read the teams of alert group #%d: %w", g.Number, err)
	}
	return teams, nil
}

// recordFallbacks records, as the system, one system entry fallback_template_used per Route template the re-render
// step reported failing, with what failed (C-12.FR-6).
func (d *dispatcher) recordFallbacks(ctx context.Context, q Queries, g *Group, failures []TemplateFailure,
	now time.Time) error {
	if len(failures) == 0 {
		return nil
	}
	entries := make([]entry, len(failures))
	for i, f := range failures {
		entries[i] = entry{System: SystemFallbackTemplateUsed, Detail: f.Detail}
	}
	_, err := d.record(ctx, q, g, System, now, entries, nil, false)
	return err
}

// loudness is the Loud events of the Route of g that decide the loudness of the entries of c (C-36.FR-4): those the
// transition read with its policy in this transaction, as grouping and the ack timeout do, or, when it read none and
// an entry needs them, the Route's as they are now, read once for the change; nil when no entry needs them, as on an
// attached Alert Group, whose every entry is Quiet (loudnessFor).
func (d *dispatcher) loudness(ctx context.Context, q Queries, g *Group, c *change, attached bool) (*loudSettings,
	error) {
	if attached || c.loud != nil || !slices.ContainsFunc(c.entries, governs) {
		return c.loud, nil
	}
	r, err := q.GetRoutePolicy(ctx, dbgen.GetRoutePolicyParams{OrgID: d.orgID, ID: g.RouteID})
	if err != nil {
		return nil, fmt.Errorf("read the loud events of the route of alert group #%d: %w", g.Number, err)
	}
	c.loud = loudOf(r.LoudEvents)
	return c.loud, nil
}

// record writes the entries of one change to the Timeline, numbering the lifecycle events of g, and returns the
// lifecycle events in their order; a Note is written to notes with the number of its note_added. Each lifecycle event
// carries the loudness and Mentions its row has on a Route with the Loud events loud, or Quiet without Mentions on an
// attached Alert Group (loudnessFor).
func (d *dispatcher) record(ctx context.Context, q Queries, g *Group, actor Actor, at time.Time, es []entry,
	loud *loudSettings, attached bool) ([]Recorded, error) {
	var out []Recorded
	for _, e := range es {
		if e.Note != nil {
			if err := d.recordNote(ctx, q, g, actor, at, e.Note); err != nil {
				return nil, err
			}
			out = append(out, Recorded{Seq: g.EventSeq, Event: EventNoteAdded, Variant: VariantAny, Loudness: Quiet})
			continue
		}
		by := actor
		if e.BySystem {
			by = System
		}
		p := dbgen.InsertTimelineEntryParams{
			OrgID: d.orgID, PublicID: publicid.New(publicid.TimelineEntry), AlertGroupID: g.ID, At: at,
			Mentions: []string{}, ActorKind: string(by.Kind), Transport: string(by.Transport),
			Reason: nonEmpty(e.Reason), FromStatus: nonEmpty(string(e.From)), ToStatus: nonEmpty(string(e.To)),
			OwnerUserID: nullInt(e.OwnerUserID), PreviousOwnerUserID: nullInt(e.PreviousOwner),
			SnoozeUntil: timestamptz(e.SnoozeUntil), Fingerprints: e.Fingerprints,
			ReplacedLabel: nonEmpty(e.ReplacedLabel), LabelConflicts: e.Conflicts,
			PeriodFrom: timestamptz(e.PeriodFrom), PeriodTo: timestamptz(e.PeriodTo), Detail: nonEmpty(e.Detail),
			NoticeNumber: nullInt(e.NoticeNumber), MissedCount: nullInt(e.MissedCount), TeamID: nullInt(e.TeamID),
			TeamRule: nonEmpty(e.TeamRule), TeamMatcher: nonEmpty(e.TeamMatcher), TeamValue: nonEmpty(e.TeamValue),
		}
		if e.Destination != nil {
			p.DestinationID = pgtype.Int8{Int64: e.Destination.ID, Valid: true}
		}
		if e.Page != nil {
			p.PagedUserIds, p.GatewayConnectionID, p.Reason = e.Page.userIDs(), e.Page.gatewayID(),
				nonEmpty(e.Page.Reason)
			if e.Page.DirectConnection != nil {
				p.DirectPageID = pgtype.Int8{Int64: e.Page.ID, Valid: true}
			}
			p.PageEveryone, p.PageImportance = nonEmpty(e.Page.Everyone), nonEmpty(e.Page.Importance)
		}
		if e.Chain != nil {
			p.EscalationRunID = pgtype.Int8{Int64: e.Chain.Run, Valid: true}
			p.EscalationChainID = pgtype.Int8{Int64: e.Chain.Chain, Valid: e.Chain.Chain != 0}
			p.StepNumber = pgtype.Int4{Int32: int32(e.Chain.Step), Valid: true} //nolint:gosec // G115: at most 20
		}
		p.Assignees = assigneesJSON(e.Assignees)
		p.MaintenanceWindowID, p.Cause = nullInt(e.Window), nonEmpty(string(e.Cause))
		p.OtherAlertGroupID = nullInt(e.Other)
		switch e.CausedBy.Kind {
		case audit.ActorUser:
			p.CausedByUserID = pgtype.Int8{Int64: e.CausedBy.ID, Valid: true}
		case audit.ActorServiceAccount:
			p.CausedByServiceAccountID = pgtype.Int8{Int64: e.CausedBy.ID, Valid: true}
		case audit.ActorSystem, audit.ActorBootstrap, audit.ActorCLI:
		}
		// The gateway of a Command through the Transport gateway names its status entry, such as acknowledged, never
		// the other entries the same Command records.
		if actor.Gateway != 0 && e.Page == nil && e.Event != "" && rowOf(e.Event, e.Variant).Kind == KindStatus {
			p.GatewayConnectionID = pgtype.Int8{Int64: actor.Gateway, Valid: true}
		}
		switch person := by.Person; person.Kind {
		case audit.ActorUser:
			p.ActorUserID = pgtype.Int8{Int64: person.ID, Valid: true}
		case audit.ActorServiceAccount:
			p.ActorServiceAccountID = pgtype.Int8{Int64: person.ID, Valid: true}
		case audit.ActorSystem, audit.ActorBootstrap, audit.ActorCLI:
		}
		if by.Person.TokenID != 0 {
			p.ApiTokenID = pgtype.Int8{Int64: by.Person.TokenID, Valid: true}
			p.TokenName = nonEmpty(by.Person.TokenName)
		}
		if e.Event != "" {
			row := rowOf(e.Event, e.Variant)
			g.EventSeq++
			p.Kind = string(row.Kind)
			p.Event = pgtype.Text{String: string(row.Event), Valid: true}
			p.EventSeq = pgtype.Int8{Int64: g.EventSeq, Valid: true}
			loudness, mentions := loudnessFor(row, e, loud, attached)
			p.Loudness = pgtype.Text{String: string(loudness), Valid: true}
			for _, m := range mentions {
				p.Mentions = append(p.Mentions, string(m))
			}
			rec := Recorded{Seq: g.EventSeq, Event: row.Event, Variant: row.Variant, Loudness: loudness,
				Mentions: mentions, Fingerprints: e.Fingerprints, Reason: e.Reason, Destination: e.Destination,
				Page: e.Page, Chain: e.Chain, Cause: e.Cause, End: e.WindowEnd, BySystem: e.BySystem}
			if d.captureThreads {
				rec.Thread = threadEvent(p, e.alerts)
			}
			if e.TeamID != nil {
				rec.Team = *e.TeamID
			}
			if e.Window != nil {
				rec.Window = *e.Window
			}
			out = append(out, rec)
		}
		if e.System != "" {
			p.Kind = string(KindSystem)
			p.SystemEvent = pgtype.Text{String: string(e.System), Valid: true}
		}
		if err := q.InsertTimelineEntry(ctx, p); err != nil {
			return nil, fmt.Errorf("record %s on alert group #%d: %w", cmp.Or(string(e.Event), string(e.System)),
				g.Number, err)
		}
	}
	return out, nil
}

// recordNote writes a Note with its author, the token used and the Transport as the note_added lifecycle event of g
// (C-10.FR-8, FR-15) and sets the time it was added.
func (d *dispatcher) recordNote(ctx context.Context, q Queries, g *Group, actor Actor, at time.Time, n *noteEntry) error {
	g.EventSeq++
	p := dbgen.InsertNoteParams{OrgID: d.orgID, PublicID: n.PublicID, AlertGroupID: g.ID, EventSeq: g.EventSeq,
		Body: n.Body, ActorKind: string(actor.Person.Kind), Transport: string(actor.Transport), CreatedAt: at}
	switch actor.Person.Kind {
	case audit.ActorUser:
		p.ActorUserID = pgtype.Int8{Int64: actor.Person.ID, Valid: true}
	case audit.ActorServiceAccount:
		p.ActorServiceAccountID = pgtype.Int8{Int64: actor.Person.ID, Valid: true}
	case audit.ActorSystem, audit.ActorBootstrap, audit.ActorCLI:
		return fmt.Errorf("add a note to alert group #%d: only a user or a service account writes notes", g.Number)
	}
	if actor.Person.TokenID != 0 {
		p.ApiTokenID = pgtype.Int8{Int64: actor.Person.TokenID, Valid: true}
		p.TokenName = nonEmpty(actor.Person.TokenName)
	}
	if err := q.InsertNote(ctx, p); err != nil {
		return fmt.Errorf("add a note to alert group #%d: %w", g.Number, err)
	}
	n.CreatedAt = at
	return nil
}

// joinsByAlerts reports whether the change of g may join Destinations (C-26.FR-4, FR-5): Alerts that brought it a
// Team or raised its Severity level (ReachEvents), of an open Alert Group already published somewhere. A change of
// configuration, such as the evaluation of the Teams on a save or a rise that the Route's Minimum severity made, joins
// none: its re-render publishes Quietly. Alerts that join without a Team or a rise join nothing. While Maintenance
// windows keep it back, destination_joined waits for the end of the window (C-26.FR-5, C-34.FR-11): none is recorded;
// the release records it then, in each Destination it reached meanwhile (C-34.FR-19).
func joinsByAlerts(c *change, g *Group) bool {
	if c.configuration || g.FirstPublishedAt == nil || g.Status == StatusResolved || g.KeptBack {
		return false
	}
	return slices.ContainsFunc(c.entries, func(e entry) bool {
		return (slices.Contains(ReachEvents, e.Event) && e.Reason != ReasonMinimumSeverity) ||
			e.Event == EventMaintenanceEnded
	})
}

// grows is how the change's lifecycle events grow the reach (C-26.FR-4): rise when one raised the Severity level, which
// adds every Destination whose condition the level now meets, and the Teams that joined, which add only the
// Destinations of their entries. The release of a Maintenance window counts as a rise: every Destination the reach has
// without a Root message is one it reached meanwhile, by a rise or a Team that joined while destination_joined waited
// (C-34.FR-19, C-26.FR-5).
func (c *change) grows() (rise bool, teams []int64) {
	for _, e := range c.entries {
		switch {
		case e.Event == EventSeverityRaised || e.Event == EventUrgencyRaised || e.Event == EventMaintenanceEnded:
			rise = true
		case e.Event == EventTeamJoined && e.TeamID != nil:
			teams = append(teams, *e.TeamID)
		}
	}
	return rise, teams
}

// joinDestinations adds to the change of g one destination_joined per Destination its reach now has without a
// delivery kept current there, through what the change grew (grows) — every entry its level now meets after a rise,
// the entries of the Teams that joined otherwise, so that a Team never brings back a Destination of the Route the
// level stopped meeting (C-26.FR-4) — (C-26.FR-5): Loud with new_alert_group while it is firing, Quiet while it is acknowledged or snoozed, in the
// order of the Destinations' ids. The reach — the entries of its Route and, with deliver_to_teams, of its Teams whose
// condition its Severity level meets (routing.Reach) — is read under the Route's membership lock, taken shared after
// the dispatcher's lock of g, the order Enqueue keeps: no change of the Route's Destinations commits between the reach
// recorded here and the one the re-render step applies under the same lock. When the Route delivers to the Teams, the
// membership lock of each Team of g is taken shared next, by Team id, so that no change of a Team's Destination entries
// commits between the two either.
func (d *dispatcher) joinDestinations(ctx context.Context, q Queries, g *Group, c *change) error {
	if err := q.ShareRouteMembership(ctx, dbgen.ShareRouteMembershipParams{LockClass: db.RouteMembershipLockClass,
		RouteID: g.RouteID}); err != nil {
		return fmt.Errorf("lock the destinations of the route of alert group #%d: %w", g.Number, err)
	}
	toTeams, err := q.GetRouteDeliverToTeams(ctx, dbgen.GetRouteDeliverToTeamsParams{OrgID: d.orgID, ID: g.RouteID})
	if err != nil {
		return fmt.Errorf("read the route of alert group #%d: %w", g.Number, err)
	}
	if toTeams {
		teams, err := d.teamIDs(ctx, q, g)
		if err != nil {
			return err
		}
		if err := shareTeams(ctx, q, teams); err != nil {
			return err
		}
	}
	rows, err := q.ListReachEntries(ctx, dbgen.ListReachEntriesParams{OrgID: d.orgID, RouteID: g.RouteID,
		AlertGroupID: g.ID})
	if err != nil {
		return fmt.Errorf("read the reach of alert group #%d: %w", g.Number, err)
	}
	var route []routing.Entry
	byTeam := map[int64][]routing.Entry{}
	type known struct {
		JoinedDestination
		delivered bool
	}
	dests := map[int64]known{}
	for _, r := range rows {
		e := routing.Entry{DestinationID: r.DestinationID, Condition: routing.SeverityCondition(r.SeverityCondition)}
		if r.Kind == routing.EntryTeam {
			byTeam[r.TeamID] = append(byTeam[r.TeamID], e)
		} else {
			route = append(route, e)
		}
		dests[r.DestinationID] = known{JoinedDestination: JoinedDestination{ID: r.DestinationID, PublicID: r.PublicID,
			Name: r.Name, Type: r.Type}, delivered: r.Delivered}
	}
	teams := make([]routing.TeamEntries, 0, len(byTeam))
	for id, es := range byTeam {
		teams = append(teams, routing.TeamEntries{TeamID: id, Entries: es})
	}
	rise, joined := c.grows()
	for _, r := range routing.Reach(string(g.Severity), route, toTeams, teams) {
		if !rise && !slices.ContainsFunc(r.Entries, func(e routing.Reaching) bool {
			return e.Kind == routing.EntryTeam && slices.Contains(joined, e.TeamID)
		}) {
			continue
		}
		if dst := dests[r.DestinationID]; !dst.delivered {
			dst.Entries = r.Entries
			c.add(entry{Event: EventDestinationJoined, Variant: statusVariant(g.Status),
				System: SystemDestinationJoined, Destination: &dst.JoinedDestination})
		}
	}
	return nil
}

// shareTeams takes the membership locks of the Teams ids shared, in id order (db.TeamMembershipLockClass).
func shareTeams(ctx context.Context, q Queries, ids []int64) error {
	for _, id := range slices.Sorted(slices.Values(ids)) {
		if err := q.ShareTeamMembership(ctx, dbgen.ShareTeamMembershipParams{LockClass: db.TeamMembershipLockClass,
			TeamID: id}); err != nil {
			return fmt.Errorf("lock the destinations of team %d: %w", id, err)
		}
	}
	return nil
}

// observeStatus counts and logs a status change once the transaction committed. Acknowledge, Attach and following
// each observe time to acknowledge on this Alert Group's own Route only when they set its first acknowledgement.
func (d *dispatcher) observeStatus(ctx context.Context, q Queries, g *Group, from Status, reason string, actor Actor,
	firstAck bool, after *committed) error {
	route, err := d.routeIDs(ctx, q, g.RouteID)
	if err != nil {
		return err
	}
	if firstAck {
		seconds := max(g.FirstAcknowledgedAt.Sub(g.CreatedAt).Seconds(), 0)
		after.add(func(context.Context) { metrics.AlertGroupTimeToAck.With(route).Update(seconds) })
	}
	if from == g.Status {
		return nil
	}
	number, to, started := g.Number, g.Status, g.CreatedAt
	resolvedAt := g.LastChangedAt
	by := ResolvedBySystem
	if g.ResolvedByKind != nil {
		by = *g.ResolvedByKind
	}
	after.add(func(ctx context.Context) {
		switch {
		case from == "":
			metrics.AlertGroupsCreated.With(route).Inc()
		case from == StatusResolved:
			// An Unresolve is not a Reopen within the Reopen window.
			if reason == string(EventReopened) {
				metrics.AlertGroupsReopened.With(route).Inc()
			}
		case to == StatusResolved:
			metrics.AlertGroupsResolved.With(route, by).Inc()
			metrics.AlertGroupTimeToResolve.With(route).Update(max(resolvedAt.Sub(started).Seconds(), 0))
		}
		d.log.Log(ctx, logging.AlertGroupStatusChanged, logging.F("group", fmt.Sprintf("#%d", number)),
			logging.F("route", route), logging.F("from", string(from)), logging.F("to", string(to)),
			logging.F("reason", reason), logging.F("transport", string(actor.Transport)))
	})
	return nil
}

// heldKey carries, in the context of a transaction, the Alert Groups it holds locked (withHeld).
type heldKey struct{}

// withHeld marks ctx as a transaction whose locked Alert Groups are kept in held, by id: lock returns the Group it
// holds for an Alert Group locked before, so that following, the endings of an attachment and the caller — grouping,
// a walk — change one Group, never two copies of one row. A nil held starts an empty one.
func withHeld(ctx context.Context, held map[int64]*Group) context.Context {
	if held == nil {
		held = map[int64]*Group{}
	}
	return context.WithValue(ctx, heldKey{}, held)
}

// heldIn is the registry of the transaction of ctx, nil outside one that withHeld marked.
func heldIn(ctx context.Context) map[int64]*Group {
	h, _ := ctx.Value(heldKey{}).(map[int64]*Group)
	return h
}

// lock locks the Alert Groups ids and returns them by id: the one way Alert Groups are locked (C-37.FR-3). LockGroups
// locks those not held yet, each main Alert Group before its attached ones, those by id. When both are requested,
// the statement also locks the other Alert Groups attached to that main one with lower ids. Following can then take
// the rest in order. An attachment that committed while the statement waited — its order came from the
// statement's snapshot — leaves an attached Alert Group locked without its main one, which is then locked after it:
// two transactions may then take a pair in opposite orders, and PostgreSQL ends one of them, which runs again
// (Snapshot processing, run for the Commands, the timers' and the walks' leases). The extra rows locked are
// held in the transaction's registry (withHeld), not returned.
func lock(ctx context.Context, q Queries, orgID int64, ids []int64) (map[int64]*Group, error) {
	held := heldIn(ctx)
	out := make(map[int64]*Group, len(ids))
	want := make([]int64, 0, len(ids))
	for _, id := range ids {
		if g := held[id]; g != nil {
			out[id] = g
			continue
		}
		want = append(want, id)
	}
	if len(want) == 0 {
		return out, nil
	}
	slices.Sort(want)
	want = slices.Compact(want)
	rows, err := q.LockGroups(ctx, dbgen.LockGroupsParams{OrgID: orgID, Ids: want})
	if err != nil {
		return nil, fmt.Errorf("lock alert groups: %w", err)
	}
	locked := make(map[int64]bool, len(rows))
	for _, r := range rows {
		locked[r.ID] = true
		g := held[r.ID]
		if g == nil {
			if g, err = groupOf(r); err != nil {
				return nil, err
			}
			if held != nil {
				held[g.ID] = g
			}
		}
		if _, asked := slices.BinarySearch(want, g.ID); asked {
			out[g.ID] = g
		}
	}
	var mains []int64
	for _, id := range want {
		if g := out[id]; g != nil && g.AttachedToID != nil && !locked[*g.AttachedToID] && held[*g.AttachedToID] == nil {
			mains = append(mains, *g.AttachedToID)
		}
	}
	if len(mains) > 0 {
		if _, err := lock(ctx, q, orgID, mains); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// setTimer sets the deadline of an Alert Group's timer and wakes the timer workers once the transaction commits.
func setTimer(ctx context.Context, q Queries, orgID, groupID int64, kind string, deadline, now time.Time) error {
	return setNoticeTimer(ctx, q, orgID, groupID, kind, deadline, 0, now)
}

// setNoticeTimer sets the deadline of an Alert Group's timer with the number of the notice or Reminder it stands for,
// none for 0, and wakes the timer workers once the transaction commits.
func setNoticeTimer(ctx context.Context, q Queries, orgID, groupID int64, kind string, deadline time.Time,
	notice int64, now time.Time) error {
	p := dbgen.UpsertTimerParams{OrgID: orgID, AlertGroupID: groupID, Kind: kind, Deadline: deadline, Now: now}
	if notice > 0 {
		p.NoticeNumber = pgtype.Int8{Int64: notice, Valid: true}
	}
	if err := q.UpsertTimer(ctx, p); err != nil {
		return fmt.Errorf("set the %s timer: %w", kind, err)
	}
	if err := q.NotifyTimers(ctx, TimersChannel); err != nil {
		return fmt.Errorf("wake the timer workers: %w", err)
	}
	return nil
}

// stopTimer deletes an Alert Group's timer of a kind.
func stopTimer(ctx context.Context, q Queries, orgID, groupID int64, kind string) error {
	if err := q.DeleteTimer(ctx, dbgen.DeleteTimerParams{OrgID: orgID, AlertGroupID: groupID, Kind: kind}); err != nil {
		return fmt.Errorf("stop the %s timer: %w", kind, err)
	}
	return nil
}

func int8Of(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

func nullInt(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

func timeOf(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	u := t.Time.UTC()
	return &u
}

func timestamptz(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func textOf(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func text(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func nonEmpty(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}

// jsonOf encodes a map of strings, which always encodes.
func jsonOf(m map[string]string) []byte {
	if m == nil {
		m = map[string]string{}
	}
	b, _ := json.Marshal(m)
	return b
}

func ptr[T any](v T) *T { return &v }
