// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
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

func (f *fakeCopies) PostCopy(_ context.Context, p delivery.Copy) (int64, bool, error) {
	f.looks++
	if f.err != nil {
		return 0, false, f.err
	}
	if f.hide || p.ConnectionID != 5 || p.ChannelChatID != faketelegram.ChannelID ||
		p.DiscussionChatID != faketelegram.GroupID {
		return 0, false, nil
	}
	for _, m := range f.fake.Messages(faketelegram.GroupID) {
		if m.IsAutomaticForward && m.ForwardOrigin != nil && m.ForwardOrigin.MessageID == p.PostID {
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
	people messages.TestPeople
}

func newStepEnv(t *testing.T) *stepEnv {
	t.Helper()
	e := newTesterEnv(t)
	c := &fakeCopies{fake: e.fake}
	e.tester.Steps, e.tester.Copies = e.tester.Renderer.(StepRenderer), c
	return &stepEnv{testerEnv: e, copies: c, dest: testDest, people: messages.TestPeople{Runner: "Anna @ops"}}
}

// step makes the step with the line would of its Mentions, keeping the Root message's id.
func (e *stepEnv) step(t *testing.T, step, would string) delivery.StepOutcome {
	t.Helper()
	src, err := messages.TestStepSource(e.src, step, e.people, "warning", e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: step, Source: src,
		People: e.people, MessageRef: e.ref, WouldMention: would})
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

// groupMessages are the copy of the run's post and the bot's replies in the discussion group, in order.
func groupMessages(t *testing.T, f *faketelegram.Fake) (faketelegram.Message, []faketelegram.Message) {
	t.Helper()
	var cp faketelegram.Message
	var replies []faketelegram.Message
	for _, m := range f.Messages(faketelegram.GroupID) {
		if m.IsAutomaticForward {
			cp = m
			continue
		}
		replies = append(replies, m)
	}
	return cp, replies
}

// TestTelegramSteps is C-42.FR-2, FR-3, FR-4, AC-1 and AC-4 against the fake Bot API: the eight steps make one
// channel post marked as a test and then, in order, its six edits and the three Thread replies as comments under its
// automatic copy in the discussion group; every message is Quiet, sent with disable_notification as the Test message
// of C-16 is; each request shows the token masked and its answer; the Loud steps write whom they would mention after
// "Would mention:" as plain text, and no message or edit carries a `tg://user` link or an @ that Telegram would read;
// the buttons of each step are those of its status, the Reminder's with "Still on it" and "Unack".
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
	var buttons []string
	var sent string
	for _, step := range messages.TestRunSteps {
		out := e.step(t, step, would[step])
		if got := classesOf(out); got != want[step] || !out.OK() || !out.Sent || e.ref == "" {
			t.Fatalf("%s: %s, ref %q", step, got, e.ref)
		}
		if step == messages.StepCreated {
			var body outgoing
			if err := json.Unmarshal([]byte(*out.Requests[0].Request.Body), &body); err != nil {
				t.Fatal(err)
			}
			sent = body.Text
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
		var labels []string
		for _, b := range out.Buttons {
			labels = append(labels, b.Message+":"+b.Command)
		}
		buttons = append(buttons, step+"="+strings.Join(labels, ","))
	}
	posts := e.fake.Messages(faketelegram.ChannelID)
	if len(posts) != 1 || strconv.FormatInt(posts[0].ID, 10) != e.ref || len(posts[0].Edits) != 6 ||
		!posts[0].DisableNotification {
		t.Fatalf("posts %+v", posts)
	}
	post := posts[0]
	if !strings.HasPrefix(post.Text, "🧪 Test message\n") || !strings.Contains(post.Text, "— 🔴 Firing") ||
		!strings.Contains(post.Edits[1].Text, "Acknowledged by Anna @"+zeroWidthSpace+"ops") ||
		!strings.Contains(post.Edits[2].Text, "Acknowledged by Example person") ||
		!strings.Contains(post.Edits[3].Text, "— ⚪ Snoozed") || !strings.Contains(post.Edits[4].Text, "— 🟢 Resolved") ||
		!strings.Contains(post.Edits[5].Text, "— 🔴 Firing") {
		t.Errorf("post %q, edits %+v", post.Text, post.Edits)
	}
	cp, replies := groupMessages(t, e.fake)
	if len(replies) != 3 || cp.ID == 0 {
		t.Fatalf("copy %+v, replies %+v", cp, replies)
	}
	for i, r := range replies {
		var rp replyParameters
		if err := json.Unmarshal(r.ReplyParameters, &rp); err != nil || rp.MessageID != cp.ID ||
			!r.DisableNotification {
			t.Errorf("reply %d %s under %d, quiet %v", i, r.ReplyParameters, cp.ID, r.DisableNotification)
		}
	}
	if !strings.HasPrefix(replies[0].Text, "Would mention: devops\n🧪 Test message\nNew alerts (1):") ||
		!strings.Contains(replies[1].Text, "Reminder: Anna @"+zeroWidthSpace+"ops, are you still on it?") ||
		len(keyboardOf(t, replies[1].ReplyMarkup)) != 1 || len(keyboardOf(t, replies[1].ReplyMarkup)[0]) != 2 ||
		!strings.Contains(replies[2].Text, "Example person took over") {
		t.Errorf("replies %q / %q / %q", replies[0].Text, replies[1].Text, replies[2].Text)
	}
	texts := []string{sent, post.Text}
	for _, ed := range post.Edits {
		texts = append(texts, ed.Text)
		if strings.Contains(ed.Text, "Would mention") || !strings.HasPrefix(ed.Text, "🧪 Test message\n") {
			t.Errorf("an edit %q", ed.Text)
		}
	}
	for _, r := range replies {
		texts = append(texts, r.Text)
	}
	for _, s := range texts {
		if strings.Contains(s, "tg://") || strings.Count(s, "@") != strings.Count(s, "@"+zeroWidthSpace) {
			t.Errorf("Mention markup in %q", s)
		}
	}
	if !strings.HasPrefix(sent, "🧪 Test message\n<b>") || !strings.Contains(sent,
		"— 🔴 Firing\nWould mention: @"+zeroWidthSpace+"devops, ivan\nSeverity: warning") {
		t.Errorf("the post as sent %q", sent)
	}
	if !strings.HasSuffix(buttons[3], ",reply:still_on_it,reply:unacknowledge") ||
		!strings.HasPrefix(buttons[2], "acknowledge=root:unacknowledge,") ||
		!strings.HasPrefix(buttons[0], "created=root:acknowledge,") || buttons[6] != "resolve=" {
		t.Errorf("buttons %q", buttons)
	}
}

// TestTelegramStepLanguage is C-42.FR-11: the built-in texts of a run's messages are in the language of the source's
// Route, and a long Root message stays within Telegram's message length, shortened as the compact layout is.
func TestTelegramStepLanguage(t *testing.T) {
	e := newStepEnv(t)
	e.src.Route.Language = messages.LanguageRussian
	e.src.Alerts[0].Labels["description"] = strings.Repeat("длинное описание ", 600)
	e.src.Summary = strings.Repeat("очень длинная сводка ", 400)
	out := e.step(t, messages.StepCreated, messages.WouldMentionLine(messages.LanguageRussian, []string{"devops"}))
	var body outgoing
	if err := json.Unmarshal([]byte(*out.Requests[0].Request.Body), &body); err != nil {
		t.Fatal(err)
	}
	e.step(t, messages.StepNewAlert, "")
	post := only(t, e.fake)
	if !strings.HasPrefix(body.Text, "🧪 Тестовое сообщение\n") || length(body.Text) > LengthLimit ||
		!strings.Contains(body.Text, "Упомянуло бы: devops") || strings.Contains(body.Text, e.src.Summary) ||
		length(post.Edits[0].Text) > LengthLimit || !strings.HasPrefix(post.Edits[0].Text, "🧪 Тестовое сообщение\n") {
		t.Errorf("post %d %q", length(body.Text), body.Text)
	}
	if _, replies := groupMessages(t, e.fake); len(replies) != 1 ||
		!strings.HasPrefix(replies[0].Text, "🧪 Тестовое сообщение\n") {
		t.Errorf("replies %+v", replies)
	}
}

// TestTelegramStepReplies is C-42.FR-2 and FR-3 for the Thread replies: a Destination without a discussion group shows
// them as not sent, which is no failure; a copy that does not appear within the budget makes the reply transient, not
// sent, and the step made again sends it once the copy is there; a copy that appears only after a wait and leaves no
// limiter token in the rest of the budget makes the reply limited with a text that names the wait, and one found at
// once keeps the limiter's text; a failing look for the copy is an error. The waits sleep no real time.
func TestTelegramStepReplies(t *testing.T) {
	e := newStepEnv(t)
	tg := e.targets.byID[1]
	tg.GroupID = 0
	e.targets.byID[1] = tg
	e.step(t, messages.StepCreated, "")
	out := e.step(t, messages.StepNewAlert, "")
	if got := classesOf(out); got != "update:none,reply_in_thread:none" || !out.OK() || out.Requests[1].Error !=
		notSentNoGroup || out.Requests[1].Request != nil {
		t.Errorf("no group %s %+v", got, out.Requests)
	}
	if out := e.step(t, messages.StepReminder, ""); !out.OK() || out.Sent || out.ReplyRef != "" {
		t.Errorf("a reminder without a group %+v", out)
	}
	tg.GroupID = faketelegram.GroupID
	e.targets.byID[1] = tg
	// The copy never comes, and the budget ends during the second wait for it.
	var waits []time.Duration
	e.tester.Sleep = func(_ context.Context, d time.Duration) bool {
		waits = append(waits, d)
		return len(waits) < 2
	}
	e.copies.hide = true
	looks := e.copies.looks
	out = e.step(t, messages.StepReminder, "")
	if got := classesOf(out); got != "reply_in_thread:transient" || out.Requests[0].Error != errorNoCopy ||
		out.OK() || out.Sent || out.Requests[0].Request != nil || e.copies.looks-looks != 2 ||
		!slices.Equal(waits, []time.Duration{copyPoll, copyPoll}) {
		t.Errorf("no copy %s %+v, %d looks, waits %v", got, out.Requests, e.copies.looks-looks, waits)
	}
	if out.ReplyRef != "" {
		t.Errorf("a reply that waited in vain has the reply ref %q", out.ReplyRef)
	}
	e.copies.hide = false
	if out = e.step(t, messages.StepReminder, ""); classesOf(out) != "reply_in_thread:none" || !out.Sent {
		t.Errorf("tried again %s", classesOf(out))
	}
	// A press on the Reminder's buttons names the reply in the discussion group (C-42.FR-5).
	if group := e.fake.Messages(faketelegram.GroupID); out.ReplyRef != strconv.FormatInt(group[len(group)-1].ID, 10) {
		t.Errorf("reply ref %q, the group's messages %+v", out.ReplyRef, group)
	}
	// The copy appears after one wait, and the rest of the budget holds no limiter token.
	path := e.tester.Path
	e.tester.Path = limitedPath{}
	e.copies.hide = true
	e.tester.Sleep = func(context.Context, time.Duration) bool {
		e.copies.hide = false
		return true
	}
	out = e.step(t, messages.StepReminder, "")
	if classesOf(out) != "reply_in_thread:limited" || out.Requests[0].Error != errorLateCopy || out.Sent ||
		out.Requests[0].Request == nil || e.copies.hide {
		t.Errorf("a late copy %+v", out.Requests)
	}
	if out = e.step(t, messages.StepReminder, ""); classesOf(out) != "reply_in_thread:limited" ||
		!strings.HasPrefix(out.Requests[0].Error, "no limiter token was free") {
		t.Errorf("a copy found at once %+v", out.Requests)
	}
	e.tester.Path = path
	e.copies.err = errors.New("db down")
	src, _ := messages.TestStepSource(e.src, messages.StepReminder, messages.TestPeople{}, "warning", e.clock.Now())
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepReminder,
		Source: src, MessageRef: e.ref}); err == nil {
		t.Error("a failed look for the copy is no error")
	}
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepReminder,
		Source: src, MessageRef: "x"}); err == nil {
		t.Error("a reply under a root message that is no telegram message")
	}
}

