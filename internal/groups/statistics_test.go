// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package groups

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/matchers"
	"github.com/muster-io/muster/internal/organization"
)

func mustMatcher(t *testing.T, raw string) matchers.Matcher {
	t.Helper()
	m, err := matchers.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// october is a day of October 2026.
func october(d int) pgtype.Date {
	return pgtype.Date{Time: time.Date(2026, time.October, d, 0, 0, 0, 0, time.UTC), Valid: true}
}

// durationAgg collects the count, the critical ones and the durations of a set of Alert Groups, as the aggregations
// count them.
type durationAgg struct {
	n, critical    int64
	acks, resolves []float64
}

func (a *durationAgg) add(g *dbgen.LockGroupsRow) {
	a.n++
	if urgentOf(organization.SeverityLevel(g.SeverityLevel)) {
		a.critical++
	}
	if g.FirstAcknowledgedAt.Valid {
		a.acks = append(a.acks, g.FirstAcknowledgedAt.Time.Sub(g.CreatedAt).Seconds())
	}
	if g.ResolvedAt.Valid {
		a.resolves = append(a.resolves, g.ResolvedAt.Time.Sub(g.CreatedAt).Seconds())
	}
}

// stats are the count, median and 95th percentile of sorted durations, 0 for none.
func stats(ds []float64) (int64, float64, float64) {
	if len(ds) == 0 {
		return 0, 0, 0
	}
	slices.Sort(ds)
	return int64(len(ds)), percentileCont(ds, 0.5), percentileCont(ds, 0.95)
}

// inStatistics says whether the Alert Group g started in the period and passed the Matchers Go applies.
func inStatistics(g *dbgen.LockGroupsRow, from, to time.Time, idsSet bool, ids []int64) bool {
	return !g.CreatedAt.Before(from) && g.CreatedAt.Before(to) && (!idsSet || slices.Contains(ids, g.ID))
}

// AllStatistics aggregates the Alert Groups that started in the period, of the ids of the Matchers Go applies, as
// AllStatistics does without its other filters, which statsArgs records: in total, then per day or with Hourly per
// hour of start in the time zone, oldest first; critical is the rule of urgency.
func (f *fakeDB) AllStatistics(_ context.Context, arg dbgen.AllStatisticsParams) ([]dbgen.AllStatisticsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[fmt.Sprintf("AllStatistics %s hourly=%t", arg.TimeZone, arg.Hourly)]++
	f.statsArgs = dbgen.RouteStatisticsParams{TimeZone: arg.TimeZone, OrgID: arg.OrgID, RangeFrom: arg.RangeFrom,
		RangeTo: arg.RangeTo, RouteIds: arg.RouteIds, IntegrationIds: arg.IntegrationIds, Severities: arg.Severities,
		Urgent: arg.Urgent, Reopened: arg.Reopened, TeamSet: arg.TeamSet, TeamIds: arg.TeamIds, Contains: arg.Contains,
		FirstAcknowledgedBy: arg.FirstAcknowledgedBy, IdsSet: arg.IdsSet, Ids: arg.Ids}
	if err := f.call("AllStatistics"); err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation(arg.TimeZone)
	if err != nil {
		return nil, err
	}
	total, buckets := &durationAgg{}, map[time.Time]*durationAgg{}
	for _, g := range f.groups {
		if !inStatistics(g, arg.RangeFrom, arg.RangeTo, arg.IdsSet, arg.Ids) {
			continue
		}
		l := g.CreatedAt.In(zone)
		key := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
		if arg.Hourly {
			key = time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), 0, 0, 0, zone).UTC()
		}
		if buckets[key] == nil {
			buckets[key] = &durationAgg{}
		}
		total.add(g)
		buckets[key].add(g)
	}
	row := func(a *durationAgg) dbgen.AllStatisticsRow {
		r := dbgen.AllStatisticsRow{AlertGroupCount: a.n, CriticalCount: a.critical}
		r.AckCount, r.AckMedian, r.AckP95 = stats(a.acks)
		r.ResolveCount, r.ResolveMedian, r.ResolveP95 = stats(a.resolves)
		return r
	}
	t := row(total)
	t.Total = true
	out := []dbgen.AllStatisticsRow{t}
	for _, key := range slices.SortedFunc(maps.Keys(buckets), time.Time.Compare) {
		r := row(buckets[key])
		if arg.Hourly {
			r.Hour = pgtype.Timestamp{Time: key, Valid: true}
		} else {
			r.Day = pgtype.Date{Time: key, Valid: true}
		}
		out = append(out, r)
	}
	return out, nil
}

