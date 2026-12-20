// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/routing"
)

// fakeEvent is a row of webhook_events.
type fakeEvent struct {
	id, dest, group, seq  int64
	webhookID, event      string
	notify                bool
	body                  []byte
	state                 string
	attempts              int64
	firstFailed           *time.Time
	next                  time.Time
	owner                 string
	until                 time.Time
	errorClass, lastError *string
	deliveredAt, received *time.Time
	created               time.Time
}

// head reports whether e is the pending event with the lowest sequence of its Alert Group and Destination.
func (f *fakeDB) head(e *fakeEvent) bool {
	return e.state == "pending" && !slices.ContainsFunc(f.webhookEvents, func(p *fakeEvent) bool {
		return p.dest == e.dest && p.group == e.group && p.state == "pending" && p.seq < e.seq
	})
}

func (f *fakeDB) webhookEvent(id int64) *fakeEvent {
	for _, e := range f.webhookEvents {
		if e.id == id {
			return e
		}
	}
	return nil
}

// eventDue reports whether an event of the Destination dest came due at due with its lease free at now.
func (f *fakeDB) eventDue(dest int64, due, now time.Time) bool {
	return slices.ContainsFunc(f.webhookEvents, func(e *fakeEvent) bool {
		return e.dest == dest && e.state == "pending" && !e.next.After(due) && (e.owner == "" || !e.until.After(now))
	})
}

// eventWork adds the head events of healthy Destinations, or of those whose next event is the probe, that are not
// skipped to the next work, as NextDeliveryWork does.
func (f *fakeDB) eventWork(add func(next time.Time, owner string, until time.Time),
	skipped func(dest int64) bool) {
	for _, e := range f.webhookEvents {
		ds := f.dests[e.dest]
		if f.head(e) && !ds.deleted && (ds.health == "healthy" || ds.probeOnNext) && !skipped(e.dest) {
			add(e.next, e.owner, e.until)
		}
	}
}

// pendingEvents counts the pending events of a Destination.
func (f *fakeDB) pendingEvents(dest int64) int64 {
	var n int64
	for _, e := range f.webhookEvents {
		if e.dest == dest && e.state == "pending" {
			n++
		}
	}
	return n
}

// leasedOf reports whether a call of the Destination holds a lease at now.
func (f *fakeDB) leasedOf(dest int64, now time.Time) bool {
	return slices.ContainsFunc(f.deliveries, func(d *fakeDelivery) bool {
		return d.dest == dest && d.owner != "" && d.until.After(now)
	}) || slices.ContainsFunc(f.webhookEvents, func(e *fakeEvent) bool {
		return e.dest == dest && e.owner != "" && e.until.After(now)
	})
}

func (f *fakeDB) InsertWebhookEvent(_ context.Context, arg dbgen.InsertWebhookEventParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("InsertWebhookEvent"); err != nil {
		return err
	}
	if d := f.dests[arg.DestinationID]; d != nil && d.deleted {
		return nil // InsertWebhookEvent queues nothing for a deleted Destination
	}
	if slices.ContainsFunc(f.webhookEvents, func(e *fakeEvent) bool {
		return e.dest == arg.DestinationID && e.group == arg.AlertGroupID && e.seq == arg.Sequence
	}) {
		return nil
	}
	e := &fakeEvent{id: f.id(), dest: arg.DestinationID, group: arg.AlertGroupID, seq: arg.Sequence,
		webhookID: arg.WebhookID, event: arg.Event, notify: arg.Notify, body: arg.Body, state: "pending",
		next: arg.Now, created: arg.Now}
	if arg.ReceivedAt.Valid {
		e.received = at(arg.ReceivedAt.Time)
	}
	f.webhookEvents = append(f.webhookEvents, e)
	return nil
}

func (f *fakeDB) ClaimDueWebhookEvents(_ context.Context, arg dbgen.ClaimDueWebhookEventsParams) (
	[]dbgen.ClaimDueWebhookEventsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ClaimDueWebhookEvents"); err != nil {
		return nil, err
	}
	var due []*fakeEvent
	for _, e := range f.webhookEvents {
		ds := f.dests[e.dest]
		if f.head(e) && !e.next.After(arg.Due) && (e.owner == "" || !e.until.After(arg.Now)) &&
			ds.health == "healthy" && !ds.deleted && !slices.Contains(arg.SkipDestinations, e.dest) {
			due = append(due, e)
		}
	}
	slices.SortFunc(due, func(a, b *fakeEvent) int { return cmp.Or(a.next.Compare(b.next), cmp.Compare(a.id, b.id)) })
	var out []dbgen.ClaimDueWebhookEventsRow
	for _, e := range due {
		if len(out) == int(arg.Lim) {
			break
		}
		e.owner, e.until = arg.Owner, arg.LeaseUntil
		out = append(out, dbgen.ClaimDueWebhookEventsRow{ID: e.id, NextAttemptAt: e.next, DestinationID: e.dest,
			AlertGroupID: e.group})
	}
	// The order of RETURNING is not guaranteed; the worker sorts.
	slices.Reverse(out)
	return out, nil
}

func (f *fakeDB) GetLeasedWebhookEvent(_ context.Context, arg dbgen.GetLeasedWebhookEventParams) (
	dbgen.GetLeasedWebhookEventRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetLeasedWebhookEvent"); err != nil {
		return dbgen.GetLeasedWebhookEventRow{}, err
	}
	e := f.webhookEvent(arg.ID)
	if e == nil || e.state != "pending" || e.owner != arg.Owner || !e.until.After(arg.Now) {
		return dbgen.GetLeasedWebhookEventRow{}, pgx.ErrNoRows
	}
	ds, g := f.dests[e.dest], f.groups[e.group]
	row := dbgen.GetLeasedWebhookEventRow{ID: e.id, AlertGroupID: e.group, Sequence: e.seq, WebhookID: e.webhookID,
		Event: e.event, Body: e.body, Attempts: e.attempts, DestinationID: ds.id, DestinationPublicID: ds.publicID,
		DestinationName: ds.name, DestinationType: ds.typ, DestinationHealth: ds.health,
		AlertGroupPublicID: g.publicID, Number: g.number, GroupUnpublished: !g.published, GroupKeptBack: g.keptBack}
	if e.received != nil {
		row.ReceivedAt = pgtype.Timestamptz{Time: *e.received, Valid: true}
	}
	return row, nil
}

func (f *fakeDB) RenewWebhookEventLease(_ context.Context, arg dbgen.RenewWebhookEventLeaseParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RenewWebhookEventLease"); err != nil {
		return err
	}
	if e := f.webhookEvent(arg.ID); e.owner == arg.Owner {
		e.until = arg.LeaseUntil
	}
	return nil
}

func (f *fakeDB) RescheduleWebhookEvent(_ context.Context, arg dbgen.RescheduleWebhookEventParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RescheduleWebhookEvent"); err != nil {
		return err
	}
	if e := f.webhookEvent(arg.ID); e.owner == arg.Owner {
		e.next, e.owner, e.until = arg.At, "", time.Time{}
	}
	return nil
}

// leased is the pending event id this replica holds, or nil.
func (f *fakeDB) leased(id int64, owner string) *fakeEvent {
	if e := f.webhookEvent(id); e != nil && e.owner == owner && e.state == "pending" {
		return e
	}
	return nil
}

func (f *fakeDB) RecordWebhookEventDelivered(_ context.Context, arg dbgen.RecordWebhookEventDeliveredParams) (int64,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordWebhookEventDelivered"); err != nil {
		return 0, err
	}
	e := f.leased(arg.ID, arg.Owner)
	if e == nil {
		return 0, pgx.ErrNoRows
	}
	e.state, e.deliveredAt, e.errorClass, e.lastError, e.owner, e.until = "delivered", at(arg.Now), nil, nil, "",
		time.Time{}
	return e.id, nil
}

func (f *fakeDB) GetCreatedEventDeliveredAt(_ context.Context, arg dbgen.GetCreatedEventDeliveredAtParams) (time.Time,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetCreatedEventDeliveredAt"); err != nil {
		return time.Time{}, err
	}
	ours := func(e *fakeEvent) bool { return e.dest == arg.DestinationID && e.group == arg.AlertGroupID }
	if slices.ContainsFunc(f.webhookEvents, func(e *fakeEvent) bool {
		return ours(e) && e.event == string(groups.EventMaintenanceStarted)
	}) {
		return time.Time{}, pgx.ErrNoRows
	}
	for _, e := range f.webhookEvents {
		if ours(e) && e.event == "created" && e.state == "delivered" {
			return *e.deliveredAt, nil
		}
	}
	return time.Time{}, pgx.ErrNoRows
}

func (f *fakeDB) RecordWebhookEventRetry(_ context.Context, arg dbgen.RecordWebhookEventRetryParams) (
	dbgen.RecordWebhookEventRetryRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordWebhookEventRetry"); err != nil {
		return dbgen.RecordWebhookEventRetryRow{}, err
	}
	e := f.leased(arg.ID, arg.Owner)
	if e == nil {
		return dbgen.RecordWebhookEventRetryRow{}, pgx.ErrNoRows
	}
	e.next, e.owner, e.until = arg.At, "", time.Time{}
	if arg.Counted {
		e.attempts++
		if e.firstFailed == nil {
			e.firstFailed = at(arg.Now)
		}
	}
	e.errorClass, e.lastError = textPtr(arg.ErrorClass), textPtr(arg.Error)
	row := dbgen.RecordWebhookEventRetryRow{Attempts: e.attempts}
	if e.firstFailed != nil {
		row.FirstFailedAt = pgtype.Timestamptz{Time: *e.firstFailed, Valid: true}
	}
	return row, nil
}

func textPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func (f *fakeDB) RecordWebhookEventNotDelivered(_ context.Context, arg dbgen.RecordWebhookEventNotDeliveredParams) (
	int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RecordWebhookEventNotDelivered"); err != nil {
		return 0, err
	}
	e := f.leased(arg.ID, arg.Owner)
	if e == nil {
		return 0, pgx.ErrNoRows
	}
	e.state, e.errorClass, e.lastError, e.owner, e.until = "not_delivered", at2(arg.ErrorClass), at2(arg.Error), "",
		time.Time{}
	return e.id, nil
}

func (f *fakeDB) ReleaseWebhookEventLease(_ context.Context, arg dbgen.ReleaseWebhookEventLeaseParams) (int64,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ReleaseWebhookEventLease"); err != nil {
		return 0, err
	}
	e := f.webhookEvent(arg.ID)
	if e == nil || e.owner != arg.Owner {
		return 0, pgx.ErrNoRows
	}
	e.owner, e.until = "", time.Time{}
	return e.dest, nil
}

func (f *fakeDB) LeaseOldestWaitingEvent(_ context.Context, arg dbgen.LeaseOldestWaitingEventParams) (
	dbgen.LeaseOldestWaitingEventRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LeaseOldestWaitingEvent"); err != nil {
		return dbgen.LeaseOldestWaitingEventRow{}, err
	}
	var oldest *fakeEvent
	for _, e := range f.webhookEvents { // in id order
		if e.dest != arg.DestinationID || !f.head(e) {
			continue
		}
		if oldest == nil || (oldest.next.After(arg.Due) && !e.next.After(arg.Due)) {
			oldest = e
		}
	}
	if e := oldest; e != nil {
		free := e.owner == "" || !e.until.After(arg.Now)
		if free {
			e.owner, e.until = arg.Owner, arg.LeaseUntil
		}
		return dbgen.LeaseOldestWaitingEventRow{ID: e.id, Free: free}, nil
	}
	return dbgen.LeaseOldestWaitingEventRow{}, pgx.ErrNoRows
}

func (f *fakeDB) AbandonWebhookEvents(_ context.Context, arg dbgen.AbandonWebhookEventsParams) (
	[]dbgen.AbandonWebhookEventsRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("AbandonWebhookEvents"); err != nil {
		return nil, err
	}
	var out []dbgen.AbandonWebhookEventsRow
	for _, e := range f.webhookEvents {
		if e.dest != arg.DestinationID || e.state != "pending" {
			continue
		}
		e.state, e.errorClass, e.lastError = "not_delivered", at2("unknown"), at2(arg.Error)
		out = append(out, dbgen.AbandonWebhookEventsRow{AlertGroupID: e.group, Event: e.event,
			AlertGroupPublicID: f.groups[e.group].publicID})
	}
	return out, nil
}

func (f *fakeDB) ResetWebhookEventBudgets(_ context.Context, arg dbgen.ResetWebhookEventBudgetsParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ResetWebhookEventBudgets"); err != nil {
		return err
	}
	for _, e := range f.webhookEvents {
		if e.dest == arg.DestinationID && e.state == "pending" {
			e.attempts, e.firstFailed = 0, nil
			if (e.errorClass == nil || *e.errorClass != "retry_after") && e.next.After(arg.Now) {
				e.next = arg.Now
			}
		}
	}
	return nil
}

func (f *fakeDB) receivesEvents(group, dest int64) bool {
	if active, ok := f.webhookReach[[2]int64{group, dest}]; ok {
		return active
	}
	return slices.ContainsFunc(f.webhookEvents, func(e *fakeEvent) bool {
		return e.group == group && e.dest == dest && e.event != string(groups.EventEscalationWebhook)
	})
}

func (f *fakeDB) SetWebhookReach(_ context.Context, arg dbgen.SetWebhookReachParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SetWebhookReach"); err != nil {
		return err
	}
	if f.webhookReach == nil {
		f.webhookReach = make(map[[2]int64]bool)
	}
	for i, active := range arg.Active {
		f.webhookReach[[2]int64{arg.AlertGroupIds[i], arg.DestinationIds[i]}] = active
	}
	return nil
}

