// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package requestlog

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/buttons"
	"github.com/muster-io/muster/internal/keyring"
	"github.com/muster-io/muster/internal/outbound"
)

// testKeys sign action ids with a fixed MAC: the masking reads their structure, never their signature.
type testKeys struct{}

func (testKeys) Sign(keyring.Purpose, []byte) ([]byte, string, error) {
	return bytes.Repeat([]byte{0xa5}, 32), "k-0123456789abcdef", nil
}

func (testKeys) VerifyPrefix(keyring.Purpose, string, []byte, []byte) (bool, error) {
	return false, nil
}

func (testKeys) KeyIDs() []string { return nil }

func signed(t *testing.T, subject buttons.Subject, command string) string {
	t.Helper()
	id, _, err := buttons.Sign(testKeys{}, buttons.Action{Subject: subject, PublicID: "AGK7M3QX9P2RTA",
		Command: command})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// callbackSecret stands for the callback secret of a Mattermost button: an HMAC-SHA256 in base64url.
var callbackSecret = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, 32))

// linkToken is an Account link token: 32 bytes in base64url, 43 characters.
func linkToken(b byte) string {
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32))
}

// TestMaskShape covers the shape masking of C-23.FR-3 and C-23.AC-3: signed action ids — nested in a Mattermost post,
// in a Telegram keyboard and a Bridge envelope, in text, in a query and behind JSON escapes — the token of `/start`
// in its forms, and the token of an account_link event wherever it stands in the JSON, escaped or not, are
// [redacted]; what only resembles them is kept.
func TestMaskShape(t *testing.T) {
	ack, resolve := signed(t, buttons.SubjectRoot, buttons.CommandAcknowledge), signed(t, buttons.SubjectReply,
		buttons.CommandResolve)
	test := signed(t, buttons.SubjectTest, buttons.CommandSnooze)
	tok, other := linkToken(1), linkToken(2)
	escaped := func(s string) string { // every character as \uXXXX
		var b strings.Builder
		for _, r := range s {
			fmt.Fprintf(&b, `\u%04x`, r)
		}
		return b.String()
	}
	tests := []struct {
		name     string
		in       string
		gone     []string
		want     string
		contains []string
	}{
		{name: "a Mattermost post", in: `{"channel_id":"c1","props":{"attachments":[{"actions":[{"id":"ack",` +
			`"integration":{"url":"http://muster/cb","context":{"action":"` + ack + `","key_id":"k-0123456789abcdef",` +
			`"secret":"` + callbackSecret + `"}}},` +
			`{"id":"res","integration":{"context":{"action":"` + resolve + `", "key_id" : "k-fedcba9876543210"}}}]}]}}`,
			gone: []string{ack, resolve, "k-0123456789abcdef", "k-fedcba9876543210", callbackSecret},
			contains: []string{`"action":"[redacted]","key_id":"[redacted]","secret":"[redacted]"`,
				`"channel_id":"c1"`}},
		{name: "a Mattermost post echoed in a JSON string", in: `{"message":"echo {\"context\":{\"action\":\"` + ack +
			`\",\"key_id\":\"k-0123456789abcdef\",\"secret\":\"` + callbackSecret + `\"}}"}`,
			gone:     []string{ack, "k-0123456789abcdef", callbackSecret},
			contains: []string{`\"key_id\":\"[redacted]\",\"secret\":\"[redacted]\"`}},
		{name: "a press in a form", in: "payload=" + url.QueryEscape(`{"context":{"key_id":"k-0123456789abcdef",`+
			`"secret":"`+callbackSecret+`"}}`), gone: []string{"k-0123456789abcdef", callbackSecret}},
		{name: "a Telegram keyboard", in: `{"chat_id":-100,"reply_markup":{"inline_keyboard":[[{"text":"Ack",` +
			`"callback_data":"` + ack + `"},{"text":"Snooze","callback_data":"` + test + `"}]]}}`,
			gone: []string{ack, test}, contains: []string{`"callback_data":"[redacted]"`, `"text":"Snooze"`}},
		{name: "a Bridge envelope", in: `{"buttons":[{"label":"Resolve","data":"` + resolve + `","style":"success"}]}`,
			want: `{"buttons":[{"label":"Resolve","data":"[redacted]","style":"success"}]}`},
		{name: "text and a query", in: "pressed " + ack + ", then ?data=" + resolve + "&x=1",
			want: "pressed [redacted], then ?data=[redacted]&x=1"},
		{name: "an escaped action id", in: `{"callback_data":"` + escaped(ack) + `","text":"\u0410ck"}`,
			gone: []string{escaped(ack)}, want: `{"callback_data":"[redacted]","text":"\u0410ck"}`},
		{name: "a 51-character run that is no action id", in: `{"id":"` + strings.Repeat("Q", 51) + `"}`,
			want: `{"id":"` + strings.Repeat("Q", 51) + `"}`},
		{name: "/start in an update", in: `{"result":[{"message":{"text":"/start ` + tok + `"}}]}`,
			want: `{"result":[{"message":{"text":"/start [redacted]"}}]}`},
		{name: "/start with an escaped slash", in: `{"text":"\/start ` + tok + `"}`,
			want: `{"text":"\/start [redacted]"}`},
		{name: "/start to a named bot after an escaped newline", in: `{"text":"/start@muster_bot\n` + other + `"}`,
			want: `{"text":"/start@muster_bot\n[redacted]"}`},
		{name: "/start behind escapes", in: `{"text":"\u002fstart\u0020` + tok + `"}`, gone: []string{tok}},
		{name: "two /start in text", in: "/start " + tok + "/start " + other, want: "/start [redacted]/start [redacted]"},
		{name: "/start with 42 characters", in: "/start " + tok[:42], want: "/start " + tok[:42]},
		{name: "/start with 44 characters", in: "/start " + tok + "A", want: "/start " + tok + "A"},
		{name: "/start without a token", in: "/start", want: "/start"},
		{name: "an account_link event among events", in: `{"events":[{"id":"e1","token":"` + tok +
			`","type":"account_link","user":{"id":"u1"}},{"id":"e2","type":"press","data":"x","token":"` + other +
			`"}],"next_cursor":"c"}`,
			want: `{"events":[{"id":"e1","token":"[redacted]","type":"account_link","user":{"id":"u1"}},` +
				`{"id":"e2","type":"press","data":"x","token":"` + other + `"}],"next_cursor":"c"}`},
		{name: "an escaped account_link token, repeated in text", in: `{"type":"account_link","token":"` +
			escaped(tok) + `","note":"got ` + tok + `"}`, gone: []string{tok, escaped(tok)},
			contains: []string{`"token":"[redacted]"`, `"note":"got [redacted]"`}},
		{name: "a short account_link token", in: `{"type":"account_link","token":"ab","x":"abc"}`,
			want: `{"type":"account_link","token":"[redacted]","x":"abc"}`},
		{name: "account_link that is no JSON", in: `account_link token ` + tok, want: `account_link token ` + tok},
		{name: "nothing to mask", in: `{"message":"ok","n":1e400}`, want: `{"message":"ok","n":1e400}`},
	}
	for _, tt := range tests {
		got := maskShape(tt.in)
		if tt.want != "" && got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
		for _, g := range tt.gone {
			if strings.Contains(got, g) {
				t.Errorf("%s: %q is left in %s", tt.name, g, got)
			}
		}
		for _, c := range tt.contains {
			if !strings.Contains(got, c) {
				t.Errorf("%s: %s lacks %s", tt.name, got, c)
			}
		}
		if json.Valid([]byte(tt.in)) && !json.Valid([]byte(got)) {
			t.Errorf("%s: the masked JSON is no longer JSON: %s", tt.name, got)
		}
	}
}

