// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/keyring"
	keyringdb "github.com/muster-io/muster/internal/keyring/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/publicid"
)

// The dashboard-data scenario writes the data of P-96 (C-40.FR-10) straight into a development database of `muster
// dev`, which it proves first by the key canary (checkDevelopment): summary rows of Alert Groups spread over -days up
// to the development clock's now, one in a hundred still open, the rest resolved, on two Routes of two Teams, payments
// and search, each with ten people and an Escalation chain that Pages a person by Mention and calls them through the
// Notification gateway "Example Gateway"; with first acknowledgements, titles, Reopens and critical and below-critical
// Severity levels; and, on every resolved Alert Group of a share, the run of its Team's chain with its Mention and its
// call of the person it reached, made inside and outside Working hours, the oldest without the record of migration
// 0061, some not reached. The rows are those that grouping, the dispatcher and escalation write for such Alert Groups,
// as they are once retention removed their details: no Alerts, Timeline, Thread replies or calls, the open ones
// included, whose reads take the summary rows only. The numbers come from alert_group_counters, as grouping takes them,
// so that Muster goes on numbering after them; the Routes match only the label load_run of the run.
const (
	scenarioDashboard = "dashboard-data"

	dashboardSummaries = 500_000
	dashboardPages     = 50_000
	dashboardDays      = 365
	// dashboardBatch is the summary rows written in one transaction.
	dashboardBatch = 10_000
	// dashboardPeople are the people of each Team, and dashboardTitles the titles the Alert Groups take, a few far
	// more often than the rest.
	dashboardPeople = 10
	dashboardTitles = 400
	// dashboardUnrecorded is the share of the span, the oldest, whose Pages predate the record of outside Working
	// hours.
	dashboardUnrecorded = 0.1
)

// dashboardSetup is what the scenario created and found: the Organization with its time zone, its Integration and
// gateway, the run's part of public_ids, and its two Teams.
type dashboardSetup struct {
	org, integration, gateway int64
	prefix, zone              string
	teams                     [2]dashboardTeam
}

// dashboardTeam is a Team of the run with its Route, its people and its Escalation chain.
type dashboardTeam struct {
	id, route, chain int64
	name             string
	people           []int64
}

// dashboardPlan places the summary rows: every is the share with Pages (each every-th), 0 for none; now the start of
// the newest, step the seconds between two, and recorded the start from which Pages record outside Working hours.
type dashboardPlan struct {
	every    int
	now      time.Time
	step     float64
	recorded time.Time
}

// newDashboardPlan spreads summaries over days up to now, with pages Pages, two per Alert Group of the share.
func newDashboardPlan(summaries, pages, days int, now time.Time) dashboardPlan {
	span := time.Duration(days) * 24 * time.Hour
	p := dashboardPlan{now: now, step: span.Seconds() / float64(summaries),
		recorded: now.Add(-time.Duration((1 - dashboardUnrecorded) * float64(span)))}
	if pages > 0 {
		p.every = max(1, 2*summaries/pages)
	}
	return p
}

