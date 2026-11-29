// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package gateways

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/bridge"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/db"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/gateways/dbgen"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/outbound"
)

// signKeys sign with one fixed key, as an opened Keyring does.
type signKeys struct{}

func (signKeys) Sign(keyring.Purpose, []byte) ([]byte, string, error) {
	return bytes.Repeat([]byte{7}, 32), "k-0123456789abcdef", nil
}
func (signKeys) VerifyPrefix(keyring.Purpose, string, []byte, []byte) (bool, error) { return true, nil }
func (signKeys) KeyIDs() []string                                                   { return []string{"k-0123456789abcdef"} }

// failKeys cannot sign.
type failKeys struct{ signKeys }

func (failKeys) Sign(keyring.Purpose, []byte) ([]byte, string, error) {
	return nil, "", errors.New("the keyring is not open")
}

// sent is one call of the gateway.
type sent struct {
	call delivery.Call
	n    delivery.Notification
}

// notifier is the Notification gateway of the tests: it records each notification and answers with the next scripted
// outcome, ok with the id n<N> when none is left.
type notifier struct {
	mu       sync.Mutex
	sent     []sent
	outcomes []delivery.Outcome
	// during runs while a call is made, as what happens between its preparation and its end.
	during func()
}

func (g *notifier) Notify(_ context.Context, c delivery.Call, n delivery.Notification) delivery.Outcome {
	if g.during != nil {
		g.during()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sent = append(g.sent, sent{call: c, n: n})
	if len(g.outcomes) > 0 {
		o := g.outcomes[0]
		g.outcomes = g.outcomes[1:]
		return o
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "n" + strconv.Itoa(len(g.sent))}
}

func (g *notifier) script(o ...delivery.Outcome) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.outcomes = append(g.outcomes, o...)
}

func (g *notifier) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.sent)
}

func (g *notifier) last() sent {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sent[len(g.sent)-1]
}

// limiter is the limiter of the tests: a token is free unless deny, due at due then; holds records the holds.
type limiter struct {
	mu    sync.Mutex
	deny  bool
	due   time.Time
	holds []time.Time
	err   error
}

func (l *limiter) ConnectionToken(_ context.Context, _ DBTX, orgID, connection int64, _ time.Time) (bool, time.Time,
	error) {
	if orgID != 1 || connection == 0 {
		return false, time.Time{}, errors.New("the wrong connection")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.deny, l.due, l.err
}

func (l *limiter) HoldConnection(_ context.Context, _ DBTX, _, _ int64, until time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.holds = append(l.holds, until)
	return l.err
}

// pages records how calls ended, as the dispatcher would settle their Pages: every outcome, and the page_not_delivered
// of a call Not delivered on its Alert Groups, whose recording ran counts once committed.
type pages struct {
	mu       sync.Mutex
	outcomes []groups.CallOutcome
	pages    []recordedPage
	err      error
	ran      int
	// hook runs before an outcome is settled, as another transaction would commit meanwhile.
	hook func()
}

type recordedPage struct {
	ids  []int64
	page groups.Page
}

func (p *pages) SettleCall(_ context.Context, _ groups.DBTX, o groups.CallOutcome) (func(context.Context), error) {
	if p.hook != nil {
		p.hook()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return nil, p.err
	}
	p.outcomes = append(p.outcomes, o)
	if o.Accepted || o.Reason == "" {
		return nil, nil
	}
	gw := o.Gateway
	p.pages = append(p.pages, recordedPage{ids: slices.Clone(o.Groups), page: groups.Page{
		Users: []groups.PagedUser{o.User}, Gateway: &gw, Reason: o.Reason}})
	return func(context.Context) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.ran++
	}, nil
}

// senderEnv is a sender of Organization 1 over the fake calls, with its queue, clocks and the log it wrote.
type senderEnv struct {
	s        *Sender
	q        *Calls
	f        *fakeCalls
	gw       *notifier
	lim      *limiter
	pages    *pages
	business *clock.Manual
	real     *clock.Manual
	log      *bytes.Buffer
}

func newSender(t *testing.T) *senderEnv {
	t.Helper()
	q, f, business := queue()
	realClock := clock.NewManual(c0)
	e := &senderEnv{q: q, f: f, gw: &notifier{}, lim: &limiter{}, pages: &pages{}, business: business,
		real: realClock,
		log:  &bytes.Buffer{}}
	// One call at a time: the fake's transactions are not isolated from one another, and these tests follow the order
	// of the calls; round_test.go and the integration tests attempt several at once.
	e.s = &Sender{OrgID: 1, Store: f, Lease: db.Lease{Owner: "r1", Duration: SenderLease,
		Clocks: clock.Clocks{Business: business, Real: realClock}}, Gateway: e.gw, Limiter: e.lim, Keys: signKeys{},
		Pages: e.pages, Log: logging.New(e.log, logging.LevelInfo), Random: func() float64 { return 0 },
		Concurrency: 1}
	return e
}

// attempt prepares the claimed call r outside any round and, when it is due, ends it or sends it and records the
// outcome, as one attempt of a round does.
func (s *Sender) attempt(ctx context.Context, r dbgen.ClaimDueCallsRow) {
	c, err := s.prepare(ctx, r)
	if err == nil && c != nil {
		err = s.finish(ctx, c)
	}
	s.failed(ctx, r.PublicID, err)
}

