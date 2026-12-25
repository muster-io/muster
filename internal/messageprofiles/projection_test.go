// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func oldLayout() Legacy {
	return Legacy{Labels: []string{"team"}, Fields: []string{"severity", "route", "teams", "started_at"}, Order: []string{"fields", "text", "labels", "alerts"}, Summary: true, Description: true, ShowLabels: true, Alerts: true, Limit: 5, Links: true}
}

func TestLegacyProjectionEveryField(t *testing.T) {
	doc := builtin(Compact)
	before := oldLayout()
	after := Legacy{OwnLabels: true, OwnLayout: true, Labels: []string{}, Fields: []string{"started_at", "label:zone", "firing_total"}, Order: []string{"alerts", "labels", "text", "fields"}, Limit: 3}
	changes := after.Changes(before, true, nil)
	if len(changes) != 9 {
		t.Fatalf("not all legacy fields: %v", changes)
	}
	d, err := ApplyLegacy(doc, Differences{}, Differences{}, changes)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Legacy) != 9 || !sameValue(Project(d.draft(doc), after, oldLayout(), true), after) {
		t.Fatalf("projection: %+v", d)
	}
	for _, ch := range channels {
		r, err := Resolve(d.draft(doc), ch)
		if err != nil {
			t.Fatal(err)
		}
		var order []string
		for _, b := range r.Blocks {
			switch b.Kind {
			case "labels", "alerts", "information", "summary", "description":
				order = append(order, b.Kind)
			}
			switch b.Kind {
			case "labels":
				if labels, ok := stringList(b.Settings["labels"]); !ok || labels == nil || len(labels) != 0 {
					t.Fatalf("lost empty labels: %v", b)
				}
			case "information":
				if !sameValue(b.Settings["fields"], after.Fields) {
					t.Errorf("fields: %v", b)
				}
				continue
			case "alerts":
				if b.Settings["limit"] != 3 {
					t.Errorf("limit: %v", b)
				}
			case "links", "summary", "description":
			default:
				continue
			}
			if b.Settings["enabled"] != false {
				t.Errorf("%s lost disabled state %v", ch, b)
			}
		}
		if !slices.Equal(order, []string{"alerts", "labels", "summary", "description", "information"}) {
			t.Fatalf("%s order: %v", ch, order)
		}
	}
	if len(after.Changes(after, false, d.Legacy)) != 0 {
		t.Fatal("read-back is a change")
	}
	for _, labelsFirst := range []bool{true, false} {
		reset := after
		reset.OwnLabels, reset.OwnLayout = !labelsFirst, labelsFirst
		mid, err := ApplyLegacy(doc, d, d, reset.Changes(after, false, d.Legacy))
		if err != nil {
			t.Fatal(err)
		}
		projected := Project(mid.draft(doc), before, oldLayout(), true)
		if (projected.Limit == 3) != labelsFirst || (len(projected.Labels) == 0) == labelsFirst {
			t.Fatalf("reset %v: %+v", labelsFirst, projected)
		}
		cleared, err := ApplyLegacy(doc, mid, mid, before.Changes(reset, false, mid.Legacy))
		if err != nil {
			t.Fatal(err)
		}
		if raw, err := cleared.Encode(); err != nil || raw != nil {
			t.Fatalf("reset left %s: %v", raw, err)
		}
	}
}

func TestLegacyAmbiguityChecksOnlyChangedSlots(t *testing.T) {
	for _, where := range []string{"profile", "profile_channel", "route", "route_channel", "missing"} {
		doc := builtin(Compact)
		d := Differences{}
		added := []Block{{ID: labelsID, Kind: "labels", Settings: map[string]any{"enabled": false}}}
		switch where {
		case "profile":
			doc = builtin(Detailed)
		case "profile_channel":
			doc.ProfileChannels = map[string]Override{"bridge": {Blocks: added}}
		case "route":
			d.Route.Blocks = added
		case "route_channel":
			d.Channels = map[string]Override{"telegram": {Blocks: added}}
		case "missing":
			doc.Blocks = slices.DeleteFunc(doc.Blocks, func(b Block) bool { return b.Kind == "labels" })
		}
		initial, _ := json.Marshal(d)
		for _, field := range []LegacyField{labelsField, showLabelsField, orderField} {
			v := any(false)
			if field == orderField {
				v = oldLayout().Order
			}
			_, err := ApplyLegacy(doc, d, d, []LegacyChange{{limitField, 3, false}, {field, v, false}})
			f, ok := errors.AsType[*FieldError](err)
			if !ok || f.Code != "ambiguous_message_profile_field" || f.Pointer != string(field) || !strings.Contains(f.Detail, "block ID") {
				t.Fatalf("%s %s: %v", where, field, err)
			}
		}
		before := Project(d.draft(doc), oldLayout(), oldLayout(), false)
		after := before
		after.Limit, after.OwnLayout = 3, true
		updated, err := ApplyLegacy(doc, d, d, after.Changes(before, false, d.Legacy))
		if err != nil || len(updated.Legacy) != 1 {
			t.Fatalf("%s blocked valid edit: %v", where, err)
		}
		if got, _ := json.Marshal(d); string(initial) != string(got) {
			t.Fatal("changed input")
		}
		if p := Project(updated.draft(doc), before, oldLayout(), false); p.Limit != 3 {
			t.Fatalf("wrong projection %v", p)
		}
	}
}

