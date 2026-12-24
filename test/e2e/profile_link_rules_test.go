// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// The draft resolver reads current selections. Check the frozen IDs separately
// in the real document and the post that delivery edits from that document.
func TestProfileLinkRules(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	api := c.api
	const tables = "/api/v1/lookup-tables"
	const rules = "/api/v1/link-rules"
	tableBody := func(host string) string {
		return `{"name":"hosts","columns":["address"],"entries":[{"key":"prod","values":{"address":"https://` + host + `.example.org"}}]}`
	}
	table := api.json(http.MethodPost, tables, tableBody("old"), http.StatusCreated)["id"].(string)
	ruleBody := func(name, path string) string {
		body := profileJSON{"name": name, "scope": profileJSON{"type": "label_value", "label": "pod"},
			"matchers":     []profileJSON{{"label": "node", "op": "!=", "value": "east"}},
			"url_template": `{{ lookup "hosts" .Labels.cluster "address" }}/` + path + `/{{ .Value }}`}
		return draftJSON(t, body)
	}
	create := func(name, path string) string {
		t.Helper()
		return api.json(http.MethodPost, rules, ruleBody(name, path), http.StatusCreated)["id"].(string)
	}
	first, second, duplicate := create("Logs", "logs"), create("Graph", "graph"), create("Copy", "graph")
	// The example used for validation lacks category=linked.
	broken := api.json(http.MethodPost, rules, draftJSON(t, profileJSON{"name": "Optional",
		"scope": profileJSON{"type": "alert_group"}, "matchers": []profileJSON{},
		"url_template": `{{ if eq .Labels.category "linked" }}{{ (index .Alerts 42).Labels.pod }}{{ end }}`}), http.StatusCreated)["id"].(string)
	compact := readBuiltinProfiles(t, api)["compact"]
	profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": compact["id"], "name": "With links"}), http.StatusCreated)
	doc := profile["document"].(profileJSON)
	_, rows := profileBlock(t, doc, "alerts")
	rows["settings"] = profileJSON{"format": "b", "labels": []string{"pod"}, "order": "label", "order_label": "pod", "single": "all"}
	linkIndex, links := profileBlock(t, doc, "links")
	links["settings"] = profileJSON{"rules": "all", "placement": "label"}
	profile = api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	route := c.routeOf("Linked", "linked", []string{"alertname"}, dests[:1], "")
	savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
	c.settled()
	labels := func(pod, node string) map[string]string {
		return map[string]string{"category": "linked", "cluster": "prod", "node": node, "pod": pod}
	}
	c.group("links", "Linked")
	c.alert("links", "east", draftJSON(t, labels("pod-10", "east")), `,"annotations":{"summary":"linked summary"}`)
	c.notify("links", "first notification")
	id := c.groupOf("prod")
	n := c.number(id)
	post := c.root(n)
	if body := post.attachment(t).Text; strings.Contains(body, "old.example.org") {
		t.Fatalf("node still common: %s", body)
	}
	pins := func(group, rule string) int64 {
		t.Helper()
		return h.count(t, `SELECT count(*) FROM alert_group_presentations p
		JOIN alert_groups g ON g.org_id=p.org_id AND g.id=p.alert_group_id
		CROSS JOIN LATERAL jsonb_each(p.document->'channels') ch
		CROSS JOIN LATERAL jsonb_array_elements(ch.value->'blocks') b
		WHERE g.public_id='`+group+`' AND b->>'kind'='links' AND b#>'{settings,rules}' ? '`+rule+`'`)
	}
	for _, rule := range []string{first, second, duplicate, broken} {
		if pins(id, rule) != 4 {
			t.Fatalf("missing initial pin %s", rule)
		}
	}
	// The second Alert removes node from the common labels. This is the
	// original group's next render, with the very same rule definitions.
	c.alert("links", "west", draftJSON(t, labels("pod-2", "west")), `,"annotations":{"summary":"linked summary"}`)
	c.notify("links", "new alerts added")
	waitBody := func(host string) {
		t.Helper()
		eventually(t, "both pinned URLs per Alert on "+host, func() bool {
			current := c.root(n)
			text := current.attachment(t).Text
			if current.ID != post.ID || !strings.Contains(text, "linked summary") || strings.Contains(text, "Copy") || strings.Contains(text, "link_rule_failed") || strings.Count(text, host+".example.org/") != 4 {
				return false
			}
			for _, pod := range []string{"pod-2", "pod-10"} {
				base := "https://" + host + ".example.org/"
				if !strings.Contains(text, "["+pod+"]("+base+"logs/"+pod+") [Graph]("+base+"graph/"+pod+")") {
					return false
				}
			}
			return true
		})
	}
	waitBody("old")
	api.json(http.MethodPut, tables+"/"+table, tableBody("new"), http.StatusOK, "If-Match", "*")
	waitBody("new")
	eventually(t, "all edits and replies", func() bool {
		return h.count(t, `SELECT (SELECT count(*) FROM open_group_updates)
			+ (SELECT count(*) FROM deliveries WHERE state='pending')
			+ (SELECT count(*) FROM thread_replies WHERE state IN ('collecting','pending'))`) == 0
	})
	traffic := &layoutPreview{compact: c, h: h}
	version := func() int64 {
		return h.count(t, `SELECT d.desired_version FROM deliveries d JOIN alert_groups g
			ON g.org_id=d.org_id AND g.id=d.alert_group_id WHERE g.public_id='`+id+`'`)
	}
	rename := func(rule, name, path string, edits int) {
		t.Helper()
		v, patches, notices := version(), len(c.patches(post.ID)), len(c.notifications())
		api.json(http.MethodPut, rules+"/"+rule, ruleBody(name, path), http.StatusOK, "If-Match", "*")
		c.settled()
		if version() != v+int64(edits) || len(c.patches(post.ID)) != patches+edits || len(c.notifications()) != notices {
			t.Fatalf("rename %s: version %d -> %d, edits %d, notifications %d", name, v, version(), len(c.patches(post.ID))-patches, len(c.notifications())-notices)
		}
	}
	rename(first, "Hidden", "logs", 0)
	rename(second, "Visible", "graph", 1)
	if body := c.post(post.ID).attachment(t).Text; strings.Contains(body, "Hidden") || strings.Count(body, "[Visible]") != 2 {
		t.Fatalf("incorrect link names: %s", body)
	}
	rename(second, "Graph", "graph", 1)
	rename(first, "Logs", "logs", 0)
	observations := func() string {
		t.Helper()
		state := h.text(t, `SELECT jsonb_build_array(
			(SELECT count(*) FROM timeline_entries),
			(SELECT count(*) FROM profile_template_results),
			(SELECT count(*) FROM profile_template_failures),
			(SELECT template_error FROM routes WHERE public_id='`+route+`'),
			(SELECT jsonb_agg(jsonb_build_array(id,desired_version,encode(desired_hash,'hex')) ORDER BY id) FROM deliveries)
		)::text`)
		for _, rep := range h.Replicas {
			state += "|" + rep.Metric(t, `muster_template_errors_total{route="`+route+`",destination="",template="link_rule"}`)
			state += "|" + rep.Metric(t, `muster_template_render_duration_seconds_count{template="link_rule"}`)
		}
		return state
	}
	before, sends := observations(), traffic.sends()
	settings := links["settings"].(profileJSON)
	settings["rules"] = []string{second, first, duplicate, broken}
	draft := profileJSON{"document": doc, "channel": "mattermost", "alert_group_id": id}
	preview := func() profileJSON {
		t.Helper()
		return api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
	}
	for _, placement := range []string{"shared", "beside_alert", "label"} {
		settings["placement"] = placement
		out := preview()
		section := out["sections"].([]any)[linkIndex].(profileJSON)
		result := section["links"].(profileJSON)
		items := result["items"].([]any)
		if len(items) != 4 || result["placement"] != placement || section["diagnostic"] != "link_rule_failed" || !strings.Contains(out["output"].(string), "linked summary") {
			t.Fatalf("placement %s: %v", placement, out)
		}
		for _, raw := range items {
			item := raw.(profileJSON)
			pod := strings.TrimPrefix(item["href"].(string), "https://new.example.org/logs/")
			want := first
			if strings.Contains(pod, "/graph/") {
				pod = strings.TrimPrefix(item["href"].(string), "https://new.example.org/graph/")
				want = second
			}
			if pod != "pod-2" && pod != "pod-10" || item["link_rule_id"] != want || item["inline"] != (placement == "label" && want == first) {
				t.Fatalf("URL and ID %v", item)
			}
			if placement == "shared" {
				if item["block_id"] != links["id"] || item["row_index"] != nil {
					t.Fatalf("shared %v", item)
				}
				continue
			}
			wantRow := float64(0)
			if pod == "pod-10" {
				wantRow = 1
			}
			if item["block_id"] != rows["id"] || item["row_index"] != wantRow || (item["value_index"] != nil) != (placement == "label") {
				t.Fatalf("wrong target %v", item)
			}
		}
	}
	rows["settings"].(profileJSON)["limit"] = 1
	if body := preview()["output"].(string); strings.Contains(body, "pod-10") || !strings.Contains(body, "logs/pod-2") {
		t.Fatalf("shortened: %s", body)
	}
	rows["settings"].(profileJSON)["labels"] = []string{"node"}
	if body := preview()["output"].(string); strings.Contains(body, "[west](") || strings.Contains(body, "pod-10") || !strings.Contains(body, "[Logs](https://new.example.org/logs/pod-2)") {
		t.Fatalf("removed value: %s", body)
	}
	token := newAgentSignedIn(t, r).json(http.MethodPost, "/api/v1/me/personal-access-tokens", `{"name":"preview-links","permissions":["templates:preview","alert-groups:read","alerts:read"]}`, http.StatusCreated)
	limited := patClient{t: t, base: r.App, token: token["value"].(string)}
	if a := limited.do(http.MethodPost, profilePreviews, draftJSON(t, draft)); a.status != http.StatusForbidden || !strings.Contains(string(a.body), "link-rules:read") || strings.Contains(string(a.body), first) {
		t.Fatalf("permission: %d %s", a.status, a.body)
	}
	if after := observations(); after != before || traffic.sends() != sends {
		t.Fatalf("preview effects: %s -> %s", before, after)
	}
	if a := api.do(http.MethodDelete, rules+"/"+first, "", "If-Match", "*"); a.status != http.StatusNoContent {
		t.Fatalf("delete %d %s", a.status, a.body)
	}
	c.settled()
	if body := c.root(n).attachment(t).Text; strings.Contains(body, "/logs/") || !strings.Contains(body, "/graph/") {
		t.Fatalf("deleted rule: %s", body)
	}
	replacement := create("Logs", "replacement")
	c.settled()
	if a := api.do(http.MethodPost, profilePreviews, draftJSON(t, draft)); a.status != http.StatusNotFound {
		t.Fatalf("stale draft: %d %s", a.status, a.body)
	}
	if replacement == first || pins(id, first) != 4 || pins(id, replacement) != 0 || strings.Contains(c.root(n).attachment(t).Text, "/replacement/") {
		t.Fatal("same name replaced an existing pin")
	}
	settings["rules"] = "all"
	if text := preview()["output"].(string); !strings.Contains(text, "/replacement/") {
		t.Fatalf("draft inherited the group's IDs: %s", text)
	}
	next := c.fire("links2", "LinkedAgain", nil, labels("pod-2", "west"))
	if pins(next, replacement) != 4 || pins(next, first) != 0 || !strings.Contains(c.root(c.number(next)).attachment(t).Text, "/replacement/") {
		t.Fatal("new Alert Group did not pick the replacement")
	}
}

