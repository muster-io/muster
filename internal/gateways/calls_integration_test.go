// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration

package gateways

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muster-io/muster/internal/audit"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/config"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/db/dbtest/migrated"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/organization"
)

// keyedGateway is a Notification gateway that keeps idempotency keys, as the fake bridge does: a repeated key gets
// the first answer, replayed, and calls nobody again. fail answers the next calls with these outcomes first.
type keyedGateway struct {
	mu    sync.Mutex
	calls map[string]int
	texts map[string]string
	fail  []delivery.Outcome
	sent  []string
	// during runs while a call is made, between its preparation and its end.
	during func()
}

func (g *keyedGateway) Notify(_ context.Context, c delivery.Call, n delivery.Notification) delivery.Outcome {
	if g.during != nil {
		g.during()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.calls == nil {
		g.calls, g.texts = map[string]int{}, map[string]string{}
	}
	if len(g.fail) > 0 {
		o := g.fail[0]
		g.fail = g.fail[1:]
		return o
	}
	g.calls[c.Key]++
	if g.calls[c.Key] > 1 {
		return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "n-" + c.Key, Replayed: true}
	}
	g.texts[c.Key] = n.Text
	g.sent = append(g.sent, n.Contact+" "+n.Text)
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "n-" + c.Key}
}

func (g *keyedGateway) sentTexts() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.sent)
}

// callEnv is a migrated database with the Organization, the Timeline partitions of November and December 2026, the
// Notification gateway CN0000000000G1, a Route, and n Users p1…pn, each with a confirmed contact at the gateway; the
// queue and a sender over it, with the dispatcher of groups recording page_not_delivered.
type callEnv struct {
	d        *db.DB
	orgID    int64
	gw       int64
	route    int64
	users    []int64
	business *clock.Manual
	real     *clock.Manual
	calls    *Calls
	groups   *groups.Service
	gateway  *keyedGateway
	log      *bytes.Buffer
	number   int64
}

