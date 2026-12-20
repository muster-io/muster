// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	spec "github.com/muster-io/muster/api"
	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/organization"
	"github.com/muster-io/muster/internal/webhooks/dbgen"
)

// eventSchema is OutgoingWebhookEvent of the API specification.
func eventSchema(t *testing.T) *openapi3.Schema {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromData(spec.Spec())
	if err != nil {
		t.Fatal(err)
	}
	ref := doc.Components.Schemas["OutgoingWebhookEvent"]
	if ref == nil || ref.Value == nil {
		t.Fatal("no OutgoingWebhookEvent in the specification")
	}
	return ref.Value
}

// bodyFixture is an acknowledged, snoozed-before Alert Group with an Owner and two Alerts, one resolved.
func bodyFixture(f *fakeDB) delivery.EventSource {
	owner := int64(7)
	summary := "Error rate above 5%"
	resolved := t0.Add(-time.Minute)
	snooze := t0.Add(time.Hour)
	f.users = map[int64]dbgen.GetBodyUserRow{7: {PublicID: "SRAAAAAAAAAAA7", Name: "Alice Smith", Login: "alice"},
		3: {PublicID: "SRAAAAAAAAAAA3", Name: "Bob", Login: "bob"}}
	f.sas = map[int64]dbgen.GetBodyServiceAccountRow{4: {PublicID: "SAAAAAAAAAAAA4", Name: "ci"}}
	f.rows = []dbgen.ListBodyAlertsRow{
		{Fingerprint: "a1", Labels: []byte(`{"alertname":"HighErrorRate","job":"api"}`),
			Annotations: []byte(`{"summary":"x"}`), StartsAt: t0.Add(-time.Hour), State: "firing",
			GeneratorUrl: pgtype.Text{String: "http://prometheus/graph", Valid: true}},
		{Fingerprint: "b2", Labels: []byte(`{"alertname":"HighErrorRate"}`), Annotations: []byte(`{}`),
			StartsAt: t0.Add(-2 * time.Hour), EndedAt: pgtype.Timestamptz{Time: resolved, Valid: true},
			ResolveReason: pgtype.Text{String: "resolved", Valid: true}, State: "resolved"},
	}
	return delivery.EventSource{Group: &groups.Group{ID: 21, PublicID: "AGAAAAAAAAAA21", Number: 412,
		Title: "HighErrorRate api", Summary: &summary, Status: groups.StatusAcknowledged,
		Severity: organization.SeverityCritical, Urgent: true, OwnerUserID: &owner, SnoozeUntil: &snooze,
		ReopenCount: 1, CreatedAt: t0.Add(-time.Hour)}, RoutePublicID: "RTAAAAAAAAAAA1", RouteName: "payments",
		Actor: groups.Actor{Kind: audit.ActorUser, Transport: audit.TransportUI, Person: audit.User(3, "SRAAAAAAAAAAA3")}}
}

// TestBodyEveryRow is C-15.FR-2 and AC-11: the body of every row of the lifecycle event tables, as each actor makes it,
// is valid against OutgoingWebhookEvent: version 1, the event's name and loudness, its sequence, the actor, the Alert
// Group with its Owner and Route, and its Alerts.
func TestBodyEveryRow(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	in := bodyFixture(f)
	actors := map[string]groups.Actor{
		"user": in.Actor,
		"service_account": {Kind: audit.ActorServiceAccount, Transport: audit.TransportAPI,
			Person: audit.ServiceAccount(4, "SAAAAAAAAAAAA4").Via(9, "deploy")},
		"system": groups.System,
	}
	for name, actor := range actors {
		in.Actor = actor
		render, err := s.eventBodies(t.Context(), f, in)
		if err != nil {
			t.Fatal(err)
		}
		for i, row := range groups.Table {
			loud := row.Loudness == groups.Loud
			var targets []mentions.Target
			if loud {
				targets = []mentions.Target{{Kind: mentions.TargetEveryone, Everyone: "all"},
					{Kind: mentions.TargetGroup, Group: "sre"},
					{Kind: mentions.TargetUser, User: &mentions.User{PublicID: "SRAAAAAAAAAAA7", Name: "Alice Smith",
						Login: "alice", Username: "alice.mm"}},
					{Kind: mentions.TargetUser}}
			}
			raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: int64(i + 1), Event: row.Event,
				Reason: "timer"}, Notify: loud, Mentions: targets, OccurredAt: t0})
			if err != nil {
				t.Fatal(err)
			}
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
			if err := schema.VisitJSON(v); err != nil {
				t.Fatalf("%s/%s: %v\n%s", name, row.Event, err, raw)
			}
			var b Body
			_ = json.Unmarshal(raw, &b)
			if b.Version != 1 || b.Event != string(row.Event) || b.Notify != loud || b.Sequence != int64(i+1) ||
				(loud && len(b.Mentions) != 3) || (!loud && len(b.Mentions) != 0) {
				t.Fatalf("%s/%s: %s", name, row.Event, raw)
			}
		}
	}
}