// TestTextOf covers the bodies of C-23.FR-2 and C-23.AC-4: a 40 KB body is kept as its first 16 KB, cut at a
// character boundary, marked cut with its full size; a body of exactly the limit is not cut; bytes that are not UTF-8
// and NUL are replaced; the masking comes before the cut, so a secret at the edge leaves nothing of itself.
func TestTextOf(t *testing.T) {
	big := []byte(strings.Repeat("é", 20480)) // 2 bytes each: 40,960 bytes
	text, full, cut := textOf(big)
	if len(text) > BodyMax || len(text) < BodyMax-1 || !utf8.ValidString(text) || full != 40960 || !cut ||
		!strings.HasPrefix(string(big), text) {
		t.Errorf("40 KB: %d bytes, valid %v, full %d, cut %v", len(text), utf8.ValidString(text), full, cut)
	}
	odd := append([]byte("a"), big...)
	if text, _, _ := textOf(odd); len(text) != BodyMax-1 || !utf8.ValidString(text) {
		t.Errorf("a cut inside a character: %d bytes", len(text))
	}
	exact := []byte(strings.Repeat("a", BodyMax))
	if text, full, cut := textOf(exact); text != string(exact) || full != BodyMax || cut {
		t.Errorf("exactly the limit: %d bytes, full %d, cut %v", len(text), full, cut)
	}
	if text, full, cut := textOf([]byte("ok\xff\xfe!\x00end")); text != "ok\uFFFD!\uFFFDend" || full != 9 ||
		cut {
		t.Errorf("not UTF-8: %q, %d, %v", text, full, cut)
	}
	if text, full, cut := textOf(nil); text != "" || full != 0 || cut {
		t.Errorf("no body: %q, %d, %v", text, full, cut)
	}
	tok := linkToken(3)
	edge := append(bytes.Repeat([]byte("x"), BodyMax-30), []byte("/start "+tok+" and more")...)
	text, full, cut = textOf(edge)
	if strings.Contains(text, tok[:10]) || !strings.HasSuffix(text, "/start [redacted] and more") || cut ||
		full != int64(len(edge)) {
		t.Errorf("a token at the edge: ...%q, full %d, cut %v", text[len(text)-40:], full, cut)
	}
	if got := sanitize("fine ✓"); got != "fine ✓" {
		t.Errorf("sanitize changed valid text: %q", got)
	}
}