// round runs one round of the sender.
func (e *senderEnv) round(t *testing.T) time.Duration {
	t.Helper()
	next, err := e.s.Round(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return next
}

// advance moves both clocks.
func (e *senderEnv) advance(d time.Duration) {
	e.business.Advance(d)
	e.real.Advance(d)
}

func (e *senderEnv) page(t *testing.T, user, gateway, group int64) {
	t.Helper()
	page(t, e.q, user, gateway, group)
}

// counted is the value of muster_gateway_calls_total for the gateway 10 and outcome.
func counted(outcome string) uint64 {
	return metrics.GatewayCalls.With("CN00000000GW10", outcome).Get()
}

// delays is muster_gateway_call_delay_seconds of one gateway's Connection as /metrics serves it: the observations,
// their sum and the cumulative count of each bucket by its le.
type delays struct {
	count, sum float64
	le         map[string]float64
}

// delaysOf reads delays of the gateway's Connection publicID from /metrics.
func delaysOf(t *testing.T, publicID string) delays {
	t.Helper()
	name := "muster_gateway_call_delay_seconds"
	labels := `{connection="` + publicID + `"}`
	d := delays{le: map[string]float64{}}
	for line := range strings.Lines(scrape(t)) {
		series, value, ok := strings.Cut(strings.TrimSpace(line), " ")
		v, err := strconv.ParseFloat(value, 64)
		if !ok || err != nil {
			continue
		}
		switch series {
		case name + "_count" + labels:
			d.count = v
		case name + "_sum" + labels:
			d.sum = v
		}
		if le, ok := strings.CutPrefix(series, name+`_bucket{connection="`+publicID+`",le="`); ok {
			d.le[strings.TrimSuffix(le, `"}`)] = v
		}
	}
	return d
}

// since is what d observed after before.
func (d delays) since(before delays) delays {
	out := delays{count: d.count - before.count, sum: d.sum - before.sum, le: map[string]float64{}}
	for le, n := range d.le {
		out.le[le] = n - before.le[le]
	}
	return out
}

// near reports whether the sum of seconds got is want, within the rounding of floats.
func near(got, want float64) bool {
	return math.Abs(got-want) < 1e-6
}

// TestSenderCombining is C-30.AC-3 and FR-2, FR-5 on a manual clock: of three Pages to one person within
// gateway.combine_window, the first reaches the gateway at once, under the key calls/<public_id> in the delivery
// client class, with the person's confirmed contact, a text that names the Alert Group by number, title and Severity
// level and says how to acknowledge, and action data that names the call, signed, within 64 bytes; the other two wait
// as one call until the window after the first one ended has passed, and when the second one is acknowledged
// meanwhile, that call is about the third only. Accepted attempts count as accepted.
func TestSenderCombining(t *testing.T) {
	e := newSender(t)
	before := counted("accepted")
	e.page(t, 1, 10, 1)
	e.round(t)
	if e.gw.count() != 1 {
		t.Fatalf("%d notifications", e.gw.count())
	}
	first := e.gw.last()
	call := e.f.calls[0]
	if first.call.Class != outbound.ClassDelivery || first.call.Key != "calls/"+call.publicID ||
		first.n.Connection != 10 || first.n.Contact != "+10000000001" || first.n.Language != "en" ||
		first.n.Text != "Muster: 1 Alert Group needs you. #1 Disk1, warning. Press 1 to acknowledge." ||
		first.n.Action == nil || first.n.Action.Label != "Press 1 to acknowledge." ||
		len(first.n.Action.Data) > buttons.MaxLen {
		t.Fatalf("the first call %+v %+v", first.call, first.n)
	}
	a, err := buttons.Verify(signKeys{}, first.n.Action.Data, "")
	if err != nil || a.Subject != buttons.SubjectCall || a.PublicID != call.publicID ||
		a.Command != buttons.CommandAcknowledge {
		t.Errorf("the action data names %+v, %v", a, err)
	}
	if call.state != CallAccepted || call.notification.String != "n1" || call.attempts != 1 ||
		call.contactID.Int64 != 501 || !call.ended.Time.Equal(c0) || call.owner != "" || call.text.Valid ||
		call.language.String != "en" {
		t.Errorf("the first call %+v", call)
	}
	if got := counted("accepted"); got != before+1 {
		t.Errorf("accepted %d, want %d", got, before+1)
	}

	e.advance(10 * time.Second)
	e.page(t, 1, 10, 2)
	e.page(t, 1, 10, 3)
	e.s.MaxWait = 5 * time.Minute
	if next := e.round(t); e.gw.count() != 1 || next != CombineWindow-10*time.Second {
		t.Fatalf("within the window: %d notifications, next round in %v", e.gw.count(), next)
	}
	e.f.setStatus(2, "acknowledged")
	e.advance(51 * time.Second)
	e.round(t)
	if e.gw.count() != 2 {
		t.Fatalf("%d notifications after the window", e.gw.count())
	}
	second := e.gw.last()
	if second.n.Text != "Muster: 1 Alert Group needs you. #3 Disk3, warning. Press 1 to acknowledge." ||
		len(second.n.Action.Data) > buttons.MaxLen || second.call.Key == first.call.Key {
		t.Errorf("the second call %+v %+v", second.call, second.n)
	}
	if got := e.f.itemsOf(e.f.calls[1].id); !slices.Equal(got, []string{"+Disk3", "-Disk2"}) {
		t.Errorf("the second call is about %v", got)
	}
	if strings.Contains(e.log.String(), "+10000000001") || strings.Contains(e.log.String(), "Disk") {
		t.Errorf("the log carries the contact or the text:\n%s", e.log)
	}
}

// TestSenderText is C-30.FR-5 and C-12.FR-3: the text of a call about several Alert Groups names each by number,
// title and Severity level, in the language of the person's profile, Russian with its plurals.
func TestSenderText(t *testing.T) {
	en := []string{"Muster: 2 Alert Groups need you. #1 Disk1, warning. #4 Down, critical. Press 1 to acknowledge."}
	e := newSender(t)
	e.page(t, 1, 10, 1)
	e.page(t, 1, 10, 4)
	e.round(t)
	if got := e.gw.last().n.Text; got != en[0] {
		t.Errorf("English: %q", got)
	}
	for n, want := range map[int]string{1: "Muster: вас ждёт 1 группа алертов.", 2: "Muster: вас ждут 2 группы алертов.",
		4: "Muster: вас ждут 4 группы алертов."} {
		e := newSender(t)
		for id := range int64(n) {
			e.f.group(10+id, "G", "warning")
			e.page(t, 2, 10, 10+id)
		}
		e.round(t)
		got := e.gw.last()
		if !strings.HasPrefix(got.n.Text, want+" #10 G, уровень warning.") || got.n.Language != "ru" ||
			!strings.HasSuffix(got.n.Text, "Нажмите 1, чтобы подтвердить.") ||
			got.n.Action.Label != "Нажмите 1, чтобы подтвердить." {
			t.Errorf("%d in Russian: %+v", n, got.n)
		}
	}
	if got := callText("ru", make([]dbgen.ListCallGroupsRow, 5)); !strings.HasPrefix(got, "Muster: вас ждут 5 групп алертов.") {
		t.Errorf("5 in Russian: %q", got)
	}
}

// TestSenderRetries is C-30.AC-3 and C-11.FR-2 for calls: an attempt the gateway answers transient is retried after
// delivery.transient_backoff with the same Idempotency-Key, contact and text until it is accepted, counting each
// attempt; the Page that comes due meanwhile does not join the call being retried but waits for the next one, due
// gateway.combine_window after the retried call ended; a replayed answer is accepted.
func TestSenderRetries(t *testing.T) {
	e := newSender(t)
	transient := counted("transient")
	e.gw.script(delivery.Outcome{Kind: delivery.OutcomeTransient, Error: "bridge down"},
		delivery.Outcome{Kind: delivery.OutcomeTransient, Error: "bridge down"},
		delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: "n1", Replayed: true})
	e.page(t, 1, 10, 1)
	e.round(t)
	call := e.f.calls[0]
	if call.state != CallSending || call.attempts != 1 || call.errorClass.String != "transient" ||
		!call.nextAttempt.Time.Equal(c0.Add(delivery.TransientFirstStep)) || call.owner != "" {
		t.Fatalf("after the first attempt %+v", call)
	}
	e.page(t, 1, 10, 2)
	e.round(t)
	if e.gw.count() != 1 {
		t.Fatalf("a retry before its backoff: %d", e.gw.count())
	}
	for range 2 {
		e.advance(delivery.TransientFirstStep)
		e.round(t)
	}
	if e.gw.count() != 3 {
		t.Fatalf("%d attempts", e.gw.count())
	}
	for _, s := range e.gw.sent {
		if s.call.Key != e.gw.sent[0].call.Key || s.n.Text != e.gw.sent[0].n.Text || s.n.Contact != "+10000000001" {
			t.Errorf("an attempt %+v differs from the first %+v", s, e.gw.sent[0])
		}
	}
	if !strings.Contains(e.gw.sent[0].n.Text, "#1 Disk1") || strings.Contains(e.gw.sent[2].n.Text, "Disk2") {
		t.Errorf("the call took an Alert Group after its first attempt: %q", e.gw.sent[2].n.Text)
	}
	call = e.f.calls[0]
	if call.state != CallAccepted || call.attempts != 3 {
		t.Errorf("the retried call %+v", call)
	}
	if got := counted("transient"); got != transient+2 {
		t.Errorf("transient %d, want %d", got, transient+2)
	}
	if !strings.Contains(e.log.String(), `"replayed":true`) {
		t.Errorf("the replayed answer was not logged:\n%s", e.log)
	}
	waiting := e.f.calls[1]
	if waiting.state != CallWaiting || !waiting.notBefore.Time.Equal(e.business.Now().Add(CombineWindow)) ||
		!slices.Equal(e.f.itemsOf(waiting.id), []string{"+Disk2"}) {
		t.Errorf("the call waiting behind it %+v %v", waiting, e.f.itemsOf(waiting.id))
	}
}

