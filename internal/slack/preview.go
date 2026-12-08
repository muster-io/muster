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
