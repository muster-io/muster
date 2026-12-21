// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
)

// The steps of the step-by-step test of Telegram Destinations (C-42.FR-2 to FR-4): the step created sends the Root
// message of the run as a channel post marked as a test; the later steps edit that post to the state of their step and
// send their Thread replies as comments in the discussion group, under the post's automatic copy, which they wait for
// in the copy buffer as delivery does (copies.go), within the interactive budget of the reply. Each request goes
// through the interactive path and is sent once more as plain text when Telegram rejects its markup. A Test message is
// Quiet, as the Test message of C-16 is, and carries no Mention, no `tg://user` link: where a Loud message's Mentions
// would stand, "Would mention:" names them as plain text. A Destination without a discussion group shows its Thread
// replies as not sent, which is no failure: delivery sends it none either. Nothing is stored here; the run keeps the
// post's id.

// StepRenderer renders the messages of a step of a run, declared by its consumer; *messages.Renderer implements it.
type StepRenderer interface {
	TestStep(src *messages.Source, step string, p messages.TestPeople, markup messages.Markup,
		destination string) messages.TestStepMessages
}

// PostCopies find the automatic copy of a channel post in the copy buffer, declared by their consumer;
// *delivery.Service implements them.
type PostCopies interface {
	PostCopy(ctx context.Context, p delivery.Copy) (int64, bool, error)
}

var _ delivery.Stepper = (*Tester)(nil)

// copyPoll is how often a step that replies looks for the copy of its post while it waits for it.
const copyPoll = 100 * time.Millisecond

// The texts of a Thread reply a step did not send: the copy of the post did not appear in time, it appeared only after
// a wait and the rest of the budget held no limiter token, and the Destination has no discussion group.
const (
	errorNoCopy = "The automatic copy of the post did not appear in the discussion group within the interactive " +
		"budget, so the Thread reply was not sent; try the step again."
	errorLateCopy = "The Thread reply waited for the automatic copy of the post in the discussion group, and the " +
		"interactive budget ran out before a limiter token was free to send it, so it was not sent; try the step again."
	notSentNoGroup = "Not sent: the Destination has no discussion group, so delivery sends it no Thread replies either."
)

// stepSender sends one prepared request of a step for the interactive path, as an adapter whose methods only the path
// calls: Publish a channel post, Update its edit, Reply a comment, and its plain text once Telegram rejected the
// markup. It keeps what it sent and the answer, which the step shows.
type stepSender struct {
	adapter *Adapter
	target  Target
	out     outgoing
	plain   outgoing
	asPlain bool
	// left remembers any request that left Muster, including a rejected
	// markup request before a plain retry was held by another Destination.
	left   bool
	sent   outgoing
	answer sentMessage
	result Result
}

var _ delivery.Adapter = (*stepSender)(nil)

// pick is what the sender sends now: the plain text once the markup was rejected.
func (s *stepSender) pick() outgoing {
	s.sent = s.out
	if s.asPlain {
		s.sent = s.plain
	}
	return s.sent
}

// Publish sends the prepared channel post in the client class of c.
func (s *stepSender) Publish(ctx context.Context, c delivery.Call, _ delivery.Message) delivery.Outcome {
	return s.sendMessage(ctx, c)
}

func (s *stepSender) sendMessage(ctx context.Context, c delivery.Call) delivery.Outcome {
	out := s.pick()
	chat := fmt.Sprint(out.ChatID)
	if held := s.adapter.held(ctx, s.target, chat); held != nil {
		return *held
	}
	s.answer, s.result = s.target.Client.sendMessage(ctx, c.Class, out)
	s.left = s.left || !s.result.Blocked
	return s.adapter.sent(ctx, s.target, chat, s.result, s.answer)
}

// Update edits the post messageID to the prepared message in the client class of c.
func (s *stepSender) Update(ctx context.Context, c delivery.Call, messageID string, _ delivery.Message) delivery.Outcome {
	chat := s.target.channel()
	if held := s.adapter.held(ctx, s.target, chat); held != nil {
		return *held
	}
	s.answer, s.result = s.target.Client.editMessageText(ctx, c.Class, s.pick())
	s.left = s.left || !s.result.Blocked
	o := s.adapter.outcome(ctx, s.target, chat, s.result)
	if o.Kind == delivery.OutcomeOK {
		o.MessageID = messageID
	}
	return o
}

// Reply sends the prepared comment in the client class of c.
func (s *stepSender) Reply(ctx context.Context, c delivery.Call, _ delivery.Root, _ delivery.Message) delivery.Outcome {
	return s.sendMessage(ctx, c)
}

// LengthLimit is the longest message.
func (s *stepSender) LengthLimit() int { return LengthLimit }

