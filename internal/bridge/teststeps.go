// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

// The steps of the step-by-step test of Bridge Destinations (C-42.FR-2 to FR-4): the step created posts the Root
// message of the run with postMessage, of the kind test, Quiet, marked as a test before its body and as the first
// notice of its layout, with the layout's order (C-38.FR-6) and the buttons of its status; the later steps edit it with
// editMessage to the state of their step — the whole envelope, as delivery edits it — and post their Thread replies
// with replyInThread under its last thread_ref, each request through the interactive path. A Root message past its
// bridge's edit window follows the rules of delivery (C-22.FR-9): limits.edit_max_age_seconds of the Connection's info,
// less bridge.edit_window_margin, from its posting on the business clock, or the bridge's refusal of an edit as gone
// with the reason edit_window_closed; past it, a step that keeps the status the message shows makes no call, and one
// that changes it posts a new Root message, Quietly, and replies under the old one with the pointer reply, the later
// Thread replies going under the new one. Every request has an idempotency key of the run, its step and the request,
// so that a step made again after an answer was lost is answered with the first result, replayed. A Test message
// carries no Mention: its `mentions` are empty, its people have no ref and, where a Loud message's Mentions would
// stand, "Would mention:" names them as plain text, also among the notices of its layout. Nothing is stored here; the
// run keeps the Root message's id and the State of the step.

// StepRenderer renders the messages of a step of a run, declared by its consumer; *messages.Renderer implements it.
type StepRenderer interface {
	TestStep(src *messages.Source, step string, p messages.TestPeople, markup messages.Markup,
		destination string) messages.TestStepMessages
}

var _ delivery.Stepper = (*Tester)(nil)

// The texts of a request that a step did not fail on: an edit of a Root message past its edit window that shows the
// status of the step already, which delivery does not make either, and an edit the bridge refused as past the window,
// after which the step leaves the Root message as it is when it shows the status already, and otherwise posts it
// again, as delivery does.
const (
	notSentPastWindow = "Not sent: the Root message is past the bridge's edit window and shows this status already, so " +
		"delivery makes no call either."
	refusedSameStatus = "The bridge refused the edit as past its edit window (edit_window_closed); the Root message " +
		"shows this status already, so the step leaves it, as delivery does."
	refusedPastWindow = "The bridge refused the edit as past its edit window (edit_window_closed); the step posts the " +
		"Root message again with a pointer reply under this one, as delivery does."
)

// stepState is what a run keeps of its Root message between its steps (delivery.StepOutcome.State): the last
// thread_ref the bridge returned for it, when it was posted on the business clock, the status it shows, and whether it
// is known to be past its edit window.
type stepState struct {
	ThreadRef      string    `json:"thread_ref,omitempty"`
	PublishedAt    time.Time `json:"published_at"`
	Status         string    `json:"status"`
	PastEditWindow bool      `json:"past_edit_window,omitempty"`
}

// stepSender makes one request of a step for the interactive path, as an adapter whose methods only the path calls:
// Publish a Root message, Update its edit, Reply a Thread reply, each built for the info of the Connection read in the
// call. It keeps the request as a step shows it, the answer and how the call ended.
type stepSender struct {
	adapter *Adapter
	target  Target
	key     string
	post    func(i Info) gen.MessageInput
	edit    func(i Info) gen.MessageContent
	reply   func(i Info, threadRef string) gen.ThreadReplyInput
	view    *delivery.TestRequest
	answer  outbound.Result
	result  Result
	posted  gen.MessagePosted
	replied gen.ThreadReplyPosted
}

var _ delivery.Adapter = (*stepSender)(nil)

