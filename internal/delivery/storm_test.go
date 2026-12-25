// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

// The queries of Storms over the fake database.

func (f *fakeDB) GetStormStyle(_ context.Context, org int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if org != orgID {
		return nil, errors.New("wrong organization")
	}
	return f.stormStyle, f.call("GetStormStyle")
}

func (f *fakeDB) activeStorm(route int64) *fakeStorm {
	for _, st := range f.storms {
		if st.route == route && st.ended == nil {
			return st
		}
	}
	return nil
}

func (f *fakeDB) CountRecentGroups(_ context.Context, arg dbgen.CountRecentGroupsParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("CountRecentGroups"); err != nil {
		return 0, err
	}
	var n int64
	for _, g := range f.groups {
		if g.route == arg.RouteID && g.created.After(arg.Since) && !g.keptBack && !g.createdKeptBack {
			n++
		}
	}
	return n, nil
}

func (f *fakeDB) JoinStorm(_ context.Context, arg dbgen.JoinStormParams) (dbgen.JoinStormRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("JoinStorm"); err != nil {
		return dbgen.JoinStormRow{}, err
	}
	st := f.activeStorm(arg.RouteID)
	if st == nil {
		return dbgen.JoinStormRow{}, pgx.ErrNoRows
	}
	st.alertGroupCount++
	if arg.Urgent {
		st.urgentCount++
	}
	if !slices.Contains(st.members, arg.AlertGroupID) {
		st.members = append(st.members, arg.AlertGroupID)
	}
	return dbgen.JoinStormRow{ID: st.id, StartedAt: st.started, AlertGroupCount: st.alertGroupCount,
		UrgentCount: st.urgentCount}, nil
}

func (f *fakeDB) StartStorm(_ context.Context, arg dbgen.StartStormParams) (dbgen.StartStormRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("StartStorm"); err != nil {
		return dbgen.StartStormRow{}, err
	}
	if f.activeStorm(arg.RouteID) != nil {
		return dbgen.StartStormRow{}, pgx.ErrNoRows
	}
	st := &fakeStorm{id: f.id(), route: arg.RouteID, started: arg.Now, alertGroupCount: 1,
		members: []int64{arg.AlertGroupID}}
	if arg.Urgent {
		st.urgentCount = 1
	}
	f.storms[st.id] = st
	return dbgen.StartStormRow{ID: st.id, StartedAt: st.started, AlertGroupCount: 1, UrgentCount: st.urgentCount},
		nil
}

func (f *fakeDB) SetStormTimer(_ context.Context, arg dbgen.SetStormTimerParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SetStormTimer"); err != nil {
		return err
	}
	f.timers[arg.StormID] = arg.Deadline
	return nil
}

func (f *fakeDB) EnsureStormSummary(_ context.Context, arg dbgen.EnsureStormSummaryParams) (
	dbgen.EnsureStormSummaryRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("EnsureStormSummary"); err != nil {
		return dbgen.EnsureStormSummaryRow{}, err
	}
	for _, d := range f.deliveries {
		if d.storm == arg.StormID.Int64 && d.dest == arg.DestinationID {
			if d.state == "retired" || d.state == "withheld" {
				d.loud = pgtype.Bool{Bool: d.publishedAt == nil, Valid: true}
				d.state, d.messageID, d.messageURL, d.publishedAt, d.started = "pending", nil, nil, nil, nil
				d.actualVersion, d.actualHash, d.hash, d.actualStatus = 0, nil, nil, nil
				d.desiredRetire, d.next, d.threadState, d.anchorID, d.chainLastID = false, arg.Now, "none", nil, nil
				d.responseValues, d.threadOpened, d.lateNote, d.republished = map[string]string{}, false, false, false
				d.attempts, d.firstFailed, d.errorClass, d.lastError = 0, nil, nil, nil
			}
			return dbgen.EnsureStormSummaryRow{ID: d.id, DesiredHash: d.hash}, nil
		}
	}
	d := &fakeDelivery{id: f.id(), dest: arg.DestinationID, storm: arg.StormID.Int64, state: "pending",
		loud: pgtype.Bool{Bool: true, Valid: true}, next: arg.Now, threadState: "none", updated: arg.Now}
	f.deliveries = append(f.deliveries, d)
	return dbgen.EnsureStormSummaryRow{ID: d.id}, nil
}

func (f *fakeDB) ListStormSummaries(_ context.Context, arg dbgen.ListStormSummariesParams) (
	[]dbgen.ListStormSummariesRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListStormSummaries"); err != nil {
		return nil, err
	}
	var out []dbgen.ListStormSummariesRow
	for _, d := range f.deliveries {
		if d.storm == arg.StormID {
			out = append(out, dbgen.ListStormSummariesRow{ID: d.id, DesiredHash: d.hash, DestinationID: d.dest,
				DestinationType: f.dests[d.dest].typ, State: d.state})
		}
	}
	return out, nil
}

func (f *fakeDB) ReleaseHeld(_ context.Context, arg dbgen.ReleaseHeldParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ReleaseHeld"); err != nil {
		return err
	}
	if d := f.delivery(arg.ID); d.heldBy != 0 {
		d.heldBy, d.updated = 0, arg.Now
		if !d.heldMaintenance {
			d.next = arg.Now
		}
		d.loud = pgtype.Bool{Bool: d.loud.Bool && arg.Loud, Valid: d.loud.Valid}
		d.byConfiguration = !arg.Loud
	}
	return nil
}

func (f *fakeDB) LockStorm(_ context.Context, arg dbgen.LockStormParams) (dbgen.LockStormRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockStorm"); err != nil {
		return dbgen.LockStormRow{}, err
	}
	st := f.storms[arg.ID]
	if st == nil || st.ended != nil {
		return dbgen.LockStormRow{}, pgx.ErrNoRows
	}
	r := f.routes[st.route]
	return dbgen.LockStormRow{ID: st.id, RouteID: st.route, StartedAt: st.started, CalmSince: tz(st.calmSince),
		AlertGroupCount: st.alertGroupCount, UrgentCount: st.urgentCount, RoutePublicID: r.publicID,
		StormThreshold: r.threshold}, nil
}

func (f *fakeDB) GetStormLoudEvents(_ context.Context, arg dbgen.GetStormLoudEventsParams) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetStormLoudEvents"); err != nil {
		return nil, err
	}
	st := f.storms[arg.ID]
	if st == nil {
		return nil, pgx.ErrNoRows
	}
	return f.routes[st.route].loudEvents(), nil
}

func (f *fakeDB) GetStormRankTime(_ context.Context, arg dbgen.GetStormRankTimeParams) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("GetStormRankTime"); err != nil {
		return time.Time{}, err
	}
	var recent []*fakeGroup
	for _, g := range f.groups {
		if g.route == arg.RouteID && g.created.After(arg.Floor) && !g.keptBack && !g.createdKeptBack {
			recent = append(recent, g)
		}
	}
	slices.SortFunc(recent, func(a, b *fakeGroup) int {
		return cmp.Or(b.created.Compare(a.created), cmp.Compare(b.id, a.id))
	})
	if int64(len(recent)) < arg.Rank {
		return time.Time{}, pgx.ErrNoRows
	}
	return recent[arg.Rank-1].created, nil
}

func (f *fakeDB) SetStormCalmSince(_ context.Context, arg dbgen.SetStormCalmSinceParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("SetStormCalmSince"); err != nil {
		return err
	}
	f.storms[arg.ID].calmSince = nil
	if arg.CalmSince.Valid {
		f.storms[arg.ID].calmSince = at(arg.CalmSince.Time)
	}
	return nil
}

