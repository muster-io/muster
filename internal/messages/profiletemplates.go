// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"context"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

// Resolve the same Alert and Link settings before selecting data, reading
// rules or rendering. An Ack Timeout hides the Alert list, but its links
// still use the Thread's eligibility and exclusion settings.
func (in ProfileRequest) withThread() ProfileRequest {
	if !threadRows(in.Event) && in.Event != EventAckTimeout {
		return in
	}
	in.Blocks = slices.Clone(in.Blocks)
	for i, b := range in.Blocks {
		switch {
		case b.Kind == "alerts":
			if len(b.Settings) > 0 {
				settings := maps.Clone(b.Settings)
				delete(settings, "enabled")
				maps.Copy(settings, in.Thread)
				in.Thread = settings
			}
			in.Blocks[i].Settings = in.Thread
		case b.Kind == "links":
			values := maps.Clone(b.Settings)
			if values == nil {
				values = map[string]any{}
			}
			if enabled, ok := in.Thread["links_enabled"].(bool); ok {
				values["enabled"] = enabled
			}
			if placement, ok := in.Thread["placement"]; ok {
				values["placement"] = placement
			}
			in.Blocks[i].Settings = values
		case in.Event != EventAckTimeout:
			in.Blocks[i].Settings = map[string]any{"enabled": false}
		}
	}
	return in
}

func (in ProfileRequest) result(section *ProfileSection, block, slot, source string, failed bool) {
	section.TemplateSlot = slot
	if failed {
		section.Diagnostic = "template_execution_failed"
	}
	in.attempt.record(templatePart{channelName(in.Format), block, slot}, source, failed)
}

// Match a complete Slack link, with only the destination in the capture.
// A caption may contain line breaks. Alert data have already been escaped.
var slackProfileLink = regexp.MustCompile(`<((?i:https?)://[^<>|\s]+)(?:\|[^<>]*)?>`)

func neutralizeProfileTemplate(text string, format Markup) string {
	if format == MarkupHTML {
		return neutralizeTelegramTemplate(text)
	}
	if format != MarkupMrkdwn || !strings.Contains(text, "@") || !strings.Contains(text, "<") {
		return Neutralize(text)
	}
	// A literal @ in a URL is data, including in a query parameter.
	// Neutralize the caption and surrounding text, never the destination.
	var out strings.Builder
	start := 0
	for _, match := range slackProfileLink.FindAllStringSubmatchIndex(text, -1) {
		url := text[match[2]:match[3]]
		if !strings.Contains(url, "@") || SafeURL(url) == "" {
			continue
		}
		out.WriteString(Neutralize(text[start:match[2]]))
		out.WriteString(url)
		start = match[3]
	}
	if start == 0 {
		return Neutralize(text)
	}
	out.WriteString(Neutralize(text[start:]))
	return out.String()
}

