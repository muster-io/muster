// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
)

// removal drives the checks of S-199 (C-36.FR-6, FR-7): the helpers of mm, the Mattermost Connection conn, the policy
// of the Paging profile, and Alice, a Responder linked to the fake Mattermost account alice, by id and web session.
type removal struct {
	*mm
	conn    string
	paging  map[string]any
	alice   string
	session *agent
}

func (e *removal) on(t *testing.T) *removal {
	c := *e
	c.mm = e.mm.on(t)
	return &c
}

// route creates the Route name for team=name with the Group key [alertname, cluster], delivering to the Destinations
// and running the chains, with the Paging policy and new_alerts_remove_ack on, changed further by edit.
func (e *removal) route(name string, dests, chains []string, edit func(p map[string]any)) {
	e.t.Helper()
	policy := maps.Clone(e.paging)
	policy["new_alerts_remove_ack"] = true
	if edit != nil {
		edit(policy)
	}
	entries, chainEntries := []map[string]string{}, []map[string]string{}
	for _, d := range dests {
		entries = append(entries, map[string]string{"destination_id": d, "severity_condition": "any"})
	}
	for _, c := range chains {
		chainEntries = append(chainEntries, map[string]string{"chain_id": c})
	}
	body, _ := json.Marshal(map[string]any{"name": name, "group_key": []string{"alertname", "cluster"},
		"matchers": []map[string]string{{"label": "team", "op": "=", "value": name}}, "destination_entries": entries,
		"chain_entries": chainEntries, "policy": policy})
	e.api.json(http.MethodPost, "/api/v1/routes", string(body), http.StatusCreated)
}

// alertLabels are the labels of an Alert of the Route team in the cluster, of the service, at the severity.
func alertLabels(team, cluster, service, severity string) string {
	b, _ := json.Marshal(map[string]string{"team": team, "cluster": cluster, "service": service,
		"severity": severity})
	return string(b)
}

// acknowledged starts the Alert Group of the cluster with a warning Alert of the service api on the Route team, waits
// for its first Publication, has Alice acknowledge it and returns it.
func (e *removal) acknowledged(team, cluster, alertname string) string {
	e.t.Helper()
	e.group(cluster, alertname)
	e.alert(cluster, "api", alertLabels(team, cluster, "api", "warning"), "")
	e.notify(cluster, "first notification")
	g := e.groupOf(cluster)
	eventually(e.t, "the first publication of "+g, func() bool {
		return e.h.count(e.t, `SELECT count(*) FROM alert_groups WHERE public_id = '`+g+
			`' AND first_published_at IS NOT NULL`) == 1
	})
	if s := e.session.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/acknowledge", "",
		http.StatusOK)["alert_group"].(map[string]any)["status"]; s != "acknowledged" {
		e.t.Fatalf("acknowledge %s = %v", g, s)
	}
	return g
}

// join has a new Alert of another service, web, join the Alert Group of the cluster on the Route team.
func (e *removal) join(team, cluster, severity string) {
	e.t.Helper()
	e.alert(cluster, "web", alertLabels(team, cluster, "web", severity), "")
	e.notify(cluster, "another service")
}

// statusOwner is the status of the Alert Group and the login of its Owner, as the Verification reads them.
func (e *removal) statusOwner(g string) string {
	e.t.Helper()
	v := e.alertGroup(g)
	b, _ := json.Marshal(map[string]any{"status": v["status"], "owner": v["owner"]})
	return string(b)
}

// removalEntry is an alerts_added of the Timeline as the Verification reads it.
type removalEntry struct {
	L string   `json:"l"`
	M []string `json:"m"`
	F string   `json:"f"`
	T string   `json:"t"`
	P string   `json:"p"`
	R string   `json:"r"`
}

