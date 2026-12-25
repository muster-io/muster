// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/routing"
)

// The default Root message (C-29.FR-1): the limits of its Alerts and the labels a new-Alert Thread reply leaves out.

// AlertsListed is message.alerts_listed: the distinct values of each label that differs between the Alerts that the
// Fallback template keeps for shortening, at most AlertsListed per label, and the Alerts a preview of a line template
// reads.
const AlertsListed = 10

// CompactAlertsListed is message.compact_alerts_listed (P-83): the values of the distinguishing label a Root message
// lists before "…and K more" (C-29.FR-3).
const CompactAlertsListed = 5

// excludedLabels are left out of the lines of a new-Alert Thread reply (C-12.FR-1 of L1).
var excludedLabels = []string{"severity", "environment", "prometheus", "alertname"}

// frame is what Muster always shows around the body (C-12.FR-2, C-29.FR-5): the colour of the status, the heading
// linked to the Alert Group page with the status as a word, the fields of the layout, the links starting with "Open in
// Muster" — the others only when the layout shows them (C-38.FR-2) — the notices that apply, the footer and the buttons
// of the status, with the id of the key that signed them.
func (r *Renderer) frame(src *Source, lang string, sign bool, layout LayoutSettings) (Message, string) {
	url := r.GroupURL(src.PublicID)
	m := Message{Kind: KindRoot, Language: lang, TimeZone: src.TimeZone, Colour: src.Status,
		Heading:    &Heading{Number: src.Number, Title: Value(src.Title), URL: url},
		StatusWord: T(lang, "status."+src.Status, nil), Fields: fields(src, lang, layout),
		Links:   r.messageLinks(src, lang, layout.ShowLinks),
		Notices: notices(src, lang), Footer: footer(src, lang, named), Buttons: []Button{}}
	token := func(i int, _ string) string { return FooterToken(i) }
	if f := footer(src, lang, token); len(src.FooterUsers) > 0 && f != m.Footer {
		m.Footers = make(map[string]string, len(src.FooterUsers))
		m.FooterUsers = make(map[string]FooterUser, len(src.FooterUsers))
		for space, u := range src.FooterUsers {
			m.Footers[space] = f
			m.FooterUsers[space] = footerUserOf(u)
		}
	}
	if src.Status == ColourFiring {
		assigneeFooters(&m, src, lang)
	}
	keyID := ""
	for _, b := range buttons.ForStatus(src.Status, len(src.Route.SnoozeDurations)) {
		label := RootButtonLabel(lang, b, src.Route.SnoozeDurations, src.WorkdayStart, src.WeekStart)
		btn := Button{Command: b.Command, Argument: b.Argument, Label: label}
		if sign && r.keys != nil {
			action := buttons.Action{Subject: buttons.SubjectRoot, PublicID: src.PublicID,
				Command: b.Command, Argument: b.Argument}
			if b.Command == buttons.CommandSnooze && src.presentation != nil {
				action.Revision = src.presentation.SnoozeButtonRevisions[b.Argument]
			}
			id, kid, err := buttons.Sign(r.keys, action)
			if err == nil {
				btn.ActionID, btn.KeyID, keyID = id, kid, kid
			}
		}
		m.Buttons = append(m.Buttons, btn)
	}
	return m, keyID
}