// rotatingKeys sign with the key k-0123456789abcdef first, and with k-fedcba9876543210 once rotated, as a Keyring
// whose active key changed between two attempts.
type rotatingKeys struct {
	signKeys
	rotated bool
}

func (k *rotatingKeys) Sign(keyring.Purpose, []byte) ([]byte, string, error) {
	if k.rotated {
		return bytes.Repeat([]byte{9}, 32), "k-fedcba9876543210", nil
	}
	return bytes.Repeat([]byte{7}, 32), "k-0123456789abcdef", nil
}

func (k *rotatingKeys) KeyIDs() []string { return []string{"k-0123456789abcdef", "k-fedcba9876543210"} }

// TestSenderSignsOnce is the Note of S-173: the action data of a call is signed once, at its first attempt, with the
// active key, whose id the call keeps; a retry after the active key changed sends the same data, and the end of the
// call clears the data and keeps the key id. A call that a replica of an earlier version started has no data, and
// each of its attempts is signed with the active key, as before.
func TestSenderSignsOnce(t *testing.T) {
	e := newSender(t)
	keys := &rotatingKeys{}
	e.s.Keys = keys
	e.gw.script(delivery.Outcome{Kind: delivery.OutcomeTransient}, delivery.Outcome{Kind: delivery.OutcomeTransient})
	e.page(t, 1, 10, 1)
	e.round(t)
	call := e.f.calls[0]
	first := e.gw.last().n.Action.Data
	if call.buttonKeyID.String != "k-0123456789abcdef" || call.actionData.String != first {
		t.Fatalf("the started call %+v", call)
	}
	keys.rotated = true
	e.advance(delivery.TransientFirstStep)
	e.round(t)
	if got := e.gw.last().n.Action.Data; got != first {
		t.Errorf("a retry after the rotation sent %q, want %q", got, first)
	}
	// A call of an earlier version, without data, is signed with the active key at its attempt.
	e.f.calls[0].actionData, e.f.calls[0].buttonKeyID = pgtype.Text{}, pgtype.Text{}
	e.advance(2 * delivery.TransientFirstStep)
	e.round(t)
	a, err := buttons.Verify(keys, e.gw.last().n.Action.Data, "")
	if e.gw.count() != 3 || e.gw.last().n.Action.Data == first || err != nil || a.PublicID != call.publicID {
		t.Errorf("the attempt of an earlier version's call: %d attempts, %q, %v", e.gw.count(),
			e.gw.last().n.Action.Data, err)
	}
	call = e.f.calls[0]
	if call.state != CallAccepted || call.actionData.Valid {
		t.Errorf("the ended call %+v", call)
	}
	e.page(t, 1, 10, 2)
	e.advance(CombineWindow)
	e.round(t)
	if ended := e.f.calls[1]; ended.state != CallAccepted || ended.actionData.Valid ||
		ended.buttonKeyID.String != "k-fedcba9876543210" {
		t.Errorf("the next call %+v", ended)
	}
}

// TestSenderRetriesEnd: once every Alert Group of a call being retried has stopped, its retries end and it ends
// dropped, which starts the window of the call waiting behind it; while one still fires, it is retried.
func TestSenderRetriesEnd(t *testing.T) {
	e := newSender(t)
	e.gw.script(delivery.Outcome{Kind: delivery.OutcomeTransient}, delivery.Outcome{Kind: delivery.OutcomeTransient})
	e.page(t, 1, 10, 1)
	e.page(t, 1, 10, 2)
	e.round(t)
	e.page(t, 1, 10, 3)
	e.f.setStatus(1, "snoozed")
	e.advance(delivery.TransientFirstStep)
	e.round(t)
	if e.gw.count() != 2 || e.f.calls[0].state != CallSending {
		t.Fatalf("one Alert Group still fires: %d attempts, %+v", e.gw.count(), e.f.calls[0])
	}
	e.f.setStatus(2, "resolved")
	e.advance(delivery.TransientFirstStep)
	e.round(t)
	call := e.f.calls[0]
	if e.gw.count() != 2 || call.state != CallDropped || !call.ended.Valid || call.attempts != 2 {
		t.Fatalf("after all stopped: %d attempts, %+v", e.gw.count(), call)
	}
	if !strings.Contains(e.log.String(), `"event":"gateway_call_dropped"`) || e.pages.ran != 0 {
		t.Errorf("no gateway_call_dropped, or a page_not_delivered:\n%s", e.log)
	}
	if w := e.f.calls[1]; !w.notBefore.Time.Equal(e.business.Now().Add(CombineWindow)) {
		t.Errorf("the waiting call %+v", w)
	}
}

// TestSenderDropped: a call whose Alert Groups were all acknowledged before its first attempt is not sent and ends
// dropped; it starts no window, so the next call goes at once.
func TestSenderDropped(t *testing.T) {
	e := newSender(t)
	e.page(t, 1, 10, 1)
	e.f.setStatus(1, "acknowledged")
	e.round(t)
	if e.gw.count() != 0 || e.f.calls[0].state != CallDropped || e.f.calls[0].attempts != 0 ||
		!slices.Equal(e.f.itemsOf(e.f.calls[0].id), []string{"-Disk1"}) {
		t.Fatalf("%d sent, %+v", e.gw.count(), e.f.calls[0])
	}
	e.page(t, 1, 10, 2)
	e.round(t)
	if e.gw.count() != 1 {
		t.Errorf("the next call: %d sent", e.gw.count())
	}
}

