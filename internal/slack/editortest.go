// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"context"
	"net/http"
	"regexp"
	"strings"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/requestlog"
)

var editorTS = regexp.MustCompile(`^[0-9]{1,20}\.[0-9]{6}$`)

// PublishEditorRoot sends one Quiet channel message without a thread_ts.
func (c *Client) PublishEditorRoot(ctx context.Context, in delivery.EditorRoot) delivery.Outcome {
	return c.editorPost(ctx, "", "", in)
}

// UpdateEditorRoot addresses the message itself, never a parent Thread.
func (c *Client) UpdateEditorRoot(ctx context.Context, id string, in delivery.EditorRoot) delivery.Outcome {
	if !editorTS.MatchString(id) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return c.editorPost(ctx, id, "", in)
}

// PublishEditorReply requires an explicit Thread and verifies Slack's
// returned thread_ts. A channel post is never a successful reply.
func (c *Client) PublishEditorReply(ctx context.Context, in delivery.EditorReply) delivery.Outcome {
	return c.editorReply(ctx, "", in)
}

// UpdateEditorReply uses the reply's own channel and ts for chat.update.
func (c *Client) UpdateEditorReply(ctx context.Context, id string, in delivery.EditorReply) delivery.Outcome {
	if !editorTS.MatchString(id) || id == in.ParentID {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return c.editorReply(ctx, id, in)
}

func (c *Client) editorReply(ctx context.Context, id string, in delivery.EditorReply) delivery.Outcome {
	if !editorTS.MatchString(in.ParentID) || in.ThreadRef != in.ParentID || in.DiscussionChatID != "" {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return c.editorPost(ctx, id, in.ParentID, in.EditorRoot)
}

func (c *Client) editorPost(ctx context.Context, id, parent string, in delivery.EditorRoot) delivery.Outcome {
	wire := profileRequest(in.Message, look{channel: in.ChatID, version: strings.TrimPrefix(in.Version, "v"),
		mark: messages.EscapeMrkdwn(messages.TestMark(in.Message.Language))})
	if !messages.MeasureProfile(messages.MarkupMrkdwn, 0, measuredProfile(wire)).Fits {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	ctx = requestlog.WithEditor(ctx, id, parent)
	var p posted
	var r Result
	if id == "" {
		wire.ThreadTS = parent
		p, r = c.postMessage(ctx, outbound.ClassInteractive, wire)
	} else {
		wire.TS = id
		r = c.updateMessage(ctx, outbound.ClassInteractive, wire)
		if r.Classification.Class == ClassGoneCandidate {
			// The current membership and write scope were already checked.
			return delivery.Outcome{Kind: delivery.OutcomeGone, Status: r.Status}
		}
		if r.OK() && r.Decode(&p) != nil {
			return delivery.Outcome{Kind: delivery.OutcomeUnknown}
		}
	}
	if !r.OK() {
		return r.Outcome()
	}
	if !editorTS.MatchString(p.TS) || p.Channel != in.ChatID || p.Message.TS != "" && p.Message.TS != p.TS ||
		parent == "" && p.Message.ThreadTS != "" && p.Message.ThreadTS != p.TS ||
		parent != "" && p.Message.ThreadTS != parent {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: p.TS, ThreadRef: parent, Status: r.Status}
}

// RemoveEditorMessage deletes the checked channel and ts, including the
// reply's own ts in a Thread. A confirmation must name the same message.
func (c *Client) RemoveEditorMessage(ctx context.Context, in delivery.EditorRemoval) delivery.Outcome {
	if !ValidChannelID(in.ChatID) || !editorTS.MatchString(in.MessageID) || in.DiscussionChatID != "" ||
		in.ParentID != "" && (!editorTS.MatchString(in.ParentID) || in.ThreadRef != in.ParentID || in.ParentID == in.MessageID) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	ctx = requestlog.WithEditor(ctx, in.MessageID, in.ParentID)
	r := c.deleteMessage(ctx, outbound.ClassInteractive, in.ChatID, in.MessageID)
	if r.Classification.Class == ClassGoneCandidate && r.Status == http.StatusOK {
		// The caller verified current membership and chat:write.
		return delivery.Outcome{Kind: delivery.OutcomeGone, Status: r.Status}
	}
	if !r.OK() {
		if r.ErrorCode == "cant_delete_message" && r.Status == http.StatusOK {
			return delivery.Outcome{Kind: delivery.OutcomeFatal, Status: r.Status}
		}
		return r.Outcome()
	}
	var p posted
	if r.Status != http.StatusOK || r.Decode(&p) != nil || p.Channel != in.ChatID || p.TS != in.MessageID {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown, Status: r.Status}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: p.TS, Status: r.Status}
}
