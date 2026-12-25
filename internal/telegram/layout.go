// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/templates"
)

// The layout of messages (C-29.FR-1, FR-4, C-14.FR-13, FR-16): a Root message is a regular message in Telegram HTML —
// `<b><a href="{Alert Group page}">#N title</a></b>` and the status as a word with its emoji beside it, on a Loud
// message its Mentions, the fields as lines "{name}: {value}", the summary, the description, the key labels, the Alerts
// on one line by their distinguishing label (resolved ones struck through) or one line each by a line template, never
// a table (F-020), the notices, the footer, which names a user with a Telegram Account link by a `tg://user` link
// (C-12.FR-12), and the line of links that starts with "Open in Muster" — with an inline keyboard of its buttons. The
// fields, the summary and the description, the key labels and the Alerts come in the order of the Route's message
// layout (C-38.FR-6), a template's body at the place of the first of the last three (C-38.FR-8). The
// Fallback template, and a Desired state of an earlier version, keep the label sections of L1 inside one
// `<blockquote expandable>` and the Alerts one per line. Alert data are
// escaped for HTML and their `@` neutralized; the trusted Mention tokens of template output stay text that notifies
// nobody. A Thread reply carries its Mentions and its text, a Page its Mentions inside its Lead. Rich Messages are not
// used (F-019). After the messenger rejected the markup, the same sections are sent as plain text.

// LengthLimit is the longest text of a message (C-14.FR-13, C-12.FR-11). Telegram counts UTF-16 code units after it
// parsed the entities; Muster counts the UTF-16 code units of the HTML it sends, which are never fewer.
const LengthLimit = 4096

// The fields of a message within Telegram's limit, in UTF-16 code units escaped: a layout shows up to ten fields, a
// label among them with a value of up to messages.ValueCap bytes, and shortening never cuts the fields (C-38.FR-3).
// Only when the fields alone take more than fieldsBudget, half the limit, are their longest values cut, each to
// fieldValueLimit, so that the heading, the text and the links keep room beside them; a name is at most fieldNameLimit.
const (
	fieldsBudget    = LengthLimit / 2
	fieldNameLimit  = 64
	fieldValueLimit = 256
)

// space is the identity space of Telegram, whose Account links the footer mentions users by (C-12.FR-12).
const space = "telegram"

// zeroWidthSpace follows the `@` of a Mention that must not notify.
const zeroWidthSpace = "\u200b"

// userID is a Telegram user id, which a `tg://user` link names.
var userID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// writer writes the sections of a message in Telegram HTML, or as plain text.
type writer struct {
	plain bool
}

func (w writer) esc(s string) string {
	if w.plain {
		return s
	}
	return messages.EscapeHTML(s)
}

func (w writer) tag(name, s string) string {
	if w.plain || s == "" {
		return s
	}
	return "<" + name + ">" + s + "</" + name + ">"
}

func (w writer) link(text, url string) string {
	switch {
	case url == "":
		return w.esc(text)
	case w.plain:
		return text + " " + url
	}
	return `<a href="` + messages.EscapeHTML(url) + `">` + messages.EscapeHTML(text) + "</a>"
}

// text lays out m, whose sections are already shortened, with mentions — rendered already — after its heading, or
// first in a message without one.
func (w writer) text(m messages.Message, mentions string) string {
	m = w.withFooter(m)
	m.Fields = capFields(m.Fields)
	var out []string
	add := func(s string) {
		if s != "" {
			out = append(out, s)
		}
	}
	esc := func(s string) string { return w.esc(templates.StripTokens(s)) }
	if h := m.Heading; h != nil {
		title := "#" + strconv.FormatInt(h.Number, 10) + " " + templates.StripTokens(h.Title)
		add(messages.HeadingLine(m, w.tag("b", w.link(title, h.URL))))
	}
	add(mentions)
	body := messages.BodyBlock(m)
	for _, block := range messages.BlockOrder(m) {
		switch block {
		case messages.BlockFields:
			for _, f := range m.Fields {
				add(esc(f.Name + ": " + f.Value))
			}
		case messages.BlockText:
			add(esc(m.Environment))
			add(w.labelQuote(m, esc))
			add(esc(strings.TrimSpace(m.Summary)))
			add(esc(strings.TrimSpace(m.Description)))
		case messages.BlockLabels:
			add(esc(messages.KeyLabelsLine(m)))
		case messages.BlockAlerts:
			for _, l := range w.alerts(m, esc) {
				add(l)
			}
		}
		if block == body && m.Body != nil {
			add(w.output(strings.TrimRight(m.Body.Text, "\n"), m.Body.Markup))
		}
	}
	for _, l := range m.Lines {
		add(esc(l))
	}
	for _, n := range m.Notices {
		add(esc(n))
	}
	add(m.FooterText(w.esc))
	if len(m.Links) > 0 {
		links := make([]string, len(m.Links))
		for i, l := range m.Links {
			links[i] = w.link(l.Text, l.URL)
		}
		add(strings.Join(links, " · "))
	}
	return strings.Join(out, "\n")
}

