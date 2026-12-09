// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package maintenance_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/integrations"
	integrationsdb "github.com/muster-io/muster/internal/integrations/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/publicid"
	"github.com/muster-io/muster/internal/routing"
	routingdb "github.com/muster-io/muster/internal/routing/dbgen"
	"github.com/muster-io/muster/internal/teams"
	teamsdb "github.com/muster-io/muster/internal/teams/dbgen"
)

// keep is the Organization of setup with the Default route, a second Integration "am-dr", the partitions of the
// Timeline the dispatcher writes in, and Alert Groups made by SQL.
type keep struct {
	*env
	route, defaultRoute, am, ms, dr, payments, analytics int64
	n                                                    int64
}

func newKeep(t *testing.T, e *env) *keep {
	t.Helper()
	if err := routing.EnsureDefault(t.Context(), routing.NewStore(e.d.Pool), e.orgID, t0); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
		duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, builtin, created_at,
		updated_at)
		VALUES ($1, 'NT0000000000DR', 'am-dr', 'webhook_only', '{}', 45, false, 300, 'not_configured', false, $2, $2)`,
		e.orgID, t0)
	for _, month := range []string{"2026-11-01", "2026-12-01"} {
		end, _ := time.Parse(time.DateOnly, month)
		e.exec(t, `CREATE TABLE timeline_entries_p`+strings.ReplaceAll(month[:7], "-", "")+
			` PARTITION OF timeline_entries FOR VALUES FROM ('`+month+` 00:00:00+00') TO ('`+
			end.AddDate(0, 1, 0).Format(time.DateOnly)+` 00:00:00+00')`)
	}
	k := &keep{env: e}
	k.route = e.idOf(t, "routes", routeDB)
	k.defaultRoute = int64(e.count(t, `SELECT id FROM routes WHERE org_id = $1 AND is_default`, e.orgID))
	k.am, k.ms = e.idOf(t, "integrations", integrationAM), e.idOf(t, "integrations", integrationMS)
	k.dr = e.idOf(t, "integrations", "NT0000000000DR")
	k.payments, k.analytics = e.idOf(t, "teams", teamPayments), e.idOf(t, "teams", teamAnalytics)
	return k
}

func (e *env) idOf(t *testing.T, table, publicID string) int64 {
	t.Helper()
	return int64(e.count(t, `SELECT id FROM `+table+` WHERE org_id = $1 AND public_id = $2`, e.orgID, publicID))
}

// alertOf is an Alert of an Alert Group made by SQL: its Integration and its labels as JSON.
type alertOf struct {
	integration int64
	labels      string
}

// group makes, by SQL, a firing Alert Group of the Route with the Teams and the Alerts, Urgent or not, and returns it
// as the dispatcher holds it.
func (k *keep) group(t *testing.T, route int64, urgent bool, teams []int64, alerts ...alertOf) *groups.Group {
	t.Helper()
	return k.groupIn(t, k.d.Pool, route, urgent, teams, alerts...)
}