func (f *fakeDB) DeleteExpiredWebhookEvents(_ context.Context, arg dbgen.DeleteExpiredWebhookEventsParams) (int64,
	error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("DeleteExpiredWebhookEvents"); err != nil {
		return 0, err
	}
	var n int64
	f.webhookEvents = slices.DeleteFunc(f.webhookEvents, func(e *fakeEvent) bool {
		if n < int64(arg.BatchSize) && e.state != "pending" && e.created.Before(arg.Cutoff) {
			if e.event != string(groups.EventEscalationWebhook) {
				if f.webhookReach == nil {
					f.webhookReach = make(map[[2]int64]bool)
				}
				key := [2]int64{e.group, e.dest}
				if _, ok := f.webhookReach[key]; !ok {
					f.webhookReach[key] = true
				}
			}
			n++
			return true
		}
		return false
	})
	return n, nil
}

// fakeSender is the events-mode endpoint: it records each request and answers the scripted outcomes in order, then
// ok.
type fakeSender struct {
	mu      sync.Mutex
	calls   []delivery.EventCall
	links   []outbound.Links
	answers []delivery.Outcome
	before  func()
}

func (s *fakeSender) SendEvent(ctx context.Context, c delivery.EventCall) delivery.Outcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, c)
	s.links = append(s.links, outbound.LinksOf(ctx))
	if s.before != nil {
		b := s.before
		s.before = nil
		s.mu.Unlock()
		b()
		s.mu.Lock()
	}
	if len(s.answers) == 0 {
		return delivery.Outcome{Kind: delivery.OutcomeOK, Status: 200}
	}
	out := s.answers[0]
	s.answers = s.answers[1:]
	return out
}

// sent are the events of the calls, as "event@group" in order.
func (s *fakeSender) sent(t *testing.T) []string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.calls))
	for i, c := range s.calls {
		var b stubBody
		if err := json.Unmarshal(c.Body, &b); err != nil {
			t.Fatal(err)
		}
		out[i] = fmt.Sprintf("%s@%d", b.Event, b.Group)
	}
	return out
}

// stubBody is the body stubBodies renders: what delivery hands over for each event.
type stubBody struct {
	Version  int                `json:"version"`
	Event    string             `json:"event"`
	Notify   bool               `json:"notify"`
	Sequence int64              `json:"sequence"`
	Group    int64              `json:"group"`
	Route    string             `json:"route"`
	Actor    string             `json:"actor"`
	Mentions []mentions.Target  `json:"mentions"`
	At       time.Time          `json:"at"`
	Status   groups.Status      `json:"status"`
	Kind     audit.ActorKind    `json:"kind"`
	Extra    map[string]float64 `json:"extra,omitempty"`
}

// stubBodies renders the stub body of each event of a change; err fails reading the change, and failRender the
// rendering of an event.
type stubBodies struct {
	err, failRender error
	sources         []delivery.EventSource
}

func (b *stubBodies) EventBodies(_ context.Context, _ groups.DBTX, in delivery.EventSource) (delivery.BodyFunc,
	error) {
	if b.err != nil {
		return nil, b.err
	}
	b.sources = append(b.sources, in)
	return func(e delivery.EventBody) ([]byte, error) {
		if b.failRender != nil {
			return nil, b.failRender
		}
		return json.Marshal(stubBody{Version: 1, Event: string(e.Event.Event), Notify: e.Notify, Sequence: e.Event.Seq,
			Group: in.Group.ID, Route: in.RoutePublicID, Actor: string(in.Actor.Transport), Mentions: e.Mentions,
			At: e.OccurredAt, Status: in.Group.Status, Kind: in.Actor.Kind})
	}, nil
}

// eventsEnv is the env with the webhook Destination 12 in the events mode on Route 1 alone, its sender and bodies.
type eventsEnv struct {
	*env
	sender *fakeSender
	bodies *stubBodies
}

func newEventsEnv(t *testing.T, mentioner delivery.Mentioner) *eventsEnv {
	t.Helper()
	e := newEnv(t)
	// Its own public_id keeps its series apart from those the other tests check.
	e.db.dests[destWH].mode, e.db.dests[destWH].publicID = "events", "DSAAAAAAAAAAEV"
	e.db.routeDests[routeID] = []int64{destWH}
	delete(e.w.Adapters, delivery.TypeWebhook)
	ee := &eventsEnv{env: e, sender: &fakeSender{}, bodies: &stubBodies{}}
	e.svc = delivery.New(delivery.Config{OrgID: orgID, Store: e.store, Business: e.business, Real: e.real,
		Log: e.w.Log, Renderer: stubRenderer{}, Bodies: ee.bodies, Mentions: mentioner})
	e.w.Events = ee.sender
	return ee
}

// addGroup adds the Alert Group id on Route 1.
func (e *eventsEnv) addGroup(id int64) *groups.Group {
	e.db.groups[id] = &fakeGroup{id: id, publicID: fmt.Sprintf("AGAAAAAAAAAA%02d", id%100), number: id,
		title: "g", status: "firing", route: routeID, created: e.business.Now()}
	return &groups.Group{ID: id, PublicID: e.db.groups[id].publicID, Number: id, RouteID: routeID, Title: "g",
		Status: groups.StatusFiring}
}

func event(seq int64, ev groups.Event, v groups.Variant) groups.Recorded {
	return groups.Recorded{Seq: seq, Event: ev, Variant: v}
}

var webUser = groups.Actor{Kind: audit.ActorUser, Transport: audit.TransportAPI, Person: audit.User(3, "SR3")}

// drain runs rounds until the worker has nothing due now.
func (e *eventsEnv) drain(t *testing.T) {
	t.Helper()
	for range 20 {
		n := len(e.sender.calls)
		e.round(t)
		if len(e.sender.calls) == n {
			return
		}
	}
}

// TestWebhookEventsPaged is C-15.FR-2 and C-15.FR-11 revised for L2 with C-32.FR-11: paged reaches an events-mode
// Destination as an event, Loud, with the people of its Page as user targets of its mentions — or the Team of a
// page_team step as a team target by its slug and name, or everyone in the chat by its token — and never the
// Destination's Mention entries, which are not resolved for it; a Team that cannot be read fails the change.
func TestWebhookEventsPaged(t *testing.T) {
	const team = 7
	for _, c := range []struct {
		name string
		page *groups.Page
		want string
	}{
		{"people", &groups.Page{ID: 1, Users: []groups.PagedUser{{ID: 4, PublicID: "SRAAAAAAAAAAIV", Name: "Ivan",
			Login: "ivan"}, {ID: 5, PublicID: "SRAAAAAAAAAAPE", Name: "Petr", Login: "petr"}}},
			"user:SRAAAAAAAAAAIV/Ivan/ivan,user:SRAAAAAAAAAAPE/Petr/petr"},
		{"the whole Team", &groups.Page{ID: 2, Team: &groups.PageTeam{ID: team}}, "team:payments/Payments"},
		{"everyone", &groups.Page{ID: 3, Everyone: "here"}, "everyone:here"},
		{"a Team deleted for good", &groups.Page{ID: 4, Team: &groups.PageTeam{ID: 99}}, ""},
		{"without its Page", nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := &fakeMentioner{}
			e := newEventsEnv(t, m)
			e.db.teamRefs = map[int64]dbgen.ListEntryTeamsRow{team: {ID: team, PublicID: "TMAAAAAAAAAAA7",
				Name: "Payments", Slug: "payments"}}
			e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, groups.Recorded{Seq: 3,
				Event: groups.EventPaged, Variant: groups.VariantAny, Loudness: groups.Loud,
				Mentions: []groups.Mention{groups.MentionPaged}, Page: c.page})
			e.drain(t)
			if len(e.sender.calls) != 1 || len(m.reqs) != 0 {
				t.Fatalf("calls %d, mentions resolved %d", len(e.sender.calls), len(m.reqs))
			}
			var b stubBody
			if err := json.Unmarshal(e.sender.calls[0].Body, &b); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, x := range b.Mentions {
				switch {
				case x.User != nil:
					got = append(got, x.Kind+":"+x.User.PublicID+"/"+x.User.Name+"/"+x.User.Login)
				case x.Team != nil:
					got = append(got, x.Kind+":"+x.Team.Slug+"/"+x.Team.Name)
				default:
					got = append(got, x.Kind+":"+x.Everyone)
				}
			}
			if b.Event != "paged" || !b.Notify || strings.Join(got, ",") != c.want {
				t.Errorf("body %+v, mentions %v", b, got)
			}
		})
	}
	// Two events-mode Destinations read the Team of the Page once.
	e := newEventsEnv(t, &fakeMentioner{})
	e.db.teamRefs = map[int64]dbgen.ListEntryTeamsRow{team: {ID: team, Name: "Payments", Slug: "payments"}}
	e.db.dests[19] = &fakeDest{id: 19, publicID: "DSAAAAAAAAAA19", name: "hook-2", typ: delivery.TypeWebhook,
		mode: "events", health: "healthy", limit: 600, per: 60}
	e.db.routeDests[routeID] = []int64{destWH, 19}
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, groups.Recorded{Seq: 3, Event: groups.EventPaged,
		Variant: groups.VariantAny, Loudness: groups.Loud, Page: &groups.Page{ID: 2, Team: &groups.PageTeam{ID: team}}})
	if len(e.db.webhookEvents) != 2 || e.db.calls["ListEntryTeams"] != 1 {
		t.Errorf("%d events, %d reads of the team", len(e.db.webhookEvents), e.db.calls["ListEntryTeams"])
	}
	e = newEventsEnv(t, &fakeMentioner{})
	e.db.fail["ListEntryTeams"] = errBoom
	if err := e.svc.Enqueue(t.Context(), fakeTx{}, groups.Rendering{Group: e.group(groups.StatusFiring, "t"),
		Actor: groups.System, Events: []groups.Recorded{{Seq: 3, Event: groups.EventPaged, Variant: groups.VariantAny,
			Loudness: groups.Loud, Page: &groups.Page{ID: 2, Team: &groups.PageTeam{ID: team}}}}}); !errors.Is(err,
		errBoom) {
		t.Errorf("a team that cannot be read: %v", err)
	}
}

// TestWebhookEventsQuietRow is C-15.FR-2 revised by C-36.FR-3: an events-mode outgoing webhook takes notify from the
// loudness an event was recorded with, so a row the Route made Quiet — alerts_added of a firing Alert Group on a Route
// without new_alerts — goes out with notify false and no Mentions, the Destination's Mention entries not asked; the
// same row recorded Loud goes out with notify true and the targets of its entries.
func TestWebhookEventsQuietRow(t *testing.T) {
	for _, loud := range []bool{false, true} {
		t.Run(fmt.Sprint(loud), func(t *testing.T) {
			m := &fakeMentioner{}
			e := newEventsEnv(t, m)
			ev := event(2, groups.EventAlertsAdded, groups.VariantFiring)
			ev.Loudness = groups.Quiet
			if loud {
				ev.Loudness, ev.Mentions = groups.Loud, []groups.Mention{groups.MentionNewAlerts}
			} else {
				e.unlist(mentions.KindNewAlerts)
			}
			e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, ev)
			e.drain(t)
			if len(e.sender.calls) != 1 || len(e.db.webhookEvents) != 1 || e.db.webhookEvents[0].notify != loud {
				t.Fatalf("calls %d, events %+v", len(e.sender.calls), e.db.webhookEvents)
			}
			var b stubBody
			if err := json.Unmarshal(e.sender.calls[0].Body, &b); err != nil {
				t.Fatal(err)
			}
			if b.Notify != loud || (len(b.Mentions) == 1) != loud || (len(m.reqs) == 1) != loud {
				t.Errorf("body %+v, requests %+v", b, m.reqs)
			}
		})
	}
}

// TestWebhookEventsEveryRow is C-15.FR-2 and AC-11: every row of the lifecycle event tables produces exactly one
// events-mode request whose event is the row's name and whose notify the loudness the event was recorded with, Quiet
// rows and rows with nothing to show in a messenger included, with version 1 and the event's number as sequence;
// delivery events are never sent.
func TestWebhookEventsEveryRow(t *testing.T) {
	for i, row := range delivery.Table {
		t.Run(fmt.Sprintf("%s/%s", row.Event, row.Variant), func(t *testing.T) {
			e := newEventsEnv(t, &fakeMentioner{})
			actor, v := webUser, row.Variant
			if row.Event == groups.EventResolved {
				v = groups.VariantAny
				if row.Variant == delivery.VariantSystem {
					actor = groups.System
				}
			}
			g := lifecycleRow(row)
			ev := groups.Recorded{Seq: int64(i + 1), Event: row.Event, Variant: v, Loudness: g.Loudness,
				Mentions: g.Mentions}
			if row.Event == groups.EventEscalationWebhook {
				// It goes to the Destination of its step only, here the Route's own.
				ev.Destination = &groups.JoinedDestination{ID: destWH, PublicID: "DSAAAAAAAAAAEV", Type: "webhook"}
			}
			if row.Event == groups.EventPaged {
				// Its people are its Mentions (TestWebhookEventsPaged).
				ev.Page = &groups.Page{ID: 1, Users: []groups.PagedUser{{ID: 4, PublicID: "SRAAAAAAAAAAIV"}}}
			}
			e.enqueue(t, e.group(groups.StatusFiring, "t"), actor, ev)
			if len(e.db.webhookEvents) != 1 {
				t.Fatalf("events %d", len(e.db.webhookEvents))
			}
			we := e.db.webhookEvents[0]
			if we.event != string(row.Event) || we.notify != (g.Loudness == groups.Loud) || we.seq != int64(i+1) ||
				!strings.HasPrefix(we.webhookID, "msg_") || len(we.webhookID) != 30 {
				t.Fatalf("event %+v", we)
			}
			e.drain(t)
			if len(e.sender.calls) != 1 {
				t.Fatalf("calls %d", len(e.sender.calls))
			}
			var b stubBody
			if err := json.Unmarshal(e.sender.calls[0].Body, &b); err != nil {
				t.Fatal(err)
			}
			loud := g.Loudness == groups.Loud
			if b.Version != 1 || b.Event != string(row.Event) || b.Notify != loud || b.Sequence != int64(i+1) {
				t.Errorf("body %+v", b)
			}
			if wantMentions := loud && len(g.Mentions) > 0; (len(b.Mentions) > 0) != wantMentions {
				t.Errorf("mentions %+v", b.Mentions)
			}
			if c := e.sender.calls[0]; c.Class != outbound.ClassDelivery || c.WebhookID != we.webhookID ||
				c.Destination.ID != destWH || we.group == 0 ||
				e.sender.links[0] != (outbound.Links{Destination: destWH, AlertGroup: we.group}) {
				t.Errorf("call %+v, links %+v", c, e.sender.links)
			}
			if we.state != "delivered" || len(e.rec.Calls()) != 0 {
				t.Errorf("state %s, messenger calls %d", we.state, len(e.rec.Calls()))
			}
		})
	}
	for _, r := range delivery.DeliveryEvents {
		if slices.ContainsFunc(delivery.Table, func(row delivery.Row) bool { return string(row.Event) == r.Name }) {
			t.Errorf("the delivery event %s is a lifecycle event", r.Name)
		}
	}
}

