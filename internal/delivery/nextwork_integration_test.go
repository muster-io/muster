// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery/dbgen"
)

// everyPendingRow is NextDeliveryWork as it was before it read the first row of each queue: it reads every pending
// row, so it is the oracle of TestIntegrationNextDeliveryWork. $1 is the Organization, $2 and $3 the skip lists and $4
// the real time now. Beside the earliest free work and the earliest end of a lease, it gives the earliest end of a
// lease on work due before that free work (check).
const everyPendingRow = `WITH due AS (
    SELECT x.next_attempt_at AS at, x.lease_until
    FROM deliveries x
    JOIN destinations ds ON ds.org_id = x.org_id AND ds.id = x.destination_id
    WHERE x.org_id = $1 AND x.state = 'pending' AND (ds.health = 'healthy' OR ds.next_probe_at = 'infinity')
      AND x.held_by_storm_id IS NULL
      AND (ds.deleted_at IS NULL OR x.desired_retire OR x.published_at IS NULL)
      AND x.destination_id <> ALL (coalesce($2::bigint[], '{}'))
      AND (ds.connection_id IS NULL OR ds.connection_id <> ALL (coalesce($3::bigint[], '{}')))
    UNION ALL
    SELECT b.next_probe_at, NULL::timestamptz
    FROM destinations b
    WHERE b.org_id = $1 AND b.health = 'broken' AND b.next_probe_at <> 'infinity'
      AND (b.deleted_at IS NULL
           OR EXISTS (SELECT 1 FROM deliveries w
                      WHERE w.org_id = b.org_id AND w.destination_id = b.id AND w.state = 'pending'))
    UNION ALL
    SELECT y.next_attempt_at, y.lease_until
    FROM thread_replies y
    JOIN deliveries d ON d.org_id = y.org_id AND d.id = y.delivery_id
    JOIN destinations ds ON ds.org_id = y.org_id AND ds.id = y.destination_id
    WHERE y.org_id = $1 AND y.state IN ('collecting', 'pending') AND d.published_at IS NOT NULL
      AND ds.health = 'healthy'
      AND y.destination_id <> ALL (coalesce($2::bigint[], '{}'))
      AND (ds.connection_id IS NULL OR ds.connection_id <> ALL (coalesce($3::bigint[], '{}')))
      AND NOT EXISTS (SELECT 1 FROM thread_replies p
                      WHERE p.org_id = y.org_id AND p.delivery_id = y.delivery_id AND p.state = 'pending'
                        AND p.id < y.id)
    UNION ALL
    SELECT e.next_attempt_at, e.lease_until
    FROM webhook_events e
    JOIN destinations ds ON ds.org_id = e.org_id AND ds.id = e.destination_id
    WHERE e.org_id = $1 AND e.state = 'pending' AND ds.deleted_at IS NULL
      AND (ds.health = 'healthy' OR ds.next_probe_at = 'infinity')
      AND e.destination_id <> ALL (coalesce($2::bigint[], '{}'))
      AND NOT EXISTS (SELECT 1 FROM webhook_events p
                      WHERE p.org_id = e.org_id AND p.destination_id = e.destination_id
                        AND p.alert_group_id = e.alert_group_id AND p.state = 'pending' AND p.sequence < e.sequence)
), free AS (
    SELECT min(at) FILTER (WHERE lease_until IS NULL OR lease_until <= $4) AS at FROM due
)
SELECT coalesce(f.at, '0001-01-01 00:00:00+00'),
       coalesce((SELECT min(lease_until) FROM due WHERE lease_until > $4), '0001-01-01 00:00:00+00'),
       coalesce((SELECT min(lease_until) FROM due WHERE lease_until > $4 AND at < coalesce(f.at, 'infinity')),
                '0001-01-01 00:00:00+00')
FROM free f`

// nextWork reads the work of an Organization as Worker.next does: NextDeliveryWork, and NextLeasedWork behind its leased
// first rows when no free work is due at now; it returns the earliest free work and the earliest end of a lease, each
// the zero time for none.
func nextWork(ctx context.Context, q *dbgen.Queries, org int64, realNow, now time.Time, dests,
	conns []int64) (free, lease time.Time, err error) {
	r, err := q.NextDeliveryWork(ctx, dbgen.NextDeliveryWorkParams{OrgID: org, Now: realNow, SkipDestinations: dests,
		SkipConnections: conns})
	if err != nil {
		return free, lease, err
	}
	free, lease = r.FreeAt, r.LeaseEnd
	if (len(r.LeasedDestinations) > 0 || r.ReplyLeased || r.EventLeased) && (free.Year() <= 1 || free.After(now)) {
		b, err := q.NextLeasedWork(ctx, dbgen.NextLeasedWorkParams{OrgID: org, Now: realNow, SkipDestinations: dests,
			SkipConnections: conns, Destinations: r.LeasedDestinations, Replies: r.ReplyLeased, Events: r.EventLeased})
		if err != nil {
			return free, lease, err
		}
		free, lease = earlier(free, b.FreeAt), earlier(lease, b.LeaseEnd)
	}
	return free, lease, nil
}

func earlier(a, b time.Time) time.Time {
	if a.Year() <= 1 || b.Year() > 1 && b.Before(a) {
		return b
	}
	return a
}

