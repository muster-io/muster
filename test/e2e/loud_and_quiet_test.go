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

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

// allChannel are the Mention settings of a Destination that mentions @channel for every Loud event, so that a Loud
// message there carries @channel and a Quiet one nothing.
var allChannel = map[string]string{"new_alert_group": "channel", "new_alerts": "channel", "reopen": "channel",
	"ack_timeout": "channel", "snooze_ended": "channel", "rise_to_urgent": "channel"}

// loudQuiet drives the checks of S-198 (C-36): the fake Mattermost and Telegram servers of tgd, the Mattermost
// Connection mm and the Telegram Destination tg.
type loudQuiet struct {
	*tgd
	conn string
	tg   string
}

func (e *loudQuiet) on(t *testing.T) *loudQuiet {
	c := *e
	c.tgd = &tgd{mm: e.mm.on(t), ftg: e.ftg, conn: e.tgd.conn}
	return &c
}

// loudRoute creates the Route name for team=name with the Destinations and the Paging policy whose loud_events are
// loud, changed further by edit.
func (e *loudQuiet) loudRoute(name string, dests []string, loud []string, edit func(p map[string]any)) string {
	e.t.Helper()
	return e.route(name, name, dests, func(p map[string]any) {
		p["loud_events"] = loud
		if edit != nil {
			edit(p)
		}
	})
}

// rows are the lifecycle entries of the Alert Group's Timeline of the kinds, oldest first, as event/loudness/mentions.
func (e *loudQuiet) rows(g, kinds string) []string {
	e.t.Helper()
	var page struct {
		Items []struct {
			Event    string   `json:"event"`
			Loudness string   `json:"loudness"`
			Mentions []string `json:"mentions"`
		} `json:"items"`
	}
	q := "/api/v1/alert-groups/" + g + "/timeline?limit=200&order=asc"
	if kinds != "" {
		q += "&kind=" + kinds
	}
	decode(e.t, e.api.do(http.MethodGet, q, ""), &page)
	out := []string{}
	for _, x := range page.Items {
		if x.Event != "" {
			out = append(out, x.Event+"/"+x.Loudness+"/"+strings.Join(x.Mentions, ","))
		}
	}
	return out
}

// row is the last entry of the event in the Alert Group's Timeline as event/loudness/mentions, waited for.
func (e *loudQuiet) row(g, event string) string {
	e.t.Helper()
	var got string
	eventually(e.t, "the "+event+" of "+g, func() bool {
		for _, r := range e.rows(g, "") {
			if strings.HasPrefix(r, event+"/") {
				got = r
			}
		}
		return got != ""
	})
	return got
}

// threadIn are the Thread replies under the Root message of the Alert Group in the channel, without zero-width spaces.
func (e *loudQuiet) threadIn(g, channel string) []string {
	e.t.Helper()
	out := []string{}
	for _, p := range e.replies(e.rootIn(e.number(g), channel).ID) {
		out = append(out, strings.ReplaceAll(p.Message, zeroWidth, ""))
	}
	return out
}

// waitReply waits for a Thread reply under the Root message of the Alert Group in the channel that contains s.
func (e *loudQuiet) waitReply(g, channel, s string) string {
	e.t.Helper()
	var got string
	eventually(e.t, "a reply with "+s, func() bool {
		for _, r := range e.threadIn(g, channel) {
			if strings.Contains(r, s) {
				got = r
			}
		}
		return got != ""
	})
	return got
}

// waitReplies waits for n Thread replies under the Root message of the Alert Group in the channel and returns them.
func (e *loudQuiet) waitReplies(g, channel string, n int) []string {
	e.t.Helper()
	var got []string
	eventually(e.t, fmt.Sprintf("%d replies to %s", n, g), func() bool {
		got = e.threadIn(g, channel)
		return len(got) >= n
	})
	return got
}

