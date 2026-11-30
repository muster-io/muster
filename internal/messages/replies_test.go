// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/messages/dbgen"
)

// TestNewAlertsRemoveAckReply is C-36.FR-6 for the Thread reply: new Alerts that removed the acknowledgement say so
// first, naming the Owner they removed, then list the new Alerts as any new-Alert reply does, in the language of the
// Route; new Alerts of an Alert Group firing, or acknowledged without a removal, list only the Alerts.
func TestNewAlertsRemoveAckReply(t *testing.T) {
	f := &fakeQueries{group: source("firing", 3)}
	r := withFake(t, f)
	reply := func(lang string) string {
		t.Helper()
		f.group.Route.Language = lang
		m, err := r.Reply(t.Context(), nil, 9, ReplyInput{Event: EventAlertsAdded, Seq: 4,
			Fingerprints: []string{"fp1", "fp2", "fp3"}, Listed: 2})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(m.Lines, "\n")
	}
	f.entry = dbgen.GetReplyEntryRow{Reason: ReasonNewAlerts, OwnerName: "alice"}
	if got, want := reply("en"), "New Alerts arrived; the acknowledgement of alice is removed\n"+
		"New alerts (3):\n• pod: p1\n• pod: p2\n…and 1 more — open in Muster"; got != want {
		t.Errorf("en %q, want %q", got, want)
	}
	if got, want := reply("ru"), "Пришли новые алерты; подтверждение alice снято\n"+
		"Новые алерты (3):\n• pod: p1\n• pod: p2\n…и ещё 1 — смотрите в Muster"; got != want {
		t.Errorf("ru %q, want %q", got, want)
	}
	f.entry = dbgen.GetReplyEntryRow{OwnerName: "alice"}
	if got := reply("en"); strings.Contains(got, "acknowledgement") || !strings.HasPrefix(got, "New alerts (3):") {
		t.Errorf("new alerts without a removal %q", got)
	}
}
