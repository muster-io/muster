// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package webhooks

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

// stepsRunID is the public_id of the run of the steps.
const stepsRunID = "DTAAAAAAAAAAA1"

// stepsEnv is a run of a test of the outgoing webhook 1: the Root message's id and the State of the last step that
// succeeded, as the run keeps them, who runs it and the business time of the next step.
type stepsEnv struct {
	*testerEnv
	ref    string
	state  []byte
	people messages.TestPeople
	now    time.Time
}

func newStepsEnv(t *testing.T) *stepsEnv {
	t.Helper()
	return &stepsEnv{testerEnv: newTesterEnv(t), people: messages.TestPeople{Runner: "Anna"}, now: t0}
}

// step makes the step; a step that succeeded leaves the Root message's id and its State to the next, as a run does.
func (e *stepsEnv) step(t *testing.T, step string) delivery.StepOutcome {
	t.Helper()
	src, err := messages.TestStepSource(e.in.Source, step, e.people, "critical", e.now)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.in.Destination, Run: stepsRunID,
		Step: step, Source: src, People: e.people, Actor: e.in.Actor, MessageRef: e.ref,
		WouldMention: messages.WouldMentionLine("en", []string{"olga"}), Now: e.now, State: e.state})
	if err != nil {
		t.Fatal(err)
	}
	if out.OK() {
		e.ref, e.state = out.MessageRef, out.State
	}
	return out
}

func stepClasses(out delivery.StepOutcome) string {
	var s []string
	for _, r := range out.Requests {
		s = append(s, r.Name+":"+r.ErrorClass)
	}
	return strings.Join(s, ",")
}

// TestWebhookStepsEvents is C-42.FR-2, FR-3, FR-6, AC-2 and C-15.FR-2 in the events mode: each step sends one event —
// created, alerts_added, acknowledged, reminder, takeover, snoozed, resolved, unresolved — version 1, Quiet, without
// Mentions, with test: true and the step's number as its sequence, at the step's time, the Alert Group as the step
// leaves it, each a valid OutgoingWebhookEvent signed with the Signing secret; its webhook-id is of the run and the step,
// the same when the step is made again; the result shows the request with the Secret masked and the answer.
func TestWebhookStepsEvents(t *testing.T) {
	e := newStepsEnv(t)
	schema := eventSchema(t)
	want := []struct{ event, status string }{{"created", "firing"}, {"alerts_added", "firing"},
		{"acknowledged", "acknowledged"}, {"reminder", "acknowledged"}, {"takeover", "acknowledged"},
		{"snoozed", "snoozed"}, {"resolved", "resolved"}, {"unresolved", "firing"}}
	var ids []string
	for i, step := range messages.TestRunSteps {
		e.now = t0.Add(time.Duration(i) * time.Minute)
		e.ep.answers = []answer{{status: 202, body: `{"echo":"s3cr3t-token-value"}`}}
		out := e.step(t, step)
		if stepClasses(out) != "event:none" || !out.OK() || !out.Sent || out.MessageRef != "" || out.Buttons == nil ||
			len(out.Buttons) != 0 || out.Requests[0].ResponseStatus != 202 ||
			*out.Requests[0].ResponseBody != `{"echo":"[redacted]"}` {
			t.Fatalf("%s: %+v", step, out)
		}
		r, body := e.ep.reqs[i], e.ep.bodies[i]
		if !Verify(e.signing, r.Header.Get(HeaderID), r.Header.Get(HeaderTimestamp), body,
			r.Header.Get(HeaderSignature)) {
			t.Errorf("%s: the signature does not verify", step)
		}
		ids = append(ids, r.Header.Get(HeaderID))
		var b Body
		if err := json.Unmarshal(body, &b); err != nil {
			t.Fatal(err)
		}
		if b.Version != 1 || b.Event != want[i].event || !b.Test || b.Sequence != int64(i+1) || b.Notify ||
			b.Mentions == nil || len(b.Mentions) != 0 || b.AlertGroup.Status != want[i].status ||
			!b.OccurredAt.Equal(e.now) || b.AlertGroup.Owner != nil || b.Actor.Kind != "user" ||
			(i > 0) != (len(b.Alerts) == 2) {
			t.Errorf("%s: %s", step, body)
		}
		var doc any
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatal(err)
		}
		if err := schema.VisitJSON(doc); err != nil {
			t.Errorf("%s against OutgoingWebhookEvent: %v", step, err)
		}
		v := out.Requests[0].Request
		if !strings.HasSuffix(v.URL, "/hook/auto?k=[redacted]") || *v.Body != string(body) ||
			!slices.Contains(v.Headers, [2]string{HeaderID, ids[i]}) {
			t.Errorf("%s: view %+v", step, v)
		}
		e.noSecrets(t, out)
	}
	if string(e.state) != "{}" {
		t.Errorf("an events-mode run keeps %s", e.state)
	}
	for i, id := range ids {
		if !strings.HasPrefix(id, "msg_") || len(id) != len("msg_")+26 || slices.Index(ids, id) != i {
			t.Errorf("webhook-ids %v", ids)
		}
	}
	// The same step made again keeps its webhook-id, so that a receiver drops it as a duplicate.
	e.ref, e.state = "", nil
	e.step(t, messages.StepCreated)
	if got := e.ep.reqs[len(e.ep.reqs)-1].Header.Get(HeaderID); got != ids[0] {
		t.Errorf("made again under %s, first %s", got, ids[0])
	}
}

