// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

func TestSendDirect(t *testing.T) {
	e := newAdapter(t)
	e.adapter.Conns = conns{conn: Conn{ID: 5, PublicID: "CN000000000005", Client: e.targets.byID[1].Client}}
	const person = "981347451"
	const number = 981347451
	c := delivery.Call{Class: outbound.ClassDelivery}
	m := delivery.DirectContent{Account: person, ConnectionPublicID: "CN000000000005", Message: messages.Message{Lines: []string{"Page · critical", "<b>plain</b>"}, Buttons: []messages.Button{
		{Command: buttons.CommandAcknowledge, Label: "Acknowledge", ActionID: "a"}, {Command: buttons.CommandSnooze, Label: "Snooze 1h", ActionID: "s"},
	}}}
	send := func() delivery.DirectOutcome { return e.adapter.SendDirect(t.Context(), c, m) }
	if out := send(); out.Reason != groups.PageAccountUnavailable {
		t.Fatalf("no chat: %+v", out)
	}
	if _, _, err := e.fake.SendPrivate(t.Context(), faketelegram.Private{Token: testToken, From: faketelegram.Sender{ID: number, FirstName: "Bob"}, Text: "/start"}); err != nil {
		t.Fatal(err)
	}
	out := send()
	if out.Kind != delivery.OutcomeOK || out.ChatID != person || out.MessageID == "" {
		t.Fatalf("send: %+v", out)
	}
	msgs := e.fake.Messages(number)
	if len(msgs) != 2 || msgs[1].ParseMode != "" || msgs[1].Text != "Page · critical\n<b>plain</b>" || !strings.Contains(string(msgs[1].ReplyMarkup), "Snooze 1h") {
		t.Fatalf("messages %+v", msgs)
	}
	requests := e.fake.Requests()
	if strings.Contains(requests[len(requests)-1].Body, "disable_notification") {
		t.Fatal("send explicitly set disable_notification")
	}
	for _, tc := range []struct {
		code        int
		description string
		kind        delivery.OutcomeKind
		reason      string
	}{
		{403, "bot was blocked by the user", delivery.OutcomeFatal, groups.PageBotBlocked},
		{403, "user is deactivated", delivery.OutcomeFatal, groups.PageAccountUnavailable},
		{403, "bot can't initiate conversation with a user", delivery.OutcomeFatal, groups.PageDirectMessagesNotAccepted},
		{403, "bot was kicked", delivery.OutcomeFatal, groups.PageDirectRefused},
		{401, "Unauthorized", delivery.OutcomeFatal, groups.PageDirectRefused},
		{400, "chat not found", delivery.OutcomeFatal, groups.PageAccountUnavailable},
		{400, "unrecognised", delivery.OutcomeUnknown, ""},
		{429, "rate limited", delivery.OutcomeRetryAfter, ""},
		{503, "unavailable", delivery.OutcomeTransient, ""},
	} {
		fault(t, e.fake, "sendMessage", 200, fmt.Sprintf(`{"ok":false,"error_code":%d,"description":"%s %s","parameters":{"retry_after":7}}`, tc.code, tc.description, person), 1)
		o := send()
		if o.Kind != tc.kind || o.Reason != tc.reason || o.Error != "" || o.ChatID != "" || tc.code == 429 && o.RetryAfter != 7*time.Second {
			t.Errorf("answer %d: kind %s reason %s", tc.code, o.Kind, o.Reason)
		}
	}
	fault(t, e.fake, "sendMessage", 200, `{"ok":true,"result":{"message_id":54,"chat":{"id":123,"type":"private"}}}`, 1)
	if o := send(); o.Kind != delivery.OutcomeUnknown {
		t.Fatal("accepted a different chat")
	}
	e.adapter.Holds = &chatHolds{wait: time.Minute}
	if o := send(); !o.NotSent || o.Kind != delivery.OutcomeRetryAfter || o.Error != "" {
		t.Fatal("ignored the chat hold without a worker check")
	}
	e.adapter.Conns = conns{err: errors.New(person)}
	if o := send(); o.Kind != delivery.OutcomeTransient || o.Error != "" {
		t.Fatal("unsafe lookup failure")
	}
	m.CheckTelegram = func(context.Context) *delivery.DirectOutcome {
		return &delivery.DirectOutcome{Outcome: delivery.Outcome{NotSent: true}, Reason: groups.PageConnectionDeleted}
	}
	if o := send(); !o.NotSent || o.Reason != groups.PageConnectionDeleted || o.Error != "" {
		t.Fatal("a failed lookup masked a deleted Connection")
	}
	m.Account = "-1"
	if o := send(); o.Reason != groups.PageAccountUnavailable {
		t.Fatal("allowed non-private chat")
	}
}