// TestSenderNotDelivered is C-30.FR-7 and AC-7: a call the gateway refuses with the class invalid, or fatally, ends
// Not delivered with call_refused; an answer Muster cannot classify, call_unknown; a used-up budget, call_budget_used
// — by attempts or by time; a person without a confirmed contact, no_confirmed_contact without any call; each records
// page_not_delivered for every Alert Group of the call, naming the person and the gateway, and starts the window.
func TestSenderNotDelivered(t *testing.T) {
	cases := []struct {
		name    string
		out     []delivery.Outcome
		reason  string
		class   string
		prepare func(e *senderEnv)
	}{
		{"invalid", []delivery.Outcome{{Kind: delivery.OutcomeUnknown, Status: 400, Error: "Bad number"}},
			groups.PageCallRefused, "unknown", nil},
		{"fatal", []delivery.Outcome{{Kind: delivery.OutcomeFatal, Status: 401}}, groups.PageCallRefused, "fatal", nil},
		{"unknown", []delivery.Outcome{{Kind: delivery.OutcomeUnknown, Status: 200}}, groups.PageCallUnknown,
			"unknown", nil},
		{"unanswered", []delivery.Outcome{{Kind: delivery.OutcomeUnknown, Status: 400, Unanswered: true}},
			groups.PageCallUnknown, "unknown", nil},
		{"gone", []delivery.Outcome{{Kind: delivery.OutcomeGone}}, groups.PageCallUnknown, "unknown", nil},
		{"budget by attempts", []delivery.Outcome{{Kind: delivery.OutcomeTransient}}, groups.PageCallBudgetUsed,
			"transient", func(e *senderEnv) {
				e.f.calls[0].state, e.f.calls[0].attempts = CallSending, delivery.TransientBudgetAttempts-1
				e.f.calls[0].firstAttempt = pgtype.Timestamptz{Time: c0, Valid: true}
				e.f.calls[0].language = pgtype.Text{String: "en", Valid: true}
				e.f.calls[0].text = pgtype.Text{String: "the text", Valid: true}
				e.f.calls[0].contactID = pgtype.Int8{Int64: 501, Valid: true}
			}},
		{"budget by time", []delivery.Outcome{{Kind: delivery.OutcomeTransient}}, groups.PageCallBudgetUsed,
			"transient", func(e *senderEnv) {
				e.f.calls[0].state, e.f.calls[0].attempts = CallSending, 2
				e.f.calls[0].firstAttempt = pgtype.Timestamptz{Time: c0, Valid: true}
				e.f.calls[0].firstFailed = pgtype.Timestamptz{Time: c0.Add(-delivery.TransientBudgetTime - 1),
					Valid: true}
				e.f.calls[0].language = pgtype.Text{String: "en", Valid: true}
				e.f.calls[0].text = pgtype.Text{String: "the text", Valid: true}
				e.f.calls[0].contactID = pgtype.Int8{Int64: 501, Valid: true}
			}},
		{"no contact", nil, groups.PageNoConfirmedContact, "", func(e *senderEnv) {
			delete(e.f.contacts, [2]int64{1, 10})
		}},
		{"contact removed while retried", nil, groups.PageNoConfirmedContact, "", func(e *senderEnv) {
			e.f.calls[0].state = CallSending
			e.f.calls[0].firstAttempt = pgtype.Timestamptz{Time: c0, Valid: true}
			e.f.calls[0].language = pgtype.Text{String: "en", Valid: true}
			e.f.calls[0].text = pgtype.Text{String: "the text", Valid: true}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newSender(t)
			e.gw.script(c.out...)
			e.page(t, 1, 10, 1)
			e.page(t, 1, 10, 4)
			if c.prepare != nil {
				c.prepare(e)
			}
			e.round(t)
			call := e.f.calls[0]
			if call.state != CallNotDelivered || call.reason.String != c.reason || call.errorClass.String != c.class {
				t.Fatalf("the call %+v", call)
			}
			if want := len(c.out); e.gw.count() != want {
				t.Errorf("%d calls, want %d", e.gw.count(), want)
			}
			if len(e.pages.pages) != 1 || e.pages.ran != 1 || !slices.Equal(e.pages.pages[0].ids, []int64{1, 4}) {
				t.Fatalf("page_not_delivered %+v, ran %d", e.pages.pages, e.pages.ran)
			}
			p := e.pages.pages[0].page
			if p.Reason != c.reason || len(p.Users) != 1 || p.Users[0] != (groups.PagedUser{ID: 1,
				PublicID: "SR0000000000P1", Name: "Petr", Login: "petr"}) || p.Gateway == nil ||
				*p.Gateway != (groups.PageGateway{ID: 10, PublicID: "CN00000000GW10", Name: "Gateway"}) {
				t.Errorf("the page %+v", p)
			}
			if !strings.Contains(e.log.String(), `"event":"gateway_call_not_delivered"`) ||
				!strings.Contains(e.log.String(), `"reason":"`+c.reason+`"`) {
				t.Errorf("the log:\n%s", e.log)
			}
			e.page(t, 1, 10, 2)
			if w := e.f.calls[1]; !w.notBefore.Time.Equal(e.business.Now().Add(CombineWindow)) {
				t.Errorf("the next call is due at %v", w.notBefore)
			}
		})
	}
}

// TestSenderRetryAfter: a RetryAfter waits exactly as asked plus the token margin, holds the gateway's limiter until
// then and counts no attempt; without a free limiter token a call waits until one is due, and a waiting call still
// takes Pages.
func TestSenderRetryAfter(t *testing.T) {
	e := newSender(t)
	e.gw.script(delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: 30 * time.Second,
		Scope: delivery.ScopeDestination})
	e.page(t, 1, 10, 1)
	e.round(t)
	call := e.f.calls[0]
	if call.attempts != 0 || call.errorClass.String != "retry_after" ||
		!call.nextAttempt.Time.Equal(c0.Add(30*time.Second+SenderTokenMargin)) ||
		!slices.Equal(e.lim.holds, []time.Time{c0.Add(30 * time.Second)}) {
		t.Fatalf("after a RetryAfter %+v, holds %v", call, e.lim.holds)
	}

	e = newSender(t)
	e.lim.deny, e.lim.due = true, c0.Add(time.Second)
	e.page(t, 1, 10, 1)
	e.round(t)
	if e.gw.count() != 0 || e.f.calls[0].state != CallWaiting ||
		!e.f.calls[0].nextAttempt.Time.Equal(c0.Add(time.Second+SenderTokenMargin)) {
		t.Fatalf("without a token: %d sent, %+v", e.gw.count(), e.f.calls[0])
	}
	e.page(t, 1, 10, 2)
	if len(e.f.calls) != 1 || len(e.f.itemsOf(e.f.calls[0].id)) != 2 {
		t.Errorf("a Page did not join the call that waits for a token: %+v", e.f.calls)
	}
	e.lim.deny = false
	e.advance(time.Second + SenderTokenMargin)
	e.round(t)
	if e.gw.count() != 1 || !strings.Contains(e.gw.last().n.Text, "2 Alert Groups") {
		t.Errorf("with a token: %+v", e.gw.sent)
	}
}

