// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package mattermost

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/links"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

// mentionPattern is a Mention that notifies: `@` and a name, as Mattermost finds them in a message and an attachment.
var mentionPattern = regexp.MustCompile(`(?i)(?:^|[^a-z0-9._-])@[a-z0-9._-]+`)

const (
	groupURL = "http://localhost:8080/alert-groups/AG0000000000A1"
	callback = "http://localhost:8081/api/v1/callbacks/mattermost/CN0000000000C1"
)

func testLook() look {
	return look{markup: messages.MarkupMarkdown, space: "mattermost:3", callback: callback,
		secret: func(action, keyID string) string { return "secret-" + action + "-" + keyID },
		footer: "Muster v1.2.3", icon: "http://localhost:8080/muster-mark-256.png", limit: LengthLimit}
}

// rootMessage is a Root message in the compact layout as the renderer gives it, in a status, with a key label whose
// value tries to mention the channel and write HTML, on a Route with three Snooze durations.
func rootMessage(status string) messages.Message {
	return rootMessageOf(status, 3)
}

// rootMessageOf is rootMessage on a Route with the given number of Snooze durations, at most three.
func rootMessageOf(status string, durations int) messages.Message {
	m := messages.Message{Kind: messages.KindRoot, Language: "en", TimeZone: "UTC", Colour: status,
		Heading:    &messages.Heading{Number: 1, Title: "DiskFull", URL: groupURL},
		StatusWord: messages.T("en", "status."+status, nil),
		Fields: []messages.Label{{Name: "Severity", Value: "warning"}, {Name: "Route", Value: "Infra_*"},
			{Name: "Teams", Value: "payments"}, {Name: "Started", Value: "2026-10-08 12:00 UTC"}},
		Summary:     "Disk *almost* full",
		Description: "The disk of a is nearly full.",
		KeyLabels: []messages.KeyLabel{{Name: "cluster", Value: "a"},
			{Name: "note", Value: messages.Value("@channel <b>x</b>")}, {Name: "namespace", Count: 2}},
		AlertsLine: &messages.AlertsLine{Label: "pod", Values: []messages.AlertValue{{Value: "i1"},
			{Value: "i2", Resolved: true}}, Total: 2},
		Links: []messages.Link{{Text: "Open in Muster", URL: groupURL},
			{Text: "Runbook", URL: "https://runbooks.example.org/disk"}},
		Notices: []string{"Reopened 2 times"},
		Footer:  "Acknowledged by Bob Smith", Footers: map[string]string{"mattermost:3": "Acknowledged by bob"}}
	for _, b := range buttons.ForStatus(status, durations) {
		label := map[string]string{buttons.CommandAcknowledge: "Ack", buttons.CommandUnacknowledge: "Unack",
			buttons.CommandResolve: "Resolve", buttons.CommandUnsnooze: "Unsnooze"}[b.Command]
		if b.Command == buttons.CommandSnooze {
			label = messages.PresetLabel("en", b.Argument, "09:00", "monday")
		}
		if b.Command == buttons.CommandSnooze && !buttons.IsPreset(b.Argument) {
			label = fmt.Sprintf("Snooze %d h", []int{1, 4, 24}[b.Argument])
		}
		m.Buttons = append(m.Buttons, messages.Button{Command: b.Command, Argument: b.Argument, Label: label,
			ActionID: "act-" + b.Command + fmt.Sprint(b.Argument), KeyID: "k-0011223344556677"})
	}
	return m
}

// TestRootPost is C-13.FR-3, C-29.FR-4, C-29.AC-1 and C-13.AC-13: an empty message; one attachment coloured by status,
// titled #N, the title and the status as a word linked to the Alert Group page, with the four fields as its short
// `fields`, whose text holds the summary, the description, the key labels, the Alerts line, the notices, the footer of
// the Destination's identity space and the links starting with "Open in Muster" as its last line, and no Mentions line
// on a Quiet post; the footer "Muster v<version>" with the mark; and the buttons with stable ids calling the
// Connection's callback, the Snooze presets after the durations (C-10.FR-18, C-10.AC-23).
func TestRootPost(t *testing.T) {
	p := rootPost(rootMessage(messages.ColourFiring), testLook(), nil)
	if p.Message != "" || p.Props == nil || len(p.Props.Attachments) != 1 {
		t.Fatalf("post = %+v", p)
	}
	if raw, err := json.Marshal(p); err != nil || !strings.Contains(string(raw), `"message":""`) {
		t.Errorf("the empty message is not sent: %s %v", raw, err)
	}
	a := p.Props.Attachments[0]
	if a.Color != "#d32f2f" || a.Title != "#1 DiskFull — Firing" || a.TitleLink != groupURL ||
		a.Footer != "Muster v1.2.3" || a.FooterIcon != "http://localhost:8080/muster-mark-256.png" ||
		a.Fallback != "🔴 #1 DiskFull" {
		t.Errorf("attachment = %+v", a)
	}
	if !slices.Equal(a.Fields, []field{{Title: "Severity", Value: "warning", Short: true},
		{Title: "Route", Value: "Infra\\_\\*", Short: true}, {Title: "Teams", Value: "payments", Short: true},
		{Title: "Started", Value: "2026-10-08 12:00 UTC", Short: true}}) {
		t.Errorf("fields = %+v", a.Fields)
	}
	lines := strings.Split(a.Text, "\n")
	want := []string{
		"Disk \\*almost\\* full",
		"The disk of a is nearly full.",
		"cluster=a · note=@\u200bchannel \\<b\\>x\\</b\\> · namespace: 2 values",
		"pod: i1, ~~i2~~",
		"Reopened 2 times",
		"Acknowledged by bob",
		"[Open in Muster](" + groupURL + ") · [Runbook](https://runbooks.example.org/disk)",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("text =\n%s\nwant\n%s", a.Text, strings.Join(want, "\n"))
	}
	ids := make([]string, len(a.Actions))
	for i, ac := range a.Actions {
		ids[i] = ac.ID
		if ac.Type != "button" || ac.Integration.URL != callback || ac.Integration.Context.KeyID != "k-0011223344556677" ||
			!strings.HasPrefix(ac.Integration.Context.Action, "act-") {
			t.Errorf("action %d = %+v", i, ac)
		}
	}
	names := make([]string, len(a.Actions))
	for i, ac := range a.Actions {
		names[i] = ac.Name
	}
	if !slices.Equal(ids, []string{"ack", "resolve", "snooze0", "snooze1", "snooze2", "snoozetomorrow", "snoozeweek"}) ||
		!slices.Equal(names, []string{"Ack", "Resolve", "Snooze 1 h", "Snooze 4 h", "Snooze 24 h",
			"Until tomorrow 09:00", "Until Monday 09:00"}) {
		t.Errorf("actions = %+v", a.Actions)
	}
	for _, ac := range a.Actions {
		if !regexp.MustCompile(`^[a-z]+[0-9]*$`).MatchString(ac.ID) {
			t.Errorf("the action id %q is not letters with an index", ac.ID)
		}
	}
}