func setupCalls(t *testing.T, s dbtest.Server, n int) *callEnv {
	t.Helper()
	ctx := t.Context()
	conn := config.Database{URL: logging.Secret(migrated.NewDatabase(t, s)), SSLMode: "disable"}
	d, err := db.Open(ctx, conn, conn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	buf := &bytes.Buffer{}
	logger := logging.New(&syncWriter{w: buf}, logging.LevelInfo)
	if err := organization.Ensure(ctx, organization.NewStore(d.Pool), logger, c0); err != nil {
		t.Fatal(err)
	}
	org, err := organization.NewStore(d.Pool).GetOrganization(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e := &callEnv{d: d, orgID: org.ID, business: clock.NewManual(c0), real: clock.NewManual(time.Now()),
		gateway: &keyedGateway{}, log: buf}
	e.exec(t, `CREATE TABLE timeline_entries_p202611 PARTITION OF timeline_entries
		FOR VALUES FROM ('2026-11-01 00:00:00+00') TO ('2026-12-01 00:00:00+00')`)
	e.exec(t, `CREATE TABLE timeline_entries_p202612 PARTITION OF timeline_entries
		FOR VALUES FROM ('2026-12-01 00:00:00+00') TO ('2027-01-01 00:00:00+00')`)
	e.gw = e.id(t, `INSERT INTO connections (org_id, public_id, type, name, bridge_base_url, bridge_event_delivery,
		bot_token_ciphertext, bot_token_key_id, bot_token_updated_at, limiter_limit, limiter_per_seconds, bridge_info,
		created_at, updated_at)
		VALUES ($1, 'CN0000000000G1', 'bridge', 'Example Gateway', 'http://gw', 'poll', '\x00', 'k1', $2, 1000, 1,
			'{"roles": ["gateway"]}', $2, $2) RETURNING id`, e.orgID, c0)
	e.id(t, `INSERT INTO integrations (org_id, public_id, name, connection_mode, static_labels,
		duplicate_window_seconds, heartbeat_enabled, heartbeat_timeout_seconds, heartbeat_state, created_at, updated_at)
		VALUES ($1, 'NT0000000000C1', 'am', 'webhook_only', '{}', 45, false, 300, 'not_configured', $2, $2)
		RETURNING id`, e.orgID, c0)
	e.route = e.id(t, `INSERT INTO routes (org_id, public_id, name, position, urgent, group_key, reopen_window_seconds,
		grace_period_seconds, urgent_rise_removes_ack, snooze_durations_seconds, thread_batching_window_seconds,
		storm_threshold, language, ack_timeout_enabled, ack_timeout_first_interval_seconds, reminders_enabled,
		reminders_first_interval_seconds, reminders_cap_seconds, auto_unacknowledge, created_at, updated_at)
		VALUES ($1, 'RT0000000000C1', 'r', 1, false, '{alertname}', 0, 0, true, '{}', 0, 10, 'en', false, 60, false,
			60, 60, false, $2, $2) RETURNING id`, e.orgID, c0)
	for i := range n {
		login := fmt.Sprintf("p%d", i+1)
		uid := e.id(t, `INSERT INTO users (org_id, public_id, login, name, role, source, status, created_at,
			updated_at) VALUES ($1, $2, $3, $3, 'responder', 'local', 'active', $4, $4) RETURNING id`, e.orgID,
			fmt.Sprintf("SR00000000%04d", i+1), login, c0)
		e.id(t, `INSERT INTO gateway_contacts (org_id, public_id, user_id, connection_id, contact, confirmed_at,
			created_at) VALUES ($1, $2, $3, $4, $5, $6, $6) RETURNING id`, e.orgID, fmt.Sprintf("GC00000000%04d", i+1),
			uid, e.gw, fmt.Sprintf("+1000000%04d", i+1), c0)
		e.users = append(e.users, uid)
	}
	e.groups = groups.New(groups.Config{OrgID: e.orgID, Store: groups.NewStore(d.Pool),
		Audit: audit.NewWriter(logger, e.business), Business: e.business, Log: logger})
	e.calls = NewCalls(e.orgID, e.business, logger)
	return e
}

// syncWriter serializes the writes of the senders of several goroutines into one buffer; every syncWriter of the
// buffer shares one lock.
type syncWriter struct {
	w *bytes.Buffer
}

// syncWrites is the lock of the writes of every syncWriter.
var syncWrites sync.Mutex

func (s *syncWriter) Write(p []byte) (int, error) {
	syncWrites.Lock()
	defer syncWrites.Unlock()
	return s.w.Write(p)
}

func (e *callEnv) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.d.Pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func (e *callEnv) id(t *testing.T, sql string, args ...any) int64 {
	t.Helper()
	var id int64
	if err := e.d.Pool.QueryRow(t.Context(), sql, args...).Scan(&id); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return id
}

func (e *callEnv) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.d.Pool.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (e *callEnv) text(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var s string
	if err := e.d.Pool.QueryRow(t.Context(), sql, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return s
}

// group creates a firing Alert Group titled title of severity.
func (e *callEnv) group(t *testing.T, title, severity string) int64 {
	t.Helper()
	e.number++
	return e.id(t, `INSERT INTO alert_groups (org_id, public_id, number, route_id, group_key_labels, group_key_values,
		group_key_sha256, title, common_labels, common_annotations, integration_ids, status, severity_level, urgent,
		created_at, last_changed_at)
		SELECT $1, $2, $3, $4, '{alertname}', '{}', sha256(convert_to($2, 'UTF8')), $5, '{}', '{}',
			ARRAY[(SELECT id FROM integrations WHERE NOT builtin)],
			'firing', $6, false, $7, $7
		RETURNING id`, e.orgID, fmt.Sprintf("AG00000000%04d", e.number), e.number, e.route, title, severity, c0)
}

// ack makes the Alert Group acknowledged by the first User directly, as Acknowledge does.
func (e *callEnv) ack(t *testing.T, group int64) {
	t.Helper()
	e.exec(t, `UPDATE alert_groups SET status = 'acknowledged', owner_user_id = $2, acknowledged_at = $3 WHERE id = $1`,
		group, e.users[0], e.business.Now())
}

// page queues a Page of the Alert Group to the User through the gateway in a transaction of its own.
func (e *callEnv) page(t *testing.T, user, group int64) {
	t.Helper()
	var log func(context.Context)
	if err := pgx.BeginFunc(t.Context(), e.d.Pool, func(tx pgx.Tx) error {
		var err error
		log, err = e.calls.Page(t.Context(), tx, PageCall{UserID: user, GatewayID: e.gw, AlertGroupID: group,
			Stop: StopNotFiring})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	log(t.Context())
}

// sender is a gateway sender of the replica owner over the database.
func (e *callEnv) sender(owner string, g delivery.Gateway) *Sender {
	return &Sender{OrgID: e.orgID, Store: NewCallStore(e.d.Pool), Lease: db.Lease{Owner: owner,
		Duration: SenderLease, Clocks: clock.Clocks{Business: e.business, Real: e.real}}, Gateway: g, Keys: signKeys{},
		Pages: e.groups, Log: logging.New(&syncWriter{w: e.log}, logging.LevelInfo),
		Random: func() float64 { return 0 }}
}

func (e *callEnv) round(t *testing.T, s *Sender) {
	t.Helper()
	if _, err := s.Round(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.Broken != nil {
		s.Broken.Wait() // the probes it started
	}
}

// TestIntegrationCalls is C-30.AC-3, AC-7 and FR-4, FR-7 on PostgreSQL, through the queries of query.sql, the delivery
// limiter and the dispatcher: the first call goes at once; two Pages within the window wait as one call, and the one
// acknowledged meanwhile is dropped from it before it goes; a call whose Alert Groups were all acknowledged ends
// dropped unsent; calls about critical Alert Groups go first; a call refused as invalid ends Not delivered, records
// the Quiet page_not_delivered of the kind escalation naming the person and the gateway with call_refused, which the
// Timeline reads, and the next call goes once the window after it has passed. The log carries no contact.
func TestIntegrationCalls(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, srv dbtest.Server) {
		e := setupCalls(t, srv, 2)
		s := e.sender("r1", e.gateway)
		p1, p2 := e.users[0], e.users[1]
		g1, g2, g3 := e.group(t, "Disk1", "warning"), e.group(t, "Disk2", "warning"), e.group(t, "Disk3", "warning")
		e.page(t, p1, g1)
		e.round(t, s)
		if got := e.gateway.sentTexts(); len(got) != 1 ||
			got[0] != "+10000000001 Muster: 1 Alert Group needs you. #1 Disk1, warning. Press 1 to acknowledge." {
			t.Fatalf("the first call %q", got)
		}
		e.business.Advance(10 * time.Second)
		e.page(t, p1, g2)
		e.page(t, p1, g3)
		e.round(t, s)
		if n := len(e.gateway.sentTexts()); n != 1 {
			t.Fatalf("%d calls within the window", n)
		}
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE state = 'waiting' AND not_before = $1`,
			c0.Add(CombineWindow)); n != 1 {
			t.Errorf("%d calls wait for the end of the window", n)
		}
		// An ended call keeps no text, which names its Alert Groups, and keeps its language.
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE state = 'accepted' AND text IS NULL
			AND language = 'en' AND first_attempt_at IS NOT NULL`); n != 1 {
			t.Errorf("%d accepted calls without their text", n)
		}
		e.ack(t, g2)
		e.business.Advance(51 * time.Second)
		e.round(t, s)
		if got := e.gateway.sentTexts(); len(got) != 2 ||
			got[1] != "+10000000001 Muster: 1 Alert Group needs you. #3 Disk3, warning. Press 1 to acknowledge." {
			t.Fatalf("the second call %q", got)
		}
		if n := e.count(t, `SELECT count(*) FROM gateway_call_items WHERE alert_group_id = $1 AND dropped_at IS NOT NULL`,
			g2); n != 1 {
			t.Errorf("the acknowledged Alert Group was not dropped: %d", n)
		}

		// Dropped while it waited for a limiter token, then Paged again: queued again, and the call is about it.
		e.exec(t, `UPDATE gateway_call_items SET dropped_at = $2 WHERE call_id = (SELECT max(id) FROM gateway_calls)
			AND alert_group_id = $1`, g3, e.business.Now())
		e.exec(t, `UPDATE gateway_calls SET state = 'waiting', first_attempt_at = NULL, text = NULL, language = NULL,
			contact_id = NULL, ended_at = NULL, notification_id = NULL, next_attempt_at = NULL
			WHERE id = (SELECT max(id) FROM gateway_calls)`)
		e.page(t, p1, g3)
		if n := e.count(t, `SELECT count(*) FROM gateway_call_items WHERE alert_group_id = $1 AND dropped_at IS NULL
			AND call_id = (SELECT max(id) FROM gateway_calls)`, g3); n != 1 {
			t.Error("the Alert Group Paged again after its drop is not queued again")
		}
		e.exec(t, `UPDATE gateway_calls SET state = 'accepted', first_attempt_at = $1, language = 'en',
			ended_at = $1 WHERE id = (SELECT max(id) FROM gateway_calls)`, e.business.Now())

		// All acknowledged before the first attempt: dropped, unsent.
		g4 := e.group(t, "Disk4", "warning")
		e.page(t, p2, g4)
		e.ack(t, g4)
		e.round(t, s)
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE user_id = $1 AND state = 'dropped'`, p2); n != 1 ||
			len(e.gateway.sentTexts()) != 2 {
			t.Errorf("%d dropped, %d sent", n, len(e.gateway.sentTexts()))
		}

		// Critical first: both are due; the critical one goes first.
		e.business.Advance(2 * CombineWindow)
		g5, g6 := e.group(t, "Disk5", "warning"), e.group(t, "Down", "critical")
		e.page(t, p1, g5)
		e.business.Advance(time.Second)
		e.page(t, p2, g6)
		e.round(t, s)
		if got := e.gateway.sentTexts(); len(got) != 4 || !strings.Contains(got[2], "Down, critical") ||
			!strings.Contains(got[3], "Disk5") {
			t.Errorf("the order %q", got[2:])
		}

		// Refused as invalid: Not delivered, page_not_delivered.
		e.business.Advance(2 * CombineWindow)
		e.gateway.fail = []delivery.Outcome{{Kind: delivery.OutcomeUnknown, Status: 400, Error: "Bad number"}}
		e.page(t, p1, g1)
		e.round(t, s)
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE state = 'not_delivered' AND reason = 'call_refused'
			AND last_error_class = 'unknown' AND attempts = 1 AND text IS NULL`); n != 1 {
			t.Errorf("%d calls refused", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1 AND kind = 'escalation'
			AND event = 'page_not_delivered' AND loudness = 'quiet' AND mentions = '{}' AND paged_user_ids = ARRAY[$2]::bigint[]
			AND gateway_connection_id = $3 AND reason = 'call_refused' AND transport = 'system'`, g1, p1, e.gw); n != 1 {
			t.Errorf("%d entries of page_not_delivered", n)
		}
		g1Public := fmt.Sprintf("AG00000000%04d", 1)
		page, err := e.groups.Timeline(t.Context(), g1Public, groups.TimelineFilter{Kinds: []groups.Kind{
			groups.KindEscalation}, Limit: 10})
		if err != nil || len(page.Entries) != 1 {
			t.Fatalf("the escalation timeline %+v, %v", page, err)
		}
		entry := page.Entries[0]
		if entry.Event != string(groups.EventPageNotDelivered) || len(entry.PagedUsers) != 1 ||
			entry.PagedUsers[0].Login != "p1" || entry.Gateway == nil || entry.Gateway.Name != "Example Gateway" ||
			entry.Reason == nil || *entry.Reason != groups.PageCallRefused {
			t.Errorf("the entry %+v", entry)
		}
		e.page(t, p1, g5)
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE state = 'waiting' AND not_before = $1`,
			e.business.Now().Add(CombineWindow)); n != 1 {
			t.Errorf("the call after a call Not delivered is not due at the end of its window")
		}
		if strings.Contains(e.log.String(), "+1000000000") {
			t.Errorf("the log carries a contact:\n%s", e.log)
		}
	})
}

// TestIntegrationCallDelay is muster_gateway_call_delay_seconds on PostgreSQL, from the not_before that GetLeasedCall
// reads: the first call to a person, made at once, observes 0; the next one, held by gateway.combine_window, observes
// only the time after the window; a call dropped before any attempt is not observed. TestIntegrationRoundRetryAfter
// shows a call held by the gateway's RetryAfter.
func TestIntegrationCallDelay(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, srv dbtest.Server) {
		const id = "CN0000000000G1"
		e := setupCalls(t, srv, 2)
		s := e.sender("r1", e.gateway)
		p1, p2 := e.users[0], e.users[1]
		before := delaysOf(t, id)
		e.page(t, p1, e.group(t, "Disk1", "warning"))
		e.round(t, s)
		if d := delaysOf(t, id).since(before); len(e.gateway.sentTexts()) != 1 || d.count != 1 || d.sum != 0 {
			t.Fatalf("the first call observed %+v", d)
		}
		e.business.Advance(10 * time.Second)
		e.page(t, p1, e.group(t, "Disk2", "warning"))
		e.business.Advance(CombineWindow - 10*time.Second + 2*time.Second)
		e.round(t, s)
		if d := delaysOf(t, id).since(before); len(e.gateway.sentTexts()) != 2 || d.count != 2 || !near(d.sum, 2) {
			t.Fatalf("the call held by the window observed %+v", d)
		}

		g := e.group(t, "Disk3", "warning")
		e.page(t, p2, g)
		e.ack(t, g)
		e.round(t, s)
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE user_id = $1 AND state = 'dropped'`, p2); n != 1 {
			t.Fatalf("%d calls dropped", n)
		}
		if d := delaysOf(t, id).since(before); len(e.gateway.sentTexts()) != 2 || d.count != 2 {
			t.Errorf("the dropped call: %d sent, observed %+v", len(e.gateway.sentTexts()), d)
		}
	})
}

// TestIntegrationTwoSenders is C-30.FR-4 and NFR-4 on PostgreSQL: two senders of two replicas round concurrently over
// the calls to many people and send each once; a replica that lost its lease during a slow call — here, whose outcome
// never committed — is followed by the other, which sends again with the same Idempotency-Key and text, gets the
// replayed answer, counts it as accepted and calls nobody twice. Concurrent Pages to one person never make two
// waiting calls.
func TestIntegrationTwoSenders(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, srv dbtest.Server) {
		const people = 12
		e := setupCalls(t, srv, people)
		for _, u := range e.users {
			e.page(t, u, e.group(t, "Disk", "warning"))
		}
		a, b := e.sender("r1", e.gateway), e.sender("r2", e.gateway)
		a.Batch, b.Batch = 2, 2
		var wg sync.WaitGroup
		for _, s := range []*Sender{a, b} {
			wg.Go(func() {
				for range 4 {
					if _, err := s.Round(t.Context()); err != nil {
						t.Error(err)
					}
				}
			})
		}
		wg.Wait()
		if got := e.gateway.sentTexts(); len(got) != people {
			t.Errorf("%d calls sent to %d people", len(got), people)
		}
		for key, n := range e.gateway.calls {
			if n != 1 {
				t.Errorf("%s sent %d times", key, n)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE state = 'accepted' AND attempts = 1`); n != people {
			t.Errorf("%d accepted", n)
		}

		// A replica whose outcome never committed: the other resends with the same key, which is replayed.
		e.business.Advance(2 * CombineWindow)
		g := e.group(t, "Disk", "warning")
		e.page(t, e.users[0], g)
		rows, err := a.Store.ClaimDueCalls(t.Context(), claimParams(a))
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		c, err := a.prepare(t.Context(), rows[0])
		if err != nil || c == nil {
			t.Fatal(c, err)
		}
		first := e.gateway.Notify(t.Context(), delivery.Call{Key: c.key()}, delivery.Notification{Contact: c.contact,
			Text: c.text})
		e.real.Advance(SenderLease + time.Second)
		e.round(t, b)
		if first.Kind != delivery.OutcomeOK || e.gateway.calls[c.key()] != 2 || len(e.gateway.sentTexts()) != people+1 {
			t.Errorf("the key was sent %d times, %d calls", e.gateway.calls[c.key()], len(e.gateway.sentTexts()))
		}
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE public_id = $1 AND state = 'accepted'
			AND lease_owner IS NULL`, c.row.PublicID); n != 1 {
			t.Error("the replayed call is not accepted")
		}
		if err := a.record(t.Context(), c, first); err != nil {
			t.Errorf("the late outcome of the replica that lost its lease: %v", err)
		}

		// Concurrent Pages to one person: one waiting call with both Alert Groups.
		e.business.Advance(2 * CombineWindow)
		g7, g8 := e.group(t, "A", "warning"), e.group(t, "B", "warning")
		var pw sync.WaitGroup
		for _, gid := range []int64{g7, g8} {
			pw.Go(func() {
				if err := pgx.BeginFunc(t.Context(), e.d.Pool, func(tx pgx.Tx) error {
					_, err := e.calls.Page(t.Context(), tx, PageCall{UserID: e.users[1], GatewayID: e.gw,
						AlertGroupID: gid, Stop: StopNotFiring})
					return err
				}); err != nil {
					t.Error(err)
				}
			})
		}
		pw.Wait()
		if n := e.count(t, `SELECT count(*) FROM gateway_call_items i JOIN gateway_calls c ON c.id = i.call_id
			WHERE c.state = 'waiting' AND c.user_id = $1`, e.users[1]); n != 2 ||
			e.count(t, `SELECT count(*) FROM gateway_calls WHERE state = 'waiting'`) != 1 {
			t.Errorf("%d items in the waiting calls", n)
		}
	})
}

// TestNotDeliveredAgainstPageLockOrder is the lock order of calls.go on PostgreSQL: a transaction that holds an Alert
// Group, as a chain's step will, and then Pages the person, against the sender ending a call about that Alert Group
// Not delivered. In the order of calls.go the end waits for the Alert Group, the Page goes on and both commit; with the
// order reversed — the person's lock and the call first — the end holds what the Page waits for and the Page holds
// what the end waits for, and PostgreSQL reports a deadlock (40P01).
func TestNotDeliveredAgainstPageLockOrder(t *testing.T) {
	for _, reversed := range []bool{false, true} {
		t.Run(fmt.Sprintf("reversed=%v", reversed), func(t *testing.T) {
			dbtest.ForEach(t, func(t *testing.T, srv dbtest.Server) {
				ctx := t.Context()
				e := setupCalls(t, srv, 1)
				g := e.group(t, "Disk1", "warning")
				s := e.sender("r1", e.gateway)
				s.lockCallFirst = reversed
				e.page(t, e.users[0], g)
				rows, err := s.Store.ClaimDueCalls(ctx, claimParams(s))
				if err != nil || len(rows) != 1 {
					t.Fatal(rows, err)
				}
				c, err := s.prepare(ctx, rows[0])
				if err != nil || c == nil {
					t.Fatal(c, err)
				}
				// The Page holds the Alert Group, as the dispatcher's lock does, until the end waits for a lock.
				tx, err := e.d.Pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
				if _, err := tx.Exec(ctx, `SELECT id FROM alert_groups WHERE id = $1 FOR NO KEY UPDATE`, g); err != nil {
					t.Fatal(err)
				}
				ended := make(chan error, 1)
				go func() {
					ended <- s.notDelivered(ctx, c, groups.PageCallRefused, 1,
						delivery.Outcome{Kind: delivery.OutcomeUnknown, Status: 400})
				}()
				deadline := time.Now().Add(10 * time.Second)
				// Only the backends of this test's database: other packages run their tests on the same server.
				for e.count(t, `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
					WHERE NOT l.granted AND a.datname = current_database()`) == 0 {
					if time.Now().After(deadline) {
						t.Fatal("the end never waited for a lock")
					}
					time.Sleep(10 * time.Millisecond)
				}
				_, pageErr := e.calls.Page(ctx, tx, PageCall{UserID: e.users[0], GatewayID: e.gw, AlertGroupID: g,
					Stop: StopNotFiring})
				if pageErr == nil {
					pageErr = tx.Commit(ctx)
				} else {
					_ = tx.Rollback(ctx)
				}
				endErr := <-ended
				deadlocked := false
				for _, err := range []error{pageErr, endErr} {
					if pe, ok := errors.AsType[*pgconn.PgError](err); ok && pe.Code == "40P01" {
						deadlocked = true
					} else if err != nil {
						t.Errorf("not a deadlock: %v", err)
					}
				}
				if deadlocked != reversed {
					t.Fatalf("deadlocked %v with the order reversed %v: page %v, end %v", deadlocked, reversed,
						pageErr, endErr)
				}
				if !reversed && (e.count(t, `SELECT count(*) FROM gateway_calls WHERE state = 'not_delivered'`) != 1 ||
					e.count(t, `SELECT count(*) FROM gateway_calls WHERE state = 'waiting'`) != 1 ||
					e.count(t, `SELECT count(*) FROM timeline_entries WHERE event = 'page_not_delivered'`) != 1) {
					t.Error("the end or the Page did not commit")
				}
			})
		})
	}
}

// TestIntegrationCallRetention is the retention of calls on PostgreSQL (C-30.FR-4, C-09.FR-16): once the Alert Group
// retention deletes an Alert Group resolved retention.alert_group_summaries ago, with its items by cascade, the ended
// calls about it alone are deleted by the call retention of the same Leader task; a call about another Alert Group
// too, and a call still waiting, stay; a second run deletes nothing more. A gateway that keeps asking to wait uses the
// time budget of delivery.transient_budget and ends the call Not delivered with call_budget_used.
func TestIntegrationCallRetention(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, srv dbtest.Server) {
		e := setupCalls(t, srv, 2)
		s := e.sender("r1", e.gateway)
		old, kept := e.group(t, "Old", "warning"), e.group(t, "Kept", "warning")
		e.page(t, e.users[0], old)
		e.round(t, s)
		e.business.Advance(2 * CombineWindow)
		e.page(t, e.users[0], old)
		e.page(t, e.users[0], kept)
		e.round(t, s)
		e.page(t, e.users[1], kept)
		e.gateway.fail = []delivery.Outcome{{Kind: delivery.OutcomeRetryAfter, RetryAfter: 20 * time.Minute}}
		e.round(t, s)
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE user_id = $1 AND state = 'sending'
			AND first_failed_at = $2 AND attempts = 0`, e.users[1], e.business.Now()); n != 1 {
			t.Fatalf("the wait did not start the budget: %d", n)
		}
		e.business.Advance(31 * time.Minute)
		e.gateway.fail = []delivery.Outcome{{Kind: delivery.OutcomeRetryAfter, RetryAfter: time.Minute}}
		e.round(t, s)
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE user_id = $1 AND state = 'not_delivered'
			AND reason = 'call_budget_used'`, e.users[1]); n != 1 {
			t.Errorf("the waits did not use the budget: %d", n)
		}
		e.page(t, e.users[0], kept)

		e.exec(t, `UPDATE alert_groups SET status = 'resolved', resolved_at = $2, resolved_by_kind = 'system',
			resolve_reason = 'resolved', firing_alert_count = 0 WHERE id = $1`, old, c0.AddDate(-3, 0, 0))
		now := e.business.Now()
		_, summaries, err := groups.RetentionTask(groups.NewStore(e.d.Pool))(t.Context(), e.orgID, now)
		if err != nil || summaries != 1 {
			t.Fatalf("the alert group retention deleted %d summaries, %v", summaries, err)
		}
		p := NewCallPruner(e.d.Pool)
		if n, err := p.Calls(t.Context(), e.orgID, now); err != nil || n != 1 {
			t.Errorf("Calls = %d, %v", n, err)
		}
		if n, err := p.Calls(t.Context(), e.orgID, now); err != nil || n != 0 {
			t.Errorf("Calls again = %d, %v", n, err)
		}
		if got := e.count(t, `SELECT count(*) FROM gateway_calls`); got != 3 {
			t.Errorf("%d calls left, want the one about both, the one Not delivered and the waiting one", got)
		}
	})
}

// run starts a run of a chain on the Alert Group group, in the current start of its chains, which it opens.
func (e *callEnv) run(t *testing.T, group int64, name string) int64 {
	t.Helper()
	e.exec(t, `UPDATE alert_groups SET chain_generation = 1 WHERE id = $1`, group)
	return e.id(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources, steps, state,
		generation, started_at)
		VALUES ($1, $2, $3, $4, '[{"kind":"route"}]', '[]', 'running', 1, $5) RETURNING id`, e.orgID,
		fmt.Sprintf("ER00000000%04d", group), group, name, c0)
}