// runDashboard is the dashboard-data scenario: it fills the database of MUSTER_DATABASE_URL with o.summaries summary
// rows and o.pages Pages, in batches of dashboardBatch, and analyzes the tables it wrote.
func runDashboard(ctx context.Context, o options, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "load test: %v\n", err)
		return 1
	}
	pool, err := pgxpool.New(ctx, o.databaseURL)
	if err != nil {
		return fail(fmt.Errorf("connect to the database: %w", err))
	}
	defer pool.Close()
	begin := time.Now()
	var s dashboardSetup
	var now time.Time
	if err := db.Write(ctx, pool, func(tx pgx.Tx) error {
		if err := checkDevelopment(ctx, keyring.NewStore(tx)); err != nil {
			return err
		}
		var err error
		if now, err = devNow(ctx, tx); err != nil {
			return err
		}
		s, err = setupDashboard(ctx, tx, now)
		return err
	}); err != nil {
		return fail(err)
	}
	plan := newDashboardPlan(o.summaries, o.pages, o.days, now)
	fmt.Fprintf(stdout, "load test: dashboard data: %d summary rows over %d days up to %s, the Pages of every %d-th, "+
		"Teams %s and %s\n", o.summaries, o.days, now.UTC().Format(time.RFC3339), plan.every, s.teams[0].name,
		s.teams[1].name)
	for lo := 1; lo <= o.summaries; lo += dashboardBatch {
		hi := min(lo+dashboardBatch-1, o.summaries)
		if err := db.Write(ctx, pool, func(tx pgx.Tx) error { return s.batch(ctx, tx, lo, hi, plan) }); err != nil {
			return fail(fmt.Errorf("write summary rows %d to %d: %w", lo, hi, err))
		}
		if hi%100_000 == 0 || hi == o.summaries {
			fmt.Fprintf(stdout, "load test: %d summary rows in %.0fs\n", hi, time.Since(begin).Seconds())
		}
	}
	for _, table := range []string{"alert_groups", "alert_group_teams", "escalation_runs", "pages", "page_users"} {
		if _, err := pool.Exec(ctx, "ANALYZE "+table); err != nil {
			return fail(fmt.Errorf("analyze %s: %w", table, err))
		}
	}
	var groups, open, pages, people, outside, unrecorded int64
	if err := pool.QueryRow(ctx, `SELECT count(DISTINCT g.id), count(DISTINCT g.id) FILTER (WHERE g.status <> 'resolved'),
		count(DISTINCT p.id), count(u.page_id), count(DISTINCT p.id) FILTER (WHERE p.outside_working_hours),
		count(DISTINCT p.id) FILTER (WHERE p.id IS NOT NULL AND p.outside_working_hours IS NULL)
		FROM alert_groups g
		LEFT JOIN pages p ON p.org_id = g.org_id AND p.alert_group_id = g.id
		LEFT JOIN page_users u ON u.org_id = p.org_id AND u.page_id = p.id
		WHERE g.org_id = $1 AND g.public_id LIKE $2`, s.org, "AG"+s.prefix+"%").Scan(&groups, &open, &pages, &people,
		&outside, &unrecorded); err != nil {
		return fail(fmt.Errorf("count the rows: %w", err))
	}
	fmt.Fprintf(stdout, "load test: dashboard data: %d summary rows, %d of them open, %d Pages naming %d people, %d "+
		"outside Working hours, %d without the record, in %.0fs\n", groups, open, pages, people, outside, unrecorded,
		time.Since(begin).Seconds())
	return 0
}

// errNotDevelopment refuses a database whose key canary the published development key does not open.
var errNotDevelopment = errors.New("the key canary of the database does not open with the published development " +
	"key: the dashboard-data scenario writes only into a database of `muster dev`")

// canaryReader reads the key canary of keyring_state.
type canaryReader interface {
	GetKeyringState(ctx context.Context) (keyringdb.GetKeyringStateRow, error)
}

// checkDevelopment proves, before anything is written, that the database is one of `muster dev`, as the server would:
// its key canary opens with the published development key, which every other command refuses (ADR-0011). A database
// with another master key, or with no Keyring yet, is refused with errNotDevelopment.
func checkDevelopment(ctx context.Context, db canaryReader) error {
	dev, err := keyring.Load(ctx, keyring.Env{Keys: logging.Secret(keyring.DevelopmentKey),
		Source: keyring.SecretKeysVar}, true)
	if err != nil {
		return fmt.Errorf("load the development key: %w", err)
	}
	row, err := db.GetKeyringState(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotDevelopment
	}
	if err != nil {
		return fmt.Errorf("read the key canary: %w", err)
	}
	if err := dev.Open(ctx, logging.New(io.Discard, logging.LevelInfo), keyring.State{ActiveKeyID: row.ActiveKeyID,
		CanaryKeyID: row.CanaryKeyID, Canary: row.CanaryCiphertext}); err != nil {
		return errNotDevelopment
	}
	return nil
}

// devNow is the business clock of `muster dev`: the real time moved by the development clock's offset.
func devNow(ctx context.Context, tx pgx.Tx) (time.Time, error) {
	var offset int64
	err := tx.QueryRow(ctx, `SELECT dev_clock_offset_seconds FROM runtime_state`).Scan(&offset)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, fmt.Errorf("read the development clock: %w", err)
	}
	return time.Now().Add(time.Duration(offset) * time.Second).UTC().Truncate(time.Second), nil
}