type chatHolds struct {
	seen string
	wait time.Duration
}

func (h *chatHolds) TelegramHold(_ context.Context, _ int64, chat string) (delivery.Outcome, error) {
	h.seen = chat
	if h.wait <= 0 {
		return delivery.Outcome{}, nil
	}
	return delivery.Outcome{Kind: delivery.OutcomeRetryAfter, RetryAfter: h.wait, Scope: delivery.ScopeDestination, NotSent: true}, nil
}
func (h *chatHolds) TelegramLimited(_ context.Context, _ int64, chat string, o delivery.Outcome) (delivery.Outcome, error) {
	h.seen, h.wait = chat, o.RetryAfter
	o.Scope = delivery.ScopeConnection
	return o, nil
}

func TestTelegramChatHolds(t *testing.T) {
	e := newAdapter(t)
	h := &chatHolds{}
	e.adapter.Holds = h
	fault(t, e.fake, "sendMessage", 429, `{"ok":false,"error_code":429,"parameters":{"retry_after":7}}`, 1)
	if out := e.adapter.Publish(t.Context(), call(1), root(messages.ColourFiring)); out.Scope != delivery.ScopeConnection || h.wait != 7*time.Second || h.seen != fmt.Sprint(faketelegram.ChannelID) {
		t.Fatalf("scope: %+v %+v", out, h)
	}
	e.targets.byID[4] = e.targets.byID[1]
	if out := e.adapter.Publish(t.Context(), call(4), root(messages.ColourFiring)); out.Kind != delivery.OutcomeRetryAfter || len(e.fake.Requests()) != 1 {
		t.Fatal("the second Destination ignored the shared hold")
	}
	if out := e.adapter.Reply(t.Context(), call(1), delivery.Root{}, delivery.Message{}); out.Kind != delivery.OutcomeRetryAfter || h.seen != fmt.Sprint(faketelegram.GroupID) {
		t.Fatal("discussion group checked against the wrong chat")
	}
}

func TestSendDirectLongTeams(t *testing.T) {
	for _, letter := range []string{"a", "🚀"} {
		t.Run(letter, func(t *testing.T) {
			e := newAdapter(t)
			e.adapter.Conns = conns{conn: Conn{ID: 5, PublicID: "CN000000000005", Client: e.targets.byID[1].Client}}
			const id = 981347451
			if _, _, err := e.fake.SendPrivate(t.Context(), faketelegram.Private{Token: testToken, From: faketelegram.Sender{ID: id, FirstName: "Bob"}, Text: "/start"}); err != nil {
				t.Fatal(err)
			}
			names := make([]string, 21)
			for i := range names {
				names[i] = fmt.Sprintf("%02d", i) + strings.Repeat("x", 197) + letter
			}
			m, err := messages.DirectMessage(messages.DirectInput{
				PublicID: "DMK7M3QX9P2RTA", Severity: "critical", Number: 17, Title: "APIDown", Link: "https://example.org/alert-groups/AG",
				Route: "Alerts", Team: strings.Join(names, ", "), Importance: "important", Step: 1, Chain: "Infra", SnoozeDurations: []int64{3600},
			}, openKeyring(t, 'b'))
			if err != nil {
				t.Fatal(err)
			}
			if length(strings.Join(m.Lines, "\n")) <= LengthLimit {
				t.Fatal("short fixture")
			}
			out := e.adapter.SendDirect(t.Context(), delivery.Call{Class: outbound.ClassDelivery}, delivery.DirectContent{
				Account: "981347451", ConnectionPublicID: "CN000000000005", Message: m})
			if out.Kind != delivery.OutcomeOK {
				t.Fatalf("long message: %s", out.Kind)
			}
			sent := e.fake.Messages(id)[1]
			if !utf8.ValidString(sent.Text) || strings.ContainsRune(sent.Text, utf8.RuneError) || length(sent.Text) > LengthLimit ||
				length(sent.Text) < LengthLimit-1 || !strings.HasPrefix(sent.Text, strings.Join(m.Lines[:4], "\n")+"\nRoute Alerts · Team ") ||
				!strings.HasSuffix(sent.Text, "…") || !strings.Contains(string(sent.ReplyMarkup), m.Buttons[1].ActionID) {
				t.Fatal("Telegram clipping damaged the heading, link, keyboard or a Unicode character")
			}
		})
	}
}