// slackPayload is a block_actions payload as Slack sends it (F-093): the verification token, the response_url, the
// signed action id of the pressed button and those of the message's buttons and Snooze menu.
func slackPayload(t *testing.T, responseURL string, values ...string) string {
	t.Helper()
	elements := []any{}
	for _, v := range values {
		elements = append(elements, map[string]any{"type": "button", "action_id": "ack", "value": v})
	}
	elements = append(elements, map[string]any{"type": "static_select", "action_id": "snooze",
		"options": []any{map[string]any{"text": map[string]any{"type": "plain_text", "text": "4h"}, "value": values[0]}}})
	b, err := json.Marshal(map[string]any{"type": "block_actions", "token": "Vt0kenOfTheApp99",
		"api_app_id": "A0MUSTERDEVB", "user": map[string]any{"id": "U0FAKEALICE", "name": "alice"},
		"container": map[string]any{"type": "message_attachment", "message_ts": "1.000001", "channel_id": "C0FAKEALERTS"},
		"message": map[string]any{"attachments": []any{map[string]any{"blocks": []any{map[string]any{"type": "actions",
			"block_id": "muster_actions", "elements": elements}}}}},
		"response_url": responseURL,
		"actions": []any{map[string]any{"action_id": "snooze", "block_id": "muster_actions", "type": "static_select",
			"selected_option": map[string]any{"value": values[0]}}, map[string]any{"action_id": "ack", "value": values[0]}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestMaskSlack covers C-24.FR-14 and C-23.FR-3 for Slack: a value of X-Slack-Signature wherever it stands; the
// response_url — on hooks.slack.com or on the fake server's address — plain, with JSON-escaped slashes and
// percent-encoded, and as the value of the member response_url in JSON and in the form a press arrives in, as it
// arrived and with Slack's escaped slashes; the payload's verification token; and the signed action ids of the form,
// whose `%22` the form joins to them, are [redacted], and the form stays a form with a JSON payload. What only
// resembles them is kept.
func TestMaskSlack(t *testing.T) {
	ack, resolve := signed(t, buttons.SubjectRoot, buttons.CommandAcknowledge), signed(t, buttons.SubjectRoot,
		buttons.CommandResolve)
	sig := strings.Repeat("0a1B", 16)
	hooks := "https://hooks.slack.com/actions/T0123ABCD/4567890123/aBcDeF0123456789xyz"
	fake := "http://127.0.0.1:18097/actions/T0MUSTERDEVB/7/0123456789abcdef01234567"
	slackEscaped := func(s string) string { return strings.ReplaceAll(s, "/", `\/`) }
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"a signature in text", "got v0=" + sig + ", refused", "got [redacted], refused"},
		{"a signature percent-encoded", "sig=v0%3D" + sig + "&x=1", "sig=[redacted]&x=1"},
		{"63 hex digits", "v0=" + sig[:63], "v0=" + sig[:63]},
		{"a response_url in text", "posted to " + hooks + " at once", "posted to [redacted] at once"},
		{"a response_url in another case", "HTTPS://Hooks.Slack.com/actions/T0/1/abc", "[redacted]"},
		{"a response_url with escaped slashes", `see ` + slackEscaped(hooks) + ` now`, `see [redacted] now`},
		{"a response_url percent-encoded", "u=" + url.QueryEscape(hooks) + "&v=1", "u=[redacted]&v=1"},
		{"a response_url percent-encoded in lower case", "u=https%3a%2f%2fhooks.slack.com%2factions%2fT0%2f1%2fabc",
			"u=[redacted]"},
		{"a response_url escaped, then percent-encoded", url.QueryEscape(slackEscaped(hooks)), "[redacted]"},
		{"an incoming webhook", "https://hooks.slack.com/services/T0/B0/xyz", "[redacted]"},
		{"the fake's address", "posted to " + fake, "posted to http://127.0.0.1:18097[redacted]"},
		{"the fake's address percent-encoded", url.QueryEscape(fake), "http%3A%2F%2F127.0.0.1%3A18097[redacted]"},
		{"a response_url member in JSON", `{"response_url":"` + slackEscaped(fake) + `","n":1}`,
			`{"response_url":"[redacted]","n":1}`},
		{"a response_url member of another address", `{"response_url" : "ftp:\/\/x\"y", "n":1}`,
			`{"response_url" : "[redacted]", "n":1}`},
		{"a response_url member in a form", "payload=%7B%22response_url%22%3A%22ftp%3A%2F%2Fx%5C%22y%22%2C%22n%22%3A1%7D",
			"payload=%7B%22response_url%22%3A%22[redacted]%22%2C%22n%22%3A1%7D"},
		{"the token of a Slack payload", `{"token":"Vt0ken","api_app_id":"A0"}`, `{"token":"[redacted]","api_app_id":"A0"}`},
		{"a token of something else", `{"token":"keep","type":"other"}`, `{"token":"keep","type":"other"}`},
		{"the outbound URL of an answer", "http://127.0.0.1:18097[redacted]", "http://127.0.0.1:18097[redacted]"},
		{"Slack's Web API", "https://slack.com/api/chat.postEphemeral", "https://slack.com/api/chat.postEphemeral"},
		{"actions without an address", "/actions/x and hooks.slack.com", "/actions/x and hooks.slack.com"},
		{"a GitHub Actions link is kept", "see https://github.com/o/r/actions/runs/12345/job/678 for the run",
			"see https://github.com/o/r/actions/runs/12345/job/678 for the run"},
		{"a GitHub Actions log link is kept", "https://github.com/o/r/actions/runs/99/logs",
			"https://github.com/o/r/actions/runs/99/logs"},
		{"a GitHub Actions link percent-encoded is kept",
			url.QueryEscape("https://github.com/o/r/actions/runs/12345/job/678"),
			url.QueryEscape("https://github.com/o/r/actions/runs/12345/job/678")},
		{"a GitHub Actions link with escaped slashes is kept",
			`{"u":"https:\/\/github.com\/o\/r\/actions\/runs\/7\/job\/8"}`,
			`{"u":"https:\/\/github.com\/o\/r\/actions\/runs\/7\/job\/8"}`},
		{"actions in capitals are no response_url", "http://127.0.0.1:18097/ACTIONS/T0MUSTERDEVB/7/0123456789abcdef",
			"http://127.0.0.1:18097/ACTIONS/T0MUSTERDEVB/7/0123456789abcdef"},
		{"the fake's address of the app a", "http://127.0.0.1:18097/actions/T0MUSTERDEVA/3/0123456789abcdef01234567",
			"http://127.0.0.1:18097[redacted]"},
		{"an Enterprise Grid team", "http://127.0.0.1:18097/actions/E0ENTERPRISE/3/abc",
			"http://127.0.0.1:18097[redacted]"},
		{"a signed action id after a percent-encoded character", "%41" + ack + "%22", "%41[redacted]%22"},
		{"a run after a percent sign that is no escape", "%zz" + ack, "%zz" + ack},
	}
	for _, tt := range tests {
		if got := maskShape(tt.in); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
	}

	for _, address := range []string{hooks, fake} {
		payload := slackPayload(t, address, ack, resolve)
		for _, form := range []string{"payload=" + url.QueryEscape(payload),
			"payload=" + url.QueryEscape(slackEscaped(payload)), payload} {
			got := maskShape(form)
			for _, secret := range []string{ack, resolve, "Vt0kenOfTheApp99", address, url.QueryEscape(address),
				slackEscaped(address), url.QueryEscape(slackEscaped(address)), "/actions/", "actions%2F", `actions\/`} {
				if strings.Contains(got, secret) {
					t.Errorf("%q is left in %s", secret, got)
				}
			}
			p := got
			if rest, ok := strings.CutPrefix(got, "payload="); ok {
				v, err := url.ParseQuery(got)
				if err != nil {
					t.Fatalf("the masked form is no form: %v", err)
				}
				p = v.Get("payload")
				if rest == "" || p == "" {
					t.Fatalf("no payload in %s", got)
				}
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(p), &m); err != nil {
				t.Fatalf("the masked payload is no JSON: %v: %s", err, p)
			}
			if m["type"] != "block_actions" || m["token"] != redacted || m["response_url"] != redacted ||
				m["user"].(map[string]any)["id"] != "U0FAKEALICE" {
				t.Errorf("masked payload %v", m)
			}
			if n := strings.Count(p, redacted); n != 7 {
				t.Errorf("%d values masked in %s, want 7", n, p)
			}
		}
	}
}

// TestMaskSocketTicket covers C-24.FR-14 and C-23.FR-3 for the ticket of a Socket Mode address (F-100): in the answer
// of apps.connections.open as Slack and Go encode it, with escaped slashes, percent-encoded, in a form, in capitals and
// wherever the ticket stands in the query, its value is [redacted] up to the end of the value; a ticket= that is not
// in a ws or wss address is kept.
func TestMaskSocketTicket(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"Slack's answer", `{"ok":true,"url":"wss:\/\/wss-primary.slack.com\/link\/?ticket=1a2b3c4d-5e6f-7a8b-9c0d` +
			`-e1f2a3b4c5d6&app_id=A0MUSTERDEVB"}`,
			`{"ok":true,"url":"wss:\/\/wss-primary.slack.com\/link\/?ticket=[redacted]&app_id=A0MUSTERDEVB"}`},
		{"plain JSON", `"url":"wss://wss-primary.slack.com/link/?ticket=abc-123&app_id=A0X"`,
			`"url":"wss://wss-primary.slack.com/link/?ticket=[redacted]&app_id=A0X"`},
		{"Go's JSON, & escaped", `{"ok":true,"url":"ws://127.0.0.1:18097/link/?ticket=0a1b2c3d4e5f60718293a4b5c6d7e8f9` +
			`\u0026app_id=A0MUSTERDEVB"}`, `{"ok":true,"url":"ws://127.0.0.1:18097/link/?ticket=[redacted]` +
			`\u0026app_id=A0MUSTERDEVB"}`},
		{"percent-encoded", "u=wss%3A%2F%2Fwss-primary.slack.com%2Flink%2F%3Fticket%3Dabc%2B1%2F2%3D%26app_id%3DA0X&v=1",
			"u=wss%3A%2F%2Fwss-primary.slack.com%2Flink%2F%3Fticket%3D[redacted]%26app_id%3DA0X&v=1"},
		{"escaped, then percent-encoded", "wss%3A%5C%2F%5C%2Fh.slack.com%5C%2Flink%5C%2F%3Fticket%3Dabc%22",
			"wss%3A%5C%2F%5C%2Fh.slack.com%5C%2Flink%5C%2F%3Fticket%3D[redacted]%22"},
		{"the ticket after another parameter", "wss://h.slack.com/link/?app_id=A0X&ticket=abc",
			"wss://h.slack.com/link/?app_id=A0X&ticket=[redacted]"},
		{"after an escaped &", `"wss://h.slack.com/link/?app_id=A0X\u0026ticket=abc"`,
			`"wss://h.slack.com/link/?app_id=A0X\u0026ticket=[redacted]"`},
		{"after a percent-encoded &", "wss%3A%2F%2Fh%2Flink%2F%3Fapp_id%3DA%26ticket%3Dabc",
			"wss%3A%2F%2Fh%2Flink%2F%3Fapp_id%3DA%26ticket%3D[redacted]"},
		{"in capitals", "WSS://H.SLACK.COM/LINK/?TICKET=ABC&APP_ID=A", "WSS://H.SLACK.COM/LINK/?TICKET=[redacted]&APP_ID=A"},
		{"base64 characters", "wss://h/link/?ticket=ab+c/d=e#f", "wss://h/link/?ticket=[redacted]#f"},
		{"at the end of a text", "dial wss://h/link/?ticket=abc", "dial wss://h/link/?ticket=[redacted]"},
		{"in an error", `websocket "wss://h/link/?ticket=abc&app_id=A": 403`,
			`websocket "wss://h/link/?ticket=[redacted]&app_id=A": 403`},
		{"two addresses", "wss://a/?ticket=x and ws://b/?ticket=y", "wss://a/?ticket=[redacted] and ws://b/?ticket=[redacted]"},
		{"a label", "ticket=OPS-1 is open", "ticket=OPS-1 is open"},
		{"an https address", "https://example.org/?ticket=x", "https://example.org/?ticket=x"},
		{"another scheme ending in ws", "news://h/?ticket=x", "news://h/?ticket=x"},
		{"a parameter that only ends in ticket", "wss://h/?xticket=x", "wss://h/?xticket=x"},
		{"no ticket", "wss://h/link/?app_id=A", "wss://h/link/?app_id=A"},
		{"an address in another JSON string", `{"a":"wss://h/x","b":"https://y/?ticket=k"}`,
			`{"a":"wss://h/x","b":"https://y/?ticket=k"}`},
		{"an address in another JSON string, percent-encoded",
			"%7B%22a%22%3A%22wss%3A%2F%2Fh%2Fx%22%2C%22b%22%3A%22https%3A%2F%2Fy%2F%3Fticket%3Dk%22%7D",
			"%7B%22a%22%3A%22wss%3A%2F%2Fh%2Fx%22%2C%22b%22%3A%22https%3A%2F%2Fy%2F%3Fticket%3Dk%22%7D"},
		{"across a blank", "wss://h/x then ?ticket=k", "wss://h/x then ?ticket=k"},
	}
	for _, tt := range tests {
		if got := maskShape(tt.in); got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, got, tt.want)
		}
	}

	ticket := "0a1b2c3d4e5f60718293a4b5c6d7e8f9"
	answer, err := json.Marshal(map[string]any{"ok": true, "url": "wss://wss-primary.slack.com/link/?ticket=" + ticket +
		"&app_id=A0MUSTERDEVB"})
	if err != nil {
		t.Fatal(err)
	}
	for _, form := range []string{string(answer), strings.ReplaceAll(string(answer), "/", `\/`),
		"payload=" + url.QueryEscape(string(answer))} {
		got := maskShape(form)
		if strings.Contains(got, ticket) || !strings.Contains(got, "A0MUSTERDEVB") {
			t.Errorf("masked %s", got)
		}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(maskShape(string(answer))), &m); err != nil ||
		m["url"] != "wss://wss-primary.slack.com/link/?ticket=[redacted]&app_id=A0MUSTERDEVB" {
		t.Errorf("the masked answer is %v, %v", m, err)
	}
}