// TestSenderCallDelay is muster_gateway_call_delay_seconds on a manual clock: observed once per call, at the first
// attempt that is made, from the call's not_before. A call made at once observes 0; a later call held by
// gateway.combine_window observes only the time after the window; a call that waited for a limiter token observes the
// wait; a call whose start was kept, as a Page queued a call behind it, observes the time until the attempt made once
// it was due again; a call whose first attempt the gateway asked to wait, or failed transiently, observes that attempt
// and not its retry; a call dropped before any attempt, one Not delivered without an attempt, and one that Muster
// refused without reaching the gateway (NotSent) are not observed.
func TestSenderCallDelay(t *testing.T) {
	const gw, second = "CN00000000GW10", "CN00000000GW11"
	e := newSender(t)
	before := delaysOf(t, gw)
	e.page(t, 1, 10, 1)
	e.round(t)
	if d := delaysOf(t, gw).since(before); e.gw.count() != 1 || d.count != 1 || d.sum != 0 || d.le["0.1"] != 1 {
		t.Fatalf("a call made at once observed %+v", d)
	}

	// The first call ended at c0: the next one may go at c0 + CombineWindow, and goes 2 s later.
	e.advance(10 * time.Second)
	e.page(t, 1, 10, 2)
	before = delaysOf(t, gw)
	e.round(t)
	if d := delaysOf(t, gw).since(before); e.gw.count() != 1 || d.count != 0 {
		t.Fatalf("within the window: %d sent, observed %+v", e.gw.count(), d)
	}
	e.advance(CombineWindow - 10*time.Second + 2*time.Second)
	e.round(t)
	if d := delaysOf(t, gw).since(before); e.gw.count() != 2 || d.count != 1 || !near(d.sum, 2) ||
		d.le["1"] != 0 || d.le["2.5"] != 1 {
		t.Errorf("a call held by the window observed %+v", d)
	}

	e = newSender(t)
	e.lim.deny, e.lim.due = true, c0.Add(time.Second)
	before = delaysOf(t, gw)
	e.page(t, 1, 10, 1)
	e.round(t)
	e.lim.deny = false
	e.advance(time.Second + SenderTokenMargin)
	e.round(t)
	if d := delaysOf(t, gw).since(before); e.gw.count() != 1 || d.count != 1 ||
		!near(d.sum, (time.Second+SenderTokenMargin).Seconds()) {
		t.Errorf("a call that waited for a token observed %+v", d)
	}

	e = newSender(t)
	before = delaysOf(t, gw)
	e.page(t, 1, 10, 1)
	rows, err := e.f.ClaimDueCalls(t.Context(), claimParams(e.s))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	c, err := e.s.prepare(t.Context(), rows[0])
	if err != nil || c == nil {
		t.Fatal(c, err)
	}
	e.page(t, 1, 10, 2)
	if err := e.s.unstart(t.Context(), c, c0.Add(5*time.Second)); err != nil || e.callOf(0).state != CallSending {
		t.Fatalf("the start was not kept: %+v, %v", e.callOf(0), err)
	}
	e.advance(5 * time.Second)
	e.round(t)
	if d := delaysOf(t, gw).since(before); e.gw.count() != 1 || e.callOf(0).state != CallAccepted || d.count != 1 ||
		!near(d.sum, 5) {
		t.Errorf("a call whose start was kept observed %+v", d)
	}

	for _, first := range []delivery.Outcome{
		{Kind: delivery.OutcomeRetryAfter, RetryAfter: 30 * time.Second, Scope: delivery.ScopeDestination},
		{Kind: delivery.OutcomeTransient, Error: "unavailable"},
	} {
		e = newSender(t)
		e.gw.script(first)
		before = delaysOf(t, gw)
		e.page(t, 1, 10, 1)
		e.round(t)
		e.advance(e.callOf(0).nextAttempt.Time.Sub(e.business.Now()))
		e.round(t)
		if d := delaysOf(t, gw).since(before); e.gw.count() != 2 || e.callOf(0).state != CallAccepted ||
			d.count != 1 || d.sum != 0 {
			t.Errorf("after %s: %d sent, %+v, observed %+v", first.Kind, e.gw.count(), e.callOf(0), d)
		}
	}

	e = newSender(t)
	before, other := delaysOf(t, gw), delaysOf(t, second)
	e.page(t, 1, 10, 1)
	e.f.setStatus(1, "acknowledged")
	e.page(t, 2, 11, 2)
	e.round(t)
	if e.gw.count() != 0 || e.callOf(0).state != CallDropped || e.callOf(1).reason.String != groups.PageNoConfirmedContact {
		t.Fatalf("%d sent, %+v, %+v", e.gw.count(), e.callOf(0), e.callOf(1))
	}
	if d, o := delaysOf(t, gw).since(before), delaysOf(t, second).since(other); d.count != 0 || o.count != 0 {
		t.Errorf("calls without an attempt observed %+v and %+v", d, o)
	}

	e = newSender(t)
	e.gw.script(delivery.Outcome{Kind: delivery.OutcomeFatal, Error: bridge.MessageNotGateway, NotSent: true})
	before = delaysOf(t, gw)
	e.page(t, 1, 10, 1)
	e.round(t)
	if d := delaysOf(t, gw).since(before); e.callOf(0).reason.String != groups.PageGatewayDeleted || d.count != 0 {
		t.Errorf("a call that Muster refused without reaching the gateway: %+v, observed %+v", e.callOf(0), d)
	}
}

// TestSenderCriticalFirst: of the due calls, those about critical Alert Groups are claimed and sent first, then by
// when they came due.
func TestSenderCriticalFirst(t *testing.T) {
	e := newSender(t)
	e.page(t, 1, 10, 1)
	e.advance(time.Second)
	e.page(t, 2, 10, 2)
	e.advance(time.Second)
	e.page(t, 1, 11, 4)
	e.round(t)
	var order []string
	for _, s := range e.gw.sent {
		order = append(order, s.n.Contact)
	}
	if !slices.Equal(order, []string{"+10000000003", "+10000000001", "+10000000002"}) {
		t.Errorf("sent to %v", order)
	}
}

