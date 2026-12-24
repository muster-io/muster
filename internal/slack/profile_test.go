// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

// F-076 counts raw section code points. F-078 counts stored bytes on an edit,
// even when the post with that notification would succeed.
func TestSlackProfileWireLimits(t *testing.T) {
	e := newAdapterEnv(t)
	target := e.targets.byID[destAlerts]
	post, result := target.Client.postMessage(t.Context(), outbound.ClassDelivery, outgoing{
		Channel: target.ChannelID, Text: "start", Blocks: []block{section("start", "start")},
	})
	if !result.OK() || post.TS == "" || post.Channel != target.ChannelID {
		t.Fatalf("chat.postMessage: %+v, error %q", post, result.Error)
	}

	for _, tc := range []struct {
		name                    string
		longest, blocks, stored int
		wantError               string
	}{
		{"below", 2999, 49, 3999, ""},
		{"exact", 3000, 50, 4000, ""},
		{"section over", 3001, 50, 4000, "invalid_blocks"},
		{"blocks over", 3000, 51, 4000, "invalid_blocks"},
		{"notification over", 3000, 50, 4001, "msg_too_long"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// One multibyte letter distinguishes section length from stored bytes.
			parts := make([]string, tc.blocks)
			parts[0] = strings.Repeat("s", tc.longest-1) + "я"
			for i := 1; i < len(parts)-1; i++ {
				parts[i] = "x"
			}
			parts[len(parts)-1] = strings.Repeat("z", tc.stored-len(strings.Join(parts, "\n")))
			edit := outgoing{Channel: post.Channel, TS: post.TS, Text: strings.Join(parts, "\n")}
			for i, part := range parts {
				edit.Blocks = append(edit.Blocks, section(strconv.Itoa(i), part))
			}
			if got := storedBytes(edit.Text); got != tc.stored {
				t.Fatalf("notification stored bytes = %d, want %d", got, tc.stored)
			}
			r := target.Client.updateMessage(t.Context(), outbound.ClassDelivery, edit)
			if r.OK() != (tc.wantError == "") || r.ErrorCode != tc.wantError {
				t.Fatalf("chat.update: ok=%t error=%q, want error=%q", r.OK(), r.ErrorCode, tc.wantError)
			}
			b := messages.MeasureProfile(messages.MarkupMrkdwn, 0, measuredProfile(edit))
			if b.Fits != r.OK() || b.Used != tc.longest || b.Blocks != tc.blocks {
				t.Errorf("profile budget %+v at %d stored bytes, chat.update ok=%t", b, tc.stored, r.OK())
			}
		})
	}

	got := e.messages()
	if len(got) != 1 || got[0].TS != post.TS || len(got[0].Edits) != 2 || storedBytes(got[0].Text) != 4000 {
		t.Fatal("expected one Root message with the two accepted edits and the exact-limit notification")
	}
}

