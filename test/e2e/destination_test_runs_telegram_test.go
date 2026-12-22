// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

// telegramPetr is the Telegram user id of petr's Telegram account, which was never in the discussion group.
const telegramPetr = 7002

// sentText is the text of the request of a step of a Telegram run as it was sent.
func sentText(t *testing.T, r testRunRequest) string {
	t.Helper()
	if r.Request == nil || r.Request.Body == nil {
		t.Fatalf("no request %+v", r)
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(*r.Request.Body), &body); err != nil {
		t.Fatal(err)
	}
	return body.Text
}

// wouldOf is whom a step would mention, as name: reason.
func wouldOf(st testRunStep) []string {
	if st.Would == nil {
		return nil
	}
	out := []string{}
	for _, w := range st.Would.Entries {
		s := w.Name
		if w.Reason != nil {
			s += ": " + *w.Reason
		}
		out = append(out, s)
	}
	return out
}

// TestDestinationTestRunsTelegram is the Verification of S-232 for a Telegram Destination against `muster dev` and the
// fake Bot API: a run from the example posts one channel post marked as a test and then, step by step, its six edits
// and its three Thread replies as comments under the post's automatic copy in the discussion group, every request
// masked, the ninth call 404 (C-42.FR-2, FR-3); every Test message is Quiet and carries no Mention markup — no
// `tg://user` link — the names after "Would mention:" as plain text, the entry of a person without a Telegram Account
// link and the person whom the Destination check saw outside the discussion group saying why, and no warning of the
// Destination changes (FR-4, AC-4); no Alert Group, delivery, Thread reply or counter of attempts, Commands or Pages
// changes, only the interactive client's requests (FR-6); a step failed by a fault of the Bot API stops the run and
// the same step made again succeeds (FR-3); the example takes the language of the first Route by name that names the
// Destination, "🧪 Тестовое сообщение" once that Route is in Russian (FR-11).
func TestDestinationTestRunsTelegram(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := newTGD(t, h, r)
	person := func(name, login string) string {
		return e.api.json(http.MethodPost, "/api/v1/users", `{"name":"`+name+`","login":"`+login+
			`","role":"responder"}`, http.StatusCreated)["user"].(map[string]any)["id"].(string)
	}
	olga, petr := person("Olga", "olga"), person("Petr", "petr")
	// petr links his Telegram account; olga links none.
	h.exec(t, `INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id, external_id, username,
		created_at) SELECT 1, 'AK0000000000P7', u.id, 'telegram', c.id, '`+strconv.Itoa(telegramPetr)+`', 'petrtg',
		now() FROM users u, connections c WHERE u.public_id = '`+petr+`' AND c.public_id = '`+e.conn+`'`)
	created := e.api.json(http.MethodPost, "/api/v1/destinations", fmt.Sprintf(`{"type":"telegram",
		"name":"tg-alerts","connection_id":%q,"channel_id":"@%s","limiter":{"limit":200,"per_seconds":1},
		"mention_entries":[{"target":{"kind":"user","user_id":%q},"events":["new_alert_group"]},
		{"target":{"kind":"user","user_id":%q},"events":["new_alert_group","new_alerts"]}]}`, e.conn,
		faketelegram.ChannelUsername, olga, petr), http.StatusCreated)
	dest := created["destination"].(map[string]any)["id"].(string)
	// The Team devops names the Destination and has petr; the Destination check sees him outside the discussion group.
	team := e.api.json(http.MethodPost, "/api/v1/teams", `{"name":"devops","slug":"devops","own_working_hours":false}`,
		http.StatusCreated)["id"].(string)
	e.api.json(http.MethodPost, "/api/v1/teams/"+team+"/users", `{"user_id":"`+petr+`"}`, http.StatusCreated)
	a := e.api.do(http.MethodGet, "/api/v1/teams/"+team, "")
	if b := e.api.do(http.MethodPut, "/api/v1/teams/"+team, `{"name":"devops","slug":"devops",
		"own_working_hours":false,"destination_entries":[{"destination_id":"`+dest+`"}]}`, "If-Match",
		a.header.Get("ETag")); b.status != http.StatusOK {
		t.Fatalf("save the team = %d %s", b.status, b.body)
	}
	if c := e.api.json(http.MethodPost, "/api/v1/destinations/"+dest+"/checks", "", http.StatusOK); c["ok"] != true {
		t.Fatalf("check = %v", c)
	}
	if n := h.count(t, `SELECT count(*) FROM destinations WHERE public_id = '`+dest+`'
		AND cardinality(telegram_absent_user_ids) = 1`); n != 1 {
		t.Fatalf("petr is not seen outside the discussion group: %d", n)
	}
	billing := e.route("Billing", "billing", []string{dest}, func(p map[string]any) { p["language"] = "en" })
	e.route("Infrastructure", "infra", []string{dest}, func(p map[string]any) { p["language"] = "ru" })
	base := "/api/v1/destinations/" + dest + "/test-runs"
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
	a = e.api.do(http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"warning"}`)
	decode(t, a, &run)
	if a.status != http.StatusCreated || len(run.Steps) != 1 || run.NextStep != "new_alert" {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	first := run.Steps[0]
	text := sentText(t, first.Requests[0])
	if got := wouldOf(first); first.Name != "created" || !slices.Equal(got, []string{"olga: no_account_link",
		"petrtg"}) || !strings.HasSuffix(first.Requests[0].Request.URL, "/bot[redacted]/sendMessage") ||
		strings.Contains(*first.Requests[0].Request.Body+*first.Requests[0].ResponseBody,
			devmode.TelegramConnectionBotToken) {
		t.Errorf("first step %+v, would mention %v", first, got)
	}
	if !strings.HasPrefix(text, "🧪 Test message\n<b>") || !strings.Contains(text, "\nWould mention: petrtg\n") ||
		strings.Contains(text, "tg://") {
		t.Errorf("the test message %q", text)
	}
	t.Logf("created: %s", strings.Join(strings.SplitN(text, "\n", 4)[:3], " / "))
	posts := e.messages(faketelegram.ChannelID)
	if len(posts) != 1 || !posts[0].DisableNotification {
		t.Fatalf("channel posts %+v", posts)
	}
	post := posts[0].ID
	// A fault of the Bot API fails the step new_alert: the run stops; the same call makes it again.
	e.fake(http.MethodPost, e.ftg+"/faults", `{"path":"/bot*/editMessageText","status":500,"times":1}`)
	var step testRunStep
	a = e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", "")
	decode(t, a, &step)
	if a.status != http.StatusCreated || step.Name != "new_alert" || len(step.Requests) != 1 ||
		step.Requests[0].ErrorClass != "transient" {
		t.Errorf("failed step = %d %s", a.status, a.body)
	}
	want := []string{"new_alert", "acknowledge", "reminder", "takeover", "snooze", "resolve", "unresolve"}
	var made []testRunStep
	for _, name := range want {
		a := e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", "")
		decode(t, a, &step)
		ok := a.status == http.StatusCreated && step.Name == name && len(step.Requests) > 0
		var names []string
		for _, rq := range step.Requests {
			ok = ok && rq.ErrorClass == "none" && rq.ResponseStatus != nil && *rq.ResponseStatus == http.StatusOK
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
	// New Alert would mention petr in its Thread reply, a comment in the discussion group he is not in.
	if got := wouldOf(made[0]); !slices.Equal(got, []string{"petrtg: not_in_discussion_group"}) {
		t.Errorf("new alert would mention %v", got)
	}
	if got := wouldOf(made[2]); len(got) != 1 || !strings.HasSuffix(got[0], ": no_account_link") {
		t.Errorf("reminder would mention %v", got)
	}
	// The channel post after each step as the fake holds it, and the replies under its copy, in order.
	ch := e.messages(faketelegram.ChannelID)
	if len(ch) != 1 || len(ch[0].Edits) != 6 {
		t.Fatalf("channel %+v", ch)
	}
	var states []string
	for _, ed := range ch[0].Edits {
		head := strings.SplitN(ed.Text, "\n", 3)[1]
		states = append(states, head[strings.LastIndex(head, "— ")+len("— "):])
	}
	if !slices.Equal(states, []string{"🔴 Firing", "🟠 Acknowledged", "🟠 Acknowledged", "⚪ Snoozed", "🟢 Resolved",
		"🔴 Firing"}) {
		t.Errorf("edits %q", states)
	}
	cp := e.copyOf(post)
	if cp == nil {
		t.Fatal("no copy of the post")
	}
	var replies []string
	for _, m := range e.botReplies() {
		if replyTo(m) != cp.ID || !m.DisableNotification {
			t.Errorf("reply %d under %d, quiet %v", m.ID, replyTo(m), m.DisableNotification)
		}
		replies = append(replies, strings.ReplaceAll(m.Text, "\n", " / "))
	}
	if len(replies) != 3 || !strings.HasPrefix(replies[0], "🧪 Test message / New alerts (1):") ||
		!strings.Contains(replies[1], "Reminder:") || !strings.Contains(replies[2], "Example person took over") {
		t.Errorf("replies %q", replies)
	}
	t.Logf("edits: %q", states)
	t.Logf("replies: %q", replies)
	for _, m := range append(e.messages(faketelegram.ChannelID), e.botReplies()...) {
		texts := []string{m.Text}
		for _, ed := range m.Edits {
			texts = append(texts, ed.Text)
		}
		for _, s := range texts {
			if strings.Contains(s, "tg://") || strings.Count(s, "@") != strings.Count(s, "@"+zeroWidth) {
				t.Errorf("Mention markup in %q", s)
			}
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
	if n := h.count(t, `SELECT count(*) FROM audit_log WHERE action = 'destination.tested' AND details ->> 'run' = '`+
		run.ID+`'`); n != 9 {
		t.Errorf("%d destination.tested entries of the run, want 9 (eight steps and the failed one)", n)
	}

	// C-42.FR-11: the example takes the language of the first Route, by name, that names the Destination.
	if a := e.api.do(http.MethodDelete, "/api/v1/routes/"+billing, ""); a.status != http.StatusNoContent {
		t.Fatalf("delete Billing = %d %s", a.status, a.body)
	}
	var ru testRun
	decode(t, e.api.do(http.MethodPost, base, `{"source":{"kind":"example"}}`), &ru)
	if text := sentText(t, ru.Steps[0].Requests[0]); !strings.HasPrefix(text, "🧪 Тестовое сообщение\n") ||
		!strings.Contains(text, "Упомянуло бы: petrtg") {
		t.Errorf("without Billing %q", text)
	}
	decode(t, e.api.do(http.MethodPost, base+"/"+ru.ID+"/steps", ""), &step)
	if replies := e.botReplies(); step.Name != "new_alert" || len(replies) != 4 ||
		!strings.HasPrefix(replies[3].Text, "🧪 Тестовое сообщение\n") {
		t.Errorf("the russian reply %s %+v", step.Name, replies)
	}
	t.Logf("without Billing: %s", strings.SplitN(sentText(t, ru.Steps[0].Requests[0]), "\n", 2)[0])
}

