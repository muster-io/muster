// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/muster-io/muster/internal/templates"
)

// Telegram strike must start and end within one line. Close nested
// elements before the break and reopen their original tags (including
// the escaped href) on the next line. Shorten only decoded text nodes,
// so a limit never cuts an entity, a tag or a grapheme.
func telegramLine(text string, limit int) string {
	type tag struct{ open, close string }
	var stack []tag
	var out strings.Builder
	d := xml.NewDecoder(strings.NewReader(text))
	for {
		start := d.InputOffset()
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			return out.String()
		}
		if err != nil {
			return text
		}
		raw := text[start:d.InputOffset()]
		switch v := token.(type) {
		case xml.StartElement:
			stack = append(stack, tag{raw, "</" + v.Name.Local + ">"})
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			for i, line := range strings.Split(string(v), "\n") {
				if i > 0 {
					for _, t := range slices.Backward(stack) {
						out.WriteString(t.close)
					}
					out.WriteByte('\n')
					for _, t := range stack {
						out.WriteString(t.open)
					}
				}
				if limit > 0 {
					line, _ = fitGraphemes(line, limit, 0)
				}
				out.WriteString(EscapeHTML(line))
			}
			continue
		}
		out.WriteString(raw)
	}
}

// At the point where the last resolved row would disappear, try to
// retain it with shorter text. Search against the whole actual payload.
// During preparation capture at most the widest usable row. At replay
// the same reduction may be necessary with the current heading or Lead.
func (f *profileFit) shortenTelegramRow(i, last int) bool {
	if f.in.Format != MarkupHTML || f.Budget.Fits {
		return false
	}
	section := &f.Sections[i]
	saved := *section
	row := saved.Block.Rows[last]
	if !row.Resolved {
		return false
	}
	text := profileRowText(row, saved.Block.Format, MarkupHTML)
	if text == "" {
		return false
	}
	text = templates.ReplaceTokens(text, func(t templates.Token) string { return Neutralize(EscapeHTML(tokenText(t))) })
	emoji := Message{Colour: ColourResolved, StatusStyles: f.Message.StatusStyles}.profileEmoji()
	section.Block.Rows = slices.Clone(saved.Block.Rows)
	// A rendered Line supersedes the original values. Format A retains
	// the first key for the prefix shared by all rows.
	if saved.Block.Format == "a" && len(row.Labels) > 0 {
		row.Labels = []ProfileValue{{Key: row.Labels[0].Key}}
	} else {
		row.Labels = nil
	}
	row.Annotations = nil
	try := func(n int) bool {
		row.Line = telegramLine(text, n)
		section.Block.Rows[last] = row
		section.Alerts, section.Output = profileAlertText(section.Block, f.Message.Language, MarkupHTML, emoji)
		f.compose()
		return f.Budget.Fits
	}
	if try(1) {
		n := sort.Search(f.Budget.Limit, func(j int) bool { return !try(j + 1) })
		if n > 0 && try(n) {
			if f.recorder == nil {
				f.Diagnostics = append(f.Diagnostics, BlockDiagnostic{section.ID, "optional", "alert_shortened"})
				return true
			}
			f.recorder.capture(f.ProfilePreview)
		}
	}
	*section = saved
	f.compose()
	return false
}

func (f *profileFit) shortenBeforeRemoval(step []blockChange) bool {
	for _, c := range step {
		for i, s := range f.Sections {
			if c.ID != s.ID || s.Block.Kind != "alerts" {
				continue
			}
			keep := c.Keep
			if c.Value != nil {
				keep = len(c.Value.Rows)
			}
			if n := len(s.Block.Rows); n > keep && f.shortenTelegramRow(i, n-1) {
				return true
			}
		}
	}
	return false
}