func TestLegacyChannelMappingAndConflicts(t *testing.T) {
	doc := profileDraft().Document
	d := Differences{Channels: map[string]Override{"telegram": {Changes: []Change{{ID: alertsID, Settings: map[string]any{"limit": 7, "show_resolved": false}}}, Thread: map[string]any{"limit": 1}}}}
	delta := []LegacyChange{{limitField, 3, false}}
	got, err := ApplyLegacy(doc, d, d, delta)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range channels {
		r, err := Resolve(got.draft(doc), ch)
		b, _ := one(r, "alerts")
		if err != nil || b.Settings["limit"] != 3 {
			t.Fatalf("%s: %+v %v", ch, r, err)
		}
		if ch == "telegram" && (b.Settings["show_resolved"] != false || !sameValue(r.Thread["limit"], 1)) {
			t.Fatalf("lost unrelated edit: %+v", r)
		}
	}
	for _, edit := range []Differences{
		d, {Route: Override{Changes: []Change{{ID: alertsID, Settings: map[string]any{"limit": 6}}}}},
	} {
		_, err := ApplyLegacy(doc, Differences{}, edit, delta)
		if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != string(limitField) || f.Code != "invalid_format" {
			t.Fatalf("mixed edit: %v", err)
		}
	}
	eq := Differences{Route: Override{Changes: []Change{{ID: strings.ToLower(alertsID), Settings: map[string]any{"limit": 3, "show_resolved": false}}}}}
	merged, err := ApplyLegacy(doc, Differences{}, eq, delta)
	if err != nil || len(merged.Route.Changes) != 1 || merged.Route.Changes[0].Settings["show_resolved"] != false {
		t.Fatalf("consistent edit: %+v %v", merged, err)
	}
}

func TestLegacyOrderKeepsExtrasAndSplitText(t *testing.T) {
	doc := builtin(Compact)
	id := func(kind string) string { b, _ := one(Resolved{Blocks: doc.Blocks}, kind); return b.ID }
	extras := []Block{{ID: textID, Kind: "custom_text", Settings: map[string]any{"text": "kept"}}}
	d := Differences{Route: Override{Blocks: extras, Order: []string{id("information"), id("summary"), id("description"), textID, id("labels"), id("alerts")}},
		Channels: map[string]Override{"slack": {Order: []string{id("links"), id("labels"), textID, id("information"), id("summary"), id("description"), id("alerts")}}}}
	order := []string{"labels", "alerts", "text", "fields"}
	got, err := ApplyLegacy(doc, d, d, []LegacyChange{{orderField, order, false}})
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range channels {
		r, err := Resolve(got.draft(doc), ch)
		if err != nil {
			t.Fatal(err)
		}
		var matched, extra []string
		for i, b := range r.Blocks {
			switch b.Kind {
			case "summary":
				if r.Blocks[i+1].Kind != "description" {
					t.Fatalf("%s split text: %+v", ch, r.Blocks)
				}
				matched = append(matched, "text")
			case "information":
				matched = append(matched, "fields")
			case "labels", "alerts":
				matched = append(matched, b.Kind)
			case "custom_text", "links":
				extra = append(extra, b.Kind)
			}
		}
		if !slices.Equal(order, matched) || len(extra) != 2 || ch == "slack" && extra[0] != "links" {
			t.Fatalf("%s: %v %v", ch, matched, extra)
		}
	}
}

func TestRouteCanonicalDifferences(t *testing.T) {
	d := Differences{Route: Override{Changes: []Change{{ID: strings.ToLower(alertsID), Settings: map[string]any{"limit": 1}, Reset: []string{"limit"}}, {ID: strings.ToLower(linksID), Settings: map[string]any{"rules": []string{"kr0000000000aa"}}}}, Thread: map[string]any{"limit": 2}, ResetThread: []string{"limit"}},
		Channels: map[string]Override{"telegram": {}, "bridge": {Blocks: []Block{{ID: strings.ToLower(textID), Kind: "custom_text", Settings: map[string]any{"text": "keep"}}}, Order: []string{strings.ToLower(textID)}}}}
	raw, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, lost := range []string{"telegram", "limit", "reset", alertsID} {
		if strings.Contains(string(raw), lost) {
			t.Errorf("retained %s: %s", lost, raw)
		}
	}
	for _, kept := range []string{textID, linksID, "KR0000000000AA", "keep"} {
		if !strings.Contains(string(raw), kept) {
			t.Errorf("lost %s: %s", kept, raw)
		}
	}
	if d.Route.Changes[0].Settings["limit"] != 1 {
		t.Fatal("mutated input")
	}
}

