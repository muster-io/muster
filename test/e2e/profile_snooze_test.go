// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

// A closed Alert Group misses the Route and Organization changes. Its
// reopened Root must apply the original choice at index zero on all four
// messengers. A later open edit must retire the original signed choice.
func TestProfileSnoozeBinding(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	c.br.people()
	for _, link := range []struct{ id, messenger, connection, external string }{
		{"AK0000000000B1", "mattermost", "c.name='mm'", fakemattermost.BobUserID},
		{"AK0000000000T1", "telegram", "c.public_id='" + c.tg.conn + "'", "5001"},
		{"AK0000000000S1", "slack", "c.public_id='" + c.sl.conn + "'", fakeslack.UserAlice},
	} {
		h.exec(t, fmt.Sprintf(`INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id,
			external_id, username, display_name, created_at)
			SELECT 1,'%s', u.id,'%s',c.id,'%s','bob',u.name,now() FROM users u, connections c
			WHERE u.login='bob' AND %s`, link.id, link.messenger, link.external, link.connection))
	}
	c.sl.waitSocketLines(c.sl.conn, "slack_socket_connected", 0)
	rt := impactRoute(t, h, c.api, c.routeOf("Snooze", "snooze", []string{"alertname"}, dests, ""))
	set := func(seconds []int64) {
		t.Helper()
		savedProfileRoute(rt, func(m profileJSON) { m["policy"].(profileJSON)["snooze_durations_seconds"] = seconds })
		c.settled()
	}
	set([]int64{300})
	g := c.fire("snooze", "Binding", nil, map[string]string{"category": "snooze", "pod": "one"})
	n := c.number(g)
	mm, tg, sl := c.root(n).ID, c.tg.rootPost(g), c.sl.root(n, "Binding").TS
	c.settled()
	br := c.br.waitPosted("Binding", 1)[0]
	const label = "Snooze 5 min"
	signed := func(label string) string { return c.tg.callbackData(faketelegram.ChannelID, tg, label) }
	original, ack := signed(label), signed("Ack")
	c.command(g, "resolve")
	c.settled()
	set([]int64{3600})
	if a := putOrganization(c.api, func(m profileJSON) {
		m["workday_start"] = "08:30"
		m["week_start"] = "sunday"
		m["time_zone"] = "Asia/Tokyo"
	}); a.status != http.StatusOK {
		t.Fatalf("calendar %d %s", a.status, a.body)
	}
	c.settled()
	c.command(g, "unresolve")
	c.settled()
	c.tg.keyboardOf(tg, "Ack", "Resolve", label, "Until tomorrow 09:00", "Until Monday 09:00")
	if signed(label) != original || !slices.Contains(actionNames(c.root(n).attachment(t)), label) ||
		!slices.Contains(latest(c.br.posted("Binding")[0]), label) ||
		!slices.ContainsFunc(c.sl.message(sl).actions(), func(e slackElement) bool { return len(e.Options) > 0 && e.Options[0].Text.Text == "5m" }) {
		t.Fatal("a Root lost its pinned duration")
	}
	if a := c.br.answer(c.br.press(br.ID, fakebridge.VeraID, label)); a.Text != textForbidden || c.alertGroup(g)["status"] != "firing" {
		t.Fatalf("viewer press %+v", a)
	}
	press := func(channel string, send func()) {
		t.Helper()
		before := readClock(t, r).Now
		send()
		var until time.Time
		eventually(t, "snoozed through "+channel, func() bool {
			group := c.alertGroup(g)
			until, _ = time.Parse(time.RFC3339Nano, fmt.Sprint(group["snooze_until"]))
			return group["status"] == "snoozed"
		})
		after := readClock(t, r).Now
		if until.Before(before.Add(5*time.Minute-time.Second)) || until.After(after.Add(5*time.Minute+time.Second)) {
			t.Fatalf("%s snoozed until %v from %v", channel, until, before)
		}
		c.settled()
		c.command(g, "unsnooze")
		c.settled()
	}
	press("mattermost", func() {
		if res := c.press(mm, "snooze0", fakemattermost.BobUserID); string(res.Answer) != "{}" {
			t.Fatalf("Mattermost press %s", res.Answer)
		}
	})
	press("telegram", func() {
		if a := c.tg.press(tg, 5001, label, ""); a.Text != "Done: Snooze" {
			t.Fatalf("Telegram press %+v", a)
		}
	})
	press("slack", func() {
		res := c.sl.press(sl, "snooze", fakeslack.UserAlice, profileJSON{"option": 0, "transport": fakeslack.TransportSocket})
		if res.Confirmed == nil || !*res.Confirmed {
			t.Fatalf("Slack press %+v", res)
		}
	})
	press("bridge", func() { c.br.press(br.ID, fakebridge.BobID, label) })
	if a := c.tg.press(tg, 5001, "Until Monday 09:00", ""); a.Text != "Done: Snooze" {
		t.Fatalf("preset press %+v", a)
	}
	until, err := time.Parse(time.RFC3339Nano, fmt.Sprint(c.alertGroup(g)["snooze_until"]))
	if err != nil || until.UTC().Weekday() != time.Monday || until.UTC().Format("15:04") != "09:00" {
		t.Fatalf("preset until %v, %v", until, err)
	}
	c.settled()
	c.command(g, "unsnooze")
	c.settled()
	stale := func() {
		t.Helper()
		if a := c.tg.press(tg, 5001, "x", fmt.Sprintf(`,"data":%q`, original)); a.Text != textNotVerified || c.alertGroup(g)["status"] != "firing" {
			t.Fatalf("stale action %+v", a)
		}
	}
	set([]int64{})
	c.tg.keyboardOf(tg, "Ack", "Resolve")
	stale()
	set([]int64{3600})
	if id := signed("Snooze 1 h"); id == original || len(id) > 64 || signed("Ack") != ack {
		t.Fatalf("reused duration or changed another action")
	}
	stale()
	// A move changes the Route and keeps the same destinations. Its
	// first duration is different again. The signed choice must survive.
	parent, _ := rt.read()
	def := impactRoute(t, h, c.api, h.text(t, "SELECT public_id FROM routes WHERE is_default AND deleted_at IS NULL"))
	savedProfileRoute(def, func(m profileJSON) {
		m["destination_entries"] = parent["destination_entries"]
		m["policy"].(profileJSON)["snooze_durations_seconds"] = []int64{900}
	})
	if moved := c.api.json(http.MethodPost, rt.path+"/move-open-alert-groups", "", http.StatusOK)["moved"]; moved != float64(1) {
		t.Fatalf("moved %v", moved)
	}
	c.settled()
	stale()
	before := readClock(t, r).Now
	if a := c.tg.press(tg, 5001, "Snooze 1 h", ""); a.Text != "Done: Snooze" {
		t.Fatalf("new action %+v", a)
	}
	until, err = time.Parse(time.RFC3339Nano, fmt.Sprint(c.alertGroup(g)["snooze_until"]))
	if err != nil || until.Before(before.Add(time.Hour-time.Second)) || until.After(readClock(t, r).Now.Add(time.Hour+time.Second)) {
		t.Fatalf("moved group snoozed until %v from %v, %v", until, before, err)
	}
}