// Render a single occurrence. Escape plain values only at composition time.
// A failed Summary or Description re-enters ordinary annotation ownership
// with that occurrence's template removed. A failed Custom text is omitted.
func (r *Renderer) profileTemplate(src *Source, m Message, in *ProfileRequest, i int) ProfileSection {
	b := in.Blocks[i]
	source := profileString(b.Settings["template"])
	format := MarkupPlain
	if b.Kind == "custom_text" && b.Settings["format"] != nil && b.Settings["format"] != "plain" {
		if b.Settings["format"] != string(in.Format) {
			return ProfileSection{ID: b.ID, Status: "unavailable", Diagnostic: "text_format_unavailable"}
		}
		format = in.Format
	}
	var text string
	failed := source == in.failedRoot
	if !failed {
		output, err := r.execute(TemplateRootMessage, source, SafeData(r.data(src), format))
		text, failed = neutralizeProfileTemplate(templates.StripTokens(output), format), err != nil
	}
	section := ProfileSection{ID: b.ID, Block: ProfileBlock{ID: b.ID, Kind: b.Kind}}
	if failed {
		b.Settings = maps.Clone(b.Settings)
		delete(b.Settings, "template")
		in.Blocks[i] = b
		section = profileSection(b, m, in.Format, "")
		if b.Kind == "custom_text" {
			section.rendered("")
		}
	} else {
		switch b.Kind {
		case "heading":
			settings := maps.Clone(b.Settings)
			settings["show_title"] = true
			section.Block.Header = profileHeader(m, settings, text)
			section.rendered(section.Block.Header.output(in.Format))
		case "summary", "description":
			value, _ := profileTextValue(text, profileNumber(b.Settings["limit"], 0))
			section.Block.BodyText = &TextBlock{Source: "template", Bold: b.Settings["bold"] == true, Values: []string{value}}
			section.rendered(profileTextOutput(section.Block, in.Format, ""))
		case "custom_text":
			section.Block.Text = text
			if format == MarkupPlain {
				text = Escaper(in.Format)(text)
			} else {
				section.Block.Format = string(format)
			}
			section.rendered(text)
		}
	}
	in.result(&section, b.ID, b.Kind, source, failed)
	return section
}

// The Slack adapter writes a trusted token as escaped, inert text on
// Quiet posts. Previews and draft tests have no separate Mention line.
func profilePreviewTokens(text string, format Markup, line bool) string {
	if format == MarkupMrkdwn {
		return NeutralizeMrkdwnMentions(templates.ReplaceTokens(text, func(t templates.Token) string {
			return EscapeMrkdwn(tokenText(t))
		}))
	}
	if format == MarkupCommonMark {
		return templates.ReplaceTokens(text, func(t templates.Token) string {
			return EscapeCommonMark(tokenText(t))
		})
	}
	if format == MarkupHTML || line && format == MarkupMarkdown {
		return templates.ReplaceTokens(text, tokenText)
	}
	return templates.StripTokens(text)
}

// Execute the Line slot per visible row. A failure leaves just that row's
// safe built-in labels in place. A subsequent good row cannot mask it.
func (r *Renderer) profileLines(out *ProfilePreview, src *Source, in ProfileRequest, data profileData) {
	for i, b := range in.Blocks {
		source := profileString(b.Settings["template"])
		if b.Kind != "alerts" || source == "" || b.Settings["enabled"] == false {
			continue
		}
		section := &out.Sections[i]
		block := &section.Block
		if len(block.Rows) == 0 || block.Firing+block.Resolved == 1 && b.Settings["single"] == "hidden" {
			continue
		}
		failed := false
		group, loc := r.groupData(src), location(src.TimeZone)
		for j, a := range data.rows {
			if source == in.failedRoot {
				failed = true
				continue
			}
			start := r.real.Now()
			rowGroup := group
			if a.threadValues != nil {
				rowGroup = a.threadValues.Group
			}
			text, err := r.execute(TemplateLine, source, SafeLine(alertData(a, loc), rowGroup, in.Format))
			if in.attempt != nil {
				observe(TemplateLine, r.real.Now().Sub(start))
			}
			if err != nil || (block.Format == "a" || block.Format == "b") && strings.ContainsAny(text, "\r\n\u0085\u2028\u2029") {
				failed = true
				continue
			}
			// SafeLine already stripped tokens from Alert input. Keep only
			// tokens produced by the sandbox for the live adapter, which
			// decides whether the post is Loud or Quiet.
			if in.attempt == nil {
				text = profilePreviewTokens(text, in.Format, true)
			}
			line := neutralizeProfileTemplate(text, in.Format)
			if section.lines == nil {
				section.lines = make(map[int]string)
			}
			section.lines[j] = line
			block.Rows[j] = profileRow(a)
			block.Rows[j].Line = line
		}
		emoji := Message{Colour: ColourResolved, StatusStyles: out.Message.StatusStyles}.profileEmoji()
		section.Alerts, section.Output = profileAlertText(*block, src.Route.Language, in.Format, emoji)
		section.rendered(section.Output)
		slot := TemplateLine
		if in.Event == EventAlertsAdded {
			slot = "thread_line"
		}
		blockID := b.ID
		if in.Event != EventAlertsAdded && in.attempt != nil && in.attempt.src.presentation.Line != "" {
			blockID = ""
		}
		in.result(section, blockID, slot, source, failed)
	}
}

