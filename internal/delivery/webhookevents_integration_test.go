// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	deliverydb "github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/teams"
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

// webhookDelivery renders the outgoing webhook events of the dispatcher with their real bodies.
func (l *live) webhookDelivery(t *testing.T) *delivery.Service {
	t.Helper()
	svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: delivery.NewStore(l.d.Pool, l.d.Pool),
		Business: l.business, Real: l.real, Log: l.logger, Renderer: delivery.MessageRenderer{Renderer: l.renderer},
		Bodies: webhooks.New(l.orgID, webhooks.Config{PublicURL: "http://localhost:8080"})})
	l.groups.SetRerender(svc.Enqueue)
	t.Cleanup(func() { l.groups.SetRerender(l.svc.Enqueue) })
	return svc
}

// TestWebhookReachOnPostgreSQL is C-26.FR-4 and C-15.FR-2. A webhook reached below critical still receives
// attached after a rise and retention of every delivered event. A webhook reached by a step alone receives none.
func TestWebhookReachOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		hook := l.eventsHook(t, "DSAAAAAAAAAAWA", "below-critical", false)
		step := l.eventsHook(t, "DSAAAAAAAAAAWB", "step", false)
		l.attach(t, l.dests[0], hook)
		l.exec(t, `UPDATE route_destinations SET severity_condition = 'below_critical' WHERE destination_id = $1`, hook)
		l.exec(t, `UPDATE organizations SET retention_alert_details_days = 1 WHERE id = $1`, l.orgID)
		svc := l.webhookDelivery(t)
		l.a.Events = &fakeSender{}
		warning := alert{name: "Reach/a", team: "db", severity: "warning"}
		l.fireAlerts(t, "reach", warning)
		l.round(t, l.a)
		public := l.group(t, "Reach")
		g := l.groupID(t, public)
		l.fireAlerts(t, "reach", warning, alert{name: "Reach/b", team: "db", severity: "critical"})
		if err := deliverydb.New(l.d.Pool).InsertWebhookEvent(ctx, deliverydb.InsertWebhookEventParams{OrgID: l.orgID,
			DestinationID: step, AlertGroupID: g, Sequence: 4, WebhookID: "msg_step", Event: "escalation_webhook",
			Now: l.business.Now(), Body: []byte(`{"version":1}`)}); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			l.round(t, l.a)
		}
		if n := l.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2
			AND event IN ('created','urgency_raised') AND state = 'delivered'`, g, hook); n != 2 {
			t.Fatalf("delivered %d of created and urgency_raised", n)
		}
		events := func() int64 {
			return l.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1`, g)
		}
		before := events()
		l.business.Advance(25 * time.Hour)
		// A concurrent deletion of the summary locks it first. Skip its events until the lock is released.
		if err := pgxTx(t, l, func(tx groups.DBTX) error {
			if _, err := tx.Exec(ctx, `SELECT id FROM alert_groups WHERE id = $1 FOR UPDATE`, g); err != nil {
				return err
			}
			n, err := svc.PruneWebhookEvents(ctx, l.business.Now())
			if n != 0 {
				t.Errorf("pruned %d under the summary lock", n)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if n, err := svc.PruneWebhookEvents(ctx, l.business.Now()); err != nil || n != before || events() != 0 {
			t.Fatalf("pruned %d of %d, %v", n, before, err)
		}
		if n := l.count(t, `SELECT count(*) FROM webhook_reach WHERE alert_group_id = $1`, g); n != 1 {
			t.Fatalf("kept %d destinations", n)
		}
		l.fireAlerts(t, "main", alert{name: "Main/a", team: "db", severity: "critical"})
		main := l.group(t, "Main")
		ivan := l.alice
		ivan.Permissions = append(slices.Clone(ivan.Permissions), groups.PermissionAttach)
		if _, err := l.groups.Attach(ctx, ivan, public, main); err != nil {
			t.Fatal(err)
		}
		if n := l.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2
			AND event = 'attached' AND body -> 'alert_group' -> 'attached_to' ->> 'id' = $3`, g, hook, main); n != 1 ||
			events() != 1 {
			t.Errorf("attached to the webhook below critical %d, total events %d", n, events())
		}
		// The cascade of the new event must not recreate the reach of a deleted Alert Group.
		l.exec(t, `DELETE FROM alert_groups WHERE id = $1`, g)
		if n := l.count(t, `SELECT count(*) FROM webhook_reach WHERE alert_group_id = $1`, g); n != 0 || events() != 0 {
			t.Errorf("after the cascade: %d destinations, %d events", n, events())
		}
	})
}

// TestWebhookMembershipOnPostgreSQL exercises the Route hook, the move and the dispatcher's event queue
// in one history. An earlier membership can still have pending events, or only the pair kept by retention.
func TestWebhookMembershipOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		svc := l.webhookDelivery(t)
		l.a.Events, l.a.Published = &fakeSender{}, l.groups.MarkPublished
		const messenger, hook = "DSAAAAAAAAAAA1", "DSAAAAAAAAAAWA"
		old := l.eventsHook(t, hook, "original", false)
		next := l.eventsHook(t, "DSAAAAAAAAAAWB", "default", false)
		l.exec(t, `INSERT INTO route_destinations (route_id, destination_id, org_id, added_at)
			VALUES ($1, $2, $3, $4)`, l.defaultID, next, l.orgID, l.business.Now())
		l.exec(t, `UPDATE organizations SET retention_alert_details_days = 1 WHERE id = $1`, l.orgID)
		_, source := l.newRoute(t, "members", 1_000_000, messenger)
		l.fireAlerts(t, "member", alert{name: "Member/a", team: "members"})
		l.fire(t, "main", "Main/a")
		l.round(t, l.a)
		public, main := l.group(t, "Member"), l.group(t, "Main")
		id := l.groupID(t, public)
		user := l.alice
		user.Permissions = append(slices.Clone(user.Permissions), groups.PermissionAttach, groups.PermissionNote)
		count := func(dest int64) int64 {
			return l.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2`,
				id, dest)
		}
		// The newly named webhook gets no synthetic event. Attach is its first event.
		l.routeEdit(t, source, messenger, hook)
		if n := count(old); n != 0 {
			t.Fatalf("adding the Destination queued %d events", n)
		}
		if _, err := l.groups.Attach(ctx, user, public, main); err != nil {
			t.Fatal(err)
		}
		if _, err := l.groups.Detach(ctx, user, public); err != nil {
			t.Fatal(err)
		}
		l.routeEdit(t, source, messenger)
		if _, err := l.groups.AddNote(ctx, user, public, "after removal"); err != nil {
			t.Fatal(err)
		}
		if n := l.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2
			AND event IN ('attached', 'detached') AND state = 'pending'`, id, old); n != 2 || count(old) != 2 {
			t.Fatalf("after removal: %d pending of %d events", n, count(old))
		}
		for range 2 {
			l.round(t, l.a)
		}
		l.business.Advance(25 * time.Hour)
		if n, err := svc.PruneWebhookEvents(ctx, l.business.Now()); err != nil || n != 2 || count(old) != 0 {
			t.Fatalf("pruned %d, left %d, %v", n, count(old), err)
		}
		if n := l.count(t, `SELECT count(*) FROM webhook_reach WHERE alert_group_id = $1 AND destination_id = $2
			AND NOT active`, id, old); n != 1 {
			t.Fatalf("retention cleared the removal: %d inactive pairs", n)
		}
		// Name it again, then move the Alert Group. Only the Default route receives the move and Attach.
		l.routeEdit(t, source, messenger, hook)
		if _, err := l.groups.AddNote(ctx, user, public, "before the move"); err != nil {
			t.Fatal(err)
		}
		l.round(t, l.a)
		l.business.Advance(25 * time.Hour)
		if n, err := svc.PruneWebhookEvents(ctx, l.business.Now()); err != nil || n != 1 || count(old) != 0 {
			t.Fatalf("pruned %d after adding the Destination again, left %d, %v", n, count(old), err)
		}
		if n, err := l.groups.MoveOpenAlertGroups(ctx, groups.Requester{Actor: audit.System,
			Transport: audit.TransportSystem}, source); err != nil || n != 1 {
			t.Fatalf("moved %d: %v", n, err)
		}
		if _, err := l.groups.Attach(ctx, user, public, main); err != nil {
			t.Fatal(err)
		}
		if n := l.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2
			AND event IN ('moved_to_default_route', 'attached')`, id, next); n != 2 || count(old) != 0 {
			t.Errorf("move and Attach: %d for the Default route, %d for the old Route", n, count(old))
		}
	})
}

