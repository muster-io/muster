// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"bytes"
	"encoding/json"
	"maps"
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
	return layoutIDsExcept(r, order, nil)
}

func layoutIDsExcept(r Resolved, order []string, removed map[string]bool) ([]string, bool) {
	var ids []string
	count := 0
	for _, part := range order {
		for _, kind := range layoutParts[part] {
			count++
			b, ok := one(r, kind)
			if !ok {
				if removed[kind] && !slices.ContainsFunc(r.Blocks, func(b Block) bool { return b.Kind == kind }) {
					continue
				}
				return nil, false
			}
			ids = append(ids, b.ID)
		}
	}
	return ids, count == 5
}

// Project reads only representable settings from the common presentation.
// Channel choices do not silently become common values. Missing or repeated
// slots keep their old value and can still be returned unchanged.
func Project(d Draft, v, defaults Legacy, compact bool) Legacy {
	r, err := d.common()
	if err != nil {
		return v
	}
	show := func(kind string, dst *bool) {
		if b, ok := one(r, kind); ok {
			*dst = b.Settings["enabled"] != false
		}
	}
	show("summary", &v.Summary)
	show("description", &v.Description)
	show("labels", &v.ShowLabels)
	show("alerts", &v.Alerts)
	show("links", &v.Links)
	if b, ok := one(r, "alerts"); ok {
		v.Limit = defaults.Limit
		switch n := b.Settings["limit"].(type) {
		case float64:
			v.Limit = int(n)
		case int:
			v.Limit = n
		}
	}
	if b, ok := one(r, "labels"); ok {
		v.Labels = defaults.Labels
		if list, ok := stringList(b.Settings["labels"]); ok {
			v.Labels = list
		}
	}
	if b, ok := one(r, "information"); ok {
		v.Fields = defaults.Fields
		if list, ok := stringList(b.Settings["fields"]); ok && (!compact || r.Sources[b.ID].Settings["fields"] == RouteCommon) {
			v.Fields = list
		}
	}
	if compact && len(d.Route.Order) == 0 {
		v.Order = defaults.Order
	}
	if !compact || len(d.Route.Order) > 0 || slices.ContainsFunc(d.Route.Changes, func(c Change) bool { return c.Before != "" || c.After != "" }) {
		if _, ok := layoutIDs(r, v.Order); ok {
			v.Order = legacyOrder(r)
		}
	}
	return v
}

