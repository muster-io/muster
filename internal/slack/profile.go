// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/muster-io/muster/internal/messages"
)

// ProfilePayload measures the same Quiet request as the Destination test.
// An unsigned preview needs the menu and its captions but no executable IDs.
func ProfilePayload(version, channel string, test bool) func(messages.ProfilePreview) messages.ProfilePayload {
	return func(p messages.ProfilePreview) messages.ProfilePayload {
		m := p.Message
		l := look{channel: channel, version: strings.TrimPrefix(version, "v")}
		if test {
			l.mark = messages.EscapeMrkdwn(messages.TestMark(m.Language))
		} else {
			m.Buttons = slices.Clone(m.Buttons)
			for i := range m.Buttons {
				m.Buttons[i].ActionID = "preview"
			}
		}
		return measuredProfile(profileRequest(m, l))
	}
}

// DeliveryProfilePayload is the visible Quiet edit in the target identity
// space. Exclude transient addresses, message IDs and the private plan.
func DeliveryProfilePayload(version, space string) func(messages.ProfilePreview) messages.ProfilePayload {
	l := look{version: strings.TrimPrefix(version, "v"), space: space}
	return func(p messages.ProfilePreview) messages.ProfilePayload {
		return measuredProfile(profileRequest(p.Message, l))
	}
}

func profileRequest(m messages.Message, l look) outgoing {
	full, plain := profileLayout(m, l, nil)
	if l.plain {
		return plain
	}
	return full
}

// On invalid_blocks retain every limit of the original selection and
// impose the byte limit of text alone as well. Dropping the controls
// must not bring back a previously omitted block.
func profileCandidate(full, plain outgoing, textOnly bool) (outgoing, messages.ProfilePayload) {
	p := measuredProfile(full)
	if textOnly {
		p.Slack.PlainTextBytes = len(plain.Text)
		return plain, p
	}
	return full, p
}

// Build the notification in the same pass as the blocks. In particular,
// do not take the old compact layout's title or recover any hidden fields.
func profileLayout(m messages.Message, l look, names []string) (outgoing, outgoing) {
	o := request(l)
	if l.space != "" {
		m = m.WithFooterIn(l.space, userMention)
	}
	line := m.MentionLine(names, " ", messages.EscapeMrkdwn)
	var blocks []block
	var text []string
	var colour, fallback string
	root := len(m.Blocks) > 0 && m.Blocks[0].Header != nil
	if root {
		header := m.Blocks[0]
		colour = header.Header.Color
		// Loud Mentions belong to text and the top section only (C-24.FR-4).
		fallback = joinLines(l.mark, m.ProfileText(header, messages.MarkupMrkdwn))
		heading := joinLines(fallback, line)
		o.Blocks = append(o.Blocks, section(blockHeading, heading))
		text = append(text, heading)
	} else if line = joinLines(l.mark, line); line != "" {
		blocks = append(blocks, section(blockSummary, line))
		text = append(text, line)
	}
	for i, part := range m.Blocks {
		if part.Header != nil || part.Kind == "buttons" {
			continue
		}
		id := "muster_part_" + strconv.Itoa(i)
		if info := part.Information; info != nil {
			caption, fields := info.Parts(messages.MarkupMrkdwn)
			if len(fields) == 0 {
				continue
			}
			b := block{Type: typeSection, BlockID: id}
			if caption != "" {
				b.Text = mrkdwnText(caption)
				text = append(text, caption)
			}
			for _, field := range fields {
				b.Fields = append(b.Fields, *mrkdwnText(field))
			}
			blocks = append(blocks, b)
			text = append(text, fields...)
			continue
		}
		body := m.ProfileText(part, messages.MarkupMrkdwn)
		if part.Kind == "thread_event" && len(part.Links) != 0 {
			links := messages.ProfileBlock{Kind: "links", Links: part.Links}
			body = joinLines(body, m.ProfileText(links, messages.MarkupMrkdwn))
		}
		// Service can name a verified Account link. All other bodies
		// include only inert data and neutralized template tokens.
		if part.Service == nil {
			body = templateText(body)
		}
		if body != "" {
			blocks = append(blocks, section(id, body))
			text = append(text, body)
		}
	}
	// Required service without a visible Service block and notes added by
	// delivery belong after the ordered content, before the controls.
	tail := m
	tail.Blocks = nil
	if notices := tail.ProfileBody(messages.MarkupMrkdwn); notices != "" {
		blocks = append(blocks, section(blockNotices, notices))
		text = append(text, notices)
	}
	if root && l.version != "" {
		version := "Muster v" + l.version
		blocks = append(blocks, block{Type: typeContext, BlockID: blockContext, Elements: []any{plainText(version)}})
		text = append(text, messages.EscapeMrkdwn(version))
	}
	o.Text = strings.Join(text, "\n")
	// Slack still interprets text as mrkdwn. Retain links and
	// per-line strikes, and say nothing about unavailable controls.
	plain := request(l)
	plain.Text = o.Text
	if actions, ok := actionElements(m, m.Buttons); ok {
		blocks = append(blocks, actions)
		o.Text = joinLines(o.Text, actionText(actions))
	}
	if root && len(blocks) > 0 {
		o.Attachments = append(o.Attachments, attachment{Color: colour, Fallback: fallback, Blocks: blocks})
	} else {
		o.Blocks = append(o.Blocks, blocks...)
	}
	return o, plain
}

