// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"encoding/json"
	"errors"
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
	if len(d.Legacy) != 9 || !sameValue(Project(d.draft(doc), after, true), after) {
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
		projected := Project(mid.draft(doc), before, true)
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
		before := Project(d.draft(doc), oldLayout(), false)
		after := before
		after.Limit, after.OwnLayout = 3, true
		updated, err := ApplyLegacy(doc, d, d, after.Changes(before, false, d.Legacy))
		if err != nil || len(updated.Legacy) != 1 {
			t.Fatalf("%s blocked valid edit: %v", where, err)
		}
		if got, _ := json.Marshal(d); string(initial) != string(got) {
			t.Fatal("changed input")
		}
		if p := Project(updated.draft(doc), before, false); p.Limit != 3 {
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
