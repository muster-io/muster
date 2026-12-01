// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package routing

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The four movable blocks of a message layout (C-38.FR-2), in the order of Muster's default.
const (
	BlockFields = "fields"
	BlockText   = "text"
	BlockLabels = "labels"
	BlockAlerts = "alerts"
)

// The fields of the catalogue of a message layout (C-38.FR-2): Severity, Route, Teams and Started of C-29.FR-1, "Firing
// / total", and a label by its name.
const (
	FieldSeverity    = "severity"
	FieldRoute       = "route"
	FieldTeams       = "teams"
	FieldStarted     = "started"
	FieldFiringTotal = "firing_total"
	FieldLabel       = "label"
)

// The built-in limits of a message layout, which are not settings of the Organization.
const (
	// LayoutFields is message.layout_fields: the most fields a layout holds, the fields Slack takes in one section
	// (F-149).
	LayoutFields = 10
	// MinAlertsListed and MaxAlertsListed bound route.message_layout_alerts_listed (P-93).
	MinAlertsListed = 1
	MaxAlertsListed = 20
	// DefaultAlertsListed is message.compact_alerts_listed (P-83), the values Muster's default lists, which
	// messages.CompactAlertsListed also is.
	DefaultAlertsListed = 5

	messageLayoutField = "/message_layout"
	// labelNameReserved are the characters besides spaces and control characters that a label name cannot hold.
	labelNameReserved = "{}!=~,\\\"'`"
)

// blocks are the movable blocks in the order of Muster's default, and catalogue the fields a layout may show.
var (
	blocks    = []string{BlockFields, BlockText, BlockLabels, BlockAlerts}
	catalogue = []string{FieldSeverity, FieldRoute, FieldTeams, FieldStarted, FieldFiringTotal, FieldLabel}
)

// MessageLayout is the message layout of a Route (route.message_layout, C-38.FR-2): the order of the four movable
// blocks between the title and the notices, hidden ones included, the fields in their order, whether the summary, the
// description, the key labels, the Alert list and the other links show, and how many values the Alert list names. The
// key labels it shows stay the Route's "Labels in the message" (C-29.FR-2), of which it holds no copy.
type MessageLayout struct {
	Order           []string      `json:"order"`
	Fields          []LayoutField `json:"fields"`
	ShowSummary     bool          `json:"show_summary"`
	ShowDescription bool          `json:"show_description"`
	ShowLabels      bool          `json:"show_labels"`
	ShowAlerts      bool          `json:"show_alerts"`
	AlertsListed    int           `json:"alerts_listed"`
	ShowLinks       bool          `json:"show_links"`
}

// LayoutField is a field of a message layout: a field of the catalogue, and for FieldLabel the name of the label.
type LayoutField struct {
	Field string `json:"field"`
	Label string `json:"label,omitempty"`
}

// DefaultMessageLayout is Muster's default layout, the layout of C-29.FR-1: the fields Severity, Route, Teams and
// Started, then the summary and the description, the key labels and the Alert list with message.compact_alerts_listed
// values, and the other links. It is never stored, so that a Route without a layout of its own follows later releases
// (C-38.FR-1).
func DefaultMessageLayout() MessageLayout {
	fields := []LayoutField{{Field: FieldSeverity}, {Field: FieldRoute}, {Field: FieldTeams}, {Field: FieldStarted}}
	return MessageLayout{Order: slices.Clone(blocks), Fields: fields, ShowSummary: true, ShowDescription: true,
		ShowLabels: true, ShowAlerts: true, AlertsListed: DefaultAlertsListed, ShowLinks: true}
}

// Validate refuses a layout that cannot be stored (C-38.FR-4), at its pointer in a request body that holds it as
// message_layout, in the order the API lists the refusals: a block or a field given twice is a duplicate, a block or a
// field outside its list, an order without the four blocks, a label field without a valid label name and another field
// with a label are invalid_format — an empty label on another field is no label — more than LayoutFields fields
// too_long, and an Alert list outside MinAlertsListed to
// MaxAlertsListed values out_of_range. Request validation refuses an unknown block or field before.
func (l MessageLayout) Validate() error {
	order := messageLayoutField + "/order"
	for i, b := range l.Order {
		pointer := order + "/" + strconv.Itoa(i)
		switch {
		case slices.Contains(l.Order[:i], b):
			return &FieldError{Pointer: pointer, Code: CodeDuplicate, Detail: "The block is already in the order."}
		case !slices.Contains(blocks, b):
			return &FieldError{Pointer: pointer, Code: CodeInvalidFormat,
				Detail: "The blocks are fields, text, labels and alerts."}
		}
	}
	if len(l.Order) != len(blocks) {
		return &FieldError{Pointer: order, Code: CodeInvalidFormat,
			Detail: "The order lists the four blocks fields, text, labels and alerts, each once."}
	}
	seen := make(map[string]bool, len(l.Fields))
	for i, f := range l.Fields {
		pointer := messageLayoutField + "/fields/" + strconv.Itoa(i)
		key := f.key()
		switch {
		case seen[key]:
			return &FieldError{Pointer: pointer, Code: CodeDuplicate, Detail: "The field is already in the layout."}
		case !slices.Contains(catalogue, f.Field):
			return &FieldError{Pointer: pointer + "/field", Code: CodeInvalidFormat,
				Detail: "This is not a field of the catalogue."}
		case f.Field == FieldLabel && !validLabelName(f.Label):
			return &FieldError{Pointer: pointer + "/label", Code: CodeInvalidFormat,
				Detail: "A label field names a label: not empty, without spaces and without any of { } ! = ~ , \\ \" ' `."}
		case f.Field != FieldLabel && f.Label != "":
			return &FieldError{Pointer: pointer + "/label", Code: CodeInvalidFormat,
				Detail: "Only a label field names a label."}
		}
		seen[key] = true
	}
	if len(l.Fields) > LayoutFields {
		return &FieldError{Pointer: messageLayoutField + "/fields", Code: CodeTooLong,
			Detail: fmt.Sprintf("A layout has at most %d fields.", LayoutFields)}
	}
	if l.AlertsListed < MinAlertsListed || l.AlertsListed > MaxAlertsListed {
		return &FieldError{Pointer: messageLayoutField + "/alerts_listed", Code: CodeOutOfRange,
			Detail: fmt.Sprintf("The Alert list names from %d to %d values.", MinAlertsListed, MaxAlertsListed)}
	}
	return nil
}

