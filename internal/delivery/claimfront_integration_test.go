// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery/dbgen"
)

// ranks are the ranks of ClaimDueDeliveries, Urgent and configuration only, in the order BrokenFronts lists them.
var ranks = [][2]bool{{true, false}, {true, true}, {false, false}, {false, true}}

// claimIDs runs ClaimDueDeliveries, or ClaimDueDeliveriesPastBroken when past is set, in a transaction it rolls back
// and returns the ids it claimed, sorted.
func claimIDs(t *testing.T, l *live, past bool, now time.Time, r [2]bool, dests, conns []int64) []int64 {
	t.Helper()
	tx, err := l.d.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	arg := dbgen.ClaimDueDeliveriesParams{Owner: "r1", LeaseUntil: l.real.Now().Add(time.Minute), OrgID: l.orgID,
		Due: now, Now: l.real.Now(), Urgent: r[0], ConfigurationOnly: r[1], SkipDestinations: dests,
		SkipConnections: conns, Lim: 10}
	var ids []int64
	if past {
		rows, err := dbgen.New(tx).ClaimDueDeliveriesPastBroken(t.Context(), dbgen.ClaimDueDeliveriesPastBrokenParams(arg))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
	} else {
		rows, err := dbgen.New(tx).ClaimDueDeliveries(t.Context(), arg)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
	}
	slices.Sort(ids)
	return ids
}

// brokenFronts runs BrokenFronts by due and returns the ranks whose front is Broken, as "ft" for Urgent false and
// configuration only true.
func brokenFronts(ctx context.Context, t *testing.T, q dbgen.DBTX, org int64, due time.Time) []string {
	t.Helper()
	rows, err := dbgen.New(q).BrokenFronts(ctx, dbgen.BrokenFrontsParams{OrgID: org, Due: due})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		if r.Broken.Bool {
			out = append(out, rankName([2]bool{r.Urgent, r.ConfigurationOnly}))
		}
	}
	return out
}

func rankName(r [2]bool) string {
	return map[bool]string{true: "t", false: "f"}[r[0]] + map[bool]string{true: "t", false: "f"}[r[1]]
}

