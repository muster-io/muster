// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/messageprofiles"
)

// ProfileRequest selects the same explicit samples as previewTemplate. A draft
// without a sample must never pick a recent Stored Snapshot on its own.
type ProfileRequest struct {
	Simulation  *Simulation
	Test        bool
	prepare     bool
	BridgeLimit int
	// NativePayload, when supplied by an adapter, measures the whole
	// envelope. The preview without it measures the visible sections.
	NativePayload                  func(ProfilePreview) ProfilePayload
	TimelineEntryID, DestinationID string
	PreviewRequest
	Blocks           []messageprofiles.Block
	Event            string
	Thread           map[string]any
	AckTimeoutNotice *string
	Draft            *messageprofiles.Draft
	attempt          *ProfileAttempt
	failedRoot       string
	links            *profileLinks
	rowLimit         *int
}

// ProfileSection is the outcome for one block, including empty and hidden blocks.
type ProfileSection struct {
	ID, Status, Output, Diagnostic, TemplateSlot string
	Block                                        ProfileBlock
	Alerts                                       *AlertListBlock
	Links                                        *ProfileLinkBlock
	// Successful Line results, including empty lines. Never execute a template while fitting.
	lines map[int]string
}

// ProfilePreview contains only safe text and editor diagnostics, never an action ID.
type ProfilePreview struct {
	State          *PreviewState
	Reply          *ProfilePreview
	Budget         ProfileRenderBudget
	Diagnostics    []BlockDiagnostic
	ThreadEvent    *ThreadPresentation
	Sample, Output string
	Sections       []ProfileSection
	Message        Message
}

// SlackButtons reserves space for the visible presets in the Snooze menu.
// Apply it after visibility. A duration keeps its index in the Route even
// when the Destination hides earlier durations.
func SlackButtons(visible []Button) []Button {
	if len(visible) <= SlackOptionLimit {
		return visible
	}
	var options, presets int
	for _, b := range visible {
		if b.Command == buttons.CommandSnooze {
			options++
			if buttons.IsPreset(b.Argument) {
				presets++
			}
		}
	}
	if options <= SlackOptionLimit {
		return visible
	}
	presets = min(presets, SlackOptionLimit)
	durations := SlackOptionLimit - presets
	out := make([]Button, 0, len(visible)-options+SlackOptionLimit)
	for _, b := range visible {
		if b.Command == buttons.CommandSnooze {
			if buttons.IsPreset(b.Argument) {
				if presets == 0 {
					continue
				}
				presets--
			} else {
				if durations == 0 {
					continue
				}
				durations--
			}
		}
		out = append(out, b)
	}
	return out
}

