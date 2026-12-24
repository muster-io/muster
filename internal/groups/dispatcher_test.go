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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	auditdb "github.com/muster-io/muster/internal/audit/dbgen"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/logging"
)

const orgID = 7

var t0 = time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)

var errBoom = errors.New("boom")

// fakeRoute is a routes row.
type fakeRoute struct {
	dbgen.LockRoutesRow
	name    string
	deleted bool
	// timers is the timer policy of the Route; the zero policy has no ack timeout and no Reminders.
	timers dbgen.GetTimerPolicyRow
}

// fakeMember is an alert_group_alerts row.
type fakeMember struct {
	id, group, alert, episode int64
	state                     string
	joined, startsAt          time.Time
	annotations               []byte
	ended                     *time.Time
	reason, text              string
	movedTo                   int64
}

// fakeEntry is a timeline_entries row.
type fakeEntry struct {
	id int64
	dbgen.InsertTimelineEntryParams
}

// fakeDB is the database of the package in memory, with the semantics of its queries: the routes, Alerts, Alert
// Groups, memberships, Timeline, timers and counter of one Organization.
type fakeDB struct {
	presentationQueries
	mu sync.Mutex
	// instance are the Instance labels of the Organization.
	instance []string
	routes   map[int64]*fakeRoute
	alerts   map[int64]*dbgen.ListChangedAlertsRow
	groups   map[int64]*dbgen.LockGroupsRow
	members  []*fakeMember
	entries  []*fakeEntry
	timers   map[string]time.Time
	// notices are the notice numbers of the timers, by the same key, and upserts how often each was set.
	notices  map[string]int64
	upserts  map[string]int
	counter  *int64
	notified int
	users    map[int64]dbgen.ListUserRefsRow
	accounts map[int64]dbgen.ListServiceAccountRefsRow
	ints     map[int64]dbgen.ListIntegrationRefsRow
	keys     map[int64][]string
	notes    []dbgen.ListTimelineNotesRow
	// noteRows are the notes rows InsertNote wrote, whose Alert Group ListTimelineNotes filters by.
	noteRows map[int64]dbgen.InsertNoteParams
	delivery []dbgen.ListTimelineDeliveryEventsRow
	audit    []auditdb.InsertAuditEntryParams
	nextID   int64
	fail     map[string]error
	calls    map[string]int
	locked   [][]int64
	// lockOrder are the Alert Groups each LockGroups locked, in the order it locked them.
	lockOrder [][]int64
	// storms are the locks of active Storms, in their order.
	storms []stormLock
	// before runs before a query of that name, for changes that race the transaction.
	before map[string]func()
	// details and summaries are the retention periods in days, timeZone organization.time_zone, workdayStart and
	// weekStart organization.workday_start and organization.week_start, and zones the profile time zones of Users.
	details, summaries      int64
	timeZone                string
	workdayStart, weekStart string
	zones                   map[int64]string
	// hints are the live-update hints sent, stats the rows the statistics queries answer.
	hints []db.Hint
	stats []dbgen.RouteStatisticsRow
	// statsArgs are the parameters of the last aggregation per subject, actorStats the rows ActorStatistics answers
	// and actorArgs its last parameters.
	statsArgs  dbgen.RouteStatisticsParams
	actorStats []dbgen.ActorStatisticsRow
	actorArgs  dbgen.ActorStatisticsParams
	// received are the receipt times of the Stored Snapshots, by id.
	received map[int64]time.Time
	// olderReplicaRefresh is the last refresh by a replica without support for Attach.
	olderReplicaRefresh time.Time
	// problems are the Alert Groups with a Delivery problem, by id.
	problems map[int64]bool
	// updates are the open_group_updates rows (updates_test.go), delivered the Destinations each Alert Group has a
	// delivery in, by its id, and following the Destinations that follow the Organization's button set.
	updates   []*fakeUpdate
	delivered map[int64][]int64
	following []int64
	// retired are the deliveries being retired, by Alert Group and Destination; pending the Alert Groups with a pending
	// delivery, whose final edit still waits once they resolved.
	retired map[[2]int64]bool
	pending map[int64]bool
	// runSteps are the steps of the runs of Escalation chains, by Alert Group (retention_test.go).
	runSteps map[int64]int
	// maintenance are the Maintenance windows of the Alert Groups kept back (maintenance_test.go).
	maintenance fakeMaintenance
	// teams are the Teams of the Alerts and of the Alert Groups (teams_test.go).
	teams fakeTeams
	// reach is what the reach of an Alert Group is computed from (events_test.go).
	reach fakeReach
	// pages are the Pages by Mention and their people (pages_test.go).
	pages fakePages
}

func newDB() *fakeDB {
	return &fakeDB{instance: []string{"pod", "instance", "container", "endpoint"}, routes: map[int64]*fakeRoute{},
		alerts: map[int64]*dbgen.ListChangedAlertsRow{}, groups: map[int64]*dbgen.LockGroupsRow{},
		timers: map[string]time.Time{}, notices: map[string]int64{}, upserts: map[string]int{},
		users:    map[int64]dbgen.ListUserRefsRow{},
		accounts: map[int64]dbgen.ListServiceAccountRefsRow{}, ints: map[int64]dbgen.ListIntegrationRefsRow{},
		keys: map[int64][]string{}, fail: map[string]error{}, calls: map[string]int{}, before: map[string]func(){},
		nextID: 100, details: 90, summaries: 730, timeZone: "UTC", workdayStart: "09:00", weekStart: "monday",
		zones: map[int64]string{}}
}

func (f *fakeDB) call(name string) error {
	f.calls[name]++
	if b := f.before[name]; b != nil {
		delete(f.before, name)
		f.mu.Unlock()
		b()
		f.mu.Lock()
	}
	return f.fail[name]
}

func (f *fakeDB) id() int64 {
	f.nextID++
	return f.nextID
}

func (f *fakeDB) InTx(_ context.Context, fn func(Queries) error) error { return fn(f) }

// DB is no connection: the tests' re-render step writes nothing.
func (f *fakeDB) DB() DBTX { return nil }

func (f *fakeDB) GetSnapshotReceivedAt(_ context.Context, arg dbgen.GetSnapshotReceivedAtParams) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetSnapshotReceivedAt"); err != nil {
		return time.Time{}, err
	}
	at, ok := f.received[arg.ID]
	if !ok || arg.OrgID != orgID {
		return time.Time{}, pgx.ErrNoRows
	}
	return at, nil
}

func (f *fakeDB) GetGroupingSettings(context.Context, int64) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.instance, f.call("GetGroupingSettings")
}

func (f *fakeDB) ListChangedAlerts(_ context.Context, arg dbgen.ListChangedAlertsParams) (
	[]dbgen.ListChangedAlertsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListChangedAlerts"); err != nil {
		return nil, err
	}
	var out []dbgen.ListChangedAlertsRow
	ts := f.teamsOf()
	for _, id := range arg.Ids {
		if a := f.alerts[id]; a != nil && !slices.ContainsFunc(out, func(r dbgen.ListChangedAlertsRow) bool {
			return r.ID == id
		}) {
			row := *a
			row.NoTeams = len(ts.alerts[id]) == 0 && ts.unknown[id] == ""
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *fakeDB) ListFiringMemberships(_ context.Context, arg dbgen.ListFiringMembershipsParams) (
	[]dbgen.ListFiringMembershipsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListFiringMemberships"); err != nil {
		return nil, err
	}
	var out []dbgen.ListFiringMembershipsRow
	for _, m := range f.members {
		if m.state == "firing" && slices.Contains(arg.AlertIds, m.alert) {
			out = append(out, dbgen.ListFiringMembershipsRow{ID: m.id, AlertGroupID: m.group, AlertID: m.alert,
				Episode: m.episode, StartsAt: m.startsAt, Annotations: m.annotations})
		}
	}
	return out, nil
}

func (f *fakeDB) LockRoutes(_ context.Context, arg dbgen.LockRoutesParams) ([]dbgen.LockRoutesRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockRoutes"); err != nil {
		return nil, err
	}
	var out []dbgen.LockRoutesRow
	for _, id := range arg.Ids {
		if r := f.routes[id]; r != nil && !r.deleted {
			out = append(out, r.LockRoutesRow)
		}
	}
	return out, nil
}

func (f *fakeDB) LockDefaultRoute(context.Context, int64) (dbgen.LockDefaultRouteRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockDefaultRoute"); err != nil {
		return dbgen.LockDefaultRouteRow{}, err
	}
	for _, r := range f.routes {
		if r.IsDefault {
			return dbgen.LockDefaultRouteRow(r.LockRoutesRow), nil
		}
	}
	return dbgen.LockDefaultRouteRow{}, pgx.ErrNoRows
}

func (f *fakeDB) GetRoutePolicy(_ context.Context, arg dbgen.GetRoutePolicyParams) (dbgen.GetRoutePolicyRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetRoutePolicy"); err != nil {
		return dbgen.GetRoutePolicyRow{}, err
	}
	r := f.routes[arg.ID]
	if r == nil {
		return dbgen.GetRoutePolicyRow{}, pgx.ErrNoRows
	}
	return dbgen.GetRoutePolicyRow(r.LockRoutesRow), nil
}

func (f *fakeDB) GetTimerPolicy(_ context.Context, arg dbgen.GetTimerPolicyParams) (dbgen.GetTimerPolicyRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetTimerPolicy"); err != nil {
		return dbgen.GetTimerPolicyRow{}, err
	}
	r := f.routes[arg.ID]
	if r == nil || arg.OrgID != orgID {
		return dbgen.GetTimerPolicyRow{}, pgx.ErrNoRows
	}
	p := r.timers
	p.LoudEvents = r.LoudEvents
	return p, nil
}

func (f *fakeDB) FindOpenGroup(_ context.Context, arg dbgen.FindOpenGroupParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("FindOpenGroup"); err != nil {
		return 0, err
	}
	for _, g := range f.sortedGroups() {
		if g.RouteID == arg.RouteID && bytes.Equal(g.GroupKeySha256, arg.GroupKeySha256) && g.Status != "resolved" &&
			!g.MovedFromRouteID.Valid {
			return g.ID, nil
		}
	}
	return 0, pgx.ErrNoRows
}

func (f *fakeDB) FindReopenableGroup(_ context.Context, arg dbgen.FindReopenableGroupParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("FindReopenableGroup"); err != nil {
		return 0, err
	}
	var best *dbgen.LockGroupsRow
	for _, g := range f.sortedGroups() {
		if g.RouteID == arg.RouteID && bytes.Equal(g.GroupKeySha256, arg.GroupKeySha256) && g.ReopenDeadline.Valid &&
			g.ReopenDeadline.Time.After(arg.Now) && (best == nil || !g.ResolvedAt.Time.Before(best.ResolvedAt.Time)) {
			best = g
		}
	}
	if best == nil {
		return 0, pgx.ErrNoRows
	}
	return best.ID, nil
}

func (f *fakeDB) sortedGroups() []*dbgen.LockGroupsRow {
	var out []*dbgen.LockGroupsRow
	for _, g := range f.groups {
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b *dbgen.LockGroupsRow) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func (f *fakeDB) PeekGroup(_ context.Context, arg dbgen.PeekGroupParams) (dbgen.PeekGroupRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("PeekGroup"); err != nil {
		return dbgen.PeekGroupRow{}, err
	}
	g := f.groups[arg.ID]
	if g == nil {
		return dbgen.PeekGroupRow{}, pgx.ErrNoRows
	}
	return dbgen.PeekGroupRow{RouteID: g.RouteID, GraceDeadline: g.GraceDeadline}, nil
}

func (f *fakeDB) LockGroups(_ context.Context, arg dbgen.LockGroupsParams) ([]dbgen.LockGroupsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockGroups"); err != nil {
		return nil, err
	}
	f.locked = append(f.locked, slices.Clone(arg.Ids))
	// As the query: add the main Alert Group of each attached one. When the main one was requested too, include
	// every attached Alert Group below the highest requested id so following can take the rest in order.
	ids := slices.Clone(arg.Ids)
	last := map[int64]int64{}
	for _, id := range arg.Ids {
		if g := f.groups[id]; g != nil && g.AttachedToID.Valid {
			main := g.AttachedToID.Int64
			ids = append(ids, main)
			last[main] = max(last[main], id)
		}
	}
	for main, high := range last {
		if !slices.Contains(arg.Ids, main) {
			continue
		}
		for _, g := range f.groups {
			if g.AttachedToID == i8(main) && g.ID < high {
				ids = append(ids, g.ID)
			}
		}
	}
	var out []dbgen.LockGroupsRow
	for _, id := range ids {
		if g := f.groups[id]; g != nil && !slices.ContainsFunc(out, func(r dbgen.LockGroupsRow) bool {
			return r.ID == id
		}) {
			out = append(out, *g)
		}
	}
	family := func(r dbgen.LockGroupsRow) (int64, int) {
		if r.AttachedToID.Valid {
			return r.AttachedToID.Int64, 1
		}
		return r.ID, 0
	}
	slices.SortFunc(out, func(a, b dbgen.LockGroupsRow) int {
		am, aa := family(a)
		bm, ba := family(b)
		return cmp.Or(cmp.Compare(am, bm), cmp.Compare(aa, ba), cmp.Compare(a.ID, b.ID))
	})
	order := make([]int64, len(out))
	for i, r := range out {
		order[i] = r.ID
	}
	f.lockOrder = append(f.lockOrder, order)
	return out, nil
}

