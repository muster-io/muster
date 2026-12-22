// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/buttons"
)

func TestDirectMessage(t *testing.T) {
	in := DirectInput{PublicID: "DMK7M3QX9P2RTA", Language: "unknown", Severity: "critical", Number: 123, Title: "PaymentsAPIDown", Link: "https://example.org/alert-groups/AG", Route: "Payments", Team: "Infrastructure", Chain: "devops", OnCallTeam: "Infra", Schedule: "Main", Importance: "important", Step: 2, SnoozeDurations: []int64{3600, 14400}}
	m, err := DirectMessage(in, fakeKeys{})
	if err != nil || m.Language != "en" || !slices.Equal(m.Lines, []string{"Page · critical", "Step 2 of the chain devops · On-call of Infra Main · important", "PaymentsAPIDown", "#123 " + in.Link, "Route Payments · Team Infrastructure"}) || len(m.Buttons) != 3 {
		t.Fatalf("direct message = %+v, %v", m, err)
	}
	for i, label := range []string{"Acknowledge", "Snooze 1h", "Snooze 4h"} {
		b := m.Buttons[i]
		a, e := buttons.Verify(fakeKeys{}, b.ActionID, b.KeyID)
		if e != nil || !buttons.LooksSigned(b.ActionID) || len(b.ActionID) > buttons.MaxLen || a.Subject != buttons.SubjectDirect || a.PublicID != in.PublicID || a.Command != []string{"acknowledge", "snooze", "snooze"}[i] || a.Argument != max(i-1, 0) || b.Label != label {
			t.Fatalf("button %d = %+v, %v (%s)", i, a, e, b.Label)
		}
	}
	in.Language, in.Title, in.Schedule, in.Team, in.Again = "ru", strings.Repeat("я", 201), "", "", true
	m, err = DirectMessage(in, nil)
	if err != nil || !slices.Equal(m.Lines, []string{"Вызов · critical", "Шаг 2 цепочки devops · важно, снова", strings.Repeat("я", 200), "#123 " + in.Link, "Маршрут Payments", "Откройте группу алертов в Muster, чтобы подтвердить или отложить её."}) || len(m.Buttons) != 0 {
		t.Fatalf("plain = %+v, %v", m, err)
	}
	in.PublicID = ""
	if _, err := DirectMessage(in, fakeKeys{}); err == nil {
		t.Fatal("invalid subject signed")
	}
}

func TestDirectMessageDurationArguments(t *testing.T) {
	durations := make([]int64, 257)
	for i := range durations {
		durations[i] = int64(i+1) * 60
	}
	for n := 254; n <= 257; n++ {
		m, err := DirectMessage(DirectInput{PublicID: "DMK7M3QX9P2RTA", Importance: "important", SnoozeDurations: durations[:n]}, fakeKeys{})
		if err != nil || len(m.Buttons) != buttons.MaxSnoozeDurations+1 {
			t.Fatalf("Route with %d durations: %d buttons, %v", n, len(m.Buttons), err)
		}
		for i, b := range m.Buttons[1:] {
			a, err := buttons.Verify(fakeKeys{}, b.ActionID, b.KeyID)
			if err != nil || a.Subject != buttons.SubjectDirect || a.Command != buttons.CommandSnooze || a.Argument != i || a.Argument >= buttons.ArgumentTomorrow {
				t.Fatalf("Route with %d durations, button %d: %+v, %v", n, i, a, err)
			}
		}
	}
}

func TestEditedDirectMessage(t *testing.T) {
	at := time.Date(2026, 4, 5, 0, 21, 0, 0, time.UTC)
	until := at.Add(4 * time.Hour)
	for _, tc := range []struct {
		lang, status, want string
		until              *time.Time
	}{
		{"en", "acknowledged", "Acknowledged by Ivan Ivanov at 03:21", nil},
		{"en", "snoozed", "Snoozed by Ivan Ivanov until 07:21", &until},
		{"en", "snoozed", "Snoozed by Ivan Ivanov indefinitely", nil},
		{"en", "resolved", "Resolved at 03:21", nil},
		{"ru", "acknowledged", "Подтвердил(а) Ivan Ivanov в 03:21", nil},
		{"ru", "snoozed", "Отложил(а) Ivan Ivanov до 07:21", &until},
		{"ru", "snoozed", "Отложил(а) Ivan Ivanov без срока", nil},
		{"ru", "resolved", "Закрыта в 03:21", nil},
	} {
		in := DirectInput{Language: tc.lang, PublicID: "DMK7M3QX9P2RTA", Severity: "critical", Number: 123, Title: "title", Link: "url", Route: "Route", Importance: "important"}
		sent, err := DirectMessage(in, fakeKeys{})
		if err != nil {
			t.Fatal(err)
		}
		m := EditedDirectMessage(in, DirectEdit{Status: tc.status, Actor: "Ivan    Ivanov", TimeZone: "Europe/Moscow", At: at, Until: tc.until})
		if !slices.Equal(m.Lines, slices.Insert(sent.Lines, 1, tc.want)) || len(m.Buttons) != 0 {
			t.Errorf("%s %s: %+v", tc.lang, tc.status, m)
		}
	}
}

