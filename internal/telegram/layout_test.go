// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/mentions"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/routing"
	"github.com/muster-io/muster/internal/templates"
)

// TestTemplateOutput: a Route's template body and line templates are written in HTML as rendered, their trusted
// Mention tokens as text that notifies nobody; above the listed Alerts the distinct values show with the link to the
// full list.
func TestTemplateOutput(t *testing.T) {
	owner := templates.MentionToken(templates.Token{Name: templates.MentionOwner})
	group := templates.MentionToken(templates.Token{Name: templates.MentionGroup, Group: "db<a>"})
	m := messages.Message{Language: "en", Colour: messages.ColourAcknowledged,
		Heading: &messages.Heading{Number: 3, Title: "Disk " + owner},
		Body:    &messages.Body{Text: "<b>Disk</b> on " + owner + " " + group + "\n", Markup: messages.MarkupHTML},
		Alerts: &messages.AlertList{Lines: []messages.AlertLine{{Text: "<i>" + owner + "</i>",
			Markup: messages.MarkupHTML}}},
		Buttons: []messages.Button{}}
	got := writer{}.text(m, "")
	want := "🟠 <b>#3 Disk owner</b>\n<b>Disk</b> on @\u200bowner @\u200bdb&lt;a&gt;\n• <i>@\u200bowner</i>"
	if got != want {
		t.Fatalf("text = %q", got)
	}
	m = messages.Message{Language: "ru", Colour: messages.ColourFiring, Alerts: &messages.AlertList{
		Distinct: []messages.Distinct{{Label: "pod", Values: []string{"a", "b<"}, More: 3}},
		FullList: &messages.Link{Text: "All alerts", URL: "http://x/?a=1&b=2"}}}
	got = writer{}.text(m, "")
	if !strings.HasPrefix(got, "pod: a, b&lt;") || !strings.HasSuffix(got, `<a href="http://x/?a=1&amp;b=2">All alerts</a>`) {
		t.Fatalf("distinct = %q", got)
	}
	if got := (writer{plain: true}).text(m, ""); !strings.HasSuffix(got, "All alerts http://x/?a=1&b=2") {
		t.Fatalf("plain = %q", got)
	}
	m = messages.Message{Links: []messages.Link{{Text: "Runbook <1>"}}}
	if got := (writer{}).text(m, ""); got != "Runbook &lt;1&gt;" {
		t.Fatalf("link without a URL = %q", got)
	}
}

// TestFitKeepsWhatCannotGo: a message whose links alone exceed the limit loses its tags and is cut, so that Telegram
// still takes it.
func TestFitKeepsWhatCannotGo(t *testing.T) {
	m := messages.Message{Language: "en", Colour: messages.ColourFiring,
		Heading: &messages.Heading{Number: 1, Title: "x", URL: groupPage}, Footer: "footer"}
	for i := range 400 {
		m.Links = append(m.Links, messages.Link{Text: fmt.Sprint("link ", i), URL: "http://example.org/🔥"})
	}
	got := fit(m, writer{}, "", LengthLimit)
	if length(got) > LengthLimit || strings.Contains(got, "<a ") || !strings.HasSuffix(got, "…") ||
		!strings.HasPrefix(got, "🔴 #1 ") {
		t.Fatalf("fit = %d %q", length(got), got[:80])
	}
	if got := fit(m, writer{plain: true}, "", 100); length(got) > 100 || !strings.HasSuffix(got, "…") {
		t.Fatalf("plain fit = %q", got)
	}
	if got := cutEnd("short", 10, false); got != "short" {
		t.Fatal(got)
	}
	if got := cutEnd("🔥🔥🔥", 4, true); got != "🔥…" {
		t.Fatalf("cut between surrogates = %q", got)
	}
	if length("a🔥") != 3 {
		t.Fatal("length counts UTF-16 code units")
	}
}