// held are the pending deliveries a Storm holds, with whether their Alert Group is resolved.
func (f *fakeDB) held(storm int64, each func(d *fakeDelivery, resolved bool)) {
	for _, d := range f.deliveries {
		if d.heldBy == storm {
			each(d, f.groups[d.group].status == "resolved")
		}
	}
}

func (f *fakeDB) CountHeldOpen(_ context.Context, arg dbgen.CountHeldOpenParams) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("CountHeldOpen"); err != nil {
		return 0, err
	}
	open := map[int64]bool{}
	f.held(arg.StormID, func(d *fakeDelivery, resolved bool) {
		if d.state == "pending" && !resolved {
			open[d.group] = true
		}
	})
	return int64(len(open)), nil
}

func (f *fakeDB) ReleaseHeldOpen(_ context.Context, arg dbgen.ReleaseHeldOpenParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ReleaseHeldOpen"); err != nil {
		return err
	}
	f.held(arg.StormID, func(d *fakeDelivery, resolved bool) {
		if !resolved {
			d.heldBy, d.loud, d.updated = 0, pgtype.Bool{Bool: arg.Loud, Valid: true}, arg.Now
			if !d.heldMaintenance {
				d.next = arg.Now
			}
			d.byConfiguration = false
		}
	})
	return nil
}

func (f *fakeDB) WithholdHeldResolved(_ context.Context, arg dbgen.WithholdHeldResolvedParams) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("WithholdHeldResolved"); err != nil {
		return nil, err
	}
	var out []string
	f.held(arg.StormID, func(d *fakeDelivery, resolved bool) {
		if resolved && d.state == "pending" {
			d.heldBy, d.state, d.updated = 0, "withheld", arg.Now
			out = append(out, f.groups[d.group].publicID)
		}
	})
	return out, nil
}

func (f *fakeDB) EndStorm(_ context.Context, arg dbgen.EndStormParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("EndStorm"); err != nil {
		return err
	}
	st := f.storms[arg.ID]
	st.ended = at(arg.Now)
	if st.calmSince == nil && arg.CalmSince.Valid {
		st.calmSince = at(arg.CalmSince.Time)
	}
	return nil
}

func (f *fakeDB) QuietStormSummaries(_ context.Context, arg dbgen.QuietStormSummariesParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("QuietStormSummaries"); err != nil {
		return err
	}
	for _, d := range f.deliveries {
		if d.storm == arg.StormID && d.publishedAt == nil {
			d.loud, d.updated = pgtype.Bool{Bool: false, Valid: true}, arg.Now
		}
	}
	return nil
}

func (f *fakeDB) LockActiveStorm(_ context.Context, arg dbgen.LockActiveStormParams) (dbgen.LockActiveStormRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("LockActiveStorm"); err != nil {
		return dbgen.LockActiveStormRow{}, err
	}
	st := f.activeStorm(arg.RouteID)
	if st == nil {
		return dbgen.LockActiveStormRow{}, pgx.ErrNoRows
	}
	return dbgen.LockActiveStormRow{ID: st.id, StartedAt: st.started, AlertGroupCount: st.alertGroupCount,
		UrgentCount: st.urgentCount}, nil
}

func (f *fakeDB) RetireStormSummary(_ context.Context, arg dbgen.RetireStormSummaryParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("RetireStormSummary"); err != nil {
		return err
	}
	st := f.activeStorm(arg.RouteID)
	if slices.ContainsFunc(f.deliveries, func(x *fakeDelivery) bool {
		return x.dest == arg.DestinationID && x.storm == 0 && f.open(x.group) &&
			f.groups[x.group].route == arg.RouteID && !x.desiredRetire && !terminal(x)
	}) {
		return nil
	}
	for _, d := range f.deliveries {
		if st != nil && d.storm == st.id && d.dest == arg.DestinationID && !terminal(d) {
			d.state = "retired"
			if d.publishedAt == nil {
				d.state = "withheld"
			}
			d.updated = arg.Now
		}
	}
	return nil
}

func (f *fakeDB) ListStormActivity(context.Context, int64) ([]dbgen.ListStormActivityRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.call("ListStormActivity"); err != nil {
		return nil, err
	}
	var out []dbgen.ListStormActivityRow
	for id, r := range f.routes {
		out = append(out, dbgen.ListStormActivityRow{PublicID: r.publicID, Active: f.activeStorm(id) != nil})
	}
	return out, nil
}

// view is the Alert Group id of the fake in a status, as the dispatcher hands it over; a resolution is dated now.
func (e *env) view(id int64, status groups.Status) *groups.Group {
	g := e.db.groups[id]
	g.status = string(status)
	if status == groups.StatusResolved {
		g.resolvedAt = at(e.business.Now())
	}
	return &groups.Group{ID: id, PublicID: g.publicID, Number: g.number, RouteID: g.route, Title: g.title,
		Status: status, Urgent: g.urgent}
}

// addGroup creates the firing Alert Group id of the Route now, Urgent or not, and renders its creation.
func (e *env) addGroup(t *testing.T, id int64, urgent bool) {
	t.Helper()
	e.db.groups[id] = &fakeGroup{id: id, publicID: fmt.Sprintf("AGAAAAAAAA%04d", id), number: id, title: "g",
		status: "firing", urgent: urgent, route: routeID, created: e.business.Now()}
	e.enqueue(t, e.view(id, groups.StatusFiring), groups.System, created())
}

// stormEnv is an env without the Alert Group of the fixtures, whose limiter never runs dry.
func stormEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	delete(e.db.groups, groupID)
	e.db.dests[destMM].limit = 6000
	return e
}

// onlyStorm is the one Storm of the fake.
func (e *env) onlyStorm(t *testing.T) *fakeStorm {
	t.Helper()
	if len(e.db.storms) != 1 {
		t.Fatalf("%d storms", len(e.db.storms))
	}
	for _, st := range e.db.storms {
		return st
	}
	return nil
}

type nativeStormRenderer struct{ stubRenderer }

func (nativeStormRenderer) Storm(id, route, lang string, count, urgent int64) delivery.Message {
	return new(messages.Renderer).Storm(id, route, lang, count, urgent)
}

func TestStormProfileStyle(t *testing.T) {
	e := stormEnv(t)
	e.svc = delivery.New(delivery.Config{OrgID: orgID, Store: e.store, Business: e.business, Log: e.w.Log, Renderer: nativeStormRenderer{}})
	route := e.db.routes[routeID]
	route.threshold = 1
	e.db.routes[routeID] = route
	e.addGroup(t, 4001, false)
	e.round(t)
	e.rec.Reset()
	e.db.stormStyle = []byte(`{"emoji":"⛈","color":"#6a1b9a"}`)
	e.addGroup(t, 4002, false)
	e.round(t)
	before := e.rec.Calls()
	if len(before) != 1 || before[0].Message.StatusStyles != nil || !strings.HasPrefix(textOf(before[0]), "⛈") {
		t.Fatalf("default Storm changed: %+v", before)
	}
	e.db.stormStyle = []byte(`{"emoji":"⚡","color":"#123456"}`)
	e.addGroup(t, 4003, false)
	e.round(t)
	calls := e.rec.Calls()
	want := messageprofiles.StatusStyle{Emoji: "⚡", Color: "#123456"}
	if len(calls) != 2 || calls[1].Method != deliverytest.MethodUpdate || calls[1].Loudness != groups.Quiet ||
		calls[1].Message.StatusStyle() != want || !strings.HasPrefix(textOf(calls[1]), "⚡ ") || strings.Contains(textOf(calls[1]), "⛈") {
		t.Fatalf("styled Storm: %+v", calls)
	}
	e.db.stormStyle = []byte("{")
	e.business.Advance(time.Hour)
	if _, err := e.svc.CheckStormCalm(t.Context(), nil, e.onlyStorm(t).id); err == nil || !strings.Contains(err.Error(), "Storm status style") {
		t.Fatalf("damaged style %v", err)
	}
}

