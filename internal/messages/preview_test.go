// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

// fieldNames are the names of the fields of a layout.
func fieldNames(l *MessageLayout) []string {
	if l == nil {
		return nil
	}
	var out []string
	for _, f := range l.Fields {
		out = append(out, f.Name)
	}
	return out
}

// TestPreviewUnsavedLayout is C-38.FR-10, C-38.FR-6 and C-12.FR-5 for the preview: an unsaved layout renders in place
// of the Route's own, in every markup — its fields in its order, its blocks in its order, a hidden block empty — and
// the layout's order is always the four blocks as CommonMark carries them, the hidden one included, also when the
// requested markup is not CommonMark; the buttons are those of the request's set, each with the placeholder of its
// action id and no key; without an unsaved layout the Route's own stored layout applies, and without that Muster's
// default; nothing is written, a failing template included.
func TestPreviewUnsavedLayout(t *testing.T) {
	f := &fakeQueries{group: source("firing", 3)}
	f.group.Alerts[2].Labels["cluster"] = "staging"
	r := withFake(t, f)
	ctx := t.Context()
	l := acLayout()
	l.Order = []string{BlockFields, BlockAlerts, BlockText, BlockLabels}
	l.ShowLabels = false
	set := buttons.Set{Items: []buttons.Item{{Button: "resolve"}}}
	full := []string{BlockFields, BlockAlerts, BlockText, BlockLabels}
	for _, format := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupCommonMark} {
		res, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, RouteID: "RTAAAAAAAAAAA1",
			AlertGroupID: "AGK7M3QX9P2RTA", Format: format, Layout: &l, Buttons: &set})
		if err != nil || !res.Valid || res.Layout == nil || res.Message == nil {
			t.Fatalf("%s = %+v, %v", format, res, err)
		}
		lay := res.Layout
		if !slices.Equal(lay.Order, full) || len(lay.Labels) != 0 || lay.Description != "" ||
			lay.Summary != "Pods are down" || lay.Alerts == nil ||
			!slices.Equal(fieldNames(lay), []string{"Severity", "Started", "Firing / total", "cluster"}) ||
			lay.Fields[2].Value != "2 / 3" || lay.Fields[3].Value != "2 values" {
			t.Errorf("%s: layout %+v", format, lay)
		}
		if alerts, summary := strings.Index(res.Output, "p1, p3"), strings.Index(res.Output, "Pods are down"); alerts < 0 ||
			summary < alerts || strings.Contains(res.Output, "The pods of the shop") ||
			strings.Contains(res.Output, "namespace=shop") {
			t.Errorf("%s: output\n%s", format, res.Output)
		}
		b := res.Message.Buttons
		if len(b) != 1 || b[0].Command != buttons.CommandResolve || b[0].ActionID != "preview:resolve" ||
			b[0].KeyID != "" {
			t.Errorf("%s: buttons %+v", format, b)
		}
	}
	// A Snooze button's placeholder names its argument.
	res, _ := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA"})
	if i := slices.IndexFunc(res.Message.Buttons, func(b Button) bool { return b.Command == buttons.CommandSnooze }); i < 0 ||
		res.Message.Buttons[i].ActionID != "preview:snooze:0" || len(res.Message.Buttons) != 7 {
		t.Errorf("every button without a set: %+v", res.Message.Buttons)
	}

	// The Route's own layout, then Muster's default.
	stored, err := json.Marshal(routing.MessageLayout(l))
	if err != nil {
		t.Fatal(err)
	}
	f.layout = stored
	res, err = r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, RouteID: "RTAAAAAAAAAAA1",
		Format: MarkupHTML})
	if err != nil || res.Layout == nil || !slices.Equal(res.Layout.Order, full) || res.Sample != SampleExample ||
		!slices.Equal(fieldNames(res.Layout), []string{"Severity", "Started", "Firing / total", "cluster"}) {
		t.Errorf("the Route's own = %+v, %v", res.Layout, err)
	}
	for _, stored := range [][]byte{nil, []byte(`{"order":`)} {
		f.layout = stored
		res, err = r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, RouteID: "RTAAAAAAAAAAA1",
			AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupHTML})
		if err != nil || res.Layout == nil || !slices.Equal(res.Layout.Order, defaultOrder) ||
			!slices.Equal(fieldNames(res.Layout), []string{"Severity", "Route", "Teams", "Started"}) {
			t.Errorf("Muster's default for %q = %+v, %v", stored, res.Layout, err)
		}
	}
	f.layout = nil
	// The layout is honoured only for a Root message.
	res, err = r.Preview(ctx, PreviewRequest{Kind: TemplateLine, AlertGroupID: "AGK7M3QX9P2RTA", Layout: &l,
		Buttons: &set})
	if err != nil || res.Layout != nil || res.Message != nil || res.Cut != nil || res.MessengerLimit != 0 {
		t.Errorf("line = %+v, %v", res, err)
	}
	// A template failing on a sample is valid false, with neither a message nor a layout.
	res, err = r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, Template: `{{ index . 1 }}`,
		AlertGroupID: "AGK7M3QX9P2RTA", Layout: &l})
	if err != nil || res.Valid || res.Message != nil || res.Layout != nil || res.Output != "" || len(res.Errors) != 1 {
		t.Errorf("failed = %+v, %v", res, err)
	}
	if f.routeErr != "" || len(f.internal) != 0 {
		t.Errorf("a preview wrote: template error %q, internal %v", f.routeErr, f.internal)
	}
}