// TestWebhookEventsAttach is C-37.FR-15, C-37.AC-9 and C-15.FR-2 revised for L2: each of the five events of Attach and
// Detach, from a rendering of an attached Alert Group or of its main one, is queued exactly once to the events-mode
// Destination of the Route and sent one to one, Quiet with notify false and without Mentions, its body rendered from
// the Alert Group after the change — attached to its main Alert Group on attached and on a status_followed that keeps
// it attached, on its own on detached and on the status_followed of a resolve, the main Alert Group on its own.
func TestWebhookEventsAttach(t *testing.T) {
	main := int64(1287)
	for i, c := range []struct {
		event    groups.Event
		status   groups.Status
		attached *int64
	}{
		{groups.EventAttached, groups.StatusAcknowledged, &main},
		{groups.EventStatusFollowed, groups.StatusSnoozed, &main},
		{groups.EventStatusFollowed, groups.StatusResolved, nil},
		{groups.EventDetached, groups.StatusAcknowledged, nil},
		{groups.EventAlertGroupAttached, groups.StatusFiring, nil},
		{groups.EventAlertGroupDetached, groups.StatusFiring, nil},
	} {
		t.Run(fmt.Sprintf("%s/%s", c.event, c.status), func(t *testing.T) {
			e := newEventsEnv(t, &fakeMentioner{})
			g := e.group(c.status, "t")
			g.AttachedToID = c.attached
			ev := groups.Recorded{Seq: int64(i + 1), Event: c.event, Variant: groups.VariantAny,
				Loudness: groups.Quiet}
			// The Alert Group is attached before or after the change, except the main Alert Group of its own two.
			attached := c.event != groups.EventAlertGroupAttached && c.event != groups.EventAlertGroupDetached
			if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: webUser,
				Events: []groups.Recorded{ev}, Attached: attached}); err != nil {
				t.Fatal(err)
			}
			if len(e.db.webhookEvents) != 1 {
				t.Fatalf("events %+v", e.db.webhookEvents)
			}
			if we := e.db.webhookEvents[0]; we.event != string(c.event) || we.notify || we.seq != int64(i+1) {
				t.Errorf("event %+v", we)
			}
			if len(e.bodies.sources) != 1 || e.bodies.sources[0].Group.AttachedToID != c.attached {
				t.Errorf("rendered from %+v", e.bodies.sources)
			}
			e.drain(t)
			if len(e.sender.calls) != 1 {
				t.Fatalf("calls %d", len(e.sender.calls))
			}
			var b stubBody
			if err := json.Unmarshal(e.sender.calls[0].Body, &b); err != nil {
				t.Fatal(err)
			}
			if b.Event != string(c.event) || b.Notify || len(b.Mentions) != 0 {
				t.Errorf("body %+v", b)
			}
		})
	}
}

// TestWebhookEventsBody is C-15.FR-2 and FR-11: the body is rendered when the event is queued, with the Route, the
// actor, the time and the Alert Group after the change; a Loud event carries its Mentions in the Destination and a
// Quiet one none; the receipt time of the Snapshot is kept for the latency.
func TestWebhookEventsBody(t *testing.T) {
	m := &fakeMentioner{}
	e := newEventsEnv(t, m)
	received := business0.Add(-3 * time.Second)
	g := e.group(groups.StatusFiring, "t")
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
		Events:     []groups.Recorded{created(), event(2, groups.EventAlertsAdded, groups.VariantAcknowledged)},
		ReceivedAt: &received}); err != nil {
		t.Fatal(err)
	}
	if len(e.db.webhookEvents) != 2 {
		t.Fatalf("events %d", len(e.db.webhookEvents))
	}
	var first, second stubBody
	_ = json.Unmarshal(e.db.webhookEvents[0].body, &first)
	_ = json.Unmarshal(e.db.webhookEvents[1].body, &second)
	if first.Route != "RTAAAAAAAAAAA1" || first.Group != groupID || !first.At.Equal(business0) ||
		first.Kind != audit.ActorSystem || len(first.Mentions) != 1 || first.Mentions[0].Everyone != "new_alert_group" {
		t.Errorf("created %+v", first)
	}
	if second.Notify || len(second.Mentions) != 0 {
		t.Errorf("alerts_added %+v", second)
	}
	if len(m.reqs) != 1 || m.reqs[0].DestinationType != delivery.TypeWebhook || m.reqs[0].Seq != 1 ||
		m.reqs[0].ConnectionID != nil || !m.reqs[0].At.Equal(business0) {
		t.Errorf("mention requests %+v", m.reqs)
	}
	if r := e.db.webhookEvents[0].received; r == nil || !r.Equal(received) {
		t.Errorf("received %v", r)
	}
	if e.db.notified == 0 {
		t.Error("the workers were not woken")
	}
	e.business.Advance(time.Second)
	e.drain(t)
	if !strings.Contains(scrape(t), `muster_delivery_latency_seconds_count{destination="DSAAAAAAAAAAEV"}`) {
		t.Error("no latency")
	}
	if !strings.Contains(scrape(t),
		`muster_delivery_attempts_total{destination="DSAAAAAAAAAAEV",kind="webhook_event",outcome="delivered"}`) {
		t.Error("no attempts")
	}
}

// TestWebhookEventsQueueing covers what queues no event: no events-mode Destination or no Bodies, and the failures
// of reading the change, of the Mentions, of the body and of the insert.
func TestWebhookEventsQueueing(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.dests[destWH].mode = "template"
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	if len(e.db.webhookEvents) != 0 || len(e.db.deliveries) != 1 {
		t.Fatalf("template mode: events %d, deliveries %d", len(e.db.webhookEvents), len(e.db.deliveries))
	}

	e = newEventsEnv(t, nil)
	e.db.dests[destWH].mode = "both"
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	if len(e.db.webhookEvents) != 1 || len(e.db.deliveries) != 1 {
		t.Fatalf("mode both: events %d, deliveries %d", len(e.db.webhookEvents), len(e.db.deliveries))
	}

	e = newEventsEnv(t, nil)
	e.svc = delivery.New(delivery.Config{OrgID: orgID, Store: e.store, Business: e.business, Log: e.w.Log,
		Renderer: stubRenderer{}})
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	if len(e.db.webhookEvents) != 0 || len(e.db.deliveries) != 0 {
		t.Fatalf("no bodies: events %d, deliveries %d", len(e.db.webhookEvents), len(e.db.deliveries))
	}

	boom := errors.New("boom")
	for name, set := range map[string]func(e *eventsEnv){
		"bodies":   func(e *eventsEnv) { e.bodies.err = boom },
		"render":   func(e *eventsEnv) { e.bodies.failRender = boom },
		"insert":   func(e *eventsEnv) { e.db.fail["InsertWebhookEvent"] = boom },
		"mentions": func(e *eventsEnv) { e.svc = nil },
	} {
		t.Run(name, func(t *testing.T) {
			m := &fakeMentioner{}
			e := newEventsEnv(t, m)
			if name == "mentions" {
				m.fail = boom
			} else {
				set(e)
			}
			err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring, "t"),
				Actor: groups.System, Events: []groups.Recorded{created()}})
			if !errors.Is(err, boom) {
				t.Fatalf("err %v", err)
			}
		})
	}
}

// TestWebhookEventsOrder is C-15.FR-2 and AC-6: created, acknowledged and resolved of one Alert Group arrive in this
// order, each with its own webhook-id; acknowledged answered once with 503 and Retry-After is retried exactly as asked
// with the same webhook-id and body, and resolved is not sent before it succeeds; the events of another Alert Group
// do not wait.
func TestWebhookEventsOrder(t *testing.T) {
	e := newEventsEnv(t, nil)
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.enqueue(t, g, webUser, event(2, groups.EventAcknowledged, groups.VariantAny))
	e.enqueue(t, g, webUser, event(3, groups.EventResolved, groups.VariantAny))
	e.sender.answers = []delivery.Outcome{{Kind: delivery.OutcomeOK},
		{Kind: delivery.OutcomeRetryAfter, RetryAfter: 2 * time.Second, Status: 503, Error: "answered 503"}}
	e.drain(t)
	if got := e.sender.sent(t); !slices.Equal(got, []string{"created@21", "acknowledged@21"}) {
		t.Fatalf("sent %v", got)
	}
	other := e.addGroup(22)
	e.enqueue(t, other, groups.System, created())
	e.drain(t)
	if got := e.sender.sent(t); len(got) != 3 || got[2] != "created@22" {
		t.Fatalf("other group waited: %v", got)
	}
	ack := e.db.webhookEvents[1]
	if ack.state != "pending" || ack.attempts != 0 || *ack.errorClass != "retry_after" ||
		!ack.next.Equal(business0.Add(2*time.Second)) {
		t.Fatalf("ack %+v", ack)
	}
	e.business.Advance(2 * time.Second)
	e.drain(t)
	got := e.sender.sent(t)
	if !slices.Equal(got[3:], []string{"acknowledged@21", "resolved@21"}) {
		t.Fatalf("sent %v", got)
	}
	calls := e.sender.calls
	if calls[1].WebhookID != calls[3].WebhookID || string(calls[1].Body) != string(calls[3].Body) ||
		calls[0].WebhookID == calls[1].WebhookID || calls[3].WebhookID == calls[4].WebhookID {
		t.Error("webhook ids")
	}
	for _, we := range e.db.webhookEvents {
		if we.state != "delivered" || we.deliveredAt == nil {
			t.Errorf("event %+v", we)
		}
	}
}

// TestWebhookEventsBeforeConfigurationEdits is C-11.FR-3 for an outgoing webhook in the mode both: its events share
// the Destination's bucket with its Root requests, and a request that a change of configuration alone made waits
// behind an event that is due, then goes with the next token.
func TestWebhookEventsBeforeConfigurationEdits(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.dests[destWH].mode = "both"
	e.w.Adapters[delivery.TypeWebhook] = e.rec
	e.db.dests[destWH].limit = 600
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	e.drain(t)
	if e.rec.Count(deliverytest.MethodPublish) != 1 || len(e.sender.calls) != 1 {
		t.Fatalf("published %d, events %d", e.rec.Count(deliverytest.MethodPublish), len(e.sender.calls))
	}
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring, "renamed"),
		Actor: groups.System, Configuration: true}); err != nil {
		t.Fatal(err)
	}
	e.enqueue(t, e.group(groups.StatusFiring, "renamed"), groups.System,
		event(2, groups.EventAnnotationsChanged, groups.VariantAny))
	if d := e.db.deliveries[0]; d.state != "pending" || !d.configOnly {
		t.Fatalf("the request of the re-render: %s, configuration only %v", d.state, d.configOnly)
	}
	e.db.dests[destWH].limit = 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	e.round(t)
	if got := e.sender.sent(t); !slices.Equal(got, []string{"created@21", "annotations_changed@21"}) ||
		e.rec.Count(deliverytest.MethodUpdate) != 0 {
		t.Fatalf("events %v, %d requests of the re-render", got, e.rec.Count(deliverytest.MethodUpdate))
	}
	e.business.Advance(time.Minute + delivery.TokenMargin)
	e.round(t)
	if n := e.rec.Count(deliverytest.MethodUpdate); n != 1 || e.db.deliveries[0].state != "delivered" {
		t.Errorf("%d requests of the re-render, %s", n, e.db.deliveries[0].state)
	}
}

// TestWebhookEventsNotDelivered is C-15.FR-6 and AC-7, AC-5: an unknown answer — 400, 413, 422 or a redirect — ends
// that event as Not delivered with the Destination healthy, with the not_delivered delivery event and the
// webhook_event_not_delivered line, and the next event follows; a template error ends it the same way with its class.
func TestWebhookEventsNotDelivered(t *testing.T) {
	e := newEventsEnv(t, nil)
	g := e.group(groups.StatusAcknowledged, "t")
	for i := range 5 {
		e.enqueue(t, g, webUser, event(int64(i+1), groups.EventAcknowledged, groups.VariantAny))
	}
	e.sender.answers = []delivery.Outcome{
		{Kind: delivery.OutcomeUnknown, Status: 400, Error: "answered 400: bad"},
		{Kind: delivery.OutcomeUnknown, Status: 413, Error: "answered 413"},
		{Kind: delivery.OutcomeUnknown, Status: 422, Error: "answered 422"},
		{Kind: delivery.OutcomeUnknown, Status: 302, Error: "redirect to http://elsewhere.example.org/x refused"},
		{Kind: delivery.OutcomeTemplateError, Error: "the request template failed: url: the Secret token is not set"},
	}
	e.drain(t)
	if len(e.sender.calls) != 5 || e.db.dests[destWH].health != "healthy" {
		t.Fatalf("calls %d, health %s", len(e.sender.calls), e.db.dests[destWH].health)
	}
	for i, we := range e.db.webhookEvents {
		if we.state != "not_delivered" {
			t.Errorf("event %d: %s", i, we.state)
		}
	}
	if c := *e.db.webhookEvents[4].errorClass; c != "template_error" {
		t.Errorf("class %s", c)
	}
	if len(e.db.events) != 5 || e.db.events[3].Kind != string(delivery.EventNotDelivered) ||
		e.db.events[3].Error.String != "redirect to http://elsewhere.example.org/x refused" ||
		!e.db.events[3].AlertGroupID.Valid || e.db.events[4].ErrorClass.String != "template_error" {
		t.Fatalf("delivery events %+v", e.db.events)
	}
	log := e.log.String()
	if !strings.Contains(log, `"event":"webhook_event_not_delivered"`) || !strings.Contains(log, `"status":"302"`) ||
		!strings.Contains(log, `"group":"AGAAAAAAAAAA21"`) || !strings.Contains(log, `"status":""`) {
		t.Errorf("log %s", log)
	}
}