// TestSenderLease: a call whose lease ran out before its preparation, or went to another replica before its outcome
// was recorded, changes nothing: the replica that holds the lease sends it again with the same key, and
// page_not_delivered is not recorded twice.
func TestSenderLease(t *testing.T) {
	e := newSender(t)
	e.page(t, 1, 10, 1)
	rows, err := e.f.ClaimDueCalls(t.Context(), claimParams(e.s))
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	e.real.Advance(SenderLease)
	e.s.attempt(t.Context(), rows[0])
	if e.gw.count() != 0 || e.f.calls[0].state != CallWaiting {
		t.Errorf("an expired lease: %d sent, %+v", e.gw.count(), e.f.calls[0])
	}

	e = newSender(t)
	e.page(t, 1, 10, 1)
	e.gw.script(delivery.Outcome{Kind: delivery.OutcomeUnknown, Status: 400})
	rows, _ = e.f.ClaimDueCalls(t.Context(), claimParams(e.s))
	c, err := e.s.prepare(t.Context(), rows[0])
	if err != nil || c == nil {
		t.Fatal(c, err)
	}
	e.f.calls[0].owner = "r2"
	if err := e.s.send(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if e.f.calls[0].state != CallSending || e.pages.ran != 0 {
		t.Errorf("another replica's call %+v, page_not_delivered ran %d", e.f.calls[0], e.pages.ran)
	}
	e.f.calls[0].owner = "r1"
	if err := e.s.record(t.Context(), c, delivery.Outcome{Kind: delivery.OutcomeOK}); err != nil ||
		e.f.calls[0].state != CallAccepted {
		t.Errorf("the accepted call %+v, %v", e.f.calls[0], err)
	}
	for _, out := range []delivery.Outcome{{Kind: delivery.OutcomeOK}, {Kind: delivery.OutcomeTransient},
		{Kind: delivery.OutcomeRetryAfter}} {
		if err := e.s.record(t.Context(), c, out); err != nil {
			t.Errorf("%s of an ended call: %v", out.Kind, err)
		}
	}
}

func claimParams(s *Sender) dbgen.ClaimDueCallsParams {
	p := s.Lease.Params(s.batch())
	return dbgen.ClaimDueCallsParams{OrgID: s.OrgID, Owner: p.Owner, LeaseUntil: p.LeaseUntil, Due: p.Due, Now: p.Now, Lim: p.Limit}
}

// TestSenderFailures: a failed query or signature fails the attempt, logged as gateway_call_failed without the
// contact or the text, and leaves the call to be attempted again; a failed claim or read of the next work fails the
// round.
func TestSenderFailures(t *testing.T) {
	boom := errors.New("boom")
	for _, q := range []string{"LockCallPerson", "GetLeasedCall", "ListCallGroups", "DropCallItems", "CallContact",
		"RescheduleCall", "StartCall", "EndCall", "ReleaseWaitingCall", "RenewCallLease", "RecordCallRetry",
		"limiter", "hold", "pages", "keys"} {
		t.Run(q, func(t *testing.T) {
			e := newSender(t)
			e.page(t, 1, 10, 1)
			switch q {
			case "limiter":
				e.lim.err = boom
			case "hold":
				e.lim.err = boom
				e.gw.script(delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: time.Second})
				e.lim.deny = false
				e.s.Limiter = &holdFails{limiter: e.lim}
			case "pages":
				e.pages.err = boom
				e.gw.script(delivery.Outcome{Kind: delivery.OutcomeFatal})
			case "keys":
				e.s.Keys = failKeys{}
			case "DropCallItems":
				e.f.setStatus(1, "acknowledged")
				e.f.fail[q] = boom
			case "RescheduleCall":
				e.lim.deny = true
				e.f.fail[q] = boom
			case "ReleaseWaitingCall", "RenewCallLease":
				e.gw.script(delivery.Outcome{Kind: delivery.OutcomeTransient})
				e.round(t)
				e.advance(delivery.TransientFirstStep)
				e.f.fail[q] = boom
			case "RecordCallRetry":
				e.gw.script(delivery.Outcome{Kind: delivery.OutcomeTransient})
				e.f.fail[q] = boom
			default:
				e.f.fail[q] = boom
			}
			if _, err := e.s.Round(t.Context()); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(e.log.String(), `"event":"gateway_call_failed"`) ||
				strings.Contains(e.log.String(), "+10000000001") {
				t.Errorf("the log:\n%s", e.log)
			}
		})
	}
	for _, q := range []string{"ClaimDueCalls", "NextCallWork"} {
		e := newSender(t)
		e.f.fail[q] = boom
		if _, err := e.s.Round(t.Context()); !errors.Is(err, boom) {
			t.Errorf("%s: %v", q, err)
		}
	}
}

// holdFails is a limiter whose tokens are free but whose holds fail.
type holdFails struct{ *limiter }

func (h *holdFails) ConnectionToken(context.Context, DBTX, int64, int64, time.Time) (bool, time.Time, error) {
	return true, time.Time{}, nil
}

// TestSenderRun: the sender runs rounds until its context ends, waking at once on Wake, waiting at least
// SenderMinWait and at most MaxWait, and backs off after a failed round.
func TestSenderRun(t *testing.T) {
	e := newSender(t)
	e.page(t, 1, 10, 1)
	ctx, cancel := context.WithCancel(t.Context())
	var waits []time.Duration
	e.s.MaxWait = 10 * time.Second
	e.s.Wait = func(_ context.Context, d time.Duration, wake <-chan struct{}) {
		waits = append(waits, d)
		switch len(waits) {
		case 1:
			e.f.fail["ClaimDueCalls"] = errors.New("boom")
		case 2:
			delete(e.f.fail, "ClaimDueCalls")
			e.s.Wake()
			e.s.Wake()
			<-wake
		default:
			cancel()
		}
	}
	e.s.Run(ctx)
	if e.gw.count() != 1 || len(waits) != 3 || waits[0] != 10*time.Second || waits[1] < SenderFailureBackoff/2 {
		t.Errorf("%d sent, waits %v", e.gw.count(), waits)
	}
	if got := callOutcome(delivery.OutcomeMarkupRejected); got != "unknown" {
		t.Errorf("markup_rejected counts as %s", got)
	}
	if (&Sender{}).limiter() == nil || (&Sender{}).batch() != SenderBatch || (&Sender{}).maxWait() != SenderMaxWait ||
		(&Sender{}).concurrency() != SenderConcurrency {
		t.Error("the defaults")
	}
	woken := make(chan struct{})
	close(woken)
	waitReal(t.Context(), time.Hour, woken)
	waitReal(t.Context(), time.Millisecond, nil)
	ended, stop := context.WithCancel(t.Context())
	stop()
	waitReal(ended, time.Hour, nil)
}

// TestSenderRepageAfterDrop: an Alert Group dropped from a waiting call whose preparation then found no limiter token
// is not lost when it is Paged again before the call goes: the Page queues it again, and the call is about it.
func TestSenderRepageAfterDrop(t *testing.T) {
	e := newSender(t)
	e.page(t, 1, 10, 1)
	e.page(t, 1, 10, 2)
	e.f.setStatus(2, "acknowledged")
	e.lim.deny, e.lim.due = true, c0.Add(time.Second)
	e.round(t)
	if got := e.f.itemsOf(e.f.calls[0].id); e.gw.count() != 0 || e.f.calls[0].state != CallWaiting ||
		!slices.Equal(got, []string{"+Disk1", "-Disk2"}) {
		t.Fatalf("without a token: %d sent, %+v, %v", e.gw.count(), e.f.calls[0], got)
	}
	e.f.setStatus(2, "firing")
	e.page(t, 1, 10, 2)
	if got := e.f.itemsOf(e.f.calls[0].id); len(e.f.calls) != 1 || !slices.Equal(got, []string{"+Disk1", "+Disk2"}) {
		t.Fatalf("the Page again: %+v, %v", e.f.calls, got)
	}
	e.lim.deny = false
	e.advance(time.Second + SenderTokenMargin)
	e.round(t)
	if e.gw.count() != 1 || !strings.Contains(e.gw.last().n.Text, "2 Alert Groups") ||
		!strings.Contains(e.gw.last().n.Text, "#2 Disk2") {
		t.Errorf("the call %+v", e.gw.sent)
	}
}

