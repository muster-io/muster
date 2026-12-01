// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"context"
	"slices"

	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
)

// The step-by-step test of a Destination (C-42.FR-2, FR-3): a run makes its eight steps one at a time, each through the
// interactive path as the Test message of C-16 is, and each sends what delivery sends for its lifecycle event to the
// Destination type — the Root message created or edited, a Thread reply, or both, as the Loud and Quiet table says —
// with every request shown masked, as a Destination test shows its steps. A run never reads or writes deliveries,
// Thread replies or webhook events, records nothing in a Timeline and counts no delivery attempt; reconciliation never
// sees its Test messages, and nothing deletes them.

// RootChange is what a step does to the Root message of its run: nothing, creates it, or edits it to its new state.
type RootChange string

// The changes of the Root message of a step.
const (
	RootNone   RootChange = ""
	RootCreate RootChange = "create"
	RootEdit   RootChange = "edit"
)

// The names of the requests of a step (TestStep.name): the Root message posted by the step created, an edit of it,
// and a Thread reply under it.
const (
	RequestMessage = "message"
	RequestUpdate  = "update"
	RequestReply   = "reply_in_thread"
)

// StepPlan is what a step of a run sends, from the lifecycle event it stands for (the Loud and Quiet table, C-09.FR-22,
// C-10.FR-15, C-17.FR-11): the change of the Root message, whether a Thread reply follows it, whether the step is Loud,
// and the symbolic Mentions of its event, whom its Test message names after "Would mention:" instead (C-42.FR-4).
type StepPlan struct {
	Root     RootChange
	Reply    bool
	Loud     bool
	Mentions []string
}

// stepPlans are the plans of the steps: created posts the Root message Loud, as new_alert_group; new_alert, a second
// Alert joining a firing Alert Group, edits it and replies Loud, as new_alerts; acknowledge, snooze, resolve and
// unresolve are Quiet edits; the Reminder is a Loud reply to the Owner; the Takeover a Loud reply naming the previous
// Owner, with the edit to the new Owner.
var stepPlans = map[string]StepPlan{
	messages.StepCreated:     {Root: RootCreate, Loud: true, Mentions: []string{mentions.KindNewAlertGroup}},
	messages.StepNewAlert:    {Root: RootEdit, Reply: true, Loud: true, Mentions: []string{mentions.KindNewAlerts}},
	messages.StepAcknowledge: {Root: RootEdit},
	messages.StepReminder:    {Reply: true, Loud: true, Mentions: []string{mentions.Owner}},
	messages.StepTakeover:    {Root: RootEdit, Reply: true, Loud: true, Mentions: []string{mentions.PreviousOwner}},
	messages.StepSnooze:      {Root: RootEdit},
	messages.StepResolve:     {Root: RootEdit},
	messages.StepUnresolve:   {Root: RootEdit},
}

// PlanOf is the plan of the step, false for no step of a run.
func PlanOf(step string) (StepPlan, bool) {
	p, ok := stepPlans[step]
	return p, ok
}

// FirstRequest is the name of the request the step makes first: the Root message's, or its reply's.
func (p StepPlan) FirstRequest() string {
	switch p.Root {
	case RootCreate:
		return RequestMessage
	case RootEdit:
		return RequestUpdate
	case RootNone:
	}
	return RequestReply
}

// StepInput is one step of a run for a Stepper: the Destination, the step, its Alert Group as the step leaves it
// (messages.TestStepSource), the people the steps name, the Root message's identifier in its messenger once the step
// created posted it, and WouldMention, the line a Loud step writes where its Mentions would stand
// (messages.WouldMentionLine), empty for none.
type StepInput struct {
	Destination  Destination
	Step         string
	Source       *messages.Source
	People       messages.TestPeople
	MessageRef   string
	WouldMention string
}

// StepButton is a button the Test message shows after a step (TestMessageButton): on the Root message or on the step's
// Thread reply.
type StepButton struct {
	Message string
	Command string
	Label   string
}

// Where a button of a step is.
const (
	ButtonOnRoot  = "root"
	ButtonOnReply = "reply"
)

// StepOutcome is a step made or tried: each request in order, masked as a Destination test shows them, the Root
// message's identifier — the one the step created posted, else the run's — and the buttons the Test message shows
// after the step.
type StepOutcome struct {
	Requests   []TestStep
	MessageRef string
	Buttons    []StepButton
}

// OK reports whether the step had requests and each succeeded; a step that did not is made again by the next call.
func (o StepOutcome) OK() bool {
	return len(o.Requests) > 0 && !slices.ContainsFunc(o.Requests, func(st TestStep) bool { return !st.OK() })
}

// Sent reports whether the step sent anything: a request that was not limited, which is what the Audit log records.
func (o StepOutcome) Sent() bool {
	return slices.ContainsFunc(o.Requests, func(st TestStep) bool { return st.ErrorClass != ClassLimited })
}

// Stepper makes the steps of the test runs of one Destination type through the interactive path, each request within
// delivery.interactive_budget (C-42.FR-2, FR-3), stopping at the first that fails, and never with a Mention (FR-4).
// An error is a failure of Muster itself, never of the Destination, whose failures are the requests' classes.
type Stepper interface {
	Step(ctx context.Context, in StepInput) (StepOutcome, error)
}

// StepButtons are the buttons the Test message shows after a step of the plan p whose messages are m: those of its
// Root message, and those of its Thread reply when the step sends one.
func StepButtons(m messages.TestStepMessages, p StepPlan) []StepButton {
	out := make([]StepButton, 0, len(m.Root.Buttons)+2)
	for _, b := range m.Root.Buttons {
		out = append(out, StepButton{Message: ButtonOnRoot, Command: b.Command, Label: b.Label})
	}
	if p.Reply && m.Reply != nil {
		for _, b := range m.Reply.Buttons {
			out = append(out, StepButton{Message: ButtonOnReply, Command: b.Command, Label: b.Label})
		}
	}
	return out
}