func TestEditDirect(t *testing.T) {
	e := newAdapter(t)
	e.adapter.Conns = conns{conn: Conn{ID: 5, PublicID: "CN000000000005", Client: e.targets.byID[1].Client}}
	const person = "981347451"
	if _, _, err := e.fake.SendPrivate(t.Context(), faketelegram.Private{Token: testToken, From: faketelegram.Sender{ID: 981347451, FirstName: "Bob"}, Text: "/start"}); err != nil {
		t.Fatal(err)
	}
	c := delivery.Call{Class: outbound.ClassDelivery}
	m := delivery.DirectContent{Account: person, ConnectionPublicID: "CN000000000005", Message: messages.Message{Lines: []string{"Page"}, Buttons: []messages.Button{{Command: buttons.CommandAcknowledge, Label: "Ack", ActionID: "a"}}}}
	sent := e.adapter.SendDirect(t.Context(), c, m)
	m.ChatID, m.MessageID = sent.ChatID, sent.MessageID
	m.Message.Lines = []string{"Page", "Resolved at 03:21"}
	edit := func() delivery.DirectOutcome { return e.adapter.EditDirect(t.Context(), c, m) }
	for range 2 {
		if o := edit(); o.Kind != delivery.OutcomeOK {
			t.Fatalf("edit: %+v", o)
		}
	}
	msgs := e.fake.Messages(981347451)
	if len(msgs) != 2 || len(msgs[1].ReplyMarkup) != 0 || len(msgs[1].Edits) != 1 || msgs[1].Edits[0].Text != "Page\nResolved at 03:21" {
		t.Fatalf("edit: %+v", msgs)
	}
	for _, tc := range []struct {
		code        int
		description string
		kind        delivery.OutcomeKind
	}{
		{400, "message to edit not found", delivery.OutcomeFatal},
		{400, "unclassified", delivery.OutcomeUnknown},
		{429, "slow down", delivery.OutcomeRetryAfter},
		{503, "failed", delivery.OutcomeTransient},
	} {
		fault(t, e.fake, "editMessageText", 200, fmt.Sprintf(`{"ok":false,"error_code":%d,"description":"%s %s","parameters":{"retry_after":7}}`, tc.code, tc.description, person), 1)
		if o := edit(); o.Kind != tc.kind || o.Error != "" || tc.code == 429 && o.RetryAfter != 7*time.Second {
			t.Errorf("edit %d: %+v", tc.code, o)
		}
	}
	for _, tc := range []struct {
		status int
		body   string
		kind   delivery.OutcomeKind
	}{
		{400, `{"ok":false,"description":"Bad Request: message is not modified"}`, delivery.OutcomeOK},
		{400, `{"ok":false,"description":"Bad Request: message to edit not found"}`, delivery.OutcomeFatal},
		{400, `{"ok":false,"description":"Bad Request: message can't be edited"}`, delivery.OutcomeFatal},
		{400, `{"ok":false,"description":"Bad Request: another error"}`, delivery.OutcomeUnknown},
		{403, `{"ok":false,"description":"message is not modified"}`, delivery.OutcomeFatal},
		{400, `{"ok":false,"error_code":503,"description":"message is not modified"}`, delivery.OutcomeTransient},
		{503, `{"ok":false,"description":"message to edit not found"}`, delivery.OutcomeTransient},
	} {
		fault(t, e.fake, "editMessageText", tc.status, tc.body, 1)
		if o := edit(); o.Kind != tc.kind || o.Error != "" {
			t.Errorf("edit status %d with %s: got %s, want %s", tc.status, tc.body, o.Kind, tc.kind)
		}
	}
	fault(t, e.fake, "editMessageText", 200, `{"ok":true,"result":{"message_id":1,"chat":{"id":123,"type":"private"}}}`, 1)
	if edit().Kind != delivery.OutcomeUnknown {
		t.Fatal("accepted the wrong chat")
	}
	e.adapter.Conns = conns{err: errors.New(person)}
	if o := edit(); o.Kind != delivery.OutcomeTransient || o.Error != "" {
		t.Fatal("unsafe lookup failure")
	}
	m.ChatID = "1"
	if edit().Kind != delivery.OutcomeFatal {
		t.Fatal("edited another chat")
	}
}

