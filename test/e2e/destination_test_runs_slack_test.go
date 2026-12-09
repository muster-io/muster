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

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
)

// slackColour is the colour of the one attachment of a message's blocks as sent, empty without one.
func slackColour(raw json.RawMessage) string {
	var atts []struct {
		Color string `json:"color"`
	}
	if json.Unmarshal(raw, &atts) != nil || len(atts) != 1 {
		return ""
	}
	return atts[0].Color
}

// TestDestinationTestRunsSlack is the Verification of S-232 for a Slack Destination against `muster dev` and the fake
// Slack server: a run from the example posts one Root message marked as a test with chat.postMessage, as blocks with
// one attachment in the colour of its status, then, step by step, its six edits with chat.update and its three Thread
// replies with its `thread_ts`, the bot token masked in every request, the ninth call 404 (C-42.FR-2, FR-3); no request
// carries a Mention — no `<@…>`, `<!subteam^…>` or `<!here>` — the names after "Would mention:" as plain text, a person
// without a Slack Account link and a user group the Connection cannot read without usergroups:read saying why, and no
// warning of the Destination changes (FR-4, AC-4); no Alert Group, delivery, Thread reply or counter of attempts,
// Commands or Pages changes, only the interactive client's requests (FR-6); ratelimited, answered 429 with
// Retry-After, is the step's retry_after, as in delivery, and the same step made again succeeds (FR-3); the example
// takes the language of the first Route by name that names the Destination (FR-11).
func TestDestinationTestRunsSlack(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := newMM(t, h, r)
	var conn string
	for _, item := range e.api.json(http.MethodGet, "/api/v1/connections?type=slack", "", http.StatusOK)["items"].([]any) {
		if c := item.(map[string]any); c["name"] == devmode.SlackConnectionName {
			conn = c["id"].(string)
		}
	}
	if conn == "" {
		t.Fatal("no demo Slack Connection")
	}
	fsl := h.Fakes.Slack + "/_fake"
	t.Cleanup(func() { restore(t, http.MethodPut, fsl+"/config", `{"scopes":{"a":null}}`) })
	const withGroups = `{"scopes":{"a":"chat:write,channels:read,groups:read,im:write,users:read,users:read.email,` +
		`usergroups:read"}}`
	e.fake(http.MethodPut, fsl+"/config", withGroups)
	e.api.json(http.MethodPost, "/api/v1/connections/"+conn+"/checks", "", http.StatusOK)
	olga := e.api.json(http.MethodPost, "/api/v1/users", `{"name":"Olga","login":"olga","role":"responder"}`,
		http.StatusCreated)["user"].(map[string]any)["id"].(string)
	created := e.api.json(http.MethodPost, "/api/v1/destinations", fmt.Sprintf(`{"type":"slack",
		"name":"slack-alerts","connection_id":%q,"channel_id":%q,"limiter":{"limit":200,"per_seconds":1},
		"mention_entries":[{"target":{"kind":"group","group":"payments-team","group_id":%q},"events":["new_alert_group"]},
		{"target":{"kind":"user","user_id":%q},"events":["new_alert_group"]},
		{"target":{"kind":"everyone","everyone":"here"},"events":["new_alert_group","new_alerts"]}]}`, conn,
		fakeslack.ChannelAlerts, fakeslack.UserGroupPayments, olga), http.StatusCreated)
	dest := created["destination"].(map[string]any)["id"].(string)
	// The app loses usergroups:read: the user group is a target the Connection cannot mention now.
	e.fake(http.MethodPut, fsl+"/config", `{"scopes":{"a":null}}`)
	e.api.json(http.MethodPost, "/api/v1/connections/"+conn+"/checks", "", http.StatusOK)
	billing := e.route("Billing", "billing", []string{dest}, func(p map[string]any) { p["language"] = "en" })
	e.route("Infrastructure", "infra", []string{dest}, func(p map[string]any) { p["language"] = "ru" })
	base := "/api/v1/destinations/" + dest + "/test-runs"
	messages := func() []fakeslack.Message {
		var out []fakeslack.Message
		decode(t, call(t, http.MethodGet, fsl+"/messages?app="+fakeslack.AppA+"&channel="+fakeslack.ChannelAlerts, ""),
			&out)
		return out
	}
	methods := func() []string {
		var out []string
		for _, rq := range fakeRequests(t, h.Fakes.Slack) {
			if m, ok := strings.CutPrefix(rq.Path, "/api/chat."); ok {
				out = append(out, "chat."+m)
			}
		}
		return out
	}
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
	before := len(methods())

	// C-42.FR-2, FR-3, FR-4, AC-4: the run, step by step.
	var run testRun
	a := e.api.do(http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"warning"}`)
	decode(t, a, &run)
	if a.status != http.StatusCreated || len(run.Steps) != 1 || run.NextStep != "new_alert" {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	first := run.Steps[0]
	rq := first.Requests[0]
	auth := rq.Request.Headers[0]
	if got := wouldOf(first); first.Name != "created" || !slices.Equal(got, []string{
		"payments-team: mention_unavailable", "olga: no_account_link", "here"}) ||
		!strings.HasSuffix(rq.Request.URL, "/chat.postMessage") || auth.Name != "Authorization" ||
		auth.Value != "Bearer [redacted]" ||
		strings.Contains(*rq.Request.Body+*rq.ResponseBody, devmode.SlackConnectionBotToken) {
		t.Errorf("first step %+v, would mention %v", first, got)
	}
	var sent struct {
		Text   string `json:"text"`
		Blocks []struct {
			Text struct {
				Text string `json:"text"`
			} `json:"text"`
		} `json:"blocks"`
		Attachments []struct {
			Color string `json:"color"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(*rq.Request.Body), &sent); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sent.Text, "🧪 Test message · 🔴 #1 ") || !strings.HasSuffix(sent.Text, " Would mention: here") ||
		len(sent.Blocks) != 1 || !strings.HasSuffix(sent.Blocks[0].Text.Text, "\nWould mention: here") ||
		len(sent.Attachments) != 1 || sent.Attachments[0].Color != "#d32f2f" {
		t.Errorf("the test message %s", *rq.Request.Body)
	}
	t.Logf("created: %s", sent.Text)
	want := []string{"new_alert", "acknowledge", "reminder", "takeover", "snooze", "resolve", "unresolve"}
	var made []testRunStep
	var step testRunStep
	for _, name := range want {
		a := e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", "")
		decode(t, a, &step)
		ok := a.status == http.StatusCreated && step.Name == name && len(step.Requests) > 0
		var names []string
		for _, rq := range step.Requests {
			ok = ok && rq.ErrorClass == "none" && rq.ResponseStatus != nil && *rq.ResponseStatus == http.StatusOK &&
				!strings.Contains(*rq.Request.Body, devmode.SlackConnectionBotToken)
			names = append(names, rq.Name)
		}
		if !ok {
			t.Fatalf("%s = %d %s", name, a.status, a.body)
		}
		made = append(made, step)
		t.Logf("%s %s %d", step.Name, strings.Join(names, "+"), *step.Requests[0].ResponseStatus)
	}
	if a := e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", ""); a.status != http.StatusNotFound {
		t.Errorf("a ninth step = %d %s", a.status, a.body)
	}
	if got := wouldOf(made[0]); !slices.Equal(got, []string{"here"}) {
		t.Errorf("new alert would mention %v", got)
	}
	if got := methods()[before:]; !slices.Equal(got, []string{"chat.postMessage", "chat.update",
		"chat.postMessage", "chat.update", "chat.postMessage", "chat.update", "chat.postMessage", "chat.update",
		"chat.update", "chat.update"}) {
		t.Errorf("requests %v", got)
	}
	msgs := messages()
	if len(msgs) != 1 || len(msgs[0].Edits) != 6 || len(msgs[0].Replies) != 3 {
		t.Fatalf("messages %+v", msgs)
	}
	root := msgs[0]
	var colours []string
	for _, ed := range root.Edits {
		colours = append(colours, slackColour(ed.Attachments))
	}
	if !slices.Equal(colours, []string{"#d32f2f", "#f57c00", "#f57c00", "#9e9e9e", "#388e3c", "#d32f2f"}) {
		t.Errorf("colours of the edits %v", colours)
	}
	var replies []string
	for _, rp := range root.Replies {
		if rp.ThreadTS != root.TS || rp.ReplyBroadcast {
			t.Errorf("reply %+v", rp)
		}
		replies = append(replies, strings.ReplaceAll(rp.Text, "\n", " / "))
	}
	if !strings.HasPrefix(replies[0], "🧪 Test message") || !strings.Contains(root.Replies[1].Text+
		string(root.Replies[1].Blocks), "still_on_it") || !strings.Contains(string(root.Replies[2].Blocks),
		"Example person took over") {
		t.Errorf("replies %q", replies)
	}
	t.Logf("edit colours: %v", colours)
	t.Logf("replies: %q", replies)
	all := []string{root.Text, string(root.Blocks), string(root.Attachments)}
	for _, ed := range root.Edits {
		all = append(all, ed.Text, string(ed.Blocks), string(ed.Attachments))
	}
	for _, rp := range root.Replies {
		all = append(all, rp.Text, string(rp.Blocks))
	}
	for _, rq := range fakeRequests(t, h.Fakes.Slack) {
		if strings.HasPrefix(rq.Path, "/api/chat.") {
			all = append(all, rq.Body)
		}
	}
	for _, s := range all {
		if strings.Contains(s, "<@") || strings.Contains(s, "<!") {
			t.Errorf("Mention markup in %s", s)
		}
	}
	afterCounters, afterInteractive := counters(t, r)
	if afterCounters != beforeCounters || afterInteractive <= beforeInteractive || untouched() != rows ||
		warnings() != beforeWarnings {
		t.Errorf("a run changed counters %q → %q, interactive %v → %v, rows %d → %d, warnings %s → %s",
			beforeCounters, afterCounters, beforeInteractive, afterInteractive, rows, untouched(), beforeWarnings,
			warnings())
	}
	t.Logf("interactive client requests %v → %v", beforeInteractive, afterInteractive)

	// C-42.FR-3: Slack answers ratelimited once: the step's class is delivery's, and the same step made again succeeds.
	var again testRun
	decode(t, e.api.do(http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"warning"}`), &again)
	body, _ := json.Marshal(map[string]any{"ok": false, "error": "ratelimited"})
	fakeFault(t, h.Fakes.Slack, fakeserver.Fault{Path: "/api/chat.update", Status: http.StatusTooManyRequests,
		RetryAfterSeconds: 1, ContentType: "application/json", Body: string(body), Times: 1})
	a = e.api.do(http.MethodPost, base+"/"+again.ID+"/steps", "")
	decode(t, a, &step)
	if step.Name != "new_alert" || len(step.Requests) != 1 || step.Requests[0].ErrorClass != "retry_after" ||
		!strings.Contains(*step.Requests[0].ResponseBody, "ratelimited") {
		t.Errorf("ratelimited = %d %s", a.status, a.body)
	}
	t.Logf("ratelimited: %s %s", step.Requests[0].Name, step.Requests[0].ErrorClass)
	a = e.api.do(http.MethodPost, base+"/"+again.ID+"/steps", "")
	decode(t, a, &step)
	if step.Name != "new_alert" || len(step.Requests) != 2 || step.Requests[0].ErrorClass != "none" ||
		step.Requests[1].ErrorClass != "none" {
		t.Errorf("tried again = %d %s", a.status, a.body)
	}

	// C-42.FR-11: the example takes the language of the first Route, by name, that names the Destination.
	if a := e.api.do(http.MethodDelete, "/api/v1/routes/"+billing, ""); a.status != http.StatusNoContent {
		t.Fatalf("delete Billing = %d %s", a.status, a.body)
	}
	var ru testRun
	decode(t, e.api.do(http.MethodPost, base, `{"source":{"kind":"example"}}`), &ru)
	if err := json.Unmarshal([]byte(*ru.Steps[0].Requests[0].Request.Body), &sent); err != nil ||
		!strings.HasPrefix(sent.Text, "🧪 Тестовое сообщение · ") || !strings.HasSuffix(sent.Text, "Упомянуло бы: here") {
		t.Errorf("without Billing %q %v", sent.Text, err)
	}
	t.Logf("without Billing: %s", sent.Text)
}