// TestPageLead is C-32.FR-9 and FR-11 in Telegram: the reply of a Page writes its Mentions — a `tg://user` link for a
// person with a Telegram Account link — inside its Lead, "Step 1: <a href=\"tg://user?id=…\">Ivan</a>, you are needed",
// in HTML and as plain text; without Mentions it has no Lead, and a message without a Lead keeps its Mentions alone.
func TestPageLead(t *testing.T) {
	page := messages.PageMessage("en", "Infrastructure", "UTC", messages.ColourFiring, messages.PageInput{Step: 1,
		Mentioned: true, Messenger: "telegram", Source: messages.PageSourceRoute, OnCallTeam: "devops",
		Schedule: "Main", Importance: "normal", Unlinked: []string{"petr"}})
	ivan := []mentions.Target{{Kind: mentions.TargetUser, User: &mentions.User{Name: "Ivan <I>",
		ExternalID: "123456"}}}
	w := writer{}
	got := fit(page, w, mentionText(ivan, w), LengthLimit)
	want := `Step 1: <a href="tg://user?id=123456">Ivan &lt;I&gt;</a>, you are needed` + "\n" +
		"Page not delivered: @" + zeroWidthSpace + "petr has no linked Telegram account\n" +
		"Chain of the Route Infrastructure · On-call of devops Main · normal"
	if got != want {
		t.Errorf("page = %q", got)
	}
	plain := writer{plain: true}
	if got := fit(page, plain, mentionText(ivan, plain), LengthLimit); !strings.HasPrefix(got,
		"Step 1: Ivan <I>, you are needed\n") {
		t.Errorf("plain page = %q", got)
	}
	page.Lead = nil
	if got := fit(page, w, "", LengthLimit); strings.Contains(got, "you are needed") ||
		!strings.HasPrefix(got, "Page not delivered") {
		t.Errorf("page without mentions = %q", got)
	}
	reply := messages.Message{Kind: messages.KindReply, Language: "en", Lines: []string{"New alerts (1)"}}
	if got := fit(reply, w, mentionText(ivan, w), LengthLimit); got != `<a href="tg://user?id=123456">Ivan &lt;I&gt;</a>`+
		"\nNew alerts (1)" {
		t.Errorf("reply = %q", got)
	}
}

// TestKeyboard: buttons without a usable action id are left out; a message without buttons has an empty keyboard.
func TestKeyboard(t *testing.T) {
	k := keyboard([]messages.Button{
		{Command: buttons.CommandAcknowledge, Label: "Ack", ActionID: "a"},
		{Command: buttons.CommandResolve, Label: "Resolve"},
		{Command: buttons.CommandSnooze, Label: "Snooze", ActionID: strings.Repeat("x", buttons.MaxLen+1)},
		{Command: buttons.CommandSnooze, Label: "\xff", ActionID: "s"},
	})
	if len(k.InlineKeyboard) != 1 || len(k.InlineKeyboard[0]) != 1 || k.InlineKeyboard[0][0].CallbackData != "a" {
		t.Fatalf("keyboard = %+v", k)
	}
	if k := keyboard(nil); k == nil || k.InlineKeyboard == nil || len(k.InlineKeyboard) != 0 {
		t.Fatalf("empty = %+v", k)
	}
	// A Reminder's buttons are one row: "Still on it" and "Unack" (C-14.FR-4).
	k = keyboard([]messages.Button{{Command: buttons.CommandStillOnIt, Label: "Still on it", ActionID: "s"},
		{Command: buttons.CommandUnacknowledge, Label: "Unack", ActionID: "u"}})
	if len(k.InlineKeyboard) != 1 || len(k.InlineKeyboard[0]) != 2 || k.InlineKeyboard[0][0].Text != "Still on it" ||
		k.InlineKeyboard[0][0].CallbackData != "s" || k.InlineKeyboard[0][1].Text != "Unack" {
		t.Errorf("reminder = %+v", k)
	}
}

