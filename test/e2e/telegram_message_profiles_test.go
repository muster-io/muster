// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/fakes/faketelegram"
	"github.com/muster-io/muster/internal/messages"
)

// Compare Telegram's actual posts with the preview. The discussion copy
// is automatic. Only a genuine Alert Group can receive a bot reply there.
func TestTelegramMessageProfiles(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	api, tg, dest := c.api, c.tg, dests[1]
	path := "/api/v1/destinations/" + dest + "/tests"
	route := c.routeOf("Telegram profiles", "teleprofiles", []string{"alertname"}, []string{dest}, "")
	preset := readBuiltinProfiles(t, api)["compact"]
	profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": preset["id"], "name": "Telegram comments"}), http.StatusCreated)
	block := func(i int, kind string, settings profileJSON) profileJSON {
		return profileJSON{"id": fmt.Sprintf("MB%012d", i), "kind": kind, "settings": settings}
	}
	const open = `<b><a href="https://example.org/?a=1&amp;b=2">`
	const endTags = "</a></b>"
	line := open + "{{ .Labels.pod }}\nsecond" + endTags
	blocks := []profileJSON{
		block(1, "heading", profileJSON{}),
		block(2, "custom_text", profileJSON{"text": "Before <alerts> & details"}),
		block(3, "alerts", profileJSON{"format": "d", "template": line, "show_resolved": true, "resolved_style": "strike"}),
		block(4, "custom_text", profileJSON{"text": "After alerts"}),
		block(5, "buttons", profileJSON{}),
	}
	doc := profileJSON{"blocks": blocks}
	profile = api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	rt := impactRoute(t, h, api, route)
	savedProfileRoute(rt, func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
	labels := func(pod string) map[string]string {
		return map[string]string{"category": "teleprofiles", "cluster": "east", "pod": pod}
	}
	group := c.fire("tprofile", "TeleHigh", map[string]string{}, labels("worker"), labels("finished"))
	channel := func() []faketelegram.Message { return tg.messages(faketelegram.ChannelID) }
	eventually(t, "Telegram profile Publication", func() bool { return len(channel()) == 1 })
	post := channel()[0]
	if !strings.Contains(post.Text, "/alert-groups/"+group) || !strings.Contains(post.Text, "Before &lt;alerts&gt; &amp; details\n"+open) || !strings.HasSuffix(post.Text, endTags+"\nAfter alerts") || len(buttons(t, post.ReplyMarkup)) == 0 {
		t.Fatalf("Publication %+v", post)
	}
	eventually(t, "attach Telegram profile discussion", func() bool { return tg.threadState(post.ID) == "attached" })
	copyMsg := tg.copyOf(post.ID)
	if copyMsg == nil {
		t.Fatal("missing automatic copy")
	}
	c.alert("tprofile", "tprofile-1", draftJSON(t, labels("finished")), `,"status":"resolved"`)
	c.notify("tprofile", "partial resolution")
	const strike = "<s>" + open + "finished" + endTags + "</s>\n<s>" + open + "second" + endTags + "</s>"
	eventually(t, "edit both resolved lines", func() bool { return strings.Contains(channel()[0].Text, strike) })
	c.settled()
	_, tag := rt.read()
	blocks[1]["settings"] = profileJSON{"text": "Draft <alerts> & @ops"}
	draft := profileJSON{"channel": "telegram", "document": doc, "language": "en", "destination_id": dest, "route_id": route, "route_etag": tag, "alert_group_id": group}
	send := func(client patClient, d profileJSON, status int) profileJSON {
		t.Helper()
		return client.json(http.MethodPost, path, draftJSON(t, profileJSON{"profile_draft": d}), status)
	}
	before := len(channel())
	replies := len(tg.botReplies())
	send(saToken(t, r, "telegram-draft-viewer", "viewer"), draft, 403)
	for _, tc := range []struct {
		field  string
		value  any
		status int
	}{
		{"destination_id", dests[0], 422}, {"channel", "mattermost", 422}, {"route_etag", `"99999"`, 412}, {"event", "ack_timeout", 422},
	} {
		invalid := maps.Clone(draft)
		invalid[tc.field] = tc.value
		send(api, invalid, tc.status)
	}
	if len(channel()) != before || len(tg.botReplies()) != replies {
		t.Fatal("a refusal sent a message")
	}
	const changes = `SELECT (SELECT count(*) FROM alert_groups)+(SELECT count(*) FROM timeline_entries)
 +(SELECT coalesce(sum(desired_version),0) FROM deliveries)+(SELECT count(*) FROM open_group_updates)
 +(SELECT count(*) FROM profile_template_results)`
	state := h.count(t, changes)
	compare := func(d profileJSON, exact bool) faketelegram.Message {
		t.Helper()
		preview := api.json(http.MethodPost, profilePreviews, draftJSON(t, d), 200)
		n := len(channel())
		result := send(api, d, 200)
		steps := result["steps"].([]any)
		if len(steps) != 1 || steps[0].(profileJSON)["error_class"] != "none" || len(channel()) != n+1 {
			t.Fatalf("test %v", result)
		}
		m := channel()[n]
		budget := preview["budget"].(profileJSON)
		text := preview["output"].(string)
		measured := messages.MeasureProfile(messages.MarkupHTML, 0, messages.ProfilePayload{Body: text})
		if !m.DisableNotification || m.ReplyParameters != nil || m.ParseMode != "HTML" || !strings.HasPrefix(m.Text, messages.TestMark("en")+"\n") ||
			exact && m.Text != messages.TestMark("en")+"\n"+text || !measured.Fits || budget["used"] != float64(measured.Used) || budget["basis"] != "payload" || len(tg.botReplies()) != replies {
			t.Fatalf("preview %s %v test %s", text, budget, m.Text)
		}
		return m
	}
	test := compare(draft, true)
	if !strings.Contains(test.Text, strike) || strings.Contains(test.Text, "@ops") || !strings.Contains(test.Text, "Draft &lt;alerts&gt;") {
		t.Fatal(test.Text)
	}
	if answer := tg.press(test.ID, 5001, "Ack", ""); answer.Text != textTestMessage {
		t.Fatalf("test press %+v", answer)
	}
	blocks[4]["settings"] = profileJSON{"enabled": false}
	if hidden := compare(draft, true); len(hidden.ReplyMarkup) != 0 {
		t.Fatalf("unexpected controls %s", hidden.ReplyMarkup)
	}
	// Fill only the resolved row. Keep both lines and the actual link,
	// even with the extra test marker and after Telegram decodes entities.
	long := open + `{{ if eq .Labels.pod "finished" }}` + strings.Repeat("x", 2100) + `{{ else }}worker{{ end }}` + "\nsecond" + endTags
	blocks[2]["settings"].(profileJSON)["template"] = long
	doc["blocks"] = []profileJSON{blocks[0], block(6, "custom_text", profileJSON{"priority": "high", "text": strings.Repeat("y", 2100)}), blocks[2], blocks[4]}
	clipped := compare(draft, false)
	b := messages.MeasureProfile(messages.MarkupHTML, 0, messages.ProfilePayload{Body: clipped.Text})
	if !b.Fits || b.Used != 4096 || !strings.Contains(clipped.Text, "…"+endTags+"</s>\n<s>"+open+"second"+endTags+"</s>") {
		t.Fatalf("long message %+v %s", b, clipped.Text)
	}
	if h.count(t, changes) != state || len(tg.botReplies()) != replies || strings.Contains(channel()[0].Text, "Draft") {
		t.Fatal("a test changed the Alert Group")
	}
	api.json(http.MethodPost, path, `{"source":{"kind":"example"}}`, 200)
	c.alert("tprofile", "tprofile-2", draftJSON(t, labels("new")), "")
	c.notify("tprofile", "new alerts added")
	eventually(t, "new Alert sent to discussion copy", func() bool {
		for _, reply := range tg.botReplies()[replies:] {
			if replyTo(reply) == copyMsg.ID && reply.MessageThreadID == copyMsg.ID {
				return true
			}
		}
		return false
	})
	if len(channel()) != before+4 {
		t.Fatal("a reply went into the channel")
	}
}