// hookEvents are the events-mode requests the fake receiver recorded for hook: event, notify and how many Mentions.
func (e *loudQuiet) hookEvents(hook string) []string {
	e.t.Helper()
	var got []struct {
		Body struct {
			Event    string            `json:"event"`
			Notify   bool              `json:"notify"`
			Mentions []json.RawMessage `json:"mentions"`
		} `json:"body"`
	}
	decode(e.t, call(e.t, http.MethodGet, webhookBase+"/_fake/received/"+hook, ""), &got)
	out := []string{}
	for _, x := range got {
		out = append(out, fmt.Sprintf("%s/%v/%d", x.Body.Event, x.Body.Notify, len(x.Body.Mentions)))
	}
	return out
}

// waitFirstPublished waits until the first Publication of the Alert Group is marked, which starts its timers and
// chains.
func (e *loudQuiet) waitFirstPublished(g string) {
	e.t.Helper()
	eventually(e.t, "the first publication of "+g, func() bool {
		return e.h.count(e.t, `SELECT count(*) FROM alert_groups WHERE public_id = '`+g+
			`' AND first_published_at IS NOT NULL`) == 1
	})
}

// snoozeHour snoozes the Alert Group for an hour of the development clock.
func (e *loudQuiet) snoozeHour(g string) {
	e.t.Helper()
	until := readClock(e.t, e.r).Now.Add(time.Hour).UTC().Format(time.RFC3339)
	e.api.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/snooze", `{"until":"`+until+`"}`, http.StatusOK)
}

// loudRoot reports whether the Root message of the Alert Group in the channel mentions @channel.
func (e *loudQuiet) loudRoot(g, channel string) bool {
	e.t.Helper()
	m, _ := e.rootIn(e.number(g), channel).mentionsAndBody()
	return strings.Contains(m, "@channel")
}

// tgReplies are the bot's Thread replies under the channel post of the Alert Group in Telegram.
func (e *loudQuiet) tgReplies(g string) []faketelegram.Message {
	e.t.Helper()
	post := e.rootPost(g)
	var cp *faketelegram.Message
	eventually(e.t, "the copy of the post", func() bool {
		cp = e.copyOf(post)
		return cp != nil
	})
	var out []faketelegram.Message
	for _, m := range e.botReplies() {
		if replyTo(m) == cp.ID {
			out = append(out, m)
		}
	}
	return out
}

// tgPost is the channel post of the Alert Group in Telegram.
func (e *loudQuiet) tgPost(g string) faketelegram.Message {
	e.t.Helper()
	id := e.rootPost(g)
	for _, m := range e.messages(faketelegram.ChannelID) {
		if m.ID == id {
			return m
		}
	}
	e.t.Fatalf("no channel post %d", id)
	return faketelegram.Message{}
}

// putLoud saves the Route with its loud_events set to loud through the API, with its ETag.
func (e *loudQuiet) putLoud(route string, loud []string) {
	e.t.Helper()
	a := e.api.do(http.MethodGet, "/api/v1/routes/"+route, "")
	var rt map[string]any
	decode(e.t, a, &rt)
	policy := rt["policy"].(map[string]any)
	policy["loud_events"] = loud
	body, _ := json.Marshal(map[string]any{"name": rt["name"], "urgent": rt["urgent"], "group_key": rt["group_key"],
		"matchers": rt["matchers"], "policy": policy})
	e.api.json(http.MethodPut, "/api/v1/routes/"+route, string(body), http.StatusOK, "If-Match", a.header.Get("ETag"))
}

// resolveAll resolves the Alerts of the fake Alertmanager's group and waits for the Alert Group to resolve.
func (e *loudQuiet) resolveAll(group, g string, alerts map[string]string) {
	e.t.Helper()
	for name, labels := range alerts {
		e.alert(group, name, labels, `,"status":"resolved"`)
	}
	e.notify(group, "resolved")
	eventually(e.t, g+" to resolve", func() bool { return e.alertGroup(g)["status"] == "resolved" })
}

// queuedFor is what delivery holds for the Alert Group: the Desired state version of each delivery and its Thread
// replies with their state and loudness, which a change that sends or edits anything changes.
func (e *loudQuiet) queuedFor(g string) string {
	e.t.Helper()
	return e.h.dump(e.t, `SELECT d.id || ' v' || d.desired_version || ' ' || d.state || ' ' ||
		coalesce((SELECT string_agg(r.event || ':' || r.state || ':' || r.loudness, ',' ORDER BY r.id)
		FROM thread_replies r WHERE r.delivery_id = d.id), '')
		FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id WHERE g.public_id = '`+g+`' ORDER BY d.id`)
}

