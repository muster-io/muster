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

	buttonid "github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/pkg/apiclient"
)

// privatePages excludes /start and the bot's confirmation of an Account link.
func (x *directFixture) privatePages(id int64) []faketelegram.Message {
	var pages []faketelegram.Message
	for _, m := range x.chat(id) {
		if m.From != nil && m.From.ID == faketelegram.BotID && strings.HasPrefix(m.Text, "Page · ") {
			pages = append(pages, m)
		}
	}
	return pages
}

func (x *directFixture) waitDirect(group, condition string, n int64) {
	x.t.Helper()
	eventually(x.t, fmt.Sprintf("%s: %d direct messages with %s", group, n, condition), func() bool {
		return x.h.count(x.t, `SELECT count(*) FROM direct_messages d JOIN alert_groups g ON g.id=d.alert_group_id
			JOIN pages p ON p.id=d.page_id JOIN page_users u ON u.page_id=p.id AND u.user_id=d.user_id
			WHERE g.public_id='`+group+`' AND `+condition) == n
	})
}

func (x *directFixture) delivered(group string, n int64) {
	x.t.Helper()
	x.waitDirect(group, `d.state='sent' AND d.chat_id='7001' AND d.message_id IS NOT NULL AND d.edit_state='none'
		AND p.state='delivered' AND u.outcome='delivered'`, n)
}

func (x *directFixture) refused(group, reason string) {
	x.t.Helper()
	x.waitDirect(group, `d.state='not_delivered' AND d.reason='`+reason+`' AND p.state='not_delivered'
		AND u.outcome='not_delivered' AND u.reason=d.reason AND d.last_error IS NULL`, 1)
	if got := x.pageEntries(group, "page_not_delivered"); !slices.Equal(got, []string{"page_not_delivered/" + reason + "/ivan"}) {
		x.t.Fatalf("refusal: %q", got)
	}
	x.waitAssignees(group)
}

func (x *directFixture) counts(delivered, refused int) {
	x.t.Helper()
	count := func(outcome string) int {
		var n int
		for _, r := range x.h.Replicas {
			n += metricValue(x.t, r, `muster_pages_total{chain="`+x.id+`",kind="direct_message",outcome="`+outcome+`"}`)
		}
		return n
	}
	eventually(x.t, fmt.Sprintf("%d delivered and %d not delivered", delivered, refused), func() bool {
		return count("delivered") == delivered && count("not_delivered") == refused
	})
}

func (x *directFixture) faultChat(id int64, f fakeserver.Fault) {
	x.t.Helper()
	f.Path = "/bot*/sendMessage"
	f.BodyContains = fmt.Sprintf(`"chat_id":%d,`, id)
	b, err := json.Marshal(f)
	if err != nil {
		x.t.Fatal(err)
	}
	x.fake(http.MethodPost, x.ftg+"/faults", string(b))
}

