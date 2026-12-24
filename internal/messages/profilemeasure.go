// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// ProfileRenderBudget reports measurements only. The editor's diagnostics
// never enter the Desired state or its hash.
type ProfileRenderBudget struct {
	Basis, Unit                                    string
	Limit, Used, Blocks, RequestBytes, TitleLength int
	Minimum, Fits                                  bool
}

// ProfilePayload is the content as counted by the channel. A native
// adapter supplies the final fields, accessible text in stored bytes,
// action labels and values, actual block count and encoded request.
// The editor can only measure the assembled sections before those additions.
type ProfilePayload struct {
	Body, Title                                  string
	Request                                      []byte
	Sections, Fields, ButtonLabels, ButtonValues []string
	Blocks, StoredTextBytes                      int
	Slack                                        *SlackControls `json:",omitempty"`
}

const (
	slackSectionLimit = 3000
	// SlackOptionLimit is the size of one static_select menu (F-076).
	SlackOptionLimit = 100
	// SlackPlainLimit is the byte limit on text alone after invalid_blocks (C-24.FR-8).
	SlackPlainLimit = 3000
)

// SlackControls preserves block boundaries. Action IDs may repeat in another
// block, and a menu option and a button have different value limits (F-076).
type SlackControls struct {
	BlockIDs                   []string
	ActionIDs                  [][]string
	FieldCounts, ContextCounts []int
	OptionCounts               []int
	OptionLabels, OptionValues []string
	PlainTextBytes             int `json:",omitempty"`
}

func slackStrings(items []string, limit int, unique bool) bool {
	seen := make(map[string]bool)
	for _, s := range items {
		if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > limit || seen[s] {
			return false
		}
		if unique {
			seen[s] = true
		}
	}
	return true
}

func slackCounts(counts []int, limit int) bool {
	for _, n := range counts {
		if n < 1 || n > limit {
			return false
		}
	}
	return true
}

func (s *SlackControls) fits() bool {
	if s == nil {
		return true
	}
	for _, ids := range s.ActionIDs {
		if len(ids) == 0 || len(ids) > 25 || !slackStrings(ids, 255, true) {
			return false
		}
	}
	return slackStrings(s.BlockIDs, 255, true) && slackCounts(s.FieldCounts, 10) &&
		slackCounts(s.ContextCounts, 10) && slackCounts(s.OptionCounts, SlackOptionLimit) &&
		s.PlainTextBytes <= SlackPlainLimit &&
		slackStrings(s.OptionLabels, 75, false) && slackStrings(s.OptionValues, 150, false)
}

const (
	bridgeMinimum = 500
	bridgeMaximum = 100000
	// BridgeRequestBytes includes all UTF-8 JSON bytes of a Root or Thread request.
	BridgeRequestBytes = 4 << 20
)

// MeasureProfile counts the final units, not the unescaped source values.
// Telegram counts text after HTML processing, Slack counts the mrkdwn
// it receives and Bridge counts CommonMark and the complete JSON separately.
func MeasureProfile(format Markup, bridgeLimit int, p ProfilePayload) ProfileRenderBudget {
	b := ProfileRenderBudget{Basis: "payload", Unit: "code_points", Fits: true}
	switch format {
	case MarkupHTML:
		b.Unit, b.Limit = "utf16_after_html", 4096
		b.Used, b.Fits = telegramUnits(p.Body)
		for _, value := range p.ButtonValues {
			b.Fits = b.Fits && len(value) > 0 && len(value) <= 64 && utf8.ValidString(value)
		}
	case MarkupMrkdwn:
		b.Unit, b.Limit, b.Blocks = "longest_section", slackSectionLimit, p.Blocks
		b.Fits = b.Blocks <= 50 && p.StoredTextBytes <= 4000 && p.Slack.fits() &&
			slackStrings(p.Fields, 2000, false) && slackStrings(p.ButtonLabels, 75, false) &&
			slackStrings(p.ButtonValues, 2000, false)
		for _, text := range p.Sections {
			b.Used = max(b.Used, utf8.RuneCountInString(text))
		}
	case MarkupCommonMark:
		b.Limit = min(max(bridgeLimit, bridgeMinimum), bridgeMaximum)
		b.Used = utf8.RuneCountInString(p.Body)
		b.RequestBytes = len(p.Request)
		b.TitleLength = utf8.RuneCountInString(p.Title)
		b.Fits = b.RequestBytes <= BridgeRequestBytes && b.TitleLength <= 512
	default:
		b.Limit, b.Used = 16383, utf8.RuneCountInString(p.Body)
	}
	b.Fits = b.Fits && b.Used <= b.Limit
	return b
}

