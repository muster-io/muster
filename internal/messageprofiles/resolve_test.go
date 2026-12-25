// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"reflect"
	"slices"
	"testing"
)

const (
	headingID = "MB0000000000AA"
	labelsID  = "MB0000000000AB"
	notesID   = "MB0000000000AC"
	alertsID  = "MB0000000000AD"
	linksID   = "MB0000000000AE"
	textID    = "MB0000000000AF"
	serviceID = "MB0000000000AG"
	buttonsID = "MB0000000000AH"
)

func profileDraft() Draft {
	return Draft{Document: Document{Blocks: []Block{
		{ID: headingID, Kind: "heading"},
		{ID: labelsID, Kind: "labels", Settings: map[string]any{"labels": []any{"host"}}},
		{ID: notesID, Kind: "annotations"},
		{ID: alertsID, Kind: "alerts", Settings: map[string]any{"limit": 10, "show_resolved": true}},
		{ID: linksID, Kind: "links"},
		{ID: serviceID, Kind: "service"},
		{ID: buttonsID, Kind: "buttons"},
	}}}
}

func resolveDraft(t *testing.T, d Draft) Resolved {
	t.Helper()
	r, err := Resolve(d, "telegram")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFourLayers(t *testing.T) {
	d := profileDraft()
	d.Thread = map[string]any{"limit": 10}
	limit := func(n int) Override {
		return Override{Changes: []Change{{ID: alertsID, Settings: map[string]any{"limit": n}}}, Thread: map[string]any{"limit": n}}
	}
	check := func(want int, layer Layer) {
		t.Helper()
		r := resolveDraft(t, d)
		if r.Blocks[3].Settings["limit"] != want || r.Sources[alertsID].Settings["limit"] != layer ||
			r.Thread["limit"] != want || r.ThreadSources["limit"] != layer {
			t.Fatalf("want %d from %s, got %+v, %+v, %v, %v", want, layer, r.Blocks[3], r.Sources[alertsID], r.Thread, r.ThreadSources)
		}
	}
	check(10, ProfileCommon)
	d.ProfileChannels = map[string]Override{"telegram": limit(5)}
	check(5, ProfileChannel)
	d.Route = limit(20)
	check(20, RouteCommon)
	d.RouteChannels = map[string]Override{"telegram": limit(7)}
	check(7, RouteChannel)
	reset := limit(7)
	reset.Changes[0].Reset = []string{"limit"}
	reset.ResetThread = []string{"limit"}
	d.RouteChannels["telegram"] = reset
	check(20, RouteCommon)
	d.Route = reset
	check(5, ProfileChannel)
	d.Route = limit(5)
	check(5, RouteCommon)
	d.Route.Changes[0].Settings["show_resolved"] = false
	d.Route.Changes = append(d.Route.Changes, Change{ID: labelsID, Settings: map[string]any{"enabled": false, "labels": []any{}}})
	r := resolveDraft(t, d)
	if r.Blocks[3].Settings["show_resolved"] != false || r.Blocks[1].Settings["enabled"] != false ||
		!reflect.DeepEqual(r.Blocks[1].Settings["labels"], []any{}) || r.Sources[labelsID].Settings["labels"] != RouteCommon {
		t.Fatalf("lost explicit settings: %+v", r)
	}
	if !reflect.DeepEqual(d.Document, profileDraft().Document) {
		t.Fatal("preview changed the draft")
	}
}

func TestParentInsertion(t *testing.T) {
	for _, tc := range []struct {
		name        string
		order, want []string
	}{
		{"reversed", []string{alertsID, labelsID, textID, linksID}, []string{alertsID, labelsID, notesID, textID, linksID}},
		{"successor", []string{textID, alertsID, linksID}, []string{textID, labelsID, notesID, alertsID, linksID}},
		{"predecessor", []string{labelsID, textID}, []string{labelsID, notesID, alertsID, linksID, textID}},
		{"neither", []string{textID}, []string{textID, labelsID, notesID, alertsID, linksID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := profileDraft()
			d.Route = Override{Blocks: []Block{{ID: textID, Kind: "custom_text"}}, Order: tc.order,
				Changes: []Change{{ID: labelsID, Settings: map[string]any{"caption": "Hosts"}}}}
			r := resolveDraft(t, d)
			var ids []string
			for _, b := range r.Blocks {
				ids = append(ids, b.ID)
				if b.ID == labelsID && b.Settings["caption"] != "Hosts" {
					t.Error("lost local caption")
				}
			}
			want := append([]string{headingID}, tc.want...)
			want = append(want, serviceID, buttonsID)
			if !slices.Equal(ids, want) || r.Sources[notesID].Position != ProfileCommon || r.Sources[textID].Presence != RouteCommon ||
				r.Sources[labelsID].Settings["caption"] != RouteCommon {
				t.Fatalf("order %v, sources %v", ids, r.Sources)
			}
		})
	}
}

func TestAnchorMoves(t *testing.T) {
	for _, tc := range []struct {
		after, before string
		index         int
	}{
		{alertsID, labelsID, 3}, {textID, labelsID, 1}, {alertsID, textID, 3}, {textID, "MB0000000000ZZ", 4},
	} {
		d := profileDraft()
		d.Route.Changes = []Change{{ID: notesID, After: tc.after, Before: tc.before}}
		r := resolveDraft(t, d)
		if r.Blocks[tc.index].ID != notesID || r.Sources[notesID].Position != RouteCommon {
			t.Fatalf("move %+v: %+v", tc, r)
		}
	}
	d := profileDraft()
	d.Route.Changes = []Change{{ID: labelsID, After: notesID}, {ID: notesID, After: linksID}}
	if r := resolveDraft(t, d); r.Blocks[4].ID != labelsID || r.Blocks[3].ID != notesID {
		t.Fatalf("chain: %+v", r)
	}
}

func TestPresetDrafts(t *testing.T) {
	for _, key := range []string{Compact, Detailed} {
		doc := builtin(key)
		if r := resolveDraft(t, Draft{Document: doc}); !reflect.DeepEqual(doc.Blocks, r.Blocks) {
			t.Errorf("%s changed", key)
		}
	}
}

func TestThreadFollowsEffectiveAlerts(t *testing.T) {
	d := profileDraft()
	d.Route.Changes = []Change{{ID: alertsID, Settings: map[string]any{"limit": 20}}}
	d.Thread = map[string]any{"show_resolved": false}
	r := resolveDraft(t, d)
	if r.Thread["limit"] != 20 || r.ThreadSources["limit"] != RouteCommon ||
		r.Thread["show_resolved"] != false || r.ThreadSources["show_resolved"] != ProfileCommon {
		t.Fatalf("Thread values %v from %v", r.Thread, r.ThreadSources)
	}
}
