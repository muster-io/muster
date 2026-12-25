// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/templates"
)

// AlertListBlock maps a rendered list back to the bounded sample and keeps
// the visible remainder alongside the rows that produced it.
type AlertListBlock struct {
	Rows                              []AlertDisplayRow
	ResolvedEmoji, MoreLabel, MoreURL string
	MoreFiring, MoreResolved          int64
}

// AlertDisplayRow refers to one source row even if adjacent rows are empty.
type AlertDisplayRow struct {
	RowIndex int
	Output   string
}

func profileString(v any) string {
	s, _ := v.(string)
	return s
}

// identifier uses the full comparison set, including missing vs empty.
// Its precedence also appears in the identifier CTE of GetProfileAlerts.
// A nil result differs from a present label whose name is empty.
func (d profileData) identifier(instance []string, allowed func(string) bool) *string {
	differs := func(key string) bool {
		a, present := d.labels[key]
		return present && !d.common(a) && allowed(key)
	}
	for _, key := range instance {
		if differs(key) {
			return &key
		}
	}
	var first *string
	for key := range d.labels {
		if (first == nil || key < *first) && differs(key) {
			first = &key
		}
	}
	return first
}

// Limit only the Alerts list, without changing the comparison set or
// the independent per-Alert Summary, Description and Annotations areas.
func (p profileLabels) visibleRows(limit *int, lines map[int]string, s map[string]any, block *ProfileBlock, annotations profileAnnotations) {
	if limit != nil {
		p.data.rows = p.data.rows[:*limit]
	}
	p.alertRows(s, block, annotations)
	for j, a := range p.data.rows {
		if line, ok := lines[j]; ok {
			block.Rows[j] = profileRow(a)
			block.Rows[j].Line = line
		}
	}
}

func (p profileLabels) alertRows(s map[string]any, block *ProfileBlock, annotations profileAnnotations) {
	block.Firing, block.Resolved = p.data.firing, p.data.resolved
	block.Format = cmp.Or(profileString(s["format"]), "b")
	selected := profileNames(s["labels"])
	if selected == nil {
		selected = profileNames(s["label_priority"])
		if selected == nil {
			selected = p.src.Route.MessageLabels
		}
	}
	mode := profileString(s["labels"])
	if s["labels"] == nil {
		mode = "distinguishing"
	}
	single := block.Firing+block.Resolved == 1
	var identifier *string
	if !single && mode == "distinguishing" {
		identifier = p.data.identifier(p.src.InstanceLabels, func(key string) bool { return p.allowed(s, key) })
	}
	for i, alert := range p.data.rows {
		row := profileRow(alert)
		if !single || s["single"] != "hidden" {
			row.Labels = p.alertLabels(s, alert, mode, identifier, selected, single, block)
			for _, key := range profileNames(s["annotations"]) {
				raw, ok := alert.Annotations[key]
				pair := profilePair{key, raw}
				if ok && raw != "" && !annotations.shared[pair] && !annotations.rows[i][pair] {
					row.Annotations = append(row.Annotations, annotations.value(s, key, raw))
				}
			}
		}
		block.Rows = append(block.Rows, row)
	}
}

func (p profileLabels) alertLabels(s map[string]any, alert SourceAlert, mode string, identifier *string, selected []string, single bool, block *ProfileBlock) []ProfileValue {
	var labels []ProfileValue
	seen := make(map[string]bool)
	instance := single && s["single"] != "all"
	add := func(names []string) {
		for _, key := range names {
			if block.Format == "a" && len(labels) > 0 {
				return
			}
			raw, ok := alert.Labels[key]
			if !ok || seen[key] || instance && raw == "" || !p.allowed(s, key) || p.shown[profilePair{key, raw}] {
				continue
			}
			seen[key] = true
			p.links.remember(ownerOf(alert), profilePair{key, raw}, valuePosition{block.ID, len(labels), 0})
			labels = append(labels, profileValue(s, key, raw))
		}
	}
	switch {
	case instance:
		add(p.src.InstanceLabels)
		// Prefer a distinguishing pair from the captured Alert over a
		// shared Route label. Explicit selections keep their own order.
		if len(labels) == 0 && mode == "distinguishing" && s["label_priority"] == nil && p.data.addedCommon != nil {
			for _, key := range slices.Sorted(maps.Keys(alert.Labels)) {
				if value, ok := p.data.addedCommon[key]; ok && value == alert.Labels[key] {
					continue
				}
				add([]string{key})
				if len(labels) != 0 {
					break
				}
			}
		}
		if len(labels) == 0 {
			add(selected)
		}
	case single || mode == "all":
		add(selected)
		add(slices.Sorted(maps.Keys(alert.Labels)))
	case mode == "all_differences":
		for _, key := range slices.Sorted(maps.Keys(alert.Labels)) {
			if !p.data.common(p.data.labels[key]) {
				add([]string{key})
			}
		}
	case mode == "distinguishing":
		if identifier != nil {
			add([]string{*identifier})
		}
	default:
		add(selected)
	}
	return labels
}