// TestSleepReal: the real wait for the copy ends at once, unpassed, for a context that ended, and passes for no time.
func TestSleepReal(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if sleepReal(ctx, time.Hour) {
		t.Error("a wait passed after its context ended")
	}
	if !sleepReal(t.Context(), 0) {
		t.Error("a wait of no time did not pass")
	}
}

// TestTelegramStepFailures is C-42.FR-3: rejected markup is sent again as plain text within the budget; a limited step
// sends nothing and shows the request it would have sent; a refusal is the step's class and stops the step before its
// reply; a Destination whose Connection cannot be read fails the first request and sends nothing; a failed path, an
// unknown step and a Root message that is no Telegram message are errors.
func TestTelegramStepFailures(t *testing.T) {
	e := newStepEnv(t)
	path := e.tester.Path
	e.tester.Path = limitedPath{}
	if out := e.step(t, messages.StepCreated, ""); classesOf(out) != "message:limited" || out.Sent ||
		len(e.fake.Messages(faketelegram.ChannelID)) != 0 || out.Requests[0].Request == nil ||
		!strings.HasSuffix(out.Requests[0].Request.URL, "/bot[redacted]/sendMessage") {
		t.Errorf("limited %+v", out)
	}
	e.tester.Path = path
	e.step(t, messages.StepCreated, "")
	fault(t, e.fake, "editMessageText", 400,
		`{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities: unsupported start tag"}`, 1)
	if out := e.step(t, messages.StepAcknowledge, ""); classesOf(out) != "update:none" ||
		strings.Contains(*out.Requests[0].Request.Body, `"parse_mode"`) {
		t.Errorf("plain %+v", out)
	}
	fault(t, e.fake, "editMessageText", 403,
		`{"ok":false,"error_code":403,"description":"Forbidden: bot was kicked from the channel chat"}`, 1)
	_, before := groupMessages(t, e.fake)
	out := e.step(t, messages.StepTakeover, "")
	if _, after := groupMessages(t, e.fake); classesOf(out) != "update:fatal" || !out.Sent ||
		out.Requests[0].ResponseStatus != 403 || len(after) != len(before) {
		t.Errorf("kicked %+v", out)
	}
	e.targets.err = errors.New("db down")
	if out := e.step(t, messages.StepTakeover, ""); classesOf(out) != "update:transient" || out.Sent {
		t.Errorf("no target %+v", out)
	}
	e.targets.err = nil
	e.tester.Path = failedPath{}
	src, _ := messages.TestStepSource(e.src, messages.StepSnooze, messages.TestPeople{}, "warning", e.clock.Now())
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepSnooze,
		Source: src, MessageRef: e.ref}); err == nil {
		t.Error("a failed path is no error")
	}
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: "press", Source: src}); err ==
		nil {
		t.Error("an unknown step was made")
	}
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepSnooze,
		Source: src, MessageRef: "x"}); err == nil {
		t.Error("a root message that is no telegram message")
	}
	e.tester.Path = path
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepReminder,
		Source: src, MessageRef: e.ref}); err != nil {
		t.Errorf("a reminder: %v", err)
	}
	e.tester.Path = failedPath{}
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepReminder,
		Source: src, MessageRef: e.ref}); err == nil {
		t.Error("a failed path of a reply is no error")
	}
	e.tester.Path = path
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepCreated,
		Source: src}); err != nil {
		t.Errorf("created: %v", err)
	}
	e.tester.Path = failedPath{}
	if _, err := e.tester.Step(t.Context(), delivery.StepInput{Destination: e.dest, Step: messages.StepCreated,
		Source: src}); err == nil {
		t.Error("a failed path of created is no error")
	}
	s := &stepSender{}
	if s.LengthLimit() != LengthLimit {
		t.Error("length limit")
	}
}

