// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/delivery/dbgen"
	"github.com/muster-io/muster/internal/groups"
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

// The names of the requests of a step (TestStep.name): the Root message posted by the step created — or posted again
// past a bridge's edit window — an edit of it, and a Thread reply under it; the pointer reply under a Root message
// that a bridge's edit window replaced; an outgoing webhook's event of the events mode and its "create" and "open
// thread" requests of the template mode, whose "update" and "reply in thread" are update and reply_in_thread; and the
// bot's press of the first button of a Mattermost run's Root message (C-42.FR-5), which fails no step.
const (
	RequestMessage    = "message"
	RequestUpdate     = "update"
	RequestReply      = "reply_in_thread"
	RequestPointer    = "pointer_reply"
	RequestEvent      = "event"
	RequestCreate     = "create"
	RequestOpenThread = "open_thread"
	RequestPress      = "press"
)

// StepPlan is what a step of a run sends, from the lifecycle event it stands for (the Loud and Quiet table, C-09.FR-22,
// C-10.FR-15, C-17.FR-11): the change of the Root message, whether a Thread reply follows it, whether the step is Loud,
// the symbolic Mentions of its event, whom its Test message names after "Would mention:" instead (C-42.FR-4), the
// Loud event of a Route that governs its row (C-36.FR-2), none for a row that stays Loud on every Route, and the
// lifecycle event itself, whose name an outgoing webhook's event and request carry (C-15.FR-2).
type StepPlan struct {
	Root       RootChange
	Reply      bool
	Loud       bool
	Mentions   []string
	GovernedBy groups.Mention
	Event      groups.Event
}

// stepPlans are the plans of the steps: created posts the Root message Loud, as new_alert_group; new_alert, a second
// Alert joining a firing Alert Group, edits it and replies Loud, as new_alerts; acknowledge, snooze, resolve and
// unresolve are Quiet edits; the Reminder is a Loud reply to the Owner; the Takeover a Loud reply naming the previous
// Owner, with the edit to the new Owner. The Loud events of the Route govern created and new_alert; the Reminder and
// the Takeover stay Loud on every Route.
var stepPlans = map[string]StepPlan{
	messages.StepCreated: {Root: RootCreate, Loud: true, Mentions: []string{mentions.KindNewAlertGroup},
		GovernedBy: groups.MentionNewAlertGroup, Event: groups.EventCreated},
	messages.StepNewAlert: {Root: RootEdit, Reply: true, Loud: true, Mentions: []string{mentions.KindNewAlerts},
		GovernedBy: groups.MentionNewAlerts, Event: groups.EventAlertsAdded},
	messages.StepAcknowledge: {Root: RootEdit, Event: groups.EventAcknowledged},
	messages.StepReminder:    {Reply: true, Loud: true, Mentions: []string{mentions.Owner}, Event: groups.EventReminder},
	messages.StepTakeover: {Root: RootEdit, Reply: true, Loud: true, Mentions: []string{mentions.PreviousOwner},
		Event: groups.EventTakeover},
	messages.StepSnooze:    {Root: RootEdit, Event: groups.EventSnoozed},
	messages.StepResolve:   {Root: RootEdit, Event: groups.EventResolved},
	messages.StepUnresolve: {Root: RootEdit, Event: groups.EventUnresolved},
}

// PlanOf is the plan of the step, false for no step of a run.
func PlanOf(step string) (StepPlan, bool) {
	p, ok := stepPlans[step]
	return p, ok
}

// On is the plan on a Route whose Loud events are loud (route.loud_events), as delivery reads them (C-36.FR-2,
// FR-3): a step whose governing Loud event the Route does not list is Quiet and mentions nobody, and sends the same
// messages.
func (p StepPlan) On(loud []string) StepPlan {
	if p.GovernedBy != "" && !lists(loud, p.GovernedBy) {
		p.Loud, p.Mentions = false, nil
	}
	return p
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

// StepInput is one step of a run for a Stepper: the Destination, the run's public_id, the step, its Alert Group as the
// step leaves it (messages.TestStepSource), the people the steps name and who makes the step, the Root message's
// identifier in its messenger once the step created posted it, WouldMention, the line a Loud step writes where its
// Mentions would stand (messages.WouldMentionLine), empty for none, the business time of the step, and State, what
// the Stepper kept after the last step the run made (StepOutcome.State), nil before the first.
type StepInput struct {
	Destination  Destination
	Run          string
	Step         string
	Source       *messages.Source
	People       messages.TestPeople
	Actor        groups.Actor
	MessageRef   string
	WouldMention string
	Now          time.Time
	State        []byte
}

// PostCopy is the id of the automatic copy of the channel post p.PostID of the channel p.ChannelChatID in the
// discussion group p.DiscussionChatID, as the update path of the Connection p.ConnectionID learned it into the copy
// buffer (copies.go): the Thread reply of a step of a Telegram test run goes under it, as a Thread reply of delivery
// does. It is false while the copy is not known, or when the copy known is in another discussion group. It only reads.
func (s *Service) PostCopy(ctx context.Context, p Copy) (int64, bool, error) {
	c, err := s.store.q().GetPostCopy(ctx, dbgen.GetPostCopyParams{OrgID: s.orgID, ConnectionID: p.ConnectionID,
		ChannelChatID: p.ChannelChatID, ChannelMessageID: p.PostID})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return 0, false, nil
	case err != nil:
		return 0, false, fmt.Errorf("read the copy of post %d: %w", p.PostID, err)
	case c.DiscussionChatID != p.DiscussionChatID:
		return 0, false, nil
	}
	return c.CopyMessageID, true, nil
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
// message's identifier — the one the step created posted, or a step posted again past a bridge's edit window, else the
// run's — the buttons the Test message shows after the step, whether it sent anything, which is what the Audit log
// records: false when every request was limited or refused before it left, or failed before any, such as when the
// Destination's Connection could not be read; and State, what the Stepper keeps for the run's next step — a Bridge's
// thread_ref and edit window, an outgoing webhook's extracted values — nil to keep the run's. The run keeps the State of
// a step that succeeded only: a step made again starts from the State of the step before it. ReplyRef is the
// identifier of the Thread reply the step posted, as a press on its buttons names it — the Reminder's "Still on it"
// and "Unack" — empty for none (C-42.FR-5); BotPress the Command of the button the bot pressed itself, when that press
// reached Muster: the first button of a Mattermost run's Root message, which the run records as a press by the bot.
// BotPressedAt is the business time at the callback that received it.
type StepOutcome struct {
	Requests     []TestStep
	MessageRef   string
	ReplyRef     string
	Buttons      []StepButton
	Sent         bool
	State        []byte
	BotPress     string
	BotPressedAt time.Time
}

// OK reports whether the step had requests and each succeeded, the bot's press aside: a press that did not reach
// Muster is shown with why, and posting the Root message again would not make it reach Muster. A step that did not
// succeed is made again by the next call.
func (o StepOutcome) OK() bool {
	return len(o.Requests) > 0 && !slices.ContainsFunc(o.Requests, func(st TestStep) bool {
		return st.Name != RequestPress && !st.OK()
	})
}

// Left reports whether a request that ended as st went out: neither limited nor refused by the outbound address
// policy.
func Left(st TestStep) bool {
	return st.ErrorClass != ClassLimited && st.ErrorClass != ClassBlocked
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
