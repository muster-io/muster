// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"context"
	"strings"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/requestlog"
)

var _ delivery.DirectMessenger = (*Adapter)(nil)

// A Page has no Destination or Mentions. Its summary also appears as text
// for notifications. The final edit replaces the entire list of blocks.
func directRequest(m delivery.DirectContent, channel, ts string, plain bool) outgoing {
	// The notification and the section show the same complete lines.
	// The plain limit also keeps edits within Slack's stored byte limit.
	o := outgoing{Channel: channel, TS: ts, Text: m.Message.DirectText(messages.EscapeMrkdwn, plainBound.fits)}
	if plain {
		return o
	}
	o.Blocks = []block{section(blockText, o.Text)}
	if ts == "" {
		if actions, ok := actionsBlock(m.Message); ok {
			o.Blocks = append(o.Blocks, actions)
		}
	}
	return o
}

// SendDirect posts to the linked user id. Slack returns the private channel
// needed for the edit and to verify a press, even in HTTP mode.
func (a *Adapter) SendDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	if !slackUserID.MatchString(m.Account) {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	conn, err := a.Conns.SlackLinkConnection(ctx, m.ConnectionPublicID)
	req := directRequest(m, m.Account, "", c.Plain)
	if stop := m.BeforeRequest(ctx); stop != nil {
		return *stop
	}
	if err != nil {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
	}
	ctx = requestlog.WithDirect(ctx, logging.Secret(m.Account))
	if req.Text == "" {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	sent, r := conn.Client.postMessage(ctx, c.Class, req)
	if !r.OK() {
		return directFailure(r)
	}
	if sent.TS == "" || !strings.HasPrefix(sent.Channel, "D") || len(sent.Channel) < 2 {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: sent.TS}, ChatID: sent.Channel}
}

// EditDirect never probes the channel or republishes a missing message.
func (a *Adapter) EditDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	if !strings.HasPrefix(m.ChatID, "D") || m.MessageID == "" {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	conn, err := a.Conns.SlackLinkConnection(ctx, m.ConnectionPublicID)
	req := directRequest(m, m.ChatID, m.MessageID, c.Plain)
	if stop := m.BeforeRequest(ctx); stop != nil {
		return *stop
	}
	if err != nil {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
	}
	ctx = requestlog.WithDirect(ctx, logging.Secret(m.Account), logging.Secret(m.ChatID))
	if req.Text == "" {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	r := conn.Client.updateMessage(ctx, c.Class, req)
	if !r.OK() {
		return directFailure(r)
	}
	var sent posted
	if r.Decode(&sent) != nil || sent.TS != m.MessageID || sent.Channel != m.ChatID {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK}}
}