// attachedLine is the Root message of the attached Alert Group src in markup (C-37.FR-10), without fields, text,
// labels, Alerts, footer or buttons, whatever its status, and without its Route's templates or layout. In a messenger
// it is one line, "Attached to #{M} {title}" in lang, linked to the main Alert Group's page, with neither its own
// heading nor its status nor a colour of one, so that the status it follows changes nothing there and edits nothing
// (C-37.FR-7). In CommonMark, a bridge's, it also has what the `layout` of the Bridge protocol requires — its number,
// title and status, as its heading, colour and word — with the line as its one notice and "Open #{M} in Muster" as its
// one link (HasLayout, C-29.FR-8, journal D764), so a bridge's Root message follows the status.
func (r *Renderer) attachedLine(src *Source, lang string, markup Markup) Message {
	m := src.AttachedTo
	number := strconv.FormatInt(m.Number, 10)
	title := strings.Join(strings.Fields(Value(m.Title)), " ")
	line := T(lang, "notice.attachedTo", Args{"number": number, "title": title})
	if markup != MarkupCommonMark {
		return Message{Kind: KindRoot, Language: lang, TimeZone: src.TimeZone,
			Links: []Link{{Text: line, URL: r.GroupURL(m.PublicID)}}, Buttons: []Button{}, Attached: true}
	}
	return Message{Kind: KindRoot, Language: lang, TimeZone: src.TimeZone, Colour: src.Status,
		Heading:    &Heading{Number: src.Number, Title: Value(src.Title), URL: r.GroupURL(src.PublicID)},
		StatusWord: T(lang, "status."+src.Status, nil), Notices: []string{line},
		Links:   []Link{{Text: T(lang, "link.openMain", Args{"number": number}), URL: r.GroupURL(m.PublicID)}},
		Buttons: []Button{}, Attached: true}
}

// messageLinks are the links of the Root message of src (C-12.FR-9): "Open in Muster", then with others the links of
// the Alert Group, which a layout may hide (C-38.FR-2).
func (r *Renderer) messageLinks(src *Source, lang string, others bool) []Link {
	open := []Link{{Text: T(lang, "link.open", nil), URL: r.GroupURL(src.PublicID)}}
	if !others {
		return open
	}
	return append(open, linksOf(src.Links, lang)...)
}

// linksOf are the links of an Alert Group as a message shows them (C-12.FR-1 item 9): a Link rule's by its name, the
// annotations and the generatorURL by their built-in names in the message's language.
func linksOf(ls []links.Link, lang string) []Link {
	out := make([]Link, 0, len(ls))
	for _, l := range ls {
		text := Value(l.Name)
		if l.Kind != links.KindRule {
			text = T(lang, "link."+l.Kind, nil)
		}
		out = append(out, Link{Text: text, URL: l.URL})
	}
	return out
}

// RootButtonLabel is also used to check an applied 0.2.5 button against
// the pinned duration or calendar without parsing translated text.
func RootButtonLabel(lang string, b buttons.Button, durations []int64, workdayStart, weekStart string) string {
	if b.Command == buttons.CommandSnooze && buttons.IsPreset(b.Argument) {
		return PresetLabel(lang, b.Argument, workdayStart, weekStart)
	}
	return buttonLabel(lang, b, durations)
}

// buttonLabel is the label of a button: "Ack", "Resolve", "Snooze 1 h" …
func buttonLabel(lang string, b buttons.Button, durations []int64) string {
	if b.Command == buttons.CommandSnooze && b.Argument < len(durations) {
		return T(lang, "button.snooze", Args{"duration": Duration(lang, durations[b.Argument])})
	}
	return T(lang, "button."+map[string]string{buttons.CommandAcknowledge: "acknowledge",
		buttons.CommandUnacknowledge: "unacknowledge", buttons.CommandResolve: "resolve",
		buttons.CommandUnsnooze: "unsnooze", buttons.CommandStillOnIt: "stillOnIt"}[b.Command], nil)
}

// PresetLabel is the label of the Snooze button of a Snooze preset in lang (C-10.FR-18), by the argument of the
// button: "Until tomorrow 09:00" for buttons.ArgumentTomorrow and "Until Monday 09:00" — «До понедельника 09:00» —
// for buttons.ArgumentWeekStart, from workdayStart, organization.workday_start as HH:MM, and weekStart,
// organization.week_start from monday to sunday; empty for any other argument.
func PresetLabel(lang string, argument int, workdayStart, weekStart string) string {
	switch argument {
	case buttons.ArgumentTomorrow:
		return T(lang, "button.snoozeTomorrow", Args{"time": workdayStart})
	case buttons.ArgumentWeekStart:
		return T(lang, "button.snoozeWeekStart", Args{"day": T(lang, "button.snoozeWeekStartDay."+weekStart, nil),
			"time": workdayStart})
	}
	return ""
}

