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
		"body":"[link](https://person:private-pwd@example.org/dashboard?panel=42&token=private-token)",
		"output":"<a href=\"https://example.org/?panel=42&amp;sig=private-sig\">Read</a>",
		"layout":{"blocks":[{"text":"<https://example.org/?%61ccess%5Ftoken=private-label|Read>","href":"https://example.org/?X-Amz-Signature=private-signature"}]},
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
	for _, forbidden := range []string{"private-", "person:", "callback_data", "action_id", "integration", "Authorization", "Cookie"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("leaked %s in %s", forbidden, data)
		}
	}
	for _, visible := range []string{"panel=42", "dashboard", "Read", "Ack", "Close", "Open", "Yes", "No", "9007199254740993", redacted} {
		if !strings.Contains(string(data), visible) {
			t.Fatalf("lost %s in %s", visible, data)
		}
	}
}

func TestPreviewText(t *testing.T) {
	for _, sample := range []string{
		"password=secret-content",
		"Authorization: Bearer secret-content",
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
