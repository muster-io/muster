// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	deliverydb "github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/integrations"
	"github.com/muster-io/muster/internal/routing"
)

// TestPruneDeliveriesLive is #660 against PostgreSQL 14 and 17: once retention.alert_details passed after an Alert
// Group resolved, the retention removes its deliveries with their Thread replies, more than one batch of them, and
// keeps those of an Alert Group resolved more recently or still open, and every delivery that is pending, under a lease
// still running on the real clock, has a Thread reply still to send or changed after the cutoff; a lease that ran out
// keeps nothing. A second run removes nothing more; with the delivery changed 80 days ago then 11 days older, a third
// removes it.
func TestPruneDeliveriesLive(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.exec(t, `UPDATE organizations SET retention_alert_details_days = 90 WHERE id = $1`, l.orgID)
		// The retention compares leases with the real clock of the test, never with the business cutoff.
		svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: delivery.NewStore(l.d.Pool, l.d.Pool),
			Business: l.business, Real: l.real, Log: l.logger})

		// An Alert Group delivered, resolved and given its final edit by the worker.
		l.fresh(t, 1000, 1)
		l.fire(t, "retained", "Retained/a")
		gid := l.group(t, "Retained")
		for range 3 {
			l.business.Advance(time.Minute)
			l.round(t, l.a)
		}
		l.resolve(t, gid)
		for range 3 {
			l.business.Advance(time.Minute)
			l.round(t, l.a)
		}
		ofGroup := `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.public_id = $1`
		if n := l.count(t, ofGroup+` AND d.state = 'delivered'`, gid); n != 1 {
			t.Fatalf("%d delivered deliveries of the resolved alert group", n)
		}
		if n, err := svc.PruneDeliveries(t.Context(), l.business.Now()); err != nil || n != 0 {
			t.Fatalf("pruned %d before retention.alert_details passed, %v", n, err)
		}
		l.business.Advance(91 * 24 * time.Hour)
		now := l.business.Now()

		// More Alert Groups resolved 100 days ago than one batch removes, two of them delivered to both Destinations;
		// and the ones that keep their deliveries, named by their numbers.
		const bulk = delivery.RetentionBatch + 5
		l.exec(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
			group_key_sha256, title, summary, common_labels, common_annotations, integration_ids, status,
			severity_level, urgent, resolved_at, resolved_by_kind, resolve_reason, created_at, last_changed_at)
			SELECT $1, 'AGRT' || lpad(upper(to_hex(n)), 10, '0'), 100000 + n, $2, '{alertname}', '{}',
			       sha256(('ret' || n)::bytea), 'Bulk ' || n, '', '{}', '{}', ARRAY[$3::bigint],
			       CASE WHEN n = 6 THEN 'firing' ELSE 'resolved' END, 'warning', false,
			       CASE WHEN n = 6 THEN NULL
			            WHEN n = 5 THEN $4::timestamptz - interval '10 days'
			            ELSE $4::timestamptz - interval '100 days' END,
			       CASE WHEN n = 6 THEN NULL ELSE 'system' END, CASE WHEN n = 6 THEN NULL ELSE 'resolved' END,
			       $4::timestamptz - interval '200 days', $4::timestamptz - interval '100 days'
			FROM generate_series(1, $5::bigint + 6) AS n`, l.orgID, l.routeID, l.intID, now, bulk)
		// 100002 is under a lease that runs another minute on the real clock, which keeps it; the lease of 100009 ran
		// out a minute ago, as one kept by a withheld Publication or by a replica that stopped, and holds nothing.
		l.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at,
			lease_owner, lease_until, created_at, updated_at)
			SELECT $1, $2, g.id, CASE WHEN g.number = 100001 THEN 'pending' ELSE 'delivered' END,
			       $3::timestamptz - interval '100 days',
			       CASE WHEN g.number = 100002 THEN 'r1' WHEN g.number = 100009 THEN 'r9' END,
			       CASE WHEN g.number = 100002 THEN $4::timestamptz + interval '1 minute'
			            WHEN g.number = 100009 THEN $4::timestamptz - interval '1 minute' END,
			       $3::timestamptz - interval '200 days', $3::timestamptz - interval '100 days'
			FROM alert_groups g
			WHERE g.org_id = $1 AND g.number > 100000`, l.orgID, l.dests[0], now, l.real.Now())
		l.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at, created_at,
			updated_at)
			SELECT $1, $2, g.id, 'delivered', $3, $3, $3
			FROM alert_groups g
			WHERE g.org_id = $1 AND g.number IN (100004, 100007)`, l.orgID, l.dests[1], now.AddDate(0, 0, -100))
		// A delivery last changed 80 days ago waits until that change is retention.alert_details old.
		l.exec(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at, created_at,
			updated_at)
			SELECT $1, $2, g.id, 'retired', $3, $3, $4
			FROM alert_groups g
			WHERE g.org_id = $1 AND g.number = 100008`, l.orgID, l.dests[1], now.AddDate(0, 0, -100),
			now.AddDate(0, 0, -80))
		// A Thread reply still collecting keeps its delivery; a sent one goes with it.
		l.exec(t, `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs,
			loudness, state, next_attempt_at, created_at)
			SELECT d.org_id, d.id, d.alert_group_id, d.destination_id, 'alerts_added', '{1}', 'quiet',
			       CASE WHEN g.number = 100003 THEN 'collecting' ELSE 'sent' END, $3, $3
			FROM deliveries d
			JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE d.org_id = $1 AND d.destination_id = $2 AND g.number IN (100003, 100004)`, l.orgID, l.dests[0],
			now.AddDate(0, 0, -100))

		kept := `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.number IN (100001, 100002, 100003, 100005, 100006) OR (g.number = 100008 AND d.state = 'retired')`
		n, err := svc.PruneDeliveries(t.Context(), now)
		// Every bulk delivery to the first Destination but the 5 to keep, the 2 to the second, and the worker's.
		if want := int64(bulk + 6 - 5 + 2 + 1); err != nil || n != want {
			t.Errorf("pruned %d of %d, %v", n, want, err)
		}
		if c := l.count(t, `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
			WHERE g.number = 100009`); c != 0 {
			t.Errorf("the delivery under a lease that ran out is left")
		}
		if c := l.count(t, ofGroup, gid); c != 0 {
			t.Errorf("%d deliveries of the alert group resolved by the worker left", c)
		}
		if c := l.count(t, kept); c != 6 {
			t.Errorf("%d of the 6 deliveries to keep left", c)
		}
		if c := l.count(t, `SELECT count(*) FROM deliveries`); c != 6 {
			t.Errorf("%d deliveries left", c)
		}
		if c := l.count(t, `SELECT count(*) FROM thread_replies WHERE state = 'collecting'`); c != 1 {
			t.Errorf("%d collecting replies left", c)
		}
		if c := l.count(t, `SELECT count(*) FROM thread_replies WHERE state = 'sent' AND delivery_id NOT IN
			(SELECT id FROM deliveries)`); c != 0 {
			t.Errorf("%d replies of deleted deliveries left", c)
		}
		if c := l.count(t, `SELECT count(*) FROM alert_groups WHERE number > 100000`); c != bulk+6 {
			t.Errorf("%d summary rows left", c)
		}
		if n, err := svc.PruneDeliveries(t.Context(), now); err != nil || n != 0 {
			t.Errorf("second run pruned %d, %v", n, err)
		}
		if n, err := svc.PruneDeliveries(t.Context(), now.AddDate(0, 0, 11)); err != nil || n != 1 {
			t.Errorf("11 days later pruned %d, %v", n, err)
		}
	})
}

