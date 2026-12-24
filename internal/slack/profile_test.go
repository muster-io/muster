// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package slack

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
	"github.com/muster-io/muster/internal/templates"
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
		{"±", 2}, {"×", 2}, {"÷", 2}, {"≤", 3},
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

func TestSlackProfileMathSection(t *testing.T) {
	for _, r := range "©®‼⁉™ℹ↔↕🦉" {
		if n := storedTextBytes(string(r), true); n != shortcodeBytes {
			t.Errorf("emoji %c needs shortcode space, got %d bytes", r, n)
		}
	}
	for _, size := range []int{3000, 3001} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			e := newTesterEnv(t)
			text := strings.Repeat("x", size-25) + strings.Repeat("±", 25)
			m := slackProfile()
			m.Blocks = []messages.ProfileBlock{m.Blocks[0], {ID: "math", Kind: "custom_text", Text: text},
				{ID: "keep", Kind: "custom_text", Text: "end"}}
			m = storedSlack(t, m, "math")
			payload := ProfilePayload(e.adapter.Version, fakeslack.ChannelAlerts, false)
			shown, budget, err := m.ProjectProfile(messages.ProfileRequest{NativePayload: payload})
			p := payload(messages.ProfilePreview{Message: shown})
			keep := size == 3000
			if err != nil || !budget.Fits || budget.Minimum || slices.Contains(p.Sections, text) != keep ||
				strings.Contains(p.Body, text) != keep || !strings.Contains(p.Body, "end") {
				t.Fatalf("preview %v %+v, stored bytes %d", err, budget, p.StoredTextBytes)
			}
			draft, budget, err := m.ProjectProfile(messages.ProfileRequest{NativePayload: ProfilePayload(e.adapter.Version, fakeslack.ChannelAlerts, true)})
			if err != nil || !budget.Fits || budget.Minimum {
				t.Fatalf("draft projection %v %+v", err, budget)
			}
			steps, err := e.tester.Test(t.Context(), delivery.TestInput{Destination: testerDest, Profile: &delivery.ProfileTest{
				Message: draft, ConnectionID: adapterConnection, Chat: fakeslack.ChannelAlerts, Check: func(context.Context) error { return nil },
			}})
			if err != nil || len(steps) != 1 || !steps[0].OK() || len(e.messages()) != 1 ||
				e.messages()[0].Text != messages.TestMark("en")+"\n"+p.Body {
				t.Fatalf("draft %v %+v", err, steps)
			}
			c := slackCall(destAlerts)
			post := e.adapter.Publish(t.Context(), c, m)
			if post.Kind != delivery.OutcomeOK || len(e.messages()) != 2 || e.messages()[1].Text != p.Body {
				t.Fatalf("post %+v", post)
			}
			edit := e.adapter.Update(t.Context(), c, post.MessageID, m)
			ms := e.messages()
			if edit.Kind != delivery.OutcomeOK || edit.MessageID != post.MessageID || len(ms) != 2 ||
				len(ms[1].Edits) != 1 || ms[1].Text != p.Body {
				t.Fatalf("edit %+v", edit)
			}
			for _, entry := range ms {
				if strings.Contains(string(entry.Attachments), text) != keep {
					t.Fatalf("wrong math section at %d in %s", size, entry.TS)
				}
			}
		})
	}
}

