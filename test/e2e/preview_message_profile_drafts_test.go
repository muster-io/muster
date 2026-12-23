// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const profilePreviews = "/api/v1/message-profile-previews"

func draftJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestPreviewMessageProfileDrafts exercises a real Route, an Alert Group and its
// Stored Snapshot. Every preview uses the same binary and the four C-38 fakes.
func TestPreviewMessageProfileDrafts(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	previews := &layoutPreview{compact: c, h: h}
	route := c.routeOf("Draft", "draft", []string{"alertname"}, dests, "")
	rt := layoutRoute{t: t, h: h, api: c.api, id: route, path: "/api/v1/routes/" + route}
	group := c.fire("draft", "DraftGroup", map[string]string{"summary": "Draft <unsafe> @channel"},
		map[string]string{"category": "draft", "severity": "warning", "pod": "checkout"})
	c.root(c.number(group))
	c.settled()
	snapshot := c.api.json(http.MethodGet, "/api/v1/stored-snapshots?integration="+c.integration+"&limit=1", "", http.StatusOK)["items"].([]any)[0].(map[string]any)["id"].(string)
	initial, tag := rt.read()
	profiles := readBuiltinProfiles(t, c.api)
	sends := previews.sends()
	const countSQL = `SELECT count(*) FROM deliveries`
	const versionSQL = `SELECT coalesce(sum(desired_version),0) FROM deliveries`
	const updatesSQL = `SELECT count(*) FROM open_group_updates`
	count, versions, updates := h.count(t, countSQL), h.count(t, versionSQL), h.count(t, updatesSQL)
	if count == 0 {
		t.Fatal("expected live deliveries before preview")
	}
	legacy := previews.of(route, group, dests[1], "html", previewLayout)
	if legacy["valid"] != true || legacy["sample"] != "alert_group" {
		t.Fatalf("legacy preview: %v", legacy)
	}

	const (
		heading     = "MB0000000000AA"
		labels      = "MB0000000000AB"
		annotations = "MB0000000000AC"
		alerts      = "MB0000000000AD"
		links       = "MB0000000000AE"
		text        = "MB0000000000AF"
		buttons     = "MB0000000000AG"
	)
	type obj = map[string]any
	block := func(id, kind string, settings obj) obj { return obj{"id": id, "kind": kind, "settings": settings} }
	blocks := []obj{
		block(heading, "heading", obj{}), block(labels, "labels", obj{"labels": []string{"cluster"}}),
		block(annotations, "annotations", obj{}), block(alerts, "alerts", obj{"limit": 10, "show_resolved": true}),
		block(links, "links", obj{}), block(buttons, "buttons", obj{}),
	}
	draft := obj{"document": obj{"blocks": blocks}, "channel": "telegram", "route_id": route, "route_etag": tag, "destination_id": dests[1]}
	post := func(d obj) obj {
		t.Helper()
		return c.api.json(http.MethodPost, profilePreviews, draftJSON(t, d), http.StatusOK)
	}
	byID := func(out obj, field, id string) obj {
		t.Helper()
		for _, b := range out[field].([]any) {
			if b.(obj)["id"] == id {
				return b.(obj)
			}
		}
		t.Fatalf("missing %s in %s", id, field)
		return nil
	}
	check := func(limit int, source string) {
		t.Helper()
		out := post(draft)
		if byID(out, "blocks", alerts)["settings"].(obj)["limit"] != float64(limit) ||
			byID(out, "sources", alerts)["settings"].(obj)["limit"] != source || out["route_etag"] != tag ||
			out["sample"] != "example" || out["format"] != "html" || !strings.Contains(out["output"].(string), "HighErrorRate") ||
			strings.Contains(out["output"].(string), "DraftGroup") || len(out["sections"].([]any)) != len(blocks) ||
			byID(out, "sections", alerts)["status"] != "rendered" ||
			!strings.Contains(byID(out, "sections", alerts)["output"].(string), "checkout-1") {
			t.Fatalf("want limit %d from %s with example data: %v", limit, source, out)
		}
	}
	limit := func(n int) obj { return obj{"changes": []obj{{"id": alerts, "settings": obj{"limit": n}}}} }
	reset := obj{"changes": []obj{{"id": alerts, "reset": []string{"limit"}}}}
	check(10, "profile")
	draft["profile_channels"] = obj{"telegram": limit(5)}
	check(5, "profile_channel")
	draft["route_override"] = limit(20)
	check(20, "route")
	draft["route_channels"] = obj{"telegram": limit(7)}
	check(7, "route_channel")
	draft["route_channels"] = obj{"telegram": reset}
	check(20, "route")
	draft["route_override"] = reset
	check(5, "profile_channel")

	local := obj{"blocks": []obj{block(text, "custom_text", obj{"text": "<draft> @all"})},
		"changes": []obj{{"id": labels, "settings": obj{"enabled": false, "labels": []string{}, "caption": "Hosts"}},
			{"id": alerts, "settings": obj{"show_resolved": false}}}}
	draft["route_override"] = local
	for _, tc := range []struct{ order, want []string }{
		{[]string{alerts, labels, text, links}, []string{alerts, labels, annotations, text, links}},
		{[]string{text, alerts, links}, []string{text, labels, annotations, alerts, links}},
		{[]string{labels, text}, []string{labels, annotations, alerts, links, text}},
		{[]string{text}, []string{text, labels, annotations, alerts, links}},
	} {
		local["order"] = tc.order
		out := post(draft)
		values := byID(out, "blocks", labels)["settings"].(obj)
		want := append([]string{heading}, tc.want...)
		want = append(want, buttons)
		if ids := strs(out["blocks"], "id"); !slices.Equal(ids, want) || values["enabled"] != false ||
			values["caption"] != "Hosts" || len(values["labels"].([]any)) != 0 || byID(out, "sections", labels)["status"] != "hidden" ||
			byID(out, "blocks", alerts)["settings"].(obj)["show_resolved"] != false ||
			byID(out, "sources", annotations)["position"] != "profile" || byID(out, "sources", text)["presence"] != "route" ||
			!strings.Contains(out["output"].(string), "&lt;draft&gt;") || strings.Contains(out["output"].(string), "@all") {
			t.Fatalf("retained order %v, want %v and explicit edits, got %v", ids, want, out)
		}
	}
	for _, tc := range []struct {
		after, before string
		index         int
	}{
		{alerts, labels, 3}, {text, labels, 1}, {alerts, text, 3}, {text, "MB0000000000ZZ", 4},
	} {
		draft["route_override"] = obj{"changes": []obj{{"id": annotations, "after": tc.after, "before": tc.before}}}
		out := post(draft)
		if strs(out["blocks"], "id")[tc.index] != annotations || byID(out, "sources", annotations)["position"] != "route" {
			t.Fatalf("move %+v: %v", tc, out)
		}
	}

	saved := profiles["compact"]
	sample := obj{"channel": "telegram", "profile_id": saved["id"], "profile_etag": saved["etag"], "alert_group_id": group,
		"route_id": route, "destination_id": dests[1], "language": "ru"}
	out := post(sample)
	if out["sample"] != "alert_group" || out["profile_etag"] != saved["etag"] || !strings.Contains(out["output"].(string), "&lt;unsafe&gt;") ||
		strings.Contains(out["output"].(string), "@channel") {
		t.Fatalf("Alert Group preview %v", out)
	}
	delete(sample, "alert_group_id")
	sample["stored_snapshot_id"] = snapshot
	if out = post(sample); out["sample"] != "stored_snapshot" {
		t.Fatalf("Stored Snapshot preview %v", out)
	}
	sample["event"] = "ack_timeout"
	if out = post(sample); out["sections"].([]any)[0].(obj)["status"] != "rendered" || out["output"] == "" || out["sections"].([]any)[0].(obj)["diagnostic"] != nil {
		t.Fatalf("Thread preview %v", out)
	}

	invalid := func(d obj, pointer string) {
		t.Helper()
		a := c.api.do(http.MethodPost, profilePreviews, draftJSON(t, d))
		got, code := firstError(t, a)
		if a.status != http.StatusUnprocessableEntity || got != pointer || code == "" {
			t.Errorf("want 422 at %s, got %d %s", pointer, a.status, a.body)
		}
		if (strings.Contains(pointer, "/thread/") || strings.HasSuffix(pointer, "/settings/format")) && !strings.Contains(string(a.body), "Use D") {
			t.Errorf("missing format D suggestion at %s: %s", pointer, a.body)
		}
	}
	for _, tc := range []struct {
		over    obj
		pointer string
	}{
		{obj{"blocks": []obj{block(labels, "labels", obj{})}}, "/route_override/blocks/0/id"},
		{obj{"blocks": []obj{block(text, "summary", obj{}), block("MB0000000000AZ", "summary", obj{})}}, "/route_override/blocks/1/kind"},
		{obj{"changes": []obj{{"id": labels, "after": alerts}, {"id": alerts, "after": labels}}}, "/route_override/changes/1/after"},
		{obj{"order": []string{buttons, alerts}}, "/route_override/order/0"},
		{limit(21), "/route_override/changes/0/settings/limit"},
	} {
		draft["route_override"] = tc.over
		invalid(draft, tc.pointer)
	}
	invalid(obj{"channel": "telegram", "profile_id": saved["id"], "stored_snapshot_id": snapshot, "alert_group_id": group}, "/stored_snapshot_id")
	// Even an unselected channel must respect the inherited style. A patch
	// against a saved parent has no /document to point at.
	for key, value := range (obj{"labels": []string{"pod", "node"}, "annotations": []string{"region"}, "template": "one\ntwo"}) {
		invalid(obj{"channel": "bridge", "profile_id": saved["id"],
			"route_channels": obj{"telegram": obj{"thread": obj{key: value}}}}, "/route_channels/telegram/thread/"+key)
	}
	detailed := profiles["detailed"]
	var alertBlockID string
	for _, item := range detailed["document"].(obj)["blocks"].([]any) {
		b := item.(obj)
		if b["kind"] == "alerts" {
			alertBlockID = b["id"].(string)
		}
	}
	change := obj{"changes": []obj{{"id": alertBlockID, "settings": obj{"format": "a"}}}}
	invalid(obj{"channel": "telegram", "profile_id": detailed["id"], "route_override": change},
		"/route_override/changes/0/settings/format")
	invalid(obj{"channel": "telegram", "profile_id": detailed["id"], "route_channels": obj{"telegram": change}},
		"/route_channels/telegram/changes/0/settings/format")
	for _, tc := range []struct {
		body   obj
		status int
	}{
		{obj{"channel": "telegram", "profile_id": saved["id"], "profile_etag": "stale"}, 412},
		{obj{"channel": "telegram", "profile_id": saved["id"], "route_id": route, "route_etag": "stale"}, 412},
	} {
		a := c.api.do(http.MethodPost, profilePreviews, draftJSON(t, tc.body))
		if a.status != tc.status || strings.Contains(string(a.body), "owning_team_id") || strings.Contains(string(a.body), "document") {
			t.Errorf("refused parent %d %s", a.status, a.body)
		}
	}
	admin := newAgentSignedIn(t, r)
	restricted := func(name string, permissions ...string) patClient {
		t.Helper()
		token := admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens", draftJSON(t, obj{"name": name, "permissions": permissions}), http.StatusCreated)
		return patClient{t: t, base: r.App, token: token["value"].(string)}
	}
	previewOnly := restricted("draft", "templates:preview")
	minimal := obj{"channel": "telegram", "document": obj{"blocks": blocks}}
	previewOnly.json(http.MethodPost, profilePreviews, draftJSON(t, minimal), http.StatusOK)
	for i, tc := range []struct {
		key   string
		id    any
		need  string
		extra []string
	}{
		{"profile_id", saved["id"], "message-profiles:read", nil},
		{"route_id", route, "routes:read", nil},
		{"destination_id", dests[1], "destinations:read", nil},
		{"alert_group_id", group, "alerts:read", []string{"alert-groups:read"}},
		{"alert_group_id", group, "alert-groups:read", []string{"alerts:read"}},
		{"stored_snapshot_id", snapshot, "stored-snapshots:read", []string{"alert-groups:read", "alerts:read"}},
		{"stored_snapshot_id", snapshot, "alerts:read", []string{"alert-groups:read", "stored-snapshots:read"}},
		{"stored_snapshot_id", snapshot, "alert-groups:read", []string{"alerts:read", "stored-snapshots:read"}},
	} {
		client := previewOnly
		if len(tc.extra) > 0 {
			client = restricted(fmt.Sprintf("limited-%d", i), append(tc.extra, "templates:preview")...)
		}
		body := obj{"channel": "telegram", "document": obj{"blocks": blocks}, tc.key: tc.id}
		a := client.do(http.MethodPost, profilePreviews, draftJSON(t, body))
		if a.status != http.StatusForbidden || !strings.Contains(string(a.body), tc.need) {
			t.Errorf("without %s: %d %s", tc.need, a.status, a.body)
		}
	}
	viewer := saToken(t, r, "draft-viewer", "viewer")
	if a := viewer.do(http.MethodPost, profilePreviews, draftJSON(t, minimal)); a.status != http.StatusForbidden {
		t.Errorf("Viewer Service account: %d", a.status)
	}
	checkForeignDraftParent(t, h, c.api)
	if after, etag := rt.read(); etag != tag || !reflect.DeepEqual(after, initial) {
		t.Error("a preview changed the Route or its ETag")
	}
	if !reflect.DeepEqual(profiles, readBuiltinProfiles(t, c.api)) {
		t.Error("a preview changed the catalogue")
	}
	if after := previews.sends(); after != sends {
		t.Errorf("fake send/edit requests changed from %d to %d", sends, after)
	}
	if h.count(t, countSQL) != count || h.count(t, versionSQL) != versions || h.count(t, updatesSQL) != updates {
		t.Error("a preview changed deliveries, Desired states or the open Alert Group queue")
	}
}

