// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package notificationrules

import "testing"

func TestQualify(t *testing.T) {
	for _, tc := range []struct {
		link *DirectLink
		want string
	}{
		{nil, "account_link_deleted"},
		{&DirectLink{Messenger: "telegram"}, ""},
		{&DirectLink{Messenger: "mattermost"}, ""},
		{&DirectLink{Messenger: "slack"}, ""},
		{&DirectLink{Messenger: "bridge"}, "bridge_no_direct_messages"},
		{&DirectLink{Messenger: "bridge", ConnectionDeleted: true}, "connection_deleted"},
		{&DirectLink{Messenger: "slack", ConnectionDeleted: true}, "connection_deleted"},
	} {
		if got := Qualify(tc.link, true); got != tc.want {
			t.Errorf("Qualify(%+v) = %q, want %q", tc.link, got, tc.want)
		}
		if got := Qualify(tc.link, false); got != "direct_messages_disabled" {
			t.Errorf("disabled, Qualify(%+v) = %q", tc.link, got)
		}
	}
}
