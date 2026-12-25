// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"slices"
	"strings"
	"testing"
)

// mustKeep are the parts shortening never removes: the title and status, the fields, the footer, the buttons and the
// link to Muster.
func mustKeep(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Errorf("lost %q:\n%s", p, out)
		}
	}
}

// TestShortenOrder is C-29.FR-6, C-29.AC-3 and C-12.FR-11: a Root message of twelve Alerts with a long description
// and summary, laid out within 4,096 characters, loses its description first; tighter limits take the Alerts line, then
// the summary, then the key labels, and always keep the title, the status, the fields, the footer, the buttons and the
// link to Muster.
func TestShortenOrder(t *testing.T) {
	r := newRenderer(t)
	src := source("acknowledged", 12)
	src.Owner = "Alice"
	src.Summary, src.Description = strings.Repeat("s", 1500), strings.Repeat("d", 3000)
	m := r.Root(src, MarkupMarkdown).Message
	if Length(m, MarkupMarkdown) <= 4096 {
		t.Fatalf("the message is only %d characters", Length(m, MarkupMarkdown))
	}
	kept := []string{"[#12 PodDown](https://muster.example.org/alert-groups/AGK7M3QX9P2RTA) — 🟠 Acknowledged",
		"\nSeverity: critical\nRoute: db\nTeams: payments\nStarted: 2026-10-04 14:05 UTC\n", "\nAcknowledged by Alice\n",
		"[Open in Muster](https://muster.example.org/alert-groups/AGK7M3QX9P2RTA)", "[Unack] [Resolve] [Snooze 1 h]"}
	short, truncated := Shorten(m, 4096, MarkupMarkdown)
	out := Layout(short, MarkupMarkdown)
	if !truncated || Length(short, MarkupMarkdown) > 4096 || strings.Contains(out, "ddd") ||
		!strings.Contains(out, "\n"+strings.Repeat("s", 1500)+"\n") ||
		!strings.Contains(out, "\nnamespace=shop · cluster=prod\npod: p1, p3, p4, p5, p6 …and 7 more\n") {
		t.Errorf("4096: shortened %v to %d:\n%s", truncated, Length(short, MarkupMarkdown), out)
	}
	mustKeep(t, out, kept...)
	if Layout(m, MarkupMarkdown) == out || m.Description == "" {
		t.Error("Shorten changed its argument")
	}
	if same, changed := Shorten(m, 0, MarkupMarkdown); changed || Length(same, MarkupMarkdown) != Length(m,
		MarkupMarkdown) {
		t.Error("no limit shortened")
	}
	// The Alerts go next, then the summary, then the key labels; each step goes only as far as it must.
	without := func(m Message, f func(*Message)) Message {
		f(&m)
		return m
	}
	step := without(m, func(m *Message) { m.Description = "" })
	short, _ = Shorten(m, Length(step, MarkupMarkdown)-1, MarkupMarkdown)
	if out := Layout(short, MarkupMarkdown); strings.Contains(out, "pod: p1") || !strings.Contains(out, "sss") ||
		!strings.Contains(out, "namespace=shop") {
		t.Errorf("the alerts:\n%s", out)
	}
	step = without(step, func(m *Message) { m.AlertsLine = nil })
	short, _ = Shorten(m, Length(step, MarkupMarkdown)-1, MarkupMarkdown)
	if out := Layout(short, MarkupMarkdown); strings.Contains(out, "sss") || !strings.Contains(out, "namespace=shop") {
		t.Errorf("the summary:\n%s", out)
	}
	step = without(step, func(m *Message) { m.Summary = "" })
	short, _ = Shorten(m, Length(step, MarkupMarkdown)-1, MarkupMarkdown)
	out = Layout(short, MarkupMarkdown)
	if strings.Contains(out, "namespace=") || short.KeyLabels != nil {
		t.Errorf("the key labels:\n%s", out)
	}
	mustKeep(t, out, kept...)
	// The Fallback template keeps every label: its Alert lines go first, down to the distinct values and the full list.
	ten := source("firing", 10)
	ten.Route.RootMessage = new("{{ fail }}")
	fb := r.Root(ten, MarkupHTML).Message
	short, _ = Shorten(fb, Length(fb, MarkupHTML)-1, MarkupHTML)
	if out := Layout(short, MarkupHTML); len(short.Alerts.Lines) != 0 || !strings.Contains(out, "pod: p1, p2, p3") ||
		!strings.Contains(out, "Full list in Muster") || !strings.Contains(out, "namespace: shop") {
		t.Errorf("fallback lines first:\n%s", out)
	}
}