// TestWebhookStepsTemplate is C-42.FR-2, FR-3, AC-2 and C-15.FR-3, FR-4 in the template mode: the step created sends
// "create" and keeps the values its rules extract, the first naming the Root message; each step that edits the Root
// message sends "update" with them; the first step with a Thread reply sends "open thread", keeps its values, then
// "reply in thread" with its event, and the later replies only "reply in thread"; every request is Quiet, without
// Mentions, shows the Secrets masked and the values it used, and the extracted ones.
func TestWebhookStepsTemplate(t *testing.T) {
	e := newStepsEnv(t)
	e.templateMode(chatConfig(e.url))
	e.f.dests[0].mode = ModeTemplate
	want := map[string]string{
		messages.StepCreated: "create:none", messages.StepNewAlert: "update:none,open_thread:none,reply_in_thread:none",
		messages.StepAcknowledge: "update:none", messages.StepReminder: "reply_in_thread:none",
		messages.StepTakeover: "update:none,reply_in_thread:none", messages.StepSnooze: "update:none",
		messages.StepResolve: "update:none", messages.StepUnresolve: "update:none",
	}
	for _, step := range messages.TestRunSteps {
		switch step {
		case messages.StepCreated:
			e.ep.answers = []answer{{status: 200, body: `{"data":{"id":"m1"}}`}}
		case messages.StepNewAlert:
			e.ep.answers = []answer{{status: 200}, {status: 200, body: `{"thread":{"id":"t1"}}`}}
		}
		out := e.step(t, step)
		if got := stepClasses(out); got != want[step] || !out.OK() || !out.Sent || out.MessageRef != "m1" {
			t.Fatalf("%s: %s %q", step, got, out.MessageRef)
		}
		e.noSecrets(t, out)
		if step == messages.StepCreated && (out.Requests[0].Extracted["id"] != "m1" ||
			!slices.Contains(out.Requests[0].Request.Headers, [2]string{"Authorization", "Bearer [redacted]"})) {
			t.Errorf("create %+v", out.Requests[0])
		}
		if step == messages.StepNewAlert {
			up, open, reply := out.Requests[0].Request, out.Requests[1], out.Requests[2].Request
			if up.URL != e.url+"/chat/ops/messages/m1" || open.Extracted["thread"] != "t1" ||
				reply.URL != e.url+"/chat/ops/threads/t1/messages" ||
				!slices.Contains(reply.Headers, [2]string{"X-Key", "[redacted]"}) {
				t.Errorf("new alert %+v %+v %+v", up, open, reply)
			}
		}
	}
	var paths, texts []string
	for i, r := range e.ep.reqs {
		paths = append(paths, r.Method+" "+r.URL.Path)
		texts = append(texts, string(e.ep.bodies[i]))
	}
	if !slices.Equal(paths, []string{"POST /chat/ops/messages", "PUT /chat/ops/messages/m1", "POST /chat/ops/threads",
		"POST /chat/ops/threads/t1/messages", "PUT /chat/ops/messages/m1", "POST /chat/ops/threads/t1/messages",
		"PUT /chat/ops/messages/m1", "POST /chat/ops/threads/t1/messages", "PUT /chat/ops/messages/m1",
		"PUT /chat/ops/messages/m1", "PUT /chat/ops/messages/m1"}) {
		t.Errorf("requests %v", paths)
	}
	if texts[0] != `{"text":"#7 Disk","who":}` || texts[3] != `{"text":"alerts_added false"}` ||
		texts[5] != `{"text":"reminder false"}` || texts[7] != `{"text":"takeover false"}` ||
		texts[4] != `{"text":"acknowledged","final":""}` {
		t.Errorf("bodies %q", texts)
	}
	var st stepState
	if err := json.Unmarshal(e.state, &st); err != nil || !st.ThreadOpened || st.Values["id"] != "m1" ||
		st.Values["thread"] != "t1" {
		t.Errorf("state %s", e.state)
	}
}

