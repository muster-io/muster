// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

// The Destination test of Mattermost Destinations (C-16.FR-1 to FR-4): the step message posts the Root message of the
// source once, marked as a test, with buttons whose action ids name the Destination, through the interactive path; the
// step press then presses its first button through the bot (F-054), a second request on the interactive path, and
// waits for the callback, on any replica, to report that press with the test's nonce. Nothing is stored.

// TestPressChannel is the LISTEN/NOTIFY channel on which the callback of any replica reports the bot's own press of a
// test message, with the test's nonce and, for a run, the business time of the press.
const TestPressChannel = "muster_test_press"

// The texts of the step press: what the bot's press of the test message got when it did not reach the callback, the
// error id Mattermost answers it with then (F-022), and the error of the step, which names the most common cause.
const (
	errorActionIntegration = "api.post.do_action.action_integration.app_error"
	pressNotReached        = "The button press did not reach Muster. Add the host of %s to " +
		"ServiceSettings.AllowedUntrustedInternalConnections on the Mattermost server."
	// botUnknown fails the step press of a Connection whose bot no check has learned yet: its own press would look
	// like a person's to the callback.
	botUnknown = "Muster does not know the bot of this Connection yet. Run the Connection check, then test again."
)

// The names of the steps of a test and of the items of a preview.
const (
	StepMessage = "message"
	StepPress   = "press"
)

// redacted replaces a secret in what a test or a preview shows.
const redacted = "[redacted]"

// TestPresses tell the waiting Destination test that the bot pressed its test message, declared by their consumer, the
// callback; *PressWaits implements them.
type TestPresses interface {
	Pressed(ctx context.Context, nonce string) error
}

// PressWaits connect the bot's press of a test message, which reaches the callback of any replica, with the test that
// waits for it. Every replica's listener hands the notification to Arrived on that replica.
type PressWaits struct {
	Business clock.Clock
	// Notify sends payload on a LISTEN/NOTIFY channel: pg_notify through the main pool.
	Notify func(ctx context.Context, channel, payload string) error

	mu    sync.Mutex
	waits map[string]chan time.Time
}

var _ TestPresses = (*PressWaits)(nil)

// Pressed reports the bot's press to every replica. Only a run has a dot in its nonce. Record its time here, before
// the notification travels to the waiting replica and Mattermost answers the bot.
func (w *PressWaits) Pressed(ctx context.Context, nonce string) error {
	if strings.Contains(nonce, ".") && w.Business != nil {
		nonce += " " + w.Business.Now().UTC().Format(time.RFC3339Nano)
	}
	return w.Notify(ctx, TestPressChannel, nonce)
}

// Arrived ends the wait for this nonce, if this replica runs its test. A one-message test or an older replica
// sends just the nonce.
func (w *PressWaits) Arrived(payload string) {
	nonce, stamp, dated := strings.Cut(payload, " ")
	var at time.Time
	if dated {
		var err error
		if at, err = time.Parse(time.RFC3339Nano, stamp); err != nil {
			return
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if ch, ok := w.waits[nonce]; ok {
		ch <- at
		delete(w.waits, nonce)
	}
}

// wait registers nonce and returns the channel of its arrival and the function that forgets it. The callback can
// arrive before Mattermost answers the bot, so the listener must be able to send before the test starts waiting.
func (w *PressWaits) wait(nonce string) (<-chan time.Time, func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.waits == nil {
		w.waits = map[string]chan time.Time{}
	}
	ch := make(chan time.Time, 1)
	w.waits[nonce] = ch
	return ch, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.waits, nonce)
	}
}

// TestRenderer renders the Root message of a test or a preview, declared by its consumer; *messages.Renderer
// implements it.
type TestRenderer interface {
	TestRoot(src *messages.Source, markup messages.Markup, destination string) messages.Rendered
}

