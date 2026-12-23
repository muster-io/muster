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
					if err := d.orderLayer(doc, key, nil, next[key], previous.layer(key), true, false); err != nil {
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
	// Re-resolve even the channels that only pin extras after the common edit.
	for _, ch := range append([]string{""}, channels...) {
		if len(ids[ch]) == 0 {
			continue
		}
		force := ch == "" || len(ids[""]) != len(ids[ch])
		if err := d.orderLayer(doc, ch, ids[ch], next[ch], previous.layer(ch), change.Reset, force); err != nil {
			return err
		}
	}
	return nil
}

func (d *Differences) orderLayer(doc Document, ch string, ids []string, original Resolved, previous Override, reset, force bool) error {
	layer := d.layer(ch)
	pins := positions(layer, ids)
	pinned := len(pins.Order)+len(pins.Changes) > 0
	if !sameValue(pins, positions(previous, ids)) && (reset && pinned || !reset && !ordered(original, ids)) {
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
	extras := middleIDs(original, ids, false)
	matches := func() bool {
		draft := d.draft(doc)
		draft.ProfileChannels = doc.ProfileChannels
		draft.Thread = doc.Thread
		r, err := resolveChannel(draft, ch)
		return err == nil && ordered(r, ids) && slices.Equal(middleIDs(r, ids, false), extras)
	}
	if !force && !pinned && matches() {
		return nil
	}
	if saved {
		state.restore(&layer)
	} else {
		if d.LegacyPositions == nil {
			d.LegacyPositions = map[string]orderState{}
		}
		state = saveOrder(layer)
		d.LegacyPositions[ch] = state
	}
	clearMoves(&layer, ids)
	full, err := anchoredOrder(original, ids, &layer)
	if err != nil {
		return err
	}
	// Prefer the existing sparse pins. If the parent merge would reverse
	// extras, constrain the remaining free positions in this layer as well.
	layer.Order = nil
	for _, id := range full {
		if slices.Contains(ids, id) || slices.Contains(state.Order, id) {
			layer.Order = append(layer.Order, id)
		}
	}
	save()
	if matches() {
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
func anchoredOrder(r Resolved, ids []string, layer *Override) ([]string, error) {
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
			waiting = append(waiting, freeExtra{id, preferred})
		}
	}
	flush(len(ids))
	return order, nil
}
