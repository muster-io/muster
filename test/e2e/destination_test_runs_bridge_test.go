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

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
)

// stepOf is the step a call answered, decoded afresh: decoding into an earlier step would keep the members a request
// of the new one leaves out, such as the request of one that was not sent.
func stepOf(t *testing.T, a answer) testRunStep {
	t.Helper()
	var st testRunStep
	decode(t, a, &st)
	return st
}

// runRequests are the names and classes of the requests of a step.
func runRequests(st testRunStep) string {
	var s []string
	for _, rq := range st.Requests {
		s = append(s, rq.Name+":"+rq.ErrorClass)
	}
	return strings.Join(s, ",")
}

// TestDestinationTestRunsBridge is the Verification of S-233 for a Bridge Destination against `muster dev` and the fake
// bridge: a run from the example posts one Root message of the kind test, Quiet and without Mentions, marked "🧪 Test
// message" first in its body and its layout's notices, with the layout's order, then, step by step, its six edits — the
// whole envelope, the mark first — and its three Thread replies under the thread_ref the bridge returned, each request
// with the token masked and the answer, the ninth call 404 (C-42.FR-2, FR-3); the names stand after "Would mention:" as
// plain text — a person without an Account link and a mention of everyone that the bridge's info does not declare
// saying why — no request carries a Mention and no warning of the Destination changes (FR-4, AC-4); no Alert Group,
// delivery, Thread reply, webhook event or counter of attempts, Commands or Pages changes, only the interactive
// client's requests (FR-6); rate_limited with a Retry-After is the step's retry_after and the same step made again
// succeeds (FR-3); past an edit window of 300 s on the development clock a step that changes the status posts the Root
// message again with the pointer reply under the old one (C-22.FR-9); the example takes the language of the first Route
// by name that names the Destination (FR-11).
func TestDestinationTestRunsBridge(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := newBRD(t, h, r)
	check := func() {
		t.Helper()
		if c := e.api.json(http.MethodPost, "/api/v1/connections/"+e.conn+"/checks", "", http.StatusOK); c["ok"] !=
			true {
			t.Fatalf("the check of the bridge: %v", c)
		}
	}
	var caps map[string]any
	b, _ := json.Marshal(fakebridge.DefaultConfig().Capabilities)
	if err := json.Unmarshal(b, &caps); err != nil {
		t.Fatal(err)
	}
	caps["group_mentions"], caps["everyone_mentions"] = true, []string{"here"}
	declared, _ := json.Marshal(caps)
	e.configure(`{"capabilities":` + string(declared) + `}`)
	check()
	olga := e.api.json(http.MethodPost, "/api/v1/users", `{"name":"Olga","login":"olga","role":"responder"}`,
		http.StatusCreated)["user"].(map[string]any)["id"].(string)
	created := e.api.json(http.MethodPost, "/api/v1/destinations", fmt.Sprintf(`{"type":"bridge",
		"name":"bridge-alerts","connection_id":%q,"channel_id":%q,"limiter":{"limit":200,"per_seconds":1},
		"mention_entries":[{"target":{"kind":"group","group":"ops"},"events":["new_alert_group","new_alerts"]},
		{"target":{"kind":"user","user_id":%q},"events":["new_alert_group"]},
		{"target":{"kind":"everyone","everyone":"here"},"events":["new_alert_group"]}]}`, e.conn,
		fakebridge.ChannelAlerts, olga), http.StatusCreated)
	dest := created["destination"].(map[string]any)["id"].(string)
	// The bridge no longer declares here: its entry is a target the Connection cannot mention now.
	caps["everyone_mentions"] = []string{}
	declared, _ = json.Marshal(caps)
	e.configure(`{"capabilities":` + string(declared) + `}`)
	check()
	billing := e.route("Billing", "billing", []string{dest}, func(p map[string]any) { p["language"] = "en" })
	e.route("Infrastructure", "infra", []string{dest}, func(p map[string]any) { p["language"] = "ru" })
	base := "/api/v1/destinations/" + dest + "/test-runs"
	tests := func() []fakebridge.Message { return e.testMessages() }
	warnings := func() string {
		w, ok := e.api.json(http.MethodGet, "/api/v1/destinations/"+dest, "", http.StatusOK)["mention_warnings"]
		if !ok {
			t.Fatal("no mention_warnings")
		}
		return fmt.Sprint(w)
	}
	untouched := func() int64 {
		return h.count(t, `SELECT (SELECT count(*) FROM alert_groups) + (SELECT count(*) FROM timeline_entries)
			+ (SELECT count(*) FROM deliveries) + (SELECT count(*) FROM thread_replies)
			+ (SELECT count(*) FROM webhook_events) + (SELECT count(*) FROM delivery_events)`)
	}
	beforeWarnings := warnings()
	beforeCounters, beforeInteractive := counters(t, r)
	rows := untouched()

	// C-42.FR-2, FR-3, FR-4, AC-4: the run, step by step.
	var run testRun
	a := e.api.do(http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"critical"}`)
	decode(t, a, &run)
	if a.status != http.StatusCreated || len(run.Steps) != 1 || run.NextStep != "new_alert" {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	first := run.Steps[0]
	rq := first.Requests[0]
	if got := wouldOf(first); first.Name != "created" || runRequests(first) != "message:none" ||
		!slices.Equal(got, []string{"ops", "olga: no_account_link", "here: mention_unavailable"}) ||
		!strings.HasSuffix(rq.Request.URL, "/v1/messages") || header(rq.destTestStep, "Authorization") !=
		"Bearer [redacted]" || strings.Contains(*rq.Request.Body+*rq.ResponseBody, fakebridge.Token) {
		t.Errorf("first step %+v, would mention %v", first, got)
	}
	want := map[string]string{"new_alert": "update:none,reply_in_thread:none", "acknowledge": "update:none",
		"reminder": "reply_in_thread:none", "takeover": "update:none,reply_in_thread:none", "snooze": "update:none",
		"resolve": "update:none", "unresolve": "update:none"}
	var step testRunStep
	for _, name := range []string{"new_alert", "acknowledge", "reminder", "takeover", "snooze", "resolve", "unresolve"} {
		a := e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", "")
		step = stepOf(t, a)
		ok := a.status == http.StatusCreated && step.Name == name && runRequests(step) == want[name]
		for _, rq := range step.Requests {
			ok = ok && rq.Request != nil && header(rq.destTestStep, "Authorization") == "Bearer [redacted]" &&
				!strings.Contains(*rq.Request.Body+*rq.ResponseBody, fakebridge.Token)
		}
		if !ok {
			t.Fatalf("%s = %d %s", name, a.status, a.body)
		}
		t.Logf("%s %s %d", step.Name, runRequests(step), *step.Requests[0].ResponseStatus)
	}
	if a := e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", ""); a.status != http.StatusNotFound {
		t.Errorf("a ninth step = %d %s", a.status, a.body)
	}
	msgs := tests()
	if len(msgs) != 1 {
		t.Fatalf("test messages %+v", msgs)
	}
	root := msgs[0]
	in := root.Envelope
	if in.Notify || len(in.Mentions) != 0 || in.ChannelId != fakebridge.ChannelAlerts ||
		!strings.HasPrefix(in.Body, "🧪 Test message\n\nWould mention: ops\n\n") || in.Layout == nil ||
		len(in.Layout.Notices) < 2 || in.Layout.Notices[0] != "🧪 Test message" ||
		in.Layout.Notices[1] != "Would mention: ops" || in.Layout.Order == nil || len(*in.Layout.Order) != 4 {
		t.Errorf("the root message %+v", in)
	}
	t.Logf("root: kind %s, notices %q, order %v", in.Kind, in.Layout.Notices, *in.Layout.Order)
	var statuses []string
	for _, ed := range root.Edits {
		statuses = append(statuses, string(ed.Status))
		if ed.Layout == nil || ed.Layout.Notices[0] != "🧪 Test message" || ed.Layout.Order == nil ||
			!strings.HasPrefix(ed.Body, "🧪 Test message\n\n") || strings.Contains(ed.Body, "Would mention") {
			t.Errorf("edit %+v", ed)
		}
	}
	if !slices.Equal(statuses, []string{"firing", "acknowledged", "acknowledged", "snoozed", "resolved", "firing"}) {
		t.Errorf("edits %v", statuses)
	}
	var refs []string
	for _, rp := range root.Replies {
		ref := "null"
		if rp.SentThreadRef != nil {
			ref = *rp.SentThreadRef
		}
		refs = append(refs, ref)
		if rp.Input.Notify || len(rp.Input.Mentions) != 0 || !strings.HasPrefix(rp.Input.Body, "🧪 Test message\n\n") {
			t.Errorf("reply %+v", rp.Input)
		}
	}
	if len(refs) != 3 || refs[0] != "null" || refs[1] != "t-"+root.ID || refs[2] != "t-"+root.ID ||
		!strings.Contains(root.Replies[0].Input.Body, "Would mention: ops") ||
		!strings.Contains(root.Replies[2].Input.Body, "Example person") {
		t.Errorf("replies %v %+v", refs, root.Replies)
	}
	t.Logf("edits %v, replies under %v", statuses, refs)
	for _, rq := range fakeRequests(t, h.Fakes.Bridge) {
		if strings.Contains(rq.Body, "muster-mention:") {
			t.Errorf("a Mention marker in %s %s", rq.Path, rq.Body)
		}
	}
	afterCounters, afterInteractive := counters(t, r)
	if afterCounters != beforeCounters || afterInteractive <= beforeInteractive || untouched() != rows ||
		warnings() != beforeWarnings {
		t.Errorf("a run changed counters %q → %q, interactive %v → %v, rows %d → %d, warnings %s → %s",
			beforeCounters, afterCounters, beforeInteractive, afterInteractive, rows, untouched(), beforeWarnings,
			warnings())
	}
	t.Logf("interactive client requests %v → %v, mention warnings %s", beforeInteractive, afterInteractive,
		beforeWarnings)

	// C-42.FR-3: the bridge answers rate_limited once: the step is retry_after, and the same step made again succeeds.
	var again testRun
	decode(t, e.api.do(http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"warning"}`), &again)
	id := tests()[1].ID
	body, _ := json.Marshal(map[string]any{"status": 429, "class": "rate_limited", "detail": "Slow down."})
	e.bridgeFault(fakeserver.Fault{Path: "/v1/messages/" + id, Status: http.StatusTooManyRequests,
		RetryAfterSeconds: 1, ContentType: "application/problem+json", Body: string(body), Times: 1})
	a = e.api.do(http.MethodPost, base+"/"+again.ID+"/steps", "")
	step = stepOf(t, a)
	if step.Name != "new_alert" || runRequests(step) != "update:retry_after" ||
		!strings.Contains(*step.Requests[0].ResponseBody, "rate_limited") {
		t.Errorf("rate_limited = %d %s", a.status, a.body)
	}
	a = e.api.do(http.MethodPost, base+"/"+again.ID+"/steps", "")
	step = stepOf(t, a)
	if step.Name != "new_alert" || runRequests(step) != "update:none,reply_in_thread:none" {
		t.Errorf("tried again = %d %s", a.status, a.body)
	}
	t.Logf("rate_limited, then %s", runRequests(step))

	// C-22.FR-9: past an edit window of 300 s, less its minute, a new status posts the Root message again.
	e.configure(`{"limits":{"max_body_length":4000,"edit_max_age_seconds":300}}`)
	check()
	var windowed testRun
	decode(t, e.api.do(http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"warning"}`), &windowed)
	advance(t, r, 240)
	a = e.api.do(http.MethodPost, base+"/"+windowed.ID+"/steps", "")
	step = stepOf(t, a)
	if runRequests(step) != "update:none,reply_in_thread:none" || step.Requests[0].Request != nil ||
		step.Requests[0].Error == nil || !strings.Contains(*step.Requests[0].Error, "edit window") {
		t.Errorf("the same status past the window = %d %s", a.status, a.body)
	}
	a = e.api.do(http.MethodPost, base+"/"+windowed.ID+"/steps", "")
	step = stepOf(t, a)
	if runRequests(step) != "message:none,pointer_reply:none" {
		t.Errorf("a new status past the window = %d %s", a.status, a.body)
	}
	msgs = tests()
	old, posted := msgs[2], msgs[3]
	pointer := old.Replies[len(old.Replies)-1].Input.Body
	if posted.Envelope.Status != gen.StatusAcknowledged || posted.Envelope.Notify || len(old.Edits) != 0 ||
		!strings.Contains(pointer, "This message is no longer updated. The current one: "+posted.URL) {
		t.Errorf("posted again %+v, pointer %q", posted.Envelope, pointer)
	}
	t.Logf("pointer under %s: %q", old.ID, pointer)
	e.configure(`{"limits":{"max_body_length":4000,"edit_max_age_seconds":null}}`)
	check()

	// C-42.FR-11: the example takes the language of the first Route, by name, that names the Destination.
	if a := e.api.do(http.MethodDelete, "/api/v1/routes/"+billing, ""); a.status != http.StatusNoContent {
		t.Fatalf("delete Billing = %d %s", a.status, a.body)
	}
	decode(t, e.api.do(http.MethodPost, base, `{"source":{"kind":"example"}}`), &run)
	ru := tests()[len(tests())-1].Envelope
	if !strings.HasPrefix(ru.Body, "🧪 Тестовое сообщение\n\nУпомянуло бы: ops") || ru.Layout == nil ||
		ru.Layout.Notices[0] != "🧪 Тестовое сообщение" || ru.Layout.Notices[1] != "Упомянуло бы: ops" {
		t.Errorf("without Billing %q %+v", ru.Body, ru.Layout)
	}
	t.Logf("without Billing: %q", ru.Layout.Notices[:2])
}
