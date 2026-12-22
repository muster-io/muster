// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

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

// DirectMessage renders one Page at send time. Without buttons the link and the last
// line tell the person where to act. Presets and other Root message buttons do not apply.
func DirectMessage(in DirectInput, keys buttons.Keys) (Message, error) {
	m := directMessage(in, nil, keys == nil)
	lang := m.Language
	if keys == nil {
		return m, nil
	}
	m.Buttons = []Button{{Command: buttons.CommandAcknowledge, Label: T(lang, "direct.acknowledge", nil)}}
	// As on a Root message, the last two arguments are reserved for presets.
	// A longer Route list must never prevent a Page from being sent.
	for i := range min(len(in.SnoozeDurations), buttons.MaxSnoozeDurations) {
		d := in.SnoozeDurations[i]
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
	linkLine := 3
	if m.direct != nil && m.direct.edit != nil {
		linkLine++
	}
	render := func(lines []string) string {
		for i, line := range lines {
			if i != linkLine || m.direct == nil {
				lines[i] = escape(line)
			}
		}
		return strings.Join(lines, "\n")
	}
	text := render(slices.Clone(m.Lines))
	if fits == nil || fits(text) {
		return text
	}
	if m.direct == nil {
		return ""
	}
	best := ""
	for lo, hi := 0, ValueCap; lo <= hi; {
		n := (lo + hi) / 2
		candidate := render(m.direct.lines(n))
		if fits(candidate) {
			best, lo = candidate, n+1
		} else {
			hi = n - 1
		}
	}
	return best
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