// TestKeyboardRows is C-14.FR-15 with C-10.FR-18 and C-10.AC-23: the commands on the first row, the Snooze durations
// on the second and the Snooze presets on a third, each sending the action id of its button, on a firing and an
// acknowledged Root message; a snoozed one has no Snooze, and on a Route without Snooze durations neither Snooze nor
// the presets.
func TestKeyboardRows(t *testing.T) {
	rows := func(m messages.Message) [][]string {
		t.Helper()
		raw, err := json.Marshal(keyboard(m.Buttons))
		if err != nil {
			t.Fatal(err)
		}
		return keyboardOf(t, raw)
	}
	for _, c := range []struct {
		m    messages.Message
		want string
	}{
		{root(messages.ColourFiring), `[["Ack","Resolve"],["Snooze 1 h","Snooze 4 h","Snooze 24 h"],` +
			`["Until tomorrow 09:00","Until Monday 09:00"]]`},
		{root(messages.ColourAcknowledged), `[["Unack","Resolve"],["Snooze 1 h","Snooze 4 h","Snooze 24 h"],` +
			`["Until tomorrow 09:00","Until Monday 09:00"]]`},
		{root(messages.ColourSnoozed), `[["Ack","Unsnooze","Resolve"]]`},
		{rootOf(messages.ColourFiring, 1), `[["Ack","Resolve"],["Snooze 1 h"],` +
			`["Until tomorrow 09:00","Until Monday 09:00"]]`},
		{rootOf(messages.ColourFiring, 0), `[["Ack","Resolve"]]`},
		{rootOf(messages.ColourAcknowledged, 0), `[["Unack","Resolve"]]`},
	} {
		raw, _ := json.Marshal(rows(c.m))
		if string(raw) != c.want {
			t.Errorf("%s: keyboard %s, want %s", c.m.Colour, raw, c.want)
		}
	}
	k := keyboard(root(messages.ColourFiring).Buttons)
	if got := []string{k.InlineKeyboard[2][0].CallbackData, k.InlineKeyboard[2][1].CallbackData}; got[0] !=
		"a-snooze254" || got[1] != "a-snooze255" {
		t.Errorf("the presets send %v", got)
	}
}

// styledKeyboard is a keyboard as its JSON sends it, row by row: each button's text with its style, "-" for a button
// without a style field.
func styledKeyboard(t *testing.T, raw []byte) string {
	t.Helper()
	var kb struct {
		InlineKeyboard [][]map[string]any `json:"inline_keyboard"`
	}
	if err := json.Unmarshal(raw, &kb); err != nil {
		t.Fatalf("keyboard %s: %v", raw, err)
	}
	var rows []string
	for _, row := range kb.InlineKeyboard {
		var bs []string
		for _, b := range row {
			style, ok := b["style"]
			if !ok {
				style = "-"
			}
			bs = append(bs, fmt.Sprintf("%v:%v", b["text"], style))
		}
		rows = append(rows, "["+strings.Join(bs, ", ")+"]")
	}
	return strings.Join(rows, " ")
}

// TestKeyboardStyles is D329 with F-066 and F-067: in the JSON of the keyboard Ack and "Still on it" have the style
// primary and Resolve success, while Unack, Unsnooze and every Snooze button, the Snooze presets included, have no
// style field, on a firing, an acknowledged and a snoozed Root message and on a Reminder; a button of any other Command
// has no style either.
func TestKeyboardStyles(t *testing.T) {
	reminder := []messages.Button{{Command: buttons.CommandStillOnIt, Label: "Still on it", ActionID: "s"},
		{Command: buttons.CommandUnacknowledge, Label: "Unack", ActionID: "u"}}
	for _, c := range []struct {
		name string
		bs   []messages.Button
		want string
	}{
		{"firing", root(messages.ColourFiring).Buttons,
			"[Ack:primary, Resolve:success] [Snooze 1 h:-, Snooze 4 h:-, Snooze 24 h:-] " +
				"[Until tomorrow 09:00:-, Until Monday 09:00:-]"},
		{"acknowledged", root(messages.ColourAcknowledged).Buttons,
			"[Unack:-, Resolve:success] [Snooze 1 h:-, Snooze 4 h:-, Snooze 24 h:-] " +
				"[Until tomorrow 09:00:-, Until Monday 09:00:-]"},
		{"snoozed", root(messages.ColourSnoozed).Buttons, "[Ack:primary, Unsnooze:-, Resolve:success]"},
		{"reminder", reminder, "[Still on it:primary, Unack:-]"},
		{"unknown", []messages.Button{{Command: "unresolve", Label: "x", ActionID: "x"}}, "[x:-]"},
	} {
		raw, err := json.Marshal(keyboard(c.bs))
		if err != nil {
			t.Fatal(err)
		}
		if got := styledKeyboard(t, raw); got != c.want {
			t.Errorf("%s: keyboard %s, want %s", c.name, got, c.want)
		}
	}
}

func TestPermalink(t *testing.T) {
	for chat, want := range map[Chat]string{
		{ID: -1001000000001, Username: "muster_alerts"}: "https://t.me/muster_alerts/5",
		{ID: -1001000000002}:                            "https://t.me/c/1000000002/5",
		{ID: 42}:                                        "",
	} {
		if got := permalink(chat, 5); got != want {
			t.Errorf("%+v = %q", chat, got)
		}
	}
}

