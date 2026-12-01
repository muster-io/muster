// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
)

// The steps of the step-by-step test of Telegram Destinations (C-42.FR-2 to FR-4): the step created sends the Root
// message of the run as a channel post marked as a test; the later steps edit that post to the state of their step and
// send their Thread replies as comments in the discussion group, under the post's automatic copy, which they wait for
// within the interactive budget as delivery does (copies.go), each request through the interactive path and sent once
// more as plain text when Telegram rejects its markup. A Quiet step is sent with disable_notification, as delivery
// sends a Quiet message. A Test message carries no Mention, no `tg://user` link: where a Loud message's Mentions would
// stand, "Would mention:" names them as plain text. A Destination without a discussion group shows the Thread replies
// as not sent, which is no failure: delivery sends it none either. Nothing is stored here; the run keeps the post's id.

// StepRenderer renders the messages of a step of a run, declared by its consumer; *messages.Renderer implements it.
type StepRenderer interface {
	TestStep(src *messages.Source, step string, p messages.TestPeople, markup messages.Markup,
		destination string) messages.TestStepMessages
}

// PostCopies find the automatic copy of a channel post in the copy buffer, declared by their consumer;
// *delivery.Service implements them.
type PostCopies interface {
	PostCopy(ctx context.Context, connectionID, channelChatID, postID int64) (int64, bool, error)
}

var _ delivery.Stepper = (*Tester)(nil)

// copyPoll is how often a step that replies looks for the copy of its post while it waits for it.
const copyPoll = 100 * time.Millisecond

// The texts of a Thread reply a step does not send: the copy of the post did not appear in time, and the Destination
// has no discussion group.
const (
	errorNoCopy = "The copy of the post did not appear in the discussion group within the interactive budget, so " +
		"the Thread reply was not sent; try again."
	notSentNoGroup = "Not sent: the Destination has no discussion group, so delivery sends it no Thread replies either."
)

// stepSender sends one prepared request of a step for the interactive path, as an adapter whose methods only the path
// calls: Publish a channel post, Update its edit, Reply a comment; its plain text once Telegram rejected the markup. It
// keeps what it sent and the answer, which the step shows.
type stepSender struct {
	adapter *Adapter
	target  Target
	out     outgoing
	plain   outgoing
	asPlain bool
	sent    outgoing
	answer  sentMessage
	result  Result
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
	s.answer, s.result = s.target.Client.sendMessage(ctx, c.Class, s.pick())
	return s.adapter.sent(s.target, c, s.result, s.answer)
}

// Update edits the post messageID to the prepared message in the client class of c.
func (s *stepSender) Update(ctx context.Context, c delivery.Call, messageID string, _ delivery.Message) delivery.Outcome {
	s.answer, s.result = s.target.Client.editMessageText(ctx, c.Class, s.pick())
	o := s.adapter.outcome(s.target, c, s.result)
	if o.Kind == delivery.OutcomeOK {
		o.MessageID = messageID
	}
	return o
}

