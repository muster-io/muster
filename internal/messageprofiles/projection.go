// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"bytes"
	"encoding/json"
	"slices"
)

// Legacy is the representable part of a Route. Fields are in the Information
// catalogue (started_at and label:<name> included). The flags are independent.
type Legacy struct {
	OwnLabels, OwnLayout                            bool
	Labels, Fields, Order                           []string
	Summary, Description, ShowLabels, Alerts, Links bool
	Limit                                           int
}

// LegacyField identifies a semantic change before it is bound to block IDs.
// Bind separately against every applicable document, including pinned variants.
type LegacyField string

const (
	labelsField      LegacyField = "/message_labels"
	fieldsField      LegacyField = "/message_layout/fields"
	summaryField     LegacyField = "/message_layout/show_summary"
	descriptionField LegacyField = "/message_layout/show_description"
	showLabelsField  LegacyField = "/message_layout/show_labels"
	alertsField      LegacyField = "/message_layout/show_alerts"
	limitField       LegacyField = "/message_layout/alerts_listed"
	linksField       LegacyField = "/message_layout/show_links"
	orderField       LegacyField = "/message_layout/order"
)

type slot struct{ kind, setting string }

var slots = map[LegacyField]slot{
	labelsField: {"labels", "labels"}, fieldsField: {"information", "fields"},
	summaryField: {"summary", "enabled"}, descriptionField: {"description", "enabled"},
	showLabelsField: {"labels", "enabled"}, alertsField: {"alerts", "enabled"},
	linksField: {"links", "enabled"}, limitField: {"alerts", "limit"},
}

// LegacyChange retains intent even when the chosen value equals its parent.
type LegacyChange struct {
	Field LegacyField
	Value any
	Reset bool
}

// Changes checks only the fields an old write actually changes. A layout saved
// on an ordinary 0.2.5 Route is explicit as a whole, including hidden blocks.
func (v Legacy) Changes(before Legacy, whole bool, owned map[LegacyField]bool) []LegacyChange {
	var out []LegacyChange
	if v.OwnLabels != before.OwnLabels || v.OwnLabels && !slices.Equal(v.Labels, before.Labels) {
		out = append(out, LegacyChange{labelsField, v.Labels, !v.OwnLabels})
	}
	add := func(key LegacyField, value any, changed bool) {
		save := v.OwnLayout && (changed || whole && !before.OwnLayout)
		reset := before.OwnLayout && !v.OwnLayout && owned[key]
		if save || reset {
			out = append(out, LegacyChange{key, value, !v.OwnLayout})
		}
	}
	add(fieldsField, v.Fields, !slices.Equal(v.Fields, before.Fields))
	add(summaryField, v.Summary, v.Summary != before.Summary)
	add(descriptionField, v.Description, v.Description != before.Description)
	add(showLabelsField, v.ShowLabels, v.ShowLabels != before.ShowLabels)
	add(alertsField, v.Alerts, v.Alerts != before.Alerts)
	add(limitField, v.Limit, v.Limit != before.Limit)
	add(linksField, v.Links, v.Links != before.Links)
	add(orderField, v.Order, !slices.Equal(v.Order, before.Order))
	return out
}

// one includes hidden occurrences. Neither visibility nor the first position
// in a repeatable block kind identifies which occurrence a client intended.
func one(r Resolved, kind string) (Block, bool) {
	var match Block
	for _, b := range r.Blocks {
		if b.Kind != kind {
			continue
		}
		if match.ID != "" {
			return Block{}, false
		}
		match = b
	}
	return match, match.ID != ""
}

var layoutParts = map[string][]string{
	"fields": {"information"}, "text": {"summary", "description"}, "labels": {"labels"}, "alerts": {"alerts"},
}

// layoutIDs expands the composite text setting as adjacent Summary and
// Description. Unrelated blocks keep their relative order and settings.
func layoutIDs(r Resolved, order []string) ([]string, bool) {
	var ids []string
	for _, part := range order {
		for _, kind := range layoutParts[part] {
			b, ok := one(r, kind)
			if !ok {
				return nil, false
			}
			ids = append(ids, b.ID)
		}
	}
	return ids, len(ids) == 5
}