func (f *fakeDB) EnsureCounter(context.Context, int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("EnsureCounter"); err != nil {
		return err
	}
	if f.counter == nil {
		f.counter = new(int64)
	}
	return nil
}

// SavepointGrouping and RollbackGrouping are counted; the fake writes nothing grouping would roll back, since a join
// without the counter row only reads and locks before it falls back.
func (f *fakeDB) SavepointGrouping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.call("SavepointGrouping")
}

func (f *fakeDB) RollbackGrouping(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.call("RollbackGrouping")
}

func (f *fakeDB) LockRouteStorm(_ context.Context, arg dbgen.LockRouteStormParams) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockRouteStorm"); err != nil {
		return nil, err
	}
	f.storms = append(f.storms, stormLock{route: arg.RouteID, update: true})
	return nil, nil
}

func (f *fakeDB) ShareRouteStorm(_ context.Context, arg dbgen.ShareRouteStormParams) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ShareRouteStorm"); err != nil {
		return nil, err
	}
	f.storms = append(f.storms, stormLock{route: arg.RouteID})
	return nil, nil
}

// stormLock is a lock of the active Storm of a Route, for update or shared.
type stormLock struct {
	route  int64
	update bool
}

func (f *fakeDB) LockCounter(context.Context, int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockCounter"); err != nil {
		return 0, err
	}
	if f.counter == nil {
		return 0, pgx.ErrNoRows
	}
	return *f.counter, nil
}

func (f *fakeDB) NextNumber(context.Context, int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("NextNumber"); err != nil {
		return 0, err
	}
	*f.counter++
	return *f.counter, nil
}

func (f *fakeDB) InsertGroup(_ context.Context, arg dbgen.InsertGroupParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertGroup"); err != nil {
		return 0, err
	}
	id := f.id()
	f.groups[id] = &dbgen.LockGroupsRow{ID: id, PublicID: arg.PublicID, Number: arg.Number, RouteID: arg.RouteID,
		GroupKeyLabels: arg.GroupKeyLabels, GroupKeyValues: arg.GroupKeyValues, GroupKeySha256: arg.GroupKeySha256,
		Title: arg.Title, TitleFromGroupKey: arg.TitleFromGroupKey, Summary: arg.Summary, Description: arg.Description,
		CommonLabels:      arg.CommonLabels,
		CommonAnnotations: arg.CommonAnnotations, IntegrationIds: arg.IntegrationIds, Status: "firing",
		SeverityLevel: arg.SeverityLevel, Urgent: arg.Urgent, FiringAgainAfterID: arg.FiringAgainAfterID,
		CreatedAt: arg.CreatedAt, LastChangedAt: arg.CreatedAt}
	return id, nil
}

func (f *fakeDB) SaveGroup(_ context.Context, a dbgen.SaveGroupParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SaveGroup"); err != nil {
		return err
	}
	if a.Unclaimed && a.Status != "firing" {
		return errors.New(`new row for relation "alert_groups" violates check constraint "alert_groups_unclaimed_check"`)
	}
	g := f.groups[a.ID]
	g.RouteID, g.MovedFromRouteID, g.Title, g.TitleFromGroupKey, g.Summary = a.RouteID, a.MovedFromRouteID, a.Title,
		a.TitleFromGroupKey, a.Summary
	g.Description = a.Description
	g.CommonLabels, g.CommonAnnotations, g.IntegrationIds, g.Status = a.CommonLabels, a.CommonAnnotations,
		a.IntegrationIds, a.Status
	g.SeverityLevel, g.Urgent, g.OwnerUserID, g.AcknowledgedAt = a.SeverityLevel, a.Urgent, a.OwnerUserID,
		a.AcknowledgedAt
	g.SnoozeUntil, g.SnoozeNoEnd, g.SnoozedWhileUrgent = a.SnoozeUntil, a.SnoozeNoEnd, a.SnoozedWhileUrgent
	g.SnoozedByUserID, g.SnoozedByServiceAccountID = a.SnoozedByUserID, a.SnoozedByServiceAccountID
	g.FiringAlertCount, g.ResolvedAlertCount, g.ReopenCount = a.FiringAlertCount, a.ResolvedAlertCount, a.ReopenCount
	g.ResolvedAt, g.ResolvedByKind, g.ResolvedByUserID = a.ResolvedAt, a.ResolvedByKind, a.ResolvedByUserID
	g.ResolvedByServiceAccountID, g.ResolveReason, g.ResolveReasonText = a.ResolvedByServiceAccountID,
		a.ResolveReason, a.ResolveReasonText
	g.ReopenDeadline, g.PriorStatus, g.PriorOwnerUserID = a.ReopenDeadline, a.PriorStatus, a.PriorOwnerUserID
	g.PriorSnoozeUntil, g.PriorSnoozeNoEnd, g.PriorSnoozedWhileUrgent = a.PriorSnoozeUntil, a.PriorSnoozeNoEnd,
		a.PriorSnoozedWhileUrgent
	g.PriorSnoozedByUserID, g.PriorSnoozedByServiceAccountID = a.PriorSnoozedByUserID,
		a.PriorSnoozedByServiceAccountID
	g.GraceDeadline, g.EventSeq, g.LastChangedAt = a.GraceDeadline, a.EventSeq, a.LastChangedAt
	g.FirstAcknowledgedAt, g.FirstAcknowledgedByUserID = a.FirstAcknowledgedAt, a.FirstAcknowledgedByUserID
	g.FirstPublishedAt, g.AckTimeoutStartedAt, g.AckTimeoutNoticesSent = a.FirstPublishedAt, a.AckTimeoutStartedAt,
		a.AckTimeoutNoticesSent
	g.Unclaimed, g.RemindersSent, g.RemindersUnanswered = a.Unclaimed, a.RemindersSent, a.RemindersUnanswered
	g.LastReminderAt, g.OwnerAnsweredAt = a.LastReminderAt, a.OwnerAnsweredAt
	g.ChainGeneration, g.KeptBack, g.AttachedToID = a.ChainGeneration, a.KeptBack, a.AttachedToID
	g.ResolvedWithID = a.ResolvedWithID
	if a.AttachedToID.Valid && a.AttachedToID.Int64 == a.ID {
		return errors.New(`new row for relation "alert_groups" violates check constraint "alert_groups_attached_to_check"`)
	}
	if a.CreatedKeptBack && !slices.Contains(f.maintenance.created, a.ID) {
		f.maintenance.created = append(f.maintenance.created, a.ID)
	}
	return nil
}

func (f *fakeDB) SetChainGeneration(_ context.Context, a dbgen.SetChainGenerationParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SetChainGeneration"); err != nil || a.OrgID != orgID {
		return err
	}
	f.groups[a.ID].ChainGeneration = a.ChainGeneration
	return nil
}

func (f *fakeDB) IsActiveUser(_ context.Context, arg dbgen.IsActiveUserParams) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("IsActiveUser"); err != nil {
		return false, err
	}
	return f.users[arg.ID].Status == "active", nil
}

func (f *fakeDB) InsertMemberships(_ context.Context, arg dbgen.InsertMembershipsParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertMemberships"); err != nil {
		return err
	}
	for i := range arg.AlertIds {
		for _, m := range f.members {
			if m.alert == arg.AlertIds[i] && m.state == "firing" {
				return errors.New("alert_group_alerts_firing_key")
			}
		}
		f.members = append(f.members, &fakeMember{id: f.id(), group: arg.AlertGroupIds[i], alert: arg.AlertIds[i],
			episode: arg.Episodes[i], state: "firing", joined: arg.JoinedAt, startsAt: arg.StartsAts[i],
			annotations: arg.Annotations[i]})
	}
	return nil
}

func (f *fakeDB) member(id int64) *fakeMember {
	for _, m := range f.members {
		if m.id == id {
			return m
		}
	}
	return nil
}

func (f *fakeDB) ResolveMemberships(_ context.Context, arg dbgen.ResolveMembershipsParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ResolveMemberships"); err != nil {
		return err
	}
	for i, id := range arg.Ids {
		if m := f.member(id); m != nil && m.state == "firing" {
			m.state, m.ended, m.reason, m.text = "resolved", &arg.EndedAt, arg.Reasons[i], arg.ReasonTexts[i]
		}
	}
	return nil
}

func (f *fakeDB) MoveMemberships(_ context.Context, arg dbgen.MoveMembershipsParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("MoveMemberships"); err != nil {
		return err
	}
	for i, id := range arg.Ids {
		if m := f.member(id); m != nil && m.state == "firing" {
			m.state, m.ended, m.movedTo = "moved", &arg.EndedAt, arg.MovedTos[i]
		}
	}
	return nil
}

func (f *fakeDB) UpdateMemberships(_ context.Context, arg dbgen.UpdateMembershipsParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("UpdateMemberships"); err != nil {
		return err
	}
	for i, id := range arg.Ids {
		if m := f.member(id); m != nil {
			m.startsAt, m.annotations = arg.StartsAts[i], arg.Annotations[i]
		}
	}
	return nil
}

func (f *fakeDB) ListGroupFiringAlerts(_ context.Context, arg dbgen.ListGroupFiringAlertsParams) (
	[]dbgen.ListGroupFiringAlertsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListGroupFiringAlerts"); err != nil {
		return nil, err
	}
	var out []dbgen.ListGroupFiringAlertsRow
	for _, m := range f.members {
		if m.state != "firing" || !slices.Contains(arg.AlertGroupIds, m.group) {
			continue
		}
		a := f.alerts[m.alert]
		out = append(out, dbgen.ListGroupFiringAlertsRow{ID: m.id, AlertGroupID: m.group, AlertID: m.alert,
			Episode: m.episode, StartsAt: m.startsAt, Annotations: m.annotations, IntegrationID: a.IntegrationID,
			Fingerprint: a.Fingerprint, Labels: a.Labels, StaticLabelConflicts: a.StaticLabelConflicts,
			SeverityLevel: a.SeverityLevel, Status: a.Status})
	}
	return out, nil
}

func (f *fakeDB) InsertTimelineEntry(_ context.Context, arg dbgen.InsertTimelineEntryParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertTimelineEntry"); err != nil {
		return err
	}
	f.entries = append(f.entries, &fakeEntry{id: f.id(), InsertTimelineEntryParams: arg})
	return nil
}

func (f *fakeDB) ListOpenGroupIDs(context.Context, int64) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListOpenGroupIDs"); err != nil {
		return nil, err
	}
	var out []int64
	for _, g := range f.sortedGroups() {
		if g.Status != "resolved" {
			out = append(out, g.ID)
		}
	}
	return out, nil
}

func (f *fakeDB) InsertDowntimeEntries(_ context.Context, arg dbgen.InsertDowntimeEntriesParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertDowntimeEntries"); err != nil {
		return err
	}
	for i, id := range arg.AlertGroupIds {
		f.entries = append(f.entries, &fakeEntry{id: f.id(), InsertTimelineEntryParams: dbgen.InsertTimelineEntryParams{
			OrgID: arg.OrgID, PublicID: arg.PublicIds[i], AlertGroupID: id, At: arg.At, Kind: "system",
			SystemEvent: pgtype.Text{String: "muster_unavailable", Valid: true}, Mentions: []string{},
			ActorKind: "system", Transport: "system", PeriodFrom: pgtype.Timestamptz{Time: arg.PeriodFrom, Valid: true},
			PeriodTo: pgtype.Timestamptz{Time: arg.PeriodTo, Valid: true}}})
	}
	return nil
}