// batchEnv is the delivery runtime of setupLive with another Organization, its built-in Integration, its Default route
// and a Destination, for the statements of a retention 90 days long.
type batchEnv struct {
	l                            *live
	other, otherDest             int64
	now, realNow                 time.Time
	cutoff, old, recent, earlier time.Time
	// number numbers the summary rows it inserts.
	number int
}

func setupBatch(t *testing.T, s dbtest.Server) *batchEnv {
	t.Helper()
	ctx := t.Context()
	b := &batchEnv{l: setupLive(t, s), number: 300000}
	b.now, b.realNow = b.l.business.Now(), b.l.real.Now()
	b.cutoff = b.now.AddDate(0, 0, -90)
	b.old, b.recent, b.earlier = b.cutoff.AddDate(0, 0, -10), b.cutoff.AddDate(0, 0, 1), b.cutoff.AddDate(0, 0, -11)
	b.other = b.id(t, `INSERT INTO organizations (public_id, name, time_zone, severity_label, severity_mapping,
		severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days,
		retention_alert_details_days, retention_alert_group_summaries_days, retention_audit_log_days, totp_required,
		oidc_token_grace_seconds, created_at, updated_at)
		VALUES ('RG0000000000BB', 'Other', 'UTC', 'severity', '[]', '[]', true, '{}', 14, 90, 730, 365, 'nobody',
		604800, $1, $1) RETURNING id`, t0)
	if err := integrations.EnsureBuiltin(ctx, integrations.NewStore(b.l.d.Pool), b.other, t0); err != nil {
		t.Fatal(err)
	}
	if err := routing.EnsureDefault(ctx, routing.NewStore(b.l.d.Pool), b.other, t0); err != nil {
		t.Fatal(err)
	}
	conn := b.id(t, `INSERT INTO connections (org_id, public_id, type, name, mattermost_server_url,
		bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, created_at,
		updated_at) VALUES ($1, 'CNAAAAAAAAAAB9', 'mattermost', 'bot', 'https://mm.example.org', '\x00', 'k1', $2,
		1000, 1, $2, $2) RETURNING id`, b.other, t0)
	b.otherDest = b.id(t, `INSERT INTO destinations (org_id, public_id, type, name, connection_id, mattermost_team_id,
		mattermost_channel_id, mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at)
		VALUES ($1, 'DSAAAAAAAAAAB9', 'mattermost', 'ops', $2, 'team', 'chan9', '{}', 1000, 1, 'healthy', $3, $3)
		RETURNING id`, b.other, conn, t0)
	return b
}

