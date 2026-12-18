// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package escalation_test

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/auth"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/escalation"
	"github.com/muster-io/muster/internal/escalation/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/integrations"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/notificationrules"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/teams"
	"github.com/muster-io/muster/internal/timers"
	timersdb "github.com/muster-io/muster/internal/timers/dbgen"
)

// runsEnv is the setup of the chains with a Route, the dispatcher, the runs of two replicas on one business clock, and
// the chains devops, of the Route, and payments, of the Route and of the Team payments.
type runsEnv struct {
	*env
	clock    *clock.Manual
	routes   *routing.Service
	groups   *groups.Service
	runs     *escalation.Runs
	other    *escalation.Runs
	route    routing.Route
	devops   escalation.Chain
	payments escalation.Chain
	log      *bytes.Buffer
}

func setupRuns(t *testing.T, s dbtest.Server) *runsEnv {
	t.Helper()
	ctx := t.Context()
	e := &runsEnv{env: setup(t, s), clock: clock.NewManual(t0), log: &bytes.Buffer{}}
	for _, stmt := range []string{
		`CREATE TABLE timeline_entries_p202611 PARTITION OF timeline_entries
			FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')`,
	} {
		if _, err := e.d.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	logger := logging.New(e.log, logging.LevelInfo)
	w := audit.NewWriter(logger, e.clock)
	store := routing.NewStore(e.d.Pool)
	if err := routing.EnsureDefault(ctx, store, e.orgID, t0); err != nil {
		t.Fatal(err)
	}
	e.routes = routing.New(routing.Config{OrgID: e.orgID, Store: store, Audit: w, Business: e.clock,
		Real: clock.Real{}, Router: routing.NewRouter(e.orgID), Log: logger})
	e.groups = groups.New(groups.Config{OrgID: e.orgID, Store: groups.NewStore(e.d.Pool), Audit: w,
		Business: e.clock, Real: clock.NewManual(t0), Log: logger})
	chains := escalation.New(escalation.Config{OrgID: e.orgID, Store: escalation.NewStore(e.d.Pool), Audit: w,
		Business: e.clock})
	cfg := escalation.RunsConfig{DB: e.d.Pool, Groups: e.groups, OnCalls: e.schedules, Log: logger}
	e.runs, e.other = chains.Runs(cfg), chains.Runs(cfg)
	e.groups.SetChainRuns(e.runs)
	var err error
	page := func(importance string) escalation.StepInput {
		return escalation.StepInput{Kind: escalation.KindPageOnCall, ScheduleID: ptr(e.main.PublicID),
			Importance: ptr(importance)}
	}
	if e.devops, err = chains.Create(ctx, by, escalation.Input{Name: "devops", Steps: []escalation.StepInput{
		page("normal"), {Kind: escalation.KindWait, WaitSeconds: ptr(600)}, page("important")}}); err != nil {
		t.Fatal(err)
	}
	if e.payments, err = chains.Create(ctx, by, escalation.Input{Name: "payments",
		OwningTeamID: ptr(e.env.payments.PublicID), Steps: []escalation.StepInput{page("normal"),
			{Kind: escalation.KindWait, WaitSeconds: ptr(600)},
			{Kind: escalation.KindPagePeople, UserIDs: &[]string{e.people["petr"]}, Importance: ptr("important"),
				Condition: ptr("critical")}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.teams.Update(ctx, teamAdmin, e.env.payments.PublicID, nil, teams.Input{Name: "payments",
		Slug: "payments", ChainEntries: &[]teams.ChainEntry{{ChainID: e.payments.PublicID}}}); err != nil {
		t.Fatal(err)
	}
	e.route = e.newRoute(t, "infra", true, e.devops.PublicID, e.payments.PublicID)
	return e
}

// newRoute creates a Route with the Paging policy that delivers to the Teams and, with teamChains, runs their chains,
// naming the chains.
func (e *runsEnv) newRoute(t *testing.T, name string, teamChains bool, chains ...string) routing.Route {
	t.Helper()
	entries := make([]routing.ChainEntry, len(chains))
	for i, c := range chains {
		entries[i] = routing.ChainEntry{ChainID: c, Condition: routing.ConditionAny}
	}
	r, err := e.routes.Create(t.Context(), routing.Requester{Actor: audit.System, Transport: audit.TransportSystem},
		routing.Input{Name: name, GroupKey: []string{"alertname"},
			Policy: routing.Profiles()[0].Policy, Matchers: []routing.Matcher{{Label: "team", Op: "=", Value: name}},
			ChainEntries: &entries, DeliverToTeams: ptr(true), RunTeamChains: ptr(teamChains)})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// group inserts a firing warning Alert Group of the Route with the Team payments, and returns its id and public_id.
func (e *runsEnv) group(t *testing.T, number int64, route int64) (int64, string) {
	t.Helper()
	publicID := fmt.Sprintf("AG%012d", number)
	var id int64
	if err := e.d.Pool.QueryRow(t.Context(), `INSERT INTO alert_groups (org_id, public_id, number, route_id,
		group_key_labels, group_key_values, group_key_sha256, title, common_labels, common_annotations,
		integration_ids, status, severity_level, urgent, created_at, last_changed_at)
		VALUES ($1, $2, $3, $4, '{alertname}', '{}', sha256(convert_to($2::text, 'UTF8')), 'OOMKilled', '{}', '{}',
		        '{}', 'firing', 'warning', false, $5, $5)
		RETURNING id`, e.orgID, publicID, number, route, e.clock.Now()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.d.Pool.Exec(t.Context(), `INSERT INTO alert_group_teams (org_id, alert_group_id, team_id, rule,
		joined_at) VALUES ($1, $2, $3, 'label', $4)`, e.orgID, id, e.env.payments.ID, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	return id, publicID
}

// fire fires the timer of a run at its deadline as the worker of runs does, in a transaction of its own.
func fireRun(t *testing.T, e *runsEnv, r *escalation.Runs, run int64) {
	t.Helper()
	var deadline time.Time
	if err := e.d.Pool.QueryRow(t.Context(), `SELECT deadline FROM timers WHERE escalation_run_id = $1`,
		run).Scan(&deadline); err != nil {
		t.Fatalf("the timer of run %d: %v", run, err)
	}
	var after func(context.Context)
	if err := pgx.BeginFunc(t.Context(), e.d.Pool, func(tx pgx.Tx) error {
		var err error
		after, err = r.FireStep(t.Context(), tx, run, deadline)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if after != nil {
		after(t.Context())
	}
}

// TestIntegrationRuns is C-32.FR-4, FR-5, FR-7, FR-14, FR-18, C-32.AC-5, C-32.AC-12 and P-70 on PostgreSQL: the first
// Publication of an Alert Group starts the Route's chain devops and the chain payments, which the Route and the Team
// both name, once with both sources; each run has its own escalation_step timer, naming the run and not the Alert
// Group, beside the Alert Group's Reminder timer; both steps fire through the dispatcher, then two timer workers with
// leases of their own run rounds at once over one database, and each step is made once; payments skips its step for critical; once both ran out the
// Alert Group is Unclaimed with one unclaimed; "How it went" lists the runs; deleting the Alert Group deletes its runs
// and their timers. A Route without "Run the Teams' Escalation chains" starts no chain of its Teams.
func TestIntegrationRuns(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		id, publicID := e.group(t, 1, e.route.ID)
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO timers (org_id, alert_group_id, kind, deadline, notice_number,
			created_at, updated_at) VALUES ($1, $2, 'reminder', $3, 1, $3, $3)`, e.orgID, id,
			t0.Add(4*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := e.groups.MarkPublished(ctx, id, t0, true); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE alert_group_id = $1 OR escalation_run_id IN
			(SELECT id FROM escalation_runs WHERE alert_group_id = $1)`, id); n != 3 {
			t.Errorf("%d timers, want the two of the runs and the reminder", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE kind = 'escalation_step' AND alert_group_id IS NULL
			AND storm_id IS NULL AND escalation_run_id IS NOT NULL`); n != 2 {
			t.Errorf("%d timers of runs naming their run", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE alert_group_id = $1 AND kind = 'ack_timeout'`,
			id); n != 0 {
			t.Error("the ack timeout runs beside the chains")
		}
		chains, err := e.runs.GroupChains(ctx, []string{publicID})
		if err != nil {
			t.Fatal(err)
		}
		runs := chains[publicID]
		if len(runs) != 2 || runs[0].Chain.Name != "devops" || runs[1].Chain.Name != "payments" ||
			len(runs[1].Sources) != 2 || runs[1].Sources[1].Team == nil || runs[0].Step.Number != 1 {
			t.Fatalf("runs %+v", runs)
		}
		var devops, payments int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT (SELECT id FROM escalation_runs WHERE chain_id = $1),
			(SELECT id FROM escalation_runs WHERE chain_id = $2)`, e.devops.ID, e.payments.ID).Scan(&devops,
			&payments); err != nil {
			t.Fatal(err)
		}
		fireRun(t, e, e.runs, devops)
		fireRun(t, e, e.other, payments)
		chains, _ = e.runs.GroupChains(ctx, []string{publicID})
		for _, r := range chains[publicID] {
			if r.Step == nil || r.Step.Number != 2 || r.NextStepAt == nil || !r.NextStepAt.Equal(t0.Add(10*time.Minute)) {
				t.Errorf("after the first steps %+v", r)
			}
		}

		// Two replicas, each with its timer worker and its lease, run rounds at once: the claim gives each step's timer
		// to one of them, and each step is made once.
		e.clock.Set(t0.Add(10 * time.Minute))
		var wg sync.WaitGroup
		for i, r := range []*escalation.Runs{e.runs, e.other} {
			w := &timers.Worker{Store: timers.NewStore(e.d.Pool), Log: logging.New(e.log, logging.LevelInfo),
				Lease: db.Lease{Owner: fmt.Sprintf("replica-%d", i), Duration: timers.Lease,
					Clocks: clock.Clocks{Business: e.clock, Real: clock.Real{}}},
				Organizations: func(context.Context) ([]int64, error) { return []int64{e.orgID}, nil },
				Handlers: map[string]timers.Handler{escalation.TimerKind: func(ctx context.Context, tx timersdb.DBTX,
					_ int64, tm timers.Timer) (func(context.Context), error) {
					return r.FireStep(ctx, tx, *tm.EscalationRunID, tm.Deadline)
				}}}
			for range 3 {
				wg.Go(func() {
					if _, err := w.Round(ctx); err != nil {
						t.Error(err)
					}
				})
			}
		}
		wg.Wait()
		if n := e.count(t, `SELECT count(*) FROM timers WHERE kind = 'escalation_step'`); n != 0 {
			t.Errorf("%d timers of runs left after the rounds", n)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_run_steps WHERE number = 3`); n != 2 {
			t.Errorf("%d steps 3 made, want one per run", n)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_run_steps WHERE run_id = $1 AND number = 3
			AND outcome = 'skipped' AND reason = 'severity'`, payments); n != 1 {
			t.Errorf("payments' step for critical: %d skipped", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1
			AND event = 'escalation_step_skipped' AND reason = 'severity' AND escalation_run_id = $2
			AND escalation_chain_id = $3 AND step_number = 3 AND kind = 'escalation' AND loudness = 'quiet'`, id,
			payments, e.payments.ID); n != 1 {
			t.Errorf("%d escalation_step_skipped", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND event = 'unclaimed'`,
			id); n != 1 || e.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND unclaimed`, id) != 1 {
			t.Errorf("%d unclaimed entries", n)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs WHERE alert_group_id = $1 AND state = 'ran_out'
			AND ended_at IS NOT NULL`, id); n != 2 {
			t.Errorf("%d runs ran out", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE kind = 'escalation_step'`); n != 0 {
			t.Errorf("%d timers of runs left", n)
		}
		page, err := e.runs.ChainRuns(ctx, e.payments.PublicID, nil, 10)
		if err != nil || len(page.Runs) != 1 || page.Runs[0].State != escalation.RunRanOut ||
			len(page.Runs[0].Steps) != 3 || page.Runs[0].Steps[2].Reason != groups.SkipSeverity ||
			page.Runs[0].Group.PublicID != publicID || page.Runs[0].StoppedBy != nil {
			t.Errorf("how it went %+v, %v", page, err)
		}

		// A Route that does not run the Teams' chains starts none of them.
		other := e.newRoute(t, "test", false)
		second, _ := e.group(t, 2, other.ID)
		if err := e.groups.MarkPublished(ctx, second, t0.Add(10*time.Minute), true); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs WHERE alert_group_id = $1`, second); n != 0 {
			t.Errorf("%d runs without the Teams' chains", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE alert_group_id = $1 AND kind = 'ack_timeout'`,
			second); n != 1 {
			t.Errorf("no ack timeout on an alert group without chains")
		}

		// Deleting the Alert Group deletes its runs and their timers.
		if _, err := e.d.Pool.Exec(ctx, `DELETE FROM alert_groups WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs WHERE alert_group_id = $1`, id) +
			e.count(t, `SELECT count(*) FROM escalation_run_steps WHERE run_id IN ($1, $2)`, devops, payments) +
			e.count(t, `SELECT count(*) FROM timers WHERE alert_group_id = $1`, id); n != 0 {
			t.Errorf("%d rows left of the deleted alert group", n)
		}
	})
}

// TestIntegrationRunTimerCascade: deleting an Alert Group whose runs still run deletes the runs and their live timers,
// and no other's; a stop deletes the timers in the stop's transaction.
func TestIntegrationRunTimerCascade(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		id, _ := e.group(t, 1, e.route.ID)
		if err := e.groups.MarkPublished(ctx, id, t0, true); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE kind = 'escalation_step'`); n != 2 {
			t.Fatalf("%d timers", n)
		}
		// Deleting an Alert Group whose runs still run deletes the runs and their live timers.
		other, _ := e.group(t, 2, e.route.ID)
		if err := e.groups.MarkPublished(ctx, other, t0, true); err != nil {
			t.Fatal(err)
		}
		if _, err := e.d.Pool.Exec(ctx, `DELETE FROM alert_groups WHERE id = $1`, other); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs WHERE alert_group_id = $1`, other) +
			e.count(t, `SELECT count(*) FROM timers WHERE kind = 'escalation_step'`); n != 2 {
			t.Errorf("after deleting an alert group with live runs: %d rows, want the two runs and timers of the other", n)
		}
		if err := pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
			return e.runs.Stop(ctx, tx, &groups.Group{ID: id, PublicID: "AG000000000001", Number: 1},
				groups.ChainStop{Command: groups.StopResolve, At: t0})
		}); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE kind = 'escalation_step'`) +
			e.count(t, `SELECT count(*) FROM escalation_runs WHERE state <> 'stopped'`); n != 0 {
			t.Errorf("%d timers or running runs after the stop", n)
		}
		if _, err := e.d.Pool.Exec(ctx, `DELETE FROM alert_groups WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs`); n != 0 {
			t.Errorf("%d runs left", n)
		}
	})
}

// TestIntegrationRunStepLimit is C-32.FR-15 and FR-7 on PostgreSQL: a chain of repeats nested four deep without a wait
// runs out at escalation.MaxStepsPerRun steps, over several firings, and its Alert Group is Unclaimed with one
// unclaimed and no timer left.
func TestIntegrationRunStepLimit(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		repeat := escalation.StepInput{Kind: escalation.KindRepeat, RepeatFrom: ptr(1), RepeatTimes: ptr(10)}
		c, err := escalation.New(escalation.Config{OrgID: e.orgID, Store: escalation.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logging.New(e.log, logging.LevelInfo), e.clock), Business: e.clock}).Create(ctx, by,
			escalation.Input{Name: "nested", Steps: []escalation.StepInput{{Kind: escalation.KindPageOnCall,
				ScheduleID: ptr(e.main.PublicID), Importance: ptr("normal")}, repeat, repeat, repeat, repeat}})
		if err != nil {
			t.Fatal(err)
		}
		r := e.newRoute(t, "nested", false, c.PublicID)
		id, _ := e.group(t, 3, r.ID)
		if err := e.groups.MarkPublished(ctx, id, t0, true); err != nil {
			t.Fatal(err)
		}
		var run int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM escalation_runs WHERE alert_group_id = $1`, id).
			Scan(&run); err != nil {
			t.Fatal(err)
		}
		for range 10 {
			if e.count(t, `SELECT count(*) FROM timers WHERE escalation_run_id = $1`, run) == 0 {
				break
			}
			fireRun(t, e, e.runs, run)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_run_steps WHERE run_id = $1`, run); n !=
			escalation.MaxStepsPerRun {
			t.Errorf("%d steps, want %d", n, escalation.MaxStepsPerRun)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs WHERE id = $1 AND state = 'ran_out'`, run) +
			e.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND unclaimed`, id) +
			e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND event = 'unclaimed'`,
				id); n != 3 {
			t.Errorf("ran out, Unclaimed and one unclaimed: %d of 3", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE escalation_run_id = $1`, run); n != 0 {
			t.Errorf("%d timers left", n)
		}
	})
}

func (e *runsEnv) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.d.Pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// petr is the responder petr as the caller of Commands.
func (e *runsEnv) petr(t *testing.T) groups.Caller {
	t.Helper()
	var id int64
	if err := e.d.Pool.QueryRow(t.Context(), `SELECT id FROM users WHERE public_id = $1`, e.people["petr"]).
		Scan(&id); err != nil {
		t.Fatal(err)
	}
	return groups.Caller{Actor: audit.User(id, e.people["petr"]), Transport: audit.TransportUI,
		Permissions: []auth.Permission{"alert-groups:read", groups.PermissionAcknowledge, groups.PermissionResolve,
			groups.PermissionSnooze}}
}

// TestIntegrationStartOver is C-32.FR-5, FR-7 and FR-18 on PostgreSQL: Acknowledge stops only the run still running,
// leaving the one that ran out as it was; Unacknowledge opens a second start whose runs are new and are the only ones
// the read of the Alert Group gives; once those ran out, the Alert Group is Unclaimed, the stopped run of the first
// start not counted.
func TestIntegrationStartOver(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		single, err := escalation.New(escalation.Config{OrgID: e.orgID, Store: escalation.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logging.New(e.log, logging.LevelInfo), e.clock), Business: e.clock}).Create(ctx, by,
			escalation.Input{Name: "single", Steps: []escalation.StepInput{{Kind: escalation.KindPageOnCall,
				ScheduleID: ptr(e.main.PublicID), Importance: ptr("normal")}}})
		if err != nil {
			t.Fatal(err)
		}
		r := e.newRoute(t, "restart", false, single.PublicID, e.devops.PublicID)
		id, publicID := e.group(t, 4, r.ID)
		if err := e.groups.MarkPublished(ctx, id, t0, true); err != nil {
			t.Fatal(err)
		}
		runOf := func(chain int64, generation int) int64 {
			t.Helper()
			var run int64
			if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM escalation_runs WHERE alert_group_id = $1 AND chain_id = $2
				AND generation = $3`, id, chain, generation).Scan(&run); err != nil {
				t.Fatalf("the run of chain %d in start %d: %v", chain, generation, err)
			}
			return run
		}
		fireRun(t, e, e.runs, runOf(single.ID, 1))
		fireRun(t, e, e.runs, runOf(e.devops.ID, 1))
		petr := e.petr(t)
		if _, err := e.groups.Acknowledge(ctx, petr, publicID); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs WHERE alert_group_id = $1 AND
			((chain_id = $2 AND state = 'ran_out' AND stop_command IS NULL) OR
			 (chain_id = $3 AND state = 'stopped' AND stop_command = 'acknowledge'))`, id, single.ID,
			e.devops.ID); n != 2 {
			t.Errorf("after the acknowledge: %d of 2 runs as expected", n)
		}
		if _, err := e.groups.Unacknowledge(ctx, petr, publicID); err != nil {
			t.Fatal(err)
		}
		chains, err := e.runs.GroupChains(ctx, []string{publicID})
		if err != nil {
			t.Fatal(err)
		}
		if got := chains[publicID]; len(got) != 2 || got[0].State != escalation.RunRunning ||
			got[1].State != escalation.RunRunning {
			t.Fatalf("the second start %+v", got)
		}
		fireRun(t, e, e.runs, runOf(single.ID, 2))
		devops := runOf(e.devops.ID, 2)
		fireRun(t, e, e.runs, devops)
		if e.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND unclaimed`, id) != 0 {
			t.Error("Unclaimed while devops still runs")
		}
		e.clock.Set(t0.Add(10 * time.Minute))
		fireRun(t, e, e.runs, devops)
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND unclaimed`, id) +
			e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND event = 'unclaimed'`,
				id); n != 2 {
			t.Errorf("once the second start ran out: Unclaimed and one unclaimed, %d of 2", n)
		}
		// Unclaimed ends with the acknowledge that stops being firing (alert_groups_unclaimed_check).
		if _, err := e.groups.Acknowledge(ctx, petr, publicID); err != nil {
			t.Fatal(err)
		}
	})
}

