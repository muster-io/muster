// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/messages"
)

// queue makes n Alert Groups, each with its own delivery to the mattermost Destination.
func (e *env) queue(t *testing.T, n int) []*groups.Group {
	t.Helper()
	var out []*groups.Group
	for i := range int64(n) {
		gid := 100 + i
		e.db.groups[gid] = &fakeGroup{id: gid, publicID: fmt.Sprintf("AGAAAAAAAAA%03d", i), number: 100 + i,
			title: "g", status: "firing", route: routeID}
		g := &groups.Group{ID: gid, Number: 100 + i, RouteID: routeID, Title: "g", Status: groups.StatusFiring}
		e.enqueue(t, g, groups.System, created())
		out = append(out, g)
	}
	return out
}

// TestLimiterMixedCalls is C-11.FR-3 and AC-14: with a Destination limiter of 6 calls per minute, 6 calls in a mix of
// sends and edits pass and the next one — an edit — waits for its token, rescheduled to the time it is due plus the
// margin, never failed; at that time it passes.
func TestLimiterMixedCalls(t *testing.T) {
	e := newEnv(t)
	gs := e.queue(t, 3)
	e.round(t)
	for i, g := range gs {
		g.Title = "changed"
		e.enqueue(t, g, groups.System)
		if i == 2 {
			break
		}
	}
	// 3 publications, then 3 edits: the bucket of 6 is empty; a 4th edit must wait.
	gs[0].Title = "changed again"
	e.round(t)
	if p, u := e.rec.Count(deliverytest.MethodPublish), e.rec.Count(deliverytest.MethodUpdate); p != 3 || u != 3 {
		t.Fatalf("passed %d publications, %d updates", p, u)
	}
	e.enqueue(t, gs[0], groups.System)
	e.round(t)
	if e.rec.Count(deliverytest.MethodUpdate) != 3 {
		t.Fatal("the 7th call passed")
	}
	var waiting *fakeDelivery
	for _, d := range e.db.deliveries {
		if d.state == "pending" {
			waiting = d
		}
	}
	// One token every 10 s: due 10 s after the bucket emptied, plus the margin.
	if want := business0.Add(10*time.Second + delivery.TokenMargin); waiting == nil || !waiting.next.Equal(want) ||
		waiting.errorClass != nil || waiting.attempts != 0 {
		t.Fatalf("waiting %+v, want %v", waiting, want)
	}
	e.business.Set(waiting.next)
	e.round(t)
	if e.rec.Count(deliverytest.MethodUpdate) != 4 || waiting.state != "delivered" {
		t.Errorf("after the token: %d updates, %s", e.rec.Count(deliverytest.MethodUpdate), waiting.state)
	}
}

// TestConnectionLimiter is C-11.FR-3 and FR-8: a delivery also waits for its Connection's limiter, which an outgoing
// webhook does not have; a RetryAfter scoped to the Connection holds every Destination of the Connection.
func TestConnectionLimiter(t *testing.T) {
	e := newEnv(t)
	conn := int64(connID)
	e.db.dests[13] = &fakeDest{id: 13, publicID: "DSAAAAAAAAAA13", name: "ops-2", typ: delivery.TypeMattermost,
		connection: &conn, health: "healthy", limit: 600, per: 60}
	e.db.dests[destMM].limit = 600
	e.db.connLimits[connID] = [2]int64{2, 60}
	e.db.routeDests[routeID] = []int64{destMM, 13, destWH}
	e.queue(t, 2)
	e.round(t)
	perDest := map[string]int{}
	for _, c := range e.rec.Calls() {
		perDest[c.Destination.PublicID]++
	}
	// 4 deliveries through the Connection share its 2 tokens; the webhook's 2 have no Connection.
	if perDest["DSAAAAAAAAAA11"]+perDest["DSAAAAAAAAAA13"] != 2 || perDest["DSAAAAAAAAAA12"] != 2 {
		t.Fatalf("calls %v", perDest)
	}
	e.db.connLimits[connID] = [2]int64{100, 60}
	e.db.buckets = map[bucketKey]*fakeBucket{}
	for _, d := range e.db.deliveries {
		d.next = business0
	}
	e.rec.Reset()
	e.rec.Script(deliverytest.MethodPublish, deliverytest.RetryAfter(3*time.Second, delivery.ScopeConnection))
	e.round(t)
	held := e.db.buckets[bucketKey{"connection", connID}]
	if held == nil || !held.refilled.Equal(business0.Add(3*time.Second)) {
		t.Fatalf("connection bucket %+v", held)
	}
	for _, d := range e.db.deliveries {
		if d.dest != destWH && d.state == "pending" && d.next.Before(business0.Add(3*time.Second)) {
			t.Errorf("a delivery of the connection is due before the hold ends: %+v", d)
		}
	}
	e.business.Set(business0.Add(3 * time.Second))
	e.round(t)
	e.business.Advance(time.Second)
	e.round(t)
	for _, d := range e.db.deliveries {
		if d.state != "delivered" {
			t.Errorf("after the hold %+v", d)
		}
	}
	for _, c := range e.rec.Calls()[1:] {
		if c.Destination.Type == delivery.TypeMattermost && c.At.Before(business0.Add(3*time.Second)) {
			t.Errorf("called during the hold %+v", c)
		}
	}
}