// notices are the notices of reference.md that apply to src (item 6): resolved with its main Alert Group
// (C-37.FR-6), still firing after a manual resolve, Unclaimed, the Reopen count and, on an open main Alert Group, the
// Alert Groups attached to it (C-37.FR-11). Delivery adds the late, deleted and final notes at call time.
func notices(src *Source, lang string) []string {
	var out []string
	if src.Status == ColourResolved && src.ResolvedWith != 0 {
		out = append(out, T(lang, "notice.resolvedWith", Args{"number": strconv.FormatInt(src.ResolvedWith, 10)}))
	}
	if src.Status == ColourResolved && src.ResolvedByKind == "user" && src.FiringCount > 0 {
		out = append(out, N(lang, "notice.stillFiring", src.FiringCount, nil))
	}
	if src.Unclaimed && src.Status != ColourResolved {
		out = append(out, T(lang, "notice.unclaimed", nil))
	}
	if src.ReopenCount > 0 {
		out = append(out, T(lang, "notice.reopened", Args{"count": strconv.FormatInt(src.ReopenCount, 10)}))
	}
	if line := attachedGroups(src, lang); line != "" {
		out = append(out, line)
	}
	return out
}

// AttachedListed is how many numbers the line of a main Alert Group lists before "+{K} more" (C-37.FR-11).
const AttachedListed = 5

// attachedGroups is the line of the open main Alert Group src, "Attached: #1288, #1290", with at most AttachedListed
// numbers and then "+{K} more", without links (C-37.FR-11); empty when nothing is attached to it, and for a resolved
// one, whose resolve ended every attachment in its transaction (C-37.FR-6).
func attachedGroups(src *Source, lang string) string {
	if src.Status == ColourResolved || src.AttachedCount == 0 || len(src.AttachedNumbers) == 0 {
		return ""
	}
	listed := src.AttachedNumbers[:min(len(src.AttachedNumbers), AttachedListed)]
	numbers := make([]string, len(listed))
	for i, n := range listed {
		numbers[i] = "#" + strconv.FormatInt(n, 10)
	}
	joined := strings.Join(numbers, ", ")
	if more := src.AttachedCount - int64(len(listed)); more > 0 {
		return N(lang, "notice.attachedGroupsMore", more, Args{"numbers": joined})
	}
	return T(lang, "notice.attachedGroups", Args{"numbers": joined})
}

// footer is item 7 (C-29.FR-1): before an acknowledgement the Assignees, each with the owning Team of their chain —
// "Assignees: @ivan (devops), @petr (payments)" — otherwise who acknowledged, without a Team (P-89) and with
// "· Escalation chains stopped" when the acknowledgement stopped running chains, snoozed or resolved the Alert Group,
// or why the system resolved it. The i-th person is written by user from their Muster display name: the name made
// safe, or the trusted token of the person that an adapter writes as its messenger's Mention where they have an
// Account link (C-12.FR-12).
func footer(src *Source, lang string, user func(i int, name string) string) string {
	switch src.Status {
	case ColourFiring:
		if len(src.Assignees) == 0 {
			return ""
		}
		// "{person} ({team})" reads the same in both languages, so it is no text of its own.
		people := make([]string, len(src.Assignees))
		for i, a := range src.Assignees {
			people[i] = user(i, a.Name)
			if a.Team != "" {
				people[i] += " (" + Value(a.Team) + ")"
			}
		}
		return T(lang, "footer.assignees", Args{"people": strings.Join(people, ", ")})
	case ColourAcknowledged:
		f := T(lang, "footer.acknowledged", Args{"user": user(0, src.Owner)})
		if src.ChainsStopped {
			f += " · " + T(lang, "footer.chainsStopped", nil)
		}
		return f
	case ColourSnoozed:
		if src.SnoozeUntil == nil {
			return T(lang, "footer.snoozedNoEnd", Args{"user": user(0, src.SnoozedBy)})
		}
		return T(lang, "footer.snoozed", Args{"user": user(0, src.SnoozedBy),
			"time": FullTime(*src.SnoozeUntil, src.TimeZone)})
	case ColourResolved:
		if src.ResolvedByKind == "user" {
			return T(lang, "footer.resolvedBy", Args{"user": user(0, src.ResolvedBy)})
		}
		return T(lang, "footer.resolvedAutomatically", Args{"reason": reason(lang, src.ResolveReason)})
	}
	return ""
}