func TestSlackProfileComponentLimits(t *testing.T) {
	e := newAdapterEnv(t)
	target := e.targets.byID[destAlerts]
	post, result := target.Client.postMessage(t.Context(), outbound.ClassDelivery, outgoing{
		Channel: target.ChannelID, Text: "start", Blocks: []block{section("start", "start")},
	})
	if !result.OK() {
		t.Fatal(result.Error)
	}
	check := func(name string, bs []block, code string) {
		t.Helper()
		edit := outgoing{Channel: target.ChannelID, TS: post.TS, Text: "body",
			Blocks: []block{section("top", "body")}, Attachments: []attachment{{Fallback: "body", Blocks: bs}}}
		b := messages.MeasureProfile(messages.MarkupMrkdwn, 0, measuredProfile(edit))
		r := target.Client.updateMessage(t.Context(), outbound.ClassDelivery, edit)
		if b.Blocks != len(bs)+1 || b.Fits != r.OK() || r.OK() != (code == "") || r.ErrorCode != code {
			t.Errorf("%s: budget %+v, chat.update ok=%t error=%q, want %q", name, b, r.OK(), r.ErrorCode, code)
		}
	}
	for _, delta := range []int{-1, 0, 1} {
		code := ""
		if delta > 0 {
			code = "invalid_blocks"
		}
		fields := block{Type: typeSection, BlockID: "info"}
		for range 10 + delta {
			fields.Fields = append(fields.Fields, *mrkdwnText("x"))
		}
		check("field count", []block{fields}, code)
		fields.Fields = []textObject{*mrkdwnText(strings.Repeat("я", 2000+delta))}
		check("field length", []block{fields}, code)

		actions := block{Type: typeActions, BlockID: blockActions}
		for i := range 25 + delta {
			actions.Elements = append(actions.Elements, button{Type: typeButton, ActionID: strconv.Itoa(i), Text: plainText("Ack"), Value: "signed"})
		}
		check("actions", []block{actions}, code)
		base := button{Type: typeButton, ActionID: "ack", Text: plainText("Ack"), Value: "signed"}
		for name, change := range map[string]func(*button){
			"action_id":    func(b *button) { b.ActionID = strings.Repeat("я", 255+delta) },
			"button label": func(b *button) { b.Text.Text = strings.Repeat("я", 75+delta) },
			"button value": func(b *button) { b.Value = strings.Repeat("я", 2000+delta) },
		} {
			b := base
			change(&b)
			actions.Elements = []any{b}
			check(name, []block{actions}, code)
		}
		menu := &staticSelect{Type: typeStaticSelect, ActionID: "snooze", Placeholder: plainText("Snooze")}
		actions.Elements = []any{menu}
		menu.Options = []option{{Text: plainText("1h"), Value: strings.Repeat("я", 150+delta)}}
		check("option value", []block{actions}, code)
		menu.Options = []option{{Text: plainText(strings.Repeat("я", 75+delta)), Value: "signed"}}
		check("option label", []block{actions}, code)
		menu.Options = nil
		for i := range 100 + delta {
			menu.Options = append(menu.Options, option{Text: plainText("1h"), Value: strconv.Itoa(i)})
		}
		check("option count", []block{actions}, code)

		ctx := block{Type: typeContext, BlockID: blockContext}
		for range 10 + delta {
			ctx.Elements = append(ctx.Elements, plainText("Muster"))
		}
		check("context count", []block{ctx}, code)
	}
	b := button{Type: typeButton, ActionID: "ack", Text: plainText("Ack"), Value: "signed"}
	check("duplicate action", []block{{Type: typeActions, BlockID: "a", Elements: []any{b, b}}}, "invalid_blocks")
	check("same action in two blocks", []block{{Type: typeActions, BlockID: "a", Elements: []any{b}},
		{Type: typeActions, BlockID: "b", Elements: []any{b}}}, "")
	check("duplicate block", []block{section("top", "second")}, "invalid_blocks")
}

func TestSlackProfileStoredNotification(t *testing.T) {
	e := newAdapterEnv(t)
	target := e.targets.byID[destAlerts]
	post, result := target.Client.postMessage(t.Context(), outbound.ClassDelivery, outgoing{
		Channel: target.ChannelID, Text: "start", Blocks: []block{section("start", "start")},
	})
	if !result.OK() {
		t.Fatal(result.Error)
	}
	for _, tc := range []struct {
		data string
		size int
	}{
		{"&", 5}, {"&amp;", 5}, {"<", 4}, {"🔥", len(":fire:")}, {"✅", len(":white_check_mark:")},
		{"🧪", len(":test_tube:")}, {"🔴", len(":red_circle:")}, {"水", 3},
	} {
		for _, n := range []int{3999, 4000, 4001} {
			edit := outgoing{Channel: target.ChannelID, TS: post.TS, Blocks: []block{section("body", "body")},
				Text: strings.Repeat(tc.data, n/tc.size) + strings.Repeat("x", n%tc.size)}
			p := measuredProfile(edit)
			b := messages.MeasureProfile(messages.MarkupMrkdwn, 0, p)
			r := target.Client.updateMessage(t.Context(), outbound.ClassDelivery, edit)
			if p.StoredTextBytes != n || b.Fits != (n <= 4000) || r.OK() != b.Fits || !r.OK() && r.ErrorCode != "msg_too_long" {
				t.Fatalf("%s at %d: budget %+v, stored=%d, chat.update error=%q", tc.data, n, b, p.StoredTextBytes, r.ErrorCode)
			}
		}
	}
}