// lastAdded is the last alerts_added of g: its loudness, Mentions, the status it changed, its previous Owner's login
// and its reason code.
func (e *removal) lastAdded(g string) removalEntry {
	e.t.Helper()
	var page struct {
		Items []struct {
			Event         string   `json:"event"`
			Loudness      string   `json:"loudness"`
			Mentions      []string `json:"mentions"`
			FromStatus    string   `json:"from_status"`
			ToStatus      string   `json:"to_status"`
			ReasonCode    string   `json:"reason_code"`
			PreviousOwner *struct {
				Login string `json:"login"`
			} `json:"previous_owner"`
		} `json:"items"`
	}
	decode(e.t, e.api.do(http.MethodGet, "/api/v1/alert-groups/"+g+"/timeline?kind=alerts&order=asc&limit=200", ""),
		&page)
	var out removalEntry
	for _, x := range page.Items {
		if x.Event == "alerts_added" {
			out = removalEntry{L: x.Loudness, M: x.Mentions, F: x.FromStatus, T: x.ToStatus, R: x.ReasonCode}
			if x.PreviousOwner != nil {
				out.P = x.PreviousOwner.Login
			}
		}
	}
	return out
}

// rows are the lifecycle entries of g of the kinds, oldest first, as event/loudness/mentions.
func (e *removal) rows(g, kinds string) []string {
	e.t.Helper()
	var page struct {
		Items []struct {
			Event    string   `json:"event"`
			Loudness string   `json:"loudness"`
			Mentions []string `json:"mentions"`
		} `json:"items"`
	}
	decode(e.t, e.api.do(http.MethodGet, "/api/v1/alert-groups/"+g+"/timeline?limit=200&order=asc&kind="+kinds, ""),
		&page)
	out := []string{}
	for _, x := range page.Items {
		if x.Event != "" {
			out = append(out, x.Event+"/"+x.Loudness+"/"+strings.Join(x.Mentions, ","))
		}
	}
	return out
}

// waitRows waits until the entries of g of the kinds are want.
func (e *removal) waitRows(g, kinds string, want ...string) {
	e.t.Helper()
	var got []string
	eventually(e.t, "the entries "+strings.Join(want, " ")+" of "+g, func() bool {
		got = e.rows(g, kinds)
		return slices.Equal(got, want)
	})
}

// reply waits for the Thread reply under the Root message of g in the channel that contains s and returns it, without
// zero-width spaces.
func (e *removal) reply(g, channel, s string) string {
	e.t.Helper()
	var got string
	eventually(e.t, "a reply with "+s, func() bool {
		for _, p := range e.replies(e.rootIn(e.number(g), channel).ID) {
			if m := strings.ReplaceAll(p.Message, zeroWidth, ""); strings.Contains(m, s) {
				got = m
			}
		}
		return got != ""
	})
	return got
}

