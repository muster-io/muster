// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/messageprofiles"
)

func previewAlertList(t *testing.T, g *Source, s map[string]any, lang string, markup Markup) ProfileSection {
	t.Helper()
	styles, err := json.Marshal(messageprofiles.Styles{Resolved: messageprofiles.StatusStyle{Emoji: "🌿"}})
	if err != nil {
		t.Fatal(err)
	}
	r := withFake(t, &fakeQueries{group: g, styles: styles})
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: markup, Language: lang},
		Blocks: []messageprofiles.Block{{ID: "list", Kind: "alerts", Settings: s}}}
	p, err := r.PreviewProfile(t.Context(), in)
	if err != nil || len(p.Sections) != 1 || p.Sections[0].Alerts == nil {
		t.Fatalf("list: %+v, %v", p, err)
	}
	part := p.Sections[0]
	if part.Output != "" && (part.Status != "rendered" || len(p.Message.Blocks) != 1 || len(p.Message.Blocks[0].Rows) != len(part.Alerts.Rows)) {
		t.Fatalf("rendered list: %+v", p)
	}
	if part.Output == "" && (part.Status != "empty" || len(p.Message.Blocks) != 0) {
		t.Fatalf("empty list: %+v", p)
	}
	return part
}

func TestProfileAlertFormats(t *testing.T) {
	g := source("firing", 2)
	for i, pod := range []string{"pod-2", "pod-10"} {
		g.Alerts[i].Labels = map[string]string{"pod": pod, "cluster": "x", "node": fmt.Sprint(i)}
		g.Alerts[i].Annotations = map[string]string{"reason": "detail " + pod + "\nnext @all <tag>"}
	}
	for _, tc := range []struct {
		labels any
		keys   []string
		inline bool
	}{
		{"distinguishing", []string{"pod"}, true},
		{"all_differences", []string{"node", "pod"}, false},
		{[]string{"node"}, []string{"node"}, true},
		{[]string{"pod", "node"}, []string{"pod", "node"}, false},
		{"selected", []string{"pod", "cluster"}, false},
		{"all", []string{"pod", "cluster", "node"}, false},
	} {
		var line string
		for _, format := range []string{"a", "b", "c", "d"} {
			if format == "a" && !tc.inline {
				continue
			}
			s := map[string]any{"labels": tc.labels, "format": format, "label_priority": []string{"pod", "cluster"}}
			section := previewAlertList(t, g, s, "en", MarkupHTML)
			if len(section.Alerts.Rows) != 2 || section.Alerts.MoreURL != "" {
				t.Fatalf("format %s: %+v", format, section)
			}
			for _, row := range section.Block.Rows {
				var got []string
				for _, label := range row.Labels {
					got = append(got, label.Key)
				}
				if !slices.Equal(got, tc.keys) {
					t.Fatalf("%s/%v: %v", format, tc.labels, got)
				}
			}
			switch format {
			case "a":
				if strings.Count(section.Output, ": ") != 1 || strings.Contains(section.Output, "\n") || !strings.Contains(section.Output, ", <s>") {
					t.Errorf("inline: %q", section.Output)
				}
			case "b":
				line = section.Output
				if strings.Count(line, "\n") != 1 {
					t.Errorf("lines: %q", line)
				}
			case "c":
				if !strings.Contains(section.Output, "\n\n") {
					t.Errorf("sections: %q", section.Output)
				}
			case "d":
				if section.Output != line {
					t.Errorf("D without annotations: %q, B: %q", section.Output, line)
				}
			}
		}
	}
	for _, markup := range []Markup{MarkupHTML, MarkupMarkdown, MarkupCommonMark, MarkupMrkdwn} {
		s := map[string]any{"format": "d", "labels": []string{"pod"}, "annotations": []string{"reason"}}
		part := previewAlertList(t, g, s, "en", markup)
		lines := strings.Split(part.Alerts.Rows[1].Output, "\n")
		if len(lines) != 3 || strings.Contains(part.Output, "@all") || markup == MarkupHTML && strings.Contains(part.Output, "<tag>") {
			t.Fatalf("unsafe %s: %q", markup, part.Output)
		}
		for _, item := range lines {
			l, r := "~~", "~~"
			if markup == MarkupHTML {
				l, r = "<s>", "</s>"
			}
			if markup == MarkupMrkdwn {
				l, r = "~", "~"
			}
			if !strings.HasPrefix(item, l) || !strings.HasSuffix(item, r) {
				t.Errorf("unstruck line: %q", item)
			}
		}
		s["resolved_style"] = "emoji"
		part = previewAlertList(t, g, s, "en", markup)
		if !strings.HasPrefix(part.Alerts.Rows[1].Output, "🌿 ") || strings.Count(part.Output, "🌿") != 1 {
			t.Errorf("emoji: %q", part.Output)
		}
	}
}

