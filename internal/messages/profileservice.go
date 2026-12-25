// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/muster-io/muster/internal/messageprofiles"
)

// InformationBlock retains field order and the captions of this occurrence.
type InformationBlock struct {
	Caption string                    `json:"caption"`
	Fields  []ProfileInformationField `json:"fields"`
}

type ProfileInformationField struct {
	Field   string `json:"field"`
	Caption string `json:"caption"`
	Icon    string `json:"icon"`
	Value   string `json:"value"`
}

// A required notice survives a missing or hidden service area.
type ServiceBlock struct {
	Items []ProfileNotice `json:"items"`
}

type ProfileNotice struct {
	Field    string `json:"field"`
	Icon     string `json:"icon"`
	Required bool   `json:"required"`
	Text     string `json:"text"`
}

// A ButtonBlock carries only controls already offered by the Destination.
// There is no signing material or executable action ID in a preview.
type ButtonBlock struct {
	Items []ProfileButton `json:"items"`
}

type ProfileButton struct {
	Command  string `json:"command"`
	Argument int    `json:"argument"`
	Label    string `json:"label"`
}

func profileDecoration(s map[string]any, key, field string) string {
	values, _ := s[key].(map[string]any)
	return Value(profileString(values[field]))
}

func (p profileLabels) information(s map[string]any, set settings) *InformationBlock {
	src := p.src
	lang := src.Route.Language
	info := &InformationBlock{Caption: Value(profileString(s["caption"])), Fields: []ProfileInformationField{}}
	names := profileNames(s["fields"])
	if names == nil {
		names = []string{"started_at"}
	}
	claim := func(key, raw string) {
		if key != "" && Cap(raw) == raw {
			p.shown[profilePair{key, raw}] = true
		}
	}
	resolved := src.Status == ColourResolved && src.ResolvedAt != nil
	for _, name := range names {
		var caption, value string
		switch name {
		case "started_at":
			caption, value = T(lang, "field.started", nil), FullTime(src.StartedAt, src.TimeZone)
		case "resolved_at":
			if resolved {
				caption, value = T(lang, "field.resolved", nil), FullTime(*src.ResolvedAt, src.TimeZone)
			}
		case "duration":
			if resolved {
				seconds := max(int64(src.ResolvedAt.Sub(src.StartedAt).Seconds()), 0)
				caption, value = T(lang, "field.duration", nil), Duration(lang, seconds)
			}
		case "severity":
			caption, value = T(lang, "field.severity", nil), Value(src.SeverityLevel)
			if value != "" {
				claim(set.severityLabel, src.SeverityLevel)
			}
		case "teams":
			caption = T(lang, "field.teams", nil)
			var teams []string
			for _, team := range src.Teams {
				teams = append(teams, Value(team))
				claim(set.teamLabel, team)
			}
			value = strings.Join(teams, ", ")
		case "route":
			caption, value = T(lang, "field.route", nil), Value(src.Route.Name)
		case "firing_total":
			caption = T(lang, "field.firingTotal", nil)
			value = fmt.Sprintf("%d / %d", p.data.firing, p.data.firing+p.data.resolved)
		default:
			key, ok := strings.CutPrefix(name, "label:")
			if !ok || !p.allowed(s, key) {
				continue
			}
			a := p.data.labels[key]
			caption = Value(key)
			switch {
			case a.Distinct > 1:
				value = N(lang, "labels.values", a.Distinct, nil)
			case len(a.Samples) > 0:
				value = cmp.Or(Value(a.Samples[0]), `""`)
				claim(key, a.Samples[0])
			}
		}
		if value == "" {
			continue
		}
		info.Fields = append(info.Fields, ProfileInformationField{Field: Value(name), Value: value,
			Caption: cmp.Or(profileDecoration(s, "captions", name), caption), Icon: profileDecoration(s, "icons", name)})
	}
	return info
}

func profileWithIcon(icon, text string) string {
	if icon != "" {
		return icon + " " + text
	}
	return text
}

func (b InformationBlock) output(format Markup) string {
	escape := Escaper(format)
	var lines []string
	if b.Caption != "" && len(b.Fields) > 0 {
		lines = append(lines, profileBold(escape(b.Caption), format))
	}
	for _, field := range b.Fields {
		lines = append(lines, escape(profileWithIcon(field.Icon, field.Caption+": "+field.Value)))
	}
	return strings.Join(lines, "\n")
}