// TestStatistics assembles the aggregation of C-09.FR-15 (C-09.AC-17): one item per Route that is not deleted, with
// its totals and the days with Alert Groups, medians rounded to seconds and null without any duration; a deleted
// Route with Alert Groups in the period, the default period and time zone, and the narrowing by id.
func TestStatistics(t *testing.T) {
	h := newHarness(t)
	h.db.routes[4] = &fakeRoute{LockRoutesRow: dbgen.LockRoutesRow{ID: 4, PublicID: "RTOLDAAAAAAAAA"}, name: "old",
		deleted: true}
	h.db.routes[5] = &fakeRoute{LockRoutesRow: dbgen.LockRoutesRow{ID: 5, PublicID: "RTGONEAAAAAAAA"}, name: "gone",
		deleted: true}
	h.db.timeZone = "Europe/Berlin"
	h.db.stats = []dbgen.RouteStatisticsRow{
		{SubjectID: 2, Total: true, AlertGroupCount: 3, ResolveCount: 3, ResolveMedian: 1200, ResolveP95: 1740.4},
		{SubjectID: 2, Day: october(6), AlertGroupCount: 1, ResolveCount: 1, ResolveMedian: 600,
			ResolveP95: 600},
		{SubjectID: 2, Day: october(7), AlertGroupCount: 2, ResolveCount: 2, ResolveMedian: 1500,
			ResolveP95: 1770, AckCount: 1, AckMedian: 59.5, AckP95: 59.5},
		{SubjectID: 4, Total: true, AlertGroupCount: 1},
		{SubjectID: 4, Day: october(1), AlertGroupCount: 1},
		{SubjectID: 99, Total: true, AlertGroupCount: 1},
	}
	st, err := h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: ByRoute})
	if err != nil {
		t.Fatal(err)
	}
	if !st.From.Equal(t0.Add(-ListRange+time.Microsecond)) || !st.To.Equal(t0.Add(time.Microsecond)) ||
		st.GroupBy != ByRoute || h.db.calls["RouteStatistics Europe/Berlin"] != 1 {
		t.Errorf("period %v – %v, calls %v", st.From, st.To, h.db.calls)
	}
	var names []string
	for _, it := range st.Items {
		names = append(names, it.Subject.Name)
	}
	if len(names) != 4 || names[0] != "Default" || names[1] != "db" || names[2] != "net" || names[3] != "old" {
		t.Fatalf("items %v", names)
	}
	db := st.Items[1]
	if db.AlertGroupCount != 3 || *db.TimeToResolve.Median != 1200 || *db.TimeToResolve.P95 != 1740 ||
		db.TimeToAcknowledge.Count != 0 || db.TimeToAcknowledge.Median != nil || len(db.PerDay) != 2 ||
		!db.PerDay[1].Date.Equal(time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)) || db.PerDay[1].AlertGroupCount != 2 ||
		*db.PerDay[1].TimeToAcknowledge.Median != 60 || db.PerDay[1].TimeToResolve.Count != 2 {
		t.Errorf("db = %+v", db)
	}
	if net := st.Items[2]; net.AlertGroupCount != 0 || len(net.PerDay) != 0 || net.PerDay == nil {
		t.Errorf("a route without alert groups = %+v", net)
	}
	// Narrowed to one Route, in another zone and period; per Integration with the Integration of the rows.
	from, to := t0.Add(-30*24*time.Hour), t0
	st, err = h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: ByRoute,
		Filter: Filter{Routes: []string{"RTDBAAAAAAAAAA"}, From: &from, To: &to}, TimeZone: "UTC"})
	if err != nil || len(st.Items) != 1 || st.Items[0].AlertGroupCount != 3 || !st.From.Equal(from) {
		t.Errorf("narrowed = %+v, %v", st, err)
	}
	h.db.stats = []dbgen.RouteStatisticsRow{{SubjectID: 5, Total: true, AlertGroupCount: 5}}
	st, err = h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: ByIntegration,
		Filter: Filter{Integrations: []string{"NTAAAAAAAAAAAA"}}})
	if err != nil || len(st.Items) != 1 || st.Items[0].Subject.Name != "lab" || st.Items[0].AlertGroupCount != 5 {
		t.Errorf("per integration = %+v, %v", st, err)
	}
	if st, _ = h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: ByIntegration}); len(st.Items) != 1 {
		t.Errorf("every integration = %+v", st)
	}
	// Each day carries its critical ones.
	h.db.stats = []dbgen.RouteStatisticsRow{{SubjectID: 2, Total: true, AlertGroupCount: 3},
		{SubjectID: 2, Day: october(7), AlertGroupCount: 3, CriticalCount: 2}}
	st, err = h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: ByRoute, Filter: Filter{Routes: []string{
		"RTDBAAAAAAAAAA"}}})
	if err != nil || st.Items[0].PerDay[0].CriticalCount != 2 || st.Items[0].PerHour != nil {
		t.Errorf("critical per day = %+v, %v", st.Items, err)
	}
}

