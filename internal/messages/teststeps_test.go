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

// TestTestStepSources is C-42.FR-2: the eight sources of a run in their order, each a valid transition of the one
// before — firing with one Alert, a second Alert, acknowledged by the person who runs the test, reminded, taken over by
// "Example person", snoozed for the first Snooze duration, resolved by the person and firing again without an Owner —
// with the run's Severity level and nobody named by an Account link; the source is left as it is.
func TestTestStepSources(t *testing.T) {
	base := source("resolved", 3)
	base.Owner, base.ReopenCount, base.Unclaimed = "Old owner", 4, true
	base.Assignees = []SourceAssignee{{ID: 1, Name: "ivan"}}
	now := t0.Add(time.Hour)
	p := TestPeople{Runner: "Anna"}
	want := []struct {
		status, owner, snoozedBy, resolvedBy string
		alerts                               int
	}{
		{ColourFiring, "", "", "", 1}, {ColourFiring, "", "", "", 2},
		{ColourAcknowledged, "Anna", "", "", 2}, {ColourAcknowledged, "Anna", "", "", 2},
		{ColourAcknowledged, "Example person", "", "", 2}, {ColourSnoozed, "", "Anna", "", 2},
		{ColourResolved, "", "", "Anna", 2}, {ColourFiring, "", "", "", 2},
	}
	if len(TestRunSteps) != len(want) {
		t.Fatalf("%d steps", len(TestRunSteps))
	}
	allowed := map[string][]string{ColourFiring: {ColourFiring, ColourAcknowledged},
		ColourAcknowledged: {ColourAcknowledged, ColourSnoozed}, ColourSnoozed: {ColourResolved},
		ColourResolved: {ColourFiring}}
	prev := ""
	for i, step := range TestRunSteps {
		src, err := TestStepSource(base, step, p, "info", now)
		if err != nil {
			t.Fatal(err)
		}
		w := want[i]
		if src.Status != w.status || src.Owner != w.owner || src.SnoozedBy != w.snoozedBy ||
			src.ResolvedBy != w.resolvedBy || len(src.Alerts) != w.alerts || src.TotalAlerts != int64(w.alerts) ||
			src.FiringCount != int64(w.alerts) || src.SeverityLevel != "info" {
			t.Errorf("%s: %+v", step, src)
		}
		if prev != "" && !slices.Contains(allowed[prev], src.Status) {
			t.Errorf("%s: %s after %s is no transition", step, src.Status, prev)
		}
		prev = src.Status
		if src.Assignees != nil || src.FooterUsers != nil || src.Unclaimed || src.ReopenCount != 0 {
			t.Errorf("%s names people or notices: %+v", step, src)
		}
		if TestStepNumber(step) != i+1 || TestStepName(i+1) != step {
			t.Errorf("%s: number %d, name %q", step, TestStepNumber(step), TestStepName(i+1))
		}
		for _, a := range src.Alerts {
			if !a.Firing || a.EndsAt != nil {
				t.Errorf("%s: alert %+v", step, a)
			}
		}
	}
	snoozed, _ := TestStepSource(base, StepSnooze, p, "info", now)
	if want := now.Add(time.Hour); snoozed.SnoozeUntil == nil || !snoozed.SnoozeUntil.Equal(want) {
		t.Errorf("snoozed until %v, want %v", snoozed.SnoozeUntil, want)
	}
	resolved, _ := TestStepSource(base, StepResolve, p, "info", now)
	if resolved.ResolvedByKind != "user" {
		t.Errorf("resolved by %q", resolved.ResolvedByKind)
	}
	if base.Status != "resolved" || base.Owner != "Old owner" || len(base.Alerts) != 3 {
		t.Errorf("the source changed: %+v", base)
	}
	if _, err := TestStepSource(base, "press", p, "info", now); err == nil {
		t.Error("an unknown step made a source")
	}
	if TestStepNumber("press") != 0 || TestStepName(0) != "" || TestStepName(9) != "" {
		t.Error("an unknown step has a place")
	}
}