// TestMaskNotification is C-23.FR-3 and C-30.FR-10 revised for L2: the record of a sendNotification — by its
// operation, or by its path for a record without one — shows the contact and the text of every notification as
// [redacted], with or without an action, in the request, its answer and its error, whatever their length, while a
// short contact elsewhere in the record is kept; other operations keep members of those names.
func TestMaskNotification(t *testing.T) {
	w, _, _ := newTestWriter(&fakeQueries{}, 0)
	req := `{"contact":"+1","text":"Your Muster code: 123456. It is valid for 10 minutes. Do not share it.",` +
		`"language":"en"}`
	call := `{"contact":"+10000000001","text":"#7 DiskFull is firing","language":"ru","action":{"data":"d",` +
		`"label":"Press 1 to acknowledge"}}`
	for name, r := range map[string]outbound.Record{
		"code": {Operation: NotificationOperation, Method: http.MethodPost, URL: "http://gw/v1/notifications",
			RequestHeader: http.Header{"X-Count": {"+1"}}, RequestBody: []byte(req), Status: 400,
			ResponseBody: []byte(`{"title":"refused","detail":"bad","echo":{"contact":"+1","text":"t \"q\" 123456"}}`),
			Error:        `400: {"contact":"+1"}`},
		"call without operation": {Method: http.MethodPost, URL: "http://gw/prefix/v1/notifications?x=1",
			RequestBody: []byte(call), Status: 201, ResponseBody: []byte(`{"notification_id":"n1","replayed":false}`)},
	} {
		p := w.paramsOf(DirectionOutbound, r)
		all := p.RequestBody + p.ResponseBody.String + p.Error.String
		for _, gone := range []string{`"contact":"+1"`, "123456", "+10000000001", "DiskFull", `\"q\"`} {
			if strings.Contains(all, gone) {
				t.Errorf("%s: %q stays in %s", name, gone, all)
			}
		}
		if !strings.Contains(p.RequestBody, `"contact":"[redacted]","text":"[redacted]"`) {
			t.Errorf("%s: request %s", name, p.RequestBody)
		}
		if name == "code" && (string(p.RequestHeaders) != `{"X-Count":["+1"]}` ||
			!strings.Contains(p.ResponseBody.String, `"echo":{"contact":"[redacted]","text":"[redacted]"}`) ||
			p.Error.String != `400: {"contact":"[redacted]"}`) {
			t.Errorf("%s: headers %s, answer %s, error %s", name, p.RequestHeaders, p.ResponseBody.String, p.Error.String)
		}
		if name != "code" && (!strings.Contains(p.RequestBody, `"language":"ru"`) ||
			!strings.Contains(p.RequestBody, `"label":"Press 1 to acknowledge"`)) {
			t.Errorf("%s: request %s", name, p.RequestBody)
		}
	}
	other := w.paramsOf(DirectionOutbound, outbound.Record{Operation: "createPost", URL: "http://mm/api/v4/posts",
		RequestBody: []byte(`{"contact":"+1","text":"hello"}`)})
	if other.RequestBody != `{"contact":"+1","text":"hello"}` {
		t.Errorf("another operation: %s", other.RequestBody)
	}
	if got := maskNotification("no members here"); got != "no members here" {
		t.Errorf("maskNotification = %q", got)
	}
}

// TestMaskNotificationEscaped: a bridge's problem that quotes the request as JSON inside a JSON string, in the answer
// or in the error of the record, has its contact and text masked too, a short contact included; the same digits in
// free text are kept, which is the limit docs/operations/request-log.md states.
func TestMaskNotificationEscaped(t *testing.T) {
	w, _, _ := newTestWriter(&fakeQueries{}, 0)
	quoted := `{"title":"refused","detail":"got {\"contact\":\"1234\",\"text\":\"Your Muster code: 123456.\"}"}`
	p := w.paramsOf(DirectionOutbound, outbound.Record{Operation: NotificationOperation, Method: http.MethodPost,
		URL: "http://gw/v1/notifications", RequestBody: []byte(`{"contact":"1234","text":"x"}`), Status: 400,
		ResponseBody: []byte(quoted), Error: `400 refused: {\"contact\":\"1234\"} for 1234`})
	want := `{"title":"refused","detail":"got {\"contact\":\"[redacted]\",\"text\":\"[redacted]\"}"}`
	if p.ResponseBody.String != want {
		t.Errorf("answer %s", p.ResponseBody.String)
	}
	if p.Error.String != `400 refused: {\"contact\":\"[redacted]\"} for 1234` {
		t.Errorf("error %s", p.Error.String)
	}
}

