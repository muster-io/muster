// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
)

// The steps of the step-by-step test of Mattermost Destinations (C-42.FR-2 to FR-4): the step created posts the Root
// message of the run, marked as a test; the later steps edit that post to the state of their step and post their
// Thread replies under it, as delivery would for their lifecycle events, each request through the interactive path.
// A Test message carries no Mention: where a Loud message's Mentions would stand, "Would mention:" names them as plain
// text, so that nobody is notified. Nothing is stored here; the run keeps the post's id.

// StepRenderer renders the messages of a step of a run, declared by its consumer; *messages.Renderer implements it.
type StepRenderer interface {
	TestStep(src *messages.Source, step string, p messages.TestPeople, markup messages.Markup,
		destination string) messages.TestStepMessages
}

// Stepper makes the steps of the test runs of Mattermost Destinations on the interactive path Path, each request
// within Budget (delivery.interactive_budget; zero is delivery.InteractiveBudget), timed on the real clock Real. Waits
// connect the bot's press of the first button of a run's Root message with the callback that receives it, on any
// replica, as for the Destination test (C-16.FR-3); nil makes no press.
type Stepper struct {
	Adapter  *Adapter
	Path     Path
	Renderer StepRenderer
	Waits    *PressWaits
	Budget   time.Duration
	Real     clock.Clock
}

var _ delivery.Stepper = (*Stepper)(nil)

// stepAdapter sends one prepared request of a step for the interactive path, as an adapter whose methods only the
// path calls, and keeps the answer, which the step shows: the post of Publish and Reply, the patch of Update.
type stepAdapter struct {
	client *Client
	post   post
	patch  patch
	answer post
	result Result
}

var _ delivery.Adapter = (*stepAdapter)(nil)

// Publish posts the prepared Root message in the client class of c.
func (a *stepAdapter) Publish(ctx context.Context, c delivery.Call, _ delivery.Message) delivery.Outcome {
	a.answer, a.result = a.client.createPost(ctx, c.Class, a.post)
	return created(a.result, a.answer, "")
}

// Update edits the post messageID to the prepared patch: a 403 is followed by the plain read of the post, as delivery
// classifies an edit.
func (a *stepAdapter) Update(ctx context.Context, c delivery.Call, messageID string, _ delivery.Message) delivery.Outcome {
	a.answer, a.result = a.client.patchPost(ctx, c.Class, messageID, a.patch)
	return edited(ctx, a.client, c.Class, messageID, a.result)
}

// Reply posts the prepared Thread reply in the client class of c.
func (a *stepAdapter) Reply(ctx context.Context, c delivery.Call, _ delivery.Root, _ delivery.Message) delivery.Outcome {
	a.answer, a.result = a.client.createPost(ctx, c.Class, a.post)
	return replied(a.result, a.answer)
}

// LengthLimit is the server's post length limit.
func (a *stepAdapter) LengthLimit() int { return LengthLimit }

