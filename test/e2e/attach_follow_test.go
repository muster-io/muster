// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
)

// followEntry is a Timeline entry as the checks of following read it.
type followEntry struct {
	Kind        string   `json:"kind"`
	Event       string   `json:"event"`
	SystemEvent string   `json:"system_event"`
	Loudness    string   `json:"loudness"`
	Mentions    []string `json:"mentions"`
	FromStatus  *string  `json:"from_status"`
	ToStatus    *string  `json:"to_status"`
	Reason      *string  `json:"reason"`
	ReasonCode  *string  `json:"reason_code"`
	Owner       *struct {
		Login string `json:"login"`
	} `json:"owner"`
	PreviousOwner *struct {
		Login string `json:"login"`
	} `json:"previous_owner"`
	CausedBy *struct {
		Login string `json:"login"`
	} `json:"caused_by"`
	Main *struct {
		Number int `json:"number"`
	} `json:"main_alert_group"`
	Attached *struct {
		Number int `json:"number"`
	} `json:"attached_alert_group"`
	Actor struct {
		Kind      string `json:"kind"`
		Transport string `json:"transport"`
	} `json:"actor"`
}

// attachFollowEnv drives S-203 on the timers' setup: the Route databases (team db) with auto-unacknowledge and new
// Alerts that remove the acknowledgement, the Route payments (team pay), both with the Mattermost Destination alerts,
// and the Responders ivan and petr with tokens of their own, since the development clock moves by days.
type attachFollowEnv struct {
	*timersEnv
	ivan, petr patClient
	n          int
}

// pair fires a main Alert Group on databases and an Alert Group on payments, published, and ivan attaches the second
// to the first; it returns both and the cluster labels of their Alerts.
func (e *attachFollowEnv) pair() (main, attached, mc, ac string) {
	e.t.Helper()
	e.n++
	mc, ac = fmt.Sprintf("m%d", e.n), fmt.Sprintf("a%d", e.n)
	main = e.fire(mc, "PostgresPrimaryDown", "db", true)
	attached = e.fire(ac, "CheckoutLatencyHigh", "pay", true)
	e.ivan.json(http.MethodPost, "/api/v1/alert-groups/"+attached+"/attach", `{"main_alert_group_id":"`+main+`"}`,
		http.StatusOK)
	e.settle()
	return main, attached, mc, ac
}

// state is the status and the Owner's login of the Alert Group.
func (e *attachFollowEnv) state(id string) string {
	e.t.Helper()
	g := e.alertGroup(id)
	owner := "-"
	if o, ok := g["owner"].(map[string]any); ok {
		owner = fmt.Sprint(o["login"])
	}
	return fmt.Sprint(g["status"]) + " " + owner
}

// entries are the Timeline entries of the Alert Group, oldest first, of the kinds in query.
func (e *attachFollowEnv) entries(id, query string) []followEntry {
	e.t.Helper()
	var page struct {
		Items []followEntry `json:"items"`
	}
	decode(e.t, e.api.do(http.MethodGet, "/api/v1/alert-groups/"+id+"/timeline?order=asc&limit=500"+query, ""), &page)
	return page.Items
}

// followed are the status_followed entries of the Alert Group, oldest first.
func (e *attachFollowEnv) followed(id string) []followEntry {
	e.t.Helper()
	var out []followEntry
	for _, x := range e.entries(id, "&kind=status") {
		if x.Event == "status_followed" {
			out = append(out, x)
		}
	}
	return out
}

// lastFollowed checks that the last status_followed of the Alert Group is a Quiet system transition without Mentions
// naming the main Alert Group number to the status to, and returns it.
func (e *attachFollowEnv) lastFollowed(id string, main int, to string) followEntry {
	e.t.Helper()
	fs := e.followed(id)
	if len(fs) == 0 {
		e.t.Fatalf("no status_followed on %s", id)
	}
	x := fs[len(fs)-1]
	if x.ToStatus == nil || *x.ToStatus != to || x.Main == nil || x.Main.Number != main || x.Loudness != "quiet" ||
		len(x.Mentions) != 0 || x.Actor.Kind != "system" || x.Actor.Transport != "system" {
		e.t.Errorf("status_followed of %s %+v", id, x)
	}
	return x
}

// login is the login of a reference, empty for none.
func login(r *struct {
	Login string `json:"login"`
}) string {
	if r == nil {
		return ""
	}
	return r.Login
}

