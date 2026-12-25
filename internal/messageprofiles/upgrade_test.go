// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messageprofiles

import (
	"context"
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

func TestUpgradeCounts(t *testing.T) {
	s := new(upgradeStore)
	svc := New(21, s)
	got, err := svc.UpgradeStatus(t.Context(), t0)
	if err != nil || got != (UpgradeStatus{"backfill", 21, 11, 3, 2, 1, 4}) ||
		s.got != (dbgen.ReadProfileUpgradeParams{OrgID: 21, RealNow: t0, LiveSince: t0.Add(-keyring.LiveExpiry)}) {
		t.Fatalf("status %+v, query %+v, error %v", got, s.got, err)
	}
	s.fail = errors.New("read")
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
