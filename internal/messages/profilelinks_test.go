// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/links"
	linkdb "github.com/muster-io/muster/internal/links/dbgen"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/routing"
)

const (
	firstRule     = "KR0000000000AA"
	secondRule    = "KR0000000000AB"
	duplicateRule = "KR0000000000AC"
)

type profileRuleStore struct {
	draftRuleStore
	rules    []linkdb.ListLinkRulesRow
	host     string
	prodOnly bool
}

func (s *profileRuleStore) GetLookupCells(_ context.Context, p linkdb.GetLookupCellsParams) ([]byte, error) {
	if p.Name == "grafana" && p.Key == "prod" {
		return json.Marshal(map[string]string{"address": s.host, "datasource_uid": "metrics"})
	}
	if p.Name != "hosts" || p.Key != "prod" {
		return nil, fmt.Errorf("unexpected lookup %s %s", p.Name, p.Key)
	}
	return json.Marshal(map[string]string{"address": s.host})
}

func (s *profileRuleStore) ListLinkRuleMatchers(context.Context, linkdb.ListLinkRuleMatchersParams) ([]linkdb.ListLinkRuleMatchersRow, error) {
	if s.prodOnly {
		return []linkdb.ListLinkRuleMatchersRow{{LinkRuleID: 1, Label: "cluster", Op: "=", Value: "prod"}}, nil
	}
	return nil, nil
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
	prefix := strings.Repeat("界", ValueCap/len("界")) + "x"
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
	if strings.Contains(out.Output, "https://logs/") || strings.Contains(out.Output, "https://graph/") || len(f.ownerReads) != 0 {
		t.Fatalf("orphaned links %s", out.Output)
	}
}

