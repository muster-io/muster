// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
)

func previewBlock(id, kind string, settings profileJSON) profileJSON {
	return profileJSON{"id": "MB0000000000" + id, "kind": kind, "settings": settings}
}

// TestSimulateMessagePreviews exercises a real source from A against
// B's language and draft, including the channel-specific representation.
func TestSimulateMessagePreviews(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	api := c.api
	traffic := &layoutPreview{compact: c, h: h}
	c.routeOf("From A", "from", []string{"alertname"}, dests, "")
	route := c.route("To B", "other", dests, func(p profileJSON) { p["language"] = "ru" })
	_, tag := impactRoute(t, h, api, route).read()
	labels := []map[string]string{
		{"category": "from", "pod": "east", "severity": "warning", "code": "503"},
		{"category": "from", "pod": "west", "severity": "warning", "code": "503"},
	}
	group := c.fire("from", "PreviewSource", map[string]string{"summary": "source values"}, labels...)
	c.root(c.number(group))
	c.settled()
	snapshot := api.json(http.MethodGet, "/api/v1/stored-snapshots?integration="+c.integration+"&limit=1", "", http.StatusOK)["items"].([]any)[0].(profileJSON)["id"]
	start := readClock(t, r).Now.UTC().Add(-time.Hour).Truncate(time.Second)
	end := start.Add(10 * time.Minute)
	admin := newAgentSignedIn(t, r)
	viewer, operator := saToken(t, r, "preview-viewer", "viewer"), saToken(t, r, "preview-operator", "admin")
	preset := readBuiltinProfiles(t, api)["compact"]
	rule := api.json(http.MethodPost, "/api/v1/link-rules", `{"name":"Preview pods","matchers":[],"scope":{"type":"label_value","label":"pod"},"url_template":"https://pods.example.org/{{ .Value }}"}`, http.StatusCreated)
	doc := profileJSON{"blocks": []profileJSON{
		previewBlock("AA", "heading", profileJSON{}),
		previewBlock("AB", "information", profileJSON{"fields": []string{"route", "firing_total"}}),
		previewBlock("AC", "alerts", profileJSON{"limit": 5, "format": "d", "labels": []string{"pod"}, "show_resolved": true}),
		previewBlock("AD", "links", profileJSON{"rules": []any{rule["id"]}, "placement": "label"}),
		previewBlock("AE", "custom_text", profileJSON{"text": "[open](https://example.org/?token=private-content(part)synthetic-tail&panel=42)"}),
		previewBlock("AF", "buttons", profileJSON{}),
	}}
	source := profileJSON{"alert_group_id": group}
	draft := profileJSON{"channel": "telegram", "document": doc, "route_id": route, "route_etag": tag, "source": source,
		"route_override": profileJSON{"changes": []profileJSON{{"id": "MB0000000000AC", "settings": profileJSON{"limit": 1}}}},
		"simulation":     profileJSON{"event": "reminder", "status": "resolved", "started_at": start, "resolved_at": end, "resolved_indices": []int{1}}}
	preview := func(d profileJSON) profileJSON {
		t.Helper()
		return api.json(http.MethodPost, profilePreviews, draftJSON(t, d), http.StatusOK)
	}
	// Observe the state that a real render, ingestion or test would touch.
	const state = `SELECT jsonb_build_array(
		(SELECT count(*) FROM stored_snapshots), (SELECT count(*) FROM alerts),
		(SELECT jsonb_agg(jsonb_build_array(id,status,event_seq,firing_alert_count,resolved_alert_count) ORDER BY id) FROM alert_groups),
		(SELECT count(*) FROM timeline_entries), (SELECT count(*) FROM open_group_updates),
		(SELECT count(*) FROM thread_replies), (SELECT count(*) FROM profile_template_results),
		(SELECT count(*) FROM profile_template_failures),
		(SELECT jsonb_agg(jsonb_build_array(id,template_error,template_error_since) ORDER BY id) FROM routes),
		(SELECT jsonb_agg(jsonb_build_array(id,health,broken_since,version) ORDER BY id) FROM destinations),
		(SELECT jsonb_agg(jsonb_build_array(id,state,desired_version,encode(desired_hash,'hex')) ORDER BY id) FROM deliveries)
	)::text`
	c.settled()
	before, sends := h.text(t, state), traffic.sends()
	for i, channel := range []string{"mattermost", "telegram", "slack", "bridge"} {
		draft["channel"], draft["destination_id"] = channel, dests[i]
		root := preview(draft)
		reply := root["reply"].(profileJSON)
		s := root["state"].(profileJSON)
		if s["language"] != "ru" || s["status"] != "resolved" || s["started_at"] != start.Format(time.RFC3339) ||
			s["resolved_at"] != end.Format(time.RFC3339) || s["alert_group_id"] != group || s["firing_count"] != float64(1) || s["resolved_count"] != float64(1) ||
			root["sample"] != "alert_group" || root["route_etag"] != tag || root["thread_event"] != nil ||
			!strings.Contains(root["output"].(string), "PreviewSource") || !strings.Contains(root["output"].(string), "To B") ||
			root["sources"].([]any)[2].(profileJSON)["settings"].(profileJSON)["limit"] != "route" ||
			len(root["sections"].([]any)[2].(profileJSON)["rows"].([]any)) != 1 ||
			reply["thread_event"].(profileJSON)["kind"] != "reminder" || strings.Contains(reply["output"].(string), "PreviewSource") {
			t.Fatalf("wrong context for %s: %v", channel, root)
		}
		for _, message := range []profileJSON{root, reply} {
			technical := message["technical"].(profileJSON)
			wire := technical["payload"].(profileJSON)
			budget := message["budget"].(profileJSON)
			if len(wire) == 0 || budget["basis"] != "payload" || budget["fits"] != true || message["diagnostics"] == nil || message["output"] == "" ||
				technical["assumed_limits"] != false || channel == "bridge" && (wire["body"] == nil || (wire["layout"] == nil && technical["layout_unavailable_reason"] == nil)) {
				t.Fatalf("missing %s technical view: %v", channel, message)
			}
		}
		raw := draftJSON(t, root)
		for _, hidden := range []string{"private-content", "synthetic-tail", `"callback_data"`, `"action_id"`, `"integration":`, `"alert_id":`} {
			if strings.Contains(raw, hidden) {
				t.Fatalf("unsafe %s result: %s", channel, hidden)
			}
		}
	}

	heading := previewBlock("AA", "heading", profileJSON{})
	ordinaryDoc := profileJSON{"blocks": []profileJSON{heading,
		previewBlock("AB", "labels", profileJSON{"labels": []string{"code"}, "aliases": profileJSON{"code": "Status"}}),
		previewBlock("AC", "custom_text", profileJSON{"text": "Basic checks failed"}),
	}}
	for i, channel := range []string{"mattermost", "telegram", "slack", "bridge"} {
		d := profileJSON{"channel": channel, "document": ordinaryDoc, "destination_id": dests[i], "alert_group_id": group}
		ordinary := preview(d)
		delete(d, "alert_group_id")
		d["source"] = source
		explicit := preview(d)
		for _, key := range []string{"blocks", "sections", "output", "sources", "thread", "required_service"} {
			if !reflect.DeepEqual(ordinary[key], explicit[key]) {
				t.Fatalf("%s changed %s: %v / %v", channel, key, ordinary[key], explicit[key])
			}
		}
		if !strings.Contains(explicit["output"].(string), "Basic checks failed") ||
			!strings.Contains(draftJSON(t, explicit["technical"]), "Basic checks failed") ||
			!strings.Contains(draftJSON(t, explicit["blocks"]), `"code":"Status"`) {
			t.Fatalf("%s lost ordinary content: %v", channel, explicit)
		}
	}

	plain := profileJSON{"blocks": []profileJSON{heading, previewBlock("AB", "alerts", profileJSON{"show_resolved": true})}}
	for _, example := range []string{"single_alert", "mixed_statuses", "long_content", "unavailable_link"} {
		d := profileJSON{"channel": "bridge", "document": plain, "source": profileJSON{"example": example},
			"simulation": profileJSON{"alert_count": 4, "resolved_count": 2, "status": "acknowledged", "event": "republication"}}
		out := preview(d)
		tech := out["technical"].(profileJSON)
		s := out["state"].(profileJSON)
		if out["sample"] != "example" || s["example"] != example || s["status"] != "acknowledged" || s["resolved_count"] != float64(2) ||
			s["firing_count"] != float64(2) || tech["assumed_limits"] != true || tech["layout_unavailable_reason"] != "no_cached_info" ||
			out["budget"].(profileJSON)["limit"] != float64(500) || out["reply"].(profileJSON)["thread_event"].(profileJSON)["kind"] != "republication" {
			t.Fatalf("example %s: %v", example, out)
		}
	}

	alert := threadAlert("JSONInput", "json", "json-pod", "input", start)
	webhook := profileJSON{"groupKey": "preview", "alerts": []profileJSON{alert}, "status": "firing"}
	input := profileJSON{"channel": "telegram", "document": plain, "source": profileJSON{"alertmanager": webhook}, "simulation": profileJSON{"event": "alerts_added"}}
	jsonOut := preview(input)
	if jsonOut["sample"] != "alertmanager" || !strings.Contains(jsonOut["output"].(string), "JSONInput") ||
		jsonOut["reply"].(profileJSON)["thread_event"].(profileJSON)["kind"] != "alerts_added" {
		t.Fatalf("JSON sample %v", jsonOut)
	}
	// A firing Alert can have a future endsAt. Only changing its
	// membership should replace that time in template data.
	expiring := threadAlert("Expiring", "expiring", "pod", "expiry", start)
	expires := start.Add(24 * time.Hour)
	expiring["endsAt"] = expires
	expiry := profileJSON{"channel": "telegram", "document": profileJSON{"blocks": []profileJSON{heading,
		previewBlock("AB", "custom_text", profileJSON{"template": "{{ (index .Alerts 0).EndsAt }}"}),
	}}, "source": profileJSON{"alertmanager": profileJSON{"groupKey": "expiry", "status": "firing", "alerts": []profileJSON{expiring}}}}
	readEnd := func() string {
		t.Helper()
		return preview(expiry)["sections"].([]any)[1].(profileJSON)["output"].(string)
	}
	original := readEnd()
	expiry["simulation"] = profileJSON{"event": "reminder"}
	reminder := readEnd()
	expiry["simulation"] = profileJSON{"resolved_indices": []int{0}}
	resolved := readEnd()
	if original != expires.String() || reminder != original || resolved == original || resolved == "" || strings.Contains(resolved, "0001-01-01") {
		t.Fatalf("webhook endsAt: source %q, reminder %q, resolved %q", original, reminder, resolved)
	}
	degraded := preview(profileJSON{"channel": "bridge", "source": profileJSON{"example": "single_alert"}, "document": profileJSON{"blocks": []profileJSON{
		heading, previewBlock("AB", "custom_text", profileJSON{"priority": "low", "text": strings.Repeat("x", 600)}),
		previewBlock("AC", "custom_text", profileJSON{"template": "{{ index .Alerts 20 }}"}),
	}}})
	if diagnostics := draftJSON(t, degraded["diagnostics"]); !strings.Contains(diagnostics, "block_removed") || !strings.Contains(diagnostics, "template_execution_failed") {
		t.Fatalf("missing diagnostics %s", diagnostics)
	}
	for _, old := range []profileJSON{{}, {"alert_group_id": group}, {"stored_snapshot_id": snapshot}, {"event": "ack_timeout"}, {"republication": true}} {
		old["channel"], old["document"] = "telegram", plain
		out := preview(old)
		if out["technical"] != nil || out["state"] != nil || out["reply"] != nil || out["output"] == "" {
			t.Fatalf("legacy preview changed %v", out)
		}
	}

	// These permissions are conjunctive even when a single draft needs
	// all of them. The Profile supplies the validator for the replacement.
	draft["profile_id"], draft["profile_etag"] = preset["id"], preset["etag"]
	permissions := []string{"templates:preview", "alerts:read", "alert-groups:read", "message-profiles:read", "routes:read", "destinations:read", "link-rules:read"}
	for i, missing := range permissions {
		allowed := slices.Delete(slices.Clone(permissions), i, i+1)
		pat := admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens", draftJSON(t, profileJSON{"name": fmt.Sprintf("preview-%d", i), "permissions": allowed}), http.StatusCreated)
		client := patClient{t: t, base: r.App, token: pat["value"].(string)}
		a := client.do(http.MethodPost, profilePreviews, draftJSON(t, draft))
		if a.status != 403 || !strings.Contains(string(a.body), missing) || strings.Contains(string(a.body), group) || strings.Contains(string(a.body), "PreviewSource") {
			t.Fatalf("without %s: %d %s", missing, a.status, a.body)
		}
	}
	if a := viewer.do(http.MethodPost, profilePreviews, draftJSON(t, draft)); a.status != 403 || strings.Contains(string(a.body), group) {
		t.Fatalf("viewer Service account: %d %s", a.status, a.body)
	}
	operator.json(http.MethodPost, profilePreviews, draftJSON(t, draft), 200)
	for _, key := range []string{"profile_etag", "route_etag", "destination_etag"} {
		prev := draft[key]
		draft[key] = "stale"
		api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), 412)
		if prev != nil {
			draft[key] = prev
		} else {
			delete(draft, key)
		}
	}
	reject := func(d profileJSON, path string) {
		t.Helper()
		profileFieldError(t, api.do(http.MethodPost, profilePreviews, draftJSON(t, d)), path)
	}
	draft["event"] = "reminder"
	reject(draft, "/event")
	delete(draft, "event")
	draft["simulation"] = profileJSON{"resolved_count": 1, "resolved_indices": []int{0}}
	reject(draft, "/simulation/resolved_indices")
	draft["simulation"] = profileJSON{"resolved_indices": []int{0, 2}}
	reject(draft, "/simulation/resolved_indices/1")
	draft["simulation"] = profileJSON{"status": "firing", "resolved_at": end}
	reject(draft, "/simulation/resolved_at")
	for key, value := range (profileJSON{"endsAt": "bad", "annotations": profileJSON{"": "bad"}, "labels": profileJSON{}}) {
		prev := alert[key]
		alert[key] = value
		path := "/source/alertmanager/alerts/0/" + key
		if key == "annotations" {
			path += "/"
		}
		reject(input, path)
		alert[key] = prev
	}
	alert["annotations"] = profileJSON{"note": strings.Repeat("x", 1<<20)}
	if a := api.do(http.MethodPost, profilePreviews, draftJSON(t, input)); a.status != 413 {
		t.Fatalf("app body limit: %d", a.status)
	}
	profileFieldError(t, api.do(http.MethodPost, "/api/v1/destinations/"+dests[3]+"/tests", draftJSON(t, profileJSON{"profile_draft": draft})), "/profile_draft/source")
	if after := h.text(t, state); before != after || sends != traffic.sends() {
		t.Fatalf("preview changed live state or sent a request: %s -> %s", before, after)
	}

	for i, l := range labels {
		c.alert("from", fmt.Sprint("from-", i), draftJSON(t, l), `,"status":"resolved"`)
	}
	c.notify("from", "resolved")
	eventually(t, "the sample to resolve", func() bool { return c.alertGroup(group)["status"] == "resolved" })
	advance(t, r, 91*86400)
	reject(profileJSON{"channel": "telegram", "document": plain, "source": source, "simulation": profileJSON{"status": "firing"}}, "/source/alert_group_id")
}

