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
	data     profileData
	shared   map[profilePair]bool
	detailed map[profilePair]bool
	rows     []map[profilePair]bool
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
				rows[i].Annotations = append(rows[i].Annotations, profileValue(s, key, value))
				if Cap(value) == value {
					if p.rows[i] == nil {
						p.rows[i] = make(map[profilePair]bool)
					}
					p.rows[i][pair], p.detailed[pair] = true, true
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
			v.Values = append(v.Values, Value(raw))
			p.shared[pair] = Cap(raw) == raw
		}
	}
	if len(v.Values) > 0 {
		block.Items = append(block.Items, v)
	}
}

// A disabled or unavailable text block cannot reserve an annotation. Never
// infer the values used by a free template from its output.
func (p profileAnnotations) annotationBlocks(blocks []messageprofiles.Block, sections []ProfileSection, src *Source, out []ProfileBlock) {
	for i, b := range blocks {
		if sections[i].Status != "rendered" || b.Settings["template"] != nil {
			continue
		}
		var value string
		switch b.Kind {
		case "summary":
			value = src.Summary
		case "description":
			value = src.Description
		default:
			continue
		}
		if Cap(value) == value {
			p.shared[profilePair{b.Kind, value}] = true
		}
	}
	for i, b := range blocks {
		if b.Kind == "annotations" && b.Settings["enabled"] != false {
			p.annotations(b.Settings, &out[i])
		}
	}
}