// calmCheck fires the calm check of the Storm at its deadline, as the timer worker does, and runs what it returns.
func (e *env) calmCheck(t *testing.T, st *fakeStorm) {
	t.Helper()
	e.business.Set(e.db.timers[st.id])
	after, err := e.svc.CheckStormCalm(t.Context(), nil, st.id)
	if err != nil {
		t.Fatal(err)
	}
	if after != nil {
		after(t.Context())
	}
}

// TestStorm is C-11.FR-6, FR-17 and AC-3 through the recorder: with 30 new Alert Groups within a minute on a Route
// with route.storm_threshold 20, the first 20 get Root messages; the 21st starts a Storm, so the Destination gets one
// Storm summary, Loud with storm_started (C-28.FR-7) and the targets of the entries for it, resolved with the Storm,
// kept current with Quiet edits that mention nobody, and of the last 10 only the 3 Urgent ones
// are published; after delivery.storm_calm_period at or below the threshold the summary gets its final state in one
// Quiet edit, the 5 of the last 10 still open are published as Quiet new messages, and the 2 resolved are never
// published; muster_storm_active shows the Storm while it lasts.
func TestStorm(t *testing.T) {
	e := stormEnv(t)
	m := &fakeMentioner{}
	e.w.Mentions = m
	urgent := map[int64]bool{23: true, 26: true, 29: true}
	for i := int64(1); i <= 30; i++ {
		e.business.Set(business0.Add(time.Duration(i) * time.Second))
		e.addGroup(t, 1000+i, urgent[i])
		e.round(t)
		if i == 20 && len(e.db.storms) != 0 {
			t.Fatal("a storm at the threshold")
		}
	}
	st := e.onlyStorm(t)
	start := business0.Add(21 * time.Second)
	if !st.started.Equal(start) || st.alertGroupCount != 10 || st.urgentCount != 3 || st.ended != nil {
		t.Fatalf("storm %+v", st)
	}
	if !e.db.timers[st.id].Equal(start.Add(delivery.StormCalmPeriod)) || e.db.timersNotified != 1 ||
		!slices.Contains(e.db.hints, db.Hint{OrgID: orgID, Type: "route", ID: "RTAAAAAAAAAAA1"}) ||
		!strings.Contains(e.log.String(), `"event":"storm_started","route":"RTAAAAAAAAAAA1","alert_groups":1,"urgent":0`) {
		t.Errorf("start: timer %v, %d wakes, hints %+v, log %s", e.db.timers, e.db.timersNotified, e.db.hints, e.log)
	}
	var loud, summaries, edits int
	for _, c := range e.rec.Calls() {
		switch {
		case c.Method == deliverytest.MethodPublish && strings.HasPrefix(textOf(c), "Storm on Route payments"):
			summaries++
			if c.Loudness != groups.Loud || !slices.Equal(c.Mentions, []groups.Mention{delivery.MentionStormStarted}) ||
				len(c.Targets) != 1 || c.Targets[0].Everyone != mentions.EventStormStarted ||
				!strings.Contains(textOf(c), "1 new Alert Groups, 0 Urgent") ||
				c.Links != (outbound.Links{Destination: c.Destination.ID}) {
				t.Errorf("summary %+v", c)
			}
		case c.Method == deliverytest.MethodPublish:
			loud++
			if c.Loudness != groups.Loud {
				t.Errorf("publication %+v", c)
			}
		case c.Method == deliverytest.MethodUpdate:
			edits++
			if c.Loudness != groups.Quiet || len(c.Mentions) != 0 || len(c.Targets) != 0 {
				t.Errorf("summary update %+v", c)
			}
		}
	}
	last := e.rec.Calls()[len(e.rec.Calls())-1]
	if loud != 23 || summaries != 1 || edits != 9 ||
		!strings.Contains(textOf(last), "10 new Alert Groups, 3 Urgent") {
		t.Errorf("publications %d, summaries %d, edits %d, last %q", loud, summaries, edits, textOf(last))
	}
	var held []*fakeDelivery
	for _, d := range e.db.deliveries {
		if d.heldBy == st.id {
			held = append(held, d)
		}
	}
	if len(held) != 7 || slices.ContainsFunc(held, func(d *fakeDelivery) bool { return d.messageID != nil }) {
		t.Errorf("held %d", len(held))
	}
	i := slices.IndexFunc(e.db.events, func(ev dbgen.InsertDeliveryEventParams) bool { return ev.Kind == "storm_summary" })
	if ev := e.db.events[i]; ev.StormID.Int64 != st.id || ev.AlertGroupID.Valid || ev.Loudness != "loud" ||
		!slices.Equal(ev.Mentions, []string{"storm_started"}) {
		t.Errorf("event %+v", ev)
	}
	// The first publication of the summary resolves the entries for storm_started with the Storm, whose Alert Groups
	// give the Teams from the label and whose start the time of the On-call (C-28.FR-7).
	j := slices.IndexFunc(m.reqs, func(r mentions.Request) bool { return r.StormID != 0 })
	if j < 0 || m.reqs[j].StormID != st.id || m.reqs[j].AlertGroupID != 0 ||
		!slices.Equal(m.reqs[j].Mentions, []string{mentions.EventStormStarted}) || !m.reqs[j].At.IsZero() {
		t.Errorf("the summary's request %+v", m.reqs)
	}
	if err := errors.Join(e.svc.ExportStorms(t.Context()), e.svc.ExportQueue(t.Context())); err != nil {
		t.Fatal(err)
	}
	if out := scrape(t); !strings.Contains(out, `muster_storm_active{route="RTAAAAAAAAAAA1"} 1`) ||
		!strings.Contains(out, `muster_delivery_queue{destination="DSAAAAAAAAAA11"} 0`) {
		t.Errorf("gauges %s", out)
	}

	// Two of the held Alert Groups resolve: their Thread replies are dropped and nothing is published.
	for _, id := range []int64{1021, 1022} {
		e.enqueue(t, e.view(id, groups.StatusResolved), groups.System,
			groups.Recorded{Seq: 2, Event: groups.EventResolved, Loudness: groups.Quiet})
	}
	if r := e.db.replies; len(r) != 2 || r[0].state != "dropped" || r[1].state != "dropped" {
		t.Errorf("replies %+v", r)
	}
	calls := len(e.rec.Calls())
	e.round(t)
	if len(e.rec.Calls()) != calls {
		t.Errorf("held alert groups were sent: %+v", e.rec.Calls()[calls:])
	}

	// The first calm check finds the count at the threshold since one minute after the 10th Alert Group: it moves to
	// the end of the calm period from then.
	e.calmCheck(t, st)
	calm := business0.Add(70 * time.Second)
	if st.ended != nil || st.calmSince == nil || !st.calmSince.Equal(calm) ||
		!e.db.timers[st.id].Equal(calm.Add(delivery.StormCalmPeriod)) {
		t.Fatalf("pushed back %+v, timer %v", st, e.db.timers[st.id])
	}
	e.calmCheck(t, st)
	if st.ended == nil || !strings.Contains(e.log.String(), `"event":"storm_ended","route":"RTAAAAAAAAAAA1",`+
		`"alert_groups":10,"urgent":3`) {
		t.Fatalf("not ended %+v, log %s", st, e.log)
	}
	e.rec.Reset()
	marked := e.recordPublished()
	e.round(t)
	// The end of the Storm publishes the Alert Groups it held, which an Alert started: each first Publication starts
	// the Escalation chains (C-32.FR-5).
	if len(*marked) != 5 || slices.ContainsFunc(*marked, func(c publishedCall) bool { return !c.loud }) {
		t.Errorf("first publications after the storm %+v", *marked)
	}
	var quiet []deliverytest.Call
	var final []deliverytest.Call
	for _, c := range e.rec.Calls() {
		switch c.Method {
		case deliverytest.MethodPublish:
			quiet = append(quiet, c)
		case deliverytest.MethodUpdate:
			final = append(final, c)
		}
	}
	if len(final) != 1 || final[0].Loudness != groups.Quiet || textOf(final[0]) !=
		"Storm over: 5 Alert Groups still open" {
		t.Errorf("final summary %+v", final)
	}
	if len(quiet) != 5 || slices.ContainsFunc(quiet, func(c deliverytest.Call) bool {
		return c.Loudness != groups.Quiet || len(c.Mentions) != 0
	}) {
		t.Errorf("gradual publications %+v", quiet)
	}
	for _, d := range held {
		want := "delivered"
		if d.group == 1021 || d.group == 1022 {
			want = "withheld"
		}
		if d.state != want || d.heldBy != 0 {
			t.Errorf("held %d: %s", d.group, d.state)
		}
	}
	if err := e.svc.ExportStorms(t.Context()); err != nil ||
		!strings.Contains(scrape(t), `muster_storm_active{route="RTAAAAAAAAAAA1"} 0`) {
		t.Errorf("gauge after the storm: %v", err)
	}
	if after, err := e.svc.CheckStormCalm(t.Context(), nil, st.id); after != nil || err != nil {
		t.Errorf("an ended storm = %v", err)
	}
	delete(e.db.routes, routeID)
	if err := e.svc.ExportStorms(t.Context()); err != nil ||
		strings.Contains(scrape(t), `muster_storm_active{route="RTAAAAAAAAAAA1"}`) {
		t.Errorf("a deleted route keeps its series: %v", err)
	}
}

