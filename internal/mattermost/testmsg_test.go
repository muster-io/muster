// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
)

func (f *fakeBindings) TestDestination(_ context.Context, conn int64, publicID, channel string) (delivery.Destination,
	bool, error) {
	if f.testErr != nil {
		return delivery.Destination{}, false, f.testErr
	}
	d, ok := f.tests[postKey{publicID, channel}]
	return d, ok && conn == connID, nil
}

// presses records the bot's presses the callback reported.
type presses struct {
	nonces []string
	err    error
}

func (p *presses) Pressed(_ context.Context, nonce string) error {
	p.nonces = append(p.nonces, nonce)
	return p.err
}

// testBody is a MattermostActionRequest of a press of a test message, with the nonce of its test and the callback
// secret of its button.
func (e *callbackEnv) testBody(user, channel, action, keyID, nonce string) string {
	secret, _ := mattermost.CallbackSecret(e.keys, keyID, connectionPublicID, action)
	b, _ := json.Marshal(map[string]any{"user_id": user, "user_name": "someone", "channel_id": channel,
		"team_id": fakemattermost.TeamID, "post_id": "post-test", "trigger_id": "tr", "type": "button",
		"context": map[string]string{"action": action, "key_id": keyID, "test": nonce, "secret": secret}})
	return string(b)
}

// TestPressTestMessage is C-16.FR-3 and AC-4 at the callback: a person's press of a test message changes nothing and
// is answered privately "This is a test message; nothing was changed" — an ephemeral post, or the answer's
// ephemeral_text for a Member bot — in a channel of the Destination it names; elsewhere it is not verified and gets the
// empty answer. The bot's own press reports its nonce and gets the empty answer, with no ephemeral post.
func TestPressTestMessage(t *testing.T) {
	bots(t, func(t *testing.T, e *callbackEnv) {
		rec := &presses{}
		e.cfg.TestPresses = rec
		e.conns.conn.BotUserID = fakemattermost.BotUserID
		e.bindings.tests = map[postKey]delivery.Destination{{destA.PublicID, fakemattermost.ChannelAlerts}: destA}
		id, kid := e.action(t, buttons.SubjectTest, destA.PublicID, buttons.CommandAcknowledge, 0)
		text := e.press(t, http.MethodPost, connectionPublicID, e.testBody(fakemattermost.BobUserID,
			fakemattermost.ChannelAlerts, id, kid, "n1"))
		want := "This is a test message; nothing was changed"
		if e.admin {
			if eph := e.fake.Ephemeral(); text != "" || len(eph) != 1 || eph[0].Message != want {
				t.Errorf("admin bot: answer %q, ephemeral %+v", text, eph)
			}
		} else if text != want {
			t.Errorf("member bot: answer %q", text)
		}
		if l := e.last(t); l["outcome"] != "test" || l["command"] != "acknowledge" || len(e.commands.calls) != 0 ||
			len(rec.nonces) != 0 {
			t.Errorf("person %v %+v %v", l, e.commands.calls, rec.nonces)
		}
		// Another channel than the Destination's is not verified and answered with nothing.
		posted := len(e.ephemeralCalls())
		if text := e.press(t, http.MethodPost, connectionPublicID, e.testBody(fakemattermost.BobUserID,
			fakemattermost.ChannelAlertsProd, id, kid, "n1")); text != "" || len(e.ephemeralCalls()) != posted ||
			e.last(t)["outcome"] != "not_verified" {
			t.Errorf("other channel %q %v", text, e.last(t))
		}
		// The bot's own press during a test.
		if text := e.press(t, http.MethodPost, connectionPublicID, e.testBody(fakemattermost.BotUserID,
			fakemattermost.ChannelAlerts, id, kid, "n2")); text != "" || len(e.ephemeralCalls()) != posted ||
			e.last(t)["outcome"] != "test_press" || len(rec.nonces) != 1 || rec.nonces[0] != "n2" {
			t.Errorf("bot press %q %v %v", text, e.last(t), rec.nonces)
		}
		rec.err = errors.New("notify failed")
		e.press(t, http.MethodPost, connectionPublicID, e.testBody(fakemattermost.BotUserID,
			fakemattermost.ChannelAlerts, id, kid, "n3"))
		if l := e.last(t); l["outcome"] != "test_press" || l["error"] != "notify failed" {
			t.Errorf("failed report %v", l)
		}
		// A failed read of the Destination.
		e.bindings.testErr = errors.New("db down")
		e.press(t, http.MethodPost, connectionPublicID, e.testBody(fakemattermost.BobUserID,
			fakemattermost.ChannelAlerts, id, kid, ""))
		if l := e.last(t); l["outcome"] != "failed" || len(e.commands.calls) != 0 {
			t.Errorf("failed read %v", l)
		}
	})
}

