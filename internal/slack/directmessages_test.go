// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

func TestSendDirect(t *testing.T) {
	e := newAdapterEnv(t)
	target := e.targets.byID[destAlerts]
	conns := &linkConns{conn: Conn{ID: target.ConnectionID, PublicID: target.ConnectionPublicID, Client: target.Client}}
	a := &Adapter{Conns: conns}
	msg, err := messages.DirectMessage(messages.DirectInput{PublicID: directID, Title: "Payments <@ALICE>", Link: "https://example.org/my_muster/alert-groups/AG", SnoozeDurations: []int64{3600, 14400}}, newPressKeys())
	if err != nil {
		t.Fatal(err)
	}
	c := delivery.Call{Class: outbound.ClassDelivery}
	m := delivery.DirectContent{ConnectionPublicID: target.ConnectionPublicID, Account: fakeslack.UserAlice, Message: msg}
	send := func() delivery.DirectOutcome { return a.SendDirect(t.Context(), c, m) }
	out := send()
	if out.Kind != delivery.OutcomeOK || out.ChatID != fakeslack.DMChannel(m.Account) || out.MessageID == "" {
		t.Fatal(out.Kind)
	}
	m.ChatID, m.MessageID = out.ChatID, out.MessageID
	chats := func() []fakeslack.Message { return e.fake.DirectMessages(fakeslack.AppB, m.Account) }
	if len(chats()) != 1 || chats()[0].TS != m.MessageID || !strings.Contains(string(chats()[0].Blocks), "static_select") ||
		!strings.Contains(string(chats()[0].Blocks), "Acknowledge") || strings.Contains(chats()[0].Text, "<@") || !strings.Contains(chats()[0].Text, "example.org/my_muster") || e.bodies(t, "chat.postMessage")[0]["channel"] != m.Account {
		t.Fatal("wrong private message")
	}
	m.Message.Lines = []string{"Acknowledged"}
	edit := func() delivery.DirectOutcome { return a.EditDirect(t.Context(), c, m) }
	if got := edit(); got.Kind != delivery.OutcomeOK || len(chats()[0].Edits) != 1 || strings.Contains(string(chats()[0].Blocks), "actions") || chats()[0].Text != "Acknowledged" {
		t.Fatal("wrong edit")
	}
	for method, call := range map[string]func() delivery.DirectOutcome{"chat.postMessage": send, "chat.update": edit} {
		e.fault(t, method, 429, 9, "")
		if got := call(); got.Kind != delivery.OutcomeRetryAfter || got.RetryAfter != 9*time.Second || got.Scope != delivery.ScopeConnection || got.Error != "" {
			t.Fatal(method)
		}
	}
	for _, tc := range []struct {
		code, reason string
		kind         delivery.OutcomeKind
	}{
		{"messages_tab_disabled", groups.PageDirectMessagesNotAccepted, delivery.OutcomeFatal},
		{"cannot_dm_bot", groups.PageDirectMessagesNotAccepted, delivery.OutcomeFatal},
		{"user_not_found", groups.PageAccountUnavailable, delivery.OutcomeFatal},
		{"channel_not_found", groups.PageAccountUnavailable, delivery.OutcomeFatal},
		{"user_deactivated", groups.PageAccountUnavailable, delivery.OutcomeFatal},
		{"account_inactive", groups.PageDirectRefused, delivery.OutcomeFatal},
		{"internal_error", "", delivery.OutcomeTransient},
		{m.Account, "", delivery.OutcomeUnknown},
	} {
		e.fault(t, "chat.postMessage", 200, 0, `{"ok":false,"error":"`+tc.code+`"}`)
		if got := send(); got.Kind != tc.kind || got.Reason != tc.reason || got.Error != "" {
			t.Errorf("got %s %s", got.Kind, got.Reason)
		}
	}
	e.fault(t, "chat.postMessage", 200, 0, `{"ok":true,"channel":"CABC","ts":"123"}`)
	if send().Kind != delivery.OutcomeUnknown {
		t.Fatal("accepted a channel")
	}
	if !e.fake.Delete(fakeslack.AppB, m.ChatID, m.MessageID) || edit().Kind != delivery.OutcomeUnknown || len(chats()) != 0 {
		t.Fatal("a deleted message was republished")
	}
	conns.err = errors.New(m.Account)
	if send().Kind != delivery.OutcomeTransient || edit().Kind != delivery.OutcomeTransient {
		t.Fatal("missing connection")
	}
}