// nextFixture is the Destinations of TestIntegrationNextDeliveryWork and the rows it writes, due relative to the
// business time now and leased relative to the real time now.
type nextFixture struct {
	l                 *live
	now, realNow      time.Time
	conn2, storm      int64
	groups            []int64
	used              map[int64]int
	a, b, c, mm, hook int64
	hookB, hookC      int64
	all               []int64
}

// lease is a lease held by another replica, ending this long after the real time now; noLease is none.
type lease struct {
	held bool
	ends time.Duration
}

var noLease = lease{}

func heldFor(d time.Duration) lease { return lease{held: true, ends: d} }

func (n *nextFixture) leaseArgs(l lease) (any, any) {
	if !l.held {
		return nil, nil
	}
	return "r2", n.realNow.Add(l.ends)
}

// delivery writes a delivery to dest due at the business time now plus at, pending unless state says otherwise,
// published unless unpublished, and returns its id.
func (n *nextFixture) delivery(t *testing.T, dest int64, at time.Duration, l lease, opts ...string) int64 {
	t.Helper()
	g := n.groups[n.used[dest]]
	n.used[dest]++
	state, published, held, retire := "pending", any(n.now.Add(-time.Hour)), any(nil), false
	for _, o := range opts {
		switch o {
		case "delivered":
			state = "delivered"
		case "unpublished":
			published = nil
		case "held":
			held = n.storm
		case "retire":
			retire = true
		default:
			t.Fatalf("option %q", o)
		}
	}
	owner, until := n.leaseArgs(l)
	var id int64
	if err := n.l.d.Pool.QueryRow(t.Context(), `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state,
			next_attempt_at, published_at, held_by_storm_id, desired_retire, lease_owner, lease_until, created_at,
			updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11) RETURNING id`, n.l.orgID, dest, g, state,
		n.now.Add(at), published, held, retire, owner, until, n.now).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// reply writes a Thread reply of the delivery, due at the business time now plus at.
func (n *nextFixture) reply(t *testing.T, delivery int64, at time.Duration, state string, l lease) {
	t.Helper()
	owner, until := n.leaseArgs(l)
	n.l.exec(t, `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs,
			loudness, state, next_attempt_at, lease_owner, lease_until, created_at)
		SELECT org_id, id, alert_group_id, destination_id, 'alerts_added', '{1}', 'quiet', $2, $3, $4, $5, $3
		FROM deliveries WHERE id = $1`, delivery, state, n.now.Add(at), owner, until)
}

// event writes an event of the outgoing webhook dest for the group-th Alert Group, due at the business time now plus
// at.
func (n *nextFixture) event(t *testing.T, dest int64, group int, seq int64, at time.Duration, state string, l lease) {
	t.Helper()
	owner, until := n.leaseArgs(l)
	n.l.exec(t, `INSERT INTO webhook_events (org_id, destination_id, alert_group_id, sequence, webhook_id, event, notify,
			occurred_at, body, state, next_attempt_at, lease_owner, lease_until, created_at)
		VALUES ($1, $2, $3, $4, $5, 'created', false, $6, '{}', $7, $6, $8, $9, $6)`, n.l.orgID, dest, n.groups[group],
		seq, fmt.Sprintf("next-%d-%d-%d", dest, group, seq), n.now.Add(at), state, owner, until)
}

// broken makes dest Broken, probed at the business time now plus probe, or at its next due delivery when infinity.
func (n *nextFixture) broken(t *testing.T, dest int64, probe time.Duration, infinity bool) {
	t.Helper()
	at := any(n.now.Add(probe))
	if infinity {
		at = "infinity"
	}
	n.l.exec(t, `UPDATE destinations SET health = 'broken', broken_since = $2, broken_cause = 'fatal',
		broken_reason = 'down', next_probe_at = $3 WHERE id = $1`, dest, n.now, at)
}

func (n *nextFixture) deleted(t *testing.T, dest int64) {
	t.Helper()
	n.l.exec(t, `UPDATE destinations SET deleted_at = $2 WHERE id = $1`, dest, n.now)
}

// reset removes the work and makes every Destination of the fixture healthy and not deleted again.
func (n *nextFixture) reset(t *testing.T) {
	t.Helper()
	for _, stmt := range []string{`DELETE FROM thread_replies WHERE org_id = $1`,
		`DELETE FROM webhook_events WHERE org_id = $1`, `DELETE FROM deliveries WHERE org_id = $1`,
		`UPDATE destinations SET health = 'healthy', broken_since = NULL, broken_cause = NULL, broken_reason = NULL,
			next_probe_at = NULL, deleted_at = NULL WHERE org_id = $1`} {
		n.l.exec(t, stmt, n.l.orgID)
	}
	n.used = map[int64]int{}
}

// check compares the work that nextWork reads with the oracle's: the same free work, or both due at now, when the
// worker waits for no lease. With no free work, also the same lease end. With free work due later, the lease end lies
// between the earliest end of a lease on any work, which reading every pending row gave, and the earliest end of one
// on work due before the free work: a lease on work due no earlier than the free work cannot let a claim take anything
// before the free work wakes the worker, as a claim takes due rows only, so NextLeasedWork leaves it out, while
// NextDeliveryWork counts the lease of any leased first row. The zero time is no lease, later than any. It returns
// what nextWork read.
func (n *nextFixture) check(t *testing.T, name string, dests, conns []int64) (free, lease time.Time) {
	t.Helper()
	ctx := t.Context()
	free, lease, err := nextWork(ctx, dbgen.New(n.l.d.Pool), n.l.orgID, n.realNow, n.now, dests, conns)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var oFree, oLease, oBefore time.Time
	if err := n.l.d.Pool.QueryRow(ctx, everyPendingRow, n.l.orgID, dests, conns, n.realNow).Scan(&oFree,
		&oLease, &oBefore); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	due := func(at time.Time) bool { return at.Year() > 1 && !at.After(n.now) }
	notBefore := func(a, b time.Time) bool { return a.Year() <= 1 || b.Year() > 1 && !a.Before(b) }
	switch {
	case due(oFree) && due(free):
	case due(oFree) || due(free) || !free.Equal(oFree),
		free.Year() <= 1 && !lease.Equal(oLease),
		free.Year() > 1 && (!notBefore(lease, oLease) || !notBefore(oBefore, lease)):
		t.Errorf("%s (skips %v %v): free work at %v and a lease to %v, every pending row gives %v and %v (%v on work "+
			"due before the free work)", name, dests, conns, free, lease, oFree, oLease, oBefore)
	}
	return free, lease
}

func newNextFixture(t *testing.T, l *live) *nextFixture {
	t.Helper()
	ctx := t.Context()
	n := &nextFixture{l: l, now: l.business.Now(), realNow: l.real.Now(), used: map[int64]int{}}
	if err := l.d.Pool.QueryRow(ctx, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url,
			bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds,
			created_at, updated_at)
		VALUES ($1, 'CNAAAAAAAAAAN2', 'mattermost', 'next2', 'https://mm2.example.org', '\x00', 'k1', $2, 1000, 1, $2,
			$2) RETURNING id`, l.orgID, n.now).Scan(&n.conn2); err != nil {
		t.Fatal(err)
	}
	n.a, n.b = l.dests[0], l.dests[1]
	if err := l.d.Pool.QueryRow(ctx, `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
			mattermost_team_id, mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at,
			updated_at)
		VALUES ($1, 'DSAAAAAAAAAAN3', 'mattermost', 'next-c', $2, 'team', 'next-c', '{}', 1000, 1, 'healthy', $3, $3)
		RETURNING id`, l.orgID, n.conn2, n.now).Scan(&n.c); err != nil {
		t.Fatal(err)
	}
	if err := l.d.Pool.QueryRow(ctx, `INSERT INTO destinations (org_id, public_id, type, name, connection_id,
			mattermost_team_id, mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at,
			updated_at)
		VALUES ($1, 'DSAAAAAAAAAAN4', 'mattermost', 'next-mm', $2, 'team', 'next-mm', '{}', 1000, 1, 'healthy', $3, $3)
		RETURNING id`, l.orgID, l.conn, n.now).Scan(&n.mm); err != nil {
		t.Fatal(err)
	}
	for i, p := range []*int64{&n.hook, &n.hookB, &n.hookC} {
		if err := l.d.Pool.QueryRow(ctx, `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode,
				webhook_events_config, signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at,
				mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			VALUES ($1, $2, 'webhook', $3, 'events', '{"url":"http://127.0.0.1/","headers":[]}', '\x01', 'k1', $4,
				'{}', 1000, 1, 'healthy', $4, $4) RETURNING id`, l.orgID, fmt.Sprintf("DSAAAAAAAAAAW%d", i+1),
			fmt.Sprintf("next-hook-%d", i+1), n.now).Scan(p); err != nil {
			t.Fatal(err)
		}
	}
	n.all = []int64{n.a, n.b, n.c, n.mm, n.hook, n.hookB, n.hookC}
	if err := l.d.Pool.QueryRow(ctx, `INSERT INTO storms (org_id, route_id, started_at) VALUES ($1, $2, $3)
		RETURNING id`, l.orgID, l.routeID, n.now).Scan(&n.storm); err != nil {
		t.Fatal(err)
	}
	rows, err := l.d.Pool.Query(ctx, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels,
			group_key_values, group_key_sha256, title, common_labels, common_annotations, integration_ids, status,
			severity_level, urgent, resolved_at, resolved_by_kind, resolve_reason, firing_alert_count,
			resolved_alert_count, created_at, last_changed_at)
		SELECT $1, 'AG' || lpad(upper(to_hex(n)), 12, '0'), 200000 + n, $2, '{alertname}', '{}',
		       sha256(convert_to('next' || n, 'UTF8')), 'next', '{}', '{}', '{}', 'resolved', 'warning', false, $3,
		       'system', 'gone', 0, 1, $3, $3
		FROM generate_series(1, 40) n
		RETURNING id`, l.orgID, l.routeID, n.now)
	if err != nil {
		t.Fatal(err)
	}
	if n.groups, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestIntegrationNextDeliveryWork is #769 on PostgreSQL: NextDeliveryWork reads the first row of each queue of work —
