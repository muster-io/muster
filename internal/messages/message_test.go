// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/muster-io/muster/internal/messageprofiles"
)

func TestLegacyDesiredStateRoundTrip(t *testing.T) {
	old := []byte(`{"kind":"root","language":"en","time_zone":"UTC","colour":"firing","heading":{"number":8,"title":"DiskFull","url":"https://example.org/8"},"status_word":"Firing","summary":"Low disk space","buttons":[],"order":["fields","text","labels","alerts"]}`)
	var m Message
	if err := json.Unmarshal(old, &m); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(m)
	if err != nil || !bytes.Equal(old, encoded) || sha256.Sum256(old) != sha256.Sum256(encoded) || m.Blocks != nil || m.StatusStyles != nil {
		t.Fatalf("old payload changed: %s, %v", encoded, err)
	}
}

func TestProfileDesiredStateRoundTrip(t *testing.T) {
	palette := messageprofiles.Styles{
		Firing:       messageprofiles.StatusStyle{Emoji: "🟣", Color: "#010101"},
		Resolved:     messageprofiles.StatusStyle{Emoji: "🟢", Color: "#020202"},
		Snoozed:      messageprofiles.StatusStyle{Emoji: "⚪", Color: "#030303"},
		Acknowledged: messageprofiles.StatusStyle{Emoji: "🟠", Color: "#040404"},
		Storm:        messageprofiles.StatusStyle{Emoji: "⛈", Color: "#050505"},
	}
	g := source("firing", 2)
	g.Alerts[0].AlertID, g.Alerts[0].IntegrationID, g.Alerts[0].Episode = 11, "NT0000000000AB", 2
	g.Alerts[1].AlertID, g.Alerts[1].IntegrationID, g.Alerts[1].Episode = 12, "NT0000000000AC", 1
	g.Alerts[0].Annotations = map[string]string{"reason": "one"}
	g.Alerts[1].Annotations = map[string]string{"reason": "two"}
	f := &fakeQueries{group: g}
	f.styles, _ = json.Marshal(palette)
	r := withFake(t, f)
	req := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML}, Blocks: []messageprofiles.Block{
		{ID: "MB0000000000AB", Kind: "heading"},
		{ID: "MB0000000000AD", Kind: "labels", Settings: map[string]any{"source": "group"}},
		{ID: "MB0000000000AC", Kind: "labels", Settings: map[string]any{"source": "common"}},
		{ID: "MB0000000000AE", Kind: "custom_text", Settings: map[string]any{"template": "private template {{ index .Alerts 99 }}"}},
		{ID: "MB0000000000AF", Kind: "annotations"},
	}}
	p, err := r.PreviewProfile(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p.Message)
	if err != nil {
		t.Fatal(err)
	}
	var restored Message
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored, p.Message) || restored.StatusStyles == nil || *restored.StatusStyles != palette ||
		len(restored.Blocks) != 4 || restored.Blocks[1].ID != "MB0000000000AD" || restored.Blocks[2].ID != "MB0000000000AC" ||
		len(restored.Blocks[3].Rows) != 2 || restored.Blocks[3].Rows[0].AlertID != 11 || restored.Blocks[3].Rows[0].Episode != 2 ||
		restored.Blocks[1].Kind != "labels" || restored.Blocks[2].Kind != "labels" || restored.profileEmoji() != "🟣" ||
		p.Sections[3].Diagnostic == "" || bytes.Contains(raw, []byte("template_execution_failed")) || bytes.Contains(raw, []byte("private template")) {
		t.Fatalf("profile payload %s", raw)
	}
	for kind, style := range map[string]messageprofiles.StatusStyle{ColourSnoozed: palette.Snoozed, ColourAcknowledged: palette.Acknowledged, ColourResolved: palette.Resolved, ColourStorm: palette.Storm} {
		restored.Colour = kind
		if restored.profileEmoji() != style.Emoji {
			t.Errorf("wrong %s emoji", kind)
		}
	}
}