func TestPrivateTelegramRequest(t *testing.T) {
	w, _, _ := newTestWriter(nil, 0)
	action := signed(t, buttons.SubjectDirect, buttons.CommandAcknowledge)
	for _, account := range []string{"500190823", `"500190823"`, redacted} {
		r := outbound.Record{Operation: "sendMessage", URL: "https://tg/sendMessage", Status: http.StatusOK,
			RequestBody:  []byte(`{"chat_id":` + account + `,"text":"Page · critical","callback_data":"` + action + `"}`),
			ResponseBody: []byte(`{"ok":true,"result":{"message_id":181,"chat":{"id":` + account + `,"type":"private"},"from":{"id":"500190824"},"text":"Page · critical"}}`),
			Error:        "refused " + account}
		p := w.paramsOf(DirectionOutbound, r)
		text := p.RequestBody + p.ResponseBody.String + p.Error.String
		if strings.Contains(text, "50019082") || strings.Contains(text, action) || !strings.Contains(text, `"message_id":181`) ||
			strings.Count(text, "Page · critical") != 2 || !json.Valid([]byte(p.RequestBody)) || !json.Valid([]byte(p.ResponseBody.String)) ||
			p.RequestBodyBytes != int64(len(r.RequestBody)) {
			t.Fatalf("unexpected masked record: %s", text)
		}
		r.ResponseBody = []byte(strings.Repeat("a", BodyMax-11) + `"id":500190824`)
		p = w.paramsOf(DirectionOutbound, r)
		if !p.ResponseBodyTruncated || strings.Contains(p.ResponseBody.String, "50019") {
			t.Fatal("an id survived truncation")
		}
	}
	for _, req := range []string{`{"chat_id":-100005}`, `{"chat_id":"@channel"}`} {
		p := w.paramsOf(DirectionOutbound, outbound.Record{Operation: "sendMessage", RequestBody: []byte(req), Status: http.StatusOK, ResponseBody: []byte(`{"chat":{"id":-100005}}`)})
		if p.RequestBody != req || p.ResponseBody.String != `{"chat":{"id":-100005}}` {
			t.Fatalf("changed a channel post: %s", p.RequestBody)
		}
	}
}

func TestPrivateTelegramEditAndPress(t *testing.T) {
	w, _, _ := newTestWriter(nil, 0)
	action := signed(t, buttons.SubjectDirect, buttons.CommandAcknowledge)
	press := `{"callback_query":{"data":"` + action + `","chat_instance":"ci-500190824","from":{"id":500190823,"first_name":"Presser 500190823"},"message":{"chat":{"id":500190824,"type":"private"},"message_id":42}}}`
	for _, r := range []outbound.Record{
		{Operation: "editMessageText", RequestBody: []byte(`{"chat_id":500190824,"message_id":42}`), Status: 400, ResponseBody: []byte(`{"description":"refused 500190824"}`), Error: "failed 500190824"},
		{Operation: OperationUpdate, RequestBody: []byte(press)},
		{Operation: "getUpdates", Status: 200, ResponseBody: []byte(`{"ok":true,"result":[` + press + `]}`)},
	} {
		row := w.paramsOf(DirectionOutbound, r)
		text := row.RequestBody + row.ResponseBody.String + row.Error.String
		if strings.Contains(text, "50019082") || strings.Contains(text, action) || !strings.Contains(text, `"message_id":42`) {
			t.Errorf("%s: sensitive fields were not masked", r.Operation)
		}
	}
}

func TestPrivateTelegramEscapedCallbacks(t *testing.T) {
	w, _, _ := newTestWriter(nil, 0)
	channel := `{"callback_query": {"from":{"id":8765,"username":"other"},"message":{"chat":{"type":"channel","id":-1234}}}}`
	private := `{"\u0063allback_qu\u0065ry":{"\u0069d":"cq-500190823","chat_instanc\u0065":"ci-500190824","d\u0061ta":"private-value",` +
		`"fr\u006fm":{"i\u0064":500190823,"u\u0073ername":"private-user","first_n\u0061me":"private-name"},` +
		`"m\u0065ssage":{"ch\u0061t":{"t\u0079pe":"pri\u0076ate","\u0069d":"500190824"},"message_id":42,"text":"Page"}}}`
	mixed := `{"CaLlBaCk_Query":{"Id":"cq-500190823","CHAT_Instance":"ci-500190824","DATA":"private-value",` +
		`"From":{"ID":500190823,"USERNAME":"private-user","fIRSt_Name":"private-name"},` +
		`"MESSAGE":{"ChAt":{"Type":"private","iD":500190824},"message_id":42,"text":"Page"}}}`
	for _, op := range []string{OperationUpdate, "getUpdates"} {
		for _, input := range []string{mixed, private, strings.Replace(mixed, "CaLlBaCk_Query", `\u0043ALLBACK_QUEry`, 1)} {
			for _, long := range []bool{false, true} {
				body := input
				if long {
					body = strings.Replace(body, `"text":"Page"`, `"text":"Page`+strings.Repeat("a", BodyMax)+`"`, 1)
				}
				direction := DirectionInbound
				r := outbound.Record{Operation: op, RequestBody: []byte(body)}
				if op == "getUpdates" {
					direction = DirectionOutbound
					body = `{"ok":true,"result":[` + channel + "," + body + `]}`
					r.RequestBody = nil
					r.Status = 200
					r.ResponseBody = []byte(body)
				}
				row := w.paramsOf(direction, r)
				got, cut, size := row.RequestBody, row.RequestBodyTruncated, row.RequestBodyBytes
				if op == "getUpdates" {
					got, cut, size = row.ResponseBody.String, row.ResponseBodyTruncated, row.ResponseBodyBytes
					if !strings.Contains(got, channel) {
						t.Error("masked an unrelated channel update")
					}
				}
				if cut != long || size != int64(len(body)) || !strings.Contains(got, redacted) ||
					strings.Contains(got, "50019082") || strings.Contains(got, "private-") ||
					!strings.Contains(got, `"message_id":42`) || !strings.Contains(got, "Page") ||
					(!long && !json.Valid([]byte(got))) {
					t.Errorf("%s, truncated %t: did not protect the private callback", op, long)
				}
			}
		}
	}
	for _, malformed := range []string{
		`{"callback_query":{"message":{"chat":{"type":"private","id":500190824`,
		`{"\u0043allback_que\u0072y":{"From":{"I\u0044":500190823,"UserNAME":"private-user"},"MESSAGE":{"chat":{"type":"pri\u0076ate"`,
		`{"update_id":[redacted],"CALLBA\u0043K_QUERY":{"FROM":{"Id":500190823,"USERNAME":"private-user"`,
		`{"ok":true,"result":[{"callback_query":{"from":{"ID":500190823},"message":{"chat":{"TYPE":"pri\u00`,
	} {
		if got, _, _ := textOf([]byte(malformed)); strings.Contains(got, "50019") || strings.Contains(got, "private-user") || !strings.Contains(got, redacted) {
			t.Fatal("incomplete private callback leaked")
		}
	}
	other := `{"label":"callback_query","id":123,"chat":{"type":"private"},"result":[` + channel + `]}`
	if got, _, _ := textOf([]byte(other)); got != other {
		t.Fatal("unrelated record changed")
	}
}