func TestSlackProfileResolvedLinks(t *testing.T) {
	const link = "<https://prom.example/graph?owner=@ops&amp;g0.tab=1|"
	const label = "Source @\u200bops>"
	const struck = "~" + link + "first>~\n~" + link + "second>~"
	const group = "~@\u200bops_\u200b_\u200bprod~"
	const caption = "~<https://example.org/log|@\u200bops db__prod>~"
	const suffix = "~@\u200bops_east~\n~@\u200bops.east~"
	const rows = struck + "\n" + group + "\n" + caption + "\n" + suffix
	for _, br := range []string{"\n", "\r\n"} {
		t.Run(strconv.Quote(br), func(t *testing.T) {
			e := newTesterEnv(t)
			m := slackProfile()
			m.Blocks = []messages.ProfileBlock{m.Blocks[0], {ID: "info", Kind: "custom_text", Format: "mrkdwn", Text: link + label}, m.Blocks[3]}
			token := templates.MentionToken(templates.Token{Name: templates.MentionGroup, Group: "ops__prod"})
			ops := templates.MentionToken(templates.Token{Name: templates.MentionGroup, Group: "ops"})
			dotted := templates.MentionToken(templates.Token{Name: templates.MentionGroup, Group: "ops."})
			line := strings.Join([]string{link + "first", "second>", token, "<https://example.org/log|" + ops + " db__prod>", ops + "_east", dotted + "_east"}, br)
			m.Blocks[2].Rows[0].Line = line
			m = storedSlack(t, m)
			check := func(got string) {
				t.Helper()
				if !strings.Contains(got, link+label+"\n"+rows) || strings.Contains(got, "<!") || strings.Contains(got, "<@") {
					t.Fatalf("wrong links or Mention %q", got)
				}
			}
			p := ProfilePayload(e.adapter.Version, fakeslack.ChannelAlerts, false)(messages.ProfilePreview{Message: m})
			check(p.Body)
			check(strings.Join(p.Sections, "\n"))
			c := slackCall(destAlerts)
			if post := e.adapter.Publish(t.Context(), c, m); post.Kind != delivery.OutcomeOK {
				t.Fatalf("Quiet post %+v", post)
			}
			check(e.messages()[0].Text)
			e.fault(t, "chat.postMessage", http.StatusOK, 0, `{"ok":false,"error":"invalid_blocks"}`)
			steps, err := e.tester.Test(t.Context(), delivery.TestInput{Destination: testerDest, Profile: &delivery.ProfileTest{
				Message: m, ConnectionID: adapterConnection, Chat: fakeslack.ChannelAlerts, Check: func(context.Context) error { return nil },
			}})
			ms := e.messages()
			if err != nil || len(steps) != 1 || !steps[0].OK() || len(ms) != 2 || string(ms[1].Attachments) != "[]" || string(ms[1].Blocks) != "[]" {
				t.Fatalf("text retry %v %+v", err, steps)
			}
			check(ms[1].Text)
			bodies := e.bodies(t, "chat.postMessage")
			if len(bodies) != 3 {
				t.Fatalf("expected Quiet post, draft and text retry, got %d calls", len(bodies))
			}
			for _, body := range bodies[:2] {
				blocks := body["attachments"].([]any)[0].(map[string]any)["blocks"].([]any)
				if got := blocks[1].(map[string]any)["text"].(map[string]any)["text"]; got != rows {
					t.Fatalf("resolved section %q, want %q", got, rows)
				}
			}
			for _, size := range []int{3000, 3001} {
				sized := slackProfile()
				sized.Blocks[3].Rows[0].Line = line + strings.Repeat("x", size-utf8.RuneCountInString(rows))
				wire := DeliveryProfilePayload(e.adapter.Version, "")(messages.ProfilePreview{Message: sized})
				if b := messages.MeasureProfile(messages.MarkupMrkdwn, 0, wire); b.Used != size || b.Fits != (size == 3000) {
					t.Fatalf("section size %d: %+v", size, b)
				}
			}
		})
	}
}

