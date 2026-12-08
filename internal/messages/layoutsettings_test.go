// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/routing"
)

// acLayout is the layout of C-38.AC-2: the fields Severity, Started, "Firing / total" and the label cluster, the
// description hidden and the Alert list before the key labels.
func acLayout() LayoutSettings {
	l := DefaultLayout(CompactAlertsListed)
	l.Order = []string{BlockFields, BlockText, BlockAlerts, BlockLabels}
	l.Fields = []routing.LayoutField{{Field: routing.FieldSeverity}, {Field: routing.FieldStarted},
		{Field: routing.FieldFiringTotal}, {Field: routing.FieldLabel, Label: "cluster"}}
	l.ShowDescription = false
	return l
}

// TestDefaultLayout is C-38.FR-1 and C-38.AC-1 for the settings: Muster's default is the layout of C-29.FR-1 —
// routing's default with message.compact_alerts_listed values — and a Route that names it renders, in every status
// and markup, the Message a Route without a layout of its own renders, byte for byte in its JSON, which is the
// Desired state's payload and the input of its hash; a layout of its own that equals the default is the same too.
func TestDefaultLayout(t *testing.T) {
	d := DefaultLayout(CompactAlertsListed)
	if !routing.MessageLayout(d).Equal(routing.DefaultMessageLayout()) || d.AlertsListed != 5 ||
		d.messageOrder() != nil || !slices.Equal(d.order(), []string{"fields", "text", "labels", "alerts"}) {
		t.Fatalf("default %+v", d)
	}
	r := newRenderer(t)
	for _, status := range []string{"firing", "acknowledged", "snoozed", "resolved"} {
		for _, markup := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupCommonMark, MarkupPlain} {
			src := source(status, 7)
			src.Owner = "Alice"
			before, _ := json.Marshal(r.Root(src, markup).Message)
			own := DefaultLayout(CompactAlertsListed)
			src.Route.Layout = &own
			after, _ := json.Marshal(r.Root(src, markup).Message)
			if string(before) != string(after) {
				t.Errorf("%s %s: the default as a layout of its own differs\n%s\n%s", status, markup, before, after)
			}
			if strings.Contains(string(after), `"order"`) {
				t.Errorf("%s %s: the default carries an order: %s", status, markup, after)
			}
		}
	}
}

// TestParseLayout is the read of routes.message_layout: null is Muster's default; a stored layout is read as saved;
// one that does not parse, a JSON null and one that routing's checks refuse — a block, a field or a bound of a later
// version — read as the default with an error that says why, as routing reads them (S-210).
func TestParseLayout(t *testing.T) {
	if l, err := ParseLayout(nil); err != nil || !routing.MessageLayout(l).Equal(routing.MessageLayout(
		DefaultLayout(CompactAlertsListed))) {
		t.Errorf("null = %+v, %v", l, err)
	}
	stored, _ := json.Marshal(routing.MessageLayout(acLayout()))
	if l, err := ParseLayout(stored); err != nil || !routing.MessageLayout(l).Equal(routing.MessageLayout(acLayout())) {
		t.Errorf("stored = %+v, %v", l, err)
	}
	for name, raw := range map[string]string{
		"not json":      `{"order":`,
		"a json null":   `null`,
		"a later block": `{"order":["fields","text","labels","alerts","chart"],"fields":[],"alerts_listed":5}`,
		"a later field": `{"order":["fields","text","labels","alerts"],"fields":[{"field":"cost"}],"alerts_listed":5}`,
		"out of range":  `{"order":["fields","text","labels","alerts"],"fields":[],"alerts_listed":50}`,
	} {
		l, err := ParseLayout([]byte(raw))
		if err == nil || !routing.MessageLayout(l).Equal(routing.MessageLayout(DefaultLayout(CompactAlertsListed))) {
			t.Errorf("%s = %+v, %v", name, l, err)
		}
	}
}

