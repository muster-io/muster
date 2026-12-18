// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package delivery_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/routing"
)

// allBut are the seven Loud events but those given.
func allBut(events ...string) []string {
	return slices.DeleteFunc(slices.Clone(mentions.Events), func(e string) bool { return slices.Contains(events, e) })
}

// setLoud stores the Loud events of a Route (route.loud_events) directly, as a save of it does.
func (l *live) setLoud(t *testing.T, routeID int64, events []string) {
	t.Helper()
	l.exec(t, `UPDATE routes SET loud_events = $2 WHERE id = $1`, routeID, events)
}

// snapshotOf stores a Snapshot of Alerts of the Route db, all firing or all resolved, starting at startsAt, and
// processes it.
func (l *live) snapshotOf(t *testing.T, groupKey, status, startsAt string, names ...string) {
	t.Helper()
	var out []string
	for _, n := range names {
		labels := fmt.Sprintf(`"alertname":%q,"team":"db","disk":%q`, strings.Split(n, "/")[0], n)
		out = append(out, `{"status":"`+status+`","labels":{`+labels+`},"annotations":{},"startsAt":"`+startsAt+`"}`)
	}
	body := `{"groupKey":"` + groupKey + `","status":"` + status + `","alerts":[` + strings.Join(out, ",") + `]}`
	if _, err := l.snaps.Store(t.Context(), ingest.Received{IntegrationID: l.intID, Body: []byte(body)}); err != nil {
		t.Fatal(err)
	}
	l.process(t)
}

// entryOf is the loudness and Mentions of the newest entry of the event in the Timeline of the Alert Group public.
func (l *live) entryOf(t *testing.T, public, event string) string {
	t.Helper()
	var loudness string
	var ms []string
	if err := l.d.Pool.QueryRow(t.Context(), `SELECT x.loudness, x.mentions FROM timeline_entries x
		JOIN alert_groups g ON g.id = x.alert_group_id WHERE g.public_id = $1 AND x.event = $2
		ORDER BY x.event_seq DESC LIMIT 1`, public, event).Scan(&loudness, &ms); err != nil {
		t.Fatalf("the %s of %s: %v", event, public, err)
	}
	return loudness + "/" + strings.Join(ms, ",")
}

// replyOf is the loudness and Mentions of the newest Thread reply of the event of the Alert Group public.
func (l *live) replyOf(t *testing.T, public, event string) string {
	t.Helper()
	var loudness string
	var ms []string
	if err := l.d.Pool.QueryRow(t.Context(), `SELECT r.loudness, r.mentions FROM thread_replies r
		JOIN alert_groups g ON g.id = r.alert_group_id WHERE g.public_id = $1 AND r.event = $2
		ORDER BY r.id DESC LIMIT 1`, public, event).Scan(&loudness, &ms); err != nil {
		t.Fatalf("the %s reply of %s: %v", event, public, err)
	}
	return loudness + "/" + strings.Join(ms, ",")
}

// TestIntegrationAttachedPublication is C-37.FR-7 when an Attach overtakes a Loud first Publication. Both the
// Destination ready to publish and the one that recovers later publish the line Quietly.
func TestIntegrationAttachedPublication(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.attach(t, l.dests[0], l.dests[1])
		l.fire(t, "main", "Main/a")
		l.round(t, l.a)
		l.rec.Reset()
		l.brk(t, l.dests[1])
		l.fire(t, "waiting", "Waiting/a")
		waiting := l.group(t, "Waiting")
		if got := l.entryOf(t, waiting, "created"); got != "loud/new_alert_group" {
			t.Fatalf("created %s", got)
		}
		finish := l.a.PrepareCall(t, l.orgID, false)
		caller := l.alice
		caller.Permissions = append(caller.Permissions, groups.PermissionAttach)
		// StartPublication takes its snapshot while Attach holds the delivery. Its view of the
		// attachment must come from after that lock wait, even when publication_loud stays true.
		gate := newTxGate()
		main := l.group(t, "Main")
		l.groups.SetRerender(func(ctx context.Context, tx groups.DBTX, r groups.Rendering) error {
			if err := l.svc.Enqueue(ctx, tx, r); err != nil || !r.Attached {
				return err
			}
			return gate.hold(ctx, tx)
		})
		waited, attachErr, callErr := l.against(t, gate, func(ctx context.Context) error {
			_, err := l.groups.Attach(ctx, caller, waiting, main)
			return err
		}, func(context.Context) error {
			finish()
			return nil
		})
		l.groups.SetRerender(l.svc.Enqueue)
		if !waited || attachErr != nil || callErr != nil {
			t.Fatalf("publication waited %t, Attach %v, turn %v", waited, attachErr, callErr)
		}
		l.noDeadlock(t)
		if calls := l.rec.Calls(); len(calls) != 0 || l.count(t, `SELECT count(*) FROM deliveries
			WHERE alert_group_id = $1 AND (publication_started_at IS NOT NULL OR lease_owner IS NOT NULL)`,
			l.groupID(t, waiting)) != 0 {
			t.Fatalf("the overtaken Publication: %s, log %s", callMethods(calls), l.log)
		}
		l.round(t, l.a)
		l.probe(t)
		pubs := only(l.rec.Calls(), deliverytest.MethodPublish)
		if len(pubs) != 2 || pubs[0].Destination.ID != l.dests[0] || pubs[1].Destination.ID != l.dests[1] {
			t.Fatalf("publications %+v, log %s", pubs, l.log)
		}
		for _, p := range pubs {
			if !p.Message.Attached || p.Loudness != groups.Quiet || len(p.Mentions) != 0 || len(p.Targets) != 0 {
				t.Errorf("the line in %s %+v", p.Destination.PublicID, p)
			}
		}
	})
}

