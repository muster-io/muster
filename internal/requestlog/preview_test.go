// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

package requestlog

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPreviewMasksNestedContentAndActions(t *testing.T) {
	raw := []byte(`{
		"body":"[link](https://person:private-pwd@example.org/dashboard?panel=42&token=private-token(part)synthetic-tail)",
		"output":"<a href=\"https://example.org/?panel=42&amp;sig=private-sig\">Read</a>",
		"layout":{"blocks":[{"text":"<https://example.org/?%61ccess%5Ftoken=private-label|Read>","href":"https://example.org/?X-Amz-Signature=private-signature(part)synthetic-tail&region=east"}]},
		"headers":{"Authorization":"Bearer private-bearer","Cookie":"private-cookie"},
		"props":{"attachments":[{"actions":[{"id":"ack","name":"Ack","type":"button","integration":{"url":"private-url","context":{"secret":"private-secret"}}}]}]},
		"buttons":[{"label":"Close","data":"private-data"}],
		"inline_keyboard":[[{"text":"Open","callback_data":"private-callback"}]],
		"elements":[{"type":"button","text":{"text":"Yes"},"value":"private-value","action_id":"ack"},
			{"type":"static_select","options":[{"text":{"text":"No"},"value":"private-option"}]}],
		"chat_id":9007199254740993
	}`)
	safe, err := Preview(raw)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(safe)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private-", "synthetic-tail", "person:", "callback_data", "action_id", "integration", "Authorization", "Cookie"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("leaked %s in %s", forbidden, data)
		}
	}
	for _, visible := range []string{"panel=42", "region=east", "[redacted])", "dashboard", "Read", "Ack", "Close", "Open", "Yes", "No", "9007199254740993", redacted} {
		if !strings.Contains(string(data), visible) {
			t.Fatalf("lost %s in %s", visible, data)
		}
	}
}

func TestPreviewText(t *testing.T) {
	for _, sample := range []string{
		"password=secret-content",
		"Authorization: Bearer secret-content",
		"Authorization: Basic secret-content",
		"password=synthetic(part)secret-content",
		"https://example.org/?token=synthetic(part)secret-content&panel=12",
		"secret: secret-content",
		"https://example.org/#access_token=secret-content",
		"https://example.org/?api\\_key=secret-content",
		"https://example.org/?%73ig=secret-content&visible=1",
		"https://example.org/%3Faccess_token%3Dsecret-content",
		"https://api.telegram.org/bot123456789:secret-content/getMe",
		"xoxb-secret-content",
	} {
		if got := previewText(sample); strings.Contains(got, "secret-content") {
			t.Errorf("not masked: %q", got)
		}
	}
	for _, bad := range []string{"null", "[]", "{", "{}{}"} {
		if _, err := Preview([]byte(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestPreviewKeepsOrdinaryTextAndAliases(t *testing.T) {
	input := []byte(`{
		"settings":{
			"aliases":{"code":"Status","action":"Action type","token":"Access kind"},
			"captions":{"label:rotation_token":"Rotation","label:session":"session ?token=hidden-value"},
			"icons":{"label:rotation_token":"↻","label:session":"icon ?token=hidden-value"},
			"text":"Basic checks failed"
		},
		"headers":{"Authorization":"Basic hidden-value","Proxy-Authorization":"Bearer hidden-value"},
		"event":{"type":"account_link","code":"hidden-value","token":"hidden-value"},
		"body":"Basic YWJjOmRlZg==",
		"layout":null
	}`)
	safe, err := Preview(input)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(safe)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "hidden-value") || strings.Contains(string(encoded), "YWJjOmRlZg") {
		t.Fatalf("service credentials survived: %s", encoded)
	}
	for _, text := range []string{`"code":"Status"`, `"action":"Action type"`, `"token":"Access kind"`,
		`"label:rotation_token":"Rotation"`, `"label:rotation_token":"↻"`, "session ?token=[redacted]", "icon ?token=[redacted]",
		`"layout":null`, "Basic checks failed", "account_link"} {
		if !strings.Contains(string(encoded), text) {
			t.Fatalf("lost %s: %s", text, encoded)
		}
	}
}
