// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
)

// stepRunID is the public_id of the run of the steps.
const stepRunID = "DT0123456789AB"

// stepsEnv is a run of a test of Destination 1 through the stand-in bridge: the Tester with the renderer of steps, the
// Root message's id and the State of the last step that succeeded, as the run keeps them, and the business time of the
// next step.
type stepsEnv struct {
	*testerEnv
	ref    string
	state  []byte
	people messages.TestPeople
	now    time.Time
}

func newStepsEnv(t *testing.T, mutate ...func(map[string]any)) *stepsEnv {
	t.Helper()
	e := newTesterEnv(t, mutate...)
	e.tester.Steps = e.tester.Renderer.(*messages.Renderer)
	return &stepsEnv{testerEnv: e, people: messages.TestPeople{Runner: "Anna"}, now: e.clock.Now()}
}

// step makes the step with the line would of its Mentions at the env's time; a step that succeeded leaves the Root
// message's id and its State to the next, as a run does.
func (e *stepsEnv) step(t *testing.T, step, would string) delivery.StepOutcome {
	t.Helper()
	src, err := messages.TestStepSource(e.src, step, e.people, "critical", e.now)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: testDest, Run: stepRunID, Step: step,
		Source: src, People: e.people, MessageRef: e.ref, WouldMention: would, Now: e.now, State: e.state})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK() {
		e.ref, e.state = out.MessageRef, out.State
	}
	return out
}

// stepClasses are the requests of a step as name:class.
func stepClasses(out delivery.StepOutcome) string {
	var s []string
	for _, r := range out.Requests {
		s = append(s, r.Name+":"+r.ErrorClass)
	}
	return strings.Join(s, ",")
}

// stepKey is the idempotency key of the request of a step of the run.
func stepKey(step, request string) string {
	return "test-" + destPublicID + "-" + stepRunID + "-" + step + "-" + request
}