func legacyOrder(r Resolved) []string {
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
	return order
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
	// Changes and anchors may have arrived in lower case. Bind only after
	// validating submitted resets and removing the reset values.
	normalizeOverride(&out.Route)
	for ch, o := range out.Channels {
		normalizeOverride(&o)
		out.Channels[ch] = o
	}
	// A replaced order owns its supplied pins. Do not let a later reset
	// remove them merely because a past legacy edit used the same ID.
	for layer := range out.LegacyPositions {
		if !sameValue(positions(previous.layer(layer), nil), positions(out.layer(layer), nil)) {
			delete(out.LegacyPositions, layer)
		}
	}
	if len(changes) == 0 {
		return out, nil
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
	for _, change := range changes {
		if change.Field == orderField {
			err = out.editOrder(doc, change, previous, next)
		} else {
			err = out.applyChange(change, previous, next)
		}
		if err != nil {
			return Differences{}, err
		}
		if change.Reset {
			delete(out.Legacy, change.Field)
		} else {
			out.Legacy[change.Field] = true
		}
	}
	return out, nil
}

// localSetting reads a single layer. Comparing only the final values misses
// a contradictory common edit hidden by pins in every Route channel.
func localSetting(o Override, id, key string) any {
	for _, c := range o.Changes {
		if c.ID == id && c.Settings[key] != nil {
			return c.Settings[key]
		}
	}
	for _, b := range o.Blocks {
		if b.ID == id {
			return b.Settings[key]
		}
	}
	return nil
}

func (d *Differences) applyChange(change LegacyChange, previous Differences, next map[string]Resolved) error {
	target := slots[change.Field]
	key := target.setting
	edit := func(id string, before Override, layer *Override) error {
		value := localSetting(*layer, id, key)
		want := change.Value
		if change.Reset {
			// A reset can expose the original setting on a Route-local block.
			want = localSetting(Override{Blocks: before.Blocks}, id, key)
		}
		unchanged := sameValue(localSetting(before, id, key), value)
		compatible := sameValue(value, want) || change.Reset && value == nil
		if !unchanged && !compatible {
			return conflict(change.Field)
		}
		editSetting(layer, id, key, change.Value, change.Reset)
		return nil
	}
	commonEdited := false
	for _, ch := range channels {
		r := next[ch]
		b, ok := one(r, target.kind)
		if !ok {
			return ambiguous(change.Field)
		}
		// A common edit outranks a profile channel. A Route channel wins
		// last, so an existing channel pin or local occurrence needs its own edit.
		source := r.Sources[b.ID]
		local := source.Presence == RouteChannel || source.Presence == ProfileChannel
		if !local && !commonEdited {
			if err := edit(b.ID, previous.Route, &d.Route); err != nil {
				return err
			}
			commonEdited = true
		}
		if local || source.Settings[key] == RouteChannel {
			layer := d.Channels[ch]
			if err := edit(b.ID, previous.Channels[ch], &layer); err != nil {
				return err
			}
			d.Channels[ch] = layer
		}
	}
	return nil
}

func conflict(field LegacyField) error {
	return invalid(string(field), "This edit conflicts with message_profile. Change this setting in only one representation.")
}

// positions selects order inputs for the given IDs, or all IDs for a whole
// layer replacement. Changes to settings alone do not replace positions.
func positions(o Override, ids []string) Override {
	var p Override
	for _, id := range o.Order {
		if ids == nil || slices.Contains(ids, id) {
			p.Order = append(p.Order, id)
		}
	}
	for _, c := range o.Changes {
		if (ids == nil || slices.Contains(ids, c.ID)) && (c.After != "" || c.Before != "") {
			p.Changes = append(p.Changes, Change{ID: c.ID, After: c.After, Before: c.Before})
		}
	}
	return p
}

// middleIDs selects either the five represented IDs, in order, or just the
// extra movable blocks (including hidden ones).
func middleIDs(r Resolved, ids []string, parts bool) []string {
	var out []string
	for _, b := range r.Blocks {
		if movable(b.Kind) && slices.Contains(ids, b.ID) == parts {
			out = append(out, b.ID)
		}
	}
	return out
}

func ordered(r Resolved, ids []string) bool {
	if !slices.Equal(middleIDs(r, ids, true), ids) {
		return false
	}
	i := slices.IndexFunc(r.Blocks, func(b Block) bool { return b.Kind == "summary" })
	_, hasDescription := one(r, "description")
	return i < 0 || !hasDescription || i+1 < len(r.Blocks) && r.Blocks[i+1].Kind == "description"
}

// orderState saves the inputs to a layer before the first legacy edit. Keep
// only IDs and moves, including the position of each move in the change list.
// A reset takes the settings from the current layer.
type orderState struct {
	Order   []string `json:"order,omitempty"`
	Changes []Change `json:"changes,omitempty"`
}

func saveOrder(o Override) orderState {
	state := orderState{Order: slices.Clone(o.Order)}
	for _, c := range o.Changes {
		state.Changes = append(state.Changes, Change{ID: c.ID, After: c.After, Before: c.Before})
	}
	return state
}

func (state orderState) restore(o *Override) {
	o.Order = slices.Clone(state.Order)
	current := make(map[string]map[string]any, len(o.Changes))
	for _, c := range o.Changes {
		current[c.ID] = c.Settings
	}
	var changes []Change
	for _, c := range state.Changes {
		c.Settings = current[c.ID]
		delete(current, c.ID)
		if len(c.Settings) > 0 || c.Before != "" || c.After != "" {
			changes = append(changes, c)
		}
	}
	for _, c := range o.Changes {
		if len(current[c.ID]) > 0 {
			changes = append(changes, Change{ID: c.ID, Settings: c.Settings})
		}
	}
	o.Changes = changes
}

// Remove moves of represented parts when the legacy writer replaces them.
// Preserve the separate moves and settings of every extra occurrence.
func clearMoves(o *Override, ids []string) {
	for i, c := range o.Changes {
		if slices.Contains(ids, c.ID) {
			o.Changes[i].After = ""
			o.Changes[i].Before = ""
		}
	}
	o.Changes = slices.DeleteFunc(o.Changes, func(c Change) bool { return len(c.Settings) == 0 && c.After == "" && c.Before == "" })
}

// An empty channel selects the common Route, as in resolveChannel.
func (d Differences) layer(ch string) Override {
	if ch == "" {
		return d.Route
	}
	return d.Channels[ch]
}

func (d Draft) common() (Resolved, error) {
	d.Thread = d.Document.Thread
	d.threadPath = "/document"
	return resolveChannel(d, "")
}

// A repeated legacy order and a recipient opened during that order need the
// same original positions. Restore only the saved moves, retaining settings.
func (d Differences) beforeLegacyOrder(doc Document) (map[string]Resolved, error) {
	if len(d.LegacyPositions) == 0 {
		return nil, nil
	}
	layers := make(map[string]Override, len(d.Channels))
	maps.Copy(layers, d.Channels)
	for ch, state := range d.LegacyPositions {
		if ch == "" {
			state.restore(&d.Route)
			continue
		}
		o := layers[ch]
		state.restore(&o)
		layers[ch] = o
	}
	d.Channels = layers
	draft := d.draft(doc)
	common, err := draft.common()
	if err != nil {
		return nil, err
	}
	out := map[string]Resolved{"": common}
	err = draft.eachChannel(func(ch string, r Resolved) error {
		out[ch] = r
		return nil
	})
	return out, err
}

// A missing part can be removed from an old order by ID. Multiple
// occurrences of the same part still make a legacy edit ambiguous.
func noRepeatedParts(next map[string]Resolved) bool {
	for _, ch := range channels {
		seen := map[string]bool{}
		for _, b := range next[ch].Blocks {
			switch b.Kind {
			case "summary", "description", "information", "labels", "alerts":
				if seen[b.Kind] {
					return false
				}
				seen[b.Kind] = true
			}
		}
	}
	return true
}

func (d *Differences) editOrder(doc Document, change LegacyChange, previous Differences, next map[string]Resolved) error {
	order, _ := change.Value.([]string)
	if change.Reset {
		order = []string{"fields", "text", "labels", "alerts"}
	}
	common, err := d.draft(doc).common()
	if err != nil {
		return err
	}
	next[""] = common
	ids := map[string][]string{}
	for _, ch := range channels {
		var ok bool
		ids[ch], ok = layoutIDs(next[ch], order)
		if !ok {
			// A confirmed deletion can leave fewer than five represented
			// parts. A reset still has the exact former order and moves,
			// already pruned of references to the deleted occurrence.
			if change.Reset && len(d.LegacyPositions) != 0 && noRepeatedParts(next) {
				for _, key := range append([]string{""}, channels...) {
					if err := d.orderLayer(doc, key, nil, next[key], nil, previous.layer(key), true, false); err != nil {
						return err
					}
				}
				return nil
			}
			return ambiguous(orderField)
		}
	}
	// Every channel has a unique occurrence, but a part may be supplied
	// independently in each channel. Never copy those IDs into the common layer.
	for _, id := range ids[channels[0]] {
		if common.Sources[id] != nil {
			ids[""] = append(ids[""], id)
		}
	}
	var original map[string]Resolved
	if !change.Reset {
		original, err = d.beforeLegacyOrder(doc)
		if err != nil {
			return err
		}
	}
	// Re-resolve even the channels that only pin extras after the common edit.
	for _, ch := range append([]string{""}, channels...) {
		if len(ids[ch]) == 0 {
			continue
		}
		force := ch == "" || len(ids[""]) != len(ids[ch])
		if err := d.orderLayer(doc, ch, ids[ch], next[ch], original, previous.layer(ch), change.Reset, force); err != nil {
			return err
		}
	}
	return nil
}

func (d *Differences) orderLayer(doc Document, ch string, ids []string, current Resolved, before map[string]Resolved, previous Override, reset, force bool) error {
	layer := d.layer(ch)
	pins := positions(layer, ids)
	pinned := len(pins.Order)+len(pins.Changes) > 0
	if !sameValue(pins, positions(previous, ids)) && (reset && pinned || !reset && !ordered(current, ids)) {
		return conflict(orderField)
	}
	save := func() {
		if ch == "" {
			d.Route = layer
		} else {
			d.Channels[ch] = layer
		}
	}
	state, saved := d.LegacyPositions[ch]
	if reset {
		if saved {
			state.restore(&layer)
			delete(d.LegacyPositions, ch)
			save()
		}
		return nil
	}
	// Compute the target before testing the common merge. Two extra
	// blocks can keep their relative order even though Links crossed
	// Alerts. Use the same position as ApplyPinned for a free link line.
	// A line with a local anchor is absent from full and applyMoves
	// places it from its own anchor instead.
	if saved {
		state.restore(&layer)
	} else {
		state = saveOrder(layer)
		layer.Changes = slices.Clone(layer.Changes)
	}
	clearMoves(&layer, ids)
	original := current
	if before != nil {
		original = before[ch]
	}
	parts := compactOrder(original, ids, layer)
	full, err := anchoredOrder(original, parts, &layer, nil)
	if err != nil {
		return err
	}
	want := ids
	if line, ok := one(original, "links"); ok && slices.Contains(full, line.ID) && !d.inheritsLinkMove(ch, original, line.ID) {
		want = slices.DeleteFunc(slices.Clone(full), func(id string) bool {
			return id != line.ID && !slices.Contains(ids, id)
		})
	}
	extras := middleIDs(original, ids, false)
	matches := func() bool {
		draft := d.draft(doc)
		draft.ProfileChannels = doc.ProfileChannels
		draft.Thread = doc.Thread
		r, err := resolveChannel(draft, ch)
		return err == nil && ordered(r, want) && slices.Equal(middleIDs(r, ids, false), extras)
	}
	if !force && !pinned && matches() {
		return nil
	}
	if !saved {
		if d.LegacyPositions == nil {
			d.LegacyPositions = map[string]orderState{}
		}
		d.LegacyPositions[ch] = state
	}
	// Keep sparse pins. If the common order displaced a channel's Links,
	// try pinning that line before constraining unrelated occurrences.
	tryOrder := func(include []string) bool {
		layer.Order = nil
		for _, id := range full {
			if slices.Contains(include, id) || slices.Contains(state.Order, id) {
				layer.Order = append(layer.Order, id)
			}
		}
		save()
		return matches()
	}
	if tryOrder(parts) || !slices.Equal(parts, want) && tryOrder(want) {
		return nil
	}
	layer.Order = full
	save()
	if !matches() {
		return ambiguous(orderField)
	}
	return nil
}

// An anchored occurrence is placed by applyMoves after the order merge.
// Its position in Order cannot affect that result. Follow each chain to
// its free root so we can constrain those roots instead of guessing orders.
func anchoredOrder(r Resolved, ids []string, layer *Override, pos *linkPosition) ([]string, error) {
	blocks := make(map[string]Block, len(r.Blocks))
	for _, b := range r.Blocks {
		blocks[b.ID] = b
	}
	summary, _ := one(r, "summary")
	desc, _ := one(r, "description")
	pair := summary.ID != "" && desc.ID != ""
	parents := map[string]string{}
	var join Change
	for _, c := range layer.Changes {
		if c.Before == "" && c.After == "" {
			continue
		}
		m, err := placement(blocks[c.ID], c, "", blocks)
		if err != nil {
			return nil, err
		}
		parents[m.id] = m.anchor
		if pair {
			// The last position of the text pair closes a gap left by an
			// extra anchored to its inside edge, without changing that anchor.
			if m.anchor == summary.ID && !m.before {
				join = Change{ID: desc.ID, After: summary.ID}
			}
			if m.anchor == desc.ID && m.before {
				join = Change{ID: summary.ID, Before: desc.ID}
			}
		}
	}
	if join.ID != "" {
		for i, c := range layer.Changes {
			if c.ID == join.ID {
				join.Settings = c.Settings
				layer.Changes = slices.Delete(layer.Changes, i, i+1)
				break
			}
		}
		layer.Changes = append(layer.Changes, join)
	}
	// The draft was checked for cycles before any represented moves were
	// removed. The two text occurrences share one indivisible position.
	root := func(id string) string {
		for {
			anchor, moved := parents[id]
			if !moved {
				break
			}
			id = anchor
		}
		if pair && id == desc.ID {
			return summary.ID
		}
		return id
	}
	// Free extras between two anchored groups can occupy only the gap
	// between those roots. Keep their nearest retained predecessor within
	// that interval. An absent anchor already goes last in applyMoves.
	type freeExtra struct {
		id    string
		after int
	}
	var waiting []freeExtra
	var order []string
	at, preferred := 0, 0
	flush := func(end int) {
		for _, extra := range waiting {
			cut := max(at, min(extra.after, end))
			order = append(order, ids[at:cut]...)
			order = append(order, extra.id)
			at = cut
		}
		waiting = nil
		order = append(order, ids[at:end]...)
		at = end
	}
	seen := map[string]bool{}
	for _, b := range r.Blocks {
		if !movable(b.Kind) {
			continue
		}
		if i := slices.Index(ids, b.ID); i >= 0 {
			preferred = i + 1
			if pair && b.ID == summary.ID {
				preferred++
			}
			continue
		}
		id := root(b.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if i := slices.Index(ids, id); i >= 0 {
			if i < at {
				return nil, ambiguous(orderField)
			}
			flush(i)
			end := i + 1
			if pair && id == summary.ID {
				end++
			}
			order = append(order, ids[i:end]...)
			at = end
		} else {
			after := preferred
			if pos != nil {
				if previous, ok := pos.Previous[id]; ok {
					after = slices.Index(ids, previous) + 1
					if pair && previous == summary.ID {
						after++
					}
				}
			}
			waiting = append(waiting, freeExtra{id, after})
		}
	}
	flush(len(ids))
	return order, nil
}

// derivedLabels serializes as the concrete value fixed at save. In the
// channel the absence of labels still means to follow the Route's derived
// choice when the Organization renames its Team or Severity label.
type derivedLabels []string

// LegacyLabels returns only a unique, representable label selection.
func (c Channel) LegacyLabels(fallback []string) []string {
	if b, ok := one(Resolved{Blocks: c.Blocks}, "labels"); ok {
		if labels, ok := stringList(b.Settings["labels"]); ok {
			return labels
		}
	}
	return fallback
}

// A confirmed deletion can prune the saved positions used by editOrder.
// Preserve all four compatibility positions for older recipients. A newer
// recipient can lack only the deleted parts, never a second occurrence.
type prunedOrder struct {
	parts   []string
	removed map[string]bool
}

func (o prunedOrder) MarshalJSON() ([]byte, error) { return json.Marshal(o.parts) }

func resolvedOrder(r Resolved, fallback []string, useDefault, reset bool) (any, error) {
	if _, ok := layoutIDs(r, fallback); ok {
		if useDefault {
			return fallback, nil
		}
		return legacyOrder(r), nil
	}
	if !reset {
		return nil, ambiguous(orderField)
	}
	// ApplyLegacy already required saved positions for this reset. Merge
	// the survivors with the default positions of any absent parts.
	removed := map[string]bool{}
	for _, parts := range layoutParts {
		for _, kind := range parts {
			removed[kind] = true
		}
	}
	for _, b := range r.Blocks {
		delete(removed, b.Kind)
	}
	if _, ok := layoutIDsExcept(r, fallback, removed); !ok {
		return nil, ambiguous(orderField)
	}
	survivors := legacyOrder(r)
	pins := map[string]bool{}
	for _, part := range survivors {
		pins[part] = true
	}
	return prunedOrder{parts: mergeOrder(fallback, survivors, pins), removed: removed}, nil
}

// LegacyEdits contains the values to apply to each pinned channel. Even a
// reset is a concrete value from the parent at the time of the save.
type LegacyEdits map[string][]LegacyChange

// ResolveLegacyEdits checks only changed slots in the current Route. The
// pinned occurrences have their own IDs and are bound separately below.
func ResolveLegacyEdits(current map[string]Channel, changes []LegacyChange, fallback Legacy, compact *Differences) (LegacyEdits, error) {
	edits := make(LegacyEdits, len(channels))
	for _, ch := range channels {
		r := Resolved{Blocks: current[ch].Blocks}
		fields, order := compactDefaults(compact, ch)
		for _, change := range changes {
			if change.Field == orderField {
				value, err := resolvedOrder(r, fallback.Order, order, change.Reset)
				if err != nil {
					return nil, err
				}
				if change.Reset {
					change.Value = value
				}
			} else {
				slot := slots[change.Field]
				b, ok := one(r, slot.kind)
				if !ok {
					return nil, ambiguous(change.Field)
				}
				if change.Reset {
					change.Value = b.Settings[slot.setting]
					if fields && change.Field == fieldsField {
						change.Value = fallback.Fields
					}
					if change.Value == nil {
						switch change.Field {
						case labelsField:
							change.Value = derivedLabels(fallback.Labels)
						case fieldsField:
							change.Value = fallback.Fields
						case limitField:
							change.Value = fallback.Limit
						default:
							change.Value = true
						}
					}
				}
			}
			edits[ch] = append(edits[ch], change)
		}
	}
	return edits, nil
}

// Compact keeps the C-38 default order and field list until overwritten.
// A choice of labels alone cannot turn either default into a local setting.
func compactDefaults(compact *Differences, ch string) (fields, order bool) {
	if compact == nil {
		return false, false
	}
	fields, order = true, true
	for _, layer := range []Override{compact.Route, compact.Channels[ch]} {
		order = order && len(layer.Order) == 0
		for _, change := range layer.Changes {
			fields = fields && change.Settings["fields"] == nil
			order = order && change.Before == "" && change.After == ""
		}
	}
	return fields, order
}

// ProjectChannel is the legacy layout that the preceding renderer can
// display for the resolved channel, including channel-specific overrides.
func ProjectChannel(c Channel, ch string, previous Legacy, compact *Differences) Legacy {
	fields, order := compactDefaults(compact, ch)
	v := Project(Draft{Document: Document{Blocks: c.Blocks}}, previous, previous, false)
	if fields {
		v.Fields = previous.Fields
	}
	if order {
		v.Order = previous.Order
	}
	return v
}

var compactRoot = preset(Compact)

// Free lines follow their nearest represented predecessor. A Route move
// can temporarily displace Annotations too, to keep the two lines in order.
// Only retain IDs, never settings from the parent of a frozen channel.
type linkPosition struct {
	Previous map[string]string `json:"previous"`
	Before   string            `json:"before,omitempty"`
	After    string            `json:"after,omitempty"`
}

func linkMove(o Override, id string) (Change, bool) {
	for _, c := range o.Changes {
		if c.ID == id && (c.After != "" || c.Before != "") {
			return c, true
		}
	}
	return Change{}, false
}

// A channel with no local position must not counteract an explicit
// move in the common Route with a newly inferred channel order.
func (d Differences) inheritsLinkMove(ch string, r Resolved, id string) bool {
	_, moved := linkMove(d.Route, id)
	return ch != "" && r.Sources[id].Position == RouteCommon && moved
}

func compactLinkLine(r Resolved) (Block, bool) {
	n := len(r.Blocks)
	if n != len(compactRoot.Blocks) || r.Blocks[n-2].Kind != "service" || r.Blocks[n-1].Kind != "buttons" {
		return Block{}, false
	}
	notes, ok := one(r, "annotations")
	if !ok || notes.Settings["enabled"] != false {
		return Block{}, false
	}
	line, ok := one(r, "links")
	return line, ok && line.Settings["placement"] == "beside_alert"
}

func (d Differences) linkPosition(ch string, r Resolved) *linkPosition {
	line, ok := compactLinkLine(r)
	if !ok {
		return nil
	}
	layer := d.layer(ch)
	if d.inheritsLinkMove(ch, r, line.ID) {
		layer = d.Route
	}
	move, anchored := linkMove(layer, line.ID)
	if !anchored && r.Blocks[len(r.Blocks)-3].ID == line.ID {
		return nil
	}
	ids, ok := layoutIDs(r, legacyOrder(r))
	if !ok {
		return nil
	}
	pos := &linkPosition{Previous: map[string]string{}, Before: move.Before, After: move.After}
	var previous string
	for _, b := range r.Blocks {
		if slices.Contains(ids, b.ID) {
			previous = b.ID
		} else if b.Kind == "annotations" || b.Kind == "links" && !anchored {
			pos.Previous[b.ID] = previous
		}
	}
	return pos
}

// The C-38 editor cannot move its trailing link line. Pin that position
// when moving the four Compact parts, or the sparse order merge can carry
// Links along with Alerts. Leave explicit Link moves and other layouts alone.
func compactOrder(r Resolved, ids []string, layer Override) []string {
	line, ok := compactLinkLine(r)
	if !ok || len(ids) != 5 || r.Blocks[len(r.Blocks)-3].ID != line.ID {
		return ids
	}
	if _, moved := linkMove(layer, line.ID); moved {
		return ids
	}
	return append(slices.Clip(ids), line.ID)
}

// CanProjectCompact is the temporary delivery boundary before S-276.
// The old layout accepts only Compact's blocks and the fields its editor
// can change. Check the frozen channel, never the availability of a URL.
func (c Channel) CanProjectCompact(canShowFields func([]string) bool) bool {
	if len(c.Blocks) != len(compactRoot.Blocks) {
		return false
	}
	// C-38 moves only Information, the text pair, Labels and Alerts.
	// Its link line always follows all four, including a group rule
	// when no Alert row has a URL. Disabled Annotations have no output.
	seenLinks := false
	for _, b := range c.Blocks {
		switch b.Kind {
		case "links":
			seenLinks = true
		case "information", "summary", "description", "labels", "alerts":
			if seenLinks {
				return false
			}
		}
	}
	for _, original := range compactRoot.Blocks {
		i := slices.IndexFunc(c.Blocks, func(b Block) bool { return b.Kind == original.Kind })
		if i < 0 || original.Kind == "summary" && (i+1 == len(c.Blocks) || c.Blocks[i+1].Kind != "description") {
			return false
		}
		settings := c.Blocks[i].Settings
		for key, value := range original.Settings {
			switch (slot{original.Kind, key}) {
			case slots[fieldsField]:
				fields, ok := stringList(settings[key])
				if !ok || !canShowFields(fields) {
					return false
				}
			case slots[limitField], slot{"links", "rules"}, slot{"buttons", "enabled"}:
				// The pinned limit, selected rule IDs and button flag
				// are applied independently in the preceding layout.
			default:
				if settings[key] != value {
					return false
				}
			}
		}
		for key := range settings {
			if _, ok := original.Settings[key]; !ok && !isLegacySetting(slot{original.Kind, key}) {
				return false
			}
		}
	}
	return true
}

func isLegacySetting(s slot) bool {
	for _, editable := range slots {
		if editable == s {
			return true
		}
	}
	return false
}

func (c *Channel) applyOrder(r Resolved, ids []string) error {
	if c.LinkPosition == nil {
		// Older pins can still retain their original non-trailing position.
		c.LinkPosition = (Differences{}).linkPosition("", r)
	}
	pos := c.LinkPosition
	var layer Override
	if pos == nil {
		ids = compactOrder(r, ids, layer)
	} else if pos.Before != "" || pos.After != "" {
		line, _ := one(r, "links")
		layer.Changes = []Change{{ID: line.ID, Before: pos.Before, After: pos.After}}
	}
	order, err := anchoredOrder(r, ids, &layer, pos)
	if err != nil {
		return err
	}
	byID := make(map[string]Block, len(r.Blocks))
	for _, b := range r.Blocks {
		byID[b.ID] = b
	}
	if len(layer.Changes) != 0 {
		var moves []move
		for _, change := range layer.Changes {
			m, err := placement(byID[change.ID], change, "", byID)
			if err != nil {
				return err
			}
			if !slices.Contains(order, m.id) {
				order = append(order, m.id)
			}
			moves = append(moves, m)
		}
		order, err = applyMoves(order, moves)
		if err != nil {
			return err
		}
	}
	for i, id := range order {
		c.Blocks[i+1] = byID[id] // Heading is always first
	}
	return nil
}

// ApplyPinned binds against the private, already resolved channel of one
// recipient, including hidden occurrences. No parent is consulted again.
func (c *Channel) ApplyPinned(changes []LegacyChange, check PinnedTemplateCheck) error {
	r := Resolved{Blocks: c.Blocks}
	for _, change := range changes {
		if change.Field == orderField {
			parts, _ := stringList(change.Value)
			var removed map[string]bool
			if pruned, ok := change.Value.(prunedOrder); ok {
				parts, removed = pruned.parts, pruned.removed
			}
			ids, ok := layoutIDsExcept(r, parts, removed)
			if !ok {
				return ambiguous(change.Field)
			}
			if err := c.applyOrder(r, ids); err != nil {
				return err
			}
			continue
		}
		slot := slots[change.Field]
		b, ok := one(r, slot.kind)
		if !ok {
			return ambiguous(change.Field)
		}
		if _, derived := change.Value.(derivedLabels); derived {
			delete(b.Settings, slot.setting)
			continue
		}
		if b.Settings == nil {
			for i := range c.Blocks {
				if c.Blocks[i].ID == b.ID {
					b.Settings = make(map[string]any)
					c.Blocks[i].Settings = b.Settings
				}
			}
		}
		if slot.setting == "enabled" && change.Value == true && b.Settings["enabled"] == false && b.Settings["template"] != nil {
			// Use the recipient's private template and the same data shape
			// as a profile write. Never return its text, path or position.
			b.Settings["enabled"] = true
			if check == nil || check(b.Settings, b.Kind == "alerts") != nil {
				b.Settings["enabled"] = false
				return invalid(string(change.Field), "The resulting presentation is invalid. Use the Message profile editor.")
			}
		}
		b.Settings[slot.setting] = change.Value
		if change.Field == limitField && !c.ThreadLimitSet {
			if c.Thread == nil {
				c.Thread = make(map[string]any)
			}
			c.Thread["limit"] = change.Value
		}
	}
	// Visibility edits can expose a combination that was disabled on this
	// recipient, even when the current Route is valid. Check the final state
	// only and keep diagnostics relative to the legacy input.
	for _, change := range changes {
		if (change.Field == descriptionField || change.Field == alertsField) && change.Value == true {
			r.Sources = make(map[string]*BlockSource, len(r.Blocks))
			for _, b := range r.Blocks {
				r.Sources[b.ID] = &BlockSource{}
			}
			return RouteError(r.validateCombination(), []LegacyChange{change})
		}
	}
	return nil
}

// ApplyValues updates the C-38 part used by the preceding renderer without
// projecting an unrelated field of a new parent into this recipient.
func (v *Legacy) ApplyValues(changes []LegacyChange) {
	for _, c := range changes {
		switch c.Field {
		case labelsField:
			if labels, ok := c.Value.(derivedLabels); ok {
				v.Labels = []string(labels)
			} else {
				v.Labels, _ = stringList(c.Value)
			}
		case fieldsField:
			v.Fields, _ = stringList(c.Value)
		case orderField:
			if pruned, ok := c.Value.(prunedOrder); ok {
				v.Order = pruned.parts
			} else {
				v.Order, _ = stringList(c.Value)
			}
		case summaryField:
			v.Summary = c.Value == true
		case descriptionField:
			v.Description = c.Value == true
		case showLabelsField:
			v.ShowLabels = c.Value == true
		case alertsField:
			v.Alerts = c.Value == true
		case linksField:
			v.Links = c.Value == true
		case limitField:
			switch n := c.Value.(type) {
			case int:
				v.Limit = n
			case float64:
				v.Limit = int(n)
			}
		}
	}
}