// Project reads only representable settings from the common presentation.
// Channel choices do not silently become common values. Missing or repeated
// slots keep their old value and can still be returned unchanged.
func Project(d Draft, v Legacy, compact bool) Legacy {
	d.Thread = d.Document.Thread
	r, err := resolveChannel(d, "")
	if err != nil {
		return v
	}
	show := func(kind string, dst *bool) {
		if b, ok := one(r, kind); ok {
			if value, present := b.Settings["enabled"].(bool); present {
				*dst = value
			}
		}
	}
	show("summary", &v.Summary)
	show("description", &v.Description)
	show("labels", &v.ShowLabels)
	show("alerts", &v.Alerts)
	show("links", &v.Links)
	if b, ok := one(r, "alerts"); ok {
		switch n := b.Settings["limit"].(type) {
		case float64:
			v.Limit = int(n)
		case int:
			v.Limit = n
		}
	}
	if b, ok := one(r, "labels"); ok {
		if list, ok := stringList(b.Settings["labels"]); ok {
			v.Labels = list
		}
	}
	if b, ok := one(r, "information"); ok && (!compact || r.Sources[b.ID].Settings["fields"] == RouteCommon) {
		if list, ok := stringList(b.Settings["fields"]); ok {
			v.Fields = list
		}
	}
	if !compact || len(d.Route.Order) > 0 || slices.ContainsFunc(d.Route.Changes, func(c Change) bool { return c.Before != "" || c.After != "" }) {
		if _, ok := layoutIDs(r, v.Order); ok {
			var order []string
			for _, b := range r.Blocks {
				switch b.Kind {
				case "information":
					order = append(order, "fields")
				case "summary", "description":
					if !slices.Contains(order, "text") {
						order = append(order, "text")
					}
				case "labels", "alerts":
					order = append(order, b.Kind)
				}
			}
			v.Order = order
		}
	}
	return v
}

func ambiguous(field LegacyField) error {
	return fieldError(string(field), "ambiguous_message_profile_field",
		"This field has no unique block in every channel. Use the Message profile editor or edit message_profile by block ID.")
}

// editSetting updates one setting without discarding another property or a move.
func editSetting(o *Override, id, key string, value any, reset bool) {
	i := slices.IndexFunc(o.Changes, func(c Change) bool { return c.ID == id })
	if i < 0 {
		if reset {
			return
		}
		i = len(o.Changes)
		o.Changes = append(o.Changes, Change{ID: id})
	}
	c := &o.Changes[i]
	if reset {
		delete(c.Settings, key)
		if len(c.Settings) == 0 && c.After == "" && c.Before == "" {
			o.Changes = slices.Delete(o.Changes, i, i+1)
		}
		return
	}
	if c.Settings == nil {
		c.Settings = map[string]any{}
	}
	c.Settings[key] = value
}

func sameValue(a, b any) bool {
	left, err := json.Marshal(a)
	if err != nil {
		return false
	}
	right, err := json.Marshal(b)
	return err == nil && bytes.Equal(left, right)
}

// ApplyLegacy binds each delta against all four effective trees before the
// caller writes anything. The candidate is a private copy. A mixed edit may
// agree with the old value or change unrelated settings, never contradict it.
func ApplyLegacy(doc Document, previous, proposal Differences, changes []LegacyChange) (Differences, error) {
	out, err := proposal.clone()
	if err != nil {
		return out, err
	}
	if len(changes) == 0 {
		return out, nil
	}
	// Changes and anchors may have arrived in lower case. Bind only after
	// validating submitted resets and removing the reset values.
	normalizeOverride(&out.Route)
	for ch, o := range out.Channels {
		normalizeOverride(&o)
		out.Channels[ch] = o
	}
	if out.Legacy == nil {
		out.Legacy = map[LegacyField]bool{}
	}
	if out.Channels == nil {
		out.Channels = map[string]Override{}
	}
	next := map[string]Resolved{}
	if err := out.draft(doc).eachChannel(func(ch string, r Resolved) error { next[ch] = r; return nil }); err != nil {
		return out, err
	}
	mixed := !sameValue(previous, proposal)
	old := map[string]Resolved{}
	if mixed {
		if err := previous.draft(doc).eachChannel(func(ch string, r Resolved) error { old[ch] = r; return nil }); err != nil {
			return out, err
		}
	}
	for _, change := range changes {
		if err := out.applyChange(change, next, old); err != nil {
			return out, err
		}
		if change.Field == orderField && !change.Reset {
			if err := out.joinText(doc); err != nil {
				return out, err
			}
		}
		if change.Reset {
			delete(out.Legacy, change.Field)
		} else {
			out.Legacy[change.Field] = true
		}
	}
	return out, nil
}

