// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	deliverydb "github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/messages"
	systemstatusdb "github.com/muster-io/muster/internal/systemstatus/dbgen"
	"github.com/muster-io/muster/internal/timers"
)

// keepBack wires the Maintenance windows into the dispatcher as the runtime does (groups.SetKeepBack), so that an
// Alert Group created while a window covers its Route is kept back (C-34.FR-6, FR-8).
func (l *live) keepBack() {
	l.groups.SetKeepBack(maintenance.New(maintenance.Config{OrgID: l.orgID, Store: maintenance.NewStore(l.d.Pool),
		Audit: audit.NewWriter(l.logger, l.business), Business: l.business}))
}

// window opens, by SQL, the Maintenance window publicID on the object of the type given, from start to end, opened by
// alice, and returns its id.
func (l *live) window(t *testing.T, publicID, objectType string, object int64, start, end time.Time) int64 {
	t.Helper()
	var id int64
	if err := l.d.Pool.QueryRow(t.Context(), `INSERT INTO maintenance_windows (org_id, public_id, object_type,
		integration_id, route_id, team_id, starts_at, ends_at, created_by_user_id, created_at, updated_at)
		SELECT $1, $2, $3, CASE WHEN $3 = 'integration' THEN $4::bigint END, CASE WHEN $3 = 'route' THEN $4::bigint END,
			CASE WHEN $3 = 'team' THEN $4::bigint END, $5, $6, u.id, $5, $5
		FROM users u WHERE u.org_id = $1 AND u.login = 'alice'
		RETURNING id`, l.orgID, publicID, objectType, object, start, end).Scan(&id); err != nil {
		t.Fatalf("open the window %s: %v", publicID, err)
	}
	return id
}