// TestLoudAndQuiet is S-198 against `muster dev`, as its Verification: the Loud events of a Route decide the loudness
// of the rows they govern when they are recorded (C-36.FR-2 to FR-5, C-36.AC-2, AC-3, AC-4, AC-9):
//   - on the Route "certificates" with [new_alert_group], a new Alert Group is Loud with new_alert_group, @channel in
//     Mattermost and with sound in Telegram, and a joining Alert Quiet without Mentions: the fake Telegram server
//     receives its Thread reply with disable_notification, the fake Mattermost server without @channel, and the
//     events-mode outgoing webhook alerts_added with notify false; a Reopen into acknowledged is Loud with owner;
//   - a Reopen recorded Loud before a save that takes reopen off stays Loud, its Thread reply sent after the save with
//     @channel, the save itself queuing nothing; the next Reopen into firing is Quiet;
//   - with ack_timeout off the ack timeout notice is Quiet, and a Takeover stays Loud with previous_owner;
//   - with storm_started off the first publication of a Storm summary carries no Mention;
//   - with no Loud event a Quiet created, published without sound in Telegram and without @channel, still starts the
//     Route's chain, whose Page stays Loud;
//   - with new_alert_group off, a Team's Destination that a firing Alert Group joins publishes it Quietly, the Route
//     of the Alert Group deciding, and a Broken Destination that recovers publishes an Alert Group created Loud
//     before the save Quietly;
//   - the other rows one by one: snooze_ended and urgency_raised that ends a Snooze Quiet, urgency_raised that removes
//     the acknowledgement Loud with owner alone, a Reminder Loud with owner, on a Route without Loud events.
func TestLoudAndQuiet(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	base := newTGD(t, h, r)
	withoutTeamLabel(base.api)
	e := &loudQuiet{tgd: base, conn: base.connection(200)}
	a := e.create("loud-tg", "@muster_alerts", 100)
	if a.status != http.StatusCreated {
		t.Fatalf("telegram destination = %d %s", a.status, a.body)
	}
	var tg struct {
		Destination struct {
			ID string `json:"id"`
		} `json:"destination"`
	}
	decode(t, a, &tg)
	e.tg = tg.Destination.ID
	bob := webhookResponder(t, e.mm, r)

	t.Run("an informational route", func(t *testing.T) {
		e := e.on(t)
		mmDest := e.destination("certs-mm", e.conn, fakemattermost.ChannelAlerts, allChannel, 50)
		hook := e.webhook("certs-events", "certs", `[]`)
		e.loudRoute("certs", []string{mmDest, e.tg, hook["id"].(string)}, []string{"new_alert_group"}, nil)
		alerts := map[string]string{"a": `{"team":"certs","cluster":"c1","host":"a"}`}
		e.group("c1", "CertExpiring")
		e.alert("c1", "a", alerts["a"], "")
		e.notify("c1", "first notification")
		g := e.groupOf("c1")
		if !e.loudRoot(g, fakemattermost.ChannelAlerts) {
			t.Errorf("the new alert group is quiet in mattermost: %+v", e.rootIn(e.number(g), fakemattermost.ChannelAlerts))
		}
		if p := e.tgPost(g); p.DisableNotification {
			t.Errorf("the new alert group is silent in telegram: %+v", p)
		}
		alerts["b"] = `{"team":"certs","cluster":"c1","host":"b"}`
		e.alert("c1", "b", alerts["b"], "")
		e.notify("c1", "another alert")
		if got := e.row(g, "alerts_added"); got != "alerts_added/quiet/" {
			t.Errorf("alerts_added %s", got)
		}
		if got := e.rows(g, ""); !slices.Equal(got[:2], []string{"created/loud/new_alert_group", "alerts_added/quiet/"}) {
			t.Errorf("entries %v", got)
		}
		if reply := e.waitReply(g, fakemattermost.ChannelAlerts, "New alerts"); strings.Contains(reply, "@") {
			t.Errorf("the mattermost reply mentions: %q", reply)
		}
		var replies []faketelegram.Message
		eventually(t, "the telegram reply", func() bool {
			replies = e.tgReplies(g)
			return len(replies) == 1
		})
		if !replies[0].DisableNotification {
			t.Errorf("the telegram reply has sound: %+v", replies[0])
		}
		t.Logf("telegram Thread reply of the new Alert: disable_notification %v", replies[0].DisableNotification)
		var events []string
		eventually(t, "the webhook events", func() bool {
			events = e.hookEvents("certs")
			return len(events) >= 2
		})
		if !slices.Equal(events[:2], []string{"created/true/0", "alerts_added/false/0"}) {
			t.Errorf("webhook events %v", events)
		}
		// A Reopen into acknowledged stays Loud for the Owner on a Route that makes Reopens Quiet.
		e.command(g, "acknowledge")
		e.resolveAll("c1", g, alerts)
		e.alert("c1", "a", alerts["a"], "")
		e.notify("c1", "firing again")
		if got := e.row(g, "reopened"); got != "reopened/loud/owner" {
			t.Errorf("reopened into acknowledged %s", got)
		}
	})

	t.Run("a route edit applies to the events recorded after it", func(t *testing.T) {
		e := e.on(t)
		mmDest := e.destination("reopens-mm", e.conn, fakemattermost.ChannelAlertsProd, allChannel, 50)
		route := e.loudRoute("reopens", []string{mmDest}, []string{"new_alert_group", "new_alerts", "reopen",
			"ack_timeout", "snooze_ended", "rise_to_urgent", "storm_started"}, nil)
		alerts := map[string]string{"a": `{"team":"reopens","cluster":"r1"}`}
		e.group("r1", "TLSHandshake")
		e.alert("r1", "a", alerts["a"], "")
		e.notify("r1", "first notification")
		g := e.groupOf("r1")
		e.rootIn(e.number(g), fakemattermost.ChannelAlertsProd)
		e.resolveAll("r1", g, alerts)
		e.waitReply(g, fakemattermost.ChannelAlertsProd, "Resolved automatically")
		// The reply of the Reopen meets a Retry-After: it is sent after the save that takes reopen off.
		e.fault(fakeserver.Fault{Path: "/api/v4/posts", Status: http.StatusTooManyRequests, RetryAfterSeconds: 120,
			Times: 1})
		e.alert("r1", "a", alerts["a"], "")
		e.notify("r1", "firing again")
		if got := e.row(g, "reopened"); got != "reopened/loud/reopen" {
			t.Fatalf("the reopen before the save %s", got)
		}
		eventually(t, "the retry-after of the reopen's reply", func() bool {
			return len(e.calls(http.MethodPost, "/api/v4/posts")) > 0 &&
				e.calls(http.MethodPost, "/api/v4/posts")[len(e.calls(http.MethodPost, "/api/v4/posts"))-1].Status ==
					http.StatusTooManyRequests
		})
		before, requests := e.queuedFor(g), len(e.requests())
		e.putLoud(route, []string{"new_alert_group", "new_alerts", "ack_timeout", "snooze_ended", "rise_to_urgent",
			"storm_started"})
		if after := e.queuedFor(g); after != before {
			t.Errorf("the save changed what is queued for the alert group: %s before, %s after", before, after)
		}
		advance(t, r, 121)
		reply := e.waitReply(g, fakemattermost.ChannelAlertsProd, "Reopened")
		if !strings.HasPrefix(reply, "@channel") {
			t.Errorf("the reopen recorded before the save was sent without its mention: %q", reply)
		}
		t.Logf("the reopen recorded before the save, sent after it: %q; %d requests to mattermost meanwhile", reply,
			len(e.requests())-requests)
		e.resolveAll("r1", g, alerts)
		e.alert("r1", "a", alerts["a"], "")
		e.notify("r1", "firing again")
		eventually(t, "the second reopen", func() bool {
			return strings.Count(strings.Join(e.rows(g, "status"), " "), "reopened/") == 2
		})
		got := e.rows(g, "status")
		if want := []string{"created/loud/new_alert_group", "resolved/quiet/", "reopened/loud/reopen", "resolved/quiet/",
			"reopened/quiet/"}; !slices.Equal(got, want) {
			t.Errorf("status entries %v, want %v", got, want)
		}
		var reopens []string
		eventually(t, "the reply of the quiet reopen", func() bool {
			reopens = nil
			for _, r := range e.threadIn(g, fakemattermost.ChannelAlertsProd) {
				if strings.Contains(r, "Reopened") {
					reopens = append(reopens, r)
				}
			}
			return len(reopens) == 2
		})
		if !strings.HasPrefix(reopens[0], "@channel") || strings.Contains(reopens[1], "@") {
			t.Errorf("the reopens %q", reopens)
		}
		t.Logf("the replies of the two reopens: %q", reopens)
	})

	t.Run("ack timeout and takeover", func(t *testing.T) {
		e := e.on(t)
		mmDest := e.destination("acks-mm", e.conn, fakemattermost.ChannelInfraNotice, allChannel, 50)
		e.loudRoute("acks", []string{mmDest}, []string{"new_alert_group", "new_alerts", "reopen", "snooze_ended",
			"rise_to_urgent", "storm_started"}, nil)
		e.group("k1", "QueueBacklog")
		e.alert("k1", "a", `{"team":"acks","cluster":"k1"}`, "")
		e.notify("k1", "first notification")
		g := e.groupOf("k1")
		e.rootIn(e.number(g), fakemattermost.ChannelInfraNotice)
		e.waitFirstPublished(g)
		advance(t, r, 900)
		if got := e.row(g, "ack_timeout"); got != "ack_timeout/quiet/" {
			t.Errorf("ack_timeout %s", got)
		}
		if replies := e.waitReplies(g, fakemattermost.ChannelInfraNotice, 1); strings.Contains(replies[0], "@") {
			t.Errorf("the ack timeout notice mentions: %q", replies[0])
		}
		e.command(g, "acknowledge")
		bob.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/acknowledge", "", http.StatusOK)
		if got := e.row(g, "takeover"); got != "takeover/loud/previous_owner" {
			t.Errorf("takeover %s", got)
		}
	})

	t.Run("a storm without storm_started", func(t *testing.T) {
		e := e.on(t)
		mmDest := e.destination("surge-mm", e.conn, fakemattermost.ChannelPaymentsCritical, allChannel, 50)
		e.loudRoute("surge", []string{mmDest}, []string{"new_alert_group", "new_alerts", "reopen", "ack_timeout",
			"snooze_ended", "rise_to_urgent"}, func(p map[string]any) { p["storm_threshold"] = 2 })
		e.group("sg", "Surge")
		for i := range 4 {
			e.alert("sg", fmt.Sprint(i), fmt.Sprintf(`{"team":"surge","cluster":"sg%d"}`, i), "")
		}
		e.notify("sg", "first notification")
		var summary mmPost
		eventually(t, "the storm summary", func() bool {
			for _, p := range e.posts() {
				if p.ChannelID == fakemattermost.ChannelPaymentsCritical && p.RootID == "" &&
					strings.Contains(p.body(), "Storm on") {
					summary = p
				}
			}
			return summary.ID != ""
		})
		if m, body := summary.mentionsAndBody(); m != "" || strings.Contains(body, "@channel") {
			t.Errorf("the storm summary mentions %q: %q", m, body)
		}
		if n := e.h.count(t, `SELECT count(*) FROM delivery_events WHERE kind = 'storm_summary' AND loudness = 'quiet'
			AND storm_id IS NOT NULL`); n != 1 {
			t.Errorf("%d quiet storm_summary events", n)
		}
		roots := 0
		for _, p := range e.posts() {
			if p.ChannelID == fakemattermost.ChannelPaymentsCritical && p.RootID == "" {
				roots++
				if m, _ := p.mentionsAndBody(); m == "" && !strings.Contains(p.body(), "Storm on") {
					t.Errorf("a root message before the storm is quiet: %q", p.body())
				}
			}
		}
		if roots != 3 {
			t.Errorf("%d root messages, want 2 alert groups and the summary", roots)
		}
	})

	t.Run("a quiet created starts the chain", func(t *testing.T) {
		e := e.on(t)
		mmDest := e.destination("chains-mm", e.conn, fakemattermost.ChannelPaymentsNotice, allChannel, 50)
		team := e.api.json(http.MethodPost, "/api/v1/teams", `{"name":"night","slug":"night","own_working_hours":false}`,
			http.StatusCreated)["id"].(string)
		chain := e.api.json(http.MethodPost, "/api/v1/escalation-chains", `{"name":"Night","owning_team_id":"`+team+
			`","steps":[{"kind":"page_team","everyone":"here"}]}`, http.StatusCreated)["id"].(string)
		route := map[string]any{"name": "chains", "group_key": []string{"alertname", "cluster"},
			"matchers": []map[string]string{{"label": "team", "op": "=", "value": "chains"}},
			"destination_entries": []map[string]string{{"destination_id": mmDest, "severity_condition": "any"},
				{"destination_id": e.tg, "severity_condition": "any"}},
			"chain_entries": []map[string]string{{"chain_id": chain}}}
		var profiles struct {
			Items []struct {
				ID     string         `json:"id"`
				Policy map[string]any `json:"policy"`
			} `json:"items"`
		}
		decode(t, e.api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
		for _, p := range profiles.Items {
			if p.ID == "paging" {
				p.Policy["loud_events"] = []string{}
				route["policy"] = p.Policy
			}
		}
		body, _ := json.Marshal(route)
		e.api.json(http.MethodPost, "/api/v1/routes", string(body), http.StatusCreated)
		e.group("n1", "NightJob")
		e.alert("n1", "a", `{"team":"chains","cluster":"n1"}`, "")
		e.notify("n1", "first notification")
		g := e.groupOf("n1")
		if got := e.row(g, "created"); got != "created/quiet/" {
			t.Errorf("created %s", got)
		}
		if e.loudRoot(g, fakemattermost.ChannelPaymentsNotice) {
			t.Error("the quiet created mentions @channel")
		}
		if p := e.tgPost(g); !p.DisableNotification {
			t.Errorf("the quiet created has sound in telegram: %+v", p)
		}
		if got := e.row(g, "paged"); got != "paged/loud/paged" {
			t.Errorf("paged %s", got)
		}
		if reply := e.waitReply(g, fakemattermost.ChannelPaymentsNotice, "@here"); !strings.Contains(reply, "@here") {
			t.Errorf("the page %q", reply)
		}
	})

	t.Run("a team's destination and a recovery without new_alert_group", func(t *testing.T) {
		e := e.on(t)
		route := e.destination("joins-route", e.conn, fakemattermost.ChannelInfraCritical, allChannel, 50)
		teamDest := e.destination("joins-team", e.conn, fakemattermost.ChannelSearchNotice, allChannel, 50)
		body, _ := json.Marshal(map[string]any{"name": "joiners", "slug": "joiners", "own_working_hours": false,
			"destination_entries": []map[string]string{{"destination_id": teamDest, "severity_condition": "any"}}})
		e.api.json(http.MethodPost, "/api/v1/teams", string(body), http.StatusCreated)
		withoutNewGroup := []string{"new_alerts", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent",
			"storm_started"}
		joins := e.loudRoute("joins", []string{route}, withoutNewGroup, nil)
		a := e.api.do(http.MethodGet, "/api/v1/routes/"+joins, "")
		var cur map[string]any
		decode(t, a, &cur)
		b, _ := json.Marshal(map[string]any{"name": "joins", "group_key": cur["group_key"], "matchers": cur["matchers"],
			"policy": cur["policy"], "deliver_to_teams": true})
		e.api.json(http.MethodPut, "/api/v1/routes/"+joins, string(b), http.StatusOK, "If-Match", a.header.Get("ETag"))
		e.group("j1", "Indexer")
		e.alert("j1", "a", `{"team":"joins","cluster":"j1"}`, "")
		e.notify("j1", "first notification")
		g := e.groupOf("j1")
		e.rootIn(e.number(g), fakemattermost.ChannelInfraCritical)
		e.waitFirstPublished(g)
		e.alert("j1", "b", `{"team":"joins","cluster":"j1","muster_team":"joiners"}`, "")
		e.notify("j1", "the team's alert")
		if got := e.row(g, "destination_joined"); got != "destination_joined/quiet/" {
			t.Errorf("destination_joined %s", got)
		}
		if e.loudRoot(g, fakemattermost.ChannelSearchNotice) {
			t.Error("the team's destination got the alert group loudly")
		}

		// A Broken Destination recovers after the save that takes new_alert_group off: the Alert Group created Loud
		// before it is published Quietly.
		recovering := e.destination("recover-mm", e.conn, fakemattermost.ChannelPaymentsCritical, allChannel, 50)
		rid := e.loudRoute("recover", []string{recovering}, []string{"new_alert_group", "new_alerts", "reopen",
			"ack_timeout", "snooze_ended", "rise_to_urgent", "storm_started"}, nil)
		members := e.fmm + "/channels/" + fakemattermost.ChannelPaymentsCritical + "/members/" +
			fakemattermost.BotUserID
		e.fake(http.MethodDelete, members, "")
		e.group("v1", "Vault")
		e.alert("v1", "a", `{"team":"recover","cluster":"v1"}`, "")
		e.notify("v1", "first notification")
		gv := e.groupOf("v1")
		if got := e.row(gv, "created"); got != "created/loud/new_alert_group" {
			t.Errorf("created before the save %s", got)
		}
		e.waitHealth(recovering, "broken")
		e.putLoud(rid, withoutNewGroup)
		e.fake(http.MethodPut, members, "")
		advance(t, r, 300)
		e.waitHealth(recovering, "healthy")
		if e.loudRoot(gv, fakemattermost.ChannelPaymentsCritical) {
			t.Error("the publication after the recovery mentions @channel")
		}
		t.Logf("the publication after the recovery: %q",
			e.rootIn(e.number(gv), fakemattermost.ChannelPaymentsCritical).body())
	})

	t.Run("the other rows", func(t *testing.T) {
		e := e.on(t)
		mmDest := e.destination("rows-mm", e.conn, fakemattermost.ChannelInfraNotice, allChannel, 50)
		e.loudRoute("rows", []string{mmDest}, []string{}, nil)
		fire := func(cluster, severity string) string {
			t.Helper()
			e.group(cluster, "Rows")
			e.alert(cluster, "a", `{"team":"rows","cluster":"`+cluster+`","severity":"`+severity+`"}`, "")
			e.notify(cluster, "first notification")
			g := e.groupOf(cluster)
			e.waitFirstPublished(g)
			return g
		}
		critical := func(cluster string) {
			t.Helper()
			e.alert(cluster, "b", `{"team":"rows","cluster":"`+cluster+`","severity":"critical","n":"b"}`, "")
			e.notify(cluster, "critical")
		}
		snoozed := fire("w1", "warning")
		e.snoozeHour(snoozed)
		critical("w1")
		if got := e.row(snoozed, "urgency_raised"); got != "urgency_raised/quiet/" {
			t.Errorf("urgency_raised ending the snooze %s", got)
		}
		acked := fire("w2", "warning")
		e.command(acked, "acknowledge")
		critical("w2")
		if got := e.row(acked, "urgency_raised"); got != "urgency_raised/loud/owner" {
			t.Errorf("urgency_raised removing the acknowledgement %s", got)
		}
		ends := fire("w3", "warning")
		e.snoozeHour(ends)
		reminded := fire("w4", "warning")
		e.command(reminded, "acknowledge")
		advance(t, r, 3600)
		if got := e.row(ends, "snooze_ended"); got != "snooze_ended/quiet/" {
			t.Errorf("snooze_ended %s", got)
		}
		advance(t, r, 3*3600)
		if got := e.row(reminded, "reminder"); got != "reminder/loud/owner" {
			t.Errorf("reminder %s", got)
		}
	})
}
