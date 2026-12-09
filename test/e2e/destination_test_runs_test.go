// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
)

// testRunRequest is a request of a step as the API answers it, with the start of its answer.
type testRunRequest struct {
	destTestStep
	ResponseBody *string `json:"response_body"`
}

// testRunStep is a step of a step-by-step test as the API answers it.
type testRunStep struct {
	Name     string           `json:"name"`
	Requests []testRunRequest `json:"requests"`
	Would    *struct {
		Entries []struct {
			Kind   string  `json:"kind"`
			Name   string  `json:"name"`
			Reason *string `json:"reason"`
		} `json:"entries"`
	} `json:"would_mention"`
	Buttons []struct {
		Message string `json:"message"`
		Command string `json:"command"`
		Label   string `json:"label"`
	} `json:"buttons"`
}

// testRun is a step-by-step test as the API answers it.
type testRun struct {
	ID       string        `json:"id"`
	Steps    []testRunStep `json:"steps"`
	NextStep string        `json:"next_step"`
	Presses  []any         `json:"presses"`
}

// runAdmin is an Admin of their own: a User with a password, signed in, with a Personal access token.
func runAdmin(e *mm, name, login string) patClient {
	e.t.Helper()
	body, _ := json.Marshal(map[string]string{"name": name, "login": login, "role": "admin"})
	created := e.api.json(http.MethodPost, "/api/v1/users", string(body), http.StatusCreated)
	link, err := url.Parse(created["password_setup_link"].(map[string]any)["url"].(string))
	if err != nil {
		e.t.Fatal(err)
	}
	setup, _ := strings.CutPrefix(link.Fragment, "token=")
	if a := call(e.t, http.MethodPost, e.r.App+"/api/v1/password-setups", `{"token":"`+setup+`","password":"`+login+
		`-password-1"}`, "Content-Type", "application/json"); a.status != http.StatusNoContent {
		e.t.Fatalf("password setup of %s = %d %s", login, a.status, a.body)
	}
	s := newAgent(e.t, e.r.App)
	if a := s.signIn(login, login+"-password-1"); a.status != http.StatusCreated {
		e.t.Fatalf("sign in %s = %d %s", login, a.status, a.body)
	}
	perms, _ := json.Marshal(s.json(http.MethodGet, "/api/v1/me", "", http.StatusOK)["permissions"])
	token := s.json(http.MethodPost, "/api/v1/me/personal-access-tokens", `{"name":"cli","permissions":`+string(perms)+
		`}`, http.StatusCreated)["value"].(string)
	return patClient{t: e.t, base: e.r.App, token: token}
}

