// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package routing_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/db/dbtest/migrated"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/integrations"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
)

func TestMain(m *testing.M) {
	os.Exit(dbtest.Main(context.Background(), m))
}

var t0 = time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)

var by = routing.Requester{Actor: audit.System, Transport: audit.TransportSystem}

type env struct {
	d      *db.DB
	orgID  int64
	svc    *routing.Service
	intID  int64
	nextFP int
}

func setup(t *testing.T, s dbtest.Server) *env {
	t.Helper()
	ctx := t.Context()
	conn := config.Database{URL: logging.Secret(migrated.NewDatabase(t, s)), SSLMode: "disable"}
	d, err := db.Open(ctx, conn, conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	logger := logging.New(&bytes.Buffer{}, logging.LevelInfo)
	if err := organization.Ensure(ctx, organization.NewStore(d.Pool), logger, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `CREATE TABLE audit_log_p202610 PARTITION OF audit_log
		FOR VALUES FROM ('2026-10-01 00:00:00+00') TO ('2026-11-01 00:00:00+00')`); err != nil {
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
	for range 2 {
		if err := routing.EnsureDefault(ctx, store, org.ID, t0); err != nil {
			t.Fatal(err)
		}
	}
	c := clock.NewManual(t0)
	e := &env{d: d, orgID: org.ID,
		svc: routing.New(routing.Config{OrgID: org.ID, Store: store, Audit: audit.NewWriter(logger, c), Business: c})}
	if err := d.Pool.QueryRow(ctx, `SELECT id FROM integrations WHERE builtin`).Scan(&e.intID); err != nil {
		t.Fatal(err)
	}
	return e
}

// alert inserts a firing Alert with the labels and returns its id.
func (e *env) alert(t *testing.T, labels string) int64 {
	t.Helper()
	e.nextFP++
	var id int64
	if err := e.d.Pool.QueryRow(t.Context(), `INSERT INTO alerts (org_id, integration_id, fingerprint, labels,
		annotations, status, starts_at, fired_at, first_seen_at, last_seen_at, updated_at)
		VALUES ($1, $2, $3, $4, '{}', 'firing', $5, $5, $5, $5, $5) RETURNING id`, e.orgID, e.intID,
		fmt.Sprintf("%016x", e.nextFP), labels, t0).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// route routes the Alerts in one transaction, as processing hands them over.
func (e *env) route(t *testing.T, r *routing.Router, ids ...int64) ingest.Routed {
	t.Helper()
	changes := make([]ingest.AlertChange, len(ids))
	for i, id := range ids {
		changes[i] = ingest.AlertChange{Kind: ingest.ChangeFired, AlertID: id}
	}
	var out ingest.Routed
	if err := pgx.BeginFunc(t.Context(), e.d.Pool, func(tx pgx.Tx) error {
		var err error
		out, err = r.AlertChanges(t.Context(), tx, changes)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// routeOf is the Route name, Severity level and raw value recorded on the Alert.
func (e *env) routeOf(t *testing.T, id int64) string {
	t.Helper()
	var name, level, raw *string
	if err := e.d.Pool.QueryRow(t.Context(), `SELECT r.name, a.severity_level, a.severity_raw FROM alerts a
		LEFT JOIN routes r ON r.id = a.route_id WHERE a.id = $1`, id).Scan(&name, &level, &raw); err != nil {
		t.Fatal(err)
	}
	s := func(p *string) string {
		if p == nil {
			return "-"
		}
		return *p
	}
	return s(name) + "/" + s(level) + "/" + s(raw)
}

func ptr[T any](v T) *T { return &v }

func names(list routing.List) string {
	var out []string
	for _, r := range list.Routes {
		out = append(out, r.Name)
	}
	return strings.Join(out, ",")
}

func input(name string, ms ...routing.Matcher) routing.Input {
	p := routing.Profiles()[0]
	return routing.Input{Name: name, Matchers: ms, GroupKey: p.GroupKey, Policy: p.Policy}
}

// TestIntegrationRoutes is C-08.FR-1, FR-3, FR-9 and FR-10 on PostgreSQL: the Default route exists once and is last,
// creation goes before it, the list ETag guards a reorder, a reorder that names the Default route or another set
// changes nothing, the names are unique among Routes that are not deleted, and a deleted Route leaves the list.
func TestIntegrationRoutes(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		a, err := e.svc.Create(ctx, by, input("A", routing.Matcher{Label: "severity", Op: "=", Value: "critical"}))
		if err != nil {
			t.Fatal(err)
		}
		b, err := e.svc.Create(ctx, by, input("B", routing.Matcher{Label: "team", Op: "=", Value: "x"},
			routing.Matcher{Label: "pod", Op: "=~", Value: "api-.*"}))
		if err != nil {
			t.Fatal(err)
		}
		list, err := e.svc.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if names(list) != "A,B,Default" || list.Version != 3 || len(list.Routes[1].Matchers) != 2 ||
			list.Routes[1].Matchers[1].Value != "api-.*" || list.Routes[2].Position != 2 || len(list.Routes[2].Matchers) != 0 {
			t.Fatalf("list %s %d %+v", names(list), list.Version, list.Routes)
		}
		if _, err := e.svc.Create(ctx, by, input("A")); !errors.Is(err, routing.ErrNameTaken) {
			t.Errorf("taken = %v", err)
		}
		def := list.Routes[2]
		v := list.Version
		if _, err := e.svc.Reorder(ctx, by, &v, []string{b.PublicID, a.PublicID, def.PublicID}); !errors.Is(err,
			routing.ErrDefaultImmutable) {
			t.Errorf("default = %v", err)
		}
		if _, err := e.svc.Reorder(ctx, by, &v, []string{b.PublicID}); err == nil {
			t.Error("a reorder of another set")
		}
		stale := v - 1
		if _, err := e.svc.Reorder(ctx, by, &stale, []string{b.PublicID, a.PublicID}); !errors.Is(err,
			routing.ErrVersionMismatch) {
			t.Errorf("stale = %v", err)
		}
		got, err := e.svc.Reorder(ctx, by, &v, []string{b.PublicID, a.PublicID})
		if err != nil || names(got) != "B,A,Default" || got.Version != v+1 {
			t.Fatalf("reorder %s %d %v", names(got), got.Version, err)
		}
		if r, err := e.svc.Get(ctx, a.PublicID); err != nil || r.Position != 1 {
			t.Errorf("get A %+v %v", r, err)
		}
		if err := e.svc.Delete(ctx, by, def.PublicID, nil); !errors.Is(err, routing.ErrDefaultImmutable) {
			t.Errorf("delete default = %v", err)
		}
		if err := e.svc.Delete(ctx, by, b.PublicID, nil); err != nil {
			t.Fatal(err)
		}
		if after, _ := e.svc.List(ctx); names(after) != "A,Default" || after.Version != v+2 {
			t.Errorf("after the deletion %s %d", names(after), after.Version)
		}
		if _, err := e.svc.Create(ctx, by, input("B")); err != nil {
			t.Errorf("the name of a deleted route = %v", err)
		}
		in := input("A2", routing.Matcher{Label: "team", Op: "!~", Value: "db|web"})
		in.MinimumSeverity = new(routing.MinimumCritical)
		u, err := e.svc.Update(ctx, by, a.PublicID, nil, in)
		if err != nil || u.Name != "A2" || !u.Urgent || u.MinimumSeverity != routing.MinimumCritical || u.Version != 2 ||
			len(u.Matchers) != 1 || u.Matchers[0].Op != "!~" {
			t.Errorf("update %+v %v", u, err)
		}
		// routes.urgent is written as the Minimum severity critical, for the 0.1 replicas of a rolling update.
		var urgent bool
		if err := e.d.Pool.QueryRow(ctx, `SELECT urgent FROM routes WHERE public_id = $1`, a.PublicID).Scan(
			&urgent); err != nil || !urgent {
			t.Errorf("routes.urgent = %v, %v", urgent, err)
		}
		var entries int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action LIKE 'route.%'`).Scan(
			&entries); err != nil || entries != 6 {
			t.Errorf("%d audit entries, %v", entries, err)
		}
	})
}

// TestIntegrationRouter is C-08.FR-3, FR-6, FR-8 and FR-13 with C-08.AC-1 and AC-9 on PostgreSQL: the first Route in
// evaluation order takes a newly firing Alert, a reorder made through another replica's service applies to the next
// one at once, ties go to the older Route, and the Severity level follows the default mapping.
func TestIntegrationRouter(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		router := routing.NewRouter(e.orgID)
		a, _ := e.svc.Create(ctx, by, input("A", routing.Matcher{Label: "severity", Op: "=", Value: "critical"}))
		b, _ := e.svc.Create(ctx, by, input("B", routing.Matcher{Label: "team", Op: "=", Value: "x"}))
		one := e.alert(t, `{"severity":"critical","team":"x"}`)
		p5 := e.alert(t, `{"severity":"P5"}`)
		none := e.alert(t, `{"severity":"none"}`)
		missing := e.alert(t, `{"k":"v"}`)
		got := e.route(t, router, one, p5, none, missing)
		if len(got.IDs) != 2 || got.PublicIDs[0] != a.PublicID {
			t.Errorf("routed %+v", got)
		}
		for id, want := range map[int64]string{one: "A/critical/-", p5: "Default/warning/P5", none: "Default/info/-",
			missing: "Default/info/-"} {
			if g := e.routeOf(t, id); g != want {
				t.Errorf("alert %d = %s, want %s", id, g, want)
			}
		}
		list, _ := e.svc.List(ctx)
		if _, err := e.svc.Reorder(ctx, by, &list.Version, []string{b.PublicID, a.PublicID}); err != nil {
			t.Fatal(err)
		}
		two := e.alert(t, `{"severity":"critical","team":"x"}`)
		e.route(t, router, two)
		if e.routeOf(t, two) != "B/critical/-" || e.routeOf(t, one) != "A/critical/-" {
			t.Errorf("after the reorder %s %s", e.routeOf(t, two), e.routeOf(t, one))
		}
		if _, err := e.d.Pool.Exec(ctx, `UPDATE routes SET position = 0 WHERE NOT is_default`); err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.Pool.Exec(ctx, `UPDATE organizations SET route_order_version = route_order_version + 1`); err != nil {
			t.Fatal(err)
		}
		three := e.alert(t, `{"severity":"critical","team":"x"}`)
		e.route(t, router, three)
		if e.routeOf(t, three) != "A/critical/-" {
			t.Errorf("a tie went to %s", e.routeOf(t, three))
		}
	})
}

// TestIntegrationPreviewAndSuggestions is C-08.FR-5 and FR-11 on PostgreSQL: the preview reads the webhook Stored
// Snapshots of the period across day partitions and Integrations, each distinct body once, the failed and internal
// ones left out, with the current Static labels; heartbeat_lost applies to an Integration with its Heartbeat on, and
// accepting it puts the Route at the top of the list once, however many accept it at the same time.
func TestIntegrationPreviewAndSuggestions(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		for _, day := range []string{"20261005", "20261006", "20261007"} {
			d, _ := time.Parse("20060102", day)
			next := d.AddDate(0, 0, 1)
			for _, stmt := range []string{
				`CREATE TABLE stored_snapshots_p` + day + ` PARTITION OF stored_snapshots FOR VALUES FROM ('` +
					d.Format(time.RFC3339) + `') TO ('` + next.Format(time.RFC3339) + `')`,
				`CREATE TABLE snapshot_bodies_p` + day + ` PARTITION OF snapshot_bodies FOR VALUES FROM ('` +
					d.Format(time.DateOnly) + `') TO ('` + next.Format(time.DateOnly) + `')`,
			} {
				if _, err := e.d.Pool.Exec(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
		}
		integration := func(publicID, name, static string, heartbeat bool) int64 {
			t.Helper()
			state := "not_configured"
			if heartbeat {
				state = "waiting"
			}
			var id int64
			if err := e.d.Pool.QueryRow(ctx, `INSERT INTO integrations (org_id, public_id, name, connection_mode,
				static_labels, duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state,
				created_at, updated_at) VALUES ($1, $2, $3, 'webhook_only', $4, 45, $5, 300, $6, $7, $7) RETURNING id`,
				e.orgID, publicID, name, static, heartbeat, state, t0).Scan(&id); err != nil {
				t.Fatal(err)
			}
			return id
		}
		pv := integration("NTAAAAAAAAAAAA", "pv", `{"env":"prod"}`, false)
		other := integration("NTBBBBBBBBBBBB", "other", `{}`, false)
		c := clock.NewManual(t0)
		snapshots := ingest.New(e.orgID, ingest.NewStore(e.d.Pool), c)
		body := func(alerts ...string) []byte {
			var wire []string
			for _, a := range alerts {
				name, cluster, _ := strings.Cut(a, ":")
				labels := `"alertname":"Disk","node":"` + name + `"`
				if cluster != "" {
					labels += `,"cluster":"` + cluster + `"`
				}
				wire = append(wire, `{"status":"firing","labels":{`+labels+`},"startsAt":"2026-10-06T00:00:00Z"}`)
			}
			return []byte(`{"groupKey":"{}:{}","status":"firing","alerts":[` + strings.Join(wire, ",") + `]}`)
		}
		store := func(at time.Time, integrationID int64, b []byte) {
			t.Helper()
			c.Set(at)
			if _, err := snapshots.Store(ctx, ingest.Received{IntegrationID: integrationID, Body: b}); err != nil {
				t.Fatal(err)
			}
		}
		repeat := body("a1:a", "m1")
		store(t0.Add(-60*time.Hour), pv, body("old:a"))      // before the period
		store(t0.Add(-30*time.Hour), pv, repeat)             // yesterday's copy
		store(t0.Add(-20*time.Hour), pv, body("a2:a", "m2")) // yesterday
		store(t0.Add(-2*time.Hour), pv, repeat)              // today's copy of the same body
		store(t0.Add(-time.Hour), other, repeat)             // the same body of another Integration
		store(t0.Add(-50*time.Minute), pv, body("f1:f"))     // failed
		store(t0.Add(-40*time.Minute), pv, body("i1:i"))     // internal
		if _, err := e.d.Pool.Exec(ctx, `UPDATE stored_snapshots SET state = 'failed', processed_at = received_at,
			processing_error = 'x' WHERE received_at = $1`, t0.Add(-50*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.Pool.Exec(ctx, `UPDATE stored_snapshots SET source = 'internal' WHERE received_at = $1`,
			t0.Add(-40*time.Minute)); err != nil {
			t.Fatal(err)
		}
		c.Set(t0)
		var log bytes.Buffer
		logger := logging.New(&log, logging.LevelInfo)
		store2 := routing.NewStore(e.d.Pool)
		svc := routing.New(routing.Config{OrgID: e.orgID, Store: store2, Audit: audit.NewWriter(logger, c),
			Business: c, Real: c, Snapshots: snapshots, Log: logger})
		p, err := svc.Preview(ctx, routing.PreviewRequest{Matchers: []routing.Matcher{{Label: "alertname", Op: "=",
			Value: "Disk"}}, ProposedGroupKey: []string{"cluster", "env"}})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, ex := range p.Proposed.Examples {
			got = append(got, fmt.Sprintf("%s/%s=%d", ex.GroupKeyValues["cluster"], ex.GroupKeyValues["env"],
				ex.AlertCount))
		}
		if p.Truncated || p.Current != nil || strings.Join(got, " ") != "/prod=2 a/prod=2 /=1 a/=1" ||
			!strings.Contains(log.String(), `"snapshots_read":3`) {
			t.Errorf("preview %+v %v\n%s", p, got, log.String())
		}

		// heartbeat_lost, accepted at the top of the list.
		if list, err := svc.Suggestions(ctx, nil); err != nil || len(list) != 0 {
			t.Fatalf("without a heartbeat %+v, %v", list, err)
		}
		integration("NTCCCCCCCCCCCC", "hb", `{"team":"x"}`, true)
		if _, err := svc.Create(ctx, by, input("other", routing.Matcher{Label: "team", Op: "=", Value: "y"})); err != nil {
			t.Fatal(err)
		}
		if list, err := svc.Suggestions(ctx, nil); err != nil || len(list) != 1 {
			t.Fatalf("with a heartbeat %+v, %v", list, err)
		}
		// Two acceptances at once: the lock of the list lets one create the Route, and the other finds it obsolete.
		type result struct {
			rt  routing.Route
			err error
		}
		results := make(chan result, 2)
		for range 2 {
			go func() {
				rt, err := svc.AcceptSuggestion(ctx, by, routing.SuggestionHeartbeatLost, nil)
				results <- result{rt, err}
			}()
		}
		var rt routing.Route
		obsolete := 0
		for range 2 {
			r := <-results
			switch {
			case r.err == nil:
				rt = r.rt
			case errors.Is(r.err, routing.ErrSuggestionObsolete):
				obsolete++
			default:
				t.Fatal(r.err)
			}
		}
		if rt.PublicID == "" || obsolete != 1 {
			t.Fatalf("concurrent acceptances: %+v, %d obsolete", rt, obsolete)
		}
		list, err := svc.List(ctx)
		if err != nil || names(list) != "Muster: Heartbeat lost,other,Default" || rt.Position != 0 {
			t.Errorf("after accepting %s %+v %v", names(list), rt, err)
		}
		if _, err := svc.AcceptSuggestion(ctx, by, routing.SuggestionHeartbeatLost, nil); !errors.Is(err,
			routing.ErrSuggestionObsolete) {
			t.Errorf("accepted twice: %v", err)
		}
		var details string
		if err := e.d.Pool.QueryRow(ctx, `SELECT details::text FROM audit_log WHERE resource_public_id = $1`,
			rt.PublicID).Scan(&details); err != nil || details != `{"suggestion": "heartbeat_lost"}` {
			t.Errorf("audit details %s, %v", details, err)
		}

		// internal_alerts, with a Destination, accepted directly below the Route that takes MusterHeartbeatLost.
		var conn int64
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO connections (org_id, public_id, type, name,
			mattermost_server_url, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
			limiter_per_seconds, created_at, updated_at) VALUES ($1, 'CNAAAAAAAAAAA1', 'mattermost', 'bot',
			'https://mm.example.org', '\x00', 'k1', $2, 1000, 1, $2, $2) RETURNING id`, e.orgID, t0).Scan(
			&conn); err != nil {
			t.Fatal(err)
		}
		destination := func(publicID string, deleted bool) {
			t.Helper()
			var at *time.Time
			if deleted {
				at = &t0
			}
			if _, err := e.d.Pool.Exec(ctx, `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
				mattermost_team_id, mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health,
				deleted_at, created_at, updated_at) VALUES ($1, $2, 'mattermost', $2, $3, 'team', 'chan', '{}', 1000, 1,
				'healthy', $4, $5, $5)`, e.orgID, publicID, conn, at, t0); err != nil {
				t.Fatal(err)
			}
		}
		destination("DSAAAAAAAAAAA1", true)
		if list, err := svc.Suggestions(ctx, nil); err != nil || len(list) != 0 {
			t.Fatalf("with a deleted destination %+v, %v", list, err)
		}
		destination("DSAAAAAAAAAAA2", false)
		if list, err := svc.Suggestions(ctx, nil); err != nil || len(list) != 1 ||
			list[0].ID != routing.SuggestionInternalAlerts {
			t.Fatalf("with a destination %+v, %v", list, err)
		}
		rt, err = svc.AcceptSuggestion(ctx, by, routing.SuggestionInternalAlerts, []string{"DSAAAAAAAAAAA2"})
		if err != nil {
			t.Fatal(err)
		}
		list, err = svc.List(ctx)
		if err != nil || names(list) != "Muster: Heartbeat lost,Muster internal alerts,other,Default" ||
			rt.Position != 1 || !slices.Equal(rt.DestinationIDs, []string{"DSAAAAAAAAAAA2"}) {
			t.Errorf("after accepting internal_alerts %s %+v %v", names(list), rt, err)
		}
		if list, err := svc.Suggestions(ctx, nil); err != nil || len(list) != 0 {
			t.Errorf("after accepting both %+v, %v", list, err)
		}
	})
}

// TestIntegrationPreviewDelivery is C-26.FR-12 on Stored Snapshots and the real stores: the Route "Infrastructure"
// sent unsaved lists the Alert Group of payments in infra-notice by the Route and in payments-notice by the Team, that
// of devops in infra-critical only, and without "Also to the Teams from the label" the first in infra-notice only;
// Teams and Destinations come from the database, and the preview changes no Route.
func TestIntegrationPreviewDelivery(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		for _, name := range []string{"20261005", "20261006", "20261007"} {
			d, _ := time.Parse("20060102", name)
			next := d.AddDate(0, 0, 1)
			for _, stmt := range []string{
				`CREATE TABLE stored_snapshots_p` + name + ` PARTITION OF stored_snapshots FOR VALUES FROM ('` +
					d.Format(time.RFC3339) + `') TO ('` + next.Format(time.RFC3339) + `')`,
				`CREATE TABLE snapshot_bodies_p` + name + ` PARTITION OF snapshot_bodies FOR VALUES FROM ('` +
					d.Format(time.DateOnly) + `') TO ('` + next.Format(time.DateOnly) + `')`,
			} {
				if _, err := e.d.Pool.Exec(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
		}
		var integration int64
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO integrations (org_id, public_id, name, connection_mode,
			static_labels, duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state,
			created_at, updated_at) VALUES ($1, 'NTAAAAAAAAAAAA', 'pv', 'webhook_only', '{}', 45, false, 300,
			'not_configured', $2, $2) RETURNING id`, e.orgID, t0).Scan(&integration); err != nil {
			t.Fatal(err)
		}
		c := clock.NewManual(t0)
		snapshots := ingest.New(e.orgID, ingest.NewStore(e.d.Pool), c)
		alert := func(team, severity string) string {
			return `{"status":"firing","labels":{"alertname":"Disk","category":"infra","system":"k8s","team":"` + team +
				`","severity":"` + severity + `"},"startsAt":"2026-10-06T00:00:00Z"}`
		}
		c.Set(t0.Add(-time.Hour))
		if _, err := snapshots.Store(ctx, ingest.Received{IntegrationID: integration, Body: []byte(
			`{"groupKey":"{}:{}","status":"firing","alerts":[` + alert("payments", "warning") + `,` +
				alert("devops", "critical") + `]}`)}); err != nil {
			t.Fatal(err)
		}
		c.Set(t0)
		var conn int64
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO connections (org_id, public_id, type, name,
			mattermost_server_url, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
			limiter_per_seconds, created_at, updated_at) VALUES ($1, 'CNAAAAAAAAAAA1', 'mattermost', 'bot',
			'https://mm.example.org', '\x00', 'k1', $2, 1000, 1, $2, $2) RETURNING id`, e.orgID, t0).Scan(
			&conn); err != nil {
			t.Fatal(err)
		}
		dests := map[string]string{"infra-critical": "DSAAAAAAAAAAB1", "infra-notice": "DSAAAAAAAAAAB2",
			"payments-notice": "DSAAAAAAAAAAB3", "gone": "DSAAAAAAAAAAB4"}
		// In name order, so that the ids, which order the Destinations of a group, do not depend on the map.
		for _, name := range slices.Sorted(maps.Keys(dests)) {
			id := dests[name]
			var at *time.Time
			if name == "gone" {
				at = &t0
			}
			if _, err := e.d.Pool.Exec(ctx, `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
				mattermost_team_id, mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health,
				deleted_at, created_at, updated_at) VALUES ($1, $2, 'mattermost', $3, $4, 'team', 'chan', '{}', 1000,
				1, 'healthy', $5, $6, $6)`, e.orgID, id, name, conn, at, t0); err != nil {
				t.Fatal(err)
			}
		}
		for _, stmt := range []string{
			`INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
				VALUES ($1, 'TMAAAAAAAAAAA1', 'Payments', 'payments', $2, $2)`,
			`INSERT INTO team_destinations (org_id, team_id, destination_id, severity_condition, added_at)
				SELECT $1, t.id, d.id, 'below_critical', $2 FROM teams t, destinations d
				WHERE t.public_id = 'TMAAAAAAAAAAA1' AND d.public_id = 'DSAAAAAAAAAAB3'`,
			`UPDATE organizations SET teams_version = teams_version + 1 WHERE id = $1 AND $2::timestamptz IS NOT NULL`,
		} {
			if _, err := e.d.Pool.Exec(ctx, stmt, e.orgID, t0); err != nil {
				t.Fatal(err)
			}
		}
		var log bytes.Buffer
		logger := logging.New(&log, logging.LevelInfo)
		svc := routing.New(routing.Config{OrgID: e.orgID, Store: routing.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logger, c), Business: c, Real: c, Snapshots: snapshots, Log: logger})
		routes := func() string {
			var n string
			if err := e.d.Pool.QueryRow(ctx, `SELECT count(*) || '/' || coalesce(sum(version), 0) || '/' ||
				(SELECT count(*) FROM audit_log) FROM routes`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		before := routes()
		req := routing.PreviewRequest{Matchers: []routing.Matcher{{Label: "category", Op: "=", Value: "infra"}},
			ProposedGroupKey: []string{"alertname", "system", "team"}, DeliverToTeams: ptr(true),
			DestinationEntries: &[]routing.DestinationEntry{
				{DestinationID: dests["infra-critical"], Condition: routing.ConditionCritical},
				{DestinationID: dests["infra-notice"], Condition: routing.ConditionBelowCritical}}}
		line := func(p routing.Preview) string {
			var out []string
			for _, g := range p.Delivery.AlertGroups {
				var teams, ds []string
				for _, t := range g.Teams {
					teams = append(teams, t.Slug)
				}
				for _, d := range g.Destinations {
					var kinds []string
					for _, en := range d.Entries {
						kinds = append(kinds, en.Kind)
					}
					ds = append(ds, d.Destination.Name+":"+strings.Join(kinds, "+"))
				}
				out = append(out, strings.Join(teams, ",")+">"+g.SeverityLevel+">"+strings.Join(ds, ","))
			}
			slices.Sort(out)
			return strings.Join(out, " ")
		}
		p, err := svc.Preview(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if got := line(p); got != ">critical>infra-critical:route payments>warning>infra-notice:route,payments-notice:team" ||
			p.Delivery.SharedKeyWarning || len(p.Delivery.DestinationCounts) != 3 {
			t.Errorf("deliver to Teams: %s %+v", got, p.Delivery)
		}
		req.DeliverToTeams = ptr(false)
		if p, err = svc.Preview(ctx, req); err != nil ||
			line(p) != ">critical>infra-critical:route payments>warning>infra-notice:route" {
			t.Errorf("without deliver_to_teams: %s, %v", line(p), err)
		}
		req.DeliverToTeams, req.ProposedGroupKey = ptr(true), []string{"alertname"}
		if p, err = svc.Preview(ctx, req); err != nil || !p.Delivery.SharedKeyWarning ||
			line(p) != "payments>critical>infra-critical:route" {
			t.Errorf("a Group key without the Team label: %s %+v, %v", line(p), p.Delivery, err)
		}
		req.DestinationEntries = &[]routing.DestinationEntry{{DestinationID: dests["gone"]}}
		if _, err := svc.Preview(ctx, req); err == nil {
			t.Error("a deleted Destination")
		}
		if after := routes(); after != before {
			t.Errorf("the previews changed the Routes: %s, now %s", before, after)
		}

		// Another Organization's Route and Destination are unknown, and an empty list of entries on a saved Route
		// leaves the Teams alone.
		clone := func(table, publicID, filter string, org int64) {
			t.Helper()
			var cols []string
			rows, err := e.d.Pool.Query(ctx, `SELECT column_name FROM information_schema.columns
				WHERE table_name = $1 AND column_name NOT IN ('id', 'public_id', 'org_id') ORDER BY ordinal_position`, table)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var c string
				if err := rows.Scan(&c); err != nil {
					t.Fatal(err)
				}
				cols = append(cols, c)
			}
			rows.Close()
			list := strings.Join(cols, ", ")
			if _, err := e.d.Pool.Exec(ctx, `INSERT INTO `+table+` (org_id, public_id, `+list+`) SELECT $1, $2, `+list+
				` FROM `+table+` WHERE org_id = $3 AND `+filter, org, publicID, e.orgID); err != nil {
				t.Fatal(err)
			}
		}
		var other int64
		rows, err := e.d.Pool.Query(ctx, `SELECT column_name FROM information_schema.columns
			WHERE table_name = 'organizations' AND column_name NOT IN ('id', 'public_id') ORDER BY ordinal_position`)
		if err != nil {
			t.Fatal(err)
		}
		var orgCols []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatal(err)
			}
			orgCols = append(orgCols, c)
		}
		rows.Close()
		list := strings.Join(orgCols, ", ")
		if err := e.d.Pool.QueryRow(ctx, `INSERT INTO organizations (public_id, `+list+`) SELECT 'RGZZZZZZZZZZZZ', `+list+
			` FROM organizations WHERE id = $1 RETURNING id`, e.orgID).Scan(&other); err != nil {
			t.Fatal(err)
		}
		clone("routes", "RTZZZZZZZZZZZZ", "is_default", other)
		clone("destinations", "DSZZZZZZZZZZZZ", "public_id = 'DSAAAAAAAAAAB2'", other)
		req = routing.PreviewRequest{RouteID: "RTZZZZZZZZZZZZ", ProposedGroupKey: []string{"alertname"}}
		if _, err := svc.Preview(ctx, req); !errors.Is(err, routing.ErrNotFound) {
			t.Errorf("another Organization's Route: %v", err)
		}
		_, err = svc.Preview(ctx, routing.PreviewRequest{Matchers: []routing.Matcher{{Label: "category", Op: "=",
			Value: "infra"}}, ProposedGroupKey: []string{"alertname"}, DestinationEntries: &[]routing.DestinationEntry{
			{DestinationID: "DSZZZZZZZZZZZZ"}}})
		var fe *routing.FieldError
		if !errors.As(err, &fe) || fe.Code != routing.CodeUnknownID || fe.Pointer != "/destination_entries/0/destination_id" {
			t.Errorf("another Organization's Destination: %v", err)
		}

		in := input("infra", routing.Matcher{Label: "category", Op: "=", Value: "infra"})
		in.DeliverToTeams = ptr(true)
		in.DestinationEntries = &[]routing.DestinationEntry{
			{DestinationID: dests["infra-critical"], Condition: routing.ConditionCritical},
			{DestinationID: dests["infra-notice"], Condition: routing.ConditionBelowCritical}}
		saved, err := svc.Create(ctx, by, in)
		if err != nil {
			t.Fatal(err)
		}
		p, err = svc.Preview(ctx, routing.PreviewRequest{RouteID: saved.PublicID,
			ProposedGroupKey: []string{"alertname", "system", "team"}, DestinationEntries: &[]routing.DestinationEntry{}})
		if err != nil || p.Delivery == nil || line(p) != ">critical> payments>warning>payments-notice:team" {
			t.Errorf("an empty list of entries on a saved Route: %q, %v", line(p), err)
		}

		// C-26.FR-4, PRD scenario 4: a warning Alert and then a critical one of payments in one Alert Group, as the
		// Group key lacks the severity: it reaches infra-notice and payments-notice first and infra-critical after,
		// and all three stay, counted once each; the critical one first leaves only infra-critical.
		rise := func(category string, severities ...string) routing.Preview {
			t.Helper()
			for i, sev := range severities {
				at := t0.Add(-time.Duration(30-i) * time.Minute)
				c.Set(at)
				body := `{"groupKey":"{}:{}","status":"firing","alerts":[{"status":"firing","labels":{"alertname":"Disk",` +
					`"category":"` + category + `","system":"k8s","team":"payments","severity":"` + sev +
					`"},"startsAt":"` + at.Format(time.RFC3339) + `"}]}`
				if _, err := snapshots.Store(ctx, ingest.Received{IntegrationID: integration, Body: []byte(body)}); err != nil {
					t.Fatal(err)
				}
			}
			c.Set(t0)
			p, err := svc.Preview(ctx, routing.PreviewRequest{Matchers: []routing.Matcher{{Label: "category", Op: "=",
				Value: category}}, ProposedGroupKey: []string{"alertname", "system", "team"}, DeliverToTeams: ptr(true),
				DestinationEntries: &[]routing.DestinationEntry{
					{DestinationID: dests["infra-critical"], Condition: routing.ConditionCritical},
					{DestinationID: dests["infra-notice"], Condition: routing.ConditionBelowCritical}}})
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		// The Destinations are in the order of their ids, which the insertion order above leaves open.
		counts := func(p routing.Preview) string {
			var out []string
			for _, d := range p.Delivery.DestinationCounts {
				out = append(out, fmt.Sprintf("%s=%d", d.Destination.Name, d.AlertGroupCount))
			}
			slices.Sort(out)
			return strings.Join(out, ",")
		}
		sorted := func(p routing.Preview) string {
			head, dests, _ := strings.Cut(line(p), ">")
			level, list, _ := strings.Cut(dests, ">")
			parts := strings.Split(list, ",")
			slices.Sort(parts)
			return head + ">" + level + ">" + strings.Join(parts, ",")
		}
		p = rise("rise-up", "warning", "critical")
		if got := sorted(p); got != "payments>critical>infra-critical:route,infra-notice:route,payments-notice:team" ||
			counts(p) != "infra-critical=1,infra-notice=1,payments-notice=1" {
			t.Errorf("warning then critical: %s, %s", got, counts(p))
		}
		p = rise("rise-down", "critical", "warning")
		if got := sorted(p); got != "payments>critical>infra-critical:route" || counts(p) != "infra-critical=1" {
			t.Errorf("critical then warning: %s, %s", got, counts(p))
		}
	})
}

// TestIntegrationSeverityMappingChange is C-20.FR-2 and AC-3 on routing: after the Organization maps P1 to critical
// through its settings, the same Router routes a new Alert with severity="P1" as critical in its next evaluation, without
// an invalidation of its own, while the Alert routed before keeps the level warning and its raw value.
func TestIntegrationSeverityMappingChange(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		e := setup(t, s)
		router := routing.NewRouter(e.orgID)
		before := e.alert(t, `{"alertname":"Disk","severity":"P1"}`)
		e.route(t, router, before)
		if got := e.routeOf(t, before); got != "Default/warning/P1" {
			t.Fatalf("before the mapping = %s", got)
		}
		c := clock.NewManual(t0)
		settings := organization.NewService(e.orgID, organization.NewSettingsStore(e.d.Pool),
			audit.NewWriter(logging.New(&bytes.Buffer{}, logging.LevelInfo), c), c)
		o, err := settings.Get(ctx)
		if err != nil {
			t.Fatal(err)
		}
		in := organization.Input{Name: o.Name, TimeZone: o.TimeZone, SeverityLabel: o.SeverityLabel,
			SeverityMapping: append(slices.Clone(o.SeverityMapping), organization.SeverityMapping{Value: "P1",
				Level: organization.SeverityCritical}),
			SeverityStyles: o.SeverityStyles, CriticalIsUrgent: o.CriticalIsUrgent, InstanceLabels: o.InstanceLabels,
			Retention: o.Retention, TOTPRequired: o.TOTPRequired,
			OIDCTokenGraceSeconds: int64(o.OIDCTokenGrace / time.Second)}
		if _, err := settings.Update(ctx, audit.System, audit.TransportAPI, netip.Addr{}, &o.Version, in); err != nil {
			t.Fatal(err)
		}
		after := e.alert(t, `{"alertname":"Disk","severity":"P1","host":"b"}`)
		e.route(t, router, after)
		if got := e.routeOf(t, after); got != "Default/critical/-" {
			t.Errorf("after the mapping = %s", got)
		}
		if got := e.routeOf(t, before); got != "Default/warning/P1" {
			t.Errorf("the Alert routed before = %s", got)
		}
	})
}

// loudOf is the Loud and Quiet settings of the Route publicID as stored, "events/remove".
func (e *env) loudOf(t *testing.T, publicID string) string {
	t.Helper()
	var events []string
	var remove bool
	if err := e.d.Pool.QueryRow(t.Context(), `SELECT loud_events, new_alerts_remove_ack FROM routes
		WHERE org_id = $1 AND public_id = $2`, e.orgID, publicID).Scan(&events, &remove); err != nil {
		t.Fatal(err)
	}
	return strings.Join(events, ",") + "/" + fmt.Sprint(remove)
}

// TestIntegrationRouteLoudAndQuiet is C-36.FR-1, FR-8 to FR-10, AC-1 and AC-8 on PostgreSQL: the Default route
// stores the Loud and Quiet settings of Paging; a creation without them stores those of Paging and one from
// Informational its own; an update with a stale version changes nothing, one without the fields keeps them, and
// turning the ack timeout on or off keeps every Loud event; a Loud event listed twice is refused before the database,
// whose CHECK refuses a name outside the seven; the Audit log has the diff of both fields; an empty list is stored and
// read as empty.
func TestIntegrationRouteLoudAndQuiet(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		seven := "new_alert_group,new_alerts,reopen,ack_timeout,snooze_ended,rise_to_urgent,storm_started/false"
		list, err := e.svc.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := e.loudOf(t, list.Routes[0].PublicID); !list.Routes[0].IsDefault || got != seven {
			t.Errorf("the Default route stores %s", got)
		}
		left := input("left")
		left.Policy.LoudEvents, left.KeepNewAlertsRemoveAck = nil, true
		created, err := e.svc.Create(ctx, by, left)
		if err != nil || e.loudOf(t, created.PublicID) != seven || len(created.Policy.LoudEvents) != 7 {
			t.Errorf("created without them: %s, %v", e.loudOf(t, created.PublicID), err)
		}
		info := input("certificates")
		info.Policy = routing.Profiles()[1].Policy
		r, err := e.svc.Create(ctx, by, info)
		if err != nil || e.loudOf(t, r.PublicID) != "new_alert_group/false" {
			t.Fatalf("informational: %v", err)
		}

		in := input("certificates")
		in.Policy = r.Policy
		in.Policy.LoudEvents, in.Policy.NewAlertsRemoveAck = []string{"reopen", "ack_timeout"}, true
		stale := r.Version + 1
		if _, err := e.svc.Update(ctx, by, r.PublicID, &stale, in); !errors.Is(err, routing.ErrVersionMismatch) ||
			e.loudOf(t, r.PublicID) != "new_alert_group/false" {
			t.Errorf("stale = %v, stored %s", err, e.loudOf(t, r.PublicID))
		}
		u, err := e.svc.Update(ctx, by, r.PublicID, &r.Version, in)
		if err != nil || e.loudOf(t, r.PublicID) != "reopen,ack_timeout/true" || u.Version != r.Version+1 {
			t.Fatalf("update: %s, %v", e.loudOf(t, r.PublicID), err)
		}
		var diff string
		if err := e.d.Pool.QueryRow(ctx, `SELECT (SELECT jsonb_agg(c ORDER BY c->>'pointer') FROM jsonb_array_elements(diff) c)
			FROM audit_log WHERE org_id = $1 AND action = 'route.updated' AND resource_public_id = $2
			ORDER BY id DESC LIMIT 1`, e.orgID, r.PublicID).Scan(&diff); err != nil {
			t.Fatal(err)
		}
		if diff != `[{"after": ["reopen", "ack_timeout"], "before": ["new_alert_group"], "pointer": "/policy/loud_events"}, `+
			`{"after": true, "before": false, "pointer": "/policy/new_alerts_remove_ack"}]` {
			t.Errorf("audit diff %s", diff)
		}

		keep := input("certificates")
		keep.Policy = u.Policy
		keep.Policy.LoudEvents, keep.Policy.NewAlertsRemoveAck, keep.KeepNewAlertsRemoveAck = nil, false, true
		for _, enabled := range []bool{true, false} {
			keep.Policy.AckTimeout.Enabled = enabled
			got, err := e.svc.Update(ctx, by, r.PublicID, nil, keep)
			if err != nil || got.Policy.AckTimeout.Enabled != enabled ||
				e.loudOf(t, r.PublicID) != "reopen,ack_timeout/true" ||
				!slices.Equal(got.Policy.LoudEvents, []string{"reopen", "ack_timeout"}) {
				t.Errorf("ack timeout %v: %s, %v", enabled, e.loudOf(t, r.PublicID), err)
			}
		}

		dup := keep
		dup.Policy.LoudEvents = []string{"reopen", "reopen"}
		_, err = e.svc.Update(ctx, by, r.PublicID, nil, dup)
		if f, ok := errors.AsType[*routing.FieldError](err); !ok || f.Pointer != "/policy/loud_events/1" ||
			f.Code != routing.CodeDuplicate || e.loudOf(t, r.PublicID) != "reopen,ack_timeout/true" {
			t.Errorf("twice = %v, stored %s", err, e.loudOf(t, r.PublicID))
		}
		_, err = e.d.Pool.Exec(ctx, `UPDATE routes SET loud_events = '{reopen,shout}' WHERE org_id = $1 AND public_id = $2`,
			e.orgID, r.PublicID)
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.ConstraintName != "routes_loud_events_check" {
			t.Errorf("an eighth name = %v", err)
		}

		quiet := keep
		quiet.Policy.LoudEvents = []string{}
		got, err := e.svc.Update(ctx, by, r.PublicID, nil, quiet)
		if err != nil || got.Policy.LoudEvents == nil || len(got.Policy.LoudEvents) != 0 ||
			e.loudOf(t, r.PublicID) != "/true" {
			t.Errorf("none Loud: %+v, %s, %v", got.Policy.LoudEvents, e.loudOf(t, r.PublicID), err)
		}
		if again, err := e.svc.Get(ctx, r.PublicID); err != nil || again.Policy.LoudEvents == nil ||
			len(again.Policy.LoudEvents) != 0 {
			t.Errorf("read again %+v %v", again.Policy.LoudEvents, err)
		}
	})
}

// layoutOf is routes.message_layout of the Route publicID as stored, "null" while it follows Muster's default.
func (e *env) layoutOf(t *testing.T, publicID string) string {
	t.Helper()
	var raw *string
	if err := e.d.Pool.QueryRow(t.Context(), `SELECT message_layout::text FROM routes
		WHERE org_id = $1 AND public_id = $2`, e.orgID, publicID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw == nil {
		return "null"
	}
	return *raw
}

// pending is the kinds of the open_group_updates rows of the Route routeID that no worker has claimed, in order.
func (e *env) pending(t *testing.T, routeID int64) string {
	t.Helper()
	var out string
	if err := e.d.Pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(kind, ',' ORDER BY id), '')
		FROM open_group_updates WHERE org_id = $1 AND route_id = $2 AND leased_by IS NULL`, e.orgID,
		routeID).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestIntegrationRouteMessageLayout is C-38.FR-1, FR-2, FR-4, FR-5, FR-14, AC-1 and AC-4 on PostgreSQL: the Default
// route and a new Route store no layout and read Muster's default, which the message renderer lists the values of; a
// read sent back with own_message_layout false stores nothing; a layout of its own round-trips through the jsonb column
// and the Audit log records it whole at /message_layout with the default before it; on a Route with an open Alert
// Group, three saves before any worker runs leave one pending route_message_settings row, a save of the same layout
// inserts none, and the reset stores null again, leaves "Labels in the message" as they are and inserts one row.
func TestIntegrationRouteMessageLayout(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		ctx := t.Context()
		def := routing.DefaultMessageLayout()
		if def.AlertsListed != messages.CompactAlertsListed {
			t.Errorf("the default lists %d values, the renderer %d", def.AlertsListed, messages.CompactAlertsListed)
		}
		list, err := e.svc.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if d := list.Routes[0]; !d.IsDefault || d.OwnMessageLayout || !d.MessageLayout.Equal(def) ||
			e.layoutOf(t, d.PublicID) != "null" {
			t.Errorf("the Default route: %+v, stored %s", d.MessageLayout, e.layoutOf(t, d.PublicID))
		}
		in := input("infra")
		in.OwnMessageLabels, in.MessageLabels = ptr(true), []string{"cluster"}
		r, err := e.svc.Create(ctx, by, in)
		if err != nil || r.OwnMessageLayout || !r.MessageLayout.Equal(def) || e.layoutOf(t, r.PublicID) != "null" {
			t.Fatalf("created: %+v, %v", r.MessageLayout, err)
		}
		back := in
		back.OwnMessageLayout, back.MessageLayout = ptr(false), &r.MessageLayout
		if got, err := e.svc.Update(ctx, by, r.PublicID, &r.Version, back); err != nil || got.Version != r.Version ||
			e.layoutOf(t, r.PublicID) != "null" {
			t.Errorf("sent back: version %d, stored %s, %v", got.Version, e.layoutOf(t, r.PublicID), err)
		}
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO alert_groups (org_id, public_id, number, route_id,
			group_key_labels, group_key_values, group_key_sha256, title, common_labels, common_annotations,
			integration_ids, status, severity_level, urgent, created_at, last_changed_at)
			VALUES ($1, 'AG000000000001', 1, $2, '{alertname}', '{}', sha256('1'), 't', '{}', '{}', '{}', 'firing',
				'warning', false, $3, $3)`, e.orgID, r.ID, t0); err != nil {
			t.Fatal(err)
		}

		mine := routing.MessageLayout{Order: []string{"fields", "text", "alerts", "labels"},
			Fields: []routing.LayoutField{{Field: "severity"}, {Field: "started"}, {Field: "firing_total"},
				{Field: "label", Label: "cluster"}},
			ShowSummary: true, ShowLabels: true, ShowAlerts: true, AlertsListed: 5, ShowLinks: true}
		three, twenty := mine, mine
		three.AlertsListed, twenty.AlertsListed = 3, 20
		save := in
		save.OwnMessageLayout = ptr(true)
		for _, l := range []routing.MessageLayout{mine, three, twenty} {
			save.MessageLayout = &l
			if _, err := e.svc.Update(ctx, by, r.PublicID, nil, save); err != nil {
				t.Fatal(err)
			}
		}
		if got := e.pending(t, r.ID); got != routing.KindMessageSettings {
			t.Errorf("three saves leave %q pending", got)
		}
		got, err := e.svc.Get(ctx, r.PublicID)
		if err != nil || !got.OwnMessageLayout || !got.MessageLayout.Equal(twenty) || got.Version != r.Version+3 {
			t.Errorf("read: %+v, version %d, %v", got.MessageLayout, got.Version, err)
		}
		var keys, labels string
		if err := e.d.Pool.QueryRow(ctx, `SELECT (SELECT string_agg(k, ',' ORDER BY k)
			FROM jsonb_object_keys(message_layout) k), message_layout->'fields'->3->>'label'
			FROM routes WHERE org_id = $1 AND id = $2`, e.orgID, r.ID).Scan(&keys, &labels); err != nil {
			t.Fatal(err)
		}
		if keys != "alerts_listed,fields,order,show_alerts,show_description,show_labels,show_links,show_summary" ||
			labels != "cluster" {
			t.Errorf("stored the keys %s, the label %s", keys, labels)
		}
		var diff string
		if err := e.d.Pool.QueryRow(ctx, `SELECT (SELECT string_agg(c->>'pointer' || ':' ||
				coalesce(c->'before'->>'alerts_listed', c->>'before', '-') || '>' ||
				coalesce(c->'after'->>'alerts_listed', c->>'after', '-'), ' ' ORDER BY c->>'pointer')
			FROM jsonb_array_elements(diff) c)
			FROM audit_log WHERE org_id = $1 AND action = 'route.updated' AND resource_public_id = $2
			ORDER BY id LIMIT 1`, e.orgID, r.PublicID).Scan(&diff); err != nil {
			t.Fatal(err)
		}
		if diff != "/message_layout:5>5 /own_message_layout:false>true" {
			t.Errorf("the first save recorded %s", diff)
		}
		var before string
		if err := e.d.Pool.QueryRow(ctx, `SELECT (c->'before'->>'show_description') || (c->'after'->>'show_description')
			FROM audit_log, jsonb_array_elements(diff) c
			WHERE org_id = $1 AND action = 'route.updated' AND resource_public_id = $2
				AND c->>'pointer' = '/message_layout' ORDER BY id LIMIT 1`, e.orgID, r.PublicID).Scan(&before); err != nil {
			t.Fatal(err)
		}
		if before != "truefalse" {
			t.Errorf("the first save recorded the description shown before and after as %s", before)
		}

		// Once the row ran, a save of the same layout inserts none, and the reset one.
		if _, err := e.d.Pool.Exec(ctx, `DELETE FROM open_group_updates WHERE org_id = $1`, e.orgID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Update(ctx, by, r.PublicID, nil, save); err != nil || e.pending(t, r.ID) != "" {
			t.Errorf("the same layout: %v, pending %q", err, e.pending(t, r.ID))
		}
		reset := in
		reset.OwnMessageLayout = ptr(false)
		got, err = e.svc.Update(ctx, by, r.PublicID, nil, reset)
		if err != nil || got.OwnMessageLayout || !got.MessageLayout.Equal(def) || e.layoutOf(t, r.PublicID) != "null" ||
			!got.OwnMessageLabels || !slices.Equal(got.MessageLabels, []string{"cluster"}) ||
			e.pending(t, r.ID) != routing.KindMessageSettings {
			t.Errorf("reset: %+v, labels %v, stored %s, pending %q, %v", got.MessageLayout, got.MessageLabels,
				e.layoutOf(t, r.PublicID), e.pending(t, r.ID), err)
		}
	})
}
