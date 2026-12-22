// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

func (x *directFixture) privatePage(cluster string) (string, faketelegram.Message) {
	x.t.Helper()
	x.adv(2)
	g := x.fire(cluster, "APIDown", "direct", false)
	x.delivered(g, 1)
	for _, m := range x.privatePages(7001) {
		if strings.Contains(m.Text, "/alert-groups/"+g+"\n") {
			return g, m
		}
	}
	x.t.Fatal("no Page for " + g)
	return "", faketelegram.Message{}
}

// Keep the original signed action for a press delayed until after the edit
// removed the keyboard. The fake still supplies the actual chat and message.
func (x *directFixture) pressPage(m faketelegram.Message, from int, label, want string) {
	x.t.Helper()
	var kb struct {
		Rows [][]struct {
			Text string `json:"text"`
			Data string `json:"callback_data"`
		} `json:"inline_keyboard"`
	}
	if err := json.Unmarshal(m.ReplyMarkup, &kb); err != nil {
		x.t.Fatal(err)
	}
	var action string
	for _, row := range kb.Rows {
		for _, b := range row {
			if b.Text == label {
				action = b.Data
			}
		}
	}
	if action == "" {
		x.t.Fatal("missing button " + label)
	}
	before := len(x.answers())
	x.fake(http.MethodPost, x.ftg+"/press", fmt.Sprintf(`{"chat":7001,"message_id":%d,"from":{"id":%d},"data":%q}`, m.ID, from, action))
	eventually(x.t, "the private answer to "+label, func() bool { return len(x.answers()) > before })
	if a := x.answers()[before]; !a.OK || !strings.Contains(a.Text, want) {
		x.t.Fatalf("%s: got %q, accepted %t, want %q", label, a.Text, a.OK, want)
	}
}

func (x *directFixture) checkPageEdit(g, outcome string) {
	x.t.Helper()
	x.waitDirect(g, "d.edit_state='"+outcome+"' AND d.edit_attempts=1 AND p.state='delivered' AND u.outcome='delivered'", 1)
	list, err := x.client.ListEscalationChainRunsWithResponse(x.t.Context(), x.id, nil)
	if err != nil || list.JSON200 == nil {
		x.t.Fatalf("read runs: %v", err)
	}
	for _, run := range list.JSON200.Items {
		if run.AlertGroup.Id != g {
			continue
		}
		for _, st := range run.Steps {
			for _, p := range st.Pages {
				if p.Kind == "direct_message" && p.Outcome == "delivered" && p.Reason.IsNull() && !p.DirectEdit.IsNull() && string(p.DirectEdit.MustGet()) == outcome {
					return
				}
			}
		}
	}
	x.t.Fatalf("no delivered Page with edit outcome %s for %s", outcome, g)
}

func (x *directFixture) checkPageText(original faketelegram.Message, status string) {
	x.t.Helper()
	for _, m := range x.privatePages(7001) {
		if m.ID != original.ID {
			continue
		}
		heading, body, _ := strings.Cut(original.Text, "\n")
		if len(m.Edits) != 1 || len(m.ReplyMarkup) != 0 || !strings.HasPrefix(m.Text, heading+"\n"+status) || !strings.HasSuffix(m.Text, "\n"+body) {
			x.t.Fatalf("private message %d: %d edits, %d keyboard bytes, text %q", m.ID, len(m.Edits), len(m.ReplyMarkup), m.Text)
		}
		return
	}
	x.t.Fatal("lost a private message")
}

func TestDirectMessagesTelegramPresses(t *testing.T) {
	x := newDirectFixture(t)
	x.save(x.ivan.id, x.telegram)
	g, m := x.privatePage("ack")
	x.pressPage(m, 7001, "Acknowledge", "Done: Acknowledge")
	x.adv(2)
	x.checkPageEdit(g, "edited")
	x.checkPageText(m, "Acknowledged by Ivan at ")
	first := x.timeline(g, "&kind=status")[0]
	if first.Event != "acknowledged" || first.Actor.Transport != "telegram" || first.Actor.Name != "Ivan" {
		t.Fatalf("acknowledgement %+v", first)
	}
	reqs := x.requests()
	if answered, edited := lastIndex(reqs, "answerCallbackQuery"), lastIndex(reqs, "editMessageText"); answered < 0 || edited < answered {
		t.Fatalf("answer at %d, edit at %d", answered, edited)
	}
	records := x.waitRecords("private Telegram edit", "connection="+x.conn+"&operation=editMessageText&alert_group="+g, 1)
	row, _ := x.requestRecord(records[0]["id"].(string))
	body := row["request_body"].(string) + row["response_body"].(string)
	if len(records) != 1 || strings.Contains(body, "7001") || strings.Contains(body, "reply_markup") || !strings.Contains(body, "Acknowledged by Ivan") {
		t.Fatal("the edit Request log must hide private addresses and retain the status without buttons")
	}
	x.command(g, "unacknowledge")
	x.command(g, "resolve")
	x.adv(2)
	x.checkPageText(m, "Acknowledged by Ivan at ")

	g, m = x.privatePage("snooze")
	x.pressPage(m, 7001, "Snooze 4h", "Done: Snooze")
	ag := x.alertGroup(g)
	until, err := time.Parse(time.RFC3339, fmt.Sprint(ag["snooze_until"]))
	if d := until.Sub(readClock(t, x.r).Now); ag["status"] != "snoozed" || err != nil || d < 4*time.Hour-time.Minute || d > 4*time.Hour {
		t.Fatalf("Snooze: %s, duration %s", ag["status"], d)
	}
	x.adv(2)
	x.checkPageEdit(g, "edited")
	x.checkPageText(m, "Snoozed by Ivan until ")
	x.command(g, "unsnooze")
	x.command(g, "resolve")
	x.adv(2)
	x.checkPageText(m, "Snoozed by Ivan until ")

	g, m = x.privatePage("resolved")
	x.alert("resolved", "a", x.labels("direct", "resolved", "warning"), `,"status":"resolved"`)
	x.notify("resolved", "some alerts resolved")
	x.checkPageEdit(g, "edited")
	x.checkPageText(m, "Resolved at ")
	x.pressPage(m, 7001, "Acknowledge", "Already resolved.")
	before := len(x.privatePages(7001))
	x.adv(60)
	x.alert("resolved", "a", x.labels("direct", "resolved", "warning"), `,"status":"firing","starts_at":"now"`)
	x.notify("resolved", "new alerts added")
	x.delivered(g, 1)
	pages := x.privatePages(7001)
	if len(pages) != before+1 || pages[before].ID == m.ID || len(pages[before].ReplyMarkup) == 0 {
		t.Fatal("Reopen did not send a new Page")
	}
	x.checkPageText(m, "Resolved at ")
}

