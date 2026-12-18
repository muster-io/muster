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
)

// labelNames are the names of labels in their order.
func labelNames(ls []Label) []string {
	out := make([]string, 0, len(ls))
	for _, l := range ls {
		out = append(out, l.Name)
	}
	return out
}

// TestTestMessageLayout is C-38.FR-7 and C-38.AC-9 at the renderer: a test message built from an Alert Group of the
// Route shows the Route's own layout — Severity, Started, "Firing / total" and cluster, the Alert list before the key
// labels, no description — in every markup, signed for the Destination; one built from the example shows Muster's
// default — the example has no Teams, so its Teams field stays out — whatever layout the Default route saved; neither
// mentions anybody.
func TestTestMessageLayout(t *testing.T) {
	stored, err := json.Marshal(routing.MessageLayout(acLayout()))
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeQueries{group: source("firing", 3), layout: stored, defaultLayout: stored}
	r := withFake(t, f)
	ctx := t.Context()
	src, err := r.TestSample(ctx, "AGK7M3QX9P2RTA")
	if err != nil || src.Route.Layout == nil {
		t.Fatalf("sample %+v %v", src, err)
	}
	ac := []string{"Severity", "Started", "Firing / total", "cluster"}
	for _, markup := range []Markup{MarkupMarkdown, MarkupHTML, MarkupCommonMark, MarkupMrkdwn} {
		rd := r.TestRoot(src, markup, "DSAAAAAAAAAAA1")
		m := rd.Message
		if !slices.Equal(labelNames(m.Fields), ac) || m.Description != "" || rd.KeyID == "" || m.Lead != nil ||
			len(m.FooterUsers) != 0 {
			t.Errorf("%s: the Route's layout %+v", markup, m)
		}
		if markup == MarkupCommonMark && !slices.Equal(m.Order, []string{BlockFields, BlockText, BlockAlerts,
			BlockLabels}) {
			t.Errorf("the order of the Route's layout %v", m.Order)
		}
	}
	ex, err := r.TestExample(ctx)
	if err != nil || ex.Route.Layout != nil {
		t.Fatalf("example %+v %v", ex, err)
	}
	for _, markup := range []Markup{MarkupMarkdown, MarkupHTML, MarkupCommonMark, MarkupMrkdwn} {
		m := r.TestRoot(ex, markup, "DSAAAAAAAAAAA1").Message
		if !slices.Equal(labelNames(m.Fields), []string{"Severity", "Route", "Started"}) ||
			m.Description == "" || m.Lead != nil {
			t.Errorf("%s: the example in Muster's default %+v", markup, m)
		}
	}
}

