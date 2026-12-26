// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package delivery

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

// Interactive is the interactive path (C-11.FR-2, ADR-0005): the one way a call that a person waits for — an answer to
// a button press, an ephemeral or account-linking message, a check or a test started by a person — reaches a
// messenger. It takes a token from the same limiters as the delivery worker, polling them during its budget, and
// since a delivery without a token waits TokenMargin past the time its tokens are due, it takes the next token ahead
// of waiting deliveries. It never queues and never writes deliveries or Thread replies; it calls in the interactive
// client class. The Broken probe never uses it (S-035).
type Interactive struct {
	OrgID int64
	Store *Store
	// Clocks: the limiters follow the business clock, the budget the real clock.
	Clocks clock.Clocks
	// Budget is delivery.interactive_budget; zero is InteractiveBudget.
	Budget time.Duration
	// Sleep waits for d unless ctx ends first, and reports whether the whole wait passed; nil sleeps on the real
	// clock.
	Sleep func(ctx context.Context, d time.Duration) bool
}

// pollStep is the shortest wait between two polls of the limiters.
const pollStep = 10 * time.Millisecond

// Subject is what an interactive call is limited by: a Destination with its Connection, or a Connection alone.
// NoLimiter says explicitly that the call has no limiter, as the check of a draft of a Connection that is not saved
// (C-13.FR-14); it names neither, and the zero Subject stays an error.
type Subject struct {
	Destination *Destination
	Connection  *int64
	NoLimiter   bool
}

// LimitedError is an interactive call that found no limiter token within the budget: nothing was sent, and a token
// is due after RetryAfter. The API answers it with 503 interactive-budget-exhausted and Retry-After, a Destination
// test records the error class limited (S-047).
type LimitedError struct {
	RetryAfter time.Duration
}

func (e *LimitedError) Error() string {
	return fmt.Sprintf("no limiter token was free within the interactive budget; retry after %s", e.RetryAfter)
}

// Seconds is the wait in whole seconds, rounded up, at least 1, for Retry-After.
func (e *LimitedError) Seconds() int {
	return max(int(math.Ceil(e.RetryAfter.Seconds())), 1)
}

// Op is one interactive call. A send or an edit is an adapter call made here, in interactive.go, so that lint 3 allows
// it nowhere else: PublishOp, UpdateOp and ReplyOp. CheckOp is an adapter's Destination check, and ReadOp a read that
// changes no message, such as a Connection check or a channel list, whose answer its function keeps. AnswerOp answers
// a press privately and DirectOp is a bot's message to one person; neither touches a Root message or a Thread reply.
// NotifyOp is a notification through a Notification gateway, a call of the gateway made here for the same reason.
type Op interface {
	call(ctx context.Context, c Call) Outcome
}

type readOp func(ctx context.Context, c Call) Outcome

func (f readOp) call(ctx context.Context, c Call) Outcome { return f(ctx, c) }

// ReadOp is a read that sends and edits nothing; a messenger send or edit inside read is still refused by lint 3.
func ReadOp(read func(ctx context.Context, c Call) Outcome) Op { return readOp(read) }

type checkOp struct{ checker Checker }

func (o checkOp) call(ctx context.Context, c Call) Outcome { return o.checker.Check(ctx, c) }

// CheckOp is the Destination check of an adapter (C-13.FR-10, C-14.FR-14).
func CheckOp(ch Checker) Op { return checkOp{checker: ch} }

type publishOp struct {
	adapter Adapter
	message Message
}

func (o publishOp) call(ctx context.Context, c Call) Outcome {
	return o.adapter.Publish(ctx, c, o.message)
}

// PublishOp sends m as a new message through a.
func PublishOp(a Adapter, m Message) Op { return publishOp{adapter: a, message: m} }

// Editor uses the client of the target check, never a second lookup by
// Destination. These writes have no delivery row, fallback or retry.
type Editor interface {
	PublishEditorRoot(context.Context, EditorRoot) Outcome
	UpdateEditorRoot(context.Context, string, EditorRoot) Outcome
	PublishEditorReply(context.Context, EditorReply) Outcome
	UpdateEditorReply(context.Context, string, EditorReply) Outcome
	RemoveEditorMessage(context.Context, EditorRemoval) Outcome
}