// TestWebhookEventsBroken is C-15.FR-6, AC-7 and AC-9, C-11.FR-9 and FR-19: 404 makes the Destination Broken and the
// event waits; events that come due meanwhile are queued, none dropped; the probe attempts the oldest waiting event
// and, once it succeeds, the rest follow in order with a fresh budget.
func TestWebhookEventsBroken(t *testing.T) {
	e := newEventsEnv(t, nil)
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, webUser, event(1, groups.EventUnacknowledged, groups.VariantCommand))
	e.sender.answers = []delivery.Outcome{{Kind: delivery.OutcomeFatal, Status: 404, Error: "answered 404"}}
	e.drain(t)
	ds := e.db.dests[destWH]
	if ds.health != "broken" || *ds.brokenCause != "fatal" || *ds.brokenReason != "answered 404" {
		t.Fatalf("dest %+v", ds)
	}
	e.enqueue(t, g, webUser, event(2, groups.EventAcknowledged, groups.VariantAny))
	e.enqueue(t, g, webUser, event(3, groups.EventResolved, groups.VariantAny))
	e.business.Advance(48 * time.Hour)
	e.real.Advance(time.Hour)
	e.drain(t)
	if got := e.sender.sent(t); !slices.Equal(got, []string{"unacknowledged@21", "unacknowledged@21",
		"acknowledged@21", "resolved@21"}) {
		t.Fatalf("sent %v", got)
	}
	if ds.health != "healthy" || e.db.calls["ResetWebhookEventBudgets"] != 1 {
		t.Fatalf("dest %+v", ds)
	}
}

// TestWebhookEventsProbeOnNext is C-11.FR-9: an outgoing webhook has no Destination check, so with nothing waiting
// the probe marks it, and the next event is attempted as soon as it comes due; one leased elsewhere waits.
func TestWebhookEventsProbeOnNext(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.breakDest(destWH, "down")
	e.business.Advance(delivery.BrokenProbeInterval)
	e.round(t)
	ds := e.db.dests[destWH]
	if !ds.probeOnNext || len(e.sender.calls) != 0 {
		t.Fatalf("dest %+v", ds)
	}
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	if next := e.round(t); len(e.sender.calls) != 1 || ds.health != "healthy" {
		t.Fatalf("calls %d, health %s, next %v", len(e.sender.calls), ds.health, next)
	}

	e = newEventsEnv(t, nil)
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	e.breakDest(destWH, "down")
	e.db.webhookEvents[0].owner, e.db.webhookEvents[0].until = "r2", real0.Add(time.Hour)
	e.business.Advance(delivery.BrokenProbeInterval)
	e.round(t)
	if len(e.sender.calls) != 0 || e.db.dests[destWH].health != "broken" {
		t.Fatal("the event leased elsewhere was sent")
	}
	e.db.fail["LeaseOldestWaitingEvent"] = errBoom
	e.business.Advance(delivery.BrokenProbeInterval)
	e.round(t)
	if !strings.Contains(e.log.String(), "lease the oldest waiting webhook event") {
		t.Error("no failure logged")
	}
}

// TestWebhookEventsTransient is C-11.FR-8: a Transient answer is retried after the backoff, an attempt of the budget;
// when the budget runs out the Destination becomes Broken as unavailable, and a failing probe keeps it Broken with the
// error as its reason.
func TestWebhookEventsTransient(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.w.Random = func() float64 { return 0 }
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	for range delivery.TransientBudgetAttempts {
		e.sender.answers = append(e.sender.answers, delivery.Outcome{Kind: delivery.OutcomeTransient,
			Error: "connection refused"})
	}
	for range delivery.TransientBudgetAttempts {
		e.drain(t)
		e.business.Advance(delivery.TransientBackoffMax)
	}
	ds, we := e.db.dests[destWH], e.db.webhookEvents[0]
	if ds.health != "broken" || *ds.brokenCause != "unavailable" || we.state != "pending" ||
		we.attempts != delivery.TransientBudgetAttempts {
		t.Fatalf("dest %+v event %+v", ds, we)
	}
	e.sender.answers = []delivery.Outcome{{Kind: delivery.OutcomeTransient, Error: "still refused"}}
	e.business.Advance(delivery.BrokenProbeInterval)
	e.drain(t)
	if ds.health != "broken" || *ds.brokenReason != "still refused" {
		t.Fatalf("dest %+v", ds)
	}
}

// TestWebhookEventsEarliestFirst: a round sends the due head events of one claimed batch earliest first, whatever order
// the claim returns them in; here the events queued later are due first.
func TestWebhookEventsEarliestFirst(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.dests[destWH].limit = 600
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	e.enqueue(t, e.addGroup(22), groups.System, created())
	e.enqueue(t, e.addGroup(23), groups.System, created())
	evs := e.db.webhookEvents
	if len(evs) != 3 || evs[0].id >= evs[1].id || evs[1].id >= evs[2].id {
		t.Fatalf("events %+v", evs)
	}
	now := e.business.Now()
	evs[0].next, evs[1].next, evs[2].next = now, now.Add(-2*time.Minute), now.Add(-time.Minute)
	e.round(t)
	var sent []int64
	for _, c := range e.sender.calls {
		for _, ev := range evs {
			if ev.webhookID == c.WebhookID {
				sent = append(sent, ev.id)
			}
		}
	}
	if want := []int64{evs[1].id, evs[2].id, evs[0].id}; !slices.Equal(sent, want) {
		t.Errorf("sent %v, want %v", sent, want)
	}
}

// TestWebhookEventsWorkerPaths covers the paths of a claimed event: a limiter without a token reschedules it, a lease
// lost or an event ended while its call was in flight gives up the lease, the failures of each step are logged, and
// without a sender the event is Not delivered.
func TestWebhookEventsWorkerPaths(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.dests[destWH].limit, e.db.dests[destWH].per = 1, 60
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.enqueue(t, e.addGroup(22), groups.System, created())
	e.round(t)
	if len(e.sender.calls) != 1 || !e.db.webhookEvents[1].next.After(business0) || e.db.webhookEvents[1].owner != "" {
		t.Fatalf("calls %d, second %+v", len(e.sender.calls), e.db.webhookEvents[1])
	}

	for _, name := range []string{"ClaimDueWebhookEvents", "GetLeasedWebhookEvent", "TakeTokens",
		"RenewWebhookEventLease", "RescheduleWebhookEvent"} {
		t.Run(name, func(t *testing.T) {
			e := newEventsEnv(t, nil)
			if name == "RescheduleWebhookEvent" {
				e.db.dests[destWH].limit = 1
				e.enqueue(t, e.addGroup(22), groups.System, created())
			}
			e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
			e.db.fail[name] = errBoom
			if _, err := e.w.Round(t.Context()); name == "ClaimDueWebhookEvents" && !errors.Is(err, errBoom) {
				t.Fatalf("err %v", err)
			}
			if name != "ClaimDueWebhookEvents" && !strings.Contains(e.log.String(), "delivery_work_failed") {
				t.Errorf("log %s", e.log.String())
			}
		})
	}

	for _, out := range []delivery.Outcome{{Kind: delivery.OutcomeOK}, {Kind: delivery.OutcomeRetryAfter,
		RetryAfter: time.Second}, {Kind: delivery.OutcomeTransient}, {Kind: delivery.OutcomeFatal},
		{Kind: delivery.OutcomeUnknown}} {
		t.Run("ended/"+string(out.Kind), func(t *testing.T) {
			e := newEventsEnv(t, nil)
			e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
			e.sender.answers = []delivery.Outcome{out}
			e.sender.before = func() {
				e.db.mu.Lock()
				defer e.db.mu.Unlock()
				e.db.webhookEvents[0].state = "not_delivered"
			}
			e.round(t)
			we := e.db.webhookEvents[0]
			if we.state != "not_delivered" || we.owner != "" || e.db.dests[destWH].health != "healthy" {
				t.Fatalf("event %+v", we)
			}
		})
	}

	for _, name := range []string{"RecordWebhookEventDelivered", "RecordWebhookEventRetry",
		"RecordWebhookEventNotDelivered", "ReleaseWebhookEventLease", "InsertDeliveryEvent", "Notify",
		"WipeDestinationSecrets"} {
		t.Run(name, func(t *testing.T) {
			e := newEventsEnv(t, nil)
			e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
			switch name {
			case "RecordWebhookEventRetry":
				e.sender.answers = []delivery.Outcome{{Kind: delivery.OutcomeTransient}}
			case "RecordWebhookEventNotDelivered", "InsertDeliveryEvent", "Notify":
				e.sender.answers = []delivery.Outcome{{Kind: delivery.OutcomeUnknown}}
			case "ReleaseWebhookEventLease", "WipeDestinationSecrets":
				e.sender.before = func() {
					e.db.mu.Lock()
					defer e.db.mu.Unlock()
					e.db.webhookEvents[0].state = "not_delivered"
				}
			}
			e.db.fail[name] = errBoom
			e.round(t)
			if !strings.Contains(e.log.String(), "delivery_work_failed") {
				t.Errorf("log %s", e.log.String())
			}
		})
	}

	e = newEventsEnv(t, nil)
	e.w.Events = nil
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	e.round(t)
	if we := e.db.webhookEvents[0]; we.state != "not_delivered" || *we.lastError != "no sender for outgoing webhook events" {
		t.Fatalf("event %+v", we)
	}
	if !strings.Contains(scrape(t), `kind="webhook_event",outcome="unknown"`) {
		t.Error("no unknown attempt")
	}
}

// TestWebhookEventsDeletion is C-15.FR-12, AC-13 and C-11.FR-14: deleting an events-mode Destination with three events
// queued ends them as Not delivered, each with its delivery event, sends nothing more and wipes its secrets at once;
// an event whose call is in flight keeps the secrets until that call ends, and the worker that records it wipes them.
func TestWebhookEventsDeletion(t *testing.T) {
	e := newEventsEnv(t, nil)
	g := e.group(groups.StatusFiring, "t")
	e.breakDest(destWH, "answered 404")
	for i, ev := range []groups.Event{groups.EventUnresolved, groups.EventAcknowledged, groups.EventResolved} {
		e.enqueue(t, g, webUser, event(int64(i+1), ev, groups.VariantAny))
	}
	ds := e.db.dests[destWH]
	ds.deleted, ds.secrets, ds.named = true, 3, 2
	if err := e.svc.RetireDestination(t.Context(), nil, destWH); err != nil {
		t.Fatal(err)
	}
	for _, we := range e.db.webhookEvents {
		if we.state != "not_delivered" || *we.lastError != "the Destination was deleted" {
			t.Fatalf("event %+v", we)
		}
	}
	if ds.secrets != 0 || ds.named != 0 || len(e.db.events) != 3 ||
		e.db.events[0].Error.String != "the Destination was deleted" {
		t.Fatalf("secrets %d/%d, delivery events %+v", ds.secrets, ds.named, e.db.events)
	}
	e.business.Advance(time.Hour)
	e.drain(t)
	if len(e.sender.calls) != 0 {
		t.Fatalf("sent %d after the deletion", len(e.sender.calls))
	}

	e = newEventsEnv(t, nil)
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	ds = e.db.dests[destWH]
	ds.secrets, ds.named = 2, 1
	var inFlight int
	e.sender.before = func() {
		ds.deleted = true
		if err := e.svc.RetireDestination(t.Context(), nil, destWH); err != nil {
			t.Error(err)
		}
		inFlight = ds.secrets + ds.named
	}
	e.round(t)
	if inFlight != 3 || ds.secrets != 0 || ds.named != 0 || e.db.webhookEvents[0].owner != "" {
		t.Fatalf("secrets in flight %d, after %d/%d", inFlight, ds.secrets, ds.named)
	}

	e = newEventsEnv(t, nil)
	e.db.fail["AbandonWebhookEvents"] = errBoom
	e.db.dests[destWH].deleted = true
	if err := e.svc.RetireDestination(t.Context(), nil, destWH); !errors.Is(err, errBoom) {
		t.Fatalf("err %v", err)
	}
	e = newEventsEnv(t, nil)
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	e.db.dests[destWH].deleted = true
	for _, name := range []string{"InsertDeliveryEvent", "Notify"} {
		e.db.fail[name] = errBoom
		e.db.webhookEvents[0].state = "pending"
		if err := e.svc.RetireDestination(t.Context(), nil, destWH); !errors.Is(err, errBoom) {
			t.Fatalf("%s: err %v", name, err)
		}
		delete(e.db.fail, name)
	}
}

// TestWebhookEventsStorm is C-15.FR-2, AC-10 and C-11.FR-6: during a Storm every new Alert Group is a created event,
// while the messenger of the Route gets the Storm summary.
func TestWebhookEventsStorm(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	r := e.db.routes[routeID]
	r.threshold = 2
	e.db.routes[routeID] = r
	for i := range 6 {
		e.enqueue(t, e.addGroup(int64(30+i)), groups.System, created())
	}
	if len(e.db.webhookEvents) != 6 || len(e.db.storms) != 1 {
		t.Fatalf("events %d, storms %d", len(e.db.webhookEvents), len(e.db.storms))
	}
	e.drain(t)
	if len(e.sender.calls) != 6 {
		t.Fatalf("sent %d", len(e.sender.calls))
	}
}