// TestIntegrationNewAlertsStartOver is C-36.FR-7, C-36.AC-6, C-32.FR-5 and FR-12 on PostgreSQL: on the Route
// "payments-critical" with new_alerts_remove_ack on and a chain whose step 1 Pages petr, its Page reaches him; he becomes
// an Assignee; his Acknowledge stops the run and clears the Assignees; a new Alert of another service, grouped by
// AlertChanges, removes the acknowledgement and starts the chain over at step 1 in a second start — the run of the first
// keeping the stop of the acknowledgement, as a start-over marks started_over only a run still running — without
// touching the Assignees, which the Page of the new run fills again; petr's next Acknowledge is an acknowledged, not a
// takeover.
func TestIntegrationNewAlertsStartOver(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		logger := logging.New(e.log, logging.LevelInfo)
		d := e.pageDestinations(t)
		targets := pageTargets{{DestinationID: d.mm, Type: "mattermost", Source: groups.PageSourceRoute,
			Linked: []int64{d.petr}}}
		rules := notificationrules.New(notificationrules.Config{OrgID: e.orgID,
			Store: notificationrules.NewStore(e.d.Pool), Business: e.clock}).Runs(notificationrules.RunsConfig{
			Business: e.clock, TimersChannel: groups.TimersChannel})
		chains := escalation.New(escalation.Config{OrgID: e.orgID, Store: escalation.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logger, e.clock), Business: e.clock})
		runs := chains.Runs(escalation.RunsConfig{DB: e.d.Pool, Groups: e.groups, OnCalls: e.schedules,
			Pages: escalation.NewPages(escalation.PagesConfig{OnCalls: e.schedules, Rules: rules, Targets: targets,
				Business: e.clock}), Log: logger})
		e.groups.SetChainRuns(runs)
		e.groups.SetPageTargets(targets)
		// The wait keeps the run running after its Page, so that the acknowledgement stops it.
		chain, err := chains.Create(ctx, by, escalation.Input{Name: "people", Steps: []escalation.StepInput{
			{Kind: escalation.KindPagePeople, UserIDs: &[]string{e.people["petr"]}, Importance: ptr("normal")},
			{Kind: escalation.KindWait, WaitSeconds: ptr(600)}}})
		if err != nil {
			t.Fatal(err)
		}
		r := e.newRoute(t, "payments-critical", false, chain.PublicID)
		e.exec(t, `UPDATE routes SET new_alerts_remove_ack = true WHERE id = $1`, r.ID)
		if err := integrations.EnsureBuiltin(ctx, integrations.NewStore(e.d.Pool), e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		integration := e.id(t, `SELECT id FROM integrations WHERE org_id = $1 ORDER BY id LIMIT 1`, e.orgID)
		fire := func(service string) {
			t.Helper()
			id := e.id(t, `INSERT INTO alerts (org_id, integration_id, fingerprint, labels, annotations, status,
				starts_at, fired_at, first_seen_at, last_seen_at, route_id, severity_level, updated_at)
				VALUES ($1, $2, $3, $4::jsonb, '{}', 'firing', $5, $5, $5, $5, $6, 'warning', $5) RETURNING id`,
				e.orgID, integration, "fp-"+service, fmt.Sprintf(`{"alertname":"PaymentsDown","service":%q}`, service),
				e.clock.Now(), r.ID)
			var routed ingest.Routed
			if err := pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
				var err error
				routed, err = e.groups.AlertChanges(ctx, tx, []ingest.AlertChange{{Kind: ingest.ChangeFired,
					AlertID: id}})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if routed.Committed != nil {
				routed.Committed(ctx)
			}
		}
		fire("api")
		group := e.id(t, `SELECT alert_group_id FROM alert_group_alerts ORDER BY id LIMIT 1`)
		var publicID string
		if err := e.d.Pool.QueryRow(ctx, `SELECT public_id FROM alert_groups WHERE id = $1`, group).
			Scan(&publicID); err != nil {
			t.Fatal(err)
		}
		if err := e.groups.MarkPublished(ctx, group, t0, true); err != nil {
			t.Fatal(err)
		}
		runOf := func(generation int) int64 {
			t.Helper()
			return e.id(t, `SELECT id FROM escalation_runs WHERE alert_group_id = $1 AND chain_id = $2
				AND generation = $3`, group, chain.ID, generation)
		}
		// The Page of step 1 of a run reaches petr, as its delivered replies report.
		reached := func(run int64) {
			t.Helper()
			fireRun(t, e, runs, run)
			page := e.id(t, `SELECT id FROM pages WHERE escalation_run_id = $1 AND step_number = 1`, run)
			var after func(context.Context)
			if err := pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
				var err error
				after, err = e.groups.SettlePage(ctx, tx, group, groups.PageOutcome{Page: page,
					Reached: []int64{d.petr}, Ended: true, Delivered: true})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if after != nil {
				after(ctx)
			}
		}
		assignees := func() int {
			return e.count(t, `SELECT count(*) FROM alert_group_assignees WHERE alert_group_id = $1`, group)
		}
		first := runOf(1)
		reached(first)
		if n := assignees(); n != 1 {
			t.Fatalf("%d assignees after the first page", n)
		}
		petr := e.petr(t)
		e.clock.Advance(time.Minute)
		if _, err := e.groups.Acknowledge(ctx, petr, publicID); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Minute)
		fire("web")
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND status = 'firing'
			AND owner_user_id IS NULL AND chain_generation = 2 AND first_acknowledged_by_user_id = $2`, group,
			d.petr); n != 1 {
			t.Fatal("the new alert did not remove the acknowledgement into a second start")
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND event = 'alerts_added'
			AND kind = 'alerts' AND from_status = 'acknowledged' AND to_status = 'firing'
			AND previous_owner_user_id = $2 AND actor_kind = 'system' AND transport = 'system'`, group,
			d.petr); n != 1 {
			t.Errorf("%d removals in the timeline", n)
		}
		second := runOf(2)
		if n := e.count(t, `SELECT count(*) FROM escalation_runs WHERE (id = $1 AND state = 'stopped'
			AND stop_command = 'acknowledge') OR (id = $2 AND state = 'running')`, first, second); n != 2 {
			t.Errorf("%d of 2 runs as expected after the removal", n)
		}
		if n := assignees(); n != 0 {
			t.Errorf("the removal brought back %d assignees", n)
		}
		reached(second)
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND event = 'paged'
			AND escalation_run_id = $2 AND step_number = 1`, group, second); n != 1 {
			t.Errorf("%d pages of step 1 of the second start", n)
		}
		if n := assignees(); n != 1 {
			t.Errorf("%d assignees after the page of the second start", n)
		}
		e.clock.Advance(time.Minute)
		if _, err := e.groups.Acknowledge(ctx, petr, publicID); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1
			AND event = 'acknowledged'`, group); n != 2 {
			t.Errorf("%d acknowledged entries", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND event = 'takeover'`,
			group); n != 0 {
			t.Errorf("%d takeovers", n)
		}
	})
}

// TestIntegrationUnclaimedUnpublished is C-17.FR-3 and C-32.FR-7 on PostgreSQL: an Alert Group that no Destination
// reached, whose chains ran out so that it is Unclaimed without a Publication, can be acknowledged, snoozed and
// resolved, Unclaimed ending each time, under alert_groups_unclaimed_check.
func TestIntegrationUnclaimedUnpublished(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		petr := e.petr(t)
		for i, run := range []func(publicID string) error{
			func(id string) error { _, err := e.groups.Acknowledge(ctx, petr, id); return err },
			func(id string) error {
				_, err := e.groups.Snooze(ctx, petr, id, groups.SnoozeEnd{Until: ptr(e.clock.Now().Add(time.Hour))})
				return err
			},
			func(id string) error { _, err := e.groups.Resolve(ctx, petr, id, nil); return err },
		} {
			id, publicID := e.group(t, int64(10+i), e.route.ID)
			e.exec(t, `UPDATE alert_groups SET chain_generation = 1, unclaimed = true WHERE id = $1`, id)
			if err := run(publicID); err != nil {
				t.Fatalf("command %d: %v", i, err)
			}
			if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND NOT unclaimed
				AND first_published_at IS NULL AND status <> 'firing'`, id); n != 1 {
				t.Errorf("command %d: still Unclaimed or firing", i)
			}
		}
	})
}