// named writes a person of the footer by their Muster display name, made safe.
func named(_ int, name string) string { return Value(name) }

// footerUserOf is a person of a footer as the Desired state keeps them.
func footerUserOf(u mentions.User) FooterUser {
	return FooterUser{Name: u.Name, Username: u.Username, ExternalID: u.ExternalID, DisplayName: u.DisplayName}
}

// assigneeFooters gives the footer of the Assignees of the firing src in m one text per identity space where one of
// them has an Account link, with the token of each such Assignee there and the name of the others, and the Assignees
// in the order of its tokens, so that an adapter writes the linked ones as its messenger's Mentions (C-29.FR-1,
// C-12.FR-12).
func assigneeFooters(m *Message, src *Source, lang string) {
	spaces := map[string]bool{}
	for _, a := range src.Assignees {
		for space := range a.Links {
			spaces[space] = true
		}
	}
	for space := range spaces {
		people := make([]FooterUser, len(src.Assignees))
		for i, a := range src.Assignees {
			if u, ok := a.Links[space]; ok {
				people[i] = footerUserOf(u)
			}
		}
		if m.Footers == nil {
			m.Footers, m.FooterPeople = map[string]string{}, map[string][]FooterUser{}
		}
		m.Footers[space] = footer(src, lang, func(i int, name string) string {
			if _, ok := src.Assignees[i].Links[space]; ok {
				return FooterToken(i)
			}
			return Value(name)
		})
		m.FooterPeople[space] = people
	}
}

// reason is why the system resolved an Alert Group, in words.
func reason(lang, r string) string {
	if r == "" {
		r = "resolved"
	}
	return T(lang, "reason."+r, nil)
}

// fields are the fields of the Root message of src in the order of the layout (C-38.FR-2): by default item 2 of
// C-29.FR-1 — the Severity level, the Route, the Teams and the start, absolute in the Organization's time zone — and
// "Firing / total", the firing Alerts and all Alerts of the Alert Group, and a label by its name, with the value rules
// of a key label. Teams is left out when the Alert Group has none (C-25.FR-6), and a label when no Alert has it.
func fields(src *Source, lang string, layout LayoutSettings) []Label {
	var out []Label
	for _, f := range layout.Fields {
		switch f.Field {
		case routing.FieldSeverity:
			out = append(out, Label{Name: T(lang, "field.severity", nil), Value: Value(src.SeverityLevel)})
		case routing.FieldRoute:
			out = append(out, Label{Name: T(lang, "field.route", nil), Value: Value(src.Route.Name)})
		case routing.FieldTeams:
			if len(src.Teams) == 0 {
				continue
			}
			names := make([]string, len(src.Teams))
			for i, t := range src.Teams {
				names[i] = Value(t)
			}
			out = append(out, Label{Name: T(lang, "field.teams", nil), Value: strings.Join(names, ", ")})
		case routing.FieldStarted:
			out = append(out, Label{Name: T(lang, "field.started", nil), Value: FullTime(src.StartedAt, src.TimeZone)})
		case routing.FieldFiringTotal:
			firing, total := firingTotal(src)
			out = append(out, Label{Name: T(lang, "field.firingTotal", nil),
				Value: strconv.FormatInt(firing, 10) + " / " + strconv.FormatInt(total, 10)})
		case routing.FieldLabel:
			if k, ok := keyLabel(src, keyAlerts(src), f.Label); ok {
				out = append(out, Label{Name: k.Name, Value: k.ValueText(lang)})
			}
		}
	}
	return out
}

// firingTotal are the firing Alerts and all Alerts of src, each Alert once (C-38.FR-2): its count of firing Alerts, or
// those it read when that is more, as for a sample of a preview, and the total that "…and K more" counts.
func firingTotal(src *Source) (int64, int64) {
	alerts := distinctAlerts(src.Alerts)
	total := int64(len(alerts)) + max(src.TotalAlerts-int64(len(src.Alerts)), 0)
	firing := int64(0)
	for _, a := range alerts {
		if a.Firing {
			firing++
		}
	}
	return max(firing, src.FiringCount), total
}

