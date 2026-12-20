// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/routing"
)

// person is a User acting through the UI: the actor of a Command.
var person = groups.Actor{Kind: audit.ActorUser, Transport: audit.TransportUI}

// TestTableMatchesLifecycleEvents: the table of delivery has a row for every row of the lifecycle event tables of
// C-09.FR-22 and C-10.FR-15, with the same loudness and Mentions, resolved split by who resolved; the six rows of
// C-17.FR-11, the two of C-25 — team_joined, a Root message update, and unknown_team_value, nothing (C-11.FR-20
// revised) — the three of destination_joined of C-26, a new Root message, page_not_delivered of C-30, paged of C-32,
// a Thread reply in the Threads of its chain, and paged by a call through a Notification gateway, escalation_step_skipped
// and escalation_webhook of C-32, nothing in a messenger, assignees_changed of C-32, a Root message update, and
// alerts_added that removes the acknowledgement of C-36, a Thread reply and a Root message update, and the five of
// C-34, maintenance_started, a Root message update, and the four of maintenance_ended — firing, the Thread reply of
// the end of an Alert Group published before, whose release publishes one never published instead, and nothing of its
// own otherwise, as its release updates the Root messages or publishes them Quietly (C-34.FR-17 to FR-19) — and the
// five of Attach and Detach of C-37.FR-15 — attached and detached a Root message edit and a Thread reply, the other
// three a Root message update — and the Quiet paged of a direct message complete the 55; a Loud row of the lifecycle event tables is always a new message and
// an edit is always Quiet (C-11.FR-7). The loudness and Mentions are the event's, not delivery's: its table keeps only
// the messenger form.
func TestTableMatchesLifecycleEvents(t *testing.T) {
	if i := slices.IndexFunc(delivery.Table, func(r delivery.Row) bool {
		return r.Event == groups.EventPaged && r.Variant == groups.VariantDirectMessage
	}); i < 0 || delivery.Table[i].Form != delivery.FormNothing {
		t.Error("a direct message must never make a Thread reply")
	}
	if len(delivery.Table) != 55 {
		t.Errorf("%d rows", len(delivery.Table))
	}
	for e, form := range map[groups.Event]delivery.Form{groups.EventAttached: delivery.FormReplyAndUpdate,
		groups.EventAlertGroupAttached: delivery.FormUpdate, groups.EventStatusFollowed: delivery.FormUpdate,
		groups.EventDetached: delivery.FormReplyAndUpdate, groups.EventAlertGroupDetached: delivery.FormUpdate} {
		if i := slices.IndexFunc(delivery.Table, func(r delivery.Row) bool {
			return r.Event == e && r.Variant == groups.VariantAny
		}); i < 0 || delivery.Table[i].Form != form {
			t.Errorf("%s: no row of the form %s", e, form)
		}
	}
	for v, form := range map[groups.Variant]delivery.Form{groups.VariantFiring: delivery.FormReply,
		groups.VariantAcknowledged: delivery.FormNothing, groups.VariantSnoozed: delivery.FormNothing,
		groups.VariantResolved: delivery.FormNothing} {
		if i := slices.IndexFunc(delivery.Table, func(r delivery.Row) bool {
			return r.Event == groups.EventMaintenanceEnded && r.Variant == v
		}); i < 0 || delivery.Table[i].Form != form {
			t.Errorf("maintenance_ended/%s: no row of the form %s", v, form)
		}
	}
	if i := slices.IndexFunc(delivery.Table, func(r delivery.Row) bool {
		return r.Event == groups.EventMaintenanceStarted
	}); i < 0 || delivery.Table[i].Form != delivery.FormUpdate {
		t.Error("maintenance_started: no row that updates the Root message")
	}
	seen := map[string]bool{}
	for _, r := range delivery.Table {
		key := string(r.Event) + "/" + string(r.Variant)
		if seen[key] {
			t.Errorf("%s twice", key)
		}
		seen[key] = true
	}
	for _, g := range groups.Table {
		variants := []groups.Variant{g.Variant}
		if g.Event == groups.EventResolved {
			variants = []groups.Variant{delivery.VariantSystem, groups.VariantCommand}
		}
		for _, v := range variants {
			i := slices.IndexFunc(delivery.Table, func(r delivery.Row) bool { return r.Event == g.Event && r.Variant == v })
			if i < 0 {
				t.Errorf("no row for %s/%s", g.Event, v)
				continue
			}
			r, key := delivery.Table[i], string(g.Event)+"/"+string(v)
			if g.Loudness == groups.Loud && r.Form != delivery.FormPublication && r.Form != delivery.FormReply &&
				r.Form != delivery.FormReplyAndUpdate {
				t.Errorf("%s is Loud without a new message", key)
			}
			if r.Form == delivery.FormUpdate && g.Loudness != groups.Quiet {
				t.Errorf("%s is a Loud edit", key)
			}
		}
	}
}

// lifecycleRow is the row of the lifecycle event tables of a row of delivery's table: its loudness and Mentions as L1
// records them, those of ack timeout notices for notices_missed.
func lifecycleRow(r delivery.Row) groups.Row {
	v := r.Variant
	if r.Event == groups.EventResolved {
		v = groups.VariantAny
	}
	i := slices.IndexFunc(groups.Table, func(g groups.Row) bool { return g.Event == r.Event && g.Variant == v })
	g := groups.Table[i]
	if g.Event == groups.EventNoticesMissed {
		g.Mentions = []groups.Mention{groups.MentionAckTimeout}
	}
	return g
}

// TestLifecycleRows is C-11.FR-7, FR-20 and AC-10, table-driven: every row of the lifecycle event tables, keyed by
// event and variant, produces through the recording adapter a new Root message, an edit, a Thread reply, both, or
// nothing, Loud or Quiet and with the symbolic Mentions the event was recorded with — those of its row on a Route that
// lists all seven Loud events. The rows of C-17 are set up directly.
func TestLifecycleRows(t *testing.T) {
	for _, row := range delivery.Table {
		t.Run(string(row.Event)+"/"+string(row.Variant), func(t *testing.T) {
			e := newEnv(t)
			e.db.dests[destMM].limit = 600
			actor := groups.System
			if row.Variant == groups.VariantCommand {
				actor = person
			}
			g := lifecycleRow(row)
			ev := groups.Recorded{Seq: 2, Event: row.Event, Variant: row.Variant, Loudness: g.Loudness,
				Mentions: g.Mentions, Fingerprints: []string{"fp9"}}
			if row.Event == groups.EventResolved {
				ev.Variant = groups.VariantAny
			}
			if row.Event == groups.EventDestinationJoined {
				// destination_joined publishes in the Destination it names, after a Publication elsewhere.
				ev.Destination = &groups.JoinedDestination{ID: destMM, PublicID: "DSAAAAAAAAAA11", Name: "ops",
					Type: delivery.TypeMattermost}
			}
			if row.Event == groups.EventPaged {
				// paged replies in the Destinations of its Page (C-32.FR-8).
				e.db.pageDB.init()
				e.addPage(pageID, dbgen.GetPageReplyRow{StepNumber: 1, Importance: "normal"})
				ev.Page = &groups.Page{ID: pageID, Targets: []groups.PageTarget{{DestinationID: destMM}}}
			}
			want := g.Mentions
			if row.Form == delivery.FormPublication {
				e.enqueue(t, e.group(groups.StatusFiring, "a"), actor, ev)
				e.round(t)
				calls := e.rec.Calls()
				if len(calls) != 1 || calls[0].Method != deliverytest.MethodPublish || calls[0].Loudness != g.Loudness ||
					!slices.Equal(calls[0].Mentions, want) {
					t.Errorf("calls %+v", calls)
				}
				return
			}
			e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
			e.round(t)
			e.rec.Reset()
			// An event whose form updates the Root message changes what it shows; the others leave it as it is.
			title := "a"
			if row.Form == delivery.FormUpdate || row.Form == delivery.FormReplyAndUpdate {
				title = "b"
			}
			changed := e.group(groups.StatusFiring, title)
			if row.Event == groups.EventMaintenanceEnded {
				// Its Thread reply is the release of an Alert Group published before the window (C-34.FR-19).
				changed.FirstPublishedAt = at(business0)
			}
			e.enqueue(t, changed, actor, ev)
			e.round(t)
			var updates, replies []deliverytest.Call
			for _, c := range e.rec.Calls() {
				switch c.Method {
				case deliverytest.MethodUpdate:
					updates = append(updates, c)
				case deliverytest.MethodReply:
					replies = append(replies, c)
				default:
					t.Errorf("unexpected %+v", c)
				}
			}
			wantUpdates := map[delivery.Form]int{delivery.FormUpdate: 1, delivery.FormReplyAndUpdate: 1}[row.Form]
			wantReplies := map[delivery.Form]int{delivery.FormReply: 1, delivery.FormReplyAndUpdate: 1}[row.Form]
			if len(updates) != wantUpdates || len(replies) != wantReplies {
				t.Fatalf("form %s: %d updates, %d replies", row.Form, len(updates), len(replies))
			}
			for _, u := range updates {
				if u.Loudness != groups.Quiet || len(u.Mentions) != 0 || u.MessageID != "m1" {
					t.Errorf("update %+v", u)
				}
			}
			for _, r := range replies {
				// The reply of a Page says its chain rather than its event.
				if r.Loudness != g.Loudness || !slices.Equal(r.Mentions, want) || r.MessageID != "m1" ||
					(!strings.Contains(textOf(r), string(row.Event)) && !strings.Contains(textOf(r), "Chain of")) {
					t.Errorf("reply %+v", r)
				}
			}
		})
	}
}

// TestEnqueue covers the edges of the re-render step: an Alert Group whose Route has no Destination that is not
// deleted delivers nothing; an event outside the table is an error; the receipt time
// of the oldest undelivered Snapshot is kept; a delivery whose message did not change follows the urgency of its Alert
// Group without a new version; the Route's membership lock is taken shared before its Destinations are read.
func TestEnqueue(t *testing.T) {
	e := newEnv(t)
	e.db.routeDests[routeID] = nil
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	if len(e.db.deliveries) != 0 || e.db.notified != 0 {
		t.Errorf("no destination: %d deliveries", len(e.db.deliveries))
	}
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	e.db.dests[destWH].deleted = true
	err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring, "a"),
		Actor: groups.System, Events: []groups.Recorded{{Event: "exploded"}}})
	if err == nil || !strings.Contains(err.Error(), "no row in the delivery table") {
		t.Errorf("unknown event = %v", err)
	}
	t1, t2 := business0.Add(-5*time.Second), business0.Add(-time.Second)
	for i, rcv := range []*time.Time{&t1, &t2, nil} {
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring,
			fmt.Sprint(i)), Actor: groups.System, ReceivedAt: rcv}); err != nil {
			t.Fatal(err)
		}
	}
	d := e.only(t)
	if d.version != 3 || !d.receivedAt.Equal(t1) {
		t.Errorf("received %v at version %d", d.receivedAt, d.version)
	}
	d.urgent = true
	e.enqueue(t, e.group(groups.StatusFiring, "2"), groups.System)
	if d.version != 3 || d.urgent {
		t.Errorf("urgency %+v", d)
	}
	// The membership lock of the Route is taken shared before its Destinations are read.
	e.db.membershipLocks = nil
	e.db.before["ListRouteDestinations"] = func() {
		if !slices.Equal(e.db.membershipLocks, []int64{routeID}) {
			t.Errorf("the destinations were read under the locks %v", e.db.membershipLocks)
		}
	}
	e.enqueue(t, e.group(groups.StatusFiring, "2"), groups.System)
	for _, q := range []string{"ShareRouteMembership", "ListRouteDestinations", "GetRouteDelivery", "EnsureDelivery",
		"SetDesired", "SetDeliveryUrgent", "NotifyDelivery", "InsertThreadReply"} {
		e.db.fail[q] = errBoom
		title := "2"
		if q == "SetDesired" {
			title = "changed"
		}
		err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring, title),
			Actor: groups.System, Events: []groups.Recorded{{Seq: 9, Event: groups.EventTakeover}}})
		if !errors.Is(err, errBoom) {
			t.Errorf("%s = %v", q, err)
		}
		delete(e.db.fail, q)
	}
}

// TestEnqueueCreationReadsNoReach: the rendering of a creation publishes the Alert Group wherever it reaches without
// reading the Destinations it reached before, which an Alert Group created in the transaction has none of; any other
// rendering reads them.
func TestEnqueueCreationReadsNoReach(t *testing.T) {
	e := newEnv(t)
	e.db.routeDests[routeID] = []int64{destMM}
	e.db.fail["ListGroupDestinations"] = errBoom
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	if d := e.only(t); d == nil || e.db.calls["ListGroupDestinations"] != 0 {
		t.Errorf("deliveries %+v, queries %v", e.db.deliveries, e.db.calls)
	}
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring, "b"),
		Actor: groups.System}); !errors.Is(err, errBoom) {
		t.Errorf("a rendering after the creation: %v", err)
	}
}

// TestTeamsEvaluatedIsQuiet is C-25.FR-13 and ADR-0018 in delivery: a rendering of the evaluation of the Teams on a
// save, marked as a change of configuration and carrying its Quiet team_joined, that changes the Desired state of a
// Not delivered Publication which was never published publishes it Quietly — the same rendering unmarked, as an Alert
// that joins brings it, keeps the Loud Publication — and releases an Urgent Alert Group that a Storm holds Quietly.
func TestTeamsEvaluatedIsQuiet(t *testing.T) {
	joined := groups.Recorded{Seq: 2, Event: groups.EventTeamJoined, Variant: groups.VariantAny,
		Loudness: groups.Quiet}
	for _, c := range []struct {
		name          string
		configuration bool
		want          groups.Loudness
	}{{"the teams evaluated", true, groups.Quiet}, {"a team an alert brings", false, groups.Loud}} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.enqueue(t, e.group(groups.StatusFiring, "disk full"), groups.System, created())
			d := e.only(t)
			d.state, d.publishedAt = "not_delivered", nil
			if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring,
				"disk full on two hosts"), Actor: groups.System, Events: []groups.Recorded{joined},
				Configuration: c.configuration}); err != nil {
				t.Fatal(err)
			}
			if d := e.only(t); d.state != "pending" || d.loud.Bool != (c.want == groups.Loud) {
				t.Fatalf("the delivery is %s, loud %+v", d.state, d.loud)
			}
			e.round(t)
			if p := e.publications(); len(p) != 1 || p[0].Loudness != c.want {
				t.Errorf("published %+v", p)
			}
		})
	}

	e := stormEnv(t)
	r := e.db.routes[routeID]
	r.threshold = 2
	e.db.routes[routeID] = r
	id := int64(5000)
	for range 4 {
		id++
		e.addGroup(t, id, false)
	}
	e.onlyStorm(t)
	e.round(t)
	e.rec.Reset()
	g := e.view(id, groups.StatusFiring)
	g.Urgent = true
	e.db.groups[id].urgent = true
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
		Events: []groups.Recorded{joined}, Configuration: true}); err != nil {
		t.Fatal(err)
	}
	e.round(t)
	if p := e.publications(); len(p) != 1 || p[0].Loudness != groups.Quiet ||
		!strings.HasPrefix(textOf(p[0]), fmt.Sprintf("#%d ", id)) {
		t.Errorf("released by the teams evaluated %+v", p)
	}
}

// TestMessageSettingsRerenderIsQuiet is C-29.FR-1 to FR-3 and ADR-0018 in delivery: the re-render of the open Root
// messages after a change of the Organization's message settings, or of a Team's name, has no lifecycle event and is
// marked as a change of configuration; when it changes the Desired state of a Not delivered Publication that was never
// published, it publishes it Quietly, once. When the evaluation of the Teams that follows it in the same transaction
// brings a Team, whose Quiet team_joined renders the Alert Group again with another Desired state, the later state is
// stored over the earlier one before the worker runs, so that the Root message is still published once, Quietly, with
// the later state; and when that rendering finds the hash unchanged, it changes nothing.
func TestMessageSettingsRerenderIsQuiet(t *testing.T) {
	joined := groups.Recorded{Seq: 2, Event: groups.EventTeamJoined, Variant: groups.VariantAny,
		Loudness: groups.Quiet}
	type render struct {
		title  string
		events []groups.Recorded
	}
	for _, c := range []struct {
		name     string
		renders  []render
		versions int64
		want     string
	}{
		{"the re-render alone", []render{{"disk full in Europe/Berlin", nil}}, 1, "disk full in Europe/Berlin"},
		{"the re-render, then a team joined", []render{{"disk full in Europe/Berlin", nil},
			{"disk full in Europe/Berlin, team ops", []groups.Recorded{joined}}}, 2,
			"disk full in Europe/Berlin, team ops"},
		{"the re-render, then a rendering with the same state", []render{{"disk full in Europe/Berlin", nil},
			{"disk full in Europe/Berlin", []groups.Recorded{joined}}}, 1, "disk full in Europe/Berlin"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.enqueue(t, e.group(groups.StatusFiring, "disk full"), groups.System, created())
			d := e.only(t)
			d.state, d.publishedAt = "not_delivered", nil
			version := d.version
			for _, r := range c.renders {
				if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring,
					r.title), Actor: groups.System, Events: r.events, Configuration: true}); err != nil {
					t.Fatal(err)
				}
			}
			if d := e.only(t); d.state != "pending" || d.loud.Bool || d.version != version+c.versions {
				t.Fatalf("the delivery is %s, loud %+v, version %d after %d", d.state, d.loud, d.version, version)
			}
			e.round(t)
			if p := e.publications(); len(p) != 1 || p[0].Loudness != groups.Quiet ||
				!strings.Contains(textOf(p[0]), c.want) || strings.Contains(textOf(p[0]), c.want+",") {
				t.Errorf("published %+v", p)
			}
		})
	}
}

// appendEntries appends to the entries of a delivery those of add that it lacks, by kind and Team, as EnsureDelivery
// does.
func appendEntries(have, add []byte) ([]byte, error) {
	var cur, more []routing.Reaching
	if len(have) > 0 {
		if err := json.Unmarshal(have, &cur); err != nil {
			return nil, err
		}
	}
	if err := json.Unmarshal(add, &more); err != nil {
		return nil, err
	}
	for _, e := range more {
		if !slices.ContainsFunc(cur, func(c routing.Reaching) bool { return c.Kind == e.Kind && c.TeamID == e.TeamID }) {
			cur = append(cur, e)
		}
	}
	if cur == nil {
		cur = []routing.Reaching{}
	}
	return json.Marshal(cur)
}

// teamReaches reports whether a Team of the Alert Group names the Destination on a Route with deliver_to_teams, as
// RecordDelivered reads it.
func (f *fakeDB) teamReaches(g *fakeGroup, dest int64) bool {
	if !f.routes[g.route].toTeams {
		return false
	}
	for _, team := range g.teams {
		if slices.ContainsFunc(f.teamDests[team], func(e routing.Entry) bool { return e.DestinationID == dest }) {
			return true
		}
	}
	return false
}

func (f *fakeDB) routeRow(d *fakeDest) dbgen.ListRouteDestinationsRow {
	return dbgen.ListRouteDestinationsRow{ID: d.id, PublicID: d.publicID, Name: d.name, Type: d.typ,
		ConnectionID: nullInt(d.connection), Health: d.health, WebhookMode: pgtype.Text{String: d.mode,
			Valid: d.mode != ""}, WebhookReplies: d.typ == delivery.TypeWebhook && !d.noReplies, Buttons: d.buttons,
		OrganizationButtons: f.orgButtons}
}

func (f *fakeDB) ListTeamDestinations(_ context.Context, arg dbgen.ListTeamDestinationsParams) (
	[]dbgen.ListTeamDestinationsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListTeamDestinations"); err != nil {
		return nil, err
	}
	var out []dbgen.ListTeamDestinationsRow
	for _, team := range slices.Sorted(slices.Values(arg.TeamIds)) {
		for _, e := range f.teamDests[team] {
			if d := f.dests[e.DestinationID]; d != nil && !d.deleted {
				r := f.routeRow(d)
				checked, valid := f.teamChecks[[2]int64{team, r.ID}]
				out = append(out, dbgen.ListTeamDestinationsRow{TeamID: team, ID: r.ID, PublicID: r.PublicID,
					WebhookReachChecked: pgtype.Bool{Bool: checked, Valid: valid},
					Name:                r.Name, Type: r.Type, ConnectionID: r.ConnectionID, Health: r.Health,
					WebhookMode: r.WebhookMode, WebhookReplies: r.WebhookReplies, Buttons: r.Buttons,
					OrganizationButtons: r.OrganizationButtons, SeverityCondition: string(e.Condition)})
			}
		}
	}
	return out, nil
}

