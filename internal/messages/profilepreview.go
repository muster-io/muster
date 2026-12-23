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

	"github.com/muster-io/muster/internal/messageprofiles"
)

// ProfileRequest selects the same explicit samples as previewTemplate. A draft
// without a sample must never pick a recent Stored Snapshot on its own.
type ProfileRequest struct {
	PreviewRequest
	Blocks []messageprofiles.Block
	Event  string
}

// ProfileSection is the outcome for one block, including empty and hidden blocks.
type ProfileSection struct {
	ID, Status, Output, Diagnostic string
	Block                          ProfileBlock
	Alerts                         *AlertListBlock
}

// ProfilePreview contains only safe text and editor diagnostics, never an action ID.
type ProfilePreview struct {
	Sample, Output string
	Sections       []ProfileSection
	Message        Message
}

// PreviewProfile uses the read-only C-38 source and the unsigned built-in renderer.
// Do not reuse the saved Route layout, run a legacy template or send anything.
func (r *Renderer) PreviewProfile(ctx context.Context, in ProfileRequest) (ProfilePreview, error) {
	var src *Source
	var set settings
	var data profileData
	res := ProfilePreview{Sample: SampleExample}
	// A concurrent Resolve or new Alert may change both the heading and
	// membership. Pin all inputs together and release the pool before rendering.
	content := in.Event == "" && slices.ContainsFunc(in.Blocks, needsProfileContent)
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
			if err == nil && in.RouteID != "" {
				src.Route = set.route
			}
			res.Sample = SampleAlertGroup
		case in.SnapshotID != "":
			src, err = r.snapshotSample(ctx, q, in.SnapshotID, set)
			res.Sample = SampleStoredSnapshot
		default:
			src = r.example(set)
		}
		if err == nil && content {
			data, err = r.loadProfileData(ctx, q, src, in.Blocks, set.exclusions)
		}
		return err
	})
	if err != nil {
		return ProfilePreview{}, err
	}
	src.Route.Language = language(cmp.Or(in.Language, src.Route.Language))
	layout := DefaultLayout(CompactAlertsListed)
	layout.ShowAlerts, layout.ShowLabels, layout.ShowLinks = false, false, false
	src.Route.Layout = &layout
	m, err := r.previewMessage(src, TemplateRootMessage, nil, in.Format)
	if err != nil {
		return ProfilePreview{}, err
	}
	m = ShownButtons(maintenanceMarked(src, m), in.Buttons, src.Route.SnoozeDurations)
	if len(set.styles) != 0 {
		if err := json.Unmarshal(set.styles, &m.StatusStyles); err != nil {
			return ProfilePreview{}, fmt.Errorf("read Message profile status styles: %w", err)
		}
	}
	res.Message = Message{Kind: KindRoot, Language: m.Language, TimeZone: m.TimeZone, Colour: m.Colour, StatusStyles: m.StatusStyles}
	for _, b := range in.Blocks {
		res.Sections = append(res.Sections, profileSection(b, m, in.Format, in.Event))
	}
	if content && !m.Attached {
		res.profileContent(src, in, data, set.exclusions, r.GroupURL(src.PublicID))
	}
	var lines []string
	for i, part := range res.Sections {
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
			res.Message.Blocks = append(res.Message.Blocks, block)
		}
	}
	res.Output = strings.Join(lines, "\n")
	return res, nil
}

func needsProfileContent(b messageprofiles.Block) bool {
	return b.Settings["enabled"] != false && (b.Kind == "labels" || b.Kind == "annotations" || b.Kind == "alerts")
}

func (p *ProfilePreview) profileContent(src *Source, in ProfileRequest, data profileData, exclusions []string, groupURL string) {
	blocks := make([]ProfileBlock, len(in.Blocks))
	labels := profileLabels{src: src, data: data, exclusions: exclusions, shown: make(map[profilePair]bool)}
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
	labels.labelBlocks(in.Blocks, blocks)
	annotations := profileAnnotations{
		data: data, shared: make(map[profilePair]bool), detailed: make(map[profilePair]bool),
		rows: make([]map[profilePair]bool, len(data.rows)),
	}
	annotations.annotationBlocks(in.Blocks, p.Sections, src, blocks)
	resolved := Message{Colour: ColourResolved, StatusStyles: p.Message.StatusStyles}.profileEmoji()
	style := "strike"
	for _, b := range in.Blocks {
		if b.Kind == "alerts" && b.Settings["enabled"] != false && b.Settings["resolved_style"] == "emoji" {
			style = "emoji"
		}
	}
	for i, b := range in.Blocks {
		part := &p.Sections[i]
		if part.Status == "hidden" {
			continue
		}
		switch b.Kind {
		case "alerts":
			if b.Settings["template"] != nil {
				continue
			}
			blocks[i].GroupURL, blocks[i].ResolvedStyle = groupURL, style
			labels.alertRows(b.Settings, &blocks[i], annotations)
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
		part.Diagnostic, part.Status = "", "rendered"
		if part.Output == "" {
			part.Status = "empty"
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
	case fields["template"] != nil:
		section.Diagnostic = "template_renderer_unavailable"
		return section
	}
	escape := Escaper(format)
	var text string
	switch b.Kind {
	case "heading":
		h := m.Heading
		if h == nil {
			section.Diagnostic = "block_renderer_unavailable"
			return section
		}
		if fields["show_number"] != false {
			text = fmt.Sprintf("#%d", h.Number)
		}
		if fields["show_title"] != false {
			text = strings.TrimSpace(text + " " + h.Title)
		}
		text = m.profileEmoji() + " " + link(format, text, SafeURL(h.URL))
	case "summary", "description":
		if source := fields["source"]; source != nil && source != b.Kind || fields["limit"] != nil ||
			fields["differences"] != nil && fields["differences"] != "first" {
			section.Diagnostic = "annotation_renderer_unavailable"
			return section
		}
		text = escape(m.Summary)
		if b.Kind == "description" {
			text = escape(m.Description)
		}
		if text != "" && fields["bold"] == true {
			text = profileBold(text, format)
		}
	case "custom_text":
		if fields["format"] != nil && fields["format"] != "plain" {
			section.Diagnostic = "text_format_unavailable"
			return section
		}
		raw, _ := fields["text"].(string)
		text = escape(Value(raw))
	case "buttons":
		var labels []string
		for _, button := range m.Buttons {
			labels = append(labels, escape(button.Label))
		}
		text = strings.Join(labels, " · ")
	default:
		section.Diagnostic = "block_renderer_unavailable"
		return section
	}
	section.Output, section.Status = text, "rendered"
	if text == "" {
		section.Status = "empty"
	}
	return section
}

func (m Message) profileEmoji() string {
	if s := m.StatusStyles; s != nil {
		switch m.Colour {
		case ColourFiring:
			return s.Firing.Emoji
		case ColourAcknowledged:
			return s.Acknowledged.Emoji
		case ColourResolved:
			return s.Resolved.Emoji
		case ColourSnoozed:
			return s.Snoozed.Emoji
		case ColourStorm:
			return s.Storm.Emoji
		}
	}
	return StatusEmoji(m.Colour)
}
