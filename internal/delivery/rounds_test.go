// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/delivery/deliverytest"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/slack"
)

// The fixtures of the round tests: the Mattermost Destination 13 of Connection 6, alone on Route 2, and the outgoing
// webhook 12 in the events mode, alone on Route 3.
const (
	destOther  = 13
	connOther  = 6
	routeOther = 2
	routeHook  = 3
)

// annotatedEvent, the second event of an Alert Group, changes its Root message and makes no Thread reply.
func annotatedEvent() groups.Recorded {
	return groups.Recorded{Seq: 2, Event: groups.EventAnnotationsChanged, Loudness: groups.Quiet}
}

// groupOn is the Alert Group i of Route route, not Urgent.
func groupOn(e *env, route int64, i int, title string) *groups.Group {
	gid := groupID + 9000 + int64(i)
	if e.db.groups[gid] == nil {
		e.db.groups[gid] = &fakeGroup{id: gid, publicID: fmt.Sprintf("AG%012d", 9000+i), number: 9000 + int64(i),
			status: "firing", route: route, created: e.business.Now()}
	}
	e.db.groups[gid].title = title
	return &groups.Group{ID: gid, PublicID: e.db.groups[gid].publicID, Number: 9000 + int64(i), RouteID: route,
		Title: title, Status: groups.StatusFiring}
}

// roundEnv is the events env with Route 1 on the Mattermost Destination 11 alone, the Destination 13 alone on Route 2
// and the outgoing webhook 12 in the events mode alone on Route 3, no Storm on any of them and every limiter wide.
func roundEnv(t *testing.T, batch int32) *eventsEnv {
	t.Helper()
	e := newEventsEnv(t, nil)
	e.w.Batch = batch
	conn := int64(connOther)
	e.db.dests[destOther] = &fakeDest{id: destOther, publicID: "DSAAAAAAAAAA13", name: "other",
		typ: delivery.TypeMattermost, connection: &conn, health: "healthy", limit: 600, per: 60}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 100_000, 1
	e.db.dests[destWH].limit, e.db.dests[destWH].per = 100_000, 1
	r := e.db.routes[routeID]
	r.threshold = 1_000_000
	e.db.routes[routeID] = r
	r.publicID = "RTAAAAAAAAAAA2"
	e.db.routes[routeOther] = r
	r.publicID = "RTAAAAAAAAAAA3"
	e.db.routes[routeHook] = r
	e.db.routeDests[routeID] = []int64{destMM}
	e.db.routeDests[routeOther] = []int64{destOther}
	e.db.routeDests[routeHook] = []int64{destWH}
	return e
}

// backlog is a roundEnv with n published Alert Groups on Route 1 whose Root messages in Destination 11 each wait for
// an edit that Alerts made, not a configuration edit, and Destination 11 at 5 calls a second, its bucket full; the
// Alert Groups "other" on Route 2 and "hook" on Route 3 are published and sent too.
func backlog(t *testing.T, n int, batch int32) (*eventsEnv, *groups.Group, *groups.Group) {
	t.Helper()
	e := roundEnv(t, batch)
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
	}
	other, hook := groupOn(e.env, routeOther, 1, "other"), groupOn(e.env, routeHook, 2, "hook")
	e.enqueue(t, other, groups.System, created())
	e.enqueue(t, hook, groups.System, created())
	for range 3 {
		e.round(t)
	}
	if p, s := e.rec.Count(deliverytest.MethodPublish), len(e.sender.calls); p != n+1 || s != 1 {
		t.Fatalf("%d publications and %d events, want %d and 1", p, s, n+1)
	}
	e.rec.Reset()
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "annotated"), groups.System, annotatedEvent())
	}
	for i, d := range e.db.deliveries[:n] {
		if d.state != "pending" || d.configOnly || d.urgent {
			t.Fatalf("delivery %d: %s, configuration only %v, urgent %v", i, d.state, d.configOnly, d.urgent)
		}
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 5, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	return e, other, hook
}

// takesBefore runs one round with the business clock moving 2 ms a token, as the fake environment of #540 measured,
// and returns how many tokens were taken before the token of the call that sent finds made; -1 when it was not made in
// the round. After the first most takes the clock stops, so that a round that would hold the call much longer ends.
func takesBefore(t *testing.T, e *eventsEnv, sent func() bool, most int) (before, takes int) {
	t.Helper()
	seen := -1
	var tick func()
	tick = func() {
		if seen < 0 && sent() {
			seen = takes
		}
		takes++
		if takes <= most {
			e.business.Advance(2 * time.Millisecond)
		}
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	if seen < 0 && sent() {
		seen = takes
	}
	if seen < 0 {
		return -1, takes
	}
	return seen - 1, takes
}

// TestReplyWithinOneBatchOfABacklog is C-11.FR-3 and FR-4 for #540: while 1000 edits of Root messages that Alerts
// made wait for the limiter of one Destination, a Thread reply due on another Destination is sent after the edits
// that got a token and at most one claimed batch of those refused: once the limiter refused one, the round skips the
// rest of that Destination's rows, untouched, for the next round. With a batch of one, the round alone decides the
// order.
func TestReplyWithinOneBatchOfABacklog(t *testing.T) {
	t.Run("Bridge profiles with a held Connection", func(t *testing.T) {
		const n = 1000
		e, other, _ := backlog(t, n, 1)
		f, _ := profileWindowBridge(t, e.w, connID)
		e.db.dests[destMM].typ = delivery.TypeBridge
		payload := profileWindowRoot("annotated")
		for _, d := range e.db.deliveries[:n] {
			d.payload = payload
		}
		until := e.business.Now().Add(7 * time.Second)
		e.db.buckets[bucketKey{"connection", connID}] = &fakeBucket{tokens: 1, refilled: until}
		e.enqueue(t, other, groups.System, alertsAdded(2, groups.StatusFiring, "fp-other"))
		e.round(t)
		if r := e.repliesTo(destOther); len(r) != 1 || r[0].state != "sent" || len(f.Requests()) != 0 {
			t.Fatalf("Thread reply %+v, Bridge requests %+v", r, f.Requests())
		}
		deferred := 0
		for _, d := range e.db.deliveries[:n] {
			if d.state != "pending" || d.owner != "" || d.attempts != 0 {
				t.Fatalf("unexpected edit %+v", d)
			}
			if d.next.After(e.business.Now()) {
				if !d.next.Equal(until.Add(delivery.TokenMargin)) {
					t.Fatalf("edit due %v, hold ends %v", d.next, until)
				}
				deferred++
			}
		}
		if deferred != 1 {
			t.Fatalf("rescheduled %d edits, want only the first batch", deferred)
		}
	})
	for _, batch := range []int32{0, 1} {
		t.Run(fmt.Sprintf("batch %d", batch), func(t *testing.T) {
			const n = 1000
			e, other, _ := backlog(t, n, batch)
			e.enqueue(t, other, groups.System, alertsAdded(2, groups.StatusFiring, "fp-other"))
			if r := e.repliesTo(destOther); len(r) != 1 || r[0].state != "pending" ||
				r[0].next.After(e.business.Now()) {
				t.Fatalf("the reply in Destination 13: %+v", r)
			}
			before, takes := takesBefore(t, e, func() bool { return len(e.replies()) > 0 }, 5000)
			b := int(e.w.Batch)
			if b == 0 {
				b = int(delivery.Batch)
			}
			// The edits that got a token go first, in order; of those refused, at most one claimed batch.
			calls := e.rec.Calls()
			sent := slices.IndexFunc(calls, func(c deliverytest.Call) bool {
				return c.Method == deliverytest.MethodReply
			})
			if before < 0 || before-sent > b {
				t.Fatalf("the Thread reply went out after %d takes of the edits, %d of them refused "+
					"(%d takes in the round), want at most %d refused", before, before-sent, takes, b)
			}
			// The 5 tokens of the bucket, at most one batch refused, and the reply.
			if takes > 5+b+1 {
				t.Errorf("%d takes in the round for %d edits and a reply", takes, n)
			}
			skipped := 0
			for _, d := range e.db.deliveries[:n] {
				if d.state == "pending" && d.owner == "" && !d.next.After(e.business.Now()) {
					skipped++
				}
			}
			if skipped < n-5-b {
				t.Errorf("%d edits skipped untouched, want at least %d", skipped, n-5-b)
			}
		})
	}
}

// TestEventWithinOneBatchOfABacklog is C-11.FR-3 and C-15.FR-2 for #540: while 1000 edits of Root messages that
// Alerts made wait for the limiter of one Destination, an event due for an outgoing webhook is sent after the edits
// that got a token and at most one claimed batch of those refused.
func TestEventWithinOneBatchOfABacklog(t *testing.T) {
	for _, batch := range []int32{0, 1} {
		t.Run(fmt.Sprintf("batch %d", batch), func(t *testing.T) {
			const n = 1000
			e, _, hook := backlog(t, n, batch)
			e.enqueue(t, hook, webUser, event(2, groups.EventAcknowledged, groups.VariantAny))
			before, takes := takesBefore(t, e, func() bool { return len(e.sender.calls) > 1 }, 5000)
			b := int(e.w.Batch)
			if b == 0 {
				b = int(delivery.Batch)
			}
			// The edits that got a token go first, in order (rank 3 before rank 5); of those refused, at most one
			// claimed batch.
			sent := e.rec.Count(deliverytest.MethodUpdate)
			if before < 0 || before-sent > b {
				t.Fatalf("the webhook event went out after %d takes of the edits, %d of them refused "+
					"(%d takes in the round), want at most %d refused", before, before-sent, takes, b)
			}
		})
	}
}

// TestLaterRanksOncePerRound is C-11.FR-3 for #540 with every limiter holding back, the business clock moving 50 ms a
// token: a row denied a token is due again within the round, but a round attempts each edit that Alerts made, each
// Thread reply and each webhook event due at its start at most once — and, once a Destination's limiter refused one,
// none of the rest of its rows — and ends; the next rounds send them all as the tokens come.
func TestLaterRanksOncePerRound(t *testing.T) {
	e := roundEnv(t, 0)
	e.db.routeDests[routeID] = []int64{destMM, destWH}
	const n = 50
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
	}
	e.drain(t)
	if p, s := e.rec.Count(deliverytest.MethodPublish), len(e.sender.calls); p != n || s != n {
		t.Fatalf("%d publications and %d events, want %d and %d", p, s, n, n)
	}
	e.rec.Reset()
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "annotated"), groups.System, annotatedEvent())
		e.enqueue(t, newGroup(e.env, i, "annotated"), groups.System,
			alertsAdded(3, groups.StatusFiring, fmt.Sprintf("fp%d", i)))
	}
	pending := func() (int, int, int) {
		var d, r, ev int
		for _, x := range e.db.deliveries {
			if x.state == "pending" {
				d++
			}
		}
		for _, x := range e.db.replies {
			if x.state == "pending" || x.state == "collecting" {
				r++
			}
		}
		for _, x := range e.db.webhookEvents {
			if x.state == "pending" {
				ev++
			}
		}
		return d, r, ev
	}
	if d, r, ev := pending(); d != n || r != n || ev != 2*n {
		t.Fatalf("%d edits, %d replies and %d events pending, want %d, %d and %d", d, r, ev, n, n, 2*n)
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 1
	e.db.dests[destWH].limit, e.db.dests[destWH].per = 1, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	leased := func() (int, int, int) {
		return e.db.calls["GetLeasedDelivery"], e.db.calls["GetLeasedReply"], e.db.calls["GetLeasedWebhookEvent"]
	}
	d0, r0, ev0 := leased()
	takes := 0
	var tick func()
	tick = func() {
		takes++
		e.business.Advance(50 * time.Millisecond)
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	d1, r1, ev1 := leased()
	if d1-d0 > n || r1-r0 > n || ev1-ev0 > 2*n || takes > 4*n {
		t.Fatalf("%d attempts of %d edits, %d of %d replies, %d of %d events, %d takes in one round", d1-d0, n, r1-r0, n,
			ev1-ev0, 2*n, takes)
	}
	for i := 0; ; i++ {
		if d, r, ev := pending(); d+r+ev == 0 {
			break
		}
		if i == 8*n {
			d, r, ev := pending()
			t.Fatalf("%d edits, %d replies and %d events left after %d rounds", d, r, ev, i)
		}
		e.business.Advance(time.Second + delivery.TokenMargin)
		e.round(t)
	}
	if u, r := e.rec.Count(deliverytest.MethodUpdate), len(e.replies()); u != n || r != n || len(e.sender.calls) != 3*n {
		t.Errorf("%d edits, %d replies, %d events; want %d, %d, %d", u, r, len(e.sender.calls), n, n, 3*n)
	}
}

// TestConfigurationEditsLastBeyondOneBatch is C-11.FR-3 beyond one batch: ranks 3, 4 and 5 go in order, each until a
// claim comes back short, and the configuration edits that are not Urgent start only after them, so every edit that
// Alerts made goes before every Thread reply and every reply before every configuration edit, though there are more of
// each than one batch.
func TestConfigurationEditsLastBeyondOneBatch(t *testing.T) {
	e := roundEnv(t, 0)
	const n = 25
	for i := range 2 * n {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
	}
	e.round(t)
	if p := e.rec.Count(deliverytest.MethodPublish); p != 2*n {
		t.Fatalf("%d of %d published", p, 2*n)
	}
	e.rec.Reset()
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "annotated"), groups.System, annotatedEvent())
		e.enqueue(t, newGroup(e.env, i, "annotated"), groups.System,
			alertsAdded(3, groups.StatusFiring, fmt.Sprintf("fp%d", i)))
	}
	for i := n; i < 2*n; i++ {
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: newGroup(e.env, i, "renamed"),
			Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	e.round(t)
	calls := e.rec.Calls()
	firstConfiguration := slices.IndexFunc(calls, func(c deliverytest.Call) bool {
		return c.Method == deliverytest.MethodUpdate && strings.Contains(textOf(c), "renamed")
	})
	var last, lastEdit int
	firstReply := slices.IndexFunc(calls, func(c deliverytest.Call) bool {
		return c.Method == deliverytest.MethodReply
	})
	for i, c := range calls {
		if c.Method == deliverytest.MethodReply || strings.Contains(textOf(c), "annotated") {
			last = i
		}
		if c.Method == deliverytest.MethodUpdate && strings.Contains(textOf(c), "annotated") {
			lastEdit = i
		}
	}
	if firstReply < 0 || lastEdit > firstReply {
		t.Errorf("the last edit that Alerts made at %d, the first Thread reply at %d", lastEdit, firstReply)
	}
	if len(calls) != 3*n || firstConfiguration < 0 || last > firstConfiguration {
		t.Fatalf("%d calls, the first configuration edit at %d, the last edit of Alerts or reply at %d", len(calls),
			firstConfiguration, last)
	}
}

// TestUrgentPublicationDuringEvents is C-11.FR-3 and C-15.FR-2: an Urgent Publication that comes due while 200 events
// of an outgoing webhook are sent goes out within one batch of them.
func TestUrgentPublicationDuringEvents(t *testing.T) {
	e := roundEnv(t, 0)
	e.db.routeDests[routeID] = []int64{destWH}
	e.db.routeDests[routeOther] = []int64{destMM}
	const n = 200
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
	}
	takes, injected, published := 0, -1, -1
	var tick func()
	tick = func() {
		takes++
		e.business.Advance(10 * time.Millisecond)
		if published < 0 && e.rec.Count(deliverytest.MethodPublish) > 0 {
			published = len(e.sender.calls)
		}
		if takes == 25 {
			injected = len(e.sender.calls)
			g := groupOn(e.env, routeOther, 1, "urgent")
			g.Urgent, e.db.groups[g.ID].urgent = true, true
			e.enqueue(t, g, groups.System, created())
		}
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	if published < 0 && e.rec.Count(deliverytest.MethodPublish) > 0 {
		published = len(e.sender.calls)
	}
	if injected < 0 || published < 0 {
		t.Fatalf("the Urgent Publication did not go out in the round (injected after %d of %d events)", injected,
			len(e.sender.calls))
	}
	if published-injected > int(delivery.Batch) {
		t.Fatalf("the Urgent Publication went out after %d events", published-injected)
	}
	if s := len(e.sender.calls); s != n {
		t.Errorf("%d events in the round, want %d", s, n)
	}
}

// TestUrgentAfterAShortBatch is C-11.FR-3: the round goes back to the Urgent ranks after every batch of ranks 3 to 6
// that claimed a row, a short one included. An Urgent Publication that comes due during a batch of one edit that
// Alerts made goes out before the full batch of Thread replies that follows it.
func TestUrgentAfterAShortBatch(t *testing.T) {
	e := roundEnv(t, 0)
	const n = 15
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
	}
	e.round(t)
	if p := e.rec.Count(deliverytest.MethodPublish); p != n {
		t.Fatalf("%d of %d published", p, n)
	}
	e.rec.Reset()
	e.enqueue(t, newGroup(e.env, 0, "annotated"), groups.System, annotatedEvent())
	for i := 1; i < n; i++ {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System,
			alertsAdded(2, groups.StatusFiring, fmt.Sprintf("fp%d", i)))
	}
	e.db.before["TakeTokens"] = func() {
		g := newGroupOf(e.env, n, "urgent", true)
		e.enqueue(t, g, groups.System, created())
	}
	e.round(t)
	calls := e.rec.Calls()
	urgent := slices.IndexFunc(calls, func(c deliverytest.Call) bool {
		return c.Method == deliverytest.MethodPublish && strings.Contains(textOf(c), "urgent")
	})
	reply := slices.IndexFunc(calls, func(c deliverytest.Call) bool { return c.Method == deliverytest.MethodReply })
	var order []string
	for _, c := range calls[:min(len(calls), 4)] {
		order = append(order, c.Method+" "+strings.Fields(textOf(c))[0])
	}
	if len(calls) == 0 || !strings.Contains(textOf(calls[0]), "annotated") || urgent != 1 || reply != 2 {
		t.Fatalf("the Urgent Publication at %d and the first reply at %d; first calls %q", urgent, reply, order)
	}
}

