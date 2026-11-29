// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package gateways

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/gateways/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/outbound"
)

// The gateway sender (C-30.FR-4, FR-5, NFR-4): a worker on every replica, not a Leader task, that claims the due
// calls with FOR NO KEY UPDATE SKIP LOCKED and a lease (real clock), critical first and then by when they are due
// (business clock), prepares each in a short transaction, calls delivery.Gateway.Notify outside any transaction in
// the delivery client class through the limiter of the gateway's Connection, and records the outcome in another short
// transaction, guarded by its lease. Lint 3 allows Notify here and in delivery's interactive path only.
//
// A round attempts up to Concurrency calls at once. Its own goroutine claims the due calls and prepares them one after
// another in the order of the claim, each holding one of Concurrency slots, so that the tokens of a gateway's limiter,
// taken in the preparation's transaction from the bucket every replica shares, go to the calls in that order; the call
// and the record of its outcome then run in a goroutine of their own, holding the slot, beside the preparation of the
// next calls. The attempts of one sender meet under the same locks as those of two replicas: the person's lock keeps
// two calls to one person through one gateway apart, and a person has at most one call that can be claimed. What one
// round adds is its gate per gateway (gate): no call of the round prepared before the round recorded that an answer
// held the gateway's limiter or made it Broken is made through the gateway after that was recorded. A call that its
// preparation started waits again, unstarted, so that the Pages that come due join it and its Alert Groups are read
// again right before its first attempt (gated); a call being retried waits for the end of the hold or ends Not
// delivered with gateway_broken. Calls that were made before the answer was handled are made beside it, as on two
// replicas.
//
// A call is sent at least once: its Idempotency-Key calls/<public_id>, its contact, its text and its action data,
// signed with the active button-signature key whose id the call keeps (button_key_id), so that the Keyring keeps that
// key while the gateway may still report the data, are fixed at its first attempt and identical on every retry, on any
// replica and after a restart. When a replica dies after the gateway accepted the call but before the outcome
// committed, or its lease ran out during a slow call, the replica that claims the call again resends it with the same
// key; a gateway that keeps idempotency keys answers replayed, which counts as accepted, and makes no second call. Two
// replicas never hold the lease of one call at once, and the outcome of a replica whose lease went to another changes
// nothing. The lock order is in calls.go.

// The defaults of the sender, as the delivery worker's (internal/delivery): the lease of a claimed call, renewed
// before its attempt; the calls one claim takes; the margin after the time a limiter token is due; the longest and
// the shortest wait between rounds; and the first wait after a failed round.
//
// SenderConcurrency is the sender's own: the calls a round attempts at once. Four keep the default limiter of a
// gateway's Connection (connection.bridge.limiter, 10 calls a second) busy while the gateway answers each call within
// 400 ms, where one call at a time would make one call per answer. A round holds at most four connections of the main
// pool at once: its claims and preparations run on its own goroutine, each holding one of the four slots, and each
// attempt holds at most one connection at a time — its preparation's transaction, then its record's, none while the
// gateway answers. Beside them, the probes of Broken gateways that a round starts at its end, up to ProbeConcurrency,
// which may run into the next round, hold one each for their short reads and transaction. Processing keeps to half of
// a pool of max(10, CPUs) (db.MinPoolConns): at the peak, with a gateway that answers at once and no gateway Broken,
// the sender and processing hold up to 9 of a pool of 10 and the others wait in the pool's queue; a gateway that takes
// longer to answer than a transaction takes leaves the sender's slots without a connection most of the time.
const (
	SenderLease          = delivery.Lease
	SenderBatch          = delivery.Batch
	SenderTokenMargin    = delivery.TokenMargin
	SenderMaxWait        = delivery.MaxWait
	SenderMinWait        = delivery.MinWait
	SenderFailureBackoff = delivery.FailureBackoff
	SenderConcurrency    = 4
)

// Limiter takes the tokens of the limiter of a gateway's Connection, through the transaction db of the call's
// preparation, and holds it after a RetryAfter (C-11.FR-3, connection.bridge.limiter); delivery's functions implement
// it.
type Limiter interface {
	ConnectionToken(ctx context.Context, db DBTX, orgID, connection int64, now time.Time) (bool, time.Time, error)
	HoldConnection(ctx context.Context, db DBTX, orgID, connection int64, until time.Time) error
}

// ConnectionLimiter is the limiter of delivery: the token buckets of rate_limit_buckets, shared by every replica.
type ConnectionLimiter struct{}

// ConnectionToken takes a token of the Connection connection (delivery.ConnectionToken).
func (ConnectionLimiter) ConnectionToken(ctx context.Context, d DBTX, orgID, connection int64, now time.Time) (bool,
	time.Time, error) {
	return delivery.ConnectionToken(ctx, d, orgID, connection, now)
}

// HoldConnection holds the bucket of the Connection connection until until (delivery.HoldConnection).
func (ConnectionLimiter) HoldConnection(ctx context.Context, d DBTX, orgID, connection int64, until time.Time) error {
	return delivery.HoldConnection(ctx, d, orgID, connection, until)
}

// PageRecorder records how a call ended for the Pages that joined it and its Alert Groups through the dispatcher, in
// the transaction tx of the end of the call (PageReached, PageNotDelivered): an Assignee for an accepted call,
// page_not_delivered for one Not delivered (C-32.FR-12, C-30.FR-7); *groups.Service implements it.
type PageRecorder interface {
	SettleCall(ctx context.Context, tx groups.DBTX, o groups.CallOutcome) (func(context.Context), error)
}

// Sender is the gateway sender of one replica for the Organization OrgID.
type Sender struct {
	OrgID int64
	Store CallStore
	// Lease names this replica in lease_owner and carries the clocks: due times, the combine window and the limiter
	// on the business clock, leases on the real clock.
	Lease db.Lease
	// Gateway sends the notifications: *bridge.Adapter.
	Gateway delivery.Gateway
	// Limiter is the limiter of the gateways' Connections; nil is ConnectionLimiter.
	Limiter Limiter
	// Keys sign the action data of calls with the button-signature key: the Keyring.
	Keys  buttons.Keys
	Pages PageRecorder
	// Broken keeps the Broken state of the gateways (broken.go): a Fatal answer or a used budget makes a gateway
	// Broken, and each round probes the Broken gateways that are due; nil leaves the state alone.
	Broken *Broken
	Log    *logging.Logger
	// Random is uniform in [0, 1) and jitters delivery.transient_backoff; nil is math/rand/v2.
	Random func() float64
	// MaxWait bounds the wait between rounds, Batch the calls one claim takes, and Concurrency the calls a round
	// attempts at once; zero is the default.
	MaxWait     time.Duration
	Batch       int32
	Concurrency int
	// Wait waits for d or until a wake arrives; nil waits on the real clock.
	Wait func(ctx context.Context, d time.Duration, wake <-chan struct{})

	// lockCallFirst reverses the order of the end of a call Not delivered — the person's lock and the call before the
	// Alert Groups — which only the test that shows the deadlock of the reversed order sets.
	lockCallFirst bool

	once sync.Once
	wake chan struct{}
}