func TestSlackProfileAckLinkRetry(t *testing.T) {
	const link = "<https://prom.example/graph?owner=@ops&amp;g0.tab=1|Details @\u200bops>"
	m := storedSlack(t, messages.Message{Kind: messages.KindReply, Language: "en", Blocks: []messages.ProfileBlock{
		{ID: "thread_event", Kind: "thread_event", Source: messages.EventAckTimeout, Format: "mrkdwn", Text: link,
			Links: []messages.ProfileLink{{Name: "Open", Href: "https://example.org/7"}}},
	}})
	e := newAdapterEnv(t)
	c := slackCall(destAlerts)
	post := e.adapter.Publish(t.Context(), c, storedSlack(t, slackProfile()))
	if post.Kind != delivery.OutcomeOK {
		t.Fatalf("post %+v", post)
	}
	p := ProfilePayload("", fakeslack.ChannelAlerts, false)(messages.ProfilePreview{Message: m})
	if p.Body != link+"\n<https://example.org/7|Open>" || !slices.Contains(p.Sections, p.Body) {
		t.Fatalf("preview %q %v", p.Body, p.Sections)
	}
	e.fault(t, "chat.postMessage", http.StatusOK, 0, `{"ok":false,"error":"invalid_blocks"}`)
	send := func() delivery.Outcome {
		return e.adapter.Reply(t.Context(), c, delivery.Root{MessageID: post.MessageID}, m)
	}
	if first := send(); first.Kind != delivery.OutcomeMarkupRejected {
		t.Fatalf("first attempt %+v", first)
	}
	c.Plain = true
	retry := send()
	replies := e.messages()[0].Replies
	if retry.Kind != delivery.OutcomeOK || len(replies) != 1 || replies[0].Text != p.Body {
		t.Fatalf("retry %+v, replies %+v", retry, replies)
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

func TestSlackProfileFallback(t *testing.T) {
	const linked = "🔥 <https://example.org/7|Fire>"
	m := slackProfile()
	m.Blocks = m.Blocks[:2]
	mark := messages.TestMark(m.Language)
	for _, tc := range []struct {
		name, marker  string
		recipients    []string
		fallback, top string
	}{
		{"loud", "", []string{"<@U001>", "<!subteam^S002>", "<!here>"}, linked, linked + "\n<@U001> <!subteam^S002> <!here>"},
		{"quiet", "", nil, linked, linked},
		{"test", mark, nil, mark + "\n" + linked, mark + "\n" + linked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			full, plain := profileLayout(m, look{mark: tc.marker}, tc.recipients)
			if len(full.Attachments) != 1 || full.Attachments[0].Fallback != tc.fallback ||
				len(full.Blocks) != 1 || full.Blocks[0].Text == nil || full.Blocks[0].Text.Text != tc.top ||
				full.Text != tc.top+"\nfirst &amp; second" || plain.Text != full.Text || len(plain.Attachments) != 0 {
				t.Fatalf("full request %+v, text retry %+v", full, plain)
			}
		})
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

func TestSlackProfileSnoozeMenu(t *testing.T) {
	for _, count := range []int{98, 99, 120} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			e := newTesterEnv(t)
			durations := make([]int64, count)
			for i := range durations {
				durations[i] = int64(i+1) * 60
			}
			e.src.Route.SnoozeDurations = durations
			start := 0
			if count == 120 {
				start = 3 // Hidden durations must not take slots or renumber later arguments.
			}
			var wantArgs []int
			var labels []string
			for i := range 98 {
				wantArgs = append(wantArgs, start+i)
				labels = append(labels, messages.CommandDuration("en", durations[start+i]))
			}
			wantArgs = append(wantArgs, buttons.ArgumentTomorrow, buttons.ArgumentWeekStart)
			labels = append(labels, "Until tomorrow 09:00", "Until Monday 09:00")
			withButtons := func(frame messages.Message) messages.Message {
				m := slackProfile()
				m.SnoozeSeconds = frame.SnoozeSeconds
				m.Buttons = slices.DeleteFunc(slices.Clone(frame.Buttons), func(b messages.Button) bool {
					return b.Command == buttons.CommandSnooze && b.Argument < start
				})
				return m
			}
			draft := withButtons(e.tester.Renderer.TestRoot(e.src, messages.MarkupMrkdwn, testerDest.PublicID).Message)
			preview := ProfilePayload(e.adapter.Version, fakeslack.ChannelAlerts, false)(messages.ProfilePreview{Message: draft})
			if !messages.MeasureProfile(messages.MarkupMrkdwn, 0, preview).Fits ||
				!slices.Equal(preview.Slack.OptionCounts, []int{100}) || !slices.Equal(preview.Slack.OptionLabels[1:], labels) ||
				!strings.Contains(preview.Body, "("+strings.Join(labels, ", ")+")") {
				t.Fatalf("preview menu %v, notification %q", preview.Slack.OptionLabels, preview.Body)
			}
			check := func(method string, subject buttons.Subject, wantText string) {
				t.Helper()
				body := e.sentBody(t, method)
				if body["text"] != wantText {
					t.Fatalf("%s notification %v, want %s", method, body["text"], wantText)
				}
				blocks := body["attachments"].([]any)[0].(map[string]any)["blocks"].([]any)
				actions := blocks[len(blocks)-1].(map[string]any)["elements"].([]any)
				if len(actions) != 3 {
					t.Fatalf("%s: expected Ack, Resolve and one Snooze menu, got %d actions", method, len(actions))
				}
				opts := actions[2].(map[string]any)["options"].([]any)
				if len(opts) != len(wantArgs) {
					t.Fatalf("%s: %d options", method, len(opts))
				}
				for i, item := range opts {
					o := item.(map[string]any)
					a, err := buttons.Verify(e.render.keys, o["value"].(string), "")
					if err != nil || a.Subject != subject || a.Command != buttons.CommandSnooze || a.Argument != wantArgs[i] ||
						o["text"].(map[string]any)["text"] != labels[i] {
						t.Fatalf("%s option %d: %+v %v, label %v", method, i, a, err, o["text"])
					}
				}
			}
			steps, err := e.tester.Test(t.Context(), delivery.TestInput{Destination: testerDest, Profile: &delivery.ProfileTest{
				Message: draft, ConnectionID: adapterConnection, Chat: fakeslack.ChannelAlerts, Check: func(context.Context) error { return nil },
			}})
			if err != nil || len(steps) != 1 || !steps[0].OK() {
				t.Fatalf("draft %v %+v", err, steps)
			}
			check("chat.postMessage", buttons.SubjectTest, messages.TestMark("en")+"\n"+preview.Body)
			m := storedSlack(t, withButtons(e.render.root(t, e.src)))
			payload := DeliveryProfilePayload(e.adapter.Version, "")(messages.ProfilePreview{Message: m})
			if !messages.MeasureProfile(messages.MarkupMrkdwn, 0, payload).Fits || payload.Body != preview.Body {
				t.Fatalf("desired notification %q", payload.Body)
			}
			c := slackCall(destAlerts)
			pub := e.adapter.Publish(t.Context(), c, m)
			if pub.Kind != delivery.OutcomeOK {
				t.Fatalf("publish %+v", pub)
			}
			check("chat.postMessage", buttons.SubjectRoot, preview.Body)
			if edit := e.adapter.Update(t.Context(), c, pub.MessageID, m); edit.Kind != delivery.OutcomeOK || edit.MessageID != pub.MessageID {
				t.Fatalf("edit %+v", edit)
			}
			check("chat.update", buttons.SubjectRoot, preview.Body)
		})
	}
}