// Match the line boundaries used by the Message profile template validator.
var profileLineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

// Apply resolution after escaping. A strike cannot cross a line break.
// Plain text and explicitly selected emoji use one prefix per entry.
func profileResolved(text, style, emoji string, format Markup) string {
	text = profileLineBreaks.Replace(text)
	if style == "emoji" || format == MarkupPlain {
		return Escaper(format)(emoji) + " " + text
	}
	if strings.Contains(text, "\n") && strings.Contains(text, "<") {
		switch format {
		case MarkupHTML:
			text = telegramLine(text, 0)
		case MarkupMrkdwn:
			text = slackResolvedLinks(text)
		case MarkupMarkdown, MarkupCommonMark, MarkupPlain:
		}
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			if format == MarkupMrkdwn {
				trimmed = slackStrikeContent(trimmed)
			}
			lines[i] = struck(format, trimmed)
		}
	}
	return strings.Join(lines, "\n")
}

// A Slack link cannot span two separate strikes. Repeat only its original
// destination on each nonempty line of the caption.
func slackResolvedLinks(text string) string {
	var out strings.Builder
	start, linkBytes := 0, 0
	for _, match := range slackProfileLink.FindAllStringSubmatchIndex(text, -1) {
		if text[match[3]] != '|' {
			continue
		}
		caption := text[match[3]+1 : match[1]-1]
		if !strings.Contains(caption, "\n") {
			continue
		}
		out.WriteString(text[start:match[0]])
		prefix := text[match[0] : match[3]+1]
		for i, line := range strings.Split(caption, "\n") {
			if i > 0 {
				out.WriteByte('\n')
			}
			if strings.TrimSpace(line) == "" {
				continue
			}
			out.WriteString(prefix)
			out.WriteString(line)
			out.WriteByte('>')
			// Once the destinations alone exceed the section limit the
			// fit will drop this row. Bound the cost of repeating a URL.
			linkBytes += len(prefix)
			if linkBytes > utf8.UTFMax*slackSectionLimit {
				return out.String()
			}
		}
		start = match[1]
	}
	if start == 0 {
		return text
	}
	out.WriteString(text[start:])
	return out.String()
}

const slackEmphasis = "*_~`"

// In a resolved Line, the outer strike owns the line boundaries. Remove
// template emphasis there, preserving the complete link token, punctuation
// inside a word and characters escaped by EscapeMrkdwn in Alert data.
func slackStrikeContent(line string) string {
	if !strings.ContainsAny(line, slackEmphasis) {
		return line
	}
	boundary := func(b byte) bool {
		return strings.IndexByte(" \t.,!?;:()[]"+slackEmphasis, b) >= 0
	}
	// Copy trusted Mentions intact. A token can occur inside a link
	// caption or next to a word, so keep both boundaries on the full line.
	tokens := templates.Tokens(line)
	var token string
	var plain strings.Builder
	inLink := false
	leftBoundary := true
	for i := 0; i < len(line); i++ {
		if token == "" && len(tokens) > 0 {
			token = templates.MentionToken(tokens[0])
		}
		if token != "" && strings.HasPrefix(line[i:], token) {
			// The preview sees the escaped name here, including a possible
			// trailing dot or a zero-width space after an underscore.
			visible := EscapeMrkdwn(tokenText(tokens[0]))
			leftBoundary = boundary(visible[len(visible)-1])
			tokens = tokens[1:]
			plain.WriteString(token)
			i += len(token) - 1
			token = ""
			continue
		}
		switch line[i] {
		case '<':
			inLink = true
		case '>':
			inLink = false
		}
		strip := !inLink && strings.IndexByte(slackEmphasis, line[i]) >= 0 && !strings.HasPrefix(line[i+1:], zeroWidthSpace) &&
			(leftBoundary || i+1 == len(line) || boundary(line[i+1]))
		if !strip {
			plain.WriteByte(line[i])
		}
		leftBoundary = boundary(line[i])
	}
	return plain.String()
}

