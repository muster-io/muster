// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/links"
	linkdb "github.com/muster-io/muster/internal/links/dbgen"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/templates"
)

func TestProfilePreviewExample(t *testing.T) {
	f := &fakeQueries{group: source("firing", 2), snapshots: [][]byte{webhook("private")}, fail: map[string]error{"ListRouteSnapshots": errBoom}}
	r := withFake(t, f)
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupHTML, Language: "ru", RouteID: "RTAAAAAAAAAAA1"},
		Blocks: []messageprofiles.Block{
			{ID: "a", Kind: "heading"}, {ID: "b", Kind: "summary", Settings: map[string]any{"bold": true}},
			{ID: "c", Kind: "custom_text", Settings: map[string]any{"text": "<b>@everyone</b>"}},
			{ID: "d", Kind: "labels"}, {ID: "e", Kind: "annotations", Settings: map[string]any{"enabled": false}},
			{ID: "f", Kind: "description"}, {ID: "g", Kind: "buttons"},
		}}
	for _, format := range []Markup{MarkupHTML, MarkupMarkdown, MarkupMrkdwn, MarkupCommonMark} {
		in.Format = format
		p, err := r.PreviewProfile(t.Context(), in)
		if err != nil || p.Sample != SampleExample || len(p.Sections) != len(in.Blocks) || strings.Count(p.Output, "HighErrorRate") != 1 ||
			!strings.Contains(p.Output, "Error rate above 5%") || strings.Contains(p.Output, "private") ||
			strings.Contains(p.Output, "@everyone") || strings.Contains(p.Output, "preview:") || strings.Count(p.Output, "🔴") != 1 {
			t.Fatalf("%s preview %+v, %v", format, p, err)
		}
		for i, b := range in.Blocks {
			if p.Sections[i].ID != b.ID {
				t.Errorf("wrong occurrence %d", i)
			}
		}
		if p.Sections[3].Diagnostic != "" || p.Sections[3].Status != "rendered" || !strings.Contains(p.Sections[3].Output, "prod") || p.Sections[4].Status != "hidden" ||
			p.Sections[5].Output == "" || p.Sections[6].Output == "" {
			t.Errorf("%s sections %+v", format, p.Sections)
		}
		if format == MarkupHTML && (!strings.Contains(p.Output, "<b>Error rate above 5%</b>") || !strings.Contains(p.Output, "&lt;b&gt;")) {
			t.Errorf("unsafe HTML: %s", p.Output)
		}
	}
}

func TestProfilePreviewSamples(t *testing.T) {
	f := &fakeQueries{group: source("acknowledged", 2), snapshots: [][]byte{webhook("checkout")}}
	f.group.Summary = "<unsafe> @channel"
	f.group.Alerts[0].Annotations["summary"] = f.group.Summary
	r := withFake(t, f)
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupHTML, AlertGroupID: f.group.PublicID, RouteID: "RTAAAAAAAAAAA1"},
		Blocks: []messageprofiles.Block{{ID: "a", Kind: "heading"}, {ID: "b", Kind: "summary"}}}
	p, err := r.PreviewProfile(t.Context(), in)
	if err != nil || p.Sample != SampleAlertGroup || !strings.Contains(p.Output, "&lt;unsafe&gt; @\u200bchannel") || !strings.Contains(p.Output, "🟠") {
		t.Fatalf("group %+v, %v", p, err)
	}
	resolved := t0.AddDate(0, 0, -91)
	f.resolvedAt, f.details = &resolved, 90
	if _, err := r.PreviewProfile(t.Context(), in); !errors.Is(err, ErrDetailsRemoved) {
		t.Errorf("expired sample: %v", err)
	}
	in.AlertGroupID, in.SnapshotID = "", "SS000000000000"
	p, err = r.PreviewProfile(t.Context(), in)
	if err != nil || p.Sample != SampleStoredSnapshot {
		t.Errorf("snapshot %+v, %v", p, err)
	}
	f.snapshots = [][]byte{[]byte("bad")}
	if _, err := r.PreviewProfile(t.Context(), in); !errors.Is(err, templates.ErrNotWebhook) {
		t.Errorf("invalid snapshot: %v", err)
	}
	in.RouteID = "RT0000000000ZZ"
	if _, err := r.PreviewProfile(t.Context(), in); !errors.Is(err, ErrRouteNotFound) {
		t.Errorf("foreign Route: %v", err)
	}
}

func TestProfilePreviewDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		kind, event, reason string
		fields              map[string]any
	}{
		{"heading", "acknowledged", "thread_renderer_unavailable", nil},
		{"custom_text", "", "text_format_unavailable", map[string]any{"format": "html"}},
	} {
		got := profileSection(messageprofiles.Block{Kind: tc.kind, Settings: tc.fields}, Message{}, MarkupHTML, tc.event)
		if got.Status != "unavailable" || got.Diagnostic != tc.reason || got.Output != "" {
			t.Errorf("section %+v", got)
		}
	}
	if got := profileSection(messageprofiles.Block{Kind: "summary"}, Message{}, MarkupHTML, ""); got.Status != "empty" {
		t.Errorf("section %+v", got)
	}
}

func TestProfileAlertListDiagnostics(t *testing.T) {
	g := source("firing", 2)
	r := withFake(t, &fakeQueries{group: g})
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML},
		Blocks: []messageprofiles.Block{{ID: "list", Kind: "alerts", Settings: map[string]any{"template": "{{ .Labels.pod }}"}}}}
	for _, enabled := range []bool{true, false} {
		in.Blocks[0].Settings["enabled"] = enabled
		out, err := r.PreviewProfile(t.Context(), in)
		if err != nil || len(out.Sections) != 1 || (out.Sections[0].Alerts != nil) != enabled || (out.Output != "") != enabled || (len(out.Message.Blocks) > 0) != enabled {
			t.Fatalf("unexpected template content: %+v, %v", out, err)
		}
		section := out.Sections[0]
		if enabled && (section.Status != "rendered" || section.Diagnostic != "" || section.TemplateSlot != TemplateLine) ||
			!enabled && (section.Status != "hidden" || section.Diagnostic != "") {
			t.Errorf("diagnostic: %+v", section)
		}
	}
}

// draftRuleStore supplies one applicable rule that always fails at execution.
type draftRuleStore struct {
	links.Store
	reads int
}

func (s *draftRuleStore) ListLinkRules(context.Context, linkdb.ListLinkRulesParams) ([]linkdb.ListLinkRulesRow, error) {
	s.reads++
	return []linkdb.ListLinkRulesRow{{ID: 1, PublicID: "KR0000000000AA", Name: "Broken",
		ScopeType: links.ScopeAlertGroup, UrlTemplate: `https://example.org/{{ (index .Alerts 5).Labels.pod }}`}}, nil
}

func (*draftRuleStore) ListLinkRuleMatchers(context.Context, linkdb.ListLinkRuleMatchersParams) ([]linkdb.ListLinkRuleMatchersRow, error) {
	return nil, nil
}

type previewRuleService struct{ *links.Service }

func (s previewRuleService) EvaluateProfile(ctx context.Context, db links.DBTX, in links.Input, selection links.Selection) (links.ProfileResult, error) {
	if _, ok := db.(*previewTx); !ok || !selection.Preview {
		return links.ProfileResult{}, errors.New("missing read-only preview transaction")
	}
	return s.Service.EvaluateProfile(ctx, nil, in, selection)
}