// TestIntegrationRunStepsRetention is C-09.FR-16 and C-32.FR-18 on PostgreSQL: "How it went" hides the steps of the
// runs of an Alert Group resolved retention.alert_details ago before they are deleted; the retention of the details
// then deletes them, keeping its runs with its summary row, and keeps those of a recent one.
func TestIntegrationRunStepsRetention(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		old, _ := e.group(t, 20, e.route.ID)
		recent, _ := e.group(t, 21, e.route.ID)
		for _, id := range []int64{old, recent} {
			if err := e.groups.MarkPublished(ctx, id, t0, true); err != nil {
				t.Fatal(err)
			}
			var run int64
			if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM escalation_runs WHERE alert_group_id = $1
				AND chain_id = $2`, id, e.devops.ID).Scan(&run); err != nil {
				t.Fatal(err)
			}
			fireRun(t, e, e.runs, run)
		}
		e.exec(t, `UPDATE alert_groups SET status = 'resolved', resolved_at = $2, resolved_by_kind = 'system',
			resolve_reason = 'resolved', unclaimed = false WHERE id = ANY($1)`, []int64{old, recent}, t0)
		e.exec(t, `UPDATE alert_groups SET resolved_at = $2 WHERE id = $1`, recent, t0.Add(90*24*time.Hour))
		// Before the retention runs, "How it went" already hides the steps of the old Alert Group.
		e.clock.Set(t0.Add(91 * 24 * time.Hour))
		page, err := e.runs.ChainRuns(ctx, e.devops.PublicID, nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		shown := map[int64]int{}
		for _, run := range page.Runs {
			if run.Group.Number == 20 || run.Group.Number == 21 {
				shown[run.Group.Number] = len(run.Steps)
			}
		}
		if shown[20] != 0 || shown[21] == 0 {
			t.Errorf("steps shown by alert group %v", shown)
		}
		got, err := groups.Purge(ctx, groups.NewStore(e.d.Pool), e.orgID, t0.Add(91*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_run_steps s JOIN escalation_runs r ON r.id = s.run_id
			WHERE r.alert_group_id = $1`, old); n != 0 || got.Details == 0 {
			t.Errorf("%d steps of the old alert group left, purged %+v", n, got)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs WHERE alert_group_id = $1`, old); n == 0 {
			t.Error("the runs of the old alert group went with their steps")
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_run_steps s JOIN escalation_runs r ON r.id = s.run_id
			WHERE r.alert_group_id = $1`, recent); n == 0 {
			t.Error("the steps of the recent alert group went")
		}
	})
}