func (f *fakeDB) ListGroupDestinations(_ context.Context, arg dbgen.ListGroupDestinationsParams) (
	[]dbgen.ListGroupDestinationsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListGroupDestinations"); err != nil {
		return nil, err
	}
	var out []dbgen.ListGroupDestinationsRow
	for _, id := range slices.Sorted(maps.Keys(f.dests)) {
		d := f.dests[id]
		if d.deleted {
			continue
		}
		var had *fakeDelivery
		for _, x := range f.deliveries {
			if x.group == arg.AlertGroupID && x.dest == id {
				had = x
			}
		}
		events := f.receivesEvents(arg.AlertGroupID, id)
		_, recorded := f.webhookReach[[2]int64{arg.AlertGroupID, id}]
		if had == nil && !events && !recorded {
			continue
		}
		r := f.routeRow(d)
		row := dbgen.ListGroupDestinationsRow{ID: r.ID, PublicID: r.PublicID, Name: r.Name, Type: r.Type,
			ReceivesEvents: events, Inactive: recorded && !events,
			ConnectionID: r.ConnectionID, Health: r.Health, WebhookMode: r.WebhookMode,
			WebhookReplies: r.WebhookReplies, Buttons: r.Buttons, OrganizationButtons: r.OrganizationButtons}
		if had != nil {
			row.DeliveryID = pgtype.Int8{Int64: had.id, Valid: true}
			row.State, row.HeldByStormID, row.Retiring = had.state, heldOf(had), had.desiredRetire
		}
		out = append(out, row)
	}
	return out, nil
}

func (f *fakeDB) ListDestinationsByID(_ context.Context, arg dbgen.ListDestinationsByIDParams) (
	[]dbgen.ListDestinationsByIDRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListDestinationsByID"); err != nil {
		return nil, err
	}
	var out []dbgen.ListDestinationsByIDRow
	for _, id := range arg.Ids {
		if d := f.dests[id]; d != nil && !d.deleted {
			r := f.routeRow(d)
			out = append(out, dbgen.ListDestinationsByIDRow{ID: r.ID, PublicID: r.PublicID, Name: r.Name,
				Type: r.Type, ConnectionID: r.ConnectionID, Health: r.Health, WebhookMode: r.WebhookMode,
				WebhookReplies: r.WebhookReplies, Buttons: r.Buttons, OrganizationButtons: r.OrganizationButtons})
		}
	}
	return out, nil
}

func (f *fakeDB) GetCreatedLoudness(_ context.Context, arg dbgen.GetCreatedLoudnessParams) (pgtype.Text, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetCreatedLoudness"); err != nil {
		return pgtype.Text{}, err
	}
	g := f.groups[arg.AlertGroupID]
	if g == nil || g.createdLoudness == "" {
		return pgtype.Text{}, pgx.ErrNoRows
	}
	return pgtype.Text{String: g.createdLoudness, Valid: true}, nil
}

func (f *fakeDB) ListEntryTeams(_ context.Context, arg dbgen.ListEntryTeamsParams) ([]dbgen.ListEntryTeamsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListEntryTeams"); err != nil {
		return nil, err
	}
	var out []dbgen.ListEntryTeamsRow
	for _, id := range arg.Ids {
		if t, ok := f.teamRefs[id]; ok {
			out = append(out, t)
		}
	}
	return out, nil
}

// The Destinations of the reach tests: the Route's infra-notice is destMM below critical and infra-critical
// critical; the Team payments has payments-notice below critical and payments-critical critical.
const (
	destCritical    = 13
	destTeamNotice  = 14
	destTeamCrit    = 15
	teamPayments    = 7
	stormOfTheRoute = 900
)

// reachEnv is newEnv with the Route's Destinations conditioned, "Also to the Teams from the label" on and the Team
// payments with its two Destinations; the Alert Group of the fixtures is warning.
func reachEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	conn := int64(connID)
	for id, name := range map[int64]string{destCritical: "infra-critical", destTeamNotice: "payments-notice",
		destTeamCrit: "payments-critical"} {
		e.db.dests[id] = &fakeDest{id: id, publicID: fmt.Sprintf("DSAAAAAAAAAA%02d", id), name: name,
			typ: delivery.TypeMattermost, connection: &conn, health: "healthy", limit: 600, per: 60}
	}
	e.db.dests[destMM].limit = 600
	e.db.routeDests[routeID] = []int64{destMM, destCritical}
	e.db.conditions = map[int64]map[int64]string{routeID: {destMM: "below_critical", destCritical: "critical"}}
	r := e.db.routes[routeID]
	r.toTeams = true
	e.db.routes[routeID] = r
	e.db.teamDests = map[int64][]routing.Entry{teamPayments: {
		{DestinationID: destTeamNotice, Condition: routing.ConditionBelowCritical},
		{DestinationID: destTeamCrit, Condition: routing.ConditionCritical}}}
	e.db.teamRefs = map[int64]dbgen.ListEntryTeamsRow{teamPayments: {ID: teamPayments, PublicID: "TMAAAAAAAAAAA7",
		Name: "Payments", Slug: "payments"}}
	return e
}

// render renders the Alert Group of the fixtures as the dispatcher does, with its Severity level, Teams and events.
func (e *env) render(t *testing.T, g *groups.Group, actor groups.Actor, configuration bool, teams []int64,
	events ...groups.Recorded) {
	t.Helper()
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: actor, Events: events,
		Teams: teams, Configuration: configuration, Released: releasedOf(g, events)}); err != nil {
		t.Fatal(err)
	}
}

// leveled is the Alert Group of the fixtures in a status at a Severity level, published once published is set.
func (e *env) leveled(status groups.Status, level string, published bool) *groups.Group {
	g := e.group(status, "disk full "+level)
	g.Severity = organization.SeverityLevel(level)
	g.Urgent = level == "critical"
	if published {
		g.FirstPublishedAt = at(business0)
	}
	return g
}

// joinedEvent is the destination_joined of the Destination dest, Loud while firing.
func joinedEvent(seq, dest int64, status groups.Status) groups.Recorded {
	r := groups.Recorded{Seq: seq, Event: groups.EventDestinationJoined, Variant: groups.VariantFiring,
		Loudness: groups.Loud, Mentions: []groups.Mention{groups.MentionNewAlertGroup},
		Destination: &groups.JoinedDestination{ID: dest, PublicID: fmt.Sprintf("DSAAAAAAAAAA%02d", dest)}}
	if status != groups.StatusFiring {
		r.Variant, r.Loudness, r.Mentions = groups.Variant(status), groups.Quiet, nil
	}
	return r
}

// published is the one Publication to a Destination.
func (e *env) published(t *testing.T, dest int64) deliverytest.Call {
	t.Helper()
	var out []deliverytest.Call
	for _, c := range e.callsTo(dest) {
		if c.Method == deliverytest.MethodPublish {
			out = append(out, c)
		}
	}
	if len(out) != 1 {
		t.Fatalf("%d publications to %d: %+v", len(out), dest, e.callsTo(dest))
	}
	return out[0]
}

// repliesTo are the Thread replies queued in a Destination.
func (e *env) repliesTo(dest int64) []*fakeReply {
	var out []*fakeReply
	for _, r := range e.db.replies {
		if r.dest == dest {
			out = append(out, r)
		}
	}
	return out
}

// TestEnqueueReach is C-26.FR-2, FR-3, AC-1, AC-2 and AC-10 in Enqueue: a warning Alert Group of the Team payments on
// a Route with "Also to the Teams from the label" is published Loudly in the Route's and the Team's Destinations below
// critical and nowhere else, each delivery with the entry that reached it, which the delivery state names; with the
// option off it reaches only the Route's.
func TestEnqueueReach(t *testing.T) {
	e := reachEnv(t)
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
		created())
	e.round(t)
	for _, dest := range []int64{destMM, destTeamNotice} {
		if c := e.published(t, dest); c.Loudness != groups.Loud ||
			!slices.Equal(c.Mentions, []groups.Mention{groups.MentionNewAlertGroup}) {
			t.Errorf("publication to %d %+v", dest, c)
		}
	}
	if e.deliveryOf(groupID, destCritical) != nil || e.deliveryOf(groupID, destTeamCrit) != nil {
		t.Error("a critical Destination got a warning Alert Group")
	}
	states, err := e.svc.States(t.Context(), "AGAAAAAAAAAA21")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, st := range states {
		var parts []string
		for _, en := range st.Entries {
			p := en.Kind + "/" + en.Condition
			if en.Team != nil {
				p += "/" + en.Team.Slug
			}
			parts = append(parts, p)
		}
		got[st.Destination.Name] = strings.Join(parts, ",")
	}
	if want := map[string]string{"ops": "route/below_critical", "payments-notice": "team/below_critical/payments"}; !maps.Equal(got, want) {
		t.Errorf("entries %v", got)
	}

	// Without the option only the Route's Destinations are reached.
	e = reachEnv(t)
	r := e.db.routes[routeID]
	r.toTeams = false
	e.db.routes[routeID] = r
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
		created())
	if e.deliveryOf(groupID, destMM) == nil || e.deliveryOf(groupID, destTeamNotice) != nil ||
		e.db.calls["ListTeamDestinations"] != 0 {
		t.Errorf("deliveries %+v", e.db.deliveries)
	}
}

// TestEnqueueDestinationJoined is C-26.FR-4, FR-5, AC-4, AC-5 and C-11.FR-20 revised: destination_joined publishes the
// Alert Group in the Destination it names, Loud with new_alert_group while it fires and Quiet while it is acknowledged,
// without the Thread replies of the change, while the Destinations it had get the update and the replies; a rise to
// critical publishes in the critical Destinations and keeps the ones below critical current, with their entries.
func TestEnqueueDestinationJoined(t *testing.T) {
	for _, status := range []groups.Status{groups.StatusFiring, groups.StatusAcknowledged} {
		t.Run(string(status), func(t *testing.T) {
			e := reachEnv(t)
			e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
			e.round(t)
			e.rec.Reset()
			added := groups.Recorded{Seq: 2, Event: groups.EventAlertsAdded, Variant: groups.VariantFiring,
				Loudness: groups.Loud, Mentions: []groups.Mention{groups.MentionNewAlerts}}
			if status != groups.StatusFiring {
				added = groups.Recorded{Seq: 2, Event: groups.EventAlertsAdded, Variant: groups.VariantAcknowledged,
					Loudness: groups.Quiet}
			}
			e.render(t, e.leveled(status, "warning", true), groups.System, false, []int64{teamPayments}, added,
				joinedEvent(3, destTeamNotice, status))
			e.round(t)
			c := e.published(t, destTeamNotice)
			if status == groups.StatusFiring && (c.Loudness != groups.Loud ||
				!slices.Equal(c.Mentions, []groups.Mention{groups.MentionNewAlertGroup})) {
				t.Errorf("loud join %+v", c)
			}
			if status != groups.StatusFiring && (c.Loudness != groups.Quiet || len(c.Mentions) != 0) {
				t.Errorf("quiet join %+v", c)
			}
			if len(e.repliesTo(destTeamNotice)) != 0 || len(e.repliesTo(destMM)) != 1 {
				t.Errorf("replies %+v", e.db.replies)
			}
		})
	}

	t.Run("rise", func(t *testing.T) {
		e := reachEnv(t)
		e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
			created())
		e.round(t)
		e.rec.Reset()
		rise := groups.Recorded{Seq: 4, Event: groups.EventSeverityRaised, Loudness: groups.Quiet}
		e.render(t, e.leveled(groups.StatusFiring, "critical", true), groups.System, false, []int64{teamPayments},
			rise, joinedEvent(5, destCritical, groups.StatusFiring), joinedEvent(6, destTeamCrit, groups.StatusFiring))
		e.round(t)
		for _, dest := range []int64{destCritical, destTeamCrit} {
			if c := e.published(t, dest); c.Loudness != groups.Loud {
				t.Errorf("rise into %d %+v", dest, c)
			}
		}
		for _, dest := range []int64{destMM, destTeamNotice} {
			calls := e.callsTo(dest)
			if len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate ||
				!strings.Contains(textOf(calls[0]), "critical") {
				t.Errorf("the Root message below critical in %d %+v", dest, calls)
			}
		}
		if d := e.deliveryOf(groupID, destMM); !strings.Contains(string(d.entries), `"route"`) {
			t.Errorf("entries %s", d.entries)
		}

		// The critical Alert resolves: every Root message stays and is edited to the current state.
		e.rec.Reset()
		e.render(t, e.leveled(groups.StatusFiring, "warning", true), groups.System, false, []int64{teamPayments},
			groups.Recorded{Seq: 7, Event: groups.EventAlertResolved, Loudness: groups.Quiet})
		e.round(t)
		for _, dest := range []int64{destMM, destCritical, destTeamNotice, destTeamCrit} {
			if calls := e.callsTo(dest); len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate {
				t.Errorf("after the fall %d %+v", dest, calls)
			}
		}
	})
}

// TestEnqueueReopenRise is C-26.FR-4 and FR-5 for a Reopen: a Reopen above the level the Alert Group resolved at
// records its rise, Quiet, with destination_joined for the Destinations of the higher level, which get their first
// Publication Loud, while the Destinations it had get the update and the Reopen's Thread reply; a Reopen at the same or
// a lower level records no rise and publishes nowhere new.
func TestEnqueueReopenRise(t *testing.T) {
	reopened := groups.Recorded{Seq: 3, Event: groups.EventReopened, Variant: groups.VariantFiring,
		Loudness: groups.Loud, Mentions: []groups.Mention{groups.MentionReopen}}
	t.Run("higher", func(t *testing.T) {
		e := reachEnv(t)
		e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
			created())
		e.round(t)
		e.rec.Reset()
		raised := groups.Recorded{Seq: 4, Event: groups.EventUrgencyRaised, Variant: groups.VariantRemovesNone,
			Loudness: groups.Quiet}
		e.render(t, e.leveled(groups.StatusFiring, "critical", true), groups.System, false, []int64{teamPayments},
			reopened, raised, joinedEvent(5, destCritical, groups.StatusFiring),
			joinedEvent(6, destTeamCrit, groups.StatusFiring))
		e.round(t)
		for _, dest := range []int64{destCritical, destTeamCrit} {
			if c := e.published(t, dest); c.Loudness != groups.Loud ||
				!slices.Equal(c.Mentions, []groups.Mention{groups.MentionNewAlertGroup}) {
				t.Errorf("reopen into %d %+v", dest, c)
			}
			if len(e.repliesTo(dest)) != 0 {
				t.Errorf("replies in %d", dest)
			}
		}
		for _, dest := range []int64{destMM, destTeamNotice} {
			if len(e.repliesTo(dest)) != 1 {
				t.Errorf("the reopen's reply in %d %+v", dest, e.db.replies)
			}
		}
	})
	for _, c := range []struct{ name, from, to string }{{"same", "warning", "warning"},
		{"lower", "critical", "warning"}} {
		t.Run(c.name, func(t *testing.T) {
			e := reachEnv(t)
			e.render(t, e.leveled(groups.StatusFiring, c.from, false), groups.System, false, []int64{teamPayments},
				created())
			e.round(t)
			had := len(e.db.deliveries)
			e.render(t, e.leveled(groups.StatusFiring, c.to, true), groups.System, false, []int64{teamPayments},
				reopened)
			if n := len(e.db.deliveries); n != had {
				t.Errorf("the reopen made %d deliveries, had %d: %+v", n, had, e.db.deliveries)
			}
		})
	}
}

// TestEnqueueConfigurationQuiet is C-26.FR-9, AC-11, C-25.FR-13 and AC-13, ADR-0018: a Destination that a change of
// configuration brings into the reach — a raised Minimum severity, a Team evaluated on a save — gets a Quiet
// Publication without Thread replies; a delivery Not delivered and never published is not made Loud by it; one that a
// Team or a rise adds before the first Publication is part of it, Loud; and a Command that finds a reached
// Destination without a delivery publishes there Quietly.
func TestEnqueueConfigurationQuiet(t *testing.T) {
	t.Run("minimum severity", func(t *testing.T) {
		e := reachEnv(t)
		e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
			created())
		e.round(t)
		e.rec.Reset()
		raised := groups.Recorded{Seq: 2, Event: groups.EventUrgencyRaised, Variant: groups.VariantRemovesNone,
			Loudness: groups.Quiet, Reason: groups.ReasonMinimumSeverity}
		e.render(t, e.leveled(groups.StatusFiring, "critical", true), groups.System, false, []int64{teamPayments},
			raised)
		e.round(t)
		for _, dest := range []int64{destCritical, destTeamCrit} {
			if c := e.published(t, dest); c.Loudness != groups.Quiet || len(c.Mentions) != 0 {
				t.Errorf("publication to %d %+v", dest, c)
			}
			if len(e.repliesTo(dest)) != 0 {
				t.Errorf("replies in %d", dest)
			}
		}
	})
	t.Run("teams evaluated", func(t *testing.T) {
		e := reachEnv(t)
		e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
		e.round(t)
		e.rec.Reset()
		e.render(t, e.leveled(groups.StatusFiring, "warning", true), groups.System, true, []int64{teamPayments},
			groups.Recorded{Seq: 2, Event: groups.EventTeamJoined, Loudness: groups.Quiet, Team: teamPayments})
		e.round(t)
		if c := e.published(t, destTeamNotice); c.Loudness != groups.Quiet || len(c.Mentions) != 0 {
			t.Errorf("publication %+v", c)
		}
	})
	t.Run("not delivered is not revived loud", func(t *testing.T) {
		e := reachEnv(t)
		e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
		d := e.deliveryOf(groupID, destMM)
		d.state = "not_delivered"
		g := e.leveled(groups.StatusFiring, "warning", true)
		g.Title = "disk full with its team"
		e.render(t, g, groups.System, true, []int64{teamPayments},
			groups.Recorded{Seq: 2, Event: groups.EventTeamJoined, Loudness: groups.Quiet, Team: teamPayments})
		e.round(t)
		for _, dest := range []int64{destMM, destTeamNotice} {
			if c := e.published(t, dest); c.Loudness != groups.Quiet {
				t.Errorf("publication to %d %+v", dest, c)
			}
		}
	})
	t.Run("before the first publication", func(t *testing.T) {
		e := reachEnv(t)
		e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
		e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
			groups.Recorded{Seq: 2, Event: groups.EventAlertsAdded, Variant: groups.VariantFiring,
				Loudness: groups.Loud, Mentions: []groups.Mention{groups.MentionNewAlerts}},
			groups.Recorded{Seq: 3, Event: groups.EventTeamJoined, Loudness: groups.Quiet, Team: teamPayments})
		e.round(t)
		if c := e.published(t, destTeamNotice); c.Loudness != groups.Loud ||
			!slices.Equal(c.Mentions, []groups.Mention{groups.MentionNewAlertGroup}) {
			t.Errorf("publication %+v", c)
		}
	})
	t.Run("a command creates no delivery", func(t *testing.T) {
		e := reachEnv(t)
		e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
		e.round(t)
		e.rec.Reset()
		e.render(t, e.leveled(groups.StatusAcknowledged, "warning", true), person, false, []int64{teamPayments},
			groups.Recorded{Seq: 2, Event: groups.EventAcknowledged, Loudness: groups.Quiet})
		e.round(t)
		if e.deliveryOf(groupID, destTeamNotice) != nil || len(e.callsTo(destMM)) != 1 {
			t.Errorf("deliveries %+v, calls %+v", e.db.deliveries, e.rec.Calls())
		}
	})
}

