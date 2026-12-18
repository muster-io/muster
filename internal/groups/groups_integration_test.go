// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package groups_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/db/dbtest/migrated"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/ingest"
	ingestdb "github.com/muster-io/muster/internal/ingest/dbgen"
	"github.com/muster-io/muster/internal/integrations"
	integrationsdb "github.com/muster-io/muster/internal/integrations/dbgen"
	"github.com/muster-io/muster/internal/keyring"
	keyringdb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/leader"
	leaderdb "github.com/muster-io/muster/internal/leader/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
	routingdb "github.com/muster-io/muster/internal/routing/dbgen"
	"github.com/muster-io/muster/internal/teams"
	teamsdb "github.com/muster-io/muster/internal/teams/dbgen"
	"github.com/muster-io/muster/internal/timers"
	timersdb "github.com/muster-io/muster/internal/timers/dbgen"
	"github.com/muster-io/muster/internal/users"
)

func TestMain(m *testing.M) {
	os.Exit(dbtest.Main(context.Background(), m))
}

var t0 = time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)

type env struct {
	d      *db.DB
	clock  *clock.Manual
	real   *clock.Manual
	orgID  int64
	log    *bytes.Buffer
	routes *routing.Service
	router *routing.Router
	groups *groups.Service
	sink   ingest.Sink
	snaps  *ingest.Service
	ints   *integrations.Service
	intID  int64
}

var by = routing.Requester{Actor: audit.System, Transport: audit.TransportSystem}

// setupTemplate is a migrated database with the partitions that the tests of setup write in: those of the Audit log,
// the Timelines and the delivery events of October 2026, and those of the Stored snapshots and their bodies of each day
// from 1 to 11 October 2026.
var setupTemplate = migrated.With("groups", func(ctx context.Context, pool *pgxpool.Pool) error {
	stmts := []string{
		`CREATE TABLE audit_log_p202610 PARTITION OF audit_log
			FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`,
		`CREATE TABLE timeline_entries_p202610 PARTITION OF timeline_entries
			FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`,
		`CREATE TABLE delivery_events_p202610 PARTITION OF delivery_events
			FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`,
	}
	for day := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC); day.Before(time.Date(2026, 10, 12, 0, 0, 0, 0,
		time.UTC)); day = day.AddDate(0, 0, 1) {
		next, name := day.AddDate(0, 0, 1), day.Format("20060102")
		stmts = append(stmts,
			`CREATE TABLE stored_snapshots_p`+name+` PARTITION OF stored_snapshots FOR VALUES FROM ('`+
				day.Format(time.RFC3339)+`') TO ('`+next.Format(time.RFC3339)+`')`,
			`CREATE TABLE snapshot_bodies_p`+name+` PARTITION OF snapshot_bodies FOR VALUES FROM ('`+
				day.Format(time.DateOnly)+`') TO ('`+next.Format(time.DateOnly)+`')`)
	}
	for _, stmt := range stmts {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("%s: %w", stmt, err)
		}
	}
	return nil
})

func setup(t *testing.T, s dbtest.Server) *env {
	t.Helper()
	ctx := t.Context()
	conn := config.Database{URL: logging.Secret(s.NewDatabaseFrom(t, setupTemplate)), SSLMode: "disable"}
	d, err := db.Open(ctx, conn, conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	var log bytes.Buffer
	logger := logging.New(&log, logging.LevelInfo)
	if err := organization.Ensure(ctx, organization.NewStore(d.Pool), logger, t0); err != nil {
		t.Fatal(err)
	}
	// The Alerts of these tests carry the label team, by which their Routes take them; the Team label (C-25.FR-5)
	// moves off it, so that no unknown_team_value joins their Timelines. teams_integration_test.go covers it.
	if _, err := d.Pool.Exec(ctx, `UPDATE organizations SET team_label = 'muster_team'`); err != nil {
		t.Fatal(err)
	}
	org, err := organization.NewStore(d.Pool).GetOrganization(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := integrations.EnsureBuiltin(ctx, integrations.NewStore(d.Pool), org.ID, t0); err != nil {
		t.Fatal(err)
	}
	store := routing.NewStore(d.Pool)
	if err := routing.EnsureDefault(ctx, store, org.ID, t0); err != nil {
		t.Fatal(err)
	}
	c := clock.NewManual(t0)
	w := audit.NewWriter(logger, c)
	e := &env{d: d, clock: c, real: clock.NewManual(t0), orgID: org.ID, log: &log, router: routing.NewRouter(org.ID)}
	e.routes = routing.New(routing.Config{OrgID: org.ID, Store: store, Audit: w, Business: c, Real: clock.Real{},
		Router: e.router, Log: logger})
	e.groups = groups.New(groups.Config{OrgID: org.ID, Store: groups.NewStore(d.Pool), Audit: w, Business: c,
		Real: e.real, Log: logger, Restamp: func(ctx context.Context, tx groups.DBTX, ids []int64, routeID int64) error {
			return routing.RestampAlerts(ctx, tx, org.ID, ids, routeID)
		}})
	e.sink = ingest.Chain(e.router, e.groups)
	e.snaps = ingest.New(org.ID, ingest.NewStore(d.Pool), c)
	e.ints = integrations.New(integrations.Config{OrgID: org.ID, Store: integrations.NewStore(d.Pool), Audit: w,
		Business: c})
	in, err := e.ints.Create(ctx, integrations.Requester{Actor: audit.System, Transport: audit.TransportSystem},
		integrations.Input{Name: "lab", ConnectionMode: "webhook_only", DuplicateWindowSeconds: 45})
	if err != nil {
		t.Fatal(err)
	}
	e.intID = in.ID
	return e
}

// route creates a Route for team=value with the Group key and the Paging policy, and returns its public_id.
func (e *env) route(t *testing.T, name, team string, key ...string) routing.Route {
	t.Helper()
	p := routing.Profiles()[0].Policy
	r, err := e.routes.Create(t.Context(), by, routing.Input{Name: name, GroupKey: key, Policy: p,
		Matchers: []routing.Matcher{{Label: "team", Op: "=", Value: team}}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// alert is a webhook Alert with the labels, firing or resolved, starting at startsAt.
func alert(status, startsAt string, labels ...string) string {
	var pairs []string
	for i := 0; i+1 < len(labels); i += 2 {
		pairs = append(pairs, fmt.Sprintf("%q:%q", labels[i], labels[i+1]))
	}
	return `{"status":"` + status + `","labels":{` + strings.Join(pairs, ",") + `},"annotations":{},"startsAt":"` +
		startsAt + `"}`
}

// snapshot stores a Snapshot of the groupKey listing the Alerts and processes it through routing and grouping.
func (e *env) snapshot(t *testing.T, sink ingest.Sink, groupKey string, alerts ...string) error {
	t.Helper()
	return e.snapshotOf(t, sink, e.intID, groupKey, alerts...)
}

// snapshotOf is snapshot for the Integration integrationID.
func (e *env) snapshotOf(t *testing.T, sink ingest.Sink, integrationID int64, groupKey string,
	alerts ...string) error {
	t.Helper()
	body := `{"groupKey":"` + groupKey + `","status":"firing","alerts":[` + strings.Join(alerts, ",") + `]}`
	if _, err := e.snaps.Store(t.Context(), ingest.Received{IntegrationID: integrationID,
		Body: []byte(body)}); err != nil {
		t.Fatal(err)
	}
	p := ingest.NewProcessor(ingest.ProcessorConfig{OrgID: e.orgID, Store: ingest.NewProcessStore(e.d.Pool),
		Business: e.clock, Log: logging.New(&bytes.Buffer{}, logging.LevelInfo), Sink: sink,
		Lease: db.Lease{Owner: "r1", Duration: ingest.Lease, Clocks: clock.Clocks{Business: e.clock,
			Real: clock.Real{}}}})
	_, err := p.Drain(t.Context())
	return err
}

func (e *env) process(t *testing.T, groupKey string, alerts ...string) {
	t.Helper()
	if err := e.snapshot(t, e.sink, groupKey, alerts...); err != nil {
		t.Fatal(err)
	}
}

// groupOf is the public_id of the Alert Group of the Alert with the label pod=value, as the Alerts view names it.
func (e *env) groupOf(t *testing.T, pod string) string {
	t.Helper()
	var id string
	if err := e.d.Pool.QueryRow(t.Context(), `SELECT g.public_id FROM alert_group_alerts m
		JOIN alerts a ON a.id = m.alert_id JOIN alert_groups g ON g.id = m.alert_group_id
		WHERE a.labels->>'pod' = $1 ORDER BY m.id DESC LIMIT 1`, pod).Scan(&id); err != nil {
		t.Fatalf("the alert group of %s: %v", pod, err)
	}
	return id
}

func (e *env) count(t *testing.T, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := e.d.Pool.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// events are the lifecycle or system events of an Alert Group, oldest first.
func (e *env) events(t *testing.T, id string) []string {
	t.Helper()
	page, err := e.groups.Timeline(t.Context(), id, groups.TimelineFilter{Ascending: true, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range page.Entries {
		if x.Event != "" {
			out = append(out, x.Event)
		} else {
			out = append(out, x.System)
		}
	}
	return out
}

const gk = `{}:{alertname=\"DiskFull\"}`

// TestIntegrationOpenGroupUpdates is C-26.FR-8, FR-9 and C-26.AC-11 on PostgreSQL: a Route with the Minimum severity
// warning makes an info Alert's Alert Group warning while the Alert stays info; raising the Minimum severity to
// critical in updateRoute writes one open_group_updates row in the update's transaction, which a worker claims and
// runs in batches by id, recording the Quiet urgency_raised with the reason of the Minimum severity on each open Alert
// Group of the Route and deleting the row; another worker then finds nothing, a second run changes nothing, and a
// lowered Minimum severity lowers the levels without a Timeline entry. routes.urgent follows the Minimum severity.
func TestIntegrationOpenGroupUpdates(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		r := e.route(t, "db", "db", "alertname", "pod")
		in := routing.Input{Name: "db", GroupKey: r.GroupKey, Policy: r.Policy, Matchers: r.Matchers,
			MinimumSeverity: new(routing.MinimumWarning)}
		if _, err := e.routes.Update(ctx, by, r.PublicID, nil, in); err != nil {
			t.Fatal(err)
		}
		const s1 = "2026-10-07T11:00:00Z"
		e.process(t, gk, alert("firing", s1, "alertname", "Slow", "team", "db", "pod", "p1", "severity", "info"),
			alert("firing", s1, "alertname", "Slow", "team", "db", "pod", "p2", "severity", "warning"),
			alert("firing", s1, "alertname", "Slow", "team", "db", "pod", "p3", "severity", "warning"))
		ids := []string{e.groupOf(t, "p1"), e.groupOf(t, "p2"), e.groupOf(t, "p3")}
		levels := func(t *testing.T, want string, urgent bool) {
			t.Helper()
			for _, id := range ids {
				if v, err := e.groups.Get(ctx, id); err != nil || string(v.Severity) != want || v.Urgent != urgent {
					t.Errorf("%s: %+v, %v", id, v, err)
				}
			}
		}
		levels(t, "warning", false)
		if n := e.count(t, `SELECT count(*) FROM alerts WHERE labels->>'pod' = 'p1' AND severity_level = 'info'`); n != 1 {
			t.Error("the alert of p1 is not info")
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 0 {
			t.Errorf("a route without open alert groups wrote %d rows", n)
		}

		e.clock.Advance(time.Minute)
		in.MinimumSeverity = new(routing.MinimumCritical)
		if _, err := e.routes.Update(ctx, by, r.PublicID, nil, in); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'route_minimum_severity'
			AND route_id = $1 AND requested_at = $2 AND after_alert_group_id = 0 AND leased_by IS NULL`, r.ID,
			e.clock.Now()); n != 1 {
			t.Fatalf("%d rows of the raise", n)
		}
		if n := e.count(t, `SELECT count(*) FROM routes WHERE id = $1 AND urgent AND minimum_severity = 'critical'`,
			r.ID); n != 1 {
			t.Error("routes.urgent does not follow the minimum severity")
		}
		var log bytes.Buffer
		worker := func(owner string) *groups.UpdateWorker {
			return &groups.UpdateWorker{Service: e.groups, Batch: 2, Log: logging.New(&log, logging.LevelInfo),
				Lease: db.Lease{Owner: owner, Duration: groups.UpdateLease, Clocks: clock.Clocks{Business: e.clock,
					Real: clock.Real{}}}}
		}
		if next, err := worker("r1").Round(ctx); err != nil || next != groups.UpdateMaxWait {
			t.Fatalf("round = %v, %v", next, err)
		}
		levels(t, "critical", true)
		for _, id := range ids {
			if got := e.events(t, id); got[len(got)-1] != "urgency_raised" {
				t.Errorf("%s: %v", id, got)
			}
		}
		page, _ := e.groups.Timeline(ctx, ids[0], groups.TimelineFilter{Limit: 1})
		if x := page.Entries[0]; x.Loudness != groups.Quiet || x.ReasonCode != groups.ReasonCodeMinimumSeverity ||
			*x.Reason != groups.ReasonMinimumSeverity || x.Actor.Transport != "system" {
			t.Errorf("urgency_raised %+v", x)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 0 ||
			!strings.Contains(log.String(), `"event":"open_group_update_done","kind":"route_minimum_severity","route":"`+
				r.PublicID+`","alert_groups":3`) {
			t.Errorf("%d rows left, log %s", n, log.String())
		}
		entries := e.count(t, `SELECT count(*) FROM timeline_entries`)
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO open_group_updates (org_id, kind, route_id, requested_at)
			VALUES ($1, 'route_minimum_severity', $2, $3)`, e.orgID, r.ID, e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := worker("r2").Round(ctx); err != nil || e.count(t, `SELECT count(*) FROM timeline_entries`) !=
			entries {
			t.Errorf("a second run = %v", err)
		}

		in.MinimumSeverity = new(routing.MinimumNone)
		if _, err := e.routes.Update(ctx, by, r.PublicID, nil, in); err != nil {
			t.Fatal(err)
		}
		if _, err := worker("r1").Round(ctx); err != nil {
			t.Fatal(err)
		}
		if v, _ := e.groups.Get(ctx, ids[0]); v.Severity != "info" || v.Urgent ||
			e.count(t, `SELECT count(*) FROM timeline_entries`) != entries {
			t.Errorf("lowered: %+v", v)
		}

		// A row of a kind a later version adds, as its migration would widen the CHECK, waits: no replica of this
		// version claims it or waits for it. Every version of the kind CHECK goes, whichever is current.
		if _, err := e.d.Pool.Exec(ctx, `DO $$
			DECLARE c text;
			BEGIN
				FOR c IN SELECT conname FROM pg_constraint
					WHERE conrelid = 'open_group_updates'::regclass AND conname LIKE 'open_group_updates_kind%check'
				LOOP
					EXECUTE format('ALTER TABLE open_group_updates DROP CONSTRAINT %I', c);
				END LOOP;
			END $$`); err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO open_group_updates (org_id, kind, requested_at)
			VALUES ($1, 'button_set', $2)`, e.orgID, e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		if next, err := worker("r1").Round(ctx); err != nil || next != groups.UpdateMaxWait ||
			e.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'button_set' AND leased_by IS NULL`) != 1 {
			t.Errorf("a later kind = %v, %v", next, err)
		}
	})
}

// TestIntegrationLifecycle is the lifecycle on PostgreSQL through Snapshot processing: grouping by Route and Group
// key (C-09.AC-6), a Replacement (C-09.AC-4), a Continuation (C-09.AC-10), a rise to Urgent (C-09.AC-12), a
// resolution by the system and a Reopen by another fingerprint (C-09.AC-1, AC-22), a new #N after the window
// (C-09.AC-2), the title switch (C-09.AC-20) and the reads.
func TestIntegrationLifecycle(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname", "cluster")
		e.route(t, "net", "net", "cluster")
		const s1, s2 = "2026-10-07T11:00:00Z", "2026-10-07T11:30:00Z"
		i1 := alert("firing", s1, "alertname", "DiskFull", "team", "db", "cluster", "a", "pod", "i1", "severity",
			"warning")
		i2 := alert("firing", s1, "alertname", "DiskFull", "team", "db", "cluster", "a", "pod", "i2", "severity",
			"warning")
		j1 := alert("firing", s1, "alertname", "DiskFull", "team", "db", "cluster", "b", "pod", "j1", "severity",
			"warning")
		e.process(t, gk, i1, i2, j1)
		g1, g2 := e.groupOf(t, "i1"), e.groupOf(t, "j1")
		if e.groupOf(t, "i2") != g1 || g1 == g2 {
			t.Fatalf("groups %s %s %s", g1, e.groupOf(t, "i2"), g2)
		}
		v, err := e.groups.Get(ctx, g1)
		if err != nil || v.Number != 1 || v.Title != "DiskFull" || v.Status != groups.StatusFiring ||
			v.Route.Name != "db" || v.FiringCount != 2 || len(v.Integrations) != 1 || v.Integrations[0].Name != "lab" ||
			v.GroupLabels["cluster"] != "a" {
			t.Fatalf("g1 = %+v, %v", v, err)
		}
		// A Replacement while i2 is still firing (missed, not Gone yet), then a Continuation and a rise.
		e.clock.Advance(time.Minute)
		i2b := alert("firing", s1, "alertname", "DiskFull", "team", "db", "cluster", "a", "pod", "i2b", "severity",
			"warning")
		e.process(t, gk, i1, i2b, j1)
		e.clock.Advance(time.Minute)
		i1c := alert("firing", s2, "alertname", "DiskFull", "team", "db", "cluster", "a", "pod", "i1", "severity",
			"warning")
		e.process(t, gk, i1c, i2b, j1)
		e.clock.Advance(time.Minute)
		i3 := alert("firing", s2, "alertname", "DiskFull", "team", "db", "cluster", "a", "pod", "i3", "severity",
			"critical")
		e.process(t, gk, i1c, i2b, j1, i3)
		if got := e.events(t, g1); !slices.Equal(got, []string{"created", "alert_replaced", "alert_continued",
			"alerts_added", "urgency_raised"}) {
			t.Errorf("g1 events %v", got)
		}
		if v, _ := e.groups.Get(ctx, g1); v.Severity != "critical" || !v.Urgent || v.Status != groups.StatusFiring ||
			len(v.Notices) != 1 || *v.Notices[0].Label != "pod" {
			t.Errorf("g1 after the rise %+v", v)
		}
		// Resolve j1, then fire it again within the window, then another fingerprint.
		e.clock.Advance(time.Minute)
		e.process(t, gk, i1c, i2b, i3, alert("resolved", s1, "alertname", "DiskFull", "team", "db", "cluster", "b",
			"pod", "j1", "severity", "warning"))
		if v, _ := e.groups.Get(ctx, g2); v.Status != groups.StatusResolved || v.Resolution == nil ||
			*v.Resolution.ReasonCode != "resolved" {
			t.Fatalf("g2 = %+v", v)
		}
		e.clock.Advance(8 * time.Minute)
		e.process(t, gk, i1c, i2b, i3, alert("firing", s2, "alertname", "DiskFull", "team", "db", "cluster", "b",
			"pod", "j1", "severity", "warning"))
		if v, _ := e.groups.Get(ctx, g2); v.Status != groups.StatusFiring || v.ReopenCount != 1 || v.Number != 2 {
			t.Errorf("reopened g2 = %+v", v)
		}
		e.process(t, gk, i1c, i2b, i3, alert("resolved", s2, "alertname", "DiskFull", "team", "db", "cluster", "b",
			"pod", "j1", "severity", "warning"))
		e.clock.Advance(time.Minute)
		e.process(t, gk, i1c, i2b, i3, alert("firing", s2, "alertname", "DiskFull", "team", "db", "cluster", "b",
			"pod", "j2", "severity", "warning"))
		if e.groupOf(t, "j2") != g2 {
			t.Error("another fingerprint did not reopen g2")
		}
		e.process(t, gk, i1c, i2b, i3, alert("resolved", s2, "alertname", "DiskFull", "team", "db", "cluster", "b",
			"pod", "j2", "severity", "warning"))
		e.clock.Advance(16 * time.Minute)
		e.process(t, gk, i1c, i2b, i3, alert("firing", s2, "alertname", "DiskFull", "team", "db", "cluster", "b",
			"pod", "j3", "severity", "warning"))
		if g3 := e.groupOf(t, "j3"); g3 == g2 {
			t.Error("reopened after the window")
		}
		// The title switches once in a Route whose key lacks alertname.
		e.process(t, `{}:{alertname=\"LinkDown\"}`, alert("firing", s1, "alertname", "LinkDown", "team", "net",
			"cluster", "x", "pod", "l1"))
		e.process(t, `{}:{alertname=\"HighLatency\"}`, alert("firing", s1, "alertname", "HighLatency", "team", "net",
			"cluster", "x", "pod", "h1"))
		if v, _ := e.groups.Get(ctx, e.groupOf(t, "l1")); v.Title != "cluster=x" {
			t.Errorf("title %q", v.Title)
		}
		// The reads: the Alerts of g1, firing first, with their groupKeys, and the Alerts view.
		page, err := e.groups.Alerts(ctx, g1, groups.AlertFilter{Limit: 10})
		if err != nil || len(page.Alerts) != 4 || !page.Alerts[0].Firing || len(page.Alerts[0].GroupKeys) != 1 {
			t.Errorf("alerts %+v, %v", page, err)
		}
		view := ingest.NewAlertsView(e.orgID, ingest.NewProcessStore(e.d.Pool), e.clock)
		alerts, err := view.List(ctx, ingest.AlertFilter{Integration: e.integrationPublicID(t), Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range alerts.Alerts {
			if a.AlertGroup == nil || a.AlertGroup.PublicID == "" {
				t.Errorf("alert %s has no alert group", a.Fingerprint)
			}
		}
		if e.count(t, `SELECT max(number) - count(*) FROM alert_groups`) != 0 {
			t.Error("gaps in #N")
		}
	})
}

func (e *env) integrationPublicID(t *testing.T) string {
	t.Helper()
	var id string
	if err := e.d.Pool.QueryRow(t.Context(), `SELECT public_id FROM integrations WHERE id = $1`, e.intID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// failingSink fails every Snapshot after grouping, so that its transaction rolls back.
type failingSink struct{}

func (failingSink) AlertChanges(context.Context, ingestdb.DBTX, []ingest.AlertChange) (ingest.Routed, error) {
	return ingest.Routed{}, errors.New("after grouping")
}

// TestIntegrationNumbers is C-09.FR-2: #N comes from the counter in the creating transaction, without gaps when that
// transaction rolls back; two Snapshots of different Integrations racing for one key start one Alert Group.
func TestIntegrationNumbers(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		e.route(t, "db", "db", "alertname")
		const s1 = "2026-10-07T11:00:00Z"
		err := e.snapshot(t, ingest.Chain(e.router, e.groups, failingSink{}), gk,
			alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "a"))
		if err == nil && e.count(t, `SELECT count(*) FROM stored_snapshots WHERE state = 'failed'`) != 1 {
			t.Fatalf("the snapshot did not fail: %v", err)
		}
		if n := e.count(t, `SELECT coalesce(max(last_number), 0) FROM alert_group_counters`); n != 0 {
			t.Errorf("a rolled-back creation took #%d", n)
		}
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "b"))
		if v, _ := e.groups.Get(t.Context(), e.groupOf(t, "b")); v.Number != 1 {
			t.Errorf("first number %d", v.Number)
		}
		// Two Integrations fire the same key at once on two connections: one Alert Group with both Integrations.
		other, err := e.ints.Create(t.Context(), integrations.Requester{Actor: audit.System,
			Transport: audit.TransportSystem}, integrations.Input{Name: "lab2", ConnectionMode: "webhook_only",
			DuplicateWindowSeconds: 45})
		if err != nil {
			t.Fatal(err)
		}
		body := `{"groupKey":"{}:{alertname=\"Race\"}","status":"firing","alerts":[` + alert("firing", s1,
			"alertname", "Race", "team", "db", "pod", "r") + `]}`
		for _, id := range []int64{e.intID, other.ID} {
			if _, err := e.snaps.Store(t.Context(), ingest.Received{IntegrationID: id, Body: []byte(body)}); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		for _, owner := range []string{"r1", "r2"} {
			p := ingest.NewProcessor(ingest.ProcessorConfig{OrgID: e.orgID, Store: ingest.NewProcessStore(e.d.Pool),
				Business: e.clock, Log: logging.New(&bytes.Buffer{}, logging.LevelInfo), Sink: e.sink,
				Lease: db.Lease{Owner: owner, Duration: ingest.Lease, Clocks: clock.Clocks{Business: e.clock,
					Real: clock.Real{}}}})
			wg.Go(func() { _, _ = p.Drain(t.Context()) })
		}
		wg.Wait()
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE title = 'Race'`); n != 1 {
			t.Errorf("%d alert groups for one key", n)
		}
		if n := e.count(t, `SELECT cardinality(integration_ids) FROM alert_groups WHERE title = 'Race'`); n != 2 {
			t.Errorf("%d integrations", n)
		}
		if e.count(t, `SELECT count(*) FROM stored_snapshots WHERE state = 'pending'`) != 0 {
			t.Error("a racing snapshot is pending")
		}
	})
}

// lockedWriter is a log destination that concurrent lanes share.
type lockedWriter struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

// TestIntegrationParallelGroups is C-06.FR-1 and C-09.FR-3 with two replicas and their lanes: the Snapshots of eight
// Alertmanager groups whose Alerts all join one Alert Group, processed at the same time, first creating it and then
// joining it, give one Alert Group with one number, every Alert a member once, one created entry, and no failed or
// pending Snapshot under the race detector.
func TestIntegrationParallelGroups(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		e.route(t, "db", "db", "alertname")
		const s1 = "2026-10-07T11:00:00Z"
		var log lockedWriter
		drain := func() {
			var wg sync.WaitGroup
			for _, owner := range []string{"r1", "r2"} {
				p := ingest.NewProcessor(ingest.ProcessorConfig{OrgID: e.orgID,
					Store: ingest.NewProcessStore(e.d.Pool), Business: e.clock,
					Log: logging.New(&log, logging.LevelInfo), Sink: e.sink, Lease: db.Lease{Owner: owner,
						Duration: ingest.Lease, Clocks: clock.Clocks{Business: e.clock, Real: clock.Real{}}}})
				wg.Go(func() {
					for e.count(t, `SELECT count(*) FROM stored_snapshots WHERE state = 'pending'`) > 0 {
						if _, err := p.Drain(t.Context()); err != nil {
							t.Errorf("%s: %v", owner, err)
							return
						}
					}
				})
			}
			wg.Wait()
		}
		store := func(group, pods int) {
			var alerts []string
			for n := range pods {
				alerts = append(alerts, alert("firing", s1, "alertname", "Fan", "team", "db", "pod",
					fmt.Sprintf("p%d-%d", group, n)))
			}
			body := `{"groupKey":"{}:{pod_group=\"` + fmt.Sprint(group) + `\"}","status":"firing","alerts":[` +
				strings.Join(alerts, ",") + `]}`
			if _, err := e.snaps.Store(t.Context(), ingest.Received{IntegrationID: e.intID,
				Body: []byte(body)}); err != nil {
				t.Fatal(err)
			}
		}
		for pods := 1; pods <= 3; pods++ {
			for group := range 8 {
				store(group, pods)
			}
		}
		drain()
		for group := range 8 {
			store(group, 4)
		}
		drain()
		if n := e.count(t, `SELECT count(*) FROM alert_groups`); n != 1 {
			t.Errorf("%d alert groups", n)
		}
		if n := e.count(t, `SELECT last_number FROM alert_group_counters`); n != 1 {
			t.Errorf("last number %d", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_group_alerts`); n != 32 {
			t.Errorf("%d memberships", n)
		}
		if n := e.count(t, `SELECT count(DISTINCT alert_id) FROM alert_group_alerts`); n != 32 {
			t.Errorf("%d alerts", n)
		}
		if n := e.count(t, `SELECT firing_alert_count FROM alert_groups`); n != 32 {
			t.Errorf("firing %d", n)
		}
		if n := e.count(t, `SELECT count(*) FROM stored_snapshots WHERE state <> 'processed'`); n != 0 {
			t.Errorf("%d snapshots not processed", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE event = 'created'`); n != 1 {
			t.Errorf("%d created entries", n)
		}
		lanes := map[string]bool{}
		for line := range strings.SplitSeq(log.b.String(), "\n") {
			if _, rest, ok := strings.Cut(line, `"event":"snapshot_processed"`); ok {
				_, lane, _ := strings.Cut(rest, `"lane":`)
				lanes[lane] = true
			}
		}
		if len(lanes) < 2 {
			t.Errorf("lanes %v", lanes)
		}
	})
}

// TestIntegrationRouteDeletionRace is C-09.FR-19 and C-08.FR-9 with two connections: a Snapshot that groups on a
// Route holds it FOR SHARE, so a deletion waits and then answers that the Route has an open Alert Group; a deletion
// that commits first sends the Snapshot's Alert to the Default route. No open Alert Group is left on a deleted Route.
func TestIntegrationRouteDeletionRace(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		r := e.route(t, "db", "db", "alertname")
		insert := func(pod string) int64 {
			var id int64
			if err := e.d.Pool.QueryRow(ctx, `INSERT INTO alerts (org_id, integration_id, fingerprint, labels,
				annotations, status, starts_at, fired_at, first_seen_at, last_seen_at, updated_at)
				VALUES ($1, $2, $3, $4, '{}', 'firing', $5, $5, $5, $5, $5) RETURNING id`, e.orgID, e.intID, pod,
				`{"alertname":"A","team":"db","pod":"`+pod+`"}`, t0).Scan(&id); err != nil {
				t.Fatal(err)
			}
			return id
		}
		// The Snapshot locks the Route first: the deletion waits, then refuses.
		tx, err := e.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.sink.AlertChanges(ctx, tx, []ingest.AlertChange{{Kind: ingest.ChangeFired,
			AlertID: insert("a")}}); err != nil {
			t.Fatal(err)
		}
		deleted := make(chan error, 1)
		go func() { deleted <- e.routes.Delete(ctx, by, r.PublicID, nil) }()
		select {
		case err := <-deleted:
			t.Fatalf("the deletion did not wait: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		var open *routing.OpenAlertGroupsError
		if err := <-deleted; !errors.As(err, &open) || open.Count != 1 {
			t.Fatalf("deletion = %v", err)
		}
		if _, err := e.groups.MoveOpenAlertGroups(ctx, groups.Requester{Actor: audit.System,
			Transport: audit.TransportSystem}, r.PublicID); err != nil {
			t.Fatal(err)
		}
		// The deletion locks the Route first: the Snapshot waits, then groups on the Default route.
		del, err := e.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := del.Exec(ctx, `SELECT id FROM routes WHERE id = $1 FOR NO KEY UPDATE`, r.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := del.Exec(ctx, `UPDATE routes SET deleted_at = $2 WHERE id = $1`, r.ID, t0); err != nil {
			t.Fatal(err)
		}
		b := insert("b")
		grouped := make(chan error, 1)
		go func() {
			grouped <- pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
				_, err := e.sink.AlertChanges(ctx, tx, []ingest.AlertChange{{Kind: ingest.ChangeFired, AlertID: b}})
				return err
			})
		}()
		select {
		case err := <-grouped:
			t.Fatalf("the snapshot did not wait: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		if err := del.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-grouped; err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups g JOIN routes r ON r.id = g.route_id
			WHERE r.deleted_at IS NOT NULL AND g.status <> 'resolved'`); n != 0 {
			t.Errorf("%d open alert groups on a deleted route", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alerts a JOIN routes r ON r.id = a.route_id
			WHERE a.id = $1 AND r.is_default`, b); n != 1 {
			t.Error("the alert is not recorded on the default route")
		}
		if v, _ := e.groups.Get(ctx, e.groupOf(t, "b")); v.Route.Name != routing.DefaultName {
			t.Errorf("grouped on %s", v.Route.Name)
		}
	})
}

// TestIntegrationMove is C-09.AC-9: a Route with open Alert Groups refuses its deletion with their count; after the
// move each has moved_to_default_route, the deletion succeeds, a moved Alert Group takes no new Alert and stays open
// beside one of the Default route with the same values, and resolves without a Reopen window.
func TestIntegrationMove(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		r := e.route(t, "db", "db", "alertname")
		const s1 = "2026-10-07T11:00:00Z"
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "a"),
			alert("firing", s1, "alertname", "Other", "team", "db", "pod", "b"))
		var open *routing.OpenAlertGroupsError
		if err := e.routes.Delete(ctx, by, r.PublicID, nil); !errors.As(err, &open) || open.Count != 2 {
			t.Fatalf("deletion = %v", err)
		}
		if got, _ := e.routes.Get(ctx, r.PublicID); got.OpenAlertGroupCount != 2 {
			t.Errorf("open count %d", got.OpenAlertGroupCount)
		}
		n, err := e.groups.MoveOpenAlertGroups(ctx, groups.Requester{Actor: audit.System,
			Transport: audit.TransportSystem}, r.PublicID)
		if err != nil || n != 2 {
			t.Fatalf("moved %d, %v", n, err)
		}
		ga := e.groupOf(t, "a")
		if got := e.events(t, ga); !slices.Equal(got, []string{"created", "moved_to_default_route"}) {
			t.Errorf("events %v", got)
		}
		if e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'route.open_alert_groups_moved'`) != 1 {
			t.Error("no audit entry")
		}
		if err := e.routes.Delete(ctx, by, r.PublicID, nil); err != nil {
			t.Fatal(err)
		}
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "a"),
			alert("firing", s1, "alertname", "Other", "team", "db", "pod", "b"),
			alert("firing", s1, "alertname", "DiskFull", "team", "x", "pod", "c"))
		if gc := e.groupOf(t, "c"); gc == ga {
			t.Error("a moved alert group took a new alert")
		}
		if v, _ := e.groups.Get(ctx, ga); v.Status != groups.StatusFiring || v.Route.Name != routing.DefaultName {
			t.Errorf("moved %+v", v)
		}
		e.process(t, gk, alert("resolved", s1, "alertname", "DiskFull", "team", "db", "pod", "a"))
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1 AND status = 'resolved'
			AND reopen_deadline IS NULL`, ga); n != 1 {
			t.Error("the moved alert group resolved with a reopen window")
		}
	})
}

// TestIntegrationTimers is C-09.FR-12 on PostgreSQL: Reopen window ends are timer rows that two replicas claim once
// each, and overdue rows fire once.
func TestIntegrationTimers(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "pod")
		const s1 = "2026-10-07T11:00:00Z"
		var firing, resolved []string
		for i := range 20 {
			pod := fmt.Sprintf("p%02d", i)
			firing = append(firing, alert("firing", s1, "alertname", "A", "team", "db", "pod", pod))
			resolved = append(resolved, alert("resolved", s1, "alertname", "A", "team", "db", "pod", pod))
		}
		e.process(t, `{}:{alertname=\"A\"}`, firing...)
		e.process(t, `{}:{alertname=\"A\"}`, resolved...)
		if n := e.count(t, `SELECT count(*) FROM timers WHERE kind = 'reopen_window_end'`); n != 20 {
			t.Fatalf("%d timers", n)
		}
		e.clock.Advance(time.Hour) // overdue, as after downtime
		var mu sync.Mutex
		fired := map[int64]int{}
		worker := func(owner string) *timers.Worker {
			return &timers.Worker{Store: timers.NewStore(e.d.Pool),
				Lease:         db.Lease{Owner: owner, Duration: timers.Lease, Clocks: clock.Clocks{Business: e.clock, Real: clock.Real{}}},
				Organizations: func(context.Context) ([]int64, error) { return []int64{e.orgID}, nil },
				Log:           logging.New(&bytes.Buffer{}, logging.LevelInfo), Batch: 3,
				Handlers: map[string]timers.Handler{groups.TimerReopenWindowEnd: func(ctx context.Context,
					tx timersdb.DBTX, _ int64, tm timers.Timer) (func(context.Context), error) {
					mu.Lock()
					fired[tm.ID]++
					mu.Unlock()
					return nil, e.groups.EndReopenWindow(ctx, tx, *tm.AlertGroupID)
				}}}
		}
		var wg sync.WaitGroup
		for _, owner := range []string{"a", "b"} {
			w := worker(owner)
			wg.Go(func() {
				if _, err := w.Round(ctx); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if len(fired) != 20 {
			t.Errorf("%d timers fired", len(fired))
		}
		for id, n := range fired {
			if n != 1 {
				t.Errorf("timer %d fired %d times", id, n)
			}
		}
		if e.count(t, `SELECT count(*) FROM timers`)+e.count(t, `SELECT count(*) FROM alert_groups
			WHERE reopen_deadline IS NOT NULL OR prior_status IS NOT NULL`) != 0 {
			t.Error("timers or reopen windows left")
		}
	})
}

// TestIntegrationGracePeriod is C-09.FR-5: when the Grace period of a person-resolved Alert Group ends, its Alerts
// still firing join the open Alert Group of their key, or start one marked as firing again after the manual resolve.
func TestIntegrationGracePeriod(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname")
		const s1 = "2026-10-07T11:00:00Z"
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "a"))
		ga := e.groupOf(t, "a")
		var user int64
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO users (org_id, public_id, login, name, role, source, status,
			created_at, updated_at) VALUES ($1, 'SRAAAAAAAAAAAA', 'alice', 'Alice', 'responder', 'local', 'active', $2, $2)
			RETURNING id`, e.orgID, t0).Scan(&user); err != nil {
			t.Fatal(err)
		}
		// A person resolves it, as Resolve does from S-032: the Alert stays as a tail within the Grace period.
		if _, err := e.d.Pool.Exec(ctx, `UPDATE alert_groups SET status = 'resolved', resolved_at = $2,
			resolved_by_kind = 'user', resolved_by_user_id = $3, grace_deadline = $4 WHERE public_id = $1`, ga,
			e.clock.Now(), user, e.clock.Now().Add(15*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if v, _ := e.groups.Get(ctx, ga); len(v.Notices) != 1 || v.Notices[0].Kind != groups.NoticeAlertsStillFiring ||
			v.Resolution.Actor == nil || v.Resolution.Actor.Name != "Alice" {
			t.Errorf("person-resolved %+v", v)
		}
		e.clock.Advance(15 * time.Minute)
		if err := pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
			_, err := e.groups.EndGracePeriod(ctx, tx, e.groupID(t, ga))
			return err
		}); err != nil {
			t.Fatal(err)
		}
		gn := e.groupOf(t, "a")
		v, err := e.groups.Get(ctx, gn)
		if err != nil || gn == ga || v.Status != groups.StatusFiring || len(v.Notices) != 1 ||
			v.Notices[0].Kind != groups.NoticeFiringAgainAfterManualResolve || *v.Notices[0].ResolvedNumber != 1 {
			t.Errorf("firing again %+v, %v", v, err)
		}
		if e.count(t, `SELECT count(*) FROM alert_group_alerts WHERE state = 'moved'`) != 1 {
			t.Error("the tail did not move")
		}
		// A Note and the Timeline merge, oldest first.
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO notes (org_id, public_id, alert_group_id, event_seq, body,
			actor_kind, actor_user_id, transport, created_at) VALUES ($1, 'NEAAAAAAAAAAAA', $2, 9, 'looking', 'user',
			$3, 'ui', $4)`, e.orgID, e.groupID(t, gn), user, e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		page, err := e.groups.Timeline(ctx, gn, groups.TimelineFilter{Limit: 1})
		if err != nil || len(page.Entries) != 1 || page.Entries[0].Note == nil || page.Next == nil ||
			page.Entries[0].Note.Author.Name != "Alice" {
			t.Fatalf("timeline %+v, %v", page, err)
		}
		next, err := e.groups.Timeline(ctx, gn, groups.TimelineFilter{Limit: 5, After: page.Next})
		if err != nil || len(next.Entries) != 1 || next.Entries[0].Event != "created" {
			t.Errorf("next %+v, %v", next, err)
		}
		if _, err := e.groups.Timeline(ctx, gn, groups.TimelineFilter{Limit: 5, Ascending: true,
			Kinds: []groups.Kind{groups.KindStatus, groups.KindDelivery}}); err != nil {
			t.Error(err)
		}
	})
}

func (e *env) groupID(t *testing.T, publicID string) int64 {
	t.Helper()
	return e.count(t, `SELECT id FROM alert_groups WHERE public_id = $1`, publicID)
}

// TestIntegrationDowntime is C-09.FR-18 and C-09.AC-11: when the Leader records a downtime, every open Alert Group
// gets muster_unavailable with the period, in the takeover's transaction.
func TestIntegrationDowntime(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname")
		e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull", "team", "db", "pod", "a"))
		alive := func() *leader.Alive {
			return leader.NewAlive(leader.NewStore(e.d.Pool), clock.Clocks{Business: e.clock, Real: clock.Real{}},
				logging.New(&bytes.Buffer{}, logging.LevelInfo), "r1").OnDowntime(func(ctx context.Context,
				tx leaderdb.DBTX, _ int64, d leader.Downtime) error {
				return e.groups.RecordDowntime(ctx, tx, d.Start, d.End)
			})
		}
		if err := alive().TakeOver(ctx); err != nil {
			t.Fatal(err)
		}
		start := e.clock.Now()
		e.clock.Advance(10 * time.Minute)
		if err := alive().TakeOver(ctx); err != nil {
			t.Fatal(err)
		}
		page, err := e.groups.Timeline(ctx, e.groupOf(t, "a"), groups.TimelineFilter{Limit: 1,
			Kinds: []groups.Kind{groups.KindSystem}})
		if err != nil || len(page.Entries) != 1 || page.Entries[0].System != "muster_unavailable" ||
			!page.Entries[0].PeriodFrom.Equal(start) || !page.Entries[0].PeriodTo.Equal(e.clock.Now()) {
			t.Errorf("timeline %+v, %v", page, err)
		}
	})
}

// TestIntegrationGauges: muster_alert_groups counts the open Alert Groups per Route and status on PostgreSQL.
func TestIntegrationGauges(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		e.route(t, "db", "db", "alertname")
		e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull", "team", "db", "pod", "a"))
		if err := e.groups.ExportGauges(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

// TestIntegrationListedAlertsWithoutAlertGroup: every firing, routed Alert belongs to an Alert Group. Alerts that
// fired before grouping took them — routed but in no Alert Group, or not even routed — are grouped by the next
// Snapshot that lists them without a change, as one `created` entry; that Snapshot again changes nothing.
func TestIntegrationListedAlertsWithoutAlertGroup(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		r := e.route(t, "db", "db", "alertname")
		const s1 = "2026-10-07T11:00:00Z"
		a := alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "a")
		b := alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "b")
		c := alert("firing", s1, "alertname", "Other", "team", "db", "pod", "c")
		const gkc = `{}:{alertname=\"Other\"}`
		// Before routing and grouping existed: a and b are routed only, c is neither.
		if err := e.snapshot(t, ingest.Chain(e.router), gk, a, b); err != nil {
			t.Fatal(err)
		}
		if err := e.snapshot(t, nil, gkc, c); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups`); n != 0 {
			t.Fatalf("%d alert groups before grouping", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alerts WHERE route_id IS NULL`); n != 1 {
			t.Fatalf("%d alerts without a route", n)
		}
		e.clock.Advance(5 * time.Minute)
		e.process(t, gk, a, b)
		e.process(t, gkc, c)
		ga, gc := e.groupOf(t, "a"), e.groupOf(t, "c")
		if e.groupOf(t, "b") != ga || ga == gc {
			t.Fatalf("groups %s %s %s", ga, e.groupOf(t, "b"), gc)
		}
		va, err := e.groups.Get(t.Context(), ga)
		if err != nil {
			t.Fatal(err)
		}
		vc, err := e.groups.Get(t.Context(), gc)
		if err != nil {
			t.Fatal(err)
		}
		if va.Route.PublicID != r.PublicID || va.FiringCount != 2 || va.Status != "firing" ||
			vc.Route.PublicID != r.PublicID || vc.FiringCount != 1 {
			t.Errorf("alert groups %+v %+v", va, vc)
		}
		if !slices.Equal(e.events(t, ga), []string{"created"}) || !slices.Equal(e.events(t, gc), []string{"created"}) {
			t.Errorf("events %v %v", e.events(t, ga), e.events(t, gc))
		}
		state := func() [3]int64 {
			return [3]int64{e.count(t, `SELECT count(*) FROM alert_groups`),
				e.count(t, `SELECT count(*) FROM alert_group_alerts`), e.count(t, `SELECT count(*) FROM timeline_entries`)}
		}
		before := state()
		e.clock.Advance(5 * time.Minute)
		e.process(t, gk, a, b)
		e.process(t, gkc, c)
		if after := state(); after != before || before != [3]int64{2, 3, 2} {
			t.Errorf("a repeat changed %v to %v", before, after)
		}
	})
}