// No public operation creates a second Organization. Seed only this foreign
// fixture directly and exercise both lookups through the actual preview API.
func checkForeignDraftParent(t *testing.T, h *Harness, api patClient) {
	t.Helper()
	// Finish the Organization insert so its AFTER trigger creates the
	// upgrade row needed by the profile guard in the next statement.
	h.exec(t, `BEGIN;
        INSERT INTO organizations (public_id,name,time_zone,severity_label,severity_mapping,severity_styles,
            critical_is_urgent,instance_labels,retention_stored_snapshots_days,retention_alert_details_days,
            retention_alert_group_summaries_days,retention_audit_log_days,totp_required,oidc_token_grace_seconds,
            created_at,updated_at)
        SELECT 'RG0000000000BB','Foreign',time_zone,severity_label,severity_mapping,severity_styles,
            critical_is_urgent,instance_labels,14,90,730,365,totp_required,oidc_token_grace_seconds,
            created_at,updated_at FROM organizations;
        INSERT INTO message_profiles (org_id,public_id,name,managed_by,format_version,document,created_at,updated_at)
        SELECT id,'MP0000000000BB','Foreign profile','terraform',1,
            '{"blocks":[{"id":"MB0000000000BB","kind":"heading","settings":{}}]}',created_at,updated_at
        FROM organizations WHERE public_id='RG0000000000BB';
        COMMIT`)
	foreign := h.text(t, `SELECT p.public_id FROM message_profiles p JOIN organizations o ON p.org_id=o.id
        WHERE o.public_id='RG0000000000BB' AND p.name='Foreign profile'`)
	var missing map[string]any
	for _, id := range []string{"MP0000000000ZZ", foreign} {
		a := api.do(http.MethodPost, profilePreviews, draftJSON(t, map[string]any{"channel": "telegram", "profile_id": id}))
		var problem map[string]any
		decode(t, a, &problem)
		if a.status != http.StatusNotFound || a.header.Get("ETag") != "" || problem["detail"] != "No such Message profile." ||
			len(problem) != 5 || problem["instance"] != profilePreviews || problem["type"] == nil || problem["title"] == nil ||
			problem["status"] != float64(404) {
			t.Fatalf("unexpected response to a missing or foreign parent: %d %s", a.status, a.body)
		}
		if missing != nil && !reflect.DeepEqual(missing, problem) {
			t.Errorf("a foreign profile differed from a missing one: %v", problem)
		}
		missing = problem
	}
}