// TestPlainTemplateOutput: after the messenger rejected the markup, template output written in HTML is sent as its
// text, without tags and with its entities decoded; neutral text and Mention tokens are not escaped.
func TestPlainTemplateOutput(t *testing.T) {
	group := templates.MentionToken(templates.Token{Name: templates.MentionGroup, Group: "db-oncall"})
	m := messages.Message{Language: "en", Colour: messages.ColourFiring,
		Body:    &messages.Body{Text: "<b>Disk</b> &lt;full&gt; on <p>" + group + "</p>", Markup: messages.MarkupHTML},
		Alerts:  &messages.AlertList{Lines: []messages.AlertLine{{Text: "<i>x &amp; y</i>", Markup: messages.MarkupHTML}}},
		Summary: "a < b", Buttons: []messages.Button{}}
	want := "a < b\nDisk <full> on @\u200bdb-oncall\n• x & y"
	if got := (writer{plain: true}).text(m, ""); got != want {
		t.Fatalf("plain = %q", got)
	}
}

// TestCutEndKeepsEntities: a cut HTML text never ends inside an entity, and a cut message keeps its Mentions.
func TestCutEndKeepsEntities(t *testing.T) {
	if got := cutEnd("<b>a &amp;amp; b</b>", 6, false); got != "a …" {
		t.Fatalf("cut = %q", got)
	}
	if got := cutEnd("a &amp; b c d", 10, false); got != "a &amp; b…" {
		t.Fatalf("cut after an entity = %q", got)
	}
	m := messages.Message{Language: "en", Colour: messages.ColourFiring,
		Heading: &messages.Heading{Number: 1, Title: "x", URL: groupPage}}
	for range 400 {
		m.Links = append(m.Links, messages.Link{Text: "link", URL: "http://example.org/"})
	}
	mention := `<a href="tg://user?id=42">Ann</a>`
	if got := fit(m, writer{}, mention, LengthLimit); !strings.Contains(got, "Ann") || length(got) > LengthLimit {
		t.Fatalf("fit lost the mentions: %q", got[:60])
	}
	// The last resort cuts the rest and keeps the line of links whole, "Open in Muster" with its link.
	m.Links = []messages.Link{{Text: "Open in Muster", URL: groupPage}}
	got := fit(m, writer{}, strings.Repeat("m", 5000), LengthLimit)
	if length(got) > LengthLimit || !strings.HasSuffix(got, "…\n"+`<a href="`+groupPage+`">Open in Muster</a>`) {
		t.Fatalf("the last resort lost the link: %q", got[max(len(got)-120, 0):])
	}
}