// TestIntegrationListedAlertRace: two workers that find the same firing Alert, or two Alerts of one key, without an
// Alert Group group them once — one Alert Group, one membership each, one `created` — whichever commits first.
func TestIntegrationListedAlertRace(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		r := e.route(t, "db", "db", "alertname")
		var x int64
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO alerts (org_id, integration_id, fingerprint, labels, annotations,
			status, starts_at, fired_at, first_seen_at, last_seen_at, updated_at, route_id, severity_level)
			VALUES ($1, $2, 'x', '{"alertname":"X","team":"db","pod":"x"}', '{}', 'firing', $3, $3, $3, $3, $3, $4,
			'warning') RETURNING id`, e.orgID, e.intID, t0, r.ID).Scan(&x); err != nil {
			t.Fatal(err)
		}
		listed := []ingest.AlertChange{{Kind: ingest.ChangeListed, AlertID: x}}
		first, err := e.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.sink.AlertChanges(ctx, first, listed); err != nil {
			t.Fatal(err)
		}
		second := make(chan error, 1)
		go func() {
			second <- pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
				_, err := e.sink.AlertChanges(ctx, tx, listed)
				return err
			})
		}()
		select {
		case err := <-second:
			t.Fatalf("the second worker did not wait for the counter: %v", err)
		case <-time.After(300 * time.Millisecond):
		}
		if err := first.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-second; err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_group_alerts WHERE alert_id = $1`, x); n != 1 {
			t.Errorf("%d memberships", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE title = 'X'`); n != 1 {
			t.Errorf("%d alert groups", n)
		}
		if ev := e.events(t, e.groupOf(t, "x")); !slices.Equal(ev, []string{"created"}) {
			t.Errorf("events %v", ev)
		}
		// Two Integrations list an Alert of one key each, routed and in no Alert Group, on two workers at once.
		other, err := e.ints.Create(ctx, integrations.Requester{Actor: audit.System, Transport: audit.TransportSystem},
			integrations.Input{Name: "lab2", ConnectionMode: "webhook_only", DuplicateWindowSeconds: 45})
		if err != nil {
			t.Fatal(err)
		}
		const s1 = "2026-10-07T11:00:00Z"
		body := `{"groupKey":"{}:{alertname=\"Race\"}","status":"firing","alerts":[` + alert("firing", s1,
			"alertname", "Race", "team", "db", "pod", "r") + `]}`
		drain := func(sink ingest.Sink) {
			var wg sync.WaitGroup
			for _, owner := range []string{"r1", "r2"} {
				p := ingest.NewProcessor(ingest.ProcessorConfig{OrgID: e.orgID, Store: ingest.NewProcessStore(e.d.Pool),
					Business: e.clock, Log: logging.New(&bytes.Buffer{}, logging.LevelInfo), Sink: sink,
					Lease: db.Lease{Owner: owner, Duration: ingest.Lease, Clocks: clock.Clocks{Business: e.clock,
						Real: clock.Real{}}}})
				wg.Go(func() { _, _ = p.Drain(ctx) })
			}
			wg.Wait()
		}
		store := func() {
			for _, id := range []int64{e.intID, other.ID} {
				if _, err := e.snaps.Store(ctx, ingest.Received{IntegrationID: id, Body: []byte(body)}); err != nil {
					t.Fatal(err)
				}
			}
		}
		store()
		drain(ingest.Chain(e.router))
		e.clock.Advance(5 * time.Minute)
		store()
		drain(e.sink)
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE title = 'Race'`); n != 1 {
			t.Errorf("%d alert groups for one key", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_group_alerts m JOIN alert_groups g ON g.id = m.alert_group_id
			WHERE g.title = 'Race' AND m.state = 'firing'`); n != 2 {
			t.Errorf("%d memberships", n)
		}
		if e.count(t, `SELECT count(*) FROM stored_snapshots WHERE state <> 'processed'`) != 0 {
			t.Error("a racing snapshot did not process")
		}
	})
}

// user inserts an active User and returns its id.
func (e *env) user(t *testing.T, publicID, login string) int64 {
	t.Helper()
	var id int64
	if err := e.d.Pool.QueryRow(t.Context(), `INSERT INTO users (org_id, public_id, login, name, role, source, status,
		created_at, updated_at) VALUES ($1, $2, $3, $3, 'responder', 'local', 'active', $4, $4) RETURNING id`, e.orgID,
		publicID, login, t0).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestIntegrationCommands is S-032 on PostgreSQL: Acknowledge records the first acknowledgement once and the reads
// carry the Owner (C-09.FR-1); two users acknowledging at once leave one Owner and a single Takeover under the row lock
// (C-10.AC-3); a person's Resolve starts the Grace period; a newer open Alert Group of the key shows as the notice in
// the reads and refuses Unresolve (C-10.FR-7); once the Route is deleted Unresolve is refused with route_deleted.
func TestIntegrationCommands(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		rt := e.route(t, "db", "db", "alertname")
		perms := []auth.Permission{groups.PermissionAcknowledge, groups.PermissionResolve, groups.PermissionSnooze}
		alice := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAA1", "alice"), "SRAAAAAAAAAAA1"),
			Transport: audit.TransportUI, Permissions: perms}
		bob := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAA2", "bob"), "SRAAAAAAAAAAA2"),
			Transport: audit.TransportAPI, Permissions: perms}
		const s1 = "2026-10-07T11:00:00Z"
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "a"))
		ga := e.groupOf(t, "a")
		e.clock.Advance(5 * time.Minute)

		// Two users at once: one acknowledgement and one Takeover, whatever the order.
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, c := range []groups.Caller{alice, bob} {
			wg.Go(func() { _, errs[i] = e.groups.Acknowledge(ctx, c, ga) })
		}
		wg.Wait()
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("acknowledges = %v", errs)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE event = 'takeover'`); n != 1 {
			t.Errorf("%d takeovers", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE event = 'acknowledged'`); n != 1 {
			t.Errorf("%d acknowledgements", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1
			AND first_acknowledged_at = created_at + interval '5 minutes'
			AND owner_user_id = (SELECT actor_user_id FROM timeline_entries WHERE event = 'takeover')`, ga); n != 1 {
			t.Error("the first acknowledgement or the later Owner is wrong")
		}
		v, err := e.groups.Get(ctx, ga)
		if err != nil || v.Owner == nil || len(v.Allowed(alice)) == 0 {
			t.Fatalf("get = %v %+v", err, v)
		}
		page, err := e.groups.List(ctx, groups.ListRequest{Limit: 10})
		if err != nil || len(page.Groups) != 1 || page.Groups[0].Owner == nil ||
			page.Groups[0].Owner.Name != v.Owner.Name {
			t.Errorf("list = %v %+v", err, page.Groups)
		}

		// A person's Resolve with the Alert still firing, then a new Alert of the same key within the Grace period.
		if _, err := e.groups.Resolve(ctx, bob, ga, nil); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE kind = 'grace_period_end'`); n != 1 {
			t.Errorf("%d grace period timers", n)
		}
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "a"),
			alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "b"))
		gb := e.groupOf(t, "b")
		v, err = e.groups.Get(ctx, ga)
		if err != nil || gb == ga || v.Newer == nil || v.Newer.PublicID != gb || slices.Contains(v.Allowed(alice),
			groups.CommandUnresolve) || !slices.ContainsFunc(v.Notices, func(n groups.Notice) bool {
			return n.Kind == groups.NoticeNewerAlertGroupExists && n.Related != nil && n.Related.Number == 2
		}) {
			t.Fatalf("get after the new alert = %v %+v", err, v)
		}
		page, err = e.groups.List(ctx, groups.ListRequest{Filter: groups.Filter{Statuses: []groups.Status{
			groups.StatusResolved}}, Limit: 10})
		if err != nil || len(page.Groups) != 1 || page.Groups[0].Newer == nil || page.Groups[0].Newer.PublicID != gb {
			t.Errorf("list of resolved = %v %+v", err, page.Groups)
		}
		_, err = e.groups.Unresolve(ctx, alice, ga)
		if r, ok := errors.AsType[*groups.RefusedError](err); !ok || r.Code != groups.CodeNewerGroupExists ||
			r.Related == nil || r.Related.PublicID != gb {
			t.Errorf("unresolve = %v", err)
		}

		// Without the newer one Unresolve works; once the Route is deleted it is refused.
		if _, err := e.groups.Resolve(ctx, alice, gb, nil); err != nil {
			t.Fatal(err)
		}
		if res, err := e.groups.Unresolve(ctx, alice, ga); err != nil || res.Group.Status != groups.StatusFiring {
			t.Fatalf("unresolve = %v %+v", err, res.Group)
		}
		if _, err := e.groups.Resolve(ctx, alice, ga, nil); err != nil {
			t.Fatal(err)
		}
		if err := e.routes.Delete(ctx, by, rt.PublicID, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := e.groups.Unresolve(ctx, alice, ga); err == nil || !strings.Contains(err.Error(), "route_deleted") {
			t.Errorf("unresolve on a deleted route = %v", err)
		}
		if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action LIKE 'alert_group.%'`); n != 6 {
			t.Errorf("%d audit entries", n)
		}
	})
}