// TestBridgeSteps is C-42.FR-2, FR-3, FR-4, AC-4 and C-22.FR-6 against the stand-in bridge: the eight steps post one
// Root message of the kind test, Quiet and without Mentions, marked "🧪 Test message" first in its body and its layout's
// notices, with the layout's order and buttons signed as a test's; then, in order, its six edits — the whole envelope
// of each state, the mark first — and its three Thread replies, the first under no thread_ref and the next under the
// one the bridge returned; each request has a key of the run, the step and the request, shows the token masked and the
// answer, and the Loud steps write whom they would mention after "Would mention:" as plain text, which no request
// carries as a Mention.
func TestBridgeSteps(t *testing.T) {
	e := newStepsEnv(t)
	want := map[string]string{
		messages.StepCreated: "message:none", messages.StepNewAlert: "update:none,reply_in_thread:none",
		messages.StepAcknowledge: "update:none", messages.StepReminder: "reply_in_thread:none",
		messages.StepTakeover: "update:none,reply_in_thread:none", messages.StepSnooze: "update:none",
		messages.StepResolve: "update:none", messages.StepUnresolve: "update:none",
	}
	line := func(names ...string) string { return messages.WouldMentionLine(messages.LanguageEnglish, names) }
	would := map[string]string{messages.StepCreated: line("payments-team", "olga"), messages.StepNewAlert: line("ops"),
		messages.StepReminder: line("anna"), messages.StepTakeover: line("anna")}
	replyRefs := map[string]string{}
	for _, step := range messages.TestRunSteps {
		out := e.step(t, step, would[step])
		if got := stepClasses(out); got != want[step] || !out.OK() || !out.Sent || e.ref != "m1" ||
			(step == messages.StepCreated && len(out.Buttons) == 0) {
			t.Fatalf("%s: %s, ref %q, buttons %v", step, got, e.ref, out.Buttons)
		}
		replyRefs[step] = out.ReplyRef
		for _, r := range out.Requests {
			b, _ := json.Marshal(r)
			if r.Request == nil || header(r.Request, "Authorization") != "Bearer [redacted]" || r.ResponseBody == nil ||
				(r.ResponseStatus != http.StatusOK && r.ResponseStatus != http.StatusCreated) ||
				strings.Contains(string(b), testToken) {
				t.Errorf("%s %s: %s", step, r.Name, b)
			}
		}
	}
	// A press on a Thread reply's buttons names its message id, the step's reply ref (C-42.FR-5).
	if r := replyRefs[messages.StepReminder]; r == "" || r == "m1" || replyRefs[messages.StepCreated] != "" ||
		replyRefs[messages.StepSnooze] != "" {
		t.Errorf("reply refs %v", replyRefs)
	}
	posts := e.bridge.requests("post")
	if len(posts) != 1 || posts[0].Header.Get("Idempotency-Key") != stepKey(messages.StepCreated, "message") {
		t.Fatalf("posts %+v", posts)
	}
	var in gen.MessageInput
	if err := json.Unmarshal([]byte(posts[0].Body), &in); err != nil {
		t.Fatal(err)
	}
	if in.Kind != gen.Test || in.Notify || in.Mentions == nil || len(in.Mentions) != 0 ||
		!strings.Contains(posts[0].Body, `"mentions":[]`) || in.Status != gen.StatusFiring ||
		!strings.HasPrefix(in.Body, "🧪 Test message\n\nWould mention: payments-team, olga\n\n") ||
		in.Title != "#7 CertExpiry" || len(in.Buttons) == 0 {
		t.Fatalf("the test message %s", posts[0].Body)
	}
	if l := in.Layout; l == nil || len(l.Notices) < 2 || l.Notices[0] != "🧪 Test message" ||
		l.Notices[1] != "Would mention: payments-team, olga" || l.Order == nil || !slices.Equal(*l.Order,
		[]gen.LayoutBlock{gen.LayoutBlockFields, gen.LayoutBlockText, gen.LayoutBlockLabels, gen.LayoutBlockAlerts}) ||
		!l.Owner.IsNull() {
		t.Fatalf("the layout %+v", in.Layout)
	}
	for _, b := range in.Buttons {
		if a, err := buttons.Verify(testKeys{}, b.Data, ""); err != nil || a.Subject != buttons.SubjectTest ||
			a.PublicID != destPublicID {
			t.Fatalf("button %+v: %+v %v", b, a, err)
		}
	}
	var statuses []string
	for _, ed := range e.bridge.requests("edit") {
		var c gen.MessageContent
		if err := json.Unmarshal([]byte(ed.Body), &c); err != nil {
			t.Fatal(err)
		}
		statuses = append(statuses, string(c.Status))
		if ed.Path != "/v1/messages/m1" || ed.Header.Get("Idempotency-Key") != "" ||
			!strings.HasPrefix(c.Body, "🧪 Test message\n\n") || strings.Contains(c.Body, "Would mention") ||
			strings.Contains(ed.Body, `"mentions"`) || c.Layout == nil || c.Layout.Notices[0] != "🧪 Test message" ||
			c.Layout.Order == nil {
			t.Errorf("edit %s %s", ed.Path, ed.Body)
		}
		if c.Status == gen.StatusAcknowledged {
			if o, err := c.Layout.Owner.Get(); err != nil || !o.Ref.IsNull() {
				t.Errorf("the owner of an acknowledged edit %+v", c.Layout.Owner)
			}
		}
	}
	if !slices.Equal(statuses, []string{"firing", "acknowledged", "acknowledged", "snoozed", "resolved", "firing"}) {
		t.Errorf("edits %v", statuses)
	}
	replies := e.bridge.requests("reply")
	var refs, keys []string
	for _, r := range replies {
		var rp gen.ThreadReplyInput
		if err := json.Unmarshal([]byte(r.Body), &rp); err != nil {
			t.Fatal(err)
		}
		ref, err := rp.ThreadRef.Get()
		if err != nil {
			ref = "null"
		}
		refs, keys = append(refs, ref), append(keys, r.Header.Get("Idempotency-Key"))
		if r.Path != "/v1/messages/m1/thread-replies" || rp.Notify || rp.Mentions == nil || len(rp.Mentions) != 0 ||
			!strings.HasPrefix(rp.Body, "🧪 Test message\n\nWould mention: ") {
			t.Errorf("reply %s", r.Body)
		}
	}
	if !slices.Equal(refs, []string{"null", "t-m1", "t-m1"}) || !slices.Equal(keys, []string{
		stepKey(messages.StepNewAlert, "reply_in_thread"), stepKey(messages.StepReminder, "reply_in_thread"),
		stepKey(messages.StepTakeover, "reply_in_thread")}) {
		t.Errorf("thread refs %v, keys %v", refs, keys)
	}
	if !strings.Contains(replies[0].Body, "Would mention: ops") || !strings.Contains(replies[1].Body, "Still on it") ||
		!strings.Contains(replies[2].Body, "Example person") {
		t.Errorf("replies %s / %s / %s", replies[0].Body, replies[1].Body, replies[2].Body)
	}
	for _, s := range e.bridge.seen() {
		if strings.Contains(s.Body, markerScheme) {
			t.Errorf("a Mention marker in %s", s.Body)
		}
	}
	var st stepState
	if err := json.Unmarshal(e.state, &st); err != nil || st.ThreadRef != "t-m1" || st.Status != messages.ColourFiring ||
		!st.PublishedAt.Equal(e.now) || st.PastEditWindow {
		t.Errorf("state %s %v", e.state, err)
	}
}

