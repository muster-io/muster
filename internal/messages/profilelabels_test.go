// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/messageprofiles"
)

func TestProfileLabelExclusionsAndOwnership(t *testing.T) {
	g := source("firing", 2)
	for i := range g.Alerts {
		g.Alerts[i].Labels["zone"] = "eu"
		g.Alerts[i].Labels["tmp_name"] = "private"
	}
	g.KeyLabels = append(g.KeyLabels, "zone")
	g.KeyValues["zone"] = "eu"
	f := &fakeQueries{group: g, exclusions: []string{"zone", "tmp_*"}}
	r := withFake(t, f)
	blocks := []messageprofiles.Block{
		{ID: "head", Kind: "heading"},
		{ID: "all", Kind: "labels", Settings: map[string]any{"source": "all", "aliases": map[string]any{"zone": "secret", "tmp_name": "visible"}}},
		{ID: "common", Kind: "labels", Settings: map[string]any{"source": "common", "allow": []any{"zone"}, "aliases": map[string]any{"zone": "Region"}}},
		{ID: "preferred", Kind: "labels", Settings: map[string]any{"labels": []any{"zone"}, "aliases": map[string]any{"zone": "Location"}, "allow": []string{"zone"}}},
		{ID: "rows", Kind: "alerts"},
	}
	preview := func() ProfilePreview {
		t.Helper()
		p, err := r.PreviewProfile(t.Context(), ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML}, Blocks: blocks})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(p.Output, "secret") || strings.Contains(p.Output, "private") || strings.Contains(p.Output, "visible") {
			t.Fatalf("excluded name revealed through alias: %s", p.Output)
		}
		for _, row := range p.Sections[4].Block.Rows {
			for _, v := range row.Labels {
				if v.Key == "zone" || v.Key == "tmp_name" {
					t.Fatalf("exception escaped its own block: %+v", row)
				}
			}
		}
		return p
	}
	p := preview()
	if p.Sections[3].Output != "Location: eu" || strings.Contains(p.Sections[2].Output, "Region") || strings.Count(p.Output, "eu") != 1 {
		t.Fatalf("precedence: %+v", p.Sections)
	}
	blocks[2].Settings["repeat"] = true
	if p = preview(); !strings.Contains(p.Sections[2].Output, "Region: eu") || strings.Count(p.Output, "eu") != 2 {
		t.Fatalf("explicit repeat: %+v", p.Sections)
	}
	blocks[2].Settings["repeat"] = false
	blocks[3].Settings["enabled"] = false
	if p = preview(); !strings.Contains(p.Sections[2].Output, "Region: eu") || p.Sections[3].Status != "hidden" {
		t.Fatalf("hidden occurrence claimed its pair: %+v", p.Sections)
	}
	delete(blocks[2].Settings, "allow")
	blocks[2].Settings["inherit_exclusions"] = false
	blocks[2].Settings["exclude"] = []string{"tmp*"}
	if p = preview(); !strings.Contains(p.Output, "Region: eu") {
		t.Fatalf("local exclusions: %+v", p.Sections)
	}
}

func TestProfileDistinctValuesAndRows(t *testing.T) {
	g := source("firing", 7)
	for i, v := range []string{"6", "2", "1", "2", "4", "3", "5"} {
		g.Alerts[i].Labels["n"] = v
	}
	g.KeyValues["namespace"] = "original"
	s := map[string]any{"labels": []string{"n"}}
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Language: "ru", Format: MarkupHTML}, Blocks: []messageprofiles.Block{
		{ID: "g", Kind: "labels", Settings: map[string]any{"source": "group", "format": "lines", "bold_names": true}},
		{ID: "n", Kind: "labels", Settings: s},
		{ID: "rows", Kind: "alerts", Settings: map[string]any{"labels": []string{"n"}, "limit": 5}},
	}}
	r := withFake(t, &fakeQueries{group: g})
	for _, mode := range []string{"count", "unique", "hidden"} {
		s["distinct_values"] = mode
		p, err := r.PreviewProfile(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		n := p.Sections[1]
		if !strings.Contains(p.Sections[0].Output, "<b>namespace</b>: original") || len(p.Sections[2].Block.Rows) != 5 ||
			!slices.Equal(p.Sections[2].Block.Rows[0].Labels[0].Values, []string{"6"}) {
			t.Fatalf("Group key, row or count: %+v", p.Sections)
		}
		switch mode {
		case "count":
			if n.Block.Items[0].Count != 6 || !strings.Contains(n.Output, "6 значений") {
				t.Errorf("count: %+v", n)
			}
		case "unique":
			if !slices.Equal(n.Block.Items[0].Values, []string{"1", "2", "3", "4", "5"}) || n.Block.Items[0].Remaining != 1 {
				t.Errorf("unique: %+v", n)
			}
		case "hidden":
			if n.Output != "" || n.Status != "empty" {
				t.Errorf("hidden: %+v", n)
			}
		}
	}
}

func TestProfileShortenedValueLeavesOtherOccurrences(t *testing.T) {
	g := source("firing", 1)
	g.Alerts[0].Labels["long"] = strings.Repeat("界", ValueCap/len("界")+1)
	r := withFake(t, &fakeQueries{group: g})
	s := map[string]any{"labels": []string{"long"}}
	p, err := r.PreviewProfile(t.Context(), ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML}, Blocks: []messageprofiles.Block{
		{ID: "a", Kind: "labels", Settings: s}, {ID: "b", Kind: "labels", Settings: s}, {ID: "c", Kind: "alerts", Settings: s},
	}})
	if err != nil || strings.Count(p.Output, "long: ") != 2 || len(p.Sections[2].Block.Rows[0].Labels) != 1 {
		t.Fatalf("shortened label claimed its pair: %+v, %v", p, err)
	}
}

func TestProfileMask(t *testing.T) {
	for _, tc := range []struct {
		pattern, key string
		want         bool
	}{
		{"a*b*c", "abc", true}, {"*host/*", "a.host/id", true}, {"a**", "a", true}, {"abc*abc", "abc", false},
		{"zone", "timezone", false}, {"*", "", true}, {"a*bc*d", "abcd", true}, {"a*bc*d", "abdd", false},
		{"app.kubernetes.io/*", "app.kubernetes.io/name", true}, {"*h?", "host", false},
	} {
		if profileMask(tc.pattern, tc.key) != tc.want {
			t.Errorf("mask %+v", tc)
		}
	}
}