// Step makes the step of in (C-42.FR-2, FR-3): created posts the Root message, an edit step patches it, and a step
// with a Thread reply posts it under the Root message once the edit succeeded; the first request that fails ends the
// step. The line "Would mention:" of a Loud step stands where its Mentions would: before the Root message's text, or
// first in its reply. A Destination whose Connection cannot be read fails the step's first request, which did not
// leave: the step sent nothing. Once created posted the Root message, the bot presses its first button, as the
// Destination test does (C-42.FR-5): a press that reached Muster is the step's BotPress, and one that did not is shown
// with why and fails no step. The id of a Thread reply posted is the step's ReplyRef.
func (s *Stepper) Step(ctx context.Context, in delivery.StepInput) (delivery.StepOutcome, error) {
	plan, ok := delivery.PlanOf(in.Step)
	if !ok {
		return delivery.StepOutcome{}, errors.New("no step " + in.Step + " of a test run")
	}
	d := in.Destination
	out := delivery.StepOutcome{MessageRef: in.MessageRef}
	tg, fail := s.Adapter.target(ctx, delivery.Call{Destination: d})
	if fail != nil {
		st, err := delivery.Step(plan.FirstRequest(), *fail, nil, 0)
		out.Requests = []delivery.TestStep{st}
		return out, err
	}
	d.Connection = &tg.ConnectionID
	m := s.Renderer.TestStep(in.Source, in.Step, in.People, messages.MarkupMarkdown, d.PublicID)
	out.Buttons = delivery.StepButtons(m, plan)
	l := s.Adapter.look(delivery.Call{}, tg)
	var would []string
	if line := in.WouldMention; line != "" {
		would = []string{messages.Escaper(l.markup)(line)}
	}
	a := &stepAdapter{client: tg.Client}
	switch plan.Root {
	case delivery.RootCreate:
		a.post = markedPost(rootPost(m.Root, l, would), m.Root.Language, l.limit)
		a.post.ChannelID = tg.ChannelID
		nonce := ""
		if s.Waits != nil || in.Run != "" {
			nonce = newNonce()
			if in.Run != "" {
				nonce += "." + in.Run
			}
			withNonce(a.post, nonce)
		}
		st, err := s.request(ctx, d, tg, delivery.RequestMessage, http.MethodPost, "/api/v4/posts", a.post, a,
			delivery.PublishOp(a, delivery.Message{}))
		if err != nil {
			return delivery.StepOutcome{}, err
		}
		out.Requests, out.Sent = append(out.Requests, st), delivery.Left(st)
		if !st.OK() {
			return out, nil
		}
		out.MessageRef, would = a.answer.ID, nil
		if actions := firstActions(a.post); s.Waits != nil && a.answer.ID != "" && len(actions) > 0 {
			press, at := s.press(ctx, d, tg, a.answer.ID, actions[0].ID, nonce)
			out.Requests = append(out.Requests, press)
			if press.OK() && press.ErrorCode == "" {
				out.BotPress, out.BotPressedAt = m.Root.Buttons[0].Command, at
			}
		}
	case delivery.RootEdit:
		p := markedPost(rootPost(m.Root, l, nil), m.Root.Language, l.limit)
		a.patch = patch{Message: p.Message, Props: p.Props}
		st, err := s.request(ctx, d, tg, delivery.RequestUpdate, http.MethodPut,
			"/api/v4/posts/"+url.PathEscape(in.MessageRef)+"/patch", a.patch, a,
			delivery.UpdateOp(a, in.MessageRef, delivery.Message{}))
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
	a.post = replyPost(*m.Reply, l, would)
	a.post.ChannelID, a.post.RootID = tg.ChannelID, out.MessageRef
	st, err := s.request(ctx, d, tg, delivery.RequestReply, http.MethodPost, "/api/v4/posts", a.post, a,
		delivery.ReplyOp(a, delivery.Root{MessageID: out.MessageRef}, delivery.Message{}))
	if err != nil {
		return delivery.StepOutcome{}, err
	}
	out.Requests, out.Sent = append(out.Requests, st), out.Sent || delivery.Left(st)
	if st.OK() {
		out.ReplyRef = a.answer.ID
	}
	return out, nil
}

// press presses the first button of the Root message postID, with nonce in the context of its buttons,
// through the bot and waits for the callback to report it, as the Destination test does (C-16.FR-3): the request
// press, which says, without pressing, that the bot is unknown while no check has learned it, and, when the press did
// not reach Muster, what to do about it.
func (s *Stepper) press(ctx context.Context, d delivery.Destination, tg Target, postID, actionID, nonce string) (
	delivery.TestStep, time.Time) {
	if tg.BotUserID == "" {
		return delivery.TestStep{Name: delivery.RequestPress, ErrorClass: string(delivery.OutcomeUnknown),
			Error: botUnknown, ErrorCode: delivery.CodeBotUnknown}, time.Time{}
	}
	t := &Tester{Adapter: s.Adapter, Path: s.Path, Waits: s.Waits, Budget: s.Budget, Real: s.Real}
	st, at, err := t.press(ctx, d, tg, postID, actionID, nonce)
	st.Name = delivery.RequestPress
	if err != nil {
		// The Root message was posted. Keep it and its Audit log entry even if the limiter failed or the caller
		// cancelled the press. A path error can contain database details and must never be shown.
		st.ErrorClass, st.Error = string(delivery.OutcomeUnknown), "Muster could not complete the button press."
	}
	return st, at
}

// withNonce puts the nonce of a run's step into the context of every button of p. The suffix names the run for
// a person's press that reaches the callback before the step commits. The bot's press reports the whole nonce.
func withNonce(p post, nonce string) {
	if p.Props == nil {
		return
	}
	for i := range p.Props.Attachments {
		for j := range p.Props.Attachments[i].Actions {
			p.Props.Attachments[i].Actions[j].Integration.Context.Test = nonce
		}
	}
}

// request makes op on the interactive path, limited by d, within the budget, and is its request name as a step shows
// it: method to path of the Target's server with body, masked, and the answer a kept.
func (s *Stepper) request(ctx context.Context, d delivery.Destination, tg Target, name, method, path string, body any,
	a *stepAdapter, op delivery.Op) (delivery.TestStep, error) {
	a.result = Result{}
	ctx, cancel := context.WithTimeout(ctx, s.budget())
	defer cancel()
	start := s.real().Now()
	out, err := s.Path.Do(ctx, delivery.Subject{Destination: &d}, op)
	st, err := delivery.Step(name, out, err, s.real().Now().Sub(start))
	if err != nil {
		return delivery.TestStep{}, err
	}
	st.Request = postRequest(tg, method, path, body)
	st.ResponseStatus, st.ResponseBody = a.result.Status, delivery.ResponseText(a.result.Body, tg.mask)
	return st, nil
}

// markedPost is the Root message p of a test run marked as a test, in the language lang: "🧪 Test message" before the
// title of its attachment and its fallback, as a Test message of C-16 is.
func markedPost(p post, lang string, limit int) post {
	mark := messages.TestMark(lang)
	if p.Props != nil && len(p.Props.Attachments) > 0 && p.Props.Attachments[0].Title != "" {
		a := &p.Props.Attachments[0]
		a.Title = mark + " · " + a.Title
		a.Fallback = cutEnd(mark+" · "+a.Fallback, limit)
	}
	return p
}

func (s *Stepper) budget() time.Duration {
	if s.Budget > 0 {
		return s.Budget
	}
	return delivery.InteractiveBudget
}

func (s *Stepper) real() clock.Clock {
	if s.Real == nil {
		return clock.Real{}
	}
	return s.Real
}