func TestProfileAlertOrderBeforeLimit(t *testing.T) {
	g := source("firing", 7)
	for i, name := range []string{"pod-10", "pod-2", "pod-2", "missing", "pod-10", "pod-2", "missing"} {
		a := &g.Alerts[i]
		a.AlertID = int64(100 - i)
		a.Labels = map[string]string{"node": fmt.Sprint(i)}
		if name != "missing" {
			a.Labels["pod"] = name
		}
		a.Firing = i < 4
		a.StartsAt = t0.Add(time.Duration(i) * time.Minute)
		if !a.Firing && i < 6 {
			end := t0.Add(-time.Duration(i) * time.Minute)
			a.EndsAt = &end
		}
	}
	for _, tc := range []struct {
		active, resolved string
		ids              []int64
	}{
		{"identifier", "identifier", []int64{98, 99, 100, 97, 95, 96, 94}},
		{"label", "label", []int64{98, 99, 100, 97, 95, 96, 94}},
		{"oldest", "latest", []int64{100, 99, 98, 97, 96, 95, 94}},
		{"newest", "latest", []int64{97, 98, 99, 100, 96, 95, 94}},
	} {
		for _, limit := range []int{1, 5, 20} {
			s := map[string]any{"labels": []string{"node"}, "order": tc.active, "order_label": "pod", "resolved_order": tc.resolved, "resolved_order_label": "pod", "limit": limit}
			part := previewAlertList(t, g, s, "en", MarkupHTML)
			var ids []int64
			for _, row := range part.Block.Rows {
				ids = append(ids, row.AlertID)
			}
			if !slices.Equal(ids, tc.ids[:min(limit, len(tc.ids))]) {
				t.Errorf("%+v, limit %d: %v", tc, limit, ids)
			}
		}
	}
	g.Alerts[3].Labels["pod"] = ""
	s := map[string]any{"limit": 1, "labels": []string{"node"}}
	if got := previewAlertList(t, g, s, "en", MarkupHTML).Block.Rows[0].AlertID; got != 97 {
		t.Errorf("empty is present: %d", got)
	}
	s["exclude"] = []string{"po*"}
	if got := previewAlertList(t, g, s, "en", MarkupHTML).Block.Rows[0].AlertID; got != 100 {
		t.Errorf("excluded identifier: %d", got)
	}
	s["allow"] = []string{"pod"}
	if got := previewAlertList(t, g, s, "en", MarkupHTML).Block.Rows[0].AlertID; got != 97 {
		t.Errorf("local exception: %d", got)
	}
}

func TestProfileSingleAlert(t *testing.T) {
	g := source("firing", 1)
	g.Alerts[0].Labels = map[string]string{"node": "n", "zone": "eu"}
	s := map[string]any{"labels": []string{"node"}}
	if part := previewAlertList(t, g, s, "en", MarkupHTML); part.Output != "• node: n" || part.Alerts.MoreURL != "" {
		t.Errorf("fallback: %q", part.Output)
	}
	g.Alerts[0].Labels["pod"] = "p"
	if part := previewAlertList(t, g, s, "en", MarkupHTML); part.Output != "• pod: p" {
		t.Errorf("instance: %q", part.Output)
	}
	s["single"] = "all"
	if part := previewAlertList(t, g, s, "en", MarkupHTML); part.Output != "• node: n, pod: p, zone: eu" {
		t.Errorf("all: %q", part.Output)
	}
	s["single"] = "hidden"
	if part := previewAlertList(t, g, s, "en", MarkupHTML); part.Output != "" || part.Alerts.MoreURL != "" {
		t.Errorf("hidden: %q", part.Output)
	}
	s["single"] = "instance"
	s["exclude"] = []string{"pod", "node"}
	if part := previewAlertList(t, g, s, "en", MarkupHTML); part.Output != "" || part.Alerts.MoreURL != "" || len(part.Alerts.Rows) != 0 {
		t.Errorf("empty: %+v", part)
	}
}

