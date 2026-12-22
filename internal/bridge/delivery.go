// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

// ErrNoTarget is a Destination that has no Bridge Connection to post through: its Connection no longer exists, or it
// is not a Bridge Destination.
var ErrNoTarget = errors.New("the destination has no bridge connection")

// Target is where a Bridge Destination posts: its Connection, with the protocol client, and its channel.
type Target struct {
	Conn      Conn
	ChannelID string
}

// Targets find the Target of a Destination by its id — of a deleted Destination too, for its final edit — and the
// Bridge Connection of a Notification gateway by its id, and read the info of a Connection through the InfoCache, again
// past bridge.info_max_age; declared by their consumer, *connections.Service implements them. A Destination without a
// Target, and an id that names no Bridge Connection that is not deleted, are ErrNoTarget.
type Targets interface {
	BridgeTarget(ctx context.Context, destinationID int64) (Target, error)
	BridgeConnection(ctx context.Context, connectionID int64) (Conn, error)
	BridgeInfo(ctx context.Context, conn Conn, class outbound.Class) (Info, Result)
}

// Adapter is the Bridge delivery (C-22.FR-4 to FR-8, ADR-0017): Publish, Update and Reply post, edit and reply as
// envelopes, called by the delivery worker and the interactive path only, in the client class of their Call, with the
// idempotency key of the Call; Check, the Destination check of C-22.FR-3, for the Broken probe; and Notify, the
// Notification gateway of a bridge in the role gateway (C-30.FR-2, FR-5). Each body is fitted to the limit of the
// Destination's Connection, which its info gives. Log takes gateway_notification_sent; nil logs nothing.
type Adapter struct {
	Targets Targets
	Log     *logging.Logger
}

var (
	_ delivery.Adapter      = (*Adapter)(nil)
	_ delivery.Checker      = (*Adapter)(nil)
	_ delivery.Idempotent   = (*Adapter)(nil)
	_ delivery.EditWindowed = (*Adapter)(nil)
	_ delivery.Gateway      = (*Adapter)(nil)
)

// MessageNotGateway is the error of a notification to a bridge whose info does not declare the role gateway.
const MessageNotGateway = "the bridge does not declare the role gateway"

// Notify sends n through sendNotification of its Connection in the client class of c, with the idempotency key of c,
// once the Connection's info, read again past bridge.info_max_age, declares the role gateway; a bridge that does not is
// Fatal without a call, as is an id that names no Bridge Connection (C-30.FR-2), both NotSent, as they never reached
// the gateway (C-30.FR-8). The outcome is classified as a
// delivery's, names the notification in MessageID and says whether the answer was Replayed; its error, the bridge's
// text, has the contact and the text masked, and so has the Request log's record of the request and its answer
// (outbound.WithSecrets). It logs gateway_notification_sent with the Connection, the key and the class of the answer,
// never the contact or the text (C-30.FR-10).
func (a *Adapter) Notify(ctx context.Context, c delivery.Call, n delivery.Notification) delivery.Outcome {
	conn, err := a.Targets.BridgeConnection(ctx, n.Connection)
	switch {
	case errors.Is(err, ErrNoTarget):
		return delivery.Outcome{Kind: delivery.OutcomeFatal, Error: outbound.Untrusted(ErrNoTarget.Error()),
			NotSent: true}
	case err != nil:
		return delivery.Outcome{Kind: delivery.OutcomeTransient,
			Error: "the connection of the gateway could not be read"}
	}
	i, _, fail := a.info(ctx, Target{Conn: conn}, c)
	if fail != nil {
		fail.Error = maskNotification(fail.Error, n)
		return *fail
	}
	if !i.HasRole(RoleGateway) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, Error: MessageNotGateway, NotSent: true}
	}
	in := gen.NotificationInput{Contact: n.Contact, Text: n.Text, Language: gen.NotificationInputLanguage(n.Language)}
	if n.Action != nil {
		in.Action = &gen.NotificationAction{Data: n.Action.Data, Label: n.Action.Label}
	}
	out, r := conn.Client.SendNotification(outbound.WithSecrets(ctx, notificationSecrets(n)...), c.Class, c.Key, in)
	o := r.Outcome()
	o.Error = maskNotification(o.Error, n)
	if r.OK() {
		o.MessageID, o.Replayed = out.NotificationId, out.Replayed
	}
	if a.Log != nil {
		class := string(r.Classification.Class)
		if r.OK() {
			class = "ok"
		}
		a.Log.Log(ctx, logging.GatewayNotificationSent, logging.F("connection", conn.PublicID),
			logging.F("key", c.Key), logging.F("class", class))
	}
	return o
}