func timerKey(group int64, kind string) string { return fmt.Sprintf("%s/%d", kind, group) }

func (f *fakeDB) UpsertTimer(_ context.Context, arg dbgen.UpsertTimerParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("UpsertTimer"); err != nil {
		return err
	}
	f.timers[timerKey(arg.AlertGroupID, arg.Kind)] = arg.Deadline
	f.notices[timerKey(arg.AlertGroupID, arg.Kind)] = arg.NoticeNumber.Int64
	f.upserts[timerKey(arg.AlertGroupID, arg.Kind)]++
	return nil
}

func (f *fakeDB) DeleteTimer(_ context.Context, arg dbgen.DeleteTimerParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DeleteTimer"); err != nil {
		return err
	}
	delete(f.timers, timerKey(arg.AlertGroupID, arg.Kind))
	delete(f.notices, timerKey(arg.AlertGroupID, arg.Kind))
	return nil
}

func (f *fakeDB) NotifyTimers(_ context.Context, channel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("NotifyTimers"); err != nil {
		return err
	}
	if channel == TimersChannel {
		f.notified++
	}
	return nil
}

func (f *fakeDB) LockRouteForMove(_ context.Context, arg dbgen.LockRouteForMoveParams) (dbgen.LockRouteForMoveRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockRouteForMove"); err != nil {
		return dbgen.LockRouteForMoveRow{}, err
	}
	for _, r := range f.routes {
		if r.PublicID == arg.PublicID && !r.deleted {
			return dbgen.LockRouteForMoveRow{ID: r.ID, PublicID: r.PublicID, Name: r.name, IsDefault: r.IsDefault}, nil
		}
	}
	return dbgen.LockRouteForMoveRow{}, pgx.ErrNoRows
}

func (f *fakeDB) ListOpenGroupsOfRoute(_ context.Context, arg dbgen.ListOpenGroupsOfRouteParams) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListOpenGroupsOfRoute"); err != nil {
		return nil, err
	}
	var out []int64
	for _, g := range f.sortedGroups() {
		if g.RouteID == arg.RouteID && g.Status != "resolved" && !g.MovedFromRouteID.Valid {
			out = append(out, g.ID)
		}
	}
	return out, nil
}

func (f *fakeDB) InsertAuditEntry(_ context.Context, arg auditdb.InsertAuditEntryParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertAuditEntry"); err != nil {
		return err
	}
	f.audit = append(f.audit, arg)
	return nil
}

func (f *fakeDB) byPublicID(publicID string) *dbgen.LockGroupsRow {
	for _, g := range f.groups {
		if g.PublicID == publicID {
			return g
		}
	}
	return nil
}

func (f *fakeDB) GetGroup(_ context.Context, arg dbgen.GetGroupParams) (dbgen.GetGroupRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetGroup"); err != nil {
		return dbgen.GetGroupRow{}, err
	}
	g := f.byPublicID(arg.PublicID)
	if g == nil {
		return dbgen.GetGroupRow{}, pgx.ErrNoRows
	}
	r := f.routes[g.RouteID]
	out := dbgen.GetGroupRow{ID: g.ID, PublicID: g.PublicID, Number: g.Number, Title: g.Title, Summary: g.Summary,
		Status: g.Status, SeverityLevel: g.SeverityLevel, Urgent: f.urgent(g), GroupKeyValues: g.GroupKeyValues,
		CommonLabels: g.CommonLabels, CommonAnnotations: g.CommonAnnotations, IntegrationIds: g.IntegrationIds,
		ReopenCount: g.ReopenCount, FiringAlertCount: g.FiringAlertCount, ResolvedAlertCount: g.ResolvedAlertCount,
		ResolvedAt: g.ResolvedAt, ResolvedByKind: g.ResolvedByKind, ResolvedByUserID: g.ResolvedByUserID,
		ResolvedByServiceAccountID: g.ResolvedByServiceAccountID, ResolveReason: g.ResolveReason,
		ResolveReasonText: g.ResolveReasonText, CreatedAt: g.CreatedAt, LastChangedAt: g.LastChangedAt,
		RoutePublicID: r.PublicID, RouteName: r.name, RetentionAlertDetailsDays: f.details,
		OwnerUserID: g.OwnerUserID, SnoozeUntil: g.SnoozeUntil, SnoozedByUserID: g.SnoozedByUserID,
		SnoozedByServiceAccountID: g.SnoozedByServiceAccountID, RouteDeleted: r.deleted,
		DeliveryProblem: f.problems[g.ID], Unclaimed: g.Unclaimed, ReminderPending: rowReminderPending(g),
		KeptBack: g.KeptBack}
	out.NewerPublicID, out.NewerNumber = f.newer(g)
	out.NextNoticeKind, out.NextNoticeAt = f.nextNotice(g.ID)
	if m := f.groups[g.AttachedToID.Int64]; g.AttachedToID.Valid && m != nil {
		out.AttachedToPublicID, out.AttachedToNumber, out.AttachedToTitle = m.PublicID, m.Number, m.Title
	}
	out.AttachedCount = f.attachedTo(g.ID)
	if w := f.groups[g.ResolvedWithID.Int64]; g.ResolvedWithID.Valid && w != nil {
		out.ResolvedWithPublicID, out.ResolvedWithNumber, out.ResolvedWithTitle = w.PublicID, w.Number, w.Title
	}
	if g.FiringAgainAfterID.Valid {
		out.FiringAgainAfterNumber = f.groups[g.FiringAgainAfterID.Int64].Number
	}
	for _, e := range f.entries {
		if e.AlertGroupID == g.ID && e.Event.String == "alert_replaced" {
			out.ReplacedLabel = e.ReplacedLabel.String
		}
	}
	for _, m := range f.members {
		if m.group == g.ID && m.state == "firing" {
			out.StillFiring++
		}
	}
	return out, nil
}

func (f *fakeDB) GetGroupID(_ context.Context, arg dbgen.GetGroupIDParams) (dbgen.GetGroupIDRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetGroupID"); err != nil {
		return dbgen.GetGroupIDRow{}, err
	}
	if g := f.byPublicID(arg.PublicID); g != nil {
		return dbgen.GetGroupIDRow{ID: g.ID, ResolvedAt: g.ResolvedAt, OwnerUserID: g.OwnerUserID, RetentionAlertDetailsDays: f.details}, nil
	}
	return dbgen.GetGroupIDRow{}, pgx.ErrNoRows
}

// urgent is the urgency of an Alert Group as the reads derive it: Urgent exactly when its stored Severity level is
// critical (C-26.FR-8).
func (f *fakeDB) urgent(g *dbgen.LockGroupsRow) bool {
	return g.SeverityLevel == "critical"
}

func (f *fakeDB) ListIntegrationRefs(_ context.Context, arg dbgen.ListIntegrationRefsParams) (
	[]dbgen.ListIntegrationRefsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListIntegrationRefs"); err != nil {
		return nil, err
	}
	var out []dbgen.ListIntegrationRefsRow
	for _, id := range arg.Ids {
		if r, ok := f.ints[id]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeDB) ListUserRefs(_ context.Context, arg dbgen.ListUserRefsParams) ([]dbgen.ListUserRefsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListUserRefs"); err != nil {
		return nil, err
	}
	var out []dbgen.ListUserRefsRow
	for _, id := range arg.Ids {
		if r, ok := f.users[id]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeDB) ListServiceAccountRefs(_ context.Context, arg dbgen.ListServiceAccountRefsParams) (
	[]dbgen.ListServiceAccountRefsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListServiceAccountRefs"); err != nil {
		return nil, err
	}
	var out []dbgen.ListServiceAccountRefsRow
	for _, id := range arg.Ids {
		if r, ok := f.accounts[id]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeDB) ListGroupAlerts(_ context.Context, arg dbgen.ListGroupAlertsParams) ([]dbgen.ListGroupAlertsRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListGroupAlerts"); err != nil {
		return nil, err
	}
	var out []dbgen.ListGroupAlertsRow
	for _, m := range f.members {
		ended := m.state != "firing"
		rank := int32(0)
		if ended {
			rank = 1
		}
		g := f.groups[m.group]
		own := m.group == arg.AlertGroupID
		attached := arg.IncludeAttached && g != nil && g.AttachedToID.Valid && g.AttachedToID.Int64 == arg.AlertGroupID
		seq := int64(0)
		if !own && g != nil {
			seq = g.Number
		}
		if (!own && !attached) || (!arg.AllStates && arg.Firing == ended) ||
			cmp.Or(cmp.Compare(seq, arg.AfterSeq), cmp.Compare(rank, arg.AfterRank), cmp.Compare(m.id, arg.AfterID)) <= 0 {
			continue
		}
		a := f.alerts[m.alert]
		row := dbgen.ListGroupAlertsRow{ID: m.id, Ended: ended, State: m.state, StartsAt: m.startsAt,
			Annotations: m.annotations, AlertID: a.ID, Fingerprint: a.Fingerprint, Labels: a.Labels,
			LastSeenAt: t0, IntegrationPublicID: "NTAAAAAAAAAAAA", IntegrationName: "lab", Seq: seq}
		if g != nil {
			row.AlertGroupPublicID, row.AlertGroupNumber, row.AlertGroupTitle = g.PublicID, g.Number, g.Title
		}
		if m.ended != nil {
			row.EndedAt = pgtype.Timestamptz{Time: *m.ended, Valid: true}
		}
		if m.reason != "" {
			row.ResolveReason = pgtype.Text{String: m.reason, Valid: true}
			row.ResolveReasonText = pgtype.Text{String: m.text, Valid: true}
		}
		if a.ID%2 == 0 {
			row.GeneratorUrl = pgtype.Text{String: "http://prometheus/graph", Valid: true}
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b dbgen.ListGroupAlertsRow) int {
		return cmp.Or(cmp.Compare(a.Seq, b.Seq), compareBool(a.Ended, b.Ended), cmp.Compare(a.ID, b.ID))
	})
	return out[:min(len(out), int(arg.Lim))], nil
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

func (f *fakeDB) ListAlertGroupKeys(_ context.Context, arg dbgen.ListAlertGroupKeysParams) (
	[]dbgen.ListAlertGroupKeysRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListAlertGroupKeys"); err != nil {
		return nil, err
	}
	var out []dbgen.ListAlertGroupKeysRow
	for _, id := range arg.AlertIds {
		for _, k := range f.keys[id] {
			out = append(out, dbgen.ListAlertGroupKeysRow{AlertID: id, GroupKey: k})
		}
	}
	return out, nil
}

// timeline lists the entries of a group after or before a position, in either order.
func (f *fakeDB) timeline(group int64, kinds []string, at pgtype.Timestamptz, source int32, id int64, desc bool,
	lim int32) []dbgen.ListTimelineDescRow {
	var out []dbgen.ListTimelineDescRow
	for _, e := range f.entries {
		if e.AlertGroupID != group || (len(kinds) > 0 && !slices.Contains(kinds, e.Kind)) {
			continue
		}
		if at.Valid {
			c := cmp.Or(e.At.Compare(at.Time), cmp.Compare(0, int(source)), cmp.Compare(e.id, id))
			if (desc && c >= 0) || (!desc && c <= 0) {
				continue
			}
		}
		out = append(out, dbgen.ListTimelineDescRow{ID: e.id, PublicID: e.PublicID, At: e.At, Kind: e.Kind,
			Event: e.Event, EventSeq: e.EventSeq, SystemEvent: e.SystemEvent, Loudness: e.Loudness,
			Mentions: e.Mentions, ActorKind: e.ActorKind, ActorUserID: e.ActorUserID,
			ActorServiceAccountID: e.ActorServiceAccountID, TokenName: e.TokenName, Transport: e.Transport,
			Reason: e.Reason, FromStatus: e.FromStatus, ToStatus: e.ToStatus, OwnerUserID: e.OwnerUserID,
			PreviousOwnerUserID: e.PreviousOwnerUserID, SnoozeUntil: e.SnoozeUntil, Fingerprints: e.Fingerprints,
			ReplacedLabel: e.ReplacedLabel, LabelConflicts: e.LabelConflicts, PeriodFrom: e.PeriodFrom,
			PeriodTo: e.PeriodTo, Detail: e.Detail, TeamID: e.TeamID, TeamRule: e.TeamRule,
			TeamMatcher: e.TeamMatcher, TeamValue: e.TeamValue, DestinationID: e.DestinationID,
			PagedUserIds: e.PagedUserIds, GatewayConnectionID: e.GatewayConnectionID,
			EscalationRunID: e.EscalationRunID, EscalationChainID: e.EscalationChainID, StepNumber: e.StepNumber,
			Assignees: e.Assignees, PageEveryone: e.PageEveryone, PageImportance: e.PageImportance,
			MaintenanceWindowID: e.MaintenanceWindowID, Cause: e.Cause, OtherAlertGroupID: e.OtherAlertGroupID,
			CausedByUserID: e.CausedByUserID, CausedByServiceAccountID: e.CausedByServiceAccountID})
	}
	slices.SortFunc(out, func(a, b dbgen.ListTimelineDescRow) int {
		c := cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID))
		if desc {
			return -c
		}
		return c
	})
	return out[:min(len(out), int(lim))]
}