// compactBody fills items 3 to 5 of the default Root message (C-29.FR-1) that the layout shows (C-38.FR-2): the
// summary and the description as plain text, the key labels of the Route's "Labels in the message" without those the
// layout shows as fields, and the Alerts by their distinguishing label, with the Route's line template when it has
// one, which may fail. A hidden block stays empty. Values are cut and neutralized; the adapters escape them.
func (r *Renderer) compactBody(m *Message, src *Source, markup Markup, layout LayoutSettings) *Failure {
	if layout.ShowSummary {
		m.Summary = Value(src.Summary)
	}
	if layout.ShowDescription {
		m.Description = Value(src.Description)
	}
	if layout.ShowLabels {
		m.KeyLabels = keyLabels(src, layout.labelFields())
	}
	if !layout.ShowAlerts {
		return nil
	}
	line, fail := r.alertsLine(src, markup, false)
	m.AlertsLine = line
	return fail
}

// keyLabels are item 4 (C-29.FR-2): each label of the Route's "Labels in the message", in its order, as its value when
// every firing Alert that has it has the same one, with the number of its values when they differ, and left out when
// no Alert has it, or when the layout shows it as a field, one of asFields (C-38.FR-2).
func keyLabels(src *Source, asFields []string) []KeyLabel {
	alerts := keyAlerts(src)
	var out []KeyLabel
	for _, name := range src.Route.MessageLabels {
		if slices.Contains(asFields, name) {
			continue
		}
		if k, ok := keyLabel(src, alerts, name); ok {
			out = append(out, k)
		}
	}
	return out
}

// keyAlerts are the Alerts whose labels a key label reads: the firing ones, or of an Alert Group without a firing Alert
// its resolved ones.
func keyAlerts(src *Source) []SourceAlert {
	alerts := slices.DeleteFunc(slices.Clone(src.Alerts), func(a SourceAlert) bool { return !a.Firing })
	if len(alerts) == 0 {
		return src.Alerts
	}
	return alerts
}

// keyLabel is the label name of src as a key label (C-29.FR-2) from the Alerts its value is read from: its value when
// every one that has it has the same one, the number of its values when they differ, and false when none has it. An
// Alert Group whose Alerts were not read reads its Group key and common labels.
func keyLabel(src *Source, alerts []SourceAlert, name string) (KeyLabel, bool) {
	values := map[string]bool{}
	for _, a := range alerts {
		if v := a.Labels[name]; v != "" {
			values[v] = true
		}
	}
	if len(alerts) == 0 {
		if v := cmp.Or(src.KeyValues[name], src.CommonLabels[name]); v != "" {
			values[v] = true
		}
	}
	switch len(values) {
	case 0:
		return KeyLabel{}, false
	case 1:
		for v := range values {
			return KeyLabel{Name: Value(name), Value: Value(v)}, true
		}
	}
	return KeyLabel{Name: Value(name), Count: len(values)}, true
}

// distinctAlerts keeps the original C-38 behaviour for sources without
// membership IDs. A profile read already selected the last episode and
// different Integrations can report the same fingerprint.
func distinctAlerts(alerts []SourceAlert) []SourceAlert {
	if len(alerts) != 0 && alerts[0].AlertID != 0 {
		return slices.Clone(alerts)
	}
	seen := make(map[string]bool, len(alerts))
	out := make([]SourceAlert, 0, len(alerts))
	for _, a := range alerts {
		if !seen[a.Fingerprint] {
			seen[a.Fingerprint] = true
			out = append(out, a)
		}
	}
	return out
}

// distinguishingLabel is the label that tells the Alerts apart (C-29.FR-3, P-67): the first of the Instance labels
// whose values differ among them, else the first label, by name, whose values differ, a missing one counting as
// empty; none when every Alert has the same labels.
func distinguishingLabel(alerts []SourceAlert, instance []string, allowed func(string) bool) string {
	if len(alerts) < 2 {
		return ""
	}
	differs := func(name string) bool {
		if !allowed(name) {
			return false
		}
		first := alerts[0].Labels[name]
		return slices.ContainsFunc(alerts[1:], func(a SourceAlert) bool { return a.Labels[name] != first })
	}
	for _, name := range instance {
		if differs(name) {
			return name
		}
	}
	names := map[string]bool{}
	for _, a := range alerts {
		for n := range a.Labels {
			names[n] = true
		}
	}
	for _, n := range slices.Sorted(maps.Keys(names)) {
		if differs(n) {
			return n
		}
	}
	return ""
}