// Publish reads the info of the Connection and posts the Root message in the client class of c, with the key.
func (s *stepSender) Publish(ctx context.Context, c delivery.Call, _ delivery.Message) delivery.Outcome {
	i, r, fail := s.adapter.info(ctx, s.target, c)
	if fail != nil {
		s.result = r
		return *fail
	}
	in := s.post(i)
	s.view = postRequest(s.target, s.key, in)
	s.posted, s.answer, s.result = s.target.Conn.Client.postMessage(ctx, c.Class, s.key, in)
	o := s.result.Outcome()
	if s.result.OK() {
		o.MessageID, o.MessageURL = s.posted.MessageId, messages.SafeURL(s.posted.Url.GetOrEmpty())
		o.ThreadRef, o.Replayed = s.posted.ThreadRef.GetOrEmpty(), s.posted.Replayed
	}
	return o
}

// Update reads the info of the Connection and replaces the Root message messageID with the step's envelope in the
// client class of c; an edit refused as gone only for the message's age is OutcomeEditWindowClosed, as in delivery.
func (s *stepSender) Update(ctx context.Context, c delivery.Call, messageID string, _ delivery.Message) delivery.Outcome {
	i, r, fail := s.adapter.info(ctx, s.target, c)
	if fail != nil {
		s.result = r
		return *fail
	}
	in := s.edit(i)
	s.view = editRequest(s.target, messageID, in)
	_, s.answer, s.result = s.target.Conn.Client.editMessage(ctx, c.Class, messageID, in)
	o := s.result.Outcome()
	switch {
	case s.result.OK():
		o.MessageID = messageID
	case s.result.Classification.Class == ClassGone && s.result.Classification.Reason == ReasonEditWindowClosed:
		o.Kind = delivery.OutcomeEditWindowClosed
	}
	return o
}

// Reply reads the info of the Connection and posts the Thread reply under root, with its last thread_ref, in the
// client class of c, with the key.
func (s *stepSender) Reply(ctx context.Context, c delivery.Call, root delivery.Root, _ delivery.Message) delivery.Outcome {
	i, r, fail := s.adapter.info(ctx, s.target, c)
	if fail != nil {
		s.result = r
		return *fail
	}
	in := s.reply(i, root.ThreadAnchorID)
	s.view = replyRequest(s.target, root.MessageID, s.key, in)
	s.replied, s.answer, s.result = s.target.Conn.Client.replyInThread(ctx, c.Class, root.MessageID, s.key, in)
	o := s.result.Outcome()
	if s.result.OK() {
		o.MessageID, o.ThreadRef, o.Replayed = s.replied.MessageId, s.replied.ThreadRef, s.replied.Replayed
	}
	return o
}

// LengthLimit is the protocol's floor; the envelope fits itself to the Connection's limit.
func (s *stepSender) LengthLimit() int { return MinBodyLength }

// stepRun is one step of a run being made: its Tester, Destination, Target and input, the mark of a test in the
// language of the source's Route, the State it started from and changes, its outcome so far, and the link the bridge
// answered for the Root message the step posted.
type stepRun struct {
	t     *Tester
	d     delivery.Destination
	tg    Target
	in    delivery.StepInput
	mark  string
	state stepState
	out   delivery.StepOutcome
	url   string
}

