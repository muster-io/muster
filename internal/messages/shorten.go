// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Shortening (C-29.FR-6, C-38.FR-3, C-12.FR-11): a message laid out longer than the length limit an adapter declares
// loses, in turn, its description, its Alerts line, its summary and its key labels — in that order whatever the order
// of its Route's layout, a block the layout hides being empty, so that it is neither cut nor counted; then, in a
// message of the Fallback template or a Desired state of an earlier version, its Alert lines (down to the distinct
// values of the differing labels), its common annotations, common labels and group labels, its distinct values and its
// environment; then its text lines and the lines of a template's body, until it fits. The heading, the status, the
// fields, the notices, the footer with its people, the buttons and the links, the one to Muster first, are never
// removed by these steps; only when they cannot fit even alone do the notices go from their end and the title and the
// footer get cut.

// The blocks shortening cuts in the order of C-29.FR-6, as ShortenCut reports them: the description, the Alert list,
// the summary and the key labels, and the lines of a template's body.
const (
	CutDescription = "description"
	CutAlerts      = "alerts"
	CutSummary     = "summary"
	CutLabels      = "labels"
	CutBody        = "body"
)

// Length is the length of m laid out in a markup, in characters.
func Length(m Message, markup Markup) int {
	return utf8.RuneCountInString(Layout(m, markup))
}

// Shorten shortens m to the limit in a markup and says whether it changed anything; a limit of 0 or less is none.
func Shorten(m Message, limit int, markup Markup) (Message, bool) {
	out, changed, _ := shorten(m, limit, markup)
	return out, changed
}

// ShortenCut shortens m as Shorten does and reports the blocks it cut, in the order it cut them (C-38.FR-3, FR-12):
// CutDescription, CutAlerts, CutSummary and CutLabels, and CutBody when a template's body lost lines; none when
// nothing of them was cut.
func ShortenCut(m Message, limit int, markup Markup) (Message, []string) {
	out, _, cut := shorten(m, limit, markup)
	return out, cut
}

// Fit is how a Root message was fitted to a limit (C-38.FR-12): Short, the message as shortening left it, of which a
// preview takes the blocks shortening may cut (Fitted); Cut, the blocks it cut in their order (ShortenCut); Shortened,
// whether it changed anything; and Length, the length measured against the limit, as the adapter that fitted it
// measures it, which only a preview reads and sets. An adapter fits only the part of a message its limit counts, so its
// Short may lack the rest.
type Fit struct {
	Short     Message
	Cut       []string
	Shortened bool
	Length    int
}

// FitTo shortens m to the limit in a markup as Shorten does, as a Fit without its Length, which delivery never reads;
// a limit of 0 or less is none.
func FitTo(m Message, limit int, markup Markup) Fit {
	short, changed, cut := shorten(m, limit, markup)
	return Fit{Short: short, Cut: cut, Shortened: changed}
}

// Cuttable are the blocks of m that shortening may cut, in the order it cuts them (ShortenCut): what a fit that left
// none of them reports cut.
func Cuttable(m Message) []string {
	var out []string
	for _, b := range []struct {
		name string
		has  bool
	}{{CutDescription, m.Description != ""}, {CutAlerts, m.AlertsLine != nil}, {CutSummary, m.Summary != ""},
		{CutLabels, len(m.KeyLabels) > 0}, {CutBody, m.Body != nil}} {
		if b.has {
			out = append(out, b.name)
		}
	}
	return out
}

// Fitted is m with the blocks shortening may cut as short, m fitted to a limit, has them: the description, the Alert
// list, the summary, the key labels, and a template's body and the lines of its Alerts and of the Fallback template;
// the rest of m stays as it is.
func Fitted(m, short Message) Message {
	m.Description, m.AlertsLine, m.Summary, m.KeyLabels, m.Body = short.Description, short.AlertsLine, short.Summary,
		short.KeyLabels, short.Body
	m.Alerts, m.Lines, m.CommonAnnotations, m.CommonLabels, m.GroupLabels, m.Environment = short.Alerts, short.Lines,
		short.CommonAnnotations, short.CommonLabels, short.GroupLabels, short.Environment
	return m
}

// AlertsCut is the number of Alerts that the Alert list of m named and that went with it when shortening cut the
// blocks cut (ShortenCut): its values, or its lines of a line template; 0 when the Alert list stayed (C-38.FR-12).
func AlertsCut(m Message, cut []string) int {
	if m.AlertsLine == nil || !slices.Contains(cut, CutAlerts) {
		return 0
	}
	return max(len(m.AlertsLine.Values), len(m.AlertsLine.Lines))
}