// PreviewProfile uses the read-only C-38 source and the unsigned built-in renderer.
// Do not reuse the saved Route layout, run a legacy template or send anything.
func (r *Renderer) PreviewProfile(ctx context.Context, in ProfileRequest) (ProfilePreview, error) {
	if in.Draft != nil {
		if err := in.Draft.CheckTemplateSyntax(r.sandbox); err != nil {
			return ProfilePreview{}, err
		}
	}
	var src *Source
	var set settings
	var data profileData
	res := ProfilePreview{Sample: SampleExample}
	// A concurrent Resolve or new Alert may change both the heading and
	// membership. Pin all inputs together and release the pool before rendering.
	content := (in.Event == EventAlertsAdded || in.Event == "") && slices.ContainsFunc(in.Blocks, needsProfileContent)
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, r.db, opts, func(tx pgx.Tx) error {
		q := r.q(tx)
		var err error
		set, err = r.settings(ctx, q, in.RouteID)
		if err != nil {
			return err
		}
		switch {
		case in.AlertGroupID != "":
			// Full delivery reads evaluate Link rules and report failures
			// against the real Alert Group. Keep previews read-only.
			src, err = r.readGroupWith(ctx, tx, in.AlertGroupID, true, r.groupSample)
			if err == nil {
				src.Teams = src.teamNames
				err = r.withAssignees(ctx, tx, src, false)
			}
			if err == nil && in.RouteID != "" {
				src.Route = set.route
			}
			res.Sample = SampleAlertGroup
		case in.SnapshotID != "":
			src, err = r.snapshotSample(ctx, q, in.SnapshotID, set)
			res.Sample = SampleStoredSnapshot
		case in.Simulation != nil:
			src, res.Sample, err = r.simulationSource(in.Simulation, set)
		default:
			src = r.example(set)
		}
		if err == nil && in.Simulation != nil {
			res.State, err = r.simulate(ctx, q, src, in, set)
		}
		if err == nil && ThreadSupported(in.Event) {
			res, err = r.previewThread(ctx, tx, src, in, set, res)
			return err
		}
		withLinks := in.Event == "" && linkBlock(in.Blocks) >= 0
		if err == nil && withLinks && src.ID == 0 {
			for i := range src.Alerts {
				src.Alerts[i].sampleIndex = i + 1
			}
		}
		if err == nil && content {
			data, err = r.loadProfileData(ctx, q, src, in.Blocks, set.exclusions)
		}
		if err == nil && withLinks {
			if src.ID != 0 && in.Simulation == nil {
				if err := r.readRenderAlerts(ctx, tx, src, true); err != nil {
					return err
				}
			}
			in.links, err = r.readProfileLinks(ctx, tx, profileLabels{src: src, data: data, exclusions: set.exclusions}, in.Blocks, true)
		}
		if err == nil && in.Simulation != nil && in.Simulation.Event != "" {
			// A notice can reorder and limit its sample. Preserve the
			// independent display order of the Root message.
			reply, sample := in, *src
			reply.Event = in.Simulation.Event
			sample.Alerts = slices.Clone(src.Alerts)
			result, err := r.previewThread(ctx, tx, &sample, reply, set, ProfilePreview{Sample: res.Sample})
			if err != nil {
				return err
			}
			res.Reply = &result
		}
		return err
	})
	if err != nil {
		return ProfilePreview{}, err
	}
	if res.ThreadEvent != nil {
		return res, nil
	}
	src.Route.Language = language(cmp.Or(in.Language, src.Route.Language))
	// The frame supplies the same status and unsigned actions as C-38.
	// A profile owns its body and never executes a saved Route template.
	m, _ := r.frame(src, src.Route.Language, false, LayoutSettings{})
	if in.Format == MarkupMrkdwn || in.Format == MarkupCommonMark {
		m.adapterFields(src, in.Format)
	}
	m = ShownButtons(m, in.Buttons, src.Route.SnoozeDurations)
	if in.Format == MarkupMrkdwn {
		m.Buttons = SlackButtons(m.Buttons)
	}
	if src.AttachedTo != nil || !profileButtons(messageprofiles.Channel{Blocks: in.Blocks}) {
		m.Buttons = nil
	}
	if in.Test {
		m = r.signTest(Rendered{Message: m}, in.DestinationID).Message
		for _, b := range m.Buttons {
			if b.ActionID == "" {
				return ProfilePreview{}, fmt.Errorf("could not sign the Destination test controls")
			}
		}
	}
	if len(set.styles) != 0 {
		if err := json.Unmarshal(set.styles, &m.StatusStyles); err != nil {
			return ProfilePreview{}, fmt.Errorf("read Message profile status styles: %w", err)
		}
	}
	return r.renderProfile(res, src, in, data, set, m), nil
}

func (r *Renderer) renderProfile(res ProfilePreview, src *Source, in ProfileRequest, data profileData, set settings, m Message) ProfilePreview {
	in.Blocks = slices.Clone(in.Blocks)
	res.Message = Message{Kind: KindRoot, Buttons: m.Buttons, SnoozeSeconds: m.SnoozeSeconds, Heading: m.Heading, Language: m.Language, TimeZone: m.TimeZone, Colour: m.Colour, StatusWord: m.StatusWord, StatusStyles: m.StatusStyles}
	sample := *src
	sample.Alerts = data.rows
	for i, b := range in.Blocks {
		section := profileSection(b, m, in.Format, in.Event)
		switch {
		case in.Event == EventAlertsAdded && (b.Kind == "alerts" || b.Kind == "links"):
			section = profileSection(b, m, in.Format, "")
		case in.Event == "" && b.Settings["enabled"] != false && b.Kind != "alerts" && b.Settings["template"] != nil:
			section = r.profileTemplate(&sample, m, &in, i)
		}
		res.Sections = append(res.Sections, section)
	}
	if in.Event == "" || in.Event == EventAlertsAdded {
		res.profileContent(src, in, data, set, r.GroupURL(src.PublicID))
		r.profileLines(&res, src, in, data)
		res.bindLinks(src, in, data)
	}
	if in.Event == "" {
		res.service(src, in.Blocks, in.Format)
		if in.failedRoot != "" {
			res.fallbackWarning()
			res.refreshService(in.Format)
		}
	}
	res.compose(in, m)
	if res.ThreadEvent == nil {
		res.fitProfile(src, in, data, set, m, nil)
	}
	return res
}