// TestDirectMessagesTelegram delivers a Page with no Destination, using a real
// Account link, an On-call shift and the Alertmanager ingestion path.
func TestDirectMessagesTelegram(t *testing.T) {
	x := newDirectFixture(t)
	x.save(x.ivan.id, x.telegram, apiclient.NotificationRuleAction{Kind: "wait", WaitSeconds: new(180)}, x.telegram)
	x.group("first", "PaymentsAPIDown")
	x.alert("first", "a", `{"team":"direct","severity":"critical","cluster":"now","instance":"secret-instance","region":"secret-region"}`,
		`,"annotations":{"description":"secret-description","private":"secret-annotation"}`)
	x.notify("first", "first notification")
	g := x.groupOf("now")
	x.delivered(g, 1)
	x.waitAssignees(g, "ivan/devops")
	x.counts(1, 0)
	pages := x.privatePages(7001)
	if len(pages) != 1 {
		t.Fatalf("first Page: %d sends", len(pages))
	}
	m := pages[0]
	want := fmt.Sprintf("Page · critical\nStep 1 of the chain direct · On-call of devops Main · important\n"+
		"PaymentsAPIDown\n#%d http://localhost:8080/alert-groups/%s\nRoute direct", x.number(g), g)
	if m.Text != want || m.ParseMode != "" || m.DisableNotification || len(m.Edits) != 0 {
		t.Fatalf("private Page: %q, want %q", m.Text, want)
	}
	if got := buttons(t, m.ReplyMarkup); !slices.Equal(got, []string{"Acknowledge", "Snooze 1h", "Snooze 4h", "Snooze 24h"}) {
		t.Fatalf("private keyboard: %q", got)
	}
	var kb struct {
		Rows [][]struct {
			Data string `json:"callback_data"`
		} `json:"inline_keyboard"`
	}
	if err := json.Unmarshal(m.ReplyMarkup, &kb); err != nil || len(kb.Rows) != 2 || len(kb.Rows[0]) != 1 || len(kb.Rows[1]) != 3 {
		t.Fatalf("keyboard rows: %v", err)
	}
	records := x.waitRecords("private Telegram send", "connection="+x.conn+"&operation=sendMessage&alert_group="+g, 1)
	row, _ := x.requestRecord(records[0]["id"].(string))
	request, response := row["request_body"].(string), row["response_body"].(string)
	if len(records) != 1 || strings.Contains(request+response, "7001") || !strings.Contains(request, `"chat_id":"[redacted]"`) ||
		!strings.Contains(response, `"id":"[redacted]"`) || !strings.Contains(request, "PaymentsAPIDown") || !strings.Contains(response, "PaymentsAPIDown") {
		t.Fatal("private Request log record did not mask addresses and keep text")
	}
	for _, buttons := range kb.Rows {
		for _, b := range buttons {
			if !buttonid.LooksSigned(b.Data) || strings.Contains(request+response, b.Data) {
				t.Fatal("unsigned or unmasked private button")
			}
		}
	}
	x.adv(180)
	x.delivered(g, 2)
	pages = x.privatePages(7001)
	if len(pages) != 2 || pages[1].Text != strings.Replace(want, "important", "important, again", 1) {
		t.Fatalf("repeat: %d Pages", len(pages))
	}
	x.adv(2)
	stop := x.fire("stop", "Stopped", "direct", false)
	x.delivered(stop, 1)
	x.command(stop, "acknowledge")
	x.adv(180)
	if len(x.privatePages(7001)) != 3 || !slices.Equal(x.pageEntries(stop, "paged"), []string{"paged/ivan"}) {
		t.Fatal("another Page after Acknowledge")
	}
	x.counts(3, 0)
}

// TestDirectMessagesTelegramFailures keeps a real Telegram Destination on
// the same Connection, then gives the channel and the person opposite outcomes.
func TestDirectMessagesTelegramFailures(t *testing.T) {
	x := newDirectFixture(t)
	x.save(x.ivan.id, x.telegram)
	var created struct {
		Destination struct {
			ID string `json:"id"`
		} `json:"destination"`
	}
	decode(t, x.create("channel", "@muster_alerts", 100), &created)
	dest := created.Destination.ID
	x.routes.route("channel", []string{dest}, nil, nil)
	for i, tc := range []struct {
		state               string
		code                int
		description, reason string
	}{
		{`{"blocked":true}`, 0, "", "bot_blocked"},
		{`{"started":false}`, 0, "", "direct_messages_not_accepted"},
		{`{"started":true}`, 403, "Forbidden: user is deactivated", "account_unavailable"},
		{"", 400, "Bad Request: chat not found", "account_unavailable"},
		{"", 401, "Unauthorized", "direct_refused"},
		{"", 400, "a new refusal", "direct_unknown"},
	} {
		if tc.state != "" {
			x.fake(http.MethodPut, x.ftg+"/people/7001", tc.state)
		}
		if tc.code != 0 {
			x.faultChat(7001, fakeserver.Fault{Status: tc.code, Times: 1,
				Body: fmt.Sprintf(`{"ok":false,"error_code":%d,"description":%q}`, tc.code, tc.description)})
		}
		g := x.fire(fmt.Sprintf("failure-%d", i), "Rejected", "direct", false)
		x.refused(g, tc.reason)
		x.counts(0, i+1)
	}
	// The first 503 is retried, the next exhausts the time budget. Neither
	// attempt contributes a separate Timeline entry or affects another chat.
	x.faultChat(7001, fakeserver.Fault{Status: 503, Times: 2, Body: `{"ok":false,"error_code":503,"description":"unavailable"}`})
	g := x.fire("budget", "Transient", "direct", false)
	x.waitDirect(g, `d.state='waiting' AND d.attempts=1 AND d.last_error_class='transient'`, 1)
	if len(x.pageEntries(g, "page_not_delivered")) != 0 {
		t.Fatal("counted an intermediate failure")
	}
	x.adv(1801)
	x.refused(g, "direct_budget_used")
	x.counts(0, 7)
	if x.health(dest).State != "healthy" || len(x.privatePages(7001)) != 0 {
		t.Fatal("a private failure broke the channel or sent a Page")
	}
	for _, a := range x.internalAlerts() {
		if strings.Contains(a, "Broken") {
			t.Fatalf("private refusal raised %s", a)
		}
	}
	x.member(faketelegram.ChannelID, faketelegram.Member{Status: faketelegram.StatusAdministrator, CanEditMessages: true})
	x.fire("channel", "Channel", "channel", false)
	x.waitHealth(dest, "broken")
	eventually(t, "Broken Destination Snapshot processed", func() bool { return x.h.count(t, `SELECT count(*) FROM stored_snapshots WHERE state='pending'`) == 0 })
	sent := x.fire("works", "Private", "direct", false)
	x.delivered(sent, 1)
	if x.health(dest).State != "broken" || len(x.privatePages(7001)) != 1 {
		t.Fatal("the Broken channel and private chat were coupled")
	}
	x.counts(1, 7)
}

