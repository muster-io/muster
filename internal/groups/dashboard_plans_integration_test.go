// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package groups_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/groups/dbgen"
	"github.com/muster-io/muster/internal/logging"
)

// dashboardRuns is how often each read of the dashboard is timed; its 95th percentile is held against the budget of
// C-40.FR-10 (P-96).
const dashboardRuns = 50

// dashboardRead is one read of the dashboard: its name, the budget of its period, how it runs through the service,
// and its statement with the parameters the service passes, which the plan is read of.
type dashboardRead struct {
	name    string
	budget  time.Duration
	run     func(ctx context.Context) error
	explain func(q *dbgen.Queries)
	// started says whether the read selects a period, whose plan must start from alert_groups_started_idx.
	started bool
}

// TestDashboardPlans is C-40.FR-10 and C-40.AC-9 on the data of P-96, which `go run ./test/load -scenario
// dashboard-data` writes into the database that MUSTER_TEST_DASHBOARD_DB names; without it the test is skipped. Each
// read of the dashboard — the statistics of the whole selection (group_by=all), the noisy alert titles, the people
// Paged and the two counts of open Alert Groups — runs dashboardRuns times for the last 7 days and for 90 days, without
// filters and with the Team payments, and its 95th percentile stays within 1 second for 7 days and 3 seconds for 90
// days; the counts, which take no period, within 1 second. The plan of each read of a period starts from
// alert_groups_started_idx, and no plan reads alert_groups sequentially. The plans, with their times and buffers, and a
// table of the times are logged for design/db/schema.md.
func TestDashboardPlans(t *testing.T) {
	url := os.Getenv("MUSTER_TEST_DASHBOARD_DB")
	if url == "" {
		t.Skip("MUSTER_TEST_DASHBOARD_DB names no database with the data of go run ./test/load -scenario dashboard-data")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var org, team, summaries, pages int64
	var teamPublic, version string
	var offset pgtype.Int8
	if err := pool.QueryRow(ctx, `SELECT o.id, t.id, t.public_id,
		(SELECT count(*) FROM alert_groups g WHERE g.org_id = o.id), (SELECT count(*) FROM pages p WHERE p.org_id = o.id),
		(SELECT dev_clock_offset_seconds FROM runtime_state), current_setting('server_version')
		FROM organizations o
		JOIN teams t ON t.org_id = o.id AND t.name LIKE 'payments-%'
		ORDER BY o.id, t.id DESC
		LIMIT 1`).Scan(&org, &team, &teamPublic, &summaries, &pages, &offset, &version); err != nil {
		t.Fatalf("the data of the dashboard-data scenario: %v", err)
	}
	now := time.Now().Add(time.Duration(offset.Int64) * time.Second).UTC()
	t.Logf("PostgreSQL %s: %d summary rows, %d Pages; now %s", version, summaries, pages, now.Format(time.RFC3339))
	log := logging.New(io.Discard, logging.LevelInfo)
	business := clock.NewManual(now)
	svc := groups.New(groups.Config{OrgID: org, Store: groups.NewStore(pool), Audit: audit.NewWriter(log, business),
		Business: business, Log: log})
	capture := &captured{}
	q := dbgen.New(capture)
	yes := true
	type row struct {
		read, period, filter string
		p50, p95, worst      time.Duration
		budget               time.Duration
	}
	var table []row
	for _, period := range []struct {
		name   string
		length time.Duration
		budget time.Duration
	}{{"7 days", 7 * 24 * time.Hour, time.Second}, {"90 days", 90 * 24 * time.Hour, 3 * time.Second}} {
		from, to := now.Add(-period.length), now
		for _, filter := range []string{"none", "team"} {
			f := groups.Filter{From: &from, To: &to}
			p := dbgen.RouteStatisticsParams{TimeZone: "UTC", OrgID: org, RangeFrom: from, RangeTo: to,
				RouteIds: []int64{}, IntegrationIds: []int64{}, Severities: []string{}, TeamIds: []int64{},
				Ids: []int64{}}
			counts := dbgen.CountGroupsParams{OrgID: org, RangeFrom: now.Add(-groups.ListRange), RangeTo: now,
				RouteIds: []int64{}, IntegrationIds: []int64{}, Severities: []string{}, TeamIds: []int64{}}
			if filter == "team" {
				f.Team = teamPublic
				p.TeamSet, p.TeamIds = true, []int64{team}
				counts.TeamSet, counts.TeamIds = true, []int64{team}
			}
			open := f
			open.From, open.To = nil, nil
			unclaimed := open
			unclaimed.Unclaimed = &yes
			actor := dbgen.ActorStatisticsParams{OrgID: p.OrgID, RangeFrom: p.RangeFrom, RangeTo: p.RangeTo,
				RouteIds: p.RouteIds, IntegrationIds: p.IntegrationIds, Severities: p.Severities, TeamSet: p.TeamSet,
				TeamIds: p.TeamIds, Ids: p.Ids}
			reads := []dashboardRead{
				{name: "group_by=all", budget: period.budget, started: true,
					run: func(ctx context.Context) error {
						_, err := svc.Statistics(ctx, groups.StatisticsRequest{GroupBy: groups.ByAll, Filter: f,
							TimeZone: "UTC"})
						return err
					},
					explain: func(q *dbgen.Queries) {
						_, _ = q.AllStatistics(ctx, dbgen.AllStatisticsParams{TimeZone: p.TimeZone, OrgID: p.OrgID,
							RangeFrom: p.RangeFrom, RangeTo: p.RangeTo, RouteIds: p.RouteIds,
							IntegrationIds: p.IntegrationIds, Severities: p.Severities, TeamSet: p.TeamSet,
							TeamIds: p.TeamIds, Ids: p.Ids})
					}},
				{name: "alert-title-statistics", budget: period.budget, started: true,
					run: func(ctx context.Context) error {
						_, err := svc.TitleStatistics(ctx, f, "")
						return err
					},
					explain: func(q *dbgen.Queries) {
						_, _ = q.TitleStatistics(ctx, dbgen.TitleStatisticsParams{OrgID: p.OrgID,
							RangeFrom: p.RangeFrom, RangeTo: p.RangeTo, RouteIds: p.RouteIds,
							IntegrationIds: p.IntegrationIds, Severities: p.Severities, TeamSet: p.TeamSet,
							TeamIds: p.TeamIds, Ids: p.Ids, Lim: groups.NoisyAlerts})
					}},
				{name: "page-statistics", budget: period.budget, started: true,
					run: func(ctx context.Context) error {
						_, err := svc.PageStatistics(ctx, f)
						return err
					},
					explain: func(q *dbgen.Queries) { _, _ = q.PageStatistics(ctx, dbgen.PageStatisticsParams(actor)) }},
				{name: "page-statistics: the first recorded Page", budget: period.budget,
					explain: func(q *dbgen.Queries) { _, _ = q.FirstRecordedPage(ctx, org) }},
			}
			if period.length == 7*24*time.Hour {
				// The counts take no period: measured once per filter, against the budget of the shortest.
				reads = append(reads,
					dashboardRead{name: "alert-group-counts", budget: time.Second,
						run: func(ctx context.Context) error {
							_, err := svc.Counts(ctx, open)
							return err
						},
						explain: func(q *dbgen.Queries) { _, _ = q.CountGroups(ctx, counts) }},
					dashboardRead{name: "alert-group-counts?unclaimed=true", budget: time.Second,
						run: func(ctx context.Context) error {
							_, err := svc.Counts(ctx, unclaimed)
							return err
						},
						explain: func(q *dbgen.Queries) {
							c := counts
							c.Unclaimed = pgtype.Bool{Bool: true, Valid: true}
							_, _ = q.CountGroups(ctx, c)
						}})
			}
			for _, r := range reads {
				r.explain(q)
				plan := explainAnalyze(t, pool, capture)
				access := alertGroupsAccess(plan)
				switch {
				case slices.Contains(access, "Seq Scan"):
					t.Errorf("%s, %s, filter %s: the plan reads alert_groups sequentially:\n%s", r.name, period.name,
						filter, plan)
				case r.started && (len(access) == 0 || slices.ContainsFunc(access, func(a string) bool {
					return a != "alert_groups_started_idx"
				})):
					t.Errorf("%s, %s, filter %s: the plan reads alert_groups otherwise than from the period (%v):\n%s",
						r.name, period.name, filter, access, plan)
				}
				t.Logf("%s, %s, filter %s:\n%s", r.name, period.name, filter, plan)
				if r.run == nil {
					continue
				}
				times := make([]time.Duration, 0, dashboardRuns)
				for range dashboardRuns {
					began := time.Now()
					if err := r.run(ctx); err != nil {
						t.Fatalf("%s, %s: %v", r.name, period.name, err)
					}
					times = append(times, time.Since(began))
				}
				slices.Sort(times)
				got := row{read: r.name, period: period.name, filter: filter, p50: times[len(times)/2],
					p95: times[(len(times)*95+99)/100-1], worst: times[len(times)-1], budget: r.budget}
				if strings.HasPrefix(r.name, "alert-group-counts") {
					got.period = "none (open)"
				}
				table = append(table, got)
				if got.p95 > r.budget {
					t.Errorf("%s, %s, filter %s: the 95th percentile %v is over %v", r.name, period.name, filter,
						got.p95, r.budget)
				}
			}
		}
	}
	slices.SortStableFunc(table, func(a, b row) int { return cmp.Compare(a.read, b.read) })
	var b strings.Builder
	b.WriteString("| Read | Period | Filter | Median | 95th percentile | Slowest | Budget |\n|---|---|---|---|---|---|---|\n")
	for _, r := range table {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s |\n", r.read, r.period, r.filter, ms(r.p50), ms(r.p95),
			ms(r.worst), r.budget)
	}
	t.Logf("the reads of the dashboard over %d runs each:\n%s", dashboardRuns, b.String())
}