// TestPressTestMessageWithoutSecret is C-13.FR-4 on a test message: the bot's own press and a person's press without
// the callback secret of the button, or with a wrong one, are not verified, answered with nothing, and report no nonce
// to a waiting test.
func TestPressTestMessageWithoutSecret(t *testing.T) {
	e := newCallbackAs(t, true)
	rec := &presses{}
	e.cfg.TestPresses = rec
	e.conns.conn.BotUserID = fakemattermost.BotUserID
	e.bindings.tests = map[postKey]delivery.Destination{{destA.PublicID, fakemattermost.ChannelAlerts}: destA}
	id, kid := e.action(t, buttons.SubjectTest, destA.PublicID, buttons.CommandAcknowledge, 0)
	for _, user := range []string{fakemattermost.BotUserID, fakemattermost.BobUserID} {
		for _, secret := range []string{"", strings.Repeat("A", 43)} {
			b, _ := json.Marshal(map[string]any{"user_id": user, "channel_id": fakemattermost.ChannelAlerts,
				"post_id": "post-test", "context": map[string]string{"action": id, "key_id": kid, "test": "n1",
					"secret": secret}})
			if text := e.press(t, http.MethodPost, connectionPublicID, string(b)); text != "" ||
				e.last(t)["outcome"] != "not_verified" {
				t.Errorf("%s with secret %q: answer %q, line %v", user, secret, text, e.last(t))
			}
		}
	}
	if len(rec.nonces) != 0 || len(e.fake.Ephemeral()) != 0 || len(e.commands.calls) != 0 {
		t.Errorf("nonces %v, ephemeral %+v, commands %+v", rec.nonces, e.fake.Ephemeral(), e.commands.calls)
	}
}

// testerEnv is a Tester over the fake server, whose presses reach the callback served on loopback; the press waits
// are connected directly, as the notification of the runtime does.
type testerEnv struct {
	*callbackEnv
	tester  *mattermost.Tester
	targets *targets
	waits   *mattermost.PressWaits
	src     *messages.Source
}