// Outbound masks the bot token before the Request log reads the poll.
// Both the Telegram decoder and the log must still see the private callback.
func TestPrivateTelegramPollRecord(t *testing.T) {
	const body = `{"ok":true,"result":[{"update_id":17,"CaLlBaCk_Query":{"ID":"press","FROM":{"I\u0044":500190823},` +
		`"MESSAGE":{"message_id":42,"ChAt":{"Type":"pri\u0076ate","iD":500190824},"text":"` + testToken + `"}}}]}`
	_, base := serve(t, jsonAnswer(200, body))
	rec := &records{}
	n := network(t, nil)
	n.Recorder = rec
	c, err := NewClient(n, Settings{BaseURL: base, Token: testToken, Owner: outbound.Owner{Connection: 9}})
	if err != nil {
		t.Fatal(err)
	}
	updates, result := c.GetUpdates(t.Context(), nil, 0)
	if !result.OK() || len(updates) != 1 || updates[0].CallbackQuery == nil || updates[0].CallbackQuery.Message == nil ||
		updates[0].CallbackQuery.Message.Text != testToken {
		t.Fatal("the poll did not return the original private press")
	}
	got := rec.got()
	if len(got) != 1 || got[0].Operation != "getUpdates" || !json.Valid(got[0].ResponseBody) ||
		string(got[0].ResponseBody) != strings.ReplaceAll(body, testToken, "[redacted]") {
		t.Fatal("the poll record was not masked JSON")
	}
	var poll struct{ Result []Update }
	if json.Unmarshal(got[0].ResponseBody, &poll) != nil || len(poll.Result) != 1 || poll.Result[0].CallbackQuery == nil ||
		poll.Result[0].CallbackQuery.From.ID != 500190823 || poll.Result[0].CallbackQuery.Message == nil ||
		poll.Result[0].CallbackQuery.Message.Chat.Type != "private" {
		t.Fatal("outbound masking lost the callback needed for Request log masking")
	}
}

// The provider can repeat account and action ids in a refusal or even
// in extra fields of a successful result. Only the matching sent text
// and safe diagnostics belong in the private record.
func TestPrivateTelegramMessageRecords(t *testing.T) {
	const (
		person  = "500190824"
		action  = "private-action"
		escaped = `5001\u00390824 private-act\u0069on`
		sent    = "Page 14 · critical"
		ok      = `{"ok":true,"result":{"message_id":42,"chat":{"id":500190824,"type":"private"},"text":"Page 14 · critical","extra":"` + escaped + `"}}`
		refusal = `{"ok":false,"error_code":400,"description":"refused ` + escaped + `"}`
	)
	for _, method := range []string{"sendMessage", "editMessageText"} {
		for _, tc := range []struct {
			name   string
			status int
			body   string
			kind   delivery.OutcomeKind
		}{
			{"ok", 200, ok, delivery.OutcomeOK},
			{"escaped", 400, refusal, delivery.OutcomeUnknown},
			{"duplicate", 400, `{"description":"` + escaped + `","DESCRIPTION":"refused","ok":false,"error_code":400}`, delivery.OutcomeUnknown},
			{"limited", 200, `{"ok":false,"error_code":429,"description":"` + escaped + `","parameters":{"retry_after":14}}`, delivery.OutcomeRetryAfter},
			{"malformed", 400, `{"description":"` + escaped, delivery.OutcomeTransient},
			{"unexpected text", 200, strings.Replace(ok, sent, escaped, 1), delivery.OutcomeOK},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					b, _ := io.ReadAll(r.Body)
					if !strings.HasSuffix(r.URL.Path, "/"+method) || !strings.Contains(string(b), person) ||
						!strings.Contains(string(b), sent) || strings.Contains(string(b), action) != (method == "sendMessage") {
						t.Error("the record mask changed the original private message")
					}
					w.Header().Set("X-Echo", escaped)
					w.Header().Set("X-"+person, action)
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
				}))
				defer srv.Close()
				rec := &records{}
				n := network(t, nil)
				n.Recorder = rec
				c, err := NewClient(n, Settings{BaseURL: srv.URL, Token: testToken, Owner: outbound.Owner{Connection: 5}})
				if err != nil {
					t.Fatal(err)
				}
				a := Adapter{Conns: conns{conn: Conn{ID: 5, PublicID: "CN000000000005", Client: c}}}
				m := delivery.DirectContent{ConnectionPublicID: "CN000000000005", Account: person, Message: messages.Message{Lines: []string{sent}, Buttons: []messages.Button{
					{Command: buttons.CommandAcknowledge, Label: "Ack", ActionID: action},
				}}}
				call := delivery.Call{Class: outbound.ClassDelivery}
				var outcome delivery.DirectOutcome
				if method == "sendMessage" {
					outcome = a.SendDirect(t.Context(), call, m)
				} else {
					m.ChatID, m.MessageID = person, "42"
					outcome = a.EditDirect(t.Context(), call, m)
				}
				if outcome.Kind != tc.kind || outcome.Error != "" || tc.kind == delivery.OutcomeRetryAfter && outcome.RetryAfter != 14*time.Second {
					t.Fatal("unexpected private message outcome", outcome.Kind)
				}
				got := rec.got()
				if len(got) != 1 || got[0].Status != tc.status || got[0].Operation != method {
					t.Fatal("missing private message record")
				}
				r := got[0]
				var response any
				if json.Unmarshal(r.ResponseBody, &response) != nil {
					t.Fatal("expected valid masked response JSON")
				}
				resp := string(r.ResponseBody)
				record := fmt.Sprint(string(r.RequestBody), r.RequestHeader, r.ResponseHeader, r.Error, resp, response)
				if strings.Contains(record, person) || strings.Contains(record, action) || strings.Contains(record, escaped) {
					t.Fatal("private chat or callback data reached a record")
				}
				if !json.Valid(r.RequestBody) || !strings.Contains(string(r.RequestBody), `"chat_id":"[redacted]"`) ||
					!strings.Contains(string(r.RequestBody), sent) || method == "sendMessage" && !strings.Contains(string(r.RequestBody), `"callback_data":"[redacted]"`) ||
					method == "editMessageText" && !strings.Contains(string(r.RequestBody), `"message_id":42`) {
					t.Fatal("lost the request text or field masking")
				}
				if tc.name == "ok" && (!strings.Contains(resp, `"message_id":42`) || !strings.Contains(resp, `"id":"[redacted]"`) || !strings.Contains(resp, sent)) ||
					tc.kind == delivery.OutcomeUnknown && !strings.Contains(resp, `"error_code":400`) ||
					tc.kind == delivery.OutcomeRetryAfter && !strings.Contains(resp, `"retry_after":14`) {
					t.Fatal("lost sent text, message id or provider diagnostics")
				}
			})
		}
	}
}