func TestProfileLinkOwnerBounds(t *testing.T) {
	// Even at the rule and row limits send just the missing distinct
	// pairs. One jsonb parameter avoids PostgreSQL's bind-count limit.
	keys := make([]string, links.MaxRules)
	for i := range keys {
		keys[i] = fmt.Sprintf("key%d", i)
	}
	rows := make([]SourceAlert, 20)
	for i := range rows {
		labels := map[string]string{"unselected": "other"}
		for _, key := range keys {
			labels[key] = fmt.Sprint(i)
		}
		rows[i].Labels = labels
	}
	const key = "key0"
	data := profileData{labels: map[string]profileAggregate{
		key: {Distinct: 3, Samples: []string{"1", "aggregate", "hidden"}},
	}}
	labels := profileLabels{data: data, exclusions: []string{"key*"}}
	s := map[string]any{"labels": []string{key}, "allow": []string{key}, "distinct_values": "unique", "distinct_limit": 2}
	blocks := []messageprofiles.Block{{Kind: "labels", Settings: s}, {Kind: "labels", Settings: s}}
	got := labels.missingPairs(keys, rows, rows[:1], blocks, "label")
	if len(got) != (len(rows)-1)*len(keys)+1 || !got[profilePair{key, "aggregate"}] || got[profilePair{key, "hidden"}] {
		t.Fatalf("sent %d pairs", len(got))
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
		if row := out.Message.Blocks[1].Rows[0]; row.Episode != 1 || row.AlertID != 102 || row.Labels[0].Links[0][0].Href != "https://graph/west" || row.Labels[0].Links[0][0].Name != "" {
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
	set, err := r.readProfileLinks(t.Context(), &previewTx{}, profileLabels{src: &copyOf}, linkRequest(g, "label").Blocks, true)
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

func TestProfileLinksStableLayoutAndCommands(t *testing.T) {
	g := linkSample()
	g.Alerts[1].Firing = false
	g.Alerts[1].GeneratorURL = "https://source/hidden"
	g.Alerts[1].Annotations = map[string]string{"runbook_url": "https://manual/hidden"}
	r, store := linkRenderer(t, &fakeQueries{group: g})
	r.links = r.links.(previewRuleService).Service
	store.rules[0].UrlTemplate = `{{ lookup "hosts" .Labels.cluster "address" }}/{{ .Value }}`
	for _, mk := range []Markup{MarkupCommonMark, MarkupMrkdwn, MarkupMarkdown, MarkupHTML} {
		for _, custom := range []string{"text", "template"} {
			in := linkRequest(g, "beside_alert")
			in.Blocks[1].Settings["show_resolved"] = false
			in.Blocks[2].Settings["rules"] = []string{firstRule}
			in.Blocks = append(in.Blocks,
				messageprofiles.Block{ID: "tail", Kind: "custom_text", Settings: map[string]any{custom: "Keep this line"}},
				messageprofiles.Block{ID: "buttons", Kind: "buttons"})
			ch := channelName(mk)
			p := &Presentation{Language: "en", SnoozeDurations: []int64{3600, 7200},
				Layouts:  map[string]routing.MessageLayout{ch: routing.DefaultMessageLayout()},
				Channels: map[string]messageprofiles.Channel{ch: {Blocks: in.Blocks}}}
			r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) { return p, nil })
			var before Message
			for i, host := range []string{"", "https://lookup", ""} {
				store.host = host
				src, err := r.Load(t.Context(), nil, g.ID)
				if err != nil {
					t.Fatal(err)
				}
				var got Rendered
				if custom == "template" {
					a := &ProfileAttempt{src: src, results: map[templatePart]templateResult{}}
					got, err = r.ProfileRoot(t.Context(), nil, a, mk)
				} else {
					got, err = r.RootWithoutAttempt(t.Context(), nil, src, mk)
				}
				m := got.Message
				if err != nil || m.Body == nil || strings.Count(m.Body.Text, "Keep this line") != 1 || strings.Contains(m.Body.Text, "pod-2") || strings.Contains(m.Body.Text, "hidden") || !strings.Contains(m.Body.Text, "pod-10") || strings.Contains(m.Body.Text, "https://lookup/pod-10") != (i == 1) {
					t.Fatalf("%s %s %d: %+v %v", mk, custom, i, m.Body, err)
				}
				if mk == MarkupCommonMark || mk == MarkupMrkdwn {
					if !slices.Equal(m.SnoozeSeconds, p.SnoozeDurations) || !strings.Contains(CommandsLine(m, false), "snooze 1h") || !strings.Contains(CommandsLine(m, true), "snooze 1h") {
						t.Fatalf("%s %s commands: %s", mk, custom, CommandsLine(m, false))
					}
				} else if len(m.SnoozeSeconds) > 0 {
					t.Fatalf("changed %s state", mk)
				}
				if i == 0 {
					before = m
					continue
				}
				if i == 1 {
					if len(m.Blocks[1].Rows) != 1 || len(m.Blocks[1].Rows[0].Links) != 1 {
						t.Fatalf("missing named link: %+v", m.Blocks[1])
					}
					m.Blocks[1].Rows[0].Links = nil
					m.Body.Text = before.Body.Text
				}
				if !reflect.DeepEqual(m, before) {
					t.Fatalf("%s %s changed surrounding blocks: %+v -> %+v", mk, custom, before, m)
				}
			}
		}
	}
}

func TestProfileLinksDesiredState(t *testing.T) {
	g := linkSample()
	r, store := linkRenderer(t, &fakeQueries{group: g})
	in := linkRequest(g, "label")
	state := func(first string) string {
		t.Helper()
		out := mustLinkPreview(t, r, in)
		raw, err := json.Marshal(out.Message)
		if err != nil || strings.Contains(string(raw), first) || strings.Contains(string(raw), firstRule) || strings.Contains(string(raw), secondRule) || out.Sections[2].Links.Items[0].Name != first {
			t.Fatalf("editor metadata in Desired state: %s %v", raw, err)
		}
		return string(raw)
	}
	old := state("Logs")
	store.rules[0].Name = "Hidden"
	if state("Hidden") != old {
		t.Fatal("an invisible rename changed the payload")
	}
	store.rules[1].Name = "Visible"
	if next := state("Hidden"); next == old || !strings.Contains(next, "Visible") {
		t.Fatal("a visible rename did not change the payload")
	}
}

func TestProfileLinkPositionDesiredState(t *testing.T) {
	g := linkSample()
	r, store := linkRenderer(t, &fakeQueries{group: g})
	r.links = r.links.(previewRuleService).Service
	store.rules[0].ScopeType = links.ScopeAlertGroup
	store.rules[0].UrlTemplate = "https://inspect.example.org/group"
	var doc messageprofiles.Document
	for i, kind := range []string{"heading", "summary", "description", "information", "labels", "annotations", "links", "alerts", "service", "buttons"} {
		b := messageprofiles.Block{ID: fmt.Sprintf("MB%012d", i), Kind: kind}
		switch kind {
		case "annotations":
			b.Settings = map[string]any{"enabled": false}
		case "links":
			b.Settings = map[string]any{"placement": "beside_alert"}
		case "alerts":
			b.Settings = map[string]any{"labels": []string{"pod"}}
		}
		doc.Blocks = append(doc.Blocks, b)
	}
	pins, err := messageprofiles.Freeze(doc, messageprofiles.Differences{}, []string{firstRule})
	if err != nil || pins["telegram"].LinkPosition == nil {
		t.Fatalf("missing private link position: %v", err)
	}
	p := &Presentation{Language: "en", Channels: pins}
	r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) { return p, nil })
	render := func() []byte {
		t.Helper()
		src, err := r.Load(t.Context(), nil, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		out, err := r.RootWithoutAttempt(t.Context(), nil, src, MarkupHTML)
		if err != nil {
			t.Fatal(err)
		}
		body := out.Message.Text()
		link := strings.Index(body, "https://inspect.example.org/group")
		if link < 0 || strings.Index(body, "pod-2") <= link {
			t.Fatalf("group link outside its block: %s", body)
		}
		raw, err := json.Marshal(out.Message)
		if err != nil || strings.Contains(string(raw), "link_position") {
			t.Fatalf("position leaked: %s %v", raw, err)
		}
		return raw
	}
	with := render()
	channel := pins["telegram"]
	channel.LinkPosition = nil
	pins["telegram"] = channel
	if without := render(); !slices.Equal(with, without) || sha256.Sum256(with) != sha256.Sum256(without) {
		t.Fatal("the private binding changed Desired state")
	}
}

