// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/templates"
)

var errInvalidProfile = errors.New("the Message profile cannot fit this Bridge request")

// The generated Go alias keeps the Compact API source-compatible. For the
// blocks-only alternative, shadow layout rather than serializing zero values
// for required Compact fields. Measurement, transport and test evidence use
// this same representation.
func messageWire(input any) any {
	only := func(l *gen.Layout) (gen.StructuredRootLayout, bool) {
		if l == nil || l.Blocks == nil || l.Status.Key != "" || l.ShowNumber == nil || l.ShowStatusWord == nil {
			return gen.StructuredRootLayout{}, false
		}
		return gen.StructuredRootLayout{Blocks: *l.Blocks, ShowNumber: *l.ShowNumber, ShowStatusWord: *l.ShowStatusWord}, true
	}
	switch v := input.(type) {
	case gen.MessageInput:
		if l, ok := only(v.Layout); ok {
			return struct {
				gen.MessageInput
				Layout gen.StructuredRootLayout `json:"layout"`
			}{v, l}
		}
	case gen.MessageContent:
		if l, ok := only(v.Layout); ok {
			return struct {
				gen.MessageContent
				Layout gen.StructuredRootLayout `json:"layout"`
			}{v, l}
		}
	}
	return input
}

func visibleLinks(links []messages.ProfileLink) *[]gen.LayoutLink {
	if len(links) == 0 {
		return nil
	}
	out := make([]gen.LayoutLink, 0, len(links))
	for _, l := range links {
		out = append(out, gen.LayoutLink{Url: l.Href, Label: l.Name})
	}
	return &out
}

func visibleItems(items []messages.ProfileValue, valuesOnly bool) *[]gen.StructuredItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]gen.StructuredItem, 0, len(items))
	for _, item := range items {
		v := gen.StructuredItem{}
		if !valuesOnly {
			v.Name = cmp.Or(item.Alias, item.Key)
		}
		if item.Count > 0 {
			v.Count = new(int(item.Count))
		}
		if item.Remaining > 0 {
			v.Remaining = new(int(item.Remaining))
		}
		if len(item.Values) > 0 {
			values := make([]gen.StructuredValue, len(item.Values))
			for n, text := range item.Values {
				values[n].Value = text
				if n < len(item.Links) {
					values[n].Links = visibleLinks(item.Links[n])
				}
			}
			v.Values = &values
		}
		out = append(out, v)
	}
	return &out
}

func visibleRows(rows []messages.ProfileRow, m messages.Message, valuesOnly bool) *[]gen.StructuredRow {
	if len(rows) == 0 {
		return nil
	}
	emoji := messages.StatusEmoji(messages.ColourResolved)
	if m.StatusStyles != nil {
		emoji = cmp.Or(m.StatusStyles.Resolved.Emoji, emoji)
	}
	out := make([]gen.StructuredRow, 0, len(rows))
	for _, row := range rows {
		v := gen.StructuredRow{Resolved: row.Resolved, Links: visibleLinks(row.Links)}
		if row.Resolved {
			v.ResolvedEmoji = &emoji
		}
		if row.Line == "" {
			v.Labels, v.Annotations = visibleItems(row.Labels, valuesOnly), visibleItems(row.Annotations, valuesOnly)
		} else {
			text, ok := plainLine(row.Line)
			if !ok {
				return nil
			}
			v.Line = &text
		}
		out = append(out, v)
	}
	return &out
}