// ProfileAlerts gives a structured adapter the visible rows and remainder
// from the same rendering pass as the block's fallback.
func (m Message) ProfileAlerts(b ProfileBlock, format Markup) (*AlertListBlock, string) {
	emoji := Message{Colour: ColourResolved, StatusStyles: m.StatusStyles}.profileEmoji()
	return profileAlertText(b, m.Language, format, emoji)
}

// profileAlertText derives the one remainder from the rows that still
// produce text, so it can be called again after removing complete rows.
func profileAlertText(b ProfileBlock, lang string, format Markup, emoji string) (*AlertListBlock, string) {
	list := &AlertListBlock{ResolvedEmoji: emoji}
	var parts []string
	var firing, resolved int64
	prefix := ""
	for i, row := range b.Rows {
		if row.Line == "" && len(row.Labels)+len(row.Annotations)+len(row.Links) == 0 {
			continue
		}
		text := profileRowText(row, b.Format, format)
		if len(row.Links) > 0 {
			text = strings.TrimSpace(text + " " + namedProfileLinks(row.Links, format))
		}
		if text == "" {
			continue
		}
		if b.Format == "a" && prefix == "" && len(row.Labels) > 0 {
			prefix = Escaper(format)(profileSingleLine(row.Labels[0].Key)) + ": "
		}
		if row.Resolved {
			text = profileResolved(text, b.ResolvedStyle, emoji, format)
			resolved++
		} else {
			firing++
		}
		list.Rows = append(list.Rows, AlertDisplayRow{RowIndex: i, Output: text})
		parts = append(parts, text)
	}
	// A singleton without useful data has no list. In a larger group even
	// an entirely empty first page must account for the eligible Alerts.
	if len(parts) == 0 && b.Firing+b.Resolved <= 1 && (len(b.Rows) != 0 || b.Firing+b.Resolved == 0) {
		return list, ""
	}
	sep := "\n"
	switch b.Format {
	case "a":
		sep = ", "
	case "c":
		sep = "\n\n"
	}
	body := prefix + strings.Join(parts, sep)
	list.MoreFiring = max(b.Firing-firing, 0)
	list.MoreResolved = max(b.Resolved-resolved, 0)
	if list.MoreFiring+list.MoreResolved > 0 {
		list.MoreURL = SafeURL(b.GroupURL)
		list.MoreLabel = profileRemainder(lang, list.MoreFiring, list.MoreResolved)
		if body != "" {
			body += "\n"
		}
		body += link(format, list.MoreLabel, list.MoreURL)
	}
	return list, body
}

// A webhook can include line breaks even in label names.
func profileSingleLine(value string) string {
	if !strings.ContainsAny(value, "\r\n\u0085\u2028\u2029") {
		return value
	}
	return strings.Join(strings.FieldsFunc(profileLineBreaks.Replace(value), func(r rune) bool { return r == '\n' }), " ")
}

func profileRowText(row ProfileRow, layout string, format Markup) string {
	if row.Line != "" {
		return row.Line
	}
	escape := Escaper(format)
	field := func(v ProfileValue, multiline bool) string {
		raw := v.Values[0]
		if !multiline {
			raw = profileSingleLine(raw)
		} else {
			raw = profileLineBreaks.Replace(raw)
		}
		if raw == "" {
			raw = `""`
		}
		text := v.linkedText(0, raw, format)
		if layout == "a" {
			return text
		}
		return escape(profileSingleLine(cmp.Or(v.Alias, v.Key))) + ": " + text
	}
	var labels, annotations []string
	for _, v := range row.Labels {
		labels = append(labels, field(v, false))
	}
	for _, v := range row.Annotations {
		annotations = append(annotations, field(v, layout == "c" || layout == "d"))
	}
	switch layout {
	case "a":
		return strings.Join(labels, ", ")
	case "c":
		return "• " + strings.Join(append(labels, annotations...), "\n")
	case "d":
		if len(annotations) != 0 {
			lines := annotations
			if len(labels) > 0 {
				lines = append([]string{strings.Join(labels, ", ")}, annotations...)
			}
			return "• " + strings.Join(lines, "\n")
		}
	}
	return "• " + strings.Join(append(labels, annotations...), ", ")
}

func profileRemainder(lang string, firing, resolved int64) string {
	if firing == 0 {
		return N(lang, "alerts.moreResolved", resolved, nil)
	}
	text := N(lang, "alerts.moreFiring", firing, nil)
	if resolved > 0 {
		text += " " + N(lang, "alerts.andResolved", resolved, nil)
	}
	return text
}
