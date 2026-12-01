// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/db/dbtest"
	deliverydb "github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/maintenance"
	"github.com/muster-io/muster/internal/messages"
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
		// Three Alert Groups within a minute on a Route whose route.storm_threshold is 1, all kept back: no Storm.
		if n := l.count(t, `SELECT count(*) FROM alert_groups WHERE route_id = $1 AND kept_back`, l.routeID); n != 3 {
			t.Errorf("%d alert groups kept back, want 3", n)
		}
		if n := l.count(t, `SELECT count(*) FROM storms WHERE route_id = $1`, l.routeID); n != 0 {
			t.Errorf("%d storms of kept-back alert groups", n)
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
// earliest of those per object type, and the latest of the types; the zero time when no window keeps it back.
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
		l.exec(t, `DELETE FROM alert_group_maintenance_windows WHERE maintenance_window_id IN
			(SELECT id FROM maintenance_windows WHERE public_id IN ('MWAAAAAAAAAAM2', 'MWAAAAAAAAAAM3',
				'MWAAAAAAAAAAM4'))`)
		if u := until(); !u.Equal(at(60).UTC()) {
			t.Errorf("until %v without the Teams, want %v", u, at(60))
		}
	})
}