// the pending deliveries of each Destination, the Thread replies, the head events of outgoing webhooks — and
// NextLeasedWork the work behind a leased first row, and together, as Worker.next reads them, they wake the worker as
// reading every pending row did: at the same free work, or at once when free work is due, and otherwise at the same
// lease end, or one between it and that of the work due before the free work (check). Each rule of what is work is
// checked by a case of its own, and then 40 random sets of rows with 9 pairs of skip lists each, empty ones among them,
// against the query that read every pending row.
func TestIntegrationNextDeliveryWork(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		n := newNextFixture(t, l)
		none := time.Time{}
		at := func(d time.Duration) time.Time { return n.now.Add(d) }
		leaseAt := func(d time.Duration) time.Time { return n.realNow.Add(d) }
		cases := []struct {
			name        string
			setup       func(t *testing.T)
			dests       []int64
			conns       []int64
			free, lease time.Time
		}{
			{"nothing pending", func(*testing.T) {}, nil, nil, none, none},
			{"a delivery a Storm holds before a free one", func(t *testing.T) {
				n.delivery(t, n.a, -20*time.Minute, noLease, "held")
				n.delivery(t, n.a, -10*time.Minute, noLease)
			}, nil, nil, at(-10 * time.Minute), none},
			{"leased deliveries before a later free one, the second lease ending first", func(t *testing.T) {
				n.delivery(t, n.a, -20*time.Minute, heldFor(20*time.Second))
				n.delivery(t, n.a, -10*time.Minute, heldFor(10*time.Second))
				n.delivery(t, n.a, 5*time.Minute, noLease)
			}, nil, nil, at(5 * time.Minute), leaseAt(10 * time.Second)},
			{"leased deliveries only", func(t *testing.T) {
				n.delivery(t, n.a, -20*time.Minute, heldFor(40*time.Second))
				n.delivery(t, n.a, -10*time.Minute, heldFor(20*time.Second))
				n.delivery(t, n.b, -5*time.Minute, heldFor(30*time.Second))
			}, nil, nil, none, leaseAt(20 * time.Second)},
			{"a delivery whose lease ran out", func(t *testing.T) {
				n.delivery(t, n.a, -20*time.Minute, heldFor(-30*time.Second))
			}, nil, nil, at(-20 * time.Minute), none},
			{"a leased first delivery before free ones due now", func(t *testing.T) {
				n.delivery(t, n.a, -20*time.Minute, heldFor(40*time.Second))
				n.delivery(t, n.a, -10*time.Minute, noLease)
			}, nil, nil, at(-10 * time.Minute), leaseAt(40 * time.Second)},
			{"a deleted Destination: its final edit and a delivery never published there", func(t *testing.T) {
				n.deleted(t, n.mm)
				n.delivery(t, n.mm, -30*time.Minute, noLease)
				n.delivery(t, n.mm, -20*time.Minute, noLease, "unpublished")
				n.delivery(t, n.mm, -10*time.Minute, noLease, "retire")
			}, nil, nil, at(-20 * time.Minute), none},
			{"a deleted Destination: its final edit", func(t *testing.T) {
				n.deleted(t, n.mm)
				n.delivery(t, n.mm, -30*time.Minute, noLease)
				n.delivery(t, n.mm, -10*time.Minute, noLease, "retire")
			}, nil, nil, at(-10 * time.Minute), none},
			{"a Broken Destination: its probe, not its deliveries", func(t *testing.T) {
				n.broken(t, n.mm, 30*time.Minute, false)
				n.delivery(t, n.mm, -40*time.Minute, noLease)
			}, nil, nil, at(30 * time.Minute), none},
			{"a Broken Destination probed at its next due delivery", func(t *testing.T) {
				n.broken(t, n.mm, 0, true)
				n.delivery(t, n.mm, -10*time.Minute, noLease)
			}, nil, nil, at(-10 * time.Minute), none},
			{"a deleted Broken Destination without pending deliveries is not probed", func(t *testing.T) {
				n.broken(t, n.mm, -5*time.Minute, false)
				n.deleted(t, n.mm)
				n.delivery(t, n.mm, -10*time.Minute, noLease, "delivered")
			}, nil, nil, none, none},
			{"a deleted Broken Destination is probed while a delivery waits there", func(t *testing.T) {
				n.broken(t, n.mm, -5*time.Minute, false)
				n.deleted(t, n.mm)
				n.delivery(t, n.mm, time.Hour, noLease, "retire")
			}, nil, nil, at(-5 * time.Minute), none},
			{"a Destination skipped", func(t *testing.T) {
				n.delivery(t, n.a, -20*time.Minute, noLease)
				n.delivery(t, n.c, -10*time.Minute, noLease)
			}, []int64{n.a}, nil, at(-10 * time.Minute), none},
			{"a Connection skipped", func(t *testing.T) {
				n.delivery(t, n.a, -20*time.Minute, noLease)
				n.delivery(t, n.c, -10*time.Minute, noLease)
			}, nil, []int64{l.conn}, at(-10 * time.Minute), none},
			{"the other Connection skipped", func(t *testing.T) {
				n.delivery(t, n.a, -20*time.Minute, noLease)
				n.delivery(t, n.c, -10*time.Minute, noLease)
			}, nil, []int64{n.conn2}, at(-20 * time.Minute), none},
			{"a Destination and the other Connection skipped", func(t *testing.T) {
				n.delivery(t, n.a, -20*time.Minute, noLease)
				n.delivery(t, n.c, -10*time.Minute, noLease)
			}, []int64{n.a}, []int64{n.conn2}, none, none},
			{"a Thread reply behind an earlier pending one of its delivery", func(t *testing.T) {
				d := n.delivery(t, n.a, 0, noLease, "delivered")
				n.reply(t, d, 10*time.Minute, "pending", noLease)
				n.reply(t, d, -10*time.Minute, "pending", noLease)
			}, nil, nil, at(10 * time.Minute), none},
			{"a Thread reply behind a collecting one of its delivery", func(t *testing.T) {
				d := n.delivery(t, n.a, 0, noLease, "delivered")
				n.reply(t, d, 10*time.Minute, "collecting", noLease)
				n.reply(t, d, -10*time.Minute, "pending", noLease)
			}, nil, nil, at(-10 * time.Minute), none},
			{"a Thread reply of an unpublished delivery", func(t *testing.T) {
				d := n.delivery(t, n.a, 2*time.Hour, noLease, "unpublished")
				n.reply(t, d, -10*time.Minute, "pending", noLease)
			}, nil, nil, at(2 * time.Hour), none},
			{"a Thread reply of a Broken Destination probed at its next due delivery", func(t *testing.T) {
				n.broken(t, n.mm, 0, true)
				d := n.delivery(t, n.mm, 0, noLease, "delivered")
				n.reply(t, d, -10*time.Minute, "pending", noLease)
			}, nil, nil, none, none},
			{"a Thread reply of a skipped Connection", func(t *testing.T) {
				d := n.delivery(t, n.a, 0, noLease, "delivered")
				n.reply(t, d, -10*time.Minute, "pending", noLease)
			}, nil, []int64{l.conn}, none, none},
			{"leased first Thread replies before a later free one, the second lease ending first", func(t *testing.T) {
				d1 := n.delivery(t, n.a, 0, noLease, "delivered")
				d2 := n.delivery(t, n.b, 0, noLease, "delivered")
				d3 := n.delivery(t, n.c, 0, noLease, "delivered")
				n.reply(t, d1, -10*time.Minute, "pending", heldFor(25*time.Second))
				n.reply(t, d3, -5*time.Minute, "pending", heldFor(15*time.Second))
				n.reply(t, d2, 3*time.Minute, "pending", noLease)
			}, nil, nil, at(3 * time.Minute), leaseAt(15 * time.Second)},
			{"the head event of an outgoing webhook", func(t *testing.T) {
				n.event(t, n.hook, 0, 1, 10*time.Minute, "pending", noLease)
				n.event(t, n.hook, 0, 2, -10*time.Minute, "pending", noLease)
			}, nil, nil, at(10 * time.Minute), none},
			{"the events of a deleted outgoing webhook", func(t *testing.T) {
				n.deleted(t, n.hookB)
				n.event(t, n.hookB, 0, 1, -10*time.Minute, "pending", noLease)
			}, nil, nil, none, none},
			{"the events of a skipped outgoing webhook", func(t *testing.T) {
				n.event(t, n.hookB, 0, 1, -10*time.Minute, "pending", noLease)
			}, []int64{n.hookB}, nil, none, none},
			{"the events of an outgoing webhook probed at its next due delivery", func(t *testing.T) {
				n.broken(t, n.hookB, 0, true)
				n.event(t, n.hookB, 0, 1, -5*time.Minute, "pending", noLease)
			}, nil, nil, at(-5 * time.Minute), none},
			{"leased head events before a later free one, the second lease ending first", func(t *testing.T) {
				n.event(t, n.hook, 0, 1, -10*time.Minute, "pending", heldFor(15*time.Second))
				n.event(t, n.hook, 0, 2, -9*time.Minute, "pending", noLease)
				n.event(t, n.hook, 2, 1, -8*time.Minute, "pending", heldFor(5*time.Second))
				n.event(t, n.hook, 1, 1, 4*time.Minute, "pending", noLease)
			}, nil, nil, at(4 * time.Minute), leaseAt(5 * time.Second)},
			{"a free head event behind more than 100 events due before it, past a skipped outgoing webhook", func(
				t *testing.T) {
				n.event(t, n.hook, 0, 1, -50*time.Minute, "pending", noLease)
				n.event(t, n.hook, 1, 1, -50*time.Minute, "pending", noLease)
				n.event(t, n.hookB, 0, 1, -45*time.Minute, "pending", heldFor(15*time.Second))
				for seq := range int64(120) {
					n.event(t, n.hookB, 0, seq+2, -40*time.Minute+time.Duration(seq)*time.Second, "pending", noLease)
				}
				n.event(t, n.hookB, 1, 1, 4*time.Minute, "pending", noLease)
				n.event(t, n.hookB, 2, 1, 10*time.Minute, "pending", heldFor(5*time.Second))
			}, []int64{n.hook}, nil, at(4 * time.Minute), leaseAt(15 * time.Second)},
			{"a collecting Thread reply behind more than 100 replies due before it", func(t *testing.T) {
				d1 := n.delivery(t, n.a, 0, noLease, "delivered")
				d2 := n.delivery(t, n.b, 0, noLease, "delivered")
				d3 := n.delivery(t, n.c, 0, noLease, "delivered")
				d4 := n.delivery(t, n.mm, 0, noLease, "delivered")
				n.reply(t, d3, -50*time.Minute, "pending", noLease)
				n.reply(t, d1, -45*time.Minute, "pending", heldFor(25*time.Second))
				for i := range 120 {
					n.reply(t, d1, -40*time.Minute+time.Duration(i)*time.Second, "pending", noLease)
				}
				n.reply(t, d4, 2*time.Minute, "collecting", noLease)
				n.reply(t, d2, 3*time.Minute, "pending", noLease)
			}, nil, []int64{n.conn2}, at(2 * time.Minute), leaseAt(25 * time.Second)},
		}
		for _, c := range cases {
			n.reset(t)
			c.setup(t)
			free, lease := n.check(t, c.name, c.dests, c.conns)
			if !free.Equal(c.free) || !lease.Equal(c.lease) {
				t.Errorf("%s: free work at %v and a lease to %v, want %v and %v", c.name, free, lease, c.free,
					c.lease)
			}
		}

		// Random rows, with ties in the due times, against the oracle; a lease is held mostly on a row due by now, as
		// the claims take due rows only, and sometimes on a row due later, so that leases lie behind free work due
		// later, which check accepts as left out. Roles: mm Broken and probed at its next due delivery, hookB Broken
		// so, hookC deleted.
		rng := rand.New(rand.NewPCG(769, 0)) //nolint:gosec // G404: a fixed seed makes the test deterministic
		pick := func(ds ...time.Duration) time.Duration { return ds[rng.IntN(len(ds))] }
		due := func() time.Duration {
			return pick(-40*time.Minute, -20*time.Minute, -10*time.Minute, -5*time.Minute, 0, 5*time.Minute,
				20*time.Minute)
		}
		someLease := func(at time.Duration) lease {
			if rng.IntN(4) > 0 || at > 0 && rng.IntN(2) > 0 {
				return noLease
			}
			return heldFor(pick(-30*time.Second, 10*time.Second, 20*time.Second, 40*time.Second))
		}
		for iteration := range 40 {
			n.reset(t)
			n.broken(t, n.mm, 0, true)
			n.broken(t, n.hookB, 0, true)
			n.deleted(t, n.hookC)
			if iteration%2 == 0 {
				n.broken(t, n.b, pick(-time.Minute, 15*time.Minute), false)
			}
			if iteration%3 == 0 {
				n.deleted(t, n.c)
			}
			var published []int64
			for _, dest := range n.all {
				for range rng.IntN(6) {
					var opts []string
					if rng.IntN(7) == 0 {
						opts = append(opts, "delivered")
					}
					if rng.IntN(10) == 0 {
						opts = append(opts, "held")
					}
					if rng.IntN(3) == 0 {
						opts = append(opts, "retire")
					}
					unpublished := rng.IntN(4) == 0
					if unpublished {
						opts = append(opts, "unpublished")
					}
					d := due()
					id := n.delivery(t, dest, d, someLease(d), opts...)
					if !unpublished {
						published = append(published, id)
					}
				}
			}
			for _, d := range published {
				replies := rng.IntN(3)
				for i := range replies {
					state := []string{"pending", "pending", "sent"}[rng.IntN(3)]
					if i == replies-1 && rng.IntN(3) == 0 {
						state = "collecting"
					}
					at := due()
					l := noLease
					if state == "pending" {
						l = someLease(at)
					}
					n.reply(t, d, at, state, l)
				}
			}
			for _, dest := range []int64{n.hook, n.hookB, n.hookC, n.a} {
				for g := range rng.IntN(4) {
					for seq := range int64(1 + rng.IntN(3)) {
						state := []string{"pending", "pending", "delivered"}[rng.IntN(3)]
						at := due()
						l := noLease
						if state == "pending" {
							l = someLease(at)
						}
						n.event(t, dest, g, seq+1, at, state, l)
					}
				}
			}
			for _, skips := range []struct{ dests, conns []int64 }{
				{nil, nil}, {[]int64{n.a}, nil}, {[]int64{n.hook}, nil}, {nil, []int64{l.conn}},
				{nil, []int64{n.conn2}}, {[]int64{n.hook, n.c}, []int64{l.conn}},
				{[]int64{n.a, n.b, n.c, n.mm, n.hook, n.hookB}, nil}, {nil, []int64{l.conn, n.conn2}},
				{[]int64{}, []int64{}},
			} {
				n.check(t, fmt.Sprintf("random rows %d", iteration), skips.dests, skips.conns)
			}
		}
	})
}