// Step makes the step of in (C-42.FR-2, FR-3): created sends the channel post, an edit step edits it, and a step with a
// Thread reply sends it into the discussion group under the post's copy once the edit succeeded; the first request
// that fails ends the step. The line "Would mention:" of a Loud step stands where its Mentions would: after the
// heading of the post, or first in its reply. A Destination whose Connection cannot be read fails the step's first
// request, which did not leave: the step sent nothing.
func (t *Tester) Step(ctx context.Context, in delivery.StepInput) (delivery.StepOutcome, error) {
	plan, ok := delivery.PlanOf(in.Step)
	if !ok {
		return delivery.StepOutcome{}, errors.New("no step " + in.Step + " of a test run")
	}
	d := in.Destination
	out := delivery.StepOutcome{MessageRef: in.MessageRef}
	tg, fail := t.Adapter.target(ctx, delivery.Call{Destination: d})
	if fail != nil {
		st, err := delivery.Step(plan.FirstRequest(), *fail, nil, 0)
		out.Requests = []delivery.TestStep{st}
		return out, err
	}
	d.Connection = &tg.ConnectionID
	m := t.Steps.TestStep(in.Source, in.Step, in.People, messages.MarkupHTML, d.PublicID)
	out.Buttons = delivery.StepButtons(m, plan)
	would := in.WouldMention
	switch plan.Root {
	case delivery.RootCreate:
		s := &stepSender{adapter: t.Adapter, target: tg,
			out:   quiet(markedMessage(tg, m.Root, writer{}, mentioned(would, writer{}))),
			plain: quiet(markedMessage(tg, m.Root, writer{plain: true}, mentioned(would, writer{plain: true})))}
		st, err := t.request(ctx, d, tg, delivery.RequestMessage, "sendMessage", s,
			delivery.PublishOp(s, delivery.Message{}))
		if err != nil {
			return delivery.StepOutcome{}, err
		}
		out.Requests, out.Sent = append(out.Requests, st), s.left
		if !st.OK() {
			return out, nil
		}
		out.MessageRef, would = strconv.FormatInt(s.answer.MessageID, 10), ""
	case delivery.RootEdit:
		id, err := postID(in.MessageRef)
		if err != nil {
			return delivery.StepOutcome{}, err
		}
		s := &stepSender{adapter: t.Adapter, target: tg, out: edit(markedMessage(tg, m.Root, writer{}, ""), id),
			plain: edit(markedMessage(tg, m.Root, writer{plain: true}, ""), id)}
		st, err := t.request(ctx, d, tg, delivery.RequestUpdate, "editMessageText", s,
			delivery.UpdateOp(s, in.MessageRef, delivery.Message{}))
		if err != nil {
			return delivery.StepOutcome{}, err
		}
		out.Requests, out.Sent = append(out.Requests, st), s.left
		if !st.OK() {
			return out, nil
		}
	case delivery.RootNone:
	}
	if !plan.Reply || m.Reply == nil {
		return out, nil
	}
	if tg.GroupID == 0 {
		out.Requests = append(out.Requests, delivery.TestStep{Name: delivery.RequestReply,
			ErrorClass: delivery.ClassNone, Error: notSentNoGroup})
		return out, nil
	}
	post, err := postID(out.MessageRef)
	if err != nil {
		return delivery.StepOutcome{}, err
	}
	st, reply, left, err := t.reply(ctx, d, tg, *m.Reply, would, post)
	if err != nil {
		return delivery.StepOutcome{}, err
	}
	out.Requests, out.Sent = append(out.Requests, st), out.Sent || left
	if st.OK() && reply != 0 {
		out.ReplyRef = strconv.FormatInt(reply, 10)
	}
	return out, nil
}

// reply sends the Thread reply m of a step with the line would under the copy of the channel post, within one budget
// that the wait for the copy shares: a copy that does not appear in it fails the reply as Transient with nothing sent,
// and a reply limited after it waited for the copy says that the wait took part of the budget. It returns the id of
// the reply in the discussion group, 0 for none, by which a press on its buttons finds the run (C-42.FR-5),
// and whether a request left Muster.
func (t *Tester) reply(ctx context.Context, d delivery.Destination, tg Target, m messages.Message, would string,
	post int64) (delivery.TestStep, int64, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, t.budget())
	defer cancel()
	start := t.real().Now()
	copyID, found, waited, err := t.waitCopy(ctx, tg, post)
	switch {
	case err != nil:
		return delivery.TestStep{}, 0, false, err
	case !found:
		return delivery.TestStep{Name: delivery.RequestReply, ErrorClass: string(delivery.OutcomeTransient),
			Error: errorNoCopy, Duration: t.real().Now().Sub(start)}, 0, false, nil
	}
	s := &stepSender{adapter: t.Adapter, target: tg, out: replyMessage(tg, m, writer{}, mentioned(would, writer{}),
		copyID), plain: replyMessage(tg, m, writer{plain: true}, mentioned(would, writer{plain: true}), copyID)}
	st, err := t.send(ctx, d, tg, delivery.RequestReply, "sendMessage", s, start,
		delivery.ReplyOp(s, delivery.Root{MessageID: strconv.FormatInt(post, 10),
			ThreadAnchorID: strconv.FormatInt(copyID, 10)}, delivery.Message{}))
	if err == nil && waited && st.ErrorClass == delivery.ClassLimited {
		st.Error = errorLateCopy
	}
	return st, s.answer.MessageID, s.left, err
}

