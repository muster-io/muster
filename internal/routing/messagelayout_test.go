// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package routing_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/routing"
)

// TestDefaultMessageLayout is C-38.FR-1 and AC-1: Muster's default is the layout of C-29.FR-1 — the blocks fields,
// text, labels and alerts in that order, the fields Severity, Route, Teams and Started, everything shown, and the Alert
// list with message.compact_alerts_listed values, the value the renderer lists — which passes its own checks; each
// call is a copy, so that a caller that changes one changes no later default.
func TestDefaultMessageLayout(t *testing.T) {
	d := routing.DefaultMessageLayout()
	fields := []routing.LayoutField{{Field: "severity"}, {Field: "route"}, {Field: "teams"}, {Field: "started"}}
	want := routing.MessageLayout{Order: []string{"fields", "text", "labels", "alerts"}, Fields: fields,
		ShowSummary: true, ShowDescription: true, ShowLabels: true, ShowAlerts: true, AlertsListed: 5, ShowLinks: true}
	if !d.Equal(want) {
		t.Errorf("default %+v", d)
	}
	if d.AlertsListed != messages.CompactAlertsListed || routing.DefaultAlertsListed != messages.CompactAlertsListed {
		t.Errorf("the default lists %d values, message.compact_alerts_listed is %d", d.AlertsListed,
			messages.CompactAlertsListed)
	}
	if err := d.Validate(); err != nil {
		t.Errorf("the default is refused: %v", err)
	}
	d.Order[0], d.Fields[0].Field = "alerts", "label"
	if again := routing.DefaultMessageLayout(); !again.Equal(want) {
		t.Errorf("a changed default leaks into the next one: %+v", again)
	}
}

// layout is a valid layout of a Route's own with the fields given, the description hidden and the Alert list before
// the key labels, as in C-38.AC-2.
func layout(fields ...routing.LayoutField) routing.MessageLayout {
	return routing.MessageLayout{Order: []string{"fields", "text", "alerts", "labels"}, Fields: fields,
		ShowSummary: true, ShowLabels: true, ShowAlerts: true, AlertsListed: 5, ShowLinks: true}
}

func field(name string) routing.LayoutField { return routing.LayoutField{Field: name} }

func labelField(name string) routing.LayoutField {
	return routing.LayoutField{Field: routing.FieldLabel, Label: name}
}

