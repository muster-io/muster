// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/messageprofiles/dbgen"
)

type upgradeStore struct {
	Store
	got  dbgen.ReadProfileUpgradeParams
	fail error
}

func (s *upgradeStore) ReadProfileUpgrade(_ context.Context, p dbgen.ReadProfileUpgradeParams) (dbgen.ReadProfileUpgradeRow, error) {
	s.got = p
	return dbgen.ReadProfileUpgradeRow{Phase: "backfill", Total: 21, Missing: 11, DirtySources: 3, LegacyReplicas: 2, Draining: 1, LegacyLeases: 4}, s.fail
}

func (s *upgradeStore) ProfilesReady(_ context.Context, id int64) (bool, error) {
	return id == 21, s.fail
}

func TestUpgradeCounts(t *testing.T) {
	s := new(upgradeStore)
	svc := New(21, s)
	if ready, err := svc.Ready(t.Context()); !ready || err != nil {
		t.Fatalf("ready %v: %v", ready, err)
	}
	got, err := svc.UpgradeStatus(t.Context(), t0)
	if err != nil || got != (UpgradeStatus{"backfill", 21, 11, 3, 2, 1, 4}) ||
		s.got != (dbgen.ReadProfileUpgradeParams{OrgID: 21, RealNow: t0, LiveSince: t0.Add(-keyring.LiveExpiry)}) {
		t.Fatalf("status %+v, query %+v, error %v", got, s.got, err)
	}
	s.fail = errors.New("read")
	if ready, err := svc.Ready(t.Context()); ready || !errors.Is(err, s.fail) {
		t.Fatalf("unavailable %v: %v", ready, err)
	}
	if _, err := svc.UpgradeStatus(t.Context(), t0); !errors.Is(err, s.fail) {
		t.Fatal(err)
	}
}

func TestFreezeEffectiveChannels(t *testing.T) {
	d := profileDraft().Document
	d.Blocks[4].Settings = map[string]any{"rules": "all"}
	d.ProfileChannels = map[string]Override{"telegram": {Changes: []Change{{ID: alertsID, Settings: map[string]any{"limit": 5}}}}}
	ack := "{{ .AlertGroup.URL }}"
	d.AckTimeoutNotice = &ack
	a, b := "KR0000000000AA", "KR0000000000AB"
	diff := Differences{Route: Override{Changes: []Change{{ID: alertsID, Settings: map[string]any{"limit": 20}}}},
		Channels: map[string]Override{
			"telegram": {Changes: []Change{{ID: alertsID, Settings: map[string]any{"limit": 7}}, {ID: linksID, Settings: map[string]any{"rules": []any{b}}}}},
			"bridge":   {Thread: map[string]any{"limit": 4}},
		}}
	ruleIDs := []string{a, b}
	got, err := Freeze(d, diff, ruleIDs)
	if err != nil || len(got) != 4 {
		t.Fatalf("%+v %v", got, err)
	}
	ruleIDs[0] = "deleted"
	for _, ch := range channels {
		c := got[ch]
		root, thread, want := 20, 20, []string{a, b}
		switch ch {
		case "telegram":
			root, thread, want = 7, 7, []string{b}
		case "bridge":
			thread = 4
		}
		ids, _ := stringList(c.Blocks[4].Settings["rules"])
		if c.Blocks[3].ID != alertsID || c.Blocks[3].Settings["limit"] != root || c.Thread["limit"] != thread ||
			!slices.Equal(ids, want) || !reflect.DeepEqual(d.AckTimeoutNotice, c.AckTimeoutNotice) {
			t.Errorf("%s %+v", ch, c)
		}
	}
	if d.Blocks[4].Settings["rules"] != "all" {
		t.Fatal("mutated the profile")
	}
	if c, err := Freeze(d, Differences{}, nil); err != nil || !reflect.DeepEqual(c["slack"].Blocks[4].Settings["rules"], []string{}) {
		t.Fatalf("empty selection: %v %v", c, err)
	}
	if c, err := Freeze(Document{}, diff, nil); err == nil || c != nil {
		t.Fatal("returned a partial snapshot")
	}
}