// TestUrgentOnARefusedDestination is C-11.FR-3: an Urgent Publication that comes due during a long pass of
// configuration edits of another Destination, in a Destination whose limiter refused an edit earlier in the round,
// goes out within one claimed batch once that limiter has a token again: the round leaves the Destination out of the
// claims of the work that is not Urgent until the next round, and out of the Urgent claims only until its token is
// due.
func TestUrgentOnARefusedDestination(t *testing.T) {
	e := roundEnv(t, 0)
	e.db.dests[destOther].limit, e.db.dests[destOther].per = 100_000, 1
	const n, m = 30, 200
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
	}
	for i := range m {
		e.enqueue(t, groupOn(e.env, routeOther, i, "g"), groups.System, created())
	}
	e.round(t)
	if p := e.rec.Count(deliverytest.MethodPublish); p != n+m {
		t.Fatalf("%d of %d published", p, n+m)
	}
	e.rec.Reset()
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "annotated"), groups.System, annotatedEvent())
	}
	for i := range m {
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: groupOn(e.env, routeOther, i, "renamed"),
			Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 5, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	takes, injected := 0, -1
	var tick func()
	tick = func() {
		takes++
		e.business.Advance(10 * time.Millisecond)
		if takes == 60 {
			injected = len(e.rec.Calls())
			e.enqueue(t, newGroupOf(e.env, n, "urgent", true), groups.System, created())
		}
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	calls := e.rec.Calls()
	at := slices.IndexFunc(calls, func(c deliverytest.Call) bool {
		return c.Method == deliverytest.MethodPublish && strings.Contains(textOf(c), "urgent")
	})
	if injected < 0 || at < 0 || at-injected > int(delivery.Batch) {
		t.Fatalf("takes %d, injected at call %d, the Urgent Publication at call %d of %d", takes, injected, at,
			len(calls))
	}
	// The edits that Alerts made in Destination 11 still wait: none of them took a token after the refusal.
	if u := slices.IndexFunc(calls[injected:], func(c deliverytest.Call) bool {
		return c.Destination.ID == destMM && strings.Contains(textOf(c), "annotated")
	}); u >= 0 {
		t.Errorf("an edit that Alerts made in Destination 11 went at call %d after the refusal", injected+u)
	}
}

// urgentBacklog is a roundEnv with n published Urgent Alert Groups on Route 1 whose Root messages in Destination 11
// each wait for an edit — one that Alerts made, or one that configuration alone made — and Destination 11 at limit
// calls a second, its bucket full; on Route 2, the Root messages of the Urgent Alert Group "bu" and of "bn", which is
// not Urgent, in Destination 13 each wait for an edit that Alerts made, due after those of Destination 11 — "bn" only
// with later, so that without it no work comes after the Urgent ranks. The worker works a second Organization after
// the first.
func urgentBacklog(t *testing.T, n int, limit int64, configuration, later bool) *eventsEnv {
	t.Helper()
	e := roundEnv(t, 0)
	e.w.Organizations = func(context.Context) ([]int64, error) { return []int64{orgID, orgID + 1}, nil }
	for i := range n {
		e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
	}
	bu, bn := groupOn(e.env, routeOther, 1, "bu"), groupOn(e.env, routeOther, 2, "bn")
	bu.Urgent, e.db.groups[bu.ID].urgent = true, true
	e.enqueue(t, bu, groups.System, created())
	b := 1
	if later {
		e.enqueue(t, bn, groups.System, created())
		b++
	}
	for range 3 {
		e.round(t)
	}
	if p := e.rec.Count(deliverytest.MethodPublish); p != n+b {
		t.Fatalf("%d of %d published", p, n+b)
	}
	e.rec.Reset()
	for i := range n {
		g := newGroupOf(e.env, i, "edit", true)
		if !configuration {
			e.enqueue(t, g, groups.System, annotatedEvent())
			continue
		}
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
			Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	e.business.Advance(time.Millisecond)
	bu, bn = groupOn(e.env, routeOther, 1, "buedit"), groupOn(e.env, routeOther, 2, "bnedit")
	bu.Urgent = true
	e.enqueue(t, bu, groups.System, annotatedEvent())
	if later {
		e.enqueue(t, bn, groups.System, annotatedEvent())
	}
	for _, d := range e.db.deliveries {
		if d.state != "pending" || d.dest == destMM && (!d.urgent || d.configOnly != configuration) {
			t.Fatalf("delivery %d of Destination %d: %s, urgent %v, configuration only %v", d.id, d.dest, d.state,
				d.urgent, d.configOnly)
		}
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = limit, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	return e
}

// TestUrgentBacklogOnOneDestination is C-11.FR-3 for #546, with the business clock moving 2 ms a token: while 300
// Urgent edits — that Alerts made, or that configuration alone made, after a key rotation for one — wait for the
// limiter of one Mattermost Destination, each edit due in another Destination goes after the calls before it and, in
// this scenario, where no other Urgent work comes after the backlog, at most two claimed batches of refused takes: one
// of the visit's bounded claims and one of its batch of rank 1 due now (each further batch due now that finds the token
// due would add one); and the round of the first Organization ends having attempted each of its rows at most once, so
// that the next Organization's turn comes. At 100 calls a second the limiter has a token again after almost every
// batch: a round that claims the Urgent ranks due now attempts the backlog again and again.
func TestUrgentBacklogOnOneDestination(t *testing.T) {
	for _, c := range []struct {
		limit         int64
		configuration bool
	}{{5, false}, {5, true}, {100, false}, {100, true}} {
		t.Run(fmt.Sprintf("%d a second, configuration %v", c.limit, c.configuration), func(t *testing.T) {
			const n = 300
			e := urgentBacklog(t, n, c.limit, c.configuration, true)
			titles := []string{"buedit", "bnedit"}
			takes, turn, leased := 0, -1, -1
			seen := map[string]int{}
			sent := func(title string) int {
				return slices.IndexFunc(e.rec.Calls(), func(c deliverytest.Call) bool {
					return c.Destination.ID == destOther && strings.Contains(textOf(c), title)
				})
			}
			var tick, next func()
			tick = func() {
				for _, title := range titles {
					if _, ok := seen[title]; !ok && sent(title) >= 0 {
						seen[title] = takes - 1
					}
				}
				takes++
				e.business.Advance(2 * time.Millisecond)
				e.db.before["TakeTokens"] = tick
			}
			// The first read of the next due time ends the reconcile of the first Organization.
			leased0 := e.db.calls["GetLeasedDelivery"]
			next = func() {
				if turn < 0 {
					turn, leased = takes, e.db.calls["GetLeasedDelivery"]-leased0
				}
				e.db.before["NextDeliveryWork"] = next
			}
			e.db.before["TakeTokens"], e.db.before["NextDeliveryWork"] = tick, next
			e.round(t)
			delete(e.db.before, "TakeTokens")
			delete(e.db.before, "NextDeliveryWork")
			if turn < 0 {
				t.Fatal("the reconcile of the first Organization did not end")
			}
			if leased > n+len(titles) {
				t.Errorf("the next Organization's turn after %d takes and %d attempts of %d edits, want at most %d "+
					"attempts", turn, leased, n+len(titles), n+len(titles))
			}
			for _, title := range titles {
				before, ok := seen[title]
				at := sent(title)
				if !ok || before > turn {
					t.Fatalf("the edit %s did not go out before the next Organization's turn (sent after %d takes, "+
						"the turn after %d)", title, before, turn)
				}
				if before-at > 2*int(delivery.Batch) {
					t.Errorf("the edit %s went out after %d calls and %d refused takes, want at most %d refused",
						title, at, before-at, 2*delivery.Batch)
				}
			}
		})
	}
}

// TestUrgentPublicationDuringUrgentWork is C-11.FR-3 for #546, with the business clock moving 2 ms a token: an Urgent
// Publication that comes due during the Urgent ranks of a round goes out in the round within one claimed batch, whether
// or not work that is not Urgent follows them: during the refused backlog of 300 Urgent edits of one Destination;
// during 300 Urgent edits that Alerts made that have their tokens, right after them, as each rank goes oldest first;
// during 300 Urgent configuration edits that have their tokens, within one batch of them. So do 15 Urgent Publications
// that come due during a drain, more than one batch, with nothing after them, the last within one batch of the first
// ten, and 25 that come due during a batch of the configuration edits, all before the next batch of them: the drain
// after it claims what is due when it starts.
func TestUrgentPublicationDuringUrgentWork(t *testing.T) {
	for _, c := range []struct {
		name                 string
		limit                int64
		configuration, later bool
		at, pubs             int
	}{{"refused edits", 5, false, true, 3, 1}, {"edits", 100_000, false, true, 25, 1},
		{"configuration edits", 100_000, true, true, 25, 1}, {"refused edits, nothing after", 5, false, false, 3, 1},
		{"edits, nothing after", 100_000, false, false, 25, 1},
		{"edits, nothing after, 15 Publications", 100_000, false, false, 25, 15},
		{"configuration edits, 25 Publications", 100_000, true, true, 25, 25}} {
		t.Run(c.name, func(t *testing.T) {
			const n = 300
			e := urgentBacklog(t, n, c.limit, c.configuration, c.later)
			// One Organization: the fake database does not keep them apart.
			e.w.Organizations = func(context.Context) ([]int64, error) { return []int64{orgID}, nil }
			takes, injected := 0, -1
			var tick func()
			tick = func() {
				takes++
				e.business.Advance(2 * time.Millisecond)
				if takes == c.at {
					injected = len(e.rec.Calls())
					for k := range c.pubs {
						g := groupOn(e.env, routeOther, 3+k, "urgent")
						g.Urgent, e.db.groups[g.ID].urgent = true, true
						e.enqueue(t, g, groups.System, created())
					}
				}
				e.db.before["TakeTokens"] = tick
			}
			e.db.before["TakeTokens"] = tick
			e.round(t)
			delete(e.db.before, "TakeTokens")
			calls := e.rec.Calls()
			at, sent := -1, 0
			for i, c := range calls {
				if c.Method == deliverytest.MethodPublish && strings.Contains(textOf(c), "urgent") {
					at, sent = i, sent+1
				}
			}
			if injected < 0 || sent < c.pubs {
				t.Fatalf("%d of %d Urgent Publications went out in the round (injected after %d of %d calls)", sent,
					c.pubs, injected, len(calls))
			}
			// The Urgent edits that Alerts made in Destination 11, due before it, go first.
			after := injected
			if c.limit > 5 && !c.configuration {
				for i, c := range calls {
					if c.Destination.ID == destMM {
						after = i
					}
				}
				if after > at {
					t.Fatalf("the Urgent Publication at call %d, before an edit due before it at %d", at, after)
				}
			}
			if at-after > int(delivery.Batch)+c.pubs-1 {
				t.Fatalf("the Urgent Publication at call %d, injected after %d calls, the last call before it it "+
					"waits for at %d", at, injected, after)
			}
		})
	}
}

// TestUrgentOnASpentDestinationDuringAVisit is C-11.FR-3 for #546, with the business clock moving 10 ms a token: during
// one long visit of the Urgent ranks — 30 Urgent configuration edits in Destination 11 at 5 calls a second, then 200 in
// Destination 13, whose limiter has room — Destination 11's limiter refuses an edit and the visit's bounded claims skip
// it; an Urgent Publication that then comes due in Destination 11 goes out within one claimed batch once its limiter
// has a token again, and the remaining configuration edits of Destination 11 take no token in the visit.
func TestUrgentOnASpentDestinationDuringAVisit(t *testing.T) {
	e := roundEnv(t, 0)
	e.db.dests[destOther].limit, e.db.dests[destOther].per = 100_000, 1
	const n, m = 30, 200
	for i := range n {
		e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
	}
	others := make([]*groups.Group, m)
	for i := range m {
		others[i] = groupOn(e.env, routeOther, i, "g")
		others[i].Urgent, e.db.groups[others[i].ID].urgent = true, true
		e.enqueue(t, others[i], groups.System, created())
	}
	e.round(t)
	if p := e.rec.Count(deliverytest.MethodPublish); p != n+m {
		t.Fatalf("%d of %d published", p, n+m)
	}
	e.rec.Reset()
	rerender := func(g *groups.Group) {
		g.Title = "renamed"
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
			Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range n {
		rerender(newGroupOf(e.env, i, "renamed", true))
	}
	e.business.Advance(time.Millisecond)
	for _, g := range others {
		rerender(g)
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 5, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	takes := 0
	var injected time.Time
	var tick func()
	tick = func() {
		takes++
		e.business.Advance(10 * time.Millisecond)
		if takes == 30 {
			injected = e.business.Now()
			e.enqueue(t, newGroupOf(e.env, n, "urgent", true), groups.System, created())
		}
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	calls := e.rec.Calls()
	at := slices.IndexFunc(calls, func(c deliverytest.Call) bool {
		return c.Method == deliverytest.MethodPublish && strings.Contains(textOf(c), "urgent")
	})
	edits := 0
	for _, c := range calls {
		if c.Destination.ID == destMM && c.Method == deliverytest.MethodUpdate {
			edits++
		}
	}
	if injected.IsZero() || at < 0 {
		t.Fatalf("the Urgent Publication did not go out in the round (%d calls, %d edits in Destination 11)",
			len(calls), edits)
	}
	// Destination 11 has a token again 200 ms after its bucket ran dry, before the injection: the Publication waits
	// for at most the rest of the claimed batch in flight.
	waited := slices.IndexFunc(calls, func(c deliverytest.Call) bool { return !c.At.Before(injected) })
	t.Logf("the Urgent Publication at call %d of %d, %d calls after it came due; %d edits in Destination 11", at,
		len(calls), at-waited, edits)
	if at-waited > int(delivery.Batch) {
		t.Errorf("the Urgent Publication at call %d, %d calls after it came due", at, at-waited)
	}
	if edits > 5 {
		t.Errorf("%d configuration edits in Destination 11 in the round, want the 5 of its bucket", edits)
	}
}

// TestUrgentConfigurationEditsInLaterVisits is C-11.FR-3 for #546, with the business clock moving 2 ms a token: 300
// Urgent configuration edits wait in Destination 11 at 100 calls a second, and 50 Publications that are not Urgent in
// Destination 13, whose limiter has room. Destination 11's limiter refuses an edit in the first visit of the Urgent
// ranks, which skips it for the rest of the visit; each later visit, after a batch of the Publications, claims its
// edits again once its token is due, so some of its edits go after the first Publication, and a refusal in a later
// visit skips it again for the rest of that visit, so each visit makes at most one claimed batch of refused takes
// there.
func TestUrgentConfigurationEditsInLaterVisits(t *testing.T) {
	e := roundEnv(t, 0)
	e.db.dests[destOther].limit, e.db.dests[destOther].per = 100_000, 1
	const n, m = 300, 50
	for i := range n {
		e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
	}
	e.round(t)
	e.rec.Reset()
	for i := range n {
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: newGroupOf(e.env, i, "renamed", true),
			Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range m {
		e.enqueue(t, groupOn(e.env, routeOther, i, "p"), groups.System, created())
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 100, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	takes := 0
	var tick func()
	tick = func() {
		takes++
		e.business.Advance(2 * time.Millisecond)
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	edits, published, last := 0, 0, -1
	for i, c := range e.rec.Calls() {
		switch {
		case c.Destination.ID == destMM && c.Method == deliverytest.MethodUpdate:
			edits++
			if published > 0 {
				last = i
			}
		case c.Method == deliverytest.MethodPublish:
			published++
		}
	}
	refused := takes - len(e.rec.Calls())
	t.Logf("%d configuration edits in Destination 11 and %d Publications in the round, the last edit at call %d; %d "+
		"refused takes", edits, published, last, refused)
	if published != m || last < 0 {
		t.Errorf("%d configuration edits in Destination 11, none after the first Publication, and %d of %d "+
			"Publications in the round; want some edits in the later visits", edits, published, m)
	}
	// A visit at the start and one after each of the 5 full batches of Publications: the bounded claims of each make
	// at most one claimed batch of refused takes in Destination 11, which has no work for the batches due now.
	if visits := 1 + m/int(delivery.Batch); refused > visits*int(delivery.Batch) {
		t.Errorf("%d refused takes in the round, want at most %d, one claimed batch in each of the %d visits", refused,
			visits*int(delivery.Batch), visits)
	}
}

// TestUrgentPublicationDuringAShortConfigurationBatch is C-11.FR-3 for #546: an Urgent Publication that comes due
// during a short batch of 5 Urgent configuration edits, with nothing after it, goes out in the round: the visit claims
// one more batch of rank 1 due now after a short batch of rank 2 that claimed a row.
func TestUrgentPublicationDuringAShortConfigurationBatch(t *testing.T) {
	e := roundEnv(t, 0)
	e.db.dests[destOther].limit, e.db.dests[destOther].per = 100_000, 1
	const n = 5
	others := make([]*groups.Group, n)
	for i := range n {
		others[i] = groupOn(e.env, routeOther, i, "g")
		others[i].Urgent, e.db.groups[others[i].ID].urgent = true, true
		e.enqueue(t, others[i], groups.System, created())
	}
	e.round(t)
	e.rec.Reset()
	for _, g := range others {
		g.Title = "renamed"
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
			Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	e.db.before["TakeTokens"] = func() {
		e.enqueue(t, newGroupOf(e.env, 0, "urgent", true), groups.System, created())
	}
	e.round(t)
	calls := e.rec.Calls()
	at := slices.IndexFunc(calls, func(c deliverytest.Call) bool {
		return c.Method == deliverytest.MethodPublish && strings.Contains(textOf(c), "urgent")
	})
	if at != n {
		t.Fatalf("the Urgent Publication at call %d of %d, want %d, right after the configuration edits", at,
			len(calls), n)
	}
}

// runRounds runs rounds as Run does, the business clock moving 2 ms a token and, after each round, by the wait it
// returns, at least MinWait, until done says so or after most rounds; it returns the rounds it ran. With woken, each
// round comes MinWait after the last, as when the NOTIFY of other work wakes the worker.
func runRounds(t *testing.T, e *eventsEnv, woken bool, most int, done func() bool) int {
	t.Helper()
	var tick func()
	tick = func() {
		e.business.Advance(2 * time.Millisecond)
		e.db.before["TakeTokens"] = tick
	}
	defer delete(e.db.before, "TakeTokens")
	for r := range most {
		if done() {
			return r
		}
		e.db.before["TakeTokens"] = tick
		next := e.round(t)
		if woken {
			next = 0
		}
		e.business.Advance(max(next, delivery.MinWait))
	}
	return most
}

// callsOn is the sequence of the calls to Destination dest whose text has one of the marks, each written as its
// letter.
func callsOn(e *eventsEnv, dest int64, marks map[string]string) string {
	var b strings.Builder
	for _, c := range e.rec.Calls() {
		if c.Destination.ID != dest {
			continue
		}
		for mark, letter := range marks {
			if strings.Contains(textOf(c), mark) {
				b.WriteString(letter)
			}
		}
	}
	return b.String()
}

// TestUrgentEditsBeforeConfigurationEditsAcrossRounds is C-11.FR-3 for #554: 8 Urgent edits that Alerts made and,
// due after them, 500 configuration edits that are not Urgent wait in Destination 11 at 1 call a second, and the
// worker waits between rounds as Run does. Every Urgent edit goes out before any configuration edit: a refused
// Destination is left out of every claim until its token's time plus TokenMargin, when the refused Urgent edits are
// due again, also in the rounds that follow the refusal, whether the worker sleeps until then or the NOTIFY of other
// work wakes it every MinWait.
func TestUrgentEditsBeforeConfigurationEditsAcrossRounds(t *testing.T) {
	for _, woken := range []bool{false, true} {
		t.Run(fmt.Sprintf("woken %v", woken), func(t *testing.T) {
			e := roundEnv(t, 0)
			const u, m = 8, 500
			for i := range u {
				e.enqueue(t, newGroupOf(e.env, i, "u", true), groups.System, created())
			}
			for i := range m {
				e.enqueue(t, newGroupOf(e.env, 100+i, "n", false), groups.System, created())
			}
			for range 3 {
				e.round(t)
			}
			e.rec.Reset()
			for i := range u {
				e.enqueue(t, newGroupOf(e.env, i, "uedit", true), groups.System, annotatedEvent())
			}
			e.business.Advance(time.Millisecond)
			for i := range m {
				if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: newGroupOf(e.env, 100+i, "cfg",
					false), Actor: groups.System, Configuration: true}); err != nil {
					t.Fatal(err)
				}
			}
			e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 1
			e.db.buckets = map[bucketKey]*fakeBucket{}
			marks := map[string]string{"uedit": "U", "cfg": "c"}
			rounds := runRounds(t, e, woken, 6000, func() bool {
				return strings.Count(callsOn(e, destMM, marks), "U") == u
			})
			if s := callsOn(e, destMM, marks); !strings.HasPrefix(s, strings.Repeat("U", u)) {
				t.Fatalf("after %d rounds, the first configuration edit at call %d and the last Urgent edit at call "+
					"%d of %d in Destination 11, want the %d Urgent edits first", rounds, strings.Index(s, "c"),
					strings.LastIndex(s, "U"), len(s), u)
			}
		})
	}
}

// TestUrgentEditsBeforeUrgentConfigurationEditsInARound is C-11.FR-3 for #554 within one round: 8 Urgent edits that
// Alerts made and 50 Urgent configuration edits wait in Destination 11 at 5 calls a second, and 300 edits that are not
// Urgent in Destination 13, whose limiter has room, make the round visit the Urgent ranks many times. A configuration
// edit never takes a token that Destination 11 gets back ahead of the Urgent edits refused earlier in the round, and
// across the rounds every Urgent edit goes first.
func TestUrgentEditsBeforeUrgentConfigurationEditsInARound(t *testing.T) {
	e := roundEnv(t, 0)
	e.db.dests[destOther].limit, e.db.dests[destOther].per = 100_000, 1
	const u, c, m = 8, 50, 300
	for i := range u + c {
		e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
	}
	for i := range m {
		e.enqueue(t, groupOn(e.env, routeOther, i, "g"), groups.System, created())
	}
	for range 3 {
		e.round(t)
	}
	e.rec.Reset()
	for i := range c {
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: newGroupOf(e.env, u+i, "cfg", true),
			Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	e.business.Advance(time.Millisecond)
	for i := range u {
		e.enqueue(t, newGroupOf(e.env, i, "uedit", true), groups.System, annotatedEvent())
	}
	for i := range m {
		e.enqueue(t, groupOn(e.env, routeOther, i, "nedit"), groups.System, annotatedEvent())
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 5, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	marks := map[string]string{"uedit": "U", "cfg": "c"}
	runRounds(t, e, false, 1, func() bool { return false })
	first := callsOn(e, destMM, marks)
	if n := e.rec.Count(deliverytest.MethodUpdate) - len(first); n != m {
		t.Fatalf("%d edits in Destination 13 in the round, want %d", n, m)
	}
	if i := strings.Index(first, "c"); i >= 0 && strings.Count(first, "U") < u {
		t.Fatalf("calls in Destination 11 in the round %q: a configuration edit at call %d, ahead of a refused "+
			"Urgent edit", first, i)
	}
	runRounds(t, e, true, 200, func() bool { return strings.Count(callsOn(e, destMM, marks), "U") == u })
	if s := callsOn(e, destMM, marks); !strings.HasPrefix(s, strings.Repeat("U", u)) {
		t.Fatalf("calls in Destination 11 %q, want the %d Urgent edits first", s, u)
	}
}

// TestConnectionRefusalSkipsItsDestinations is C-11.FR-3 for #547: Destinations 11 and 14 share Connection 5, whose
// limiter allows 5 calls a second while theirs have room; 8 Urgent edits wait in Destination 11, 50 edits that are
// not Urgent and 25 Thread replies in Destination 14, due after 100 edits in Destination 13, which keep the round going
// until the Connection has a token again. Once the Connection refused an Urgent edit, the round leaves every
// Destination of the Connection out of the claims of the work that is not Urgent, so Destination 14 takes no token in
// the round, and across the rounds the Urgent edits go first.
func TestConnectionRefusalSkipsItsDestinations(t *testing.T) {
	e := roundEnv(t, 0)
	const dest14, route14 = 14, 4
	conn := int64(connID)
	e.db.dests[dest14] = &fakeDest{id: dest14, publicID: "DSAAAAAAAAAA14", name: "ops-2", typ: delivery.TypeMattermost,
		connection: &conn, health: "healthy", limit: 100_000, per: 1}
	e.db.dests[destOther].limit, e.db.dests[destOther].per = 100_000, 1
	r := e.db.routes[routeID]
	r.publicID = "RTAAAAAAAAAAA4"
	e.db.routes[route14] = r
	e.db.routeDests[route14] = []int64{dest14}
	const u, m, n = 8, 50, 100
	for i := range u {
		e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
	}
	for i := range n {
		e.enqueue(t, groupOn(e.env, routeOther, i, "g"), groups.System, created())
	}
	for i := range m {
		e.enqueue(t, groupOn(e.env, route14, 500+i, "g"), groups.System, created())
	}
	for range 3 {
		e.round(t)
	}
	if p := e.rec.Count(deliverytest.MethodPublish); p != u+m+n {
		t.Fatalf("%d of %d published", p, u+m+n)
	}
	e.rec.Reset()
	for i := range u {
		e.enqueue(t, newGroupOf(e.env, i, "uedit", true), groups.System, annotatedEvent())
	}
	for i := range n {
		e.enqueue(t, groupOn(e.env, routeOther, i, "nedit"), groups.System, annotatedEvent())
	}
	e.business.Advance(time.Millisecond)
	for i := range m {
		ev := annotatedEvent()
		if i%2 == 1 {
			ev = alertsAdded(2, groups.StatusFiring, fmt.Sprintf("fp-%d", i))
		}
		e.enqueue(t, groupOn(e.env, route14, 500+i, "cedit"), groups.System, ev)
	}
	if r := e.repliesTo(dest14); len(r) != m/2 {
		t.Fatalf("%d Thread replies in Destination 14, want %d", len(r), m/2)
	}
	e.db.connLimits[connID] = [2]int64{5, 1}
	e.db.buckets = map[bucketKey]*fakeBucket{}
	takes := 0
	var tick func()
	tick = func() {
		takes++
		e.business.Advance(2 * time.Millisecond)
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	on11, on14 := callsOn(e, destMM, map[string]string{"uedit": "U"}), 0
	for _, c := range e.rec.Calls() {
		if c.Destination.ID == dest14 {
			on14++
		}
	}
	if sent := len(e.rec.Calls()); on14 != 0 || takes-sent > 2*int(delivery.Batch) {
		t.Fatalf("%d edits in Destination 11 and %d calls in Destination 14 in the round, %d refused takes; want none "+
			"in Destination 14 and at most two claimed batches refused", len(on11), on14, takes-sent)
	}
	runRounds(t, e, true, 200, func() bool {
		return strings.Count(callsOn(e, destMM, map[string]string{"uedit": "U"}), "U") == u
	})
	var order strings.Builder
	for _, c := range e.rec.Calls() {
		switch {
		case c.Destination.ID == destMM && strings.Contains(textOf(c), "uedit"):
			order.WriteString("U")
		case c.Destination.ID == dest14:
			order.WriteString("c")
		}
	}
	if s := order.String(); !strings.HasPrefix(s, strings.Repeat("U", u)) {
		t.Fatalf("the calls through Connection 5 %q, want the %d Urgent edits first", s, u)
	}
}

// TestMemoKeepsTheLatestDueTime is C-11.FR-3 for #554: the memo keeps the latest due time of the tokens a limiter
// refused, not the first. Destination 11 allows 1 call a second; of 4 Urgent edits, the first takes the token, the
// second is refused, the clock then moves 1.5 s, the third takes the token that came back and the fourth is refused
// again, its token due 1 s later. The batch of rank 1 due now leaves Destination 11 alone until then, though the second
// edit is due again already, and the worker waits for that token, though 3 edits that are not Urgent wait there
// untouched.
func TestMemoKeepsTheLatestDueTime(t *testing.T) {
	e := roundEnv(t, 0)
	const u, m = 4, 3
	for i := range u {
		e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
	}
	for i := range m {
		e.enqueue(t, newGroupOf(e.env, 100+i, "g", false), groups.System, created())
	}
	e.round(t)
	e.rec.Reset()
	for i := range u {
		e.enqueue(t, newGroupOf(e.env, i, "uedit", true), groups.System, annotatedEvent())
	}
	for i := range m {
		e.enqueue(t, newGroupOf(e.env, 100+i, "nedit", false), groups.System, annotatedEvent())
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	takes := 0
	var tick func()
	tick = func() {
		takes++
		if takes == 2 {
			e.business.Advance(1500 * time.Millisecond)
		}
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	next := e.round(t)
	delete(e.db.before, "TakeTokens")
	if sent := len(e.rec.Calls()); takes != u || sent != 2 {
		t.Errorf("%d takes and %d calls in the round, want %d and 2: a refused edit was claimed again before the "+
			"latest refused token was due", takes, sent, u)
	}
	if want := time.Second; next != want {
		t.Errorf("the worker waits %v, want %v, until the latest due time of the refused tokens", next, want)
	}
}

// TestWaitForARefusedToken is C-11.FR-3 for #547: when every due row waits for a limiter that refused a take, the
// worker sleeps until that token's time instead of repeating rounds every MinWait, and a wake — the NOTIFY of new work —
// still runs a round at once, which delivers the new work on another Destination and leaves the refused one alone. The
// round at the token, where the batches of rank 1 due now could take it, leaves the edits that are not Urgent alone
// until the token's time plus TokenMargin, when they are due again; one more round then sends one. Destination 11
// allows 10 calls a minute, as a Telegram chat does, and 30 edits wait there.
func TestWaitForARefusedToken(t *testing.T) {
	e := roundEnv(t, 0)
	e.db.dests[destOther].limit, e.db.dests[destOther].per = 100_000, 1
	const n = 30
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
	}
	e.round(t)
	e.rec.Reset()
	for i := range n {
		e.enqueue(t, newGroup(e.env, i, "edit"), groups.System, annotatedEvent())
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 10, 60
	e.db.buckets = map[bucketKey]*fakeBucket{}
	interval := 6 * time.Second
	var waits []time.Duration
	var takes []int
	ctx, cancel := context.WithCancel(t.Context())
	e.w.Wait = func(_ context.Context, d time.Duration, wake <-chan struct{}) {
		waits = append(waits, d)
		takes = append(takes, e.db.calls["TakeTokens"])
		switch len(waits) {
		case 1:
			e.enqueue(t, groupOn(e.env, routeOther, 1, "woken"), groups.System, created())
			e.w.Wake()
			<-wake
		case 2, 3:
			e.business.Advance(d)
		case 4:
			cancel()
		}
	}
	e.w.Run(ctx)
	if len(waits) != 4 {
		t.Fatalf("waits %v", waits)
	}
	if waits[0] != interval || waits[1] != interval || waits[2] != delivery.TokenMargin {
		t.Errorf("waits %v, want %v twice, until the refused token's time, also after a wake, then %v", waits,
			interval, delivery.TokenMargin)
	}
	if woken := callsOn(e, destOther, map[string]string{"woken": "w"}); woken != "w" {
		t.Errorf("the Publication in Destination 13 that woke the worker: %q", woken)
	}
	// The wake and the round at the token took no token in Destination 11; the round after the margin makes one call
	// there and one claimed batch of refused takes, and the worker sleeps until the next token.
	if takes[1]-takes[0] != 1 || takes[2] != takes[1] || takes[3]-takes[2] != int(delivery.Batch) {
		t.Errorf("takes %v: want 1 in the woken round, none at the token and %d after the margin", takes,
			delivery.Batch)
	}
	if edits := e.rec.Count(deliverytest.MethodUpdate); edits != 11 {
		t.Errorf("%d edits in Destination 11, want the 10 of its bucket and 1 after the token", edits)
	}
	if waits[3] <= interval-2*delivery.TokenMargin || waits[3] > interval {
		t.Errorf("the wait after the token %v, want about %v", waits[3], interval)
	}
}

// TestWaitForTheEarliestRefusedToken is C-11.FR-3 for #547: with the limiters of Destinations 11 and 13 refusing, at
// 1 call a second and 1 call in 3 seconds, the worker sleeps until the earlier token's time.
func TestWaitForTheEarliestRefusedToken(t *testing.T) {
	e := roundEnv(t, 0)
	for i := range 2 {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
		e.enqueue(t, groupOn(e.env, routeOther, i, "g"), groups.System, created())
	}
	e.round(t)
	for i := range 2 {
		e.enqueue(t, newGroup(e.env, i, "edit"), groups.System, annotatedEvent())
		e.enqueue(t, groupOn(e.env, routeOther, i, "edit"), groups.System, annotatedEvent())
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 1
	e.db.dests[destOther].limit, e.db.dests[destOther].per = 1, 3
	e.db.buckets = map[bucketKey]*fakeBucket{}
	if next, want := e.round(t), time.Second; next != want {
		t.Errorf("the worker waits %v, want %v", next, want)
	}
}

// TestUrgentPublicationOnARefusedDestinationAtItsToken is C-11.FR-3 for #554: Destination 11 refused an Urgent edit
// that Alerts made, which is due again at the token's time plus TokenMargin; an Urgent Publication there that comes
// due before the token goes out once the token is due, ahead of the refused edit, which is due later, while 200 Urgent
// configuration edits in Destination 13 keep the round going.
func TestUrgentPublicationOnARefusedDestinationAtItsToken(t *testing.T) {
	e := roundEnv(t, 0)
	e.db.dests[destOther].limit, e.db.dests[destOther].per = 100_000, 1
	const n, m = 6, 200
	for i := range n {
		e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
	}
	others := make([]*groups.Group, m)
	for i := range m {
		others[i] = groupOn(e.env, routeOther, i, "g")
		others[i].Urgent, e.db.groups[others[i].ID].urgent = true, true
		e.enqueue(t, others[i], groups.System, created())
	}
	e.round(t)
	e.rec.Reset()
	for i := range n {
		e.enqueue(t, newGroupOf(e.env, i, "annotated", true), groups.System, annotatedEvent())
	}
	e.business.Advance(time.Millisecond)
	for _, g := range others {
		g.Title = "renamed"
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System,
			Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 5, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	takes := 0
	var injected time.Time
	var tick func()
	tick = func() {
		takes++
		e.business.Advance(10 * time.Millisecond)
		if takes == 15 {
			injected = e.business.Now()
			e.enqueue(t, newGroupOf(e.env, n, "urgent", true), groups.System, created())
		}
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	calls := e.rec.Calls()
	at := slices.IndexFunc(calls, func(c deliverytest.Call) bool {
		return c.Method == deliverytest.MethodPublish && strings.Contains(textOf(c), "urgent")
	})
	last := slices.IndexFunc(calls, func(c deliverytest.Call) bool {
		return c.Destination.ID == destMM && c.Method == deliverytest.MethodUpdate && !c.At.Before(injected)
	})
	if injected.IsZero() || at < 0 {
		t.Fatalf("the Urgent Publication did not go out in the round (%d calls)", len(calls))
	}
	// The bucket runs dry at the 5th take and refuses the 6th; its token is due after the injection, and the refused
	// edit TokenMargin later.
	t.Logf("the Urgent Publication at call %d of %d, %v after it came due; the refused edit at call %d", at, len(calls),
		calls[at].At.Sub(injected), last)
	if !calls[at].At.Before(injected.Add(delivery.TokenMargin)) {
		t.Errorf("the Urgent Publication went %v after it came due, want it at the token, before %v",
			calls[at].At.Sub(injected), delivery.TokenMargin)
	}
	if last >= 0 && last < at {
		t.Errorf("the refused edit at call %d went before the Urgent Publication at call %d", last, at)
	}
}

// TestRefusalOfBothLimiters is C-11.FR-3 for #547: when both Destination 11's limiter and its Connection's refuse a
// take, the round leaves Destination 11, with an edit that is not Urgent, and every other Destination of the
// Connection alone; the worker wakes for the Connection's token, which Destination 14 takes TokenMargin later, while
// Destination 11 waits for its own.
func TestRefusalOfBothLimiters(t *testing.T) {
	e := roundEnv(t, 0)
	const dest14, route14 = 14, 4
	conn := int64(connID)
	e.db.dests[dest14] = &fakeDest{id: dest14, publicID: "DSAAAAAAAAAA14", name: "ops-2", typ: delivery.TypeMattermost,
		connection: &conn, health: "healthy", limit: 100_000, per: 1}
	r := e.db.routes[routeID]
	r.publicID = "RTAAAAAAAAAAA4"
	e.db.routes[route14] = r
	e.db.routeDests[route14] = []int64{dest14}
	for i := range 2 {
		e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
	}
	e.enqueue(t, newGroupOf(e.env, 2, "g", false), groups.System, created())
	e.enqueue(t, groupOn(e.env, route14, 500, "g"), groups.System, created())
	e.round(t)
	e.rec.Reset()
	for i := range 2 {
		e.enqueue(t, newGroupOf(e.env, i, "uedit", true), groups.System, annotatedEvent())
	}
	e.enqueue(t, newGroupOf(e.env, 2, "nedit", false), groups.System, annotatedEvent())
	e.enqueue(t, groupOn(e.env, route14, 500, "cedit"), groups.System, annotatedEvent())
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 2
	e.db.connLimits[connID] = [2]int64{1, 1}
	e.db.buckets = map[bucketKey]*fakeBucket{}
	takes := e.db.calls["TakeTokens"]
	next := e.round(t)
	if takes, sent := e.db.calls["TakeTokens"]-takes, len(e.rec.Calls()); takes != 2 || sent != 1 {
		t.Errorf("%d takes and %d calls in the round, want 2 and 1: Destination 14 left alone", takes, sent)
	}
	// The Connection's token comes first: at its time the work that is not Urgent still leaves the Connection alone,
	// TokenMargin later Destination 14 takes it, and Destination 11 waits for its own token as well.
	steps := []struct {
		wait  time.Duration
		takes int
		calls string
	}{{time.Second, 0, ""}, {delivery.TokenMargin, 1, "c"}, {800 * time.Millisecond, 0, "c"}}
	for i, step := range steps {
		if next != step.wait {
			t.Fatalf("step %d: the worker waits %v, want %v", i, next, step.wait)
		}
		e.business.Advance(next)
		takes = e.db.calls["TakeTokens"]
		next = e.round(t)
		if s := callsOn(e, dest14, map[string]string{"cedit": "c"}); s != step.calls ||
			e.db.calls["TakeTokens"]-takes != step.takes {
			t.Errorf("step %d: calls in Destination 14 %q after %d takes, want %q after %d", i, s,
				e.db.calls["TakeTokens"]-takes, step.calls, step.takes)
		}
	}
}

// TestLimitRaisedAfterARefusal is C-11.FR-3 for #554: a limit raised after a refusal ends the wait of the Urgent
// claims. Destination 11 at 1 call a minute refuses the second of three edits that are not Urgent; its limit is then
// raised to 100 a second, which keeps the state of its bucket, and 1 s later a Publication comes due there. The round
// reads the bucket again by the current limit, and an Urgent Publication goes out in it. One that is not Urgent waits
// for the refused edits, which are due again at the refused token's time plus TokenMargin, and goes then, ahead of
// them, as it is due earlier.
func TestLimitRaisedAfterARefusal(t *testing.T) {
	for _, urgent := range []bool{true, false} {
		t.Run(fmt.Sprintf("urgent %v", urgent), func(t *testing.T) {
			e := roundEnv(t, 0)
			for i := range 3 {
				e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
			}
			e.round(t)
			e.rec.Reset()
			for i := range 3 {
				e.enqueue(t, newGroup(e.env, i, "edit"), groups.System, annotatedEvent())
			}
			e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 60
			e.db.buckets = map[bucketKey]*fakeBucket{}
			refused := e.business.Now()
			if next := e.round(t); len(e.rec.Calls()) != 1 || next != delivery.MaxWait {
				t.Fatalf("%d calls in the first round and a wait of %v, want 1 and %v", len(e.rec.Calls()), next,
					delivery.MaxWait)
			}
			e.db.dests[destMM].limit, e.db.dests[destMM].per = 100, 1
			e.business.Advance(time.Second)
			e.enqueue(t, newGroupOf(e.env, 50, "fresh", urgent), groups.System, created())
			next := e.round(t)
			marks := map[string]string{"fresh": "F", "edit": "e"}
			if s, want := callsOn(e, destMM, marks), map[bool]string{true: "eF", false: "e"}[urgent]; s != want {
				t.Fatalf("calls in Destination 11 1 s after the limit was raised %q, want %q; the worker waits %v", s,
					want, next)
			}
			if urgent {
				return
			}
			runRounds(t, e, false, 20, func() bool { return strings.Contains(callsOn(e, destMM, marks), "F") })
			calls := e.rec.Calls()
			at := slices.IndexFunc(calls, func(c deliverytest.Call) bool { return strings.Contains(textOf(c), "fresh") })
			if s := callsOn(e, destMM, marks); s != "eFee" || at < 0 ||
				calls[at].At.Before(refused.Add(time.Minute+delivery.TokenMargin)) {
				t.Errorf("calls in Destination 11 %q, the Publication at %v after the refusal, want %q at %v", s,
					calls[max(at, 0)].At.Sub(refused), "eFee", time.Minute+delivery.TokenMargin)
			}
		})
	}
}

// TestUrgentDueInsideTheMargin is C-11.FR-3 for #554: the worker wakes at a refused token's time, when the batches of
// rank 1 due now may take it, not only TokenMargin later. Destination 11 at 1 call a second refuses an edit, and an
// Urgent Publication there comes due 1.05 s later without a NOTIFY, as after a Transient backoff: the round at the
// token finds it not due yet, and the worker wakes again at the end of the margin, when it goes.
func TestUrgentDueInsideTheMargin(t *testing.T) {
	e := roundEnv(t, 0)
	for i := range 3 {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
	}
	e.round(t)
	e.rec.Reset()
	for i := range 3 {
		e.enqueue(t, newGroup(e.env, i, "edit"), groups.System, annotatedEvent())
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	e.enqueue(t, newGroupOf(e.env, 50, "late", true), groups.System, created())
	late := e.db.deliveries[len(e.db.deliveries)-1]
	if !late.urgent || late.state != "pending" {
		t.Fatalf("the last delivery %+v, want the pending Urgent Publication", late)
	}
	late.next = e.business.Now().Add(time.Second + 50*time.Millisecond)
	if next := e.round(t); next != time.Second {
		t.Fatalf("the worker waits %v, want %v, until the refused token's time", next, time.Second)
	}
	e.business.Advance(time.Second)
	if next := e.round(t); next != delivery.TokenMargin {
		t.Fatalf("at the token the worker waits %v, want %v, until the end of the margin", next, delivery.TokenMargin)
	}
	e.business.Advance(delivery.TokenMargin)
	e.round(t)
	if s := callsOn(e, destMM, map[string]string{"late": "L", "edit": "e"}); s != "eL" {
		t.Errorf("calls in Destination 11 %q, want the edit of the bucket, then the Urgent Publication", s)
	}
}

// TestDestinationRefusalLeavesItsConnection is C-11.FR-3 for #547: a refusal of Destination 11's own limiter leaves
// the other Destinations of its Connection alone: Destination 14 sends its edits in the round.
func TestDestinationRefusalLeavesItsConnection(t *testing.T) {
	e := roundEnv(t, 0)
	const dest14, route14 = 14, 4
	conn := int64(connID)
	e.db.dests[dest14] = &fakeDest{id: dest14, publicID: "DSAAAAAAAAAA14", name: "ops-2", typ: delivery.TypeMattermost,
		connection: &conn, health: "healthy", limit: 100_000, per: 1}
	r := e.db.routes[routeID]
	r.publicID = "RTAAAAAAAAAAA4"
	e.db.routes[route14] = r
	e.db.routeDests[route14] = []int64{dest14}
	for i := range 2 {
		e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
	}
	for i := range 3 {
		e.enqueue(t, groupOn(e.env, route14, 500+i, "g"), groups.System, created())
	}
	e.round(t)
	e.rec.Reset()
	for i := range 2 {
		e.enqueue(t, newGroupOf(e.env, i, "uedit", true), groups.System, annotatedEvent())
	}
	for i := range 3 {
		e.enqueue(t, groupOn(e.env, route14, 500+i, "cedit"), groups.System, annotatedEvent())
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 60
	e.db.buckets = map[bucketKey]*fakeBucket{}
	e.round(t)
	u, c := callsOn(e, destMM, map[string]string{"uedit": "U"}), callsOn(e, dest14, map[string]string{"cedit": "c"})
	if u != "U" || c != "ccc" {
		t.Errorf("calls in Destination 11 %q and in Destination 14 %q, want %q and %q", u, c, "U", "ccc")
	}
}

// urgentAndConfiguration is a roundEnv with 8 Urgent edits that Alerts made and, due after them, 50 configuration
// edits, Urgent or not, waiting in Destination 11 at limit calls per per seconds, its bucket full.
func urgentAndConfiguration(t *testing.T, limit, per int64, urgentConfiguration bool) *eventsEnv {
	t.Helper()
	e := roundEnv(t, 0)
	const u, m = 8, 50
	for i := range u {
		e.enqueue(t, newGroupOf(e.env, i, "u", true), groups.System, created())
	}
	for i := range m {
		e.enqueue(t, newGroupOf(e.env, 100+i, "n", urgentConfiguration), groups.System, created())
	}
	for range 3 {
		e.round(t)
	}
	e.rec.Reset()
	for i := range u {
		e.enqueue(t, newGroupOf(e.env, i, "uedit", true), groups.System, annotatedEvent())
	}
	e.business.Advance(time.Millisecond)
	for i := range m {
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: newGroupOf(e.env, 100+i, "cfg",
			urgentConfiguration), Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = limit, per
	e.db.buckets = map[bucketKey]*fakeBucket{}
	return e
}

// TestUrgentEditsFirstAfterARaise is C-11.FR-3 for #554 with a limit raised while the bucket is still empty: 8 Urgent
// edits and 50 configuration edits, Urgent or not, wait in Destination 11 at 1 call in 10 s, which then goes to 1 call
// in 2 s. The later ranks still wait until the refused edits are due again, so every Urgent edit goes first, whether
// the worker sleeps or is woken every MinWait.
func TestUrgentEditsFirstAfterARaise(t *testing.T) {
	for _, c := range []struct{ woken, urgent bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		woken := c.woken
		t.Run(fmt.Sprintf("woken %v, Urgent configuration edits %v", c.woken, c.urgent), func(t *testing.T) {
			e := urgentAndConfiguration(t, 1, 10, c.urgent)
			e.round(t)
			e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 2
			marks := map[string]string{"uedit": "U", "cfg": "c"}
			runRounds(t, e, woken, 6000, func() bool { return strings.Count(callsOn(e, destMM, marks), "U") == 8 })
			if s := callsOn(e, destMM, marks); !strings.HasPrefix(s, strings.Repeat("U", 8)) {
				t.Errorf("calls in Destination 11 %q, want the 8 Urgent edits first", s)
			}
		})
	}
}

// TestMemoCarriedWhenItsReadFails is C-11.FR-3 for #554: when the round cannot read the limiters of the memo again, it
// carries them as they were and says so. Destination 11 at 1 call a second refuses an Urgent edit; a round woken before
// the token fails to read them and still waits for that token, another one woken after the token but before its time
// plus TokenMargin fails too, and every Urgent edit still goes first.
func TestMemoCarriedWhenItsReadFails(t *testing.T) {
	e := urgentAndConfiguration(t, 1, 1, false)
	e.round(t)
	// Before the token, the Urgent claims still wait for it.
	e.business.Advance(500 * time.Millisecond)
	e.db.fail["LimiterDues"] = errBoom
	if next, err := e.w.Round(t.Context()); !errors.Is(err, errBoom) || next != 500*time.Millisecond {
		t.Errorf("the round before the token after a failed read = %v, %v; want %v, %v", next, err,
			500*time.Millisecond, errBoom)
	}
	e.business.Advance(550 * time.Millisecond)
	if _, err := e.w.Round(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("the round after a failed read of the memo = %v, want %v", err, errBoom)
	}
	delete(e.db.fail, "LimiterDues")
	marks := map[string]string{"uedit": "U", "cfg": "c"}
	runRounds(t, e, true, 3000, func() bool { return strings.Count(callsOn(e, destMM, marks), "U") == 8 })
	if s := callsOn(e, destMM, marks); !strings.HasPrefix(s, strings.Repeat("U", 8)) {
		t.Errorf("calls in Destination 11 %q, want the 8 Urgent edits first", s)
	}
}

// TestUrgentAtTheTokenAfterARaise is C-11.FR-3 for #554: after a raise that leaves the bucket empty, the Urgent claims
// wait for the new token's time itself. Destination 11 at 1 call in 10 s refuses an edit and goes to 1 call in 2 s; an
// Urgent Publication that comes due 0.5 s later goes out at the new token, 2 s after the refusal, with no refused take.
func TestUrgentAtTheTokenAfterARaise(t *testing.T) {
	e := roundEnv(t, 0)
	for i := range 3 {
		e.enqueue(t, newGroup(e.env, i, "g"), groups.System, created())
	}
	e.round(t)
	e.rec.Reset()
	for i := range 3 {
		e.enqueue(t, newGroup(e.env, i, "edit"), groups.System, annotatedEvent())
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 10
	e.db.buckets = map[bucketKey]*fakeBucket{}
	t0 := e.business.Now()
	e.round(t)
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 2
	e.business.Advance(500 * time.Millisecond)
	e.enqueue(t, newGroupOf(e.env, 50, "fresh", true), groups.System, created())
	takes := e.db.calls["TakeTokens"]
	runRounds(t, e, false, 50, func() bool {
		return strings.Contains(callsOn(e, destMM, map[string]string{"fresh": "F"}), "F")
	})
	calls := e.rec.Calls()
	at := slices.IndexFunc(calls, func(c deliverytest.Call) bool { return strings.Contains(textOf(c), "fresh") })
	// The round's clock moves 2 ms a take.
	if at < 0 || calls[at].At.Sub(t0) != 2*time.Second+2*time.Millisecond || e.db.calls["TakeTokens"]-takes != 1 {
		t.Errorf("the Urgent Publication at %v after the refusal with %d takes, want at 2.002s with 1",
			calls[max(at, 0)].At.Sub(t0), e.db.calls["TakeTokens"]-takes)
	}
}

// TestUrgentConfigurationEditJudgedAtTheStartOfTheStep is C-11.FR-3 for #554 within one step of a visit: Destination
// 11 allows 1 call a second and holds 2 Urgent edits that Alerts made and an Urgent configuration edit; the second edit
// is refused in a round. The next round starts after that token is due but before its time plus TokenMargin: its drain
// sends an Urgent edit in Destination 13, during which an Urgent Publication there comes due, and the clock passes that
// time while the batch of rank 1 due now sends the Publication. The claim of rank 2 that follows still leaves
// Destination 11 alone, as the drain before it did, so the configuration edit never takes the token ahead of the
// refused edit, which goes first.
func TestUrgentConfigurationEditJudgedAtTheStartOfTheStep(t *testing.T) {
	e := roundEnv(t, 0)
	e.db.dests[destOther].limit, e.db.dests[destOther].per = 100_000, 1
	const u = 2
	for i := range u + 1 {
		e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
	}
	q := groupOn(e.env, routeOther, 1, "g")
	q.Urgent, e.db.groups[q.ID].urgent = true, true
	e.enqueue(t, q, groups.System, created())
	e.round(t)
	e.rec.Reset()
	for i := range u {
		e.enqueue(t, newGroupOf(e.env, i, "uedit", true), groups.System, annotatedEvent())
	}
	if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: newGroupOf(e.env, u, "cfg", true),
		Actor: groups.System, Configuration: true}); err != nil {
		t.Fatal(err)
	}
	e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 1
	e.db.buckets = map[bucketKey]*fakeBucket{}
	e.round(t)
	marks := map[string]string{"uedit": "U", "cfg": "c"}
	if s := callsOn(e, destMM, marks); s != "U" {
		t.Fatalf("calls in Destination 11 in the first round %q, want %q", s, "U")
	}
	e.business.Advance(time.Second + delivery.TokenMargin/2)
	q.Title = "qedit"
	e.enqueue(t, q, groups.System, annotatedEvent())
	takes := 0
	var tick func()
	tick = func() {
		takes++
		switch takes {
		case 1:
			p := groupOn(e.env, routeOther, 2, "urgent")
			p.Urgent, e.db.groups[p.ID].urgent = true, true
			e.enqueue(t, p, groups.System, created())
		case 2:
			e.business.Advance(time.Second)
		}
		e.db.before["TakeTokens"] = tick
	}
	e.db.before["TakeTokens"] = tick
	e.round(t)
	delete(e.db.before, "TakeTokens")
	p := callsOn(e, destOther, map[string]string{"qedit": "q", "urgent": "p"})
	if s := callsOn(e, destMM, marks); s != "U" || p != "qp" {
		t.Fatalf("calls in Destination 11 after the second round %q and in Destination 13 %q, want %q and %q", s, p,
			"U", "qp")
	}
	runRounds(t, e, true, 50, func() bool { return strings.Contains(callsOn(e, destMM, marks), "c") })
	if s := callsOn(e, destMM, marks); s != "UUc" {
		t.Fatalf("calls in Destination 11 %q, want %q", s, "UUc")
	}
}

// TestConnectionRefusalThenMove is C-11.FR-3: Connection 5 refuses an Urgent edit of Destination 11 — alone, or with
// Destination 11's own limiter, whose token comes sooner — and Destination 11 then moves to Connection 7, with room,
// with or without a re-render of its Urgent Root messages. The edits that are not Urgent of Destination 11 still wait
// for the refused Urgent edits, which go first.
func TestConnectionRefusalThenMove(t *testing.T) {
	for _, c := range []struct{ rerender, both bool }{{false, false}, {true, false}, {false, true}} {
		t.Run(fmt.Sprintf("re-render %v, both empty %v", c.rerender, c.both), func(t *testing.T) {
			e := roundEnv(t, 0)
			const u, m = 4, 4
			for i := range u {
				e.enqueue(t, newGroupOf(e.env, i, "g", true), groups.System, created())
			}
			for i := range m {
				e.enqueue(t, newGroupOf(e.env, 100+i, "g", false), groups.System, created())
			}
			e.round(t)
			e.rec.Reset()
			for i := range u {
				e.enqueue(t, newGroupOf(e.env, i, "uedit", true), groups.System, annotatedEvent())
			}
			e.business.Advance(time.Millisecond)
			for i := range m {
				e.enqueue(t, newGroupOf(e.env, 100+i, "nedit", false), groups.System, annotatedEvent())
			}
			if c.both {
				e.db.dests[destMM].limit, e.db.dests[destMM].per = 1, 1
			}
			e.db.connLimits[connID] = [2]int64{1, 10}
			e.db.buckets = map[bucketKey]*fakeBucket{}
			e.round(t)
			c7 := int64(7)
			e.db.dests[destMM].connection = &c7
			if c.rerender {
				for i := range u {
					if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: newGroupOf(e.env, i, "uedit",
						true), Actor: groups.System, Configuration: true}); err != nil {
						t.Fatal(err)
					}
				}
			}
			marks := map[string]string{"uedit": "U", "nedit": "n"}
			runRounds(t, e, true, 300, func() bool { return strings.Count(callsOn(e, destMM, marks), "U") == u })
			if s := callsOn(e, destMM, marks); !strings.HasPrefix(s, strings.Repeat("U", u)) {
				t.Errorf("calls in Destination 11 %q, want the %d Urgent edits first", s, u)
			}
		})
	}
}

// concurrentBeginner begins transactions of the fake database that count nothing, so that the attempts of a round
// made at once may begin theirs; the fake database guards its own state.
type concurrentBeginner struct{}

func (concurrentBeginner) Begin(context.Context) (pgx.Tx, error) { return fakeTx{}, nil }

// TestRoundServesALineInTheOrderOfThePreparations is C-11.FR-3 with attempts made at once: two edits of rank 3 and two
// Thread replies of rank 4, of four Root messages in Destination 11, take turns on the line of its Connection in the
// order the round prepared them, though the goroutines of their attempts reach the line the other way round. Without
// the place a delivery's or a reply's preparation reserves on the line, a call would take one on arrival, and the
// reply prepared last, or the edits after the replies, would go first.
func TestRoundServesALineInTheOrderOfThePreparations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t)
		e.db.dests[destMM].limit, e.db.dests[destMM].per = 100_000, 1
		var gs []*groups.Group
		for i := range 4 {
			gs = append(gs, newGroup(e, i, "g"))
			e.enqueue(t, gs[i], groups.System, created())
		}
		e.round(t)
		// New Alerts of the last two: an edit and a Thread reply at once; then, within the Thread batching window, an
		// edit at once and a reply when the window closes.
		for seq, fp := range []string{"fp2", "fp3"} {
			for _, g := range gs[2:] {
				e.enqueue(t, g, groups.System, alertsAdded(int64(seq+2), groups.StatusFiring, fp))
			}
			e.round(t)
		}
		for i := range 2 {
			e.enqueue(t, newGroup(e, i, "annotated"), groups.System, annotatedEvent())
		}
		e.business.Advance(time.Minute)
		e.rec.Reset()
		now := e.business.Now()
		var due []int64
		for _, d := range e.db.deliveries {
			if d.state == "pending" && !d.next.After(now) {
				due = append(due, d.group)
			}
		}
		for _, r := range e.db.replies {
			if (r.state == "collecting" || r.state == "pending") && !r.next.After(now) {
				due = append(due, r.group)
			}
		}
		if want := []int64{gs[0].ID, gs[1].ID, gs[2].ID, gs[3].ID}; !slices.Equal(due, want) {
			t.Fatalf("due: the edits and the replies of Alert Groups %v, want %v", due, want)
		}

		e.w.Concurrency = delivery.Concurrency
		e.w.Store = delivery.NewTestStore(concurrentBeginner{}, e.db)
		var mu sync.Mutex
		var prepared []int64
		held := map[int64]chan struct{}{}
		hold := func(id int64) chan struct{} {
			mu.Lock()
			defer mu.Unlock()
			if held[id] == nil {
				held[id] = make(chan struct{})
			}
			return held[id]
		}
		ctx := delivery.WithRoundHook(t.Context(), func(event string, id int64) {
			switch event {
			case delivery.RoundPrepared:
				mu.Lock()
				prepared = append(prepared, id)
				mu.Unlock()
			case delivery.RoundRuns:
				<-hold(id)
			}
		})
		done := make(chan error, 1)
		go func() {
			_, err := e.w.Round(ctx)
			done <- err
		}()
		synctest.Wait()
		mu.Lock()
		order := slices.Clone(prepared)
		mu.Unlock()
		if len(order) != 4 || len(e.rec.Calls()) != 0 {
			t.Fatalf("prepared %v and called %+v before the attempts ran", order, e.rec.Calls())
		}
		// The attempts reach the line in the reverse order of their preparations.
		for _, id := range slices.Backward(order) {
			close(hold(id))
			synctest.Wait()
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		var want, got []string
		for _, id := range order {
			if d := e.db.delivery(id); d != nil {
				want = append(want, deliverytest.MethodUpdate+" "+*d.messageID)
			} else {
				want = append(want, deliverytest.MethodReply+" "+*e.db.delivery(e.db.reply(id).delivery).messageID)
			}
		}
		for _, c := range e.rec.Calls() {
			got = append(got, c.Method+" "+c.MessageID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("calls %q, want the order of the preparations %q", got, want)
		}
	})
}

// TestRoundMakesAttemptsAtOnceWithABacklog: a round of the default Concurrency makes one attempt at a time until a
// second claim comes back full — without a backlog, more at once would only end the round sooner and start the next
// one, with the claims of every rank, for fewer rows — and up to delivery.Concurrency at once from then on: with eight
// Publications due, the first two attempts free and the rest held, short claims of ten and full claims of four prepare
// a third and wait for it, while full claims of two prepare four more at once from the second, and so does a round
// whose Concurrency is set from a short claim.
func TestRoundMakesAttemptsAtOnceWithABacklog(t *testing.T) {
	for _, c := range []struct {
		title       string
		batch       int32
		concurrency int
		want        int
	}{
		{"short claims", 0, 0, 3},
		{"one full claim", 4, 0, 3},
		{"two full claims", 2, 0, 6},
		{"short claims, Concurrency set", 0, delivery.Concurrency, 6},
	} {
		t.Run(c.title, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t)
				e.db.dests[destMM].limit, e.db.dests[destMM].per = 100_000, 1
				var first []int64
				for i := range 8 {
					g := newGroup(e, i, "g")
					e.enqueue(t, g, groups.System, created())
					if i < 2 {
						first = append(first, g.ID)
					}
				}
				// The deliveries of the first two Alert Groups, claimed first, run free; the others are held.
				free := map[int64]bool{}
				for _, d := range e.db.deliveries {
					if slices.Contains(first, d.group) {
						free[d.id] = true
					}
				}
				e.w.Batch, e.w.Concurrency = c.batch, c.concurrency
				e.w.Store = delivery.NewTestStore(concurrentBeginner{}, e.db)
				release := make(chan struct{})
				var mu sync.Mutex
				prepared := 0
				ctx := delivery.WithRoundHook(t.Context(), func(event string, id int64) {
					switch event {
					case delivery.RoundPrepared:
						mu.Lock()
						prepared++
						mu.Unlock()
					case delivery.RoundRuns:
						if !free[id] {
							<-release
						}
					}
				})
				done := make(chan error, 1)
				go func() {
					_, err := e.w.Round(ctx)
					done <- err
				}()
				synctest.Wait()
				mu.Lock()
				atOnce := prepared
				mu.Unlock()
				close(release)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if n := e.rec.Count(deliverytest.MethodPublish); atOnce != c.want || n != 8 {
					t.Fatalf("%d prepared while the attempts were held, want %d; %d of 8 published", atOnce, c.want, n)
				}
			})
		})
	}
}

// directQueue supplies a batch of private Pages of different people on one
// Connection to a single-attempt worker. PostgreSQL tests exercise the selection
// of their heads. The real Round here decides their rank against every other one.
type directQueue struct {
	plain []bool
	delivery.Adapter
	remaining, next      int64
	behindLease          int64
	editDue              bool
	editCount            int64
	editBlocker          func() (string, bool)
	otherHeads           []dbgen.LockDueDirectEditsRow
	edits                int
	edited               []dbgen.RecordDirectEditParams
	due                  time.Time
	row                  dbgen.GetDirectAttemptRow
	claimed              dbgen.ClaimDueDirectMessagesParams
	holdUntil, limitedAt time.Time
	connectionUntil      time.Time
	wide                 bool
	started              []dbgen.StartDirectSendParams
	recorded             []dbgen.RecordDirectAttemptParams
	ended                []groups.DirectOutcome
	sends                int
	sendErr              error
	recordBounded        bool
	answer               delivery.DirectOutcome
	onSend               func()
	beforeBridge         func(context.Context, *delivery.DirectContent) *delivery.DirectOutcome
	hasBucket            func() bool
	onLock               func()
	onHoldRead           func()
	onStart              func()
	onRenew              func()
	onGroup              func(*groups.Group)
	fail                 string
}

func addDirectQueue(e *eventsEnv, n int64) *directQueue {
	q := &directQueue{remaining: n, answer: delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "41"}, ChatID: "85296374"},
		row: dbgen.GetDirectAttemptRow{PublicID: "DM000000000001", ConnectionPublicID: "CN000000000033", Messenger: "telegram",
			Account: "85296374", ConnectionID: 33, Language: "en", Enabled: true, Eligible: true, ChainName: "payments", StepNumber: 1, Importance: "important", Route: "alerts"}}
	q.hasBucket = func() bool { return e.db.buckets[bucketKey{"connection", q.row.ConnectionID}] != nil }
	e.db.directQueue = q
	e.w.Adapters[delivery.TypeTelegram] = q
	e.w.DirectPages = q
	return q
}

func (q *directQueue) failure(name string) error {
	if q.fail == name {
		return errors.New("refused 85296374")
	}
	return nil
}

func (q *directQueue) CountDueDirectMessages(_ context.Context, p dbgen.CountDueDirectMessagesParams) (int64, error) {
	if p.OrgID != orgID || q.due.After(p.Due) {
		return 0, nil
	}
	return q.remaining + q.behindLease, q.failure("count")
}

func (q *directQueue) ClaimDueDirectMessages(_ context.Context, p dbgen.ClaimDueDirectMessagesParams) ([]dbgen.ClaimDueDirectMessagesRow, error) {
	if p.OrgID != orgID || q.remaining == 0 || q.due.After(p.Due) || slices.Contains(p.SkipConnections, q.row.ConnectionID) {
		return nil, nil
	}
	q.claimed = p
	var rows []dbgen.ClaimDueDirectMessagesRow
	for range min(q.remaining, p.BatchSize) {
		q.remaining--
		q.next++
		rows = append(rows, dbgen.ClaimDueDirectMessagesRow{ID: q.next, UserID: q.next, ConnectionID: q.row.ConnectionID, AlertGroupID: q.next})
	}
	return rows, q.failure("claim")
}

func (q *directQueue) LockDirectGroup(_ context.Context, _ groups.DBTX, id int64) (*groups.Group, error) {
	g := &groups.Group{ID: id, PublicID: "AG000000000001", Status: groups.StatusFiring}
	if q.onGroup != nil {
		q.onGroup(g)
	}
	return g, q.failure("group")
}

func (q *directQueue) LockDirectRecipient(context.Context, dbgen.LockDirectRecipientParams) (int64, error) {
	if q.fail == "unlink" {
		return 0, pgx.ErrNoRows
	}
	return q.row.LinkVersion, q.failure("recipient")
}

func (q *directQueue) LockDirectSender(context.Context, dbgen.LockDirectSenderParams) (int64, error) {
	if q.fail == "bot" {
		return 0, pgx.ErrNoRows
	}
	return q.row.ConnectionID, q.failure("sender")
}

func (q *directQueue) LockDirectMessage(_ context.Context, p dbgen.LockDirectMessageParams) (pgtype.Timestamptz, error) {
	if p.Owner != q.claimed.Owner || q.fail == "owner" {
		return pgtype.Timestamptz{}, pgx.ErrNoRows
	}
	return pgtype.Timestamptz{Time: q.claimed.Until, Valid: true}, q.failure("lease")
}

func (q *directQueue) GetDirectAttempt(_ context.Context, p dbgen.GetDirectAttemptParams) (dbgen.GetDirectAttemptRow, error) {
	r := q.row
	r.ID, r.UserID, r.PageID = p.ID, p.ID, p.ID
	if p.ID == q.row.ID {
		r.UserID = q.row.UserID
	}
	return r, q.failure("read")
}

func (q *directQueue) StartDirectSend(_ context.Context, p dbgen.StartDirectSendParams) (int64, error) {
	if q.fail == "expired" || p.Owner != q.claimed.Owner {
		return 0, nil
	}
	if q.onStart != nil {
		q.onStart()
	}
	q.claimed.Until = p.Until
	q.started = append(q.started, p)
	return 1, q.failure("start")
}

func (q *directQueue) RecordDirectAttempt(ctx context.Context, p dbgen.RecordDirectAttemptParams) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	_, q.recordBounded = ctx.Deadline()
	if q.fail == "late" || p.Owner != q.claimed.Owner {
		return 0, nil
	}
	if err := q.failure("record"); err != nil {
		return 0, err
	}
	q.recorded = append(q.recorded, p)
	return 1, nil
}

func (q *directQueue) SpaceDirectMessages(context.Context, dbgen.SpaceDirectMessagesParams) error {
	return q.failure("space")
}

func (q *directQueue) SettleDirectMessage(_ context.Context, _ groups.DBTX, _ *groups.Group, o groups.DirectOutcome) (func(context.Context), error) {
	return func(context.Context) { q.ended = append(q.ended, o) }, q.failure("settle")
}

func (q *directQueue) SavepointDirectBucket(context.Context) error { return q.failure("savepoint") }
func (q *directQueue) RollbackDirectBucket(context.Context) error  { return q.failure("rollback") }

func (q *directQueue) LockTelegramBucket(ctx context.Context, _ dbgen.LockTelegramBucketParams) (time.Time, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	if q.hasBucket != nil && !q.hasBucket() {
		return time.Time{}, pgx.ErrNoRows
	}
	if q.onLock != nil {
		q.onLock()
	}
	return time.Time{}, q.failure("bucket")
}
func (q *directQueue) HoldTelegramChat(_ context.Context, p dbgen.HoldTelegramChatParams) (time.Time, error) {
	q.holdUntil, q.limitedAt = p.Until, p.At
	return p.Until, q.failure("hold")
}
func (q *directQueue) TelegramDeadlines(context.Context, dbgen.TelegramDeadlinesParams) (dbgen.TelegramDeadlinesRow, error) {
	d := dbgen.TelegramDeadlinesRow{ChatUntil: q.holdUntil}
	if q.wide {
		d.ConnectionUntil = q.holdUntil
	}
	return d, q.failure("window")
}
func (q *directQueue) PruneTelegramChatHolds(context.Context, dbgen.PruneTelegramChatHoldsParams) (int64, error) {
	return 1, q.failure("prune")
}
func (q *directQueue) TelegramChatHold(context.Context, dbgen.TelegramChatHoldParams) (time.Time, error) {
	return q.holdUntil, q.failure("held")
}

func (q *directQueue) TelegramSendHold(context.Context, dbgen.TelegramSendHoldParams) (dbgen.TelegramSendHoldRow, error) {
	if q.onHoldRead != nil {
		q.onHoldRead()
	}
	return dbgen.TelegramSendHoldRow{ChatUntil: q.holdUntil, ConnectionUntil: q.connectionUntil}, q.failure("held")
}

func (q *directQueue) SendDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	if q.beforeBridge != nil {
		if stop := q.beforeBridge(ctx, &m); stop != nil {
			return *stop
		}
	}
	if m.Messenger == delivery.TypeSlack {
		q.plain = append(q.plain, c.Plain)
	}
	if c.Class != outbound.ClassDelivery || c.Loudness != groups.Loud || outbound.LinksOf(ctx).AlertGroup == 0 ||
		m.Account != q.row.Account || !strings.HasPrefix(m.Message.Lines[1], "Step 1 of the chain payments") {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	q.sends++
	if q.onSend != nil {
		q.onSend()
	}
	q.sendErr = ctx.Err()
	return q.answer
}

func TestDirectMessageRank(t *testing.T) {
	for _, batch := range []int32{1, 4} {
		t.Run(fmt.Sprint(batch), func(t *testing.T) {
			e := urgentBacklog(t, 3, 100, true, true)
			e.w.Batch = batch
			const n = 9
			q := addDirectQueue(e, n)
			var before []int
			q.onSend = func() {
				before = append(before, len(e.rec.Calls()))
				if q.sends == 1 {
					e.enqueue(t, newGroupOf(e.env, 100, "urgent during Pages", true), groups.System, created())
				}
			}
			e.round(t)
			calls := e.rec.Calls()
			if len(calls) != 6 || !strings.Contains(textOf(calls[0]), "buedit") || !strings.Contains(textOf(calls[1]), "urgent during Pages") ||
				!strings.Contains(textOf(calls[2]), "edit") || !strings.Contains(textOf(calls[5]), "bnedit") {
				t.Fatalf("Root message order: %+v", calls)
			}
			if len(before) != n || len(q.ended) != n {
				t.Fatalf("Pages: %v / %v", before, q.ended)
			}
			for i, got := range before {
				want := 1
				if i >= int(batch) {
					want++
				}
				if got != want {
					t.Fatalf("Page %d after %d Root messages, want %d", i, got, want)
				}
			}
			if !strings.HasPrefix(q.claimed.Owner, "r1/") || !q.claimed.Until.Equal(e.real.Now().Add(delivery.Lease)) || !q.claimed.Due.Equal(e.business.Now()) {
				t.Fatalf("lease: %+v", q.claimed)
			}
			if _, ok := e.db.buckets[bucketKey{"destination", 0}]; ok {
				t.Fatal("invented a Destination")
			}
		})
	}
}

func TestDirectMessageChecksBeforeSend(t *testing.T) {
	for _, tc := range []struct{ name, state, reason string }{
		{"disabled", "not_delivered", groups.PageDirectMessagesDisabled},
		{"connection", "not_delivered", groups.PageConnectionDeleted},
		{"link", "not_delivered", groups.PageAccountLinkDeleted},
		{"viewer", "not_delivered", groups.PageNoAccountLink},
		{"stopped", "dropped", ""}, {"generation", "dropped", ""},
		{"critical", "waiting", ""}, {"margin", "waiting", ""},
		{"spacing", "waiting", ""}, {"chat", "waiting", ""}, {"token", "waiting", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			at := e.business.Now()
			want := at
			switch tc.name {
			case "disabled":
				q.row.Enabled = false
			case "connection":
				q.row.Deleted = true
				q.row.Account = ""
			case "link":
				q.row.Account = ""
			case "viewer":
				q.row.Eligible = false
			case "stopped":
				q.row.Stopped = true
				q.row.Enabled = false
			case "generation":
				q.row.Generation++
			case "critical":
				q.row.CriticalAt = at
			case "margin":
				want = at.Add(delivery.TokenMargin / 2)
				q.row.CriticalAt = want
			case "spacing":
				q.row.LastSentAt = at
				want = at.Add(time.Second)
			case "chat":
				want = at.Add(4 * time.Second)
				q.holdUntil = want
			case "token":
				d := at.Add(time.Second)
				e.db.buckets[bucketKey{"connection", 33}] = &fakeBucket{tokens: 1, refilled: d}
				want = d.Add(delivery.TokenMargin)
			}
			e.round(t)
			if q.sends != 0 || len(q.recorded) != 1 || q.recorded[0].State != tc.state || q.recorded[0].Reason.String != tc.reason ||
				q.recorded[0].Counted || !q.recorded[0].Due.Equal(want) || (tc.state == "waiting") != (len(q.ended) == 0) {
				t.Fatalf("sends %d, outcomes %+v, Pages %+v", q.sends, q.recorded, q.ended)
			}
			if tc.name != "token" && e.db.calls["TakeTokens"] != 0 {
				t.Fatal("took a token before eligibility")
			}
		})
	}
}

func TestDirectMessageCheckAfterBucketLock(t *testing.T) {
	for _, first := range []bool{false, true} {
		t.Run(fmt.Sprintf("first use %v", first), func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			if !first {
				e.db.buckets[bucketKey{"connection", 33}] = &fakeBucket{tokens: 10, refilled: e.business.Now()}
			}
			q.onLock = func() { q.row.Eligible = false }
			e.round(t)
			if q.sends != 0 || e.db.calls["TakeTokens"] != 0 || len(q.ended) != 1 || q.ended[0].Reason != groups.PageNoAccountLink {
				t.Fatalf("calls %d, takes %d, result %+v", q.sends, e.db.calls["TakeTokens"], q.ended)
			}
		})
	}
}

func TestDirectMessageAnswers(t *testing.T) {
	for _, tc := range []struct {
		kind          delivery.OutcomeKind
		state, reason string
		delay         time.Duration
	}{
		{delivery.OutcomeOK, "sent", "", 0},
		{delivery.OutcomeTransient, "waiting", "", 2 * time.Second},
		{delivery.OutcomeTransient, "not_delivered", groups.PageDirectBudgetUsed, 0},
		{delivery.OutcomeTransient, "dropped", "", 0},
		{delivery.OutcomeRetryAfter, "waiting", "", 7 * time.Second},
		{delivery.OutcomeFatal, "not_delivered", groups.PageDirectRefused, 0},
		{delivery.OutcomeFatal, "not_delivered", groups.PageBotBlocked, 0},
		{delivery.OutcomeUnknown, "not_delivered", groups.PageDirectUnknown, 0},
	} {
		t.Run(string(tc.kind)+"_"+tc.state, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			if tc.kind != delivery.OutcomeOK {
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: tc.kind, Error: "85296374"}}
			}
			if tc.kind == delivery.OutcomeRetryAfter {
				q.wide = true
				q.answer.RetryAfter = tc.delay
			}
			if tc.reason == groups.PageDirectBudgetUsed {
				q.row.Attempts = delivery.TransientBudgetAttempts - 1
			}
			if tc.reason == groups.PageBotBlocked {
				q.answer.Reason = groups.PageBotBlocked
			}
			if tc.state == "dropped" {
				q.onSend = func() { q.row.Stopped = true }
			}
			e.round(t)
			if q.sends != 1 || len(q.recorded) != 1 || strings.Contains(e.log.String(), "85296374") {
				t.Fatalf("sends %d, outcomes %+v or leaked account", q.sends, q.recorded)
			}
			r := q.recorded[0]
			if r.State != tc.state || r.Reason.String != tc.reason || !r.Due.Equal(e.business.Now().Add(tc.delay)) ||
				r.Counted == (tc.kind == delivery.OutcomeRetryAfter) || r.ChatID.Valid != (tc.kind == delivery.OutcomeOK) ||
				(tc.state == "waiting") != (len(q.ended) == 0) {
				t.Fatalf("outcome %+v, ended %+v", r, q.ended)
			}
			if tc.kind == delivery.OutcomeRetryAfter && (!q.holdUntil.Equal(r.Due) || !e.db.buckets[bucketKey{"connection", 33}].refilled.Equal(r.Due)) {
				t.Fatal("failed to hold both the private chat and Connection")
			}
		})
	}
}

type directLinkWrites struct {
	fakeTx
	args []any
	fail bool
}

func (w *directLinkWrites) Begin(context.Context) (pgx.Tx, error) { return w, nil }

func (w *directLinkWrites) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if sql == "SET LOCAL muster.message_profile_writer = '2'" && len(args) == 0 {
		return pgconn.CommandTag{}, nil
	}
	w.args = args
	if w.fail {
		return pgconn.CommandTag{}, errBoom
	}
	return pgconn.CommandTag{}, nil
}

func TestDirectLinkSettlement(t *testing.T) {
	for _, name := range []string{"blocked", "delivered", "refused", "recipient", "sender", "unlink", "relink", "bot", "bot after wait", "mark failed", "clear failed"} {
		t.Run(name, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			w := &directLinkWrites{fail: strings.HasSuffix(name, "failed")}
			e.w.Store = delivery.NewTestStore(w, e.db)
			q.row.AccountLinkID, q.row.LinkVersion = pgtype.Int8{Valid: true, Int64: 17}, 3
			q.fail = name
			if name != "delivered" && name != "clear failed" {
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal}, Reason: groups.PageBotBlocked}
			}
			if name == "relink" {
				q.onSend = func() { q.row.LinkVersion++ }
			}
			if name == "bot after wait" {
				// The sender key share succeeded, but a save committed before the message lock.
				q.onSend = func() { q.row.CurrentBotVersion++ }
			}
			if name == "refused" {
				q.answer.Reason = groups.PageDirectRefused
			}
			e.round(t)
			var want []any
			switch name {
			case "blocked", "mark failed":
				want = []any{e.business.Now(), groups.PageBotBlocked, int64(orgID), int64(17)}
			case "delivered", "clear failed":
				want = []any{int64(orgID), int64(17)}
			}
			logs := e.log.String()
			if !slices.Equal(w.args, want) || strings.Contains(logs, "account_link_unreachable") != (name == "blocked") ||
				strings.Contains(logs, "85296374") || (len(q.ended) == 0) != (w.fail || name == "recipient" || name == "sender") {
				t.Fatalf("link write %v, Page count %d, log %s", w.args, len(q.ended), logs)
			}
		})
	}
}

