// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/bridge/gen"
	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/delivery"
	"github.com/muster-io/muster/internal/groups"
	"github.com/muster-io/muster/internal/messages"
	"github.com/muster-io/muster/internal/outbound"
)

func pageEnv(t *testing.T) (*adapterEnv, delivery.Call, delivery.DirectContent, messages.DirectInput) {
	t.Helper()
	e := newAdapterEnv(t, set("capabilities", "direct_messages", map[string]any{"pages": true, "bot_can_start": false}))
	if _, r := e.targets.BridgeInfo(t.Context(), e.targets.byID[1].Conn, outbound.ClassInteractive); !r.OK() {
		t.Fatal(r)
	}
	input := messages.DirectInput{PublicID: directID, Number: 3, Link: "https://example.org/alert-groups/" + pressGroup, Language: "en", Severity: "critical", Title: "Disk *full*", Route: "ops", Step: 1, Importance: "important", SnoozeDurations: []int64{14400, 3600}}
	msg, err := messages.BridgeDirectMessage(input, newPressKeys(), 2)
	if err != nil {
		t.Fatal(err)
	}
	return e, delivery.Call{Class: outbound.ClassDelivery, Key: "direct/" + directID}, delivery.DirectContent{ConnectionID: 1, ConnectionVersion: 1, Account: "private-user", BridgeInbound: true, Message: msg}, input
}

func TestBridgePage(t *testing.T) {
	e, c, m, in := pageEnv(t)
	e.bridge.answer("other", answerJSON(201, "application/json", `{"message_id":"m/123","chat_id":"chat-1","replayed":true}`))
	sent := e.adapter.SendDirect(t.Context(), c, m)
	if sent.Kind != delivery.OutcomeOK || !sent.Replayed || sent.ChatID != "chat-1" || sent.MessageID != "m/123" {
		t.Fatalf("replay %+v", sent)
	}
	req := e.bridge.requests("other")[0]
	var page gen.DirectMessageInput
	if err := json.Unmarshal([]byte(req.Body), &page); err != nil || page.UserExternalId != m.Account || page.Layout == nil || page.Layout.Order == nil || page.Layout.Title != in.Title || page.Layout.Number != 3 || page.Layout.Status.Key != "firing" || !page.Layout.Alerts.IsNull() || len(page.Layout.Labels) > 0 || page.Buttons == nil || len(*page.Buttons) != 2 || (*page.Buttons)[1].Data != m.Message.Buttons[1].ActionID || req.Header.Get("Idempotency-Key") != c.Key || !strings.Contains(page.Body, in.Link) || !strings.Contains(page.Body, messages.EscapeCommonMark(in.Title)) {
		t.Fatalf("Page %s, %v", req.Body, err)
	}
	m.ChatID, m.MessageID = sent.ChatID, sent.MessageID
	m.Message = messages.EditedDirectMessage(in, messages.DirectEdit{Status: "acknowledged", Actor: "Ivan", At: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)})
	e.bridge.answer("other", answerJSON(204, "application/json", ""))
	for _, id := range []string{"m/123", "other"} {
		m.MessageID = id
		if got := e.adapter.EditDirect(t.Context(), c, m); got.Kind != delivery.OutcomeOK {
			t.Fatal(got)
		}
	}
	seen := e.bridge.requests("other")
	if len(seen) != 3 || seen[1].Method != http.MethodPut || seen[1].RawPath != "/v1/direct-messages/m%2F123" || seen[2].Path != "/v1/direct-messages/other" || seen[1].Body != seen[2].Body || strings.Contains(seen[1].Body, "buttons") || !strings.Contains(seen[1].Body, "Acknowledged by Ivan") {
		t.Fatalf("edits %+v", seen)
	}
	e.bridge.answer("other", answerJSON(404, problemType, `{"class":"gone"}`))
	if got := e.adapter.EditDirect(t.Context(), c, m); got.Kind != delivery.OutcomeFatal || got.Reason != groups.PageDirectRefused {
		t.Fatal(got)
	}
}