// TestIntegrationLoudAndQuiet is C-36.FR-2 to FR-5, C-36.AC-2, AC-4 and AC-9 through the dispatcher and delivery on
// PostgreSQL, the Loud events read with the Route's policy (GetRoutePolicy, LockRoutes, GetRouteDelivery,
// GetStormLoudEvents, RecoverUnpublished):
//   - on a Route with [new_alert_group], a new Alert Group is published Loud with new_alert_group and a joining Alert
//     is a Quiet Thread reply without Mentions, its thread_replies row and Timeline entry quiet, and an events-mode
//     outgoing webhook gets alerts_added with notify false;
//   - a Reopen recorded Loud before a save that takes reopen off keeps its loudness when its Thread reply is sent
//     after the save, which itself makes no delivery due; the next Reopen into firing is Quiet;
//   - with storm_started off, the first publication of a Storm summary is Quiet, its delivery event quiet;
//   - with new_alert_group off, the Publication after a Broken Destination recovers of a firing Alert Group that was
//     created Loud is Quiet, as the Route says when the Destination recovers.
func TestIntegrationLoudAndQuiet(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		t.Run("an informational route", func(t *testing.T) {
			l.fresh(t, 1000, 1)
			l.setLoud(t, l.routeID, []string{mentions.KindNewAlertGroup})
			defer l.setLoud(t, l.routeID, mentions.Events)
			hook := l.eventsHook(t, "DSAAAAAAAAAAQH", "quiet-hook", false)
			l.attach(t, l.dests[0], hook)
			svc := delivery.New(delivery.Config{OrgID: l.orgID, Store: delivery.NewStore(l.d.Pool, l.d.Pool),
				Business: l.business, Real: l.real, Log: l.logger,
				Renderer: delivery.MessageRenderer{Renderer: l.renderer}, Bodies: &stubBodies{}})
			l.groups.SetRerender(svc.Enqueue)
			defer l.groups.SetRerender(l.svc.Enqueue)
			l.fire(t, "cert", "Cert/a")
			g := l.group(t, "Cert")
			l.round(t, l.a)
			if pubs := only(l.rec.Calls(), deliverytest.MethodPublish); len(pubs) != 1 ||
				pubs[0].Loudness != groups.Loud ||
				!slices.Equal(pubs[0].Mentions, []groups.Mention{groups.MentionNewAlertGroup}) {
				t.Fatalf("publication %+v", pubs)
			}
			l.rec.Reset()
			l.fire(t, "cert", "Cert/a", "Cert/b")
			if got := l.entryOf(t, g, "alerts_added") + " " + l.replyOf(t, g, "alerts_added"); got != "quiet/ quiet/" {
				t.Errorf("alerts_added %s", got)
			}
			l.round(t, l.a)
			if replies := only(l.rec.Calls(), deliverytest.MethodReply); len(replies) != 1 ||
				replies[0].Loudness != groups.Quiet || len(replies[0].Mentions) != 0 {
				t.Errorf("reply %+v", replies)
			}
			if n := l.count(t, `SELECT count(*) FROM webhook_events WHERE destination_id = $1 AND event = 'alerts_added'
				AND NOT notify`, hook); n != 1 {
				t.Errorf("%d quiet alerts_added webhook events", n)
			}
			if n := l.count(t, `SELECT count(*) FROM webhook_events WHERE destination_id = $1 AND event = 'created'
				AND notify`, hook); n != 1 {
				t.Errorf("%d loud created webhook events", n)
			}
		})
		t.Run("a reopen recorded before the save", func(t *testing.T) {
			l.fresh(t, 1000, 1)
			defer l.setLoud(t, l.routeID, mentions.Events)
			l.snapshotOf(t, "ro", "firing", "2026-10-07T11:00:00Z", "Ro/a")
			g := l.group(t, "Ro")
			l.round(t, l.a)
			// Each cycle resolves the Alert as it fires now, sends what that queued, and fires it again from a later
			// start, which queues the Reply of the Reopen.
			cycle := func(from, to string) {
				t.Helper()
				l.business.Advance(time.Minute)
				l.snapshotOf(t, "ro", "resolved", from, "Ro/a")
				l.round(t, l.a)
				l.business.Advance(2 * time.Minute)
				l.snapshotOf(t, "ro", "firing", to, "Ro/a")
			}
			cycle("2026-10-07T11:00:00Z", "2026-10-07T13:00:00Z")
			if got := l.replyOf(t, g, "reopened"); got != "loud/reopen" {
				t.Fatalf("the reopen before the save %s", got)
			}
			versions := `SELECT coalesce(sum(desired_version), 0) FROM deliveries`
			before := l.count(t, versions)
			var route string
			if err := l.d.Pool.QueryRow(t.Context(), `SELECT public_id FROM routes WHERE id = $1`,
				l.routeID).Scan(&route); err != nil {
				t.Fatal(err)
			}
			l.saveRoute(t, route, func(in *routing.Input) {
				in.Policy.LoudEvents = allBut(mentions.KindReopen)
			})
			if after := l.count(t, versions); after != before {
				t.Errorf("the save changed the desired states: %d, %d", before, after)
			}
			l.rec.Reset()
			l.round(t, l.a)
			replies := only(l.rec.Calls(), deliverytest.MethodReply)
			if len(replies) != 1 || replies[0].Loudness != groups.Loud ||
				!slices.Equal(replies[0].Mentions, []groups.Mention{groups.MentionReopen}) {
				t.Errorf("the reopen sent after the save %+v", replies)
			}
			cycle("2026-10-07T13:00:00Z", "2026-10-07T14:00:00Z")
			if got := l.entryOf(t, g, "reopened") + " " + l.replyOf(t, g, "reopened"); got != "quiet/ quiet/" {
				t.Errorf("the reopen after the save %s", got)
			}
			l.rec.Reset()
			l.round(t, l.a)
			if replies := only(l.rec.Calls(), deliverytest.MethodReply); len(replies) != 1 ||
				replies[0].Loudness != groups.Quiet || len(replies[0].Mentions) != 0 {
				t.Errorf("the quiet reopen %+v", replies)
			}
		})
		t.Run("a storm without storm_started", func(t *testing.T) {
			l.fresh(t, 1000, 1)
			routeID, _ := l.newRoute(t, "quietstorm", 1, "DSAAAAAAAAAAA1")
			l.setLoud(t, routeID, allBut(mentions.EventStormStarted))
			for i := range 3 {
				l.fireAlerts(t, fmt.Sprintf("qs-%d", i), alert{name: fmt.Sprintf("QStorm%d/a", i), team: "quietstorm"})
			}
			l.round(t, l.a)
			var summaries []deliverytest.Call
			for _, c := range only(l.rec.Calls(), deliverytest.MethodPublish) {
				if strings.Contains(c.Message.Text(), "Storm on quietstorm") {
					summaries = append(summaries, c)
				}
			}
			if len(summaries) != 1 || summaries[0].Loudness != groups.Quiet || len(summaries[0].Mentions) != 0 {
				t.Errorf("summaries %+v", summaries)
			}
			if n := l.count(t, `SELECT count(*) FROM delivery_events WHERE kind = 'storm_summary'
				AND loudness = 'quiet'`); n != 1 {
				t.Errorf("%d quiet storm_summary events", n)
			}
			if n := l.count(t, `SELECT count(*) FROM deliveries WHERE held_by_storm_id IS NOT NULL`); n == 0 {
				t.Error("the storm holds nothing")
			}
		})
		t.Run("a rise before the first publication", func(t *testing.T) {
			// C-36.FR-4: the first Publication is the created entry's; a Destination a rise adds before it, after a
			// save that took new_alert_group off, is published as created was recorded (GetCreatedLoudness).
			l.fresh(t, 1000, 1)
			defer l.setLoud(t, l.routeID, mentions.Events)
			l.attach(t, l.dests[0], l.dests[1])
			l.exec(t, `UPDATE route_destinations SET severity_condition = 'critical' WHERE route_id = $1
				AND destination_id = $2`, l.routeID, l.dests[1])
			l.brk(t, l.dests[0])
			l.fireAlerts(t, "rise", alert{name: "QRise/a", team: "db", severity: "warning"})
			g := l.group(t, "QRise")
			if got := l.entryOf(t, g, "created"); got != "loud/new_alert_group" {
				t.Fatalf("created %s", got)
			}
			l.setLoud(t, l.routeID, allBut(mentions.KindNewAlertGroup))
			l.fireAlerts(t, "rise", alert{name: "QRise/a", team: "db", severity: "warning"},
				alert{name: "QRise/b", team: "db", severity: "critical"})
			if n := l.count(t, `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
				WHERE g.public_id = $1 AND d.destination_id = $2 AND d.publication_loud AND d.published_at IS NULL`, g,
				l.dests[1]); n != 1 {
				t.Errorf("the delivery the rise added is not loud as created: %s", l.dump(t, g, l.dests[1]))
			}
			l.rec.Reset()
			l.round(t, l.a)
			pubs := only(l.rec.Calls(), deliverytest.MethodPublish)
			if len(pubs) != 1 || pubs[0].Destination.ID != l.dests[1] || pubs[0].Loudness != groups.Loud ||
				!slices.Equal(pubs[0].Mentions, []groups.Mention{groups.MentionNewAlertGroup}) {
				t.Errorf("the publication the rise added %+v", pubs)
			}
		})
		t.Run("a recovery without new_alert_group", func(t *testing.T) {
			l.fresh(t, 1000, 1)
			defer l.setLoud(t, l.routeID, mentions.Events)
			l.brk(t, l.dests[0])
			l.fire(t, "rec", "QRec/a")
			g := l.group(t, "QRec")
			if got := l.entryOf(t, g, "created"); got != "loud/new_alert_group" {
				t.Fatalf("created %s", got)
			}
			l.setLoud(t, l.routeID, allBut(mentions.KindNewAlertGroup))
			l.rec.Reset()
			l.probe(t)
			pubs := only(l.rec.Calls(), deliverytest.MethodPublish)
			if len(pubs) != 1 || pubs[0].Loudness != groups.Quiet || len(pubs[0].Mentions) != 0 {
				t.Errorf("the publication after the recovery %+v\n%s", pubs, l.log)
			}
		})
	})
}