// TestIntegrationNextDeliveryWorkReadsFirstRows: NextDeliveryWork reads the first pending delivery of each Destination
// with work and the first Thread reply and head event, not every pending row, under custom and generic plans: 3,000
// pending deliveries on 300 Destinations, 1,000 more of a Broken Destination due before all of them, 3,000 Thread
// replies and 9,000 events. With every delivery on one Destination beside 300 idle ones, the ORDER BY keeps the read of
// each first row on deliveries_destination_pending_idx: a LIMIT 1 alone may read every delivery for each idle
// Destination, as the probes of the claims did (TestIntegrationClaimChoicesReadTheirBatch). With every head event and
// every first Thread reply leased by another replica, 3,000 events behind 5 heads and 3,000 replies behind 10,
// NextLeasedWork reads a hundred rows of each queue and each head, not the queues.
func TestIntegrationNextDeliveryWorkReadsFirstRows(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		now := l.business.Now()
		for _, stmt := range []string{
			`INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
				mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
			SELECT $1, 'DS' || lpad(upper(to_hex(n)), 12, '0'), 'mattermost', 'first' || n,
			       (SELECT id FROM connections WHERE public_id = 'CNAAAAAAAAAAA1'), 'team', 'first' || n, '{}', 1000,
			       1, 'healthy', $2, $2
			FROM generate_series(1, 300) n`,
			`INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
				mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, broken_since, broken_cause,
				broken_reason, next_probe_at, created_at, updated_at)
			VALUES ($1, 'DSAAAAAAAAAABK', 'mattermost', 'first-broken',
			        (SELECT id FROM connections WHERE public_id = 'CNAAAAAAAAAAA1'), 'team', 'first-broken', '{}', 1000,
			        1, 'broken', $2, 'fatal', 'down', $2::timestamptz + interval '1 hour', $2, $2)`,
			`INSERT INTO destinations (org_id, public_id, type, name, webhook_mode, webhook_events_config,
				signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at, mentions, limiter_limit,
				limiter_per_seconds, health, created_at, updated_at)
			VALUES ($1, 'DSAAAAAAAAAAWH', 'webhook', 'first-hook', 'events', '{"url":"http://127.0.0.1/","headers":[]}',
			        '\x01', 'k1', $2, '{}', 1000, 1, 'healthy', $2, $2)`,
			`INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
				group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level,
				urgent, resolved_at, resolved_by_kind, resolve_reason, firing_alert_count, resolved_alert_count,
				created_at, last_changed_at)
			SELECT $1, 'AG' || lpad(upper(to_hex(n)), 12, '0'), 300000 + n,
			       (SELECT id FROM routes WHERE org_id = $1 AND is_default), '{alertname}', '{}',
			       sha256(convert_to('first' || n, 'UTF8')), 'first', '{}', '{}', '{}', 'resolved', 'warning', false,
			       $2, 'system', 'gone', 0, 1, $2, $2
			FROM generate_series(1, 3000) n`,
			// One pending delivery of each Alert Group, on one of the 300 Destinations, due over the last hour.
			`INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at, published_at,
				created_at, updated_at)
			SELECT g.org_id, ds.id, g.id, 'pending', $2::timestamptz - make_interval(secs => g.number % 3600), $2, $2,
			       $2
			FROM alert_groups g
			JOIN destinations ds ON ds.org_id = g.org_id AND ds.name = 'first' || (g.number % 300 + 1)
			WHERE g.org_id = $1 AND g.title = 'first'`,
			// The Broken Destination's, a day earlier.
			`INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at, published_at,
				created_at, updated_at)
			SELECT g.org_id, ds.id, g.id, 'pending', $2::timestamptz - interval '1 day', $2, $2, $2
			FROM alert_groups g JOIN destinations ds ON ds.org_id = g.org_id AND ds.name = 'first-broken'
			WHERE g.org_id = $1 AND g.title = 'first' AND g.number <= 301000`,
			// 3,000 Thread replies of the 10 deliveries of one Destination, each behind the one before it.
			`INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs,
				loudness, state, next_attempt_at, created_at)
			SELECT x.org_id, x.id, x.alert_group_id, x.destination_id, 'alerts_added', '{1}', 'quiet', 'pending',
			       $2::timestamptz - make_interval(secs => 3600 - 10 * s - x.id % 10), $2
			FROM deliveries x JOIN destinations ds ON ds.org_id = x.org_id AND ds.id = x.destination_id
			CROSS JOIN generate_series(1, 300) s
			WHERE x.org_id = $1 AND ds.name = 'first1'
			ORDER BY x.id, s`,
			// Three events of each Alert Group on the outgoing webhook, the head due after the two behind it.
			`INSERT INTO webhook_events (org_id, destination_id, alert_group_id, sequence, webhook_id, event, notify,
				occurred_at, body, state, next_attempt_at, created_at)
			SELECT g.org_id, ds.id, g.id, s, 'first-' || g.id || '-' || s, 'created', false, $2, '{}', 'pending',
			       $2::timestamptz - make_interval(secs => g.number % 3600 + s), $2
			FROM alert_groups g CROSS JOIN generate_series(1, 3) s
			JOIN destinations ds ON ds.org_id = g.org_id AND ds.name = 'first-hook'
			WHERE g.org_id = $1 AND g.title = 'first'`,
		} {
			l.exec(t, stmt, l.orgID, now)
		}
		l.exec(t, `ANALYZE destinations, alert_groups, deliveries, webhook_events, thread_replies`)
		var replies int64
		if err := l.d.Pool.QueryRow(t.Context(), `SELECT count(*) FROM thread_replies WHERE org_id = $1`,
			l.orgID).Scan(&replies); err != nil || replies < 3000 {
			t.Fatalf("%d Thread replies: %v", replies, err)
		}
		read := func(name, table string, most float64) {
			for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
				var r dbgen.NextDeliveryWorkRow
				n := dbtest.RowsRead(t, l.d.Pool.Config().ConnString(), mode, table, "",
					func(ctx context.Context, conn *pgx.Conn) {
						var err error
						if r, err = dbgen.New(conn).NextDeliveryWork(ctx, dbgen.NextDeliveryWorkParams{OrgID: l.orgID,
							Now: l.real.Now()}); err != nil {
							t.Fatal(err)
						}
					})
				if r.FreeAt.Year() <= 1 {
					t.Errorf("%s, %s: no free work", name, mode)
				}
				if n > most {
					t.Errorf("%s, %s: NextDeliveryWork reads %.0f rows of %s, want at most %.0f", name, mode, n,
						table, most)
				}
			}
		}
		read("a backlog on 300 Destinations", "deliveries", 320)
		read("a backlog on 300 Destinations", "thread_replies", 10)
		read("a backlog on 300 Destinations", "webhook_events", 20)
		l.exec(t, `DELETE FROM thread_replies WHERE org_id = $1`, l.orgID)
		l.exec(t, `DELETE FROM deliveries WHERE org_id = $1`, l.orgID)
		l.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at, published_at,
				created_at, updated_at)
			SELECT g.org_id, (SELECT id FROM destinations WHERE org_id = $1 AND name = 'first1'), g.id, 'pending',
			       $2::timestamptz - make_interval(secs => g.number % 3600), $2, $2, $2
			FROM alert_groups g WHERE g.org_id = $1 AND g.title = 'first'`, l.orgID, now)
		l.exec(t, `ANALYZE deliveries, thread_replies`)
		read("every delivery on one Destination beside 300 idle ones", "deliveries", 10)

		// Every head leased by another replica, with long queues behind the heads: 5 Alert Groups with 600 events each
		// on the outgoing webhook, and 10 deliveries with 300 Thread replies each, every head due first.
		realNow := l.real.Now()
		l.exec(t, `UPDATE deliveries SET state = 'delivered' WHERE org_id = $1`, l.orgID)
		l.exec(t, `DELETE FROM webhook_events WHERE org_id = $1`, l.orgID)
		l.exec(t, `INSERT INTO webhook_events (org_id, destination_id, alert_group_id, sequence, webhook_id, event,
				notify, occurred_at, body, state, next_attempt_at, lease_owner, lease_until, created_at)
			SELECT g.org_id, ds.id, g.id, s, 'leased-' || g.id || '-' || s, 'created', false, $2, '{}', 'pending',
			       $2::timestamptz - interval '1 hour' + make_interval(secs => s), CASE WHEN s = 1 THEN 'r2' END,
			       CASE WHEN s = 1 THEN $3::timestamptz + interval '1 hour' END, $2
			FROM alert_groups g CROSS JOIN generate_series(1, 600) s
			JOIN destinations ds ON ds.org_id = g.org_id AND ds.name = 'first-hook'
			WHERE g.org_id = $1 AND g.title = 'first' AND g.number <= 300005`, l.orgID, now, realNow)
		l.exec(t, `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs,
				loudness, state, next_attempt_at, created_at)
			SELECT x.org_id, x.id, x.alert_group_id, x.destination_id, 'alerts_added', '{1}', 'quiet', 'pending',
			       $2::timestamptz - interval '1 hour' + make_interval(secs => 10 * s + x.id % 10), $2
			FROM (SELECT * FROM deliveries WHERE org_id = $1 ORDER BY id LIMIT 10) x
			CROSS JOIN generate_series(1, 300) s
			ORDER BY x.id, s`, l.orgID, now)
		l.exec(t, `UPDATE thread_replies r SET lease_owner = 'r2', lease_until = $2::timestamptz + interval '1 hour'
			FROM (SELECT min(id) AS id FROM thread_replies WHERE org_id = $1 AND state = 'pending' GROUP BY delivery_id) h
			WHERE r.org_id = $1 AND r.id = h.id`, l.orgID, realNow)
		l.exec(t, `ANALYZE deliveries, webhook_events, thread_replies`)
		first, err := dbgen.New(l.d.Pool).NextDeliveryWork(t.Context(), dbgen.NextDeliveryWorkParams{OrgID: l.orgID,
			Now: realNow})
		if err != nil || !first.ReplyLeased || !first.EventLeased {
			t.Fatalf("every head leased: NextDeliveryWork gives %+v, %v", first, err)
		}
		// NextLeasedWork reads the first 100 rows due of each queue and probes the head of each, then each head: at
		// most twice 100 rows and 4 per head, where reading behind the leased heads read every event and reply twice,
		// with a probe each, 12,000 rows of each table.
		for _, c := range []struct {
			table string
			heads float64
		}{{"webhook_events", 5}, {"thread_replies", 10}} {
			for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
				var r dbgen.NextLeasedWorkRow
				n := dbtest.RowsRead(t, l.d.Pool.Config().ConnString(), mode, c.table, "",
					func(ctx context.Context, conn *pgx.Conn) {
						if r, err = dbgen.New(conn).NextLeasedWork(ctx, dbgen.NextLeasedWorkParams{OrgID: l.orgID,
							Now: realNow, Destinations: first.LeasedDestinations, Replies: true,
							Events: true}); err != nil {
							t.Fatal(err)
						}
					})
				if want := realNow.Add(time.Hour); r.FreeAt.Year() > 1 || !r.LeaseEnd.Equal(want) {
					t.Errorf("every head leased, %s: NextLeasedWork gives free work at %v and a lease to %v, want none "+
						"and %v", mode, r.FreeAt, r.LeaseEnd, want)
				}
				t.Logf("every head leased, %s: NextLeasedWork reads %.0f rows of %s", mode, n, c.table)
				if most := 2*100 + 4*c.heads; n > most {
					t.Errorf("every head leased, %s: NextLeasedWork reads %.0f rows of %s, want at most %.0f", mode, n,
						c.table, most)
				}
			}
		}
	})
}