// The nodes of a plan that read alert_groups: a Seq Scan, an Index Scan (backward too) or an Index Only Scan with its
// index, and a Bitmap Index Scan of one of its indexes, which a Bitmap Heap Scan on alert_groups reads through.
var (
	alertGroupsScan   = regexp.MustCompile(`(Seq Scan|Index Only Scan|Index Scan)(?: Backward)?(?: using (\S+))? on alert_groups(?:\s|$)`)
	alertGroupsBitmap = regexp.MustCompile(`Bitmap Index Scan on (alert_groups_\w+)`)
)

// alertGroupsAccess are the ways plan reads alert_groups: "Seq Scan" for a sequential scan, else the index of each
// scan.
func alertGroupsAccess(plan string) []string {
	var out []string
	for _, m := range alertGroupsScan.FindAllStringSubmatch(plan, -1) {
		out = append(out, cmp.Or(m[2], m[1]))
	}
	for _, m := range alertGroupsBitmap.FindAllStringSubmatch(plan, -1) {
		out = append(out, m[1])
	}
	return out
}

// ms is a duration in milliseconds with one decimal.
func ms(d time.Duration) string { return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000) }

// explainAnalyze runs the captured statement as the service runs it — an unnamed statement planned with its
// parameters — under EXPLAIN (ANALYZE, BUFFERS) and returns the plan with its times.
func explainAnalyze(t *testing.T, pool *pgxpool.Pool, c *captured) string {
	t.Helper()
	if c.sql == "" {
		t.Fatal("no statement captured")
	}
	args := append([]any{pgx.QueryExecModeDescribeExec}, c.args...)
	rows, err := pool.Query(t.Context(), "EXPLAIN (ANALYZE, BUFFERS) "+c.sql, args...)
	if err != nil {
		t.Fatalf("explain: %v", err)
	}
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("explain: %v", err)
	}
	c.sql = ""
	return strings.Join(lines, "\n")
}
