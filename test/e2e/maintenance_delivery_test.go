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
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

// keptBackRecord is a request of an outgoing webhook in the events mode with what this test reads of its body.
type keptBackRecord struct {
	Body struct {
		Event      string `json:"event"`
		AlertGroup struct {
			ID       string `json:"id"`
			KeptBack *bool  `json:"kept_back"`
		} `json:"alert_group"`
	} `json:"body"`
}

// markOf is the prefix of the mark of C-34.FR-11 in English.
const markOf = "In a Maintenance window until "

func newMaintenanceCompact(t *testing.T, h *Harness, active bool) (*compact, []string) {
	t.Helper()
	c, dests := newCompact(t, h, h.Replicas[0])
	if active {
		caps := fakebridge.DefaultConfig().Capabilities
		caps.StructuredBlocks = new(true)
		c.br.configure(`{"capabilities":` + mustJSON(caps) + "}")
		c.br.checkEverywhere()
	}
	return c, dests
}

// A mark belongs to the Service area of the current layout and to the
// notices of the historical layout. The CommonMark body must agree.
func bridgeMaintenanceMark(m fakebridge.Message, active bool, want string) bool {
	body, layout := m.Envelope.Body, m.Envelope.Layout
	if len(m.Edits) > 0 {
		edit := m.Edits[len(m.Edits)-1]
		body, layout = edit.Body, edit.Layout
	}
	if layout == nil {
		return false
	}
	notices := layout.Notices
	if active {
		if layout.Blocks == nil {
			return false
		}
		var parts []string
		notices = nil
		for _, b := range *layout.Blocks {
			parts = append(parts, b.Fallback)
			if b.Kind == "service" && b.Format == "commonmark" {
				notices = append(notices, strings.Split(b.Fallback, "\n")...)
			}
		}
		if strings.Join(parts, "\n\n") != body {
			return false
		}
	}
	var marks []string
	for _, line := range notices {
		if strings.HasPrefix(line, markOf) || strings.HasPrefix(line, releasedNoTime) {
			marks = append(marks, line)
		}
	}
	if want == "" {
		return len(marks) == 0 && !strings.Contains(body, markOf) && !strings.Contains(body, releasedNoTime)
	}
	return len(marks) == 1 && strings.HasPrefix(marks[0], want) && strings.Count(body, marks[0]) == 1 &&
		(want != releasedNoTime || marks[0] == want)
}

func maintenanceAckTitle(active bool, number int, title string) string {
	if active {
		return fmt.Sprintf("🟠 #%d %s", number, title)
	}
	return fmt.Sprintf("#%d %s — Acknowledged", number, title)
}

// TestMaintenanceDelivery is S-192 against `muster dev` and the fake Mattermost, Telegram, Slack and bridge servers
// with an outgoing webhook in the events mode, all Destinations of one Route on which a Maintenance window opens:
//   - C-34.AC-9, FR-11, FR-13: the Root messages of G3, published before the window, are edited Quietly at its start
//     with "In a Maintenance window until {time}" in every messenger, and the `layout` the bridge receives carries the
//     mark in Service or its historical notices; an Alert that joins G3 while kept back gets no Thread reply, and a rise of
//     its Severity level records no destination_joined and publishes nothing in the critical Destination
//     (C-26.FR-5);
//   - C-34.AC-11, FR-10: Acknowledge pressed on G3's Mattermost Root message during the window acknowledges it,
//     answered on the interactive path, and the Root message is edited to show it, the mark kept;
//   - C-34.AC-3, FR-11: G1, created during the window, is posted to none of the four messengers, nobody is mentioned,
//     its deliveries read pending and held_by_maintenance; the Destination check and the Destination test of the
//     Route's Mattermost Destination still reach the fake Mattermost, the test message built from G3;
//   - C-34.AC-14, FR-12: the outgoing webhook in the events mode receives created and maintenance_started of G1 with
//     kept_back true, and maintenance_ended with kept_back false when the window is closed, while G1 is still not
//     published: a delivered created of a kept-back Alert Group is no Publication;
//   - C-34.FR-12, AC-3: more Alert Groups than route.storm_threshold created during a window of another Route start no
//     Storm and post no Storm summary.
func TestMaintenanceDelivery(t *testing.T) {
	checkMaintenanceDelivery(t, Start(t, DevProcess), true)
}

