// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/internal/messages"
)

// fakeCopies find the copy of a post among the messages of the fake's discussion group, as the update path would learn
// it, unless hide says it never comes; err fails every look.
type fakeCopies struct {
	fake  *faketelegram.Fake
	hide  bool
	err   error
	looks int
}

func (f *fakeCopies) PostCopy(_ context.Context, connection, channel, post int64) (int64, bool, error) {
	f.looks++
	if f.err != nil {
		return 0, false, f.err
	}
	if f.hide || connection != 5 || channel != faketelegram.ChannelID {
		return 0, false, nil
	}
	for _, m := range f.fake.Messages(faketelegram.GroupID) {
		if m.IsAutomaticForward && m.ForwardOrigin != nil && m.ForwardOrigin.MessageID == post {
			return m.ID, true, nil
		}
	}
	return 0, false, nil
}

// stepEnv is a run of a test against the fake Bot API: the Tester with the renderer of steps and the copies.
type stepEnv struct {
	*testerEnv
	copies *fakeCopies
	ref    string
	dest   delivery.Destination
}

func newStepEnv(t *testing.T) *stepEnv {
	t.Helper()
	e := newTesterEnv(t)
	c := &fakeCopies{fake: e.fake}
	e.tester.Steps, e.tester.Copies = e.tester.Renderer.(StepRenderer), c
	return &stepEnv{testerEnv: e, copies: c, dest: testDest}
}

func (e *stepEnv) step(t *testing.T, step, would string, loud bool) delivery.StepOutcome {
	t.Helper()
	p := messages.TestPeople{Runner: "Anna @ops"}
	src, err := messages.TestStepSource(e.src, step, p, "warning", e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: step, Source: src,
		People: p, MessageRef: e.ref, WouldMention: would, Loud: loud})
	if err != nil {
		t.Fatal(err)
	}
	e.ref = out.MessageRef
	return out
}

func classesOf(out delivery.StepOutcome) string {
	var s []string
	for _, r := range out.Requests {
		s = append(s, r.Name+":"+r.ErrorClass)
	}
	return strings.Join(s, ",")
}

