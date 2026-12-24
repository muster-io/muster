// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/templates"
)

func TestProfileTemplateContexts(t *testing.T) {
	s, f := writer()
	d := copyExample()
	d.Blocks[0].Settings = map[string]any{"template": "{{ .AlertGroup.Title }}"}
	d.Blocks[3].Settings["template"] = "{{ .Labels.pod }} {{ .AlertGroup.Number }}"
	d.AckTimeoutNotice = new("{{ .AlertGroup.URL }} {{ len .Alerts.Firing }}")
	d.Thread["template"] = "{{ .Labels.pod }}"
	d.ProfileChannels["telegram"].Blocks[0].Settings["template"] = "{{ .CommonAnnotations.summary }}"
	in := Creation{Input: Input{Name: new("Templates"), Document: &d}}
	p, err := s.Create(t.Context(), author, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		edit func(*Document)
	}{
		{"/document/blocks/0/settings/template", func(d *Document) { d.Blocks[0].Settings["template"] = "{{ .Labels.pod }}" }},
		{"/document/blocks/3/settings/template", func(d *Document) { d.Blocks[3].Settings["template"] = "{{ .Alerts.Firing }}" }},
		{"/document/ack_timeout_notice", func(d *Document) { d.AckTimeoutNotice = new("{{ index .Alerts 99 }}") }},
		{"/document/thread/template", func(d *Document) { d.Thread["template"] = "{{ .CommonLabels }}" }},
		{"/document/profile_channels/telegram/blocks/0/settings/template", func(d *Document) { d.ProfileChannels["telegram"].Blocks[0].Settings["template"] = "{{ .Labels }}" }},
		{"/document/profile_channels/telegram/changes/2/settings/template", func(d *Document) {
			o := d.ProfileChannels["telegram"]
			o.Changes = append(o.Changes, Change{ID: alertsID, Settings: map[string]any{"template": "{{ if eq .Labels.pod \"checkout-2\" }}{{ .Missing }}{{ end }}"}})
			d.ProfileChannels["telegram"] = o
		}},
		{"/document/profile_channels/telegram/thread/template", func(d *Document) { d.ProfileChannels["telegram"].Thread["template"] = "{{ missingFunction }}" }},
	} {
		current, err := s.Get(t.Context(), p.PublicID)
		if err != nil {
			t.Fatal(err)
		}
		tc.edit(&current.Document)
		_, err = s.Update(t.Context(), author, p.PublicID, &p.Version, Input{Document: &current.Document})
		var field *FieldError
		if !errors.As(err, &field) || field.Pointer != tc.path || field.Line == 0 {
			t.Errorf("want %s with position: %v", tc.path, err)
		}
	}
	if len(f.audits) != 1 {
		t.Fatal("invalid template left an audit entry")
	}
	bad := f.profiles[p.PublicID]
	d.AckTimeoutNotice = new("{{ env \"HOME\" }}")
	bad.Document, _ = json.Marshal(d)
	f.profiles[p.PublicID] = bad
	_, err = s.Create(t.Context(), author, Creation{Input: Input{Name: new("Independent")}, SourceID: p.PublicID})
	var field *FieldError
	if !errors.As(err, &field) || field.Code != templates.CodeUnknownFunction || len(f.profiles) != 1 || len(f.audits) != 1 {
		t.Fatalf("copied invalid template: %v", err)
	}
}

func TestProfileDisabledTemplate(t *testing.T) {
	s, _ := writer()
	d := profileDraft().Document
	d.Blocks[3].Settings = map[string]any{"enabled": false, "template": "{{ env }}"}
	d.Thread = map[string]any{"enabled": false}
	if err := s.validateDocument(Draft{Document: d}); err != nil {
		t.Fatal(err)
	}
	d.ProfileChannels = map[string]Override{"slack": {Changes: []Change{{ID: alertsID, Settings: map[string]any{"enabled": true}}}}}
	if err := s.validateDocument(Draft{Document: d}); err == nil {
		t.Fatal("accepted a broken template enabled by a channel")
	}
}

