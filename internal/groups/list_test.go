// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/live"
	"github.com/muster-io/muster/internal/matchers"
	"github.com/muster-io/muster/internal/organization"
)

// The fake's list, counts, related Alert Groups, statistics, retention and hints, with the semantics of the queries.

func (f *fakeDB) Notify(_ context.Context, h db.Hint) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("Notify"); err != nil {
		return err
	}
	f.hints = append(f.hints, h)
	return nil
}

func (f *fakeDB) CustomPlans() Queries { return f }

func (f *fakeDB) ListSnapshot(_ context.Context, read func(Queries) error) error {
	return read(f)
}

// fakeFilter are the filter parameters that the list and the counts share.
type fakeFilter struct {
	number        pgtype.Int8
	from, to      time.Time
	routes, ints  []int64
	severities    []string
	urgent        pgtype.Bool
	resolvedBy    pgtype.Text
	reason        pgtype.Text
	reopened      pgtype.Bool
	contains      []byte
	pattern       pgtype.Text
	statuses      []string
	withoutStatus bool
	ownerSet      bool
	owner         pgtype.Int8
	snoozedNoEnd  pgtype.Bool
	problem       pgtype.Bool
	unclaimed     pgtype.Bool
	keptBack      pgtype.Bool
	assignee      pgtype.Int8
	attached      pgtype.Bool
	attachedTo    pgtype.Int8
}