// TestRootPostStatuses gives each status its colour and buttons, with an empty message, the Snooze presets after the
// durations of an acknowledged one and none on a snoozed one; a resolved Root message has none, and a Route without
// Snooze durations offers neither Snooze nor the presets.
func TestRootPostStatuses(t *testing.T) {
	cases := []struct {
		status, colour, emoji string
		ids                   []string
	}{
		{messages.ColourAcknowledged, "#f57c00", "🟠", []string{"unack", "resolve", "snooze0", "snooze1", "snooze2",
			"snoozetomorrow", "snoozeweek"}},
		{messages.ColourSnoozed, "#9e9e9e", "⚪", []string{"ack", "unsnooze", "resolve"}},
		{messages.ColourResolved, "#388e3c", "🟢", []string{}},
	}
	for _, c := range cases {
		p := rootPost(rootMessage(c.status), testLook(), nil)
		a := p.Props.Attachments[0]
		ids := []string{}
		for _, ac := range a.Actions {
			ids = append(ids, ac.ID)
		}
		if p.Message != "" || !strings.HasPrefix(a.Title, "#1 DiskFull — ") || a.Color != c.colour ||
			!slices.Equal(ids, c.ids) ||
			a.Fallback != c.emoji+" #1 DiskFull" {
			t.Errorf("%s: %q %q %q %s %v", c.status, p.Message, a.Title, a.Fallback, a.Color, ids)
		}
	}
	for status, want := range map[string][]string{messages.ColourFiring: {"ack", "resolve"},
		messages.ColourAcknowledged: {"unack", "resolve"}} {
		ids := []string{}
		for _, ac := range rootPost(rootMessageOf(status, 0), testLook(), nil).Props.Attachments[0].Actions {
			ids = append(ids, ac.ID)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("%s without durations: %v", status, ids)
		}
	}
	m := rootMessage(messages.ColourFiring)
	m.Colour = "unknown"
	if p := rootPost(m, testLook(), nil); p.Message != "" || p.Props.Attachments[0].Color != "" ||
		p.Props.Attachments[0].Title != "#1 DiskFull — Firing" || p.Props.Attachments[0].Fallback != "#1 DiskFull" {
		t.Errorf("an unknown colour = %+v", p)
	}
	m.Buttons = []messages.Button{{Command: buttons.CommandStillOnIt, Label: "Still on it"}}
	if p := rootPost(m, testLook(), nil); p.Props.Attachments[0].Actions[0].ID != "stillonit" {
		t.Errorf("still on it = %+v", p.Props.Attachments[0].Actions)
	}
}

// TestRootPostMentions is C-13.FR-3, C-13.FR-8, F-056, F-113 and F-115: the Mentions of a Loud post are the first
// line of the attachment's text, under its title, and nowhere else, not in its fallback; the message stays empty. An
// edit, laid out without Mentions, has no Mentions line and the same fallback. A title that tries to mention the
// channel is neutral in the fallback.
func TestRootPostMentions(t *testing.T) {
	p := rootPost(rootMessage(messages.ColourFiring), testLook(), []string{"@channel", "@bob"})
	a := p.Props.Attachments[0]
	line, rest, _ := strings.Cut(a.Text, "\n")
	if p.Message != "" || line != "@channel @bob" || mentionPattern.MatchString(rest) ||
		a.Title != "#1 DiskFull — Firing" ||
		rest != rootPost(rootMessage(messages.ColourFiring), testLook(), nil).Props.Attachments[0].Text ||
		a.Fallback != "🔴 #1 DiskFull" {
		t.Errorf("post = %q, %q, %q", p.Message, a.Text, a.Fallback)
	}
	edit := rootPost(rootMessage(messages.ColourAcknowledged), testLook(), nil)
	if edit.Message != "" || mentionPattern.MatchString(edit.Props.Attachments[0].Text) ||
		!strings.HasPrefix(edit.Props.Attachments[0].Text, "Disk \\*almost\\* full\n") ||
		edit.Props.Attachments[0].Fallback != "🟠 #1 DiskFull" {
		t.Errorf("edit = %q, %q", edit.Message, edit.Props.Attachments[0].Text)
	}
	m := rootMessage(messages.ColourFiring)
	m.Heading.Title = messages.Value("@channel " + templates.MentionToken(templates.Token{Name: "here"}) + " down")
	if f := rootPost(m, testLook(), nil).Props.Attachments[0].Fallback; f != "🔴 #1 @\u200bchannel here down" ||
		mentionPattern.MatchString(f) {
		t.Errorf("fallback = %q", f)
	}
}

