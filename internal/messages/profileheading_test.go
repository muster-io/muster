// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/messageprofiles"
)

func TestProfileHeadingComposition(t *testing.T) {
	m := Message{Heading: &Heading{Number: 42, Title: "stored", URL: "https://example.org/alert-groups/42"},
		Colour: ColourFiring, StatusWord: "Firing", Language: "en"}
	for _, tc := range []struct {
		number, title bool
		want          string
	}{
		{true, true, "#42 replacement"}, {false, true, "replacement"}, {true, false, "#42"},
	} {
		h := profileHeader(m, map[string]any{"show_number": tc.number, "show_title": tc.title}, "replacement")
		if h.Text != tc.want || h.ShowNumber != tc.number || h.ShowTitle != tc.title || m.Heading.Title != "stored" ||
			h.output(MarkupHTML) != "🔴 <a href=\"https://example.org/alert-groups/42\">"+tc.want+"</a>" {
			t.Errorf("composition: %+v, source %+v", h, m.Heading)
		}
	}
}

func TestProfileHeadingPalette(t *testing.T) {
	g := source(ColourFiring, 2)
	g.Title = "Queue <slow> @all"
	palette := messageprofiles.Styles{Firing: messageprofiles.StatusStyle{Emoji: "🟣", Color: "#010203"},
		Acknowledged: messageprofiles.StatusStyle{Emoji: "🔵", Color: "#123456"},
		Snoozed:      messageprofiles.StatusStyle{Emoji: "🟡", Color: "#654321"},
		Resolved:     messageprofiles.StatusStyle{Emoji: "✅", Color: "#334455"}}
	raw, err := json.Marshal(palette)
	if err != nil {
		t.Fatal(err)
	}
	r := withFake(t, &fakeQueries{group: g, styles: raw})
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML},
		Blocks: []messageprofiles.Block{{ID: "head", Kind: "heading", Settings: map[string]any{"show_number": false}}}}
	for status, style := range map[string]messageprofiles.StatusStyle{ColourFiring: palette.Firing, ColourAcknowledged: palette.Acknowledged,
		ColourResolved: palette.Resolved, ColourSnoozed: palette.Snoozed} {
		g.Status = status
		for _, lang := range []string{"ru", "en"} {
			in.Language = lang
			out, err := r.PreviewProfile(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			h := out.Message.Blocks[0].Header
			if h == nil || h.Color != style.Color || h.Emoji != style.Emoji || h.Status != status || h.StatusWord != T(lang, "status."+status, nil) ||
				out.Output != style.Emoji+" <a href=\""+r.GroupURL(g.PublicID)+"\">Queue &lt;slow&gt; @\u200ball</a>" || g.Title != "Queue <slow> @all" {
				t.Errorf("%s %s: %+v, %q", lang, status, h, out.Output)
			}
		}
	}
}