// A second Destination of a held chat sees RetryAfter without calling Telegram.
// A previously made API request still counts when a later request is held.
func TestTelegramStepSharedHold(t *testing.T) {
	e := newStepEnv(t)
	e.targets.byID[4] = e.targets.byID[1]
	e.adapter.Holds = &chatHolds{}
	fault(t, e.fake, "sendMessage", 429, `{"ok":false,"error_code":429,"parameters":{"retry_after":40}}`, 1)
	if first := e.step(t, messages.StepCreated, ""); !first.Sent || classesOf(first) != "message:retry_after" || first.Requests[0].ResponseStatus != 429 {
		t.Fatalf("actual 429: %+v", first)
	}
	e.dest.ID = 4
	if held := e.step(t, messages.StepCreated, ""); held.Sent || classesOf(held) != "message:retry_after" || held.Requests[0].ResponseStatus != 0 || len(e.fake.Requests()) != 1 {
		t.Fatalf("held request: %+v", held)
	}
	e.adapter.Holds = nil
	e.step(t, messages.StepCreated, "")
	e.adapter.Holds = &groupHold{}
	if out := e.step(t, messages.StepNewAlert, ""); !out.Sent || classesOf(out) != "update:none,reply_in_thread:retry_after" || out.Requests[1].ResponseStatus != 0 {
		t.Fatalf("sent edit with a held reply: %+v", out)
	}
	if out := e.step(t, messages.StepReminder, ""); out.Sent || classesOf(out) != "reply_in_thread:retry_after" {
		t.Fatalf("held reply only: %+v", out)
	}
	e.adapter.Holds = &chatHolds{wait: time.Minute}
	if out := e.step(t, messages.StepSnooze, ""); out.Sent || classesOf(out) != "update:retry_after" {
		t.Fatalf("held edit: %+v", out)
	}
}

