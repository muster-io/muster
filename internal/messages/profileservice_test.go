// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/ingest"
	"github.com/muster-io/muster/internal/messageprofiles"
)

func TestProfileInformationAcrossReopen(t *testing.T) {
	g := source(ColourFiring, 2)
	g.StartedAt = time.Date(t0.Year(), t0.Month(), t0.Day(), 10, 0, 0, 0, time.UTC)
	r := withFake(t, &fakeQueries{group: g, fail: map[string]error{"GetProfileAlerts": errBoom}})
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML},
		Blocks: []messageprofiles.Block{
			{ID: "start", Kind: "information", Settings: map[string]any{"fields": []string{"started_at"}, "caption": "<clock>"}},
			{ID: "elapsed", Kind: "information", Settings: map[string]any{"fields": []string{"duration", "resolved_at"},
				"captions": map[string]any{"duration": "Elapsed"}, "icons": map[string]any{"duration": "⏱"}}},
		}}
	for _, tz := range []string{"UTC", "Europe/Moscow"} {
		g.TimeZone = tz
		for _, lang := range []string{"en", "ru"} {
			in.Language = lang
			for _, minute := range []int{0, 20, 0, 40} {
				g.Status, g.ResolvedAt = ColourFiring, nil
				if minute != 0 {
					at := g.StartedAt.Add(time.Duration(minute) * time.Minute)
					g.Status, g.ResolvedAt = ColourResolved, &at
				}
				p, err := r.PreviewProfile(t.Context(), in)
				if err != nil || !strings.Contains(p.Sections[0].Output, "&lt;clock&gt;") || !strings.Contains(p.Sections[0].Output, FullTime(g.StartedAt, tz)) {
					t.Fatalf("%s start: %+v %v", tz, p, err)
				}
				part := p.Sections[1]
				if minute == 0 {
					if part.Status != "empty" || part.Output != "" {
						t.Errorf("open group: %s", part.Output)
					}
					continue
				}
				want := map[int]string{20: "20", 40: "40"}[minute] + map[string]string{"en": " min", "ru": " мин"}[lang]
				fields := part.Block.Information.Fields
				if len(fields) != 2 || fields[0].Value != want || fields[1].Value != FullTime(*g.ResolvedAt, tz) || !strings.HasPrefix(part.Output, "⏱ Elapsed: "+want) {
					t.Errorf("%s %d: %+v", lang, minute, part)
				}
			}
		}
	}
}

func TestProfileInformationPriority(t *testing.T) {
	g := source("firing", 2)
	r := withFake(t, &fakeQueries{group: g})
	s := map[string]any{"fields": []string{"severity", "teams", "route", "label:namespace", "label:pod", "firing_total"}}
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupPlain},
		Blocks: []messageprofiles.Block{
			{ID: "labels", Kind: "labels", Settings: map[string]any{"labels": []string{"severity", "namespace", "pod"}, "distinct_values": "count"}},
			{ID: "info", Kind: "information", Settings: s},
			{ID: "alerts", Kind: "alerts", Settings: map[string]any{"labels": []string{"pod"}}},
		}}
	p, err := r.PreviewProfile(t.Context(), in)
	if err != nil || p.Sections[0].Output != "pod: 2 values" || !strings.Contains(p.Sections[1].Output, "Teams: payments") ||
		!strings.Contains(p.Sections[1].Output, "Firing / total: 1 / 2") || !strings.Contains(p.Sections[2].Output, "pod: p1") {
		t.Fatalf("explicit fields: %+v %v", p, err)
	}
	s["enabled"] = false
	if p, err = r.PreviewProfile(t.Context(), in); err != nil || !strings.Contains(p.Sections[0].Output, "severity: critical") ||
		!strings.Contains(p.Sections[0].Output, "namespace: shop") {
		t.Errorf("hidden fields: %q %v", p.Output, err)
	}
}

func TestProfileInformationIncludesHiddenResolved(t *testing.T) {
	g := source(ColourFiring, 3)
	g.Alerts[2].Firing = false
	r := withFake(t, &fakeQueries{group: g})
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupPlain},
		Blocks: []messageprofiles.Block{
			{ID: "info", Kind: "information", Settings: map[string]any{"fields": []string{"firing_total"}}},
			{ID: "alerts", Kind: "alerts", Settings: map[string]any{"show_resolved": false}},
		}}
	for _, want := range []string{"1 / 3", "0 / 3"} {
		p, err := r.PreviewProfile(t.Context(), in)
		if err != nil || !strings.Contains(p.Sections[0].Output, want) {
			t.Fatalf("expected %s, got %+v, %v", want, p, err)
		}
		g.Status, g.Alerts[0].Firing = ColourResolved, false
	}
}

func TestProfileAutomaticResolution(t *testing.T) {
	g := source(ColourResolved, 1)
	g.ResolvedByKind = "system"
	r := withFake(t, &fakeQueries{group: g})
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupPlain},
		Blocks: []messageprofiles.Block{{ID: "service", Kind: "service"}}}
	for _, tc := range []struct {
		reason, stored, en, ru string
	}{
		{ingest.ResolveGone, ingest.GoneReasonText, "the alerts are gone from Alertmanager", "алерты пропали из Alertmanager"},
		{ingest.ResolveStale, ingest.GoneReasonText, "the alerts are Stale", "алерты устарели (Stale)"},
		{ingest.ResolveIntegrationDeleted, ingest.DeletedReasonText("lab"), "the Integration was deleted", "интеграция удалена"},
	} {
		g.ResolveReason, g.ResolveReasonText = tc.reason, tc.stored
		for lang, want := range map[string]string{"en": "Resolved automatically: " + tc.en, "ru": "Закрыта автоматически: " + tc.ru} {
			in.Language = lang
			p, err := r.PreviewProfile(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			items := p.Sections[0].Block.Service.Items
			if p.Output != want || len(items) != 1 || items[0].Field != "resolution" || items[0].Text != want {
				t.Errorf("%s %s: %q, %+v", tc.reason, lang, p.Output, items)
			}
		}
	}
}