// TestTestStepAlerts: the second Alert is the source's second, or a copy of its only one under another value of its
// first Instance label, of instance without one, started at the step; a source without Alerts gets one of its common
// labels.
func TestTestStepAlerts(t *testing.T) {
	now := t0.Add(time.Hour)
	two, _ := TestStepSource(source("firing", 3), StepNewAlert, TestPeople{Runner: "Anna"}, "critical", now)
	if two.Alerts[0].Fingerprint != "fp1" || two.Alerts[1].Fingerprint != "fp2" || !two.Alerts[1].Firing {
		t.Errorf("alerts %+v", two.Alerts)
	}
	if _, ok := two.CommonLabels["pod"]; ok || two.CommonLabels["namespace"] != "shop" {
		t.Errorf("common labels %v", two.CommonLabels)
	}
	one := source("firing", 1)
	copied, _ := TestStepSource(one, StepNewAlert, TestPeople{Runner: "Anna"}, "critical", now)
	if a := copied.Alerts[1]; a.Fingerprint != "fp1-2" || a.Labels["pod"] != "p1-2" || !a.StartsAt.Equal(now) ||
		one.Alerts[0].Labels["pod"] != "p1" {
		t.Errorf("copied %+v, source %+v", a, one.Alerts[0])
	}
	plain := source("firing", 1)
	plain.InstanceLabels = []string{"node"}
	c, _ := TestStepSource(plain, StepNewAlert, TestPeople{Runner: "Anna"}, "critical", now)
	if c.Alerts[1].Labels["instance"] != "-2" {
		t.Errorf("without an instance label %+v", c.Alerts[1].Labels)
	}
	none := source("firing", 0)
	n, _ := TestStepSource(none, StepCreated, TestPeople{Runner: "Anna"}, "critical", now)
	if len(n.Alerts) != 1 || n.Alerts[0].Labels["alertname"] != "PodDown" || !n.Alerts[0].Firing {
		t.Errorf("without alerts %+v", n.Alerts)
	}
}

// TestTestStepServiceAccount is C-42.FR-2 for a Service account, which is never an Owner: "Example person"
// acknowledges and "Second example person" takes over, in the language of the Route.
func TestTestStepServiceAccount(t *testing.T) {
	p := TestPeople{Runner: "ci", ServiceAccount: true}
	ack, _ := TestStepSource(source("firing", 2), StepAcknowledge, p, "critical", t0)
	takeover, _ := TestStepSource(source("firing", 2), StepTakeover, p, "critical", t0)
	snoozed, _ := TestStepSource(source("firing", 2), StepSnooze, p, "critical", t0)
	if ack.Owner != "Example person" || takeover.Owner != "Second example person" || snoozed.SnoozedBy != "ci" {
		t.Errorf("owners %q, %q, snoozed by %q", ack.Owner, takeover.Owner, snoozed.SnoozedBy)
	}
	ru := source("firing", 2)
	ru.Route.Language = LanguageRussian
	ack, _ = TestStepSource(ru, StepAcknowledge, p, "critical", t0)
	if ack.Owner != "Пример человека" || p.Taker(LanguageRussian) != "Второй пример человека" {
		t.Errorf("russian %q %q", ack.Owner, p.Taker(LanguageRussian))
	}
	person := TestPeople{Runner: "Anna"}
	if person.Owner(LanguageEnglish) != "Anna" || person.Taker(LanguageEnglish) != "Example person" {
		t.Errorf("person %q %q", person.Owner(LanguageEnglish), person.Taker(LanguageEnglish))
	}
}

