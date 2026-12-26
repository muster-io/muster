// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages/dbgen"
)

func TestProfileComparisonBeforeLimit(t *testing.T) {
	var alerts []SourceAlert
	for i := range 1001 {
		alerts = append(alerts, SourceAlert{Fingerprint: fmt.Sprint(i), Firing: true,
			Labels:      map[string]string{"node": "A", "optional": "", "empty": ""},
			Annotations: map[string]string{"detail": "same", "optional": ""}})
	}
	last := &alerts[1000]
	last.Firing = false
	last.Labels["node"], last.Annotations["detail"] = "B", "different"
	delete(last.Labels, "optional")
	delete(last.Annotations, "optional")
	for _, show := range []bool{true, false} {
		for _, limit := range []int{2, 5, 20} {
			p := profileQuery([]messageprofiles.Block{{Kind: "alerts", Settings: map[string]any{
				"limit": float64(limit), "show_resolved": show,
			}}}, nil, nil)
			d := sampleProfileData(alerts, p)
			if len(d.rows) != limit || d.total != 1001 || d.firing != 1000 || (d.resolved == 1) != show || !d.common(d.labels["empty"]) {
				t.Fatalf("wrong counts or explicit empty value: %d rows %d/%d", len(d.rows), d.firing, d.resolved)
			}
			for _, a := range []profileAggregate{d.labels["node"], d.annotations["detail"], d.labels["optional"], d.annotations["optional"]} {
				if d.common(a) == show {
					t.Errorf("show_resolved=%v, common=%v: %+v", show, d.common(a), a)
				}
			}
		}
	}
}

func TestProfileMembershipRead(t *testing.T) {
	g := source("firing", 2)
	input := dbgen.GetProfileAlertsRow{Firing: 2, Resolved: 1, Total: 3,
		Pairs: []byte(`[{"key":"node","annotation":false,"present":3,"distinct_count":2,"first_value":null,"samples":["A","B"]},
			{"key":"reason","annotation":true,"present":3,"distinct_count":1,"first_value":"ok","samples":["ok"]}]`),
		Alerts: []byte(`[{"alert_id":31,"integration_id":"NT0000000000AA","fingerprint":"same","episode":2,"firing":true,"labels":{"node":"A"}},
			{"alert_id":32,"integration_id":"NT0000000000AB","fingerprint":"same","episode":1,"firing":true,"labels":{"node":"A"}}]`)}
	f := &fakeQueries{group: g, profileData: &input, fail: map[string]error{"ListRenderAlerts": errBoom}}
	r := withFake(t, f)
	blocks := []messageprofiles.Block{
		{Kind: "labels", Settings: map[string]any{"distinct_values": "unique", "distinct_limit": 7}},
		{Kind: "labels", Settings: map[string]any{"distinct_values": "unique", "enabled": false, "distinct_limit": 99}},
		{Kind: "annotations", Settings: map[string]any{"differences": "unique"}},
		{Kind: "alerts", Settings: map[string]any{"limit": 2, "order": "label", "order_label": "node",
			"resolved_order": "label", "resolved_order_label": "pod", "exclude": []string{"tmp_*"}, "allow": []string{"tmp_node"}}},
	}
	d, err := r.loadProfileData(t.Context(), f, g, blocks, []string{"rack"})
	if err != nil || d.common(d.labels["node"]) || !d.common(d.annotations["reason"]) ||
		!slices.Equal(d.labels["node"].Samples, []string{"A", "B"}) || d.annotations["reason"].First != "ok" ||
		len(d.rows) != 2 || d.rows[0].AlertID != 31 || d.rows[0].Episode != 2 ||
		d.rows[1].IntegrationID != "NT0000000000AB" || d.rows[1].Fingerprint != d.rows[0].Fingerprint {
		t.Fatalf("membership: %+v, %v", d, err)
	}
	if p := f.profileRead; p.OrgID != r.orgID || p.AlertGroupID != g.ID || p.Lim != 2 || p.LabelLimit != 7 ||
		p.ActiveOrder != "label" || p.OrderLabel != "node" || p.ResolvedOrder != "label" || p.ResolvedOrderLabel != "pod" ||
		!slices.Equal(p.InstanceLabels, g.InstanceLabels) || !slices.Equal(p.ExcludedKeys, []string{"tmp_*", "rack"}) ||
		!slices.Equal(p.AllowedKeys, []string{"tmp_node"}) ||
		p.UniqueAnnotationKeys != nil || p.AnnotationKeys != nil || !p.ShowResolved {
		t.Errorf("query: %+v", p)
	}
	f.fail["GetProfileAlerts"] = errBoom
	if _, err := r.loadProfileData(t.Context(), f, g, blocks, nil); !errors.Is(err, errBoom) {
		t.Errorf("query failure: %v", err)
	}
	delete(f.fail, "GetProfileAlerts")
	for _, broken := range []*[]byte{&input.Alerts, &input.Pairs} {
		*broken = []byte("invalid")
		if _, err := r.loadProfileData(t.Context(), f, g, blocks, nil); err == nil {
			t.Error("ignored an invalid result")
		}
	}
}

func TestProfileUniqueAnnotationSelection(t *testing.T) {
	alerts := []SourceAlert{
		{Firing: true, Annotations: map[string]string{"reason": "same", "other": "one", "large": "a"}},
		{Firing: true, Annotations: map[string]string{"reason": "same", "other": "two", "large": "b"}},
	}
	unique := func(names ...string) messageprofiles.Block {
		s := map[string]any{"differences": "unique"}
		if names != nil {
			s["annotations"] = names
		}
		return messageprofiles.Block{Kind: "annotations", Settings: s}
	}
	hidden := unique()
	hidden.Settings["enabled"] = false
	empty := unique([]string{}...)
	ordinary := messageprofiles.Block{Kind: "annotations", Settings: map[string]any{"annotations": []any{"other"}}}
	p := profileQuery([]messageprofiles.Block{unique("reason"), ordinary, empty, hidden}, nil, nil)
	d := sampleProfileData(alerts, p)
	if !slices.Equal(p.UniqueAnnotationKeys, []string{"reason"}) || !slices.Equal(p.AnnotationKeys, []string{"reason", "other"}) ||
		!slices.Equal(d.annotations["reason"].Samples, []string{"same"}) || d.annotations["other"].First != "one" ||
		d.annotations["other"].Samples != nil || d.annotations["large"].Distinct != 2 || d.annotations["large"].First != "" || d.annotations["large"].Samples != nil {
		t.Fatalf("selection: %+v, %+v", p, d.annotations)
	}
	p = profileQuery([]messageprofiles.Block{empty, hidden}, nil, nil)
	if p.AnnotationKeys == nil || p.UniqueAnnotationKeys == nil || len(p.AnnotationKeys)+len(p.UniqueAnnotationKeys) != 0 {
		t.Fatalf("empty selection read all values: %+v", p)
	}
	p = profileQuery([]messageprofiles.Block{unique("reason"), unique("other")}, nil, nil)
	if !slices.Equal(p.UniqueAnnotationKeys, []string{"reason", "other"}) {
		t.Fatalf("repeated unique blocks: %+v", p)
	}
	p = profileQuery([]messageprofiles.Block{unique("reason"), unique(), empty}, nil, nil)
	if p.AnnotationKeys != nil || p.UniqueAnnotationKeys != nil {
		t.Fatalf("unrestricted block lost keys: %+v", p)
	}
}