// interactive is the interactive path of the env, whose sleeps advance both clocks.
func (e *env) interactive() *delivery.Interactive {
	return &delivery.Interactive{OrgID: orgID, Store: e.store, Clocks: clock.Clocks{Business: e.business, Real: e.real},
		Sleep: func(_ context.Context, d time.Duration) bool {
			e.business.Advance(d)
			e.real.Advance(d)
			return true
		}}
}

// TestInteractiveAheadOfQueue is C-11.FR-2: with the bucket of 6 per 30 s empty and deliveries waiting, a call on the interactive path
// takes the next token as soon as it is due, ahead of the deliveries, which wait the margin past it; it calls in the
// interactive client class and writes no delivery.
func TestInteractiveAheadOfQueue(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].per = 30
	e.queue(t, 11)
	e.round(t)
	waiting := 0
	for _, d := range e.db.deliveries {
		if d.state == "pending" {
			waiting++
		}
	}
	if e.rec.Count(deliverytest.MethodPublish) != 6 || waiting != 5 {
		t.Fatalf("%d publications, %d waiting", e.rec.Count(deliverytest.MethodPublish), waiting)
	}
	before := e.db.calls["RecordDelivered"]
	dest := delivery.Destination{ID: destMM, PublicID: "DSAAAAAAAAAA11", Type: delivery.TypeMattermost}
	conn := int64(connID)
	dest.Connection = &conn
	out, err := e.interactive().Do(t.Context(), delivery.Subject{Destination: &dest},
		delivery.ReadOp(func(ctx context.Context, c delivery.Call) delivery.Outcome {
			if c.Class != "interactive" || c.Destination.PublicID != dest.PublicID {
				t.Errorf("call %+v", c)
			}
			return e.rec.Check(ctx, c)
		}))
	if err != nil || out.Kind != delivery.OutcomeOK || !e.business.Now().Equal(business0.Add(5*time.Second)) {
		t.Fatalf("interactive = %+v, %v at %v", out, err, e.business.Now())
	}
	// The deliveries come at the margin and find the token taken.
	e.business.Advance(delivery.TokenMargin)
	e.round(t)
	if e.rec.Count(deliverytest.MethodPublish) != 6 || e.db.calls["RecordDelivered"] != before {
		t.Errorf("a delivery took the interactive token")
	}
}

// TestInteractiveLimited is C-11.FR-2: when no token frees within delivery.interactive_budget the call is not made and
// the caller learns how long until a token is due.
func TestInteractiveLimited(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 12
	dest := delivery.Destination{ID: destMM, PublicID: "DSAAAAAAAAAA11", Type: delivery.TypeMattermost}
	in := e.interactive()
	if _, err := in.Do(t.Context(), delivery.Subject{Destination: &dest}, delivery.ReadOp(func(context.Context,
		delivery.Call) delivery.Outcome {
		return delivery.Outcome{Kind: delivery.OutcomeOK}
	})); err != nil {
		t.Fatal(err)
	}
	called := false
	_, err := in.Do(t.Context(), delivery.Subject{Destination: &dest}, delivery.ReadOp(func(context.Context,
		delivery.Call) delivery.Outcome {
		called = true
		return delivery.Outcome{}
	}))
	var limited *delivery.LimitedError
	if !errors.As(err, &limited) || called || limited.RetryAfter != 7*time.Second || limited.Seconds() != 7 ||
		!strings.Contains(limited.Error(), "retry after 7s") {
		t.Errorf("limited = %v, called %v", err, called)
	}
	if (&delivery.LimitedError{RetryAfter: 100 * time.Millisecond}).Seconds() != 1 {
		t.Error("a wait under a second is not 1")
	}
}