// TestTestSnooze: the first Snooze duration of the Destination's button set, the Route's first with every button,
// and 1 hour without one.
func TestTestSnooze(t *testing.T) {
	src := source("firing", 1)
	cases := []struct {
		set       *buttons.Set
		durations []int64
		want      time.Duration
	}{
		{nil, []int64{1800, 3600}, 30 * time.Minute},
		{&buttons.Set{All: true}, nil, time.Hour},
		{&buttons.Set{Items: []buttons.Item{{Button: buttons.ItemAcknowledge},
			{Button: buttons.ItemSnoozePreset, Preset: buttons.PresetTomorrow},
			{Button: buttons.ItemSnooze, SnoozeSeconds: 14400}, {Button: buttons.ItemSnooze, SnoozeSeconds: 600}}},
			[]int64{600}, 4 * time.Hour},
		{&buttons.Set{Items: []buttons.Item{{Button: buttons.ItemResolve}}}, []int64{600}, time.Hour},
	}
	for i, c := range cases {
		src.Buttons, src.Route.SnoozeDurations = c.set, c.durations
		if got := TestSnooze(src); got != c.want {
			t.Errorf("case %d: %v, want %v", i, got, c.want)
		}
	}
}

// TestTestStepMessages is C-42.FR-2, FR-5 and FR-11: each step's Root message shows the buttons of its status from the
// Destination's set, signed for the test of the Destination; new_alert, reminder and takeover add a Thread reply
// marked as a test message — the new Alert, the Reminder to the Owner with "Still on it" and "Unack", the Takeover by
// "Example person" — in the language of the Route, and the other steps none.
func TestTestStepMessages(t *testing.T) {
	r := newRenderer(t)
	p := TestPeople{Runner: "Anna"}
	set := &buttons.Set{Items: []buttons.Item{{Button: buttons.ItemAcknowledge}}}
	base := source("firing", 2)
	base.Buttons = set
	wantRoot := map[string][]string{StepCreated: {buttons.CommandAcknowledge},
		StepNewAlert: {buttons.CommandAcknowledge}, StepAcknowledge: {buttons.CommandUnacknowledge},
		StepReminder: {buttons.CommandUnacknowledge}, StepTakeover: {buttons.CommandUnacknowledge},
		StepSnooze: {buttons.CommandAcknowledge, buttons.CommandUnsnooze}, StepResolve: {},
		StepUnresolve: {buttons.CommandAcknowledge}}
	replies := map[string]string{
		StepNewAlert: "🧪 Test message\nNew alerts (1):\n• pod: p2",
		StepReminder: "🧪 Test message\nReminder: Anna, are you still on it?",
		StepTakeover: "🧪 Test message\nExample person took over this Alert Group.",
	}
	for _, step := range TestRunSteps {
		src, _ := TestStepSource(base, step, p, "critical", t0)
		m := r.TestStep(src, step, p, MarkupMarkdown, "DSAAAAAAAAAAA1")
		var cmds []string
		for _, b := range m.Root.Buttons {
			cmds = append(cmds, b.Command)
			a, err := buttons.Verify(fakeKeys{}, b.ActionID, b.KeyID)
			if err != nil || a.Subject != buttons.SubjectTest || a.PublicID != "DSAAAAAAAAAAA1" {
				t.Errorf("%s: button %+v: %+v %v", step, b, a, err)
			}
		}
		if !slices.Equal(cmds, wantRoot[step]) || m.Root.Colour != src.Status {
			t.Errorf("%s: root buttons %v, colour %s", step, cmds, m.Root.Colour)
		}
		want, ok := replies[step]
		switch {
		case !ok && m.Reply != nil:
			t.Errorf("%s: a reply %+v", step, m.Reply)
		case ok && (m.Reply == nil || strings.Join(m.Reply.Lines, "\n") != want || m.Reply.Kind != KindReply):
			t.Errorf("%s: reply %+v, want %q", step, m.Reply, want)
		}
	}
	src, _ := TestStepSource(base, StepReminder, p, "critical", t0)
	reminder := r.TestStep(src, StepReminder, p, MarkupMarkdown, "DSAAAAAAAAAAA1").Reply
	var labels []string
	for _, b := range reminder.Buttons {
		labels = append(labels, b.Label)
		a, err := buttons.Verify(fakeKeys{}, b.ActionID, b.KeyID)
		if err != nil || a.Subject != buttons.SubjectTest || a.PublicID != "DSAAAAAAAAAAA1" || a.Command != b.Command {
			t.Errorf("reminder button %+v: %+v %v", b, a, err)
		}
	}
	if !slices.Equal(labels, []string{"Still on it", "Unack"}) {
		t.Errorf("reminder buttons %v", labels)
	}
	unsigned := r.TestStep(src, StepReminder, p, MarkupMarkdown, "").Reply
	if unsigned.Buttons[0].ActionID != "" || len(unsigned.Buttons) != 2 {
		t.Errorf("unsigned %+v", unsigned.Buttons)
	}
	ru := source("firing", 2)
	ru.Route.Language = LanguageRussian
	src, _ = TestStepSource(ru, StepTakeover, p, "critical", t0)
	m := r.TestStep(src, StepTakeover, p, MarkupMarkdown, "DSAAAAAAAAAAA1")
	if m.Reply.Lines[0] != "🧪 Тестовое сообщение" || m.Root.Language != LanguageRussian ||
		m.Root.Buttons[0].Label != "Снять подтверждение" {
		t.Errorf("russian %+v, buttons %+v", m.Reply.Lines, m.Root.Buttons)
	}
	single := source("firing", 1)
	single.CommonLabels = map[string]string{}
	single.Alerts[0].Labels = map[string]string{"alertname": "Lone"}
	single.InstanceLabels = nil
	src, _ = TestStepSource(single, StepNewAlert, p, "critical", t0)
	if got := r.TestStep(src, StepNewAlert, p, MarkupMarkdown, "").Reply.Lines[2]; got != "• instance: -2" {
		t.Errorf("new alert line %q", got)
	}
}