func newTester(t *testing.T) *testerEnv {
	t.Helper()
	e := newCallback(t)
	e.conns.conn.BotUserID = fakemattermost.BotUserID
	waits := &mattermost.PressWaits{Business: e.business}
	waits.Notify = func(_ context.Context, channel, payload string) error {
		if channel != mattermost.TestPressChannel {
			return errors.New("wrong channel")
		}
		waits.Arrived(payload)
		return nil
	}
	e.cfg.TestPresses = waits
	mux := http.NewServeMux()
	mux.Handle(mattermost.CallbackPattern, mattermost.NewCallback(e.cfg))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	e.fake.SetAllowedUntrustedInternalConnections("127.0.0.1")
	c := e.conns.conn.Client
	ts := &targets{byID: map[int64]mattermost.Target{
		destA.ID: {Client: c, ConnectionID: connID, ConnectionPublicID: connectionPublicID, TeamID: fakemattermost.TeamID,
			TeamName: fakemattermost.TeamName, ChannelID: fakemattermost.ChannelAlerts,
			BotUserID: fakemattermost.BotUserID}}}
	r := messages.New(messages.Config{OrgID: 1, PublicURL: "http://localhost:8080", Business: e.business,
		Real: clock.Real{}, Keys: e.keys, Log: logging.New(&bytes.Buffer{}, logging.LevelInfo)})
	env := &testerEnv{callbackEnv: e, targets: ts, waits: waits,
		tester: &mattermost.Tester{Adapter: &mattermost.Adapter{Targets: ts, PublicURL: "http://localhost:8080",
			IngestURL: srv.URL + "/", Version: "v1.2.3", Keys: e.keys}, Path: e.cfg.Path, Renderer: r, Waits: waits,
			Budget: 2 * time.Second},
		src: &messages.Source{Number: 7, Title: "disk full", Status: messages.ColourFiring, SeverityLevel: "warning",
			TimeZone: "UTC", StartedAt: press0, Route: messages.RouteRef{Name: "db", Language: "en",
				SnoozeDurations: []int64{3600}}, TotalAlerts: 1,
			Alerts: []messages.SourceAlert{{Fingerprint: "f1", Labels: map[string]string{"alertname": "DiskFull",
				"pod": "db-1"}, StartsAt: press0, Firing: true}}}}
	return env
}

func (e *testerEnv) run(t *testing.T) []delivery.TestStep {
	t.Helper()
	steps, err := e.tester.Test(t.Context(), delivery.TestInput{Destination: destA, Source: e.src})
	if err != nil {
		t.Fatal(err)
	}
	return steps
}

// TestMattermostTest is C-16.FR-1, FR-2, FR-3, AC-1 and AC-7 against the fake server: one post marked as a test with
// the buttons of its status, whose action ids name the Destination; the bot's press of its first button reaches the
// callback, which answers it with nothing; the request shows the token masked and the response its status and body.
func TestMattermostTest(t *testing.T) {
	e := newTester(t)
	steps := e.run(t)
	if len(steps) != 2 || steps[0].Name != "message" || !steps[0].OK() || steps[1].Name != "press" ||
		!steps[1].OK() || steps[1].Error != "" || steps[1].ErrorCode != "" {
		t.Fatalf("steps %+v", steps)
	}
	posts := e.fake.Posts()
	if len(posts) != 1 {
		t.Fatalf("posts %+v", posts)
	}
	att := attachmentOf(t, posts[0])
	if att["title"] != "🧪 Test message · #7 disk full — Firing" || posts[0].Message != "" ||
		strings.Contains(att["text"].(string), "🧪") || att["fallback"] != "🧪 Test message · 🔴 #7 disk full" {
		t.Errorf("mark %q, message %q, text %q, fallback %q", att["title"], posts[0].Message, att["text"],
			att["fallback"])
	}
	actions := att["actions"].([]any)
	ctx := actions[0].(map[string]any)["integration"].(map[string]any)["context"].(map[string]any)
	a, err := buttons.Verify(e.keys, ctx["action"].(string), ctx["key_id"].(string))
	if err != nil || a.Subject != buttons.SubjectTest || a.PublicID != destA.PublicID || ctx["test"] == "" {
		t.Errorf("action %+v %v %v", a, err, ctx)
	}
	if strings.Contains(ctx["test"].(string), ".") {
		t.Error("a one-message test carries a run id")
	}
	if len(e.fake.Ephemeral()) != 0 || len(e.commands.calls) != 0 {
		t.Errorf("the bot's press was answered %+v %+v", e.fake.Ephemeral(), e.commands.calls)
	}
	req := steps[0].Request
	if req.Method != http.MethodPost || !strings.HasSuffix(req.URL, "/api/v4/posts") ||
		req.Headers[0] != [2]string{"Authorization", "Bearer [redacted]"} || !strings.Contains(*req.Body, "🧪") {
		t.Errorf("request %+v", req)
	}
	// The test's request and response show the key id and the callback secret of the button masked.
	s, _ := ctx["secret"].(string)
	k, _ := ctx["key_id"].(string)
	if s == "" || k == "" || !strings.Contains(*req.Body, `"key_id":"[redacted]","secret":"[redacted]"`) {
		t.Errorf("secret %q, key id %q, request body %s", s, k, *req.Body)
	}
	for _, body := range []string{*req.Body, *steps[0].ResponseBody, *steps[1].Request.Body} {
		if strings.Contains(body, s) || strings.Contains(body, k) {
			t.Errorf("a step shows the key id or the callback secret: %s", body)
		}
	}
	if !strings.Contains(*steps[0].ResponseBody, `"key_id":"[redacted]"`) {
		t.Errorf("response body %s", *steps[0].ResponseBody)
	}
	if steps[0].ResponseStatus != http.StatusCreated || !strings.Contains(*steps[0].ResponseBody, posts[0].ID) {
		t.Errorf("response %d %v", steps[0].ResponseStatus, steps[0].ResponseBody)
	}
	if p := steps[1].Request; !strings.HasSuffix(p.URL, "/api/v4/posts/"+posts[0].ID+"/actions/ack") ||
		steps[1].ResponseStatus != http.StatusOK {
		t.Errorf("press %+v %d", p, steps[1].ResponseStatus)
	}
	for _, st := range steps {
		b, _ := json.Marshal(st)
		if strings.Contains(string(b), token) {
			t.Errorf("the token shows: %s", b)
		}
	}
}