// TestEnqueueFallAddsNothing is C-26.FR-4 (decision M2 of the review): the Destinations grow only by Alerts, a Team, a
// rise or a change of configuration; a critical Alert Group whose critical Alert resolves, leaving it warning, updates
// its Root messages in the critical Destinations and creates no delivery in the Destinations below critical.
func TestEnqueueFallAddsNothing(t *testing.T) {
	e := reachEnv(t)
	e.render(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, false, []int64{teamPayments},
		created())
	e.round(t)
	e.rec.Reset()
	e.render(t, e.leveled(groups.StatusFiring, "warning", true), groups.System, false, []int64{teamPayments},
		groups.Recorded{Seq: 2, Event: groups.EventAlertResolved, Loudness: groups.Quiet})
	e.round(t)
	if e.deliveryOf(groupID, destMM) != nil || e.deliveryOf(groupID, destTeamNotice) != nil {
		t.Errorf("a fall created deliveries below critical: %+v", e.db.deliveries)
	}
	for _, dest := range []int64{destCritical, destTeamCrit} {
		if calls := e.callsTo(dest); len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate {
			t.Errorf("the critical root message in %d %+v", dest, calls)
		}
	}

	// Neither Alerts that bring no Team nor rise the level (C-26.FR-5), nor the re-render of a change of configuration
	// that moves no reach — a renamed Team, "Labels in the message", a button set — add a Destination after the fall.
	g := e.leveled(groups.StatusFiring, "warning", true)
	g.Title = "after the fall"
	e.render(t, g, groups.System, false, []int64{teamPayments}, groups.Recorded{Seq: 3,
		Event: groups.EventAlertsAdded, Variant: groups.VariantFiring, Loudness: groups.Loud,
		Mentions: []groups.Mention{groups.MentionNewAlerts}})
	g.Title = "renamed team"
	e.render(t, g, groups.System, true, []int64{teamPayments})
	if e.deliveryOf(groupID, destMM) != nil || e.deliveryOf(groupID, destTeamNotice) != nil {
		t.Errorf("new alerts or a re-render created deliveries below critical: %+v", e.db.deliveries)
	}
}

// TestEnqueueKeepsJoined (finding L2 of the review): a Destination the dispatcher recorded destination_joined for gets
// its delivery, with the entries the dispatcher read, even when the reach Enqueue reads again no longer has it — a
// Team saved between the two reads; a Destination deleted meanwhile gets none.
func TestEnqueueKeepsJoined(t *testing.T) {
	e := reachEnv(t)
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
	e.db.teamDests = map[int64][]routing.Entry{}
	joined := joinedEvent(2, destTeamNotice, groups.StatusFiring)
	joined.Destination.Entries = []routing.Reaching{{Kind: routing.EntryTeam, TeamID: teamPayments,
		Condition: routing.ConditionBelowCritical}}
	e.render(t, e.leveled(groups.StatusFiring, "warning", true), groups.System, false, []int64{teamPayments},
		groups.Recorded{Seq: 1, Event: groups.EventTeamJoined, Loudness: groups.Quiet, Team: teamPayments}, joined)
	d := e.deliveryOf(groupID, destTeamNotice)
	if d == nil || !d.loud.Bool || !strings.Contains(string(d.entries), `"team_id":7`) {
		t.Fatalf("the joined destination %+v", d)
	}
	e = reachEnv(t)
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
	e.db.teamDests = map[int64][]routing.Entry{}
	e.db.dests[destTeamNotice].deleted = true
	e.render(t, e.leveled(groups.StatusFiring, "warning", true), groups.System, false, []int64{teamPayments},
		joinedEvent(2, destTeamNotice, groups.StatusFiring))
	if d := e.deliveryOf(groupID, destTeamNotice); d != nil {
		t.Errorf("a deleted destination got a delivery %+v", d)
	}
	e.db.fail["ListDestinationsByID"] = errBoom
	err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.leveled(groups.StatusFiring, "warning", true),
		Actor: groups.System, Events: []groups.Recorded{joinedEvent(2, destTeamCrit, groups.StatusFiring)}})
	if !errors.Is(err, errBoom) {
		t.Errorf("a failing read: %v", err)
	}
}

// TestEnqueueTeamsEvaluatedDuringStorm is C-26.FR-5 and C-11.FR-6 (finding H1 of the review): the evaluation of the
// Teams on a save, a change of configuration, that brings a Team Destination to an Alert Group a Storm of the Route
// holds creates the delivery held by the Storm, under the Storm locked FOR SHARE, with the Storm summary there, and
// publishes nothing of its own; an Urgent Alert Group is not held.
func TestEnqueueTeamsEvaluatedDuringStorm(t *testing.T) {
	e := reachEnv(t)
	e.db.storms[stormOfTheRoute] = &fakeStorm{id: stormOfTheRoute, route: routeID, started: business0,
		alertGroupCount: 25}
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
	if d := e.deliveryOf(groupID, destMM); d == nil || d.heldBy != stormOfTheRoute {
		t.Fatalf("not held in the route's destination: %+v", d)
	}
	locks := e.db.calls["LockActiveStorm"]
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, true, []int64{teamPayments},
		groups.Recorded{Seq: 2, Event: groups.EventTeamJoined, Loudness: groups.Quiet, Team: teamPayments})
	d := e.deliveryOf(groupID, destTeamNotice)
	if d == nil || d.heldBy != stormOfTheRoute || e.db.calls["LockActiveStorm"] != locks+1 {
		t.Fatalf("the team destination is not held: %+v", d)
	}
	if !slices.ContainsFunc(e.db.deliveries, func(x *fakeDelivery) bool {
		return x.storm == stormOfTheRoute && x.dest == destTeamNotice
	}) {
		t.Errorf("no storm summary in the team destination: %+v", e.db.deliveries)
	}
	e.round(t)
	for _, c := range e.callsTo(destTeamNotice) {
		if c.Method == deliverytest.MethodPublish && !strings.Contains(textOf(c), "Storm") {
			t.Errorf("the held alert group was published on its own: %+v", c)
		}
	}

	// An Urgent Alert Group is published there on its own.
	e = reachEnv(t)
	e.db.storms[stormOfTheRoute] = &fakeStorm{id: stormOfTheRoute, route: routeID, started: business0,
		alertGroupCount: 25}
	e.render(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, false, nil, created())
	e.render(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, true, []int64{teamPayments},
		groups.Recorded{Seq: 2, Event: groups.EventTeamJoined, Loudness: groups.Quiet, Team: teamPayments})
	if d := e.deliveryOf(groupID, destTeamCrit); d == nil || d.heldBy != 0 {
		t.Errorf("an urgent alert group is held: %+v", d)
	}
}

// TestEnqueueStormTeamDestination is C-26.FR-5 and C-11.FR-6 revised: during a Storm of the Route a new Alert Group
// is held in a Team Destination too, which gets the Storm summary; an Alert Group that joins a Team Destination during
// the Storm is held there with the summary unless it is Urgent, which is published there on its own.
func TestEnqueueStormTeamDestination(t *testing.T) {
	e := reachEnv(t)
	e.db.storms[stormOfTheRoute] = &fakeStorm{id: stormOfTheRoute, route: routeID, started: business0,
		alertGroupCount: 25}
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
		created())
	for _, dest := range []int64{destMM, destTeamNotice} {
		if d := e.deliveryOf(groupID, dest); d == nil || d.heldBy != stormOfTheRoute {
			t.Errorf("not held in %d: %+v", dest, d)
		}
	}
	summaryIn := func(dest int64) bool {
		return slices.ContainsFunc(e.db.deliveries, func(d *fakeDelivery) bool {
			return d.storm == stormOfTheRoute && d.dest == dest
		})
	}
	if !summaryIn(destMM) || !summaryIn(destTeamNotice) || summaryIn(destTeamCrit) {
		t.Errorf("summaries %+v", e.db.deliveries)
	}

	// Another Alert Group, published before the Storm, joins the Team's critical Destination by a rise: held there.
	e.db.groups[22] = &fakeGroup{id: 22, publicID: "AGAAAAAAAAAA22", number: 8, title: "g", status: "firing",
		route: routeID, created: business0, published: true}
	g := e.view(22, groups.StatusFiring)
	g.Severity, g.Urgent, g.FirstPublishedAt = "critical", true, at(business0)
	e.render(t, g, groups.System, false, []int64{teamPayments}, joinedEvent(3, destTeamCrit, groups.StatusFiring))
	if d := e.deliveryOf(22, destTeamCrit); d == nil || d.heldBy != 0 {
		t.Errorf("an Urgent join was held: %+v", d)
	}
	g.Urgent = false
	g.Severity = "warning"
	e.render(t, g, groups.System, false, []int64{teamPayments}, joinedEvent(4, destTeamNotice, groups.StatusFiring))
	if d := e.deliveryOf(22, destTeamNotice); d == nil || d.heldBy != stormOfTheRoute ||
		e.db.calls["LockActiveStorm"] == 0 {
		t.Errorf("a join during the storm is not held: %+v", d)
	}

	for _, q := range []string{"LockActiveStorm", "ListStormSummaries", "ListTeamDestinations",
		"ListGroupDestinations"} {
		e := reachEnv(t)
		e.db.storms[stormOfTheRoute] = &fakeStorm{id: stormOfTheRoute, route: routeID, started: business0,
			alertGroupCount: 25}
		e.db.groups[22] = &fakeGroup{id: 22, publicID: "AGAAAAAAAAAA22", number: 8, title: "g", status: "firing",
			route: routeID, created: business0}
		e.db.fail[q] = errBoom
		var err error
		if q == "ListStormSummaries" {
			err = e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.leveled(groups.StatusFiring, "warning",
				false), Actor: groups.System, Events: []groups.Recorded{created()}, Teams: []int64{teamPayments}})
		} else {
			g := e.view(22, groups.StatusFiring)
			g.Severity, g.FirstPublishedAt = "warning", at(business0)
			err = e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
				Events: []groups.Recorded{joinedEvent(4, destTeamNotice, groups.StatusFiring)},
				Teams:  []int64{teamPayments}})
		}
		if !errors.Is(err, errBoom) {
			t.Errorf("%s: %v", q, err)
		}
	}
	e = reachEnv(t)
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
		created())
	e.db.fail["ListEntryTeams"] = errBoom
	if _, err := e.svc.States(t.Context(), "AGAAAAAAAAAA21"); !errors.Is(err, errBoom) {
		t.Errorf("states: %v", err)
	}
}

// TestRecordDeliveredKeepsTeamDestination is C-11.FR-14 with a Team Destination (finding M1 of the review): a
// Publication in flight whose delivery is withheld meanwhile keeps the message it created in a Destination that a Team
// of the Alert Group reaches on a Route with deliver_to_teams, instead of giving it the final edit as a Destination
// that left the Route; without the option it is a Destination the Route no longer reaches, and gets the final edit.
func TestRecordDeliveredKeepsTeamDestination(t *testing.T) {
	for _, toTeams := range []bool{true, false} {
		e := reachEnv(t)
		e.db.routeDests[routeID] = nil
		e.db.groups[groupID].teams = []int64{teamPayments}
		e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
			created())
		r := e.db.routes[routeID]
		r.toTeams = toTeams
		e.db.routes[routeID] = r
		e.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK},
			Then: func() { e.deliveryOf(groupID, destTeamNotice).state = "withheld" }})
		e.round(t)
		d := e.deliveryOf(groupID, destTeamNotice)
		if toTeams && (d.state != "delivered" || d.desiredRetire || d.messageID == nil) {
			t.Errorf("with deliver_to_teams: %+v", d)
		}
		if !toTeams && (d.state != "pending" || !d.desiredRetire) {
			t.Errorf("without deliver_to_teams: %+v", d)
		}
	}
}

// TestEnqueueTeamLocks is C-26.FR-6 on Enqueue: on a Route that delivers to the Teams it takes the membership lock of
// each Team of the Alert Group shared, by Team id, after the Route's and before it reads the Teams' entries, so that a
// change of a Team's entries and the Enqueue serialize; without the option it takes none. A failing lock fails it.
func TestEnqueueTeamLocks(t *testing.T) {
	e := reachEnv(t)
	e.db.before["ShareTeamMembership"] = func() {
		if len(e.db.membershipLocks) != 1 {
			t.Errorf("a team's lock before the route's: %v", e.db.membershipLocks)
		}
	}
	e.db.before["ListTeamDestinations"] = func() {
		if !slices.Equal(e.db.teamLocks, []int64{3, teamPayments}) {
			t.Errorf("the teams' entries read under the locks %v", e.db.teamLocks)
		}
	}
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments, 3},
		created())
	if e.db.calls["ListTeamDestinations"] != 1 {
		t.Error("the teams' entries were not read")
	}

	e = reachEnv(t)
	r := e.db.routes[routeID]
	r.toTeams = false
	e.db.routes[routeID] = r
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
		created())
	if len(e.db.teamLocks) != 0 {
		t.Errorf("team locks without the option %v", e.db.teamLocks)
	}

	e = reachEnv(t)
	e.db.fail["ShareTeamMembership"] = errBoom
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.leveled(groups.StatusFiring, "warning", false),
		Actor: groups.System, Events: []groups.Recorded{created()}, Teams: []int64{teamPayments}}); !errors.Is(err,
		errBoom) {
		t.Errorf("a failing team lock: %v", err)
	}
}

// TestEnqueueGrowsQuietly is C-26.FR-6, C-25.FR-13 and ADR-0018 on the re-render of a change of a Team's Destination
// entries (Rendering.Grows): without a lifecycle event it publishes the Alert Group Quietly, without Mentions and
// Thread replies, in each Destination it now reaches without a delivery, and publishes again, Quietly, one whose
// delivery got its final edit; a delivery Not delivered before its first Publication is not revived Loud; a Destination
// whose condition its level does not meet gets nothing, so a level that fell gains no critical Destination; and a
// re-render of a change of configuration that is not marked so creates nothing.
func TestEnqueueGrowsQuietly(t *testing.T) {
	e := reachEnv(t)
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
	e.round(t)
	e.rec.Reset()
	// Not marked as growing, the re-render of a change of configuration creates no delivery.
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.leveled(groups.StatusFiring, "warning", true),
		Actor: groups.System, Teams: []int64{teamPayments}, Configuration: true}); err != nil {
		t.Fatal(err)
	}
	if e.deliveryOf(groupID, destTeamNotice) != nil {
		t.Fatal("a re-render that does not grow created a delivery")
	}
	grow := func() int {
		t.Helper()
		var changed int
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.leveled(groups.StatusFiring, "warning",
			true), Actor: groups.System, Teams: []int64{teamPayments}, Configuration: true, Grows: &groups.Growth{Team: teamPayments, Destination: destTeamNotice},
			Changed: func() { changed++ }}); err != nil {
			t.Fatal(err)
		}
		return changed
	}
	grow()
	e.round(t)
	if c := e.published(t, destTeamNotice); c.Loudness != groups.Quiet || len(c.Mentions) != 0 ||
		len(e.repliesTo(destTeamNotice)) != 0 {
		t.Errorf("the publication in the team's destination %+v", c)
	}
	if e.deliveryOf(groupID, destTeamCrit) != nil || e.deliveryOf(groupID, destCritical) != nil {
		t.Error("a warning alert group grew into a critical destination")
	}

	// Its final edit done, the Destination reached again publishes afresh, Quietly.
	d := e.deliveryOf(groupID, destTeamNotice)
	d.state, d.desiredRetire = "retired", false
	e.rec.Reset()
	if grow() == 0 {
		t.Error("publishing again changed nothing")
	}
	e.round(t)
	if c := e.published(t, destTeamNotice); c.Loudness != groups.Quiet || len(c.Mentions) != 0 {
		t.Errorf("published again %+v", c)
	}

	// Not delivered before its first Publication, created Loud: published Quietly by the change.
	e = reachEnv(t)
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
		created())
	nd := e.deliveryOf(groupID, destTeamNotice)
	nd.state = "not_delivered"
	g := e.leveled(groups.StatusFiring, "warning", true)
	g.Title = "disk full, renamed"
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
		Teams: []int64{teamPayments}, Configuration: true, Grows: &groups.Growth{Team: teamPayments, Destination: destTeamNotice}}); err != nil {
		t.Fatal(err)
	}
	if nd.loud.Bool || nd.state != "pending" {
		t.Errorf("not delivered revived %s, loud %v", nd.state, nd.loud)
	}
}

// fallenEnv is reachEnv whose Alert Group of the fixtures of the Team payments was created critical — published in
// infra-critical and payments-critical — and then fell to warning, which creates nothing below critical (C-26.FR-4).
func fallenEnv(t *testing.T) *env {
	t.Helper()
	e := reachEnv(t)
	e.w.PublicURL = publicURL
	e.db.groups[groupID].teams = []int64{teamPayments}
	e.db.groups[groupID].severity = "critical"
	e.render(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, false, []int64{teamPayments},
		created())
	e.db.groups[groupID].severity = "warning"
	e.render(t, e.leveled(groups.StatusFiring, "warning", true), groups.System, false, []int64{teamPayments},
		groups.Recorded{Seq: 2, Event: groups.EventAlertResolved, Loudness: groups.Quiet})
	e.round(t)
	if e.deliveryOf(groupID, destCritical) == nil || e.deliveryOf(groupID, destTeamCrit) == nil ||
		e.deliveryOf(groupID, destMM) != nil || e.deliveryOf(groupID, destTeamNotice) != nil {
		t.Fatalf("deliveries after the fall %+v", e.db.deliveries)
	}
	e.rec.Reset()
	return e
}

// TestUnrelatedChangeGainsNothing is C-26.FR-4 and FR-6 (decision D3 revised): a change of configuration publishes
// only in the Destinations whose entries it added or changed, where the Alert Group meets them now. After a fall from
// critical to warning, a save of the Route that adds an unrelated Destination, and a change of the Team that adds one,
// publish the Alert Group in that Destination only — never in infra-notice or payments-notice, which the change did
// not touch and which the fall did not bring either.
func TestUnrelatedChangeGainsNothing(t *testing.T) {
	t.Run("route", func(t *testing.T) {
		e := fallenEnv(t)
		e.route(t, e.setCondition(criticalTwo(e), "any"))
		e.round(t)
		if e.deliveryOf(groupID, destMM) != nil || e.deliveryOf(groupID, destTeamNotice) != nil {
			t.Errorf("an unrelated save published below critical: %+v", e.rec.Calls())
		}
		if c := e.published(t, 16); c.Loudness != groups.Quiet {
			t.Errorf("the added destination %+v", c)
		}
		// Turning the option off and on again touches the Teams' entries: payments-notice, which the Alert Group
		// meets now, is published; infra-notice, the Route's untouched entry, still not.
		e.route(t, e.setToTeams(false))
		e.route(t, e.setToTeams(true))
		e.round(t)
		if e.deliveryOf(groupID, destTeamNotice) == nil || e.deliveryOf(groupID, destMM) != nil {
			t.Errorf("the option on again: notice %+v, infra-notice %+v", e.deliveryOf(groupID, destTeamNotice),
				e.deliveryOf(groupID, destMM))
		}
	})
	t.Run("team", func(t *testing.T) {
		e := fallenEnv(t)
		criticalTwo(e)
		e.db.teamDests[teamPayments] = append(e.db.teamDests[teamPayments],
			routing.Entry{DestinationID: 16, Condition: routing.ConditionAny})
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.leveled(groups.StatusFiring, "warning",
			true), Actor: groups.System, Teams: []int64{teamPayments}, Configuration: true,
			Grows: &groups.Growth{Team: teamPayments, Destination: 16}}); err != nil {
			t.Fatal(err)
		}
		e.round(t)
		if e.deliveryOf(groupID, destMM) != nil || e.deliveryOf(groupID, destTeamNotice) != nil {
			t.Errorf("an unrelated team save published below critical: %+v", e.rec.Calls())
		}
		if c := e.published(t, 16); c.Loudness != groups.Quiet {
			t.Errorf("the added team destination %+v", c)
		}
		// A growth whose entry the Alert Group does not meet adds nothing.
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.leveled(groups.StatusFiring, "warning",
			true), Actor: groups.System, Teams: []int64{teamPayments}, Configuration: true,
			Grows: &groups.Growth{Team: teamPayments, Destination: destTeamCrit}}); err != nil {
			t.Fatal(err)
		}
		if e.deliveryOf(groupID, destTeamNotice) != nil {
			t.Error("a growth of another destination published payments-notice")
		}
	})
}

// TestEnqueueGrowsDuringStorm is C-11.FR-6 with C-26.FR-6: during a Storm of the Route, a Team's Destination that the
// change publishes an Alert Group created since the Storm started in holds it there, with the Storm summary, even after
// a final edit cleared its hold — a Destination added anew and one added again alike.
func TestEnqueueGrowsDuringStorm(t *testing.T) {
	e := reachEnv(t)
	e.db.storms[stormOfTheRoute] = &fakeStorm{id: stormOfTheRoute, route: routeID, started: business0,
		alertGroupCount: 25}
	g := e.leveled(groups.StatusFiring, "warning", false)
	g.CreatedAt = business0
	e.db.groups[groupID].teams = []int64{teamPayments}
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
		Events: []groups.Recorded{created()}, Teams: []int64{teamPayments}}); err != nil {
		t.Fatal(err)
	}
	// Every hold of the Alert Group is gone: its deliveries got their final edits, as RetireDeliveries clears it.
	for _, d := range e.db.deliveries {
		if d.group == groupID {
			d.heldBy, d.state = 0, "withheld"
		}
	}
	g.FirstPublishedAt = at(business0)
	ensured := e.db.calls["EnsureStormSummary"]
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
		Teams: []int64{teamPayments}, Configuration: true,
		Grows: &groups.Growth{Team: teamPayments, Destination: destTeamNotice}}); err != nil {
		t.Fatal(err)
	}
	if d := e.deliveryOf(groupID, destTeamNotice); d == nil || d.heldBy != stormOfTheRoute || d.state != "pending" {
		t.Errorf("the destination published again is not held: %+v", d)
	}
	if e.db.calls["EnsureStormSummary"] != ensured+1 {
		t.Errorf("the storm summary of the destination published again was rendered %d times",
			e.db.calls["EnsureStormSummary"]-ensured)
	}
	e.round(t)
	for _, c := range e.callsTo(destTeamNotice) {
		if c.Method == deliverytest.MethodPublish && !strings.Contains(textOf(c), "Storm") {
			t.Errorf("the held alert group was published on its own: %+v", c)
		}
	}
}