// TestIntegrationLoudRetryAgainstResolve holds the Resolve after Enqueue so GetLeasedDelivery
// waits for the delivery while its snapshot of the Alert Group still shows it firing.
func TestIntegrationLoudRetryAgainstResolve(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, s dbtest.Server) {
		l := setupLive(t, s)
		l.fresh(t, 1000, 1)
		l.rec.Script(deliverytest.MethodPublish, deliverytest.RetryAfter(30*time.Second, delivery.ScopeDestination))
		l.fire(t, "late", "LateTurn/a")
		gid := l.group(t, "LateTurn")
		l.round(t, l.a)
		l.business.Advance(31 * time.Second)
		prepare := l.a.ClaimCall(t, l.orgID, false)
		gate := newTxGate()
		l.groups.SetRerender(func(ctx context.Context, tx groups.DBTX, r groups.Rendering) error {
			if err := l.svc.Enqueue(ctx, tx, r); err != nil {
				return err
			}
			return gate.hold(ctx, tx)
		})
		waited, resolveErr, callErr := l.against(t, gate, func(ctx context.Context) error {
			_, err := l.groups.Resolve(ctx, l.alice, gid, nil)
			return err
		}, func(context.Context) error {
			finish := prepare()
			if finish == nil {
				return fmt.Errorf("no publication prepared")
			}
			finish()
			return nil
		})
		if !waited || resolveErr != nil || callErr != nil {
			t.Fatalf("publication waited %t, Resolve %v, turn %v", waited, resolveErr, callErr)
		}
		l.noDeadlock(t)
		l.round(t, l.a)
		p := only(l.rec.Calls(), deliverytest.MethodPublish)
		if len(p) != 2 || p[1].Loudness != groups.Quiet || !strings.Contains(p[1].Message.Text(), "Delivered late") ||
			l.count(t, `SELECT count(*) FROM delivery_events WHERE kind = 'delivered_late'`) != 1 {
			t.Fatalf("expected one late publication, calls %s", methods(l.rec.Calls()))
		}
	})
}
