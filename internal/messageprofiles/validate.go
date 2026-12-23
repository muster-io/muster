// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/muster-io/muster/internal/publicid"
)

// FieldError refers to the original draft, before inheritance and reordering.
type FieldError struct{ Pointer, Code, Detail string }

func (e *FieldError) Error() string           { return e.Pointer + ": " + e.Detail }
func invalid(path, detail string) *FieldError { return &FieldError{path, "invalid_format", detail} }
func pointerKey(k string) string {
	return strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1")
}

func movable(kind string) bool {
	return kind != "" && kind != "heading" && kind != "service" && kind != "buttons"
}

// An occurrence is declared once in the whole draft, including independent
// channels. Changes use the existing ID instead of adding a second occurrence.
func (d Draft) validateIDs() error {
	seen := map[string]bool{}
	check := func(path string, blocks []Block) error {
		for i, b := range blocks {
			id, err := publicid.Parse(publicid.MessageBlock, b.ID)
			if err != nil {
				return invalid(fmt.Sprintf("%s/blocks/%d/id", path, i), "Expected a Message block ID.")
			}
			if seen[id] {
				return &FieldError{fmt.Sprintf("%s/blocks/%d/id", path, i), "duplicate", "This Message block ID is already in use."}
			}
			seen[id] = true
		}
		return nil
	}
	if err := check("/document", d.Document.Blocks); err != nil {
		return err
	}
	for _, ch := range channels {
		if err := check("/profile_channels/"+ch, d.ProfileChannels[ch].Blocks); err != nil {
			return err
		}
	}
	if err := check("/route_override", d.Route.Blocks); err != nil {
		return err
	}
	for _, ch := range channels {
		if err := check("/route_channels/"+ch, d.RouteChannels[ch].Blocks); err != nil {
			return err
		}
	}
	return nil
}

func validateKind(kind string, kinds map[string]bool, i int, layer Layer, path string) error {
	switch kind {
	case "heading", "summary", "description", "alerts", "links", "service", "buttons":
		if kinds[kind] {
			return &FieldError{path + "/kind", "duplicate", "This block may occur only once."}
		}
	case "information", "labels", "annotations", "custom_text":
	default:
		return invalid(path+"/kind", "Unknown Message block kind.")
	}
	if layer == ProfileCommon {
		if (i == 0) != (kind == "heading") {
			return invalid(path+"/kind", "The first block must be the Heading.")
		}
		if kinds["buttons"] || kinds["service"] && kind != "buttons" {
			return invalid(path+"/kind", "Service information and Buttons belong at the end.")
		}
	}
	return nil
}

// applySettings only copies explicit values. Reset removes an edit before applying
// the layer and therefore restores the inherited value and its original source.
func applySettings(kind string, dst map[string]any, sources map[string]Layer, paths map[string]string,
	values map[string]any, reset []string, layer Layer, path, resetPath string) error {
	skip := map[string]bool{}
	for i, key := range reset {
		if skip[key] || !settingAllowed(kind, key) {
			return invalid(fmt.Sprintf("%s/%d", resetPath, i), "Expected a distinct setting of this block.")
		}
		skip[key] = true
	}
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if skip[key] {
			continue
		}
		p := path + "/" + pointerKey(key)
		v := values[key]
		if !settingAllowed(kind, key) {
			return invalid(p, "This setting does not apply to this block.")
		}
		if err := validateValue(kind, key, v, p); err != nil {
			return err
		}
		dst[key], sources[key] = v, layer
		if paths != nil {
			paths[key] = p
		}
	}
	return nil
}

var controls = map[string][]string{
	"heading":     {"show_title", "show_number", "template"},
	"summary":     {"source", "bold", "differences", "template", "limit"},
	"description": {"source", "bold", "differences", "template", "limit"},
	"information": {"fields", "caption"},
	"labels":      {"source", "format", "bold_names", "distinct_values", "distinct_limit", "labels", "caption", "exclude", "allow"},
	"annotations": {"annotations", "differences", "caption"},
	"alerts":      {"single", "show_resolved", "resolved_order", "resolved_style", "format", "labels", "order", "limit", "annotations", "template", "exclude", "allow"},
	"links":       {"rules", "placement"},
	"custom_text": {"text", "template", "format"},
	"service":     {"fields"},
	"buttons":     {},
}