// TestJoinedAgainAfterFinalEdit is C-26.FR-4 and FR-5 after C-11.FR-14: a Destination whose delivery got its final edit
// and that the Alert Group reaches again by a rise or by a Team that joins it — the dispatcher records
// destination_joined, which counts only deliveries kept current — publishes it there afresh, Loud with new_alert_group
// while it fires and Quiet while it is acknowledged, held by an active Storm where one holds it, without the Thread
// replies of the change.
func TestJoinedAgainAfterFinalEdit(t *testing.T) {
	rise := func(t *testing.T, e *env, status groups.Status) {
		t.Helper()
		e.db.groups[groupID].severity = "critical"
		e.render(t, e.leveled(status, "critical", true), groups.System, false, []int64{teamPayments},
			groups.Recorded{Seq: 5, Event: groups.EventSeverityRaised, Loudness: groups.Quiet},
			joinedEvent(6, destCritical, status))
	}
	for _, status := range []groups.Status{groups.StatusFiring, groups.StatusAcknowledged} {
		t.Run("rise "+string(status), func(t *testing.T) {
			// The Route names infra-notice and infra-critical for any; the warning Alert Group is in both.
			e := entriesEnv(t)
			e.db.conditions[routeID][destCritical] = "any"
			e.route(t, e.changeOf(routeID, []int64{destCritical}, nil))
			e.round(t)
			// infra-critical taken off the Route: its final edit; added back for critical: nothing.
			e.route(t, e.setCondition(destCritical, ""))
			e.round(t)
			if d := e.deliveryOf(groupID, destCritical); d.state != "retired" {
				t.Fatalf("after the final edit: %s", d.state)
			}
			e.route(t, e.setCondition(destCritical, "critical"))
			if d := e.deliveryOf(groupID, destCritical); d.state != "retired" {
				t.Fatalf("a condition not met published: %s", d.state)
			}
			e.rec.Reset()
			rise(t, e, status)
			e.round(t)
			c := e.published(t, destCritical)
			if status == groups.StatusFiring && (c.Loudness != groups.Loud ||
				!slices.Equal(c.Mentions, []groups.Mention{groups.MentionNewAlertGroup})) {
				t.Errorf("the loud join again %+v", c)
			}
			if status != groups.StatusFiring && (c.Loudness != groups.Quiet || len(c.Mentions) != 0) {
				t.Errorf("the quiet join again %+v", c)
			}
			if len(e.repliesTo(destCritical)) != 0 {
				t.Errorf("thread replies in the destination joined again %+v", e.repliesTo(destCritical))
			}
		})
	}
	t.Run("final edit still waiting", func(t *testing.T) {
		// infra-critical taken off the Route, its final edit not made yet; added back for critical; a rise, for which
		// the dispatcher records no destination_joined, as the Root message is still there: the final edit is not
		// made, and the Root message is edited to the current state, Quietly, without a new Publication.
		e := entriesEnv(t)
		e.db.conditions[routeID][destCritical] = "any"
		e.route(t, e.changeOf(routeID, []int64{destCritical}, nil))
		e.round(t)
		e.route(t, e.setCondition(destCritical, ""))
		d := e.deliveryOf(groupID, destCritical)
		if !d.desiredRetire || d.messageID == nil {
			t.Fatalf("the final edit does not wait: %+v", d)
		}
		e.route(t, e.setCondition(destCritical, "critical"))
		e.rec.Reset()
		e.db.groups[groupID].severity = "critical"
		e.render(t, e.leveled(groups.StatusFiring, "critical", true), groups.System, false, []int64{teamPayments},
			groups.Recorded{Seq: 5, Event: groups.EventSeverityRaised, Loudness: groups.Quiet})
		if d.desiredRetire || d.state != "pending" || d.messageID == nil {
			t.Fatalf("the waiting final edit was not cancelled: %+v", d)
		}
		e.round(t)
		if c := e.callsTo(destCritical); callMethods(c) != "update" || c[0].Loudness != groups.Quiet ||
			slices.Contains(c[0].Message.Notices, finalText("AGAAAAAAAAAA21")) {
			t.Errorf("calls to the destination kept %+v", c)
		}
	})
	t.Run("team", func(t *testing.T) {
		// payments drops payments-notice: its final edit; then search, which names it, joins with its Alert.
		e := entriesEnv(t)
		e.db.teamDests[teamPayments] = e.db.teamDests[teamPayments][1:]
		if _, err := e.svc.FinalEditsFor(t.Context(), nil, e.leveled(groups.StatusFiring, "warning", true),
			teamPayments); err != nil {
			t.Fatal(err)
		}
		e.round(t)
		if d := e.deliveryOf(groupID, destTeamNotice); d.state != "retired" {
			t.Fatalf("after the final edit: %s", d.state)
		}
		e.rec.Reset()
		e.db.teamDests[3] = []routing.Entry{{DestinationID: destTeamNotice, Condition: routing.ConditionAny}}
		e.db.groups[groupID].teams = []int64{3, teamPayments}
		e.render(t, e.leveled(groups.StatusFiring, "warning", true), groups.System, false, []int64{3, teamPayments},
			groups.Recorded{Seq: 5, Event: groups.EventTeamJoined, Loudness: groups.Quiet, Team: 3},
			joinedEvent(6, destTeamNotice, groups.StatusFiring))
		e.round(t)
		if c := e.published(t, destTeamNotice); c.Loudness != groups.Loud {
			t.Errorf("the team's join again %+v", c)
		}
	})
	t.Run("storm", func(t *testing.T) {
		e := entriesEnv(t)
		e.db.conditions[routeID][destCritical] = "any"
		e.route(t, e.changeOf(routeID, []int64{destCritical}, nil))
		e.round(t)
		e.route(t, e.setCondition(destCritical, ""))
		e.round(t)
		e.route(t, e.setCondition(destCritical, "critical"))
		e.db.storms[stormOfTheRoute] = &fakeStorm{id: stormOfTheRoute, route: routeID, started: business0,
			alertGroupCount: 25}
		ensured := e.db.calls["EnsureStormSummary"]
		e.db.groups[groupID].severity = "critical"
		g := e.leveled(groups.StatusFiring, "critical", true)
		g.Urgent = false
		e.render(t, g, groups.System, false, []int64{teamPayments},
			groups.Recorded{Seq: 5, Event: groups.EventSeverityRaised, Loudness: groups.Quiet},
			joinedEvent(6, destCritical, groups.StatusFiring))
		if d := e.deliveryOf(groupID, destCritical); d.heldBy != stormOfTheRoute ||
			e.db.calls["EnsureStormSummary"] == ensured {
			t.Errorf("joined again during a storm: held by %d, %d summaries", d.heldBy,
				e.db.calls["EnsureStormSummary"]-ensured)
		}
	})
}

// TestTeamEvaluatedAfterFall is C-26.FR-4 with C-25.FR-13: a Team that the evaluation of the Teams on a save brings to
// an Alert Group whose level fell from critical publishes it Quietly in the Destinations of that Team's entries only —
// never in a Destination of the Route or of another Team below critical, which the fall did not bring.
func TestTeamEvaluatedAfterFall(t *testing.T) {
	e := fallenEnv(t)
	criticalTwo(e)
	e.db.teamDests[3] = []routing.Entry{{DestinationID: 16, Condition: routing.ConditionAny}}
	e.db.groups[groupID].teams = []int64{3, teamPayments}
	e.render(t, e.leveled(groups.StatusFiring, "warning", true), groups.System, true, []int64{3, teamPayments},
		groups.Recorded{Seq: 5, Event: groups.EventTeamJoined, Loudness: groups.Quiet, Team: 3})
	e.round(t)
	if e.deliveryOf(groupID, destMM) != nil || e.deliveryOf(groupID, destTeamNotice) != nil {
		t.Errorf("the evaluated team published below critical: %+v", e.rec.Calls())
	}
	if c := e.published(t, 16); c.Loudness != groups.Quiet {
		t.Errorf("the evaluated team's destination %+v", c)
	}
}

// TestRouteSettingsAndLinksRerenderIsQuiet is C-12.FR-2, FR-3, FR-9, C-10.FR-6 and ADR-0018 in delivery: the
// re-render of the open Root messages after a change of a Route's language, Snooze durations or templates
// (route_message_settings) or of the Link rules and Lookup tables (organization_links) has no lifecycle event and is
// marked as a change of configuration. On a published Root message whose Desired state it changes, it queues one edit
// marked configuration only, which goes out Quietly with no Mention and no new message; the same rendering again
// changes nothing and sends nothing. On a Not delivered Publication that was never published, created Loud, it
// publishes it Quietly, once, and never Loud.
func TestRouteSettingsAndLinksRerenderIsQuiet(t *testing.T) {
	for _, c := range []struct{ kind, title string }{
		{groups.KindRouteMessageSettings + "/language", "диск заполнен"},
		{groups.KindRouteMessageSettings + "/snooze_durations", "disk full, snooze 1h 2h"},
		{groups.KindRouteMessageSettings + "/root_message", "disk full: custom body"},
		{groups.KindOrganizationLinks, "disk full, Dashboard"},
	} {
		t.Run(c.kind, func(t *testing.T) {
			rerender := func(t *testing.T, e *env) {
				t.Helper()
				if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring,
					c.title), Actor: groups.System, Configuration: true}); err != nil {
					t.Fatal(err)
				}
			}
			e := newEnv(t)
			e.enqueue(t, e.group(groups.StatusFiring, "disk full"), groups.System, created())
			e.round(t)
			e.rec.Reset()
			rerender(t, e)
			d := e.only(t)
			if d.state != "pending" || !d.configOnly {
				t.Fatalf("the delivery is %s, configuration only %v", d.state, d.configOnly)
			}
			e.round(t)
			calls := e.rec.Calls()
			if len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate || calls[0].Loudness != groups.Quiet ||
				len(calls[0].Mentions) != 0 || !strings.Contains(textOf(calls[0]), c.title) {
				t.Fatalf("calls %+v", calls)
			}
			if d := e.only(t); d.configOnly || d.state != "delivered" {
				t.Errorf("after the edit: %s, configuration only %v", d.state, d.configOnly)
			}
			version := e.only(t).version
			e.rec.Reset()
			rerender(t, e)
			e.round(t)
			if d := e.only(t); d.version != version || d.configOnly || len(e.rec.Calls()) != 0 {
				t.Errorf("a second run: version %d after %d, configuration only %v, calls %+v", d.version, version,
					d.configOnly, e.rec.Calls())
			}

			e = newEnv(t)
			e.enqueue(t, e.group(groups.StatusFiring, "disk full"), groups.System, created())
			nd := e.only(t)
			nd.state, nd.publishedAt = "not_delivered", nil
			rerender(t, e)
			if d := e.only(t); d.state != "pending" || d.loud.Bool {
				t.Fatalf("not delivered revived %s, loud %+v", d.state, d.loud)
			}
			e.round(t)
			if p := e.publications(); len(p) != 1 || p[0].Loudness != groups.Quiet || len(p[0].Mentions) != 0 ||
				!strings.Contains(textOf(p[0]), c.title) {
				t.Errorf("published %+v", p)
			}
		})
	}
}

// TestFooterUserRerenderIsQuiet is C-12.FR-12, C-11.FR-3 and ADR-0018 in delivery: the re-render of the open Root
// messages after a change of the name or the Account links of the user their footer names (user_name, account_links,
// service_account_name) has no lifecycle event and is marked as a change of configuration. On a published Root
// message whose footer the change alters — a new display name, a new username of the Account link that the footer's
// Mention writes, or a link that appears — it queues one edit marked configuration only, which goes out Quietly with
// the new footer, no Mention and no new message; the same rendering again sends nothing. On a Not delivered
// Publication that was never published, created Loud, it publishes it Quietly, once, with no Mention, never Loud.
func TestFooterUserRerenderIsQuiet(t *testing.T) {
	space := fmt.Sprintf("mattermost:%d", connID)
	for _, c := range []struct {
		name          string
		before, after *messages.FooterUser
	}{
		{groups.KindUserName, &messages.FooterUser{Name: "Alice", Username: "alice"},
			&messages.FooterUser{Name: "Alice Smith", Username: "alice"}},
		{groups.KindAccountLinks + "/username", &messages.FooterUser{Name: "Alice", Username: "alice"},
			&messages.FooterUser{Name: "Alice", Username: "alice.smith"}},
		{groups.KindAccountLinks + "/new link", &messages.FooterUser{Name: "Alice"},
			&messages.FooterUser{Name: "Alice", Username: "alice"}},
		{groups.KindAccountLinks + "/removed link", &messages.FooterUser{Name: "Alice", Username: "alice"},
			&messages.FooterUser{Name: "Alice"}},
		{groups.KindServiceAccountName, &messages.FooterUser{Name: "robot"}, &messages.FooterUser{Name: "terraform"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			renderer := stubRenderer{footer: &messages.FooterUser{}}
			footerEnv := func(t *testing.T) *env {
				t.Helper()
				e := newEnv(t)
				logger := logging.New(e.log, logging.LevelInfo)
				e.svc = delivery.New(delivery.Config{OrgID: orgID, Store: e.store, Business: e.business, Log: logger,
					Renderer: renderer})
				e.w.Renderer = renderer
				return e
			}
			set := func(u *messages.FooterUser) { *renderer.footer = *u }
			rerender := func(t *testing.T, e *env) {
				t.Helper()
				if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusAcknowledged,
					"disk full"), Actor: groups.System, Configuration: true}); err != nil {
					t.Fatal(err)
				}
			}
			// The footer names the user by the Mention of their link, or by their name without one.
			shows := func(m messages.Message) bool {
				if c.after.Username == "" {
					return m.FooterUsers == nil && m.Footer == "Acknowledged by "+c.after.Name
				}
				return m.FooterUsers[space] == *c.after && m.Footer == "Acknowledged by "+c.after.Name
			}
			e := footerEnv(t)
			set(c.before)
			e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
			e.round(t)
			e.rec.Reset()
			set(c.after)
			rerender(t, e)
			d := e.only(t)
			if d.state != "pending" || !d.configOnly {
				t.Fatalf("the delivery is %s, configuration only %v", d.state, d.configOnly)
			}
			e.round(t)
			calls := e.rec.Calls()
			if len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate || calls[0].Loudness != groups.Quiet ||
				len(calls[0].Mentions) != 0 || !shows(calls[0].Message) {
				t.Fatalf("calls %+v", calls)
			}
			version := e.only(t).version
			e.rec.Reset()
			rerender(t, e)
			e.round(t)
			if d := e.only(t); d.version != version || d.configOnly || len(e.rec.Calls()) != 0 {
				t.Errorf("a second run: version %d after %d, configuration only %v, calls %+v", d.version, version,
					d.configOnly, e.rec.Calls())
			}

			e = footerEnv(t)
			set(c.before)
			e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
			nd := e.only(t)
			nd.state, nd.publishedAt = "not_delivered", nil
			set(c.after)
			rerender(t, e)
			if d := e.only(t); d.state != "pending" || d.loud.Bool {
				t.Fatalf("not delivered revived %s, loud %+v", d.state, d.loud)
			}
			e.round(t)
			if p := e.publications(); len(p) != 1 || p[0].Loudness != groups.Quiet || len(p[0].Mentions) != 0 ||
				!shows(p[0].Message) {
				t.Errorf("published %+v", p)
			}
		})
	}
}

// TestResolvedRerenderEditsOnlyQueuedFinalEdit is C-12.FR-12 and C-26.FR-9 for a resolved Alert Group: the re-render
// of a change of configuration renders again a delivery whose final edit still waits, Quietly and keeping its place
// before the edits of configuration, so that the final edit shows the change once; it leaves a final edit that went
// out, a delivery Not delivered or withheld, and one whose final edit went out after the rendering listed its
// Destinations, as they are.
func TestResolvedRerenderEditsOnlyQueuedFinalEdit(t *testing.T) {
	rerender := func(t *testing.T, e *env, title string) {
		t.Helper()
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusResolved, title),
			Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	resolved := func(t *testing.T) (*env, *fakeDelivery) {
		t.Helper()
		e := newEnv(t)
		e.enqueue(t, e.group(groups.StatusFiring, "disk full"), groups.System, created())
		e.round(t)
		e.enqueue(t, e.group(groups.StatusResolved, "disk full"), groups.System,
			groups.Recorded{Seq: 2, Event: groups.EventResolved, Loudness: groups.Quiet})
		return e, e.only(t)
	}

	sent := func(e *env) []deliverytest.Call {
		return slices.DeleteFunc(e.rec.Calls(), func(c deliverytest.Call) bool {
			return c.Method != deliverytest.MethodUpdate && c.Method != deliverytest.MethodPublish
		})
	}

	e, d := resolved(t)
	version := d.version
	rerender(t, e, "disk full again")
	if d.state != "pending" || d.configOnly || d.version != version+1 {
		t.Fatalf("the queued final edit: %s, configuration only %v, version %d after %d", d.state, d.configOnly,
			d.version, version)
	}
	e.rec.Reset()
	e.round(t)
	ms := sent(e)
	if len(ms) != 1 || ms[0].Method != deliverytest.MethodUpdate || ms[0].Loudness != groups.Quiet ||
		len(ms[0].Mentions) != 0 || !slices.Contains(ms[0].Message.Lines, "#7 disk full again") {
		t.Fatalf("the final edit: %+v", ms)
	}

	for _, c := range []struct {
		name  string
		state string
		set   func(t *testing.T, e *env, d *fakeDelivery)
	}{
		{"delivered", "delivered", func(t *testing.T, e *env, _ *fakeDelivery) { e.round(t) }},
		{"not delivered", "not_delivered", func(_ *testing.T, _ *env, d *fakeDelivery) { d.state = "not_delivered" }},
		{"withheld", "withheld", func(_ *testing.T, _ *env, d *fakeDelivery) { d.state = "withheld" }},
		{"delivered meanwhile", "delivered", func(_ *testing.T, e *env, d *fakeDelivery) {
			e.db.before["EnsureDelivery"] = func() { d.state = "delivered" }
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, d := resolved(t)
			c.set(t, e, d)
			version := d.version
			e.rec.Reset()
			rerender(t, e, "disk full again")
			e.round(t)
			if d.state != c.state || d.version != version || len(sent(e)) != 0 {
				t.Errorf("%s, version %d after %d, calls %+v", d.state, d.version, version, e.rec.Calls())
			}
		})
	}

	// An Alert Group that resolved with no Destination, whose Route gained one since, is not published there by a
	// change of configuration: a re-render reaches only the final edits that wait.
	t.Run("destination added after the resolution", func(t *testing.T) {
		e := newEnv(t)
		e.db.routeDests[routeID] = nil
		e.enqueue(t, e.group(groups.StatusFiring, "disk full"), groups.System, created())
		e.enqueue(t, e.group(groups.StatusResolved, "disk full"), groups.System,
			groups.Recorded{Seq: 2, Event: groups.EventResolved, Loudness: groups.Quiet})
		e.db.routeDests[routeID] = []int64{destMM}
		rerender(t, e, "disk full again")
		e.round(t)
		if len(e.db.deliveries) != 0 || len(sent(e)) != 0 {
			t.Errorf("deliveries %d, calls %+v", len(e.db.deliveries), e.rec.Calls())
		}
	})
}