func (p *ProfilePreview) compose(in ProfileRequest, m Message) {
	p.Message.Blocks = nil
	var lines []string
	required := p.Message.RequiredService
	for i, part := range p.Sections {
		if required != nil && in.Blocks[i].Kind == "buttons" {
			lines = append(lines, required.output(in.Format))
			required = nil
		}
		if part.Output != "" {
			lines = append(lines, part.Output)
			block := part.Block
			if part.Alerts != nil {
				// Empty source rows identify the input in the editor only.
				block.Rows = make([]ProfileRow, 0, len(part.Alerts.Rows))
				for _, row := range part.Alerts.Rows {
					block.Rows = append(block.Rows, part.Block.Rows[row.RowIndex])
				}
			}
			if block.Kind == "" {
				b := in.Blocks[i]
				block = ProfileBlock{ID: b.ID, Kind: b.Kind, Text: profileSection(b, m, MarkupPlain, in.Event).Output}
			}
			p.Message.Blocks = append(p.Message.Blocks, block)
		}
	}
	if required != nil {
		lines = append(lines, required.output(in.Format))
	}
	p.Output = strings.Join(lines, "\n")
}

func needsProfileContent(b messageprofiles.Block) bool {
	if b.Settings["enabled"] == false {
		return false
	}
	if b.Settings["template"] != nil {
		return true
	}
	switch b.Kind {
	case "labels", "annotations", "alerts", "summary", "description":
		return true
	case "information":
		return slices.ContainsFunc(profileNames(b.Settings["fields"]), func(field string) bool { return field == "firing_total" || strings.HasPrefix(field, "label:") })
	}
	return false
}

func (p *ProfilePreview) profileContent(src *Source, in ProfileRequest, data profileData, set settings, groupURL string) {
	blocks := make([]ProfileBlock, len(in.Blocks))
	labels := profileLabels{src: src, data: data, exclusions: set.exclusions, shown: make(map[profilePair]bool), links: in.links}
	for i, b := range in.Blocks {
		blocks[i] = ProfileBlock{ID: b.ID, Kind: b.Kind}
		if b.Kind == "heading" && p.Sections[i].Status == "rendered" &&
			b.Settings["show_title"] != false && b.Settings["template"] == nil && src.Title != "" && Cap(src.Title) == src.Title {
			if src.TitleFromGroupKey {
				for _, key := range src.KeyLabels {
					labels.shown[profilePair{key, src.KeyValues[key]}] = true
				}
			} else {
				labels.shown[profilePair{"alertname", src.Title}] = true
			}
		}
	}
	for i, b := range in.Blocks {
		if b.Kind == "information" && b.Settings["enabled"] != false {
			blocks[i].Information = labels.information(b.Settings, set)
		}
	}
	labels.labelBlocks(in.Blocks, blocks)
	annotations := profileAnnotations{
		withLinks: in.links != nil && len(in.links.Links) > 0,
		data:      data, shared: make(map[profilePair]bool), detailed: make(map[profilePair]bool),
		rows: make([]map[profilePair]bool, len(data.rows)),
	}
	annotations.annotationBlocks(in.Blocks, blocks)
	resolved := Message{Colour: ColourResolved, StatusStyles: p.Message.StatusStyles}.profileEmoji()
	style := "strike"
	for _, b := range in.Blocks {
		if b.Kind == "alerts" && b.Settings["enabled"] != false && b.Settings["resolved_style"] == "emoji" {
			style = "emoji"
		}
	}
	for i, b := range in.Blocks {
		part := &p.Sections[i]
		if part.Status == "hidden" || in.Event == EventAlertsAdded && b.Kind != "alerts" {
			continue
		}
		if b.Settings["template"] != nil && b.Kind != "alerts" {
			continue
		}
		switch b.Kind {
		case "information":
			part.Block = blocks[i]
			part.Output = part.Block.Information.output(in.Format)
		case "summary", "description":
			if len(blocks[i].Rows) > 0 {
				blocks[i].ResolvedStyle = style
			}
			part.Block = blocks[i]
			part.Output = profileTextOutput(part.Block, in.Format, resolved)
		case "alerts":
			blocks[i].GroupURL, blocks[i].ResolvedStyle = groupURL, style
			labels.visibleRows(in.rowLimit, part.lines, b.Settings, &blocks[i], annotations)
			part.Block = blocks[i]
			part.Alerts, part.Output = profileAlertText(part.Block, src.Route.Language, in.Format, resolved)
		case "labels", "annotations":
			if len(blocks[i].Rows) != 0 {
				blocks[i].ResolvedStyle = style
			}
			part.Block = blocks[i]
			part.Output = profileItemsText(part.Block, src.Route.Language, in.Format, resolved)
		default:
			continue
		}
		diagnostic := part.Diagnostic
		part.rendered(part.Output)
		if part.TemplateSlot != "" {
			part.Diagnostic = diagnostic
		}
	}
}