// TestIntegrationRunOwningTeam is C-25.FR-9, C-32.FR-14 and P-73 on PostgreSQL: a run takes the owning Team its chain
// has when it starts and keeps it; a step limited to Working hours is skipped outside that Team's, at a time inside
// the Organization's, and still after the chain was given another owning Team whose hours are the Organization's.
func TestIntegrationRunOwningTeam(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		// Monday 2026-11-16 12:00 UTC: inside the Organization's Working hours, outside those of payments.
		e.exec(t, `UPDATE organizations SET working_days = '{monday,tuesday,wednesday,thursday,friday}',
			workday_start = '09:00', workday_end = '18:00', time_zone = 'UTC' WHERE id = $1`, e.orgID)
		if _, err := e.teams.Update(ctx, teamAdmin, e.env.payments.PublicID, nil, teams.Input{Name: "payments",
			Slug: "payments", OwnWorkingHours: true, WorkingHours: &teams.WorkingHours{Days: []string{"saturday"},
				Start: "09:00", End: "18:00", TimeZone: "UTC"}}); err != nil {
			t.Fatal(err)
		}
		ops, err := e.teams.Create(ctx, teamAdmin, teams.Input{Name: "ops", Slug: "ops"})
		if err != nil {
			t.Fatal(err)
		}
		chains := escalation.New(escalation.Config{OrgID: e.orgID, Store: escalation.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logging.New(e.log, logging.LevelInfo), e.clock), Business: e.clock})
		steps := []escalation.StepInput{{Kind: escalation.KindPageTeam, WorkingHoursOnly: ptr(true)},
			{Kind: escalation.KindWait, WaitSeconds: ptr(600)}, {Kind: escalation.KindPageTeam, WorkingHoursOnly: ptr(true)}}
		c, err := chains.Create(ctx, by, escalation.Input{Name: "hours", OwningTeamID: ptr(e.env.payments.PublicID),
			Steps: steps})
		if err != nil {
			t.Fatal(err)
		}
		r := e.newRoute(t, "hours", false, c.PublicID)
		id, _ := e.group(t, 30, r.ID)
		if err := e.groups.MarkPublished(ctx, id, t0, true); err != nil {
			t.Fatal(err)
		}
		var run int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM escalation_runs WHERE alert_group_id = $1
			AND owning_team_id = $2`, id, e.env.payments.ID).Scan(&run); err != nil {
			t.Fatalf("the run with the owning team of its chain: %v", err)
		}
		fireRun(t, e, e.runs, run)
		// The chain changes its owning Team while the run runs: the run keeps the one it started with.
		if _, err := chains.Update(ctx, by, c.PublicID, nil, escalation.Input{Name: "hours",
			OwningTeamID: ptr(ops.PublicID), Steps: steps}); err != nil {
			t.Fatal(err)
		}
		e.clock.Set(t0.Add(10 * time.Minute))
		fireRun(t, e, e.runs, run)
		if n := e.count(t, `SELECT count(*) FROM escalation_run_steps WHERE run_id = $1 AND number IN (1, 3)
			AND outcome = 'skipped' AND reason = 'outside_working_hours'`, run); n != 2 {
			t.Errorf("%d of the 2 steps for the working hours of payments skipped", n)
		}
		// A run that starts now takes the new owning Team, whose hours are the Organization's.
		other, _ := e.group(t, 31, r.ID)
		if err := e.groups.MarkPublished(ctx, other, t0.Add(10*time.Minute), true); err != nil {
			t.Fatal(err)
		}
		var next int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM escalation_runs WHERE alert_group_id = $1
			AND owning_team_id = $2`, other, ops.ID).Scan(&next); err != nil {
			t.Fatalf("the next run with the new owning team: %v", err)
		}
		fireRun(t, e, e.runs, next)
		if n := e.count(t, `SELECT count(*) FROM escalation_run_steps WHERE run_id = $1 AND number = 1
			AND outcome = 'made'`, next); n != 1 {
			t.Error("the step of the next run was not made in the working hours of the organization")
		}
	})
}