func TestMaintenanceDeliveryLegacy(t *testing.T) {
	checkLegacyLayout(t, checkMaintenanceDelivery)
}

func checkMaintenanceDelivery(t *testing.T, h *Harness, active bool) {
	t.Helper()
	r := h.Replicas[0]
	c, dests := newMaintenanceCompact(t, h, active)
	e := c.mm
	api := e.api
	hook := e.webhook("maint-hook", "maint", "[]")["id"].(string)
	critical := e.destination("maint-critical", e.connectionNamed("mm"), fakemattermost.ChannelInfraCritical, nil, 50)
	entries := []map[string]string{{"destination_id": critical, "severity_condition": "critical"},
		{"destination_id": hook, "severity_condition": "any"}}
	for _, d := range dests {
		entries = append(entries, map[string]string{"destination_id": d, "severity_condition": "any"})
	}
	route := func(name, category string, edit func(map[string]any), entries []map[string]string) string {
		t.Helper()
		var profiles struct {
			Items []struct {
				ID     string         `json:"id"`
				Policy map[string]any `json:"policy"`
			} `json:"items"`
		}
		decode(t, api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
		policy := profiles.Items[slices.IndexFunc(profiles.Items, func(p struct {
			ID     string         `json:"id"`
			Policy map[string]any `json:"policy"`
		}) bool {
			return p.ID == "paging"
		})].Policy
		if edit != nil {
			edit(policy)
		}
		body, _ := json.Marshal(map[string]any{"name": name, "group_key": []string{"alertname", "cluster"},
			"destination_entries": entries, "policy": policy,
			"matchers": []map[string]string{{"label": "category", "op": "=", "value": category}}})
		return api.json(http.MethodPost, "/api/v1/routes", string(body), http.StatusCreated)["id"].(string)
	}
	rt := route("Maint", "maint", nil, entries)
	const windows = "/api/v1/maintenance-windows"
	open := func(object string, end time.Duration) string {
		t.Helper()
		now := readClock(t, r).Now.UTC().Truncate(time.Second)
		return api.json(http.MethodPost, windows, `{"object":{"type":"route","id":"`+object+`"},"start":"`+
			now.Format(time.RFC3339)+`","end":"`+now.Add(end).Format(time.RFC3339)+`","urgent_passes":false}`,
			http.StatusCreated)["id"].(string)
	}
	labels := func(cluster, pod, severity string) map[string]string {
		return map[string]string{"category": "maint", "cluster": cluster, "pod": pod, "severity": severity}
	}
	received := func() []keptBackRecord {
		t.Helper()
		var out []keptBackRecord
		decode(t, call(t, http.MethodGet, webhookBase+"/_fake/received/maint", ""), &out)
		return out
	}
	eventsOf := func(g string) []string {
		var out []string
		for _, x := range received() {
			if x.Body.AlertGroup.ID == g && x.Body.AlertGroup.KeptBack != nil {
				out = append(out, fmt.Sprintf("%s/%v", x.Body.Event, *x.Body.AlertGroup.KeptBack))
			}
		}
		return out
	}
	slText := func(n int, title string) string {
		var out string
		for _, m := range c.sl.roots(n, title) {
			out = string(m.Blocks) + string(m.Message.Attachments)
		}
		return out
	}

	// G3, published in every messenger before the window.
	g3 := c.fire("m3", "PaymentsLatency", nil, labels("g3", "g3-a", "warning"))
	n3 := c.number(g3)
	root3 := c.root(n3)
	c.tgText(n3)
	c.sl.root(n3, "PaymentsLatency")
	c.br.waitPosted("PaymentsLatency", 1)
	tgPosts := len(c.tg.messages(faketelegram.GroupID)) + len(c.tg.messages(faketelegram.ChannelID))
	slMessages := len(c.sl.messages())

	// The window starts: G3's Root messages are edited Quietly with the mark, the bridge's layout included.
	w := open(rt, 30*time.Minute)
	eventually(t, "the mark on G3's Root messages", func() bool {
		bridge := c.br.posted("PaymentsLatency")[0]
		return strings.Contains(c.root(n3).attachment(t).Text, markOf) && strings.Contains(c.tgText(n3), markOf) &&
			strings.Contains(slText(n3, "PaymentsLatency"), markOf) && len(bridge.Edits) > 0 &&
			bridgeMaintenanceMark(bridge, active, markOf)
	})
	if got := c.root(n3); got.ID != root3.ID || len(c.roots(n3)) != 1 {
		t.Errorf("the start published again: %+v", c.roots(n3))
	}

	// An Alert joins G3 and its Severity level rises to critical: the Root messages show both, no Thread reply, no
	// destination_joined, nothing in the critical Destination.
	c.alert("m3", "b", mustJSON(labels("g3", "g3-b", "critical")), "")
	c.notify("m3", "another alert")
	eventually(t, "the joined alert on G3's Root message", func() bool {
		return strings.Contains(c.root(n3).attachment(t).Text, "g3-b")
	})
	if got := e.replies(root3.ID); len(got) != 0 {
		t.Errorf("a Thread reply in Mattermost while kept back: %+v", got)
	}
	if got := len(c.tg.messages(faketelegram.GroupID)) + len(c.tg.messages(faketelegram.ChannelID)); got != tgPosts {
		t.Errorf("%d Telegram messages while kept back, were %d", got, tgPosts)
	}
	if got := len(c.sl.messages()); got != slMessages {
		t.Errorf("%d Slack messages while kept back, were %d", got, slMessages)
	}
	if m := c.br.posted("PaymentsLatency")[0]; len(m.Replies) != 0 {
		t.Errorf("a Thread reply through the bridge while kept back: %+v", m.Replies)
	}
	if slices.ContainsFunc(e.lifecycle(g3), func(x lifecycleEntry) bool { return x.Event == "destination_joined" }) {
		t.Errorf("destination_joined while kept back: %+v", e.lifecycle(g3))
	}
	if n := h.count(t, `SELECT count(*) FROM deliveries d JOIN destinations ds ON ds.id = d.destination_id
		WHERE ds.public_id = '`+critical+`'`); n != 0 {
		t.Errorf("%d deliveries in the critical Destination while kept back", n)
	}

	// Acknowledge pressed on G3's Mattermost Root message during the window.
	admin := newAgent(t, r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	_, bob := pagedPerson(t, admin, r.App, "bob")
	e.linkMattermost(bob, e.connectionNamed("mm"), fakemattermost.BobUsername, fakemattermost.BobUserID)
	if res := e.press(c.root(n3).ID, "ack", fakemattermost.BobUserID); string(res.Answer) != "{}" {
		t.Errorf("the press of Ack on a kept-back alert group: %s", res.Answer)
	}
	eventually(t, "the acknowledgement on G3's Root message", func() bool {
		a := c.root(n3).attachment(t)
		return a.Title == maintenanceAckTitle(active, n3, "PaymentsLatency") && a.Color == "#f57c00" && strings.Contains(a.Text, markOf)
	})
	if got := e.alertGroup(g3); got["status"] != "acknowledged" || got["kept_back"] != true {
		t.Errorf("G3 after the press: %v, kept back %v", got["status"], got["kept_back"])
	}

	// G1, created during the window: nothing in any messenger, its deliveries held; the events mode gets its events.
	g1 := c.fire("m1", "PaymentsAPIDown", nil, labels("g1", "g1-a", "warning"))
	eventually(t, "created and maintenance_started of G1 at the outgoing webhook", func() bool {
		return slices.Equal(eventsOf(g1), []string{"created/true", "maintenance_started/true"})
	})
	if n := h.count(t, `SELECT count(*) FROM deliveries d JOIN alert_groups g ON g.id = d.alert_group_id
		WHERE g.public_id = '`+g1+`' AND d.state = 'pending' AND d.held_by_maintenance`); n != int64(len(dests)) {
		t.Errorf("%d deliveries of G1 held, want %d", n, len(dests))
	}
	var states struct {
		Items []struct {
			State string `json:"state"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/alert-groups/"+g1+"/deliveries", ""), &states)
	for _, s := range states.Items {
		if s.State != "pending" {
			t.Errorf("a delivery of G1 reads %s", s.State)
		}
	}
	nothing := func(what string) {
		t.Helper()
		for _, p := range e.posts() {
			if strings.Contains(p.Message+p.title()+string(p.Props), "PaymentsAPIDown") {
				t.Errorf("%s: posted in Mattermost %+v", what, p)
			}
		}
		for _, chat := range []int64{faketelegram.ChannelID, faketelegram.GroupID} {
			for _, m := range c.tg.messages(chat) {
				if strings.Contains(m.Text, "PaymentsAPIDown") {
					t.Errorf("%s: posted in Telegram %+v", what, m)
				}
			}
		}
		for _, m := range c.sl.messages() {
			if strings.Contains(m.Text+string(m.Blocks), "PaymentsAPIDown") {
				t.Errorf("%s: posted in Slack %+v", what, m)
			}
		}
		if got := c.br.posted("PaymentsAPIDown"); len(got) != 0 {
			t.Errorf("%s: posted through the bridge %+v", what, got)
		}
	}
	nothing("during the window")
	if n := h.count(t, `SELECT count(*) FROM alert_groups WHERE public_id = '`+g1+`' AND first_published_at IS NULL`); n != 1 {
		t.Error("the delivered created event of a kept-back alert group was its Publication")
	}

	// The Destination check and the Destination test of a Destination of the Route go on during the window: the check
	// reads the channel, and the test message, built from G3, which the window keeps back, is posted.
	members := "/api/v4/channels/" + fakemattermost.ChannelAlerts + "/members/me"
	checks := len(e.calls(http.MethodGet, members))
	if check := api.json(http.MethodPost, "/api/v1/destinations/"+dests[0]+"/checks", "",
		http.StatusOK); check["ok"] != true {
		t.Errorf("the Destination check during the window = %v", check)
	}
	if got := len(e.calls(http.MethodGet, members)); got <= checks {
		t.Errorf("the Destination check during the window read the channel %d times, %d before", got, checks)
	}
	res := e.destTest(dests[0], `{"kind":"alert_group","alert_group_id":"`+g3+`"}`)
	if len(res.Steps) == 0 || res.Steps[0].Name != "message" || res.Steps[0].ErrorClass != "none" {
		t.Errorf("the Destination test during the window %+v", res.Steps)
	}
	posts := e.posts()
	if last := posts[len(posts)-1].attachment(t); !strings.HasPrefix(last.Title, "🧪 Test message") ||
		!strings.Contains(last.Title+last.Fallback, "PaymentsLatency") {
		t.Errorf("the test message during the window %+v", last)
	}

	// The window is closed early: maintenance_ended reaches the events mode with kept_back false, and G1, never
	// published, is published at its release with the mark of the close (S-243, maintenance_release_test.go).
	api.json(http.MethodPost, windows+"/"+w+"/end", "", http.StatusOK)
	eventually(t, "maintenance_ended of G1 at the outgoing webhook", func() bool {
		got := eventsOf(g1)
		return len(got) == 3 && got[2] == "maintenance_ended/false"
	})
	eventually(t, "the publication of G1 at the release", func() bool {
		ps := c.br.posted("PaymentsAPIDown")
		return len(ps) == 1 && bridgeMaintenanceMark(ps[0], active, releasedEnded)
	})

	// Storms: more Alert Groups than route.storm_threshold created during a window of their Route.
	storm := route("Storm", "storm", func(p map[string]any) { p["storm_threshold"] = 2 },
		[]map[string]string{{"destination_id": dests[0], "severity_condition": "any"}})
	open(storm, 30*time.Minute)
	for i := range 4 {
		c.group(fmt.Sprintf("s%d", i), fmt.Sprintf("StormAlert%d", i))
		c.alert(fmt.Sprintf("s%d", i), "a", fmt.Sprintf(`{"category":"storm","cluster":"s%d","severity":"warning"}`, i),
			"")
		c.notify(fmt.Sprintf("s%d", i), "first notification")
	}
	if n := h.count(t, `SELECT count(*) FROM alert_groups g JOIN routes r ON r.id = g.route_id
		WHERE r.public_id = '`+storm+`' AND g.kept_back`); n != 4 {
		t.Errorf("%d alert groups of the storm route kept back", n)
	}
	if n := h.count(t, `SELECT count(*) FROM storms s JOIN routes r ON r.id = s.route_id
		WHERE r.public_id = '`+storm+`'`); n != 0 {
		t.Errorf("%d Storms of kept-back alert groups", n)
	}
	for _, p := range e.posts() {
		if strings.Contains(p.Message+string(p.Props), "Storm") {
			t.Errorf("a Storm summary %+v", p)
		}
	}
}
