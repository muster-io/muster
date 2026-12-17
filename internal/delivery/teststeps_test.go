// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
)

// TestStepPlans is C-42.FR-2 with the Loud and Quiet table: created posts the Root message Loud for new_alert_group;
// new_alert edits it and replies Loud for new_alerts; acknowledge, snooze, resolve and unresolve are Quiet edits; the
// Reminder replies Loud to the Owner and the Takeover edits and replies Loud to the previous Owner; every step of a run
// has a plan, in their order, and nothing else does. Each stands for the lifecycle event whose name an outgoing
// webhook's event carries (C-15.FR-2): created, alerts_added, acknowledged, reminder, takeover, snoozed, resolved and
// unresolved.
func TestStepPlans(t *testing.T) {
	want := []struct {
		root     delivery.RootChange
		reply    bool
		loud     bool
		mentions []string
		first    string
		event    groups.Event
	}{
		{delivery.RootCreate, false, true, []string{mentions.KindNewAlertGroup}, delivery.RequestMessage,
			groups.EventCreated},
		{delivery.RootEdit, true, true, []string{mentions.KindNewAlerts}, delivery.RequestUpdate,
			groups.EventAlertsAdded},
		{delivery.RootEdit, false, false, nil, delivery.RequestUpdate, groups.EventAcknowledged},
		{delivery.RootNone, true, true, []string{mentions.Owner}, delivery.RequestReply, groups.EventReminder},
		{delivery.RootEdit, true, true, []string{mentions.PreviousOwner}, delivery.RequestUpdate, groups.EventTakeover},
		{delivery.RootEdit, false, false, nil, delivery.RequestUpdate, groups.EventSnoozed},
		{delivery.RootEdit, false, false, nil, delivery.RequestUpdate, groups.EventResolved},
		{delivery.RootEdit, false, false, nil, delivery.RequestUpdate, groups.EventUnresolved},
	}
	for i, step := range messages.TestRunSteps {
		p, ok := delivery.PlanOf(step)
		w := want[i]
		if !ok || p.Root != w.root || p.Reply != w.reply || p.Loud != w.loud || !slices.Equal(p.Mentions, w.mentions) ||
			p.FirstRequest() != w.first || p.Event != w.event {
			t.Errorf("%s: %+v, first request %s", step, p, p.FirstRequest())
		}
	}
	if _, ok := delivery.PlanOf("press"); ok {
		t.Error("a plan of no step")
	}
}

// TestStepOutcome is C-42.FR-3 and FR-10: a step succeeded when it had requests and each did, the bot's press of a
// Mattermost run's Root message aside, which fails no step (C-42.FR-5) — though a press alone is no step that
// succeeded; a request left unless it was limited or refused by the outbound address policy, which is what a stepper
// records as sent.
func TestStepOutcome(t *testing.T) {
	ok := delivery.TestStep{Name: delivery.RequestUpdate, ErrorClass: delivery.ClassNone}
	failed := delivery.TestStep{Name: delivery.RequestReply, ErrorClass: "transient"}
	limited := delivery.TestStep{Name: delivery.RequestMessage, ErrorClass: delivery.ClassLimited}
	blocked := delivery.TestStep{Name: delivery.RequestMessage, ErrorClass: delivery.ClassBlocked}
	notReached := delivery.TestStep{Name: delivery.RequestPress, ErrorClass: "unknown",
		ErrorCode: delivery.CodePressNotReached}
	cases := []struct {
		requests []delivery.TestStep
		ok       bool
	}{
		{nil, false},
		{[]delivery.TestStep{ok}, true},
		{[]delivery.TestStep{ok, failed}, false},
		{[]delivery.TestStep{limited}, false},
		{[]delivery.TestStep{ok, notReached}, true},
		{[]delivery.TestStep{limited, notReached}, false},
	}
	for i, c := range cases {
		if o := (delivery.StepOutcome{Requests: c.requests}); o.OK() != c.ok {
			t.Errorf("case %d: ok %v", i, o.OK())
		}
	}
	if !delivery.Left(ok) || !delivery.Left(failed) || delivery.Left(limited) || delivery.Left(blocked) {
		t.Error("what left")
	}
}

// TestStepPlanOn is C-42.FR-2 with C-36.FR-2 and FR-3: on a Route whose Loud events leave out the one that governs a
// step, the step is Quiet and mentions nobody, with the same messages; the Reminder and the Takeover stay Loud on every
// Route, and a Route listing every Loud event changes nothing.
func TestStepPlanOn(t *testing.T) {
	none := []string{}
	for _, step := range messages.TestRunSteps {
		p, _ := delivery.PlanOf(step)
		on := p.On(none)
		governed := step == messages.StepCreated || step == messages.StepNewAlert
		if governed && (on.Loud || on.Mentions != nil || on.Root != p.Root || on.Reply != p.Reply) {
			t.Errorf("%s on a quiet route: %+v", step, on)
		}
		if !governed && (on.Loud != p.Loud || !slices.Equal(on.Mentions, p.Mentions)) {
			t.Errorf("%s changed on a quiet route: %+v", step, on)
		}
		if all := p.On(mentions.Events); all.Loud != p.Loud || !slices.Equal(all.Mentions, p.Mentions) {
			t.Errorf("%s on a route with every loud event: %+v", step, all)
		}
	}
	created, _ := delivery.PlanOf(messages.StepCreated)
	if !created.On([]string{mentions.KindNewAlertGroup}).Loud || created.On([]string{mentions.KindNewAlerts}).Loud {
		t.Error("created follows new_alert_group alone")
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

// TestPostCopy is C-42.FR-2 for a Telegram run: the Thread reply of a step goes under the copy of its post that the
// update path learned into the copy buffer, read without a lock and without writing; a copy not yet learned, of
// another Organization or in another discussion group is none, and a failed read is an error.
func TestPostCopy(t *testing.T) {
	e := telegramEnv(t)
	key := delivery.Copy{ConnectionID: connID, ChannelChatID: tgChannel, PostID: 777, DiscussionChatID: tgGroup}
	if id, ok, err := e.svc.PostCopy(t.Context(), key); id != 0 || ok || err != nil {
		t.Fatalf("not learned: %d %v %v", id, ok, err)
	}
	if err := e.svc.LearnCopy(t.Context(), delivery.Copy{ConnectionID: connID, ChannelChatID: tgChannel, PostID: 777,
		DiscussionChatID: tgGroup, CopyID: tgCopy, LearnedFrom: delivery.LearnedFromAutomaticForward}); err != nil {
		t.Fatal(err)
	}
	locks := len(e.db.postLocks)
	if id, ok, err := e.svc.PostCopy(t.Context(), key); id != tgCopy || !ok || err != nil ||
		len(e.db.postLocks) != locks {
		t.Errorf("learned: %d %v %v", id, ok, err)
	}
	other := key
	other.DiscussionChatID = -42
	if _, ok, err := e.svc.PostCopy(t.Context(), other); ok || err != nil {
		t.Errorf("another discussion group: %v %v", ok, err)
	}
	e.db.copies[copyKey{connID, tgChannel, 778}] = &fakeCopy{org: orgID + 1, discussion: tgGroup, copyID: 5}
	key.PostID = 778
	if _, ok, err := e.svc.PostCopy(t.Context(), key); ok || err != nil {
		t.Errorf("another organization: %v %v", ok, err)
	}
	e.db.fail["GetPostCopy"] = errBoom
	if _, _, err := e.svc.PostCopy(t.Context(), key); !errors.Is(err, errBoom) {
		t.Errorf("failed read: %v", err)
	}
}