// TestInteractiveRetryAfter: a RetryAfter answered on the interactive path holds the bucket of its scope; a
// Connection alone is limited by its own bucket only.
func TestInteractiveRetryAfter(t *testing.T) {
	e := newEnv(t)
	conn := int64(connID)
	dest := delivery.Destination{ID: destMM, PublicID: "DSAAAAAAAAAA11", Type: delivery.TypeMattermost,
		Connection: &conn}
	in := e.interactive()
	retry := func(scope delivery.Scope) delivery.Op {
		return delivery.ReadOp(func(context.Context, delivery.Call) delivery.Outcome {
			return delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: 5 * time.Second, Scope: scope}
		})
	}
	if _, err := in.Do(t.Context(), delivery.Subject{Destination: &dest}, retry(delivery.ScopeDestination)); err != nil {
		t.Fatal(err)
	}
	if b := e.db.buckets[bucketKey{"destination", destMM}]; !b.refilled.Equal(business0.Add(5 * time.Second)) {
		t.Errorf("destination bucket %+v", b)
	}
	if _, err := in.Do(t.Context(), delivery.Subject{Connection: &conn}, retry(delivery.ScopeConnection)); err != nil {
		t.Fatal(err)
	}
	if b := e.db.buckets[bucketKey{"connection", connID}]; !b.refilled.After(business0) {
		t.Errorf("connection bucket %+v", b)
	}
	holds := e.db.calls["HoldBucket"]
	if _, err := in.Do(t.Context(), delivery.Subject{Connection: &conn}, retry(delivery.ScopeDestination)); err != nil ||
		e.db.calls["HoldBucket"] != holds {
		t.Errorf("a connection call held a destination: %v", err)
	}
	e.db.fail["HoldBucket"] = errBoom
	if _, err := in.Do(t.Context(), delivery.Subject{Connection: &conn}, retry(delivery.ScopeConnection)); !errors.Is(err,
		errBoom) {
		t.Errorf("a failed hold = %v", err)
	}
	e.db.fail["TakeTokens"] = errBoom
	if _, err := in.Do(t.Context(), delivery.Subject{Connection: &conn}, retry(delivery.ScopeConnection)); !errors.Is(err,
		errBoom) {
		t.Errorf("a failed take = %v", err)
	}
	delete(e.db.fail, "TakeTokens")
	if _, err := in.Do(t.Context(), delivery.Subject{}, retry(delivery.ScopeConnection)); err == nil {
		t.Error("an interactive call without a subject")
	}
	// A sleep cut short by the context ends the call.
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 60
	e.db.buckets = map[bucketKey]*fakeBucket{}
	in.Sleep = func(context.Context, time.Duration) bool { return false }
	ok := delivery.ReadOp(func(context.Context, delivery.Call) delivery.Outcome {
		return delivery.Outcome{Kind: delivery.OutcomeOK}
	})
	_, _ = in.Do(t.Context(), delivery.Subject{Destination: &dest}, ok)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := in.Do(ctx, delivery.Subject{Destination: &dest}, ok); err == nil {
		t.Error("a cancelled wait called")
	}
	// The defaults: the budget of delivery.interactive_budget and a real sleep.
	in.Sleep, in.Budget = nil, 0
	in.Clocks.Real = clock.NewManual(real0)
	done := make(chan error, 1)
	go func() {
		_, err := in.Do(ctx, delivery.Subject{Destination: &dest}, ok)
		done <- err
	}()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("a real sleep after the context ended = %v", err)
	}
	if !delivery.SleepReal(t.Context(), time.Millisecond) || delivery.SleepReal(ctx, time.Hour) {
		t.Error("real sleep")
	}
}

// TestInteractiveBudgetEndsInPoll: when the context ends while the limiters are polled at the end of the budget, the
// database answers with an error of its own, such as the i/o timeout of a connection whose deadline the context set;
// the call is still the end of the context, which a Destination test records as limited, not a failure of Muster.
func TestInteractiveBudgetEndsInPoll(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 60
	dest := delivery.Destination{ID: destMM, PublicID: "DSAAAAAAAAAA11", Type: delivery.TypeMattermost}
	in := e.interactive()
	ok := delivery.ReadOp(func(context.Context, delivery.Call) delivery.Outcome {
		return delivery.Outcome{Kind: delivery.OutcomeOK}
	})
	if _, err := in.Do(t.Context(), delivery.Subject{Destination: &dest}, ok); err != nil {
		t.Fatal(err)
	}
	ioTimeout := errors.New("write failed: write tcp 127.0.0.1:1->127.0.0.1:55432: i/o timeout")
	ctx, cancel := context.WithCancelCause(t.Context())
	in.Sleep = func(_ context.Context, d time.Duration) bool {
		e.business.Advance(d)
		e.real.Advance(d)
		cancel(context.DeadlineExceeded)
		e.begin.err = ioTimeout
		return true
	}
	called := false
	_, err := in.Do(ctx, delivery.Subject{Destination: &dest}, delivery.ReadOp(func(context.Context,
		delivery.Call) delivery.Outcome {
		called = true
		return delivery.Outcome{}
	}))
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ioTimeout) || called {
		t.Fatalf("a poll after the context ended = %v, called %v", err, called)
	}
	e.begin.err = nil
	// The budget of a Destination test is a deadline: its end in a poll is the class limited.
	expired, stop := context.WithDeadline(t.Context(), real0)
	defer stop()
	in.Sleep = func(_ context.Context, d time.Duration) bool {
		e.business.Advance(d)
		e.real.Advance(d)
		e.begin.err = ioTimeout
		return true
	}
	out, err := in.Do(expired, delivery.Subject{Destination: &dest}, ok)
	if st, serr := delivery.Step("event", out, err, 0); serr != nil || st.ErrorClass != delivery.ClassLimited {
		t.Errorf("a test whose budget ended in a poll = %+v, %v", st, serr)
	}
}