// TestStormDoesNotCalm is C-11.FR-6: while new Alert Groups keep the count of the last minute above the threshold,
// the calm check moves on and the Storm stays, calm_since unset; an Alert Group the Storm holds that becomes Urgent is
// published at once; once they stop the Storm ends delivery.storm_calm_period after the count fell to the threshold.
func TestStormDoesNotCalm(t *testing.T) {
	e := stormEnv(t)
	r := e.db.routes[routeID]
	r.threshold = 2
	e.db.routes[routeID] = r
	id := int64(2000)
	add := func() {
		id++
		e.addGroup(t, id, false)
	}
	for range 3 {
		add()
		e.business.Advance(20 * time.Second)
	}
	st := e.onlyStorm(t)
	for range 30 {
		add()
		if !e.business.Now().Before(e.db.timers[st.id]) {
			e.calmCheck(t, st)
			if st.ended != nil || st.calmSince != nil {
				t.Fatalf("calmed while it raged %+v", st)
			}
		}
		e.business.Advance(20 * time.Second)
	}
	lastAt := e.db.groups[id].created

	// A held Alert Group that becomes Urgent is published at once, Loud.
	e.round(t)
	e.rec.Reset()
	g := e.view(id, groups.StatusFiring)
	g.Urgent = true
	e.db.groups[id].urgent = true
	e.enqueue(t, g, groups.System, groups.Recorded{Seq: 2, Event: groups.EventUrgencyRaised,
		Variant: groups.VariantRemovesNone, Loudness: groups.Quiet})
	e.round(t)
	if p := e.publications(); len(p) != 1 || p[0].Loudness != groups.Loud || !strings.HasPrefix(textOf(p[0]),
		fmt.Sprintf("#%d ", id)) {
		t.Errorf("released %+v", p)
	}

	for st.ended == nil {
		e.calmCheck(t, st)
	}
	if want := lastAt.Add(20*time.Second + delivery.StormCalmPeriod); !st.ended.Equal(want) {
		t.Errorf("ended at %v, want %v", st.ended, want)
	}
}

// TestStormRace: a Storm another transaction started first is joined; a Storm whose Alert Groups left the Route ends
// one calm period after it started.
func TestStormRace(t *testing.T) {
	e := stormEnv(t)
	r := e.db.routes[routeID]
	r.threshold = 1
	e.db.routes[routeID] = r
	e.addGroup(t, 3001, false)
	e.db.before["StartStorm"] = func() {
		e.db.storms[99] = &fakeStorm{id: 99, route: routeID, started: e.business.Now(), alertGroupCount: 4}
	}
	e.addGroup(t, 3002, true)
	st := e.onlyStorm(t)
	if st.id != 99 || st.alertGroupCount != 5 || st.urgentCount != 1 || e.db.timersNotified != 0 {
		t.Fatalf("joined %+v", st)
	}
	delete(e.db.groups, 3001)
	delete(e.db.groups, 3002)
	e.db.timers[99] = e.business.Now().Add(time.Minute)
	e.calmCheck(t, st)
	if st.ended != nil || !e.db.timers[99].Equal(st.started.Add(delivery.StormCalmPeriod)) {
		t.Fatalf("pushed %+v %v", st, e.db.timers[99])
	}
	e.calmCheck(t, st)
	if st.ended == nil || !st.calmSince.Equal(st.started) {
		t.Errorf("ended %+v", st)
	}
}

// TestStormMembers: the Alert Group that starts a Storm, each one that joins it and one that joins it after another
// transaction started it first are recorded as the Alert Groups the Storm counts, and no other.
func TestStormMembers(t *testing.T) {
	// add is addGroup with a number other than the id, so that the id, not the number, is what gets recorded.
	add := func(e *env, id int64) {
		t.Helper()
		e.db.groups[id] = &fakeGroup{id: id, publicID: fmt.Sprintf("AGAAAAAAAA%04d", id), number: id + 1000,
			title: "g", status: "firing", route: routeID, created: e.business.Now()}
		e.enqueue(t, e.view(id, groups.StatusFiring), groups.System, created())
	}
	e := stormEnv(t)
	r := e.db.routes[routeID]
	r.threshold = 1
	e.db.routes[routeID] = r
	add(e, 5001)
	if len(e.db.storms) != 0 {
		t.Fatal("a storm at the threshold")
	}
	add(e, 5002)
	add(e, 5003)
	if st := e.onlyStorm(t); !slices.Equal(st.members, []int64{5002, 5003}) || st.alertGroupCount != 2 {
		t.Errorf("members %v of %d", st.members, st.alertGroupCount)
	}

	e = stormEnv(t)
	e.db.routes[routeID] = r
	add(e, 5101)
	e.db.before["StartStorm"] = func() {
		e.db.storms[99] = &fakeStorm{id: 99, route: routeID, started: e.business.Now(), alertGroupCount: 1,
			members: []int64{5100}}
	}
	add(e, 5102)
	if st := e.onlyStorm(t); !slices.Equal(st.members, []int64{5100, 5102}) || st.alertGroupCount != 2 {
		t.Errorf("members after the race %v of %d", st.members, st.alertGroupCount)
	}
}