// TestIntegrationNotesSnoozeEndsAndRelease is S-063 on PostgreSQL: a Note and Resolve with a Note numbered among the
// lifecycle events (C-10.FR-15); a Snooze until T whose timer two replicas fire exactly once at T, listing the Alert
// that joined meanwhile (C-10.AC-10, C-09.FR-12); the Owner filters of the list and the counts (C-10.AC-19); and the
// release of a disabled and a deleted Owner inside the transaction of the user administration, with no deadlock
// against Snapshot processing that changes the same Alert Group meanwhile (C-03.FR-13, D267).
func TestIntegrationNotesSnoozeEndsAndRelease(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "pod")
		perms := []auth.Permission{groups.PermissionAcknowledge, groups.PermissionResolve, groups.PermissionSnooze,
			groups.PermissionNote}
		caller := func(publicID, login string) groups.Caller {
			return groups.Caller{Actor: audit.User(e.user(t, publicID, login), publicID), Transport: audit.TransportUI,
				Permissions: perms}
		}
		alice, bob, carol := caller("SRAAAAAAAAAAA1", "alice"), caller("SRAAAAAAAAAAA2", "bob"),
			caller("SRAAAAAAAAAAA3", "carol")
		const s1 = "2026-10-07T11:00:00Z"
		firing := func(pods ...string) []string {
			var out []string
			for _, p := range pods {
				out = append(out, alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", p))
			}
			return out
		}
		e.process(t, gk, firing("a", "b", "c")...)
		ga, gb, gc := e.groupOf(t, "a"), e.groupOf(t, "b"), e.groupOf(t, "c")

		// Notes.
		if _, err := e.groups.AddNote(ctx, bob, ga, "Looking."); err != nil {
			t.Fatal(err)
		}
		if _, err := e.groups.Resolve(ctx, alice, gc, ptr("Rolled back.")); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM notes n JOIN alert_groups g ON g.id = n.alert_group_id
			WHERE (g.public_id = $1 AND n.event_seq = g.event_seq AND n.body = 'Looking.')
			   OR (g.public_id = $2 AND n.event_seq = g.event_seq AND n.event_seq = (SELECT t.event_seq + 1
			       FROM timeline_entries t WHERE t.alert_group_id = g.id AND t.event = 'resolved'))`, ga, gc); n != 2 {
			t.Errorf("%d notes in place", n)
		}
		if got := e.events(t, gc); !slices.Equal(got[len(got)-2:], []string{"resolved", "note_added"}) {
			t.Errorf("timeline of a resolve with a note = %v", got)
		}

		// A Snooze until T, an Alert joining meanwhile, and two replicas at T.
		until := e.clock.Now().Add(10 * time.Minute)
		if _, err := e.groups.Snooze(ctx, alice, gb, groups.SnoozeEnd{Until: &until}); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE kind = 'snooze_end' AND deadline = $1`, until); n != 1 {
			t.Fatalf("%d snooze_end timers", n)
		}
		e.clock.Advance(time.Minute)
		e.process(t, gk, append(firing("a", "b", "c"), alert("firing", s1, "alertname", "DiskFull", "team", "db",
			"pod", "b", "n", "2"))...)
		e.clock.Advance(10 * time.Minute)
		var mu sync.Mutex
		fired := map[int64]int{}
		worker := func(owner string) *timers.Worker {
			return &timers.Worker{Store: timers.NewStore(e.d.Pool),
				Lease: db.Lease{Owner: owner, Duration: timers.Lease, Clocks: clock.Clocks{Business: e.clock,
					Real: clock.Real{}}},
				Organizations: func(context.Context) ([]int64, error) { return []int64{e.orgID}, nil },
				Log:           logging.New(&bytes.Buffer{}, logging.LevelInfo),
				Handlers: map[string]timers.Handler{groups.TimerSnoozeEnd: func(ctx context.Context,
					tx timersdb.DBTX, _ int64, tm timers.Timer) (func(context.Context), error) {
					mu.Lock()
					fired[tm.ID]++
					mu.Unlock()
					return e.groups.EndSnooze(ctx, tx, *tm.AlertGroupID)
				}}}
		}
		var wg sync.WaitGroup
		for _, owner := range []string{"a", "b"} {
			w := worker(owner)
			wg.Go(func() {
				if _, err := w.Round(ctx); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if len(fired) != 1 || e.count(t, `SELECT count(*) FROM timers WHERE kind = 'snooze_end'`) != 0 {
			t.Errorf("fired %v", fired)
		}
		for id, n := range fired {
			if n != 1 {
				t.Errorf("timer %d fired %d times", id, n)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries t JOIN alert_groups g ON g.id = t.alert_group_id
			WHERE g.public_id = $1 AND g.status = 'firing' AND g.owner_user_id IS NULL AND t.event = 'snooze_ended'
			  AND t.loudness = 'loud' AND t.mentions = '{snooze_ended}' AND cardinality(t.fingerprints) = 1`, gb); n != 1 {
			var dump string
			_ = e.d.Pool.QueryRow(ctx, `SELECT string_agg(concat_ws(' ', t.event, t.loudness, t.mentions::text,
				t.fingerprints::text, g.status, g.owner_user_id), '; ') FROM timeline_entries t JOIN alert_groups g
				ON g.id = t.alert_group_id WHERE g.public_id = $1`, gb).Scan(&dump)
			t.Errorf("%d snooze_ended entries; timeline %s", n, dump)
		}

		// The Owner filters.
		if _, err := e.groups.Acknowledge(ctx, bob, ga); err != nil {
			t.Fatal(err)
		}
		if _, err := e.groups.Snooze(ctx, alice, gb, groups.SnoozeEnd{NoEnd: true}); err != nil {
			t.Fatal(err)
		}
		yes, no := true, false
		for _, c := range []struct {
			f    groups.Filter
			want []string
		}{
			{groups.Filter{Owner: groups.OwnerMe, Me: bob.Actor}, []string{ga}},
			{groups.Filter{Owner: strings.ToLower(bob.Actor.PublicID)}, []string{ga}},
			{groups.Filter{SnoozedNoEnd: &no}, []string{ga}},
			{groups.Filter{Owner: alice.Actor.PublicID}, nil},
			{groups.Filter{Owner: groups.OwnerNone}, []string{gb}},
			{groups.Filter{SnoozedNoEnd: &yes}, []string{gb}},
		} {
			page, err := e.groups.List(ctx, groups.ListRequest{Filter: c.f, Limit: 10})
			var got []string
			for _, v := range page.Groups {
				got = append(got, v.PublicID)
			}
			counts, cerr := e.groups.Counts(ctx, c.f)
			if err != nil || cerr != nil || !slices.Equal(got, c.want) || counts.All-counts.Resolved != int64(len(c.want)) {
				t.Errorf("%+v = %v %v %v, counts %+v", c.f, err, cerr, got, counts)
			}
		}

		// Disabling Bob releases ga in the transaction of the disable, with user.disabled the only Audit log entry.
		w := audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), e.clock)
		admin := users.NewAdmin(e.orgID, users.NewAdminStore(e.d.Pool), w, e.clock, &url.URL{Scheme: "http",
			Host: "localhost"})
		admin.SetOwnerReleaser(e.groups)
		r := users.Requester{Actor: audit.System, Transport: audit.TransportSystem}
		audits := e.count(t, `SELECT count(*) FROM audit_log`)
		if _, err := admin.Disable(ctx, r, bob.Actor.PublicID); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries t JOIN alert_groups g ON g.id = t.alert_group_id
			WHERE g.public_id = $1 AND g.status = 'firing' AND t.event = 'unacknowledged' AND t.reason = 'owner_disabled'
			  AND t.actor_kind = 'system' AND t.loudness = 'loud' AND t.previous_owner_user_id = $2`, ga,
			bob.Actor.ID); n != 1 {
			t.Errorf("%d releases; timeline %v", n, e.events(t, ga))
		}
		if n := e.count(t, `SELECT count(*) FROM audit_log`); n != audits+1 {
			t.Errorf("%d audit entries", n-audits)
		}
		if _, err := admin.Enable(ctx, r, bob.Actor.PublicID); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1 AND status = 'firing'`, ga); n != 1 {
			t.Error("enabling gave the acknowledgement back")
		}

		// The release and Snapshot processing on the same Alert Group at once, while the delete also takes the
		// counter row: neither waits for the other forever.
		for i := range 5 {
			if _, err := admin.Enable(ctx, r, carol.Actor.PublicID); err != nil {
				t.Fatal(err)
			}
			if _, err := e.groups.Acknowledge(ctx, carol, ga); err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			var errs [2]error
			wg.Go(func() { _, errs[0] = admin.Disable(ctx, r, carol.Actor.PublicID) })
			wg.Go(func() {
				errs[1] = e.snapshot(t, e.sink, gk, append(firing("a", "b", "c"), alert("firing", s1, "alertname",
					"DiskFull", "team", "db", "pod", "a", "n", fmt.Sprint(i)), alert("firing", s1, "alertname",
					"DiskFull", "team", "db", "pod", fmt.Sprintf("new%d", i)))...)
			})
			wg.Wait()
			if errs[0] != nil || errs[1] != nil {
				t.Fatalf("round %d: %v", i, errs)
			}
		}
		// An Acknowledge racing the disable of its User never leaves that User as the Owner.
		for i := range 5 {
			if _, err := admin.Enable(ctx, r, bob.Actor.PublicID); err != nil {
				t.Fatal(err)
			}
			if _, err := e.groups.Unacknowledge(ctx, alice, ga); err != nil && !strings.Contains(err.Error(),
				"not_acknowledged") {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			var errs [2]error
			wg.Go(func() { _, errs[0] = admin.Disable(ctx, r, bob.Actor.PublicID) })
			wg.Go(func() { _, errs[1] = e.groups.Acknowledge(ctx, bob, ga) })
			wg.Wait()
			if _, forbidden := errors.AsType[*groups.ForbiddenError](errs[1]); errs[0] != nil ||
				(errs[1] != nil && !forbidden) {
				t.Fatalf("round %d: %v", i, errs)
			}
			if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE owner_user_id = $1`, bob.Actor.ID); n != 0 {
				t.Fatalf("round %d: the disabled user owns %d alert groups", i, n)
			}
		}

		// Disabled and enabled again before the Reopen: a system-resolved Alert Group the user owned reopens into
		// firing.
		if _, err := admin.Enable(ctx, r, bob.Actor.PublicID); err != nil {
			t.Fatal(err)
		}
		e.process(t, gk, firing("a", "b", "c", "d")...)
		gd := e.groupOf(t, "d")
		if _, err := e.groups.Acknowledge(ctx, bob, gd); err != nil {
			t.Fatal(err)
		}
		e.process(t, gk, append(firing("a", "b", "c"), alert("resolved", s1, "alertname", "DiskFull", "team", "db",
			"pod", "d"))...)
		for _, f := range []func(context.Context, users.Requester, string) (users.User, error){admin.Disable,
			admin.Enable} {
			if _, err := f(ctx, r, bob.Actor.PublicID); err != nil {
				t.Fatal(err)
			}
		}
		e.clock.Advance(time.Minute)
		e.process(t, gk, append(firing("a", "b", "c"), alert("firing", s1, "alertname", "DiskFull", "team", "db",
			"pod", "d", "n", "2"))...)
		if v, err := e.groups.Get(ctx, gd); err != nil || v.Status != groups.StatusFiring || v.Owner != nil ||
			v.ReopenCount != 1 {
			t.Errorf("reopened after the release = %v %+v", err, v)
		}

		// A Reopen into snoozed: the end of the Snooze lists the Alert that reopened it.
		dn := alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "d", "n", "2")
		e.process(t, gk, append(firing("a", "b", "c", "e"), dn)...)
		ge := e.groupOf(t, "e")
		end := e.clock.Now().Add(time.Hour)
		if _, err := e.groups.Snooze(ctx, alice, ge, groups.SnoozeEnd{Until: &end}); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		e.process(t, gk, append(firing("a", "b", "c"), dn, alert("resolved", s1, "alertname", "DiskFull", "team",
			"db", "pod", "e"))...)
		e.clock.Advance(time.Minute)
		e.process(t, gk, append(firing("a", "b", "c"), dn, alert("firing", s1, "alertname", "DiskFull", "team", "db",
			"pod", "e", "n", "2"))...)
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1 AND status = 'snoozed'`, ge); n != 1 {
			t.Fatalf("not reopened into snoozed: %v", e.events(t, ge))
		}
		e.clock.Advance(time.Hour)
		if _, err := worker("c").Round(ctx); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries t JOIN alert_groups g ON g.id = t.alert_group_id
			WHERE g.public_id = $1 AND t.event = 'snooze_ended' AND cardinality(t.fingerprints) = 1`, ge); n != 1 {
			t.Errorf("snooze_ended after a reopen: %v", e.events(t, ge))
		}

		if _, err := e.groups.Acknowledge(ctx, alice, ga); err != nil {
			t.Fatal(err)
		}
		if err := admin.Delete(ctx, r, alice.Actor.PublicID, nil); err != nil {
			t.Fatal(err)
		}
		v, err := e.groups.Get(ctx, ga)
		if err != nil || v.Status != groups.StatusFiring || v.Owner != nil {
			t.Fatalf("after the delete = %v %+v", err, v)
		}
		tl, err := e.groups.Timeline(ctx, ga, groups.TimelineFilter{Limit: 1})
		if err != nil || len(tl.Entries) != 1 || *tl.Entries[0].Reason != groups.ReasonOwnerDeleted ||
			tl.Entries[0].PreviousOwner == nil || !tl.Entries[0].PreviousOwner.Deactivated {
			t.Errorf("released by the delete = %v %+v", err, tl.Entries)
		}
	})
}

// TestIntegrationDeliveryProblem is C-13.FR-12, C-13.AC-10 and C-09.FR-13 on PostgreSQL: an Alert Group has a
// Delivery problem while a delivery of it is Not delivered or deleted in the messenger, waits for a Broken
// Destination, or has a Thread not attached; the list, the counts and the Alert Group agree, and a later successful
// delivery ends it.
func TestIntegrationDeliveryProblem(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname")
		const s1 = "2026-10-07T11:00:00Z"
		ids := map[string]string{}
		for _, name := range []string{"a", "b", "c", "d"} {
			e.process(t, `{}:{alertname=\"`+name+`\"}`, alert("firing", s1, "alertname", name, "team", "db", "pod", name))
			ids[name] = e.groupOf(t, name)
		}
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := e.d.Pool.Exec(ctx, sql, args...); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		var conn, dest int64
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO connections (org_id, public_id, type, name,
			mattermost_server_url, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
			limiter_per_seconds, created_at, updated_at) VALUES ($1, 'CNAAAAAAAAAAA1', 'mattermost', 'bot',
			'https://mm.example.org', '\x00', 'k1', $2, 1000, 1, $2, $2) RETURNING id`, e.orgID, t0).Scan(
			&conn); err != nil {
			t.Fatal(err)
		}
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
			mattermost_team_id, mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at,
			updated_at) VALUES ($1, 'DSAAAAAAAAAAA1', 'mattermost', 'ops', $2, 'team', 'chan', '{}', 1000, 1,
			'healthy', $3, $3) RETURNING id`, e.orgID, conn, t0).Scan(&dest); err != nil {
			t.Fatal(err)
		}
		for name, state := range map[string]string{"a": "not_delivered", "b": "pending", "c": "delivered",
			"d": "deleted_in_messenger"} {
			exec(`INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, last_error, next_attempt_at,
				created_at, updated_at) SELECT $1, $2, id, $3, 'x', $4, $4, $4 FROM alert_groups WHERE public_id = $5`,
				e.orgID, dest, state, t0, ids[name])
		}
		check := func(step string, want ...string) {
			t.Helper()
			yes, no := true, false
			for _, f := range []*bool{&yes, &no} {
				page, err := e.groups.List(ctx, groups.ListRequest{Filter: groups.Filter{DeliveryProblem: f},
					Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				counts, err := e.groups.Counts(ctx, groups.Filter{DeliveryProblem: f})
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, v := range page.Groups {
					if v.DeliveryProblem != *f {
						t.Errorf("%s: %s delivery_problem %v in the list", step, v.PublicID, v.DeliveryProblem)
					}
					if *f {
						got = append(got, v.PublicID)
					}
				}
				if n := int64(len(page.Groups)); counts.All != n {
					t.Errorf("%s: counts %+v for %d listed", step, counts, n)
				}
				if !*f {
					continue
				}
				var wanted []string
				for _, name := range want {
					wanted = append(wanted, ids[name])
				}
				slices.Sort(got)
				slices.Sort(wanted)
				if !slices.Equal(got, wanted) {
					t.Errorf("%s: with a problem %v, want %v", step, got, want)
				}
			}
			for name, id := range ids {
				v, err := e.groups.Get(ctx, id)
				if err != nil || v.DeliveryProblem != slices.Contains(want, name) {
					t.Errorf("%s: get %s = %v %v", step, name, v.DeliveryProblem, err)
				}
			}
		}
		check("not delivered, deleted", "a", "d")
		exec(`UPDATE destinations SET health = 'broken', broken_since = $2, broken_cause = 'fatal', next_probe_at = $2
			WHERE id = $1`, dest, t0)
		check("waiting for a broken destination", "a", "b", "d")
		exec(`UPDATE deliveries SET thread_state = 'unattached' WHERE alert_group_id = (SELECT id FROM alert_groups
			WHERE public_id = $1)`, ids["c"])
		check("a thread not attached", "a", "b", "c", "d")
		exec(`UPDATE destinations SET health = 'healthy', broken_since = NULL, broken_cause = NULL,
			next_probe_at = NULL WHERE id = $1`, dest)
		exec(`UPDATE deliveries SET state = 'delivered', last_error = NULL, thread_state = 'none'`)
		check("delivered")
	})
}

// TestIntegrationAckTimeout is C-17.FR-1 to FR-3, FR-7 and FR-9 on PostgreSQL: the first Publication starts the ack
// timeout of a firing Alert Group on a Paging Route, a second one does not; two replicas fire notice 1 once at 15
// minutes; notices 2 and 3 overdue together collapse into notices_missed and make it Unclaimed, which the list, the
// counts and the read show; Acknowledge ends Unclaimed and the timer, Unacknowledge starts the ack timeout over.
func TestIntegrationAckTimeout(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "pod")
		bob := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAA2", "bob"), "SRAAAAAAAAAAA2"),
			Transport: audit.TransportUI, Permissions: []auth.Permission{groups.PermissionAcknowledge}}
		e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull", "team", "db", "pod", "a"))
		ga := e.groupOf(t, "a")
		id := e.groupID(t, ga)
		if v, err := e.groups.Get(ctx, ga); err != nil || v.NextNotice != nil || v.Unclaimed {
			t.Fatalf("unpublished = %+v %v", v.NextNotice, err)
		}
		published := e.clock.Now()
		for _, at := range []time.Time{published, published.Add(time.Minute)} {
			if err := e.groups.MarkPublished(ctx, id, at, true); err != nil {
				t.Fatal(err)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM timers t JOIN alert_groups g ON g.id = t.alert_group_id
			WHERE g.public_id = $1 AND t.kind = 'ack_timeout' AND t.notice_number = 1 AND t.deadline = $2
			  AND g.first_published_at = $3 AND g.ack_timeout_started_at = $3`, ga, published.Add(15*time.Minute),
			published); n != 1 {
			t.Fatalf("%d ack_timeout timers at notice 1", n)
		}
		v, err := e.groups.Get(ctx, ga)
		if err != nil || v.NextNotice == nil || v.NextNotice.Kind != groups.TimerAckTimeout ||
			!v.NextNotice.At.Equal(published.Add(15*time.Minute)) {
			t.Fatalf("next notice = %+v %v", v.NextNotice, err)
		}
		round := func() map[int64]int {
			var mu sync.Mutex
			fired := map[int64]int{}
			var wg sync.WaitGroup
			for _, owner := range []string{"a", "b"} {
				w := &timers.Worker{Store: timers.NewStore(e.d.Pool),
					Lease: db.Lease{Owner: owner, Duration: timers.Lease, Clocks: clock.Clocks{Business: e.clock,
						Real: clock.Real{}}},
					Organizations: func(context.Context) ([]int64, error) { return []int64{e.orgID}, nil },
					Log:           logging.New(&bytes.Buffer{}, logging.LevelInfo),
					Handlers: map[string]timers.Handler{groups.TimerAckTimeout: func(ctx context.Context,
						tx timersdb.DBTX, _ int64, tm timers.Timer) (func(context.Context), error) {
						mu.Lock()
						fired[tm.ID]++
						mu.Unlock()
						return e.groups.FireAckTimeout(ctx, tx, *tm.AlertGroupID)
					}}}
				wg.Go(func() {
					if _, err := w.Round(ctx); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			return fired
		}
		e.clock.Set(published.Add(15 * time.Minute))
		if fired := round(); len(fired) != 1 {
			t.Errorf("fired %v", fired)
		}
		timeline := func() string {
			page, err := e.groups.Timeline(ctx, ga, groups.TimelineFilter{Ascending: true, Limit: 100,
				Kinds: []groups.Kind{groups.KindTimers}})
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, x := range page.Entries {
				n, m := int64(0), int64(0)
				if x.NoticeNumber != nil {
					n = *x.NoticeNumber
				}
				if x.MissedCount != nil {
					m = *x.MissedCount
				}
				out = append(out, fmt.Sprintf("%s/%d/%d/%s/%s", x.Event, n, m, x.Loudness, strings.Join(x.Mentions, ",")))
			}
			return strings.Join(out, " ")
		}
		if got := timeline(); got != "ack_timeout/1/0/loud/ack_timeout" {
			t.Errorf("after notice 1: %s", got)
		}
		e.clock.Set(published.Add(3 * time.Hour))
		round()
		if got := timeline(); got != "ack_timeout/1/0/loud/ack_timeout notices_missed/3/2/loud/ack_timeout "+
			"unclaimed/0/0/quiet/" {
			t.Errorf("after the collapse: %s", got)
		}
		yes := true
		page, err := e.groups.List(ctx, groups.ListRequest{Filter: groups.Filter{Unclaimed: &yes}, Limit: 10})
		counts, cerr := e.groups.Counts(ctx, groups.Filter{Unclaimed: &yes})
		if err != nil || cerr != nil || len(page.Groups) != 1 || page.Groups[0].PublicID != ga ||
			!page.Groups[0].Unclaimed || page.Groups[0].NextNotice != nil || counts.All != 1 {
			t.Errorf("unclaimed list = %+v %v, counts %+v %v", page.Groups, err, counts, cerr)
		}
		if _, err := e.groups.Acknowledge(ctx, bob, ga); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE unclaimed OR ack_timeout_started_at IS NOT NULL`) +
			e.count(t, `SELECT count(*) FROM timers WHERE kind = 'ack_timeout'`); n != 0 {
			t.Errorf("acknowledged: %d left", n)
		}
		e.clock.Advance(time.Minute)
		if _, err := e.groups.Unacknowledge(ctx, bob, ga); err != nil {
			t.Fatal(err)
		}
		v, err = e.groups.Get(ctx, ga)
		if err != nil || v.Unclaimed || v.NextNotice == nil ||
			!v.NextNotice.At.Equal(e.clock.Now().Add(15*time.Minute)) {
			t.Errorf("unacknowledged = %+v %v", v.NextNotice, err)
		}
	})
}

// TestIntegrationReminders checks the SQL of the Reminders on PostgreSQL (C-17.FR-4, FR-5, FR-10): the reminder timer
// with its notice number after an Acknowledge, the reminder_pending of the reads behind still_on_it, the last
// Reminder's lifecycle event read back for the answer rule through the timer's transaction, "Still on it" and
// auto-unacknowledge after two unanswered Reminders, which starts the ack timeout over.
func TestIntegrationReminders(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		r := e.route(t, "db", "db", "pod")
		if _, err := e.d.Pool.Exec(ctx, `UPDATE routes SET reminders_enabled = true, auto_unacknowledge = true,
			reminders_first_interval_seconds = 14400, reminders_cap_seconds = 86400 WHERE public_id = $1`, r.PublicID); err != nil {
			t.Fatal(err)
		}
		bob := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAA2", "bob"), "SRAAAAAAAAAAA2"),
			Transport: audit.TransportUI, Permissions: []auth.Permission{groups.PermissionAcknowledge}}
		var asked []int64
		e.groups.SetReminderReached(func(ctx context.Context, db groups.DBTX, group, seq int64) (bool, error) {
			asked = append(asked, seq)
			var ok bool
			err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM timeline_entries WHERE alert_group_id = $1
				AND event_seq = $2 AND event = 'reminder')`, group, seq).Scan(&ok)
			return ok, err
		})
		e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull", "team", "db", "pod", "a"))
		ga := e.groupOf(t, "a")
		id := e.groupID(t, ga)
		if err := e.groups.MarkPublished(ctx, id, e.clock.Now(), true); err != nil {
			t.Fatal(err)
		}
		acked := e.clock.Now()
		if _, err := e.groups.Acknowledge(ctx, bob, ga); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE alert_group_id = $1 AND kind = 'reminder'
			AND notice_number = 1 AND deadline = $2`, id, acked.Add(4*time.Hour)); n != 1 {
			t.Fatalf("%d reminder timers", n)
		}
		w := &timers.Worker{Store: timers.NewStore(e.d.Pool),
			Lease: db.Lease{Owner: "a", Duration: timers.Lease, Clocks: clock.Clocks{Business: e.clock,
				Real: clock.Real{}}},
			Organizations: func(context.Context) ([]int64, error) { return []int64{e.orgID}, nil },
			Log:           logging.New(&bytes.Buffer{}, logging.LevelInfo),
			Handlers: map[string]timers.Handler{groups.TimerReminder: func(ctx context.Context, tx timersdb.DBTX,
				_ int64, tm timers.Timer) (func(context.Context), error) {
				return e.groups.FireReminder(ctx, tx, *tm.AlertGroupID, tm.Deadline)
			}}}
		at := func(d time.Duration) {
			t.Helper()
			e.clock.Set(acked.Add(d))
			if _, err := w.Round(ctx); err != nil {
				t.Fatal(err)
			}
		}
		pending := func() bool {
			t.Helper()
			v, err := e.groups.Get(ctx, ga)
			if err != nil {
				t.Fatal(err)
			}
			page, err := e.groups.List(ctx, groups.ListRequest{Limit: 10})
			if err != nil || len(page.Groups) != 1 {
				t.Fatalf("list = %v %v", page.Groups, err)
			}
			get, list := slices.Contains(v.Allowed(bob), groups.CommandStillOnIt),
				slices.Contains(page.Groups[0].Allowed(bob), groups.CommandStillOnIt)
			if get != list {
				t.Errorf("get %v, list %v", get, list)
			}
			return get
		}
		at(4 * time.Hour)
		if !pending() {
			t.Fatal("no reminder pending after the first")
		}
		e.clock.Advance(time.Minute)
		if _, err := e.groups.AnswerReminder(ctx, bob, ga); err != nil {
			t.Fatal(err)
		}
		if pending() || e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'alert_group.reminder_answered'`) != 1 {
			t.Error("still pending after the answer")
		}
		at(12 * time.Hour)
		at(28 * time.Hour)
		if v, err := e.groups.Get(ctx, ga); err != nil || v.Status != groups.StatusAcknowledged ||
			v.NextNotice == nil || v.NextNotice.Kind != groups.TimerReminder ||
			!v.NextNotice.At.Equal(acked.Add(52*time.Hour)) || len(asked) != 1 {
			t.Fatalf("after hour 28 = %+v %v, asked %v", v.NextNotice, err, asked)
		}
		at(52 * time.Hour)
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1
			AND event = 'auto_unacknowledged' AND kind = 'status' AND reason = 'No answer to the last two Reminders'
			AND previous_owner_user_id = $2 AND mentions = '{owner}'`, id, bob.Actor.ID); n != 1 {
			t.Fatalf("%d auto_unacknowledged entries", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE alert_group_id = $1 AND kind = 'ack_timeout'
			AND deadline = $2`, id, acked.Add(52*time.Hour+15*time.Minute)) +
			e.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND status = 'firing' AND owner_user_id IS NULL`,
				id); n != 2 || len(asked) != 2 {
			t.Errorf("after the auto-unacknowledge: %d, asked %v", n, asked)
		}
	})
}