func TestDirectMessagesTelegramRefusals(t *testing.T) {
	x := newDirectFixture(t)
	x.save(x.ivan.id, x.telegram)
	olga := x.person("Olga", "olga", "responder")
	if got := x.private(devmode.TelegramConnectionBotToken, 7002, "olga_t", "/start "+x.startTelegram(olga, x.conn)); got != "Linked to Muster user Olga (olga)" {
		t.Fatal("Olga could not link her account")
	}
	g, m := x.privatePage("refused")
	x.pressPage(m, 7002, "Acknowledge", "This message was not sent to you")
	eventually(t, "the refusal logged against the direct message", func() bool {
		for _, r := range x.h.Replicas {
			if strings.Contains(r.Output(), `"event":"telegram_press","connection":"`+x.conn+`","group":"`+g+
				`","command":"acknowledge","outcome":"other_user","direct_message":"DM`) {
				return true
			}
		}
		return false
	})
	x.pressPage(m, 7003, "Acknowledge", "/profile")
	path := "/api/v1/users/" + x.ivan.id
	role := func(value string) {
		t.Helper()
		u := x.api.do(http.MethodGet, path, "")
		x.api.json(http.MethodPut, path, `{"name":"Ivan","role":"`+value+`"}`, http.StatusOK, "If-Match", u.header.Get("ETag"))
	}
	role("viewer")
	x.pressPage(m, 7001, "Acknowledge", "You are not permitted")
	role("responder")
	x.api.json(http.MethodPost, path+"/disable", "", http.StatusOK)
	x.pressPage(m, 7001, "Snooze 1h", "Your Muster account is disabled")
	x.api.json(http.MethodPost, path+"/enable", "", http.StatusOK)
	if x.alertGroup(g)["status"] != "firing" {
		t.Fatal("a refused press changed the group")
	}
	x.ack(olga.pat, g)
	x.checkPageEdit(g, "edited")
	x.pressPage(m, 7001, "Acknowledge", "Already taken by Olga")
	x.pressPage(m, 7001, "Snooze 1h", "Already taken by Olga")
	ag := x.alertGroup(g)
	owner, _ := ag["owner"].(map[string]any)
	if ag["status"] != "acknowledged" || owner["login"] != "olga" {
		t.Fatal("a delayed press took over the Alert Group")
	}
	x.checkPageText(m, "Acknowledged by Olga at ")

	g, m = x.privatePage("deleted")
	x.fake(http.MethodDelete, fmt.Sprintf("%s/chats/7001/messages/%d", x.ftg, m.ID), "")
	x.command(g, "acknowledge")
	x.checkPageEdit(g, "failed")
	x.adv(60)
	x.waitDirect(g, "d.edit_error IS NOT NULL AND d.edit_attempts=1 AND d.edit_next_attempt_at IS NULL", 1)

	g, m = x.privatePage("unlinked")
	x.api.json(http.MethodDelete, path+"/account-links/"+*x.telegram.AccountLinkId, "", http.StatusNoContent)
	x.pressPage(m, 7001, "Acknowledge", "/profile")
	if x.alertGroup(g)["status"] != "firing" {
		t.Fatal("an unlinked press changed the group")
	}
	x.command(g, "acknowledge")
	x.adv(60)
	x.waitDirect(g, "d.state='sent' AND d.account_link_id IS NULL AND d.chat_id='7001' AND d.message_id IS NOT NULL AND d.edit_state='none' AND d.edit_attempts=0", 1)
	for _, p := range x.privatePages(7001) {
		if p.ID == m.ID && len(p.Edits) == 0 && p.Text == m.Text {
			return
		}
	}
	t.Fatal("the original message was removed or edited after unlinking")
}

// A Connection save holds its row through setWebhook. Only the offset write
// can wait for it. The command, including its private answer, must finish.
func TestDirectMessagesTelegramSave(t *testing.T) {
	x := newDirectFixture(t)
	x.save(x.ivan.id, x.telegram)
	g, m := x.privatePage("save")
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, x.h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id int64
	if err := tx.QueryRow(ctx, `SELECT id FROM connections WHERE public_id=$1 FOR NO KEY UPDATE`, x.conn).Scan(&id); err != nil {
		t.Fatal(err)
	}
	x.pressPage(m, 7001, "Acknowledge", "Done: Acknowledge")
	if x.alertGroup(g)["status"] != "acknowledged" {
		t.Fatal("the answer preceded the command")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	x.updatesReceived()
	x.adv(2)
	x.checkPageEdit(g, "edited")
}
