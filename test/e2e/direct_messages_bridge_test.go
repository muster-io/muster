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

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/pkg/apiclient"
)

func TestDirectMessagesBridge(t *testing.T) {
	x := newDirectFixture(t)
	b := &brd{mm: x.mm, fb: x.h.Fakes.Bridge + "/_fake"}
	b.conn = x.connectionNamed(devmode.BridgeConnectionName)
	e := &bridgeLinksEnv{linksEnv: x.linksEnv, b: b}
	t.Cleanup(func() {
		restore(t, http.MethodPut, b.fb+"/config", `{"push":null,"link_url_template":null,"capabilities":`+mustJSON(fakebridge.DefaultConfig().Capabilities)+`}`)
		restore(t, http.MethodDelete, b.fb+"/faults", "")
		client.CloseIdleConnections()
	})
	b.configure(`{"link_url_template":"` + x.h.Fakes.Bridge + `/bot?start={token}"}`)
	e.check(b.conn)
	e.sendToken(1, fakebridge.AliceID, e.startBridge(x.ivan, b.conn))
	olga := x.person("Olga", "olga", "responder")
	e.sendToken(1, fakebridge.BobID, e.startBridge(olga, b.conn))
	state := func(want string) {
		t.Helper()
		links := x.ivan.session.json(http.MethodGet, "/api/v1/me/account-links", "", http.StatusOK)
		if d := linkOf(t, links, "bridge")["direct_messages"].(map[string]any); d["state"] != want {
			t.Fatalf("direct messages %v, want %s", d, want)
		}
	}
	state("unsupported")
	caps := fakebridge.DefaultConfig().Capabilities
	configure := func() {
		t.Helper()
		b.configure(`{"capabilities":` + mustJSON(caps) + `}`)
		e.check(b.conn)
	}
	caps.DirectMessages.Pages = new(true)
	caps.DirectMessages.BotCanStart = false
	configure()
	state("available")
	x.directRule("bridge")
	page := func(group string) fakebridge.DirectMessage {
		t.Helper()
		x.waitDirect(group, "d.state='sent' AND p.state='delivered' AND u.outcome='delivered'", 1)
		for _, m := range e.bridgeDMs() {
			if !strings.Contains(m.Body, group) {
				continue
			}
			if m.UserExternalID != fakebridge.AliceID || m.Bot != 1 || !strings.HasPrefix(m.Key, "direct/DM") || m.ChatID == "" || m.ID == "" {
				t.Fatal("wrong delivery target, key or missing ids")
			}
			x.waitDirect(group, "d.chat_id='"+m.ChatID+"' AND d.message_id='"+m.ID+"'", 1)
			return m
		}
		t.Fatalf("missing Bridge Page for %s", group)
		return fakebridge.DirectMessage{}
	}
	g, _ := x.firstDirectPage("direct")
	m := page(g)
	var labels []string
	for _, button := range m.Buttons {
		labels = append(labels, button.Label)
	}
	if m.Layout == nil || m.Layout.Order == nil || !m.Layout.Alerts.IsNull() || m.Layout.Title != "PaymentsAPIDown" ||
		strings.Contains(mustJSON(m), "secret-") || !slices.Equal(labels, []string{"Acknowledge", "Snooze 1h", "Snooze 4h", "Snooze 24h"}) {
		t.Fatalf("wrong private layout or buttons %v", labels)
	}
	// A foreign message must be ignored before lookup (last_used_at),
	// even if its button was taken from a real direct message.
	foreign := func(push bool) {
		t.Helper()
		x.adv(2)
		last := func() any {
			links := x.ivan.session.json(http.MethodGet, "/api/v1/me/account-links", "", http.StatusOK)
			return linkOf(t, links, "bridge")["last_used_at"]
		}
		before := last()
		answers := len(b.bridgeCalls(http.MethodPost, "/v1/answers"))
		if push {
			now := time.Now().UTC()
			ev := fmt.Sprintf(`{"id":"foreign","type":"press","occurred_at":%q,"direct_chat_id":"other","message_id":%q,"data":%q,"user":{"external_id":%q,"display_name":"Alice","handle":"alice"}}`, now.Format(time.RFC3339), m.ID, m.Buttons[0].Data, fakebridge.AliceID)
			if status := signed(t, x.h.Replicas[0].Ingest+"/api/v1/callbacks/bridge/"+b.conn, "foreign", now.Unix(), ev, ""); status != http.StatusNoContent {
				t.Fatalf("foreign push: %d", status)
			}
		} else {
			b.unanswered(b.event("/press", map[string]any{"user_id": fakebridge.AliceID, "message_id": "other", "data": m.Buttons[0].Data}))
		}
		if before != last() || answers != len(b.bridgeCalls(http.MethodPost, "/v1/answers")) || x.alertGroup(g)["status"] != "firing" {
			t.Fatal("foreign event looked up the person, answered or ran a Command")
		}
	}
	foreign(false)
	if a := b.answer(b.press(m.ID, fakebridge.BobID, "Acknowledge")); a.Text != "This message was not sent to you" {
		t.Fatalf("answer to another User %q", a.Text)
	}
	x.otherUser(g, "bridge")
	b.press(m.ID, fakebridge.AliceID, "Acknowledge")
	x.acknowledgedByIvan(g, "bridge")
	x.command(g, "resolve")
	x.adv(2)
	if edits := page(g).Edits; len(edits) != 1 || edits[0].ChatId != m.ChatID || edits[0].Layout.Status.Key != "acknowledged" || !strings.Contains(edits[0].Body, "Acknowledged by Ivan") {
		t.Fatal("wrong or missing Bridge edit")
	}
	x.checkPrivateRecords(b.conn, []string{"sendDirectMessage", "editDirectMessage"}, fakebridge.AliceID, m.ChatID, m.Buttons[0].Data)
	const path = "/v1/direct-messages"
	fire := func(cluster string) string { t.Helper(); x.adv(2); return x.fire(cluster, "APIDown", "direct", false) }
	for _, reason := range []string{"bot_blocked", "account_unavailable", "direct_messages_not_accepted"} {
		f := problemFault(path, 403, "forbidden", "private")
		if reason != "direct_messages_not_accepted" {
			f.Body = `{"class":"forbidden","reason":"` + reason + `"}`
		}
		b.bridgeFault(f)
		x.refused(fire(reason), reason)
	}
	b.bridgeFault(problemFault(path, 401, "forbidden", "private"))
	x.refused(fire("revoked"), "direct_refused")
	b.bridgeFault(problemFault(path, 404, "gone", "private"))
	x.refused(fire("gone"), "direct_refused")
	b.bridgeFault(problemFault(path, 404, "other", "private"))
	x.refused(fire("unknown"), "direct_unknown")

	// Without buttons the retry still uses the key of the queued Page.
	caps.Buttons = nil
	configure()
	retry := func(cluster string) string {
		t.Helper()
		b.bridgeFault(problemFault(path, 503, "transient", "private"))
		group := fire(cluster)
		x.waitDirect(group, "d.state='waiting' AND d.attempts=1", 1)
		return group
	}
	g = retry("plain")
	x.adv(30)
	m = page(g)
	calls := b.bridgeCalls(http.MethodPost, path)
	if len(m.Buttons) != 0 || m.Layout == nil || !strings.Contains(m.Body, "Open the Alert Group in Muster") ||
		len(calls) < 2 || keyOf(calls[len(calls)-1]) != m.Key || keyOf(calls[len(calls)-2]) != m.Key {
		t.Fatal("plain Page lost its link, web instructions or key")
	}
	g = retry("withdrawn")
	caps.DirectMessages.Pages = nil
	configure()
	state("unsupported")
	x.adv(30)
	x.refused(g, "no_account_link")
	// A new run also fails, without queueing or contacting the bridge.
	unsupported := fire("unsupported")
	eventually(t, "unsupported Bridge action", func() bool {
		return slices.Equal(x.pageEntries(unsupported, "page_not_delivered"), []string{"page_not_delivered/no_account_link/ivan"})
	})
	x.waitDirect(unsupported, "true", 0)
	dest := b.destination("preview", fakebridge.ChannelAlerts)
	x.routes.route("preview", []string{dest}, []string{x.id}, nil)
	checkRule := func(available bool, entry string) {
		t.Helper()
		rules, err := x.client.GetUserNotificationRulesWithResponse(t.Context(), x.ivan.id)
		if err != nil || rules.JSON200 == nil || len(rules.JSON200.Important) != 1 {
			t.Fatalf("read stored action: %v %v", rules, err)
		}
		action := rules.JSON200.Important[0]
		if action.Kind != "direct_message" || action.Available == nil || *action.Available != available ||
			!available && action.UnavailableReason.MustGet() != "bridge_no_direct_messages" {
			t.Fatalf("wrong stored action: %+v", action)
		}
		play, err := x.client.CreateDestinationChainPlayWithResponse(t.Context(), dest, apiclient.DestinationChainPlayRequest{
			Source: apiclient.TestSource{Kind: apiclient.TestSourceKindExample}, SeverityLevel: new(apiclient.SeverityLevelCritical),
		})
		if err != nil || play.JSON200 == nil {
			t.Fatalf("play: %v %v", play, err)
		}
		if lines := chainPlayLines(play.JSON200); !slices.Contains(lines, entry) {
			t.Fatalf("play %v, want %s", lines, entry)
		}
	}
	checkRule(false, "+0 direct skipped 1 important @ivan direct_message no_account_link")
	if len(b.bridgeCalls(http.MethodPost, path)) != len(calls)+1 {
		t.Fatal("posted after withdrawal of support")
	}

	// The stored action works again. Exercise the same private binding on a signed push.
	caps = fakebridge.DefaultConfig().Capabilities
	caps.DirectMessages.Pages = new(true)
	configure()
	checkRule(true, "+0 direct direct_message 1 important @ivan direct_message")
	a := b.api.do(http.MethodGet, "/api/v1/connections/"+b.conn, "")
	var conn map[string]any
	decode(t, a, &conn)
	conn = b.api.json(http.MethodPut, "/api/v1/connections/"+b.conn, fmt.Sprintf(`{"type":"bridge","name":%q,
        "base_url":%q,"event_delivery":"push","push_secret":%q,"proxy":{"enabled":false},"limiter":%s}`,
		conn["name"], conn["base_url"], pushSecret, mustJSON(conn["limiter"])), http.StatusOK, "If-Match", a.header.Get("ETag"))
	b.configure(`{"push":{"url":"` + fmt.Sprint(conn["callback_url"]) + `","secret":"` + pushSecret + `"}}`)
	e.check(b.conn)
	g = fire("pushed")
	m = page(g)
	foreign(true)
	b.bridgeFault(problemFault(path+"/"+m.ID, 404, "gone", "private"))
	b.press(m.ID, fakebridge.AliceID, "Snooze 1h")
	x.adv(2)
	x.checkPageEdit(g, "failed")
	if x.alertGroup(g)["status"] != "snoozed" {
		t.Fatal("missing Snooze through push")
	}
}