// Step makes the step of in (C-42.FR-2, FR-3): created posts the Root message, an edit step edits it — or, past the
// bridge's edit window, makes no call or posts it again with the pointer reply — and a step with a Thread reply posts
// it under the Root message once the edit succeeded; the first request that fails ends the step. The line "Would
// mention:" of a Loud step stands where its Mentions would: after the mark of the Root message, and among the notices
// of its layout, or first in its reply. A Destination whose Connection cannot be read fails the step's first request,
// which did not leave: the step sent nothing.
func (t *Tester) Step(ctx context.Context, in delivery.StepInput) (delivery.StepOutcome, error) {
	plan, ok := delivery.PlanOf(in.Step)
	if !ok {
		return delivery.StepOutcome{}, errors.New("no step " + in.Step + " of a test run")
	}
	d := in.Destination
	tg, fail := t.Adapter.target(ctx, delivery.Call{Destination: d})
	if fail != nil {
		st, err := delivery.Step(plan.FirstRequest(), *fail, nil, 0)
		return delivery.StepOutcome{MessageRef: in.MessageRef, Requests: []delivery.TestStep{st}}, err
	}
	d.Connection = &tg.Conn.ID
	s := &stepRun{t: t, d: d, tg: tg, in: in, out: delivery.StepOutcome{MessageRef: in.MessageRef}}
	if len(in.State) > 0 {
		if err := json.Unmarshal(in.State, &s.state); err != nil {
			return delivery.StepOutcome{}, fmt.Errorf("read the state of the test run: %w", err)
		}
	}
	m := t.Steps.TestStep(in.Source, in.Step, in.People, messages.MarkupCommonMark, d.PublicID)
	s.mark, s.out.Buttons = messages.TestMark(m.Root.Language), delivery.StepButtons(m, plan)
	would := in.WouldMention
	var err error
	switch plan.Root {
	case delivery.RootCreate:
		ok, err = s.publish(ctx, m.Root, would)
		would = ""
	case delivery.RootEdit:
		if in.MessageRef == "" {
			return delivery.StepOutcome{}, errors.New("the test run has no root message to edit")
		}
		ok, err = s.edit(ctx, m.Root)
	case delivery.RootNone:
	}
	switch {
	case err != nil:
		return delivery.StepOutcome{}, err
	case ok && plan.Reply && m.Reply != nil:
		if err := s.reply(ctx, *m.Reply, would); err != nil {
			return delivery.StepOutcome{}, err
		}
	}
	b, err := json.Marshal(s.state)
	if err != nil {
		return delivery.StepOutcome{}, fmt.Errorf("keep the state of the test run: %w", err)
	}
	s.out.State = b
	return s.out, nil
}

// publish posts the Root message m with the line would — the step created's, or none for a Root message posted again
// past the edit window — and makes it the run's: a new State from its answer, posted now. ok is false when it failed.
func (s *stepRun) publish(ctx context.Context, m messages.Message, would string) (bool, error) {
	snd := &stepSender{adapter: s.t.Adapter, target: s.tg, key: s.key(delivery.RequestMessage),
		post: func(i Info) gen.MessageInput {
			return postInput(gen.Test, s.tg.ChannelID, s.content(m, i, would), false)
		}}
	st, err := s.request(ctx, delivery.RequestMessage, snd, delivery.PublishOp(snd, delivery.Message{}))
	if err != nil || !st.OK() {
		return false, err
	}
	s.out.MessageRef, s.url = snd.posted.MessageId, snd.posted.Url.GetOrEmpty()
	s.state = stepState{ThreadRef: snd.posted.ThreadRef.GetOrEmpty(), PublishedAt: s.in.Now.UTC(), Status: m.Colour}
	return true, nil
}

