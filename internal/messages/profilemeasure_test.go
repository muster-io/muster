// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/oapi-codegen/nullable"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/messageprofiles"
)

func TestProfilePayloadBounds(t *testing.T) {
	for _, delta := range []int{-1, 0, 1} {
		check := func(format Markup, p ProfilePayload) ProfileRenderBudget {
			t.Helper()
			b := MeasureProfile(format, 731, p)
			if b.Fits != (delta <= 0) {
				t.Fatalf("%s at %+d: %+v", format, delta, b)
			}
			return b
		}
		check(MarkupMarkdown, ProfilePayload{Body: strings.Repeat("界", 16383+delta)})
		body := "<b><s>👩‍💻</s></b><a href=\"https://m/?a=b&amp;c=1\">&lt;b&gt;&amp;</a>"
		b := check(MarkupHTML, ProfilePayload{Body: body + strings.Repeat("x", 4096-9+delta)})
		if b.Used != 4096+delta {
			t.Fatalf("HTML units %+v", b)
		}
		check(MarkupMrkdwn, ProfilePayload{Sections: []string{"lead", strings.Repeat("x", 3000+delta)}, Blocks: 2})
		check(MarkupMrkdwn, ProfilePayload{Blocks: 50 + delta})
		check(MarkupMrkdwn, ProfilePayload{Fields: []string{strings.Repeat("ж", 2000+delta)}})
		check(MarkupMrkdwn, ProfilePayload{ButtonLabels: []string{strings.Repeat("ж", 75+delta)}})
		check(MarkupMrkdwn, ProfilePayload{ButtonValues: []string{strings.Repeat("ж", 2000+delta)}})
		check(MarkupMrkdwn, ProfilePayload{Slack: &SlackControls{OptionValues: []string{strings.Repeat("ж", 150+delta)}}})
		check(MarkupMrkdwn, ProfilePayload{Slack: &SlackControls{OptionLabels: []string{strings.Repeat("ж", 75+delta)}}})
		check(MarkupMrkdwn, ProfilePayload{Slack: &SlackControls{ActionIDs: [][]string{{strings.Repeat("ж", 255+delta)}}}})
		check(MarkupMrkdwn, ProfilePayload{Slack: &SlackControls{FieldCounts: []int{10 + delta}}})
		check(MarkupMrkdwn, ProfilePayload{Slack: &SlackControls{ContextCounts: []int{10 + delta}}})
		check(MarkupMrkdwn, ProfilePayload{Slack: &SlackControls{OptionCounts: []int{100 + delta}}})
		check(MarkupMrkdwn, ProfilePayload{Slack: &SlackControls{PlainTextBytes: 3000 + delta}})
		check(MarkupMrkdwn, ProfilePayload{StoredTextBytes: 4000 + delta})
		check(MarkupCommonMark, ProfilePayload{Body: strings.Repeat("界", 731+delta)})
		check(MarkupCommonMark, ProfilePayload{Title: strings.Repeat("👩", 512+delta)})
		envelope := func(pad string) []byte {
			raw, err := json.Marshal(map[string]string{"body": "<…>&", "fallback": "[a](https://host)", "chat_id": "42", "pad": pad})
			if err != nil {
				t.Fatal(err)
			}
			return raw
		}
		wire := envelope(strings.Repeat("x", (4<<20)-len(envelope(""))+delta))
		if b := check(MarkupCommonMark, ProfilePayload{Body: "<…>&", Request: wire}); b.RequestBytes != (4<<20)+delta {
			t.Fatalf("wire bytes %+v", b)
		}
	}
	if MeasureProfile(MarkupHTML, 0, ProfilePayload{Body: "<b>unfinished"}).Fits {
		t.Fatal("unclosed tag")
	}
}