func (r *Renderer) profileNotice(src *Source, in ProfileRequest, id string) ProfileSection {
	builtin := BuiltinSource(TemplateAckTimeoutNotice, src.Route.Language)
	source := cmp.Or(deref(in.AckTimeoutNotice), builtin)
	data := SafeData(r.data(src), in.Format)
	start := r.real.Now()
	text, err := r.execute(TemplateAckTimeoutNotice, source, data)
	if in.attempt != nil {
		observe(TemplateAckTimeoutNotice, r.real.Now().Sub(start))
	}
	failed := err != nil
	if failed && source != builtin {
		text, err = r.execute(TemplateAckTimeoutNotice, builtin, data)
	}
	if err != nil {
		text = Escaper(in.Format)(T(src.Route.Language, "link.open", nil))
	}
	if in.attempt == nil {
		text = profilePreviewTokens(text, in.Format, false)
	}
	text = neutralizeProfileTemplate(text, in.Format)
	section := ProfileSection{ID: id, Block: ProfileBlock{ID: id, Kind: "custom_text", Text: text, Format: string(in.Format)}}
	section.rendered(text)
	if source != builtin {
		in.result(&section, "", TemplateAckTimeoutNotice, source, failed)
	}
	return section
}

// The Compact view has one place per block kind. An opt-in belongs
// only to that kind. If several occurrences share it, do not expose a
// label excluded by one of them through a different occurrence.
func (src *Source) profileLabelAllowed(markup Markup, kind, key string) bool {
	p := src.presentation
	if p == nil {
		return true
	}
	labels := profileLabels{exclusions: p.Exclusions}
	return labels.allowedIn(p.Channels[channelName(markup)].Blocks, kind, key)
}

func (labels profileLabels) allowedIn(blocks []messageprofiles.Block, kind, key string) bool {
	matched := false
	for _, b := range blocks {
		if b.Kind == kind && b.Settings["enabled"] != false {
			matched = true
			if !labels.allowed(b.Settings, key) {
				return false
			}
		}
	}
	return matched || labels.allowed(nil, key)
}

// Keep the template input and the Alerts used by other blocks intact.
// Each automatic selector consults its own exclusions.
func (src *Source) profileCompatibility(markup Markup) (*Source, bool) {
	ch := src.presentation.Channels[channelName(markup)]
	out := *src
	layout := src.Route.layout()
	layout.Fields = slices.DeleteFunc(slices.Clone(layout.Fields), func(f routing.LayoutField) bool {
		return f.Field == routing.FieldLabel && !src.profileLabelAllowed(markup, "information", f.Label)
	})
	out.Route.Layout = &layout
	out.Route.MessageLabels = slices.DeleteFunc(slices.Clone(src.Route.MessageLabels), func(key string) bool {
		return !src.profileLabelAllowed(markup, "labels", key)
	})
	return &out, profileButtons(ch)
}

func profileButtons(ch messageprofiles.Channel) bool {
	return slices.ContainsFunc(ch.Blocks, func(b messageprofiles.Block) bool { return b.Kind == "buttons" && b.Settings["enabled"] != false })
}

// RootWithoutAttempt renders a template-free pin with the same Link rules
// as a tracked one. Until activation use the original Root.
func (r *Renderer) RootWithoutAttempt(ctx context.Context, db DBTX, src *Source, markup Markup) (Rendered, error) {
	if src.presentation == nil {
		return r.Root(src, markup), nil
	}
	return r.profileRoot(ctx, db, src, nil, markup)
}

