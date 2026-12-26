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
		{"/document/blocks/0/settings/priority", func(d *Draft) { d.Document.Blocks[0].Settings = map[string]any{"priority": "low"} }},
		{"/document/blocks/1/settings/priority", func(d *Draft) { d.Document.Blocks[1].Settings["priority"] = "urgent" }},
		{"/document/blocks/4/settings/priority", func(d *Draft) { d.Document.Blocks[4].Settings = map[string]any{"priority": "normal"} }},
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
		{"/document/blocks/1/settings/aliases", func(d *Draft) { d.Document.Blocks[1].Settings["aliases"] = []any{"host"} }},
		{"/document/blocks/1/settings/aliases/a~1b~0c", func(d *Draft) {
			d.Document.Blocks[1].Settings["aliases"] = map[string]any{"a/b~c": "  "}
		}},
		{"/document/blocks/2/settings/aliases/key", func(d *Draft) {
			d.Document.Blocks[2].Settings = map[string]any{"aliases": map[string]any{"key": "a\x00b"}}
		}},
		{"/route_override/changes/0/settings/repeat", func(d *Draft) {
			d.Route.Changes = []Change{{ID: labelsID, Settings: map[string]any{"repeat": "true"}}}
		}},
		{"/document/blocks/3/settings/inherit_exclusions", func(d *Draft) { d.Document.Blocks[3].Settings["inherit_exclusions"] = 0 }},
		{"/document/blocks/3/settings/limit", func(d *Draft) { d.Document.Blocks[3].Settings["limit"] = 0.5 }},
		{"/document/blocks/3/settings/limit", func(d *Draft) { d.Document.Blocks[3].Settings["limit"] = 21 }},
		{"/document/blocks/4/settings/rules/0", func(d *Draft) { d.Document.Blocks[4].Settings = map[string]any{"rules": []string{alertsID}} }},
		{"/document/blocks/1/settings/source", func(d *Draft) { d.Document.Blocks[1].Settings["source"] = "bogus" }},
		{"/document/blocks/1/settings/distinct_values", func(d *Draft) { d.Document.Blocks[1].Settings["distinct_values"] = "bogus" }},
		{"/document/blocks/3/settings/single", func(d *Draft) { d.Document.Blocks[3].Settings["single"] = "bogus" }},
		{"/document/blocks/3/settings/order", func(d *Draft) { d.Document.Blocks[3].Settings["order"] = "bogus" }},
		{"/document/blocks/4/settings/placement", func(d *Draft) { d.Document.Blocks[4].Settings = map[string]any{"placement": "bogus"} }},
		{"/document/thread/resolved_order", func(d *Draft) { d.Document.Thread = map[string]any{"resolved_order": "bogus"} }},
		{"/document/profile_channels/slack/changes/0/settings/resolved_style", func(d *Draft) {
			d.Document.ProfileChannels = map[string]Override{"slack": {Changes: []Change{{ID: alertsID, Settings: map[string]any{"resolved_style": "bogus"}}}}}
		}},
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

func TestCustomTextFormats(t *testing.T) {
	d := profileDraft()
	settings := map[string]any{"text": "custom"}
	d.Document.Blocks[2] = Block{ID: notesID, Kind: "custom_text", Settings: settings}
	for _, format := range []string{"plain", "markdown", "html", "commonmark", "mrkdwn"} {
		settings["format"] = format
		if _, err := Resolve(d, "telegram"); err != nil {
			t.Errorf("%s: %v", format, err)
		}
	}
	settings["format"] = "markdow"
	_, err := Resolve(d, "telegram")
	var field *FieldError
	if !errors.As(err, &field) || field.Pointer != "/document/blocks/2/settings/format" {
		t.Fatalf("unsupported format: %v", err)
	}
}