// Tester is the Destination test and the preview of Mattermost Destinations, on the interactive path Path, each step
// within Budget (delivery.interactive_budget; zero is delivery.InteractiveBudget), timed on the real clock Real.
type Tester struct {
	Adapter  *Adapter
	Path     Path
	Renderer TestRenderer
	Waits    *PressWaits
	Budget   time.Duration
	Real     clock.Clock
}

// testPublisher posts one prepared test message for the interactive path, as an adapter whose Publish only it calls,
// and keeps the answer, which the step shows.
type testPublisher struct {
	client *Client
	post   post
	answer post
	result Result
}

var _ delivery.Adapter = (*testPublisher)(nil)

// Publish posts the prepared test message in the client class of c.
func (p *testPublisher) Publish(ctx context.Context, c delivery.Call, _ delivery.Message) delivery.Outcome {
	p.answer, p.result = p.client.createPost(ctx, c.Class, p.post)
	return created(p.result, p.answer, "")
}

// Update is never called: a test message is never edited.
func (p *testPublisher) Update(context.Context, delivery.Call, string, delivery.Message) delivery.Outcome {
	return delivery.Outcome{Kind: delivery.OutcomeFatal, Error: "a test message is never edited"}
}

// Reply is never called: a test message has no Thread.
func (p *testPublisher) Reply(context.Context, delivery.Call, delivery.Root, delivery.Message) delivery.Outcome {
	return delivery.Outcome{Kind: delivery.OutcomeFatal, Error: "a test message has no thread"}
}

// LengthLimit is the server's post length limit.
func (p *testPublisher) LengthLimit() int { return LengthLimit }

// Test runs the test of the Mattermost Destination of in (C-16.FR-1, FR-3): the step message and, once it was posted
// with a button, the step press, which fails without pressing while the bot of the Connection is not known. A
// Destination whose Connection cannot be read fails the step message.
func (t *Tester) Test(ctx context.Context, in delivery.TestInput) ([]delivery.TestStep, error) {
	d := in.Destination
	tg, fail := t.Adapter.target(ctx, delivery.Call{Destination: d})
	if fail != nil {
		st, err := delivery.Step(StepMessage, *fail, nil, 0)
		return []delivery.TestStep{st}, err
	}
	d.Connection = &tg.ConnectionID
	nonce := newNonce()
	var p post
	l := t.Adapter.look(delivery.Call{}, tg)
	if draft := in.Profile; draft != nil {
		if draft.ConnectionID != tg.ConnectionID || draft.Chat != tg.ChannelID {
			return nil, messageprofiles.ErrVersionMismatch
		}
		guarded := *t
		guarded.Path = draft.Guard(t.Path)
		t = &guarded
		p = testProfilePost(draft.Message, l, nonce)
	} else {
		p = testPost(t.Renderer.TestRoot(in.Source, messages.MarkupMarkdown, d.PublicID).Message, l, nonce)
	}

	p.ChannelID = tg.ChannelID
	pub := &testPublisher{client: tg.Client, post: p}
	start := t.real().Now()
	out, err := t.do(ctx, d, delivery.PublishOp(pub, delivery.Message{}))
	st, err := delivery.Step(StepMessage, out, err, t.real().Now().Sub(start))
	if err != nil {
		return nil, err
	}
	st.Request = postRequest(tg, http.MethodPost, "/api/v4/posts", p)
	st.ResponseStatus, st.ResponseBody = pub.result.Status, delivery.ResponseText(pub.result.Body, tg.mask)
	steps := []delivery.TestStep{st}
	actions := firstActions(p)
	if !st.OK() || len(actions) == 0 || pub.answer.ID == "" {
		return steps, nil
	}
	if tg.BotUserID == "" {
		return append(steps, delivery.TestStep{Name: StepPress, ErrorClass: string(delivery.OutcomeUnknown),
			Error: botUnknown, ErrorCode: delivery.CodeBotUnknown}), nil
	}
	press, _, err := t.press(ctx, d, tg, pub.answer.ID, actions[0].ID, nonce)
	if err != nil {
		if in.Profile != nil {
			return append(steps, delivery.TestStep{Name: StepPress, ErrorClass: string(delivery.OutcomeUnknown), Error: "The test press could not be verified."}), nil
		}
		return nil, err
	}
	return append(steps, press), nil
}

