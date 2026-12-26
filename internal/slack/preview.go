// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/muster-io/muster/internal/messages"
)

// PreviewBlocks are the blocks of the Root message m as an edit of it carries them, Quiet and without Mentions, laid
// out by layout as delivery lays it out (C-38.FR-12), with the context of Muster of version: its top-level blocks,
// then those of its attachment in the colour of its status, as Slack counts them against its limit of 50 (F-076), and
// their number. Its people are named by their Muster display names, as no Connection is read. Nothing is sent.
func PreviewBlocks(m messages.Message, version string) (json.RawMessage, int, error) {
	o := layout(m, look{version: strings.TrimPrefix(version, "v")}, nil)
	blocks := slices.Clone(o.Blocks)
	for _, a := range o.Attachments {
		blocks = append(blocks, a.Blocks...)
	}
	if blocks == nil {
		blocks = []block{}
	}
	b, err := json.Marshal(blocks)
	return b, len(blocks), err
}

// PreviewFit is how the blocks of PreviewBlocks fit the Root message m to the section's LengthLimit: the blocks
// compact cut, which the blocks lack, and the length of the text under the fields as compact measures it — the
// heading, the fields and the buttons are not counted (C-38.FR-12).
func PreviewFit(m messages.Message) messages.Fit {
	out, fit := compactFit(laidOut(m, look{}))
	fit.Length = sectionBound.size(messages.Layout(out, messages.MarkupMrkdwn))
	return fit
}

// SimulationPayload uses the notification text, controls and nested blocks
// of chat.postMessage. No signed values are created.
func SimulationPayload(version, channel string) func(messages.ProfilePreview) messages.ProfilePayload {
	l := look{channel: channel, version: strings.TrimPrefix(version, "v")}
	return func(p messages.ProfilePreview) messages.ProfilePayload {
		m := p.Message
		m.Buttons = slices.Clone(m.Buttons)
		for i := range m.Buttons {
			m.Buttons[i].ActionID = "preview"
		}
		wire := profileRequest(m, l)
		if m.Kind == messages.KindReply {
			wire.ThreadTS = "preview"
		}
		return measuredProfile(wire)
	}
}