func (tl *teamLive) saveEntries(t *testing.T, entries ...teams.DestinationEntry) {
	t.Helper()
	if _, err := tl.teams.Update(t.Context(), teamSystem, tl.team.PublicID, nil, teams.Input{
		Name: tl.team.Name, Slug: tl.team.Slug, DestinationEntries: &entries}); err != nil {
		t.Fatal(err)
	}
}

// TestTeamWebhookSaveOnPostgreSQL is C-15.FR-2 and C-26.FR-6. A Command committed between
// the save and its worker must reach the new webhook once, even as Root messages wait for the worker.
func TestTeamWebhookSaveOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		tl := setupTeamLive(t, s)
		tl.webhookDelivery(t)
		const hook = "DSAAAAAAAAAAWA"
		dest := tl.eventsHook(t, hook, "before the worker", false)
		tl.fireAlerts(t, "tl", alert{name: "TL1/a", team: "db", severity: "warning"})
		tl.fire(t, "main", "Main/a")
		tl.round(t, tl.a)
		public, main := tl.group(t, "TL1"), tl.group(t, "Main")
		id := tl.groupID(t, public)
		if tl.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND severity_level = 'warning'
			AND first_published_at IS NOT NULL`, id) != 1 {
			t.Fatal("the warning Alert Group was not published")
		}
		user := tl.alice
		user.Permissions = append(slices.Clone(user.Permissions), groups.PermissionAttach, groups.PermissionNote)
		tl.saveEntries(t, teams.DestinationEntry{DestinationID: hook, Condition: teams.ConditionBelowCritical}, secondEntry())
		count := func() int64 {
			return tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2`,
				id, dest)
		}
		if count() != 0 || tl.count(t, `SELECT count(*) FROM deliveries WHERE alert_group_id = $1`, id) != 1 {
			t.Fatal("saving the Team created an event or published the second Root message")
		}
		if _, err := tl.groups.Attach(t.Context(), user, public, main); err != nil {
			t.Fatal(err)
		}
		if count() != 1 || tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1
			AND destination_id = $2 AND event = 'attached' AND body -> 'alert_group' -> 'attached_to' ->> 'id' = $3`,
			id, dest, main) != 1 {
			t.Fatal("the webhook missed Attach before the worker")
		}
		tl.drainUpdates(t)
		if r := tl.row(t, public, tl.dests[1]); r.loud || r.state != "pending" || count() != 1 {
			t.Fatalf("after the worker: delivery %+v, events %d", r, count())
		}
		// Neither the old event nor a pending worker can restore membership on an unmatched return.
		tl.saveEntries(t, secondEntry())
		tl.saveEntries(t, secondEntry(), teams.DestinationEntry{DestinationID: hook, Condition: teams.ConditionCritical})
		if _, err := tl.groups.Detach(t.Context(), user, public); err != nil {
			t.Fatal(err)
		}
		tl.drainUpdates(t)
		if _, err := tl.groups.AddNote(t.Context(), user, public, "after the worker"); err != nil {
			t.Fatal(err)
		}
		if count() != 1 {
			t.Errorf("the webhook received %d events after removal", count()-1)
		}
	})
}

// The recorder handles the template requests while the event sender records lifecycle events independently.
func (l *live) templateHook(t *testing.T, dest int64, mode string) {
	t.Helper()
	l.exec(t, `UPDATE destinations SET webhook_mode = $2, webhook_template_config =
		'{"create":{"method":"POST","url":"http://127.0.0.1/m","headers":[],"extract":[]},
		"update":{"method":"PUT","url":"http://127.0.0.1/m/{{ .AlertGroup.Status }}","headers":[],"extract":[]}}'
		WHERE id = $1`, dest, mode)
	l.a.Adapters[delivery.TypeWebhook] = l.rec
	l.a.Events = &fakeSender{}
}

// Resolve takes the Alert Group out of the Team worker's walk. The last entry was removed while
// it was still open, so its published Root message must get exactly one final edit (C-26.FR-6).
func TestTeamWebhookResolveBeforeWorkerOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		tl := setupTeamLive(t, s)
		tl.webhookDelivery(t)
		const hook = "DSAAAAAAAAAAWA"
		dest := tl.eventsHook(t, hook, "removed before Resolve", false)
		tl.templateHook(t, dest, "both")
		tl.saveEntries(t, teams.DestinationEntry{DestinationID: hook})
		tl.drainUpdates(t)
		public := tl.published(t)
		id := tl.groupID(t, public)
		if r := tl.row(t, public, dest); r.state != "delivered" {
			t.Fatalf("before removal: %+v", r)
		}
		events := func() int64 {
			return tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2`,
				id, dest)
		}
		before := events()
		tl.saveEntries(t)
		tl.resolve(t, public)
		if r := tl.row(t, public, dest); r.state != "pending" || !r.retire {
			t.Fatalf("Resolve left the delivery %+v", r)
		}
		tl.drainUpdates(t)
		tl.round(t, tl.a)
		calls := to(tl.rec.Calls(), hook)
		if methods(calls) != "publish,update" || calls[1].Webhook == nil || calls[1].Webhook.Final != finalLink(public) ||
			calls[1].Loudness != groups.Quiet || tl.state(t, public, dest) != "retired" {
			t.Errorf("expected a single Quiet final edit, got %s, state %s", methods(calls), tl.state(t, public, dest))
		}
		if before == 0 || events() != before {
			t.Errorf("events before removal %d, after Resolve %d", before, events())
		}
	})
}

