// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"fmt"
	"maps"
	"slices"

	"github.com/muster-io/muster/internal/publicid"
)

// Layer is the last explicit choice, even when it equals the inherited value.
type Layer string

const (
	ProfileCommon  Layer = "profile"
	ProfileChannel Layer = "profile_channel"
	RouteCommon    Layer = "route"
	RouteChannel   Layer = "route_channel"
)

// Draft contains an unsaved presentation. A preview never mutates the inputs.
type Draft struct {
	Document                                        Document
	Thread                                          map[string]any
	ProfileChannels                                 map[string]Override
	Route                                           Override
	RouteChannels                                   map[string]Override
	channelsPath, threadPath                        string
	profileSettings, routeSettings, channelSettings settingPolicy
}

// Override adds local occurrences and edits inherited or local ones by ID.
type Override struct {
	Blocks      []Block        `json:"blocks,omitempty"`
	Changes     []Change       `json:"changes,omitempty"`
	Order       []string       `json:"order,omitempty"`
	Thread      map[string]any `json:"thread,omitempty"`
	ResetThread []string       `json:"reset_thread,omitempty"`
}

// Change resets individual properties without interpreting zero values as absence.
type Change struct {
	ID       string         `json:"id"`
	Settings map[string]any `json:"settings,omitempty"`
	Reset    []string       `json:"reset,omitempty"`
	After    string         `json:"after,omitempty"`
	Before   string         `json:"before,omitempty"`
}

// BlockSource records the provenance of an occurrence, its position and each setting.
type BlockSource struct {
	Presence, Position Layer
	Settings           map[string]Layer
	paths              map[string]string
}

// Resolved is the ordered presentation and the provenance of the effective values.
type Resolved struct {
	Blocks        []Block
	Sources       map[string]*BlockSource
	Thread        map[string]any
	ThreadSources map[string]Layer
	threadPaths   map[string]string
}

var channels = []string{"mattermost", "slack", "telegram", "bridge"}

// Resolve checks every channel, including overrides invisible in the requested preview.
func Resolve(d Draft, channel string) (Resolved, error) {
	if !slices.Contains(channels, channel) {
		return Resolved{}, invalid("/channel", "Unknown messenger.")
	}
	var result Resolved
	err := d.eachChannel(func(ch string, r Resolved) error {
		if ch == channel {
			result = r
		}
		return nil
	})
	return result, err
}

// eachChannel validates even an unselected channel and reports paths in the
// submitted document. Top-level draft fields take priority over saved ones.
func (d Draft) eachChannel(check func(string, Resolved) error) error {
	if d.ProfileChannels == nil {
		d.ProfileChannels = d.Document.ProfileChannels
		d.channelsPath = "/document"
	}
	if d.Thread == nil {
		d.Thread = d.Document.Thread
		d.threadPath = "/document"
	}
	for _, entry := range []struct {
		path      string
		overrides map[string]Override
	}{
		{d.channelsPath + "/profile_channels", d.ProfileChannels}, {"/route_channels", d.RouteChannels},
	} {
		for _, ch := range slices.Sorted(maps.Keys(entry.overrides)) {
			if !slices.Contains(channels, ch) {
				return invalid(entry.path+"/"+pointerKey(ch), "Unknown messenger.")
			}
		}
	}
	if err := d.validateIDs(); err != nil {
		return err
	}
	for _, ch := range channels {
		r, err := resolveChannel(d, ch)
		if err != nil {
			return err
		}
		if err := check(ch, r); err != nil {
			return err
		}
	}
	return nil
}

