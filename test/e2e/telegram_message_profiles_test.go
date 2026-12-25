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
	// Sending the edit and applying its Line result are independent.
	// Read all counters and the settled condition in one snapshot. Keep
	// the applied attempts too, since a new result can be consumed before
	// the next observation.
	const observations = `SELECT jsonb_build_object(
		'groups', (SELECT count(*) FROM alert_groups),
		'timeline', (SELECT count(*) FROM timeline_entries),
		'deliveries', (SELECT jsonb_agg(jsonb_build_array(id,state,desired_version,actual_version) ORDER BY id) FROM deliveries),
		'replies', (SELECT jsonb_agg(jsonb_build_array(id,state) ORDER BY id) FROM thread_replies),
		'updates', (SELECT count(*) FROM open_group_updates),
		'results', (SELECT count(*) FROM profile_template_results),
		'attempts', (SELECT jsonb_agg(jsonb_build_array(alert_group_id,channel,block_id,slot,attempt,diagnostic)
			ORDER BY org_id,alert_group_id,channel,block_id,slot) FROM profile_template_failures)
	)::text`
	var state string
	eventually(t, "Telegram Root edit and Line result", func() bool {
		state = h.text(t, `SELECT coalesce((`+observations+`
			WHERE NOT EXISTS (SELECT FROM deliveries WHERE state='pending')
			AND NOT EXISTS (SELECT FROM thread_replies WHERE state IN ('collecting','pending'))
			AND NOT EXISTS (SELECT FROM open_group_updates)
			AND NOT EXISTS (SELECT FROM profile_template_results)
			AND EXISTS (SELECT FROM profile_template_failures f JOIN alert_groups g ON g.org_id=f.org_id AND g.id=f.alert_group_id
				WHERE g.public_id='`+group+`' AND f.channel='telegram' AND f.slot='line' AND f.since IS NULL)), '')`)
		return state != ""
	})
	_, tag := rt.read()
	blocks[1]["settings"] = profileJSON{"text": "Draft <alerts> & @ops"}
	draft := profileJSON{"channel": "telegram", "document": doc, "language": "en", "destination_id": dest, "route_id": route, "route_etag": tag, "alert_group_id": group}
	send := func(client patClient, d profileJSON, status int) profileJSON {
		t.Helper()
		return client.json(http.MethodPost, path, draftJSON(t, profileJSON{"profile_draft": d}), status)
	}
	original := channel()[0]
	before := len(channel())
	replies := len(tg.botReplies())
	unchanged := func(step string) {
		t.Helper()
		if after := h.text(t, observations); after != state {
			t.Fatalf("%s changed group or queue state: before %s, after %s", step, state, after)
		}
		m := channel()[0]
		if m.Text != original.Text || len(m.Edits) != len(original.Edits) || strings.Contains(m.Text, "Draft") || len(tg.botReplies()) != replies {
			t.Fatalf("%s changed the Root or discussion", step)
		}
	}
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
	unchanged("refused drafts")
	compare := func(d profileJSON, exact bool) faketelegram.Message {
		t.Helper()
		preview := api.json(http.MethodPost, profilePreviews, draftJSON(t, d), 200)
		unchanged("profile preview")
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
		unchanged("draft test")
		return m
	}
	test := compare(draft, true)
	if !strings.Contains(test.Text, strike) || strings.Contains(test.Text, "@ops") || !strings.Contains(test.Text, "Draft &lt;alerts&gt;") {
		t.Fatal(test.Text)
	}
	if answer := tg.press(test.ID, 5001, "Ack", ""); answer.Text != textTestMessage {
		t.Fatalf("test press %+v", answer)
	}
	unchanged("test press")
	blocks[4]["settings"] = profileJSON{"enabled": false}
	const quoteOpen = "<blockquote expandable>" + open
	const quoteEnd = endTags + "</blockquote>"
	blocks[2]["settings"].(profileJSON)["template"] = quoteOpen + "{{ .Labels.pod }}\nsecond" + quoteEnd
	const quoted = "<s>" + quoteOpen + "finished" + quoteEnd + "</s>\n<s>" + quoteOpen + "second" + quoteEnd + "</s>"
	if hidden := compare(draft, true); len(hidden.ReplyMarkup) != 0 || !strings.Contains(hidden.Text, quoted) ||
		!strings.Contains(hidden.Text, quoteOpen+"worker\nsecond"+quoteEnd) {
		t.Fatalf("expandable quote with hidden controls %q %s", hidden.Text, hidden.ReplyMarkup)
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
	// The HTML consumed exactly 4096 units. The retry must spend the
	// extra units for the group URL and pinned emoji without splitting the entry.
	tg.fake(http.MethodPost, tg.ftg+"/faults", draftJSON(t, profileJSON{
		"path": "/bot*/sendMessage", "status": 400, "times": 1,
		"body": `{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities: unsupported start tag"}`,
	}))
	n := len(channel())
	retry := send(api, draft, http.StatusOK)
	if len(channel()) != n+1 {
		t.Fatalf("plain retry %v", retry)
	}
	plain := channel()[n]
	plainBudget := messages.MeasureProfile(messages.MarkupHTML, 0, messages.ProfilePayload{Body: messages.EscapeHTML(plain.Text)})
	if !plainBudget.Fits || plainBudget.Used != 4096 || plain.ParseMode != "" || !plain.DisableNotification ||
		!strings.HasPrefix(plain.Text, messages.TestMark("en")+"\n") ||
		!strings.Contains(plain.Text, "/alert-groups/"+group+"\n") || strings.Contains(plain.Text, "<") ||
		!strings.Contains(plain.Text, "\nworker\nsecond\n"+messages.StatusEmoji(messages.ColourResolved)+" xxx") ||
		!strings.HasSuffix(plain.Text, "…\nsecond") {
		t.Fatalf("plain retry %+v %q", plainBudget, plain.Text)
	}
	unchanged("plain test retry")
	api.json(http.MethodPost, path, `{"source":{"kind":"example"}}`, 200)
	unchanged("example test")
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
	if len(channel()) != before+5 {
		t.Fatal("a reply went into the channel")
	}
}