func TestProfileAlertRemainder(t *testing.T) {
	g := source("firing", 10)
	for i := range g.Alerts {
		g.Alerts[i].Firing = true
	}
	s := map[string]any{"format": "a", "limit": 1}
	part := previewAlertList(t, g, s, "en", MarkupHTML)
	if len(part.Alerts.Rows) != 1 || part.Alerts.MoreFiring != 9 || part.Alerts.MoreResolved != 0 || strings.Count(part.Output, "<a href=") != 1 || !strings.Contains(part.Output, "9 more firing") || !strings.HasSuffix(part.Alerts.MoreURL, "/"+g.PublicID) {
		t.Fatalf("one of ten: %+v", part)
	}
	g.Alerts = g.Alerts[:6]
	for i := range g.Alerts {
		g.Alerts[i].Firing = i < 2
	}
	for _, tc := range []struct{ lang, text string }{{"en", "1 more firing and 4 resolved"}, {"ru", "Ещё 1 активный и 4 закрытых"}} {
		part = previewAlertList(t, g, s, tc.lang, MarkupHTML)
		if !strings.Contains(part.Output, tc.text) || strings.Count(part.Output, "</a>") != 1 || part.Alerts.MoreFiring != 1 || part.Alerts.MoreResolved != 4 {
			t.Errorf("mixed: %q", part.Output)
		}
	}
	s["show_resolved"] = false
	part = previewAlertList(t, g, s, "en", MarkupHTML)
	if part.Alerts.MoreFiring != 1 || part.Block.Resolved != 0 || strings.Contains(part.Output, "resolved") {
		t.Errorf("hidden: %+v", part)
	}
	s["show_resolved"], s["limit"] = true, 20
	part = previewAlertList(t, g, s, "en", MarkupHTML)
	b := part.Block
	b.Rows = b.Rows[:1]
	list, out := profileAlertText(b, "en", MarkupHTML, "🟢")
	if list.MoreFiring != 1 || list.MoreResolved != 4 || strings.Count(out, "</a>") != 1 {
		t.Errorf("shortened: %q", out)
	}
	for _, tc := range []struct {
		n              int64
		active, closed string
	}{{1, "1 активный", "1 закрытый"}, {2, "2 активных", "2 закрытых"}, {5, "5 активных", "5 закрытых"}} {
		for _, check := range []struct {
			lang string
			f, r int64
			want string
		}{
			{"ru", tc.n, 0, "Ещё " + tc.active}, {"ru", 0, tc.n, "Ещё " + tc.closed}, {"ru", tc.n, tc.n, "Ещё " + tc.active + " и " + tc.closed},
			{"en", tc.n, 0, fmt.Sprintf("%d more firing", tc.n)}, {"en", 0, tc.n, fmt.Sprintf("%d more resolved", tc.n)},
			{"en", tc.n, tc.n, fmt.Sprintf("%d more firing and %d resolved", tc.n, tc.n)},
		} {
			if got := profileRemainder(check.lang, check.f, check.r); got != check.want {
				t.Errorf("got %q, want %q", got, check.want)
			}
		}
	}
}