// callStep makes the step of the run on the Alert Group group a call of the User user through the gateway, through
// the dispatcher, as escalation does: the Page of the kind call, then its call with the stop check of the run.
func (e *callEnv) callStep(t *testing.T, group, run int64, step int, user int64) {
	t.Helper()
	var after func(context.Context)
	if err := pgx.BeginFunc(t.Context(), e.d.Pool, func(tx pgx.Tx) error {
		var err error
		after, err = e.groups.ChainStep(t.Context(), tx, group, func(context.Context, *groups.Group) (
			groups.ChainProgress, error) {
			return groups.ChainProgress{Changed: true, Pages: []groups.StepPage{{ChainEntry: groups.ChainEntry{Run: run,
				Step: step}, People: []int64{user}, RunStepSeq: step, Call: &groups.StepCall{
				Gateway: groups.PageGateway{ID: e.gw, PublicID: "CN0000000000G1", Name: "Example Gateway"},
				Queue: func(ctx context.Context, tx groups.DBTX, page int64) (int64, func(context.Context), error) {
					return e.calls.Queue(ctx, tx, PageCall{UserID: user, GatewayID: e.gw, AlertGroupID: group,
						Stop: StopChainRun, Run: run, Page: page})
				}}}}}, nil
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	after(t.Context())
}

// TestIntegrationCallPages is C-32.FR-3, FR-10, FR-12, C-30.FR-4 and FR-7 on PostgreSQL: a call step writes the Page
// of the kind call and the Quiet paged naming the person and the gateway, and queues the call with the stop check of
// its run, combined with the call that waits for the person; right before the first attempt the call drops the Alert
// Group whose run started over, though it still fires, and is about the other; the accepted call makes the person an
// Assignee of its chain, recording assignees_changed, and delivers its Page, while the Page dropped ends without a
// record and leaves its person pending; a call that ends Not delivered records page_not_delivered with the chain, the
// step, the person, the gateway and the reason and leaves the Assignees as they were; a call being retried ends its
// retries once its run stopped. No Alert Group here has a Destination or a Root message.
func TestIntegrationCallPages(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, srv dbtest.Server) {
		e := setupCalls(t, srv, 2)
		s := e.sender("r1", e.gateway)
		p1, p2 := e.users[0], e.users[1]
		g1, g2 := e.group(t, "Checkout", "critical"), e.group(t, "Disk", "warning")
		r1, r2 := e.run(t, g1, "payments"), e.run(t, g2, "devops")
		e.callStep(t, g1, r1, 3, p1)
		e.callStep(t, g2, r2, 1, p1)
		if n := e.count(t, `SELECT count(*) FROM pages p JOIN page_users u ON u.page_id = p.id
			WHERE p.kind = 'call' AND p.state = 'pending' AND p.gateway_connection_id = $1 AND u.user_id = $2
			AND p.gateway_call_id = (SELECT id FROM gateway_calls WHERE state = 'waiting')`, e.gw, p1); n != 2 {
			t.Fatalf("%d pages of calls joined the waiting call", n)
		}
		if n := e.count(t, `SELECT count(*) FROM gateway_call_items i JOIN pages p ON p.id = i.page_id
			WHERE i.escalation_run_id = p.escalation_run_id AND i.notification_rule_run_id IS NULL`); n != 2 {
			t.Errorf("%d items with their page and run", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE kind = 'escalation' AND event = 'paged'
			AND loudness = 'quiet' AND mentions = '{}' AND paged_user_ids = ARRAY[$1]::bigint[]
			AND gateway_connection_id = $2`, p1, e.gw); n != 2 {
			t.Errorf("%d entries of paged by a call", n)
		}
		// The devops chain started over: its Alert Group is dropped, though it still fires.
		e.exec(t, `UPDATE escalation_runs SET state = 'stopped', ended_at = $2, stop_command = 'started_over'
			WHERE id = $1`, r2, c0)
		e.round(t, s)
		if got := e.gateway.sentTexts(); len(got) != 1 || !strings.Contains(got[0], "#1 Checkout, critical") ||
			strings.Contains(got[0], "Disk") {
			t.Fatalf("the call %q", got)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_group_assignees WHERE alert_group_id = $1
			AND escalation_run_id = $2 AND user_id = $3 AND step_number = 3`, g1, r1, p1); n != 1 {
			t.Errorf("%d assignees by the accepted call", n)
		}
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1
			AND event = 'assignees_changed'`, g1); n != 1 {
			t.Errorf("%d assignees_changed", n)
		}
		if n := e.count(t, `SELECT count(*) FROM pages p JOIN page_users u ON u.page_id = p.id
			WHERE p.alert_group_id = $1 AND p.state = 'delivered' AND u.outcome = 'delivered'`, g1); n != 1 {
			t.Errorf("%d delivered pages", n)
		}
		if n := e.count(t, `SELECT count(*) FROM pages WHERE alert_group_id = $1 AND state = 'not_delivered'
			AND reason IS NULL`, g2); n != 1 || e.count(t, `SELECT count(*) FROM timeline_entries
			WHERE alert_group_id = $1 AND event IN ('page_not_delivered', 'assignees_changed')`, g2) != 0 {
			t.Errorf("the dropped page: %d", n)
		}
		// Its person stays pending: the Page ends without settling them, and the runs of the chain read them as not
		// delivered without a reason, as the Page is.
		if n := e.count(t, `SELECT count(*) FROM pages p JOIN page_users u ON u.page_id = p.id
			WHERE p.alert_group_id = $1 AND u.user_id = $2 AND u.outcome = 'pending' AND u.reason IS NULL`, g2,
			p1); n != 1 {
			t.Errorf("%d people of the dropped page still pending", n)
		}

		// Step 4 calls p2, and the gateway refuses it: page_not_delivered with the chain and the step.
		e.business.Advance(2 * CombineWindow)
		e.gateway.fail = []delivery.Outcome{{Kind: delivery.OutcomeUnknown, Status: 400, Error: "Bad number"}}
		e.callStep(t, g1, r1, 4, p2)
		e.round(t, s)
		if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1
			AND event = 'page_not_delivered' AND escalation_run_id = $2 AND step_number = 4 AND reason = 'call_refused'
			AND gateway_connection_id = $3 AND paged_user_ids = ARRAY[$4]::bigint[]`, g1, r1, e.gw, p2); n != 1 {
			t.Errorf("%d page_not_delivered of the call", n)
		}
		if n := e.count(t, `SELECT count(*) FROM pages p JOIN page_users u ON u.page_id = p.id
			WHERE p.alert_group_id = $1 AND p.state = 'not_delivered' AND p.reason = 'call_refused'
			AND u.reason = 'call_refused'`, g1); n != 1 {
			t.Errorf("%d pages not delivered", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_group_assignees WHERE alert_group_id = $1 AND user_id = $2`,
			g1, p1); n != 1 || e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1
			AND event = 'assignees_changed'`, g1) != 1 {
			t.Error("a call not delivered changed the assignees")
		}

		// A call being retried ends its retries once its run stopped.
		e.business.Advance(2 * CombineWindow)
		e.gateway.fail = []delivery.Outcome{{Kind: delivery.OutcomeTransient}}
		e.callStep(t, g1, r1, 5, p1)
		e.round(t, s)
		e.exec(t, `UPDATE escalation_runs SET state = 'stopped', ended_at = $2, stop_command = 'snooze' WHERE id = $1`,
			r1, e.business.Now())
		e.business.Advance(delivery.TransientFirstStep)
		e.round(t, s)
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE state = 'dropped' AND attempts = 1`); n != 1 {
			t.Errorf("%d calls whose retries ended", n)
		}
		if n := e.count(t, `SELECT count(*) FROM pages WHERE alert_group_id = $1 AND step_number = 5
			AND state = 'not_delivered' AND reason IS NULL`, g1); n != 1 {
			t.Errorf("the page of the call whose retries ended: %d", n)
		}
		if len(e.gateway.sentTexts()) != 1 {
			t.Errorf("sent %q", e.gateway.sentTexts())
		}

		// A chain that started over and Pages again keeps its Alert Group in the call: the item takes the stop check
		// of the latest Page, and only that Page is settled; the Page of the run that started over ends without a
		// reason and records nothing — accepted, and Not delivered.
		for i, fail := range []bool{false, true} {
			e.business.Advance(2 * CombineWindow)
			g3 := e.group(t, fmt.Sprintf("Queue%d", i), "warning")
			r3 := e.run(t, g3, "search")
			e.callStep(t, g3, r3, 1, p2)
			e.exec(t, `UPDATE escalation_runs SET state = 'stopped', ended_at = $2, stop_command = 'started_over'
				WHERE id = $1`, r3, e.business.Now())
			e.exec(t, `UPDATE alert_groups SET chain_generation = 2 WHERE id = $1`, g3)
			r3b := e.id(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources, steps,
				state, generation, started_at)
				VALUES ($1, $2, $3, 'search', '[{"kind":"route"}]', '[]', 'running', 2, $4) RETURNING id`,
				e.orgID, fmt.Sprintf("ER00000000R%03d", 3+i), g3, e.business.Now())
			e.callStep(t, g3, r3b, 1, p2)
			sent := len(e.gateway.sentTexts())
			if fail {
				e.gateway.fail = []delivery.Outcome{{Kind: delivery.OutcomeUnknown, Status: 400, Error: "Bad number"}}
			}
			e.round(t, s)
			if got := e.gateway.sentTexts(); !fail && (len(got) != sent+1 || !strings.Contains(got[sent], "Queue0")) {
				t.Errorf("the call of the chain that started over %q", got)
			}
			outcome := "delivered"
			if fail {
				outcome = "not_delivered"
			}
			if got := e.text(t, `SELECT string_agg(escalation_run_id || ':' || state || ':' || coalesce(reason, '-'), ','
				ORDER BY id) FROM pages WHERE alert_group_id = $1`, g3); got != fmt.Sprintf("%d:not_delivered:-,%d:%s:%s",
				r3, r3b, outcome, map[bool]string{false: "-", true: "call_refused"}[fail]) {
				t.Errorf("fail %t: the pages %s", fail, got)
			}
			if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1
				AND event = 'page_not_delivered' AND escalation_run_id = $2`, g3, r3b); fail && n != 1 {
				t.Errorf("%d page_not_delivered of the run that called", n)
			}
			if n := e.count(t, `SELECT count(*) FROM timeline_entries WHERE alert_group_id = $1
				AND event = 'page_not_delivered' AND escalation_run_id = $2`, g3, r3); n != 0 {
				t.Errorf("%d page_not_delivered of the run that started over", n)
			}
		}

		// A call about two Alert Groups, one acknowledged during its retries: the retry is accepted, and both Pages
		// were called about and are delivered, as the first attempt was made before the acknowledgement.
		e.business.Advance(2 * CombineWindow)
		ga, gb := e.group(t, "Retried", "warning"), e.group(t, "Kept", "warning")
		ra, rb := e.run(t, ga, "late"), e.run(t, gb, "kept")
		e.gateway.fail = []delivery.Outcome{{Kind: delivery.OutcomeTransient}}
		e.callStep(t, ga, ra, 1, p1)
		e.callStep(t, gb, rb, 1, p1)
		e.round(t, s)
		e.business.Advance(time.Second)
		e.exec(t, `UPDATE escalation_runs SET state = 'stopped', ended_at = $2, stop_command = 'acknowledge'
			WHERE id = $1`, ra, e.business.Now())
		e.business.Advance(delivery.TransientFirstStep)
		e.round(t, s)
		if got := e.gateway.sentTexts(); !strings.Contains(got[len(got)-1], "Retried") ||
			!strings.Contains(got[len(got)-1], "Kept") {
			t.Errorf("the retried call %q", got)
		}
		if got := e.text(t, `SELECT string_agg(state || ':' || coalesce(reason, '-'), ',' ORDER BY alert_group_id)
			FROM pages WHERE alert_group_id IN ($1, $2)`, ga, gb); got != "delivered:-,delivered:-" {
			t.Errorf("the pages of the retried call %s", got)
		}

		// A call accepted at its first attempt, whose run is acknowledged while the gateway rings: its Page was called
		// about, and is delivered and counted.
		e.business.Advance(2 * CombineWindow)
		gc := e.group(t, "Ringing", "warning")
		rc := e.run(t, gc, "ringing")
		e.exec(t, `INSERT INTO escalation_chains (org_id, public_id, name, created_at, updated_at)
			VALUES ($1, 'EC0000000000RG', 'ringing', $2, $2)`, e.orgID, c0)
		e.exec(t, `UPDATE escalation_runs SET chain_id = (SELECT id FROM escalation_chains
			WHERE public_id = 'EC0000000000RG') WHERE id = $1`, rc)
		e.callStep(t, gc, rc, 1, p1)
		counted := metrics.Pages.With("EC0000000000RG", groups.PageKindCall, groups.PageDelivered)
		before := counted.Get()
		e.gateway.during = func() {
			e.business.Advance(10 * time.Second)
			e.exec(t, `UPDATE escalation_runs SET state = 'stopped', ended_at = $2, stop_command = 'acknowledge'
				WHERE id = $1`, rc, e.business.Now())
		}
		e.round(t, s)
		e.gateway.during = nil
		if got := e.text(t, `SELECT state || ':' || coalesce(reason, '-') FROM pages WHERE alert_group_id = $1`, gc); got !=
			"delivered:-" {
			t.Errorf("the page of the call acknowledged while it rang %s", got)
		}
		if n := counted.Get() - before; n != 1 {
			t.Errorf("%d calls counted", n)
		}
	})
}

// TestIntegrationCallStops is C-30.FR-4 on PostgreSQL for the stop checks of the items: right before the first
// attempt, the Alert Group of a call action whose rule run stopped is dropped though it still fires, and the call is
// about the other; a later Page of the hook of muster dev, without a run or a Page, keeps the stop check of the
// item, so that the Alert Group is still dropped once its run stops; a call step after a start-over takes the stop
// check of its run without the stopped rule run of the call action before it, and its Alert Group goes; and a contact
// not confirmed is no contact the target may call.
func TestIntegrationCallStops(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, srv dbtest.Server) {
		e := setupCalls(t, srv, 2)
		s := e.sender("r1", e.gateway)
		p1 := e.users[0]
		g1, g2, g3 := e.group(t, "Rule", "warning"), e.group(t, "Step", "warning"), e.group(t, "Hook", "warning")
		r1, r2, r3 := e.run(t, g1, "payments"), e.run(t, g2, "devops"), e.run(t, g3, "search")
		rule := e.id(t, `INSERT INTO notification_rule_runs (org_id, alert_group_id, escalation_run_id, step_number,
			user_id, importance, actions, state, started_at)
			VALUES ($1, $2, $3, 1, $4, 'important', '[]', 'running', $5) RETURNING id`, e.orgID, g1, r1, p1, c0)
		queue := func(p PageCall) {
			t.Helper()
			if err := pgx.BeginFunc(t.Context(), e.d.Pool, func(tx pgx.Tx) error {
				_, _, err := e.calls.Queue(t.Context(), tx, p)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
		queue(PageCall{UserID: p1, GatewayID: e.gw, AlertGroupID: g1, Stop: StopRuleRun, Run: r1, RuleRun: rule})
		e.callStep(t, g2, r2, 1, p1)
		e.callStep(t, g3, r3, 1, p1)
		queue(PageCall{UserID: p1, GatewayID: e.gw, AlertGroupID: g3, Stop: StopNotFiring})
		if n := e.count(t, `SELECT count(*) FROM gateway_call_items WHERE alert_group_id = $1 AND escalation_run_id = $2
			AND page_id IS NOT NULL`, g3, r3); n != 1 {
			t.Errorf("the Page of the hook overwrote the stop check: %d", n)
		}
		// A call action of a rule, whose chain then starts over and whose new run calls by a step: the item takes the
		// stop check of the step, without the rule run, which stopped with the start-over.
		g4 := e.group(t, "Restarted", "warning")
		r4 := e.run(t, g4, "restarted")
		rule4 := e.id(t, `INSERT INTO notification_rule_runs (org_id, alert_group_id, escalation_run_id, step_number,
			user_id, importance, actions, state, started_at)
			VALUES ($1, $2, $3, 1, $4, 'important', '[]', 'running', $5) RETURNING id`, e.orgID, g4, r4, p1, c0)
		queue(PageCall{UserID: p1, GatewayID: e.gw, AlertGroupID: g4, Stop: StopRuleRun, Run: r4, RuleRun: rule4})
		e.exec(t, `UPDATE notification_rule_runs SET state = 'stopped', ended_at = $2 WHERE id = $1`, rule4, c0)
		e.exec(t, `UPDATE escalation_runs SET state = 'stopped', ended_at = $2, stop_command = 'started_over'
			WHERE id = $1`, r4, c0)
		e.exec(t, `UPDATE alert_groups SET chain_generation = 2 WHERE id = $1`, g4)
		r4b := e.id(t, `INSERT INTO escalation_runs (org_id, public_id, alert_group_id, chain_name, sources, steps,
			state, generation, started_at)
			VALUES ($1, 'ER00000000R004', $2, 'restarted', '[{"kind":"route"}]', '[]', 'running', 2, $3) RETURNING id`,
			e.orgID, g4, c0)
		e.callStep(t, g4, r4b, 1, p1)
		if n := e.count(t, `SELECT count(*) FROM gateway_call_items WHERE alert_group_id = $1 AND escalation_run_id = $2
			AND notification_rule_run_id IS NULL`, g4, r4b); n != 1 {
			t.Errorf("the call step did not take the stop check: %d", n)
		}
		e.exec(t, `UPDATE notification_rule_runs SET state = 'stopped', ended_at = $2 WHERE id = $1`, rule, c0)
		e.exec(t, `UPDATE escalation_runs SET state = 'stopped', ended_at = $2, stop_command = 'started_over'
			WHERE id = $1`, r3, c0)
		e.round(t, s)
		if got := e.gateway.sentTexts(); len(got) != 1 || !strings.Contains(got[0], "Step") ||
			!strings.Contains(got[0], "Restarted") || strings.Contains(got[0], "Rule") ||
			strings.Contains(got[0], "Hook") {
			t.Fatalf("the call %q", got)
		}
		if n := e.count(t, `SELECT count(*) FROM gateway_call_items WHERE alert_group_id IN ($1, $2)
			AND dropped_at IS NOT NULL`, g1, g3); n != 2 {
			t.Errorf("%d items dropped", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE id IN ($1, $2) AND status = 'firing'`, g1, g3); n != 2 {
			t.Errorf("%d dropped alert groups still fire", n)
		}

		// A contact not confirmed is no contact to call.
		p2 := e.users[1]
		e.exec(t, `UPDATE gateway_contacts SET confirmed_at = NULL WHERE user_id = $1`, p2)
		target, err := e.calls.Target(t.Context(), e.d.Pool, e.gw, "", []int64{p1, p2})
		if err != nil || !target.Live || !slices.Equal(target.Callable, []int64{p1}) {
			t.Errorf("the target %+v, %v", target, err)
		}
	})
}

// TestIntegrationCallStopsAttached is C-37.FR-4, C-37.AC-2 and C-30.FR-4 on PostgreSQL: right before the first attempt,
// a call drops the Alert Group attached to a main Alert Group, though it still fires and the run of its call step ran
// out, as the last step of its chain, or its call action's rule run never stopped, and a call left with none of its
// Alert Groups is not sent, ending dropped; the Alert Group of another call, attached to none, is called.
func TestIntegrationCallStopsAttached(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, srv dbtest.Server) {
		e := setupCalls(t, srv, 2)
		s := e.sender("r1", e.gateway)
		p1, p2 := e.users[0], e.users[1]
		attached, ruled := e.group(t, "Attached", "warning"), e.group(t, "Ruled", "warning")
		free, main := e.group(t, "Free", "warning"), e.group(t, "Main", "warning")
		ra, rr, rf := e.run(t, attached, "payments"), e.run(t, ruled, "devops"), e.run(t, free, "search")
		e.callStep(t, attached, ra, 3, p1)
		rule := e.id(t, `INSERT INTO notification_rule_runs (org_id, alert_group_id, escalation_run_id, step_number,
			user_id, importance, actions, state, started_at)
			VALUES ($1, $2, $3, 1, $4, 'important', '[]', 'running', $5) RETURNING id`, e.orgID, ruled, rr, p1, c0)
		if err := pgx.BeginFunc(t.Context(), e.d.Pool, func(tx pgx.Tx) error {
			_, _, err := e.calls.Queue(t.Context(), tx, PageCall{UserID: p1, GatewayID: e.gw, AlertGroupID: ruled,
				Stop: StopRuleRun, Run: rr, RuleRun: rule})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		e.callStep(t, free, rf, 1, p2)
		// The run of the call step ran out with its last step; then both Alert Groups are attached to a firing main
		// Alert Group, whose runs the Attach leaves as they are: still firing, they are stopped on it all the same.
		e.exec(t, `UPDATE escalation_runs SET state = 'ran_out', ended_at = $2 WHERE id = $1`, ra, c0)
		e.exec(t, `UPDATE alert_groups SET attached_to_id = $3 WHERE id IN ($1, $2)`, attached, ruled, main)
		e.round(t, s)
		if got := e.gateway.sentTexts(); len(got) != 1 || !strings.Contains(got[0], "Free") ||
			strings.Contains(got[0], "Attached") || strings.Contains(got[0], "Ruled") {
			t.Fatalf("the calls %q", got)
		}
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE user_id = $1 AND state = 'dropped'`, p1); n != 1 {
			t.Errorf("%d calls of the attached alert groups dropped", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE id IN ($1, $2) AND status = 'firing'`, attached,
			ruled); n != 2 {
			t.Errorf("%d attached alert groups still fire", n)
		}
	})
}