// TestShortenUnderLayout is C-38.FR-3: under a layout that reverses the blocks, shortening still cuts the description,
// then the Alert list, then the summary, then the key labels, and ShortenCut reports them in that order; the fields of
// the layout, the notices, the footer, the buttons and the link to Muster stay; a hidden block is not counted, so a
// message whose description is hidden fits where the same message with it does not, and the first block cut with the
// description hidden is the Alert list.
func TestShortenUnderLayout(t *testing.T) {
	r := newRenderer(t)
	src := source("acknowledged", 12)
	src.Owner, src.ReopenCount = "Alice", 1
	src.Summary, src.Description = strings.Repeat("s", 1500), strings.Repeat("d", 3000)
	src.Route.MessageLabels = []string{"namespace", "cluster", "owner"}
	l := acLayout()
	l.ShowDescription = true
	l.Order = []string{"alerts", "labels", "text", "fields"}
	src.Route.Layout = &l
	m := r.Root(src, MarkupMarkdown).Message
	kept := []string{"[#12 PodDown](https://muster.example.org/alert-groups/AGK7M3QX9P2RTA) — 🟠 Acknowledged",
		"\nSeverity: critical\nStarted: 2026-10-04 14:05 UTC\nFiring / total: 11 / 12\ncluster: prod\n",
		"\n🔁 Reopened ×1\nAcknowledged by Alice\n",
		"[Open in Muster](https://muster.example.org/alert-groups/AGK7M3QX9P2RTA)", "[Unack] [Resolve] [Snooze 1 h]"}
	without := func(m Message, f func(*Message)) Message {
		f(&m)
		return m
	}
	steps := []Message{m}
	steps = append(steps, without(steps[0], func(m *Message) { m.Description = "" }))
	steps = append(steps, without(steps[1], func(m *Message) { m.AlertsLine = nil }))
	steps = append(steps, without(steps[2], func(m *Message) { m.Summary = "" }))
	steps = append(steps, without(steps[3], func(m *Message) { m.KeyLabels = nil }))
	cuts := []string{CutDescription, CutAlerts, CutSummary, CutLabels}
	for i := 1; i < len(steps); i++ {
		limit := Length(steps[i], MarkupMarkdown)
		short, cut := ShortenCut(m, limit, MarkupMarkdown)
		out := Layout(short, MarkupMarkdown)
		if !slices.Equal(cut, cuts[:i]) || Length(short, MarkupMarkdown) > limit || out != Layout(steps[i],
			MarkupMarkdown) {
			t.Errorf("step %d: cut %v\n%s", i, cut, out)
		}
		mustKeep(t, out, kept...)
	}
	if short, cut := ShortenCut(m, 0, MarkupMarkdown); cut != nil || Layout(short, MarkupMarkdown) !=
		Layout(m, MarkupMarkdown) {
		t.Errorf("no limit cut %v", cut)
	}

	// The description hidden: not counted, and the Alert list goes first.
	l.ShowDescription = false
	hidden := r.Root(src, MarkupMarkdown).Message
	limit := Length(steps[1], MarkupMarkdown)
	if short, cut := ShortenCut(hidden, limit, MarkupMarkdown); cut != nil || short.AlertsLine == nil {
		t.Errorf("a hidden description counted: cut %v", cut)
	}
	if _, cut := ShortenCut(hidden, limit-1, MarkupMarkdown); !slices.Equal(cut, []string{CutAlerts}) {
		t.Errorf("with the description hidden, cut %v", cut)
	}
	// A template's body that loses lines is reported.
	body := Message{Body: &Body{Text: "one\ntwo\nthree", Markup: MarkupMarkdown}}
	if _, cut := ShortenCut(body, 8, MarkupMarkdown); !slices.Equal(cut, []string{CutBody}) {
		t.Errorf("body cut %v", cut)
	}
}

// TestShortenLastResorts: text lines, a template body, notices, the title and the footer are cut when nothing else is
// left.
func TestShortenLastResorts(t *testing.T) {
	m := Message{Heading: &Heading{Number: 1, Title: strings.Repeat("T", 300), URL: "https://m/ag"},
		Body: &Body{Text: strings.Repeat("b", 500), Markup: MarkupMarkdown}, Lines: []string{"one", "two"},
		Notices: []string{"n1", "n2"}, Footer: strings.Repeat("f", 300), Links: []Link{{Text: "Open in Muster",
			URL: "https://m/ag"}}, Buttons: []Button{{Label: "Ack"}}}
	for _, limit := range []int{900, 700, 400, 120} {
		short, changed := Shorten(m, limit, MarkupMarkdown)
		if !changed || Length(short, MarkupMarkdown) > limit {
			t.Errorf("limit %d: %d characters\n%s", limit, Length(short, MarkupMarkdown), Layout(short,
				MarkupMarkdown))
		}
		mustKeep(t, Layout(short, MarkupMarkdown), "Open in Muster", "[Ack]")
	}
	// A template body loses whole lines, never a cut tag.
	m = Message{Body: &Body{Text: "<b>one</b>\n<b>two</b>\n<b>three</b>\n", Markup: MarkupHTML},
		Buttons: []Button{{Label: "Ack"}}}
	short, _ := Shorten(m, 30, MarkupHTML)
	if short.Body == nil || short.Body.Text != "<b>one</b>\n<b>two</b>" {
		t.Errorf("body %+v", short.Body)
	}
	if short, _ := Shorten(m, 6, MarkupHTML); short.Body != nil || short.Footer != "" {
		t.Errorf("body dropped %+v", short)
	}
	if cutEnd("abc", 10) != "…" || cutEnd("abcdef", 2) != "abc…" {
		t.Errorf("cutEnd %q %q", cutEnd("abc", 10), cutEnd("abcdef", 2))
	}
}