// MinMaskedLength is the shortest contact or text of a notification that is masked wherever it stands in a record or
// an answer. A shorter one, such as a contact "+1" or an extension "1234", would mask every occurrence of its
// characters in the record, in its times and ids too; it is masked by its place instead, as the value of a JSON member
// contact or text — in the Request log (internal/requestlog) and in the error of an Outcome (maskNotification).
const MinMaskedLength = 6

// notificationMembers mask the members contact and text of a notification by their place, plain or JSON-escaped,
// whatever their length.
var notificationMembers = outbound.NewMemberMasker("contact", "text")

// notificationSecrets are the contact and the text of n, also as the client cuts the text, which the record of the
// request masks like a Secret, though they are personal data rather than Secrets; those shorter than MinMaskedLength
// are left to the Request log.
func notificationSecrets(n delivery.Notification) []logging.Secret {
	var out []logging.Secret
	for _, v := range notificationForms(n) {
		out = append(out, logging.Secret(v))
	}
	return out
}

// notificationForms are the contact and the text of n, as they are and as the client cuts the text, without those
// shorter than MinMaskedLength characters.
func notificationForms(n delivery.Notification) []string {
	var out []string
	// The client sends the text cut to MaxNotificationText characters, which is what a bridge may echo.
	for _, v := range []string{n.Contact, n.Text, cutText(n.Text, MaxNotificationText)} {
		if utf8.RuneCountInString(v) >= MinMaskedLength && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// maskNotification is the text of a bridge's answer to n with its contact and its text replaced, as they are and as a
// JSON string carries them, the longer first, so that an answer that echoes them, or the request's body, carries
// neither; and with the value of every JSON member contact and text replaced by its place, which masks a contact or a
// text shorter than MinMaskedLength where a JSON document carries it. A short one in free text is kept.
func maskNotification(text outbound.Untrusted, n delivery.Notification) outbound.Untrusted {
	var forms []string
	for _, v := range notificationForms(n) {
		forms = append(forms, v)
		if b, err := json.Marshal(v); err == nil {
			forms = append(forms, string(b[1:len(b)-1]))
		}
	}
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	s := notificationMembers.Mask(string(text))
	for _, f := range forms {
		s = strings.ReplaceAll(s, f, "[redacted]")
	}
	return outbound.Untrusted(s)
}

// LengthLimit is the protocol's floor of limits.max_body_length. Delivery never shortens for a bridge: the adapter
// fits each body to its Connection's limit itself.
func (a *Adapter) LengthLimit() int { return MinBodyLength }

// PublicationKey is the idempotency key of a Publication (C-22.FR-6): pub-<Destination public_id>-<delivery
// id>-<publication>, the same for every retry of it.
func (a *Adapter) PublicationKey(d delivery.Destination, deliveryID, publication int64) string {
	return "pub-" + d.PublicID + "-" + strconv.FormatInt(deliveryID, 10) + "-" + strconv.FormatInt(publication, 10)
}

// ReplyKey is the idempotency key of a Thread reply (C-22.FR-6): reply-<Destination public_id>-<thread reply id>.
func (a *Adapter) ReplyKey(d delivery.Destination, replyID int64) string {
	return "reply-" + d.PublicID + "-" + strconv.FormatInt(replyID, 10)
}

// PointerKey is the idempotency key of the pointer reply under Root message number publication, which a republication
// past the edit window replaced (C-22.FR-9): pointer-<Destination public_id>-<delivery id>-<publication>.
func (a *Adapter) PointerKey(d delivery.Destination, deliveryID, publication int64) string {
	return "pointer-" + d.PublicID + "-" + strconv.FormatInt(deliveryID, 10) + "-" + strconv.FormatInt(publication, 10)
}

// FinalKey is the idempotency key of the final edit of a Root message past its edit window, sent as a Thread reply
// (C-22.FR-9): final-<Destination public_id>-<delivery id>.
func (a *Adapter) FinalKey(d delivery.Destination, deliveryID int64) string {
	return "final-" + d.PublicID + "-" + strconv.FormatInt(deliveryID, 10)
}

// EditWindow is limits.edit_max_age_seconds of the info of the Connection of c's Destination, read again past
// bridge.info_max_age (C-22.FR-9): false when the info declares none (null: edits never expire) or cannot be read, so
// that the bridge's own refusal of an edit as edit_window_closed is what marks a Root message past its window.
func (a *Adapter) EditWindow(ctx context.Context, c delivery.Call) (time.Duration, bool) {
	_, i, fail := a.prepare(ctx, c)
	if fail != nil {
		return 0, false
	}
	n, err := i.Limits.EditMaxAgeSeconds.Get()
	if err != nil {
		return 0, false
	}
	return time.Duration(n) * time.Second, true
}

// Publish posts m as a Root message, or a Storm summary, with the Mentions of a Loud call — their line before its body
// and their entries in `mentions` (C-22.FR-16) — and its footer in the Connection's identity space, whose people are
// markers for a bridge with `native_mentions`; the Owner and the Assignees in the layout of a Root message have the
// refs of their markers' entries while the body carries them (C-29.AC-6, C-32.AC-13). Its outcome names the message,
// its link when the bridge sent a safe one, the Thread the answer named, whether the answer was replayed, the people,
// groups and mentions of everyone whose Mentions the line left out for the body's length and the people it named by
// the plain name, without a marker; a truncated body is delivered.
func (a *Adapter) Publish(ctx context.Context, c delivery.Call, m delivery.Message) delivery.Outcome {
	t, i, fail := a.prepare(ctx, c)
	if fail != nil {
		return *fail
	}
	kind := gen.Root
	if m.Kind == messages.KindStorm {
		kind = gen.StormSummary
	}
	tokens := withTemplateTokens(c, m)
	head, list := mentionsOf(tokens, i)
	m, list, refs := withFooterMention(m, t.Conn.ID, i, list)
	in := postInput(kind, t.ChannelID, content(m, i, head), c.Loudness == groups.Loud)
	in.Mentions = marked(list, in.Body)
	withPeopleRefs(in.Layout, refs, in.Mentions)
	out, r := t.Conn.Client.PostMessage(ctx, c.Class, c.Key, in)
	o := r.Outcome()
	if r.OK() {
		o.MessageID, o.MessageURL = out.MessageId, messages.SafeURL(out.Url.GetOrEmpty())
		o.ThreadRef, o.Replayed = out.ThreadRef.GetOrEmpty(), out.Replayed
		o.LeftOut, o.Plain = leftOut(c, in.Mentions), plainNamed(c)
		o.LeftOutMentions = leftOutMentions(tokens, i, in.Mentions)
	}
	return o
}

// Update replaces the message messageID with the whole envelope of m, Quiet and without Mentions, its footer in the
// Connection's identity space, so that the Owner in its layout has no ref. An edit refused as gone only because of the message's age, with the reason
// edit_window_closed, is OutcomeEditWindowClosed, not a deleted Root message (C-22.FR-8).
func (a *Adapter) Update(ctx context.Context, c delivery.Call, messageID string, m delivery.Message) delivery.Outcome {
	t, i, fail := a.prepare(ctx, c)
	if fail != nil {
		return *fail
	}
	_, r := t.Conn.Client.EditMessage(ctx, c.Class, messageID, content(withFooterIn(m, t.Conn.ID), i, nil))
	o := r.Outcome()
	switch {
	case r.OK():
		o.MessageID = messageID
	case r.Classification.Class == ClassGone && r.Classification.Reason == ReasonEditWindowClosed:
		o.Kind = delivery.OutcomeEditWindowClosed
	}
	return o
}

// Reply posts m into the Thread of root under its last thread_ref, null without one, with the Mentions of a Loud call
// as Publish sends them; its outcome names the reply, the thread_ref the answer returned, whether it was replayed, the
// people, groups and mentions of everyone whose Mentions the line left out and the people it named without a marker. A
// Reminder carries its buttons when the bridge has them.
func (a *Adapter) Reply(ctx context.Context, c delivery.Call, root delivery.Root, m delivery.Message) delivery.Outcome {
	t, i, fail := a.prepare(ctx, c)
	if fail != nil {
		return *fail
	}
	tokens := withTemplateTokens(c, m)
	head, list := mentionsOf(tokens, i)
	in := replyInput(root.ThreadAnchorID, withFooterIn(m, t.Conn.ID), i, head, list, c.Loudness == groups.Loud)
	in.Mentions = marked(in.Mentions, in.Body)
	out, r := t.Conn.Client.ReplyInThread(ctx, c.Class, root.MessageID, c.Key, in)
	o := r.Outcome()
	if r.OK() {
		o.MessageID, o.ThreadRef, o.Replayed = out.MessageId, out.ThreadRef, out.Replayed
		o.LeftOut, o.Plain = leftOut(c, in.Mentions), plainNamed(c)
		o.LeftOutMentions = leftOutMentions(tokens, i, in.Mentions)
	}
	return o
}

// Check runs the Destination check of C-22.FR-3 — one checkChannel, which posts nothing — at once in the client class
// of c: the Broken probe calls it in the delivery class (C-11.FR-9).
func (a *Adapter) Check(ctx context.Context, c delivery.Call) delivery.Outcome {
	t, fail := a.target(ctx, c)
	if fail != nil {
		return *fail
	}
	res, err := CheckDestination(ctx, t.Conn.Client, Direct(c), t.ChannelID)
	if err != nil {
		return delivery.Outcome{Kind: delivery.OutcomeTransient, Error: outbound.Untrusted(err.Error())}
	}
	return res.Outcome
}

// prepare is the Target of the call's Destination and the info of its Connection, or the outcome of a call that cannot
// be made.
func (a *Adapter) prepare(ctx context.Context, c delivery.Call) (Target, Info, *delivery.Outcome) {
	t, fail := a.target(ctx, c)
	if fail != nil {
		return Target{}, Info{}, fail
	}
	i, _, fail := a.info(ctx, t, c)
	if fail != nil {
		return Target{}, Info{}, fail
	}
	if c.CheckConnectionHold != nil {
		if held := c.CheckConnectionHold(ctx); held != nil {
			return Target{}, Info{}, held
		}
	}
	return t, i, nil
}

// info is the info of the Connection of t and how its read ended, or also the outcome of a call that cannot be made:
// an info that cannot be read, without an earlier copy, ends the call as its read classifies it; that read posted
// nothing, so its outcome is never Unanswered.
func (a *Adapter) info(ctx context.Context, t Target, c delivery.Call) (Info, Result, *delivery.Outcome) {
	i, r := a.Targets.BridgeInfo(ctx, t.Conn, c.Class)
	if !r.OK() && i.ProtocolVersion == "" {
		o := r.Outcome()
		o.Unanswered = false
		return Info{}, r, &o
	}
	return i, r, nil
}

// target is the Target of the call's Destination, or the outcome of a call that cannot be made: Fatal without a
// Connection, Transient when it could not be read.
func (a *Adapter) target(ctx context.Context, c delivery.Call) (Target, *delivery.Outcome) {
	t, err := a.Targets.BridgeTarget(ctx, c.Destination.ID)
	switch {
	case errors.Is(err, ErrNoTarget):
		return Target{}, &delivery.Outcome{Kind: delivery.OutcomeFatal, Error: outbound.Untrusted(ErrNoTarget.Error())}
	case err != nil:
		return Target{}, &delivery.Outcome{Kind: delivery.OutcomeTransient,
			Error: "the connection of the destination could not be read"}
	}
	return t, nil
}