// TestWebhookEventsJoin is C-15.FR-2 and C-26.FR-6. On an Alert Group published in a messenger,
// a change of configuration can add an events-mode webhook without a lifecycle event of its own.
func TestWebhookEventsJoin(t *testing.T) {
	for _, change := range []string{"Route", "Team", "condition", "deliver to Teams"} {
		t.Run(change, func(t *testing.T) {
			e := newEventsEnv(t, nil)
			e.db.routeDests[routeID] = []int64{destMM}
			e.db.conditions = map[int64]map[int64]string{routeID: {}}
			teams := []int64{teamPayments}
			e.db.groups[groupID].teams = teams
			if change == "condition" {
				e.db.routeDests[routeID] = append(e.db.routeDests[routeID], destWH)
				e.db.conditions[routeID][destWH] = "critical"
			}
			if change == "Team" {
				e.setToTeams(true)
			}
			e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, teams, created())
			e.drain(t)
			g := e.leveled(groups.StatusFiring, "warning", true)
			e.db.teamDests = map[int64][]routing.Entry{teamPayments: {{DestinationID: destWH}}}
			switch change {
			case "Team":
				if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System, Teams: teams,
					Configuration: true, Grows: &groups.Growth{Team: teamPayments, Destination: destWH}}); err != nil {
					t.Fatal(err)
				}
			case "deliver to Teams":
				e.route(t, e.setToTeams(true))
			default:
				e.route(t, e.setCondition(destWH, "any"))
			}
			if len(e.db.deliveries) != 1 || len(e.db.webhookEvents) != 0 {
				t.Fatalf("deliveries %d, events %d", len(e.db.deliveries), len(e.db.webhookEvents))
			}
			main := int64(1287)
			g.AttachedToID = &main
			if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: webUser, Teams: teams,
				Attached: true, Events: []groups.Recorded{attachEvent(2, groups.EventAttached)}}); err != nil {
				t.Fatal(err)
			}
			e.drain(t)
			if got := e.sender.sentTo(t, destWH); !slices.Equal(got, []string{"attached#2"}) {
				t.Errorf("after adding the webhook: %v", got)
			}
		})
	}
}

// A Team save saw the Alert Group at critical. When the worker runs, its level has fallen.
// Only a save by an older replica still needs to evaluate the condition then.
func TestTeamWebhookGrowth(t *testing.T) {
	for _, c := range []struct {
		name, mode                 string
		checked, reached           bool
		wantDeliveries, wantEvents int
	}{
		{"earlier replica", "both", false, false, 2, 1},
		{"unmet condition", "both", true, false, 1, 0},
		{"unmet events", "events", true, false, 1, 0},
		{"unmet template", "template", true, false, 1, 0},
		{"already reached", "both", true, true, 2, 1},
		{"template reached", "template", true, true, 2, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEventsEnv(t, nil)
			e.db.dests[destWH].mode = c.mode
			e.db.routeDests[routeID] = []int64{destMM}
			e.setToTeams(true)
			teams := []int64{teamPayments}
			e.db.groups[groupID].teams = teams
			e.render(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, false, teams, created())
			e.drain(t)
			e.db.teamDests = map[int64][]routing.Entry{teamPayments: {
				{DestinationID: destWH, Condition: routing.ConditionBelowCritical},
			}}
			if c.reached {
				e.db.webhookReach = map[[2]int64]bool{{groupID, destWH}: true}
			}
			g := e.leveled(groups.StatusFiring, "warning", true)
			if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System, Teams: teams,
				Configuration: true, Grows: &groups.Growth{Team: teamPayments, Destination: destWH,
					WebhookReachChecked: c.checked}}); err != nil {
				t.Fatal(err)
			}
			e.render(t, g, webUser, false, teams, event(2, groups.EventNoteAdded, groups.VariantAny))
			if len(e.db.deliveries) != c.wantDeliveries || len(e.db.webhookEvents) != c.wantEvents {
				t.Errorf("deliveries %d, events %d", len(e.db.deliveries), len(e.db.webhookEvents))
			}
		})
	}
}

// The worker shares one update across the batch. Only the check of its exact Team and
// Destination overrides the update, even when another Team reaches the same webhook.
func TestTeamWebhookCurrentEntry(t *testing.T) {
	for _, c := range []struct {
		name                       string
		checked, removed           bool
		wantDeliveries, wantEvents int
	}{
		{"new save after claim", true, false, 1, 0},
		{"new save after removal", true, true, 1, 0},
		{"earlier replica changes condition", false, false, 2, 1},
		{"earlier replica restores entry", false, true, 2, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEventsEnv(t, nil)
			e.db.dests[destWH].mode = "both"
			e.db.routeDests[routeID] = []int64{destMM}
			e.setToTeams(true)
			const other = teamPayments - 1
			teams := []int64{other, teamPayments}
			e.db.groups[groupID].teams = teams
			e.render(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, false, teams, created())
			e.drain(t)
			entry := routing.Entry{DestinationID: destWH, Condition: routing.ConditionBelowCritical}
			e.db.teamDests = map[int64][]routing.Entry{other: {entry}, teamPayments: {{DestinationID: destMM}, entry}}
			e.db.teamChecks = map[[2]int64]bool{
				{other, destWH}: !c.checked, {teamPayments, destMM}: !c.checked, {teamPayments, destWH}: c.checked,
			}
			if c.removed {
				e.db.webhookReach = map[[2]int64]bool{{groupID, destWH}: false}
			}
			update := groups.Growth{Team: teamPayments, Destination: destWH, WebhookReachChecked: !c.checked}
			g := e.leveled(groups.StatusFiring, "warning", true)
			if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
				Teams: teams, Configuration: true, Grows: &update}); err != nil {
				t.Fatal(err)
			}
			if update.WebhookReachChecked == c.checked {
				t.Error("the rendering modified the shared update")
			}
			e.render(t, g, webUser, false, teams, event(2, groups.EventNoteAdded, groups.VariantAny))
			if len(e.db.deliveries) != c.wantDeliveries || len(e.db.webhookEvents) != c.wantEvents {
				t.Errorf("deliveries %d, events %d", len(e.db.deliveries), len(e.db.webhookEvents))
			}
		})
	}
}

// The move starts from the Default route's reach. A hook of the previous Route receives only
// its still-pending creation, even if the Default route names it for a different Severity.
func TestWebhookEventsMove(t *testing.T) {
	for _, c := range []struct {
		name      string
		condition string
	}{
		{"absent", ""}, {"named for critical", "critical"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEventsEnv(t, nil)
			e.withOps()
			e.db.routes[defaultID] = fakeRoute{language: "en", window: 60, name: "Default", threshold: 20}
			e.db.routeDests[defaultID] = []int64{destOps}
			if c.condition != "" {
				e.db.routeDests[defaultID] = append(e.db.routeDests[defaultID], destWH)
				e.db.conditions = map[int64]map[int64]string{defaultID: {destWH: c.condition}}
			}
			g := e.leveled(groups.StatusFiring, "warning", false)
			e.enqueue(t, g, groups.System, created())
			g.RouteID, e.db.groups[groupID].route = defaultID, defaultID
			e.enqueue(t, g, groups.System, event(2, groups.EventMovedToDefaultRoute, groups.VariantAny))
			e.enqueue(t, g, webUser, event(3, groups.EventNoteAdded, groups.VariantAny))
			e.drain(t)
			if got := e.sender.sentTo(t, destWH); !slices.Equal(got, []string{"created#1"}) {
				t.Errorf("old Route: %v", got)
			}
			if got := e.sender.sentTo(t, destOps); !slices.Equal(got, []string{"moved_to_default_route#2", "note_added#3"}) {
				t.Errorf("Default route: %v", got)
			}
		})
	}
}

// Losing the last reference stops events, even after retention and a new reference whose condition
// the Alert Group does not meet. A rise into that condition adds the Destination again.
func TestWebhookEventsLeave(t *testing.T) {
	for _, change := range []string{"Route", "Team", "deliver to Teams"} {
		for _, history := range []string{"pending", "pruned"} {
			t.Run(change+"/"+history, func(t *testing.T) {
				e := newEventsEnv(t, nil)
				e.db.details = 1
				e.db.routeDests[routeID] = []int64{destMM}
				e.db.conditions = map[int64]map[int64]string{routeID: {}}
				e.db.teamDests = map[int64][]routing.Entry{teamPayments: {{DestinationID: destWH}}}
				teams := []int64{teamPayments}
				e.db.groups[groupID].teams = teams
				if change == "Route" {
					e.db.routeDests[routeID] = append(e.db.routeDests[routeID], destWH)
				} else {
					e.setToTeams(true)
				}
				e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, teams, created())
				if history == "pruned" {
					e.drain(t)
					e.business.Advance(25 * time.Hour)
					if n, err := e.svc.PruneWebhookEvents(t.Context(), e.business.Now()); err != nil || n != 1 {
						t.Fatalf("pruned %d: %v", n, err)
					}
				}
				g := e.leveled(groups.StatusFiring, "warning", true)
				switch change {
				case "Route":
					e.route(t, e.setCondition(destWH, ""))
				case "Team":
					delete(e.db.teamDests, teamPayments)
					e.render(t, g, groups.System, true, teams)
				case "deliver to Teams":
					e.route(t, e.setToTeams(false))
				}
				e.route(t, e.setCondition(destWH, "critical"))
				e.render(t, g, webUser, false, teams, event(2, groups.EventNoteAdded, groups.VariantAny))
				g = e.leveled(groups.StatusFiring, "critical", true)
				e.render(t, g, groups.System, false, teams, event(3, groups.EventUrgencyRaised, groups.VariantRemovesNone))
				e.render(t, g, webUser, false, teams, event(4, groups.EventNoteAdded, groups.VariantAny))
				e.drain(t)
				want := []string{"created#1", "urgency_raised#3", "note_added#4"}
				if got := e.sender.sentTo(t, destWH); !slices.Equal(got, want) {
					t.Errorf("events after removal and return: %v", got)
				}
			})
		}
	}
}

func TestWebhookEventsOtherEntryStillNames(t *testing.T) {
	for _, removed := range []string{"Team", "Route"} {
		t.Run(removed, func(t *testing.T) {
			e := newEventsEnv(t, nil)
			e.setToTeams(true)
			e.db.conditions = map[int64]map[int64]string{routeID: {destWH: "below_critical"}}
			e.db.teamDests = map[int64][]routing.Entry{teamPayments: {
				{DestinationID: destWH, Condition: routing.ConditionBelowCritical}}}
			teams := []int64{teamPayments}
			e.db.groups[groupID].teams = teams
			e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, teams, created())
			g := e.leveled(groups.StatusFiring, "critical", true)
			e.db.groups[groupID].severity = "critical"
			e.render(t, g, groups.System, false, teams, event(2, groups.EventUrgencyRaised, groups.VariantRemovesNone))
			if removed == "Route" {
				e.route(t, e.setCondition(destWH, ""))
			} else {
				delete(e.db.teamDests, teamPayments)
				e.render(t, g, groups.System, true, teams)
			}
			e.render(t, g, webUser, false, teams, event(3, groups.EventNoteAdded, groups.VariantAny))
			e.drain(t)
			want := []string{"created#1", "urgency_raised#2", "note_added#3"}
			if got := e.sender.sentTo(t, destWH); !slices.Equal(got, want) {
				t.Errorf("the other entry still names the webhook: %v", got)
			}
		})
	}
}

func TestWebhookMembershipFailures(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.enqueue(t, e.group(groups.StatusFiring, "a"), groups.System, created())
	e.db.routeDests[routeID] = nil
	e.db.fail["RemoveRouteWebhookReach"] = errBoom
	change := e.changeOf(routeID, nil, []int64{destWH})
	if err := e.svc.RouteDestinationsChanged(t.Context(), nil, change); !errors.Is(err, errBoom) {
		t.Errorf("Route removal: %v", err)
	}
	e.db.fail["ListWebhookTeams"] = errBoom
	change.ToTeamsAfter = true
	if err := e.svc.RouteDestinationsChanged(t.Context(), nil, change); !errors.Is(err, errBoom) {
		t.Errorf("Teams of a removed Destination: %v", err)
	}
	e.db.fail["SetWebhookReach"] = errBoom
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.group(groups.StatusFiring, "a"),
		Configuration: true, Actor: groups.System}); !errors.Is(err, errBoom) {
		t.Errorf("re-render: %v", err)
	}
}

// TestPruneWebhookEvents is the retention of outgoing webhook events: those delivered or Not delivered and older than
// retention.alert_details are deleted in batches, pending ones stay, and the secrets of a deleted Destination whose
// last call ended without wiping them are wiped.
func TestPruneWebhookEvents(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.details = 1
	g := e.group(groups.StatusFiring, "t")
	for i := range delivery.RetentionBatch + 3 {
		state := "delivered"
		if i == 0 {
			state = "pending"
		}
		e.db.webhookEvents = append(e.db.webhookEvents, &fakeEvent{id: int64(1000 + i), dest: destWH, group: g.ID,
			seq: int64(i + 1), state: state, created: business0})
	}
	ds := e.db.dests[destWH]
	ds.deleted, ds.secrets = true, 2
	n, err := e.svc.PruneWebhookEvents(t.Context(), business0.Add(25*time.Hour))
	if err != nil || n != delivery.RetentionBatch+2 || len(e.db.webhookEvents) != 1 || ds.secrets != 0 {
		t.Fatalf("pruned %d (%v), left %d, secrets %d", n, err, len(e.db.webhookEvents), ds.secrets)
	}
	for _, name := range []string{"GetRetentionDetailsDays", "DeleteExpiredWebhookEvents", "WipeDestinationSecrets"} {
		e.db.fail[name] = errBoom
		if _, err := e.svc.PruneWebhookEvents(t.Context(), business0); !errors.Is(err, errBoom) {
			t.Errorf("%s: err %v", name, err)
		}
		delete(e.db.fail, name)
	}
}

// TestWebhookEventsQueueAndNext covers the queue gauge and the next wake with events.
func TestWebhookEventsQueueAndNext(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.dests[destWH].limit = 1
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	e.enqueue(t, e.addGroup(22), groups.System, created())
	if err := e.svc.ExportQueue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scrape(t), `muster_delivery_queue{destination="DSAAAAAAAAAAEV"} 2`) {
		t.Error("queue")
	}
	if next := e.round(t); next <= 0 || next > time.Minute {
		t.Fatalf("next %v", next)
	}
}

