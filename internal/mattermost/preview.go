// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/messages"
)

// PreviewAttachment is the attachment of the Root message m as an edit of its post carries it, Quiet and without
// Mentions, laid out by rootPost as delivery lays it out (C-38.FR-12): its title, colour, short `fields`, text within
// LengthLimit, the footer of Muster of version with its icon at publicURL, and its actions. Its people are named by
// their Muster display names, as no Connection is read, and its actions call no callback and carry no callback
// secret. Nothing is sent.
func PreviewAttachment(m messages.Message, version, publicURL string) (json.RawMessage, error) {
	return json.Marshal(rootPost(m, previewLook(version, publicURL), nil).Props.Attachments[0])
}

// PreviewFit is how rootPost fits the Root message m to LengthLimit for an edit, as PreviewAttachment lays it out: the
// blocks it cut, which the attachment lacks, and the length it compared with the limit — the message without its
// fields, which are the attachment's own (C-38.FR-12).
func PreviewFit(m messages.Message) messages.Fit {
	_, fit := rootPostFit(m, previewLook("", ""), nil)
	fit.Length = messages.Length(fit.Short, messages.MarkupMarkdown)
	return fit
}

// previewLook is the look of a preview: Markdown, the footer of Muster of version with its icon at publicURL, no
// identity space, callback or secret.
func previewLook(version, publicURL string) look {
	return look{markup: messages.MarkupMarkdown, footer: "Muster v" + strings.TrimPrefix(version, "v"),
		icon: strings.TrimSuffix(publicURL, "/") + markPath, limit: LengthLimit}
}

// ProfilePayload supplies the native single-post measurement for a draft.
// Only the rendered attachment is measured. The grid is never used.
func ProfilePayload(version, publicURL, chat string, test bool) func(messages.ProfilePreview) messages.ProfilePayload {
	return func(p messages.ProfilePreview) messages.ProfilePayload {
		l := previewLook(version, publicURL)
		var wire post
		if test {
			wire = testProfilePost(p.Message, l, "")
		} else {
			wire = profilePost(p.Message, l, nil)
		}
		wire.ChannelID = chat
		return measuredPost(wire)
	}
}

// DeliveryProfilePayload measures the Quiet post in the Destination's
// identity space. Previews and tests never select Account links.
func DeliveryProfilePayload(version, publicURL, space string) func(messages.ProfilePreview) messages.ProfilePayload {
	l := previewLook(version, publicURL)
	l.space = space
	return func(p messages.ProfilePreview) messages.ProfilePayload {
		return measuredPost(profilePost(p.Message, l, nil))
	}
}

// Mattermost applies MaxPostSize to each message and attachment text
// independently. Include the actual envelope for comparisons with a send.
func measuredPost(p post) messages.ProfilePayload {
	b, _ := json.Marshal(p)
	payload := messages.ProfilePayload{Body: p.Message, Request: b}
	if p.Props != nil {
		for _, a := range p.Props.Attachments {
			if utf8.RuneCountInString(a.Text) > utf8.RuneCountInString(payload.Body) {
				payload.Body = a.Text
			}
		}
	}
	return payload
}

// SimulationPayload measures the same Quiet post or reply as the worker,
// with an inert parent reference and no Connection callback.
func SimulationPayload(version, publicURL, channel string) func(messages.ProfilePreview) messages.ProfilePayload {
	l := previewLook(version, publicURL)
	return func(p messages.ProfilePreview) messages.ProfilePayload {
		wire := profilePost(p.Message, l, nil)
		wire.ChannelID = channel
		if p.Message.Kind == messages.KindReply {
			wire.RootID = "preview"
		}
		return measuredPost(wire)
	}
}