func TestProfileBesideAlertLookupRerender(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	const empty = `{"name":"hosts","columns":["url"],"entries":[]}`
	const populated = `{"name":"hosts","columns":["url"],"entries":[{"key":"prod","values":{"url":"https://inspect.example.org"}}]}`
	table := api.json(http.MethodPost, "/api/v1/lookup-tables", empty, http.StatusCreated)["id"].(string)
	api.json(http.MethodPost, "/api/v1/link-rules", draftJSON(t, profileJSON{
		"name": "Inspect", "matchers": []profileJSON{}, "scope": profileJSON{"type": "label_value", "label": "pod"},
		"url_template": `{{ lookup "hosts" .Labels.cluster "url" }}/{{ .Value }}`,
	}), http.StatusCreated)
	compact := readBuiltinProfiles(t, api)["compact"]
	profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Beside", "source_id": compact["id"]}), http.StatusCreated)
	doc := profile["document"].(profileJSON)
	_, alerts := profileBlock(t, doc, "alerts")
	alerts["settings"] = profileJSON{"format": "b", "order": "oldest", "show_resolved": false, "single": "all", "labels": []string{"pod"}}
	doc["blocks"] = slices.Insert(doc["blocks"].([]any), 1, any(profileJSON{"id": "MB0000000000XA", "kind": "custom_text", "settings": profileJSON{"text": "Pinned note"}}))
	api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	route := c.routeOf("Beside", "beside", []string{"alertname"}, dests[:1], "")
	savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
	c.settled()
	labels := func(pod string) map[string]string {
		return map[string]string{"category": "beside", "pod": pod, "cluster": "prod"}
	}
	id := c.fire("beside", "TwoPods", nil, labels("live"), labels("retired"))
	root := c.root(c.number(id))
	c.alert("beside", "beside-1", draftJSON(t, labels("retired")), `,"status":"resolved"`)
	c.notify("beside", "one alert resolved")
	c.settled()
	text := func() string { return c.post(root.ID).attachment(t).Text }
	before := text()
	if !strings.Contains(before, "Pinned note") || !strings.Contains(before, "live") || strings.Contains(before, "retired") || strings.Contains(before, "[Inspect]") {
		t.Fatalf("empty Lookup: %s", before)
	}
	const link = " [Inspect](https://inspect.example.org/live)"
	for _, body := range []string{populated, empty} {
		n := len(c.patches(root.ID))
		api.json(http.MethodPut, "/api/v1/lookup-tables/"+table, body, http.StatusOK, "If-Match", "*")
		c.settled()
		got := text()
		if strings.Count(got, link) != 0 && body == empty || strings.Count(got, link) != 1 && body == populated || strings.ReplaceAll(got, link, "") != before || len(c.patches(root.ID)) != n+1 {
			t.Fatalf("Lookup changed other content: %s -> %s", before, got)
		}
	}
}