// TestAlertsCut is C-38.FR-12 and C-38.AC-8 for the cut report: a Root message of twelve Alerts whose Alert list names
// five, over its limit with the description shown, loses the description first and keeps its Alerts; with the
// description hidden it loses the Alert list first, and the five Alerts it named are reported; a line template's lines
// are counted the same way.
func TestAlertsCut(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 12)
	l := acLayout()
	l.ShowDescription = true
	src.Route.Layout = &l
	shown := r.Root(src, MarkupHTML).Message
	_, cut := ShortenCut(shown, Length(shown, MarkupHTML)-1, MarkupHTML)
	if !slices.Equal(cut, []string{CutDescription}) || AlertsCut(shown, cut) != 0 {
		t.Errorf("description shown: cut %v, %d Alerts", cut, AlertsCut(shown, cut))
	}
	l.ShowDescription = false
	hidden := r.Root(src, MarkupHTML).Message
	_, cut = ShortenCut(hidden, Length(hidden, MarkupHTML)-1, MarkupHTML)
	if !slices.Equal(cut, []string{CutAlerts}) || AlertsCut(hidden, cut) != 5 || hidden.AlertsLine.Total != 12 {
		t.Errorf("description hidden: cut %v, %d Alerts", cut, AlertsCut(hidden, cut))
	}
	lines := Message{AlertsLine: &AlertsLine{Lines: []AlertLine{{Text: "a"}, {Text: "b"}}, Total: 2}}
	if AlertsCut(lines, []string{CutAlerts}) != 2 || AlertsCut(Message{}, []string{CutAlerts}) != 0 {
		t.Error("the lines of a line template")
	}
}

// TestCuttable: the blocks a message has that shortening may cut are, in their order, what shortening reports cut when
// it leaves none of them, without shortening it; a message without them has none. FitTo leaves the Length to whoever
// reads it.
func TestCuttable(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 12)
	l := acLayout()
	l.ShowDescription = true
	src.Route.Layout = &l
	m := r.Root(src, MarkupHTML).Message
	body := m
	body.Body = &Body{Text: "one\ntwo", Markup: MarkupHTML}
	for _, msg := range []Message{m, body} {
		if _, cut := ShortenCut(msg, 1, MarkupHTML); !slices.Equal(Cuttable(msg), cut) {
			t.Errorf("cuttable %v, cut %v", Cuttable(msg), cut)
		}
	}
	if got := Cuttable(Message{Heading: m.Heading, Notices: []string{"n"}}); got != nil {
		t.Errorf("nothing to cut %v", got)
	}
	if f := FitTo(m, 100, MarkupHTML); f.Length != 0 || !f.Shortened || len(f.Cut) == 0 {
		t.Errorf("fit %+v", f.Cut)
	}
}

func TestShortenAttachedTitle(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 2)
	src.AttachedTo = &MainRef{PublicID: "AGMAIN00000001", Number: 1287,
		Title: "Down\r\nnow\u2028" + strings.Repeat("<&ёж", 600)}
	for _, markup := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupPlain, MarkupCommonMark} {
		m := r.Root(src, markup).Message
		original := Layout(m, markup)
		short, changed := Shorten(m, 500, markup)
		out := Layout(short, markup)
		if !changed || Length(short, markup) > 500 || len(short.Links) != 1 || len(short.Buttons) != 0 ||
			!strings.Contains(out, "1287 Down now ") || !strings.Contains(out, "…") ||
			!strings.Contains(out, "/alert-groups/AGMAIN00000001") || Layout(m, markup) != original {
			t.Errorf("%s: shortened to %d characters, %.150s", markup, Length(short, markup), out)
		}
	}
}

func TestShortenNeutralGraphemes(t *testing.T) {
	if got := cutEnd("A👩‍💻BCD", 3); got != "A…" {
		t.Fatalf("split emoji: %q", got)
	}
	if got := shortNeutral("a@\u200beveryone", 3); got != "a…" {
		t.Fatalf("split neutralization: %q", got)
	}
	m := Message{Attached: true, Links: []Link{{Text: "Attached to #42 Ae\u0301more"}}}
	got := FitAttached(m, func(candidate Message) bool {
		return len([]rune(candidate.Links[0].Text)) <= len([]rune("Attached to #42 Ae…"))
	})
	if got.Links[0].Text != "Attached to #42 A…" || m.Links[0].Text == "Attached to #42 A…" {
		t.Fatalf("partial accent or input changed: %+v", got)
	}
	m.Links[0].Text = "Attached to #42 A&"
	got = FitAttached(m, func(candidate Message) bool {
		return len(EscapeHTML(candidate.Links[0].Text)) <= len("Attached to #42 A…")
	})
	if got.Links[0].Text != "Attached to #42 A…" || m.Links[0].Text != "Attached to #42 A&" {
		t.Fatalf("discarded a fitting prefix: %+v", got)
	}
}