func (b *batchEnv) id(t *testing.T, sql string, args ...any) int64 {
	t.Helper()
	var v int64
	if err := b.l.d.Pool.QueryRow(t.Context(), sql, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return v
}

func (b *batchEnv) countOn(t *testing.T, q dbtest.Querier, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := q.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// summaryRow inserts a summary row of org on its Default route with the title, resolved at resolved or firing.
func (b *batchEnv) summaryRow(t *testing.T, org int64, title string, resolved *time.Time) int64 {
	t.Helper()
	b.number++
	status, by, reason, created := "firing", any(nil), any(nil), b.earlier
	if resolved != nil {
		status, by, reason, created = "resolved", "system", "resolved", resolved.Add(-time.Hour)
	}
	return b.id(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
		group_key_sha256, title, summary, common_labels, common_annotations, integration_ids, status, severity_level,
		urgent, resolved_at, resolved_by_kind, resolve_reason, created_at, last_changed_at)
		VALUES ($1, $2, $3, (SELECT id FROM routes WHERE org_id = $1 AND is_default), '{alertname}', '{}',
		        sha256(convert_to($2::text, 'UTF8')), $4, '', '{}', '{}',
		        ARRAY[(SELECT id FROM integrations WHERE org_id = $1 ORDER BY id LIMIT 1)], $5, 'warning', false, $6,
		        $7, $8, $9, $9)
		RETURNING id`, org, fmt.Sprintf("AGRB%010d", b.number), b.number, title, status, resolved, by, reason,
		created)
}

// deliveryRow inserts a delivery of the Alert Group to the Destination in the state, last changed at updated.
func (b *batchEnv) deliveryRow(t *testing.T, org, dest, group int64, state string, updated time.Time) int64 {
	t.Helper()
	return b.id(t, `INSERT INTO deliveries (org_id, destination_id, alert_group_id, state, next_attempt_at,
		created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5, $5) RETURNING id`, org, dest, group, state, updated)
}

// replyRow inserts a Thread reply of the delivery in the state, created at created.
func (b *batchEnv) replyRow(t *testing.T, org, delivery int64, state string, created time.Time) {
	t.Helper()
	b.l.exec(t, `INSERT INTO thread_replies (org_id, delivery_id, alert_group_id, destination_id, event, event_seqs,
		loudness, state, next_attempt_at, created_at)
		SELECT org_id, id, alert_group_id, destination_id, 'alerts_added', '{1}', 'quiet', $3, $4, $4
		FROM deliveries WHERE org_id = $1 AND id = $2`, org, delivery, state, created)
}

// eventRow inserts the outgoing webhook event seq of the Alert Group to the Destination in the state, created at
// created.
func (b *batchEnv) eventRow(t *testing.T, org, dest, group int64, seq int, state string, created time.Time) {
	t.Helper()
	b.l.exec(t, `INSERT INTO webhook_events (org_id, destination_id, alert_group_id, sequence, webhook_id, event,
		notify, occurred_at, body, state, next_attempt_at, created_at)
		VALUES ($1, $2, $3, $4, $5, 'created', false, $6, '{}', $7, $6, $6)`, org, dest, group, seq,
		fmt.Sprintf("batch-%d-%d-%d", org, group, seq), created, state)
}

// TestRetentionBatchOnceLive is #741 for the three statements of the retention of deliveries, Thread replies and
// outgoing webhook events: over a backlog of more than two batches, on tables analyzed before and after it arrived,
// each deletes exactly its batch of the Organization's rows past the cutoff, also planned as a nested loop over the
// table it deletes from, choosing its batch once; the rows the statement must keep and those of another Organization
// stay.
func TestRetentionBatchOnceLive(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		t.Run("DeleteExpiredDeliveries", func(t *testing.T) {
			b := setupBatch(t, s)
			org, dest := b.l.orgID, b.l.dests[0]
			expired := `SELECT count(*) FROM deliveries d
				JOIN alert_groups g ON g.org_id = d.org_id AND g.id = d.alert_group_id
				WHERE d.org_id = $1 AND d.state <> 'pending' AND d.updated_at < $2
				  AND (d.lease_owner IS NULL OR d.lease_until <= $3) AND g.status = 'resolved' AND g.resolved_at < $2
				  AND NOT EXISTS (SELECT 1 FROM thread_replies r WHERE r.org_id = $1 AND r.delivery_id = d.id
				                  AND r.state IN ('collecting', 'pending'))`
			dbtest.DeletesBatchOnce(t, b.l.d.Pool, []string{"deliveries", "alert_groups", "thread_replies"},
				func() {
					for range 7 {
						b.deliveryRow(t, org, dest, b.summaryRow(t, org, "doomed", &b.old), "delivered", b.old)
					}
					// Kept: a pending delivery, one with a Thread reply still collecting, and one of a firing Alert
					// Group.
					b.deliveryRow(t, org, dest, b.summaryRow(t, org, "kept", &b.old), "pending", b.old)
					b.replyRow(t, org, b.deliveryRow(t, org, dest, b.summaryRow(t, org, "kept", &b.old), "delivered",
						b.old), "collecting", b.old)
					b.deliveryRow(t, org, dest, b.summaryRow(t, org, "kept", nil), "delivered", b.old)
					for range 3 {
						b.deliveryRow(t, b.other, b.otherDest, b.summaryRow(t, b.other, "other", &b.old), "delivered",
							b.old)
					}
				},
				func(q dbtest.Querier) int64 { return b.countOn(t, q, expired, org, b.cutoff, b.realNow) },
				func(q dbtest.Querier) int64 {
					return b.countOn(t, q, `SELECT count(*) FROM deliveries d JOIN alert_groups g
						ON g.id = d.alert_group_id WHERE d.org_id = $1 AND g.title = 'kept'`, org) +
						b.countOn(t, q, expired, b.other, b.cutoff, b.realNow)
				},
				func(ctx context.Context, q dbtest.Querier, batch int32) (int64, error) {
					return deliverydb.New(q).DeleteExpiredDeliveries(ctx, deliverydb.DeleteExpiredDeliveriesParams{
						OrgID: org, Cutoff: b.cutoff, RealNow: b.realNow, BatchSize: batch})
				})
		})

		t.Run("DeleteExpiredReplies", func(t *testing.T) {
			b := setupBatch(t, s)
			org := b.l.orgID
			var delivery int64
			expired := `SELECT count(*) FROM thread_replies WHERE org_id = $1
				AND state IN ('sent', 'dropped', 'not_delivered') AND created_at < $2`
			dbtest.DeletesBatchOnce(t, b.l.d.Pool, []string{"thread_replies"},
				func() {
					delivery = b.deliveryRow(t, org, b.l.dests[1], b.summaryRow(t, org, "replies", nil), "delivered",
						b.now)
					for range 7 {
						b.replyRow(t, org, delivery, "sent", b.old)
					}
					// Kept: replies sent after the cutoff, and one still pending.
					for range 2 {
						b.replyRow(t, org, delivery, "sent", b.recent)
					}
					b.replyRow(t, org, delivery, "pending", b.old)
					od := b.deliveryRow(t, b.other, b.otherDest, b.summaryRow(t, b.other, "other", nil), "delivered",
						b.now)
					for range 3 {
						b.replyRow(t, b.other, od, "sent", b.old)
					}
				},
				func(q dbtest.Querier) int64 { return b.countOn(t, q, expired, org, b.cutoff) },
				func(q dbtest.Querier) int64 {
					return b.countOn(t, q, `SELECT count(*) FROM thread_replies WHERE org_id = $1 AND delivery_id = $2
						AND (state = 'pending' OR created_at >= $3)`, org, delivery, b.cutoff) +
						b.countOn(t, q, expired, b.other, b.cutoff)
				},
				func(ctx context.Context, q dbtest.Querier, batch int32) (int64, error) {
					return deliverydb.New(q).DeleteExpiredReplies(ctx, deliverydb.DeleteExpiredRepliesParams{
						OrgID: org, Cutoff: b.cutoff, BatchSize: batch})
				})
		})

		t.Run("DeleteExpiredWebhookEvents", func(t *testing.T) {
			b := setupBatch(t, s)
			org, dest := b.l.orgID, b.l.dests[1]
			var group int64
			expired := `SELECT count(*) FROM webhook_events WHERE org_id = $1 AND state <> 'pending'
				AND created_at < $2`
			dbtest.DeletesBatchOnce(t, b.l.d.Pool, []string{"webhook_events"},
				func() {
					group = b.summaryRow(t, org, "events", nil)
					for seq := 1; seq <= 7; seq++ {
						b.eventRow(t, org, dest, group, seq, "delivered", b.old)
					}
					// Kept: events delivered or not delivered after the cutoff, and one still pending.
					b.eventRow(t, org, dest, group, 8, "delivered", b.recent)
					b.eventRow(t, org, dest, group, 9, "not_delivered", b.recent)
					b.eventRow(t, org, dest, group, 10, "pending", b.old)
					og := b.summaryRow(t, b.other, "other", nil)
					for seq := 1; seq <= 3; seq++ {
						b.eventRow(t, b.other, b.otherDest, og, seq, "delivered", b.old)
					}
				},
				func(q dbtest.Querier) int64 { return b.countOn(t, q, expired, org, b.cutoff) },
				func(q dbtest.Querier) int64 {
					return b.countOn(t, q, `SELECT count(*) FROM webhook_events WHERE org_id = $1 AND alert_group_id = $2
						AND (state = 'pending' OR created_at >= $3)`, org, group, b.cutoff) +
						b.countOn(t, q, expired, b.other, b.cutoff)
				},
				func(ctx context.Context, q dbtest.Querier, batch int32) (int64, error) {
					return deliverydb.New(q).DeleteExpiredWebhookEvents(ctx,
						deliverydb.DeleteExpiredWebhookEventsParams{OrgID: org, Cutoff: b.cutoff, BatchSize: batch})
				})
		})
	})
}