func profileService(src *Source, s map[string]any, enabled bool) *ServiceBlock {
	lang := src.Route.Language
	block := &ServiceBlock{Items: []ProfileNotice{}}
	add := func(field, text string, required bool) {
		if text == "" {
			return
		}
		icon := ""
		if enabled {
			icon = profileDecoration(s, "icons", field)
		}
		block.Items = append(block.Items, ProfileNotice{Field: field, Text: text, Required: required, Icon: icon})
	}
	// All original warnings stay in force. Reopen is an optional detail.
	warnings := *src
	warnings.Unclaimed, warnings.ReopenCount = false, 0
	for _, line := range notices(&warnings, lang) {
		add("warning", line, true)
	}
	if src.Unclaimed && src.Status != ColourResolved {
		add("unclaimed", T(lang, "notice.unclaimed", nil), true)
	}
	if src.Status == ColourFiring && len(src.Assignees) > 0 {
		add("assignees", footer(src, lang, named), true)
	}
	if src.AttachedTo != nil {
		add("warning", T(lang, "notice.attachedTo", Args{"number": strconv.FormatInt(src.AttachedTo.Number, 10), "title": Value(src.AttachedTo.Title)}), true)
	}
	if !src.MaintenanceUntil.IsZero() {
		add("maintenance", T(lang, "notice.maintenance", Args{"time": FullTime(src.MaintenanceUntil, src.TimeZone)}), true)
	}
	if !enabled {
		return block
	}
	fields := profileNames(s["fields"])
	show := func(field string) bool { return fields == nil || slices.Contains(fields, field) }
	withTime := s["show_time"] != false
	switch src.Status {
	case ColourAcknowledged:
		if show("owner") && src.Owner != "" {
			add("owner", T(lang, "footer.acknowledged", Args{"user": Value(src.Owner)}), false)
		}
		if show("acknowledgement") && withTime && src.AcknowledgedAt != nil {
			add("acknowledgement", T(lang, "service.acknowledgedAt", Args{"time": FullTime(*src.AcknowledgedAt, src.TimeZone)}), false)
		}
	case ColourSnoozed:
		if show("snooze") {
			line := footer(src, lang, named)
			if !withTime {
				line = T(lang, "service.snoozedBy", Args{"user": Value(src.SnoozedBy)})
			}
			add("snooze", line, false)
		}
	case ColourResolved:
		if show("resolution") {
			line := footer(src, lang, named)
			// The automatic footer already localizes the reason from ingestion.
			if src.ResolvedByKind == "user" && src.ResolveReasonText != "" {
				line += " · " + Value(src.ResolveReasonText)
			}
			add("resolution", line, false)
		}
	}
	if show("reopen") && src.ReopenCount > 0 {
		add("reopen", T(lang, "notice.reopened", Args{"count": strconv.FormatInt(src.ReopenCount, 10)}), false)
	}
	if show("escalation") {
		switch {
		case src.ChainsStopped:
			add("escalation", T(lang, "footer.chainsStopped", nil), false)
		case src.Escalating:
			add("escalation", T(lang, "service.escalating", nil), false)
		}
	}
	return block
}

func (b ServiceBlock) output(format Markup) string {
	var lines []string
	for _, item := range b.Items {
		lines = append(lines, Escaper(format)(profileWithIcon(item.Icon, item.Text)))
	}
	return strings.Join(lines, "\n")
}

// An omitted or disabled Service occurrence cannot remove mandatory content.
// Keep it separate from the editor's ordered source IDs and before Buttons.
func (p *ProfilePreview) service(src *Source, blocks []messageprofiles.Block, format Markup) {
	for i, b := range blocks {
		if b.Kind != "service" || b.Settings["enabled"] == false {
			continue
		}
		area := profileService(src, b.Settings, true)
		part := &p.Sections[i]
		part.Block = ProfileBlock{ID: b.ID, Kind: b.Kind, Service: area}
		part.rendered(area.output(format))
		return
	}
	if required := profileService(src, nil, false); len(required.Items) > 0 {
		p.Message.RequiredService = required
	}
}
