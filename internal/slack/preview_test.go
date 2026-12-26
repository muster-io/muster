// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/routing"
)

// TestPreviewBlocks is C-38.FR-12 for Slack: the preview's blocks are those of an edit of the Root message, laid out
// by layout — Quiet, without Mentions — its top-level blocks and then those of its attachment, as Slack counts them
// against its limit of 50, with their number: for the layout of C-38.AC-2, one `section` with the four fields in the
// layout's order and the Alert list before the key labels; the context names Muster's version.
func TestPreviewBlocks(t *testing.T) {
	e := newLayoutEnv(t)
	src := layoutSource(messages.ColourFiring)
	l := messages.DefaultLayout(messages.CompactAlertsListed)
	l.Order = []string{messages.BlockFields, messages.BlockText, messages.BlockAlerts, messages.BlockLabels}
	l.Fields = []routing.LayoutField{{Field: routing.FieldSeverity}, {Field: routing.FieldStarted},
		{Field: routing.FieldFiringTotal}, {Field: routing.FieldLabel, Label: "cluster"}}
	l.ShowDescription = false
	src.Route.Layout = &l
	m := e.root(t, src)
	raw, n, err := PreviewBlocks(m, "v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	want := allBlocks(layout(m, lookOf(delivery.Call{}, layoutChannel, "v1.2.3"), nil))
	wantRaw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(wantRaw) || n != len(want) || n > 50 {
		t.Errorf("%d blocks\n%s\nwant %d\n%s", n, raw, len(want), wantRaw)
	}
	var got []block
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	var ids []string
	fields := 0
	context := ""
	for _, b := range got {
		ids = append(ids, b.BlockID)
		if b.BlockID == blockFields {
			fields = len(b.Fields)
		}
		if b.BlockID == blockContext && len(b.Elements) == 1 {
			el, _ := b.Elements[0].(map[string]any)
			context, _ = el["text"].(string)
		}
	}
	if fields != 4 || context != "Muster v1.2.3" || slices.Index(ids, blockAlerts) < 0 ||
		slices.Index(ids, blockAlerts) > slices.Index(ids, blockLabels) || ids[0] != blockSummary {
		t.Errorf("blocks %v, %d fields, context %q", ids, fields, context)
	}
	if raw, n, err := PreviewBlocks(messages.Message{}, ""); err != nil || string(raw) != "[]" || n != 0 {
		t.Errorf("no blocks = %s %d %v", raw, n, err)
	}
}

// TestPreviewFit is C-38.FR-12 for Slack at the boundary: the fit counts the text under the fields only, as the
// section's limit does, so a message whose heading, fields and buttons take it past 3,000 characters while its body
// fits keeps its description, in the fit and in the blocks, though the whole message laid out would have lost it; ten
// characters more and the description goes from both. The fit's length is that of the body as compact measures it.
func TestPreviewFit(t *testing.T) {
	m := newLayoutEnv(t).root(t, layoutSource(messages.ColourFiring))
	m.Description = ""
	base := PreviewFit(m).Length
	body := func(m messages.Message) string {
		raw, _, err := PreviewBlocks(m, "1.2.3")
		if err != nil {
			t.Fatal(err)
		}
		var blocks []block
		if err := json.Unmarshal(raw, &blocks); err != nil {
			t.Fatal(err)
		}
		for _, b := range blocks {
			if b.BlockID == blockBody && b.Text != nil {
				return b.Text.Text
			}
		}
		return ""
	}
	for _, tc := range []struct {
		extra int
		cut   []string
	}{{-10, nil}, {10, []string{messages.CutDescription}}} {
		fits := m
		fits.Description = strings.Repeat("d", LengthLimit-base-1+tc.extra)
		f := PreviewFit(fits)
		kept := strings.Contains(body(fits), "ddddd")
		if !slices.Equal(f.Cut, tc.cut) || f.Length > LengthLimit || f.Shortened != (tc.cut != nil) ||
			kept != (tc.cut == nil) {
			t.Errorf("%+d: cut %v, length %d, description in the blocks %v", tc.extra, f.Cut, f.Length, kept)
		}
		if whole := messages.FitTo(fits, LengthLimit, messages.MarkupMrkdwn); tc.cut == nil && len(whole.Cut) == 0 {
			t.Errorf("the whole message laid out fits too, cut %v: no boundary", whole.Cut)
		}
	}
}

func TestSimulationPayload(t *testing.T) {
	render := SimulationPayload("v1.2.3", "chat")
	head := &messages.HeaderBlock{Text: "heading", URL: "https://m.example.org", Color: "#ff0000", Status: "firing"}
	p := messages.ProfilePreview{Message: messages.Message{Kind: messages.KindRoot, Colour: messages.ColourFiring, Language: "en",
		Blocks: []messages.ProfileBlock{{Kind: "heading", Header: head}, {Kind: "custom_text", Text: "body"}}}}
	got, want := render(p), ProfilePayload("v1.2.3", "chat", false)(p)
	if string(got.Request) != string(want.Request) || !strings.Contains(got.Body, "body") {
		t.Fatalf("root differs: %s, want %s", got.Request, want.Request)
	}
	p.Message.Kind = messages.KindReply
	p.Message.Blocks = []messages.ProfileBlock{{Kind: "thread_event", Text: "reply"}}
	reply := render(p)
	var wire map[string]any
	if err := json.Unmarshal(reply.Request, &wire); err != nil || !strings.Contains(reply.Body, "reply") ||
		wire["thread_ts"] != "preview" || wire["channel"] != "chat" {
		t.Fatalf("wrong reply request: %s, %v", reply.Request, err)
	}
}