// TestTestAs is C-38.FR-17 and C-16.FR-1 as revised for L2 at the renderer: an Alert Group of another Route renders as
// if the editor's Route had taken it — its number, Alerts and links stay, the Route's name, language, Snooze
// durations, "Labels in the message" and templates and the unsaved layout take the place of its Route's, not the
// layout that Route saved — and mentions nobody; the example gets its links again for the Route; an unknown Route is
// ErrRouteNotFound and failing reads are errors.
func TestTestAs(t *testing.T) {
	other := &RouteRef{ID: 4, PublicID: "RTAAAAAAAAAAA2", Name: "payments", Language: "en",
		SnoozeDurations: []int64{600}, MessageLabels: []string{"namespace"}}
	f := &fakeQueries{group: source("firing", 3), other: other,
		otherLayout: []byte(`{"order":["alerts","text","labels","fields"],"fields":[],"show_summary":false,` +
			`"show_description":false,"show_labels":false,"show_alerts":true,"alerts_listed":2,"show_links":false}`)}
	r := withFake(t, f)
	fl := &fakeLinks{}
	r.links = fl
	ctx := t.Context()
	unsaved := acLayout()
	src, err := r.TestSample(ctx, "AGK7M3QX9P2RTA")
	if err != nil {
		t.Fatal(err)
	}
	links, evaluated := len(src.Links), len(fl.inputs)
	if err := r.TestAs(ctx, src, "RTAAAAAAAAAAA2", unsaved); err != nil {
		t.Fatal(err)
	}
	rt := src.Route
	if rt.PublicID != "RTAAAAAAAAAAA2" || rt.Name != "payments" || rt.ID != 4 || !slices.Equal(rt.SnoozeDurations,
		[]int64{600}) || rt.Layout == nil || !routing.MessageLayout(*rt.Layout).Equal(routing.MessageLayout(unsaved)) ||
		rt.RootMessage != nil || src.Number != 12 || len(src.Alerts) != 3 || len(src.Links) != links ||
		len(fl.inputs) != evaluated {
		t.Fatalf("as the route %+v", src)
	}
	m := r.TestRoot(src, MarkupCommonMark, "DSAAAAAAAAAAA1").Message
	if !slices.Equal(labelNames(m.Fields), []string{"Severity", "Started", "Firing / total", "cluster"}) ||
		!slices.Equal(m.Order, []string{BlockFields, BlockText, BlockAlerts, BlockLabels}) ||
		!slices.Equal(m.SnoozeSeconds, []int64{600}) || m.Lead != nil || len(m.FooterUsers) != 0 ||
		len(m.KeyLabels) != 1 || m.KeyLabels[0].Name != "namespace" {
		t.Errorf("the test message %+v", m)
	}
	// The Route's language and templates.
	other.Language, other.RootMessage = "ru", ptr("BODY {{ .AlertGroup.Title }}")
	src, _ = r.TestSample(ctx, "AGK7M3QX9P2RTA")
	if err := r.TestAs(ctx, src, "RTAAAAAAAAAAA2", unsaved); err != nil {
		t.Fatal(err)
	}
	m = r.TestRoot(src, MarkupHTML, "").Message
	if m.Language != "ru" || m.Body == nil || !strings.Contains(m.Body.Text, "BODY PodDown") ||
		len(m.Fields) != 4 {
		t.Errorf("the route's template and language %+v", m)
	}
	// The example, its links computed again for the Route.
	ex, err := r.TestExample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.TestAs(ctx, ex, "RTAAAAAAAAAAA2", unsaved); err != nil || ex.Route.Layout == nil ||
		fl.inputs[len(fl.inputs)-1].Route != "RTAAAAAAAAAAA2" || len(ex.Links) != 3 {
		t.Fatalf("the example %+v %v", ex, err)
	}
	// Refusals and failures.
	if err := r.TestAs(ctx, src, "RTAAAAAAAAAA99", unsaved); !errors.Is(err, ErrRouteNotFound) {
		t.Errorf("unknown %v", err)
	}
	if err := r.TestAs(ctx, src, "not a route", unsaved); !errors.Is(err, ErrRouteNotFound) {
		t.Errorf("malformed %v", err)
	}
	fl.fail = errBoom
	if err := r.TestAs(ctx, ex, "RTAAAAAAAAAAA2", unsaved); !errors.Is(err, errBoom) {
		t.Errorf("links %v", err)
	}
	f.fail["GetPreviewRoute"] = errBoom
	if err := r.TestAs(ctx, src, "RTAAAAAAAAAAA2", unsaved); !errors.Is(err, errBoom) {
		t.Errorf("route %v", err)
	}
	f.fail["GetRenderSettings"] = errBoom
	if err := r.TestAs(ctx, src, "RTAAAAAAAAAAA2", unsaved); !errors.Is(err, errBoom) {
		t.Errorf("settings %v", err)
	}
}