func TestDirectMessageCancelledAfter429(t *testing.T) {
	e := roundEnv(t, 0)
	q := addDirectQueue(e, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	q.onSend = cancel
	q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: 7 * time.Second}}
	if _, err := e.w.Round(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if ctx.Err() == nil || q.sendErr == nil || !q.recordBounded ||
		!q.holdUntil.Equal(e.business.Now().Add(7*time.Second)) || len(q.recorded) != 1 ||
		!q.recorded[0].Due.Equal(q.holdUntil) || q.recorded[0].State != "waiting" || q.recorded[0].Counted {
		t.Fatalf("private chat hold %v, outcomes %+v", q.holdUntil, q.recorded)
	}
}

// Only the transaction recording a received answer outlives the worker. An
// interrupted request with no answer remains recoverable at lease expiry.
func TestDirectMessageShutdown(t *testing.T) {
	for _, tc := range []struct {
		name          string
		kind          delivery.OutcomeKind
		status        int
		state, reason string
	}{
		{"accepted", delivery.OutcomeOK, 0, "sent", ""},
		{"blocked", delivery.OutcomeFatal, 403, "not_delivered", groups.PageBotBlocked},
		{"retry", delivery.OutcomeTransient, 503, "waiting", ""},
		{"unknown", delivery.OutcomeUnknown, 400, "not_delivered", groups.PageDirectUnknown},
		{"interrupted", delivery.OutcomeTransient, 0, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			q.onSend = cancel
			if tc.kind != delivery.OutcomeOK {
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: tc.kind, Status: tc.status}}
			}
			if tc.kind == delivery.OutcomeFatal {
				q.answer.Reason = tc.reason
			}
			if _, err := e.w.Round(ctx); err != nil && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if q.sends != 1 || !errors.Is(q.sendErr, context.Canceled) {
				t.Fatalf("worker cancellation during send: %d calls, %v", q.sends, q.sendErr)
			}
			if tc.state == "" {
				if len(q.recorded) != 0 || len(q.ended) != 0 {
					t.Fatalf("interrupted request charged or settled: %+v, %+v", q.recorded, q.ended)
				}
				return
			}
			if !q.recordBounded || len(q.recorded) != 1 || !q.recorded[0].Counted || q.recorded[0].State != tc.state ||
				q.recorded[0].Reason.String != tc.reason || (tc.state == "waiting") != (len(q.ended) == 0) {
				t.Fatalf("bounded %t, record %+v, outcome %+v", q.recordBounded, q.recorded, q.ended)
			}
		})
	}
}

