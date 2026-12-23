// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"encoding/json"
	"errors"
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