// TestBodyFields is C-15.FR-2 and FR-11: the body carries the Alert Group's state and links to its page, the actor
// with its login or token, and Mentions as data: everyone, a group by name, a User by id, name and login.
func TestBodyFields(t *testing.T) {
	s, f := newService(t)
	in := bodyFixture(f)
	render, err := s.eventBodies(t.Context(), f, in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: 5, Event: groups.EventCreated}, Notify: true,
		Mentions: []mentions.Target{{Kind: mentions.TargetUser, User: &mentions.User{PublicID: "SRAAAAAAAAAAA7",
			Name: "Alice Smith", Login: "alice"}}}, OccurredAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	var b Body
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	ag := b.AlertGroup
	if ag.Number != 412 || ag.ID != "AGAAAAAAAAAA21" || ag.Status != "acknowledged" || ag.Owner == nil ||
		ag.Owner.Login != "alice" || ag.Route.Name != "payments" || ag.SeverityLevel != "critical" || !ag.Urgent ||
		ag.URL != "https://muster.example.org/alert-groups/AGAAAAAAAAAA21" || ag.ReopenCount != 1 {
		t.Errorf("alert group %+v", ag)
	}
	if len(b.Alerts) != 2 || b.Alerts[1].ResolveReason == nil || b.Alerts[0].GeneratorURL == nil ||
		b.Alerts[0].Labels["job"] != "api" {
		t.Errorf("alerts %+v", b.Alerts)
	}
	if b.Actor.Kind != "user" || *b.Actor.Login != "bob" || b.Actor.Transport != "ui" || b.Actor.Reason != nil {
		t.Errorf("actor %+v", b.Actor)
	}
	if len(b.Mentions) != 1 || b.Mentions[0].Type != "user" || *b.Mentions[0].Login != "alice" {
		t.Errorf("mentions %s", raw)
	}

	in.Actor = groups.Actor{Kind: audit.ActorServiceAccount, Person: audit.ServiceAccount(4, "SA").Via(9, "deploy")}
	in.Group.OwnerUserID = nil
	render, _ = s.eventBodies(t.Context(), f, in)
	raw, _ = render(delivery.EventBody{Event: groups.Recorded{Seq: 6, Event: groups.EventResolved}, OccurredAt: t0})
	b = Body{}
	_ = json.Unmarshal(raw, &b)
	if b.Actor.Kind != "service_account" || *b.Actor.Name != "ci" || *b.Actor.TokenName != "deploy" ||
		b.Actor.Transport != "system" || b.AlertGroup.Owner != nil {
		t.Errorf("service account %s", raw)
	}
	in.Actor = groups.Actor{Kind: audit.ActorCLI}
	render, _ = s.eventBodies(t.Context(), f, in)
	raw, _ = render(delivery.EventBody{Event: groups.Recorded{Seq: 7, Event: groups.EventResolved,
		Reason: "owner_deleted"}, OccurredAt: t0})
	_ = json.Unmarshal(raw, &b)
	if b.Actor.Kind != "system" || b.Actor.Reason == nil || *b.Actor.Reason != "owner_deleted" {
		t.Errorf("system %s", raw)
	}

	for name, set := range map[string]func(){
		"owner":           func() { in.Group.OwnerUserID = new(int64(99)) },
		"alerts":          func() { f.fail["ListBodyAlerts"] = errBoom },
		"teams":           func() { f.fail["ListBodyTeams"] = errBoom },
		"user":            func() { in.Actor = groups.Actor{Kind: audit.ActorUser, Person: audit.User(99, "x")} },
		"service account": func() { in.Actor = groups.Actor{Kind: audit.ActorServiceAccount, Person: audit.User(99, "x")} },
	} {
		in = bodyFixture(f)
		f.fail = map[string]error{}
		set()
		if _, err := s.eventBodies(t.Context(), f, in); err == nil {
			t.Errorf("%s did not fail", name)
		}
	}
	if got := MentionTargets(nil); got == nil || len(got) != 0 {
		t.Errorf("no mentions %v", got)
	}
}