// TestWebhookStepsBoth is C-42.AC-2 in the mode both: the event of each step comes before its template requests, and
// a failed event stops the step before them.
func TestWebhookStepsBoth(t *testing.T) {
	e := newStepsEnv(t)
	e.templateMode(chatConfig(e.url))
	e.ep.answers = []answer{{status: 200}, {status: 200, body: `{"data":{"id":"m1"}}`}}
	if out := e.step(t, messages.StepCreated); stepClasses(out) != "event:none,create:none" || out.MessageRef != "m1" {
		t.Fatalf("created %+v", out)
	}
	if e.ep.reqs[0].URL.Path != "/hook/auto" || e.ep.reqs[1].URL.Path != "/chat/ops/messages" {
		t.Errorf("order %s %s", e.ep.reqs[0].URL.Path, e.ep.reqs[1].URL.Path)
	}
	e.ep.answers = []answer{{status: 503}}
	if out := e.step(t, messages.StepNewAlert); stepClasses(out) != "event:transient" || len(e.ep.reqs) != 3 {
		t.Errorf("a failed event %+v", out)
	}
}

// TestWebhookStepFailures is C-42.FR-3 and C-15.FR-4: a template that fails to render ends the step with its error and
// sends nothing; a value the rules of "create" did not find fails the later requests that read it; a Destination
// without "reply in thread" sends no Thread reply, which is no failure; no limiter token in time is limited; a path
// that fails, a Destination that cannot be read, a State that is not one and no step are errors.
func TestWebhookStepFailures(t *testing.T) {
	e := newStepsEnv(t)
	tc := chatConfig(e.url)
	tc.Update.URL = e.url + "/{{ len 3 }}"
	tc.ReplyInThread = nil
	e.templateMode(tc)
	e.f.dests[0].mode = ModeTemplate
	e.ep.answers = []answer{{status: 200, body: `{"data":{"id":"m1"}}`}}
	e.step(t, messages.StepCreated)
	out := e.step(t, messages.StepNewAlert)
	if stepClasses(out) != "update:template_error" || out.Sent || out.Requests[0].Request != nil ||
		!strings.Contains(out.Requests[0].Error, "the request template failed") || len(e.ep.reqs) != 1 {
		t.Fatalf("template error %+v", out)
	}
	tc = chatConfig(e.url)
	tc.ReplyInThread = nil
	e.templateMode(tc)
	e.f.dests[0].mode = ModeTemplate
	out = e.step(t, messages.StepNewAlert)
	if stepClasses(out) != "update:none,reply_in_thread:none" || out.Requests[1].Error != notSentNoReply ||
		out.Requests[1].Request != nil {
		t.Fatalf("no reply in thread %+v", out)
	}

	missing := newStepsEnv(t)
	missing.templateMode(chatConfig(missing.url))
	missing.f.dests[0].mode = ModeTemplate
	missing.ep.answers = []answer{{status: 200, body: `{"data":{}}`}}
	if out := missing.step(t, messages.StepCreated); stepClasses(out) != "create:none" || out.MessageRef != "" {
		t.Fatalf("nothing extracted %+v", out)
	}
	if out := missing.step(t, messages.StepNewAlert); stepClasses(out) != "update:template_error" ||
		!strings.Contains(out.Requests[0].Error, "id is missing") {
		t.Fatalf("a missing value %+v", out)
	}

	unrendered := newStepsEnv(t)
	unrendered.f.dests[0].events = `{"url":"http://x/{{ .Secrets.missing }}","headers":[]}`
	if out := unrendered.step(t, messages.StepCreated); stepClasses(out) != "event:template_error" || out.Sent ||
		len(unrendered.ep.reqs) != 0 {
		t.Errorf("an event whose URL fails %+v", out)
	}
	blocked := newStepsEnv(t)
	policy, _ := outbound.ParsePolicy("strict", nil, nil)
	blocked.a.Network.Policy = outbound.StaticPolicy(policy)
	if out := blocked.step(t, messages.StepCreated); stepClasses(out) != "event:blocked" || out.Sent ||
		len(blocked.ep.reqs) != 0 {
		t.Errorf("blocked %+v", out)
	}
	e.tester.Path = limited{}
	if out := e.step(t, messages.StepAcknowledge); stepClasses(out) != "update:limited" || out.Sent {
		t.Errorf("limited %+v", out)
	}
	src, _ := messages.TestStepSource(e.in.Source, messages.StepCreated, e.people, "critical", t0)
	in := delivery.StepInput{Destination: e.in.Destination, Run: stepsRunID, Step: messages.StepCreated, Source: src,
		People: e.people, Now: t0}
	e.tester.Path = failing{}
	if _, err := e.tester.Step(t.Context(), in); !errors.Is(err, errBoom) {
		t.Errorf("a failed path %v", err)
	}
	e.tester.Path = limited{}
	bad := in
	bad.State = []byte("[")
	bad.Step = "press"
	if _, err := e.tester.Step(t.Context(), bad); err == nil {
		t.Error("no step")
	}
	bad.Step = messages.StepCreated
	if _, err := e.tester.Step(t.Context(), bad); err == nil {
		t.Error("a state that is none")
	}
	e.f.fail["GetTarget"] = errBoom
	if _, err := e.tester.Step(t.Context(), in); !errors.Is(err, errBoom) {
		t.Errorf("unreadable %v", err)
	}
}