func (d *Differences) applyChange(change LegacyChange, next, old map[string]Resolved) error {
	field := change.Field
	target := slots[field]
	if field == orderField {
		return d.editOrder(change, old, next)
	}
	commonEdited := false
	for _, ch := range channels {
		r := next[ch]
		layer := d.Channels[ch]
		b, ok := one(r, target.kind)
		if !ok {
			return ambiguous(field)
		}
		source := r.Sources[b.ID]
		key := target.setting
		if before, ok := old[ch]; ok {
			oldBlock, had := one(before, target.kind)
			modified := !had || oldBlock.ID != b.ID || !sameValue(oldBlock.Settings[key], b.Settings[key]) ||
				before.Sources[oldBlock.ID].Settings[key] != source.Settings[key]
			if modified && (change.Reset && isLocal(source.Settings[key]) || !change.Reset && !sameValue(b.Settings[key], change.Value)) {
				return conflict(field)
			}
		}
		// A common edit outranks a profile channel. A Route channel wins
		// last, so an existing channel pin or local occurrence needs its own edit.
		local := source.Presence == RouteChannel || source.Presence == ProfileChannel
		if !local && !commonEdited {
			editSetting(&d.Route, b.ID, key, change.Value, change.Reset)
			commonEdited = true
		}
		if local || source.Settings[key] == RouteChannel {
			editSetting(&layer, b.ID, key, change.Value, change.Reset)
			d.Channels[ch] = layer
		}
	}
	return nil
}

func conflict(field LegacyField) error {
	return invalid(string(field), "This edit conflicts with message_profile. Change this setting in only one representation.")
}

func isLocal(source Layer) bool { return source == RouteCommon || source == RouteChannel }

// Keep extra blocks in their original relative order, and keep their anchor
// edits. Only moves of the four represented parts are replaced.
func (d *Differences) editOrder(change LegacyChange, old, next map[string]Resolved) error {
	order, _ := change.Value.([]string)
	var common []string
	byChannel := map[string][]string{}
	localOrder := map[string]bool{}
	for _, ch := range channels {
		r := next[ch]
		ids, ok := layoutIDs(r, order)
		if !ok {
			return ambiguous(change.Field)
		}
		byChannel[ch] = ids
		orderOf := func(r Resolved) []string {
			var out []string
			for _, b := range r.Blocks {
				if slices.Contains(ids, b.ID) {
					out = append(out, b.ID)
				}
			}
			return out
		}
		if prev, ok := old[ch]; ok && !slices.Equal(orderOf(prev), orderOf(r)) && (change.Reset || !slices.Equal(orderOf(r), ids)) {
			return conflict(change.Field)
		}
		if ch == channels[0] {
			common = ids
		}
		if !slices.Equal(common, ids) {
			common = nil
		}
		for _, id := range ids {
			source := r.Sources[id]
			if source.Position == RouteChannel {
				localOrder[ch] = true
			}
			if source.Presence == ProfileChannel || source.Presence == RouteChannel {
				common = nil
			}
		}
	}
	apply := func(o *Override, ids []string, r Resolved, write bool) {
		part := func(id string) bool { return slices.Contains(ids, id) }
		// The parent's merge rule takes care of unpinned insertions. For
		// pinned extra blocks retain the slots surrounding the four parts.
		extra := slices.DeleteFunc(o.Order, part)
		o.Order = extra
		if write && !change.Reset {
			o.Order = nil
			i := 0
			summary, _ := one(r, "summary")
			for _, b := range r.Blocks {
				if !part(b.ID) {
					if slices.Contains(extra, b.ID) {
						o.Order = append(o.Order, b.ID)
					}
					continue
				}
				if b.Kind == "description" {
					continue
				}
				o.Order = append(o.Order, ids[i])
				if ids[i] == summary.ID {
					i++
					o.Order = append(o.Order, ids[i])
				}
				i++
			}
		}
		o.Changes = slices.DeleteFunc(o.Changes, func(c Change) bool { return part(c.ID) && len(c.Settings) == 0 })
		for i, c := range o.Changes {
			if part(c.ID) {
				o.Changes[i].After = ""
				o.Changes[i].Before = ""
			}
		}
	}
	apply(&d.Route, byChannel[channels[0]], next[channels[0]], common != nil)
	for _, ch := range channels {
		o := d.Channels[ch]
		apply(&o, byChannel[ch], next[ch], common == nil || localOrder[ch])
		d.Channels[ch] = o
	}
	return nil
}

// Parent blocks inserted between Summary and Description follow their
// predecessor during the order merge. Keep the old text part contiguous
// without pinning or dropping those extra blocks.
func (d *Differences) joinText(doc Document) error {
	return d.draft(doc).eachChannel(func(ch string, r Resolved) error {
		summary, _ := one(r, "summary")
		description, _ := one(r, "description")
		i := slices.IndexFunc(r.Blocks, func(b Block) bool { return b.ID == summary.ID })
		if i >= 0 && i+1 < len(r.Blocks) && r.Blocks[i+1].ID == description.ID {
			return nil
		}
		layer := d.Channels[ch]
		move := Change{ID: description.ID, After: summary.ID}
		for i, c := range layer.Changes {
			if c.ID == description.ID {
				move.Settings = c.Settings
				layer.Changes = slices.Delete(layer.Changes, i, i+1)
				break
			}
		}
		layer.Changes = append(layer.Changes, move)
		d.Channels[ch] = layer
		return nil
	})
}