// Telegram merges repeated callback_query, message, chat and from keys.
// The part holding the account need not carry the chat type.
func TestPrivateTelegramCallbackParts(t *testing.T) {
	w, _, _ := newTestWriter(nil, 0)
	person := `"callback_query":{"from":{"id":500190823},"FROM":{"username":"private-user"},"DATA":"private-button","ID":"private-callback"}`
	chat := `"CaLLBaCk_\u0051ueRY":{"message":{"chat":{"t\u0059pe":"private"},"CHAT":{"I\u0044":500190824}},"MESSAGE":{"message_id":42,"text":"Page"}}`
	channel := `{"update_id":8,"callback_query":{"from":{"id":8765},"message":{"chat":{"id":-1234,"type":"channel"}}}}`
	action := signed(t, buttons.SubjectDirect, buttons.CommandSnooze)
	keyboard := `"message":{"message_id":42,"text":"Page","reply_markup":{"inline_keyboard":[[{"callb\u0061ck_data":"` + action + `"}]]}}`
	for i, parts := range []string{
		person + `,"CALLBACK_QUERY":{` + keyboard + `}`,
		`"callback_query":{"data":"` + action + `","data":null,"message":{"message_id":42,"text":"Page"}},` + person,
		person + `,"callback_query":{"data":"` + action + `","DATA":1,"message":{"message_id":42,"text":"Page"}}`,
		person + "," + chat, chat + "," + person,
		person + `,"callback_query":{"message":{"chat":{"type":"private"}},"message":{"chat":{"id":500190824},"message_id":42,"text":"Page"}}`,
		`"CALLBACK_QUERY":{"message":{"chat":{"id":500190824}},"from":{"ID":500190823}},"callback_query":{"MESSAGE":{"chat":{"type":"private"},"message_id":42,"text":"Page"},"DATA":"private-button"}`,
		person + `,"callback_query":{"message":{"chat":{"type":"private","id":500190824},"CHAT":1,"message_id":42,"text":"Page"}}`,
		person + `,"callback_query":{"message":{"chat":{"TYPE":"pri\u0076ate","type":"channel","id":500190824},"message_id":42,"text":"Page"}}`,
		`"callback_query":{"message":{"chat":{"type":"private"},"chat":{"type":"channel","id":500190824},"message_id":42,"text":"Page"}},` + person,
		`"callback_query":{"message":{"chat":{"ty\u0070e":"private","type":1},"message_id":42,"text":"Page"},"MESSAGE":false},` + person,
		person + `,"CALLBACK_QUERY":{"message":1,"MESSAGE":{"chat":{"TYPE":false,"TyPe":"private"},"message_id":42,"text":"Page"}}`,
	} {
		update := `{"update_id":9,` + parts + `}`
		for _, poll := range []bool{false, true} {
			var got string
			if poll {
				body := `{"ok":true,"result":[` + channel + "," + update + "," + channel + `]}`
				got = w.paramsOf(DirectionOutbound, outbound.Record{Operation: "getUpdates", Status: 200, ResponseBody: []byte(body)}).ResponseBody.String
			} else {
				got = w.paramsOf(DirectionInbound, outbound.Record{Operation: OperationUpdate, RequestBody: []byte(update)}).RequestBody
			}
			if !PrivateTelegramPress([]byte(update)) || !json.Valid([]byte(got)) || strings.Contains(got, action) ||
				strings.Contains(got, "50019082") || strings.Contains(got, "private-") ||
				!strings.Contains(got, redacted) || !strings.Contains(got, `"message_id":42`) || !strings.Contains(got, "Page") ||
				(poll && strings.Count(got, channel) != 2) {
				t.Errorf("callback parts %d, polling %t: private data exposed or unrelated data changed", i, poll)
			}
		}
	}
	if PrivateTelegramPress([]byte(channel)) {
		t.Error("channel press was mistaken for a private one")
	}
	cut := `{"update_id":9,` + person + `,"CaLlBaCk_\u0051uery":{"data":"` + action[:18]
	r := outbound.Record{ResponseBody: []byte(`{"ok":true,"result":[` + cut)}
	MaskTelegramPoll(&r)
	for _, body := range []string{maskPrivatePresses(cut), string(r.ResponseBody)} {
		if strings.Contains(body, "50019082") || strings.Contains(body, action[:18]) || strings.Contains(body, "private-") || !strings.Contains(body, redacted) {
			t.Error("incomplete press exposed private data")
		}
	}
}

// A private answer's record may hold only the provider's diagnostics.
func TestPrivateTelegramAnswerSize(t *testing.T) {
	w, _, _ := newTestWriter(nil, 0)
	for _, n := range []int64{500, BodyMax, BodyMax + 1} {
		r := outbound.Record{Operation: "answerCallbackQuery", RequestBody: []byte(`{"callback_query_id":"[redacted]"}`), Status: 400,
			ResponseBody:     []byte(`{"ok":false,"error_code":400,"description":"[redacted]"}`),
			RequestBodyBytes: n, ResponseBodyBytes: n + 1, Outcome: outbound.OutcomeUnknown}
		row := w.paramsOf(DirectionOutbound, r)
		if row.RequestBodyBytes != n || row.RequestBodyTruncated != (n > BodyMax) || row.ResponseBodyBytes != n+1 ||
			row.ResponseBodyTruncated != (n+1 > BodyMax) || row.ResponseBody.String != string(r.ResponseBody) ||
			row.RequestBody != string(r.RequestBody) || row.Status.Int32 != 400 || row.ErrorClass.String != "unknown" {
			t.Fatal("lost private answer diagnostics after masking")
		}
	}
}

func TestBridgePollCursor(t *testing.T) {
	w, _, _ := newTestWriter(nil, 0)
	action := signed(t, buttons.SubjectDirect, buttons.CommandAcknowledge)
	const ordinary = `{"id":"ordinary-event"}`
	const text = "How does direct_chat_id work?"
	const thread = `{"id":"ordinary-event","type":"thread_message","occurred_at":"2026-02-03T11:22:33Z",` +
		`"message_id":"root","thread_ref":null,"user":{"external_id":"someone"},"text":"` + text + `"}`
	const batch = `{"events":[` + ordinary + `],"next_cursor":"private-chat/direct_chat_id"}`
	private := `{"id":"private-event","user":{"external_id":"private-user"},"message_id":"private-message","padding":"` +
		strings.Repeat("x", BodyMax) + `","direct_\u0063hat_id":"private-chat"}`
	for _, tc := range []struct {
		name, body string
		status     int
		visible    bool
	}{
		{"ordinary", batch, 200, true},
		{"extension", `{"has_more":false,"events":[` + ordinary + `],"extra":{"events":[{"direct_chat_id":"private-extension"}]},"next_cursor":"x"}`, 200, true},
		{"thread", `{"events":[` + thread + `],"next_cursor":"x"}`, 200, true},
		{"field name as text", `{"events":[` + strings.Replace(thread, text, "direct_chat_id", 1) + `],"next_cursor":"x"}`, 200, true},
		{"mixed with extensions", `{"has_more":false,"events":[{"id":"private-id","DIRECT_\u0043HAT_ID" :null},` + thread +
			`,{"id":"private-press","d\u0061ta":"` + action + `","data":"other"},{"id":"private-malformed","data":{}}],"next_cursor":"x","extra":"private-extension"}`, 200, true},
		{"mixed", `{"events":[` + private + `,` + ordinary + `,{"id":"private-press","DATA":"` + action + `"}],"next_cursor":"private-chat"}`, 200, true},
		{"private", `{"events":[` + private + `],"next_cursor":"private-chat"}`, 200, false},
		{"failed", batch, 400, false},
		{"problem", `{"class":"invalid","detail":"refused private-chat"}`, 400, false},
		{"cut off", `{"events":[` + ordinary + `,{"id":"private-press"`, 200, false},
		{"ambiguous events", `{"events":[],"e\u0076ents":[` + ordinary + `],"next_cursor":"private-chat"}`, 200, false},
		{"ambiguous alias", `{"events":[` + ordinary + `],"EVENTS":[],"next_cursor":"x"}`, 200, false},
		{"ambiguous cursor", `{"next_cursor":"private-chat","NEXT_CURSOR":"x","events":[` + ordinary + `]}`, 200, false},
		{"invalid event", `{"events":[` + ordinary + `,"private-event"],"next_cursor":"private-chat"}`, 200, false},
		{"missing cursor", `{"events":[` + ordinary + `]}`, 200, false},
		{"invalid cursor", `{"events":[` + ordinary + `],"next_cursor":null}`, 200, false},
	} {
		r := outbound.Record{Operation: "pollEvents", URL: "https://example.org/v1/events?cursor=private-chat&wait=25",
			Status: tc.status, ResponseHeader: http.Header{"X-Echo": {"private-chat"}}, ResponseBody: []byte(tc.body)}
		if tc.status == 400 {
			r.Error = "invalid cursor private-chat"
		}
		p := w.paramsOf(DirectionOutbound, r)
		MaskBridgePoll(&r)
		again := w.paramsOf(DirectionOutbound, r)
		for _, row := range []string{strings.Join(texts(p), " "), strings.Join(texts(again), " "), string(r.ResponseBody)} {
			if strings.Contains(row, "private-") || strings.Contains(row, action) || strings.Contains(row, "padding") ||
				strings.Contains(row, `"has_more"`) || strings.Contains(row, `"extra"`) ||
				strings.Contains(row, text) != strings.Contains(tc.body, text) ||
				strings.Contains(row, "ordinary-event") != tc.visible {
				t.Errorf("%s lost ordinary diagnostics or exposed a private value", tc.name)
				break
			}
		}
		if p.ResponseBody != again.ResponseBody || p.ResponseBodyBytes != int64(len(tc.body)) || again.ResponseBodyBytes != p.ResponseBodyBytes ||
			p.ResponseBodyTruncated != (len(tc.body) > BodyMax) || again.ResponseBodyTruncated != p.ResponseBodyTruncated {
			t.Errorf("%s changed the masked body, original response size or truncation flag", tc.name)
		}
	}
	if !PrivateBridgeEvent([]byte(thread)) {
		t.Fatal("pushes and errors must still mask possible private echoes")
	}
}