func TestDirectLayout(t *testing.T) {
	amp := strings.Repeat("&", 200)
	const link = "https://example.org/my_muster/alert-groups/AG"
	in := messages.DirectInput{PublicID: directID, Severity: "critical", Title: "Данные " + strings.Repeat("😀", 190), Link: link, Number: 123, Chain: "C · " + amp,
		OnCallTeam: "Oncall " + amp, Schedule: "Main " + amp, Importance: "important", Step: 1, Route: "West " + amp, Team: "Ops " + amp, SnoozeDurations: []int64{3600}}
	msg, err := messages.DirectMessage(in, newPressKeys())
	if err != nil {
		t.Fatal(err)
	}
	e := newAdapterEnv(t)
	target := e.targets.byID[destAlerts]
	a := &Adapter{Conns: &linkConns{conn: Conn{ID: target.ConnectionID, PublicID: target.ConnectionPublicID, Client: target.Client}}}
	m := delivery.DirectContent{ConnectionPublicID: target.ConnectionPublicID, Account: fakeslack.UserAlice, Message: msg}
	c := delivery.Call{Class: outbound.ClassDelivery}
	for _, edit := range []bool{false, true} {
		if edit {
			m.Message = messages.EditedDirectMessage(in, messages.DirectEdit{Status: "acknowledged", Actor: "Alice " + amp, At: time.Date(2026, 4, 5, 8, 35, 0, 0, time.UTC), TimeZone: "UTC"})
		}
		wantLines, wantBlocks := 5, 2
		if edit {
			wantLines, wantBlocks = 6, 1
		}
		method := "chat.postMessage"
		if edit {
			method = "chat.update"
		}
		for _, plain := range []bool{false, true} {
			c.Plain = plain
			var out delivery.DirectOutcome
			if edit {
				out = a.EditDirect(t.Context(), c, m)
			} else {
				out = a.SendDirect(t.Context(), c, m)
			}
			if out.Kind != delivery.OutcomeOK {
				t.Fatalf("edit=%v plain=%v: %s", edit, plain, out.Kind)
			}
			all := e.bodies(t, method)
			body := all[len(all)-1]
			if !edit {
				m.ChatID, m.MessageID = out.ChatID, out.MessageID
			}
			if edit && (body["channel"] != m.ChatID || body["ts"] != m.MessageID) {
				t.Fatal("wrong message edited")
			}
			text := body["text"].(string)
			if !plainBound.fits(text) || !utf8.ValidString(text) || strings.Contains(text, "�") || len(strings.Split(text, "\n")) != wantLines {
				t.Fatalf("wrong size or lines: %q", text)
			}
			for _, part := range []string{"Page · critical", "Step 1 of the chain C", "On-call of Oncall", "Main", " · important", "Данные", "#123 " + link, "Route West", " · Team Ops"} {
				if !strings.Contains(text, part) {
					t.Errorf("lost %q in %q", part, text)
				}
			}
			if edit && (!strings.Contains(text, "Acknowledged by Alice") || !strings.Contains(text, " at 08:35")) {
				t.Errorf("lost edit status: %q", text)
			}
			blocks, _ := body["blocks"].([]any)
			if plain {
				if len(blocks) != 0 {
					t.Fatal("plain request still has blocks")
				}
			} else if len(blocks) == 0 || blocks[0].(map[string]any)["text"].(map[string]any)["text"] != text || len(blocks) != wantBlocks {
				t.Fatal("lost a block or kept actions on edit")
			}
		}
	}
}
