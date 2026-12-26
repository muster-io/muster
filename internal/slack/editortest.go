// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"context"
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
	return c.editorRoot(ctx, "", in)
}

// UpdateEditorRoot addresses the message itself, never a parent Thread.
func (c *Client) UpdateEditorRoot(ctx context.Context, id string, in delivery.EditorRoot) delivery.Outcome {
	if !editorTS.MatchString(id) {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	return c.editorRoot(ctx, id, in)
}

func (c *Client) editorRoot(ctx context.Context, id string, in delivery.EditorRoot) delivery.Outcome {
	wire := profileRequest(in.Message, look{channel: in.ChatID, version: strings.TrimPrefix(in.Version, "v"),
		mark: messages.EscapeMrkdwn(messages.TestMark(in.Message.Language))})
	if !messages.MeasureProfile(messages.MarkupMrkdwn, 0, measuredProfile(wire)).Fits {
		return delivery.Outcome{Kind: delivery.OutcomeFatal, NotSent: true}
	}
	ctx = requestlog.WithEditor(ctx, id)
	var p posted
	var r Result
	if id == "" {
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
		p.Message.ThreadTS != "" && p.Message.ThreadTS != p.TS {
		return delivery.Outcome{Kind: delivery.OutcomeUnknown}
	}
	return delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: p.TS, Status: r.Status}
}
