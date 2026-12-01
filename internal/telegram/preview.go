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