// TestNewAlertsRemoveAck is S-199 against `muster dev`, as its Verification: on the Route "payments-critical" with
// new_alerts_remove_ack on and a chain that Pages Alice, a new Alert of another service joining the Alert Group she
// acknowledged makes it firing without an Owner, the first acknowledgement still hers; its alerts_added is Loud with
// [owner, new_alerts], from acknowledged to firing, her as the previous Owner and the reason code new_alerts; the fake
// Mattermost server gets the Thread reply "New Alerts arrived; the acknowledgement of alice is removed" mentioning
// @alice, the Root message shows Ack again, the chain starts over with a new paged at step 1, whose Page fills the
// Assignees the acknowledgement cleared, and nothing goes to the Audit log; her next Acknowledge is an acknowledged
// (C-36.FR-6, FR-7, C-36.AC-5, AC-6). Beyond it: without a chain the ack timeout notice comes 15 minutes later, no
// Reminder follows and the Alert Group becomes Unclaimed again; with the setting off new Alerts stay Quiet and the
// acknowledgement stays; with new_alerts off the removal mentions the Owner alone; a Replacement, a Continuation, a
// new Alert in a snoozed Alert Group and a Reopen into acknowledged leave the status as it was; the rise to Urgent is
// checked first (C-36.AC-7).
func TestNewAlertsRemoveAck(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	base := newMM(t, h, r)
	withoutTeamLabel(base.api)
	admin := newAgentSignedIn(t, r)
	alice, session := pagedPerson(t, admin, r.App, "alice")
	conn := base.connection(200)
	base.linkMattermost(session, conn, fakemattermost.AliceUsername, fakemattermost.AliceUserID)
	var profiles struct {
		Items []struct {
			ID     string         `json:"id"`
			Policy map[string]any `json:"policy"`
		} `json:"items"`
	}
	decode(t, base.api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	e := &removal{mm: base, conn: conn, alice: alice, session: session}
	for _, p := range profiles.Items {
		if p.ID == "paging" {
			e.paging = p.Policy
		}
	}

	t.Run("the verification", func(t *testing.T) {
		e := e.on(t)
		const channel = fakemattermost.ChannelPaymentsCritical
		dest := e.destination("payments-critical", e.conn, channel, allChannel, 100)
		chain := e.api.json(http.MethodPost, "/api/v1/escalation-chains", `{"name":"payments","steps":[`+
			`{"kind":"page_people","user_ids":["`+e.alice+`"],"importance":"normal"}]}`, http.StatusCreated)["id"].(string)
		e.route("payments-critical", []string{dest}, []string{chain}, nil)
		e.group("p1", "PaymentsDown")
		e.alert("p1", "api", alertLabels("payments-critical", "p1", "api", "warning"), "")
		e.notify("p1", "first notification")
		g := e.groupOf("p1")
		e.waitAssignees(g, "alice")
		e.session.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/acknowledge", "", http.StatusOK)
		e.waitAssignees(g)
		e.join("payments-critical", "p1", "warning")
		if got := e.statusOwner(g); got != `{"owner":null,"status":"firing"}` {
			t.Errorf("after the new alert %s", got)
		}
		if got := e.h.text(t, `SELECT (first_acknowledged_by_user_id = (SELECT id FROM users WHERE login = 'alice'))::text
			FROM alert_groups WHERE public_id = '`+g+`'`); got != "true" {
			t.Errorf("the first acknowledgement is alice's: %s", got)
		}
		want := removalEntry{L: "loud", M: []string{"owner", "new_alerts"}, F: "acknowledged", T: "firing", P: "alice",
			R: "new_alerts"}
		if got := e.lastAdded(g); !removalEqual(got, want) {
			t.Errorf("the removal %+v, want %+v", got, want)
		}
		reply := e.reply(g, channel, "New Alerts arrived; the acknowledgement of alice is removed")
		if !strings.HasPrefix(reply, "@"+fakemattermost.AliceUsername+" @channel\n") || !strings.Contains(reply,
			"service: web") {
			t.Errorf("the reply %q", reply)
		}
		t.Logf("the reply of the removal: %q", reply)
		var buttons []string
		eventually(t, "Ack on the root message", func() bool {
			buttons = labels(e.rootIn(e.number(g), channel))
			return slices.Contains(buttons, "Ack") && !slices.Contains(buttons, "Unack")
		})
		t.Logf("the buttons of the root message: %q", buttons)
		e.waitAssignees(g, "alice")
		var paged []string
		eventually(t, "the page of the second start", func() bool {
			paged = e.pageEntries(g, "paged")
			return len(paged) == 2
		})
		t.Logf("the escalation entries of %s: %v", g, paged)
		if n := e.h.count(t, `SELECT count(*) FROM timeline_entries te JOIN alert_groups ag ON ag.id = te.alert_group_id
			WHERE ag.public_id = '`+g+`' AND te.event = 'paged' AND te.step_number = 1`); n != 2 {
			t.Errorf("%d pages at step 1, want one in each start", n)
		}
		if got := e.h.text(t, `SELECT string_agg(action, ',' ORDER BY id) FROM audit_log
			WHERE resource_public_id = '`+g+`'`); got != "alert_group.acknowledged" {
			t.Errorf("the audit log of %s: %s", g, got)
		}
		e.session.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/acknowledge", "", http.StatusOK)
		if got := e.rows(g, "status"); got[len(got)-1] != "acknowledged/quiet/" || slices.ContainsFunc(got,
			func(s string) bool { return strings.HasPrefix(s, "takeover/") }) {
			t.Errorf("alice acknowledges again: %v", got)
		}
	})

	t.Run("the ack timeout and the reminders without a chain", func(t *testing.T) {
		e := e.on(t)
		dest := e.destination("payments-notice", e.conn, fakemattermost.ChannelPaymentsNotice, allChannel, 100)
		e.route("payments-nochain", []string{dest}, nil, nil)
		g := e.acknowledged("payments-nochain", "q1", "QueueDown")
		advance(t, r, 4*3600)
		e.waitRows(g, "timers", "reminder/loud/owner")
		e.join("payments-nochain", "q1", "warning")
		if got := e.statusOwner(g); got != `{"owner":null,"status":"firing"}` {
			t.Fatalf("after the new alert %s", got)
		}
		if n := e.h.count(t, `SELECT count(*) FROM timers tm JOIN alert_groups ag ON ag.id = tm.alert_group_id
			WHERE ag.public_id = '`+g+`' AND tm.kind = 'reminder'`); n != 0 {
			t.Errorf("%d reminder timers after the removal", n)
		}
		// The business clock also follows real time: ten seconds short of 15 minutes leave room for the requests.
		advance(t, r, 890)
		if got := e.rows(g, "timers"); !slices.Equal(got, []string{"reminder/loud/owner"}) {
			t.Errorf("a notice before 15 minutes: %v", got)
		}
		if n := e.h.count(t, `SELECT count(*) FROM timers tm JOIN alert_groups ag ON ag.id = tm.alert_group_id
			WHERE ag.public_id = '`+g+`' AND tm.kind = 'ack_timeout' AND tm.notice_number = 1
			AND tm.deadline = ag.ack_timeout_started_at + interval '15 minutes'`); n != 1 {
			t.Errorf("%d ack timeout timers 15 minutes after the removal", n)
		}
		advance(t, r, 10)
		e.waitRows(g, "timers", "reminder/loud/owner", "ack_timeout/loud/ack_timeout")
		advance(t, r, 4*3600)
		eventually(t, g+" to be unclaimed", func() bool { return e.alertGroup(g)["unclaimed"] == true })
		got := e.rows(g, "timers")
		if slices.Contains(got[1:], "reminder/loud/owner") || got[len(got)-1] != "unclaimed/quiet/" {
			t.Errorf("after the removal %v", got)
		}
		t.Logf("the timer entries of %s: %v", g, got)
	})

	t.Run("the setting off and new_alerts off", func(t *testing.T) {
		e := e.on(t)
		const channel = fakemattermost.ChannelSearchNotice
		dest := e.destination("search-notice", e.conn, channel, allChannel, 100)
		e.route("removal-off", []string{dest}, nil, func(p map[string]any) { p["new_alerts_remove_ack"] = false })
		off := e.acknowledged("removal-off", "o1", "SearchDown")
		e.join("removal-off", "o1", "warning")
		if got := e.statusOwner(off); !strings.Contains(got, `"login":"alice"`) ||
			!strings.Contains(got, `"status":"acknowledged"`) {
			t.Errorf("the setting off %s", got)
		}
		if got := e.lastAdded(off); !removalEqual(got, removalEntry{L: "quiet", M: []string{}}) {
			t.Errorf("new alerts with the setting off %+v", got)
		}
		e.route("new-alerts-quiet", []string{dest}, nil, func(p map[string]any) {
			p["loud_events"] = []string{"new_alert_group", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent",
				"storm_started"}
		})
		quiet := e.acknowledged("new-alerts-quiet", "o2", "IndexLag")
		e.join("new-alerts-quiet", "o2", "warning")
		want := removalEntry{L: "loud", M: []string{"owner"}, F: "acknowledged", T: "firing", P: "alice",
			R: "new_alerts"}
		if got := e.lastAdded(quiet); !removalEqual(got, want) {
			t.Errorf("the removal with new_alerts off %+v, want %+v", got, want)
		}
		if reply := e.reply(quiet, channel, "New Alerts arrived"); !strings.HasPrefix(reply,
			"@"+fakemattermost.AliceUsername+"\n") {
			t.Errorf("the reply with new_alerts off %q", reply)
		}
	})

	t.Run("what leaves the status", func(t *testing.T) {
		e := e.on(t)
		dest := e.destination("infra-notice", e.conn, fakemattermost.ChannelInfraNotice, nil, 100)
		e.route("neighbours", []string{dest}, nil, nil)
		g := e.acknowledged("neighbours", "n1", "Neighbours")
		// A Replacement: the Alert api goes, the same one on another pod comes.
		e.fake(http.MethodDelete, e.fam+"/groups/n1/alerts/api", "")
		pod := `{"team":"neighbours","cluster":"n1","service":"api","severity":"warning","pod":"p2"}`
		e.alert("n1", "api2", pod, "")
		e.notify("n1", "replaced")
		e.waitRows(g, "alerts", "alert_replaced/quiet/")
		// A Continuation.
		e.alert("n1", "api2", pod, `,"starts_at":"now"`)
		e.notify("n1", "repeat interval elapsed")
		e.waitRows(g, "alerts", "alert_replaced/quiet/", "alert_continued/quiet/")
		if got := e.statusOwner(g); !strings.Contains(got, `"status":"acknowledged"`) {
			t.Errorf("after a replacement and a continuation %s", got)
		}
		// A new Alert in a snoozed Alert Group.
		until := readClock(t, r).Now.Add(time.Hour).UTC().Format(time.RFC3339)
		e.session.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/snooze", `{"until":"`+until+`"}`, http.StatusOK)
		e.join("neighbours", "n1", "warning")
		if got := e.statusOwner(g); !strings.Contains(got, `"status":"snoozed"`) {
			t.Errorf("snoozed %s", got)
		}
		// A Reopen into acknowledged keeps its Owner.
		ro := e.acknowledged("neighbours", "n2", "Reopens")
		e.alert("n2", "api", alertLabels("neighbours", "n2", "api", "warning"), `,"status":"resolved"`)
		e.notify("n2", "resolved")
		eventually(t, ro+" to resolve", func() bool { return e.alertGroup(ro)["status"] == "resolved" })
		e.join("neighbours", "n2", "warning")
		if got := e.statusOwner(ro); !strings.Contains(got, `"login":"alice"`) ||
			!strings.Contains(got, `"status":"acknowledged"`) {
			t.Errorf("reopened %s", got)
		}
	})

	t.Run("the rise to urgent first", func(t *testing.T) {
		e := e.on(t)
		dest := e.destination("infra-critical", e.conn, fakemattermost.ChannelInfraCritical, nil, 100)
		e.route("rises", []string{dest}, nil, nil)
		g := e.acknowledged("rises", "u1", "Rises")
		e.join("rises", "u1", "critical")
		e.waitRows(g, "alerts&kind=status", "created/loud/new_alert_group", "acknowledged/quiet/", "alerts_added/quiet/",
			"urgency_raised/loud/owner,rise_to_urgent")
		e.route("rises-keep", []string{dest}, nil, func(p map[string]any) { p["urgent_rise_removes_ack"] = false })
		k := e.acknowledged("rises-keep", "u2", "RisesKeep")
		e.join("rises-keep", "u2", "critical")
		e.waitRows(k, "alerts&kind=status", "created/loud/new_alert_group", "acknowledged/quiet/",
			"alerts_added/loud/owner,new_alerts", "urgency_raised/quiet/")
		if got := e.statusOwner(k); got != `{"owner":null,"status":"firing"}` {
			t.Errorf("urgent_rise_removes_ack off %s", got)
		}
	})
}

// removalEqual compares two entries of the Verification, an absent Mentions list as empty.
func removalEqual(a, b removalEntry) bool {
	if a.M == nil {
		a.M = []string{}
	}
	if b.M == nil {
		b.M = []string{}
	}
	return a.L == b.L && slices.Equal(a.M, b.M) && a.F == b.F && a.T == b.T && a.P == b.P && a.R == b.R
}
