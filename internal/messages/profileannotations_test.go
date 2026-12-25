// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/messageprofiles"
)

func TestProfileAnnotationDifferences(t *testing.T) {
	g := source("firing", 3)
	for i, v := range []string{"pod-10", "pod-2", "pod-2"} {
		a := &g.Alerts[i]
		a.AlertID = int64(100 + i)
		a.Fingerprint = "same"
		a.Episode = 1
		a.IntegrationID = []string{"NT0000000000AA", "NT0000000000AB", "NT0000000000AC"}[i]
		a.Annotations = map[string]string{"note": v, "summary": g.Summary, "description": g.Description, "detail": "<ok> @all"}
	}
	f := &fakeQueries{group: g}
	r := withFake(t, f)
	settings := map[string]any{"aliases": map[string]any{"note": "Reason", "detail": "<details>"}}
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML}, Blocks: []messageprofiles.Block{
		{ID: "a", Kind: "annotations", Settings: settings},
		{ID: "summary", Kind: "summary"},
		{ID: "description", Kind: "description"},
		{ID: "b", Kind: "annotations", Settings: map[string]any{"annotations": []any{"note"}, "aliases": map[string]any{"note": "Other"}}},
	}}
	preview := func() ProfilePreview {
		t.Helper()
		p, err := r.PreviewProfile(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(p.Output, g.Summary) != 1 || strings.Count(p.Output, g.Description) != 1 || strings.Contains(p.Output, "@all") ||
			!strings.Contains(p.Output, "&lt;details&gt;: &lt;ok&gt; @\u200ball") {
			t.Fatalf("rendered text: %q", p.Output)
		}
		return p
	}
	p := preview()
	rows := p.Sections[0].Block.Rows
	if len(rows) != 3 || rows[0].AlertID != 100 || rows[2].IntegrationID != "NT0000000000AB" || !rows[2].Resolved ||
		!strings.Contains(p.Sections[0].Output, "<s>Reason: pod-2</s>") ||
		rows[2].Annotations[0].Values[0] != "pod-2" || p.Sections[3].Status != "empty" {
		t.Fatalf("per-Alert values: %+v", p.Sections)
	}
	settings["differences"] = "first"
	if p = preview(); !strings.Contains(p.Sections[0].Output, "Reason: pod-10") || len(p.Sections[3].Block.Rows) != 2 {
		t.Fatalf("first: %+v", p.Sections)
	}
	settings["differences"] = "unique"
	if p = preview(); !slices.Equal(p.Sections[0].Block.Items[1].Values, []string{"pod-2", "pod-10"}) ||
		p.Sections[3].Output != "" {
		t.Fatalf("unique: %+v", p.Sections)
	}
	settings["differences"] = "hide"
	if p = preview(); strings.Contains(p.Sections[0].Output, "Reason") || len(p.Sections[3].Block.Rows) != 3 {
		t.Fatalf("hide: %+v", p.Sections)
	}
	settings["differences"] = "per_alert"
	in.Blocks[3].Settings["differences"] = "unique"
	if p = preview(); p.Sections[3].Status != "empty" {
		t.Fatalf("per-Alert details repeated as shared values: %+v", p.Sections)
	}
	delete(in.Blocks[3].Settings, "differences")
	in.Blocks[3].Settings["repeat"] = true
	if p = preview(); len(p.Sections[3].Block.Rows) != 3 || !strings.Contains(p.Sections[3].Output, "Other") {
		t.Fatalf("repeat: %+v", p.Sections)
	}
}

func TestProfileSampleIgnoresWebhookCommonValues(t *testing.T) {
	body := []byte(`{"status":"firing","groupLabels":{"alertname":"Pods"},"commonLabels":{"node":"old"},
		"commonAnnotations":{"reason":"old"},"alerts":[
		{"status":"firing","fingerprint":"a","labels":{"node":"new"},"annotations":{"reason":"new"}},
		{"status":"resolved","fingerprint":"b","labels":{"node":"other"},"annotations":{}}]}`)
	r := withFake(t, &fakeQueries{snapshots: [][]byte{body}})
	s := map[string]any{"limit": 1, "show_resolved": false}
	in := ProfileRequest{PreviewRequest: PreviewRequest{SnapshotID: "SS000000000000", Format: MarkupHTML}, Blocks: []messageprofiles.Block{
		{ID: "l", Kind: "labels", Settings: map[string]any{"source": "common"}},
		{ID: "a", Kind: "annotations", Settings: map[string]any{"differences": "hide"}}, {ID: "rows", Kind: "alerts", Settings: s},
	}}
	p, err := r.PreviewProfile(t.Context(), in)
	if err != nil || strings.Contains(p.Output, "old") || strings.Count(p.Output, "new") != 2 || p.Sections[2].Block.Resolved != 0 {
		t.Fatalf("hidden: %+v, %v", p, err)
	}
	s["show_resolved"] = true
	if p, err = r.PreviewProfile(t.Context(), in); err != nil || p.Sections[0].Output != "" || p.Sections[1].Output != "" ||
		!strings.Contains(p.Sections[2].Output, "1 more resolved") || len(p.Sections[2].Block.Rows) != 1 || p.Sections[2].Block.Resolved != 1 {
		t.Fatalf("visible but clipped: %+v, %v", p, err)
	}
}
