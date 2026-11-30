// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package routing

import (
	"slices"
	"testing"

	"github.com/muster-io/muster/internal/mentions"
)

// TestProfilesLoudAndQuiet is C-36.FR-8 and AC-1: Paging makes all seven Loud events Loud, in the order of the PRD,
// which is that of mentions.Events, and Informational only new_alert_group; neither removes the acknowledgement on new
// Alerts; each call returns fresh copies.
func TestProfilesLoudAndQuiet(t *testing.T) {
	ps := Profiles()
	seven := []string{"new_alert_group", "new_alerts", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent",
		"storm_started"}
	if p := ps[0].Policy; ps[0].ID != ProfilePaging || !slices.Equal(p.LoudEvents, seven) ||
		!slices.Equal(p.LoudEvents, mentions.Events) || p.NewAlertsRemoveAck {
		t.Errorf("paging %v %v", p.LoudEvents, p.NewAlertsRemoveAck)
	}
	if p := ps[1].Policy; ps[1].ID != ProfileInformational ||
		!slices.Equal(p.LoudEvents, []string{"new_alert_group"}) || p.NewAlertsRemoveAck {
		t.Errorf("informational %v %v", p.LoudEvents, p.NewAlertsRemoveAck)
	}
	ps[0].Policy.LoudEvents[0] = "changed"
	ps[1].Policy.LoudEvents[0] = "changed"
	if again := Profiles(); again[0].Policy.LoudEvents[0] != "new_alert_group" ||
		again[1].Policy.LoudEvents[0] != "new_alert_group" || mentions.Events[0] != "new_alert_group" {
		t.Error("a caller changed a built-in profile or mentions.Events")
	}
	if d := paging().Policy; !slices.Equal(d.LoudEvents, seven) || d.NewAlertsRemoveAck {
		t.Errorf("the Default route's profile %v %v", d.LoudEvents, d.NewAlertsRemoveAck)
	}
}