// TestIntegrationKeptBackHeld is C-34.FR-11, FR-12 and AC-3 on PostgreSQL: an Alert Group created by a Snapshot while
// a Maintenance window covers its Route is kept back, and its delivery is pending and held_by_maintenance, its Desired
// state rendered by the runtime's renderer with the mark "In a Maintenance window until {time}" of the window's end;
// two workers publish nothing; the claims of due deliveries, which read deliveries_due_v3_idx, the next due work, the
// Broken probe and the queue depth leave it out, as only the release lets it go; and the Alert Group counts toward no
// Storm of its Route.
func TestIntegrationKeptBackHeld(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		l.fresh(t, 1000, 1)
		l.keepBack()
		now := l.business.Now()
		end := now.Add(30 * time.Minute)
		l.window(t, "MWAAAAAAAAAAA1", "route", l.routeID, now.Add(-time.Minute), end)
		l.exec(t, `UPDATE routes SET storm_threshold = 1 WHERE id = $1`, l.routeID)
		l.fire(t, "kb0", "BillingDown", "LedgerDown")
		l.fire(t, "kb1", "PaymentsAPIDown")
		gid := l.group(t, "PaymentsAPIDown")
		if n := l.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = $1 AND kept_back`, gid); n != 1 {
			t.Fatalf("the alert group %s is not kept back", gid)
		}
		var (
			state, text string
			held        bool
		)
		if err := l.d.Pool.QueryRow(ctx, `SELECT d.state, d.held_by_maintenance, d.desired_text FROM deliveries d
			JOIN alert_groups g ON g.id = d.alert_group_id WHERE g.public_id = $1`, gid).Scan(&state, &held,
			&text); err != nil {
			t.Fatal(err)
		}
		mark := "In a Maintenance window until " + messages.FullTime(end, "")
		if state != "pending" || !held || !strings.Contains(text, mark) {
			t.Errorf("the delivery: %s, held %v, text %q", state, held, text)
		}
		// Held, it is due at 'infinity', behind every due delivery of its Destination.
		if n := l.count(t, `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.public_id = $1 AND d.next_attempt_at = 'infinity'`, gid); n != 1 {
			t.Errorf("%d deliveries of %s due at infinity, want 1", n, gid)
		}
		// Three Alert Groups within a minute on a Route whose route.storm_threshold is 1, all kept back: no Storm.
		if n := l.count(t, `SELECT count(*) FROM alert_groups WHERE route_id = $1 AND kept_back`, l.routeID); n != 3 {
			t.Errorf("%d alert groups kept back, want 3", n)
		}
		if n := l.count(t, `SELECT count(*) FROM storms WHERE route_id = $1`, l.routeID); n != 0 {
			t.Errorf("%d storms of kept-back alert groups", n)
		}
		// Nor do they count in the calm of a Storm (C-11.FR-6): none of them has a rank (GetStormRankTime).
		if _, err := deliverydb.New(l.d.Pool).GetStormRankTime(ctx, deliverydb.GetStormRankTimeParams{OrgID: l.orgID,
			RouteID: l.routeID, Floor: now.Add(-time.Hour), Rank: 1}); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("a kept-back alert group ranks in the calm of a storm: %v", err)
		}
		for range 3 {
			l.both(t)
			l.business.Advance(time.Minute)
		}
		if calls := l.rec.Calls(); len(calls) != 0 {
			t.Errorf("delivered while kept back: %+v", calls)
		}

		q := deliverydb.New(l.d.Pool)
		for _, urgent := range []bool{false, true} {
			rows, err := q.ClaimDueDeliveries(ctx, deliverydb.ClaimDueDeliveriesParams{OrgID: l.orgID, Owner: "x",
				LeaseUntil: l.real.Now().Add(time.Minute), Due: l.business.Now(), Now: l.real.Now(), Urgent: urgent,
				Lim: 10})
			if err != nil || len(rows) != 0 {
				t.Errorf("claimed a held delivery: %+v, %v", rows, err)
			}
		}
		queues, err := q.CountDeliveryQueues(ctx, deliverydb.CountDeliveryQueuesParams{OrgID: l.orgID,
			Now: l.business.Now()})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range queues {
			if r.Queued != 0 {
				t.Errorf("queue of %s: %d", r.PublicID, r.Queued)
			}
		}
		// The page of the system status counts as muster_delivery_queue does.
		listed, err := systemstatusdb.New(l.d.Pool).ListDeliveryQueues(ctx, systemstatusdb.ListDeliveryQueuesParams{
			OrgID: l.orgID, Now: l.business.Now()})
		if err != nil || len(listed) != 0 {
			t.Errorf("the system status lists queues %+v, %v", listed, err)
		}
		if _, err := q.LeaseOldestWaiting(ctx, deliverydb.LeaseOldestWaitingParams{OrgID: l.orgID,
			DestinationID: l.dests[0], Owner: "x", LeaseUntil: l.real.Now().Add(time.Minute),
			Now: l.real.Now()}); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("the probe leased a held delivery: %v", err)
		}

		// The claim of each rank reads the partial index that leaves the held deliveries out.
		err = pgx.BeginFunc(ctx, l.d.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
				return err
			}
			var plan []string
			rows, err := tx.Query(ctx, `EXPLAIN SELECT x.id FROM deliveries x
				WHERE x.org_id = $1 AND x.state = 'pending' AND NOT x.held_by_maintenance
				  AND x.next_attempt_at <= $2 AND x.urgent = false AND x.configuration_only = false
				ORDER BY x.next_attempt_at LIMIT 10`, l.orgID, l.business.Now())
			if err != nil {
				return err
			}
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					return err
				}
				plan = append(plan, line)
			}
			if !strings.Contains(strings.Join(plan, "\n"), "deliveries_due_v3_idx") {
				t.Errorf("the claim does not read deliveries_due_v3_idx:\n%s", strings.Join(plan, "\n"))
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

// TestIntegrationMaintenanceUntil is the end the mark of C-34.FR-11 names, on PostgreSQL (GetMaintenanceUntil): of
// the windows that keep an Alert Group back, a Route's keeps it back while one of them is active, an Integration's or a
// Team's only while every one of its Integrations or Teams is in a window — so the latest end of each object, the
// earliest of those per object type, and the latest of the types; the zero time when no window keeps it back. The
// preview and the test message of the Alert Group read the same end (messages.Source.MaintenanceUntil) and the
// preview shows the mark with it (C-38.FR-10, FR-17).
func TestIntegrationMaintenanceUntil(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		l.fresh(t, 1000, 1)
		l.fire(t, "mu1", "DiskFull")
		gid := l.group(t, "DiskFull")
		var group int64
		if err := l.d.Pool.QueryRow(ctx, `SELECT id FROM alert_groups WHERE public_id = $1`, gid).Scan(
			&group); err != nil {
			t.Fatal(err)
		}
		q := deliverydb.New(l.d.Pool)
		until := func() time.Time {
			t.Helper()
			u, err := q.GetMaintenanceUntil(ctx, deliverydb.GetMaintenanceUntilParams{OrgID: l.orgID,
				AlertGroupID: group})
			if err != nil {
				t.Fatal(err)
			}
			src, err := l.renderer.TestSample(ctx, gid)
			if err != nil {
				t.Fatal(err)
			}
			if kept := u.Year() > 1; kept == src.MaintenanceUntil.IsZero() ||
				(kept && !src.MaintenanceUntil.Equal(u)) {
				t.Errorf("the end of the preview and the test message %v, delivery's %v", src.MaintenanceUntil, u)
			}
			return u.UTC()
		}
		if u := until(); u.Year() > 1 {
			t.Errorf("no window: %v", u)
		}
		for i, name := range []string{"a", "b"} {
			l.exec(t, `INSERT INTO teams (org_id, public_id, name, slug, created_at, updated_at)
				VALUES ($1, $2, $3, $3, $4, $4)`, l.orgID, "TMAAAAAAAAAAM"+string(rune('1'+i)), name, t0)
		}
		var teamA, teamB int64
		if err := l.d.Pool.QueryRow(ctx, `SELECT (SELECT id FROM teams WHERE slug = 'a'),
			(SELECT id FROM teams WHERE slug = 'b')`).Scan(&teamA, &teamB); err != nil {
			t.Fatal(err)
		}
		base := l.business.Now()
		at := func(m int) time.Time { return base.Add(time.Duration(m) * time.Minute) }
		windows := []struct {
			id, typ string
			object  int64
			end     int
		}{
			{"MWAAAAAAAAAAM1", "route", l.routeID, 60},
			{"MWAAAAAAAAAAM2", "team", teamA, 90},
			{"MWAAAAAAAAAAM3", "team", teamA, 150},
			{"MWAAAAAAAAAAM4", "team", teamB, 105},
			{"MWAAAAAAAAAAM5", "integration", l.intID, 30},
		}
		for _, w := range windows {
			id := l.window(t, w.id, w.typ, w.object, at(-5), at(w.end))
			l.exec(t, `INSERT INTO alert_group_maintenance_windows (org_id, alert_group_id, maintenance_window_id)
				VALUES ($1, $2, $3)`, l.orgID, group, id)
		}
		// The Route keeps it back until 60; the Teams until the earlier of a's latest, 150, and b's, 105; the
		// Integration until 30: the latest of them, 105.
		if u := until(); !u.Equal(at(105).UTC()) {
			t.Errorf("until %v, want %v", u, at(105))
		}
		res, err := l.renderer.Preview(ctx, messages.PreviewRequest{Kind: messages.TemplateRootMessage,
			AlertGroupID: gid})
		if err != nil || res.Message == nil {
			t.Fatalf("preview %+v, %v", res, err)
		}
		mark := messages.MaintenanceNote(messages.Message{Language: res.Message.Language,
			TimeZone: res.Message.TimeZone}, at(105)).Notices[0]
		if !slices.Contains(res.Message.Notices, mark) || !strings.Contains(res.Output, mark) {
			t.Errorf("the preview's mark %q: %q", mark, res.Message.Notices)
		}
		l.exec(t, `DELETE FROM alert_group_maintenance_windows WHERE maintenance_window_id IN
			(SELECT id FROM maintenance_windows WHERE public_id IN ('MWAAAAAAAAAAM2', 'MWAAAAAAAAAAM3',
				'MWAAAAAAAAAAM4'))`)
		if u := until(); !u.Equal(at(60).UTC()) {
			t.Errorf("until %v without the Teams, want %v", u, at(60))
		}
	})
}

// TestIntegrationHeldWorkFoundFirst is C-34.FR-11 at scale on PostgreSQL: a window that holds 3,000 Alert Groups,
// whose deliveries in one Destination are held and due at 'infinity', costs the reads of that Destination nothing —
// the next due work (NextDeliveryWork, NextLeasedWork), the probe's delivery (LeaseOldestWaiting) and the queue depth
// (CountDeliveryQueues) read none of the held rows, in a custom plan and in a generic one alike — and a delivery of
// that Destination that no window holds, due a minute after the held ones were created, is found first and claimed.
func TestIntegrationHeldWorkFoundFirst(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		now, dest := l.business.Now(), l.dests[0]
		l.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
				group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level,
				urgent, firing_alert_count, kept_back, created_at, last_changed_at)
			SELECT $1, 'AG' || lpad(upper(to_hex(n)), 12, '0'), 300000 + n, $2, '{alertname}', '{}',
			       sha256(convert_to('held' || n, 'UTF8')), 'held', '{}', '{}', '{}', 'firing', 'warning', false, 1,
			       n <= 3000, $3, $3
			FROM generate_series(1, 3001) n`, l.orgID, l.routeID, now)
		l.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, held_by_maintenance,
				next_attempt_at, created_at, updated_at)
			SELECT g.org_id, $2, g.id, 'pending', true, 'infinity', $3, $3
			FROM alert_groups g WHERE g.org_id = $1 AND g.title = 'held' AND g.kept_back`, l.orgID, dest, now)
		l.exec(t, `ANALYZE alert_groups, deliveries`)
		conn := l.d.Pool.Config().ConnString()
		reads := func(name, alias string, f func(ctx context.Context, conn *pgx.Conn)) {
			t.Helper()
			for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
				if n := dbtest.RowsRead(t, conn, mode, "deliveries", alias, f); n > 2 {
					t.Errorf("%s, %s: reads %.0f rows of deliveries, want at most 2", name, mode, n)
				}
			}
		}
		var next deliverydb.NextDeliveryWorkRow
		nextWork := func(ctx context.Context, c *pgx.Conn) {
			var err error
			if next, err = deliverydb.New(c).NextDeliveryWork(ctx, deliverydb.NextDeliveryWorkParams{OrgID: l.orgID,
				Now: l.real.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		var leased deliverydb.NextLeasedWorkRow
		leasedWork := func(ctx context.Context, c *pgx.Conn) {
			var err error
			if leased, err = deliverydb.New(c).NextLeasedWork(ctx, deliverydb.NextLeasedWorkParams{OrgID: l.orgID,
				Destinations: []int64{dest}, Now: l.real.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		var oldest deliverydb.LeaseOldestWaitingRow
		var oldestErr error
		probe := func(ctx context.Context, c *pgx.Conn) {
			tx, err := c.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			oldest, oldestErr = deliverydb.New(tx).LeaseOldestWaiting(ctx, deliverydb.LeaseOldestWaitingParams{
				OrgID: l.orgID, DestinationID: dest, Owner: "r1", LeaseUntil: l.real.Now().Add(time.Minute),
				Now: l.real.Now()})
		}
		var queued int64
		queues := func(ctx context.Context, c *pgx.Conn) {
			rows, err := deliverydb.New(c).CountDeliveryQueues(ctx, deliverydb.CountDeliveryQueuesParams{
				OrgID: l.orgID, Now: l.business.Now()})
			if err != nil {
				t.Fatal(err)
			}
			queued = 0
			for _, r := range rows {
				queued += r.Queued
			}
		}

		reads("NextDeliveryWork, held only", "y", nextWork)
		reads("NextLeasedWork, held only", "y", leasedWork)
		reads("LeaseOldestWaiting, held only", "x", probe)
		reads("CountDeliveryQueues, held only", "d", queues)
		if next.FreeAt.Year() > 1 || leased.FreeAt.Year() > 1 || !errors.Is(oldestErr, pgx.ErrNoRows) || queued != 0 {
			t.Errorf("work among the held deliveries: next %v, behind leases %v, probe %+v %v, queued %d", next.FreeAt,
				leased.FreeAt, oldest, oldestErr, queued)
		}

		due := now.Add(time.Minute)
		var free int64
		if err := l.d.Pool.QueryRow(t.Context(), `INSERT INTO deliveries (org_id, destination_id, alert_group_id,
				state, next_attempt_at, created_at, updated_at)
			SELECT g.org_id, $2, g.id, 'pending', $3, $4, $4
			FROM alert_groups g WHERE g.org_id = $1 AND g.title = 'held' AND NOT g.kept_back
			RETURNING id`, l.orgID, dest, due, now).Scan(&free); err != nil {
			t.Fatal(err)
		}
		l.exec(t, `ANALYZE deliveries`)
		reads("NextDeliveryWork", "y", nextWork)
		reads("NextLeasedWork", "y", leasedWork)
		reads("LeaseOldestWaiting", "x", probe)
		reads("CountDeliveryQueues", "d", queues)
		if !next.FreeAt.Equal(due) || !leased.FreeAt.Equal(due) || oldestErr != nil || oldest.ID != free ||
			!oldest.Free || queued != 1 {
			t.Errorf("the delivery no window holds: next %v, behind leases %v, probe %+v %v, queued %d, want %v and %d",
				next.FreeAt, leased.FreeAt, oldest, oldestErr, queued, due, free)
		}
		claimed, err := deliverydb.New(l.d.Pool).ClaimDueDeliveries(t.Context(), deliverydb.ClaimDueDeliveriesParams{
			OrgID: l.orgID, Owner: "r1", LeaseUntil: l.real.Now().Add(time.Minute), Due: due, Now: l.real.Now(),
			Lim: 10})
		if err != nil || len(claimed) != 1 || claimed[0].ID != free {
			t.Errorf("claimed %+v, %v, want %d", claimed, err, free)
		}
	})
}

// TestIntegrationHoldWaitsForRelease is C-34.FR-11 for the hold the worker makes (HoldLeased) against a release on
// PostgreSQL: the hold locks the Alert Group FOR SHARE before the delivery, so it waits for a transaction that holds the
// Alert Group as the dispatcher does — which then updates the delivery, as the release does, without a deadlock — and
// reads kept_back as that transaction committed it: a release leaves the delivery free and due, not held forever; a
// change that keeps it back holds it, due at 'infinity'.
func TestIntegrationHoldWaitsForRelease(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		l.fresh(t, 1000, 1)
		l.fire(t, "holdrace", "HoldRace")
		gid := l.group(t, "HoldRace")
		var group, dlv int64
		if err := l.d.Pool.QueryRow(ctx, `SELECT d.alert_group_id, d.id FROM deliveries d
			JOIN alert_groups g ON g.id = d.alert_group_id WHERE g.public_id = $1`, gid).Scan(&group, &dlv); err != nil {
			t.Fatal(err)
		}
		hold := func(t *testing.T, change string) (held, waited bool) {
			t.Helper()
			l.exec(t, `UPDATE alert_groups SET kept_back = true WHERE id = $1`, group)
			l.exec(t, `UPDATE deliveries SET lease_owner = 'r1', lease_until = $2, held_by_maintenance = false,
				next_attempt_at = $3 WHERE id = $1`, dlv, l.real.Now().Add(time.Minute), l.business.Now())
			tx, err := l.d.Pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
			var pid int32
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
				t.Fatal(err)
			}
			// The dispatcher's order: the Alert Group, FOR NO KEY UPDATE, then its deliveries.
			if _, err := tx.Exec(ctx, `SELECT id FROM alert_groups WHERE id = $1 FOR NO KEY UPDATE`, group); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, change, group); err != nil {
				t.Fatal(err)
			}
			var holdErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				held, holdErr = deliverydb.New(l.d.Pool).HoldLeased(ctx, deliverydb.HoldLeasedParams{OrgID: l.orgID,
					ID: dlv, AlertGroupID: group, Owner: "r1", Now: l.business.Now()})
			}()
			waited = l.blockedOrDone(t, done, pid)
			if _, err := tx.Exec(ctx, `UPDATE deliveries SET updated_at = updated_at WHERE alert_group_id = $1`,
				group); err != nil {
				t.Fatalf("the dispatcher's update of the delivery: %v", err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			<-done
			if holdErr != nil {
				t.Fatalf("the hold: %v", holdErr)
			}
			return held, waited
		}
		held, waited := hold(t, `UPDATE alert_groups SET kept_back = false WHERE id = $1`)
		if !waited || held || l.count(t, `SELECT count(*) FROM deliveries WHERE id = $1 AND NOT held_by_maintenance
			AND lease_owner IS NULL AND next_attempt_at <= $2`, dlv, l.business.Now()) != 1 {
			t.Errorf("a hold against a release: waited %v, held %v", waited, held)
		}
		held, waited = hold(t, `UPDATE alert_groups SET last_changed_at = last_changed_at WHERE id = $1`)
		if !waited || !held || l.count(t, `SELECT count(*) FROM deliveries WHERE id = $1 AND held_by_maintenance
			AND lease_owner IS NULL AND next_attempt_at = 'infinity'`, dlv) != 1 {
			t.Errorf("a hold against a change that keeps it back: waited %v, held %v", waited, held)
		}
		l.noDeadlock(t)
	})
}

// TestIntegrationMarkFollowsTheWindows is C-34.FR-11 on PostgreSQL, through the timers of the windows, the batches of
// their work rows and the delivery worker: the Root message of a published Alert Group that a window of its Route
// keeps back shows "In a Maintenance window until {time}" with the window's end; the end extended, a window of its
// Integration that starts later and ends later still, and that window closed early each edit the Root message once,
// Quietly, to the end the mark names then — the extended end, the later end, the extended end again — and nothing else
// is sent: no Publication and no Thread reply, and the Timeline keeps its one maintenance_started.
func TestIntegrationMarkFollowsTheWindows(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		l.fresh(t, 1000, 1)
		win := maintenance.New(maintenance.Config{OrgID: l.orgID, Store: maintenance.NewStore(l.d.Pool),
			Audit: audit.NewWriter(l.logger, l.business), Business: l.business})
		l.groups.SetKeepBack(win)
		clocks := clock.Clocks{Business: l.business, Real: l.real}
		updates := &groups.UpdateWorker{Service: l.groups, Log: l.logger, Windows: maintenance.NewEffects(win, l.logger),
			Lease: db.Lease{Owner: "u1", Duration: groups.UpdateLease, Clocks: clocks}}
		moments := &timers.Worker{Store: timers.NewStore(l.d.Pool), Log: l.logger,
			Lease:         db.Lease{Owner: "t2", Duration: timers.Lease, Clocks: clocks},
			Organizations: func(context.Context) ([]int64, error) { return []int64{l.orgID}, nil },
			Handlers: map[string]timers.Handler{maintenance.TimerStart: win.FireStart,
				maintenance.TimerEnd: win.FireEnd}}
		by := maintenance.Requester{Actor: l.alice.Actor, Transport: audit.TransportAPI}
		var route, integration string
		if err := l.d.Pool.QueryRow(ctx, `SELECT (SELECT public_id FROM routes WHERE id = $1),
			(SELECT public_id FROM integrations WHERE id = $2)`, l.routeID, l.intID).Scan(&route,
			&integration); err != nil {
			t.Fatal(err)
		}
		g := l.fireMany(t, "Marked", 1)[0]
		l.round(t, l.a)
		if calls := l.rec.Calls(); len(calls) != 1 || calls[0].Method != deliverytest.MethodPublish {
			t.Fatalf("the publication: %+v", calls)
		}
		// step runs what the moments of the windows leave — their timers, the batches of their work rows — and a round
		// of delivery, and checks that it edited the Root message once, Quietly, with the mark of end.
		step := func(t *testing.T, name string, end time.Time) {
			t.Helper()
			before := len(l.rec.Calls())
			if _, err := moments.Round(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := updates.Round(ctx); err != nil {
				t.Fatal(err)
			}
			l.round(t, l.a)
			calls := l.rec.Calls()[before:]
			mark := "In a Maintenance window until " + messages.FullTime(end, "")
			if len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate || calls[0].Loudness != groups.Quiet ||
				!strings.Contains(calls[0].Message.Text(), mark) {
				t.Errorf("%s: calls %s, want one Quiet edit with %q:\n%+v", name, methods(calls), mark, calls)
			}
		}
		routeWindow := maintenance.ObjectInput{Type: maintenance.ObjectRoute, ID: route}
		now := l.business.Now()
		w1, err := win.Create(ctx, by, maintenance.Input{Object: routeWindow, Start: now, End: now.Add(30 * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		step(t, "the start", w1.End)

		l.business.Advance(time.Minute)
		extended := w1.End.Add(time.Hour)
		if _, err := win.Update(ctx, by, w1.PublicID, nil, maintenance.Input{Object: routeWindow, Start: w1.Start,
			End: extended}); err != nil {
			t.Fatal(err)
		}
		step(t, "the end extended", extended)

		l.business.Advance(time.Minute)
		w2, err := win.Create(ctx, by, maintenance.Input{Object: maintenance.ObjectInput{
			Type: maintenance.ObjectIntegration, ID: integration}, Start: l.business.Now(), End: extended.Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		step(t, "a later window of its integration", w2.End)

		l.business.Advance(time.Minute)
		if _, err := win.End(ctx, by, w2.PublicID); err != nil {
			t.Fatal(err)
		}
		step(t, "that window closed early", extended)

		if n := l.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND kept_back`, g.ID); n != 1 {
			t.Errorf("the alert group is no longer kept back")
		}
		if n := l.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1
			AND system_event IN ('maintenance_started', 'maintenance_ended')`, g.ID); n != 1 {
			t.Errorf("%d maintenance entries, want the one maintenance_started", n)
		}
		if n := l.count(t, `SELECT count(*) FROM thread_replies WHERE alert_group_id = $1`, g.ID); n != 0 {
			t.Errorf("%d thread replies", n)
		}
	})
}

// TestIntegrationKeptBackDuringFirstPublication is C-34.FR-11 on PostgreSQL for a window that starts to keep an Alert
// Group back while the worker's first Publication of it is in flight: the dispatcher's rendering of
// maintenance_started holds the delivery, which has no Root message yet, and the Publication's outcome ends the hold
// (RecordDelivered), so the next round edits the Root message, Quietly, with the mark, and nothing stays held.
func TestIntegrationKeptBackDuringFirstPublication(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		l.fresh(t, 1000, 1)
		g := l.fireMany(t, "InFlight", 1)[0]
		end := l.business.Now().Add(30 * time.Minute)
		win := l.window(t, "MWAAAAAAAAAAF1", "route", l.routeID, l.business.Now().Add(-time.Minute), end)
		var keepErr error
		var heldInFlight int64
		l.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK},
			Then: func() {
				keepErr = pgxTx(t, l, func(tx groups.DBTX) error {
					if _, err := tx.Exec(ctx, `UPDATE alert_groups SET kept_back = true WHERE id = $1`, g.ID); err != nil {
						return err
					}
					if _, err := tx.Exec(ctx, `INSERT INTO alert_group_maintenance_windows (org_id, alert_group_id,
						maintenance_window_id) VALUES ($1, $2, $3)`, l.orgID, g.ID, win); err != nil {
						return err
					}
					kept := *g
					kept.KeptBack = true
					return l.svc.Enqueue(ctx, tx, groups.Rendering{Group: &kept, Actor: groups.System,
						Events: []groups.Recorded{{Seq: 2, Event: groups.EventMaintenanceStarted, Loudness: groups.Quiet,
							Window: win}}, KeptBack: true})
				})
				if keepErr == nil {
					keepErr = l.d.Pool.QueryRow(ctx, `SELECT count(*) FROM deliveries WHERE alert_group_id = $1
						AND held_by_maintenance AND next_attempt_at = 'infinity'`, g.ID).Scan(&heldInFlight)
				}
			}})
		l.round(t, l.a)
		l.round(t, l.a)
		if keepErr != nil || heldInFlight != 1 {
			t.Fatalf("the window's rendering in flight: %v, %d held", keepErr, heldInFlight)
		}
		calls := l.rec.Calls()
		mark := "In a Maintenance window until " + messages.FullTime(end, "")
		if len(calls) != 2 || calls[0].Method != deliverytest.MethodPublish ||
			calls[1].Method != deliverytest.MethodUpdate || calls[1].Loudness != groups.Quiet ||
			!strings.Contains(calls[1].Message.Text(), mark) {
			t.Errorf("calls %+v, want the Publication and then a Quiet edit with %q", calls, mark)
		}
		if n := l.count(t, `SELECT count(*) FROM deliveries WHERE alert_group_id = $1 AND state = 'delivered'
			AND NOT held_by_maintenance AND published_at IS NOT NULL`, g.ID); n != 1 {
			t.Errorf("the delivery after the edit is not delivered and free: %d\n%s", n, l.log)
		}
	})
}

// liveWindows are the Maintenance windows of a live test as the runtime wires them: the service, which decides which
// Alert Groups they keep back (groups.SetKeepBack), the timers of their starts and ends, and the batches of their work
// rows through its effects (C-34.FR-16).
type liveWindows struct {
	l   *live
	svc *maintenance.Service
	fx  groups.WindowEffects
	by  maintenance.Requester
}

func (l *live) withWindows() *liveWindows {
	svc := maintenance.New(maintenance.Config{OrgID: l.orgID, Store: maintenance.NewStore(l.d.Pool),
		Audit: audit.NewWriter(l.logger, l.business), Business: l.business})
	l.groups.SetKeepBack(svc)
	// As the runtime wires them: the first Publication marks the Alert Group published (C-17.FR-1).
	l.a.Published, l.b.Published = l.groups.MarkPublished, l.groups.MarkPublished
	return &liveWindows{l: l, svc: svc, fx: maintenance.NewEffects(svc, l.logger),
		by: maintenance.Requester{Actor: l.alice.Actor, Transport: audit.TransportAPI}}
}

// open opens a window on the Route db from now until end, letting Urgent Alert Groups through when urgent, and runs
// its start: its timer and the batches of its keep_back row.
func (w *liveWindows) open(t *testing.T, end time.Time, urgent bool) maintenance.Window {
	t.Helper()
	var route string
	if err := w.l.d.Pool.QueryRow(t.Context(), `SELECT public_id FROM routes WHERE id = $1`, w.l.routeID).Scan(
		&route); err != nil {
		t.Fatal(err)
	}
	win, err := w.svc.Create(t.Context(), w.by, maintenance.Input{Object: maintenance.ObjectInput{
		Type: maintenance.ObjectRoute, ID: route}, Start: w.l.business.Now(), End: end, UrgentPasses: &urgent})
	if err != nil {
		t.Fatal(err)
	}
	w.moments(t)
	return win
}

// moments fires the due timers of the windows and walks the work rows of their moments, as the timer and update
// workers of any replica do.
func (w *liveWindows) moments(t *testing.T) {
	t.Helper()
	l := w.l
	tw := &timers.Worker{Store: timers.NewStore(l.d.Pool), Lease: db.Lease{Owner: "t1", Duration: timers.Lease,
		Clocks: clock.Clocks{Business: l.business, Real: l.real}},
		Organizations: func(context.Context) ([]int64, error) { return []int64{l.orgID}, nil }, Log: l.logger,
		Handlers: map[string]timers.Handler{maintenance.TimerStart: w.svc.FireStart,
			maintenance.TimerEnd: w.svc.FireEnd}}
	if _, err := tw.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	uw := &groups.UpdateWorker{Service: l.groups, Log: l.logger, Windows: w.fx, Lease: db.Lease{Owner: "u1",
		Duration: groups.UpdateLease, Clocks: clock.Clocks{Business: l.business, Real: l.real}}}
	for range 5 {
		if _, err := uw.Round(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if n := l.count(t, `SELECT count(*) FROM open_group_updates WHERE maintenance_window_id IS NOT NULL`); n != 0 ||
		strings.Contains(l.log.String(), `"event":"open_group_update_failed"`) {
		t.Fatalf("%d work rows of windows left\n%s", n, l.log)
	}
}

// releasedRow is the delivery of the Alert Group public in the Destination dest as the release leaves it: its state,
// withheld_reason, whether a window holds it, publication_loud, held_by_storm_id and published_after_maintenance_at,
// '-infinity' shown as such.
func (l *live) releasedRow(t *testing.T, public string, dest int64) string {
	t.Helper()
	var out string
	if err := l.d.Pool.QueryRow(t.Context(), `SELECT concat_ws(' ', d.state, coalesce(d.withheld_reason, '-'),
			d.held_by_maintenance, coalesce(d.publication_loud::text, '-'), d.held_by_storm_id IS NOT NULL,
			coalesce(to_char(d.published_after_maintenance_at AT TIME ZONE 'UTC', 'HH24:MI'),
				d.published_after_maintenance_at::text, '-'), d.next_attempt_at = 'infinity')
		FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
		WHERE g.public_id = $1 AND d.destination_id = $2`, public, dest).Scan(&out); err != nil {
		t.Fatalf("the delivery of %s in %d: %v", public, dest, err)
	}
	return out
}

// TestIntegrationMaintenanceRelease is C-34.FR-13, FR-17, FR-18, FR-19, AC-4, AC-5 and AC-9, C-11.FR-6 on PostgreSQL,
// through the windows' timers and the batches of their work rows: on a Route whose route.storm_threshold is 2, an
// Alert Group published before a window and four created during it, one of which resolves meanwhile. At the end of
// the window, released by the batch of its release row, the resolved one is withheld with resolved_in_maintenance and
// never published; the three still firing are each published on its own through the limiter, Loud with
// new_alert_group and the mark "Published after a Maintenance window that ended at {time}", which stays on their later
// edits, and no Storm starts nor any Storm summary is posted; their first Publication marks them published; the one
// published before has its Root message edited without the mark of the window and gets exactly one Loud Thread reply
// "The Maintenance window ended: still firing, 1 alert". A withheld delivery published after all, by a Reopen, loses
// its reason (SetDesired), and one published afresh in a Destination that joins again its mark (RejoinDelivery).
func TestIntegrationMaintenanceRelease(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		l.fresh(t, 1000, 1)
		w := l.withWindows()
		l.exec(t, `UPDATE routes SET storm_threshold = 2 WHERE id = $1`, l.routeID)
		l.fire(t, "before", "RelBefore/a")
		before := l.group(t, "RelBefore")
		l.both(t)
		end := l.business.Now().Add(30 * time.Minute)
		win := w.open(t, end, false)
		l.both(t)
		if calls := l.rec.Calls(); len(calls) != 2 || calls[1].Method != deliverytest.MethodUpdate ||
			!strings.Contains(calls[1].Message.Text(), "In a Maintenance window until") {
			t.Fatalf("the start of the window %+v", calls)
		}
		l.rec.Reset()
		l.fire(t, "during", "RelGone/a", "RelOne/a", "RelTwo/a", "RelThree/a")
		gone := l.group(t, "RelGone")
		l.resolve(t, gone)
		firing := []string{l.group(t, "RelOne"), l.group(t, "RelTwo"), l.group(t, "RelThree")}
		for range 2 {
			l.both(t)
		}
		if calls := l.rec.Calls(); len(calls) != 0 || l.count(t, `SELECT count(*) FROM storms`) != 0 {
			t.Fatalf("delivered while kept back: %+v", calls)
		}

		l.business.Set(end.Add(time.Minute))
		w.moments(t)
		if got := l.releasedRow(t, gone, l.dests[0]); got != "withheld resolved_in_maintenance f true f - f" {
			t.Errorf("the alert group resolved meanwhile: %s", got)
		}
		states, err := l.svc.States(ctx, gone)
		if err != nil || len(states) != 1 || states[0].State != "withheld" || states[0].WithheldReason == nil ||
			*states[0].WithheldReason != delivery.WithheldResolved {
			t.Errorf("listAlertGroupDeliveries of %s: %+v, %v", gone, states, err)
		}
		mark := end.UTC().Format("15:04")
		// No Snapshot made the release by the window's end: the held deliveries lose the receipt of the Snapshots that
		// created their Alert Groups, so the latency of delivery does not count the window (NFR-2).
		if n := l.count(t, `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.public_id = ANY($1) AND d.desired_received_at IS NULL`, firing); n != 3 {
			t.Errorf("%d of the released deliveries without the receipt of a Snapshot, want 3", n)
		}
		for _, g := range firing {
			if got := l.releasedRow(t, g, l.dests[0]); got != "pending - f true f "+mark+" f" {
				t.Errorf("the release of %s: %s", g, got)
			}
			if got := l.entryOf(t, g, "maintenance_ended"); got != "loud/new_alert_group" {
				t.Errorf("maintenance_ended of %s: %s", g, got)
			}
		}
		if got := l.replyOf(t, before, "maintenance_ended"); got != "loud/new_alert_group" {
			t.Errorf("the reply of the end of %s: %s", before, got)
		}
		for range 3 {
			l.both(t)
		}
		calls := l.rec.Calls()
		text := "Published after a Maintenance window that ended at " + mark
		pubs := only(calls, deliverytest.MethodPublish)
		if len(pubs) != 3 {
			t.Fatalf("publications %+v", pubs)
		}
		for _, c := range pubs {
			if c.Loudness != groups.Loud || !slices.Equal(c.Mentions, []groups.Mention{groups.MentionNewAlertGroup}) ||
				!strings.Contains(c.Message.Text(), text) || strings.Contains(c.Message.Text(), "until") {
				t.Errorf("the publication at the release %+v\n%s", c, c.Message.Text())
			}
		}
		updates, replies := only(calls, deliverytest.MethodUpdate), only(calls, deliverytest.MethodReply)
		if len(updates) != 1 || strings.Contains(updates[0].Message.Text(), "Maintenance window") ||
			updates[0].Loudness != groups.Quiet {
			t.Errorf("the update of %s %+v", before, updates)
		}
		if len(replies) != 1 || replies[0].Loudness != groups.Loud ||
			!strings.Contains(replies[0].Message.Text(), "The Maintenance window ended: still firing, 1 alert") {
			t.Errorf("the reply of the end %+v", replies)
		}
		if n := l.count(t, `SELECT count(*) FROM storms`) + l.count(t, `SELECT count(*) FROM deliveries
			WHERE storm_id IS NOT NULL`); n != 0 {
			t.Errorf("the release started a storm: %d", n)
		}
		if n := l.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = ANY($1)
			AND first_published_at IS NOT NULL AND NOT kept_back`, firing); n != 3 {
			t.Errorf("%d of the released alert groups marked published", n)
		}
		if n := l.count(t, `SELECT count(*) FROM deliveries WHERE held_by_maintenance
			OR (state = 'pending' AND next_attempt_at = 'infinity')`); n != 0 {
			t.Errorf("%d deliveries still held or due at infinity", n)
		}
		if n := l.count(t, `SELECT count(*) FROM maintenance_windows WHERE public_id = $1 AND released_at IS NOT NULL`,
			win.PublicID); n != 1 {
			t.Errorf("the window was not released")
		}

		// The mark stays on a later edit of a Root message first published at the release.
		l.rec.Reset()
		l.ack(t, firing[0])
		l.both(t)
		if ups := only(l.rec.Calls(), deliverytest.MethodUpdate); len(ups) != 1 ||
			!strings.Contains(ups[0].Message.Text(), text) || !strings.Contains(ups[0].Message.Text(), "Acknowledged") {
			t.Errorf("the edit after the release %+v", ups)
		}

		// A withheld delivery that its Alert Group publishes after all loses its reason (SetDesired).
		var id int64
		if err := l.d.Pool.QueryRow(ctx, `SELECT d.id FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.public_id = $1`, gone).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := deliverydb.New(l.d.Pool).SetDesired(ctx, deliverydb.SetDesiredParams{OrgID: l.orgID, ID: id,
			DesiredText: "x", DesiredPayload: []byte(`{}`), DesiredHash: []byte{1}, Open: true, Firing: true,
			Now: l.business.Now()}); err != nil {
			t.Fatal(err)
		}
		if got := l.releasedRow(t, gone, l.dests[0]); !strings.HasPrefix(got, "pending - ") {
			t.Errorf("published after all: %s", got)
		}
		// So does one that its Destination joins again (RejoinDelivery), and one whose Publication raced its
		// withholding (RecordDelivered); one that stays withheld keeps it.
		withhold := func() {
			l.exec(t, `UPDATE deliveries SET state = 'withheld', withheld_reason = 'resolved_in_maintenance',
				lease_owner = 'r1', lease_until = $2 WHERE id = $1`, id, l.real.Now().Add(time.Minute))
		}
		withhold()
		gid := l.groupID(t, gone)
		if _, err := deliverydb.New(l.d.Pool).RejoinDelivery(ctx, deliverydb.RejoinDeliveryParams{OrgID: l.orgID,
			AlertGroupID: gid, DestinationID: l.dests[0], Now: l.business.Now()}); err != nil {
			t.Fatal(err)
		}
		if got := l.releasedRow(t, gone, l.dests[0]); !strings.HasPrefix(got, "pending - ") {
			t.Errorf("joined again: %s", got)
		}
		// A Root message first published at a release, retired and joined again, is published afresh without the
		// mark, which belonged to the Root message it retired.
		l.exec(t, `UPDATE deliveries SET state = 'retired', published_after_maintenance_at = '-infinity',
			lease_owner = NULL, lease_until = NULL WHERE id = $1`, id)
		if _, err := deliverydb.New(l.d.Pool).RejoinDelivery(ctx, deliverydb.RejoinDeliveryParams{OrgID: l.orgID,
			AlertGroupID: gid, DestinationID: l.dests[0], Now: l.business.Now()}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Fields(l.releasedRow(t, gone, l.dests[0])); got[0] != "pending" || got[5] != "-" {
			t.Errorf("joined again after its release: %v", got)
		}
		for _, published := range []bool{false, true} {
			withhold()
			if _, err := deliverydb.New(l.d.Pool).RecordDelivered(ctx, deliverydb.RecordDeliveredParams{
				OrgID: l.orgID, ID: id, Owner: "r1", Version: 1, Hash: []byte{1}, Published: published,
				Now: l.business.Now()}); err != nil {
				t.Fatal(err)
			}
			got := strings.Fields(l.releasedRow(t, gone, l.dests[0]))
			if kept := got[0] == "withheld" && got[1] == delivery.WithheldResolved; kept == published ||
				(published && got[1] != "-") {
				t.Errorf("a call recorded on a withheld delivery, published %v: %v", published, got)
			}
		}
	})
}