// capFields are the fields within fieldsBudget (C-38.FR-3): each name cut to fieldNameLimit code units escaped for
// HTML, and only when the fields escaped together still exceed the budget, their longest values first cut to
// fieldValueLimit, ending with "…", until they fit or none is longer. Fields within the budget, the fields of Muster's
// default layout among them however long a Route's name or its Teams are, are returned as they are.
func capFields(fs []messages.Label) []messages.Label {
	size := func(s string) int { return length(messages.EscapeHTML(s)) }
	total := 0
	for _, f := range fs {
		total += min(size(f.Name), fieldNameLimit) + size(": "+f.Value) + 1
	}
	if total <= fieldsBudget && !slices.ContainsFunc(fs, func(f messages.Label) bool {
		return size(f.Name) > fieldNameLimit
	}) {
		return fs
	}
	out := make([]messages.Label, len(fs))
	for i, f := range fs {
		out[i] = messages.Label{Name: capEscaped(f.Name, fieldNameLimit), Value: f.Value}
	}
	longest := make([]int, len(out))
	for i := range longest {
		longest[i] = i
	}
	slices.SortStableFunc(longest, func(a, b int) int { return size(out[b].Value) - size(out[a].Value) })
	for _, i := range longest {
		if total <= fieldsBudget || size(out[i].Value) <= fieldValueLimit {
			break
		}
		before := size(out[i].Value)
		out[i].Value = capEscaped(out[i].Value, fieldValueLimit)
		total -= before - size(out[i].Value)
	}
	return out
}

// capEscaped cuts the neutral text s at a character so that, escaped for HTML, it takes at most n code units with
// the "…" that ends it when it was cut; an entity is never cut, since a character is escaped whole.
func capEscaped(s string, n int) string {
	if length(messages.EscapeHTML(s)) <= n {
		return s
	}
	size := length("…")
	for i, r := range s {
		w := length(messages.EscapeHTML(string(r)))
		if size+w > n {
			return s[:i] + "…"
		}
		size += w
	}
	return s
}

// labelQuote is the label sections of L1 that the Fallback template keeps, inside one `<blockquote expandable>`; empty
// without them.
func (w writer) labelQuote(m messages.Message, esc func(string) string) string {
	var labels []string
	for _, section := range [][]messages.Label{m.GroupLabels, m.CommonLabels, m.CommonAnnotations} {
		for _, l := range section {
			labels = append(labels, esc(l.Name+": "+l.Value))
		}
	}
	if len(labels) == 0 {
		return ""
	}
	quote := strings.Join(labels, "\n")
	if !w.plain {
		quote = "<blockquote expandable>" + quote + "</blockquote>"
	}
	return quote
}

// alerts are the lines of the Alerts of m: the Alerts line by the distinguishing label or one line per Alert of a line
// template, and the Alerts of the Fallback template one per line, or without them the distinct values, and the link to
// the full list.
func (w writer) alerts(m messages.Message, esc func(string) string) []string {
	out := messages.AlertsLines(m, esc, func(l messages.AlertLine) string { return w.output(l.Text, l.Markup) },
		func(s string) string { return w.tag("s", s) }, "• ")
	a := m.Alerts
	if a == nil {
		return out
	}
	for _, l := range a.Lines {
		line := w.output(l.Text, l.Markup)
		if l.Markup == "" {
			line = esc(l.Text)
		}
		if l.Resolved {
			line = w.tag("s", line)
		}
		out = append(out, "• "+line)
	}
	if len(a.Lines) == 0 {
		for _, d := range a.Distinct {
			line := d.Label + ": " + strings.Join(d.Values, ", ")
			if d.More > 0 {
				line += " " + messages.T(m.Language, "alerts.more", messages.Args{"count": strconv.Itoa(d.More)})
			}
			out = append(out, esc(line))
		}
	}
	if a.FullList != nil {
		out = append(out, w.link(a.FullList.Text, a.FullList.URL))
	}
	return out
}

