// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"maps"
	"slices"

	"github.com/muster-io/muster/internal/messageprofiles"
)

// Shared values can claim a pair for the whole Alert Group. Individual
// values claim just their own row, even for identical fingerprints.
type profileAnnotations struct {
	withLinks bool
	data      profileData
	shared    map[profilePair]bool
	detailed  map[profilePair]bool
	rows      []map[profilePair]bool
}

func (p profileAnnotations) value(s map[string]any, key, raw string) ProfileValue {
	v := profileValue(s, key)
	p.addValue(&v, raw)
	return v
}

func (p profileAnnotations) addValue(v *ProfileValue, raw string) {
	if p.withLinks {
		if url := SafeURL(raw); url != "" {
			if v.annotationURLs == nil {
				v.annotationURLs = make(map[int]string)
			}
			v.annotationURLs[len(v.Values)] = url
		}
	}
	v.Values = append(v.Values, Value(raw))
}

func (p profileAnnotations) annotations(s map[string]any, block *ProfileBlock) {
	caption, _ := s["caption"].(string)
	block.Caption = Value(caption)
	names := profileNames(s["annotations"])
	if s["annotations"] == nil {
		names = slices.Sorted(maps.Keys(p.data.annotations))
	}
	var rows []ProfileRow
	for _, key := range names {
		a, ok := p.data.annotations[key]
		if !ok {
			continue
		}
		switch {
		case p.data.common(a), s["differences"] == "first":
			p.add(s, block, key, []string{a.First})
		case s["differences"] == "unique":
			p.add(s, block, key, a.Samples)
		case s["differences"] != "hide":
			if rows == nil {
				for _, alert := range p.data.rows {
					rows = append(rows, profileRow(alert))
				}
			}
			for i, alert := range p.data.rows {
				value, present := alert.Annotations[key]
				pair := profilePair{key, value}
				if !present || s["repeat"] != true && (p.shared[pair] || p.rows[i][pair]) {
					continue
				}
				rows[i].Annotations = append(rows[i].Annotations, p.value(s, key, value))
				if Cap(value) == value {
					p.claim(i, pair)
				}
			}
		}
	}
	for _, row := range rows {
		if len(row.Annotations) > 0 {
			block.Rows = append(block.Rows, row)
		}
	}
}

func (p profileAnnotations) add(s map[string]any, block *ProfileBlock, key string, values []string) {
	v := profileValue(s, key)
	for _, raw := range values {
		pair := profilePair{key, raw}
		if s["repeat"] == true || !p.shared[pair] && !p.detailed[pair] {
			p.addValue(&v, raw)
			p.shared[pair] = Cap(raw) == raw
		}
	}
	if len(v.Values) > 0 {
		block.Items = append(block.Items, v)
	}
}

func (p profileAnnotations) claim(i int, pair profilePair) {
	if p.rows[i] == nil {
		p.rows[i] = make(map[profilePair]bool)
	}
	p.rows[i][pair], p.detailed[pair] = true, true
}

// Visible text takes precedence over an Annotations block anywhere in
// the document. A missing, shortened or unavailable value reserves nothing.
func (p profileAnnotations) annotationBlocks(blocks []messageprofiles.Block, out []ProfileBlock) {
	for i, b := range blocks {
		if (b.Kind == "summary" || b.Kind == "description") && b.Settings["enabled"] != false && b.Settings["template"] == nil {
			p.textBlock(b, &out[i])
		}
	}
	for i, b := range blocks {
		if b.Kind == "annotations" && b.Settings["enabled"] != false {
			p.annotations(b.Settings, &out[i])
		}
	}
}

// A named link owns its URL, even when the Annotations block precedes it.
func (b *ProfileBlock) removeLinkedAnnotations(urls map[string]bool) {
	remove := func(items []ProfileValue) []ProfileValue {
		for i := range items {
			v := &items[i]
			if v.annotationURLs == nil {
				continue
			}
			visible := v.Values[:0]
			for j, text := range v.Values {
				if !urls[v.annotationURLs[j]] {
					visible = append(visible, text)
				}
			}
			clear(v.Values[len(visible):])
			v.Values, v.annotationURLs = visible, nil
		}
		return slices.DeleteFunc(items, func(v ProfileValue) bool { return len(v.Values) == 0 })
	}
	if b.Kind == "annotations" {
		b.Items = remove(b.Items)
	}
	for i := range b.Rows {
		b.Rows[i].Annotations = remove(b.Rows[i].Annotations)
	}
}