// TestStormFailures: a failed query of a Storm fails the change that needed it.
func TestStormFailures(t *testing.T) {
	start := func(t *testing.T) *env {
		e := stormEnv(t)
		r := e.db.routes[routeID]
		r.threshold = 1
		e.db.routes[routeID] = r
		e.addGroup(t, 4001, false)
		return e
	}
	for _, q := range []string{"JoinStorm", "CountRecentGroups", "StartStorm", "SetStormTimer", "NotifyDelivery",
		"Notify", "GetStormStyle", "EnsureStormSummary", "SetDesired"} {
		e := start(t)
		e.db.fail[q] = errBoom
		e.db.groups[4002] = &fakeGroup{id: 4002, publicID: "AGAAAAAAAA4002", number: 4002, title: "g",
			status: "firing", route: routeID, created: e.business.Now()}
		err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.view(4002, groups.StatusFiring),
			Actor: groups.System, Events: []groups.Recorded{created()}})
		if !errors.Is(err, errBoom) {
			t.Errorf("start with %s failing = %v", q, err)
		}
	}
	e := start(t)
	e.db.fail["JoinStorm"] = errBoom
	e.db.before["StartStorm"] = func() { e.db.storms[98] = &fakeStorm{id: 98, route: routeID} }
	e.addGroupErr(t, 4003)
	for _, q := range []string{"LockStorm", "GetStormRankTime", "SetStormCalmSince", "SetStormTimer", "CountHeldOpen",
		"ListStormSummaries", "GetRouteDelivery", "GetStormStyle", "SetDesired", "ReleaseHeldOpen", "WithholdHeldResolved", "EndStorm", "NotifyDelivery",
		"Notify"} {
		e := start(t)
		e.addGroup(t, 4002, false)
		e.round(t)
		st := e.onlyStorm(t)
		if q == "SetStormCalmSince" || q == "SetStormTimer" {
			e.business.Set(st.started)
		} else {
			e.business.Set(st.started.Add(time.Hour))
		}
		e.db.fail[q] = errBoom
		if _, err := e.svc.CheckStormCalm(t.Context(), nil, st.id); !errors.Is(err, errBoom) {
			t.Errorf("calm check with %s failing = %v", q, err)
		}
	}
	e = stormEnv(t)
	e.db.fail["ListStormActivity"] = errBoom
	if err := e.svc.ExportStorms(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("export = %v", err)
	}
	e = stormEnv(t)
	e.addGroup(t, 4004, false)
	d := e.only(t)
	d.heldBy = 77
	e.db.fail["ReleaseHeld"] = errBoom
	g := e.view(4004, groups.StatusFiring)
	g.Urgent = true
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System}); !errors.Is(err,
		errBoom) {
		t.Errorf("release = %v", err)
	}
}

// TestStormQuietRelease is C-26.FR-9 and ADR-0018: an Alert Group a Storm holds that a raised Minimum severity makes
// Urgent is published at once, Quietly — a change of configuration publishes nothing Loud — while one that an Alert
// makes Urgent is published Loudly.
func TestStormQuietRelease(t *testing.T) {
	for _, c := range []struct {
		name   string
		reason string
		want   groups.Loudness
	}{{"minimum severity", groups.ReasonMinimumSeverity, groups.Quiet}, {"an alert", "", groups.Loud}} {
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
		marked := e.recordPublished()
		g := e.view(id, groups.StatusFiring)
		g.Urgent = true
		e.db.groups[id].urgent = true
		e.enqueue(t, g, groups.System, groups.Recorded{Seq: 2, Event: groups.EventUrgencyRaised,
			Variant: groups.VariantRemovesNone, Loudness: groups.Quiet, Reason: c.reason})
		e.round(t)
		if p := e.publications(); len(p) != 1 || p[0].Loudness != c.want ||
			!strings.HasPrefix(textOf(p[0]), fmt.Sprintf("#%d ", id)) {
			t.Errorf("%s: released %+v", c.name, p)
		}
		// Only the release by a change of configuration starts no Escalation chain (ADR-0018).
		if m := *marked; len(m) != 1 || m[0].group != id || m[0].loud != (c.reason == "") {
			t.Errorf("%s: marked %+v", c.name, m)
		}
	}
}

// addGroupErr renders the creation of a new Alert Group and expects the failure of the join.
func (e *env) addGroupErr(t *testing.T, id int64) {
	t.Helper()
	e.db.groups[id] = &fakeGroup{id: id, publicID: fmt.Sprintf("AGAAAAAAAA%04d", id), number: id, title: "g",
		status: "firing", route: routeID, created: e.business.Now()}
	err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.view(id, groups.StatusFiring),
		Actor: groups.System, Events: []groups.Recorded{created()}})
	if !errors.Is(err, errBoom) {
		t.Errorf("join after a race = %v", err)
	}
}

// TestStormStartedAfterCommit: the storm_started line of the Storm that a new Alert Group starts is logged once the
// dispatcher's transaction committed, never inside it, with the Storm's own counts as storm_ended has them.
func TestStormStartedAfterCommit(t *testing.T) {
	e := stormEnv(t)
	r := e.db.routes[routeID]
	r.threshold = 1
	e.db.routes[routeID] = r
	e.addGroup(t, 6001, false)
	e.db.groups[6002] = &fakeGroup{id: 6002, publicID: "AGAAAAAAAA6002", number: 6002, title: "g",
		status: "firing", urgent: true, route: routeID, created: e.business.Now()}
	var committed []func(context.Context)
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: e.view(6002, groups.StatusFiring),
		Actor: groups.System, Events: []groups.Recorded{created()},
		After: func(f func(context.Context)) { committed = append(committed, f) }}); err != nil {
		t.Fatal(err)
	}
	if len(e.db.storms) != 1 || strings.Contains(e.log.String(), "storm_started") || len(committed) != 1 {
		t.Fatalf("logged inside the transaction: %s (%d after)", e.log, len(committed))
	}
	committed[0](t.Context())
	if !strings.Contains(e.log.String(), `"event":"storm_started","route":"RTAAAAAAAAAAA1","alert_groups":1,`+
		`"urgent":1`) {
		t.Errorf("log %s", e.log)
	}
}

// TestStormSummaryAfterEndIsQuiet: a Storm summary first published after its Storm ended announces nothing new: its
// Publication is Quiet.
func TestStormSummaryAfterEndIsQuiet(t *testing.T) {
	e := stormEnv(t)
	r := e.db.routes[routeID]
	r.threshold = 1
	e.db.routes[routeID] = r
	e.addGroup(t, 7001, false)
	e.addGroup(t, 7002, false)
	st := e.onlyStorm(t)
	for st.ended == nil {
		e.calmCheck(t, st)
	}
	e.round(t)
	var summary []deliverytest.Call
	for _, c := range e.publications() {
		if strings.HasPrefix(textOf(c), "Storm over") {
			summary = append(summary, c)
		}
	}
	if len(summary) != 1 || summary[0].Loudness != groups.Quiet || len(summary[0].Mentions) != 0 {
		t.Errorf("summary %+v", summary)
	}
	i := slices.IndexFunc(e.db.events, func(ev dbgen.InsertDeliveryEventParams) bool { return ev.Kind == "storm_summary" })
	if i < 0 || e.db.events[i].Loudness != "quiet" {
		t.Errorf("events %v", e.eventKinds())
	}
	e2 := stormEnv(t)
	e2.db.fail["QuietStormSummaries"] = errBoom
	r2 := e2.db.routes[routeID]
	r2.threshold = 1
	e2.db.routes[routeID] = r2
	e2.addGroup(t, 7001, false)
	e2.addGroup(t, 7002, false)
	st2 := e2.onlyStorm(t)
	e2.business.Set(st2.started.Add(time.Hour))
	if _, err := e2.svc.CheckStormCalm(t.Context(), nil, st2.id); !errors.Is(err, errBoom) {
		t.Errorf("calm check with QuietStormSummaries failing = %v", err)
	}
}