// TestDestinationTestSources is C-16.FR-1 and FR-4: the source of a test is an Alert Group by public_id with its Route,
// or the built-in example of three firing Alerts with the settings of the Default route and its links; an unknown
// Alert Group is ErrNotFound; one past retention.alert_details is ErrDetailsRemoved as the editor's preview offers it
// (TestPreviewed) and still a source of the Destination test without a layout.
func TestDestinationTestSources(t *testing.T) {
	f := &fakeQueries{group: source("firing", 2)}
	r := withFake(t, f)
	src, err := r.TestSample(t.Context(), "AGK7M3QX9P2RTA")
	if err != nil || src.Number != 12 || src.Route.PublicID != "RTAAAAAAAAAAA1" || len(src.Alerts) != 2 {
		t.Fatalf("sample %+v %v", src, err)
	}
	if _, err := r.TestSample(t.Context(), "AG000000000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown %v", err)
	}
	// C-38.FR-17 and FR-11: as the editor's preview offers it, one resolved past retention.alert_details is refused,
	// which the Destination test without a layout still reads.
	if got, err := r.TestPreviewed(t.Context(), "AGK7M3QX9P2RTA"); err != nil || got.Number != 12 {
		t.Fatalf("previewed %+v %v", got, err)
	}
	resolved := t0.Add(-91 * 24 * time.Hour)
	f.resolvedAt, f.details = &resolved, 90
	if _, err := r.TestPreviewed(t.Context(), "AGK7M3QX9P2RTA"); !errors.Is(err, ErrDetailsRemoved) {
		t.Errorf("past retention %v", err)
	}
	if _, err := r.TestSample(t.Context(), "AGK7M3QX9P2RTA"); err != nil {
		t.Errorf("the test without a layout past retention %v", err)
	}
	if _, err := r.TestPreviewed(t.Context(), "AG000000000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown previewed %v", err)
	}
	f.resolvedAt = nil
	r.links = &fakeLinks{}
	ex, err := r.TestExample(t.Context())
	if err != nil || len(ex.Alerts) != 3 || ex.Status != ColourFiring || ex.Route.Name != "Default" ||
		ex.Alerts[2].Labels["pod"] != "checkout-3" || len(ex.Links) != 3 {
		t.Fatalf("example %+v %v", ex, err)
	}
	r.links = &fakeLinks{fail: errBoom}
	if _, err := r.TestExample(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("links %v", err)
	}
	f.fail["GetRenderSettings"] = errBoom
	if _, err := r.TestExample(t.Context()); !errors.Is(err, errBoom) {
		t.Errorf("settings %v", err)
	}
}

// TestTestRoot is C-16.FR-1 and FR-3: the Root message of a test has the buttons of its status, whose action ids name
// the Destination under test as the subject test; without a Destination they are unsigned. The mark of a test is
// in both languages.
func TestTestRoot(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 2)
	rd := r.TestRoot(src, MarkupMarkdown, "DSAAAAAAAAAAA1")
	if len(rd.Message.Buttons) == 0 || rd.KeyID == "" {
		t.Fatalf("buttons %+v", rd)
	}
	for _, b := range rd.Message.Buttons {
		a, err := buttons.Verify(fakeKeys{}, b.ActionID, b.KeyID)
		if err != nil || a.Subject != buttons.SubjectTest || a.PublicID != "DSAAAAAAAAAAA1" || a.Command != b.Command {
			t.Errorf("button %+v: %+v %v", b, a, err)
		}
	}
	if rd := r.TestRoot(src, MarkupMarkdown, ""); rd.Message.Buttons[0].ActionID != "" {
		t.Errorf("unsigned %+v", rd.Message.Buttons[0])
	}
	if TestMark("en") != "🧪 Test message" || TestMark("ru") != "🧪 Тестовое сообщение" {
		t.Errorf("marks %q %q", TestMark("en"), TestMark("ru"))
	}
}

