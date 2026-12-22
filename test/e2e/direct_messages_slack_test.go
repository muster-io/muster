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

	buttonid "github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
)

// The workspace has no Destination. Its bot is the only way to reach the
// person. Exercise the same link and the same bot through both event modes.
func TestDirectMessagesSlack(t *testing.T) {
	x := newDirectFixture(t)
	s := &slk{mm: x.mm, fs: x.h.Fakes.Slack + "/_fake"}
	t.Cleanup(func() {
		restore(t, http.MethodDelete, s.fs+"/faults", "")
		restore(t, http.MethodPut, s.fs+"/config", `{"request_url":{"b":null},"messages_tab_off":[]}`)
	})
	s.conn = s.api.json(http.MethodPost, "/api/v1/connections", `{"type":"slack","name":"sl","event_mode":"socket",
        "bot_token":"`+fakeslack.SecondBotToken+`","app_token":"`+fakeslack.SecondAppToken+`","proxy":{"enabled":false},
        "limiter":{"limit":50,"per_seconds":1}}`, http.StatusCreated)["id"].(string)
	if c := s.api.json(http.MethodPost, "/api/v1/connections/"+s.conn+"/checks", "", http.StatusOK); c["ok"] != true {
		t.Fatalf("check: %v", c)
	}
	within(t, "one open socket", socketWait, func() bool { return s.appB().Open == 1 })
	links := &slackLinksEnv{linksEnv: x.linksEnv, s: s}
	const alice, bob = fakeslack.UserAlice, fakeslack.UserBob
	olga := x.person("Olga", "olga", "responder")
	link := func(p linker, name, user string) {
		t.Helper()
		id, code := links.slackCodeFor(p, s.conn, name, fakeslack.AppB, user)
		if a := links.confirmSlackCode(p, id, code); a.status != http.StatusCreated {
			t.Fatalf("link %s = %d", name, a.status)
		}
	}
	link(x.ivan, "alice", alice)
	link(olga, "bob", bob)
	x.directRule("slack")
	chat := fakeslack.DMChannel(alice)
	pages := func() []fakeslack.Message { return links.slackDMs(fakeslack.AppB, alice) }
	page := func(group string) slackMessage {
		t.Helper()
		x.waitDirect(group, "d.state='sent' AND d.chat_id='"+chat+"' AND p.state='delivered' AND u.outcome='delivered'", 1)
		for _, m := range pages() {
			if !strings.Contains(m.Text, group) {
				continue
			}
			x.waitDirect(group, "d.message_id='"+m.TS+"'", 1)
			var blocks []slackBlock
			if err := json.Unmarshal(m.Blocks, &blocks); err != nil {
				t.Fatal(err)
			}
			if m.Channel != chat || len(blocks) == 0 || blocks[0].Type != "section" || blocks[0].Text == nil || blocks[0].Text.Text != m.Text {
				t.Fatal("expected the Page in both the private section and the notification")
			}
			return slackMessage{Message: m, Top: blocks}
		}
		t.Fatal("no Slack Page for " + group)
		return slackMessage{}
	}
	fire := func(cluster string) string { t.Helper(); x.adv(2); return x.fire(cluster, "APIDown", "direct", false) }
	answer := func(user, want string, press func()) {
		t.Helper()
		before := len(s.responses())
		press()
		eventually(t, "private answer through response_url", func() bool { return len(s.responses()) > before })
		r := s.responses()[before]
		if r.Channel != chat || r.User != user || r.ResponseType == nil || *r.ResponseType != "ephemeral" || r.ReplaceOriginal == nil || *r.ReplaceOriginal ||
			r.ThreadTS != nil || !strings.Contains(r.Text, want) || len(s.ephemerals()) != 0 {
			t.Fatalf("answer: %+v", r)
		}
	}
	g, want := x.firstDirectPage("direct")
	m := page(g)
	if m.Text != want || len(m.Edits) != 0 || len(m.Top) != 2 || m.Top[1].Type != "actions" || len(m.Top[1].Elements) != 2 {
		t.Fatalf("private Page: %q, want %q", m.Text, want)
	}
	ack, menu := m.Top[1].Elements[0], m.Top[1].Elements[1]
	if ack.Type != "button" || ack.label() != "Acknowledge" || !buttonid.LooksDirect(ack.Value) || menu.Type != "static_select" {
		t.Fatal("private actions")
	}
	var durations []string
	for _, o := range menu.Options {
		if !buttonid.LooksDirect(o.Value) {
			t.Fatal("unsigned Snooze")
		}
		durations = append(durations, o.Text.Text)
	}
	if !slices.Equal(durations, []string{"1h", "4h", "24h"}) {
		t.Fatalf("Snooze options: %v", durations)
	}

	socket := func(user string) {
		t.Helper()
		r := s.press(m.TS, "ack", user, map[string]any{"channel": chat, "transport": fakeslack.TransportSocket})
		if r.Confirmed == nil || !*r.Confirmed {
			t.Fatal("unconfirmed socket press")
		}
	}
	const other = "This message was not sent to you"
	answer(bob, other, func() { socket(bob) })
	x.otherUser(g, "slack")
	socket(alice)
	x.acknowledgedByIvan(g, "slack")
	x.command(g, "resolve")
	x.adv(2)
	if edited := page(g); edited.TS != m.TS || len(edited.Edits) != 1 || len(edited.Top) != 1 ||
		!strings.HasPrefix(edited.Text, "Page · critical\nAcknowledged by Ivan at ") || !strings.HasSuffix(edited.Text, strings.TrimPrefix(want, "Page · critical")) {
		t.Fatalf("edited Page: %q", edited.Text)
	}

	s.httpMode()
	g = fire("http")
	m = page(g)
	press := func(user, action string, index int) {
		t.Helper()
		s.pressed(m.TS, action, user, map[string]any{"channel": chat, "option": index, "transport": fakeslack.TransportHTTP})
	}
	answer(bob, other, func() { press(bob, "ack", 0) })
	x.otherUser(g, "slack")
	press(alice, "ack", 0)
	x.acknowledgedByIvan(g, "slack")
	x.checkPrivateRecords(s.conn, []string{"chat.postMessage", "chat.update", "interactive", "response_url"}, alice, bob, chat, fakeslack.DMChannel(bob), ack.Value, menu.Options[0].Value)

	before := len(pages())
	s.fake(http.MethodPut, s.fs+"/config", `{"messages_tab_off":["b"]}`)
	x.refused(fire("taboff"), "direct_messages_not_accepted")
	s.fake(http.MethodPut, s.fs+"/config", `{"messages_tab_off":[]}`)
	fakeFault(t, x.h.Fakes.Slack, fakeserver.Fault{Path: "/api/chat.postMessage", Status: 200, BodyContains: alice, Body: `{"ok":false,"error":"user_not_found"}`, Times: 1})
	x.refused(fire("unavailable"), "account_unavailable")
	if len(pages()) != before {
		t.Fatal("refused Page reached the private chat")
	}
	s.fault("chat.postMessage", 429, "ratelimited", 30)
	g = fire("retry")
	x.waitDirect(g, "d.state='waiting' AND d.last_error_class='retry_after' AND d.attempts=0", 1)
	x.adv(10)
	x.waitDirect(g, "d.state='waiting' AND d.attempts=0", 1)
	x.adv(21)
	m = page(g)
	s.fake(http.MethodPost, s.fs+"/delete", fmt.Sprintf(`{"app":"b","channel":%q,"ts":%q}`, chat, m.TS))
	x.command(g, "acknowledge")
	x.adv(2)
	x.checkPageEdit(g, "failed")

	// A delayed edit leaves the original buttons available. Both presses
	// must respect the new owner even when the Slack API holds the edit.
	g = fire("owned")
	m = page(g)
	s.fault("chat.update", 429, "ratelimited", 30)
	x.ack(olga.pat, g)
	x.adv(2)
	x.waitDirect(g, "d.edit_state='due' AND d.edit_attempts=0 AND d.lease_until IS NULL", 1)
	for _, action := range []string{"ack", "snooze"} {
		answer(alice, "Already taken by Olga", func() { press(alice, action, 0) })
	}
	if ag := x.alertGroup(g); ag["status"] != "acknowledged" || ag["owner"].(map[string]any)["login"] != "olga" {
		t.Fatal("the press took over the Alert Group")
	}
	x.adv(31)
	x.checkPageEdit(g, "edited")

	// The menu must agree with the durable snapshot. Changing option 1
	// must invalidate the old press, even though that index still exists.
	g = fire("stale")
	m = page(g)
	route := x.alertGroup(g)["route"].(map[string]any)["id"].(string)
	durations102 := make([]int64, 102)
	for i := range durations102 {
		durations102[i] = int64(i+1) * 60
	}
	(&routingTeams{mm: x.mm}).putRoute(route, func(in map[string]any) {
		in["chain_entries"] = []map[string]string{{"chain_id": x.id}}
		in["policy"].(map[string]any)["snooze_durations_seconds"] = durations102
	})
	answer(alice, "could not be verified", func() { press(alice, "snooze", 1) })
	if x.alertGroup(g)["status"] != "firing" {
		t.Fatal("stale Snooze changed the Alert Group")
	}
	g = fire("menu")
	m = page(g)
	if len(m.Top) != 2 || len(m.Top[1].Elements) != 2 || len(m.Top[1].Elements[1].Options) != 100 {
		t.Fatal("expected 100 offered options")
	}
	x.waitDirect(g, "d.snooze_buttons_confirmed AND cardinality(d.snooze_button_seconds)=100", 1)
	started := readClock(t, x.r).Now
	press(alice, "snooze", 99)
	eventually(t, "Snooze", func() bool { return x.alertGroup(g)["status"] == "snoozed" })
	until, err := time.Parse(time.RFC3339, fmt.Sprint(x.alertGroup(g)["snooze_until"]))
	if d := until.Sub(started); err != nil || d < 100*time.Minute-time.Second || d > 101*time.Minute {
		t.Fatalf("Snooze duration: %s", d)
	}
	x.adv(2)
	x.checkPageEdit(g, "edited")
	x.counts(6, 2)
}
