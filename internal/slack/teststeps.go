// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"context"
	"errors"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
)

// The steps of the step-by-step test of Slack Destinations (C-42.FR-2 to FR-4): the step created posts the Root
// message of the run with chat.postMessage, as blocks with one attachment in the colour of its status, marked as a
// test; the later steps edit it with chat.update to the state of their step and post their Thread replies with its
// `thread_ts`, each request through the interactive path and posted once more as text alone when Slack rejects its
// blocks. The buttons are those of each status from the Destination's set, the Snooze buttons folded into the Snooze
// menu. A Test message carries no Mention — no `<@U…>`, no `<!subteam^…>`, no `<!here>`: where a Loud message's
// Mentions would stand, "Would mention:" names them as plain text. A bot cannot press its own button in Slack (F-094),
// so a run only sends them. Nothing is stored here; the run keeps the Root message's `ts`, and Muster deletes none of
// its messages, not even a reply that Slack posted into the channel.

// StepRenderer renders the messages of a step of a run, declared by its consumer; *messages.Renderer implements it.
type StepRenderer interface {
	TestStep(src *messages.Source, step string, p messages.TestPeople, markup messages.Markup,
		destination string) messages.TestStepMessages
}

var _ delivery.Stepper = (*Tester)(nil)

// errorReplyInChannel is a Thread reply of a step that Slack posted into the channel, its root gone (F-091).
const errorReplyInChannel = "the thread's root message is gone; Slack posted the reply into the channel, where it stays"

// stepSender posts one prepared request of a step for the interactive path, as an adapter whose methods only the path
// calls: Publish the Root message, Update its edit, Reply a Thread reply, and its text alone once Slack rejected the
// blocks. It keeps what it sent and the answer, which the step shows.
type stepSender struct {
	target  Target
	out     outgoing
	plain   outgoing
	asPlain bool
	sent    outgoing
	answer  posted
	result  Result
}

var _ delivery.Adapter = (*stepSender)(nil)

// pick is what the sender sends now: the text alone once the blocks were rejected.
func (s *stepSender) pick() outgoing {
	s.sent = s.out
	if s.asPlain {
		s.sent = s.plain
	}
	return s.sent
}

// Publish posts the prepared Root message in the client class of c.
func (s *stepSender) Publish(ctx context.Context, c delivery.Call, _ delivery.Message) delivery.Outcome {
	s.answer, s.result = s.target.Client.postMessage(ctx, c.Class, s.pick())
	return published(s.target, s.result, s.answer)
}

// Update edits the Root message messageID to the prepared one in the client class of c, classified as delivery
// classifies an edit: one answered message_not_found reads the channel before it takes the Root message for deleted.
func (s *stepSender) Update(ctx context.Context, c delivery.Call, messageID string, _ delivery.Message) delivery.Outcome {
	s.result = s.target.Client.updateMessage(ctx, c.Class, s.pick())
	switch {
	case s.result.OK():
		return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: messageID, Status: s.result.Status}
	case s.result.Classification.Class == ClassGoneCandidate:
		return rootDeleted(ctx, c, s.target, s.result)
	}
	return s.result.Outcome()
}

// Reply posts the prepared Thread reply in the client class of c. A reply that Slack posted into the channel, its root
// gone (F-091), is Gone and stays there: Muster deletes no message of a test.
func (s *stepSender) Reply(ctx context.Context, c delivery.Call, _ delivery.Root, _ delivery.Message) delivery.Outcome {
	s.answer, s.result = s.target.Client.postMessage(ctx, c.Class, s.pick())
	switch {
	case !s.result.OK():
		return s.result.Outcome()
	case s.answer.TS == "":
		return delivery.Outcome{Kind: delivery.OutcomeUnknown, Error: errorNoTS, Status: s.result.Status}
	case s.answer.Message.ThreadTS == "":
		return delivery.Outcome{Kind: delivery.OutcomeGone, Error: errorReplyInChannel, Status: s.result.Status}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: s.answer.TS, Status: s.result.Status}
}

// LengthLimit is the longest text of a section.
func (s *stepSender) LengthLimit() int { return LengthLimit }