func TestProfileBridgeEscapedRequest(t *testing.T) {
	// Each ampersand takes six bytes in JSON, both in the CommonMark
	// body and in the structured copy of the same text.
	body := strings.Repeat("&", 100000)
	link := gen.Link{Label: "Open in Muster", Url: "https://muster.example.org/alert-groups/AGK7M3QX9P2RTA"}
	input := gen.MessageInput{
		ChannelId: "ch-alerts", Kind: "root", Status: "firing", Color: "#d32f2f", Emoji: "🔴",
		Title: "#42 PodDown", Link: link, Body: body, Buttons: []gen.Button{}, Mentions: []gen.Mention{},
		Layout: &gen.Layout{
			Number: 42, Title: "PodDown", Status: gen.LayoutStatus{Key: "firing", Word: "Firing"},
			Fields: []gen.LayoutField{}, Summary: body, Labels: []gen.LayoutLabel{}, Notices: []string{},
			Alerts: nullable.NewNullNullable[gen.LayoutAlerts](), Assignees: []gen.LayoutPerson{},
			Owner: nullable.NewNullNullable[gen.LayoutPerson](), Links: []gen.LayoutLink{{Label: link.Label, Url: link.Url}},
		},
	}
	wire, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if len(wire) <= 1<<20 || len(wire) > 4<<20 {
		t.Fatalf("expected an escaped request between 1 and 4 MiB, got %d bytes", len(wire))
	}
	payload := ProfilePayload{Request: wire, Body: input.Body, Title: input.Title}
	for _, limit := range []int{100000, 99999} {
		got := MeasureProfile(MarkupCommonMark, limit, payload)
		if got.RequestBytes != len(wire) || got.Used != 100000 || got.Limit != limit || got.Fits != (limit == 100000) {
			t.Fatalf("body limit %d: %+v", limit, got)
		}
	}
}

func TestProfilePreviewChannelBounds(t *testing.T) {
	r := withFake(t, &fakeQueries{})
	for _, tc := range []struct {
		format        Markup
		limit, bridge int
		basis         string
	}{
		{MarkupMarkdown, 16383, 0, "sections"},
		{MarkupHTML, 4096, 0, "sections"},
		{MarkupMrkdwn, 3000, 0, "sections"},
		{MarkupCommonMark, 500, 0, "bridge_floor"},
		{MarkupCommonMark, 711, 711, "bridge_cached"},
	} {
		for _, delta := range []int{-1, 0, 1} {
			in := ProfileRequest{PreviewRequest: PreviewRequest{Format: tc.format}, BridgeLimit: tc.bridge}
			n := tc.limit + delta
			for i := 0; n > 0; i++ {
				width := min(4000, n)
				text := strings.Repeat("x", width)
				if tc.format == MarkupHTML && i == 0 {
					text = "<&👩‍💻" + strings.Repeat("x", width-7)
				}
				in.Blocks = append(in.Blocks, messageprofiles.Block{ID: string(rune('a' + i)), Kind: "custom_text", Settings: map[string]any{"text": text}})
				n -= width + 1
			}
			got := mustLinkPreview(t, r, in)
			b := got.Budget
			if !b.Fits || b.Limit != tc.limit || b.Basis != tc.basis || delta <= 0 && (b.Used != tc.limit+delta || len(got.Diagnostics) > 0) ||
				delta > 0 && !slices.Equal(got.Diagnostics, []BlockDiagnostic{{"a", "optional", "block_removed"}}) {
				t.Fatalf("%s %+d: %+v %+v", tc.format, delta, b, got.Diagnostics)
			}
		}
	}
	for _, n := range []int{49, 50, 51} {
		in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupMrkdwn}}
		for i := range n {
			in.Blocks = append(in.Blocks, messageprofiles.Block{ID: string(rune('a' + i)), Kind: "custom_text", Settings: map[string]any{"text": "x"}})
		}
		got := mustLinkPreview(t, r, in)
		if got.Budget.Blocks != min(n, 50) || len(got.Diagnostics) != max(n-50, 0) {
			t.Fatalf("%d blocks: %+v %+v", n, got.Budget, got.Diagnostics)
		}
	}
}

func TestProfileBudgetNativeEnvelope(t *testing.T) {
	r := withFake(t, &fakeQueries{})
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupCommonMark}, BridgeLimit: 700, Blocks: []messageprofiles.Block{
		{ID: "header", Kind: "heading"},
		{ID: "notes", Kind: "custom_text", Settings: map[string]any{"text": "<light>"}},
		{ID: "controls", Kind: "buttons"},
	}}
	var calls int
	in.NativePayload = func(out ProfilePreview) ProfilePayload {
		calls++
		body := T("en", "test.mark", nil) + "\n" + out.Sections[1].Output
		wire, err := json.Marshal(map[string]string{"chat_id": "fake", "address": strings.Repeat("x", (4<<20)-125), "body": body, "fallback": body})
		if err != nil {
			t.Fatal(err)
		}
		return ProfilePayload{Request: wire, Body: body, Title: out.Sections[0].Block.Header.Text}
	}
	got := mustLinkPreview(t, r, in)
	if calls != 2 || !got.Budget.Fits || got.Budget.Basis != "payload" || got.Sections[1].Output != "" || got.Sections[2].Output == "" ||
		!slices.Equal(got.Diagnostics, []BlockDiagnostic{{"notes", "optional", "block_removed"}}) {
		t.Fatalf("%d candidate(s), %+v %+v", calls, got.Budget, got.Diagnostics)
	}
}
