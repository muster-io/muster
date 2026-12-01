// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"encoding/json"
	"testing"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/messages"
)

// TestPreviewButtons is C-38.FR-12 and C-22.FR-5 for a bridge: the preview's buttons are the envelope's, built by
// content as an edit builds them, for the info a Bridge Connection caches — at most its max_per_message, the Snooze
// buttons dropped first, and none for a bridge that declares no buttons; without a cached info that decodes, every
// button of the message. PreviewBodyLimit is the cached info's max_body_length, 0 without one.
func TestPreviewButtons(t *testing.T) {
	r := orderRenderer()
	m := r.Root(orderSource(orderLayout(messages.BlockAlerts, messages.BlockFields, messages.BlockText,
		messages.BlockLabels)), messages.MarkupCommonMark).Message
	decode := func(raw json.RawMessage, err error) []gen.Button {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []gen.Button
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	full := validInfo(t, set("capabilities.buttons", "max_per_message", 3))
	i, err := DecodeInfo(full)
	if err != nil {
		t.Fatal(err)
	}
	got := decode(PreviewButtons(m, full))
	want := content(m, i, nil).Buttons
	if len(m.Buttons) <= 3 || len(got) != 3 || len(got) != len(want) || got[0] != want[0] || got[2] != want[2] ||
		got[0].Label != "Ack" || got[0].Data != m.Buttons[0].ActionID {
		t.Errorf("buttons %+v, want %+v", got, want)
	}
	if got := decode(PreviewButtons(m, validInfo(t, del("capabilities", "buttons")))); len(got) != 0 {
		t.Errorf("a bridge without buttons: %+v", got)
	}
	for _, info := range []json.RawMessage{nil, json.RawMessage("not json")} {
		if got := decode(PreviewButtons(m, info)); len(got) != len(m.Buttons) {
			t.Errorf("without info %q: %d buttons of %d", info, len(got), len(m.Buttons))
		}
	}
	for info, want := range map[string]int{string(validInfo(t, set("limits", "max_body_length", 1000))): 1000, "": 0,
		"{": 0} {
		if got := PreviewBodyLimit(json.RawMessage(info)); got != want {
			t.Errorf("limit of %.40q = %d, want %d", info, got, want)
		}
	}
}