// TestDirectMessagesTelegramHolds uses distinct people and the same bot. A
// cancelled Page leaves the chat hold in place, and a second chat's 429 holds
// the Connection across replicas until the development clock passes its end.
func TestDirectMessagesTelegramHolds(t *testing.T) {
	x := newDirectFixture(t)
	x.save(x.ivan.id, x.telegram)
	other := x.person("Olga", "olga", "responder")
	token := x.startTelegram(other, x.conn)
	if got := x.private(devmode.TelegramConnectionBotToken, 7002, "olga_t", "/start "+token); got != "Linked to Muster user Olga (olga)" {
		t.Fatal("second Account link failed")
	}
	links := other.session.json(http.MethodGet, "/api/v1/me/account-links", "", http.StatusOK)
	link := linkOf(t, links, "telegram")["id"].(string)
	x.save(other.id, apiclient.NotificationRuleAction{Kind: "direct_message", AccountLinkId: &link})
	x.api.json(http.MethodPost, "/api/v1/teams/"+x.team+"/users", `{"user_id":"`+other.id+`"}`, http.StatusCreated)
	id := x.chain("people", `{"kind":"page_people","user_ids":["`+other.id+`"],"importance":"important"}`)
	x.routes.route("people", nil, []string{id}, nil)
	x.faultChat(7001, fakeserver.Fault{Status: 429, RetryAfterSeconds: 15, Times: 1})
	a := x.fire("a", "First", "direct", false)
	x.waitDirect(a, `d.state='waiting' AND d.last_error_class='retry_after' AND d.attempts=0`, 1)
	x.command(a, "acknowledge")
	x.waitDirect(a, `d.state='dropped' AND d.reason IS NULL`, 1)
	b := x.fire("b", "Next", "direct", false)
	x.waitDirect(b, `d.state='waiting' AND d.attempts=0 AND d.next_attempt_at>d.created_at`, 1)
	x.faultChat(7002, fakeserver.Fault{Status: 429, RetryAfterSeconds: 60, Times: 1})
	c := x.fire("c", "Second", "people", false)
	x.waitDirect(c, `d.state='waiting' AND d.last_error_class='retry_after' AND d.attempts=0`, 1)
	x.adv(16)
	x.waitDirect(b, `d.state='waiting' AND d.attempts=0 AND d.next_attempt_at>=d.created_at+interval '50 seconds'`, 1)
	if len(x.privatePages(7001))+len(x.privatePages(7002)) != 0 {
		t.Fatal("sent during a Connection hold")
	}
	enabled := func(value bool) {
		if a := putOrganization(x.api, func(m map[string]any) { m["direct_messages"] = value }); a.status != http.StatusOK {
			t.Fatalf("change Organization: %d", a.status)
		}
	}
	x.command(c, "acknowledge")
	enabled(false)
	x.adv(46)
	x.refused(b, "direct_messages_disabled")
	x.counts(0, 1)
	if len(x.privatePages(7001))+len(x.privatePages(7002)) != 0 {
		t.Fatal("sent the stopped or disabled Page")
	}
	enabled(true)
	next := x.fire("on", "Enabled", "direct", false)
	x.delivered(next, 1)
	x.counts(1, 1)
	if len(x.privatePages(7001)) != 1 {
		t.Fatal("first Page after enabling did not arrive")
	}
}

