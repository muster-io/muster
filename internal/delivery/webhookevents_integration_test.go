// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	deliverydb "github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/webhooks"
)

// eventsHook inserts an outgoing webhook Destination in the events mode on no Route, soft-deleted when deleted, and
// returns its id.
func (l *live) eventsHook(t *testing.T, publicID, name string, deleted bool) int64 {
	t.Helper()
	var id int64
	if err := l.d.Pool.QueryRow(t.Context(), `INSERT INTO destinations (org_id, public_id, type, name, webhook_mode,
		webhook_events_config, signing_secret_ciphertext, signing_secret_key_id, signing_secret_updated_at,
		mentions, limiter_limit, limiter_per_seconds, health, created_at, updated_at, deleted_at)
		VALUES ($1, $2, 'webhook', $3, 'events', '{"url":"http://127.0.0.1/","headers":[]}', '\x01', 'k1', $4, '{}',
		1000, 1, 'healthy', $4, $4, CASE WHEN $5 THEN $4::timestamptz END) RETURNING id`, l.orgID, publicID, name,
		l.business.Now(), deleted).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// groupID is the internal id of the Alert Group public.
func (l *live) groupID(t *testing.T, public string) int64 {
	t.Helper()
	return l.count(t, `SELECT id FROM alert_groups WHERE public_id = $1`, public)
}

// TestInsertWebhookEventOnPostgreSQL is InsertWebhookEvent as PostgreSQL runs it (C-15.FR-2, C-32.FR-13): an event
// for an events-mode Destination is queued; the same sequence again queues nothing; and nothing is queued for a
// soft-deleted Destination, as one whose deletion committed while a webhook step read it.
func TestInsertWebhookEventOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		l.fire(t, "ins", "ins/a")
		g := l.groupID(t, l.group(t, "ins"))
		ops := l.eventsHook(t, "DSAAAAAAAAAAWB", "ops-bot", false)
		gone := l.eventsHook(t, "DSAAAAAAAAAAGN", "gone-bot", true)
		q := deliverydb.New(l.d.Pool)
		insert := func(dest int64, seq int64, id string) {
			t.Helper()
			if err := q.InsertWebhookEvent(t.Context(), deliverydb.InsertWebhookEventParams{OrgID: l.orgID,
				DestinationID: dest, AlertGroupID: g, Sequence: seq, WebhookID: id, Event: "escalation_webhook",
				Now: l.business.Now(), Body: []byte(`{"version":1}`),
				ReceivedAt: pgtype.Timestamptz{}}); err != nil {
				t.Fatal(err)
			}
		}
		events := func(dest int64) int64 {
			return l.count(t, `SELECT count(*) FROM webhook_events WHERE destination_id = $1`, dest)
		}
		insert(ops, 7, "msg_first")
		if n := events(ops); n != 1 {
			t.Fatalf("%d events for ops-bot", n)
		}
		insert(ops, 7, "msg_again")
		if n := l.count(t, `SELECT count(*) FROM webhook_events WHERE destination_id = $1 AND webhook_id = 'msg_first'
			AND state = 'pending'`, ops); n != 1 || events(ops) != 1 {
			t.Errorf("the same sequence again: %d events", events(ops))
		}
		insert(gone, 7, "msg_gone")
		if n := events(gone); n != 0 {
			t.Errorf("%d events for a deleted destination", n)
		}
	})
}