func TestProfileProtectedServiceAndButtons(t *testing.T) {
	g := source(ColourFiring, 2)
	g.Assignees = []SourceAssignee{{ID: 1, Name: "Ivan @all", Team: "ops"}, {ID: 2, Name: "Eve", Team: "db"}}
	g.Unclaimed = true
	g.Escalating = true
	f := &fakeQueries{group: g, maintenanceUntil: t0, fail: map[string]error{"ListRenderAlerts": errBoom, "GetProfileAlerts": errBoom}}
	r := withFake(t, f)
	set := &buttons.Set{Items: []buttons.Item{{Button: "acknowledge"}}}
	service := messageprofiles.Block{ID: "service", Kind: "service", Settings: map[string]any{"enabled": false}}
	actions := messageprofiles.Block{ID: "actions", Kind: "buttons", Settings: map[string]any{}}
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Buttons: set, Format: MarkupHTML}}
	preview := func() ProfilePreview {
		t.Helper()
		p, err := r.PreviewProfile(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, lang := range []string{"ru", "en"} {
		in.Language = lang
		for _, blocks := range [][]messageprofiles.Block{{actions}, {service, actions}} {
			in.Blocks = blocks
			p := preview()
			if p.Message.RequiredService == nil || !strings.Contains(p.Output, T(lang, "notice.unclaimed", nil)) ||
				!strings.Contains(p.Output, "Ivan @\u200ball (ops), Eve (db)") || !strings.Contains(p.Output, FullTime(t0, "UTC")) ||
				!strings.HasSuffix(p.Output, T(lang, "button.acknowledge", nil)) || len(p.Message.Blocks) != 1 ||
				len(p.Message.Blocks[0].Buttons.Items) != 1 || p.Message.Blocks[0].Buttons.Items[0].Command != buttons.CommandAcknowledge {
				t.Errorf("required and buttons: %+v", p)
			}
		}
	}
	in.Language = "en"
	actions.Settings["enabled"] = false
	service.Settings["enabled"] = true
	service.Settings["fields"] = []string{}
	in.Blocks = []messageprofiles.Block{service, actions}
	p := preview()
	if p.Message.RequiredService != nil || len(p.Message.Blocks) != 1 || len(p.Message.Blocks[0].Service.Items) != 3 ||
		strings.Contains(p.Output, "Escalation in progress") || p.Sections[1].Status != "hidden" {
		t.Errorf("controls: %+v", p)
	}
	delete(service.Settings, "fields")
	if p = preview(); !strings.Contains(p.Output, "Escalation in progress") {
		t.Errorf("escalating: %q", p.Output)
	}
	f.fail["ListRenderAssignees"] = errBoom
	if _, err := r.PreviewProfile(t.Context(), in); !errors.Is(err, errBoom) {
		t.Errorf("lost assignees on error: %v", err)
	}
	delete(f.fail, "ListRenderAssignees")
	f.maintenanceUntil = time.Time{}
	g.Status, g.Owner, g.ChainsStopped, g.Escalating, g.Unclaimed = ColourAcknowledged, "Alice", true, false, false
	g.AcknowledgedAt = &g.StartedAt
	actions.Settings["enabled"] = true
	service.Settings["icons"] = map[string]any{"owner": "✓"}
	p = preview()
	if !strings.Contains(p.Output, "✓ Acknowledged by Alice") || !strings.Contains(p.Output, FullTime(g.StartedAt, g.TimeZone)) ||
		!strings.Contains(p.Output, "Escalation chains stopped") || strings.Contains(p.Output, "Ivan") || p.Message.Blocks[1].Buttons.Items[0].Command != buttons.CommandUnacknowledge {
		t.Errorf("ack: %+v", p)
	}
	service.Settings["show_time"] = false
	if p = preview(); strings.Contains(p.Output, FullTime(g.StartedAt, g.TimeZone)) {
		t.Errorf("ack time: %s", p.Output)
	}
	g.Status, g.SnoozedBy, g.SnoozeUntil, g.ChainsStopped = ColourSnoozed, "Alice", &g.StartedAt, false
	p = preview()
	if !strings.Contains(p.Output, "Snoozed by Alice") || strings.Contains(p.Output, "until") || !slices.ContainsFunc(p.Message.Blocks[1].Buttons.Items, func(b ProfileButton) bool { return b.Command == buttons.CommandUnsnooze }) {
		t.Errorf("snooze: %+v", p)
	}
	g.Status, g.ResolvedByKind, g.ResolvedBy, g.ResolveReasonText, g.FiringCount = ColourResolved, "user", "Alice", "done @here", 2
	g.ReopenCount = 1
	p = preview()
	if !strings.Contains(p.Output, "Resolved by Alice · done @\u200bhere") || !strings.Contains(p.Output, "Reopened ×1") || p.Sections[1].Status != "empty" {
		t.Errorf("resolved: %+v", p)
	}
	service.Settings["enabled"] = false
	p = preview()
	if p.Output != "⚠ 2 alerts still firing in Alertmanager" || len(p.Message.Blocks) != 0 || !p.Message.RequiredService.Items[0].Required {
		t.Errorf("warning: %+v", p)
	}
}
