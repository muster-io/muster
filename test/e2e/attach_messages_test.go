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
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

// attachMessages drives S-205 on the setup of the timers' tests — the Mattermost Destination alerts and the Telegram
// channel, bob linked in both — with the fake's second Slack app in HTTP mode, where bob is linked too, and Ivan, a
// Responder, who attaches and detaches through the API.
type attachMessages struct {
	*timersEnv
	ivan   patClient
	sl     *slk
	slDest string
}

// zw is the zero-width space that neutralizes the `@` of a login a Quiet reply names.
var zw = string(rune(0x200b))

// on is e reporting to t, for a subtest.
func (e *attachMessages) on(t *testing.T) *attachMessages {
	c := *e
	c.timersEnv = e.timersEnv.on(t)
	c.ivan.t = t
	c.sl = &slk{mm: c.mm, fs: e.sl.fs, conn: e.sl.conn, dest: e.sl.dest}
	return &c
}

// state is the status and the Owner's login of the Alert Group.
func (e *attachMessages) state(id string) string {
	e.t.Helper()
	g := e.alertGroup(id)
	owner := "-"
	if o, ok := g["owner"].(map[string]any); ok {
		owner = fmt.Sprint(o["login"])
	}
	return fmt.Sprint(g["status"]) + " " + owner
}

// sounding counts the notifications with sound of the fake Telegram server.
func (e *attachMessages) sounding() int {
	e.t.Helper()
	n := 0
	for _, x := range e.notifications() {
		if x.Sound {
			n++
		}
	}
	return n
}

// mmLoud reports whether the fake Mattermost server notified anyone of a post in channel that previews text.
func (e *attachMessages) mmLoud(channel, text string) bool {
	e.t.Helper()
	return slices.ContainsFunc(e.mm.notifications(), func(n fakemattermost.Notification) bool {
		return n.ChannelID == channel && strings.Contains(n.Preview, text)
	})
}

// route creates the Route name for team to the Destinations of Mattermost and Slack, Telegram's with telegram, and the
// critical Destination critical when it is not empty, without ack timeout and Reminders, in the language lang. The fake
// Telegram server limits the messages of a chat per minute as Telegram does, so only the first scenario goes there:
// the clock of a limit's retry after does not move in this test.
func (e *attachMessages) route(name, team, lang, critical string, telegram bool) {
	e.t.Helper()
	var profiles struct {
		Items []struct {
			ID     string         `json:"id"`
			Policy map[string]any `json:"policy"`
		} `json:"items"`
	}
	decode(e.t, e.api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	var policy map[string]any
	for _, p := range profiles.Items {
		if p.ID == "paging" {
			policy = p.Policy
		}
	}
	calm(policy)
	policy["language"] = lang
	entries := []map[string]string{}
	dests := []string{e.mmDest, e.slDest}
	if telegram {
		dests = append(dests, e.tgDest)
	}
	for _, d := range dests {
		entries = append(entries, map[string]string{"destination_id": d, "severity_condition": "any"})
	}
	if critical != "" {
		entries = append(entries, map[string]string{"destination_id": critical, "severity_condition": "critical"})
	}
	body, _ := json.Marshal(map[string]any{"name": name, "urgent": false, "group_key": []string{"alertname", "cluster"},
		"matchers": []map[string]string{{"label": "team", "op": "=", "value": team}}, "destination_entries": entries,
		"policy": policy})
	e.api.json(http.MethodPost, "/api/v1/routes", string(body), http.StatusCreated)
}

func (e *attachMessages) attach(g, main string) {
	e.t.Helper()
	e.ivan.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/attach", `{"main_alert_group_id":"`+main+`"}`,
		http.StatusOK)
	e.settled()
}

func (e *attachMessages) detach(g string) {
	e.t.Helper()
	e.ivan.json(http.MethodPost, "/api/v1/alert-groups/"+g+"/detach", "", http.StatusOK)
	e.settled()
}

