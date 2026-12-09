// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package webhooks

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
)

// The steps of the step-by-step test of outgoing webhooks (C-42.FR-2 to FR-4, C-15.FR-2, FR-3): in the events mode each
// step sends one event — the lifecycle event the step stands for, created, alerts_added, acknowledged, reminder,
// takeover, snoozed, resolved or unresolved — version 1, Quiet, with test: true and the number of the step as its
// sequence, signed like every request, under a webhook-id of the run and the step that a step made again keeps; in the
// template mode the step created sends "create", whose extraction rules give the values that the later steps' "update"
// and "reply in thread" read, as delivery's do, the steps that edit the Root message "update", and the steps with a
// Thread reply "reply in thread" with their event, after "open thread" once when the Destination has it; in the mode
// both the event comes first. Each request goes through the interactive path on the Destination's limiter, and shows
// with every Secret, the Signing secret and the proxy password masked and the values it used shown. A test notifies
// nobody: its events and requests are Quiet, with no Mentions as data, and a template that fails to render ends the
// step with its error. The example people of a run are no Users, so an event names no Owner for them. Nothing is
// stored here; the run keeps the values extracted.

var _ delivery.Stepper = (*Tester)(nil)

// notSentNoReply is the Thread reply of a step that the Destination has no "reply in thread" request for: delivery
// sends it none either.
const notSentNoReply = "Not sent: the Destination has no reply in thread request, so delivery sends it no Thread " +
	"replies either."

// stepState is what a run keeps of the template mode between its steps (delivery.StepOutcome.State): the values the
// extraction rules of "create" and "open thread" found, by name, and whether "open thread" ran.
type stepState struct {
	Values       map[string]string `json:"values,omitempty"`
	ThreadOpened bool              `json:"thread_opened,omitempty"`
}