func visibleBlock(m messages.Message, b messages.ProfileBlock, fallback string) gen.StructuredBlock {
	rows := visibleRows(b.Rows, m, b.Format == "values")
	if len(b.Rows) != 0 && rows == nil || b.Kind == "alerts" && b.Format == "commonmark" {
		// Never combine some of the rows with a fallback for all of them.
		return gen.StructuredBlock{Id: b.ID, Kind: b.Kind, Format: "commonmark", Fallback: fallback}
	}
	out := gen.StructuredBlock{Id: b.ID, Kind: b.Kind, Format: cmp.Or(b.Format, "plain"), Fallback: fallback,
		Rows: rows, Items: visibleItems(b.Items, b.Format == "values"), Links: visibleLinks(b.Links)}
	if b.Source != "" {
		out.Origin = &b.Source
		if b.Source == "all" {
			out.Origin = new("aggregate")
		}
	}
	if b.Caption != "" {
		out.Caption = &b.Caption
	}
	if b.BoldNames {
		out.BoldNames = new(true)
	}
	if b.ResolvedStyle != "" {
		out.ResolvedStyle = &b.ResolvedStyle
	}
	switch {
	case b.Information != nil:
		fields := make([]gen.LayoutField, 0, len(b.Information.Fields))
		for _, f := range b.Information.Fields {
			fields = append(fields, gen.LayoutField{Name: strings.TrimSpace(f.Icon + " " + f.Caption), Value: f.Value})
		}
		out.Caption, out.Fields = &b.Information.Caption, &fields
	case b.BodyText != nil:
		out.Origin, out.Bold = &b.BodyText.Source, &b.BodyText.Bold
		if len(b.BodyText.Values) > 0 {
			out.Text = new(strings.Join(b.BodyText.Values, "\n"))
		}
	case b.Kind == "alerts":
		out.FiringCount, out.ResolvedCount = new(int(b.Firing)), new(int(b.Resolved))
	case b.Service != nil:
		// A trusted footer may include a native Mention marker. Never
		// reinterpret it as plain alert text.
		out.Format = "commonmark"
	case b.Text != "" && b.Format != string(messages.MarkupCommonMark):
		out.Text = new(templates.StripTokens(b.Text))
	}
	return out
}

// Only visible, post-template occurrences participate. In particular a
// profile never inherits the old Labels, title or order from its frame.
func (t profileTarget) profileContent(m messages.Message, head string) (string, []gen.StructuredBlock) {
	i := t.info
	const format = messages.MarkupCommonMark
	var lines []string
	var blocks []gen.StructuredBlock
	add := func(part messages.ProfileBlock, body string) {
		body = templates.ReplaceTokens(body, tokenText)
		if strings.TrimSpace(body) == "" {
			return
		}
		lines = append(lines, body)
		if i.structured() {
			blocks = append(blocks, visibleBlock(m, part, body))
		}
	}
	if t.test {
		text := messages.TestMark(m.Language)
		add(messages.ProfileBlock{ID: "test_marker", Kind: "test_marker", Text: text}, messages.EscapeCommonMark(text))
	}
	if head != "" {
		add(messages.ProfileBlock{ID: "mentions", Kind: "mentions", Format: "commonmark"}, head)
	}
	for _, b := range m.Blocks {
		if b.Header != nil && t.reply {
			// A final reply carries its linked title in the body, once.
			add(messages.ProfileBlock{ID: b.ID, Kind: "thread_event", Format: "commonmark"}, m.ProfileText(b, format))
		}
		if b.Header != nil || b.Kind == "buttons" {
			continue
		}
		if b.Kind == "alerts" && i.structured() {
			list, text := m.ProfileAlerts(b, format)
			switch {
			case len(list.Rows) != len(b.Rows), list.MoreLabel != "" && list.MoreURL == "":
				// Do not expose an omitted row or lose an unlinked remainder.
				b = messages.ProfileBlock{ID: b.ID, Kind: b.Kind, Format: "commonmark"}
			case list.MoreURL != "":
				b.Links = append(slices.Clip(b.Links), messages.ProfileLink{Name: list.MoreLabel, Href: list.MoreURL})
			}
			add(b, text)
			continue
		}
		text := m.ProfileText(b, format)
		if b.Kind == "thread_event" && len(b.Links) > 0 {
			text += blockBreak + m.ProfileText(messages.ProfileBlock{Kind: "links", Links: b.Links}, format)
		}
		add(b, text)
	}
	tail := m
	tail.Blocks = nil
	add(messages.ProfileBlock{ID: "required_service", Kind: "service", Format: "commonmark"}, tail.ProfileBody(format))
	if caps := i.Capabilities; m.Kind == messages.KindRoot && caps.Buttons == nil && caps.ThreadMessages != nil {
		line := messages.CommandsLine(m, *caps.ThreadMessages == gen.MentionsOnly)
		add(messages.ProfileBlock{ID: "commands", Kind: "commands", Text: line}, line)
	}
	return strings.Join(lines, blockBreak), blocks
}