// TestBridgeStepsEditWindow is C-42.FR-2 with C-22.FR-9: with limits.edit_max_age_seconds of 300 s, a step within 4
// minutes of the posting edits the Root message; past them, a step that changes the status posts it again, Quietly,
// under a key of its own, and replies under the old one with the pointer reply under its thread_ref, linking to the
// new message, the later Thread replies going under the new one; a step past the window that keeps the status makes no
// edit, which its result says, and sends its Thread reply.
func TestBridgeStepsEditWindow(t *testing.T) {
	e := newStepsEnv(t, func(m map[string]any) { at(m, "limits")["edit_max_age_seconds"] = 300 })
	e.step(t, messages.StepCreated, "")
	e.now = e.now.Add(3 * time.Minute)
	if out := e.step(t, messages.StepNewAlert, ""); stepClasses(out) != "update:none,reply_in_thread:none" {
		t.Fatalf("within the window %s", stepClasses(out))
	}
	e.now = e.now.Add(time.Minute)
	e.bridge.answer("post", answerJSON(http.StatusCreated, "application/json",
		`{"message_id":"m2","url":"https://chat.example.org/m/m2","thread_ref":"t-0","truncated":false,"replayed":false}`))
	out := e.step(t, messages.StepAcknowledge, "")
	if stepClasses(out) != "message:none,pointer_reply:none" || out.MessageRef != "m2" || !out.Sent {
		t.Fatalf("past the window %s %q", stepClasses(out), out.MessageRef)
	}
	posts, replies := e.bridge.requests("post"), e.bridge.requests("reply")
	var again gen.MessageInput
	if err := json.Unmarshal([]byte(posts[1].Body), &again); err != nil {
		t.Fatal(err)
	}
	if posts[1].Header.Get("Idempotency-Key") != stepKey(messages.StepAcknowledge, "message") ||
		again.Kind != gen.Test || again.Notify || again.Status != gen.StatusAcknowledged ||
		!strings.HasPrefix(again.Body, "🧪 Test message\n\n") || strings.Contains(again.Body, "Would mention") {
		t.Fatalf("posted again %s", posts[1].Body)
	}
	pointer := replies[len(replies)-1]
	var p gen.ThreadReplyInput
	if err := json.Unmarshal([]byte(pointer.Body), &p); err != nil {
		t.Fatal(err)
	}
	if ref, _ := p.ThreadRef.Get(); pointer.Path != "/v1/messages/m1/thread-replies" || ref != "t-m1" ||
		pointer.Header.Get("Idempotency-Key") != stepKey(messages.StepAcknowledge, "pointer_reply") || p.Notify ||
		p.Body != "🧪 Test message\n\nThis message is no longer updated. The current one: https://chat.example.org/m/m2" {
		t.Fatalf("pointer %s %s", pointer.Path, pointer.Body)
	}
	if out := e.step(t, messages.StepReminder, ""); stepClasses(out) != "reply_in_thread:none" {
		t.Fatalf("reminder %s", stepClasses(out))
	}
	reminder := e.bridge.requests("reply")[len(replies)]
	var rp gen.ThreadReplyInput
	if err := json.Unmarshal([]byte(reminder.Body), &rp); err != nil {
		t.Fatal(err)
	}
	if ref, _ := rp.ThreadRef.Get(); reminder.Path != "/v1/messages/m2/thread-replies" || ref != "t-0" {
		t.Errorf("reminder under %s with %q", reminder.Path, ref)
	}
	e.now = e.now.Add(4 * time.Minute)
	edits := len(e.bridge.requests("edit"))
	out = e.step(t, messages.StepTakeover, "")
	if stepClasses(out) != "update:none,reply_in_thread:none" || out.Requests[0].Request != nil ||
		out.Requests[0].Error != notSentPastWindow || len(e.bridge.requests("edit")) != edits {
		t.Fatalf("the same status past the window %+v", out.Requests)
	}
	var st stepState
	if err := json.Unmarshal(e.state, &st); err != nil || !st.PastEditWindow || st.Status != messages.ColourAcknowledged {
		t.Errorf("state %s", e.state)
	}
}