func (f *fakeDB) ListTimelineDesc(_ context.Context, arg dbgen.ListTimelineDescParams) ([]dbgen.ListTimelineDescRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListTimelineDesc"); err != nil {
		return nil, err
	}
	return f.timeline(arg.AlertGroupID, arg.Kinds, arg.At, arg.Source, arg.ID, true, arg.Lim), nil
}

func (f *fakeDB) ListTimelineAsc(_ context.Context, arg dbgen.ListTimelineAscParams) ([]dbgen.ListTimelineAscRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListTimelineAsc"); err != nil {
		return nil, err
	}
	var out []dbgen.ListTimelineAscRow
	for _, r := range f.timeline(arg.AlertGroupID, arg.Kinds, arg.At, arg.Source, arg.ID, false, arg.Lim) {
		out = append(out, dbgen.ListTimelineAscRow(r))
	}
	return out, nil
}

// after reports whether the position (at, source, id) comes after the cursor in the order.
func after(at time.Time, source int, id int64, cur pgtype.Timestamptz, curSource int32, curID int64,
	desc bool) bool {
	if !cur.Valid {
		return true
	}
	c := cmp.Or(at.Compare(cur.Time), cmp.Compare(source, int(curSource)), cmp.Compare(id, curID))
	return (desc && c < 0) || (!desc && c > 0)
}

func (f *fakeDB) ListTimelineNotes(_ context.Context, arg dbgen.ListTimelineNotesParams) ([]dbgen.ListTimelineNotesRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListTimelineNotes"); err != nil {
		return nil, err
	}
	var out []dbgen.ListTimelineNotesRow
	for _, n := range f.notes {
		if r, ok := f.noteRows[n.ID]; ok && r.AlertGroupID != arg.AlertGroupID {
			continue
		}
		if after(n.CreatedAt, 1, n.ID, arg.At, arg.Source, arg.ID, arg.Descending) {
			out = append(out, n)
		}
	}
	return out[:min(len(out), int(arg.Lim))], nil
}

func (f *fakeDB) ListTimelineDeliveryEvents(_ context.Context, arg dbgen.ListTimelineDeliveryEventsParams) (
	[]dbgen.ListTimelineDeliveryEventsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListTimelineDeliveryEvents"); err != nil {
		return nil, err
	}
	var out []dbgen.ListTimelineDeliveryEventsRow
	for _, d := range f.delivery {
		if after(d.OccurredAt, 2, d.ID, arg.At, arg.Source, arg.ID, arg.Descending) {
			out = append(out, d)
		}
	}
	return out[:min(len(out), int(arg.Lim))], nil
}

func (f *fakeDB) CountOpenGroupsByRoute(context.Context, int64) ([]dbgen.CountOpenGroupsByRouteRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("CountOpenGroupsByRoute"); err != nil {
		return nil, err
	}
	counts := map[[2]string]int64{}
	for _, g := range f.groups {
		if g.Status != "resolved" {
			counts[[2]string{f.routes[g.RouteID].PublicID, g.Status}]++
		}
	}
	var out []dbgen.CountOpenGroupsByRouteRow
	for k, n := range counts {
		out = append(out, dbgen.CountOpenGroupsByRouteRow{PublicID: k[0], Status: k[1], Count: n})
	}
	return out, nil
}

func (f *fakeDB) ListRoutePublicIDs(context.Context, int64) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListRoutePublicIDs"); err != nil {
		return nil, err
	}
	var out []string
	for _, r := range f.routes {
		if !r.deleted {
			out = append(out, r.PublicID)
		}
	}
	return out, nil
}

// harness is a Service over the fake database at a manual business clock, with the log it writes.
type harness struct {
	db       *fakeDB
	svc      *Service
	clock    *clock.Manual
	log      *bytes.Buffer
	restamps [][]int64
	nextFP   int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{db: newDB(), clock: clock.NewManual(t0), log: &bytes.Buffer{}}
	logger := logging.New(h.log, logging.LevelInfo)
	h.svc = New(Config{OrgID: orgID, Store: h.db, Audit: audit.NewWriter(logger, h.clock), Business: h.clock,
		Real: clock.NewManual(t0), Log: logger, Restamp: func(_ context.Context, _ DBTX, ids []int64, _ int64) error {
			h.restamps = append(h.restamps, ids)
			return h.db.fail["Restamp"]
		}})
	h.svc.queries = func(dbgen.DBTX) Queries { return h.db }
	h.route(1, "RTDEFAAAAAAAAA", "Default", true, []string{"alertname"})
	h.route(2, "RTDBAAAAAAAAAA", "db", false, []string{"alertname", "cluster"})
	h.route(3, "RTNETAAAAAAAAA", "net", false, []string{"cluster"})
	h.db.ints[5] = dbgen.ListIntegrationRefsRow{ID: 5, PublicID: "NTAAAAAAAAAAAA", Name: "lab"}
	return h
}

// allLoud are the seven Loud events of the Paging profile, the loud_events of every Route of the tests unless one
// says otherwise (C-36.FR-8).
var allLoud = []string{"new_alert_group", "new_alerts", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent",
	"storm_started"}

// route adds a Route with the policy of the Paging profile.
func (h *harness) route(id int64, publicID, name string, isDefault bool, key []string) {
	h.db.routes[id] = &fakeRoute{LockRoutesRow: dbgen.LockRoutesRow{ID: id, PublicID: publicID, IsDefault: isDefault,
		MinimumSeverity: "none", GroupKey: key,
		ReopenWindowSeconds: 900, GracePeriodSeconds: 900, UrgentRiseRemovesAck: true,
		LoudEvents: slices.Clone(allLoud)}, name: name}
}

// alert adds a firing Alert on the Route with labels and annotations, at the Severity level, and returns its id.
func (h *harness) alert(route int64, level string, labels map[string]string, annotations ...string) int64 {
	h.nextFP++
	id := int64(h.nextFP)
	ann := map[string]string{}
	for i := 0; i+1 < len(annotations); i += 2 {
		ann[annotations[i]] = annotations[i+1]
	}
	lb, _ := json.Marshal(labels)
	ab, _ := json.Marshal(ann)
	h.db.alerts[id] = &dbgen.ListChangedAlertsRow{ID: id, IntegrationID: 5, IntegrationPublicID: h.db.ints[5].PublicID, Fingerprint: fingerprintOf(id),
		Labels: lb, Annotations: ab, Status: "firing", StartsAt: t0, Episode: 1,
		RouteID: pgtype.Int8{Int64: route, Valid: route != 0}, SeverityLevel: pgtype.Text{String: level, Valid: level != ""}}
	return id
}

func fingerprintOf(id int64) string { return fmt.Sprintf("fp%03d", id) }

// changes hands changes of one kind over as one Snapshot.
func (h *harness) changes(t *testing.T, kind ingest.ChangeKind, ids ...int64) ingest.Routed {
	t.Helper()
	out, err := h.apply(kind, ids...)
	if err != nil {
		t.Fatalf("%s %v: %v", kind, ids, err)
	}
	return out
}

func (h *harness) apply(kind ingest.ChangeKind, ids ...int64) (ingest.Routed, error) {
	var cs []ingest.AlertChange
	for _, id := range ids {
		c := ingest.AlertChange{Kind: kind, AlertID: id}
		if kind == ingest.ChangeResolved {
			c.Reason, c.ReasonText = "resolved", "resolved by Alertmanager"
		}
		cs = append(cs, c)
	}
	out, err := h.svc.AlertChanges(context.Background(), nil, cs)
	if err == nil && out.Committed != nil {
		out.Committed(context.Background())
	}
	return out, err
}

// resolve marks Alerts resolved and hands the resolutions over as one Snapshot.
func (h *harness) resolve(t *testing.T, ids ...int64) {
	t.Helper()
	for _, id := range ids {
		h.db.alerts[id].Status = "resolved"
	}
	h.changes(t, ingest.ChangeResolved, ids...)
}

// refire makes resolved Alerts fire again and hands the new firings over.
func (h *harness) refire(t *testing.T, ids ...int64) ingest.Routed {
	t.Helper()
	for _, id := range ids {
		h.db.alerts[id].Status = "firing"
		h.db.alerts[id].Episode++
	}
	return h.changes(t, ingest.ChangeFired, ids...)
}

// groupOf is the Alert Group an Alert fires in, or last fired in.
func (h *harness) groupOf(t *testing.T, alert int64) *dbgen.LockGroupsRow {
	t.Helper()
	var last *fakeMember
	for _, m := range h.db.members {
		if m.alert == alert {
			last = m
		}
	}
	if last == nil {
		t.Fatalf("alert %d is in no alert group", alert)
	}
	return h.db.groups[last.group]
}

// entriesOf are the Timeline entries of an Alert Group in order.
func (h *harness) entriesOf(g *dbgen.LockGroupsRow) []*fakeEntry {
	var out []*fakeEntry
	for _, e := range h.db.entries {
		if e.AlertGroupID == g.ID {
			out = append(out, e)
		}
	}
	return out
}

// last is the latest Timeline entry of an Alert Group.
func (h *harness) last(t *testing.T, g *dbgen.LockGroupsRow) *fakeEntry {
	t.Helper()
	es := h.entriesOf(g)
	if len(es) == 0 {
		t.Fatalf("alert group #%d has no timeline entries", g.Number)
	}
	return es[len(es)-1]
}