// serviceToken is a token of a new Service account with the role, which only the web session issues.
func serviceToken(e *mm, name, role string) patClient {
	e.t.Helper()
	admin := newAgent(e.t, e.r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		e.t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	sa := e.api.json(http.MethodPost, "/api/v1/service-accounts", `{"name":"`+name+`","role":"`+role+`"}`,
		http.StatusCreated)["id"].(string)
	return patClient{t: e.t, base: e.r.App, token: admin.json(http.MethodPost, "/api/v1/service-accounts/"+sa+
		"/tokens", `{"name":"`+name+`"}`, http.StatusCreated)["value"].(string)}
}

// counters are the series of muster_delivery_attempts_total, muster_commands_total and muster_pages_total on the
// replica's /metrics, and the requests of the client interactive.
func counters(t *testing.T, r *Replica) (string, float64) {
	t.Helper()
	var lines []string
	interactive := 0.0
	for line := range strings.Lines(string(call(t, http.MethodGet, r.Internal+"/metrics", "").body)) {
		switch {
		case strings.HasPrefix(line, "muster_delivery_attempts_total"), strings.HasPrefix(line, "muster_commands_total"),
			strings.HasPrefix(line, "muster_pages_total"):
			lines = append(lines, strings.TrimSpace(line))
		case strings.HasPrefix(line, "muster_client_requests_total{") && strings.Contains(line, `client="interactive"`):
			var v float64
			if _, err := fmt.Sscan(line[strings.LastIndex(line, " ")+1:], &v); err == nil {
				interactive += v
			}
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n"), interactive
}

// TestDestinationTestRuns is the Verification of S-231 against `muster dev` and the fake Mattermost server: a run from
// the example makes one Root message marked as a test and then, step by step, the edits and Thread replies of the eight
// steps, in order, each request masked, the ninth call 404 (C-42.AC-1); the Test message carries no Mention, the names
// stand after "Would mention:", the entry of a person without an Account link says why, and no warning of the
// Destination changes (AC-4, AC-10); no Alert Group, Timeline, delivery or counter of attempts, Commands or Pages
// changes (FR-6); a step failed by a fault of the server stops the run and the same step made again succeeds (FR-3);
// two Admins' runs go on at once and share nothing (FR-1); the example takes the language of the first Route by name
// that names the Destination (FR-11); a run idle past the timeout on the development clock is 404 and its row gone,
// its Test messages kept (AC-5); a Responder and a Viewer get 403 and no token 401; each step that sent is one
// destination.tested; a Service account's run acknowledges as "Example person" (AC-8).
func TestDestinationTestRuns(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := newMM(t, h, r)
	conn := e.connection(200)
	olga := e.api.json(http.MethodPost, "/api/v1/users", `{"name":"Olga","login":"olga","role":"responder"}`,
		http.StatusCreated)["user"].(map[string]any)["id"].(string)
	created := e.api.json(http.MethodPost, "/api/v1/destinations", fmt.Sprintf(`{"type":"mattermost",
		"name":"infra-critical","connection_id":%q,"team_id":%q,"channel_id":%q,"limiter":{"limit":200,
		"per_seconds":1},"mention_entries":[{"target":{"kind":"group","group":"devops"},"events":["new_alert_group"]},
		{"target":{"kind":"user","user_id":%q},"events":["new_alert_group"]}]}`, conn, fakemattermost.TeamID,
		fakemattermost.ChannelAlerts, olga), http.StatusCreated)
	dest := created["destination"].(map[string]any)["id"].(string)
	billing := e.route("Billing", "billing", []string{dest}, func(p map[string]any) { p["language"] = "en" })
	e.route("Infrastructure", "infra", []string{dest}, func(p map[string]any) { p["language"] = "ru" })
	base := "/api/v1/destinations/" + dest + "/test-runs"
	warnings := func() string {
		w, ok := e.api.json(http.MethodGet, "/api/v1/destinations/"+dest, "", http.StatusOK)["mention_warnings"].([]any)
		if !ok {
			t.Fatal("a read of the Destination carries no mention_warnings")
		}
		return fmt.Sprint(w)
	}
	untouched := func() int64 {
		return h.count(t, `SELECT (SELECT count(*) FROM alert_groups) + (SELECT count(*) FROM timeline_entries)
			+ (SELECT count(*) FROM deliveries) + (SELECT count(*) FROM thread_replies)
			+ (SELECT count(*) FROM webhook_events) + (SELECT count(*) FROM delivery_events)`)
	}
	lastRoot := func() mmPost {
		t.Helper()
		posts := e.posts()
		for i := len(posts) - 1; i >= 0; i-- {
			if posts[i].RootID == "" {
				return posts[i]
			}
		}
		t.Fatal("no root message")
		return mmPost{}
	}
	beforeWarnings := warnings()
	beforeCounters, beforeInteractive := counters(t, r)
	rows := untouched()

	// C-42.AC-1, AC-4, AC-10: the run, step by step.
	var run testRun
	a := e.api.do(http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"critical"}`)
	decode(t, a, &run)
	if a.status != http.StatusCreated || len(run.Steps) != 1 || run.NextStep != "new_alert" || run.Presses == nil {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	first := run.Steps[0]
	var would []string
	for _, w := range first.Would.Entries {
		reason := ""
		if w.Reason != nil {
			reason = ": " + *w.Reason
		}
		would = append(would, w.Name+reason)
	}
	auth := first.Requests[0].Request.Headers[0]
	if first.Name != "created" || !slices.Equal(would, []string{"devops", "olga: no_account_link"}) ||
		auth.Name != "Authorization" || auth.Value != "Bearer [redacted]" ||
		strings.Contains(*first.Requests[0].Request.Body, "mm-dev-token") {
		t.Errorf("first step %+v, would mention %v", first, would)
	}
	root := lastRoot()
	att := root.attachment(t)
	if root.RootID != "" || !strings.HasPrefix(att.Title, "🧪 Test message · ") ||
		!strings.HasPrefix(att.Text, "Would mention: devops\n") || strings.Contains(att.Text, "@olga") ||
		strings.Contains(att.Text, "@devops") || strings.Contains(root.Message, "@") {
		t.Errorf("the test message %q %q %q", att.Title, att.Text, root.Message)
	}
	t.Logf("created: %s / %s", att.Title, strings.SplitN(att.Text, "\n", 2)[0])
	// A fault of the server fails the step new_alert: the run stops; the same call makes it again.
	e.fault(fakeserver.Fault{Path: "/api/v4/posts/" + root.ID + "/patch", Status: http.StatusInternalServerError,
		Times: 1})
	var step testRunStep
	a = e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", "")
	decode(t, a, &step)
	if a.status != http.StatusCreated || step.Name != "new_alert" || len(step.Requests) != 1 ||
		step.Requests[0].ErrorClass != "transient" {
		t.Errorf("failed step = %d %s", a.status, a.body)
	}
	want := []string{"new_alert", "acknowledge", "reminder", "takeover", "snooze", "resolve", "unresolve"}
	for _, name := range want {
		a := e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", "")
		decode(t, a, &step)
		ok := a.status == http.StatusCreated && step.Name == name && len(step.Requests) > 0
		for _, rq := range step.Requests {
			ok = ok && rq.ErrorClass == "none" && rq.ResponseStatus != nil && *rq.ResponseStatus/100 == 2
		}
		if !ok {
			t.Fatalf("%s = %d %s", name, a.status, a.body)
		}
		t.Logf("%s %d", step.Name, *step.Requests[0].ResponseStatus)
	}
	if a := e.api.do(http.MethodPost, base+"/"+run.ID+"/steps", ""); a.status != http.StatusNotFound {
		t.Errorf("a ninth step = %d %s", a.status, a.body)
	}
	if a := e.api.do(http.MethodGet, base+"/"+run.ID, ""); a.status != http.StatusNotFound {
		t.Errorf("a read of the ended run = %d", a.status)
	}
	// The Root message after each step as the fake server holds it, and the replies of its Thread, in order.
	root = e.post(root.ID)
	var titles []string
	for _, ed := range root.Edits {
		titles = append(titles, parseProps(ed.Props)[0].Title)
	}
	if len(titles) != 6 || !strings.HasSuffix(titles[0], "— Firing") || !strings.HasSuffix(titles[1], "— Acknowledged") ||
		!strings.HasSuffix(titles[3], "— Snoozed") || !strings.HasSuffix(titles[4], "— Resolved") ||
		!strings.HasSuffix(titles[5], "— Firing") {
		t.Errorf("edits %q", titles)
	}
	replies := e.replies(root.ID)
	var lines []string
	for _, p := range replies {
		text := p.Message
		if len(p.Attachments) > 0 {
			text += " | " + p.Attachments[0].Text
		}
		lines = append(lines, strings.ReplaceAll(text, "\n", " / "))
	}
	if len(replies) != 3 || !strings.Contains(lines[0], "New alerts (1):") || !strings.Contains(lines[1], "Reminder:") ||
		len(replies[1].attachment(t).Actions) != 2 || !strings.Contains(lines[2], "Example person took over") {
		t.Errorf("replies %q", lines)
	}
	t.Logf("edits: %q", titles)
	t.Logf("replies: %q", lines)
	for _, n := range e.notifications() {
		if n.PostID == root.ID || slices.ContainsFunc(replies, func(p mmPost) bool { return p.ID == n.PostID }) {
			t.Errorf("a test message notified %+v", n)
		}
	}
	afterCounters, afterInteractive := counters(t, r)
	if afterCounters != beforeCounters || afterInteractive <= beforeInteractive || untouched() != rows ||
		warnings() != beforeWarnings {
		t.Errorf("a run changed counters %q → %q, interactive %v → %v, rows %d → %d, warnings %s → %s",
			beforeCounters, afterCounters, beforeInteractive, afterInteractive, rows, untouched(), beforeWarnings,
			warnings())
	}
	t.Logf("mention warnings before the run %s, after it %s", beforeWarnings, warnings())
	tested := h.count(t, `SELECT count(*) FROM audit_log WHERE action = 'destination.tested'
		AND details ? 'run' AND details ->> 'run' = '`+run.ID+`'`)
	if tested != 9 {
		t.Errorf("%d destination.tested entries of the run, want 9 (eight steps and the failed one)", tested)
	}

	// C-42.FR-1: two Admins' runs at once on the Destination share nothing.
	boris := runAdmin(e, "Boris", "boris")
	var a1, b1 testRun
	decode(t, e.api.do(http.MethodPost, base, `{"source":{"kind":"example"}}`), &a1)
	decode(t, boris.do(http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"info"}`), &b1)
	borisRoot := lastRoot()
	e.api.do(http.MethodPost, base+"/"+a1.ID+"/steps", "")
	e.api.do(http.MethodPost, base+"/"+a1.ID+"/steps", "")
	var ga, gb testRun
	decode(t, e.api.do(http.MethodGet, base+"/"+a1.ID, ""), &ga)
	decode(t, boris.do(http.MethodGet, base+"/"+b1.ID, ""), &gb)
	if a1.ID == b1.ID || ga.NextStep != "reminder" || gb.NextStep != "new_alert" || len(gb.Steps) != 1 {
		t.Errorf("parallel runs %s %s: %s / %s", a1.ID, b1.ID, ga.NextStep, gb.NextStep)
	}
	borisStep := testRunStep{}
	decode(t, boris.do(http.MethodPost, base+"/"+b1.ID+"/steps", ""), &borisStep)
	decode(t, boris.do(http.MethodPost, base+"/"+b1.ID+"/steps", ""), &borisStep)
	if p := e.post(borisRoot.ID); borisStep.Name != "acknowledge" || !strings.Contains(p.attachment(t).Text,
		"Acknowledged by Boris") {
		t.Errorf("boris's acknowledgement %s: %q", borisStep.Name, p.attachment(t).Text)
	}

	// C-42.FR-11: the example takes the language of the first Route, by name, that names the Destination.
	if a := e.api.do(http.MethodDelete, "/api/v1/routes/"+billing, ""); a.status != http.StatusNoContent {
		t.Fatalf("delete Billing = %d %s", a.status, a.body)
	}
	if a := e.api.do(http.MethodPost, base, `{"source":{"kind":"example"}}`); a.status != http.StatusCreated {
		t.Fatalf("a run without Billing = %d %s", a.status, a.body)
	}
	if title := lastRoot().attachment(t).Title; !strings.HasPrefix(title, "🧪 Тестовое сообщение · ") {
		t.Errorf("without Billing %q", title)
	}
	t.Logf("without Billing: %s", lastRoot().attachment(t).Title)

	// C-42.AC-5: a run left alone ends after the idle timeout; its Test messages stay.
	var idle testRun
	decode(t, e.api.do(http.MethodPost, base, `{"source":{"kind":"example"},"severity_level":"critical"}`), &idle)
	posts := len(e.posts())
	advance(t, r, 3660)
	if a := e.api.do(http.MethodPost, base+"/"+idle.ID+"/steps", ""); a.status != http.StatusNotFound {
		t.Errorf("a step after the timeout = %d %s", a.status, a.body)
	}
	if n := h.count(t, `SELECT count(*) FROM destination_test_runs WHERE public_id = '`+idle.ID+`'`); n != 0 {
		t.Errorf("%d rows of the idle run", n)
	}
	if got := len(e.posts()); got != posts {
		t.Errorf("%d posts after the timeout, %d before", got, posts)
	}

	// C-42.AC-8: Permissions and a Service account.
	responder, viewer := serviceToken(e, "responder", "responder"), serviceToken(e, "viewer", "viewer")
	ops := [][3]string{{http.MethodPost, base, `{"source":{"kind":"example"}}`}, {http.MethodGet, base + "/" + idle.ID, ""},
		{http.MethodDelete, base + "/" + idle.ID, ""}, {http.MethodPost, base + "/" + idle.ID + "/steps", ""}}
	for _, op := range ops {
		for name, c := range map[string]patClient{"responder": responder, "viewer": viewer} {
			if a := c.do(op[0], op[1], op[2]); a.status != http.StatusForbidden {
				t.Errorf("%s %s by a %s = %d", op[0], op[1], name, a.status)
			}
		}
		if a := call(t, op[0], r.App+op[1], op[2], "Content-Type", "application/json"); a.status !=
			http.StatusUnauthorized {
			t.Errorf("%s %s without a token = %d", op[0], op[1], a.status)
		}
	}
	sa := serviceToken(e, "ci", "admin")
	var robot testRun
	decode(t, sa.do(http.MethodPost, base, `{"source":{"kind":"example"}}`), &robot)
	robotRoot := lastRoot()
	sa.do(http.MethodPost, base+"/"+robot.ID+"/steps", "")
	decode(t, sa.do(http.MethodPost, base+"/"+robot.ID+"/steps", ""), &step)
	// Infrastructure, in Russian, is the only Route of the Destination now: "Acknowledged by Example person" in Russian.
	text := e.post(robotRoot.ID).attachment(t).Text
	if robot.ID == "" || step.Name != "acknowledge" || !strings.Contains(text, "Подтвердил(а): Пример человека") {
		t.Errorf("the service account's acknowledgement %s: %q", step.Name, text)
	}
	t.Logf("service account step %s: %q", step.Name, text[strings.LastIndex(text, "Подтвердил"):])
}