// A team_destinations change saved before the schema upgrade has no webhook_reach rows. With no change of
// Severity, the new worker must still publish the matching entries Quietly and keep sending events.
func TestTeamWebhookUpgradeOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		tl := setupTeamLive(t, s)
		tl.webhookDelivery(t)
		const critical, below = "DSAAAAAAAAAAWA", "DSAAAAAAAAAAWB"
		high := tl.eventsHook(t, critical, "critical", false)
		low := tl.eventsHook(t, below, "below critical", false)
		tl.templateHook(t, high, "both")
		tl.templateHook(t, low, "both")
		tl.fireAlerts(t, "tl", alert{name: "TL1/a", team: "db", severity: "critical"},
			alert{name: "TL2/a", team: "db", severity: "warning"})
		tl.fire(t, "main", "Main/a")
		tl.round(t, tl.a)
		tl.saveEntries(t, teams.DestinationEntry{DestinationID: critical, Condition: teams.ConditionCritical},
			teams.DestinationEntry{DestinationID: below, Condition: teams.ConditionBelowCritical})
		if tl.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'team_destinations'
			AND webhook_reach_checked`) != 2 || tl.count(t, `SELECT count(*) FROM team_destinations
			WHERE team_id = $1 AND webhook_reach_checked`, tl.team.ID) != 2 {
			t.Fatal("the save did not mark both checks")
		}
		tl.exec(t, `DELETE FROM webhook_reach WHERE destination_id IN ($1, $2)`, high, low)
		tl.exec(t, `UPDATE open_group_updates SET webhook_reach_checked = false WHERE kind = 'team_destinations'`)
		tl.exec(t, `UPDATE team_destinations SET webhook_reach_checked = NULL WHERE team_id = $1`, tl.team.ID)
		tl.drainUpdates(t)
		user := tl.alice
		user.Permissions = append(slices.Clone(user.Permissions), groups.PermissionAttach)
		for name, dest := range map[string]int64{"TL1": high, "TL2": low} {
			public := tl.group(t, name)
			id := tl.groupID(t, public)
			if r := tl.row(t, public, dest); r.state != "pending" || r.loud ||
				tl.count(t, `SELECT count(*) FROM deliveries WHERE alert_group_id = $1`, id) != 2 {
				t.Fatalf("%s after the worker: %+v", name, r)
			}
			if _, err := tl.groups.Attach(t.Context(), user, public, tl.group(t, "Main")); err != nil {
				t.Fatal(err)
			}
			if tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1`, id) != 1 ||
				tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2
					AND event = 'attached'`, id, dest) != 1 {
				t.Errorf("%s did not send Attach to just its matching webhook", name)
			}
		}
		tl.round(t, tl.a)
		for _, hook := range []string{critical, below} {
			if calls := to(tl.rec.Calls(), hook); methods(calls) != "publish" || calls[0].Loudness != groups.Quiet {
				t.Errorf("after upgrade: %s got %s", hook, methods(calls))
			}
		}
	})
}

// A save by 0.2.3 reuses the unclaimed updates of a newer replica without changing their flags.
// Both entries are checked at the save. A later fall adds neither webhook (C-26.FR-4, FR-6).
func TestTeamWebhookLegacySaveOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		tl := setupTeamLive(t, s)
		tl.webhookDelivery(t)
		const changed, readded = "DSAAAAAAAAAAWA", "DSAAAAAAAAAAWB"
		first := tl.eventsHook(t, changed, "condition changed", false)
		second := tl.eventsHook(t, readded, "re-added", false)
		tl.templateHook(t, first, "both")
		tl.templateHook(t, second, "both")
		critical := teams.DestinationEntry{DestinationID: changed, Condition: teams.ConditionCritical}
		tl.saveEntries(t, critical)
		tl.fireAlerts(t, "tl", alert{name: "TL1/a", team: "db", severity: "warning"})
		warning2 := alert{name: "TL2/a", team: "db", severity: "warning"}
		tl.fireAlerts(t, "tl2", warning2, alert{name: "TL2/b", team: "db", severity: "critical"})
		tl.fire(t, "main", "Main/a")
		tl.round(t, tl.a)
		public, main := tl.group(t, "TL1"), tl.group(t, "Main")
		id := tl.groupID(t, public)
		before := tl.group(t, "TL2")
		if tl.state(t, before, first) != "delivered" {
			t.Fatal("TL2 did not reach the first webhook while critical")
		}
		tl.saveEntries(t, critical, teams.DestinationEntry{DestinationID: readded})
		tl.saveEntries(t, critical)
		if tl.count(t, `SELECT count(*) FROM webhook_reach WHERE alert_group_id = $1
			AND destination_id = $2 AND NOT active`, id, second) != 1 ||
			tl.count(t, `SELECT count(*) FROM team_destinations WHERE team_id = $1 AND destination_id = $2
				AND webhook_reach_checked`, tl.team.ID, first) != 1 {
			t.Fatal("expected the first condition still checked and the second webhook removed")
		}
		// UpsertTeamDestinations on 0.2.3 writes only the condition on conflict.
		tl.exec(t, `INSERT INTO team_destinations (org_id, team_id, destination_id, severity_condition, added_at)
			VALUES ($1, $2, $3, 'below_critical', $5), ($1, $2, $4, 'below_critical', $5)
			ON CONFLICT (team_id, destination_id) DO UPDATE SET severity_condition = excluded.severity_condition`,
			tl.orgID, tl.team.ID, first, second, tl.business.Now())
		if tl.count(t, `SELECT count(*) FROM team_destinations WHERE team_id = $1
			AND webhook_reach_checked`, tl.team.ID) != 2 ||
			tl.count(t, `SELECT count(*) FROM webhook_reach WHERE alert_group_id = $1
				AND destination_id IN ($2, $3) AND active`, id, first, second) != 2 ||
			tl.count(t, `SELECT count(*) FROM open_group_updates WHERE team_id = $1 AND destination_id IN ($2, $3)
				AND kind = 'team_destinations' AND webhook_reach_checked AND leased_by IS NULL`,
				tl.team.ID, first, second) != 2 {
			t.Fatal("the earlier replica's save did not check both entries for TL1 with the updates still pending")
		}

		// TL3 opens after the save. Both critical Alerts are Gone before the worker runs.
		warning3 := alert{name: "TL3/a", team: "db", severity: "warning"}
		tl.fireAlerts(t, "tl3", warning3, alert{name: "TL3/b", team: "db", severity: "critical"})
		after := tl.group(t, "TL3")
		oldID, newID := tl.groupID(t, before), tl.groupID(t, after)
		if tl.count(t, `SELECT count(*) FROM alert_groups WHERE id IN ($1, $2) AND severity_level = 'critical'`,
			oldID, newID) != 2 {
			t.Fatal("expected TL2 and TL3 to be critical")
		}
		for _, elapsed := range []time.Duration{time.Minute, 5 * time.Minute} {
			tl.business.Advance(elapsed)
			tl.fireAlerts(t, "tl2", warning2)
			tl.fireAlerts(t, "tl3", warning3)
		}
		if tl.count(t, `SELECT count(*) FROM alert_groups WHERE id IN ($1, $2) AND severity_level = 'warning'`,
			oldID, newID) != 2 {
			t.Fatal("the Severity levels of TL2 and TL3 did not fall")
		}
		tl.drainUpdates(t)
		tl.ack(t, before)
		tl.ack(t, after)
		for _, pair := range [][2]int64{{oldID, second}, {newID, first}, {newID, second}} {
			if tl.count(t, `SELECT count(*) FROM deliveries WHERE alert_group_id = $1 AND destination_id = $2`,
				pair[0], pair[1]) != 0 ||
				tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2`,
					pair[0], pair[1]) != 0 {
				t.Errorf("the fall added webhook %d to Alert Group %d", pair[1], pair[0])
			}
		}
		if tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2
			AND event = 'acknowledged'`, oldID, first) != 1 {
			t.Error("TL2 lost the first webhook after the condition changed")
		}
		if tl.count(t, `SELECT count(*) FROM deliveries WHERE alert_group_id = $1 AND destination_id IN ($2, $3)
			AND state = 'pending' AND NOT publication_loud`, id, first, second) != 2 {
			t.Fatal("the worker did not queue both Quiet Publications")
		}
		user := tl.alice
		user.Permissions = append(slices.Clone(user.Permissions), groups.PermissionAttach)
		if _, err := tl.groups.Attach(t.Context(), user, public, main); err != nil {
			t.Fatal(err)
		}
		tl.round(t, tl.a)
		for hook, dest := range map[string]int64{changed: first, readded: second} {
			calls := slices.DeleteFunc(to(tl.rec.Calls(), hook), func(c deliverytest.Call) bool {
				return c.Links.AlertGroup != id
			})
			if methods(calls) != "publish" || calls[0].Loudness != groups.Quiet {
				t.Errorf("after the earlier save: %s got %s", hook, methods(calls))
			}
			if tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2
				AND event = 'attached' AND body -> 'alert_group' -> 'attached_to' ->> 'id' = $3`, id, dest, main) != 1 {
				t.Errorf("%s missed Attach after the earlier save", hook)
			}
		}
	})
}

