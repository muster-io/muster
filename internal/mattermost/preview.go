// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost

import (
	"encoding/json"
	"strings"

	"github.com/muster-io/muster/internal/messages"
)

// PreviewAttachment is the attachment of the Root message m as an edit of its post carries it, Quiet and without
// Mentions, laid out by rootPost as delivery lays it out (C-38.FR-12): its title, colour, short `fields`, text within
// LengthLimit, the footer of Muster of version with its icon at publicURL, and its actions. Its people are named by
// their Muster display names, as no Connection is read, and its actions call no callback and carry no callback
// secret. Nothing is sent.
func PreviewAttachment(m messages.Message, version, publicURL string) (json.RawMessage, error) {
	l := look{markup: messages.MarkupMarkdown, footer: "Muster v" + strings.TrimPrefix(version, "v"),
		icon: strings.TrimSuffix(publicURL, "/") + markPath, limit: LengthLimit}
	return json.Marshal(rootPost(m, l, nil).Props.Attachments[0])
}