// TestSimulationMembershipSQL compares ordinary and explicit reads with a
// label owner outside the C-12 sample. Exercise real refiring and movement
// through ingestion and the dispatcher, including the original Timeline API.
func TestSimulationMembershipSQL(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c := &compact{mm: newMM(t, h, r)}
	api := c.api
	dest := c.destination("membership", c.connection(50), fakemattermost.ChannelAlerts, nil, 50)
	c.routeOf("Membership", "thread", []string{"alertname", "cluster"}, []string{dest}, "")
	token := api.json(http.MethodPost, "/api/v1/integrations/"+c.integration+"/tokens", `{"name":"sample"}`, 201)["value"].(string)
	start := readClock(t, r).Now.UTC().Add(-time.Hour).Truncate(time.Second)
	alerts := make([]profileJSON, 1002)
	for i := range alerts {
		alerts[i] = threadAlert("Large", fmt.Sprintf("large-%d", i), fmt.Sprintf("pod-%d", i), "note", start.Add(-time.Duration(i)*time.Second))
	}
	alerts[1001]["labels"].(profileJSON)["pod"] = "pod-1000"
	threadSnapshot(t, h, r, token, "Large", alerts...)
	group := c.groupOf("Large")
	c.root(c.number(group))
	c.settled()
	rule := api.json(http.MethodPost, "/api/v1/link-rules", `{"name":"First owner","matchers":[],"scope":{"type":"label_value","label":"pod"},"url_template":"https://owners.example.org/{{ .Labels.rack }}"}`, 201)["id"]
	list := profileJSON{"format": "d", "labels": []string{"pod"}, "single": "all", "order": "oldest", "limit": 1, "show_resolved": false}
	doc := profileJSON{"blocks": []profileJSON{
		previewBlock("AA", "heading", profileJSON{}),
		previewBlock("AB", "information", profileJSON{"fields": []string{"firing_total"}}),
		previewBlock("AC", "alerts", list),
		previewBlock("AD", "links", profileJSON{"rules": []any{rule}, "placement": "label"}),
	}}
	preview := func(fields profileJSON) profileJSON {
		t.Helper()
		fields["channel"], fields["document"] = "telegram", doc
		return api.json(http.MethodPost, profilePreviews, draftJSON(t, fields), 200)
	}
	simulate := func(options profileJSON) profileJSON {
		t.Helper()
		return preview(profileJSON{"source": profileJSON{"alert_group_id": group}, "simulation": options})
	}
	// The two oldest Alerts share pod-1000. C-12 awards the rule URL
	// to the newer one. The oldest keeps only its own Source link.
	checkOwner := func(message profileJSON, href string, row int) {
		t.Helper()
		items := message["sections"].([]any)[3].(profileJSON)["links"].(profileJSON)["items"].([]any)
		var seen bool
		for _, item := range items {
			link := item.(profileJSON)
			if link["link_rule_id"] != rule {
				continue
			}
			if seen || href == "" || link["href"] != href || link["row_index"] != float64(row) {
				t.Fatalf("wrong rule owner: %v", items)
			}
			seen = true
		}
		if seen != (href != "") || strings.Contains(message["output"].(string), "owners.example.org/") != seen {
			t.Fatalf("expected rule URL %q at row %d: %v", href, row, message)
		}
	}
	compare := func() profileJSON {
		t.Helper()
		ordinary := preview(profileJSON{"alert_group_id": group})
		explicit := simulate(profileJSON{})
		if !reflect.DeepEqual(explicit["sections"], ordinary["sections"]) || explicit["output"] != ordinary["output"] ||
			explicit["state"].(profileJSON)["firing_count"] != float64(1002) {
			t.Fatalf("ordinary and explicit reads differed: %v / %v", ordinary, explicit)
		}
		return ordinary
	}
	ordinary := compare()
	checkOwner(ordinary, "", -1)
	list["limit"] = 2
	checkOwner(compare(), "https://owners.example.org/rackpod-1000", 1)
	list["limit"] = 1
	// Resolving the first owner removes it from the comparison set.
	// The remaining Alert now owns the link in both messages.
	index := h.count(t, `SELECT count(*) FROM alert_group_alerts m JOIN alert_groups g ON g.id=m.alert_group_id
		WHERE g.public_id='`+group+`' AND m.alert_id<(SELECT id FROM alerts WHERE fingerprint='large-1000')`)
	out := simulate(profileJSON{"resolved_indices": []int64{index}, "event": "alerts_added"})
	for _, message := range []profileJSON{out, out["reply"].(profileJSON)} {
		section := message["sections"].([]any)[2].(profileJSON)
		checkOwner(message, "https://owners.example.org/rackpod-1001", 0)
		if section["firing_count"] != float64(1001) || section["rows"].([]any)[0].(profileJSON)["fingerprint"] != "large-1001" {
			t.Fatalf("membership and owner selection differed: %v", message)
		}
	}
	out = simulate(profileJSON{"resolved_count": 1001})
	if !strings.Contains(out["output"].(string), "1 / 1002") || out["state"].(profileJSON)["resolved_count"] != float64(1001) {
		t.Fatalf("suffix reduced the comparison set: %v", out)
	}
	first := h.text(t, `SELECT a.fingerprint FROM alerts a JOIN alert_group_alerts m ON m.alert_id=a.id JOIN alert_groups g ON g.id=m.alert_group_id
		WHERE g.public_id='`+group+`' ORDER BY m.alert_id LIMIT 1`)
	out = simulate(profileJSON{"alert_count": 1})
	if out["state"].(profileJSON)["firing_count"] != float64(1) || out["sections"].([]any)[2].(profileJSON)["rows"].([]any)[0].(profileJSON)["fingerprint"] != first {
		t.Fatalf("resize did not use stable Alert ID order: %v", out)
	}
	if after := preview(profileJSON{"alert_group_id": group}); !reflect.DeepEqual(ordinary, after) {
		t.Fatal("ordinary response changed after membership simulation")
	}

	one := threadAlert("Episodes", "one", "first", "old", start)
	two := threadAlert("Episodes", "two", "second", "kept", start)
	threadSnapshot(t, h, r, token, "Episodes", one)
	group = c.groupOf("Episodes")
	c.root(c.number(group))
	c.settled()
	threadSnapshot(t, h, r, token, "Episodes", one, two)
	entries := threadEntries(t, c.mm, group, "alerts_added")
	if len(entries) == 0 {
		t.Fatal("missing Alerts added Timeline entry")
	}
	event := preview(profileJSON{"alert_group_id": group, "timeline_entry_id": entries[0], "event": "alerts_added"})
	if event["thread_event"].(profileJSON)["timeline_entry_id"] != entries[0] || event["reply"] != nil || event["technical"] != nil {
		t.Fatalf("legacy Timeline event: %v", event)
	}
	one["status"], one["endsAt"] = "resolved", start.Add(time.Minute)
	threadSnapshot(t, h, r, token, "Episodes", two, one)
	one = threadAlert("Episodes", "one", "refired", "new", start.Add(2*time.Minute))
	threadSnapshot(t, h, r, token, "Episodes", one, two)
	if got := simulate(profileJSON{}); got["state"].(profileJSON)["firing_count"] != float64(2) || got["state"].(profileJSON)["resolved_count"] != float64(0) {
		t.Fatalf("counted an old episode %v", got)
	}
	two["status"], two["endsAt"] = "resolved", start.Add(3*time.Minute)
	threadSnapshot(t, h, r, token, "Episodes", one, two)
	c.command(group, "resolve")
	advance(t, r, 1+int(h.count(t, `SELECT grace_period_seconds FROM routes WHERE name='Membership'`)))
	eventually(t, "the current episode to move", func() bool {
		return h.count(t, `SELECT count(*) FROM alert_group_alerts WHERE state='moved' AND episode=2`) == 1
	})
	out = simulate(profileJSON{"resolved_indices": []int{}})
	if out["state"].(profileJSON)["firing_count"] != float64(1) || out["sections"].([]any)[2].(profileJSON)["rows"].([]any)[0].(profileJSON)["fingerprint"] != "two" {
		t.Fatalf("earlier episode of a moved Alert reappeared: %v", out)
	}

	// There is no public operation for creating a second Organization.
	checkForeignDraftParent(t, h, api)
	h.exec(t, `INSERT INTO alert_groups(org_id,public_id,number,route_id,group_key_labels,group_key_values,group_key_sha256,
		title,common_labels,common_annotations,integration_ids,status,severity_level,urgent,created_at,last_changed_at,resolved_at,resolved_by_kind,resolve_reason)
		SELECT o.id,'AG0000000000BB',1,g.route_id,g.group_key_labels,g.group_key_values,g.group_key_sha256,'Foreign data',
		g.common_labels,g.common_annotations,g.integration_ids,'resolved',g.severity_level,false,g.created_at,g.last_changed_at,g.last_changed_at,'system','resolved'
		FROM alert_groups g CROSS JOIN organizations o WHERE g.public_id='`+group+`' AND o.public_id='RG0000000000BB'`)
	if h.count(t, `SELECT count(*) FROM alert_groups WHERE public_id='AG0000000000BB'`) != 1 {
		t.Fatal("missing foreign Alert Group fixture")
	}
	var missing profileJSON
	for _, id := range []string{"AG0000000000ZZ", "AG0000000000BB"} {
		d := profileJSON{"channel": "telegram", "document": doc, "source": profileJSON{"alert_group_id": id}}
		problem := api.json(http.MethodPost, profilePreviews, draftJSON(t, d), 404)
		if missing != nil && !reflect.DeepEqual(missing, problem) {
			t.Fatal("foreign Alert Group distinguishable from missing")
		}
		missing = problem
	}
}
