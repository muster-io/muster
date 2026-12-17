// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/mattermost"
	"github.com/muster-io/muster/internal/messages"
)

// stepperEnv is a run of a test against the fake server: the Stepper over the tester's adapter, path and renderer.
type stepperEnv struct {
	*testerEnv
	stepper *mattermost.Stepper
	ref     string
	people  messages.TestPeople
}

func newStepper(t *testing.T) *stepperEnv {
	t.Helper()
	e := newTester(t)
	return &stepperEnv{testerEnv: e, people: messages.TestPeople{Runner: "Anna"},
		stepper: &mattermost.Stepper{Adapter: e.tester.Adapter, Path: e.cfg.Path,
			Renderer: e.tester.Renderer.(mattermost.StepRenderer), Budget: 2 * time.Second}}
}

// step makes the step with the line would of its Mentions, keeping the Root message's id.
func (e *stepperEnv) step(t *testing.T, step, would string) delivery.StepOutcome {
	t.Helper()
	src, err := messages.TestStepSource(e.src, step, e.people, "critical", press0)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.stepper.Step(t.Context(), delivery.StepInput{Destination: destA, Step: step, Source: src,
		Run: "DTAAAAAAAAAAA1", Now: press0, People: e.people, MessageRef: e.ref, WouldMention: would})
	if err != nil {
		t.Fatal(err)
	}
	e.ref = out.MessageRef
	return out
}

func names(out delivery.StepOutcome) string {
	var s []string
	for _, r := range out.Requests {
		s = append(s, r.Name+":"+r.ErrorClass)
	}
	return strings.Join(s, ",")
}

// TestMattermostSteps is C-42.FR-2, FR-3, FR-4, AC-1 and AC-10 against the fake server: the eight steps make one Root
// message marked as a test and then, in order, the edits and the Thread replies of their lifecycle events; each
// request is shown with the bot token, the key ids and the callback secrets masked and its answer; the Loud steps name
// whom they would mention after "Would mention:" as plain text and nobody is notified; no post or edit carries Mention
// markup, even where a name has an @ — the Owner in the footer of the Acknowledge edit and in the Reminder, a name
// after "Would mention:"; the buttons are those of each status, the Reminder's with "Still on it" and "Unack".
func TestMattermostSteps(t *testing.T) {
	e := newStepper(t)
	e.people = messages.TestPeople{Runner: "Anna @ops"}
	want := map[string]string{
		messages.StepCreated: "message:none", messages.StepNewAlert: "update:none,reply_in_thread:none",
		messages.StepAcknowledge: "update:none", messages.StepReminder: "reply_in_thread:none",
		messages.StepTakeover: "update:none,reply_in_thread:none", messages.StepSnooze: "update:none",
		messages.StepResolve: "update:none", messages.StepUnresolve: "update:none",
	}
	line := func(names ...string) string { return messages.WouldMentionLine(messages.LanguageEnglish, names) }
	would := map[string]string{messages.StepCreated: line("@devops", "ivan"), messages.StepNewAlert: line("devops"),
		messages.StepReminder: line("anna"), messages.StepTakeover: line("anna")}
	var titles []string
	var created string
	for _, step := range messages.TestRunSteps {
		out := e.step(t, step, would[step])
		if step == messages.StepCreated {
			created = *out.Requests[0].Request.Body
		}
		if got := names(out); got != want[step] || !out.OK() || !out.Sent || e.ref == "" {
			t.Fatalf("%s: %s, ref %q", step, got, e.ref)
		}
		for _, r := range out.Requests {
			if r.Request == nil || r.Request.Headers[0][1] != "Bearer [redacted]" || r.Request.Body == nil ||
				strings.Contains(*r.Request.Body, `"key_id":"k`) || r.ResponseStatus/100 != 2 ||
				r.ResponseBody == nil {
				t.Errorf("%s: request %+v", step, r)
			}
		}
		if p, ok := findPost(e.fake.Posts(), e.ref); ok {
			titles = append(titles, attachmentOf(t, p)["title"].(string))
		}
		if step == messages.StepReminder {
			var labels []string
			for _, b := range out.Buttons {
				if b.Message == delivery.ButtonOnReply {
					labels = append(labels, b.Label)
				}
			}
			if !slices.Equal(labels, []string{"Still on it", "Unack"}) {
				t.Errorf("reminder buttons %+v", out.Buttons)
			}
		}
	}
	if titles[0] != "🧪 Test message · #7 disk full — Firing" || titles[2] != "🧪 Test message · #7 disk full — "+
		"Acknowledged" || titles[5] != "🧪 Test message · #7 disk full — Snoozed" ||
		titles[7] != "🧪 Test message · #7 disk full — Firing" {
		t.Errorf("titles %q", titles)
	}
	posts := e.fake.Posts()
	var roots, replies []fakemattermost.RecordedPost
	for _, p := range posts {
		if p.RootID == "" {
			roots = append(roots, p)
		} else {
			replies = append(replies, p)
		}
	}
	if len(roots) != 1 || len(replies) != 3 || roots[0].ID != e.ref {
		t.Fatalf("%d roots, %d replies", len(roots), len(replies))
	}
	// neutral is an @ that the zero-width space after it keeps Mattermost from reading as a Mention.
	neutral := "@" + string(rune(0x200B))
	// The Root message names whom it would mention as it is posted; an edit, as delivery's, carries no Mentions.
	if !strings.Contains(created, `"text":"Would mention: `+neutral+`devops, ivan\n`) ||
		strings.Contains(attachmentOf(t, roots[0])["text"].(string), "Would mention") {
		t.Errorf("created %s, root text %q", created, attachmentOf(t, roots[0])["text"])
	}
	if !strings.HasPrefix(replies[0].Message, "Would mention: devops\n🧪 Test message\nNew alerts (1):") ||
		!strings.HasPrefix(replies[2].Message, "Would mention: anna\n🧪 Test message\nExample person took over") {
		t.Errorf("replies %q / %q", replies[0].Message, replies[2].Message)
	}
	reminder := attachmentOf(t, replies[1])
	if replies[1].Message != "Would mention: anna" || !strings.Contains(reminder["text"].(string),
		"Reminder: Anna "+neutral+"ops, are you still on it?") || len(reminder["actions"].([]any)) != 2 {
		t.Errorf("reminder %q %v", replies[1].Message, reminder)
	}
	// No @ stands without a zero-width space after it, which keeps Mattermost from reading a Mention, in any post or
	// any of its edits; the Acknowledge edit names the Owner with an @ in its footer.
	marked := func(s string) bool { return strings.Count(s, "@") != strings.Count(s, neutral) }
	footer := false
	for _, p := range posts {
		texts := []string{p.Message, string(p.Props)}
		for _, ed := range p.Edits {
			texts = append(texts, ed.Message, string(ed.Props))
			footer = footer || strings.Contains(string(ed.Props), "Acknowledged by Anna "+neutral+"ops")
		}
		for _, s := range texts {
			if marked(s) {
				t.Errorf("Mention markup in post %s: %s", p.ID, s)
			}
		}
	}
	if !footer {
		t.Error("no edit names the Owner in its footer")
	}
	if n := e.fake.Notifications(); len(n) != 0 {
		t.Errorf("notifications %+v", n)
	}
	edits := 0
	for _, r := range e.fake.Requests() {
		if r.Method == http.MethodPut && strings.HasSuffix(r.Path, "/patch") {
			edits++
		}
	}
	if edits != 6 {
		t.Errorf("%d edits", edits)
	}
}