// EditorRoot is the rendered draft and its checked address. Key is the
// server-issued operation ID used as the creation key by Bridge.
type EditorRoot struct {
	Message            Message
	ChatID, BotID, Key string
	Version, PublicURL string
}

// EditorReply carries the confirmed publication and the exact Thread
// reference. Telegram alone addresses a different chat. Bridge may
// return its first reference on publication of the first reply.
type EditorReply struct {
	EditorRoot
	ParentID, ThreadRef, DiscussionChatID string
}

// EditorRemoval names a single confirmed post. ChatID is the publication
// channel. A discussion copy refers back to that publication, a comment
// refers to the copy. Local message IDs are scoped to the respective chat.
type EditorRemoval struct {
	ChatID, BotID, MessageID              string
	ParentID, ThreadRef, DiscussionChatID string
	DiscussionCopy                        bool
}

type editorRemovalOp struct {
	editor  Editor
	address EditorRemoval
}

// RemoveEditorMessageOp removes one known post, never its Thread.
func RemoveEditorMessageOp(editor Editor, address EditorRemoval) Op {
	return editorRemovalOp{editor: editor, address: address}
}

func (o editorRemovalOp) call(ctx context.Context, _ Call) Outcome {
	a := o.address
	valid := a.ChatID != "" && a.BotID != "" && a.MessageID != "" && a.ChatID != a.DiscussionChatID
	switch {
	case a.ParentID == "":
		valid = valid && a.ThreadRef == "" && a.DiscussionChatID == "" && !a.DiscussionCopy
	case a.DiscussionCopy:
		valid = valid && a.DiscussionChatID != "" && a.ThreadRef == a.ParentID
	case a.DiscussionChatID != "":
		valid = valid && a.ThreadRef != "" && a.ThreadRef != a.MessageID
	default:
		valid = valid && a.ThreadRef != "" && a.MessageID != a.ParentID
	}
	if !valid {
		return Outcome{Kind: OutcomeFatal, NotSent: true}
	}
	out := o.editor.RemoveEditorMessage(ctx, a)
	out.ThreadRef = ""
	return editorOutcome(out, a.MessageID)
}

type editorRootOp struct {
	editor Editor
	root   EditorRoot
	edit   bool
	id     string
}

// PublishEditorRootOp posts a marked, inert Root message.
func PublishEditorRootOp(editor Editor, root EditorRoot) Op {
	return editorRootOp{editor: editor, root: root}
}

// UpdateEditorRootOp never falls back to a create, even with a missing ID.
func UpdateEditorRootOp(editor Editor, id string, root EditorRoot) Op {
	return editorRootOp{editor: editor, root: root, edit: true, id: id}
}

// EditorMessage supplies identical inert values for native payload
// measurement and dispatch. Do not change the renderer's buttons.
func EditorMessage(m Message) Message {
	m.Buttons = slices.Clone(m.Buttons)
	for i := range m.Buttons {
		// Slack's menu needs distinct option values. None is signed.
		m.Buttons[i].ActionID, m.Buttons[i].KeyID = fmt.Sprintf("preview-%d", i), ""
	}
	return m
}

func (o editorRootOp) call(ctx context.Context, _ Call) Outcome {
	m := &o.root.Message
	if o.root.ChatID == "" || o.edit && o.id == "" || m.Kind != messages.KindRoot ||
		len(m.Blocks) == 0 || m.Blocks[0].Header == nil {
		return Outcome{Kind: OutcomeFatal, NotSent: true}
	}
	*m = EditorMessage(*m)
	var out Outcome
	if o.edit {
		out = o.editor.UpdateEditorRoot(ctx, o.id, o.root)
	} else {
		out = o.editor.PublishEditorRoot(ctx, o.root)
	}
	return editorOutcome(out, o.id)
}

type editorReplyOp struct {
	editor Editor
	reply  EditorReply
	edit   bool
	id     string
}

// PublishEditorReplyOp sends only to the confirmed Thread.
func PublishEditorReplyOp(editor Editor, reply EditorReply) Op {
	return editorReplyOp{editor: editor, reply: reply}
}

