// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/muster-io/muster/internal/messageprofiles"
)

// Compare original pairs, before applying aliases, value caps or markup.
// A multi-value aggregate can suppress another occurrence of the same
// aggregate, but must leave the individual Alerts' details available.
type profilePair struct{ key, value string }

type profileLabels struct {
	src        *Source
	data       profileData
	exclusions []string
	shown      map[profilePair]bool
}

func profileMask(pattern, key string) bool {
	prefix, rest, wildcard := strings.Cut(pattern, "*")
	if !wildcard {
		return key == prefix
	}
	if !strings.HasPrefix(key, prefix) {
		return false
	}
	key = key[len(prefix):]
	for {
		part, tail, more := strings.Cut(rest, "*")
		if !more {
			return strings.HasSuffix(key, part)
		}
		_, after, ok := strings.Cut(key, part)
		if !ok {
			return false
		}
		key, rest = after, tail
	}
}

func (p profileLabels) allowed(s map[string]any, key string) bool {
	if slices.Contains(profileNames(s["allow"]), key) {
		return true
	}
	matches := func(pattern string) bool { return profileMask(pattern, key) }
	return !slices.ContainsFunc(profileNames(s["exclude"]), matches) &&
		(s["inherit_exclusions"] == false || !slices.ContainsFunc(p.exclusions, matches))
}

func profileValue(s map[string]any, key string, values ...string) ProfileValue {
	aliases, _ := s["aliases"].(map[string]any)
	alias, _ := aliases[key].(string)
	v := ProfileValue{Key: Value(key), Alias: Value(alias)}
	for _, value := range values {
		v.Values = append(v.Values, Value(value))
	}
	return v
}

// Determine ownership in precedence order, then emit the blocks in document
// order. Rebuilding from the surviving blocks releases a removed occurrence.
func labelPriority(b messageprofiles.Block) int {
	if b.Settings["labels"] != nil || b.Settings["source"] == "route" {
		return 0
	}
	switch b.Settings["source"] {
	case "group":
		return 1
	case "common":
		return 2
	}
	return 3
}

func (p profileLabels) labelBlocks(blocks []messageprofiles.Block, out []ProfileBlock) {
	var indices []int
	for i, b := range blocks {
		if b.Kind == "labels" && b.Settings["enabled"] != false {
			indices = append(indices, i)
		}
	}
	slices.SortStableFunc(indices, func(i, j int) int {
		return cmp.Compare(labelPriority(blocks[i]), labelPriority(blocks[j]))
	})
	for _, i := range indices {
		p.labels(blocks[i].Settings, &out[i])
	}
}

func (p profileLabels) labels(s map[string]any, block *ProfileBlock) {
	source, _ := s["source"].(string)
	block.Source = cmp.Or(source, "all")
	block.Format, _ = s["format"].(string)
	block.BoldNames = s["bold_names"] == true
	caption, set := s["caption"].(string)
	if !set && (source == "group" || source == "common") {
		caption = T(p.src.Route.Language, "labels."+source, nil)
	}
	block.Caption = Value(caption)
	names := profileNames(s["labels"])
	if s["labels"] == nil {
		switch source {
		case "group":
			names = p.src.KeyLabels
		case "route":
			names = p.src.Route.MessageLabels
		default:
			names = slices.Sorted(maps.Keys(p.data.labels))
		}
	}
	for _, key := range names {
		if !p.allowed(s, key) {
			continue
		}
		a := p.data.labels[key]
		if source == "group" {
			v, ok := p.src.KeyValues[key]
			if !ok {
				continue
			}
			a = profileAggregate{Distinct: 1, Samples: []string{v}}
		}
		if a.Distinct == 0 || source == "common" && !p.data.common(a) {
			continue
		}
		if v, ok := p.aggregate(s, key, a); ok {
			block.Items = append(block.Items, v)
		}
	}
}

func (p profileLabels) aggregate(s map[string]any, key string, a profileAggregate) (ProfileValue, bool) {
	v := profileValue(s, key)
	show := 1
	if a.Distinct > 1 {
		switch s["distinct_values"] {
		case "hidden":
			return v, false
		case "unique":
			show = profileNumber(s["distinct_limit"], 5)
		default:
			v.Count = a.Distinct
			return v, true
		}
	}
	values := a.Samples[:min(len(a.Samples), show)]
	for _, value := range values {
		pair := profilePair{key, value}
		detail, exists := p.shown[pair]
		if !exists || s["repeat"] == true {
			v.Values = append(v.Values, Value(value))
			if Cap(value) == value {
				p.shown[pair] = detail || a.Distinct == 1
			}
		}
	}
	v.Remaining = a.Distinct - int64(len(values))
	return v, len(v.Values) > 0
}

// The row identities and allowed pairs are available before formatting.
// Selection, presentation and overflow links belong to the Alert list.
func (p profileLabels) rows(s map[string]any, block *ProfileBlock) {
	block.Firing, block.Resolved = p.data.firing, p.data.resolved
	for _, a := range p.data.rows {
		row := profileRow(a)
		names := profileNames(s["labels"])
		if names == nil {
			names = slices.Sorted(maps.Keys(a.Labels))
		}
		for _, k := range names {
			value, ok := a.Labels[k]
			if !ok || !p.allowed(s, k) || p.shown[profilePair{k, value}] ||
				s["labels"] == "all_differences" && p.data.common(p.data.labels[k]) {
				continue
			}
			row.Labels = append(row.Labels, profileValue(s, k, value))
		}
		block.Rows = append(block.Rows, row)
	}
}

func profileItemsText(b ProfileBlock, lang string, format Markup) string {
	escape := Escaper(format)
	var parts []string
	add := func(v ProfileValue) {
		var values []string
		for _, raw := range v.Values {
			if raw == "" {
				raw = `""`
			}
			values = append(values, escape(raw))
		}
		text := strings.Join(values, ", ")
		if v.Count > 0 {
			text = N(lang, "labels.values", v.Count, nil)
		} else if v.Remaining > 0 {
			text += " " + T(lang, "alerts.more", Args{"count": strconv.FormatInt(v.Remaining, 10)})
		}
		if b.Format != "values" {
			name := escape(cmp.Or(v.Alias, v.Key))
			if b.BoldNames {
				name = profileBold(name, format)
			}
			text = name + ": " + text
		}
		parts = append(parts, text)
	}
	for _, v := range b.Items {
		add(v)
	}
	for _, row := range b.Rows {
		for _, v := range row.Annotations {
			add(v)
		}
	}
	sep := " · "
	if b.Format == "lines" || b.Kind == "annotations" {
		sep = "\n"
	}
	if len(parts) != 0 && b.Caption != "" {
		parts = append([]string{profileBold(escape(b.Caption), format)}, parts...)
	}
	return strings.Join(parts, sep)
}

func profileBold(text string, format Markup) string {
	switch format {
	case MarkupHTML:
		return "<b>" + text + "</b>"
	case MarkupMrkdwn:
		return "*" + text + "*"
	case MarkupPlain:
		return text
	default:
		return "**" + text + "**"
	}
}
