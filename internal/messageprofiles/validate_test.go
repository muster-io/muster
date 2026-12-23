// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestDraftFieldPointers(t *testing.T) {
	for _, tc := range []struct {
		pointer string
		edit    func(*Draft)
	}{
		{"/document/blocks", func(d *Draft) { d.Document.Blocks = nil }},
		{"/document/blocks/0/kind", func(d *Draft) { d.Document.Blocks[0].Kind = "labels" }},
		{"/document/blocks/0/settings/enabled", func(d *Draft) { d.Document.Blocks[0].Settings = map[string]any{"enabled": false} }},
		{"/document/blocks/0/settings/show_title", func(d *Draft) {
			d.Document.Blocks[0].Settings = map[string]any{"show_title": false, "show_number": false}
		}},
		{"/document/blocks/1/id", func(d *Draft) { d.Document.Blocks[1].ID = "MP0000000000AA" }},
		{"/document/blocks/2/id", func(d *Draft) { d.Document.Blocks[2].ID = strings.ToLower(labelsID) }},
		{"/document/blocks/2/kind", func(d *Draft) { d.Document.Blocks[2].Kind = "unknown" }},
		{"/document/blocks/2/kind", func(d *Draft) {
			d.Document.Blocks[1].Kind = "summary"
			d.Document.Blocks[1].Settings = nil
			d.Document.Blocks[2].Kind = "summary"
		}},
		{"/document/blocks/3/kind", func(d *Draft) { d.Document.Blocks[2].Kind = "service" }},
		{"/document/blocks/1/settings/a~1b~0c", func(d *Draft) { d.Document.Blocks[1].Settings["a/b~c"] = true }},
		{"/document/blocks/1/settings/labels", func(d *Draft) { d.Document.Blocks[1].Settings["labels"] = []any{true} }},
		{"/document/blocks/3/settings/limit", func(d *Draft) { d.Document.Blocks[3].Settings["limit"] = 0.5 }},
		{"/document/blocks/3/settings/limit", func(d *Draft) { d.Document.Blocks[3].Settings["limit"] = 21 }},
		{"/document/blocks/4/settings/rules/0", func(d *Draft) { d.Document.Blocks[4].Settings = map[string]any{"rules": []string{alertsID}} }},
		{"/route_override/order/0", func(d *Draft) { d.Route.Order = []string{buttonsID} }},
		{"/route_override/order/1", func(d *Draft) { d.Route.Order = []string{labelsID, labelsID} }},
		{"/route_override/changes/0/id", func(d *Draft) { d.Route.Changes = []Change{{ID: textID}} }},
		{"/route_override/changes/1/id", func(d *Draft) { d.Route.Changes = []Change{{ID: labelsID}, {ID: labelsID}} }},
		{"/route_override/changes/0/after", func(d *Draft) { d.Route.Changes = []Change{{ID: headingID, After: labelsID}} }},
		{"/route_override/changes/0/before", func(d *Draft) { d.Route.Changes = []Change{{ID: labelsID, Before: labelsID}} }},
		{"/route_override/changes/1/after", func(d *Draft) {
			d.Route.Changes = []Change{{ID: labelsID, After: notesID}, {ID: notesID, After: labelsID}}
		}},
		{"/route_override/changes/0/reset/0", func(d *Draft) { d.Route.Changes = []Change{{ID: labelsID, Reset: []string{"bogus"}}} }},
		{"/route_channels/slack/changes/0/settings/limit", func(d *Draft) {
			d.RouteChannels = map[string]Override{"slack": {Changes: []Change{{ID: alertsID, Settings: map[string]any{"limit": 21}}}}}
		}},
		{"/profile_channels/mail", func(d *Draft) { d.ProfileChannels = map[string]Override{"mail": {}} }},
		{"/route_override/thread/limit", func(d *Draft) { d.Route.Thread = map[string]any{"limit": 22} }},
	} {
		t.Run(tc.pointer, func(t *testing.T) {
			d := profileDraft()
			tc.edit(&d)
			_, err := Resolve(d, "telegram")
			var f *FieldError
			if !errors.As(err, &f) || f.Pointer != tc.pointer || !strings.Contains(err.Error(), tc.pointer) {
				t.Fatalf("want %s, got %v", tc.pointer, err)
			}
		})
	}
}

func TestDraftCombination(t *testing.T) {
	for key, bad := range map[string]any{"labels": "all_differences", "template": "first\nsecond", "annotations": []any{"note"}} {
		d := profileDraft()
		d.Document.Blocks[3].Settings["format"] = "a"
		d.Route.Changes = []Change{{ID: alertsID, Settings: map[string]any{key: bad}}}
		_, err := Resolve(d, "telegram")
		if err == nil || !strings.Contains(err.Error(), "/route_override/changes/0/settings/"+key) || !strings.Contains(err.Error(), "Use D") {
			t.Errorf("%s: %v", key, err)
		}
	}
	d := profileDraft()
	d.Document.Blocks[2] = Block{ID: notesID, Kind: "description", Settings: map[string]any{"differences": "per_alert"}}
	d.Document.Blocks[3].Settings["format"] = "a"
	if _, err := Resolve(d, "telegram"); err == nil || !strings.Contains(err.Error(), "/document/blocks/2/settings/differences") {
		t.Errorf("%v", err)
	}
	if _, err := Resolve(d, "email"); err == nil {
		t.Error("accepted unknown channel")
	}
}

func TestDraftRuleReferences(t *testing.T) {
	d := profileDraft()
	d.Document.Blocks[4].Settings = map[string]any{"rules": []any{"KR0000000000AB"}}
	d.RouteChannels = map[string]Override{"slack": {Changes: []Change{{ID: linksID, Settings: map[string]any{"rules": []any{"kr0000000000aa"}}}}}}
	resolveDraft(t, d)
	if ids := d.RuleIDs(); !slices.Equal(ids, []string{"KR0000000000AA", "KR0000000000AB"}) {
		t.Errorf("rules %v", ids)
	}
}

func TestDraftDuplicateAcrossChannels(t *testing.T) {
	d := profileDraft()
	o := Override{Blocks: []Block{{ID: textID, Kind: "custom_text"}}}
	d.ProfileChannels = map[string]Override{"slack": o, "telegram": o}
	_, err := Resolve(d, "bridge")
	var f *FieldError
	if !errors.As(err, &f) || f.Pointer != "/profile_channels/telegram/blocks/0/id" || f.Code != "duplicate" {
		t.Errorf("different occurrences shared an ID: %v", err)
	}
}