// TestBridgeStepsEditWindowClosed is C-42.FR-2 with C-22.FR-8: a bridge that declares no edit window but refuses an
// edit as gone with the reason edit_window_closed makes the rules of the window decide at once: the refused edit,
// shown with its answer, fails nothing, and the step posts the Root message again with the pointer reply; when the
// message shows the status of the step already, the step leaves it.
func TestBridgeStepsEditWindowClosed(t *testing.T) {
	gone := answerJSON(http.StatusNotFound, problemJSON, `{"title":"The message can no longer be edited.",`+
		`"status":404,"class":"gone","reason":"edit_window_closed"}`)
	e := newStepsEnv(t)
	e.step(t, messages.StepCreated, "")
	e.bridge.answer("edit", gone)
	out := e.step(t, messages.StepNewAlert, "")
	if stepClasses(out) != "update:none,reply_in_thread:none" || out.Requests[0].Error != refusedSameStatus ||
		out.Requests[0].ResponseStatus != http.StatusNotFound || out.Requests[0].ResponseBody == nil ||
		!strings.Contains(*out.Requests[0].ResponseBody, "edit_window_closed") || len(e.bridge.requests("post")) != 1 {
		t.Fatalf("refused with the same status %+v", out.Requests)
	}
	// Known past its window, the Root message takes no edit: a new status posts it again at once.
	e.bridge.answer("post", answerJSON(http.StatusCreated, "application/json",
		`{"message_id":"m2","url":"javascript:alert(1)","truncated":false,"replayed":false}`))
	edits := len(e.bridge.requests("edit"))
	out = e.step(t, messages.StepAcknowledge, "")
	if stepClasses(out) != "message:none,pointer_reply:none" || out.MessageRef != "m2" ||
		len(e.bridge.requests("edit")) != edits {
		t.Fatalf("acknowledge %+v", out.Requests)
	}
	replies := e.bridge.requests("reply")
	if p := replies[len(replies)-1]; p.Path != "/v1/messages/m1/thread-replies" ||
		!strings.Contains(p.Body, "The current one: http://localhost:8080/alert-groups/") ||
		strings.Contains(p.Body, "javascript") {
		t.Errorf("a pointer to an unsafe link %s", p.Body)
	}

	// Refused on a step that changes the status, the step posts the Root message again in the same call.
	e = newStepsEnv(t)
	e.step(t, messages.StepCreated, "")
	e.bridge.answer("edit", gone)
	e.bridge.answer("post", answerJSON(http.StatusCreated, "application/json",
		`{"message_id":"m2","url":"https://chat.example.org/m/m2","truncated":false,"replayed":false}`))
	out = e.step(t, messages.StepAcknowledge, "")
	if stepClasses(out) != "update:none,message:none,pointer_reply:none" || out.Requests[0].Error != refusedPastWindow ||
		out.MessageRef != "m2" || !out.OK() {
		t.Fatalf("refused with a new status %+v", out.Requests)
	}
	var st stepState
	if err := json.Unmarshal(e.state, &st); err != nil || st.PastEditWindow || st.Status != messages.ColourAcknowledged ||
		st.ThreadRef != "" {
		t.Errorf("state after posting again %s", e.state)
	}
}