func TestProfilePreviewDoesNotReportLinkFailures(t *testing.T) {
	ctx := t.Context()
	group := source("firing", 2)
	r := withFake(t, &fakeQueries{group: group})
	var log bytes.Buffer
	rules := &draftRuleStore{}
	r.links = previewRuleService{links.New(links.Config{OrgID: r.orgID, Store: rules, Business: r.business, Real: r.real, Log: logging.New(&log, logging.LevelInfo)})}
	counter := metrics.TemplateErrors.With(group.Route.PublicID, "", "link_rule")
	before := counter.Get()
	durations := histogramCount(t, "link_rule")
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: MarkupHTML, AlertGroupID: group.PublicID},
		Blocks: []messageprofiles.Block{{ID: "MB0000000000AA", Kind: "heading"}}}
	for i := range 3 {
		p, err := r.PreviewProfile(ctx, in)
		if err != nil || !strings.Contains(p.Output, group.Title) {
			t.Fatalf("preview %+v: %v", p, err)
		}
		if i > 0 && (p.Sections[1].Diagnostic != "link_rule_failed" || p.Sections[1].Status != "empty" || len(p.Message.Blocks) != 1) {
			t.Fatalf("editor diagnostic %+v", p)
		}
		if rules.reads != i || counter.Get() != before || histogramCount(t, "link_rule") != durations || strings.Contains(log.String(), "link_rule_failed") {
			t.Fatalf("preview evaluated %d rules, counter rose by %d: %s", rules.reads, counter.Get()-before, log.String())
		}
		if i == 0 {
			in.Blocks = append(in.Blocks, messageprofiles.Block{ID: "MB0000000000AB", Kind: "links"})
		}
	}
	// Ordinary rendering must still report the first failure and suppress only
	// the repeated log for the same rule and Alert Group.
	for n := uint64(1); n <= 2; n++ {
		src, err := r.Load(ctx, nil, group.ID)
		if err != nil {
			t.Fatal(err)
		}
		if out := r.Root(src, MarkupHTML); out.Failure != nil {
			t.Fatalf("root: %+v", out.Failure)
		}
		if counter.Get()-before != n || strings.Count(log.String(), `"event":"link_rule_failed"`) != 1 ||
			!strings.Contains(log.String(), group.PublicID) {
			t.Fatalf("render %d: counter +%d, %s", n, counter.Get()-before, log.String())
		}
	}
}

func TestProfilePreviewSnapshot(t *testing.T) {
	g := source("firing", 1)
	f := &fakeQueries{group: g}
	r := withFake(t, f)
	var tx *previewTx
	r.queries = func(db DBTX) queries {
		got, ok := db.(*previewTx)
		if !ok || tx != nil && tx != got {
			t.Fatalf("read escaped the preview snapshot: %T", db)
		}
		tx = got
		return f
	}
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, RouteID: g.Route.PublicID, Format: MarkupHTML},
		Blocks: []messageprofiles.Block{{ID: "a", Kind: "heading"}, {ID: "b", Kind: "alerts"}}}
	if p, err := r.PreviewProfile(t.Context(), in); err != nil || tx == nil || p.Sections[1].Block.Firing != 1 {
		t.Fatalf("preview: %+v, %v", p, err)
	}
	for _, failure := range []string{"BeginTx", "GetProfileAlerts", "Commit"} {
		tx = nil
		f.fail[failure] = errBoom
		p, err := r.PreviewProfile(t.Context(), in)
		if !errors.Is(err, errBoom) || p.Output != "" || len(p.Sections) != 0 {
			t.Fatalf("%s returned partial preview: %+v, %v", failure, p, err)
		}
		delete(f.fail, failure)
	}
}