func TestDirectMessageAttemptErrors(t *testing.T) {
	for _, name := range []string{"group", "lease", "read", "held", "owner", "start", "expired", "late", "record", "space", "settle", "hold", "window", "bucket", "savepoint", "rollback", "EnsureBuckets", "TakeTokens", "HoldBucket"} {
		t.Run(name, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			q.fail = name
			if name == "rollback" {
				q.row.Eligible = false
			}
			e.db.fail[name] = errBoom
			if slices.Contains([]string{"hold", "window", "bucket", "HoldBucket"}, name) {
				q.wide = true
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: time.Second}}
			}
			e.round(t)
			silent := slices.Contains([]string{"owner", "expired", "late"}, name)
			if len(q.ended) != 0 || strings.Contains(e.log.String(), "85296374") || silent == strings.Contains(e.log.String(), "could not process a direct message") {
				t.Fatalf("settled, leaked or failed to report a failed attempt at %s", name)
			}
		})
	}
}

func TestTelegramChatHolds(t *testing.T) {
	e := roundEnv(t, 0)
	q := addDirectQueue(e, 0)
	e.db.buckets[bucketKey{"connection", 33}] = &fakeBucket{tokens: 10, refilled: e.business.Now()}
	ctx := t.Context()
	for _, wide := range []bool{false, true} {
		q.wide = wide
		out := deliverytest.RetryAfter(time.Minute, delivery.ScopeDestination).Outcome
		if got, err := e.svc.TelegramLimited(ctx, 33, "-101", out); err != nil || (got.Scope == delivery.ScopeConnection) != wide {
			t.Fatalf("hold: %v, %v", got, err)
		}
		if d, err := e.svc.TelegramHold(ctx, 33, "-101"); err != nil || d.RetryAfter != time.Minute || !d.NotSent {
			t.Fatalf("wait: %v, %v", d, err)
		}
	}
	if n, err := e.svc.PruneTelegramHolds(ctx, orgID, e.business.Now(), 10); err != nil || n != 1 {
		t.Fatalf("prune: %v, %v", n, err)
	}
	q.fail = "held"
	if _, err := e.svc.TelegramHold(ctx, 33, "-101"); err == nil {
		t.Fatal("lost the read error")
	}
	q.fail = "prune"
	if _, err := e.svc.PruneTelegramHolds(ctx, orgID, e.business.Now(), 10); err == nil {
		t.Fatal("lost the prune error")
	}
}

// A limiter's next token is available before the row that was refused becomes
// due. It must remain available to the higher rank across an early wake.
func TestDirectMessageTokenMargin(t *testing.T) {
	for _, rootFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("urgent root first %v", rootFirst), func(t *testing.T) {
			e := roundEnv(t, 2)
			g := newGroupOf(e.env, 0, "initial", true)
			e.enqueue(t, g, groups.System, created())
			e.round(t)
			e.rec.Reset()
			q := addDirectQueue(e, 1)
			q.row.ConnectionID = connID
			e.db.connLimits[connID] = [2]int64{1, 1}
			at := e.business.Now()
			e.db.buckets[bucketKey{"connection", connID}] = &fakeBucket{tokens: 0, refilled: at}
			if rootFirst {
				e.enqueue(t, newGroupOf(e.env, 1, "urgent", true), groups.System, created())
			} else if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{
				Group: newGroupOf(e.env, 0, "configuration", true), Actor: groups.System, Configuration: true}); err != nil {
				t.Fatal(err)
			}
			if d := e.round(t); d != time.Second {
				t.Fatalf("wake %s, want one second", d)
			}
			if rootFirst {
				if q.remaining != 1 || len(q.recorded) != 0 {
					t.Fatal("a refused Urgent Root message left the Connection open to a Page")
				}
			} else if len(q.recorded) != 1 || !q.recorded[0].Due.Equal(at.Add(time.Second+delivery.TokenMargin)) || !e.db.deliveries[0].next.Equal(at) {
				t.Fatal("a refused Page left the Connection open to a configuration edit")
			}
			e.business.Advance(time.Second + delivery.TokenMargin/2)
			if d := e.round(t); d != delivery.TokenMargin/2 || q.sends != 0 || len(e.rec.Calls()) != 0 {
				t.Fatalf("early wake: next %s, %d Pages, %d Root messages", d, q.sends, len(e.rec.Calls()))
			}
			e.business.Advance(delivery.TokenMargin / 2)
			if !rootFirst {
				q.remaining = 1
			} // The refused Page is due for its retry.
			e.round(t)
			if rootFirst && (len(e.rec.Calls()) != 1 || q.sends != 0) || !rootFirst && (len(e.rec.Calls()) != 0 || q.sends != 1) {
				t.Fatalf("wrong first token: %d Pages and %d Root messages", q.sends, len(e.rec.Calls()))
			}
		})
	}
}

func TestDirectMessageArrivals(t *testing.T) {
	for _, phase := range []string{"empty Urgent claim", "Urgent configuration edits", "Urgent Publication", "Pages", "Pages at the cutoff", "Pages after the cutoff"} {
		t.Run("Page during "+phase, func(t *testing.T) {
			e := roundEnv(t, 2)
			for i := range 7 {
				e.enqueue(t, newGroupOf(e.env, i, "first", true), groups.System, created())
			}
			e.round(t)
			e.rec.Reset()
			for i := range 7 {
				if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{
					Group: newGroupOf(e.env, i, "configuration", true), Actor: groups.System, Configuration: true}); err != nil {
					t.Fatal(err)
				}
			}
			q := addDirectQueue(e, 0)
			queue := func() {
				e.business.Advance(time.Second)
				q.due, q.remaining = e.business.Now(), 1
			}
			wantBefore, wantTotal := []int{2}, 7
			switch phase {
			case "empty Urgent claim":
				q.row.ConnectionID = connID
				e.db.connLimits[connID] = [2]int64{1, 1}
				e.db.buckets[bucketKey{"connection", connID}] = &fakeBucket{tokens: 0, refilled: e.business.Now()}
				e.db.before["ClaimDueDeliveries"] = queue
				wantBefore, wantTotal = []int{0}, 0
			case "Urgent configuration edits":
				e.db.before["TakeTokens"] = queue
			case "Urgent Publication":
				e.enqueue(t, newGroupOf(e.env, 8, "urgent", true), groups.System, created())
				e.db.before["TakeTokens"] = queue
				wantBefore, wantTotal = []int{1}, 8
			case "Pages", "Pages at the cutoff", "Pages after the cutoff":
				// A Page arriving at the same instant cannot extend the count.
				// A head rescheduled after the cutoff cannot extend the time.
				q.remaining = 2
				if phase == "Pages after the cutoff" {
					q.remaining++
				}
				wantBefore = []int{0, 0, 2}
			}
			var before []int
			q.onSend = func() {
				before = append(before, len(e.rec.Calls()))
				if q.sends == 1 {
					switch phase {
					case "Pages", "Pages after the cutoff":
						queue()
					case "Pages at the cutoff":
						q.due, q.remaining = e.business.Now(), 1
					}
				}
			}
			e.round(t)
			if n := len(e.rec.Calls()); !slices.Equal(before, wantBefore) || n != wantTotal {
				t.Fatalf("Pages after %v of %d Root messages, want %v of %d", before, n, wantBefore, wantTotal)
			}
		})
	}
	// A short batch ends the Urgent visit. Even when ranks 3 to 5 are
	// empty, the final token goes to the Page before a rank 6 edit.
	for _, configuration := range []bool{true, false} {
		t.Run(fmt.Sprintf("Page during short Urgent edits before configuration %t", configuration), func(t *testing.T) {
			e := roundEnv(t, 3)
			for i := range 3 {
				e.enqueue(t, newGroupOf(e.env, i, "first", i < 2), groups.System, created())
			}
			e.round(t)
			e.rec.Reset()
			for i := range 3 {
				g := newGroupOf(e.env, i, fmt.Sprintf("edit-%d", i), i < 2)
				if i == 2 && !configuration {
					e.enqueue(t, g, groups.System, annotatedEvent())
				} else if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{
					Group: g, Actor: groups.System, Configuration: true}); err != nil {
					t.Fatal(err)
				}
			}
			q := addDirectQueue(e, 0)
			q.row.ConnectionID = connID
			e.db.connLimits[connID] = [2]int64{3, 1}
			e.db.buckets[bucketKey{"connection", connID}] = &fakeBucket{tokens: 3, refilled: e.business.Now()}
			e.db.before["TakeTokens"] = func() {
				e.business.Advance(time.Millisecond)
				q.due, q.remaining = e.business.Now(), 1
			}
			before := -1
			q.onSend = func() { before = len(e.rec.Calls()) }
			e.round(t)
			calls := e.rec.Calls()
			if before != 2 || q.sends != 1 || len(calls) != 2 ||
				!strings.Contains(textOf(calls[0]), "edit-0") || !strings.Contains(textOf(calls[1]), "edit-1") {
				t.Fatalf("Page after %d of %d edits, sent %d times", before, len(calls), q.sends)
			}
			e.business.Advance(time.Second)
			e.round(t)
			if calls = e.rec.Calls(); len(calls) != 3 || !strings.Contains(textOf(calls[2]), "edit-2") {
				t.Fatal("non-Urgent edit did not get the next token")
			}
		})
	}
	t.Run("Page during non-urgent batches", func(t *testing.T) {
		e := roundEnv(t, 2)
		q := addDirectQueue(e, 0)
		for i := range 7 {
			e.enqueue(t, newGroup(e.env, i, "ordinary"), groups.System, created())
		}
		e.db.before["TakeTokens"] = func() { q.remaining = 1 }
		before := -1
		q.onSend = func() { before = len(e.rec.Calls()) }
		e.round(t)
		if before != 2 || q.sends != 1 || len(e.rec.Calls()) != 7 {
			t.Fatalf("Page after %d of %d Root messages", before, len(e.rec.Calls()))
		}
	})
	t.Run("urgent Root message during a short batch of Pages", func(t *testing.T) {
		e := roundEnv(t, 2)
		e.enqueue(t, newGroupOf(e.env, 0, "first", true), groups.System, created())
		e.round(t)
		e.rec.Reset()
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{
			Group: newGroupOf(e.env, 0, "configuration", true), Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
		q := addDirectQueue(e, 1)
		q.onSend = func() { e.enqueue(t, newGroupOf(e.env, 1, "urgent", true), groups.System, created()) }
		e.round(t)
		calls := e.rec.Calls()
		if q.sends != 1 || len(calls) != 2 || calls[0].Method != deliverytest.MethodPublish || calls[1].Method != deliverytest.MethodUpdate {
			t.Fatalf("order: %+v", calls)
		}
	})
}

// An enabled Request log takes two seconds. A Page and a Root message must
// both keep the 429 timestamp and deadline from before that wait.
func TestTelegramReceiptBeforeRecorder(t *testing.T) {
	for _, kind := range []string{"Page", "Root"} {
		for _, delay := range []int{1, 7} {
			t.Run(fmt.Sprintf("%s %ds", kind, delay), func(t *testing.T) {
				e := roundEnv(t, 0)
				q := addDirectQueue(e, 0)
				q.row.ConnectionID, q.wide = connID, true
				if kind == "Page" {
					q.remaining = 1
				} else {
					e.db.dests[destMM].typ = delivery.TypeTelegram
					e.enqueue(t, e.group(groups.StatusFiring, "disk full"), groups.System, created())
				}
				e.real.Advance(59 * time.Second)
				at, until := e.real.Now(), e.business.Now().Add(time.Duration(delay)*time.Second)
				records := 0
				a, f := telegram429Recorded(t, connID, e.svc, e.w.Lease.Clocks, delayedRecord(func() {
					e.real.Advance(2 * time.Second)
					e.business.Advance(2 * time.Second)
					records++
				}), delay)
				e.w.Adapters[delivery.TypeTelegram] = a
				e.round(t)
				if records != 1 || len(f.Requests()) != 1 || !q.limitedAt.Equal(at) || !q.holdUntil.Equal(until) {
					t.Fatalf("%d records, %d requests, receipt %v until %v, want %v until %v",
						records, len(f.Requests()), q.limitedAt, q.holdUntil, at, until)
				}
				if kind == "Page" {
					if len(q.recorded) != 1 || !q.recorded[0].Due.Equal(until) {
						t.Fatalf("Page retries %+v, want %v", q.recorded, until)
					}
				} else if next := e.only(t).next; !next.Equal(until.Add(delivery.TokenMargin)) {
					t.Fatalf("Root retry %v, want %v", next, until.Add(delivery.TokenMargin))
				}
			})
		}
	}
}