// TestMentionTargetTeams is C-15.FR-11 revised for L2: in outgoing webhook data a Team is a target of the type team
// with its slug and name — "Team from the label" one such target per Team of the Alert Group, as Resolve gives them —
// and the On-call of a Team a user target; everyone is a target with its token, once per token, `all` when its entry
// gave none, as a template's `.Mentions` reads it.
func TestMentionTargetTeams(t *testing.T) {
	got := MentionTargets([]mentions.Target{
		{Kind: mentions.TargetTeam, Team: &mentions.TeamTarget{Slug: "payments", Name: "Payments"}},
		{Kind: mentions.TargetTeam, Team: &mentions.TeamTarget{Slug: "search", Name: "Search"}},
		{Kind: mentions.TargetTeam},
		{Kind: mentions.TargetUser, User: &mentions.User{PublicID: "SRAAAAAAAAAAA7", Name: "Alice Smith",
			Login: "alice"}},
		{Kind: mentions.TargetEveryone, Everyone: "here"}, {Kind: mentions.TargetEveryone, Everyone: "channel"},
		{Kind: mentions.TargetEveryone, Everyone: "here"}, {Kind: mentions.TargetEveryone}})
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"type":"team","name":"Payments","slug":"payments"},{"type":"team","name":"Search","slug":"search"},` +
		`{"type":"user","id":"SRAAAAAAAAAAA7","name":"Alice Smith","login":"alice"},` +
		`{"type":"everyone","token":"here"},{"type":"everyone","token":"channel"},{"type":"everyone","token":"all"}]`
	if string(b) != want {
		t.Errorf("targets %s, want %s", b, want)
	}
}

// TestBodyEveryoneToken is C-15.FR-11 with C-32.FR-11: everyone in the chat carries its token in events mode, as in
// template mode — on paged, the token of a step "Page the whole Team" that Pages everyone, and on another Loud event
// the token of the Destination's Mention entry — each of channel, here, all and everyone; a group, a user and a team
// target carry no token key at all, as they leave out every field of another type. The body is valid against
// OutgoingWebhookEvent, and each target also against WebhookMentionTarget without token, the shape of receivers
// written before it: the field is optional and the schema takes unknown fields.
func TestBodyEveryoneToken(t *testing.T) {
	schema := eventSchema(t)
	prev := previousMentionTarget(t)
	s, f := newService(t)
	render, err := s.eventBodies(t.Context(), f, bodyFixture(f))
	if err != nil {
		t.Fatal(err)
	}
	chain := &groups.ChainEntry{Run: 3, Chain: 2, ChainPublicID: "ECAAAAAAAAAADV", ChainName: "devops", Step: 1}
	others := []mentions.Target{{Kind: mentions.TargetGroup, Group: "sre"},
		{Kind: mentions.TargetUser, User: &mentions.User{PublicID: "SRAAAAAAAAAAA7", Name: "Alice Smith",
			Login: "alice"}},
		{Kind: mentions.TargetTeam, Team: &mentions.TeamTarget{Slug: "payments", Name: "Payments"}}}
	for _, token := range []string{mentions.EveryoneChannel, mentions.EveryoneHere, mentions.EveryoneAll,
		mentions.EveryoneEveryone} {
		everyone := mentions.Target{Kind: mentions.TargetEveryone, Everyone: token}
		for _, c := range []struct {
			name    string
			event   groups.Recorded
			targets []mentions.Target
		}{
			{"paged", groups.Recorded{Seq: 8, Event: groups.EventPaged, Loudness: groups.Loud, Chain: chain,
				Page: &groups.Page{ID: 11, Everyone: token}}, []mentions.Target{everyone}},
			{"created", groups.Recorded{Seq: 1, Event: groups.EventCreated, Loudness: groups.Loud},
				append([]mentions.Target{everyone}, others...)},
		} {
			raw, err := render(delivery.EventBody{Event: c.event, Notify: true, Mentions: c.targets, OccurredAt: t0})
			if err != nil {
				t.Fatal(err)
			}
			var v any
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
			if err := schema.VisitJSON(v); err != nil {
				t.Fatalf("%s/%s: %v\n%s", c.name, token, err, raw)
			}
			var b struct {
				Mentions []map[string]any `json:"mentions"`
			}
			if err := json.Unmarshal(raw, &b); err != nil {
				t.Fatal(err)
			}
			if len(b.Mentions) != len(c.targets) {
				t.Fatalf("%s/%s: mentions %s", c.name, token, raw)
			}
			if m := b.Mentions[0]; m["type"] != "everyone" || m["token"] != token || len(m) != 2 {
				t.Errorf("%s/%s: everyone %v, want {type:everyone token:%s}", c.name, token, m, token)
			}
			for _, m := range b.Mentions {
				if _, ok := m["token"]; ok && m["type"] != "everyone" {
					t.Errorf("%s/%s: a %s target with a token key %v", c.name, token, m["type"], m)
				}
				if err := prev.VisitJSON(m); err != nil {
					t.Errorf("%s/%s: %v against the previous shape: %v", c.name, token, m, err)
				}
			}
		}
	}
}

// previousMentionTarget is WebhookMentionTarget of the API specification as it was before token: the same schema
// without that property.
func previousMentionTarget(t *testing.T) *openapi3.Schema {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromData(spec.Spec())
	if err != nil {
		t.Fatal(err)
	}
	ref := doc.Components.Schemas["WebhookMentionTarget"]
	if ref == nil || ref.Value == nil || ref.Value.Properties["token"] == nil {
		t.Fatal("no WebhookMentionTarget with token in the specification")
	}
	if slices.Contains(ref.Value.Required, "token") {
		t.Fatal("token is required in WebhookMentionTarget")
	}
	prev := *ref.Value
	prev.Properties = maps.Clone(prev.Properties)
	delete(prev.Properties, "token")
	return &prev
}

// bodyTeams are the Teams of the Alert Groups of the tests by id: payments and the deleted search for #412.
var bodyTeams = map[int64][]dbgen.ListBodyTeamsRow{21: {
	{PublicID: "TM0000000000PA", Name: "Payments", Slug: "payments"},
	{PublicID: "TM0000000000SE", Name: "Search", Slug: "search"},
}}

func (f *fakeDB) ListBodyTeams(_ context.Context, arg dbgen.ListBodyTeamsParams) ([]dbgen.ListBodyTeamsRow, error) {
	return bodyTeams[arg.AlertGroupID], f.fail["ListBodyTeams"]
}

// bodyAssignees are the Assignees of the Alert Groups of the tests by id: ivan of the chain of devops and petr of a
// chain no Team owns for #412.
var bodyAssignees = map[int64][]dbgen.ListBodyAssigneesRow{21: {
	{PublicID: "SRAAAAAAAAAAIV", Name: "Ivan", Login: "ivan", TeamPublicID: "TM0000000000DV", TeamName: "DevOps",
		TeamSlug: "devops"},
	{PublicID: "SRAAAAAAAAAAPE", Name: "Petr", Login: "petr"},
}}

func (f *fakeDB) ListBodyAssignees(_ context.Context, arg dbgen.ListBodyAssigneesParams) (
	[]dbgen.ListBodyAssigneesRow, error) {
	return bodyAssignees[arg.AlertGroupID], f.fail["ListBodyAssignees"]
}

// bodyMainGroups are the main Alert Groups the attached Alert Groups of the tests name, by id: #1287.
var bodyMainGroups = map[int64]dbgen.GetBodyAlertGroupRow{31: {PublicID: "AGAAAAAAAA1287", Number: 1287}}

func (f *fakeDB) GetBodyAlertGroup(_ context.Context, arg dbgen.GetBodyAlertGroupParams) (
	dbgen.GetBodyAlertGroupRow, error) {
	if err := f.fail["GetBodyAlertGroup"]; err != nil {
		return dbgen.GetBodyAlertGroupRow{}, err
	}
	m, ok := bodyMainGroups[arg.ID]
	if !ok {
		return m, pgx.ErrNoRows
	}
	return m, nil
}

// TestBodyAttachedTo is C-37.FR-15, C-37.AC-9 and C-15.FR-2 revised for L2: the alert_group of every event carries
// attached_to, the state after the change — the public_id and number of the main Alert Group while the Alert Group is
// attached (attached, a status_followed that keeps it attached, any other event meanwhile), null once it lives on its
// own (detached, the status_followed of a resolve that ends the attachment) and on the events of a main Alert Group
// (alert_group_attached, alert_group_detached) — valid against OutgoingWebhookEvent. A failing read
// of the main Alert Group fails the body.
func TestBodyAttachedTo(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	main := int64(31)
	for _, tc := range []struct {
		event    groups.Event
		attached *int64
		want     string
	}{
		{groups.EventAttached, &main, `"attached_to":{"id":"AGAAAAAAAA1287","number":1287}`},
		{groups.EventStatusFollowed, &main, `"attached_to":{"id":"AGAAAAAAAA1287","number":1287}`},
		{groups.EventAlertsAdded, &main, `"attached_to":{"id":"AGAAAAAAAA1287","number":1287}`},
		{groups.EventStatusFollowed, nil, `"attached_to":null`},
		{groups.EventDetached, nil, `"attached_to":null`},
		{groups.EventAlertGroupAttached, nil, `"attached_to":null`},
		{groups.EventAlertGroupDetached, nil, `"attached_to":null`},
		{groups.EventCreated, nil, `"attached_to":null`},
	} {
		in := bodyFixture(f)
		in.Group.AttachedToID = tc.attached
		render, err := s.eventBodies(t.Context(), f, in)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: 9, Event: tc.event}, OccurredAt: t0})
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil || schema.VisitJSON(v) != nil {
			t.Fatalf("%s: %v %v\n%s", tc.event, err, schema.VisitJSON(v), raw)
		}
		var b Body
		_ = json.Unmarshal(raw, &b)
		if b.Event != string(tc.event) || b.Notify || !strings.Contains(string(raw), tc.want) {
			t.Errorf("%s attached %v: %s", tc.event, tc.attached != nil, raw)
		}
	}
	var v any
	_ = json.Unmarshal([]byte(`{"version":1,"event":"created","notify":false,"mentions":[],"sequence":1,
		"occurred_at":"2026-10-04T14:05:00Z","actor":{"kind":"system","transport":"system"},"alert_group":{
		"number":1,"id":"AGAAAAAAAAAA21","title":"t","status":"firing","route":{"id":"RTAAAAAAAAAAA1","name":"r"},
		"urgent":false,"severity_level":"warning","started_at":"2026-10-04T14:05:00Z","url":"https://m/ag",
		"teams":[],"assignees":[],"kept_back":false},"alerts":[]}`), &v)
	if err := schema.VisitJSON(v); err != nil {
		t.Errorf("a v1 event queued before Attach was supported: %v", err)
	}
	in := bodyFixture(f)
	in.Group.AttachedToID = &main
	f.fail["GetBodyAlertGroup"] = errors.New("boom")
	if _, err := s.eventBodies(t.Context(), f, in); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("a failing read of the main alert group = %v", err)
	}
	delete(f.fail, "GetBodyAlertGroup")
}

// TestBodyAssignees is C-15.FR-2 revised for L2 and C-32.FR-12: the alert_group of every event carries assignees —
// each User with the owning Team of their chain, null for none — and an empty list without Assignees;
// assignees_changed reaches events mode; a failing read fails the body.
func TestBodyAssignees(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	in := bodyFixture(f)
	render, err := s.eventBodies(t.Context(), f, in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: 3, Event: groups.EventAssigneesChanged},
		OccurredAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil || schema.VisitJSON(v) != nil {
		t.Fatalf("%v %v\n%s", err, schema.VisitJSON(v), raw)
	}
	var b Body
	_ = json.Unmarshal(raw, &b)
	a := b.AlertGroup.Assignees
	if b.Event != "assignees_changed" || b.Notify || len(a) != 2 || a[0].User.Login != "ivan" || a[0].Team == nil ||
		a[0].Team.Slug != "devops" || a[1].Team != nil || !strings.Contains(string(raw), `"team":null`) {
		t.Errorf("assignees %s", raw)
	}
	in.Group.ID = 22
	render, _ = s.eventBodies(t.Context(), f, in)
	raw, _ = render(delivery.EventBody{Event: groups.Recorded{Seq: 4, Event: groups.EventCreated}, OccurredAt: t0})
	if !strings.Contains(string(raw), `"assignees":[]`) {
		t.Errorf("no assignees %s", raw)
	}
	f.fail["ListBodyAssignees"] = errBoom
	if _, err := s.eventBodies(t.Context(), f, in); err == nil {
		t.Error("a failing read")
	}
}

// TestBodyKeptBack is C-34.FR-12, FR-13, FR-21 and AC-14: the alert_group of every event carries kept_back — true for
// an Alert Group that Maintenance windows keep back, whose created, maintenance_started and maintenance_ended reach
// events mode, and false otherwise — valid against OutgoingWebhookEvent, which requires it.
func TestBodyKeptBack(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	for _, kept := range []bool{true, false} {
		in := bodyFixture(f)
		in.Group.KeptBack = kept
		render, err := s.eventBodies(t.Context(), f, in)
		if err != nil {
			t.Fatal(err)
		}
		for i, ev := range []groups.Event{groups.EventCreated, groups.EventMaintenanceStarted,
			groups.EventMaintenanceEnded} {
			raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: int64(i + 1), Event: ev,
				BySystem: ev == groups.EventMaintenanceStarted}, OccurredAt: t0})
			if err != nil {
				t.Fatal(err)
			}
			var v any
			if err := json.Unmarshal(raw, &v); err != nil || schema.VisitJSON(v) != nil {
				t.Fatalf("%s: %v %v\n%s", ev, err, schema.VisitJSON(v), raw)
			}
			var b Body
			_ = json.Unmarshal(raw, &b)
			if ev == groups.EventMaintenanceStarted {
				if b.Actor != (Actor{Kind: "system", Transport: "system"}) {
					t.Errorf("maintenance actor %+v", b.Actor)
				}
			} else if b.Actor.Kind != "user" {
				t.Errorf("actor of %s: %s", ev, b.Actor.Kind)
			}
			if b.Event != string(ev) || b.AlertGroup.KeptBack != kept ||
				!strings.Contains(string(raw), fmt.Sprintf(`"kept_back":%v`, kept)) {
				t.Errorf("%s kept back %v: %s", ev, kept, raw)
			}
		}
	}
	var v any
	_ = json.Unmarshal([]byte(`{"version":1,"event":"created","notify":false,"mentions":[],"sequence":1,
		"occurred_at":"2026-10-04T14:05:00Z","actor":{"kind":"system","transport":"system"},"alert_group":{
		"number":1,"id":"AGAAAAAAAAAA21","title":"t","status":"firing","route":{"id":"RTAAAAAAAAAAA1","name":"r"},
		"urgent":false,"severity_level":"warning","started_at":"2026-10-04T14:05:00Z","url":"https://m/ag",
		"teams":[],"assignees":[]},"alerts":[]}`), &v)
	if schema.VisitJSON(v) == nil {
		t.Error("a body without kept_back is valid")
	}
}

// TestBodyTeams is C-15.FR-2 revised for L2 and C-09.FR-22: team_joined and unknown_team_value reach events mode one to
// one, Quiet, and the alert_group of every event carries teams — the id, name and slug of each Team in the order they
// joined, a deleted one by its name — and an empty list for an Alert Group without Teams.
func TestBodyTeams(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	in := bodyFixture(f)
	for _, c := range []struct {
		group int64
		want  string
	}{
		{21, `[{"id":"TM0000000000PA","name":"Payments","slug":"payments"},` +
			`{"id":"TM0000000000SE","name":"Search","slug":"search"}]`},
		{22, `[]`},
	} {
		in.Group.ID = c.group
		render, err := s.eventBodies(t.Context(), f, in)
		if err != nil {
			t.Fatal(err)
		}
		for i, e := range []groups.Event{groups.EventTeamJoined, groups.EventUnknownTeamValue} {
			raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: int64(i + 1), Event: e},
				OccurredAt: t0})
			if err != nil {
				t.Fatal(err)
			}
			var v any
			_ = json.Unmarshal(raw, &v)
			if err := schema.VisitJSON(v); err != nil {
				t.Fatalf("%s: %v\n%s", e, err, raw)
			}
			var b struct {
				Event      string `json:"event"`
				Notify     bool   `json:"notify"`
				AlertGroup struct {
					Teams json.RawMessage `json:"teams"`
				} `json:"alert_group"`
			}
			_ = json.Unmarshal(raw, &b)
			if b.Event != string(e) || b.Notify || string(b.AlertGroup.Teams) != c.want {
				t.Errorf("#%d %s: %s", c.group, e, raw)
			}
		}
	}
}

// TestBodyDestinationJoined is C-15.FR-2 revised by C-26.FR-5: destination_joined carries the Destination the Alert
// Group joined in its destination {id, name, type}, valid against OutgoingWebhookEvent, Loud with its Mentions while
// it fires; no other event carries a destination, even one recorded with a Destination by mistake.
func TestBodyDestinationJoined(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	render, err := s.eventBodies(t.Context(), f, bodyFixture(f))
	if err != nil {
		t.Fatal(err)
	}
	dest := &groups.JoinedDestination{ID: 9, PublicID: "DSAAAAAAAAAAA9", Name: "search-notice", Type: "mattermost"}
	for _, c := range []struct {
		event groups.Event
		want  string
	}{
		{groups.EventDestinationJoined, `{"id":"DSAAAAAAAAAAA9","name":"search-notice","type":"mattermost"}`},
		{groups.EventAlertsAdded, ``},
	} {
		raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: 5, Event: c.event, Destination: dest},
			Notify: true, Mentions: []mentions.Target{{Kind: mentions.TargetEveryone, Everyone: "all"}},
			OccurredAt: t0})
		if err != nil {
			t.Fatal(err)
		}
		var v any
		_ = json.Unmarshal(raw, &v)
		if err := schema.VisitJSON(v); err != nil {
			t.Fatalf("%s: %v\n%s", c.event, err, raw)
		}
		var b struct {
			Event       string          `json:"event"`
			Notify      bool            `json:"notify"`
			Destination json.RawMessage `json:"destination"`
		}
		_ = json.Unmarshal(raw, &b)
		if b.Event != string(c.event) || !b.Notify || string(b.Destination) != c.want {
			t.Errorf("%s: %s", c.event, raw)
		}
	}
}

// TestBodyEscalationStepSkipped is C-15.FR-2 revised by C-32.FR-14: escalation_step_skipped carries the chain, the
// step and the reason in its escalation_step {chain, step, reason, users}, valid against OutgoingWebhookEvent, Quiet
// without Mentions, with the person of a skip of a person and a null chain once the chain was deleted; no other event
// carries it.
func TestBodyEscalationStepSkipped(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	render, err := s.eventBodies(t.Context(), f, bodyFixture(f))
	if err != nil {
		t.Fatal(err)
	}
	chain := &groups.ChainEntry{Run: 3, Chain: 5, ChainPublicID: "ECAAAAAAAAAAP5", ChainName: "payments", Step: 3}
	viewer := &groups.Page{Users: []groups.PagedUser{{ID: 4, PublicID: "SRAAAAAAAAAAP4", Name: "Vic", Login: "vic"}},
		Reason: groups.SkipViewer}
	for _, c := range []struct {
		event  groups.Event
		chain  *groups.ChainEntry
		reason string
		page   *groups.Page
		want   string
	}{
		{groups.EventEscalationStepSkipped, chain, groups.SkipSeverity, nil,
			`{"chain":{"id":"ECAAAAAAAAAAP5","name":"payments"},"step":3,"reason":"severity","users":[]}`},
		{groups.EventEscalationStepSkipped, &groups.ChainEntry{Run: 3, Step: 2}, groups.SkipViewer, viewer,
			`{"chain":null,"step":2,"reason":"viewer","users":[{"id":"SRAAAAAAAAAAP4","name":"Vic","login":"vic"}]}`},
		{groups.EventAlertsAdded, chain, "", nil, ``},
	} {
		raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: 6, Event: c.event, Loudness: groups.Quiet,
			Chain: c.chain, Reason: c.reason, Page: c.page}, OccurredAt: t0})
		if err != nil {
			t.Fatal(err)
		}
		var v any
		_ = json.Unmarshal(raw, &v)
		if err := schema.VisitJSON(v); err != nil {
			t.Fatalf("%s: %v\n%s", c.event, err, raw)
		}
		var b struct {
			Event      string          `json:"event"`
			Notify     bool            `json:"notify"`
			Mentions   []any           `json:"mentions"`
			Escalation json.RawMessage `json:"escalation_step"`
			Page       json.RawMessage `json:"page"`
		}
		_ = json.Unmarshal(raw, &b)
		if b.Event != string(c.event) || b.Notify || len(b.Mentions) != 0 || string(b.Escalation) != c.want ||
			len(b.Page) != 0 {
			t.Errorf("%s: %s", c.event, raw)
		}
	}
}

// TestBodyEscalationWebhook is C-32.FR-13, C-32.AC-9 and C-15.FR-2 revised: escalation_webhook carries the Alert Group
// as every event, the chain and the step in escalation_step with a null reason and no users, and the step's
// Destination in destination, valid against OutgoingWebhookEvent, Quiet without Mentions and with no reason of the
// actor; a deleted chain is null. No other event but destination_joined carries a destination.
func TestBodyEscalationWebhook(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	render, err := s.eventBodies(t.Context(), f, bodyFixture(f))
	if err != nil {
		t.Fatal(err)
	}
	ops := &groups.JoinedDestination{ID: 77, PublicID: "DSAAAAAAAAAAOB", Name: "ops-bot", Type: "webhook"}
	for _, c := range []struct {
		event       groups.Event
		chain       *groups.ChainEntry
		dest        *groups.JoinedDestination
		escalation  string
		destination string
	}{
		{groups.EventEscalationWebhook,
			&groups.ChainEntry{Run: 3, Chain: 5, ChainPublicID: "ECAAAAAAAAAADO", ChainName: "devops", Step: 1}, ops,
			`{"chain":{"id":"ECAAAAAAAAAADO","name":"devops"},"step":1,"reason":null,"users":[]}`,
			`{"id":"DSAAAAAAAAAAOB","name":"ops-bot","type":"webhook"}`},
		{groups.EventEscalationWebhook, &groups.ChainEntry{Run: 3, Step: 4}, ops,
			`{"chain":null,"step":4,"reason":null,"users":[]}`,
			`{"id":"DSAAAAAAAAAAOB","name":"ops-bot","type":"webhook"}`},
		{groups.EventEscalationStepSkipped, &groups.ChainEntry{Run: 3, Step: 2}, ops,
			`{"chain":null,"step":2,"reason":null,"users":[]}`, ``},
	} {
		raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: 7, Event: c.event, Loudness: groups.Quiet,
			Chain: c.chain, Destination: c.dest}, OccurredAt: t0})
		if err != nil {
			t.Fatal(err)
		}
		var v any
		_ = json.Unmarshal(raw, &v)
		if err := schema.VisitJSON(v); err != nil {
			t.Fatalf("%s: %v\n%s", c.event, err, raw)
		}
		var b struct {
			Event       string          `json:"event"`
			Notify      bool            `json:"notify"`
			Mentions    []any           `json:"mentions"`
			Sequence    int64           `json:"sequence"`
			Actor       map[string]any  `json:"actor"`
			AlertGroup  map[string]any  `json:"alert_group"`
			Alerts      []any           `json:"alerts"`
			Escalation  json.RawMessage `json:"escalation_step"`
			Destination json.RawMessage `json:"destination"`
			Page        json.RawMessage `json:"page"`
		}
		_ = json.Unmarshal(raw, &b)
		if b.Event != string(c.event) || b.Notify || len(b.Mentions) != 0 || b.Sequence != 7 ||
			string(b.Escalation) != c.escalation || string(b.Destination) != c.destination || len(b.Page) != 0 ||
			b.Actor["reason"] != nil || b.AlertGroup["id"] == nil || b.Alerts == nil {
			t.Errorf("%s: %s", c.event, raw)
		}
	}
}

// TestBodyPageNotDelivered is C-15.FR-2 revised by C-30.FR-7: page_not_delivered carries the Page in its page {users,
// gateway, reason}, valid against OutgoingWebhookEvent, Quiet without Mentions; no other event carries a page, even
// one recorded with a Page by mistake, and a Page by Mention has a null gateway.
func TestBodyPageNotDelivered(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	render, err := s.eventBodies(t.Context(), f, bodyFixture(f))
	if err != nil {
		t.Fatal(err)
	}
	call := &groups.Page{Users: []groups.PagedUser{{ID: 4, PublicID: "SRAAAAAAAAAAP4", Name: "Petr", Login: "petr"}},
		Gateway: &groups.PageGateway{ID: 7, PublicID: "CNAAAAAAAAAAG7", Name: "Example Gateway"},
		Reason:  groups.PageCallRefused}
	mention := &groups.Page{Users: call.Users, Reason: groups.PageCallUnknown}
	direct := &groups.Page{Users: call.Users, DirectConnection: &groups.PageConnection{ID: 33, PublicID: "CN000000000033", Name: "Support", Type: "telegram"}}
	unsupported := &groups.Page{Users: call.Users, DirectConnection: &groups.PageConnection{ID: 34, PublicID: "CN000000000034", Name: "Ops", Type: "bridge"}, Reason: groups.PageNoAccountLink}
	for _, c := range []struct {
		event groups.Event
		page  *groups.Page
		want  string
	}{
		{groups.EventPageNotDelivered, call, `{"users":[{"id":"SRAAAAAAAAAAP4","name":"Petr","login":"petr"}],` +
			`"gateway":{"id":"CNAAAAAAAAAAG7","name":"Example Gateway"},"direct_connection":null,"reason":"call_refused","chain":null,` +
			`"step":null,"importance":null}`},
		{groups.EventPageNotDelivered, mention, `{"users":[{"id":"SRAAAAAAAAAAP4","name":"Petr","login":"petr"}],` +
			`"gateway":null,"direct_connection":null,"reason":"call_unknown","chain":null,"step":null,"importance":null}`},
		{groups.EventPaged, direct, `{"users":[{"id":"SRAAAAAAAAAAP4","name":"Petr","login":"petr"}],` +
			`"gateway":null,"direct_connection":{"id":"CN000000000033","name":"Support","type":"telegram"},` +
			`"reason":null,"chain":null,"step":null,"importance":null}`},
		{groups.EventPageNotDelivered, unsupported, `{"users":[{"id":"SRAAAAAAAAAAP4","name":"Petr","login":"petr"}],` +
			`"gateway":null,"direct_connection":{"id":"CN000000000034","name":"Ops","type":"bridge"},` +
			`"reason":"no_account_link","chain":null,"step":null,"importance":null}`},
		{groups.EventAlertsAdded, call, ``},
	} {
		raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: 6, Event: c.event, Loudness: groups.Quiet,
			Page: c.page}, OccurredAt: t0})
		if err != nil {
			t.Fatal(err)
		}
		var v any
		_ = json.Unmarshal(raw, &v)
		if err := schema.VisitJSON(v); err != nil {
			t.Fatalf("%s: %v\n%s", c.event, err, raw)
		}
		var b struct {
			Event    string          `json:"event"`
			Notify   bool            `json:"notify"`
			Mentions []any           `json:"mentions"`
			Page     json.RawMessage `json:"page"`
		}
		_ = json.Unmarshal(raw, &b)
		if b.Event != string(c.event) || b.Notify || len(b.Mentions) != 0 || string(b.Page) != c.want {
			t.Errorf("%s: %s", c.event, raw)
		}
	}
}

// TestBodyPaged is C-15.FR-2 and C-15.FR-11 revised for L2 with C-32.FR-11: paged in events mode is Loud, carries its
// people as user targets of mentions — or the Team of a page_team step as a team target, or everyone — and its Page
// with the chain, the step and the importance, valid against OutgoingWebhookEvent; a chain deleted since is null and
// a page_team step has no importance; a page_not_delivered of a step carries its chain, step and importance too.
func TestBodyPaged(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	render, err := s.eventBodies(t.Context(), f, bodyFixture(f))
	if err != nil {
		t.Fatal(err)
	}
	ivan := groups.PagedUser{ID: 4, PublicID: "SRAAAAAAAAAAIV", Name: "Ivan", Login: "ivan"}
	chain := &groups.ChainEntry{Run: 3, Chain: 2, ChainPublicID: "ECAAAAAAAAAADV", ChainName: "devops", Step: 1}
	ivanTarget := mentions.Target{Kind: mentions.TargetUser, User: &mentions.User{PublicID: ivan.PublicID,
		Name: ivan.Name, Login: ivan.Login}}
	for _, c := range []struct {
		name         string
		event        groups.Event
		loud         bool
		chain        *groups.ChainEntry
		page         *groups.Page
		targets      []mentions.Target
		wantMentions string
		wantPage     string
	}{
		{"people", groups.EventPaged, true, chain, &groups.Page{ID: 9, Users: []groups.PagedUser{ivan},
			Importance: "important"}, []mentions.Target{ivanTarget},
			`[{"type":"user","id":"SRAAAAAAAAAAIV","name":"Ivan","login":"ivan"}]`,
			`{"users":[{"id":"SRAAAAAAAAAAIV","name":"Ivan","login":"ivan"}],"gateway":null,"direct_connection":null,"reason":null,` +
				`"chain":{"id":"ECAAAAAAAAAADV","name":"devops"},"step":1,"importance":"important"}`},
		{"the whole Team", groups.EventPaged, true, &groups.ChainEntry{Run: 3, Step: 2},
			&groups.Page{ID: 10, Team: &groups.PageTeam{ID: 5}},
			[]mentions.Target{{Kind: mentions.TargetTeam, Team: &mentions.TeamTarget{Slug: "payments",
				Name: "Payments"}}},
			`[{"type":"team","name":"Payments","slug":"payments"}]`,
			`{"users":[],"gateway":null,"direct_connection":null,"reason":null,"chain":null,"step":2,"importance":null}`},
		{"everyone", groups.EventPaged, true, chain, &groups.Page{ID: 11, Everyone: "here"},
			[]mentions.Target{{Kind: mentions.TargetEveryone, Everyone: "here"}},
			`[{"type":"everyone","token":"here"}]`,
			`{"users":[],"gateway":null,"direct_connection":null,"reason":null,"chain":{"id":"ECAAAAAAAAAADV","name":"devops"},"step":1,` +
				`"importance":null}`},
		{"not delivered", groups.EventPageNotDelivered, false, chain, &groups.Page{ID: 9,
			Users: []groups.PagedUser{ivan}, Reason: groups.PageRepliesFailed, Importance: "normal"}, nil, `[]`,
			`{"users":[{"id":"SRAAAAAAAAAAIV","name":"Ivan","login":"ivan"}],"gateway":null,"direct_connection":null,` +
				`"reason":"not_delivered","chain":{"id":"ECAAAAAAAAAADV","name":"devops"},"step":1,` +
				`"importance":"normal"}`},
	} {
		loudness := groups.Quiet
		if c.loud {
			loudness = groups.Loud
		}
		raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: 8, Event: c.event, Loudness: loudness,
			Chain: c.chain, Page: c.page}, Notify: c.loud, Mentions: c.targets, OccurredAt: t0})
		if err != nil {
			t.Fatal(err)
		}
		var v any
		_ = json.Unmarshal(raw, &v)
		if err := schema.VisitJSON(v); err != nil {
			t.Fatalf("%s: %v\n%s", c.name, err, raw)
		}
		var b struct {
			Event    string          `json:"event"`
			Notify   bool            `json:"notify"`
			Mentions json.RawMessage `json:"mentions"`
			Page     json.RawMessage `json:"page"`
		}
		_ = json.Unmarshal(raw, &b)
		if b.Event != string(c.event) || b.Notify != c.loud || string(b.Mentions) != c.wantMentions ||
			string(b.Page) != c.wantPage {
			t.Errorf("%s: %s", c.name, raw)
		}
	}
}

// Version 1 events already queued at upgrade have no direct_connection. The same schema
// must also accept the explicit null in fresh events for Mentions and calls.
func TestBodyPageBeforeDirectMessages(t *testing.T) {
	schema := eventSchema(t)
	s, f := newService(t)
	render, err := s.eventBodies(t.Context(), f, bodyFixture(f))
	if err != nil {
		t.Fatal(err)
	}
	gateway := &groups.PageGateway{ID: 7, PublicID: "CNAAAAAAAAAAG7", Name: "Example Gateway"}
	for _, tc := range []struct {
		event   groups.Event
		gateway *groups.PageGateway
		reason  string
	}{
		{groups.EventPaged, nil, ""},
		{groups.EventPaged, gateway, ""},
		{groups.EventPageNotDelivered, nil, groups.PageNoAccountLink},
		{groups.EventPageNotDelivered, gateway, groups.PageCallRefused},
	} {
		p := &groups.Page{Users: []groups.PagedUser{{ID: 4, PublicID: "SRAAAAAAAAAAP4", Name: "Petr", Login: "petr"}},
			Gateway: tc.gateway, Reason: tc.reason}
		raw, err := render(delivery.EventBody{Event: groups.Recorded{Seq: 6, Event: tc.event, Page: p},
			Notify: tc.event == groups.EventPaged && tc.gateway == nil, OccurredAt: t0})
		if err != nil {
			t.Fatal(err)
		}
		var current map[string]any
		if err := json.Unmarshal(raw, &current); err != nil {
			t.Fatal(err)
		}
		page, ok := current["page"].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing Page in %s", tc.event, raw)
		}
		if conn, ok := page["direct_connection"]; !ok || conn != nil {
			t.Fatalf("%s: expected an explicit null in %s", tc.event, raw)
		}
		if err := schema.VisitJSON(current); err != nil {
			t.Fatalf("current %s: %v", tc.event, err)
		}
		delete(page, "direct_connection")
		if err := schema.VisitJSON(current); err != nil {
			t.Errorf("earlier %s: %v", tc.event, err)
		}
	}
}