// TestInteractiveAdapterOps: a send, an edit, a Thread reply and a Destination check on the interactive path each take
// a token and call the adapter in the interactive client class.
func TestInteractiveAdapterOps(t *testing.T) {
	e := newEnv(t)
	conn := int64(connID)
	dest := delivery.Destination{ID: destMM, PublicID: "DSAAAAAAAAAA11", Type: delivery.TypeMattermost,
		Connection: &conn}
	in := e.interactive()
	m := delivery.Message{Language: "en"}
	for _, op := range []delivery.Op{delivery.PublishOp(e.rec, m), delivery.UpdateOp(e.rec, "m1", m),
		delivery.ReplyOp(e.rec, delivery.Root{MessageID: "m1"}, m), delivery.CheckOp(e.rec)} {
		if out, err := in.Do(t.Context(), delivery.Subject{Destination: &dest}, op); err != nil ||
			out.Kind != delivery.OutcomeOK {
			t.Fatalf("op = %+v, %v", out, err)
		}
	}
	calls := e.rec.Calls()
	want := []string{deliverytest.MethodPublish, deliverytest.MethodUpdate, deliverytest.MethodReply,
		deliverytest.MethodCheck}
	if len(calls) != len(want) {
		t.Fatalf("calls %+v", calls)
	}
	for i, c := range calls {
		if c.Method != want[i] || c.Class != "interactive" || c.Destination.PublicID != dest.PublicID {
			t.Errorf("call %d = %+v", i, c)
		}
	}
	if calls[1].MessageID != "m1" || calls[2].MessageID != "m1" {
		t.Errorf("the edit and the reply name m1: %+v %+v", calls[1], calls[2])
	}
	w := &delivery.WebhookCall{Event: "alerts_added"}
	if _, err := in.Do(t.Context(), delivery.Subject{Destination: &dest}, delivery.WebhookOp(delivery.PublishOp(e.rec,
		m), w)); err != nil || e.rec.Calls()[4].Webhook != w {
		t.Errorf("a webhook op %v %+v", err, e.rec.Calls())
	}
}

// TestInteractiveNoLimiter is C-13.FR-14: the check of a draft of a new Connection has no limiter; with NoLimiter the
// call is made at once in the interactive client class, takes no token even when every bucket is empty, and a
// RetryAfter it answers is returned as is and holds no bucket. NoLimiter with a Destination or a Connection is refused
// without a call, and the zero Subject stays an error.
func TestInteractiveNoLimiter(t *testing.T) {
	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 60
	conn := int64(connID)
	dest := delivery.Destination{ID: destMM, PublicID: "DSAAAAAAAAAA11", Type: delivery.TypeMattermost,
		Connection: &conn}
	in := e.interactive()
	ok := delivery.ReadOp(func(context.Context, delivery.Call) delivery.Outcome {
		return delivery.Outcome{Kind: delivery.OutcomeOK}
	})
	if _, err := in.Do(t.Context(), delivery.Subject{Destination: &dest}, ok); err != nil {
		t.Fatal(err)
	}
	before := map[string]int{}
	for _, name := range []string{"EnsureBuckets", "TakeTokens", "HoldBucket"} {
		before[name] = e.db.calls[name]
	}
	businessAt, realAt := e.business.Now(), e.real.Now()
	calls := 0
	out, err := in.Do(t.Context(), delivery.Subject{NoLimiter: true}, delivery.ReadOp(
		func(_ context.Context, c delivery.Call) delivery.Outcome {
			calls++
			if c.Class != "interactive" || c.Destination != (delivery.Destination{}) {
				t.Errorf("call %+v", c)
			}
			return delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: 30 * time.Second,
				Scope: delivery.ScopeConnection}
		}))
	if err != nil || calls != 1 || out.Kind != delivery.OutcomeRetryAfter || out.RetryAfter != 30*time.Second {
		t.Fatalf("no limiter = %+v, %v after %d calls", out, err, calls)
	}
	for name, n := range before {
		if e.db.calls[name] != n {
			t.Errorf("%s ran %d times without a limiter", name, e.db.calls[name]-n)
		}
	}
	if !e.business.Now().Equal(businessAt) || !e.real.Now().Equal(realAt) {
		t.Error("a call without a limiter waited")
	}
	if b := e.db.buckets[bucketKey{"connection", connID}]; b != nil && b.refilled.After(business0) {
		t.Errorf("a call without a limiter held the connection bucket %+v", b)
	}
	e.db.fail["TakeTokens"] = errBoom
	if _, err := in.Do(t.Context(), delivery.Subject{NoLimiter: true}, ok); err != nil {
		t.Errorf("a call without a limiter read the limiters: %v", err)
	}
	delete(e.db.fail, "TakeTokens")
	for name, s := range map[string]delivery.Subject{
		"destination": {NoLimiter: true, Destination: &dest},
		"connection":  {NoLimiter: true, Connection: &conn},
		"zero":        {},
	} {
		called := false
		if _, err := in.Do(t.Context(), s, delivery.ReadOp(func(context.Context, delivery.Call) delivery.Outcome {
			called = true
			return delivery.Outcome{Kind: delivery.OutcomeOK}
		})); err == nil || called {
			t.Errorf("%s: err %v, called %v", name, err, called)
		}
	}
}

