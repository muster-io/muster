// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/requestlog"
)

var editorPostID = regexp.MustCompile(`^[a-z0-9]{26}$`)

// PublishEditorRoot uses the preview look, with no callback URL or secret.
func (c *Client) PublishEditorRoot(ctx context.Context, in delivery.EditorRoot) delivery.Outcome {
	return c.editorPost(ctx, "", "", in)
}

// UpdateEditorRoot replaces the selected post in place.
func (c *Client) UpdateEditorRoot(ctx context.Context, id string, in delivery.EditorRoot) delivery.Outcome {
	if !editorPostID.MatchString(id) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return c.editorPost(ctx, id, "", in)
}

// PublishEditorReply names a checked root in the bot's own channel.
func (c *Client) PublishEditorReply(ctx context.Context, in delivery.EditorReply) delivery.Outcome {
	return c.editorReply(ctx, "", in)
}

// UpdateEditorReply addresses only the recorded post.
func (c *Client) UpdateEditorReply(ctx context.Context, id string, in delivery.EditorReply) delivery.Outcome {
	if !editorPostID.MatchString(id) || id == in.ParentID {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return c.editorReply(ctx, id, in)
}

func (c *Client) editorReply(ctx context.Context, id string, in delivery.EditorReply) delivery.Outcome {
	if !editorPostID.MatchString(in.ParentID) || in.ThreadRef != in.ParentID || in.DiscussionChatID != "" {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return c.editorPost(ctx, id, in.ParentID, in.EditorRoot)
}

func (c *Client) editorPost(ctx context.Context, id, parent string, in delivery.EditorRoot) delivery.Outcome {
	wire := testProfilePost(in.Message, previewLook(in.Version, in.PublicURL), "")
	wire.ChannelID, wire.RootID = in.ChatID, parent
	if in.BotID == "" || !messages.MeasureProfile(messages.MarkupMarkdown, 0, measuredPost(wire)).Fits {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	ctx = requestlog.WithEditor(ctx, id, parent)
	var p post
	var r Result
	if id == "" {
		p, r = c.createPost(ctx, outbound.ClassInteractive, wire)
	} else {
		if wire.Props == nil {
			// Omitted or null props would keep the previous buttons.
			wire.Props = &props{Attachments: []attachment{}}
		}
		p, r = c.patchPost(ctx, outbound.ClassInteractive, id, patch{Message: wire.Message, Props: wire.Props})
		if r.Status == http.StatusNotFound {
			return gone(r)
		}
	}
	if !r.OK() {
		return r.Outcome
	}
	var author struct {
		UserID string `json:"user_id"`
	}
	if json.Unmarshal(r.Body, &author) != nil || author.UserID != in.BotID || p.ChannelID != in.ChatID ||
		p.RootID != parent || !editorPostID.MatchString(p.ID) || strings.Contains(p.ID, string(c.settings.Token)) {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: p.ID, ThreadRef: parent, Status: r.Status}
}

// CheckEditorRoot reads only the known address. A plain GET distinguishes
// a deleted post from a policy refusal, before any edit has started.
func (c *Client) CheckEditorRoot(ctx context.Context, class outbound.Class, id, channel, bot string) delivery.Outcome {
	return c.checkEditorPost(ctx, class, id, channel, bot, "")
}

// CheckEditorReply verifies the bot, channel and parent before patching.
func (c *Client) CheckEditorReply(ctx context.Context, class outbound.Class, id, channel, bot, parent string) delivery.Outcome {
	if !editorPostID.MatchString(parent) || parent == id {
		return delivery.Outcome{Kind: delivery.OutcomeFatal}
	}
	return c.checkEditorPost(ctx, class, id, channel, bot, parent)
}

func (c *Client) checkEditorPost(ctx context.Context, class outbound.Class, id, channel, bot, parent string) delivery.Outcome {
	if !editorPostID.MatchString(id) || channel == "" || bot == "" {
		return delivery.Outcome{Kind: delivery.OutcomeFatal}
	}
	r := c.getPost(requestlog.WithDirect(ctx, logging.Secret(id)), class, id)
	if r.Status == http.StatusNotFound {
		return delivery.Outcome{Kind: delivery.OutcomeGone, Status: r.Status}
	}
	if !r.OK() {
		return delivery.Outcome{Kind: r.Outcome.Kind, Status: r.Status}
	}
	var current struct {
		post
		UserID   string `json:"user_id"`
		DeleteAt int64  `json:"delete_at"`
	}
	if json.Unmarshal(r.Body, &current) != nil || current.ID != id || current.UserID != bot ||
		current.ChannelID != channel || current.RootID != parent || current.DeleteAt != 0 {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, Status: http.StatusForbidden}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK}
}

// RemoveEditorMessage can only remove an individually checked reply.
// Deleting a Mattermost root would also remove other people's replies.
func (c *Client) RemoveEditorMessage(ctx context.Context, in delivery.EditorRemoval) delivery.Outcome {
	if !editorPostID.MatchString(in.MessageID) || !editorPostID.MatchString(in.ParentID) ||
		in.ThreadRef != in.ParentID || in.MessageID == in.ParentID || in.DiscussionChatID != "" {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	var answer struct {
		Status string `json:"status"`
	}
	r := c.send(requestlog.WithEditor(ctx, in.MessageID, in.ParentID), outbound.ClassInteractive,
		"deletePost", http.MethodDelete, "/api/v4/posts/"+in.MessageID, nil, &answer)
	if !r.OK() {
		// Only a plain GET can establish absence here.
		if r.Status == http.StatusNotFound {
			return delivery.Outcome{Kind: delivery.OutcomeUnknown, Status: r.Status}
		}
		return r.Outcome
	}
	if r.Status != http.StatusOK || answer.Status != "OK" {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown, Status: r.Status}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: in.MessageID, Status: r.Status}
}