// groupIn is group in the transaction x, as a creation of a Snapshot writes it.
func (k *keep) groupIn(t *testing.T, x groups.DBTX, route int64, urgent bool, teams []int64,
	alerts ...alertOf) *groups.Group {
	t.Helper()
	ctx := t.Context()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := x.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	k.n++
	g := &groups.Group{PublicID: publicid.New(publicid.AlertGroup), Number: k.n, RouteID: route, Urgent: urgent}
	for _, a := range alerts {
		if !slices.Contains(g.IntegrationIDs, a.integration) {
			g.IntegrationIDs = append(g.IntegrationIDs, a.integration)
		}
	}
	slices.Sort(g.IntegrationIDs)
	level := map[bool]string{true: "critical", false: "warning"}[urgent]
	if err := x.QueryRow(ctx, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels,
		group_key_values, group_key_sha256, title, common_labels, common_annotations, integration_ids, status,
		severity_level, urgent, firing_alert_count, created_at, last_changed_at)
		VALUES ($1, $2, $3, $4, '{alertname}', '{}', sha256(convert_to($2, 'UTF8')), 'g', '{}', '{}', $5, 'firing', $6,
			$7, $8, $9, $9)
		RETURNING id`, k.orgID, g.PublicID, g.Number, route, g.IntegrationIDs, level, urgent, len(alerts),
		t0).Scan(&g.ID); err != nil {
		t.Fatal(err)
	}
	for i, a := range alerts {
		exec(`WITH a AS (
			INSERT INTO alerts (org_id, integration_id, fingerprint, labels, annotations, status, starts_at, fired_at,
				first_seen_at, last_seen_at, route_id, severity_level, updated_at)
			VALUES ($1, $2, $3, $4::jsonb, '{}', 'firing', $5, $5, $5, $5, $6, $7, $5) RETURNING id)
			INSERT INTO alert_group_alerts (org_id, alert_group_id, alert_id, episode, state, joined_at, starts_at,
				annotations)
			SELECT $1, $8, a.id, 1, 'firing', $5, $5, '{}' FROM a`, k.orgID, a.integration,
			fmt.Sprintf("fp-%d-%d", g.Number, i), a.labels, t0, route, level, g.ID)
	}
	for _, team := range teams {
		exec(`INSERT INTO alert_group_teams (org_id, alert_group_id, team_id, rule, joined_at)
			VALUES ($1, $2, $3, 'label', $4)`, k.orgID, g.ID, team, t0)
	}
	return g
}

// window opens a window from now until an hour later on the object, letting Urgent Alert Groups through or not, and
// returns its id.
func (k *keep) window(t *testing.T, objectType, objectID string, urgent bool) int64 {
	t.Helper()
	in := input(objectType, objectID, k.clock.Now(), k.clock.Now().Add(time.Hour))
	in.UrgentPasses = &urgent
	w, err := k.svc.Create(t.Context(), k.petr, in)
	if err != nil {
		t.Fatal(err)
	}
	return w.ID
}

// counting counts the statements run through it.
type counting struct {
	db groups.DBTX
	n  int
}

func (c *counting) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.n++
	return c.db.Exec(ctx, sql, args...)
}

func (c *counting) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.n++
	return c.db.Query(ctx, sql, args...)
}

func (c *counting) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.n++
	return c.db.QueryRow(ctx, sql, args...)
}

// TestIntegrationKeepBackFastPath is C-34.FR-10 against PostgreSQL: before any other query, deciding an Alert Group asks
// whether any window of the Organization is active at the business clock, with one EXISTS, and with none it answers
// "not kept back" at once: one query, with no window, with a planned one, one closed early, one ended and one whose
// release was queued. With a window active anywhere, the decision reads the Alert Group's Teams and the windows.
func TestIntegrationKeepBackFastPath(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		k := newKeep(t, e)
		ctx := t.Context()
		g := k.group(t, k.route, false, []int64{k.payments}, alertOf{k.dr, `{}`})
		decide := func(t *testing.T) (groups.Decision, int) {
			t.Helper()
			c := &counting{db: e.d.Pool}
			d, err := e.svc.Decide(ctx, c, g)
			if err != nil {
				t.Fatal(err)
			}
			return d, c.n
		}
		if d, n := decide(t); d.KeptBack || n != 1 {
			t.Errorf("no window: %+v after %d queries", d, n)
		}
		if _, err := e.svc.Create(ctx, e.petr, input(maintenance.ObjectRoute, routeDB, t0.Add(time.Hour),
			t0.Add(2*time.Hour))); err != nil {
			t.Fatal(err)
		}
		closed, err := e.svc.Create(ctx, e.petr, input(maintenance.ObjectTeam, teamPayments, t0, t0.Add(time.Hour)))
		if err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		if _, err := e.svc.End(ctx, e.petr, closed.PublicID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Create(ctx, e.petr, input(maintenance.ObjectTeam, teamPayments, e.clock.Now(),
			e.clock.Now().Add(10*time.Minute))); err != nil {
			t.Fatal(err)
		}
		e.exec(t, `INSERT INTO maintenance_windows (org_id, public_id, object_type, route_id, starts_at, ends_at,
			created_by_user_id, created_at, updated_at, released_at)
			SELECT org_id, 'MW0000000000RE', 'route', $2, $3, $4, created_by_user_id, $3, $3, $3
			FROM maintenance_windows WHERE org_id = $1 LIMIT 1`, e.orgID, k.route, t0, t0.Add(time.Hour))
		e.clock.Advance(11 * time.Minute)
		if d, n := decide(t); d.KeptBack || n != 1 {
			t.Errorf("planned, closed, ended and released windows: %+v after %d queries", d, n)
		}
		k.window(t, maintenance.ObjectTeam, teamAnalytics, false)
		if d, n := decide(t); d.KeptBack || n < 4 {
			t.Errorf("a window of another object: %+v after %d queries", d, n)
		}
	})
}

// TestIntegrationKeepBackRules is C-34.FR-6, FR-7, FR-9, FR-22 and C-34.AC-7, AC-8, AC-12 against PostgreSQL: the
// windows of a Route keep its Alert Groups back; those of an Integration only an Alert Group whose every Integration
// is in a window, the Internal alerts that name it by their integration label included, not those of the built-in
// Integration without one; those of a Team only an Alert Group whose every Team is in a window, never one without a
// Team; an Urgent Alert Group passes only where every window that would keep it back lets it through.
func TestIntegrationKeepBackRules(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		k := newKeep(t, e)
		ctx := t.Context()
		wRoute := k.window(t, maintenance.ObjectRoute, routeDB, false)
		wAM := k.window(t, maintenance.ObjectIntegration, integrationAM, true)
		wPay := k.window(t, maintenance.ObjectTeam, teamPayments, true)
		def := k.defaultRoute
		heartbeat := `{"alertname":"MusterHeartbeatLost","integration":"` + integrationAM + `"}`
		for _, c := range []struct {
			name       string
			g          *groups.Group
			kept       []int64
			urgentPass bool
			uncovered  []int64
		}{
			{"a window of its Route", k.group(t, k.route, false, nil, alertOf{k.dr, `{}`}), []int64{wRoute}, false, nil},
			{"its Integration in a window", k.group(t, def, false, nil, alertOf{k.am, `{}`}), []int64{wAM}, false, nil},
			{"an Integration outside a window", k.group(t, def, false, nil, alertOf{k.am, `{}`}, alertOf{k.dr, `{}`}),
				nil, false, nil},
			{"the Internal alert of an Integration in a window", k.group(t, def, false, nil,
				alertOf{k.ms, heartbeat}), []int64{wAM}, false, nil},
			{"an Internal alert about no Integration", k.group(t, def, false, nil,
				alertOf{k.ms, `{"alertname":"MusterDeliveryFailing"}`}), nil, false, nil},
			{"payments alone", k.group(t, def, false, []int64{k.payments}, alertOf{k.dr, `{}`}), []int64{wPay}, false,
				nil},
			{"payments and analytics", k.group(t, def, false, []int64{k.payments, k.analytics}, alertOf{k.dr, `{}`}),
				nil, false, []int64{k.analytics}},
			{"no Team", k.group(t, def, false, nil, alertOf{k.dr, `{}`}), nil, false, nil},
			{"Urgent under a window that lets it through", k.group(t, def, true, nil, alertOf{k.am, `{}`}), nil, true,
				nil},
			{"Urgent under two windows, one of which keeps it back", k.group(t, k.route, true, nil,
				alertOf{k.am, `{}`}), []int64{wRoute, wAM}, false, nil},
		} {
			t.Run(c.name, func(t *testing.T) {
				d, err := e.svc.Decide(ctx, e.d.Pool, c.g)
				if err != nil {
					t.Fatal(err)
				}
				if d.KeptBack != (c.kept != nil) || !slices.Equal(d.Windows, c.kept) || d.UrgentPass != c.urgentPass ||
					!slices.Equal(d.UncoveredTeams, c.uncovered) {
					t.Errorf("decision %+v, want kept back by %v, urgent pass %v, uncovered %v", d, c.kept,
						c.urgentPass, c.uncovered)
				}
			})
		}
	})
}

// TestIntegrationKeepBackLocks is the lock order of C-34 against PostgreSQL: a decision that keeps an Alert Group back
// holds its windows FOR SHARE and, taken before them, their objects FOR KEY SHARE until its transaction ends, each in
// the mode that the deletion of its object meets. The windows' lock is the one each deletion's cascade (CloseOnDelete),
// a window's end and its early close take, FOR UPDATE, and waits for; the Integration's deletion locks it FOR UPDATE
// (LockIntegration), which waits too, so the two serialize at the Integration; the deletions of a Route and of a Team
// lock their row FOR NO KEY UPDATE (LockRoute, LockTeam), which does not wait, and they meet the decision at the
// windows (TestIntegrationKeepBackDeletions). A Snapshot's own update of its Integration row, FOR NO KEY UPDATE, is not
// held up. A window whose release is stamped while the decision waits for its lock keeps nothing back once it gets it.
func TestIntegrationKeepBackLocks(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		k := newKeep(t, e)
		ctx := t.Context()
		wRoute := k.window(t, maintenance.ObjectRoute, routeDB, false)
		wAM := k.window(t, maintenance.ObjectIntegration, integrationAM, false)
		wPay := k.window(t, maintenance.ObjectTeam, teamPayments, false)
		g := k.group(t, k.route, false, []int64{k.payments}, alertOf{k.am, `{}`})
		tx, err := e.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		d, err := e.svc.Decide(ctx, tx, g)
		if err != nil || !d.KeptBack || !slices.Equal(d.Windows, []int64{wRoute, wAM, wPay}) {
			t.Fatalf("decision %+v, %v", d, err)
		}
		try := func(sql string, args ...any) error {
			t.Helper()
			other, err := e.d.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = other.Rollback(ctx) }()
			_, err = other.Exec(ctx, sql, args...)
			return err
		}
		locked := func(err error) bool {
			var pe *pgconn.PgError
			return errors.As(err, &pe) && pe.Code == "55P03"
		}
		const window = `SELECT id FROM maintenance_windows WHERE id = $1 FOR UPDATE NOWAIT`
		for _, c := range []struct {
			name, sql string
			id        int64
			held      bool
		}{
			{"the Route's window, as the cascade locks it", window, wRoute, true},
			{"the Integration's window, as the cascade locks it", window, wAM, true},
			{"the Team's window, as the cascade locks it", window, wPay, true},
			{"the Integration, as its deletion locks it", `SELECT id FROM integrations WHERE id = $1 FOR UPDATE NOWAIT`,
				k.am, true},
			{"the Route, as its deletion locks it", `SELECT id FROM routes WHERE id = $1 FOR NO KEY UPDATE NOWAIT`,
				k.route, false},
			{"the Team, as its deletion locks it", `SELECT id FROM teams WHERE id = $1 FOR NO KEY UPDATE NOWAIT`,
				k.payments, false},
		} {
			err := try(c.sql, c.id)
			if c.held && !locked(err) {
				t.Errorf("%s: %v, want it held", c.name, err)
			}
			if !c.held && err != nil {
				t.Errorf("%s: %v, want it let through", c.name, err)
			}
		}
		if err := try(`UPDATE integrations SET snapshot_count = snapshot_count + 1 WHERE id = $1`, k.am); err != nil {
			t.Errorf("the Snapshot's update of its Integration: %v", err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}

		// The release of the window commits while the decision waits for its lock: the window keeps nothing back.
		release, err := e.d.Pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = release.Rollback(ctx) }()
		if _, err := release.Exec(ctx, `SELECT id FROM maintenance_windows WHERE id = $1 FOR UPDATE`, wRoute); err != nil {
			t.Fatal(err)
		}
		g2 := k.group(t, k.route, false, nil, alertOf{k.dr, `{}`})
		done := make(chan groups.Decision, 1)
		go func() {
			d, err := e.svc.Decide(ctx, e.d.Pool, g2)
			if err != nil {
				t.Error(err)
			}
			done <- d
		}()
		e.waitForLock(t, "ShareWindows")
		if _, err := release.Exec(ctx, `UPDATE maintenance_windows SET released_at = $2 WHERE id = $1`, wRoute,
			e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		if err := release.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if d := <-done; d.KeptBack {
			t.Errorf("kept back by a released window: %+v", d)
		}
	})
}

// TestIntegrationKeepBackDeletions is the lock order of C-34, object then window, between the deletion of each object
// and a change of an Alert Group that a window of the object keeps back, against PostgreSQL, through the real
// deletions wired as internal/runtime wires them. The change runs as a Snapshot's creation does: grouping locks its
// Route FOR SHARE (LockRoutes) or, in the last case, not, the Alert Group is written, Decide keeps it back and holds
// its windows FOR SHARE, and only then the dispatcher and the re-render take the Route's and the Teams' membership
// locks shared and ingestion updates its Integration's row. The deletion, started while the change holds the windows,
// waits — at the Integration, at the Route that grouping holds, or at the windows — holding nothing that the change
// takes after Decide: a Team's deletion has not yet taken the Team's membership lock. So the change goes on without
// waiting and commits, and the deletion ends without a deadlock (40P01): it closes the window and deletes its object,
// or refuses the Route that now has an open Alert Group.
func TestIntegrationKeepBackDeletions(t *testing.T) {
	membership := func(class int32, id int64) []any {
		return []any{`SELECT pg_advisory_xact_lock_shared($1::int, hashint8($2::bigint))`, class, id}
	}
	for _, c := range []struct {
		name, objectType, objectID string
		// lockRoute is whether the change holds its Route FOR SHARE, as grouping does; waits is the query in which
		// the deletion waits for the change; refused is whether it then refuses.
		lockRoute bool
		waits     string
		refused   bool
	}{
		{"a Team", maintenance.ObjectTeam, teamPayments, true, "LockTeamWindows", false},
		{"an Integration", maintenance.ObjectIntegration, integrationAM, true, "LockIntegration", false},
		{"a Route that grouping holds", maintenance.ObjectRoute, routeDB, true, "LockRoute", true},
		{"a Route at its windows", maintenance.ObjectRoute, routeDB, false, "LockRouteWindows", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
				e := setup(t, s)
				k := newKeep(t, e)
				ctx := t.Context()
				for day := t0.Truncate(24 * time.Hour); day.Before(t0.Add(48 * time.Hour)); day = day.AddDate(0, 0, 1) {
					next, name := day.AddDate(0, 0, 1), day.Format("20060102")
					e.exec(t, `CREATE TABLE stored_snapshots_p`+name+` PARTITION OF stored_snapshots FOR VALUES FROM ('`+
						day.Format(time.RFC3339)+`') TO ('`+next.Format(time.RFC3339)+`')`)
					e.exec(t, `CREATE TABLE snapshot_bodies_p`+name+` PARTITION OF snapshot_bodies FOR VALUES FROM ('`+
						day.Format(time.DateOnly)+`') TO ('`+next.Format(time.DateOnly)+`')`)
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
				e.exec(t, `INSERT INTO team_destinations (org_id, team_id, destination_id, added_at)
					VALUES ($1, $2, $3, $4)`, e.orgID, k.payments, dest, t0)
				writer := audit.NewWriter(logging.New(io.Discard, logging.LevelInfo), e.clock)
				by := e.petr
				remove := map[string]func() error{
					maintenance.ObjectTeam: func() error {
						return teams.New(teams.Config{OrgID: e.orgID, Store: teams.NewStore(e.d.Pool), Audit: writer,
							Business: e.clock, Windows: closer[teamsdb.DBTX]{svc: e.svc,
								objectType: maintenance.ObjectTeam}}).Delete(ctx,
							teams.Requester{Actor: by.Actor, Transport: by.Transport}, teamPayments, nil)
					},
					maintenance.ObjectIntegration: func() error {
						return integrations.New(integrations.Config{OrgID: e.orgID,
							Store: integrations.NewStore(e.d.Pool), Audit: writer, Business: e.clock,
							Windows: closer[integrationsdb.DBTX]{svc: e.svc,
								objectType: maintenance.ObjectIntegration}}).Delete(ctx,
							integrations.Requester{Actor: by.Actor, Transport: by.Transport}, integrationAM, nil)
					},
					maintenance.ObjectRoute: func() error {
						return routing.New(routing.Config{OrgID: e.orgID, Store: routing.NewStore(e.d.Pool),
							Audit: writer, Business: e.clock, Real: e.clock,
							Log: logging.New(io.Discard, logging.LevelInfo), Windows: closer[routingdb.DBTX]{svc: e.svc,
								objectType: maintenance.ObjectRoute}}).Delete(ctx,
							routing.Requester{Actor: by.Actor, Transport: by.Transport}, routeDB, nil)
					},
				}[c.objectType]
				w := k.window(t, c.objectType, c.objectID, false)
				public := e.publicIDOf(t, "maintenance_windows", w)
				route, teamIDs, from := k.route, []int64(nil), alertOf{k.dr, `{}`}
				switch c.objectType {
				case maintenance.ObjectTeam:
					teamIDs = []int64{k.payments}
				case maintenance.ObjectIntegration:
					route, from = k.defaultRoute, alertOf{k.am, `{}`}
				}
				e.clock.Advance(time.Minute)

				tx, err := e.d.Pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = tx.Rollback(ctx) }()
				if c.lockRoute {
					if _, err := tx.Exec(ctx, `SELECT id FROM routes WHERE org_id = $1 AND id = ANY($2)
						AND deleted_at IS NULL ORDER BY id FOR SHARE`, e.orgID, []int64{route}); err != nil {
						t.Fatal(err)
					}
				}
				g := k.groupIn(t, tx, route, false, teamIDs, from)
				if d, err := e.svc.Decide(ctx, tx, g); err != nil || !d.KeptBack || !slices.Equal(d.Windows,
					[]int64{w}) {
					t.Fatalf("decision %+v, %v", d, err)
				}
				done := make(chan error, 1)
				go func() { done <- remove() }()
				e.waitForLock(t, c.waits)
				if n := e.count(t, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory'
					AND mode = 'ExclusiveLock' AND granted AND classid::bigint = $1`,
					db.TeamMembershipLockClass); n != 0 {
					t.Errorf("the deletion waits holding %d membership locks of Teams", n)
				}
				after := [][]any{membership(db.RouteMembershipLockClass, route)}
				for _, id := range teamIDs {
					after = append(after, membership(db.TeamMembershipLockClass, id))
				}
				if c.objectType == maintenance.ObjectIntegration {
					after = append(after, []any{`UPDATE integrations SET snapshot_count = snapshot_count + 1
						WHERE org_id = $1 AND id = $2`, e.orgID, k.am})
				}
				for _, a := range after {
					if _, err := tx.Exec(ctx, a[0].(string), a[1:]...); err != nil {
						t.Fatalf("after the decision, %s: %v", a[0], err)
					}
				}
				if err := tx.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				err = <-done
				var pe *pgconn.PgError
				if errors.As(err, &pe) && pe.Code == "40P01" {
					t.Fatalf("the deletion deadlocked with the change: %v", err)
				}
				var open *routing.OpenAlertGroupsError
				if c.refused != errors.As(err, &open) || (!c.refused && err != nil) {
					t.Fatalf("the deletion = %v, want refused %v", err, c.refused)
				}
				if at := e.released(t, public); (at == "") != c.refused {
					t.Errorf("the window released at %q", at)
				}
			})
		})
	}
}

// TestIntegrationKeptBackCount is C-34.FR-21 against PostgreSQL: a window's read counts the Alert Groups it keeps back
// in kept_back_count, and the maintenance of its object those its active windows keep back, each once.
func TestIntegrationKeptBackCount(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		k := newKeep(t, e)
		ctx := t.Context()
		a := k.window(t, maintenance.ObjectRoute, routeDB, false)
		b := k.window(t, maintenance.ObjectRoute, routeDB, true)
		g1 := k.group(t, k.route, false, nil, alertOf{k.dr, `{}`})
		g2 := k.group(t, k.route, false, nil, alertOf{k.dr, `{}`})
		e.exec(t, `INSERT INTO alert_group_maintenance_windows (org_id, alert_group_id, maintenance_window_id)
			VALUES ($1, $2, $3), ($1, $2, $4), ($1, $5, $3)`, e.orgID, g1.ID, a, b, g2.ID)
		page, err := e.svc.List(ctx, maintenance.ListFilter{Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		counts := map[int64]int64{}
		for _, w := range page.Windows {
			counts[w.ID] = w.KeptBackCount
			got, err := e.svc.Get(ctx, w.PublicID)
			if err != nil || got.KeptBackCount != w.KeptBackCount {
				t.Errorf("read %s: %d, %v", w.PublicID, got.KeptBackCount, err)
			}
		}
		if counts[a] != 2 || counts[b] != 1 {
			t.Errorf("kept_back_count %v", counts)
		}
		m, err := e.svc.Active(ctx, maintenance.ObjectRoute, routeDB)
		if err != nil || len(m.Windows) != 2 || m.KeptBackCount != 2 {
			t.Errorf("the Route's maintenance: %d windows, %d kept back, %v", len(m.Windows), m.KeptBackCount, err)
		}
	})
}

// TestIntegrationMoveReleases is C-34.FR-6, FR-8, FR-13 and C-34.AC-15 against PostgreSQL, through the dispatcher wired
// as internal/runtime wires it: moving the open Alert Groups of a Route in a window to the Default route records
// maintenance_ended with the cause moved on one kept back by the window, unless a window of the Default route covers
// it, whose window it takes without an entry; and makes one that no window kept back kept back with
// maintenance_started when a window of the Default route covers it.
func TestIntegrationMoveReleases(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setup(t, s)
		k := newKeep(t, e)
		ctx := t.Context()
		logger := logging.New(&bytes.Buffer{}, logging.LevelInfo)
		svc := groups.New(groups.Config{OrgID: e.orgID, Store: groups.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logger, e.clock), Business: e.clock, Log: logger})
		svc.SetKeepBack(e.svc)
		wRoute := k.window(t, maintenance.ObjectRoute, routeDB, false)
		keptBack := func(g *groups.Group) {
			e.exec(t, `UPDATE alert_groups SET kept_back = true WHERE id = $1`, g.ID)
			e.exec(t, `INSERT INTO alert_group_maintenance_windows (org_id, alert_group_id, maintenance_window_id)
				VALUES ($1, $2, $3)`, e.orgID, g.ID, wRoute)
		}
		released := k.group(t, k.route, false, nil, alertOf{k.dr, `{}`})
		keptBack(released)
		by := groups.Requester{Actor: e.petr.Actor, Transport: e.petr.Transport}
		e.clock.Advance(time.Minute)
		if n, err := svc.MoveOpenAlertGroups(ctx, by, routeDB); err != nil || n != 1 {
			t.Fatalf("moved %d, %v", n, err)
		}
		events := func(g *groups.Group) []string {
			t.Helper()
			return e.strings(t, `SELECT event || '/' || coalesce(cause, '-') || '/' || loudness || '/' ||
				coalesce(maintenance_window_id::text, '-') FROM timeline_entries
				WHERE org_id = $1 AND alert_group_id = $2 AND system_event LIKE 'maintenance_%' ORDER BY id`,
				e.orgID, g.ID)
		}
		state := func(g *groups.Group) string {
			t.Helper()
			return strings.Join(e.strings(t, `SELECT kept_back::text FROM alert_groups WHERE id = $1
				UNION ALL SELECT maintenance_window_id::text FROM alert_group_maintenance_windows
				WHERE org_id = $2 AND alert_group_id = $1`, g.ID, e.orgID), ",")
		}
		want := fmt.Sprintf("maintenance_ended/moved/loud/%d", wRoute)
		if got := events(released); !slices.Equal(got, []string{want}) || state(released) != "false" {
			t.Errorf("released: %v, %s", got, state(released))
		}

		// With a window on the Default route, an Alert Group kept back takes it, and one that was not becomes kept
		// back.
		wDefault := k.window(t, maintenance.ObjectRoute, e.publicIDOf(t, "routes", k.defaultRoute), false)
		stays := k.group(t, k.route, false, nil, alertOf{k.dr, `{}`})
		keptBack(stays)
		starts := k.group(t, k.route, false, nil, alertOf{k.dr, `{}`})
		if n, err := svc.MoveOpenAlertGroups(ctx, by, routeDB); err != nil || n != 2 {
			t.Fatalf("moved %d, %v", n, err)
		}
		if got := events(stays); len(got) != 0 || state(stays) != fmt.Sprintf("true,%d", wDefault) {
			t.Errorf("stays: %v, %s", got, state(stays))
		}
		if got := events(starts); !slices.Equal(got, []string{fmt.Sprintf("maintenance_started/-/quiet/%d",
			wDefault)}) || state(starts) != fmt.Sprintf("true,%d", wDefault) {
			t.Errorf("starts: %v, %s", got, state(starts))
		}
	})
}

func (e *env) publicIDOf(t *testing.T, table string, id int64) string {
	t.Helper()
	got := e.strings(t, `SELECT public_id FROM `+table+` WHERE org_id = $1 AND id = $2`, e.orgID, id)
	if len(got) != 1 {
		t.Fatalf("%s %d: %v", table, id, got)
	}
	return got[0]
}