func (s *Sender) init() {
	s.once.Do(func() { s.wake = make(chan struct{}, 1) })
}

// Wake makes the sender run a round at once: a Page was queued, the development clock moved, or the LISTEN is back.
func (s *Sender) Wake() {
	s.init()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run sends calls until ctx ends: a round, then a wait until the next call can be claimed, between SenderMinWait and
// MaxWait, or until woken; after a failed round, such as one without the database, a backoff, as the delivery worker
// does.
func (s *Sender) Run(ctx context.Context) {
	s.init()
	wait := s.Wait
	if wait == nil {
		wait = waitReal
	}
	failures := 0
	for ctx.Err() == nil {
		next, err := s.Round(ctx)
		d := max(next, SenderMinWait)
		if err != nil {
			failures++
			d = db.Backoff(failures, SenderFailureBackoff, s.maxWait(), rand.Float64)
		} else {
			failures = 0
		}
		wait(ctx, d, s.wake)
	}
	if s.Broken != nil {
		s.Broken.Wait()
	}
}

func waitReal(ctx context.Context, d time.Duration, wake <-chan struct{}) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-wake:
	case <-t.C:
	}
}

func (s *Sender) maxWait() time.Duration {
	if s.MaxWait <= 0 {
		return SenderMaxWait
	}
	return s.MaxWait
}

func (s *Sender) batch() int32 {
	if s.Batch <= 0 {
		return SenderBatch
	}
	return s.Batch
}

func (s *Sender) concurrency() int {
	if s.Concurrency <= 0 {
		return SenderConcurrency
	}
	return s.Concurrency
}

func (s *Sender) limiter() Limiter {
	if s.Limiter == nil {
		return ConnectionLimiter{}
	}
	return s.Limiter
}

// Round attempts every due call, Batch at a time and up to Concurrency at once (attemptDue), then probes the Broken
// gateways that are due, and returns how long until the next call or probe can be claimed, at most MaxWait. A call
// that fails is logged and attempted again once its lease runs out; the round goes on. It returns once every attempt
// it started has ended, also when ctx ends.
func (s *Sender) Round(ctx context.Context) (time.Duration, error) {
	if err := s.attemptDue(ctx); err != nil {
		return 0, err
	}
	d := s.maxWait()
	if s.Broken != nil {
		s.init()
		s.Broken.onFreed(s.Wake)
		if err := s.Broken.Probe(ctx); err != nil {
			return 0, err
		}
		next, ok, err := s.Broken.Next(ctx)
		if err != nil {
			return 0, err
		}
		if ok {
			d = min(d, next)
		}
	}
	realNow := s.Lease.Clocks.Real.Now().UTC()
	r, err := s.Store.NextCallWork(ctx, dbgen.NextCallWorkParams{OrgID: s.OrgID, Now: realNow})
	if err != nil {
		return 0, fmt.Errorf("read when the next call is due: %w", err)
	}
	if r.FreeAt.Year() > 1 {
		d = min(d, r.FreeAt.Sub(s.Lease.Clocks.Business.Now()))
	}
	if r.LeaseEnd.Year() > 1 {
		d = min(d, r.LeaseEnd.Sub(realNow))
	}
	return d, nil
}