func TestProfileAlertLineBreaks(t *testing.T) {
	g := source("firing", 2)
	for i := range g.Alerts {
		g.Alerts[i].Labels = map[string]string{"pod\nname": "foo\r\nbar"}
		g.Alerts[i].Annotations = map[string]string{"reason": "one\rtwo\r\nthree"}
	}
	s := map[string]any{"format": "b", "labels": []string{"pod\nname"}, "annotations": []string{"reason"}}
	part := previewAlertList(t, g, s, "en", MarkupHTML)
	if row := part.Alerts.Rows[1].Output; row != "<s>• pod name: foo bar, reason: one two three</s>" {
		t.Errorf("one line: %q", row)
	}
	s["format"] = "d"
	part = previewAlertList(t, g, s, "en", MarkupHTML)
	if row := part.Alerts.Rows[1].Output; row != "<s>• pod name: foo bar</s>\n<s>reason: one</s>\n<s>two</s>\n<s>three</s>" {
		t.Errorf("separate lines: %q", row)
	}
}

func TestProfileAlertRemainderWithoutVisibleRows(t *testing.T) {
	g := source("firing", 3)
	delete(g.Alerts[2].Labels, "pod") // Oldest firing Alert, ahead of both usable rows.
	s := map[string]any{"labels": []string{"pod"}, "order": "oldest", "limit": 1}
	for _, tc := range []struct {
		show     bool
		resolved int64
		text     string
	}{{true, 1, "2 more firing and 1 resolved"}, {false, 0, "2 more firing"}} {
		s["show_resolved"] = tc.show
		part := previewAlertList(t, g, s, "en", MarkupHTML)
		if len(part.Block.Rows) != 1 || part.Block.Rows[0].Fingerprint != "fp3" || len(part.Alerts.Rows) != 0 ||
			part.Alerts.MoreFiring != 2 || part.Alerts.MoreResolved != tc.resolved ||
			part.Output != link(MarkupHTML, tc.text, part.Alerts.MoreURL) || strings.Count(part.Output, "</a>") != 1 {
			t.Errorf("show resolved %v: %+v, %+v", tc.show, part, part.Alerts)
		}
	}
	g.Alerts = g.Alerts[1:]
	if part := previewAlertList(t, g, s, "en", MarkupHTML); part.Output != "" || part.Alerts.MoreFiring != 0 || part.Alerts.MoreResolved != 0 || part.Alerts.MoreURL != "" {
		t.Errorf("only one eligible: %+v", part)
	}
}

func TestProfileSingleEmptyValue(t *testing.T) {
	g := source("firing", 1)
	g.Alerts[0].Labels = map[string]string{"pod": "", "zone": ""}
	s := map[string]any{"labels": []string{"zone"}, "single": "instance"}
	if part := previewAlertList(t, g, s, "en", MarkupPlain); part.Output != "" {
		t.Errorf("empty instance: %q", part.Output)
	}
	s["single"] = "all"
	if part := previewAlertList(t, g, s, "en", MarkupPlain); part.Output != `• zone: "", pod: ""` {
		t.Errorf("all: %q", part.Output)
	}
}

func TestProfileAlertUnicodeLineBreaks(t *testing.T) {
	for _, br := range []string{"\u0085", "\u2028", "\u2029"} {
		key := "pod" + br + "name"
		g := source("firing", 2)
		for i := range g.Alerts {
			g.Alerts[i].Labels = map[string]string{key: "foo" + br + "bar"}
			g.Alerts[i].Annotations = map[string]string{"reason": "one" + br + "two"}
		}
		for _, markup := range []Markup{MarkupHTML, MarkupMarkdown, MarkupMrkdwn, MarkupCommonMark} {
			s := map[string]any{"labels": []string{key}, "format": "a"}
			part := previewAlertList(t, g, s, "en", markup)
			if part.Output != "pod name: foo bar, "+struck(markup, "foo bar") {
				t.Errorf("%q %s A: %q", br, markup, part.Output)
			}
			s["annotations"] = []string{"reason"}
			s["format"] = "b"
			part = previewAlertList(t, g, s, "en", markup)
			if row := part.Alerts.Rows[1].Output; row != struck(markup, "• pod name: foo bar, reason: one two") {
				t.Errorf("%q %s B: %q", br, markup, row)
			}
			s["format"] = "d"
			part = previewAlertList(t, g, s, "en", markup)
			want := struck(markup, "• pod name: foo bar") + "\n" + struck(markup, "reason: one") + "\n" + struck(markup, "two")
			if row := part.Alerts.Rows[1].Output; row != want {
				t.Errorf("%q %s D: %q", br, markup, row)
			}
		}
	}
}