// notifyGateway is a Notification gateway that records the calls of Notify.
type notifyGateway struct {
	calls []delivery.Call
	sent  []delivery.Notification
}

func (g *notifyGateway) Notify(_ context.Context, c delivery.Call, n delivery.Notification) delivery.Outcome {
	g.calls, g.sent = append(g.calls, c), append(g.sent, n)
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "n1"}
}

// TestInteractiveNotify is C-30.FR-3 and C-30.FR-4 on the interactive path: NotifyOp, limited by the gateway's
// Connection, takes a token of the Connection's bucket and calls Notify in the interactive client class with its key;
// once the Connection's tokens are taken, the next notification is a *LimitedError and calls nothing.
func TestInteractiveNotify(t *testing.T) {
	e := newEnv(t)
	e.db.connLimits[connID] = [2]int64{1, 60}
	conn := int64(connID)
	in := e.interactive()
	g := &notifyGateway{}
	n := delivery.Notification{Connection: conn, Contact: "+10000000001", Text: "code 123456", Language: "en"}
	out, err := in.Do(t.Context(), delivery.Subject{Connection: &conn}, delivery.NotifyOp(g, "code-1", n))
	if err != nil || out.Kind != delivery.OutcomeOK || out.MessageID != "n1" || len(g.calls) != 1 ||
		g.calls[0].Class != "interactive" || g.calls[0].Key != "code-1" || g.sent[0] != n {
		t.Fatalf("notify = %+v, %v, calls %+v", out, err, g.calls)
	}
	if b := e.db.buckets[bucketKey{"connection", connID}]; b == nil || b.tokens >= 1 {
		t.Errorf("the connection bucket %+v", b)
	}
	_, err = in.Do(t.Context(), delivery.Subject{Connection: &conn}, delivery.NotifyOp(g, "code-2", n))
	var limited *delivery.LimitedError
	if !errors.As(err, &limited) || len(g.calls) != 1 {
		t.Errorf("a notification without a token = %v, calls %d", err, len(g.calls))
	}
}

type recordingEditor struct {
	published, updated, removed int
	removal                     delivery.EditorRemoval
	id                          string
	root                        delivery.EditorRoot
	reply                       delivery.EditorReply
	answer                      delivery.Outcome
}

func (r *recordingEditor) PublishEditorRoot(_ context.Context, root delivery.EditorRoot) delivery.Outcome {
	r.published++
	r.root = root
	return r.answer
}

func (r *recordingEditor) UpdateEditorRoot(_ context.Context, id string, root delivery.EditorRoot) delivery.Outcome {
	r.updated++
	r.root, r.id = root, id
	return r.answer
}

func (r *recordingEditor) PublishEditorReply(_ context.Context, reply delivery.EditorReply) delivery.Outcome {
	r.published++
	r.reply = reply
	return r.answer
}

func (r *recordingEditor) UpdateEditorReply(_ context.Context, id string, reply delivery.EditorReply) delivery.Outcome {
	r.updated++
	r.reply, r.id = reply, id
	return r.answer
}

func (r *recordingEditor) RemoveEditorMessage(_ context.Context, address delivery.EditorRemoval) delivery.Outcome {
	r.removed++
	r.removal = address
	return r.answer
}

func interactiveDraft() delivery.EditorRoot {
	return delivery.EditorRoot{ChatID: "chat", BotID: "bot", Key: "operation", Message: messages.Message{
		Kind: messages.KindRoot, Blocks: []messages.ProfileBlock{{Header: &messages.HeaderBlock{Text: "Draft"}}},
		Buttons: []messages.Button{{Label: "First", ActionID: "signed1", KeyID: "key"}, {Label: "Second", ActionID: "signed2", KeyID: "key"}},
	}}
}

