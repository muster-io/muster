// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"context"
	"fmt"
	"strings"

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
type ProfileSection struct{ ID, Status, Output, Diagnostic string }

// ProfilePreview contains only safe text and editor diagnostics, never an action ID.
type ProfilePreview struct {
	Sample, Output string
	Sections       []ProfileSection
}

// PreviewProfile uses the read-only C-38 source and the unsigned built-in renderer.
// Do not reuse the saved Route layout, run a legacy template or send anything.
func (r *Renderer) PreviewProfile(ctx context.Context, in ProfileRequest) (ProfilePreview, error) {
	q := r.q(r.db)
	set, err := r.settings(ctx, q, in.RouteID)
	if err != nil {
		return ProfilePreview{}, err
	}
	var src *Source
	res := ProfilePreview{Sample: SampleExample}
	switch {
	case in.AlertGroupID != "":
		// Load only fields used by the available sections. Full delivery reads
		// evaluate Link rules and report failures against the real Alert Group.
		src, err = r.readGroupWith(ctx, r.db, in.AlertGroupID, true, r.groupSample)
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
	var lines []string
	for _, b := range in.Blocks {
		part := profileSection(b, m, in.Format, in.Event)
		res.Sections = append(res.Sections, part)
		if part.Output != "" {
			lines = append(lines, part.Output)
		}
	}
	res.Output = strings.Join(lines, "\n")
	return res, nil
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
		if fields["show_number"] != false {
			text = fmt.Sprintf("#%d", h.Number)
		}
		if fields["show_title"] != false {
			text = strings.TrimSpace(text + " " + h.Title)
		}
		text = StatusEmoji(m.Colour) + " " + link(format, text, SafeURL(h.URL))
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
			switch format {
			case MarkupHTML:
				text = "<b>" + text + "</b>"
			case MarkupMrkdwn:
				text = "*" + text + "*"
			default:
				text = "**" + text + "**"
			}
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