// TestTelegramSteps is C-42.FR-2, FR-3, FR-4, AC-1 and AC-10 against the fake Bot API: the eight steps make one
// channel post marked as a test and then, in order, its six edits and the three Thread replies as comments under its
// automatic copy in the discussion group; a Loud step notifies and a Quiet one is sent with disable_notification; each
// request shows the token masked and its answer; the Loud steps write whom they would mention after "Would mention:"
// as plain text, and no message or edit carries a `tg://user` link or an @ that a messenger would read.
func TestTelegramSteps(t *testing.T) {
	e := newStepEnv(t)
	want := map[string]string{
		messages.StepCreated: "message:none", messages.StepNewAlert: "update:none,reply_in_thread:none",
		messages.StepAcknowledge: "update:none", messages.StepReminder: "reply_in_thread:none",
		messages.StepTakeover: "update:none,reply_in_thread:none", messages.StepSnooze: "update:none",
		messages.StepResolve: "update:none", messages.StepUnresolve: "update:none",
	}
	line := func(names ...string) string { return messages.WouldMentionLine(messages.LanguageEnglish, names) }
	would := map[string]string{messages.StepCreated: line("@devops", "ivan"), messages.StepNewAlert: line("devops"),
		messages.StepReminder: line("anna"), messages.StepTakeover: line("anna")}
	for _, step := range messages.TestRunSteps {
		out := e.step(t, step, would[step], would[step] != "")
		if got := classesOf(out); got != want[step] || !out.OK() || !out.Sent || e.ref == "" {
			t.Fatalf("%s: %s, ref %q", step, got, e.ref)
		}
		for _, r := range out.Requests {
			method := map[string]string{delivery.RequestUpdate: "/editMessageText"}[r.Name]
			if method == "" {
				method = "/sendMessage"
			}
			if r.Request == nil || r.Request.URL != e.fake.URL()+"/bot[redacted]"+method || r.ResponseStatus != 200 ||
				r.ResponseBody == nil || strings.Contains(*r.Request.Body+*r.ResponseBody, testToken) {
				t.Errorf("%s: request %+v", step, r)
			}
		}
	}
	posts := e.fake.Messages(faketelegram.ChannelID)
	if len(posts) != 1 || strconv.FormatInt(posts[0].ID, 10) != e.ref || len(posts[0].Edits) != 6 ||
		posts[0].DisableNotification {
		t.Fatalf("posts %+v", posts)
	}
	post := posts[0]
	if !strings.HasPrefix(post.Text, "🧪 Test message\n") || !strings.Contains(post.Text, "— 🔴 Firing") ||
		!strings.Contains(post.Edits[1].Text, "Acknowledged by Anna @​ops") {
		t.Errorf("post %q, edits %+v", post.Text, post.Edits)
	}
	var cp faketelegram.Message
	var replies []faketelegram.Message
	for _, m := range e.fake.Messages(faketelegram.GroupID) {
		switch {
		case m.IsAutomaticForward:
			cp = m
		default:
			replies = append(replies, m)
		}
	}
	if len(replies) != 3 || cp.ID == 0 {
		t.Fatalf("copy %+v, replies %+v", cp, replies)
	}
	for i, r := range replies {
		var rp replyParameters
		if err := json.Unmarshal(r.ReplyParameters, &rp); err != nil || rp.MessageID != cp.ID || r.DisableNotification {
			t.Errorf("reply %d %s under %d, quiet %v", i, r.ReplyParameters, cp.ID, r.DisableNotification)
		}
	}
	if !strings.HasPrefix(replies[0].Text, "Would mention: devops\n🧪 Test message\nNew alerts (1):") ||
		!strings.Contains(replies[1].Text, "Reminder: Anna @​ops, are you still on it?") ||
		len(keyboardOf(t, replies[1].ReplyMarkup)) == 0 ||
		!strings.Contains(replies[2].Text, "Example person took over") {
		t.Errorf("replies %q / %q / %q", replies[0].Text, replies[1].Text, replies[2].Text)
	}
	texts := []string{post.Text}
	for _, ed := range post.Edits {
		texts = append(texts, ed.Text)
	}
	for _, r := range replies {
		texts = append(texts, r.Text)
	}
	if !strings.Contains(post.Edits[0].Text, "🧪 Test message") || strings.Contains(post.Edits[0].Text, "Would") {
		t.Errorf("an edit %q", post.Edits[0].Text)
	}
	for _, s := range texts {
		if strings.Contains(s, "tg://") || strings.Count(s, "@") != strings.Count(s, "@​") {
			t.Errorf("Mention markup in %q", s)
		}
	}
	if !strings.Contains(texts[0], "Would mention: @​devops, ivan") {
		t.Errorf("the post %q", texts[0])
	}
}

// TestTelegramQuietSteps: a Quiet step — created on a Route without new_alert_group — is sent with
// disable_notification, as delivery sends a Quiet message.
func TestTelegramQuietSteps(t *testing.T) {
	e := newStepEnv(t)
	e.step(t, messages.StepCreated, "", false)
	e.step(t, messages.StepNewAlert, "", false)
	if post := only(t, e.fake); !post.DisableNotification {
		t.Errorf("a quiet post %+v", post)
	}
	for _, m := range e.fake.Messages(faketelegram.GroupID) {
		if !m.IsAutomaticForward && !m.DisableNotification {
			t.Errorf("a quiet reply %+v", m)
		}
	}
}