func (f *fakeDB) matches(g *dbgen.LockGroupsRow, p fakeFilter) bool {
	if p.number.Valid {
		if g.Number != p.number.Int64 {
			return false
		}
	} else if !g.CreatedAt.Before(p.to) || (g.ResolvedAt.Valid && g.ResolvedAt.Time.Before(p.from)) {
		return false
	}
	if !p.withoutStatus && !slices.Contains(p.statuses, g.Status) {
		return false
	}
	if len(p.routes) > 0 && !slices.Contains(p.routes, g.RouteID) {
		return false
	}
	if len(p.ints) > 0 && !slices.ContainsFunc(g.IntegrationIds, func(id int64) bool {
		return slices.Contains(p.ints, id)
	}) {
		return false
	}
	if len(p.severities) > 0 && !slices.Contains(p.severities, g.SeverityLevel) {
		return false
	}
	if p.urgent.Valid && f.urgent(g) != p.urgent.Bool {
		return false
	}
	if p.resolvedBy.Valid && g.ResolvedByKind.String != p.resolvedBy.String {
		return false
	}
	if p.reason.Valid && g.ResolveReason.String != p.reason.String {
		return false
	}
	if p.reopened.Valid && (g.ReopenCount > 0) != p.reopened.Bool {
		return false
	}
	if p.ownerSet && (g.OwnerUserID.Valid != p.owner.Valid || g.OwnerUserID.Int64 != p.owner.Int64) {
		return false
	}
	if p.snoozedNoEnd.Valid && (g.Status == "snoozed" && g.SnoozeNoEnd) != p.snoozedNoEnd.Bool {
		return false
	}
	if p.problem.Valid && f.problems[g.ID] != p.problem.Bool {
		return false
	}
	if p.unclaimed.Valid && g.Unclaimed != p.unclaimed.Bool {
		return false
	}
	if p.keptBack.Valid && g.KeptBack != p.keptBack.Bool {
		return false
	}
	if p.attached.Valid && g.AttachedToID.Valid != p.attached.Bool {
		return false
	}
	if p.attachedTo.Valid && (!g.AttachedToID.Valid || g.AttachedToID.Int64 != p.attachedTo.Int64) {
		return false
	}
	if p.assignee.Valid && !slices.ContainsFunc(f.pages.assignees, func(a *fakeAssignee) bool {
		return a.group == g.ID && a.user == p.assignee.Int64
	}) {
		return false
	}
	if p.contains != nil {
		var want, have map[string]string
		_ = json.Unmarshal(p.contains, &want)
		_ = json.Unmarshal(g.CommonLabels, &have)
		for k, v := range want {
			if have[k] != v {
				return false
			}
		}
	}
	if p.pattern.Valid {
		text := strings.Trim(p.pattern.String, "%")
		text = strings.NewReplacer(`\%`, `%`, `\_`, `_`, `\\`, `\`).Replace(strings.ToLower(text))
		if !strings.Contains(strings.ToLower(g.Title), text) && !strings.Contains(strings.ToLower(g.Summary.String),
			text) {
			return false
		}
	}
	return true
}

func (f *fakeDB) listRow(g *dbgen.LockGroupsRow) listRow {
	r := f.routes[g.RouteID]
	newerID, newerNumber := f.newer(g)
	r2 := listRow{ID: g.ID, PublicID: g.PublicID, Number: g.Number, Title: g.Title, Summary: g.Summary,
		Status: g.Status, SeverityLevel: g.SeverityLevel, Urgent: f.urgent(g), CommonLabels: g.CommonLabels,
		IntegrationIds: g.IntegrationIds, ReopenCount: g.ReopenCount, FiringAlertCount: g.FiringAlertCount,
		ResolvedAlertCount: g.ResolvedAlertCount, ResolvedAt: g.ResolvedAt, ResolvedByKind: g.ResolvedByKind,
		ResolvedByUserID: g.ResolvedByUserID, ResolvedByServiceAccountID: g.ResolvedByServiceAccountID,
		ResolveReason: g.ResolveReason, ResolveReasonText: g.ResolveReasonText, CreatedAt: g.CreatedAt,
		LastChangedAt: g.LastChangedAt, RoutePublicID: r.PublicID, RouteName: r.name, OwnerUserID: g.OwnerUserID,
		SnoozeUntil: g.SnoozeUntil, SnoozedByUserID: g.SnoozedByUserID,
		SnoozedByServiceAccountID: g.SnoozedByServiceAccountID, NewerPublicID: newerID, NewerNumber: newerNumber,
		RouteDeleted: r.deleted, DeliveryProblem: f.problems[g.ID], Unclaimed: g.Unclaimed,
		ReminderPending: rowReminderPending(g), KeptBack: g.KeptBack, AttachedToID: g.AttachedToID,
		ResolvedWithID: g.ResolvedWithID, AttachedCount: f.attachedTo(g.ID)}
	r2.NextNoticeKind, r2.NextNoticeAt = f.nextNotice(g.ID)
	return r2
}

// rowReminderPending is reminder_pending as the reads derive it from a row.
func rowReminderPending(g *dbgen.LockGroupsRow) bool {
	return g.Status == "acknowledged" && g.RemindersSent > 0 &&
		(!g.OwnerAnsweredAt.Valid || g.OwnerAnsweredAt.Time.Before(g.LastReminderAt.Time))
}

// nextNotice is the earliest ack_timeout or reminder timer of an Alert Group, as the reads join it: an empty kind and
// the zero time without one.
func (f *fakeDB) nextNotice(id int64) (string, time.Time) {
	kind, at := "", time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, k := range []string{TimerAckTimeout, TimerReminder} {
		if d, ok := f.timers[timerKey(id, k)]; ok && (kind == "" || d.Before(at)) {
			kind, at = k, d
		}
	}
	return kind, at
}

func (f *fakeDB) list(name string, p dbgen.ListGroupsStartedDescParams, changed, asc bool) ([]listRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call(name); err != nil {
		return nil, err
	}
	ff := fakeFilter{number: p.Number, from: p.RangeFrom, to: p.RangeTo, routes: p.RouteIds, ints: p.IntegrationIds,
		severities: p.Severities, urgent: p.Urgent, resolvedBy: p.ResolvedBy, reason: p.ResolveReason,
		reopened: p.Reopened, contains: p.Contains, pattern: p.Pattern, statuses: p.Statuses, ownerSet: p.OwnerSet,
		owner: p.OwnerID, snoozedNoEnd: p.SnoozedNoEnd, problem: p.DeliveryProblem,
		unclaimed: p.Unclaimed, keptBack: p.KeptBack, assignee: p.Assignee, attached: p.Attached,
		attachedTo: p.AttachedTo}
	key := func(g *dbgen.LockGroupsRow) time.Time {
		if changed {
			return g.LastChangedAt
		}
		return g.CreatedAt
	}
	order := func(a, b *dbgen.LockGroupsRow) int {
		c := cmp.Or(key(a).Compare(key(b)), cmp.Compare(a.ID, b.ID))
		if asc {
			return c
		}
		return -c
	}
	var rows []*dbgen.LockGroupsRow
	for _, g := range f.groups {
		if !f.matches(g, ff) {
			continue
		}
		if p.AfterAt.Valid {
			pos := &dbgen.LockGroupsRow{ID: p.AfterID.Int64, CreatedAt: p.AfterAt.Time, LastChangedAt: p.AfterAt.Time}
			if order(g, pos) <= 0 {
				continue
			}
		}
		rows = append(rows, g)
	}
	slices.SortFunc(rows, order)
	out := []listRow{}
	for _, g := range rows {
		if len(out) == int(p.Lim) {
			break
		}
		out = append(out, f.listRow(g))
	}
	return out, nil
}

func (f *fakeDB) ListGroupsStartedDesc(_ context.Context, arg dbgen.ListGroupsStartedDescParams) (
	[]dbgen.ListGroupsStartedDescRow, error) {
	return f.list("ListGroupsStartedDesc", arg, false, false)
}

func (f *fakeDB) ListGroupsStartedAsc(_ context.Context, arg dbgen.ListGroupsStartedAscParams) (
	[]dbgen.ListGroupsStartedAscRow, error) {
	rows, err := f.list("ListGroupsStartedAsc", dbgen.ListGroupsStartedDescParams(arg), false, true)
	out := make([]dbgen.ListGroupsStartedAscRow, len(rows))
	for i, r := range rows {
		out[i] = dbgen.ListGroupsStartedAscRow(r)
	}
	return out, err
}

func (f *fakeDB) ListGroupsChangedDesc(_ context.Context, arg dbgen.ListGroupsChangedDescParams) (
	[]dbgen.ListGroupsChangedDescRow, error) {
	rows, err := f.list("ListGroupsChangedDesc", dbgen.ListGroupsStartedDescParams(arg), true, false)
	out := make([]dbgen.ListGroupsChangedDescRow, len(rows))
	for i, r := range rows {
		out[i] = dbgen.ListGroupsChangedDescRow(r)
	}
	return out, err
}

func (f *fakeDB) ListGroupsChangedAsc(_ context.Context, arg dbgen.ListGroupsChangedAscParams) (
	[]dbgen.ListGroupsChangedAscRow, error) {
	rows, err := f.list("ListGroupsChangedAsc", dbgen.ListGroupsStartedDescParams(arg), true, true)
	out := make([]dbgen.ListGroupsChangedAscRow, len(rows))
	for i, r := range rows {
		out[i] = dbgen.ListGroupsChangedAscRow(r)
	}
	return out, err
}

func (f *fakeDB) CountGroups(_ context.Context, p dbgen.CountGroupsParams) ([]dbgen.CountGroupsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("CountGroups"); err != nil {
		return nil, err
	}
	ff := fakeFilter{number: p.Number, from: p.RangeFrom, to: p.RangeTo, routes: p.RouteIds, ints: p.IntegrationIds,
		severities: p.Severities, urgent: p.Urgent, resolvedBy: p.ResolvedBy, reason: p.ResolveReason,
		reopened: p.Reopened, contains: p.Contains, pattern: p.Pattern, withoutStatus: true, ownerSet: p.OwnerSet,
		owner: p.OwnerID, snoozedNoEnd: p.SnoozedNoEnd, problem: p.DeliveryProblem,
		unclaimed: p.Unclaimed, keptBack: p.KeptBack, assignee: p.Assignee, attached: p.Attached,
		attachedTo: p.AttachedTo}
	counts := map[[2]string]int64{}
	for _, g := range f.groups {
		if !f.matches(g, ff) {
			continue
		}
		labels := ""
		if p.WithLabels {
			labels = string(g.CommonLabels)
		}
		counts[[2]string{g.Status, labels}]++
	}
	var out []dbgen.CountGroupsRow
	for _, k := range slices.SortedFunc(maps.Keys(counts), func(a, b [2]string) int {
		return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1]))
	}) {
		r := dbgen.CountGroupsRow{Status: k[0], Count: counts[k]}
		if p.WithLabels {
			r.CommonLabels = []byte(k[1])
		}
		out = append(out, r)
	}
	return out, nil
}

func (f *fakeDB) GetListSettings(context.Context, int64) (dbgen.GetListSettingsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return dbgen.GetListSettingsRow{RetentionAlertDetailsDays: f.details, TimeZone: f.timeZone,
			WorkdayStart: f.workdayStart, WeekStart: f.weekStart},
		f.call("GetListSettings")
}

func (f *fakeDB) ListRoutesByPublicID(_ context.Context, arg dbgen.ListRoutesByPublicIDParams) (
	[]dbgen.ListRoutesByPublicIDRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListRoutesByPublicID"); err != nil {
		return nil, err
	}
	var out []dbgen.ListRoutesByPublicIDRow
	for _, r := range f.routes {
		if slices.Contains(arg.PublicIds, r.PublicID) {
			out = append(out, dbgen.ListRoutesByPublicIDRow{ID: r.ID, PublicID: r.PublicID, Name: r.name})
		}
	}
	return out, nil
}

func (f *fakeDB) ListIntegrationsByPublicID(_ context.Context, arg dbgen.ListIntegrationsByPublicIDParams) (
	[]dbgen.ListIntegrationsByPublicIDRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListIntegrationsByPublicID"); err != nil {
		return nil, err
	}
	var out []dbgen.ListIntegrationsByPublicIDRow
	for _, r := range f.ints {
		if slices.Contains(arg.PublicIds, r.PublicID) {
			out = append(out, dbgen.ListIntegrationsByPublicIDRow(r))
		}
	}
	return out, nil
}

func (f *fakeDB) ListUsersByPublicID(_ context.Context, arg dbgen.ListUsersByPublicIDParams) (
	[]dbgen.ListUsersByPublicIDRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListUsersByPublicID"); err != nil {
		return nil, err
	}
	var out []dbgen.ListUsersByPublicIDRow
	for _, u := range f.users {
		if slices.Contains(arg.PublicIds, u.PublicID) {
			out = append(out, dbgen.ListUsersByPublicIDRow{ID: u.ID, PublicID: u.PublicID, Name: u.Name})
		}
	}
	return out, nil
}

func (f *fakeDB) GetGroupKey(_ context.Context, arg dbgen.GetGroupKeyParams) (dbgen.GetGroupKeyRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetGroupKey"); err != nil {
		return dbgen.GetGroupKeyRow{}, err
	}
	g := f.byPublicID(arg.PublicID)
	if g == nil {
		return dbgen.GetGroupKeyRow{}, pgx.ErrNoRows
	}
	return dbgen.GetGroupKeyRow{ID: g.ID, RouteID: g.RouteID, GroupKeySha256: g.GroupKeySha256}, nil
}

func (f *fakeDB) ListRelatedGroups(_ context.Context, arg dbgen.ListRelatedGroupsParams) (
	[]dbgen.ListRelatedGroupsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListRelatedGroups"); err != nil {
		return nil, err
	}
	var rows []*dbgen.LockGroupsRow
	for _, g := range f.groups {
		if g.RouteID != arg.RouteID || string(g.GroupKeySha256) != string(arg.GroupKeySha256) || g.ID == arg.ID {
			continue
		}
		if arg.AfterAt.Valid && cmp.Or(g.CreatedAt.Compare(arg.AfterAt.Time), cmp.Compare(g.ID, arg.AfterID.Int64)) >= 0 {
			continue
		}
		rows = append(rows, g)
	}
	slices.SortFunc(rows, func(a, b *dbgen.LockGroupsRow) int {
		return -cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	var out []dbgen.ListRelatedGroupsRow
	for _, g := range rows[:min(len(rows), int(arg.Lim))] {
		out = append(out, dbgen.ListRelatedGroupsRow{ID: g.ID, PublicID: g.PublicID, Number: g.Number,
			Status: g.Status, CreatedAt: g.CreatedAt, ResolvedAt: g.ResolvedAt, ResolvedByKind: g.ResolvedByKind,
			ResolvedByUserID: g.ResolvedByUserID, ResolvedByServiceAccountID: g.ResolvedByServiceAccountID,
			ResolveReason: g.ResolveReason, ResolveReasonText: g.ResolveReasonText})
	}
	return out, nil
}

func (f *fakeDB) RouteStatistics(_ context.Context, arg dbgen.RouteStatisticsParams) ([]dbgen.RouteStatisticsRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["RouteStatistics "+arg.TimeZone]++
	f.statsArgs = arg
	return f.stats, f.call("RouteStatistics")
}

func (f *fakeDB) IntegrationStatistics(_ context.Context, arg dbgen.IntegrationStatisticsParams) (
	[]dbgen.IntegrationStatisticsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["IntegrationStatistics "+arg.TimeZone]++
	f.statsArgs = dbgen.RouteStatisticsParams(arg)
	out := make([]dbgen.IntegrationStatisticsRow, len(f.stats))
	for i, r := range f.stats {
		out[i] = dbgen.IntegrationStatisticsRow(r)
	}
	return out, f.call("IntegrationStatistics")
}

func (f *fakeDB) ListStatisticsRoutes(_ context.Context, arg dbgen.ListStatisticsRoutesParams) (
	[]dbgen.ListStatisticsRoutesRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListStatisticsRoutes"); err != nil {
		return nil, err
	}
	var out []dbgen.ListStatisticsRoutesRow
	for _, r := range f.routes {
		if (len(arg.OnlyIds) > 0 && slices.Contains(arg.OnlyIds, r.ID)) ||
			(len(arg.OnlyIds) == 0 && (!r.deleted || slices.Contains(arg.WithIds, r.ID))) {
			out = append(out, dbgen.ListStatisticsRoutesRow{ID: r.ID, PublicID: r.PublicID, Name: r.name})
		}
	}
	slices.SortFunc(out, func(a, b dbgen.ListStatisticsRoutesRow) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (f *fakeDB) ListStatisticsIntegrations(_ context.Context, arg dbgen.ListStatisticsIntegrationsParams) (
	[]dbgen.ListStatisticsIntegrationsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListStatisticsIntegrations"); err != nil {
		return nil, err
	}
	var out []dbgen.ListStatisticsIntegrationsRow
	for _, r := range f.ints {
		if len(arg.OnlyIds) == 0 || slices.Contains(arg.OnlyIds, r.ID) {
			out = append(out, dbgen.ListStatisticsIntegrationsRow(r))
		}
	}
	slices.SortFunc(out, func(a, b dbgen.ListStatisticsIntegrationsRow) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (f *fakeDB) TeamStatistics(_ context.Context, arg dbgen.TeamStatisticsParams) ([]dbgen.TeamStatisticsRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls["TeamStatistics "+arg.TimeZone]++
	f.statsArgs = dbgen.RouteStatisticsParams(arg)
	out := make([]dbgen.TeamStatisticsRow, len(f.stats))
	for i, r := range f.stats {
		out[i] = dbgen.TeamStatisticsRow(r)
	}
	return out, f.call("TeamStatistics")
}

func (f *fakeDB) ActorStatistics(_ context.Context, arg dbgen.ActorStatisticsParams) ([]dbgen.ActorStatisticsRow,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actorArgs = arg
	if f.actorStats != nil {
		return f.actorStats, f.call("ActorStatistics")
	}
	return f.actorStatsOfGroups(arg), f.call("ActorStatistics")
}

// actorStatsOfGroups aggregates the Alert Groups that started in the period as ActorStatistics does, without its
// filters: per User of the first acknowledgement, with nobody's as one row, and per resolver of a person's Resolve.
func (f *fakeDB) actorStatsOfGroups(arg dbgen.ActorStatisticsParams) []dbgen.ActorStatisticsRow {
	type resolver struct{ user, account pgtype.Int8 }
	acks, resolved := map[pgtype.Int8][]float64{}, map[resolver]int64{}
	for _, g := range f.groups {
		if g.CreatedAt.Before(arg.RangeFrom) || !g.CreatedAt.Before(arg.RangeTo) {
			continue
		}
		if g.FirstAcknowledgedAt.Valid {
			acks[g.FirstAcknowledgedByUserID] = append(acks[g.FirstAcknowledgedByUserID],
				g.FirstAcknowledgedAt.Time.Sub(g.CreatedAt).Seconds())
		}
		if g.ResolvedByKind.String == ResolvedByUser {
			resolved[resolver{g.ResolvedByUserID, g.ResolvedByServiceAccountID}]++
		}
	}
	var out []dbgen.ActorStatisticsRow
	for user, ds := range acks {
		slices.Sort(ds)
		r := dbgen.ActorStatisticsRow{AcknowledgedByUserID: user, AcknowledgedFirstCount: int64(len(ds)),
			AckMedian: percentileCont(ds, 0.5), AckP95: percentileCont(ds, 0.95)}
		if n, ok := resolved[resolver{user: user}]; ok && user.Valid {
			r.ResolvedByUserID, r.ResolvedCount = user, n
			delete(resolved, resolver{user: user})
		}
		out = append(out, r)
	}
	for r, n := range resolved {
		out = append(out, dbgen.ActorStatisticsRow{ResolvedByUserID: r.user, ServiceAccountID: r.account,
			ResolvedCount: n})
	}
	return out
}

// percentileCont is percentile_cont of sorted values: interpolated between the two nearest ranks.
func percentileCont(sorted []float64, p float64) float64 {
	pos := p * float64(len(sorted)-1)
	lo := int(pos)
	if lo+1 >= len(sorted) {
		return sorted[lo]
	}
	return sorted[lo] + (pos-float64(lo))*(sorted[lo+1]-sorted[lo])
}

func (f *fakeDB) ListStatisticsGroupLabels(_ context.Context, arg dbgen.ListStatisticsGroupLabelsParams) (
	[]dbgen.ListStatisticsGroupLabelsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListStatisticsGroupLabels"); err != nil {
		return nil, err
	}
	byLabels := map[string][]int64{}
	for _, g := range f.groups {
		if g.CreatedAt.Before(arg.RangeFrom) || !g.CreatedAt.Before(arg.RangeTo) {
			continue
		}
		byLabels[string(g.CommonLabels)] = append(byLabels[string(g.CommonLabels)], g.ID)
	}
	var out []dbgen.ListStatisticsGroupLabelsRow
	for _, labels := range slices.Sorted(maps.Keys(byLabels)) {
		ids := byLabels[labels]
		slices.Sort(ids)
		out = append(out, dbgen.ListStatisticsGroupLabelsRow{CommonLabels: []byte(labels), Ids: ids})
	}
	return out, nil
}

func (f *fakeDB) ListStatisticsTeams(_ context.Context, arg dbgen.ListStatisticsTeamsParams) (
	[]dbgen.ListStatisticsTeamsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListStatisticsTeams"); err != nil {
		return nil, err
	}
	var out []dbgen.ListStatisticsTeamsRow
	for _, r := range f.teamsOf().refs {
		if (len(arg.OnlyIds) > 0 && slices.Contains(arg.OnlyIds, r.ID)) ||
			(len(arg.OnlyIds) == 0 && (!r.Deleted || slices.Contains(arg.WithIds, r.ID))) {
			out = append(out, dbgen.ListStatisticsTeamsRow{ID: r.ID, PublicID: r.PublicID, Name: r.Name})
		}
	}
	slices.SortFunc(out, func(a, b dbgen.ListStatisticsTeamsRow) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

func (f *fakeDB) CountOpenGroupsByIntegration(_ context.Context, arg dbgen.CountOpenGroupsByIntegrationParams) (
	[]dbgen.CountOpenGroupsByIntegrationRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("CountOpenGroupsByIntegration"); err != nil {
		return nil, err
	}
	counts := map[string]int64{}
	for _, g := range f.groups {
		if g.Status == string(StatusResolved) {
			continue
		}
		for _, id := range g.IntegrationIds {
			if r, ok := f.ints[id]; ok && slices.Contains(arg.PublicIds, r.PublicID) {
				counts[r.PublicID]++
			}
		}
	}
	var out []dbgen.CountOpenGroupsByIntegrationRow
	for id, n := range counts {
		out = append(out, dbgen.CountOpenGroupsByIntegrationRow{PublicID: id, Count: n})
	}
	return out, nil
}

func (f *fakeDB) GetRetentionPeriods(context.Context, int64) (dbgen.GetRetentionPeriodsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return dbgen.GetRetentionPeriodsRow{RetentionAlertDetailsDays: f.details,
		RetentionAlertGroupSummariesDays: f.summaries}, f.call("GetRetentionPeriods")
}

func (f *fakeDB) DeleteExpiredMemberships(_ context.Context, arg dbgen.DeleteExpiredMembershipsParams) (int64,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DeleteExpiredMemberships"); err != nil {
		return 0, err
	}
	var n int64
	f.members = slices.DeleteFunc(f.members, func(m *fakeMember) bool {
		if n < int64(arg.BatchSize) && m.state != "firing" && m.ended != nil && m.ended.Before(arg.Cutoff) {
			n++
			return true
		}
		return false
	})
	return n, nil
}

// DeleteExpiredRunSteps deletes the steps of the runs of the resolved Alert Groups that ended before the cutoff, as
// runSteps counts them by Alert Group.
func (f *fakeDB) DeleteExpiredRunSteps(_ context.Context, arg dbgen.DeleteExpiredRunStepsParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DeleteExpiredRunSteps"); err != nil {
		return 0, err
	}
	var n int64
	for _, id := range slices.Sorted(maps.Keys(f.runSteps)) {
		g := f.groups[id]
		if g == nil || g.Status != string(StatusResolved) || !g.ResolvedAt.Time.Before(arg.Cutoff) {
			continue
		}
		take := min(int64(f.runSteps[id]), int64(arg.BatchSize)-n)
		f.runSteps[id] -= int(take)
		n += take
	}
	return n, nil
}

func (f *fakeDB) DeleteExpiredGroups(_ context.Context, arg dbgen.DeleteExpiredGroupsParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DeleteExpiredGroups"); err != nil {
		return 0, err
	}
	var n int64
	for _, id := range slices.Sorted(maps.Keys(f.groups)) {
		g := f.groups[id]
		if n == int64(arg.BatchSize) || g.Status != string(StatusResolved) || !g.ResolvedAt.Time.Before(arg.Cutoff) ||
			slices.ContainsFunc(f.members, func(m *fakeMember) bool { return m.movedTo == id }) {
			continue
		}
		delete(f.groups, id)
		n++
		f.members = slices.DeleteFunc(f.members, func(m *fakeMember) bool { return m.group == id })
		for _, other := range f.groups {
			if other.FiringAgainAfterID.Int64 == id {
				other.FiringAgainAfterID = pgtype.Int8{}
			}
		}
	}
	return n, nil
}

// summary adds an Alert Group row as the list reads it: number n on the Route, started at start, resolved at
// resolved when it is not zero, with the common labels and the title.
func (h *harness) summary(n int64, route int64, start, resolved time.Time, title string,
	labels map[string]string) *dbgen.LockGroupsRow {
	lb, _ := json.Marshal(labels)
	g := &dbgen.LockGroupsRow{ID: 1000 + n, PublicID: fmt.Sprintf("AG%012d", n), Number: n, RouteID: route,
		Title: title, Status: string(StatusFiring), SeverityLevel: "warning", CommonLabels: lb,
		CommonAnnotations: []byte(`{}`), GroupKeyValues: []byte(`{}`), GroupKeySha256: []byte("key"),
		IntegrationIds: []int64{5}, CreatedAt: start, LastChangedAt: start}
	if !resolved.IsZero() {
		g.Status, g.ResolvedAt = string(StatusResolved), pgtype.Timestamptz{Time: resolved, Valid: true}
		g.ResolvedByKind = pgtype.Text{String: ResolvedBySystem, Valid: true}
		g.ResolveReason = pgtype.Text{String: "resolved", Valid: true}
		g.LastChangedAt = resolved
	}
	h.db.groups[g.ID] = g
	return g
}

func numbers(page ListPage) []int64 {
	out := []int64{}
	for _, v := range page.Groups {
		out = append(out, v.Number)
	}
	return out
}

func (h *harness) list(t *testing.T, r ListRequest) ListPage {
	t.Helper()
	if r.Limit == 0 {
		r.Limit = 50
	}
	page, err := h.svc.List(t.Context(), r)
	if err != nil {
		t.Fatalf("list %+v: %v", r, err)
	}
	return page
}

func eq(m matchers.Op, name, value string) matchers.Matcher {
	out, err := matchers.New(name, m, value)
	if err != nil {
		panic(err)
	}
	return out
}

// TestList covers the list of C-09.FR-13 on the fake: the default open tab over the last ListRange with an open Alert
// Group started earlier (C-09.AC-5), the status, the overlap of a range, #N and number ignoring it (C-09.AC-23),
// text search escaped for ILIKE, the common-labels rule of Matchers (C-09.AC-25), label_values, and each filter.
func TestList(t *testing.T) {
	h := newHarness(t)
	h.clock.Set(t0)
	payments := map[string]string{"namespace": "payments", "alertname": "KubePodCrashLooping"}
	h.summary(1, 2, t0.Add(-10*24*time.Hour), time.Time{}, "OldButOpen", payments)
	pay := h.summary(2, 2, t0.Add(-time.Hour), time.Time{}, "KubePodCrashLooping", payments)
	pay.Summary = pgtype.Text{String: "Pod postgres-0 is crash looping", Valid: true}
	pay.SeverityLevel = "critical"
	h.summary(3, 3, t0.Add(-2*time.Hour), time.Time{}, "Mixed 100%_done", map[string]string{"alertname": "M"})
	gone := h.summary(4, 2, t0.Add(-60*24*time.Hour), t0.Add(-59*24*time.Hour), "Gone", payments)
	recent := h.summary(5, 3, t0.Add(-3*24*time.Hour), t0.Add(-2*24*time.Hour), "Recent", map[string]string{
		"namespace": "billing"})
	recent.ReopenCount = 2
	recent.ResolvedByKind, recent.ResolveReason = pgtype.Text{String: ResolvedByUser, Valid: true}, pgtype.Text{}
	recent.ResolvedByUserID = pgtype.Int8{Int64: 9, Valid: true}
	h.db.users[9] = dbgen.ListUserRefsRow{ID: 9, PublicID: "SRAAAAAAAAAAAA", Name: "Ann", Login: "ann",
		Status: "active"}

	if got := numbers(h.list(t, ListRequest{})); !slices.Equal(got, []int64{2, 3, 1}) {
		t.Errorf("default open = %v", got)
	}
	if got := numbers(h.list(t, ListRequest{Filter: Filter{Statuses: allStatuses}})); !slices.Equal(got,
		[]int64{2, 3, 5, 1}) {
		t.Errorf("all statuses in the default range = %v", got)
	}
	from, to := t0.Add(-100*24*time.Hour), t0.Add(-58*24*time.Hour)
	if got := numbers(h.list(t, ListRequest{Filter: Filter{Statuses: []Status{StatusResolved}, From: &from,
		To: &to}})); !slices.Equal(got, []int64{4}) {
		t.Errorf("an old range = %v", got)
	}
	n := int64(4)
	for _, r := range []ListRequest{{Filter: Filter{Number: &n}}, {Filter: Filter{Query: " #4 "}}} {
		if got := h.list(t, r); len(got.Groups) != 1 || got.Groups[0].PublicID != gone.PublicID {
			t.Errorf("number %+v = %v", r.Filter, numbers(got))
		}
	}
	if got := numbers(h.list(t, ListRequest{Filter: Filter{Number: &n, Statuses: []Status{StatusFiring}}})); len(got) != 0 {
		t.Errorf("an explicit status with a number = %v", got)
	}
	if got := h.list(t, ListRequest{Filter: Filter{Query: "POSTGRES"}}); len(got.Groups) != 1 ||
		got.Groups[0].Number != 2 || !got.Groups[0].Urgent {
		t.Errorf("search = %+v", got.Groups)
	}
	if got := numbers(h.list(t, ListRequest{Filter: Filter{Query: "100%_"}})); !slices.Equal(got, []int64{3}) {
		t.Errorf("search with wildcards = %v", got)
	}
	if got := numbers(h.list(t, ListRequest{Filter: Filter{Query: "#x"}})); len(got) != 0 {
		t.Errorf("a #-search that is no number = %v", got)
	}
	ns := eq(matchers.Equal, "namespace", "payments")
	if got := numbers(h.list(t, ListRequest{Filter: Filter{Matchers: []matchers.Matcher{ns}}})); !slices.Equal(got,
		[]int64{2, 1}) {
		t.Errorf("namespace=payments = %v", got)
	}
	urgent, notUrgent := true, false
	if got := numbers(h.list(t, ListRequest{Filter: Filter{Matchers: []matchers.Matcher{ns}, Urgent: &urgent}})); !slices.Equal(got, []int64{2}) {
		t.Errorf("payments and urgent = %v", got)
	}
	if got := numbers(h.list(t, ListRequest{Filter: Filter{Urgent: &notUrgent}})); !slices.Equal(got, []int64{3, 1}) {
		t.Errorf("not urgent = %v", got)
	}
	// Matchers other than = with a value go to Go, on the common labels: an absent label is empty.
	for _, c := range []struct {
		m    matchers.Matcher
		want []int64
	}{
		{eq(matchers.NotEqual, "namespace", "payments"), []int64{3}},
		{eq(matchers.Regexp, "namespace", "pay.*"), []int64{2, 1}},
		{eq(matchers.NotRegexp, "namespace", "pay.*"), []int64{3}},
		{eq(matchers.Equal, "namespace", ""), []int64{3}},
	} {
		if got := numbers(h.list(t, ListRequest{Filter: Filter{Matchers: []matchers.Matcher{c.m}}})); !slices.Equal(got,
			c.want) {
			t.Errorf("%s = %v, want %v", c.m, got, c.want)
		}
	}
	two := ListRequest{Filter: Filter{Matchers: []matchers.Matcher{ns, eq(matchers.Equal, "namespace", "payments")}}}
	if got := numbers(h.list(t, two)); !slices.Equal(got, []int64{2, 1}) {
		t.Errorf("two matchers on one label = %v", got)
	}
	all := Filter{Statuses: allStatuses, From: &from}
	byUser, bySystem, reason := ResolvedByUser, ResolvedBySystem, "resolved"
	reopened := true
	for _, c := range []struct {
		name string
		f    func(*Filter)
		want []int64
	}{
		{"route", func(f *Filter) { f.Routes = []string{"RTNETAAAAAAAAA"} }, []int64{3, 5}},
		{"integration", func(f *Filter) { f.Integrations = []string{"NTAAAAAAAAAAAA"} }, []int64{2, 3, 5, 1, 4}},
		{"severity", func(f *Filter) { f.Severities = []organization.SeverityLevel{"critical"} }, []int64{2}},
		{"resolved by user", func(f *Filter) { f.ResolvedBy = &byUser }, []int64{5}},
		{"resolved by system", func(f *Filter) { f.ResolvedBy, f.ResolveReason = &bySystem, &reason }, []int64{4}},
		{"reopened", func(f *Filter) { f.Reopened = &reopened }, []int64{5}},
		{"not reopened", func(f *Filter) { f.Reopened = &notUrgent }, []int64{2, 3, 1, 4}},
	} {
		f := all
		c.f(&f)
		if got := numbers(h.list(t, ListRequest{Filter: f})); !slices.Equal(got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, got, c.want)
		}
	}
	// label_values, the resolution with its User, Integrations and details_removed.
	page := h.list(t, ListRequest{Filter: all, LabelColumns: []string{"namespace", "pod"}})
	byNumber := map[int64]View{}
	for _, v := range page.Groups {
		byNumber[v.Number] = v
	}
	if v := byNumber[2]; !maps.Equal(v.LabelValues, map[string]string{"namespace": "payments"}) ||
		len(v.Integrations) != 1 || v.Integrations[0].Name != "lab" || v.Route.Name != "db" || v.DetailsRemoved {
		t.Errorf("#2 = %+v", v)
	}
	if v := byNumber[3]; len(v.LabelValues) != 0 || v.LabelValues == nil {
		t.Errorf("#3 label values = %v", v.LabelValues)
	}
	if v := byNumber[5]; v.Resolution == nil || v.Resolution.By != ResolvedByUser || v.Resolution.Actor == nil ||
		v.Resolution.Actor.Name != "Ann" || v.ReopenCount != 2 {
		t.Errorf("#5 = %+v", v)
	}
	if v := byNumber[4]; v.DetailsRemoved || v.Resolution == nil || v.Resolution.ReasonCode == nil {
		t.Errorf("#4 = %+v", v)
	}
	h.db.details = 30
	if v := h.list(t, ListRequest{Filter: Filter{Number: &n}}).Groups[0]; !v.DetailsRemoved || v.LabelValues != nil {
		t.Errorf("#4 after 30 days of details = %+v", v)
	}
	if got := h.list(t, ListRequest{Filter: all}); got.Groups[0].DetailsRemoved {
		t.Error("an open alert group has its details removed")
	}
}

// TestListCursor pages each of the four orders by cursor: positions on (time, id) keep their place when Alert Groups
// are inserted before them, and the pages put together are the whole list.
func TestListCursor(t *testing.T) {
	h := newHarness(t)
	for i := range int64(7) {
		g := h.summary(i+1, 2, t0.Add(-time.Duration(i)*time.Hour), time.Time{}, "G", nil)
		g.LastChangedAt = t0.Add(-time.Duration(i%3) * time.Minute)
	}
	for _, c := range []struct {
		sort Sort
		want []int64
	}{
		{SortStartedDesc, []int64{1, 2, 3, 4, 5, 6, 7}},
		{SortStarted, []int64{7, 6, 5, 4, 3, 2, 1}},
		{SortChangedDesc, []int64{7, 4, 1, 5, 2, 6, 3}},
		{SortChanged, []int64{3, 6, 2, 5, 1, 4, 7}},
		{"", []int64{1, 2, 3, 4, 5, 6, 7}},
	} {
		var got []int64
		var after *ListPosition
		for range 10 {
			page := h.list(t, ListRequest{Sort: c.sort, After: after, Limit: 3})
			got = append(got, numbers(page)...)
			if page.Next == nil {
				break
			}
			after = page.Next
			// An Alert Group that starts meanwhile does not move the next page.
			h.summary(100+int64(len(got)), 2, t0.Add(time.Duration(len(got))*time.Minute), time.Time{}, "New", nil)
		}
		desc := c.sort != SortStarted && c.sort != SortChanged
		if len(got) < 7 || !slices.Equal(got[:7], c.want) || (desc && len(got) != 7) {
			t.Errorf("%q pages = %v, want %v", c.sort, got, c.want)
		}
		for id, g := range h.db.groups {
			if g.Number >= 100 {
				delete(h.db.groups, id)
			}
		}
	}
}

// TestListRowwiseBatches: with Matchers that Go applies, the list reads batch after batch until the page is full,
// and returns the position to go on from once it has read maxScan rows.
func TestListRowwiseBatches(t *testing.T) {
	h := newHarness(t)
	for i := range int64(maxScan + 500) {
		labels := map[string]string{"pod": "other"}
		if i%1000 == 999 {
			labels["pod"] = "api-1"
		}
		h.summary(i+1, 2, t0.Add(-time.Duration(i)*time.Second), time.Time{}, "G", labels)
	}
	re := eq(matchers.Regexp, "pod", "api-.*")
	page := h.list(t, ListRequest{Filter: Filter{Matchers: []matchers.Matcher{re}}, Limit: 3})
	if !slices.Equal(numbers(page), []int64{1000, 2000, 3000}) || page.Next == nil || page.Next.ID != 1000+3000 {
		t.Fatalf("first page %v next %+v", numbers(page), page.Next)
	}
	if h.db.calls["ListGroupsStartedDesc"] != 40 {
		t.Errorf("batches %d", h.db.calls["ListGroupsStartedDesc"])
	}
	page = h.list(t, ListRequest{Filter: Filter{Matchers: []matchers.Matcher{re}}, Limit: 50})
	if got := numbers(page); len(got) != 10 || got[9] != 10000 || page.Next == nil || page.Next.ID != 1000+10000 {
		t.Fatalf("a page that hit maxScan %v next %+v", got, page.Next)
	}
	page = h.list(t, ListRequest{Filter: Filter{Matchers: []matchers.Matcher{re}}, Limit: 50, After: page.Next})
	if got := numbers(page); len(got) != 0 || page.Next != nil {
		t.Errorf("the last page %v next %+v", got, page.Next)
	}
}

// TestListErrors: unknown Routes and Integrations, a range that ends before it starts, and failing queries.
func TestListErrors(t *testing.T) {
	h := newHarness(t)
	h.summary(1, 2, t0, time.Time{}, "G", map[string]string{"a": "b"})
	ctx := t.Context()
	from := t0.Add(time.Hour)
	for _, c := range []struct {
		f       Filter
		pointer string
		code    string
	}{
		{Filter{Routes: []string{"RTZZZZZZZZZZZZ"}}, "/query/route", CodeUnknownID},
		{Filter{Routes: []string{"bad"}}, "/query/route", CodeUnknownID},
		{Filter{Integrations: []string{"NTZZZZZZZZZZZZ"}}, "/query/integration", CodeUnknownID},
		{Filter{From: &from}, "/query/from", CodeOutOfRange},
	} {
		_, err := h.svc.List(ctx, ListRequest{Filter: c.f, Limit: 5})
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Pointer != c.pointer || fe.Code != c.code || fe.Error() == "" {
			t.Errorf("%+v = %v", c.f, err)
		}
		if _, err := h.svc.Counts(ctx, c.f); !errors.As(err, &fe) {
			t.Errorf("counts %+v = %v", c.f, err)
		}
	}
	re := eq(matchers.Regexp, "a", "b")
	for _, q := range []string{"ListRoutesByPublicID", "ListIntegrationsByPublicID", "GetListSettings",
		"ListGroupsStartedDesc", "ListIntegrationRefs"} {
		h.db.fail[q] = errBoom
		_, err := h.svc.List(ctx, ListRequest{Filter: Filter{Routes: []string{"RTDBAAAAAAAAAA"},
			Integrations: []string{"NTAAAAAAAAAAAA"}}, Limit: 5})
		if !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", q, err)
		}
		delete(h.db.fail, q)
	}
	for _, sort := range []Sort{SortStarted, SortChanged, SortChangedDesc} {
		name := map[Sort]string{SortStarted: "ListGroupsStartedAsc", SortChanged: "ListGroupsChangedAsc",
			SortChangedDesc: "ListGroupsChangedDesc"}[sort]
		h.db.fail[name] = errBoom
		if _, err := h.svc.List(ctx, ListRequest{Sort: sort, Limit: 5}); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", name, err)
		}
		delete(h.db.fail, name)
	}
	h.db.groups[1001].CommonLabels = []byte(`[`)
	if _, err := h.svc.List(ctx, ListRequest{Filter: Filter{Matchers: []matchers.Matcher{re}}, Limit: 5}); err == nil {
		t.Error("broken common labels with a matcher")
	}
	if _, err := h.svc.List(ctx, ListRequest{LabelColumns: []string{"a"}, Limit: 5}); err == nil {
		t.Error("broken common labels with a label column")
	}
	if _, err := h.svc.Counts(ctx, Filter{Matchers: []matchers.Matcher{re}}); err == nil {
		t.Error("broken common labels in the counts")
	}
	h.db.fail["CountGroups"] = errBoom
	if _, err := h.svc.Counts(ctx, Filter{}); !errors.Is(err, errBoom) {
		t.Errorf("counts: %v", err)
	}
}

// TestCounts counts per status tab with the filters of the list, its status and number aside, and Matchers that Go
// applies on the common labels.
func TestCounts(t *testing.T) {
	h := newHarness(t)
	payments := map[string]string{"namespace": "payments"}
	h.summary(1, 2, t0.Add(-time.Hour), time.Time{}, "A", payments)
	g := h.summary(2, 2, t0.Add(-time.Hour), time.Time{}, "B", payments)
	g.Status, g.OwnerUserID = string(StatusAcknowledged), pgtype.Int8{Int64: 9, Valid: true}
	g = h.summary(3, 2, t0.Add(-time.Hour), time.Time{}, "C", map[string]string{"namespace": "billing"})
	g.Status = string(StatusSnoozed)
	h.summary(4, 2, t0.Add(-2*time.Hour), t0.Add(-time.Hour), "D", payments)
	h.summary(5, 2, t0.Add(-30*24*time.Hour), t0.Add(-29*24*time.Hour), "E", payments)
	if c, err := h.svc.Counts(t.Context(), Filter{Statuses: []Status{StatusFiring}}); err != nil ||
		c != (Counts{Firing: 1, Acknowledged: 1, Snoozed: 1, Resolved: 1, All: 4}) {
		t.Errorf("counts = %+v, %v", c, err)
	}
	ns := eq(matchers.Equal, "namespace", "payments")
	if c, _ := h.svc.Counts(t.Context(), Filter{Matchers: []matchers.Matcher{ns}}); c != (Counts{Firing: 1,
		Acknowledged: 1, Resolved: 1, All: 3}) {
		t.Errorf("payments = %+v", c)
	}
	re := eq(matchers.NotRegexp, "namespace", "pay.*")
	if c, _ := h.svc.Counts(t.Context(), Filter{Matchers: []matchers.Matcher{re}}); c != (Counts{Snoozed: 1,
		All: 1}) {
		t.Errorf("not payments = %+v", c)
	}
	if c, _ := h.svc.Counts(t.Context(), Filter{Query: "#5"}); c != (Counts{Resolved: 1, All: 1}) {
		t.Errorf("#5 = %+v", c)
	}
}

// TestOwnerFilters is C-10.FR-13, C-10.AC-19 and C-09.FR-13: owner=me, owner=none, owner=<id> and snoozed_no_end
// select the list and the counts; owner=me is unsupported for a Service account, and an unknown user is unknown_id.
func TestOwnerFilters(t *testing.T) {
	h := newHarness(t)
	h.people()
	mine := h.summary(1, 2, t0.Add(-time.Hour), time.Time{}, "A", nil)
	mine.Status, mine.OwnerUserID = string(StatusAcknowledged), i8(owner)
	bobs := h.summary(2, 2, t0.Add(-time.Hour), time.Time{}, "B", nil)
	bobs.Status, bobs.OwnerUserID = string(StatusAcknowledged), i8(bobID)
	h.summary(3, 2, t0.Add(-time.Hour), time.Time{}, "C", nil)
	noEnd := h.summary(4, 2, t0.Add(-time.Hour), time.Time{}, "D", nil)
	noEnd.Status, noEnd.SnoozeNoEnd, noEnd.SnoozedByUserID = string(StatusSnoozed), true, i8(owner)
	until := h.summary(5, 2, t0.Add(-time.Hour), time.Time{}, "E", nil)
	until.Status, until.SnoozeUntil, until.SnoozedByUserID = string(StatusSnoozed), ts(t0.Add(time.Hour)), i8(owner)
	h.summary(6, 2, t0.Add(-2*time.Hour), t0.Add(-time.Hour), "F", nil)
	yes, no := true, false
	for _, c := range []struct {
		name   string
		f      Filter
		want   []int64
		counts Counts
	}{
		{"me", Filter{Owner: OwnerMe, Me: alice.Actor}, []int64{1}, Counts{Acknowledged: 1, All: 1}},
		{"a user", Filter{Owner: bob.Actor.PublicID}, []int64{2}, Counts{Acknowledged: 1, All: 1}},
		{"a user, lower case", Filter{Owner: strings.ToLower(bob.Actor.PublicID)}, []int64{2},
			Counts{Acknowledged: 1, All: 1}},
		{"nobody", Filter{Owner: OwnerNone}, []int64{5, 4, 3}, Counts{Firing: 1, Snoozed: 2, Resolved: 1, All: 4}},
		{"snoozed with no end", Filter{SnoozedNoEnd: &yes}, []int64{4}, Counts{Snoozed: 1, All: 1}},
		{"not snoozed with no end", Filter{SnoozedNoEnd: &no}, []int64{5, 3, 2, 1},
			Counts{Firing: 1, Acknowledged: 2, Snoozed: 1, Resolved: 1, All: 5}},
		{"nobody, with no end", Filter{Owner: OwnerNone, SnoozedNoEnd: &yes}, []int64{4}, Counts{Snoozed: 1, All: 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := numbers(h.list(t, ListRequest{Filter: c.f})); !slices.Equal(got, c.want) {
				t.Errorf("list = %v, want %v", got, c.want)
			}
			if got, err := h.svc.Counts(t.Context(), c.f); err != nil || got != c.counts {
				t.Errorf("counts = %+v %v, want %+v", got, err, c.counts)
			}
		})
	}
	for _, c := range []struct {
		f    Filter
		code string
	}{
		{Filter{Owner: OwnerMe, Me: robot.Actor}, CodeUnsupported},
		{Filter{Owner: OwnerMe}, CodeUnsupported},
		{Filter{Owner: "SRZZZZZZZZZZZZ"}, CodeUnknownID},
		{Filter{Owner: "bob"}, CodeUnknownID},
	} {
		_, err := h.svc.List(t.Context(), ListRequest{Filter: c.f, Limit: 5})
		if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != "/query/owner" || f.Code != c.code {
			t.Errorf("list %+v = %v", c.f, err)
		}
		if _, err := h.svc.Counts(t.Context(), c.f); code(err) != "/query/owner "+c.code {
			t.Errorf("counts %+v = %v", c.f, err)
		}
	}
	h.db.fail["ListUsersByPublicID"] = errBoom
	if _, err := h.svc.List(t.Context(), ListRequest{Filter: Filter{Owner: bob.Actor.PublicID}, Limit: 5}); !errors.Is(
		err, errBoom) {
		t.Errorf("a failing user lookup = %v", err)
	}
}

// TestDeliveryProblem is C-13.FR-12, C-13.AC-10 and C-09.FR-13: delivery_problem selects the list and the counts,
// and the list items and the Alert Group carry it.
func TestDeliveryProblem(t *testing.T) {
	h := newHarness(t)
	h.summary(1, 2, t0.Add(-time.Hour), time.Time{}, "A", nil)
	acked := h.summary(2, 2, t0.Add(-time.Hour), time.Time{}, "B", nil)
	acked.Status = string(StatusAcknowledged)
	h.summary(3, 2, t0.Add(-time.Hour), time.Time{}, "C", nil)
	h.db.problems = map[int64]bool{1001: true, 1002: true}
	yes, no := true, false
	for _, c := range []struct {
		name   string
		f      Filter
		want   []int64
		counts Counts
	}{
		{"with a problem", Filter{DeliveryProblem: &yes}, []int64{2, 1}, Counts{Firing: 1, Acknowledged: 1, All: 2}},
		{"without", Filter{DeliveryProblem: &no}, []int64{3}, Counts{Firing: 1, All: 1}},
		{"any", Filter{}, []int64{3, 2, 1}, Counts{Firing: 2, Acknowledged: 1, All: 3}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := numbers(h.list(t, ListRequest{Filter: c.f})); !slices.Equal(got, c.want) {
				t.Errorf("list = %v, want %v", got, c.want)
			}
			if got, err := h.svc.Counts(t.Context(), c.f); err != nil || got != c.counts {
				t.Errorf("counts = %+v %v, want %+v", got, err, c.counts)
			}
		})
	}
	for _, v := range h.list(t, ListRequest{}).Groups {
		if v.DeliveryProblem != (v.Number != 3) {
			t.Errorf("#%d delivery problem %v", v.Number, v.DeliveryProblem)
		}
	}
	for n, want := range map[int64]bool{1: true, 3: false} {
		v, err := h.svc.Get(t.Context(), h.db.groups[1000+n].PublicID)
		if err != nil || v.DeliveryProblem != want {
			t.Errorf("get #%d = %v %v", n, v.DeliveryProblem, err)
		}
	}
}

// TestUnclaimedAndNextNotice is C-09.FR-13, C-17.FR-3, FR-9 and C-17.AC-6: unclaimed selects the list and the
// counts, and the list items and the Alert Group carry it with the next notice, the earliest of the ack_timeout and
// reminder timers, none without one.
func TestUnclaimedAndNextNotice(t *testing.T) {
	h := newHarness(t)
	h.summary(1, 2, t0.Add(-time.Hour), time.Time{}, "A", nil).Unclaimed = true
	acked := h.summary(2, 2, t0.Add(-time.Hour), time.Time{}, "B", nil)
	acked.Status = string(StatusAcknowledged)
	h.summary(3, 2, t0.Add(-time.Hour), time.Time{}, "C", nil)
	h.db.timers[timerKey(1003, TimerAckTimeout)] = t0.Add(15 * time.Minute)
	h.db.timers[timerKey(1002, TimerReminder)] = t0.Add(4 * time.Hour)
	h.db.timers[timerKey(1002, TimerSnoozeEnd)] = t0.Add(time.Hour)
	yes, no := true, false
	for _, c := range []struct {
		name   string
		f      Filter
		want   []int64
		counts Counts
	}{
		{"unclaimed", Filter{Unclaimed: &yes}, []int64{1}, Counts{Firing: 1, All: 1}},
		{"claimed", Filter{Unclaimed: &no}, []int64{3, 2}, Counts{Firing: 1, Acknowledged: 1, All: 2}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := numbers(h.list(t, ListRequest{Filter: c.f})); !slices.Equal(got, c.want) {
				t.Errorf("list = %v, want %v", got, c.want)
			}
			if got, err := h.svc.Counts(t.Context(), c.f); err != nil || got != c.counts {
				t.Errorf("counts = %+v %v, want %+v", got, err, c.counts)
			}
		})
	}
	want := map[int64]*NextNotice{1: nil, 2: {TimerReminder, t0.Add(4 * time.Hour)},
		3: {TimerAckTimeout, t0.Add(15 * time.Minute)}}
	same := func(a, b *NextNotice) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	for _, v := range h.list(t, ListRequest{}).Groups {
		if v.Unclaimed != (v.Number == 1) || !same(v.NextNotice, want[v.Number]) {
			t.Errorf("#%d unclaimed %v, next %+v", v.Number, v.Unclaimed, v.NextNotice)
		}
	}
	for n, next := range want {
		v, err := h.svc.Get(t.Context(), h.db.groups[1000+n].PublicID)
		if err != nil || v.Unclaimed != (n == 1) || !same(v.NextNotice, next) {
			t.Errorf("get #%d = %v %+v %v", n, v.Unclaimed, v.NextNotice, err)
		}
	}
}

// TestKeptBackFilter is C-34.FR-21 and C-09.FR-1: kept_back selects the list and the counts, the Alert Groups kept back
// or the others, and the list items carry kept_back with the Maintenance windows that keep them back, read once for
// the page and only when an item is kept back.
func TestKeptBackFilter(t *testing.T) {
	h := newHarness(t)
	h.summary(1, 2, t0.Add(-time.Hour), time.Time{}, "A", nil).KeptBack = true
	h.summary(2, 2, t0.Add(-time.Hour), time.Time{}, "B", nil)
	resolved := h.summary(3, 2, t0.Add(-time.Hour), t0.Add(-time.Minute), "C", nil)
	resolved.KeptBack = true
	h.window(71, "MW0000000000K1")
	h.db.maint().kept[1001] = []int64{71}
	h.db.maint().kept[1003] = []int64{71}
	yes, no := true, false
	for _, c := range []struct {
		name     string
		f        Filter
		statuses []Status
		want     []int64
		counts   Counts
	}{
		{"kept back", Filter{KeptBack: &yes}, nil, []int64{1}, Counts{Firing: 1, Resolved: 1, All: 2}},
		{"kept back, every status", Filter{KeptBack: &yes}, allStatuses, []int64{3, 1},
			Counts{Firing: 1, Resolved: 1, All: 2}},
		{"not kept back", Filter{KeptBack: &no}, nil, []int64{2}, Counts{Firing: 1, All: 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := c.f
			f.Statuses = c.statuses
			if got := numbers(h.list(t, ListRequest{Filter: f})); !slices.Equal(got, c.want) {
				t.Errorf("list = %v, want %v", got, c.want)
			}
			if got, err := h.svc.Counts(t.Context(), c.f); err != nil || got != c.counts {
				t.Errorf("counts = %+v %v, want %+v", got, err, c.counts)
			}
		})
	}
	reads := h.db.calls["ListGroupsMaintenanceWindows"]
	for _, v := range h.list(t, ListRequest{}).Groups {
		if v.KeptBack != (v.Number == 1) || len(v.MaintenanceWindows) != map[int64]int{1: 1, 2: 0}[v.Number] ||
			v.MaintenanceWindows == nil {
			t.Errorf("#%d kept back %v by %+v", v.Number, v.KeptBack, v.MaintenanceWindows)
		}
		if v.Number == 1 && v.MaintenanceWindows[0].PublicID != "MW0000000000K1" {
			t.Errorf("#1 windows %+v", v.MaintenanceWindows)
		}
	}
	if h.db.calls["ListGroupsMaintenanceWindows"] != reads+1 {
		t.Errorf("read the windows %d times for a page", h.db.calls["ListGroupsMaintenanceWindows"]-reads)
	}
	reads = h.db.calls["ListGroupsMaintenanceWindows"]
	h.list(t, ListRequest{Filter: Filter{KeptBack: &no}})
	if h.db.calls["ListGroupsMaintenanceWindows"] != reads {
		t.Error("a page without an Alert Group kept back read the windows")
	}
	h.db.fail["ListGroupsMaintenanceWindows"] = errBoom
	if _, err := h.svc.List(t.Context(), ListRequest{Limit: 10}); !errors.Is(err, errBoom) {
		t.Errorf("a failed read of the windows = %v", err)
	}
}

func TestListAttachments(t *testing.T) {
	h := newHarness(t)
	at := func(m int) time.Time { return t0.Add(-time.Hour + time.Duration(m)*time.Minute) }
	main := h.summary(1, 2, at(1), time.Time{}, "PostgresPrimaryDown", map[string]string{"team": "db"})
	a := h.summary(2, 2, at(2), time.Time{}, "CheckoutLatencyHigh", map[string]string{"team": "pay"})
	b := h.summary(3, 3, at(3), time.Time{}, "PaymentsErrorRate", map[string]string{"team": "pay"})
	other := h.summary(4, 2, at(4), time.Time{}, "Spare", map[string]string{"team": "pay"})
	c := h.summary(5, 2, at(5), time.Time{}, "Elsewhere", nil)
	a.AttachedToID, b.AttachedToID, c.AttachedToID = i8(main.ID), i8(main.ID), i8(other.ID)
	b.Status, b.OwnerUserID = string(StatusAcknowledged), i8(bobID)
	// The batch already carries both sides of each attachment. A Detach before reading the titles cannot split them.
	names := h.db.calls["ListTimelineGroups"]
	h.db.before["ListTimelineGroups"] = func() { a.AttachedToID = pgtype.Int8{} }
	page := h.list(t, ListRequest{Filter: Filter{Statuses: allStatuses}})
	if h.db.calls["ListTimelineGroups"] != names+1 || a.AttachedToID.Valid {
		t.Error("expected one read of the titles after a concurrent Detach")
	}
	ref := &GroupRef{PublicID: main.PublicID, Number: 1, Title: "PostgresPrimaryDown"}
	for _, v := range page.Groups {
		var to *GroupRef
		count := map[int64]int64{1: 2, 4: 1}[v.Number]
		allowed := "[acknowledge resolve snooze add_note attach]"
		switch v.Number {
		case 1:
			allowed = "[acknowledge resolve snooze add_note]"
		case 2, 3:
			to, allowed = ref, "[add_note detach]"
		case 4:
			allowed = "[acknowledge resolve snooze add_note]"
		case 5:
			to, allowed = &GroupRef{PublicID: other.PublicID, Number: 4, Title: "Spare"}, "[add_note detach]"
		}
		if !reflect.DeepEqual(v.AttachedTo, to) || v.AttachedCount != count ||
			fmt.Sprint(v.Allowed(bobAttacher)) != allowed {
			t.Errorf("#%d: attached to %+v, %d attached, allowed %v", v.Number, v.AttachedTo,
				v.AttachedCount, v.Allowed(bobAttacher))
		}
	}
	// A main Alert Group that summary retention deleted names nothing.
	delete(h.db.groups, main.ID)
	for _, v := range h.list(t, ListRequest{Filter: Filter{Statuses: allStatuses}}).Groups {
		if v.AttachedTo != nil && v.Number != 5 {
			t.Errorf("#%d after the deletion of #1: %+v", v.Number, v.AttachedTo)
		}
	}
	h.db.fail["ListTimelineGroups"] = errBoom
	if _, err := h.svc.List(t.Context(), ListRequest{Limit: 10}); !errors.Is(err, errBoom) {
		t.Errorf("a failed read of the titles = %v", err)
	}
}

// TestAttachedFilter is C-37.FR-13 and C-09.FR-13 revised for L2: attached selects the list and the counts, the
// Alert Groups attached to a main one or the others, and attached_to those of one main Alert Group, combined with the
// other filters by AND and paged by the list's cursor; an unknown or malformed attached_to is a FieldError. Each item
// carries attached_to, attached_count and resolved_with as getAlertGroup does, read once for the page, so that
// allowed_commands offers an attached Alert Group only add_note and detach and a main one no attach.
func TestAttachedFilter(t *testing.T) {
	h := newHarness(t)
	at := func(m int) time.Time { return t0.Add(-time.Hour + time.Duration(m)*time.Minute) }
	main := h.summary(1, 2, at(1), time.Time{}, "PostgresPrimaryDown", map[string]string{"team": "db"})
	a := h.summary(2, 2, at(2), time.Time{}, "CheckoutLatencyHigh", map[string]string{"team": "pay"})
	b := h.summary(3, 3, at(3), time.Time{}, "PaymentsErrorRate", map[string]string{"team": "pay"})
	other := h.summary(4, 2, at(4), time.Time{}, "Spare", map[string]string{"team": "pay"})
	c := h.summary(5, 2, at(5), time.Time{}, "Elsewhere", nil)
	with := h.summary(6, 2, at(6), at(30), "ResolvedWith", nil)
	a.AttachedToID, b.AttachedToID, c.AttachedToID = i8(main.ID), i8(main.ID), i8(other.ID)
	b.Status, b.OwnerUserID = string(StatusAcknowledged), i8(bobID)
	with.ResolvedWithID, with.ResolvedByKind = i8(main.ID), txt(ResolvedByUser)
	yes, no := true, false
	for _, tc := range []struct {
		name     string
		f        Filter
		statuses []Status
		want     []int64
		counts   Counts
	}{
		{"only attached", Filter{Attached: &yes}, nil, []int64{5, 3, 2},
			Counts{Firing: 2, Acknowledged: 1, All: 3}},
		{"none attached", Filter{Attached: &no}, nil, []int64{4, 1}, Counts{Firing: 2, Resolved: 1, All: 3}},
		{"none attached, every status", Filter{Attached: &no}, allStatuses, []int64{6, 4, 1},
			Counts{Firing: 2, Resolved: 1, All: 3}},
		{"attached to #1", Filter{AttachedTo: main.PublicID}, nil, []int64{3, 2},
			Counts{Firing: 1, Acknowledged: 1, All: 2}},
		{"attached to #1 and by Route", Filter{AttachedTo: main.PublicID, Routes: []string{"RTDBAAAAAAAAAA"}}, nil,
			[]int64{2}, Counts{Firing: 1, All: 1}},
		{"attached to #1 and by label", Filter{AttachedTo: main.PublicID, Matchers: []matchers.Matcher{
			eq(matchers.Equal, "team", "pay")}, Attached: &yes}, nil, []int64{3, 2},
			Counts{Firing: 1, Acknowledged: 1, All: 2}},
		{"attached to #1 and none attached", Filter{AttachedTo: main.PublicID, Attached: &no}, nil, []int64{},
			Counts{}},
		{"attached to #4", Filter{AttachedTo: other.PublicID}, nil, []int64{5}, Counts{Firing: 1, All: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.f
			f.Statuses = tc.statuses
			if got := numbers(h.list(t, ListRequest{Filter: f})); !slices.Equal(got, tc.want) {
				t.Errorf("list = %v, want %v", got, tc.want)
			}
			if got, err := h.svc.Counts(t.Context(), tc.f); err != nil || got != tc.counts {
				t.Errorf("counts = %+v %v, want %+v", got, err, tc.counts)
			}
		})
	}
	// The cursor pages the filter as any other.
	first := h.list(t, ListRequest{Filter: Filter{Attached: &yes}, Limit: 2})
	rest := h.list(t, ListRequest{Filter: Filter{Attached: &yes}, Limit: 2, After: first.Next})
	if !slices.Equal(numbers(first), []int64{5, 3}) || !slices.Equal(numbers(rest), []int64{2}) || rest.Next != nil {
		t.Errorf("pages %v then %v", numbers(first), numbers(rest))
	}
	for _, bad := range []string{"AGZZZZZZZZZZZZ", "nonsense", "RTDBAAAAAAAAAA"} {
		_, err := h.svc.List(t.Context(), ListRequest{Filter: Filter{AttachedTo: bad}, Limit: 10})
		if code(err) != "/query/attached_to unknown_id" {
			t.Errorf("attached_to=%s = %v", bad, err)
		}
		if _, err := h.svc.Counts(t.Context(), Filter{AttachedTo: bad}); code(err) != "/query/attached_to unknown_id" {
			t.Errorf("counts attached_to=%s = %v", bad, err)
		}
	}

	// The items carry the attachments, read once each for the page.
	names, counted := h.db.calls["ListTimelineGroups"], h.db.calls["ListAttachedGroupsOf"]
	page := h.list(t, ListRequest{Filter: Filter{Statuses: allStatuses}})
	if h.db.calls["ListTimelineGroups"] != names+1 || h.db.calls["ListAttachedGroupsOf"] != counted {
		t.Errorf("read the attachments %d and %d times for a page", h.db.calls["ListTimelineGroups"]-names,
			h.db.calls["ListAttachedGroupsOf"]-counted)
	}
	ref := &GroupRef{PublicID: main.PublicID, Number: 1, Title: "PostgresPrimaryDown"}
	for _, v := range page.Groups {
		var to, resolvedWith *GroupRef
		count := map[int64]int64{1: 2, 4: 1}[v.Number]
		allowed := "[acknowledge resolve snooze add_note attach]"
		switch v.Number {
		case 1:
			allowed = "[acknowledge resolve snooze add_note]"
		case 2, 3:
			to, allowed = ref, "[add_note detach]"
		case 4:
			allowed = "[acknowledge resolve snooze add_note]"
		case 5:
			to, allowed = &GroupRef{PublicID: other.PublicID, Number: 4, Title: "Spare"}, "[add_note detach]"
		case 6:
			resolvedWith, allowed = ref, "[add_note]"
		}
		if !reflect.DeepEqual(v.AttachedTo, to) || v.AttachedCount != count ||
			!reflect.DeepEqual(v.ResolvedWith, resolvedWith) || fmt.Sprint(v.Allowed(bobAttacher)) != allowed {
			t.Errorf("#%d: attached to %+v, %d attached, resolved with %+v, allowed %v", v.Number, v.AttachedTo,
				v.AttachedCount, v.ResolvedWith, v.Allowed(bobAttacher))
		}
	}
	// A main Alert Group that summary retention deleted names nothing.
	delete(h.db.groups, main.ID)
	for _, v := range h.list(t, ListRequest{Filter: Filter{Statuses: allStatuses}}).Groups {
		if v.AttachedTo != nil && v.Number != 5 || v.ResolvedWith != nil {
			t.Errorf("#%d after the deletion of #1: %+v %+v", v.Number, v.AttachedTo, v.ResolvedWith)
		}
	}
	h.db.fail["GetGroupID"] = errBoom
	if _, err := h.svc.List(t.Context(), ListRequest{Filter: Filter{AttachedTo: other.PublicID},
		Limit: 10}); !errors.Is(err, errBoom) {
		t.Errorf("a failed read of attached_to = %v", err)
	}
	delete(h.db.fail, "GetGroupID")
}

// TestRelated lists the other Alert Groups of the Route and Group key, newest first by cursor, with their duration
// and resolution (C-09.FR-20, C-09.AC-16).
func TestRelated(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	cur := h.summary(4, 2, t0, time.Time{}, "G", nil)
	h.summary(1, 2, t0.Add(-3*time.Hour), t0.Add(-3*time.Hour+10*time.Minute), "G", nil)
	h.summary(2, 2, t0.Add(-2*time.Hour), t0.Add(-2*time.Hour+20*time.Minute), "G", nil)
	other := h.summary(3, 2, t0.Add(-time.Hour), time.Time{}, "G", nil)
	other.GroupKeySha256 = []byte("other")
	h.summary(5, 3, t0.Add(-time.Hour), time.Time{}, "G", nil)
	later := h.summary(6, 2, t0.Add(time.Hour), t0.Add(2*time.Hour), "G", nil)
	later.ResolvedByKind, later.ResolveReason = pgtype.Text{String: ResolvedByUser, Valid: true}, pgtype.Text{}
	later.ResolvedByServiceAccountID = pgtype.Int8{Int64: 4, Valid: true}
	h.db.accounts[4] = dbgen.ListServiceAccountRefsRow{ID: 4, PublicID: "SAAAAAAAAAAAAA", Name: "bot",
		Status: "active"}
	page, err := h.svc.Related(ctx, cur.PublicID, nil, 2)
	if err != nil || len(page.Groups) != 2 || page.Next == nil {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if g := page.Groups[0]; g.Number != 6 || g.Status != StatusResolved || *g.Duration != time.Hour ||
		g.Resolution.Actor == nil || g.Resolution.Actor.Name != "bot" {
		t.Errorf("first = %+v", g)
	}
	page, err = h.svc.Related(ctx, cur.PublicID, page.Next, 2)
	if err != nil || len(page.Groups) != 1 || page.Next != nil || page.Groups[0].Number != 1 ||
		*page.Groups[0].Duration != 10*time.Minute || page.Groups[0].Resolution.By != ResolvedBySystem {
		t.Errorf("second page = %+v, %v", page, err)
	}
	open, _ := h.svc.Related(ctx, later.PublicID, nil, 0)
	if len(open.Groups) != 1 || open.Groups[0].Number != 4 || open.Groups[0].Duration != nil ||
		open.Groups[0].Resolution != nil {
		t.Errorf("an open one = %+v", open)
	}
	for _, id := range []string{"bad", "AGZZZZZZZZZZZZ"} {
		if _, err := h.svc.Related(ctx, id, nil, 5); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", id, err)
		}
	}
	for _, q := range []string{"GetGroupKey", "ListRelatedGroups", "ListServiceAccountRefs"} {
		h.db.fail[q] = errBoom
		if _, err := h.svc.Related(ctx, cur.PublicID, nil, 5); !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", q, err)
		}
		delete(h.db.fail, q)
	}
}

// TestOpenCounts counts the open Alert Groups with an Alert from each Integration (C-09.FR-21).
func TestOpenCounts(t *testing.T) {
	h := newHarness(t)
	h.db.ints[6] = dbgen.ListIntegrationRefsRow{ID: 6, PublicID: "NTBBBBBBBBBBBB", Name: "other"}
	g := h.summary(1, 2, t0, time.Time{}, "A", nil)
	g.IntegrationIds = []int64{5, 6}
	h.summary(2, 2, t0, time.Time{}, "B", nil)
	h.summary(3, 2, t0, t0, "C", nil)
	got, err := h.svc.OpenCounts(t.Context(), []string{"NTAAAAAAAAAAAA", "NTBBBBBBBBBBBB", "NTCCCCCCCCCCCC"})
	if err != nil || !maps.Equal(got, map[string]int64{"NTAAAAAAAAAAAA": 2, "NTBBBBBBBBBBBB": 1}) {
		t.Errorf("counts = %v, %v", got, err)
	}
	if got, err := h.svc.OpenCounts(t.Context(), nil); err != nil || len(got) != 0 {
		t.Errorf("none = %v, %v", got, err)
	}
	h.db.fail["CountOpenGroupsByIntegration"] = errBoom
	if _, err := h.svc.OpenCounts(t.Context(), []string{"NTAAAAAAAAAAAA"}); !errors.Is(err, errBoom) {
		t.Errorf("failure = %v", err)
	}
}

// TestHints: every change sends alert-group with the public_id; a new Alert Group and a Reopen also send
// alert-groups (C-09.FR-25, C-09.AC-13).
func TestHints(t *testing.T) {
	h := newHarness(t)
	a := h.alert(2, "warning", map[string]string{"alertname": "DiskFull", "cluster": "a"})
	b := h.alert(2, "warning", map[string]string{"alertname": "DiskFull", "cluster": "a", "pod": "b"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	want := []db.Hint{{OrgID: orgID, Type: live.HintAlertGroup, ID: g.PublicID},
		{OrgID: orgID, Type: live.HintAlertGroups}}
	if !slices.Equal(h.db.hints, want) {
		t.Errorf("creation hints %v", h.db.hints)
	}
	h.db.hints = nil
	h.changes(t, ingest.ChangeFired, b)
	if !slices.Equal(h.db.hints, want[:1]) {
		t.Errorf("join hints %v", h.db.hints)
	}
	h.db.hints = nil
	h.resolve(t, a, b)
	if !slices.Equal(h.db.hints, want[:1]) {
		t.Errorf("resolve hints %v", h.db.hints)
	}
	h.db.hints = nil
	h.refire(t, a)
	if !slices.Equal(h.db.hints, want) {
		t.Errorf("reopen hints %v", h.db.hints)
	}
	// A failing hint fails the change: the first, alert-group, or the second, alert-groups.
	for _, second := range []bool{false, true} {
		c := h.alert(2, "warning", map[string]string{"alertname": "DiskFull", "cluster": fmt.Sprint(second)})
		if second {
			h.db.before["Notify"] = func() { h.db.before["Notify"] = func() { h.db.fail["Notify"] = errBoom } }
		} else {
			h.db.fail["Notify"] = errBoom
		}
		if _, err := h.apply(ingest.ChangeFired, c); !errors.Is(err, errBoom) {
			t.Errorf("a failing hint (second %v) = %v", second, err)
		}
		delete(h.db.fail, "Notify")
	}
}

// TestUrgencyIsCritical is C-26.FR-8 and C-09.FR-1 for the reads: an Alert Group is Urgent exactly when its stored
// Severity level is critical, whatever the urgent column a 0.1 replica wrote holds; a Route's Minimum severity reaches
// the reads only through the level that the worker of open_group_updates writes, and the urgent filter follows.
func TestUrgencyIsCritical(t *testing.T) {
	h := newHarness(t)
	g := h.summary(1, 2, t0.Add(-time.Hour), time.Time{}, "A", nil)
	urgent, notUrgent := true, false
	h.db.routes[2].MinimumSeverity = "critical"
	g.Urgent = true
	if v, _ := h.svc.Get(t.Context(), g.PublicID); v.Urgent || v.Severity != "warning" {
		t.Fatalf("a warning alert group read %+v", v)
	}
	if got := numbers(h.list(t, ListRequest{Filter: Filter{Urgent: &notUrgent}})); !slices.Equal(got, []int64{1}) {
		t.Errorf("not urgent filter = %v", got)
	}
	g.SeverityLevel, g.Urgent = "critical", false
	if v, _ := h.svc.Get(t.Context(), g.PublicID); !v.Urgent || v.Status != StatusFiring {
		t.Errorf("a critical alert group read %+v", v)
	}
	if got := numbers(h.list(t, ListRequest{Filter: Filter{Urgent: &urgent}})); !slices.Equal(got, []int64{1}) {
		t.Errorf("urgent filter = %v", got)
	}
}

// recordingDB is a dbgen.DBTX that keeps the arguments of the last statement.
type recordingDB struct{ args []any }

func (r *recordingDB) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	r.args = args
	return pgconn.CommandTag{}, nil
}

func (r *recordingDB) Query(_ context.Context, _ string, args ...any) (pgx.Rows, error) {
	r.args = args
	return nil, errBoom
}

func (r *recordingDB) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	r.args = args
	return nil
}

// TestCustomPlans: the list's connection runs every statement as an unnamed statement, which PostgreSQL plans with
// the parameters, by passing pgx the mode before the arguments.
func TestCustomPlans(t *testing.T) {
	rec := &recordingDB{}
	c := customPlans{db: rec}
	for _, run := range []func(){
		func() { _, _ = c.Exec(t.Context(), "SELECT $1", 1) },
		func() { _, _ = c.Query(t.Context(), "SELECT $1", 1) },
		func() { _ = c.QueryRow(t.Context(), "SELECT $1", 1) },
	} {
		rec.args = nil
		run()
		if len(rec.args) != 2 || rec.args[0] != pgx.QueryExecModeDescribeExec || rec.args[1] != 1 {
			t.Errorf("args %v", rec.args)
		}
	}
}