// TestBlockOrder: a Message without an order has Muster's default; an order is read as the layout gave it; a name that
// is no block or that comes again is left out and a missing block added in the default's order, so that the zero
// value of the settings never loses a block; the body of a template stands at the first of the text, the key labels
// and the Alert list.
func TestBlockOrder(t *testing.T) {
	for _, c := range []struct {
		order, want []string
		body        string
	}{
		{nil, []string{"fields", "text", "labels", "alerts"}, "text"},
		{[]string{"alerts", "fields", "text", "labels"}, []string{"alerts", "fields", "text", "labels"}, "alerts"},
		{[]string{"fields", "labels", "text", "alerts"}, []string{"fields", "labels", "text", "alerts"}, "labels"},
		{[]string{"labels", "chart", "labels"}, []string{"labels", "fields", "text", "alerts"}, "labels"},
	} {
		m := Message{Order: c.order}
		if got := BlockOrder(m); !slices.Equal(got, c.want) || BodyBlock(m) != c.body {
			t.Errorf("%v: %v, body at %s", c.order, got, BodyBlock(m))
		}
	}
	var zero LayoutSettings
	if !slices.Equal(zero.order(), defaultOrder) || zero.messageOrder() != nil || zero.alertsListed() != 5 {
		t.Errorf("zero %v %v %d", zero.order(), zero.messageOrder(), zero.alertsListed())
	}
}

// TestOrderPerMarkup is C-38.FR-14 for the Desired state: a Root message carries only the order its messenger shows,
// so a change of the layout that shows nothing new changes no JSON, which is the Desired state's payload and the input
// of its hash. The Fields block moved below the Text block changes nothing in Markdown, where Mattermost draws the
// fields under the text (F-148), and changes Telegram's HTML and Slack's mrkdwn; a hidden block moved changes no markup
// but CommonMark, whose order names every block for a bridge; when what shows is in the default's order there is no
// order; and the Alert list counts as last when nothing shown follows it.
func TestOrderPerMarkup(t *testing.T) {
	r := newRenderer(t)
	render := func(l LayoutSettings, markup Markup) string {
		t.Helper()
		src := acSource()
		src.Route.Layout = &l
		b, _ := json.Marshal(r.Root(src, markup).Message)
		return string(b)
	}
	ac, moved := acLayout(), acLayout()
	moved.Order = []string{BlockText, BlockFields, BlockAlerts, BlockLabels}
	for markup, same := range map[Markup]bool{MarkupMarkdown: true, MarkupHTML: false, MarkupMrkdwn: false,
		MarkupPlain: false, MarkupCommonMark: false} {
		if (render(ac, markup) == render(moved, markup)) != same {
			t.Errorf("%s: the fields moved below the text, the same %v", markup, !same)
		}
	}
	hiddenA, hiddenB := DefaultLayout(CompactAlertsListed), DefaultLayout(CompactAlertsListed)
	hiddenA.ShowSummary, hiddenA.ShowDescription, hiddenB.ShowSummary, hiddenB.ShowDescription = false, false, false,
		false
	hiddenB.Order = []string{BlockFields, BlockLabels, BlockAlerts, BlockText}
	for _, markup := range []Markup{MarkupMarkdown, MarkupHTML, MarkupMrkdwn, MarkupPlain} {
		if a, b := render(hiddenA, markup), render(hiddenB, markup); a != b || strings.Contains(a, `"order"`) {
			t.Errorf("%s: a hidden block moved\n%s\n%s", markup, a, b)
		}
	}
	if render(hiddenA, MarkupCommonMark) == render(hiddenB, MarkupCommonMark) {
		t.Error("commonmark: a hidden block moved changes no order")
	}
	labelsOff := acLayout()
	labelsOff.ShowLabels = false
	src := acSource()
	src.Route.Layout = &labelsOff
	if m := r.Root(src, MarkupMrkdwn).Message; m.Order != nil || !AlertsLast(m) {
		t.Errorf("mrkdwn with the key labels hidden after the alerts: %v", m.Order)
	}
	labelsOff.Order = []string{BlockAlerts, BlockFields, BlockText, BlockLabels}
	if m := r.Root(src, MarkupMrkdwn).Message; !slices.Equal(m.Order, []string{"alerts", "fields", "text"}) ||
		AlertsLast(m) {
		t.Errorf("mrkdwn with the alerts first: %v", m.Order)
	}
	for _, c := range []struct {
		order []string
		last  bool
	}{{nil, true}, {[]string{"alerts", "text"}, false}, {[]string{"text", "alerts"}, true}, {[]string{"text"}, true}} {
		if AlertsLast(Message{Order: c.order}) != c.last {
			t.Errorf("%v: alerts last %v", c.order, !c.last)
		}
	}
}