// TestFooterOfAnotherSpaceChangesNothing is C-12.FR-12 for a footer that names a user with Account links in several
// identity spaces: the hash of the Desired state of a Root message covers only the footer of its Destination's space,
// so a link that appears, changes or goes in another space — a Telegram account, for a Mattermost Destination —
// changes no hash and edits nothing there, while the Mattermost footer, which mentions the user's Mattermost account,
// is kept; the stored message is refreshed with the new Telegram footer, without a send.
func TestFooterOfAnotherSpaceChangesNothing(t *testing.T) {
	space := fmt.Sprintf("mattermost:%d", connID)
	renderer := stubRenderer{footer: &messages.FooterUser{Name: "Alice", Username: "alice"},
		elsewhere: &messages.FooterUser{}}
	e := newEnv(t)
	e.svc = delivery.New(delivery.Config{OrgID: orgID, Store: e.store, Business: e.business,
		Log: logging.New(e.log, logging.LevelInfo), Renderer: renderer})
	e.w.Renderer = renderer
	e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
	e.round(t)
	calls := e.rec.Calls()
	if len(calls) != 1 || calls[0].Message.FooterUsers[space] != *renderer.footer ||
		len(calls[0].Message.FooterUsers) != 1 || len(calls[0].Message.Footers) != 1 {
		t.Fatalf("the publication %+v", calls)
	}
	for _, link := range []messages.FooterUser{{Name: "Alice", ExternalID: "7001"}, {Name: "Alice", ExternalID: "7002"},
		{}} {
		*renderer.elsewhere = link
		version := e.only(t).version
		e.rec.Reset()
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusAcknowledged,
			"disk full"), Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
		e.round(t)
		if d := e.only(t); d.version != version || d.configOnly || len(e.rec.Calls()) != 0 {
			t.Errorf("a telegram link %+v: version %d after %d, configuration only %v, calls %+v", link, d.version,
				version, d.configOnly, e.rec.Calls())
		}
		// The stored message keeps the Telegram footer as it is now, for a send after a change of the Connection.
		if d := e.only(t); (link.ExternalID != "") != bytes.Contains(d.payload, []byte(`"telegram"`)) ||
			(link.ExternalID != "" && !bytes.Contains(d.payload, []byte(link.ExternalID))) {
			t.Errorf("a telegram link %+v: the stored message %s", link, d.payload)
		}
	}
}

// TestFooterAfterConnectionChange is C-12.FR-12 for a Destination moved to another Connection: the stored Desired state
// keeps the footer of every identity space and the adapter writes the one of the Destination's Connection when it
// sends, so a Publication queued before the change and sent after it mentions the user as the new Connection's
// messenger knows them. A Root message published before the change is edited once, Quietly, into the new space's
// footer at its first rendering after the change, whose hash covers the new space; a second rendering edits nothing.
func TestFooterAfterConnectionChange(t *testing.T) {
	moved := int64(connID + 1)
	space := func(c deliverytest.Call) string {
		return mentions.IdentitySpace(c.Destination.Type, c.Destination.Connection)
	}
	mention := func(c deliverytest.Call) string {
		return c.Message.WithFooterIn(space(c), func(u mentions.User) string { return "@" + u.Username }).FooterMention
	}
	footerEnv := func(t *testing.T) *env {
		t.Helper()
		renderer := stubRenderer{footer: &messages.FooterUser{Name: "Alice", Username: "alice"},
			others: map[string]messages.FooterUser{fmt.Sprintf("mattermost:%d", moved): {Name: "Alice",
				Username: "alice.other"}}}
		e := newEnv(t)
		e.svc = delivery.New(delivery.Config{OrgID: orgID, Store: e.store, Business: e.business,
			Log: logging.New(e.log, logging.LevelInfo), Renderer: renderer})
		e.w.Renderer = renderer
		return e
	}
	rerender := func(t *testing.T, e *env) {
		t.Helper()
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusAcknowledged,
			"disk full"), Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}

	e := footerEnv(t)
	e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
	e.db.dests[destMM].connection = &moved
	e.round(t)
	if p := e.publications(); len(p) != 1 || mention(p[0]) != "@alice.other" {
		t.Fatalf("a publication queued before the change: %+v", p)
	}

	e = footerEnv(t)
	e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
	e.round(t)
	if p := e.publications(); len(p) != 1 || mention(p[0]) != "@alice" {
		t.Fatalf("the publication before the change: %+v", p)
	}
	e.db.dests[destMM].connection = &moved
	e.rec.Reset()
	rerender(t, e)
	if d := e.only(t); d.state != "pending" || !d.configOnly {
		t.Fatalf("the first rendering after the change: %s, configuration only %v", d.state, d.configOnly)
	}
	e.round(t)
	calls := e.rec.Calls()
	if len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate || calls[0].Loudness != groups.Quiet ||
		len(calls[0].Mentions) != 0 || mention(calls[0]) != "@alice.other" {
		t.Fatalf("the edit after the change: %+v", calls)
	}
	e.rec.Reset()
	rerender(t, e)
	e.round(t)
	if len(e.rec.Calls()) != 0 {
		t.Errorf("a second rendering: %+v", e.rec.Calls())
	}
}

// footerSpacesEnv is the environment of the footer tests across identity spaces: the renderer r names Alice in the
// footer of an acknowledged Alert Group, and mention and footer are the Mention and the footer of a call as its
// adapter writes them in the identity space of the Destination it went to.
func footerSpacesEnv(t *testing.T, r stubRenderer) *env {
	t.Helper()
	e := newEnv(t)
	e.svc = delivery.New(delivery.Config{OrgID: orgID, Store: e.store, Business: e.business,
		Log: logging.New(e.log, logging.LevelInfo), Renderer: r})
	e.w.Renderer = r
	return e
}

func footerLaidOut(c deliverytest.Call) messages.Message {
	space := mentions.IdentitySpace(c.Destination.Type, c.Destination.Connection)
	return c.Message.WithFooterIn(space, func(u mentions.User) string { return "@" + u.Username })
}

// reRender renders the acknowledged Alert Group "disk fuller" of the footer tests again without a lifecycle event, as
// the run of an open_group_updates row does.
func reRender(t *testing.T, e *env) {
	t.Helper()
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusAcknowledged, "disk fuller"),
		Actor: groups.System, Configuration: true}); err != nil {
		t.Fatal(err)
	}
}

// edits are the edits of Root messages among calls.
func edits(calls []deliverytest.Call) []deliverytest.Call {
	var out []deliverytest.Call
	for _, c := range calls {
		if c.Method == deliverytest.MethodUpdate {
			out = append(out, c)
		}
	}
	return out
}

// TestFooterAfterUnlinkAndConnectionChange is the case of #549, C-12.FR-12, in delivery: the footer names Alice, who
// has an Account link only in the identity space of Connection B, on a Root message of a Destination of Connection A,
// where the footer names her by her name. She removes that link while an edit of the Root message is queued; the
// re-render of the link change alters nothing that A shows, so the hash stays and nothing is sent, but the stored
// message is refreshed without her footer of B. The Destination then moves to B. Whether the queued edit goes out
// before or after the re-render of the move, it names her by her name with no Mention, and the re-render of the move,
// whose footer of B reads as the footer of A, edits nothing more: one edit in all. A second rendering edits nothing.
func TestFooterAfterUnlinkAndConnectionChange(t *testing.T) {
	moved := int64(connID + 1)
	other := fmt.Sprintf("mattermost:%d", moved)
	for _, c := range []struct {
		name      string
		sentFirst bool
	}{{"the queued edit sent before the re-render", true}, {"the re-render before the queued edit", false}} {
		t.Run(c.name, func(t *testing.T) {
			renderer := stubRenderer{footer: &messages.FooterUser{Name: "Alice"},
				others: map[string]messages.FooterUser{other: {Name: "Alice", Username: "alice.other"}}}
			e := footerSpacesEnv(t, renderer)
			e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
			e.round(t)
			if p := e.publications(); len(p) != 1 || footerLaidOut(p[0]).FooterMention != "" ||
				footerLaidOut(p[0]).Footer != "Acknowledged by Alice" {
				t.Fatalf("the publication in A: %+v", p)
			}
			e.enqueue(t, e.group(groups.StatusAcknowledged, "disk fuller"), groups.System,
				groups.Recorded{Seq: 2, Event: groups.EventAcknowledged})
			queued := e.only(t).version
			delete(renderer.others, other)
			reRender(t, e)
			if d := e.only(t); d.version != queued || d.state != "pending" || d.configOnly ||
				bytes.Contains(d.payload, []byte("alice.other")) {
				t.Fatalf("the link change in A: version %d after %d, %s, configuration only %v, payload %s",
					d.version, queued, d.state, d.configOnly, d.payload)
			}

			e.db.dests[destMM].connection = &moved
			e.rec.Reset()
			if c.sentFirst {
				e.round(t)
			}
			reRender(t, e)
			e.round(t)
			calls := edits(e.rec.Calls())
			if len(calls) != 1 || calls[0].Loudness != groups.Quiet || len(calls[0].Mentions) != 0 ||
				footerLaidOut(calls[0]).FooterMention != "" || footerLaidOut(calls[0]).Footer != "Acknowledged by Alice" ||
				!strings.Contains(textOf(calls[0]), "disk fuller") || *calls[0].Destination.Connection != moved {
				t.Fatalf("the edits around the move: %+v", e.rec.Calls())
			}
			e.rec.Reset()
			reRender(t, e)
			e.round(t)
			if len(e.rec.Calls()) != 0 {
				t.Errorf("a second rendering: %+v", e.rec.Calls())
			}
		})
	}
}

// TestFooterAfterStaleSendAndConnectionChange is C-12.FR-12 for the sends that come before the re-render of a change of
// Account links: Alice, linked only in B, removes that link while an edit of a Root message of A is queued. In the
// first case the Destination moves to B before any re-render runs, and the queued edit goes out with the footer of B
// that the stored message still has, her old Mention; the hash covers only the footer of the Destination's space, and
// both spaces now read the same, yet the next rendering finds that the stored message reads otherwise in B and makes
// the delivery due, so one Quiet edit with no Mention names her by her name. In the second case the queued edit goes
// out in A before the re-render runs and the Destination moves after it: what it showed was right, and the next
// rendering may edit once more, with the same footer. Either way the last edit is right, and a second rendering edits
// nothing.
func TestFooterAfterStaleSendAndConnectionChange(t *testing.T) {
	moved := int64(connID + 1)
	other := fmt.Sprintf("mattermost:%d", moved)
	for _, c := range []struct {
		name       string
		movedFirst bool
		stale      string
	}{{"moved before the send", true, "@alice.other"}, {"sent in A before the move", false, ""}} {
		t.Run(c.name, func(t *testing.T) {
			renderer := stubRenderer{footer: &messages.FooterUser{Name: "Alice"},
				others: map[string]messages.FooterUser{other: {Name: "Alice", Username: "alice.other"}}}
			e := footerSpacesEnv(t, renderer)
			e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
			e.round(t)
			e.enqueue(t, e.group(groups.StatusAcknowledged, "disk fuller"), groups.System,
				groups.Recorded{Seq: 2, Event: groups.EventAcknowledged})
			delete(renderer.others, other)
			e.rec.Reset()
			if c.movedFirst {
				e.db.dests[destMM].connection = &moved
			}
			e.round(t)
			if calls := edits(e.rec.Calls()); len(calls) != 1 || footerLaidOut(calls[0]).FooterMention != c.stale {
				t.Fatalf("the queued edit before the re-render: %+v", e.rec.Calls())
			}
			e.db.dests[destMM].connection = &moved
			e.rec.Reset()
			reRender(t, e)
			if d := e.only(t); c.movedFirst && (d.state != "pending" || !d.configOnly) {
				t.Fatalf("the re-render after the stale send: %s, configuration only %v", d.state, d.configOnly)
			}
			e.round(t)
			calls := edits(e.rec.Calls())
			if c.movedFirst && len(calls) != 1 || len(calls) > 1 {
				t.Fatalf("the edits of the re-render: %+v", e.rec.Calls())
			}
			for _, call := range calls {
				if call.Loudness != groups.Quiet || len(call.Mentions) != 0 || footerLaidOut(call).FooterMention != "" ||
					footerLaidOut(call).Footer != "Acknowledged by Alice" {
					t.Errorf("the edit of the re-render: %+v", call)
				}
			}
			e.rec.Reset()
			reRender(t, e)
			e.round(t)
			if len(e.rec.Calls()) != 0 {
				t.Errorf("a second rendering: %+v", e.rec.Calls())
			}
		})
	}
}

// TestFooterRepairDuringStaleSend is C-12.FR-12 for the race of the repair with the stale send it repairs: the queued
// edit goes out after the move with Alice's old Mention of B, and the re-render that finds the stored message reading
// otherwise in B commits while that call is in flight. The call then records the hash it was sent with, but the
// re-render stored the repair hash of that hash, which no call was sent with, so the next call edits the Root message
// once more, Quietly, with no Mention; a second rendering edits nothing.
func TestFooterRepairDuringStaleSend(t *testing.T) {
	moved := int64(connID + 1)
	other := fmt.Sprintf("mattermost:%d", moved)
	renderer := stubRenderer{footer: &messages.FooterUser{Name: "Alice"},
		others: map[string]messages.FooterUser{other: {Name: "Alice", Username: "alice.other"}}}
	e := footerSpacesEnv(t, renderer)
	e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
	e.round(t)
	e.enqueue(t, e.group(groups.StatusAcknowledged, "disk fuller"), groups.System,
		groups.Recorded{Seq: 2, Event: groups.EventAcknowledged})
	delete(renderer.others, other)
	e.db.dests[destMM].connection = &moved
	e.rec.Reset()
	e.rec.Script(deliverytest.MethodUpdate, deliverytest.Answer{Outcome: deliverytest.OK().Outcome,
		Then: func() { reRender(t, e) }})
	e.round(t)
	e.round(t)
	calls := edits(e.rec.Calls())
	if len(calls) != 2 || footerLaidOut(calls[0]).FooterMention != "@alice.other" ||
		calls[1].Loudness != groups.Quiet || len(calls[1].Mentions) != 0 ||
		footerLaidOut(calls[1]).FooterMention != "" || footerLaidOut(calls[1]).Footer != "Acknowledged by Alice" {
		t.Fatalf("the stale edit and its repair: %+v", e.rec.Calls())
	}
	if d := e.only(t); d.state != "delivered" {
		t.Fatalf("the delivery is %s", d.state)
	}
	e.rec.Reset()
	reRender(t, e)
	e.round(t)
	if len(e.rec.Calls()) != 0 {
		t.Errorf("a second rendering: %+v", e.rec.Calls())
	}
}

// TestConnectionChangeWithTheSameFooter is C-12.FR-12 for a move whose footer reads the same in the new identity
// space: a user without an Account link in either Connection, or an Alert Group whose footer names nobody. The
// re-render of the move edits nothing, so a Root message that the new Connection cannot edit is left as it is.
func TestConnectionChangeWithTheSameFooter(t *testing.T) {
	moved := int64(connID + 1)
	for _, status := range []groups.Status{groups.StatusAcknowledged, groups.StatusFiring} {
		e := footerSpacesEnv(t, stubRenderer{footer: &messages.FooterUser{Name: "Alice"},
			elsewhere: &messages.FooterUser{Name: "Alice", ExternalID: "7001"}})
		e.enqueue(t, e.group(status, "disk full"), groups.System, created())
		e.round(t)
		version := e.only(t).version
		e.db.dests[destMM].connection = &moved
		e.rec.Reset()
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(status, "disk full"),
			Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
		e.round(t)
		if d := e.only(t); d.version != version || d.state != "delivered" || len(e.rec.Calls()) != 0 {
			t.Errorf("%s: version %d after %d, %s, calls %+v", status, d.version, version, d.state, e.rec.Calls())
		}
	}
}

// TestConnectionChangeRerenderIsQuiet is ADR-0018 and C-11.FR-10 for the re-render of a change of a Destination's
// Connection: on a Not delivered Publication that was never published, created Loud, the re-render, marked as a change
// of configuration, publishes it once, Quietly, with no Mention, in the new Connection's footer, never Loud.
func TestConnectionChangeRerenderIsQuiet(t *testing.T) {
	moved := int64(connID + 1)
	renderer := stubRenderer{footer: &messages.FooterUser{Name: "Alice", Username: "alice"},
		others: map[string]messages.FooterUser{fmt.Sprintf("mattermost:%d", moved): {Name: "Alice",
			Username: "alice.other"}}}
	e := newEnv(t)
	e.svc = delivery.New(delivery.Config{OrgID: orgID, Store: e.store, Business: e.business,
		Log: logging.New(e.log, logging.LevelInfo), Renderer: renderer})
	e.w.Renderer = renderer
	e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
	nd := e.only(t)
	if !nd.loud.Bool {
		t.Fatalf("the publication was not created loud: %+v", nd.loud)
	}
	nd.state, nd.publishedAt = "not_delivered", nil
	e.db.dests[destMM].connection = &moved
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusAcknowledged,
		"disk full"), Actor: groups.System, Configuration: true}); err != nil {
		t.Fatal(err)
	}
	if d := e.only(t); d.state != "pending" || d.loud.Bool || d.configOnly {
		t.Fatalf("not delivered revived %s, loud %+v, configuration only %v", d.state, d.loud, d.configOnly)
	}
	e.round(t)
	p := e.publications()
	if len(p) != 1 || p[0].Loudness != groups.Quiet || len(p[0].Mentions) != 0 {
		t.Fatalf("published %+v", p)
	}
	space := mentions.IdentitySpace(p[0].Destination.Type, p[0].Destination.Connection)
	if m := p[0].Message.WithFooterIn(space, func(u mentions.User) string { return "@" + u.Username }); m.FooterMention !=
		"@alice.other" {
		t.Errorf("the footer of the publication mentions %q", m.FooterMention)
	}
}

// withTelegramFooter is a stored message with a footer in the identity space of Telegram besides what it has.
func withTelegramFooter(t *testing.T, payload []byte) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(payload, &m); err != nil {
		t.Fatal(err)
	}
	m["footers"] = map[string]string{"telegram": "Acknowledged by someone"}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestStoredMessageRefreshAndRepair is C-12.FR-12 on the stored Desired state of a Root message whose rendering has
// its hash: a stored message that differs only in the footers of other identity spaces is replaced without a new
// version, a send or a new hash; one of a published Root message that reads otherwise in the Destination's space, as
// an unreadable one, is due again, Quietly and marked configuration only, with the repair hash for the new
// version, edited once, and then left alone. Two repairs before the worker sends make two repair hashes, neither of
// them the hash the Root message was sent with, so it is still edited once; a later repair is edited again. A
// rendering without a footer reads no stored message.
func TestStoredMessageRefreshAndRepair(t *testing.T) {
	e := footerSpacesEnv(t, stubRenderer{footer: &messages.FooterUser{Name: "Alice"}})
	render := func(t *testing.T) {
		t.Helper()
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusAcknowledged,
			"disk full"), Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
	e.round(t)
	d := e.only(t)
	version, hash := d.version, bytes.Clone(d.hash)

	d.payload = withTelegramFooter(t, d.payload)
	e.rec.Reset()
	render(t)
	e.round(t)
	if d.version != version || !bytes.Equal(d.hash, hash) || bytes.Contains(d.payload, []byte("telegram")) ||
		len(e.rec.Calls()) != 0 || e.db.calls["RefreshDesiredMessage"] != 1 {
		t.Fatalf("a refresh: version %d after %d, payload %s, calls %+v", d.version, version, d.payload, e.rec.Calls())
	}

	for i, repairs := range []int{2, 1} {
		marks := map[string]bool{string(hash): true}
		for range repairs {
			d.payload = []byte(`{`)
			render(t)
			if marks[string(d.hash)] || d.state != "pending" || !d.configOnly {
				t.Fatalf("round %d: %s, configuration only %v, loud %v, hash new %v", i, d.state, d.configOnly,
					d.loud.Bool, !marks[string(d.hash)])
			}
			marks[string(d.hash)] = true
		}
		version = d.version
		e.rec.Reset()
		e.round(t)
		if calls := e.rec.Calls(); len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate ||
			calls[0].Loudness != groups.Quiet || d.state != "delivered" {
			t.Fatalf("round %d: %s, calls %+v", i, d.state, calls)
		}
		e.rec.Reset()
		render(t)
		e.round(t)
		if d.version != version || len(e.rec.Calls()) != 0 {
			t.Fatalf("after round %d: version %d, calls %+v", i, d.version, e.rec.Calls())
		}
	}

	f := newEnv(t)
	f.enqueue(t, f.group(groups.StatusFiring, "disk full"), groups.System, created())
	f.only(t).payload = []byte(`{`)
	if err := f.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: f.group(groups.StatusFiring, "disk full"),
		Actor: groups.System, Configuration: true}); err != nil || f.db.calls["GetDesiredMessage"] != 0 {
		t.Errorf("a rendering without a footer: %v, %d reads", err, f.db.calls["GetDesiredMessage"])
	}
}

