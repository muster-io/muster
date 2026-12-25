// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package links

import (
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muster-io/muster/internal/links/dbgen"
	"github.com/muster-io/muster/internal/metrics"
	"github.com/muster-io/muster/internal/templates"
)

// highLatency is the Alert Group of the story's verification: alert a with a runbook and a generatorURL, alert b with
// a pod and a javascript: runbook, both in cluster prod and namespace api.
func highLatency() Input {
	a := templates.Alert{Status: templates.StatusFiring,
		Labels:       templates.KV{"alertname": "HighLatency", "cluster": "prod", "namespace": "api"},
		Annotations:  templates.KV{"runbook_url": "https://wiki.example.org/latency"},
		GeneratorURL: "http://prometheus:9090/graph?g0.expr=up%3D%3D0", Fingerprint: "a"}
	b := templates.Alert{Status: templates.StatusFiring,
		Labels:      templates.KV{"alertname": "HighLatency", "cluster": "prod", "namespace": "api", "pod": "b"},
		Annotations: templates.KV{"runbook_url": "javascript:alert(1)"}, Fingerprint: "b"}
	return Input{Group: "AGAAAAAAAAAAAA", Route: "RTAAAAAAAAAAAA", Data: templates.Data{Status: templates.StatusFiring,
		Alerts:       templates.Alerts{b, a},
		CommonLabels: templates.KV{"alertname": "HighLatency", "cluster": "prod", "namespace": "api"}}}
}

// tx stands for the transaction of a render; the Service reads the fake through it.
type tx struct{ DBTX }

func exploreURL(address, uid, expr string) string {
	panes := `{"muster":{"datasource":"` + uid + `","queries":[{"refId":"A","expr":"` + expr +
		`","datasource":{"type":"prometheus","uid":"` + uid + `"}}],"range":{"from":"now-1h","to":"now"}}}`
	return address + "/explore?schemaVersion=1&orgId=1&panes=" + url.QueryEscape(panes)
}

func names(ls []Link) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.Name + " " + l.URL
	}
	return out
}