func TestStoredCustomTextFormats(t *testing.T) {
	d := profileDraft()
	settings := map[string]any{"text": "custom", "format": "markdow", "enabled": false}
	d.Document.Blocks[2] = Block{ID: notesID, Kind: "custom_text", Settings: settings}
	d.RouteChannels = map[string]Override{"slack": {Changes: []Change{{ID: notesID, Settings: map[string]any{"format": "mrkdwnn", "enabled": true}}}}}
	frozen, err := Freeze(d.Document, Differences{Channels: d.RouteChannels}, nil)
	if err != nil || !ReadableChannels(frozen) {
		t.Fatalf("stored formats broke delivery: %v", err)
	}
	for ch, want := range map[string]string{"slack": "mrkdwnn", "telegram": "markdow"} {
		if got := frozen[ch].Blocks[2].Settings["format"]; got != want {
			t.Fatalf("%s: format changed to %v", ch, got)
		}
	}
	settings["format"] = "plain"
	if _, err := Resolve(d, "telegram"); err == nil || !strings.Contains(err.Error(), "/route_channels/slack/changes/0/settings/format") {
		t.Fatalf("accepted bad Route override: %v", err)
	}
	for _, bad := range []any{"", 42, "bad\x00format"} {
		frozen["slack"].Blocks[2].Settings["format"] = bad
		if ReadableChannels(frozen) {
			t.Fatalf("invalid stored format accepted: %v", bad)
		}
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

func TestEffectiveThreadFormat(t *testing.T) {
	for key, bad := range map[string]any{"labels": []any{"pod", "node"}, "annotations": []any{"region"}, "template": "first\nsecond"} {
		t.Run(key, func(t *testing.T) {
			d := Draft{Document: builtin(Compact)}
			thread := map[string]any{key: bad}
			d.RouteChannels = map[string]Override{"telegram": {Thread: thread}}
			for _, ch := range []string{"telegram", "bridge"} {
				_, err := Resolve(d, ch)
				var f *FieldError
				if !errors.As(err, &f) || f.Pointer != "/route_channels/telegram/thread/"+key || !strings.Contains(f.Detail, "Use D") {
					t.Fatalf("in %s: %v", ch, err)
				}
			}
			thread["format"] = "d"
			resolveDraft(t, d)
			d.RouteChannels["telegram"] = Override{Thread: thread, ResetThread: []string{"format"}}
			if _, err := Resolve(d, "slack"); err == nil {
				t.Fatal("reset lost inherited format A")
			}
			d.RouteChannels = nil
			d.Thread = map[string]any{key: bad, "format": "d"}
			d.Route = Override{Thread: map[string]any{"format": "a"}}
			if _, err := Resolve(d, "telegram"); err == nil || !strings.Contains(err.Error(), "/route_override/thread/format") {
				t.Fatalf("changing only the format: %v", err)
			}
		})
	}
}

func TestDraftFormatChangePointsToOverride(t *testing.T) {
	d := Draft{Document: builtin(Detailed)}
	var alerts string
	for _, b := range d.Document.Blocks {
		if b.Kind == "alerts" {
			alerts = b.ID
		}
	}
	edit := Override{Changes: []Change{{ID: alerts, Settings: map[string]any{"format": "a"}}}}
	d.Route = edit
	check := func(path string) {
		t.Helper()
		_, err := Resolve(d, "mattermost")
		var f *FieldError
		if !errors.As(err, &f) || f.Pointer != path+"/changes/0/settings/format" || !strings.Contains(f.Detail, "Use D") {
			t.Errorf("want edit in %s, got %v", path, err)
		}
	}
	check("/route_override")
	d.Route = Override{}
	d.RouteChannels = map[string]Override{"telegram": edit}
	check("/route_channels/telegram")
	d.RouteChannels = nil
	d.ProfileChannels = map[string]Override{"slack": edit}
	check("/profile_channels/slack")
}

func TestDraftCanonicalRuleIDs(t *testing.T) {
	for _, input := range []any{[]any{"kr0000000000aa"}, []string{"kr0000000000aa"}} {
		d := profileDraft()
		d.Document.Blocks[4].Settings = map[string]any{"rules": input}
		got := resolveDraft(t, d)
		ids, ok := stringList(got.Blocks[4].Settings["rules"])
		original, _ := stringList(input)
		if !ok || !slices.Equal(ids, []string{"KR0000000000AA"}) || original[0] != "kr0000000000aa" {
			t.Errorf("ids %v, input %v", ids, original)
		}
	}
}

func TestProfileAlertSelectionMatrix(t *testing.T) {
	for _, format := range []string{"a", "b", "c", "d"} {
		for _, tc := range []struct {
			labels any
			inline bool
		}{{"distinguishing", true}, {"all_differences", false}, {[]any{"node"}, true}, {[]any{"node", "pod"}, false}, {"all", false}, {"selected", false}} {
			d := profileDraft()
			d.Document.Blocks[3].Settings = map[string]any{"format": format, "labels": tc.labels, "label_priority": []any{"pod", "node"}}
			_, err := Resolve(d, "telegram")
			if format == "a" && !tc.inline {
				if err == nil || !strings.Contains(err.Error(), "Use D") {
					t.Errorf("%s/%v accepted: %v", format, tc.labels, err)
				}
			} else if err != nil {
				t.Errorf("%s/%v: %v", format, tc.labels, err)
			}
		}
	}
	for _, tc := range []struct {
		s     map[string]any
		field string
	}{
		{map[string]any{"order": "label"}, "order"},
		{map[string]any{"order": "label", "order_label": " "}, "order_label"},
		{map[string]any{"resolved_order": "label"}, "resolved_order"},
		{map[string]any{"resolved_order": "label", "resolved_order_label": false}, "resolved_order_label"},
		{map[string]any{"label_priority": []any{"pod", "pod"}}, "label_priority/1"},
		{map[string]any{"format": "a", "single": "all"}, "single"},
		{map[string]any{"format": "a", "labels": "selected", "label_priority": []string{"node", "pod"}}, "label_priority"},
	} {
		d := profileDraft()
		d.RouteChannels = map[string]Override{"slack": {Changes: []Change{{ID: alertsID, Settings: tc.s}}}}
		_, err := Resolve(d, "telegram")
		var field *FieldError
		if !errors.As(err, &field) || field.Pointer != "/route_channels/slack/changes/0/settings/"+tc.field {
			t.Errorf("%v: %v", tc, err)
		}
	}
	d := profileDraft()
	d.Document.Blocks[3].Settings = map[string]any{"format": "a", "labels": "selected", "label_priority": []any{"pod"}, "order_label": "pod"}
	d.Thread = map[string]any{"order": "label", "resolved_order": "label", "resolved_order_label": "node"}
	if got := resolveDraft(t, d); got.Thread["order_label"] != "pod" || got.Thread["resolved_order_label"] != "node" {
		t.Errorf("Thread: %+v", got.Thread)
	}
	delete(d.Thread, "resolved_order_label")
	if _, err := Resolve(d, "telegram"); err == nil || !strings.Contains(err.Error(), "/thread/resolved_order") {
		t.Errorf("Thread missing sort key: %v", err)
	}
}

func TestProfileFieldControls(t *testing.T) {
	d := profileDraft()
	info := map[string]any{"fields": []any{"started_at", "resolved_at", "duration", "label:zone", "route", "severity", "teams", "firing_total"},
		"captions": map[string]any{"started_at": "Start"}, "icons": map[string]any{"duration": "⏱"}}
	d.Document.Blocks[1] = Block{ID: labelsID, Kind: "information", Settings: info}
	d.Document.Blocks[2] = Block{ID: notesID, Kind: "information", Settings: map[string]any{"fields": []any{}}}
	service := map[string]any{"fields": []any{"owner", "acknowledgement", "snooze", "resolution", "reopen", "escalation", "maintenance"}, "show_time": false}
	d.Document.Blocks[5].Settings = service
	resolveDraft(t, d)
	for _, tc := range []struct {
		id, key string
		value   any
		field   string
	}{
		{labelsID, "fields", []any{"severity", "label:"}, "fields/1"},
		{labelsID, "icons", map[string]any{"not/a/field": "x"}, "icons/not~1a~1field"},
		{labelsID, "captions", map[string]any{"duration": false}, "captions/duration"},
		{serviceID, "fields", []any{"made_up"}, "fields/0"},
		{serviceID, "show_time", "no", "show_time"},
		{buttonsID, "items", []any{}, "items"},
	} {
		d.Route.Changes = []Change{{ID: tc.id, Settings: map[string]any{tc.key: tc.value}}}
		_, err := Resolve(d, "telegram")
		var problem *FieldError
		if !errors.As(err, &problem) || problem.Pointer != "/route_override/changes/0/settings/"+tc.field {
			t.Errorf("%s: %v", tc.field, err)
		}
	}
}

func TestProfilePrioritySettings(t *testing.T) {
	for _, priority := range []string{"low", "normal", "high"} {
		d := profileDraft()
		d.Document.Blocks[1].Settings["priority"] = priority
		d.Route = Override{Changes: []Change{{ID: alertsID, Settings: map[string]any{"priority": priority}}}}
		got := resolveDraft(t, d)
		if got.Blocks[1].Settings["priority"] != priority || got.Blocks[3].Settings["priority"] != priority {
			t.Fatalf("lost priority %s", priority)
		}
	}
}