// TestRepairOfAnAlertRendering is ADR-0018 and C-11.FR-3 for a repair that a rendering of Alerts finds: alice's link
// of B goes with no re-render, the Destination moves to B, and a rendering whose only event is alert_continued has the
// stored hash. On a Loud Publication that was Not delivered and never published, nothing was ever shown, so the stored
// message is only refreshed: no new version, still Not delivered and Loud. On a published Root message whose stored
// footer of B reads otherwise, the delivery is due again, Quietly, marked configuration only, and the edit goes out
// Quietly with no Mention.
func TestRepairOfAnAlertRendering(t *testing.T) {
	moved := int64(connID + 1)
	other := fmt.Sprintf("mattermost:%d", moved)
	continued := groups.Recorded{Seq: 2, Event: groups.EventAlertContinued, Loudness: groups.Quiet}
	for _, published := range []bool{false, true} {
		t.Run(fmt.Sprintf("published %v", published), func(t *testing.T) {
			renderer := stubRenderer{footer: &messages.FooterUser{Name: "Alice"},
				others: map[string]messages.FooterUser{other: {Name: "Alice", Username: "alice.other"}}}
			e := footerSpacesEnv(t, renderer)
			e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
			d := e.only(t)
			if published {
				e.round(t)
			} else {
				d.state, d.publishedAt = "not_delivered", nil
			}
			version, loud := d.version, d.loud
			delete(renderer.others, other)
			e.db.dests[destMM].connection = &moved
			e.rec.Reset()
			e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, continued)
			if !published {
				if d.version != version || d.state != "not_delivered" || d.loud != loud ||
					bytes.Contains(d.payload, []byte("alice.other")) {
					t.Fatalf("never published: %s, version %d after %d, loud %+v, payload %s", d.state, d.version,
						version, d.loud, d.payload)
				}
				return
			}
			if d.version != version+1 || d.state != "pending" || !d.configOnly || d.loud != loud {
				t.Fatalf("published: %s, version %d after %d, configuration only %v, loud %+v", d.state, d.version,
					version, d.configOnly, d.loud)
			}
			e.round(t)
			if calls := edits(e.rec.Calls()); len(calls) != 1 || calls[0].Loudness != groups.Quiet ||
				len(calls[0].Mentions) != 0 || footerLaidOut(calls[0]).FooterMention != "" {
				t.Errorf("the repair: %+v", e.rec.Calls())
			}
		})
	}
}

// TestFooterRepairWhenTheMoveCommitsDuringTheRender is C-12.FR-12 for a re-render that read the Destination before a
// change of its Connection committed: the run of Alice's unlink of B reads the Destination in A, then the move to B
// commits and the worker sends the queued edit in B with her old Mention, and only then does the run lock the delivery.
// It compares the stored message in the space of the Destination as it is after the lock, B, finds the stale Mention
// and makes the delivery due again, so the Root message is edited once more, Quietly, with no Mention; the walk of
// the move then edits nothing.
func TestFooterRepairWhenTheMoveCommitsDuringTheRender(t *testing.T) {
	moved := int64(connID + 1)
	other := fmt.Sprintf("mattermost:%d", moved)
	renderer := stubRenderer{footer: &messages.FooterUser{Name: "Alice"},
		others: map[string]messages.FooterUser{other: {Name: "Alice", Username: "alice.other"}}}
	e := footerSpacesEnv(t, renderer)
	e.enqueue(t, e.group(groups.StatusAcknowledged, "disk full"), groups.System, created())
	e.round(t)
	e.enqueue(t, e.group(groups.StatusAcknowledged, "disk fuller"), groups.System,
		groups.Recorded{Seq: 2, Event: groups.EventAcknowledged})
	delete(renderer.others, other)
	e.rec.Reset()
	e.db.before["EnsureDelivery"] = func() {
		e.db.before["EnsureDelivery"] = nil
		e.db.mu.Lock()
		e.db.dests[destMM].connection = &moved
		e.db.mu.Unlock()
		e.round(t)
	}
	reRender(t, e)
	if calls := edits(e.rec.Calls()); len(calls) != 1 || footerLaidOut(calls[0]).FooterMention != "@alice.other" {
		t.Fatalf("the edit sent during the re-render: %+v", e.rec.Calls())
	}
	if d := e.only(t); d.state != "pending" || !d.configOnly {
		t.Fatalf("the re-render after the move: %s, configuration only %v", d.state, d.configOnly)
	}
	e.rec.Reset()
	reRender(t, e)
	e.round(t)
	calls := edits(e.rec.Calls())
	if len(calls) != 1 || calls[0].Loudness != groups.Quiet || len(calls[0].Mentions) != 0 ||
		footerLaidOut(calls[0]).FooterMention != "" || footerLaidOut(calls[0]).Footer != "Acknowledged by Alice" {
		t.Fatalf("the repair: %+v", e.rec.Calls())
	}
}

// TestFooterRepairDuringStalePublication is C-12.FR-12 and ADR-0018 for a Publication in flight: the Publication of an
// acknowledged Alert Group goes out after the move to B with Alice's old Mention of B, and the re-render that finds it
// commits while the call is in flight, before the Publication is recorded. A Publication started and still pending
// may be shown, so the delivery is due again, without changing the loudness of the Publication; once it is recorded,
// the Root message is edited, Quietly, with no Mention, and a second rendering edits nothing.
func TestFooterRepairDuringStalePublication(t *testing.T) {
	moved := int64(connID + 1)
	other := fmt.Sprintf("mattermost:%d", moved)
	renderer := stubRenderer{footer: &messages.FooterUser{Name: "Alice"},
		others: map[string]messages.FooterUser{other: {Name: "Alice", Username: "alice.other"}}}
	e := footerSpacesEnv(t, renderer)
	e.enqueue(t, e.group(groups.StatusAcknowledged, "disk fuller"), groups.System, created())
	d := e.only(t)
	loud := d.loud
	delete(renderer.others, other)
	e.db.dests[destMM].connection = &moved
	e.rec.Reset()
	var during *fakeDelivery
	e.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: deliverytest.OK().Outcome,
		Then: func() {
			reRender(t, e)
			cp := *d
			during = &cp
		}})
	e.round(t)
	if during == nil || during.state != "pending" || during.version != 2 || during.loud != loud {
		t.Fatalf("the re-render during the publication: %+v", during)
	}
	e.round(t)
	calls := e.rec.Calls()
	if len(calls) != 2 || calls[0].Method != deliverytest.MethodPublish ||
		footerLaidOut(calls[0]).FooterMention != "@alice.other" || calls[1].Method != deliverytest.MethodUpdate ||
		calls[1].Loudness != groups.Quiet || len(calls[1].Mentions) != 0 || footerLaidOut(calls[1]).FooterMention != "" {
		t.Fatalf("the publication and its repair: %+v", calls)
	}
	e.rec.Reset()
	reRender(t, e)
	e.round(t)
	if len(e.rec.Calls()) != 0 || d.state != "delivered" {
		t.Errorf("a second rendering: %s, %+v", d.state, e.rec.Calls())
	}
}

// TestEnqueueUnreached is C-32.FR-5, C-34.FR-14 and FR-18: the creation of an Alert Group that no Destination reaches,
// or only Broken ones, reports it unreached, so that its Escalation chains start at once, and so does the release of
// an open Alert Group never published, whose chains then start when it stops being kept back; one that a healthy
// Destination reaches and the release of one published before report nothing. Detach is in TestEnqueueDetachUnreached.
func TestEnqueueUnreached(t *testing.T) {
	render := func(e *env, g *groups.Group, events ...groups.Recorded) bool {
		got := false
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System, Events: events,
			Teams: []int64{teamPayments}, Released: releasedOf(g, events),
			Unreached: func() { got = true }}); err != nil {
			t.Fatal(err)
		}
		return got
	}
	unreached := func(e *env, level string, events ...groups.Recorded) bool {
		return render(e, e.leveled(groups.StatusFiring, level, false), events...)
	}
	release := endedEvent(5, groups.StatusFiring, groups.CauseWindowEnded)
	if e := reachEnv(t); render(e, e.leveled(groups.StatusFiring, "warning", false), release) {
		t.Error("a release reached by healthy destinations")
	}
	e := reachEnv(t)
	for id := range e.db.dests {
		e.breakDest(id, "503")
	}
	if !render(e, e.leveled(groups.StatusFiring, "warning", false), release) {
		t.Error("the release of an alert group never published, only broken destinations: not reported")
	}
	if e := reachEnv(t); func() bool {
		for id := range e.db.dests {
			e.breakDest(id, "503")
		}
		return render(e, e.leveled(groups.StatusFiring, "warning", true), release)
	}() {
		t.Error("the release of an alert group published before reported")
	}
	if e := reachEnv(t); unreached(e, "warning", created()) {
		t.Error("reached by healthy destinations")
	}
	e = reachEnv(t)
	e.breakDest(destMM, "503")
	e.breakDest(destTeamNotice, "503")
	if !unreached(e, "warning", created()) {
		t.Error("only broken destinations: not reported")
	}
	e = reachEnv(t)
	for id := range e.db.dests {
		e.breakDest(id, "503")
	}
	if unreached(e, "warning") {
		t.Error("a rendering without the creation reported")
	}
	// No Destination's condition meets the level: none reaches it.
	e = reachEnv(t)
	r := e.db.routes[routeID]
	r.toTeams = false
	e.db.routes[routeID] = r
	e.breakDest(destMM, "503")
	if !unreached(e, "warning", created()) {
		t.Error("no destination reaches it: not reported")
	}
}

// TestEnqueueDetachUnreached is C-37.FR-6 and FR-8: a Detach of an Alert Group first released on Attach reports
// it unreached once if it still has no Destination that can publish it, as does a later return to firing.
func TestEnqueueDetachUnreached(t *testing.T) {
	for _, c := range []struct {
		name      string
		actor     groups.Actor
		event     groups.Event
		health    string
		published bool
		kept      bool
		want      int
	}{
		{"no destination", person, groups.EventDetached, "", false, false, 1},
		{"only broken", groups.System, groups.EventDetached, "broken", false, false, 1},
		{"waiting for publication", person, groups.EventDetached, "healthy", false, false, 0},
		{"kept back again", person, groups.EventDetached, "", false, true, 0},
		{"published before", groups.System, groups.EventDetached, "broken", true, false, 0},
		{"snooze ended", groups.System, groups.EventSnoozeEnded, "broken", false, false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			switch c.health {
			case "":
				e.db.routeDests[routeID] = nil
			case "broken":
				e.breakDest(destMM, "503")
			}
			g := e.leveled(groups.StatusFiring, "warning", c.published)
			if !c.published && c.event == groups.EventDetached {
				e.renderKeptBack(t, g, nil, created(), maintenanceStarted(2))
				e.releaseKeptBack(g)
				e.enqueue(t, g, groups.System, quiet(endedEvent(4, g.Status, groups.CauseAttached)))
			}
			events := []groups.Recorded{{Seq: 5, Event: c.event, Loudness: groups.Quiet}}
			if c.kept {
				g.KeptBack = true
				events = append(events, maintenanceStarted(6))
			}
			calls := 0
			if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: c.actor, Events: events,
				KeptBack: g.KeptBack, Attached: c.event == groups.EventDetached, Unreached: func() { calls++ }}); err != nil {
				t.Fatal(err)
			}
			if calls != c.want {
				t.Errorf("Unreached called %d times, want %d", calls, c.want)
			}
		})
	}
}

// unlist leaves the Loud events off the Route of the fixtures (route.loud_events).
func (e *env) unlist(events ...string) {
	r := e.db.routes[routeID]
	r.unlisted = events
	e.db.routes[routeID] = r
}

// quiet is the event recorded Quiet, without Mentions, as on a Route that does not list its Loud event.
func quiet(r groups.Recorded) groups.Recorded {
	r.Loudness, r.Mentions = groups.Quiet, nil
	return r
}

// TestQuietEventsDelivered is C-36.FR-3, C-36.AC-2 and C-28.FR-4 in delivery: an event recorded Quiet appears as its
// row says, Quietly. A Quiet created is the same new Root message, Quiet and without Mentions; a Quiet alerts_added of
// a firing Alert Group the same Thread reply, Quiet, without Mentions and batched as a Loud one; neither asks the
// Mentioner, so the Destination's Mention entries for their Loud events mention nobody and stay as they are. A Thread
// reply queued before the Route dropped its Loud event keeps the loudness and Mentions it was queued with when it is
// sent after the save (C-36.FR-4, AC-4).
func TestQuietEventsDelivered(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit = 600
	m := &fakeMentioner{}
	e.w.Mentions = m
	e.unlist(mentions.KindNewAlertGroup, mentions.KindNewAlerts)
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, quiet(created()))
	e.round(t)
	if c := e.published(t, destMM); c.Loudness != groups.Quiet || len(c.Mentions) != 0 || len(c.Targets) != 0 {
		t.Errorf("publication %+v", c)
	}
	if d := e.only(t); !d.loud.Valid || d.loud.Bool {
		t.Errorf("delivery %+v", d)
	}
	e.rec.Reset()
	added := quiet(groups.Recorded{Seq: 2, Event: groups.EventAlertsAdded, Variant: groups.VariantFiring,
		Fingerprints: []string{"fp2"}})
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, added)
	e.business.Advance(10 * time.Second)
	added.Seq, added.Fingerprints = 3, []string{"fp3"}
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, added)
	replies := e.repliesTo(destMM)
	if len(replies) != 2 || replies[0].loudness != "quiet" || len(replies[0].mentions) != 0 ||
		replies[1].state != "collecting" || replies[1].loudness != "quiet" {
		t.Fatalf("replies %+v %+v", replies[0], replies[len(replies)-1])
	}
	e.round(t)
	calls := e.rec.Calls()
	if len(calls) != 1 || calls[0].Method != deliverytest.MethodReply || calls[0].Loudness != groups.Quiet ||
		len(calls[0].Mentions) != 0 || len(calls[0].Targets) != 0 {
		t.Errorf("reply %+v", calls)
	}
	if len(m.reqs) != 0 {
		t.Errorf("quiet events asked for mentions %+v", m.reqs)
	}

	// A Reopen recorded Loud before the Route dropped reopen keeps its loudness when its reply is sent after the save.
	e.rec.Reset()
	e.business.Advance(2 * time.Minute)
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, groups.Recorded{Seq: 4,
		Event: groups.EventReopened, Variant: groups.VariantFiring, Loudness: groups.Loud,
		Mentions: []groups.Mention{groups.MentionReopen}})
	e.unlist(mentions.KindNewAlertGroup, mentions.KindNewAlerts, mentions.KindReopen)
	e.round(t)
	calls = slices.DeleteFunc(e.rec.Calls(), func(c deliverytest.Call) bool {
		return !strings.Contains(textOf(c), "reopened")
	})
	if len(calls) != 1 || calls[0].Method != deliverytest.MethodReply || calls[0].Loudness != groups.Loud ||
		!slices.Equal(calls[0].Mentions, []groups.Mention{groups.MentionReopen}) || len(m.reqs) != 1 {
		t.Errorf("the reopen recorded before the save %+v, requests %+v", calls, m.reqs)
	}
}

// TestFirstPublicationFollowsTheRoute is C-36.FR-2 to FR-4 for the Publications that are part of the first one: a
// Destination that a Team adds before the first Publication of an Alert Group is published with it, as its created was
// recorded on the Route — Loud with new_alert_group where the Route lists new_alert_group and Quiet without Mentions
// where it does not; a destination_joined recorded Quiet publishes Quietly in the Team's Destination (C-36.AC-9,
// C-26.FR-5).
func TestFirstPublicationFollowsTheRoute(t *testing.T) {
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprint(listed), func(t *testing.T) {
			e := reachEnv(t)
			e.db.groups[groupID].createdLoudness = "loud"
			first := created()
			if !listed {
				e.unlist(mentions.KindNewAlertGroup)
				e.db.groups[groupID].createdLoudness = "quiet"
				first = quiet(first)
			}
			e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, first)
			e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, []int64{teamPayments},
				groups.Recorded{Seq: 2, Event: groups.EventTeamJoined, Loudness: groups.Quiet, Team: teamPayments})
			e.round(t)
			for _, dest := range []int64{destMM, destTeamNotice} {
				c := e.published(t, dest)
				if listed != (c.Loudness == groups.Loud) || listed != (len(c.Mentions) == 1) {
					t.Errorf("publication to %d %+v", dest, c)
				}
			}
		})
	}
	t.Run("destination joined", func(t *testing.T) {
		e := reachEnv(t)
		e.unlist(mentions.KindNewAlertGroup)
		e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, quiet(created()))
		e.round(t)
		e.rec.Reset()
		e.render(t, e.leveled(groups.StatusFiring, "warning", true), groups.System, false, []int64{teamPayments},
			quiet(joinedEvent(3, destTeamNotice, groups.StatusFiring)))
		e.round(t)
		if c := e.published(t, destTeamNotice); c.Loudness != groups.Quiet || len(c.Mentions) != 0 {
			t.Errorf("destination joined %+v", c)
		}
	})
}

// TestFirstPublicationFollowsCreated is C-36.FR-4 for a Destination a rise adds before the first Publication, as part
// of it: it takes the loudness the created entry was recorded with, read once for the rendering, also when the Route
// was edited between the creation and the rise — Loud with new_alert_group after the Route dropped it, Quiet after it
// listed it again — so that no Destination of one first Publication gets another loudness; without a created entry
// it follows the Route now, and a failed read fails the rendering. A rendering that adds no Destination reads nothing.
func TestFirstPublicationFollowsCreated(t *testing.T) {
	rise := groups.Recorded{Seq: 2, Event: groups.EventUrgencyRaised, Variant: groups.VariantRemovesNone,
		Loudness: groups.Quiet}
	for _, c := range []struct {
		name     string
		recorded string
		unlisted []string
		loud     bool
	}{
		{"created loud, new_alert_group dropped since", "loud", []string{mentions.KindNewAlertGroup}, true},
		{"created quiet, new_alert_group listed since", "quiet", nil, false},
		{"no created entry, the route now", "", []string{mentions.KindNewAlertGroup}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := reachEnv(t)
			first := created()
			if c.recorded == "quiet" {
				first = quiet(first)
			}
			e.db.groups[groupID].createdLoudness = c.recorded
			e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, first)
			e.unlist(c.unlisted...)
			e.render(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, false, nil, rise)
			if e.db.calls["GetCreatedLoudness"] != 1 {
				t.Errorf("read the created entry %d times", e.db.calls["GetCreatedLoudness"])
			}
			e.round(t)
			for _, dest := range []int64{destMM, destCritical} {
				c2 := e.published(t, dest)
				if dest == destMM && c.recorded == "" {
					continue // published as its created was rendered
				}
				if (c2.Loudness == groups.Loud) != c.loud || (len(c2.Mentions) == 1) != c.loud {
					t.Errorf("publication to %d %+v", dest, c2)
				}
			}
		})
	}
	e := reachEnv(t)
	e.db.groups[groupID].createdLoudness = "loud"
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil,
		groups.Recorded{Seq: 2, Event: groups.EventAlertResolved, Loudness: groups.Quiet})
	if n := e.db.calls["GetCreatedLoudness"]; n != 0 {
		t.Errorf("a rendering that adds no destination read the created entry %d times", n)
	}
	e.db.fail["GetCreatedLoudness"] = errBoom
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.leveled(groups.StatusFiring, "critical",
		false), Actor: groups.System, Events: []groups.Recorded{rise}}); !errors.Is(err, errBoom) {
		t.Errorf("a failed read of the created entry = %v", err)
	}
}