// A rise on 0.2.3 can reach a webhook that was removed and added back for critical only.
// The next replica must keep sending events and updating its Root message (C-26.FR-4, C-15.FR-2).
func TestTeamWebhookLegacyRiseOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		tl := setupTeamLive(t, s)
		tl.webhookDelivery(t)
		const events, both, route, removed = "DSAAAAAAAAAAWA", "DSAAAAAAAAAAWB", "DSAAAAAAAAAAWC", "DSAAAAAAAAAAWD"
		hooks := make(map[string]int64)
		var entries []teams.DestinationEntry
		for _, hook := range []string{events, both, route, removed} {
			hooks[hook] = tl.eventsHook(t, hook, hook, false)
			entries = append(entries, teams.DestinationEntry{DestinationID: hook})
		}
		tl.templateHook(t, hooks[both], "both")
		tl.saveEntries(t, entries...)
		warning := alert{name: "TL1/a", team: "db", severity: "warning"}
		tl.fireAlerts(t, "tl", warning)
		tl.fire(t, "main", "Main/a")
		tl.round(t, tl.a)
		public, main := tl.group(t, "TL1"), tl.group(t, "Main")
		id := tl.groupID(t, public)
		tl.saveEntries(t)
		critical := func(hook string) teams.DestinationEntry {
			return teams.DestinationEntry{DestinationID: hook, Condition: teams.ConditionCritical}
		}
		tl.saveEntries(t, critical(events), critical(both), critical(removed))
		tl.exec(t, `INSERT INTO route_destinations (org_id, route_id, destination_id, severity_condition, added_at)
			VALUES ($1, $2, $3, 'critical', $4)`, tl.orgID, tl.routeID, hooks[route], tl.business.Now())
		if n := tl.count(t, `SELECT count(*) FROM webhook_reach WHERE alert_group_id = $1 AND NOT active`, id); n != 4 {
			t.Fatalf("expected four inactive webhooks while warning, got %d", n)
		}

		// Replay the rise outside the dispatcher's transaction. The earlier replica queues the
		// same events without changing the inactive pairs. One entry has since been removed.
		tl.fireAlerts(t, "tl", warning, alert{name: "TL1/b", team: "db", severity: "critical"})
		tl.saveEntries(t, critical(events), critical(both))
		tl.exec(t, `UPDATE webhook_reach SET active = false WHERE alert_group_id = $1`, id)
		tl.exec(t, `WITH saved AS (
			DELETE FROM webhook_events WHERE alert_group_id = $1 AND event = 'urgency_raised' RETURNING *
		) INSERT INTO webhook_events OVERRIDING USER VALUE SELECT * FROM saved`, id)
		if tl.count(t, `SELECT count(*) FROM webhook_reach h JOIN webhook_events e USING (org_id, alert_group_id, destination_id)
			WHERE h.alert_group_id = $1 AND h.destination_id = $2 AND NOT h.active AND e.event = 'urgency_raised'`,
			id, hooks[removed]) != 1 {
			t.Fatal("expected the removed webhook to remain inactive despite its queued rise")
		}
		tl.ack(t, public)
		user := tl.alice
		user.Permissions = append(slices.Clone(user.Permissions), groups.PermissionAttach)
		if _, err := tl.groups.Attach(t.Context(), user, public, main); err != nil {
			t.Fatal(err)
		}
		tl.resolve(t, main)
		tl.drainUpdates(t)
		for range tl.count(t, `SELECT event_seq FROM alert_groups WHERE id = $1`, id) {
			tl.round(t, tl.a)
		}
		for _, hook := range []string{events, both, route} {
			if n := tl.count(t, `SELECT count(DISTINCT event) FROM webhook_events WHERE alert_group_id = $1
				AND destination_id = $2 AND event IN ('urgency_raised', 'acknowledged', 'attached')
				AND state = 'delivered'`, id, hooks[hook]); n != 3 {
				t.Errorf("%s delivered %d of the rise, Acknowledge and Attach", hook, n)
			}
		}
		if r := tl.row(t, public, hooks[both]); r.state != "delivered" || r.retire {
			t.Errorf("Resolve retired the reached webhook: %+v", r)
		}
	})
}