func TestLegacyOrderRejoinsSeparatedText(t *testing.T) {
	doc := builtin(Compact)
	doc.Blocks = slices.Insert(doc.Blocks, 2, Block{ID: textID, Kind: "custom_text", Settings: map[string]any{"text": "inserted"}})
	d, err := ApplyLegacy(doc, Differences{}, Differences{}, []LegacyChange{{orderField, []string{"labels", "text", "alerts", "fields"}, false}})
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range channels {
		r, err := Resolve(d.draft(doc), ch)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(r.Blocks, func(b Block) bool { return b.Kind == "summary" })
		if i < 0 || r.Blocks[i+1].Kind != "description" || r.Blocks[i+2].ID != textID {
			t.Fatalf("%s: %+v", ch, r.Blocks)
		}
	}
	cleared, err := ApplyLegacy(doc, d, d, []LegacyChange{{orderField, oldLayout().Order, true}})
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := cleared.Encode(); err != nil || raw != nil {
		t.Fatalf("order reset left %s: %v", raw, err)
	}
}

func TestLegacyDistinctChannelSlots(t *testing.T) {
	doc := profileDraft().Document
	doc.Blocks = slices.Delete(doc.Blocks, 1, 2)
	doc.ProfileChannels = map[string]Override{}
	for i, ch := range channels {
		doc.ProfileChannels[ch] = Override{Blocks: []Block{{ID: "MB0000000000B" + string(rune('A'+i)), Kind: "labels", Settings: map[string]any{"labels": []string{"old"}}}}}
	}
	edits := []LegacyChange{{labelsField, []string{}, false}, {showLabelsField, false, false}}
	d, err := ApplyLegacy(doc, Differences{}, Differences{}, edits)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Route.Changes) > 0 || len(d.Channels) != 4 {
		t.Fatalf("channel-only IDs escaped their layers: %+v", d)
	}
	for _, ch := range channels {
		c := d.Channels[ch].Changes
		if len(c) != 1 || c[0].ID != doc.ProfileChannels[ch].Blocks[0].ID || c[0].Settings["enabled"] != false || !sameValue(c[0].Settings["labels"], []string{}) {
			t.Fatalf("%s: %+v", ch, c)
		}
	}
	doc.ProfileChannels["bridge"] = Override{}
	if _, err := ApplyLegacy(doc, Differences{}, Differences{}, edits); err == nil {
		t.Fatal("accepted a missing target in the last channel")
	}
}

func TestRouteOverrideRuleAndTemplateChecks(t *testing.T) {
	s, _ := writer()
	doc := profileDraft().Document
	d := Differences{Channels: map[string]Override{"bridge": {Changes: []Change{{ID: linksID, Settings: map[string]any{"rules": []string{"KR0000000000AB"}}}}}}}
	if err := s.CheckRoute(t.Context(), nil, doc, d, d, false); !errors.Is(err, ErrRuleRead) {
		t.Fatalf("missing rule permission: %v", err)
	}
	if got := rulePointer(d.draft(Document{}), nil); got != "/route_channels/bridge/changes/0/settings/rules/0" {
		t.Fatalf("wrong rule path: %s", got)
	}
	d.Channels["bridge"] = Override{Changes: []Change{{ID: alertsID, Settings: map[string]any{"template": "{{ env \"HOME\" }}"}}}}
	original := s.CheckRoute(t.Context(), nil, doc, d, d, false)
	err := RouteError(original, nil)
	if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != "/message_profile/route_channels/bridge/changes/0/settings/template" {
		t.Fatalf("wrong sandbox path: %v", err)
	}
	if f, ok := errors.AsType[*FieldError](RouteError(original, []LegacyChange{{limitField, 3, false}})); !ok || f.Pointer != string(limitField) || strings.Contains(f.Detail, "HOME") {
		t.Fatalf("template error disclosed: %v", f)
	}
}