// TestStormSummaryFollowsTheRoute is C-36.AC-9, C-36.FR-3, FR-4 and C-28.FR-4 for the first publication of a Storm
// summary: with storm_started off the Route, it is Quiet and carries no Mentions — the Mentioner is not asked and its
// delivery event says quiet — while the Alert Groups of the Storm are held as on any Route; the Route's settings are
// read when the first publication is made, so taking storm_started off after the Storm started and before its summary
// went out makes it Quiet, and putting it back makes the next one Loud with storm_started; a failed read fails the
// attempt.
func TestStormSummaryFollowsTheRoute(t *testing.T) {
	storm := func(t *testing.T, unlisted ...string) (*env, *fakeMentioner) {
		t.Helper()
		e := stormEnv(t)
		m := &fakeMentioner{}
		e.w.Mentions = m
		r := e.db.routes[routeID]
		r.threshold, r.unlisted = 1, unlisted
		e.db.routes[routeID] = r
		e.addGroup(t, 7001, false)
		e.round(t)
		e.addGroup(t, 7002, false)
		return e, m
	}
	summaries := func(e *env) []deliverytest.Call {
		var out []deliverytest.Call
		for _, c := range e.publications() {
			if strings.HasPrefix(textOf(c), "Storm on Route") {
				out = append(out, c)
			}
		}
		return out
	}
	t.Run("storm_started off", func(t *testing.T) {
		e, m := storm(t, mentions.EventStormStarted)
		e.round(t)
		s := summaries(e)
		if len(s) != 1 || s[0].Loudness != groups.Quiet || len(s[0].Mentions) != 0 || len(s[0].Targets) != 0 {
			t.Errorf("summary %+v", s)
		}
		if slices.ContainsFunc(m.reqs, func(r mentions.Request) bool { return r.StormID != 0 }) {
			t.Errorf("the summary asked for mentions %+v", m.reqs)
		}
		i := slices.IndexFunc(e.db.events, func(ev dbgen.InsertDeliveryEventParams) bool {
			return ev.Kind == "storm_summary"
		})
		if i < 0 || e.db.events[i].Loudness != "quiet" || len(e.db.events[i].Mentions) != 0 {
			t.Errorf("events %+v", e.db.events)
		}
		if d := e.deliveryOf(7002, destMM); d == nil || d.heldBy != e.onlyStorm(t).id {
			t.Errorf("the second alert group is not held: %+v", d)
		}
	})
	t.Run("off before it went out, on again", func(t *testing.T) {
		e, _ := storm(t)
		r := e.db.routes[routeID]
		r.unlisted = []string{mentions.EventStormStarted}
		e.db.routes[routeID] = r
		e.round(t)
		if s := summaries(e); len(s) != 1 || s[0].Loudness != groups.Quiet {
			t.Errorf("summary %+v", s)
		}
		e2, _ := storm(t, mentions.EventStormStarted)
		r = e2.db.routes[routeID]
		r.unlisted = nil
		e2.db.routes[routeID] = r
		e2.round(t)
		if s := summaries(e2); len(s) != 1 || s[0].Loudness != groups.Loud ||
			!slices.Equal(s[0].Mentions, []groups.Mention{delivery.MentionStormStarted}) {
			t.Errorf("summary %+v", s)
		}
	})
	t.Run("a failed read", func(t *testing.T) {
		e, _ := storm(t)
		e.db.fail["GetStormLoudEvents"] = errBoom
		e.round(t)
		if len(summaries(e)) != 0 || !strings.Contains(e.log.String(), "read the loud events of the route of the storm") {
			t.Errorf("summaries %+v, log %s", summaries(e), e.log)
		}
	})
}

// TestStormDestinationJoinsAndLeaves is C-11.FR-6 with C-11.FR-14: a Destination added to the Route during a Storm
// gets its Storm summary, Loud, holds the Alert Groups the Storm holds and publishes the others Quietly; one removed
// during the Storm retires its summary, which the Storm's later changes and its end no longer edit.
func TestStormDestinationJoinsAndLeaves(t *testing.T) {
	e := stormEnv(t)
	e.db.dests[destWH].limit = 6000
	r := e.db.routes[routeID]
	r.threshold = 2
	e.db.routes[routeID] = r
	e.addGroup(t, 8001, false) // before the Storm
	e.business.Advance(time.Second)
	e.addGroup(t, 8002, false) // before the Storm
	e.business.Advance(time.Second)
	e.addGroup(t, 8003, false) // starts it: held
	e.addGroup(t, 8004, true)  // Urgent: published
	e.addGroup(t, 8005, false) // held
	e.round(t)
	st := e.onlyStorm(t)
	e.rec.Reset()

	e.db.routeDests[routeID] = []int64{destMM, destWH}
	if err := e.svc.RouteDestinationsChanged(t.Context(), nil, e.changeOf(routeID, []int64{destWH}, nil)); err != nil {
		t.Fatal(err)
	}
	e.round(t)
	wh := e.db.dests[destWH].publicID
	var quiet []string
	var summary *deliverytest.Call
	for _, c := range e.rec.Calls() {
		switch {
		case c.Destination.PublicID != wh || c.Method != deliverytest.MethodPublish:
			t.Errorf("call %s to %s", c.Method, c.Destination.PublicID)
		case strings.HasPrefix(textOf(c), "Storm on Route"):
			summary = &c
		case c.Loudness == groups.Quiet:
			quiet = append(quiet, strings.Fields(textOf(c))[0])
		default:
			t.Errorf("loud publication %+v", c)
		}
	}
	slices.Sort(quiet)
	if summary == nil || summary.Loudness != groups.Loud || !strings.Contains(textOf(*summary), "3 new Alert Groups") ||
		!slices.Equal(quiet, []string{"#8001", "#8002", "#8004"}) {
		t.Errorf("summary %+v, quiet %v", summary, quiet)
	}
	for _, d := range e.db.deliveries {
		held := d.dest == destWH && (d.group == 8003 || d.group == 8005)
		if d.dest == destWH && d.storm == 0 && (d.heldBy == st.id) != held {
			t.Errorf("held in the added destination %+v", d)
		}
	}

	// It leaves during the Storm: final edits of its Root messages, its summary retired, nothing more there.
	e.rec.Reset()
	e.db.routeDests[routeID] = []int64{destMM}
	if err := e.svc.RouteDestinationsChanged(t.Context(), nil, e.changeOf(routeID, nil, []int64{destWH})); err != nil {
		t.Fatal(err)
	}
	var whSummary *fakeDelivery
	for _, d := range e.db.deliveries {
		if d.storm == st.id && d.dest == destWH {
			whSummary = d
		}
	}
	if whSummary == nil || whSummary.state != "retired" {
		t.Fatalf("summary in the destination that left %+v", whSummary)
	}
	e.addGroup(t, 8006, false)
	for st.ended == nil {
		e.calmCheck(t, st)
	}
	e.round(t)
	for _, c := range e.rec.Calls() {
		if c.Destination.PublicID == wh && !strings.Contains(textOf(c), "No longer updated here") {
			t.Errorf("a call to the destination that left %+v", c)
		}
	}
	if whSummary.state != "retired" {
		t.Errorf("summary revived %+v", whSummary)
	}
	e.db.routeDests[routeID] = []int64{destWH}
	e.db.fail["LockActiveStorm"] = errBoom
	if err := e.svc.RouteDestinationsChanged(t.Context(), nil, e.changeOf(routeID, []int64{destWH},
		[]int64{destMM})); !errors.Is(err, errBoom) {
		t.Errorf("LockActiveStorm = %v", err)
	}
	// The summary of a Destination taken off the Route during a Storm is retired in the same change.
	f := stormStarted(t)
	f.db.routeDests[routeID] = nil
	f.db.fail["RetireStormSummary"] = errBoom
	if err := f.svc.RouteDestinationsChanged(t.Context(), nil, f.changeOf(routeID, nil,
		[]int64{destMM})); !errors.Is(err, errBoom) {
		t.Errorf("RetireStormSummary = %v", err)
	}
}

