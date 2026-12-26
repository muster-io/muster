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
type FieldError struct {
	Pointer, Code, Detail string
	Line, Column          int
}

func (e *FieldError) Error() string { return e.Pointer + ": " + e.Detail }
func fieldError(path, code, detail string) *FieldError {
	return &FieldError{Pointer: path, Code: code, Detail: detail}
}
func invalid(path, detail string) *FieldError { return fieldError(path, "invalid_format", detail) }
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
				return fieldError(fmt.Sprintf("%s/blocks/%d/id", path, i), "duplicate", "This Message block ID is already in use.")
			}
			seen[id] = true
		}
		return nil
	}
	if err := check("/document", d.Document.Blocks); err != nil {
		return err
	}
	for _, ch := range channels {
		if err := check(d.channelsPath+"/profile_channels/"+ch, d.ProfileChannels[ch].Blocks); err != nil {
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
			return fieldError(path+"/kind", "duplicate", "This block may occur only once.")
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

// Earlier profiles accepted arbitrary non-empty custom text formats. Delivery
// must keep skipping just that block when it cannot render the format, even
// when another channel or a disabled block carries it. Drafts stay strict.
type settingPolicy uint8

const (
	draftSettings settingPolicy = iota
	storedSettings
)

// applySettings only copies explicit values. Reset removes an edit before applying
// the layer and therefore restores the inherited value and its original source.
func (policy settingPolicy) applySettings(kind string, dst map[string]any, sources map[string]Layer, paths map[string]string,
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
		if key == "rules" {
			rules, err := canonicalRules(v, p)
			if err != nil {
				return err
			}
			v = rules
		} else if err := policy.validateValue(kind, key, v, p); err != nil {
			return err
		}
		dst[key], sources[key], paths[key] = v, layer, p
	}
	return nil
}

var controls = map[string][]string{
	"heading":     {"show_title", "show_number", "template"},
	"summary":     {"source", "bold", "differences", "template", "limit"},
	"description": {"source", "bold", "differences", "template", "limit"},
	"information": {"fields", "caption", "captions", "icons"},
	"labels":      {"source", "format", "bold_names", "distinct_values", "distinct_limit", "labels", "caption", "exclude", "allow", "inherit_exclusions", "aliases", "repeat"},
	"annotations": {"annotations", "differences", "caption", "aliases", "repeat"},
	"alerts":      {"single", "show_resolved", "resolved_order", "resolved_order_label", "resolved_style", "format", "labels", "label_priority", "order", "order_label", "limit", "annotations", "template", "exclude", "allow", "inherit_exclusions"},
	"links":       {"rules", "placement"},
	"custom_text": {"text", "template", "format"},
	"service":     {"fields", "icons", "show_time"},
	"buttons":     {},
}

func settingAllowed(kind, key string) bool {
	if kind == "thread" {
		if key == "links_enabled" || key == "placement" {
			return true
		}
		kind = "alerts"
	}
	if key == "priority" {
		return movable(kind) && kind != "links"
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

// canonicalRules never rewrites the draft or an array owned by a saved profile.
func canonicalRules(v any, path string) (any, error) {
	if v == "all" {
		return "all", nil
	}
	ids, ok := stringList(v)
	if !ok {
		return nil, invalid(path, "Expected all or a list of Link rule IDs.")
	}
	out := make([]string, len(ids))
	seen := map[string]bool{}
	for i, id := range ids {
		normalized, err := publicid.Parse(publicid.LinkRule, id)
		if err != nil || seen[normalized] {
			return nil, invalid(fmt.Sprintf("%s/%d", path, i), "Expected a distinct Link rule ID.")
		}
		out[i] = normalized
		seen[normalized] = true
	}
	return out, nil
}

func validProfileField(kind, field string) bool {
	switch kind {
	case "information":
		return slices.Contains([]string{"started_at", "resolved_at", "duration", "severity", "route", "teams", "firing_total"}, field) ||
			strings.HasPrefix(field, "label:") && strings.TrimSpace(strings.TrimPrefix(field, "label:")) != ""
	case "service":
		return slices.Contains([]string{"owner", "acknowledgement", "snooze", "resolution", "reopen", "escalation", "maintenance"}, field)
	}
	return false
}

func (policy settingPolicy) validateValue(kind, key string, v any, path string) error {
	s, isString := v.(string)
	// PostgreSQL jsonb cannot store U+0000. Even disabled values are persisted.
	if strings.ContainsRune(s, 0) {
		return invalid(path, "Remove the NUL character.")
	}
	values, isList := stringList(v)
	if isList {
		for i, item := range values {
			if strings.ContainsRune(item, 0) {
				return invalid(fmt.Sprintf("%s/%d", path, i), "Remove the NUL character.")
			}
		}
	}
	var valid bool
	switch key {
	case "aliases", "icons", "captions":
		aliases, ok := v.(map[string]any)
		if !ok {
			return invalid(path, "Expected display strings by source key.")
		}
		for _, name := range slices.Sorted(maps.Keys(aliases)) {
			if key != "aliases" && !validProfileField(kind, name) {
				return invalid(path+"/"+pointerKey(name), "Unknown field for this block.")
			}
			alias, ok := aliases[name].(string)
			if !ok || strings.TrimSpace(name) == "" || strings.TrimSpace(alias) == "" ||
				strings.ContainsRune(name, 0) || strings.ContainsRune(alias, 0) {
				return invalid(path+"/"+pointerKey(name), "Expected a nonempty source key and display name without NUL.")
			}
		}
		return nil
	case "enabled", "links_enabled", "show_time", "show_number", "show_title", "show_resolved", "bold", "bold_names", "repeat", "inherit_exclusions":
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
			return fieldError(path, "out_of_range", "The Alert limit must be between 1 and 20.")
		}
		valid = n >= 1
	case "fields":
		valid = isList
		for i, field := range values {
			if !validProfileField(kind, field) {
				return invalid(fmt.Sprintf("%s/%d", path, i), "Unknown field for this block.")
			}
		}
	case "annotations", "exclude", "allow":
		valid = isList
	case "order_label", "resolved_order_label":
		valid = isString && strings.TrimSpace(s) != ""
	case "label_priority":
		valid = isList
		seen := make(map[string]bool)
		for i, name := range values {
			if strings.TrimSpace(name) == "" || seen[name] {
				return invalid(fmt.Sprintf("%s/%d", path, i), "Expected a distinct, nonempty label name.")
			}
			seen[name] = true
		}
	case "labels":
		valid = isList
		if kind != "labels" && isString {
			valid = slices.Contains([]string{"distinguishing", "all_differences", "all", "selected"}, s)
		}
	case "format":
		switch kind {
		case "alerts", "thread":
			valid = slices.Contains([]string{"a", "b", "c", "d"}, s)
		case "labels":
			valid = slices.Contains([]string{"inline", "lines", "values"}, s)
		case "custom_text":
			valid = (policy == storedSettings && isString && s != "") ||
				slices.Contains([]string{"plain", "markdown", "html", "commonmark", "mrkdwn"}, s)
		}
	case "single":
		valid = slices.Contains([]string{"hidden", "instance", "all"}, s)
	case "order":
		valid = slices.Contains([]string{"identifier", "label", "newest", "oldest"}, s)
	case "resolved_order":
		valid = slices.Contains([]string{"latest", "identifier", "label"}, s)
	case "resolved_style":
		valid = slices.Contains([]string{"strike", "emoji"}, s)
	case "distinct_values":
		valid = slices.Contains([]string{"count", "unique", "hidden"}, s)
	case "priority":
		valid = slices.Contains([]string{"low", "normal", "high"}, s)
	case "placement":
		valid = slices.Contains([]string{"shared", "beside_alert", "label"}, s)
	case "source":
		// Summary and Description may select an annotation by name.
		valid = isString && strings.TrimSpace(s) != ""
		if kind == "labels" {
			valid = slices.Contains([]string{"route", "group", "common", "aggregate", "all"}, s)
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
				src := r.Sources[b.ID]
				return invalid(latestField(src.field("show_title"), src.field("show_number")), "The Heading needs a title or number.")
			}
		case "alerts":
			alerts = b
		case "description":
			description = b
		}
	}
	var perAlert *BlockSource
	if description.Settings["differences"] == "per_alert" {
		perAlert = r.Sources[description.ID]
	}
	return validateAlertStyle(alerts.Settings, r.Sources[alerts.ID], perAlert)
}

type settingField struct {
	layer Layer
	path  string
}

func (s *BlockSource) field(key string) settingField {
	return settingField{layer: s.Settings[key], path: s.paths[key]}
}

// A combination error points at the most specific edit that introduced it.
// In one layer an explicit Thread setting wins over the inherited root setting.
func latestField(first settingField, others ...settingField) string {
	order := []Layer{ProfileCommon, ProfileChannel, RouteCommon, RouteChannel}
	for _, other := range others {
		if slices.Index(order, other.layer) > slices.Index(order, first.layer) ||
			other.layer == first.layer && strings.Contains(other.path, "/thread/") && !strings.Contains(first.path, "/thread/") {
			first = other
		}
	}
	return first.path
}

// validateAlertStyle checks the effective root or Thread after inheritance.
// Only the root can also have a per-Alert Description block.
func validateAlertStyle(values map[string]any, src, perAlert *BlockSource) error {
	if values["enabled"] == false {
		return nil
	}
	for _, order := range []string{"order", "resolved_order"} {
		if values[order] == "label" && values[order+"_label"] == nil {
			return invalid(src.field(order).path, "Choose the label to sort by in "+order+"_label.")
		}
	}
	if values["format"] != "a" {
		return nil
	}
	if values["single"] == "all" {
		return src.inlineConflict(src.field("single"), nil)
	}
	if perAlert != nil {
		return src.inlineConflict(perAlert.field("differences"), perAlert)
	}
	labels := values["labels"]
	if labels == "selected" {
		if names, _ := stringList(values["label_priority"]); len(names) != 1 {
			field := src.field("labels")
			if priority := src.field("label_priority"); priority.path != "" && latestField(priority, field) == priority.path {
				field = priority
			}
			return src.inlineConflict(field, nil)
		}
		labels = values["label_priority"]
	}
	if names, ok := stringList(labels); ok && len(names) != 1 || !ok && labels != nil && labels != "distinguishing" {
		return src.inlineConflict(src.field("labels"), nil)
	}
	if rows, _ := stringList(values["annotations"]); len(rows) > 0 {
		return src.inlineConflict(src.field("annotations"), nil)
	}
	if template, _ := values["template"].(string); strings.ContainsAny(template, "\r\n") {
		return src.inlineConflict(src.field("template"), nil)
	}
	return nil
}

// Both literal and rendered line breaks point at the most specific cause,
// including an edit that switched an inherited template to inline format.
func (s *BlockSource) inlineConflict(field settingField, perAlert *BlockSource) error {
	fields := []settingField{s.field("format"), s.field("enabled")}
	if perAlert != nil {
		fields = append(fields, perAlert.field("enabled"))
	}
	return invalid(latestField(field, fields...), "Inline format A needs one label and no per-Alert text. Use D for detailed rows.")
}

// ReadableChannels checks stored occurrences before using them for delivery.
// A damaged document must not select arbitrary slots, IDs or enabled buttons.
// Syntax and execution failures belong to the individual template instead.
func ReadableChannels(frozen map[string]Channel) bool {
	for _, ch := range channels {
		c := frozen[ch]
		d := Draft{Document: Document{Blocks: c.Blocks}, Thread: c.Thread, profileSettings: storedSettings}
		if len(c.Blocks) == 0 || d.validateIDs() != nil {
			return false
		}
		if _, err := resolveChannel(d, ch); err != nil {
			return false
		}
	}
	return true
}