// TestRootMessageLayout is C-38.FR-6, C-38.AC-2 and C-38.AC-3 in Telegram: one HTML message whose fields under the
// layout of C-38.AC-2 are four lines "{name}: {value}" in its order with "2 / 3" and "2 values", followed by the
// summary, the Alert list above the key labels without cluster and the links, with no description; the fields moved
// after the Alert list stand there; a layout that hides every movable block and the other links keeps the title with
// the status, the notices and "Open in Muster"; a template's body stands at the place of the first of the text, the
// key labels and the Alert list.
func TestRootMessageLayout(t *testing.T) {
	c := clock.NewManual(time.Date(2026, 10, 4, 3, 12, 0, 0, time.UTC))
	r := messages.New(messages.Config{OrgID: 1, PublicURL: "http://localhost:8080", Business: c, Real: c,
		Log: logging.New(io.Discard, logging.LevelInfo)})
	alert := func(pod, cluster string, firing bool) messages.SourceAlert {
		return messages.SourceAlert{Fingerprint: pod, Firing: firing, Labels: map[string]string{
			"alertname": "KubernetesContainerOOMKilled", "system": "kubernetes", "namespace": "checkout",
			"cluster": cluster, "pod": pod}}
	}
	layout := messages.DefaultLayout(messages.CompactAlertsListed)
	layout.Order = []string{messages.BlockFields, messages.BlockText, messages.BlockAlerts, messages.BlockLabels}
	layout.Fields = []routing.LayoutField{{Field: routing.FieldSeverity}, {Field: routing.FieldStarted},
		{Field: routing.FieldFiringTotal}, {Field: routing.FieldLabel, Label: "cluster"}}
	layout.ShowDescription = false
	src := &messages.Source{ID: 1, PublicID: "AG0000000000A1", Number: 1287, Title: "KubernetesContainerOOMKilled",
		Summary: "Container killed for memory", Description: "The container exceeded its limit.", Status: "firing",
		SeverityLevel: "warning", StartedAt: c.Now(), TimeZone: "UTC", InstanceLabels: []string{"pod"},
		TotalAlerts: 3, FiringCount: 2, ReopenCount: 1,
		Route: messages.RouteRef{Name: "Infrastructure", Language: "en", Layout: &layout,
			MessageLabels: []string{"system", "namespace", "cluster"}},
		Alerts: []messages.SourceAlert{alert("api-1", "prod", true), alert("api-2", "staging", true),
			alert("worker-1", "prod", false)}}
	link := `<a href="http://localhost:8080/alert-groups/AG0000000000A1">`
	heading := `<b>` + link + `#1287 KubernetesContainerOOMKilled</a></b> — 🔴 Firing`
	text := func() string {
		t.Helper()
		out := r.Root(src, messages.MarkupHTML)
		if out.Failure != nil {
			t.Fatalf("render %+v", out.Failure)
		}
		return writer{}.text(out.Message, "")
	}
	want := strings.Join([]string{heading,
		"Severity: warning", "Started: 2026-10-04 03:12 UTC", "Firing / total: 2 / 3", "cluster: 2 values",
		"Container killed for memory", "pod: api-1, api-2, <s>worker-1</s>", "system=kubernetes · namespace=checkout",
		"🔁 Reopened ×1", link + "Open in Muster</a>"}, "\n")
	if got := text(); got != want {
		t.Errorf("the layout of C-38.AC-2\n%s\nwant\n%s", got, want)
	}
	layout.Order = []string{messages.BlockText, messages.BlockAlerts, messages.BlockFields, messages.BlockLabels}
	if got := text(); !strings.Contains(got, "\nContainer killed for memory\npod: api-1, api-2, <s>worker-1</s>\n"+
		"Severity: warning\nStarted: 2026-10-04 03:12 UTC\nFiring / total: 2 / 3\ncluster: 2 values\n"+
		"system=kubernetes · namespace=checkout\n") {
		t.Errorf("the fields after the alerts\n%s", got)
	}
	layout = messages.LayoutSettings{Order: []string{"alerts", "labels", "text", "fields"}, AlertsListed: 5}
	if got := text(); got != heading+"\n🔁 Reopened ×1\n"+link+"Open in Muster</a>" {
		t.Errorf("every block hidden\n%s", got)
	}
	layout = messages.DefaultLayout(messages.CompactAlertsListed)
	layout.Order = []string{messages.BlockLabels, messages.BlockFields, messages.BlockText, messages.BlockAlerts}
	src.Route.RootMessage = new(`<b>Body</b> of {{ .AlertGroup.Title }}`)
	if got := text(); !strings.HasPrefix(got, heading+"\n<b>Body</b> of KubernetesContainerOOMKilled\n"+
		"Severity: warning\nRoute: Infrastructure\nStarted: 2026-10-04 03:12 UTC\n🔁 Reopened ×1\n") {
		t.Errorf("a template's body first\n%s", got)
	}
}