func (q *directQueue) CaptureDirectEdits(context.Context, dbgen.CaptureDirectEditsParams) (int64, error) {
	return 0, nil
}

func (q *directQueue) RenewDirectEdit(_ context.Context, p dbgen.RenewDirectEditParams) (int64, error) {
	if q.fail == "expired" || p.Owner != q.claimed.Owner {
		return 0, nil
	}
	if q.onRenew != nil {
		q.onRenew()
	}
	q.claimed.Until = p.Until
	return 1, q.failure("renew")
}

func (q *directQueue) RecordDirectEdit(_ context.Context, p dbgen.RecordDirectEditParams) (int64, error) {
	if q.fail == "late" || p.Owner != q.claimed.Owner {
		return 0, nil
	}
	if err := q.failure("record"); err != nil {
		return 0, err
	}
	q.edited = append(q.edited, p)
	return 1, nil
}

func (q *directQueue) EditDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	if q.beforeBridge != nil {
		if stop := q.beforeBridge(ctx, &m); stop != nil {
			return *stop
		}
	}
	if m.Messenger == delivery.TypeSlack {
		q.plain = append(q.plain, c.Plain)
	}
	if c.Class != outbound.ClassDelivery || c.Loudness != groups.Quiet || outbound.LinksOf(ctx).AlertGroup == 0 ||
		m.ChatID != "85296374" || m.MessageID != "41" || len(m.Message.Buttons) > 0 || !strings.HasPrefix(m.Message.Lines[1], "Resolved at ") {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	q.edits++
	if q.onSend != nil {
		q.onSend()
	}
	return q.answer
}

func (q *directQueue) LockDueDirectEdits(_ context.Context, p dbgen.LockDueDirectEditsParams) ([]dbgen.LockDueDirectEditsRow, error) {
	if p.OrgID != orgID {
		return nil, nil
	}
	// Each other head is on a different Connection and earlier than
	// the edit this queue can settle. Hidden edits take no batch slot.
	var rows []dbgen.LockDueDirectEditsRow
	var locked int64
	add := func(head dbgen.LockDueDirectEditsRow) {
		if !head.Hidden {
			// A preset Deferred models a row skipped under another lock.
			if head.Deferred || locked >= p.Lim {
				if !p.Live {
					return
				}
				head.Deferred, head.DueCount = true, 0
			} else {
				locked++
			}
		}
		rows = append(rows, head)
	}
	for _, head := range q.otherHeads {
		if !head.DueAt.After(p.Due) && !slices.Contains(p.SkipConnections, head.ConnectionID) {
			add(head)
		}
	}
	if !q.editDue || q.due.After(p.Due) || slices.Contains(p.SkipConnections, q.row.ConnectionID) {
		return rows, nil
	}
	row := dbgen.LockDueDirectEditsRow{ID: q.row.ID, UserID: q.row.UserID, AlertGroupID: q.row.ID, ConnectionID: q.row.ConnectionID, DueAt: q.due, DueCount: q.editCount}
	if q.editBlocker != nil {
		row.Blocker, row.Hidden = q.editBlocker()
	}
	add(row)
	return rows, nil
}

func (q *directQueue) LeaseDirectEdits(_ context.Context, p dbgen.LeaseDirectEditsParams) (int64, error) {
	if p.OrgID != orgID || !slices.Equal(p.Ids, []int64{q.row.ID}) || p.Owner == "" {
		return 0, errors.New("wrong edit claim")
	}
	q.editDue = false
	q.claimed.Owner, q.claimed.Until = p.Owner, p.LeaseUntil
	return 1, nil
}

func addDirectEdit(e *eventsEnv) *directQueue {
	q := addDirectQueue(e, 0)
	q.editDue = true
	q.editCount = 1
	q.row.ID, q.row.UserID = 11, 11
	q.due = e.business.Now()
	q.row.ChatID = pgtype.Text{String: q.row.Account, Valid: true}
	q.row.MessageID = pgtype.Text{String: "41", Valid: true}
	q.row.LastSentAt = q.due // edits need no spacing
	q.row.EditStatus = pgtype.Text{String: "resolved", Valid: true}
	q.row.EditAt = pgtype.Timestamptz{Time: q.due, Valid: true}
	return q
}

func TestTelegramEditBeforeCall(t *testing.T) {
	for _, tc := range []struct{ change, state, reason string }{
		{"new owner", "", ""}, {"expired at bucket", "", ""}, {"expired at commit", "", ""},
		{"cancelled", "", ""}, {"renewal failed", "", ""}, {"hold read failed", "", ""},
		{"unlinked", "none", ""}, {"moved during renewal", "failed", groups.PageNoAccountLink},
		{"chat changed", "failed", groups.PageNoAccountLink}, {"deleted Connection", "failed", groups.PageConnectionDeleted},
	} {
		t.Run(tc.change, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectEdit(e)
			q.row.ConnectionID = connID
			q.onStart = func() { t.Error("an edit started a Page send") }
			a, f := telegram429(t, connID, e.svc)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			expire := func() { e.real.Advance(e.w.Lease.Duration) }
			a.Conns = duringTelegramLookup{a.Conns, func() {
				q.holdUntil = e.business.Now().Add(time.Minute)
				switch tc.change {
				case "new owner":
					q.claimed.Owner = "another"
				case "expired at bucket":
					q.onLock = expire
				case "expired at commit":
					q.onRenew = func() { e.begin.onCommit = expire }
				case "cancelled":
					q.onHoldRead = cancel
				case "renewal failed":
					q.fail = "renew"
				case "hold read failed":
					q.fail = "held"
				case "unlinked":
					q.row.Account, q.row.Unlinked = "", true
				case "moved during renewal":
					q.onRenew = func() {
						q.row.Account = ""
						// The link moves back before settlement.
						e.begin.onCommit = func() { q.row.Account = q.row.ChatID.String }
					}
				case "chat changed":
					q.row.Account = "85296375"
				case "deleted Connection":
					q.row.Deleted = true
				}
			}}
			e.w.Adapters[delivery.TypeTelegram] = a
			if _, err := e.w.Round(ctx); err != nil && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if e.db.calls["TakeTokens"] != 1 || len(f.Requests()) != 0 || !q.limitedAt.IsZero() || len(q.recorded)+len(q.ended) != 0 {
				t.Fatal("sent an edit, recorded a hold or changed the delivered Page")
			}
			if tc.state == "" {
				if len(q.edited) != 0 {
					t.Fatalf("settled an abandoned edit: %+v", q.edited)
				}
			} else if len(q.edited) != 1 || q.edited[0].Counted || q.edited[0].State != tc.state || q.edited[0].Error.String != tc.reason {
				t.Fatalf("unexpected edit settlement: %+v", q.edited)
			}
		})
	}
}

func TestTelegramEditLease(t *testing.T) {
	e := roundEnv(t, 0)
	q := addDirectEdit(e)
	q.row.ConnectionID, q.row.Stopped = connID, true
	a, f := telegram429Recorded(t, connID, e.svc, e.w.Lease.Clocks, delayedRecord(func() {
		if e.begin.open != 0 {
			t.Error("a transaction crossed the edit request")
		}
		e.real.Advance(2 * time.Second)
	}), 7)
	if err := f.SetFault(fakeserver.Fault{Path: "/bot*/editMessageText", Status: 200, Times: 1,
		Body: `{"ok":true,"result":{"message_id":41,"chat":{"id":85296374,"type":"private"}}}`}); err != nil {
		t.Fatal(err)
	}
	a.Conns = duringTelegramLookup{a.Conns, func() { e.real.Advance(e.w.Lease.Duration - time.Second) }}
	e.w.Adapters[delivery.TypeTelegram] = a
	e.round(t)
	if len(f.Requests()) != 1 || e.db.calls["TakeTokens"] != 1 || len(q.edited) != 1 || q.edited[0].State != "edited" ||
		!q.edited[0].Counted || len(q.recorded)+len(q.ended) != 0 {
		t.Fatalf("lost an accepted edit after a slow lookup: %+v", q.edited)
	}
}

func TestTelegramPreparedEdit(t *testing.T) {
	for _, tc := range []struct{ chat, connection int }{{7, 0}, {0, 7}, {9, 7}, {7, 9}} {
		t.Run(fmt.Sprintf("chat %d Connection %d", tc.chat, tc.connection), func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectEdit(e)
			q.row.ConnectionID, q.row.Stopped, q.row.Eligible, q.row.Enabled = connID, true, false, false
			a, f := telegram429(t, connID, e.svc)
			now := e.business.Now()
			chat := now.Add(time.Duration(tc.chat) * time.Second)
			connection := now.Add(time.Duration(tc.connection) * time.Second)
			a.Conns = duringTelegramLookup{a.Conns, func() {
				q.holdUntil, q.connectionUntil = chat, connection
				q.onRenew = func() { e.begin.onCommit = func() { e.business.Advance(2 * time.Second) } }
			}}
			e.w.Adapters[delivery.TypeTelegram] = a
			e.round(t)
			if !e.business.Now().Equal(now.Add(2*time.Second)) || len(f.Requests()) != 0 || e.db.calls["TakeTokens"] != 1 ||
				!q.limitedAt.IsZero() || !q.holdUntil.Equal(chat) || len(q.edited) != 1 || len(q.recorded)+len(q.ended) != 0 {
				t.Fatalf("prepared edit: %d requests, receipt %v, records %+v", len(f.Requests()), q.limitedAt, q.edited)
			}
			due := now.Add(time.Duration(max(tc.chat, tc.connection)) * time.Second)
			if p := q.edited[0]; p.State != "due" || !p.Due.Equal(due) || p.Counted || p.FailedAt.Valid || p.Error.Valid {
				t.Fatalf("edit should wait until %v without an attempt: %+v", due, p)
			}
		})
	}
}

func TestDirectMessageEditRound(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		edits       int
		delay       time.Duration
	}{
		{"edit", "edited", 1, 0}, {"deleted", "failed", 0, 0}, {"unlink", "none", 0, 0},
		{"hold", "due", 0, 7 * time.Second}, {"busy", "due", 0, delivery.TelegramPressEditDelay}, {"limited", "due", 0, time.Second + delivery.TokenMargin},
		{"429", "due", 1, 7 * time.Second}, {"retry", "due", 1, 2 * time.Second}, {"fatal", "failed", 1, 0},
		{"budget", "failed", 1, 0}, {"removed", "none", 1, 0},
		{"moved", "failed", 0, 0}, {"changed chat", "failed", 1, 0}, {"accepted after move", "edited", 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectEdit(e)
			at := e.business.Now()
			want := at.Add(tc.delay)
			switch tc.name {
			case "deleted":
				q.row.Deleted = true
			case "unlink":
				q.row.Account, q.row.Unlinked = "", true
			case "moved":
				q.row.Account = ""
			case "accepted after move":
				q.onSend = func() { q.row.Account = "" }
			case "changed chat":
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
				q.onSend = func() { q.row.Account = "85296375" }
			case "hold":
				q.holdUntil = want
			case "busy":
				e.db.busyConns = map[int64]bool{q.row.ConnectionID: true}
			case "limited":
				e.db.buckets[bucketKey{"connection", 33}] = &fakeBucket{tokens: 1, refilled: at.Add(time.Second)}
			case "429":
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: tc.delay}}
			case "retry", "budget", "removed":
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
				if tc.name == "budget" {
					q.row.EditAttempts = delivery.TransientBudgetAttempts - 1
				}
				if tc.name == "removed" {
					q.onSend = func() { q.row.Account, q.row.Unlinked = "", true }
				}
			case "fatal":
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal, Error: "private 85296374"}}
			}
			e.round(t)
			if q.edits != tc.edits || q.sends != 0 || len(q.edited) != 1 || len(q.recorded) > 0 || len(q.ended) > 0 || strings.Contains(e.log.String(), "85296374") {
				t.Fatalf("attempts %d, edit records %+v, sends %d", q.edits, q.edited, q.sends)
			}
			p := q.edited[0]
			if p.State != tc.state || !p.Due.Equal(want) || p.Counted != (tc.edits > 0 && tc.name != "429") || p.Error.Valid != (tc.state == "failed") ||
				((tc.name == "moved" || tc.name == "changed chat") && p.Error.String != groups.PageNoAccountLink) ||
				(tc.name == "429" && !q.holdUntil.Equal(want)) || (tc.name == "budget" && p.Error.String != groups.PageDirectBudgetUsed) {
				t.Fatalf("edit %+v, want state %s and due %s", p, tc.state, want)
			}
		})
	}
}

func TestDirectMessageEditErrors(t *testing.T) {
	for _, name := range []string{"held", "TryShareUpdateLock", "TakeTokens", "renew", "expired", "late", "record"} {
		t.Run(name, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectEdit(e)
			q.fail = name
			e.db.fail[name] = errBoom
			e.round(t)
			if len(q.edited) > 0 || strings.Contains(e.log.String(), "85296374") ||
				(name == "expired" || name == "late") == strings.Contains(e.log.String(), "could not process a direct message") {
				t.Fatalf("failed edit %s was settled, leaked an account or logged incorrectly", name)
			}
		})
	}
}

func TestDirectMessageWakeAfterSend(t *testing.T) {
	for _, name := range []string{"sent", "no change", "unlinked", "moved", "retry"} {
		t.Run(name, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			before := e.db.notified
			q.onSend = func() {
				q.row.EditStatus = pgtype.Text{String: "resolved", Valid: name != "no change"}
				if name == "unlinked" || name == "moved" {
					q.row.Account, q.row.Unlinked = "", name == "unlinked"
				}
				if name == "retry" {
					q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
				}
			}
			e.round(t)
			expected := 0
			if name == "sent" || name == "moved" {
				expected = 1
			}
			if q.sends != 1 || e.db.notified-before != expected {
				t.Fatalf("sent %d, wakes %d", q.sends, e.db.notified-before)
			}
		})
	}
}

// An edit becomes due while the first configuration call holds its line.
// The other Connection can use the second worker, but the next configuration
// edit on the busy Connection must leave its last token for the direct message.
func TestDirectMessageEditBetweenConfigurationBatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := roundEnv(t, 1)
		for i := range 2 {
			e.enqueue(t, newGroup(e.env, i, "initial"), groups.System, created())
		}
		e.enqueue(t, groupOn(e.env, routeOther, 1, "initial"), groups.System, created())
		e.round(t)
		e.rec.Reset()
		for _, g := range []*groups.Group{newGroup(e.env, 0, "first"), newGroup(e.env, 1, "last"),
			groupOn(e.env, routeOther, 1, "independent")} {
			if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System, Configuration: true}); err != nil {
				t.Fatal(err)
			}
		}
		e.w.Concurrency = 2
		e.w.Store = delivery.NewTestStore(concurrentBeginner{}, e.db)
		e.db.connLimits[connID] = [2]int64{2, 2}
		e.db.buckets[bucketKey{"connection", connID}] = &fakeBucket{tokens: 2, refilled: e.business.Now()}
		q := addDirectEdit(e)
		q.editDue, q.row.ConnectionID = false, connID
		started, release := make(chan struct{}), make(chan struct{})
		first := deliverytest.OK()
		first.Then = func() { close(started); <-release }
		e.rec.Script(deliverytest.MethodUpdate, first)
		id := e.db.deliveries[0].id
		ctx := delivery.WithRoundHook(t.Context(), func(event string, row int64) {
			if event == delivery.RoundPrepared && row == id {
				<-started
				q.editDue = true
			}
		})
		var next time.Duration
		var err error
		go func() { next, err = e.w.Round(ctx) }()
		synctest.Wait()
		during := e.rec.Calls()
		close(release)
		synctest.Wait()
		if err != nil || next > 0 || len(during) != 2 || during[0].Destination.ID != destMM || during[1].Destination.ID != destOther ||
			len(e.rec.Calls()) != 2 || !q.editDue || e.db.deliveries[1].owner != "" {
			t.Fatalf("busy line: %d calls before release, %d total, edit due %t, next %s, err %v", len(during), len(e.rec.Calls()), q.editDue, next, err)
		}
		e.round(t)
		if q.edits != 1 || len(q.edited) != 1 || q.edited[0].State != "edited" || len(e.rec.Calls()) != 2 {
			t.Fatal("the direct message edit did not get the second token")
		}
		e.business.Advance(time.Second + delivery.TokenMargin)
		e.round(t)
		if calls := e.rec.Calls(); len(calls) != 3 || !strings.Contains(textOf(calls[2]), "last") {
			t.Fatal("the deferred configuration edit did not get the next token")
		}
	})
}

// An earlier Thread reply takes the only place in the live batch.
// The edit it displaced on another Connection still precedes that
// Connection's configuration edit, even with no attempts in flight.
func TestLiveReplyDisplacesDirectEdit(t *testing.T) {
	t.Run("within limit", func(t *testing.T) { checkLiveReplyDisplacesDirectEdit(t, false) })
	t.Run("past limit", func(t *testing.T) { checkLiveReplyDisplacesDirectEdit(t, true) })
}

func checkLiveReplyDisplacesDirectEdit(t *testing.T, pastLimit bool) {
	t.Helper()
	e := roundEnv(t, 1)
	e.w.Concurrency = 1
	configs := []*groups.Group{newGroup(e.env, 0, "first"), groupOn(e.env, routeOther, 1, "last")}
	threads := []*groups.Group{newGroup(e.env, 2, "reply")}
	if pastLimit {
		// A free Connection can still take its configuration turn,
		// followed by another live pass with the same waiting edits.
		configs = append(configs, newGroup(e.env, 3, "independent"))
		threads = append(threads, newGroup(e.env, 4, "another reply"))
	}
	for _, g := range slices.Concat(configs, threads) {
		e.enqueue(t, g, groups.System, created())
	}
	e.round(t)
	now := e.business.Now()
	for _, thread := range threads {
		e.enqueue(t, thread, groups.System, alertsAdded(2, groups.StatusFiring, "change"))
	}
	for _, r := range e.repliesTo(destMM) {
		r.next = now.Add(time.Second)
	}
	e.round(t)
	e.rec.Reset()
	for _, g := range configs {
		g.Title = "configuration"
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	e.db.connLimits[connOther] = [2]int64{1, 1}
	e.db.buckets[bucketKey{"connection", connOther}] = &fakeBucket{tokens: 1, refilled: now}
	q := addDirectEdit(e)
	q.row.ConnectionID, q.due = connOther, now.Add(2*time.Second)
	if pastLimit {
		q.otherHeads = []dbgen.LockDueDirectEditsRow{{ID: 14, UserID: 14, ConnectionID: 14, DueAt: now.Add(1500 * time.Millisecond)}}
	}
	answer := deliverytest.OK()
	answer.Then = func() { e.business.Advance(2 * time.Second) }
	e.rec.Script(deliverytest.MethodUpdate, answer)
	before := e.db.calls["ClaimDueReplies"]
	next := e.round(t)
	calls := e.rec.Calls()
	claims := e.db.calls["ClaimDueReplies"] - before
	if next > 0 || !q.editDue || q.edits != 0 || claims != 1+len(threads) || len(calls) != 2*len(threads) {
		t.Fatalf("next %s, edit due %t, edits %d, reply claims %d, calls %d", next, q.editDue, q.edits, claims, len(calls))
	}
	for i := range threads {
		if calls[2*i].Method != deliverytest.MethodUpdate || calls[2*i].Destination.ID != destMM ||
			calls[2*i+1].Method != deliverytest.MethodReply {
			t.Fatalf("expected an independent configuration edit and one reply in batch %d", i)
		}
	}
	// Another replica settles the earlier head before this round.
	q.otherHeads = nil
	e.round(t)
	if len(q.edited) != 1 || q.edited[0].State != "edited" || e.rec.Count(deliverytest.MethodUpdate) != len(threads) {
		t.Fatal("the displaced edit did not get the last token on the next round")
	}
	e.business.Advance(time.Second + delivery.TokenMargin)
	e.round(t)
	if calls := e.rec.Calls(); len(calls) != 2*len(threads)+1 || calls[len(calls)-1].Destination.ID != destOther {
		t.Fatal("configuration edit did not get the token after refill")
	}
}

// A reply and an edit on one Connection can occupy both places in
// the SQL result. They take only one turn. Fill the remaining place
// before configuration can take the other Connection's only token.
func TestLiveReplyFillsIndependentTurn(t *testing.T) {
	for _, tc := range []struct {
		name         string
		firstReplies int
		firstEdit    time.Duration
		otherEdit    time.Duration
	}{
		{"displaced edit", 1, 2 * time.Second, 0},
		{"reply wins tie", 1, time.Second, 0},
		{"several replies before edit", 3, 2 * time.Second, 0},
		{"independent edit first", 1, 2 * time.Second, 2500 * time.Millisecond},
		{"independent reply ties", 3, time.Second, 3 * time.Second},
		{"independent reply first", 1, 2 * time.Second, 4 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := roundEnv(t, 2)
			e.w.Concurrency = 1
			configs := []*groups.Group{newGroup(e.env, 0, "first"), newGroup(e.env, 1, "second"),
				groupOn(e.env, routeOther, 2, "last")}
			threads := []*groups.Group{groupOn(e.env, routeOther, 3, "independent")}
			for i := range tc.firstReplies {
				threads = append(threads, newGroup(e.env, 4+i, "early"))
			}
			for _, g := range slices.Concat(configs, threads) {
				e.enqueue(t, g, groups.System, created())
			}
			e.round(t)
			now := e.business.Now()
			for _, g := range threads {
				e.enqueue(t, g, groups.System, alertsAdded(2, groups.StatusFiring, "change"))
			}
			for _, r := range e.repliesTo(destMM) {
				r.next = now.Add(time.Second)
			}
			for _, r := range e.repliesTo(destOther) {
				r.next = now.Add(3 * time.Second)
			}
			e.round(t)
			e.rec.Reset()
			for _, g := range configs {
				g.Title = "configuration"
				if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System, Configuration: true}); err != nil {
					t.Fatal(err)
				}
			}
			e.db.connLimits[connOther] = [2]int64{1, 1}
			e.db.buckets[bucketKey{"connection", connOther}] = &fakeBucket{tokens: 1, refilled: now}
			q := addDirectEdit(e)
			q.row.ConnectionID, q.due, q.editDue = connOther, now.Add(tc.otherEdit), tc.otherEdit > 0
			q.otherHeads = []dbgen.LockDueDirectEditsRow{{ID: 14, UserID: 14, ConnectionID: connID, DueAt: now.Add(tc.firstEdit)}}
			answer := deliverytest.OK()
			answer.Then = func() { e.business.Advance(4 * time.Second) }
			e.rec.Script(deliverytest.MethodUpdate, answer)
			before := e.db.calls["ClaimDueReplies"]
			e.round(t)
			calls := e.rec.Calls()
			claims := e.db.calls["ClaimDueReplies"] - before
			if claims > 3 || len(calls)+q.edits != 4 || e.rec.Count(deliverytest.MethodUpdate) != 2 ||
				calls[2].Method != deliverytest.MethodReply || calls[2].Destination.ID != destMM {
				t.Fatalf("two turns after two configuration edits: %d claims, %d calls, %d edits", claims, len(calls), q.edits)
			}
			if tc.otherEdit > 0 && tc.otherEdit < 3*time.Second {
				if q.edits != 1 {
					t.Fatal("the earlier independent edit missed its turn")
				}
			} else if q.edits != 0 || calls[3].Method != deliverytest.MethodReply || calls[3].Destination.ID != destOther {
				t.Fatal("the independent reply missed its turn")
			}
		})
	}
}

// The live claim sees just one head on a free Connection. Finishing it
// exposes a second edit of the same person ahead of configuration work.
func TestDirectMessageEditsOnFreeConnectionBetweenConfigurationBatches(t *testing.T) {
	e := roundEnv(t, 2)
	e.w.Concurrency = 1
	configs := []*groups.Group{newGroup(e.env, 0, "initial"), newGroup(e.env, 1, "initial"),
		groupOn(e.env, routeOther, 1, "initial")}
	for _, g := range configs {
		e.enqueue(t, g, groups.System, created())
	}
	e.round(t)
	e.rec.Reset()
	for _, g := range configs {
		g.Title = "configuration"
		if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System, Configuration: true}); err != nil {
			t.Fatal(err)
		}
	}
	e.db.connLimits[connOther] = [2]int64{2, 2}
	e.db.buckets[bucketKey{"connection", connOther}] = &fakeBucket{tokens: 2, refilled: e.business.Now()}
	q := addDirectEdit(e)
	q.editDue, q.row.ConnectionID = false, connOther
	first := deliverytest.OK()
	first.Then = func() { q.editDue, q.editCount = true, 2 }
	e.rec.Script(deliverytest.MethodUpdate, first)
	q.onSend = func() {
		if q.edits == 1 {
			q.row.ID, q.editDue, q.editCount = 12, true, 1
		}
	}
	if next := e.round(t); next > 0 || q.edits != 1 || !q.editDue || e.rec.Count(deliverytest.MethodUpdate) != 2 {
		t.Fatalf("live batch: next %s, edits %d, due %t, configuration edits %d", next, q.edits, q.editDue, e.rec.Count(deliverytest.MethodUpdate))
	}
	e.round(t)
	if len(q.edited) != 2 || q.edited[0].ID != 11 || q.edited[1].ID != 12 ||
		q.edited[0].State != "edited" || q.edited[1].State != "edited" || e.rec.Count(deliverytest.MethodUpdate) != 2 {
		t.Fatalf("two tokens: edits %+v, configuration edits %d", q.edited, e.rec.Count(deliverytest.MethodUpdate))
	}
	e.business.Advance(time.Second + delivery.TokenMargin)
	e.round(t)
	if calls := e.rec.Calls(); len(calls) != 3 || calls[2].Destination.ID != destOther {
		t.Fatal("configuration edit did not get the token after refill")
	}
}

