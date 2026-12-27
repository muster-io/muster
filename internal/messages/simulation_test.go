// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/templates"
)

func TestSimulationMembership(t *testing.T) {
	for _, c := range []struct {
		v    Simulation
		want string
	}{
		{Simulation{}, "FRF"},
		{Simulation{AlertCount: new(2)}, "FR"},
		{Simulation{AlertCount: new(5)}, "FRFFR"},
		{Simulation{AlertCount: new(5), ResolvedIndices: []int64{4, 0}}, "RFFFR"},
		{Simulation{ResolvedIndices: []int64{}}, "FFF"},
		{Simulation{ResolvedCount: new(int64(0))}, "FFF"},
		{Simulation{ResolvedCount: new(int64(2))}, "FRR"},
		{Simulation{ResolvedCount: new(int64(3))}, "RRR"},
	} {
		g := source(ColourFiring, 3)
		if err := c.v.sampleMembership(g, t0); err != nil {
			t.Fatal(err)
		}
		var got string
		for i, a := range g.Alerts {
			if a.sampleIndex != i+1 || a.Fingerprint != []string{"fp1", "fp2", "fp3"}[i%3] {
				t.Fatalf("source order changed: %+v", a)
			}
			if a.Firing {
				got += "F"
			} else {
				got += "R"
			}
		}
		if got != c.want || g.FiringCount != int64(strings.Count(got, "F")) || g.TotalAlerts != int64(len(got)) {
			t.Fatalf("want %s, got %s (%d/%d)", c.want, got, g.FiringCount, g.TotalAlerts)
		}
	}
}

func TestSimulationRejectsInvalidValues(t *testing.T) {
	r := withFake(t, &fakeQueries{})
	for _, tc := range []struct {
		v    Simulation
		path string
	}{
		{Simulation{Event: "unknown"}, "event"},
		{Simulation{AlertCount: new(0)}, "alert_count"},
		{Simulation{AlertCount: new(1001)}, "alert_count"},
		{Simulation{ResolvedCount: new(int64(2))}, "resolved_count"},
		{Simulation{ResolvedCount: new(int64(-1))}, "resolved_count"},
		{Simulation{ResolvedIndices: []int64{0, 1}}, "resolved_indices/1"},
		{Simulation{ResolvedIndices: []int64{0, 0}}, "resolved_indices/1"},
		{Simulation{ResolvedIndices: []int64{}, ResolvedCount: new(int64(0))}, "resolved_indices"},
		{Simulation{ResolvedAt: &t0}, "resolved_at"},
		{Simulation{Status: ColourResolved, StartedAt: &t0, ResolvedAt: new(t0.Add(-time.Minute))}, "resolved_at"},
		{Simulation{Status: ColourResolved, StartedAt: new(t0.Add(time.Hour))}, "resolved_at"},
	} {
		tc.v.Example = "single_alert"
		_, err := r.PreviewProfile(t.Context(), ProfileRequest{Simulation: &tc.v})
		if f, ok := errors.AsType[*messageprofiles.FieldError](err); !ok || f.Pointer != "/simulation/"+tc.path {
			t.Fatalf("%+v: %v", tc.v, err)
		}
	}
	v := Simulation{AlertCount: new(3)}
	sample := source(ColourFiring, 1)
	sample.Alerts[0].Labels["large"] = strings.Repeat("z", 1<<19)
	for _, g := range []*Source{sample, {}} {
		err := v.sampleMembership(g, t0)
		if f, ok := errors.AsType[*messageprofiles.FieldError](err); !ok || f.Pointer != "/simulation/alert_count" {
			t.Fatalf("unbounded copy: %v", err)
		}
	}
}