// A Route edit on 0.2.3 can remove the last entry of a reached webhook and add it back
// under an unmet condition. A second webhook still named by a Team keeps receiving events.
func TestLegacyRouteWebhookOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		tl := setupTeamLive(t, s)
		tl.webhookDelivery(t)
		tl.a.Events = &fakeSender{}
		const shared = "DSAAAAAAAAAAWB"
		route := tl.eventsHook(t, "DSAAAAAAAAAAWA", "Route only", false)
		team := tl.eventsHook(t, shared, "Route and Team", false)
		tl.attach(t, tl.dests[0], route, team)
		tl.saveEntries(t, teams.DestinationEntry{DestinationID: shared, Condition: teams.ConditionBelowCritical})
		tl.fireAlerts(t, "tl", alert{name: "TL1/a", team: "db", severity: "critical"})
		tl.fire(t, "main", "Main/a")
		tl.round(t, tl.a)
		public, main := tl.group(t, "TL1"), tl.group(t, "Main")
		id := tl.groupID(t, public)
		tl.exec(t, `DELETE FROM webhook_events WHERE org_id = $1 AND alert_group_id = $2 AND state = 'delivered'`,
			tl.orgID, id)
		if tl.count(t, `SELECT count(*) FROM webhook_reach WHERE org_id = $1 AND alert_group_id = $2 AND active`,
			tl.orgID, id) != 2 {
			t.Fatal("expected both webhooks to remain active after pruning")
		}

		// Two separate saves by the earlier replica, without the new Route membership hook.
		tl.exec(t, `DELETE FROM route_destinations WHERE org_id = $1 AND route_id = $2 AND destination_id IN ($3, $4)`,
			tl.orgID, tl.routeID, route, team)
		tl.exec(t, `INSERT INTO route_destinations (org_id, route_id, destination_id, severity_condition, added_at)
			VALUES ($1, $2, $3, 'below_critical', $4)`, tl.orgID, tl.routeID, route, tl.business.Now())
		tl.ack(t, public)
		user := tl.alice
		user.Permissions = append(slices.Clone(user.Permissions), groups.PermissionAttach)
		if _, err := tl.groups.Attach(t.Context(), user, public, main); err != nil {
			t.Fatal(err)
		}
		events := func(dest int64, event string) int64 {
			return tl.count(t, `SELECT count(*) FROM webhook_events WHERE org_id = $1 AND alert_group_id = $2
				AND destination_id = $3 AND event = $4`, tl.orgID, id, dest, event)
		}
		for _, event := range []string{"acknowledged", "attached"} {
			if a, b := events(route, event), events(team, event); a != 0 || b != 1 {
				t.Errorf("%s after the Route edits: Route only %d, still on the Team %d", event, a, b)
			}
		}
		tl.exec(t, `UPDATE route_destinations SET severity_condition = 'critical'
			WHERE org_id = $1 AND route_id = $2 AND destination_id = $3`, tl.orgID, tl.routeID, route)
		if _, err := tl.groups.Detach(t.Context(), user, public); err != nil {
			t.Fatal(err)
		}
		if events(route, "detached") != 1 {
			t.Error("the Route webhook missed Detach after its condition matched again")
		}
	})
}