// Busy direct message edits must leave room in the live batch for a
// free Connection. Its last tokens go to replies or an earlier eligible
// edit, even with configuration edits competing on every Connection.
func TestLiveReplyBatchPastBusyEdits(t *testing.T) {
	for _, tc := range []struct {
		name      string
		batch     int32
		busy      int
		editAfter time.Duration
		early     string
	}{
		{"one busy", 1, 1, 0, ""}, {"two busy", 1, 2, 0, ""}, {"two replies", 2, 2, 0, ""},
		{"eligible edit first", 1, 2, time.Second, ""}, {"reply wins tie", 1, 1, 2 * time.Second, ""},
		{"busy locked head", 1, 1, 0, "locked"}, {"busy hidden head", 1, 1, 0, "hidden"},
		{"busy beyond limit", 1, 1, 0, "deferred"}, {"free skipped head", 1, 1, 0, "skipped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := roundEnv(t, tc.batch)
				// One Destination per busy Connection and one more
				// with an edit hidden by another replica's send.
				var heads []dbgen.LockDueDirectEditsRow
				var configs []*groups.Group
				now := e.business.Now()
				for i := range tc.busy + 1 {
					id, route := int64(14+i), int64(4+i)
					dest := *e.db.dests[destOther]
					dest.id, dest.publicID, dest.connection = id, fmt.Sprintf("DS%012d", id), &id
					e.db.dests[id] = &dest
					e.db.routes[route], e.db.routeDests[route] = e.db.routes[routeOther], []int64{id}
					g := groupOn(e.env, route, 50+i, "initial")
					e.enqueue(t, g, groups.System, created())
					configs = append(configs, g)
					heads = append(heads, dbgen.LockDueDirectEditsRow{ID: id, ConnectionID: id, UserID: id, DueAt: now})
				}
				heads[tc.busy].Blocker, heads[tc.busy].Hidden = "other replica", true
				free := groupOn(e.env, routeOther, 1, "initial")
				e.enqueue(t, free, groups.System, created())
				configs = append(configs, free)
				var threads []*groups.Group
				for i := range int(tc.batch) {
					g := groupOn(e.env, routeOther, 10+i, "reply")
					e.enqueue(t, g, groups.System, created())
					threads = append(threads, g)
				}
				advance := 2 * time.Second
				earlyDest := int64(14)
				var remaining []dbgen.LockDueDirectEditsRow
				if tc.early != "" {
					// A reply due at +1 must leave the slot to the free
					// Connection at +2. Its own line is busy or has a
					// yet earlier edit the claim skipped under a lock.
					advance = 5 * time.Second
					route := int64(4)
					head := heads[0]
					heads = heads[1:]
					head.DueAt = now.Add(advance)
					switch tc.early {
					case "hidden":
						head.Hidden, head.Blocker = true, "other replica"
					case "deferred":
						// The batch and the extra slot for the busy
						// Connection both fill before its edit at +5.
						remaining = append(slices.Clone(heads), head)
						for i := range 2 {
							id := int64(20 + i)
							heads = append(heads, dbgen.LockDueDirectEditsRow{ID: id, ConnectionID: id, UserID: id,
								DueAt: now.Add(time.Duration(3+i) * time.Second)})
						}
					case "skipped":
						route, earlyDest = routeID, destMM
						heads = append(heads, dbgen.LockDueDirectEditsRow{ID: 20, ConnectionID: connID, UserID: 20,
							DueAt: now.Add(500 * time.Millisecond), Deferred: true})
					}
					heads = append(heads, head)
					g := groupOn(e.env, route, 100, "early")
					e.enqueue(t, g, groups.System, created())
					threads = append(threads, g)
				}
				e.round(t)
				for _, g := range threads {
					e.enqueue(t, g, groups.System, alertsAdded(2, groups.StatusFiring, "change"))
				}
				for _, r := range e.repliesTo(destOther) {
					r.next = now.Add(2 * time.Second)
				}
				for _, r := range e.repliesTo(earlyDest) {
					r.next = now.Add(time.Second)
				}
				e.round(t)
				e.rec.Reset()
				for _, g := range configs {
					g.Title = "configuration"
					if err := e.svc.Enqueue(t.Context(), nil, groups.Rendering{Group: g, Actor: groups.System, Configuration: true}); err != nil {
						t.Fatal(err)
					}
				}
				e.w.Concurrency = tc.busy + 1
				e.w.Store = delivery.NewTestStore(concurrentBeginner{}, e.db)
				e.db.connLimits[connOther] = [2]int64{int64(tc.batch), 1}
				q := addDirectEdit(e)
				q.editDue, q.row.ConnectionID, q.due = false, connOther, now.Add(tc.editAfter)
				if remaining != nil {
					// Another replica settles both earlier edits while
					// the reply holds the last worker slot.
					reply := deliverytest.OK()
					reply.Then = func() { q.otherHeads = remaining }
					e.rec.Script(deliverytest.MethodReply, reply)
				}
				started, release := make(chan struct{}), make(chan struct{})
				for range tc.busy {
					answer := deliverytest.OK()
					answer.Then = func() { started <- struct{}{}; <-release }
					e.rec.Script(deliverytest.MethodUpdate, answer)
				}
				last := e.db.deliveries[tc.busy-1].id
				ctx := delivery.WithRoundHook(t.Context(), func(event string, id int64) {
					if event == delivery.RoundPrepared && id == last {
						for range tc.busy {
							<-started
						}
						q.otherHeads, q.editDue = heads, tc.editAfter > 0
						e.business.Advance(advance)
					}
				})
				var err error
				go func() { _, err = e.w.Round(ctx) }()
				synctest.Wait()
				var replies int
				for _, call := range e.rec.Calls() {
					if call.Method == deliverytest.MethodReply && call.Destination.ID == destOther {
						replies++
					}
				}
				close(release)
				synctest.Wait()
				wantReplies, wantEdits := int(tc.batch), 0
				if tc.editAfter == time.Second {
					wantReplies, wantEdits = 0, 1
				}
				if err != nil || replies != wantReplies || q.edits != wantEdits || e.rec.Count(deliverytest.MethodUpdate) != tc.busy {
					t.Fatalf("while busy: replies %d/%d, direct edits %d/%d, configuration calls %d/%d, err %v",
						replies, wantReplies, q.edits, wantEdits, e.rec.Count(deliverytest.MethodUpdate), tc.busy, err)
				}
			})
		})
	}
}

// Each completion exposes another head while the clock stays still.
// The round must stop after the two edits due when the visit began.
func TestDirectMessageEditBoundedVisit(t *testing.T) {
	e := roundEnv(t, 0)
	e.w.Batch, e.w.Concurrency = 8, 4
	e.w.Store = delivery.NewTestStore(concurrentBeginner{}, e.db)
	q := addDirectEdit(e)
	q.editCount = 2
	q.onSend = func() { q.editDue = q.edits < 3 }
	e.round(t)
	if q.edits != 2 || len(q.edited) != 2 || !q.editDue {
		t.Fatalf("private edits %d, recorded %d, more due %t", q.edits, len(q.edited), q.editDue)
	}
}

// The live attempt and the lease must match exactly. An abandoned
// lease with the same worker name cannot cause another claim in a loop.
func TestDirectMessageEditBehindSend(t *testing.T) {
	for _, name := range []string{"released", "abandoned", "foreign", "waiting Page"} {
		t.Run(name, func(t *testing.T) {
			e := roundEnv(t, 8)
			e.w.Concurrency = 4
			e.w.Store = delivery.NewTestStore(concurrentBeginner{}, e.db)
			q := addDirectEdit(e)
			q.row.LastSentAt = time.Time{}
			q.next, q.remaining = 10, 1
			release := make(chan struct{})
			q.onSend = func() { <-release }
			reads := 0
			q.editBlocker = func() (string, bool) {
				reads++
				if reads == 1 {
					close(release)
				}
				if reads > 2 {
					return "", false
				}
				if name == "foreign" {
					return e.w.Lease.Owner + "/another", true
				}
				if reads == 1 || name == "abandoned" {
					return q.claimed.Owner, true
				}
				return "", name == "waiting Page"
			}
			e.round(t)
			wantReads, wantEdits := 2, 0
			if name == "released" {
				wantEdits = 1
			}
			if name == "foreign" {
				wantReads = 1
			}
			if q.sends != 1 || q.edits != wantEdits || reads != wantReads {
				t.Fatalf("sends %d, edits %d/%d, reads %d/%d", q.sends, q.edits, wantEdits, reads, wantReads)
			}
		})
	}
}

// Only one of two due Pages can start. A third arrives at the same
// clock instant. Releasing the first must give the second its turn
// before comparing edits again without extending the original drain.
func TestDirectMessageEditResumesPages(t *testing.T) {
	e := roundEnv(t, 8)
	e.w.Concurrency = 4
	e.w.Store = delivery.NewTestStore(concurrentBeginner{}, e.db)
	q := addDirectEdit(e)
	q.row.LastSentAt = time.Time{}
	q.next, q.remaining, q.behindLease = 10, 1, 1
	q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
	release := make(chan struct{})
	q.onSend = func() { <-release }
	reads := 0
	q.editBlocker = func() (string, bool) {
		reads++
		if reads == 1 {
			q.remaining, q.behindLease = 2, 0
			close(release)
			return q.claimed.Owner, true
		}
		if q.remaining != 1 {
			t.Errorf("before comparing edits again, %d Pages left, want 1", q.remaining)
		}
		return "", true
	}
	e.round(t)
	if q.sends != 2 || q.edits != 0 || reads != 2 {
		t.Fatalf("sends %d, edits %d, reads %d", q.sends, q.edits, reads)
	}
}

const bridgePageInfo = `{"capabilities":{"direct_messages":{"pages":true,"bot_can_start":true}}}`

// The worker holds an old copy of info. The adapter refreshes it from the
// fake bridge before sending a Page through its real client.
type pageTargets struct {
	bridge.Targets
	conn   bridge.Conn
	onInfo func(bridge.Info)
}

func (p pageTargets) BridgeConnection(context.Context, int64) (bridge.Conn, error) {
	return p.conn, nil
}

func (p pageTargets) BridgeInfo(ctx context.Context, c bridge.Conn, class outbound.Class) (bridge.Info, bridge.Result) {
	info, result := c.Client.GetInfo(ctx, class)
	if result.OK() {
		p.onInfo(info)
	}
	return info, result
}

type pageKeys struct{ buttons.Keys }

func (pageKeys) Sign(keyring.Purpose, []byte) ([]byte, string, error) {
	return make([]byte, 32), "k-0123456789abcdef", nil
}

// Keep the same versioned copy across rounds, including the stale value
// returned with a failed refresh.
type profileWindowTargets struct {
	bridge.Targets
	conn   bridge.Conn
	cache  *bridge.InfoCache
	stored bridge.Stored
	save   func(context.Context, bridge.Stored) error
}

func (p *profileWindowTargets) BridgeTarget(context.Context, int64) (bridge.Target, error) {
	return bridge.Target{Conn: p.conn, ChannelID: fakebridge.ChannelAlerts}, nil
}

func (p *profileWindowTargets) BridgeInfo(ctx context.Context, c bridge.Conn, class outbound.Class) (bridge.Info, bridge.Result) {
	return p.cache.Info(ctx, c, class)
}

func (p *profileWindowTargets) StoredInfo(context.Context, bridge.Conn) (bridge.Stored, bool, error) {
	return p.stored, !p.stored.ReadAt.IsZero(), nil
}

func (p *profileWindowTargets) StoreInfo(ctx context.Context, _ bridge.Conn, _, next bridge.Stored) (bool, error) {
	if p.save != nil {
		if err := p.save(ctx, next); err != nil {
			return false, err
		}
	}
	p.stored = next
	return true, nil
}