// Two Destinations of one chat have their own limiters. Only the first test
// reaches Telegram. A second test observes the shared chat hold before HTTP
// and must leave no destination.tested entry (C-42.FR-10).
func TestDestinationTestRunsTelegramSharedHold(t *testing.T) {
	h := Start(t, DevProcess)
	e := newTGD(t, h, h.Replicas[0])
	create := func(name string) string {
		t.Helper()
		var created struct {
			Destination struct {
				ID string `json:"id"`
			} `json:"destination"`
		}
		a := e.create(name, "@muster_alerts", 100)
		if a.status != http.StatusCreated {
			t.Fatalf("create %s: HTTP %d", name, a.status)
		}
		decode(t, a, &created)
		return created.Destination.ID
	}
	first, second := create("first"), create("second")
	run := func(dest string, expected int64) {
		t.Helper()
		var r testRun
		a := e.api.do(http.MethodPost, "/api/v1/destinations/"+dest+"/test-runs", `{"source":{"kind":"example"}}`)
		decode(t, a, &r)
		if a.status != http.StatusCreated || len(r.Steps) != 1 || len(r.Steps[0].Requests) != 1 {
			t.Fatalf("create test run: HTTP %d, %d steps", a.status, len(r.Steps))
		}
		req := r.Steps[0].Requests[0]
		if req.ErrorClass != "retry_after" || expected == 1 && (req.ResponseStatus == nil || *req.ResponseStatus != 429) ||
			expected == 0 && req.ResponseStatus != nil {
			t.Fatalf("unexpected status of the test request for %s: %s", dest, req.ErrorClass)
		}
		if n := h.count(t, `SELECT count(*) FROM audit_log WHERE action='destination.tested' AND details ->> 'run'='`+r.ID+`'`); n != expected {
			t.Fatalf("%d destination.tested entries, want %d", n, expected)
		}
	}
	e.fake(http.MethodPost, e.ftg+"/faults", `{"path":"/bot*/sendMessage","status":429,"times":1,"retry_after_seconds":60}`)
	run(first, 1)
	run(second, 0)
	var sends int
	for _, r := range e.requests() {
		if strings.HasSuffix(r.Path, "/sendMessage") {
			sends++
		}
	}
	if sends != 1 {
		t.Fatalf("two tests sent %d requests to the held chat", sends)
	}
}