// The switch in groups.TestTitleAndSummary is permanent. Use its recorded
// origin even when a later Alert resolves, never parse the title as labels.
func TestProfileHeadingFromGroupKey(t *testing.T) {
	g := source("firing", 2)
	g.KeyLabels, g.KeyValues = []string{"cluster"}, map[string]string{"cluster": "x"}
	g.Title, g.TitleFromGroupKey = "cluster=x", true
	for i, name := range []string{"LinkDown", "HighLatency"} {
		g.Alerts[i].Labels = map[string]string{"alertname": name, "cluster": "x"}
		g.Alerts[i].Firing = true
	}
	r := withFake(t, &fakeQueries{group: g})
	head := map[string]any{}
	group := map[string]any{"source": "group", "aliases": map[string]any{"cluster": "Region"}}
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML},
		Blocks: []messageprofiles.Block{
			{ID: "h", Kind: "heading", Settings: head},
			{ID: "g", Kind: "labels", Settings: group},
			{ID: "c", Kind: "labels", Settings: map[string]any{"source": "common"}},
			{ID: "r", Kind: "alerts", Settings: map[string]any{"labels": []string{"cluster"}}},
		}}
	for _, tc := range []struct{ title, repeat, fromKey, visible bool }{
		{true, false, true, false}, {true, true, true, true}, {false, false, true, true},
		{true, false, false, true}, // an alertname that happens to look like the Group key
	} {
		head["show_title"], group["repeat"], g.TitleFromGroupKey = tc.title, tc.repeat, tc.fromKey
		p, err := r.PreviewProfile(t.Context(), in)
		if err != nil || strings.Contains(p.Sections[0].Output, "cluster=x") != tc.title ||
			strings.Contains(p.Sections[1].Output, "Region: x") != tc.visible || p.Sections[2].Status != "empty" ||
			len(p.Sections[3].Block.Rows[0].Labels) != 0 {
			t.Fatalf("%+v: %+v, %v", tc, p.Sections, err)
		}
	}
}

func TestProfileStoredSnapshotHeadingSource(t *testing.T) {
	// The fallback title "x" comes from cluster. One Alert happens to have
	// the same alertname, and both Alert names must remain available.
	f := &fakeQueries{snapshots: [][]byte{[]byte(`{"status":"firing","groupLabels":{"cluster":"x"},"alerts":[
		{"status":"firing","fingerprint":"a","labels":{"cluster":"x","alertname":"x"}},
		{"status":"firing","fingerprint":"b","labels":{"cluster":"x","alertname":"y"}}]}`)}}
	r := withFake(t, f)
	head := map[string]any{}
	group := map[string]any{"source": "group", "aliases": map[string]any{"cluster": "Region"}}
	in := ProfileRequest{PreviewRequest: PreviewRequest{SnapshotID: "SS000000000000", Format: MarkupHTML},
		Blocks: []messageprofiles.Block{
			{ID: "h", Kind: "heading", Settings: head},
			{ID: "g", Kind: "labels", Settings: group},
			{ID: "names", Kind: "labels", Settings: map[string]any{"labels": []string{"alertname"}, "distinct_values": "unique"}},
			{ID: "rows", Kind: "alerts", Settings: map[string]any{"labels": []string{"alertname", "cluster"}}},
		}}
	for _, tc := range []struct{ title, repeat, region bool }{
		{true, false, false}, {true, true, true}, {false, false, true},
	} {
		head["show_title"], group["repeat"] = tc.title, tc.repeat
		p, err := r.PreviewProfile(t.Context(), in)
		if err != nil || p.Sample != SampleStoredSnapshot || strings.Contains(p.Sections[0].Output, "#1 x") != tc.title ||
			strings.Contains(p.Sections[1].Output, "Region: x") != tc.region || p.Sections[2].Output != "alertname: x, y" {
			t.Fatalf("%+v: %s, %v", tc, p.Output, err)
		}
		rows := p.Sections[3].Block.Rows
		if len(rows) != 2 {
			t.Fatalf("rows: %+v", rows)
		}
		for i, name := range []string{"x", "y"} {
			if labels := rows[i].Labels; len(labels) != 1 || labels[0].Key != "alertname" || labels[0].Values[0] != name {
				t.Fatalf("%+v: row %d: %+v", tc, i, rows[i])
			}
		}
	}

	// If the common alertname and Group key text coincide, the title now
	// uses alertname. Only that label should disappear.
	f.snapshots[0] = []byte(`{"status":"firing","groupLabels":{"cluster":"x"},"commonLabels":{"alertname":"x"},
		"alerts":[{"status":"firing","labels":{"cluster":"x","alertname":"x"}}]}`)
	head["show_title"], group["repeat"] = true, false
	p, err := r.PreviewProfile(t.Context(), in)
	if err != nil || !strings.Contains(p.Sections[1].Output, "Region: x") || p.Sections[2].Status != "empty" {
		t.Fatalf("common alertname: %s, %v", p.Output, err)
	}
}

