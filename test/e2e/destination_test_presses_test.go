// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

// textTestMessage is the answer to a press on a Test message, whichever test it belongs to (C-16.FR-3, C-42.FR-5).
const textTestMessage = "This is a test message; nothing was changed"

// runPress is a press on a Test message of a run as getDestinationTestRun lists it.
type runPress struct {
	Person string `json:"person"`
	User   *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"user"`
	Action    string `json:"action"`
	Step      string `json:"step"`
	PressedAt string `json:"pressed_at"`
}

// pressRun is a run as the API answers it, with its presses.
type pressRun struct {
	ID       string        `json:"id"`
	Steps    []testRunStep `json:"steps"`
	NextStep string        `json:"next_step"`
	Presses  []runPress    `json:"presses"`
}

// presses are the presses of the run, as person:action:step, a linked one's person with its User's name.
func (p pressRun) presses() []string {
	out := []string{}
	for _, x := range p.Presses {
		s := x.Person + ":" + x.Action + ":" + x.Step
		if x.User != nil {
			s += ":" + x.User.Name
		}
		out = append(out, s)
	}
	return out
}

// commandsTotal are the series of muster_commands_total on the replica's /metrics: the delivery attempts of counters
// gain a series of zeros for every Destination created, which a press does not touch.
func commandsTotal(t *testing.T, r *Replica) string {
	t.Helper()
	all, _ := counters(t, r)
	var out []string
	for line := range strings.Lines(all) {
		if strings.HasPrefix(line, "muster_commands_total") {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return strings.Join(out, "\n")
}

// pressEnv starts and reads the runs of Destinations through the Admin's token of e.
type pressEnv struct {
	*mm
}

// start starts a run of the Destination from the example and returns it.
func (e pressEnv) start(dest string) pressRun {
	e.t.Helper()
	var run pressRun
	a := e.api.do(http.MethodPost, "/api/v1/destinations/"+dest+"/test-runs",
		`{"source":{"kind":"example"},"severity_level":"critical"}`)
	decode(e.t, a, &run)
	if a.status != http.StatusCreated || len(run.Steps) != 1 {
		e.t.Fatalf("start a run of %s = %d %s", dest, a.status, a.body)
	}
	return run
}

// steps makes the next n steps of the run, each of which must succeed.
func (e pressEnv) steps(dest, run string, n int) {
	e.t.Helper()
	for range n {
		a := e.api.do(http.MethodPost, "/api/v1/destinations/"+dest+"/test-runs/"+run+"/steps", "")
		if st := stepOf(e.t, a); a.status != http.StatusCreated || strings.Contains(runRequests(st), ":transient") {
			e.t.Fatalf("a step of %s = %d %s", run, a.status, a.body)
		}
	}
}

// read reads the run.
func (e pressEnv) read(dest, run string) pressRun {
	e.t.Helper()
	var got pressRun
	a := e.api.do(http.MethodGet, "/api/v1/destinations/"+dest+"/test-runs/"+run, "")
	decode(e.t, a, &got)
	if a.status != http.StatusOK {
		e.t.Fatalf("read %s = %d %s", run, a.status, a.body)
	}
	return got
}

// TestDestinationTestPresses is the Verification of S-234 against `muster dev` and the fake Mattermost, Telegram, Slack
// and bridge servers: a press on any button of the Test message of a run, by anyone, runs no Command, writes no Alert
// Group, Timeline entry or Audit log entry and counts in no muster_commands_total, and is answered privately "This is
// a test message; nothing was changed" — an ephemeral post in Mattermost and Slack, a callback answer in Telegram, the
// answer of the press event through a Bridge — and getDestinationTestRun lists it with the person, the button and the
// step, a linked one with the User, a press on the Reminder's Thread reply with the step reminder (C-42.FR-5, FR-6,
// AC-3); a Mattermost run presses the first button of its first step through the bot and lists that press, and when
// the server answers "Action integration error" its first step says what to do about
// AllowedUntrustedInternalConnections and the run goes on; Text commands in the Thread of a Bridge run's Test message
// are answered and listed the same way; a press after the run ended or expired is answered the same and recorded
// nowhere.
func TestDestinationTestPresses(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := pressEnv{mm: newMM(t, h, r)}
	conns := map[string]string{}
	for _, item := range e.api.json(http.MethodGet, "/api/v1/connections", "", http.StatusOK)["items"].([]any) {
		c := item.(map[string]any)
		conns[c["name"].(string)] = c["id"].(string)
	}
	// What a Command run by a press would write: an Alert Group, a Timeline entry, a Note, an Assignee, and an Audit
	// log entry with the Transport of a messenger.
	untouched := func() int64 {
		return h.count(t, `SELECT (SELECT count(*) FROM alert_groups) + (SELECT count(*) FROM timeline_entries)
			+ (SELECT count(*) FROM notes) + (SELECT count(*) FROM alert_group_assignees)
			+ (SELECT count(*) FROM audit_log WHERE transport IN ('mattermost', 'telegram', 'slack', 'bridge'))`)
	}

	// Mattermost: the bot's press of the first button of the first step, then people's presses.
	mmConn := e.connection(200)
	if c := e.api.json(http.MethodPost, "/api/v1/connections/"+mmConn+"/checks", "", http.StatusOK); c["ok"] != true {
		t.Fatalf("the check of the connection: %v", c)
	}
	mmDest := e.destination("infra-critical", mmConn, fakemattermost.ChannelAlerts, nil, 200)
	ivan := e.api.json(http.MethodPost, "/api/v1/users", `{"name":"Ivan","login":"ivan","role":"responder"}`,
		http.StatusCreated)["user"].(map[string]any)["id"].(string)
	h.exec(t, `INSERT INTO account_links (org_id, public_id, user_id, messenger, connection_id, external_id, username,
		created_at) SELECT 1, 'AK0000000000N7', u.id, 'mattermost', c.id, '`+fakemattermost.IvanUserID+`', 'ivan',
		now() FROM users u, connections c WHERE u.public_id = '`+ivan+`' AND c.public_id = '`+mmConn+`'`)
	beforeCommands := commandsTotal(t, r)
	rows := untouched()
	run := e.start(mmDest)
	if got := run.presses(); len(got) != 1 || got[0] != fakemattermost.BotUsername+":acknowledge:created" ||
		runRequests(run.Steps[0]) != "message:none,press:none" {
		t.Fatalf("the bot's press %v, requests %s", got, runRequests(run.Steps[0]))
	}
	root := e.posts()[len(e.posts())-1]
	if root.RootID != "" || !strings.HasPrefix(root.attachment(t).Title, "🧪 Test message") {
		t.Fatalf("the test message %+v", root)
	}
	if eph := e.ephemeral(); len(eph) != 0 {
		t.Errorf("the bot's press was answered %+v", eph)
	}
	ack := root.attachment(t).Actions[0].ID
	for _, user := range []string{fakemattermost.IvanUserID, fakemattermost.AliceUserID} {
		res := e.press(root.ID, ack, user)
		if eph := e.ephemeral(); res.PersonStatus != http.StatusOK || len(eph) == 0 ||
			eph[len(eph)-1].Message != textTestMessage || eph[len(eph)-1].UserID != user {
			t.Errorf("%s's press %+v, ephemeral %+v", user, res, eph)
		}
	}
	e.steps(mmDest, run.ID, 3)
	replies := e.replies(root.ID)
	reminder := replies[len(replies)-1]
	if res := e.press(reminder.ID, reminder.attachment(t).Actions[0].ID, fakemattermost.AliceUserID); res.PersonStatus !=
		http.StatusOK || e.ephemeral()[len(e.ephemeral())-1].Message != textTestMessage {
		t.Errorf("a press on the reminder %+v", res)
	}
	got := e.read(mmDest, run.ID).presses()
	want := []string{fakemattermost.BotUsername + ":acknowledge:created", "ivan:acknowledge:created:Ivan",
		"alice:acknowledge:created", "alice:still_on_it:reminder"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("mattermost presses %v, want %v", got, want)
	}
	t.Logf("mattermost presses: %v", got)
	// The server does not allow Muster's address: the bot's press does not reach Muster, and the run goes on.
	e.fake(http.MethodPut, e.fmm+"/config", `{"allowed_untrusted_internal_connections":""}`)
	blocked := e.start(mmDest)
	e.fake(http.MethodPut, e.fmm+"/config", `{"allowed_untrusted_internal_connections":"`+
		devmode.AllowedInternalConnections+`"}`)
	press := blocked.Steps[0].Requests[1]
	if runRequests(blocked.Steps[0]) != "message:none,press:unknown" || press.ErrorCode == nil ||
		*press.ErrorCode != "press_not_reached" || press.Error == nil ||
		!strings.Contains(*press.Error, "ServiceSettings.AllowedUntrustedInternalConnections") ||
		blocked.NextStep != "new_alert" || len(blocked.Presses) != 0 {
		t.Errorf("action integration error %s %+v, next %s, presses %v", runRequests(blocked.Steps[0]), press,
			blocked.NextStep, blocked.Presses)
	}
	t.Logf("action integration error: %s", *press.Error)
	// The run ends with its last step: a press on its Test message is answered the same and recorded nowhere.
	e.steps(mmDest, run.ID, 4)
	if a := e.api.do(http.MethodGet, "/api/v1/destinations/"+mmDest+"/test-runs/"+run.ID, ""); a.status !=
		http.StatusNotFound {
		t.Errorf("the ended run = %d", a.status)
	}
	e.press(root.ID, e.post(root.ID).attachment(t).Actions[0].ID, fakemattermost.AliceUserID)
	if eph := e.ephemeral(); eph[len(eph)-1].Message != textTestMessage {
		t.Errorf("a press after the run ended %+v", eph[len(eph)-1])
	}

	// Telegram: the channel post and the Reminder's comment in the discussion group.
	tg := &tgd{mm: e.mm, ftg: h.Fakes.Telegram + "/_fake", conn: conns[devmode.TelegramConnectionName]}
	a := tg.create("tg-alerts", "@"+faketelegram.ChannelUsername, 200)
	if a.status != http.StatusCreated {
		t.Fatalf("create = %d %s", a.status, a.body)
	}
	var created struct {
		Destination struct {
			ID string `json:"id"`
		} `json:"destination"`
	}
	decode(t, a, &created)
	tgDest := created.Destination.ID
	if c := e.api.json(http.MethodPost, "/api/v1/destinations/"+tgDest+"/checks", "", http.StatusOK); c["ok"] != true {
		t.Fatalf("the check of the telegram destination = %v", c)
	}
	run = e.start(tgDest)
	posts := tg.messages(faketelegram.ChannelID)
	post := posts[len(posts)-1]
	if ans := tg.press(post.ID, 5001, "Ack", ""); ans.Text != textTestMessage {
		t.Errorf("a press on the telegram post = %q", ans.Text)
	}
	e.steps(tgDest, run.ID, 3)
	comments := tg.botReplies()
	if ans := tg.pressIn(faketelegram.GroupID, comments[len(comments)-1].ID, "Still on it", ""); ans.Text !=
		textTestMessage {
		t.Errorf("a press on the telegram reminder = %q", ans.Text)
	}
	if got := e.read(tgDest, run.ID).presses(); strings.Join(got, " ") !=
		"u5001:acknowledge:created u5001:still_on_it:reminder" {
		t.Errorf("telegram presses %v", got)
	}

	// Slack: the bot cannot press its own button, so a person's press is the proof.
	sl := &slk{mm: e.mm, fs: h.Fakes.Slack + "/_fake"}
	sl.conn = e.api.json(http.MethodPost, "/api/v1/connections", `{"type":"slack","name":"sl","event_mode":"socket",
		"bot_token":"`+fakeslack.SecondBotToken+`","app_token":"`+fakeslack.SecondAppToken+`","proxy":{"enabled":false},
		"limiter":{"limit":50,"per_seconds":1}}`, http.StatusCreated)["id"].(string)
	if c := e.api.json(http.MethodPost, "/api/v1/connections/"+sl.conn+"/checks", "", http.StatusOK); c["ok"] != true {
		t.Fatalf("the check of the slack connection %v", c)
	}
	sl.httpMode()
	sl.dest = e.api.json(http.MethodPost, "/api/v1/destinations", fmt.Sprintf(`{"type":"slack","name":"slack-alerts",
		"connection_id":%q,"channel_id":%q,"mentions":%s,"limiter":{"limit":50,"per_seconds":1}}`, sl.conn,
		fakeslack.ChannelAlerts, mentionSettings(nil)), http.StatusCreated)["destination"].(map[string]any)["id"].(string)
	run = e.start(sl.dest)
	msgs := sl.messages()
	slRoot := msgs[len(msgs)-1]
	before := len(sl.ephemerals())
	sl.pressed(slRoot.TS, "ack", fakeslack.UserAlice, nil)
	if got := sl.answered(before, 1); got[0].Text != textTestMessage || got[0].User != fakeslack.UserAlice {
		t.Errorf("a press on the slack message %+v", got)
	}
	e.steps(sl.dest, run.ID, 3)
	msgs = sl.messages()
	reply := msgs[len(msgs)-1].Replies[len(msgs[len(msgs)-1].Replies)-1]
	before = len(sl.ephemerals())
	sl.pressed(reply.TS, "still_on_it", fakeslack.UserBob, nil)
	if got := sl.answered(before, 1); got[0].Text != textTestMessage {
		t.Errorf("a press on the slack reminder %+v", got)
	}
	if got := e.read(sl.dest, run.ID).presses(); strings.Join(got, " ") !=
		"alice:acknowledge:created bob:still_on_it:reminder" {
		t.Errorf("slack presses %v", got)
	}

	// A Bridge: a press, its reply's press, and Text commands in the Thread of the Test message.
	br := &brd{mm: e.mm, fb: h.Fakes.Bridge + "/_fake", conn: conns[devmode.BridgeConnectionName]}
	brDest := br.destination("bridge-alerts", fakebridge.ChannelAlerts)
	run = e.start(brDest)
	tests := br.testMessages()
	msg := tests[len(tests)-1]
	if ans := br.answer(br.press(msg.ID, fakebridge.AliceID, msg.Envelope.Buttons[0].Label)); ans.Text !=
		textTestMessage {
		t.Errorf("a press on the bridge message %+v", ans)
	}
	for _, text := range []string{"ack", "resolve", "snooze tomorrow"} {
		if ans := br.answer(br.say(msg.ID, fakebridge.BobID, text)); ans.Text != textTestMessage {
			t.Errorf("the text command %q %+v", text, ans)
		}
	}
	e.steps(brDest, run.ID, 3)
	tests = br.testMessages()
	brReply := tests[len(tests)-1].Replies[len(tests[len(tests)-1].Replies)-1]
	if ans := br.answer(br.press(brReply.ID, fakebridge.VeraID, brReply.Input.Buttons[0].Label)); ans.Text !=
		textTestMessage {
		t.Errorf("a press on the bridge reminder %+v", ans)
	}
	if got := e.read(brDest, run.ID).presses(); strings.Join(got, " ") != "alice:acknowledge:created "+
		"bob:acknowledge:created bob:resolve:created bob:snooze:created vera:still_on_it:reminder" {
		t.Errorf("bridge presses %v", got)
	}

	if after := commandsTotal(t, r); after != beforeCommands || untouched() != rows {
		t.Errorf("the presses changed muster_commands_total %q → %q, rows %d → %d", beforeCommands, after, rows,
			untouched())
	}
	t.Logf("muster_commands_total %q, rows a Command would write %d", beforeCommands, rows)

	// A press after the run expired is answered the same and recorded nowhere.
	expiring := e.start(mmDest)
	expRoot := e.posts()[len(e.posts())-1]
	advance(t, r, 3660)
	e.press(expRoot.ID, expRoot.attachment(t).Actions[0].ID, fakemattermost.AliceUserID)
	if eph := e.ephemeral(); eph[len(eph)-1].Message != textTestMessage {
		t.Errorf("a press after the run expired %+v", eph[len(eph)-1])
	}
	if a := e.api.do(http.MethodGet, "/api/v1/destinations/"+mmDest+"/test-runs/"+expiring.ID, ""); a.status !=
		http.StatusNotFound {
		t.Errorf("the expired run = %d", a.status)
	}
	if n := h.count(t, `SELECT count(*) FROM destination_test_presses p JOIN destination_test_runs r ON r.id = p.run_id
		WHERE r.public_id = '`+expiring.ID+`'`); n != 0 {
		t.Errorf("%d presses of the expired run", n)
	}
	// Four presses in Mattermost, the bot's included, two in Telegram, two in Slack, five through the bridge, and the
	// bot's press of the run that expired.
	if n := len(logLines(r, "destination_test_press")); n != 14 {
		t.Errorf("%d destination_test_press lines", n)
	}
}