// profileTarget contains the immutable input to one operation. Only the
// selected projection changes between shortening attempts.
type profileTarget struct {
	info              Info
	call              delivery.Call
	channel           string
	connection        int64
	threadRef         string
	test, edit, reply bool
	replyAddress      *ReplyAddress
}

type profileEnvelope struct {
	post       gen.MessageInput
	edit       gen.MessageContent
	reply      gen.ThreadReplyInput
	replyEdit  gen.ThreadReplyEditInput
	recipients delivery.Call
}

func (t profileTarget) render(m messages.Message) (profileEnvelope, messages.ProfilePayload) {
	var out profileEnvelope
	var head string
	list := []gen.Mention{}
	// FinalEdit retains the Root profile for fitting, but after the edit
	// window the worker sends that content in a Quiet Thread reply.
	final := t.reply && m.Kind == messages.KindRoot
	if t.test || t.edit || final {
		m = withFooterIn(m, t.connection)
	} else {
		out.recipients = withTemplateTokens(t.call, m)
		var names []string
		names, list = mentionsOf(out.recipients, t.info)
		if len(names) > 0 {
			head = m.MentionLine(names, " ", messages.EscapeCommonMark)
		}
		if m.Kind == messages.KindReply {
			m = withFooterIn(m, t.connection)
		} else {
			m, list, _ = withFooterMention(m, t.connection, t.info, list)
		}
	}
	body, blocks := t.profileContent(m, head)
	payload := messages.ProfilePayload{Body: body}
	notify := !t.test && !t.edit && !final && t.call.Loudness == groups.Loud
	var wire any
	if t.reply || m.Kind == messages.KindReply {
		var layout *gen.ThreadLayout
		if len(blocks) != 0 {
			layout = &gen.ThreadLayout{Blocks: blocks}
		}
		if ref := t.replyAddress; ref != nil {
			out.replyEdit = gen.ThreadReplyEditInput{ChannelId: ref.Channel, MessageId: ref.Parent, ThreadRef: ref.ThreadRef,
				Body: body, Layout: layout, Buttons: buttonsOf(m, t.info)}
			wire = out.replyEdit
		} else {
			out.reply = gen.ThreadReplyInput{ThreadRef: threadReference(t.threadRef), Body: body, Layout: layout,
				Buttons: buttonsOf(m, t.info), Notify: notify, Mentions: marked(list, body)}
			wire = out.reply
		}
	} else {
		h := m.Blocks[0].Header
		content := gen.MessageContent{Status: gen.Status(h.Status), Color: strings.ToLower(h.Color), Emoji: h.Emoji, Title: h.Text,
			Link: gen.Link{Url: h.URL, Label: messages.T(m.Language, "link.open", nil)}, Body: body, Buttons: buttonsOf(m, t.info)}
		if len(blocks) != 0 {
			content.Layout = &gen.Layout{Blocks: &blocks, ShowNumber: &h.ShowNumber, ShowStatusWord: new(false)}
		}
		payload.Title = content.Title
		if t.edit {
			out.edit, wire = content, content
		} else {
			kind := gen.Root
			if t.test {
				kind = gen.Test
			}
			out.post = postInput(kind, t.channel, content, notify)
			out.post.Mentions = marked(list, body)
			wire = out.post
		}
	}
	payload.Request, _ = json.Marshal(messageWire(wire))
	return out, payload
}

