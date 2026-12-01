// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery_test

import (
	"slices"
	"testing"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
)

// TestStepPlans is C-42.FR-2 with the Loud and Quiet table: created posts the Root message Loud for new_alert_group;
// new_alert edits it and replies Loud for new_alerts; acknowledge, snooze, resolve and unresolve are Quiet edits; the
// Reminder replies Loud to the Owner and the Takeover edits and replies Loud to the previous Owner; every step of a run
// has a plan, in their order, and nothing else does.
func TestStepPlans(t *testing.T) {
	want := []struct {
		root     delivery.RootChange
		reply    bool
		loud     bool
		mentions []string
		first    string
	}{
		{delivery.RootCreate, false, true, []string{mentions.KindNewAlertGroup}, delivery.RequestMessage},
		{delivery.RootEdit, true, true, []string{mentions.KindNewAlerts}, delivery.RequestUpdate},
		{delivery.RootEdit, false, false, nil, delivery.RequestUpdate},
		{delivery.RootNone, true, true, []string{mentions.Owner}, delivery.RequestReply},
		{delivery.RootEdit, true, true, []string{mentions.PreviousOwner}, delivery.RequestUpdate},
		{delivery.RootEdit, false, false, nil, delivery.RequestUpdate},
		{delivery.RootEdit, false, false, nil, delivery.RequestUpdate},
		{delivery.RootEdit, false, false, nil, delivery.RequestUpdate},
	}
	for i, step := range messages.TestRunSteps {
		p, ok := delivery.PlanOf(step)
		w := want[i]
		if !ok || p.Root != w.root || p.Reply != w.reply || p.Loud != w.loud || !slices.Equal(p.Mentions, w.mentions) ||
			p.FirstRequest() != w.first {
			t.Errorf("%s: %+v, first request %s", step, p, p.FirstRequest())
		}
	}
	if _, ok := delivery.PlanOf("press"); ok {
		t.Error("a plan of no step")
	}
}

// TestStepOutcome is C-42.FR-3 and FR-10: a step succeeded when it had requests and each did; it sent something unless
// every request was limited, which is what the Audit log records.
func TestStepOutcome(t *testing.T) {
	ok := delivery.TestStep{Name: delivery.RequestUpdate, ErrorClass: delivery.ClassNone}
	failed := delivery.TestStep{Name: delivery.RequestReply, ErrorClass: "transient"}
	limited := delivery.TestStep{Name: delivery.RequestMessage, ErrorClass: delivery.ClassLimited}
	cases := []struct {
		requests []delivery.TestStep
		ok, sent bool
	}{
		{nil, false, false},
		{[]delivery.TestStep{ok}, true, true},
		{[]delivery.TestStep{ok, failed}, false, true},
		{[]delivery.TestStep{limited}, false, false},
		{[]delivery.TestStep{failed}, false, true},
	}
	for i, c := range cases {
		o := delivery.StepOutcome{Requests: c.requests}
		if o.OK() != c.ok || o.Sent() != c.sent {
			t.Errorf("case %d: ok %v, sent %v", i, o.OK(), o.Sent())
		}
	}
}

// TestStepButtons is C-42.FR-5: the buttons of a step's result are those of its Root message and, when the step
// replies, those of its reply.
func TestStepButtons(t *testing.T) {
	m := messages.TestStepMessages{Root: messages.Message{Buttons: []messages.Button{{Command: "unacknowledge",
		Label: "Unack"}}}, Reply: &messages.Message{Buttons: []messages.Button{{Command: "still_on_it",
		Label: "Still on it"}}}}
	reminder, _ := delivery.PlanOf(messages.StepReminder)
	got := delivery.StepButtons(m, reminder)
	if len(got) != 2 || got[0] != (delivery.StepButton{Message: delivery.ButtonOnRoot, Command: "unacknowledge",
		Label: "Unack"}) || got[1].Message != delivery.ButtonOnReply || got[1].Command != "still_on_it" {
		t.Errorf("reminder %+v", got)
	}
	ack, _ := delivery.PlanOf(messages.StepAcknowledge)
	if got := delivery.StepButtons(m, ack); len(got) != 1 {
		t.Errorf("acknowledge %+v", got)
	}
	if got := delivery.StepButtons(messages.TestStepMessages{}, ack); got == nil || len(got) != 0 {
		t.Errorf("none %+v", got)
	}
}