// TestRecoveryRuleFollowsTheRoute is C-36.FR-2 and FR-4 for the rule of a Publication after a Broken Destination
// recovers, as a withheld Publication of an Alert Group that opens again takes it (C-11.FR-11, FR-19): Loud while the
// Alert Group fires on a Route that lists new_alert_group, Quiet on one that does not, at the moment delivery decides.
func TestRecoveryRuleFollowsTheRoute(t *testing.T) {
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprint(listed), func(t *testing.T) {
			e, d := pending(t)
			e.rec.Script(deliverytest.MethodPublish, deliverytest.Failure(delivery.OutcomeTransient, "503"))
			e.round(t)
			e.breakDest(destMM, "503")
			e.resolve(t)
			if d.state != "withheld" {
				t.Fatalf("resolved while broken %+v", d)
			}
			if !listed {
				e.unlist(mentions.KindNewAlertGroup)
			}
			e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, groups.Recorded{Seq: 3,
				Event: groups.EventReopened, Variant: groups.VariantFiring, Loudness: groups.Loud})
			if d.state != "pending" || d.loud.Bool != listed {
				t.Errorf("revived %+v", d)
			}
		})
		// The probe of the Broken Destination publishes the oldest waiting delivery by the same rule, read when it
		// leases it, the Alert Group created Loud before the Route dropped new_alert_group.
		t.Run(fmt.Sprint("probe ", listed), func(t *testing.T) {
			e := newEnv(t)
			e.breakDest(destMM, "HTTP 403")
			e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
			if !listed {
				e.unlist(mentions.KindNewAlertGroup)
			}
			e.business.Advance(delivery.BrokenProbeInterval)
			e.round(t)
			if c := e.published(t, destMM); (c.Loudness == groups.Loud) != listed || (len(c.Mentions) == 1) != listed {
				t.Errorf("the probe's publication %+v", c)
			}
		})
	}
}

// removal is the alerts_added of new Alerts that removed the acknowledgement (C-36.FR-6): Loud with the Owner and
// new_alerts.
func removal(seq int64, fps ...string) groups.Recorded {
	return groups.Recorded{Seq: seq, Event: groups.EventAlertsAdded, Variant: groups.VariantRemoves,
		Loudness: groups.Loud, Mentions: []groups.Mention{groups.MentionOwner, groups.MentionNewAlerts},
		Fingerprints: fps, Reason: groups.ReasonNewAlerts}
}

// mentionsRenderer is the stub renderer that records the symbolic Mentions of each Thread reply it renders.
type mentionsRenderer struct {
	stubRenderer
	seen *[]string
}

func (m mentionsRenderer) Reply(ctx context.Context, db messages.DBTX, r delivery.ReplyView, g delivery.GroupView) (
	delivery.Message, error) {
	var ms []string
	for _, x := range r.Mentions {
		ms = append(ms, string(x))
	}
	*m.seen = append(*m.seen, string(r.Event)+":"+strings.Join(ms, ","))
	return m.stubRenderer.Reply(ctx, db, r, g)
}

// TestRemovalRepliesAtOnce is C-36.FR-6 and C-11.FR-4 in delivery: the removal of an acknowledgement by new Alerts is a
// Thread reply, Loud with its Mentions, which the renderer gets to tell it from other new Alerts, and an update of the
// Root message to firing, sent at once and opening the Thread batching window, so that the new Alerts within it go
// into one reply when it closes; with a window already open, it is not collected into the open batch of new Alerts but
// replied to at once, the batch closing as before.
func TestRemovalRepliesAtOnce(t *testing.T) {
	t.Run("it opens the window", func(t *testing.T) {
		e := published(t)
		var seen []string
		e.w.Renderer = mentionsRenderer{seen: &seen}
		e.enqueue(t, e.group(groups.StatusAcknowledged, "a"), groups.System, groups.Recorded{Seq: 2,
			Event: groups.EventAcknowledged, Loudness: groups.Quiet})
		e.round(t)
		e.rec.Reset()
		e.business.Advance(5 * time.Minute)
		at := e.business.Now()
		e.enqueue(t, e.group(groups.StatusFiring, "b"), groups.System, removal(3, "fp3"))
		e.round(t)
		r := e.replies()
		if len(r) != 1 || textOf(r[0]) != "#7 alerts_added\nfp3" || r[0].Loudness != groups.Loud ||
			!slices.Equal(r[0].Mentions, []groups.Mention{groups.MentionOwner, groups.MentionNewAlerts}) ||
			r[0].At != at || e.rec.Count(deliverytest.MethodUpdate) != 1 {
			t.Fatalf("the removal %+v", e.rec.Calls())
		}
		for i, fp := range []string{"fp4", "fp5"} {
			e.business.Set(at.Add(time.Duration(10*(i+1)) * time.Second))
			e.enqueue(t, e.group(groups.StatusFiring, "b"), groups.System, alertsAdded(int64(4+i),
				groups.StatusFiring, fp))
			e.round(t)
		}
		if n := len(e.replies()); n != 1 {
			t.Fatalf("%d replies within the window the removal opened", n)
		}
		e.business.Set(at.Add(60 * time.Second))
		e.round(t)
		if r := e.replies(); len(r) != 2 || textOf(r[1]) != "#7 alerts_added\nfp4\nfp5" {
			t.Errorf("the batch after the removal %+v", r)
		}
		if want := []string{"alerts_added:owner,new_alerts", "alerts_added:new_alerts"}; !slices.Equal(seen, want) {
			t.Errorf("the renderer got %v, want %v", seen, want)
		}
	})
	t.Run("it is never collected", func(t *testing.T) {
		e := published(t)
		ack := e.group(groups.StatusAcknowledged, "a")
		e.enqueue(t, ack, groups.System, alertsAdded(2, groups.StatusAcknowledged, "fp1"))
		e.round(t)
		e.business.Advance(10 * time.Second)
		e.enqueue(t, ack, groups.System, alertsAdded(3, groups.StatusAcknowledged, "fp2"))
		e.round(t)
		e.business.Advance(10 * time.Second)
		e.enqueue(t, e.group(groups.StatusFiring, "b"), groups.System, removal(4, "fp3"))
		e.round(t)
		r := e.replies()
		if len(r) != 2 || textOf(r[1]) != "#7 alerts_added\nfp3" || r[1].Loudness != groups.Loud {
			t.Fatalf("the removal within an open window %+v", r)
		}
		e.business.Advance(40 * time.Second)
		e.round(t)
		r = e.replies()
		if len(r) != 3 || textOf(r[2]) != "#7 alerts_added\nfp2" || r[2].Loudness != groups.Quiet {
			t.Errorf("the open batch %+v", r)
		}
		for _, rp := range e.db.replies {
			if slices.Contains(rp.seqs, 4) && len(rp.seqs) != 1 {
				t.Errorf("the removal was collected: %+v", rp)
			}
		}
	})
}

// windowEnd is the end of the Maintenance window of the kept-back tests, as GetMaintenanceUntil reads it.
var windowEnd = time.Date(2026, 10, 7, 14, 30, 0, 0, time.UTC)

// maintenanceStarted is the Quiet maintenance_started that the window of the fixtures records (C-34.FR-13).
func maintenanceStarted(seq int64) groups.Recorded {
	return groups.Recorded{Seq: seq, Event: groups.EventMaintenanceStarted, Loudness: groups.Quiet, Window: 1}
}

// renderKeptBack renders g as the dispatcher does while a Maintenance window keeps it back until windowEnd
// (groups.Rendering.KeptBack), with the events and the Teams teams.
func (e *env) renderKeptBack(t *testing.T, g *groups.Group, teams []int64, events ...groups.Recorded) {
	t.Helper()
	fg := e.db.groups[g.ID]
	fg.keptBack, fg.maintenanceUntil, g.KeptBack = true, windowEnd, true
	// The dispatcher marks a creation kept back (created_kept_back), which nothing clears.
	fg.createdKeptBack = fg.createdKeptBack || slices.ContainsFunc(events, func(e groups.Recorded) bool {
		return e.Event == groups.EventCreated
	})
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System, Events: events,
		Teams: teams, KeptBack: true}); err != nil {
		t.Fatal(err)
	}
}

// releaseKeptBack ends the window of the fixtures for g in the fake: no window keeps it back any more.
func (e *env) releaseKeptBack(g *groups.Group) {
	fg := e.db.groups[g.ID]
	fg.keptBack, fg.maintenanceUntil, g.KeptBack = false, time.Time{}, false
}

// windowCauses are the causes of maintenance_ended by which a window's end, early close or deletion released the
// Alert Group, whose mark names the end of the window (C-34.FR-18 as revised); a change leaves its window running.
var windowCauses = []groups.MaintenanceCause{groups.CauseWindowEnded, groups.CauseWindowClosed,
	groups.CauseWindowDeleted}

// endedEvent is the maintenance_ended of a release by the cause, as the dispatcher records it: Loud with
// new_alert_group while the Alert Group fires and nobody owns it, Quiet otherwise, naming the window of the fixtures and
// its end, windowEnd, when a window's end released it (C-34.FR-13, FR-18).
func endedEvent(seq int64, status groups.Status, cause groups.MaintenanceCause) groups.Recorded {
	r := groups.Recorded{Seq: seq, Event: groups.EventMaintenanceEnded, Variant: groups.Variant(status),
		Loudness: groups.Quiet, Window: 1, Cause: cause}
	if status == groups.StatusFiring {
		r.Loudness, r.Mentions = groups.Loud, []groups.Mention{groups.MentionNewAlertGroup}
	}
	if slices.Contains(windowCauses, cause) {
		end := windowEnd
		r.End = &end
	}
	return r
}

// releasedMarkText is the mark of a Root message first published at a release by the cause, in English and UTC.
func releasedMarkText(cause groups.MaintenanceCause) string {
	if slices.Contains(windowCauses, cause) {
		return "Published after a Maintenance window that ended at 14:30"
	}
	return "Published after a Maintenance window"
}

// TestEnqueueReleaseCauses is C-34.FR-17, FR-18 and C-34.AC-5 in Enqueue, whatever released the Alert Group — the end,
// the early close, a change or the deletion of a window, a rise to Urgent, a Team or an Integration that joined, a move
// — since delivery decides the release from the groups.Release of the rendering of maintenance_ended: the delivery an
// Alert Group created while kept back had, held, is released by one statement after the Route's Storm and before any
// delivery is locked, due now, Loud as the release, and marked; the worker publishes it once, Loudly with
// new_alert_group, with the mark "Published after a Maintenance window that ended at {time}" when a window's end
// released it and "Published after a Maintenance window" otherwise, and sends no Thread reply of the release, whose
// Publication stands for it. The mark stays on the edits that follow.
func TestEnqueueReleaseCauses(t *testing.T) {
	for _, cause := range []groups.MaintenanceCause{groups.CauseWindowEnded, groups.CauseWindowClosed,
		groups.CauseWindowChanged, groups.CauseWindowDeleted, groups.CauseUrgent, groups.CauseTeamJoined,
		groups.CauseIntegrationJoined, groups.CauseMoved} {
		t.Run(string(cause), func(t *testing.T) {
			e := newEnv(t)
			e.db.dests[destMM].limit = 600
			e.renderKeptBack(t, e.group(groups.StatusFiring, "a"), nil, created(), maintenanceStarted(2))
			e.round(t)
			if len(e.rec.Calls()) != 0 {
				t.Fatalf("published while kept back %+v", e.rec.Calls())
			}
			g := e.group(groups.StatusFiring, "a")
			e.releaseKeptBack(g)
			order := len(e.db.callOrder)
			e.enqueue(t, g, groups.System, endedEvent(3, groups.StatusFiring, cause))
			if got := e.db.callOrder[order:]; slices.Index(got, "ReleaseMaintenance") <
				slices.Index(got, "LockActiveStorm") || slices.Index(got, "ReleaseMaintenance") >
				slices.Index(got, "EnsureDelivery") {
				t.Errorf("the release statement out of the lock order: %v", got)
			}
			d := e.only(t)
			if d.heldMaintenance || !d.next.Equal(e.business.Now()) || !d.loud.Bool || d.byConfiguration ||
				!d.publishedAfter.Valid ||
				(d.publishedAfter.InfinityModifier == pgtype.Finite) != slices.Contains(windowCauses, cause) {
				t.Errorf("the released delivery %+v", d)
			}
			e.round(t)
			calls := e.rec.Calls()
			if len(calls) != 1 || calls[0].Method != deliverytest.MethodPublish || calls[0].Loudness != groups.Loud ||
				!slices.Equal(calls[0].Mentions, []groups.Mention{groups.MentionNewAlertGroup}) ||
				!slices.Equal(calls[0].Message.Notices, []string{releasedMarkText(cause)}) ||
				strings.Contains(textOf(calls[0]), "until") {
				t.Fatalf("the publication at the release %+v", calls)
			}
			e.rec.Reset()
			e.enqueue(t, e.group(groups.StatusAcknowledged, "a"), person,
				groups.Recorded{Seq: 4, Event: groups.EventAcknowledged, Loudness: groups.Quiet})
			e.round(t)
			if calls := e.rec.Calls(); len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate ||
				!strings.Contains(textOf(calls[0]), "Acknowledged") ||
				!strings.Contains(textOf(calls[0]), releasedMarkText(cause)) {
				t.Errorf("the edit after the release %+v", calls)
			}
		})
	}
}

// TestEnqueueReleaseInFlight is C-34.FR-18 for a first Publication that started before a window kept its Alert Group
// back and whose outcome is still unknown: the release ends its hold but does not make it a Publication of the release
// — no mark, and the loudness it started with — since its Root message may already be posted (ReleaseMaintenance).
func TestEnqueueReleaseInFlight(t *testing.T) {
	e := newEnv(t)
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	d := e.only(t)
	d.started = at(e.business.Now())
	g := e.group(groups.StatusAcknowledged, "a")
	e.renderKeptBack(t, g, nil, groups.Recorded{Seq: 2, Event: groups.EventAcknowledged, Loudness: groups.Quiet},
		maintenanceStarted(3))
	if !d.heldMaintenance {
		t.Fatalf("the publication in flight is not held %+v", d)
	}
	e.releaseKeptBack(g)
	e.enqueue(t, g, groups.System, endedEvent(4, groups.StatusAcknowledged, groups.CauseWindowEnded))
	if d.heldMaintenance || d.publishedAfter.Valid || !d.loud.Valid || !d.loud.Bool {
		t.Errorf("the publication in flight at the release %+v", d)
	}
}

// latencyOf is how many calls observed muster_delivery_latency_seconds for the Destination publicID so far, and the sum
// of what they observed.
func latencyOf(t *testing.T, publicID string) (count int, sum float64) {
	t.Helper()
	series := `{destination="` + publicID + `"} `
	for line := range strings.Lines(scrape(t)) {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "muster_delivery_latency_seconds_count"+series); ok {
			if _, err := fmt.Sscan(v, &count); err != nil {
				t.Fatalf("%s: %v", line, err)
			}
		}
		if v, ok := strings.CutPrefix(line, "muster_delivery_latency_seconds_sum"+series); ok {
			if _, err := fmt.Sscan(v, &sum); err != nil {
				t.Fatalf("%s: %v", line, err)
			}
		}
	}
	return count, sum
}

// TestEnqueueReleaseLatency is NFR-2 at the release (muster_delivery_latency_seconds, C-34.FR-18): the delivery of an
// Alert Group created while kept back is held with the receipt of the Snapshot that created it. A release by a
// window's moment, which no Snapshot makes, drops that receipt, so its Publication is not observed with the window's
// length; a release by a Snapshot, a rise to Urgent, gives it that Snapshot's receipt, from which the Publication is
// observed.
func TestEnqueueReleaseLatency(t *testing.T) {
	for _, c := range []struct {
		cause    groups.MaintenanceCause
		received *time.Time
	}{
		{groups.CauseWindowEnded, nil},
		{groups.CauseUrgent, at(business0.Add(-2 * time.Second))},
	} {
		t.Run(string(c.cause), func(t *testing.T) {
			e := newEnv(t)
			e.db.dests[destMM].limit = 600
			createdAt := business0.Add(-time.Hour)
			g := e.group(groups.StatusFiring, "a")
			fg := e.db.groups[g.ID]
			fg.keptBack, fg.maintenanceUntil, g.KeptBack = true, windowEnd, true
			if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
				Events: []groups.Recorded{created(), maintenanceStarted(2)}, KeptBack: true,
				ReceivedAt: &createdAt}); err != nil {
				t.Fatal(err)
			}
			d := e.only(t)
			if !d.heldMaintenance || d.receivedAt == nil || !d.receivedAt.Equal(createdAt) {
				t.Fatalf("held %+v", d)
			}
			e.releaseKeptBack(g)
			events := []groups.Recorded{endedEvent(3, groups.StatusFiring, c.cause)}
			if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
				Events: events, Released: releasedOf(g, events), ReceivedAt: c.received}); err != nil {
				t.Fatal(err)
			}
			if (d.receivedAt == nil) != (c.received == nil) || (c.received != nil && !d.receivedAt.Equal(*c.received)) {
				t.Errorf("the receipt of the released delivery %v, want %v", d.receivedAt, c.received)
			}
			count, sum := latencyOf(t, "DSAAAAAAAAAA11")
			e.round(t)
			if d.publishedAt == nil {
				t.Fatalf("not published at the release %+v", d)
			}
			n, s := latencyOf(t, "DSAAAAAAAAAA11")
			switch {
			case c.received == nil && n != count:
				t.Errorf("a release by the window's end observed %d latencies", n-count)
			case c.received != nil && (n != count+1 || s-sum > 10):
				t.Errorf("a release by a Snapshot observed %d latencies of %.1fs in all, want 1 of about 2s", n-count,
					s-sum)
			}
		})
	}
}

// releasedOf is the groups.Release that the dispatcher hands delivery with a rendering of g that records the events,
// nil without a maintenance_ended among them (C-34.FR-17 to FR-19).
func releasedOf(g *groups.Group, events []groups.Recorded) *groups.Release {
	for _, e := range events {
		if e.Event == groups.EventMaintenanceEnded {
			return &groups.Release{Cause: e.Cause, End: e.End, Resolved: g.Status == groups.StatusResolved,
				Published: g.FirstPublishedAt != nil, Loud: e.Loudness == groups.Loud}
		}
	}
	return nil
}

// markText is the mark of the window of the fixtures, in English and UTC.
const markText = "In a Maintenance window until 2026-10-07 14:30 UTC"

// TestEnqueueKeptBackCreation is C-34.FR-11, FR-12 and AC-3 in Enqueue: the creation of an Alert Group that a
// Maintenance window keeps back records its deliveries pending and held_by_maintenance — a messenger's and an outgoing
// webhook's in the template mode, which is kept back like a messenger — joins no Storm, and the worker publishes
// nothing: the recorder, which stands for every messenger, receives nothing for it, as the held deliveries are no work
// of the queue and its next work is none of theirs.
func TestEnqueueKeptBackCreation(t *testing.T) {
	e := newEnv(t)
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	e.renderKeptBack(t, e.group(groups.StatusFiring, "a"), nil, created(), maintenanceStarted(2))
	if len(e.db.deliveries) != 2 {
		t.Fatalf("%d deliveries", len(e.db.deliveries))
	}
	for _, d := range e.db.deliveries {
		if !d.heldMaintenance || d.state != "pending" || d.heldBy != 0 || d.publishedAt != nil ||
			!d.next.Equal(infinity) {
			t.Errorf("delivery to %d %+v", d.dest, d)
		}
	}
	if e.db.calls["JoinStorm"]+e.db.calls["CountRecentGroups"] != 0 || len(e.db.storms) != 0 {
		t.Errorf("the creation counted toward a Storm: %v", e.db.calls)
	}
	e.round(t)
	if len(e.rec.Calls()) != 0 || e.db.calls["GetLeasedDelivery"] != 0 {
		t.Errorf("delivered while kept back %+v, %d leased", e.rec.Calls(), e.db.calls["GetLeasedDelivery"])
	}
	e.business.Advance(time.Hour)
	e.round(t)
	if len(e.rec.Calls()) != 0 {
		t.Errorf("delivered while kept back %+v", e.rec.Calls())
	}
	if e.db.calls["GetMaintenanceUntil"] != 1 {
		t.Errorf("the mark was read %d times", e.db.calls["GetMaintenanceUntil"])
	}
}