func profileSection(b messageprofiles.Block, m Message, format Markup, event string) ProfileSection {
	section := ProfileSection{ID: b.ID, Status: "unavailable"}
	fields := b.Settings
	switch {
	case fields["enabled"] == false:
		section.Status = "hidden"
		return section
	case event != "":
		section.Diagnostic = "thread_renderer_unavailable"
		return section
	}
	escape := Escaper(format)
	var text string
	switch b.Kind {
	case "heading":
		if m.Heading == nil {
			section.Diagnostic = "block_renderer_unavailable"
			return section
		}
		header := profileHeader(m, fields, m.Heading.Title)
		section.Block = ProfileBlock{ID: b.ID, Kind: b.Kind, Header: header}
		text = header.output(format)
	case "summary", "description", "information", "service", "links":
		// These blocks use the complete comparison set or lifecycle state.
	case "custom_text":
		if fields["format"] != nil && fields["format"] != "plain" {
			section.Diagnostic = "text_format_unavailable"
			return section
		}
		raw, _ := fields["text"].(string)
		text = escape(Value(raw))
	case "buttons":
		var labels []string
		buttons := &ButtonBlock{Items: []ProfileButton{}}
		section.Block = ProfileBlock{ID: b.ID, Kind: b.Kind, Buttons: buttons}
		for _, button := range m.Buttons {
			buttons.Items = append(buttons.Items, ProfileButton{Command: button.Command, Argument: button.Argument, Label: button.Label})
			labels = append(labels, escape(button.Label))
		}
		text = strings.Join(labels, " · ")
	default:
		section.Diagnostic = "block_renderer_unavailable"
		return section
	}
	section.rendered(text)
	return section
}

func (s *ProfileSection) rendered(text string) {
	s.Output, s.Status, s.Diagnostic = text, "rendered", ""
	if text == "" {
		s.Status = "empty"
	}
}

// ProfileText encodes an already selected block. No template, sample or
// editor information is consulted at this point.
func (m Message) ProfileText(b ProfileBlock, format Markup) string {
	resolved := Message{Colour: ColourResolved, StatusStyles: m.StatusStyles}.profileEmoji()
	switch {
	case b.Header != nil:
		return b.Header.output(format)
	case b.Information != nil:
		return b.Information.output(format)
	case b.BodyText != nil:
		return profileTextOutput(b, format, resolved)
	case b.Kind == "labels" || b.Kind == "annotations":
		return profileItemsText(b, m.Language, format, resolved)
	case b.Kind == "alerts":
		_, text := profileAlertText(b, m.Language, format, resolved)
		return text
	case b.Service != nil:
		return m.profileServiceText(*b.Service, format)
	case b.Kind == "links":
		return namedProfileLinks(b.Links, format)
	case b.Format != "" && b.Format == string(format):
		return b.Text
	default:
		return Escaper(format)(b.Text)
	}
}

// Only a Service item naming the same people as the trusted frame can
// carry their native Mentions. Never search a Team, title or template for
// display names. An omitted or shortened line cannot restore the full list.
func (m Message) profileServiceText(service ServiceBlock, format Markup) string {
	if m.FooterMention == "" {
		return service.output(format)
	}
	esc := Escaper(format)
	var lines []string
	for _, item := range service.Items {
		line := esc(profileWithIcon(item.Icon, item.Text))
		person := m
		suffix := ""
		switch item.Field {
		case "owner":
			// The profile has a separate field for stopped Escalation chains.
			person.Footer = T(m.Language, "footer.acknowledged", Args{"user": FooterToken(0)})
		case "snooze":
			if item.Text != person.FooterNamed() {
				person.Footer = T(m.Language, "service.snoozedBy", Args{"user": FooterToken(0)})
			}
		case "resolution":
			// Only the reason can follow the localized footer.
			if rest, ok := strings.CutPrefix(item.Text, person.FooterNamed()); ok && strings.HasPrefix(rest, " · ") {
				suffix = rest
			}
		case "assignees":
		default:
			lines = append(lines, line)
			continue
		}
		if person.FooterNamed()+suffix == item.Text {
			line = profileWithIcon(esc(item.Icon), person.FooterText(esc)+esc(suffix))
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// ProfileBody is the ordered text between the linked heading and the
// Destination's controls. Notices added at call time stay at the end.
func (m Message) ProfileBody(format Markup) string {
	var lines []string
	add := func(line string) {
		if line != "" {
			lines = append(lines, line)
		}
	}
	for _, b := range m.Blocks {
		if b.Header != nil || b.Kind == "buttons" {
			continue
		}
		add(m.ProfileText(b, format))
		if b.Kind == "thread_event" && len(b.Links) > 0 {
			add(namedProfileLinks(b.Links, format))
		}
	}
	if m.RequiredService != nil {
		add(m.profileServiceText(*m.RequiredService, format))
	}
	for _, n := range m.Notices {
		add(Escaper(format)(n))
	}
	return strings.Join(lines, "\n")
}