// events are the events, or system events, of the Timeline of an Alert Group.
func (h *harness) events(g *dbgen.LockGroupsRow) []string {
	var out []string
	for _, e := range h.entriesOf(g) {
		out = append(out, cmp.Or(e.Event.String, e.SystemEvent.String))
	}
	return out
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func i8(v int64) pgtype.Int8 { return pgtype.Int8{Int64: v, Valid: true} }

func txt(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }

// TestGroupRoundTrip: a locked row reads into a Group and writes back unchanged, the status to return to included.
func TestGroupRoundTrip(t *testing.T) {
	r := dbgen.LockGroupsRow{ID: 4, PublicID: "AGAAAAAAAAAAAA", Number: 3, RouteID: 2, MovedFromRouteID: i8(5),
		GroupKeyValues: []byte(`{"a":"1"}`), CommonLabels: []byte(`{"a":"1"}`), CommonAnnotations: []byte(`{}`),
		Title: "t", Summary: txt("s"), IntegrationIds: []int64{5}, Status: "resolved", SeverityLevel: "critical",
		Urgent: true, FiringAlertCount: 1, ResolvedAlertCount: 2, ReopenCount: 3, ResolvedAt: ts(t0),
		ResolvedByKind: txt("system"), ResolveReason: txt("gone"), ResolveReasonText: txt("gone"),
		ReopenDeadline: ts(t0.Add(time.Minute)), PriorStatus: txt("snoozed"), PriorSnoozeUntil: ts(t0),
		PriorSnoozeNoEnd: pgtype.Bool{Bool: false, Valid: true}, PriorSnoozedWhileUrgent: pgtype.Bool{Bool: true,
			Valid: true}, PriorSnoozedByServiceAccountID: i8(8), GraceDeadline: ts(t0), EventSeq: 9, LastChangedAt: t0,
		FirstAcknowledgedAt: ts(t0), FirstAcknowledgedByUserID: i8(7), AttachedToID: i8(6), ResolvedWithID: i8(5)}
	g, err := groupOf(r)
	if err != nil {
		t.Fatal(err)
	}
	p := g.saveParams(orgID)
	if p.ID != 4 || p.MovedFromRouteID != i8(5) || p.PriorStatus != txt("snoozed") ||
		p.PriorSnoozedByServiceAccountID != i8(8) || !p.PriorSnoozedWhileUrgent.Bool || p.EventSeq != 9 ||
		p.ResolveReason != txt("gone") || string(p.CommonLabels) != `{"a":"1"}` || p.Summary != txt("s") ||
		!p.GraceDeadline.Valid || p.ReopenCount != 3 || p.FirstAcknowledgedByUserID != i8(7) ||
		p.FirstAcknowledgedAt != ts(t0) || p.AttachedToID != i8(6) || p.ResolvedWithID != i8(5) {
		t.Errorf("params %+v", p)
	}
	if string(jsonOf(nil)) != `{}` {
		t.Error("jsonOf(nil)")
	}
}

// failing is a transition whose precondition refuses.
type failing struct{}

func (failing) precondition(*Group) error { return errBoom }

func (failing) apply(context.Context, Queries, *Group, *change) error { return nil }

// TestDispatch is ADR-0016's order: precondition, transition, Timeline, save, re-render; a refused precondition
// changes nothing; the counters and log lines run only once committed.
func TestDispatch(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	row := h.groupOf(t, a)
	g, _ := groupOf(*row)
	var after committed
	if err := h.svc.d.dispatch(t.Context(), h.db, g, System, failing{}, &after); !errors.Is(err, errBoom) ||
		len(after) != 0 {
		t.Errorf("refused = %v", err)
	}
	var rendered []int64
	h.svc.d.rerender = func(_ context.Context, _ Queries, r Rendering) error {
		rendered = append(rendered, r.Group.ID)
		return nil
	}
	if err := h.svc.d.dispatch(t.Context(), h.db, g, System, moveToDefault{from: 2, to: 1, route: &routeInfo{}, alerts: g.Severity}, &after); err != nil ||
		!slices.Equal(rendered, []int64{row.ID}) || row.RouteID != 1 {
		t.Errorf("moved = %v, rendered %v", err, rendered)
	}
	// A Route template that failed while rendering is recorded as the system entry fallback_template_used, by the
	// system, once the re-render step returned; a failed record fails the change.
	h.svc.d.rerender = func(_ context.Context, _ Queries, r Rendering) error {
		r.Fallback(TemplateFailure{Template: "root_message", Detail: "root_message template failed: line 1: x"})
		return nil
	}
	g.MovedFromRouteID, g.RouteID = nil, 2
	entries := len(h.db.entries)
	if err := h.svc.d.dispatch(t.Context(), h.db, g, Actor{Kind: audit.ActorUser, Transport: audit.TransportUI, Person: alice.Actor}, moveToDefault{from: 2, to: 1, route: &routeInfo{}, alerts: g.Severity}, &after); err != nil {
		t.Fatal(err)
	}
	if e := h.db.entries[len(h.db.entries)-1]; len(h.db.entries) != entries+2 || e.Kind != string(KindSystem) ||
		e.SystemEvent.String != "fallback_template_used" || e.Detail.String != "root_message template failed: line 1: x" ||
		e.ActorKind != "system" || e.Event.Valid {
		t.Errorf("fallback entry %+v", e)
	}
	h.db.fail["InsertTimelineEntry"] = errBoom
	g.MovedFromRouteID, g.RouteID = nil, 2
	if err := h.svc.d.dispatch(t.Context(), h.db, g, System, moveToDefault{from: 2, to: 1, route: &routeInfo{}, alerts: g.Severity}, &after); !errors.Is(err,
		errBoom) {
		t.Errorf("a failed fallback entry = %v", err)
	}
	delete(h.db.fail, "InsertTimelineEntry")
	h.svc.d.rerender = func(context.Context, Queries, Rendering) error { return errBoom }
	g.MovedFromRouteID = nil
	g.RouteID = 2
	if err := h.svc.d.dispatch(t.Context(), h.db, g, System, moveToDefault{from: 2, to: 1, route: &routeInfo{}, alerts: g.Severity}, &after); !errors.Is(err,
		errBoom) {
		t.Errorf("a failed re-render = %v", err)
	}
	h.svc.d.rerender = nil
	h.db.fail["GetRoutePolicy"] = errBoom
	b := h.alert(2, "warning", map[string]string{"alertname": "B", "cluster": "x"})
	if _, err := h.apply(ingest.ChangeFired, b); !errors.Is(err, errBoom) {
		t.Errorf("a status change without its route = %v", err)
	}
}

// TestRerender is the re-render step of S-034: delivery gets, in the dispatcher's transaction, the changed Alert Group,
// the actor, the lifecycle events recorded with their numbers, rows and fingerprints, and the receipt time of the
// Stored Snapshot behind them, read once per transaction; a Command or a timer has none.
func TestRerender(t *testing.T) {
	h := newHarness(t)
	received := t0.Add(-3 * time.Second)
	h.db.received = map[int64]time.Time{77: received}
	var got []Rendering
	var afterCommit []bool
	h.svc.SetRerender(func(_ context.Context, tx DBTX, r Rendering) error {
		if tx != nil {
			t.Errorf("tx = %v", tx)
		}
		got = append(got, r)
		// What the re-render queues runs once the change committed, not inside it.
		i := len(afterCommit)
		afterCommit = append(afterCommit, false)
		r.After(func(context.Context) { afterCommit[i] = true })
		if afterCommit[i] {
			t.Error("the queued function ran inside the transaction")
		}
		return nil
	})
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "job": "j2"})
	ctx := withSnapshot(t.Context(), 77, time.Time{})
	for _, id := range []int64{a, b} {
		routed, err := h.svc.AlertChanges(ctx, nil, []ingest.AlertChange{{Kind: ingest.ChangeFired, AlertID: id,
			StoredSnapshotID: 77}})
		if err != nil {
			t.Fatal(err)
		}
		if routed.Committed == nil {
			t.Fatal("nothing to run once the snapshot committed")
		}
		routed.Committed(t.Context())
	}
	if len(got) != 2 || !slices.Equal(afterCommit, []bool{true, true}) {
		t.Fatalf("renderings %+v, after commit %v", got, afterCommit)
	}
	c, j := got[0], got[1]
	if c.ReceivedAt == nil || !c.ReceivedAt.Equal(received) || c.Actor.Kind != audit.ActorSystem ||
		len(c.Events) != 1 || c.Events[0].Event != EventCreated || c.Events[0].Seq != 1 ||
		c.Events[0].Loudness != Loud || !slices.Equal(c.Events[0].Mentions, []Mention{MentionNewAlertGroup}) ||
		len(c.Events[0].Fingerprints) != 1 {
		t.Errorf("created %+v", c)
	}
	if j.Group.ID != c.Group.ID || len(j.Events) != 1 || j.Events[0].Event != EventAlertsAdded ||
		j.Events[0].Variant != VariantFiring || j.Events[0].Seq != 2 || j.ReceivedAt == nil {
		t.Errorf("joined %+v", j)
	}
	if h.db.calls["GetSnapshotReceivedAt"] != 2 {
		t.Errorf("read the receipt %d times", h.db.calls["GetSnapshotReceivedAt"])
	}
	// A note is a lifecycle event too; a Command has no Snapshot.
	got = nil
	g := h.groupOf(t, a)
	if _, err := h.svc.AddNote(t.Context(), alice, g.PublicID, "looking"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ReceivedAt != nil || len(got[0].Events) != 1 ||
		got[0].Events[0].Event != EventNoteAdded || got[0].Events[0].Seq != 3 {
		t.Errorf("note %+v", got)
	}
	// A Snapshot that cannot be read fails the change.
	h.db.fail["GetSnapshotReceivedAt"] = errBoom
	other := h.alert(3, "warning", map[string]string{"alertname": "B", "cluster": "y"})
	if _, err := h.svc.AlertChanges(t.Context(), nil, []ingest.AlertChange{{Kind: ingest.ChangeFired, AlertID: other,
		StoredSnapshotID: 78}}); !errors.Is(err, errBoom) {
		t.Errorf("unread snapshot = %v", err)
	}
	// A change that carries when its Snapshot was received is not read.
	got = nil
	at := received.Add(time.Second)
	carried := h.alert(3, "warning", map[string]string{"alertname": "C", "cluster": "z"})
	if _, err := h.svc.AlertChanges(t.Context(), nil, []ingest.AlertChange{{Kind: ingest.ChangeFired,
		AlertID: carried, StoredSnapshotID: 78, ReceivedAt: at}}); err != nil || len(got) != 1 || got[0].ReceivedAt == nil ||
		!got[0].ReceivedAt.Equal(at) {
		t.Errorf("a carried receipt = %v, renderings %+v", err, got)
	}
	if withSnapshot(t.Context(), 0, at) != t.Context() {
		t.Error("a change without a snapshot carries one")
	}
}