// Positive chat ids also serve the reply to /start. A short id must
// not corrupt the message id, a duration or the code of a refusal.
func TestPrivateTelegramLinkedChatAndChannel(t *testing.T) {
	const (
		private = `{"ok":true,"result":{"message_id":44,"text":"Linked for 14 seconds","chat":{"type":"private","id":4}}}`
		refused = `{"ok":false,"error_code":400,"description":"Bad Request: channel diagnostic 4\u0032"}`
	)
	_, base := serve(t, jsonAnswer(200, private), jsonAnswer(400, refused), jsonAnswer(400, refused))
	rec := &records{}
	n := network(t, nil)
	n.Recorder = rec
	c, err := NewClient(n, Settings{BaseURL: base, Token: testToken, Owner: outbound.Owner{Connection: 5}})
	if err != nil {
		t.Fatal(err)
	}
	res := c.sendPrivate(t.Context(), outbound.ClassInteractive, 4, "Linked for 14 seconds")
	if !res.OK() || string(res.Body) != private {
		t.Fatal("private records changed the account link reply")
	}
	for _, method := range []string{"sendMessage", "editMessageText"} {
		_, r := c.sendText(t.Context(), outbound.ClassDelivery, method, outgoing{ChatID: int64(-104), Text: "Channel 42"})
		if r.Code != 400 || r.Description != "Bad Request: channel diagnostic 42" || string(r.Body) != refused {
			t.Fatal("changed the channel result")
		}
	}
	got := rec.got()
	if len(got) != 3 || !strings.Contains(string(got[0].ResponseBody), `"message_id":44`) ||
		!strings.Contains(string(got[0].ResponseBody), "Linked for 14 seconds") ||
		!strings.Contains(string(got[0].RequestBody), `"chat_id":"[redacted]"`) {
		t.Fatal("lost account linking diagnostics")
	}
	for _, r := range got[1:] {
		if string(r.ResponseBody) != refused || !strings.Contains(string(r.RequestBody), `"chat_id":-104`) ||
			!strings.Contains(string(r.RequestBody), "Channel 42") {
			t.Fatal("changed channel diagnostics")
		}
	}
}
