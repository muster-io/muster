// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"context"
	"net/http"
	"strconv"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/requestlog"
)

// Editor keeps the checked bot and the shared chat limits of its Connection.
type Editor struct {
	Client       *Client
	ConnectionID int64
	Holds        ChatHolds
}

// PublishEditorRoot posts in the checked channel, never in its discussion.
func (e Editor) PublishEditorRoot(ctx context.Context, in delivery.EditorRoot) delivery.Outcome {
	return e.root(ctx, 0, in)
}

// UpdateEditorRoot edits the (channel, message) pair of the publication.
func (e Editor) UpdateEditorRoot(ctx context.Context, id string, in delivery.EditorRoot) delivery.Outcome {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return e.root(ctx, n, in)
}

func (e Editor) root(ctx context.Context, id int64, in delivery.EditorRoot) delivery.Outcome {
	chat, err := strconv.ParseInt(in.ChatID, 10, 64)
	if err != nil || chat >= 0 || strconv.FormatInt(chat, 10) != in.ChatID {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	wire := profileMessage(in.Message, writer{}, "", true, false)
	wire.ChatID = chat
	if id == 0 {
		wire = quiet(wire)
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
	if !r.OK() && id > 0 && r.Code == http.StatusBadRequest && says(r.Description, notModified) {
		o.MessageID = strconv.FormatInt(id, 10)
		return o
	}
	if !r.OK() || m.Chat.ID != chat || m.MessageID <= 0 {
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