// TestStormSummaryRevived is C-11.FR-6 with C-26.FR-6: a Destination taken off the Route during a Storm has its Storm
// summary retired; added back during the same Storm, it gets the summary published afresh — Quietly, as it was
// published before and a change of configuration publishes Quietly (ADR-0018), and Loudly only when it was never
// published there, its first Publication — and a creation of another Alert Group meanwhile leaves the retired summary
// as it is.
func TestStormSummaryRevived(t *testing.T) {
	for _, published := range []bool{true, false} {
		t.Run(fmt.Sprintf("published %v", published), func(t *testing.T) {
			e := stormStarted(t)
			st := e.onlyStorm(t)
			summary := func() *fakeDelivery {
				for _, d := range e.db.deliveries {
					if d.storm == st.id && d.dest == destMM {
						return d
					}
				}
				return nil
			}
			if s := summary(); s == nil || s.publishedAt == nil {
				t.Fatalf("no published summary %+v", s)
			}
			if !published {
				s := summary()
				s.publishedAt, s.started, s.messageID = nil, nil, nil
			}
			e.db.routeDests[routeID] = nil
			e.changed(t, routeID, nil, []int64{destMM})
			want := map[bool]string{true: "retired", false: "withheld"}[published]
			if s := summary(); s.state != want {
				t.Fatalf("the summary of the destination that left: %s, want %s", s.state, want)
			}
			e.addGroup(t, 5003, false)
			if s := summary(); s.state != want {
				t.Errorf("a creation revived the summary that left: %s", s.state)
			}
			e.rec.Reset()
			e.db.routeDests[routeID] = []int64{destMM}
			e.changed(t, routeID, []int64{destMM}, nil)
			if s := summary(); s.state != "pending" || s.messageID != nil || s.loud.Bool != !published {
				t.Fatalf("the summary of the destination added back: %s, loud %v", s.state, s.loud)
			}
			e.round(t)
			i := slices.IndexFunc(e.callsTo(destMM), func(c deliverytest.Call) bool {
				return c.Method == deliverytest.MethodPublish && strings.HasPrefix(textOf(c), "Storm on")
			})
			if i < 0 {
				t.Fatalf("the summary was not published again: %+v", e.callsTo(destMM))
			}
			if c := e.callsTo(destMM)[i]; (c.Loudness == groups.Loud) != !published {
				t.Errorf("the summary published again is %s", c.Loudness)
			}
		})
	}
}

// TestStormRouteChanged is C-11.FR-6 and C-12.FR-10 (#542): a rename of the Route during its Storm edits its Storm
// summary in each Destination Quietly, with no Mention and the Storm's counts, and wakes the delivery workers; a second
// call, a Route without an active Storm and a summary that left its Destination change nothing; a failure is returned.
func TestStormRouteChanged(t *testing.T) {
	e := stormStarted(t)
	st := e.onlyStorm(t)
	e.db.dests[destWH].limit = 6000
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	e.changed(t, routeID, []int64{destWH}, nil)
	e.round(t)
	r := e.db.routes[routeID]
	r.name = "renamed"
	e.db.routes[routeID] = r
	e.rec.Reset()
	notified := e.db.notified
	if err := e.svc.StormRouteChanged(t.Context(), nil, routeID); err != nil {
		t.Fatal(err)
	}
	if e.db.notified == notified {
		t.Error("the delivery workers were not woken")
	}
	e.round(t)
	for _, dest := range []int64{destMM, destWH} {
		calls := e.callsTo(dest)
		if len(calls) != 1 || calls[0].Method != deliverytest.MethodUpdate || calls[0].Loudness != groups.Quiet ||
			len(calls[0].Mentions) != 0 ||
			!strings.HasPrefix(textOf(calls[0]), "Storm on Route renamed: 1 new Alert Groups, 0 Urgent") {
			t.Fatalf("calls to %d: %+v", dest, calls)
		}
	}
	e.rec.Reset()
	if err := e.svc.StormRouteChanged(t.Context(), nil, routeID); err != nil {
		t.Fatal(err)
	}
	e.round(t)
	if calls := e.rec.Calls(); len(calls) != 0 {
		t.Errorf("a second call made %+v", calls)
	}
	if err := e.svc.StormRouteChanged(t.Context(), nil, routeID+1000); err != nil {
		t.Errorf("a route without a storm: %v", err)
	}

	for _, name := range []string{"LockActiveStorm", "ListStormSummaries", "GetRouteDelivery", "EnsureStormSummary",
		"NotifyDelivery"} {
		e.db.fail[name] = errBoom
		if err := e.svc.StormRouteChanged(t.Context(), nil, routeID); !errors.Is(err, errBoom) {
			t.Errorf("%s = %v", name, err)
		}
		delete(e.db.fail, name)
	}

	for _, d := range e.db.deliveries {
		if d.storm == st.id {
			d.state = "retired"
		}
	}
	r.name = "again"
	e.db.routes[routeID] = r
	before := e.db.calls["GetRouteDelivery"]
	if err := e.svc.StormRouteChanged(t.Context(), nil, routeID); err != nil {
		t.Fatal(err)
	}
	if e.db.calls["GetRouteDelivery"] != before {
		t.Error("a storm whose summaries ended read its route")
	}
}

// TestStormEndReadsRoute is C-12.FR-10 (#542): the final state of a Storm summary names the Route as GetRouteDelivery
// reads it when the Storm ends. The fake's LockStorm reads the Route as it is too, so the test does not show the race
// with a save that the calm check waited for.
func TestStormEndReadsRoute(t *testing.T) {
	e := stormStarted(t)
	st := e.onlyStorm(t)
	e.db.dests[destWH].limit = 6000
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	e.changed(t, routeID, []int64{destWH}, nil)
	e.round(t)
	r := e.db.routes[routeID]
	r.name = "renamed"
	e.db.routes[routeID] = r
	e.rec.Reset()
	for st.ended == nil {
		e.calmCheck(t, st)
	}
	e.round(t)
	if !slices.ContainsFunc(e.callsTo(destWH), func(c deliverytest.Call) bool {
		return strings.HasPrefix(textOf(c), "Storm over on Route renamed")
	}) {
		t.Errorf("the final summary: %+v", e.callsTo(destWH))
	}
}

// addKeptBack creates the firing Alert Group id of the Route now, kept back by a Maintenance window, and renders its
// creation as the dispatcher does: created with maintenance_started (C-34.FR-13).
func (e *env) addKeptBack(t *testing.T, id int64) {
	t.Helper()
	e.db.groups[id] = &fakeGroup{id: id, publicID: fmt.Sprintf("AGAAAAAAAA%04d", id), number: id, title: "g",
		status: "firing", route: routeID, created: e.business.Now()}
	e.renderKeptBack(t, e.view(id, groups.StatusFiring), nil, created(), maintenanceStarted(2))
}

// releaseGroup renders the release of the kept-back Alert Group id, never published, at the end of its window, as the
// dispatcher does: maintenance_ended, Loud while it fires (C-34.FR-18).
func (e *env) releaseGroup(t *testing.T, id int64) {
	t.Helper()
	g := e.view(id, groups.StatusFiring)
	e.releaseKeptBack(g)
	e.enqueue(t, g, groups.System, endedEvent(5, groups.StatusFiring, groups.CauseWindowEnded))
}

