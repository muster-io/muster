// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/templates"
)

// HeaderBlock keeps the plain composed title separate from both the status
// presentation and the Alert Group's stored title.
type HeaderBlock struct {
	Text       string `json:"text"`
	URL        string `json:"url"`
	ShowNumber bool   `json:"show_number"`
	ShowTitle  bool   `json:"show_title"`
	Status     string `json:"status"`
	StatusWord string `json:"status_word"`
	Emoji      string `json:"emoji"`
	Color      string `json:"color"`
}

// StatusStyle resolves the status used in headings and native attachments.
func (m Message) StatusStyle() messageprofiles.StatusStyle {
	var style messageprofiles.StatusStyle
	if s := m.StatusStyles; s != nil {
		switch m.Colour {
		case ColourFiring:
			style = s.Firing
		case ColourAcknowledged:
			style = s.Acknowledged
		case ColourResolved:
			style = s.Resolved
		case ColourSnoozed:
			style = s.Snoozed
		case ColourStorm:
			style = s.Storm
		}
	}
	style.Emoji = cmp.Or(style.Emoji, StatusEmoji(m.Colour))
	style.Color = cmp.Or(style.Color, StatusColour(m.Colour))
	return style
}

func (m Message) profileEmoji() string { return m.StatusStyle().Emoji }

// A caller may supply a rendered title. Composition never executes the
// template, changes the Alert Group or puts the status inside the link.
func profileHeader(m Message, s map[string]any, title string) *HeaderBlock {
	style := m.StatusStyle()
	h := &HeaderBlock{URL: SafeURL(m.Heading.URL), ShowNumber: s["show_number"] != false, ShowTitle: s["show_title"] != false,
		Status: m.Colour, StatusWord: m.StatusWord, Emoji: style.Emoji, Color: style.Color}
	if h.ShowNumber {
		h.Text = fmt.Sprintf("#%d", m.Heading.Number)
	}
	if h.ShowTitle {
		h.Text = strings.TrimSpace(h.Text + " " + profileSingleLine(Value(title)))
	}
	if h.Text == "" {
		h.Text = T(m.Language, "link.open", nil)
	}
	return h
}

func (h HeaderBlock) output(format Markup) string {
	return Escaper(format)(h.Emoji) + " " + link(format, h.Text, h.URL)
}

// TextBlock holds shared Summary or Description values. A differing value
// belonging to one Alert is stored in that occurrence's ProfileRow.
type TextBlock struct {
	Source string   `json:"source"`
	Bold   bool     `json:"bold"`
	Values []string `json:"values"`
}

// Limit the source characters before escaping, so a cut can never separate
// an @ from its neutralization or split a markup escape.
func profileTextValue(raw string, limit int) (string, bool) {
	text, whole := fitGraphemes(templates.StripTokens(raw), limit, ValueCap)
	return Neutralize(text), whole
}

func (p profileAnnotations) textBlock(b messageprofiles.Block, block *ProfileBlock) {
	s := b.Settings
	key := cmp.Or(profileString(s["source"]), b.Kind)
	text := &TextBlock{Source: Value(key), Bold: s["bold"] == true, Values: []string{}}
	block.BodyText = text
	a, ok := p.data.annotations[key]
	if !ok {
		return
	}
	limit := profileNumber(s["limit"], 0)
	add := func(raw string) {
		pair := profilePair{key, raw}
		if raw == "" || p.shared[pair] || p.detailed[pair] {
			return
		}
		value, whole := profileTextValue(raw, limit)
		if value == "" {
			return
		}
		text.Values = append(text.Values, value)
		if whole {
			p.shared[pair] = true
		}
	}
	switch {
	case p.data.common(a), s["differences"] == nil, s["differences"] == "first":
		add(cmp.Or(a.First, a.FirstText))
	case s["differences"] == "unique":
		for _, raw := range a.Samples {
			add(raw)
		}
	case s["differences"] == "per_alert":
		for i, alert := range p.data.rows {
			raw := alert.Annotations[key]
			pair := profilePair{key, raw}
			if raw == "" || p.shared[pair] || p.rows[i][pair] {
				continue
			}
			value, whole := profileTextValue(raw, limit)
			if value == "" {
				continue
			}
			row := profileRow(alert)
			row.Annotations = []ProfileValue{{Key: text.Source, Values: []string{value}}}
			block.Rows = append(block.Rows, row)
			if whole {
				p.claim(i, pair)
			}
		}
	}
}

func profileTextOutput(b ProfileBlock, format Markup, emoji string) string {
	text := b.BodyText
	escape := Escaper(format)
	var lines []string
	add := func(value string, resolved bool) {
		line := escape(profileLineBreaks.Replace(value))
		if resolved {
			line = profileResolved(line, b.ResolvedStyle, emoji, format)
		} else if text.Bold {
			line = profileBold(line, format)
		}
		lines = append(lines, line)
	}
	for _, value := range text.Values {
		add(value, false)
	}
	for _, row := range b.Rows {
		add(row.Annotations[0].Values[0], row.Resolved)
	}
	return strings.Join(lines, "\n")
}