// settled is settle that names, when it times out, the due timers, the pending Thread replies and deliveries and the
// pending webhook events it waits for.
func (e *attachMessages) settled() {
	e.t.Helper()
	now := readClock(e.t, e.r).Now.UTC().Format(time.RFC3339Nano)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if e.h.count(e.t, `SELECT (SELECT count(*) FROM timers WHERE deadline <= '`+now+`')
			+ (SELECT count(*) FROM thread_replies r JOIN destinations d ON d.id = r.destination_id
				WHERE r.state = 'pending' AND d.health = 'healthy')
			+ (SELECT count(*) FROM deliveries x JOIN destinations d ON d.id = x.destination_id
				WHERE x.state = 'pending' AND d.health = 'healthy')
			+ (SELECT count(*) FROM webhook_events WHERE state = 'pending')`) == 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	e.t.Fatalf("not settled: %s", e.h.text(e.t, `SELECT coalesce(string_agg(x, '; '), '') FROM (
		SELECT 'timer ' || t.kind || ' of ' || g.number || ' at ' || t.deadline AS x FROM timers t
			JOIN alert_groups g ON g.id = t.alert_group_id WHERE t.deadline <= '`+now+`'
		UNION ALL SELECT 'reply ' || r.event || ' of ' || g.number || ' in ' || d.name || ' (published '
			|| (x.published_at IS NOT NULL) || ', ' || x.state || ') due ' || r.next_attempt_at FROM thread_replies r
			JOIN destinations d ON d.id = r.destination_id JOIN deliveries x ON x.id = r.delivery_id
			JOIN alert_groups g ON g.id = r.alert_group_id WHERE r.state = 'pending'
		UNION ALL SELECT 'delivery of ' || g.number || ' in ' || d.name || ' due ' || x.next_attempt_at || ' after '
			|| x.attempts || ' attempts, ' || coalesce(x.last_error, '-') FROM deliveries x
			JOIN destinations d ON d.id = x.destination_id JOIN alert_groups g ON g.id = x.alert_group_id
			WHERE x.state = 'pending'
		UNION ALL SELECT 'webhook event ' || w.event FROM webhook_events w WHERE w.state = 'pending') s`))
}

// mmRoot waits until the live Mattermost Root message of #n in the channel alerts has an attachment whose title or
// text contains want, and returns the post.
func (e *attachMessages) mmRoot(n int, want string) mmPost {
	e.t.Helper()
	var got mmPost
	eventually(e.t, fmt.Sprintf("the root message of #%d with %q", n, want), func() bool {
		for _, p := range e.roots(n) {
			if p.ChannelID == fakemattermost.ChannelAlerts && p.DeleteAt == 0 && len(p.Attachments) == 1 &&
				(strings.Contains(p.Attachments[0].Text, want) || strings.Contains(p.Attachments[0].Title, want)) {
				got = p
			}
		}
		return got.ID != ""
	})
	return got
}

// mmPost waits until the Mattermost post id has an attachment whose text is want, and returns it.
func (e *attachMessages) mmPost(id, want string) mmAttachment {
	e.t.Helper()
	var got mmAttachment
	eventually(e.t, fmt.Sprintf("the post %s with %q", id, want), func() bool {
		p := e.post(id)
		if len(p.Attachments) != 1 {
			return false
		}
		got = p.Attachments[0]
		return got.Text == want
	})
	return got
}

// mmLine waits until a live Root message in the Mattermost channel is the line want, the line of an attached Alert
// Group, which has no title, and returns the post.
func (e *attachMessages) mmLine(channel, want string) mmPost {
	e.t.Helper()
	var got mmPost
	eventually(e.t, fmt.Sprintf("the line %q in %s", want, channel), func() bool {
		for _, p := range e.posts() {
			if p.RootID == "" && p.ChannelID == channel && p.DeleteAt == 0 && len(p.Attachments) == 1 &&
				p.Attachments[0].Text == want {
				got = p
			}
		}
		return got.ID != ""
	})
	return got
}

// linked is the line of an attached Alert Group as Mattermost shows it: its text linked to the page of main.
func linked(text, main string) string {
	return "[" + text + "](" + devmode.PublicURL + "/alert-groups/" + main + ")"
}

