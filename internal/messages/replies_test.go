// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package messages

import (
	"errors"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/messages/dbgen"
)

// TestNewAlertsRemoveAckReply is C-36.FR-6 for the Thread reply: new Alerts that removed the acknowledgement — a reply
// that mentions the Owner, whose entry changed the status from acknowledged — say so first, naming the Owner they
// removed, then list the new Alerts as any new-Alert reply does, in the language of the Route. A reply of new Alerts
// that does not mention the Owner never reads its entry, and one whose entry changed no status lists only the Alerts.
func TestNewAlertsRemoveAckReply(t *testing.T) {
	f := &fakeQueries{group: source("firing", 3)}
	r := withFake(t, f)
	reply := func(lang string, mentions ...string) (string, error) {
		t.Helper()
		f.group.Route.Language = lang
		m, err := r.Reply(t.Context(), nil, 9, ReplyInput{Event: EventAlertsAdded, Seq: 4,
			Fingerprints: []string{"fp1", "fp2", "fp3"}, Listed: 2, Mentions: mentions})
		return strings.Join(m.Lines, "\n"), err
	}
	f.entry = dbgen.GetReplyEntryRow{Reason: "New Alerts arrived", OwnerName: "alice", FromStatus: "acknowledged"}
	got, err := reply("en", "owner", "new_alerts")
	if want := "New Alerts arrived; the acknowledgement of alice is removed\n" +
		"New alerts (3):\n• pod: p1\n• pod: p2\n…and 1 more — open in Muster"; err != nil || got != want {
		t.Errorf("en %q %v, want %q", got, err, want)
	}
	got, err = reply("ru", "owner")
	if want := "Пришли новые алерты; подтверждение снято с alice\n" +
		"Новые алерты (3):\n• pod: p1\n• pod: p2\n…и ещё 1 — смотрите в Muster"; err != nil || got != want {
		t.Errorf("ru %q %v, want %q", got, err, want)
	}
	// An entry that changed no status is no removal, whatever its reason.
	f.entry = dbgen.GetReplyEntryRow{Reason: "New Alerts arrived", OwnerName: "alice"}
	if got, err := reply("en", "owner"); err != nil || strings.Contains(got, "acknowledgement") ||
		!strings.HasPrefix(got, "New alerts (3):") {
		t.Errorf("an entry without a status change %q %v", got, err)
	}
	// Without the Owner's Mention the entry is not read; with it, a failed read is returned.
	f.fail = map[string]error{"GetReplyEntry": errBoom}
	if got, err := reply("en", "new_alerts"); err != nil || !strings.HasPrefix(got, "New alerts (3):") {
		t.Errorf("new alerts without the owner's mention %q %v", got, err)
	}
	if _, err := reply("en"); err != nil {
		t.Errorf("quiet new alerts %v", err)
	}
	if _, err := reply("en", "owner", "new_alerts"); !errors.Is(err, errBoom) {
		t.Errorf("a failed read of the removal = %v", err)
	}
}