func TestProfileLinksOutsideTemplateSample(t *testing.T) {
	g := source("firing", ReadAlerts+1)
	snapshot := make([]map[string]any, len(g.Alerts))
	for i := range g.Alerts {
		a := &g.Alerts[i]
		a.Firing, a.AlertID, a.Episode = true, int64(i+1), 1
		a.Labels["node"] = a.Labels["pod"]
		if i == ReadAlerts {
			a.GeneratorURL, a.Episode = "https://source/p1001", 2
		}
		snapshot[i] = map[string]any{"status": "firing", "labels": a.Labels, "startsAt": a.StartsAt, "generatorURL": a.GeneratorURL, "fingerprint": a.Fingerprint}
	}
	raw, err := json.Marshal(map[string]any{"receiver": "lab", "status": "firing", "alerts": snapshot})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeQueries{group: g, snapshots: [][]byte{raw}}
	r, store := linkRenderer(t, f)
	store.rules[0].UrlTemplate = "https://logs/{{ .Labels.node }}/{{ len .Alerts }}"
	in := linkRequest(g, "label")
	in.Blocks[1].Settings = map[string]any{"order": "oldest", "limit": 1, "labels": []string{"pod"}}
	in.Blocks[2].Settings["rules"] = []string{firstRule, secondRule}
	check := func(text string, n int) {
		t.Helper()
		for _, link := range []string{fmt.Sprintf("https://logs/p1001/%d", n), "https://graph/p1001", "https://source/p1001"} {
			if strings.Count(text, link) != 1 {
				t.Fatalf("missing %s in %s", link, text)
			}
		}
	}
	for _, kind := range []string{"group", "snapshot", "refire"} {
		in.AlertGroupID, in.SnapshotID = g.PublicID, ""
		n := ReadAlerts
		switch kind {
		case "snapshot":
			in.AlertGroupID, in.SnapshotID = "", "SS000000000000"
		case "refire":
			old := g.Alerts[ReadAlerts]
			old.Episode, old.superseded, old.Firing = 1, true, false
			old.Labels = map[string]string{"pod": "p1001", "node": "retired"}
			old.GeneratorURL = "https://source/retired"
			g.Alerts = append([]SourceAlert{old}, g.Alerts...)
			g.TotalAlerts++
			n--
		}
		out := mustLinkPreview(t, r, in)
		items := out.Sections[2].Links.Items
		if len(items) != 3 || !items[0].Inline || items[1].Inline || items[2].Kind != links.KindSource || strings.Contains(out.Output, "retired") {
			t.Fatalf("%s: %+v %s", kind, items, out.Output)
		}
		check(out.Output, n)
	}
	p := &Presentation{Language: "en", Channels: map[string]messageprofiles.Channel{"mattermost": {Blocks: in.Blocks}}}
	r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) { return p, nil })
	r.links = r.links.(previewRuleService).Service
	src, err := r.Load(t.Context(), nil, g.ID)
	if err != nil || len(src.Alerts) != ReadAlerts {
		t.Fatalf("template context changed: %v", err)
	}
	got, err := r.RootWithoutAttempt(t.Context(), nil, src, MarkupMarkdown)
	if err != nil || got.Message.Blocks[1].Rows[0].Episode != 2 {
		t.Fatalf("missing latest episode: %+v %v", got, err)
	}
	check(got.Message.Body.Text, ReadAlerts-1)
}

