// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
)

// TestPreviewMessage is C-38.FR-12 for Telegram: the preview's HTML and inline keyboard are those of an edit of the
// Root message, laid out by the adapter's message — Quiet, without Mentions — with alert data escaped for Telegram
// HTML, the fields as lines "{name}: {value}" and the buttons in their rows; a message too long for Telegram is
// shortened as delivery shortens it, and one without buttons has no rows.
func TestPreviewMessage(t *testing.T) {
	m := root(messages.ColourFiring)
	html, raw, err := PreviewMessage(m)
	if err != nil {
		t.Fatal(err)
	}
	want := new(Adapter).message(delivery.Call{}, writer{}, m, "")
	wantRaw, err := json.Marshal(want.ReplyMarkup.InlineKeyboard)
	if err != nil {
		t.Fatal(err)
	}
	if html != want.Text || string(raw) != string(wantRaw) {
		t.Errorf("preview\n%s\n%s\nwant\n%s\n%s", html, raw, want.Text, wantRaw)
	}
	var rows [][]inlineButton
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "Route: &lt;Infra&gt;") || !strings.Contains(html, "&lt;prod&gt;") ||
		strings.Contains(html, "<Infra>") || len(rows) != 3 || rows[0][0].Text != "Ack" ||
		rows[0][0].CallbackData != "a-acknowledge0" {
		t.Errorf("html\n%s\nrows %+v", html, rows)
	}
	long := m
	long.Summary = strings.Repeat("s", 2*LengthLimit)
	if html, _, err := PreviewMessage(long); err != nil || length(html) > LengthLimit || strings.Contains(html, "sss") {
		t.Errorf("long = %d, %v", length(html), err)
	}
	bare := m
	bare.Buttons = []messages.Button{}
	if _, raw, err := PreviewMessage(bare); err != nil || string(raw) != "[]" {
		t.Errorf("without buttons = %s, %v", raw, err)
	}
}