func TestInteractiveEditorRoot(t *testing.T) {
	for _, tc := range []struct {
		name, editID string
		answer       delivery.Outcome
		want         delivery.OutcomeKind
	}{
		{"publish", "", delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "new", ThreadRef: "thread"}, delivery.OutcomeOK},
		{"edit", "old", delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "old"}, delivery.OutcomeOK},
		{"no ID", "", delivery.Outcome{Kind: delivery.OutcomeOK}, delivery.OutcomeUnknown},
		{"changed ID", "old", delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "other"}, delivery.OutcomeUnknown},
		{"no response", "", delivery.Outcome{Kind: delivery.OutcomeFatal, Unanswered: true}, delivery.OutcomeUnknown},
		{"transient", "", delivery.Outcome{Kind: delivery.OutcomeTransient}, delivery.OutcomeUnknown},
		{"before HTTP", "", delivery.Outcome{Kind: delivery.OutcomeTransient, NotSent: true}, delivery.OutcomeTransient},
		{"markup", "", delivery.Outcome{Kind: delivery.OutcomeMarkupRejected}, delivery.OutcomeMarkupRejected},
		{"gone", "old", delivery.Outcome{Kind: delivery.OutcomeGone}, delivery.OutcomeGone},
		{"window", "old", delivery.Outcome{Kind: delivery.OutcomeEditWindowClosed}, delivery.OutcomeEditWindowClosed},
		{"hold", "old", delivery.Outcome{Kind: delivery.OutcomeRetryAfter, Scope: delivery.ScopeDestination,
			RetryAfter: 5 * time.Second}, delivery.OutcomeRetryAfter},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.breakDest(destMM, "offline")
			before := *e.db.dests[destMM]
			subject := delivery.Subject{Destination: &delivery.Destination{ID: destMM, Type: delivery.TypeMattermost}}
			draft := interactiveDraft()
			r := &recordingEditor{answer: tc.answer}
			r.answer.Error, r.answer.MessageURL = "provider echo", "private"
			if tc.answer.Kind != delivery.OutcomeOK {
				r.answer.MessageID, r.answer.ThreadRef = "unconfirmed", "unconfirmed"
			}
			op := delivery.PublishEditorRootOp(r, draft)
			if tc.editID != "" {
				op = delivery.UpdateEditorRootOp(r, tc.editID, draft)
			}
			got, err := e.interactive().Do(t.Context(), subject, op)
			want := tc.answer
			want.Kind = tc.want
			if tc.want != delivery.OutcomeOK {
				want.MessageID, want.ThreadRef = "", ""
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("outcome %+v, %v, want %+v", got, err, want)
			}
			if r.published+r.updated != 1 || (r.updated == 1) != (tc.editID != "") || r.id != tc.editID ||
				r.root.ChatID != draft.ChatID || r.root.BotID != draft.BotID || r.root.Key != draft.Key {
				t.Fatalf("unexpected writes %+v", r)
			}
			buttons := r.root.Message.Buttons
			if len(buttons) != 2 || buttons[0].ActionID != "preview-0" || buttons[1].ActionID != "preview-1" ||
				buttons[0].KeyID != "" || buttons[1].KeyID != "" || !reflect.DeepEqual(draft, interactiveDraft()) {
				t.Fatalf("buttons %+v, original %+v", buttons, draft.Message.Buttons)
			}
			if !reflect.DeepEqual(before, *e.db.dests[destMM]) || len(e.db.deliveries)+len(e.db.replies)+len(e.db.events) != 0 ||
				len(e.rec.Calls()) != 0 || e.db.calls["TakeTokens"] != 1 {
				t.Fatal("editor changed Broken, reached production delivery or bypassed the limiter")
			}
			if tc.want == delivery.OutcomeRetryAfter {
				if b := e.db.buckets[bucketKey{"destination", destMM}]; b == nil || !b.refilled.Equal(business0.Add(want.RetryAfter)) {
					t.Fatalf("missing interactive hold: %+v", b)
				}
			}
		})
	}
}

func TestInteractiveEditorRefusals(t *testing.T) {
	r := &recordingEditor{answer: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "root"}}
	draft := interactiveDraft()
	missingChat, reply, empty, noTitle := draft, draft, draft, draft
	missingChat.ChatID = ""
	reply.Message.Kind = messages.KindReply
	empty.Message.Blocks = nil
	noTitle.Message.Blocks = []messages.ProfileBlock{{Kind: "summary"}}
	for _, op := range []delivery.Op{
		delivery.PublishEditorRootOp(r, missingChat), delivery.UpdateEditorRootOp(r, "", draft),
		delivery.PublishEditorRootOp(r, reply), delivery.PublishEditorRootOp(r, empty), delivery.UpdateEditorRootOp(r, "root", noTitle),
	} {
		out, err := new(delivery.Interactive).Do(t.Context(), delivery.Subject{NoLimiter: true}, op)
		if err != nil || !out.NotSent || out.Kind != delivery.OutcomeFatal || r.published+r.updated != 0 {
			t.Fatalf("invalid request %+v, %v, writes %+v", out, err, r)
		}
	}

	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 12
	path := e.interactive()
	subject := delivery.Subject{Destination: &delivery.Destination{ID: destMM, Type: delivery.TypeMattermost}}
	guard := delivery.ProfileTest{Check: func(context.Context) error { return errBoom }}
	if _, err := guard.Guard(path).Do(t.Context(), subject, delivery.PublishEditorRootOp(r, draft)); !errors.Is(err, errBoom) {
		t.Fatalf("guard: %v", err)
	}
	_, err := path.Do(t.Context(), subject, delivery.UpdateEditorRootOp(r, "root", draft))
	var limited *delivery.LimitedError
	if !errors.As(err, &limited) || r.published+r.updated != 0 {
		t.Fatalf("expected no writes on denied or limited operations: %v, %+v", err, r)
	}
}