// request makes op of s on the interactive path within the budget, as send does.
func (t *Tester) request(ctx context.Context, d delivery.Destination, tg Target, name, method string, s *stepSender,
	op delivery.Op) (delivery.TestStep, error) {
	ctx, cancel := context.WithTimeout(ctx, t.budget())
	defer cancel()
	return t.send(ctx, d, tg, name, method, s, t.real().Now(), op)
}

// send makes op of s on the interactive path, limited by d, and once more as plain text when Telegram rejects its
// markup, and is its request name as a step shows it since start: the call of the Bot API method with what s sent,
// masked, and the answer.
func (t *Tester) send(ctx context.Context, d delivery.Destination, tg Target, name, method string, s *stepSender,
	start time.Time, op delivery.Op) (delivery.TestStep, error) {
	out, err := t.Path.Do(ctx, delivery.Subject{Destination: &d}, op)
	if err == nil && out.Kind == delivery.OutcomeMarkupRejected {
		s.asPlain = true
		out, err = t.Path.Do(ctx, delivery.Subject{Destination: &d}, op)
	}
	st, err := delivery.Step(name, out, err, t.real().Now().Sub(start))
	if err != nil {
		return delivery.TestStep{}, err
	}
	if s.sent.ChatID == nil {
		s.sent = s.out // limited or refused before it left: the request it would have sent
	}
	st.Request = botRequest(tg, method, s.sent)
	st.ResponseStatus, st.ResponseBody = s.result.Status, delivery.ResponseText(s.result.Body, tg.mask)
	return st, nil
}

// waitCopy waits, until ctx ends, for the automatic copy of the post in the discussion group of tg, as a Thread reply
// of delivery waits for it, looking again copyPoll after each look: the copy's id, whether it appeared in time, and
// whether the wait slept before it ended.
func (t *Tester) waitCopy(ctx context.Context, tg Target, post int64) (int64, bool, bool, error) {
	key := delivery.Copy{ConnectionID: tg.ConnectionID, ChannelChatID: tg.ChannelID, PostID: post,
		DiscussionChatID: tg.GroupID}
	sleep := t.Sleep
	if sleep == nil {
		sleep = sleepReal
	}
	waited := false
	for {
		id, found, err := t.Copies.PostCopy(ctx, key)
		switch {
		case ctx.Err() != nil:
			return 0, false, waited, nil //nolint:nilerr // the budget ended: the copy did not appear in time, no error
		case err != nil:
			return 0, false, waited, err
		case found:
			return id, true, waited, nil
		}
		waited = true
		if !sleep(ctx, copyPoll) {
			return 0, false, waited, nil
		}
	}
}

// sleepReal waits for d on the real clock unless ctx ends first, and reports whether the whole wait passed.
func sleepReal(ctx context.Context, d time.Duration) bool {
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-tm.C:
		return true
	}
}

// postID is the channel post a run's Root message is, by its identifier.
func postID(ref string) (int64, error) {
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("the root message of the run is no telegram message: " + strconv.Quote(ref))
	}
	return id, nil
}

// mentioned is the line would of a step laid out for w, empty for none.
func mentioned(would string, w writer) string {
	if would == "" {
		return ""
	}
	return w.esc(would)
}

// edit is the channel post out as an edit of the post id: Telegram notifies nobody of an edit (F-012), and the
// keyboard of the new state goes with it whole, an empty one removing the buttons (F-011).
func edit(out outgoing, id int64) outgoing {
	out.MessageID, out.DisableNotification = id, false
	return out
}

// replyMessage lays out the Thread reply m of a step in w as a comment under the copy copyID in the discussion group of
// tg: mentioned first, its keyboard — a Reminder's — Quiet, as a Test message is.
func replyMessage(tg Target, m messages.Message, w writer, mentioned string, copyID int64) outgoing {
	out := outgoing{Text: fit(m, w, mentioned, LengthLimit), ReplyMarkup: keyboard(m.Buttons),
		LinkPreview: linkPreview{IsDisabled: true}, ChatID: tg.GroupID,
		ReplyParameters: &replyParameters{MessageID: copyID}}
	if !w.plain {
		out.ParseMode = "HTML"
	}
	return quiet(out)
}
