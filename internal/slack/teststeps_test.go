// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/messages"
)

// stepEnv is a run of a test against the fake server's app b: the Tester with the renderer of steps.
type stepEnv struct {
	testerEnv
	ref    string
	people messages.TestPeople
}

func newStepEnv(t *testing.T) *stepEnv {
	t.Helper()
	e := newTesterEnv(t)
	e.tester.Steps = e.render.r
	return &stepEnv{testerEnv: e, people: messages.TestPeople{Runner: "Anna @ops"}}
}

// step makes the step with the line would of its Mentions, keeping the Root message's `ts`.
func (e *stepEnv) step(t *testing.T, step, would string) delivery.StepOutcome {
	t.Helper()
	src, err := messages.TestStepSource(e.src, step, e.people, "critical", layoutNow)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: testerDest, Step: step, Source: src,
		People: e.people, MessageRef: e.ref, WouldMention: would})
	if err != nil {
		t.Fatal(err)
	}
	e.ref = out.MessageRef
	return out
}

func stepClasses(out delivery.StepOutcome) string {
	var s []string
	for _, r := range out.Requests {
		s = append(s, r.Name+":"+r.ErrorClass)
	}
	return strings.Join(s, ",")
}

// attachmentOf is the colour and the types of the elements of the actions block of the attachment of a body as sent.
func attachmentOf(t *testing.T, body map[string]any) (string, []string) {
	t.Helper()
	atts, _ := body["attachments"].([]any)
	if len(atts) != 1 {
		t.Fatalf("attachments %v", body["attachments"])
	}
	a := atts[0].(map[string]any)
	var elements []string
	for _, b := range a["blocks"].([]any) {
		if b := b.(map[string]any); b["type"] == "actions" {
			for _, el := range b["elements"].([]any) {
				el := el.(map[string]any)
				elements = append(elements, el["type"].(string)+":"+el["action_id"].(string))
			}
		}
	}
	return a["color"].(string), elements
}