// TestStatisticsAll is C-40.FR-4, FR-5 and C-40.AC-1 on the dispatcher: two Alert Groups in the 7 days before, then
// five, two of them critical (C-26.FR-8) — one by its Alert, one by the Minimum severity critical of its Route —,
// acknowledged after 2, 4 and 6 minutes and resolved after 10, 20, 40 and 60 minutes. group_by=all is one item without
// a subject: 5 Alert Groups, medians of 240 and 1800 seconds, one day with 2 critical; the 7 days before count 2. A
// period of 24 hours or less goes per hour, in the time zone, a longer one per day.
func TestStatisticsAll(t *testing.T) {
	h := newHarness(t)
	h.people()
	h.db.routes[3].MinimumSeverity = "critical"
	ctx := t.Context()
	start := func(route int64, name, level string) (int64, *dbgen.LockGroupsRow) {
		t.Helper()
		a := h.alert(route, level, map[string]string{"alertname": name, "cluster": name})
		h.changes(t, ingest.ChangeFired, a)
		return a, h.groupOf(t, a)
	}
	start(2, "before-1", "critical")
	start(2, "before-2", "warning")
	h.clock.Advance(7 * 24 * time.Hour)
	began := h.clock.Now()
	a1, g1 := start(2, "one", "critical")
	a2, g2 := start(3, "two", "warning")
	a3, g3 := start(2, "three", "warning")
	a4, _ := start(2, "four", "info")
	start(2, "five", "warning")
	if g2.SeverityLevel != "critical" {
		t.Fatalf("the Minimum severity did not raise %q", g2.SeverityLevel)
	}
	for _, g := range []*dbgen.LockGroupsRow{g1, g2, g3} {
		h.clock.Advance(2 * time.Minute)
		if _, err := h.svc.Acknowledge(ctx, alice, g.PublicID); err != nil {
			t.Fatal(err)
		}
	}
	for i, a := range []int64{a1, a2, a3, a4} {
		h.clock.Set(began.Add([]time.Duration{10, 20, 40, 60}[i] * time.Minute))
		h.resolve(t, a)
	}
	from, to := began.Add(-7*24*time.Hour+time.Hour), began.Add(time.Hour)
	all := func(from, to time.Time, zone string) StatisticsItem {
		t.Helper()
		st, err := h.svc.Statistics(ctx, StatisticsRequest{GroupBy: ByAll, Filter: Filter{From: &from, To: &to},
			TimeZone: zone})
		if err != nil || st.GroupBy != ByAll || len(st.Items) != 1 || st.Items[0].Subject != nil {
			t.Fatalf("all = %+v, %v", st, err)
		}
		return st.Items[0]
	}
	it := all(from, to, "")
	if it.AlertGroupCount != 5 || *it.TimeToAcknowledge.Median != 240 || *it.TimeToAcknowledge.P95 != 348 ||
		it.TimeToAcknowledge.Count != 3 || *it.TimeToResolve.Median != 1800 || *it.TimeToResolve.P95 != 3420 ||
		it.TimeToResolve.Count != 4 || it.PerHour != nil || len(it.PerDay) != 1 {
		t.Fatalf("the 7 days = %+v", it)
	}
	if d := it.PerDay[0]; !d.Date.Equal(time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)) || d.AlertGroupCount != 5 ||
		d.CriticalCount != 2 || *d.TimeToResolve.Median != 1800 {
		t.Errorf("the day = %+v", d)
	}
	if prev := all(from.Add(-7*24*time.Hour), from, "UTC"); prev.AlertGroupCount != 2 || prev.PerDay[0].CriticalCount != 1 ||
		prev.TimeToAcknowledge.Median != nil {
		t.Errorf("the 7 days before = %+v", prev)
	}
	if h.db.calls["AllStatistics UTC hourly=false"] != 2 {
		t.Errorf("calls %v", h.db.calls)
	}
	// 24 hours exactly: per hour, in the time zone; a zone half an hour off UTC starts its hours on the half hour.
	for zone, hour := range map[string]time.Time{"UTC": began.Truncate(time.Hour),
		"Asia/Kolkata": began.Truncate(time.Hour).Add(-30 * time.Minute)} {
		it := all(to.Add(-24*time.Hour), to, zone)
		if it.AlertGroupCount != 5 || it.PerDay == nil || len(it.PerDay) != 0 || len(it.PerHour) != 1 ||
			!it.PerHour[0].Hour.Equal(hour) || it.PerHour[0].Hour.Location() != time.UTC ||
			it.PerHour[0].AlertGroupCount != 5 || it.PerHour[0].CriticalCount != 2 ||
			*it.PerHour[0].TimeToAcknowledge.Median != 240 {
			t.Errorf("%s per hour = %+v", zone, it)
		}
	}
	if h.db.calls["AllStatistics Asia/Kolkata hourly=true"] != 1 {
		t.Errorf("calls %v", h.db.calls)
	}
	// The calendar day Berlin's clock goes back lasts 25 hours and still goes per hour.
	berlin, _ := time.LoadLocation("Europe/Berlin")
	fall := time.Date(2026, 10, 25, 0, 0, 0, 0, berlin)
	if it := all(fall, fall.AddDate(0, 0, 1), "Europe/Berlin"); it.PerHour == nil ||
		h.db.calls["AllStatistics Europe/Berlin hourly=true"] != 1 {
		t.Errorf("the day the clock goes back = %+v, calls %v", it, h.db.calls)
	}
	// A microsecond more than a day goes per day; a period without Alert Groups has none and no times.
	if it := all(to.Add(-24*time.Hour-time.Microsecond), to, ""); it.PerHour != nil || len(it.PerDay) != 1 {
		t.Errorf("a day and a microsecond = %+v", it)
	}
	if it := all(to, to.Add(time.Hour), ""); it.AlertGroupCount != 0 || it.PerHour == nil || len(it.PerHour) != 0 ||
		it.TimeToResolve.Median != nil {
		t.Errorf("an empty hour = %+v", it)
	}
}