// TestStormRelease is C-34.FR-18, C-34.AC-5 and C-11.FR-6 revised for L2: 25 Alert Groups created while kept back on a
// Route whose route.storm_threshold is 20, released at once by the end of their window, never call joinStorm and start
// no Storm: each is published on its own, Loudly with its mark, through the limiter, and no Storm summary is posted.
// While a Storm that other Alert Groups started is active, the release of one that is not Urgent is held by that Storm
// in its Destination, with the Storm summary there, without counting in it, and published at the Storm's end; an
// Urgent one is published at once.
func TestStormRelease(t *testing.T) {
	e := stormEnv(t)
	for i := int64(1); i <= 25; i++ {
		e.business.Set(business0.Add(time.Duration(i) * time.Second))
		e.addKeptBack(t, 1000+i)
	}
	e.business.Set(business0.Add(30 * time.Minute))
	joins := e.db.calls["JoinStorm"] + e.db.calls["StartStorm"] + e.db.calls["CountRecentGroups"]
	for i := int64(1); i <= 25; i++ {
		e.releaseGroup(t, 1000+i)
	}
	for range 5 {
		e.round(t)
	}
	if n := e.db.calls["JoinStorm"] + e.db.calls["StartStorm"] + e.db.calls["CountRecentGroups"]; n != joins ||
		len(e.db.storms) != 0 {
		t.Fatalf("the release counted toward a Storm: %d calls, storms %+v", n-joins, e.db.storms)
	}
	pubs := 0
	for _, c := range e.rec.Calls() {
		if c.Method != deliverytest.MethodPublish || c.Message.Kind != messages.KindRoot || c.Loudness != groups.Loud ||
			!slices.Equal(c.Message.Notices, []string{"Published after a Maintenance window that ended at 14:30"}) {
			t.Errorf("a call at the release %+v", c)
			continue
		}
		pubs++
	}
	if pubs != 25 {
		t.Errorf("%d publications, want 25", pubs)
	}

	for i := int64(1); i <= 21; i++ {
		e.business.Set(business0.Add(time.Hour + time.Duration(i)*time.Second))
		e.addGroup(t, 2000+i, false)
	}
	e.round(t)
	st := e.onlyStorm(t)
	count := st.alertGroupCount
	e.addKeptBack(t, 3000)
	e.addKeptBack(t, 3001)
	e.db.groups[3001].urgent = true
	e.rec.Reset()
	e.releaseGroup(t, 3000)
	e.releaseGroup(t, 3001)
	e.round(t)
	if d := e.deliveryOf(3000, destMM); d == nil || d.heldBy != st.id || d.heldMaintenance || !d.loud.Bool ||
		!d.publishedAfter.Valid {
		t.Errorf("the release during the Storm %+v", d)
	}
	if d := e.deliveryOf(3001, destMM); d == nil || d.heldBy != 0 || d.publishedAt == nil {
		t.Errorf("the urgent release during the Storm %+v", d)
	}
	if st.alertGroupCount != count || slices.Contains(st.members, 3000) {
		t.Errorf("the release counted in the Storm %+v", st)
	}
	if pubs := e.rec.Count(deliverytest.MethodPublish); pubs != 1 {
		t.Errorf("%d publications during the Storm, want the urgent one: %+v", pubs, e.rec.Calls())
	}
}

// TestStormKeptBack is C-34.FR-12, AC-3 and C-11.FR-6 revised for L2: Alert Groups created while a Maintenance window
// keeps them back count toward no Storm threshold of their Route and are in no Storm summary. 30 of them within a
// minute on a Route with route.storm_threshold 20 start no Storm and publish nothing, and the next Alert Group that is
// not kept back counts alone and is published; during a Storm that other Alert Groups started, one created kept back
// changes neither the Storm's counts nor its summary and is held by the window, not by the Storm.
func TestStormKeptBack(t *testing.T) {
	e := stormEnv(t)
	for i := int64(1); i <= 30; i++ {
		e.business.Set(business0.Add(time.Duration(i) * time.Second))
		e.addKeptBack(t, 1000+i)
		e.round(t)
	}
	if len(e.db.storms) != 0 || e.db.calls["JoinStorm"] != 0 || len(e.rec.Calls()) != 0 {
		t.Fatalf("kept back: storms %+v, calls %+v", e.db.storms, e.rec.Calls())
	}
	e.business.Set(business0.Add(31 * time.Second))
	e.addGroup(t, 2000, false)
	e.round(t)
	if len(e.db.storms) != 0 || e.rec.Count(deliverytest.MethodPublish) != 1 {
		t.Fatalf("the next Alert Group: storms %+v, calls %+v", e.db.storms, e.rec.Calls())
	}

	for i := int64(1); i <= 21; i++ {
		e.business.Set(business0.Add(time.Duration(31+i) * time.Second))
		e.addGroup(t, 2000+i, false)
	}
	e.round(t)
	st := e.onlyStorm(t)
	count, urgent := st.alertGroupCount, st.urgentCount
	e.rec.Reset()
	e.addKeptBack(t, 3000)
	e.round(t)
	if st.alertGroupCount != count || st.urgentCount != urgent || len(e.rec.Calls()) != 0 {
		t.Errorf("a kept-back Alert Group during the Storm: storm %+v, calls %+v", st, e.rec.Calls())
	}
	if d := e.deliveryOf(3000, destMM); d == nil || d.heldBy != 0 || !d.heldMaintenance {
		t.Errorf("its delivery %+v", d)
	}

	// More Alert Groups than the threshold created kept back while the Storm runs leave its calm where the others put
	// it: the 21st most recent of the 22 that are not kept back, created at 32 s, so calm since 92 s (GetStormRankTime).
	for i := int64(1); i <= 25; i++ {
		e.business.Set(business0.Add(time.Duration(59+i) * time.Second))
		e.addKeptBack(t, 3000+i)
	}
	calm := business0.Add(32*time.Second + delivery.StormWindow)
	e.calmCheck(t, st)
	if st.ended != nil || st.calmSince == nil || !st.calmSince.Equal(calm) ||
		!e.db.timers[st.id].Equal(calm.Add(delivery.StormCalmPeriod)) {
		t.Fatalf("the calm with kept-back Alert Groups: storm %+v, timer %v, want calm since %v", st,
			e.db.timers[st.id], calm)
	}
	e.calmCheck(t, st)
	if st.ended == nil || !e.business.Now().Equal(calm.Add(delivery.StormCalmPeriod)) {
		t.Errorf("the Storm did not end at %v: %+v", calm.Add(delivery.StormCalmPeriod), st)
	}
}

// TestStormAfterRelease is C-34.FR-12 and C-11.FR-6 revised for L2 after the end of a window: 25 Alert Groups created
// while kept back in the last minute of a window, on a Route with route.storm_threshold 20, still count toward no Storm
// once its end released them (created_kept_back), so the next Alert Group created right after the end counts alone,
// starts no Storm and is published, and a Storm starts with the 21st Alert Group not created kept back within the
// minute, as without the window.
func TestStormAfterRelease(t *testing.T) {
	e := stormEnv(t)
	for i := int64(1); i <= 25; i++ {
		e.business.Set(business0.Add(time.Duration(i) * time.Second))
		e.addKeptBack(t, 1000+i)
	}
	e.business.Set(business0.Add(30 * time.Second))
	for i := int64(1); i <= 25; i++ {
		e.releaseGroup(t, 1000+i)
	}
	e.round(t)
	e.rec.Reset()
	e.business.Set(business0.Add(31 * time.Second))
	e.addGroup(t, 2000, false)
	e.round(t)
	if len(e.db.storms) != 0 || e.rec.Count(deliverytest.MethodPublish) != 1 {
		t.Fatalf("the next Alert Group after the release: storms %+v, calls %+v", e.db.storms, e.rec.Calls())
	}

	for i := int64(1); i <= 19; i++ {
		e.business.Set(business0.Add(time.Duration(31+i) * time.Second))
		e.addGroup(t, 2000+i, false)
	}
	if len(e.db.storms) != 0 {
		t.Fatalf("20 Alert Groups not created kept back started a Storm: %+v", e.db.storms)
	}
	e.business.Set(business0.Add(51 * time.Second))
	e.addGroup(t, 2020, false)
	if st := e.onlyStorm(t); st.alertGroupCount != 1 || !slices.Equal(st.members, []int64{2020}) {
		t.Errorf("the Storm of the 21st %+v", st)
	}
}