func TestBridgeDirectOutcomes(t *testing.T) {
	e, c, m, _ := pageEnv(t)
	for _, tc := range []struct {
		status int
		body   string
		kind   delivery.OutcomeKind
		reason string
	}{
		{403, `{"class":"forbidden","reason":"bot_blocked"}`, delivery.OutcomeFatal, groups.PageBotBlocked},
		{403, `{"class":"forbidden","reason":"account_unavailable"}`, delivery.OutcomeFatal, groups.PageAccountUnavailable},
		{403, `{"class":"forbidden","REASON":"bot_blocked"}`, delivery.OutcomeFatal, groups.PageDirectMessagesNotAccepted},
		{403, `{"class":"forbidden","reason":"bot_blocked","REASON":"account_unavailable"}`, delivery.OutcomeFatal, groups.PageBotBlocked},
		{500, `{"CLASS":"invalid"}`, delivery.OutcomeTransient, ""},
		{500, `{"class":"transient","CLASS":"invalid"}`, delivery.OutcomeTransient, ""},
		{403, `{"class":"forbidden","detail":"private-user"}`, delivery.OutcomeFatal, groups.PageDirectMessagesNotAccepted},
		{401, `{"class":"forbidden","reason":"bot_blocked"}`, delivery.OutcomeFatal, groups.PageDirectRefused},
		{400, `{"class":"invalid"}`, delivery.OutcomeFatal, groups.PageDirectRefused},
		{404, `{"class":"gone"}`, delivery.OutcomeFatal, groups.PageDirectRefused},
		{404, `{}`, delivery.OutcomeUnknown, ""},
		{501, `{"class":"transient"}`, delivery.OutcomeTransient, ""},
		{429, `{"class":"rate_limited","scope":"channel"}`, delivery.OutcomeRetryAfter, ""},
		{201, `{"message_id":"m","replayed":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":"m","chat_id":"c\u0000","replayed":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":"m\u0000","chat_id":"c","replayed":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":"m\ud800","chat_id":"c","replayed":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":"m","chat_id":"c\udc00","replayed":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":null,"chat_id":"c","replayed":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":"m","chat_id":"c` + "\xff" + `","replayed":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":"m","chat_id":"c"}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":"m","CHAT_ID":"c","replayed":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":"m","chat_id":null,"CHAT_ID":"c","replayed":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":"m","chat_id":"c","REPLAYED":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"MESSAGE_ID":"m","chat_id":"c","replayed":false}`, delivery.OutcomeUnknown, ""},
		{201, `{"message_id":"m","chat_id":"","replayed":true}`, delivery.OutcomeUnknown, ""},
	} {
		e.bridge.answer("other", answerJSON(tc.status, problemType, tc.body, "Retry-After", "3"))
		got := e.adapter.SendDirect(t.Context(), c, m)
		if got.NotSent || got.Kind != tc.kind || got.Reason != tc.reason || got.Error != "" || got.Kind == delivery.OutcomeRetryAfter && (got.Scope != delivery.ScopeConnection || got.RetryAfter != 3*time.Second) {
			t.Errorf("%s: %+v", tc.body, got)
		}
	}
	const fields = `"message_id":"m","chat_id":"c","replayed":false`
	const extensions = `"MESSAGE_ID":"other","CHAT_ID":"foreign","REPLAYED":true,"metadata":{"note":"\u0000"}`
	for _, body := range []string{"{" + fields + "," + extensions + "}", "{" + extensions + "," + fields + "}"} {
		e.bridge.answer("other", answerJSON(http.StatusCreated, "application/json", body))
		got := e.adapter.SendDirect(t.Context(), c, m)
		if got.Kind != delivery.OutcomeOK || got.MessageID != "m" || got.ChatID != "c" || got.Replayed {
			t.Errorf("extensions changed the Page binding or replay flag: %+v", got)
		}
	}
}