// attemptDue claims the due calls, Batch at a time, and attempts them, up to Concurrency at once. It prepares each in
// the order of the claim — critical first, then by when it came due — once a slot is free (start), and the next claim
// follows once every call of a claim was prepared, without waiting for their answers; a claim holds a slot too. It
// returns once every attempt it started has ended, also when ctx ends.
func (s *Sender) attemptDue(ctx context.Context) error {
	rd := newRound(s.concurrency())
	defer rd.attempts.Wait()
	for {
		select {
		case rd.slots <- struct{}{}:
		case <-ctx.Done():
			return fmt.Errorf("claim the due calls: %w", ctx.Err())
		}
		// One statement, which commits alone: it selects the due calls SKIP LOCKED and leases them.
		p := s.Lease.Params(s.batch())
		rows, err := s.Store.ClaimDueCalls(ctx, dbgen.ClaimDueCallsParams{OrgID: s.OrgID, Owner: p.Owner,
			LeaseUntil: p.LeaseUntil, Due: p.Due, Now: p.Now, Lim: p.Limit})
		<-rd.slots
		if err != nil {
			return fmt.Errorf("claim the due calls: %w", err)
		}
		slices.SortFunc(rows, func(a, b dbgen.ClaimDueCallsRow) int {
			switch {
			case a.Critical != b.Critical && a.Critical:
				return -1
			case a.Critical != b.Critical:
				return 1
			}
			if c := a.NextAttemptAt.Compare(b.NextAttemptAt); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
		for _, r := range rows {
			if err := s.start(ctx, rd, r); err != nil {
				return fmt.Errorf("attempt the due calls: %w", err)
			}
		}
		if len(rows) < int(s.batch()) {
			return nil
		}
	}
}

// start takes a slot of the round rd for the claimed call r, waits until the gate of its gateway is down, prepares it,
// and when it is due, ends it or sends it and records the outcome in a goroutine that holds the slot until then; a
// failure is logged and the call is attempted again once its lease runs out. While it waits at the gate, the calls
// after it in the claim wait too, whatever their gateway, so that the tokens of every gateway still go in the order of
// the claim; the wait lasts until one answer's outcome is recorded. A call claimed again while its attempt still runs —
// its lease ran out during a slow call — is left to that attempt. Its error is the end of ctx.
func (s *Sender) start(ctx context.Context, rd *round, r dbgen.ClaimDueCallsRow) error {
	select {
	case rd.slots <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if !rd.begin(r.ID) {
		<-rd.slots
		return nil
	}
	g := rd.gate(r.ConnectionID)
	// What the round recorded before this preparation, the preparation reads from the database.
	breaks, _, err := g.wait(ctx)
	if err != nil {
		rd.end(r.ID)
		return err
	}
	c, err := s.prepare(ctx, r)
	if err != nil || c == nil {
		rd.end(r.ID)
		s.failed(ctx, r.PublicID, err)
		return nil
	}
	c.gate, c.breaks = g, breaks
	rd.attempts.Go(func() {
		defer rd.end(r.ID)
		s.failed(ctx, r.PublicID, s.finish(ctx, c))
	})
	return nil
}

// round is what the attempts of one Round share: a slot for each call attempted at once, the calls whose attempt
// runs, and the gate of each gateway.
type round struct {
	slots    chan struct{}
	attempts sync.WaitGroup
	mu       sync.Mutex
	running  map[int64]bool
	gates    map[int64]*gate
}

func newRound(concurrency int) *round {
	return &round{slots: make(chan struct{}, concurrency), running: map[int64]bool{}, gates: map[int64]*gate{}}
}

// begin marks the call id as attempted; false when its attempt runs already.
func (rd *round) begin(id int64) bool {
	rd.mu.Lock()
	defer rd.mu.Unlock()
	if rd.running[id] {
		return false
	}
	rd.running[id] = true
	return true
}

// end marks the attempt of the call id as ended and frees its slot.
func (rd *round) end(id int64) {
	rd.mu.Lock()
	delete(rd.running, id)
	rd.mu.Unlock()
	<-rd.slots
}

// gate is the gate of the gateway of the Connection connection in this round.
func (rd *round) gate(connection int64) *gate {
	rd.mu.Lock()
	defer rd.mu.Unlock()
	g := rd.gates[connection]
	if g == nil {
		g = &gate{}
		rd.gates[connection] = g
	}
	return g
}

// gate keeps the calls of one round through one gateway in step with what the gateway's answers to the round's other
// calls recorded. An answer that may hold the gateway's limiter (a RetryAfter) or make the gateway Broken (Fatal or
// Transient) raises the gate from when the sender handles it until its outcome is recorded; a call that passed the
// gate before is made beside it. While the gate is raised, no call through the gateway is prepared or made, so that a
// preparation after it reads the hold or the Broken state from the database. The gate counts the Broken states the
// round recorded and keeps the end of the latest hold, so that a call prepared before either is not made after it was
// recorded (gated). A gate is never held across a transaction or a call of the gateway; a nil gate, outside a round,
// lets every call through.
type gate struct {
	mu      sync.Mutex
	raised  int
	lowered chan struct{}
	breaks  int
	// heldUntil is the end of the latest hold of the gateway's limiter the round recorded (business clock).
	heldUntil time.Time
}

// wait waits until g is down and returns how many Broken states and the end of the latest hold the round recorded;
// its error is the end of ctx, which stops a call at the gate even when the gate is down.
func (g *gate) wait(ctx context.Context) (breaks int, heldUntil time.Time, err error) {
	if g == nil {
		return 0, time.Time{}, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return 0, time.Time{}, err
		}
		if g.raised == 0 {
			return g.breaks, g.heldUntil, nil
		}
		lowered := g.lowered
		g.mu.Unlock()
		select {
		case <-lowered:
		case <-ctx.Done():
		}
		g.mu.Lock()
	}
}

// raise raises g while an answer is recorded; the function it returns lowers it again, once.
func (g *gate) raise() func() {
	if g == nil {
		return func() {}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.raised == 0 {
		g.lowered = make(chan struct{})
	}
	g.raised++
	return sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.raised--
		if g.raised == 0 {
			close(g.lowered)
		}
	})
}

// hold records that the gateway's limiter is held until until, once committed.
func (g *gate) hold(until time.Time) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.heldUntil = later(g.heldUntil, until)
}

// broke records that the gateway is Broken, once committed.
func (g *gate) broke() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.breaks++
}

// mayStop reports an answer whose outcome may hold the gateway's limiter or make the gateway Broken (record).
func mayStop(out delivery.Outcome) bool {
	return out.Kind == delivery.OutcomeRetryAfter || out.Kind == delivery.OutcomeTransient ||
		(out.Kind == delivery.OutcomeFatal && !out.NotSent)
}

// call is a claimed call that its preparation found due: the row as it was read under its lease, the Alert Groups it
// is about, and what its attempt sends — its contact, and its text and language — or, when it cannot be sent, the
// reason it ends Not delivered with: the gateway was deleted or is no Notification gateway any more, or the person
// has no confirmed contact at it; or, when every Alert Group of it stopped, that it ends dropped.
type call struct {
	row      dbgen.GetLeasedCallRow
	groups   []dbgen.ListCallGroupsRow
	contact  string
	text     string
	language string
	// data is the action data signed at the first attempt, empty for a call that a replica of an earlier version
	// started, whose attempts are signed with the active key each.
	data    string
	unsent  string
	dropped bool
	// firstAttempt is when the call made its first attempt, this one for a call that waited (business clock).
	firstAttempt time.Time
	// notBefore is when the call could first be made (business clock), which muster_gateway_call_delay_seconds counts
	// from.
	notBefore time.Time
	// gate is the gate of the call's gateway in the round that attempts it, nil outside a round, and breaks how many
	// Broken states of the gateway the round had recorded when the call was prepared.
	gate   *gate
	breaks int
}

// outcome is how c ended for its Pages: accepted, Not delivered with reason, or dropped without a reason.
func (c *call) outcome(accepted bool, reason string) groups.CallOutcome {
	o := groups.CallOutcome{Call: c.row.ID, Accepted: accepted, Reason: reason, FirstAttempt: c.firstAttempt,
		User: groups.PagedUser{ID: c.row.UserID, PublicID: c.row.UserPublicID, Name: c.row.UserName,
			Login: c.row.UserLogin},
		Gateway: groups.PageGateway{ID: c.row.ConnectionID, PublicID: c.row.ConnectionPublicID,
			Name: c.row.ConnectionName}}
	for _, g := range c.groups {
		o.Groups = append(o.Groups, g.ID)
	}
	return o
}

// key is the Idempotency-Key of the call, the same for each of its attempts.
func (c call) key() string { return "calls/" + c.row.PublicID }