// Structured references in the preview must describe the clipped text
// the Telegram adapter actually sends, including the resolved row.
func TestTelegramProfileLabelPreview(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	rule := api.json(http.MethodPost, "/api/v1/link-rules", draftJSON(t, profileJSON{
		"name": "Pod logs", "scope": profileJSON{"type": "label_value", "label": "pod"}, "matchers": []profileJSON{},
		"url_template": `https://example.org/{{ if eq .Value "worker" }}live{{ else }}done{{ end }}`,
	}), http.StatusCreated)
	c.routeOf("Telegram labels", "telelabels", []string{"alertname"}, dests[1:2], "")
	labels := func(pod string) map[string]string {
		return map[string]string{"category": "telelabels", "cluster": "east", "pod": pod}
	}
	finished := labels(strings.Repeat("z", 1600))
	group := c.fire("tlabels", "TeleLabels", map[string]string{}, labels("worker"), finished)
	c.alert("tlabels", "tlabels-1", draftJSON(t, finished), `,"status":"resolved"`)
	c.notify("tlabels", "partial resolution")
	c.settled()
	blocks := []profileJSON{
		{"id": "MB000000000001", "kind": "heading", "settings": profileJSON{}},
		{"id": "MB000000000002", "kind": "custom_text", "settings": profileJSON{"priority": "high", "text": strings.Repeat("y", 2800)}},
		{"id": "MB000000000003", "kind": "alerts", "settings": profileJSON{"format": "b", "labels": []string{"pod"}, "order": "label", "order_label": "pod", "show_resolved": true, "resolved_style": "strike"}},
		{"id": "MB000000000004", "kind": "links", "settings": profileJSON{"rules": []any{rule["id"]}, "placement": "label"}},
	}
	draft := profileJSON{"document": profileJSON{"blocks": blocks}, "channel": "telegram", "alert_group_id": group, "destination_id": dests[1]}
	out := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
	sections := out["sections"].([]any)
	rows := sections[2].(profileJSON)["rows"].([]any)
	items := sections[3].(profileJSON)["links"].(profileJSON)["items"].([]any)
	if len(rows) != 2 || len(items) != 2 {
		t.Fatalf("missing rows or links %v", out)
	}
	shortened := false
	for _, v := range items {
		item := v.(profileJSON)
		if item["inline"] != true || item["block_id"] != blocks[2]["id"] || item["label_index"] != float64(0) || item["value_index"] != float64(0) ||
			item["row_index"] != float64(0) && item["row_index"] != float64(1) {
			t.Fatalf("incorrect link %v", item)
		}
		row := rows[int(item["row_index"].(float64))].(profileJSON)
		label := row["labels"].([]any)[0].(profileJSON)
		value := label["values"].([]any)[0].(string)
		link := `<a href="` + item["href"].(string) + `">` + value + "</a>"
		if label["key"] != "pod" || !strings.Contains(out["output"].(string), link) {
			t.Fatalf("wrong linked value %v", row)
		}
		if row["resolved"] == true && strings.HasSuffix(value, "…") {
			shortened = true
		}
	}
	if !shortened {
		t.Fatalf("resolved row was not clipped %v", rows)
	}
}