// TestWebhookEventsDeletedBeforeTheCall is C-15.FR-12: a Destination deleted after its event was claimed and before
// the call ends the event and keeps the lease, so that its secrets wait; the worker that finds the event ended gives
// up the lease and wipes them at once, and sends nothing.
func TestWebhookEventsDeletedBeforeTheCall(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	ds := e.db.dests[destWH]
	ds.secrets, ds.named = 2, 1
	e.db.before["GetLeasedWebhookEvent"] = func() {
		ds.deleted = true
		if err := e.svc.RetireDestination(t.Context(), nil, destWH); err != nil {
			t.Error(err)
		}
		if ds.secrets == 0 {
			t.Error("the secrets were wiped while the event was leased")
		}
	}
	e.round(t)
	we := e.db.webhookEvents[0]
	if len(e.sender.calls) != 0 || we.state != "not_delivered" || we.owner != "" || ds.secrets != 0 || ds.named != 0 {
		t.Fatalf("calls %d, event %+v, secrets %d/%d", len(e.sender.calls), we, ds.secrets, ds.named)
	}
}

// TestWebhookEventsProbeKeepsRetryAfter is C-11.FR-9: the probe takes the oldest head event that is due, so that an
// event that asked to wait is not sent early; the recovery makes the events that waited for a backoff due at once.
func TestWebhookEventsProbeKeepsRetryAfter(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	e.enqueue(t, e.addGroup(22), groups.System, created())
	e.enqueue(t, e.addGroup(23), groups.System, created())
	first, second, third := e.db.webhookEvents[0], e.db.webhookEvents[1], e.db.webhookEvents[2]
	first.next, first.errorClass = business0.Add(time.Hour), at2("retry_after")
	third.next, third.errorClass = business0.Add(time.Hour), at2("transient")
	e.breakDest(destWH, "down")
	e.business.Advance(delivery.BrokenProbeInterval)
	e.round(t)
	if got := e.sender.sent(t); len(got) == 0 || got[0] != "created@22" {
		t.Fatalf("probe sent %v", got)
	}
	if second.state != "delivered" || !first.next.Equal(business0.Add(time.Hour)) || third.state != "delivered" {
		t.Errorf("after recovery: first %+v, third %+v", first, third)
	}
}

// TestWebhookEventsMarkPublished is C-17.FR-1 and C-15.AC-11: on an outgoing webhook in the events mode, which has no
// Root message, the delivered created event is the first Publication, marked at its delivered_at once its outcome
// committed; a later event delivered while the Alert Group is still unmarked marks it when its created event was
// delivered, or at its own delivered_at when no created event was (one not delivered, or a webhook added to a Route
// with an open Alert Group, whose first event is not created); a marked one marks nothing. Each starts the Escalation
// chains, as an Alert made the Alert Group (C-32.FR-5): a delivered created event is that point of the table.
func TestWebhookEventsMarkPublished(t *testing.T) {
	e := newEventsEnv(t, nil)
	calls := e.recordPublished(errBoom)
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.drain(t)
	createdAt := e.business.Now()
	if len(*calls) != 1 || (*calls)[0] != (publishedCall{groupID, createdAt, false, true}) ||
		!strings.Contains(e.log.String(), `"work":"mark_published"`) {
		t.Fatalf("created: calls %+v, log %s", *calls, e.log)
	}
	e.business.Advance(time.Minute)
	e.enqueue(t, g, webUser, event(2, groups.EventAcknowledged, groups.VariantAny))
	e.drain(t)
	if len(*calls) != 2 || (*calls)[1] != (publishedCall{groupID, createdAt, false, true}) {
		t.Fatalf("a later event while unmarked: calls %+v", *calls)
	}
	e.enqueue(t, g, webUser, event(3, groups.EventResolved, groups.VariantAny))
	e.drain(t)
	if len(*calls) != 2 {
		t.Errorf("a marked alert group: calls %+v", *calls)
	}

	e = newEventsEnv(t, nil)
	calls = e.recordPublished()
	g = e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.enqueue(t, g, webUser, event(2, groups.EventAcknowledged, groups.VariantAny))
	e.sender.answers = []delivery.Outcome{{Kind: delivery.OutcomeUnknown, Status: 400, Error: "answered 400"}}
	e.drain(t)
	if got := e.sender.sent(t); len(got) != 2 || len(*calls) != 1 ||
		(*calls)[0] != (publishedCall{groupID, e.business.Now(), false, true}) {
		t.Errorf("created not delivered: sent %v, calls %+v", got, *calls)
	}

	e = newEventsEnv(t, nil)
	calls = e.recordPublished()
	g = e.group(groups.StatusFiring, "t")
	e.business.Advance(time.Hour)
	e.enqueue(t, g, webUser, event(4, groups.EventAcknowledged, groups.VariantAny))
	e.drain(t)
	e.enqueue(t, g, webUser, event(5, groups.EventResolved, groups.VariantAny))
	e.drain(t)
	if got := e.sender.sent(t); len(got) != 2 || len(*calls) != 1 ||
		(*calls)[0] != (publishedCall{groupID, e.business.Now(), false, true}) {
		t.Errorf("webhook added to a route with an open alert group: sent %v, calls %+v", got, *calls)
	}

	e = newEventsEnv(t, nil)
	calls = e.recordPublished(errBoom)
	g = e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.drain(t)
	e.db.fail["GetCreatedEventDeliveredAt"] = errBoom
	e.enqueue(t, g, webUser, event(2, groups.EventAcknowledged, groups.VariantAny))
	e.round(t)
	if len(*calls) != 1 || !strings.Contains(e.log.String(), "read when the created event was delivered: boom") {
		t.Errorf("a failing read: calls %+v, log %s", *calls, e.log)
	}
}

// destOps is the outgoing webhook Destination "ops-bot" in the events mode that the webhook step names, on no Route.
const destOps = 14

// withOps adds the Destination ops-bot, on no Route of the Alert Group.
func (e *eventsEnv) withOps() *groups.JoinedDestination {
	e.db.dests[destOps] = &fakeDest{id: destOps, publicID: "DSAAAAAAAAAAOB", name: "ops-bot", typ: delivery.TypeWebhook,
		health: "healthy", limit: 600, per: 60, mode: "events"}
	return &groups.JoinedDestination{ID: destOps, PublicID: "DSAAAAAAAAAAOB", Name: "ops-bot", Type: "webhook"}
}

// stepEvent is the escalation_webhook of a step that sends to d, recorded as the lifecycle event seq.
func stepEvent(seq int64, d *groups.JoinedDestination) groups.Recorded {
	return groups.Recorded{Seq: seq, Event: groups.EventEscalationWebhook, Loudness: groups.Quiet, Destination: d,
		Chain: &groups.ChainEntry{Run: 1, Chain: 5, ChainPublicID: "EC0000000000DO", ChainName: "devops", Step: 1}}
}

// sentTo are the events of the calls to the Destination d, as "event#sequence" in order.
func (s *fakeSender) sentTo(t *testing.T, d int64) []string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, c := range s.calls {
		if c.Destination.ID != d {
			continue
		}
		var b stubBody
		if err := json.Unmarshal(c.Body, &b); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s#%d", b.Event, b.Sequence))
	}
	return out
}

// TestEscalationWebhookOnlyToItsDestination is C-32.FR-13, C-32.AC-9 and C-15.FR-2 revised: escalation_webhook goes,
// Quiet, to the Destination of its step only, which is on none of the Alert Group's Routes and receives no other
// event of it, with the Alert Group's sequence; the events-mode Destination of the Route receives the other events but
// not escalation_webhook. Its delivery marks no Publication, as the step's Destination is not one of the Alert
// Group's.
func TestEscalationWebhookOnlyToItsDestination(t *testing.T) {
	e := newEventsEnv(t, nil)
	ops := e.withOps()
	calls := e.recordPublished()
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.enqueue(t, g, groups.System, event(2, groups.EventAlertsAdded, groups.VariantFiring), stepEvent(3, ops),
		event(4, groups.EventEscalationStepSkipped, groups.VariantAny))
	e.drain(t)
	if got := e.sender.sentTo(t, destOps); !slices.Equal(got, []string{"escalation_webhook#3"}) {
		t.Errorf("ops-bot received %v", got)
	}
	if got := e.sender.sentTo(t, destWH); !slices.Equal(got, []string{"created#1", "alerts_added#2",
		"escalation_step_skipped#4"}) {
		t.Errorf("the route's webhook received %v", got)
	}
	var step *fakeEvent
	for _, we := range e.db.webhookEvents {
		if we.event == string(groups.EventEscalationWebhook) {
			if step != nil {
				t.Fatal("two escalation_webhook events")
			}
			step = we
		}
	}
	if step == nil || step.dest != destOps || step.notify || step.seq != 3 || step.state != "delivered" {
		t.Fatalf("escalation_webhook %+v", step)
	}
	var b stubBody
	if err := json.Unmarshal(step.body, &b); err != nil || b.Notify || len(b.Mentions) != 0 || b.Sequence != 3 {
		t.Errorf("body %+v %v", b, err)
	}
	if len(*calls) != 1 {
		t.Errorf("publications marked %+v", *calls)
	}
	// The step's Destination receives no later event of the Alert Group.
	e.enqueue(t, g, webUser, event(5, groups.EventAcknowledged, groups.VariantAny))
	e.drain(t)
	if got := e.sender.sentTo(t, destOps); len(got) != 1 {
		t.Errorf("ops-bot received %v", got)
	}
	if got := e.sender.sentTo(t, destWH); len(got) != 4 || got[3] != "acknowledged#5" {
		t.Errorf("the route's webhook received %v", got)
	}
}

// TestEscalationWebhookUnpublished: an Alert Group that no Destination reaches, whose chains started at once
// (C-32.FR-5), still sends escalation_webhook to its step's Destination, and that delivery marks no first Publication.
func TestEscalationWebhookUnpublished(t *testing.T) {
	e := newEventsEnv(t, nil)
	ops := e.withOps()
	calls := e.recordPublished()
	e.db.routeDests[routeID] = nil
	g := e.group(groups.StatusFiring, "t")
	notified := e.db.notified
	e.enqueue(t, g, groups.System, stepEvent(2, ops))
	if len(e.db.webhookEvents) != 1 || e.db.webhookEvents[0].dest != destOps || e.db.notified == notified {
		t.Fatalf("events %+v, notified %d", e.db.webhookEvents, e.db.notified)
	}
	e.drain(t)
	if got := e.sender.sentTo(t, destOps); !slices.Equal(got, []string{"escalation_webhook#2"}) || len(*calls) != 0 {
		t.Errorf("sent %v, publications marked %+v", got, *calls)
	}
	// The step's Destination is not one the Alert Group reached: its later events do not go there
	// (ListGroupDestinations).
	e.enqueue(t, g, groups.System, event(3, groups.EventEscalationStepSkipped, groups.VariantAny))
	if len(e.db.webhookEvents) != 1 {
		t.Errorf("events %d", len(e.db.webhookEvents))
	}
	boom := errors.New("boom")
	e.db.fail["InsertWebhookEvent"] = boom
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
		Events: []groups.Recorded{stepEvent(4, ops)}}); !errors.Is(err, boom) {
		t.Errorf("a failing insert: %v", err)
	}
}

// TestEscalationWebhookAlsoTheGroups is C-32.FR-13: a Destination that is also one of the Alert Group's receives
// escalation_webhook once, among its other events in the order of their sequence, the fan-out leaving it out.
func TestEscalationWebhookAlsoTheGroups(t *testing.T) {
	e := newEventsEnv(t, nil)
	own := &groups.JoinedDestination{ID: destWH, PublicID: "DSAAAAAAAAAAEV", Name: "webhook", Type: "webhook"}
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.enqueue(t, g, groups.System, event(2, groups.EventAlertsAdded, groups.VariantFiring), stepEvent(3, own))
	e.enqueue(t, g, webUser, event(4, groups.EventAcknowledged, groups.VariantAny))
	e.drain(t)
	if got := e.sender.sentTo(t, destWH); !slices.Equal(got, []string{"created#1", "alerts_added#2",
		"escalation_webhook#3", "acknowledged#4"}) {
		t.Errorf("sent %v", got)
	}
	if len(e.db.webhookEvents) != 4 {
		t.Errorf("events %d", len(e.db.webhookEvents))
	}
}

// TestEscalationWebhookRetry is C-32.FR-13 and C-15.FR-2: escalation_webhook is delivered at least once like every
// event: a Transient answer retries it after the backoff with the same webhook-id, sequence and body, and the next
// event of the Alert Group at that Destination waits until it is delivered.
func TestEscalationWebhookRetry(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.w.Random = func() float64 { return 0 }
	ops := e.withOps()
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, stepEvent(2, ops))
	e.enqueue(t, g, groups.System, stepEvent(5, ops))
	e.sender.answers = []delivery.Outcome{{Kind: delivery.OutcomeTransient, Status: 500, Error: "answered 500"}}
	e.drain(t)
	if got := e.sender.sentTo(t, destOps); !slices.Equal(got, []string{"escalation_webhook#2"}) {
		t.Fatalf("sent %v", got)
	}
	first := e.db.webhookEvents[0]
	if first.state != "pending" || first.attempts != 1 || *first.errorClass != "transient" {
		t.Fatalf("after the failure %+v", first)
	}
	e.business.Advance(delivery.TransientBackoffMax)
	e.drain(t)
	if got := e.sender.sentTo(t, destOps); !slices.Equal(got, []string{"escalation_webhook#2", "escalation_webhook#2",
		"escalation_webhook#5"}) {
		t.Fatalf("sent %v", got)
	}
	c := e.sender.calls
	if c[0].WebhookID != c[1].WebhookID || string(c[0].Body) != string(c[1].Body) || c[1].WebhookID == c[2].WebhookID {
		t.Error("webhook ids")
	}
	if first.state != "delivered" || e.db.webhookEvents[1].state != "delivered" {
		t.Errorf("events %+v %+v", first, e.db.webhookEvents[1])
	}
}