// TestIntegrationTimelineMentionEvents is C-28.FR-3, AC-4 and C-11.FR-21 revised for L2 on PostgreSQL, on delivery
// events as delivery writes them: the Timeline merges mention_not_delivered with its person, the position and target
// of its entry — the Team of an On-call entry from its join, the person of a person entry — the Loud event and the
// reason, and leaves out mention_delivered, which only closes the warnings of a Destination; the kind filter
// delivery does too, and pages of one, newest first and oldest first, walk past the left-out row to the same entries
// as one page; another Organization's event and another Alert Group's are not listed.
func TestIntegrationTimelineMentionEvents(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname")
		const s1 = "2026-10-07T11:00:00Z"
		e.process(t, `{}:{alertname=\"a\"}`, alert("firing", s1, "alertname", "a", "team", "db", "pod", "a"))
		e.process(t, `{}:{alertname=\"b\"}`, alert("firing", s1, "alertname", "b", "team", "db", "pod", "b"))
		ga, gb := e.groupOf(t, "a"), e.groupOf(t, "b")
		exec := func(sql string, args ...any) {
			t.Helper()
			if _, err := e.d.Pool.Exec(ctx, sql, args...); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		var conn, dest, other int64
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO connections (org_id, public_id, type, name,
			mattermost_server_url, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
			limiter_per_seconds, created_at, updated_at) VALUES ($1, 'CNAAAAAAAAAAA1', 'mattermost', 'bot',
			'https://mm.example.org', '\x00', 'k1', $2, 1000, 1, $2, $2) RETURNING id`, e.orgID, t0).Scan(
			&conn); err != nil {
			t.Fatal(err)
		}
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
			mattermost_team_id, mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at,
			updated_at) VALUES ($1, 'DSAAAAAAAAAAA1', 'mattermost', 'payments-notice', $2, 'team', 'chan', '{}', 1000,
			1, 'healthy', $3, $3) RETURNING id`, e.orgID, conn, t0).Scan(&dest); err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			VALUES ($1, 'TMAAAAAAAAAAP1', 'Payments', 'payments', $2, $2)`, e.orgID, t0)
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO organizations (public_id, name, time_zone, severity_label,
			severity_mapping, severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
			retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days,
			totp_required, oidc_token_grace_seconds, created_at, updated_at)
			VALUES ('RG0000000000BB', 'Other', 'UTC', 'severity', '[]', '[]', true, '{}', 14, 90, 730, 365, 'nobody',
			604800, $1, $1) RETURNING id`, t0).Scan(&other); err != nil {
			t.Fatal(err)
		}
		bob := e.user(t, "SRAAAAAAAAAAB1", "bob")
		onCall := `{"kind":"on_call_of_team","team_id":"TMAAAAAAAAAAP1"}`
		person := `{"kind":"user","user_id":"SRAAAAAAAAAAB1"}`
		n := 0
		event := func(org int64, group, kind, detail string, at time.Duration) {
			t.Helper()
			n++
			exec(`INSERT INTO delivery_events (org_id, public_id, occurred_at, destination_id, alert_group_id, kind,
				loudness, detail) SELECT $1, $2, $3, $4, id, $5, 'quiet', $6::jsonb FROM alert_groups
				WHERE public_id = $7`, org, fmt.Sprintf("DE%012d", n), t0.Add(at), dest, kind, detail, group)
		}
		detail := func(target, event, reason string) string {
			return fmt.Sprintf(`{"user_id":%d,"entry_id":7,"position":1,"target":%s,"event":%q,"reason":%q}`, bob,
				target, event, reason)
		}
		exec(`INSERT INTO delivery_events (org_id, public_id, occurred_at, destination_id, alert_group_id, kind,
			loudness) SELECT $1, 'DE00000000PB01', $2, $3, id, 'publication', 'loud' FROM alert_groups
			WHERE public_id = $4`, e.orgID, t0.Add(time.Second), dest, ga)
		event(e.orgID, ga, "mention_not_delivered", detail(onCall, "new_alert_group", "no_account_link"), 2*time.Second)
		event(e.orgID, ga, "mention_delivered", detail(onCall, "new_alerts", ""), 3*time.Second)
		event(e.orgID, ga, "mention_not_delivered", detail(person, "reopen", "bridge_cannot_mention_people"),
			4*time.Second)
		event(e.orgID, gb, "mention_not_delivered", detail(person, "new_alert_group", "no_account_link"),
			5*time.Second)
		event(other, ga, "mention_not_delivered", detail(person, "new_alert_group", "no_account_link"),
			6*time.Second)

		describe := func(es []groups.TimelineEntry) []string {
			var out []string
			for _, x := range es {
				if x.Kind != groups.KindDelivery {
					continue
				}
				s := x.Delivery.Event
				if m := x.Delivery.Mention; m != nil {
					team, user := "", ""
					if m.Target.Team != nil {
						team = m.Target.Team.Slug
					}
					if m.Target.User != nil {
						user = m.Target.User.Login
					}
					s += fmt.Sprintf(" %s/%d/%s/%s%s/%s/%s", m.User.Login, m.Position, m.Target.Kind, team, user,
						m.Event, m.Reason)
				}
				out = append(out, s)
			}
			return out
		}
		want := []string{"mention_not_delivered bob/1/user/bob/reopen/bridge_cannot_mention_people",
			"mention_not_delivered bob/1/on_call_of_team/payments/new_alert_group/no_account_link", "publication"}
		walk := func(f groups.TimelineFilter) []groups.TimelineEntry {
			t.Helper()
			var out []groups.TimelineEntry
			for {
				page, err := e.groups.Timeline(ctx, ga, f)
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
		all := walk(groups.TimelineFilter{Limit: 100})
		if got := describe(all); !slices.Equal(got, want) {
			t.Errorf("one page = %q, want %q", got, want)
		}
		if got := describe(walk(groups.TimelineFilter{Limit: 100, Kinds: []groups.Kind{groups.KindDelivery}})); !slices.
			Equal(got, want) {
			t.Errorf("kind delivery = %q", got)
		}
		paged := walk(groups.TimelineFilter{Limit: 1})
		if len(paged) != len(all) || !slices.Equal(describe(paged), want) {
			t.Errorf("pages of one = %d entries %q, one page %d", len(paged), describe(paged), len(all))
		}
		asc := walk(groups.TimelineFilter{Limit: 1, Ascending: true})
		slices.Reverse(want)
		if got := describe(asc); len(asc) != len(all) || !slices.Equal(got, want) {
			t.Errorf("oldest first in pages of one = %q", got)
		}
		if got := describe(walk(groups.TimelineFilter{Limit: 1, Kinds: []groups.Kind{groups.KindDelivery}})); len(
			got) != 3 {
			t.Errorf("kind delivery in pages of one = %q", got)
		}
		if n := e.count(t, `SELECT count(*) FROM delivery_events WHERE kind = 'mention_delivered'`); n != 1 {
			t.Errorf("%d mention_delivered rows", n)
		}
	})
}

// TestIntegrationLoudEvents is C-36.AC-2, C-36.AC-4 and C-36.FR-2 to FR-5 on PostgreSQL: the Loud events of the Alert
// Group's Route, read with its policy in the transaction of each change — LockRoutes and GetRoutePolicy for grouping,
// GetTimerPolicy for the ack timeout, GetRoutePolicy for the end of a Snooze — decide the loudness its entries are
// recorded with. On the Route "certificates" of the Informational profile, [new_alert_group], created is Loud with
// new_alert_group, a joining Alert Quiet without Mentions and a Reopen into acknowledged Loud with the Owner alone. On
// a Route of the Paging profile, a Reopen into firing recorded before reopen is taken off stays Loud and the next one
// is Quiet. With no Loud event listed, a Quiet created still has its ack timeout run from its Publication, its notices
// Quiet, until it is Unclaimed, and a Snooze that runs out records a Quiet snooze_ended: the statuses and timers are
// those of any Route.
func TestIntegrationLoudEvents(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		bob := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAA2", "bob"), "SRAAAAAAAAAAA2"),
			Transport: audit.TransportUI, Permissions: []auth.Permission{groups.PermissionAcknowledge,
				groups.PermissionSnooze}}
		create := func(name, team string, p routing.Policy) routing.Route {
			t.Helper()
			r, err := e.routes.Create(ctx, by, routing.Input{Name: name, GroupKey: []string{"alertname"}, Policy: p,
				Matchers: []routing.Matcher{{Label: "team", Op: "=", Value: team}}})
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		rows := func(id string, kinds ...groups.Kind) string {
			t.Helper()
			page, err := e.groups.Timeline(ctx, id, groups.TimelineFilter{Ascending: true, Limit: 100, Kinds: kinds})
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, x := range page.Entries {
				if x.Event != "" {
					out = append(out, fmt.Sprintf("%s/%s/%s", x.Event, x.Loudness, strings.Join(x.Mentions, ",")))
				}
			}
			return strings.Join(out, " ")
		}
		inTx := func(f func(tx pgx.Tx) (func(context.Context), error)) {
			t.Helper()
			tx, err := e.d.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			after, err := f(tx)
			if err != nil {
				_ = tx.Rollback(ctx)
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if after != nil {
				after(ctx)
			}
		}
		const s1, s2, s3 = "2026-10-07T11:00:00Z", "2026-10-07T12:10:00Z", "2026-10-07T12:20:00Z"
		create("certificates", "certs", routing.Profiles()[1].Policy)
		const ck = `{}:{alertname=\"CertExpiring\"}`
		// The Alerts differ in a label that is no Instance label, so that the second joins as a new Alert rather than a
		// Replacement.
		cert := func(status, startsAt, pod string) string {
			return alert(status, startsAt, "alertname", "CertExpiring", "team", "certs", "pod", pod, "domain",
				pod+".example.org")
		}
		e.process(t, ck, cert("firing", s1, "a"))
		gc := e.groupOf(t, "a")
		e.clock.Advance(time.Minute)
		e.process(t, ck, cert("firing", s1, "a"), cert("firing", s1, "b"))
		if got := rows(gc); got != "created/loud/new_alert_group alerts_added/quiet/" {
			t.Errorf("certificates: %s", got)
		}
		if _, err := e.groups.Acknowledge(ctx, bob, gc); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		e.process(t, ck, cert("resolved", s1, "a"), cert("resolved", s1, "b"))
		e.clock.Advance(2 * time.Minute)
		e.process(t, ck, cert("firing", s2, "a"))
		if got := rows(gc, groups.KindStatus); !strings.HasSuffix(got, "resolved/quiet/ reopened/loud/owner") {
			t.Errorf("a reopen into acknowledged: %s", got)
		}
		// A Route edit applies to the entries recorded after it only.
		databases := create("databases", "db", routing.Profiles()[0].Policy)
		disk := func(status, startsAt string) string {
			return alert(status, startsAt, "alertname", "DiskFull", "team", "db", "pod", "d")
		}
		e.process(t, gk, disk("firing", s1))
		gd := e.groupOf(t, "d")
		// Each cycle resolves the Alert as it fires now and fires it again from a later start.
		cycle := func(from, to string) {
			t.Helper()
			e.clock.Advance(time.Minute)
			e.process(t, gk, disk("resolved", from))
			e.clock.Advance(2 * time.Minute)
			e.process(t, gk, disk("firing", to))
		}
		cycle(s1, s2)
		if _, err := e.d.Pool.Exec(ctx, `UPDATE routes SET loud_events = array_remove(loud_events, 'reopen')
			WHERE id = $1`, databases.ID); err != nil {
			t.Fatal(err)
		}
		cycle(s2, s3)
		if got := rows(gd, groups.KindStatus); got != "created/loud/new_alert_group resolved/quiet/ "+
			"reopened/loud/reopen resolved/quiet/ reopened/quiet/" {
			t.Errorf("databases: %s", got)
		}
		// No Loud event listed: the ack timeout runs from the Publication of a Quiet created until it is Unclaimed, and
		// a Snooze runs out as on any Route, all Quietly.
		if _, err := e.d.Pool.Exec(ctx, `UPDATE routes SET loud_events = '{}' WHERE id = $1`,
			databases.ID); err != nil {
			t.Fatal(err)
		}
		e.process(t, `{}:{alertname=\"Replication\"}`, alert("firing", s1, "alertname", "Replication", "team", "db",
			"pod", "r"))
		gr := e.groupOf(t, "r")
		id := e.groupID(t, gr)
		published := e.clock.Now()
		if err := e.groups.MarkPublished(ctx, id, published, true); err != nil {
			t.Fatal(err)
		}
		e.clock.Set(published.Add(15 * time.Minute))
		inTx(func(tx pgx.Tx) (func(context.Context), error) { return e.groups.FireAckTimeout(ctx, tx, id) })
		e.clock.Set(published.Add(3 * time.Hour))
		inTx(func(tx pgx.Tx) (func(context.Context), error) { return e.groups.FireAckTimeout(ctx, tx, id) })
		if got := rows(gr, groups.KindStatus, groups.KindTimers); got != "created/quiet/ ack_timeout/quiet/ "+
			"notices_missed/quiet/ unclaimed/quiet/" {
			t.Errorf("replication: %s", got)
		}
		if v, err := e.groups.Get(ctx, gr); err != nil || !v.Unclaimed || v.Status != groups.StatusFiring {
			t.Errorf("replication = %+v %v", v, err)
		}
		until := e.clock.Now().Add(time.Hour)
		if _, err := e.groups.Snooze(ctx, bob, gd, groups.SnoozeEnd{Until: &until}); err != nil {
			t.Fatal(err)
		}
		e.clock.Set(until)
		inTx(func(tx pgx.Tx) (func(context.Context), error) { return e.groups.EndSnooze(ctx, tx, e.groupID(t, gd)) })
		if got := rows(gd, groups.KindStatus); !strings.HasSuffix(got, "snoozed/quiet/ snooze_ended/quiet/") {
			t.Errorf("the end of a snooze: %s", got)
		}
	})
}

// TestIntegrationNewAlertsRemoveAck is C-36.FR-6, FR-7, C-36.AC-5 and AC-7 on PostgreSQL: on the Route
// "payments-critical" with new_alerts_remove_ack on, read with its policy by grouping, a new Alert of another service
// joining the Alert Group Alice acknowledged makes it firing without an Owner and records alerts_added of the kind alerts,
// Loud with owner and new_alerts, from acknowledged to firing, Alice as the previous Owner and the reason code
// new_alerts, as the system; nothing goes to the Audit log, the first acknowledgement stays Alice's, the Reminder
// timer goes and the ack timeout starts over at 15 minutes; her next Acknowledge is an acknowledged, not a takeover. A
// critical Alert joining an acknowledged warning Alert Group records the rise that removes the acknowledgement and
// the Quiet alerts_added with urgent_rise_removes_ack on, and alerts_added that removes it with it off; a new Alert of a
// snoozed Alert Group leaves it snoozed.
func TestIntegrationNewAlertsRemoveAck(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		aliceID := e.user(t, "SRAAAAAAAAAAA1", "alice")
		alice := groups.Caller{Actor: audit.User(aliceID, "SRAAAAAAAAAAA1"), Transport: audit.TransportUI,
			Permissions: []auth.Permission{groups.PermissionAcknowledge, groups.PermissionSnooze}}
		p := routing.Profiles()[0].Policy
		p.NewAlertsRemoveAck = true
		r, err := e.routes.Create(ctx, by, routing.Input{Name: "payments-critical", GroupKey: []string{"alertname"},
			Policy: p, Matchers: []routing.Matcher{{Label: "team", Op: "=", Value: "payments"}}})
		if err != nil {
			t.Fatal(err)
		}
		const s1 = "2026-10-07T11:00:00Z"
		pay := func(name, service, severity string) string {
			return alert("firing", s1, "alertname", name, "team", "payments", "service", service, "severity", severity)
		}
		acknowledged := func(name string) (string, int64) {
			t.Helper()
			key := `{}:{alertname=\"` + name + `\"}`
			e.process(t, key, pay(name, "api", "warning"))
			var id string
			if err := e.d.Pool.QueryRow(ctx, `SELECT g.public_id FROM alert_group_alerts m
				JOIN alerts a ON a.id = m.alert_id JOIN alert_groups g ON g.id = m.alert_group_id
				WHERE a.labels->>'alertname' = $1 ORDER BY m.id DESC LIMIT 1`, name).Scan(&id); err != nil {
				t.Fatal(err)
			}
			gid := e.groupID(t, id)
			if err := e.groups.MarkPublished(ctx, gid, e.clock.Now(), true); err != nil {
				t.Fatal(err)
			}
			e.clock.Advance(time.Minute)
			if _, err := e.groups.Acknowledge(ctx, alice, id); err != nil {
				t.Fatal(err)
			}
			e.clock.Advance(time.Minute)
			return id, gid
		}
		ga, id := acknowledged("PaymentsDown")
		removed := e.clock.Now()
		e.process(t, `{}:{alertname=\"PaymentsDown\"}`, pay("PaymentsDown", "api", "warning"),
			pay("PaymentsDown", "web", "warning"))
		v, err := e.groups.Get(ctx, ga)
		if err != nil || v.Status != groups.StatusFiring || v.Owner != nil {
			t.Fatalf("after the new alert = %v %+v", err, v)
		}
		page, err := e.groups.Timeline(ctx, ga, groups.TimelineFilter{Ascending: true, Limit: 100,
			Kinds: []groups.Kind{groups.KindAlerts}})
		if err != nil {
			t.Fatal(err)
		}
		x := page.Entries[len(page.Entries)-1]
		if x.Event != string(groups.EventAlertsAdded) || x.Kind != groups.KindAlerts || x.Loudness != groups.Loud ||
			!slices.Equal(x.Mentions, []string{"owner", "new_alerts"}) || x.From != groups.StatusAcknowledged ||
			x.To != groups.StatusFiring || x.PreviousOwner == nil || x.PreviousOwner.PublicID != "SRAAAAAAAAAAA1" ||
			x.ReasonCode != groups.ReasonCodeNewAlerts || x.Actor.Kind != "system" || x.Actor.Transport != "system" {
			t.Errorf("the removal %+v", x)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND first_acknowledged_by_user_id = $2
			AND owner_user_id IS NULL AND acknowledged_at IS NULL AND ack_timeout_started_at = $3`, id, aliceID,
			removed); n != 1 {
			t.Error("the first acknowledgement, the owner or the ack timeout is wrong")
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE alert_group_id = $1 AND kind = 'ack_timeout'
			AND notice_number = 1 AND deadline = $2`, id, removed.Add(15*time.Minute)) +
			e.count(t, `SELECT count(*) FROM timers WHERE alert_group_id = $1 AND kind = 'reminder'`, id); n != 1 {
			t.Error("the ack timeout did not start over, or a reminder timer is left")
		}
		if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action LIKE 'alert_group.%'`); n != 1 {
			t.Errorf("%d audit entries, want the acknowledgement alone", n)
		}
		e.clock.Advance(time.Minute)
		if _, err := e.groups.Acknowledge(ctx, alice, ga); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND event = 'takeover'`,
			id) + e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND event = 'acknowledged'`,
			id); n != 2 {
			t.Errorf("acknowledged again: %d acknowledged and takeover entries, want 2 acknowledged", n)
		}

		// The rise to Urgent is checked first.
		lines := func(id string) []string {
			t.Helper()
			page, err := e.groups.Timeline(ctx, id, groups.TimelineFilter{Ascending: true, Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, x := range page.Entries {
				if x.Event == string(groups.EventAlertsAdded) || x.Event == string(groups.EventUrgencyRaised) {
					out = append(out, fmt.Sprintf("%s/%s/%s>%s", x.Event, x.Loudness, x.From, x.To))
				}
			}
			return out
		}
		gr, _ := acknowledged("PaymentsLatency")
		e.process(t, `{}:{alertname=\"PaymentsLatency\"}`, pay("PaymentsLatency", "api", "warning"),
			pay("PaymentsLatency", "web", "critical"))
		if got, want := lines(gr), []string{"alerts_added/quiet/>",
			"urgency_raised/loud/acknowledged>firing"}; !slices.Equal(got, want) {
			t.Errorf("urgent_rise_removes_ack on: %v, want %v", got, want)
		}
		if _, err := e.d.Pool.Exec(ctx, `UPDATE routes SET urgent_rise_removes_ack = false WHERE id = $1`,
			r.ID); err != nil {
			t.Fatal(err)
		}
		go2, _ := acknowledged("PaymentsErrors")
		e.process(t, `{}:{alertname=\"PaymentsErrors\"}`, pay("PaymentsErrors", "api", "warning"),
			pay("PaymentsErrors", "web", "critical"))
		if got, want := lines(go2), []string{"alerts_added/loud/acknowledged>firing",
			"urgency_raised/quiet/firing>firing"}; !slices.Equal(got, want) {
			t.Errorf("urgent_rise_removes_ack off: %v, want %v", got, want)
		}

		// A snoozed Alert Group keeps its Snooze.
		gs, _ := acknowledged("PaymentsQueue")
		until := e.clock.Now().Add(time.Hour)
		if _, err := e.groups.Snooze(ctx, alice, gs, groups.SnoozeEnd{Until: &until}); err != nil {
			t.Fatal(err)
		}
		e.process(t, `{}:{alertname=\"PaymentsQueue\"}`, pay("PaymentsQueue", "api", "warning"),
			pay("PaymentsQueue", "web", "warning"))
		if v, err := e.groups.Get(ctx, gs); err != nil || v.Status != groups.StatusSnoozed {
			t.Errorf("snoozed = %v %+v", err, v)
		}
	})
}

// routeTarget is where the Pages of TestIntegrationPagesOutsideWorkingHours go: one Destination of the Route, where
// everyone has an Account link, except for a Page of carol, which finds none.
type routeTarget struct{ carol int64 }

func (r routeTarget) PageTargets(_ context.Context, _ groups.DBTX, _ *groups.Group, req groups.PageRequest) (
	[]groups.PageTarget, error) {
	if slices.Contains(req.People, r.carol) {
		return nil, nil
	}
	return []groups.PageTarget{{DestinationID: 1, Type: "mattermost", Source: groups.PageSourceRoute,
		Linked: req.People}}, nil
}

// TestIntegrationPagesOutsideWorkingHours is C-40.FR-6 on PostgreSQL for the write of groups: a Page of people, a Page
// of a Team and a Page of people without a Destination, which ends at once, keep whether escalation made them outside
// Working hours, true or false and never null, and a Page written before migration 0061 keeps null.
func TestIntegrationPagesOutsideWorkingHours(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname")
		e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull", "team", "db", "pod", "a"))
		var group, team int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM alert_groups WHERE public_id = $1`,
			e.groupOf(t, "a")).Scan(&group); err != nil {
			t.Fatal(err)
		}
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			VALUES ($1, 'TMAAAAAAAAAAP1', 'Payments', 'payments', $2, $2) RETURNING id`, e.orgID, t0).Scan(
			&team); err != nil {
			t.Fatal(err)
		}
		bob, carol := e.user(t, "SRAAAAAAAAAAB1", "bob"), e.user(t, "SRAAAAAAAAAAC1", "carol")
		e.groups.SetPageTargets(routeTarget{carol: carol})
		route := []groups.PageSource{{Kind: groups.PageSourceRoute}}
		step := func(n int) groups.ChainEntry { return groups.ChainEntry{Step: n} }
		pages := []groups.StepPage{
			{ChainEntry: step(1), Sources: route, People: []int64{bob}, Importance: "important",
				OutsideWorkingHours: true},
			{ChainEntry: step(2), Sources: route, People: []int64{bob}, Importance: "normal"},
			{ChainEntry: step(3), Sources: route, Team: team, OutsideWorkingHours: true},
			{ChainEntry: step(4), Sources: route, Team: team},
			{ChainEntry: step(5), Sources: route, People: []int64{carol}, Importance: "normal",
				OutsideWorkingHours: true},
		}
		for i := range pages {
			pages[i].Seq = i
		}
		var after func(context.Context)
		if err := pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
			var err error
			after, err = e.groups.ChainStep(ctx, tx, group, func(context.Context, *groups.Group) (
				groups.ChainProgress, error) {
				return groups.ChainProgress{Pages: pages}, nil
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if after != nil {
			after(ctx)
		}
		var got string
		if err := e.d.Pool.QueryRow(ctx, `SELECT string_agg(step_number || ':' || state || ':'
			|| coalesce(outside_working_hours::text, 'null'), ' ' ORDER BY id) FROM pages WHERE alert_group_id = $1`,
			group).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if want := "1:pending:true 2:pending:false 3:pending:true 4:pending:false 5:not_delivered:true"; got != want {
			t.Errorf("the pages %s, want %s", got, want)
		}
		// A Page written as an earlier binary writes it, without the column, keeps null.
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO pages (org_id, alert_group_id, step_number, kind, importance,
			state, created_at) VALUES ($1, $2, 6, 'mention', 'normal', 'pending', $3)`, e.orgID, group,
			t0); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM pages WHERE outside_working_hours IS NULL AND step_number = 6`); n != 1 {
			t.Errorf("%d pages of an earlier binary with null", n)
		}
	})
}