// finish ends the prepared call c as its preparation found it — dropped, or Not delivered unsent — or sends it and
// records the outcome.
func (s *Sender) finish(ctx context.Context, c *call) error {
	switch {
	case c.dropped:
		return s.drop(ctx, c)
	case c.unsent != "":
		return s.notDelivered(ctx, c, c.unsent, 0, delivery.Outcome{})
	}
	return s.send(ctx, c)
}

// failed logs err, the failure of the attempt of the call publicID, unless ctx ended.
func (s *Sender) failed(ctx context.Context, publicID string, err error) {
	if err != nil && ctx.Err() == nil {
		s.Log.Log(ctx, logging.GatewayCallFailed, logging.F("call", publicID), logging.F("error", err.Error()))
	}
}

// prepare re-reads the claimed call r in a short transaction, under the person's lock and while its lease is still
// held, and returns it when it is due to be sent now. Before the first attempt it drops the Alert Groups whose chain
// or rule stopped, by the stop check of each (ListCallGroups), and returns a call left without any to end dropped,
// unsent (drop); at the first attempt it keeps the person's confirmed contact, the text in the language of their
// profile and the Alert Groups, and takes no more. A call being retried whose Alert Groups all stopped is returned to
// end dropped too. Without a limiter token of the gateway's Connection the call waits until one is due
// plus SenderTokenMargin, which is no attempt. A call through a gateway deleted meanwhile, or that is no Notification
// gateway any more, is returned to end Not delivered with gateway_deleted (C-30.FR-9), one through a Broken gateway
// with gateway_broken (C-30.FR-8), and one to a person without a confirmed contact with no_confirmed_contact. Nothing
// is returned when the lease ran out or the call ended.
func (s *Sender) prepare(ctx context.Context, r dbgen.ClaimDueCallsRow) (*call, error) {
	var c *call
	err := s.Store.InCallTx(ctx, func(tx DBTX, q CallQueries) error {
		c = nil
		if err := s.lockPerson(ctx, q, r.ConnectionID, r.UserID); err != nil {
			return err
		}
		realNow := s.Lease.Clocks.Real.Now().UTC()
		row, err := q.GetLeasedCall(ctx, dbgen.GetLeasedCallParams{OrgID: s.OrgID, ID: r.ID, Owner: s.Lease.Owner,
			Now: realNow})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the call: %w", err)
		}
		gs, err := q.ListCallGroups(ctx, dbgen.ListCallGroupsParams{OrgID: s.OrgID, CallID: row.ID})
		if err != nil {
			return fmt.Errorf("read the alert groups of the call %s: %w", row.PublicID, err)
		}
		now := s.Lease.Clocks.Business.Now().UTC()
		live := slices.DeleteFunc(slices.Clone(gs), func(g dbgen.ListCallGroupsRow) bool { return g.Stopped })
		if len(live) == 0 {
			// Every Alert Group stopped: before the first attempt the call is never sent; a call being retried
			// ends its retries. The end settles its Pages, which locks their Alert Groups before the person's lock,
			// in a transaction of its own (drop).
			c = &call{row: row, groups: gs, dropped: true}
			return nil
		}
		if row.State == CallWaiting && len(live) < len(gs) {
			if err := s.dropStopped(ctx, q, row, gs, now); err != nil {
				return err
			}
		}
		// From its first attempt a call keeps its Alert Groups: page_not_delivered names them all.
		kept := gs
		if row.State == CallWaiting {
			kept = live
		}
		next := &call{row: row, groups: kept, contact: row.Contact.String, text: row.Text.String,
			language: row.Language.String, data: row.ActionData.String, firstAttempt: row.FirstAttemptAt.Time.UTC(),
			notBefore: row.NotBefore.Time.UTC()}
		if row.State == CallWaiting {
			// This preparation makes the first attempt (StartCall).
			next.firstAttempt = now
		}
		if !row.NotBefore.Valid {
			// As StartCall sets it.
			next.notBefore = now
		}
		if !row.Contact.Valid {
			next.unsent = groups.PageNoConfirmedContact
		}
		var contactID pgtype.Int8
		if row.State == CallWaiting {
			k, err := q.CallContact(ctx, dbgen.CallContactParams{OrgID: s.OrgID, UserID: row.UserID,
				ConnectionID: row.ConnectionID})
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				next.unsent = groups.PageNoConfirmedContact
			case err != nil:
				return fmt.Errorf("read the contact of the call %s: %w", row.PublicID, err)
			default:
				next.unsent, next.contact, contactID = "", k.Contact, pgtype.Int8{Int64: k.ID, Valid: true}
			}
			next.language = language(row.UserLanguage)
			next.text = callText(next.language, live)
		}
		switch {
		case !row.Gateway:
			next.unsent = groups.PageGatewayDeleted
		case row.GatewayBroken:
			// Never sent, also after the gateway recovers (C-30.FR-8, P-68).
			next.unsent = groups.PageGatewayBroken
		}
		if next.unsent == "" {
			ok, due, err := s.limiter().ConnectionToken(ctx, tx, s.OrgID, row.ConnectionID, now)
			if err != nil {
				return err
			}
			if !ok {
				// No token: the call waits, and so far it made no attempt — a waiting call still takes Pages.
				_, err := q.RescheduleCall(ctx, dbgen.RescheduleCallParams{OrgID: s.OrgID, ID: row.ID,
					Owner: s.Lease.Owner, At: later(due, now).Add(SenderTokenMargin)})
				if err != nil {
					return fmt.Errorf("reschedule the call %s: %w", row.PublicID, err)
				}
				return nil
			}
		}
		leaseUntil := realNow.Add(s.Lease.Duration)
		if row.State == CallWaiting {
			var keyID pgtype.Text
			if next.unsent == "" {
				var kid string
				if next.data, kid, err = s.sign(row.PublicID); err != nil {
					return err
				}
				keyID = nonEmpty(kid)
			}
			if _, err := q.StartCall(ctx, dbgen.StartCallParams{OrgID: s.OrgID, ID: row.ID, Owner: s.Lease.Owner,
				ContactID: contactID, Language: next.language, Text: next.text, ActionData: nonEmpty(next.data),
				ButtonKeyID: keyID, Now: now, LeaseUntil: leaseUntil}); err != nil {
				return fmt.Errorf("start the call %s: %w", row.PublicID, err)
			}
		} else if _, err := q.RenewCallLease(ctx, dbgen.RenewCallLeaseParams{OrgID: s.OrgID, ID: row.ID,
			Owner: s.Lease.Owner, LeaseUntil: leaseUntil}); err != nil {
			return fmt.Errorf("renew the lease of the call %s: %w", row.PublicID, err)
		}
		c = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// dropStopped drops from the waiting call row, before its first attempt, those of its Alert Groups gs that stopped.
func (s *Sender) dropStopped(ctx context.Context, q CallQueries, row dbgen.GetLeasedCallRow,
	gs []dbgen.ListCallGroupsRow, now time.Time) error {
	var ids []int64
	for _, g := range gs {
		if g.Stopped {
			ids = append(ids, g.ID)
		}
	}
	if err := q.DropCallItems(ctx, dbgen.DropCallItemsParams{OrgID: s.OrgID, CallID: row.ID, AlertGroupIds: ids,
		Now: now}); err != nil {
		return fmt.Errorf("drop the stopped alert groups of the call %s: %w", row.PublicID, err)
	}
	return nil
}

// errChanged is a call whose Alert Groups changed between its preparation and its end: the transaction rolls back
// and a later round prepares the call again.
var errChanged = errors.New("the call changed")

// drop ends the call c dropped, unsent, once every one of its Alert Groups stopped (C-30.FR-4): before its first
// attempt the call is never sent, and a call being retried ends its retries. In one transaction in the lock order of
// calls.go it settles the Pages that joined it, which end without being made for anyone, locking their Alert Groups
// first; then it takes the person's lock and the call, and ends it only when its lease is still held and its Alert
// Groups all stopped still — a Page may have joined it meanwhile —, else nothing changes.
func (s *Sender) drop(ctx context.Context, c *call) error {
	o := c.outcome(false, "")
	o.Groups = nil
	var recorded func(context.Context)
	errLost := errors.New("the lease of the call was lost")
	err := s.Store.InCallTx(ctx, func(tx DBTX, q CallQueries) error {
		recorded = nil
		var err error
		if s.Pages != nil {
			if recorded, err = s.Pages.SettleCall(ctx, tx, o); err != nil {
				return fmt.Errorf("settle the pages of the dropped call %s: %w", c.row.PublicID, err)
			}
		}
		if err := s.lockPerson(ctx, q, c.row.ConnectionID, c.row.UserID); err != nil {
			return err
		}
		row, err := q.GetLeasedCall(ctx, dbgen.GetLeasedCallParams{OrgID: s.OrgID, ID: c.row.ID, Owner: s.Lease.Owner,
			Now: s.Lease.Clocks.Real.Now().UTC()})
		if errors.Is(err, pgx.ErrNoRows) {
			return errLost
		}
		if err != nil {
			return fmt.Errorf("read the call: %w", err)
		}
		gs, err := q.ListCallGroups(ctx, dbgen.ListCallGroupsParams{OrgID: s.OrgID, CallID: row.ID})
		if err != nil {
			return fmt.Errorf("read the alert groups of the call %s: %w", row.PublicID, err)
		}
		if slices.ContainsFunc(gs, func(g dbgen.ListCallGroupsRow) bool { return !g.Stopped }) {
			return errChanged
		}
		now := s.Lease.Clocks.Business.Now().UTC()
		if row.State == CallWaiting && len(gs) > 0 {
			if err := s.dropStopped(ctx, q, row, gs, now); err != nil {
				return err
			}
		}
		ok, err := s.end(ctx, q, row, dbgen.EndCallParams{State: CallDropped}, now)
		if err == nil && !ok {
			return errLost
		}
		return err
	})
	switch {
	case errors.Is(err, errLost):
		return nil
	case errors.Is(err, errChanged):
		// The lease is given back, so that the next round prepares the call at once with what joined it.
		_, err := s.Store.RescheduleCall(ctx, dbgen.RescheduleCallParams{OrgID: s.OrgID, ID: c.row.ID,
			Owner: s.Lease.Owner, At: s.Lease.Clocks.Business.Now().UTC()})
		if err != nil {
			return fmt.Errorf("reschedule the call %s: %w", c.row.PublicID, err)
		}
		s.Wake()
		return nil
	case err != nil:
		return err
	}
	if recorded != nil {
		recorded(ctx)
	}
	s.Log.Log(ctx, logging.GatewayCallDropped, logging.F("call", c.row.PublicID),
		logging.F("connection", c.row.ConnectionPublicID), logging.F("attempts", c.row.Attempts))
	return nil
}

// lockPerson takes the lock of the calls of the User userID through the gateway connection.
func (s *Sender) lockPerson(ctx context.Context, q CallQueries, connection, userID int64) error {
	if err := q.LockCallPerson(ctx, dbgen.LockCallPersonParams{LockClass: db.GatewayCallLockClass, OrgID: s.OrgID,
		ConnectionID: connection, UserID: userID}); err != nil {
		return fmt.Errorf("lock the calls of the user: %w", err)
	}
	return nil
}

// end ends the call row as p says, with the person's lock held, and when the call went, sets when the call waiting
// behind it may go: CombineWindow after now. ok is false when the lease ran out or went to another replica, and
// nothing changed.
func (s *Sender) end(ctx context.Context, q CallQueries, row dbgen.GetLeasedCallRow, p dbgen.EndCallParams,
	now time.Time) (bool, error) {
	p.OrgID, p.ID, p.Owner, p.Now = s.OrgID, row.ID, s.Lease.Owner, now
	went, err := q.EndCall(ctx, p)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("end the call %s %s: %w", row.PublicID, p.State, err)
	}
	if went {
		if err := q.ReleaseWaitingCall(ctx, dbgen.ReleaseWaitingCallParams{OrgID: s.OrgID,
			ConnectionID: row.ConnectionID, UserID: row.UserID, At: now.Add(CombineWindow)}); err != nil {
			return false, fmt.Errorf("release the call waiting behind %s: %w", row.PublicID, err)
		}
	}
	return true, nil
}