// TestStatisticsHourly is the period of a day or less of C-40.FR-5: at most one calendar day in the time zone, or at
// most 24 hours, goes per hour — the 25 hours of the day Berlin's clock goes back, the 23 of the day it goes forward,
// and a 24-hour window across that night — and anything longer per day.
func TestStatisticsHourly(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	day := func(m time.Month, d int) time.Time { return time.Date(2026, m, d, 0, 0, 0, 0, berlin) }
	for _, c := range []struct {
		name     string
		from, to time.Time
		loc      *time.Location
		want     bool
	}{
		{"an hour", t0, t0.Add(time.Hour), berlin, true},
		{"24 hours", t0, t0.Add(24 * time.Hour), time.UTC, true},
		{"24 hours and a microsecond", t0, t0.Add(24*time.Hour + time.Microsecond), time.UTC, false},
		{"24 hours and a microsecond in Berlin", t0, t0.Add(24*time.Hour + time.Microsecond), berlin, false},
		{"a calendar day in Berlin", day(10, 20), day(10, 21), berlin, true},
		{"25 hours on an ordinary day", day(10, 20), day(10, 20).Add(25 * time.Hour), berlin, false},
		{"the day the clock goes back, 25 hours", day(10, 25), day(10, 26), berlin, true},
		{"that day and a microsecond", day(10, 25), day(10, 26).Add(time.Microsecond), berlin, false},
		{"the day the clock goes forward, 23 hours", day(3, 29), day(3, 30), berlin, true},
		{"24 hours across the night it goes forward", day(3, 28).Add(12 * time.Hour),
			day(3, 28).Add(36 * time.Hour), berlin, true},
		{"7 days", t0, t0.Add(7 * 24 * time.Hour), berlin, false},
	} {
		if got := hourly(c.from, c.to, c.loc); got != c.want {
			t.Errorf("%s (%s): %v", c.name, c.to.Sub(c.from), got)
		}
	}
}