// TestIntegrationKeptBack is C-34.FR-7, FR-8, FR-10, FR-13, C-34.AC-8 and C-34.AC-11 through Snapshot processing on
// PostgreSQL, with the Maintenance windows wired into the dispatcher as internal/runtime wires them: during a window on
// payments, an Alert Group of payments alone is created kept back — created, team_joined, then a Quiet
// maintenance_started naming the window, counted in the window's kept_back_count and selected by the filter kept_back
// — while one with Alerts of payments and analytics is not; an Alert of analytics joining the first releases it with a
// Loud maintenance_ended, cause team_joined, naming analytics. While another is kept back, an Alert joins it, a Snooze
// ends with snooze_ended, Acknowledge and the system's resolve change it, each in the Timeline, and it stays kept back.
func TestIntegrationKeptBack(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		ts := e.teamsOf()
		if _, err := ts.Create(ctx, teamsBy, teams.Input{Name: "Payments", Slug: "payments"}); err != nil {
			t.Fatal(err)
		}
		analytics, err := ts.Create(ctx, teamsBy, teams.Input{Name: "Analytics", Slug: "analytics"})
		if err != nil {
			t.Fatal(err)
		}
		windows := maintenance.New(maintenance.Config{OrgID: e.orgID, Store: maintenance.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), e.clock), Business: e.clock})
		e.groups.SetKeepBack(windows)
		e.route(t, "payments", "payments", "alertname")
		perms := []auth.Permission{groups.PermissionAcknowledge, groups.PermissionResolve, groups.PermissionSnooze}
		alice := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAA1", "alice"), "SRAAAAAAAAAAA1"),
			Transport: audit.TransportUI, Permissions: perms}
		var teamID string
		if err := e.d.Pool.QueryRow(ctx, `SELECT public_id FROM teams WHERE slug = 'payments'`).Scan(&teamID); err != nil {
			t.Fatal(err)
		}
		w, err := windows.Create(ctx, maintenance.Requester{Actor: alice.Actor, Transport: audit.TransportAPI},
			maintenance.Input{Object: maintenance.ObjectInput{Type: maintenance.ObjectTeam, ID: teamID},
				Start: e.clock.Now(), End: e.clock.Now().Add(30 * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		const s1 = "2026-10-07T11:00:00Z"
		firing := func(name, pod, team string) string {
			return alert("firing", s1, "alertname", name, "team", "payments", "pod", pod, "muster_team", team)
		}
		e.process(t, `{}:{alertname=\"PaymentsAPIDown\"}`, firing("PaymentsAPIDown", "p1", "payments"))
		e.process(t, `{}:{alertname=\"KubePodCrashLooping\"}`, firing("KubePodCrashLooping", "k1", "payments"),
			firing("KubePodCrashLooping", "k2", "analytics"))
		g, shared := e.groupOf(t, "p1"), e.groupOf(t, "k1")
		system := func(id string) []string {
			t.Helper()
			var out []string
			page, err := e.groups.Timeline(ctx, id, groups.TimelineFilter{Ascending: true, Limit: 100,
				Kinds: []groups.Kind{groups.KindSystem}})
			if err != nil {
				t.Fatal(err)
			}
			for _, x := range page.Entries {
				s := x.Event + "/" + string(x.Loudness)
				if x.Cause != nil {
					s += "/" + *x.Cause
				}
				if x.Window != nil {
					s += "/" + x.Window.PublicID
				}
				if x.Team != nil {
					s += "/" + x.Team.Slug
				}
				out = append(out, s)
			}
			return out
		}
		if got := e.events(t, g); !slices.Equal(got, []string{"created", "team_joined", "maintenance_started"}) {
			t.Errorf("events %v", got)
		}
		if got := system(g); !slices.Equal(got, []string{"maintenance_started/quiet/" + w.PublicID}) {
			t.Errorf("system entries %v", got)
		}
		if v, err := e.groups.Get(ctx, g); err != nil || !v.KeptBack || len(v.MaintenanceWindows) != 1 ||
			v.MaintenanceWindows[0].PublicID != w.PublicID {
			t.Errorf("read %+v, %v", v.MaintenanceWindows, err)
		}
		if v, err := e.groups.Get(ctx, shared); err != nil || v.KeptBack || len(system(shared)) != 0 {
			t.Errorf("payments and analytics: kept back %v, %v", v.KeptBack, err)
		}
		if got, err := windows.Get(ctx, w.PublicID); err != nil || got.KeptBackCount != 1 {
			t.Errorf("kept_back_count %d, %v", got.KeptBackCount, err)
		}
		yes := true
		page, err := e.groups.List(ctx, groups.ListRequest{Filter: groups.Filter{KeptBack: &yes}, Limit: 10})
		if err != nil || len(page.Groups) != 1 || page.Groups[0].PublicID != g {
			t.Errorf("kept_back=true listed %d, %v", len(page.Groups), err)
		}

		// An Alert of analytics joins: released, naming analytics.
		e.clock.Advance(time.Minute)
		e.process(t, `{}:{alertname=\"PaymentsAPIDown\"}`, firing("PaymentsAPIDown", "p1", "payments"),
			firing("PaymentsAPIDown", "p2", "analytics"))
		if got := system(g); !slices.Equal(got, []string{"maintenance_started/quiet/" + w.PublicID,
			"maintenance_ended/loud/team_joined/" + w.PublicID + "/" + analytics.Slug}) {
			t.Errorf("after analytics joined: %v", got)
		}
		if v, err := e.groups.Get(ctx, g); err != nil || v.KeptBack || len(v.MaintenanceWindows) != 0 {
			t.Errorf("released: %+v, %v", v, err)
		}
		if got, err := windows.Get(ctx, w.PublicID); err != nil || got.KeptBackCount != 0 {
			t.Errorf("kept_back_count after the release %d, %v", got.KeptBackCount, err)
		}

		// While kept back, everything goes on.
		e.process(t, `{}:{alertname=\"LedgerLag\"}`, firing("LedgerLag", "l1", "payments"))
		k := e.groupOf(t, "l1")
		until := e.clock.Now().Add(5 * time.Minute)
		if _, err := e.groups.Snooze(ctx, alice, k, groups.SnoozeEnd{Until: &until}); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		// The second Alert differs by a label that is not an Instance label: it is added, not a Replacement.
		second := alert("firing", s1, "alertname", "LedgerLag", "team", "payments", "pod", "l2", "muster_team",
			"payments", "shard", "2")
		e.process(t, `{}:{alertname=\"LedgerLag\"}`, firing("LedgerLag", "l1", "payments"), second)
		e.clock.Advance(5 * time.Minute)
		if _, err := e.groups.EndSnooze(ctx, e.d.Pool, e.groupID(t, k)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.groups.Acknowledge(ctx, alice, k); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		e.process(t, `{}:{alertname=\"LedgerLag\"}`, alert("resolved", s1, "alertname", "LedgerLag", "team",
			"payments", "pod", "l1", "muster_team", "payments"), alert("resolved", s1, "alertname", "LedgerLag", "team",
			"payments", "pod", "l2", "muster_team", "payments", "shard", "2"))
		want := []string{"created", "team_joined", "maintenance_started", "snoozed", "alerts_added", "snooze_ended",
			"acknowledged", "resolved"}
		if got := e.events(t, k); !slices.Equal(got, want) {
			t.Errorf("kept back throughout: %v, want %v", got, want)
		}
		if v, err := e.groups.Get(ctx, k); err != nil || !v.KeptBack || v.Status != groups.StatusResolved {
			t.Errorf("after it resolved: kept back %v, status %s, %v", v.KeptBack, v.Status, err)
		}
	})
}

// TestIntegrationKeptBackInternalAlerts is C-34.FR-6, FR-8 and FR-22 through Snapshot processing on PostgreSQL, with
// the Maintenance windows wired into the dispatcher: during a window on the Integration lab, an Alert Group of the
// built-in "Muster" Integration whose MusterHeartbeatLost names lab by its integration label is created kept back;
// the MusterHeartbeatLost of the Integration other, in no window, joining it comes from the built-in Integration as
// the first did, so the Alert Group's Integrations stay the same, and still releases it with a Loud maintenance_ended,
// cause integration_joined, naming the window.
func TestIntegrationKeptBackInternalAlerts(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		windows := maintenance.New(maintenance.Config{OrgID: e.orgID, Store: maintenance.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), e.clock), Business: e.clock})
		e.groups.SetKeepBack(windows)
		e.route(t, "muster", "muster", "alertname")
		other, err := e.ints.Create(ctx, integrations.Requester{Actor: audit.System, Transport: audit.TransportSystem},
			integrations.Input{Name: "other", ConnectionMode: "webhook_only", DuplicateWindowSeconds: 45})
		if err != nil {
			t.Fatal(err)
		}
		var lab string
		var builtin int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT (SELECT public_id FROM integrations WHERE id = $1),
			(SELECT id FROM integrations WHERE org_id = $2 AND builtin)`, e.intID, e.orgID).Scan(&lab,
			&builtin); err != nil {
			t.Fatal(err)
		}
		alice := audit.User(e.user(t, "SRAAAAAAAAAAA1", "alice"), "SRAAAAAAAAAAA1")
		w, err := windows.Create(ctx, maintenance.Requester{Actor: alice, Transport: audit.TransportAPI},
			maintenance.Input{Object: maintenance.ObjectInput{Type: maintenance.ObjectIntegration, ID: lab},
				Start: e.clock.Now(), End: e.clock.Now().Add(30 * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		const s1, key = "2026-10-07T11:00:00Z", `{}:{alertname=\"MusterHeartbeatLost\"}`
		lost := func(integration, pod string) string {
			return alert("firing", s1, "alertname", "MusterHeartbeatLost", "team", "muster", "integration",
				integration, "pod", pod)
		}
		internal := func(alerts ...string) {
			t.Helper()
			if err := e.snapshotOf(t, e.sink, builtin, key, alerts...); err != nil {
				t.Fatal(err)
			}
		}
		system := func(id string) []string {
			t.Helper()
			page, err := e.groups.Timeline(ctx, id, groups.TimelineFilter{Ascending: true, Limit: 100,
				Kinds: []groups.Kind{groups.KindSystem}})
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, x := range page.Entries {
				s := x.Event + "/" + string(x.Loudness)
				if x.Cause != nil {
					s += "/" + *x.Cause
				}
				if x.Window != nil {
					s += "/" + x.Window.PublicID
				}
				out = append(out, s)
			}
			return out
		}
		internal(lost(lab, "h1"))
		g := e.groupOf(t, "h1")
		if v, err := e.groups.Get(ctx, g); err != nil || !v.KeptBack || !slices.Equal(system(g),
			[]string{"maintenance_started/quiet/" + w.PublicID}) {
			t.Fatalf("the Internal alert of lab: kept back %v, %v, %v", v.KeptBack, system(g), err)
		}
		e.clock.Advance(time.Minute)
		internal(lost(lab, "h1"), lost(other.PublicID, "h2"))
		if e.groupOf(t, "h2") != g {
			t.Fatalf("the Internal alert of other joined %s, not %s", e.groupOf(t, "h2"), g)
		}
		if got := system(g); !slices.Equal(got, []string{"maintenance_started/quiet/" + w.PublicID,
			"maintenance_ended/loud/integration_joined/" + w.PublicID}) {
			t.Errorf("after other's Internal alert joined: %v", got)
		}
		if v, err := e.groups.Get(ctx, g); err != nil || v.KeptBack || len(v.MaintenanceWindows) != 0 ||
			len(v.Integrations) != 1 {
			t.Errorf("released: kept back %v, windows %v, integrations %v, %v", v.KeptBack, v.MaintenanceWindows,
				v.Integrations, err)
		}
	})
}

// windowsEnv is an env with the Maintenance windows wired as internal/runtime wires them: the decision of the
// dispatcher, the handlers of the windows' timers and the effects of the update worker, which log to lines.
type windowsEnv struct {
	*env
	windows *maintenance.Service
	effects groups.WindowEffects
	lines   *lockedWriter
	logger  *logging.Logger
	by      maintenance.Requester
}

func (e *env) withWindows(t *testing.T) *windowsEnv {
	t.Helper()
	lines := &lockedWriter{}
	logger := logging.New(lines, logging.LevelInfo)
	w := &windowsEnv{env: e, lines: lines, logger: logger,
		windows: maintenance.New(maintenance.Config{OrgID: e.orgID, Store: maintenance.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logger, e.clock), Business: e.clock}),
		by: maintenance.Requester{Actor: audit.User(e.user(t, "SRAAAAAAAAAAA1", "alice"), "SRAAAAAAAAAAA1"),
			Transport: audit.TransportAPI}}
	w.effects = maintenance.NewEffects(w.windows, logger)
	e.groups.SetKeepBack(w.windows)
	return w
}

// open opens a window on the object of objectType, objectID, from start to end, letting Urgent Alert Groups through
// when urgent.
func (w *windowsEnv) open(t *testing.T, objectType, objectID string, start, end time.Time,
	urgent bool) maintenance.Window {
	t.Helper()
	win, err := w.windows.Create(t.Context(), w.by, maintenance.Input{Object: maintenance.ObjectInput{Type: objectType,
		ID: objectID}, Start: start, End: end, UrgentPasses: &urgent})
	if err != nil {
		t.Fatal(err)
	}
	return win
}