// edit edits the run's Root message to m as delivery edits a Root message of a bridge with edit windows (C-22.FR-9):
// within the window, the edit; past it — known so, as old as the window less its margin, or refused by the bridge as
// edit_window_closed — no call when m shows the status the message shows, otherwise m posted again and the pointer
// reply under the old message. ok is false when a request failed.
func (s *stepRun) edit(ctx context.Context, m messages.Message) (bool, error) {
	refused := false
	if !s.past(ctx) {
		snd := &stepSender{adapter: s.t.Adapter, target: s.tg,
			edit: func(i Info) gen.MessageContent { return s.content(m, i, "") }}
		st, err := s.request(ctx, delivery.RequestUpdate, snd, delivery.UpdateOp(snd, s.out.MessageRef,
			delivery.Message{}))
		switch {
		case err != nil:
			return false, err
		case snd.result.Classification.Reason != ReasonEditWindowClosed || snd.result.Classification.Class != ClassGone:
			if st.OK() {
				s.state.Status = m.Colour
			}
			return st.OK(), nil
		}
		// The bridge refused the edit for the message's age: the rules of the window decide at once, as in delivery,
		// and the refusal fails nothing.
		refused = true
	}
	s.state.PastEditWindow = true
	same := m.Colour == s.state.Status
	switch last := len(s.out.Requests) - 1; {
	case refused && same:
		s.out.Requests[last].ErrorClass, s.out.Requests[last].Error = delivery.ClassNone, refusedSameStatus
	case refused:
		s.out.Requests[last].ErrorClass, s.out.Requests[last].Error = delivery.ClassNone, refusedPastWindow
	case same:
		s.out.Requests = append(s.out.Requests, delivery.TestStep{Name: delivery.RequestUpdate,
			ErrorClass: delivery.ClassNone, Error: notSentPastWindow})
	}
	if same {
		return true, nil
	}
	old, oldRef := s.out.MessageRef, s.state.ThreadRef
	ok, err := s.publish(ctx, m, "")
	if err != nil || !ok {
		return false, err
	}
	pointer := messages.Message{Kind: messages.KindReply, Language: m.Language, TimeZone: m.TimeZone, Colour: m.Colour,
		Lines:   []string{s.mark, messages.T(m.Language, "reply.pointer", messages.Args{"link": s.link(m)})},
		Buttons: []messages.Button{}}
	snd := s.replier(delivery.RequestPointer, pointer, "")
	st, err := s.request(ctx, delivery.RequestPointer, snd, delivery.ReplyOp(snd,
		delivery.Root{MessageID: old, ThreadAnchorID: oldRef}, delivery.Message{}))
	return err == nil && st.OK(), err
}

// past reports whether the run's Root message is past its bridge's edit window at the step's time: known so, or as old
// as limits.edit_max_age_seconds of the Connection's info less delivery.EditWindowMargin; an info that declares none,
// or cannot be read, gives no window, so that the bridge's own refusal decides.
func (s *stepRun) past(ctx context.Context) bool {
	if s.state.PastEditWindow {
		return true
	}
	window, ok := s.t.Adapter.EditWindow(ctx, delivery.Call{Class: outbound.ClassInteractive, Destination: s.d})
	return ok && !s.state.PublishedAt.IsZero() &&
		!s.in.Now.Before(s.state.PublishedAt.Add(window-delivery.EditWindowMargin))
}

// link is where the pointer reply under a replaced Root message links: the new message's url when it is safe, and
// the Alert Group page otherwise.
func (s *stepRun) link(m messages.Message) string {
	if u := messages.SafeURL(s.url); u != "" {
		return u
	}
	if m.Heading != nil {
		return m.Heading.URL
	}
	return ""
}

// reply posts the Thread reply m of the step with the line would under the run's Root message and its last
// thread_ref, which the answer's replaces; the reply's message id is the step's ReplyRef, which a press on its buttons
// names (C-42.FR-5).
func (s *stepRun) reply(ctx context.Context, m messages.Message, would string) error {
	if s.out.MessageRef == "" {
		return errors.New("the test run has no root message to reply under")
	}
	snd := s.replier(delivery.RequestReply, m, would)
	st, err := s.request(ctx, delivery.RequestReply, snd, delivery.ReplyOp(snd,
		delivery.Root{MessageID: s.out.MessageRef, ThreadAnchorID: s.state.ThreadRef}, delivery.Message{}))
	if err == nil && st.OK() {
		s.state.ThreadRef, s.out.ReplyRef = snd.replied.ThreadRef, snd.replied.MessageId
	}
	return err
}

// replier is the sender of the Thread reply m with the line would, Quiet and without Mentions, under the key of the
// request name: the mark of a test that starts m, then the line would, before the rest of its body.
func (s *stepRun) replier(name string, m messages.Message, would string) *stepSender {
	r := withFooterIn(m, s.tg.Conn.ID)
	var head []string
	if len(r.Lines) > 0 && r.Lines[0] == s.mark {
		r.Lines, head = r.Lines[1:], []string{messages.EscapeCommonMark(s.mark)}
	}
	if would != "" {
		head = append(head, messages.EscapeCommonMark(would))
	}
	return &stepSender{adapter: s.t.Adapter, target: s.tg, key: s.key(name),
		reply: func(i Info, threadRef string) gen.ThreadReplyInput {
			ref := nullable.NewNullNullable[string]()
			if threadRef != "" {
				ref = nullable.NewNullableWithValue(threadRef)
			}
			return gen.ThreadReplyInput{ThreadRef: ref, Body: bodyOf(r, i, head), Buttons: buttonsOf(r, i),
				Mentions: []gen.Mention{}, Notify: false}
		}}
}