func TestLegacyHiddenRouteSettings(t *testing.T) {
	doc := builtin(Compact)
	base := oldLayout()
	after := Legacy{OwnLabels: true, OwnLayout: true, Labels: []string{}, Fields: []string{"started_at"}, Order: base.Order, Limit: 3}
	for _, change := range after.Changes(base, false, nil) {
		t.Run(string(change.Field), func(t *testing.T) {
			target := slots[change.Field]
			block, _ := one(Resolved{Blocks: doc.Blocks}, target.kind)
			pin := func(v any) Override {
				return Override{Changes: []Change{{ID: block.ID, Settings: map[string]any{target.setting: v}}}}
			}
			var contradictory, channel any
			switch change.Field {
			case labelsField:
				contradictory, channel = []string{"zone"}, []string{"cluster"}
			case fieldsField:
				contradictory, channel = []string{"severity"}, []string{"route"}
			case limitField:
				contradictory, channel = 8, 7
			default:
				contradictory, channel = true, false
			}
			previous := Differences{Channels: map[string]Override{}}
			doc.ProfileChannels = map[string]Override{}
			for _, ch := range channels {
				doc.ProfileChannels[ch] = pin(contradictory)
				previous.Channels[ch] = pin(channel)
			}
			raw, _ := previous.Encode()
			for _, ch := range append([]string{""}, channels...) {
				proposed, _ := previous.clone()
				if ch == "" {
					proposed.Route = pin(contradictory)
				} else {
					proposed.Channels[ch] = pin(contradictory)
				}
				submitted, _ := proposed.Encode()
				_, err := ApplyLegacy(doc, previous, proposed, []LegacyChange{change})
				if f, ok := errors.AsType[*FieldError](err); !ok || f.Code != "invalid_format" || f.Pointer != string(change.Field) {
					t.Fatalf("conflict in %q: %v", ch, err)
				}
				if now, _ := proposed.Encode(); string(now) != string(submitted) {
					t.Fatal("modified rejected proposal")
				}
			}
			agreed, _ := previous.clone()
			agreed.Route = pin(change.Value)
			got, err := ApplyLegacy(doc, previous, agreed, []LegacyChange{change})
			if err != nil {
				t.Fatal(err)
			}
			for _, ch := range append([]string{""}, channels...) {
				layer := got.Route
				if ch != "" {
					layer = got.Channels[ch]
				}
				if !sameValue(localSetting(layer, block.ID, target.setting), change.Value) {
					t.Fatalf("wrong %q pin: %+v", ch, layer)
				}
			}
			for _, proposal := range []Differences{got, {}, {Route: got.Route}, {Channels: got.Channels}} {
				cleared, err := ApplyLegacy(doc, got, proposal, []LegacyChange{{Field: change.Field, Reset: true}})
				if err != nil {
					t.Fatal(err)
				}
				if raw, err := cleared.Encode(); err != nil || raw != nil {
					t.Fatalf("reset left %s: %v", raw, err)
				}
			}
			if now, _ := previous.Encode(); string(now) != string(raw) {
				t.Fatal("modified prior layers")
			}
		})
	}
}

func TestLegacyOrderEveryLayer(t *testing.T) {
	doc := builtin(Compact)
	id := func(kind string) string { b, _ := one(Resolved{Blocks: doc.Blocks}, kind); return b.ID }
	notes, links := id("annotations"), id("links")
	doc.ProfileChannels = map[string]Override{
		"slack":  {Order: []string{links, notes}},
		"bridge": {Blocks: []Block{{ID: textID, Kind: "custom_text", Settings: map[string]any{"text": "kept"}}}},
	}
	original := Differences{Channels: map[string]Override{
		"telegram":   {Order: []string{notes, links}},
		"mattermost": {Order: []string{links, notes}},
	}}
	want := map[string][]string{"": {notes, links}, "mattermost": {links, notes}, "slack": {links, notes}, "telegram": {notes, links}, "bridge": {notes, links, textID}}
	previous := original
	order := oldLayout().Order
	var permutations func(int)
	permutations = func(start int) {
		if start < len(order) {
			for i := start; i < len(order); i++ {
				order[start], order[i] = order[i], order[start]
				permutations(start + 1)
				order[start], order[i] = order[i], order[start]
			}
			return
		}
		d, err := ApplyLegacy(doc, previous, previous, []LegacyChange{{orderField, order, false}})
		if err != nil {
			t.Fatalf("%v: %v", order, err)
		}
		for ch, extras := range want {
			r, err := d.draft(doc).common()
			if ch != "" {
				r, err = Resolve(d.draft(doc), ch)
			}
			if err != nil {
				t.Fatal(err)
			}
			var seen, other []string
			for i, b := range r.Blocks {
				switch b.Kind {
				case "summary":
					if r.Blocks[i+1].Kind != "description" {
						t.Fatalf("split text in %s: %v", ch, r.Blocks)
					}
					seen = append(seen, "text")
				case "information":
					seen = append(seen, "fields")
				case "alerts", "labels":
					seen = append(seen, b.Kind)
				case "annotations", "links", "custom_text":
					other = append(other, b.ID)
				}
			}
			if !slices.Equal(order, seen) || !slices.Equal(other, extras) {
				t.Fatalf("%s want %v with %v, got %v with %v", ch, order, extras, seen, other)
			}
		}
		reset := []LegacyChange{{orderField, oldLayout().Order, true}}
		cleared, err := ApplyLegacy(doc, d, d, reset)
		if err != nil {
			t.Fatal(err)
		}
		a, _ := cleared.Encode()
		b, _ := original.Encode()
		if string(a) != string(b) {
			t.Fatalf("reset changed extra positions: %s vs %s", a, b)
		}
		cleared, err = ApplyLegacy(doc, d, Differences{}, reset)
		if raw, _ := cleared.Encode(); err != nil || raw != nil {
			t.Fatalf("compatible reset left %s: %v", raw, err)
		}
		previous = d
	}
	permutations(0)
}

func TestLegacyOrderHiddenCommonConflict(t *testing.T) {
	doc := builtin(Compact)
	pin := func(order []string) Override {
		ids, _ := layoutIDs(Resolved{Blocks: doc.Blocks}, order)
		return Override{Order: ids}
	}
	before := Differences{Channels: map[string]Override{}}
	for _, ch := range channels {
		before.Channels[ch] = pin(oldLayout().Order)
	}
	after := before
	after.Route = pin([]string{"fields", "labels", "text", "alerts"})
	_, err := ApplyLegacy(doc, before, after, []LegacyChange{{orderField, []string{"alerts", "labels", "text", "fields"}, false}})
	if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != string(orderField) || f.Code != "invalid_format" {
		t.Fatalf("masked order: %v", err)
	}
}