// TestLoadLayout is the read of a Route's layout with its Alert Group (C-38.FR-1): GetRenderGroup gives the stored
// layout, which the Root message follows; a Route without one renders the default; a stored layout that no longer
// reads renders as the default, with neither a failure nor the Route's template error, and its Settle logs the existing
// event fallback_template_used about message_layout once committed, without counting a template error.
func TestLoadLayout(t *testing.T) {
	f := &fakeQueries{group: source("firing", 3)}
	r := withFake(t, f)
	var log strings.Builder
	r.log = logging.New(&log, logging.LevelInfo)
	src, err := r.Load(t.Context(), nil, f.group.ID)
	if err != nil || src.Route.Layout != nil || src.Route.layoutError != "" {
		t.Fatalf("without a layout %+v %v", src.Route, err)
	}
	f.layout, _ = json.Marshal(routing.MessageLayout(acLayout()))
	if src, err = r.Load(t.Context(), nil, f.group.ID); err != nil || src.Route.Layout == nil {
		t.Fatalf("with a layout %+v %v", src.Route, err)
	}
	m := r.Root(src, MarkupHTML).Message
	if !slices.Equal(m.Order, []string{"fields", "text", "alerts", "labels"}) || m.Description != "" ||
		len(m.Fields) != 4 || m.Fields[2] != (Label{Name: "Firing / total", Value: "2 / 3"}) {
		t.Errorf("the stored layout %+v", m)
	}
	f.layout = []byte(`{"order":["fields","text","labels","alerts","chart"],"fields":[],"alerts_listed":5}`)
	if src, err = r.Load(t.Context(), nil, f.group.ID); err != nil || src.Route.Layout != nil ||
		!strings.Contains(src.Route.layoutError, "/message_layout/order/4") {
		t.Fatalf("a later layout %+v %v", src.Route, err)
	}
	out := r.Root(src, MarkupMarkdown)
	plain := source("firing", 3)
	want := r.Root(plain, MarkupMarkdown)
	if out.Failure != nil || Layout(out.Message, MarkupMarkdown) != Layout(want.Message, MarkupMarkdown) {
		t.Errorf("a later layout renders\n%s", Layout(out.Message, MarkupMarkdown))
	}
	before := counter(t)
	after, err := r.Settle(t.Context(), nil, src, nil, nil)
	if err != nil || f.routeErr != "" || len(f.internal) != 0 || strings.Contains(log.String(), "fallback") {
		t.Fatalf("settle = %v, error %q, internal %v, log %s", err, f.routeErr, f.internal, log.String())
	}
	after(t.Context())
	if counter(t) != before || !strings.Contains(log.String(), `"event":"fallback_template_used",`+
		`"route":"RTAAAAAAAAAAA1","group":"AGK7M3QX9P2RTA","template":"message_layout","error":"check the message `+
		`layout: /message_layout/order/4: The blocks are fields, text, labels and alerts."`) {
		t.Errorf("after commit: %d, log %s", counter(t)-before, log.String())
	}
}