// TestAttachWebhookEventsOnPostgreSQL is C-37.FR-15, C-37.AC-9 and C-15.FR-2 revised for L2 on PostgreSQL, with the
// bodies of internal/webhooks: an events-mode Destination of the Route receives each event of Attach and Detach one to
// one, Quiet, through webhook_events_event_v6_check — attached and alert_group_attached, status_followed of an
// Acknowledge of the main Alert Group, detached and alert_group_detached, and the status_followed of its resolve —
// and the alert_group of each body carries attached_to as the Alert Group is after the change: the main Alert Group
// with its number while attached, null on detached, on the resolve that ends the attachment, on the events of the main
// Alert Group and on every event of an Alert Group that was never attached.
func TestAttachWebhookEventsOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		hook := l.eventsHook(t, "DSAAAAAAAAAAWA", "events-bot", false)
		l.attach(t, hook)
		svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: delivery.NewStore(l.d.Pool, l.d.Pool),
			Business: l.business, Real: l.real, Log: l.logger, Renderer: delivery.MessageRenderer{Renderer: l.renderer},
			Bodies: webhooks.New(l.orgID, webhooks.Config{PublicURL: "http://localhost:8080"})})
		l.groups.SetRerender(svc.Enqueue)
		defer l.groups.SetRerender(l.svc.Enqueue)
		ivan := l.alice
		ivan.Permissions = append(slices.Clone(ivan.Permissions), groups.PermissionAttach)
		l.fire(t, "{}:{alertname=\"Main\"}", "Main")
		l.fire(t, "{}:{alertname=\"Kept\"}", "Kept")
		l.fire(t, "{}:{alertname=\"Gone\"}", "Gone")
		l.fire(t, "{}:{alertname=\"Alone\"}", "Alone")
		if n := l.count(t, `SELECT count(*) FROM alert_groups WHERE title IN ('Main', 'Kept', 'Gone', 'Alone')`); n != 4 {
			var failed string
			_ = l.d.Pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(processing_error, '; '), '')
				FROM stored_snapshots WHERE state = 'failed'`).Scan(&failed)
			t.Fatalf("%d alert groups; failed snapshots: %s; log:\n%s", n, failed, l.log)
		}
		main, kept, gone, alone := l.group(t, "Main"), l.group(t, "Kept"), l.group(t, "Gone"), l.group(t, "Alone")
		ctx := t.Context()
		for _, g := range []string{kept, gone} {
			if _, err := l.groups.Attach(ctx, ivan, g, main); err != nil {
				t.Fatal(err)
			}
		}
		l.ack(t, main)
		if _, err := l.groups.Detach(ctx, ivan, gone); err != nil {
			t.Fatal(err)
		}
		l.resolve(t, main)
		var mainNumber int64
		if err := l.d.Pool.QueryRow(ctx, `SELECT number FROM alert_groups WHERE public_id = $1`, main).Scan(
			&mainNumber); err != nil {
			t.Fatal(err)
		}
		ref := fmt.Sprintf(`{"id": %q, "number": %d}`, main, mainNumber)
		type sent struct{ event, notify, attachedTo string }
		read := func(g string) []sent {
			t.Helper()
			rows, err := l.d.Pool.Query(ctx, `SELECT w.event, w.notify::text,
				coalesce((w.body -> 'alert_group' -> 'attached_to')::text, 'missing')
				FROM webhook_events w JOIN alert_groups g ON g.id = w.alert_group_id
				WHERE w.destination_id = $1 AND g.public_id = $2 ORDER BY w.sequence`, hook, g)
			if err != nil {
				t.Fatal(err)
			}
			out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sent, error) {
				var s sent
				err := r.Scan(&s.event, &s.notify, &s.attachedTo)
				return s, err
			})
			if err != nil {
				t.Fatal(err)
			}
			return out
		}
		for g, want := range map[string][]sent{
			main: {{"created", "true", "null"}, {"alert_group_attached", "false", "null"},
				{"alert_group_attached", "false", "null"}, {"acknowledged", "false", "null"},
				{"alert_group_detached", "false", "null"}, {"resolved", "false", "null"}},
			kept: {{"created", "true", "null"}, {"attached", "false", ref}, {"status_followed", "false", ref},
				{"status_followed", "false", "null"}},
			gone: {{"created", "true", "null"}, {"attached", "false", ref}, {"status_followed", "false", ref},
				{"detached", "false", "null"}},
			alone: {{"created", "true", "null"}},
		} {
			if got := read(g); !slices.Equal(got, want) {
				t.Errorf("%s\n got %v\nwant %v", g, got, want)
			}
		}
		if n := l.count(t, `SELECT count(*) FROM webhook_events w JOIN alert_groups g ON g.id = w.alert_group_id
			WHERE w.destination_id = $1 AND g.public_id = $2 AND w.event = 'status_followed'
			AND w.body -> 'alert_group' ->> 'status' = 'resolved'
			AND w.body -> 'alert_group' -> 'attached_to' = 'null'::jsonb`, hook, kept); n != 1 {
			t.Errorf("%d status_followed of the resolve with attached_to null", n)
		}
	})
}

// TestCreatedEventDeliveredAtOnPostgreSQL is GetCreatedEventDeliveredAt as PostgreSQL runs it (C-17.FR-1, C-34.FR-12,
// FR-18): the delivered created event of an Alert Group in an events-mode Destination is its first Publication there,
// read with when it was delivered; once a maintenance_started event of the Alert Group is in that Destination it is
// none, whether the Alert Group was created kept back or a window started before its created event, rendered not kept
// back, was delivered, so that the first event delivered after the release is the Publication, at its own time; a
// maintenance_started in another Destination changes nothing; a created event not delivered is none either.
func TestCreatedEventDeliveredAtOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		l.fire(t, "cre", "cre/a")
		g := l.groupID(t, l.group(t, "cre"))
		q := deliverydb.New(l.d.Pool)
		insert := func(dest, seq int64, id, event, body string, delivered bool) {
			t.Helper()
			if err := q.InsertWebhookEvent(t.Context(), deliverydb.InsertWebhookEventParams{OrgID: l.orgID,
				DestinationID: dest, AlertGroupID: g, Sequence: seq, WebhookID: id, Event: event,
				Now: l.business.Now(), Body: []byte(body)}); err != nil {
				t.Fatal(err)
			}
			if delivered {
				if _, err := l.d.Pool.Exec(t.Context(), `UPDATE webhook_events SET state = 'delivered', delivered_at = $2
					WHERE webhook_id = $1`, id, l.business.Now()); err != nil {
					t.Fatal(err)
				}
			}
		}
		const notKept, kept = `{"version":1,"alert_group":{"kept_back":false}}`,
			`{"version":1,"alert_group":{"kept_back":true}}`
		read := func(dest int64) (bool, error) {
			_, err := q.GetCreatedEventDeliveredAt(t.Context(), deliverydb.GetCreatedEventDeliveredAtParams{
				OrgID: l.orgID, DestinationID: dest, AlertGroupID: g})
			if errors.Is(err, pgx.ErrNoRows) {
				return false, nil
			}
			return err == nil, err
		}
		plain, createdKept, startedBefore, pending, other := l.eventsHook(t, "DSAAAAAAAAAAPA", "plain", false),
			l.eventsHook(t, "DSAAAAAAAAAAKB", "created-kept", false),
			l.eventsHook(t, "DSAAAAAAAAAAWS", "started-before", false),
			l.eventsHook(t, "DSAAAAAAAAAAPN", "pending", false), l.eventsHook(t, "DSAAAAAAAAAAXD", "other", false)
		insert(plain, 1, "msg_plain", "created", notKept, true)
		insert(createdKept, 1, "msg_created_kept", "created", kept, true)
		insert(createdKept, 2, "msg_created_kept_ms", "maintenance_started", kept, true)
		// Created not kept back; the window started while its created event waited, delivered then.
		insert(startedBefore, 1, "msg_started_before", "created", notKept, true)
		insert(startedBefore, 2, "msg_started_before_ms", "maintenance_started", kept, true)
		insert(pending, 1, "msg_pending", "created", notKept, false)
		insert(other, 2, "msg_other_ms", "maintenance_started", kept, false)
		for _, c := range []struct {
			name string
			dest int64
			want bool
		}{
			{"delivered", plain, true},
			{"created kept back", createdKept, false},
			{"kept back before its created event was delivered", startedBefore, false},
			{"not delivered", pending, false},
			{"only a maintenance_started", other, false},
		} {
			if got, err := read(c.dest); err != nil || got != c.want {
				t.Errorf("%s: a publication %v, %v", c.name, got, err)
			}
		}
	})
}