func TestProfileStoredSnapshotTies(t *testing.T) {
	f := &fakeQueries{snapshots: [][]byte{[]byte(`{"status":"firing","groupLabels":{"alertname":"Pods"},"alerts":[
		{"status":"firing","fingerprint":"first","startsAt":"2026-01-01T02:00:00Z","labels":{"rack":"x","pod":"p1"},"annotations":{"note":"one"}},
		{"status":"firing","fingerprint":"second","startsAt":"2026-01-01T03:00:00Z","labels":{"rack":"x","pod":"p2"},"annotations":{"note":"two"}}]}`)}}
	r := withFake(t, f)
	const id = "SS000000000000"
	in := ProfileRequest{PreviewRequest: PreviewRequest{SnapshotID: id, Format: MarkupHTML},
		Blocks: []messageprofiles.Block{
			{ID: "notes", Kind: "annotations", Settings: map[string]any{"differences": "first", "annotations": []string{"note"}}},
			{ID: "rows", Kind: "alerts", Settings: map[string]any{"order": "label", "order_label": "rack", "labels": []string{"pod"}, "limit": 1}},
		}}
	got, err := r.PreviewProfile(t.Context(), in)
	if err != nil || got.Sample != SampleStoredSnapshot || got.Sections[0].Output != "note: one" ||
		len(got.Sections[1].Block.Rows) != 1 || got.Sections[1].Block.Rows[0].Fingerprint != "first" {
		t.Errorf("profile order: %+v, %v", got, err)
	}
	old, err := r.Preview(t.Context(), PreviewRequest{Kind: TemplateRootMessage, SnapshotID: id, Format: MarkupPlain,
		Template: `{{ range .Alerts }}[{{ .Fingerprint }}]{{ end }}`})
	if err != nil || !old.Valid || !strings.Contains(old.Output, "[second][first]") {
		t.Errorf("legacy order: %+v, %v", old, err)
	}
}

func TestSimulationRouteContext(t *testing.T) {
	g := linkSample()
	g.Route.Language = "ru"
	f := &fakeQueries{group: g, other: &RouteRef{ID: 8, PublicID: "RTAAAAAAAAAAA2", Name: "Destination route", Language: "en"}}
	r := withFake(t, f)
	in := ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, RouteID: f.other.PublicID, Format: MarkupPlain},
		Blocks:     []messageprofiles.Block{{ID: "a", Kind: "heading"}, {ID: "b", Kind: "information", Settings: map[string]any{"fields": []string{"route", "firing_total"}}}},
		Simulation: &Simulation{Status: ColourResolved, ResolvedCount: new(int64(1))}}
	out := mustLinkPreview(t, r, in)
	if out.State.AlertGroupID != g.PublicID || out.State.Language != "en" || !out.State.ResolvedAt.Equal(t0) ||
		!strings.Contains(out.Output, g.Title) || !strings.Contains(out.Output, f.other.Name) || !strings.Contains(out.Output, "1 / 2") ||
		g.Status != ColourFiring || !g.Alerts[1].Firing {
		t.Fatalf("wrong context: %+v %s", out.State, out.Output)
	}
	in.Language = "ru"
	if got := mustLinkPreview(t, r, in); got.State.Language != "ru" || got.Message.Language != "ru" {
		t.Fatal("explicit language lost")
	}
	in.Language, in.RouteID = "", ""
	if got := mustLinkPreview(t, r, in); got.State.Language != "en" || !strings.Contains(got.Output, "Default") {
		t.Fatalf("profile only inherited sample Route: %s", got.Output)
	}
	in.Simulation = nil
	if got := mustLinkPreview(t, r, in); got.State != nil || got.Reply != nil || got.Message.Language != "ru" {
		t.Fatal("legacy sample changed")
	}
	f.resolvedAt = new(t0.AddDate(0, 0, -91))
	in.Simulation = &Simulation{Status: ColourFiring}
	if _, err := r.PreviewProfile(t.Context(), in); !errors.Is(err, ErrDetailsRemoved) {
		t.Fatalf("expired before simulation: %v", err)
	}
}
