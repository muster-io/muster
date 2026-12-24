// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

// Package messages renders what Muster sends to messengers (C-12): the markup-neutral Root message of C-12.FR-1 with
// its default content, the Thread replies, the Storm summary and the notices, in English or Russian per
// route.language and with absolute times in organization.time_zone; Route templates run in the sandbox of ADR-0012
// with a dry run on save and a preview, and the Fallback template stands in for a template that fails at runtime.
// It never sends: delivery stores what it renders as the Desired state and the adapters lay it out (ADR-0005).
package messages

import (
	"cmp"
	"embed"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/templates"
)

// Markup is the markup an adapter writes, which template output is written in and alert data are escaped for.
type Markup string

// The markups of C-12.FR-7: Mattermost Markdown, Telegram HTML, CommonMark for bridges, Slack's mrkdwn, and plain text
// for outgoing webhooks and the stored text of a Desired state.
const (
	MarkupMarkdown Markup = "markdown"
	MarkupHTML     Markup = "html"
	MarkupPlain    Markup = "plain"
	// MarkupCommonMark is CommonMark 0.31 with strikethrough, a bridge's envelope body (C-22.FR-4).
	MarkupCommonMark Markup = "commonmark"
	// MarkupMrkdwn is Slack's mrkdwn, the text of a Slack message's sections (C-24.FR-4, FR-7).
	MarkupMrkdwn Markup = "mrkdwn"
)

// Kind is what a message is.
type Kind string

// The kinds of messages.
const (
	KindRoot  Kind = "root"
	KindReply Kind = "reply"
	KindStorm Kind = "storm_summary"
)

// The colours of a message: the status of its Alert Group, or a Storm.
const (
	ColourFiring       = "firing"
	ColourAcknowledged = "acknowledged"
	ColourSnoozed      = "snoozed"
	ColourResolved     = "resolved"
	ColourStorm        = "storm"
)

// Message is a rendered message, neutral of any markup. A Root message has the compact layout of C-29.FR-1: the colour
// of its status, the heading with #N and the title linked to the Alert Group page with the status as a word, the
// fields, the summary and the description, the key labels of the Route's "Labels in the message", the Alerts by their
// distinguishing label, the notices, the footer, the buttons and the links. A Route's root_message template replaces
// the summary, the description, the key labels and the Alerts with its Body (C-29.FR-5); the Fallback template shows
// every label in the sections of L1 — the group labels, common labels and the Alerts one per line — which a Desired
// state stored by an earlier version may also have, with its environment and common annotations (C-12.FR-1 of L1);
// Lines are the text of a Thread reply, a Storm summary or the Fallback template. Each adapter lays a Message out for
// its messenger and
// escapes its neutral text (C-13.FR-8, C-14.FR-13); a Body and the template lines of Alerts are already written in
// their Markup, where a trusted Mention token of the `mention` function stands for the adapter to render
// (C-12.FR-8). Footers are the footer per identity space where the user it names has an Account link, with a trusted
// Mention token where the user stands, and FooterUsers that user per identity space, whom its adapter writes as its
// messenger's Mention (C-12.FR-12); a Desired state stored before them names the user in Footers as text. Language and
// TimeZone are those it was rendered in, for the notes delivery adds at call time. SnoozeSeconds are the Route's
// Snooze durations, which its Snooze buttons name by index, set only in CommonMark and mrkdwn: a bridge writes the
// first in the commands line and drops Snooze buttons from the longest (C-22.FR-5), Slack's Snooze menu names each as
// its option (C-24.FR-5), and the Desired states of the other markups keep their hashes. Owner is the Muster display
// name of who acknowledged an acknowledged Alert Group, made safe, set only in CommonMark for the `owner` of a
// bridge's layout (C-29.FR-8), so that the Desired states of the other markups keep their hashes too.
type Message struct {
	// Only the private storage codec writes the optional reduction plan.
	plan *profilePlan
	// direct retains field boundaries only while fitting a private Page.
	// It never enters the Desired state of a Root message or a bridge payload.
	direct *directText

	Kind              Kind                  `json:"kind"`
	Language          string                `json:"language"`
	TimeZone          string                `json:"time_zone"`
	Colour            string                `json:"colour"`
	Heading           *Heading              `json:"heading,omitempty"`
	StatusWord        string                `json:"status_word,omitempty"`
	Fields            []Label               `json:"fields,omitempty"`
	Environment       string                `json:"environment,omitempty"`
	GroupLabels       []Label               `json:"group_labels,omitempty"`
	CommonLabels      []Label               `json:"common_labels,omitempty"`
	CommonAnnotations []Label               `json:"common_annotations,omitempty"`
	Summary           string                `json:"summary,omitempty"`
	Description       string                `json:"description,omitempty"`
	Body              *Body                 `json:"body,omitempty"`
	KeyLabels         []KeyLabel            `json:"key_labels,omitempty"`
	AlertsLine        *AlertsLine           `json:"alerts_line,omitempty"`
	Alerts            *AlertList            `json:"alerts,omitempty"`
	Lines             []string              `json:"lines,omitempty"`
	Links             []Link                `json:"links,omitempty"`
	Notices           []string              `json:"notices,omitempty"`
	Footer            string                `json:"footer,omitempty"`
	Footers           map[string]string     `json:"footers,omitempty"`
	FooterUsers       map[string]FooterUser `json:"footer_users,omitempty"`
	Buttons           []Button              `json:"buttons"`
	SnoozeSeconds     []int64               `json:"snooze_seconds,omitempty"`
	Owner             string                `json:"owner,omitempty"`
	// FooterPeople are, for a footer that names several people — the Assignees before an acknowledgement
	// (C-29.FR-1, C-32.FR-12) — the people per identity space where one of them has an Account link, in the order of
	// the footer's tokens, a person without a link there empty; FooterUsers holds the one user of any other footer.
	FooterPeople map[string][]FooterUser `json:"footer_people,omitempty"`
	// Assignees are the Assignees the footer names before an acknowledgement, in its order, each with the owning Team
	// of their chain, made safe, and ChainsStopped marks the footer of an acknowledgement that stopped running chains;
	// both are set only in CommonMark, for a bridge's layout (C-29.FR-8), as Owner is.
	Assignees     []Person `json:"assignees,omitempty"`
	ChainsStopped bool     `json:"chains_stopped,omitempty"`
	// FooterMention is the people of the footer as an adapter writes them in its markup, in the order of the footer's
	// tokens and joined by FooterSep — empty for a person it names by name — and FooterName their Muster display names
	// made safe and joined alike, which a footer cut by shortening keeps instead; WithFooterIn sets both for the layout,
	// and neither is stored.
	FooterMention string `json:"-"`
	FooterName    string `json:"-"`
	// Lead is the text around the Mentions of a Page (C-32.FR-9): an adapter that lays the Mentions out in a line of
	// their own writes Before, the Mentions and After as that line, "Step 1: @ivan, you are needed", and leaves the
	// line out without Mentions.
	Lead *Lead `json:"lead,omitempty"`
	// Order is the order of the four movable blocks of a Root message under its Route's message layout (C-38.FR-2) —
	// BlockFields, BlockText, BlockLabels and BlockAlerts — and empty for the order of Muster's default, so that the
	// Desired state of a Root message in that order keeps its hash. In CommonMark it names every block, hidden ones
	// included; in any other markup only those its messenger shows in that order (orderFor). BlockOrder reads it.
	Order []string `json:"order,omitempty"`
	// Attached marks the Root message of an attached Alert Group, its line that names its main Alert Group
	// (C-37.FR-10): one line linked to the main Alert Group, without buttons, and in CommonMark also the heading and
	// status a bridge's layout requires. Delivery counts the status such a message shows as unknown, so that past a
	// bridge's edit window a change to, of or from the line requires a new Root message once no Maintenance window
	// keeps the Alert Group back (C-22.FR-9, C-34.FR-11). Unset for
	// any other message, whose hash it keeps.
	Attached bool `json:"attached,omitempty"`
	// Present only for a rendered Message profile. Omitting these keeps old
	// Desired state payloads and their hashes byte-for-byte stable.
	Blocks          []ProfileBlock          `json:"blocks,omitempty"`
	RequiredService *ServiceBlock           `json:"required_service,omitempty"`
	StatusStyles    *messageprofiles.Styles `json:"status_styles,omitempty"`
}