// TestPreviewOtherRoute is C-38.FR-10, C-38.FR-11 and C-38.AC-7: an Alert Group of another Route renders as if the
// request's Route had taken it — its status, Alerts, Owner and notices, with that Route's language, name, Snooze
// durations, "Labels in the message" and stored layout, or the unsaved one — with every escape of the markup; without
// a Route it renders with its own Route.
func TestPreviewOtherRoute(t *testing.T) {
	f := &fakeQueries{group: source("acknowledged", 3)}
	f.group.Owner, f.group.ReopenCount = "Alice", 1
	f.group.Alerts[0].Labels["pod"] = "<p1>"
	f.other = &RouteRef{ID: 4, PublicID: "RTBBBBBBBBBBB2", Name: "Платежи", Language: LanguageRussian,
		SnoozeDurations: []int64{600}, MessageLabels: []string{"cluster"}}
	other := DefaultLayout(CompactAlertsListed)
	other.Fields = []routing.LayoutField{{Field: routing.FieldSeverity}, {Field: routing.FieldRoute}}
	other.ShowSummary = false
	stored, err := json.Marshal(routing.MessageLayout(other))
	if err != nil {
		t.Fatal(err)
	}
	f.otherLayout = stored
	r := withFake(t, f)
	ctx := t.Context()
	res, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, RouteID: "RTBBBBBBBBBBB2",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupHTML})
	lay := res.Layout
	if err != nil || res.Sample != SampleAlertGroup || lay == nil || lay.Number != 12 ||
		lay.StatusWord != T(LanguageRussian, "status.acknowledged", nil) || lay.Summary != "" ||
		!slices.Equal(fieldNames(lay), []string{T(LanguageRussian, "field.severity", nil),
			T(LanguageRussian, "field.route", nil)}) || lay.Fields[1].Value != "Платежи" ||
		!slices.Equal(lay.Labels, []Label{{Name: "cluster", Value: "prod"}}) || lay.Alerts == nil ||
		lay.Alerts.Total != 3 {
		t.Fatalf("other route = %+v, %v", lay, err)
	}
	snoozes := 0
	for _, b := range res.Message.Buttons {
		if b.Command == buttons.CommandSnooze && !buttons.IsPreset(b.Argument) {
			snoozes++
		}
	}
	if !strings.Contains(res.Output, "&lt;p1&gt;") || strings.Contains(res.Output, "<p1>") ||
		!strings.Contains(res.Output, "Alice") || !strings.Contains(res.Output, "×1") || snoozes != 1 {
		t.Errorf("output %d Snooze durations\n%s", snoozes, res.Output)
	}
	// The unsaved layout wins over the Route's stored one; a language given wins over the Route's.
	unsaved := acLayout()
	res, err = r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, RouteID: "RTBBBBBBBBBBB2",
		AlertGroupID: "AGK7M3QX9P2RTA", Format: MarkupMarkdown, Layout: &unsaved, Language: "en"})
	if err != nil || res.Layout == nil || res.Layout.Summary != "Pods are down" || res.Layout.StatusWord != "Acknowledged" ||
		!slices.Equal(fieldNames(res.Layout), []string{"Severity", "Started", "Firing / total", "cluster"}) {
		t.Errorf("unsaved = %+v, %v", res.Layout, err)
	}
	// Without a Route, the Alert Group's own.
	res, err = r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA",
		Format: MarkupHTML})
	if err != nil || res.Layout == nil || res.Layout.StatusWord != "Acknowledged" || res.Layout.Fields[1].Value != "db" {
		t.Errorf("its own route = %+v, %v", res.Layout, err)
	}
}