// slText is the text of the sections of the Slack message ts, outside any attachment, and whether it has an attachment.
func (e *attachMessages) slText(ts string) (string, bool) {
	e.t.Helper()
	m := e.sl.message(ts)
	var out []string
	for _, b := range m.Top {
		if b.Type == "section" && b.Text != nil {
			out = append(out, b.Text.Text)
		}
	}
	return strings.Join(out, "\n"), len(m.Attachments) > 0
}

// mmReplies are the messages of the Thread of the post root in Mattermost.
func (e *attachMessages) mmReplies(root string) []string {
	e.t.Helper()
	var out []string
	for _, p := range e.replies(root) {
		out = append(out, p.Message)
	}
	return out
}

// tgPost waits until the Telegram channel post id contains want and returns it.
func (e *attachMessages) tgPost(id int64, want string) faketelegram.Message {
	e.t.Helper()
	var got faketelegram.Message
	eventually(e.t, fmt.Sprintf("the channel post %d with %q", id, want), func() bool {
		for _, m := range e.messages(faketelegram.ChannelID) {
			if m.ID == id && strings.Contains(m.Text, want) {
				got = m
			}
		}
		return got.ID != 0
	})
	return got
}

// tgGroupText waits until a message of the discussion group contains want.
func (e *attachMessages) tgGroupText(want string) {
	e.t.Helper()
	eventually(e.t, "a message of the discussion group with "+want, func() bool {
		return slices.ContainsFunc(e.messages(faketelegram.GroupID), func(m faketelegram.Message) bool {
			return strings.Contains(m.Text, want)
		})
	})
}

// slRoot waits until the last Slack Root message of #n titled title has a body that contains want, and returns it.
func (e *attachMessages) slRoot(n int, title, want string) slackMessage {
	e.t.Helper()
	var got slackMessage
	eventually(e.t, fmt.Sprintf("the slack root message of #%d with %q", n, want), func() bool {
		ms := e.sl.roots(n, title)
		if len(ms) == 0 || len(ms[len(ms)-1].Attachments) != 1 {
			return false
		}
		got = ms[len(ms)-1]
		return strings.Contains(got.body(e.t), want)
	})
	return got
}

// mmAnswer is the private answer of the last press in Mattermost: the ephemeral post the bot made, or the answer's
// ephemeral_text.
func (e *attachMessages) mmAnswer(res fakemattermost.PressResult) string {
	e.t.Helper()
	var a struct {
		Text string `json:"ephemeral_text"`
	}
	_ = json.Unmarshal(res.Answer, &a)
	if a.Text != "" {
		return a.Text
	}
	eph := e.ephemeral()
	if len(eph) == 0 {
		return ""
	}
	return eph[len(eph)-1].Message
}

// TestAttachMessages is S-205 against `muster dev` with the fake Alertmanager, Mattermost, Telegram and Slack servers
// and the development clock, on the setup of scenario 1 of C-37: PostgresPrimaryDown #M fires on the Route databases,
// CheckoutLatencyHigh #A on payments.
//
//   - Attach (C-37.FR-10, AC-1): the Root message of #A becomes one line, Quietly, without heading, status or buttons —
//     "Attached to #M PostgresPrimaryDown" linked to #M's page in Mattermost, in the channel post of Telegram and the
//     message of Slack — with the Quiet reply "Attached to #M by @ivan; it follows the status of #M." in its Threads;
//     the Root messages of #M show "Attached: #A", and nothing is written in its Thread (C-37.FR-11).
//   - Presses on #M (C-37.FR-11, AC-8): bob's Ack in Mattermost acknowledges #A too, answered "Acknowledged #M and 1
//     attached Alert Group"; his Unack in Telegram and his Ack in Slack answer the same way; #A's line, which shows no
//     status, is not edited and gets no reply in its Thread (C-37.FR-7).
//   - Detach (C-37.FR-10, AC-6): with #M acknowledged by bob, #A's Root message is back with Unack, Resolve and Snooze and
//     the reply "Detached from #M by @ivan"; #M loses its line.
//   - Resolve (C-37.FR-10, AC-5): attached again, Ivan resolves #M by hand: #A shows "Resolved with #M" in the Root
//     message of its resolved status, with no reply, and #M no line.
//   - A new critical Alert (C-37.FR-7, AC-7): it brings the acknowledged, attached warning #A2 to the critical
//     Destination, which receives its line Quietly, with no Thread reply and #A2 still acknowledged.
//   - More than five attached (C-37.FR-11): "Attached: #a, #b, #c, #d, #e +1 more".
//   - In Russian (C-37.FR-10, FR-11): «Присоединена к #M …» and the answer «Подтверждены: #M и 1 присоединённая группа
//     алертов».
//   - Kept back with its main Alert Group (C-37.FR-7, AC-13): with a Maintenance window on databases, #A3 attached to the
//     kept-back #M3 is edited Quietly with the mark, a rise to critical publishes nothing in the critical Destination
//     while the window lasts, and at its end the line is published there Quietly and no reply "The Maintenance window
//     ended" is sent for #A3.
func TestAttachMessages(t *testing.T) {
	checkAttachMessages(t, Start(t, DevProcess), true)
}