// TestEvaluate (C-12.FR-9, C-12.AC-1, C-12.AC-6): the matching rules yield their links in order — Explore through the
// Lookup table, Dashboard through lookup — then Runbook, Dashboard and Source; a javascript: runbook yields nothing,
// the failing rule is left out, counted at every failure and logged once.
func TestEvaluate(t *testing.T) {
	ctx := t.Context()
	f := newFake()
	s, log := newService(t, f)
	if err := EnsureExplore(ctx, f, orgID, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateTable(ctx, by, grafana()); err != nil {
		t.Fatal(err)
	}
	dash, err := s.CreateRule(ctx, by, dashboard())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRule(ctx, by, RuleInput{Name: "Broken", Scope: Scope{Type: ScopeAlertGroup},
		URLTemplate: `https://x.example.org/{{ if eq .Labels.namespace "api" }}{{ (index .Alerts 5).Labels.pod }}{{ end }}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRule(ctx, by, RuleInput{Name: "Elsewhere", Scope: Scope{Type: ScopeAlertGroup},
		Matchers: []Matcher{{Label: "pod", Op: "=", Value: "b"}}, URLTemplate: "https://never.example.org"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRule(ctx, by, RuleInput{Name: "Not http", Scope: Scope{Type: ScopeAlertGroup},
		URLTemplate: "javascript:alert({{ .Labels.cluster }})"}); err != nil {
		t.Fatal(err)
	}
	in := highLatency()
	before := metrics.TemplateErrors.With(in.Route, "", "link_rule").Get()
	got, err := s.Evaluate(ctx, nil, in)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Explore " + exploreURL("https://grafana.example.org", "PROM1", "up==0"),
		"Dashboard https://grafana.example.org/d/latency?var-ns=api",
		"Runbook https://wiki.example.org/latency",
		"Source http://prometheus:9090/graph?g0.expr=up%3D%3D0",
	}
	if strings.Join(names(got), "\n") != strings.Join(want, "\n") {
		t.Fatalf("links\n%s\nwant\n%s", strings.Join(names(got), "\n"), strings.Join(want, "\n"))
	}
	if got[0].Kind != KindRule || got[0].Rule != f.rules[0].PublicID || got[1].Kind != KindRule ||
		got[1].Rule != dash.PublicID || got[2].Kind != KindRunbook || got[2].Rule != "" || got[3].Kind != KindSource ||
		got[3].Rule != "" {
		t.Errorf("kinds and rules %+v", got)
	}
	if _, err := s.Evaluate(ctx, nil, in); err != nil {
		t.Fatal(err)
	}
	if d := metrics.TemplateErrors.With(in.Route, "", "link_rule").Get() - before; d != 2 {
		t.Errorf("muster_template_errors_total grew by %d, want 2", d)
	}
	if n := strings.Count(log.String(), `"event":"link_rule_failed"`); n != 1 ||
		!strings.Contains(log.String(), `"group":"AGAAAAAAAAAAAA"`) {
		t.Errorf("link_rule_failed logged %d times: %s", n, log.String())
	}
	sample := in
	sample.Group, sample.Route = "", ""
	if _, err := s.Evaluate(ctx, nil, sample); err != nil ||
		metrics.TemplateErrors.With(in.Route, "", "link_rule").Get()-before != 2 {
		t.Errorf("a sample is not counted: %v", err)
	}
}

// TestEvaluateWithoutTable: without the Lookup table, its row or the expression, Explore and the Dashboard rule yield
// no link and no error; a dashboard_url annotation and the environment label are used.
func TestEvaluateWithoutTable(t *testing.T) {
	ctx := t.Context()
	f := newFake()
	s, log := newService(t, f)
	if err := EnsureExplore(ctx, f, orgID, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRule(ctx, by, dashboard()); err != nil {
		t.Fatal(err)
	}
	in := highLatency()
	in.Data.Alerts[0].Annotations["dashboard_url"] = "https://dash.example.org/x"
	before := metrics.TemplateErrors.With(in.Route, "", "link_rule").Get()
	got, err := s.Evaluate(ctx, nil, in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names(got), "|") != "Runbook https://wiki.example.org/latency|Dashboard https://dash.example.org/x|"+
		"Source http://prometheus:9090/graph?g0.expr=up%3D%3D0" {
		t.Errorf("links %v", names(got))
	}
	if metrics.TemplateErrors.With(in.Route, "", "link_rule").Get() != before || strings.Contains(log.String(),
		"link_rule_failed") {
		t.Error("a missing table is no error")
	}
	// The environment label wins over the cluster; a row without datasource_uid yields no Explore link.
	if _, err := s.CreateTable(ctx, by, TableInput{Name: ExploreTable, Columns: []string{"address", "datasource_uid"},
		Entries: []Entry{
			{Key: "staging", Values: map[string]string{"address": "https://stage.example.org/", "datasource_uid": "S1"}},
			{Key: "prod", Values: map[string]string{"address": "https://grafana.example.org", "datasource_uid": ""}},
		}}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Evaluate(ctx, nil, in)
	if strings.Contains(strings.Join(names(got), "|"), "Explore") {
		t.Errorf("no data source, no Explore: %v", names(got))
	}
	in.Data.CommonLabels["environment"] = "staging"
	got, _ = s.Evaluate(ctx, nil, in)
	if names(got)[0] != "Explore "+exploreURL("https://stage.example.org", "S1", "up==0") {
		t.Errorf("by environment: %v", names(got))
	}
	// Without a firing Alert with an expression there is no Explore link and no Source.
	for i := range in.Data.Alerts {
		in.Data.Alerts[i].GeneratorURL = "http://prometheus:9090/graph?g1.expr=x"
	}
	got, _ = s.Evaluate(ctx, nil, in)
	if strings.Contains(strings.Join(names(got), "|"), "Explore") {
		t.Errorf("no expression, no Explore: %v", names(got))
	}
	in.Data.Alerts[1].Status = templates.StatusResolved
	in.Data.Alerts[0].Status = templates.StatusResolved
	got, _ = s.Evaluate(ctx, nil, in)
	if strings.Contains(strings.Join(names(got), "|"), "Source") {
		t.Errorf("no firing Alert, no Source: %v", names(got))
	}
}

// TestEvaluateExploreWithoutKey: with the Lookup table "grafana", an Alert Group without the environment and the
// cluster label gets no Explore link, no error, no count and no log line, while the same Alert Group with the
// environment label gets its link; a rule that passes the missing label to lookup, as the previous built-in template
// does, reads an empty key and gives no link, no count and no log line either (C-12.FR-9).
func TestEvaluateExploreWithoutKey(t *testing.T) {
	ctx := t.Context()
	f := newFake()
	s, log := newService(t, f)
	if err := EnsureExplore(ctx, f, orgID, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateTable(ctx, by, grafana()); err != nil {
		t.Fatal(err)
	}
	in := highLatency()
	delete(in.Data.CommonLabels, "cluster")
	for _, a := range in.Data.Alerts {
		delete(a.Labels, "cluster")
	}
	before := metrics.TemplateErrors.With(in.Route, "", "link_rule").Get()
	got, err := s.Evaluate(ctx, nil, in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names(got), "|") != "Runbook https://wiki.example.org/latency|"+
		"Source http://prometheus:9090/graph?g0.expr=up%3D%3D0" {
		t.Errorf("links %v", names(got))
	}
	if metrics.TemplateErrors.With(in.Route, "", "link_rule").Get() != before ||
		strings.Contains(log.String(), "link_rule_failed") {
		t.Errorf("a missing label is no error: %s", log.String())
	}
	in.Data.CommonLabels["environment"] = "dev"
	got, err = s.Evaluate(ctx, nil, in)
	if err != nil || len(got) == 0 ||
		names(got)[0] != "Explore "+exploreURL("https://dev.example.org", "PROM2", "up==0") {
		t.Errorf("by environment: %v %v", names(got), err)
	}
	delete(in.Data.CommonLabels, "environment")
	old, err := s.CreateRule(ctx, by, RuleInput{Name: "Old Explore", Scope: Scope{Type: ScopeAlertGroup},
		URLTemplate: previousExploreTemplates[0]})
	if err != nil {
		t.Fatal(err)
	}
	got, err = s.Evaluate(ctx, nil, in)
	if err != nil || strings.Contains(strings.Join(names(got), "|"), "Explore") {
		t.Errorf("links %v %v", names(got), err)
	}
	if d := metrics.TemplateErrors.With(in.Route, "", "link_rule").Get() - before; d != 0 {
		t.Errorf("muster_template_errors_total grew by %d, want 0", d)
	}
	if strings.Contains(log.String(), "link_rule_failed") || strings.Contains(log.String(), `"link_rule":"`+old.PublicID+`"`) {
		t.Errorf("a missing label is no error: %s", log.String())
	}
}

// TestLinkRuleMissingLabel: a Link rule of C-12.FR-9's kind, reading a Lookup table keyed by a label, is saved while
// the recent Stored Snapshots lack the label; an Alert Group without it gets no link, no error, no count and no log
// line, and one with it gets the URL of its row. A real mistake in the template is still refused at save.
func TestLinkRuleMissingLabel(t *testing.T) {
	ctx := t.Context()
	f := newFake()
	s, log := newService(t, f)
	f.snapshots = [][]byte{webhook(`{"alertname":"DiskFull","namespace":"api"}`),
		webhook(`{"alertname":"HighLatency","namespace":"shop"}`)}
	if _, err := s.CreateTable(ctx, by, TableInput{Name: "dashboards", Columns: []string{"url"},
		Entries: []Entry{{Key: "prod", Values: map[string]string{"url": "https://grafana.example.org/d/abc123/prod"}}},
	}); err != nil {
		t.Fatal(err)
	}
	rule := RuleInput{Name: "Dashboard", Scope: Scope{Type: ScopeAlertGroup},
		URLTemplate: `{{ lookup "dashboards" .Labels.cluster "url" }}`}
	created, err := s.CreateRule(ctx, by, rule)
	if err != nil {
		t.Fatalf("the save is refused: %v", err)
	}
	in := highLatency()
	delete(in.Data.CommonLabels, "cluster")
	for _, a := range in.Data.Alerts {
		delete(a.Labels, "cluster")
	}
	before := metrics.TemplateErrors.With(in.Route, "", "link_rule").Get()
	got, err := s.Evaluate(ctx, nil, in)
	if err != nil || strings.Contains(strings.Join(names(got), "|"), "Dashboard") {
		t.Errorf("without the label: %v %v", names(got), err)
	}
	if metrics.TemplateErrors.With(in.Route, "", "link_rule").Get() != before ||
		strings.Contains(log.String(), "link_rule_failed") || strings.Contains(log.String(), `"link_rule":"`+created.PublicID+`"`) {
		t.Errorf("a missing label is no error: %s", log.String())
	}
	in.Data.CommonLabels["cluster"] = "prod"
	got, err = s.Evaluate(ctx, nil, in)
	if err != nil || !slices.Contains(names(got), "Dashboard https://grafana.example.org/d/abc123/prod") {
		t.Errorf("with the label: %v %v", names(got), err)
	}
	for src, code := range map[string]string{
		`{{ lookup "dashboards" .Lables.cluster "url" }}`:  CodeTemplateSyntax,
		`{{ lookup "dashboards" .Labels.cluster }}`:        CodeTemplateSyntax,
		`{{ lookup "dashboards" .Labels.cluster "url"`:     CodeTemplateSyntax,
		`{{ lookups "dashboards" .Labels.cluster "url" }}`: CodeUnknownFunction,
	} {
		rule.Name, rule.URLTemplate = "Broken", src
		if _, err := s.CreateRule(ctx, by, rule); fieldError(t, err).Code != code {
			t.Errorf("%s: %v, want %s", src, err, code)
		}
	}
}

// TestEvaluateGrafanaAlert: an Alert Group of an Alert from Grafana links to the rule's page in Grafana, its
// generatorURL, as Source; the built-in Explore rule, with a row of the Lookup table "grafana" for the Alert Group's
// cluster, writes no link, because the URL has no g0.expr, and counts no template error and logs nothing.
func TestEvaluateGrafanaAlert(t *testing.T) {
	ctx := t.Context()
	f := newFake()
	s, log := newService(t, f)
	if err := EnsureExplore(ctx, f, orgID, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateTable(ctx, by, grafana()); err != nil {
		t.Fatal(err)
	}
	const page = "http://grafana.example.org/alerting/grafana/spike-cpu/view?orgId=1"
	labels := templates.KV{"alertname": "SpikeCPU", "grafana_folder": "Checks", "host": "a", "cluster": "prod"}
	in := Input{Group: "AGAAAAAAAAAAAA", Route: "RTAAAAAAAAAAAA", Data: templates.Data{Status: templates.StatusFiring,
		Alerts: templates.Alerts{{Status: templates.StatusFiring, Labels: labels, GeneratorURL: page,
			Fingerprint: "e0cc16b5c391be24"}},
		CommonLabels: labels}}
	before := metrics.TemplateErrors.With(in.Route, "", "link_rule").Get()
	got, err := s.Evaluate(ctx, nil, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != KindSource || got[0].URL != page {
		t.Errorf("links %v", names(got))
	}
	if metrics.TemplateErrors.With(in.Route, "", "link_rule").Get() != before ||
		strings.Contains(log.String(), "link_rule_failed") {
		t.Errorf("the Explore rule failed: %s", log.String())
	}
}

// TestEvaluateLabelValue: a rule of the scope label_value yields one link per distinct value of its label among the
// Alerts, with the labels of the first Alert carrying it.
func TestEvaluateLabelValue(t *testing.T) {
	ctx := t.Context()
	f := newFake()
	s, _ := newService(t, f)
	logs, err := s.CreateRule(ctx, by, RuleInput{Name: "Logs", Scope: Scope{Type: ScopeLabelValue, Label: "pod"},
		URLTemplate: "https://logs.example.org/{{ .Labels.namespace }}/{{ .Value }}"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateRule(ctx, by, RuleInput{Name: "Empty", Scope: Scope{Type: ScopeLabelValue, Label: "pod"},
		URLTemplate: "{{ if eq .Value \"p1\" }}https://e.example.org{{ end }}"}); err != nil {
		t.Fatal(err)
	}
	alert := func(pod, ns string) templates.Alert {
		return templates.Alert{Status: templates.StatusFiring, Labels: templates.KV{"pod": pod, "namespace": ns}}
	}
	in := Input{Data: templates.Data{Alerts: templates.Alerts{alert("p1", "a"), alert("p2", "b"), alert("p1", "c"),
		alert("", "d")}}}
	got, err := s.Evaluate(ctx, nil, in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names(got), "|") != "Logs: p1 https://logs.example.org/a/p1|Logs: p2 https://logs.example.org/b/p2|"+
		"Empty: p1 https://e.example.org" {
		t.Errorf("links %v", names(got))
	}
	if got[0].Kind != KindRule || got[0].Rule != logs.PublicID || got[1].Rule != logs.PublicID {
		t.Errorf("a label_value link names its rule: %+v", got)
	}
}

// TestForGroup: getAlertGroup's links are computed from the Alert Group and its Alerts as read.
func TestForGroup(t *testing.T) {
	ctx := t.Context()
	f := newFake()
	s, _ := newService(t, f)
	if _, err := s.ForGroup(ctx, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("no alert group: %v", err)
	}
	if _, err := s.CreateRule(ctx, by, RuleInput{Name: "Group", Scope: Scope{Type: ScopeAlertGroup},
		URLTemplate: "{{ .AlertGroup.URL }}?n={{ .AlertGroup.Number }}&s={{ .Status }}&t={{ (index .Alerts 1).StartsAt.Format \"15:04\" }}"}); err != nil {
		t.Fatal(err)
	}
	f.group = &dbgen.GetLinkGroupRow{ID: 1, PublicID: "AGAAAAAAAAAAAA", Number: 7, Title: "HighLatency",
		Status: "firing", GroupKeyValues: []byte(`{"alertname":"HighLatency"}`), CommonLabels: []byte(`{"cluster":"prod"}`),
		CommonAnnotations: []byte(`{}`), CreatedAt: t0, RoutePublicID: "RTAAAAAAAAAAAA", TimeZone: "Europe/Moscow"}
	f.alerts = []dbgen.ListLinkAlertsRow{
		{Fingerprint: "a", Labels: []byte(`{"pod":"a"}`), Annotations: []byte(`{"runbook_url":"https://r.example.org"}`),
			StartsAt: t0, State: "firing", GeneratorUrl: pgtype.Text{String: "https://p.example.org/g", Valid: true}},
		{Fingerprint: "b", Labels: []byte(`{"pod":"b"}`), Annotations: []byte(`{}`), StartsAt: t0.Add(-time.Hour),
			State: "resolved", EndedAt: pgtype.Timestamptz{Time: t0, Valid: true}},
	}
	got, err := s.ForGroup(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names(got), "|") != "Group https://muster.example.org/alert-groups/AGAAAAAAAAAAAA?n=7&s=firing&t=14:00|"+
		"Runbook https://r.example.org|Source https://p.example.org/g" {
		t.Errorf("links %v", names(got))
	}
	f.fail["ListLinkAlerts"] = errors.New("boom")
	if _, err := s.ForGroup(ctx, 1); err == nil {
		t.Error("a failing read of the alerts")
	}
	f.fail["GetLinkGroup"] = errors.New("boom")
	if _, err := s.ForGroup(ctx, 1); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("a failing read of the alert group: %v", err)
	}
	f.fail["ListLinkRules"] = errors.New("boom")
	if _, err := s.Evaluate(ctx, nil, highLatency()); err == nil {
		t.Error("a failing read of the rules")
	}
}

// TestRenderURL (C-12.AC-6): the preview of a URL template reads the Lookup tables and returns the output as written,
// or the template's error.
func TestRenderURL(t *testing.T) {
	ctx := t.Context()
	f := newFake()
	s, _ := newService(t, f)
	if _, err := s.CreateTable(ctx, by, grafana()); err != nil {
		t.Fatal(err)
	}
	src := dashboard().URLTemplate
	got, err := s.RenderURL(ctx, tx{}, src, highLatency())
	if err != nil || got != "https://grafana.example.org/d/latency?var-ns=api" {
		t.Errorf("render %q %v", got, err)
	}
	for _, src := range []string{" not a url ", "javascript:alert({{ .Labels.cluster }})"} {
		if got, err := s.RenderURL(ctx, tx{}, src, highLatency()); err != nil || got != "" {
			t.Errorf("%s: %q %v, want no link", src, got, err)
		}
	}
	if _, err := s.RenderURL(ctx, tx{}, "{{ env \"HOME\" }}", highLatency()); err == nil {
		t.Error("an unknown function")
	}
	if _, err := s.RenderURL(ctx, tx{}, "{{ index .Alerts 9 }}", highLatency()); err == nil {
		t.Error("a failing template")
	}
}

// TestSample: a webhook without common labels takes the labels its Alerts share, and is titled by its alertname.
func TestSample(t *testing.T) {
	s, _ := newService(t, newFake())
	d, err := templates.FromWebhook(webhook(`{"alertname":"HighLatency","cluster":"prod"}`))
	if err != nil {
		t.Fatal(err)
	}
	in := s.Sample(d)
	if in.Data.CommonLabels["cluster"] != "prod" || in.Data.AlertGroup.Title != "HighLatency" ||
		in.Data.Status != templates.StatusFiring || in.Data.ExternalURL != "https://muster.example.org" {
		t.Errorf("sample %+v", in.Data)
	}
	if location("Nowhere/City") != time.UTC || location("") != time.UTC {
		t.Error("unknown time zones are UTC")
	}
}

// TestEvaluateProfileSelection separates the current contents of each rule
// from the IDs selected before its condition first matched.
func TestEvaluateProfileSelection(t *testing.T) {
	ctx := t.Context()
	f := newFake()
	s, log := newService(t, f)
	table, err := s.CreateTable(ctx, by, grafana())
	if err != nil {
		t.Fatal(err)
	}
	create := func(in RuleInput) Rule {
		t.Helper()
		v, err := s.CreateRule(ctx, by, in)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	group := create(dashboard())
	rule := RuleInput{Name: "Pods", Matchers: []Matcher{{Label: "cluster", Op: "=", Value: "other"}}, Scope: Scope{Type: ScopeLabelValue, Label: "pod"},
		URLTemplate: `{{ lookup "grafana" .Labels.cluster "address" }}/{{ .Value }}/{{ .Labels.namespace }}`}
	pod := create(rule)
	bad := create(RuleInput{Name: "Broken", Scope: Scope{Type: ScopeAlertGroup}, URLTemplate: `https://example.org/{{ if eq .Labels.namespace "api" }}{{ index .Alerts 42 }}{{ end }}`})
	in := highLatency()
	in.Data.Alerts = append(in.Data.Alerts, templates.Alert{Status: templates.StatusFiring, Labels: templates.KV{"cluster": "prod", "pod": "b", "namespace": "different"}})
	counter := metrics.TemplateErrors.With(in.Route, "", templateKind)
	before := counter.Get()
	eval := func(selection Selection) ProfileResult {
		t.Helper()
		got, err := s.EvaluateProfile(ctx, tx{}, in, selection)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	pinned := Selection{IDs: []string{pod.PublicID, group.PublicID}}
	pinned.Owners = func([]string) (map[string][]LabelOwner, error) {
		t.Fatal("an unmatched or deleted scope requested owners")
		return nil, nil
	}
	if got := eval(pinned); got.Failed || len(got.Links) != 3 || got.Links[0].Index != -1 || got.Links[0].Rule != group.PublicID || got.Links[1].Kind != KindRunbook || got.Links[1].Index != 1 || got.Links[2].Kind != KindSource {
		t.Fatalf("unmatched: %+v", got)
	}
	rule.Matchers[0].Value = "prod"
	if _, err := s.UpdateRule(ctx, by, pod.PublicID, nil, rule); err != nil {
		t.Fatal(err)
	}
	active := pinned
	active.Owners = func(keys []string) (map[string][]LabelOwner, error) {
		if len(keys) != 1 || keys[0] != "pod" {
			t.Fatalf("scope keys %v", keys)
		}
		return nil, nil
	}
	check := func(host string) {
		t.Helper()
		got := eval(active)
		if got.Failed || len(got.Links) != 4 || got.Links[0].Rule != group.PublicID || got.Links[1].Rule != pod.PublicID || got.Links[1].Index != 0 || got.Links[1].Label != "pod" || got.Links[1].Value != "b" || got.Links[1].URL != host+"/b/api" {
			t.Fatalf("label scope: %+v", got)
		}
	}
	check("https://grafana.example.org")
	changed := grafana()
	changed.Entries[0].Values["address"] = "https://other.example.org"
	if _, err := s.UpdateTable(ctx, by, table.PublicID, nil, changed); err != nil {
		t.Fatal(err)
	}
	check("https://other.example.org")
	f.fail["GetLookupCells"] = errors.New("lookup read failure")
	if got := eval(Selection{IDs: []string{pod.PublicID}, Preview: true}); !got.Failed || len(got.Links) != 2 {
		t.Fatalf("lookup failure: %+v", got)
	}
	delete(f.fail, "GetLookupCells")
	if got := eval(Selection{IDs: []string{}, Preview: true}); got.Failed || len(got.Links) != 2 {
		t.Fatalf("no rules: %+v", got)
	}
	if got := eval(Selection{IDs: []string{bad.PublicID}, Preview: true}); !got.Failed || len(got.Links) != 2 || before != counter.Get() || strings.Contains(log.String(), "link_rule_failed") {
		t.Fatalf("preview reported failures: %+v %s", got, log.String())
	}
	if err := s.DeleteRule(ctx, by, pod.PublicID, nil); err != nil {
		t.Fatal(err)
	}
	replacement := create(rule)
	if got := eval(pinned); got.Failed || len(got.Links) != 3 || before != counter.Get() {
		t.Fatalf("old IDs: %+v", got)
	}
	if got := eval(Selection{}); !got.Failed || len(got.Links) != 4 || got.Links[1].Rule != replacement.PublicID || replacement.PublicID == pod.PublicID || counter.Get() != before+1 {
		t.Fatalf("current IDs: %+v", got)
	}
}