// On 0.2.3 a Team can restore a removed webhook when the Route starts delivering to Teams
// or when the Team joins an Alert Group without a rise (C-26.FR-4, C-26.FR-6).
func TestLegacyTeamMembershipOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		ctx := t.Context()
		tl := setupTeamLive(t, s)
		tl.webhookDelivery(t)
		tl.a.Events = &fakeSender{}
		const toggle = `UPDATE routes SET deliver_to_teams = $3 WHERE org_id = $1 AND id = $2`
		const remove = `DELETE FROM route_destinations WHERE org_id = $1 AND route_id = $2 AND destination_id = $3`
		tl.exec(t, toggle, tl.orgID, tl.routeID, false)
		const hook = "DSAAAAAAAAAAWA"
		dest := tl.eventsHook(t, hook, "Route and Team", false)
		tl.attach(t, tl.dests[0], dest)
		tl.saveEntries(t, teams.DestinationEntry{DestinationID: hook, Condition: teams.ConditionBelowCritical})
		tl.fireAlerts(t, "warnings", alert{name: "TL1/a", team: "db", severity: "warning"},
			alert{name: "Later/a", team: "db", severity: "warning"})
		first, later := tl.group(t, "TL1"), tl.group(t, "Later")
		a, b := tl.groupID(t, first), tl.groupID(t, later)
		for range 2 {
			tl.round(t, tl.a)
		}
		tl.exec(t, `DELETE FROM webhook_events WHERE org_id = $1 AND destination_id = $2 AND state = 'delivered'`,
			tl.orgID, dest)
		pairs := func(active bool) int64 {
			return tl.count(t, `SELECT count(*) FROM webhook_reach WHERE org_id = $1 AND destination_id = $2
				AND alert_group_id IN ($3, $4) AND active = $5`, tl.orgID, dest, a, b, active)
		}
		if pairs(true) != 2 || tl.count(t, `SELECT count(*) FROM webhook_events WHERE org_id = $1 AND destination_id = $2`,
			tl.orgID, dest) != 0 {
			t.Fatal("expected both pairs to remain active after pruning every event")
		}

		// The earlier replica removes the last entry, then enables delivery to Teams in the
		// same save that adds the Route entry back for critical Alert Groups only.
		tl.exec(t, remove, tl.orgID, tl.routeID, dest)
		if pairs(false) != 2 {
			t.Fatal("removing the Route entry did not deactivate both pairs")
		}
		if err := pgxTx(t, tl.live, func(tx groups.DBTX) error {
			if _, err := tx.Exec(ctx, toggle, tl.orgID, tl.routeID, true); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO route_destinations
				(org_id, route_id, destination_id, severity_condition, added_at) VALUES ($1, $2, $3, 'critical', $4)`,
				tl.orgID, tl.routeID, dest, tl.business.Now())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if pairs(true) != 1 || tl.count(t, `SELECT count(*) FROM webhook_reach WHERE org_id = $1
			AND destination_id = $2 AND alert_group_id = $3 AND active`, tl.orgID, dest, a) != 1 {
			t.Error("enabling delivery to Teams should restore the webhook for TL1 alone")
		}
		tl.exec(t, `INSERT INTO alert_group_teams (org_id, alert_group_id, team_id, rule, joined_at)
			VALUES ($1, $2, $3, 'label', $4)`, tl.orgID, b, tl.team.ID, tl.business.Now())

		// The new replica handles the next Commands before any worker runs.
		tl.fire(t, "main", "Main/a")
		main := tl.group(t, "Main")
		user := tl.alice
		user.Permissions = append(slices.Clone(user.Permissions), groups.PermissionAttach)
		events := func(id int64, event string) int64 {
			return tl.count(t, `SELECT count(*) FROM webhook_events WHERE org_id = $1 AND destination_id = $2
				AND alert_group_id = $3 AND event = $4`, tl.orgID, dest, id, event)
		}
		for _, public := range []string{first, later} {
			tl.ack(t, public)
			if _, err := tl.groups.Attach(ctx, user, public, main); err != nil {
				t.Fatal(err)
			}
			id := tl.groupID(t, public)
			for _, event := range []string{"acknowledged", "attached"} {
				if n := events(id, event); n != 1 {
					t.Errorf("%s queued %d events for %s", public, n, event)
				}
			}
		}

		// Only the Team names the webhook now. Detach once with delivery off and once with it back on.
		tl.exec(t, remove, tl.orgID, tl.routeID, dest)
		tl.exec(t, toggle, tl.orgID, tl.routeID, false)
		if pairs(false) != 2 {
			t.Error("turning off delivery to Teams left the webhook active")
		}
		if _, err := tl.groups.Detach(ctx, user, first); err != nil {
			t.Fatal(err)
		}
		tl.exec(t, toggle, tl.orgID, tl.routeID, true)
		if _, err := tl.groups.Detach(ctx, user, later); err != nil {
			t.Fatal(err)
		}
		if off, on := events(a, "detached"), events(b, "detached"); off != 0 || on != 1 {
			t.Errorf("Detach with delivery to Teams off queued %d events, on queued %d", off, on)
		}
	})
}

// An unmet Team condition must leave an unconditional Route entry alone, even when 0.2.3
// pruned the last event. Nor may it hide a later Publication by a replica that writes no pair.
func TestTeamWebhookUnmatchedOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		tl := setupTeamLive(t, s)
		tl.webhookDelivery(t)
		const route, team = "DSAAAAAAAAAAWA", "DSAAAAAAAAAAWB"
		always := tl.eventsHook(t, route, "unconditional Route", false)
		high := tl.eventsHook(t, team, "critical", false)
		tl.templateHook(t, high, "both")
		tl.attach(t, tl.dests[0], always)
		warning := alert{name: "TL2/a", team: "db", severity: "warning"}
		tl.fire(t, "tl1", "TL1/a")
		tl.fireAlerts(t, "tl2", warning)
		tl.fire(t, "main", "Main/a")
		tl.round(t, tl.a)
		first, second, main := tl.group(t, "TL1"), tl.group(t, "TL2"), tl.group(t, "Main")
		pruned, raised := tl.groupID(t, first), tl.groupID(t, second)
		if tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2
			AND event = 'created' AND state = 'delivered'`, pruned, always) != 1 {
			t.Fatal("the Route's webhook missed created")
		}
		tl.exec(t, `DELETE FROM webhook_events WHERE alert_group_id = $1`, pruned)
		tl.exec(t, `DELETE FROM webhook_reach WHERE alert_group_id = $1`, pruned)
		tl.saveEntries(t, teams.DestinationEntry{DestinationID: route, Condition: teams.ConditionCritical},
			teams.DestinationEntry{DestinationID: team, Condition: teams.ConditionCritical})
		if tl.count(t, `SELECT count(*) FROM webhook_reach WHERE alert_group_id IN ($1, $2) AND NOT active`,
			pruned, raised) != 0 {
			t.Error("the unmet conditions recorded a removal")
		}

		// Keep the delivery and events of the rise, as an earlier replica would, without a new pair.
		tl.fireAlerts(t, "tl2", warning, alert{name: "TL2/b", team: "db", severity: "critical"})
		tl.round(t, tl.a)
		tl.exec(t, `DELETE FROM webhook_reach WHERE alert_group_id = $1 AND destination_id = $2 AND active`, raised, high)
		if tl.state(t, second, high) != "delivered" || tl.count(t, `SELECT count(*) FROM webhook_events
			WHERE alert_group_id = $1 AND destination_id = $2 AND event = 'urgency_raised'`, raised, high) != 1 {
			t.Fatal("the rise did not reach the Team webhook")
		}
		user := tl.alice
		user.Permissions = append(slices.Clone(user.Permissions), groups.PermissionAttach)
		for public, dest := range map[string]int64{first: always, second: high} {
			if _, err := tl.groups.Attach(t.Context(), user, public, main); err != nil {
				t.Fatal(err)
			}
			if tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2
				AND event = 'attached'`, tl.groupID(t, public), dest) != 1 {
				t.Errorf("the webhook missed Attach for %s", public)
			}
		}
		tl.resolve(t, main)
		tl.drainUpdates(t)
		tl.round(t, tl.a)
		if r := tl.row(t, second, high); r.state != "delivered" || r.retire {
			t.Errorf("Resolve retired the reached webhook: %+v", r)
		}
	})
}

// A new save knows that the entry missed the level. Its pending worker must not use a later
// fall to publish the Root message or start sending events (C-26.FR-4).
func TestTeamWebhookFallBeforeWorkerOnPostgreSQL(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		tl := setupTeamLive(t, s)
		tl.webhookDelivery(t)
		const hook = "DSAAAAAAAAAAWA"
		dest := tl.eventsHook(t, hook, "below critical", false)
		tl.templateHook(t, dest, "both")
		warning := alert{name: "TL1/a", team: "db", severity: "warning"}
		tl.fireAlerts(t, "tl", warning, alert{name: "TL1/b", team: "db", severity: "critical"})
		tl.round(t, tl.a)
		public := tl.group(t, "TL1")
		id := tl.groupID(t, public)
		// The new save can mark the unclaimed update, but the earlier replica already claimed
		// another one. Its expired lease lets the worker resume it with the old flag.
		tl.exec(t, `INSERT INTO open_group_updates
			(org_id, kind, team_id, destination_id, requested_at, leased_by, lease_until)
			VALUES ($1, 'team_destinations', $2, $3, $4, 'earlier', $5),
			       ($1, 'team_destinations', $2, $3, $4, NULL, NULL)`, tl.orgID, tl.team.ID, dest,
			tl.business.Now(), tl.updates.Lease.Clocks.Real.Now().Add(-time.Second))
		tl.saveEntries(t, teams.DestinationEntry{DestinationID: hook, Condition: teams.ConditionBelowCritical})
		if tl.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'team_destinations'`) != 2 ||
			tl.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'team_destinations'
				AND webhook_reach_checked AND leased_by IS NULL`) != 1 ||
			tl.count(t, `SELECT count(*) FROM open_group_updates WHERE kind = 'team_destinations'
				AND NOT webhook_reach_checked AND leased_by = 'earlier'`) != 1 {
			t.Fatal("the new save did not mark just the unclaimed update")
		}
		// The critical Alert is Gone after two Snapshots five minutes apart (C-06.FR-5).
		tl.business.Advance(time.Minute)
		tl.fireAlerts(t, "tl", warning)
		tl.business.Advance(5 * time.Minute)
		tl.fireAlerts(t, "tl", warning)
		if tl.count(t, `SELECT count(*) FROM alert_groups WHERE id = $1 AND severity_level = 'warning'`, id) != 1 {
			t.Fatal("the Severity level did not fall")
		}
		tl.drainUpdates(t)
		tl.ack(t, public)
		if tl.count(t, `SELECT count(*) FROM deliveries WHERE destination_id = $1`, dest) != 0 ||
			tl.count(t, `SELECT count(*) FROM webhook_events WHERE destination_id = $1`, dest) != 0 {
			t.Error("the fall added the webhook")
		}
	})
}

// Removing the last reference must work in every mode. One webhook becomes a template before
// removal, then returns for critical only. Another becomes a template after removal and joins again.
func TestWebhookModeChangesOnPostgreSQL(t *testing.T) {
	for _, source := range []string{"Route", "Team"} {
		t.Run(source, func(t *testing.T) {
			dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
				webhookModeChanges(t, setupTeamLive(t, s), source == "Team")
			})
		})
	}
}

func webhookModeChanges(t *testing.T, tl *teamLive, team bool) {
	t.Helper()
	ctx := t.Context()
	tl.webhookDelivery(t)
	const messenger, before, after = "DSAAAAAAAAAAA1", "DSAAAAAAAAAAWA", "DSAAAAAAAAAAWB"
	first := tl.eventsHook(t, before, "before removal", false)
	second := tl.eventsHook(t, after, "after removal", false)
	route := routePublicIDOf(t, tl.live)
	if team {
		tl.saveEntries(t, teams.DestinationEntry{DestinationID: before}, teams.DestinationEntry{DestinationID: after})
		tl.drainUpdates(t)
	} else {
		tl.routeEdit(t, route, messenger, before, after)
	}
	tl.a.Events = &fakeSender{}
	public := tl.published(t)
	id := tl.groupID(t, public)
	tl.templateHook(t, first, "template")
	if team {
		tl.saveEntries(t)
		tl.drainUpdates(t)
	} else {
		tl.routeEdit(t, route, messenger)
	}
	tl.templateHook(t, second, "template")
	tl.exec(t, `UPDATE destinations SET webhook_mode = 'events', webhook_template_config = NULL WHERE id = $1`, first)
	if team {
		tl.saveEntries(t, teams.DestinationEntry{DestinationID: before, Condition: teams.ConditionCritical},
			teams.DestinationEntry{DestinationID: after})
		tl.drainUpdates(t)
	} else {
		r, err := tl.routes.Get(ctx, route)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tl.routes.Update(ctx, system, route, nil, routing.Input{Name: r.Name, Matchers: r.Matchers,
			GroupKey: r.GroupKey, Policy: r.Policy, DestinationEntries: &[]routing.DestinationEntry{
				{DestinationID: messenger, Condition: routing.ConditionAny},
				{DestinationID: before, Condition: routing.ConditionCritical},
				{DestinationID: after, Condition: routing.ConditionAny},
			}}); err != nil {
			t.Fatal(err)
		}
	}
	tl.round(t, tl.a)
	if calls := to(tl.rec.Calls(), after); methods(calls) != "publish" || calls[0].Loudness != groups.Quiet {
		t.Fatalf("expected a Quiet Publication, got %s", methods(calls))
	}
	tl.fireAlerts(t, "main", alert{name: "Main/a", team: "other"})
	main := tl.group(t, "Main")
	tl.ack(t, main)
	user := tl.alice
	user.Permissions = append(slices.Clone(user.Permissions), groups.PermissionAttach)
	if _, err := tl.groups.Attach(ctx, user, public, main); err != nil {
		t.Fatal(err)
	}
	tl.round(t, tl.a)
	tl.resolve(t, main)
	tl.round(t, tl.a)
	if calls := to(tl.rec.Calls(), after); methods(calls) != "publish,update,update" {
		t.Errorf("template requests after Attach and Resolve: %s", methods(calls))
	}
	if n := tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id IN ($2,$3)
		AND event IN ('attached','status_followed')`, id, first, second); n != 0 {
		t.Errorf("the webhooks received %d extra events", n)
	}
}