// TestLongFields is C-38.FR-2 and C-38.FR-3 within Telegram's limit: ten label fields of values as long as a label
// value may be, which shortening never cuts, are each cut to a line of their own, so that the message keeps its
// heading, its fields, its text and its links within 4,096 code units without falling back to text cut as a whole.
func TestLongFields(t *testing.T) {
	c := clock.NewManual(time.Date(2026, 10, 4, 3, 12, 0, 0, time.UTC))
	r := messages.New(messages.Config{OrgID: 1, PublicURL: "http://localhost:8080", Business: c, Real: c,
		Log: logging.New(io.Discard, logging.LevelInfo)})
	src := &messages.Source{ID: 1, PublicID: "AG0000000000A1", Number: 7, Title: "LongLabels", Summary: "Long labels",
		Status: "firing", SeverityLevel: "warning", StartedAt: c.Now(), TimeZone: "UTC",
		Route: messages.RouteRef{Name: "Infrastructure", Language: "en"}}
	m := r.Root(src, messages.MarkupHTML).Message
	m.Fields = nil
	for i := range 10 {
		m.Fields = append(m.Fields, messages.Label{Name: fmt.Sprintf("label%d", i),
			Value: messages.Value(strings.Repeat("<&>", 2000))})
	}
	got := fit(m, writer{}, "", LengthLimit)
	lines := strings.Split(got, "\n")
	if length(got) > LengthLimit || !strings.HasPrefix(got, `<b><a href="http://localhost:8080/alert-groups/`) ||
		len(lines) != 13 || lines[11] != "Long labels" ||
		lines[12] != `<a href="http://localhost:8080/alert-groups/AG0000000000A1">Open in Muster</a>` {
		t.Fatalf("%d code units, %d lines\n%.400s", length(got), len(lines), got)
	}
	for i, l := range lines[1:11] {
		name, value, _ := strings.Cut(l, ": ")
		whole := strings.TrimSuffix(value, "…")
		if name != fmt.Sprintf("label%d", i) || !strings.HasPrefix(value, "&lt;&amp;&gt;") || whole == value ||
			length(value) > fieldValueLimit || length(value) < fieldValueLimit-5 ||
			messages.EscapeHTML(html.UnescapeString(whole)) != whole {
			t.Errorf("field %d (%d): %.80s…", i, length(value), l)
		}
	}
	if long := capEscaped(strings.Repeat("ab", 100), 64); utf8.RuneCountInString(long) != 64 {
		t.Errorf("a long name %q", long)
	}
	short := []messages.Label{{Name: "a", Value: "b"}}
	if capped := capFields(short); &capped[0] != &short[0] {
		t.Error("short fields were copied")
	}
}

// TestLongDefaultFieldsWhole is C-38.AC-1 and C-38.FR-3 for the fields of Muster's default layout: a Route name and
// five Team names of 200 characters each, within the budget of the fields, are written whole, exactly as before the
// layout — the fields are returned as they are — and a value is cut only when the fields alone exceed the budget, the
// longest first, leaving the others whole.
func TestLongDefaultFieldsWhole(t *testing.T) {
	c := clock.NewManual(time.Date(2026, 10, 4, 3, 12, 0, 0, time.UTC))
	r := messages.New(messages.Config{OrgID: 1, PublicURL: "http://localhost:8080", Business: c, Real: c,
		Log: logging.New(io.Discard, logging.LevelInfo)})
	var teams []string
	for i := range 5 {
		teams = append(teams, fmt.Sprintf("team%d-%s", i, strings.Repeat("t", 194)))
	}
	route := strings.Repeat("r", 200)
	src := &messages.Source{ID: 1, PublicID: "AG0000000000A1", Number: 7, Title: "Teams", Summary: "Many teams",
		Status: "firing", SeverityLevel: "warning", StartedAt: c.Now(), TimeZone: "UTC", Teams: teams,
		Route: messages.RouteRef{Name: route, Language: "en"}}
	m := r.Root(src, messages.MarkupHTML).Message
	if capped := capFields(m.Fields); &capped[0] != &m.Fields[0] {
		t.Fatal("the default fields within the budget were copied")
	}
	got := fit(m, writer{}, "", LengthLimit)
	want := strings.Join([]string{
		`<b><a href="http://localhost:8080/alert-groups/AG0000000000A1">#7 Teams</a></b> — 🔴 Firing`,
		"Severity: warning", "Route: " + route, "Teams: " + strings.Join(teams, ", "),
		"Started: 2026-10-04 03:12 UTC", "Many teams",
		`<a href="http://localhost:8080/alert-groups/AG0000000000A1">Open in Muster</a>`}, "\n")
	if got != want {
		t.Errorf("long default fields\n%s\nwant\n%s", got, want)
	}
	over := slices.Clone(m.Fields)
	over[1].Value = strings.Repeat("r", 1500)
	capped := capFields(over)
	if length(capped[1].Value) != fieldValueLimit || capped[3] != over[3] || capped[0] != over[0] {
		t.Errorf("over the budget: route %d, teams %d", length(capped[1].Value), length(capped[3].Value))
	}
}