// TestTestRootMaintenanceMark is C-34.FR-11 with C-38.FR-17 and C-16.FR-1: the test message of an Alert Group that
// Maintenance windows keep back carries the mark "In a Maintenance window until {time}" of its Root messages, as
// delivery adds it, in every markup and in the Route's language, from the Destination test, from the editor's preview
// and as another Route with an unsaved layout, with the notices of the preview of the same source; the example and an
// Alert Group no window keeps back carry none.
func TestTestRootMaintenanceMark(t *testing.T) {
	other := &RouteRef{ID: 4, PublicID: "RTAAAAAAAAAAA2", Name: "payments", Language: "ru"}
	f := &fakeQueries{group: source("firing", 3), other: other, maintenanceUntil: t0.Add(time.Hour)}
	r := withFake(t, f)
	ctx := t.Context()
	const mark = "In a Maintenance window until 2026-10-04 15:05 UTC"
	sample, err := r.TestSample(ctx, "AGK7M3QX9P2RTA")
	if err != nil || !sample.MaintenanceUntil.Equal(t0.Add(time.Hour)) {
		t.Fatalf("sample %+v %v", sample.MaintenanceUntil, err)
	}
	for _, markup := range []Markup{MarkupMarkdown, MarkupHTML, MarkupCommonMark, MarkupMrkdwn} {
		m := r.TestRoot(sample, markup, "DSAAAAAAAAAAA1").Message
		pre, err := r.Preview(ctx, PreviewRequest{Kind: TemplateRootMessage, AlertGroupID: "AGK7M3QX9P2RTA",
			Format: markup})
		if err != nil || pre.Message == nil || !slices.Contains(m.Notices, mark) ||
			!slices.Equal(m.Notices, pre.Message.Notices) || len(m.Buttons) == 0 {
			t.Errorf("%s: notices %q, preview %+v, %v", markup, m.Notices, pre.Message, err)
		}
	}
	previewed, err := r.TestPreviewed(ctx, "AGK7M3QX9P2RTA")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.TestAs(ctx, previewed, "RTAAAAAAAAAAA2", acLayout()); err != nil {
		t.Fatal(err)
	}
	ru := T("ru", "notice.maintenance", Args{"time": FullTime(t0.Add(time.Hour), "UTC")})
	if m := r.TestRoot(previewed, MarkupHTML, "").Message; m.Language != "ru" ||
		!strings.HasPrefix(ru, "В окне обслуживания до ") || !slices.Contains(m.Notices, ru) {
		t.Errorf("as another Route in Russian (%q): %q", ru, m.Notices)
	}
	ex, err := r.TestExample(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m := r.TestRoot(ex, MarkupMarkdown, "").Message; slices.Contains(m.Notices, mark) || !ex.MaintenanceUntil.IsZero() {
		t.Errorf("the example %q", m.Notices)
	}
	f.maintenanceUntil = time.Time{}
	free, err := r.TestSample(ctx, "AGK7M3QX9P2RTA")
	if err != nil {
		t.Fatal(err)
	}
	if m := r.TestRoot(free, MarkupMarkdown, "").Message; slices.Contains(m.Notices, mark) {
		t.Errorf("not kept back %q", m.Notices)
	}
}

// TestTestRootButtonSet is C-16.FR-4 revised for L2 and C-28.FR-9: the test message of a Destination with its own set
// shows exactly the buttons of the set, signed, in the order of reference.md; Unsnooze always on a snoozed one; a set
// of every button or none at all shows them all; ShownButtons leaves a Thread reply and a Storm summary as they are,
// and a set without any shown button leaves an empty list, never null.
func TestTestRootButtonSet(t *testing.T) {
	r := newRenderer(t)
	ac7 := &buttons.Set{Items: []buttons.Item{{Button: buttons.ItemSnoozePreset, Preset: buttons.PresetTomorrow},
		{Button: buttons.ItemSnooze, SnoozeSeconds: 86400}, {Button: buttons.ItemAcknowledge}}}
	src := source("firing", 2)
	src.Buttons = ac7
	for _, markup := range []Markup{MarkupMarkdown, MarkupHTML, MarkupCommonMark, MarkupMrkdwn} {
		rd := r.TestRoot(src, markup, "DSAAAAAAAAAAA1")
		if got := labels(rd.Message.Buttons); !slices.Equal(got, []string{"Ack", "Snooze 24 h", "Until tomorrow 09:00"}) {
			t.Errorf("%s: %v", markup, got)
		}
		for _, b := range rd.Message.Buttons {
			if a, err := buttons.Verify(fakeKeys{}, b.ActionID, b.KeyID); err != nil || a.Subject != buttons.SubjectTest {
				t.Errorf("%s: button %+v: %v", markup, b, err)
			}
		}
		if markup == MarkupMrkdwn && !slices.Equal(rd.Message.SnoozeSeconds, []int64{3600, 14400, 86400}) {
			t.Errorf("the durations a button names by index: %v", rd.Message.SnoozeSeconds)
		}
	}
	src = source("acknowledged", 2)
	src.Buttons = ac7
	if got := labels(r.TestRoot(src, MarkupMarkdown, "").Message.Buttons); !slices.Equal(got, []string{"Unack", "Snooze 24 h",
		"Until tomorrow 09:00"}) {
		t.Errorf("acknowledged: %v", got)
	}
	src = source("snoozed", 2)
	src.Buttons = &buttons.Set{Items: []buttons.Item{{Button: buttons.ItemResolve}}}
	if got := labels(r.TestRoot(src, MarkupMarkdown, "").Message.Buttons); !slices.Equal(got, []string{"Unsnooze", "Resolve"}) {
		t.Errorf("snoozed: %v", got)
	}
	src = source("firing", 2)
	all := len(r.TestRoot(src, MarkupMarkdown, "").Message.Buttons)
	src.Buttons = &buttons.Set{All: true}
	if n := len(r.TestRoot(src, MarkupMarkdown, "").Message.Buttons); n != all || all != 7 {
		t.Errorf("every button: %d of %d", n, all)
	}
	src.Buttons = &buttons.Set{}
	if m := r.TestRoot(src, MarkupMarkdown, "").Message; m.Buttons == nil || len(m.Buttons) != 0 {
		t.Errorf("no button: %#v", m.Buttons)
	}
	// The commands line of a bridge without buttons names the Text commands of the shown buttons only (C-28.FR-9).
	src = source("firing", 2)
	src.Buttons = ac7
	if got := CommandsLine(r.TestRoot(src, MarkupCommonMark, "").Message, false); got !=
		"Reply in the Thread: ack · snooze 24h" {
		t.Errorf("the commands line of the set: %q", got)
	}
	src.Buttons = &buttons.Set{Items: []buttons.Item{{Button: buttons.ItemResolve}}}
	if got := CommandsLine(r.TestRoot(src, MarkupCommonMark, "").Message, false); got != "Reply in the Thread: resolve" {
		t.Errorf("the commands line of resolve only: %q", got)
	}
	reply := Message{Kind: KindReply, Buttons: []Button{{Command: buttons.CommandStillOnIt}}}
	if got := ShownButtons(reply, &buttons.Set{}, nil); len(got.Buttons) != 1 {
		t.Errorf("a reply lost its buttons: %+v", got)
	}
}

func TestTestRootFromAttachedGroup(t *testing.T) {
	r := newRenderer(t)
	src := source("firing", 2)
	src.AttachedTo = &MainRef{PublicID: "AGMAIN00000001", Number: 1287, Title: "Main"}
	for _, markup := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupCommonMark} {
		m := r.TestRoot(src, markup, "DSAAAAAAAAAAA1").Message
		if m.Attached || m.Heading == nil || m.Heading.Title != src.Title || len(m.Buttons) == 0 {
			t.Fatalf("%s: missing test heading or buttons", markup)
		}
		if !r.Root(src, markup).Message.Attached {
			t.Fatal("testing changed the real Root message")
		}
	}
}