// TestMentionText renders the targets of a Loud post in Mattermost's syntax: everyone with its word, groups, users by
// the username of their Account link, otherwise by their display name, which mentions nobody; duplicates go.
func TestMentionText(t *testing.T) {
	got := mentionText([]mentions.Target{
		{Kind: mentions.TargetEveryone, Everyone: mentions.EveryoneChannel},
		{Kind: mentions.TargetEveryone, Everyone: mentions.EveryoneNone},
		{Kind: mentions.TargetEveryone, Everyone: mentions.EveryoneHere},
		{Kind: mentions.TargetGroup, Group: "oncall"},
		{Kind: mentions.TargetGroup, Group: "bad group"},
		{Kind: mentions.TargetUser, User: &mentions.User{Username: "bob", Name: "Bob"}},
		{Kind: mentions.TargetUser, User: &mentions.User{Username: "bob", Name: "Bob"}},
		{Kind: mentions.TargetUser, User: &mentions.User{Name: "Alice @all *A*"}},
		{Kind: mentions.TargetUser},
	}, []templates.Token{{Name: templates.MentionChannel}, {Name: templates.MentionAll},
		{Name: templates.MentionGroup, Group: "oncall"}, {Name: templates.MentionGroup, Group: "dba"},
		{Name: templates.MentionGroup, Group: "bad group"}, {Name: templates.MentionOwner}}, messages.MarkupMarkdown)
	if want := []string{"@channel", "@here", "@oncall", "@bob", "Alice @\u200ball \\*A\\*", "@all",
		"@dba"}; !slices.Equal(got, want) {
		t.Errorf("mentions = %q, want %q", got, want)
	}
	if got := mentionText(nil, nil, messages.MarkupMarkdown); len(got) != 0 {
		t.Errorf("no targets = %q", got)
	}
}

// TestTokens writes the trusted Mention tokens of template output as text that notifies nobody, in the attachment of
// a Loud Root message, under its Mentions line, as of a Quiet one; neutral text shows no token; the tokens of the
// template output are the body's and those of the Alert lines a line template wrote.
func TestTokens(t *testing.T) {
	tok := func(name, group string) string {
		return templates.MentionToken(templates.Token{Name: name, Group: group})
	}
	m := rootMessage(messages.ColourFiring)
	m.Body = &messages.Body{Text: "page " + tok("channel", "") + " " + tok("group", "oncall") + " " +
		tok("group", "bad group") + " " + tok("owner", "") + "\n", Markup: messages.MarkupMarkdown}
	m.Alerts = &messages.AlertList{Lines: []messages.AlertLine{
		{Text: "line " + tok("here", ""), Markup: messages.MarkupMarkdown},
		{Text: "neutral " + tok("all", "")},
	}}
	line, text, _ := strings.Cut(rootPost(m, testLook(), []string{"@channel"}).Props.Attachments[0].Text, "\n")
	if line != "@channel" {
		t.Errorf("the Mentions line = %q", line)
	}
	for _, want := range []string{"page @\u200bchannel @\u200boncall  @\u200bowner", "- line @\u200bhere",
		"- neutral all"} {
		if !strings.Contains(text, want) {
			t.Errorf("text has no %q:\n%s", want, text)
		}
	}
	if strings.ContainsFunc(text, func(r rune) bool { return r >= '\uE000' && r <= '\uE002' }) ||
		mentionPattern.MatchString(text) {
		t.Errorf("a token survived or notifies: %q", text)
	}
	if got := templateTokens(m); !slices.Equal(got, []templates.Token{{Name: "channel"},
		{Name: "group", Group: "oncall"}, {Name: "group", Group: "bad group"}, {Name: "owner"}, {Name: "here"}}) {
		t.Errorf("tokens = %+v", got)
	}
	if got := templateTokens(rootMessage(messages.ColourFiring)); len(got) != 0 {
		t.Errorf("tokens without template output = %+v", got)
	}
	storm := messages.Message{Kind: messages.KindStorm, Colour: messages.ColourStorm,
		Body: &messages.Body{Text: "storm " + tok("all", ""), Markup: messages.MarkupMarkdown}}
	if p := rootPost(storm, testLook(), nil); p.Message != "" || p.Props.Attachments[0].Text != "storm @\u200ball" {
		t.Errorf("a Storm summary = %+v", p)
	}
}

// TestLengthLimit is C-12.FR-11 with F-057: a Loud Root message of 600 Alerts keeps its attachment text, its Mentions
// line included, within 16,383 characters, its Alerts cut to the distinct values with "+N more", and the Mentions, the
// link to Muster and the footer stay; its message is empty.
func TestLengthLimit(t *testing.T) {
	m := rootMessage(messages.ColourFiring)
	line := &messages.AlertsLine{Label: "pod", Total: 600}
	for i := range messages.CompactAlertsListed {
		line.Values = append(line.Values, messages.AlertValue{Value: fmt.Sprintf("pod-%03d", i)})
	}
	m.AlertsLine = line
	m.Description = strings.Repeat("d", 4*messages.ValueCap)
	m.Summary = strings.Repeat("s", messages.ValueCap)
	m.Heading.Title = strings.Repeat("T", messages.ValueCap)
	p := rootPost(m, testLook(), []string{"@channel"})
	text := p.Props.Attachments[0].Text
	if n := utf8.RuneCountInString(text); n > LengthLimit {
		t.Errorf("the text has %d characters", n)
	}
	if p.Message != "" || !strings.HasPrefix(text, "@channel\n") {
		t.Errorf("message %q, text %.40q…", p.Message, text)
	}
	for _, want := range []string{"\npod: pod-000, pod-001, pod-002, pod-003, pod-004 …and 595 more\n",
		"\n" + strings.Repeat("s", messages.ValueCap) + "\n", "\nAcknowledged by bob\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the text has no %q", want)
		}
	}
	if strings.Contains(text, "ddd") || !strings.HasSuffix(text, "\n[Open in Muster]("+groupURL+") · [Runbook](https://runbooks.example.org/disk)") {
		t.Errorf("text = %s", text)
	}
}

