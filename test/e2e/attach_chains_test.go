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
	"time"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
)

// systemEntry is a maintenance_started or maintenance_ended as the checks of the keeping back read it.
type systemEntry struct {
	Event    string   `json:"event"`
	Loudness string   `json:"loudness"`
	Mentions []string `json:"mentions"`
	Cause    *string  `json:"cause"`
	Window   *struct {
		ID string `json:"id"`
	} `json:"maintenance_window"`
}

// TestAttachChains is S-204 against `muster dev`, the fake Mattermost server and the demo Notification gateway of the
// fake bridge, with petr's confirmed contact there, on the development clock (E2E_REPLICAS=2 runs it with two
// replicas):
//   - C-37.FR-4, C-37.AC-2: a firing Alert Group of payments whose chain Paged petr importantly, starting his rule run,
//     and called him, making him an Assignee, waits for its last step when it is attached to a firing main Alert Group of
//     databases: the run stops as at a start-over with the rule run, no step timer is left, no step, Mention or call
//     comes and no ack timeout notice either with the clock advanced by an hour; petr stays its Assignee and it is not
//     Unclaimed; once the main Alert Group is acknowledged its Assignees are cleared; Unacknowledge of the main Alert
//     Group makes it firing and starts none of its chains;
//   - C-30.FR-4: a call that waits within gateway.combine_window is not sent once its Alert Group is attached;
//   - C-37.FR-8, C-37.AC-6: detached while the main Alert Group is acknowledged by the Admin, it stays acknowledged by
//     the Admin and its first Reminder comes 4 hours after the Detach; detached while firing, its chain starts over at
//     step 1; detached while snoozed without an end, it keeps the Snooze with no timer;
//   - C-37.FR-6, C-37.AC-5: an attached Alert Group that the system detaches when its main Alert Group resolved by itself
//     starts its chain at step 1;
//   - C-37.FR-4, C-17.FR-5: an acknowledged Alert Group with two Reminders unanswered, attached, gets no Reminder and is
//     not auto-unacknowledged; detached, its Reminders start from the Detach at Reminder 1;
//   - C-37.FR-7, FR-8, C-34.FR-8, FR-13, C-37.AC-13: with a window on databases only, an Alert Group attached to a
//     kept-back main Alert Group is kept back with it Quietly, naming the window, and released with it Quietly, its
//     chains still stopped; a window on payments keeps nothing more back while it is attached; detached, it is kept
//     back by its own window and starts no chain; attached to the main Alert Group, which nothing keeps back now, it is
//     released with the cause attached; detached again, its chain starts over only once its window ends.
func TestAttachChains(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	rep := h.Replicas[len(h.Replicas)-1]
	e := &contactsEnv{mm: newMM(t, h, r), fb: h.Fakes.Bridge + "/_fake"}
	rs := &runs{mm: e.mm}
	api := e.api
	e.gw = e.connectionNamed(devmode.GatewayConnectionName)
	const petrContact = "+10000000002"
	e.secrets = append(e.secrets, petrContact)
	petr := e.person("Petr", "petr")
	e.confirmAt(petr, e.gw, petrContact, 3)
	conn := e.connection(200)
	dest := e.destination("attach-chains", conn, fakemattermost.ChannelPaymentsCritical, nil, 100)

	chain := func(name, steps string) string {
		t.Helper()
		return api.json(http.MethodPost, "/api/v1/escalation-chains", `{"name":"`+name+`","steps":`+steps+`}`,
			http.StatusCreated)["id"].(string)
	}
	var profiles struct {
		Items []struct {
			ID     string         `json:"id"`
			Policy map[string]any `json:"policy"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	route := func(name, category string, chains ...string) {
		t.Helper()
		var policy map[string]any
		for _, p := range profiles.Items {
			if p.ID == "paging" {
				b, _ := json.Marshal(p.Policy)
				_ = json.Unmarshal(b, &policy)
			}
		}
		policy["auto_unacknowledge"] = true
		policy["reminders"] = map[string]any{"enabled": true, "first_interval_seconds": 14400, "cap_seconds": 86400}
		entries := []map[string]string{}
		for _, c := range chains {
			entries = append(entries, map[string]string{"chain_id": c})
		}
		b, _ := json.Marshal(map[string]any{"name": name, "group_key": []string{"alertname", "system"},
			"destination_entries": []map[string]string{{"destination_id": dest, "severity_condition": "any"}},
			"chain_entries":       entries, "policy": policy,
			"matchers": []map[string]string{{"label": "category", "op": "=", "value": category}}})
		api.json(http.MethodPost, "/api/v1/routes", string(b), http.StatusCreated)
	}
	labels := func(category, system string) string {
		return mustJSON(map[string]string{"category": category, "system": system, "severity": "warning",
			"cluster": system})
	}
	fire := func(group, alertname, category string) string {
		t.Helper()
		e.group(group, alertname)
		e.alert(group, "a", labels(category, group), "")
		e.notify(group, "first notification")
		g := e.groupOf(group)
		eventually(t, "the publication of "+group, func() bool {
			return h.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = '`+g+`'
				AND first_published_at IS NOT NULL`) == 1
		})
		return g
	}
	attach := func(g, main string) {
		t.Helper()
		api.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/attach", `{"main_alert_group_id":"`+main+`"}`,
			http.StatusOK)
	}
	detach := func(g string) map[string]any {
		t.Helper()
		return api.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/detach", "", http.StatusOK)["alert_group"].(map[string]any)
	}
	callsOf := func(g string) int {
		t.Helper()
		n := 0
		for _, c := range e.calls() {
			if strings.Contains(c.Text, fmt.Sprintf("#%d ", e.number(g))) {
				n++
			}
		}
		return n
	}
	mentions := func(g string) int {
		t.Helper()
		n := 0
		for _, p := range e.gatewayPaged(g) {
			if strings.HasSuffix(p, "/petr/-") {
				n++
			}
		}
		return n
	}
	ruleRuns := func(g, state string) int64 {
		return h.count(t, `SELECT count(*) FROM notification_rule_runs x JOIN alert_groups a ON a.id = x.alert_group_id
			WHERE a.public_id = '`+g+`' AND x.state = '`+state+`'`)
	}
	stepTimers := func(g string) int64 {
		return h.count(t, `SELECT count(*) FROM timers t JOIN escalation_runs x ON x.id = t.escalation_run_id
			JOIN alert_groups a ON a.id = x.alert_group_id WHERE a.public_id = '`+g+`'`)
	}
	ownTimers := func(g string) string {
		return h.text(t, `SELECT coalesce(string_agg(t.kind, ',' ORDER BY t.kind), '') FROM timers t
			JOIN alert_groups a ON a.id = t.alert_group_id WHERE a.public_id = '`+g+`'`)
	}
	timerEvents := func(g, event string) int {
		n := 0
		for _, x := range e.timeline(g, "&kind=timers") {
			if x.Event == event {
				n++
			}
		}
		return n
	}
	generation := func(g string) int64 {
		return h.count(t, `SELECT chain_generation FROM alert_groups WHERE public_id = '`+g+`'`)
	}
	status := func(g string) string {
		t.Helper()
		v := e.alertGroup(g)
		owner := "-"
		if o, ok := v["owner"].(map[string]any); ok {
			owner = fmt.Sprint(o["login"])
		}
		return fmt.Sprint(v["status"]) + " " + owner
	}
	system := func(g string) []systemEntry {
		t.Helper()
		var page struct {
			Items []systemEntry `json:"items"`
		}
		decode(t, api.do(http.MethodGet, "/api/v1/alert-groups/"+g+"/timeline?kind=system&order=asc&limit=200", ""),
			&page)
		var out []systemEntry
		for _, x := range page.Items {
			if x.Event == "maintenance_started" || x.Event == "maintenance_ended" {
				out = append(out, x)
			}
		}
		return out
	}
	lastSystem := func(g string) string {
		t.Helper()
		s := system(g)
		if len(s) == 0 {
			return ""
		}
		x := s[len(s)-1]
		out := x.Event + "/" + x.Loudness
		if x.Cause != nil {
			out += "/" + *x.Cause
		}
		if x.Window != nil {
			out += "/" + x.Window.ID
		}
		if len(x.Mentions) != 0 {
			out += "/mentions"
		}
		return out
	}
	keptBack := func(g string) bool { return e.alertGroup(g)["kept_back"] == true }
	waitKept := func(want bool, gs ...string) {
		t.Helper()
		eventually(t, fmt.Sprintf("kept back %v: %v", want, gs), func() bool {
			for _, g := range gs {
				if keptBack(g) != want {
					return false
				}
			}
			return true
		})
	}
	at := func(from time.Time, d time.Duration) {
		t.Helper()
		advance(t, rep, int(from.Add(d).Sub(readClock(t, rep).Now).Seconds())+1)
	}

	// C-37.AC-2: the chain of payments — Page petr importantly, call petr, wait 10 minutes, call petr — waits at step 3.
	cp := chain("payments", `[{"kind":"page_people","user_ids":["`+petr.id+`"],"importance":"important"},`+
		`{"kind":"call","call_target":"people","user_ids":["`+petr.id+`"]},{"kind":"wait","wait_seconds":600},`+
		`{"kind":"call","call_target":"people","user_ids":["`+petr.id+`"]}]`)
	route("Payments", "payments", cp)
	route("Databases", "databases")
	m := fire("m1", "PostgresPrimaryDown", "databases")
	g := fire("a1", "CheckoutLatencyHigh", "payments")
	rs.waitSummary("the chain at step 3", g, "payments/3/running")
	eventually(t, "the Page, the rule run and the call of the chain", func() bool {
		return mentions(g) == 1 && ruleRuns(g, "running") == 1 && callsOf(g) == 1
	})
	e.waitAssignees(g, "petr")
	attach(g, m)
	rs.waitSummary("the chain stopped by the attach", g, "payments/-/stopped")
	if runs := rs.chainRuns(cp); len(runs) != 1 || runs[0].StoppedBy == nil ||
		runs[0].StoppedBy.Command != "started_over" {
		t.Errorf("the run when attached %+v", runs)
	}
	if n := ruleRuns(g, "stopped"); n != 1 || ruleRuns(g, "running") != 0 || stepTimers(g) != 0 || ownTimers(g) != "" {
		t.Errorf("rule runs stopped %d, running %d, step timers %d, own timers %q", n, ruleRuns(g, "running"),
			stepTimers(g), ownTimers(g))
	}
	advance(t, rep, 3600)
	if n, p := callsOf(g), mentions(g); n != 1 || p != 1 || timerEvents(g, "ack_timeout") != 0 {
		t.Errorf("an hour after the attach: %d calls, %d Mentions, %d ack timeout notices", n, p,
			timerEvents(g, "ack_timeout"))
	}
	if got, _ := e.assigneesOf(g); !slices.Equal(got, []string{"petr"}) {
		t.Errorf("the assignees while attached %v", got)
	}
	if _, unclaimed := rs.chains(g); unclaimed || status(g) != "firing -" {
		t.Errorf("attached: unclaimed %v, %s", unclaimed, status(g))
	}
	if out := e.command(m, "acknowledge"); out != "done" {
		t.Fatalf("acknowledge = %s", out)
	}
	eventually(t, "the assignees cleared", func() bool {
		got, _ := e.assigneesOf(g)
		changes := e.changesOf(g)
		return len(got) == 0 && len(changes) > 0 && changes[len(changes)-1] == ""
	})
	if out := e.command(m, "unacknowledge"); out != "done" || status(g) != "firing -" {
		t.Fatalf("unacknowledge = %s, %s", out, status(g))
	}
	if got := rs.summary(g); !slices.Equal(got, []string{"payments/-/stopped"}) || generation(g) != 1 ||
		ownTimers(g) != "" {
		t.Errorf("following the unacknowledge started %v, generation %d, timers %q", got, generation(g), ownTimers(g))
	}

	// C-30.FR-4: a call that waits within gateway.combine_window is not sent once its Alert Group is attached.
	advance(t, rep, 61)
	cc := chain("combo", `[{"kind":"call","call_target":"people","user_ids":["`+petr.id+`"]}]`)
	route("Combo", "combo", cc)
	a0 := fire("c0", "ComboFirst", "combo")
	eventually(t, "the first call of combo", func() bool { return callsOf(a0) == 1 })
	before := len(e.calls())
	a1 := fire("c1", "ComboSecond", "combo")
	eventually(t, "the Page of the second in the waiting call", func() bool { return e.callPagesOf(a1) == "pending:-" })
	attach(a1, m)
	advance(t, rep, 61)
	eventually(t, "the waiting call ended unsent", func() bool { return e.callPagesOf(a1) == "not_delivered:-" })
	if n := len(e.calls()); n != before {
		t.Errorf("%d calls about an attached alert group", n-before)
	}

	// C-37.AC-6: detached while the main Alert Group is acknowledged, the first Reminder comes 4 hours after the Detach.
	if out := e.command(m, "acknowledge"); out != "done" {
		t.Fatalf("acknowledge = %s", out)
	}
	detachedAt := readClock(t, rep).Now
	if v := detach(g); v["status"] != "acknowledged" || v["owner"].(map[string]any)["login"] == nil {
		t.Fatalf("detached %v", v)
	}
	if ownTimers(g) != "reminder" {
		t.Errorf("own timers after the detach %q", ownTimers(g))
	}
	at(detachedAt, 4*time.Hour-time.Minute)
	if n := timerEvents(g, "reminder"); n != 0 {
		t.Errorf("%d reminders before 4 hours", n)
	}
	at(detachedAt, 4*time.Hour)
	eventually(t, "the first reminder 4 hours after the detach", func() bool { return timerEvents(g, "reminder") == 1 })

	// C-37.FR-8: detached while firing, its chain starts over at step 1.
	if out := e.command(m, "unacknowledge"); out != "done" {
		t.Fatalf("unacknowledge = %s", out)
	}
	attach(g, m)
	if status(g) != "firing -" || ownTimers(g) != "" {
		t.Fatalf("attached again: %s, timers %q", status(g), ownTimers(g))
	}
	detach(g)
	rs.waitSummary("the chain started over at the detach", g, "payments/3/running")
	eventually(t, "step 1 again", func() bool { return mentions(g) == 2 && callsOf(g) == 2 })
	if n := generation(g); n != 2 {
		t.Errorf("chain generation %d after the detach", n)
	}

	// C-37.AC-5: the system detaches g2 when its main Alert Group resolves by itself; its chain starts at step 1.
	m2 := fire("m2", "ReplicaLag", "databases")
	g2 := fire("a2", "OrderQueueStuck", "payments")
	rs.waitSummary("the chain of g2 at step 3", g2, "payments/3/running")
	attach(g2, m2)
	rs.waitSummary("the chain of g2 stopped", g2, "payments/-/stopped")
	e.alert("m2", "a", labels("databases", "m2"), `,"status":"resolved"`)
	e.notify("m2", "the main alert group resolves")
	eventually(t, "g2 detached by the system", func() bool {
		return e.alertGroup(m2)["status"] == "resolved" && e.alertGroup(g2)["attached_to"] == nil
	})
	rs.waitSummary("the chain of g2 at step 1 again", g2, "payments/3/running")
	if n := generation(g2); n != 2 || status(g2) != "firing -" {
		t.Errorf("g2 detached by the system: generation %d, %s", n, status(g2))
	}

	// C-37.FR-8: a Snooze without an end is kept through the Detach, with no timer.
	m3 := fire("m3", "DiskFull", "databases")
	g3 := fire("a3", "SearchLatencyHigh", "payments")
	api.json(http.MethodPost, "/api/v1/alert-groups/"+m3+"/snooze", `{"no_end":true}`, http.StatusOK)
	attach(g3, m3)
	if v := detach(g3); v["status"] != "snoozed" || v["snooze_until"] != nil || ownTimers(g3) != "" ||
		rs.summary(g3)[0] != "payments/-/stopped" {
		t.Errorf("detached while snoozed: %v until %v, timers %q, chains %v", v["status"], v["snooze_until"],
			ownTimers(g3), rs.summary(g3))
	}

	// C-17.FR-5: two Reminders unanswered before the Attach count for nothing after it.
	g4 := fire("a4", "PaymentsErrorRate", "payments")
	if out := petr.session.json(http.MethodPost, "/api/v1/alert-groups/"+g4+"/acknowledge", "",
		http.StatusOK)["outcome"]; out != "done" {
		t.Fatalf("petr's acknowledge = %v", out)
	}
	ackAt := readClock(t, rep).Now
	at(ackAt, 4*time.Hour)
	eventually(t, "reminder 1 of g4", func() bool { return timerEvents(g4, "reminder") == 1 })
	at(ackAt, 12*time.Hour)
	eventually(t, "two reminders of g4", func() bool { return timerEvents(g4, "reminder") == 2 })
	if out := e.command(m3, "acknowledge"); out != "done" {
		t.Fatalf("acknowledge = %s", out)
	}
	attach(g4, m3)
	admin := "acknowledged " + devmode.AdminEmail
	if ownTimers(g4) != "" || status(g4) != admin {
		t.Errorf("g4 attached: %s, timers %q", status(g4), ownTimers(g4))
	}
	at(ackAt, 30*time.Hour)
	if n := timerEvents(g4, "reminder"); n != 2 || status(g4) != admin ||
		timerEvents(g4, "auto_unacknowledged") != 0 {
		t.Errorf("g4 while attached: %d reminders, %s", n, status(g4))
	}
	detachedAt = readClock(t, rep).Now
	detach(g4)
	at(detachedAt, 4*time.Hour)
	eventually(t, "reminder 1 of g4 from the detach", func() bool {
		return h.text(t, `SELECT coalesce(string_agg(te.notice_number::text, ',' ORDER BY te.event_seq), '')
			FROM timeline_entries te JOIN alert_groups a ON a.id = te.alert_group_id
			WHERE a.public_id = '`+g4+`' AND te.event = 'reminder'`) == "1,2,1"
	})
	if status(g4) != admin {
		t.Errorf("g4 auto-unacknowledged by reminders from before the attach: %s", status(g4))
	}

	// C-37.AC-13: a window on databases only keeps the main Alert Group back, and the attached one with it.
	const windows = "/api/v1/maintenance-windows"
	open := func(routeID string, length time.Duration) (string, time.Time) {
		t.Helper()
		now := readClock(t, rep).Now.UTC().Truncate(time.Second)
		id := api.json(http.MethodPost, windows, fmt.Sprintf(`{"object":{"type":"route","id":%q},"start":%q,"end":%q}`,
			routeID, now.Format(time.RFC3339), now.Add(length).Format(time.RFC3339)), http.StatusCreated)["id"].(string)
		return id, now.Add(length)
	}
	routeOf := func(g string) string {
		return e.alertGroup(g)["route"].(map[string]any)["id"].(string)
	}
	m5 := fire("m5", "PrimaryDown", "databases")
	g5 := fire("a5", "CartErrors", "payments")
	rs.waitSummary("the chain of g5 at step 3", g5, "payments/3/running")
	wdb, endDB := open(routeOf(m5), 30*time.Minute)
	waitKept(true, m5)
	attach(g5, m5)
	if !keptBack(g5) || lastSystem(g5) != "maintenance_started/quiet/"+wdb {
		t.Errorf("attached to the kept-back main alert group: kept back %v, %q", keptBack(g5), lastSystem(g5))
	}
	if ws := e.alertGroup(g5)["maintenance_windows"].([]any); len(ws) != 1 || ws[0].(map[string]any)["id"] != wdb {
		t.Errorf("the windows of g5 %v", ws)
	}
	at(endDB, 90*time.Second)
	waitKept(false, m5, g5)
	if got := lastSystem(g5); got != "maintenance_ended/quiet/window_ended/"+wdb {
		t.Errorf("released with the main alert group: %q", got)
	}
	if got := rs.summary(g5); !slices.Equal(got, []string{"payments/-/stopped"}) {
		t.Errorf("the chains of g5 after the window %v", got)
	}
	// A window on payments keeps g5 back only once it is detached, and its chain waits for the window's end.
	wp, endP := open(routeOf(g5), 30*time.Minute)
	waitKept(true, g)
	if keptBack(g5) {
		t.Error("an attached alert group kept back by its own route's window")
	}
	detach(g5)
	if !keptBack(g5) || lastSystem(g5) != "maintenance_started/quiet/"+wp {
		t.Errorf("detached while its own window is active: kept back %v, %q", keptBack(g5), lastSystem(g5))
	}
	attach(g5, m5)
	if keptBack(g5) || lastSystem(g5) != "maintenance_ended/quiet/attached/"+wp {
		t.Errorf("attached to a main alert group that nothing keeps back: kept back %v, %q", keptBack(g5),
			lastSystem(g5))
	}
	detach(g5)
	advance(t, rep, 120)
	if got := rs.summary(g5); !keptBack(g5) || !slices.Equal(got, []string{"payments/-/stopped"}) {
		t.Errorf("detached into its window: kept back %v, chains %v", keptBack(g5), got)
	}
	at(endP, 90*time.Second)
	waitKept(false, g5)
	rs.waitSummary("the chain of g5 after its window", g5, "payments/3/running")

	for _, x := range h.Replicas {
		out := x.Output()
		for _, s := range e.secrets {
			if strings.Contains(out, s) {
				t.Errorf("a contact or code in the log of %s", x.App)
			}
		}
	}
}