// TestStatisticsErrors: an unknown time zone, Route, Integration, Team or User is a FieldError, as is a period that
// does not start before it ends, me or mine from a Service account, and a Service account's id as who made the
// first acknowledgement; the failures of the queries.
func TestStatisticsErrors(t *testing.T) {
	h := newHarness(t)
	h.people()
	h.withTeams()
	ctx := t.Context()
	for _, c := range []struct {
		r       StatisticsRequest
		pointer string
		code    string
	}{
		{StatisticsRequest{GroupBy: ByRoute, TimeZone: "Mars/Olympus"}, "/query/time_zone", CodeInvalid},
		{StatisticsRequest{GroupBy: ByRoute, TimeZone: "Local"}, "/query/time_zone", CodeInvalid},
		{StatisticsRequest{GroupBy: ByRoute, Filter: Filter{Routes: []string{"RTZZZZZZZZZZZZ"}}}, "/query/route",
			CodeUnknownID},
		{StatisticsRequest{GroupBy: ByIntegration, Filter: Filter{Integrations: []string{"NTZZZZZZZZZZZZ"}}},
			"/query/integration", CodeUnknownID},
		{StatisticsRequest{GroupBy: ByTeam, Filter: Filter{Team: "TMZZZZZZZZZZZZ"}}, "/query/team", CodeUnknownID},
		{StatisticsRequest{GroupBy: ByRoute, Filter: Filter{To: &t0, From: &t0}}, "/query/from", CodeOutOfRange},
		{StatisticsRequest{GroupBy: ByRoute, Filter: Filter{FirstAcknowledgedBy: "SRZZZZZZZZZZZZ"}},
			"/query/first_acknowledged_by", CodeUnknownID},
		{StatisticsRequest{GroupBy: ByRoute, Filter: Filter{FirstAcknowledgedBy: "SAAAAAAAAAAA20"}},
			"/query/first_acknowledged_by", CodeUnknownID},
		{StatisticsRequest{GroupBy: ByRoute, Filter: Filter{FirstAcknowledgedBy: OwnerMe, Me: robot.Actor}},
			"/query/first_acknowledged_by", CodeUnsupported},
		{StatisticsRequest{GroupBy: ByTeam, Filter: Filter{Team: TeamMine, Me: robot.Actor}}, "/query/team",
			CodeUnsupported},
	} {
		_, err := h.svc.Statistics(ctx, c.r)
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Pointer != c.pointer || fe.Code != c.code {
			t.Errorf("%+v = %v", c.r, err)
		}
		if _, err := h.svc.ActorStatistics(ctx, c.r.Filter); c.pointer != "/query/time_zone" &&
			(!errors.As(err, &fe) || fe.Pointer != c.pointer || fe.Code != c.code) {
			t.Errorf("by people %+v = %v", c.r.Filter, err)
		}
	}
	// A zone that the database does not know, as its time zone data is older than Go's.
	for _, groupBy := range []string{ByRoute, ByIntegration, ByTeam, ByAll} {
		query := map[string]string{ByRoute: "RouteStatistics", ByIntegration: "IntegrationStatistics",
			ByTeam: "TeamStatistics", ByAll: "AllStatistics"}[groupBy]
		h.db.fail[query] = &pgconn.PgError{Code: "22023", Message: `time zone "America/Ciudad_Juarez" not recognized`}
		_, err := h.svc.Statistics(ctx, StatisticsRequest{GroupBy: groupBy, TimeZone: "America/Ciudad_Juarez"})
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Pointer != "/query/time_zone" {
			t.Errorf("%s with an unknown zone = %v", groupBy, err)
		}
		delete(h.db.fail, query)
	}
	matcher := []matchers.Matcher{mustMatcher(t, `pod=~"api-.*"`)}
	for _, c := range []struct {
		query   string
		groupBy string
		f       Filter
	}{{"GetListSettings", ByRoute, Filter{}}, {"RouteStatistics", ByRoute, Filter{}},
		{"ListStatisticsRoutes", ByRoute, Filter{}}, {"IntegrationStatistics", ByIntegration, Filter{}},
		{"ListStatisticsIntegrations", ByIntegration, Filter{}}, {"TeamStatistics", ByTeam, Filter{}},
		{"ListStatisticsTeams", ByTeam, Filter{}}, {"ListUsersByPublicID", ByRoute,
			Filter{FirstAcknowledgedBy: "SRAAAAAAAAAAA9"}},
		{"ListStatisticsGroupLabels", ByRoute, Filter{Matchers: matcher}}, {"AllStatistics", ByAll, Filter{}},
		{"GetListSettings", ByAll, Filter{}}, {"ListStatisticsGroupLabels", ByAll, Filter{Matchers: matcher}}} {
		h.db.fail[c.query] = errBoom
		if _, err := h.svc.Statistics(ctx, StatisticsRequest{GroupBy: c.groupBy, Filter: c.f}); !errors.Is(err,
			errBoom) {
			t.Errorf("%s: %v", c.query, err)
		}
		delete(h.db.fail, c.query)
	}
	// Common labels that are not JSON.
	h.db.groups[1] = &dbgen.LockGroupsRow{ID: 1, CreatedAt: t0, CommonLabels: []byte("{")}
	if _, err := h.svc.Statistics(ctx, StatisticsRequest{GroupBy: ByRoute, Filter: Filter{Matchers: matcher}}); err ==
		nil {
		t.Error("labels that are not JSON were matched")
	}
	delete(h.db.groups, 1)
	for _, query := range []string{"ActorStatistics", "ListUserRefs", "ListServiceAccountRefs",
		"ListStatisticsGroupLabels"} {
		h.db.fail[query] = errBoom
		h.db.actorStats = []dbgen.ActorStatisticsRow{{AcknowledgedByUserID: i8(owner), AcknowledgedFirstCount: 1},
			{ServiceAccountID: i8(robotID), ResolvedCount: 1}}
		if _, err := h.svc.ActorStatistics(ctx, Filter{Matchers: matcher}); !errors.Is(err, errBoom) {
			t.Errorf("by people, %s: %v", query, err)
		}
		delete(h.db.fail, query)
	}
	// A row that names a User the database does not have.
	h.db.actorStats = []dbgen.ActorStatisticsRow{{ResolvedByUserID: i8(404), ResolvedCount: 1}}
	if _, err := h.svc.ActorStatistics(ctx, Filter{}); !errors.Is(err, errUnknownActor) {
		t.Errorf("an unknown user = %v", err)
	}
}

