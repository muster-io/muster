// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/muster-io/muster/internal/buttons"
)

// The step-by-step test of a Destination (C-42.FR-2) walks one Test message through the life of an Alert Group: each
// step is the run's source as that step leaves it — its status, its Alerts, its Owner, its Snooze — rendered as
// delivery renders the Root message and the Thread replies of that lifecycle event, marked "🧪 Test message", with
// buttons whose action ids name the Destination under test, so that a press changes nothing. Nothing is read or stored
// here: the source is the run's, made once by TestSample or TestExample.

// The steps of a test run, in their order (TestRunStepName): each is a valid transition of the step before it.
const (
	StepCreated     = "created"
	StepNewAlert    = "new_alert"
	StepAcknowledge = "acknowledge"
	StepReminder    = "reminder"
	StepTakeover    = "takeover"
	StepSnooze      = "snooze"
	StepResolve     = "resolve"
	StepUnresolve   = "unresolve"
)

// TestRunSteps are the steps of a test run in their order.
var TestRunSteps = []string{StepCreated, StepNewAlert, StepAcknowledge, StepReminder, StepTakeover, StepSnooze,
	StepResolve, StepUnresolve}

// DefaultTestSnooze is the Snooze of the step snooze when the Destination's button set names no Snooze duration.
const DefaultTestSnooze = time.Hour

// TestPeople are who the steps of a run name: Runner, the display name of the person who runs it, or the name of the
// Service account whose token does. A Service account is never an Owner (C-04.FR-2), so for it the example people
// acknowledge and take over.
type TestPeople struct {
	Runner         string
	ServiceAccount bool
}

// Owner is who acknowledges in the step acknowledge, in lang: the person who runs the test, or "Example person".
func (p TestPeople) Owner(lang string) string {
	if p.ServiceAccount {
		return T(lang, "test.examplePerson", nil)
	}
	return p.Runner
}

// Taker is who takes over in the step takeover, in lang: "Example person", or "Second example person" when the first
// is already the Owner.
func (p TestPeople) Taker(lang string) string {
	if p.ServiceAccount {
		return T(lang, "test.secondExamplePerson", nil)
	}
	return T(lang, "test.examplePerson", nil)
}

// TestSnooze is the Snooze of the step snooze for the button set of src (C-42.FR-2): its first Snooze duration — the
// first item with one, or with every button the Route's first — and DefaultTestSnooze without one.
func TestSnooze(src *Source) time.Duration {
	set := src.Buttons
	switch {
	case set == nil || set.All:
		if len(src.Route.SnoozeDurations) > 0 && src.Route.SnoozeDurations[0] > 0 {
			return time.Duration(src.Route.SnoozeDurations[0]) * time.Second
		}
	default:
		for _, it := range set.Items {
			if it.Button == buttons.ItemSnooze && it.SnoozeSeconds > 0 {
				return time.Duration(it.SnoozeSeconds) * time.Second
			}
		}
	}
	return DefaultTestSnooze
}

// TestStepSource is the Alert Group of the step of a run from base, its source, at now on the business clock, with the
// Severity level severity: one firing Alert at created, two from new_alert on — the source's second, or a copy of its
// first under another value of its Instance label — acknowledged by the Owner, reminded, taken over by the Taker,
// snoozed by the Runner for TestSnooze, resolved by the Runner, and firing again without an Owner at unresolve. It
// names nobody by an Account link, so that nothing of it can render as a Mention, and base is left as it is.
func TestStepSource(base *Source, step string, p TestPeople, severity string, now time.Time) (*Source, error) {
	n := slices.Index(TestRunSteps, step)
	if n < 0 {
		return nil, fmt.Errorf("no step %q of a test run", step)
	}
	src := *base
	lang := language(src.Route.Language)
	src.SeverityLevel = severity
	src.FooterUsers, src.Assignees, src.ChainsStopped, src.Unclaimed = nil, nil, false, false
	// Each step simulates a group living on its own. An attachment of the source would hide its buttons.
	src.AttachedTo, src.AttachedNumbers, src.AttachedCount, src.ResolvedWith = nil, nil, 0, 0
	src.ReopenCount, src.ResolveReason, src.ResolvedByKind = 0, "", ""
	src.Owner, src.SnoozedBy, src.ResolvedBy, src.SnoozeUntil, src.SnoozeNoEnd = "", "", "", nil, false
	first, second := testAlerts(base, now)
	src.Alerts = []SourceAlert{first}
	if n > 0 {
		src.Alerts = append(src.Alerts, second)
	}
	src.TotalAlerts, src.FiringCount = int64(len(src.Alerts)), int64(len(src.Alerts))
	src.CommonLabels = commonLabels(src.Alerts)
	src.Status = ColourFiring
	switch step {
	case StepAcknowledge, StepReminder:
		src.Status, src.Owner = ColourAcknowledged, p.Owner(lang)
	case StepTakeover:
		src.Status, src.Owner = ColourAcknowledged, p.Taker(lang)
	case StepSnooze:
		until := now.Add(TestSnooze(base)).UTC()
		src.Status, src.SnoozedBy, src.SnoozeUntil = ColourSnoozed, p.Runner, &until
	case StepResolve:
		src.Status, src.ResolvedBy, src.ResolvedByKind = ColourResolved, p.Runner, "user"
	}
	return &src, nil
}

