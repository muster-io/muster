// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/messages"
)

// TestSlackMessageProfiles compares actual Block Kit requests and the
// accessible notification before and after the Root is edited in place.
func TestSlackMessageProfiles(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	api, sl, dest := c.api, c.sl, dests[2]
	path := "/api/v1/destinations/" + dest + "/tests"
	route := c.routeOf("Slack profiles", "slprofiles", []string{"alertname"}, []string{dest}, "")
	preset := readBuiltinProfiles(t, api)["compact"]
	profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": preset["id"], "name": "Slack blocks"}), http.StatusCreated)
	block := func(i int, kind string, settings profileJSON) profileJSON {
		return profileJSON{"id": fmt.Sprintf("MB%012d", i), "kind": kind, "settings": settings}
	}
	const line = "<https://example.org/log|{{ .Labels.pod }}>\nsecond line"
	blocks := []profileJSON{
		block(1, "heading", profileJSON{}),
		block(2, "custom_text", profileJSON{"text": "Before & after"}),
		block(3, "information", profileJSON{"fields": []string{"route", "firing_total"}}),
		block(4, "alerts", profileJSON{"format": "d", "template": line, "show_resolved": true, "resolved_style": "strike"}),
		block(5, "custom_text", profileJSON{"text": "Last <@U0FAKEALICE> <!channel> <!subteam^S0FAKEPAYTEAM>"}),
		block(6, "buttons", profileJSON{}),
	}
	doc := profileJSON{"blocks": blocks}
	profile = api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	rt := impactRoute(t, h, api, route)
	savedProfileRoute(rt, func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
	labels := func(pod string) map[string]string {
		return map[string]string{"category": "slprofiles", "cluster": "east", "pod": pod}
	}
	group := c.fire("sprofile", "SlackHigh", map[string]string{}, labels("worker"), labels("finished"))
	post := sl.root(c.number(group), "SlackHigh")
	if !strings.Contains(post.Text, "/alert-groups/"+group) || !strings.Contains(post.Text, "Before &amp; after") ||
		strings.Contains(post.Text, "<!") || strings.Contains(post.Text, "<@") || len(post.actions()) == 0 {
		t.Fatalf("post %+v", post)
	}
	c.alert("sprofile", "sprofile-1", draftJSON(t, labels("finished")), `,"status":"resolved"`)
	c.notify("sprofile", "partial resolution")
	const strike = "~<https://example.org/log|finished>~\n~second line~"
	eventually(t, "Slack edited the same Root with both lines struck", func() bool {
		ms := sl.messages()
		return len(ms) == 1 && ms[0].TS == post.TS && len(ms[0].Edits) > 0 && strings.Contains(ms[0].Text, strike)
	})
	// Sending and applying the template result can finish on different replicas.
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
	eventually(t, "Slack Root edit and Line result", func() bool {
		state = h.text(t, `SELECT coalesce((`+observations+`
			WHERE NOT EXISTS (SELECT FROM deliveries WHERE state='pending')
			AND NOT EXISTS (SELECT FROM thread_replies WHERE state IN ('collecting','pending'))
			AND NOT EXISTS (SELECT FROM open_group_updates)
			AND NOT EXISTS (SELECT FROM profile_template_results)
			AND EXISTS (SELECT FROM profile_template_failures f JOIN alert_groups g ON g.org_id=f.org_id AND g.id=f.alert_group_id
				WHERE g.public_id='`+group+`' AND f.channel='slack' AND f.slot='line' AND f.since IS NULL)), '')`)
		return state != ""
	})
	original := sl.messages()[0]
	saved, tag := rt.read()
	draft := profileJSON{"channel": "slack", "language": "en", "document": doc, "destination_id": dest, "route_id": route, "route_etag": tag, "alert_group_id": group}
	preview := func(d profileJSON) profileJSON {
		t.Helper()
		return api.json(http.MethodPost, profilePreviews, draftJSON(t, d), http.StatusOK)
	}
	if got := preview(draft)["output"]; got != original.Text {
		t.Fatalf("edited notification %q, preview %q", original.Text, got)
	}
	blocks[1]["settings"] = profileJSON{"text": "Unsaved & quiet"}
	body := func(d profileJSON) string { return draftJSON(t, profileJSON{"profile_draft": d}) }
	before := len(sl.requests("chat.postMessage"))
	viewer := saToken(t, r, "slack-draft-viewer", "viewer")
	viewer.json(http.MethodPost, path, body(draft), http.StatusForbidden)
	for _, tc := range []struct {
		field  string
		value  any
		status int
	}{
		{"destination_id", dests[0], 422}, {"channel", "telegram", 422}, {"route_etag", `"99999"`, 412}, {"event", "ack_timeout", 422},
	} {
		invalid := maps.Clone(draft)
		invalid[tc.field] = tc.value
		api.json(http.MethodPost, path, body(invalid), tc.status)
	}
	if len(sl.requests("chat.postMessage")) != before {
		t.Fatal("a refused draft reached Slack")
	}
	send := func(d profileJSON, retry bool) (slackMessage, profileJSON) {
		t.Helper()
		n, calls := len(sl.messages()), len(sl.requests("chat.postMessage"))
		out := preview(d)
		if len(sl.requests("chat.postMessage")) != calls {
			t.Fatal("a preview sent a message")
		}
		attempts := 1
		if retry {
			sl.fault("chat.postMessage", http.StatusOK, "invalid_blocks", 0)
			attempts++
		}
		a := api.do(http.MethodPost, path, body(d))
		var result destTestResult
		decode(t, a, &result)
		reqs, ms := sl.requests("chat.postMessage"), sl.messages()
		if a.status != http.StatusOK || classes(result) != "message:none" || header(result.Steps[0], "Authorization") != "Bearer [redacted]" ||
			len(reqs) != calls+attempts || len(ms) != n+1 {
			t.Fatalf("test %d %s, posts %d, accepted %d", a.status, a.body, len(reqs)-calls, len(ms)-n)
		}
		m := ms[n]
		if m.Channel != fakeslack.ChannelAlerts || len(m.Replies) != 0 || m.Text != messages.TestMark("en")+"\n"+out["output"].(string) ||
			strings.Contains(m.Text, "<!") || strings.Contains(m.Text, "<@") || strings.Contains(reqs[len(reqs)-1].Body, "_profile") {
			t.Fatalf("preview %v, Slack message %+v", out, m)
		}
		budget := out["budget"].(profileJSON)
		count := len(m.Top)
		for _, attachment := range m.Attachments {
			count += len(attachment.Blocks)
		}
		if budget["basis"] != "payload" || budget["fits"] != true || !retry && budget["blocks"] != float64(count) || retry && count != 0 {
			t.Fatalf("unexpected native count %d, budget %+v", count, budget)
		}
		return m, out
	}
	test, _ := send(draft, false)
	if len(test.Attachments) != 1 || len(test.Attachments[0].Blocks) < 4 || len(test.actions()) == 0 {
		t.Fatalf("draft blocks %+v", test)
	}
	parts := test.Attachments[0].Blocks
	if parts[0].Text == nil || parts[0].Text.Text != "Unsaved &amp; quiet" || len(parts[1].Fields) != 2 ||
		!strings.Contains(parts[1].Fields[0].Text, "Slack profiles") || parts[2].Text == nil || !strings.Contains(parts[2].Text.Text, strike) ||
		parts[3].Text == nil || !strings.HasPrefix(parts[3].Text.Text, "Last ") || !strings.Contains(test.Text, strike) {
		t.Fatalf("misordered draft %+v", parts)
	}
	eventually(t, "Slack test socket", func() bool { return sl.appB().Open > 0 })
	answers := len(sl.ephemerals())
	sl.pressedOverSocket(test.TS, "ack")
	if got := sl.answered(answers, 1); got[0].Text != slackTest || got[0].ThreadTS != nil {
		t.Fatalf("test press %+v", got)
	}
	blocks[5]["settings"] = profileJSON{"enabled": false}
	plain, _ := send(draft, true)
	if !strings.Contains(plain.Text, strike) || len(plain.actions()) != 0 || strings.Contains(plain.Text, "Ack") {
		t.Fatalf("plain fallback %+v", plain)
	}

	linked := maps.Clone(draft)
	const url = "<https://prom.example/graph?owner=@ops&amp;g0.tab=1|"
	const caption = url + "Details @\u200bops>"
	const lines = "~" + url + "finished>~\n~" + url + "second>~\n~@\u200bops_\u200b_\u200bprod~"
	linked["document"] = profileJSON{"blocks": []profileJSON{blocks[0],
		block(23, "custom_text", profileJSON{"format": "mrkdwn", "template": url + "Details @ops>"}),
		block(24, "alerts", profileJSON{"format": "d", "show_resolved": true, "resolved_style": "strike",
			"template": url + "{{ .Labels.pod }}\nsecond>\n" + `{{ mention "group" "ops__prod" }}`}), blocks[5]}}
	for _, retry := range []bool{false, true} {
		m, _ := send(linked, retry)
		if !strings.Contains(m.Text, caption) || !strings.Contains(m.Text, lines) {
			t.Fatalf("linked notification %q", m.Text)
		}
		if !retry {
			if len(m.Attachments) != 1 || len(m.Attachments[0].Blocks) < 2 {
				t.Fatalf("missing linked sections %+v", m.Attachments)
			}
			bs := m.Attachments[0].Blocks
			if bs[0].Text == nil || bs[0].Text.Text != caption || bs[1].Text == nil || !strings.Contains(bs[1].Text.Text, lines) {
				t.Fatalf("linked sections %+v", bs)
			}
		}
	}

	// A valid 3,000-character section fits with the marker in Block Kit.
	// Text alone must drop it while preserving both resolved lines.
	long := maps.Clone(draft)
	pad := strings.Repeat("x", 3000)
	long["document"] = profileJSON{"blocks": []profileJSON{blocks[0],
		block(22, "custom_text", profileJSON{"priority": "low", "text": pad}), blocks[3], blocks[5]}}
	calls, accepted := len(sl.requests("chat.postMessage")), len(sl.messages())
	sl.fault("chat.postMessage", http.StatusOK, "invalid_blocks", 0)
	response := api.do(http.MethodPost, path, body(long))
	var result destTestResult
	decode(t, response, &result)
	reqs, ms := sl.requests("chat.postMessage"), sl.messages()
	if response.status != http.StatusOK || classes(result) != "message:none" || len(reqs) != calls+2 ||
		len(ms) != accepted+1 || !strings.Contains(reqs[calls].Body, pad) || strings.Contains(reqs[calls+1].Body, "_profile") {
		t.Fatalf("text retry %d %s, %d calls, %d accepted", response.status, response.body, len(reqs)-calls, len(ms)-accepted)
	}
	retry := ms[accepted]
	if len(retry.Text) > messages.SlackPlainLimit || !strings.HasPrefix(retry.Text, messages.TestMark("en")+"\n") ||
		!strings.Contains(retry.Text, "/alert-groups/"+group) || !strings.Contains(retry.Text, strike) ||
		strings.Contains(retry.Text, "xxxx") || len(retry.Top)+len(retry.Attachments) != 0 {
		t.Fatalf("shortened plain draft %+v", retry)
	}

	boundary := maps.Clone(draft)
	for _, size := range []int{2999, 3000, 3001} {
		middle := block(20, "custom_text", profileJSON{"text": "👩‍💻" + strings.Repeat("x", size-28) + strings.Repeat("±", 25)})
		boundary["document"] = profileJSON{"blocks": []profileJSON{blocks[0], middle, blocks[5]}}
		m, out := send(boundary, false)
		diagnostics := out["diagnostics"].([]any)
		if len(m.actions()) != 0 || size <= 3000 && (len(diagnostics) != 0 || !strings.Contains(m.Text, "👩‍💻") || out["budget"].(profileJSON)["used"] != float64(size)) ||
			size > 3000 && (len(diagnostics) != 1 || diagnostics[0].(profileJSON)["block_id"] != middle["id"] || strings.Contains(m.Text, "👩‍💻")) {
			t.Fatalf("section %d: %v", size, out)
		}
	}
	boundary["document"] = profileJSON{"blocks": []profileJSON{blocks[0], blocks[5]}}
	base := int(preview(boundary)["budget"].(profileJSON)["blocks"].(float64))
	for _, size := range []int{49, 50, 51} {
		items := []profileJSON{blocks[0]}
		for i := range size - base {
			items = append(items, block(100+i, "custom_text", profileJSON{"text": fmt.Sprintf("part-%02d", i)}))
		}
		boundary["document"] = profileJSON{"blocks": append(items, blocks[5])}
		m, out := send(boundary, false)
		ds := out["diagnostics"].([]any)
		if len(m.actions()) != 0 || out["budget"].(profileJSON)["blocks"] != float64(min(50, size)) ||
			size <= 50 && len(ds) != 0 || size == 51 && (len(ds) != 1 || ds[0].(profileJSON)["block_id"] != items[1]["id"] || strings.Contains(m.Text, "part-00")) {
			t.Fatalf("blocks %d: %v", size, out)
		}
	}
	entries := api.json(http.MethodGet, "/api/v1/audit-log?action=destination.tested&limit=20", "", 200)["items"].([]any)
	if len(entries) < 9 {
		t.Fatalf("audit entries %d", len(entries))
	}
	for _, entry := range entries {
		details := draftJSON(t, entry.(profileJSON)["details"])
		if !strings.Contains(details, "profile_draft") || strings.Contains(details, "document") || strings.Contains(details, "xxxx") || strings.Contains(details, "Unsaved") {
			t.Fatalf("audit %s", details)
		}
	}
	api.json(http.MethodPost, path, `{"source":{"kind":"example"}}`, http.StatusOK)
	if now, etag := rt.read(); etag != tag || !reflect.DeepEqual(now, saved) || state != h.text(t, observations) || !reflect.DeepEqual(sl.messages()[0], original) {
		t.Fatal("test, preview or press changed the Route, Alert Group, Root or queue")
	}
}
