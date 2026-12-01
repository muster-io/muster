// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/muster-io/muster/internal/routing"
)

// The four movable blocks of a Root message between its title and its notices (C-38.FR-2), as Message.Order names
// them: the fields, the text — the summary and the description — the key labels and the Alert list.
const (
	BlockFields = routing.BlockFields
	BlockText   = routing.BlockText
	BlockLabels = routing.BlockLabels
	BlockAlerts = routing.BlockAlerts
)

// LayoutSetting is the setting a stored layout that cannot be read is reported by, in the template of the log event
// fallback_template_used: the Route's message layout, route.message_layout.
const LayoutSetting = "message_layout"

// defaultOrder is the order of the blocks in Muster's default layout, items 2 to 5 of C-29.FR-1.
var defaultOrder = []string{BlockFields, BlockText, BlockLabels, BlockAlerts}

// LayoutSettings is the message layout of a Route as the renderer reads it (C-38.FR-2): routes.message_layout parsed,
// or DefaultLayout for a Route without a layout of its own. Source carries it on its Route beside the Route's "Labels in
// the message", so that a preview or a test message passes an unsaved one the same way. The package does not check it:
// routing did when it was saved (C-38.FR-4).
type LayoutSettings routing.MessageLayout

// DefaultLayout is Muster's default layout with compactAlertsListed values in the Alert list: the layout of
// C-29.FR-1, built from routing's default, whose blocks, fields and switches are C-29's, so that a Route without a
// layout of its own renders byte for byte as before the editor (C-38.FR-1, AC-1).
func DefaultLayout(compactAlertsListed int) LayoutSettings {
	l := LayoutSettings(routing.DefaultMessageLayout())
	l.AlertsListed = compactAlertsListed
	return l
}

// ParseLayout is the layout a Route renders with from what routes.message_layout stores: DefaultLayout for null. A
// stored layout that does not parse, or that routing's checks refuse — a JSON null, or a block, a field or a bound of a
// later version — renders as DefaultLayout too, with the error that says why, which the renderer logs and which never
// fails a delivery; routing reads such a layout as the default as well (S-210).
func ParseLayout(stored []byte) (LayoutSettings, error) {
	if stored == nil {
		return DefaultLayout(CompactAlertsListed), nil
	}
	var l routing.MessageLayout
	if err := json.Unmarshal(stored, &l); err != nil {
		return DefaultLayout(CompactAlertsListed), fmt.Errorf("read the message layout: %w", err)
	}
	if err := l.Validate(); err != nil {
		return DefaultLayout(CompactAlertsListed), fmt.Errorf("check the message layout: %w", err)
	}
	return LayoutSettings(l), nil
}

// order is the order of the blocks of l: its own, without a name that is no block or that comes again, and with a
// missing block added in the order of Muster's default, so that a layout given without its checks — the zero value
// included — never loses a block.
func (l LayoutSettings) order() []string {
	return normalOrder(l.Order)
}

// messageOrder is the order a Root message of l carries: nil for the order of Muster's default, so that the Desired
// state of such a message, whose hash is that of its JSON, is the same as before the layout and as under the default.
func (l LayoutSettings) messageOrder() []string {
	o := l.order()
	if slices.Equal(o, defaultOrder) {
		return nil
	}
	return o
}

// orderFor is the order that the Root message m of the layout l carries in markup (C-38.FR-6, FR-14). In CommonMark
// it is the order of l whole, hidden blocks included, which a bridge's layout names (S-212). In any other markup it
// holds only what changes the message as its messenger shows it — the blocks that show anything, a template's body as
// the text, and in Markdown no fields, which Mattermost draws under the attachment's text wherever their block stands
// (F-148) — so that a change of the layout that shows nothing new changes no Desired state and edits no Root message;
// nil when Muster's default order shows the same, as it always does for Muster's default.
func orderFor(m Message, l LayoutSettings, markup Markup) []string {
	if markup == MarkupCommonMark {
		return l.messageOrder()
	}
	shown := shownOrder(m, l.order(), markup)
	if slices.Equal(shown, shownOrder(m, defaultOrder, markup)) {
		return nil
	}
	return shown
}

// shownOrder are the blocks of order that m shows in markup, in that order: a template's body, which stands at the
// place of the first block but the fields, as the text — the text, the key labels and the Alert list are empty beside
// it — and in Markdown no fields.
func shownOrder(m Message, order []string, markup Markup) []string {
	slot := order[slices.IndexFunc(order, func(b string) bool { return b != BlockFields })]
	var out []string
	for _, b := range order {
		switch {
		case b == slot && m.Body != nil:
			out = append(out, BlockText)
		case b == BlockFields && markup == MarkupMarkdown:
		case shows(m, b):
			out = append(out, b)
		}
	}
	return out
}

// shows reports whether the block b of m shows anything.
func shows(m Message, b string) bool {
	switch b {
	case BlockFields:
		return len(m.Fields) > 0
	case BlockText:
		return strings.TrimSpace(m.Summary) != "" || strings.TrimSpace(m.Description) != ""
	case BlockLabels:
		return len(m.KeyLabels) > 0
	}
	return m.AlertsLine != nil
}

// AlertsLast reports whether no block follows the Alert list in the order of m: its own order ends with it or has no
// Alert list, which then shows nothing and stands last, or m has Muster's default order. An adapter that keeps the
// notices with the Alerts in Muster's default keeps them there then.
func AlertsLast(m Message) bool {
	i := slices.Index(m.Order, BlockAlerts)
	return i < 0 || i == len(m.Order)-1
}

// alertsListed is how many values the Alert list of l names: CompactAlertsListed for a layout without a number.
func (l LayoutSettings) alertsListed() int {
	if l.AlertsListed < 1 {
		return CompactAlertsListed
	}
	return l.AlertsListed
}

// labelFields are the names of the labels l shows as fields, which the key labels leave out (C-38.FR-2).
func (l LayoutSettings) labelFields() []string {
	var out []string
	for _, f := range l.Fields {
		if f.Field == routing.FieldLabel && f.Label != "" {
			out = append(out, f.Label)
		}
	}
	return out
}

// normalOrder is order without a name that is no block or that comes again, followed by the blocks it lacks in the
// order of Muster's default.
func normalOrder(order []string) []string {
	out := make([]string, 0, len(defaultOrder))
	for _, b := range order {
		if slices.Contains(defaultOrder, b) && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	for _, b := range defaultOrder {
		if !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

// BlockOrder is the order of the four movable blocks of the Root message m (C-38.FR-2): the order of its Route's
// layout, or Muster's default — fields, text, labels, alerts — for a message without one, the Fallback template's, a
// Thread reply's and a Desired state stored before the layout included. A hidden block keeps its place in it.
func BlockOrder(m Message) []string {
	if len(m.Order) == 0 {
		return slices.Clone(defaultOrder)
	}
	return normalOrder(m.Order)
}

// BodyBlock is the block at whose place the body of a Route's root_message template stands (C-38.FR-8): the first of
// the text, the key labels and the Alert list in the order of m, which the body renders as one.
func BodyBlock(m Message) string {
	order := BlockOrder(m)
	return order[slices.IndexFunc(order, func(b string) bool { return b != BlockFields })]
}