// testAlerts are the two Alerts of a run's steps: the source's first two, the second a copy of the first, started at
// now, under another value of its first Instance label — or of instance — when the source has one Alert, and an Alert
// of the common labels when it has none.
func testAlerts(base *Source, now time.Time) (SourceAlert, SourceAlert) {
	var first SourceAlert
	if len(base.Alerts) > 0 {
		first = base.Alerts[0]
	} else {
		first = SourceAlert{Fingerprint: "test-1", Labels: maps.Clone(base.CommonLabels), StartsAt: base.StartedAt}
	}
	first.Firing, first.EndsAt = true, nil
	if len(base.Alerts) > 1 {
		second := base.Alerts[1]
		second.Firing, second.EndsAt = true, nil
		return first, second
	}
	second := first
	second.Fingerprint, second.StartsAt = first.Fingerprint+"-2", now.UTC()
	second.Labels = maps.Clone(first.Labels)
	if second.Labels == nil {
		second.Labels = map[string]string{}
	}
	label := "instance"
	for _, l := range base.InstanceLabels {
		if _, ok := first.Labels[l]; ok {
			label = l
			break
		}
	}
	second.Labels[label] += "-2"
	return first, second
}

// commonLabels are the labels every Alert has with the same value.
func commonLabels(alerts []SourceAlert) map[string]string {
	if len(alerts) == 0 {
		return map[string]string{}
	}
	out := maps.Clone(alerts[0].Labels)
	for _, a := range alerts[1:] {
		for k, v := range out {
			if a.Labels[k] != v {
				delete(out, k)
			}
		}
	}
	return out
}

// TestStepMessages are what the step of a run renders: its Root message, with the buttons the Destination's set shows
// for its status (C-28.FR-8), and its Thread reply — the new Alert, the Reminder with "Still on it" and "Unack", or the
// Takeover — nil for the other steps. Delivery's plan of the step says which of them it sends.
type TestStepMessages struct {
	Root  Message
	KeyID string
	Reply *Message
}

// TestStep renders the step of src, a Source of TestStepSource, in markup as the test of the Destination destination
// sends it: both messages marked as test messages in the language of src's Route (C-42.FR-11), and every button
// signed with the subject test, naming destination, so that its presses change nothing (C-16.FR-3); without a Keyring
// or a destination they are unsigned. p names the Owner of the Reminder and the Taker of the Takeover.
func (r *Renderer) TestStep(src *Source, step string, p TestPeople, markup Markup, destination string) TestStepMessages {
	root := r.TestRoot(src, markup, destination)
	out := TestStepMessages{Root: root.Message, KeyID: root.KeyID}
	lang := language(src.Route.Language)
	var lines []string
	var btns []Button
	switch step {
	case StepNewAlert:
		lines = append([]string{T(lang, "reply.alertsAdded", Args{"count": "1"})}, alertLine(src,
			src.Alerts[len(src.Alerts)-1]))
	case StepReminder:
		lines = []string{T(lang, "reply.reminder", Args{"user": Value(src.Owner)})}
		btns = r.testButtons(lang, destination, buttons.CommandStillOnIt, buttons.CommandUnacknowledge)
	case StepTakeover:
		lines = []string{T(lang, "reply.takeover", Args{"user": Value(p.Taker(lang))})}
	default:
		return out
	}
	if btns == nil {
		btns = []Button{}
	}
	out.Reply = &Message{Kind: KindReply, Language: lang, TimeZone: src.TimeZone, Colour: src.Status,
		Lines: append([]string{TestMark(lang)}, lines...), Buttons: btns}
	return out
}

// alertLine is the line of a new Alert in its Thread reply: its labels that are neither excluded nor common, as
// "name: value", or its alertname without any.
func alertLine(src *Source, a SourceAlert) string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(a.Labels)) {
		if slices.Contains(excludedLabels, name) || src.CommonLabels[name] == a.Labels[name] {
			continue
		}
		parts = append(parts, Value(name)+": "+Value(a.Labels[name]))
	}
	if len(parts) == 0 {
		parts = []string{Value(a.Labels["alertname"])}
	}
	return "• " + strings.Join(parts, ", ")
}

// testButtons are the buttons of the commands of a Thread reply of a test, labelled in lang and signed with the
// subject test naming destination when it and the Keyring are there.
func (r *Renderer) testButtons(lang, destination string, commands ...string) []Button {
	out := make([]Button, 0, len(commands))
	for _, cmd := range commands {
		b := Button{Command: cmd, Label: buttonLabel(lang, buttons.Button{Command: cmd}, nil)}
		if destination != "" && r.keys != nil {
			id, kid, err := buttons.Sign(r.keys, buttons.Action{Subject: buttons.SubjectTest, PublicID: destination,
				Command: cmd})
			if err == nil {
				b.ActionID, b.KeyID = id, kid
			}
		}
		out = append(out, b)
	}
	return out
}

// WouldMentionLine is the line a Loud step of a test writes instead of its Mentions (C-42.FR-4): "Would mention:"
// and the names, made safe, as plain text in lang, which an adapter escapes for its markup; empty without names.
func WouldMentionLine(lang string, names []string) string {
	if len(names) == 0 {
		return ""
	}
	safe := make([]string, len(names))
	for i, n := range names {
		safe[i] = Value(n)
	}
	return T(language(lang), "test.wouldMention", Args{"names": strings.Join(safe, ", ")})
}

// TestStepNumber is the place of step among the steps of a run, from 1; 0 for no step.
func TestStepNumber(step string) int { return slices.Index(TestRunSteps, step) + 1 }

// TestStepName is the step at place n among the steps of a run, from 1; empty past the last.
func TestStepName(n int) string {
	if n < 1 || n > len(TestRunSteps) {
		return ""
	}
	return TestRunSteps[n-1]
}