// TestMattermostPressNotReached is C-16.AC-7: when the server does not allow Muster's address, its answer "Action
// integration error" fails the step press with the class unknown and the code press_not_reached, and names
// AllowedUntrustedInternalConnections.
func TestMattermostPressNotReached(t *testing.T) {
	e := newTester(t)
	e.fake.SetAllowedUntrustedInternalConnections("")
	steps := e.run(t)
	if len(steps) != 2 || !steps[0].OK() || steps[1].ErrorClass != "unknown" || steps[1].ErrorCode != "press_not_reached" ||
		steps[1].Error != "The button press did not reach Muster. Add the host of "+
			strings.TrimSuffix(e.tester.Adapter.IngestURL, "/")+
			" to ServiceSettings.AllowedUntrustedInternalConnections on the Mattermost server." ||
		steps[1].ResponseStatus != http.StatusBadRequest {
		t.Errorf("steps %+v", steps)
	}
	// A press that reaches the server but never the callback of this test fails the same way within the budget.
	e.tester.Waits = &mattermost.PressWaits{Notify: func(context.Context, string, string) error { return nil }}
	e.cfg.TestPresses = e.tester.Waits
	e.fake.SetAllowedUntrustedInternalConnections("127.0.0.1")
	e.tester.Budget = 300 * time.Millisecond
	steps = e.run(t)
	if len(steps) != 2 || steps[1].ErrorClass != "unknown" || steps[1].ErrorCode != "press_not_reached" ||
		!strings.HasPrefix(steps[1].Error, "The button press did not reach Muster.") {
		t.Errorf("no notification %+v", steps)
	}
}