func findPost(posts []fakemattermost.RecordedPost, id string) (fakemattermost.RecordedPost, bool) {
	for _, p := range posts {
		if p.ID == id {
			return p, true
		}
	}
	return fakemattermost.RecordedPost{}, false
}

// TestMattermostStepBotPress is C-42.FR-5 against the fake server: once the step created posted the Root message, the
// bot presses its first button through POST /api/v4/posts/{post_id}/actions/{action_id}, as the Destination test does;
// the press reaches the callback, which answers it with nothing and runs no Command, and the step's BotPress is the
// button's Command; no later step presses, and the Reminder's Thread reply is the step's ReplyRef. When the server
// answers "Action integration error", the press says what to do about AllowedUntrustedInternalConnections and fails
// no step; a Connection whose bot no check learned does not press; without Waits nothing is pressed.
func TestMattermostStepBotPress(t *testing.T) {
	e := newStepper(t)
	e.stepper.Waits = e.waits
	// The step started at press0. The callback sees a later time, and the notification arrives later still.
	pressedAt := press0.Add(7*time.Second + time.Millisecond)
	e.business.Set(pressedAt)
	notify := e.waits.Notify
	e.waits.Notify = func(ctx context.Context, channel, payload string) error {
		e.business.Advance(time.Second)
		nonce, _, _ := strings.Cut(payload, " ")
		e.waits.Arrived(nonce + " invalid-time") // a malformed notification must not end the wait
		return notify(ctx, channel, payload)
	}
	out := e.step(t, messages.StepCreated, "")
	if names(out) != "message:none,press:none" || !out.OK() || out.BotPress != buttons.CommandAcknowledge {
		t.Fatalf("created %s, bot press %q", names(out), out.BotPress)
	}
	if !out.BotPressedAt.Equal(pressedAt) {
		t.Errorf("bot pressed at %v, want %v", out.BotPressedAt, pressedAt)
	}
	for _, action := range attachmentOf(t, e.fake.Posts()[0])["actions"].([]any) {
		c := action.(map[string]any)["integration"].(map[string]any)["context"].(map[string]any)
		nonce, run, _ := strings.Cut(c["test"].(string), ".")
		if nonce == "" || run != "DTAAAAAAAAAAA1" {
			t.Error("button lacks the nonce and run id")
		}
	}
	press := out.Requests[1]
	if press.Request == nil || !strings.HasSuffix(press.Request.URL, "/api/v4/posts/"+e.ref+"/actions/ack") ||
		press.ResponseStatus != http.StatusOK || press.ErrorCode != "" ||
		press.Request.Headers[0][1] != "Bearer [redacted]" {
		t.Errorf("press %+v", press)
	}
	if len(e.fake.Ephemeral()) != 0 || len(e.commands.calls) != 0 {
		t.Errorf("the bot's press was answered %+v or ran %+v", e.fake.Ephemeral(), e.commands.calls)
	}
	for _, step := range messages.TestRunSteps[1:4] {
		out = e.step(t, step, "")
		if strings.Contains(names(out), "press") || out.BotPress != "" {
			t.Errorf("%s pressed: %s", step, names(out))
		}
	}
	posts := e.fake.Posts()
	if last := posts[len(posts)-1]; out.ReplyRef == "" || out.ReplyRef != last.ID || last.RootID != e.ref {
		t.Errorf("reminder reply ref %q, last post %+v", out.ReplyRef, last)
	}
	e.ref = ""
	e.fake.SetAllowedUntrustedInternalConnections("")
	out = e.step(t, messages.StepCreated, "")
	if names(out) != "message:none,press:unknown" || !out.OK() || out.BotPress != "" ||
		out.Requests[1].ErrorCode != "press_not_reached" || out.Requests[1].ResponseStatus != http.StatusBadRequest ||
		!strings.Contains(out.Requests[1].Error, "ServiceSettings.AllowedUntrustedInternalConnections") {
		t.Errorf("action integration error %s %+v", names(out), out.Requests)
	}
	tg := e.targets.byID[destA.ID]
	tg.BotUserID = ""
	e.targets.byID[destA.ID] = tg
	e.ref = ""
	out = e.step(t, messages.StepCreated, "")
	if names(out) != "message:none,press:unknown" || !out.OK() || out.Requests[1].ErrorCode != "bot_unknown" ||
		out.Requests[1].Request != nil {
		t.Errorf("bot unknown %s %+v", names(out), out.Requests)
	}
	e.stepper.Waits, e.ref = nil, ""
	if out = e.step(t, messages.StepCreated, ""); names(out) != "message:none" {
		t.Errorf("without waits %s", names(out))
	}
}