func TestDirectTextFit(t *testing.T) {
	name := strings.Repeat("я & · 😀", 90)
	in := DirectInput{PublicID: "DMK7M3QX9P2RTA", Language: "ru", Severity: "critical", Number: 321, Link: "https://example.org/my_muster/AG", Step: 2,
		Title: "T" + name, Chain: "C" + name, Route: "R" + name, Team: "U" + name, OnCallTeam: "O" + name, Schedule: "S" + name, Importance: "important"}
	m, err := DirectMessage(in, nil)
	if err != nil {
		t.Fatal(err)
	}
	edit := EditedDirectMessage(in, DirectEdit{Status: "acknowledged", Actor: "A" + name, At: time.Date(2026, 1, 1, 8, 10, 0, 0, time.UTC), TimeZone: "UTC"})
	for _, msg := range []Message{m, edit} {
		fits := func(text string) bool { return len(text) <= 1500 }
		original := strings.Join(msg.Lines, "\n")
		text := msg.DirectText(EscapeMrkdwn, fits)
		if !fits(text) || len(strings.Split(text, "\n")) != 6 || !strings.Contains(text, "#321 "+in.Link+"\nМаршрут R") ||
			!strings.Contains(text, "Шаг 2 цепочки C") || !strings.Contains(text, "Oя") || !strings.Contains(text, "Sя") || !strings.Contains(text, "Uя") ||
			!strings.Contains(text, "\nTя") || strings.Join(msg.Lines, "\n") != original {
			t.Fatalf("shortened %q", text)
		}
		if msg.Lines[1] == edit.Lines[1] && !strings.Contains(text, " в 08:10\n") {
			t.Fatal("edit lost its time")
		}
		if msg.Lines[1] == m.Lines[1] && !strings.HasSuffix(text, m.Lines[5]) {
			t.Fatal("lost the prompt to act")
		}
	}
}

func TestBridgeDirectMessage(t *testing.T) {
	in := DirectInput{PublicID: "DMK7M3QX9P2RTA", Language: "en", Severity: "critical", Number: 4, Title: strings.Repeat("title", 50), Route: strings.Repeat("route", 60), Chain: strings.Repeat("chain", 60), Link: "https://example.org/groups/4", Importance: "important", SnoozeDurations: []int64{14400, 3600, 7200, 1800}}
	m, err := BridgeDirectMessage(in, fakeKeys{}, 3)
	if err != nil || len(m.Buttons) != 3 || m.Buttons[1].Argument != 1 || m.Buttons[2].Argument != 3 || !slices.Equal(m.SnoozeSeconds, []int64{0, 3600, 0, 1800}) {
		t.Fatalf("buttons: %+v, %v", m, err)
	}
	in.SnoozeDurations = m.SnoozeSeconds
	replay, err := BridgeDirectMessage(in, fakeKeys{}, 10)
	if err != nil || !slices.Equal(replay.Buttons, m.Buttons) {
		t.Fatal("added dropped durations on retry")
	}
	for _, message := range []Message{m, EditedDirectMessage(in, DirectEdit{Status: "acknowledged", Actor: "Alice", At: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)})} {
		text, layout := message.DirectLayout(500)
		if len([]rune(text)) > 500 || !strings.Contains(text, EscapeCommonMark(layout.Title)) || len(layout.Title) >= 200 || len(layout.Links) != 1 || layout.Links[0].URL != in.Link || layout.Alerts != nil || layout.Description != "" || layout.Summary != "" {
			t.Fatalf("layout: %+v, text: %s", layout, text)
		}
		if !strings.Contains(text, "<"+in.Link+">") || strings.Count(text, "  \n") != len(message.Lines)-1 {
			t.Fatalf("CommonMark lost the link or hard breaks: %s", text)
		}
		for _, line := range layout.Notices {
			if !strings.Contains(text, EscapeCommonMark(line)) {
				t.Errorf("notice absent: %q", line)
			}
		}
	}
	for _, limit := range []int{0, 1} {
		in.SnoozeDurations = nil
		m, err := BridgeDirectMessage(in, fakeKeys{}, limit)
		if err != nil || len(m.Buttons) != limit || len(m.SnoozeSeconds) != limit || (limit == 0 && len(m.Lines) != 6) {
			t.Fatalf("limit %d: %+v", limit, m)
		}
		body, _ := m.DirectLayout(500)
		if !strings.Contains(body, "<"+in.Link+">") || strings.Count(body, "  \n") != len(m.Lines)-1 {
			t.Fatalf("button limit %d: %s", limit, body)
		}
		if body, _ = m.DirectLayout(len(in.Link)); body != "" {
			t.Fatal("sent a cut autolink")
		}
	}
}
