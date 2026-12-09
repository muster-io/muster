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
	"time"

	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

// The marks and the Thread replies of the release (C-34.FR-18, FR-19), in English.
const (
	releasedEnded   = "Published after a Maintenance window that ended at "
	releasedNoTime  = "Published after a Maintenance window"
	replyEnded      = "The Maintenance window ended: still firing, "
	replyNoLongerKB = "No longer kept back by a Maintenance window: still firing, "
)

// TestMaintenanceRelease is S-243 against `muster dev` and the fake Mattermost, Telegram, Slack and bridge servers, all
// Destinations of one Route with route.storm_threshold 2 and a Mattermost Destination of critical only, on which
// Maintenance windows open and end by the development clock:
//   - C-34.FR-18, AC-5: G1, created during the window and still firing at its end, is published in every messenger
//     with "Published after a Maintenance window that ended at {time}", the `layout` the bridge receives included, Loud
//     (the bridge's notify), with a Loud maintenance_ended in its Timeline; G4, acknowledged during the window, is
//     published Quietly, acknowledged; five Alert Groups released at once start no Storm and post no Storm summary;
//   - C-34.FR-17, AC-4: G2, resolved during the window, is never posted and reads withheld with resolved_in_maintenance
//     in listAlertGroupDeliveries;
//   - C-34.FR-19, AC-9: G3, published before the window, loses the mark of the window and gets exactly one Thread
//     reply "The Maintenance window ended: still firing, 2 alerts" in each messenger;
//   - C-34.AC-13: a rise to critical during the window records, at its end, a Loud destination_joined of G3, published
//     before, in the critical Destination, which publishes it there; G7, never published, is published there as part
//     of its first Publication with the mark and no destination_joined;
//   - C-34.FR-22, AC-17: muster_maintenance_released_total counts them by outcome;
//   - a window closed early releases G8 with the mark of its close; under a window that lets Urgent Alert Groups through,
//     G9, never published, is published at once by its rise to critical with "Published after a Maintenance window",
//     which names no time, and G10, published before, gets "No longer kept back by a Maintenance window: still firing,
//     {N} alerts" (C-34.FR-18, FR-19 as revised, AC-12); urgent_passes turned on in an active window releases G11,
//     critical, with window_changed and the mark without a time, as that window goes on.
func TestMaintenanceRelease(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	e := c.mm
	api := e.api
	critical := e.destination("release-critical", e.connectionNamed("mm"), fakemattermost.ChannelInfraCritical, nil, 50)
	entries := []map[string]string{{"destination_id": critical, "severity_condition": "critical"}}
	for _, d := range dests {
		entries = append(entries, map[string]string{"destination_id": d, "severity_condition": "any"})
	}
	var profiles struct {
		Items []struct {
			ID     string         `json:"id"`
			Policy map[string]any `json:"policy"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	var policy map[string]any
	for _, p := range profiles.Items {
		if p.ID == "paging" {
			policy = p.Policy
		}
	}
	policy["storm_threshold"] = 2
	body, _ := json.Marshal(map[string]any{"name": "Release", "group_key": []string{"alertname", "cluster"},
		"destination_entries": entries, "policy": policy,
		"matchers": []map[string]string{{"label": "category", "op": "=", "value": "release"}}})
	rt := api.json(http.MethodPost, "/api/v1/routes", string(body), http.StatusCreated)["id"].(string)
	const windows = "/api/v1/maintenance-windows"
	open := func(end time.Duration, urgent bool) (string, time.Time) {
		t.Helper()
		now := readClock(t, r).Now.UTC().Truncate(time.Second)
		w := api.json(http.MethodPost, windows, fmt.Sprintf(`{"object":{"type":"route","id":%q},"start":%q,"end":%q,
			"urgent_passes":%v}`, rt, now.Format(time.RFC3339), now.Add(end).Format(time.RFC3339), urgent),
			http.StatusCreated)
		return w["id"].(string), now.Add(end)
	}
	labels := func(cluster, pod, severity string) map[string]string {
		return map[string]string{"category": "release", "cluster": cluster, "pod": pod, "severity": severity}
	}
	rise := func(group, cluster string) {
		t.Helper()
		c.alert(group, "crit", mustJSON(labels(cluster, cluster+"-crit", "critical")), "")
		c.notify(group, "a critical alert")
	}
	rootIn := func(n int, channel string) []mmPost {
		return slices.DeleteFunc(e.roots(n), func(p mmPost) bool { return p.ChannelID != channel })
	}
	slText := func(n int, title string) string {
		var out string
		for _, m := range c.sl.roots(n, title) {
			out = string(m.Blocks) + string(m.Message.Attachments)
		}
		return out
	}
	brLayout := func(m fakebridge.Message) []string {
		l := m.Envelope.Layout
		if len(m.Edits) > 0 {
			l = m.Edits[len(m.Edits)-1].Layout
		}
		if l == nil {
			return nil
		}
		return l.Notices
	}
	hasPrefix := func(ss []string, prefix string) bool {
		return slices.ContainsFunc(ss, func(s string) bool { return strings.HasPrefix(s, prefix) })
	}
	deliveries := func(g string) []map[string]any {
		t.Helper()
		var out struct {
			Items []map[string]any `json:"items"`
		}
		decode(t, api.do(http.MethodGet, "/api/v1/alert-groups/"+g+"/deliveries", ""), &out)
		return out.Items
	}
	ended := func(g string) []string {
		var out []string
		for _, x := range e.lifecycle(g) {
			if x.Event == "maintenance_ended" || x.Event == "destination_joined" {
				out = append(out, x.Event+"/"+x.Loudness)
			}
		}
		return out
	}
	// released is muster_maintenance_released_total of the Route by outcome, summed over the replicas: a release is
	// counted by the replica that ran it, which with two replicas may be either.
	released := func() map[string]float64 {
		out := map[string]float64{}
		for _, x := range h.Replicas {
			for line := range strings.Lines(string(call(t, http.MethodGet, x.Internal+"/metrics", "").body)) {
				if !strings.HasPrefix(line, "muster_maintenance_released_total{") || !strings.Contains(line, `"`+rt+`"`) {
					continue
				}
				_, rest, _ := strings.Cut(line, `outcome="`)
				o, _, _ := strings.Cut(rest, `"`)
				v, err := strconv.ParseFloat(strings.TrimSpace(line[strings.LastIndex(line, " "):]), 64)
				if err != nil {
					t.Fatalf("muster_maintenance_released_total: %q: %v", line, err)
				}
				out[o] += v
			}
		}
		return out
	}

	// G3, published in every messenger before the window.
	g3 := c.fire("r3", "RelBefore", nil, labels("g3", "g3-a", "warning"))
	n3 := c.number(g3)
	root3 := c.root(n3)
	c.tgText(n3)
	c.sl.root(n3, "RelBefore")
	c.br.waitPosted("RelBefore", 1)

	w1, end1 := open(30*time.Minute, false)
	eventually(t, "the mark of the window on G3", func() bool {
		return strings.Contains(c.root(n3).attachment(t).Text, markOf)
	})
	// During the window: G1 fires, G2 fires and is resolved, G4 is acknowledged, G5 and G6 fire, G7 fires and rises
	// to critical, and G3 rises to critical.
	g1 := c.fire("r1", "RelOne", nil, labels("g1", "g1-a", "warning"))
	g2 := c.fire("r2", "RelGone", nil, labels("g2", "g2-a", "warning"))
	if out := e.command(g2, "resolve"); out != "done" {
		t.Errorf("resolve G2 = %s", out)
	}
	// Its Alert resolves in Alertmanager too, so that no later notification of its group fires it again.
	c.alert("r2", "r2-0", mustJSON(labels("g2", "g2-a", "warning")), `,"status":"resolved"`)
	g4 := c.fire("r4", "RelAcked", nil, labels("g4", "g4-a", "warning"))
	if out := e.command(g4, "acknowledge"); out != "done" {
		t.Errorf("acknowledge G4 = %s", out)
	}
	g5 := c.fire("r5", "RelFive", nil, labels("g5", "g5-a", "warning"))
	g6 := c.fire("r6", "RelSix", nil, labels("g6", "g6-a", "warning"))
	g7 := c.fire("r7", "RelNever", nil, labels("g7", "g7-a", "warning"))
	rise("r7", "g7")
	rise("r3", "g3")
	for _, g := range []string{g1, g2, g4, g5, g6, g7} {
		if got := e.alertGroup(g); got["kept_back"] != true {
			t.Fatalf("%s is not kept back: %v", g, got["kept_back"])
		}
	}
	if got := ended(g3); len(got) != 0 {
		t.Errorf("G3 joined or ended during the window: %v", got)
	}

	// The window ends by the development clock.
	advance(t, r, int(end1.Sub(readClock(t, r).Now).Seconds())+90)
	eventually(t, "the release of G1, G3, G4 and G7", func() bool {
		return e.alertGroup(g1)["kept_back"] == false && e.alertGroup(g3)["kept_back"] == false &&
			e.alertGroup(g7)["kept_back"] == false
	})
	mark := releasedEnded + end1.UTC().Format("15:04")
	n1, n4, n7 := c.number(g1), c.number(g4), c.number(g7)
	eventually(t, "the publication of G1 with its mark in every messenger", func() bool {
		return strings.Contains(c.root(n1).attachment(t).Text, mark) && strings.Contains(c.tgText(n1), mark) &&
			strings.Contains(slText(n1, "RelOne"), mark) && len(c.br.posted("RelOne")) == 1 &&
			hasPrefix(brLayout(c.br.posted("RelOne")[0]), mark)
	})
	if m := c.br.posted("RelOne")[0]; !m.Envelope.Notify {
		t.Errorf("G1 was published Quietly through the bridge %+v", m.Envelope)
	}
	if got := ended(g1); !slices.Equal(got, []string{"maintenance_ended/loud"}) {
		t.Errorf("the Timeline of G1: %v", got)
	}
	eventually(t, "the Quiet publication of G4, acknowledged", func() bool {
		ps := c.br.posted("RelAcked")
		return len(ps) == 1 && !ps[0].Envelope.Notify && hasPrefix(brLayout(ps[0]), mark) &&
			strings.Contains(c.root(n4).attachment(t).Title, "Acknowledged")
	})
	for _, title := range []string{"RelFive", "RelSix"} {
		c.br.waitPosted(title, 1)
	}

	// G2, resolved during the window, is never posted.
	for _, d := range deliveries(g2) {
		if d["state"] != "withheld" || d["withheld_reason"] != "resolved_in_maintenance" {
			t.Errorf("a delivery of G2: %v", d)
		}
	}
	n2 := c.number(g2)
	if slices.ContainsFunc(c.br.posted("RelGone"), func(m fakebridge.Message) bool {
		return strings.HasPrefix(m.Envelope.Title, fmt.Sprintf("#%d ", n2))
	}) || len(e.roots(n2)) != 0 {
		t.Error("G2 was posted")
	}

	// G3 loses the mark of the window and gets one Thread reply of the end in each messenger; its critical
	// Destination, reached meanwhile, publishes it by a Loud destination_joined.
	eventually(t, "the release of G3", func() bool {
		ps := c.br.posted("RelBefore")
		return !strings.Contains(c.root(n3).attachment(t).Text, markOf) && len(ps) == 1 &&
			len(ps[0].Replies) > 0 && !hasPrefix(brLayout(ps[0]), markOf)
	})
	want := replyEnded + "2 alerts"
	count := func(texts []string) int {
		n := 0
		for _, s := range texts {
			if strings.Contains(s, want) {
				n++
			}
		}
		return n
	}
	var mmReplies, tgReplies, slReplies, brReplies []string
	eventually(t, "the reply of the end of G3 in every messenger", func() bool {
		mmReplies, tgReplies, slReplies, brReplies = nil, nil, nil, nil
		for _, p := range e.replies(root3.ID) {
			mmReplies = append(mmReplies, p.Message+string(p.Props))
		}
		for _, m := range c.tg.messages(faketelegram.GroupID) {
			tgReplies = append(tgReplies, m.Text)
		}
		for _, m := range c.sl.roots(n3, "RelBefore") {
			for _, rp := range m.Replies {
				slReplies = append(slReplies, rp.Text+string(rp.Blocks)+string(rp.Attachments))
			}
		}
		for _, rp := range c.br.posted("RelBefore")[0].Replies {
			brReplies = append(brReplies, rp.Input.Body)
		}
		return count(mmReplies) >= 1 && count(tgReplies) >= 1 && count(slReplies) >= 1 && count(brReplies) >= 1
	})
	for name, got := range map[string][]string{"Mattermost": mmReplies, "Telegram": tgReplies, "Slack": slReplies,
		"bridge": brReplies} {
		if count(got) != 1 {
			t.Errorf("%d replies of the end of G3 in %s: %q", count(got), name, got)
		}
	}
	if got := ended(g3); !slices.Equal(got, []string{"maintenance_ended/loud", "destination_joined/loud"}) {
		t.Errorf("the Timeline of G3: %v", got)
	}
	eventually(t, "G3 and G7 in the critical Destination", func() bool {
		return len(rootIn(n3, fakemattermost.ChannelInfraCritical)) == 1 &&
			len(rootIn(n7, fakemattermost.ChannelInfraCritical)) == 1
	})
	if p := rootIn(n3, fakemattermost.ChannelInfraCritical)[0]; strings.Contains(p.attachment(t).Text, "Published after") {
		t.Errorf("destination_joined of G3 carries the mark of a first Publication: %s", p.attachment(t).Text)
	}
	if p := rootIn(n7, fakemattermost.ChannelInfraCritical)[0]; !strings.Contains(p.attachment(t).Text, mark) {
		t.Errorf("the first Publication of G7 in the critical Destination: %s", p.attachment(t).Text)
	}
	if got := ended(g7); !slices.Equal(got, []string{"maintenance_ended/loud"}) {
		t.Errorf("the Timeline of G7: %v", got)
	}

	// Five Alert Groups released at once on a Route whose route.storm_threshold is 2: no Storm, no summary.
	if n := h.count(t, `SELECT count(*) FROM storms s JOIN routes r ON r.id = s.route_id WHERE r.public_id = '`+rt+
		`'`); n != 0 {
		t.Errorf("%d Storms after the release", n)
	}
	for _, p := range e.posts() {
		if strings.Contains(p.Message+string(p.Props), "Storm") {
			t.Errorf("a Storm summary %+v", p)
		}
	}
	eventually(t, "muster_maintenance_released_total", func() bool {
		got := released()
		return got["published"] == 5 && got["updated"] == 1 && got["resolved"] == 1
	})
	if w := api.json(http.MethodGet, windows+"/"+w1, "", http.StatusOK); w["state"] != "ended" {
		t.Errorf("the first window %v", w["state"])
	}
	// Past the minute of the Storm count, so that the Alert Groups created next count only themselves.
	advance(t, r, 120)

	// A window closed early: G8 is published with the mark of the close.
	w2, _ := open(time.Hour, false)
	g8 := c.fire("r8", "RelClosed", nil, labels("g8", "g8-a", "warning"))
	if got := e.alertGroup(g8); got["kept_back"] != true {
		t.Fatalf("G8 is not kept back")
	}
	closed := api.json(http.MethodPost, windows+"/"+w2+"/end", "", http.StatusOK)
	closedAt, err := time.Parse(time.RFC3339Nano, closed["end"].(string))
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the publication of G8 at the early close", func() bool {
		ps := c.br.posted("RelClosed")
		return len(ps) == 1 && hasPrefix(brLayout(ps[0]), releasedEnded+closedAt.UTC().Format("15:04"))
	})

	// A window that lets Urgent Alert Groups through: G10, published before it, and G9, created during it, rise to
	// critical and are released with the cause urgent, which names no window's end.
	advance(t, r, 120)
	g10 := c.fire("r10", "RelUrgentBefore", nil, labels("g10", "g10-a", "warning"))
	n10 := c.number(g10)
	root10 := c.root(n10)
	c.br.waitPosted("RelUrgentBefore", 1)
	open(time.Hour, true)
	eventually(t, "the mark of the window on G10", func() bool {
		return strings.Contains(c.root(n10).attachment(t).Text, markOf)
	})
	g9 := c.fire("r9", "RelUrgent", nil, labels("g9", "g9-a", "warning"))
	if got := e.alertGroup(g9); got["kept_back"] != true {
		t.Fatalf("G9 is not kept back")
	}
	rise("r9", "g9")
	rise("r10", "g10")
	eventually(t, "the publication of G9 at once, Loudly, without a time", func() bool {
		ps := c.br.posted("RelUrgent")
		return len(ps) == 1 && ps[0].Envelope.Notify && hasPrefix(brLayout(ps[0]), releasedNoTime) &&
			!hasPrefix(brLayout(ps[0]), releasedEnded)
	})
	eventually(t, "the reply of the release of G10", func() bool {
		for _, p := range e.replies(root10.ID) {
			if strings.Contains(p.Message+string(p.Props), replyNoLongerKB+"2 alerts") {
				return true
			}
		}
		return false
	})
	for _, x := range e.lifecycle(g9) {
		if x.Event == "maintenance_ended" && x.Loudness != "loud" {
			t.Errorf("maintenance_ended of G9 is %s", x.Loudness)
		}
	}

	// urgent_passes turned on in an active window: G11, created during it as critical, is released at once with
	// window_changed and published with "Published after a Maintenance window", which names no time, as the window
	// goes on.
	advance(t, r, 120)
	w4, end4 := open(time.Hour, false)
	g11 := c.fire("r11", "RelChanged", nil, labels("g11", "g11-a", "critical"))
	if got := e.alertGroup(g11); got["kept_back"] != true {
		t.Fatalf("G11 is not kept back")
	}
	start4 := api.json(http.MethodGet, windows+"/"+w4, "", http.StatusOK)["start"].(string)
	api.json(http.MethodPut, windows+"/"+w4, fmt.Sprintf(`{"object":{"type":"route","id":%q},"start":%q,"end":%q,
		"urgent_passes":true}`, rt, start4, end4.Format(time.RFC3339)), http.StatusOK, "If-Match", `"1"`)
	eventually(t, "the publication of G11 at once, without a time", func() bool {
		ps := c.br.posted("RelChanged")
		return len(ps) == 1 && hasPrefix(brLayout(ps[0]), releasedNoTime) && !hasPrefix(brLayout(ps[0]), releasedEnded)
	})
	if w := api.json(http.MethodGet, windows+"/"+w4, "", http.StatusOK); w["state"] != "active" {
		t.Errorf("the changed window %v", w["state"])
	}
}