// Each measurement includes the full JSON of the operation that would
// actually run. Reuse the final candidate for the send.
func (t profileTarget) fit(m messages.Message) (profileEnvelope, error) {
	var out profileEnvelope
	in := t.request()
	in.NativePayload = func(p messages.ProfilePreview) messages.ProfilePayload {
		var payload messages.ProfilePayload
		out, payload = t.render(p.Message)
		return payload
	}
	if m.HasProfile() {
		_, _, err := m.ProjectProfile(in)
		return out, err
	}
	if len(m.Blocks) == 0 || (m.Kind != messages.KindReply && m.Blocks[0].Header == nil) {
		return out, errInvalidProfile
	}
	payload := in.NativePayload(messages.ProfilePreview{Message: m})
	if !messages.MeasureProfile(messages.MarkupCommonMark, in.BridgeLimit, payload).Fits {
		return out, errInvalidProfile
	}
	return out, nil
}

func (t profileTarget) request() messages.ProfileRequest {
	return messages.ProfileRequest{PreviewRequest: messages.PreviewRequest{Format: messages.MarkupCommonMark},
		BridgeLimit: bodyLimit(t.info), NativePayload: func(p messages.ProfilePreview) messages.ProfilePayload {
			_, payload := t.render(p.Message)
			return payload
		}}
}

// DeliveryProfileRequest measures the Quiet edit in this Connection's
// identity space. The address, private plan and any unseen values stay
// outside the visible hash.
func DeliveryProfileRequest(d delivery.Destination) messages.ProfileRequest {
	i, _ := cachedInfo([]byte(d.BridgeInfo))
	target := profileTarget{info: i, channel: d.BridgeChannel, edit: true}
	if d.Connection != nil {
		target.connection = *d.Connection
	}
	return target.request()
}

// ProfilePayload builds the complete preview or inert test request using
// the cached info. A preview never fetches capabilities from the network.
func ProfilePayload(raw []byte, channel string, test bool) func(messages.ProfilePreview) messages.ProfilePayload {
	i, _ := cachedInfo(raw)
	t := profileTarget{info: i, channel: channel, test: test}
	return func(p messages.ProfilePreview) messages.ProfilePayload {
		// An event without its required Timeline entry has section
		// diagnostics, but no message to measure or send.
		if len(p.Message.Blocks) == 0 {
			return messages.ProfilePayload{}
		}
		if !test {
			p.Message = unsignedPreview(p.Message)
		}
		_, payload := t.render(p.Message)
		return payload
	}
}

func unsignedPreview(m messages.Message) messages.Message {
	m.Buttons = slices.Clone(m.Buttons)
	for n := range m.Buttons {
		m.Buttons[n].ActionID = "preview"
	}
	return m
}

// ProfilePreviewButtons applies the same selection as buttonsOf to the public
// sections. Leave the Message intact for the Thread commands line when
// the bridge cannot display buttons.
func ProfilePreviewButtons(raw []byte, p *messages.ProfilePreview) {
	i, _ := cachedInfo(raw)
	block := &messages.ButtonBlock{Items: []messages.ProfileButton{}}
	var labels []string
	for _, b := range selectedButtons(unsignedPreview(p.Message), i) {
		label := cutEnd(b.Label, maxLabel)
		block.Items = append(block.Items, messages.ProfileButton{Command: b.Command, Argument: b.Argument, Label: label})
		labels = append(labels, messages.EscapeCommonMark(label))
	}
	if event := p.ThreadEvent; event != nil && event.Buttons != nil {
		event.Buttons = block
	}
	for n := range p.Sections {
		s := &p.Sections[n]
		if s.Block.Buttons == nil {
			continue
		}
		s.Block.Buttons = block
		s.Output = strings.Join(labels, " · ")
		if len(labels) == 0 {
			s.Status = "empty"
		}
	}
}