// TestStatisticsFilters is C-09.FR-30 in the statistics: every filter reaches the aggregations, resolved as the list
// resolves it — the Routes and Integrations as filters for every group_by, the Severity levels, Urgent, Reopened, a
// Team or the caller's Teams, the = Matchers by containment and the User of the first acknowledgement, a User or me — and a Matcher
// that Go applies narrows them to the ids of the Alert Groups whose common labels match (C-09.AC-32).
func TestStatisticsFilters(t *testing.T) {
	h := newHarness(t)
	h.people()
	h.withTeams()
	h.db.teamsOf().users[owner] = []int64{payments, search}
	yes := true
	f := Filter{Routes: []string{"RTDBAAAAAAAAAA"}, Integrations: []string{"NTAAAAAAAAAAAA"},
		Severities: []organization.SeverityLevel{"critical"}, Urgent: &yes, Reopened: &yes, Team: TeamMine,
		Matchers:            []matchers.Matcher{{Name: "namespace", Op: matchers.Equal, Value: "payments"}},
		FirstAcknowledgedBy: OwnerMe, Me: alice.Actor}
	for _, groupBy := range []string{ByRoute, ByIntegration, ByTeam, ByAll} {
		if _, err := h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: groupBy, Filter: f}); err != nil {
			t.Fatal(err)
		}
		p := h.db.statsArgs
		if !slices.Equal(p.RouteIds, []int64{2}) || !slices.Equal(p.IntegrationIds, []int64{5}) ||
			!slices.Equal(p.Severities, []string{"critical"}) || !p.Urgent.Bool || !p.Reopened.Bool || !p.TeamSet ||
			!slices.Equal(p.TeamIds, []int64{payments, search}) || string(p.Contains) != `{"namespace":"payments"}` ||
			p.FirstAcknowledgedBy != i8(owner) || p.IdsSet {
			t.Errorf("%s: params %+v", groupBy, p)
		}
	}
	f.FirstAcknowledgedBy = "SRAAAAAAAAAAB0"
	if _, err := h.svc.ActorStatistics(t.Context(), f); err != nil || h.db.actorArgs.FirstAcknowledgedBy != i8(bobID) ||
		!h.db.actorArgs.TeamSet || h.db.actorArgs.IdsSet {
		t.Errorf("by people = %v, params %+v", err, h.db.actorArgs)
	}
	// A Matcher =~ is applied in Go: only the Alert Groups of the period whose common labels match are aggregated.
	for id, labels := range map[int64]string{1: `{"pod":"api-1"}`, 2: `{"pod":"web-1"}`, 3: `{"pod":"api-2"}`,
		4: `{"pod":"api-3"}`} {
		h.db.groups[id] = &dbgen.LockGroupsRow{ID: id, CreatedAt: t0.Add(-time.Hour), CommonLabels: []byte(labels)}
	}
	h.db.groups[4].CreatedAt = t0.Add(-30 * 24 * time.Hour)
	g := Filter{Matchers: []matchers.Matcher{mustMatcher(t, `pod=~"api-.*"`)}}
	for _, groupBy := range []string{ByRoute, ByAll} {
		if _, err := h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: groupBy, Filter: g}); err != nil ||
			!h.db.statsArgs.IdsSet || !slices.Equal(h.db.statsArgs.Ids, []int64{1, 3}) {
			t.Errorf("%s rowwise = %v, params %+v", groupBy, err, h.db.statsArgs)
		}
	}
	if st, err := h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: ByAll, Filter: g}); err != nil ||
		st.Items[0].AlertGroupCount != 2 {
		t.Errorf("all of the matched = %+v, %v", st, err)
	}
	if _, err := h.svc.ActorStatistics(t.Context(), g); err != nil || !h.db.actorArgs.IdsSet ||
		!slices.Equal(h.db.actorArgs.Ids, []int64{1, 3}) {
		t.Errorf("rowwise by people = %v, params %+v", err, h.db.actorArgs)
	}
	g.Matchers[0] = mustMatcher(t, `pod=~"none-.*"`)
	if _, err := h.svc.ActorStatistics(t.Context(), g); err != nil || !h.db.actorArgs.IdsSet ||
		h.db.actorArgs.Ids == nil || len(h.db.actorArgs.Ids) != 0 {
		t.Errorf("no match = %v, params %+v", err, h.db.actorArgs)
	}
}