// content is the envelope of the Root message m of a step for a bridge whose info is i, with the mark of a test and
// the line would before its body and as the first notices of its layout, its footer naming people by their names.
func (s *stepRun) content(m messages.Message, i Info, would string) gen.MessageContent {
	head, notices := []string{messages.EscapeCommonMark(s.mark)}, []string{s.mark}
	if would != "" {
		head, notices = append(head, messages.EscapeCommonMark(would)), append(notices, would)
	}
	c := content(withFooterIn(m, s.tg.Conn.ID), i, head)
	if c.Layout != nil {
		c.Layout.Notices = append(notices, c.Layout.Notices...)
	}
	return c
}

// key is the idempotency key of the request name of the step (C-22.FR-6): test-<Destination public_id>-<run
// public_id>-<step>-<request>, the same when the step is made again.
func (s *stepRun) key(name string) string {
	return "test-" + s.d.PublicID + "-" + s.in.Run + "-" + s.in.Step + "-" + name
}

// request makes op of snd on the interactive path, limited by the Destination and its Connection, within the budget,
// and adds its request name to the step as a step shows it: the request with the token masked, the answer,
// truncated and masked, and its class — blocked for a request the outbound address policy refused.
func (s *stepRun) request(ctx context.Context, name string, snd *stepSender, op delivery.Op) (delivery.TestStep,
	error) {
	ctx, cancel := context.WithTimeout(ctx, s.t.budget())
	defer cancel()
	start := s.t.real().Now()
	o, err := s.t.Path.Do(ctx, delivery.Subject{Destination: &s.d}, op)
	st, err := delivery.Step(name, o, err, s.t.real().Now().Sub(start))
	if err != nil {
		return delivery.TestStep{}, err
	}
	if snd.result.Blocked {
		st.ErrorClass = delivery.ClassBlocked
	}
	st.Request, st.ResponseStatus = snd.view, snd.answer.Status
	st.ResponseBody = delivery.ResponseText(snd.answer.Body, s.tg.Conn.Client.settings.mask)
	s.out.Requests, s.out.Sent = append(s.out.Requests, st), s.out.Sent || delivery.Left(st)
	return st, nil
}

// editRequest is the editMessage of the message messageID to in as a step shows it: the token masked.
func editRequest(tg Target, messageID string, in gen.MessageContent) *delivery.TestRequest {
	return shownRequest(tg, http.MethodPatch, "/v1/messages/"+Segment(messageID), "", in)
}

// replyRequest is the replyInThread under the message messageID of in under key as a step shows it: the token masked.
func replyRequest(tg Target, messageID, key string, in gen.ThreadReplyInput) *delivery.TestRequest {
	return shownRequest(tg, http.MethodPost, "/v1/messages/"+Segment(messageID)+"/thread-replies", key, in)
}

// shownRequest is a call of the protocol with the body in as a step shows it: the token masked, with the
// Idempotency-Key when key is set.
func shownRequest(tg Target, method, path, key string, in any) *delivery.TestRequest {
	s := tg.Conn.Client.settings
	r := &delivery.TestRequest{Method: method, URL: strings.TrimSuffix(s.BaseURL, "/") + path,
		Headers: [][2]string{{"Authorization", "Bearer " + redacted}, {"Content-Type", "application/json"}}}
	if key != "" {
		r.Headers = append(r.Headers, [2]string{"Idempotency-Key", key})
	}
	if b, err := json.Marshal(in); err == nil {
		body := s.mask(string(b))
		r.Body = &body
	}
	return r
}