// setupDashboard finds the Organization, the Integration and the Notification gateway of `muster dev` and creates the
// Teams payments and search of the run, named after the time, with their people, Routes and Escalation chains, as the
// API creates them.
func setupDashboard(ctx context.Context, tx pgx.Tx, now time.Time) (dashboardSetup, error) {
	var s dashboardSetup
	if err := tx.QueryRow(ctx, `SELECT o.id, o.time_zone, i.id, c.id
		FROM organizations o
		JOIN integrations i ON i.org_id = o.id AND i.name = $1 AND i.deleted_at IS NULL
		JOIN connections c ON c.org_id = o.id AND c.name = $2 AND c.deleted_at IS NULL
		ORDER BY o.id
		LIMIT 1`, devmode.IntegrationName, devmode.GatewayConnectionName).Scan(&s.org, &s.zone, &s.integration,
		&s.gateway); err != nil {
		return s, fmt.Errorf("find the Integration %q and the Notification gateway %q, which `muster dev` creates: %w",
			devmode.IntegrationName, devmode.GatewayConnectionName, err)
	}
	s.prefix = publicid.New(publicid.AlertGroup)[2:5]
	for i, name := range []string{"payments", "search"} {
		t := &s.teams[i]
		t.name = fmt.Sprintf("%s-%d", name, now.Unix())
		if err := tx.QueryRow(ctx, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
			VALUES ($1, $2, $3, $3, $4, $4)
			RETURNING id`, s.org, publicid.New(publicid.Team), t.name, now).Scan(&t.id); err != nil {
			return s, fmt.Errorf("create the Team %s: %w", t.name, err)
		}
		for p := range dashboardPeople {
			login := fmt.Sprintf("%s-person-%02d", t.name, p+1)
			var id int64
			if err := tx.QueryRow(ctx, `INSERT INTO users (org_id, public_id, login, name, email, role, source, status,
				created_at, updated_at)
				VALUES ($1, $2, $3, $4, $3 || '@example.org', 'responder', 'local', 'active', $5, $5)
				RETURNING id`, s.org, publicid.New(publicid.User), login, fmt.Sprintf("%s person %02d", name, p+1),
				now).Scan(&id); err != nil {
				return s, fmt.Errorf("create the person %s: %w", login, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO team_users (org_id, team_id, user_id, by_hand, created_at)
				VALUES ($1, $2, $3, true, $4)`, s.org, t.id, id, now); err != nil {
				return s, fmt.Errorf("add %s to the Team: %w", login, err)
			}
			t.people = append(t.people, id)
		}
		if err := t.createRoute(ctx, tx, s.org, now); err != nil {
			return s, err
		}
		if err := t.createChain(ctx, tx, s.org, s.gateway, now); err != nil {
			return s, err
		}
	}
	return s, nil
}

// createRoute creates the Team's Route with the Default route's policy and the Group key [alertname, cluster],
// matching only the label load_run with the Team's name, so that no Alert of `muster dev` comes to it.
func (t *dashboardTeam) createRoute(ctx context.Context, tx pgx.Tx, org int64, now time.Time) error {
	if err := tx.QueryRow(ctx, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key,
		reopen_window_seconds, grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds,
		thread_batching_window_seconds, storm_threshold, language, ack_timeout_enabled,
		ack_timeout_first_interval_seconds, reminders_enabled, reminders_first_interval_seconds, reminders_cap_seconds,
		auto_unacknowledge, created_at, updated_at)
		SELECT org_id, $2, $3,
		       coalesce((SELECT max(p.position) + 1
		                 FROM routes p
		                 WHERE p.org_id = $1 AND NOT p.is_default AND p.deleted_at IS NULL), 0), false,
		       '{alertname,cluster}', reopen_window_seconds, grace_period_seconds, urgent_rise_removes_ack,
		       snooze_durations_seconds, thread_batching_window_seconds, storm_threshold, language, ack_timeout_enabled,
		       ack_timeout_first_interval_seconds, reminders_enabled, reminders_first_interval_seconds,
		       reminders_cap_seconds, auto_unacknowledge, $4, $4
		FROM routes
		WHERE org_id = $1 AND is_default
		RETURNING id`, org, publicid.New(publicid.Route), t.name, now).Scan(&t.route); err != nil {
		return fmt.Errorf("create the Route %s: %w", t.name, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO route_matchers (route_id, org_id, position, label, op, value)
		VALUES ($1, $2, 0, 'load_run', '=', $3)`, t.route, org, t.name); err != nil {
		return fmt.Errorf("match the Route %s: %w", t.name, err)
	}
	return nil
}

