// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost

import (
	"context"
	"net/http"
	"net/url"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/requestlog"
)

var _ delivery.DirectMessenger = (*Adapter)(nil)

// SendDirect checks the person before opening the direct channel. Mattermost
// accepts both the channel and a post for a deactivated account (F-145).
func (a *Adapter) SendDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	conn, err := a.Conns.Connection(ctx, m.ConnectionPublicID)
	if stop := m.BeforeRequest(ctx); stop != nil {
		return *stop
	}
	if err != nil {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
	}
	ctx = requestlog.WithDirect(ctx, logging.Secret(m.Account))
	var person User
	r := conn.Client.get(ctx, c.Class, "getUser", "/api/v4/users/"+url.PathEscape(m.Account), &person)
	if r.Status == http.StatusNotFound || r.OK() && (person.DeleteAt > 0 || person.IsBot) {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal}, Reason: groups.PageAccountUnavailable}
	}
	if !r.OK() {
		return directFailure(r, false)
	}
	if person.ID == "" || person.ID != m.Account {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	bot := conn.BotUserID
	if bot == "" {
		if stop := m.BeforeRequest(ctx); stop != nil {
			return *stop
		}
		me, r := conn.Client.Me(ctx, c.Class)
		if !r.OK() {
			return directFailure(r, false)
		}
		bot = me.ID
	}
	if bot == "" {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	if stop := m.BeforeRequest(ctx); stop != nil {
		return *stop
	}
	ch, r := conn.Client.createDirectChannel(ctx, c.Class, bot, m.Account)
	if !r.OK() {
		return directFailure(r, true)
	}
	if ch.ID == "" || ch.Type != ChannelDirect {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	l := a.look(c, Target{ConnectionID: conn.ID, ConnectionPublicID: conn.PublicID})
	ctx = requestlog.WithDirect(ctx, logging.Secret(ch.ID))
	body := directProps(m, actions(m.Message.Buttons, l))
	if body == nil {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	if stop := m.BeforeRequest(ctx); stop != nil {
		return *stop
	}
	sent, r := conn.Client.createPost(ctx, c.Class, post{ChannelID: ch.ID, Props: body})
	if !r.OK() {
		return directFailure(r, false)
	}
	if sent.ID == "" || sent.ChannelID != ch.ID {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: sent.ID}, ChatID: ch.ID}
}

func directProps(m delivery.DirectContent, buttons []action) *props {
	text := m.Message.DirectText(messages.EscapeMarkdown, func(s string) bool { return utf8.RuneCountInString(s) <= LengthLimit })
	if text == "" {
		return nil
	}
	return &props{Attachments: []attachment{{Fallback: text, Text: text, Actions: buttons}}}
}

// EditDirect replaces the attachment without actions. An edit needs neither
// another user read nor a new channel, even if the post has been deleted.
func (a *Adapter) EditDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	conn, err := a.Conns.Connection(ctx, m.ConnectionPublicID)
	body := directProps(m, nil)
	if stop := m.BeforeRequest(ctx); stop != nil {
		return *stop
	}
	if err != nil {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
	}
	ctx = requestlog.WithDirect(ctx, logging.Secret(m.Account), logging.Secret(m.ChatID))
	if body == nil {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	sent, r := conn.Client.patchPost(ctx, c.Class, m.MessageID, patch{Props: body})
	if !r.OK() {
		return directFailure(r, false)
	}
	if sent.ID != m.MessageID || sent.ChannelID != m.ChatID {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK}}
}