// TestValidateMessageLayout is C-38.FR-2, FR-4, AC-4 and AC-11 in the domain: a field given twice, a label given
// twice included, is a duplicate at its index; a label field with an empty or invalid label name, or a label given on
// another field, is invalid_format at the label; more than message.layout_fields (10) fields is too_long at the fields;
// an Alert list outside 1 to 20 values is out_of_range, 0 and 21 included; a block twice is a duplicate and an order
// without the four blocks invalid_format; the checks come in the order the API lists them; and the bounds themselves,
// ten fields, 1 and 20 values, every field of the catalogue, two labels and a label name such as app-name or k8s.app
// that a Group key takes, pass.
func TestValidateMessageLayout(t *testing.T) {
	ten := make([]routing.LayoutField, 0, 11)
	for _, name := range []string{"severity", "route", "teams", "started", "firing_total"} {
		ten = append(ten, field(name))
	}
	for _, name := range []string{"cluster", "namespace", "app-name", "k8s.app", "app.kubernetes.io/name"} {
		ten = append(ten, labelField(name))
	}
	eleven := append(slices.Clone(ten), labelField("pod"))
	with := func(change func(*routing.MessageLayout)) routing.MessageLayout {
		l := layout(field("severity"), field("started"), field("firing_total"), labelField("cluster"))
		change(&l)
		return l
	}
	for _, tc := range []struct {
		name          string
		layout        routing.MessageLayout
		pointer, code string
	}{
		{"a field twice", layout(field("severity"), field("severity")), "/message_layout/fields/1", "duplicate"},
		{"a label twice", layout(labelField("cluster"), field("route"), labelField("cluster")),
			"/message_layout/fields/2", "duplicate"},
		{"a label named bad name!", layout(labelField("bad name!")), "/message_layout/fields/0/label",
			"invalid_format"},
		{"a label without a name", layout(field("severity"), labelField("")), "/message_layout/fields/1/label",
			"invalid_format"},
		{"a label with a quote", layout(labelField(`pod"`)), "/message_layout/fields/0/label", "invalid_format"},
		{"a label with a tab", layout(labelField("po\td")), "/message_layout/fields/0/label", "invalid_format"},
		{"a label not in UTF-8", layout(labelField("po\xffd")), "/message_layout/fields/0/label", "invalid_format"},
		{"a label on another field", layout(routing.LayoutField{Field: "severity", Label: "level"}),
			"/message_layout/fields/0/label", "invalid_format"},
		{"a field twice, once with an empty label", layout(field("severity"),
			routing.LayoutField{Field: "severity", Label: ""}), "/message_layout/fields/1", "duplicate"},
		{"a field outside the catalogue", layout(field("colour")), "/message_layout/fields/0/field",
			"invalid_format"},
		{"eleven fields", layout(eleven...), "/message_layout/fields", "too_long"},
		{"no values listed", with(func(l *routing.MessageLayout) { l.AlertsListed = 0 }),
			"/message_layout/alerts_listed", "out_of_range"},
		{"21 values listed", with(func(l *routing.MessageLayout) { l.AlertsListed = 21 }),
			"/message_layout/alerts_listed", "out_of_range"},
		{"a block twice", with(func(l *routing.MessageLayout) { l.Order = []string{"fields", "text", "fields", "alerts"} }),
			"/message_layout/order/2", "duplicate"},
		{"an unknown block", with(func(l *routing.MessageLayout) { l.Order = []string{"fields", "footer"} }),
			"/message_layout/order/1", "invalid_format"},
		{"three blocks", with(func(l *routing.MessageLayout) { l.Order = []string{"fields", "text", "alerts"} }),
			"/message_layout/order", "invalid_format"},
		{"no order", with(func(l *routing.MessageLayout) { l.Order = nil }), "/message_layout/order", "invalid_format"},
		{"a duplicate before too many fields", layout(append(slices.Clone(eleven), field("route"))...),
			"/message_layout/fields/11", "duplicate"},
		{"too many fields before the values listed", with(func(l *routing.MessageLayout) {
			l.Fields, l.AlertsListed = eleven, 0
		}), "/message_layout/fields", "too_long"},
	} {
		err := tc.layout.Validate()
		f, ok := errors.AsType[*routing.FieldError](err)
		if !ok || f.Pointer != tc.pointer || f.Code != tc.code || f.Detail == "" {
			t.Errorf("%s: %v, want %s at %s", tc.name, err, tc.code, tc.pointer)
		}
	}
	for _, tc := range []struct {
		name   string
		layout routing.MessageLayout
	}{
		{"ten fields", layout(ten...)},
		{"no fields", layout()},
		{"the four fields of C-38.AC-2", layout(field("severity"), field("started"), field("firing_total"),
			labelField("cluster"))},
		{"one value listed", with(func(l *routing.MessageLayout) { l.AlertsListed = 1 })},
		{"20 values listed", with(func(l *routing.MessageLayout) { l.AlertsListed = 20 })},
		{"every block hidden", with(func(l *routing.MessageLayout) {
			l.ShowSummary, l.ShowDescription, l.ShowLabels, l.ShowAlerts, l.ShowLinks = false, false, false, false, false
		})},
		{"the Alert list first", with(func(l *routing.MessageLayout) {
			l.Order = []string{"alerts", "fields", "text", "labels"}
		})},
		{"a label in another script", layout(labelField("кластер"))},
		{"an empty label on another field, which is no label", layout(routing.LayoutField{Field: "severity", Label: ""},
			labelField("cluster"))},
	} {
		if err := tc.layout.Validate(); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// TestMessageLayoutEqual: two layouts are equal only when the order, the fields with their labels and every setting
// are.
func TestMessageLayoutEqual(t *testing.T) {
	base := layout(field("severity"), labelField("cluster"))
	if !base.Equal(layout(field("severity"), labelField("cluster"))) {
		t.Error("the same layout differs")
	}
	for name, change := range map[string]func(*routing.MessageLayout){
		"order":            func(l *routing.MessageLayout) { l.Order = []string{"text", "fields", "alerts", "labels"} },
		"fields":           func(l *routing.MessageLayout) { l.Fields = []routing.LayoutField{field("severity")} },
		"label":            func(l *routing.MessageLayout) { l.Fields[1].Label = "namespace" },
		"show_summary":     func(l *routing.MessageLayout) { l.ShowSummary = false },
		"show_description": func(l *routing.MessageLayout) { l.ShowDescription = true },
		"show_labels":      func(l *routing.MessageLayout) { l.ShowLabels = false },
		"show_alerts":      func(l *routing.MessageLayout) { l.ShowAlerts = false },
		"alerts_listed":    func(l *routing.MessageLayout) { l.AlertsListed = 3 },
		"show_links":       func(l *routing.MessageLayout) { l.ShowLinks = false },
	} {
		other := layout(field("severity"), labelField("cluster"))
		change(&other)
		if base.Equal(other) {
			t.Errorf("a changed %s is equal", name)
		}
	}
}
