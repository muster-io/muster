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
	m := directLines(in)
	lang := m.Language
	if keys == nil {
		m.Lines = append(m.Lines, T(lang, "direct.web", nil))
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

func directLines(in DirectInput) Message {
	lang := language(in.Language)
	field := func(s string) string { return strings.Join(strings.Fields(Value(s)), " ") }
	step := T(lang, "direct.step", Args{"step": strconv.Itoa(in.Step), "chain": field(in.Chain)})
	if in.Schedule != "" {
		step += " · " + T(lang, "page.onCall", Args{"team": field(in.OnCallTeam), "schedule": field(in.Schedule)})
	}
	importance := T(lang, "page."+in.Importance, nil)
	if in.Again {
		importance = T(lang, "page.again", Args{"importance": importance})
	}
	title := []rune(field(in.Title))
	const limit = 200 // direct_message.title
	route := T(lang, "direct.route", Args{"route": field(in.Route)})
	if in.Team != "" {
		route += " · " + T(lang, "page.team", Args{"team": field(in.Team)})
	}
	m := Message{Language: lang, Lines: []string{
		T(lang, "direct.heading", Args{"severity": in.Severity}),
		step + " · " + importance,
		string(title[:min(len(title), limit)]),
		"#" + strconv.FormatInt(in.Number, 10) + " " + in.Link,
		route,
	}}
	return m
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
	m := directLines(in)
	key, at := "direct."+edit.Status, edit.At
	if edit.Status == "snoozed" {
		if edit.Until == nil {
			key = "direct.snoozedNoEnd"
		} else {
			at = *edit.Until
		}
	}
	line := T(m.Language, key, Args{"name": strings.Join(strings.Fields(Value(edit.Actor)), " "), "time": NoteTime(at, edit.TimeZone)})
	m.Lines = slices.Insert(m.Lines, 1, line)
	return m
}