// Tokenize before decoding entities. Thus &lt;b&gt; is three visible
// characters, and an escaped URL in an attribute contributes none.
func telegramUnits(body string) (int, bool) {
	if !strings.ContainsAny(body, "<&") {
		return MessengerLength(body, MarkupHTML), true
	}
	d := telegramDecoder(body)
	units := 0
	for {
		token, err := d.Token()
		if err != nil {
			return units, errors.Is(err, io.EOF)
		}
		if text, ok := token.(xml.CharData); ok {
			units += MessengerLength(string(text), MarkupHTML)
		}
	}
}

func (in ProfileRequest) measure(out ProfilePreview) ProfileRenderBudget {
	if in.NativePayload != nil {
		return MeasureProfile(in.Format, in.BridgeLimit, in.NativePayload(out))
	}
	var payload ProfilePayload
	var title *HeaderBlock
	var buttons *ButtonBlock
	body := func(text string) {
		if text != "" {
			payload.Sections = append(payload.Sections, text)
		}
	}
	required := out.Message.RequiredService
	appendRequired := func() {
		if required != nil {
			body(required.output(in.Format))
			required = nil
		}
	}
	if t := out.ThreadEvent; t != nil {
		buttons = t.Buttons
		text := t.Notice
		if len(out.Message.Blocks) > 0 && out.Message.Blocks[0].Format == "" {
			text = Escaper(in.Format)(text)
		}
		body(text)
		if len(out.Message.Links) > 0 {
			l := out.Message.Links[0]
			body(link(in.Format, l.Text, l.URL))
		}
	}
	for _, s := range out.Sections {
		switch {
		case s.Block.Buttons != nil:
			appendRequired()
			buttons = s.Block.Buttons
		case s.Block.ID == "thread_event":
			// The notice is represented by its own Thread block.
		case s.Block.Header != nil && in.Format == MarkupCommonMark:
			title = s.Block.Header
			payload.Title = title.Text
		default:
			body(s.Output)
		}
	}
	appendRequired()
	payload.Blocks = len(payload.Sections)
	if buttons != nil && len(buttons.Items) > 0 {
		payload.Blocks++
		for _, button := range buttons.Items {
			payload.ButtonLabels = append(payload.ButtonLabels, button.Label)
		}
	}
	separator := "\n"
	basis := "sections"
	if in.Format == MarkupCommonMark {
		separator = "\n\n"
		basis = "bridge_cached"
		if in.BridgeLimit < bridgeMinimum || in.BridgeLimit > bridgeMaximum {
			basis, in.BridgeLimit = "bridge_floor", bridgeMinimum
		}
	}
	payload.Body = strings.Join(payload.Sections, separator)
	if in.Format == MarkupCommonMark {
		// Include both the CommonMark fallback and the structured copy.
		// Only a native adapter can include its address and signed actions.
		wire := struct {
			Header   *HeaderBlock   `json:"heading,omitempty"`
			Body     string         `json:"body"`
			Blocks   []ProfileBlock `json:"blocks"`
			Required *ServiceBlock  `json:"required_service,omitempty"`
			Fallback []string       `json:"fallback"`
		}{title, payload.Body, out.Message.Blocks, out.Message.RequiredService, payload.Sections}
		payload.Request, _ = json.Marshal(wire)
	}
	b := MeasureProfile(in.Format, in.BridgeLimit, payload)
	b.Basis = basis
	return b
}