func TestProfileAlertEmptyIdentifier(t *testing.T) {
	g := source("firing", 2)
	g.Alerts[1].Firing = true
	g.Alerts[0].Labels = map[string]string{"": "host-10", "node": "A"}
	g.Alerts[1].Labels = map[string]string{"": "host-2", "node": "B"}
	s := map[string]any{"limit": 1}
	for range 16 {
		part := previewAlertList(t, g, s, "en", MarkupHTML)
		row := part.Block.Rows[0]
		if row.Fingerprint != "fp2" || len(row.Labels) != 1 || row.Labels[0].Key != "" || row.Labels[0].Values[0] != "host-2" {
			t.Fatalf("empty name is the first differing key: %+v", row)
		}
	}
	s["exclude"] = []string{"*"}
	if part := previewAlertList(t, g, s, "en", MarkupHTML); part.Block.Rows[0].Fingerprint != "fp1" {
		t.Error("no allowed identifier must not use the value at an empty key")
	}
}

func TestSlackProfileResolvedMarkup(t *testing.T) {
	const link = "<https://example.org/a_b/~user?x=1&amp;y=2|logs>"
	value := EscapeMrkdwn("~pod_name~ *note*")
	text := "*" + link + "*\r\n\x60line two\x60\n~already struck~\n" + value + "\nraw_name"
	want := "~" + link + "~\n~line two~\n~already struck~\n~" + value + "~\n~raw_name~"
	if got := profileResolved(text, "strike", "✅", MarkupMrkdwn); got != want {
		t.Fatalf("resolved Lines %q, want %q", got, want)
	}
	if got := profileResolved("_first_\nsecond", "emoji", "🌿", MarkupMrkdwn); got != "🌿 _first_\nsecond" {
		t.Fatalf("explicit emoji %q", got)
	}
}

func TestSlackProfileMultilineLink(t *testing.T) {
	const url = "https://example.org/log"
	for _, br := range []string{"\n", "\r\n"} {
		g := source(ColourResolved, 1)
		g.Alerts[0].Firing = false
		g.Alerts[0].Annotations["description"] = "first" + br + "second"
		settings := map[string]any{"format": "d", "show_resolved": true, "resolved_style": "strike",
			"template": "<" + url + "|{{ .Annotations.description }}>"}
		part := previewAlertList(t, g, settings, "en", MarkupMrkdwn)
		if want := "~<" + url + "|first>~\n~<" + url + "|second>~"; part.Output != want {
			t.Errorf("break %q: %q, want %q", br, part.Output, want)
		}
	}
	const links = "<https://a|one\n\ntwo> and <https://b|three\nfour>"
	const want = "~<https://a|one>~\n\n~<https://a|two> and <https://b|three>~\n~<https://b|four>~"
	if got := profileResolved(links, "strike", "✅", MarkupMrkdwn); got != want {
		t.Errorf("adjacent links %q", got)
	}
	// Repeating a long destination must remain bounded and visibly over
	// budget so that the fit drops the entire row.
	long := "<" + url + strings.Repeat("x", 1000) + "|" + strings.Repeat("line\n", 1000) + "end>"
	got := profileResolved(long, "strike", "✅", MarkupMrkdwn)
	if len(got) > 20000 || MeasureProfile(MarkupMrkdwn, 0, ProfilePayload{Sections: []string{got}}).Fits {
		t.Errorf("oversized link expanded to %d bytes", len(got))
	}
}

func TestSlackProfileURLCaptions(t *testing.T) {
	const url = "https://prom.example/graph?owner=@ops&amp;g0.tab=1"
	const text = "@start <" + url + "|@ops> <" + url + "> <@U1> <broken@ops"
	const want = "@\u200bstart <" + url + "|@\u200bops> <" + url + "> <@\u200bU1> <broken@\u200bops"
	if got := neutralizeProfileTemplate(text, MarkupMrkdwn); got != want {
		t.Fatalf("Slack links %q", got)
	}
}