func resolveChannel(d Draft, ch string) (Resolved, error) {
	r := Resolved{Sources: make(map[string]*BlockSource), Thread: make(map[string]any), ThreadSources: make(map[string]Layer)}
	r.threadPaths = map[string]string{}
	for _, l := range []struct {
		layer    Layer
		path     string
		override Override
		policy   settingPolicy
	}{
		{ProfileCommon, "/document", Override{Blocks: d.Document.Blocks}, d.profileSettings},
		{ProfileChannel, d.channelsPath + "/profile_channels/" + ch, d.ProfileChannels[ch], d.profileSettings},
		{RouteCommon, "/route_override", d.Route, d.routeSettings},
		{RouteChannel, "/route_channels/" + ch, d.RouteChannels[ch], d.channelSettings},
	} {
		if err := r.apply(l.override, l.layer, l.path, l.policy); err != nil {
			return Resolved{}, err
		}
		thread, reset, path := l.override.Thread, l.override.ResetThread, l.path
		if l.layer == ProfileCommon {
			thread, path = d.Thread, d.threadPath
		}
		if err := l.policy.applySettings("thread", r.Thread, r.ThreadSources, r.threadPaths, thread, reset, l.layer, path+"/thread", path+"/reset_thread"); err != nil {
			return Resolved{}, err
		}
		if err := r.validateCombination(); err != nil {
			return Resolved{}, err
		}
	}
	// Unset Thread controls follow the final root Alert style. A Thread pin
	// survives an independent change to the corresponding root setting.
	for _, b := range r.Blocks {
		if b.Kind != "alerts" {
			continue
		}
		for key, v := range b.Settings {
			if _, explicit := r.Thread[key]; !explicit && key != "enabled" {
				r.Thread[key], r.ThreadSources[key] = v, r.Sources[b.ID].Settings[key]
				r.threadPaths[key] = r.Sources[b.ID].paths[key]
			}
		}
	}
	if err := validateAlertStyle(r.Thread, &BlockSource{Settings: r.ThreadSources, paths: r.threadPaths}, nil); err != nil {
		return Resolved{}, err
	}
	return r, nil
}

func (r *Resolved) apply(o Override, layer Layer, path string, policy settingPolicy) error {
	byID := make(map[string]Block, max(len(r.Blocks), len(o.Blocks)))
	kinds := map[string]bool{}
	var heading, service, buttons string
	var middle, local []string
	record := func(b Block, added bool) {
		byID[b.ID] = b
		kinds[b.Kind] = true
		switch b.Kind {
		case "heading":
			heading = b.ID
		case "service":
			service = b.ID
		case "buttons":
			buttons = b.ID
		default:
			if added {
				local = append(local, b.ID)
			} else {
				middle = append(middle, b.ID)
			}
		}
	}
	for _, b := range r.Blocks {
		record(b, false)
	}
	for i, b := range o.Blocks {
		field := fmt.Sprintf("%s/blocks/%d", path, i)
		id := publicid.Normalize(b.ID)
		if err := validateKind(b.Kind, kinds, i, layer, field); err != nil {
			return err
		}
		src := &BlockSource{Presence: layer, Position: layer, Settings: make(map[string]Layer), paths: map[string]string{}}
		settings := map[string]any{}
		if err := policy.applySettings(b.Kind, settings, src.Settings, src.paths, b.Settings, nil, layer, field+"/settings", ""); err != nil {
			return err
		}
		r.Sources[id] = src
		record(Block{ID: id, Kind: b.Kind, Settings: settings}, layer != ProfileCommon)
	}
	if heading == "" {
		return invalid(path+"/blocks", "A Message profile needs a Heading first.")
	}
	var order []string
	pinned := map[string]bool{}
	for i, raw := range o.Order {
		id := publicid.Normalize(raw)
		if pinned[id] || !movable(byID[id].Kind) {
			return invalid(fmt.Sprintf("%s/order/%d", path, i), "Expected a distinct middle block.")
		}
		order = append(order, id)
		pinned[id] = true
		r.Sources[id].Position = layer
	}
	middle = mergeOrder(middle, order, pinned)
	for _, id := range local {
		if !pinned[id] {
			middle = append(middle, id)
		}
	}
	seen := map[string]bool{}
	var moves []move
	for i, c := range o.Changes {
		field := fmt.Sprintf("%s/changes/%d", path, i)
		id := publicid.Normalize(c.ID)
		src := r.Sources[id]
		if seen[id] {
			return fieldError(field+"/id", "duplicate", "Use one edit per block in a layer.")
		}
		if src == nil {
			return fieldError(field+"/id", "unknown_id", "No such block in the draft.")
		}
		seen[id] = true
		b := byID[id]
		if err := policy.applySettings(b.Kind, b.Settings, src.Settings, src.paths, c.Settings, c.Reset, layer, field+"/settings", field+"/reset"); err != nil {
			return err
		}
		if c.After == "" && c.Before == "" {
			continue
		}
		m, err := placement(b, c, field, byID)
		if err != nil {
			return err
		}
		moves = append(moves, m)
		src.Position = layer
	}
	middle, err := applyMoves(middle, moves)
	if err != nil {
		return err
	}
	r.Blocks = []Block{byID[heading]}
	for _, id := range middle {
		r.Blocks = append(r.Blocks, byID[id])
	}
	for _, id := range []string{service, buttons} {
		if id != "" {
			r.Blocks = append(r.Blocks, byID[id])
		}
	}
	return nil
}