func TestProfileIndependentText(t *testing.T) {
	g := source("firing", 3)
	for i, a := range []map[string]string{
		{"headline": "Клéр @all", "detail": "first", "common": "shared"},
		{"headline": "other", "detail": "second\nline", "common": "shared"},
		{"headline": "third", "common": "shared"},
	} {
		g.Alerts[i].Annotations = a
	}
	r := withFake(t, &fakeQueries{group: g, fail: map[string]error{"ListRenderAlerts": errBoom}})
	summary := map[string]any{"source": "headline", "bold": true, "limit": 4}
	description := map[string]any{"source": "detail", "differences": "per_alert", "bold": true}
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML},
		Blocks: []messageprofiles.Block{{ID: "summary", Kind: "summary", Settings: summary}, {ID: "description", Kind: "description", Settings: description}}}
	preview := func() ProfilePreview {
		t.Helper()
		p, err := r.PreviewProfile(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := preview()
	rows := p.Sections[1].Block.Rows
	if p.Sections[0].Output != "<b>Клé…</b>" || p.Sections[1].Output != "<b>first</b>\n<s>second</s>\n<s>line</s>" ||
		len(rows) != 2 || rows[0].Fingerprint != "fp1" || rows[1].Fingerprint != "fp2" || !rows[1].Resolved {
		t.Fatalf("distinct descriptions: %+v", p)
	}
	in.Blocks = append(in.Blocks, messageprofiles.Block{ID: "notes", Kind: "annotations", Settings: map[string]any{"annotations": []string{"headline", "detail"}}})
	if p = preview(); strings.Contains(p.Sections[2].Output, "detail") || !strings.Contains(p.Sections[2].Output, "Клéр @\u200ball") {
		t.Errorf("shortened or per-row ownership: %q", p.Output)
	}
	summary["differences"] = "hide"
	description["source"] = "common"
	if p = preview(); p.Sections[0].Status != "empty" || p.Sections[1].Output != "<b>shared</b>" ||
		len(p.Sections[1].Block.Rows) != 0 || !strings.Contains(p.Sections[2].Output, "detail: first") {
		t.Errorf("hide or common: %q", p.Output)
	}
	description["source"], description["differences"], description["bold"] = "detail", "unique", false
	if p = preview(); p.Sections[1].Output != "first\nsecond\nline" {
		t.Errorf("unique: %q", p.Output)
	}
	description["template"] = "{{ .Status }}"
	if p = preview(); p.Sections[1].Diagnostic != "" || p.Sections[1].Output != "firing" || !strings.Contains(p.Sections[2].Output, "detail: first") {
		t.Errorf("rendered template: %+v", p)
	}
}

func TestProfileTextGraphemes(t *testing.T) {
	// Both limits include the ellipsis. Leave only the complete clusters
	// that fit before it, even when it is the only character left.
	prefix := strings.Repeat("界", (ValueCap-len(ellipsis)-4)/len("界"))
	for _, tc := range []struct {
		name, raw string
		limit     int
		want      string
	}{
		{"joined emoji", "👩‍💻X", 3, "…"},
		{"combining accent", "Ae\u0301X", 3, "A…"},
		{"exact prefix", "👩‍💻XY", 4, "👩‍💻…"},
		{"byte cap", prefix + "👩‍💻", 0, prefix + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := source(ColourFiring, 2)
			for i, suffix := range []string{"", "z"} {
				g.Alerts[i].Annotations = map[string]string{"summary": tc.raw, "description": tc.raw + suffix}
			}
			settings := map[string]any{"differences": "per_alert"}
			if tc.limit > 0 {
				settings["limit"] = tc.limit
			}
			in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML},
				Blocks: []messageprofiles.Block{{ID: "summary", Kind: "summary", Settings: settings},
					{ID: "description", Kind: "description", Settings: settings}}}
			p, err := withFake(t, &fakeQueries{group: g}).PreviewProfile(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			shared, perAlert := p.Sections[0], p.Sections[1]
			if shared.Output != tc.want || len(shared.Block.BodyText.Values) != 1 || len(perAlert.Block.Rows) != 2 ||
				perAlert.Output != tc.want+"\n<s>"+tc.want+"</s>" {
				t.Errorf("shared %q, per Alert %q", shared.Output, perAlert.Output)
			}
		})
	}
}

func TestFitGraphemes(t *testing.T) {
	for _, tc := range []struct {
		raw          string
		runes, bytes int
		want         string
		whole        bool
	}{
		{"e\u0301", 2, 3, "e\u0301", true},
		{"👩‍💻", 3, 0, "👩‍💻", true},
		{"long", 1, 0, "…", false},
		{"long", 0, 2, "", false},
		{"a🇫🇷z", 0, 8, "a…", false},
		{"Ae\u0301XY", 4, 7, "Ae\u0301…", false},
	} {
		if got, whole := fitGraphemes(tc.raw, tc.runes, tc.bytes); got != tc.want || whole != tc.whole {
			t.Errorf("%q at %d runes, %d bytes: %q, whole %v", tc.raw, tc.runes, tc.bytes, got, whole)
		}
	}
}

func TestProfileFirstAvailableText(t *testing.T) {
	g := source("firing", 3)
	for i, v := range []string{"", "", "after limit"} {
		g.Alerts[i].Firing = true
		g.Alerts[i].StartsAt = t0.Add(time.Duration(i) * time.Second)
		g.Alerts[i].Annotations = map[string]string{"custom": v}
	}
	f := &fakeQueries{group: g}
	r := withFake(t, f)
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML},
		Blocks: []messageprofiles.Block{
			{ID: "a", Kind: "summary", Settings: map[string]any{"source": "custom"}},
			{ID: "rows", Kind: "alerts", Settings: map[string]any{"order": "oldest", "limit": 1}},
			{ID: "n", Kind: "annotations", Settings: map[string]any{"annotations": []string{"custom"}, "differences": "first"}},
		}}
	p, err := r.PreviewProfile(t.Context(), in)
	if err != nil || p.Sections[0].Output != "after limit" || p.Sections[2].Output != "custom: &#34;&#34;" || len(f.profileRead.TextKeys) != 1 {
		t.Fatalf("independent first values: %+v %v", p, err)
	}
	g.Alerts[2].Firing = false
	in.Blocks[1].Settings["show_resolved"] = false
	if p, err = r.PreviewProfile(t.Context(), in); err != nil || p.Sections[0].Status != "empty" {
		t.Errorf("hidden text: %+v, %v", p, err)
	}
}