func profileWindowBridge(t *testing.T, w *delivery.Worker, connection int64) (*fakebridge.Fake, *profileWindowTargets) {
	t.Helper()
	f := fakebridge.New()
	if err := f.Start(t.Context(), "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close(context.WithoutCancel(t.Context())) })
	policy, err := outbound.ParsePolicy("standard", []string{"127.0.0.0/8"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	clocks := w.Lease.Clocks
	client, err := bridge.NewClient(bridge.Network{Policy: outbound.StaticPolicy(policy), Real: clocks.Real, Log: w.Log},
		bridge.Settings{BaseURL: f.URL(), Token: fakebridge.Token, Business: clocks.Business})
	if err != nil {
		t.Fatal(err)
	}
	targets := &profileWindowTargets{conn: bridge.Conn{ID: connection, Version: 1, Client: client}}
	targets.cache = bridge.NewInfoCache(targets, clocks.Business, 0, w.Log)
	w.Adapters[delivery.TypeBridge] = &bridge.Adapter{Targets: targets}
	return f, targets
}

func profileWindowRoot(title string) []byte {
	m := messages.Message{Kind: messages.KindRoot, Language: "en", Colour: messages.ColourFiring,
		Blocks: []messages.ProfileBlock{
			{ID: "heading", Kind: "heading", Header: &messages.HeaderBlock{Status: messages.ColourFiring,
				Text: title, URL: "https://muster.example.org/alert-groups/AGAAAAAAAAAA21", Color: "#abcdef", Emoji: "🔴"}},
			{ID: "body", Kind: "custom_text", Text: "Disk full"},
		}}
	return m.StoredMessage()
}

// A stored version-one Root with a reusable plan. Only the frame's
// buttons change during the info read, so both versions share the plan.
func storedBridgeRoot(t *testing.T) messages.Message {
	t.Helper()
	m, err := messages.ReadStoredMessage(profileWindowRoot("Disk"))
	if err != nil {
		t.Fatal(err)
	}
	m.Buttons = []messages.Button{
		{Command: buttons.CommandAcknowledge, Label: "Ack", ActionID: "action-ack", KeyID: "key"},
		{Command: buttons.CommandResolve, Label: "Resolve", ActionID: "action-resolve", KeyID: "key"},
	}
	plan := struct {
		Version  int
		Format   messages.Markup
		Number   int64
		Checksum uint32
	}{Version: 1, Format: messages.MarkupCommonMark, Number: 7}
	dict, err := json.Marshal(struct {
		Plan     any
		Blocks   []messages.ProfileBlock
		Required *messages.ServiceBlock
	}{plan, m.Blocks, m.RequiredService})
	if err != nil {
		t.Fatal(err)
	}
	plan.Checksum = crc32.ChecksumIEEE(dict)
	data, err := json.Marshal(struct {
		messages.Message
		Plan any `json:"_profile"`
	}{m, plan})
	if err != nil {
		t.Fatal(err)
	}
	root, err := messages.ReadStoredMessage(data)
	if err != nil || !root.HasProfile() {
		t.Fatalf("stored Bridge Root: %v", err)
	}
	return root
}

// Hash the Quiet envelope independently of the worker's comparison.
func bridgeQuietHash(t *testing.T, m messages.Message, info bridge.Info) []byte {
	t.Helper()
	target := bridge.DeliveryProfileRequest(delivery.Destination{Connection: new(int64(connID)), BridgeInfo: string(info.Raw)})
	wire, err := json.Marshal(target.NativePayload(messages.ProfilePreview{Message: m}))
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(wire)
	return hash[:]
}

func TestBridgeProfileFirstPublication(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		refresh, hidden, broken, fail bool
	}{
		{name: "first info"},
		{name: "visible refresh", refresh: true},
		{name: "hidden refresh", refresh: true, hidden: true},
		{name: "unreadable refresh", refresh: true, broken: true},
		{name: "edit write failure", refresh: true, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, d, _ := pendingBridge(t)
			f, targets := profileWindowBridge(t, e.w, connID)
			if tc.hidden {
				config := f.Config()
				config.Capabilities.Buttons, config.Capabilities.ThreadMessages = nil, nil
				config.Capabilities.StructuredBlocks = new(true)
				if err := f.SetConfig(config); err != nil {
					t.Fatal(err)
				}
			}
			first := storedBridgeRoot(t)
			cold := bridgeQuietHash(t, first, bridge.Info{})
			d.payload, d.hash = first.StoredMessage(), cold
			writes := e.db.calls["SetDesired"]
			current := first
			if tc.refresh {
				current.Buttons = first.Buttons[:1]
				payload := current.StoredMessage()
				if tc.broken {
					payload = []byte(`{"_profile":{"Version":1}}`)
				}
				targets.save = func(ctx context.Context, _ bridge.Stored) error {
					return e.db.RefreshDesiredMessage(ctx, dbgen.RefreshDesiredMessageParams{OrgID: orgID, ID: d.id,
						DesiredHash: cold, DesiredPayload: payload, DesiredText: current.Text()})
				}
			}
			if tc.fail {
				e.db.fail["SetDesired"] = errBoom
			}
			e.round(t)
			if tc.fail {
				if e.db.calls["SetDesired"] != writes+1 || !strings.Contains(e.log.String(), `"event":"delivery_work_failed"`) ||
					!strings.Contains(e.log.String(), "queue the refreshed Bridge profile: boom") || len(e.db.events) != 0 {
					t.Fatalf("lost write failure: %s, events %+v", e.log, e.db.events)
				}
				return
			}
			e.round(t)
			want, edits := first, 0
			if tc.refresh && !tc.hidden && !tc.broken {
				want, edits = current, 1
			}
			expected := bridgeQuietHash(t, want, targets.stored.Info)
			posts := f.Messages()
			if len(posts) != 1 || len(posts[0].Edits) != edits || len(f.Requests()) != 2+edits ||
				d.publications != 1 || d.state != "delivered" || d.version != int64(1+edits) || d.actualVersion != d.version ||
				e.db.calls["SetDesired"] != writes+edits || bytes.Equal(expected, cold) ||
				!bytes.Equal(d.hash, expected) || !bytes.Equal(d.actualHash, expected) {
				t.Fatalf("delivery %+v, requests %+v, log %s", d, f.Requests(), e.log)
			}
			posted := posts[0].Envelope.Buttons
			if tc.hidden && len(posted) != 0 || !tc.hidden && (len(posted) != 2 || posted[1].Data != "action-resolve") {
				t.Fatalf("first POST buttons %+v", posted)
			}
			if edits == 1 {
				edit := posts[0].Edits[0]
				if len(edit.Buttons) != 1 || edit.Buttons[0].Data != "action-ack" || f.Requests()[2].Method != http.MethodPatch {
					t.Fatalf("unexpected refresh %+v", edit)
				}
			}
		})
	}
}

// A successful Publication stays accepted even if the worker cannot
// project the stored plan with the target returned by the adapter.
func TestBridgeProfilePublicationProjectionFailure(t *testing.T) {
	e, d, _ := pendingBridge(t)
	m := storedBridgeRoot(t)
	cold := bridgeQuietHash(t, m, bridge.Info{})
	d.payload, d.hash = m.StoredMessage(), cold
	target := bridge.DeliveryProfileRequest(delivery.Destination{})
	target.Format = messages.MarkupHTML
	e.rec.Script(deliverytest.MethodPublish, deliverytest.Answer{Outcome: delivery.Outcome{
		Kind: delivery.OutcomeOK, MessageID: "accepted", PublishedProfile: &target}})
	e.round(t)
	e.round(t)
	if d.state != "delivered" || d.messageID == nil || *d.messageID != "accepted" || d.publications != 1 ||
		!bytes.Equal(d.actualHash, cold) || !bytes.Equal(d.hash, cold) || callMethods(e.rec.Calls()) != "publish" {
		t.Fatalf("after projection failure: %+v, calls %+v", d, e.rec.Calls())
	}
}

// Lose the record after the fake accepted the first POST. Its replay
// acknowledges that POST, even though the retry now carries fewer buttons.
func TestBridgeProfilePublicationReplay(t *testing.T) {
	e, d, _ := pendingBridge(t)
	f, targets := profileWindowBridge(t, e.w, connID)
	m := storedBridgeRoot(t)
	d.payload, d.hash = m.StoredMessage(), bridgeQuietHash(t, m, bridge.Info{})
	e.db.fail["RecordDelivered"] = errBoom
	e.round(t)
	if d.started == nil || d.messageID != nil || len(f.Messages()) != 1 || len(f.Messages()[0].Envelope.Buttons) != 2 {
		t.Fatalf("first POST: %+v, delivery %+v", f.Requests(), d)
	}
	delete(e.db.fail, "RecordDelivered")
	m.Buttons = m.Buttons[:1]
	want := bridgeQuietHash(t, m, targets.stored.Info)
	if _, err := e.db.SetDesired(t.Context(), dbgen.SetDesiredParams{OrgID: orgID, ID: d.id, Open: true,
		DesiredPayload: m.StoredMessage(), DesiredHash: want, DesiredText: m.Text(), Now: e.business.Now()}); err != nil {
		t.Fatal(err)
	}
	e.real.Advance(delivery.Lease)
	e.round(t)
	if d.state != "pending" || d.actualHash != nil || d.actualVersion != 0 || d.possibleDuplicate ||
		d.publications != 1 || d.messageID == nil || *d.messageID != "m1" || !bytes.Equal(d.hash, want) {
		t.Fatalf("replayed POST: %+v, delivery %+v", f.Requests(), d)
	}
	e.round(t)
	req, posts := f.Requests(), f.Messages()
	if len(req) != 4 || req[1].Method != http.MethodPost || req[2].Method != http.MethodPost ||
		req[3].Method != http.MethodPatch || req[3].Path != "/v1/messages/m1" || len(posts) != 1 ||
		len(posts[0].Edits) != 1 || len(posts[0].Edits[0].Buttons) != 1 || posts[0].Edits[0].Buttons[0].Data != "action-ack" ||
		d.state != "delivered" || d.actualVersion != 2 || !bytes.Equal(d.actualHash, want) {
		t.Fatalf("after replay: %+v, delivery %+v", req, d)
	}
}

func TestBridgeProfileWindowBatch(t *testing.T) {
	for _, batch := range []int32{1, 2} {
		t.Run(fmt.Sprintf("batch %d", batch), func(t *testing.T) {
			e, _, _ := backlog(t, 2, batch)
			f, _ := profileWindowBridge(t, e.w, connID)
			e.db.dests[destMM].typ = delivery.TypeBridge
			e.db.buckets[bucketKey{"destination", destMM}] = &fakeBucket{tokens: 5, refilled: e.business.Now()}
			for _, d := range e.db.deliveries[:2] {
				d.payload = profileWindowRoot("annotated")
			}
			if err := f.SetFault(fakeserver.Fault{Path: "/v1/info", Times: 1, Status: 429, RetryAfterSeconds: 7,
				ContentType: "application/problem+json", Body: `{"class":"rate_limited","scope":"channel"}`}); err != nil {
				t.Fatal(err)
			}
			e.round(t)
			if req := f.Requests(); len(req) != 1 || req[0].Path != "/v1/info" || req[0].Method != http.MethodGet {
				t.Fatalf("unexpected requests in one batch %+v", req)
			}
			due := e.business.Now().Add(7*time.Second + delivery.TokenMargin)
			for i, d := range e.db.deliveries[:2] {
				if i >= int(batch) {
					// The first refusal must skip the next claim entirely.
					due = e.business.Now()
				}
				if d.state != "pending" || d.owner != "" || d.attempts != 0 || !d.next.Equal(due) {
					t.Fatalf("unexpected claimed edit %+v, want due %v", d, due)
				}
			}
		})
	}
}

func TestBridgeProfileWindowRefresh(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bucket bucketKey
		fault  fakeserver.Fault
	}{
		{"bot", bucketKey{"connection", connID}, fakeserver.Fault{Status: 429, RetryAfterSeconds: 7, Body: `{"class":"rate_limited","scope":"bot"}`}},
		{"channel", bucketKey{"destination", destMM}, fakeserver.Fault{Status: 429, RetryAfterSeconds: 7, Body: `{"class":"rate_limited","scope":"channel"}`}},
		{"absent", bucketKey{"destination", destMM}, fakeserver.Fault{Status: 429, RetryAfterSeconds: 7, Body: `{"class":"rate_limited"}`}},
		{"forbidden", bucketKey{}, fakeserver.Fault{Status: 403, Body: `{"class":"forbidden","detail":"refused"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, d, _ := pendingBridge(t)
			f, targets := profileWindowBridge(t, e.w, connID)
			d.payload = profileWindowRoot("a")
			e.round(t)
			if d.state != "delivered" || d.messageID == nil || *d.messageID != "m1" || len(f.Messages()) != 1 ||
				targets.stored.ReadAt.IsZero() || !targets.stored.Info.Limits.EditMaxAgeSeconds.IsNull() {
				t.Fatalf("initial Publication %+v, requests %+v", d, f.Requests())
			}
			e.business.Advance(bridge.DefaultInfoMaxAge)
			e.retitled(t, groups.StatusFiring, "b", 2)
			d.payload = profileWindowRoot("b")
			f.ResetRequests()
			fault := tc.fault
			fault.Path, fault.Times, fault.ContentType = "/v1/info", 1, "application/problem+json"
			if err := f.SetFault(fault); err != nil {
				t.Fatal(err)
			}
			checkDeferred := func() {
				t.Helper()
				req := f.Requests()
				if len(req) != 1 || req[0].Method != http.MethodGet || req[0].Path != "/v1/info" ||
					d.state != "pending" || d.messageID == nil || *d.messageID != "m1" || d.publications != 1 || d.attempts != 0 {
					t.Fatalf("unexpected refresh %+v, requests %+v", d, req)
				}
			}
			e.round(t)
			checkDeferred()
			ds := e.db.dests[destMM]
			if fault.Status == http.StatusForbidden {
				if ds.health != "broken" || ds.brokenCause == nil || *ds.brokenCause != "fatal" {
					t.Fatalf("forbidden info %+v", ds)
				}
				e.round(t)
				checkDeferred()
				return
			}
			until := e.business.Now().Add(7 * time.Second)
			b := e.db.buckets[tc.bucket]
			if ds.health != "healthy" || b == nil || !b.refilled.Equal(until) || !d.next.Equal(until.Add(delivery.TokenMargin)) {
				t.Fatalf("lost hold %+v, delivery %+v", b, d)
			}
			e.business.Advance(time.Second)
			e.retitled(t, groups.StatusFiring, "c", 3)
			d.payload = profileWindowRoot("c")
			if d.next.After(e.business.Now()) {
				t.Fatal("updated Desired state did not become due")
			}
			// Another replica has no memo of the first worker's refusal.
			w := e.w
			e.w = &delivery.Worker{Store: w.Store, Lease: w.Lease, Organizations: w.Organizations,
				Adapters: w.Adapters, Renderer: w.Renderer, Log: w.Log, Concurrency: 1}
			e.w.Lease.Owner = "r2"
			takes := e.db.calls["TakeTokens"]
			e.round(t)
			checkDeferred()
			if !d.next.Equal(until.Add(delivery.TokenMargin)) || e.db.calls["TakeTokens"] != takes {
				t.Fatalf("unexpected reservation during the hold %+v", d)
			}
			e.business.Set(until.Add(-time.Nanosecond))
			e.round(t)
			checkDeferred()
			e.business.Set(d.next)
			e.round(t)
			req := f.Requests()
			ms := f.Messages()
			if len(req) != 3 || req[1].Method != http.MethodGet || req[1].Path != "/v1/info" ||
				req[2].Method != http.MethodPatch || req[2].Path != "/v1/messages/m1" || d.state != "delivered" ||
				len(ms) != 1 || len(ms[0].Edits) != 1 || ms[0].Edits[0].Title != "c" || e.db.calls["TakeTokens"] != takes+1 {
				t.Fatalf("unexpected recovery %+v, requests %+v", d, req)
			}
		})
	}
}

// The Bridge can still have the Root even when getInfo responds with a
// problem class reserved for a missing message.
type goneInfoTargets struct{ bridge.Targets }

func (goneInfoTargets) BridgeTarget(context.Context, int64) (bridge.Target, error) {
	return bridge.Target{Conn: bridge.Conn{ID: connID}, ChannelID: "alerts"}, nil
}

func (goneInfoTargets) BridgeInfo(context.Context, bridge.Conn, outbound.Class) (bridge.Info, bridge.Result) {
	return bridge.Info{}, bridge.Result{Status: http.StatusNotFound, Classification: bridge.Classification{Class: bridge.ClassGone}}
}

func TestBridgeInfoGoneKeepsPublication(t *testing.T) {
	for _, method := range []string{deliverytest.MethodUpdate, deliverytest.MethodReply} {
		t.Run(method, func(t *testing.T) {
			e, d, healthy := publishedWindowed(t)
			e.w.Adapters[delivery.TypeBridge] = &bridge.Adapter{Targets: goneInfoTargets{}}
			if method == deliverytest.MethodReply {
				e.takeover(t, 2)
			} else {
				e.retitled(t, groups.StatusFiring, "b", 2)
			}
			e.round(t)
			if d.republished || d.publications != 1 || d.messageID == nil || *d.messageID != "m1" ||
				d.anchorID == nil || *d.anchorID != "t-1" || !slices.Equal(e.eventKinds(), []string{"not_delivered"}) {
				t.Fatalf("getInfo changed the Publication: %+v, events %v", d, e.eventKinds())
			}

			// Once info recovers, another event must use the original
			// address without a Publication or a new Thread.
			e.w.Adapters[delivery.TypeBridge] = healthy
			if method == deliverytest.MethodReply {
				if len(e.db.replies) != 1 || e.db.replies[0].state != "not_delivered" {
					t.Fatalf("unexpected Thread queue %+v", e.db.replies)
				}
				e.takeover(t, 3)
			} else {
				e.retitled(t, groups.StatusFiring, "c", 3)
			}
			e.round(t)
			calls := e.rec.Calls()
			if len(calls) != 1 || calls[0].Method != method || calls[0].MessageID != "m1" || d.publications != 1 ||
				method == deliverytest.MethodReply && calls[0].Root.ThreadAnchorID != "t-1" {
				t.Fatalf("unexpected calls after recovery %+v, delivery %+v", calls, d)
			}
		})
	}
}

type holdReadTargets struct {
	bridge.Targets
	db   *fakeDB
	lost *fakeDelivery
}

func (holdReadTargets) BridgeTarget(context.Context, int64) (bridge.Target, error) {
	return bridge.Target{Conn: bridge.Conn{ID: connID}}, nil
}

func (h holdReadTargets) BridgeInfo(context.Context, bridge.Conn, outbound.Class) (bridge.Info, bridge.Result) {
	h.db.mu.Lock()
	defer h.db.mu.Unlock()
	if h.db.calls["NativeConnectionHold"] > 0 {
		h.db.fail["NativeConnectionHold"] = errBoom
		if h.lost != nil {
			h.lost.owner = "another worker"
		}
	}
	return bridge.Info{}, bridge.Result{}
}

func TestBridgeHoldReadAfterInfo(t *testing.T) {
	t.Run("lost lease", func(t *testing.T) {
		e, d, _ := pendingBridge(t)
		e.w.Adapters[delivery.TypeBridge] = &bridge.Adapter{Targets: holdReadTargets{db: e.db, lost: d}}
		e.round(t)
		if d.owner != "another worker" || d.started == nil {
			t.Fatal("cancelled the new owner's Publication")
		}
	})
	for _, method := range []string{deliverytest.MethodPublish, deliverytest.MethodUpdate, deliverytest.MethodReply, "removed", "unanswered"} {
		t.Run(method, func(t *testing.T) {
			e, d, idem := pendingBridge(t)
			var started *time.Time
			switch method {
			case "unanswered":
				e.rec.Script(deliverytest.MethodPublish, timedOut())
				e.round(t)
				started = at(*d.started)
				e.business.Set(d.next)
			case deliverytest.MethodUpdate, deliverytest.MethodReply:
				e.round(t)
				if method == deliverytest.MethodUpdate {
					e.acknowledged(t, 2)
				} else {
					e.takeover(t, 2)
				}
			}
			e.db.calls["NativeConnectionHold"] = 0
			e.log.Reset()
			e.rec.Reset()
			e.w.Adapters[delivery.TypeBridge] = &bridge.Adapter{Targets: holdReadTargets{db: e.db}}
			attempts := &d.attempts
			if method == deliverytest.MethodReply {
				attempts = &e.db.replies[0].attempts
			}
			*attempts = delivery.TransientBudgetAttempts - 1
			e.round(t)
			if e.db.calls["NativeConnectionHold"] != 2 || *attempts != delivery.TransientBudgetAttempts-1 ||
				e.db.dests[destMM].health != "healthy" || len(attemptLines(t, e.log.String())) != 0 {
				t.Fatal("a failed hold read spent the final provider attempt")
			}
			delete(e.db.fail, "NativeConnectionHold")
			e.w.Adapters[delivery.TypeBridge] = idem
			if method == "removed" {
				e.db.routeDests[routeID] = nil
				e.changed(t, routeID, nil, []int64{destMM})
				e.round(t)
				if d.state != "withheld" || d.desiredRetire || len(e.rec.Calls()) != 0 {
					t.Fatal("a cancelled Publication prompted a final message after removal")
				}
				return
			}
			want := method
			if method == "unanswered" {
				want = deliverytest.MethodPublish
				if d.started == nil || !d.started.Equal(*started) || d.lastError == nil || *d.lastError != "timeout" {
					t.Fatal("lost an earlier unanswered Publication or its failure")
				}
			} else if method == deliverytest.MethodPublish && d.started != nil {
				t.Fatal("kept a start for a Publication never sent")
			}
			if method == deliverytest.MethodReply {
				e.real.Advance(e.w.Lease.Duration)
			} else if d.owner != "" {
				t.Fatal("did not release the cancelled call")
			}
			e.round(t)
			if e.rec.Count(want) != 1 || e.db.dests[destMM].health != "healthy" || d.possibleDuplicate != (started != nil) {
				t.Fatal("unexpected recovery after a failed hold check")
			}
		})
	}
}

func TestBridgeDirectFirstButtons(t *testing.T) {
	for _, tc := range []struct {
		name, previous string
		frozen         bool
		seconds        []int64
		limit          int
	}{
		{"new buttons", bridgePageInfo, false, []int64{14400, 3600, 7200}, 2},
		{"lower limit", `{"capabilities":{"direct_messages":{"pages":true,"bot_can_start":true},"buttons":{"max_per_message":8}}}`, false, []int64{14400, 3600, 7200}, 2},
		{"peer change under lock", bridgePageInfo, false, []int64{14400, 3600, 7200}, 8},
		{"held before first attempt", bridgePageInfo, false, []int64{14400, 3600, 7200}, 2},
		{"higher limit on retry", bridgePageInfo, true, []int64{0, 3600, 0}, 8},
		{"plain retry", bridgePageInfo, true, []int64{}, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			q.row.Messenger, q.row.Account, q.row.BridgeInfo = delivery.TypeBridge, fakebridge.AliceID, []byte(tc.previous)
			q.row.ButtonsFrozen, q.row.SnoozeDurationsSeconds = tc.frozen, tc.seconds
			q.row.CurrentBotVersion = 3
			if tc.frozen {
				q.row.OriginalBotVersion = pgtype.Int8{Int64: 3, Valid: true}
			}
			f := fakebridge.New()
			config := f.Config()
			config.Capabilities.DirectMessages.Pages = new(true)
			config.Capabilities.Buttons.MaxPerMessage = tc.limit
			config.Limits.MaxBodyLength = 2000
			held := tc.name == "held before first attempt"
			enabled := config.Capabilities.Buttons
			if held {
				config.Capabilities.Buttons = nil
			}
			if err := f.SetConfig(config); err != nil {
				t.Fatal(err)
			}
			if err := f.Start(t.Context(), "127.0.0.1:0"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close(context.WithoutCancel(t.Context())) })
			policy, err := outbound.ParsePolicy("standard", []string{"127.0.0.0/8"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			client, err := bridge.NewClient(bridge.Network{Policy: outbound.StaticPolicy(policy), Real: e.real, Log: e.w.Log},
				bridge.Settings{BaseURL: f.URL(), Token: fakebridge.Token, Business: e.business})
			if err != nil {
				t.Fatal(err)
			}
			e.w.PublicURL = "https://muster.example.org"
			e.w.DirectKeys = pageKeys{}
			targets := pageTargets{conn: bridge.Conn{ID: q.row.ConnectionID, Client: client}}
			targets.onInfo = func(info bridge.Info) {
				q.row.BridgeInfo = info.Raw
				if held && info.Capabilities.Buttons == nil {
					if err := e.db.HoldBucket(t.Context(), dbgen.HoldBucketParams{OrgID: orgID, SubjectKind: "connection",
						SubjectID: q.row.ConnectionID, Until: e.business.Now().Add(9 * time.Second)}); err != nil {
						t.Error(err)
					}
				}
				if tc.name == "peer change under lock" {
					// A peer stores smaller limits after this replica's getInfo.
					q.onGroup = func(g *groups.Group) {
						g.Title = strings.Repeat("x", 1400)
						q.row.BridgeInfo = []byte(`{"capabilities":{"direct_messages":{"pages":true,"bot_can_start":true},
							"buttons":{"max_per_message":2}},"limits":{"max_body_length":500}}`)
					}
				}
			}
			e.w.Adapters[delivery.TypeBridge] = &bridge.Adapter{Targets: targets}
			e.round(t)
			if held {
				if len(f.Requests()) != 1 || len(f.DirectMessages()) != 0 || len(q.started) != 0 ||
					len(q.recorded) != 1 || q.recorded[0].State != "waiting" || q.recorded[0].Counted ||
					!q.recorded[0].Due.Equal(e.business.Now().Add(9*time.Second+delivery.TokenMargin)) {
					t.Fatal("held Page saved its bot or buttons before any POST")
				}
				config.Capabilities.Buttons = enabled
				if err := f.SetConfig(config); err != nil {
					t.Fatal(err)
				}
				e.business.Advance(10 * time.Second)
				q.remaining, q.next, q.recorded = 1, 0, nil
				e.round(t)
			}
			requests, sent := f.Requests(), f.DirectMessages()
			turns := 1
			if held {
				turns++
			}
			if len(requests) != turns+1 || requests[turns-1].Path != "/v1/info" || requests[turns].Method != http.MethodPost ||
				len(sent) != 1 || sent[0].Key != "direct/"+q.row.PublicID || e.db.calls["TakeTokens"] != turns {
				t.Fatalf("expected a refresh and one Page, got %d requests and %d Pages", len(requests), len(sent))
			}
			if len(q.started) != 1 || q.started[0].BotVersion != (pgtype.Int8{Int64: 3, Valid: true}) {
				t.Fatal("the first send and retries must use the same bot")
			}
			if tc.name == "peer change under lock" && (len([]rune(sent[0].Body)) > 500 || sent[0].Layout == nil ||
				!strings.Contains(sent[0].Layout.Title, "xxx") || !strings.Contains(sent[0].Body, sent[0].Layout.Title)) {
				t.Fatal("layout and body did not follow the stored limit of 500 characters")
			}
			if len(tc.seconds) == 0 {
				if len(sent[0].Buttons) != 0 || !strings.Contains(sent[0].Body, "Open the Alert Group in Muster") ||
					len(q.recorded) != 1 || !q.recorded[0].Plain {
					t.Fatal("the first offer was plain and the retry must stay plain")
				}
				return
			}
			if len(sent[0].Buttons) != 2 || sent[0].Buttons[0].Label != "Acknowledge" || sent[0].Buttons[1].Label != "Snooze 1h" {
				t.Fatal("expected Acknowledge and the shortest Snooze")
			}
			signed, _, err := buttons.Sign(e.w.DirectKeys, buttons.Action{Subject: buttons.SubjectDirect, PublicID: q.row.PublicID,
				Command: buttons.CommandSnooze, Argument: 1})
			if err != nil || sent[0].Buttons[1].Data != signed {
				t.Fatal("the first POST lost the original Route index")
			}
			want := []int64{0, 3600, 0}
			if len(q.started) != 1 || !slices.Equal(q.started[0].ButtonSeconds, want) ||
				len(q.recorded) != 1 || q.recorded[0].State != "sent" || !slices.Equal(q.recorded[0].OfferedSeconds, want) {
				t.Fatal("the saved buttons and settlement must match the first POST")
			}
		})
	}
}

func TestBridgeDirectSendEligibility(t *testing.T) {
	for _, edit := range []bool{false, true} {
		for _, when := range []string{"before", "during info", "stale client"} {
			for _, tc := range []struct{ change, reason string }{
				{"disabled", groups.PageDirectMessagesDisabled},
				{"demoted", groups.PageNoAccountLink},
			} {
				t.Run(fmt.Sprintf("%s/%s/edit=%t", tc.change, when, edit), func(t *testing.T) {
					e := roundEnv(t, 0)
					var q *directQueue
					if edit {
						q = addDirectEdit(e)
						q.row.OriginalBotVersion = pgtype.Int8{Int64: 1, Valid: true}
					} else {
						q = addDirectQueue(e, 1)
					}
					e.w.Adapters[delivery.TypeBridge] = q
					q.row.Messenger, q.row.CurrentBotVersion, q.row.BridgeInfo = delivery.TypeBridge, 1, []byte(bridgePageInfo)
					change := func() {
						q.row.Enabled, q.row.Eligible = tc.change != "disabled", tc.change != "demoted"
					}
					if when == "before" {
						change()
					}
					q.beforeBridge = func(ctx context.Context, m *delivery.DirectContent) *delivery.DirectOutcome {
						if when != "before" {
							change()
						}
						if when == "stale client" && m.ConnectionVersion == 0 {
							q.row.ConnectionVersion++
							return &delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient, NotSent: true}}
						}
						_, stop := m.RecheckBridge(ctx)
						return stop
					}
					e.round(t)
					if !edit {
						if q.sends != 0 || len(q.started) != 0 || len(q.recorded) != 1 || q.recorded[0].Counted ||
							q.recorded[0].State != "not_delivered" || q.recorded[0].Reason.String != tc.reason {
							t.Fatal(q.recorded)
						}
						return
					}
					wantAttempts := 1
					if when == "stale client" {
						if q.edits != 0 || len(q.edited) != 1 || q.edited[0].State != "due" || q.edited[0].Counted ||
							q.edited[0].FailedAt.Valid || !q.edited[0].Due.Equal(e.business.Now().Add(delivery.FailureBackoff)) {
							t.Fatal(q.edited)
						}
						wantAttempts++
						q.editDue, q.due = true, q.edited[0].Due
						e.business.Advance(delivery.FailureBackoff)
						e.round(t)
					}
					if q.edits != 1 || len(q.ended) != 0 || len(q.edited) != wantAttempts || q.edited[wantAttempts-1].State != "edited" ||
						e.db.calls["TakeTokens"] != wantAttempts {
						t.Fatalf("edits %d, token checks %d, records %+v", q.edits, e.db.calls["TakeTokens"], q.edited)
					}
				})
			}
		}
	}
}

func TestBridgeDirectReplayLink(t *testing.T) {
	for _, tc := range []struct {
		original, recorded, refusal int64
		replay, clear               bool
	}{
		{1, 1, 3, true, false}, {0, 0, 0, true, false}, {2, 2, 3, true, true},
		{2, 2, 2, true, false}, {2, 2, 0, true, false}, {1, 2, 2, false, true},
	} {
		t.Run(fmt.Sprintf("original=%d/refusal=%d/replay=%t", tc.original, tc.refusal, tc.replay), func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			w := &directLinkWrites{}
			e.w.Store = delivery.NewTestStore(w, e.db)
			e.w.Adapters[delivery.TypeBridge] = q
			q.row.Messenger, q.row.BridgeInfo = delivery.TypeBridge, []byte(bridgePageInfo)
			q.row.AccountLinkID, q.row.LinkVersion = pgtype.Int8{Valid: true, Int64: 17}, 2
			q.row.CurrentBotVersion, q.row.OriginalBotVersion = 1, pgtype.Int8{Valid: true, Int64: 1}
			q.row.ButtonsFrozen, q.row.OriginalLinkVersion = true, tc.original
			q.row.RefusalVersion = 3
			q.row.OriginalRefusalVersion = pgtype.Int8{Valid: tc.refusal != 0, Int64: tc.refusal}
			q.answer.Replayed = tc.replay
			q.beforeBridge = func(ctx context.Context, m *delivery.DirectContent) *delivery.DirectOutcome {
				_, stop := m.RecheckBridge(ctx)
				return stop
			}
			e.round(t)
			if len(q.started) != 1 || q.started[0].RefusalVersion != q.row.RefusalVersion ||
				len(q.recorded) != 1 || q.recorded[0].State != "sent" || q.recorded[0].LinkVersion != tc.recorded ||
				(w.args != nil) != tc.clear {
				t.Fatalf("settled %+v, cleared %v", q.recorded, w.args != nil)
			}
		})
	}
}

func TestBridgeDirectOriginalBot(t *testing.T) {
	for _, edit := range []bool{false, true} {
		for _, change := range []string{"retry", "during info", "missing bot", "same bot", "rename", "relink", "unanswered"} {
			t.Run(fmt.Sprintf("%s/edit=%t", change, edit), func(t *testing.T) {
				e := roundEnv(t, 0)
				var q *directQueue
				if edit {
					q = addDirectEdit(e)
				} else {
					q = addDirectQueue(e, 1)
				}
				e.w.Adapters[delivery.TypeBridge] = q
				q.row.Messenger, q.row.BridgeInfo = delivery.TypeBridge, []byte(bridgePageInfo)
				q.row.ButtonsFrozen = true
				q.row.OriginalBotVersion = pgtype.Int8{Int64: 1, Valid: change != "missing bot"}
				q.row.CurrentBotVersion, q.row.ConnectionVersion = 1, 5
				q.row.LinkVersion = 3
				q.row.Attempts, q.row.EditAttempts = delivery.TransientBudgetAttempts-1, delivery.TransientBudgetAttempts-1
				if change == "retry" {
					q.row.CurrentBotVersion = 3
				}
				if change == "unanswered" {
					q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient, Unanswered: true}}
					q.onSend = func() { q.row.ConnectionVersion++ }
				}
				q.beforeBridge = func(ctx context.Context, m *delivery.DirectContent) *delivery.DirectOutcome {
					if change == "during info" {
						q.row.CurrentBotVersion++
					}
					if change == "during info" || change == "rename" {
						q.row.ConnectionVersion++
					}
					if change == "relink" {
						q.row.LinkVersion++
					}
					_, stop := m.RecheckBridge(ctx)
					return stop
				}
				e.round(t)
				if change == "rename" || change == "relink" {
					if q.sends+q.edits != 0 || len(q.started) != 0 || len(q.ended) != 0 {
						t.Fatal("a changed revision started or ended an unsent request")
					}
					if edit {
						if len(q.edited) != 1 || q.edited[0].State != "due" || q.edited[0].Counted || q.edited[0].FailedAt.Valid {
							t.Fatal(q.edited)
						}
					} else if len(q.recorded) != 1 || q.recorded[0].State != "waiting" || q.recorded[0].Counted || q.recorded[0].ErrorClass.Valid {
						t.Fatal(q.recorded)
					}
					return
				}
				if change == "unanswered" {
					if edit {
						if len(q.edited) != 1 || !q.edited[0].Counted || q.edited[0].Error.String != groups.PageDirectBudgetUsed {
							t.Fatal(q.edited)
						}
					} else if len(q.recorded) != 1 || !q.recorded[0].Counted || q.recorded[0].Reason.String != groups.PageDirectBudgetUsed {
						t.Fatal(q.recorded)
					}
					return
				}
				if change == "same bot" {
					if q.sends+q.edits != 1 {
						t.Fatal("an unrelated Connection change prevented delivery")
					}
					return
				}
				if q.sends+q.edits != 0 || len(q.started) != 0 {
					t.Fatal("reused a Page with another bot")
				}
				if edit {
					if len(q.edited) != 1 || q.edited[0].State != "failed" || q.edited[0].Error.String != groups.PageNoAccountLink {
						t.Fatal(q.edited)
					}
				} else if len(q.recorded) != 1 || q.recorded[0].State != "not_delivered" || q.recorded[0].Reason.String != groups.PageNoAccountLink {
					t.Fatal(q.recorded)
				}
			})
		}
	}
}

// A refresh may leave less than one call's budget. Renew before HTTP,
// then check the new lease again after committing the offer or edit.
func TestBridgeDirectLeaseAfterInfo(t *testing.T) {
	for _, edit := range []bool{false, true} {
		for _, expired := range []bool{false, true} {
			t.Run(fmt.Sprintf("edit=%t/expired=%t", edit, expired), func(t *testing.T) {
				e := roundEnv(t, 0)
				var q *directQueue
				if edit {
					q = addDirectEdit(e)
					q.row.OriginalBotVersion = pgtype.Int8{Int64: 1, Valid: true}
				} else {
					q = addDirectQueue(e, 1)
				}
				e.w.Adapters[delivery.TypeBridge] = q
				q.row.Messenger, q.row.CurrentBotVersion, q.row.BridgeInfo = delivery.TypeBridge, 1, []byte(bridgePageInfo)
				q.beforeBridge = func(ctx context.Context, m *delivery.DirectContent) *delivery.DirectOutcome {
					e.real.Advance(e.w.Lease.Duration - time.Second)
					q.onStart = func() {
						e.begin.onCommit = func() {
							if expired {
								e.real.Advance(e.w.Lease.Duration)
							} else {
								e.real.Advance(2 * time.Second)
							}
						}
					}
					q.onRenew = q.onStart
					_, stop := m.RecheckBridge(ctx)
					return stop
				}
				e.round(t)
				if expired {
					if q.sends+q.edits+len(q.recorded)+len(q.edited) != 0 {
						t.Fatal("sent or settled under an expired lease")
					}
					return
				}
				if q.sends+q.edits != 1 || len(q.recorded)+len(q.edited) != 1 || e.db.calls["TakeTokens"] != 1 {
					t.Fatal("slow refresh lost the send or edit, or spent a second token")
				}
			})
		}
	}
}

func TestBridgeDirectRecheck(t *testing.T) {
	for _, change := range []string{"group", "lease", "read", "expired", "stop", "deleted", "link", "bot", "start", "hold"} {
		t.Run(change, func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			e.w.Adapters[delivery.TypeBridge] = q
			q.row.Messenger, q.row.BridgeInfo = delivery.TypeBridge, []byte(bridgePageInfo)
			var checked bool
			q.beforeBridge = func(ctx context.Context, m *delivery.DirectContent) *delivery.DirectOutcome {
				checked = true
				switch change {
				case "expired":
					q.claimed.Until = e.real.Now()
				case "stop":
					q.row.Stopped = true
				case "deleted":
					q.row.Deleted = true
				case "link":
					q.row.AccountLinkID = pgtype.Int8{Int64: 9, Valid: true}
				case "bot":
					q.row.ConnectionVersion++
				case "hold":
					e.db.fail["NativeConnectionHold"] = errBoom
				default:
					q.fail = change
				}
				_, stop := m.RecheckBridge(ctx)
				return stop
			}
			e.round(t)
			if !checked || q.sends != 0 {
				t.Fatal("attempt passed a change during info")
			}
			switch change {
			case "stop", "deleted", "link", "bot":
				if len(q.recorded) != 1 || q.recorded[0].State == "sent" || q.recorded[0].Counted || change == "stop" && q.recorded[0].State != "dropped" {
					t.Fatal(q.recorded)
				}
			default:
				if len(q.recorded) != 0 {
					t.Fatal("spent an attempt after losing the lease or failing a read")
				}
			}
		})
	}
}

// A direct message uses the adapter of the Connection even with no
// Destination. Only Telegram identifies its chat by the person's account.
func TestDirectMessageNativeConnections(t *testing.T) {
	for _, messenger := range []string{delivery.TypeMattermost, delivery.TypeSlack, delivery.TypeBridge} {
		for _, edit := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/edit=%t", messenger, edit), func(t *testing.T) {
				e := roundEnv(t, 0)
				var q *directQueue
				if edit {
					q = addDirectEdit(e)
				} else {
					q = addDirectQueue(e, 1)
				}
				delete(e.w.Adapters, delivery.TypeTelegram)
				e.w.Adapters[messenger] = q
				q.row.Messenger, q.row.Account = messenger, "person"
				q.fail = "held" // the Telegram chat must not be read
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: 7 * time.Second}}
				if messenger == delivery.TypeBridge {
					q.row.BridgeInfo = []byte(bridgePageInfo)
					q.row.CurrentBotVersion = 1
					if edit {
						q.row.OriginalBotVersion = pgtype.Int8{Int64: 1, Valid: true}
					}
					q.beforeBridge = func(ctx context.Context, m *delivery.DirectContent) *delivery.DirectOutcome {
						if _, stop := m.RecheckBridge(ctx); stop != nil {
							return stop
						}
						q.answer.DateRetryAfter(e.real.Now(), e.business.Now())
						m.HoldBridge(ctx, q.answer.Outcome)
						return nil
					}
				}
				e.round(t)
				want := e.business.Now().Add(7 * time.Second)
				if q.sends+q.edits != 1 || !q.holdUntil.IsZero() || !e.db.buckets[bucketKey{"connection", 33}].refilled.Equal(want) {
					t.Fatal("RetryAfter did not hold just the Connection")
				}
				if edit {
					if len(q.edited) != 1 || q.edited[0].Counted || !q.edited[0].Due.Equal(want) {
						t.Fatal(q.edited)
					}
				} else if len(q.recorded) != 1 || q.recorded[0].Counted || !q.recorded[0].Due.Equal(want) {
					t.Fatal(q.recorded)
				}
			})
		}
	}
}

// A link-like title comes from the Alert, while the link on the next
// line is Muster's. The edit inserts its status above both lines.
func TestDirectMessageMarkup(t *testing.T) {
	input := messages.DirectInput{Title: "#1 https://example.org/alert_data", Number: 2, Link: "https://example.org/my_muster/alert-groups/AG"}
	msg, err := messages.DirectMessage(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	content := delivery.DirectContent{Message: msg}
	check := func() {
		t.Helper()
		for _, escape := range []func(string) string{messages.EscapeMarkdown, messages.EscapeMrkdwn} {
			if text := content.Message.DirectText(escape, nil); !strings.Contains(text, escape(input.Title)+"\n#2 "+input.Link+"\n") {
				t.Fatalf("title or link escaped incorrectly: %q", text)
			}
		}
	}
	check()
	content.MessageID = "sent"
	content.Message = messages.EditedDirectMessage(input, messages.DirectEdit{Status: "resolved", TimeZone: "UTC"})
	check()
}

// A rejection and one plain resend belong to one attempt. Only the
// second result settles the Page or schedules another visit.
func TestDirectMessagePlainRetry(t *testing.T) {
	for _, edit := range []bool{false, true} {
		for _, kind := range []delivery.OutcomeKind{delivery.OutcomeOK, delivery.OutcomeRetryAfter, delivery.OutcomeFatal, delivery.OutcomeMarkupRejected, delivery.OutcomeTransient} {
			t.Run(fmt.Sprintf("edit=%t/%s", edit, kind), func(t *testing.T) {
				e := roundEnv(t, 0)
				var q *directQueue
				if edit {
					q = addDirectEdit(e)
				} else {
					q = addDirectQueue(e, 1)
				}
				q.row.Messenger = delivery.TypeSlack
				e.w.Adapters[delivery.TypeSlack] = q
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeMarkupRejected}}
				q.onSend = func() {
					if q.sends+q.edits == 2 {
						q.answer = delivery.DirectOutcome{ChatID: "DCHAT", Outcome: delivery.Outcome{Kind: kind, MessageID: "1", RetryAfter: 12 * time.Second}}
					}
				}
				at := e.business.Now()
				e.round(t)
				if !slices.Equal(q.plain, []bool{false, true}) || e.db.calls["TakeTokens"] != 1 || !strings.Contains(e.log.String(), `"error_class":"markup_rejected"`) {
					t.Fatalf("resend %v, tokens %d, log %s", q.plain, e.db.calls["TakeTokens"], e.log.String())
				}
				counted := kind != delivery.OutcomeRetryAfter
				waiting := kind == delivery.OutcomeRetryAfter || kind == delivery.OutcomeTransient
				if edit {
					if len(q.edited) != 1 || len(q.ended) != 0 || q.edited[0].Counted != counted || (q.edited[0].State == "due") != waiting || (q.edited[0].State == "edited") != (kind == delivery.OutcomeOK) {
						t.Fatalf("edit: %+v", q.edited)
					}
				} else {
					if len(q.recorded) != 1 || q.recorded[0].Counted != counted || (len(q.ended) == 0) != waiting || (q.recorded[0].State == "sent") != (kind == delivery.OutcomeOK) {
						t.Fatalf("settlement: %+v", q.recorded)
					}
					if kind == delivery.OutcomeMarkupRejected && q.recorded[0].Reason.String != groups.PageDirectUnknown {
						t.Fatal("second rejection must be unknown")
					}
				}
				if !counted && !e.db.buckets[bucketKey{"connection", 33}].refilled.Equal(at.Add(12*time.Second)) {
					t.Fatal("lost second 429")
				}
			})
		}
	}
}

// A markup rejection does not permit the worker to use a stale lease,
// a removed Account link, or a token overtaken by another replica's hold.
func TestDirectMessageBeforePlainRetry(t *testing.T) {
	for _, edit := range []bool{false, true} {
		for _, change := range []string{"hold", "read failed", "unlink", "move", "lease", "new bot", "relink"} {
			t.Run(fmt.Sprintf("edit=%t/%s", edit, change), func(t *testing.T) {
				e := roundEnv(t, 0)
				var q *directQueue
				if edit {
					q = addDirectEdit(e)
				} else {
					q = addDirectQueue(e, 1)
				}
				q.row.Messenger = delivery.TypeSlack
				e.w.Adapters[delivery.TypeSlack] = q
				q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeMarkupRejected}}
				until := e.business.Now().Add(time.Minute)
				q.onSend = func() {
					switch change {
					case "hold":
						e.db.buckets[bucketKey{"connection", 33}] = &fakeBucket{tokens: 1, refilled: until}
					case "read failed":
						e.db.fail["NativeConnectionHold"] = errBoom
					case "new bot":
						q.row.CurrentBotVersion++
					case "relink":
						q.row.LinkVersion++
					case "move":
						q.row.Account = "U999"
					case "unlink":
						q.row.Account, q.row.Unlinked = "", true
					case "lease":
						q.fail = "owner"
					}
				}
				e.round(t)
				if !slices.Equal(q.plain, []bool{false}) {
					t.Fatalf("sent a plain retry: %v", q.plain)
				}
				switch change {
				case "hold":
					want := until.Add(delivery.TokenMargin)
					if e.db.calls["HoldBucket"] > 0 || len(q.ended) != 0 || strings.Contains(e.log.String(), `"error_class":"retry_after"`) {
						t.Fatal("counted a phantom 429")
					}
					if edit {
						if len(q.edited) != 1 || q.edited[0].Counted || !q.edited[0].Due.Equal(want) {
							t.Fatalf("edit: %+v", q.edited)
						}
					} else if len(q.recorded) != 1 || q.recorded[0].Counted || !q.recorded[0].Due.Equal(want) {
						t.Fatalf("send: %+v", q.recorded)
					}
				case "new bot", "relink":
					if e.db.calls["TakeTokens"] != 1 || len(q.ended) != 0 {
						t.Fatal("a changed revision consumed a second token or settled the Page")
					}
					want := e.business.Now().Add(delivery.FailureBackoff)
					if edit {
						if len(q.edited) != 1 || q.edited[0].State != "due" || q.edited[0].Counted || !q.edited[0].Due.Equal(want) {
							t.Fatal(q.edited)
						}
					} else if len(q.recorded) != 1 || q.recorded[0].State != "waiting" || q.recorded[0].Counted || !q.recorded[0].Due.Equal(want) {
						t.Fatal(q.recorded)
					}
				case "move":
					if edit {
						if len(q.edited) != 1 || q.edited[0].Error.String != groups.PageNoAccountLink {
							t.Fatal("lost the edit refusal")
						}
					} else if len(q.ended) != 1 || q.ended[0].Reason != groups.PageAccountLinkDeleted {
						t.Fatal("lost the send refusal")
					}
				case "unlink":
					if edit {
						if len(q.edited) != 1 || q.edited[0].State != "none" {
							t.Fatalf("edit: %+v", q.edited)
						}
					} else if len(q.ended) != 1 || q.ended[0].Reason != groups.PageAccountLinkDeleted {
						t.Fatalf("Page: %+v", q.ended)
					}
				default:
					if len(q.recorded)+len(q.edited) != 0 {
						t.Fatal("settled without eligibility or lease")
					}
				}
			})
		}
	}
}

// Pause the Root message's record after it has released the Connection line.
// A Page can now take its turn before the hold is visible in the database.
type blockedRootHold struct {
	*fakeDB
	blocked, release chan struct{}
}

func (b *blockedRootHold) CountDueDirectMessages(ctx context.Context, p dbgen.CountDueDirectMessagesParams) (int64, error) {
	<-b.blocked
	return b.fakeDB.CountDueDirectMessages(ctx, p)
}

func (b *blockedRootHold) HoldBucket(ctx context.Context, p dbgen.HoldBucketParams) error {
	close(b.blocked)
	<-b.release
	return b.fakeDB.HoldBucket(ctx, p)
}

// Release the Root message only after the Page or edit has recorded its
// deadline, or after the simulated storage failure preventing that record.
func (b *blockedRootHold) RecordDirectAttempt(ctx context.Context, p dbgen.RecordDirectAttemptParams) (int64, error) {
	defer close(b.release)
	return b.fakeDB.RecordDirectAttempt(ctx, p)
}

func (b *blockedRootHold) RecordDirectEdit(ctx context.Context, p dbgen.RecordDirectEditParams) (int64, error) {
	defer close(b.release)
	return b.fakeDB.RecordDirectEdit(ctx, p)
}

func (b *blockedRootHold) NativeConnectionHold(ctx context.Context, p dbgen.NativeConnectionHoldParams) (time.Time, error) {
	until, err := b.fakeDB.NativeConnectionHold(ctx, p)
	if err != nil {
		close(b.release)
	}
	return until, err
}

func TestDirectMessageBeforeRootSettlement(t *testing.T) {
	for _, messenger := range []string{delivery.TypeMattermost, delivery.TypeSlack} {
		for _, edit := range []bool{false, true} {
			for _, other := range []string{"none", "longer", "read failed"} {
				t.Run(fmt.Sprintf("%s/edit=%t/%s", messenger, edit, other), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						e := roundEnv(t, 0)
						e.w.Concurrency = 4
						db := &blockedRootHold{fakeDB: e.db, blocked: make(chan struct{}), release: make(chan struct{})}
						e.w.Store = delivery.NewTestStore(concurrentBeginner{}, db)
						var q *directQueue
						if edit {
							q = addDirectEdit(e)
						} else {
							q = addDirectQueue(e, 1)
						}
						q.row.Messenger, q.row.ConnectionID = messenger, connID
						q.Adapter, e.w.Adapters[messenger] = e.rec, q
						e.db.dests[destMM].typ = messenger
						e.enqueue(t, newGroupOf(e.env, 0, "urgent", true), groups.System, created())
						const delay = 7 * time.Second
						const longer = 11 * time.Second
						e.rec.Script(deliverytest.MethodPublish, deliverytest.RetryAfter(delay, delivery.ScopeConnection))
						now := e.business.Now()
						q.onLock = func() {
							e.business.Advance(time.Second)
							switch other {
							case "longer":
								b := e.db.buckets[bucketKey{"connection", connID}]
								b.tokens, b.refilled = 1, now.Add(longer)
							case "read failed":
								e.db.fail["NativeConnectionHold"] = errBoom
							}
						}
						e.round(t)
						records := len(q.recorded) + len(q.edited)
						if q.sends+q.edits != 0 || e.rec.Count(deliverytest.MethodPublish) != 1 || e.db.calls["TakeTokens"] != 1 {
							t.Fatalf("before settlement %d records, sends %d, edits %d, calls %d, token checks %d", records, q.sends, q.edits, len(e.rec.Calls()), e.db.calls["TakeTokens"])
						}
						if other == "read failed" {
							if records != 0 || !strings.Contains(e.log.String(), "could not process a direct message") {
								t.Fatalf("records %d, log %s", records, e.log.String())
							}
							return
						}
						if records != 1 {
							t.Fatalf("%d records before settlement", records)
						}
						want := now.Add(delay + delivery.TokenMargin)
						if other == "longer" {
							want = now.Add(longer + delivery.TokenMargin)
						}
						if edit {
							if p := q.edited[0]; p.State != "due" || p.Counted || p.Error.Valid || !p.Due.Equal(want) {
								t.Fatalf("edit %+v, want due at %v", p, want)
							}
						} else if p := q.recorded[0]; p.State != "waiting" || p.Counted || p.ErrorClass.Valid || !p.Due.Equal(want) {
							t.Fatalf("Page %+v, want due at %v", p, want)
						}
					})
				})
			}
		}
	}
}

type directMattermost struct {
	target mattermost.Target
	lookup func()
}

func (c directMattermost) Connection(context.Context, string) (mattermost.Connection, error) {
	if c.lookup != nil {
		c.lookup()
	}
	return mattermost.Connection{ID: c.target.ConnectionID, PublicID: c.target.ConnectionPublicID, Client: c.target.Client}, nil
}

func (c directMattermost) Target(context.Context, int64) (mattermost.Target, error) {
	return c.target, nil
}

func nativeNetwork(t *testing.T, w *delivery.Worker, recorder outbound.Recorder) mattermost.Network {
	t.Helper()
	p, err := outbound.ParsePolicy("standard", []string{"127.0.0.0/8"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return mattermost.Network{Policy: outbound.StaticPolicy(p), Log: w.Log, Real: w.Lease.Clocks.Real, Recorder: recorder}
}

func directMattermostServer(t *testing.T, w *delivery.Worker, id int64, recorder outbound.Recorder, handler http.HandlerFunc) *directMattermost {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	c, err := mattermost.NewClient(nativeNetwork(t, w, recorder), mattermost.Settings{ServerURL: s.URL, Business: w.Lease.Clocks.Business, Token: logging.Secret("bot-token"),
		Owner: outbound.Owner{Connection: id}})
	if err != nil {
		t.Fatal(err)
	}
	source := &directMattermost{target: mattermost.Target{ConnectionID: id, Client: c, ConnectionPublicID: "CNAAAAAAAAAAM1", ChannelID: "C1"}}
	w.Adapters[delivery.TypeMattermost] = &mattermost.Adapter{Conns: source, Targets: source, IngestURL: "https://example.org"}
	return source
}

func mattermostStep(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/api/v4/users/U1":
		_, _ = w.Write([]byte(`{"id":"U1"}`))
	case "/api/v4/users/me":
		_, _ = w.Write([]byte(`{"id":"bot"}`))
	case "/api/v4/channels/direct":
		_, _ = w.Write([]byte(`{"id":"D1","type":"D"}`))
	case "/api/v4/posts", "/api/v4/posts/P1/patch":
		_, _ = w.Write([]byte(`{"id":"P1","channel_id":"D1"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// The account, bot and channel lookups are separate HTTP requests. Even
// a switch after the last lookup must prevent posting on the old client.
func TestDirectMattermostRevisionDuringLookup(t *testing.T) {
	for _, change := range []string{"bot", "link"} {
		for stop := 1; stop <= 3; stop++ {
			t.Run(fmt.Sprintf("%s/%d", change, stop), func(t *testing.T) {
				e := roundEnv(t, 0)
				q := addDirectQueue(e, 1)
				q.row.Messenger, q.row.Account = delivery.TypeMattermost, "U1"
				q.row.LinkVersion, q.row.CurrentBotVersion = 3, 5
				calls := 0
				directMattermostServer(t, e.w, q.row.ConnectionID, delayedRecord(func() {
					calls++
					if calls == stop {
						if change == "bot" {
							q.row.CurrentBotVersion++
						} else {
							q.row.LinkVersion++
						}
					}
				}), mattermostStep)
				e.round(t)
				if calls != stop || len(q.ended) != 0 || len(q.recorded) != 1 ||
					q.recorded[0].State != "waiting" || q.recorded[0].Counted || q.recorded[0].ErrorClass.Valid ||
					!q.recorded[0].Due.Equal(e.business.Now().Add(delivery.FailureBackoff)) {
					t.Fatalf("calls %d, settlement %+v", calls, q.recorded)
				}
			})
		}
	}
}

func TestDirectMessageMattermostHoldReadFailure(t *testing.T) {
	for stop := 1; stop <= 3; stop++ {
		t.Run(fmt.Sprint(stop), func(t *testing.T) {
			e := roundEnv(t, 0)
			q := addDirectQueue(e, 1)
			q.row.Messenger, q.row.Account = delivery.TypeMattermost, "U1"
			calls := 0
			directMattermostServer(t, e.w, q.row.ConnectionID, delayedRecord(func() {
				calls++
				if calls == stop {
					e.db.fail["NativeConnectionHold"] = errBoom
				}
			}), mattermostStep)
			e.round(t)
			if calls != stop || len(q.recorded)+len(q.ended) != 0 || !strings.Contains(e.log.String(), "could not process a direct message") {
				t.Fatalf("calls %d, records %d, log %s", calls, len(q.recorded), e.log.String())
			}
		})
	}
}

type directSlack struct {
	slack.Target
	lookup func()
}

func (c directSlack) SlackLinkConnection(context.Context, string) (slack.Conn, error) {
	if c.lookup != nil {
		c.lookup()
	}
	return slack.Conn{ID: c.ConnectionID, PublicID: c.ConnectionPublicID, Client: c.Client}, nil
}

func (c directSlack) SlackTarget(context.Context, int64) (slack.Target, error) {
	return c.Target, nil
}

func directSlackServer(t *testing.T, w *delivery.Worker, id int64, recorder outbound.Recorder, handler http.HandlerFunc) *directSlack {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	c, err := slack.NewClient(slack.Network(nativeNetwork(t, w, recorder)), slack.Settings{
		BotToken: "bot-token", Business: w.Lease.Clocks.Business, Owner: outbound.Owner{Connection: id}, Route: func(logging.Secret) string { return s.URL }})
	if err != nil {
		t.Fatal(err)
	}
	source := &directSlack{Target: slack.Target{ConnectionID: id, Client: c, ConnectionPublicID: "CNAAAAAAAAAAS1", ChannelID: "C1"}}
	w.Adapters[delivery.TypeSlack] = &slack.Adapter{Conns: source, Targets: source}
	return source
}

// A bot replacement after preparation and before client lookup must not issue
// an HTTP request, spend the last retry, or assign an outcome to the old bot.
func TestDirectNativeClientChange(t *testing.T) {
	for _, messenger := range []string{delivery.TypeTelegram, delivery.TypeMattermost, delivery.TypeSlack} {
		for _, edit := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/edit=%t", messenger, edit), func(t *testing.T) {
				e := roundEnv(t, 0)
				var q *directQueue
				if edit {
					q = addDirectEdit(e)
					q.row.DeliveredBotVersion = pgtype.Int8{Int64: 1, Valid: true}
				} else {
					q = addDirectQueue(e, 1)
				}
				if edit && messenger != delivery.TypeTelegram {
					q.row.ChatID.String = "D1"
				}
				q.row.Messenger, q.row.CurrentBotVersion = messenger, 1
				q.row.Attempts, q.row.EditAttempts = delivery.TransientBudgetAttempts-1, delivery.TransientBudgetAttempts-1
				var calls atomic.Int32
				record := delayedRecord(func() { calls.Add(1) })
				handler := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }
				switch messenger {
				case delivery.TypeTelegram:
					e.w.Adapters[messenger], _ = telegram429Recorded(t, q.row.ConnectionID, nil, e.w.Lease.Clocks, record, 7)
				case delivery.TypeMattermost:
					q.row.Account = "U1"
					directMattermostServer(t, e.w, q.row.ConnectionID, record, handler)
				case delivery.TypeSlack:
					q.row.Account = "U123"
					directSlackServer(t, e.w, q.row.ConnectionID, record, handler)
				}
				ctx := delivery.WithRoundHook(t.Context(), func(event string, _ int64) {
					if event == delivery.RoundRuns {
						q.row.CurrentBotVersion++
					}
				})
				if _, err := e.w.Round(ctx); err != nil {
					t.Fatal(err)
				}
				if calls.Load() != 0 || len(q.ended) != 0 || q.row.CurrentBotVersion != 2 {
					t.Fatalf("calls %d, ended %d, revision %d", calls.Load(), len(q.ended), q.row.CurrentBotVersion)
				}
				if edit {
					if len(q.edited) != 1 || q.edited[0].State != "due" || q.edited[0].Counted || q.edited[0].FailedAt.Valid {
						t.Fatalf("edit after replacement: %+v", q.edited)
					}
					e.business.Advance(delivery.FailureBackoff)
					q.editDue, q.due = true, q.edited[0].Due
					e.round(t)
					if calls.Load() != 0 || len(q.ended) != 0 || len(q.edited) != 2 || q.edited[1].State != "failed" ||
						q.edited[1].Counted || q.edited[1].Error.String != groups.PageNoAccountLink {
						t.Fatalf("edit retried with a different bot: calls %d, edits %+v", calls.Load(), q.edited)
					}
				} else if len(q.recorded) != 1 || q.recorded[0].State != "waiting" || q.recorded[0].Counted || q.recorded[0].ErrorClass.Valid {
					t.Fatalf("send after replacement: %+v", q.recorded)
				}
			})
		}
	}
}

// Each synchronous write takes two seconds, including each request before
// the 429. Its deadline belongs to that response, even when already past.
func TestDirectNativeReceiptBeforeRecorder(t *testing.T) {
	for _, tc := range []struct {
		messenger, kind, path string
		requests              int
	}{
		{delivery.TypeMattermost, "Page", "/api/v4/users/U1", 1},
		{delivery.TypeMattermost, "Page", "/api/v4/users/me", 2},
		{delivery.TypeMattermost, "Page", "/api/v4/channels/direct", 3},
		{delivery.TypeMattermost, "Page", "/api/v4/posts", 4},
		{delivery.TypeMattermost, "Edit", "/api/v4/posts/41/patch", 1},
		{delivery.TypeMattermost, "Root", "/api/v4/posts", 1},
		{delivery.TypeSlack, "Page", "/chat.postMessage", 1},
		{delivery.TypeSlack, "Edit", "/chat.update", 1},
		{delivery.TypeSlack, "PlainPage", "/chat.postMessage", 2},
		{delivery.TypeSlack, "PlainEdit", "/chat.update", 2},
		{delivery.TypeSlack, "Root", "/chat.postMessage", 1},
	} {
		for _, delay := range []int{1, 7} {
			t.Run(fmt.Sprintf("%s%s/%ds", tc.kind, tc.path, delay), func(t *testing.T) {
				e := roundEnv(t, 0)
				var q *directQueue
				switch tc.kind {
				case "Root":
					q = addDirectQueue(e, 0)
					e.db.dests[destMM].typ = tc.messenger
					e.enqueue(t, e.group(groups.StatusFiring, "disk full"), groups.System, created())
				case "Edit", "PlainEdit":
					q = addDirectEdit(e)
					q.row.ChatID.String = "D1"
				default:
					q = addDirectQueue(e, 1)
				}
				q.row.Messenger, q.row.ConnectionID, q.row.Account = tc.messenger, connID, "U1"
				if tc.messenger == delivery.TypeSlack {
					q.row.Account = "U123"
				}
				var rejected atomic.Bool
				handler := func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != tc.path {
						mattermostStep(w, r)
						return
					}
					if strings.HasPrefix(tc.kind, "Plain") && !rejected.Swap(true) {
						_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_blocks"}`))
						return
					}
					w.Header().Set("Retry-After", fmt.Sprint(delay))
					w.WriteHeader(http.StatusTooManyRequests)
				}
				records := 0
				record := delayedRecord(func() {
					e.real.Advance(time.Second)
					e.business.Advance(2 * time.Second)
					records++
				})
				if tc.messenger == delivery.TypeSlack {
					directSlackServer(t, e.w, connID, record, handler)
				} else {
					directMattermostServer(t, e.w, connID, record, handler)
				}
				until := e.business.Now().Add(time.Duration(2*(tc.requests-1)+delay) * time.Second)
				e.round(t)
				if b := e.db.buckets[bucketKey{"connection", connID}]; records != tc.requests || b == nil || !b.refilled.Equal(until) {
					t.Fatalf("records %d, bucket %+v, want %d records and hold until %v", records, b, tc.requests, until)
				}
				switch tc.kind {
				case "Root":
					if next := e.only(t).next; !next.Equal(until.Add(delivery.TokenMargin)) {
						t.Fatalf("Root rescheduled for %v", next)
					}
				case "Edit", "PlainEdit":
					if len(q.edited) != 1 || q.edited[0].Counted || !q.edited[0].Due.Equal(until) {
						t.Fatalf("edit retry %+v", q.edited)
					}
				default:
					if len(q.recorded) != 1 || q.recorded[0].Counted || !q.recorded[0].Due.Equal(until) {
						t.Fatalf("Page retry %+v", q.recorded)
					}
				}
			})
		}
	}
}

