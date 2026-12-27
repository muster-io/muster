// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"context"
	"net/http"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/requestlog"
)

// Editor retains the client and the live info of the same target check.
type Editor struct {
	Client *Client
	Info   Info
}

// PublishEditorRoot posts the marked envelope without Mentions or notify.
func (e Editor) PublishEditorRoot(ctx context.Context, in delivery.EditorRoot) delivery.Outcome {
	wire, err := (profileTarget{info: e.Info, channel: in.ChatID, test: true}).fit(in.Message)
	if err != nil {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return e.Client.postEditorMessage(ctx, in.Key, wire.post)
}

// UpdateEditorRoot keeps the test marker on a Quiet edit. Bridge v1
// addresses the message by its opaque ID and confirms with MessageEdited.
func (e Editor) UpdateEditorRoot(ctx context.Context, id string, in delivery.EditorRoot) delivery.Outcome {
	wire, err := (profileTarget{info: e.Info, channel: in.ChatID, test: true, edit: true}).fit(in.Message)
	if err != nil || !validID(id) || !e.Client.editorAddress(id) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return e.edit(ctx, id, "", "", wire.edit)
}

// PublishEditorReply sends the latest confirmed Thread reference or null
// for a first reply when postMessage returned no reference.
func (e Editor) PublishEditorReply(ctx context.Context, in delivery.EditorReply) delivery.Outcome {
	if !e.replyTarget(in) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	wire, err := (profileTarget{info: e.Info, channel: in.ChatID, test: true, reply: true, threadRef: in.ThreadRef}).fit(in.Message)
	if err != nil {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return e.Client.createEditorMessage(ctx, in.Key, in.ParentID, wire.reply)
}

// UpdateEditorReply uses the channel, parent and Thread reference of the
// original reply. A bridge without edit support receives no request.
func (e Editor) UpdateEditorReply(ctx context.Context, id string, in delivery.EditorReply) delivery.Outcome {
	if !e.Info.editsReplies() || !e.replyTarget(in) || in.ThreadRef == "" ||
		!validID(id) || id == in.ParentID || !e.Client.editorAddress(id) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	ref := ReplyAddress{Channel: in.ChatID, ID: id, Parent: in.ParentID, ThreadRef: in.ThreadRef}
	wire, err := (profileTarget{info: e.Info, channel: in.ChatID, test: true, edit: true, reply: true, replyAddress: &ref}).fit(in.Message)
	if err != nil {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return e.edit(ctx, id, in.ParentID, in.ThreadRef, wire.replyEdit)
}

func (e Editor) replyTarget(in delivery.EditorReply) bool {
	return in.DiscussionChatID == "" && validID(in.ChatID) && e.Client.editorAddress(in.ChatID) &&
		validID(in.ParentID) && e.Client.editorAddress(in.ParentID) &&
		(in.ThreadRef == "" || validID(in.ThreadRef) && e.Client.editorAddress(in.ThreadRef))
}

func (e Editor) edit(ctx context.Context, id, parent, thread string, wire any) delivery.Outcome {
	op, path := "editMessage", "messages/"+Segment(id)
	if parent != "" {
		op, path = "editThreadReply", "thread-replies/"+Segment(id)
	}
	ctx = requestlog.WithEditor(ctx, id, parent, thread)
	res, r := e.Client.do(ctx, outbound.ClassInteractive, op, http.MethodPatch, path, nil, wire, nil)
	if !r.OK() {
		o := r.Outcome()
		if r.Classification.Class == ClassGone && r.Classification.Reason == ReasonEditWindowClosed {
			o.Kind = delivery.OutcomeEditWindowClosed
		}
		return o
	}
	var answer struct {
		Truncated *bool `json:"truncated"`
	}
	if res.Status != http.StatusOK || unmarshalExact(res.Body, &answer) != nil || answer.Truncated == nil {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, Status: res.Status, MessageID: id, ThreadRef: thread}
}

// RemoveEditorMessage uses only the confirmed bot-scoped ID. The v1
// protocol returns 204 for both removal and an already absent message.
func (e Editor) RemoveEditorMessage(ctx context.Context, in delivery.EditorRemoval) delivery.Outcome {
	if e.Info.Capabilities.Delete == nil || !validID(in.MessageID) || !e.Client.editorAddress(in.MessageID) ||
		!validID(in.ChatID) || !e.Client.editorAddress(in.ChatID) || in.DiscussionChatID != "" ||
		in.ParentID != "" && (!validID(in.ParentID) || !e.Client.editorAddress(in.ParentID) ||
			!validID(in.ThreadRef) || !e.Client.editorAddress(in.ThreadRef) || in.ParentID == in.MessageID) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	ctx = requestlog.WithEditor(ctx, in.MessageID, Segment(in.MessageID), in.ParentID, in.ThreadRef)
	r := e.Client.DeleteMessage(ctx, outbound.ClassInteractive, in.MessageID)
	if r.Classification.Class == ClassGone || r.OK() && r.Status != http.StatusNoContent {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown, Status: r.Status}
	}
	if !r.OK() {
		return r.Outcome()
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: in.MessageID, Status: r.Status}
}