// TestPreviewSamples is C-38.FR-11 and C-38.AC-7: without an Alert Group and without Stored Snapshots the preview
// renders the built-in example, marked example, with the unsaved layout; with one it is alert_group; a resolved Alert
// Group past retention.alert_details is ErrDetailsRemoved, one within it renders, and the Destination test still takes
// it as its sample.
func TestPreviewSamples(t *testing.T) {
	f := &fakeQueries{group: source("resolved", 3)}
	r := withFake(t, f)
	ctx := t.Context()
	l := acLayout()
	res, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, RouteID: "RTAAAAAAAAAAA1", Layout: &l})
	if err != nil || res.Sample != SampleExample || res.Layout == nil || res.Layout.Title != "HighErrorRate" ||
		!slices.Equal(fieldNames(res.Layout), []string{"Severity", "Started", "Firing / total", "cluster"}) ||
		res.Layout.Fields[2].Value != "2 / 2" {
		t.Errorf("example = %+v, %v", res.Layout, err)
	}
	for _, tc := range []struct {
		ago     time.Duration
		days    int64
		removed bool
	}{
		{89 * 24 * time.Hour, 90, false},
		{91 * 24 * time.Hour, 90, true},
		{31 * 24 * time.Hour, 30, true},
	} {
		resolved := t0.Add(-tc.ago)
		f.resolvedAt, f.details = &resolved, tc.days
		res, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA"})
		if tc.removed != errors.Is(err, ErrDetailsRemoved) || (!tc.removed && res.Sample != SampleAlertGroup) {
			t.Errorf("resolved %s ago, %d days: %+v, %v", tc.ago, tc.days, res.Sample, err)
		}
		if _, err := r.TestSample(ctx, "AGK7M3QX9P2RTA"); err != nil {
			t.Errorf("the Destination test of one resolved %s ago: %v", tc.ago, err)
		}
	}
	f.resolvedAt = nil
	if res, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA"}); err != nil ||
		res.Sample != SampleAlertGroup {
		t.Errorf("never resolved = %+v, %v", res.Sample, err)
	}
}

// TestPreviewCut is C-38.FR-12 and C-38.AC-8: over the limit, the preview reports what shortening cut — with the
// description shown, the description first; the same message with it hidden, the Alert list first, with the number of
// Alerts the list named — and gives the message unshortened for its payload; without a length limit the messenger's
// applies, a bridge's the request's BridgeLimit, none without one.
func TestPreviewCut(t *testing.T) {
	f := &fakeQueries{group: source("firing", 12)}
	f.group.Description = strings.Repeat("d", 300)
	r := withFake(t, f)
	ctx := t.Context()
	shown := acLayout()
	shown.ShowDescription = true
	hidden := acLayout()
	for _, tc := range []struct {
		layout    LayoutSettings
		first     string
		cutAlerts int
	}{{shown, CutDescription, 0}, {hidden, CutAlerts, 5}} {
		req := PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA", Layout: &tc.layout}
		whole, err := r.Preview(ctx, req)
		if err != nil || whole.Truncated || whole.Cut != nil {
			t.Fatalf("whole = %+v, %v", whole, err)
		}
		req.LengthLimit = whole.Length - 10
		res, err := r.Preview(ctx, req)
		if err != nil || !res.Truncated || !slices.Equal(res.Cut, []string{tc.first}) || res.CutAlerts != tc.cutAlerts ||
			res.Length > req.LengthLimit || res.Message == nil || Layout(*res.Message, MarkupMarkdown) == res.Output {
			t.Errorf("%s first: cut %v, %d Alerts, length %d of %d", tc.first, res.Cut, res.CutAlerts, res.Length,
				req.LengthLimit)
		}
	}
	// A description as long as a value may be: over Telegram's and Slack's limits, within Mattermost's.
	f.group.Description = strings.Repeat("d", 20_000)
	for format, limit := range map[Markup]int{MarkupMarkdown: 16_383, MarkupHTML: 4096, MarkupMrkdwn: 3000} {
		res, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA",
			Format: format, Layout: &shown})
		over := format != MarkupMarkdown
		if err != nil || res.MessengerLimit != limit || res.Truncated != over || res.Length > limit ||
			(over && !slices.Equal(res.Cut, []string{CutDescription})) || (!over && res.Cut != nil) {
			t.Errorf("%s: limit %d, length %d, cut %v, %v", format, res.MessengerLimit, res.Length, res.Cut, err)
		}
	}
	res, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA",
		Format: MarkupCommonMark, Layout: &shown, BridgeLimit: 1000})
	if err != nil || res.MessengerLimit != 1000 || !res.Truncated || res.Length > 1000 || len(res.Cut) == 0 ||
		res.Cut[0] != CutDescription || res.Layout == nil || res.Layout.Description != "" {
		t.Errorf("a bridge of 1,000: %d, %d, %v, %v", res.MessengerLimit, res.Length, res.Cut, err)
	}
	res, err = r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA",
		Format: MarkupCommonMark, Layout: &shown})
	if err != nil || res.MessengerLimit != 0 || res.Truncated || res.Cut != nil || res.Layout.Description == "" {
		t.Errorf("a bridge without a limit: %d, %v, %v", res.MessengerLimit, res.Cut, err)
	}
}

