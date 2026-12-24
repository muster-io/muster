// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

// ErrNoTarget is a Destination that has no Telegram Connection to send through: it, or its Connection, no longer
// exists, or it is not a Telegram Destination.
var ErrNoTarget = errors.New("the destination has no telegram connection")

// errNoGroup is a Thread reply of a Destination whose discussion group is not known.
const errNoGroup = "the discussion group of the destination is not known; run its Destination check"

// Target is where a Telegram Destination sends: the client of its Connection and the Connection's id; the channel as
// entered, and the numeric ids of the channel and of its discussion group that its Destination check learned, 0 when
// unknown.
type Target struct {
	Client       *Client
	ConnectionID int64
	Channel      string
	ChannelID    int64
	GroupID      int64
}

// channel is the chat that Root messages go to: the channel's numeric id once known, otherwise as entered.
func (t Target) channel() string {
	if t.ChannelID != 0 {
		return strconv.FormatInt(t.ChannelID, 10)
	}
	return t.Channel
}

// Targets find the Target of a Destination by its id, declared by their consumer; *connections.Service implements
// them. A Destination without one is ErrNoTarget.
type Targets interface {
	TelegramTarget(ctx context.Context, destinationID int64) (Target, error)
}

// ChatHolds keeps Telegram's RetryAfter across all replicas and all chats of a Connection.
type ChatHolds interface {
	TelegramHold(context.Context, int64, string) (delivery.Outcome, error)
	TelegramLimited(context.Context, int64, string, delivery.Outcome) (delivery.Outcome, error)
}

// Adapter is the delivery adapter of Telegram Destinations (C-11.FR-7, C-14): Publish and Update of Root messages as
// channel posts, Reply into the comment Thread in the discussion group, called by the delivery worker and the
// interactive path only, in the client class of their Call; and Check, the Destination check of C-14.FR-14 for the
// Broken probe. Clock is the real clock of the window in which two 429s of a Connection hold all of it; nil is the
// system's.
type Adapter struct {
	Conns   ConnLookup
	Holds   ChatHolds
	Targets Targets
	Clock   clock.Clock

	limits limits
}

var (
	_ delivery.Adapter = (*Adapter)(nil)
	_ delivery.Checker = (*Adapter)(nil)
)

// LengthLimit is the longest message, which a Root message is shortened to (C-14.FR-13).
func (a *Adapter) LengthLimit() int { return LengthLimit }

// Markup is the markup of Telegram messages.
func (a *Adapter) Markup() messages.Markup { return messages.MarkupHTML }

// Publish creates the Root message m as a channel post with its keyboard (C-14.FR-2, FR-16): the Mentions of a Loud
// call after its heading, and disable_notification on a Quiet one (C-14.FR-6, F-012). The channel carries only Root
// messages and Storm summaries; Muster never replies inside it (F-015).
func (a *Adapter) Publish(ctx context.Context, c delivery.Call, m delivery.Message) delivery.Outcome {
	t, fail := a.target(ctx, c)
	if fail != nil {
		return *fail
	}
	out, left, fail := a.prepared(c, m, chatRef(t.channel()), 0, nil)
	if fail != nil {
		return *fail
	}
	chat := fmt.Sprint(out.ChatID)
	if held := a.held(ctx, t, chat); held != nil {
		return *held
	}
	sent, r := t.Client.sendMessage(ctx, c.Class, out)
	o := a.sent(ctx, t, chat, r, sent)
	if o.Kind == delivery.OutcomeOK {
		o.LeftOut = left
	}
	return o
}

