// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"slices"
	"strings"
	"testing"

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