// TestMove is C-09.FR-19, C-09.AC-9 and C-08.FR-9: the open Alert Groups of a Route move to the Default route with a
// moved_to_default_route entry each and one Audit log entry; a moved Alert Group keeps its key values, takes no new
// Alert and stays open beside an Alert Group of the Default route with the same values.
func TestMove(t *testing.T) {
	h := newHarness(t)
	h.db.routes[2].GroupKey = []string{"alertname"}
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	b := h.alert(2, "warning", map[string]string{"alertname": "B", "cluster": "x"})
	c := h.alert(2, "warning", map[string]string{"alertname": "C", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a, b, c)
	h.resolve(t, c)
	by := Requester{Actor: audit.User(1, "SRAAAAAAAAAAAA"), Transport: audit.TransportUI}
	n, err := h.svc.MoveOpenAlertGroups(t.Context(), by, "rtdbaaaaaaaaaa")
	if err != nil || n != 2 {
		t.Fatalf("moved %d, %v", n, err)
	}
	ga := h.groupOf(t, a)
	e := h.last(t, ga)
	if ga.RouteID != 1 || ga.MovedFromRouteID.Int64 != 2 || ga.Status != "firing" ||
		string(ga.GroupKeyValues) != `{"alertname":"A"}` || e.Event.String != "moved_to_default_route" ||
		e.SystemEvent.String != "moved_to_default_route" || e.Kind != "system" || e.Loudness.String != "quiet" {
		t.Errorf("moved %+v, entry %+v", ga, e.InsertTimelineEntryParams)
	}
	if h.groupOf(t, c).RouteID != 2 {
		t.Error("moved a resolved alert group")
	}
	au := h.db.audit[len(h.db.audit)-1]
	if au.Action != ActionOpenAlertGroupsMoved || au.ResourcePublicID.String != "RTDBAAAAAAAAAA" ||
		au.ResourceName.String != "db" || string(au.Details) != `{"count":2}` {
		t.Errorf("audit %+v", au)
	}
	// An Alert of the Default route with the same key values starts an Alert Group of its own.
	d := h.alert(1, "warning", map[string]string{"alertname": "A"})
	h.changes(t, ingest.ChangeFired, d)
	if gd := h.groupOf(t, d); gd == ga || gd.RouteID != 1 {
		t.Error("a moved alert group took a new alert")
	}
	if n, err := h.svc.MoveOpenAlertGroups(t.Context(), by, "RTDBAAAAAAAAAA"); err != nil || n != 0 {
		t.Errorf("again: %d, %v", n, err)
	}
	for id, want := range map[string]error{"bad": ErrRouteNotFound, "RTZZZZZZZZZZZZ": ErrRouteNotFound,
		"RTDEFAAAAAAAAA": ErrDefaultRoute} {
		if _, err := h.svc.MoveOpenAlertGroups(t.Context(), by, id); !errors.Is(err, want) {
			t.Errorf("%s = %v", id, err)
		}
	}
	for _, q := range []string{"LockRouteForMove", "LockDefaultRoute", "ListOpenGroupsOfRoute", "LockGroups",
		"ListFiringLevels", "InsertTimelineEntry", "InsertAuditEntry"} {
		h := newHarness(t)
		h.changes(t, ingest.ChangeFired, h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"}))
		h.db.fail[q] = errBoom
		if _, err := h.svc.MoveOpenAlertGroups(t.Context(), by, "RTDBAAAAAAAAAA"); !errors.Is(err, errBoom) {
			t.Errorf("%s failing = %v", q, err)
		}
	}
}

// TestMoveMinimumSeverity is C-26.FR-8 for a move to the Default route: the level of a moved Alert Group follows the
// Default route's Minimum severity: a rise records the Quiet entry of the Minimum severity, a fall nothing.
func TestMoveMinimumSeverity(t *testing.T) {
	h := newHarness(t)
	h.db.routes[2].MinimumSeverity = "critical"
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	by := Requester{Actor: audit.User(1, "SRAAAAAAAAAAAA"), Transport: audit.TransportUI}
	if g.SeverityLevel != "critical" {
		t.Fatalf("before the move %+v", g)
	}
	if _, err := h.svc.MoveOpenAlertGroups(t.Context(), by, "RTDBAAAAAAAAAA"); err != nil {
		t.Fatal(err)
	}
	if g.RouteID != 1 || g.SeverityLevel != "warning" || g.Urgent || h.last(t, g).Event.String != "moved_to_default_route" {
		t.Errorf("a fall: %+v %v", g, h.events(g))
	}
	h = newHarness(t)
	h.db.routes[1].MinimumSeverity = "critical"
	a = h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g = h.groupOf(t, a)
	h.acknowledge(g)
	if _, err := h.svc.MoveOpenAlertGroups(t.Context(), by, "RTDBAAAAAAAAAA"); err != nil {
		t.Fatal(err)
	}
	if e := h.last(t, g); g.SeverityLevel != "critical" || !g.Urgent || g.Status != "acknowledged" ||
		e.Event.String != "urgency_raised" || e.Loudness.String != "quiet" || e.Reason.String != ReasonMinimumSeverity {
		t.Errorf("a rise: %+v %v", g, h.events(g))
	}
}

// TestDowntime is C-09.FR-18, C-02.FR-12 and C-09.AC-11: every open Alert Group gets a muster_unavailable entry with
// the period; resolved ones do not.
func TestDowntime(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	b := h.alert(2, "warning", map[string]string{"alertname": "B", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a, b)
	h.resolve(t, b)
	from, to := t0.Add(-10*time.Minute), t0
	if err := h.svc.RecordDowntime(t.Context(), nil, from, to); err != nil {
		t.Fatal(err)
	}
	e := h.last(t, h.groupOf(t, a))
	if e.SystemEvent.String != "muster_unavailable" || e.Kind != "system" || e.Event.Valid ||
		!e.PeriodFrom.Time.Equal(from) || !e.PeriodTo.Time.Equal(to) || !strings.HasPrefix(e.PublicID, "TE") {
		t.Errorf("entry %+v", e.InsertTimelineEntryParams)
	}
	if h.last(t, h.groupOf(t, b)).SystemEvent.Valid {
		t.Error("a resolved alert group got the entry")
	}
	h.resolve(t, a)
	if err := h.svc.RecordDowntime(t.Context(), nil, from, to); err != nil || h.db.calls["InsertDowntimeEntries"] != 1 {
		t.Errorf("no open alert groups: %v", err)
	}
	for _, q := range []string{"ListOpenGroupIDs", "InsertDowntimeEntries"} {
		h := newHarness(t)
		h.changes(t, ingest.ChangeFired, h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"}))
		h.db.fail[q] = errBoom
		if err := h.svc.RecordDowntime(t.Context(), nil, from, to); !errors.Is(err, errBoom) {
			t.Errorf("%s failing = %v", q, err)
		}
	}
}

// TestGet is C-09.FR-1, FR-10, FR-14 and C-09.AC-4: getAlertGroup reads the status, Route, Integrations, title,
// summary, Severity level, counts, the resolution with its reason and the notices.
func TestGet(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x", "pod": "1"}, "summary", "s")
	h.changes(t, ingest.ChangeFired, a)
	b := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "pod": "2"})
	h.changes(t, ingest.ChangeFired, b)
	g := h.groupOf(t, a)
	v, err := h.svc.Get(t.Context(), strings.ToLower(g.PublicID))
	if err != nil {
		t.Fatal(err)
	}
	if v.Number != 1 || v.Title != "A" || *v.Summary != "s" || v.Status != StatusFiring || v.Severity != "critical" ||
		!v.Urgent || v.Route != (Ref{PublicID: "RTDBAAAAAAAAAA", Name: "db"}) || len(v.Integrations) != 1 ||
		v.Integrations[0].Name != "lab" || v.FiringCount != 2 || v.Resolution != nil || v.ResolvedAt != nil ||
		v.GroupLabels["cluster"] != "x" || v.CommonLabels["alertname"] != "A" || v.CommonAnnotations == nil {
		t.Errorf("view %+v", v)
	}
	if len(v.Notices) != 1 || v.Notices[0].Kind != NoticeReplacement || *v.Notices[0].Label != "pod" {
		t.Errorf("notices %+v", v.Notices)
	}
	// A system resolution carries its reason; a person's names the person and counts the Alerts still firing.
	h.resolve(t, a, b)
	if v, _ := h.svc.Get(t.Context(), g.PublicID); v.Resolution == nil || v.Resolution.By != "system" ||
		*v.Resolution.ReasonCode != "resolved" || *v.Resolution.Reason != "resolved by Alertmanager" ||
		v.Resolution.Actor != nil || v.ResolvedAt == nil {
		t.Errorf("system resolution %+v", v.Resolution)
	}
	c := h.alert(2, "warning", map[string]string{"alertname": "C", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, c)
	gc := h.groupOf(t, c)
	h.personResolve(gc, time.Minute)
	h.db.users[9] = dbgen.ListUserRefsRow{ID: 9, PublicID: "SRAAAAAAAAAAA9", Name: "Alice", Login: "alice",
		Status: "deleted"}
	if v, _ := h.svc.Get(t.Context(), gc.PublicID); v.Resolution == nil || v.Resolution.Actor == nil ||
		*v.Resolution.Actor != (ActorRef{Kind: "user", PublicID: "SRAAAAAAAAAAA9", Name: "Alice", Login: "alice",
			Deactivated: true}) || len(v.Notices) != 1 || v.Notices[0].Kind != NoticeAlertsStillFiring ||
		*v.Notices[0].Count != 1 {
		t.Errorf("person's resolution %+v %+v", v.Resolution, v.Notices)
	}
	h.db.fail = map[string]error{"ListUserRefs": errBoom}
	if _, err := h.svc.Get(t.Context(), gc.PublicID); !errors.Is(err, errBoom) {
		t.Errorf("ListUserRefs failing = %v", err)
	}
	h.db.fail = map[string]error{}
	gc.ResolvedByUserID, gc.ResolvedByServiceAccountID = pgtype.Int8{}, i8(4)
	h.db.accounts[4] = dbgen.ListServiceAccountRefsRow{ID: 4, PublicID: "SAAAAAAAAAAAAA", Name: "bot", Status: "active"}
	if v, _ := h.svc.Get(t.Context(), gc.PublicID); v.Resolution.Actor == nil ||
		v.Resolution.Actor.Kind != "service_account" || v.Resolution.Actor.Name != "bot" {
		t.Errorf("service account %+v", v.Resolution.Actor)
	}
	for id, want := range map[string]error{"nope": ErrNotFound, "AGZZZZZZZZZZZZ": ErrNotFound} {
		if _, err := h.svc.Get(t.Context(), id); !errors.Is(err, want) {
			t.Errorf("%s = %v", id, err)
		}
	}
	for _, q := range []string{"GetGroup", "ListIntegrationRefs", "ListServiceAccountRefs"} {
		h.db.fail = map[string]error{q: errBoom}
		if _, err := h.svc.Get(t.Context(), gc.PublicID); !errors.Is(err, errBoom) {
			t.Errorf("%s failing = %v", q, err)
		}
	}
	h.db.fail = map[string]error{}
	// The links are computed on read by the Linker (C-09.FR-14, C-12.FR-9).
	if v, _ := h.svc.Get(t.Context(), gc.PublicID); v.Links == nil || len(v.Links) != 0 {
		t.Errorf("no linker, no links %+v", v.Links)
	}
	var asked int64
	h.svc.SetLinks(func(_ context.Context, id int64) ([]Link, error) {
		asked = id
		return []Link{{Name: "Runbook", URL: "https://r.example.org"}}, nil
	})
	if v, err := h.svc.Get(t.Context(), gc.PublicID); err != nil || asked != gc.ID ||
		!slices.Equal(v.Links, []Link{{Name: "Runbook", URL: "https://r.example.org"}}) {
		t.Errorf("links %+v %v", v.Links, err)
	}
	h.svc.SetLinks(func(context.Context, int64) ([]Link, error) { return nil, errBoom })
	if _, err := h.svc.Get(t.Context(), gc.PublicID); !errors.Is(err, errBoom) {
		t.Errorf("failing links = %v", err)
	}
	h.svc.SetLinks(nil)
	gc.CommonLabels = []byte("[")
	if _, err := h.svc.Get(t.Context(), gc.PublicID); err == nil {
		t.Error("a bad row")
	}
}

// TestAlerts is C-09.FR-14, C-06.FR-19: the Alerts of an Alert Group, firing first, then resolved with their reason,
// each with its Integration, labels, annotations, Alertmanager groups and source link, by page and by state.
func TestAlerts(t *testing.T) {
	h := newHarness(t)
	var ids []int64
	for _, n := range []string{"1", "2", "3", "4"} {
		ids = append(ids, h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": n}))
	}
	h.changes(t, ingest.ChangeFired, ids...)
	h.resolve(t, ids[0])
	h.db.keys[ids[1]] = []string{"{}:{alertname=\"A\"}"}
	g := h.groupOf(t, ids[1])
	var all []GroupAlert
	f := AlertFilter{Limit: 3}
	for {
		page, err := h.svc.Alerts(t.Context(), g.PublicID, f)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, page.Alerts...)
		if page.Next == nil {
			break
		}
		f.After = page.Next
	}
	if len(all) != 4 || !all[0].Firing || all[3].Firing || all[3].Fingerprint != fingerprintOf(ids[0]) ||
		*all[3].Reason != "resolved" || all[3].ResolvedAt == nil || all[0].Integration.Name != "lab" ||
		all[0].Labels["n"] != "2" || len(all[0].GroupKeys) != 1 || *all[0].SourceURL != "http://prometheus/graph" ||
		all[1].SourceURL != nil || all[1].GroupKeys == nil {
		t.Errorf("alerts %+v", all)
	}
	resolved, err := h.svc.Alerts(t.Context(), g.PublicID, AlertFilter{State: "resolved", Limit: 10})
	if err != nil || len(resolved.Alerts) != 1 {
		t.Errorf("resolved %+v, %v", resolved, err)
	}
	firing, _ := h.svc.Alerts(t.Context(), g.PublicID, AlertFilter{State: "firing", Limit: 10})
	if len(firing.Alerts) != 3 {
		t.Errorf("firing %+v", firing)
	}
	if _, err := h.svc.Alerts(t.Context(), "AGZZZZZZZZZZZZ", AlertFilter{Limit: 1}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown = %v", err)
	}
	for _, q := range []string{"GetGroupID", "ListGroupAlerts", "ListAlertGroupKeys"} {
		h.db.fail = map[string]error{q: errBoom}
		if _, err := h.svc.Alerts(t.Context(), g.PublicID, AlertFilter{Limit: 10}); !errors.Is(err, errBoom) {
			t.Errorf("%s failing = %v", q, err)
		}
	}
	h.db.fail = map[string]error{}
	h.db.alerts[ids[1]].Labels = []byte("[")
	if _, err := h.svc.Alerts(t.Context(), g.PublicID, AlertFilter{Limit: 10}); err == nil {
		t.Error("bad labels")
	}
	h.db.alerts[ids[1]].Labels = []byte(`{}`)
	for _, m := range h.db.members {
		m.annotations = []byte("[")
	}
	if _, err := h.svc.Alerts(t.Context(), g.PublicID, AlertFilter{Limit: 10}); err == nil {
		t.Error("bad annotations")
	}
}

// TestAlertsOfAttached is C-37.FR-12 and C-09.FR-14 revised for L2: the Alerts of a main Alert Group are its own,
// firing first, then those of each Alert Group attached to it in the order of their numbers, firing first within
// each, each naming its Alert Group with its title and its own naming none, paged across the Alert Groups by a
// position that carries the place of the Alert Group; with OwnOnly only its own; an Alert Group attached elsewhere
// and one detached are not listed.
func TestAlertsOfAttached(t *testing.T) {
	h := newHarness(t)
	fire := func(name string, n int) []int64 {
		var ids []int64
		for i := range n {
			ids = append(ids, h.alert(2, "warning", map[string]string{"alertname": name, "cluster": "x",
				"n": strconv.Itoa(i)}))
		}
		h.changes(t, ingest.ChangeFired, ids...)
		return ids
	}
	own, first, second, elsewhere := fire("Main", 2), fire("First", 2), fire("Second", 1), fire("Elsewhere", 1)
	h.resolve(t, own[0], first[0])
	m, a, b, x := h.groupOf(t, own[1]), h.groupOf(t, first[1]), h.groupOf(t, second[0]), h.groupOf(t, elsewhere[0])
	// b is attached before a, but a has the lower number: the order is by number.
	b.AttachedToID, a.AttachedToID, x.AttachedToID = i8(m.ID), i8(m.ID), i8(b.ID)
	read := func(f AlertFilter) []GroupAlert {
		t.Helper()
		var all []GroupAlert
		for {
			page, err := h.svc.Alerts(t.Context(), m.PublicID, f)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, page.Alerts...)
			if page.Next == nil {
				return all
			}
			f.After = page.Next
		}
	}
	var got []string
	for _, al := range read(AlertFilter{Limit: 2}) {
		of := "own"
		if al.AlertGroup != nil {
			of = fmt.Sprintf("#%d %s %s", al.AlertGroup.Number, al.AlertGroup.Title, al.AlertGroup.PublicID)
		}
		got = append(got, fmt.Sprintf("%s %s %t", al.Labels["alertname"], of, al.Firing))
	}
	want := []string{"Main own true", "Main own false",
		fmt.Sprintf("First #%d %s %s true", a.Number, a.Title, a.PublicID),
		fmt.Sprintf("First #%d %s %s false", a.Number, a.Title, a.PublicID),
		fmt.Sprintf("Second #%d %s %s true", b.Number, b.Title, b.PublicID)}
	if !slices.Equal(got, want) {
		t.Errorf("alerts of the main alert group\n got %q\nwant %q", got, want)
	}
	if all := read(AlertFilter{Limit: 10, OwnOnly: true}); len(all) != 2 || all[0].AlertGroup != nil ||
		all[1].AlertGroup != nil {
		t.Errorf("own only = %+v", all)
	}
	if firing := read(AlertFilter{State: "firing", Limit: 10}); len(firing) != 3 {
		t.Errorf("firing = %+v", firing)
	}
	b.AttachedToID = pgtype.Int8{}
	if all := read(AlertFilter{Limit: 10}); len(all) != 4 {
		t.Errorf("after the detach of #%d = %+v", b.Number, all)
	}
}

// TestTimelineMentionNotDelivered is C-28.FR-3, AC-4 and C-11.FR-21 revised for L2: a mention_not_delivered delivery
// event is merged into the Timeline with its person, named as a User, the position and target of its entry — the
// person of a person entry, the Team of an On-call entry — the Loud event and the reason; a detail that is not JSON
// fails the read.
func TestTimelineMentionNotDelivered(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.db.users[9] = dbgen.ListUserRefsRow{ID: 9, PublicID: "SRAAAAAAAAAAA9", Name: "Bob", Login: "bob",
		Status: "active"}
	h.db.delivery = []dbgen.ListTimelineDeliveryEventsRow{{ID: 1, PublicID: "DEAAAAAAAAAAA1",
		OccurredAt: t0.Add(time.Second), Kind: "mention_not_delivered", Loudness: "quiet",
		DestinationPublicID: "DSAAAAAAAAAAAA", DestinationName: "payments-notice",
		Detail: []byte(`{"user_id":9,"entry_id":71,"position":2,"target":{"kind":"on_call_of_team",` +
			`"team_id":"TMAAAAAAAAAAA1"},"event":"new_alert_group","reason":"no_account_link"}`),
		MentionTeamPublicID: "TMAAAAAAAAAAA1", MentionTeamName: "Payments", MentionTeamSlug: "payments"},
		{ID: 2, PublicID: "DEAAAAAAAAAAA2", OccurredAt: t0.Add(2 * time.Second), Kind: "mention_not_delivered",
			Loudness: "quiet", DestinationPublicID: "DSAAAAAAAAAAAA", DestinationName: "payments-notice",
			Detail: []byte(`{"user_id":9,"entry_id":72,"position":0,"target":{"kind":"user",` +
				`"user_id":"SRAAAAAAAAAAA9"},"event":"reopen","reason":"bridge_cannot_mention_people"}`)}}
	page, err := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Limit: 10, Kinds: []Kind{KindDelivery}})
	if err != nil || len(page.Entries) != 2 {
		t.Fatalf("timeline = %+v, %v", page.Entries, err)
	}
	person, onCall := page.Entries[0].Delivery, page.Entries[1].Delivery
	if m := onCall.Mention; onCall.Event != "mention_not_delivered" || m == nil || m.User.Login != "bob" ||
		m.User.PublicID != "SRAAAAAAAAAAA9" || m.Position != 2 || m.Target.Kind != "on_call_of_team" ||
		m.Target.Team == nil || m.Target.Team.Slug != "payments" || m.Target.User != nil ||
		m.Event != "new_alert_group" || m.Reason != "no_account_link" {
		t.Errorf("on-call %+v", m)
	}
	if m := person.Mention; m == nil || m.Target.User == nil || m.Target.User.Name != "Bob" || m.Target.Team != nil ||
		m.Target.UserID != "SRAAAAAAAAAAA9" || m.Reason != "bridge_cannot_mention_people" || m.Event != "reopen" {
		t.Errorf("person %+v", m)
	}
	h.db.delivery[0].Detail = []byte(`{"user_id":`)
	if _, err := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Limit: 10}); err == nil {
		t.Error("a detail that is not JSON was read")
	}
}