// These profiles cannot pass through a C-38 projection. Its Links line
// is fixed at the end and its field list has stricter validation.
func TestProfileLinkCompactOrder(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	compact := readBuiltinProfiles(t, api)["compact"]
	api.json(http.MethodPost, "/api/v1/link-rules", `{"name":"Inspect","matchers":[],"scope":{"type":"alert_group"},
		"url_template":"https://inspect.example.org/group"}`, http.StatusCreated)
	const link = "[Inspect](https://inspect.example.org/group)"
	const summary = "Check placement"
	for _, name := range []string{"BeforeText", "AllFields", "RepeatedFields", "LabelWithSpace"} {
		profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": name, "source_id": compact["id"]}), http.StatusCreated)
		doc := profile["document"].(profileJSON)
		category := strings.ToLower(name)
		labels := map[string]string{"category": category}
		var lines []string
		if name == "BeforeText" {
			i, links := profileBlock(t, doc, "links")
			blocks := slices.Delete(doc["blocks"].([]any), i, i+1)
			doc["blocks"] = slices.Insert(blocks, 1, any(links))
		} else {
			_, info := profileBlock(t, doc, "information")
			keys := strings.Fields("a b c d e f g h i j k")
			switch name {
			case "RepeatedFields":
				keys = []string{"pod", "node", "pod"}
			case "LabelWithSpace":
				keys = []string{"pod", "service name"}
			}
			var fields []string
			for _, key := range keys {
				fields = append(fields, "label:"+key)
				labels[key] = "original-" + key
				lines = append(lines, key+": "+labels[key])
			}
			info["settings"].(profileJSON)["fields"] = fields
		}
		api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
		route := c.routeOf(name, category, []string{"alertname"}, dests[:1], "")
		savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
		c.settled()
		group := c.fire(category, name, map[string]string{"summary": summary}, labels)
		delivered := c.root(c.number(group)).attachment(t).Text
		preview := api.json(http.MethodPost, profilePreviews, draftJSON(t, profileJSON{
			"document": doc, "alert_group_id": group, "channel": "mattermost", "route_id": route,
		}), http.StatusOK)
		for _, text := range []string{preview["output"].(string), delivered} {
			if strings.Count(text, link) != 1 || !strings.Contains(text, summary) ||
				(strings.Index(text, link) < strings.Index(text, summary)) != (name == "BeforeText") {
				t.Fatalf("%s misplaced group link: %s", name, text)
			}
			if len(lines) > 0 && !strings.Contains(text, strings.Join(lines, "\n")) {
				t.Fatalf("%s lost the ordered Information fields: %s", name, text)
			}
		}
	}
}