// ProfileRoot renders the pin together with its tracked templates.
func (r *Renderer) ProfileRoot(ctx context.Context, db DBTX, a *ProfileAttempt, markup Markup) (Rendered, error) {
	return r.profileRoot(ctx, db, a.src, a, markup)
}

func (r *Renderer) profileRoot(ctx context.Context, db DBTX, src *Source, a *ProfileAttempt, markup Markup) (Rendered, error) {
	p := src.presentation
	channel := channelName(markup)
	if channel == "" || src.AttachedTo != nil {
		return r.Root(src, markup), nil
	}
	if p.Unreadable || p.Tracked {
		a.record(templatePart{channel, "", "profile"}, "profile", p.Unreadable)
	}
	if p.Unreadable {
		return r.profileMinimum(src), nil
	}
	ch := p.Channels[channel]
	buttons := profileButtons(ch)
	// Select the layout from the pin alone. Compute links once, after
	// a successful legacy Root or with the actual displayed rows below.
	if p.Root != "" || p.Legacy {
		rd := r.Root(src, markup)
		if p.Root != "" {
			a.record(templatePart{channel, "", TemplateRootMessage}, p.Root, rd.Failure != nil)
		} else if line := rd.Message.AlertsLine; p.Line != "" && line != nil && len(line.Lines) > 0 {
			// No rows means the slot did not run. Leave any cause intact.
			a.record(templatePart{channel, "", TemplateLine}, p.Line, rd.Failure != nil)
			rd.Failure = nil // settled with the other pinned parts
		}
		if rd.Failure == nil {
			set, err := r.readProfileLinks(ctx, db, profileLabels{src: src}, ch.Blocks, false)
			if err != nil {
				return Rendered{}, err
			}
			if src.forMarkup(markup).Route.layout().ShowLinks {
				rd.Message.Links = append(rd.Message.Links, linksOf(set.shared(src, markup), rd.Message.Language)...)
			}
			if p.Root != "" {
				if err := r.profileRootFrame(ctx, db, a, ch, markup, &rd.Message); err != nil {
					return Rendered{}, err
				}
			}
			return rd, nil
		}
	}
	in := ProfileRequest{prepare: !p.Legacy, BridgeLimit: bridgeMaximum, PreviewRequest: PreviewRequest{Format: markup}, Blocks: slices.Clone(ch.Blocks), attempt: a, failedRoot: p.Root}
	if p.Line != "" {
		for i, b := range in.Blocks {
			if b.Kind == "alerts" {
				values := maps.Clone(b.Settings)
				if values == nil {
					values = map[string]any{}
				}
				// A Route Line historically allows multiple lines and starts
				// each Alert on its own line, even under Compact format A.
				values["format"] = "d"
				values["template"] = p.Line
				in.Blocks[i].Settings = values
			}
		}
	}
	data, err := r.loadProfileData(ctx, r.q(db), src, in.Blocks, p.Exclusions)
	if err != nil {
		return Rendered{}, err
	}
	in.links, err = r.readProfileLinks(ctx, db, profileLabels{src: src, data: data, exclusions: p.Exclusions}, in.Blocks, false)
	if err != nil {
		return Rendered{}, err
	}
	m, key := r.frame(src, language(src.Route.Language), buttons, LayoutSettings{})
	m.adapterFields(src, markup)
	m.StatusStyles = &p.Styles
	if !buttons {
		m.Buttons = nil
		key = ""
	}
	set := settings{exclusions: p.Exclusions, teamLabel: p.TeamLabel, severityLabel: p.SeverityLabel}
	out := r.renderProfile(ProfilePreview{}, src, in, data, set, m)
	if !p.Legacy {
		m.plan = out.Message.plan
		m.RequiredService = out.Message.RequiredService
		// Buttons still come from the signed frame and the Destination.
		// An editor's button labels must not become a second action list.
		for _, b := range out.Message.Blocks {
			if b.Kind != "buttons" {
				m.Blocks = append(m.Blocks, b)
			}
		}
	}
	// Keep a complete ordered body for adapters falling back to plain text.
	var body []string
	for i, part := range out.Sections {
		switch in.Blocks[i].Kind {
		case "heading":
			if part.Block.Header != nil {
				applyHeader(&m, part.Block.Header)
			}
		case "service", "buttons":
		default:
			if part.Output != "" {
				body = append(body, part.Output)
			}
		}
	}
	if len(body) > 0 {
		m.Body = &Body{Text: strings.Join(body, "\n"), Markup: markup}
	}
	if p.Root != "" {
		m.Notices = append([]string{T(m.Language, "profile.fallback", nil)}, m.Notices...)
	}
	if slices.ContainsFunc(out.Diagnostics, func(d BlockDiagnostic) bool {
		return d.Stage == "assignees" || d.Stage == "notices" || d.Stage == "minimum"
	}) {
		service, _ := out.serviceArea()
		m.fitService(service)
	}
	if m.plan != nil {
		// The service area already carries all profile notices. Notes appended
		// by delivery afterwards are an independent, required part of the fit.
		m.plan.frameNotices = len(m.Notices)
	}
	return Rendered{Message: m, KeyID: key}, nil
}