func TestSlackProfilePlainRetry(t *testing.T) {
	for _, kind := range []string{"post", "update", "draft"} {
		for _, fill := range []string{"x", "я"} {
			for _, n := range []int{2999, 3000, 3001} {
				t.Run(kind+"/"+fill+"/"+strconv.Itoa(n), func(t *testing.T) {
					checkProfileRetry(t, kind, fill, n)
				})
			}
		}
	}
}

func checkProfileRetry(t *testing.T, kind, fill string, n int) {
	t.Helper()
	e := newTesterEnv(t)
	c := slackCall(destAlerts)
	l := e.adapter.look(c, e.targets.byID[destAlerts])
	l.plain = true
	method := "chat.postMessage"
	m := slackProfile()
	frame := e.render.root(t, e.src)
	var ts string
	switch kind {
	case "draft":
		l.mark, l.space = messages.TestMark("en"), ""
		frame = e.tester.Renderer.TestRoot(e.src, messages.MarkupMrkdwn, testerDest.PublicID).Message
	case "update":
		method = "chat.update"
		post := e.adapter.Publish(t.Context(), c, storedSlack(t, m))
		if post.Kind != delivery.OutcomeOK {
			t.Fatalf("seed post %+v", post)
		}
		ts = post.MessageID
	}
	m.Buttons, m.SnoozeSeconds = frame.Buttons, frame.SnoozeSeconds
	// The first post can include the optional block. Only the text retry
	// needs to drop it, and only when over 3,000 bytes.
	m.Blocks = []messages.ProfileBlock{m.Blocks[0], {ID: "pad", Kind: "custom_text", Text: "x"}, m.Blocks[3]}
	size := n - len(profileRequest(m, l).Text) + 1
	m.Blocks[1].Text = strings.Repeat(fill, size/len(fill)) + strings.Repeat("x", size%len(fill))
	initial := profileRequest(m, l).Text
	if len(initial) != n {
		t.Fatalf("fixture length %d, want %d", len(initial), n)
	}
	want := initial
	if n > plainLimit {
		short := m
		short.Blocks = []messages.ProfileBlock{m.Blocks[0], m.Blocks[2]}
		want = profileRequest(short, l).Text
	}
	m = storedSlack(t, m, "pad")
	e.fault(t, method, http.StatusOK, 0, `{"ok":false,"error":"invalid_blocks"}`)
	if kind == "draft" {
		checks := 0
		steps, err := e.tester.Test(t.Context(), delivery.TestInput{Destination: testerDest, Profile: &delivery.ProfileTest{
			Message: m, ConnectionID: adapterConnection, Chat: fakeslack.ChannelAlerts,
			Check: func(context.Context) error { checks++; return nil },
		}})
		if err != nil || len(steps) != 1 || !steps[0].OK() || checks != 2 {
			t.Fatalf("draft %v %+v checks %d", err, steps, checks)
		}
	} else {
		send := func() delivery.Outcome {
			if ts != "" {
				return e.adapter.Update(t.Context(), c, ts, m)
			}
			return e.adapter.Publish(t.Context(), c, m)
		}
		if first := send(); first.Kind != delivery.OutcomeMarkupRejected {
			t.Fatalf("first request %+v", first)
		}
		c.Plain = true
		if second := send(); second.Kind != delivery.OutcomeOK || ts != "" && second.MessageID != ts {
			t.Fatalf("retry %+v", second)
		}
	}
	bodies := e.bodies(t, method)
	if len(bodies) != 2 || !strings.HasPrefix(bodies[0]["text"].(string), initial+"\n") ||
		len(bodies[0]["attachments"].([]any)) == 0 || bodies[1]["text"] != want || len(e.messages()) != 1 {
		t.Fatalf("%s: expected the complete request then one accepted text retry", method)
	}
	got := e.messages()[0]
	if got.Text != want || len(got.Text) > plainLimit || string(got.Blocks) != "[]" || string(got.Attachments) != "[]" ||
		strings.Contains(got.Text, "Ack") || !strings.Contains(got.Text, "<https://example.org/7|Fire>") ||
		!strings.Contains(got.Text, "~<https://example.org/pod|pod>~\n~second line~") ||
		strings.HasPrefix(got.Text, messages.TestMark("en")+"\n") != (kind == "draft") {
		t.Fatalf("plain %s %d bytes %.160s", method, len(got.Text), got.Text)
	}
}