// shorten shortens m to the limit in a markup, says whether it changed anything and reports the blocks it cut.
func shorten(m Message, limit int, markup Markup) (Message, bool, []string) {
	if limit <= 0 || Length(m, markup) <= limit {
		return m, false, nil
	}
	if m.Attached {
		m = FitAttached(m, func(short Message) bool { return Length(short, markup) <= limit })
		if Length(m, markup) <= limit {
			return m, true, nil
		}
	}
	m = cloneMessage(m)
	fits := func() bool { return Length(m, markup) <= limit }
	var cut []string
	// named reports a step that removed something as the block it cut.
	named := func(block string, step func() bool) func() bool {
		return func() bool {
			if !step() {
				return false
			}
			cut = append(cut, block)
			return true
		}
	}
	steps := []func() bool{
		named(CutDescription, func() bool { return clearText(&m.Description) }),
		named(CutAlerts, func() bool { // the Alerts line
			had := m.AlertsLine != nil
			m.AlertsLine = nil
			return had
		}),
		named(CutSummary, func() bool { return clearText(&m.Summary) }),
		named(CutLabels, func() bool { // the key labels
			had := len(m.KeyLabels) > 0
			m.KeyLabels = nil
			return had
		}),
		func() bool { // the Alert lines, down to the distinct values
			if m.Alerts == nil || len(m.Alerts.Lines) == 0 {
				return false
			}
			m.Alerts.Lines = nil
			if m.Alerts.FullList == nil && m.Heading != nil {
				m.Alerts.FullList = &Link{Text: T(m.Language, "alerts.fullList", nil), URL: m.Heading.URL}
			}
			return true
		},
		func() bool { return drop(&m.CommonAnnotations) },
		func() bool { return drop(&m.CommonLabels) },
		func() bool { return drop(&m.GroupLabels) },
		func() bool { // the distinct values, keeping the link to the full list
			if m.Alerts == nil || len(m.Alerts.Distinct) == 0 {
				return false
			}
			m.Alerts.Distinct = nil
			return true
		},
		func() bool { return clearText(&m.Environment) },
	}
	for _, step := range steps {
		if step() && fits() {
			return m, true, cut
		}
	}
	// The text lines and the body go from their end; then, as a last resort for what always shows but cannot fit even
	// alone, the notices go from their end and the title and the footer are cut.
	for len(m.Lines) > 0 && !fits() {
		m.Lines = m.Lines[:len(m.Lines)-1]
	}
	// A body is template output in its markup: it loses whole lines, so that no tag or entity is cut, and goes
	// entirely when one line is still too long.
	if m.Body != nil && !fits() {
		cut = append(cut, CutBody)
	}
	for m.Body != nil && !fits() {
		lines := strings.Split(strings.TrimRight(m.Body.Text, "\n"), "\n")
		if len(lines) <= 1 {
			m.Body = nil
			break
		}
		m.Body = &Body{Text: strings.Join(lines[:len(lines)-1], "\n"), Markup: m.Body.Markup}
	}
	for len(m.Notices) > 0 && !fits() {
		m.Notices = m.Notices[:len(m.Notices)-1]
	}
	if m.Heading != nil && m.Heading.Title != "" && !fits() {
		m.Heading.Title = cutEnd(m.Heading.Title, Length(m, markup)-limit)
	}
	// A footer too long with the Mentions of its people names them by their Muster display names, and is cut only
	// then, so that no token and no markup is ever cut.
	if m.FooterMention != "" && !fits() {
		m.Footer = m.FooterNamed()
		m.FooterMention, m.FooterName = "", ""
	}
	if m.Footer != "" && !fits() {
		m.Footer = cutEnd(m.Footer, Length(m, markup)-limit)
	}
	return m, true, cut
}

// drop empties a label section and says whether it had anything.
func drop(s *[]Label) bool {
	had := len(*s) > 0
	*s = nil
	return had
}

func clearText(s *string) bool {
	had := *s != ""
	*s = ""
	return had
}

// FitAttached shortens just the title in an attached line that exceeds the adapter's limit (C-37.FR-10).
// The line is the first notice of a bridge or the label of the link in a messenger. Fit the neutral text
// before escaping it, measuring the finished message so that neither the link nor an entity is cut in two.
func FitAttached(m Message, fits func(Message) bool) Message {
	if !m.Attached || fits(m) {
		return m
	}
	var line *string
	switch {
	case m.Heading != nil && len(m.Notices) > 0:
		m.Notices = slices.Clone(m.Notices)
		line = &m.Notices[0]
	case len(m.Links) > 0:
		m.Links = slices.Clone(m.Links)
		line = &m.Links[0].Text
	default:
		return m
	}
	// Both translations put the title after "#N ". Keep the number even if no part of the title fits.
	_, number, _ := strings.Cut(*line, "#")
	_, title, ok := strings.Cut(number, " ")
	if !ok || title == "" {
		return m
	}
	prefix := strings.TrimSuffix(*line, title)
	*line = prefix + fitShorterTitle(title, func(short string) bool {
		*line = prefix + short
		return fits(m)
	})
	return m
}

// Replacing even a single final rune with an ellipsis can save units
// after escaping or UTF-16 encoding. Force truncation also at the original
// rune count, since shortNeutral includes the ellipsis in its cap.
func fitShorterTitle(title string, fits func(string) bool) string {
	size := utf8.RuneCountInString(title)
	text := title + ellipsis
	best := ellipsis
	for lo, hi := 1, size; lo <= hi; {
		mid := (lo + hi) / 2
		short := shortNeutral(text, mid)
		if fits(short) {
			best, lo = short, mid+1
		} else {
			hi = mid - 1
		}
	}
	return best
}

// cutEnd removes at least over characters from the end of s, at a character boundary, ending it with "…".
func cutEnd(s string, over int) string {
	return shortNeutral(s, max(utf8.RuneCountInString(s)-over, 1))
}

// Keep the zero-width space that neutralizes an @ together with it.
// Raw alert values are shortened before neutralizing. A composed title
// or footer has already been neutralized.
func shortNeutral(s string, limit int) string {
	out, whole := fitGraphemes(s, limit, 0)
	if !whole && strings.HasSuffix(out, "@"+ellipsis) {
		return strings.TrimSuffix(out, "@"+ellipsis) + ellipsis
	}
	return out
}

// cloneMessage copies the parts of m that shortening changes.
func cloneMessage(m Message) Message {
	if m.Alerts != nil {
		a := *m.Alerts
		m.Alerts = &a
	}
	if m.Heading != nil {
		h := *m.Heading
		m.Heading = &h
	}
	m.Lines = append([]string(nil), m.Lines...)
	m.Notices = append([]string(nil), m.Notices...)
	return m
}