// fire fires the due timers of the windows' starts and ends, as the timer worker of any replica does.
func (w *windowsEnv) fire(t *testing.T) {
	t.Helper()
	tw := &timers.Worker{Store: timers.NewStore(w.d.Pool), Lease: db.Lease{Owner: "timers", Duration: timers.Lease,
		Clocks: clock.Clocks{Business: w.clock, Real: clock.Real{}}},
		Organizations: func(context.Context) ([]int64, error) { return []int64{w.orgID}, nil }, Log: w.logger,
		Handlers: map[string]timers.Handler{maintenance.TimerStart: w.windows.FireStart,
			maintenance.TimerEnd: w.windows.FireEnd}}
	if _, err := tw.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// worker is the update worker of the replica owner, which walks the rows of the windows' moments two Alert Groups a
// batch through fx.
func (w *windowsEnv) worker(owner string, fx groups.WindowEffects) *groups.UpdateWorker {
	return &groups.UpdateWorker{Service: w.groups, Batch: 2, Log: w.logger, Windows: fx,
		Lease: db.Lease{Owner: owner, Duration: groups.UpdateLease, Clocks: clock.Clocks{Business: w.clock,
			Real: clock.Real{}}}}
}

// walk runs a round of the update worker of a replica, two Alert Groups a batch, and fails on a batch that failed.
func (w *windowsEnv) walk(t *testing.T) {
	t.Helper()
	if _, err := w.worker("r1", w.effects).Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(w.lines.String(), `"event":"open_group_update_failed"`) {
		t.Fatalf("a batch failed: %s", w.lines.String())
	}
}

func (w *lockedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// system are the maintenance_started and maintenance_ended entries of the Alert Group id, as
// event/loudness/cause/window.
func (w *windowsEnv) system(t *testing.T, id string) []string {
	t.Helper()
	page, err := w.groups.Timeline(t.Context(), id, groups.TimelineFilter{Ascending: true, Limit: 100,
		Kinds: []groups.Kind{groups.KindSystem}})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range page.Entries {
		if x.Event != string(groups.EventMaintenanceStarted) && x.Event != string(groups.EventMaintenanceEnded) {
			continue
		}
		s := x.Event + "/" + string(x.Loudness) + "/"
		if x.Cause != nil {
			s += *x.Cause
		}
		if x.Window != nil {
			s += "/" + x.Window.PublicID
		}
		out = append(out, s)
	}
	return out
}

// keptBy are the public_ids of the windows that keep the Alert Group id back, none when it is not kept back.
func (w *windowsEnv) keptBy(t *testing.T, id string) []string {
	t.Helper()
	v, err := w.groups.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, m := range v.MaintenanceWindows {
		out = append(out, m.PublicID)
	}
	if v.KeptBack != (len(out) > 0) {
		t.Errorf("%s: kept back %v by %v", id, v.KeptBack, out)
	}
	return out
}

// logged are the lines of the event that name the window.
func (w *windowsEnv) logged(event, window string) []string {
	var out []string
	for _, l := range strings.Split(w.lines.String(), "\n") {
		if strings.Contains(l, `"event":"`+event+`"`) && strings.Contains(l, `"window":"`+window+`"`) {
			out = append(out, l)
		}
	}
	return out
}

// TestIntegrationWindowMoments is C-34.FR-5, FR-8, FR-9, FR-13, FR-16, FR-22, C-34.AC-4, C-34.AC-9, C-34.AC-12 and
// C-34.AC-17 on PostgreSQL, through the timers of the windows and the batches of their work rows: the start of a
// window on a Route keeps back its open Alert Groups, published or not, each with a Quiet maintenance_started naming
// it, counted by the Route and logged once with the count; a second window that starts later gains them without an
// entry; closing the first early leaves them kept back by the second, naming it alone; at the end of the second each is
// released with window_ended, Loud while it fires and nobody owns it, Quiet once its Alerts resolved, and the end is
// logged once with the count. A window closed after the Alerts of its Alert Group resolved releases it Quietly with
// window_closed. A new window keeps back Urgent Alert Groups unless it lets them through; urgent_passes turned on
// releases them at once with window_changed, which logs nothing, while one that is not Urgent stays; urgent_passes
// turned off again and an extended end take back nothing.
func TestIntegrationWindowMoments(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		w := e.withWindows(t)
		const s1 = "2026-10-07T11:00:00Z"
		fire := func(team, name, status, severity string) string {
			t.Helper()
			e.process(t, `{}:{alertname=\"`+name+`\"}`, alert(status, s1, "alertname", name, "team", team, "pod", name,
				"severity", severity))
			return e.groupOf(t, name)
		}
		minutes := func(n int) time.Time { return e.clock.Now().Add(time.Duration(n) * time.Minute) }
		pay := e.route(t, "pay", "payments", "alertname")
		g1, g2, g3 := fire("payments", "A1", "firing", "warning"), fire("payments", "A2", "firing", "warning"),
			fire("payments", "A3", "firing", "warning")
		if _, err := e.d.Pool.Exec(ctx, `UPDATE alert_groups SET first_published_at = $1 WHERE public_id = $2`,
			e.clock.Now(), g1); err != nil {
			t.Fatal(err)
		}
		before := metrics.MaintenanceKeptBack.With(pay.PublicID).Get()
		w1 := w.open(t, maintenance.ObjectRoute, pay.PublicID, e.clock.Now(), minutes(30), false)
		w.fire(t)
		w.walk(t)
		for _, g := range []string{g1, g2, g3} {
			if got := w.system(t, g); !slices.Equal(got, []string{"maintenance_started/quiet//" + w1.PublicID}) ||
				!slices.Equal(w.keptBy(t, g), []string{w1.PublicID}) {
				t.Errorf("%s at the start: %v", g, got)
			}
		}
		if n := metrics.MaintenanceKeptBack.With(pay.PublicID).Get() - before; n != 3 {
			t.Errorf("counted %d at the start", n)
		}
		if got := w.logged("maintenance_window_started", w1.PublicID); len(got) != 1 ||
			!strings.Contains(got[0], `"object_type":"route","object":"`+pay.PublicID+`","affected_count":3`) {
			t.Errorf("logged %v", got)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 0 {
			t.Errorf("%d rows left after the start", n)
		}

		// A second window of the Route starts later: each Alert Group gains it without an entry.
		e.clock.Advance(time.Minute)
		w2 := w.open(t, maintenance.ObjectRoute, pay.PublicID, e.clock.Now(), minutes(60), false)
		w.fire(t)
		w.walk(t)
		for _, g := range []string{g1, g2, g3} {
			if got := w.system(t, g); len(got) != 1 || !slices.Equal(w.keptBy(t, g),
				[]string{w1.PublicID, w2.PublicID}) {
				t.Errorf("%s after the second start: %v", g, got)
			}
		}
		if got := w.logged("maintenance_window_started", w2.PublicID); len(got) != 1 ||
			!strings.Contains(got[0], `"affected_count":0`) {
			t.Errorf("logged %v", got)
		}

		// The first closes early: the second still keeps them back, naming it alone.
		e.clock.Advance(time.Minute)
		if _, err := w.windows.End(ctx, w.by, w1.PublicID); err != nil {
			t.Fatal(err)
		}
		w.walk(t)
		for _, g := range []string{g1, g2, g3} {
			if got := w.system(t, g); len(got) != 1 || !slices.Equal(w.keptBy(t, g), []string{w2.PublicID}) {
				t.Errorf("%s after the early close: %v", g, got)
			}
		}
		if got := w.logged("maintenance_window_ended", w1.PublicID); len(got) != 1 ||
			!strings.Contains(got[0], `"cause":"window_closed","affected_count":0`) {
			t.Errorf("logged %v", got)
		}

		// The Alerts of g3 resolve while it is kept back; then the second window ends.
		fire("payments", "A3", "resolved", "warning")
		e.clock.Advance(time.Hour)
		w.fire(t)
		w.walk(t)
		for g, loud := range map[string]string{g1: "loud", g2: "loud", g3: "quiet"} {
			want := []string{"maintenance_started/quiet//" + w1.PublicID,
				"maintenance_ended/" + loud + "/window_ended/" + w2.PublicID}
			if got := w.system(t, g); !slices.Equal(got, want) || len(w.keptBy(t, g)) != 0 {
				t.Errorf("%s at the end: %v, want %v", g, got, want)
			}
		}
		if got := w.logged("maintenance_window_ended", w2.PublicID); len(got) != 1 ||
			!strings.Contains(got[0], `"cause":"window_ended","affected_count":3`) {
			t.Errorf("logged %v", got)
		}
		if n := e.count(t, `SELECT (SELECT count(*) FROM open_group_updates)
			+ (SELECT count(*) FROM alert_group_maintenance_windows)`); n != 0 {
			t.Errorf("%d rows left after the end", n)
		}

		// C-34.AC-4: the window is closed early after the Alerts of its Alert Group resolved.
		ops := e.route(t, "ops", "ops", "alertname")
		g4 := fire("ops", "B1", "firing", "warning")
		w3 := w.open(t, maintenance.ObjectRoute, ops.PublicID, e.clock.Now(), minutes(30), false)
		w.fire(t)
		w.walk(t)
		fire("ops", "B1", "resolved", "warning")
		e.clock.Advance(time.Minute)
		if _, err := w.windows.End(ctx, w.by, w3.PublicID); err != nil {
			t.Fatal(err)
		}
		w.walk(t)
		if got := w.system(t, g4); !slices.Equal(got, []string{"maintenance_started/quiet//" + w3.PublicID,
			"maintenance_ended/quiet/window_closed/" + w3.PublicID}) {
			t.Errorf("closed after the alerts resolved: %v", got)
		}

		// C-34.AC-12: a new window keeps back an Urgent Alert Group unless it lets them through; urgent_passes turned
		// on releases it at once.
		dbr := e.route(t, "databases", "db", "alertname")
		cache := e.route(t, "cache", "cache", "alertname")
		urgent, warning := fire("db", "C1", "firing", "critical"), fire("db", "C2", "firing", "warning")
		passed := fire("cache", "C3", "firing", "critical")
		w4 := w.open(t, maintenance.ObjectRoute, dbr.PublicID, e.clock.Now(), minutes(30), false)
		w.open(t, maintenance.ObjectRoute, cache.PublicID, e.clock.Now(), minutes(30), true)
		w.fire(t)
		w.walk(t)
		if len(w.keptBy(t, urgent)) != 1 || len(w.keptBy(t, warning)) != 1 || len(w.keptBy(t, passed)) != 0 {
			t.Errorf("the urgent one, the warning one and the one let through: %v %v %v", w.keptBy(t, urgent),
				w.keptBy(t, warning), w.keptBy(t, passed))
		}
		yes, no := true, false
		change := func(urgentPasses *bool, end time.Time) {
			t.Helper()
			cur, err := w.windows.Get(ctx, w4.PublicID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.windows.Update(ctx, w.by, w4.PublicID, nil, maintenance.Input{
				Object: maintenance.ObjectInput{Type: maintenance.ObjectRoute, ID: dbr.PublicID}, Start: cur.Start,
				End: end, UrgentPasses: urgentPasses}); err != nil {
				t.Fatal(err)
			}
		}
		e.clock.Advance(time.Minute)
		change(&yes, w4.End)
		w.walk(t)
		if got := w.system(t, urgent); !slices.Equal(got, []string{"maintenance_started/quiet//" + w4.PublicID,
			"maintenance_ended/loud/window_changed/" + w4.PublicID}) || len(w.keptBy(t, warning)) != 1 {
			t.Errorf("urgent_passes turned on: %v, the warning one %v", got, w.keptBy(t, warning))
		}
		if got := w.logged("maintenance_window_ended", w4.PublicID); len(got) != 0 {
			t.Errorf("a change logged %v", got)
		}
		e.clock.Advance(time.Minute)
		change(&no, w4.End.Add(time.Hour))
		w.walk(t)
		if got := w.system(t, urgent); len(got) != 2 || len(w.keptBy(t, urgent)) != 0 ||
			e.count(t, `SELECT count(*) FROM open_group_updates`) != 0 {
			t.Errorf("urgent_passes turned off again and the end extended took it back: %v", got)
		}
	})
}

// TestIntegrationKeptBackTimers is C-34.FR-14, FR-15, FR-18, FR-19, C-34.AC-10 and C-17.FR-1, FR-5 as revised on
// PostgreSQL, through the timers and the batches of a window's work rows: the start of a window on the Route keeps back
// a published, firing Alert Group that is Unclaimed, whose ack timeout stops — its timer deleted and
// ack_timeout_started_at cleared — while it stays Unclaimed, and an acknowledged one, whose Reminder due during the
// window records nothing, counts in reminders_sent and moves its timer by the schedule, with no unanswered Reminder; at
// the early close of the window the firing one starts its ack timeout over, one first interval later, no longer
// Unclaimed, and the acknowledged one gets its next Reminder as scheduled, still acknowledged with auto-unacknowledge on.
func TestIntegrationKeptBackTimers(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		w := e.withWindows(t)
		r := e.route(t, "db", "db", "pod")
		if _, err := e.d.Pool.Exec(ctx, `UPDATE routes SET reminders_enabled = true, auto_unacknowledge = true,
			reminders_first_interval_seconds = 14400, reminders_cap_seconds = 86400 WHERE public_id = $1`,
			r.PublicID); err != nil {
			t.Fatal(err)
		}
		e.groups.SetReminderReached(func(context.Context, groups.DBTX, int64, int64) (bool, error) { return true, nil })
		bob := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAA2", "bob"), "SRAAAAAAAAAAA2"),
			Transport: audit.TransportUI, Permissions: []auth.Permission{groups.PermissionAcknowledge}}
		e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull", "team", "db", "pod", "a"),
			alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull", "team", "db", "pod", "b"))
		ga, gb := e.groupOf(t, "a"), e.groupOf(t, "b")
		start := e.clock.Now()
		for _, g := range []string{ga, gb} {
			if err := e.groups.MarkPublished(ctx, e.groupID(t, g), start, true); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.groups.Acknowledge(ctx, bob, gb); err != nil {
			t.Fatal(err)
		}
		tw := &timers.Worker{Store: timers.NewStore(e.d.Pool),
			Lease: db.Lease{Owner: "a", Duration: timers.Lease, Clocks: clock.Clocks{Business: e.clock,
				Real: clock.Real{}}},
			Organizations: func(context.Context) ([]int64, error) { return []int64{e.orgID}, nil },
			Log:           logging.New(&bytes.Buffer{}, logging.LevelInfo),
			Handlers: map[string]timers.Handler{
				groups.TimerReminder: func(ctx context.Context, tx timersdb.DBTX, _ int64, tm timers.Timer) (
					func(context.Context), error) {
					return e.groups.FireReminder(ctx, tx, *tm.AlertGroupID, tm.Deadline)
				},
				groups.TimerAckTimeout: func(ctx context.Context, tx timersdb.DBTX, _ int64, tm timers.Timer) (
					func(context.Context), error) {
					return e.groups.FireAckTimeout(ctx, tx, *tm.AlertGroupID)
				}}}
		at := func(d time.Duration) {
			t.Helper()
			e.clock.Set(start.Add(d))
			if _, err := tw.Round(ctx); err != nil {
				t.Fatal(err)
			}
		}
		for _, d := range []time.Duration{15 * time.Minute, 45 * time.Minute, 105 * time.Minute, 4 * time.Hour} {
			at(d)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1 AND unclaimed`, ga) +
			e.count(t, `SELECT count(*) FROM timeline_entries te JOIN alert_groups g ON g.id = te.alert_group_id
				WHERE g.public_id = $1 AND te.event = 'reminder'`, gb); n != 2 {
			t.Fatalf("before the window: %d", n)
		}
		at(5 * time.Hour)
		win := w.open(t, maintenance.ObjectRoute, r.PublicID, e.clock.Now(), start.Add(24*time.Hour), false)
		w.fire(t)
		w.walk(t)
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1 AND kept_back AND unclaimed
			AND ack_timeout_started_at IS NULL AND ack_timeout_notices_sent = 0`, ga) +
			e.count(t, `SELECT count(*) FROM timers t JOIN alert_groups g ON g.id = t.alert_group_id
				WHERE g.public_id = $1 AND t.kind = 'ack_timeout'`, ga); n != 1 {
			t.Errorf("kept back: the ack timeout of the firing one, %d", n)
		}
		at(12 * time.Hour)
		if n := e.count(t, `SELECT count(*) FROM alert_groups g JOIN timers t ON t.alert_group_id = g.id
			WHERE g.public_id = $1 AND g.kept_back AND g.status = 'acknowledged' AND g.reminders_sent = 2
			  AND g.reminders_unanswered = 0 AND t.kind = 'reminder' AND t.notice_number = 3 AND t.deadline = $2`, gb,
			start.Add(28*time.Hour)); n != 1 {
			t.Errorf("the reminder due while kept back: %d", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries te JOIN alert_groups g ON g.id = te.alert_group_id
			WHERE g.public_id = $1 AND te.event IN ('reminder', 'notices_missed', 'auto_unacknowledged')`, gb); n != 1 {
			t.Errorf("%d reminders while kept back", n)
		}
		at(20 * time.Hour)
		if _, err := w.windows.End(ctx, w.by, win.PublicID); err != nil {
			t.Fatal(err)
		}
		w.walk(t)
		if n := e.count(t, `SELECT count(*) FROM alert_groups g JOIN timers t ON t.alert_group_id = g.id
			WHERE g.public_id = $1 AND NOT g.kept_back AND NOT g.unclaimed AND g.ack_timeout_started_at = $2
			  AND t.kind = 'ack_timeout' AND t.notice_number = 1 AND t.deadline = $3`, ga, e.clock.Now(),
			e.clock.Now().Add(15*time.Minute)); n != 1 {
			t.Errorf("after the window: the ack timeout of the firing one, %d", n)
		}
		at(28 * time.Hour)
		if n := e.count(t, `SELECT count(*) FROM timeline_entries te JOIN alert_groups g ON g.id = te.alert_group_id
			WHERE g.public_id = $1 AND g.status = 'acknowledged' AND te.event = 'reminder' AND te.notice_number = 3
			  AND te.at = $2`, gb, start.Add(28*time.Hour)); n != 1 {
			t.Errorf("reminder 3 after the window: %d", n)
		}
	})
}

// TestIntegrationWindowStartByOtherWindows is C-34.FR-8 and FR-9 on PostgreSQL: only the start of a window that keeps
// an Alert Group back makes it kept back. An Urgent Alert Group of two Integrations, which the window of its Route let
// through, stays released once urgent_passes is turned off; a window on one of its Integrations then starts, which
// keeps it back by nothing, since the other is in no window: although the window of its Route would keep it back now,
// it records no maintenance_started, is not counted and the start is logged with a count of 0.
func TestIntegrationWindowStartByOtherWindows(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		w := e.withWindows(t)
		other, err := e.ints.Create(ctx, integrations.Requester{Actor: audit.System, Transport: audit.TransportSystem},
			integrations.Input{Name: "other", ConnectionMode: "webhook_only", DuplicateWindowSeconds: 45})
		if err != nil {
			t.Fatal(err)
		}
		dbr := e.route(t, "databases", "db", "alertname")
		const s1, key = "2026-10-07T11:00:00Z", `{}:{alertname=\"C1\"}`
		wr := w.open(t, maintenance.ObjectRoute, dbr.PublicID, e.clock.Now(), e.clock.Now().Add(time.Hour), true)
		w.fire(t)
		w.walk(t)
		e.process(t, key, alert("firing", s1, "alertname", "C1", "team", "db", "pod", "c1", "severity", "critical"))
		if err := e.snapshotOf(t, e.sink, other.ID, key, alert("firing", s1, "alertname", "C1", "team", "db", "pod",
			"c2", "severity", "critical")); err != nil {
			t.Fatal(err)
		}
		g := e.groupOf(t, "c1")
		if e.groupOf(t, "c2") != g || len(w.keptBy(t, g)) != 0 {
			t.Fatalf("one Alert Group let through: %s and %s, kept back by %v", g, e.groupOf(t, "c2"), w.keptBy(t, g))
		}
		no := false
		e.clock.Advance(time.Minute)
		if _, err := w.windows.Update(ctx, w.by, wr.PublicID, nil, maintenance.Input{
			Object: maintenance.ObjectInput{Type: maintenance.ObjectRoute, ID: dbr.PublicID}, Start: wr.Start,
			End: wr.End, UrgentPasses: &no}); err != nil {
			t.Fatal(err)
		}
		w.walk(t)
		before := metrics.MaintenanceKeptBack.With(dbr.PublicID).Get()
		wi := w.open(t, maintenance.ObjectIntegration, e.integrationPublicID(t), e.clock.Now(),
			e.clock.Now().Add(30*time.Minute), false)
		w.fire(t)
		w.walk(t)
		if got := w.system(t, g); len(got) != 0 || len(w.keptBy(t, g)) != 0 {
			t.Errorf("at the start of the window of an Integration: %v, kept back by %v", got, w.keptBy(t, g))
		}
		if n := metrics.MaintenanceKeptBack.With(dbr.PublicID).Get() - before; n != 0 {
			t.Errorf("counted %d", n)
		}
		if got := w.logged("maintenance_window_started", wi.PublicID); len(got) != 1 ||
			!strings.Contains(got[0], `"affected_count":0`) {
			t.Errorf("logged %v", got)
		}
	})
}

// rendered records the renderings of the re-render step, as delivery would get them: by Alert Group, each as
// configuration/kept_back/events.
type rendered struct {
	mu  sync.Mutex
	got map[string][]string
}

func (r *rendered) record(_ context.Context, _ groups.DBTX, rd groups.Rendering) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got[rd.Group.PublicID] = append(r.got[rd.Group.PublicID], fmt.Sprintf("%v/%v/%d", rd.Configuration,
		rd.KeptBack, len(rd.Events)))
	return nil
}

// take returns the renderings recorded so far and forgets them.
func (r *rendered) take() map[string][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.got
	r.got = map[string][]string{}
	return out
}

// alertGroupHints drains the live-update hints that the connection listening on db.HintChannel received and counts
// those of each Alert Group.
func alertGroupHints(t *testing.T, listen *pgxpool.Conn) map[string]int {
	t.Helper()
	out := map[string]int{}
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		n, err := listen.Conn().WaitForNotification(ctx)
		cancel()
		if err != nil {
			return out
		}
		if _, id, ok := strings.Cut(n.Payload, `"type":"alert-group","id":"`); ok {
			out[id[:strings.IndexByte(id, '"')]]++
		}
	}
}

// TestIntegrationWindowEndMoved is C-34.FR-11, FR-8 and FR-16 on PostgreSQL, through the batches of the work rows, two
// Alert Groups a batch: extending the end of an active window that keeps three Alert Groups back, and then bringing
// it forward without ending it, leaves each time one release row window_changed, whose walk renders each Alert Group
// once more, without a lifecycle event and as a change of configuration, kept back, so that delivery edits only,
// Quietly, the time on its Root messages; each gets its live-update hint and its read names the window with the new
// end; nothing is released, recorded in a Timeline or logged as an end, and no row is left. A second window that starts
// on their Integration while they stay kept back renders each once more and hints it, without an entry; when the first
// window then ends, each stays kept back by the second alone, and is rendered and hinted once more, without an entry.
func TestIntegrationWindowEndMoved(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		w := e.withWindows(t)
		r := &rendered{got: map[string][]string{}}
		e.groups.SetRerender(r.record)
		listen, err := e.d.Pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer listen.Release()
		if _, err := listen.Exec(ctx, "LISTEN "+db.HintChannel); err != nil {
			t.Fatal(err)
		}
		const s1 = "2026-10-07T11:00:00Z"
		pay := e.route(t, "pay", "payments", "alertname")
		var ids []string
		for _, name := range []string{"E1", "E2", "E3"} {
			e.process(t, `{}:{alertname=\"`+name+`\"}`, alert("firing", s1, "alertname", name, "team", "payments",
				"pod", name, "severity", "warning"))
			ids = append(ids, e.groupOf(t, name))
		}
		w1 := w.open(t, maintenance.ObjectRoute, pay.PublicID, e.clock.Now(), e.clock.Now().Add(30*time.Minute), false)
		w.fire(t)
		w.walk(t)
		started := []string{"maintenance_started/quiet//" + w1.PublicID}
		for _, g := range ids {
			if got := w.system(t, g); !slices.Equal(got, started) {
				t.Fatalf("%s at the start: %v", g, got)
			}
		}
		r.take()
		alertGroupHints(t, listen)

		// The end moves twice, later and then earlier, each change walked once.
		end := w1.End
		for _, move := range []time.Duration{time.Hour, -15 * time.Minute} {
			e.clock.Advance(time.Minute)
			end = end.Add(move)
			if _, err := w.windows.Update(ctx, w.by, w1.PublicID, nil, maintenance.Input{
				Object: maintenance.ObjectInput{Type: maintenance.ObjectRoute, ID: pay.PublicID}, Start: w1.Start,
				End: end}); err != nil {
				t.Fatal(err)
			}
			if n := e.count(t, `SELECT count(*) FROM open_group_updates
				WHERE kind = 'maintenance_window_release' AND cause = 'window_changed'`); n != 1 {
				t.Fatalf("moved by %v: %d rows window_changed", move, n)
			}
			w.walk(t)
			got, hints := r.take(), alertGroupHints(t, listen)
			for _, g := range ids {
				v, err := w.groups.Get(ctx, g)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(got[g], []string{"true/true/0"}) || hints[g] != 1 || !slices.Equal(w.system(t, g),
					started) || len(v.MaintenanceWindows) != 1 || !v.MaintenanceWindows[0].End.Equal(end) {
					t.Errorf("moved by %v, %s: rendered %v, %d hints, entries %v, windows %+v", move, g, got[g],
						hints[g], w.system(t, g), v.MaintenanceWindows)
				}
			}
			if len(got) != len(ids) || e.count(t, `SELECT count(*) FROM open_group_updates`) != 0 ||
				len(w.logged("maintenance_window_ended", w1.PublicID)) != 0 {
				t.Errorf("moved by %v: rendered %v, rows %d, ended %v", move, got,
					e.count(t, `SELECT count(*) FROM open_group_updates`), w.logged("maintenance_window_ended",
						w1.PublicID))
			}
		}

		// A second window starts on their Integration, then the first ends: they stay kept back by the second.
		e.clock.Advance(time.Minute)
		w2 := w.open(t, maintenance.ObjectIntegration, e.integrationPublicID(t), e.clock.Now(),
			e.clock.Now().Add(2*time.Hour), false)
		for _, step := range []struct {
			name    string
			advance time.Duration
			windows []string
		}{
			{"the second starts", 0, []string{w1.PublicID, w2.PublicID}},
			{"the first ends", 90 * time.Minute, []string{w2.PublicID}},
		} {
			e.clock.Advance(step.advance)
			w.fire(t)
			w.walk(t)
			got, hints := r.take(), alertGroupHints(t, listen)
			for _, g := range ids {
				if !slices.Equal(got[g], []string{"true/true/0"}) || hints[g] != 1 ||
					!slices.Equal(w.system(t, g), started) || !slices.Equal(w.keptBy(t, g), step.windows) {
					t.Errorf("%s, %s: rendered %v, %d hints, entries %v, kept back by %v", step.name, g, got[g],
						hints[g], w.system(t, g), w.keptBy(t, g))
				}
			}
		}
		if e.count(t, `SELECT count(*) FROM open_group_updates`) != 0 {
			t.Errorf("rows left")
		}
	})
}

// failingWindow is the effects of a replica that stops before its batch number n, counted from 0: the read of the
// window fails from then on.
type failingWindow struct {
	groups.WindowEffects
	n int
}

func (f *failingWindow) Window(ctx context.Context, tx groups.DBTX, id int64) (groups.MaintenanceWindow, bool,
	error) {
	if f.n == 0 {
		return groups.MaintenanceWindow{}, false, errors.New("the replica stopped")
	}
	f.n--
	return f.WindowEffects.Window(ctx, tx, id)
}

// TestIntegrationWindowBatchesResume is C-34.FR-16 and ADR-0007 on PostgreSQL: a replica that stops after the first
// batch of a start, two Alert Groups, leaves the row with its cursor and count to another replica once its lease runs
// out, which resumes after that batch, so that each Alert Group records maintenance_started once and the start is
// logged once with the five it kept back; a start that runs twice records nothing more and logs a count of 0.
func TestIntegrationWindowBatchesResume(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		w := e.withWindows(t)
		pay := e.route(t, "pay", "payments", "alertname")
		var ids []string
		for i := range 5 {
			name := fmt.Sprintf("A%d", i)
			e.process(t, `{}:{alertname=\"`+name+`\"}`, alert("firing", "2026-10-07T11:00:00Z", "alertname", name,
				"team", "payments", "pod", name))
			ids = append(ids, e.groupOf(t, name))
		}
		win := w.open(t, maintenance.ObjectRoute, pay.PublicID, e.clock.Now(), e.clock.Now().Add(time.Hour), false)
		w.fire(t)
		if _, err := w.worker("a", &failingWindow{WindowEffects: w.effects, n: 1}).Round(ctx); err != nil {
			t.Fatal(err)
		}
		var after, affected int64
		var leased string
		if err := e.d.Pool.QueryRow(ctx, `SELECT after_alert_group_id, affected_count, leased_by
			FROM open_group_updates`).Scan(&after, &affected, &leased); err != nil {
			t.Fatal(err)
		}
		if after != e.groupID(t, ids[1]) || affected != 2 || leased != "a" ||
			!strings.Contains(w.lines.String(), `"event":"open_group_update_failed"`) {
			t.Fatalf("after the stop: after %d, affected %d, leased by %s", after, affected, leased)
		}
		if _, err := e.d.Pool.Exec(ctx, `UPDATE open_group_updates SET lease_until = $1`,
			time.Now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := w.worker("b", w.effects).Round(ctx); err != nil {
			t.Fatal(err)
		}
		for _, g := range ids {
			if got := w.system(t, g); !slices.Equal(got, []string{"maintenance_started/quiet//" + win.PublicID}) {
				t.Errorf("%s: %v", g, got)
			}
		}
		if got := w.logged("maintenance_window_started", win.PublicID); len(got) != 1 ||
			!strings.Contains(got[0], `"affected_count":5`) {
			t.Errorf("logged %v", got)
		}
		entries := e.count(t, `SELECT count(*) FROM timeline_entries`)
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO open_group_updates (org_id, kind, maintenance_window_id,
			requested_at) VALUES ($1, 'maintenance_window_keep_back', $2, $3)`, e.orgID, win.ID,
			e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := w.worker("b", w.effects).Round(ctx); err != nil {
			t.Fatal(err)
		}
		if got := w.logged("maintenance_window_started", win.PublicID); len(got) != 2 ||
			!strings.Contains(got[1], `"affected_count":0`) ||
			e.count(t, `SELECT count(*) FROM timeline_entries`) != entries {
			t.Errorf("a second run: %v", got)
		}
	})
}

// pausedDecision is the decision of the windows that waits, after its first decision, until resume closes, holding
// what that decision locked: the windows that keep the Alert Group back FOR SHARE.
type pausedDecision struct {
	groups.KeepBack
	held, resume chan struct{}
	once         sync.Once
}

func (p *pausedDecision) Decide(ctx context.Context, tx groups.DBTX, g *groups.Group) (groups.Decision, error) {
	d, err := p.KeepBack.Decide(ctx, tx, g)
	p.once.Do(func() {
		close(p.held)
		<-p.resume
	})
	return d, err
}

// storeSnapshot stores a Snapshot of the groupKey listing the Alerts, which drain processes.
func (e *env) storeSnapshot(t *testing.T, groupKey string, alerts ...string) {
	t.Helper()
	body := `{"groupKey":"` + groupKey + `","status":"firing","alerts":[` + strings.Join(alerts, ",") + `]}`
	if _, err := e.snaps.Store(t.Context(), ingest.Received{IntegrationID: e.intID, Body: []byte(body)}); err != nil {
		t.Fatal(err)
	}
}

// drain processes the stored Snapshots through routing and grouping.
func (e *env) drain(ctx context.Context) error {
	p := ingest.NewProcessor(ingest.ProcessorConfig{OrgID: e.orgID, Store: ingest.NewProcessStore(e.d.Pool),
		Business: e.clock, Log: logging.New(&bytes.Buffer{}, logging.LevelInfo), Sink: e.sink,
		Lease: db.Lease{Owner: "r1", Duration: ingest.Lease, Clocks: clock.Clocks{Business: e.clock,
			Real: clock.Real{}}}})
	_, err := p.Drain(ctx)
	return err
}

// waitForLock waits until a statement of the query named waits for a lock.
func (e *env) waitForLock(t *testing.T, query string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for e.count(t, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
		AND wait_event_type = 'Lock' AND strpos(query, $1) > 0`, "-- name: "+query+" :") == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("nothing waits for a lock in %s", query)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestIntegrationWindowEndRace is C-34.FR-8 and FR-16 on PostgreSQL: a creation that commits around the end of its
// window is released by the window's release row, in either order of the two transactions' locks. The creation's
// business clock reads before the end and the end handler's after it, as on two replicas. When the creation's
// decision holds the window FOR SHARE first, the end handler waits for it in the statement that locks the window, so
// the Alert Group is kept back by the window and listed before the release row exists, and the release row releases it
// with window_ended and is deleted with its last batch once no Alert Group lists the window. When the end handler holds
// the window first, the decision waits for it in its lock of the windows and then finds the window released, so the
// Alert Group is not kept back and the release row walks nothing.
func TestIntegrationWindowEndRace(t *testing.T) {
	for _, first := range []string{"the creation", "the end"} {
		t.Run(first, func(t *testing.T) {
			dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
				e := setup(t, s)
				ctx := t.Context()
				w := e.withWindows(t)
				pay := e.route(t, "pay", "payments", "alertname")
				win := w.open(t, maintenance.ObjectRoute, pay.PublicID, e.clock.Now(),
					e.clock.Now().Add(10*time.Minute), false)
				w.fire(t)
				w.walk(t)
				// The replica that creates reads its business clock before the end, the one that ends after it.
				creating := maintenance.New(maintenance.Config{OrgID: e.orgID, Store: maintenance.NewStore(e.d.Pool),
					Business: clock.NewManual(win.End.Add(-time.Second))})
				ending := maintenance.New(maintenance.Config{OrgID: e.orgID, Store: maintenance.NewStore(e.d.Pool),
					Business: clock.NewManual(win.End.Add(time.Second))})
				end := func(tx pgx.Tx) error {
					_, err := ending.FireEnd(ctx, tx, e.orgID, timers.Timer{Kind: maintenance.TimerEnd,
						MaintenanceWindowID: &win.ID})
					return err
				}
				e.storeSnapshot(t, `{}:{alertname=\"Race\"}`, alert("firing", "2026-10-07T11:00:00Z",
					"alertname", "Race", "team", "payments", "pod", "race"))
				created := make(chan error, 1)
				if first == "the creation" {
					p := &pausedDecision{KeepBack: creating, held: make(chan struct{}), resume: make(chan struct{})}
					e.groups.SetKeepBack(p)
					go func() { created <- e.drain(ctx) }()
					<-p.held
					ended := make(chan error, 1)
					go func() { ended <- pgx.BeginFunc(ctx, e.d.Pool, end) }()
					e.waitForLock(t, "LockWindowByID")
					close(p.resume)
					if err := <-created; err != nil {
						t.Fatal(err)
					}
					if err := <-ended; err != nil {
						t.Fatal(err)
					}
				} else {
					e.groups.SetKeepBack(creating)
					tx, err := e.d.Pool.Begin(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = tx.Rollback(ctx) }()
					if err := end(tx); err != nil {
						t.Fatal(err)
					}
					go func() { created <- e.drain(ctx) }()
					e.waitForLock(t, "ShareWindows")
					if err := tx.Commit(ctx); err != nil {
						t.Fatal(err)
					}
					if err := <-created; err != nil {
						t.Fatal(err)
					}
				}
				g := e.groupOf(t, "race")
				listed := e.count(t, `SELECT count(*) FROM alert_group_maintenance_windows
					WHERE maintenance_window_id = $1`, win.ID)
				if n := e.count(t, `SELECT count(*) FROM open_group_updates WHERE maintenance_window_id = $1
					AND kind = 'maintenance_window_release' AND cause = 'window_ended'`, win.ID); n != 1 ||
					listed != map[string]int64{"the creation": 1, "the end": 0}[first] {
					t.Fatalf("%d release rows, %d listed", n, listed)
				}
				e.groups.SetKeepBack(w.windows)
				w.walk(t)
				want := map[string][]string{"the creation": {"maintenance_started/quiet//" + win.PublicID,
					"maintenance_ended/loud/window_ended/" + win.PublicID}, "the end": nil}[first]
				if got := w.system(t, g); !slices.Equal(got, want) || len(w.keptBy(t, g)) != 0 {
					t.Errorf("entries %v, want %v", got, want)
				}
				if n := e.count(t, `SELECT (SELECT count(*) FROM open_group_updates)
					+ (SELECT count(*) FROM alert_group_maintenance_windows)`); n != 0 {
					t.Errorf("%d rows left", n)
				}
			})
		})
	}
}

// windowCloser closes the Maintenance windows of an Integration, a Route or a Team that its domain deletes, as
// internal/runtime wires it.
type windowCloser[T maintenance.DBTX] struct {
	windows    *maintenance.Service
	objectType string
}

func (c windowCloser[T]) CloseOnDelete(ctx context.Context, tx T, orgID, objectID int64, actor audit.Actor,
	transport audit.Transport, address netip.Addr) error {
	return c.windows.CloseOnDelete(ctx, tx, orgID, c.objectType, objectID,
		maintenance.Requester{Actor: actor, Transport: transport, Address: address})
}

// pausedWindow is the effects of the windows that wait, after the first window they lock, until resume closes,
// holding its object and the window as a batch does.
type pausedWindow struct {
	groups.WindowEffects
	held, resume chan struct{}
	once         sync.Once
}

func (p *pausedWindow) Window(ctx context.Context, tx groups.DBTX, id int64) (groups.MaintenanceWindow, bool,
	error) {
	m, ok, err := p.WindowEffects.Window(ctx, tx, id)
	p.once.Do(func() {
		close(p.held)
		<-p.resume
	})
	return m, ok, err
}