// TestMattermostTestFailures: a failed post has no step press; a limited one sends nothing; a Destination without a
// Connection fails its step message; a source without buttons has no step press; a failure of the path is an error.
func TestMattermostTestFailures(t *testing.T) {
	e := newTester(t)
	control(t, http.MethodDelete, e.fake.URL()+"/_fake/channels/"+fakemattermost.ChannelAlerts+"/members/"+
		fakemattermost.BotUserID, "")
	if steps := e.run(t); len(steps) != 1 || steps[0].ErrorClass != "fatal" || steps[0].ResponseStatus != 403 {
		t.Errorf("not a member %+v", steps)
	}
	control(t, http.MethodPut, e.fake.URL()+"/_fake/channels/"+fakemattermost.ChannelAlerts+"/members/"+
		fakemattermost.BotUserID, "")
	e.tester.Path = &limitedPath{}
	if steps := e.run(t); len(steps) != 1 || steps[0].ErrorClass != "limited" || len(e.fake.Posts()) != 0 {
		t.Errorf("limited %+v", steps)
	}
	e.tester.Path = e.cfg.Path
	// A Connection whose bot no check learned does not press: its press would look like a person's.
	tg := e.targets.byID[destA.ID]
	tg.BotUserID = ""
	e.targets.byID[destA.ID] = tg
	if steps := e.run(t); len(steps) != 2 || !steps[0].OK() || steps[1].ErrorClass != "unknown" ||
		steps[1].ErrorCode != "bot_unknown" || !strings.HasPrefix(steps[1].Error, "Muster does not know the bot") ||
		len(e.fake.Ephemeral()) != 0 {
		t.Errorf("bot unknown %+v", steps)
	}
	tg.BotUserID = fakemattermost.BotUserID
	e.targets.byID[destA.ID] = tg
	e.src.Status, e.src.Alerts[0].Firing = messages.ColourResolved, false
	if steps := e.run(t); len(steps) != 1 || !steps[0].OK() {
		t.Errorf("resolved %+v", steps)
	}
	e.targets.err = errors.New("db down")
	if steps := e.run(t); len(steps) != 1 || steps[0].ErrorClass != "transient" {
		t.Errorf("no target %+v", steps)
	}
	e.targets.err = nil
	e.tester.Path = failingPath{}
	if _, err := e.tester.Test(t.Context(), delivery.TestInput{Destination: destA, Source: e.src}); err == nil {
		t.Error("a failed path is not an error")
	}
	e.src.Status, e.src.Alerts[0].Firing = messages.ColourFiring, true
	e.tester.Path = &pressFails{inner: e.cfg.Path, err: errors.New("db down")}
	if _, err := e.tester.Test(t.Context(), delivery.TestInput{Destination: destA, Source: e.src}); err == nil {
		t.Error("a failed path of the press is not an error")
	}
}

// failingPath is an interactive path whose limiter cannot be read.
type failingPath struct{}

func (failingPath) Do(context.Context, delivery.Subject, delivery.Op) (delivery.Outcome, error) {
	return delivery.Outcome{}, errors.New("db down")
}

// pressFails is a path that fails its second call.
type pressFails struct {
	inner mattermost.Path
	err   error
	n     int
}

func (p *pressFails) Do(ctx context.Context, s delivery.Subject, op delivery.Op) (delivery.Outcome, error) {
	p.n++
	if p.n > 1 {
		return delivery.Outcome{}, p.err
	}
	return p.inner.Do(ctx, s, op)
}

// TestMattermostPreview is C-16.FR-4: the Root message as the Destination would receive it, in Markdown, its text the
// post's empty message and its request the post with the attachment, titled #N and the title, and its buttons,
// unmarked; nothing is sent.
func TestMattermostPreview(t *testing.T) {
	e := newTester(t)
	items, err := e.tester.Preview(t.Context(), delivery.TestInput{Destination: destA, Source: e.src})
	if err != nil || len(items) != 1 || items[0].Name != "message" || items[0].Format != "markdown" ||
		items[0].Text == nil || *items[0].Text != "" || !strings.Contains(*items[0].Request.Body, `"attachments"`) ||
		!strings.Contains(*items[0].Request.Body, `"message":""`) ||
		!strings.Contains(*items[0].Request.Body, `"title":"#7 disk full — Firing"`) ||
		!strings.Contains(*items[0].Request.Body, `{"title":"Severity","value":"warning","short":true}`) ||
		!strings.Contains(*items[0].Request.Body, `"fallback":"🔴 #7 disk full"`) ||
		strings.Contains(*items[0].Request.Body, "🧪") || strings.Contains(*items[0].Request.Body, token) {
		t.Fatalf("preview %+v %v", items, err)
	}
	// The buttons' context shows the key id and the callback secret masked.
	if !strings.Contains(*items[0].Request.Body, `"key_id":"[redacted]","secret":"[redacted]"`) ||
		strings.Contains(*items[0].Request.Body, e.keys.ActiveKeyID()) {
		t.Errorf("preview body %s", *items[0].Request.Body)
	}
	if len(e.fake.Requests()) != 0 {
		t.Errorf("sent %+v", e.fake.Requests())
	}
	e.targets.err = errors.New("db down")
	if _, err := e.tester.Preview(t.Context(), delivery.TestInput{Destination: destA, Source: e.src}); err == nil {
		t.Error("no target")
	}
}

