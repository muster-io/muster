// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"encoding/json"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
)

// PreviewMessage is the Root message m as an edit of it carries it, Quiet and without Mentions, laid out by the
// adapter's message as delivery lays it out (C-38.FR-12): its text in Telegram HTML within LengthLimit, and the rows of
// its inline keyboard, none without buttons. No Connection is read and nothing is sent.
func PreviewMessage(m messages.Message) (string, json.RawMessage, error) {
	out := new(Adapter).message(delivery.Call{}, writer{}, m, "")
	b, err := json.Marshal(out.ReplyMarkup.InlineKeyboard)
	return out.Text, b, err
}

// PreviewFit is how the text of PreviewMessage fits the Root message m to LengthLimit: the blocks fit cut, which the
// text lacks, and the length of the text in UTF-16 code units, as Telegram counts it (C-38.FR-12).
func PreviewFit(m messages.Message) messages.Fit {
	text, fit := fitted(m, writer{}, "", LengthLimit)
	fit.Length = length(text)
	return fit
}

// ProfilePayload measures the same Quiet channel post as the Destination
// test. A preview omits the mark and has no signed callback data.
func ProfilePayload(chat string, test bool) func(messages.ProfilePreview) messages.ProfilePayload {
	return func(p messages.ProfilePreview) messages.ProfilePayload {
		out := profileMessage(p.Message, writer{}, "", test, false)
		out.ChatID = chatRef(chat)
		return measuredMessage(quiet(out), p.Message, test)
	}
}

// DeliveryProfilePayload measures the Quiet edit including the native
// Account links, without the transient address and message id.
func DeliveryProfilePayload(p messages.ProfilePreview) messages.ProfilePayload {
	return measuredMessage(profileMessage(p.Message, writer{}, "", false, true), p.Message, true)
}

func measuredMessage(out outgoing, m messages.Message, signed bool) messages.ProfilePayload {
	data, _ := json.Marshal(out)
	payload := messages.ProfilePayload{Body: out.Text, Request: data}
	if out.ParseMode == "" {
		payload.Body = messages.EscapeHTML(out.Text)
	}
	for _, b := range m.Buttons {
		payload.ButtonLabels = append(payload.ButtonLabels, b.Label)
		if signed || b.ActionID != "" {
			payload.ButtonValues = append(payload.ButtonValues, b.ActionID)
		}
	}
	return payload
}

// SimulationPayload addresses Thread replies to the discussion group,
// using a placeholder for the forwarded message.
func SimulationPayload(channel, discussion string) func(messages.ProfilePreview) messages.ProfilePayload {
	return func(p messages.ProfilePreview) messages.ProfilePayload {
		out := profileMessage(p.Message, writer{}, "", false, false)
		out.ChatID = chatRef(channel)
		if p.Message.Kind == messages.KindReply {
			out.ChatID = chatRef(discussion)
			out.ReplyParameters = &replyParameters{MessageID: 0}
		}
		return measuredMessage(quiet(out), p.Message, false)
	}
}