// Reply sends the prepared comment in the client class of c.
func (s *stepSender) Reply(ctx context.Context, c delivery.Call, _ delivery.Root, _ delivery.Message) delivery.Outcome {
	s.answer, s.result = s.target.Client.sendMessage(ctx, c.Class, s.pick())
	return s.adapter.sent(s.target, c, s.result, s.answer)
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
	quiet, would := !in.Loud, in.WouldMention
	mentioned := func(w writer) string {
		if would == "" {
			return ""
		}
		return w.esc(would)
	}
	switch plan.Root {
	case delivery.RootCreate:
		s := &stepSender{adapter: t.Adapter, target: tg,
			out:   markedMessage(tg, m.Root, writer{}, mentioned(writer{}), quiet),
			plain: markedMessage(tg, m.Root, writer{plain: true}, mentioned(writer{plain: true}), quiet)}
		st, err := t.request(ctx, d, tg, delivery.RequestMessage, "sendMessage", s,
			func() delivery.Op { return delivery.PublishOp(s, delivery.Message{}) })
		if err != nil {
			return delivery.StepOutcome{}, err
		}
		out.Requests, out.Sent = append(out.Requests, st), delivery.Left(st)
		if !st.OK() {
			return out, nil
		}
		out.MessageRef, would = strconv.FormatInt(s.answer.MessageID, 10), ""
	case delivery.RootEdit:
		id, err := strconv.ParseInt(in.MessageRef, 10, 64)
		if err != nil || id <= 0 {
			return delivery.StepOutcome{}, errors.New("the root message of the run is no telegram message: " +
				strconv.Quote(in.MessageRef))
		}
		s := &stepSender{adapter: t.Adapter, target: tg, out: markedMessage(tg, m.Root, writer{}, "", false),
			plain: markedMessage(tg, m.Root, writer{plain: true}, "", false)}
		s.out.MessageID, s.plain.MessageID = id, id
		st, err := t.request(ctx, d, tg, delivery.RequestUpdate, "editMessageText", s,
			func() delivery.Op { return delivery.UpdateOp(s, in.MessageRef, delivery.Message{}) })
		if err != nil {
			return delivery.StepOutcome{}, err
		}
		out.Requests, out.Sent = append(out.Requests, st), delivery.Left(st)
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
	post, _ := strconv.ParseInt(out.MessageRef, 10, 64)
	start := t.real().Now()
	copyID, found, err := t.waitCopy(ctx, tg, post)
	if err != nil {
		return delivery.StepOutcome{}, err
	}
	if !found {
		out.Requests = append(out.Requests, delivery.TestStep{Name: delivery.RequestReply,
			ErrorClass: string(delivery.OutcomeTransient), Error: errorNoCopy, Duration: t.real().Now().Sub(start)})
		return out, nil
	}
	s := &stepSender{adapter: t.Adapter, target: tg, out: replyMessage(tg, *m.Reply, writer{}, mentioned(writer{}),
		quiet, copyID), plain: replyMessage(tg, *m.Reply, writer{plain: true}, mentioned(writer{plain: true}), quiet,
		copyID)}
	st, err := t.request(ctx, d, tg, delivery.RequestReply, "sendMessage", s, func() delivery.Op {
		return delivery.ReplyOp(s, delivery.Root{MessageID: out.MessageRef,
			ThreadAnchorID: strconv.FormatInt(copyID, 10)}, delivery.Message{})
	})
	if err != nil {
		return delivery.StepOutcome{}, err
	}
	out.Requests, out.Sent = append(out.Requests, st), out.Sent || delivery.Left(st)
	return out, nil
}

// request makes the op of s on the interactive path, limited by d, within the budget, and once more as plain text
// when Telegram rejects its markup, and is its request name as a step shows it: the call of the Bot API method with
// what s sent, masked, and the answer.
func (t *Tester) request(ctx context.Context, d delivery.Destination, tg Target, name, method string, s *stepSender,
	op func() delivery.Op) (delivery.TestStep, error) {
	ctx, cancel := context.WithTimeout(ctx, t.budget())
	defer cancel()
	start := t.real().Now()
	out, err := t.Path.Do(ctx, delivery.Subject{Destination: &d}, op())
	if err == nil && out.Kind == delivery.OutcomeMarkupRejected {
		s.asPlain = true
		out, err = t.Path.Do(ctx, delivery.Subject{Destination: &d}, op())
	}
	st, err := delivery.Step(name, out, err, t.real().Now().Sub(start))
	if err != nil {
		return delivery.TestStep{}, err
	}
	st.Request = botRequest(tg, method, s.sent)
	st.ResponseStatus, st.ResponseBody = s.result.Status, delivery.ResponseText(s.result.Body, tg.mask)
	return st, nil
}

// waitCopy waits, within the budget, for the automatic copy of the post in the discussion group of tg, as a Thread
// reply of delivery waits for it; false when it did not appear in time.
func (t *Tester) waitCopy(ctx context.Context, tg Target, post int64) (int64, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, t.budget())
	defer cancel()
	tick := time.NewTicker(copyPoll)
	defer tick.Stop()
	for {
		id, found, err := t.Copies.PostCopy(ctx, tg.ConnectionID, tg.ChannelID, post)
		switch {
		case ctx.Err() != nil:
			return 0, false, nil
		case err != nil:
			return 0, false, err
		case found:
			return id, true, nil
		}
		select {
		case <-ctx.Done():
			return 0, false, nil
		case <-tick.C:
		}
	}
}

// replyMessage lays out the Thread reply m of a step in w as a comment under the copy copyID in the discussion group of
// tg: mentioned first, its keyboard — a Reminder's — and quiet as disable_notification.
func replyMessage(tg Target, m messages.Message, w writer, mentioned string, quiet bool, copyID int64) outgoing {
	out := outgoing{Text: fit(m, w, mentioned, LengthLimit), ReplyMarkup: keyboard(m.Buttons),
		LinkPreview: linkPreview{IsDisabled: true}, ChatID: tg.GroupID, DisableNotification: quiet,
		ReplyParameters: &replyParameters{MessageID: copyID}}
	if !w.plain {
		out.ParseMode = "HTML"
	}
	if len(out.ReplyMarkup.InlineKeyboard) == 0 {
		out.ReplyMarkup = nil
	}
	return out
}
