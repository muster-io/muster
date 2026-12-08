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

// TestMaintenanceChains is S-193 against `muster dev`, the fake Mattermost server and the demo Notification gateway of
// the fake bridge, with petr's confirmed contact there and Maintenance windows that open and end by the development
// clock (E2E_REPLICAS=2 runs it with two replicas):
//   - C-34.FR-15, FR-19, AC-9: a published, firing Alert Group whose chain waits at step 2, its step 1 having Paged petr
//     importantly, is kept back by a window on its Route: the run stops with started_over, the run of petr's
//     Notification rule with it, and the call of step 3 never comes; at the end of the window the chain starts over at
//     its first step once, at the moment of the Thread reply of the end, and its call step then calls;
//   - C-34.FR-15, C-30.FR-4: a call that waits within gateway.combine_window is not sent once its Alert Group is kept
//     back, and the Alert Group whose call went keeps its Assignee and Unclaimed;
//   - C-34.FR-14, AC-6: an Alert Group of a Route with a chain and no Destination, created during a window, starts no
//     chain until the window ends, and then its call step calls the fake gateway;
//   - C-34.FR-14, FR-18, FR-19, AC-5, C-17.FR-1: where no chain applies, the ack timeout of a published Alert Group
//     stops while it is kept back and starts over at the end, and one created during the window has its first notice
//     one first interval after its first Publication;
//   - C-34.FR-12, FR-14, AC-14: on a Route whose only Destination is an outgoing webhook in events mode, the delivered
//     created event starts no chain and no ack timeout while kept back; at the end the chain calls and the ack timeout
//     starts from the end, not from the created event;
//   - C-34.FR-15, AC-10, C-17.FR-5: an acknowledged Alert Group, with auto-unacknowledge on, kept back past Reminder 2
//     gets none then, Reminder 3 comes as scheduled and the auto-unacknowledge only after it;
//   - C-34.FR-7, AC-8: a Team in a window that joins an Alert Group whose Route chain runs leaves it running with no
//     step skipped, its own chain starting beside it; an Alert Group that a joining Team releases starts its chain at
//     its Publication.
func TestMaintenanceChains(t *testing.T) {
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
	dest := e.destination("maintenance-chains", conn, fakemattermost.ChannelPaymentsCritical, nil, 100)
	hook := e.webhook("maintenance-chains-hook", "mchains", "[]")["id"].(string)

	chain := func(name, steps string) string {
		t.Helper()
		return api.json(http.MethodPost, "/api/v1/escalation-chains", `{"name":"`+name+`","steps":`+steps+`}`,
			http.StatusCreated)["id"].(string)
	}
	chainEntries := func(ids ...string) []map[string]string {
		out := []map[string]string{}
		for _, id := range ids {
			out = append(out, map[string]string{"chain_id": id})
		}
		return out
	}
	var profiles struct {
		Items []struct {
			ID     string         `json:"id"`
			Policy map[string]any `json:"policy"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	paging := func() map[string]any {
		for _, p := range profiles.Items {
			if p.ID == "paging" {
				b, _ := json.Marshal(p.Policy)
				var out map[string]any
				_ = json.Unmarshal(b, &out)
				return out
			}
		}
		t.Fatalf("no profile paging in %+v", profiles.Items)
		return nil
	}
	route := func(name, category string, dests []string, toTeams bool, chains []string,
		edit func(map[string]any)) string {
		t.Helper()
		entries := []map[string]string{}
		for _, d := range dests {
			entries = append(entries, map[string]string{"destination_id": d, "severity_condition": "any"})
		}
		policy := paging()
		if edit != nil {
			edit(policy)
		}
		b, _ := json.Marshal(map[string]any{"name": name, "group_key": []string{"alertname", "system"},
			"deliver_to_teams": toTeams, "run_team_chains": toTeams, "destination_entries": entries,
			"chain_entries": chainEntries(chains...), "policy": policy,
			"matchers": []map[string]string{{"label": "category", "op": "=", "value": category}}})
		return api.json(http.MethodPost, "/api/v1/routes", string(b), http.StatusCreated)["id"].(string)
	}
	labels := func(category, system, team string) string {
		l := map[string]string{"category": category, "system": system, "severity": "warning", "cluster": system}
		if team != "" {
			l["team"] = team
		}
		return mustJSON(l)
	}
	fire := func(group, alertname, category, team string) string {
		t.Helper()
		e.group(group, alertname)
		e.alert(group, "a", labels(category, group, team), "")
		e.notify(group, "first notification")
		return e.groupOf(group)
	}
	const windows = "/api/v1/maintenance-windows"
	// open opens a window on the object from now for length and returns its end.
	open := func(objectType, id string, length time.Duration) time.Time {
		t.Helper()
		now := readClock(t, rep).Now.UTC().Truncate(time.Second)
		api.json(http.MethodPost, windows, fmt.Sprintf(`{"object":{"type":%q,"id":%q},"start":%q,"end":%q}`,
			objectType, id, now.Format(time.RFC3339), now.Add(length).Format(time.RFC3339)), http.StatusCreated)
		return now.Add(length)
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
	pastEnd := func(end time.Time) {
		t.Helper()
		advance(t, rep, int(end.Sub(readClock(t, rep).Now).Seconds())+90)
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
	chainsOf := func(g string) int {
		t.Helper()
		cs, _ := rs.chains(g)
		return len(cs)
	}
	stepTimers := func(g string) int64 {
		return h.count(t, `SELECT count(*) FROM timers t JOIN escalation_runs x ON x.id = t.escalation_run_id
			JOIN alert_groups a ON a.id = x.alert_group_id WHERE a.public_id = '`+g+`'`)
	}
	ruleRuns := func(g, state string) int64 {
		return h.count(t, `SELECT count(*) FROM notification_rule_runs x JOIN alert_groups a ON a.id = x.alert_group_id
			WHERE a.public_id = '`+g+`' AND x.state = '`+state+`'`)
	}
	ackTimer := func(g, startedAt string) int64 {
		return h.count(t, `SELECT count(*) FROM alert_groups a JOIN timers t ON t.alert_group_id = a.id
			AND t.kind = 'ack_timeout' WHERE a.public_id = '`+g+`' AND a.ack_timeout_started_at = `+startedAt+`
			AND t.deadline = a.ack_timeout_started_at + interval '15 minutes' AND t.notice_number = 1`)
	}
	noAckTimer := func(g string) int64 {
		return h.count(t, `SELECT count(*) FROM alert_groups a WHERE a.public_id = '`+g+`'
			AND a.ack_timeout_started_at IS NULL AND NOT EXISTS (SELECT 1 FROM timers t WHERE t.alert_group_id = a.id
			AND t.kind = 'ack_timeout')`)
	}
	endedAt := `(SELECT te.at FROM timeline_entries te WHERE te.alert_group_id = a.id AND te.event = 'maintenance_ended'
		ORDER BY te.event_seq DESC LIMIT 1)`

	// C-34.AC-9: the chain of payments — Page petr importantly, wait 10 minutes, call petr — waits at step 2.
	cp := chain("payments", `[{"kind":"page_people","user_ids":["`+petr.id+`"],"importance":"important"},`+
		`{"kind":"wait","wait_seconds":600},{"kind":"call","call_target":"people","user_ids":["`+petr.id+`"]}]`)
	rp := route("Payments", "payments", []string{dest}, false, []string{cp}, nil)
	g := fire("m1", "PaymentsDown", "payments", "")
	rs.waitSummary("the chain at step 2", g, "payments/2/running")
	eventually(t, "the Page of step 1 and the rule run it started", func() bool {
		return mentions(g) == 1 && ruleRuns(g, "running") == 1
	})
	end := open("route", rp, 30*time.Minute)
	waitKept(true, g)
	rs.waitSummary("the chain stopped", g, "payments/-/stopped")
	if runs := rs.chainRuns(cp); len(runs) != 1 || runs[0].StoppedBy == nil || runs[0].StoppedBy.Command != "started_over" ||
		runs[0].StoppedBy.Actor != nil {
		t.Errorf("the run when kept back %+v", runs)
	}
	if n := ruleRuns(g, "stopped"); n != 1 || ruleRuns(g, "running") != 0 || stepTimers(g) != 0 {
		t.Errorf("the rule runs stopped %d, running %d, step timers %d", n, ruleRuns(g, "running"), stepTimers(g))
	}
	if _, unclaimed := rs.chains(g); unclaimed || e.alertGroup(g)["status"] != "firing" {
		t.Errorf("kept back: unclaimed %v, %v", unclaimed, e.alertGroup(g)["status"])
	}
	// Past step 3 and the later Mention of petr's rule: nothing is made while it is kept back.
	advance(t, rep, 660)
	if n, m := callsOf(g), mentions(g); n != 0 || m != 1 || e.callPagesOf(g) != "" {
		t.Errorf("while kept back: %d calls, %d Mentions, pages %q", n, m, e.callPagesOf(g))
	}
	pastEnd(end)
	waitKept(false, g)
	rs.waitSummary("the chain started over and waits at step 2 again", g, "payments/2/running")
	eventually(t, "step 1 again", func() bool { return mentions(g) == 2 })
	if n := h.count(t, `SELECT count(*) FROM escalation_runs x JOIN alert_groups a ON a.id = x.alert_group_id
		WHERE a.public_id = '`+g+`' AND a.chain_generation = 2 AND x.generation = 2 AND x.started_at = `+endedAt); n != 1 {
		t.Errorf("%d runs started over at the end of the window", n)
	}
	eventually(t, "the Thread reply of the end", func() bool {
		return e.countIn(fakemattermost.ChannelPaymentsCritical, replyEnded) == 1
	})
	advance(t, rep, 600)
	eventually(t, "the call of step 3 after the start-over", func() bool { return callsOf(g) == 1 })
	if m := mentions(g); m < 2 || m > 3 {
		t.Errorf("%d Mentions after the start-over", m)
	}

	// C-30.FR-4: a call that waits within gateway.combine_window is not sent once a window keeps its Alert Group back;
	// the Alert Group whose call went keeps its Assignee petr and stays Unclaimed.
	advance(t, rep, 61)
	cc := chain("combo", `[{"kind":"call","call_target":"people","user_ids":["`+petr.id+`"]}]`)
	rc := route("Combo", "combo", []string{dest}, false, []string{cc}, nil)
	a0 := fire("m2", "ComboFirst", "combo", "")
	eventually(t, "the first call of combo", func() bool { return callsOf(a0) == 1 })
	e.waitAssignees(a0, "petr")
	eventually(t, "the first Alert Group of combo unclaimed", func() bool {
		_, u := rs.chains(a0)
		return u
	})
	before := len(e.calls())
	a1 := fire("m3", "ComboSecond", "combo", "")
	eventually(t, "the Page of the second in the waiting call", func() bool { return e.callPagesOf(a1) == "pending:-" })
	open("route", rc, 30*time.Minute)
	waitKept(true, a0, a1)
	advance(t, rep, 61)
	eventually(t, "the waiting call ended unsent", func() bool { return e.callPagesOf(a1) == "not_delivered:-" })
	if n := len(e.calls()); n != before {
		t.Errorf("%d calls about a kept-back alert group", n-before)
	}
	if got, _ := e.assigneesOf(a0); !slices.Equal(got, []string{"petr"}) {
		t.Errorf("the assignees of the first while kept back %v", got)
	}
	if _, u := rs.chains(a0); !u {
		t.Error("the first is no longer unclaimed while kept back")
	}
	// The window closes early: both start their chain over, whose calls go together once gateway.combine_window has
	// passed, before the next window's end, so that its call is the only one then.
	var active struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, windows+"?object_type=route&object_id="+rc+"&state=active", ""), &active)
	for _, w := range active.Items {
		api.json(http.MethodPost, windows+"/"+w.ID+"/end", "", http.StatusOK)
	}
	waitKept(false, a0, a1)
	eventually(t, "the pages of the start-over of combo", func() bool {
		return strings.Count(e.callPagesOf(a0), ",") == 1 && strings.Count(e.callPagesOf(a1), ",") == 1
	})
	// The two Pages go in one call or, when the first went before the second came, in two, the second
	// gateway.combine_window after the first: the clock moves on until the sender has nothing due.
	busy := func() bool {
		now := readClock(t, rep).Now.UTC().Format(time.RFC3339Nano)
		return h.count(t, `SELECT count(*) FROM gateway_calls WHERE state = 'sending'
			OR (state = 'waiting' AND (not_before IS NULL OR not_before <= '`+now+`'))`) > 0
	}
	for i := 0; i < 3 && (callsOf(a0) != 2 || callsOf(a1) != 1); i++ {
		advance(t, rep, 61)
		eventually(t, "the gateway sender", func() bool { return !busy() })
	}
	if n0, n1 := callsOf(a0), callsOf(a1); n0 != 2 || n1 != 1 {
		t.Fatalf("the calls of the start-over of combo: %d and %d", n0, n1)
	}

	// C-34.AC-6: a Route with a chain and no Destination; its Alert Group created during a window starts no chain
	// until the end, and then calls.
	advance(t, rep, 61)
	cn := chain("nodest", `[{"kind":"call","call_target":"people","user_ids":["`+petr.id+`"]}]`)
	rn := route("NoDest", "nodest", nil, false, []string{cn}, nil)
	endN := open("route", rn, 30*time.Minute)
	waitKept(false, g)
	gn := fire("m4", "NoDestination", "nodest", "")
	if !keptBack(gn) {
		t.Fatalf("%s is not kept back", gn)
	}
	advance(t, rep, 120)
	if n, c := callsOf(gn), chainsOf(gn); n != 0 || c != 0 {
		t.Errorf("while kept back: %d calls, %d chains", n, c)
	}
	pastEnd(endN)
	waitKept(false, gn)
	eventually(t, "the call without a Destination after the window", func() bool { return callsOf(gn) == 1 })
	rs.waitSummary("its chain ran out", gn, "nodest/-/ran_out")

	// C-34.AC-5: no chain applies; the ack timeout of the published one stops and starts over at the end, and the one
	// created during the window has its first notice 15 minutes after its first Publication.
	ra := route("AckOnly", "ackonly", []string{dest}, false, nil, nil)
	d1 := fire("m5", "AckBefore", "ackonly", "")
	eventually(t, "the ack timeout of the published one", func() bool {
		return ackTimer(d1, "a.first_published_at") == 1
	})
	endA := open("route", ra, 30*time.Minute)
	waitKept(true, d1)
	eventually(t, "its ack timeout stopped", func() bool { return noAckTimer(d1) == 1 })
	d2 := fire("m6", "AckDuring", "ackonly", "")
	if !keptBack(d2) || noAckTimer(d2) != 1 {
		t.Fatalf("the one created during the window: kept back %v", keptBack(d2))
	}
	pastEnd(endA)
	waitKept(false, d1, d2)
	eventually(t, "the ack timeouts after the window", func() bool {
		return ackTimer(d1, endedAt) == 1 && ackTimer(d2, "a.first_published_at") == 1
	})
	if n := h.count(t, `SELECT count(*) FROM alert_groups a WHERE a.public_id = '`+d2+`'
		AND a.first_published_at >= `+endedAt); n != 1 {
		t.Error("the first publication of the one created during the window is before the end")
	}

	// C-34.AC-14: the outgoing webhook in events mode as the only Destination.
	advance(t, rep, 61)
	ch := chain("hooked", `[{"kind":"call","call_target":"people","user_ids":["`+petr.id+`"]}]`)
	rh := route("Hooked", "hooked", []string{hook}, false, []string{ch}, nil)
	rha := route("HookedAck", "hookedack", []string{hook}, false, nil, nil)
	endH := open("route", rh, 30*time.Minute)
	open("route", rha, 30*time.Minute)
	h1, h2 := fire("m7", "Hooked", "hooked", ""), fire("m8", "HookedAck", "hookedack", "")
	eventually(t, "the created events at the outgoing webhook", func() bool {
		n := 0
		for _, x := range e.received("mchains") {
			if x.Body.Event == "created" && (x.Body.AlertGroup.ID == h1 || x.Body.AlertGroup.ID == h2) {
				n++
			}
		}
		return n == 2
	})
	advance(t, rep, 120)
	if n, c := callsOf(h1), chainsOf(h1); n != 0 || c != 0 || noAckTimer(h2) != 1 || !keptBack(h1) || !keptBack(h2) {
		t.Errorf("while kept back: %d calls, %d chains, the ack timeout %d", n, c, noAckTimer(h2))
	}
	pastEnd(endH)
	waitKept(false, h1, h2)
	eventually(t, "the call of the events-mode route after the window", func() bool { return callsOf(h1) == 1 })
	eventually(t, "the ack timeout of the events-mode route from the end", func() bool {
		return ackTimer(h2, "a.first_published_at") == 1
	})
	if n := h.count(t, `SELECT count(*) FROM alert_groups a WHERE a.public_id = '`+h2+`'
		AND a.first_published_at >= `+endedAt); n != 1 {
		t.Error("the ack timeout of the events-mode route runs from the created event")
	}

	// C-34.AC-10: Reminders and auto-unacknowledge.
	rr := route("Remind", "remind", []string{dest}, false, nil, func(p map[string]any) {
		p["auto_unacknowledge"] = true
		p["reminders"] = map[string]any{"enabled": true, "first_interval_seconds": 14400, "cap_seconds": 86400}
	})
	f := fire("m9", "Remind", "remind", "")
	eventually(t, "the publication of the acknowledged one", func() bool {
		return h.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = '`+f+`'
			AND first_published_at IS NOT NULL`) == 1
	})
	if out := e.command(f, "acknowledge"); out != "done" {
		t.Fatalf("acknowledge = %s", out)
	}
	ackAt := readClock(t, rep).Now
	at := func(hours float64) {
		t.Helper()
		advance(t, rep, int(ackAt.Add(time.Duration(hours*float64(time.Hour))).Sub(readClock(t, rep).Now).Seconds())+1)
	}
	reminders := func() string {
		return h.text(t, `SELECT coalesce(string_agg(te.notice_number::text, ',' ORDER BY te.event_seq), '')
			FROM timeline_entries te JOIN alert_groups a ON a.id = te.alert_group_id
			WHERE a.public_id = '`+f+`' AND te.event = 'reminder'`)
	}
	at(4)
	eventually(t, "reminder 1", func() bool { return reminders() == "1" })
	at(5)
	endR := open("route", rr, 15*time.Hour)
	waitKept(true, f)
	at(12)
	eventually(t, "the reminder timer moved past reminder 2", func() bool {
		return h.count(t, `SELECT count(*) FROM timers t JOIN alert_groups a ON a.id = t.alert_group_id
			WHERE a.public_id = '`+f+`' AND t.kind = 'reminder' AND t.notice_number = 3`) == 1
	})
	if got := reminders(); got != "1" {
		t.Errorf("reminders while kept back %q", got)
	}
	pastEnd(endR)
	waitKept(false, f)
	at(28)
	eventually(t, "reminder 3 as scheduled", func() bool { return reminders() == "1,3" })
	if s := e.alertGroup(f)["status"]; s != "acknowledged" {
		t.Errorf("auto-unacknowledged at reminder 3: %v", s)
	}
	at(52)
	eventually(t, "the auto-unacknowledge after reminder 3", func() bool {
		return e.alertGroup(f)["status"] == "firing"
	})

	// C-34.AC-8: a Team in a window joins an Alert Group whose Route chain runs.
	team := func(slug string) string {
		t.Helper()
		return api.json(http.MethodPost, "/api/v1/teams", `{"name":"`+slug+`","slug":"`+slug+`",`+
			`"own_working_hours":false,"destination_entries":[]}`, http.StatusCreated)["id"].(string)
	}
	// payments, in no window, is the Team whose Alert releases the Alert Group of search below.
	ts := team("search")
	team("payments")
	cs := chain("search", `[{"kind":"page_people","user_ids":["`+petr.id+`"]}]`)
	rs.putTeam(ts, func(m map[string]any) { m["chain_entries"] = chainEntries(cs) })
	ct := chain("teams", `[{"kind":"page_people","user_ids":["`+petr.id+`"]},{"kind":"wait","wait_seconds":600},`+
		`{"kind":"call","call_target":"people","user_ids":["`+petr.id+`"]}]`)
	route("Teams", "teams", []string{dest}, true, []string{ct}, nil)
	endT := open("team", ts, 2*time.Hour)
	advance(t, rep, 61)
	j := fire("m10", "TeamsDown", "teams", "")
	rs.waitSummary("the route chain at step 2", j, "teams/2/running")
	e.alert("m10", "b", labels("teams", "m10", "search"), "")
	e.notify("m10", "an alert of search")
	rs.waitSummary("the team's chain beside the route's", j, "search/-/ran_out", "teams/2/running")
	if keptBack(j) {
		t.Error("a joining team kept it back")
	}
	advance(t, rep, 600)
	eventually(t, "the call of the route chain", func() bool { return callsOf(j) == 1 })
	if got := rs.skipped(j); len(got) != 0 {
		t.Errorf("steps skipped %v", got)
	}
	// An Alert Group of search alone is kept back; a Team that joins releases it, and its chains start at its
	// Publication.
	k := fire("m11", "SearchDown", "teams", "search")
	waitKept(true, k)
	if c := chainsOf(k); c != 0 {
		t.Errorf("%d chains while kept back", c)
	}
	e.alert("m11", "b", labels("teams", "m11", "payments"), "")
	e.notify("m11", "an alert of payments")
	waitKept(false, k)
	rs.waitSummary("the chains at its publication", k, "search/-/ran_out", "teams/2/running")
	if n := h.count(t, `SELECT count(*) FROM alert_groups a WHERE a.public_id = '`+k+`'
		AND a.first_published_at IS NOT NULL AND (SELECT min(x.started_at) FROM escalation_runs x
		WHERE x.alert_group_id = a.id) >= a.first_published_at`); n != 1 {
		t.Error("the chains of the released one started before its publication")
	}
	pastEnd(endT)

	for _, x := range h.Replicas {
		out := x.Output()
		for _, s := range e.secrets {
			if strings.Contains(out, s) {
				t.Errorf("a contact or code in the log of %s", x.App)
			}
		}
	}
}
