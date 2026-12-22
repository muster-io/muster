// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"cmp"
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
)

var _ delivery.DirectMessenger = (*Adapter)(nil)

// SendDirect sends a Page in the private chat the person opened when linking
// their account. The worker records RetryAfter under the lease of this attempt.
func (a *Adapter) SendDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	id, err := strconv.ParseInt(m.Account, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != m.Account {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal}, Reason: groups.PageAccountUnavailable}
	}
	conn, err := a.Conns.TelegramConn(ctx, m.ConnectionPublicID)
	// The Route with all Teams is the last field, after the heading and
	// the Alert Group link. Clip its tail as plain text on a UTF-16 boundary.
	text := cutEnd(strings.Join(m.Message.Lines, "\n"), LengthLimit, true)
	out := outgoing{ChatID: id, Text: text, LinkPreview: linkPreview{IsDisabled: true}}
	if len(m.Message.Buttons) > 0 {
		out.ReplyMarkup = keyboard(m.Message.Buttons)
	}
	if stop := a.checkDirect(ctx, m, conn, err); stop != nil {
		return *stop
	}
	sent, result := conn.Client.sendMessage(ctx, c.Class, out)
	if !result.OK() {
		return directFailure(result)
	}
	if sent.MessageID <= 0 || sent.Chat.ID != id || sent.Chat.Type != "private" {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
	}
	return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK, MessageID: strconv.FormatInt(sent.MessageID, 10)}, ChatID: m.Account}
}

// The worker owns the lease and checks both holds for a prepared send or
// edit. Keep the shared hold check for callers without a worker.
func (a *Adapter) checkDirect(ctx context.Context, m delivery.DirectContent, conn Conn, err error) *delivery.DirectOutcome {
	// Even a failed lookup can be the result of a deleted Connection.
	if m.CheckTelegram != nil {
		if stop := m.CheckTelegram(ctx); stop != nil {
			return stop
		}
	} else if err == nil {
		if held := heldChat(ctx, a.Holds, conn.ID, m.Account); held != nil {
			held.Error = ""
			return &delivery.DirectOutcome{Outcome: *held}
		}
	}
	if err != nil {
		return &delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeTransient}}
	}
	return nil
}

// Only the closed reason and error class leave the adapter. A provider description
// can repeat the person's id, the text or the bot token.
func directFailure(r Result) delivery.DirectOutcome {
	if r.Outcome.Kind == delivery.OutcomeRetryAfter {
		// Preserve the receipt clocks. Delivery determines the scope under the lease.
		r.Outcome.Error, r.Outcome.Scope = "", ""
		return delivery.DirectOutcome{Outcome: r.Outcome}
	}
	o := delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: r.Outcome.Kind, Status: r.Outcome.Status}}
	if o.Kind == delivery.OutcomeTransient {
		return o
	}
	code := cmp.Or(r.Code, r.Status)
	d := strings.ToLower(r.Description)
	switch {
	case code == http.StatusForbidden && strings.Contains(d, "bot was blocked by the user"):
		o.Reason = groups.PageBotBlocked
	case code == http.StatusForbidden && strings.Contains(d, "user is deactivated"),
		code == http.StatusBadRequest && strings.Contains(d, "chat not found"):
		o.Reason = groups.PageAccountUnavailable
	case code == http.StatusForbidden && strings.Contains(d, "bot can't initiate conversation"):
		o.Reason = groups.PageDirectMessagesNotAccepted
	case o.Kind == delivery.OutcomeFatal || says(d, fatalRefusals):
		o.Reason = groups.PageDirectRefused
	default:
		o.Kind = delivery.OutcomeUnknown
		return o
	}
	o.Kind = delivery.OutcomeFatal
	return o
}

// EditDirect removes the keyboard by omitting reply_markup (F-133). A deleted
// direct message is never republished. A repeated identical edit is success.
func (a *Adapter) EditDirect(ctx context.Context, c delivery.Call, m delivery.DirectContent) delivery.DirectOutcome {
	chat, err := strconv.ParseInt(m.ChatID, 10, 64)
	id, errID := strconv.ParseInt(m.MessageID, 10, 64)
	if err != nil || errID != nil || chat <= 0 || id <= 0 || m.ChatID != m.Account || strconv.FormatInt(chat, 10) != m.ChatID || strconv.FormatInt(id, 10) != m.MessageID {
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal}}
	}
	conn, err := a.Conns.TelegramConn(ctx, m.ConnectionPublicID)
	out := outgoing{ChatID: chat, MessageID: id, Text: cutEnd(strings.Join(m.Message.Lines, "\n"), LengthLimit, true), LinkPreview: linkPreview{IsDisabled: true}}
	if stop := a.checkDirect(ctx, m, conn, err); stop != nil {
		return *stop
	}
	sent, result := conn.Client.editMessageText(ctx, c.Class, out)
	if result.OK() {
		if sent.MessageID != id || sent.Chat.ID != chat || sent.Chat.Type != "private" {
			return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeUnknown}}
		}
		return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK}}
	}
	if cmp.Or(result.Code, result.Status) == http.StatusBadRequest {
		switch {
		case says(result.Description, notModified):
			return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeOK}}
		case says(result.Description, goneRoot):
			return delivery.DirectOutcome{Outcome: delivery.Outcome{Kind: delivery.OutcomeFatal}}
		}
	}
	return directFailure(result)
}