// alertsLine is item 5 (C-29.FR-3): when the Alert Group has more than one Alert, or always for the preview of a line
// template, up to the values of the Route's layout — CompactAlertsListed by default, route.message_layout_alerts_listed
// of a layout of its own (C-38.FR-2) — Alerts — firing ones first, then by the value of the distinguishing label in
// natural order, those without it last — named by that value, or each on a line of its own by the Route's line
// template, with the total for "…and K more". An Alert without the label is listed only by a line template; nil
// without Alerts, and without a line template when no label tells them apart.
func (r *Renderer) alertsLine(src *Source, markup Markup, always bool) (*AlertsLine, *Failure) {
	alerts := distinctAlerts(src.Alerts)
	total := int64(len(alerts)) + max(src.TotalAlerts-int64(len(src.Alerts)), 0)
	if len(alerts) == 0 || (total < 2 && !always) {
		return nil, nil
	}
	label := distinguishingLabel(alerts, src.InstanceLabels, func(name string) bool {
		return src.profileLabelAllowed(markup, "alerts", name)
	})
	if label == "" && src.Route.Line == nil {
		return nil, nil
	}
	slices.SortStableFunc(alerts, func(a, b SourceAlert) int {
		if a.Firing != b.Firing {
			if a.Firing {
				return -1
			}
			return 1
		}
		va, vb := a.Labels[label], b.Labels[label]
		if (va == "") != (vb == "") {
			if va == "" {
				return 1
			}
			return -1
		}
		return naturalCompare(va, vb)
	})
	listed := alerts[:min(len(alerts), src.Route.layout().alertsListed())]
	out := &AlertsLine{Label: Value(label), Total: total}
	for _, a := range listed {
		if v := a.Labels[label]; label != "" && v != "" {
			out.Values = append(out.Values, AlertValue{Value: Value(v), Resolved: !a.Firing})
		}
	}
	t := src.Route.Line
	if t == nil {
		if len(out.Values) == 0 {
			return nil, nil // no listed Alert has the label: no "pod: …and K more"
		}
		return out, nil
	}
	group, loc := r.groupData(src), location(src.TimeZone)
	var failure *Failure
	for _, a := range listed {
		start := r.real.Now()
		text, err := r.execute(TemplateLine, *t, SafeLine(alertData(a, loc), group, markup))
		observe(TemplateLine, r.real.Now().Sub(start))
		if err != nil {
			failure = &Failure{Template: TemplateLine, Error: sandboxError(err)}
			if always || src.presentation == nil || !src.presentation.Legacy {
				return nil, failure
			}
			// Keep the C-38 position and every successful sibling. The
			// identifying label passed this channel's exclusion check.
			replacement := T(language(src.Route.Language), "profile.fallback", nil)
			if v := a.Labels[label]; label != "" && v != "" {
				replacement = Value(label) + ": " + Value(v)
			}
			out.Lines = append(out.Lines, AlertLine{Text: replacement, Resolved: !a.Firing})
			continue
		}
		out.Lines = append(out.Lines, AlertLine{Text: Neutralize(text), Resolved: !a.Firing, Markup: markup})
	}
	return out, failure
}

// distinct are the distinct values of each label, in natural order, at most AlertsListed per label.
func distinct(alerts []SourceAlert, labels []string) []Distinct {
	var out []Distinct
	for _, n := range labels {
		seen := map[string]bool{}
		for _, a := range alerts {
			if v := a.Labels[n]; v != "" {
				seen[v] = true
			}
		}
		values := slices.SortedFunc(maps.Keys(seen), naturalCompare)
		d := Distinct{Label: Value(n)}
		if len(values) > AlertsListed {
			d.More, values = len(values)-AlertsListed, values[:AlertsListed]
		}
		for _, v := range values {
			d.Values = append(d.Values, Value(v))
		}
		if len(d.Values) > 0 {
			out = append(out, d)
		}
	}
	return out
}