func TestSlackProfileNotificationWithMarker(t *testing.T) {
	e := newTesterEnv(t)
	m := slackProfile()
	m.Blocks = m.Blocks[:1:1]
	m.Blocks = append(m.Blocks, messages.ProfileBlock{ID: "a", Kind: "custom_text", Text: strings.Repeat("&", 400)},
		messages.ProfileBlock{ID: "b", Kind: "custom_text", Text: "x"})
	payload := ProfilePayload(e.adapter.Version, fakeslack.ChannelAlerts, true)
	makeBody := func() messages.ProfilePayload { return payload(messages.ProfilePreview{Message: m}) }
	base := makeBody().StoredTextBytes - 1
	for _, n := range []int{3999, 4000, 4001} {
		m.Blocks[2].Text = strings.Repeat("x", n-base)
		wire := makeBody()
		b := messages.MeasureProfile(messages.MarkupMrkdwn, 0, wire)
		if wire.StoredTextBytes != n || b.Fits != (n <= 4000) || b.Used != 2000 {
			t.Fatalf("full message %d: %d %+v", n, wire.StoredTextBytes, b)
		}
		input := delivery.TestInput{Destination: testerDest, Profile: &delivery.ProfileTest{
			Message: m, ConnectionID: adapterConnection, Chat: fakeslack.ChannelAlerts, Check: func(context.Context) error { return nil },
		}}
		steps, err := e.tester.Test(t.Context(), input)
		if n <= 4000 {
			if err != nil || len(steps) != 1 || !steps[0].OK() || e.messages()[n-3999].Text != wire.Body {
				t.Fatalf("test at %d: %v %+v", n, err, steps)
			}
		} else if err == nil || len(e.paths()) != 2 {
			t.Fatalf("an unfit request reached Slack: %v %v", err, e.paths())
		}
	}
}

func TestSlackProfileAccountLinks(t *testing.T) {
	m := slackProfile()
	m.Blocks = m.Blocks[:1:1]
	m.FooterUsers = map[string]messages.FooterUser{
		"slack:1": {Name: "Ada", ExternalID: "U001"},
		"slack:2": {Name: "Ada", ExternalID: "U002"},
	}
	m.RequiredService = &messages.ServiceBlock{Items: []messages.ProfileNotice{{
		Field: "owner", Text: messages.T("en", "footer.acknowledged", messages.Args{"user": "Ada"}),
	}}}
	p := messages.ProfilePreview{Message: m}
	first, second := DeliveryProfilePayload("v1", "slack:1"), DeliveryProfilePayload("v1", "slack:2")
	a, b := first(p), second(p)
	if !strings.Contains(a.Body, "<@U001>") || !strings.Contains(b.Body, "<@U002>") {
		t.Fatalf("account links %q %q", a.Body, b.Body)
	}
	m.FooterUsers["slack:1"] = messages.FooterUser{Name: "Ada", ExternalID: "U003"}
	if string(first(p).Request) == string(a.Request) || string(second(p).Request) != string(b.Request) {
		t.Fatal("changing a link must affect exactly its own workspace")
	}
	for _, test := range []bool{false, true} {
		preview := ProfilePayload("v1", "C0ALERTS", test)(p)
		if !strings.Contains(preview.Body, "Ada") || strings.Contains(preview.Body, "<@") {
			t.Fatalf("preview or test generated a Mention %q", preview.Body)
		}
	}
}