// UpdateEditorReplyOp edits the recorded reply, never its parent.
func UpdateEditorReplyOp(editor Editor, id string, reply EditorReply) Op {
	return editorReplyOp{editor: editor, reply: reply, edit: true, id: id}
}

// The immediate parent is the automatic copy when addressing the
// discussion chat. Its local ID can equal the separate channel post ID.
func (r EditorReply) parentInChat() string {
	if r.DiscussionChatID != "" {
		return r.ThreadRef
	}
	return r.ParentID
}

func (o editorReplyOp) call(ctx context.Context, _ Call) Outcome {
	r := o.reply
	m := r.Message
	if r.ChatID == "" || r.ParentID == "" || r.ChatID == r.DiscussionChatID ||
		o.edit && (o.id == "" || r.ThreadRef == "" || o.id == r.parentInChat()) ||
		m.Kind != messages.KindReply || len(m.Blocks) == 0 || m.Blocks[0].Kind != "thread_event" ||
		!messages.ThreadSupported(m.Blocks[0].Source) {
		return Outcome{Kind: OutcomeFatal, NotSent: true}
	}
	r.Message = EditorMessage(m)
	var out Outcome
	if o.edit {
		out = o.editor.UpdateEditorReply(ctx, o.id, r)
	} else {
		out = o.editor.PublishEditorReply(ctx, r)
	}
	if out.Kind == OutcomeOK && (out.ThreadRef == "" || o.edit && out.ThreadRef != r.ThreadRef || out.MessageID == r.parentInChat()) {
		out.Kind = OutcomeUnknown
	}
	return editorOutcome(out, o.id)
}

func editorOutcome(out Outcome, editID string) Outcome {
	// A provider may echo a draft or credential anywhere in its error.
	out.Error, out.MessageURL = "", ""
	if out.Unanswered || out.Kind == OutcomeTransient && !out.NotSent ||
		out.Kind == OutcomeOK && (out.MessageID == "" || editID != "" && out.MessageID != editID) {
		out.Kind = OutcomeUnknown
	}
	if out.Kind != OutcomeOK {
		out.MessageID, out.ThreadRef = "", ""
	}
	return out
}

type webhookOp struct {
	op      Op
	webhook *WebhookCall
}

func (o webhookOp) call(ctx context.Context, c Call) Outcome {
	c.Webhook = o.webhook
	return o.op.call(ctx, c)
}

// WebhookOp is op with what a request of an outgoing webhook in the template mode reads in its call (C-15.FR-3).
func WebhookOp(op Op, w *WebhookCall) Op { return webhookOp{op: op, webhook: w} }

type updateOp struct {
	adapter   Adapter
	messageID string
	message   Message
}

func (o updateOp) call(ctx context.Context, c Call) Outcome {
	return o.adapter.Update(ctx, c, o.messageID, o.message)
}

// UpdateOp edits the message messageID to m through a.
func UpdateOp(a Adapter, messageID string, m Message) Op {
	return updateOp{adapter: a, messageID: messageID, message: m}
}

type replyOp struct {
	adapter Adapter
	root    Root
	message Message
}

func (o replyOp) call(ctx context.Context, c Call) Outcome {
	return o.adapter.Reply(ctx, c, o.root, o.message)
}

// ReplyOp sends m into the Thread of root through a.
func ReplyOp(a Adapter, root Root, m Message) Op { return replyOp{adapter: a, root: root, message: m} }

type answerOp func(ctx context.Context, c Call) Outcome

func (f answerOp) call(ctx context.Context, c Call) Outcome { return f(ctx, c) }

// AnswerOp is an answer to the person who pressed a button or wrote a Text command, such as a Mattermost ephemeral post,
// Telegram's answerCallbackQuery, a bridge's answerEvent, or Slack's chat.postEphemeral and the ephemeral answer to a
// press's response_url (C-11.FR-2, C-22.FR-13, C-24.FR-11): it changes no Root message and no Thread reply, even where
// the messenger shows it in the Thread, and send is the adapter's or the client's own call.
func AnswerOp(send func(ctx context.Context, c Call) Outcome) Op { return answerOp(send) }