// press presses the button actionID of the test message postID through the bot and waits, within the budget, for the
// callback to report it with nonce. A non-nil time means a callback arrived, even if the action response was
// lost. The time is zero for a notification from an older replica.
func (t *Tester) press(ctx context.Context, d delivery.Destination, tg Target, postID, actionID, nonce string) (
	delivery.TestStep, *time.Time, error) {
	arrived, forget := t.Waits.wait(nonce)
	defer forget() // also remove the waiter if the interactive path panics
	ctx, cancel := context.WithTimeout(ctx, t.budget())
	defer cancel()
	path := "/api/v4/posts/" + postID + "/actions/" + actionID
	var r Result
	attempted := false
	start := t.real().Now()
	out, err := t.Path.Do(ctx, delivery.Subject{Destination: &d}, delivery.TestOp(
		func(ctx context.Context, c delivery.Call) delivery.Outcome {
			attempted = true
			r = tg.Client.doAction(ctx, c.Class, postID, actionID)
			return r.Outcome
		}))
	// Even "Action integration error" can mean that Mattermost lost the response to a callback another
	// replica has received. For every attempted run action, allow its notification the remaining budget.
	run := attempted && strings.Contains(nonce, ".")
	at := awaitPress(ctx, arrived, forget, out.Kind, run)
	duration := t.real().Now().Sub(start)
	st, err := delivery.Step(StepPress, out, err, duration)
	if err != nil {
		// The one-message test returns the path error. A run keeps the masked request and reports a safe failure.
		st = delivery.TestStep{Name: StepPress, Duration: duration}
	}
	st.Request = postRequest(tg, http.MethodPost, path, struct{}{})
	st.ResponseStatus, st.ResponseBody = r.Status, delivery.ResponseText(r.Body, tg.mask)
	if at != nil {
		return st, at, err
	}
	if (err == nil && out.Kind == delivery.OutcomeOK) ||
		(r.Status == http.StatusBadRequest && r.ErrorID == errorActionIntegration) {
		st.ErrorClass, st.ErrorCode = string(delivery.OutcomeUnknown), delivery.CodePressNotReached
		st.Error = fmt.Sprintf(pressNotReached, strings.TrimSuffix(t.Adapter.IngestURL, "/"))
	}
	return st, nil, err
}

// awaitPress waits for a run's callback within the original budget even when the request is cancelled
// after sending. An older replica sends only the nonce, represented by a non-nil, zero time.
func awaitPress(ctx context.Context, arrived <-chan time.Time, forget func(), kind delivery.OutcomeKind,
	run bool) *time.Time {
	if run {
		deadline, _ := ctx.Deadline() // press always sets the budget before sending
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(context.WithoutCancel(ctx), deadline)
		defer cancel()
	}
	if run || kind == delivery.OutcomeOK {
		select {
		case at := <-arrived:
			return &at
		case <-ctx.Done():
		}
	}
	// If the deadline and the notification coincided, take a receipt already in the buffer.
	forget()
	select {
	case at := <-arrived:
		return &at
	default:
		return nil
	}
}

// do makes op on the interactive path, limited by d, within the budget.
func (t *Tester) do(ctx context.Context, d delivery.Destination, op delivery.Op) (delivery.Outcome, error) {
	ctx, cancel := context.WithTimeout(ctx, t.budget())
	defer cancel()
	return t.Path.Do(ctx, delivery.Subject{Destination: &d}, op)
}

func (t *Tester) budget() time.Duration {
	if t.Budget > 0 {
		return t.Budget
	}
	return delivery.InteractiveBudget
}

func (t *Tester) real() clock.Clock {
	if t.Real == nil {
		return clock.Real{}
	}
	return t.Real
}