// TestTimelineMentionNotDeliveredGroups is C-28.FR-3 and C-12.FR-11 (#626): a mention_not_delivered of a Team mention
// or a group entry that a bridge's Mention line left out names the group, no person, the entry with its Team or its
// group, the Loud event and the reason; one of a template's token names the Mention and the reason, with no entry and
// no event; one of the Team mention or everyone of a Page (#690) names the Page — its step and chain — in place of the
// entry.
func TestTimelineMentionNotDeliveredGroups(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	row := func(id int64, detail string) dbgen.ListTimelineDeliveryEventsRow {
		return dbgen.ListTimelineDeliveryEventsRow{ID: id, PublicID: fmt.Sprintf("DEAAAAAAAAAAA%d", id),
			OccurredAt: t0.Add(time.Duration(id) * time.Second), Kind: "mention_not_delivered", Loudness: "quiet",
			DestinationPublicID: "DSAAAAAAAAAAAA", DestinationName: "bridge", Detail: []byte(detail)}
	}
	h.db.delivery = []dbgen.ListTimelineDeliveryEventsRow{
		row(1, `{"mention":{"kind":"group","name":"payments_team"},"entry_id":74,"position":3,`+
			`"target":{"kind":"team","team_id":"TMAAAAAAAAAAA1"},"event":"new_alert_group","reason":"message_too_long"}`),
		row(2, `{"mention":{"kind":"group","name":"ops"},"entry_id":73,"position":2,`+
			`"target":{"kind":"group","group":"ops"},"event":"new_alerts","reason":"message_too_long"}`),
		row(3, `{"mention":{"kind":"everyone","name":"here"},"reason":"message_too_long"}`),
		row(4, `{"mention":{"kind":"group","name":"payments_team"},"page":{"step":2,"chain_name":"Primary"},`+
			`"reason":"message_too_long"}`)}
	h.db.delivery[0].MentionTeamPublicID, h.db.delivery[0].MentionTeamName = "TMAAAAAAAAAAA1", "Payments"
	page, err := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Limit: 10, Kinds: []Kind{KindDelivery},
		Ascending: true})
	if err != nil || len(page.Entries) != 4 {
		t.Fatalf("timeline = %+v, %v", page.Entries, err)
	}
	team, group, token := page.Entries[0].Delivery.Mention, page.Entries[1].Delivery.Mention,
		page.Entries[2].Delivery.Mention
	if p := page.Entries[3].Delivery.Mention; p == nil || p.User != nil || p.Target != nil || p.Event != "" ||
		*p.Mention != (MentionName{Kind: "group", Name: "payments_team"}) || p.Page == nil ||
		*p.Page != (MentionPage{Step: 2, ChainName: "Primary"}) || p.Reason != "message_too_long" {
		t.Errorf("page %+v", p)
	}
	if team.Page != nil || token.Page != nil {
		t.Errorf("a page beside an entry or a token: %+v, %+v", team.Page, token.Page)
	}
	if team == nil || team.User != nil || *team.Mention != (MentionName{Kind: "group", Name: "payments_team"}) ||
		team.Position != 3 || team.Target == nil || team.Target.Kind != "team" || team.Target.Team == nil ||
		team.Target.Team.Name != "Payments" || team.Event != "new_alert_group" || team.Reason != "message_too_long" {
		t.Errorf("team mention %+v", team)
	}
	if group == nil || group.User != nil || group.Target == nil || group.Target.Group != "ops" ||
		group.Mention.Name != "ops" || group.Event != "new_alerts" {
		t.Errorf("group %+v", group)
	}
	if token == nil || token.User != nil || token.Target != nil || token.Event != "" ||
		*token.Mention != (MentionName{Kind: "everyone", Name: "here"}) || token.Reason != "message_too_long" {
		t.Errorf("token %+v", token)
	}
}

// TestTimeline is C-09.FR-11 and FR-14: the Timeline newest first or oldest first, by page, filtered by kind, with
// the Notes and delivery events merged by time, each with its actor and Transport.
func TestTimeline(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "n": "1"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.clock.Advance(time.Minute)
	b := h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "x", "n": "2"})
	h.changes(t, ingest.ChangeFired, b)
	h.clock.Advance(time.Minute)
	h.resolve(t, a, b)
	h.db.entries[len(h.db.entries)-1].ActorKind = "user"
	h.db.entries[len(h.db.entries)-1].ActorUserID = i8(9)
	h.db.entries[len(h.db.entries)-1].OwnerUserID = i8(9)
	h.db.entries[len(h.db.entries)-1].PreviousOwnerUserID = i8(10)
	h.db.users[9] = dbgen.ListUserRefsRow{ID: 9, PublicID: "SRAAAAAAAAAAA9", Name: "Alice", Login: "alice",
		Status: "active"}
	h.db.notes = []dbgen.ListTimelineNotesRow{{ID: 1, PublicID: "NEAAAAAAAAAAAA", CreatedAt: t0.Add(30 * time.Second),
		Body: "looking", ActorKind: "service_account", ActorServiceAccountID: i8(4), Transport: "api"}}
	h.db.accounts[4] = dbgen.ListServiceAccountRefsRow{ID: 4, PublicID: "SAAAAAAAAAAAAA", Name: "bot", Status: "active"}
	h.db.delivery = []dbgen.ListTimelineDeliveryEventsRow{{ID: 1, PublicID: "DEAAAAAAAAAAAA",
		OccurredAt: t0.Add(90 * time.Second), Kind: "publication", Loudness: "loud",
		DestinationPublicID: "DSAAAAAAAAAAAA", DestinationName: "ops"}}
	read := func(f TimelineFilter) []TimelineEntry {
		t.Helper()
		var out []TimelineEntry
		for {
			page, err := h.svc.Timeline(t.Context(), g.PublicID, f)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, page.Entries...)
			if page.Next == nil {
				return out
			}
			f.After = page.Next
		}
	}
	names := func(es []TimelineEntry) string {
		var out []string
		for _, e := range es {
			out = append(out, cmp.Or(e.Event, string(e.Kind)))
		}
		return strings.Join(out, ",")
	}
	desc := read(TimelineFilter{Limit: 2})
	if got := names(desc); got != "resolved,delivery,urgency_raised,alerts_added,note_added,created" {
		t.Errorf("newest first: %s", got)
	}
	asc := read(TimelineFilter{Limit: 4, Ascending: true})
	if got := names(asc); got != "created,note_added,alerts_added,urgency_raised,delivery,resolved" {
		t.Errorf("oldest first: %s", got)
	}
	if got := names(read(TimelineFilter{Limit: 10, Kinds: []Kind{KindNotes, KindStatus}})); got !=
		"resolved,urgency_raised,note_added,created" {
		t.Errorf("notes and status: %s", got)
	}
	if got := names(read(TimelineFilter{Limit: 10, Kinds: []Kind{KindDelivery}})); got != "delivery" {
		t.Errorf("delivery: %s", got)
	}
	r := desc[0]
	if r.Actor.Ref == nil || r.Actor.Ref.Name != "Alice" || r.Owner == nil || r.Owner.Login != "alice" ||
		r.PreviousOwner == nil || !r.PreviousOwner.Deactivated || r.Mentions == nil || r.Reason == nil {
		t.Errorf("resolved %+v", r)
	}
	n := desc[4]
	if n.Note == nil || n.Note.Author == nil || n.Note.Author.Name != "bot" || n.Actor.Ref.Name != "bot" ||
		n.Loudness != Quiet || len(n.Mentions) != 0 {
		t.Errorf("note %+v", n)
	}
	if d := desc[1]; d.Delivery == nil || d.Delivery.Destination.Name != "ops" || d.Loudness != Loud ||
		d.Mentions == nil {
		t.Errorf("delivery %+v", d)
	}
	if _, err := h.svc.Timeline(t.Context(), "AGZZZZZZZZZZZZ", TimelineFilter{Limit: 1}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown = %v", err)
	}
	for _, q := range []string{"GetGroupID", "ListTimelineDesc", "ListTimelineAsc", "ListTimelineNotes",
		"ListTimelineDeliveryEvents", "ListUserRefs"} {
		h.db.fail = map[string]error{q: errBoom}
		_, err1 := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Limit: 10})
		_, err2 := h.svc.Timeline(t.Context(), g.PublicID, TimelineFilter{Limit: 10, Ascending: true})
		if !errors.Is(err1, errBoom) && !errors.Is(err2, errBoom) {
			t.Errorf("%s failing = %v %v", q, err1, err2)
		}
	}
}