// Step makes the step of in (C-42.FR-2, FR-3): the event of the events mode, then the requests of the template mode
// that delivery sends for its lifecycle event; the first request that fails ends the step.
func (t *Tester) Step(ctx context.Context, in delivery.StepInput) (delivery.StepOutcome, error) {
	plan, ok := delivery.PlanOf(in.Step)
	if !ok {
		return delivery.StepOutcome{}, errors.New("no step " + in.Step + " of a test run")
	}
	tg, err := t.Adapter.Service.target(ctx, in.Destination.ID)
	if err != nil {
		return delivery.StepOutcome{}, fmt.Errorf("read the outgoing webhook %s: %w", in.Destination.PublicID, err)
	}
	var state stepState
	if len(in.State) > 0 {
		if err := json.Unmarshal(in.State, &state); err != nil {
			return delivery.StepOutcome{}, fmt.Errorf("read the state of the test run: %w", err)
		}
	}
	s := &webhookStep{t: t, in: in, plan: plan, tg: tg, red: newRedactor(tg.all()), state: state,
		out: delivery.StepOutcome{MessageRef: in.MessageRef, Buttons: []delivery.StepButton{}}}
	ok = true
	if tg.events != nil {
		if ok, err = s.event(ctx); err != nil {
			return delivery.StepOutcome{}, err
		}
	}
	if ok && tg.template != nil {
		if err := s.template(ctx); err != nil {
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

// webhookStep is one step of a run being made: its Tester, input, plan and target, the redactor of the target's
// secrets, the State it started from and changes, and its outcome so far.
type webhookStep struct {
	t     *Tester
	in    delivery.StepInput
	plan  delivery.StepPlan
	tg    target
	red   redactor
	state stepState
	out   delivery.StepOutcome
}

// event sends the event of the step in the events mode. ok is false when it failed.
func (s *webhookStep) event(ctx context.Context) (bool, error) {
	body, err := s.t.eventBody(s.in.Source, s.t.actor(ctx, s.in.Actor), s.owner(ctx), string(s.plan.Event),
		int64(messages.TestStepNumber(s.in.Step)), true, s.in.Now)
	if err != nil {
		return false, err
	}
	p, err := s.t.eventRequest(s.tg, body)
	if err != nil {
		return s.add(templateStep(delivery.RequestEvent, s.red, RequestEvents, err)), nil
	}
	p.view = view(p, s.red)
	st, _, err := s.t.send(ctx, s.in.Destination, s.tg, s.red, delivery.RequestEvent, s.eventID(), p, nil)
	if err != nil {
		return false, err
	}
	return s.add(st), nil
}

// owner is the Owner the events of the step name: the User who runs it while they own the Alert Group, by their id,
// name and login; nobody for one of the example people, who are no Users, or when the User cannot be read.
func (s *webhookStep) owner(ctx context.Context) *User {
	src, p := s.in.Source, s.in.People
	if src.Owner == "" || p.ServiceAccount || src.Owner != p.Runner {
		return nil
	}
	a := s.t.actor(ctx, s.in.Actor)
	if a.ID == nil || a.Name == nil || a.Login == nil {
		return nil
	}
	return &User{ID: *a.ID, Name: *a.Name, Login: *a.Login}
}

// eventID is the webhook-id of the event of the step: msg_ and 26 characters of the run and the step, the same when the
// step is made again, so that a receiver drops a duplicate as it drops one of delivery's (C-15.FR-2).
func (s *webhookStep) eventID() string {
	sum := sha256.Sum256([]byte("test-run\x00" + s.in.Destination.PublicID + "\x00" + s.in.Run + "\x00" + s.in.Step))
	return "msg_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:16]))
}

// template sends the requests of the template mode that delivery sends for the step's lifecycle event: "create" for
// the step created, "update" for a step that edits the Root message, and for a step with a Thread reply "open
// thread", once, and "reply in thread" with the event.
func (s *webhookStep) template(ctx context.Context) error {
	tpl := s.tg.template
	ok := true
	var err error
	switch s.plan.Root {
	case delivery.RootCreate:
		ok, err = s.request(ctx, RequestCreate, tpl.Create, "")
	case delivery.RootEdit:
		ok, err = s.request(ctx, RequestUpdate, tpl.Update, "")
	case delivery.RootNone:
	}
	if err != nil || !ok || !s.plan.Reply {
		return err
	}
	if tpl.ReplyInThread == nil {
		s.add(delivery.TestStep{Name: delivery.RequestReply, ErrorClass: delivery.ClassNone, Error: notSentNoReply})
		return nil
	}
	if tpl.OpenThread != nil && !s.state.ThreadOpened {
		if ok, err = s.request(ctx, RequestOpenThread, *tpl.OpenThread, string(s.plan.Event)); err != nil || !ok {
			return err
		}
	}
	_, err = s.request(ctx, RequestReplyInThread, *tpl.ReplyInThread, string(s.plan.Event))
	return err
}

// request renders the request name of the template mode from rt for the step's Alert Group, with the event of a
// Thread reply, the Destination's Secrets and the values extracted so far, Quiet and without Mentions, and sends it; a
// template that fails to render sends nothing and fails the step with its error (C-15.FR-4). The request shows the
// Secrets masked and the values it read. A delivered "create" or "open thread" keeps the values its rules extract —
// the first rule's of "create" names the Root message, as delivery's message id — and "open thread" that it ran. ok
// is false when it failed.
func (s *webhookStep) request(ctx context.Context, name string, rt RequestTemplate, event string) (bool, error) {
	d := s.data(event)
	d.Secrets = s.tg.secrets
	b, err := renderer{sandbox: s.t.Adapter.Sandbox}.request(name, rt, d)
	if err != nil {
		return s.add(templateStep(name, s.red, name, err)), nil
	}
	p := prepared{method: b.method, url: b.url, header: b.header, body: b.body}
	if len(p.body) > 0 && headerValue(p.header, "Content-Type") == "" {
		p.header = append(p.header, [2]string{"Content-Type", "application/json"})
	}
	p.view = view(p, s.red)
	if shown, err := (renderer{sandbox: s.t.Adapter.Sandbox, fill: maskedWith(s.state.Values)}).request(name, rt,
		s.data(event)); err == nil {
		p.view = shownView(shown, s.red)
	}
	var rules []ExtractionRule
	if name == RequestCreate || name == RequestOpenThread {
		rules = rt.Extract
	}
	st, values, err := s.t.send(ctx, s.in.Destination, s.tg, s.red, name, newRequestID(), p, rules)
	if err != nil {
		return false, err
	}
	if !s.add(st) {
		return false, nil
	}
	switch name {
	case RequestCreate:
		s.state.Values = maps.Clone(values)
		s.out.MessageRef = ""
		if len(rules) > 0 {
			s.out.MessageRef = values[rules[0].Name]
		}
	case RequestOpenThread:
		if s.state.Values == nil {
			s.state.Values = map[string]string{}
		}
		maps.Copy(s.state.Values, values)
		s.state.ThreadOpened = true
	}
	return true, nil
}

// data is what the request templates of the step read: its Alert Group in the language of its Route, the values
// extracted so far, and the event of a Thread reply; Quiet, without Mentions, Secrets or a final edit.
func (s *webhookStep) data(event string) RequestData {
	g := s.t.Data.Data(s.in.Source)
	d := dataOf(delivery.RequestState{Language: s.in.Source.Route.Language, Group: &g})
	maps.Copy(d.Response, s.state.Values)
	d.Event = event
	return d
}

// add adds the request st to the step and reports whether it succeeded; a request that never left — a template that
// failed, or one limited or refused before it left — sent nothing.
func (s *webhookStep) add(st delivery.TestStep) bool {
	s.out.Requests = append(s.out.Requests, st)
	s.out.Sent = s.out.Sent || (st.Request != nil && delivery.Left(st))
	return st.OK()
}