func TestSimulationExamplesAndWebhook(t *testing.T) {
	r := withFake(t, &fakeQueries{})
	for name, count := range map[string]int{"single_alert": 1, "mixed_statuses": 3, "long_content": 1, "unavailable_link": 1} {
		s, sample, err := r.simulationSource(&Simulation{Example: name}, settings{})
		if err != nil || sample != SampleExample || len(s.Alerts) != count {
			t.Fatalf("%s: %+v, %v", name, s, err)
		}
		if name == "mixed_statuses" && s.Alerts[2].Firing || name == "long_content" && len(s.Description) < 4096 ||
			name == "unavailable_link" && (s.Alerts[0].GeneratorURL != "" || s.CommonAnnotations["runbook_url"] != "") {
			t.Fatalf("wrong %s example", name)
		}
	}
	if _, _, err := r.simulationSource(&Simulation{}, settings{}); err == nil {
		t.Fatal("missing example silently selected a default")
	}
	webhook := &templates.Data{Status: ColourResolved, Alerts: templates.Alerts{
		{Status: ColourResolved, Labels: templates.KV{"pod": "a"}, StartsAt: t0.Add(-time.Hour), EndsAt: t0},
		{Status: ColourResolved, Labels: templates.KV{"pod": "b"}, StartsAt: t0.Add(-2 * time.Hour), EndsAt: t0.Add(-time.Minute)},
	}}
	in := ProfileRequest{Simulation: &Simulation{Webhook: webhook}, PreviewRequest: PreviewRequest{Format: MarkupPlain},
		Blocks: []messageprofiles.Block{{ID: "head", Kind: "heading"}, {ID: "list", Kind: "alerts"}}}
	result := mustLinkPreview(t, r, in)
	if result.Sample != "alertmanager" || result.State.Resolved != 2 || result.State.Status != ColourResolved ||
		!result.State.ResolvedAt.Equal(t0) || !result.State.StartedAt.Equal(webhook.Alerts[1].StartsAt) {
		t.Fatalf("wrong state %+v", result.State)
	}
	for _, status := range []string{ColourSnoozed, ColourAcknowledged, ColourFiring, ColourResolved} {
		in.Simulation.Status = status
		in.Simulation.ResolvedIndices = []int64{}
		result := mustLinkPreview(t, r, in)
		if result.State.Firing != 2 || result.State.Status != status || (result.State.ResolvedAt != nil) != (status == ColourResolved) ||
			webhook.Alerts[0].Status != ColourResolved {
			t.Fatalf("state or input changed: %+v", result.State)
		}
	}
}

func TestSimulationUnboundedRealComparison(t *testing.T) {
	n := ReadAlerts + 2
	g := source(ColourFiring, n+1)
	for i := range g.Alerts {
		a := &g.Alerts[i]
		a.AlertID, a.Episode, a.Firing = int64(i+1), 1, true
		a.Labels["node"] = "east"
	}
	g.Alerts[n].superseded = true
	g.Alerts[n-1].Labels["node"] = "west"
	f := &fakeQueries{group: g}
	r, store := linkRenderer(t, f)
	store.rules[0].ScopeLabel.String = "node"
	in := linkRequest(g, "label")
	in.Blocks[1].Settings = map[string]any{"limit": 1, "order": "newest", "show_resolved": false}
	in.Blocks[2].Settings["rules"] = []string{firstRule}
	in.Blocks = append(in.Blocks, messageprofiles.Block{ID: "values", Kind: "labels", Settings: map[string]any{"labels": []string{"node"}, "distinct_values": "unique"}},
		messageprofiles.Block{ID: "count", Kind: "information", Settings: map[string]any{"fields": []string{"firing_total"}}})
	ordinary := mustLinkPreview(t, r, in)
	if len(f.ownerReads) == 0 || f.ownerReads[0].PreviewResolvedIds != nil || f.profileRead.PreviewResolvedIds != nil || f.profileRead.PreviewAt.Valid {
		t.Fatalf("ordinary queries received simulation parameters: %+v", f.profileRead)
	}
	in.Simulation = &Simulation{}
	first := mustLinkPreview(t, r, in)
	if first.State.Firing != int64(n) || !reflect.DeepEqual(ordinary.Sections, first.Sections) ||
		ordinary.Output != first.Output || !strings.Contains(first.Output, "west") {
		t.Fatalf("unmodified preview changed comparison: %s / %s", ordinary.Output, first.Output)
	}
	in.Simulation.ResolvedCount = new(int64(n - 1))
	one := mustLinkPreview(t, r, in)
	if one.State.Firing != 1 || f.profileRead.PreviewResolvedFrom != 2 || len(f.profileRead.PreviewResolvedIds) != 0 ||
		strings.Contains(one.Output, "west") || !strings.Contains(one.Output, "1 / 1002") {
		t.Fatalf("wrong suffix or hidden denominator: %s %+v", one.Output, f.profileRead)
	}
	in.Simulation = &Simulation{ResolvedIndices: []int64{0}}
	some := mustLinkPreview(t, r, in)
	owners := f.ownerReads[len(f.ownerReads)-1]
	if some.State.Resolved != 1 || !reflect.DeepEqual(owners.PreviewResolvedIds, []int64{1}) ||
		!reflect.DeepEqual(owners.PreviewResolvedIds, f.profileRead.PreviewResolvedIds) {
		t.Fatalf("different selections for owners and display: %+v %+v", owners, f.profileRead)
	}
	in.Simulation = &Simulation{ResolvedCount: new(int64(0))}
	if out := mustLinkPreview(t, r, in); out.State.Resolved != 0 || f.profileRead.PreviewResolvedIds == nil {
		t.Fatal("lost explicit empty selection")
	}
	in.Simulation = nil
	if after := mustLinkPreview(t, r, in); !reflect.DeepEqual(ordinary, after) {
		t.Fatal("simulation changed an ordinary read")
	}
}