// TestTestPublisherEdits: a test message is never edited and has no Thread.
func TestTestPublisherEdits(t *testing.T) {
	p := mattermost.NewTestPublisher()
	if p.Update(t.Context(), delivery.Call{}, "x", delivery.Message{}).Kind != delivery.OutcomeFatal ||
		p.Reply(t.Context(), delivery.Call{}, delivery.Root{}, delivery.Message{}).Kind != delivery.OutcomeFatal ||
		p.LengthLimit() != mattermost.LengthLimit {
		t.Error("a test publisher edits")
	}
	(&mattermost.PressWaits{}).Arrived("unknown")
}
func TestMattermostProfileTest(t *testing.T) {
	e := newTester(t)
	m := e.tester.Renderer.TestRoot(e.src, messages.MarkupMarkdown, destA.PublicID).Message
	m.Blocks = []messages.ProfileBlock{
		{ID: "h", Kind: "heading", Header: &messages.HeaderBlock{Text: "#7 Disk", Emoji: "🔴", Color: "#d32f2f", URL: "https://muster.test/alert-groups/AGAAAAAAAAAAA7"}},
		{ID: "a", Kind: "custom_text", Text: "before"},
		{ID: "labels", Kind: "labels", Items: []messages.ProfileValue{{Key: "pod", Values: []string{"worker"}}}},
		{ID: "z", Kind: "custom_text", Text: "after"},
		{ID: "links", Kind: "links", Links: []messages.ProfileLink{{Kind: "rule", Name: "Playbook", Href: "https://guide.example.org/docs"}}},
	}
	checks := 0
	draft := &delivery.ProfileTest{Message: m, Chat: fakemattermost.ChannelAlerts, ConnectionID: connID, Check: func(context.Context) error { checks++; return nil }}
	run := func() ([]delivery.TestStep, error) {
		return e.tester.Test(t.Context(), delivery.TestInput{Destination: destA, Profile: draft})
	}
	steps, err := run()
	if err != nil || checks != 2 || len(steps) != 2 || !steps[0].OK() || !steps[1].OK() {
		t.Fatalf("profile test %+v %d %v", steps, checks, err)
	}
	att := attachmentOf(t, e.fake.Posts()[0])
	if att["title"] != "🧪 Test message · 🔴 #7 Disk" || att["title_link"] != m.Blocks[0].Header.URL || att["fields"] != nil || att["text"] != m.ProfileBody(messages.MarkupMarkdown) {
		t.Fatalf("post %+v", att)
	}
	action := att["actions"].([]any)[0].(map[string]any)["integration"].(map[string]any)["context"].(map[string]any)
	decoded, err := buttons.Verify(e.keys, action["action"].(string), action["key_id"].(string))
	if err != nil || decoded.Subject != buttons.SubjectTest || decoded.PublicID != destA.PublicID {
		t.Fatalf("test control %+v %v", decoded, err)
	}
	draft.Message.Buttons = nil
	if got, err := run(); err != nil || len(got) != 1 || !got[0].OK() || checks != 3 {
		t.Fatalf("hidden controls %+v %v", got, err)
	}
	draft.Chat = "changed"
	if _, err := run(); err == nil || len(e.fake.Posts()) != 2 {
		t.Fatal("published to changed target")
	}
	draft.Chat = fakemattermost.ChannelAlerts
	draft.Check = func(context.Context) error { return errors.New("revoked") }
	if _, err := run(); err == nil || len(e.fake.Posts()) != 2 {
		t.Fatal("published after revocation")
	}
}