func TestProfileLinkChannelOrderReset(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	api.json(http.MethodPost, "/api/v1/link-rules", `{"name":"Inspect","matchers":[],"scope":{"type":"alert_group"},
		"url_template":"https://inspect.example.org/group"}`, http.StatusCreated)
	compact := readBuiltinProfiles(t, api)["compact"]
	profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Channel order", "source_id": compact["id"]}), http.StatusCreated)
	doc := profile["document"].(profileJSON)
	_, links := profileBlock(t, doc, "links")
	_, alerts := profileBlock(t, doc, "alerts")
	doc["profile_channels"] = profileJSON{"telegram": profileJSON{"changes": []profileJSON{{"id": links["id"], "before": alerts["id"]}}}}
	api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	rt := impactRoute(t, h, api, c.routeOf("Channel order", "order", []string{"alertname"}, dests[1:2], ""))
	savedProfileRoute(rt, func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
	c.settled()
	open := func(name string) int {
		t.Helper()
		group := c.fire(strings.ToLower(name), name, map[string]string{"summary": "Check order"},
			map[string]string{"category": "order", "pod": "pod-a"}, map[string]string{"category": "order", "pod": "pod-b"})
		n := c.number(group)
		c.tgText(n)
		return n
	}
	check := func(n int, fieldsFirst, linkFirst bool) {
		t.Helper()
		body := c.tgText(n)
		summary, fields := strings.Index(body, "Check order"), strings.Index(body, "Started:")
		link, pod := strings.Index(body, "https://inspect.example.org/group"), strings.Index(body, "pod-a")
		if summary < 0 || fields < 0 || (fields < summary) != fieldsFirst || min(link, pod) <= max(fields, summary) ||
			(link < pod) != linkFirst || strings.Count(body, "https://inspect.example.org/group") != 1 {
			t.Fatalf("Telegram #%d fields first %t link before Alerts %t: %s", n, fieldsFirst, linkFirst, body)
		}
	}
	reorder := func(order ...string) {
		t.Helper()
		savedProfileRoute(rt, func(m profileJSON) {
			delete(m, "message_profile")
			m["own_message_layout"] = true
			m["message_layout"].(profileJSON)["order"] = order
		})
		c.settled()
	}
	first := open("BeforeOrder")
	check(first, false, true)
	reorder("fields", "text", "labels", "alerts")
	check(first, true, true)
	// Links follows Labels to the end. An Alert Group opened here must
	// retain the same binding as the recipient from before either edit.
	reorder("text", "fields", "alerts", "labels")
	check(first, false, false)
	second := open("AfterOrder")
	check(second, false, false)
	savedProfileRoute(rt, func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_layout"] = false
	})
	c.settled()
	check(first, false, true)
	check(second, false, true)
	check(open("AfterReset"), false, true)
}