// TestMattermostStepPressPathFailure checks that a cancellation or a database failure after posting the Root message
// leaves that post on the run, with a masked press failure and no recorded press.
func TestMattermostStepPressPathFailure(t *testing.T) {
	for name, err := range map[string]error{
		"cancelled": errors.Join(context.Canceled, errors.New("private error "+token)),
		"database":  errors.New("private error " + token),
	} {
		t.Run(name, func(t *testing.T) {
			e := newStepper(t)
			e.stepper.Waits = e.waits
			e.stepper.Path = &pressFails{inner: e.cfg.Path, err: err}
			out := e.step(t, messages.StepCreated, "")
			posts := e.fake.Posts()
			if names(out) != "message:none,press:unknown" || !out.OK() || !out.Sent || len(posts) != 1 ||
				out.MessageRef == "" || out.MessageRef != posts[0].ID || out.BotPress != "" || !out.BotPressedAt.IsZero() {
				t.Fatalf("created %s, sent %t, ref %q, bot press %q", names(out), out.Sent, out.MessageRef, out.BotPress)
			}
			press := out.Requests[1]
			shown, _ := json.Marshal(press)
			if press.Error == "" || press.Request == nil || press.Request.Headers[0][1] != "Bearer [redacted]" ||
				strings.Contains(string(shown), token) || strings.Contains(string(shown), "private error") {
				t.Error("the press lacks a masked request and safe error")
			}
		})
	}
}