func TestLegacyOrderAnchoredExtraAndChannelOnlyPart(t *testing.T) {
	doc := builtin(Compact)
	summary, _ := one(Resolved{Blocks: doc.Blocks}, "summary")
	doc.Blocks = slices.DeleteFunc(doc.Blocks, func(b Block) bool { return b.Kind == "labels" })
	doc.ProfileChannels = map[string]Override{}
	for i, ch := range channels {
		doc.ProfileChannels[ch] = Override{Blocks: []Block{{ID: "MB0000000000B" + string(rune('A'+i)), Kind: "labels"}}}
	}
	original := Differences{Route: Override{
		Blocks:  []Block{{ID: textID, Kind: "custom_text", Settings: map[string]any{"text": "extra"}}},
		Changes: []Change{{ID: textID, After: summary.ID}},
	}}
	order := []string{"alerts", "labels", "text", "fields"}
	d, err := ApplyLegacy(doc, original, original, []LegacyChange{{orderField, order, false}})
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range channels {
		r, err := Resolve(d.draft(doc), ch)
		if err != nil {
			t.Fatal(err)
		}
		ids, ok := layoutIDs(r, order)
		if !ok || !ordered(r, ids) {
			t.Fatalf("%s: %v", ch, r.Blocks)
		}
		if slices.Contains(d.Route.Order, doc.ProfileChannels[ch].Blocks[0].ID) {
			t.Fatalf("%s ID stored in common order", ch)
		}
	}
	reset, err := ApplyLegacy(doc, d, d, []LegacyChange{{Field: orderField, Reset: true}})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := reset.Encode()
	b, _ := original.Encode()
	if string(a) != string(b) {
		t.Fatalf("lost extra anchor: %s vs %s", a, b)
	}
}

func TestLegacyDefaultsAfterRemovingParentSettings(t *testing.T) {
	doc := builtin(Compact)
	for i := range doc.Blocks {
		doc.Blocks[i].Settings = nil
	}
	defaults := oldLayout()
	stale := Legacy{OwnLayout: true, OwnLabels: true, Order: defaults.Order, Fields: []string{"severity"}, Labels: []string{"app"}, Limit: 11}
	got := Project(Draft{Document: doc}, stale, defaults, false)
	if !got.Summary || !got.Description || !got.ShowLabels || !got.Alerts || !got.Links || got.Limit != defaults.Limit ||
		!slices.Equal(got.Labels, defaults.Labels) || !slices.Equal(got.Fields, defaults.Fields) {
		t.Fatalf("old snapshot won over parent defaults: %+v", got)
	}
}

// Exercise the same Encode/JSON boundary as a saved Route. Compare both
// the inputs to the resolver and its order, settings and source paths.
func storedPositions(t *testing.T, d Differences) Differences {
	t.Helper()
	raw, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var decoded Differences
	if raw != nil {
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
	}
	return decoded
}