// TestPreviewFits is C-38.FR-12 and C-38.FR-6 for the fits of the adapters: without a length limit, the output, the cut
// and the length are the adapter's fit (PreviewRequest.Fit), the output without the blocks it cut; a length limit
// given takes its place; the layout is the bridge's fit (BridgeFit), whatever the markup, and without one a markdown
// preview past Mattermost's 16,383 characters keeps its description in the layout of a bridge without a limit.
func TestPreviewFits(t *testing.T) {
	f := &fakeQueries{group: source("firing", 3)}
	long := strings.Repeat("x", ValueCap)
	f.group.Summary, f.group.Description = strings.Repeat("s", ValueCap), strings.Repeat("d", ValueCap)
	for i := range f.group.Alerts {
		for _, l := range []string{"namespace", "team", "cluster"} {
			f.group.Alerts[i].Labels[l] = l + long
		}
	}
	r := withFake(t, f)
	ctx := t.Context()
	l := acLayout()
	l.ShowDescription = true
	l.Fields = nil
	req := PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA", Layout: &l}
	res, err := r.Preview(ctx, req)
	if err != nil || !res.Truncated || len(res.Cut) == 0 || res.Cut[0] != CutDescription || res.Length > 16_383 ||
		res.Layout == nil || res.Layout.Description == "" || res.Layout.Summary == "" {
		t.Fatalf("past 16,383 = cut %v, length %d, layout %v", res.Cut, res.Length, res.Layout != nil)
	}
	// The adapter's fit: the blocks it cut go from the output, its length is the result's.
	var fitted []Message
	req.Fit = func(m Message) Fit {
		fitted = append(fitted, m)
		short := m
		short.Summary = ""
		return Fit{Short: short, Cut: []string{CutSummary}, Shortened: true, Length: 42}
	}
	req.BridgeFit = func(m Message) Fit {
		short := m
		short.Description, short.KeyLabels = "", nil
		return Fit{Short: short, Cut: []string{CutDescription, CutLabels}, Shortened: true, Length: 7}
	}
	res, err = r.Preview(ctx, req)
	if err != nil || !slices.Equal(res.Cut, []string{CutSummary}) || res.Length != 42 || !res.Truncated ||
		strings.Contains(res.Output, "sss") || !strings.Contains(res.Output, "ddd") || len(fitted) != 1 ||
		fitted[0].Description == "" || res.Layout.Description != "" || len(res.Layout.Labels) != 0 ||
		res.Layout.Summary == "" {
		t.Errorf("fit = cut %v, length %d, layout %+v, %v", res.Cut, res.Length, res.Layout, err)
	}
	// A length limit takes the place of the adapter's fit, never of the bridge's.
	req.LengthLimit = 5000
	res, err = r.Preview(ctx, req)
	if err != nil || len(fitted) != 1 || res.Cut[0] != CutDescription || res.Length > 5000 ||
		res.Layout.Description != "" || res.Layout.Summary == "" {
		t.Errorf("length limit = cut %v, length %d, %v", res.Cut, res.Length, err)
	}
}

// TestPreviewTemplateRoute is C-38.FR-8 and C-38.AC-6 for the preview: a Root message template renders its body in
// the place of the first of the text, the key labels and the Alert list in the layout's order, with the fields of the
// layout, and the preview has no layout, as a bridge then receives none.
func TestPreviewTemplateRoute(t *testing.T) {
	f := &fakeQueries{group: source("firing", 3)}
	r := withFake(t, f)
	l := acLayout()
	l.Order = []string{BlockAlerts, BlockFields, BlockText, BlockLabels}
	for _, format := range []Markup{MarkupHTML, MarkupCommonMark} {
		res, err := r.Preview(t.Context(), PreviewRequest{Kind: TemplateRootMessage, Template: "BODY {{ .AlertGroup.Title }}",
			AlertGroupID: "AGK7M3QX9P2RTA", Format: format, Layout: &l})
		body, fields := strings.Index(res.Output, "BODY PodDown"), strings.Index(res.Output, "Firing / total")
		if err != nil || !res.Valid || res.Layout != nil || res.Message == nil || body < 0 || fields < body ||
			strings.Contains(res.Output, "Route: db") {
			t.Errorf("%s = layout %+v, %v\n%s", format, res.Layout, err, res.Output)
		}
	}
}