// TestBridgeStepFailures is C-42.FR-3: rate_limited with a Retry-After is the step's retry_after, the answer shown,
// and the step made again is posted under the same key; a step that finds no limiter token within the budget is
// limited and sends nothing; a Destination without a Connection fails the first request, which did not leave; the
// token in an answer is masked; and a run without its Root message or with a State that is not one is an error.
func TestBridgeStepFailures(t *testing.T) {
	e := newStepsEnv(t)
	e.bridge.answer("post", answerJSON(http.StatusTooManyRequests, problemJSON,
		`{"class":"rate_limited","detail":"slow down `+testToken+`"}`, "Retry-After", "3"))
	out := e.step(t, messages.StepCreated, "")
	if stepClasses(out) != "message:retry_after" || !out.Sent || out.Requests[0].ResponseBody == nil ||
		!strings.Contains(*out.Requests[0].ResponseBody, "rate_limited") ||
		strings.Contains(*out.Requests[0].ResponseBody, testToken) || e.ref != "" {
		t.Fatalf("rate limited %+v", out.Requests)
	}
	e.bridge.answer("post", answerJSON(http.StatusCreated, "application/json", postedAnswer))
	if out := e.step(t, messages.StepCreated, ""); stepClasses(out) != "message:none" || e.ref != "m1" {
		t.Fatalf("made again %s", stepClasses(out))
	}
	if posts := e.bridge.requests("post"); len(posts) != 2 || posts[0].Header.Get("Idempotency-Key") !=
		posts[1].Header.Get("Idempotency-Key") {
		t.Errorf("keys of the step made again %+v", posts)
	}

	unread := newStepsEnv(t)
	unread.bridge.answer("info", answerJSON(http.StatusInternalServerError, problemJSON,
		`{"class":"transient","detail":"down"}`))
	if out := unread.step(t, messages.StepCreated, ""); stepClasses(out) != "message:transient" ||
		out.Requests[0].Request != nil || len(unread.bridge.requests("post")) != 0 {
		t.Fatalf("an info that cannot be read %+v", out)
	}
	if (&stepSender{}).LengthLimit() != MinBodyLength {
		t.Error("the length limit of a step")
	}

	kept := e.tester.Path
	e.tester.Path = &path{err: &delivery.LimitedError{RetryAfter: time.Second}}
	if out := e.step(t, messages.StepNewAlert, ""); stepClasses(out) != "update:limited" || out.Sent ||
		out.Requests[0].Request != nil || len(e.bridge.requests("edit")) != 0 {
		t.Fatalf("limited %+v", out)
	}
	e.tester.Path = kept

	other := testDest
	other.ID = 9
	src, _ := messages.TestStepSource(e.src, messages.StepCreated, e.people, "critical", e.now)
	out, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: other, Run: stepRunID,
		Step: messages.StepCreated, Source: src, People: e.people, Now: e.now})
	if err != nil || stepClasses(out) != "message:fatal" || out.Sent {
		t.Fatalf("no connection %+v %v", out, err)
	}
	edit, _ := messages.TestStepSource(e.src, messages.StepAcknowledge, e.people, "critical", e.now)
	for _, in := range []delivery.StepInput{
		{Destination: testDest, Run: stepRunID, Step: messages.StepAcknowledge, Source: edit, People: e.people},
		{Destination: testDest, Run: stepRunID, Step: messages.StepAcknowledge, Source: edit, People: e.people,
			MessageRef: "m1", State: []byte("[")},
		{Destination: testDest, Run: stepRunID, Step: "press", Source: edit, People: e.people},
	} {
		if _, err := e.tester.Step(t.Context(), in); err == nil {
			t.Errorf("no error for %+v", in)
		}
	}
	e.tester.Path = &path{err: errors.New("the database is down")}
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: testDest, Run: stepRunID,
		Step: messages.StepCreated, Source: src, People: e.people}); err == nil {
		t.Error("a failed path is no error")
	}
}

// TestBridgeStepsLanguage is C-42.FR-11: the built-in texts of a run's Test message — the mark, "Would mention:" and
// the buttons' labels — are in the language of the source's Route, in the body and in the layout it carries.
func TestBridgeStepsLanguage(t *testing.T) {
	labels := func(e *stepsEnv) []string {
		var in gen.MessageInput
		if err := json.Unmarshal([]byte(e.bridge.requests("post")[0].Body), &in); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, b := range in.Buttons {
			out = append(out, b.Label)
		}
		return append(out, in.Body, in.Layout.Notices[0], in.Layout.Notices[1])
	}
	en := newStepsEnv(t)
	en.step(t, messages.StepCreated, messages.WouldMentionLine(messages.LanguageEnglish, []string{"olga"}))
	ru := newStepsEnv(t)
	ru.src.Route.Language = messages.LanguageRussian
	ru.step(t, messages.StepCreated, messages.WouldMentionLine(messages.LanguageRussian, []string{"olga"}))
	got, english := labels(ru), labels(en)
	n := len(got) - 3
	if !strings.HasPrefix(got[n], "🧪 Тестовое сообщение\n\nУпомянуло бы: olga\n\n") ||
		got[n+1] != "🧪 Тестовое сообщение" || got[n+2] != "Упомянуло бы: olga" || n == 0 ||
		slices.Equal(got[:n], english[:n]) {
		t.Errorf("russian %q, english %q", got, english)
	}
}
