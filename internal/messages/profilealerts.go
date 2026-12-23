// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

// AlertListBlock maps a rendered list back to the bounded sample in the
// editor. Adapters use the ordered semantic rows in Message instead.
type AlertListBlock struct {
	Rows                     []AlertDisplayRow
	ResolvedEmoji, MoreURL   string
	MoreFiring, MoreResolved int64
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
func (d profileData) identifier(instance []string, allowed func(string) bool) string {
	differs := func(key string) bool {
		a, present := d.labels[key]
		return present && !d.common(a) && allowed(key)
	}
	for _, key := range instance {
		if differs(key) {
			return key
		}
	}
	var first string
	for key := range d.labels {
		if (first == "" || key < first) && differs(key) {
			first = key
		}
	}
	return first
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
	identifier := ""
	if !single && mode == "distinguishing" {
		identifier = p.data.identifier(p.src.InstanceLabels, func(key string) bool { return p.allowed(s, key) })
	}
	for i, alert := range p.data.rows {
		row := profileRow(alert)
		if !single || s["single"] != "hidden" {
			row.Labels = p.alertLabels(s, alert, mode, identifier, selected, single, block.Format == "a")
			for _, key := range profileNames(s["annotations"]) {
				raw, ok := alert.Annotations[key]
				pair := profilePair{key, raw}
				if ok && raw != "" && !annotations.shared[pair] && !annotations.rows[i][pair] {
					row.Annotations = append(row.Annotations, profileValue(s, key, raw))
				}
			}
		}
		block.Rows = append(block.Rows, row)
	}
}

func (p profileLabels) alertLabels(s map[string]any, alert SourceAlert, mode, identifier string, selected []string, single, inline bool) []ProfileValue {
	var labels []ProfileValue
	seen := make(map[string]bool)
	add := func(names []string) {
		for _, key := range names {
			if inline && len(labels) > 0 {
				return
			}
			raw, ok := alert.Labels[key]
			if !ok || seen[key] || single && raw == "" || !p.allowed(s, key) || p.shown[profilePair{key, raw}] {
				continue
			}
			seen[key] = true
			labels = append(labels, profileValue(s, key, raw))
		}
	}
	switch {
	case single && s["single"] != "all":
		add(p.src.InstanceLabels)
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
		if identifier != "" {
			add([]string{identifier})
		}
	default:
		add(selected)
	}
	return labels
}

// Apply resolution after escaping. A strike cannot cross a line break.
// Plain text and explicitly selected emoji use one prefix per entry.
func profileResolved(text, style, emoji string, format Markup) string {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	if style == "emoji" || format == MarkupPlain {
		return Escaper(format)(emoji) + " " + text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines[i] = struck(format, trimmed)
		}
	}
	return strings.Join(lines, "\n")
}

// profileAlertText derives the one remainder from the rows that still
// produce text, so it can be called again after removing complete rows.
func profileAlertText(b ProfileBlock, lang string, format Markup, emoji string) (*AlertListBlock, string) {
	list := &AlertListBlock{ResolvedEmoji: emoji}
	var parts []string
	var firing, resolved int64
	prefix := ""
	for i, row := range b.Rows {
		if len(row.Labels)+len(row.Annotations) == 0 {
			continue
		}
		text := profileRowText(row, b.Format, format)
		if text == "" {
			continue
		}
		if b.Format == "a" && prefix == "" {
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
	if len(parts) == 0 {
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
		more := profileRemainder(lang, list.MoreFiring, list.MoreResolved)
		body += "\n" + link(format, more, list.MoreURL)
	}
	return list, body
}

// A webhook can include line breaks even in label names.
func profileSingleLine(value string) string {
	if !strings.ContainsAny(value, "\r\n") {
		return value
	}
	return strings.Join(strings.FieldsFunc(value, func(r rune) bool { return r == '\r' || r == '\n' }), " ")
}

func profileRowText(row ProfileRow, layout string, format Markup) string {
	escape := Escaper(format)
	field := func(v ProfileValue, multiline bool) string {
		raw := v.Values[0]
		if !multiline {
			raw = profileSingleLine(raw)
		}
		if raw == "" {
			raw = `""`
		}
		text := escape(raw)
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