// TestIntegrationClaimsPastABrokenFront is #770 on PostgreSQL: ClaimDueDeliveriesPastBroken, which starts past the run
// of due deliveries of Broken Destinations at the front of the range of a rank, claims the very rows that
// ClaimDueDeliveries, which reads the range from its start, claims: on 30 random sets of rows, with runs of 0 to 80 rows
// of Broken Destinations at the front of each rank, some of their work among the healthy work, ties in the due times
// and the last deliveries, Storms, leases held and run out, a deleted Destination, two Connections and skip lists, for
// each rank; and BrokenFronts finds a Broken front in each rank exactly when the run is 32 rows or longer.
func TestIntegrationClaimsPastABrokenFront(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		now := l.business.Now()
		var conn2, storm int64
		if err := l.d.Pool.QueryRow(ctx, `INSERT INTO connections (org_id, public_id, type, name,
				mattermost_server_url, bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit,
				limiter_per_seconds, created_at, updated_at)
			VALUES ($1, 'CNAAAAAAAAAAF2', 'mattermost', 'front2', 'https://mm2.example.org', '\x00', 'k1', $2, 1000, 1,
				$2, $2) RETURNING id`, l.orgID, now).Scan(&conn2); err != nil {
			t.Fatal(err)
		}
		if err := l.d.Pool.QueryRow(ctx, `INSERT INTO storms (org_id, route_id, started_at) VALUES ($1, $2, $3)
			RETURNING id`, l.orgID, l.routeID, now).Scan(&storm); err != nil {
			t.Fatal(err)
		}
		// Two Broken Destinations, ten healthy ones, one on the second Connection and one deleted.
		var healthy, broken []int64
		var deleted int64
		for i := range 14 {
			conn := l.conn
			if i == 12 {
				conn = conn2
			}
			var id int64
			if err := l.d.Pool.QueryRow(ctx, `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
					mattermost_team_id, mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health,
					created_at, updated_at)
				VALUES ($1, $2, 'mattermost', $3, $4, 'team', $3, '{}', 1000, 1, 'healthy', $5, $5) RETURNING id`,
				l.orgID, fmt.Sprintf("DSAAAAAAAAAF%02d", i), fmt.Sprintf("front-%d", i), conn, now).Scan(&id); err != nil {
				t.Fatal(err)
			}
			switch {
			case i < 2:
				broken = append(broken, id)
			case i == 13:
				deleted = id
				healthy = append(healthy, id)
			default:
				healthy = append(healthy, id)
			}
		}
		rows, err := l.d.Pool.Query(ctx, `INSERT INTO alert_groups (org_id, public_id, number, route_id,
				group_key_labels, group_key_values, group_key_sha256, title, common_labels, common_annotations,
				integration_ids, status, severity_level, urgent, resolved_at, resolved_by_kind, resolve_reason,
				firing_alert_count, resolved_alert_count, created_at, last_changed_at)
			SELECT $1, 'AG' || lpad(upper(to_hex(400000 + n)), 12, '0'), 400000 + n, $2, '{alertname}', '{}',
			       sha256(convert_to('front' || n, 'UTF8')), 'front', '{}', '{}', '{}', 'resolved', 'warning', false,
			       $3, 'system', 'gone', 0, 1, $3, $3
			FROM generate_series(1, 1000) n
			RETURNING id`, l.orgID, l.routeID, now)
		if err != nil {
			t.Fatal(err)
		}
		groups, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			t.Fatal(err)
		}
		rng := rand.New(rand.NewPCG(770, 0)) //nolint:gosec // G404: a fixed seed makes the test deterministic
		insert := func(dest int64, group int64, at time.Duration, r [2]bool, opts map[string]bool) {
			var held, owner, until, published, last any
			if opts["held"] {
				held = storm
			}
			if !opts["unpublished"] {
				published = now.Add(-2 * time.Hour)
			}
			if opts["leased"] {
				owner, until = "r2", l.real.Now().Add([]time.Duration{-time.Minute, time.Minute}[rng.IntN(2)])
			}
			if rng.IntN(3) > 0 {
				last = now.Add(-time.Duration(rng.IntN(4)) * time.Hour)
			}
			l.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at,
					published_at, last_delivered_at, urgent, configuration_only, held_by_storm_id, desired_retire,
					lease_owner, lease_until, created_at, updated_at)
				VALUES ($1, $2, $3, 'pending', $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13)`, l.orgID, dest, group,
				now.Add(at), published, last, r[0], r[1], held, opts["retire"], owner, until, now)
		}
		l.exec(t, `UPDATE destinations SET deleted_at = $2 WHERE id = $1`, deleted, now)
		for _, b := range broken {
			l.exec(t, `UPDATE destinations SET health = 'broken', broken_since = $2, broken_cause = 'fatal',
				broken_reason = 'down', next_probe_at = $3 WHERE id = $1`, b, now, now.Add(time.Hour))
		}
		engaged := 0
		for iteration := range 30 {
			l.exec(t, `DELETE FROM deliveries WHERE org_id = $1`, l.orgID)
			used := 0
			next := func() int64 { used++; return groups[used-1] }
			// The Broken Destinations' run at the front, of each rank, up to 80 rows a day ago and earlier.
			run := []int{0, 20, 40, 80}[iteration%4]
			for i := range 4 * run {
				insert(broken[i%2], next(), -24*time.Hour-time.Duration(rng.IntN(60))*time.Minute, ranks[i%4],
					map[string]bool{"held": rng.IntN(10) == 0})
			}
			for _, dest := range healthy {
				for range rng.IntN(12) {
					at := []time.Duration{-time.Hour, -30 * time.Minute, -10 * time.Minute, -time.Minute, 0,
						5 * time.Minute}[rng.IntN(6)]
					insert(dest, next(), at, ranks[rng.IntN(4)], map[string]bool{"held": rng.IntN(10) == 0,
						"leased": rng.IntN(4) == 0, "retire": rng.IntN(3) == 0, "unpublished": rng.IntN(4) == 0})
				}
			}
			// Some of the Broken Destinations' work comes due among the healthy work too.
			for range rng.IntN(10) {
				insert(broken[rng.IntN(2)], next(), -time.Duration(rng.IntN(60))*time.Minute, ranks[rng.IntN(4)], nil)
			}
			l.exec(t, `ANALYZE deliveries`)
			var want []string
			if run >= 32 {
				engaged++
				want = []string{"tf", "tt", "ff", "ft"}
			}
			if got := brokenFronts(ctx, t, l.d.Pool, l.orgID, now); !slices.Equal(got, want) {
				t.Errorf("rows %d, a run of %d at the front: Broken fronts %v, want %v", iteration, run, got, want)
			}
			for _, skips := range []struct{ dests, conns []int64 }{
				{nil, nil}, {healthy[:3], nil}, {nil, []int64{conn2}}, {[]int64{healthy[0]}, []int64{conn2}},
				{nil, []int64{l.conn}},
			} {
				for _, r := range ranks {
					ids := claimIDs(t, l, false, now, r, skips.dests, skips.conns)
					if got := claimIDs(t, l, true, now, r, skips.dests, skips.conns); !slices.Equal(got, ids) {
						t.Errorf("rows %d, a run of %d at the front, rank %v, skips %v %v: claimed %v past the run, "+
							"ClaimDueDeliveries claims %v", iteration, run, r, skips.dests, skips.conns, got, ids)
					}
				}
			}
		}
		if engaged == 0 {
			t.Fatal("no set of rows had a run of Broken work at the front of every rank")
		}
	})
}

// TestIntegrationClaimReadsPastABrokenFront is #770 on PostgreSQL: with 3,000 due deliveries of a Broken Destination a
// day before the 3,000 of 300 healthy ones, BrokenFronts finds the front Broken and ClaimDueDeliveriesPastBroken reads
// the first rows of the healthy Destinations' ranges and its batch, not the run, under custom and generic plans, where
// ClaimDueDeliveries reads the run; so it does past a run of 40, where the start as an inequality beside the due bound
// read all 3,000 rows and sorted them. With a run of 20, too short to claim past, the front is not Broken and
// ClaimDueDeliveries reads the run and its batch.
func TestIntegrationClaimReadsPastABrokenFront(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		now := l.business.Now()
		for _, stmt := range []string{
			`INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
				mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			SELECT $1, 'DS' || lpad(upper(to_hex(n)), 12, '0'), 'mattermost', 'run' || n,
			       (SELECT id FROM connections WHERE public_id = 'CNAAAAAAAAAAA1'), 'team', 'run' || n, '{}', 1000, 1,
			       'healthy', $2, $2
			FROM generate_series(1, 300) n`,
			`INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
				mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, broken_since, broken_cause,
				broken_reason, next_probe_at, created_at, updated_at)
			VALUES ($1, 'DSAAAAAAAAAABK', 'mattermost', 'run-broken',
			        (SELECT id FROM connections WHERE public_id = 'CNAAAAAAAAAAA1'), 'team', 'run-broken', '{}', 1000, 1,
			        'broken', $2, 'fatal', 'down', $2::timestamptz + interval '1 hour', $2, $2)`,
			`INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
				group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level,
				urgent, resolved_at, resolved_by_kind, resolve_reason, firing_alert_count, resolved_alert_count,
				created_at, last_changed_at)
			SELECT $1, 'AG' || lpad(upper(to_hex(n)), 12, '0'), 500000 + n,
			       (SELECT id FROM routes WHERE org_id = $1 AND is_default), '{alertname}', '{}',
			       sha256(convert_to('run' || n, 'UTF8')), 'run', '{}', '{}', '{}', 'resolved', 'warning', false, $2,
			       'system', 'gone', 0, 1, $2, $2
			FROM generate_series(1, 3000) n`,
			`INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at, published_at,
				created_at, updated_at)
			SELECT g.org_id, ds.id, g.id, 'pending', $2::timestamptz - make_interval(secs => g.number % 3600), $2, $2,
			       $2
			FROM alert_groups g JOIN destinations ds ON ds.org_id = g.org_id AND ds.name = 'run' || (g.number % 300 + 1)
			WHERE g.org_id = $1 AND g.title = 'run'`,
			`INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at, published_at,
				created_at, updated_at)
			SELECT g.org_id, ds.id, g.id, 'pending', $2::timestamptz - interval '1 day' - make_interval(secs => g.number),
			       $2, $2, $2
			FROM alert_groups g JOIN destinations ds ON ds.org_id = g.org_id AND ds.name = 'run-broken'
			WHERE g.org_id = $1 AND g.title = 'run'`,
		} {
			l.exec(t, stmt, l.orgID, now)
		}
		l.exec(t, `ANALYZE destinations, alert_groups, deliveries`)
		// read checks the fronts, then the rows of deliveries that a claim of rank ff reads: at most most, at least
		// least.
		read := func(name string, front, past bool, least, most float64) {
			t.Helper()
			if got := brokenFronts(t.Context(), t, l.d.Pool, l.orgID, now); slices.Contains(got, "ff") != front {
				t.Errorf("%s: Broken fronts %v, want ff among them %v", name, got, front)
			}
			for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
				claimed := 0
				n := dbtest.RowsRead(t, l.d.Pool.Config().ConnString(), mode, "deliveries", "",
					func(ctx context.Context, conn *pgx.Conn) {
						tx, err := conn.Begin(ctx)
						if err != nil {
							t.Fatal(err)
						}
						defer func() { _ = tx.Rollback(ctx) }()
						arg := dbgen.ClaimDueDeliveriesParams{Owner: "r1", LeaseUntil: now.Add(time.Minute),
							OrgID: l.orgID, Due: now, Now: l.real.Now(), Lim: 10}
						if past {
							rows, err := dbgen.New(tx).ClaimDueDeliveriesPastBroken(ctx,
								dbgen.ClaimDueDeliveriesPastBrokenParams(arg))
							claimed = len(rows)
							if err != nil {
								t.Fatal(err)
							}
							return
						}
						rows, err := dbgen.New(tx).ClaimDueDeliveries(ctx, arg)
						claimed = len(rows)
						if err != nil {
							t.Fatal(err)
						}
					})
				if claimed != 10 {
					t.Errorf("%s, %s: claimed %d rows, want 10", name, mode, claimed)
				}
				if n > most || n < least {
					t.Errorf("%s, %s: the claim reads %.0f rows of deliveries, want %.0f to %.0f", name, mode, n,
						least, most)
				}
			}
		}
		read("ClaimDueDeliveries behind a run of 3,000 Broken rows", true, false, 3000, 3200)
		read("ClaimDueDeliveriesPastBroken past a run of 3,000 Broken rows", true, true, 0, 400)
		// A run of 40 beside a backlog the planner expects few rows of: with the start of the range as an inequality
		// beside the due bound, it expected a two-hundredth of the due rows and read all 3,000 and sorted them.
		l.exec(t, `DELETE FROM deliveries d USING destinations ds WHERE ds.id = d.destination_id
			AND ds.name = 'run-broken' AND d.alert_group_id NOT IN (SELECT id FROM alert_groups WHERE number <= 500040)`)
		l.exec(t, `ANALYZE deliveries`)
		read("ClaimDueDeliveriesPastBroken past a run of 40 Broken rows", true, true, 0, 400)
		l.exec(t, `DELETE FROM deliveries d USING destinations ds WHERE ds.id = d.destination_id
			AND ds.name = 'run-broken' AND d.alert_group_id NOT IN (SELECT id FROM alert_groups WHERE number <= 500020)`)
		l.exec(t, `ANALYZE deliveries`)
		// The run and the batch, about 30 rows: the probes of 300 Destinations are not worth it.
		read("ClaimDueDeliveries behind a run of 20 Broken rows", false, false, 0, 150)
	})
}

// TestIntegrationBrokenFronts is #770 on PostgreSQL: BrokenFronts finds a rank's front Broken when its first 32 due
// deliveries all belong to Broken Destinations, whatever their Storm or lease, and not when a row of a healthy
// Destination comes among them, held by a Storm or leased too, nor with fewer than 32 due, rows due after the bound
// left out; each rank alone, whatever the other ranks hold. It reads the first row of each rank, and 32 more of a rank
// only when its first one is a Broken Destination's, under custom and generic plans.
func TestIntegrationBrokenFronts(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		ctx := t.Context()
		now := l.business.Now()
		var healthy, broken, storm int64
		for _, d := range []struct {
			id     *int64
			name   string
			health string
		}{{&healthy, "fh", "healthy"}, {&broken, "fb", "broken"}} {
			if err := l.d.Pool.QueryRow(ctx, `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
					mattermost_team_id, mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health,
					broken_since, broken_cause, broken_reason, next_probe_at, created_at, updated_at)
				VALUES ($1, $2, 'mattermost', $3, $4, 'team', $3, '{}', 1000, 1, $5,
				        CASE WHEN $5 = 'broken' THEN $6::timestamptz END, CASE WHEN $5 = 'broken' THEN 'fatal' END,
				        CASE WHEN $5 = 'broken' THEN 'down' END,
				        CASE WHEN $5 = 'broken' THEN $6::timestamptz + interval '1 hour' END, $6, $6)
				RETURNING id`, l.orgID, "DSAAAAAAAAAA"+strings.ToUpper(d.name), d.name, l.conn, d.health,
				now).Scan(d.id); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.d.Pool.QueryRow(ctx, `INSERT INTO storms (org_id, route_id, started_at) VALUES ($1, $2, $3)
			RETURNING id`, l.orgID, l.routeID, now).Scan(&storm); err != nil {
			t.Fatal(err)
		}
		rows, err := l.d.Pool.Query(ctx, `INSERT INTO alert_groups (org_id, public_id, number, route_id,
				group_key_labels, group_key_values, group_key_sha256, title, common_labels, common_annotations,
				integration_ids, status, severity_level, urgent, resolved_at, resolved_by_kind, resolve_reason,
				firing_alert_count, resolved_alert_count, created_at, last_changed_at)
			SELECT $1, 'AG' || lpad(upper(to_hex(600000 + n)), 12, '0'), 600000 + n, $2, '{alertname}', '{}',
			       sha256(convert_to('fronts' || n, 'UTF8')), 'fronts', '{}', '{}', '{}', 'resolved', 'warning', false,
			       $3, 'system', 'gone', 0, 1, $3, $3
			FROM generate_series(1, 300) n
			RETURNING id`, l.orgID, l.routeID, now)
		if err != nil {
			t.Fatal(err)
		}
		groups, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			t.Fatal(err)
		}
		// fill puts the rows of each rank in order, a second apart, starting an hour ago: B a Broken Destination's, H a
		// healthy one's, S and s those that a Storm holds, L and l those leased by another replica, and F a Broken
		// Destination's due after the bound.
		fill := func(seqs map[[2]bool]string) {
			t.Helper()
			l.exec(t, `DELETE FROM deliveries WHERE org_id = $1`, l.orgID)
			used := 0
			for r, seq := range seqs {
				for i, c := range seq {
					dest, at := broken, now.Add(-time.Hour+time.Duration(i)*time.Second)
					var held, owner, until any
					switch c {
					case 'H', 'S', 'L':
						dest = healthy
					case 'F':
						at = now.Add(time.Minute)
					}
					switch c {
					case 'S', 's':
						held = storm
					case 'L', 'l':
						owner, until = "r2", l.real.Now().Add(time.Minute)
					}
					l.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at,
							published_at, urgent, configuration_only, held_by_storm_id, lease_owner, lease_until,
							created_at, updated_at)
						VALUES ($1, $2, $3, 'pending', $4, $5, $6, $7, $8, $9, $10, $5, $5)`, l.orgID, dest,
						groups[used], at, now, r[0], r[1], held, owner, until)
					used++
				}
			}
			l.exec(t, `ANALYZE deliveries`)
		}
		b := func(n int) string { return strings.Repeat("B", n) }
		for _, c := range []struct {
			name, seq string
			want      bool
		}{
			{"a healthy first row", "H" + b(40), false},
			{"exactly 32 Broken rows", b(32), true},
			{"31 Broken rows, then a healthy one", b(31) + "H" + b(10), false},
			{"31 Broken rows alone", b(31), false},
			{"32 Broken rows, then healthy ones", b(32) + "HHHHHHHHHH", true},
			{"a Storm and a lease on Broken rows", b(10) + "sl" + b(20) + "H", true},
			{"a row of a healthy Destination that a Storm holds", b(10) + "S" + b(30), false},
			{"a leased row of a healthy Destination", b(10) + "L" + b(30), false},
			{"31 Broken rows due and one after the bound", b(31) + "F", false},
		} {
			for _, r := range ranks {
				// The other ranks start with a healthy row, and a Broken run behind it.
				seqs := map[[2]bool]string{}
				for _, o := range ranks {
					seqs[o] = "H" + b(40)
				}
				seqs[r] = c.seq
				fill(seqs)
				var want []string
				if c.want {
					want = []string{rankName(r)}
				}
				if got := brokenFronts(ctx, t, l.d.Pool, l.orgID, now); !slices.Equal(got, want) {
					t.Errorf("%s in rank %s: Broken fronts %v, want %v", c.name, rankName(r), got, want)
				}
			}
		}
		// The rows read: one per rank with a healthy first row, and 33 for each rank whose first row is Broken.
		for _, c := range []struct {
			name   string
			seq    string
			fronts []string
			most   float64
		}{
			{"a healthy first row in each rank", "H" + b(40), nil, 4},
			{"a Broken front in each rank", b(40) + "H", []string{"tf", "tt", "ff", "ft"}, 4 * 33},
			{"a Broken first row before a healthy one in each rank", "BBH" + b(40), nil, 4 * 33},
		} {
			seqs := map[[2]bool]string{}
			for _, r := range ranks {
				seqs[r] = c.seq
			}
			fill(seqs)
			for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
				var got []string
				n := dbtest.RowsRead(t, l.d.Pool.Config().ConnString(), mode, "deliveries", "",
					func(ctx context.Context, conn *pgx.Conn) {
						got = brokenFronts(ctx, t, conn, l.orgID, now)
					})
				if !slices.Equal(got, c.fronts) || n > c.most {
					t.Errorf("%s, %s: Broken fronts %v after reading %.0f rows of deliveries, want %v after at most "+
						"%.0f", c.name, mode, got, n, c.fronts, c.most)
				}
			}
		}
	})
}