// TestIntegrationMaintenanceReleaseStorm is C-34.FR-18 and C-11.FR-6 on PostgreSQL for a Storm of the Route still
// active at the release: the first Publication of an Alert Group that is not Urgent is held by that Storm, in every
// Destination, with the Storm summary there, and the release counts it in no Storm; an Urgent one is published at once,
// Loudly. Closing the window early releases them with the end of its close.
func TestIntegrationMaintenanceReleaseStorm(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		w := l.withWindows()
		win := w.open(t, l.business.Now().Add(time.Hour), false)
		l.fireAlerts(t, "calm", alert{name: "StQuiet/a", team: "db", severity: "warning"})
		l.fireAlerts(t, "loud", alert{name: "StUrgent/a", team: "db", severity: "critical"})
		calm, urgent := l.group(t, "StQuiet"), l.group(t, "StUrgent")
		var storm int64
		if err := l.d.Pool.QueryRow(t.Context(), `INSERT INTO storms (org_id, route_id, started_at, alert_group_count,
			urgent_count) VALUES ($1, $2, $3, 5, 0) RETURNING id`, l.orgID, l.routeID,
			l.business.Now()).Scan(&storm); err != nil {
			t.Fatal(err)
		}
		l.business.Advance(10 * time.Minute)
		closed, err := w.svc.End(t.Context(), w.by, win.PublicID)
		if err != nil {
			t.Fatal(err)
		}
		w.moments(t)
		mark := closed.End.UTC().Format("15:04")
		if got := l.releasedRow(t, calm, l.dests[0]); got != "pending - f true t "+mark+" f" {
			t.Errorf("the alert group that is not urgent: %s", got)
		}
		if got := l.releasedRow(t, urgent, l.dests[0]); got != "pending - f true f "+mark+" f" {
			t.Errorf("the urgent alert group: %s", got)
		}
		if n := l.count(t, `SELECT count(*) FROM deliveries WHERE storm_id = $1 AND destination_id = $2`, storm,
			l.dests[0]); n != 1 {
			t.Errorf("%d storm summaries in the destination", n)
		}
		if n := l.count(t, `SELECT alert_group_count FROM storms WHERE id = $1`, storm); n != 5 {
			t.Errorf("the release counted in the storm: %d", n)
		}
		l.rec.Reset()
		for range 2 {
			l.both(t)
		}
		pubs := only(l.rec.Calls(), deliverytest.MethodPublish)
		var urgentPub bool
		for _, c := range pubs {
			if strings.Contains(c.Message.Text(), "StQuiet") {
				t.Errorf("the storm did not hold %s: %+v", calm, c)
			}
			if strings.Contains(c.Message.Text(), "StUrgent") {
				urgentPub = c.Loudness == groups.Loud &&
					strings.Contains(c.Message.Text(), "Published after a Maintenance window that ended at "+mark)
			}
		}
		if !urgentPub {
			t.Errorf("the urgent alert group was not published at once, Loudly, with the mark: %+v", pubs)
		}
	})
}