func TestAttachMessagesLegacy(t *testing.T) {
	h, checkPhase := legacyLayouts(t)
	defer checkPhase()
	checkAttachMessages(t, h, false)
}

func checkAttachMessages(t *testing.T, h *Harness, active bool) {
	t.Helper()
	r := h.Replicas[0]
	e := &attachMessages{timersEnv: reminderEnv(t, h, r)}
	_, e.ivan = e.responder("ivan")
	e.sl = &slk{mm: e.mm, fs: h.Fakes.Slack + "/_fake"}
	e.sl.conn = e.api.json(http.MethodPost, "/api/v1/connections", `{"type":"slack","name":"sl","event_mode":"socket",
		"bot_token":"`+fakeslack.SecondBotToken+`","app_token":"`+fakeslack.SecondAppToken+`","proxy":{"enabled":false},
		"limiter":{"limit":50,"per_seconds":1}}`, http.StatusCreated)["id"].(string)
	if c := e.api.json(http.MethodPost, "/api/v1/connections/"+e.sl.conn+"/checks", "", http.StatusOK); c["ok"] != true {
		t.Fatalf("the slack connection check %v", c)
	}
	t.Cleanup(func() { restore(t, http.MethodPut, h.Fakes.Slack+"/_fake/config", `{"request_url":{"b":null}}`) })
	e.sl.httpMode()
	e.slDest = e.api.json(http.MethodPost, "/api/v1/destinations", fmt.Sprintf(`{"type":"slack","name":"alerts-sl",
		"connection_id":%q,"channel_id":%q,"mentions":%s,"limiter":{"limit":50,"per_seconds":1}}`, e.sl.conn,
		fakeslack.ChannelAlerts, mentionSettings(nil)), http.StatusCreated)["destination"].(map[string]any)["id"].(string)
	h.exec(t, `INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id, external_id, username,
		display_name, created_at) SELECT 1, 'AK0000000000S9', u.id, 'slack', c.id, '`+fakeslack.UserBob+`', 'bob',
		u.name, now() FROM users u, connections c WHERE u.login = 'bob' AND c.public_id = '`+e.sl.conn+`'`)
	critical := e.destination("critical", e.mmConn, fakemattermost.ChannelPaymentsCritical, nil, 50)
	e.route("databases", "db", "en", "", true)
	e.route("payments", "pay", "en", "", true)
	e.route("databases-later", "db2", "en", "", false)
	e.route("payments-later", "pay2", "en", critical, false)
	e.route("databases-ru", "dbru", "ru", "", false)
	e.route("payments-ru", "payru", "ru", "", false)

	gm := e.fire("m1", "PostgresPrimaryDown", "db", true)
	ga := e.fire("a1", "CheckoutLatencyHigh", "pay", true)
	nm, na := e.number(gm), e.number(ga)
	line := fmt.Sprintf("Attached to #%d PostgresPrimaryDown", nm)
	mainRoot := e.rootIn(nm, fakemattermost.ChannelAlerts)
	attRoot := e.rootIn(na, fakemattermost.ChannelAlerts)
	tgAtt, tgMain := e.rootPost(ga), e.rootPost(gm)
	slAtt := e.sl.root(na, "CheckoutLatencyHigh")
	slMain := e.sl.root(nm, "PostgresPrimaryDown")

	t.Run("attach", func(t *testing.T) {
		e := e.on(t)
		sounding := e.sounding()
		e.attach(ga, gm)
		// One line, linked to the main Alert Group, in each messenger: no heading, status or buttons.
		a := e.mmPost(attRoot.ID, linked(line, gm))
		if a.Title != "" || len(a.Actions) != 0 || len(a.Fields) != 0 {
			t.Errorf("the mattermost line %+v", a)
		}
		reply := fmt.Sprintf("Attached to #%d by @%sivan; it follows the status of #%d.", nm, zw, nm)
		eventually(t, "the attached reply in mattermost", func() bool {
			return slices.Equal(e.mmReplies(attRoot.ID), []string{reply})
		})
		tg := e.tgPost(tgAtt, line)
		if got := buttons(t, tg.ReplyMarkup); len(got) != 0 || tg.Text != `<a href="`+devmode.PublicURL+
			"/alert-groups/"+gm+`">`+line+"</a>" {
			t.Errorf("the telegram line %q, keyboard %v", tg.Text, got)
		}
		e.tgGroupText(reply)
		var text string
		var attachments bool
		eventually(t, "the slack line", func() bool {
			text, attachments = e.slText(slAtt.TS)
			return strings.Contains(text, line)
		})
		if want := "<" + devmode.PublicURL + "/alert-groups/" + gm + "|" + line + ">"; text != want || attachments ||
			len(e.sl.actionIDs(slAtt.TS)) != 0 {
			t.Errorf("the slack line %q (attachments %v), want %q", text, attachments, want)
		}
		mp := e.mmRoot(nm, fmt.Sprintf("Attached: #%d", na))
		if len(mp.attachment(t).Actions) == 0 || len(e.mmReplies(mainRoot.ID)) != 0 {
			t.Errorf("the main root message %+v, thread %q", mp.attachment(t), e.mmReplies(mainRoot.ID))
		}
		e.tgPost(tgMain, fmt.Sprintf("Attached: #%d", na))
		e.slRoot(nm, "PostgresPrimaryDown", fmt.Sprintf("Attached: #%d", na))
		if got := e.sounding(); got != sounding {
			t.Errorf("%d telegram notifications with sound for the attachment", got-sounding)
		}
		if e.mmLoud(fakemattermost.ChannelAlerts, "Attached") {
			t.Error("a mattermost notification of the attachment")
		}
		t.Logf("mattermost line: %q / %q", a.Title, a.Text)
	})

	t.Run("a test run from the attached alert group", func(t *testing.T) {
		e := e.on(t)
		a := e.api.do(http.MethodPost, "/api/v1/destinations/"+e.mmDest+"/test-runs",
			fmt.Sprintf(`{"source":{"kind":"alert_group","alert_group_id":%q}}`, ga))
		if a.status != http.StatusCreated {
			t.Fatalf("start a test run: HTTP %d", a.status)
		}
		var run testRun
		decode(t, a, &run)
		if len(run.Steps) != 1 || len(run.Steps[0].Buttons) == 0 {
			t.Fatal("the simulated firing message has no buttons")
		}
		if !slices.ContainsFunc(e.posts(), func(p mmPost) bool {
			return p.RootID == "" && p.ChannelID == fakemattermost.ChannelAlerts && len(p.Attachments) == 1 &&
				strings.HasPrefix(p.Attachments[0].Title, "🧪 Test message · ") && len(p.Attachments[0].Actions) != 0
		}) {
			t.Error("no Mattermost Test message with buttons")
		}
		if a := e.mmPost(attRoot.ID, linked(line, gm)); len(a.Actions) != 0 {
			t.Error("a test run added buttons to the attached line")
		}
	})

	t.Run("a single test from the attached alert group", func(t *testing.T) {
		e := e.on(t)
		result := e.destTest(e.mmDest, fmt.Sprintf(`{"kind":"alert_group","alert_group_id":%q}`, ga))
		if got := classes(result); got != "message:none,press:none" {
			t.Fatalf("test steps %s", got)
		}
		posts := e.posts()
		a := posts[len(posts)-1].attachment(t)
		if !strings.HasPrefix(a.Title, "🧪 Test message · ") || len(a.Actions) == 0 {
			t.Error("the single test lost the test mark or its buttons")
		}
		e.mmPost(attRoot.ID, linked(line, gm))
	})

	t.Run("presses on the main alert group", func(t *testing.T) {
		e := e.on(t)
		edits := len(e.calls(http.MethodPut, "/api/v4/posts/"+attRoot.ID+"/patch"))
		want := fmt.Sprintf("Acknowledged #%d and 1 attached Alert Group", nm)
		res := e.mm.press(mainRoot.ID, "ack", fakemattermost.BobUserID)
		if got := e.mmAnswer(res); got != want {
			t.Errorf("the mattermost answer %q (%s)", got, res.Answer)
		}
		eventually(t, "#A acknowledged by bob", func() bool { return e.state(ga) == "acknowledged bob" })
		e.settle()
		// The line shows no status: following the acknowledgement edits nothing of it (C-37.FR-7).
		if got := e.calls(http.MethodPut, "/api/v4/posts/"+attRoot.ID+"/patch"); edits == 0 || len(got) != edits {
			t.Errorf("%d edits of the line of #A after following", len(got)-edits)
		}
		if a := e.press(tgMain, 5001, "Unack", ""); a.Text != fmt.Sprintf(
			"Unacknowledged #%d and 1 attached Alert Group", nm) {
			t.Errorf("the telegram answer %+v", a)
		}
		eventually(t, "#A firing", func() bool { return e.state(ga) == "firing -" })
		e.settle()
		before := len(e.sl.ephemerals())
		e.sl.pressed(slMain.TS, "ack", fakeslack.UserBob, nil)
		eventually(t, "the slack answer", func() bool { return len(e.sl.ephemerals()) > before })
		if got := e.sl.ephemerals()[before]; got.Text != want || got.User != fakeslack.UserBob {
			t.Errorf("the slack answer %+v", got)
		}
		eventually(t, "#A acknowledged again", func() bool { return e.state(ga) == "acknowledged bob" })
		e.settle()
		if got := e.mmReplies(attRoot.ID); len(got) != 1 {
			t.Errorf("replies in the thread of #A after following %q", got)
		}
		if got := e.calls(http.MethodPut, "/api/v4/posts/"+attRoot.ID+"/patch"); len(got) != edits {
			t.Errorf("%d edits of the line of #A after three statuses followed", len(got)-edits)
		}
	})

	t.Run("detach", func(t *testing.T) {
		e := e.on(t)
		e.detach(ga)
		title := fmt.Sprintf("#%d CheckoutLatencyHigh — Acknowledged", na)
		if active {
			title = fmt.Sprintf("🟠 #%d CheckoutLatencyHigh", na)
		}
		p := e.mmRoot(na, title)
		if names := actionNames(p.attachment(t)); p.ID != attRoot.ID || p.title() != title || !slices.Contains(names, "Unack") ||
			!slices.Contains(names, "Resolve") || !slices.ContainsFunc(names, func(n string) bool {
			return strings.HasPrefix(n, "Snooze")
		}) || strings.Contains(p.attachment(t).Text, line) {
			t.Errorf("the root message after the detach %v %q", names, p.attachment(t).Text)
		}
		eventually(t, "the detached reply", func() bool {
			r := e.mmReplies(attRoot.ID)
			return len(r) == 2 && r[1] == fmt.Sprintf("Detached from #%d by @%sivan", nm, zw)
		})
		eventually(t, "the main root message without its line", func() bool {
			return !strings.Contains(e.rootIn(nm, fakemattermost.ChannelAlerts).attachment(t).Text, "Attached:")
		})
		if len(e.mmReplies(mainRoot.ID)) != 0 {
			t.Errorf("the thread of the main alert group %q", e.mmReplies(mainRoot.ID))
		}
	})

	t.Run("resolved with the main alert group", func(t *testing.T) {
		e := e.on(t)
		e.attach(ga, gm)
		e.ivan.json(http.MethodPost, "/api/v1/alert-groups/"+gm+"/resolve", `{}`, http.StatusOK)
		e.settle()
		p := e.mmRoot(na, fmt.Sprintf("Resolved with #%d", nm))
		title := fmt.Sprintf("#%d CheckoutLatencyHigh — Resolved", na)
		if active {
			title = fmt.Sprintf("🟢 #%d CheckoutLatencyHigh", na)
		}
		if a := p.attachment(t); p.ID != attRoot.ID || a.Title != title ||
			strings.Contains(a.Text, line) {
			t.Errorf("resolved with the main alert group %+v", a)
		}
		if r := e.mmReplies(attRoot.ID); len(r) != 3 {
			t.Errorf("the thread of #A after the resolve %q", r)
		}
		if strings.Contains(e.rootIn(nm, fakemattermost.ChannelAlerts).attachment(t).Text, "Attached:") {
			t.Error("the resolved main alert group still names its attached ones")
		}
	})

	t.Run("a destination reached while attached", func(t *testing.T) {
		e := e.on(t)
		m2 := e.fire("m2", "PostgresReplicaLag", "db2", true)
		a2 := e.fire("a2", "CartErrors", "pay2", true)
		n2, na2 := e.number(m2), e.number(a2)
		root := e.rootIn(na2, fakemattermost.ChannelAlerts)
		e.ack(e.bob, m2)
		e.attach(a2, m2)
		line2 := fmt.Sprintf("Attached to #%d PostgresReplicaLag", n2)
		e.mmPost(root.ID, linked(line2, m2))
		before := len(e.mmReplies(root.ID))
		e.alert("a2", "b", e.labels("pay2", "a2", "critical"), "")
		e.notify("a2", "critical alert")
		e.settle()
		p := e.mmLine(fakemattermost.ChannelPaymentsCritical, linked(line2, m2))
		if a := p.attachment(t); len(a.Actions) != 0 || a.Title != "" {
			t.Errorf("the line in the critical destination %+v", a)
		}
		if e.mmLoud(fakemattermost.ChannelPaymentsCritical, "Attached to") {
			t.Error("a loud post in the critical destination")
		}
		if got := e.mmReplies(root.ID); len(got) != before {
			t.Errorf("a reply to the critical alert of an attached alert group %q", got[before:])
		}
		if e.state(a2) != "acknowledged bob" {
			t.Errorf("the attached alert group %s", e.state(a2))
		}
		var tl struct {
			Items []followEntry `json:"items"`
		}
		decode(t, e.api.do(http.MethodGet, "/api/v1/alert-groups/"+a2+"/timeline?kind=system&limit=200", ""), &tl)
		if !slices.ContainsFunc(tl.Items, func(x followEntry) bool {
			return x.Event == "destination_joined" && x.Loudness == "quiet" && len(x.Mentions) == 0
		}) {
			t.Errorf("no quiet destination_joined %+v", tl.Items)
		}
	})

	t.Run("more than five attached", func(t *testing.T) {
		e := e.on(t)
		m := e.fire("m5", "ClusterDown", "db2", true)
		var numbers []string
		for i := range 6 {
			g := e.fire(fmt.Sprintf("f%d", i), fmt.Sprintf("Follower%d", i), "pay2", true)
			e.attach(g, m)
			numbers = append(numbers, fmt.Sprintf("#%d", e.number(g)))
		}
		want := "Attached: " + strings.Join(numbers[:5], ", ") + " +1 more"
		e.mmRoot(e.number(m), want)
	})

	t.Run("in russian", func(t *testing.T) {
		e := e.on(t)
		m := e.fire("r1", "PostgresPrimaryDown", "dbru", true)
		g := e.fire("r2", "CheckoutLatencyHigh", "payru", true)
		n, ng := e.number(m), e.number(g)
		root := e.rootIn(ng, fakemattermost.ChannelAlerts)
		e.attach(g, m)
		e.mmPost(root.ID, linked(fmt.Sprintf("Присоединена к #%d PostgresPrimaryDown", n), m))
		e.mmRoot(n, fmt.Sprintf("Присоединённые: #%d", ng))
		res := e.mm.press(e.rootIn(n, fakemattermost.ChannelAlerts).ID, "ack", fakemattermost.BobUserID)
		if got := e.mmAnswer(res); got != fmt.Sprintf("Подтверждены: #%d и 1 присоединённая группа алертов", n) {
			t.Errorf("the russian answer %q", got)
		}
		e.settle()
	})

	t.Run("kept back with the main alert group", func(t *testing.T) {
		e := e.on(t)
		m := e.fire("k1", "PrimaryDown", "db2", true)
		g := e.fire("k2", "CartLatency", "pay2", true)
		n, ng := e.number(m), e.number(g)
		root := e.rootIn(ng, fakemattermost.ChannelAlerts)
		routeOf := func(id string) string { return e.alertGroup(id)["route"].(map[string]any)["id"].(string) }
		now := readClock(t, r).Now.UTC().Truncate(time.Second)
		end := now.Add(30 * time.Minute)
		e.api.json(http.MethodPost, "/api/v1/maintenance-windows", fmt.Sprintf(`{"object":{"type":"route","id":%q},`+
			`"start":%q,"end":%q}`, routeOf(m), now.Format(time.RFC3339), end.Format(time.RFC3339)), http.StatusCreated)
		eventually(t, "the main alert group kept back", func() bool { return e.alertGroup(m)["kept_back"] == true })
		e.attach(g, m)
		if e.alertGroup(g)["kept_back"] != true {
			t.Fatal("the attached alert group is not kept back with its main one")
		}
		line3 := linked(fmt.Sprintf("Attached to #%d PrimaryDown", n), m)
		// The line with the mark of the window, which delivery adds to every Root message kept back (C-34.FR-11).
		var kept string
		eventually(t, "the line with the mark", func() bool {
			if p := e.post(root.ID); len(p.Attachments) == 1 {
				kept = p.Attachments[0].Text
			}
			return strings.HasPrefix(kept, "In a Maintenance window until") || strings.Contains(kept,
				"\nIn a Maintenance window until")
		})
		if !strings.Contains(kept, line3) {
			t.Errorf("the line while kept back %q", kept)
		}
		replies := len(e.mmReplies(root.ID))
		e.alert("k2", "b", e.labels("pay2", "k2", "critical"), "")
		e.notify("k2", "critical alert")
		e.settle()
		if slices.ContainsFunc(e.posts(), func(p mmPost) bool {
			return p.ChannelID == fakemattermost.ChannelPaymentsCritical && len(p.Attachments) == 1 &&
				strings.Contains(p.Attachments[0].Text, line3)
		}) {
			t.Fatalf("published in the critical destination while kept back")
		}
		advance(t, r, int(end.Sub(readClock(t, r).Now).Seconds())+90)
		e.settle()
		eventually(t, "the release", func() bool { return e.alertGroup(g)["kept_back"] == false })
		e.settle()
		var published string
		eventually(t, "the line published at the release", func() bool {
			for _, p := range e.posts() {
				if p.RootID == "" && p.ChannelID == fakemattermost.ChannelPaymentsCritical && len(p.Attachments) == 1 &&
					strings.Contains(p.Attachments[0].Text, line3) {
					published = p.Attachments[0].Text
					if len(p.Attachments[0].Actions) != 0 {
						t.Errorf("the line published at the release has buttons %+v", p.Attachments[0])
					}
				}
			}
			return published != ""
		})
		if e.mmLoud(fakemattermost.ChannelPaymentsCritical, "Attached to") {
			t.Error("a loud publication at the release")
		}
		if got := e.mmReplies(root.ID); len(got) != replies || slices.ContainsFunc(got, func(s string) bool {
			return strings.Contains(s, "Maintenance window")
		}) {
			t.Errorf("replies of the attached alert group at the release %q", got)
		}
		e.mmPost(root.ID, line3)
		t.Logf("published at the release: %q", published)
	})
}