// TestSenderRetryAfterBudget: a gateway that keeps asking to wait counts no attempt, but the time of its waits counts
// toward the time budget of delivery.transient_budget, from its first RetryAfter: once it is used, the call ends Not
// delivered with call_budget_used and the call waiting behind it goes after the window. A wait for a limiter token
// starts no budget.
func TestSenderRetryAfterBudget(t *testing.T) {
	e := newSender(t)
	e.lim.deny, e.lim.due = true, c0
	e.page(t, 1, 10, 1)
	e.round(t)
	if e.f.calls[0].firstFailed.Valid {
		t.Fatalf("a wait for a token started the budget: %+v", e.f.calls[0])
	}
	e.lim.deny = false
	e.advance(SenderTokenMargin)
	wait := delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: 10 * time.Minute}
	e.gw.script(wait, wait, wait, wait)
	start := e.business.Now()
	for range 4 {
		e.round(t)
		e.advance(10*time.Minute + SenderTokenMargin)
	}
	call := e.f.calls[0]
	if !call.firstFailed.Time.Equal(start) || call.attempts != 0 {
		t.Fatalf("the waits %+v", call)
	}
	if call.state != CallNotDelivered || call.reason.String != groups.PageCallBudgetUsed ||
		call.errorClass.String != "retry_after" || e.gw.count() != 4 || len(e.pages.pages) != 1 {
		t.Errorf("after the budget: %d calls, %+v, pages %+v", e.gw.count(), call, e.pages.pages)
	}
	e.page(t, 1, 10, 2)
	if w := e.f.calls[1]; !w.notBefore.Valid {
		t.Errorf("the call behind it waits forever: %+v", w)
	}
}

// TestSenderGatewayDeleted is C-30.FR-9 for calls: a call through a gateway deleted, or that is no Notification gateway
// any more, before it was sent — at its first attempt or a retry — is not sent and ends Not delivered with
// gateway_deleted.
func TestSenderGatewayDeleted(t *testing.T) {
	for _, retried := range []bool{false, true} {
		e := newSender(t)
		e.page(t, 1, 10, 1)
		if retried {
			e.gw.script(delivery.Outcome{Kind: delivery.OutcomeTransient})
			e.round(t)
			e.advance(delivery.TransientFirstStep)
		}
		e.f.gateways[10] = fakeGateway{publicID: "CN00000000GW10", name: "Gateway"}
		sent := e.gw.count()
		e.round(t)
		call := e.f.calls[0]
		if e.gw.count() != sent || call.state != CallNotDelivered || call.reason.String != groups.PageGatewayDeleted ||
			len(e.pages.pages) != 1 || e.pages.pages[0].page.Reason != groups.PageGatewayDeleted {
			t.Errorf("retried %v: %d sent, %+v", retried, e.gw.count(), call)
		}
	}
}

// TestCallTextFits: however many Alert Groups a call is about and however long their titles, its text stays within
// the limit of the Bridge protocol and ends with how to acknowledge: it lists as many as fit, then "and N more", in
// English and in Russian, and cuts a title too long to fit alone.
func TestCallTextFits(t *testing.T) {
	long := strings.Repeat("Disk full on a host with a very long name ", 4)
	many := make([]dbgen.ListCallGroupsRow, 30)
	for i := range many {
		many[i] = dbgen.ListCallGroupsRow{Number: int64(1000 + i), Title: long, SeverityLevel: "critical"}
	}
	for lang, want := range map[string][2]string{"en": {"Muster: 30 Alert Groups need you.", "Press 1 to acknowledge."},
		"ru": {"Muster: вас ждут 30 групп алертов.", "Нажмите 1, чтобы подтвердить."}} {
		got := callText(lang, many)
		listed := strings.Count(got, long)
		if utf8.RuneCountInString(got) > MaxCallText || !strings.HasPrefix(got, want[0]) ||
			!strings.HasSuffix(got, want[1]) || listed < 1 || listed >= 30 {
			t.Errorf("%s: %d runes, %d listed: %q", lang, utf8.RuneCountInString(got), listed, got)
		}
		if more := map[string]string{"en": "And %d more.", "ru": "И ещё %d."}[lang]; !strings.Contains(got,
			fmt.Sprintf(more, 30-listed)) {
			t.Errorf("%s: no count of the rest in %q", lang, got)
		}
	}
	huge := []dbgen.ListCallGroupsRow{{Number: 1, Title: strings.Repeat("я", 2000), SeverityLevel: "warning"},
		{Number: 2, Title: "Disk2", SeverityLevel: "warning"}}
	got := callText("en", huge)
	if utf8.RuneCountInString(got) > MaxCallText || !strings.Contains(got, "#1 яяя") || !strings.Contains(got, "…") ||
		!strings.Contains(got, "And 1 more.") || !strings.HasSuffix(got, "Press 1 to acknowledge.") {
		t.Errorf("a title too long: %d runes, %q", utf8.RuneCountInString(got), got[len(got)-80:])
	}
	if got := callText("en", nil); got != "Muster: 0 Alert Groups need you. Press 1 to acknowledge." {
		t.Errorf("none: %q", got)
	}
}

// prunes is the deletion of ended calls of the tests: it deletes n calls per batch until left runs out.
type prunes struct {
	left  int64
	calls []dbgen.PruneEndedCallsParams
	err   error
}

func (p *prunes) PruneEndedCalls(_ context.Context, a dbgen.PruneEndedCallsParams) (int64, error) {
	p.calls = append(p.calls, a)
	n := min(p.left, int64(a.BatchSize))
	p.left -= n
	return n, p.err
}

// TestCallPruner is the retention of calls (C-30.FR-4, C-09.FR-16): it deletes, at the business time of its run, in
// batches of CallRetentionBatch until one comes back short, the ended calls whose Alert Groups were deleted.
func TestCallPruner(t *testing.T) {
	q := &prunes{left: CallRetentionBatch + 3}
	n, err := CallPruner{q: q}.Calls(t.Context(), 1, c0)
	if err != nil || n != CallRetentionBatch+3 || len(q.calls) != 2 || q.calls[0].OrgID != 1 ||
		!q.calls[0].Now.Equal(c0) || q.calls[0].BatchSize != CallRetentionBatch {
		t.Errorf("Calls = %d, %v, %+v", n, err, q.calls)
	}
	q = &prunes{left: 1, err: errors.New("boom")}
	if _, err := (CallPruner{q: q}).Calls(t.Context(), 1, c0); err == nil {
		t.Error("a failed delete")
	}
	if NewCallPruner(nil).q == nil {
		t.Error("NewCallPruner")
	}
}

// pageOf queues the Page page of the Alert Group group to the User 1 through the gateway 10 with the stop check of
// the run run, and of the rule run ruleRun when it is not 0.
func (e *senderEnv) pageOf(t *testing.T, group, run, ruleRun, page int64) {
	t.Helper()
	p := PageCall{UserID: 1, GatewayID: 10, AlertGroupID: group, Stop: StopChainRun, Run: run, Page: page}
	if ruleRun != 0 {
		p.Stop, p.RuleRun = StopRuleRun, ruleRun
	}
	if _, _, err := e.q.Queue(t.Context(), nil, p); err != nil {
		t.Fatal(err)
	}
}