// TestIntegrationMaintenanceReleaseJoined is C-34.FR-18, FR-19, AC-12, AC-13 and C-26.FR-5 on PostgreSQL: a window
// that lets Urgent Alert Groups through keeps back an Alert Group published before it and one never published, each of
// warning in the Route's first Destination; a rise to critical, which reaches the second Destination of critical only,
// releases them with the cause urgent, at once. The one published before records a Loud destination_joined in the
// second Destination and is published there by it, and gets the Thread reply "No longer kept back by a Maintenance
// window: still firing, {N} alerts" in the first; the one never published is published in both as its first
// Publication, without a destination_joined, with the mark "Published after a Maintenance window", which names no
// time.
func TestIntegrationMaintenanceReleaseJoined(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		w := l.withWindows()
		l.attach(t, l.dests[0], l.dests[1])
		l.exec(t, `UPDATE route_destinations SET severity_condition = 'critical' WHERE route_id = $1
			AND destination_id = $2`, l.routeID, l.dests[1])
		l.fireAlerts(t, "pub", alert{name: "JnPub/a", team: "db", severity: "warning"})
		pub := l.group(t, "JnPub")
		l.both(t)
		w.open(t, l.business.Now().Add(time.Hour), true)
		l.fireAlerts(t, "new", alert{name: "JnNew/a", team: "db", severity: "warning"})
		never := l.group(t, "JnNew")
		l.both(t)
		l.rec.Reset()
		l.business.Advance(time.Minute)
		l.fireAlerts(t, "pub", alert{name: "JnPub/a", team: "db", severity: "warning"},
			alert{name: "JnPub/b", team: "db", severity: "critical"})
		l.fireAlerts(t, "new", alert{name: "JnNew/a", team: "db", severity: "warning"},
			alert{name: "JnNew/b", team: "db", severity: "critical"})
		// The Snapshot of the rise made the release: the deliveries of the first Publication carry its receipt, not
		// that of the Snapshot that created the Alert Group a minute before (NFR-2).
		if n := l.count(t, `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.public_id = $1 AND d.desired_received_at = (SELECT max(received_at) FROM stored_snapshots)`,
			never); n != 2 {
			t.Errorf("%d deliveries of %s with the receipt of the rise, want 2", n, never)
		}
		for _, g := range []string{pub, never} {
			if got := l.entryOf(t, g, "maintenance_ended"); got != "loud/new_alert_group" {
				t.Errorf("maintenance_ended of %s: %s", g, got)
			}
		}
		if n := l.count(t, `SELECT count(*) FROM timeline_entries x JOIN alert_groups g ON g.id = x.alert_group_id
			WHERE g.public_id = $1 AND x.event = 'maintenance_ended' AND x.cause = 'urgent'`, pub); n != 1 {
			t.Errorf("the cause of the release of %s", pub)
		}
		if got := l.joinedIn(t, pub, l.dests[1]); got != 1 {
			t.Errorf("%d destination_joined of %s in the critical destination", got, pub)
		}
		if got := l.entryOf(t, pub, "destination_joined"); got != "loud/new_alert_group" {
			t.Errorf("destination_joined of %s: %s", pub, got)
		}
		if n := l.count(t, `SELECT count(*) FROM timeline_entries x JOIN alert_groups g ON g.id = x.alert_group_id
			WHERE g.public_id = $1 AND x.event = 'destination_joined'`, never); n != 0 {
			t.Errorf("%d destination_joined of %s, never published", n, never)
		}
		for _, dest := range l.dests {
			if got := l.releasedRow(t, never, dest); got != "pending - f true f -infinity f" {
				t.Errorf("the first publication of %s in %d: %s", never, dest, got)
			}
		}
		for range 3 {
			l.both(t)
		}
		calls := l.rec.Calls()
		var freshPubs, joinedPubs int
		for _, c := range only(calls, deliverytest.MethodPublish) {
			switch {
			case strings.Contains(c.Message.Text(), "JnNew"):
				if c.Loudness != groups.Loud || !strings.Contains(c.Message.Text(), "Published after a Maintenance window") ||
					strings.Contains(c.Message.Text(), "ended at") {
					t.Errorf("the publication of %s %+v\n%s", never, c, c.Message.Text())
				}
				freshPubs++
			case strings.Contains(c.Message.Text(), "JnPub") && c.Destination.ID == l.dests[1]:
				if c.Loudness != groups.Loud || strings.Contains(c.Message.Text(), "Maintenance window") {
					t.Errorf("destination_joined of %s %+v", pub, c)
				}
				joinedPubs++
			default:
				t.Errorf("an unexpected publication %+v", c)
			}
		}
		if freshPubs != 2 || joinedPubs != 1 {
			t.Errorf("%d publications of %s and %d of %s joined, want 2 and 1", freshPubs, never, joinedPubs, pub)
		}
		replies := only(calls, deliverytest.MethodReply)
		if len(replies) != 1 || replies[0].Destination.ID != l.dests[0] || replies[0].Loudness != groups.Loud ||
			!strings.Contains(replies[0].Message.Text(),
				"No longer kept back by a Maintenance window: still firing, 2 alerts") {
			t.Errorf("the reply of the release %+v", replies)
		}
	})
}