type directOp func(ctx context.Context, c Call) Outcome

func (f directOp) call(ctx context.Context, c Call) Outcome { return f(ctx, c) }

// DirectOp is a bot's message to one person in a private or direct chat, such as the reply to a Telegram `/start` or
// the Mattermost direct message with an Account link code (C-18.FR-11): it changes no Root message and no Thread reply,
// and send is the messenger client's own call.
func DirectOp(send func(ctx context.Context, c Call) Outcome) Op { return directOp(send) }

type notifyOp struct {
	gateway      Gateway
	key          string
	notification Notification
}

func (o notifyOp) call(ctx context.Context, c Call) Outcome {
	c.Key = o.key
	return o.gateway.Notify(ctx, c, o.notification)
}

// NotifyOp sends n through the Notification gateway g with the idempotency key key, for the confirmation code of a
// contact that a person waits for (C-30.FR-3); its Subject is the gateway's Connection, whose limiter it takes.
func NotifyOp(g Gateway, key string, n Notification) Op {
	return notifyOp{gateway: g, key: key, notification: n}
}

// Do makes op once a token of s is taken, in the interactive client class. When no token frees within the budget it
// returns a *LimitedError and calls nothing. A RetryAfter the call answers holds the bucket of its scope, as for the
// worker. A Subject with NoLimiter calls op at once: it waits for no token, so never past the budget, and holds no
// bucket.
func (i *Interactive) Do(ctx context.Context, s Subject, op Op) (Outcome, error) {
	switch {
	case s.NoLimiter && (s.Destination != nil || s.Connection != nil):
		return Outcome{}, errors.New("an interactive call without a limiter names no destination or connection")
	case s.NoLimiter:
		return op.call(ctx, Call{Class: outbound.ClassInteractive}), nil
	case s.Destination == nil && s.Connection == nil:
		return Outcome{}, errors.New("an interactive call needs a destination or a connection")
	}
	budget := i.Budget
	if budget <= 0 {
		budget = InteractiveBudget
	}
	sleep := i.Sleep
	if sleep == nil {
		sleep = sleepReal
	}
	sub := subject{connection: s.Connection}
	c := Call{Class: outbound.ClassInteractive}
	if s.Destination != nil {
		c.Destination = *s.Destination
		sub = subjectOf(*s.Destination)
	}
	end := i.Clocks.Real.Now().Add(budget)
	for {
		var t taken
		err := i.Store.inTx(ctx, func(q queries) error {
			var err error
			t, err = takeTokens(ctx, q, i.OrgID, sub, i.Clocks.Business.Now().UTC())
			return err
		})
		if err != nil {
			// A context that ends during a poll, such as the budget of a Destination test, makes the database fail
			// with an error of its own, the i/o timeout of a connection whose deadline it set: the call ended.
			if ctx.Err() != nil {
				return Outcome{}, fmt.Errorf("%w: %w", ctx.Err(), err)
			}
			return Outcome{}, err
		}
		if t.ok {
			break
		}
		wait := max(t.due.Sub(i.Clocks.Business.Now()), 0)
		left := end.Sub(i.Clocks.Real.Now())
		if left <= 0 {
			return Outcome{}, &LimitedError{RetryAfter: wait}
		}
		if !sleep(ctx, min(max(wait, pollStep), left)) {
			return Outcome{}, ctx.Err()
		}
	}
	out := op.call(ctx, c)
	if out.Kind != OutcomeRetryAfter || (s.Destination == nil && out.Scope != ScopeConnection) {
		return out, nil
	}
	d := c.Destination
	if s.Destination == nil {
		d = Destination{Connection: s.Connection}
	}
	// The call was made: the end of ctx, such as the budget of a Destination test, must not lose its RetryAfter.
	hold, cancel := context.WithTimeout(context.WithoutCancel(ctx), outbound.CallTimeout)
	defer cancel()
	err := i.Store.inTx(hold, func(q queries) error {
		return holdBucket(hold, q, i.OrgID, d, out, retryAfterEnd(out, i.Clocks.Business.Now().UTC()))
	})
	return out, err
}

// sleepReal waits for d unless ctx ends first.
func sleepReal(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