// TestExportGauges is muster_alert_groups: a series per status of every Route that is not deleted, the open Alert
// Groups counted; the series of a deleted Route without open ones go.
func TestExportGauges(t *testing.T) {
	h := newHarness(t)
	h.changes(t, ingest.ChangeFired, h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"}))
	if err := h.svc.ExportGauges(t.Context()); err != nil {
		t.Fatal(err)
	}
	scrape := metricsText(t)
	for _, want := range []string{`muster_alert_groups{route="RTDBAAAAAAAAAA",status="firing"} 1`,
		`muster_alert_groups{route="RTNETAAAAAAAAA",status="snoozed"} 0`} {
		if !strings.Contains(scrape, want) {
			t.Errorf("no %s in %s", want, scrape)
		}
	}
	h.db.routes[3].deleted = true
	if err := h.svc.ExportGauges(t.Context()); err != nil || strings.Contains(metricsText(t), "RTNETAAAAAAAAA") {
		t.Errorf("a deleted route kept its series: %v", err)
	}
	for _, q := range []string{"ListRoutePublicIDs", "CountOpenGroupsByRoute"} {
		h.db.fail = map[string]error{q: errBoom}
		if err := h.svc.ExportGauges(t.Context()); !errors.Is(err, errBoom) {
			t.Errorf("%s failing = %v", q, err)
		}
	}
}

// TestLockTakesTheMainFirst is C-37.FR-3 in the one lock function: the Alert Groups asked for are locked in one
// statement with the main Alert Group of each attached one, each main one right before its attached ones and every
// other by id, so that #4 attached to #9 locks as 9, 4 and #6 alone before them; only the Alert Groups asked for are
// returned, while the transaction's registry holds the main one too and gives back the same Group without locking it
// again. Without a registry each lock reads the rows again.
func TestLockTakesTheMainFirst(t *testing.T) {
	h := newHarness(t)
	rows := map[int64]*dbgen.LockGroupsRow{}
	for _, id := range []int64{4, 6, 9} {
		rows[id] = &dbgen.LockGroupsRow{ID: id, Number: id, Status: "firing", RouteID: 2,
			GroupKeyValues: []byte(`{}`), CommonLabels: []byte(`{}`), CommonAnnotations: []byte(`{}`)}
		h.db.groups[id] = rows[id]
	}
	rows[4].AttachedToID = i8(9)
	ctx := withHeld(t.Context(), nil)
	locked, err := lock(ctx, h.db, orgID, []int64{6, 4, 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(locked) != 2 || locked[4] == nil || locked[6] == nil || !slices.Equal(h.db.locked[0], []int64{4, 6}) ||
		!slices.Equal(h.db.lockOrder[0], []int64{6, 9, 4}) {
		t.Fatalf("locked %v in %v, returned %v", h.db.locked, h.db.lockOrder, locked)
	}
	held := heldIn(ctx)
	if held[9] == nil || held[4] != locked[4] {
		t.Errorf("the registry holds %v", held)
	}
	again, err := lock(ctx, h.db, orgID, []int64{9, 4})
	if err != nil || again[4] != locked[4] || again[9] != held[9] || len(h.db.locked) != 1 {
		t.Errorf("locked again %v, %v, %d statements", again, err, len(h.db.locked))
	}
	fresh, err := lock(t.Context(), h.db, orgID, []int64{4})
	if err != nil || fresh[4] == locked[4] || len(fresh) != 1 || len(h.db.locked) != 2 {
		t.Errorf("without a registry %v, %v", fresh, err)
	}
	h.db.fail["LockGroups"] = errBoom
	if _, err := lock(withHeld(t.Context(), nil), h.db, orgID, []int64{6}); !errors.Is(err, errBoom) {
		t.Errorf("failing = %v", err)
	}
}

// A Snapshot changes the main Alert Group and only the higher of two attached Alert Groups. Following needs the
// lower one too, so it must be locked before the higher one in the first statement (C-37.FR-3).
func TestLockBeforeFollowingInASnapshot(t *testing.T) {
	h := newHarness(t)
	h.people()
	p := h.pair(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "higher"})
	h.changes(t, ingest.ChangeFired, a)
	high := h.groupOf(t, a)
	high.AttachedToID = i8(p.m.ID)
	h.ok(t)(h.svc.Acknowledge(t.Context(), bob, p.m.PublicID))

	// Only the requested Alert Groups reach the caller. The registry holds the lower one for following.
	ctx := withHeld(t.Context(), nil)
	locked, err := lock(ctx, h.db, orgID, []int64{p.m.ID, high.ID})
	if err != nil || len(locked) != 2 || locked[p.m.ID] == nil || locked[high.ID] == nil || heldIn(ctx)[p.g.ID] == nil {
		t.Errorf("returned %v, held %v, error %v", locked, heldIn(ctx), err)
	}

	before := len(h.db.lockOrder)
	rise := h.alert(2, "critical", map[string]string{"alertname": "A", "cluster": "main", "job": "rise"})
	h.db.alerts[a].Annotations = []byte(`{"summary":"changed"}`)
	_, err = h.svc.AlertChanges(t.Context(), nil, []ingest.AlertChange{{Kind: ingest.ChangeFired, AlertID: rise},
		{Kind: ingest.ChangeAnnotations, AlertID: a}})
	if err != nil {
		t.Fatal(err)
	}
	if got := h.db.lockOrder[before:]; len(got) != 1 || !slices.Equal(got[0], []int64{p.m.ID, p.g.ID, high.ID}) {
		t.Errorf("the snapshot locked %v, want the main alert group then both attached ones by id", got)
	}
	if p.m.Status != "firing" || p.g.Status != "firing" || high.Status != "firing" {
		t.Errorf("after following: main %s, lower %s, higher %s", p.m.Status, p.g.Status, high.Status)
	}
}

// staleLocks is the database of a statement of LockGroups whose snapshot predates an Attach that committed while it
// waited: the attached Alert Group it returns names a main Alert Group the statement did not lock.
type staleLocks struct {
	*fakeDB
	stale bool
}

func (s *staleLocks) LockGroups(ctx context.Context, arg dbgen.LockGroupsParams) ([]dbgen.LockGroupsRow, error) {
	rows, err := s.fakeDB.LockGroups(ctx, arg)
	if s.stale || err != nil {
		return rows, err
	}
	s.stale = true
	return slices.DeleteFunc(rows, func(r dbgen.LockGroupsRow) bool { return !slices.Contains(arg.Ids, r.ID) }), nil
}

// TestLockAMainAttachedMeanwhile: an attached Alert Group whose main Alert Group the statement did not lock, as when an
// Attach committed while it waited, has its main one locked after it, held in the registry, so that following and
// the endings of the attachment find it locked; a failure of that second lock is the lock's.
func TestLockAMainAttachedMeanwhile(t *testing.T) {
	h := newHarness(t)
	for _, id := range []int64{4, 9} {
		h.db.groups[id] = &dbgen.LockGroupsRow{ID: id, Number: id, Status: "firing", RouteID: 2,
			GroupKeyValues: []byte(`{}`), CommonLabels: []byte(`{}`), CommonAnnotations: []byte(`{}`)}
	}
	h.db.groups[4].AttachedToID = i8(9)
	q := &staleLocks{fakeDB: h.db}
	ctx := withHeld(t.Context(), nil)
	locked, err := lock(ctx, q, orgID, []int64{4})
	if err != nil || len(locked) != 1 || heldIn(ctx)[9] == nil || !slices.Equal(h.db.locked[1], []int64{9}) {
		t.Fatalf("locked %v, %v, statements %v", locked, err, h.db.locked)
	}
	q = &staleLocks{fakeDB: h.db}
	h.db.before["LockGroups"] = func() { h.db.before["LockGroups"] = func() { h.db.fail["LockGroups"] = errBoom } }
	if _, err := lock(withHeld(t.Context(), nil), q, orgID, []int64{4}); !errors.Is(err, errBoom) {
		t.Errorf("a main alert group that cannot be locked = %v", err)
	}
}

func TestDispatchThreadEventIdentity(t *testing.T) {
	h := newHarness(t)
	h.svc.d.captureThreads = true
	var captured []Recorded
	h.svc.d.rerender = func(_ context.Context, _ Queries, r Rendering) error {
		captured = append(captured, r.Events...)
		return nil
	}
	add := func(pod string) int64 {
		return h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x", "pod": pod, "origin": "static-" + pod}, "reason", "reason-"+pod)
	}
	first := add("base")
	h.changes(t, ingest.ChangeFired, first)
	a, b := add("one"), add("two")
	h.db.alerts[b].IntegrationID, h.db.alerts[b].IntegrationPublicID = 6, "NTBBBBBBBBBBBB"
	h.db.alerts[b].Fingerprint = h.db.alerts[a].Fingerprint
	h.db.alerts[b].GeneratorUrl = pgtype.Text{String: "https://source/two", Valid: true}
	h.changes(t, ingest.ChangeFired, a, b)
	i := slices.IndexFunc(captured, func(rec Recorded) bool { return rec.Event == EventAlertsAdded })
	if i < 0 || captured[i].Thread == nil {
		t.Fatalf("no captured additions: %+v", captured)
	}
	e := captured[i].Thread
	if e.OrgID != orgID || e.Seq != captured[i].Seq || e.GroupID != h.groupOf(t, a).ID || len(e.Alerts) != 2 || e.Alerts[0].Fingerprint != e.Alerts[1].Fingerprint {
		t.Fatalf("bad capture %+v", e)
	}
	h.resolve(t, a)
	h.db.alerts[a].Labels = []byte(`{"alertname":"A","cluster":"x","pod":"new","origin":"changed"}`)
	h.refire(t, a)
	for _, row := range e.Alerts {
		if row.Episode != 1 || row.Labels["origin"] != "static-"+row.Labels["pod"] || row.Annotations["reason"] != "reason-"+row.Labels["pod"] || row.IntegrationID != h.db.alerts[row.AlertID].IntegrationPublicID || row.AlertID == b && row.GeneratorURL != "https://source/two" {
			t.Fatalf("wrong event values %+v", row)
		}
	}
	raw, err := json.Marshal(captured[i])
	if err != nil || bytes.Contains(raw, []byte("static-")) {
		t.Fatalf("private event data escaped: %s, %v", raw, err)
	}
}