// TestIntegrationWindowBatchDeletions is the lock order of C-34, object then window, between a batch of a window's work
// row and the real deletion of the window's object, for a Team, a Route and an Integration, each with two active
// windows. The batch runs on the later window, whose Alert Group the earlier one covers too, so that its decision locks
// the earlier window after the later: it holds the object — the Team and the Route FOR SHARE, the Integration FOR KEY
// SHARE — and then its window when the deletion starts, and the deletion, which locks the object before its windows,
// waits at the object, holding none of the windows and no membership lock of the Team. The batch then decides its Alert
// Group under both windows, takes the membership locks of a start and commits; the deletion ends without a deadlock
// (40P01), closing both windows with window_deleted, and their release rows release the Alert Group.
func TestIntegrationWindowBatchDeletions(t *testing.T) {
	for _, c := range []struct {
		name, objectType string
		// waits is the query in which the deletion waits for the batch; release is whether the batch is the release
		// row of urgent_passes turned on over a resolved Alert Group kept back by both windows, since a Route with
		// open Alert Groups is not deleted, rather than a start.
		waits   string
		release bool
	}{
		{"a Team", maintenance.ObjectTeam, "LockTeam", false},
		{"a Route", maintenance.ObjectRoute, "LockRoute", true},
		{"an Integration", maintenance.ObjectIntegration, "LockIntegration", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
				e := setup(t, s)
				ctx := t.Context()
				w := e.withWindows(t)
				writer := audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), e.clock)
				payments, err := teams.New(teams.Config{OrgID: e.orgID, Store: teams.NewStore(e.d.Pool),
					Audit: writer, Business: e.clock}).Create(ctx, teamsBy, teams.Input{Name: "Payments",
					Slug: "payments"})
				if err != nil {
					t.Fatal(err)
				}
				// payments names a Destination, so that its deletion takes its membership lock exclusively.
				var dest int64
				if err := e.d.Pool.QueryRow(ctx, `INSERT INTO destinations (org_id, public_id, type, name,
					webhook_mode, webhook_template_config, signing_secret_ciphertext, signing_secret_key_id,
					signing_secret_updated_at, mentions, limiter_limit, limiter_per_seconds, health, created_at,
					updated_at)
					VALUES ($1, 'DS0000000000WH', 'webhook', 'hook', 'template', '{}', '\x00', 'k1', $2, '{}', 1, 1,
						'healthy', $2, $2) RETURNING id`, e.orgID, t0).Scan(&dest); err != nil {
					t.Fatal(err)
				}
				if _, err := e.d.Pool.Exec(ctx, `INSERT INTO team_destinations (org_id, team_id, destination_id,
					added_at) VALUES ($1, $2, $3, $4)`, e.orgID, payments.ID, dest, t0); err != nil {
					t.Fatal(err)
				}
				pay := e.route(t, "pay", "payments", "alertname")
				e.process(t, `{}:{alertname=\"Deleted\"}`, alert("firing", "2026-10-07T11:00:00Z", "alertname",
					"Deleted", "team", "payments", "pod", "deleted", "muster_team", "payments"))
				g := e.groupOf(t, "deleted")
				objectID := map[string]string{maintenance.ObjectTeam: payments.PublicID,
					maintenance.ObjectRoute: pay.PublicID, maintenance.ObjectIntegration: e.integrationPublicID(t)}[c.objectType]
				first := w.open(t, c.objectType, objectID, e.clock.Now(), e.clock.Now().Add(time.Hour), false)
				later := w.open(t, c.objectType, objectID, e.clock.Now(), e.clock.Now().Add(2*time.Hour), false)
				w.fire(t)
				if c.release {
					w.walk(t)
					e.process(t, `{}:{alertname=\"Deleted\"}`, alert("resolved", "2026-10-07T11:00:00Z",
						"alertname", "Deleted", "team", "payments", "pod", "deleted", "muster_team", "payments"))
					yes := true
					if _, err := w.windows.Update(ctx, w.by, later.PublicID, nil, maintenance.Input{
						Object: maintenance.ObjectInput{Type: c.objectType, ID: objectID}, Start: later.Start,
						End: later.End, UrgentPasses: &yes}); err != nil {
						t.Fatal(err)
					}
				} else if _, err := e.d.Pool.Exec(ctx, `DELETE FROM open_group_updates
					WHERE maintenance_window_id = $1`, first.ID); err != nil {
					t.Fatal(err)
				}
				remove := map[string]func() error{
					maintenance.ObjectTeam: func() error {
						return teams.New(teams.Config{OrgID: e.orgID, Store: teams.NewStore(e.d.Pool), Audit: writer,
							Business: e.clock, Windows: windowCloser[teamsdb.DBTX]{windows: w.windows,
								objectType: maintenance.ObjectTeam}}).Delete(ctx, teamsBy, payments.PublicID, nil)
					},
					maintenance.ObjectRoute: func() error {
						return routing.New(routing.Config{OrgID: e.orgID, Store: routing.NewStore(e.d.Pool),
							Audit: writer, Business: e.clock, Real: clock.Real{},
							Log: logging.New(&bytes.Buffer{}, logging.LevelInfo),
							Windows: windowCloser[routingdb.DBTX]{windows: w.windows,
								objectType: maintenance.ObjectRoute}}).Delete(ctx, by, pay.PublicID, nil)
					},
					maintenance.ObjectIntegration: func() error {
						return integrations.New(integrations.Config{OrgID: e.orgID,
							Store: integrations.NewStore(e.d.Pool), Audit: writer, Business: e.clock,
							Windows: windowCloser[integrationsdb.DBTX]{windows: w.windows,
								objectType: maintenance.ObjectIntegration}}).Delete(ctx,
							integrations.Requester{Actor: audit.System, Transport: audit.TransportSystem}, objectID,
							nil)
					},
				}[c.objectType]
				e.clock.Advance(time.Minute)
				p := &pausedWindow{WindowEffects: w.effects, held: make(chan struct{}), resume: make(chan struct{})}
				walked := make(chan error, 1)
				go func() {
					_, err := w.worker("r1", p).Round(ctx)
					walked <- err
				}()
				<-p.held
				deleted := make(chan error, 1)
				go func() { deleted <- remove() }()
				e.waitForLock(t, c.waits)
				if n := e.count(t, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory'
					AND mode = 'ExclusiveLock' AND granted AND classid::bigint = $1`,
					db.TeamMembershipLockClass); n != 0 {
					t.Errorf("the deletion waits holding %d membership locks of Teams", n)
				}
				close(p.resume)
				if err := <-walked; err != nil {
					t.Fatal(err)
				}
				err = <-deleted
				var pe *pgconn.PgError
				if errors.As(err, &pe) && pe.Code == "40P01" {
					t.Fatalf("the deletion deadlocked with the batch: %v", err)
				}
				if err != nil {
					t.Fatalf("the deletion = %v", err)
				}
				if strings.Contains(w.lines.String(), `"event":"open_group_update_failed"`) {
					t.Fatalf("the batch failed: %s", w.lines.String())
				}
				wantStart := "maintenance_started/quiet//" + later.PublicID
				if c.release {
					wantStart = "maintenance_started/quiet//" + first.PublicID
				}
				if got := w.system(t, g); !slices.Equal(got, []string{wantStart}) ||
					!slices.Equal(w.keptBy(t, g), []string{first.PublicID, later.PublicID}) {
					t.Fatalf("after the batch: %v", got)
				}
				if n := e.count(t, `SELECT count(*) FROM open_group_updates WHERE cause = 'window_deleted'`); n != 2 {
					t.Fatalf("%d release rows window_deleted", n)
				}
				w.walk(t)
				loudness := map[bool]string{false: "loud", true: "quiet"}[c.release]
				if got := w.system(t, g); !slices.Equal(got, []string{wantStart,
					"maintenance_ended/" + loudness + "/window_deleted/" + first.PublicID}) || len(w.keptBy(t, g)) != 0 {
					t.Errorf("after the deletion: %v", got)
				}
			})
		})
	}
}

// TestIntegrationAttachAfterUpgrade covers a replica that removed its record before migration 0075.
// The first registration with existing Alert Groups starts the interval exactly once, even across restarts.
func TestIntegrationAttachAfterUpgrade(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname", "pod")
		const start = "2026-10-07T11:00:00Z"
		e.process(t, gk, alert("firing", start, "alertname", "DiskFull", "team", "db", "pod", "main"),
			alert("firing", start, "alertname", "DiskFull", "team", "db", "pod", "a"))
		main, a := e.groupOf(t, "main"), e.groupOf(t, "a")
		ivan := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAJ1", "ivan"), "SRAAAAAAAAAAJ1"),
			Transport: audit.TransportUI, Permissions: []auth.Permission{groups.PermissionAttach}}
		replicas := keyring.NewStore(e.d.Pool)
		register := func(id string) {
			t.Helper()
			now := e.real.Now()
			if err := replicas.RecordReplica(ctx, keyringdb.RecordReplicaParams{ReplicaID: id, Version: "dev",
				KeyIds: []string{"key"}, StartedAt: now, RefreshedAt: now}); err != nil {
				t.Fatal(err)
			}
		}
		// Another earlier replica removed a stale record after 0075 installed its trigger.
		// That removal must not count as a registration or suppress the first interval.
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO replicas (replica_id, version, key_ids, started_at, refreshed_at)
			VALUES ('stale', 'dev', '{key}', $1, $1)`, e.real.Now().Add(-keyring.LiveExpiry)); err != nil {
			t.Fatal(err)
		}
		if err := replicas.DeleteReplica(ctx, "stale"); err != nil {
			t.Fatal(err)
		}
		register("first")
		e.clock.Advance(time.Hour)
		if _, err := e.groups.Attach(ctx, ivan, a, main); !errors.Is(err, groups.ErrAttachmentUpgradeInProgress) {
			t.Fatalf("attach with an earlier replica possibly draining: %v", err)
		}
		if err := replicas.DeleteReplica(ctx, "first"); err != nil {
			t.Fatal(err)
		}
		e.real.Advance(keyring.LiveExpiry - time.Second)
		register("second")
		bulk := groups.BulkRequest{Command: groups.CommandAttach, Main: &main, IDs: []string{a}}
		if items, err := e.groups.Bulk(ctx, ivan, bulk); !errors.Is(err, groups.ErrAttachmentUpgradeInProgress) || items != nil {
			t.Fatalf("bulk attach just before expiry: %v, %+v", err, items)
		}
		e.real.Advance(time.Second)
		if _, err := e.groups.Attach(ctx, ivan, a, main); err != nil {
			t.Fatalf("attach at expiry after restart: %v", err)
		}
	})
}

// TestIntegrationAttachDuringUpgrade uses two replica records with the same version string. The earlier replica
// refreshes without setting supports_attachments. Its last refresh and removal govern Attach on the real clock.
func TestIntegrationAttachDuringUpgrade(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		replicas := keyring.NewStore(e.d.Pool)
		record := keyringdb.RecordReplicaParams{ReplicaID: "new", Version: "dev", KeyIds: []string{"key"},
			StartedAt: t0, RefreshedAt: t0}
		if err := replicas.RecordReplica(ctx, record); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM replicas WHERE replica_id = 'new' AND supports_attachments`); n != 1 {
			t.Fatal("the new replica did not advertise support on registration")
		}
		refreshOld := func() {
			t.Helper()
			if _, err := e.d.Pool.Exec(ctx, `INSERT INTO replicas (replica_id, version, key_ids, started_at, refreshed_at)
				VALUES ('old', 'dev', '{key}', $1, $2) ON CONFLICT (replica_id) DO UPDATE
				SET refreshed_at = EXCLUDED.refreshed_at`, t0, e.real.Now()); err != nil {
				t.Fatal(err)
			}
		}
		refreshOld()
		e.route(t, "db", "db", "alertname", "pod")
		ivan := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAJ1", "ivan"), "SRAAAAAAAAAAJ1"),
			Transport: audit.TransportUI, Permissions: []auth.Permission{groups.PermissionAcknowledge,
				groups.PermissionAttach}}
		const start = "2026-10-07T11:00:00Z"
		e.process(t, gk, alert("firing", start, "alertname", "DiskFull", "team", "db", "pod", "main"),
			alert("firing", start, "alertname", "DiskFull", "team", "db", "pod", "a"),
			alert("firing", start, "alertname", "DiskFull", "team", "db", "pod", "b"))
		main, a, b := e.groupOf(t, "main"), e.groupOf(t, "a"), e.groupOf(t, "b")
		e.clock.Advance(time.Hour)
		if _, err := e.groups.Acknowledge(ctx, ivan, main); err != nil {
			t.Fatal(err)
		}
		if _, err := e.groups.Attach(ctx, ivan, a, main); !errors.Is(err, groups.ErrAttachmentUpgradeInProgress) {
			t.Fatalf("attach with a live earlier replica: %v", err)
		}
		e.real.Advance(keyring.KeyRecordRefresh)
		refreshOld()
		e.real.Advance(keyring.LiveExpiry - time.Second)
		bulk := groups.BulkRequest{Command: groups.CommandAttach, Main: &main, IDs: []string{a, b}}
		if items, err := e.groups.Bulk(ctx, ivan, bulk); !errors.Is(err, groups.ErrAttachmentUpgradeInProgress) ||
			items != nil || e.count(t, `SELECT count(*) FROM alert_groups WHERE attached_to_id IS NOT NULL`) != 0 ||
			e.count(t, `SELECT count(*) FROM audit_log WHERE action = 'alert_group.attached'`) != 0 {
			t.Fatalf("bulk attach just before expiry: %v, %+v", err, items)
		}

		// A refresh must advertise support even when the row already exists with the default value.
		if _, err := e.d.Pool.Exec(ctx, `UPDATE replicas SET supports_attachments = false WHERE replica_id = 'new'`); err != nil {
			t.Fatal(err)
		}
		e.real.Advance(time.Second)
		record.RefreshedAt = e.real.Now()
		if err := replicas.RecordReplica(ctx, record); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM replicas WHERE replica_id = 'new' AND supports_attachments
			AND refreshed_at = $1`, record.RefreshedAt); n != 1 {
			t.Fatal("the new replica did not advertise support on refresh")
		}
		if _, err := e.groups.Attach(ctx, ivan, a, main); err != nil {
			t.Fatalf("attach at expiry: %v", err)
		}
		refreshOld()
		bulk.IDs = []string{b}
		if _, err := e.groups.Bulk(ctx, ivan, bulk); !errors.Is(err, groups.ErrAttachmentUpgradeInProgress) {
			t.Fatalf("bulk attach after a refresh: %v", err)
		}
		if err := replicas.DeleteReplica(ctx, "old"); err != nil {
			t.Fatal(err)
		}
		// An earlier replica drains HTTP requests after deleting its key record. Pruning an older
		// stale row or shutting down a capable replica cannot shorten or extend the cutoff.
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO replicas (replica_id, version, key_ids, started_at, refreshed_at)
			VALUES ('stale', 'dev', '{key}', $1, $1)`, t0); err != nil {
			t.Fatal(err)
		}
		if err := replicas.DeleteReplica(ctx, "stale"); err != nil {
			t.Fatal(err)
		}
		e.real.Advance(keyring.LiveExpiry - time.Second)
		record.RefreshedAt = e.real.Now()
		if err := replicas.RecordReplica(ctx, record); err != nil {
			t.Fatal(err)
		}
		if err := replicas.DeleteReplica(ctx, "new"); err != nil {
			t.Fatal(err)
		}
		if _, err := e.groups.Attach(ctx, ivan, b, main); !errors.Is(err, groups.ErrAttachmentUpgradeInProgress) {
			t.Fatalf("single attach during shutdown: %v", err)
		}
		if _, err := e.groups.Bulk(ctx, ivan, bulk); !errors.Is(err, groups.ErrAttachmentUpgradeInProgress) {
			t.Fatalf("bulk attach during shutdown: %v", err)
		}
		e.real.Advance(time.Second)
		if items, err := e.groups.Bulk(ctx, ivan, bulk); err != nil || len(items) != 1 || items[0].Outcome != groups.BulkDone {
			t.Fatalf("bulk attach after shutdown: %v, %+v", err, items)
		}
		// An earlier version can still finish a request after deleting its record.
		// Its Unacknowledge changes only the row of the addressed Alert Group.
		for _, target := range []string{main, a} {
			err := pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
				tag, err := tx.Exec(ctx, `UPDATE alert_groups
					SET status = 'firing', owner_user_id = NULL, acknowledged_at = NULL
					WHERE org_id = $1 AND public_id = $2 AND status = 'acknowledged'`, e.orgID, target)
				if err != nil || tag.RowsAffected() != 1 {
					t.Fatalf("expected the single-row update to succeed before commit: %v, %v", tag, err)
				}
				return nil
			})
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" ||
				pe.ConstraintName != "alert_groups_attachment_state_check" {
				t.Fatalf("earlier replica changed %s alone: %v", target, err)
			}
			// The earlier SaveGroup also writes event_seq for a Note, with no status change.
			_, err = e.d.Pool.Exec(ctx, `UPDATE alert_groups SET event_seq = event_seq + 1
				WHERE org_id = $1 AND public_id = $2`, e.orgID, target)
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23514" ||
				pe.ConstraintName != "alert_groups_attachment_writer_check" {
				t.Fatalf("earlier replica added an event on %s: %v", target, err)
			}
			author := ivan
			author.Permissions = []auth.Permission{groups.PermissionNote}
			if _, err := e.groups.AddNote(ctx, author, target, "investigating"); err != nil {
				t.Fatalf("note on %s from a capable replica: %v", target, err)
			}
		}
	})
}

// TestIntegrationAttach is S-202 on PostgreSQL: an Alert Group of the Route payments attached to one of the Route db
// acknowledged by Ivan takes its status and Owner and its first acknowledgement, through the CHECKs of alert_groups, and
// both record their entries naming each other with one Audit log entry (C-37.FR-1, FR-2, FR-4, FR-15); its Detach keeps
// it acknowledged by Ivan (C-37.FR-8, C-37.AC-6); and two Attaches that cross — #A to #B and #B to #A — end with
// exactly one succeeding and the other refused, never both and never an error, run after run, whichever PostgreSQL
// ends to break their deadlock (C-37.FR-3).
func TestIntegrationAttach(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname", "pod")
		e.route(t, "payments", "pay", "alertname", "pod")
		ivan := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAJ1", "ivan"), "SRAAAAAAAAAAJ1"),
			Transport: audit.TransportUI, Permissions: []auth.Permission{groups.PermissionAcknowledge,
				groups.PermissionAttach}}
		const s1 = "2026-10-07T11:00:00Z"
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "main"),
			alert("firing", s1, "alertname", "DiskFull", "team", "pay", "pod", "pay"))
		main, pay := e.groupOf(t, "main"), e.groupOf(t, "pay")
		if _, err := e.groups.Acknowledge(ctx, ivan, main); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		r, err := e.groups.Attach(ctx, ivan, pay, main)
		if err != nil {
			t.Fatal(err)
		}
		if r.Group.Status != groups.StatusAcknowledged || r.Group.Owner == nil || r.Group.Owner.Login != "ivan" ||
			r.Group.AttachedTo == nil || r.Group.AttachedTo.PublicID != main || r.Group.AttachedTo.Title == "" {
			t.Errorf("after attach %+v", r.Group)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups p JOIN alert_groups m ON m.id = p.attached_to_id
			WHERE p.public_id = $1 AND m.public_id = $2 AND p.owner_user_id = m.owner_user_id
			AND p.first_acknowledged_by_user_id = m.owner_user_id AND p.first_acknowledged_at = $3`, pay, main,
			t0.Add(time.Minute)); n != 1 {
			t.Error("the attached alert group did not take the status, the owner and the first acknowledgement")
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries e JOIN alert_groups g ON g.id = e.alert_group_id
			JOIN alert_groups o ON o.id = e.other_alert_group_id
			WHERE (e.event, e.kind, g.public_id, o.public_id) IN (('attached', 'status', $1, $2),
				('alert_group_attached', 'system', $2, $1)) AND e.loudness = 'quiet' AND e.mentions = '{}'
				AND e.transport = 'ui'`, pay, main); n != 2 {
			t.Errorf("%d entries of the attach", n)
		}
		v, err := e.groups.Get(ctx, main)
		if err != nil || v.AttachedCount != 1 || slices.Contains(v.Allowed(ivan), groups.CommandAttach) {
			t.Errorf("the main alert group: %+v %v", v, err)
		}
		if _, err := e.groups.Attach(ctx, ivan, main, pay); groupsCode(err) != groups.CodeHasAttachedGroups {
			t.Errorf("attach of the main alert group = %v", err)
		}
		e.clock.Advance(time.Minute)
		r, err = e.groups.Detach(ctx, ivan, pay)
		if err != nil || r.Group.Status != groups.StatusAcknowledged || r.Group.Owner == nil ||
			r.Group.Owner.Login != "ivan" || r.Group.AttachedTo != nil {
			t.Fatalf("after detach %v %+v", err, r.Group)
		}
		if !slices.Equal(e.events(t, main)[len(e.events(t, main))-2:], []string{"alert_group_attached",
			"alert_group_detached"}) || e.events(t, pay)[len(e.events(t, pay))-1] != "detached" {
			t.Errorf("events %v %v", e.events(t, main), e.events(t, pay))
		}
		if n := e.count(t, `SELECT count(*) FROM audit_log WHERE resource_public_id = $1
			AND action IN ('alert_group.attached', 'alert_group.detached')
			AND details->>'main_alert_group' = $2`, pay, main); n != 2 {
			t.Errorf("%d audit entries of the attach and the detach", n)
		}

		// Two Attaches that cross, run after run.
		for run := range 10 {
			a, b := fmt.Sprintf("a%d", run), fmt.Sprintf("b%d", run)
			e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", a),
				alert("firing", s1, "alertname", "DiskFull", "team", "pay", "pod", b))
			ga, gb := e.groupOf(t, a), e.groupOf(t, b)
			var wg sync.WaitGroup
			errs := make([]error, 2)
			wg.Go(func() { _, errs[0] = e.groups.Attach(ctx, ivan, ga, gb) })
			wg.Go(func() { _, errs[1] = e.groups.Attach(ctx, ivan, gb, ga) })
			wg.Wait()
			done := 0
			for _, err := range errs {
				switch groupsCode(err) {
				case "":
					done++
				case groups.CodeHasAttachedGroups, groups.CodeMainIsAttached, groups.CodeAlreadyAttached:
				default:
					t.Fatalf("run %d: an attach failed: %v", run, err)
				}
			}
			if done != 1 {
				t.Fatalf("run %d: %d attaches succeeded: %v", run, done, errs)
			}
			if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id IN ($1, $2)
				AND attached_to_id IS NOT NULL`, ga, gb); n != 1 {
				t.Fatalf("run %d: %d of the pair attached", run, n)
			}
		}
	})
}

// TestIntegrationAlertsOfAttached is C-37.FR-12 and C-09.FR-14 revised for L2 on PostgreSQL: the Alerts of #main, a
// warning Alert Group of the Route db with a firing and a resolved Alert, are its own, firing first, then those of
// #high (critical, two Alerts) and #low (one Alert) attached to it, in the order of their numbers, each naming its
// Alert Group with its title, paged across the Alert Groups; include_attached false reads its own only; the Severity
// level, urgency and Teams of #main stay its own; once #low is detached its Alerts are no longer listed.
func TestIntegrationAlertsOfAttached(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname", "pod")
		e.route(t, "payments", "pay", "alertname", "pod")
		ivan := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAJ1", "ivan"), "SRAAAAAAAAAAJ1"),
			Transport: audit.TransportAPI, Permissions: []auth.Permission{groups.PermissionAttach}}
		const s1 = "2026-10-07T11:00:00Z"
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "main", "severity",
			"warning", "n", "1"), alert("firing", s1, "alertname", "DiskFull", "team", "db", "pod", "main",
			"severity", "warning", "n", "2"))
		main := e.groupOf(t, "main")
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "pay", "pod", "high", "severity",
			"critical", "n", "1"), alert("firing", s1, "alertname", "DiskFull", "team", "pay", "pod", "high",
			"severity", "critical", "n", "2"))
		high := e.groupOf(t, "high")
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "pay", "pod", "low", "severity",
			"warning", "n", "1"))
		low := e.groupOf(t, "low")
		e.process(t, gk, alert("resolved", s1, "alertname", "DiskFull", "team", "db", "pod", "main", "severity",
			"warning", "n", "1"))
		// #low is attached first, #high second: the Alerts go by number, not by the order of the Attaches.
		for _, g := range []string{low, high} {
			if _, err := e.groups.Attach(ctx, ivan, g, main); err != nil {
				t.Fatal(err)
			}
		}
		read := func(f groups.AlertFilter) []string {
			t.Helper()
			var out []string
			for {
				page, err := e.groups.Alerts(ctx, main, f)
				if err != nil {
					t.Fatal(err)
				}
				for _, a := range page.Alerts {
					of := "own"
					if a.AlertGroup != nil {
						of = a.AlertGroup.PublicID + " " + a.AlertGroup.Title
					}
					out = append(out, fmt.Sprintf("%s/%s %t %s", a.Labels["pod"], a.Labels["n"], a.Firing, of))
				}
				if page.Next == nil {
					return out
				}
				f.After = page.Next
			}
		}
		want := []string{"main/2 true own", "main/1 false own", "high/1 true " + high + " DiskFull",
			"high/2 true " + high + " DiskFull", "low/1 true " + low + " DiskFull"}
		for _, limit := range []int{1, 2, 50} {
			if got := read(groups.AlertFilter{Limit: limit}); !slices.Equal(got, want) {
				t.Errorf("limit %d\n got %q\nwant %q", limit, got, want)
			}
		}
		if got := read(groups.AlertFilter{Limit: 50, OwnOnly: true}); !slices.Equal(got, want[:2]) {
			t.Errorf("own only %q", got)
		}
		if got := read(groups.AlertFilter{Limit: 50, State: "resolved"}); !slices.Equal(got, want[1:2]) {
			t.Errorf("resolved %q", got)
		}
		v, err := e.groups.Get(ctx, main)
		if err != nil || v.Severity != organization.SeverityWarning || v.Urgent || len(v.Teams) != 0 ||
			v.FiringCount != 1 || v.AttachedCount != 2 {
			t.Errorf("main %s urgent %v teams %v firing %d attached %d, %v", v.Severity, v.Urgent, v.Teams,
				v.FiringCount, v.AttachedCount, err)
		}
		if _, err := e.groups.Detach(ctx, ivan, low); err != nil {
			t.Fatal(err)
		}
		if got := read(groups.AlertFilter{Limit: 50}); !slices.Equal(got, want[:4]) {
			t.Errorf("after the detach of #low %q", got)
		}
	})
}

