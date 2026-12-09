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