// Update edits the Root message messageID to m, always with the whole keyboard of its new state (C-14.FR-15, F-011),
// which an empty one removes on purpose. An edit notifies nobody and mentions nobody (F-012). It never waits for a
// press: the delivery worker calls it only when no update of the Connection is being handled, and reschedules the edit
// otherwise, so that a press is answered before the edit its Command causes (C-14.FR-5, AC-18).
func (a *Adapter) Update(ctx context.Context, c delivery.Call, messageID string, m delivery.Message) delivery.Outcome {
	t, fail := a.target(ctx, c)
	if fail != nil {
		return *fail
	}
	id, err := strconv.ParseInt(messageID, 10, 64)
	if err != nil || id <= 0 {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown,
			Error: outbound.Untrusted("the root message id " + strconv.Quote(messageID) + " is not a Telegram message id")}
	}
	out, _, fail := a.prepared(c, m, chatRef(t.channel()), id, nil)
	if fail != nil {
		return *fail
	}
	if held := a.held(ctx, t, t.channel()); held != nil {
		return *held
	}
	_, r := t.Client.editMessageText(ctx, c.Class, out)
	o := a.outcome(ctx, t, t.channel(), r)
	if o.Kind == delivery.OutcomeOK {
		o.MessageID = messageID
	}
	return o
}

// Reply sends m into the Thread of root in the discussion group (C-14.FR-3): a reply to the post's automatic copy while
// the Thread is attached, which makes it a comment under the post (F-007); a reply to the last link of an unattached
// chain; or, as the first link of a chain, no reply at all. Muster never replies inside the channel (F-015). The
// Mentions of a Loud call come first, and only a Loud one carries them (C-12.FR-8); a Quiet one carries
// disable_notification (C-14.FR-6, F-012). A reply to a copy or link that is gone is refused, as a lost Thread (F-008).
// A Reminder carries the keyboard "Still on it" and "Unack" on one row (C-14.FR-4), which is never edited: a reply is
// sent once, and a key rotation re-signs Root messages only.
func (a *Adapter) Reply(ctx context.Context, c delivery.Call, root delivery.Root, m delivery.Message) delivery.Outcome {
	t, fail := a.target(ctx, c)
	if fail != nil {
		return *fail
	}
	if t.GroupID == 0 || t.GroupID == t.ChannelID {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, Error: errNoGroup}
	}
	to := root.ThreadAnchorID
	if to == "" {
		to = root.ChainLastID
	}
	var reply *replyParameters
	if to != "" {
		id, err := strconv.ParseInt(to, 10, 64)
		if err != nil || id <= 0 {
			return delivery.Outcome{Kind: delivery.OutcomeUnknown,
				Error: outbound.Untrusted("the thread message id " + strconv.Quote(to) + " is not a Telegram message id")}
		}
		reply = &replyParameters{MessageID: id}
	}
	out, left, fail := a.prepared(c, m, t.GroupID, 0, reply)
	if fail != nil {
		return *fail
	}
	chat := fmt.Sprint(out.ChatID)
	if held := a.held(ctx, t, chat); held != nil {
		return *held
	}
	sent, r := t.Client.sendMessage(ctx, c.Class, out)
	o := a.sent(ctx, t, chat, r, sent)
	if o.Kind == delivery.OutcomeOK {
		o.LeftOut = left
	}
	return o
}

// Check runs the Destination check of C-14.FR-14 at once, in the client class of c: the Broken probe calls it in the
// delivery class. A check that finds another channel or discussion group than the stored ones fails with
// MessageMoved, so that the probe does not end a Broken state that the next send would start again.
func (a *Adapter) Check(ctx context.Context, c delivery.Call) delivery.Outcome {
	t, fail := a.target(ctx, c)
	if fail != nil {
		return *fail
	}
	res, _ := CheckDestination(ctx, t.Client, Direct(c), t.Channel) // Direct never refuses a request
	if res.Moved(t.ChannelID, t.GroupID) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, Error: MessageMoved}
	}
	return res.Outcome
}

// message is m laid out for the call: HTML, or plain text after the messenger rejected the markup, within
// LengthLimit, with its keyboard.
func (a *Adapter) message(c delivery.Call, w writer, m delivery.Message, mentioned string) outgoing {
	out := outgoing{Text: fit(m, w, mentioned, LengthLimit), ReplyMarkup: keyboard(m.Buttons),
		LinkPreview: linkPreview{IsDisabled: true}}
	if !c.Plain {
		out.ParseMode = "HTML"
	}
	return out
}