func TestProfileLinksLegacyEpisodes(t *testing.T) {
	g := linkSample()
	old := g.Alerts[0]
	old.Firing, old.superseded, old.Episode = false, true, 1
	old.Annotations = map[string]string{"runbook_url": "https://manual/retired"}
	g.Alerts = append(g.Alerts, old)
	g.TotalAlerts++
	r, store := linkRenderer(t, &fakeQueries{group: g})
	r.links = r.links.(previewRuleService).Service
	for i, part := range []string{"logs", "graph"} {
		store.rules[i].UrlTemplate = `{{ lookup "hosts" .Labels.cluster "address" }}/` + part + "/{{ .Labels.node }}"
	}
	in := linkRequest(g, "shared")
	in.Blocks[2].Settings["rules"] = []string{firstRule, secondRule}
	p := &Presentation{Language: "en", Legacy: true, InstanceLabels: []string{"pod"}, Channels: map[string]messageprofiles.Channel{"mattermost": {Blocks: in.Blocks}}}
	r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) { return p, nil })
	render := func() Message {
		t.Helper()
		src, err := r.Load(t.Context(), nil, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.RootWithoutAttempt(t.Context(), nil, src, MarkupMarkdown)
		if err != nil || len(r.Data(src).Alerts) != len(g.Alerts) || strings.Contains(got.Message.Text(), "retired") {
			t.Fatalf("template context or links: %+v %v", got, err)
		}
		return got.Message
	}
	checkPair := func() {
		t.Helper()
		m := render()
		if a := m.AlertsLine; a == nil || a.Total != 2 || !slices.Equal(a.Values, []AlertValue{{Value: "pod-2"}, {Value: "pod-10"}}) {
			t.Fatalf("refire duplicated or equal fingerprint dropped: %+v", a)
		}
	}
	checkPair()
	store.host = "https://lookup"
	checkPair()
	if got := render().Links[1:]; !slices.Equal(got, []Link{
		{Text: "Logs: pod-10", URL: "https://lookup/logs/east"},
		{Text: "Logs: pod-2", URL: "https://lookup/logs/west"},
		{Text: "Graph: pod-10", URL: "https://lookup/graph/east"},
		{Text: "Graph: pod-2", URL: "https://lookup/graph/west"},
	}) {
		t.Fatalf("C-38 link line: %+v", got)
	}
	p.Exclusions = []string{"pod"}
	if m := render(); strings.Contains(m.Text(), "pod-") || !strings.Contains(m.Text(), "https://lookup/logs/east") {
		t.Fatalf("filtered label in caption: %s", m.Text())
	}
	p.Exclusions = nil
	// A move excludes the latest episode in SQL. Its predecessor stays
	// in .Alerts for a legacy template but never reappears in Compact.
	g.Alerts = g.Alerts[1:]
	g.TotalAlerts--
	for _, host := range []string{"https://lookup", ""} {
		store.host = host
		if m := render(); m.AlertsLine != nil || strings.Contains(m.Text(), "pod-10") || strings.Contains(m.Text(), "/east") {
			t.Fatalf("moved episode returned: %+v", m)
		}
	}
}