// TestStatisticsByTeam is C-09.FR-29 (C-09.AC-31): one item per Team that is not deleted and per deleted Team with
// Alert Groups in the period, by name, with the values of the rows; a Team chosen by the filter is the only item, the
// caller's Teams for mine, and none when the caller is in no Team.
func TestStatisticsByTeam(t *testing.T) {
	h := newHarness(t)
	h.people()
	h.withTeams()
	ts := h.db.teamsOf()
	ts.refs[13] = dbgen.ListTeamRefsRow{ID: 13, PublicID: "TMGONEAAAAAAAA", Name: "Gone", Deleted: true}
	ts.refs[14] = dbgen.ListTeamRefsRow{ID: 14, PublicID: "TMOLDAAAAAAAAA", Name: "Old", Deleted: true}
	ts.users[owner] = []int64{search}
	h.db.stats = []dbgen.RouteStatisticsRow{
		{SubjectID: payments, Total: true, AlertGroupCount: 2, AckCount: 2, AckMedian: 120, AckP95: 177},
		{SubjectID: payments, Day: october(7), AlertGroupCount: 2, AckCount: 2, AckMedian: 120, AckP95: 177},
		{SubjectID: search, Total: true, AlertGroupCount: 1, AckCount: 1, AckMedian: 60, AckP95: 60},
		{SubjectID: search, Day: october(7), AlertGroupCount: 1, AckCount: 1, AckMedian: 60, AckP95: 60},
		{SubjectID: 13, Total: true, AlertGroupCount: 1},
	}
	st, err := h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: ByTeam})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range st.Items {
		got = append(got, fmt.Sprintf("%s:%d", it.Subject.Name, it.AlertGroupCount))
	}
	if st.GroupBy != ByTeam || !slices.Equal(got, []string{"Checkout:0", "Gone:1", "Payments:2", "Search:1"}) ||
		h.db.calls["TeamStatistics UTC"] != 1 {
		t.Fatalf("items %v", got)
	}
	if p := st.Items[2]; *p.TimeToAcknowledge.P95 != 177 || len(p.PerDay) != 1 || p.Subject.PublicID != "TMPAYMENTSAAAA" {
		t.Errorf("payments = %+v", p)
	}
	st, err = h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: ByTeam, Filter: Filter{Team: "TMPAYMENTSAAAA"}})
	if err != nil || len(st.Items) != 1 || st.Items[0].Subject.Name != "Payments" || !h.db.statsArgs.TeamSet {
		t.Errorf("one team = %+v, %v", st.Items, err)
	}
	st, err = h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: ByTeam, Filter: Filter{Team: TeamMine,
		Me: alice.Actor}})
	if err != nil || len(st.Items) != 1 || st.Items[0].Subject.Name != "Search" {
		t.Errorf("my teams = %+v, %v", st.Items, err)
	}
	calls := h.db.calls["TeamStatistics UTC"]
	st, err = h.svc.Statistics(t.Context(), StatisticsRequest{GroupBy: ByTeam, Filter: Filter{Team: TeamMine,
		Me: bob.Actor}})
	if err != nil || len(st.Items) != 0 || st.Items == nil || h.db.calls["TeamStatistics UTC"] != calls {
		t.Errorf("in no team = %+v, %v", st, err)
	}
}

// TestActorStatistics is C-09.FR-28 (C-09.AC-28, AC-30): Alice with three Alert Groups acknowledged first, Bob with one
// and two resolved, the Service account robot with one resolved, a deleted User who resolved one, and the row of the
// Alert Groups whose first acknowledgement names nobody, last: by acknowledged_first_count, most first, then by name.
// Times are rounded to seconds and null without an acknowledgement.
func TestActorStatistics(t *testing.T) {
	h := newHarness(t)
	h.people()
	h.db.users[12] = dbgen.ListUserRefsRow{ID: 12, PublicID: "SRAAAAAAAAAAB2", Name: "Deleted user 12",
		Login: "deleted-12", Status: "deleted"}
	h.db.accounts[21] = dbgen.ListServiceAccountRefsRow{ID: 21, PublicID: "SAAAAAAAAAAA21", Name: "robot",
		Status: "deleted"}
	h.db.users[13] = dbgen.ListUserRefsRow{ID: 13, PublicID: "SRAAAAAAAAAAB3", Name: "aaron", Login: "aaron",
		Status: "active"}
	h.db.users[14] = dbgen.ListUserRefsRow{ID: 14, PublicID: "SRAAAAAAAAAAB4", Name: "Robot", Login: "robot",
		Status: "active"}
	h.db.actorStats = []dbgen.ActorStatisticsRow{
		{ServiceAccountID: i8(robotID), ResolvedCount: 1},
		{AcknowledgedFirstCount: 2, AckMedian: 450.4, AckP95: 870.6},
		{AcknowledgedByUserID: i8(bobID), ResolvedByUserID: i8(bobID), AcknowledgedFirstCount: 1, ResolvedCount: 2,
			AckMedian: 600, AckP95: 600},
		{ResolvedByUserID: i8(12), ResolvedCount: 1},
		{AcknowledgedByUserID: i8(owner), AcknowledgedFirstCount: 3, AckMedian: 240, AckP95: 1644},
		{ServiceAccountID: i8(21), ResolvedCount: 3},
		{ResolvedByUserID: i8(13), ResolvedCount: 1},
		{ResolvedByUserID: i8(14), ResolvedCount: 1},
	}
	from := t0.Add(-24 * time.Hour)
	st, err := h.svc.ActorStatistics(t.Context(), Filter{From: &from})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range st.Items {
		name := "unknown"
		if it.Actor != nil {
			name = fmt.Sprintf("%s/%s/%v", it.Actor.Kind, it.Actor.Name, it.Actor.Deactivated)
		}
		m, p := "-", "-"
		if it.TimeToAcknowledge.Median != nil {
			m, p = fmt.Sprint(*it.TimeToAcknowledge.Median), fmt.Sprint(*it.TimeToAcknowledge.P95)
		}
		got = append(got, fmt.Sprintf("%s %d %d %d %s %s", name, it.AcknowledgedFirst, it.Resolved,
			it.TimeToAcknowledge.Count, m, p))
	}
	// Regardless of case aaron comes before Deleted user 12, and Robot before robot by the exact name.
	want := []string{"user/Alice/false 3 0 3 240 1644", "user/Bob/false 1 2 1 600 600",
		"user/aaron/false 0 1 0 - -", "user/Deleted user 12/true 0 1 0 - -", "user/Robot/false 0 1 0 - -",
		"service_account/robot/false 0 1 0 - -", "service_account/robot/true 0 3 0 - -", "unknown 2 0 2 450 871"}
	if !slices.Equal(got, want) || !st.From.Equal(from) || !st.To.Equal(t0.Add(time.Microsecond)) {
		t.Errorf("items\n%s\nwant\n%s\nperiod %v – %v", strings.Join(got, "\n"), strings.Join(want, "\n"), st.From,
			st.To)
	}
	if st.Items[6].Actor.PublicID != "SAAAAAAAAAAA21" {
		t.Errorf("same name, by public_id: %+v", st.Items[5:7])
	}
	h.db.actorStats = nil
	if st, err := h.svc.ActorStatistics(t.Context(), Filter{}); err != nil || st.Items == nil || len(st.Items) != 0 {
		t.Errorf("nobody = %+v, %v", st, err)
	}
}