// TestIntegrationFollow is S-203 on PostgreSQL. #low and #high of the Route payments, created before and after #main
// of the Route db, are attached to it. Ivan's Acknowledge of #main is followed by both, with status_followed by the
// system and no Audit log entry of theirs, through the CHECKs of alert_groups (C-37.FR-5, C-37.AC-3); the Acknowledge of
// an attached one is refused with alert_group_attached (C-37.FR-9). His resolve of #main resolves both with him as the
// resolver, sets resolved_with and ends the attachment, with their Grace periods (C-37.FR-6, C-37.AC-5). When the
// system resolves another main Alert Group while its attached one fires, that one is detached with the reason and
// stays acknowledged, and the main one records alert_group_detached; an attached Alert Group whose own Alerts resolve
// is resolved by the system and its main one records alert_group_detached. A critical Alert joining an attached,
// acknowledged warning Alert Group records Quiet entries only and leaves it acknowledged (C-37.FR-7, C-37.AC-7).
func TestIntegrationFollow(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname", "pod")
		e.route(t, "payments", "pay", "alertname", "pod")
		ivan := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAJ1", "ivan"), "SRAAAAAAAAAAJ1"),
			Transport: audit.TransportAPI, Permissions: []auth.Permission{groups.PermissionAcknowledge,
				groups.PermissionResolve, groups.PermissionSnooze, groups.PermissionAttach}}
		const s1 = "2026-10-07T11:00:00Z"
		fire := func(team, pod, severity string) string {
			e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", team, "pod", pod, "severity",
				severity))
			return e.groupOf(t, pod)
		}
		low := fire("pay", "low", "warning")
		main := fire("db", "main", "warning")
		high := fire("pay", "high", "warning")
		for _, g := range []string{low, high} {
			if _, err := e.groups.Attach(ctx, ivan, g, main); err != nil {
				t.Fatal(err)
			}
		}
		audits := e.count(t, `SELECT count(*) FROM audit_log`)
		if _, err := e.groups.Acknowledge(ctx, ivan, main); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups g JOIN timeline_entries x ON x.alert_group_id = g.id
			JOIN alert_groups m ON m.id = x.other_alert_group_id
			WHERE g.public_id IN ($1, $2) AND m.public_id = $3 AND g.status = 'acknowledged'
			AND g.owner_user_id = m.owner_user_id AND g.first_acknowledged_by_user_id = m.owner_user_id
			AND x.event = 'status_followed' AND x.actor_kind = 'system' AND x.transport = 'system'
			AND x.loudness = 'quiet' AND x.to_status = 'acknowledged'`, low, high, main); n != 2 {
			t.Errorf("%d attached alert groups followed the acknowledge", n)
		}
		if n := e.count(t, `SELECT count(*) FROM audit_log`); n != audits+1 {
			t.Errorf("%d audit entries for one acknowledge", n-audits)
		}
		if _, err := e.groups.Acknowledge(ctx, ivan, low); groupsCode(err) != groups.CodeAlertGroupAttached {
			t.Errorf("acknowledge of an attached one = %v", err)
		}
		// A critical Alert joins #high, attached and acknowledged.
		e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", "pay", "pod", "high", "severity",
			"critical", "job", "rise"))
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1 AND status = 'acknowledged'
			AND severity_level = 'critical'`, high); n != 1 {
			t.Error("a critical alert changed the status of the attached alert group")
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries x JOIN alert_groups g ON g.id = x.alert_group_id
			WHERE g.public_id = $1 AND x.event IS NOT NULL AND (x.loudness <> 'quiet' OR x.mentions <> '{}')
			AND x.event_seq > (SELECT a.event_seq FROM timeline_entries a WHERE a.alert_group_id = g.id
				AND a.event = 'attached')`, high); n != 0 {
			t.Errorf("%d loud entries on the attached alert group", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1 AND severity_level = 'warning'`,
			main); n != 1 {
			t.Error("the main alert group took the critical alert of an attached one")
		}
		// Ivan resolves #main.
		if _, err := e.groups.Resolve(ctx, ivan, main, nil); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups g JOIN alert_groups m ON m.id = g.resolved_with_id
			WHERE g.public_id IN ($1, $2) AND m.public_id = $3 AND g.status = 'resolved'
			AND g.resolved_by_kind = 'user' AND g.resolved_by_user_id = m.resolved_by_user_id
			AND g.attached_to_id IS NULL AND g.grace_deadline IS NOT NULL`, low, high, main); n != 2 {
			t.Errorf("%d attached alert groups resolved with the main one", n)
		}
		if v, err := e.groups.Get(ctx, low); err != nil || v.ResolvedWith == nil || v.ResolvedWith.PublicID != main {
			t.Errorf("resolved_with %+v, %v", v.ResolvedWith, err)
		}

		// The system resolves #m2 while #c2 fires: #c2 is detached; #c3's own Alert resolves: it resolves.
		m2, c2 := fire("db", "m2", "warning"), fire("pay", "c2", "warning")
		m3, c3 := fire("db", "m3", "warning"), fire("pay", "c3", "warning")
		for _, p := range [][2]string{{c2, m2}, {c3, m3}} {
			if _, err := e.groups.Attach(ctx, ivan, p[0], p[1]); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.groups.Acknowledge(ctx, ivan, m2); err != nil {
			t.Fatal(err)
		}
		e.process(t, gk, alert("resolved", s1, "alertname", "DiskFull", "team", "db", "pod", "m2", "severity",
			"warning"), alert("resolved", s1, "alertname", "DiskFull", "team", "pay", "pod", "c3", "severity",
			"warning"))
		var number int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT number FROM alert_groups WHERE public_id = $1`, m2).Scan(
			&number); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups g JOIN timeline_entries x ON x.alert_group_id = g.id
			WHERE g.public_id = $1 AND g.status = 'acknowledged' AND g.attached_to_id IS NULL AND x.event = 'detached'
			AND x.reason = $2 AND x.actor_kind = 'system'`, c2, fmt.Sprintf("#%d resolved by itself", number)); n != 1 {
			t.Errorf("the system detached #%s %d times", c2, n)
		}
		for _, p := range [][2]string{{m2, c2}, {m3, c3}} {
			if n := e.count(t, `SELECT count(*) FROM timeline_entries x JOIN alert_groups m ON m.id = x.alert_group_id
				JOIN alert_groups g ON g.id = x.other_alert_group_id
				WHERE m.public_id = $1 AND g.public_id = $2 AND x.event = 'alert_group_detached'
				AND x.actor_kind = 'system'`, p[0], p[1]); n != 1 {
				t.Errorf("%s recorded alert_group_detached for %s %d times", p[0], p[1], n)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1 AND status = 'resolved'
			AND resolved_by_kind = 'system' AND attached_to_id IS NULL`, c3); n != 1 {
			t.Error("the attached alert group whose alerts resolved is not resolved on its own")
		}
		// In one Snapshot all three resolve by their own Alerts. The two attached Alert Groups, one on either
		// side of the main one's id, each end their attachment before the main one resolves.
		before := fire("pay", "before", "warning")
		m4 := fire("db", "m4", "warning")
		after := fire("pay", "after", "warning")
		for _, id := range []string{before, after} {
			if _, err := e.groups.Attach(ctx, ivan, id, m4); err != nil {
				t.Fatal(err)
			}
		}
		resolved := func(team, pod string) string {
			return alert("resolved", s1, "alertname", "DiskFull", "team", team, "pod", pod, "severity", "warning")
		}
		e.process(t, gk, resolved("db", "m4"), resolved("pay", "after"), resolved("pay", "before"))
		for _, id := range []string{before, after} {
			if got := e.events(t, id); !slices.Equal(got, []string{"created", "attached", "resolved"}) {
				t.Errorf("attached alert group %s recorded %v", id, got)
			}
		}
		if got := e.events(t, m4); !slices.Equal(got, []string{"created", "alert_group_attached",
			"alert_group_attached", "alert_group_detached", "alert_group_detached", "resolved"}) {
			t.Errorf("main alert group recorded %v", got)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups a JOIN alert_groups m ON m.id = a.attached_to_id
			WHERE m.status = 'resolved' OR a.status = 'resolved'`); n != 0 {
			t.Errorf("%d attachments outlived a resolve", n)
		}
	})
}

// TestIntegrationFollowConcurrently is C-37.FR-3 on PostgreSQL, run after run: an Acknowledge of a main Alert Group
// whose attached Alert Groups have lower and higher ids, a Detach of one of them, a resolve of the main Alert Group by
// the system together with an Alert of another attached one, and an Attach of an Alert Group with a lower id than its
// main one while a Snapshot changes both — the pair that locks in opposite orders when the Snapshot's statement saw no
// attachment — all at once. None fails with an error: a deadlock that PostgreSQL breaks is run again, by the Commands
// and by Snapshot processing; a Command finds at most a refusal of a state the others reached first. At the end no
// Alert Group is attached to a resolved one or resolved while attached, and every attached Alert Group has its main
// Alert Group's status and Owner.
func TestIntegrationFollowConcurrently(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		e.route(t, "db", "db", "alertname", "pod")
		e.route(t, "payments", "pay", "alertname", "pod")
		ivan := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAJ1", "ivan"), "SRAAAAAAAAAAJ1"),
			Transport: audit.TransportAPI, Permissions: []auth.Permission{groups.PermissionAcknowledge,
				groups.PermissionResolve, groups.PermissionAttach}}
		const s1 = "2026-10-07T11:00:00Z"
		firing := func(team, pod string) string {
			return alert("firing", s1, "alertname", "DiskFull", "team", team, "pod", pod)
		}
		for run := range 8 {
			name := func(x string) string { return fmt.Sprintf("%s%d", x, run) }
			key := fmt.Sprintf(`{}:{run=\"%d\"}`, run)
			e.process(t, key, firing("pay", name("low")), firing("pay", name("late")))
			e.process(t, key, firing("db", name("main")))
			e.process(t, key, firing("pay", name("high")), firing("pay", name("gone")))
			low, late, main := e.groupOf(t, name("low")), e.groupOf(t, name("late")), e.groupOf(t, name("main"))
			high, gone := e.groupOf(t, name("high")), e.groupOf(t, name("gone"))
			for _, g := range []string{low, high, gone} {
				if _, err := e.groups.Attach(ctx, ivan, g, main); err != nil {
					t.Fatal(err)
				}
			}
			// The Snapshot resolves #main and #gone by the system and changes the annotations of #late and #main.
			changed := func(pod string) string {
				return `{"status":"firing","labels":{"alertname":"DiskFull","team":"pay","pod":"` + pod +
					`"},"annotations":{"summary":"run ` + fmt.Sprint(run) + `"},"startsAt":"` + s1 + `"}`
			}
			e.storeSnapshot(t, key, alert("resolved", s1, "alertname", "DiskFull", "team", "db", "pod", name("main")),
				alert("resolved", s1, "alertname", "DiskFull", "team", "pay", "pod", name("gone")), changed(name("late")))
			var wg sync.WaitGroup
			errs := make([]error, 4)
			wg.Go(func() { _, errs[0] = e.groups.Acknowledge(ctx, ivan, main) })
			wg.Go(func() { _, errs[1] = e.groups.Detach(ctx, ivan, low) })
			wg.Go(func() { errs[2] = e.drain(ctx) })
			wg.Go(func() { _, errs[3] = e.groups.Attach(ctx, ivan, late, main) })
			wg.Wait()
			for i, err := range errs {
				switch groupsCode(err) {
				case "", groups.CodeAlreadyResolved, groups.CodeNotAttached, groups.CodeMainResolved:
				default:
					t.Fatalf("run %d: step %d failed: %v", run, i, err)
				}
			}
			if n := e.count(t, `SELECT count(*) FROM alert_groups a JOIN alert_groups m ON m.id = a.attached_to_id
				WHERE m.status = 'resolved' OR a.status = 'resolved' OR a.status <> m.status
				OR a.owner_user_id IS DISTINCT FROM m.owner_user_id`); n != 0 {
				t.Fatalf("run %d: %d attachments out of step", run, n)
			}
			if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1 AND status = 'resolved'`,
				main); n != 1 {
				t.Fatalf("run %d: the main alert group is not resolved", run)
			}
			if n := e.count(t, `SELECT count(*) FROM stored_snapshots WHERE state = 'failed'`); n != 0 {
				t.Fatalf("run %d: %d snapshots failed", run, n)
			}
		}
	})
}

// TestIntegrationAttachedWalk changes a main Alert Group and its attached one in a single batch. The first
// releases the second, whose own change must preserve the release and advance its Timeline sequence again.
func TestIntegrationAttachedWalk(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		for _, walk := range []string{"move", "minimum severity"} {
			t.Run(walk, func(t *testing.T) {
				e := setup(t, s)
				ctx := t.Context()
				w := e.withWindows(t)
				r := e.route(t, "db", "db", "alertname", "pod")
				for _, pod := range []string{"main", "later"} {
					e.process(t, gk, alert("firing", "2026-10-07T11:00:00Z", "alertname", "DiskFull", "pod", pod,
						"team", "db", "severity", "warning"))
				}
				main, later := e.groupOf(t, "main"), e.groupOf(t, "later")
				ivan := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAJ1", "ivan"), "SRAAAAAAAAAAJ1"),
					Transport: audit.TransportAPI, Permissions: []auth.Permission{groups.PermissionAttach}}
				if _, err := e.groups.Attach(ctx, ivan, later, main); err != nil {
					t.Fatal(err)
				}
				w.open(t, maintenance.ObjectRoute, r.PublicID, e.clock.Now(), e.clock.Now().Add(time.Hour), true)
				w.fire(t)
				w.walk(t)
				if len(w.keptBy(t, later)) != 1 {
					t.Fatal("the attached alert group is not kept back")
				}
				seq := e.count(t, `SELECT event_seq FROM alert_groups WHERE public_id = $1`, later)
				e.clock.Advance(time.Minute)
				if walk == "move" {
					n, err := e.groups.MoveOpenAlertGroups(ctx, groups.Requester{Actor: audit.System,
						Transport: audit.TransportSystem}, r.PublicID)
					if err != nil || n != 2 {
						t.Fatalf("moved %d: %v", n, err)
					}
				} else {
					in := routing.Input{Name: r.Name, GroupKey: r.GroupKey, Policy: r.Policy, Matchers: r.Matchers,
						MinimumSeverity: new(routing.MinimumCritical)}
					if _, err := e.routes.Update(ctx, by, r.PublicID, nil, in); err != nil {
						t.Fatal(err)
					}
					w.walk(t)
				}
				if len(w.keptBy(t, later)) != 0 || len(w.keptBy(t, main)) != 0 ||
					e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id IN ($1, $2) AND kept_back`, main, later) != 0 ||
					e.count(t, `SELECT event_seq FROM alert_groups WHERE public_id = $1`, later) != seq+2 ||
					e.count(t, `SELECT count(DISTINCT x.event_seq) FROM timeline_entries x JOIN alert_groups g
						ON g.id = x.alert_group_id WHERE g.public_id = $1 AND x.event_seq > $2`, later, seq) != 2 {
					t.Errorf("the walk lost the release: %v, %v", w.keptBy(t, later), e.events(t, later))
				}
			})
		}
	})
}

// TestIntegrationAttachedKeptBack is C-34.FR-8 and FR-13 as revised (journal D768, D770), C-37.FR-3, FR-7, FR-8 and
// C-37.AC-13 on PostgreSQL, through the timers of the windows and the batches of their work rows, two Alert Groups a
// batch: pay, of the Route payments, created first, is attached to main, of the Route db, which three Alert Groups of
// db follow by id, so that the release of main's window lists pay in its first batch and main in its second. The
// window W on db keeps main back and pay with it, Quietly, naming W; a window P on payments keeps nothing more back
// while pay is attached; W closed early releases pay with main, in the same transaction, Quietly, with window_closed;
// pay detached while P is active is kept back by P; attached again to main, which nothing keeps back, it is released
// with the cause attached; detached again, it is kept back by P, and the close of P releases it Loudly.
func TestIntegrationAttachedKeptBack(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		w := e.withWindows(t)
		db := e.route(t, "db", "db", "alertname", "pod")
		payments := e.route(t, "payments", "pay", "alertname", "pod")
		ivan := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAJ1", "ivan"), "SRAAAAAAAAAAJ1"),
			Transport: audit.TransportAPI, Permissions: []auth.Permission{groups.PermissionAttach}}
		const s1 = "2026-10-07T11:00:00Z"
		fire := func(team, pod string) string {
			e.process(t, gk, alert("firing", s1, "alertname", "DiskFull", "team", team, "pod", pod))
			return e.groupOf(t, pod)
		}
		pay := fire("pay", "pay")
		for _, pod := range []string{"d1", "d2"} {
			fire("db", pod)
		}
		main := fire("db", "main")
		if _, err := e.d.Pool.Exec(ctx, `UPDATE alert_groups SET first_published_at = $1`, e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := e.groups.Attach(ctx, ivan, pay, main); err != nil {
			t.Fatal(err)
		}
		minutes := func(n int) time.Time { return e.clock.Now().Add(time.Duration(n) * time.Minute) }
		win := w.open(t, maintenance.ObjectRoute, db.PublicID, e.clock.Now(), minutes(30), false)
		w.fire(t)
		w.walk(t)
		if got := w.system(t, pay); !slices.Equal(got, []string{"maintenance_started/quiet//" + win.PublicID}) ||
			!slices.Equal(w.keptBy(t, pay), []string{win.PublicID}) {
			t.Errorf("pay with the main alert group kept back: %v", got)
		}
		e.clock.Advance(time.Minute)
		p := w.open(t, maintenance.ObjectRoute, payments.PublicID, e.clock.Now(), minutes(60), false)
		w.fire(t)
		w.walk(t)
		if got := w.system(t, pay); len(got) != 1 || !slices.Equal(w.keptBy(t, pay), []string{win.PublicID}) {
			t.Errorf("pay after the start of its own route's window: %v", got)
		}

		e.clock.Advance(time.Minute)
		if _, err := w.windows.End(ctx, w.by, win.PublicID); err != nil {
			t.Fatal(err)
		}
		w.walk(t)
		if got := w.system(t, pay); !slices.Equal(got[1:], []string{"maintenance_ended/quiet/window_closed/" +
			win.PublicID}) || len(w.keptBy(t, pay)) != 0 || len(w.keptBy(t, main)) != 0 {
			t.Errorf("pay after the close: %v", got)
		}
		if n := e.count(t, `SELECT count(DISTINCT x.xmin::text) FROM timeline_entries x
			JOIN alert_groups g ON g.id = x.alert_group_id
			WHERE g.public_id IN ($1, $2) AND x.event = 'maintenance_ended'`, pay, main); n != 1 {
			t.Errorf("released in %d transactions", n)
		}
		if n := e.count(t, `SELECT count(*) FROM open_group_updates`); n != 0 {
			t.Errorf("%d rows left after the close", n)
		}
		// The three of db and pay, which followed main, are counted at the start and at the close.
		if got := w.logged("maintenance_window_started", win.PublicID); len(got) != 1 ||
			!strings.Contains(got[0], `"affected_count":4`) {
			t.Errorf("logged the start %v", got)
		}
		if got := w.logged("maintenance_window_ended", win.PublicID); len(got) != 1 ||
			!strings.Contains(got[0], `"cause":"window_closed","affected_count":4`) {
			t.Errorf("logged the close %v", got)
		}

		// Detached while P is active, pay is kept back by it; attached to main, which nothing keeps back, released.
		if _, err := e.groups.Detach(ctx, ivan, pay); err != nil {
			t.Fatal(err)
		}
		if got := w.system(t, pay); got[len(got)-1] != "maintenance_started/quiet//"+p.PublicID ||
			!slices.Equal(w.keptBy(t, pay), []string{p.PublicID}) {
			t.Errorf("pay detached: %v", got)
		}
		if _, err := e.groups.Attach(ctx, ivan, pay, main); err != nil {
			t.Fatal(err)
		}
		if got := w.system(t, pay); got[len(got)-1] != "maintenance_ended/quiet/attached/"+p.PublicID ||
			len(w.keptBy(t, pay)) != 0 {
			t.Errorf("pay attached again: %v", got)
		}
		if _, err := e.groups.Detach(ctx, ivan, pay); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		if _, err := w.windows.End(ctx, w.by, p.PublicID); err != nil {
			t.Fatal(err)
		}
		w.walk(t)
		if got := w.system(t, pay); got[len(got)-1] != "maintenance_ended/loud/window_closed/"+p.PublicID ||
			len(w.keptBy(t, pay)) != 0 {
			t.Errorf("pay after the close of its own window: %v", got)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries x JOIN alert_groups g ON g.id = x.alert_group_id
			WHERE g.public_id = $1 AND x.event = 'maintenance_started' AND x.actor_kind = 'system'
			AND x.transport = 'system'`, pay); n != 3 {
			t.Errorf("%d maintenance_started by Muster", n)
		}
	})
}

// groupsCode is the code of a refusal of the dispatcher, empty for none, and the error otherwise.
func groupsCode(err error) string {
	if r, ok := errors.AsType[*groups.RefusedError](err); ok {
		return r.Code
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// abortFirstTx makes PostgreSQL abort the first transaction after all writes, including the Audit log. This
// exercises the rollback and retry for either victim of a deadlock without depending on which one PostgreSQL picks.
type abortFirstTx struct {
	groups.Store
	attempts int
}

func (s *abortFirstTx) InTx(ctx context.Context, f func(groups.Queries) error) error {
	s.attempts++
	return s.Store.InTx(ctx, func(q groups.Queries) error {
		if err := f(q); err != nil {
			return err
		}
		if s.attempts == 1 {
			_, err := q.DB().Exec(ctx, `DO $$ BEGIN RAISE SQLSTATE '40P01'; END $$`)
			return err
		}
		return nil
	})
}

// abortFirstDisable forces the same rollback when the transaction releasing both Owners is the victim.
type abortFirstDisable struct {
	users.AdminStore
	attempts int
}

func (s *abortFirstDisable) InTx(ctx context.Context, f func(users.AdminQueries) error) error {
	s.attempts++
	return s.AdminStore.InTx(ctx, func(q users.AdminQueries) error {
		if err := f(q); err != nil {
			return err
		}
		if s.attempts == 1 {
			_, err := q.Tx().Exec(ctx, `DO $$ BEGIN RAISE SQLSTATE '40P01'; END $$`)
			return err
		}
		return nil
	})
}

// TestIntegrationAttachAndMove gives the main Alert Group the larger id. An Attach and a move of the Route can
// then lock the pair in opposite orders. Each retries a 40P01 with just one Audit log entry and one set of effects.
// The Owner is locked against Disable until Attach commits, so Disable then releases both acknowledgements.
func TestIntegrationAttachAndMove(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		route := e.route(t, "db", "db", "alertname", "pod")
		const start = "2026-10-07T11:00:00Z"
		e.process(t, gk, alert("firing", start, "alertname", "DiskFull", "team", "db", "pod", "a"),
			alert("firing", start, "alertname", "DiskFull", "team", "db", "pod", "b"))
		g, main := e.groupOf(t, "a"), e.groupOf(t, "b")
		if e.groupID(t, g) > e.groupID(t, main) {
			main, g = g, main
		}
		ivan := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAJ1", "ivan"), "SRAAAAAAAAAAJ1"),
			Transport: audit.TransportUI, Permissions: []auth.Permission{groups.PermissionAcknowledge}}
		bob := groups.Caller{Actor: audit.User(e.user(t, "SRAAAAAAAAAAB0", "bob"), "SRAAAAAAAAAAB0"),
			Transport: audit.TransportUI, Permissions: []auth.Permission{groups.PermissionAttach}}
		if _, err := e.groups.Acknowledge(ctx, ivan, main); err != nil {
			t.Fatal(err)
		}

		store := &abortFirstTx{Store: groups.NewStore(e.d.Pool)}
		log := logging.New(e.log, logging.LevelInfo)
		writer := audit.NewWriter(log, e.clock)
		service := groups.New(groups.Config{OrgID: e.orgID, Store: store, Audit: writer, Business: e.clock,
			Real: e.real, Log: log})
		var committed int
		service.SetRerender(func(ctx context.Context, _ groups.DBTX, r groups.Rendering) error {
			r.After(func(context.Context) { committed++ })
			if r.Group.PublicID == main {
				// The updates worker cannot start a batch of name or Account link changes before Attach commits.
				var acquired bool
				if err := e.d.Pool.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1::int, hashint8($2::bigint))`,
					db.TeamEvaluationLockClass, e.orgID).Scan(&acquired); err != nil {
					return fmt.Errorf("check the team evaluation lock: %w", err)
				}
				if acquired {
					return errors.New("the updates worker could list the alert groups before Attach committed")
				}
				// FOR NO KEY UPDATE conflicts with FOR SHARE, but not the foreign key's FOR KEY SHARE.
				_, err := e.d.Pool.Exec(ctx, `SELECT id FROM users WHERE org_id = $1 AND id = $2
					FOR NO KEY UPDATE NOWAIT`, e.orgID, ivan.Actor.ID)
				if err == nil {
					return errors.New("the prospective owner was not locked")
				}
				if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "55P03" {
					return fmt.Errorf("check the prospective owner's lock: %w", err)
				}
			}
			return nil
		})
		if _, err := service.Attach(ctx, bob, g, main); err != nil || store.attempts != 2 || committed != 2 {
			t.Fatalf("attach: %v, %d attempts, %d committed renderings", err, store.attempts, committed)
		}
		status := &abortFirstDisable{AdminStore: users.NewAdminStore(e.d.Pool)}
		admin := users.NewAdmin(e.orgID, status, writer, e.clock, &url.URL{Scheme: "http", Host: "localhost"})
		admin.SetOwnerReleaser(e.groups)
		if _, err := admin.Disable(ctx, users.Requester{Actor: audit.System, Transport: audit.TransportSystem},
			ivan.Actor.PublicID); err != nil || status.attempts != 2 {
			t.Fatalf("disable: %v, %d attempts", err, status.attempts)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE public_id IN ($1, $2)
			AND status = 'firing' AND owner_user_id IS NULL AND first_acknowledged_by_user_id = $3`,
			g, main, ivan.Actor.ID); n != 2 {
			t.Fatalf("Disable released %d of the two acknowledgements", n)
		}

		store.attempts, committed = 0, 0
		service.SetRerender(func(_ context.Context, _ groups.DBTX, r groups.Rendering) error {
			r.After(func(context.Context) { committed++ })
			return nil
		})
		n, err := service.MoveOpenAlertGroups(ctx, groups.Requester{Actor: audit.System,
			Transport: audit.TransportSystem}, route.PublicID)
		if err != nil || n != 2 || store.attempts != 2 || committed != 2 {
			t.Fatalf("moved %d: %v, %d attempts, %d committed renderings", n, err, store.attempts, committed)
		}
		for _, action := range []string{groups.ActionAttached, groups.ActionOpenAlertGroupsMoved, audit.ActionUserDisabled} {
			if n := e.count(t, `SELECT count(*) FROM audit_log WHERE action = $1`, action); n != 1 {
				t.Errorf("%s: %d audit entries", action, n)
			}
		}
		for _, id := range []string{main, g} {
			if n := e.count(t, `SELECT count(*) FROM timeline_entries t JOIN alert_groups g ON g.id = t.alert_group_id
				WHERE g.public_id = $1 AND t.event = 'moved_to_default_route'`, id); n != 1 {
				t.Errorf("%s: %d entries for the move", id, n)
			}
		}
	})
}