func TestProfileLinksBeyondSampleOwnership(t *testing.T) {
	for _, aggregate := range []bool{false, true} {
		n, key := ReadAlerts+2, "pod"
		if aggregate {
			n, key = ReadAlerts+1, "node"
		}
		g := source("firing", n)
		snapshot := make([]map[string]any, n)
		for i := range g.Alerts {
			a := &g.Alerts[i]
			a.AlertID, a.Episode, a.Firing = int64(i+1), 1, true
			a.Labels["node"] = "A"
			if i >= ReadAlerts {
				a.Labels["node"] = "B"
				if !aggregate {
					a.Labels["pod"] = "shared"
					if i == ReadAlerts+1 {
						a.Labels["node"] = "C"
					}
				}
			}
			snapshot[i] = map[string]any{"status": "firing", "labels": a.Labels, "startsAt": a.StartsAt, "fingerprint": a.Fingerprint}
		}
		raw, err := json.Marshal(map[string]any{"receiver": "lab", "status": "firing", "alerts": snapshot})
		if err != nil {
			t.Fatal(err)
		}
		f := &fakeQueries{group: g, snapshots: [][]byte{raw}}
		r, store := linkRenderer(t, f)
		for i, host := range []string{"logs", "graph"} {
			store.rules[i].ScopeLabel.String = key
			store.rules[i].UrlTemplate = "https://" + host + "/{{ .Labels.node }}/{{ .Labels.pod }}/{{ len .Alerts }}"
		}
		in := linkRequest(g, "label")
		list := map[string]any{"order": "oldest", "limit": 1, "labels": []string{"pod"}}
		in.Blocks[1].Settings = list
		in.Blocks[2].Settings["rules"] = []string{firstRule, secondRule}
		s := map[string]any{"labels": []string{"node"}, "distinct_values": "unique"}
		if aggregate {
			list["order"] = "newest"
			in.Blocks = append(in.Blocks, messageprofiles.Block{ID: "values", Kind: "labels", Settings: s})
		}
		check := func(got ProfilePreview) {
			t.Helper()
			items := got.Sections[2].Links.Items
			if aggregate {
				if len(items) != 4 || items[1].BlockID != "values" || items[1].RowIndex != nil || *items[1].ValueIndex != 1 ||
					items[1].Href != "https://logs/B/p1001/1000" || items[3].Href != "https://graph/B/p1001/1000" ||
					!items[1].Inline || items[3].Inline || !strings.Contains(got.Sections[3].Output, items[1].Href) || !strings.Contains(got.Sections[3].Output, items[3].Href) {
					t.Fatalf("aggregate lost its first owner: %+v %s", items, got.Output)
				}
				return
			}
			if list["limit"] == 1 {
				if len(items) != 0 || !strings.Contains(got.Output, "shared") {
					t.Fatalf("hidden owner transferred a URL: %+v %s", items, got.Output)
				}
				return
			}
			lines := got.Sections[1].Alerts.Rows
			if len(items) != 2 || len(lines) != 2 || *items[0].RowIndex != 1 || *items[1].RowIndex != 1 ||
				strings.Contains(lines[0].Output, "https://") || !strings.Contains(lines[1].Output, "https://logs/B/shared/1000") ||
				!strings.Contains(lines[1].Output, "https://graph/B/shared/1000") {
				t.Fatalf("display order chose the owner: %+v %s", items, got.Output)
			}
		}
		for _, snapshot := range []bool{false, true} {
			in.AlertGroupID, in.SnapshotID = g.PublicID, ""
			if snapshot {
				in.AlertGroupID, in.SnapshotID = "", "SS000000000000"
			}
			f.ownerReads = nil
			list["limit"] = 1
			check(mustLinkPreview(t, r, in))
			if snapshot {
				if len(f.ownerReads) != 0 {
					t.Fatal("queried membership for a Stored Snapshot")
				}
			} else {
				want := `[{"key":"pod","value":"shared"}]`
				if aggregate {
					want = `[{"key":"node","value":"B"}]`
				}
				if len(f.ownerReads) != 1 || string(f.ownerReads[0].Pairs) != want || f.ownerReads[0].OrgID != r.orgID || f.ownerReads[0].AlertGroupID != g.ID {
					t.Fatalf("owner batch: %+v", f.ownerReads)
				}
			}
			if !aggregate {
				list["limit"] = 2
				check(mustLinkPreview(t, r, in))
			}
		}
		in.AlertGroupID, in.SnapshotID = g.PublicID, ""
		if aggregate {
			f.ownerReads = nil
			for k, v := range map[string]any{"enabled": false, "distinct_limit": 1, "exclude": []string{"node"}, "distinct_values": "count"} {
				old := s[k]
				s[k] = v
				mustLinkPreview(t, r, in)
				if len(f.ownerReads) != 0 {
					t.Fatalf("read hidden owner for %s", k)
				}
				s[k] = old
			}
		}
		f.fail["ListProfileLinkOwners"] = errBoom
		if got, err := r.PreviewProfile(t.Context(), in); err == nil || got.Output != "" {
			t.Fatalf("partial output on owner failure: %v %s", err, got.Output)
		}
		delete(f.fail, "ListProfileLinkOwners")
		r.links = r.links.(previewRuleService).Service
		p := &Presentation{Language: "en", Channels: map[string]messageprofiles.Channel{"mattermost": {Blocks: in.Blocks}}}
		r.SetPinnedPresentations(func(context.Context, DBTX, int64) (*Presentation, error) { return p, nil })
		src, err := r.Load(t.Context(), nil, g.ID)
		if err != nil {
			t.Fatal(err)
		}
		out, err := r.RootWithoutAttempt(t.Context(), nil, src, MarkupMarkdown)
		want := "/B/shared/1000"
		if aggregate {
			want = "/B/p1001/1000"
		}
		if err != nil || out.Message.Body == nil || strings.Count(out.Message.Body.Text, want) != 2 || strings.Contains(out.Message.Body.Text, "/C/shared") {
			t.Fatalf("pinned links: %+v %v", out.Message.Body, err)
		}
		reads, owners := store.reads, len(f.ownerReads)
		m := out.Message
		for _, shrink := range []bool{true, false, true} {
			calls := 0
			target := ProfileRequest{NativePayload: func(view ProfilePreview) ProfilePayload {
				calls++
				body := view.Message.ProfileBody(MarkupMarkdown)
				if shrink && strings.Contains(body, want) {
					body += strings.Repeat("x", 16384)
				}
				return ProfilePayload{Body: body}
			}}
			visible, budget, err := restoreProfile(t, m).ProjectProfile(target)
			if err != nil || !budget.Fits || visible.Body == nil || calls < 1 {
				t.Fatalf("owner projection: %v %+v", err, budget)
			}
			expected := 2
			if shrink {
				expected = 0
				if calls < 2 {
					t.Fatal("did not measure a reduction")
				}
			}
			if strings.Count(visible.Body.Text, want) != expected || strings.Contains(visible.Body.Text, "/C/shared") ||
				store.reads != reads || len(f.ownerReads) != owners {
				t.Fatalf("wrong link owner or additional reads: %s", visible.Body.Text)
			}
			m = visible
		}
	}
}