// TestSlackSteps is C-42.FR-2, FR-3, FR-4, AC-1 and AC-4 against the fake server: the eight steps post one Root
// message marked as a test with chat.postMessage, as blocks with one attachment in the colour of its status, then, in
// order, its six edits with chat.update and its three Thread replies with its `thread_ts`; the Snooze menu is among the
// buttons of the statuses that show it; each request shows the bot token masked and the answer; the Loud steps write
// whom they would mention after "Would mention:" as plain text, and no request carries a Mention: no `<@…>`, no
// `<!subteam^…>`, no `<!here>`.
func TestSlackSteps(t *testing.T) {
	e := newStepEnv(t)
	want := map[string]string{
		messages.StepCreated: "message:none", messages.StepNewAlert: "update:none,reply_in_thread:none",
		messages.StepAcknowledge: "update:none", messages.StepReminder: "reply_in_thread:none",
		messages.StepTakeover: "update:none,reply_in_thread:none", messages.StepSnooze: "update:none",
		messages.StepResolve: "update:none", messages.StepUnresolve: "update:none",
	}
	line := func(names ...string) string { return messages.WouldMentionLine(messages.LanguageEnglish, names) }
	would := map[string]string{messages.StepCreated: line("payments-team", "olga"), messages.StepNewAlert: line("here"),
		messages.StepReminder: line("anna"), messages.StepTakeover: line("anna")}
	refs := map[string]string{}
	for _, step := range messages.TestRunSteps {
		out := e.step(t, step, would[step])
		if got := stepClasses(out); got != want[step] || !out.OK() || !out.Sent || e.ref == "" {
			t.Fatalf("%s: %s, ref %q", step, got, e.ref)
		}
		refs[step] = out.ReplyRef
		for _, r := range out.Requests {
			method := map[string]string{delivery.RequestUpdate: "chat.update"}[r.Name]
			if method == "" {
				method = "chat.postMessage"
			}
			if r.Request == nil || r.Request.URL != e.fake.URL()+"/api/"+method || r.ResponseStatus != http.StatusOK ||
				!slices.Contains(r.Request.Headers, [2]string{"Authorization", "Bearer [redacted]"}) ||
				r.ResponseBody == nil || !strings.Contains(*r.ResponseBody, `"ok":true`) ||
				strings.Contains(*r.Request.Body+*r.ResponseBody, fakeslack.SecondBotToken) {
				t.Errorf("%s: request %+v", step, r)
			}
		}
	}
	if got := e.paths(); !slices.Equal(got, []string{"chat.postMessage", "chat.update", "chat.postMessage",
		"chat.update", "chat.postMessage", "chat.update", "chat.postMessage", "chat.update", "chat.update",
		"chat.update"}) {
		t.Errorf("requests %v", got)
	}
	msgs := e.messages()
	if len(msgs) != 1 || msgs[0].TS != e.ref || len(msgs[0].Replies) != 3 || len(msgs[0].Edits) != 6 {
		t.Fatalf("messages %+v", msgs)
	}
	root := msgs[0]
	for _, r := range root.Replies {
		if r.ThreadTS != root.TS || r.ReplyBroadcast {
			t.Errorf("reply %+v", r)
		}
	}
	// A press on a reply's buttons names its ts, the step's reply ref (C-42.FR-5); the steps without one have none.
	if refs[messages.StepNewAlert] != root.Replies[0].TS || refs[messages.StepReminder] != root.Replies[1].TS ||
		refs[messages.StepTakeover] != root.Replies[2].TS || refs[messages.StepCreated] != "" ||
		refs[messages.StepSnooze] != "" {
		t.Errorf("reply refs %v, replies %+v", refs, root.Replies)
	}
	posts, edits := e.bodies(t, "chat.postMessage"), e.bodies(t, "chat.update")
	first := posts[0]
	if !strings.HasPrefix(first["text"].(string), "🧪 Test message · 🔴 #12 DiskFull Would mention: payments-team, olga") {
		t.Errorf("text %q", first["text"])
	}
	top := first["blocks"].([]any)[0].(map[string]any)["text"].(map[string]any)["text"].(string)
	if top != "🧪 Test message\n🔴 #12 DiskFull\nWould mention: payments-team, olga" {
		t.Errorf("top section %q", top)
	}
	colour, actions := attachmentOf(t, first)
	if colour != "#d32f2f" || !slices.Contains(actions, "static_select:snooze") || !slices.Contains(actions, "button:ack") {
		t.Errorf("created %s %v", colour, actions)
	}
	wantEdits := []struct {
		colour string
		snooze bool
	}{{"#d32f2f", true}, {"#f57c00", true}, {"#f57c00", true}, {"#9e9e9e", false}, {"#388e3c", false},
		{"#d32f2f", true}}
	for i, ed := range edits {
		colour, actions := attachmentOf(t, ed)
		if ed["ts"] != root.TS || colour != wantEdits[i].colour ||
			slices.Contains(actions, "static_select:snooze") != wantEdits[i].snooze ||
			strings.Contains(ed["text"].(string), "Would mention") ||
			!strings.HasPrefix(ed["text"].(string), "🧪 Test message · ") {
			t.Errorf("edit %d: ts %v colour %s actions %v text %q", i, ed["ts"], colour, actions, ed["text"])
		}
	}
	reminder := posts[2]
	blocks := reminder["blocks"].([]any)
	if reminder["thread_ts"] != root.TS || len(blocks) != 2 ||
		!strings.HasPrefix(blocks[0].(map[string]any)["text"].(map[string]any)["text"].(string),
			"Would mention: anna\n🧪 Test message\nReminder: Anna @"+zeroWidthSpace+"ops, are you still on it?") ||
		len(blocks[1].(map[string]any)["elements"].([]any)) != 2 {
		t.Errorf("reminder %v", reminder)
	}
	for _, b := range append(posts, edits...) {
		raw, _ := json.Marshal(b)
		if s := string(raw); strings.Contains(s, "<@") || strings.Contains(s, "<!") {
			t.Errorf("Mention markup in %s", s)
		}
	}
}

// TestSlackStepLanguage is C-42.FR-11: the built-in texts of a run's messages are in the language of the source's
// Route, and a long Root message stays within the limits of its blocks.
func TestSlackStepLanguage(t *testing.T) {
	e := newStepEnv(t)
	e.src.Route.Language = messages.LanguageRussian
	e.src.Description = strings.Repeat("очень длинное описание ", 400)
	e.step(t, messages.StepCreated, messages.WouldMentionLine(messages.LanguageRussian, []string{"devops"}))
	e.step(t, messages.StepNewAlert, "")
	msgs := e.messages()
	if len(msgs) != 1 || !strings.HasPrefix(msgs[0].Text, "🧪 Тестовое сообщение · ") || len(msgs[0].Replies) != 1 ||
		!strings.Contains(msgs[0].Replies[0].Text, "🧪 Тестовое сообщение") {
		t.Fatalf("messages %+v", msgs)
	}
	if text := e.bodies(t, "chat.postMessage")[0]["text"].(string); !strings.Contains(text, "Упомянуло бы: devops") {
		t.Errorf("text %q", text)
	}
	for _, b := range e.bodies(t, "chat.postMessage")[:1] {
		for _, a := range b["attachments"].([]any) {
			for _, bl := range a.(map[string]any)["blocks"].([]any) {
				if tx, ok := bl.(map[string]any)["text"].(map[string]any); ok && len([]rune(tx["text"].(string))) >
					LengthLimit {
					t.Errorf("a section of %d code points", len([]rune(tx["text"].(string))))
				}
			}
		}
	}
}