// withFooter is m with the footer of Telegram's identity space, its user with an Account link there written as their
// Mention (C-12.FR-12).
func (w writer) withFooter(m messages.Message) messages.Message {
	return m.WithFooterIn(space, func(u mentions.User) string {
		return mentionText([]mentions.Target{{Kind: mentions.TargetUser, User: &u}}, w)
	})
}

// output is template output written in markup, with its trusted Mention tokens as text: as it is in HTML; as plain
// text, HTML output loses its tags and its entities are decoded, so that nobody reads markup the messenger rejected.
func (w writer) output(s string, markup messages.Markup) string {
	if w.plain && markup == messages.MarkupHTML {
		s = html.UnescapeString(stripTags(s))
	}
	return templates.ReplaceTokens(s, w.tokenText)
}

// tokenText is a trusted Mention token as text that notifies nobody: `@`, a zero-width space and its word or group.
// Telegram has no word for everyone in a chat, and a message does not carry the Owner's Telegram user.
func (w writer) tokenText(tk templates.Token) string {
	if tk.Name == templates.MentionGroup {
		return "@" + zeroWidthSpace + w.esc(tk.Group)
	}
	return "@" + zeroWidthSpace + tk.Name
}

// length is the length of s in UTF-16 code units, as Telegram counts it.
func length(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r >= 0x10000 {
			n++
		}
	}
	return n
}

// fit lays m out within limit (C-29.FR-6, C-12.FR-11): the sections of m are shortened by messages.Shorten for a
// budget that shrinks by what the layout of Telegram adds, until the text fits. A message that still does not fit
// keeps its heading with the status word, its Mentions, its fields, its line of links and its footer only. The
// Mentions of a Page stand in its Lead (C-32.FR-9): "Step 1: <a href="tg://user?id=…">Ivan</a>, you are needed".
func fit(m messages.Message, w writer, mentions string, limit int) string {
	text, _ := fitted(m, w, mentions, limit)
	return text
}

// fitted is fit and how it fitted m, its Short the message shortened (C-38.FR-12); when only the heading, the fields,
// the links and the footer are left, every block went.
func fitted(m messages.Message, w writer, mentions string, limit int) (string, messages.Fit) {
	markup := messages.MarkupHTML
	if w.plain {
		markup = messages.MarkupPlain
	}
	if mentions != "" {
		mentions = m.MentionLine([]string{mentions}, " ", w.esc)
	}
	m = w.withFooter(m)
	m.Fields = capFields(m.Fields)
	budget := limit - length(mentions)
	for budget > 0 {
		fit := messages.FitTo(m, budget, markup)
		text := w.text(fit.Short, mentions)
		n := length(text)
		if n <= limit {
			return text, fit
		}
		budget -= max(n-limit, 1)
	}
	short, _ := messages.Shorten(messages.Message{Language: m.Language, Colour: m.Colour, Heading: m.Heading,
		StatusWord: m.StatusWord, Fields: m.Fields, Links: m.Links, Footer: m.Footer, FooterMention: m.FooterMention,
		FooterName: m.FooterName},
		max(limit/2-length(mentions), 1), markup)
	fit := messages.Fit{Short: short, Cut: messages.Cuttable(m), Shortened: true}
	// The line of links goes whole after the cut rest, so that "Open in Muster" keeps its link.
	links := short
	links.Heading, links.StatusWord, links.Fields, links.Footer, links.FooterMention = nil, "", nil, "", ""
	tail := w.text(links, "")
	head := short
	head.Links = nil
	if room := limit - length(tail) - 1; tail != "" && room > 0 {
		return cutEnd(w.text(head, mentions), room, w.plain) + "\n" + tail, fit
	}
	return cutEnd(w.text(short, mentions), limit, w.plain), fit
}

// cutEnd cuts a text that does not fit at its end; HTML is cut only as plain text would break no tag, so a cut HTML
// text loses its tags first and is never cut inside an entity.
func cutEnd(s string, limit int, plain bool) string {
	if length(s) <= limit {
		return s
	}
	if !plain {
		s = stripTags(s)
	}
	out := make([]rune, 0, limit)
	n := 0
	for _, r := range s {
		size := 1
		if r >= 0x10000 {
			size = 2
		}
		if n+size > limit-1 {
			break
		}
		out = append(out, r)
		n += size
	}
	cut := string(out)
	if amp := strings.LastIndexByte(cut, '&'); !plain && amp >= 0 && !strings.Contains(cut[amp:], ";") {
		cut = cut[:amp]
	}
	return cut + "…"
}