// sign is the action data of the call publicID, signed with the active button-signature key, and the id of that key.
func (s *Sender) sign(publicID string) (data, keyID string, err error) {
	data, keyID, err = buttons.Sign(s.Keys, buttons.Action{Subject: buttons.SubjectCall, PublicID: publicID,
		Command: buttons.CommandAcknowledge})
	if err != nil {
		return "", "", fmt.Errorf("sign the action data of the call %s: %w", publicID, err)
	}
	return data, keyID, nil
}

// send makes the attempt of the call c — its text and its action data, signed at its first attempt and the same on
// every retry, under its Idempotency-Key — in the delivery client class, counts it, and records its outcome. A call
// that a replica of an earlier version started has no stored data, and its attempt is signed with the active key.
// The attempt waits for the gate of the gateway first (gated), and an answer that may hold the gateway's limiter or
// make it Broken raises the gate until its outcome is recorded.
func (s *Sender) send(ctx context.Context, c *call) error {
	data := c.data
	if data == "" {
		var err error
		if data, _, err = s.sign(c.row.PublicID); err != nil {
			return err
		}
	}
	if stopped, err := s.gated(ctx, c); stopped || err != nil {
		return err
	}
	delay, first := s.callDelay(c)
	out := s.Gateway.Notify(ctx, delivery.Call{Class: outbound.ClassDelivery,
		Key: c.key()}, delivery.Notification{Connection: c.row.ConnectionID, Contact: c.contact, Text: c.text,
		Language: c.language, Action: &delivery.NotificationAction{Data: data,
			Label: messages.T(c.language, "gatewayCall.action", nil)}})
	if first && !out.NotSent {
		// A notification that Muster refused without reaching the gateway (NotSent) made no attempt.
		metrics.GatewayCallDelay.With(c.row.ConnectionPublicID).Update(delay)
	}
	if mayStop(out) {
		lower := c.gate.raise()
		defer lower()
	}
	outcome := callOutcome(out.Kind)
	metrics.GatewayCalls.With(c.row.ConnectionPublicID, outcome).Inc()
	s.Log.Log(ctx, logging.GatewayCallAttempted, logging.F("call", c.row.PublicID),
		logging.F("connection", c.row.ConnectionPublicID), logging.F("attempt", c.row.Attempts+1),
		logging.F("outcome", outcome), logging.F("replayed", out.Replayed))
	// The call was made: the end of ctx must not lose its outcome.
	return s.record(context.WithoutCancel(ctx), c, out)
}