func actionText(actions block) string {
	var labels []string
	for _, element := range actions.Elements {
		switch e := element.(type) {
		case button:
			labels = append(labels, e.Text.Text)
		case *staticSelect:
			var options []string
			for _, item := range e.Options {
				options = append(options, item.Text.Text)
			}
			labels = append(labels, e.Placeholder.Text+" ("+strings.Join(options, ", ")+")")
		}
	}
	return messages.EscapeMrkdwn(strings.Join(labels, " · "))
}

// F-076 and F-149 apply to the complete request, including blocks nested
// in attachments. Use the bytes Slack stores for the notification (F-078).
func measuredProfile(out outgoing) messages.ProfilePayload {
	data, _ := json.Marshal(out.args())
	s := &messages.SlackControls{}
	p := messages.ProfilePayload{Body: out.Text, Request: data, StoredTextBytes: storedTextBytes(out.Text, true), Slack: s}
	add := func(blocks []block) {
		p.Blocks += len(blocks)
		for _, b := range blocks {
			s.BlockIDs = append(s.BlockIDs, b.BlockID)
			if b.Text != nil {
				p.Sections = append(p.Sections, b.Text.Text)
			}
			if len(b.Fields) > 0 {
				s.FieldCounts = append(s.FieldCounts, len(b.Fields))
				for _, field := range b.Fields {
					p.Fields = append(p.Fields, field.Text)
				}
			}
			switch b.Type {
			case typeContext:
				s.ContextCounts = append(s.ContextCounts, len(b.Elements))
			case typeActions:
				var ids []string
				for _, element := range b.Elements {
					switch e := element.(type) {
					case button:
						ids = append(ids, e.ActionID)
						p.ButtonLabels = append(p.ButtonLabels, e.Text.Text)
						p.ButtonValues = append(p.ButtonValues, e.Value)
					case *staticSelect:
						ids = append(ids, e.ActionID)
						s.OptionCounts = append(s.OptionCounts, len(e.Options))
						s.OptionLabels = append(s.OptionLabels, e.Placeholder.Text)
						for _, item := range e.Options {
							s.OptionLabels = append(s.OptionLabels, item.Text.Text)
							s.OptionValues = append(s.OptionValues, item.Value)
						}
					}
				}
				s.ActionIDs = append(s.ActionIDs, ids)
			}
		}
	}
	add(out.Blocks)
	for _, a := range out.Attachments {
		add(a.Blocks)
	}
	return p
}