func TestFreezeLegacyCompactLinks(t *testing.T) {
	compact := builtin(Compact)
	rules := []string{"KR0000000000AA"}
	layout := Legacy{Fields: []string{"severity", "started_at"}, Labels: []string{"pod"}, Limit: 3,
		Summary: true, Description: true, ShowLabels: true, Alerts: true}
	links, ok := one(Resolved{Blocks: compact.Blocks}, "links")
	if !ok || links.Settings["placement"] != "beside_alert" {
		t.Fatal("expected the original Compact Links")
	}
	// Every 0.2.5 permutation keeps the link line after the movable parts,
	// including when the line is hidden and when Text follows Alerts.
	order := []string{"fields", "labels", "alerts", "text"}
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
		layout.Order = order
		want := []string{"heading"}
		for _, part := range order {
			switch part {
			case "fields":
				want = append(want, "information")
			case "text":
				want = append(want, "summary", "description")
			default:
				want = append(want, part)
			}
		}
		want = append(want, "links", "service", "buttons")
		for _, show := range []bool{true, false} {
			layout.Links = show
			got, err := FreezeLegacy(compact, layout, rules)
			if err != nil {
				t.Fatalf("%v: %v", order, err)
			}
			for _, ch := range channels {
				var kinds []string
				for _, b := range got[ch].Blocks {
					if b.Kind == "annotations" && b.Settings["enabled"] == false {
						continue
					}
					kinds = append(kinds, b.Kind)
					if b.Kind == "links" && (b.ID != links.ID || b.Settings["enabled"] != show ||
						b.Settings["placement"] != "shared" || !reflect.DeepEqual(b.Settings["rules"], rules)) {
						t.Fatalf("%s %v: incorrect Links %+v", ch, order, b)
					}
				}
				if !slices.Equal(kinds, want) {
					t.Fatalf("%s %v: got %v, want %v", ch, order, kinds, want)
				}
			}
		}
	}
	visit(0)
	if links.Settings["placement"] != "beside_alert" || links.Settings["rules"] != "all" {
		t.Fatal("backfill modified Compact")
	}
	if _, err := FreezeLegacy(Document{}, layout, nil); err == nil {
		t.Fatal("accepted a missing Compact")
	}
}