// TestTextCut cuts a text that shortening could not bring within the limit in its middle, keeping the Mentions line,
// the links, the notices and the footer; a Mentions line too long for that loses whole Mentions from its end, never
// part of an `@name`; a tail longer than the limit is cut at its end.
func TestTextCut(t *testing.T) {
	l := testLook()
	l.limit = 160
	m := rootMessage(messages.ColourFiring)
	m.Summary = strings.Repeat("s", 300)
	got := text(m, l, nil)
	tail := "Reopened 2 times\nAcknowledged by bob\n[Open in Muster](" + groupURL + ") · [Runbook](https://runbooks.example.org/disk)"
	if n := utf8.RuneCountInString(got); n > l.limit || !strings.HasSuffix(got, "…\n"+tail) {
		t.Errorf("text (%d) = %q", n, got)
	}
	l.limit = 200
	got = text(m, l, []string{"@channel", "@bob"})
	if n := utf8.RuneCountInString(got); n != l.limit || !strings.HasPrefix(got, "@channel @bob\n") ||
		!strings.HasSuffix(got, "…\n"+tail) {
		t.Errorf("text with mentions (%d) = %q", n, got)
	}
	var many []string
	for i := range 30 {
		many = append(many, fmt.Sprintf("@user%02d", i))
	}
	got = text(m, l, many)
	line, _, _ := strings.Cut(got, "\n")
	words := strings.Fields(line)
	if n := utf8.RuneCountInString(got); n > l.limit || len(words) == 0 || len(words) == len(many) ||
		!slices.Equal(words, many[:len(words)]) || !strings.HasSuffix(got, "\n"+tail) {
		t.Errorf("a long Mentions line (%d) = %q", n, got)
	}
	for _, c := range []struct {
		in   []string
		n    int
		want string
	}{
		{[]string{"@channel", "@alice"}, 15, "@channel @alice"},
		{[]string{"@channel", "@alice"}, 14, "@channel"},
		{[]string{"@channel", "@alice"}, 8, "@channel"},
		{[]string{"@channel", "@alice"}, 7, ""},
		{[]string{"@channel", "Alice Smith", "@bob"}, 20, "@channel Alice Smith"},
		{[]string{"@channel", "Alice Smith", "@bob"}, 18, "@channel"},
		{[]string{"@channel"}, -1, ""},
		{nil, 10, ""},
	} {
		if got := fitMentions(c.in, c.n); got != c.want {
			t.Errorf("fitMentions(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
	l.limit = 40
	if got := text(m, l, nil); utf8.RuneCountInString(got) != 40 || !strings.HasPrefix(got, "Reopened 2 times\n") ||
		!strings.HasSuffix(got, "…") {
		t.Errorf("a long tail = %q", got)
	}
	if got := cutMiddle("abcdef", "", 4); got != "abc…" {
		t.Errorf("no tail = %q", got)
	}
	if got := cutEnd("abc", 3); got != "abc" {
		t.Errorf("a short text = %q", got)
	}
}

// TestFooterMention is C-12.FR-12: the footer names the Owner, who snoozed and who resolved by `@username` where they
// have an Account link for the Connection — in an edit, which has no Mentions line, and in a new post alike, and when
// the text is cut in its middle — and by their display name, escaped, without a link or with a username Mattermost
// would not read, so that nothing but the link's username becomes a Mention.
func TestFooterMention(t *testing.T) {
	token := templates.MentionToken(templates.Token{Name: messages.FooterUserToken})
	for _, sentence := range []string{"Acknowledged by %s", "Snoozed by %s until 2026-10-08 14:00 UTC",
		"Resolved by %s"} {
		m := rootMessage(messages.ColourAcknowledged)
		m.Footer = fmt.Sprintf(sentence, "Bob_Smith")
		m.Footers = map[string]string{"mattermost:3": fmt.Sprintf(sentence, token),
			"mattermost:4": fmt.Sprintf(sentence, token)}
		m.FooterUsers = map[string]messages.FooterUser{"mattermost:3": {Name: "Bob_Smith", Username: "bob.s"},
			"mattermost:4": {Name: "Bob_Smith", Username: "bob <@here>"}}
		for _, mentioned := range [][]string{nil, {"@channel"}} {
			lines := strings.Split(rootPost(m, testLook(), mentioned).Props.Attachments[0].Text, "\n")
			if got := lines[len(lines)-2]; got != fmt.Sprintf(sentence, "@bob.s") {
				t.Errorf("footer %q with mentions %q", got, mentioned)
			}
		}
		l := testLook()
		l.limit = 240
		long := m
		long.Summary = strings.Repeat("s", 300)
		if got := text(long, l, nil); utf8.RuneCountInString(got) > l.limit ||
			!strings.HasSuffix(got, "\n"+fmt.Sprintf(sentence, "@bob.s")+"\n[Open in Muster]("+groupURL+") · [Runbook](https://runbooks.example.org/disk)") {
			t.Errorf("a cut text = %q", got)
		}
		for _, space := range []string{"mattermost:4", "mattermost:5"} {
			l := testLook()
			l.space = space
			lines := strings.Split(rootPost(m, l, nil).Props.Attachments[0].Text, "\n")
			if got := lines[len(lines)-2]; got != fmt.Sprintf(sentence, `Bob\_Smith`) {
				t.Errorf("footer in %s = %q", space, got)
			}
		}
	}
}

// TestStormPost lays out a Storm summary, which has no heading, like a Root message: an empty message and one
// attachment of the Storm colour, without a title, footer or buttons, whose text is the Mentions of a Loud post, then
// its lines and the link, and whose fallback is its first line without Mentions; its Quiet edits have no Mentions line.
func TestStormPost(t *testing.T) {
	m := messages.Message{Kind: messages.KindStorm, Language: "en", Colour: messages.ColourStorm,
		Lines:   []string{"⛈ Storm on db_*: 12 Alert Groups"},
		Links:   []messages.Link{{Text: "Open in Muster", URL: "http://localhost:8080/alert-groups?route=RT1"}},
		Buttons: []messages.Button{}}
	body := "⛈ Storm on db\\_\\*: 12 Alert Groups\n[Open in Muster](http://localhost:8080/alert-groups?route=RT1)"
	for mentions, want := range map[string]string{"@channel": "@channel\n" + body, "": body} {
		p := rootPost(m, testLook(), strings.Fields(mentions))
		if p.Message != "" || p.Props == nil || len(p.Props.Attachments) != 1 {
			t.Fatalf("storm = %+v", p)
		}
		if a := p.Props.Attachments[0]; a.Text != want || a.Color != "#6a1b9a" || a.Title != "" ||
			a.TitleLink != "" || a.Footer != "" || len(a.Actions) != 0 ||
			a.Fallback != "⛈ Storm on db_*: 12 Alert Groups" {
			t.Errorf("storm with %q = %+v", mentions, a)
		}
	}
	if raw, err := json.Marshal(rootPost(m, testLook(), nil)); err != nil ||
		!strings.HasPrefix(string(raw), `{"message":"","props":{"attachments":[{"fallback":"⛈ Storm on db_*: 12 Alert `+
			`Groups","color":"#6a1b9a","text":"`) ||
		strings.Contains(string(raw), `"actions"`) {
		t.Errorf("storm JSON = %s %v", raw, err)
	}
}

// TestReplyPost lays out a Thread reply: the Mentions of a Loud one first, then its text. A Reminder, which has
// buttons, keeps the Owner's Mention in its message and has its text and the buttons "Still on it" and "Unack", with
// the same integration URL and context as on Root messages, in one attachment (C-13.FR-4).
func TestReplyPost(t *testing.T) {
	m := messages.Message{Kind: messages.KindReply, Language: "en", Colour: messages.ColourFiring,
		Lines: []string{"New alerts (1):", "• pod: i_2"}, Buttons: []messages.Button{}}
	if p := replyPost(m, testLook(), nil); p.Message != "New alerts (1):\n• pod: i\\_2" || p.Props != nil {
		t.Errorf("quiet reply = %+v", p)
	}
	if p := replyPost(m, testLook(), []string{"@channel"}); !strings.HasPrefix(p.Message, "@channel\nNew alerts (1):") {
		t.Errorf("loud reply = %q", p.Message)
	}
	// A Page writes its Mentions in its Lead (C-32.FR-9), and without Mentions no Lead.
	page := messages.PageMessage("en", "Infrastructure", "UTC", messages.ColourFiring, messages.PageInput{Step: 1,
		Mentioned: true, Source: messages.PageSourceRoute, OnCallTeam: "devops", Schedule: "Main", Importance: "normal"})
	if p := replyPost(page, testLook(), []string{"@ivan"}); p.Message != "Step 1: @ivan, you are needed\n"+
		"Chain of the Route Infrastructure · On-call of devops Main · normal" {
		t.Errorf("page = %q", p.Message)
	}
	if p := replyPost(page, testLook(), nil); p.Message != "Chain of the Route Infrastructure · On-call of devops Main · normal" {
		t.Errorf("page without mentions = %q", p.Message)
	}
	m = messages.Message{Kind: messages.KindReply, Language: "en", Colour: messages.ColourAcknowledged,
		Lines: []string{"Reminder: bob_1, are you still on it?"},
		Buttons: []messages.Button{{Command: buttons.CommandStillOnIt, Label: "Still on it", ActionID: "x", KeyID: "k"},
			{Command: buttons.CommandUnacknowledge, Label: "Unack", ActionID: "y", KeyID: "k"}}}
	l := testLook()
	p := replyPost(m, l, []string{"@bob"})
	if p.Message != "@bob" || p.Props == nil || len(p.Props.Attachments) != 1 {
		t.Fatalf("reminder = %+v", p)
	}
	att := p.Props.Attachments[0]
	if att.Text != "Reminder: bob\\_1, are you still on it?" || att.Color != "#f57c00" || len(att.Actions) != 2 {
		t.Errorf("reminder attachment = %+v", att)
	}
	for i, want := range []action{
		{ID: "stillonit", Name: "Still on it", Type: "button", Style: "primary",
			Integration: integration{URL: l.callback, Context: actionContext{Action: "x", KeyID: "k",
				Secret: "secret-x-k"}}},
		{ID: "unack", Name: "Unack", Type: "button",
			Integration: integration{URL: l.callback, Context: actionContext{Action: "y", KeyID: "k",
				Secret: "secret-y-k"}}},
	} {
		if att.Actions[i] != want {
			t.Errorf("action %d = %+v", i, att.Actions[i])
		}
	}
	if p := replyPost(m, l, nil); p.Message != "" || len(p.Props.Attachments) != 1 {
		t.Errorf("quiet reminder = %+v", p)
	}
}

// sentStyles are the actions of the one attachment of p as its JSON sends them: each id with its style, "-" for an
// action without a style field.
func sentStyles(t *testing.T, p post) string {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var sent struct {
		Props struct {
			Attachments []struct {
				Actions []map[string]any `json:"actions"`
			} `json:"attachments"`
		} `json:"props"`
	}
	if err := json.Unmarshal(raw, &sent); err != nil || len(sent.Props.Attachments) != 1 {
		t.Fatalf("post %s: %v", raw, err)
	}
	var out []string
	for _, a := range sent.Props.Attachments[0].Actions {
		style, ok := a["style"]
		if !ok {
			style = "-"
		}
		out = append(out, fmt.Sprintf("%v:%v", a["id"], style))
	}
	return strings.Join(out, " ")
}

// TestActionStyles is D329 with F-068: "ack" and "stillonit" are sent with the style primary and "resolve" with
// success, while "unack", "unsnooze", every "snooze<N>" and the Snooze presets have no style field, on a firing, an
// acknowledged and a snoozed Root message and on a Reminder; a button of any other Command has no style either.
func TestActionStyles(t *testing.T) {
	reminder := messages.Message{Kind: messages.KindReply, Language: "en", Colour: messages.ColourAcknowledged,
		Lines: []string{"Reminder: bob, are you still on it?"},
		Buttons: []messages.Button{{Command: buttons.CommandStillOnIt, Label: "Still on it", ActionID: "x", KeyID: "k"},
			{Command: buttons.CommandUnacknowledge, Label: "Unack", ActionID: "y", KeyID: "k"}}}
	for _, c := range []struct {
		name string
		p    post
		want string
	}{
		{"firing", rootPost(rootMessage(messages.ColourFiring), testLook(), nil),
			"ack:primary resolve:success snooze0:- snooze1:- snooze2:- snoozetomorrow:- snoozeweek:-"},
		{"acknowledged", rootPost(rootMessage(messages.ColourAcknowledged), testLook(), nil),
			"unack:- resolve:success snooze0:- snooze1:- snooze2:- snoozetomorrow:- snoozeweek:-"},
		{"snoozed", rootPost(rootMessage(messages.ColourSnoozed), testLook(), nil),
			"ack:primary unsnooze:- resolve:success"},
		{"reminder", replyPost(reminder, testLook(), []string{"@bob"}), "stillonit:primary unack:-"},
	} {
		if got := sentStyles(t, c.p); got != c.want {
			t.Errorf("%s: actions %s, want %s", c.name, got, c.want)
		}
	}
	if a := actions([]messages.Button{{Command: "unresolve", Label: "x"}}, testLook()); a[0].Style != "" {
		t.Errorf("an unknown command has the style %q", a[0].Style)
	}
}

// layoutRoot is the Root message, rendered in Markdown, of a firing KubernetesContainerOOMKilled Alert Group of three
// Alerts of which two fire, with cluster prod and staging, a Reopen and a runbook, on a Route with layout.
func layoutRoot(t *testing.T, layout *messages.LayoutSettings) messages.Message {
	t.Helper()
	c := clock.NewManual(time.Date(2026, 10, 4, 3, 12, 0, 0, time.UTC))
	r := messages.New(messages.Config{OrgID: 1, PublicURL: "http://localhost:8080", Business: c, Real: c,
		Log: logging.New(io.Discard, logging.LevelInfo)})
	alert := func(pod, cluster string, firing bool) messages.SourceAlert {
		return messages.SourceAlert{Fingerprint: pod, Firing: firing, Labels: map[string]string{
			"alertname": "KubernetesContainerOOMKilled", "system": "kubernetes", "team": "payments",
			"namespace": "checkout", "cluster": cluster, "pod": pod, "severity": "warning"}}
	}
	src := &messages.Source{ID: 1, PublicID: "AG0000000000A1", Number: 1287, Title: "KubernetesContainerOOMKilled",
		Summary: "Container killed for memory", Description: "The container exceeded its limit.", Status: "firing",
		SeverityLevel: "warning", StartedAt: c.Now(), TimeZone: "UTC", Teams: []string{"payments"}, ReopenCount: 1,
		InstanceLabels: []string{"pod"}, TotalAlerts: 3, FiringCount: 2,
		Links: []links.Link{{Kind: links.KindRunbook, URL: "https://runbooks.example.org/oom"}},
		Route: messages.RouteRef{Name: "Infrastructure", Language: "en", Layout: layout,
			MessageLabels: []string{"system", "team", "namespace", "cluster"}},
		Alerts: []messages.SourceAlert{alert("api-1", "prod", true), alert("api-2", "staging", true),
			alert("worker-1", "prod", false)}}
	out := r.Root(src, messages.MarkupMarkdown)
	if out.Failure != nil {
		t.Fatalf("render %+v", out.Failure)
	}
	return out.Message
}

// acLayout is the layout of C-38.AC-2: the fields Severity, Started, "Firing / total" and the label cluster, the
// description hidden and the Alert list before the key labels.
func acLayout() *messages.LayoutSettings {
	l := messages.DefaultLayout(messages.CompactAlertsListed)
	l.Order = []string{messages.BlockFields, messages.BlockText, messages.BlockAlerts, messages.BlockLabels}
	l.Fields = []routing.LayoutField{{Field: routing.FieldSeverity}, {Field: routing.FieldStarted},
		{Field: routing.FieldFiringTotal}, {Field: routing.FieldLabel, Label: "cluster"}}
	l.ShowDescription = false
	return &l
}

// TestRootPostLayout is C-38.FR-6, C-38.AC-2 and C-38.AC-3 in Mattermost: under the layout of C-38.AC-2 the attachment
// has four short `fields` in its order with "2 / 3" and "2 values", and its text the summary, the Alert list above the
// key labels without cluster, the notices and the links, with no description; with the Fields block moved below the
// Text block the attachment still gives the same `fields`, which Mattermost draws under the text (F-148), and the same
// text; a layout that hides every movable block and the other links keeps the title with the status, the notices and
// "Open in Muster" with the buttons. Muster's default lays out as C-29.AC-1.
func TestRootPostLayout(t *testing.T) {
	link := "http://localhost:8080/alert-groups/AG0000000000A1"
	att := rootPost(layoutRoot(t, acLayout()), testLook(), nil).Props.Attachments[0]
	if !slices.Equal(att.Fields, []field{{Title: "Severity", Value: "warning", Short: true},
		{Title: "Started", Value: "2026-10-04 03:12 UTC", Short: true}, {Title: "Firing / total", Value: "2 / 3",
			Short: true}, {Title: "cluster", Value: "2 values", Short: true}}) {
		t.Errorf("fields %+v", att.Fields)
	}
	want := []string{"Container killed for memory", "pod: api-1, api-2, ~~worker-1~~",
		"system=kubernetes · team=payments · namespace=checkout", "🔁 Reopened ×1",
		"[Open in Muster](" + link + ") · [Runbook](https://runbooks.example.org/oom)"}
	if !slices.Equal(strings.Split(att.Text, "\n"), want) || att.Title != "#1287 KubernetesContainerOOMKilled — Firing" {
		t.Errorf("title %q, text\n%s", att.Title, att.Text)
	}
	moved := acLayout()
	moved.Order = []string{messages.BlockText, messages.BlockFields, messages.BlockAlerts, messages.BlockLabels}
	below := rootPost(layoutRoot(t, moved), testLook(), nil).Props.Attachments[0]
	if !slices.Equal(below.Fields, att.Fields) || below.Text != att.Text {
		t.Errorf("the fields below the text %+v\n%s", below.Fields, below.Text)
	}
	hidden := &messages.LayoutSettings{Order: []string{"alerts", "labels", "text", "fields"}, AlertsListed: 5}
	none := rootPost(layoutRoot(t, hidden), testLook(), nil).Props.Attachments[0]
	if none.Fields != nil || none.Text != "🔁 Reopened ×1\n[Open in Muster]("+link+")" || len(none.Actions) != 2 ||
		len(att.Actions) != 2 || none.Title != att.Title {
		t.Errorf("every block hidden %+v\n%s", none.Fields, none.Text)
	}
	def := rootPost(layoutRoot(t, nil), testLook(), nil).Props.Attachments[0]
	if len(def.Fields) != 4 || def.Fields[1].Title != "Route" || !strings.HasPrefix(def.Text,
		"Container killed for memory\nThe container exceeded its limit.\nsystem=kubernetes · team=payments · "+
			"namespace=checkout · cluster: 2 values\npod: api-1, api-2, ~~worker-1~~\n") {
		t.Errorf("the default %+v\n%s", def.Fields, def.Text)
	}
}

// TestRootPostLongFields is C-38.FR-2 within Mattermost's limits: ten label fields of values as long as a label value
// may be are the attachment's short `fields` whole, escaped, which F-057's limit on a post's message does not count,
// and the attachment's text keeps its summary and links within it.
func TestRootPostLongFields(t *testing.T) {
	m := layoutRoot(t, nil)
	m.Fields = nil
	for i := range 10 {
		m.Fields = append(m.Fields, messages.Label{Name: fmt.Sprintf("label%d", i),
			Value: messages.Value(strings.Repeat("*", 5000))})
	}
	p := rootPost(m, testLook(), nil)
	a := p.Props.Attachments[0]
	if len(a.Fields) != 10 || utf8.RuneCountInString(a.Text) > LengthLimit || p.Message != "" ||
		!strings.HasPrefix(a.Text, "Container killed for memory\n") || !strings.Contains(a.Text, "[Open in Muster](") {
		t.Fatalf("%d fields, text %d\n%.200s", len(a.Fields), utf8.RuneCountInString(a.Text), a.Text)
	}
	for i, f := range a.Fields {
		if f.Title != fmt.Sprintf("label%d", i) || !f.Short || !strings.HasPrefix(f.Value, `\*\*`) ||
			!strings.HasSuffix(f.Value, "…") {
			t.Errorf("field %d %.40s", i, f.Value)
		}
	}
}

// TestPlain lays out the same message without markup after the messenger rejected it (C-11.FR-8).
func TestPlain(t *testing.T) {
	l := testLook()
	l.markup = messages.MarkupPlain
	p := rootPost(rootMessage(messages.ColourFiring), l, nil)
	text := p.Props.Attachments[0].Text
	if !strings.Contains(text, "Open in Muster "+groupURL) || !strings.Contains(text, "note=@\u200bchannel <b>x</b>") {
		t.Errorf("plain text = %s", text)
	}
}
func TestMattermostProfilePayload(t *testing.T) {
	for _, n := range []int{16382, 16383, 16384} {
		m := messages.Message{Kind: messages.KindRoot, Language: "en", Blocks: []messages.ProfileBlock{
			{ID: "heading", Kind: "heading", Header: &messages.HeaderBlock{Text: "#142 Fire", URL: "https://example.org/142"}},
			{ID: "body", Kind: "custom_text", Text: strings.Repeat("水", n)},
		}}
		for _, test := range []bool{true, false} {
			wire := ProfilePayload("0.2.5", "https://example.org", "channel", test)(messages.ProfilePreview{Message: m})
			var p post
			budget := messages.MeasureProfile(messages.MarkupMarkdown, 0, wire)
			if json.Unmarshal(wire.Request, &p) != nil || p.ChannelID != "channel" || budget.Used != n || budget.Fits != (n <= LengthLimit) || strings.Contains(p.Props.Attachments[0].Title, messages.TestMark("en")) != test {
				t.Fatalf("post %+v", budget)
			}
		}
	}
}

func TestOldProfileBlocksRetry(t *testing.T) {
	// Older rows had the ordinary body and notices as well as the blocks
	// that supplied them. They have no private profile to project again.
	m := messages.Message{Kind: messages.KindRoot, Language: "en", TimeZone: "UTC", Colour: messages.ColourFiring, Heading: &messages.Heading{Title: "Disk", Number: 7, URL: groupURL},
		Body:    &messages.Body{Markup: messages.MarkupMarkdown, Text: "summary\n" + strings.Repeat("x", LengthLimit-20)},
		Notices: []string{"Unclaimed"}}
	m.Blocks = []messages.ProfileBlock{
		{ID: "h", Kind: "heading", Header: &messages.HeaderBlock{Text: "#7 Disk", URL: groupURL}},
		{ID: "d", Kind: "custom_text", Text: m.Body.Text},
		{ID: "s", Kind: "service", Service: &messages.ServiceBlock{Items: []messages.ProfileNotice{{Field: "unclaimed", Required: true, Text: "Unclaimed"}}}},
	}
	data, _ := json.Marshal(m)
	old, err := messages.ReadStoredMessage(data)
	if err != nil || old.HasProfile() {
		t.Fatalf("old value: %v", err)
	}
	at := time.Date(2026, 11, 5, 8, 0, 0, 0, time.UTC)
	old = messages.LateNote(old, at, at.Add(time.Hour))
	p, fail := new(Adapter).messagePost(old, delivery.Call{}, testLook(), "alerts", "")
	if fail != nil {
		t.Fatalf("retry: %+v", fail)
	}
	text := p.Props.Attachments[0].Text
	if utf8.RuneCountInString(text) > LengthLimit || !strings.Contains(text, "summary") || strings.Count(text, "Unclaimed") != 1 || strings.Count(text, messages.Escaper(messages.MarkupMarkdown)(old.Notices[1])) != 1 {
		t.Fatalf("retry length %d, text %.250s", utf8.RuneCountInString(text), text)
	}
}

func TestMattermostProfileTokenLimit(t *testing.T) {
	token := templates.MentionToken(templates.Token{Name: templates.MentionGroup, Group: "ops"})
	m := messages.Message{Kind: messages.KindRoot, Language: "en", Blocks: []messages.ProfileBlock{
		{ID: "h", Kind: "heading", Header: &messages.HeaderBlock{Text: "#7 Fire", URL: groupURL}},
		{ID: "rows", Kind: "alerts", Format: "d", Firing: 1, Rows: []messages.ProfileRow{{Line: strings.Repeat("x", 16378) + token}}},
	}}
	for _, test := range []bool{false, true} {
		payload := ProfilePayload("test", "https://muster.example.org", "alerts", test)(messages.ProfilePreview{Message: m})
		b := messages.MeasureProfile(messages.MarkupMarkdown, 0, payload)
		if b.Used != LengthLimit || !b.Fits || !strings.HasSuffix(payload.Body, "@\u200bops") || mentionPattern.MatchString(payload.Body) {
			t.Fatalf("token in Quiet post: %+v", b)
		}
	}
}

func TestMattermostProfileLongHandle(t *testing.T) {
	const space = "mattermost:3"
	m := messages.Message{Kind: messages.KindRoot, Language: "en", Footers: map[string]string{space: "Acknowledged by " + messages.FooterToken(0)},
		FooterUsers: map[string]messages.FooterUser{space: {Name: "Ada", Username: "longaccountname"}},
		Blocks: []messages.ProfileBlock{
			{ID: "h", Kind: "heading", Header: &messages.HeaderBlock{Text: "#7 Fire", URL: groupURL}},
			{ID: "text", Kind: "custom_text", Text: strings.Repeat("x", LengthLimit-len("Acknowledged by Ada")-1)},
			{ID: "s", Kind: "service", Service: &messages.ServiceBlock{Items: []messages.ProfileNotice{{Field: "owner", Text: "Acknowledged by Ada"}}}},
		}}
	payload := DeliveryProfilePayload("test", "https://muster.example.org", space)(messages.ProfilePreview{Message: m})
	if utf8.RuneCountInString(payload.Body) != LengthLimit || !strings.HasSuffix(payload.Body, "Acknowledged by Ada") {
		t.Fatal("a long handle displaced the display name")
	}
}

func TestMattermostProfileMinimumReply(t *testing.T) {
	m := messages.Message{Kind: messages.KindReply, Lead: &messages.Lead{Before: "Step *1*: ", After: ", go"},
		Blocks: []messages.ProfileBlock{{ID: "thread_event", Kind: "thread_event", Text: "Service down"}}}
	names := []string{"@alice", "Bob Smith", "@zoe"}
	l := testLook()
	const line = `Step \*1\*: @alice, go`
	want := line + "\nService down"
	l.limit = utf8.RuneCountInString(want)
	if p := minimumProfilePost(m, l, names); p.Message != want || p.Props != nil {
		t.Fatalf("Page with Lead: %+v", p)
	}
	m.Buttons = []messages.Button{{Command: buttons.CommandStillOnIt, Label: "Still on it"}}
	p := minimumProfilePost(m, l, names)
	a := p.Props.Attachments[0]
	if p.Message != `Step \*1\*: @alice Bob Smith, go` || a.Text != "Service down" || len(a.Actions) != 1 {
		t.Fatalf("separate attachment: %q %+v", p.Message, a)
	}
}