// TestIntegrationMaintenanceReleaseConfiguration is C-26.FR-5, FR-6 and C-34.FR-19 on PostgreSQL: a Destination added
// to the Route while a window keeps back an Alert Group published before it gets a Quiet Publication there held by the
// window, which publishes nothing; at the end of the window the dispatcher records no destination_joined there, as it
// has a delivery (ListReachEntries), and the release publishes it Quietly, without the mark of a first Publication or
// the Thread reply of the end, which goes only to the Destination where it had a Root message.
func TestIntegrationMaintenanceReleaseConfiguration(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		w := l.withWindows()
		l.fire(t, "cfg", "CfgPub/a")
		pub := l.group(t, "CfgPub")
		l.both(t)
		end := l.business.Now().Add(30 * time.Minute)
		w.open(t, end, false)
		l.both(t)
		l.rec.Reset()
		if _, err := l.setDestinations(t, routePublicIDOf(t, l), "DSAAAAAAAAAAA1", "DSAAAAAAAAAAA2"); err != nil {
			t.Fatal(err)
		}
		if got := l.releasedRow(t, pub, l.dests[1]); got != "pending - t false f - t" {
			t.Errorf("the destination added while kept back: %s", got)
		}
		l.both(t)
		if calls := l.rec.Calls(); len(calls) != 0 {
			t.Errorf("delivered while kept back %+v", calls)
		}

		l.business.Set(end.Add(time.Minute))
		w.moments(t)
		if n := l.joinedIn(t, pub, l.dests[1]); n != 0 {
			t.Errorf("%d destination_joined in the destination a change of configuration added", n)
		}
		for range 3 {
			l.both(t)
		}
		var added, replies int
		for _, c := range l.rec.Calls() {
			switch {
			case c.Method == deliverytest.MethodPublish && c.Destination.ID == l.dests[1]:
				if c.Loudness != groups.Quiet || len(c.Mentions) != 0 ||
					strings.Contains(c.Message.Text(), "Maintenance window") {
					t.Errorf("the publication at the release %+v\n%s", c, c.Message.Text())
				}
				added++
			case c.Method == deliverytest.MethodReply:
				if c.Destination.ID != l.dests[0] || c.Loudness != groups.Loud ||
					!strings.Contains(c.Message.Text(), "The Maintenance window ended: still firing, 1 alert") {
					t.Errorf("the reply of the end %+v", c)
				}
				replies++
			case c.Method == deliverytest.MethodUpdate && c.Destination.ID == l.dests[0]:
			default:
				t.Errorf("an unexpected call %+v", c)
			}
		}
		if added != 1 || replies != 1 {
			t.Errorf("%d publications in the added destination and %d replies, want 1 and 1", added, replies)
		}
	})
}