// TestEscalationWebhookModeBoth is C-32.FR-13: an outgoing webhook in the mode both that is on the Route and named by
// the step receives escalation_webhook once, among its events in order, and the event causes no Root message work
// there: no Publication, edit or Thread reply beyond those of its other events.
func TestEscalationWebhookModeBoth(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.dests[destWH].mode = "both"
	e.w.Adapters[delivery.TypeWebhook] = e.rec
	own := &groups.JoinedDestination{ID: destWH, PublicID: "DSAAAAAAAAAAEV", Name: "webhook", Type: "webhook"}
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.drain(t)
	before := len(e.rec.Calls())
	if e.rec.Count(deliverytest.MethodPublish) != 1 {
		t.Fatalf("published %d", e.rec.Count(deliverytest.MethodPublish))
	}
	e.enqueue(t, g, groups.System, stepEvent(2, own))
	e.drain(t)
	if got := e.sender.sentTo(t, destWH); !slices.Equal(got, []string{"created#1", "escalation_webhook#2"}) {
		t.Errorf("sent %v", got)
	}
	if n := len(e.rec.Calls()); n != before {
		t.Errorf("escalation_webhook caused %d Root message calls: %v", n-before, e.rec.Calls()[before:])
	}
	if d := e.db.deliveries[0]; d.state != "delivered" || d.configOnly {
		t.Errorf("delivery %s, configuration only %v", d.state, d.configOnly)
	}
}

// TestEscalationWebhookBroken is C-32.FR-13 and C-11.FR-9: escalation_webhook to a Broken step Destination is queued
// and waits; it is the probe, and once the Destination recovers the events that waited are sent in order.
func TestEscalationWebhookBroken(t *testing.T) {
	e := newEventsEnv(t, nil)
	ops := e.withOps()
	e.breakDest(destOps, "answered 503")
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, stepEvent(2, ops))
	e.enqueue(t, g, groups.System, stepEvent(4, ops))
	if len(e.db.webhookEvents) != 2 {
		t.Fatalf("events %d", len(e.db.webhookEvents))
	}
	e.drain(t)
	if got := e.sender.sentTo(t, destOps); len(got) != 0 {
		t.Fatalf("sent while Broken: %v", got)
	}
	e.business.Advance(delivery.BrokenProbeInterval)
	e.real.Advance(time.Hour)
	e.drain(t)
	if got := e.sender.sentTo(t, destOps); !slices.Equal(got, []string{"escalation_webhook#2",
		"escalation_webhook#4"}) {
		t.Fatalf("sent %v", got)
	}
	if ds := e.db.dests[destOps]; ds.health != "healthy" {
		t.Errorf("dest %+v", ds)
	}
}

// TestEscalationWebhookDeletedDestination: a step's Destination deleted before its event is inserted, as a deletion
// that commits while the step reads it, gets no event (InsertWebhookEvent).
func TestEscalationWebhookDeletedDestination(t *testing.T) {
	e := newEventsEnv(t, nil)
	ops := e.withOps()
	e.db.dests[destOps].deleted = true
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, stepEvent(2, ops))
	if len(e.db.webhookEvents) != 0 {
		t.Errorf("events %+v", e.db.webhookEvents)
	}
}

// TestEscalationWebhookNotFromOtherEvents: only escalation_webhook takes the path of its step's Destination — a
// destination_joined, which also carries a Destination, queues no webhook event for a messenger Destination, and for
// an events-mode one exactly its usual event of the fan-out.
func TestEscalationWebhookNotFromOtherEvents(t *testing.T) {
	e := newEventsEnv(t, nil)
	mm := &groups.JoinedDestination{ID: destMM, PublicID: e.db.dests[destMM].publicID, Name: "ops", Type: "mattermost"}
	joined := groups.Recorded{Seq: 2, Event: groups.EventDestinationJoined, Variant: groups.VariantFiring,
		Loudness: groups.Loud, Mentions: []groups.Mention{groups.MentionNewAlertGroup}, Destination: mm}
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.enqueue(t, g, groups.System, joined)
	for _, we := range e.db.webhookEvents {
		if we.dest == destMM {
			t.Errorf("a webhook event for the messenger destination: %+v", we)
		}
	}
	own := &groups.JoinedDestination{ID: destWH, PublicID: "DSAAAAAAAAAAEV", Name: "webhook", Type: "webhook"}
	joined.Seq, joined.Destination = 3, own
	e.enqueue(t, g, groups.System, joined)
	var got []string
	for _, we := range e.db.webhookEvents {
		got = append(got, fmt.Sprintf("%d:%s#%d", we.dest, we.event, we.seq))
	}
	want := []string{"12:created#1", "12:destination_joined#2", "12:destination_joined#3"}
	if !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
}

// TestEscalationWebhookNotToTeamDestinations is C-32.FR-13 and C-32.AC-9 for the Teams: an events-mode Destination that
// reaches the Alert Group through its Team, and is not the step's, receives the Alert Group's events but not
// escalation_webhook, which goes to the step's Destination only.
func TestEscalationWebhookNotToTeamDestinations(t *testing.T) {
	e := newEventsEnv(t, nil)
	ops := e.withOps()
	const teamHook, team = 16, 7
	e.db.dests[teamHook] = &fakeDest{id: teamHook, publicID: "DSAAAAAAAAAA16", name: "team-hook",
		typ: delivery.TypeWebhook, health: "healthy", limit: 600, per: 60, mode: "events"}
	r := e.db.routes[routeID]
	r.toTeams = true
	e.db.routes[routeID] = r
	e.db.teamDests = map[int64][]routing.Entry{team: {{DestinationID: teamHook, Condition: routing.ConditionAny}}}
	e.db.teamRefs = map[int64]dbgen.ListEntryTeamsRow{team: {ID: team, PublicID: "TMAAAAAAAAAAA7", Name: "Payments",
		Slug: "payments"}}
	g := e.group(groups.StatusFiring, "t")
	e.render(t, g, groups.System, false, []int64{team}, created())
	e.render(t, g, groups.System, false, []int64{team}, stepEvent(2, ops),
		event(3, groups.EventEscalationStepSkipped, groups.VariantAny))
	e.drain(t)
	if got := e.sender.sentTo(t, teamHook); !slices.Equal(got, []string{"created#1", "escalation_step_skipped#3"}) {
		t.Errorf("the team's webhook received %v", got)
	}
	if got := e.sender.sentTo(t, destOps); !slices.Equal(got, []string{"escalation_webhook#2"}) {
		t.Errorf("ops-bot received %v", got)
	}
}

// TestWebhookEventsKeptBack is C-34.FR-12, AC-14 and C-17.FR-1 revised for L2: an outgoing webhook Destination in the
// events mode is not kept back by Maintenance windows — it receives created, maintenance_started, the Alerts that join
// and maintenance_ended of a kept-back Alert Group, rendered from the Alert Group that the body marks kept back — but a
// delivered event of a kept-back Alert Group is no Publication, so the Route whose only Destination it is starts no
// ack timeout and no chain while it is kept back; the first event delivered once no window keeps it back is.
func TestWebhookEventsKeptBack(t *testing.T) {
	e := newEventsEnv(t, nil)
	calls := e.recordPublished()
	g := e.group(groups.StatusFiring, "t")
	e.renderKeptBack(t, g, nil, created(), maintenanceStarted(2))
	e.drain(t)
	e.business.Advance(time.Minute)
	e.renderKeptBack(t, g, nil, alertsAdded(3, groups.StatusFiring, "fp3"))
	e.drain(t)
	if got := e.sender.sent(t); !slices.Equal(got, []string{"created@21", "maintenance_started@21",
		"alerts_added@21"}) {
		t.Fatalf("sent while kept back %v", got)
	}
	if len(*calls) != 0 || e.db.groups[groupID].published {
		t.Fatalf("a delivered event of a kept-back alert group marked it published: %+v", *calls)
	}
	for _, src := range e.bodies.sources {
		if !src.Group.KeptBack {
			t.Errorf("a body rendered from an alert group not kept back: %+v", src.Group)
		}
	}
	if len(e.db.deliveries) != 0 {
		t.Errorf("deliveries of an events-mode Destination %+v", e.db.deliveries)
	}

	e.business.Advance(time.Minute)
	e.releaseKeptBack(g)
	e.enqueue(t, g, groups.System, groups.Recorded{Seq: 4, Event: groups.EventMaintenanceEnded,
		Variant: groups.VariantFiring, Loudness: groups.Loud, Mentions: []groups.Mention{groups.MentionNewAlertGroup},
		Cause: groups.CauseWindowEnded})
	e.drain(t)
	if got := e.sender.sent(t); len(got) != 4 || got[3] != "maintenance_ended@21" {
		t.Errorf("the release %v", got)
	}
	// At its delivery, not at that of the created event of the Alert Group created kept back, which was none: its ack
	// timeout runs from the end of the window (C-34.FR-18, C-34.AC-5).
	if len(*calls) != 1 || (*calls)[0].group != groupID || !(*calls)[0].at.Equal(e.business.Now()) {
		t.Errorf("the first event after the release is the Publication, at %v: %+v", e.business.Now(), *calls)
	}
}

// TestWebhookEventsKeptBackBeforeCreatedDelivered is C-34.FR-12 and FR-18 with C-17.FR-1: an Alert Group created
// not kept back on a Route whose only Destination is an events-mode webhook, which a window keeps back before its
// created event is delivered, is not published by that delivery; after the release the first event delivered is its
// Publication at its own time, not at the delivery of the created event inside the window, whose body says the Alert
// Group was not kept back: its ack timeout runs from the end of the window (C-34.AC-5, AC-14).
func TestWebhookEventsKeptBackBeforeCreatedDelivered(t *testing.T) {
	e := newEventsEnv(t, nil)
	calls := e.recordPublished()
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.business.Advance(time.Second)
	e.renderKeptBack(t, g, nil, maintenanceStarted(2))
	e.drain(t)
	if got := e.sender.sent(t); !slices.Equal(got, []string{"created@21", "maintenance_started@21"}) {
		t.Fatalf("sent while kept back %v", got)
	}
	if len(*calls) != 0 {
		t.Fatalf("the created event delivered while kept back marked the alert group published: %+v", *calls)
	}
	e.business.Advance(time.Minute)
	e.releaseKeptBack(g)
	e.enqueue(t, g, groups.System, endedEvent(3, groups.StatusFiring, groups.CauseWindowEnded))
	e.drain(t)
	if len(*calls) != 1 || (*calls)[0].group != groupID || !(*calls)[0].at.Equal(e.business.Now()) {
		t.Errorf("the first event after the release is the Publication, at %v: %+v", e.business.Now(), *calls)
	}
}

// Following the main Alert Group's resolve can also overtake the Team worker. Even when this
// was the only Destination, the final edit must wake delivery and drop a queued Thread reply.
func TestWebhookFollowedResolveBeforeWorker(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.dests[destWH].mode = "both"
	e.w.Adapters[delivery.TypeWebhook] = e.rec
	e.db.routeDests[routeID] = nil
	e.setToTeams(true)
	teams := []int64{teamPayments}
	e.db.groups[groupID].teams = teams
	e.db.teamDests = map[int64][]routing.Entry{teamPayments: {{DestinationID: destWH}}}
	e.render(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, false, teams, created())
	e.drain(t)
	d := e.only(t)
	e.db.replies = []*fakeReply{{delivery: d.id, group: groupID, dest: destWH, state: "pending"}}
	delete(e.db.teamDests, teamPayments)
	e.db.webhookReach = map[[2]int64]bool{{groupID, destWH}: false}
	wakes := e.db.notified
	e.render(t, e.leveled(groups.StatusResolved, "warning", true), groups.System, false, teams,
		attachEvent(2, groups.EventStatusFollowed))
	if !d.desiredRetire || e.db.notified != wakes+1 || e.db.replies[0].state != "dropped" {
		t.Fatalf("retire %t, wakes %d, reply %s", d.desiredRetire, e.db.notified-wakes, e.db.replies[0].state)
	}
	e.drain(t)
	if got := e.sender.sentTo(t, destWH); !slices.Equal(got, []string{"created#1"}) || d.state != "retired" {
		t.Errorf("events %v, delivery %s", got, d.state)
	}
}

// A fall and the Command that follows it cannot add an events-mode Destination (C-26.FR-4).
func TestWebhookEventsFallAddsNothing(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	e.db.conditions = map[int64]map[int64]string{routeID: {destWH: "below_critical"}}
	e.enqueue(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, created())
	e.drain(t)
	e.enqueue(t, e.leveled(groups.StatusFiring, "warning", true), groups.System,
		event(2, groups.EventAlertResolved, groups.VariantAny))
	e.enqueue(t, e.leveled(groups.StatusAcknowledged, "warning", true), webUser,
		event(3, groups.EventAcknowledged, groups.VariantAny))
	if len(e.db.webhookEvents) != 0 {
		t.Errorf("a fall added the webhook below critical: %d events", len(e.db.webhookEvents))
	}
}

// The absence of delivery rows is a first Publication only if the Alert Group has never been published.
func TestWebhookEventsEmptyAfterDeletion(t *testing.T) {
	for _, published := range []bool{true, false} {
		e := newEventsEnv(t, nil)
		e.db.routeDests[routeID] = []int64{destMM, destWH}
		e.db.conditions = map[int64]map[int64]string{routeID: {destWH: "below_critical"}}
		e.enqueue(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, created())
		if published {
			e.drain(t)
		}
		e.db.dests[destMM].deleted = true
		e.db.routeDests[routeID] = []int64{destWH}
		e.enqueue(t, e.leveled(groups.StatusFiring, "warning", published), groups.System,
			event(2, groups.EventAlertResolved, groups.VariantAny))
		e.drain(t)
		got := e.sender.sentTo(t, destWH)
		if published && len(got) != 0 || !published && !slices.Equal(got, []string{"alert_resolved#2"}) {
			t.Errorf("already published %t: %v", published, got)
		}
	}
}