func TestProfileLinksProjected3000(t *testing.T) {
	g, in := sharedLinkSample()
	r, store := linkRenderer(t, &fakeQueries{group: g})
	r.links = r.links.(previewRuleService).Service
	set, err := r.readProfileLinks(t.Context(), nil, profileLabels{src: g}, in.Blocks, false)
	if err != nil || len(set.Links) != 3000 {
		t.Fatalf("expected 3000 candidates: %v", err)
	}
	all := slices.Clone(set.Links)
	in.links, in.prepare = set, true
	frame, _ := r.frame(g, "en", false, LayoutSettings{})
	m := r.renderProfile(ProfilePreview{}, g, in, profileData{}, settings{}, frame).Message
	var first []ProfileLink
	for i, extra := range []int{0, 2500, 0} {
		calls := 0
		prefix := strings.Repeat("x", extra)
		target := ProfileRequest{NativePayload: func(view ProfilePreview) ProfilePayload {
			calls++
			return ProfilePayload{Body: prefix + view.Message.ProfileBody(MarkupHTML)}
		}}
		visible, budget, err := restoreProfile(t, m).ProjectProfile(target)
		if err != nil || !budget.Fits || len(visible.Blocks) < 2 || calls > 16 || store.reads != 0 {
			t.Fatalf("projection %d: %v %+v, %d measurements, %d reads", i, err, budget, calls, store.reads)
		}
		kept := visible.Blocks[1].Links
		if len(kept) == 0 || len(kept) >= len(all) || i == 1 && len(kept) >= len(first) ||
			i == 2 && !slices.Equal(kept, first) {
			t.Fatalf("projection %d kept %d links, initial %d", i, len(kept), len(first))
		}
		for j, link := range kept {
			if link.Href != all[j].URL {
				t.Fatalf("link %d: got %s, want %s", j, link.Href, all[j].URL)
			}
		}
		if i == 0 {
			first = slices.Clone(kept)
		}
		t.Logf("projection %d kept %d of %d links in %d measurements", i, len(kept), len(all), calls)
		m = visible
	}
}