// TestWouldMentionLine is C-42.FR-4: the names after "Would mention:" as plain text with every @ neutralized, in the
// language of the Route, and no line without names.
func TestWouldMentionLine(t *testing.T) {
	if got := WouldMentionLine(LanguageEnglish, []string{"devops", "ivan", "@olga"}); got !=
		"Would mention: devops, ivan, @"+zeroWidthSpace+"olga" {
		t.Errorf("line %q", got)
	}
	if got := WouldMentionLine(LanguageRussian, []string{"devops"}); got != "Упомянуло бы: devops" {
		t.Errorf("russian %q", got)
	}
	if got := WouldMentionLine(LanguageEnglish, nil); got != "" {
		t.Errorf("nobody %q", got)
	}
}

func TestTestStepWithoutAttachments(t *testing.T) {
	for _, kind := range []string{"attached", "main", "resolved with"} {
		t.Run(kind, func(t *testing.T) {
			base := source("firing", 2)
			switch kind {
			case "attached":
				base.AttachedTo = &MainRef{Number: 12, Title: "Latency"}
			case "main":
				base.AttachedNumbers, base.AttachedCount = []int64{21}, 1
			case "resolved with":
				base.Status, base.ResolvedWith = ColourResolved, 12
			}
			original := *base
			for _, step := range TestRunSteps {
				src, err := TestStepSource(base, step, TestPeople{Runner: "Anna"}, "warning", t0)
				if err != nil {
					t.Fatal(err)
				}
				if src.AttachedTo != nil || src.AttachedNumbers != nil || src.AttachedCount != 0 || src.ResolvedWith != 0 {
					t.Fatalf("%s inherited the source's attachment", step)
				}
			}
			if base.AttachedTo != original.AttachedTo || !slices.Equal(base.AttachedNumbers, original.AttachedNumbers) ||
				base.AttachedCount != original.AttachedCount || base.ResolvedWith != original.ResolvedWith {
				t.Error("the source changed")
			}
		})
	}
}