// TestIntegrationMaintenanceReleaseInFlight is C-34.FR-18 on PostgreSQL for a first Publication that started before a
// window kept its Alert Group back and whose outcome is still unknown: the release ends its hold and makes it due, but
// neither marks it nor changes the loudness it started with (ReleaseMaintenance), as its Root message may already be
// posted.
func TestIntegrationMaintenanceReleaseInFlight(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		w := l.withWindows()
		l.fire(t, "flight", "Flight/a")
		g := l.group(t, "Flight")
		l.exec(t, `UPDATE deliveries SET publication_started_at = $1`, l.real.Now())
		l.ack(t, g)
		end := l.business.Now().Add(30 * time.Minute)
		w.open(t, end, false)
		if got := l.releasedRow(t, g, l.dests[0]); got != "pending - t true f - t" {
			t.Fatalf("held in flight: %s", got)
		}
		l.business.Set(end.Add(time.Minute))
		w.moments(t)
		if got := l.releasedRow(t, g, l.dests[0]); got != "pending - f true f - f" {
			t.Errorf("released in flight: %s", got)
		}
	})
}

// TestIntegrationStormAfterRelease is C-34.FR-12 and C-11.FR-6 on PostgreSQL: on a Route whose route.storm_threshold is
// 2, three Alert Groups created in the last minute of a window are stored as created kept back, and once its end
// released them they still count toward no Storm (CountRecentGroups): an Alert Group created right after the end counts
// alone, so no Storm starts and every one is published on its own.
func TestIntegrationStormAfterRelease(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		w := l.withWindows()
		l.exec(t, `UPDATE routes SET storm_threshold = 2 WHERE id = $1`, l.routeID)
		end := l.business.Now().Add(10 * time.Minute)
		w.open(t, end, false)
		l.business.Set(end.Add(-30 * time.Second))
		l.fire(t, "late", "LateOne/a", "LateTwo/a", "LateThree/a")
		if n := l.count(t, `SELECT count(*) FROM alert_groups WHERE created_kept_back AND kept_back`); n != 3 {
			t.Fatalf("%d alert groups created kept back, want 3", n)
		}
		l.business.Set(end.Add(time.Second))
		w.moments(t)
		if n := l.count(t, `SELECT count(*) FROM alert_groups WHERE created_kept_back AND NOT kept_back`); n != 3 {
			t.Fatalf("%d alert groups released, want 3", n)
		}
		l.fire(t, "after", "AfterOne/a")
		for range 3 {
			l.both(t)
		}
		if n := l.count(t, `SELECT count(*) FROM storms`); n != 0 {
			t.Errorf("a storm started after the release: %d", n)
		}
		if n := l.count(t, `SELECT count(*) FROM alert_groups WHERE created_kept_back AND public_id = $1`,
			l.group(t, "AfterOne")); n != 0 {
			t.Errorf("the alert group after the end stored as created kept back")
		}
		if pubs := only(l.rec.Calls(), deliverytest.MethodPublish); len(pubs) != 4 {
			t.Errorf("%d publications, want 4: %+v", len(pubs), pubs)
		}
	})
}