// TestPreviewMaintenanceMark is C-34.FR-11 with C-38.FR-10: the preview of an Alert Group that Maintenance windows
// keep back shows the mark "In a Maintenance window until {time}" of its Root messages, as delivery adds it, in every
// markup — in the output, in the Message the payload is built from and among the notices of the bridge's layout, after
// the Alert Group's own — also when it renders as another Route would; a line template, an Alert Group no window keeps
// back and the example show none.
func TestPreviewMaintenanceMark(t *testing.T) {
	f := &fakeQueries{group: source("firing", 3), maintenanceUntil: t0.Add(time.Hour)}
	f.group.Unclaimed = true
	f.other = &RouteRef{ID: 7, PublicID: "RTAAAAAAAAAAA7", Name: "payments", Language: "en"}
	r := withFake(t, f)
	ctx := t.Context()
	const mark = "In a Maintenance window until 2026-10-04 15:05 UTC"
	unclaimed := T("en", "notice.unclaimed", nil)
	for _, route := range []string{"", "RTAAAAAAAAAAA7"} {
		for _, format := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupCommonMark} {
			res, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, RouteID: route,
				AlertGroupID: "AGK7M3QX9P2RTA", Format: format})
			if err != nil || !res.Valid || res.Message == nil {
				t.Fatalf("%s %s = %+v, %v", route, format, res, err)
			}
			n := res.Message.Notices
			if !slices.Contains(n, mark) || slices.Index(n, mark) != slices.Index(n, unclaimed)+1 ||
				!strings.Contains(res.Output, mark) {
				t.Errorf("%s %s: notices %q\n%s", route, format, n, res.Output)
			}
			if res.Layout == nil || !slices.Contains(res.Layout.Notices, mark) {
				t.Errorf("%s %s: the bridge's layout %+v", route, format, res.Layout)
			}
		}
	}
	line, err := r.Preview(ctx, PreviewRequest{Kind: TemplateLine, AlertGroupID: "AGK7M3QX9P2RTA"})
	if err != nil || !line.Valid || strings.Contains(line.Output, "Maintenance window") {
		t.Errorf("a line template = %q, %v", line.Output, err)
	}
	f.maintenanceUntil = time.Time{}
	res, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA"})
	if err != nil || res.Message == nil || strings.Contains(res.Output, "Maintenance window") {
		t.Errorf("not kept back = %q, %v", res.Output, err)
	}
	f.maintenanceUntil = t0.Add(time.Hour)
	res, err = r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, RouteID: "RTAAAAAAAAAAA1"})
	if err != nil || res.Sample != SampleExample || strings.Contains(res.Output, "Maintenance window") {
		t.Errorf("the example = %s %q, %v", res.Sample, res.Output, err)
	}
}

func TestPreviewAttachedSource(t *testing.T) {
	f := &fakeQueries{group: source("firing", 3)}
	f.group.AttachedTo = &MainRef{PublicID: "AGMAIN00000001", Number: 1287, Title: "Main"}
	r := withFake(t, f)
	l := acLayout()
	for _, format := range []Markup{MarkupMarkdown, MarkupHTML, MarkupCommonMark, MarkupMrkdwn} {
		res, err := r.Preview(t.Context(), PreviewRequest{Kind: TemplateRootMessage, Template: "BODY {{ .AlertGroup.Title }}",
			AlertGroupID: "AGK7M3QX9P2RTA", Format: format, Layout: &l})
		if err != nil || !res.Valid || res.Message == nil || res.Message.Attached || len(res.Message.Buttons) == 0 ||
			!strings.Contains(res.Output, "BODY PodDown") || !strings.Contains(res.Output, "Firing / total") {
			t.Errorf("%s: preview from an attached group: %s, %v", format, res.Output, err)
		}
	}
}

func TestCommonOfMissingAndEmpty(t *testing.T) {
	got := commonOf(templates.Alerts{{Labels: templates.KV{"empty": "", "optional": ""}}, {Labels: templates.KV{"empty": ""}}})
	if v, ok := got["empty"]; !ok || v != "" || len(got) != 1 {
		t.Fatalf("common labels %v", got)
	}
}
