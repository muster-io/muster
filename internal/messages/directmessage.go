// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/buttons"
)

// DirectInput limits a Page to the fields safe to show in a person's chat (C-43.FR-6, FR-22).
type DirectInput struct {
	PublicID, Language                      string
	Severity, Title, Link, Route, Team      string
	Number                                  int64
	Chain, OnCallTeam, Schedule, Importance string
	Step                                    int
	Again                                   bool
	SnoozeDurations                         []int64
}

// DirectMessageContent renders the lines of a Page before buttons are added.
// The Bridge check supplies its own button data without a signing key.
func DirectMessageContent(in DirectInput, withButtons bool) Message {
	return directMessage(in, nil, !withButtons)
}

// DirectMessage renders one Page at send time. Without buttons the link and the last
// line tell the person where to act. Presets and other Root message buttons do not apply.
func DirectMessage(in DirectInput, keys buttons.Keys) (Message, error) {
	m := DirectMessageContent(in, keys != nil)
	lang := m.Language
	if keys == nil {
		return m, nil
	}
	m.Buttons = []Button{{Command: buttons.CommandAcknowledge, Label: T(lang, "direct.acknowledge", nil)}}
	// As on a Root message, the last two arguments are reserved for presets.
	// A longer Route list must never prevent a Page from being sent.
	for i := range min(len(in.SnoozeDurations), buttons.MaxSnoozeDurations) {
		d := in.SnoozeDurations[i]
		if d <= 0 {
			continue
		} // A Bridge button omitted from the original Route order.
		m.Buttons = append(m.Buttons, Button{Command: buttons.CommandSnooze, Argument: i, Label: T(lang, "button.snooze", Args{"duration": strings.ReplaceAll(Duration(lang, d), " ", "")})})
	}
	for i := range m.Buttons {
		b := &m.Buttons[i]
		id, kid, err := buttons.Sign(keys, buttons.Action{Subject: buttons.SubjectDirect, PublicID: in.PublicID, Command: b.Command, Argument: b.Argument})
		if err != nil {
			return Message{}, fmt.Errorf("sign the button of a direct message: %w", err)
		}
		b.ActionID, b.KeyID = id, kid
	}
	return m, nil
}

// BridgeDirectMessage reserves the first slot for Acknowledge. Omit the
// longest durations first, keeping the original Route indices in the signed
// data. Zero marks an omitted slot and is never rendered or accepted. An
// empty snapshot means no buttons, one zero with no durations means Ack only.
func BridgeDirectMessage(in DirectInput, keys buttons.Keys, limit int) (Message, error) {
	if limit <= 0 || keys == nil {
		m := DirectMessageContent(in, false)
		m.SnoozeSeconds = []int64{}
		return m, nil
	}
	seconds := slices.Clone(in.SnoozeDurations[:min(len(in.SnoozeDurations), buttons.MaxSnoozeDurations)])
	indices := make([]int, 0, len(seconds))
	for i, n := range seconds {
		if n > 0 {
			indices = append(indices, i)
		}
	}
	slices.SortStableFunc(indices, func(i, j int) int { return cmp.Compare(seconds[i], seconds[j]) })
	for _, i := range indices[min(len(indices), limit-1):] {
		seconds[i] = 0
	}
	if len(seconds) == 0 {
		seconds = []int64{0}
	}
	in.SnoozeDurations = seconds
	m, err := DirectMessage(in, keys)
	m.SnoozeSeconds = seconds
	return m, err
}

// Keep the names separate so an adapter can shorten them before escaping.
type directText struct {
	input DirectInput
	edit  *DirectEdit
	web   bool
}

func directMessage(in DirectInput, edit *DirectEdit, web bool) Message {
	in.PublicID, in.SnoozeDurations = "", nil
	field := func(s string) string { return strings.Join(strings.Fields(Value(s)), " ") }
	in.Chain, in.OnCallTeam, in.Schedule = field(in.Chain), field(in.OnCallTeam), field(in.Schedule)
	in.Route, in.Team = field(in.Route), field(in.Team)
	title := []rune(field(in.Title))
	in.Title = string(title[:min(len(title), 200)]) // direct_message.title
	if edit != nil {
		edit.Actor = field(edit.Actor)
	}
	d := &directText{input: in, edit: edit, web: web}
	return Message{Language: language(in.Language), Lines: d.lines(-1), direct: d}
}