// Step makes the step of in (C-42.FR-2, FR-3): created posts the Root message, an edit step updates it, and a step
// with a Thread reply posts it under the Root message once the edit succeeded; the first request that fails ends the
// step. The line "Would mention:" of a Loud step stands where its Mentions would: after the summary line of the Root
// message, in its `text` and its top section, or first in its reply. A Destination whose Connection cannot be read
// fails the step's first request, which did not leave: the step sent nothing.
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
	m := t.Steps.TestStep(in.Source, in.Step, in.People, messages.MarkupMrkdwn, d.PublicID)
	out.Buttons = delivery.StepButtons(m, plan)
	l := t.Adapter.look(delivery.Call{Destination: d}, tg)
	l.mark = messages.EscapeMrkdwn(messages.TestMark(m.Root.Language))
	var would []string
	if in.WouldMention != "" {
		would = []string{messages.EscapeMrkdwn(in.WouldMention)}
	}
	switch plan.Root {
	case delivery.RootCreate:
		s := t.sender(tg, m.Root, l, would, "", "")
		st, err := t.request(ctx, d, tg, delivery.RequestMessage, "chat.postMessage", s,
			delivery.PublishOp(s, delivery.Message{}))
		if err != nil {
			return delivery.StepOutcome{}, err
		}
		out.Requests, out.Sent = append(out.Requests, st), delivery.Left(st)
		if !st.OK() {
			return out, nil
		}
		out.MessageRef, would = s.answer.TS, nil
	case delivery.RootEdit:
		if in.MessageRef == "" {
			return delivery.StepOutcome{}, errors.New("the test run has no root message to edit")
		}
		s := t.sender(tg, m.Root, l, nil, in.MessageRef, "")
		st, err := t.request(ctx, d, tg, delivery.RequestUpdate, "chat.update", s,
			delivery.UpdateOp(s, in.MessageRef, delivery.Message{}))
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
	if out.MessageRef == "" {
		return delivery.StepOutcome{}, errors.New("the test run has no root message to reply under")
	}
	s := t.sender(tg, *m.Reply, l, would, "", out.MessageRef)
	st, err := t.request(ctx, d, tg, delivery.RequestReply, "chat.postMessage", s,
		delivery.ReplyOp(s, delivery.Root{MessageID: out.MessageRef}, delivery.Message{}))
	if err != nil {
		return delivery.StepOutcome{}, err
	}
	out.Requests, out.Sent = append(out.Requests, st), out.Sent || delivery.Left(st)
	if st.OK() {
		// A press on the reply's buttons names its ts (C-42.FR-5).
		out.ReplyRef = s.answer.TS
	}
	return out, nil
}

// sender is the sender of the message m of a step laid out in l with the line would: the edit of the message ts when
// it is set, and the Thread reply under the Root message threadTS when it is.
func (t *Tester) sender(tg Target, m messages.Message, l look, would []string, ts, threadTS string) *stepSender {
	lay := func(plain bool) outgoing {
		l.plain = plain
		o := layout(m, l, would)
		o.TS, o.ThreadTS = ts, threadTS
		return o
	}
	return &stepSender{target: tg, out: lay(false), plain: lay(true)}
}

// request makes op of s on the interactive path, limited by d, within the budget, and once more as text alone when
// Slack rejects its blocks, and is its request name as a step shows it: the call of the method with what s sent and
// the bot token masked, and the answer, truncated and masked.
func (t *Tester) request(ctx context.Context, d delivery.Destination, tg Target, name, method string, s *stepSender,
	op delivery.Op) (delivery.TestStep, error) {
	ctx, cancel := context.WithTimeout(ctx, t.budget())
	defer cancel()
	start := t.real().Now()
	out, err := t.Path.Do(ctx, delivery.Subject{Destination: &d}, op)
	if err == nil && out.Kind == delivery.OutcomeMarkupRejected {
		s.asPlain = true
		out, err = t.Path.Do(ctx, delivery.Subject{Destination: &d}, op)
	}
	st, err := delivery.Step(name, out, err, t.real().Now().Sub(start))
	if err != nil {
		return delivery.TestStep{}, err
	}
	if s.sent.Channel == "" {
		s.sent = s.out // limited or refused before it left: the request it would have sent
	}
	st.Request = callRequest(tg, method, s.sent)
	st.ResponseStatus, st.ResponseBody = s.result.Status, delivery.ResponseText(s.result.Body, tg.Client.redact)
	return st, nil
}