// gated waits until the gate of the gateway of c is down, and reports whether c stops there, unsent, as a call that was
// prepared before the round recorded that another call held the gateway's limiter until a time still to come or made
// the gateway Broken. A call that this preparation started waits again, unstarted (unstart): until the hold ends plus
// SenderTokenMargin, as it would have waited for a token; or, for a Broken gateway, due at once, so that its next
// preparation reads the Broken state and its Alert Groups afresh and ends it Not delivered with gateway_broken
// (C-30.FR-8). A call being retried keeps what its first attempt fixed: it waits until the hold ends plus
// SenderTokenMargin, which is no attempt, or ends Not delivered with gateway_broken. The end of ctx stops c at the gate
// too, with its error: a call this preparation started waits again, due at once, and one being retried is attempted
// again once its lease runs out.
func (s *Sender) gated(ctx context.Context, c *call) (bool, error) {
	breaks, heldUntil, err := c.gate.wait(ctx)
	now := s.Lease.Clocks.Business.Now().UTC()
	started := c.row.State == CallWaiting
	switch {
	case err != nil && started:
		// The undo must not end with ctx.
		return true, errors.Join(err, s.unstart(context.WithoutCancel(ctx), c, now))
	case err != nil:
		return true, err
	case breaks > c.breaks && started:
		err := s.unstart(ctx, c, now)
		s.Wake()
		return true, err
	case breaks > c.breaks:
		return true, s.notDelivered(ctx, c, groups.PageGatewayBroken, 0, delivery.Outcome{})
	case heldUntil.After(now) && started:
		return true, s.unstart(ctx, c, heldUntil.Add(SenderTokenMargin))
	case heldUntil.After(now):
		if _, err := s.Store.RescheduleCall(ctx, dbgen.RescheduleCallParams{OrgID: s.OrgID, ID: c.row.ID,
			Owner: s.Lease.Owner, At: heldUntil.Add(SenderTokenMargin)}); err != nil {
			return true, fmt.Errorf("reschedule the call %s: %w", c.row.PublicID, err)
		}
		return true, nil
	}
	return false, nil
}

// callDelay is the value of muster_gateway_call_delay_seconds for the call c, whose attempt is made now: the seconds
// since its not_before on the business clock, as not_before is, at least 0 for a replica whose clock is behind; first
// is true when no attempt of c ended before — none was counted and no RetryAfter answered one —, so that a call is
// observed once. A call that its preparation started and then put back to waiting (unstart) is observed at the attempt
// that is really made.
func (s *Sender) callDelay(c *call) (delay float64, first bool) {
	if c.row.Attempts > 0 || c.row.FirstFailedAt.Valid {
		return 0, false
	}
	now := s.Lease.Clocks.Business.Now().UTC()
	return max(now.Sub(c.notBefore).Seconds(), 0), true
}

// unstart undoes the start that the preparation of the call c made, which was never attempted, so that c waits again,
// due at at, as before its preparation (UnstartCall), in a transaction that takes the person's lock first, as a Page
// does. When a Page queued a call behind c since its start, c stays started and waits until at, as a call whose first
// attempt was asked to wait; a lost lease changes nothing.
func (s *Sender) unstart(ctx context.Context, c *call, at time.Time) error {
	undone := false
	err := s.Store.InCallTx(ctx, func(_ DBTX, q CallQueries) error {
		if err := s.lockPerson(ctx, q, c.row.ConnectionID, c.row.UserID); err != nil {
			return err
		}
		n, err := q.UnstartCall(ctx, dbgen.UnstartCallParams{OrgID: s.OrgID, ID: c.row.ID, Owner: s.Lease.Owner,
			At: at})
		if err != nil {
			return fmt.Errorf("undo the start of the call %s: %w", c.row.PublicID, err)
		}
		undone = n > 0
		return nil
	})
	if err != nil || undone {
		return err
	}
	if _, err := s.Store.RescheduleCall(ctx, dbgen.RescheduleCallParams{OrgID: s.OrgID, ID: c.row.ID,
		Owner: s.Lease.Owner, At: at}); err != nil {
		return fmt.Errorf("reschedule the call %s: %w", c.row.PublicID, err)
	}
	return nil
}

