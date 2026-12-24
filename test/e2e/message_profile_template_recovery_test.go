// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// One block fails on both messengers and a second only on Mattermost.
// A second and third Alert recover these parts independently. The template
// example supplied on save has two Alerts and a different title.
func TestMessageProfileTemplateRecovery(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	api := c.api
	preset := readBuiltinProfiles(t, api)["compact"]
	clone := func(name string) profileJSON {
		return api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": preset["id"], "name": name}), http.StatusCreated)
	}
	profile, unrelated := clone("Recovery"), clone("Unrelated")
	doc := profile["document"].(profileJSON)
	const one, two = "MB0000000000RA", "MB0000000000RB"
	const first = "first {{ (index .Alerts 1).Labels.pod }}"
	const second = `second {{ if eq .AlertGroup.Title "TemplateRecovery" }}{{ (index .Alerts 2).Labels.pod }}{{ end }}`
	part := func(id, source string) profileJSON {
		return profileJSON{"id": id, "kind": "custom_text", "settings": profileJSON{"template": source}}
	}
	doc["blocks"] = slices.Insert(doc["blocks"].([]any), 1, any(part(one, first)), any(part(two, second)))
	doc["profile_channels"] = profileJSON{"telegram": profileJSON{"changes": []profileJSON{{"id": two, "settings": profileJSON{"enabled": false}}}}}
	profile = api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	route := c.routeOf("Template recovery", "recovery", []string{"alertname"}, dests[:2], "")
	savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
	c.group("recovery", "TemplateRecovery")
	add := func(pod, reason string) {
		t.Helper()
		c.alert("recovery", pod, draftJSON(t, profileJSON{"category": "recovery", "cluster": "recovery", "pod": pod}), `,"annotations":{"summary":"safe substitute"}`)
		c.notify("recovery", reason)
	}
	add("pod-1", "first notification")
	group := c.groupOf("recovery")
	root := c.root(c.number(group))
	if body := root.attachment(t).Text; strings.Contains(body, "index .Alerts") || !strings.Contains(body, "safe substitute") {
		t.Fatalf("failed block changed its neighbor: %s", body)
	}
	fallbackCount := func() int64 {
		return h.count(t, `SELECT count(*) FROM timeline_entries t JOIN alert_groups g ON g.id=t.alert_group_id
        WHERE g.public_id='`+group+`' AND t.system_event='fallback_template_used'`)
	}
	active := func() int64 {
		return h.count(t, `SELECT count(*) FROM profile_template_failures f JOIN alert_groups g ON g.id=f.alert_group_id
        WHERE g.public_id='`+group+`' AND f.since IS NOT NULL`)
	}
	status := func(want ...string) {
		t.Helper()
		eventually(t, "individual template failures", func() bool {
			return active() == int64(len(want)) && h.count(t, "SELECT count(*) FROM profile_template_results") == 0
		})
		st := api.json(http.MethodGet, "/api/v1/system-status", "", http.StatusOK)
		var got []string
		for _, item := range st["profile_template_failures"].([]any) {
			v := item.(profileJSON)
			if v["route_id"] != route {
				continue
			}
			if v["profile_id"] != profile["id"] || v["content_revision"] != profile["content_revision"] || v["slot"] != "custom_text" ||
				v["alert_group_id"] != group || v["diagnostic"] != "template_execution_failed" {
				t.Fatalf("cause: %v", v)
			}
			got = append(got, v["channel"].(string)+"/"+v["block_id"].(string))
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("got causes %v, want %v", got, want)
		}
		summaries := 0
		for _, item := range st["template_errors"].([]any) {
			v := item.(profileJSON)
			if v["subject"].(profileJSON)["id"] == route && v["template"] == "root_message" {
				summaries++
			}
		}
		warning := api.json(http.MethodGet, "/api/v1/routes/"+route, "", http.StatusOK)["template_error"]
		if summaries != min(len(want), 1) || (warning != nil) != (len(want) > 0) || fallbackCount() != 3 {
			t.Fatalf("summary %d, warning %v, Timeline %d", summaries, warning, fallbackCount())
		}
		eventually(t, "MusterTemplateError posture", func() bool { return slices.Contains(c.internalAlerts(), "MusterTemplateError") == (len(want) > 0) })
	}
	failures := []string{"mattermost/" + one, "mattermost/" + two, "telegram/" + one}
	status(failures...)
	// A different save is not a result for the failed parts.
	api.json(http.MethodPut, profileURL(unrelated), `{"name":"Other profile"}`, http.StatusOK, "If-Match", unrelated["etag"].(string))
	status(failures...)
	c.settled()
	traffic := &layoutPreview{compact: c, h: h}
	metric := func() int {
		var total int
		for _, rep := range h.Replicas {
			n, _ := strconv.Atoi(rep.Metric(t, `muster_template_errors_total{route="`+route+`",destination="",template="root_message"}`))
			total += n
		}
		return total
	}
	eventually(t, "committed template counters", func() bool { return metric() >= 3 })
	before, sends, deliveries := metric(), traffic.sends(), h.count(t, "SELECT count(*) FROM deliveries")
	draft := profileJSON{"channel": "mattermost", "alert_group_id": group, "document": doc, "destination_id": dests[0]}
	preview := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
	for i, id := range []string{one, two} {
		section := preview["sections"].([]any)[i+1].(profileJSON)
		if section["id"] != id || section["diagnostic"] != "template_execution_failed" || section["template"].(profileJSON)["substituted"] != true || section["output"] != "" {
			t.Fatalf("section: %v", section)
		}
	}
	doc["blocks"].([]any)[1] = part(one, "{{ if }}")
	profileFieldError(t, api.do(http.MethodPost, profilePreviews, draftJSON(t, draft)), "/document/blocks/1/settings/template")
	doc["blocks"].([]any)[1] = part(one, "draft {{ .AlertGroup.Title }}")
	preview = api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
	if !strings.Contains(preview["output"].(string), "draft TemplateRecovery") {
		t.Fatal("draft was not rendered")
	}
	status(failures...)
	if metric() != before || traffic.sends() != sends || h.count(t, "SELECT count(*) FROM deliveries") != deliveries {
		t.Fatal("preview changed a counter, messenger or queue")
	}
	// An old client changes the Route body without changing the three
	// failing Custom text slots. Simulate its writer taking ownership
	// of the warning, including the exact same diagnostic and timestamp.
	editRoot := func(value any) {
		t.Helper()
		savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) {
			delete(o, "message_profile")
			o["policy"].(profileJSON)["templates"].(profileJSON)["root_message"] = value
		})
		c.settled()
		status(failures...)
	}
	editRoot("legacy {{ .AlertGroup.Title }}")
	h.fixtureWrite(t, "UPDATE routes SET template_error=template_error WHERE public_id='"+route+"'")
	marker := func() int64 {
		return h.count(t, "SELECT count(*) FROM profile_template_projections p JOIN routes r ON r.org_id=p.org_id AND r.id=p.route_id WHERE r.public_id='"+route+"'")
	}
	if marker() != 0 {
		t.Fatal("previous writer left the projection marked")
	}
	editRoot(nil)
	if marker() != 1 {
		t.Fatal("retiring the inherited Root template did not project remaining causes")
	}
	add("pod-2", "new alerts added")
	status("mattermost/" + two)
	add("pod-3", "new alerts added")
	status()
	eventually(t, "both substitutions replaced on the same post", func() bool {
		post := c.root(c.number(group))
		text := post.attachment(t).Text
		return post.ID == root.ID && strings.Contains(text, "first pod") && strings.Contains(text, "second pod") && !strings.Contains(text, "draft ")
	})
}