// key names the field f once, so that a field given twice is found: the field of the catalogue, and for a label field
// its label too. An empty label on another field is no label at all.
func (f LayoutField) key() string {
	if f.Field != FieldLabel {
		return f.Field
	}
	return f.Field + "\x00" + f.Label
}

// validLabelName reports whether name is a label name that Alertmanager's matchers take without quotes: not empty,
// valid UTF-8, with no space, no control character and none of labelNameReserved. Label names outside Prometheus's form
// that a Group key takes, such as app-name and k8s.app, are taken.
func validLabelName(name string) bool {
	if name == "" || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(labelNameReserved, r) {
			return false
		}
	}
	return true
}

// Equal reports whether l and o are the same layout.
func (l MessageLayout) Equal(o MessageLayout) bool {
	return slices.Equal(l.Order, o.Order) && slices.Equal(l.Fields, o.Fields) && l.ShowSummary == o.ShowSummary &&
		l.ShowDescription == o.ShowDescription && l.ShowLabels == o.ShowLabels && l.ShowAlerts == o.ShowAlerts &&
		l.AlertsListed == o.AlertsListed && l.ShowLinks == o.ShowLinks
}

// clone is a copy of l that shares no slice with it, with empty lists rather than nil ones.
func (l MessageLayout) clone() MessageLayout {
	out := l
	out.Order = append([]string{}, l.Order...)
	out.Fields = append([]LayoutField{}, l.Fields...)
	return out
}

// messageLayoutOf is the layout of a Route's own that a write of in stores, nil for Muster's default: on a creation,
// before is nil and the Route follows the default unless in asks for a layout of its own; on an update, an omitted
// choice keeps the stored one and an omitted layout the stored layout. A layout of its own without a layout to keep is
// required, and only a layout of its own is checked: Muster's default that a read gives, sent back unchanged with
// own_message_layout false, is ignored (C-38.FR-15).
func messageLayoutOf(in Input, before *Route) (*MessageLayout, error) {
	own := before != nil && before.OwnMessageLayout
	if in.OwnMessageLayout != nil {
		own = *in.OwnMessageLayout
	}
	switch {
	case !own:
		return nil, nil
	case in.MessageLayout != nil:
		if err := in.MessageLayout.Validate(); err != nil {
			return nil, err
		}
		l := in.MessageLayout.clone()
		return &l, nil
	case before != nil && before.OwnMessageLayout:
		l := before.MessageLayout.clone()
		return &l, nil
	}
	return nil, &FieldError{Pointer: messageLayoutField, Code: CodeRequired,
		Detail: "A Route with a message layout of its own gives it."}
}

// storedLayout is the value of routes.message_layout for the layout of a Route's own, nil for Muster's default.
func storedLayout(own *MessageLayout) ([]byte, error) {
	if own == nil {
		return nil, nil
	}
	b, err := json.Marshal(own)
	if err != nil {
		return nil, fmt.Errorf("write the message layout: %w", err)
	}
	return b, nil
}

// layoutOf is the effective layout of a Route whose routes.message_layout is stored, and whether it is its own:
// Muster's default as it is now while the column is null. A stored layout that does not parse or that Validate
// refuses — a JSON null, or a block, a field or a bound of a later version — reads as Muster's default marked as the
// Route's own, so that the Route stays readable and writable and a read never breaks the API's enums: sent back
// unchanged it writes nothing, a reset stores null and a new layout replaces it. The renderer reports such a layout
// (S-211); a read of the Route logs nothing.
func layoutOf(stored []byte) (MessageLayout, bool) {
	if stored == nil {
		return DefaultMessageLayout(), false
	}
	var l MessageLayout
	if err := json.Unmarshal(stored, &l); err != nil || l.Validate() != nil {
		return DefaultMessageLayout(), true
	}
	return l.clone(), true
}
