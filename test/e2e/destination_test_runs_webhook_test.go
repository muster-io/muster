// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// hookRun makes a test run of an outgoing webhook through the API and returns its eight steps: the first with the run,
// each later one by one call, answered 201, and a ninth call 404.
func (e *mm) hookRun(t *testing.T, dest string) []testRunStep {
	t.Helper()
	base := "/api/v1/destinations/" + dest + "/test-runs"
	var run testRun
	if a := e.api.do(http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"critical"}`); a.status !=
		http.StatusCreated {
		t.Fatalf("create of %s = %d %s", dest, a.status, a.body)
	} else {
		decode(t, a, &run)
	}
	steps := []testRunStep{run.Steps[0]}
	for range 7 {
		var st testRunStep
		a := e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", "")
		if a.status != http.StatusCreated {
			t.Fatalf("a step of %s = %d %s", dest, a.status, a.body)
		}
		decode(t, a, &st)
		steps = append(steps, st)
	}
	if a := e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", ""); a.status != http.StatusNotFound {
		t.Errorf("a ninth step of %s = %d %s", dest, a.status, a.body)
	}
	return steps
}

// TestDestinationTestRunsWebhook is the Verification of S-233 for outgoing webhook Destinations against `muster dev` and
// its fake receiver (C-42.AC-2): in the events mode each step delivers one event — created, alerts_added, acknowledged,
// reminder, takeover, snoozed, resolved, unresolved — with test: true, version 1, the step's number as its sequence,
// Quiet, with no Mentions as data, signed so that the fake verifies it with the Signing secret, its answer shown
// masked; in the template mode the fake chat receives "create", then "update", "open thread" once and "reply in
// thread" as the steps make them, the value extracted from the answer of "create" in their URLs, the Secret masked in
// the requests shown and the values extracted shown; in the mode both the event comes before the template request of
// each step; a template that fails to render stops the run with the template error. "Would mention" names the
// Destination's entries as data names them, and the Owner of the Reminder by their login (C-42.FR-4). No delivery,
// webhook event or counter changes (FR-6); the first step of a run ends a Broken state (C-16.FR-7); and the requests
// are in the Request log as tests, the Secret masked (C-23.FR-1).
func TestDestinationTestRunsWebhook(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := newMM(t, h, r)
	login := e.api.json(http.MethodGet, "/api/v1/me", "", http.StatusOK)["user"].(map[string]any)["login"].(string)
	olga := e.api.json(http.MethodPost, "/api/v1/users", `{"name":"Olga","login":"olga","role":"responder"}`,
		http.StatusCreated)["user"].(map[string]any)["id"].(string)
	entries := fmt.Sprintf(`[{"target":{"kind":"user","user_id":%q},"events":["new_alert_group"]},`+
		`{"target":{"kind":"group","group":"ops"},"events":["new_alerts"]}]`, olga)
	hook := func(name, mode, events, template string) string {
		t.Helper()
		body := `{"type":"webhook","name":"` + name + `","mode":"` + mode + `",` + events + template +
			`"proxy":{"enabled":false},"limiter":{"limit":200,"per_seconds":1},"mention_entries":` + entries + `}`
		created := e.api.json(http.MethodPost, "/api/v1/destinations", body, http.StatusCreated)
		id := created["destination"].(map[string]any)["id"].(string)
		if secret, ok := created["signing_secret"].(string); ok && events != "" {
			b, _ := json.Marshal([]string{secret})
			e.fake(http.MethodPut, webhookBase+"/_fake/secrets/"+name, string(b))
		}
		if template != "" {
			e.api.json(http.MethodPut, "/api/v1/destinations/"+id+"/secrets/token", `{"value":"chat-token-value"}`,
				http.StatusOK)
		}
		return id
	}
	events := func(name string) string {
		return `"events":{"url":"` + webhookBase + `/hook/` + name + `","headers":[]},`
	}
	auto := hook("auto-run", "events", events("auto-run"), "")
	chat := hook("chat-run", "template", "", `"template":`+chatTemplate("chat-run", true)+`,`)
	both := hook("both-run", "both", events("both-run"), `"template":`+chatTemplate("both-run", false)+`,`)
	// The rule of "create" of broken-run finds nothing in its answer, so its "update", which reads the value, fails to
	// render (C-15.FR-4).
	failing := hook("broken-run", "template", "", `"template":`+strings.Replace(chatTemplate("broken-run", false),
		`"$.data.id"`, `"$.data.missing"`, 1)+`,`)
	// The end of a Broken state records destination_recovered, which is C-16.FR-7's, not the run's.
	untouched := func() int64 {
		return h.count(t, `SELECT (SELECT count(*) FROM alert_groups) + (SELECT count(*) FROM timeline_entries)
			+ (SELECT count(*) FROM deliveries) + (SELECT count(*) FROM thread_replies)
			+ (SELECT count(*) FROM webhook_events)
			+ (SELECT count(*) FROM delivery_events WHERE kind <> 'destination_recovered')`)
	}
	beforeCounters, beforeInteractive := counters(t, r)
	rows := untouched()

	// The events mode, on a Broken Destination, whose probe is not due: one signed event per step, marked test; the
	// first step ends the Broken state.
	h.exec(t, `UPDATE destinations SET health = 'broken', broken_since = '2026-01-01T00:00:00Z', broken_cause = 'fatal',
		broken_reason = 'the endpoint was down', next_probe_at = '2999-01-01T00:00:00Z' WHERE public_id = '`+auto+`'`)
	if got := e.health(auto).State; got != "broken" {
		t.Fatalf("health %s", got)
	}
	steps := e.hookRun(t, auto)
	if got := e.health(auto).State; got != "healthy" || h.count(t, `SELECT count(*) FROM delivery_events e
		JOIN destinations d ON d.id = e.destination_id WHERE d.public_id = '`+auto+`'
		AND e.kind = 'destination_recovered'`) != 1 {
		t.Errorf("health after the first step %s", got)
	}
	var got []string
	for _, st := range steps {
		got = append(got, st.Name+"="+runRequests(st))
		rq := st.Requests[0]
		if rq.ResponseStatus == nil || *rq.ResponseStatus != http.StatusOK || header(rq.destTestStep, "Webhook-Signature") ==
			"" {
			t.Errorf("%s: %+v", st.Name, rq)
		}
	}
	if !slices.Equal(got, []string{"created=event:none", "new_alert=event:none", "acknowledge=event:none",
		"reminder=event:none", "takeover=event:none", "snooze=event:none", "resolve=event:none",
		"unresolve=event:none"}) {
		t.Errorf("steps %v", got)
	}
	if w := wouldOf(steps[0]); !slices.Equal(w, []string{"olga"}) {
		t.Errorf("created would mention %v", w)
	}
	if w := wouldOf(steps[3]); !slices.Equal(w, []string{login}) {
		t.Errorf("the reminder would mention %v", w)
	}
	received := e.received("auto-run")
	var names []string
	for i, rc := range received {
		names = append(names, rc.Body.Event)
		if rc.SignaturesValid < 1 || rc.Body.Version != 1 || rc.Body.Notify || rc.Body.Sequence != int64(i+1) {
			t.Errorf("event %d %+v", i, rc)
		}
	}
	if !slices.Equal(names, []string{"created", "alerts_added", "acknowledged", "reminder", "takeover", "snoozed",
		"resolved", "unresolved"}) {
		t.Errorf("events %v", names)
	}
	var marks []struct {
		Body struct {
			Test     bool  `json:"test"`
			Mentions []any `json:"mentions"`
		} `json:"body"`
	}
	decode(t, call(t, http.MethodGet, webhookBase+"/_fake/received/auto-run", ""), &marks)
	for i, m := range marks {
		if !m.Body.Test || m.Body.Mentions == nil || len(m.Body.Mentions) != 0 {
			t.Errorf("event %d: test %v, mentions %v", i, m.Body.Test, m.Body.Mentions)
		}
	}
	t.Logf("events: %v, each test, signed, sequence 1..8", names)

	// The template mode: "create", "update", "open thread" once and "reply in thread".
	base := len(fakeRequests(t, webhookBase))
	steps = e.hookRun(t, chat)
	got = got[:0]
	for _, st := range steps {
		got = append(got, st.Name+"="+runRequests(st))
		for _, rq := range st.Requests {
			if rq.Request != nil && strings.Contains(fmt.Sprint(rq.Request.Headers)+fmt.Sprint(*rq.Request.Body)+
				fmt.Sprint(rq.ResponseBody), "chat-token-value") {
				t.Errorf("%s %s shows the Secret", st.Name, rq.Name)
			}
		}
	}
	if !slices.Equal(got, []string{"created=create:none", "new_alert=update:none,open_thread:none," +
		"reply_in_thread:none", "acknowledge=update:none", "reminder=reply_in_thread:none",
		"takeover=update:none,reply_in_thread:none", "snooze=update:none", "resolve=update:none",
		"unresolve=update:none"}) {
		t.Errorf("template steps %v", got)
	}
	create := steps[0].Requests[0]
	if create.Extracted["id"] != "m1" || header(create.destTestStep, "Authorization") != "Bearer [redacted]" ||
		!strings.HasSuffix(steps[1].Requests[0].Request.URL, "/chat/chat-run/messages/m1") ||
		steps[1].Requests[1].Extracted["thread"] != "t1" ||
		!strings.HasSuffix(steps[1].Requests[2].Request.URL, "/chat/chat-run/threads/t1/messages") {
		t.Errorf("create %+v, new alert %+v", create, steps[1].Requests)
	}
	var paths []string
	for _, rq := range fakeRequests(t, webhookBase)[base:] {
		paths = append(paths, rq.Method+" "+strings.TrimPrefix(rq.Path, "/chat/chat-run"))
	}
	if !slices.Equal(paths, []string{"POST /messages", "PUT /messages/m1", "POST /threads", "POST /threads/t1/messages",
		"PUT /messages/m1", "POST /threads/t1/messages", "PUT /messages/m1", "POST /threads/t1/messages",
		"PUT /messages/m1", "PUT /messages/m1", "PUT /messages/m1"}) {
		t.Errorf("chat requests %v", paths)
	}
	c := e.chat("chat-run")
	if len(c.Messages) != 1 || len(c.Edits) != 6 || len(c.Threads) != 1 || len(c.Threads[0].Messages) != 3 ||
		c.Messages[0].Body.Who != "" || c.Threads[0].Messages[0].Text != "alerts_added false" ||
		c.Threads[0].Messages[1].Text != "reminder false" || c.Threads[0].Messages[2].Text != "takeover false" {
		t.Errorf("chat %+v", c)
	}
	t.Logf("chat: %s, %d edits, thread %v", c.Messages[0].Text, len(c.Edits), c.Threads[0].Messages)

	// The mode both: the event of each step before its template request.
	base = len(fakeRequests(t, webhookBase))
	steps = e.hookRun(t, both)
	if runRequests(steps[0]) != "event:none,create:none" || runRequests(steps[1]) !=
		"event:none,update:none,reply_in_thread:none" {
		t.Errorf("both %s / %s", runRequests(steps[0]), runRequests(steps[1]))
	}
	paths = paths[:0]
	for _, rq := range fakeRequests(t, webhookBase)[base:] {
		paths = append(paths, rq.Method+" "+rq.Path)
	}
	if len(paths) < 5 || paths[0] != "POST /hook/both-run" || paths[1] != "POST /chat/both-run/messages" ||
		paths[2] != "POST /hook/both-run" || paths[3] != "PUT /chat/both-run/messages/m1" {
		t.Errorf("both requests %v", paths)
	}
	t.Logf("both: %v", paths[:5])

	// A template that fails to render stops the run with the template error.
	var run testRun
	decode(t, e.api.do(http.MethodPost, "/api/v1/destinations/"+failing+"/test-runs",
		`{"source":{"kind":"example"}}`), &run)
	var st testRunStep
	for range 2 {
		st = testRunStep{}
		decode(t, e.api.do(http.MethodPost, "/api/v1/destinations/"+failing+"/test-runs/"+run.ID+"/steps", ""), &st)
		if st.Name != "new_alert" || runRequests(st) != "update:template_error" || st.Requests[0].Error == nil ||
			!strings.Contains(*st.Requests[0].Error, "id is missing") {
			t.Errorf("a failing template %+v", st)
		}
	}
	t.Logf("a failing template: %s", *st.Requests[0].Error)

	afterCounters, afterInteractive := counters(t, r)
	if afterCounters != beforeCounters || afterInteractive <= beforeInteractive || untouched() != rows {
		t.Errorf("runs changed counters %q → %q, interactive %v → %v, rows %d → %d", beforeCounters, afterCounters,
			beforeInteractive, afterInteractive, rows, untouched())
	}
	t.Logf("interactive client requests %v → %v", beforeInteractive, afterInteractive)

	// The Request log keeps the requests as tests of their Destination, the Secret masked.
	records := e.waitRecords("the records of the chat run", "destination="+chat, 11)
	for _, x := range records {
		if x["check"] != "test" {
			t.Errorf("a record of a run %v", x)
		}
	}
	_, text := e.requestRecord(records[len(records)-1]["id"].(string))
	if strings.Contains(text, "chat-token-value") || !strings.Contains(text, "[redacted]") {
		t.Errorf("the record of create %s", text)
	}
	t.Logf("%d Request log records of the chat run, check test", len(records))
}