func TestMessageProfileLegacyLine(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	rt := impactRoute(t, h, c.api, c.routeOf("Line", "line", []string{"alertname"}, dests[:1], ""))
	savedProfileRoute(rt, func(o profileJSON) {
		delete(o, "message_profile")
		o["policy"].(profileJSON)["templates"] = profileJSON{"line": `{{ mention "all" }} {{ .GeneratorURL }} {{ .Labels.pod }}
next {{ .Labels.pod }} @here`}
	})
	c.group("line", "LegacyLine")
	for _, pod := range []string{"first", "second"} {
		c.alert("line", pod, draftJSON(t, profileJSON{"cluster": "line", "category": "line", "pod": pod}), `,"generator_url":"https://prom.example.org/`+pod+`"`)
	}
	c.notify("line", "first notification")
	group := c.groupOf("line")
	number := c.number(group)
	post := c.root(number)
	check := func(p mmPost, want string) {
		t.Helper()
		mentions, body := p.mentionsAndBody()
		if p.ID != post.ID || mentions != want || strings.Contains(body, "@here") || strings.Contains(body, "@all") ||
			strings.Count(body, "@\u200ball") != 2 || strings.Count(body, "@\u200bhere") != 2 ||
			!strings.Contains(body, "https://prom.example.org/first first\nnext first") || !strings.Contains(body, "https://prom.example.org/second second\nnext second") || !strings.Contains(body, "@\u200bhere\n@\u200ball") {
			t.Fatalf("mentions %q, body %q", mentions, body)
		}
	}
	check(post, "@all")
	savedProfileRoute(rt, func(o profileJSON) {
		delete(o, "message_profile")
		o["policy"].(profileJSON)["language"] = "ru"
	})
	c.settled()
	check(c.root(number), "")
	eventually(t, "line results applied", func() bool { return h.count(t, "SELECT count(*) FROM profile_template_results") == 0 })
	traffic := &layoutPreview{compact: c, h: h}
	before := traffic.sends()
	second := h.text(t, `SELECT a.labels->>'pod' FROM alert_group_alerts m JOIN alert_groups g ON g.id=m.alert_group_id JOIN alerts a ON a.id=m.alert_id
        WHERE g.public_id='`+group+`' AND m.state='firing' ORDER BY m.starts_at,m.id LIMIT 1`)
	doc := profileJSON{"ack_timeout_notice": "notice {{ (index .Alerts 1).Labels.pod }}", "blocks": []profileJSON{
		{"id": "MB0000000000AA", "kind": "heading", "settings": profileJSON{}},
		{"id": "MB0000000000AB", "kind": "alerts", "settings": profileJSON{"limit": 1}},
		{"id": "MB0000000000AC", "kind": "buttons", "settings": profileJSON{}},
	}}
	draft := profileJSON{"channel": "mattermost", "alert_group_id": group, "document": doc, "event": "ack_timeout"}
	out := c.api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
	if out["output"] != "notice "+second || traffic.sends() != before || h.count(t, "SELECT count(*) FROM profile_template_results") != 0 || h.count(t, "SELECT count(*) FROM profile_template_failures WHERE since IS NOT NULL") != 0 {
		t.Fatalf("Ack timeout preview diverged or wrote a result: %v", out)
	}
}