func TestProfileInlineDryRun(t *testing.T) {
	s, f := writer()
	ctx := t.Context()
	const multiline = "{{ if eq .Labels.pod \"checkout-2\" }}{{ println \"first\" }}second{{ end }}"
	makeDoc := func() Document {
		d := profileDraft().Document
		d.Blocks[3].Settings = map[string]any{"format": "d", "template": multiline}
		return d
	}
	saved, err := s.Create(ctx, author, Creation{Input: Input{Name: new("Allowed"), Document: new(makeDoc())}})
	if err != nil {
		t.Fatal(err)
	}
	oneLine := makeDoc()
	oneLine.Blocks[3].Settings = map[string]any{"format": "b", "labels": []string{"cluster", "pod"}, "template": "{{ .Labels.pod }}"}
	if err := s.validateDocument(Draft{Document: oneLine}); err != nil {
		t.Fatalf("B with multiple labels: %v", err)
	}
	check := func(path string, err error) {
		t.Helper()
		if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != path || !strings.Contains(f.Detail, "Use D") {
			t.Fatalf("want %s with D hint: %v", path, err)
		}
	}
	for _, tc := range []struct {
		path   string
		change func(*Document)
	}{
		{"/document/blocks/3/settings/template", func(d *Document) { d.Blocks[3].Settings["format"] = "a" }},
		{"/document/blocks/3/settings/template", func(d *Document) { d.Blocks[3].Settings["format"] = "b" }},
		{"/document/blocks/3/settings/template", func(d *Document) { delete(d.Blocks[3].Settings, "format") }},
		{"/document/blocks/3/settings/template", func(d *Document) {
			// The Thread inherits the template and the implicit B, but remains visible.
			d.Blocks[3].Settings = map[string]any{"enabled": false, "template": multiline}
		}},
		{"/document/thread/template", func(d *Document) {
			d.Blocks[3].Settings = map[string]any{"template": "{{/* first\nsecond */}}ok"}
			d.Thread = map[string]any{"template": multiline}
		}},
		{"/document/profile_channels/slack/thread/format", func(d *Document) {
			d.ProfileChannels = map[string]Override{"slack": {Thread: map[string]any{"format": "b"}}}
		}},
		{"/document/thread/format", func(d *Document) { d.Thread = map[string]any{"format": "a"} }},
		{"/document/profile_channels/telegram/changes/0/settings/format", func(d *Document) {
			d.ProfileChannels = map[string]Override{"telegram": {Changes: []Change{{ID: alertsID, Settings: map[string]any{"format": "a"}}}}}
		}},
		{"/document/profile_channels/bridge/thread/format", func(d *Document) {
			d.ProfileChannels = map[string]Override{"bridge": {Thread: map[string]any{"format": "a"}}}
		}},
		{"/document/thread/format", func(d *Document) {
			d.Thread = map[string]any{"format": "a"}
			d.ProfileChannels = map[string]Override{}
			for _, ch := range channels {
				d.ProfileChannels[ch] = Override{Thread: map[string]any{"format": "d"}}
			}
		}},
	} {
		doc := makeDoc()
		tc.change(&doc)
		in := Input{Name: new("Refused"), Document: &doc}
		_, err := s.Create(ctx, author, Creation{Input: in})
		check(tc.path, err)
		_, err = s.Update(ctx, author, saved.PublicID, &saved.Version, in)
		check(tc.path, err)
		// A template already stored by a previous writer is dry-run on copy.
		row := f.profiles[saved.PublicID]
		prior := row
		row.Document, _ = json.Marshal(doc)
		f.profiles[saved.PublicID] = row
		_, err = s.Create(ctx, author, Creation{Input: Input{Name: new("Copy")}, SourceID: saved.PublicID})
		check(tc.path, err)
		f.profiles[saved.PublicID] = prior
	}
	if len(f.profiles) != 1 || len(f.audits) != 1 {
		t.Fatal("multiline template was stored")
	}
}

func TestPinnedLineFormatDryRun(t *testing.T) {
	s, _ := writer()
	check := s.PinnedTemplates()
	const multiline = `{{"first\nsecond"}}`
	for _, format := range []string{"c", "d"} {
		settings := map[string]any{"format": format, "template": multiline}
		if err := check(settings, true); err != nil {
			t.Fatalf("multiline output in %s: %v", format, err)
		}
	}
	// The cached output must still be checked against each recipient's format.
	settings := map[string]any{"enabled": false, "template": multiline}
	channel := Channel{Blocks: []Block{{ID: alertsID, Kind: "alerts", Settings: settings}}}
	err := channel.ApplyPinned([]LegacyChange{{Field: alertsField, Value: true}}, check)
	if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != string(alertsField) || f.Code != "invalid_format" ||
		settings["enabled"] != false || settings["format"] != nil || strings.Contains(f.Detail, "first") {
		t.Fatalf("unexpected result enabling implicit B: %v", err)
	}
}

func TestRouteCommonTemplateDryRun(t *testing.T) {
	s, _ := writer()
	doc := profileDraft().Document
	for _, tc := range []struct {
		path   string
		common Override
	}{
		{"/route_override/changes/0/settings/template", Override{Changes: []Change{{ID: alertsID, Settings: map[string]any{"template": "{{ env }}"}}}}},
		{"/route_override/thread/template", Override{Thread: map[string]any{"template": "{{ env }}"}}},
		{"/route_override/blocks/0/settings/template", Override{Blocks: []Block{{ID: textID, Kind: "custom_text", Settings: map[string]any{"template": "{{ env }}"}}}}},
	} {
		d := Differences{Route: tc.common, Channels: map[string]Override{}}
		for _, ch := range channels {
			layer := Override{Thread: map[string]any{"template": "{{ .Labels.pod }}"}, Changes: []Change{{ID: alertsID, Settings: map[string]any{"template": "{{ .Labels.pod }}"}}}}
			if len(tc.common.Blocks) != 0 {
				layer.Changes = append(layer.Changes, Change{ID: textID, Settings: map[string]any{"template": "{{ .AlertGroup.Title }}"}})
			}
			d.Channels[ch] = layer
		}
		err := s.CheckRoute(t.Context(), nil, doc, d, d, false)
		if f, ok := errors.AsType[*FieldError](err); !ok || f.Code != templates.CodeUnknownFunction || f.Pointer != tc.path {
			t.Fatalf("expected %s, got %v", tc.path, err)
		}
	}
	// Keep other channels multiline so only Slack's A can reject this common edit.
	doc.Blocks[3].Settings["format"] = "d"
	doc.ProfileChannels = map[string]Override{"slack": {Changes: []Change{{ID: alertsID, Settings: map[string]any{"format": "a"}}}}}
	d := Differences{Route: Override{Changes: []Change{{ID: alertsID, Settings: map[string]any{"template": "{{ println .Labels.pod }}"}}}},
		Channels: map[string]Override{"slack": {Changes: []Change{{ID: alertsID, Settings: map[string]any{"template": "{{ .Labels.pod }}"}}}}}}
	err := s.CheckRoute(t.Context(), nil, doc, d, d, false)
	if f, ok := errors.AsType[*FieldError](err); !ok || f.Pointer != "/route_override/changes/0/settings/template" || !strings.Contains(f.Detail, "Use D") {
		t.Fatalf("expected format diagnostic: %v", err)
	}
}