func (d *directText) lines(limit int) []string {
	short := func(s string) string {
		if limit < 0 || len(s) <= limit {
			return s
		}
		r := []rune(s)
		if len(r) <= limit {
			return s
		}
		return strings.TrimSuffix(string(r[:limit]), "@") + ellipsis
	}
	in := d.input
	lang := language(in.Language)
	step := T(lang, "direct.step", Args{"step": strconv.Itoa(in.Step), "chain": short(in.Chain)})
	if in.Schedule != "" {
		step += " · " + T(lang, "page.onCall", Args{"team": short(in.OnCallTeam), "schedule": short(in.Schedule)})
	}
	importance := T(lang, "page."+in.Importance, nil)
	if in.Again {
		importance = T(lang, "page.again", Args{"importance": importance})
	}
	route := T(lang, "direct.route", Args{"route": short(in.Route)})
	if in.Team != "" {
		route += " · " + T(lang, "page.team", Args{"team": short(in.Team)})
	}
	lines := []string{T(lang, "direct.heading", Args{"severity": in.Severity}), step + " · " + importance, short(in.Title),
		"#" + strconv.FormatInt(in.Number, 10) + " " + in.Link, route}
	if d.web {
		lines = append(lines, T(lang, "direct.web", nil))
	}
	if edit := d.edit; edit != nil {
		key, at := "direct."+edit.Status, edit.At
		if edit.Status == "snoozed" {
			if edit.Until == nil {
				key = "direct.snoozedNoEnd"
			} else {
				at = *edit.Until
			}
		}
		status := T(lang, key, Args{"name": short(edit.Actor), "time": NoteTime(at, edit.TimeZone)})
		lines = slices.Insert(lines, 1, status)
	}
	return lines
}

// DirectText fits an escaped private Page to the messenger's limits.
// Shorten variable fields together, preserving the number, public URL,
// status, time and translated labels. Never cut an escaped character.
// If the URL alone makes this impossible, report that no text fits.
func (m Message) DirectText(escape func(string) string, fits func(string) bool) string {
	text, _ := m.fitDirect(escape, fits, false)
	return text
}

func (m Message) fitDirect(escape func(string) string, fits func(string) bool, commonMark bool) (string, []string) {
	linkLine := 3
	if m.direct != nil && m.direct.edit != nil {
		linkLine++
	}
	render := func(lines []string) string {
		for i, line := range lines {
			if i != linkLine || m.direct == nil {
				lines[i] = escape(line)
			} else if commonMark {
				// An autolink needs no escaping of CommonMark punctuation
				// inside the address. Keep the entire URL in the fit check.
				in := m.direct.input
				lines[i] = escape("#"+strconv.FormatInt(in.Number, 10)) + " <" + in.Link + ">"
			}
		}
		if commonMark {
			return strings.Join(lines, "  \n")
		}
		return strings.Join(lines, "\n")
	}
	text := render(slices.Clone(m.Lines))
	if fits == nil || fits(text) {
		return text, m.Lines
	}
	if m.direct == nil {
		return "", nil
	}
	best := ""
	var fitted []string
	for lo, hi := 0, ValueCap; lo <= hi; {
		n := (lo + hi) / 2
		lines := m.direct.lines(n)
		candidate := render(slices.Clone(lines))
		if fits(candidate) {
			best, lo, fitted = candidate, n+1, lines
		} else {
			hi = n - 1
		}
	}
	return best, fitted
}

// DirectEdit is the first change that ended firing for this Page. Actor is
// read at edit time so a deleted person is shown by their current name.
type DirectEdit struct {
	Status, Actor, TimeZone string
	At                      time.Time
	Until                   *time.Time
}

// EditedDirectMessage keeps the Page's lines, without buttons or a prompt to act.
func EditedDirectMessage(in DirectInput, edit DirectEdit) Message {
	return directMessage(in, &edit, false)
}

// DirectLayout returns the same fitted lines as CommonMark and as plain
// layout values. It knows only the fields allowed in a private Page.
func (m Message) DirectLayout(limit int) (string, MessageLayout) {
	text, lines := m.fitDirect(EscapeCommonMark, func(body string) bool { return utf8.RuneCountInString(body) <= limit }, true)
	if m.direct == nil || len(lines) < 5 {
		return "", MessageLayout{}
	}
	in := m.direct.input
	status, title := "firing", 2
	if m.direct.edit != nil {
		status = m.direct.edit.Status
		title++
	}
	layout := MessageLayout{Number: in.Number, Title: lines[title], Status: status, StatusWord: T(m.Language, "status."+status, nil),
		Notices: slices.Concat(lines[:title], lines[title+2:]), Links: []Link{{Text: "#" + strconv.FormatInt(in.Number, 10), URL: in.Link}}}
	return text, layout
}