// TestEnqueueKeptBackPublished is C-34.FR-11, AC-9 and AC-11 in Enqueue: an Alert Group published before a window
// starts to keep it back has its Root message edited, Quietly, with the mark "In a Maintenance window until {time}"
// by the rendering of maintenance_started, which drops the Thread replies queued before and still to be sent; while
// it is kept back the Alerts that join it, a Snooze that ends and a rise get no Thread reply — each is created dropped,
// not delayed — and the Root message keeps the mark through a Command's edit, such as an acknowledgement; the release
// edits the mark away and sends no reply of what happened meanwhile.
func TestEnqueueKeptBackPublished(t *testing.T) {
	e := published(t)
	g := e.group(groups.StatusFiring, "a")
	g.FirstPublishedAt = at(business0)
	e.enqueue(t, g, groups.System, alertsAdded(2, groups.StatusFiring, "fp2"))
	e.business.Advance(10 * time.Second)
	e.enqueue(t, g, groups.System, alertsAdded(3, groups.StatusFiring, "fp3")) // collected, due later
	e.round(t)
	e.rec.Reset()

	e.renderKeptBack(t, g, nil, maintenanceStarted(4))
	for _, r := range e.db.replies {
		if r.state == "pending" || r.state == "collecting" {
			t.Errorf("a reply queued before the window is still to be sent: %+v", r)
		}
	}
	e.round(t)
	calls := e.rec.Calls()
	if len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate || calls[0].Loudness != groups.Quiet ||
		!strings.Contains(textOf(calls[0]), markText) {
		t.Fatalf("the start of the window %+v", calls)
	}
	if d := e.only(t); d.heldMaintenance {
		t.Errorf("the published delivery is held: %+v", d)
	}

	e.rec.Reset()
	before := len(e.db.replies)
	e.business.Advance(2 * time.Minute)
	snoozeEnded := groups.Recorded{Seq: 6, Event: groups.EventSnoozeEnded, Loudness: groups.Loud,
		Mentions: []groups.Mention{groups.MentionSnoozeEnded}}
	e.renderKeptBack(t, g, nil, alertsAdded(5, groups.StatusFiring, "fp5"), snoozeEnded)
	e.business.Advance(2 * time.Minute)
	e.round(t)
	if len(e.db.replies) != before+2 {
		t.Fatalf("%d replies queued while kept back", len(e.db.replies)-before)
	}
	for _, r := range e.db.replies[before:] {
		if r.state != "dropped" {
			t.Errorf("a reply while kept back %+v", r)
		}
	}
	if len(e.replies()) != 0 {
		t.Errorf("Thread replies sent while kept back %+v", e.replies())
	}

	e.rec.Reset()
	ack := e.group(groups.StatusAcknowledged, "a")
	ack.FirstPublishedAt = g.FirstPublishedAt
	e.renderKeptBack(t, ack, nil, groups.Recorded{Seq: 7, Event: groups.EventAcknowledged, Loudness: groups.Quiet})
	e.round(t)
	calls = e.rec.Calls()
	if len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate ||
		!strings.Contains(textOf(calls[0]), "Acknowledged") || !strings.Contains(textOf(calls[0]), markText) {
		t.Errorf("the acknowledgement while kept back %+v", calls)
	}

	e.rec.Reset()
	e.releaseKeptBack(ack)
	e.enqueue(t, ack, groups.System, groups.Recorded{Seq: 8, Event: groups.EventMaintenanceEnded,
		Variant: groups.VariantAcknowledged, Loudness: groups.Quiet, Cause: groups.CauseWindowEnded})
	e.round(t)
	calls = e.rec.Calls()
	if len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate ||
		strings.Contains(textOf(calls[0]), "Maintenance window") {
		t.Errorf("the release %+v", calls)
	}
}

// TestEnqueueKeptBackDropsPageReply is C-34.FR-11 and C-09.FR-22 for a Page: the reply of a paged step of an Alert
// Group published before a window that keeps it back is created dropped, not delayed, in the Destination it targets —
// nobody is mentioned and nothing is sent — and the worker's round settles its Page as ended, delivered nowhere.
func TestEnqueueKeptBackDropsPageReply(t *testing.T) {
	e, s := pageEnv(t)
	e.addPage(pageID, dbgen.GetPageReplyRow{StepNumber: 1, Importance: "normal"}, ivanID)
	g := e.group(groups.StatusFiring, "a")
	g.FirstPublishedAt = at(business0)
	e.renderKeptBack(t, g, nil, pagedEvent(2, pageID, groups.PageTarget{DestinationID: destMM,
		Source: groups.PageSourceRoute, Linked: []int64{ivanID}}))
	var page *fakeReply
	for _, r := range e.db.replies {
		if r.page == pageID {
			page = r
		}
	}
	if page == nil || page.state != "dropped" || len(e.db.replies) != 1 {
		t.Fatalf("the page reply while kept back %+v, %d replies", page, len(e.db.replies))
	}
	e.rounds(t)
	if len(e.replies()) != 0 {
		t.Errorf("a Thread reply sent while kept back %+v", e.replies())
	}
	if len(s.outcomes) != 1 || s.outcomes[0].Page != pageID || !s.outcomes[0].Ended || s.outcomes[0].Delivered ||
		len(s.outcomes[0].Reached) != 0 || e.db.pageDB.state[pageID] != "ended" {
		t.Errorf("outcomes %+v, page %s", s.outcomes, e.db.pageDB.state[pageID])
	}
}

// TestEnqueueKeptBackAddsNoDestination is C-34.FR-11 and C-26.FR-5 in Enqueue: while an Alert Group published before
// is kept back, a rise into a critical Destination and a Team that joins publish nothing in their Destinations — the
// dispatcher records no destination_joined, and one in the rendering is not applied either — and only the Root
// message it has is edited; before its first Publication, the Destination a rise adds is part of it, held with the
// others.
func TestEnqueueKeptBackAddsNoDestination(t *testing.T) {
	e := reachEnv(t)
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, nil, created())
	e.round(t)
	e.rec.Reset()
	rise := groups.Recorded{Seq: 3, Event: groups.EventSeverityRaised, Loudness: groups.Quiet}
	team := groups.Recorded{Seq: 5, Event: groups.EventTeamJoined, Loudness: groups.Quiet, Team: teamPayments}
	e.renderKeptBack(t, e.leveled(groups.StatusFiring, "critical", true), []int64{teamPayments},
		maintenanceStarted(2), rise, joinedEvent(4, destCritical, groups.StatusFiring), team)
	e.round(t)
	for _, dest := range []int64{destCritical, destTeamNotice, destTeamCrit} {
		if e.deliveryOf(groupID, dest) != nil || len(e.callsTo(dest)) != 0 {
			t.Errorf("published in %d, joined while kept back: %+v", dest, e.db.deliveries)
		}
	}
	if calls := e.callsTo(destMM); len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate ||
		!strings.Contains(textOf(calls[0]), markText) {
		t.Errorf("the Root message it has %+v", calls)
	}

	e = reachEnv(t)
	e.renderKeptBack(t, e.leveled(groups.StatusFiring, "warning", false), nil, created(), maintenanceStarted(2))
	e.renderKeptBack(t, e.leveled(groups.StatusFiring, "critical", false), nil, rise)
	e.round(t)
	for _, dest := range []int64{destMM, destCritical} {
		if d := e.deliveryOf(groupID, dest); d == nil || !d.heldMaintenance || d.state != "pending" {
			t.Errorf("the first Publication in %d %+v", dest, d)
		}
	}
	if len(e.rec.Calls()) != 0 {
		t.Errorf("published while kept back %+v", e.rec.Calls())
	}
}

// TestEnqueueKeptBackPendingPublicationHeld is C-34.FR-11 in Enqueue: a first Publication still pending when a window
// starts to keep its Alert Group back — refused by its limiter, say — is held by the rendering of maintenance_started,
// so the worker does not publish it while it is kept back.
func TestEnqueueKeptBackPendingPublicationHeld(t *testing.T) {
	e := newEnv(t)
	e.db.fail["TakeTokens"] = errBoom
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	_, _ = e.w.Round(t.Context())
	delete(e.db.fail, "TakeTokens")
	d := e.only(t)
	if d.heldMaintenance || d.publishedAt != nil {
		t.Fatalf("before the window %+v", d)
	}
	e.renderKeptBack(t, e.group(groups.StatusFiring, "a"), nil, maintenanceStarted(2))
	if !d.heldMaintenance {
		t.Errorf("the pending Publication is not held: %+v", d)
	}
	e.real.Advance(delivery.Lease)
	e.round(t)
	if len(e.rec.Calls()) != 0 {
		t.Errorf("published while kept back %+v", e.rec.Calls())
	}
	for _, q := range []string{"GetMaintenanceUntil", "DropDeliveryReplies"} {
		e.db.fail[q] = errBoom
		g := e.group(groups.StatusFiring, "b")
		g.KeptBack = true
		err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
			Events: []groups.Recorded{maintenanceStarted(3)}, KeptBack: true})
		if !errors.Is(err, errBoom) {
			t.Errorf("%s = %v", q, err)
		}
		delete(e.db.fail, q)
	}
}

// attachEvent is an event of Attach and Detach as the dispatcher records it: Quiet, without Mentions (C-37.FR-15).
func attachEvent(seq int64, e groups.Event) groups.Recorded {
	return groups.Recorded{Seq: seq, Event: e, Loudness: groups.Quiet}
}

// renderAttach renders g as the dispatcher does for a change of an Alert Group attached before or after it, or of a
// main Alert Group, with the events; kept marks it kept back, and releases a change its release follows.
func (e *env) renderAttach(t *testing.T, g *groups.Group, attached, kept, releases bool, events ...groups.Recorded) {
	t.Helper()
	fg := e.db.groups[g.ID]
	// A Detach or a resolve ends the attachment in the change (C-37.FR-6, FR-8).
	fg.attached = attached && g.Status != groups.StatusResolved &&
		!slices.ContainsFunc(events, func(r groups.Recorded) bool { return r.Event == groups.EventDetached })
	fg.keptBack, g.KeptBack = kept, kept
	if kept {
		fg.maintenanceUntil = windowEnd
	}
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System, Events: events,
		KeptBack: kept, Attached: attached, Releases: releases}); err != nil {
		t.Fatal(err)
	}
}

// TestAttachForms is C-37.FR-15 row by row in Enqueue, each event rendered as the dispatcher marks it: attached on the
// Alert Group it attaches, and detached on the one it detaches, edit its Root message and reply in its Thread, Quietly;
// status_followed updates the line of the attached Alert Group, and alert_group_attached and alert_group_detached the
// Root message of the main Alert Group, without a Thread reply.
func TestAttachForms(t *testing.T) {
	for _, c := range []struct {
		event    groups.Event
		attached bool
		title    string
		replies  int
	}{
		{groups.EventAttached, true, "Attached to #1 main", 1},
		{groups.EventAlertGroupAttached, false, "a · Attached: #8", 0},
		{groups.EventStatusFollowed, true, "Attached to #1 main", 0},
		{groups.EventDetached, true, "a", 1},
		{groups.EventAlertGroupDetached, false, "a", 0},
	} {
		t.Run(string(c.event), func(t *testing.T) {
			e := published(t)
			if c.event == groups.EventDetached || c.event == groups.EventAlertGroupDetached {
				e.renderAttach(t, e.group(groups.StatusFiring, "before"), c.event == groups.EventDetached, false,
					false)
				e.round(t)
				e.rec.Reset()
			}
			status := groups.StatusFiring
			if c.event == groups.EventStatusFollowed {
				status = groups.StatusAcknowledged
			}
			e.renderAttach(t, e.group(status, c.title), c.attached, false, false, attachEvent(2, c.event))
			e.round(t)
			var updates, replies []deliverytest.Call
			for _, x := range e.rec.Calls() {
				switch x.Method {
				case deliverytest.MethodUpdate:
					updates = append(updates, x)
				case deliverytest.MethodReply:
					replies = append(replies, x)
				default:
					t.Errorf("unexpected %+v", x)
				}
			}
			if len(updates) != 1 || len(replies) != c.replies {
				t.Fatalf("%d updates, %d replies", len(updates), len(replies))
			}
			for _, x := range slices.Concat(updates, replies) {
				if x.Loudness != groups.Quiet || len(x.Mentions) != 0 {
					t.Errorf("%s %s %v", x.Method, x.Loudness, x.Mentions)
				}
			}
			if u := updates[0]; u.Message.Attached != strings.HasPrefix(c.title, "Attached to") {
				t.Errorf("the update shows %+v", u.Message)
			}
			if len(replies) == 1 && textOf(replies[0]) != "#7 "+string(c.event) {
				t.Errorf("the reply %q", textOf(replies[0]))
			}
		})
	}
}

// TestEnqueueAttachedReplies is C-37.FR-7 and FR-10 in Enqueue: a rendering of an attached Alert Group sends only the
// replies of Attach and Detach — those of every other event it records, new Alerts, a resolve by its own Alerts, the
// release of its keeping back, are created dropped, and its Root message is only updated — and the same events of an
// Alert Group that lives on its own reply as before.
func TestEnqueueAttachedReplies(t *testing.T) {
	e := published(t)
	resolved := groups.Recorded{Seq: 4, Event: groups.EventResolved, Variant: groups.VariantAny,
		Loudness: groups.Quiet}
	e.renderAttach(t, e.group(groups.StatusFiring, "Attached to #1 main"), true, false, false,
		attachEvent(2, groups.EventAttached), alertsAdded(3, groups.StatusFiring, "fp2"))
	e.round(t)
	if r := e.replies(); len(r) != 1 || textOf(r[0]) != "#7 attached" {
		t.Fatalf("replies %+v", r)
	}
	before := len(e.db.replies)
	e.rec.Reset()
	// The release of its keeping back with its main Alert Group: no reply "The Maintenance window ended".
	g := e.group(groups.StatusFiring, "Attached to #1 main")
	g.FirstPublishedAt = at(business0)
	ended := endedEvent(4, groups.StatusFiring, groups.CauseWindowEnded)
	ended.Loudness, ended.Mentions = groups.Quiet, nil
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
		Events: []groups.Recorded{ended}, Attached: true, Released: releasedOf(g, []groups.Recorded{ended})}); err != nil {
		t.Fatal(err)
	}
	// Its own resolve, which ends the attachment: no reply of the resolve.
	e.renderAttach(t, e.group(groups.StatusResolved, "Attached to #1 main · resolved"), true, false, false, resolved)
	e.round(t)
	if calls := e.rec.Calls(); callMethods(calls) != "update" {
		t.Errorf("an attached alert group's release and own resolve %s", callMethods(calls))
	}
	for _, r := range e.db.replies[before:] {
		if r.state != "dropped" {
			t.Errorf("a reply of an attached alert group %+v", r)
		}
	}
	if len(e.db.replies)-before != 2 {
		t.Errorf("%d replies created", len(e.db.replies)-before)
	}
	e.rec.Reset()
	e.enqueue(t, e.group(groups.StatusResolved, "a"), groups.System, resolved)
	e.round(t)
	if r := e.replies(); len(r) != 1 || !strings.HasPrefix(textOf(r[0]), "#7 resolved") {
		t.Errorf("on its own %+v", r)
	}
}

// TestAttachDropsWaitingReplies is C-37.FR-7 and FR-10 when a Detach follows an Attach before the worker runs.
// Its Page ends without reaching anyone and the first new Alerts after the Detach open their own batching window.
func TestAttachDropsWaitingReplies(t *testing.T) {
	e, settler := pageEnv(t)
	e.addPage(pageID, dbgen.GetPageReplyRow{StepNumber: 1, Importance: "normal"}, ivanID)
	g := e.group(groups.StatusFiring, "a")
	e.enqueue(t, g, groups.System, reminder(2), groups.Recorded{Seq: 3, Event: groups.EventAckTimeout,
		Loudness: groups.Loud, Mentions: []groups.Mention{groups.MentionAckTimeout}},
		pagedEvent(4, pageID, groups.PageTarget{DestinationID: destMM, Source: groups.PageSourceRoute,
			Linked: []int64{ivanID}}),
		alertsAdded(5, groups.StatusFiring, "first"), alertsAdded(6, groups.StatusFiring, "batch"))
	old := e.db.replies
	if len(old) != 5 || old[4].state != "collecting" || e.only(t).batchUntil == nil {
		t.Fatalf("the replies before Attach %+v", old)
	}
	old[0].owner, old[0].until = "r2", e.real.Now().Add(delivery.Lease)
	e.renderAttach(t, e.group(groups.StatusFiring, "Attached to #1 main"), true, false, false,
		attachEvent(7, groups.EventAttached))
	for _, r := range old {
		if r.state != "dropped" || r.owner != "" || !r.until.IsZero() {
			t.Errorf("after Attach: %s %s by %q", r.event, r.state, r.owner)
		}
	}
	e.renderAttach(t, g, true, false, false, attachEvent(8, groups.EventDetached))
	e.enqueue(t, g, groups.System, alertsAdded(9, groups.StatusFiring, "after"))
	e.rounds(t)
	if got := e.replies(); len(got) != 3 || textOf(got[0]) != "#7 attached" || textOf(got[1]) != "#7 detached" ||
		textOf(got[2]) != "#7 alerts_added\nafter" {
		t.Errorf("replies after Detach %+v", got)
	}
	if o := settler.outcomes; len(o) != 1 || o[0].Page != pageID || !o[0].Ended || o[0].Delivered ||
		len(o[0].Reached) != 0 {
		t.Errorf("the outcome of the dropped Page %+v", o)
	}
}

// TestReattachBeforeDelivery keeps the earlier replies of Attach and Detach unless the new main Alert Group is
// kept back, in which case its Maintenance window drops every reply (C-34.FR-11).
func TestReattachBeforeDelivery(t *testing.T) {
	for _, kept := range []bool{false, true} {
		e := published(t)
		e.renderAttach(t, e.group(groups.StatusFiring, "Attached to #1 main"), true, false, false,
			attachEvent(2, groups.EventAttached))
		e.renderAttach(t, e.group(groups.StatusFiring, "a"), true, false, false, attachEvent(3, groups.EventDetached))
		events := []groups.Recorded{attachEvent(4, groups.EventAttached)}
		if kept {
			events = append(events, maintenanceStarted(5))
		}
		e.renderAttach(t, e.group(groups.StatusFiring, "Attached to #2 other"), true, kept, false, events...)
		e.rounds(t)
		var got, want []string
		for _, c := range e.replies() {
			got = append(got, textOf(c))
		}
		if !kept {
			want = []string{"#7 attached", "#7 detached", "#7 attached"}
		}
		if !slices.Equal(got, want) {
			t.Errorf("kept back %t: replies %v, want %v", kept, got, want)
		}
	}
}

func TestAttachFailsWhenDropFails(t *testing.T) {
	e := published(t)
	e.db.fail["DropOnAttach"] = errBoom
	err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring, "Attached to #1 main"),
		Actor: person, Attached: true, Events: []groups.Recorded{attachEvent(2, groups.EventAttached)}})
	if !errors.Is(err, errBoom) || len(e.db.replies) != 0 {
		t.Errorf("a failed drop: %v, replies %+v", err, e.db.replies)
	}
}

// TestEnqueueAttachReleases is C-37.FR-7 and FR-8 with C-34.FR-11 in Enqueue: while Maintenance windows keep the Alert
// Group back, the replies of attached and detached are created dropped; a change whose release follows it queues them
// where the Alert Group has a Root message, which the worker sends, and drops them where it has none, whose first
// Publication shows the current state.
func TestEnqueueAttachReleases(t *testing.T) {
	t.Run("published", func(t *testing.T) {
		e := published(t)
		g := e.group(groups.StatusFiring, "Attached to #1 main")
		g.FirstPublishedAt = at(business0)
		e.renderAttach(t, g, true, true, false, attachEvent(2, groups.EventAttached))
		e.round(t)
		if r := e.replies(); len(r) != 0 || e.db.replies[len(e.db.replies)-1].state != "dropped" {
			t.Fatalf("the attached reply while kept back %+v", r)
		}
		e.rec.Reset()
		g = e.group(groups.StatusFiring, "a")
		g.FirstPublishedAt = at(business0)
		e.renderAttach(t, g, true, true, true, attachEvent(3, groups.EventDetached))
		e.releaseKeptBack(g)
		e.round(t)
		if r := e.replies(); len(r) != 1 || textOf(r[0]) != "#7 detached" || r[0].Loudness != groups.Quiet {
			t.Errorf("the detached reply of a detach that releases %+v", r)
		}
	})
	t.Run("never published", func(t *testing.T) {
		e := newEnv(t)
		e.renderKeptBack(t, e.group(groups.StatusFiring, "a"), nil, created(), maintenanceStarted(2))
		g := e.group(groups.StatusFiring, "a")
		e.renderAttach(t, g, true, true, true, attachEvent(3, groups.EventDetached))
		if r := e.db.replies; len(r) != 1 || r[0].state != "dropped" {
			t.Errorf("the detached reply of an alert group never published %+v", r)
		}
		e.releaseKeptBack(g)
		e.enqueue(t, g, groups.System, endedEvent(4, groups.StatusFiring, groups.CauseDetached))
		e.round(t)
		if p := e.publications(); len(p) != 1 || p[0].Message.Attached || p[0].Loudness != groups.Loud ||
			!slices.Equal(p[0].Mentions, []groups.Mention{groups.MentionNewAlertGroup}) {
			t.Errorf("the first Publication on Detach %+v", p)
		}
	})
}