func TestDirectMessageRecords(t *testing.T) {
	w, _, _ := newTestWriter(nil, 0)
	action := signed(t, buttons.SubjectDirect, buttons.CommandAcknowledge)
	const user = "U0PRIVATEPRESser"
	const chat = "D0PRIVATECHAT"
	payload := `{"type":"block_actions","user":{"id":"` + user + `"},"container":{"channel_id":"` + chat + `"},"actions":[{"value":"` + action + `"}]}`
	for _, tc := range []struct{ direction, op, body string }{
		{DirectionOutbound, "sendDirectMessage", `{"user_external_id":"` + user + `"}`},
		{DirectionOutbound, "editDirectMessage", `{"chat_id":"` + chat + `"}`},
		{DirectionOutbound, "pollEvents", ""},
		{DirectionInbound, OperationPush, `{"user":{"external_id":"` + user + `"}`},
		{DirectionInbound, OperationPush, `{"direct_chat_id":"` + chat + `","DIRECT_CHAT_ID":null}`},
		{DirectionInbound, OperationPush, `{"user":{"external_id":"` + user + `"},"direct_\u0063hat_id":"` + chat + `"}`},
		{DirectionInbound, OperationPush, `{"user":{"external_id":"` + user + `"},"data":"` + action + `"}`},
		{DirectionOutbound, "getUser", ""},
		{DirectionOutbound, "createDirectChannel", `["bot","` + user + `"]`},
		{DirectionOutbound, "createPost", `{"channel_id":"` + chat + `","props":{"attachments":[{"actions":[{"integration":{"context":{"action":"` + action + `"}}}]}]}}`},
		{DirectionOutbound, "chat.postMessage", `{"channel":"` + user + `"}`},
		{DirectionOutbound, "chat.update", `{"channel":"` + chat + `","ts":"1"}`},
		{DirectionInbound, OperationPress, `{"channel_id":"` + chat + `","user_id":"` + user + `","context":{"\u0061ction":"` + action + `","ACTION":"invalid"}}`},
		{DirectionInbound, OperationInteractive, "payload=" + url.QueryEscape(payload)},
		{DirectionInbound, OperationInteractive, `{"container":{"channel_id":"\u00440PRIVATECHAT","channel_id":"C123"},"user":{"id":"` + user + `"}}`},
		{DirectionInbound, OperationPress, `{"user_id":"` + user + `"`},
	} {
		echo := strings.Repeat("x", BodyMax-5) + chat + user
		r := outbound.Record{Operation: tc.op, URL: "https://example.org/api/v4/users/" + user + "?echo=" + chat, RequestHeader: http.Header{user: {chat}}, RequestBody: []byte(tc.body), Status: 429,
			ResponseHeader: http.Header{"X-Echo": {echo}, "Retry-After": {"8"}}, ResponseBody: []byte(`{"ok":false,"error":"ratelimited","echo":"` + echo + `"}`), Error: "echo " + chat + user}
		if tc.op == "pollEvents" {
			r.ResponseBody = append([]byte(`{"events":[{"direct_chat_id":"`+chat+`"}],"error":"ratelimited","other":`), append(r.ResponseBody, '}')...)
		}
		p := w.paramsOf(tc.direction, r)
		all := strings.Join(texts(p), " ")
		if strings.Contains(all, user) || strings.Contains(all, chat) || strings.Contains(all, action) || !strings.Contains(all, "ratelimited") ||
			!strings.Contains(string(p.ResponseHeaders), "Retry-After") || !p.ResponseBodyTruncated || p.ResponseBodyBytes != int64(len(r.ResponseBody)) || p.RequestBodyBytes != int64(len(tc.body)) {
			t.Errorf("%s lost diagnostics or exposed a private value", tc.op)
		}
	}
	for _, op := range []string{"createPost", "patchPost", "chat.postMessage", "chat.update"} {
		body := `{"channel":"C123","channel_id":"public","text":"diagnostic"}`
		p := w.paramsOf(DirectionOutbound, outbound.Record{Operation: op, RequestBody: []byte(body), Status: 400, ResponseBody: []byte(body), Error: "missing"})
		if p.RequestBody != body || p.ResponseBody.String != body || p.Error.String != "missing" {
			t.Errorf("%s changed a channel record", op)
		}
	}
	q := &fakeQueries{}
	writer, _, _ := newTestWriter(q, 0)
	ack := `{"envelope_id":"` + user + `"}`
	writer.RecordEnvelope(t.Context(), EnvelopeRecord{Operation: OperationInteractive, Envelope: []byte(`{"envelope_id":"` + user + `","payload":` + payload + `}`), Confirmation: []byte(ack), URL: "wss://socket/" + chat})
	row := q.inserts[0]
	if strings.Contains(strings.Join(texts(row), " "), "PRIVATE") || row.ResponseBodyBytes != int64(len(ack)) || !strings.Contains(row.ResponseBody.String, redacted) {
		t.Fatal("the envelope or its confirmation exposed a private id")
	}
}