func interactiveReply() delivery.EditorReply {
	r := delivery.EditorReply{EditorRoot: interactiveDraft(), ParentID: "parent", ThreadRef: "prior"}
	r.Message.Kind, r.Message.Blocks = messages.KindReply, nil
	r.Message.Lines = []string{"test reminder"}
	messages.StructureThread(&r.Message, "reminder")
	return r
}

func TestInteractiveEditorReply(t *testing.T) {
	for _, tc := range []struct {
		name, editID, discussion, message, thread string
		want                                      delivery.OutcomeKind
	}{
		{"create", "", "", "sent", "next", delivery.OutcomeOK},
		{"edit", "sent", "", "sent", "prior", delivery.OutcomeOK},
		{"local ID in two chats", "parent", "group", "parent", "prior", delivery.OutcomeOK},
		{"missing reply", "", "", "", "prior", delivery.OutcomeUnknown},
		{"missing Thread", "", "", "sent", "", delivery.OutcomeUnknown},
		{"unexpected parent", "", "", "parent", "prior", delivery.OutcomeUnknown},
		{"discussion copy", "", "group", "prior", "prior", delivery.OutcomeUnknown},
		{"different reply", "sent", "", "other", "prior", delivery.OutcomeUnknown},
		{"moved reply", "sent", "", "sent", "next", delivery.OutcomeUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.breakDest(destMM, "offline")
			before := *e.db.dests[destMM]
			subject := delivery.Subject{Destination: &delivery.Destination{ID: destMM, Type: delivery.TypeMattermost}}
			draft := interactiveReply()
			draft.DiscussionChatID = tc.discussion
			r := &recordingEditor{answer: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: tc.message,
				ThreadRef: tc.thread, Error: "private", MessageURL: "private"}}
			op := delivery.PublishEditorReplyOp(r, draft)
			if tc.editID != "" {
				op = delivery.UpdateEditorReplyOp(r, tc.editID, draft)
			}
			got, err := e.interactive().Do(t.Context(), subject, op)
			want := delivery.Outcome{Kind: tc.want}
			if tc.want == delivery.OutcomeOK {
				want.MessageID, want.ThreadRef = tc.message, tc.thread
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, %v, want %+v", got, err, want)
			}
			if r.published+r.updated != 1 || (r.updated == 1) != (tc.editID != "") || r.id != tc.editID ||
				r.root.ChatID != "" || r.reply.ParentID != draft.ParentID || r.reply.ThreadRef != draft.ThreadRef ||
				r.reply.DiscussionChatID != tc.discussion || r.reply.Key != draft.Key {
				t.Fatalf("unexpected write %+v", r)
			}
			buttons := r.reply.Message.Buttons
			if len(buttons) != 2 || buttons[0].ActionID != "preview-0" || buttons[1].ActionID != "preview-1" ||
				buttons[0].KeyID != "" || buttons[1].KeyID != "" || !reflect.DeepEqual(draft.Message, interactiveReply().Message) {
				t.Fatalf("buttons %+v, original %+v", buttons, draft.Message.Buttons)
			}
			if !reflect.DeepEqual(before, *e.db.dests[destMM]) || len(e.db.deliveries)+len(e.db.replies)+len(e.db.events) != 0 ||
				len(e.rec.Calls()) != 0 || e.db.calls["TakeTokens"] != 1 {
				t.Fatal("editor changed Broken, reached production delivery or bypassed the limiter")
			}
		})
	}
}