// createChain creates the Team's Escalation chain, which it owns and names: Page its first person importantly, call
// them through the gateway, wait 5 minutes. Its runs keep the steps of their time, each with the person it Paged
// (P-73).
func (t *dashboardTeam) createChain(ctx context.Context, tx pgx.Tx, org, gateway int64, now time.Time) error {
	if err := tx.QueryRow(ctx, `INSERT INTO escalation_chains (org_id, public_id, name, owning_team_id, created_at,
		updated_at) VALUES ($1, $2, $3, $4, $5, $5)
		RETURNING id`, org, publicid.New(publicid.EscalationChain), t.name, t.id, now).Scan(&t.chain); err != nil {
		return fmt.Errorf("create the Escalation chain %s: %w", t.name, err)
	}
	var page, call int64
	if err := tx.QueryRow(ctx, `INSERT INTO escalation_steps (org_id, chain_id, position, kind, importance)
		VALUES ($1, $2, 1, 'page_people', 'important') RETURNING id`, org, t.chain).Scan(&page); err != nil {
		return fmt.Errorf("create the steps of %s: %w", t.name, err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO escalation_steps (org_id, chain_id, position, kind, call_target,
		gateway_connection_id) VALUES ($1, $2, 2, 'call', 'people', $3)
		RETURNING id`, org, t.chain, gateway).Scan(&call); err != nil {
		return fmt.Errorf("create the steps of %s: %w", t.name, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO escalation_steps (org_id, chain_id, position, kind, wait_seconds)
		VALUES ($1, $2, 3, 'wait', 300)`, org, t.chain); err != nil {
		return fmt.Errorf("create the steps of %s: %w", t.name, err)
	}
	for _, step := range []int64{page, call} {
		if _, err := tx.Exec(ctx, `INSERT INTO escalation_step_users (org_id, step_id, position, user_id)
			VALUES ($1, $2, 1, $3)`, org, step, t.people[0]); err != nil {
			return fmt.Errorf("name the person of %s: %w", t.name, err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO team_escalation_chains (org_id, team_id, chain_id, added_at)
		VALUES ($1, $2, $3, $4)`, org, t.id, t.chain, now); err != nil {
		return fmt.Errorf("name the chain of %s: %w", t.name, err)
	}
	return nil
}

// batch writes the summary rows lo to hi of plan with their Teams, and on every every-th resolved one the run of its
// Team's chain with its Mention and its call. Row n starts n-½ steps before now, on the Route of payments when n is
// even and of search when odd, with one of the Team's people by n; critical when n is a multiple of 5, warning when n
// mod 5 is 1 or 2, info otherwise; first acknowledged by that person after 1 to 15 minutes, unless n is a multiple of
// 3, which the system resolved; resolved 5 to 124 minutes after its start; reopened 1 to 3 times when n is a multiple
// of 11; with the second Team as well when n is a multiple of 10. One in a hundred, n mod 100 = 1, is still open with
// a Group key of its own: firing, a quarter of those Unclaimed, or acknowledged by its person. A Mention is not reached
// (no_account_link) when n is a multiple of 17, a call (call_refused) when a multiple of 13; a Page made before
// plan.recorded has no record of outside Working hours, and the others are outside when made outside Monday to Friday
// 09:00 to 18:00 in the Organization's time zone.
func (s dashboardSetup) batch(ctx context.Context, tx pgx.Tx, lo, hi int, plan dashboardPlan) error {
	if _, err := tx.Exec(ctx, `INSERT INTO alert_group_counters (org_id) VALUES ($1) ON CONFLICT (org_id) DO NOTHING`,
		s.org); err != nil {
		return fmt.Errorf("the counter: %w", err)
	}
	var last int64
	if err := tx.QueryRow(ctx, `UPDATE alert_group_counters SET last_number = last_number + $2 WHERE org_id = $1
		RETURNING last_number`, s.org, hi-lo+1).Scan(&last); err != nil {
		return fmt.Errorf("the counter: %w", err)
	}
	// Row n has the number base + n.
	base := last - int64(hi)
	pay, search := s.teams[0], s.teams[1]
	if _, err := tx.Exec(ctx, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels,
		group_key_values, group_key_sha256, title, common_labels, common_annotations, integration_ids, status,
		severity_level, urgent, owner_user_id, acknowledged_at, first_acknowledged_at, first_acknowledged_by_user_id,
		unclaimed, reopen_count, resolved_at, resolved_by_kind, resolved_by_user_id, resolve_reason, firing_alert_count,
		resolved_alert_count, first_published_at, event_seq, chain_generation, created_at, last_changed_at)
		SELECT $1, 'AG' || $2 || lpad(upper(to_hex(n)), 9, '0'), $3 + n, d.route, '{alertname,cluster}',
		       jsonb_build_object('alertname', d.title, 'cluster', d.cluster),
		       sha256(convert_to(d.title || '/' || d.cluster, 'UTF8')), d.title,
		       jsonb_build_object('alertname', d.title, 'cluster', d.cluster, 'namespace', 'ns-' || n % 50,
		                          'team', d.team),
		       '{}', ARRAY[$4::bigint], d.status, d.severity, d.severity = 'critical',
		       CASE WHEN d.status = 'acknowledged' THEN d.person END,
		       CASE WHEN d.status = 'acknowledged' THEN d.first_ack END,
		       d.first_ack, CASE WHEN d.first_ack IS NOT NULL THEN d.person END,
		       d.status = 'firing' AND (n / 100) % 4 = 0,
		       CASE WHEN n % 11 = 0 THEN 1 + n % 3 ELSE 0 END, d.resolved,
		       CASE WHEN d.resolved IS NULL THEN NULL WHEN n % 3 = 0 THEN 'system' ELSE 'user' END,
		       CASE WHEN d.resolved IS NOT NULL AND n % 3 <> 0 THEN d.person END,
		       CASE WHEN d.resolved IS NOT NULL AND n % 3 = 0 THEN 'resolved' END,
		       CASE WHEN d.resolved IS NULL THEN 1 ELSE 0 END, CASE WHEN d.resolved IS NULL THEN 0 ELSE 1 END,
		       d.created + interval '1 second', CASE WHEN n % 11 = 0 THEN 3 + 2 * (1 + n % 3) ELSE 3 END,
		       CASE WHEN d.resolved IS NOT NULL AND $5::bigint > 0 AND n % $5::bigint = 0 THEN 1 ELSE 0 END, d.created,
		       coalesce(d.resolved, d.first_ack, d.created)
		FROM generate_series($6::bigint, $7::bigint) AS n
		CROSS JOIN LATERAL (
		    SELECT $8::timestamptz - (n - 0.5) * $9::float8 * interval '1 second' AS created,
		           'Alert' || lpad(floor($10 * power(((n * 7919) % 1000) / 1000.0, 2))::int::text, 3, '0') AS title,
		           CASE WHEN n % 100 = 1 THEN 'cluster-' || n ELSE 'cluster-' || n % 20 END AS cluster,
		           CASE WHEN n % 100 <> 1 THEN 'resolved' WHEN (n / 100) % 2 = 0 THEN 'firing'
		                ELSE 'acknowledged' END AS status,
		           CASE WHEN n % 5 = 0 THEN 'critical' WHEN n % 5 IN (1, 2) THEN 'warning' ELSE 'info' END AS severity,
		           CASE WHEN n % 2 = 0 THEN $11::bigint ELSE $12::bigint END AS route,
		           CASE WHEN n % 2 = 0 THEN $13::text ELSE $14::text END AS team,
		           (CASE WHEN n % 2 = 0 THEN $15::bigint[] ELSE $16::bigint[] END)[1 + (n / 2) % $17] AS person) d0
		CROSS JOIN LATERAL (
		    SELECT d0.*,
		           CASE WHEN d0.status = 'acknowledged' OR (d0.status = 'resolved' AND n % 3 <> 0)
		                THEN d0.created + (1 + n % 15) * interval '1 minute' END AS first_ack,
		           CASE WHEN d0.status = 'resolved' THEN d0.created + (5 + n % 120) * interval '1 minute' END AS resolved) d`,
		s.org, s.prefix, base, s.integration, plan.every, lo, hi, plan.now, plan.step, dashboardTitles, pay.route,
		search.route, pay.name, search.name, pay.people, search.people, dashboardPeople); err != nil {
		return fmt.Errorf("the summary rows: %w", err)
	}
	if err := s.pinSummaries(ctx, tx, base+int64(lo), last); err != nil {
		return fmt.Errorf("the summary presentations: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO alert_group_teams (org_id, alert_group_id, team_id, rule, joined_at)
		SELECT g.org_id, g.id, t.team, 'label', g.created_at
		FROM alert_groups g
		CROSS JOIN LATERAL (VALUES (CASE WHEN g.route_id = $4 THEN $5::bigint ELSE $6::bigint END),
		                           (CASE WHEN (g.number - $7) % 10 = 0
		                                 THEN (CASE WHEN g.route_id = $4 THEN $6::bigint ELSE $5::bigint END) END)) AS t(team)
		WHERE g.org_id = $1 AND g.number BETWEEN $2 AND $3 AND t.team IS NOT NULL`,
		s.org, base+int64(lo), base+int64(hi), pay.route, pay.id, search.id, base); err != nil {
		return fmt.Errorf("the Teams of the summary rows: %w", err)
	}
	if plan.every == 0 {
		return nil
	}
	return s.pages(ctx, tx, base+int64(lo), base+int64(hi), base, plan)
}

// All inputs to a new presentation are the same within one Route in this
// batch. Resolve only one per Route and copy it to the other new rows.
func (s dashboardSetup) pinSummaries(ctx context.Context, tx pgx.Tx, from, to int64) error {
	var pinned int64
	for _, team := range s.teams {
		var first int64
		err := tx.QueryRow(ctx, `SELECT id FROM alert_groups
			WHERE org_id=$1 AND number BETWEEN $2 AND $3 AND route_id=$4 AND left(public_id,5)=$5
			ORDER BY number LIMIT 1`, s.org, from, to, team.route, "AG"+s.prefix).Scan(&first)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err := groups.PinFixturePresentation(ctx, tx, s.org, first); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO alert_group_presentations
			(org_id,alert_group_id,legacy,route_id,route_revision,organization_revision,
			 profile_id,profile_revision,content_revision,format_version,document)
			SELECT g.org_id,g.id,p.legacy,p.route_id,p.route_revision,p.organization_revision,
			       p.profile_id,p.profile_revision,p.content_revision,p.format_version,p.document
			FROM alert_groups g
			JOIN alert_group_presentations p ON p.org_id=$1 AND p.alert_group_id=$6 AND p.route_id=g.route_id
			WHERE g.org_id=$1 AND g.number BETWEEN $2 AND $3 AND g.route_id=$4
			  AND left(g.public_id,5)=$5 AND g.id<>$6`, s.org, from, to, team.route, "AG"+s.prefix, first)
		if err != nil {
			return err
		}
		pinned += 1 + tag.RowsAffected()
	}
	if pinned != to-from+1 {
		return fmt.Errorf("saved %d presentations for %d summaries", pinned, to-from+1)
	}
	return nil
}

// pages writes, for the summary rows numbered from to to whose row number past base is a multiple of plan.every, the
// stopped run of its Team's chain, with the steps it kept and the person it Paged, its Mention and its call, and their
// person.
func (s dashboardSetup) pages(ctx context.Context, tx pgx.Tx, from, to, base int64, plan dashboardPlan) error {
	pay, search := s.teams[0], s.teams[1]
	if _, err := tx.Exec(ctx, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_id, chain_name,
		owning_team_id, sources, steps, step_index, state, generation, started_at, ended_at, stop_command)
		SELECT g.org_id, 'ER' || $5 || lpad(upper(to_hex(g.number - $4)), 9, '0'), g.id, c.chain, c.name, c.team,
		       jsonb_build_array(jsonb_build_object('kind', 'team', 'team_id', c.team)),
		       jsonb_build_array(
		           jsonb_build_object('number', 1, 'kind', 'page_people', 'importance', 'important',
		                              'user_ids', jsonb_build_array(p.person)),
		           jsonb_build_object('number', 2, 'kind', 'call', 'call_target', 'people', 'gateway_id', $6::bigint,
		                              'user_ids', jsonb_build_array(p.person)),
		           jsonb_build_object('number', 3, 'kind', 'wait', 'wait_seconds', 300)),
		       2, 'stopped', 1, g.created_at + interval '1 second',
		       coalesce(g.first_acknowledged_at, g.resolved_at),
		       CASE WHEN g.first_acknowledged_at IS NOT NULL THEN 'acknowledge' ELSE 'resolve' END
		FROM alert_groups g
		JOIN (VALUES ($8::bigint, $9::bigint, $10::text, $11::bigint, $12::bigint[]),
		             ($13::bigint, $14::bigint, $15::text, $16::bigint, $17::bigint[])) AS c(route, chain, name, team, people)
		  ON c.route = g.route_id
		CROSS JOIN LATERAL (SELECT c.people[1 + ((g.number - $4) / 2) % $18] AS person) p
		WHERE g.org_id = $1 AND g.number BETWEEN $2 AND $3 AND (g.number - $4) % $7 = 0 AND g.status = 'resolved'`,
		s.org, from, to, base, s.prefix, s.gateway, plan.every, pay.route, pay.chain, pay.name, pay.id, pay.people,
		search.route, search.chain, search.name, search.id, search.people, dashboardPeople); err != nil {
		return fmt.Errorf("the runs: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id, step_number, kind,
		importance, chain_team_id, state, reason, created_at, ended_at, gateway_connection_id, run_step_seq,
		destination_types, outside_working_hours)
		SELECT r.org_id, r.alert_group_id, r.id, k.step, k.kind, 'important', r.owning_team_id,
		       CASE WHEN x.missed THEN 'not_delivered' ELSE 'delivered' END, CASE WHEN x.missed THEN k.reason END,
		       x.made, x.made + interval '30 seconds', CASE WHEN k.kind = 'call' THEN $5::bigint END, k.step,
		       CASE WHEN k.kind = 'call' THEN '{}'::text[] ELSE '{mattermost}'::text[] END,
		       CASE WHEN x.made >= $6::timestamptz
		            THEN extract(isodow FROM x.made AT TIME ZONE $7::text) > 5
		                 OR extract(hour FROM x.made AT TIME ZONE $7::text) NOT BETWEEN 9 AND 17 END
		FROM escalation_runs r
		JOIN alert_groups g ON g.org_id = r.org_id AND g.id = r.alert_group_id
		CROSS JOIN (VALUES (1, 'mention', 'no_account_link', 17), (2, 'call', 'call_refused', 13))
		    AS k(step, kind, reason, missed_every)
		CROSS JOIN LATERAL (SELECT g.created_at + k.step * interval '30 seconds' AS made,
		                           (g.number - $4) % k.missed_every = 0 AS missed) x
		WHERE r.org_id = $1 AND g.org_id = $1 AND g.number BETWEEN $2 AND $3`,
		s.org, from, to, base, s.gateway, plan.recorded, s.zone); err != nil {
		return fmt.Errorf("the Pages: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO page_users (org_id, page_id, user_id, outcome, reason)
		SELECT p.org_id, p.id, (r.steps -> (p.step_number - 1) -> 'user_ids' ->> 0)::bigint, p.state, p.reason
		FROM pages p
		JOIN escalation_runs r ON r.org_id = p.org_id AND r.id = p.escalation_run_id
		JOIN alert_groups g ON g.org_id = p.org_id AND g.id = p.alert_group_id
		WHERE p.org_id = $1 AND g.org_id = $1 AND g.number BETWEEN $2 AND $3`, s.org, from, to); err != nil {
		return fmt.Errorf("the people of the Pages: %w", err)
	}
	return nil
}