// TestMattermostStepButtons is C-42.FR-5: the buttons of the Test message are those its status shows from the
// Destination's button set, and the presses on them are signed for the test of the Destination.
func TestMattermostStepButtons(t *testing.T) {
	e := newStepper(t)
	e.src.Buttons = &buttons.Set{Items: []buttons.Item{{Button: buttons.ItemResolve}}}
	out := e.step(t, messages.StepCreated, "")
	if len(out.Buttons) != 1 || out.Buttons[0].Command != buttons.CommandResolve ||
		out.Buttons[0].Message != delivery.ButtonOnRoot {
		t.Errorf("buttons %+v", out.Buttons)
	}
	actions := attachmentOf(t, e.fake.Posts()[0])["actions"].([]any)
	ctx := actions[0].(map[string]any)["integration"].(map[string]any)["context"].(map[string]any)
	a, err := buttons.Verify(e.keys, ctx["action"].(string), ctx["key_id"].(string))
	if len(actions) != 1 || err != nil || a.Subject != buttons.SubjectTest || a.PublicID != destA.PublicID {
		t.Errorf("actions %v: %+v %v", actions, a, err)
	}
}

// TestMattermostStepFailures is C-42.FR-3: a step that finds no limiter token ends limited and sends nothing; a failed
// edit stops the step before its reply, and the same step made again succeeds; a Destination without a Connection
// fails the step's first request; a failure of the path is an error.
func TestMattermostStepFailures(t *testing.T) {
	e := newStepper(t)
	e.stepper.Path = &limitedPath{}
	out := e.step(t, messages.StepCreated, "")
	if names(out) != "message:limited" || out.OK() || out.Sent || len(e.fake.Posts()) != 0 || e.ref != "" {
		t.Errorf("limited %+v", out)
	}
	e.stepper.Path = e.cfg.Path
	e.step(t, messages.StepCreated, "")
	fault(t, e.fake, fakeserver.Fault{Path: "/api/v4/posts/" + e.ref + "/patch", Status: 500, Times: 1})
	out = e.step(t, messages.StepNewAlert, "Would mention: devops")
	if names(out) != "update:transient" || out.OK() || !out.Sent || out.Requests[0].ResponseStatus != 500 {
		t.Errorf("failed edit %+v", out)
	}
	if n := len(e.fake.Posts()); n != 1 {
		t.Errorf("the failed step replied: %d posts", n)
	}
	if out = e.step(t, messages.StepNewAlert, "Would mention: devops"); names(out) != "update:none,reply_in_thread:none" {
		t.Errorf("tried again %+v", out)
	}
	fault(t, e.fake, fakeserver.Fault{Path: "/api/v4/posts", Status: 500, Times: 1})
	if out = e.step(t, messages.StepReminder, ""); names(out) != "reply_in_thread:transient" {
		t.Errorf("failed reply %+v", out)
	}
	// The Connection cannot be read: the step fails before anything leaves, and sends nothing.
	e.targets.err = errors.New("db down")
	if out = e.step(t, messages.StepTakeover, ""); names(out) != "update:transient" || out.Sent {
		t.Errorf("no target %+v", out)
	}
	if out = e.step(t, messages.StepReminder, ""); names(out) != "reply_in_thread:transient" || out.Sent {
		t.Errorf("no target of a reply %+v", out)
	}
	e.targets.err = nil
	e.stepper.Path = failingPath{}
	src, _ := messages.TestStepSource(e.src, messages.StepSnooze, e.people, "critical", press0)
	if _, err := e.stepper.Step(t.Context(), delivery.StepInput{Destination: destA, Step: messages.StepSnooze,
		Source: src, MessageRef: e.ref}); err == nil {
		t.Error("a failed path is not an error")
	}
	if _, err := e.stepper.Step(t.Context(), delivery.StepInput{Destination: destA, Step: "press", Source: src}); err ==
		nil {
		t.Error("an unknown step was made")
	}
}

// lostActionResponse delivers the callback, then loses the response to the bot's action.
type lostActionResponse struct {
	inner mattermost.Path
	calls int
}

func (p *lostActionResponse) Do(ctx context.Context, s delivery.Subject, op delivery.Op) (delivery.Outcome, error) {
	p.calls++
	out, err := p.inner.Do(ctx, s, op)
	if p.calls == 2 && err == nil && out.Kind == delivery.OutcomeOK {
		return delivery.Outcome{Kind: delivery.OutcomeTransient}, nil
	}
	return out, err
}

func TestMattermostStepLostActionResponse(t *testing.T) {
	e := newStepper(t)
	e.stepper.Waits = e.waits
	e.stepper.Path = &lostActionResponse{inner: e.cfg.Path}
	at := press0.Add(3 * time.Second)
	e.business.Set(at)
	out := e.step(t, messages.StepCreated, "")
	if names(out) != "message:none,press:transient" || !out.OK() || out.BotPress != buttons.CommandAcknowledge ||
		!out.BotPressedAt.Equal(at) || out.Requests[1].ErrorCode != "" {
		t.Fatalf("requests %s, press %q at %v", names(out), out.BotPress, out.BotPressedAt)
	}
}