// Retention before migration 0073 left no pair. A published Alert Group keeps sending to an
// unconditional entry even with no other delivery. Its fall still adds no conditional entry.
func TestWebhookEventsBeforeReachMigration(t *testing.T) {
	for _, dests := range [][]int64{{destWH, destOps}, {destMM, destWH, destOps}} {
		e := newEventsEnv(t, nil)
		e.withOps()
		e.db.routeDests[routeID] = dests
		e.db.conditions = map[int64]map[int64]string{routeID: {destOps: "below_critical"}}
		e.enqueue(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, created())
		e.drain(t)
		e.db.webhookEvents = nil // the old retention removed the event without keeping its ids
		g := e.leveled(groups.StatusFiring, "warning", true)
		e.enqueue(t, g, groups.System, event(2, groups.EventAlertResolved, groups.VariantAny))
		e.renderAttach(t, g, true, false, false, attachEvent(3, groups.EventAttached))
		e.drain(t)
		if got := e.sender.sentTo(t, destWH); !slices.Equal(got, []string{"created#1", "alert_resolved#2", "attached#3"}) {
			t.Errorf("Destinations %v: unconditional webhook got %v", dests, got)
		}
		if got := e.sender.sentTo(t, destOps); len(got) != 0 {
			t.Errorf("Destinations %v: below critical got %v", dests, got)
		}
	}
}

// A removed webhook in the mode both still has a delivery, withheld before its first Publication.
// Neither a new rendering after a fall nor Attach may revive it or use it as proof of event reach.
func TestWebhookEventsInactiveWithheld(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.dests[destWH].mode = "both"
	e.w.Adapters[delivery.TypeWebhook] = e.rec
	e.db.conditions = map[int64]map[int64]string{routeID: {}}
	e.db.groups[groupID].severity = "critical"
	e.enqueue(t, e.leveled(groups.StatusFiring, "critical", false), groups.System, created())
	e.route(t, e.setCondition(destWH, ""))
	d := e.only(t)
	if d.state != "withheld" {
		t.Fatalf("on removal: %s", d.state)
	}
	e.route(t, e.setCondition(destWH, "below_critical"))
	e.db.groups[groupID].severity = "warning"
	g := e.leveled(groups.StatusFiring, "warning", false)
	e.enqueue(t, g, groups.System, event(2, groups.EventAlertResolved, groups.VariantAny))
	g.Title = "Attached to #1287"
	e.renderAttach(t, g, true, false, false, attachEvent(3, groups.EventAttached))
	e.drain(t)
	active, recorded := e.db.webhookReach[[2]int64{groupID, destWH}]
	if !recorded || active || d.state != "withheld" || d.version != 1 || len(e.rec.Calls()) != 0 {
		t.Errorf("recorded %t, active %t, state %s, version %d, calls %d", recorded, active, d.state,
			d.version, len(e.rec.Calls()))
	}
	if got := e.sender.sentTo(t, destWH); !slices.Equal(got, []string{"created#1"}) {
		t.Errorf("after the unmatched return: %v", got)
	}
}

// In mode both, maintenance_ended is still due after the release withholds the Root message
// of an Alert Group resolved while kept back, even above the condition it originally met.
func TestWebhookEventsBothResolvedWhileKeptBack(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.dests[destWH].mode = "both"
	e.db.conditions = map[int64]map[int64]string{routeID: {destWH: "below_critical"}}
	e.w.Adapters[delivery.TypeWebhook] = e.rec
	e.renderKeptBack(t, e.leveled(groups.StatusFiring, "warning", false), nil, created(), maintenanceStarted(2))
	e.renderKeptBack(t, e.leveled(groups.StatusFiring, "critical", false), nil,
		event(3, groups.EventUrgencyRaised, groups.VariantRemovesNone))
	g := e.leveled(groups.StatusResolved, "critical", false)
	e.renderKeptBack(t, g, nil, event(4, groups.EventResolved, groups.VariantAny))
	e.releaseKeptBack(g)
	e.enqueue(t, g, groups.System, endedEvent(5, groups.StatusResolved, groups.CauseWindowEnded))
	e.drain(t)
	if got := e.sender.sentTo(t, destWH); !slices.Equal(got, []string{
		"created#1", "maintenance_started#2", "urgency_raised#3", "resolved#4", "maintenance_ended#5",
	}) {
		t.Errorf("events: %v", got)
	}
	d := e.only(t)
	if d.state != "withheld" || d.withheldReason == nil || *d.withheldReason != delivery.WithheldResolved ||
		len(e.rec.Calls()) != 0 {
		t.Errorf("delivery %+v, calls %+v", d, e.rec.Calls())
	}
}

// Once the only events of a Route have expired, a fall still sends to its critical Destination alone.
// An escalation_webhook to its other Destination gave that one no reach (C-15.FR-2, C-32.FR-13).
func TestWebhookEventsOnlyAfterRetention(t *testing.T) {
	e := newEventsEnv(t, nil)
	ops := e.withOps()
	e.db.routeDests[routeID] = []int64{destWH, destOps}
	e.db.conditions = map[int64]map[int64]string{routeID: {destWH: "critical", destOps: "below_critical"}}
	e.db.details = 1
	g := e.leveled(groups.StatusFiring, "critical", false)
	e.enqueue(t, g, groups.System, created())
	e.enqueue(t, g, groups.System, stepEvent(2, ops))
	e.drain(t)
	e.business.Advance(25 * time.Hour)
	if n, err := e.svc.PruneWebhookEvents(t.Context(), e.business.Now()); err != nil || n != 2 ||
		len(e.db.webhookEvents) != 0 || len(e.db.deliveries) != 0 {
		t.Fatalf("pruned %d, deliveries %d, %v", n, len(e.db.deliveries), err)
	}
	e.enqueue(t, e.leveled(groups.StatusFiring, "warning", true), groups.System,
		event(3, groups.EventAlertResolved, groups.VariantAny))
	e.drain(t)
	if got := e.sender.sentTo(t, destWH); !slices.Equal(got, []string{"created#1", "alert_resolved#3"}) {
		t.Errorf("critical: %v", got)
	}
	if got := e.sender.sentTo(t, destOps); !slices.Equal(got, []string{"escalation_webhook#2"}) {
		t.Errorf("below critical: %v", got)
	}
}

// In the mode both, a rise during a Maintenance window sends events without a Root message (C-34.FR-12).
// If the level falls again before release, only the events continue, even across retention.
func TestWebhookEventsBothAfterRetention(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.dests[destWH].mode = "both"
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	e.db.conditions = map[int64]map[int64]string{routeID: {destWH: "critical"}}
	e.db.details = 1
	e.business.Set(business0.Add(-25 * time.Hour))
	e.enqueue(t, e.leveled(groups.StatusFiring, "warning", false), groups.System, created())
	e.drain(t)
	g := e.leveled(groups.StatusFiring, "critical", true)
	e.renderKeptBack(t, g, nil, maintenanceStarted(2))
	e.renderKeptBack(t, g, nil, event(3, groups.EventUrgencyRaised, groups.VariantRemovesNone))
	e.drain(t)
	e.business.Advance(25 * time.Hour)
	if n, err := e.svc.PruneWebhookEvents(t.Context(), e.business.Now()); err != nil || n != 1 ||
		len(e.db.webhookEvents) != 0 || e.deliveryOf(groupID, destWH) != nil {
		t.Fatalf("pruned %d, delivery %+v, %v", n, e.deliveryOf(groupID, destWH), err)
	}
	g = e.leveled(groups.StatusFiring, "warning", true)
	e.renderKeptBack(t, g, nil, event(4, groups.EventAlertResolved, groups.VariantAny))
	e.releaseKeptBack(g)
	e.enqueue(t, g, groups.System, endedEvent(5, groups.StatusFiring, groups.CauseWindowEnded))
	if d := e.deliveryOf(groupID, destWH); d != nil {
		t.Fatalf("event history created a Root message: %+v", d)
	}
	e.drain(t)
	if got := e.sender.sentTo(t, destWH); !slices.Equal(got,
		[]string{"urgency_raised#3", "alert_resolved#4", "maintenance_ended#5"}) {
		t.Errorf("mode both: %v", got)
	}
}

// A messenger still has a delivery after retention has removed the last delivered
// webhook event. The events-mode Destination still receives every new lifecycle event.
func TestWebhookEventsAttachAfterRetention(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	e.db.details = 1
	g := e.group(groups.StatusFiring, "t")
	e.enqueue(t, g, groups.System, created())
	e.drain(t)
	e.business.Advance(25 * time.Hour)
	if n, err := e.svc.PruneWebhookEvents(t.Context(), e.business.Now()); err != nil || n != 1 ||
		len(e.db.webhookEvents) != 0 || len(e.db.deliveries) != 1 {
		t.Fatalf("pruned %d, deliveries %d, %v", n, len(e.db.deliveries), err)
	}
	main := int64(1287)
	g.AttachedToID = &main
	e.renderAttach(t, g, true, false, false, attachEvent(2, groups.EventAttached))
	e.drain(t)
	g.AttachedToID = nil
	e.renderAttach(t, g, true, false, false, attachEvent(3, groups.EventDetached))
	e.drain(t)
	if got := e.sender.sent(t); !slices.Equal(got, []string{"created@21", "attached@21", "detached@21"}) {
		t.Errorf("events after retention: %v", got)
	}
}

func TestWebhookEventsRetryBeforeAttachSupport(t *testing.T) {
	e := newEventsEnv(t, nil)
	e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, created())
	row := e.db.webhookEvents[0]
	const previous = `{"version":1,"event":"created","alert_group":{"number":7,"id":"AGAAAAAAAAAA21"}}`
	row.body = []byte(previous)
	e.sender.answers = []delivery.Outcome{{Kind: delivery.OutcomeRetryAfter, RetryAfter: time.Minute}}
	e.drain(t)
	e.business.Advance(time.Minute)
	e.drain(t)
	calls := e.sender.calls
	if len(calls) != 2 || calls[0].WebhookID != row.webhookID || calls[1].WebhookID != row.webhookID ||
		string(calls[0].Body) != previous || string(calls[1].Body) != previous {
		t.Error("retry changed an earlier event's body or webhook-id")
	}
}

// The direct message itself Pages the person. Neither lifecycle event asks for a Thread reply or a Mention.
func TestWebhookEventsDirectMessage(t *testing.T) {
	for _, kind := range []groups.Event{groups.EventPaged, groups.EventPageNotDelivered} {
		m := &fakeMentioner{}
		e := newEventsEnv(t, m)
		ev := groups.Recorded{Seq: 3, Event: kind, Loudness: groups.Quiet,
			Page: &groups.Page{ID: 1, Users: []groups.PagedUser{{ID: 4, Login: "ivan"}},
				DirectConnection: &groups.PageConnection{ID: 7, Type: "telegram"}}}
		if kind == groups.EventPaged {
			ev.Variant = groups.VariantDirectMessage
		} else {
			ev.Page.Reason = groups.PageNoAccountLink
		}
		e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, ev)
		e.drain(t)
		if len(e.sender.calls) != 1 || len(m.reqs) != 0 || len(e.db.webhookEvents) != 1 || e.db.webhookEvents[0].notify {
			t.Fatalf("%s: calls %d, mentions %d, events %+v", kind, len(e.sender.calls), len(m.reqs), e.db.webhookEvents)
		}
	}
}

// The sender can retry a Page queued by an earlier binary. A retry must preserve
// the webhook-id and the original bytes, including the omission of direct_connection.
func TestWebhookEventsRetryBeforeDirectMessages(t *testing.T) {
	for _, kind := range []groups.Event{groups.EventPaged, groups.EventPageNotDelivered} {
		t.Run(string(kind), func(t *testing.T) {
			e := newEventsEnv(t, nil)
			ev := groups.Recorded{Seq: 3, Event: kind, Loudness: groups.Quiet, Page: &groups.Page{ID: 1,
				Users: []groups.PagedUser{{ID: 4, Login: "petr"}}, Gateway: &groups.PageGateway{ID: 7}}}
			reason := "null"
			if kind == groups.EventPaged {
				ev.Variant = groups.VariantCall
			} else {
				ev.Page.Reason = groups.PageCallRefused
				reason = `"call_refused"`
			}
			e.enqueue(t, e.group(groups.StatusFiring, "t"), groups.System, ev)
			row := e.db.webhookEvents[0]
			id := row.webhookID
			previous := fmt.Sprintf(`{"version":1,"event":%q,"notify":false,"mentions":[],"sequence":3,
				"occurred_at":"2026-10-04T14:05:00Z","actor":{"kind":"system","transport":"system"},
				"alert_group":{"number":7,"id":"AGAAAAAAAAAA21","title":"t","status":"firing",
				"route":{"id":"RTAAAAAAAAAAA1","name":"r"},"urgent":false,"severity_level":"warning",
				"started_at":"2026-10-04T14:05:00Z","url":"https://m/ag","teams":[],"assignees":[],
				"kept_back":false,"attached_to":null},"alerts":[],"page":{"users":[{"id":"SRAAAAAAAAAAP4",
				"name":"Petr","login":"petr"}],"gateway":{"id":"CNAAAAAAAAAAG7","name":"Example Gateway"},
				"reason":%s,"chain":null,"step":null,"importance":null}}`, kind, reason)
			row.body = []byte(previous)
			e.sender.answers = []delivery.Outcome{{Kind: delivery.OutcomeRetryAfter, RetryAfter: time.Minute}}
			e.drain(t)
			if len(e.sender.calls) != 1 || row.state != "pending" {
				t.Fatalf("first attempt: %d calls, state %s", len(e.sender.calls), row.state)
			}
			e.business.Advance(time.Minute)
			e.drain(t)
			if len(e.sender.calls) != 2 || row.state != "delivered" {
				t.Fatalf("retry: %d calls, state %s", len(e.sender.calls), row.state)
			}
			for i, c := range e.sender.calls {
				if id == "" || c.WebhookID != id || string(c.Body) != previous {
					t.Errorf("attempt %d changed the stored body or webhook-id", i+1)
				}
			}
		})
	}
}
