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
	return c.editorRoot(ctx, "", in)
}

// UpdateEditorRoot replaces the selected post in place.
func (c *Client) UpdateEditorRoot(ctx context.Context, id string, in delivery.EditorRoot) delivery.Outcome {
	if !editorPostID.MatchString(id) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return c.editorRoot(ctx, id, in)
}

func (c *Client) editorRoot(ctx context.Context, id string, in delivery.EditorRoot) delivery.Outcome {
	wire := testProfilePost(in.Message, previewLook(in.Version, in.PublicURL), "")
	wire.ChannelID = in.ChatID
	if in.BotID == "" || !messages.MeasureProfile(messages.MarkupMarkdown, 0, measuredPost(wire)).Fits {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	ctx = requestlog.WithEditor(ctx, id)
	var p post
	var r Result
	if id == "" {
		p, r = c.createPost(ctx, outbound.ClassInteractive, wire)
	} else {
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
		p.RootID != "" || !editorPostID.MatchString(p.ID) || strings.Contains(p.ID, string(c.settings.Token)) {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: p.ID, Status: r.Status}
}

// CheckEditorRoot reads only the known address. A plain GET distinguishes
// a deleted post from a policy refusal, before any edit has started.
func (c *Client) CheckEditorRoot(ctx context.Context, class outbound.Class, id, channel, bot string) delivery.Outcome {
	if !editorPostID.MatchString(id) {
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
		current.ChannelID != channel || current.RootID != "" || current.DeleteAt != 0 {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, Status: http.StatusForbidden}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK}
}