// While the first Page is recording its 429, a second replica may have
// persisted another deadline or the write may fail. The next person on
// the same Connection must still observe the latest unexpired deadline.
func TestDirectMessageOverlappingHolds(t *testing.T) {
	for _, messenger := range []string{delivery.TypeMattermost, delivery.TypeSlack} {
		for _, change := range []string{"longer", "shorter", "expired", "write failed", "read failed"} {
			t.Run(messenger+"/"+change, func(t *testing.T) {
				e := roundEnv(t, 0)
				q := addDirectQueue(e, 2)
				q.row.Messenger = messenger
				e.w.Adapters[messenger] = q
				at := e.business.Now()
				until := at.Add(7 * time.Second)
				q.onSend = func() {
					if q.sends != 1 {
						q.answer = delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "42"}, ChatID: "D2"}
						return
					}
					q.answer = delivery.DirectOutcome{Outcome: deliverytest.RetryAfter(7*time.Second, delivery.ScopeConnection).Outcome}
					q.answer.DateRetryAfter(e.real.Now(), at)
					e.business.Advance(2 * time.Second)
					switch change {
					case "longer", "shorter":
						other := at.Add(5 * time.Second)
						if change == "longer" {
							until = at.Add(11 * time.Second)
							other = until
						}
						e.db.buckets[bucketKey{"connection", q.row.ConnectionID}] = &fakeBucket{tokens: 1, refilled: other}
					case "expired":
						e.business.Advance(6 * time.Second)
					case "write failed":
						e.db.fail["HoldBucket"] = errBoom
					case "read failed":
						e.db.fail["NativeConnectionHold"] = errBoom
					}
				}
				e.round(t)
				if change == "expired" {
					if q.sends != 2 || len(q.recorded) != 2 || !q.recorded[0].Due.Equal(until) || q.recorded[1].State != "sent" {
						t.Fatalf("revived an expired hold: %+v", q.recorded)
					}
					return
				}
				if q.sends != 1 || len(q.ended) != 0 || e.db.calls["TakeTokens"] != 1 {
					t.Fatalf("sends %d, settled %d, token checks %d", q.sends, len(q.ended), e.db.calls["TakeTokens"])
				}
				if change == "read failed" || change == "write failed" {
					if !strings.Contains(e.log.String(), "could not process a direct message") || len(q.recorded) > 0 && q.recorded[0].ID == 1 {
						t.Fatal("a storage error must leave the first Page to lease recovery")
					}
					if change == "read failed" {
						if len(q.recorded) != 0 {
							t.Fatal(q.recorded)
						}
						return
					}
				} else if len(q.recorded) != 2 || q.recorded[0].Counted || !q.recorded[0].Due.Equal(until) || !e.db.buckets[bucketKey{"connection", q.row.ConnectionID}].refilled.Equal(until) {
					t.Fatalf("first Page %+v, want hold until %v", q.recorded, until)
				}
				if len(q.recorded) == 0 {
					t.Fatal("missing hold for second Page")
				}
				if p := q.recorded[len(q.recorded)-1]; p.Counted || p.ErrorClass.Valid || !p.Due.Equal(until.Add(delivery.TokenMargin)) {
					t.Fatalf("second Page %+v, want hold until %v", p, until)
				}
			})
		}
	}
}

// Pause during the Connection lookup of the real adapter, after preparation.
// Both adapters return D1 and P1 for the one edit.
func nativeLookupServer(t *testing.T, w *delivery.Worker, messenger string, id int64, recorder outbound.Recorder, lookup func()) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	handle := func(rw http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if messenger == delivery.TypeMattermost {
			mattermostStep(rw, r)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"ok":true,"channel":"D1","ts":"P1"}`))
	}
	if messenger == delivery.TypeMattermost {
		directMattermostServer(t, w, id, recorder, handle).lookup = lookup
	} else {
		directSlackServer(t, w, id, recorder, handle).lookup = lookup
	}
	return &calls
}

func TestDirectNativeBeforeRequest(t *testing.T) {
	for _, messenger := range []string{delivery.TypeMattermost, delivery.TypeSlack} {
		for _, edit := range []bool{false, true} {
			for _, tc := range []struct{ change, send, sendReason, edit, editReason string }{
				{"lost", "", "", "", ""},
				{"expired at bucket", "", "", "", ""},
				{"expired at commit", "", "", "", ""},
				{"hold", "waiting", "", "due", ""},
				{"unlinked", "not_delivered", groups.PageAccountLinkDeleted, "none", ""},
				{"moved", "not_delivered", groups.PageAccountLinkDeleted, "failed", groups.PageNoAccountLink},
				{"relinked", "not_delivered", groups.PageAccountLinkDeleted, "failed", groups.PageNoAccountLink},
				{"deleted", "not_delivered", groups.PageConnectionDeleted, "failed", groups.PageConnectionDeleted},
				{"stopped", "dropped", "", "edited", ""},
				{"demoted", "not_delivered", groups.PageNoAccountLink, "edited", ""},
				{"disabled", "not_delivered", groups.PageDirectMessagesDisabled, "edited", ""},
				{"slow", "sent", "", "edited", ""},
			} {
				t.Run(fmt.Sprintf("%s/edit=%t/%s", messenger, edit, tc.change), func(t *testing.T) {
					e := roundEnv(t, 0)
					var q *directQueue
					state, reason := tc.send, tc.sendReason
					if edit {
						q = addDirectEdit(e)
						q.row.ChatID.String, q.row.MessageID.String = "D1", "P1"
						state, reason = tc.edit, tc.editReason
					} else {
						q = addDirectQueue(e, 1)
					}
					q.row.Messenger, q.row.Account = messenger, "U1"
					if messenger == delivery.TypeSlack {
						q.row.Account = "U123"
					}
					until := e.business.Now().Add(7 * time.Second)
					expire := func() { e.real.Advance(e.w.Lease.Duration) }
					record := delayedRecord(func() {
						if e.begin.open != 0 {
							t.Error("transaction held across HTTP")
						}
						e.real.Advance(2 * time.Second)
					})
					calls := nativeLookupServer(t, e.w, messenger, q.row.ConnectionID, record, func() {
						switch tc.change {
						case "lost":
							q.claimed.Owner = "another"
						case "expired at bucket":
							q.onLock = expire
						case "expired at commit":
							q.onStart = func() { e.begin.onCommit = expire }
							q.onRenew = q.onStart
						case "hold":
							e.db.buckets[bucketKey{"connection", q.row.ConnectionID}] = &fakeBucket{tokens: 1, refilled: until}
							e.business.Advance(time.Second)
						case "unlinked":
							q.row.Unlinked, q.row.Account = true, ""
						case "moved":
							q.row.Account = "U999"
						case "relinked":
							q.row.AccountLinkID = pgtype.Int8{Int64: 5, Valid: true}
						case "deleted":
							q.row.Deleted = true
						case "stopped":
							q.row.Stopped = true
						case "demoted":
							q.row.Eligible = false
						case "disabled":
							q.row.Enabled = false
						case "slow":
							e.real.Advance(e.w.Lease.Duration - time.Second)
						}
					})
					e.round(t)
					accepted := state == "sent" || state == "edited"
					if (calls.Load() > 0) != accepted || e.db.calls["TakeTokens"] != 1 || e.db.calls["HoldBucket"] != 0 || !q.limitedAt.IsZero() {
						t.Fatalf("requests %d, token checks %d, hold writes %d", calls.Load(), e.db.calls["TakeTokens"], e.db.calls["HoldBucket"])
					}
					if state == "" {
						if len(q.recorded)+len(q.edited)+len(q.ended) != 0 {
							t.Fatal("settled after lease loss")
						}
						return
					}
					var due time.Time
					if edit {
						if len(q.recorded)+len(q.ended) != 0 || len(q.edited) != 1 || q.edited[0].Counted != accepted || q.edited[0].State != state || q.edited[0].Error.String != reason {
							t.Fatalf("edit: %+v", q.edited)
						}
						due = q.edited[0].Due
					} else {
						if len(q.recorded) != 1 || q.recorded[0].Counted != accepted || q.recorded[0].State != state || q.recorded[0].Reason.String != reason || q.recorded[0].ErrorClass.Valid {
							t.Fatalf("send: %+v", q.recorded)
						}
						due = q.recorded[0].Due
					}
					if tc.change == "hold" && !due.Equal(until.Add(delivery.TokenMargin)) {
						t.Fatalf("lost original deadline, due %v", due)
					}
				})
			}
		}
	}
}