func TestLegacyOrderPositionsRoundTrip(t *testing.T) {
	doc := builtin(Compact)
	id := func(kind string) string { b, _ := one(Resolved{Blocks: doc.Blocks}, kind); return b.ID }
	notes, links, alerts := id("annotations"), id("links"), id("alerts")
	summary, desc, labels, info := id("summary"), id("description"), id("labels"), id("information")
	reversed := Override{Order: []string{notes, links}, Changes: []Change{{ID: notes, After: links}}}
	after := Override{Changes: []Change{{ID: links, After: alerts}}}
	before := Override{Changes: []Change{{ID: notes, Before: links}}}
	movedPart := Override{Order: []string{alerts, links, summary, notes, desc, labels, info}, Changes: []Change{
		{ID: labels, After: info, Settings: map[string]any{"caption": "kept"}},
		{ID: links, Before: notes},
		{ID: alerts, Before: summary},
		{ID: desc, After: labels, Before: summary},
	}}
	for _, tc := range []struct {
		name     string
		original Differences
	}{
		{"order and opposite move", Differences{Route: reversed}},
		{"only Links after Alerts", Differences{Route: after}},
		{"only Annotations before Description", Differences{Route: Override{Changes: []Change{{ID: notes, Before: desc}}}}},
		{"only Links after Summary", Differences{Route: Override{Changes: []Change{{ID: links, After: summary}}}}},
		{"chained extra anchors", Differences{Route: Override{Changes: []Change{{ID: links, After: alerts}, {ID: notes, Before: links}}}}},
		{"fallback anchor", Differences{Route: Override{Changes: []Change{{ID: links, After: textID, Before: alerts}}}}},
		{"different positions in every layer", Differences{Route: movedPart, Channels: map[string]Override{
			"mattermost": reversed, "slack": after, "telegram": before, "bridge": movedPart,
		}}},
		{"channel moves only", Differences{Channels: map[string]Override{
			"mattermost": after, "slack": before, "telegram": {Changes: []Change{{ID: summary, Before: alerts}}}, "bridge": {Changes: []Change{{ID: links, Before: labels}}},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := storedPositions(t, tc.original)
			previous := original
			resolve := func(d Differences, ch string) Resolved {
				t.Helper()
				var r Resolved
				var err error
				if ch == "" {
					r, err = d.draft(doc).common()
				} else {
					r, err = Resolve(d.draft(doc), ch)
				}
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			for _, order := range [][]string{{"alerts", "labels", "text", "fields"}, {"fields", "alerts", "text", "labels"}, {"text", "fields", "labels", "alerts"}} {
				got, err := ApplyLegacy(doc, previous, previous, []LegacyChange{{orderField, order, false}})
				if err != nil {
					t.Fatalf("%v: %v", order, err)
				}
				got = storedPositions(t, got)
				ids, _ := layoutIDs(Resolved{Blocks: doc.Blocks}, order)
				for _, ch := range append([]string{""}, channels...) {
					r := resolve(got, ch)
					if !ordered(r, ids) || !slices.Equal(middleIDs(r, ids, false), middleIDs(resolve(original, ch), ids, false)) {
						t.Fatalf("%s %v: %+v", ch, order, r.Blocks)
					}
					for _, c := range original.layer(ch).Changes {
						if (c.ID == notes || c.ID == links) && !slices.ContainsFunc(got.layer(ch).Changes, func(edit Change) bool { return edit.ID == c.ID && edit.After == c.After && edit.Before == c.Before }) {
							t.Fatalf("lost anchor in %s: %+v", ch, c)
						}
					}
				}
				reset, err := ApplyLegacy(doc, got, got, []LegacyChange{{Field: orderField, Reset: true}})
				if err != nil {
					t.Fatal(err)
				}
				saved, _ := original.Encode()
				cleared, _ := reset.Encode()
				if string(saved) != string(cleared) {
					t.Fatalf("changed order inputs: %s vs %s", saved, cleared)
				}
				reset = storedPositions(t, reset)
				for _, ch := range append([]string{""}, channels...) {
					if !reflect.DeepEqual(resolve(original, ch), resolve(reset, ch)) {
						t.Fatalf("changed resolved layer %q", ch)
					}
				}
				previous = got
			}
		})
	}
}

func TestLegacyOrderRestoresPositionsOnly(t *testing.T) {
	doc := builtin(Compact)
	id := func(kind string) string { b, _ := one(Resolved{Blocks: doc.Blocks}, kind); return b.ID }
	original := Differences{Route: Override{Order: []string{id("annotations"), id("links")}, Changes: []Change{
		{ID: id("alerts"), After: id("description"), Settings: map[string]any{"limit": 9}},
		{ID: id("annotations"), After: id("links")},
	}}}
	saved, err := ApplyLegacy(doc, original, original, []LegacyChange{{orderField, []string{"alerts", "labels", "text", "fields"}, false}})
	if err != nil {
		t.Fatal(err)
	}
	saved = storedPositions(t, saved)
	edited := storedPositions(t, saved)
	editSetting(&edited.Route, id("alerts"), "limit", 7, false)
	edited.Route.Thread = map[string]any{"limit": 2}
	edited, err = ApplyLegacy(doc, saved, edited, nil)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := ApplyLegacy(doc, edited, edited, []LegacyChange{{Field: orderField, Reset: true}})
	if err != nil {
		t.Fatal(err)
	}
	editSetting(&original.Route, id("alerts"), "limit", 7, false)
	original.Route.Thread = map[string]any{"limit": 2}
	want, _ := original.Encode()
	got, _ := restored.Encode()
	if string(want) != string(got) {
		t.Fatalf("rolled back other edits: %s vs %s", want, got)
	}
	// A deliberate replacement of the layer must not revive its old pins.
	cleared, err := ApplyLegacy(doc, saved, Differences{}, []LegacyChange{{Field: orderField, Reset: true}})
	if raw, _ := cleared.Encode(); err != nil || raw != nil {
		t.Fatalf("explicit clear left %s: %v", raw, err)
	}
}

// CanProjectCompact models the former C-38 boundary for compatibility tests.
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

func TestProfileCompactCompatibility(t *testing.T) {
	doc := builtin(Compact)
	legacy := oldLayout()
	legacy.OwnLabels, legacy.OwnLayout = true, true
	legacy.Order = []string{"alerts", "labels", "text", "fields"}
	legacy.Fields, legacy.Limit = []string{"started_at", "label:pod", "firing_total"}, 12
	fields := []string{"severity", "route", "teams", "started_at", "firing_total", "label:pod", "label:node", "label:zone", "label:env", "label:owner"}
	// Routing validates the catalogue. This fixture accepts only the
	// three exact lists selected in the compatible cases below.
	canShowFields := func(names []string) bool {
		return slices.Equal(names, []string{"started_at"}) || slices.Equal(names, legacy.Fields) || slices.Equal(names, fields)
	}
	changes, err := ApplyLegacy(doc, Differences{}, Differences{}, legacy.Changes(Legacy{}, true, nil))
	if err != nil {
		t.Fatal(err)
	}
	for _, choice := range []Differences{{}, changes} {
		pins, err := Freeze(doc, choice, []string{"KR0000000000AA", "KR0000000000AB"})
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]Channel
		raw, _ := json.Marshal(pins)
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		for name, pin := range got {
			if !pin.CanProjectCompact(canShowFields) {
				t.Fatalf("%s: %s", name, raw)
			}
			if err := pin.ApplyPinned([]LegacyChange{{Field: orderField, Value: legacy.Order}}, nil); err != nil ||
				!pin.CanProjectCompact(canShowFields) || !slices.Equal(legacyOrder(Resolved{Blocks: pin.Blocks}), legacy.Order) {
				t.Fatalf("%s moved the pinned link line: %+v %v", name, pin.Blocks, err)
			}
		}
	}
	for _, edit := range []struct {
		kind, key string
		value     any
	}{
		{"heading", "show_number", false}, {"alerts", "show_resolved", false},
		{"alerts", "order", "oldest"}, {"labels", "aliases", map[string]string{"zone": "region"}},
		{"information", "fields", []string{"duration"}}, {"description", "differences", "per_alert"},
		{"links", "placement", "label"}, {"links", "placement", "shared"}, {"service", "enabled", false},
	} {
		c := Channel{Blocks: builtin(Compact).Blocks}
		b, _ := one(Resolved{Blocks: c.Blocks}, edit.kind)
		b.Settings[edit.key] = edit.value
		if c.CanProjectCompact(canShowFields) {
			t.Errorf("lost %s.%s", edit.kind, edit.key)
		}
	}
	c := Channel{Blocks: builtin(Compact).Blocks}
	c.Blocks[1], c.Blocks[2] = c.Blocks[2], c.Blocks[1]
	if c.CanProjectCompact(canShowFields) {
		t.Error("projected reversed text")
	}
	c = Channel{Blocks: builtin(Compact).Blocks}
	linkIndex := slices.IndexFunc(c.Blocks, func(b Block) bool { return b.Kind == "links" })
	for i := 1; i < linkIndex; i++ {
		moved := slices.Clone(c.Blocks)
		link := moved[linkIndex]
		moved = slices.Insert(slices.Delete(moved, linkIndex, linkIndex+1), i, link)
		if (Channel{Blocks: moved}).CanProjectCompact(canShowFields) {
			t.Errorf("moved Links from position %d to end", i)
		}
	}
	info, _ := one(Resolved{Blocks: c.Blocks}, "information")
	info.Settings["fields"] = fields
	if !c.CanProjectCompact(canShowFields) {
		t.Fatal("refused ten representable fields")
	}
	info.Settings["fields"] = append(fields, "label:cluster")
	if c.CanProjectCompact(canShowFields) {
		t.Fatal("replaced eleven fields with the preceding layout")
	}
	for _, kind := range []string{"custom_text", "labels"} {
		c := Channel{Blocks: builtin(Compact).Blocks}
		c.Blocks[5] = Block{ID: c.Blocks[5].ID, Kind: kind}
		if c.CanProjectCompact(canShowFields) {
			t.Errorf("lost %s", kind)
		}
	}
}

// The common layout ends with Links, but Telegram puts Links between
// Annotations and Alerts. Editing two unrelated positions in C-38 must
// have the same result on a pinned group and on the next new group.
func TestLegacyOrderPreservesChannelLinkPosition(t *testing.T) {
	for _, layer := range []Layer{ProfileCommon, ProfileChannel, RouteCommon, RouteChannel} {
		t.Run(string(layer), func(t *testing.T) {
			doc := builtin(Compact)
			links, _ := one(Resolved{Blocks: doc.Blocks}, "links")
			alerts, _ := one(Resolved{Blocks: doc.Blocks}, "alerts")
			notes, _ := one(Resolved{Blocks: doc.Blocks}, "annotations")
			before := Override{Changes: []Change{{ID: links.ID, Before: alerts.ID}}}
			var original Differences
			switch layer {
			case ProfileCommon:
				i := slices.IndexFunc(doc.Blocks, func(b Block) bool { return b.ID == alerts.ID })
				doc.Blocks[i], doc.Blocks[i+1] = doc.Blocks[i+1], doc.Blocks[i]
			case ProfileChannel:
				doc.ProfileChannels = map[string]Override{"telegram": before}
			case RouteCommon:
				original.Route = before
			case RouteChannel:
				original.Channels = map[string]Override{"telegram": before}
			}
			freeze := func(d Differences) map[string]Channel {
				t.Helper()
				got, err := Freeze(doc, d, []string{"KR0000000000AA"})
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			initial := freeze(original)
			for name, c := range initial {
				moved := layer == ProfileCommon || layer == RouteCommon || name == "telegram"
				if ids := middleIDs(Resolved{Blocks: c.Blocks}, nil, false); (slices.Index(ids, links.ID) < slices.Index(ids, alerts.ID)) != moved {
					t.Fatalf("initial %s: %v", name, ids)
				}
			}
			order := oldLayout().Order
			var visit func(int)
			visit = func(i int) {
				if i < len(order) {
					for j := i; j < len(order); j++ {
						order[i], order[j] = order[j], order[i]
						visit(i + 1)
						order[i], order[j] = order[j], order[i]
					}
					return
				}
				previous := original
				pins := []map[string]Channel{freeze(original)}
				for step, change := range []LegacyChange{
					{Field: orderField, Value: order},
					{Field: orderField, Value: order},
					{Field: orderField, Reset: true},
					{Field: orderField, Value: []string{"text", "fields", "alerts", "labels"}},
					{Field: orderField, Value: order},
					{Field: orderField, Reset: true},
				} {
					saved, err := ApplyLegacy(doc, previous, previous, []LegacyChange{change})
					if err != nil {
						t.Fatalf("%v step %d: %v", order, step, err)
					}
					previous = storedPositions(t, saved)
					if layer == ProfileChannel && slices.Contains(previous.Channels["telegram"].Order, notes.ID) {
						t.Errorf("%v step %d pinned the unrelated Annotations block", order, step)
					}
					fresh := freeze(previous)
					if change.Reset && !sameValue(initial, fresh) {
						t.Fatalf("%v step %d changed original order on reset", order, step)
					}
					for name, c := range fresh {
						r := Resolved{Blocks: c.Blocks}
						parts := legacyOrder(r)
						if !change.Reset && !slices.Equal(parts, change.Value.([]string)) {
							t.Fatalf("%v step %d %s: wrong layout %v", order, step, name, parts)
						}
						moved := layer == ProfileCommon || layer == RouteCommon || name == "telegram"
						anchored := layer == RouteCommon || layer == RouteChannel
						beforeAlerts := moved && (anchored || slices.Index(parts, "labels") < slices.Index(parts, "alerts"))
						ids := middleIDs(r, nil, false)
						if (slices.Index(ids, links.ID) < slices.Index(ids, alerts.ID)) != beforeAlerts || (c.LinkPosition != nil) != moved {
							t.Fatalf("%v step %d %s: Links before Alerts %t, got %v", order, step, name, beforeAlerts, ids)
						}
					}
					edits, err := ResolveLegacyEdits(fresh, []LegacyChange{change}, oldLayout(), nil)
					if err != nil {
						t.Fatal(err)
					}
					for group, pin := range pins {
						for name, c := range pin {
							c = storedChannel(t, c)
							if err := c.ApplyPinned(edits[name], nil); err != nil {
								t.Fatal(err)
							}
							if !sameValue(c, fresh[name]) {
								parts := func(ch Channel) []string {
									var out []string
									for _, b := range ch.Blocks {
										out = append(out, b.Kind)
									}
									return out
								}
								t.Fatalf("%v step %d group %d %s: pinned %v fresh %v", order, step, group, name, parts(c), parts(fresh[name]))
							}
							pin[name] = c
						}
					}
					if step == 0 || step == 3 {
						pins = append(pins, fresh)
					}
				}
			}
			visit(0)
		})
	}
}

func storedChannel(t *testing.T, c Channel) Channel {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Channel
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestLegacyOrderRetainsPrivateLinkPosition(t *testing.T) {
	doc := builtin(Compact)
	links, _ := one(Resolved{Blocks: doc.Blocks}, "links")
	alerts, _ := one(Resolved{Blocks: doc.Blocks}, "alerts")
	doc.ProfileChannels = map[string]Override{"telegram": {Changes: []Change{{ID: links.ID, Before: alerts.ID}}}}
	original, err := Freeze(doc, Differences{}, []string{"KR0000000000AA"})
	if err != nil {
		t.Fatal(err)
	}
	// Documents written before the optional binding still carry their
	// original order. Never use the current parent to bind these IDs.
	pin := original["telegram"]
	pin.LinkPosition = nil
	raw, err := json.Marshal(pin)
	if err != nil || strings.Contains(string(raw), "link_position") {
		t.Fatalf("old channel: %s %v", raw, err)
	}
	pin = storedChannel(t, pin)
	doc.ProfileChannels = nil
	links.Settings["enabled"] = false
	var previous Differences
	for _, change := range []LegacyChange{
		{Field: orderField, Value: []string{"text", "fields", "alerts", "labels"}},
		{Field: orderField, Reset: true},
	} {
		previous, err = ApplyLegacy(doc, previous, previous, []LegacyChange{change})
		if err != nil {
			t.Fatal(err)
		}
		current, err := Freeze(doc, previous, []string{"KR0000000000AB"})
		if err != nil || current["telegram"].LinkPosition != nil {
			t.Fatalf("unexpected Compact binding: %+v %v", current["telegram"], err)
		}
		edits, err := ResolveLegacyEdits(current, []LegacyChange{change}, oldLayout(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := pin.ApplyPinned(edits["telegram"], nil); err != nil {
			t.Fatal(err)
		}
		pin = storedChannel(t, pin)
	}
	if !sameValue(pin, original["telegram"]) {
		t.Fatalf("legacy reset adopted a later parent's settings or position: %+v", pin)
	}
}
