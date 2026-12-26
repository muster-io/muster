// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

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

// TestPreviewFitter is C-38.FR-12 and C-38.FR-6 for a bridge at the boundary: the fit counts the body only, without
// the heading and the buttons, as limits.max_body_length does, so a description that keeps the body ten characters
// under 1,000 stays — in the fit, the body and the layout — though the whole message laid out would have lost it; ten
// characters over and it goes from all three. A bridge without a cached info has no fitter.
func TestPreviewFitter(t *testing.T) {
	info := validInfo(t, set("limits", "max_body_length", 1000))
	i, err := DecodeInfo(info)
	if err != nil {
		t.Fatal(err)
	}
	fitter := PreviewFitter(info)
	if fitter == nil || PreviewFitter(nil) != nil || PreviewFitter(json.RawMessage("{")) != nil {
		t.Fatal("fitters")
	}
	m := orderRenderer().Root(orderSource(orderLayout(messages.BlockFields, messages.BlockText, messages.BlockAlerts,
		messages.BlockLabels)), messages.MarkupCommonMark).Message
	base := fitter(m).Length
	for _, tc := range []struct {
		extra int
		cut   []string
	}{{-10, nil}, {10, []string{messages.CutDescription}}} {
		fits := m
		fits.Description = strings.Repeat("d", 1000-base-2+tc.extra)
		f := fitter(fits)
		c := content(withFooterIn(fits, 0), i, nil)
		kept := strings.Contains(c.Body, "ddddd")
		if !slices.Equal(f.Cut, tc.cut) || f.Length != utf8.RuneCountInString(c.Body) || f.Length > 1000 ||
			kept != (tc.cut == nil) || c.Layout == nil || (c.Layout.Description != "") != kept ||
			f.Shortened != (tc.cut != nil) {
			t.Errorf("%+d: cut %v, length %d, description in the body %v", tc.extra, f.Cut, f.Length, kept)
		}
		if whole := messages.FitTo(fits, 1000, messages.MarkupCommonMark); tc.cut == nil && len(whole.Cut) == 0 {
			t.Errorf("the whole message laid out fits too, cut %v: no boundary", whole.Cut)
		}
	}
}

func TestSimulationPayload(t *testing.T) {
	info := validInfo(t, set("capabilities", "structured_blocks", true))
	render := SimulationPayload(info, "chat")
	head := &messages.HeaderBlock{Text: "heading", URL: "https://m.example.org", Color: "#ff0000", Status: "firing"}
	p := messages.ProfilePreview{Message: messages.Message{Kind: messages.KindRoot, Colour: messages.ColourFiring, Language: "en",
		Blocks: []messages.ProfileBlock{{Kind: "heading", Header: head}, {Kind: "custom_text", Text: "body"}}}}
	got, want := render(p), ProfilePayload(info, "chat", false)(p)
	if string(got.Request) != string(want.Request) || !strings.Contains(got.Body, "body") {
		t.Fatalf("root differs: %s, want %s", got.Request, want.Request)
	}
	p.Message.Kind = messages.KindReply
	p.Message.Blocks = []messages.ProfileBlock{{Kind: "thread_event", Text: "reply"}}
	reply := render(p)
	var wire map[string]any
	if err := json.Unmarshal(reply.Request, &wire); err != nil || !strings.Contains(reply.Body, "reply") ||
		wire["thread_ref"] != "preview" || wire["layout"] == nil || wire["body"] != "reply" {
		t.Fatalf("wrong reply request: %s, %v", reply.Request, err)
	}
}

func TestSimulationLayoutAvailability(t *testing.T) {
	info := validInfo(t, set("capabilities", "structured_blocks", true))
	for _, c := range []struct {
		raw     []byte
		layout  any
		assumed bool
		reason  string
	}{
		{nil, nil, true, "no_cached_info"},
		{[]byte("invalid"), nil, true, "no_cached_info"},
		{validInfo(t, set("capabilities", "structured_blocks", false)), nil, false, "structured_blocks_unsupported"},
		{info, nil, false, "no_visible_blocks"},
		{info, map[string]any{}, false, ""},
	} {
		assumed, reason := PreviewLayout(c.raw, map[string]any{"layout": c.layout})
		if assumed != c.assumed || reason != c.reason {
			t.Fatalf("layout %v %s, want %v %s", assumed, reason, c.assumed, c.reason)
		}
	}
}