type groupHold struct{ chatHolds }

func (*groupHold) TelegramHold(_ context.Context, _ int64, chat string) (delivery.Outcome, error) {
	if chat == strconv.FormatInt(faketelegram.GroupID, 10) {
		return delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: time.Minute, Scope: delivery.ScopeDestination, NotSent: true}, nil
	}
	return delivery.Outcome{}, nil
}

type cancelOnLimit struct {
	chatHolds
	cancel  context.CancelFunc
	bounded bool
}

func (h *cancelOnLimit) TelegramLimited(ctx context.Context, id int64, chat string, out delivery.Outcome) (delivery.Outcome, error) {
	h.cancel() // The test budget ends after receipt of the answer.
	_, h.bounded = ctx.Deadline()
	if err := ctx.Err(); err != nil {
		return out, err
	}
	return h.chatHolds.TelegramLimited(ctx, id, chat, out)
}

func TestTelegramStepCancelledAfter429(t *testing.T) {
	e := newStepEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := &cancelOnLimit{cancel: cancel}
	e.adapter.Holds = h
	fault(t, e.fake, "sendMessage", 429, `{"ok":false,"error_code":429,"parameters":{"retry_after":7}}`, 1)
	src, err := messages.TestStepSource(e.src, messages.StepCreated, e.people, "warning", e.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.tester.Step(ctx, delivery.StepInput{Destination: e.dest, Step: messages.StepCreated, Source: src, People: e.people})
	if err != nil || !out.Sent || classesOf(out) != "message:retry_after" || out.Requests[0].ResponseStatus != 429 ||
		ctx.Err() == nil || !h.bounded || h.wait != 7*time.Second || h.seen != strconv.FormatInt(faketelegram.ChannelID, 10) {
		t.Fatalf("step %s, shared chat hold %s for %v: %v", classesOf(out), h.seen, h.wait, err)
	}
}

func TestTelegramStepHeldPlainRetry(t *testing.T) {
	for _, step := range []string{messages.StepCreated, messages.StepSnooze, messages.StepReminder} {
		t.Run(step, func(t *testing.T) {
			e := newStepEnv(t)
			if step != messages.StepCreated {
				e.step(t, messages.StepCreated, "")
			}
			method := "sendMessage"
			if step == messages.StepSnooze {
				method = "editMessageText"
			}
			e.adapter.Holds = &holdPlainRetry{}
			fault(t, e.fake, method, 400, rejectedHTML, 1)
			before := len(e.fake.Requests())
			out := e.step(t, step, "")
			if !out.Sent {
				t.Fatal("the HTML request left Muster")
			}
			e.checkRejectedHTML(t, before, out.Requests)
		})
	}
}

type heldConnection struct{ chatHolds }

func (*heldConnection) TelegramHold(context.Context, int64, string) (delivery.Outcome, error) {
	return delivery.Outcome{Kind: delivery.OutcomeRetryAfter, Scope: delivery.ScopeConnection,
		RetryAfter: time.Minute, NotSent: true}, nil
}

func TestTelegramTestsHeldConnection(t *testing.T) {
	e := newStepEnv(t)
	e.adapter.Holds = &heldConnection{}
	if steps := e.run(t); len(steps) != 1 || steps[0].ErrorClass != "retry_after" || steps[0].ResponseStatus != 0 {
		t.Fatal("a held Destination test must have no HTTP response")
	}
	if out := e.step(t, messages.StepCreated, ""); out.Sent || classesOf(out) != "message:retry_after" || len(e.fake.Requests()) != 0 {
		t.Fatal("a held test step sent a request or marked it as sent")
	}
}
