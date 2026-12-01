// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/messages"
)

// TestPreviewAttachment is C-38.FR-12 for Mattermost: the preview's attachment is the one an edit of the post carries,
// laid out by rootPost — Quiet, without a Mentions line — for the layout of C-38.AC-2: the four short `fields` in the
// layout's order, the Alert list above the key labels and no description; the footer of Muster's version with its
// icon; and the actions of the buttons as delivery lays them out, the action id each carries, with no callback and no
// callback secret. A message longer than the limit is shortened as delivery shortens it.
func TestPreviewAttachment(t *testing.T) {
	m := layoutRoot(t, acLayout())
	for i, b := range m.Buttons {
		m.Buttons[i].ActionID = messages.PreviewActionPrefix + b.Command
	}
	raw, err := PreviewAttachment(m, "v1.2.3", "http://localhost:8080/")
	if err != nil {
		t.Fatal(err)
	}
	want := rootPost(m, testLook(), nil).Props.Attachments[0]
	for i := range want.Actions {
		want.Actions[i].Integration.URL, want.Actions[i].Integration.Context.Secret = "", ""
	}
	wantRaw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(wantRaw) {
		t.Errorf("attachment\n%s\nwant\n%s", raw, wantRaw)
	}
	var got attachment
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range got.Fields {
		names = append(names, f.Title)
	}
	alerts, labels := strings.Index(got.Text, "pod: api-1"), strings.Index(got.Text, "system=kubernetes")
	if !slices.Equal(names, []string{"Severity", "Started", "Firing / total", "cluster"}) ||
		got.Title != "#1287 KubernetesContainerOOMKilled — Firing" || got.Footer != "Muster v1.2.3" ||
		got.FooterIcon != "http://localhost:8080/muster-mark-256.png" || alerts < 0 || labels < alerts ||
		strings.Contains(got.Text, "exceeded its limit") || len(got.Actions) == 0 ||
		got.Actions[0].Integration.Context.Action != messages.PreviewActionPrefix+"acknowledge" ||
		strings.Contains(string(raw), "secret") {
		t.Errorf("attachment %s", raw)
	}

	// The fit does not count the fields, which are the attachment's own: with ten long fields, a message ten
	// characters under the limit without them keeps its description, in the fit and in the attachment, though the
	// whole message laid out would have lost it; ten characters over and it goes from both.
	wide := m
	wide.Fields = nil
	for i := range 10 {
		wide.Fields = append(wide.Fields, messages.Label{Name: fmt.Sprint("f", i), Value: strings.Repeat("v", 200)})
	}
	wide.Description = ""
	base := PreviewFit(wide).Length
	for _, tc := range []struct {
		extra int
		cut   []string
	}{{-10, nil}, {10, []string{messages.CutDescription}}} {
		fits := wide
		fits.Description = strings.Repeat("d", LengthLimit-base-1+tc.extra)
		f := PreviewFit(fits)
		raw, err := PreviewAttachment(fits, "1.2.3", "http://localhost:8080")
		var att attachment
		if err != nil || json.Unmarshal(raw, &att) != nil {
			t.Fatal(err)
		}
		kept := strings.Contains(att.Text, "ddddd")
		if !slices.Equal(f.Cut, tc.cut) || f.Length > LengthLimit || len([]rune(att.Text)) > f.Length ||
			kept != (tc.cut == nil) || len(att.Fields) != 10 || f.Shortened != (tc.cut != nil) {
			t.Errorf("%+d: cut %v, length %d, description in the attachment %v", tc.extra, f.Cut, f.Length, kept)
		}
		if whole := messages.FitTo(fits, LengthLimit, messages.MarkupMarkdown); tc.cut == nil && len(whole.Cut) == 0 {
			t.Errorf("the whole message laid out fits too, %d characters: no boundary", whole.Length)
		}
	}

	long := m
	long.Summary = strings.Repeat("s", 2*LengthLimit)
	raw, err = PreviewAttachment(long, "1.2.3", "http://localhost:8080")
	if err != nil || json.Unmarshal(raw, &got) != nil || len([]rune(got.Text)) > LengthLimit ||
		strings.Contains(got.Text, "sss") || got.Footer != "Muster v1.2.3" {
		t.Errorf("long = %d characters, %v", len([]rune(got.Text)), err)
	}
}