// TestStatisticsFilterPredicates: the aggregations of the statistics and the read of their labels select the Alert
// Groups by one predicate, the same word for word in each query, from the period to the first acknowledgement; the
// aggregations also take the ids of the Matchers Go applies.
func TestStatisticsFilterPredicates(t *testing.T) {
	raw, err := os.ReadFile("query.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	const begin = "g.org_id = @org_id AND g.created_at >= @range_from"
	const end = "g.first_acknowledged_by_user_id = sqlc.narg('first_acknowledged_by')::bigint)"
	const ids = "(NOT @ids_set::boolean OR g.id = ANY(@ids::bigint[]))"
	var first string
	for _, name := range []string{"RouteStatistics", "IntegrationStatistics", "TeamStatistics", "AllStatistics",
		"TitleStatistics", "ActorStatistics", "PageStatistics", "ListStatisticsGroupLabels"} {
		at := strings.Index(sql, "-- name: "+name+" ")
		if at < 0 {
			t.Fatalf("no query %s", name)
		}
		body := sql[at+1:]
		if next := strings.Index(body, "-- name: "); next >= 0 {
			body = body[:next]
		}
		b, e := strings.Index(body, begin), strings.Index(body, end)
		if b < 0 || e < b {
			t.Fatalf("%s has no filter predicate", name)
		}
		block := strings.Join(strings.Fields(body[b:e+len(end)]), " ")
		if first == "" {
			first = block
		} else if block != first {
			t.Errorf("the filter predicate of %s differs from RouteStatistics:\n%s\n%s", name, block, first)
		}
		if strings.Contains(body, ids) == (name == "ListStatisticsGroupLabels") {
			t.Errorf("%s: the ids of the Matchers Go applies", name)
		}
	}
}

// TestActorStatisticsFirstAcknowledgement is C-09.AC-27 in the statistics by people: Alice acknowledges an Alert
// Group 5 minutes after it starts, Bob takes it over and unacknowledges it, Carol acknowledges it, the system resolves
// it and it reopens into acknowledged; By people credits Alice alone, with a time to acknowledge of 5 minutes, and has
// no row for Bob or Carol.
func TestActorStatisticsFirstAcknowledgement(t *testing.T) {
	h := newHarness(t)
	h.people()
	carol := Caller{Actor: carol.Actor, Transport: audit.TransportUI, Permissions: responder}
	a := h.alert(2, "warning", map[string]string{"alertname": "A", "cluster": "x"})
	h.changes(t, ingest.ChangeFired, a)
	g := h.groupOf(t, a)
	h.clock.Advance(5 * time.Minute)
	for _, step := range []func() (Result, error){
		func() (Result, error) { return h.svc.Acknowledge(t.Context(), alice, g.PublicID) },
		func() (Result, error) { return h.svc.Acknowledge(t.Context(), bob, g.PublicID) },
		func() (Result, error) { return h.svc.Unacknowledge(t.Context(), bob, g.PublicID) },
		func() (Result, error) { return h.svc.Acknowledge(t.Context(), carol, g.PublicID) },
	} {
		if _, err := step(); err != nil {
			t.Fatal(err)
		}
		h.clock.Advance(time.Minute)
	}
	h.resolve(t, a)
	h.clock.Advance(time.Minute)
	h.refire(t, a)
	if g.Status != "acknowledged" || g.OwnerUserID != i8(carolID) || g.ReopenCount != 1 {
		t.Fatalf("after the reopen: %s, owner %v, reopen count %d", g.Status, g.OwnerUserID, g.ReopenCount)
	}
	st, err := h.svc.ActorStatistics(t.Context(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Items) != 1 || st.Items[0].Actor == nil || st.Items[0].Actor.Name != "Alice" ||
		st.Items[0].AcknowledgedFirst != 1 || st.Items[0].Resolved != 0 || *st.Items[0].TimeToAcknowledge.Median != 300 {
		t.Errorf("by people = %+v", st.Items)
	}
}