// TestTelegramStepReplies is C-42.FR-2 and FR-3 for the Thread replies: a Destination without a discussion group shows
// them as not sent, which is no failure; a copy that does not appear within the budget makes the reply transient, not
// sent, and the step made again sends it once the copy is there; a failing look for the copy is an error.
func TestTelegramStepReplies(t *testing.T) {
	e := newStepEnv(t)
	tg := e.targets.byID[1]
	tg.GroupID = 0
	e.targets.byID[1] = tg
	e.step(t, messages.StepCreated, "", true)
	out := e.step(t, messages.StepNewAlert, "", true)
	if got := classesOf(out); got != "update:none,reply_in_thread:none" || !out.OK() || out.Requests[1].Error !=
		notSentNoGroup || out.Requests[1].Request != nil {
		t.Errorf("no group %s %+v", got, out.Requests)
	}
	if out := e.step(t, messages.StepReminder, "", true); !out.OK() || out.Sent {
		t.Errorf("a reminder without a group %+v", out)
	}
	tg.GroupID = faketelegram.GroupID
	e.targets.byID[1] = tg
	e.tester.Budget = 300 * time.Millisecond
	e.copies.hide = true
	out = e.step(t, messages.StepNewAlert, "", true)
	if got := classesOf(out); got != "update:none,reply_in_thread:transient" || out.Requests[1].Error != errorNoCopy ||
		out.OK() || e.copies.looks < 2 {
		t.Errorf("no copy %s %+v, %d looks", got, out.Requests, e.copies.looks)
	}
	e.copies.hide = false
	if out = e.step(t, messages.StepNewAlert, "", true); classesOf(out) != "update:none,reply_in_thread:none" {
		t.Errorf("tried again %s", classesOf(out))
	}
	e.copies.err = errors.New("db down")
	src, _ := messages.TestStepSource(e.src, messages.StepReminder, messages.TestPeople{}, "warning", e.clock.Now())
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepReminder,
		Source: src, MessageRef: e.ref}); err == nil {
		t.Error("a failed look for the copy is no error")
	}
}

// TestTelegramStepFailures is C-42.FR-3: rejected markup is sent again as plain text within the budget; a limited step
// sends nothing; a refusal is the step's class and stops the step before its reply; a Destination whose Connection
// cannot be read fails the first request and sends nothing; a failed path, an unknown step and a Root message that is
// no Telegram message are errors.
func TestTelegramStepFailures(t *testing.T) {
	e := newStepEnv(t)
	e.tester.Path = limitedPath{}
	if out := e.step(t, messages.StepCreated, "", true); classesOf(out) != "message:limited" || out.Sent ||
		len(e.fake.Messages(faketelegram.ChannelID)) != 0 {
		t.Errorf("limited %+v", out)
	}
	e.tester.Path = newTesterEnv(t).tester.Path
	e.step(t, messages.StepCreated, "", true)
	fault(t, e.fake, "editMessageText", 400,
		`{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities: unsupported start tag"}`, 1)
	if out := e.step(t, messages.StepAcknowledge, "", false); classesOf(out) != "update:none" ||
		strings.Contains(*out.Requests[0].Request.Body, `"parse_mode"`) {
		t.Errorf("plain %+v", out)
	}
	fault(t, e.fake, "editMessageText", 403,
		`{"ok":false,"error_code":403,"description":"Forbidden: bot was kicked from the channel chat"}`, 1)
	replies := len(e.fake.Messages(faketelegram.GroupID))
	if out := e.step(t, messages.StepTakeover, "", true); classesOf(out) != "update:fatal" || !out.Sent ||
		len(e.fake.Messages(faketelegram.GroupID)) != replies {
		t.Errorf("kicked %+v", out)
	}
	e.targets.err = errors.New("db down")
	if out := e.step(t, messages.StepTakeover, "", true); classesOf(out) != "update:transient" || out.Sent {
		t.Errorf("no target %+v", out)
	}
	e.targets.err = nil
	e.tester.Path = failedPath{}
	src, _ := messages.TestStepSource(e.src, messages.StepSnooze, messages.TestPeople{}, "warning", e.clock.Now())
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepSnooze,
		Source: src, MessageRef: e.ref}); err == nil {
		t.Error("a failed path is no error")
	}
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: "press", Source: src});
		err == nil {
		t.Error("an unknown step was made")
	}
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepSnooze,
		Source: src, MessageRef: "x"}); err == nil {
		t.Error("a root message that is no telegram message")
	}
}