// One teams_from_label entry may expand to all 250 groups. The optional
// text must go before any of their Mentions, also after a restart.
func TestMattermostProfileLoudMentions(t *testing.T) {
	const input = `{"kind":"root","language":"en","heading":{"number":7,"title":"Fire","url":"https://example.org/7"},
 "buttons":[{"command":"acknowledge","label":"Ack","action_id":"test-button","key_id":"test-key"}],
 "blocks":[{"id":"h","kind":"heading","heading":{"text":"#7 Fire","url":"https://example.org/7","show_number":true,"show_title":true}},
 {"id":"text","kind":"custom_text","text":"details"}],"_profile":{"Version":1,"Format":"markdown","Number":7,"Steps":[[{"ID":"text"}]],"Checksum":1012762836}}`
	m, err := messages.ReadStoredMessage([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	notice := messages.T("en", "notice.unclaimed", nil)
	m.Notices = []string{notice}
	native := mattermost.DeliveryProfilePayload("v1.2.3", "http://localhost:8080", "mattermost:3")
	shown, _, err := m.ProjectProfile(messages.ProfileRequest{NativePayload: native})
	if err != nil || shown.Body == nil || !strings.Contains(shown.Body.Text, "details") {
		t.Fatalf("initial profile: %v", err)
	}
	stored, err := messages.ReadStoredMessage(shown.StoredMessage())
	if err != nil || !stored.HasProfile() {
		t.Fatalf("restore: %v", err)
	}
	const full = 250*66 - 1
	room := mattermost.LengthLimit - 1 - utf8.RuneCountInString(notice)
	for _, tc := range []struct {
		name       string
		size, keep int
	}{
		{"expanded", full, 247},
		{"exact", room, 250},
		{"one_over", room + 1, 249},
	} {
		var targets []mentions.Target
		var names []string
		for i := range 250 {
			digits := 63
			if i < full-tc.size {
				digits--
			}
			group := fmt.Sprintf("g%0*d", digits, i)
			targets = append(targets, mentions.Target{Kind: mentions.TargetGroup, Group: group})
			names = append(names, "@"+group)
		}
		if got := utf8.RuneCountInString(strings.Join(names, " ")); got != tc.size {
			t.Fatalf("%s: Mentions line has %d characters, want %d", tc.name, got, tc.size)
		}
		want := strings.Join(names[:tc.keep], " ") + "\n" + notice
		for stage, message := range map[string]messages.Message{"publication": shown, "restart": stored} {
			t.Run(tc.name+"/"+stage, func(t *testing.T) {
				e := newAdapter(t)
				out := e.adapter.Publish(t.Context(), loud(targets...), message)
				req, posts := e.fake.Requests(), e.fake.Posts()
				if out.Kind != delivery.OutcomeOK || out.NotSent || len(req) != 1 || req[0].Method != http.MethodPost ||
					req[0].Path != "/api/v4/posts" || len(posts) != 1 || posts[0].Message != "" {
					t.Fatalf("publish %+v, %d requests, %d posts", out, len(req), len(posts))
				}
				a := attachmentOf(t, posts[0])
				text, _ := a["text"].(string)
				title, _ := a["title"].(string)
				actions, _ := a["actions"].([]any)
				if text != want || utf8.RuneCountInString(text) > mattermost.LengthLimit || !strings.Contains(title, "#7") ||
					a["title_link"] != "https://example.org/7" || len(actions) != 1 || actions[0].(map[string]any)["id"] != "ack" {
					t.Fatalf("got %d characters, want %d whole Mentions and the protected content", utf8.RuneCountInString(text), tc.keep)
				}
			})
		}
	}
}

// Stored profile fixtures contain only signed-frame data and the reusable
// blocks. The same input can be published and edited on different servers.
func TestMattermostProfileAccountLinks(t *testing.T) {
	const start = `{"kind":"root","language":"en","blocks":[{"id":"h","kind":"heading","heading":{"text":"#7 Fire","url":"https://example.org/7"}},
 {"id":"s","kind":"service","service":{"items":[`
	const owner = start + `{"field":"owner","text":"Acknowledged by Ada"}]}}],
 "_profile":{"Version":1,"Format":"markdown","Number":7,"Checksum":2954035366}}`
	const assignees = start + `{"field":"assignees","text":"Assignees: Ada (ops), Bob"}]}}],
 "_profile":{"Version":1,"Format":"markdown","Number":7,"Checksum":2927959651}}`
	for _, input := range []string{owner, assignees} {
		e := newAdapter(t)
		other := e.targets.byID[1]
		other.ConnectionID, other.ChannelID = 4, fakemattermost.ChannelAlertsProd
		e.targets.byID[2] = other
		m, err := messages.ReadStoredMessage([]byte(input))
		if err != nil {
			t.Fatal(err)
		}
		m.Footers = map[string]string{}
		m.FooterUsers = map[string]messages.FooterUser{}
		m.FooterPeople = map[string][]messages.FooterUser{}
		for space, handle := range map[string]string{"mattermost:3": "ada_red", "mattermost:4": "ada_blue"} {
			u := messages.FooterUser{Name: "Ada", Username: handle}
			if input == owner {
				m.Footers[space] = "Acknowledged by " + messages.FooterToken(0)
				m.FooterUsers[space] = u
			} else {
				m.Footers[space] = "Assignees: " + messages.FooterToken(0) + " (ops), Bob"
				m.FooterPeople[space] = []messages.FooterUser{u, {}}
			}
		}
		for id, want := range map[int64]string{1: "@ada_red", 2: "@ada_blue"} {
			c := call(id)
			space := mentions.IdentitySpace(delivery.TypeMattermost, new(e.targets.byID[id].ConnectionID))
			native := mattermost.DeliveryProfilePayload("v1.2.3", "http://localhost:8080", space)
			shown, _, err := m.ProjectProfile(messages.ProfileRequest{NativePayload: native})
			if err != nil {
				t.Fatal(err)
			}
			measured := native(messages.ProfilePreview{Message: shown})
			if strings.Count(measured.Body, "@") != 1 || !strings.Contains(measured.Body, want) {
				t.Fatalf("selected %q for %s", measured.Body, space)
			}
			pub := e.adapter.Publish(t.Context(), c, shown)
			if pub.Kind != delivery.OutcomeOK {
				t.Fatalf("publish %+v", pub)
			}
			check := func() {
				t.Helper()
				att := attachmentOf(t, postByID(t, e.fake, pub.MessageID))
				if att["text"] != measured.Body {
					t.Fatalf("got %q, expected %q", att["text"], measured.Body)
				}
			}
			check()
			m, err = messages.ReadStoredMessage(shown.StoredMessage())
			if err != nil {
				t.Fatal(err)
			}
			if out := e.adapter.Update(t.Context(), c, pub.MessageID, m); out.Kind != delivery.OutcomeOK {
				t.Fatalf("edit %+v", out)
			}
			check()
			draft := mattermost.ProfilePayload("v1.2.3", "http://localhost:8080", "ch-alerts", true)(messages.ProfilePreview{Message: m})
			if strings.Contains(string(draft.Request), "@ada_") || !strings.Contains(draft.Body, "Ada") {
				t.Fatalf("test message mentioned a linked user: %q", draft.Body)
			}
		}
	}
}