// mergeOrder inserts runs of new parent blocks around the retained child order.
// A surviving predecessor wins even when its successor moved to the left.
func mergeOrder(parent, order []string, pinned map[string]bool) []string {
	if len(order) == 0 {
		return parent
	}
	after := make(map[string][]string)
	var first, prev string
	for _, id := range parent {
		if pinned[id] {
			if first == "" {
				first = id
			}
			prev = id
		} else {
			after[prev] = append(after[prev], id)
		}
	}
	if first == "" {
		return append(order, parent...)
	}
	var out []string
	for _, id := range order {
		if id == first {
			out = append(out, after[""]...)
		}
		out = append(out, id)
		out = append(out, after[id]...)
	}
	return out
}

type move struct {
	id, anchor, path string
	before           bool
}

func placement(b Block, c Change, path string, byID map[string]Block) (move, error) {
	m := move{id: b.ID}
	for _, a := range []struct{ name, raw string }{{"after", c.After}, {"before", c.Before}} {
		if a.raw == "" {
			continue
		}
		id, err := publicid.Parse(publicid.MessageBlock, a.raw)
		other, present := byID[id]
		if err != nil || id == b.ID || !movable(b.Kind) || (present && !movable(other.Kind)) {
			return move{}, invalid(path+"/"+a.name, "Expected a different middle block as a neighbour.")
		}
		if present && m.anchor == "" {
			m.anchor, m.path, m.before = id, path+"/"+a.name, a.name == "before"
		}
	}
	return m, nil
}

// Resolve the chosen anchor before moving its dependants. Missing anchors are
// normal when the parent changed while a Route had a local position.
func applyMoves(order []string, moves []move) ([]string, error) {
	byID := make(map[string]move, len(moves))
	for _, m := range moves {
		byID[m.id] = m
	}
	visiting := map[string]bool{}
	var place func(move) error
	place = func(m move) error {
		if _, ok := byID[m.id]; !ok {
			return nil
		}
		visiting[m.id] = true
		if visiting[m.anchor] {
			return invalid(m.path, "Cyclic block positions.")
		}
		if dep, ok := byID[m.anchor]; ok {
			if err := place(dep); err != nil {
				return err
			}
		}
		i := slices.Index(order, m.id)
		order = slices.Delete(order, i, i+1)
		at := len(order)
		if m.anchor != "" {
			at = slices.Index(order, m.anchor)
			if !m.before {
				at++
			}
		}
		order = slices.Insert(order, at, m.id)
		delete(visiting, m.id)
		delete(byID, m.id)
		return nil
	}
	for _, m := range moves {
		if err := place(m); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// RuleIDs collects explicit references across all layers. Even a reference
// outside the requested channel must belong to this Organization.
func (d Draft) RuleIDs() []string {
	if d.ProfileChannels == nil {
		d.ProfileChannels = d.Document.ProfileChannels
	}
	seen := map[string]bool{}
	collect := func(values map[string]any) {
		ids, _ := stringList(values["rules"])
		for _, id := range ids {
			seen[publicid.Normalize(id)] = true
		}
	}
	add := func(o Override) {
		for _, b := range o.Blocks {
			collect(b.Settings)
		}
		for _, c := range o.Changes {
			if !slices.Contains(c.Reset, "rules") {
				collect(c.Settings)
			}
		}
	}
	add(Override{Blocks: d.Document.Blocks})
	add(d.Route)
	for _, ch := range channels {
		add(d.ProfileChannels[ch])
		add(d.RouteChannels[ch])
	}
	return slices.Sorted(maps.Keys(seen))
}