func TestSimulationReadFailures(t *testing.T) {
	for _, name := range []string{"GetPreviewMembership", "ListPreviewAlerts"} {
		g := linkSample()
		r := withFake(t, &fakeQueries{group: g, fail: map[string]error{name: errBoom}})
		in := linkRequest(g, "label")
		in.Simulation = &Simulation{Event: EventAckTimeout}
		if _, err := r.PreviewProfile(t.Context(), in); !errors.Is(err, errBoom) {
			t.Fatalf("ignored %s: %v", name, err)
		}
	}
}

func TestSimulationWebhookTemplateEndsAt(t *testing.T) {
	r := withFake(t, &fakeQueries{})
	future := t0.Add(4 * time.Hour)
	const template = "{{ (index .Alerts 0).EndsAt }}"
	for _, c := range []struct {
		status   string
		event    string
		selected []int64
		want     time.Time
	}{
		{ColourFiring, "", nil, future},
		{ColourFiring, EventAckTimeout, nil, future},
		{ColourFiring, EventAlertsAdded, []int64{}, future},
		{ColourFiring, EventAckTimeout, []int64{0}, t0},
		{ColourResolved, EventAckTimeout, []int64{}, time.Time{}},
	} {
		data := templates.Data{Status: ColourFiring, Alerts: templates.Alerts{{
			Status: c.status, Labels: templates.KV{"alertname": "Expiry"}, StartsAt: t0.Add(-time.Hour), EndsAt: future,
		}}}
		in := ProfileRequest{Simulation: &Simulation{Webhook: &data, Event: c.event, ResolvedIndices: c.selected},
			PreviewRequest: PreviewRequest{Format: MarkupPlain}, AckTimeoutNotice: new(template),
			Blocks: []messageprofiles.Block{{ID: "header", Kind: "heading"},
				{ID: "expiry", Kind: "custom_text", Settings: map[string]any{"template": template}}}}
		got := mustLinkPreview(t, r, in)
		if got.Sections[1].Output != c.want.String() || !data.Alerts[0].EndsAt.Equal(future) {
			t.Fatalf("want end %s for %+v, got %s", c.want, c, got.Output)
		}
		if c.event == EventAckTimeout && (got.Reply == nil || !strings.Contains(got.Reply.Output, c.want.String())) {
			t.Fatalf("notice lost the Alert end: %+v", got.Reply)
		}
	}
}