// callOutcome is the outcome label of muster_gateway_calls_total of an answer: accepted, a replayed answer included,
// or its error class; an answer of a kind a gateway does not give is unknown.
func callOutcome(k delivery.OutcomeKind) string {
	switch k {
	case delivery.OutcomeOK:
		return metrics.OutcomeAccepted
	case delivery.OutcomeRetryAfter, delivery.OutcomeTransient, delivery.OutcomeFatal:
		return string(k)
	case delivery.OutcomeUnknown, delivery.OutcomeMarkupRejected, delivery.OutcomeGone, delivery.OutcomeThreadLost,
		delivery.OutcomeTemplateError, delivery.OutcomeEditWindowClosed:
	}
	return string(delivery.OutcomeUnknown)
}

// record records the outcome out of an attempt of c (C-11.FR-8 applied to calls): ok, replayed or not, ends it
// accepted; a RetryAfter waits exactly as asked, holds the gateway's limiter — on the gate of the round too, once
// committed — and counts no attempt, but its time counts
// toward the time budget of delivery.transient_budget, after which it ends Not delivered with call_budget_used; a
// Transient one is an attempt of delivery.transient_budget, retried after delivery.transient_backoff and Not delivered
// with call_budget_used once the budget is used; a Fatal answer — the gateway refused the call or its bridge — and an
// invalid one end it Not delivered with call_refused; any other answer ends it Not delivered with call_unknown. A Fatal
// outcome, an address the outbound policy blocks included, and a call that used up the budget, then make the gateway
// Broken (C-30.FR-8), as any Fatal outcome makes a Destination Broken; an invalid answer, which is about the call,
// does not. A Fatal outcome that is NotSent — Muster refused it without reaching the gateway, as its Connection is
// gone or its info no longer declares the role gateway — ends it Not delivered with gateway_deleted (C-30.FR-9) and
// breaks nothing; the reason keeps the two apart on the ended call, for the reconciliation of the Broken state.
func (s *Sender) record(ctx context.Context, c *call, out delivery.Outcome) error {
	now := s.Lease.Clocks.Business.Now().UTC()
	switch out.Kind {
	case delivery.OutcomeOK:
		return s.accepted(ctx, c, out, now)
	case delivery.OutcomeRetryAfter:
		// A wait counts no attempt, but its time counts toward the time budget of delivery.transient_budget: a gateway
		// that keeps asking to wait ends the call Not delivered, and the Pages waiting behind it go.
		if f := c.row.FirstFailedAt; f.Valid && now.Sub(f.Time) > delivery.TransientBudgetTime {
			return s.breakAfter(ctx, c, causeUnavailable, out, now,
				s.notDeliveredAt(ctx, c, groups.PageCallBudgetUsed, 0, out, now))
		}
		until := now.Add(out.RetryAfter)
		held := false
		err := s.Store.InCallTx(ctx, func(tx DBTX, q CallQueries) error {
			held = false
			n, err := q.RescheduleCall(ctx, dbgen.RescheduleCallParams{OrgID: s.OrgID, ID: c.row.ID,
				Owner: s.Lease.Owner, At: until.Add(SenderTokenMargin), ErrorClass: nonEmpty(string(out.Kind)),
				Error: nonEmpty(string(out.Error)), FailedAt: pgtype.Timestamptz{Time: now, Valid: true}})
			if err != nil || n == 0 {
				return err
			}
			held = true
			return s.limiter().HoldConnection(ctx, tx, s.OrgID, c.row.ConnectionID, until)
		})
		if err == nil && held {
			c.gate.hold(until)
		}
		return err
	case delivery.OutcomeTransient:
		attempts := c.row.Attempts + 1
		first := c.row.FirstFailedAt
		if !first.Valid {
			first = pgtype.Timestamptz{Time: now, Valid: true}
		}
		if delivery.TransientExhausted(attempts, first, now) {
			return s.breakAfter(ctx, c, causeUnavailable, out, now,
				s.notDeliveredAt(ctx, c, groups.PageCallBudgetUsed, 1, out, now))
		}
		_, err := s.Store.RecordCallRetry(ctx, dbgen.RecordCallRetryParams{OrgID: s.OrgID, ID: c.row.ID,
			Owner: s.Lease.Owner, At: now.Add(delivery.TransientBackoff(attempts, s.Random)), Now: now,
			ErrorClass: string(out.Kind), Error: nonEmpty(string(out.Error))})
		if err != nil {
			return fmt.Errorf("record the transient error of the call %s: %w", c.row.PublicID, err)
		}
		return nil
	case delivery.OutcomeFatal:
		if out.NotSent {
			return s.notDelivered(ctx, c, groups.PageGatewayDeleted, 1, out)
		}
		return s.breakAfter(ctx, c, causeFatal, out, now, s.notDeliveredAt(ctx, c, groups.PageCallRefused, 1, out, now))
	case delivery.OutcomeUnknown:
		if out.Status >= http.StatusBadRequest && out.Status < http.StatusInternalServerError && !out.Unanswered {
			return s.notDelivered(ctx, c, groups.PageCallRefused, 1, out)
		}
	case delivery.OutcomeMarkupRejected, delivery.OutcomeGone, delivery.OutcomeThreadLost,
		delivery.OutcomeTemplateError, delivery.OutcomeEditWindowClosed:
	}
	return s.notDelivered(ctx, c, groups.PageCallUnknown, 1, out)
}

// accepted ends the call c accepted by the gateway's answer out at now, and settles the Pages that joined it: each
// reaches its person, who becomes an Assignee of its chain, as by a delivered Mention (PageReached, C-32.FR-12). In
// one transaction in the lock order of calls.go: the dispatcher locks the Alert Groups, then the person's lock and the
// call are taken. A call whose lease went to another replica meanwhile changes nothing: the transaction rolls back.
func (s *Sender) accepted(ctx context.Context, c *call, out delivery.Outcome, now time.Time) error {
	var recorded func(context.Context)
	errLost := errors.New("the lease of the call was lost")
	err := s.Store.InCallTx(ctx, func(tx DBTX, q CallQueries) error {
		recorded = nil
		var err error
		if s.Pages != nil {
			if recorded, err = s.Pages.SettleCall(ctx, tx, c.outcome(true, "")); err != nil {
				return fmt.Errorf("settle the pages of the call %s: %w", c.row.PublicID, err)
			}
		}
		if err := s.lockPerson(ctx, q, c.row.ConnectionID, c.row.UserID); err != nil {
			return err
		}
		ok, err := s.end(ctx, q, c.row, dbgen.EndCallParams{State: CallAccepted, Attempted: 1,
			NotificationID: nonEmpty(out.MessageID)}, now)
		if err == nil && !ok {
			return errLost
		}
		return err
	})
	if errors.Is(err, errLost) {
		return nil
	}
	if err == nil && recorded != nil {
		recorded(ctx)
	}
	return err
}