// naturalCompare orders strings with their runs of digits compared as numbers: p2 before p10.
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		da, db := digitRun(a), digitRun(b)
		if da > 0 && db > 0 {
			na, nb := strings.TrimLeft(a[:da], "0"), strings.TrimLeft(b[:db], "0")
			if c := cmp.Compare(len(na), len(nb)); c != 0 {
				return c
			}
			if c := strings.Compare(na, nb); c != 0 {
				return c
			}
			a, b = a[da:], b[db:]
			continue
		}
		if a[0] != b[0] {
			return cmp.Compare(a[0], b[0])
		}
		a, b = a[1:], b[1:]
	}
	return cmp.Compare(len(a), len(b))
}

func digitRun(s string) int {
	n := 0
	for n < len(s) && unicode.IsDigit(rune(s[n])) {
		n++
	}
	return n
}

// The built-in templates of each kind and language (C-12.FR-2): an editor starts from their source, which
// previewTemplate returns for an empty template. The built-in Root message template is a starting point in the spirit
// of items 3 to 5 of C-29.FR-1, written with what a template reads — not the default message itself, which is laid
// out item by item from the Route's "Labels in the message" and the distinguishing label, so that shortening can cut
// the items in turn.
var builtinSources = map[string]map[string]string{
	TemplateRootMessage: {
		LanguageEnglish: rootSource("resolved"),
		LanguageRussian: rootSource("закрыт"),
	},
	TemplateLine: {
		LanguageEnglish: lineSource,
		LanguageRussian: lineSource,
	},
	TemplateAckTimeoutNotice: {
		LanguageEnglish: "Nobody has acknowledged #{{ .AlertGroup.Number }} {{ .AlertGroup.Title }} yet.",
		LanguageRussian: "Группу алертов #{{ .AlertGroup.Number }} {{ .AlertGroup.Title }} ещё никто не подтвердил.",
	},
}

// lineSource is the built-in line template: the labels of the Alert without the excluded ones.
const lineSource = `{{ range (.Labels.Remove (stringSlice "alertname" "severity" "environment" "prometheus")).SortedPairs -}}
{{ .Name }}: {{ .Value }} {{ end }}`

// rootSource is the built-in Root message template in a language, the word for a resolved Alert: the summary, the
// common description annotation, the labels of the Group key without alertname and severity as `name=value` — not
// "Labels in the message", which templates do not read — and one line per Alert, every Alert, with its labels that are
// neither excluded, in the Group key nor common.
func rootSource(resolved string) string {
	return `{{ with .AlertGroup.Summary }}{{ . }}
{{ end -}}
{{ with .CommonAnnotations.description }}{{ . }}
{{ end -}}
{{ with (.GroupLabels.Remove (stringSlice "alertname" "severity")).SortedPairs }}{{ range $i, $l := . -}}
{{ if $i }} · {{ end }}{{ $l.Name }}={{ $l.Value }}{{ end }}
{{ end -}}
{{ range .Alerts }}• {{ range (((.Labels.Remove (stringSlice "alertname" "severity" "environment" "prometheus")).Remove $.GroupLabels.Names).Remove $.CommonLabels.Names).SortedPairs -}}
{{ .Name }}: {{ .Value }} {{ end }}{{ if eq .Status "resolved" }}(` + resolved + `){{ end }}
{{ end -}}`
}

// BuiltinSource is the source of the built-in template of a kind in a language; empty for the kinds without one.
func BuiltinSource(kind, lang string) string {
	return builtinSources[kind][language(lang)]
}

// Destination tests and previews (C-16.FR-1, FR-4) render a recent Alert Group of one of the Destination's Routes or
// the built-in example; a test sends its Root message once, marked as a test, with buttons whose action ids name the
// Destination instead of the Alert Group, so that a press changes nothing. Nothing of a test is stored.

// TestSample reads the Alert Group publicID with its Alerts and links, as the source of a Destination test or preview;
// an unknown one is ErrNotFound. Its Route is in Source.Route.
func (r *Renderer) TestSample(ctx context.Context, publicID string) (*Source, error) {
	return r.previewGroup(ctx, r.db, publicID)
}

