// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
)

// TestMattermostProfile compares the preview of an unsaved draft with
// the actual native post and presses a real test button as a person.
func TestMattermostProfile(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	l := &layoutTest{compact: c, h: h}
	api, dest := c.api, dests[0]
	path := "/api/v1/destinations/" + dest + "/tests"
	route := c.routeOf("Draft", "draft", []string{"alertname"}, []string{dest}, "")
	other := c.routeOf("Other", "elsewhere", []string{"alertname"}, []string{dests[1]}, "")
	rule := api.json(http.MethodPost, "/api/v1/link-rules", `{"name":"Playbook","matchers":[],"scope":{"type":"alert_group"},"url_template":"https://x.example.org/ops"}`, http.StatusCreated)
	labels := func(pod string) map[string]string {
		return map[string]string{"category": "draft", "cluster": "east", "pod": pod, "severity": "warning"}
	}
	group := c.fire("draft", "DiskFull", map[string]string{"note": "first line\nsecond line"}, labels("worker"), labels("finished"))
	c.root(c.number(group))
	c.alert("draft", "draft-1", draftJSON(t, labels("finished")), `,"status":"resolved","annotations":{"note":"first line\nsecond line"}`)
	c.notify("draft", "partial resolution")
	c.settled()
	rt := layoutRoute{t: t, h: h, api: api, id: route, path: "/api/v1/routes/" + route}
	original, tag := rt.read()
	catalogue := readBuiltinProfiles(t, api)
	admin := newAgentSignedIn(t, r)
	restricted := func(name string, permissions ...string) patClient {
		t.Helper()
		token := admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens", draftJSON(t, profileJSON{"name": name, "permissions": permissions}), http.StatusCreated)
		return patClient{t: t, base: r.App, token: token["value"].(string)}
	}
	old := restricted("old-test", "destinations:read", "destinations:test")
	old.json(http.MethodPost, path, `{"source":{"kind":"example"}}`, http.StatusOK)
	block := func(i int, kind string, settings profileJSON) profileJSON {
		return profileJSON{"id": fmt.Sprintf("MB%012d", i), "kind": kind, "settings": settings}
	}
	blocks := []profileJSON{
		block(1, "heading", profileJSON{}),
		block(2, "custom_text", profileJSON{"text": "Unsaved @channel"}),
		block(3, "labels", profileJSON{"source": "common", "labels": []string{"cluster"}}),
		block(4, "alerts", profileJSON{"format": "d", "labels": []string{"pod"}, "annotations": []string{"note"}, "show_resolved": true, "resolved_style": "strike"}),
		block(5, "information", profileJSON{"fields": []string{"firing_total"}}),
		block(6, "links", profileJSON{"placement": "shared", "rules": []string{rule["id"].(string)}}),
		block(7, "buttons", profileJSON{}),
	}
	draft := profileJSON{"channel": "mattermost", "language": "en", "document": profileJSON{"blocks": blocks}, "destination_id": dest, "route_id": route, "route_etag": tag, "alert_group_id": group}
	body := func(d profileJSON) string { return draftJSON(t, profileJSON{"profile_draft": d}) }
	denied := func(client patClient, request string, status int) {
		t.Helper()
		a := client.do(http.MethodPost, path, request)
		if a.status != status {
			t.Fatalf("wanted %d, got %d %s", status, a.status, a.body)
		}
	}
	traffic := &layoutPreview{compact: c, h: h}
	before := traffic.sends()
	denied(old, body(draft), 403)
	denied(saToken(t, r, "draft-viewer", "viewer"), body(draft), 403)
	rights := []string{"destinations:test", "destinations:read", "templates:preview", "routes:read", "alert-groups:read", "alerts:read", "link-rules:read"}
	for i := range rights {
		denied(restricted(fmt.Sprintf("omit-%d", i), slices.Delete(slices.Clone(rights), i, i+1)...), body(draft), 403)
	}
	denied(api, `{}`, 400)
	denied(api, `{"source":{"kind":"example"},`+body(draft)[1:], 400)
	denied(api, `{"route_id":null,`+body(draft)[1:], 400)
	for _, tc := range []struct {
		field  string
		value  any
		status int
	}{
		{"channel", "telegram", 422}, {"channel", "slack", 422}, {"channel", "bridge", 422}, {"destination_id", dests[1], 422}, {"event", "ack_timeout", 422},
		{"republication", true, 422}, {"route_etag", `"22222"`, 412}, {"route_id", other, 422},
	} {
		bad := maps.Clone(draft)
		if tc.field == "route_id" {
			delete(bad, "route_etag")
		}
		bad[tc.field] = tc.value
		denied(api, body(bad), tc.status)
	}
	checkForeignDraftParent(t, h, api)
	denied(api, body(profileJSON{"channel": "mattermost", "profile_id": "MP0000000000BB"}), 404)
	if after := traffic.sends(); after != before {
		t.Fatalf("a refusal sent messages: %d to %d", before, after)
	}

	const state = `SELECT (SELECT count(*) FROM alert_groups) + (SELECT count(*) FROM timeline_entries)
 + (SELECT coalesce(sum(desired_version),0) FROM deliveries) + (SELECT count(*) FROM open_group_updates)
 + (SELECT count(*) FROM profile_template_results)`
	unchanged := h.count(t, state)
	send := func(client patClient, d profileJSON, steps string) mmAttachment {
		t.Helper()
		preview := api.json(http.MethodPost, profilePreviews, draftJSON(t, d), 200)
		_, prior := l.mmTest()
		a := client.do(http.MethodPost, path, body(d))
		var out destTestResult
		decode(t, a, &out)
		if a.status != 200 || classes(out) != steps || header(out.Steps[0], "Authorization") != "Bearer [redacted]" {
			t.Fatalf("test %d %s", a.status, a.body)
		}
		post, total := l.mmTest()
		att := post.attachment(t)
		if total != prior+1 || post.Message != "" || len(att.Fields) > 0 || !strings.HasPrefix(att.Fallback, "🧪 Test message") || !strings.HasSuffix(att.TitleLink, "/alert-groups/"+group) {
			t.Fatalf("post %+v", att)
		}
		var expected []string
		for _, part := range preview["sections"].([]any) {
			section := part.(profileJSON)
			if section["id"] == blocks[0]["id"] || section["id"] == blocks[6]["id"] {
				continue
			}
			if text := section["output"].(string); text != "" {
				expected = append(expected, text)
			}
		}
		if att.Text != strings.Join(expected, "\n") || preview["budget"].(profileJSON)["used"] != float64(utf8.RuneCountInString(att.Text)) {
			t.Fatalf("preview %v and native post %s", expected, att.Text)
		}
		return att
	}
	att := send(restricted("allowed-draft", rights...), draft, "message:none,press:none")
	if len(att.Actions) == 0 || !strings.Contains(att.Text, "[Playbook](https://x.example.org/ops)") || strings.Contains(att.Text, "@channel") || strings.Count(att.Text, "~~") < 6 || !strings.Contains(att.Text, "finished") {
		t.Fatalf("content %s", att.Text)
	}
	post, _ := l.mmTest()
	if result := c.press(post.ID, att.Actions[0].ID, fakemattermost.AliceUserID); result.PersonStatus != 200 {
		t.Fatalf("press %+v", result)
	}
	eph := c.ephemeral()
	if len(eph) == 0 || !strings.Contains(eph[len(eph)-1].Message, "nothing was changed") {
		t.Fatalf("test press %+v", eph)
	}
	blocks[6]["settings"] = profileJSON{"enabled": false}
	if hidden := send(saToken(t, r, "draft-admin", "admin"), draft, "message:none"); len(hidden.Actions) != 0 {
		t.Fatal("hidden controls")
	}
	for _, n := range []int{16382, 16383, 16384} {
		content := []profileJSON{blocks[0]}
		for left := n; left > 0; {
			width := min(3500, left)
			content = append(content, block(len(content)+10, "custom_text", profileJSON{"text": strings.Repeat("x", width)}))
			left -= width + 1
		}
		boundary := maps.Clone(draft)
		boundary["document"] = profileJSON{"blocks": content}
		if got := len(send(api, boundary, "message:none").Text); got != n && n <= 16383 || n > 16383 && got != n-3501 {
			t.Fatalf("input %d produced %d", n, got)
		}
	}
	entries := api.json(http.MethodGet, "/api/v1/audit-log?action=destination.tested&limit=20", "", 200)["items"].([]any)
	if len(entries) < 6 {
		t.Fatalf("audit entries %d", len(entries))
	}
	if roots := c.roots(c.number(group)); len(roots) != 1 {
		t.Fatalf("a draft counted as a Root message: %d posts", len(roots))
	}
	details := draftJSON(t, entries[0].(profileJSON)["details"])
	if !strings.Contains(details, "profile_draft") || strings.Contains(details, "document") || strings.Contains(details, "xxxx") {
		t.Fatalf("audit %s", details)
	}
	if now, etag := rt.read(); etag != tag || !reflect.DeepEqual(now, original) || !reflect.DeepEqual(catalogue, readBuiltinProfiles(t, api)) || h.count(t, state) != unchanged {
		t.Fatal("a draft or press mutated configuration, delivery or the Alert Group")
	}

	// An actual failed publication makes the Destination Broken. The
	// failing test cannot heal it. A successful test at that address can.
	member := c.fmm + "/channels/" + fakemattermost.ChannelAlerts + "/members/" + fakemattermost.BotUserID
	c.fake(http.MethodDelete, member, "")
	c.fire("broken", "Broken", nil, labels("other"))
	c.waitHealth(dest, "broken")
	var failed destTestResult
	decode(t, api.do(http.MethodPost, path, body(draft)), &failed)
	if classes(failed) != "message:fatal" || failed.Health.State != "broken" {
		t.Fatalf("failed %+v", failed)
	}
	c.fake(http.MethodPut, member, "")
	var passed destTestResult
	decode(t, api.do(http.MethodPost, path, body(draft)), &passed)
	if classes(passed) != "message:none" || passed.Health.State != "healthy" {
		t.Fatalf("recovery %+v", passed)
	}
}