func settingAllowed(kind, key string) bool {
	if kind == "thread" {
		kind = "alerts"
	}
	return key == "enabled" || slices.Contains(controls[kind], key)
}

func stringList(v any) ([]string, bool) {
	switch a := v.(type) {
	case []string:
		return a, true
	case []any:
		result := make([]string, 0, len(a))
		for _, item := range a {
			s, ok := item.(string)
			if !ok || s == "" {
				return nil, false
			}
			result = append(result, s)
		}
		return result, true
	}
	return nil, false
}

func validateValue(kind, key string, v any, path string) error {
	s, isString := v.(string)
	valid := false
	switch key {
	case "enabled", "show_number", "show_title", "show_resolved", "bold", "bold_names":
		_, valid = v.(bool)
		if kind == "heading" && key == "enabled" && v == false {
			return invalid(path, "The Heading must remain visible.")
		}
	case "limit", "distinct_limit":
		n, ok := v.(float64)
		if i, intOK := v.(int); intOK {
			n, ok = float64(i), true
		}
		if !ok || n != math.Trunc(n) {
			return invalid(path, "Expected a positive integer.")
		}
		if (kind == "alerts" || kind == "thread") && (n < 1 || n > 20) {
			return &FieldError{path, "out_of_range", "The Alert limit must be between 1 and 20."}
		}
		valid = n >= 1
	case "fields", "annotations", "exclude", "allow":
		_, valid = stringList(v)
	case "rules":
		if s == "all" {
			return nil
		}
		ids, ok := stringList(v)
		if !ok {
			break
		}
		seen := map[string]bool{}
		for i, id := range ids {
			normalized, err := publicid.Parse(publicid.LinkRule, id)
			if err != nil || seen[normalized] {
				return invalid(fmt.Sprintf("%s/%d", path, i), "Expected a distinct Link rule ID.")
			}
			seen[normalized] = true
		}
		valid = true
	case "labels":
		_, valid = stringList(v)
		if kind != "labels" && isString {
			valid = slices.Contains([]string{"distinguishing", "all_differences", "all", "selected"}, s)
		}
	case "format":
		switch kind {
		case "alerts", "thread":
			valid = slices.Contains([]string{"a", "b", "c", "d"}, s)
		case "labels":
			valid = slices.Contains([]string{"inline", "lines", "values"}, s)
		default:
			valid = isString && s != ""
		}
	case "differences":
		valid = slices.Contains([]string{"first", "per_alert", "unique", "hide"}, s)
	case "text", "template", "caption":
		valid = isString
	default:
		valid = isString && s != ""
	}
	if !valid {
		return invalid(path, "Invalid value for this setting.")
	}
	return nil
}

// Check combinations only after merging a layer. Name the field in the draft
// that supplied the incompatible value, even when a different layer orders it.
func (r *Resolved) validateCombination() error {
	var alerts, description Block
	for _, b := range r.Blocks {
		if b.Settings["enabled"] == false {
			continue
		}
		switch b.Kind {
		case "heading":
			if b.Settings["show_title"] == false && b.Settings["show_number"] == false && b.Settings["template"] == nil {
				return invalid(r.Sources[b.ID].paths["show_title"], "The Heading needs a title or number.")
			}
		case "alerts":
			alerts = b
		case "description":
			description = b
		}
	}
	if alerts.Settings["format"] != "a" {
		return nil
	}
	const detail = "Inline format A needs one label and no per-Alert text. Use D for detailed rows."
	if description.Settings["differences"] == "per_alert" {
		return invalid(r.Sources[description.ID].paths["differences"], detail)
	}
	paths := r.Sources[alerts.ID].paths
	labels := alerts.Settings["labels"]
	if values, ok := stringList(labels); ok && len(values) != 1 || !ok && labels != nil && labels != "distinguishing" {
		return invalid(paths["labels"], detail)
	}
	if rows, _ := stringList(alerts.Settings["annotations"]); len(rows) > 0 {
		return invalid(paths["annotations"], detail)
	}
	if template, _ := alerts.Settings["template"].(string); strings.ContainsAny(template, "\r\n") {
		return invalid(paths["template"], detail)
	}
	return nil
}