// TestSenderStopChecks is C-30.FR-4 with the stop checks of chains and rules: right before its first attempt a call
// drops the Alert Groups whose run of the chain, or rule run, that Paged stopped — though each is still firing — and
// is about the others; a call being retried ends its retries once every one of its Alert Groups stopped by its own
// check; and the end of each call settles its Pages: accepted with the Alert Groups it kept, dropped without any.
func TestSenderStopChecks(t *testing.T) {
	e := newSender(t)
	e.pageOf(t, 1, 501, 0, 77)
	e.pageOf(t, 2, 502, 71, 78)
	e.pageOf(t, 3, 503, 0, 79)
	e.f.stopped = map[int64]bool{501: true, 71: true}
	e.round(t)
	call := e.f.calls[0]
	if e.gw.count() != 1 || call.state != CallAccepted ||
		!slices.Equal(e.f.itemsOf(call.id), []string{"+Disk3", "-Disk1", "-Disk2"}) {
		t.Fatalf("%d sent, %+v about %v", e.gw.count(), call, e.f.itemsOf(call.id))
	}
	if len(e.pages.outcomes) != 1 || !e.pages.outcomes[0].Accepted || e.pages.outcomes[0].Call != call.id ||
		!slices.Equal(e.pages.outcomes[0].Groups, []int64{3}) || e.pages.outcomes[0].User.Login != "petr" ||
		e.pages.outcomes[0].Gateway.PublicID != "CN00000000GW10" {
		t.Errorf("settled %+v", e.pages.outcomes)
	}
	if i := slices.IndexFunc(e.f.items, func(i fakeItem) bool { return i.group == 3 }); e.f.items[i].page.Int64 != 79 ||
		e.f.items[i].run.Int64 != 503 || e.f.items[i].ruleRun.Valid {
		t.Errorf("the item %+v", e.f.items[i])
	}

	// A call being retried, whose rule run stops: its retries end, and its Pages are settled as dropped.
	e = newSender(t)
	e.gw.script(delivery.Outcome{Kind: delivery.OutcomeTransient})
	e.pageOf(t, 1, 501, 71, 77)
	e.round(t)
	e.f.stopped = map[int64]bool{71: true}
	e.advance(delivery.TransientFirstStep)
	e.round(t)
	if call := e.f.calls[0]; e.gw.count() != 1 || call.state != CallDropped || call.attempts != 1 {
		t.Fatalf("after the rule run stopped: %d sent, %+v", e.gw.count(), call)
	}
	if len(e.pages.outcomes) != 1 || e.pages.outcomes[0].Accepted || e.pages.outcomes[0].Reason != "" ||
		len(e.pages.outcomes[0].Groups) != 0 || e.pages.ran != 0 {
		t.Errorf("settled %+v, ran %d", e.pages.outcomes, e.pages.ran)
	}
}

// TestSenderFirstAttempt: the end of a call reports when its first attempt was made — the time of the preparation
// that made it, also when the call ends later, and the stored time on a retry — so that a stop between the first
// attempt and the end leaves its Pages made.
func TestSenderFirstAttempt(t *testing.T) {
	e := newSender(t)
	e.pageOf(t, 1, 501, 0, 77)
	e.gw.during = func() { e.advance(30 * time.Second) }
	e.round(t)
	if len(e.pages.outcomes) != 1 || !e.pages.outcomes[0].Accepted || !e.pages.outcomes[0].FirstAttempt.Equal(c0) {
		t.Fatalf("accepted at its first attempt %+v", e.pages.outcomes)
	}

	e = newSender(t)
	e.pageOf(t, 1, 501, 0, 77)
	e.gw.script(delivery.Outcome{Kind: delivery.OutcomeTransient})
	e.round(t)
	e.advance(delivery.TransientFirstStep)
	e.round(t)
	if len(e.pages.outcomes) != 1 || !e.pages.outcomes[0].FirstAttempt.Equal(c0) {
		t.Errorf("accepted at a retry %+v", e.pages.outcomes)
	}
}

// TestSenderDropRace: a call found with every Alert Group stopped, one of which fires again before its end, is not
// ended: it is due again at once, and the next round sends it.
func TestSenderDropRace(t *testing.T) {
	e := newSender(t)
	e.pageOf(t, 1, 501, 0, 77)
	e.f.stopped = map[int64]bool{501: true}
	e.pages.hook = func() {
		e.f.mu.Lock()
		e.f.stopped = nil
		e.f.mu.Unlock()
	}
	e.round(t)
	if call := e.f.calls[0]; e.gw.count() != 0 || call.state != CallWaiting || call.owner != "" ||
		!call.nextAttempt.Time.Equal(c0) {
		t.Fatalf("after the race: %d sent, %+v", e.gw.count(), call)
	}
	e.round(t)
	if call := e.f.calls[0]; e.gw.count() != 1 || call.state != CallAccepted {
		t.Fatalf("%d sent, %+v, the log:\n%s", e.gw.count(), call, e.log)
	}
	if strings.Contains(e.log.String(), `"event":"gateway_call_dropped"`) {
		t.Errorf("dropped:\n%s", e.log)
	}

	// Its lease lost meanwhile, a drop changes nothing.
	e = newSender(t)
	e.pageOf(t, 1, 501, 0, 77)
	e.f.stopped = map[int64]bool{501: true}
	e.pages.hook = func() {
		e.f.mu.Lock()
		e.f.calls[0].owner = "r2"
		e.f.mu.Unlock()
	}
	e.round(t)
	if call := e.f.calls[0]; call.state != CallWaiting || strings.Contains(e.log.String(), "gateway_call_dropped") {
		t.Errorf("a lost lease: %+v", call)
	}

	// A failing reschedule after the race is logged.
	e = newSender(t)
	e.pageOf(t, 1, 501, 0, 77)
	e.f.stopped = map[int64]bool{501: true}
	e.pages.hook = func() {
		e.f.mu.Lock()
		e.f.stopped = nil
		e.f.fail["RescheduleCall"] = errors.New("boom")
		e.f.mu.Unlock()
	}
	e.round(t)
	if !strings.Contains(e.log.String(), `"event":"gateway_call_failed"`) {
		t.Errorf("the log:\n%s", e.log)
	}
}

// TestSenderSettleFailures: a failing settle of the Pages fails the end of an accepted or a dropped call, which a
// later round makes again; a failing read of the call fails a drop.
func TestSenderSettleFailures(t *testing.T) {
	boom := errors.New("boom")
	for _, c := range []string{"accepted", "dropped", "GetLeasedCall", "ListCallGroups", "EndCall"} {
		t.Run(c, func(t *testing.T) {
			e := newSender(t)
			e.pageOf(t, 1, 501, 0, 77)
			switch c {
			case "accepted":
				e.pages.err = boom
			case "dropped":
				e.f.stopped = map[int64]bool{501: true}
				e.pages.err = boom
			default:
				e.f.stopped = map[int64]bool{501: true}
				e.pages.hook = func() {
					e.f.mu.Lock()
					e.f.fail[c] = boom
					e.f.mu.Unlock()
				}
			}
			e.round(t)
			if !strings.Contains(e.log.String(), `"event":"gateway_call_failed"`) || e.f.calls[0].ended.Valid {
				t.Errorf("%+v, the log:\n%s", e.f.calls[0], e.log)
			}
		})
	}
}