func applyHeader(m *Message, h *HeaderBlock) {
	title := h.Text
	if h.ShowNumber {
		title = strings.TrimSpace(strings.TrimPrefix(title, "#"+strconv.FormatInt(m.Heading.Number, 10)))
	}
	m.Heading.Title = title
}

func (r *Renderer) profileRootFrame(ctx context.Context, db DBTX, a *ProfileAttempt, ch messageprofiles.Channel, markup Markup, m *Message) error {
	src := a.src
	p := src.presentation
	if len(ch.Blocks) == 0 {
		return nil
	}
	heading := ch.Blocks[0]
	if heading.Kind != "heading" {
		return nil
	}
	// A custom body replaces only the content between the heading and
	// the service area. Keep the profile heading even on template success.
	if !p.Legacy {
		m.StatusStyles = &p.Styles
		m.StatusWord = ""
		m.Heading.HideNumber = heading.Settings["show_number"] == false
	}
	if heading.Settings["template"] == nil {
		// The historical frame already contains the original title, including whitespace.
		if !p.Legacy {
			applyHeader(m, profileHeader(*m, heading.Settings, m.Heading.Title))
		}
		return nil
	}
	data, err := r.loadProfileData(ctx, r.q(db), src, ch.Blocks, p.Exclusions)
	if err != nil {
		return err
	}
	sample := *src
	sample.Alerts = data.rows
	in := ProfileRequest{PreviewRequest: PreviewRequest{Format: markup}, Blocks: []messageprofiles.Block{heading}, attempt: a}
	part := r.profileTemplate(&sample, *m, &in, 0)
	if part.Block.Header != nil {
		applyHeader(m, part.Block.Header)
	}
	return nil
}

// No value from an unreadable document or from an unfiltered Alert enters
// the independent minimum. In particular no button is known to be enabled.
func (r *Renderer) profileMinimum(src *Source) Rendered {
	m, _ := r.frame(src, language(src.Route.Language), false, LayoutSettings{})
	m.Heading.Title = ""
	m.Buttons = nil
	m.RequiredService = profileService(src, nil, false)
	m.RequiredService.Items = append([]ProfileNotice{{Field: "warning", Text: T(m.Language, "profile.fallback", nil), Required: true}}, m.RequiredService.Items...)
	for i, item := range m.RequiredService.Items {
		if item.Field == "assignees" {
			m.RequiredService.Items[i].Text = briefAssignees(src, true)
		}
	}
	m.fitService(m.RequiredService)
	return Rendered{Message: m}
}