// breakAfter makes the gateway of the call c Broken with cause and the error of out, once the end of c at ended, which
// ended with err, was recorded; with an error, or without Broken, it returns err. As the reconciliation does, it
// breaks nothing when the gateway's last Broken state ended at or after ended, as an end that a probe or a check made
// while this Break waited for the gateway's lock supersedes the failure. A crash between the end and the Break leaves
// the call ended without the state, which the Leader's reconciliation of the Broken state (Reconcile) makes up for.
// A gateway Broken once committed is recorded on the gate of the round, so that no call of it prepared before is made.
func (s *Sender) breakAfter(ctx context.Context, c *call, cause string, out delivery.Outcome, ended time.Time,
	err error) error {
	if err != nil || s.Broken == nil {
		return err
	}
	reason := reasonOf(out)
	if cause == causeUnavailable {
		reason = repeatedPrefix + reason
	}
	broken, err := s.Broken.breakAfter(ctx, brokenGateway{id: c.row.ConnectionID, publicID: c.row.ConnectionPublicID},
		cause, reason, pgtype.Timestamptz{Time: ended, Valid: true})
	if broken {
		c.gate.broke()
	}
	return err
}

// notDelivered ends the call c Not delivered with reason, counting attempted attempts, and records page_not_delivered
// on each of its Alert Groups naming the person and the gateway — for the Page that joined it, with its chain and its
// step, leaving the Assignees as they were (PageNotDelivered, C-30.FR-7) —, in one transaction in the lock order of calls.go:
// the dispatcher locks the Alert Groups, then the person's lock and the call are taken. A call whose lease went to
// another replica meanwhile changes nothing: the transaction rolls back, page_not_delivered with it.
func (s *Sender) notDelivered(ctx context.Context, c *call, reason string, attempted int64,
	out delivery.Outcome) error {
	return s.notDeliveredAt(ctx, c, reason, attempted, out, s.Lease.Clocks.Business.Now().UTC())
}

// notDeliveredAt is notDelivered with the end of the call at now, on the business clock.
func (s *Sender) notDeliveredAt(ctx context.Context, c *call, reason string, attempted int64,
	out delivery.Outcome, now time.Time) error {
	o := c.outcome(false, reason)
	p := dbgen.EndCallParams{State: CallNotDelivered, Reason: nonEmpty(reason), Attempted: attempted}
	if class := callOutcome(out.Kind); out.Kind != "" && out.Kind != delivery.OutcomeOK {
		p.ErrorClass, p.Error = nonEmpty(class), nonEmpty(string(out.Error))
	}
	var recorded func(context.Context)
	errLost := errors.New("the lease of the call was lost")
	err := s.Store.InCallTx(ctx, func(tx DBTX, q CallQueries) error {
		recorded = nil
		if s.lockCallFirst {
			if err := s.lockPerson(ctx, q, c.row.ConnectionID, c.row.UserID); err != nil {
				return err
			}
			if _, err := q.GetLeasedCall(ctx, dbgen.GetLeasedCallParams{OrgID: s.OrgID, ID: c.row.ID,
				Owner: s.Lease.Owner, Now: time.Time{}}); err != nil {
				return fmt.Errorf("lock the call: %w", err)
			}
		}
		var err error
		if recorded, err = s.Pages.SettleCall(ctx, tx, o); err != nil {
			return fmt.Errorf("record page_not_delivered of the call %s: %w", c.row.PublicID, err)
		}
		if err := s.lockPerson(ctx, q, c.row.ConnectionID, c.row.UserID); err != nil {
			return err
		}
		ok, err := s.end(ctx, q, c.row, p, now)
		if err == nil && !ok {
			return errLost
		}
		return err
	})
	if errors.Is(err, errLost) {
		return nil
	}
	if err != nil {
		return err
	}
	if recorded != nil {
		recorded(ctx)
	}
	s.Log.Log(ctx, logging.GatewayCallNotDelivered, logging.F("call", c.row.PublicID),
		logging.F("connection", c.row.ConnectionPublicID), logging.F("user", c.row.UserPublicID),
		logging.F("reason", reason), logging.F("error", string(out.Error)))
	return nil
}

// callText is the text of a call in lang (C-30.FR-5, C-12.FR-3): how many Alert Groups need the person, each by its
// number, title and Severity level, and how to acknowledge.
//
// The text stays within MaxCallText, so that the bridge client never cuts how to acknowledge: it lists as many Alert
// Groups as fit, in order, then "and N more", and an Alert Group whose title alone is too long is cut.
func callText(lang string, gs []dbgen.ListCallGroupsRow) string {
	header := messages.N(lang, "gatewayCall.header", int64(len(gs)), nil)
	action := messages.T(lang, "gatewayCall.action", nil)
	items := make([]string, len(gs))
	for i, g := range gs {
		items[i] = messages.T(lang, "gatewayCall.item", messages.Args{
			"number": strconv.FormatInt(g.Number, 10), "title": g.Title, "severity": g.SeverityLevel})
	}
	join := func(listed []string, more int) string {
		parts := append([]string{header}, listed...)
		if more > 0 {
			parts = append(parts, messages.N(lang, "gatewayCall.more", int64(more), nil))
		}
		return strings.Join(append(parts, action), " ")
	}
	for n := len(items); n > 0; n-- {
		if t := join(items[:n], len(items)-n); utf8.RuneCountInString(t) <= MaxCallText {
			return t
		}
	}
	// Not even the first Alert Group fits: it is listed cut, with the others counted.
	room := MaxCallText - utf8.RuneCountInString(join(nil, len(items)-1)) - 1
	if len(items) == 0 || room < 2 {
		return join(nil, len(items))
	}
	return join([]string{string([]rune(items[0])[:room-1]) + "…"}, len(items)-1)
}

// MaxCallText is the longest text of a call: the bridge client cuts a notification's text there (api/bridge.yaml).
const MaxCallText = bridge.MaxNotificationText

func nonEmpty(s string) pgtype.Text {
	return pgtype.Text{String: s, Valid: s != ""}
}
