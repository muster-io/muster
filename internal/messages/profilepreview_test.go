// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"errors"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/templates"
)

func TestProfilePreviewExample(t *testing.T) {
	f := &fakeQueries{group: source("firing", 2), snapshots: [][]byte{webhook("private")}, fail: map[string]error{"ListRouteSnapshots": errBoom}}
	r := withFake(t, f)
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupHTML, Language: "ru", RouteID: "RTAAAAAAAAAAA1"},
		Blocks: []messageprofiles.Block{
			{ID: "a", Kind: "heading"}, {ID: "b", Kind: "summary", Settings: map[string]any{"bold": true}},
			{ID: "c", Kind: "custom_text", Settings: map[string]any{"text": "<b>@everyone</b>"}},
			{ID: "d", Kind: "labels"}, {ID: "e", Kind: "annotations", Settings: map[string]any{"enabled": false}},
			{ID: "f", Kind: "description"}, {ID: "g", Kind: "buttons"},
		}}
	for _, format := range []Markup{MarkupHTML, MarkupMarkdown, MarkupMrkdwn, MarkupCommonMark} {
		in.Format = format
		p, err := r.PreviewProfile(t.Context(), in)
		if err != nil || p.Sample != SampleExample || len(p.Sections) != len(in.Blocks) || !strings.Contains(p.Output, "HighErrorRate") ||
			!strings.Contains(p.Output, "Error rate above 5%") || strings.Contains(p.Output, "private") ||
			strings.Contains(p.Output, "@everyone") || strings.Contains(p.Output, "preview:") || strings.Count(p.Output, "🔴") != 1 {
			t.Fatalf("%s preview %+v, %v", format, p, err)
		}
		for i, b := range in.Blocks {
			if p.Sections[i].ID != b.ID {
				t.Errorf("wrong occurrence %d", i)
			}
		}
		if p.Sections[3].Diagnostic != "block_renderer_unavailable" || p.Sections[4].Status != "hidden" ||
			p.Sections[5].Output == "" || p.Sections[6].Output == "" {
			t.Errorf("%s sections %+v", format, p.Sections)
		}
		if format == MarkupHTML && (!strings.Contains(p.Output, "<b>Error rate above 5%</b>") || !strings.Contains(p.Output, "&lt;b&gt;")) {
			t.Errorf("unsafe HTML: %s", p.Output)
		}
	}
}

func TestProfilePreviewSamples(t *testing.T) {
	f := &fakeQueries{group: source("acknowledged", 2), snapshots: [][]byte{webhook("checkout")}}
	f.group.Summary = "<unsafe> @channel"
	r := withFake(t, f)
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupHTML, AlertGroupID: f.group.PublicID, RouteID: "RTAAAAAAAAAAA1"},
		Blocks: []messageprofiles.Block{{ID: "a", Kind: "heading"}, {ID: "b", Kind: "summary"}}}
	p, err := r.PreviewProfile(t.Context(), in)
	if err != nil || p.Sample != SampleAlertGroup || !strings.Contains(p.Output, "&lt;unsafe&gt; @\u200bchannel") || !strings.Contains(p.Output, "🟠") {
		t.Fatalf("group %+v, %v", p, err)
	}
	in.AlertGroupID, in.SnapshotID = "", "SS000000000000"
	p, err = r.PreviewProfile(t.Context(), in)
	if err != nil || p.Sample != SampleStoredSnapshot {
		t.Errorf("snapshot %+v, %v", p, err)
	}
	f.snapshots = [][]byte{[]byte("bad")}
	if _, err := r.PreviewProfile(t.Context(), in); !errors.Is(err, templates.ErrNotWebhook) {
		t.Errorf("invalid snapshot: %v", err)
	}
	in.RouteID = "RT0000000000ZZ"
	if _, err := r.PreviewProfile(t.Context(), in); !errors.Is(err, ErrRouteNotFound) {
		t.Errorf("foreign Route: %v", err)
	}
}

func TestProfilePreviewDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		kind, event, reason string
		fields              map[string]any
	}{
		{"heading", "acknowledged", "thread_renderer_unavailable", nil},
		{"custom_text", "", "template_renderer_unavailable", map[string]any{"template": "{{ env }}"}},
		{"custom_text", "", "text_format_unavailable", map[string]any{"format": "html"}},
		{"description", "", "annotation_renderer_unavailable", map[string]any{"differences": "per_alert"}},
	} {
		got := profileSection(messageprofiles.Block{Kind: tc.kind, Settings: tc.fields}, Message{}, MarkupHTML, tc.event)
		if got.Status != "unavailable" || got.Diagnostic != tc.reason || got.Output != "" {
			t.Errorf("section %+v", got)
		}
	}
	if got := profileSection(messageprofiles.Block{Kind: "summary"}, Message{}, MarkupHTML, ""); got.Status != "empty" {
		t.Errorf("section %+v", got)
	}
}
