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

func TestBridgePages(t *testing.T) {
	for _, tc := range []struct {
		raw           string
		inbound, want bool
	}{
		{"", true, false},
		{"bad", true, false},
		{`{"capabilities":{"direct_messages":{"bot_can_start":true}}}`, true, false},
		{`{"capabilities":{"direct_messages":{"bot_can_start":true,"Pages":true}}}`, true, false},
		{`{"capabilities":{"direct_messages":{"bot_can_start":true,"pages":false,"Pages":true}}}`, true, false},
		{`{"capabilities":{"direct_messages":{"bot_can_start":true,"Pages":false,"pages":true}}}`, false, true},
		{`{"capabilities":{"direct_messages":{"bot_can_start":false,"BOT_CAN_START":true,"pages":true}}}`, false, false},
		{`{"capabilities":{"Direct_messages":{"bot_can_start":true,"pages":true}}}`, true, false},
		{`{"capabilities":{},"Capabilities":{"direct_messages":{"bot_can_start":true,"pages":true}}}`, true, false},
		{`{"roles":["gateway"],"Roles":["messenger"],"capabilities":{"direct_messages":{"bot_can_start":true,"pages":true}}}`, true, false},
		{`{"roles":["messenger"],"Roles":["gateway"],"capabilities":{"direct_messages":{"bot_can_start":true,"pages":true,"Pages":false}}}`, false, true},
		{`{"capabilities":{"direct_messages":{"bot_can_start":true,"pages":true}}}`, false, true},
		{`{"capabilities":{"direct_messages":{"bot_can_start":false,"pages":true}}}`, false, false},
		{`{"capabilities":{"direct_messages":{"bot_can_start":false,"pages":true}}}`, true, true},
		{`{"roles":["gateway"],"capabilities":{"direct_messages":{"bot_can_start":true,"pages":true}}}`, true, false},
		{`{"roles":["gateway","messenger"],"capabilities":{"direct_messages":{"bot_can_start":true,"pages":true}}}`, false, true},
	} {
		link := &DirectLink{Messenger: "bridge", BridgePages: BridgePages([]byte(tc.raw), tc.inbound)}
		if got := Qualify(link, true); (got == "") != tc.want {
			t.Errorf("%+v: %s", tc, got)
		}
	}
}