// Preview renders, without sending anything, the Root message of the source of in as the Mattermost Destination would
// receive it (C-16.FR-4): the item message in Markdown, its text the post's message, which is empty, and its request
// the post, whose attachment holds everything the channel shows, as it would be created, with the buttons a test
// message would carry, whose presses change nothing.
func (t *Tester) Preview(ctx context.Context, in delivery.TestInput) ([]delivery.PreviewItem, error) {
	tg, fail := t.Adapter.target(ctx, delivery.Call{Destination: in.Destination})
	if fail != nil {
		return nil, errors.New(string(fail.Error))
	}
	m := t.Renderer.TestRoot(in.Source, messages.MarkupMarkdown, in.Destination.PublicID).Message
	p := rootPost(m, t.Adapter.look(delivery.Call{}, tg), nil)
	p.ChannelID = tg.ChannelID
	text := p.Message
	return []delivery.PreviewItem{{Name: StepMessage, Format: string(messages.MarkupMarkdown), Text: &text,
		Request: postRequest(tg, http.MethodPost, "/api/v4/posts", p)}}, nil
}

// testPost lays out the test message m: the Root message of its source, Quiet, with its message empty, the mark of a
// test before its attachment's title and its fallback, and the nonce of the test in the context of its buttons.
func testPost(m messages.Message, l look, nonce string) post {
	return markTest(rootPost(m, l, nil), m.Language, l.limit, nonce)
}

// Only an explicit draft uses the native block layout. It was fitted with
// this marker and must display names even on a linked Connection.
func testProfilePost(m messages.Message, l look, nonce string) post {
	l.space = ""
	p := profilePost(m, l, nil)
	if m.Kind == messages.KindReply {
		// A reply can be plain text or have an untitled attachment.
		p.Message = joinLines(messages.TestMark(m.Language), p.Message)
		return p
	}
	return markTest(p, m.Language, l.limit, nonce)
}

func markTest(p post, language string, limit int, nonce string) post {
	mark := messages.TestMark(language)
	for i := range p.Props.Attachments {
		a := &p.Props.Attachments[i]
		if i == 0 && a.Title != "" {
			a.Title = mark + " · " + a.Title
			a.Fallback = cutEnd(mark+" · "+a.Fallback, limit)
		}
		for j := range a.Actions {
			a.Actions[j].Integration.Context.Test = nonce
		}
	}
	return p
}

// firstActions are the buttons of the first attachment of p that has any.
func firstActions(p post) []action {
	if p.Props == nil {
		return nil
	}
	for _, a := range p.Props.Attachments {
		if len(a.Actions) > 0 {
			return a.Actions
		}
	}
	return nil
}

// postRequest is a request of the bot to path of the Target's server as a test shows it, masked.
func postRequest(tg Target, method, path string, body any) *delivery.TestRequest {
	r := &delivery.TestRequest{Method: method,
		URL:     strings.TrimSuffix(tg.Client.settings.ServerURL, "/") + path,
		Headers: [][2]string{{"Authorization", "Bearer " + redacted}, {"Content-Type", "application/json"}}}
	if b, err := json.Marshal(body); err == nil {
		s := tg.mask(string(b))
		r.Body = &s
	}
	return r
}

// contextMembers are the members of a button's context that only the Mattermost server may know: the key id and the
// callback secret, in a post and in an answer that echoes one, also as JSON inside a JSON string.
var contextMembers = outbound.NewMemberMasker("key_id", "secret")

// mask replaces, in s, the bot token of the Target and the key ids and callback secrets of buttons.
func (t Target) mask(s string) string {
	if tok := string(t.Client.settings.Token); tok != "" {
		s = strings.ReplaceAll(s, tok, redacted)
	}
	return contextMembers.Mask(s)
}

// newNonce is the nonce of one test: 16 random bytes in base64url.
func newNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // crypto/rand.Read never fails
	return base64.RawURLEncoding.EncodeToString(b)
}