// ProfileBlock is one visible occurrence in document order. Diagnostics and
// source settings belong to the editor, never to this representation.
type ProfileBlock struct {
	ID            string            `json:"id"`
	Kind          string            `json:"kind"`
	Source        string            `json:"source,omitempty"`
	Caption       string            `json:"caption,omitempty"`
	Format        string            `json:"format,omitempty"`
	BoldNames     bool              `json:"bold_names,omitempty"`
	Text          string            `json:"text,omitempty"`
	Items         []ProfileValue    `json:"items,omitempty"`
	Rows          []ProfileRow      `json:"rows,omitempty"`
	Firing        int64             `json:"firing_count,omitempty"`
	Resolved      int64             `json:"resolved_count,omitempty"`
	ResolvedStyle string            `json:"resolved_style,omitempty"`
	GroupURL      string            `json:"group_url,omitempty"`
	Header        *HeaderBlock      `json:"heading,omitempty"`
	BodyText      *TextBlock        `json:"text_block,omitempty"`
	Information   *InformationBlock `json:"information,omitempty"`
	Service       *ServiceBlock     `json:"service,omitempty"`
	Buttons       *ButtonBlock      `json:"buttons,omitempty"`
	Links         []ProfileLink     `json:"links,omitempty"`
}

// ProfileValue preserves the source key separately from its display name.
// A count has no values. An explicitly empty string is a value.
type ProfileValue struct {
	Key       string          `json:"key"`
	Alias     string          `json:"alias,omitempty"`
	Values    []string        `json:"values,omitempty"`
	Count     int64           `json:"count,omitempty"`
	Remaining int64           `json:"remaining,omitempty"`
	Links     [][]ProfileLink `json:"links,omitempty"`
	// Compared before applying a cap or neutralizing @, then discarded.
	annotationURLs map[int]string
}

// ProfileRow refers to one episode. Only the Integration public ID,
// fingerprint and episode cross the API boundary.
type ProfileRow struct {
	Line          string         `json:"line,omitempty"`
	AlertID       int64          `json:"alert_id,omitempty"`
	IntegrationID string         `json:"integration_id,omitempty"`
	Fingerprint   string         `json:"fingerprint"`
	Episode       int64          `json:"episode,omitempty"`
	Resolved      bool           `json:"resolved"`
	Labels        []ProfileValue `json:"labels,omitempty"`
	Annotations   []ProfileValue `json:"annotations,omitempty"`
	Links         []ProfileLink  `json:"links,omitempty"`
}

// Lead is the text before and after the Mentions of a message whose Mentions stand in its text, neutral and in the
// message's language; an adapter escapes it for its markup.
type Lead struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

// MentionLine is the line of the Mentions of m that an adapter writes first, joined by sep: the Mentions alone, or,
// with a Lead, the Lead's text around them, escaped by escape; empty without Mentions.
func (m Message) MentionLine(names []string, sep string, escape func(string) string) string {
	if len(names) == 0 {
		return ""
	}
	line := strings.Join(names, sep)
	if m.Lead == nil {
		return line
	}
	if escape == nil {
		escape = func(s string) string { return s }
	}
	return escape(Neutralize(m.Lead.Before)) + line + escape(Neutralize(m.Lead.After))
}