// TestDirectMessagesTelegramSpacing uses one Snapshot so all the alerts
// compete before either replica can claim. The first send gets a 429. All
// eleven Pages must reach the end of the same hold. After one send, stop one
// of the ten remaining Pages while it waits for the person's spacing.
func TestDirectMessagesTelegramSpacing(t *testing.T) {
	x := newDirectFixture(t)
	x.save(x.ivan.id, x.telegram)
	x.faultChat(7001, fakeserver.Fault{Status: 429, RetryAfterSeconds: 15, Times: 1})
	x.group("batch", "Batch")
	for i := range 11 {
		name, severity := fmt.Sprintf("cluster-%02d", i), "warning"
		if i >= 6 {
			severity = "critical"
		}
		x.alert("batch", name, x.labels("direct", name, severity), "")
	}
	x.notify("batch", "first notification")
	stopped := x.groupOf("cluster-05")
	eventually(t, "eleven private Pages waiting at the same retry_after deadline", func() bool {
		return x.h.count(t, `SELECT count(*) FROM direct_messages d JOIN telegram_chat_holds h
			ON h.connection_id=d.connection_id AND h.chat_id='7001'
			WHERE d.attempts=0 AND d.state='waiting' AND d.next_attempt_at=h.held_until`) == 11
	})
	if x.h.count(t, `SELECT (max(created_at)-min(created_at)<interval '1 second')::int FROM direct_messages`) != 1 {
		t.Fatal("the Snapshot did not queue the batch together")
	}
	x.adv(16)
	x.waitDirect(stopped, `d.state='waiting' AND d.attempts=0 AND
		d.next_attempt_at=(SELECT max(sent_at)+interval '1 second' FROM direct_messages)`, 1)
	x.command(stopped, "acknowledge")
	x.waitDirect(stopped, `d.state='dropped' AND d.reason IS NULL`, 1)
	for i := 1; i <= 10; i++ {
		eventually(t, fmt.Sprintf("%d sends", i), func() bool {
			return x.h.count(t, `SELECT count(*) FROM direct_messages WHERE state='sent'`) >= int64(i)
		})
		if i < 10 {
			x.adv(2)
		}
	}
	pages := x.privatePages(7001)
	if len(pages) != 10 {
		t.Fatalf("batch: %d messages", len(pages))
	}
	for i, m := range pages {
		severity := "critical"
		if i >= 5 {
			severity = "warning"
		}
		if !strings.HasPrefix(m.Text, "Page · "+severity+"\n") || strings.Contains(m.Text, stopped) {
			t.Fatalf("Page %d: %q", i, m.Text)
		}
	}
	// Fake message_id supplies the actual order, sent_at is the business clock
	// shared by the two workers. The fake itself timestamps on real time.
	if x.h.count(t, `SELECT count(*) FROM (
		SELECT sent_at - lag(sent_at) OVER(ORDER BY message_id::bigint) AS elapsed
		FROM direct_messages WHERE state='sent' AND attempts=1 AND chat_id='7001'
	) s WHERE elapsed >= interval '1 second'`) != 9 {
		t.Fatal("messages sent less than one second apart or out of order")
	}
	if len(x.pageEntries(stopped, "page_not_delivered")) != 0 {
		t.Fatal("a stop counted as a refusal")
	}
	x.counts(10, 0)
}