// TestResolvedWebhookRemovalOnPostgreSQL covers both sources of an old membership. Only a
// Destination another Team still names keeps receiving events while resolved and on Unresolve.
func TestResolvedWebhookRemovalOnPostgreSQL(t *testing.T) {
	for _, history := range []string{"pending", "pruned"} {
		t.Run(history, func(t *testing.T) {
			dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
				resolvedWebhookRemoval(t, setupTeamLive(t, s), history == "pruned")
			})
		})
	}
}

func resolvedWebhookRemoval(t *testing.T, tl *teamLive, prune bool) {
	t.Helper()
	ctx := t.Context()
	svc := tl.webhookDelivery(t)
	tl.a.Events = &fakeSender{}
	const messenger, route, team = "DSAAAAAAAAAAA1", "DSAAAAAAAAAAWA", "DSAAAAAAAAAAWB"
	const fromRoute, fromTeam = "DSAAAAAAAAAAWC", "DSAAAAAAAAAAWD"
	hooks := make(map[string]int64)
	for _, public := range []string{route, team, fromRoute, fromTeam} {
		hooks[public] = tl.eventsHook(t, public, public, false)
	}
	rt := routePublicIDOf(t, tl.live)
	tl.routeEdit(t, rt, messenger, route, fromRoute)
	tl.saveEntries(t, teams.DestinationEntry{DestinationID: team}, teams.DestinationEntry{DestinationID: fromTeam})
	if _, err := tl.teams.Create(ctx, teamSystem, teams.Input{Name: "other", Slug: "other",
		Matchers: &[]teams.Matcher{{Label: "disk", Op: "=", Value: "TL1/a"}},
		DestinationEntries: &[]teams.DestinationEntry{
			{DestinationID: fromRoute, Condition: teams.ConditionCritical},
			{DestinationID: fromTeam, Condition: teams.ConditionCritical},
		}}); err != nil {
		t.Fatal(err)
	}
	tl.drainUpdates(t)
	tl.fireAlerts(t, "tl", alert{name: "TL1/a", team: "db", severity: "warning"})
	public := tl.group(t, "TL1")
	id := tl.groupID(t, public)
	tl.resolve(t, public)
	if n := tl.count(t, `SELECT count(DISTINCT destination_id) FROM webhook_events
		WHERE alert_group_id = $1 AND event = 'resolved' AND state = 'pending'`, id); n != 4 {
		t.Fatalf("resolved reached %d webhooks", n)
	}
	if prune {
		tl.exec(t, `UPDATE organizations SET retention_alert_details_days = 1 WHERE id = $1`, tl.orgID)
		for range 6 {
			tl.round(t, tl.a)
		}
		tl.business.Advance(25 * time.Hour)
		if _, err := svc.PruneWebhookEvents(ctx, tl.business.Now()); err != nil {
			t.Fatal(err)
		}
		if tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1`, id) != 0 ||
			tl.count(t, `SELECT count(*) FROM webhook_reach WHERE alert_group_id = $1 AND active`, id) != 4 {
			t.Fatal("retention did not leave just the four pairs")
		}
	}
	r := tl.routeEdit(t, rt, messenger)
	tl.saveEntries(t)
	tl.saveEntries(t, teams.DestinationEntry{DestinationID: team, Condition: teams.ConditionCritical})
	if _, err := tl.routes.Update(ctx, system, rt, nil, routing.Input{Name: r.Name, Matchers: r.Matchers,
		GroupKey: r.GroupKey, Policy: r.Policy, DestinationEntries: &[]routing.DestinationEntry{
			{DestinationID: messenger, Condition: routing.ConditionAny},
			{DestinationID: route, Condition: routing.ConditionCritical},
		}}); err != nil {
		t.Fatal(err)
	}
	user := tl.alice
	user.Permissions = append(slices.Clone(user.Permissions), groups.PermissionAttach, groups.PermissionNote)
	if _, err := tl.groups.AddNote(ctx, user, public, "while resolved"); err != nil {
		t.Fatal(err)
	}
	if _, err := tl.groups.Unresolve(ctx, user, public); err != nil {
		t.Fatal(err)
	}
	tl.fire(t, "main", "Main/a")
	if _, err := tl.groups.Attach(ctx, user, public, tl.group(t, "Main")); err != nil {
		t.Fatal(err)
	}
	for name, dest := range hooks {
		want := int64(0)
		if name == fromRoute || name == fromTeam {
			want = 3
		}
		if got := tl.count(t, `SELECT count(*) FROM webhook_events WHERE alert_group_id = $1 AND destination_id = $2
			AND event IN ('note_added', 'unresolved', 'attached')`, id, dest); got != want {
			t.Errorf("events after removal in %s: got %d, want %d", name, got, want)
		}
	}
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
		l.webhookDelivery(t)
		ivan := l.alice
		ivan.Permissions = append(slices.Clone(ivan.Permissions), groups.PermissionAttach)
		l.fire(t, "attach-main", "Main")
		l.fire(t, "attach-kept", "Kept")
		l.fire(t, "attach-gone", "Gone")
		l.fire(t, "attach-alone", "Alone")
		if n := l.count(t, `SELECT count(*) FROM alert_groups WHERE title ~ '^(Main|Kept|Gone|Alone)'`); n != 4 {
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