// TestIntegrationCallStopsKeptBack is C-34.FR-14, FR-15, C-34.AC-9 and C-30.FR-4 on PostgreSQL: right before the first
// attempt, a call drops the Alert Group that Maintenance windows keep back, though it still fires and the run of its
// call step ran out, as the last step of its chain, or its call action's rule run never stopped, and a call left with
// none of its Alert Groups is not sent, ending dropped; the Alert Group of another call, not kept back, is called.
func TestIntegrationCallStopsKeptBack(t *testing.T) {
	dbtest.ForEach(t, func(t *testing.T, srv dbtest.Server) {
		e := setupCalls(t, srv, 2)
		s := e.sender("r1", e.gateway)
		p1, p2 := e.users[0], e.users[1]
		kept, ruled, free := e.group(t, "Kept", "warning"), e.group(t, "Ruled", "warning"), e.group(t, "Free", "warning")
		rk, rr, rf := e.run(t, kept, "payments"), e.run(t, ruled, "devops"), e.run(t, free, "search")
		e.callStep(t, kept, rk, 3, p1)
		rule := e.id(t, `INSERT INTO notification_rule_runs (org_id, alert_group_id, escalation_run_id, step_number,
			user_id, importance, actions, state, started_at)
			VALUES ($1, $2, $3, 1, $4, 'important', '[]', 'running', $5) RETURNING id`, e.orgID, ruled, rr, p1, c0)
		if err := pgx.BeginFunc(t.Context(), e.d.Pool, func(tx pgx.Tx) error {
			_, _, err := e.calls.Queue(t.Context(), tx, PageCall{UserID: p1, GatewayID: e.gw, AlertGroupID: ruled,
				Stop: StopRuleRun, Run: rr, RuleRun: rule})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		e.callStep(t, free, rf, 1, p2)
		// The run of the call step ran out with its last step; then a window keeps both Alert Groups back.
		e.exec(t, `UPDATE escalation_runs SET state = 'ran_out', ended_at = $2 WHERE id = $1`, rk, c0)
		e.exec(t, `UPDATE alert_groups SET kept_back = true WHERE id IN ($1, $2)`, kept, ruled)
		e.round(t, s)
		if got := e.gateway.sentTexts(); len(got) != 1 || !strings.Contains(got[0], "Free") ||
			strings.Contains(got[0], "Kept") || strings.Contains(got[0], "Ruled") {
			t.Fatalf("the calls %q", got)
		}
		if n := e.count(t, `SELECT count(*) FROM gateway_calls WHERE user_id = $1 AND state = 'dropped'`, p1); n != 1 {
			t.Errorf("%d calls of the kept-back alert groups dropped", n)
		}
		if n := e.count(t, `SELECT count(*) FROM alert_groups WHERE id IN ($1, $2) AND status = 'firing'`, kept,
			ruled); n != 2 {
			t.Errorf("%d kept-back alert groups still fire", n)
		}
	})
}