// TestSlackStepFailures is C-42.FR-3: a Slack error is the step's class as in delivery — ratelimited answered 429 with
// Retry-After is retry_after, channel_not_found fatal — with Slack's answer shown, and stops the step before its reply;
// rejected blocks are posted again as text alone; a limited step sends nothing and shows the request it would have
// sent; an edit of a deleted Root message reads the channel and is unknown; a reply that Slack posted into the channel
// is unknown and stays; a Destination whose Connection cannot be read fails the first request and sends nothing; a
// failed path, an unknown step and a run without a Root message are errors.
func TestSlackStepFailures(t *testing.T) {
	e := newStepEnv(t)
	path := e.tester.Path
	e.tester.Path = limitedPath{}
	if out := e.step(t, messages.StepCreated, ""); stepClasses(out) != "message:limited" || out.Sent ||
		len(e.paths()) != 0 || out.Requests[0].Request == nil ||
		!strings.Contains(*out.Requests[0].Request.Body, "Test message") {
		t.Errorf("limited %+v", out)
	}
	e.tester.Path = path
	e.step(t, messages.StepCreated, "")
	e.fault(t, "chat.update", http.StatusTooManyRequests, 1, `{"ok":false,"error":"ratelimited"}`)
	out := e.step(t, messages.StepNewAlert, "")
	if stepClasses(out) != "update:retry_after" || !out.Sent || out.Requests[0].ResponseStatus != 429 ||
		!strings.Contains(*out.Requests[0].ResponseBody, "ratelimited") || len(e.messages()[0].Replies) != 0 {
		t.Errorf("ratelimited %+v", out)
	}
	if out := e.step(t, messages.StepNewAlert, ""); stepClasses(out) != "update:none,reply_in_thread:none" {
		t.Errorf("tried again %s", stepClasses(out))
	}
	e.fault(t, "chat.update", http.StatusOK, 0, `{"ok":false,"error":"channel_not_found"}`)
	if out := e.step(t, messages.StepAcknowledge, ""); stepClasses(out) != "update:fatal" ||
		!strings.Contains(out.Requests[0].Error, "channel_not_found") {
		t.Errorf("channel not found %+v", out)
	}
	rejected := `{"ok":false,"error":"invalid_blocks","errors":["no more than 50 items allowed [json-pointer:/blocks]"]}`
	e.fault(t, "chat.update", http.StatusOK, 0, rejected)
	if out := e.step(t, messages.StepAcknowledge, ""); stepClasses(out) != "update:none" ||
		!strings.Contains(*out.Requests[0].Request.Body, `"blocks":[]`) {
		t.Errorf("plain %+v", out)
	}
	e.fault(t, "chat.postMessage", http.StatusOK, 0, `{"ok":false,"error":"not_in_channel"}`)
	if out := e.step(t, messages.StepReminder, ""); stepClasses(out) != "reply_in_thread:fatal" {
		t.Errorf("reply refused %+v", out)
	}
	e.targets.err = errors.New("db down")
	if out := e.step(t, messages.StepTakeover, ""); stepClasses(out) != "update:transient" || out.Sent {
		t.Errorf("no target %+v", out)
	}
	e.targets.err = nil
	// A new run's Root message, without replies, deleted by a person: its edit reads the channel and is gone, and a
	// reply that Slack posts into the channel stays there.
	e.ref = ""
	e.step(t, messages.StepCreated, "")
	if !e.fake.Delete(fakeslack.AppB, fakeslack.ChannelAlerts, e.ref) {
		t.Fatal("no root message to delete")
	}
	reads := func() int {
		n := 0
		for _, p := range e.paths() {
			if p == "conversations.info" {
				n++
			}
		}
		return n
	}
	before := reads()
	if out := e.step(t, messages.StepTakeover, ""); stepClasses(out) != "update:unknown" ||
		!strings.Contains(out.Requests[0].Error, "deleted") || reads() != before+1 {
		t.Errorf("deleted root %+v", out)
	}
	before = len(e.messages())
	if out := e.step(t, messages.StepReminder, ""); stepClasses(out) != "reply_in_thread:unknown" ||
		out.Requests[0].Error != errorReplyInChannel || len(e.messages()) != before+1 ||
		slices.Contains(e.paths(), "chat.delete") {
		t.Errorf("reply in the channel %+v, %d messages", out, len(e.messages()))
	}
	e.tester.Path = failedPath{}
	src, _ := messages.TestStepSource(e.src, messages.StepSnooze, messages.TestPeople{}, "critical", layoutNow)
	for _, step := range []string{messages.StepCreated, messages.StepSnooze, messages.StepReminder} {
		if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: testerDest, Step: step,
			Source: src, MessageRef: "1.000001"}); err == nil {
			t.Errorf("%s: a failed path is no error", step)
		}
	}
	e.tester.Path = path
	for _, step := range []string{"press", messages.StepSnooze, messages.StepReminder} {
		if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: testerDest, Step: step,
			Source: src}); err == nil {
			t.Errorf("%s without a root message was made", step)
		}
	}
	s := &stepSender{}
	if s.LengthLimit() != LengthLimit {
		t.Error("length limit")
	}
}