func TestBridgeDirectSupport(t *testing.T) {
	e, c, m, in := pageEnv(t)
	send := func() delivery.DirectOutcome { return e.adapter.SendDirect(t.Context(), c, m) }
	m.BridgeInbound = false
	if got := send(); got.Reason != groups.PageNoAccountLink {
		t.Fatal(got)
	}
	m.BridgeInbound = true
	m.ConnectionVersion++
	if got := send(); got.Kind != delivery.OutcomeTransient || !got.NotSent {
		t.Fatal(got)
	}
	m.ConnectionVersion--
	e.targets.err = errors.New("private-user")
	if got := send(); got.Kind != delivery.OutcomeTransient || !got.NotSent || got.Error != "" {
		t.Fatal(got)
	}
	e.targets.err = ErrNoTarget
	if got := send(); got.Reason != groups.PageConnectionDeleted {
		t.Fatal(got)
	}
	e.targets.err = nil
	e.targets.failed = &Result{Classification: Classification{Class: ClassTransient}, Unanswered: true}
	if got := send(); got.Kind != delivery.OutcomeTransient || got.NotSent {
		t.Fatal("a failed getInfo request must spend a retry")
	}
	e.targets.failed = nil
	// A fresh read after the positive cached answer, then a second
	// attempt with the stored answer. Neither may send a Page.
	legacy := validInfo(t, set("capabilities.direct_messages", "Pages", true))
	e.bridge.answer("info", answerJSON(http.StatusOK, "application/json", string(legacy)))
	e.clock.Advance(DefaultInfoMaxAge)
	for range 2 {
		if got := send(); got.Reason != groups.PageNoAccountLink || !got.NotSent {
			t.Fatalf("an unknown extension enabled Pages: %+v", got)
		}
	}
	if len(e.bridge.requests("info")) != 2 {
		t.Fatal("expected one refresh")
	}
	if len(e.bridge.requests("other")) != 0 {
		t.Fatal("unsupported calls")
	}
	info, err := ParseInfo(validInfo(t, func(v map[string]any) {
		del("capabilities", "buttons")(v)
		set("capabilities", "direct_messages", map[string]any{"pages": true, "bot_can_start": true})(v)
	}))
	if err != nil {
		t.Fatal(err)
	}
	e.targets.fixed = &info
	m.Message, err = messages.BridgeDirectMessage(in, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	e.bridge.answer("other", answerJSON(201, "application/json", `{"message_id":"m","chat_id":"c","replayed":false}`))
	if got := send(); got.Kind != delivery.OutcomeOK {
		t.Fatal(got)
	}
	sent := e.bridge.requests("other")[0]
	if sent.Header.Get("Idempotency-Key") != c.Key || strings.Contains(sent.Body, "buttons") || !strings.Contains(sent.Body, "Open the Alert Group in Muster") {
		t.Fatalf("plain Page %s", sent.Body)
	}
}

type delayedRecord struct{ real, business *clock.Manual }

func (r delayedRecord) Record(context.Context, outbound.Record) {
	r.real.Advance(5 * time.Second)
	r.business.Advance(20 * time.Second)
}

func TestBridgeDirectHoldAtReceipt(t *testing.T) {
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		status       int
		body, header string
		delay        time.Duration
	}{
		{429, `{"class":"rate_limited","scope":"channel"}`, at.Add(30 * time.Second).Format(http.TimeFormat), 30 * time.Second},
		{500, `{"class":"rate_limited","scope":"channel"}`, "9", 9 * time.Second},
		{500, `{"class":"rate_limited","CLASS":"invalid"}`, "9", 9 * time.Second},
		{500, `{"CLASS":"rate_limited"}`, "9", 0},
		{429, `{"class":"transient"}`, "9", 0},
		{500, `{"class":"rate_limited"}`, "901", 0},
	} {
		for _, record := range []bool{true, false} {
			recorder := delayedRecord{clock.NewManual(at), clock.NewManual(at.Add(time.Hour))}
			n := network(t, nil)
			n.Real = recorder.real
			if record {
				n.Recorder = recorder
			}
			srv := startStandIn(t, answerJSON(tc.status, problemType, tc.body, "Retry-After", tc.header))
			c := newClient(t, n, Settings{BaseURL: srv.srv.URL, Token: testToken, Business: recorder.business, Owner: outbound.Owner{Connection: 1, PublicID: "CNAAAAAAAAAAA1"}})
			var holds int
			ctx := context.WithValue(t.Context(), directHoldKey{}, func(_ context.Context, o delivery.Outcome) {
				holds++
				if o.Kind != delivery.OutcomeRetryAfter || o.Scope != delivery.ScopeConnection || o.RetryAfter != tc.delay || !recorder.real.Now().Equal(at) {
					t.Fatalf("status=%d record=%t received %+v after %v", tc.status, record, o, recorder.real.Now().Sub(at))
				}
			})
			_, r := c.sendPage(ctx, outbound.ClassDelivery, "direct/"+directID, gen.DirectMessageInput{UserExternalId: "private", Body: "hello"})
			out := directOutcome(r, true)
			if tc.delay == 0 {
				if holds != 0 || out.Kind != delivery.OutcomeTransient {
					t.Fatalf("status=%d record=%t, holds=%d, result=%+v", tc.status, record, holds, out)
				}
				continue
			}
			if holds != 1 || out.Kind != delivery.OutcomeRetryAfter || out.Scope != delivery.ScopeConnection || out.RetryAfter != tc.delay || !r.limitedAt.Equal(at) || !r.businessAt.Equal(at.Add(time.Hour)) || record != recorder.business.Now().After(r.businessAt) {
				t.Fatalf("status=%d record=%t, holds=%d, result=%+v", tc.status, record, holds, out)
			}
		}
	}
}

func TestBridgeHoldAfterInfo(t *testing.T) {
	for _, op := range []string{"publish", "edit", "reply"} {
		t.Run(op, func(t *testing.T) {
			e, _, _, _ := pageEnv(t)
			c := call(groups.Quiet, "key")
			c.CheckConnectionHold = func(context.Context) *delivery.Outcome {
				return &delivery.Outcome{Kind: delivery.OutcomeRetryAfter, Scope: delivery.ScopeConnection, NotSent: true, RetryAfter: 3 * time.Second}
			}
			var result delivery.Outcome
			switch op {
			case "publish":
				result = e.adapter.Publish(t.Context(), c, delivery.Message{})
			case "edit":
				result = e.adapter.Update(t.Context(), c, "m", delivery.Message{})
			case "reply":
				result = e.adapter.Reply(t.Context(), c, delivery.Root{MessageID: "m"}, delivery.Message{})
			}
			if !result.NotSent || result.Kind != delivery.OutcomeRetryAfter || result.Scope != delivery.ScopeConnection || len(e.bridge.seen()) != 1 {
				t.Fatalf("request passed a hold after info: %+v", result)
			}
		})
	}
}