// runPagesOf renders the steps of a run with their Pages, a step per line as number/outcome: and each Page as
// kind/outcome/reason/people/team/everyone, each person as login=outcome, with :reason when there is one.
func runPagesOf(r escalation.ChainRun) string {
	var b strings.Builder
	for _, st := range r.Steps {
		fmt.Fprintf(&b, "%d/%s:", st.Number, st.Outcome)
		for _, p := range st.Pages {
			fmt.Fprintf(&b, " %s/%s/%s", p.Kind, p.Outcome, p.Reason)
			for _, u := range p.People {
				b.WriteString("/" + u.User.Login + "=" + u.Outcome)
				if u.Reason != "" {
					b.WriteString(":" + u.Reason)
				}
			}
			if p.Team != nil {
				b.WriteString("/team:" + p.Team.Slug)
			}
			if p.Everyone != "" {
				b.WriteString("/everyone:" + p.Everyone)
			}
			if p.Gateway != nil {
				b.WriteString("/gw:" + p.Gateway.Name)
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

// TestIntegrationRunPages is C-32.FR-18, C-32.AC-17 and C-09.FR-16 on PostgreSQL: "How it went" lists with each step
// the run made its Pages by Mention, by the run step they carry — a Page of a step's first Mentions its own, a later
// Mention of a Notification rule that of its rule run, so on the step that started the rule — with their people, each
// with the outcome and the reason of the Page for them (C-32.FR-10, FR-12), the Team or the word for everyone of a Page
// of a Team, and their outcome and reason; a Page or a rule run written before migration 0050, without a run step, goes
// to the latest step of its number made at or before it; a call through a Notification gateway is a Page of its step
// with its gateway and its person, not delivered without a reason when the call was not made; and the Pages of an
// Alert Group whose details are removed are hidden with its steps.
func TestIntegrationRunPages(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		start := func(number int64) (int64, int64) {
			t.Helper()
			id, _ := e.group(t, number, e.route.ID)
			if err := e.groups.MarkPublished(ctx, id, t0, true); err != nil {
				t.Fatal(err)
			}
			var run int64
			if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM escalation_runs WHERE alert_group_id = $1
				AND chain_id = $2`, id, e.devops.ID).Scan(&run); err != nil {
				t.Fatal(err)
			}
			fireRun(t, e, e.runs, run)
			return id, run
		}
		g1, r1 := start(40)
		g2, r2 := start(41)
		e.clock.Set(t0.Add(10 * time.Minute))
		fireRun(t, e, e.runs, r1)
		fireRun(t, e, e.runs, r2)
		// Each run made step 1 (run step 1) and the wait 2 (run step 2) at t0, and step 3 (run step 3) at t0+10m.
		rule := func(group, run int64, seq any) int64 {
			t.Helper()
			var id int64
			if err := e.d.Pool.QueryRow(ctx, `INSERT INTO notification_rule_runs (org_id, alert_group_id,
				escalation_run_id, step_number, user_id, importance, actions, state, started_at, ended_at, run_step_seq)
				SELECT $1::bigint, $2::bigint, $3::bigint, 3, u.id, 'important', '[]', 'done', $4::timestamptz,
				       $4::timestamptz, $5::integer
				FROM users u WHERE u.public_id = $6
				RETURNING id`, e.orgID, group, run, t0.Add(10*time.Minute), seq, e.people["petr"]).Scan(&id); err != nil {
				t.Fatal(err)
			}
			return id
		}
		type pg struct {
			group, run int64
			step       int
			seq, rule  any
			kind       string
			state      string
			reason     any
			team       any
			everyone   any
			at         time.Duration
			people     []string
			// missed are those of people the Page did not reach, with the reason not_delivered; pending those it left
			// pending, as a call that was not made does.
			missed, pending []string
		}
		insert := func(p pg) {
			t.Helper()
			if p.kind == "" {
				p.kind = "mention"
			}
			var id int64
			if err := e.d.Pool.QueryRow(ctx, `INSERT INTO pages (org_id, alert_group_id, escalation_run_id,
				notification_rule_run_id, step_number, kind, team_id, everyone, state, reason, created_at, ended_at,
				run_step_seq, gateway_connection_id) VALUES ($1, $2, $3, $4::bigint, $5, $6, $7::bigint, $8::text,
				$9::text, $10::text, $11::timestamptz, CASE WHEN $9::text = 'pending' THEN NULL ELSE $11::timestamptz END,
				$12::integer, CASE WHEN $6::text = 'call' THEN (SELECT id FROM connections WHERE org_id = $1
				AND public_id = 'CN0000000000G1') END)
				RETURNING id`, e.orgID, p.group,
				p.run, p.rule, p.step, p.kind, p.team, p.everyone, p.state, p.reason, t0.Add(p.at),
				p.seq).Scan(&id); err != nil {
				t.Fatal(err)
			}
			for _, login := range p.people {
				outcome, reason := p.state, p.reason
				switch {
				case slices.Contains(p.missed, login):
					outcome, reason = "not_delivered", "not_delivered"
				case slices.Contains(p.pending, login):
					outcome, reason = "pending", nil
				}
				e.exec(t, `INSERT INTO page_users (org_id, page_id, user_id, outcome, reason)
					SELECT $1::bigint, $2::bigint, id, $3::text, $4::text FROM users WHERE public_id = $5`, e.orgID, id,
					outcome, reason, e.people[login])
			}
		}
		for _, p := range []pg{
			// Delivered, though it did not reach petr: the Page has its outcome, and each person their own.
			{group: g1, run: r1, step: 1, seq: 1, state: "delivered", people: []string{"vic", "petr"},
				missed: []string{"petr"}},
			{group: g1, run: r1, step: 3, rule: rule(g1, r1, 3), state: "not_delivered", reason: "no_account_link",
				at: 15 * time.Minute, people: []string{"petr"}},
			{group: g1, run: r1, step: 3, seq: 3, state: "pending", at: 10 * time.Minute, people: []string{"petr"}},
			{group: g1, run: r1, step: 1, state: "delivered", at: time.Minute, people: []string{"petr"}},
			{group: g1, run: r1, step: 3, rule: rule(g1, r1, nil), state: "delivered", at: 20 * time.Minute,
				people: []string{"petr"}},
			{group: g1, run: r1, step: 3, seq: 3, team: e.env.payments.ID, state: "delivered", at: 10 * time.Minute},
			{group: g1, run: r1, step: 3, seq: 3, everyone: "here", state: "not_delivered", at: 10 * time.Minute},
			{group: g1, run: r1, step: 1, seq: 1, kind: "call", state: "delivered", people: []string{"petr"}},
			// A call not made, as its chain stopped first: the Page ended without a reason, its person left pending.
			{group: g1, run: r1, step: 1, seq: 1, kind: "call", state: "not_delivered", people: []string{"petr"},
				pending: []string{"petr"}},
			{group: g2, run: r2, step: 1, seq: 1, state: "delivered", people: []string{"petr"}},
		} {
			insert(p)
		}
		read := func() map[int64]escalation.ChainRun {
			t.Helper()
			page, err := e.runs.ChainRuns(ctx, e.devops.PublicID, nil, 10)
			if err != nil {
				t.Fatal(err)
			}
			out := map[int64]escalation.ChainRun{}
			for _, r := range page.Runs {
				out[r.Group.Number] = r
			}
			return out
		}
		// What ListRunPages reads of each Page of the first run, as step/run step/since the step: a later Mention takes
		// the run step and the start of its rule run, 0 for none.
		raw, err := dbgen.New(e.d.Pool).ListRunPages(ctx, dbgen.ListRunPagesParams{OrgID: e.orgID, RunIds: []int64{r1}})
		if err != nil {
			t.Fatal(err)
		}
		var cols []string
		for i, row := range raw {
			if i == 0 || row.ID != raw[i-1].ID {
				cols = append(cols, fmt.Sprintf("%d/%d/%s", row.StepNumber, row.RunStepSeq.Int32, row.StepAt.Sub(t0)))
			}
		}
		if got := strings.Join(cols, " "); got !=
			"1/1/0s 1/1/0s 1/1/0s 1/0/1m0s 3/3/10m0s 3/3/10m0s 3/3/10m0s 3/3/10m0s 3/0/10m0s" {
			t.Errorf("the rows of the pages %s", got)
		}
		runs := read()
		// A call through a Notification gateway is a Page of its step too, with its gateway.
		want := "1/made: mention/delivered//petr=not_delivered:not_delivered/vic=delivered " +
			"call/delivered//petr=delivered/gw:gateway call/not_delivered//petr=not_delivered/gw:gateway " +
			"mention/delivered//petr=delivered\n" +
			"2/made:\n" +
			"3/made: mention/pending//petr=pending mention/delivered//team:payments " +
			"mention/not_delivered//everyone:here mention/not_delivered/no_account_link/petr=not_delivered:no_account_link " +
			"mention/delivered//petr=delivered\n"
		if got := runPagesOf(runs[40]); got != want {
			t.Errorf("pages\n%s\nwant\n%s", got, want)
		}
		if got := runPagesOf(runs[41]); got != "1/made: mention/delivered//petr=delivered\n2/made:\n3/made:\n" {
			t.Errorf("pages of the second run\n%s", got)
		}

		// Once the details of the second Alert Group are removed, its steps and Pages are hidden.
		e.exec(t, `UPDATE alert_groups SET status = 'resolved', resolved_at = $2, resolved_by_kind = 'system',
			resolve_reason = 'resolved', unclaimed = false WHERE id = $1`, g2, t0.Add(10*time.Minute))
		e.clock.Set(t0.Add(91 * 24 * time.Hour))
		runs = read()
		if r := runs[41]; len(r.Steps) != 0 {
			t.Errorf("the run of an alert group whose details are removed %+v", r)
		}
		if got := runPagesOf(runs[40]); got != want {
			t.Errorf("pages of the firing alert group\n%s", got)
		}
	})
}

// startPayments publishes a new warning Alert Group of the Route, which starts its chains, and returns the run of
// payments and the Alert Group by id and public_id.
func (e *runsEnv) startPayments(t *testing.T, number int64) (run, group int64, publicID string) {
	t.Helper()
	group, publicID = e.group(t, number, e.route.ID)
	if err := e.groups.MarkPublished(t.Context(), group, e.clock.Now(), true); err != nil {
		t.Fatal(err)
	}
	if err := e.d.Pool.QueryRow(t.Context(), `SELECT id FROM escalation_runs WHERE alert_group_id = $1
		AND chain_id = $2`, group, e.payments.ID).Scan(&run); err != nil {
		t.Fatal(err)
	}
	return run, group, publicID
}

// stepConditions renders the steps of a run as number/outcome, with /severity/working hours when it has a condition.
func stepConditions(r escalation.ChainRun) string {
	parts := make([]string, len(r.Steps))
	for i, st := range r.Steps {
		parts[i] = fmt.Sprintf("%d/%s", st.Number, st.Outcome)
		if c := st.Condition; c != nil {
			parts[i] += fmt.Sprintf("/%s/%t", c.Severity, c.WorkingHoursOnly)
		}
	}
	return strings.Join(parts, " ")
}

// TestIntegrationRunStepCondition is C-32.FR-16, FR-18 and P-73 on PostgreSQL: once a run of payments started, an
// edit of the chain that makes its step 3 — skipped for this warning as for critical only — one for below critical
// only in the Working hours changes neither the condition "How it went" gives the run's steps, read from the run's own
// copy of them, nor that of the Timeline's escalation_step_skipped of step 3; a run that starts after the edit takes
// the new condition.
func TestIntegrationRunStepCondition(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		run, _, publicID := e.startPayments(t, 60)
		fireRun(t, e, e.runs, run)
		e.clock.Set(t0.Add(10 * time.Minute))
		fireRun(t, e, e.runs, run)
		if _, err := e.svc.Update(ctx, by, e.payments.PublicID, ptr(e.payments.Version), escalation.Input{
			Name: "payments", OwningTeamID: ptr(e.env.payments.PublicID), Steps: []escalation.StepInput{
				{Kind: escalation.KindPageOnCall, ScheduleID: ptr(e.main.PublicID), Importance: ptr("normal")},
				{Kind: escalation.KindWait, WaitSeconds: ptr(600)},
				{Kind: escalation.KindPagePeople, UserIDs: &[]string{e.people["petr"]}, Importance: ptr("important"),
					Condition: ptr("below_critical"), WorkingHoursOnly: ptr(true)}}}); err != nil {
			t.Fatal(err)
		}
		page, err := e.runs.ChainRuns(ctx, e.payments.PublicID, nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Runs) != 1 {
			t.Fatalf("runs %+v", page.Runs)
		}
		if got := stepConditions(page.Runs[0]); got != "1/made/any/false 2/made 3/skipped/critical/false" {
			t.Errorf("the steps of the run that started before the edit: %s", got)
		}
		timeline, err := e.groups.Timeline(ctx, publicID, groups.TimelineFilter{
			Kinds: []groups.Kind{groups.KindEscalation}, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		var skipped []string
		for _, en := range timeline.Entries {
			if en.Event == string(groups.EventEscalationStepSkipped) && en.Condition != nil {
				skipped = append(skipped, fmt.Sprintf("%d/%s/%s/%t", *en.Step, *en.Reason, en.Condition.Severity,
					en.Condition.WorkingHoursOnly))
			}
		}
		if !slices.Equal(skipped, []string{"3/severity/critical/false"}) {
			t.Errorf("the skipped step in the timeline %v", skipped)
		}

		// A run that starts after the edit takes the chain's steps as they are now.
		next, _, _ := e.startPayments(t, 61)
		fireRun(t, e, e.runs, next)
		e.clock.Set(t0.Add(20 * time.Minute))
		fireRun(t, e, e.runs, next)
		if page, err = e.runs.ChainRuns(ctx, e.payments.PublicID, nil, 10); err != nil {
			t.Fatal(err)
		}
		if len(page.Runs) != 2 || len(page.Runs[0].Steps) != 3 || page.Runs[0].Steps[2].Condition == nil ||
			*page.Runs[0].Steps[2].Condition != (groups.StepCondition{Severity: "below_critical",
				WorkingHoursOnly: true}) {
			t.Errorf("the run that started after the edit: %+v", page.Runs)
		}
		if got := stepConditions(page.Runs[1]); got != "1/made/any/false 2/made 3/skipped/critical/false" {
			t.Errorf("the run that started before the edit, read again: %s", got)
		}
	})
}

// pageTargets are the Destinations every Page of a test writes in.
type pageTargets []groups.PageTarget

func (p pageTargets) PageTargets(context.Context, groups.DBTX, *groups.Group, groups.PageRequest) (
	[]groups.PageTarget, error) {
	return p, nil
}

// TestIntegrationRunPageDestinationTypes is C-32.FR-8, FR-18 and FR-19 on PostgreSQL: a Page by Mention of payments
// whose Destinations are a Mattermost and a Telegram Destination, with a Thread reply in each as delivery writes them,
// names both their types, each once and in alphabetical order, in "How it went" and in the Timeline's paged and in
// the page_not_delivered of the person without an Account link in either; a Page that wrote no Thread reply, as one
// that ended no_root_message, names none, nor does its page_not_delivered.
func TestIntegrationRunPageDestinationTypes(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		run, group, publicID := e.startPayments(t, 70)
		fireRun(t, e, e.runs, run)
		d := e.pageDestinations(t)
		olga := e.id(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at,
			updated_at) VALUES ($1, 'SR00000000000G', 'olga', 'olga', 'responder', 'local', 'active', $2, $2)
			RETURNING id`, e.orgID, t0)
		// petr has an Account link in the Identity spaces of both Destinations, olga in neither.
		e.makePage(t, run, group, d.both(), d.petr, olga)
		e.clock.Set(t0.Add(time.Minute))
		e.makePage(t, run, group, nil, d.petr)
		mention := e.id(t, `SELECT id FROM pages WHERE escalation_run_id = $1 ORDER BY id LIMIT 1`, run)
		// The Thread replies of the Page as delivery fans its paged out, one per Destination, and a second one in
		// Telegram, to show that each type is named once.
		deliveries := e.deliveries(t, group, d.mm, d.tg)
		for _, dest := range []int64{d.tg, d.mm, d.tg} {
			e.pageReply(t, deliveries[dest], group, dest, mention, d.petr)
		}
		runs, timeline := e.pageTypes(t, publicID)
		if !slices.Equal(runs, []string{"1/pending/:mattermost,telegram", "1/not_delivered/no_root_message:"}) {
			t.Errorf("the pages of how it went %v", runs)
		}
		if !slices.Equal(timeline, []string{"paged/:mattermost,telegram",
			"page_not_delivered/no_account_link:mattermost,telegram", "page_not_delivered/no_root_message:"}) {
			t.Errorf("the timeline %v", timeline)
		}
	})
}

// TestIntegrationRunPageDestinationTypesAfterRetention is #763 with C-32.FR-18 and FR-19 on PostgreSQL: a Page by
// Mention keeps the types of the Destinations of its Thread replies, so once retention.alert_details passed since the
// replies were written and the retention of Thread replies (delivery's PruneReplies) deleted them, while the Alert
// Group stays open, "How it went" and the Timeline still name both types, alike; a Page written before migration
// 0058, whose types are null, reads those of its Thread replies as after #659 — both while it has them, none once
// they are deleted.
func TestIntegrationRunPageDestinationTypesAfterRetention(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		run, group, publicID := e.startPayments(t, 80)
		fireRun(t, e, e.runs, run)
		d := e.pageDestinations(t)
		e.makePage(t, run, group, d.both(), d.petr)
		e.clock.Set(t0.Add(time.Minute))
		e.makePage(t, run, group, d.both(), d.petr)
		kept := e.id(t, `SELECT id FROM pages WHERE escalation_run_id = $1 ORDER BY id LIMIT 1`, run)
		legacy := e.id(t, `SELECT id FROM pages WHERE escalation_run_id = $1 ORDER BY id DESC LIMIT 1`, run)
		if got := e.id(t, `SELECT count(*) FROM pages WHERE id = ANY($1)
			AND destination_types = '{mattermost,telegram}'`, []int64{kept, legacy}); got != 2 {
			t.Fatalf("%d pages keep the types of their destinations, want 2", got)
		}
		// The second Page stands for one written before migration 0058, which keeps no types.
		e.exec(t, `UPDATE pages SET destination_types = NULL WHERE id = $1`, legacy)
		deliveries := e.deliveries(t, group, d.mm, d.tg)
		for _, page := range []int64{kept, legacy} {
			for _, dest := range []int64{d.mm, d.tg} {
				e.pageReply(t, deliveries[dest], group, dest, page, d.petr)
			}
		}
		both := []string{"paged/:mattermost,telegram", "paged/:mattermost,telegram"}
		runs, timeline := e.pageTypes(t, publicID)
		if !slices.Equal(runs, []string{"1/pending/:mattermost,telegram", "1/pending/:mattermost,telegram"}) ||
			!slices.Equal(timeline, both) {
			t.Errorf("before the retention: how it went %v, the timeline %v", runs, timeline)
		}
		days := e.id(t, `SELECT retention_alert_details_days FROM organizations WHERE id = $1`, e.orgID)
		e.clock.Set(t0.Add(time.Duration(days)*24*time.Hour + time.Hour))
		prune := delivery.New(delivery.Config{OrgID: e.orgID, Store: delivery.NewStore(e.d.Pool, e.d.Pool),
			Business: e.clock})
		if n, err := prune.PruneReplies(ctx, e.clock.Now()); err != nil || n != 4 {
			t.Fatalf("the retention deleted %d thread replies, want 4: %v", n, err)
		}
		if got := e.id(t, `SELECT count(*) FROM thread_replies WHERE page_id = ANY($1)`,
			[]int64{kept, legacy}); got != 0 {
			t.Fatalf("%d thread replies of the pages left", got)
		}
		if got := e.id(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND status = 'firing'`, group); got != 1 {
			t.Fatalf("the alert group is no longer firing")
		}
		runs, timeline = e.pageTypes(t, publicID)
		if !slices.Equal(runs, []string{"1/pending/:mattermost,telegram", "1/pending/:"}) {
			t.Errorf("after the retention, the pages of how it went %v", runs)
		}
		if !slices.Equal(timeline, []string{"paged/:mattermost,telegram", "paged/:"}) {
			t.Errorf("after the retention, the timeline %v", timeline)
		}
	})
}

// pageDests are a Mattermost and a Telegram Destination of the Organization with their Connections, and petr.
type pageDests struct {
	mm, tg, petr int64
}

// both are the two Destinations as the targets of a Page, each with petr's Account link and its type.
func (d pageDests) both() pageTargets {
	return pageTargets{{DestinationID: d.mm, Type: "mattermost", Source: groups.PageSourceRoute,
		Linked: []int64{d.petr}}, {DestinationID: d.tg, Type: "telegram", Source: groups.PageSourceRoute,
		Linked: []int64{d.petr}}}
}

// id runs a query that returns one integer.
func (e *runsEnv) id(t *testing.T, sql string, args ...any) int64 {
	t.Helper()
	var out int64
	if err := e.d.Pool.QueryRow(t.Context(), sql, args...).Scan(&out); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return out
}

// pageDestinations creates a Mattermost and a Telegram Destination with their Connections.
func (e *runsEnv) pageDestinations(t *testing.T) pageDests {
	t.Helper()
	mmConn := e.id(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url,
		bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds,
		created_at, updated_at) VALUES ($1, 'CNAAAAAAAAAAM1', 'mattermost', 'mm', 'https://mm.example.org',
		'\x00', 'k1', $2, 1000, 1, $2, $2) RETURNING id`, e.orgID, t0)
	tgConn := e.id(t, `INSERT INTO connections (org_id, public_id, type, name, telegram_bot_api_base_url,
		telegram_update_mode, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
		limiter_per_seconds, created_at, updated_at) VALUES ($1, 'CNAAAAAAAAAAT1', 'telegram', 'tg',
		'https://api.telegram.org', 'long_polling', '\x00', 'k1', $2, 30, 1, $2, $2) RETURNING id`, e.orgID, t0)
	return pageDests{
		mm: e.id(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
			mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			VALUES ($1, 'DSAAAAAAAAAAM1', 'mattermost', 'alerts-mm', $2, 'team', 'alerts', '{}', 1000, 1, 'healthy',
			$3, $3) RETURNING id`, e.orgID, mmConn, t0),
		tg: e.id(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, telegram_channel_id,
			mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			VALUES ($1, 'DSAAAAAAAAAAT1', 'telegram', 'alerts-tg', $2, '@alerts', '{}', 30, 1, 'healthy', $3, $3)
			RETURNING id`, e.orgID, tgConn, t0),
		petr: e.id(t, `SELECT id FROM users WHERE public_id = $1`, e.people["petr"]),
	}
}

// makePage makes one Page by Mention of step 1 of the run of payments on the Alert Group group, of the people, in the
// targets, in a ChainStep of its own transaction.
func (e *runsEnv) makePage(t *testing.T, run, group int64, targets pageTargets, people ...int64) {
	t.Helper()
	ctx := t.Context()
	e.groups.SetPageTargets(targets)
	var after func(context.Context)
	if err := pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
		var err error
		after, err = e.groups.ChainStep(ctx, tx, group, func(context.Context, *groups.Group) (
			groups.ChainProgress, error) {
			return groups.ChainProgress{Pages: []groups.StepPage{{ChainEntry: groups.ChainEntry{Run: run,
				Chain: e.payments.ID, ChainPublicID: e.payments.PublicID, ChainName: "payments", Step: 1},
				Sources: []groups.PageSource{{Kind: groups.PageSourceRoute}}, People: people,
				Importance: "normal", RunStepSeq: 1}}}, nil
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if after != nil {
		after(ctx)
	}
}

// deliveries creates a delivered delivery of the Alert Group group in each Destination, by Destination.
func (e *runsEnv) deliveries(t *testing.T, group int64, dests ...int64) map[int64]int64 {
	t.Helper()
	out := map[int64]int64{}
	for _, d := range dests {
		out[d] = e.id(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at,
			created_at, updated_at) VALUES ($1, $2, $3, 'delivered', $4, $4, $4) RETURNING id`, e.orgID, d, group, t0)
	}
	return out
}

// pageReply writes a Thread reply of the Page page in the Destination dest, mentioning the person, sent at t0, as
// delivery fans its paged out.
func (e *runsEnv) pageReply(t *testing.T, del, group, dest, page, person int64) {
	t.Helper()
	e.exec(t, `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs,
		loudness, mentions, state, next_attempt_at, sent_at, created_at, page_id, paged_user_ids, page_source)
		VALUES ($1, $2, $3, $4, 'paged', '{1}', 'loud', '{paged}', 'sent', $5, $5, $5, $6, $7, 'route')`,
		e.orgID, del, group, dest, t0, page, []int64{person})
}

// pageTypes reads the types of the Destinations of the Pages of payments as "How it went" gives them, as
// step/outcome/reason:types of the latest run, and as the Timeline of the Alert Group publicID gives them, as
// event/reason:types of its paged and page_not_delivered.
func (e *runsEnv) pageTypes(t *testing.T, publicID string) (runs, timeline []string) {
	t.Helper()
	ctx := t.Context()
	page, err := e.runs.ChainRuns(ctx, e.payments.PublicID, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range page.Runs[0].Steps {
		for _, p := range st.Pages {
			runs = append(runs, fmt.Sprintf("%d/%s/%s:%s", st.Number, p.Outcome, p.Reason,
				strings.Join(p.DestinationTypes, ",")))
		}
	}
	entries, err := e.groups.Timeline(ctx, publicID, groups.TimelineFilter{
		Kinds: []groups.Kind{groups.KindEscalation}, Limit: 50, Ascending: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range entries.Entries {
		if en.Event != string(groups.EventPaged) && en.Event != string(groups.EventPageNotDelivered) {
			continue
		}
		var reason string
		if en.Reason != nil {
			reason = *en.Reason
		}
		timeline = append(timeline, fmt.Sprintf("%s/%s:%s", en.Event, reason, strings.Join(en.DestinationTypes, ",")))
	}
	return runs, timeline
}

// TestIntegrationAttachedRuns is C-37.FR-4, FR-8, C-37.AC-2 and C-31.FR-3 on PostgreSQL: a chain whose step 1 Paged two
// people, starting their rule runs, waits for step 3 when its Alert Group is attached to a firing main Alert Group of
// another Route; the run stops as at a start-over — started_over naming its attached, logged once — with the runs of the
// rules, and every timer of them is gone, so a step claimed before the Attach at its deadline makes nothing, and the
// Alert Group stays firing with no ack timeout of its own. The Detach starts the chain over at its first step, once,
// in a second start.
func TestIntegrationAttachedRuns(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO users (org_id, public_id, login, name, role, source, status,
			created_at, updated_at) VALUES ($1, 'SR0000000000JV', 'ivan', 'Ivan', 'responder', 'local', 'active', $2,
			$2)`, e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		logger := logging.New(e.log, logging.LevelInfo)
		rules := notificationrules.New(notificationrules.Config{OrgID: e.orgID,
			Store: notificationrules.NewStore(e.d.Pool), Business: e.clock}).Runs(notificationrules.RunsConfig{
			Business: e.clock, TimersChannel: groups.TimersChannel})
		pages := escalation.NewPages(escalation.PagesConfig{OnCalls: e.schedules, Rules: rules, Targets: everywhere{},
			Business: e.clock})
		chains := escalation.New(escalation.Config{OrgID: e.orgID, Store: escalation.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logger, e.clock), Business: e.clock})
		runs := chains.Runs(escalation.RunsConfig{DB: e.d.Pool, Groups: e.groups, OnCalls: e.schedules, Pages: pages,
			Log: logger})
		e.groups.SetChainRuns(runs)
		e.groups.SetPageTargets(everywhere{})
		two, err := chains.Create(ctx, by, escalation.Input{Name: "two", Steps: []escalation.StepInput{
			{Kind: escalation.KindPagePeople, UserIDs: &[]string{e.people["petr"], "SR0000000000JV"},
				Importance: ptr("important")},
			{Kind: escalation.KindWait, WaitSeconds: ptr(600)},
			{Kind: escalation.KindPageOnCall, ScheduleID: ptr(e.main.PublicID)}}})
		if err != nil {
			t.Fatal(err)
		}
		id, publicID := e.group(t, 1, e.newRoute(t, "payments", false, two.PublicID).ID)
		mainID, mainPublicID := e.group(t, 2, e.newRoute(t, "databases", false).ID)
		for _, g := range []int64{id, mainID} {
			if err := e.groups.MarkPublished(ctx, g, t0, true); err != nil {
				t.Fatal(err)
			}
		}
		var run int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM escalation_runs WHERE alert_group_id = $1`, id).Scan(
			&run); err != nil {
			t.Fatal(err)
		}
		fireRun(t, e, runs, run)
		if n := e.count(t, `SELECT count(*) FROM notification_rule_runs WHERE alert_group_id = $1
			AND state = 'running'`, id); n != 2 {
			t.Fatalf("%d rule runs", n)
		}
		var deadline time.Time
		if err := e.d.Pool.QueryRow(ctx, `SELECT deadline FROM timers WHERE escalation_run_id = $1`, run).Scan(
			&deadline); err != nil {
			t.Fatal(err)
		}
		e.clock.Set(deadline)
		ivan := e.petr(t)
		ivan.Permissions = append(ivan.Permissions, groups.PermissionAttach)
		if _, err := e.groups.Attach(ctx, ivan, publicID, mainPublicID); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs r JOIN timeline_entries te
			ON te.alert_group_id = r.alert_group_id AND te.event_seq = r.stop_event_seq
			WHERE r.id = $1 AND r.state = 'stopped' AND r.stop_command = 'started_over' AND r.ended_at = $2
			  AND te.event = 'attached'`, run, e.clock.Now()); n != 1 {
			t.Errorf("the run when attached: %d", n)
		}
		if n := e.count(t, `SELECT count(*) FROM notification_rule_runs WHERE alert_group_id = $1
			AND state = 'stopped'`, id); n != 2 {
			t.Errorf("%d rule runs stopped", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE escalation_run_id = $1 OR alert_group_id = $2
			OR notification_rule_run_id IN (SELECT id FROM notification_rule_runs WHERE alert_group_id = $2)`, run,
			id); n != 0 {
			t.Errorf("%d timers of the run, its rules and the alert group left", n)
		}
		// The step claimed before the Attach, at its deadline, makes nothing.
		steps := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND kind = 'escalation'`,
			id)
		if err := pgx.BeginFunc(ctx, e.d.Pool, func(tx pgx.Tx) error {
			_, err := runs.FireStep(ctx, tx, run, deadline)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND kind = 'escalation'`,
			id); n != steps {
			t.Errorf("a step made after the attach: %d entries more", n-steps)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND attached_to_id = $2
			AND status = 'firing' AND chain_generation = 1 AND ack_timeout_started_at IS NULL`, id, mainID); n != 1 {
			t.Errorf("the attached alert group: %d", n)
		}
		if got := strings.Count(e.log.String(), `"command":"started_over"`); got != 1 {
			t.Errorf("logged the stop %d times: %s", got, e.log)
		}

		e.clock.Set(deadline.Add(time.Hour))
		// Detach on another connection between the page read and the chain read.
		// The new start must not appear on a page that still shows an attachment.
		req := groups.ListRequest{Filter: groups.Filter{Attached: ptr(true)}, Limit: 2}
		_, err = e.groups.ListWith(ctx, req, func(tx groups.DBTX, views []groups.View) error {
			if len(views) != 1 || views[0].PublicID != publicID || views[0].AttachedTo == nil {
				t.Fatalf("before the detach: %+v", views)
			}
			if _, err := e.groups.Detach(ctx, ivan, publicID); err != nil {
				return err
			}
			snapshot, err := runs.GroupChainsIn(ctx, tx, []string{publicID})
			if err != nil {
				return err
			}
			for _, chain := range snapshot[publicID] {
				if chain.State == escalation.RunRunning {
					t.Errorf("new start on the attached page: %+v", chain)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		chainsOf, err := runs.GroupChains(ctx, []string{publicID})
		if err != nil {
			t.Fatal(err)
		}
		if got := chainsOf[publicID]; len(got) != 1 || got[0].State != escalation.RunRunning || got[0].Step == nil ||
			got[0].Step.Number != 1 || !got[0].StartedAt.Equal(e.clock.Now()) {
			t.Errorf("after the detach %+v", got)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs WHERE alert_group_id = $1 AND generation = 2
			AND state = 'running' AND step_index = 0`, id) + e.count(t, `SELECT count(*) FROM alert_groups
			WHERE id = $1 AND attached_to_id IS NULL AND chain_generation = 2`, id); n != 2 {
			t.Errorf("the start-over at the detach: %d of 2", n)
		}
	})
}

// TestIntegrationKeptBackRuns is C-34.FR-14, FR-15, FR-19, C-34.AC-9 and C-31.FR-3 on PostgreSQL, through the timers of
// a Maintenance window and the batches of its work rows as internal/runtime wires them: a chain whose step 1 Paged two
// people, starting their rule runs, waits for step 3 when a window on its Route starts; the run stops as at a
// start-over — started_over naming the Alert Group's maintenance_started, logged once — with the runs of the rules, and
// every timer of them is gone, so no step and no action comes due while it is kept back; the Alert Group stays firing.
// At the early close of the window the chain starts over at its first step, once, in a second start, logged as a run
// started.
func TestIntegrationKeptBackRuns(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		e := setupRuns(t, s)
		ctx := t.Context()
		if _, err := e.d.Pool.Exec(ctx, `INSERT INTO users (org_id, public_id, login, name, role, source, status,
			created_at, updated_at) VALUES ($1, 'SR0000000000JV', 'ivan', 'Ivan', 'responder', 'local', 'active', $2,
			$2)`, e.orgID, t0); err != nil {
			t.Fatal(err)
		}
		logger := logging.New(e.log, logging.LevelInfo)
		rules := notificationrules.New(notificationrules.Config{OrgID: e.orgID,
			Store: notificationrules.NewStore(e.d.Pool), Business: e.clock}).Runs(notificationrules.RunsConfig{
			Business: e.clock, TimersChannel: groups.TimersChannel})
		pages := escalation.NewPages(escalation.PagesConfig{OnCalls: e.schedules, Rules: rules, Targets: everywhere{},
			Business: e.clock})
		chains := escalation.New(escalation.Config{OrgID: e.orgID, Store: escalation.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logger, e.clock), Business: e.clock})
		runs := chains.Runs(escalation.RunsConfig{DB: e.d.Pool, Groups: e.groups, OnCalls: e.schedules, Pages: pages,
			Log: logger})
		e.groups.SetChainRuns(runs)
		e.groups.SetPageTargets(everywhere{})
		windows := maintenance.New(maintenance.Config{OrgID: e.orgID, Store: maintenance.NewStore(e.d.Pool),
			Audit: audit.NewWriter(logger, e.clock), Business: e.clock})
		e.groups.SetKeepBack(windows)
		two, err := chains.Create(ctx, by, escalation.Input{Name: "two", Steps: []escalation.StepInput{
			{Kind: escalation.KindPagePeople, UserIDs: &[]string{e.people["petr"], "SR0000000000JV"},
				Importance: ptr("important")},
			{Kind: escalation.KindWait, WaitSeconds: ptr(600)},
			{Kind: escalation.KindPageOnCall, ScheduleID: ptr(e.main.PublicID)}}})
		if err != nil {
			t.Fatal(err)
		}
		route := e.newRoute(t, "kept", false, two.PublicID)
		id, publicID := e.group(t, 1, route.ID)
		if err := e.groups.MarkPublished(ctx, id, t0, true); err != nil {
			t.Fatal(err)
		}
		var run int64
		if err := e.d.Pool.QueryRow(ctx, `SELECT id FROM escalation_runs WHERE alert_group_id = $1`, id).Scan(
			&run); err != nil {
			t.Fatal(err)
		}
		fireRun(t, e, runs, run)
		if n := e.count(t, `SELECT count(*) FROM notification_rule_runs WHERE alert_group_id = $1
			AND state = 'running'`, id); n != 2 {
			t.Fatalf("%d rule runs", n)
		}
		walk := func() {
			t.Helper()
			tw := &timers.Worker{Store: timers.NewStore(e.d.Pool), Log: logger,
				Lease: db.Lease{Owner: "timers", Duration: timers.Lease,
					Clocks: clock.Clocks{Business: e.clock, Real: clock.Real{}}},
				Organizations: func(context.Context) ([]int64, error) { return []int64{e.orgID}, nil },
				Handlers: map[string]timers.Handler{maintenance.TimerStart: windows.FireStart,
					maintenance.TimerEnd: windows.FireEnd}}
			if _, err := tw.Round(ctx); err != nil {
				t.Fatal(err)
			}
			uw := &groups.UpdateWorker{Service: e.groups, Log: logger, Windows: maintenance.NewEffects(windows, logger),
				Lease: db.Lease{Owner: "updates", Duration: groups.UpdateLease,
					Clocks: clock.Clocks{Business: e.clock, Real: clock.Real{}}}}
			if _, err := uw.Round(ctx); err != nil {
				t.Fatal(err)
			}
		}
		e.clock.Set(t0.Add(2 * time.Minute))
		petr := maintenance.Requester{Actor: e.petr(t).Actor, Transport: audit.TransportAPI}
		w, err := windows.Create(ctx, petr,
			maintenance.Input{Object: maintenance.ObjectInput{Type: maintenance.ObjectRoute, ID: route.PublicID},
				Start: e.clock.Now(), End: e.clock.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		walk()
		if n := e.count(t, `SELECT count(*) FROM escalation_runs r JOIN timeline_entries te
			ON te.alert_group_id = r.alert_group_id AND te.event_seq = r.stop_event_seq
			WHERE r.id = $1 AND r.state = 'stopped' AND r.stop_command = 'started_over' AND r.ended_at = $2
			  AND te.event = 'maintenance_started'`, run, e.clock.Now()); n != 1 {
			t.Errorf("the run when kept back: %d", n)
		}
		if n := e.count(t, `SELECT count(*) FROM notification_rule_runs WHERE alert_group_id = $1
			AND state = 'stopped'`, id); n != 2 {
			t.Errorf("%d rule runs stopped", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timers WHERE escalation_run_id = $1 OR notification_rule_run_id IN
			(SELECT id FROM notification_rule_runs WHERE alert_group_id = $2)`, run, id); n != 0 {
			t.Errorf("%d timers of the run and its rules left", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND kept_back AND status = 'firing'
			AND chain_generation = 1`, id); n != 1 {
			t.Errorf("the alert group kept back: %d", n)
		}
		if got := strings.Count(e.log.String(), `"command":"started_over"`); got != 1 {
			t.Errorf("logged the stop %d times: %s", got, e.log)
		}

		e.clock.Set(t0.Add(30 * time.Minute))
		if _, err := windows.End(ctx, petr, w.PublicID); err != nil {
			t.Fatal(err)
		}
		walk()
		chainsOf, err := runs.GroupChains(ctx, []string{publicID})
		if err != nil {
			t.Fatal(err)
		}
		if got := chainsOf[publicID]; len(got) != 1 || got[0].State != escalation.RunRunning || got[0].Step == nil ||
			got[0].Step.Number != 1 || !got[0].StartedAt.Equal(e.clock.Now()) {
			t.Errorf("after the window %+v", got)
		}
		if n := e.count(t, `SELECT count(*) FROM escalation_runs WHERE alert_group_id = $1 AND generation = 2
			AND state = 'running' AND step_index = 0`, id) + e.count(t, `SELECT count(*) FROM alert_groups
			WHERE id = $1 AND NOT kept_back AND chain_generation = 2`, id); n != 2 {
			t.Errorf("the start-over at the end: %d of 2", n)
		}
	})
}
