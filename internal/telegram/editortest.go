// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/requestlog"
)

// Editor keeps the checked bot and the shared chat limits of its Connection.
type Editor struct {
	Client        *Client
	ConnectionID  int64
	Holds         ChatHolds
	CanDeleteCopy bool
}

// PublishEditorRoot posts in the checked channel, never in its discussion.
func (e Editor) PublishEditorRoot(ctx context.Context, in delivery.EditorRoot) delivery.Outcome {
	return e.writeEditor(ctx, 0, 0, in)
}

// UpdateEditorRoot edits the (channel, message) pair of the publication.
func (e Editor) UpdateEditorRoot(ctx context.Context, id string, in delivery.EditorRoot) delivery.Outcome {
	n := editorID(id)
	if n <= 0 {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return e.writeEditor(ctx, n, 0, in)
}

// PublishEditorReply addresses only a verified automatic copy in the
// discussion group. Local message IDs can coincide across the two chats.
func (e Editor) PublishEditorReply(ctx context.Context, in delivery.EditorReply) delivery.Outcome {
	return e.reply(ctx, 0, in)
}

// UpdateEditorReply edits the bot's own comment at its original address.
func (e Editor) UpdateEditorReply(ctx context.Context, id string, in delivery.EditorReply) delivery.Outcome {
	n := editorID(id)
	if n <= 0 || id == in.ThreadRef {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return e.reply(ctx, n, in)
}

// Only canonical decimal addresses are accepted. Zero cannot identify a
// channel, discussion group or message.
func editorID(id string) int64 {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != id {
		return 0
	}
	return n
}

func (e Editor) reply(ctx context.Context, id int64, in delivery.EditorReply) delivery.Outcome {
	thread := editorID(in.ThreadRef)
	if editorID(in.ChatID) >= 0 || in.ChatID == in.DiscussionChatID || editorID(in.ParentID) <= 0 || thread <= 0 {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	in.ChatID = in.DiscussionChatID
	return e.writeEditor(ctx, id, thread, in.EditorRoot)
}

func (e Editor) writeEditor(ctx context.Context, id, thread int64, in delivery.EditorRoot) delivery.Outcome {
	chat := editorID(in.ChatID)
	if chat >= 0 {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	wire := profileMessage(in.Message, writer{}, "", true, false)
	wire.ChatID = chat
	if id == 0 {
		wire = quiet(wire)
		if thread != 0 {
			wire.ReplyParameters = &replyParameters{MessageID: thread}
		}
	} else {
		wire.MessageID = id
	}
	if !messages.MeasureProfile(messages.MarkupHTML, 0, measuredMessage(wire, in.Message, true)).Fits {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	ctx = requestlog.WithEditor(ctx)
	var m sentMessage
	var r Result
	if id == 0 {
		m, r = e.Client.sendMessage(ctx, outbound.ClassInteractive, wire)
	} else {
		m, r = e.Client.editMessageText(ctx, outbound.ClassInteractive, wire)
	}
	o := classify(r)
	if o.Kind == delivery.OutcomeRetryAfter && e.Holds != nil {
		return recordChatHold(ctx, e.Holds, e.ConnectionID, in.ChatID, o)
	}
	if o.Kind != delivery.OutcomeOK {
		return o
	}
	if thread != 0 {
		o.ThreadRef = strconv.FormatInt(thread, 10)
	}
	if !r.OK() && id > 0 && r.Code == http.StatusBadRequest && says(r.Description, notModified) {
		o.MessageID = strconv.FormatInt(id, 10)
		return o
	}
	if !r.OK() || m.Chat.ID != chat || m.MessageID <= 0 || thread != 0 && m.MessageThreadID != thread {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown}
	}
	o.MessageID = strconv.FormatInt(m.MessageID, 10)
	return o
}

// CheckHold reads the shared chat hold before the final authorization.
// Never wait on the database between committing started and dispatch.
func (e Editor) CheckHold(ctx context.Context, chat string) *delivery.Outcome {
	return heldChat(ctx, e.Holds, e.ConnectionID, chat)
}

// RemoveEditorMessage deletes from one chat only. An automatic copy
// belongs to the discussion and requires its separate moderation right.
func (e Editor) RemoveEditorMessage(ctx context.Context, in delivery.EditorRemoval) delivery.Outcome {
	chat, id := in.ChatID, editorID(in.MessageID)
	if editorID(chat) >= 0 || id <= 0 {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	if in.ParentID != "" {
		chat = in.DiscussionChatID
		if editorID(chat) >= 0 || chat == in.ChatID || editorID(in.ParentID) <= 0 || editorID(in.ThreadRef) <= 0 ||
			in.DiscussionCopy && (!e.CanDeleteCopy || in.ThreadRef != in.ParentID) ||
			!in.DiscussionCopy && in.MessageID == in.ThreadRef {
			return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
		}
	}
	var removed bool
	r := e.Client.call(requestlog.WithEditor(ctx), clientKey{class: outbound.ClassInteractive}, http.MethodPost,
		"deleteMessage", map[string]int64{"chat_id": editorID(chat), "message_id": id}, &removed)
	if r.OK() {
		if !removed || r.Status != http.StatusOK {
			return delivery.Outcome{Kind: delivery.OutcomeUnknown, Status: r.Status}
		}
		return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: in.MessageID, Status: r.Status}
	}
	o := r.Outcome
	if o.Kind == delivery.OutcomeRetryAfter {
		o.Scope = delivery.ScopeDestination
		if e.Holds != nil {
			return recordChatHold(ctx, e.Holds, e.ConnectionID, chat, o)
		}
	}
	if r.Status == http.StatusBadRequest && r.Code == http.StatusBadRequest {
		switch strings.ToLower(r.Description) {
		case "bad request: message to delete not found":
			o.Kind = delivery.OutcomeGone
		case "bad request: message can't be deleted":
			o.Kind = delivery.OutcomeFatal
		}
	}
	return o
}