// TestPreviewed reads the Alert Group publicID as TestSample does, as the preview of the message layout editor offers
// it, for the test message that the editor builds from it (C-38.FR-17): one resolved longer than
// retention.alert_details ago is ErrDetailsRemoved, as the preview refuses it (C-38.FR-11, C-09.FR-16).
func (r *Renderer) TestPreviewed(ctx context.Context, publicID string) (*Source, error) {
	return r.readGroup(ctx, r.db, publicID, true)
}

// TestExample is the built-in example of a Destination test or preview, with the settings of the Default route but
// Muster's default layout, whatever layout the Default route saved (C-38.FR-7): three firing Alerts of one rule in a
// production cluster, ten minutes old.
func (r *Renderer) TestExample(ctx context.Context) (*Source, error) {
	set, err := r.settings(ctx, r.q(r.db), "")
	if err != nil {
		return nil, err
	}
	src := r.exampleOf(set, "checkout-1", "checkout-2", "checkout-3")
	if err := r.withLinks(ctx, r.db, src); err != nil {
		return nil, err
	}
	return src, nil
}

// TestAs makes src — an Alert Group of any Route from TestSample, or the example from TestExample — the source of the
// test message that the message layout editor sends with the unsaved layout of the Route publicID (C-38.FR-17), as a
// preview with a Route renders it (C-38.FR-10): the Alert Group's status, Alerts, Owner or Assignees, notices and links
// stay its own, and the Route's language, templates, Snooze durations, "Labels in the message" and the layout take the
// place of its Route's. The example's links are computed again for the Route, as its preview computes them. An unknown
// Route is ErrRouteNotFound. Nothing is read for update and nothing is written.
func (r *Renderer) TestAs(ctx context.Context, src *Source, publicID string, layout LayoutSettings) error {
	set, err := r.settings(ctx, r.q(r.db), publicID)
	if err != nil {
		return err
	}
	src.Route = set.route
	src.Route.Layout = &layout
	if src.ID == 0 {
		return r.withLinks(ctx, r.db, src)
	}
	return nil
}

// TestRoot renders the Root message of src in markup as a Destination test sends it, without recording anything about
// its Route's templates: with the layout of src.Route — its Route's own for an Alert Group, Muster's default for the
// example whatever the Default route saved, the unsaved one of TestAs (C-38.FR-7, FR-17) — so that a test message and
// a preview of the same source are the same render; with the mark "In a Maintenance window until {time}" of an Alert
// Group that Maintenance windows keep back, as its Root messages show it (C-34.FR-11); with the buttons of the
// Destination's set, src.Buttons (C-16.FR-4, C-28.FR-9); with destination, the public_id of the Destination under
// test, its buttons carry action ids of the subject test that name that Destination, whose presses change nothing;
// with an empty one they are unsigned. It mentions nobody: a test message carries no Mentions (C-16.FR-1, ADR-0005).
func (r *Renderer) TestRoot(src *Source, markup Markup, destination string) Rendered {
	out := r.root(src, markup, false)
	out.Message = ShownButtons(maintenanceMarked(src, out.Message), src.Buttons, src.Route.SnoozeDurations)
	return r.signTest(out, destination)
}

// signTest never reuses a live action. Every control names the tested Destination.
func (r *Renderer) signTest(out Rendered, destination string) Rendered {
	if destination == "" || r.keys == nil {
		return out
	}
	m := out.Message
	m.Buttons = slices.Clone(m.Buttons)
	for i, b := range m.Buttons {
		id, kid, err := buttons.Sign(r.keys, buttons.Action{Subject: buttons.SubjectTest, PublicID: destination,
			Command: b.Command, Argument: b.Argument})
		if err == nil {
			m.Buttons[i].ActionID, m.Buttons[i].KeyID, out.KeyID = id, kid, kid
		}
	}
	out.Message = m
	return out
}

// TestMark is the mark before the heading of a test message in a language: "🧪 Test message".
func TestMark(lang string) string {
	return T(lang, "test.mark", nil)
}