// FooterUser is the user a footer names in an identity space where they have an Account link, with only what its
// adapter writes them by, so that the Desired state, whose hash is that of its JSON, changes only with what a
// messenger shows (C-12.FR-12): their Muster display name, and the username, the messenger's user id and the display
// name of the link where its messenger's Mention uses them.
type FooterUser struct {
	Name        string `json:"name"`
	Username    string `json:"username,omitempty"`
	ExternalID  string `json:"external_id,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
}

// Person is a person a footer names, the Assignees: their Muster display name and the name of the owning Team of
// their chain, empty for none, both made safe.
type Person struct {
	Name string `json:"name"`
	Team string `json:"team,omitempty"`
}

// FooterUserToken is the name of the trusted Mention token that stands for the user in the footer of an identity space
// where they have an Account link (C-12.FR-12). The `mention` function of templates never writes it, and neutral text
// never carries a token, so only Muster's own footer has one. A footer that names several people has one token per
// person, the first without a group and the others with their position as the group (FooterToken).
const FooterUserToken = "user"

// FooterSep joins the Mentions and the names of the people of a footer in FooterMention and FooterName.
const FooterSep = "\x1f"

// FooterToken is the token of the i-th person of a footer.
func FooterToken(i int) string {
	if i == 0 {
		return templates.MentionToken(templates.Token{Name: FooterUserToken})
	}
	return templates.MentionToken(templates.Token{Name: FooterUserToken, Group: strconv.Itoa(i)})
}

// footerIndex is the position of the person a token of a footer stands for, false for another token.
func footerIndex(tk templates.Token) (int, bool) {
	if tk.Name != FooterUserToken {
		return 0, false
	}
	if tk.Group == "" {
		return 0, true
	}
	i, err := strconv.Atoi(tk.Group)
	return i, err == nil && i > 0
}

// part is the i-th of the parts of s joined by FooterSep, empty when there is none.
func part(s string, i int) string {
	parts := strings.Split(s, FooterSep)
	if i < len(parts) {
		return parts[i]
	}
	return ""
}

// FooterNamed is the footer of m with each of its people by their Muster display name, as a footer that mentions
// nobody shows them: what a footer cut by shortening keeps, and the layout's notice.
func (m Message) FooterNamed() string {
	return templates.ReplaceTokens(m.Footer, func(tk templates.Token) string {
		i, _ := footerIndex(tk)
		return part(m.FooterName, i)
	})
}

// FooterPeopleIn are the people of the footer in the identity space space, in the order of its tokens: the footer's
// several people, or its one user, with an Account link there; none in a space where nobody it names has one.
func (m Message) FooterPeopleIn(space string) []FooterUser {
	if p, ok := m.FooterPeople[space]; ok {
		return p
	}
	if u, ok := m.FooterUsers[space]; ok {
		return []FooterUser{u}
	}
	return nil
}

// FooterIn is the footer in an identity space — "telegram", "mattermost:<connection>", "slack:<connection>" or
// "bridge:<connection>" — with the token of the user it names when they have an Account link there, otherwise the
// footer that names them by their Muster display name (C-12.FR-12).
func (m Message) FooterIn(space string) string {
	if f, ok := m.Footers[space]; ok {
		return f
	}
	return m.Footer
}

// WithFooterIn is m with the footer of the identity space space as its only footer, for an adapter to lay out
// (C-12.FR-12): each person with an Account link there is written by mention, the adapter's own Mention of them in its
// markup — or their name escaped for it where it cannot mention them — in the order of the footer's tokens, and by
// their Muster display name when mention is nil or writes nothing. A message without footers by identity space is
// returned as it is, so that calling WithFooterIn again changes nothing.
func (m Message) WithFooterIn(space string, mention func(mentions.User) string) Message {
	if m.Footers == nil && m.FooterUsers == nil && m.FooterPeople == nil {
		return m
	}
	people := m.FooterPeopleIn(space)
	cp := m
	cp.Footer, cp.Footers, cp.FooterUsers, cp.FooterPeople = m.FooterIn(space), nil, nil, nil
	names, written := make([]string, len(people)), make([]string, len(people))
	mentioned := false
	for i, u := range people {
		names[i] = Value(u.Name)
		if mention != nil && (u.Username != "" || u.ExternalID != "") {
			written[i] = mention(mentions.User{Name: u.Name, Username: u.Username, ExternalID: u.ExternalID,
				DisplayName: u.DisplayName})
		}
		mentioned = mentioned || written[i] != ""
	}
	cp.Footer = templates.ReplaceTokens(cp.Footer, func(tk templates.Token) string {
		i, ok := footerIndex(tk)
		switch {
		case !ok:
			return ""
		case i < len(people) && written[i] != "":
			return FooterToken(i)
		case i < len(people):
			return names[i]
		}
		return ""
	})
	cp.FooterMention, cp.FooterName = "", ""
	if mentioned {
		cp.FooterMention, cp.FooterName = strings.Join(written, FooterSep), strings.Join(names, FooterSep)
	}
	return cp
}

// OnlyFooterIn is m with the footer and the user of the identity space space alone, from which the hash of the Desired
// state of a Root message in a Destination of that space is computed: an Account link in another space changes nothing
// that its messenger shows, so it must change no hash either (C-12.FR-12). WithFooterIn lays it out as it lays out m.
// A message without footers by identity space, or without one for space, keeps only Footer, which names the user by
// their Muster display name.
func (m Message) OnlyFooterIn(space string) Message {
	if m.Footers == nil && m.FooterUsers == nil && m.FooterPeople == nil {
		return m
	}
	cp := m
	cp.Footers, cp.FooterUsers, cp.FooterPeople = nil, nil, nil
	if f, ok := m.Footers[space]; ok {
		cp.Footers = map[string]string{space: f}
	}
	if u, ok := m.FooterUsers[space]; ok {
		cp.FooterUsers = map[string]FooterUser{space: u}
	}
	if p, ok := m.FooterPeople[space]; ok {
		cp.FooterPeople = map[string][]FooterUser{space: p}
	}
	return cp
}

// FooterText is the footer of m laid out by esc: its text escaped as a whole, and the token of each of its people —
// which survives the escaping of every markup — then the Mention that WithFooterIn chose for them, as it is.
func (m Message) FooterText(esc func(string) string) string {
	var people []int
	s := templates.ReplaceTokens(m.Footer, func(tk templates.Token) string {
		if i, ok := footerIndex(tk); ok {
			people = append(people, i)
			return FooterToken(i)
		}
		return ""
	})
	s = esc(s)
	for _, i := range people {
		s = strings.ReplaceAll(s, FooterToken(i), part(m.FooterMention, i))
	}
	return s
}

// Heading is #N and the title of the Alert Group, linked to its page.
type Heading struct {
	Number int64 `json:"number"`
	// A Root template keeps its machine number even when its heading hides it.
	HideNumber bool   `json:"hide_number,omitempty"`
	Title      string `json:"title"`
	URL        string `json:"url"`
}

// DisplayTitle adds the visible part of the number to a title escaped by
// the caller for its channel. The underlying Heading remains intact.
func (h Heading) DisplayTitle(title string) string {
	if h.HideNumber {
		return title
	}
	return "#" + strconv.FormatInt(h.Number, 10) + " " + title
}

// Label is a label or an annotation.
type Label struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// KeyLabel is a label of the line of key labels (C-29.FR-2): its value when every firing Alert has the same one, or
// with Count above 1 how many values they have.
type KeyLabel struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
	Count int    `json:"count,omitempty"`
}

// Text is the key label as the line shows it in lang: `name=value`, or "name: 2 values".
func (k KeyLabel) Text(lang string) string {
	if k.Count > 1 {
		return k.Name + ": " + k.ValueText(lang)
	}
	return k.Name + "=" + k.Value
}

// ValueText is the value of the key label in lang: its value, or "2 values" when they differ.
func (k KeyLabel) ValueText(lang string) string {
	if k.Count > 1 {
		return N(lang, "labels.values", int64(k.Count), nil)
	}
	return k.Value
}

// KeyLabelsLine is the line of key labels of m as neutral text, `system=kubernetes · namespace: 2 values`; empty when
// it has none.
func KeyLabelsLine(m Message) string {
	parts := make([]string, len(m.KeyLabels))
	for i, k := range m.KeyLabels {
		parts[i] = k.Text(m.Language)
	}
	return strings.Join(parts, " · ")
}

// AlertsLine is the Alerts of a Root message by their distinguishing label (C-29.FR-3): the label, the values of the
// Alerts listed with whether each is resolved, firing ones first, the output of the Route's line template for each
// listed Alert when it has one, and how many Alerts the Alert Group has.
type AlertsLine struct {
	Label  string       `json:"label,omitempty"`
	Values []AlertValue `json:"values,omitempty"`
	Lines  []AlertLine  `json:"lines,omitempty"`
	Total  int64        `json:"total"`
}

// AlertValue is the value of the distinguishing label of a listed Alert.
type AlertValue struct {
	Value    string `json:"value"`
	Resolved bool   `json:"resolved,omitempty"`
}

// More is how many Alerts the line does not list, which "…and K more" counts.
func (a AlertsLine) More() int64 {
	listed := len(a.Values)
	if len(a.Lines) > 0 {
		listed = len(a.Lines)
	}
	return max(a.Total-int64(listed), 0)
}

// AlertsLines lays out the Alerts line of m (C-29.FR-3): "pod: a, b, c …and 7 more" as one line, or with a line
// template one line per listed Alert after bullet and then "…and K more"; esc escapes neutral text, output writes the
// output of a line template and strike strikes a resolved Alert through. None without an Alerts line.
func AlertsLines(m Message, esc func(string) string, output func(AlertLine) string, strike func(string) string,
	bullet string) []string {
	a := m.AlertsLine
	if a == nil {
		return nil
	}
	more := ""
	if k := a.More(); k > 0 {
		more = esc(T(m.Language, "alerts.andMore", Args{"count": strconv.FormatInt(k, 10)}))
	}
	var out []string
	if len(a.Lines) > 0 {
		for _, l := range a.Lines {
			text := output(l)
			if l.Resolved {
				text = strike(text)
			}
			if text != "" {
				out = append(out, bullet+text)
			}
		}
		if more != "" {
			out = append(out, more)
		}
		return out
	}
	values := make([]string, 0, len(a.Values))
	for _, v := range a.Values {
		text := esc(v.Value)
		if v.Resolved {
			text = strike(text)
		}
		values = append(values, text)
	}
	line := esc(a.Label+": ") + strings.Join(values, ", ")
	if more != "" {
		line += " " + more
	}
	return []string{line}
}

// HeadingLine is the heading of m around linked, the number and the title as its markup links them (C-29.FR-1 item 1):
// "#12 PodDown — 🔴 Firing", the status emoji beside the word; a message without the word, a Desired state stored by
// an earlier version, keeps the heading of L1, "🔴 #12 PodDown".
func HeadingLine(m Message, linked string) string {
	emoji := m.StatusStyle().Emoji
	if m.StatusWord == "" {
		return strings.TrimSpace(emoji + " " + linked)
	}
	return linked + " — " + strings.TrimSpace(emoji+" "+m.StatusWord)
}

// The length limits the adapters declare (C-12.FR-11), by the markup each writes: a Mattermost post (F-057), a
// Telegram message (C-14.FR-13) and a section of a Slack message (F-076); a bridge declares its own.
var messengerLimits = map[Markup]int{MarkupMarkdown: 16_383, MarkupHTML: 4096, MarkupMrkdwn: 3000}

// MessengerLimit is the length limit of the adapter that writes markup, 0 for a bridge's CommonMark and plain text.
func MessengerLimit(markup Markup) int {
	return messengerLimits[markup]
}

// MessengerLength is the length of s as the messenger of markup counts it: UTF-16 code units for Telegram's HTML,
// characters otherwise.
func MessengerLength(s string, markup Markup) int {
	if markup != MarkupHTML {
		return utf8.RuneCountInString(s)
	}
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// Body is the output of a Route's root_message template, in the markup it was rendered for.
type Body struct {
	Text   string `json:"text"`
	Markup Markup `json:"markup"`
}

// AlertList is the Alerts section: one line per Alert up to message.alerts_listed, or above it the distinct values of
// each label that differs between the Alerts and a link to the full list. With lines, the distinct values are kept
// for shortening and not shown.
type AlertList struct {
	Lines    []AlertLine `json:"lines,omitempty"`
	Distinct []Distinct  `json:"distinct,omitempty"`
	FullList *Link       `json:"full_list,omitempty"`
}

// AlertLine is the line of one Alert; Markup is set for the output of a Route's line template.
type AlertLine struct {
	Text     string `json:"text"`
	Resolved bool   `json:"resolved,omitempty"`
	Markup   Markup `json:"markup,omitempty"`
}

// Distinct is the distinct values of a label that differs between the Alerts, at most the per-label limit, and how
// many more there are.
type Distinct struct {
	Label  string   `json:"label"`
	Values []string `json:"values"`
	More   int      `json:"more,omitempty"`
}

// Link is a link with its text.
type Link struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// Button is a Command button: the Command, its argument (the index of a Snooze duration), its label and the signed
// action id with the full id of the key that signed it (C-12.FR-1, internal/buttons).
type Button struct {
	Command  string `json:"command"`
	Argument int    `json:"argument,omitempty"`
	Label    string `json:"label"`
	ActionID string `json:"action_id,omitempty"`
	KeyID    string `json:"key_id,omitempty"`
}

// Style is the style hint of the button, decided by its Command. It is not a field: the JSON of a Message is the
// Desired state's payload and the input of its hash, which the style must not change.
func (b Button) Style() buttons.Style {
	return buttons.StyleOf(b.Command)
}

// Text is the message laid out as plain text: the stored text of a Desired state.
func (m Message) Text() string {
	return Layout(m, MarkupPlain)
}

// statusEmoji is the colour of item 1 as an emoji (C-12.FR-1).
var statusEmoji = map[string]string{
	ColourFiring: "🔴", ColourAcknowledged: "🟠", ColourResolved: "🟢", ColourSnoozed: "⚪", ColourStorm: "⛈",
}

// statusColours are the colour of item 1 as RGB (C-12.FR-1), which a Mattermost attachment and a bridge's envelope
// show.
var statusColours = map[string]string{
	ColourFiring: "#d32f2f", ColourAcknowledged: "#f57c00", ColourResolved: "#388e3c", ColourSnoozed: "#9e9e9e",
	ColourStorm: "#6a1b9a",
}

// StatusColour is the colour of a message as RGB, "#d32f2f" for firing; empty for an unknown one.
func StatusColour(colour string) string {
	return statusColours[colour]
}

// StatusEmoji is the colour of a message as an emoji, 🔴 for firing; empty for an unknown one.
func StatusEmoji(colour string) string {
	return statusEmoji[colour]
}

// Layout lays m out as text in a markup, as the preview shows it: one section per line in the order of C-29.FR-1 — the
// heading with the status word, the fields as "{name}: {value}", the summary, the description, the body, the key
// labels, the Alerts, then the notices, the footer and the links — neutral text escaped for the markup and without
// Mention tokens, template output as written with its tokens shown as `@` names — in mrkdwn with its literal Mentions
// neutralized, as a Slack message carries it — and the buttons as a last line of bracketed labels. The fields, the
// text, the key labels and the Alerts come in the order of the Route's layout (BlockOrder), a template's body at the
// place of the first of the last three (BodyBlock, C-38.FR-8).
// The adapters lay messages out for their messengers, a Slack message's body section with this layout in mrkdwn.
// CommonMark has a layout of its own, which a bridge's envelope body takes.
func Layout(m Message, markup Markup) string {
	if markup == MarkupCommonMark {
		return layoutCommonMark(m)
	}
	escape := Escaper(markup)
	// Only template output may carry a Mention token; neutral text never shows one.
	esc := func(s string) string { return escape(templates.StripTokens(s)) }
	tmpl := func(s string) string {
		s = templates.ReplaceTokens(s, tokenText)
		if markup == MarkupMrkdwn {
			return NeutralizeMrkdwnMentions(s)
		}
		return s
	}
	var out []string
	add := func(s string) {
		if s != "" {
			out = append(out, s)
		}
	}
	if h := m.Heading; h != nil {
		add(HeadingLine(m, link(markup, h.DisplayTitle(h.Title), h.URL)))
	}
	body := BodyBlock(m)
	for _, block := range BlockOrder(m) {
		switch block {
		case BlockFields:
			for _, f := range m.Fields {
				add(esc(f.Name + ": " + f.Value))
			}
		case BlockText:
			// The environment and the label sections are the Fallback template's and of earlier versions, whose
			// order is always Muster's default: they stand where they stood, before the summary.
			add(esc(m.Environment))
			for _, section := range [][]Label{m.GroupLabels, m.CommonLabels, m.CommonAnnotations} {
				for _, l := range section {
					add(esc(l.Name + ": " + l.Value))
				}
			}
			add(esc(strings.TrimSpace(m.Summary)))
			add(esc(strings.TrimSpace(m.Description)))
		case BlockLabels:
			add(esc(KeyLabelsLine(m)))
		case BlockAlerts:
			for _, l := range AlertsLines(m, esc, func(l AlertLine) string { return tmpl(l.Text) },
				func(s string) string { return struck(markup, s) }, bullet(markup)) {
				add(l)
			}
			for _, l := range fallbackAlerts(m, markup, esc, tmpl) {
				add(l)
			}
		}
		if block == body && m.Body != nil {
			add(tmpl(strings.TrimRight(m.Body.Text, "\n")))
		}
	}
	for _, l := range m.Lines {
		add(esc(l))
	}
	for _, n := range m.Notices {
		add(esc(n))
	}
	add(m.FooterText(escape))
	if len(m.Links) > 0 {
		links := make([]string, len(m.Links))
		for i, l := range m.Links {
			links[i] = link(markup, l.Text, l.URL)
		}
		add(strings.Join(links, " · "))
	}
	if len(m.Buttons) > 0 {
		labels := make([]string, len(m.Buttons))
		for i, b := range m.Buttons {
			labels[i] = "[" + esc(b.Label) + "]"
		}
		add(strings.Join(labels, " "))
	}
	return strings.Join(out, "\n")
}

// fallbackAlerts are the lines of the Alerts section of the Fallback template, and of a Desired state of an earlier
// version, in markup: one per Alert, resolved ones struck through, or without them the distinct values of the labels
// that differ, then the link to the full list. esc escapes neutral text and tmpl writes template output.
func fallbackAlerts(m Message, markup Markup, esc, tmpl func(string) string) []string {
	a := m.Alerts
	if a == nil {
		return nil
	}
	var out []string
	for _, l := range a.Lines {
		text := tmpl(l.Text)
		if l.Markup == "" {
			text = esc(l.Text)
		}
		if l.Resolved {
			text = struck(markup, text)
		}
		out = append(out, bullet(markup)+text)
	}
	for _, d := range a.Distinct {
		if len(a.Lines) > 0 {
			break // kept for shortening only
		}
		line := d.Label + ": " + strings.Join(d.Values, ", ")
		if d.More > 0 {
			line += " " + T(m.Language, "alerts.more", Args{"count": strconv.Itoa(d.More)})
		}
		out = append(out, esc(line))
	}
	if a.FullList != nil {
		out = append(out, link(markup, a.FullList.Text, a.FullList.URL))
	}
	return out
}

// tokenText is a trusted Mention token as the preview and the plain text show it: `@` and its word or group, the
// Owner as @owner; each adapter writes its own syntax instead (S-061, S-042).
func tokenText(tk templates.Token) string {
	if tk.Name == templates.MentionGroup {
		return "@" + tk.Group
	}
	return "@" + tk.Name
}

// markdownURL escapes the characters that end or break the target of a Markdown link.
var markdownURL = strings.NewReplacer("(", "%28", ")", "%29", "<", "%3C", ">", "%3E", "\\", "%5C")

// commonMarkURL escapes the characters that end or break the destination of a CommonMark link, a space included.
var commonMarkURL = strings.NewReplacer("(", "%28", ")", "%29", "<", "%3C", ">", "%3E", "\\", "%5C", " ", "%20")

// mrkdwnURL escapes the characters that end or break the URL of a mrkdwn link, `<url|text>`: the control characters
// of mrkdwn, the bar that starts its text and a space; `&` becomes the entity Slack reads back as `&`.
var mrkdwnURL = strings.NewReplacer("&", "&amp;", "<", "%3C", ">", "%3E", "|", "%7C", " ", "%20")

func link(markup Markup, text, url string) string {
	esc := Escaper(markup)
	if url == "" {
		return esc(text)
	}
	switch markup {
	case MarkupMarkdown:
		return "[" + esc(text) + "](" + markdownURL.Replace(url) + ")"
	case MarkupHTML:
		return `<a href="` + esc(url) + `">` + esc(text) + "</a>"
	case MarkupCommonMark:
		return commonMarkLink(esc(text), url)
	case MarkupMrkdwn:
		return "<" + mrkdwnURL.Replace(url) + "|" + esc(text) + ">"
	case MarkupPlain:
	}
	return text + " " + url
}

// commonMarkLink is a CommonMark link to url whose text is already escaped; text alone without a url.
func commonMarkLink(text, url string) string {
	if url == "" {
		return text
	}
	return "[" + text + "](" + commonMarkURL.Replace(url) + ")"
}

// struck trims s in CommonMark and mrkdwn, where a delimiter next to a space opens or closes nothing.
func struck(markup Markup, s string) string {
	switch markup {
	case MarkupMarkdown:
		return "~~" + s + "~~"
	case MarkupHTML:
		return "<s>" + s + "</s>"
	case MarkupCommonMark:
		return around("~~", strings.TrimSpace(s))
	case MarkupMrkdwn:
		return around("~", strings.TrimSpace(s))
	case MarkupPlain:
	}
	return s
}

// around puts a delimiter around s, which stays empty when it is.
func around(delimiter, s string) string {
	if s == "" {
		return ""
	}
	return delimiter + s + delimiter
}

func bullet(markup Markup) string {
	if markup == MarkupMarkdown || markup == MarkupCommonMark {
		return "- "
	}
	return "• "
}

// hardBreak ends a line inside a CommonMark paragraph or block quote.
const hardBreak = "\\\n"

// layoutCommonMark lays m out in CommonMark with strikethrough, as a bridge's envelope body (C-22.FR-4): one block per
// section, separated by blank lines — the heading, the fields, the environment and each label
// section of the Fallback template as a block quote of bold names and their values, the summary, the description, the
// body, the key labels, the Alerts line, the Alerts of the Fallback template as a bullet list with resolved ones struck
// through, the distinct values, the link to the full list, the text lines, the links, each notice, the footer and the
// buttons — with the lines of a block joined by hard line breaks. Neutral text is escaped and template output kept as
// written.
func layoutCommonMark(m Message) string {
	esc := func(s string) string { return EscapeCommonMark(templates.StripTokens(s)) }
	var out []string
	add := func(s string) {
		if s != "" {
			out = append(out, s)
		}
	}
	// lines joins the lines that are not empty with hard line breaks, each after prefix.
	lines := func(prefix string, ls []string) string {
		ls = slices.DeleteFunc(slices.Clone(ls), func(s string) bool { return s == "" })
		if len(ls) == 0 {
			return ""
		}
		return prefix + strings.Join(ls, hardBreak+prefix)
	}
	if h := m.Heading; h != nil {
		title := h.DisplayTitle(esc(h.Title))
		add(HeadingLine(m, commonMarkLink(title, h.URL)))
	}
	body := BodyBlock(m)
	for _, block := range BlockOrder(m) {
		switch block {
		case BlockFields:
			fields := make([]string, len(m.Fields))
			for i, f := range m.Fields {
				fields[i] = esc(f.Name + ": " + f.Value)
			}
			add(lines("", fields))
		case BlockText:
			add(esc(m.Environment))
			for _, section := range [][]Label{m.GroupLabels, m.CommonLabels, m.CommonAnnotations} {
				quoted := make([]string, len(section))
				for i, l := range section {
					quoted[i] = strings.TrimSpace(around("**", esc(l.Name)) + " " + esc(l.Value))
				}
				add(lines("> ", quoted))
			}
			summary := esc(strings.TrimSpace(m.Summary))
			if m.StatusWord == "" {
				// A Desired state stored before the compact layout, without the status word, keeps the italic summary
				// of L1.
				summary = around("*", summary)
			}
			add(summary)
			add(esc(strings.TrimSpace(m.Description)))
		case BlockLabels:
			add(esc(KeyLabelsLine(m)))
		case BlockAlerts:
			commonMarkAlerts(m, esc, lines, add)
		}
		if block == body && m.Body != nil {
			add(templates.ReplaceTokens(strings.TrimRight(m.Body.Text, "\n"), tokenText))
		}
	}
	text := make([]string, len(m.Lines))
	for i, l := range m.Lines {
		text[i] = esc(l)
	}
	add(lines("", text))
	// The links keep their place of L1 in a bridge's body, before the notices and the footer.
	links := make([]string, len(m.Links))
	for i, l := range m.Links {
		links[i] = link(MarkupCommonMark, l.Text, l.URL)
	}
	add(strings.Join(links, " · "))
	for _, n := range m.Notices {
		add(esc(n))
	}
	add(m.FooterText(EscapeCommonMark))
	labels := make([]string, len(m.Buttons))
	for i, b := range m.Buttons {
		labels[i] = `\[` + esc(b.Label) + `\]`
	}
	add(strings.Join(labels, " "))
	return strings.Join(out, "\n\n")
}

// commonMarkAlerts adds the blocks of the Alerts of m in CommonMark: the Alerts line, then the Alerts of the Fallback
// template as a bullet list with resolved ones struck through, or without them the distinct values, and the link to
// the full list. esc escapes neutral text and lines joins the lines of a block.
func commonMarkAlerts(m Message, esc func(string) string, lines func(string, []string) string, add func(string)) {
	add(strings.Join(AlertsLines(m, esc, func(l AlertLine) string {
		if l.Markup == "" {
			return esc(l.Text)
		}
		return templates.ReplaceTokens(l.Text, tokenText)
	}, func(s string) string { return struck(MarkupCommonMark, s) }, bullet(MarkupCommonMark)), "\n"))
	a := m.Alerts
	if a == nil {
		return
	}
	items := make([]string, 0, len(a.Lines))
	for _, l := range a.Lines {
		text := templates.ReplaceTokens(l.Text, tokenText)
		if l.Markup == "" {
			text = esc(l.Text)
		}
		if l.Resolved {
			text = struck(MarkupCommonMark, text)
		}
		if text != "" {
			items = append(items, bullet(MarkupCommonMark)+text)
		}
	}
	add(strings.Join(items, "\n"))
	if len(a.Lines) == 0 {
		distinct := make([]string, len(a.Distinct))
		for i, d := range a.Distinct {
			line := d.Label + ": " + strings.Join(d.Values, ", ")
			if d.More > 0 {
				line += " " + T(m.Language, "alerts.more", Args{"count": strconv.Itoa(d.More)})
			}
			distinct[i] = esc(line)
		}
		add(lines("", distinct))
	}
	if a.FullList != nil {
		add(link(MarkupCommonMark, a.FullList.Text, a.FullList.URL))
	}
}

// CommandsLine is the line that ends the body of a Root message for a bridge that forwards Thread messages and has no
// buttons (C-22.FR-5): the Text commands of its buttons in its language, the first Snooze duration only — "Reply in
// the Thread: ack · resolve · snooze 1h" — or with mentionsOnly, for a bridge that forwards only messages that mention
// the bot, "Reply in the Thread, mentioning the bot: …". A message without buttons, a resolved one, has none.
func CommandsLine(m Message, mentionsOnly bool) string {
	var words []string
	snooze := false
	for _, b := range m.Buttons {
		if b.Command != buttons.CommandSnooze {
			key := map[string]string{buttons.CommandStillOnIt: "stillOnIt"}[b.Command]
			words = append(words, T(m.Language, "textCommand."+cmp.Or(key, b.Command), nil))
			continue
		}
		if !snooze && b.Argument < len(m.SnoozeSeconds) {
			words = append(words, T(m.Language, "textCommand.snooze",
				Args{"duration": commandDuration(m.Language, m.SnoozeSeconds[b.Argument])}))
		}
		snooze = true
	}
	if len(words) == 0 {
		return ""
	}
	key := "bridge.commands"
	if mentionsOnly {
		key = "bridge.commandsMentioning"
	}
	return T(m.Language, key, Args{"commands": strings.Join(words, " · ")})
}

// CommandDuration is a Snooze duration in lang as a Text command writes it (C-22.FR-14), as the commands line of a
// Root message shows it: the answer to a Snooze for a duration the Route does not have names the Route's this way.
func CommandDuration(lang string, seconds int64) string { return commandDuration(lang, seconds) }

// commandDuration is a Snooze duration as a Text command writes it (C-22.FR-14): days above a day, then hours, or
// minutes rounded up — "1h", "24h", "2d", "30m"; "1ч" in Russian.
func commandDuration(lang string, seconds int64) string {
	switch {
	case seconds > 86400 && seconds%86400 == 0:
		return T(lang, "textCommand.days", Args{"count": strconv.FormatInt(seconds/86400, 10)})
	case seconds >= 3600 && seconds%3600 == 0:
		return T(lang, "textCommand.hours", Args{"count": strconv.FormatInt(seconds/3600, 10)})
	}
	return T(lang, "textCommand.minutes", Args{"count": strconv.FormatInt((seconds+59)/60, 10)})
}

// The languages of messages (route.language); English serves any other.
const (
	LanguageEnglish = "en"
	LanguageRussian = "ru"
)

// Languages are the languages built-in texts exist in.
var Languages = []string{LanguageEnglish, LanguageRussian}

//go:embed texts/*.json
var textFiles embed.FS

// texts are the built-in texts by language and key.
var texts = loadTexts()

func loadTexts() map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, lang := range Languages {
		b, err := textFiles.ReadFile("texts/" + lang + ".json")
		if err != nil {
			panic(fmt.Sprintf("messages: read the %s texts: %v", lang, err))
		}
		m := map[string]string{}
		if err := json.Unmarshal(b, &m); err != nil {
			panic(fmt.Sprintf("messages: parse the %s texts: %v", lang, err))
		}
		out[lang] = m
	}
	return out
}

// Args are the values of the placeholders of a text, `{name}`.
type Args map[string]string

// language is lang when built-in texts exist in it, English otherwise.
func language(lang string) string {
	if _, ok := texts[lang]; ok {
		return lang
	}
	return LanguageEnglish
}

// T is the built-in text key in lang with its placeholders filled; a key missing in lang falls back to English, and
// one missing in English is the key itself.
func T(lang, key string, args Args) string {
	s, ok := texts[language(lang)][key]
	if !ok {
		if s, ok = texts[LanguageEnglish][key]; !ok {
			s = key
		}
	}
	// One pass, so that a value that holds a placeholder is never filled in turn.
	pairs := make([]string, 0, len(args))
	for name, v := range args {
		pairs = append(pairs, "{"+name+"}", v)
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// N is the plural form of the text key for count in lang — key_one, key_few, key_many or key_other by the language's
// rules — with {count} and the other placeholders filled.
func N(lang, key string, count int64, args Args) string {
	lang = language(lang)
	full := Args{"count": strconv.FormatInt(count, 10)}
	for k, v := range args {
		full[k] = v
	}
	for _, form := range []string{key + "_" + pluralForm(lang, count), key + "_other"} {
		if _, ok := texts[lang][form]; ok {
			return T(lang, form, full)
		}
	}
	return T(lang, key, full)
}

// pluralForm is the CLDR plural category of an integer count: one and other in English; one, few and many in
// Russian.
func pluralForm(lang string, n int64) string {
	if n < 0 {
		n = -n
	}
	if lang == LanguageRussian {
		switch mod10, mod100 := n%10, n%100; {
		case mod10 == 1 && mod100 != 11:
			return "one"
		case mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14):
			return "few"
		default:
			return "many"
		}
	}
	if n == 1 {
		return "one"
	}
	return "other"
}

// Times in messages are absolute in organization.time_zone (C-12.FR-3): the full form for the start and the footer,
// HH:MM inside notes.
const (
	fullTime = "2006-01-02 15:04 MST"
	noteTime = "15:04"
)

// location is the time zone name, UTC when it is empty or unknown.
func location(name string) *time.Location {
	if loc, err := time.LoadLocation(name); err == nil && name != "" {
		return loc
	}
	return time.UTC
}

// FullTime is t in the time zone tz as messages show a start time: 2026-10-04 14:05 UTC.
func FullTime(t time.Time, tz string) string {
	return t.In(location(tz)).Format(fullTime)
}

// NoteTime is t in the time zone tz as notes show it: 14:05.
func NoteTime(t time.Time, tz string) string {
	return t.In(location(tz)).Format(noteTime)
}

// Duration is a Snooze duration as a button shows it: hours up to a day, then days; minutes or seconds below an
// hour.
func Duration(lang string, seconds int64) string {
	switch {
	case seconds > 86400 && seconds%86400 == 0:
		return T(lang, "duration.days", Args{"count": strconv.FormatInt(seconds/86400, 10)})
	case seconds >= 3600 && seconds%3600 == 0:
		return T(lang, "duration.hours", Args{"count": strconv.FormatInt(seconds/3600, 10)})
	case seconds >= 60 && seconds%60 == 0:
		return T(lang, "duration.minutes", Args{"count": strconv.FormatInt(seconds/60, 10)})
	}
	return T(lang, "duration.seconds", Args{"count": strconv.FormatInt(seconds, 10)})
}

// The template kinds of the metrics and of the template error state (C-12.FR-13).
const (
	TemplateRootMessage      = "root_message"
	TemplateLine             = "line"
	TemplateAckTimeoutNotice = "ack_timeout_notice"
	TemplateLinkRule         = "link_rule"
	TemplateWebhookRequest   = "webhook_request"
)

// TemplateKinds is the closed set of the label template.
var TemplateKinds = []string{TemplateRootMessage, TemplateLine, TemplateAckTimeoutNotice, TemplateLinkRule,
	TemplateWebhookRequest}

// sandboxError is err as a template error, for the code and position of a failure.
func sandboxError(err error) *templates.Error {
	if e, ok := err.(*templates.Error); ok { //nolint:errorlint // the sandbox returns *Error itself, never wrapped
		return e
	}
	return &templates.Error{Code: templates.CodeSyntax, Detail: err.Error()}
}