// TestWebhookStepOwner is C-15.FR-2 for a run's events: the person who runs the test is the `owner` of its Alert Group
// while they own it, by the id, name and login of the actor; the example people are no Users, so an Alert Group they
// own has none, nor has one whose actor could not be read, nor one without an Owner.
func TestWebhookStepOwner(t *testing.T) {
	id, name, login := "SRAAAAAAAAAAA5", "Anna", "anna"
	read := Actor{Kind: "user", ID: &id, Name: &name, Login: &login}
	ack, _ := messages.TestStepSource(newTesterEnv(t).in.Source, messages.StepAcknowledge,
		messages.TestPeople{Runner: "Anna"}, "critical", t0)
	taken, _ := messages.TestStepSource(ack, messages.StepTakeover, messages.TestPeople{Runner: "Anna"}, "critical", t0)
	sa, _ := messages.TestStepSource(ack, messages.StepAcknowledge, messages.TestPeople{Runner: "ci",
		ServiceAccount: true}, "critical", t0)
	fired, _ := messages.TestStepSource(ack, messages.StepUnresolve, messages.TestPeople{Runner: "Anna"}, "critical", t0)
	for _, c := range []struct {
		src    *messages.Source
		people messages.TestPeople
		actor  Actor
		want   string
	}{
		{ack, messages.TestPeople{Runner: "Anna"}, read, "SRAAAAAAAAAAA5/Anna/anna"},
		{ack, messages.TestPeople{Runner: "Anna"}, Actor{Kind: "user", ID: &id}, ""},
		{taken, messages.TestPeople{Runner: "Anna"}, read, ""},
		{sa, messages.TestPeople{Runner: "ci", ServiceAccount: true}, read, ""},
		{fired, messages.TestPeople{Runner: "Anna"}, read, ""},
	} {
		s := &webhookStep{in: delivery.StepInput{Source: c.src, People: c.people}}
		got := ""
		if u := s.owner(c.actor); u != nil {
			got = u.ID + "/" + u.Name + "/" + u.Login
		}
		if got != c.want {
			t.Errorf("owner %q of %q, want %q", got, c.src.Owner, c.want)
		}
	}
}

// TestWebhookStepsLanguage is C-42.FR-11 for an outgoing webhook: what its requests carry of the built-in texts — the
// example people who acknowledge and take over for a Service account — is in the language of the source's Route.
func TestWebhookStepsLanguage(t *testing.T) {
	e := newStepsEnv(t)
	e.in.Source.Route.Language = messages.LanguageRussian
	e.people = messages.TestPeople{Runner: "terraform", ServiceAccount: true}
	tc := chatConfig(e.url)
	tc.Update.Body = str(`{"owner":{{ .AlertGroup.Owner | toJson }}}`)
	tc.OpenThread, tc.ReplyInThread = nil, nil
	e.templateMode(tc)
	e.ep.answers = []answer{{status: 200}, {status: 200, body: `{"data":{"id":"m1"}}`}}
	e.step(t, messages.StepCreated)
	e.step(t, messages.StepNewAlert)
	e.step(t, messages.StepAcknowledge)
	last := e.ep.bodies[len(e.ep.bodies)-1]
	if string(last) != `{"owner":"`+messages.T(messages.LanguageRussian, "test.examplePerson", nil)+`"}` {
		t.Errorf("acknowledged by %s", last)
	}
	var b Body
	if err := json.Unmarshal(e.ep.bodies[len(e.ep.bodies)-2], &b); err != nil || b.Event != "acknowledged" ||
		b.AlertGroup.Owner != nil || b.AlertGroup.Status != "acknowledged" {
		t.Errorf("the event of an example person %s", e.ep.bodies[len(e.ep.bodies)-2])
	}
}