// TestAttachFollow is S-203 against `muster dev`, with the fake Alertmanager and Mattermost servers and the
// development clock: an attached Alert Group follows every change of its main Alert Group's status with status_followed
// by the system, Quiet, with the Owner and no Audit log entry of its own — Acknowledge (its first acknowledgement set),
// a Takeover, Snooze and the end of a Snooze, Unsnooze, Unacknowledge (no chain, ack timeout or Reminder of its own),
// auto-unacknowledge after two unanswered Reminders, a rise to critical and new Alerts that remove the
// acknowledgement, an Owner disabled (C-37.FR-5, C-37.AC-3); the other Commands on it are refused with
// alert_group_attached while a Note is taken (C-37.FR-9, C-37.AC-4); a new critical Alert in it records Quiet entries
// only and leaves it acknowledged (C-37.FR-7, C-37.AC-7); the main Alert Group resolved by hand resolves it with the same
// resolver and resolved_with, and its Alert is grouped again after the Grace period; an Unresolve attaches nothing; the
// system's resolve of the main Alert Group detaches it with the reason, and its own Alerts resolving resolve it and
// the main Alert Group records alert_group_detached (C-37.FR-6, C-37.AC-5).
func TestAttachFollow(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := &attachFollowEnv{timersEnv: &timersEnv{tgd: newTGD(t, h, r)}}
	ivanID, ivan := e.responder("ivan")
	_, petr := e.responder("petr")
	veraID, vera := e.responder("vera")
	e.ivan, e.petr = ivan, petr
	e.mmConn = e.connection(50)
	e.mmDest = e.destination("alerts", e.mmConn, fakemattermost.ChannelAlerts, map[string]string{"ack_timeout": "channel"},
		50)
	e.route("databases", "db", []string{e.mmDest}, func(p map[string]any) {
		p["auto_unacknowledge"], p["new_alerts_remove_ack"], p["urgent_rise_removes_ack"] = true, true, true
	})
	e.route("payments", "pay", []string{e.mmDest}, nil)
	until := func(d time.Duration) string {
		return `{"until":"` + readClock(t, r).Now.Add(d).UTC().Format(time.RFC3339) + `"}`
	}
	auditOf := func(id string) []string {
		var out []string
		for _, a := range strings.Split(h.text(t, `SELECT coalesce(string_agg(action, ',' ORDER BY id), '')
			FROM audit_log WHERE resource_public_id = '`+id+`'`), ",") {
			if a != "" {
				out = append(out, a)
			}
		}
		return out
	}

	// Acknowledge, a Takeover, Snooze, the end of a Snooze, Unsnooze and Unacknowledge of the main Alert Group.
	m, a, _, _ := e.pair()
	nm := e.number(m)
	e.ack(ivan, m)
	if got := e.state(a); got != "acknowledged ivan" {
		t.Fatalf("after the acknowledge %s", got)
	}
	if x := e.lastFollowed(a, nm, "acknowledged"); login(x.CausedBy) != "ivan" {
		t.Errorf("the acknowledge followed, caused by %q", login(x.CausedBy))
	}
	if got := h.text(t, `SELECT coalesce(first_acknowledged_by_user_id::text, '') FROM alert_groups
		WHERE public_id = '`+a+`'`); got != h.text(t, `SELECT id::text FROM users WHERE public_id = '`+ivanID+`'`) {
		t.Errorf("the first acknowledgement of the attached alert group by %q", got)
	}
	// The other Commands on it are refused; a Note is taken.
	for _, c := range []struct{ command, body string }{{"acknowledge", ""}, {"unacknowledge", ""}, {"resolve", `{}`},
		{"snooze", `{"no_end":true}`}, {"unsnooze", ""}} {
		p := petr.json(http.MethodPost, "/api/v1/alert-groups/"+a+"/"+c.command, c.body, http.StatusConflict)
		want := fmt.Sprintf("#%d follows #%d; act on #%d, or detach it first.", e.number(a), nm, nm)
		if p["code"] != "alert_group_attached" || p["detail"] != want ||
			p["related_alert_group"].(map[string]any)["id"] != m {
			t.Errorf("%s of the attached alert group = %v", c.command, p)
		}
	}
	petr.json(http.MethodPost, "/api/v1/alert-groups/"+a+"/notes", `{"body":"same cause"}`, http.StatusCreated)
	e.ack(petr, m)
	if x := e.lastFollowed(a, nm, "acknowledged"); login(x.Owner) != "petr" || login(x.PreviousOwner) != "ivan" {
		t.Errorf("the takeover followed %+v", x)
	}
	e.cmd(petr, m, "snooze", until(time.Hour))
	if got := e.state(a); got != "snoozed -" {
		t.Errorf("after the snooze %s", got)
	}
	e.adv(3700)
	if x := e.lastFollowed(a, nm, "firing"); x.FromStatus == nil || *x.FromStatus != "snoozed" ||
		x.ReasonCode == nil || *x.ReasonCode != "snooze_ended" {
		t.Errorf("the end of the snooze followed %+v", x)
	}
	e.cmd(petr, m, "snooze", `{"no_end":true}`)
	e.cmd(petr, m, "unsnooze", "")
	e.ack(ivan, m)
	e.cmd(petr, m, "unacknowledge", "")
	if got := e.state(a); got != "firing -" {
		t.Errorf("after the unacknowledge %s", got)
	}
	if x := e.lastFollowed(a, nm, "firing"); login(x.PreviousOwner) != "ivan" {
		t.Errorf("the unacknowledge followed %+v", x)
	}
	if n := h.count(t, `SELECT count(*) FROM timers t JOIN alert_groups g ON g.id = t.alert_group_id
		WHERE g.public_id = '`+a+`' AND t.kind IN ('ack_timeout', 'reminder', 'snooze_end')`); n != 0 {
		t.Errorf("following left %d timers of the attached alert group", n)
	}
	if got := auditOf(a); !slices.Equal(got, []string{"alert_group.attached", "alert_group.note_added"}) {
		t.Errorf("the audit log of the attached alert group %v", got)
	}
	// Acknowledge, the Takeover, the Snooze, its end, a Snooze, Unsnooze, Acknowledge and Unacknowledge.
	if n := len(e.followed(a)); n != 8 {
		t.Errorf("%d status_followed entries, want 8", n)
	}

	// A new critical Alert in the attached, acknowledged warning Alert Group: Quiet entries only, still acknowledged.
	m, a, _, ac := e.pair()
	e.ack(ivan, m)
	before := len(e.entries(a, ""))
	e.alert(ac, "critical", `{"team":"pay","cluster":"`+ac+`","severity":"critical","service":"api"}`, "")
	e.notify(ac, "critical joins")
	e.settle()
	if got := e.state(a); got != "acknowledged ivan" || e.alertGroup(a)["severity_level"] != "critical" ||
		e.alertGroup(m)["severity_level"] != "warning" {
		t.Errorf("after the critical alert %s at %v, main at %v", got, e.alertGroup(a)["severity_level"],
			e.alertGroup(m)["severity_level"])
	}
	for _, x := range e.entries(a, "")[before:] {
		if x.Event != "" && (x.Loudness != "quiet" || len(x.Mentions) != 0) {
			t.Errorf("%s recorded %s %v", x.Event, x.Loudness, x.Mentions)
		}
	}

	// Auto-unacknowledge of the main Alert Group after two unanswered Reminders.
	m, a, mc, _ := e.pair()
	nm = e.number(m)
	e.ack(ivan, m)
	e.adv(14400, 28800, 57600)
	if got := e.state(a); got != "firing -" || e.state(m) != "firing -" {
		t.Fatalf("after the reminders: main %s, attached %s", e.state(m), got)
	}
	if x := e.lastFollowed(a, nm, "firing"); x.ReasonCode == nil || *x.ReasonCode != "reminders_unanswered" {
		t.Errorf("the auto-unacknowledge followed %+v", x)
	}
	if n := h.count(t, `SELECT count(*) FROM timeline_entries x JOIN alert_groups g ON g.id = x.alert_group_id
		WHERE g.public_id = '`+a+`' AND x.event = 'reminder'`); n != 0 {
		t.Errorf("%d reminders of the attached alert group", n)
	}
	// A rise to critical removes the acknowledgement of the main Alert Group.
	e.ack(ivan, m)
	e.alert(mc, "critical", `{"team":"db","cluster":"`+mc+`","severity":"critical","service":"db"}`, "")
	e.notify(mc, "rise")
	e.settle()
	if got := e.state(a); got != "firing -" {
		t.Errorf("after the rise %s", got)
	}
	if x := e.lastFollowed(a, nm, "firing"); x.ReasonCode == nil || *x.ReasonCode != "urgency_raised" {
		t.Errorf("the rise followed %+v", x)
	}
	// New Alerts remove it.
	e.ack(ivan, m)
	e.alert(mc, "more", `{"team":"db","cluster":"`+mc+`","severity":"critical","service":"web"}`, "")
	e.notify(mc, "more")
	e.settle()
	if x := e.lastFollowed(a, nm, "firing"); e.state(a) != "firing -" || x.ReasonCode == nil ||
		*x.ReasonCode != "new_alerts" {
		t.Errorf("after the new alerts %s, %+v", e.state(a), x)
	}
	// An Owner disabled.
	e.ack(vera, m)
	if got := e.state(a); got != "acknowledged vera" {
		t.Fatalf("after vera's acknowledge %s", got)
	}
	e.api.json(http.MethodPost, "/api/v1/users/"+veraID+"/disable", "", http.StatusOK)
	e.settle()
	if x := e.lastFollowed(a, nm, "firing"); e.state(a) != "firing -" || x.ReasonCode == nil ||
		*x.ReasonCode != "owner_disabled" || x.CausedBy != nil {
		t.Errorf("after the owner disabled %s, %+v", e.state(a), x)
	}

	// The main Alert Group resolved by hand: the attached one is resolved with it, its Alert grouped again after the
	// Grace period; an Unresolve of either attaches nothing.
	m, a, _, ac = e.pair()
	nm = e.number(m)
	e.ack(ivan, m)
	e.cmd(ivan, m, "resolve", `{}`)
	g := e.alertGroup(a)
	with, _ := g["resolved_with"].(map[string]any)
	resolution, _ := g["resolution"].(map[string]any)
	actor, _ := resolution["actor"].(map[string]any)
	if g["status"] != "resolved" || with == nil || int(with["number"].(float64)) != nm || g["attached_to"] != nil ||
		resolution["by"] != "user" || actor["name"] != "ivan" {
		t.Errorf("after the resolve %v with %v by %v attached %v", g["status"], with, resolution, g["attached_to"])
	}
	if x := e.lastFollowed(a, nm, "resolved"); login(x.CausedBy) != "ivan" {
		t.Errorf("the resolve followed, caused by %q", login(x.CausedBy))
	}
	e.cmd(ivan, m, "unresolve", "")
	if g := e.alertGroup(m); g["status"] != "firing" || g["attached_count"].(float64) != 0 ||
		e.alertGroup(a)["status"] != "resolved" || e.alertGroup(a)["attached_to"] != nil {
		t.Errorf("the main alert group after the unresolve %v, %v attached", g["status"], g["attached_count"])
	}
	e.adv(905)
	if again := e.groupOf(ac); again == a {
		t.Error("the alert of the attached alert group was not grouped again after the grace period")
	}

	// The system resolves the main Alert Group while the Alert of the attached one fires: detached by the system.
	m, a, mc, _ = e.pair()
	nm = e.number(m)
	e.ack(ivan, m)
	e.alert(mc, "a", e.labels("db", mc, "warning"), `,"status":"resolved"`)
	e.notify(mc, "resolved")
	e.settle()
	var detached followEntry
	for _, x := range e.entries(a, "&kind=status") {
		if x.Event == "detached" {
			detached = x
		}
	}
	if detached.Reason == nil || *detached.Reason != fmt.Sprintf("#%d resolved by itself", nm) ||
		detached.Actor.Kind != "system" || e.state(a) != "acknowledged ivan" || e.alertGroup(a)["attached_to"] != nil {
		t.Errorf("after the system resolve %s, detached %+v", e.state(a), detached)
	}
	ms := e.entries(m, "&kind=system")
	if last := ms[len(ms)-1]; last.SystemEvent != "alert_group_detached" || last.Attached == nil ||
		last.Attached.Number != e.number(a) {
		t.Errorf("the main alert group recorded %+v", last)
	}

	// The own Alerts of an attached Alert Group resolve: resolved by the system, and the main one records it.
	m, a, _, ac = e.pair()
	e.alert(ac, "a", e.labels("pay", ac, "warning"), `,"status":"resolved"`)
	e.notify(ac, "resolved")
	e.settle()
	if g := e.alertGroup(a); g["status"] != "resolved" || g["attached_to"] != nil ||
		e.alertGroup(m)["attached_count"].(float64) != 0 {
		t.Errorf("after its own alerts resolved %v attached %v", g["status"], g["attached_to"])
	}
	ms = e.entries(m, "&kind=system")
	if last := ms[len(ms)-1]; last.SystemEvent != "alert_group_detached" || last.Attached == nil ||
		last.Attached.Number != e.number(a) {
		t.Errorf("the main alert group recorded %+v", last)
	}
	if n := h.count(t, `SELECT count(*) FROM alert_groups a JOIN alert_groups m ON m.id = a.attached_to_id
		WHERE m.status = 'resolved' OR a.status = 'resolved'`); n != 0 {
		t.Errorf("%d attachments outlived a resolve", n)
	}
}
