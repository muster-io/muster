// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/links"
	linkdb "github.com/muster-io/muster/internal/links/dbgen"
	"github.com/muster-io/muster/internal/messageprofiles"
)

const (
	firstRule     = "KR0000000000AA"
	secondRule    = "KR0000000000AB"
	duplicateRule = "KR0000000000AC"
)

type profileRuleStore struct {
	draftRuleStore
	rules []linkdb.ListLinkRulesRow
}

func (s *profileRuleStore) ListLinkRules(_ context.Context, p linkdb.ListLinkRulesParams) ([]linkdb.ListLinkRulesRow, error) {
	s.reads++
	var out []linkdb.ListLinkRulesRow
	for _, rule := range s.rules {
		if p.RuleIds == nil || slices.Contains(p.RuleIds, rule.PublicID) {
			out = append(out, rule)
		}
	}
	return out, nil
}

func linkRenderer(t *testing.T, f *fakeQueries) (*Renderer, *profileRuleStore) {
	t.Helper()
	r := withFake(t, f)
	store := &profileRuleStore{}
	for i, name := range []string{"Logs", "Graph", "Duplicate"} {
		store.rules = append(store.rules, linkdb.ListLinkRulesRow{ID: int64(i + 1), PublicID: []string{firstRule, secondRule, duplicateRule}[i], Name: name,
			ScopeType: links.ScopeLabelValue, ScopeLabel: pgtype.Text{String: "pod", Valid: true},
			UrlTemplate: []string{"https://logs/", "https://graph/", "https://logs/"}[i] + "{{ .Labels.node }}"})
	}
	r.links = previewRuleService{links.New(links.Config{OrgID: r.orgID, Store: store, Business: r.business, Real: r.real, Log: r.log})}
	return r, store
}

func linkSample() *Source {
	g := source("firing", 2)
	for i := range g.Alerts {
		a := &g.Alerts[i]
		a.Firing = true
		a.Fingerprint = "same"
		a.AlertID = int64(i + 101)
		a.Episode = int64(2 - i)
		a.IntegrationID = []string{"NT0000000000AA", "NT0000000000AB"}[i]
		a.Labels["pod"] = []string{"pod-10", "pod-2"}[i]
		a.Labels["node"] = []string{"east", "west"}[i]
	}
	return g
}

func linkRequest(g *Source, placement string) ProfileRequest {
	return ProfileRequest{PreviewRequest: PreviewRequest{AlertGroupID: g.PublicID, Format: MarkupHTML}, Blocks: []messageprofiles.Block{
		{ID: "title", Kind: "heading"},
		{ID: "rows", Kind: "alerts", Settings: map[string]any{"labels": []string{"pod"}, "order": "label", "order_label": "pod"}},
		{ID: "links", Kind: "links", Settings: map[string]any{"rules": "all", "placement": placement}},
	}}
}