var tags = regexp.MustCompile(`<[^>]*>`)

// stripTags is HTML without its tags, its entities left escaped.
func stripTags(s string) string { return tags.ReplaceAllString(s, "") }

// mentionText is the Mentions of a Loud message, separated by spaces, without duplicates (C-12.FR-8): a User with a
// Telegram Account link as a `tg://user` link with their display name, otherwise their display name as text, which
// notifies nobody. Telegram offers no Mention of everyone and has no groups (S-037), so those targets are left out.
func mentionText(ts []mentions.Target, w writer) string {
	var out []string
	seen := map[string]bool{}
	for _, t := range ts {
		if t.Kind != mentions.TargetUser || t.User == nil {
			continue
		}
		name := w.esc(messages.Value(t.User.Name))
		s := name
		if !w.plain && userID.MatchString(t.User.ExternalID) {
			s = `<a href="tg://user?id=` + t.User.ExternalID + `">` + name + "</a>"
		}
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return strings.Join(out, " ")
}

// buttonStyles are the styles of inline buttons by style hint (F-066). Any other style fails the whole send or edit
// (F-067), so a neutral button, and any hint without a style here, is sent without one.
var buttonStyles = map[buttons.Style]string{
	buttons.StylePrimary: "primary",
	buttons.StyleSuccess: "success",
}

// keyboard is the inline keyboard of the buttons (C-14.FR-15): Ack, Unack, Unsnooze and Resolve — or a Reminder's
// Still on it and Unack — on one row, one Snooze button per Snooze duration on the next, and the Snooze presets on a
// third (C-10.FR-18), each sending its compact action id, at most buttons.MaxLen bytes, with the style of its hint. A
// button without a usable action id is left out. The keyboard is never nil, so that an edit always carries it and an
// edit to a state without buttons removes them on purpose (F-011).
func keyboard(bs []messages.Button) *inlineKeyboard {
	var first, snooze, presets []inlineButton
	for _, b := range bs {
		if b.ActionID == "" || len(b.ActionID) > buttons.MaxLen || !utf8.ValidString(b.ActionID) || !utf8.ValidString(b.Label) {
			continue
		}
		ib := inlineButton{Text: b.Label, CallbackData: b.ActionID, Style: buttonStyles[b.Style()]}
		switch {
		case b.Command == buttons.CommandSnooze && buttons.IsPreset(b.Argument):
			presets = append(presets, ib)
		case b.Command == buttons.CommandSnooze:
			snooze = append(snooze, ib)
		default:
			first = append(first, ib)
		}
	}
	k := &inlineKeyboard{InlineKeyboard: [][]inlineButton{}}
	for _, row := range [][]inlineButton{first, snooze, presets} {
		if len(row) > 0 {
			k.InlineKeyboard = append(k.InlineKeyboard, row)
		}
	}
	return k
}

// profileMessage lays out the already ordered blocks. The service text
// may link real people only on delivery. Keep all HTML processing before
// plain fallback, so entities are decoded just once.
func profileMessage(m messages.Message, w writer, mentioned string, test, live bool) outgoing {
	heading := messages.MarkupHTML
	if w.plain {
		// The plain link includes the URL. Stripping its HTML would leave
		// only the title when the number and keyboard are hidden.
		heading = messages.MarkupPlain
		// Add the pinned emoji before stripping HTML. A template may
		// itself contain a strike, including on a firing Alert.
		m.Blocks = slices.Clone(m.Blocks)
		for i := range m.Blocks {
			m.Blocks[i].ResolvedStyle = "emoji"
		}
	}
	if live {
		m = writer{}.withFooter(m)
	}
	var lines []string
	if test {
		lines = append(lines, w.esc(messages.TestMark(m.Language)))
	}
	if len(m.Blocks) > 0 && m.Blocks[0].Header != nil {
		lines = append(lines, w.output(m.ProfileText(m.Blocks[0], heading), heading))
	}
	if mentioned != "" {
		lines = append(lines, m.MentionLine([]string{mentioned}, " ", w.esc))
	}
	if body := w.output(m.ProfileBody(messages.MarkupHTML), messages.MarkupHTML); body != "" {
		lines = append(lines, body)
	}
	out := outgoing{Text: strings.Join(lines, "\n"), ReplyMarkup: keyboard(m.Buttons), LinkPreview: linkPreview{IsDisabled: true}}
	if !w.plain {
		out.ParseMode = "HTML"
	}
	return out
}