func TestPinnedLegacyFields(t *testing.T) {
	current := builtin(Compact)
	r, _ := one(Resolved{Blocks: current.Blocks}, "alerts")
	current.ProfileChannels = map[string]Override{"slack": {Changes: []Change{{ID: r.ID, Settings: map[string]any{"limit": 7}}}}}
	parent, err := Freeze(current, Differences{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := Freeze(builtin(Compact), Differences{Channels: map[string]Override{"telegram": {Thread: map[string]any{"limit": 5}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	fallback := Legacy{Labels: []string{"team"}, Order: []string{"fields", "text", "labels", "alerts"}}
	change := Legacy{OwnLabels: true, Labels: []string{}, OwnLayout: true, Fields: []string{"started_at"}, Summary: true,
		ShowLabels: true, Alerts: true, Links: true, Order: []string{"alerts", "labels", "text", "fields"}, Limit: 3}
	edits, err := ResolveLegacyEdits(parent, change.Changes(Legacy{}, true, nil), fallback, nil)
	if err != nil {
		t.Fatal(err)
	}
	resets, err := ResolveLegacyEdits(parent, []LegacyChange{{Field: limitField, Reset: true}, {Field: labelsField, Reset: true}, {Field: orderField, Reset: true}}, fallback, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range channels {
		c := pinned[ch]
		var projected Legacy
		projected.ApplyValues(edits[ch])
		if !slices.Equal(projected.Order, change.Order) || projected.Limit != 3 || !projected.Summary || projected.Description || !projected.Links || !projected.Alerts || !projected.ShowLabels || !slices.Equal(projected.Fields, change.Fields) {
			t.Fatalf("projection: %+v", projected)
		}
		if err := c.ApplyPinned(edits[ch], nil); err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(c.Blocks, func(b Block) bool { return b.Kind == "summary" })
		if c.Blocks[1].Kind != "alerts" || c.Blocks[i+1].Kind != "description" || c.LegacyLabels(fallback.Labels) == nil || len(c.LegacyLabels(fallback.Labels)) != 0 {
			t.Fatalf("%s: %+v", ch, c)
		}
		if ch == "telegram" && c.Thread["limit"] != 5 || ch != "telegram" && c.Thread["limit"] != 3 {
			t.Fatalf("%s thread %+v", ch, c)
		}
		newParent, _ := one(Resolved{Blocks: parent[ch].Blocks}, "alerts")
		newParent.Settings["limit"] = 12
		if err := c.ApplyPinned(resets[ch], nil); err != nil {
			t.Fatal(err)
		}
		projected.ApplyValues(resets[ch])
		want := 5
		if ch == "slack" {
			want = 7
		}
		a, _ := one(Resolved{Blocks: c.Blocks}, "alerts")
		if projected.Limit != want || a.Settings["limit"] != want || c.Thread["limit"] != want || !slices.Equal(projected.Labels, fallback.Labels) || !slices.Equal(c.LegacyLabels([]string{"new_team"}), []string{"new_team"}) {
			t.Fatalf("%s reset bound to the wrong value: %+v %+v", ch, projected, c)
		}
	}
}

func TestPinnedLegacyAmbiguity(t *testing.T) {
	order := []string{"alerts", "text", "labels", "fields"}
	for _, duplicate := range []bool{false, true} {
		pinned, err := Freeze(builtin(Detailed), Differences{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		c := pinned["bridge"]
		if duplicate {
			for _, b := range c.Blocks {
				if b.Kind == "labels" {
					b.Settings["enabled"] = false
				}
			}
		} else {
			c.Blocks = slices.DeleteFunc(c.Blocks, func(b Block) bool { return b.Kind == "labels" })
		}
		pinned["bridge"] = c
		for _, change := range []LegacyChange{{Field: labelsField, Value: []string{}}, {Field: showLabelsField, Value: false}, {Field: orderField, Value: order}} {
			_, err := ResolveLegacyEdits(pinned, []LegacyChange{change}, Legacy{Order: order}, nil)
			for _, got := range []error{err, c.ApplyPinned([]LegacyChange{change}, nil)} {
				f, ok := errors.AsType[*FieldError](got)
				if !ok || f.Pointer != string(change.Field) || f.Code != "ambiguous_message_profile_field" {
					t.Fatalf("duplicate=%v %s: %v", duplicate, change.Field, got)
				}
			}
		}
		if err := c.ApplyPinned([]LegacyChange{{Field: limitField, Value: 3}}, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPinnedLegacyCombination(t *testing.T) {
	doc := builtin(Compact)
	desc := doc.Blocks[2].Settings
	desc["enabled"], desc["differences"] = false, "per_alert"
	pinned, err := Freeze(doc, Differences{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	desc["differences"] = "first"
	current, err := Freeze(doc, Differences{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	edits, err := ResolveLegacyEdits(current, []LegacyChange{{Field: limitField, Value: 2}, {Field: descriptionField, Value: true}}, Legacy{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range channels {
		c := pinned[ch]
		f, ok := errors.AsType[*FieldError](c.ApplyPinned(edits[ch], nil))
		if !ok || f.Pointer != string(descriptionField) || f.Code != "invalid_format" || f.Detail != "The resulting presentation is invalid. Use the Message profile editor." {
			t.Fatalf("%s: %v", ch, f)
		}
		// Disabling Alerts in the same request makes the final combination valid.
		if err := c.ApplyPinned(append(edits[ch], LegacyChange{Field: alertsField, Value: false}), nil); err != nil {
			t.Fatal(err)
		}
		f, ok = errors.AsType[*FieldError](c.ApplyPinned([]LegacyChange{{Field: alertsField, Value: true, Reset: true}}, nil))
		if !ok || f.Pointer != string(alertsField) {
			t.Fatalf("reset %s: %v", ch, f)
		}
	}
}

func TestPinnedTemplatesOnEnable(t *testing.T) {
	check := profileWriter(7, nil).PinnedTemplates()
	for _, field := range []LegacyField{summaryField, descriptionField, alertsField} {
		kind := slots[field].kind
		for _, tc := range []struct {
			src, format string
			valid       bool
		}{
			{"{{ .AlertGroup.Title }}", "a", true},
			{"{{ index .Alerts 99 }}", "a", false},
			{"{{ .CommonLabels }}", "a", kind != "alerts"},
			{"{{ .Labels.pod }}", "a", kind == "alerts"},
			{`{{ printf "a\nb" }}`, "d", true},
			{`{{ printf "a\nb" }}`, "b", kind != "alerts"},
		} {
			settings := map[string]any{"enabled": false, "template": tc.src}
			if kind == "alerts" {
				settings["format"] = tc.format
			}
			c := Channel{Blocks: []Block{{ID: "MB0000000000AA", Kind: kind, Settings: settings}}}
			changes := []LegacyChange{{Field: field, Value: true, Reset: true}}
			err := c.ApplyPinned(changes, check)
			if tc.valid {
				if err != nil {
					t.Fatalf("%s %q: %v", kind, tc.src, err)
				}
				continue
			}
			f, ok := errors.AsType[*FieldError](err)
			if !ok || f.Pointer != string(field) || f.Code != "invalid_format" || f.Line != 0 || f.Column != 0 || f.Detail != "The resulting presentation is invalid. Use the Message profile editor." {
				t.Fatalf("%s %q: private diagnostic or accepted invalid template: %v", kind, tc.src, err)
			}
		}
	}
}

func TestProfileReadableChannels(t *testing.T) {
	for _, key := range []string{Compact, Detailed, "legacy"} {
		var frozen map[string]Channel
		var err error
		if key == "legacy" {
			frozen, err = FreezeLegacy(builtin(Compact), Legacy{Limit: 3, Order: []string{"fields", "labels", "alerts", "text"}, Labels: []string{"pod"}, Fields: []string{"severity"}, Alerts: true}, nil)
		} else {
			frozen, err = Freeze(builtin(key), Differences{}, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(frozen)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]Channel
		if err := json.Unmarshal(raw, &got); err != nil || !ReadableChannels(got) {
			t.Fatalf("unreadable %s: %v %s", key, err, raw)
		}
		got["mattermost"].Blocks[1].ID = got["mattermost"].Blocks[0].ID
		if ReadableChannels(got) {
			t.Fatalf("duplicate occurrence in %s", key)
		}
		delete(got, "mattermost")
		if ReadableChannels(got) {
			t.Fatalf("missing channel in %s", key)
		}
	}
}