// TestCompactRootMessage is C-29.AC-1, C-29.FR-4 and C-14.FR-16 from the renderer to Telegram's HTML: the Root message
// of three KubernetesContainerOOMKilled Alerts on a Route with the Group key alertname, system and team is one message
// — the title with the status emoji beside the word, the fields as lines, the summary and the description, the key
// labels, the Alerts by pod and the link to Muster — with no blockquote and no table; an Alert Group of one Alert has
// no Alerts line and leaves out a label no Alert has.
func TestCompactRootMessage(t *testing.T) {
	c := clock.NewManual(time.Date(2026, 10, 4, 3, 12, 0, 0, time.UTC))
	r := messages.New(messages.Config{OrgID: 1, PublicURL: "http://localhost:8080", Business: c, Real: c,
		Log: logging.New(io.Discard, logging.LevelInfo)})
	alert := func(pod string) messages.SourceAlert {
		return messages.SourceAlert{Fingerprint: pod, Firing: true, Labels: map[string]string{
			"alertname": "KubernetesContainerOOMKilled", "system": "kubernetes", "team": "payments",
			"namespace": "checkout", "cluster": "prod", "pod": pod, "severity": "warning"}}
	}
	src := &messages.Source{ID: 1, PublicID: "AG0000000000A1", Number: 1287, Title: "KubernetesContainerOOMKilled",
		Summary: "Container killed for memory", Description: "The container exceeded its limit.", Status: "firing",
		SeverityLevel: "warning", StartedAt: c.Now(), TimeZone: "UTC", Teams: []string{"payments"},
		InstanceLabels: []string{"pod", "instance", "container", "endpoint"}, TotalAlerts: 3,
		Route: messages.RouteRef{Name: "Infrastructure", Language: "en",
			MessageLabels: routing.MessageLabels(nil, []string{"alertname", "system", "team"}, "severity", "team")},
		Alerts: []messages.SourceAlert{alert("checkout-api-7d9f4"), alert("checkout-api-5b2c1"),
			alert("checkout-worker-8e6a0")}}
	got := writer{}.text(r.Root(src, messages.MarkupHTML).Message, "")
	want := strings.Join([]string{
		`<b><a href="http://localhost:8080/alert-groups/AG0000000000A1">#1287 KubernetesContainerOOMKilled</a></b>` +
			` — 🔴 Firing`,
		"Severity: warning", "Route: Infrastructure", "Teams: payments", "Started: 2026-10-04 03:12 UTC",
		"Container killed for memory", "The container exceeded its limit.",
		"system=kubernetes · team=payments · namespace=checkout",
		"pod: checkout-api-5b2c1, checkout-api-7d9f4, checkout-worker-8e6a0",
		`<a href="http://localhost:8080/alert-groups/AG0000000000A1">Open in Muster</a>`,
	}, "\n")
	if got != want {
		t.Errorf("text\n%s\nwant\n%s", got, want)
	}
	src.Alerts, src.TotalAlerts = src.Alerts[:1], 1
	delete(src.Alerts[0].Labels, "namespace")
	if got := (writer{}).text(r.Root(src, messages.MarkupHTML).Message, ""); strings.Contains(got, "pod:") ||
		!strings.Contains(got, "\nsystem=kubernetes · team=payments\n") {
		t.Errorf("one alert\n%s", got)
	}
}

func TestAttachedTitleLimit(t *testing.T) {
	const url = "https://muster.example.org/alert-groups/AGMAIN00000001"
	m := messages.Message{Kind: messages.KindRoot, Language: "en", Attached: true,
		Links: []messages.Link{{Text: "Attached to #1287 " + strings.Repeat("<&", 1800), URL: url}}}
	got := fit(m, writer{}, "", LengthLimit)
	if length(got) > LengthLimit || !strings.HasPrefix(got, `<a href="`+url+`">Attached to #1287 &lt;&amp;`) ||
		!strings.HasSuffix(got, "…</a>") {
		t.Errorf("attached link: length %d, %.140s", length(got), got)
	}
}

func TestTelegramProfileCallbackBytes(t *testing.T) {
	for _, size := range []int{63, 64, 65} {
		data := strings.Repeat("ё", 31) + strings.Repeat("x", size-62)
		m := messages.Message{Language: "en", Blocks: []messages.ProfileBlock{{Kind: "summary", Text: "Test"}}, Buttons: []messages.Button{{Label: "Ack", ActionID: data}}}
		p := ProfilePayload("-100", true)(messages.ProfilePreview{Message: m})
		b := messages.MeasureProfile(messages.MarkupHTML, 0, p)
		if ok := size <= 64; b.Fits != ok || strings.Contains(string(p.Request), data) != ok {
			t.Fatalf("%d bytes budget %+v, request %s", size, b, p.Request)
		}
	}
}