func TestInteractiveEditorReplyRefusals(t *testing.T) {
	r := &recordingEditor{}
	draft := interactiveReply()
	missingParent, missingThread, root, empty, other := draft, draft, draft, draft, interactiveReply()
	missingParent.ParentID, missingThread.ThreadRef = "", ""
	root.Message, empty.Message.Blocks = interactiveDraft().Message, nil
	other.Message.Blocks[0].Source = "unknown_event"
	discussion := draft
	discussion.DiscussionChatID = "group"
	for _, op := range []delivery.Op{
		delivery.PublishEditorReplyOp(r, missingParent), delivery.UpdateEditorReplyOp(r, "id", missingThread),
		delivery.UpdateEditorReplyOp(r, "", draft), delivery.PublishEditorReplyOp(r, root),
		delivery.UpdateEditorReplyOp(r, draft.ParentID, draft), delivery.UpdateEditorReplyOp(r, draft.ThreadRef, discussion),
		delivery.PublishEditorReplyOp(r, empty), delivery.PublishEditorReplyOp(r, other),
	} {
		out, err := new(delivery.Interactive).Do(t.Context(), delivery.Subject{NoLimiter: true}, op)
		if err != nil || !out.NotSent || out.Kind != delivery.OutcomeFatal || r.published+r.updated != 0 {
			t.Fatalf("invalid request %+v, %v, writes %+v", out, err, r)
		}
	}
	e := newEnv(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 12
	path := e.interactive()
	subject := delivery.Subject{Destination: &delivery.Destination{ID: destMM, Type: delivery.TypeMattermost}}
	guard := delivery.ProfileTest{Check: func(context.Context) error { return errBoom }}
	if _, err := guard.Guard(path).Do(t.Context(), subject, delivery.PublishEditorReplyOp(r, draft)); !errors.Is(err, errBoom) {
		t.Fatalf("guard: %v", err)
	}
	_, err := path.Do(t.Context(), subject, delivery.UpdateEditorReplyOp(r, "id", draft))
	var limited *delivery.LimitedError
	if !errors.As(err, &limited) || r.published+r.updated != 0 {
		t.Fatalf("unexpected calls after refusal or hold: %v, %+v", err, r)
	}
}

func TestInteractiveEditorRemoval(t *testing.T) {
	root := delivery.EditorRemoval{ChatID: "channel", BotID: "bot", MessageID: "1"}
	reply := root
	reply.ParentID, reply.ThreadRef = "2", "thread"
	copyAddress := root
	copyAddress.ParentID, copyAddress.ThreadRef, copyAddress.DiscussionChatID, copyAddress.DiscussionCopy = "1", "1", "group", true
	comment := copyAddress
	comment.ThreadRef, comment.DiscussionCopy = "2", false
	for _, a := range []delivery.EditorRemoval{root, reply, copyAddress, comment} {
		e := newEnv(t)
		e.breakDest(destMM, "offline")
		before := *e.db.dests[destMM]
		subject := delivery.Subject{Destination: &delivery.Destination{ID: destMM, Type: delivery.TypeMattermost}}
		r := &recordingEditor{answer: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: a.MessageID,
			Error: "private", ThreadRef: "private", MessageURL: "private"}}
		got, err := e.interactive().Do(t.Context(), subject, delivery.RemoveEditorMessageOp(r, a))
		if err != nil || got.Kind != delivery.OutcomeOK || got.MessageID != a.MessageID ||
			got.Error != "" || got.ThreadRef != "" || got.MessageURL != "" ||
			r.removal != a || r.removed != 1 || r.published+r.updated != 0 || e.db.calls["TakeTokens"] != 1 ||
			!reflect.DeepEqual(before, *e.db.dests[destMM]) || len(e.db.deliveries)+len(e.db.replies)+len(e.db.events) != 0 {
			t.Fatalf("removing %+v: %+v, %v, calls %+v", a, got, err, r)
		}
	}
	r := &recordingEditor{answer: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "different"}}
	path, subject := new(delivery.Interactive), delivery.Subject{NoLimiter: true}
	for _, a := range []delivery.EditorRemoval{
		{}, {ChatID: "chat", MessageID: "1"}, {ChatID: "chat", BotID: "bot"},
		{ChatID: "chat", BotID: "bot", MessageID: "1", ThreadRef: "2"},
		{ChatID: "chat", BotID: "bot", MessageID: "1", ParentID: "2"},
		{ChatID: "chat", BotID: "bot", MessageID: "1", ParentID: "1", ThreadRef: "thread"},
		{ChatID: "chat", BotID: "bot", MessageID: "1", ParentID: "2", ThreadRef: "2", DiscussionCopy: true},
		{ChatID: "chat", BotID: "bot", MessageID: "1", ParentID: "2", ThreadRef: "3", DiscussionChatID: "group", DiscussionCopy: true},
		{ChatID: "chat", BotID: "bot", MessageID: "1", ParentID: "2", ThreadRef: "1", DiscussionChatID: "group"},
		{ChatID: "chat", BotID: "bot", MessageID: "1", ParentID: "2", ThreadRef: "3", DiscussionChatID: "chat"},
	} {
		out, err := path.Do(t.Context(), subject, delivery.RemoveEditorMessageOp(r, a))
		if err != nil || out.Kind != delivery.OutcomeFatal || !out.NotSent || r.removed != 0 {
			t.Fatalf("invalid removal %+v: %+v, %v", a, out, err)
		}
	}
	op := delivery.RemoveEditorMessageOp(r, root)
	guard := delivery.ProfileTest{Check: func(context.Context) error { return errBoom }}
	if _, err := guard.Guard(path).Do(t.Context(), subject, op); !errors.Is(err, errBoom) || r.removed != 0 {
		t.Fatalf("guard: %v, calls %d", err, r.removed)
	}
	if got, err := path.Do(t.Context(), subject, op); err != nil || got.Kind != delivery.OutcomeUnknown || got.MessageID != "" || r.removed != 1 {
		t.Fatalf("wrong confirmation: %+v, %v", got, err)
	}
}