// A message number is meaningful only in its chat. A username may
// resolve to a numeric chat that the Destination has not yet learned.
func (a *Adapter) sent(ctx context.Context, t Target, chat string, r Result, m sentMessage) delivery.Outcome {
	o := a.outcome(ctx, t, chat, r)
	switch {
	case o.Kind != delivery.OutcomeOK:
		return o
	case m.MessageID <= 0:
		return delivery.Outcome{Kind: delivery.OutcomeUnknown, Error: "the message was answered without its id"}
	case m.Chat.ID == 0:
		return delivery.Outcome{Kind: delivery.OutcomeUnknown, Error: "the message was answered without its chat id"}
	}
	if id, err := strconv.ParseInt(chat, 10, 64); err == nil && m.Chat.ID != id {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown, Error: "Telegram answered with a different chat"}
	}
	o.MessageID, o.MessageURL = strconv.FormatInt(m.MessageID, 10), permalink(m.Chat, m.MessageID)
	return o
}

func (a *Adapter) held(ctx context.Context, t Target, chat string) *delivery.Outcome {
	return heldChat(ctx, a.Holds, t.ConnectionID, chat)
}

// heldChat checks the chat and Connection just before HTTP, including for
// Account link replies. A hold on another replica is a wait, never a new 429.
func heldChat(ctx context.Context, holds ChatHolds, connection int64, chat string) *delivery.Outcome {
	if holds == nil {
		return nil
	}
	held, err := holds.TelegramHold(ctx, connection, chat)
	if err != nil {
		return &delivery.Outcome{Kind: delivery.OutcomeTransient, Error: "could not read the Telegram chat hold"}
	}
	if held.Kind == delivery.OutcomeRetryAfter {
		held.Error = "Telegram chat is rate limited"
		return &held
	}
	return nil
}

// outcome classifies a send or edit. Every replica counts distinct chats, including
// the private ones that delivery records during settlement under their leases.
func (a *Adapter) outcome(ctx context.Context, t Target, chat string, r Result) delivery.Outcome {
	o := classify(r)
	if o.Kind != delivery.OutcomeRetryAfter {
		return o
	}
	if a.Holds == nil {
		o.Scope = a.limits.scope(a.Clock, t.ConnectionID, chat)
		return o
	}
	return recordChatHold(ctx, a.Holds, t.ConnectionID, chat, o)
}

func recordChatHold(ctx context.Context, holds ChatHolds, connection int64, chat string, o delivery.Outcome) delivery.Outcome {
	// Telegram already answered. As in Interactive.Do, preserve the hold even if
	// the caller's budget ends while the Connection bucket is locked.
	hold, cancel := context.WithTimeout(context.WithoutCancel(ctx), CallTimeout)
	defer cancel()
	o, err := holds.TelegramLimited(hold, connection, chat, o)
	if err != nil {
		o.Error = "could not record the Telegram chat hold"
	}
	return o
}

// target is the Target of the call's Destination, or the outcome of a call that cannot be made: Fatal without a
// Connection, Transient when it could not be read.
func (a *Adapter) target(ctx context.Context, c delivery.Call) (Target, *delivery.Outcome) {
	t, err := a.Targets.TelegramTarget(ctx, c.Destination.ID)
	switch {
	case errors.Is(err, ErrNoTarget):
		return Target{}, &delivery.Outcome{Kind: delivery.OutcomeFatal, Error: outbound.Untrusted(ErrNoTarget.Error())}
	case err != nil:
		return Target{}, &delivery.Outcome{Kind: delivery.OutcomeTransient,
			Error: "the connection of the destination could not be read"}
	}
	if d := c.Destination; d.TelegramChannel != 0 || d.TelegramDiscussion != 0 {
		if d.Connection == nil || *d.Connection != t.ConnectionID || t.ChannelID != d.TelegramChannel || t.GroupID != d.TelegramDiscussion {
			return Target{}, &delivery.Outcome{Kind: delivery.OutcomeTransient, NotSent: true, TelegramAddressChanged: true, Error: MessageMoved}
		}
	}
	return t, nil
}