func mustLinkPreview(t *testing.T, r *Renderer, in ProfileRequest) ProfilePreview {
	t.Helper()
	got, err := r.PreviewProfile(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestProfileLinkPlacements(t *testing.T) {
	g := linkSample()
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	for _, placement := range []string{"shared", "beside_alert", "label"} {
		t.Run(placement, func(t *testing.T) {
			in := linkRequest(g, placement)
			got := mustLinkPreview(t, r, in)
			rows, section := got.Sections[1], got.Sections[2]
			items := section.Links.Items
			if section.Status != "rendered" || section.Links.Placement != placement || len(items) != 4 || items[0].RuleID != firstRule || items[2].RuleID != secondRule || strings.Contains(got.Output, "Duplicate") || strings.Count(got.Output, "https://logs/east") != 1 {
				t.Fatalf("links %+v in %s", items, got.Output)
			}
			if placement == "shared" {
				if items[0].BlockID != "links" || items[0].RowIndex != nil || !strings.Contains(section.Output, "https://logs/east") || strings.Contains(rows.Output, "https://logs") {
					t.Fatalf("shared %+v", got)
				}
				return
			}
			for i, row := range rows.Block.Rows {
				where := []string{"west", "east"}[i]
				line := rows.Alerts.Rows[i].Output
				if row.AlertID != int64(102-i) || row.Episode != int64(1+i) || !strings.Contains(line, "pod:") || !strings.Contains(line, "https://logs/"+where) || !strings.Contains(line, "https://graph/"+where) || strings.Count(line, "https://") != 2 {
					t.Fatalf("misbound %+v %s", row, line)
				}
			}
			for i, item := range items {
				if item.BlockID != "rows" || *item.RowIndex != 1-i%2 || item.Inline != (placement == "label" && i < 2) || (item.ValueIndex != nil) != (placement == "label") {
					t.Fatalf("item %+v", item)
				}
			}
			if placement == "label" && !strings.Contains(rows.Output, `<a href="https://logs/west">pod-2</a> <a href="https://graph/west">Graph</a>`) {
				t.Fatalf("inline %s", rows.Output)
			}
			raw, err := json.Marshal(got.Message)
			var copyOf Message
			if err != nil || json.Unmarshal(raw, &copyOf) != nil || !reflect.DeepEqual(copyOf, got.Message) {
				t.Fatalf("semantic round trip: %s", raw)
			}
			block := copyOf.Blocks[1]
			block.Rows = block.Rows[1:]
			list, text := profileAlertText(block, "en", MarkupHTML, "")
			if list.MoreFiring != 1 || strings.Contains(text, "west") || strings.Count(text, "east") != 2 {
				t.Fatalf("removed row: %s", text)
			}
			if placement == "label" {
				block.Rows[0].Labels = nil
				_, text = profileAlertText(block, "en", MarkupHTML, "")
				if strings.Contains(text, "east") {
					t.Fatalf("removed label: %s", text)
				}
			}
			in.Blocks[1].Settings["limit"] = 1
			if out := mustLinkPreview(t, r, in).Output; strings.Contains(out, "east") || strings.Count(out, "west") != 2 {
				t.Fatalf("limited: %s", out)
			}
		})
	}
}

func TestProfileLinkOriginalPairs(t *testing.T) {
	g := linkSample()
	prefix := strings.Repeat("x", ValueCap)
	g.Alerts[0].Labels["pod"] = prefix + "20"
	g.Alerts[1].Labels["pod"] = prefix + "2"
	if Value(g.Alerts[0].Labels["pod"]) != Value(g.Alerts[1].Labels["pod"]) {
		t.Fatal("fixture needs equal displayed values")
	}
	in := linkRequest(g, "label")
	in.Blocks[1] = messageprofiles.Block{ID: "names", Kind: "labels", Settings: map[string]any{
		"labels": []string{"pod", "node"}, "distinct_values": "unique", "aliases": map[string]any{"pod": "node"}}}
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	got := mustLinkPreview(t, r, in)
	items := got.Sections[2].Links.Items
	if len(items) != 4 || items[0].BlockID != "names" || *items[0].LabelIndex != 0 || *items[0].ValueIndex != 1 || *items[1].ValueIndex != 0 || items[0].RowIndex != nil || !items[0].Inline || items[2].Inline || items[2].Href != "https://graph/east" {
		t.Fatalf("links %+v", items)
	}
	if v := got.Sections[1].Block.Items; v[0].Alias != "node" || len(v[1].Links) != 0 || v[0].Links[0][0].Href != "https://logs/west" || v[0].Links[1][0].Href != "https://logs/east" {
		t.Fatal("capped values confused their owning label")
	}
}

func TestProfileLinkRowsAndAnnotations(t *testing.T) {
	g := linkSample()
	g.Alerts[0].Annotations = map[string]string{"runbook_url": "https://manual/@1", "dashboard_url": "https://board/2", "text": "visible"}
	g.Alerts[0].GeneratorURL = "https://origin/1"
	g.Alerts[1].Annotations = map[string]string{"runbook_url": "https://manual/@1", "dashboard_url": "javascript:bad()"}
	g.Alerts[1].GeneratorURL = "javascript:bad()"
	g.Alerts[1].Firing = false
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	in := linkRequest(g, "label")
	in.Blocks[1].Settings["annotations"] = []string{"runbook_url", "dashboard_url"}
	in.Blocks = append(in.Blocks, messageprofiles.Block{ID: "notes", Kind: "annotations"})
	for _, lang := range []string{"en", "ru"} {
		in.Language = lang
		for _, mk := range []Markup{MarkupMarkdown, MarkupCommonMark, MarkupHTML, MarkupMrkdwn} {
			in.Format = mk
			got := mustLinkPreview(t, r, in)
			if !strings.Contains(got.Output, "visible") || strings.Count(got.Output, "https://manual/") != 1 || strings.Count(got.Output, "https://board/2") != 1 || strings.Count(got.Output, "https://origin/1") != 1 {
				t.Fatalf("duplicate URL %s", got.Output)
			}
			for _, kind := range []string{"runbook", "dashboard", "source"} {
				if !strings.Contains(got.Sections[1].Alerts.Rows[0].Output, T(lang, "link."+kind, nil)) {
					t.Fatalf("%s in %s", kind, got.Output)
				}
			}
			resolved := got.Sections[1].Alerts.Rows[1].Output
			if !strings.Contains(resolved, "https://logs/west") || !strings.Contains(resolved, "https://graph/west") || resolved != struck(mk, profileRowText(got.Sections[1].Block.Rows[1], "b", mk)) || strings.Contains(resolved, "https://manual/") {
				t.Fatalf("resolved %s", resolved)
			}
		}
	}
	in.Blocks[1].Settings["show_resolved"] = false
	in.Blocks[2].Settings["rules"] = []string{}
	got := mustLinkPreview(t, r, in)
	if len(got.Sections[2].Links.Items) != 3 || strings.Contains(got.Output, "west") {
		t.Fatalf("hidden or unselected %s", got.Output)
	}
	in.Blocks[2].Settings["enabled"] = false
	got = mustLinkPreview(t, r, in)
	if got.Sections[2].Links != nil || !strings.Contains(got.Sections[3].Output, "https://manual/") {
		t.Fatalf("hidden block consumed URL %s", got.Output)
	}
}

func TestProfileLinksSnapshotAndClipping(t *testing.T) {
	g := linkSample()
	f := &fakeQueries{group: g, snapshots: [][]byte{[]byte(`{"receiver":"lab","status":"firing","alerts":[
	{"status":"firing","labels":{"pod":"pod-10","node":"one"},"fingerprint":"same","startsAt":"2026-10-04T13:00:00Z"},
	{"status":"firing","labels":{"pod":"pod-2","node":"two"},"fingerprint":"same","startsAt":"2026-10-04T13:01:00Z"}]}`)}}
	r, _ := linkRenderer(t, f)
	in := linkRequest(g, "label")
	in.AlertGroupID, in.SnapshotID = "", "SS000000000000"
	out := mustLinkPreview(t, r, in)
	if !strings.Contains(out.Sections[1].Alerts.Rows[0].Output, "https://logs/two") || !strings.Contains(out.Sections[1].Alerts.Rows[1].Output, "https://logs/one") {
		t.Fatal(out.Output)
	}
	// The first C-12 Alert owns the pair. The other Alert has the same pair
	// and fingerprint, but cannot take over after the owner is clipped.
	g.Alerts[0].Labels["pod"] = "shared"
	g.Alerts[1].Labels["pod"] = "shared"
	in = linkRequest(g, "label")
	in.Blocks[1].Settings["order"] = "oldest"
	in.Blocks[1].Settings["limit"] = 1
	out = mustLinkPreview(t, r, in)
	if strings.Contains(out.Output, "https://logs/") || strings.Contains(out.Output, "https://graph/") {
		t.Fatalf("orphaned links %s", out.Output)
	}
}

func TestProfileLinksDeliveryAndCompatibility(t *testing.T) {
	g := linkSample()
	r, store := linkRenderer(t, &fakeQueries{group: g})
	ctx := t.Context()
	// With no profile reader a later rule still changes the existing group.
	newRule := store.rules[1]
	store.rules = store.rules[:1]
	render := func() Rendered {
		t.Helper()
		src, err := r.Load(ctx, nil, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.RootWithoutAttempt(ctx, nil, src, MarkupMarkdown)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if text := render().Message.Text(); strings.Contains(text, "https://graph/") || !strings.Contains(text, "https://logs/") {
		t.Fatal(text)
	}
	store.rules = append(store.rules, newRule)
	if text := render().Message.Text(); !strings.Contains(text, "https://graph/") || !strings.Contains(text, "https://logs/") {
		t.Fatal(text)
	}
	in := linkRequest(g, "label")
	in.Blocks[2].Settings["rules"] = []any{secondRule}
	p := &Presentation{Language: "en", Channels: map[string]messageprofiles.Channel{"mattermost": {Blocks: in.Blocks}}}
	r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) { return p, nil })
	r.links = r.links.(previewRuleService).Service
	for _, tracked := range []bool{false, true} {
		p.Tracked = tracked
		src, err := r.Load(ctx, nil, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		var out Rendered
		if tracked {
			attempt := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
			out, err = r.ProfileRoot(ctx, nil, attempt, MarkupMarkdown)
		} else {
			out, err = r.RootWithoutAttempt(ctx, nil, src, MarkupMarkdown)
		}
		if err != nil || out.Message.Body == nil || !strings.Contains(out.Message.Body.Text, "[pod-2](https://graph/west)") || strings.Contains(out.Message.Text(), "https://logs/") || len(out.Message.Blocks) != 2 {
			t.Fatalf("tracked %v: %+v %v", tracked, out, err)
		}
		if row := out.Message.Blocks[1].Rows[0]; row.Episode != 1 || row.AlertID != 102 || row.Labels[0].Links[0][0].RuleID != secondRule {
			t.Fatalf("lost attachment %+v", row)
		}
	}
	p.Root = "{{ index .Alerts 42 }}"
	src, err := r.Load(ctx, nil, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
	out, err := r.ProfileRoot(ctx, nil, a, MarkupMarkdown)
	if err != nil || !strings.Contains(out.Message.Text(), "https://graph/west") || strings.Contains(out.Message.Text(), "https://logs/") || !a.results[templatePart{"mattermost", "", TemplateRootMessage}].failed {
		t.Fatalf("fallback %+v %v", out, err)
	}
	p.Root, p.Tracked, p.Unreadable = "", false, true
	reads := store.reads
	if text := render().Message.Text(); strings.Contains(text, "https://graph/") || store.reads != reads {
		t.Fatalf("minimum %s", text)
	}
	p.Unreadable = false
	in.Blocks[2].Settings["rules"] = "all"
	empty := render().Message
	if text := empty.Text(); strings.Contains(text, "https://graph/") || store.reads != reads || empty.Body == nil || !strings.Contains(empty.Body.Text, "pod-2") {
		t.Fatalf("invalid pin selected new IDs: %s", text)
	}
}

func TestProfileLinksIgnoreSupersededEpisodes(t *testing.T) {
	g := linkSample()
	old, moved := g.Alerts[0], g.Alerts[1]
	old.Episode, old.superseded = 1, true
	old.Labels = map[string]string{"pod": "pod-10", "node": "old"}
	moved.AlertID, moved.superseded = 300, true
	moved.Labels = map[string]string{"pod": "other", "node": "moved"}
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	copyOf := *g
	copyOf.Alerts = append([]SourceAlert{old, moved}, g.Alerts...)
	set, err := r.readProfileLinks(t.Context(), &previewTx{}, &copyOf, linkRequest(g, "label").Blocks, true)
	if err != nil || len(set.Links) != 6 || len(set.owners) != 2 || set.owners[0].episode != 2 || set.Links[0].URL != "https://logs/east" {
		t.Fatalf("eligible links %+v, %v", set, err)
	}
}

// Legacy text still belongs to its template. Existing URLs printed by Line
// are not repeated, and Ack Timeout and Root keep the same selected links.
func TestProfileLinksLegacyText(t *testing.T) {
	ctx := t.Context()
	g := linkSample()
	for i, a := range g.Alerts {
		g.Alerts[i].GeneratorURL = "https://prom/" + a.Labels["node"]
	}
	r, _ := linkRenderer(t, &fakeQueries{group: g})
	r.links = r.links.(previewRuleService).Service
	in := linkRequest(g, "beside_alert")
	in.Blocks[2].Settings["rules"] = []string{secondRule}
	p := &Presentation{Language: "en", Channels: map[string]messageprofiles.Channel{"mattermost": {Blocks: in.Blocks}}}
	r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) { return p, nil })
	checkShared := func(m Message) {
		t.Helper()
		if len(m.Links) != 5 || !strings.Contains(m.Text(), "https://graph/east") || strings.Contains(m.Text(), "https://logs/") {
			t.Fatalf("shared %s", m.Text())
		}
	}
	notice, err := r.Reply(ctx, nil, g.ID, ReplyInput{Event: EventAckTimeout, Markup: MarkupMarkdown})
	if err != nil {
		t.Fatal(err)
	}
	checkShared(notice)
	render := func() Message {
		t.Helper()
		src, err := r.Load(ctx, nil, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		out, err := r.ProfileRoot(ctx, nil, &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}, MarkupMarkdown)
		if err != nil {
			t.Fatal(err)
		}
		return out.Message
	}
	p.Root = "custom"
	checkShared(render())
	p.Line, p.Root = "{{ .GeneratorURL }} {{ .Labels.pod }}", ""
	m := render()
	if m.Body == nil || strings.Count(m.Body.Text, "https://prom/") != 2 || strings.Count(m.Body.Text, "[Graph]") != 2 || strings.Contains(m.Body.Text, "[Source]") || strings.Contains(m.Body.Text, "[Logs]") {
		t.Fatalf("custom lines %+v", m.Body)
	}
}