func TestMaskEditor(t *testing.T) {
	for _, body := range []string{`{"text":"draft"}`, "malformed draft", ""} {
		header := http.Header{"Idempotency-Key": {"draft"}, "draft": {"private"}}
		r := outbound.Record{RequestBody: []byte(body), ResponseBody: []byte(body), RequestHeader: header,
			ResponseHeader: header, Error: "draft", Operation: "editMessage", Status: http.StatusForbidden}
		maskEditor(&r)
		want := privateBody
		if body == "" {
			want = ""
		}
		if string(r.RequestBody) != want || string(r.ResponseBody) != want || r.Error != redacted ||
			len(r.ResponseHeader)+len(r.RequestHeader) != 0 || r.Status != http.StatusForbidden || r.Operation != "editMessage" {
			t.Fatalf("masked record: %+v", r)
		}
	}
}

func TestMaskTelegramEditorCopies(t *testing.T) {
	const (
		marker   = "synthetic-draft-288-917"
		address  = `"message_id":46,"chat":{"id":-1002},"is_automatic_forward":true,"forward_origin":{"type":"channel","chat":{"id":-1001},"message_id":45}`
		ordinary = `{"message":{ "text":"ordinary alert with 🧪 Test message", "is_automatic_forward":true, "message_id":9007199254740993 }}`
	)
	for _, msg := range []string{
		`"message":{"text":"🧪 Test message\n` + marker + `",` + address + `}`,
		`"edited_message":{` + address + `,"entities":[{"url":"` + marker + `"}],"text":"\ud83e\uddea Тестовое сообщение\n` + marker + `"}`,
		`"message":{"reply_to_message":{` + address + `,"text":"🧪 Test message\n` + marker + `"}}`,
	} {
		body := `{"update_id":42,` + msg + `}`
		raw := []byte(body)
		webhook, size, cut := recordTextOf(raw, false, "", 0)
		poll := outbound.Record{ResponseBody: []byte(`{"ok":true,"result":[` + body + "," + ordinary + "]}")}
		MaskTelegramPoll(&poll)
		if size != int64(len(body)) || cut || string(raw) != body || !bytes.Contains(poll.ResponseBody, []byte(ordinary)) {
			t.Fatalf("lost original update, size or adjacent diagnostic: %s", poll.ResponseBody)
		}
		for _, got := range []string{webhook, string(poll.ResponseBody)} {
			if strings.Contains(got, marker) || !strings.Contains(got, address) || !strings.Contains(got, privateBody) || !json.Valid([]byte(got)) {
				t.Fatalf("expected masked copy with original address: %s", got)
			}
		}
	}
}

func TestMaskTelegramEditorPresses(t *testing.T) {
	const (
		marker   = "tg288draftbutton"
		address  = `"chat":{"type":"channel","id":-1001},"message_id":9007199254740993`
		ordinary = `{"callback_query":{"data":"other","message":{` + address + `, "text":"ordinary diagnostics"}}}`
	)
	for _, message := range []string{
		`"text":"🧪 Test message\n` + marker + `",` + address,
		address + `,"caption":"\ud83e\uddea Тестовое сообщение\n` + marker + `","caption_entities":[{"url":"` + marker + `"}]`,
		`"message_id":12,"text":"ordinary comment","reply_to_message":{` + address + `,"text":"🧪 Test message\n` + marker + `"}`,
		address + `,"text":"🧪 Test message\n` + marker + `","text":"` + marker + `","reply_markup":{"inline_keyboard":[[{"text":"` + marker + `"}]]}`,
	} {
		body := `{"update_id":42,"callback_query":{"id":"cq-1","data":"preview-0","message":{` + message + `}}}`
		raw := []byte(body)
		webhook, size, cut := recordTextOf(raw, false, "", 0)
		poll := outbound.Record{ResponseBody: []byte(`{"ok":true,"result":[` + ordinary + "," + body + "," + ordinary + "]}")}
		MaskTelegramPoll(&poll)
		if size != int64(len(body)) || cut || string(raw) != body || bytes.Count(poll.ResponseBody, []byte(ordinary)) != 2 {
			t.Fatalf("lost original update, size or adjacent diagnostics: %s", poll.ResponseBody)
		}
		for _, got := range []string{webhook, string(poll.ResponseBody)} {
			if strings.Contains(got, marker) || !strings.Contains(got, address) || !strings.Contains(got, privateBody) ||
				!strings.Contains(got, "preview-0") || !json.Valid([]byte(got)) ||
				strings.Contains(body, "ordinary comment") && !strings.Contains(got, "ordinary comment") {
				t.Fatalf("expected masked button post with original address: %s", got)
			}
		}
	}
}

func TestMaskTelegramEditorReplies(t *testing.T) {
	const (
		address = `"chat":{"id":-1002},"message_thread_id":42,"message_id":43`
		origin  = `"is_automatic_forward":true,"message_id":42,"chat":{"id":-1002},"forward_origin":{"type":"channel","chat":{"id":-1001},"message_id":42}`
		copyMsg = `{` + origin + `,"text":"🧪 Test message\nroot289"}`
		reply   = `{` + address + `,"text":"🧪 Тестовое сообщение\nreply289","reply_markup":{"inline_keyboard":[[{"text":"button289"}]]},"reply_to_message":` + copyMsg + `}`
		normal  = `{"message":{"message_id":43,"chat":{"id":-1010},"text":"ordinary diagnostics"}}`
	)
	for _, event := range []string{
		`"message":` + reply,
		`"edited_message":` + reply,
		`"message":{"message_id":44,"text":"comment","reply_to_message":` + reply + `}`,
		`"callback_query":{"data":"preview-0","message":` + reply + `}`,
	} {
		update := `{"update_id":789,` + event + `}`
		raw := []byte(update)
		hook, size, cut := recordTextOf(raw, false, "", 0)
		poll := outbound.Record{ResponseBody: []byte(`{"ok":true,"result":[` + normal + "," + update + "," + normal + "]}")}
		MaskTelegramPoll(&poll)
		if size != int64(len(raw)) || cut || string(raw) != update || bytes.Count(poll.ResponseBody, []byte(normal)) != 2 {
			t.Fatalf("lost original Telegram update or neighbouring diagnostics: %s", poll.ResponseBody)
		}
		for _, s := range []string{hook, string(poll.ResponseBody)} {
			if !json.Valid([]byte(s)) || !strings.Contains(s, address) || !strings.Contains(s, origin) ||
				strings.Contains(s, "root289") || strings.Contains(s, "reply289") || strings.Contains(s, "button289") ||
				strings.Count(s, privateBody) != 3 {
				t.Fatalf("expected masked reply and automatic copy with distinct addresses: %s", s)
			}
		}
	}
}

func TestMaskEditorRemoval(t *testing.T) {
	const echo = "synthetic-echo-of-private-message"
	r := outbound.Record{Method: http.MethodDelete, Operation: "deleteMessage", Status: http.StatusForbidden,
		ResponseBody: []byte(echo), RequestHeader: http.Header{"Authorization": {echo}},
		ResponseHeader: http.Header{"X-Echo": {echo}}, Error: echo}
	maskEditor(&r)
	if r.RequestBody != nil || r.RequestBodyBytes != 0 || string(r.ResponseBody) != privateBody ||
		r.Error != redacted || r.RequestHeader != nil || r.ResponseHeader != nil ||
		r.Method != http.MethodDelete || r.Status != http.StatusForbidden || r.Operation != "deleteMessage" {
		t.Fatalf("masked removal: %+v", r)
	}
}