// permalink is the link to the message id in the chat: by the username of a public chat, otherwise by the chat's id
// without its -100 prefix, which opens for its members.
func permalink(chat Chat, id int64) string {
	if chat.Username != "" {
		return "https://t.me/" + chat.Username + "/" + strconv.FormatInt(id, 10)
	}
	if inner, ok := strings.CutPrefix(strconv.FormatInt(chat.ID, 10), "-100"); ok && inner != "" {
		return "https://t.me/c/" + inner + "/" + strconv.FormatInt(id, 10)
	}
	return ""
}

// Project at the last possible point. The visible content of a Loud
// post, an edit and a reply can differ even for the same stored input.
func (a *Adapter) prepared(c delivery.Call, m delivery.Message, chat any, edit int64, reply *replyParameters) (outgoing, []string, *delivery.Outcome) {
	w := writer{plain: c.Plain}
	mentioned := ""
	if edit == 0 && c.Loudness == groups.Loud {
		mentioned = mentionText(c.Targets, w)
	}
	address := func(out outgoing) outgoing {
		out.ChatID, out.MessageID, out.ReplyParameters = chat, edit, reply
		if edit == 0 {
			out.DisableNotification = c.Loudness != groups.Loud
			if len(out.ReplyMarkup.InlineKeyboard) == 0 {
				out.ReplyMarkup = nil
			}
		}
		return out
	}
	if !m.HasProfile() {
		return address(a.message(c, w, m, mentioned)), nil, nil
	}
	var wire outgoing
	var last messages.Message
	_, budget, err := m.ProjectProfile(messages.ProfileRequest{Format: messages.MarkupHTML, NativePayload: func(p messages.ProfilePreview) messages.ProfilePayload {
		last = p.Message
		wire = address(profileMessage(last, w, mentioned, false, true))
		return measuredMessage(wire, last, true)
	}})
	if err == nil {
		return wire, nil, nil
	}
	if budget.Minimum && mentioned != "" {
		// Only the protected minimum remains. Never cut through a user
		// link or reintroduce any of the optional content just discarded.
		head, left := remainingMentions(last, w, c.Targets)
		wire = address(profileMessage(last, w, head, false, true))
		if messages.MeasureProfile(messages.MarkupHTML, 0, measuredMessage(wire, last, true)).Fits {
			return wire, left, nil
		}
	}
	return outgoing{}, nil, &delivery.Outcome{Kind: delivery.OutcomeUnknown, NotSent: true, Error: "the Message profile cannot fit this Telegram message"}
}

// remainingMentions spends only the space after the required text and
// Lead. Preserve the order of complete user links and report all omitted
// people to delivery for message_too_long and Page settlement.
func remainingMentions(m messages.Message, w writer, targets []mentions.Target) (string, []string) {
	base := profileMessage(m, w, "", false, true)
	measure := func(text string) int {
		if w.plain {
			return length(text)
		}
		return messages.MeasureProfile(messages.MarkupHTML, 0, messages.ProfilePayload{Body: text}).Used
	}
	room := LengthLimit - measure(base.Text) - measure(m.MentionLine([]string{""}, " ", w.esc))
	if base.Text != "" {
		room--
	}
	var kept, left []string
	seen := map[string]bool{}
	for _, target := range targets {
		part := mentionText([]mentions.Target{target}, w)
		if part == "" || seen[part] {
			continue
		}
		size := measure(part)
		if size > room {
			left = append(left, target.User.PublicID)
			continue
		}
		seen[part] = true
		room -= size + 1
		kept = append(kept, part)
	}
	return strings.Join(kept, " "), left
}