func TestMessageProfileTemplateOnDestinationGain(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	preset := readBuiltinProfiles(t, api)["compact"]
	profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": preset["id"], "name": "New channel"}), http.StatusCreated)
	doc := profile["document"].(profileJSON)
	const id = "MB0000000000TG"
	doc["profile_channels"] = profileJSON{"telegram": profileJSON{"blocks": []profileJSON{
		{"id": id, "kind": "custom_text", "settings": profileJSON{"template": "{{ (index .Alerts 1).Labels.pod }}"}},
	}}}
	profile = api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	route := c.routeOf("New channel", "gain", []string{"alertname"}, dests[:1], "")
	rt := impactRoute(t, h, api, route)
	savedProfileRoute(rt, func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
	group := c.fire("gain", "NewChannel", nil, map[string]string{"category": "gain", "pod": "one"})
	c.root(c.number(group))
	c.settled()
	metric := func() int {
		var total int
		for _, rep := range h.Replicas {
			n, _ := strconv.Atoi(rep.Metric(t, `muster_template_errors_total{route="`+route+`",destination="",template="root_message"}`))
			total += n
		}
		return total
	}
	entries := func() int64 {
		return h.count(t, `SELECT count(*) FROM timeline_entries e JOIN alert_groups g ON g.id=e.alert_group_id WHERE g.public_id='`+group+`' AND e.system_event='fallback_template_used'`)
	}
	if metric() != 0 || entries() != 0 {
		t.Fatal("Telegram template ran before joining")
	}
	savedProfileRoute(rt, func(o profileJSON) {
		delete(o, "destination_ids")
		o["destination_entries"] = append(o["destination_entries"].([]any), profileJSON{"destination_id": dests[1], "severity_condition": "any"})
	})
	c.settled()
	eventually(t, "Telegram failure on membership gain", func() bool {
		return h.count(t, `SELECT count(*) FROM profile_template_failures f JOIN alert_groups g ON g.id=f.alert_group_id
 WHERE g.public_id='`+group+`' AND f.channel='telegram' AND f.block_id='`+id+`' AND f.since IS NOT NULL`) == 1 &&
			h.count(t, "SELECT count(*) FROM profile_template_results") == 0 && entries() == 1 && metric() == 1
	})
}

func TestMessageProfileRetireWithoutDestinations(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	def := impactRoute(t, h, api, h.text(t, "SELECT public_id FROM routes WHERE is_default AND deleted_at IS NULL"))
	const body = "second {{ (index .Alerts 1).Labels.pod }}"
	set := func(value any) {
		t.Helper()
		savedProfileRoute(def, func(o profileJSON) {
			delete(o, "message_profile")
			o["policy"].(profileJSON)["templates"].(profileJSON)["root_message"] = value
			o["destination_entries"] = []any{}
		})
	}
	set(body)
	route := c.routeOf("Retirement", "retire", []string{"alertname"}, dests[:1], body)
	group := c.fire("retire", "Retirement", nil, map[string]string{"category": "retire", "pod": "only"})
	c.root(c.number(group))
	active := func(id string) bool {
		return h.count(t, `SELECT count(*) FROM profile_template_failures f JOIN routes r ON r.org_id=f.org_id AND r.id=f.route_id
        JOIN alert_groups g ON g.id=f.alert_group_id WHERE g.public_id='`+group+`' AND r.public_id='`+id+`' AND f.since IS NOT NULL`) == 1
	}
	eventually(t, "first failure", func() bool { return active(route) })
	if moved := api.json(http.MethodPost, "/api/v1/routes/"+route+"/move-open-alert-groups", "", http.StatusOK)["moved"]; moved != float64(1) {
		t.Fatalf("moved %v", moved)
	}
	c.settled()
	eventually(t, "warning moved without a new recipient", func() bool {
		return active(def.id) && !active(route) && h.count(t, "SELECT count(*) FROM thread_replies WHERE state='pending'") == 0
	})
	traffic := &layoutPreview{compact: c, h: h}
	before := traffic.sends()
	set(nil)
	c.settled()
	eventually(t, "retire the removed template without a render", func() bool {
		return !active(def.id) && h.count(t, "SELECT count(*) FROM profile_template_results") == 0 &&
			h.count(t, "SELECT count(*) FROM profile_template_projections") == 0 &&
			h.count(t, "SELECT count(*) FROM routes WHERE template_error_since IS NOT NULL") == 0 &&
			!slices.Contains(c.internalAlerts(), "MusterTemplateError")
	})
	if got := traffic.sends(); got != before {
		t.Fatalf("removal sent %d messages", got-before)
	}
}
