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
)

type profileJSON = map[string]any

func profileURL(p profileJSON) string { return messageProfilesURL + "/" + p["id"].(string) }

func readProfile(api patClient, p profileJSON) profileJSON {
	api.t.Helper()
	return api.json(http.MethodGet, profileURL(p), "", http.StatusOK)
}

func profileBlock(t *testing.T, doc profileJSON, kind string) (int, profileJSON) {
	t.Helper()
	for i, item := range doc["blocks"].([]any) {
		b := item.(profileJSON)
		if b["kind"] == kind {
			return i, b
		}
	}
	t.Fatalf("missing %s in %v", kind, doc)
	return 0, nil
}

func profileUpdates(api patClient, p profileJSON) []any {
	api.t.Helper()
	return api.json(http.MethodGet, "/api/v1/audit-log?action=message_profile.updated&resource_id="+p["id"].(string), "", http.StatusOK)["items"].([]any)
}

func profileConflict(t *testing.T, a answer, code string) {
	t.Helper()
	var problem profileJSON
	decode(t, a, &problem)
	if a.status != http.StatusConflict || problem["code"] != code || a.header.Get("ETag") != "" {
		t.Fatalf("want conflict %s, got %d %s", code, a.status, a.body)
	}
}

func profileFieldError(t *testing.T, a answer, pointer string) {
	t.Helper()
	if p, code := firstError(t, a); a.status != http.StatusUnprocessableEntity || p != pointer || code == "" || a.header.Get("ETag") != "" {
		t.Fatalf("want 422 at %s, got %d %s", pointer, a.status, a.body)
	}
}

// TestManageMessageProfiles exercises C-44.AC-3 through the same listeners as the UI and automation.
func TestManageMessageProfiles(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	api := adminAPI(t, r.App)
	admin := newAgentSignedIn(t, r)
	presets := readBuiltinProfiles(t, api)
	source := presets["detailed"]
	a := api.do(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{
		"source_id": source["id"], "source_etag": source["etag"], "name": "Operations", "managed_by": "terraform",
	}))
	var saved profileJSON
	decode(t, a, &saved)
	if a.status != http.StatusCreated || saved["etag"] != a.header.Get("ETag") || a.header.Get("Location") != profileURL(saved) ||
		saved["system_key"] != nil || saved["content_revision"] != float64(1) || saved["id"] == source["id"] {
		t.Fatalf("create from Detailed: %d %s", a.status, a.body)
	}
	checkCopiedBlocks(t, source, saved)
	doc := readProfile(api, saved)["document"].(profileJSON)
	_, alerts := profileBlock(t, doc, "alerts")
	_, labels := profileBlock(t, doc, "labels")
	alerts["settings"].(profileJSON)["limit"] = 12
	const addition = "MB0000000000BB"
	doc["profile_channels"] = profileJSON{"telegram": profileJSON{
		"blocks":  []profileJSON{{"id": addition, "kind": "custom_text", "settings": profileJSON{"template": "{{ .AlertGroup.Title }}"}}},
		"order":   []any{alerts["id"], addition, labels["id"]},
		"changes": []profileJSON{{"id": addition, "after": alerts["id"], "before": labels["id"], "settings": profileJSON{"enabled": false}}},
		"thread":  profileJSON{"limit": 4},
	}}
	doc["ack_timeout_notice"] = "{{ .AlertGroup.URL }}"
	body := draftJSON(t, profileJSON{"document": doc})
	edited := api.json(http.MethodPut, profileURL(saved), body, http.StatusOK, "If-Match", saved["etag"].(string))
	if edited["etag"] == saved["etag"] || edited["content_revision"] != float64(2) || edited["format_version"] != saved["format_version"] ||
		edited["managed_by"] != "terraform" || !reflect.DeepEqual(readProfile(api, edited), edited) {
		t.Fatalf("edit: %v", edited)
	}
	noop := api.json(http.MethodPut, profileURL(saved), body, http.StatusOK, "If-Match", edited["etag"].(string))
	if !reflect.DeepEqual(edited, noop) {
		t.Fatal("a no-op changed the saved profile")
	}
	if a = api.do(http.MethodPut, profileURL(saved), body, "If-Match", saved["etag"].(string)); a.status != http.StatusPreconditionFailed {
		t.Fatalf("stale tag: %d %s", a.status, a.body)
	}
	if a = api.do(http.MethodPut, profileURL(saved), body); a.status != http.StatusPreconditionRequired {
		t.Fatalf("missing tag: %d %s", a.status, a.body)
	}
	checkProfileRefusals(t, api, source, edited)
	if !reflect.DeepEqual(readProfile(api, source), source) || !reflect.DeepEqual(readProfile(api, edited), edited) {
		t.Fatal("source or copy changed on refusal")
	}
	updates := profileUpdates(api, edited)
	if len(updates) != 1 {
		t.Fatalf("got %d profile updates", len(updates))
	}
	diff := updates[0].(profileJSON)["diff"].([]any)
	if len(diff) != 1 || diff[0].(profileJSON)["pointer"] != "/document" ||
		!reflect.DeepEqual(diff[0].(profileJSON)["before"], saved["document"]) ||
		!reflect.DeepEqual(diff[0].(profileJSON)["after"], edited["document"]) {
		t.Fatalf("wrong document diff: %v", diff)
	}
	a = admin.putWithIfMatch(profileURL(edited), `{"name":"Operations renamed"}`, edited["etag"].(string))
	var renamed profileJSON
	decode(t, a, &renamed)
	if a.status != http.StatusOK || renamed["etag"] == edited["etag"] || renamed["content_revision"] != edited["content_revision"] ||
		renamed["managed_by"] != "terraform" || len(profileUpdates(api, renamed)) != 2 {
		t.Fatalf("UI rename: %d %s", a.status, a.body)
	}

	team := api.json(http.MethodPost, "/api/v1/teams", `{"name":"Profile team","slug":"profile-team","own_working_hours":false}`, http.StatusCreated)["id"]
	teamCopy := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{
		"source_id": renamed["id"], "owning_team_id": team, "name": "Team copy",
	}), http.StatusCreated)
	if teamCopy["owning_team_id"] != team || teamCopy["managed_by"] != nil || teamCopy["content_revision"] != float64(1) {
		t.Fatalf("team copy: %v", teamCopy)
	}
	checkCopiedBlocks(t, renamed, teamCopy)
	preview := api.json(http.MethodPost, profilePreviews, draftJSON(t, profileJSON{"profile_id": teamCopy["id"], "channel": "telegram"}), http.StatusOK)
	if preview["thread"].(profileJSON)["limit"] != float64(4) {
		t.Fatal("preview lost the copied channel override")
	}
	checkProfileScopes(t, r, api, renamed)
	checkOrganizationProfiles(t, h, api, renamed, teamCopy, presets["compact"])
	checkProfileAudit(t, r, renamed)
	checkForeignProfileWrites(t, h, api, renamed)
	if !reflect.DeepEqual(readProfile(api, renamed), renamed) || !reflect.DeepEqual(readProfile(api, source), source) ||
		len(profileUpdates(api, renamed)) != 2 || len(profileUpdates(api, source)) != 0 {
		t.Fatal("a refused write changed the source, copy or Audit log")
	}
}

func checkCopiedBlocks(t *testing.T, src, dst profileJSON) {
	t.Helper()
	left := src["document"].(profileJSON)
	right := dst["document"].(profileJSON)
	before, after := left["blocks"].([]any), right["blocks"].([]any)
	if len(before) != len(after) || len(after) == 0 {
		t.Fatal("copy lost blocks")
	}
	mapping := map[any]any{}
	for i, item := range before {
		old, next := item.(profileJSON), after[i].(profileJSON)
		if old["kind"] != next["kind"] || !reflect.DeepEqual(old["settings"], next["settings"]) {
			t.Fatalf("copy changed block %d", i)
		}
		mapping[old["id"]] = next["id"]
	}
	if left["profile_channels"] != nil {
		telegram := func(doc profileJSON) profileJSON {
			return doc["profile_channels"].(profileJSON)["telegram"].(profileJSON)
		}
		from, to := telegram(left), telegram(right)
		old := from["blocks"].([]any)[0].(profileJSON)["id"]
		mapping[old] = to["blocks"].([]any)[0].(profileJSON)["id"]
		for i, id := range from["order"].([]any) {
			if mapping[id] != to["order"].([]any)[i] {
				t.Fatalf("order %d not remapped", i)
			}
		}
		for _, k := range []string{"id", "after", "before"} {
			id := from["changes"].([]any)[0].(profileJSON)[k]
			if mapping[id] != to["changes"].([]any)[0].(profileJSON)[k] {
				t.Fatalf("reference %s not remapped", k)
			}
		}
	}
	seen := map[any]bool{}
	for _, id := range mapping {
		if mapping[id] != nil || seen[id] || !strings.HasPrefix(id.(string), "MB") {
			t.Fatalf("shared or duplicate ID %v", id)
		}
		seen[id] = true
	}
}

func checkProfileRefusals(t *testing.T, api patClient, builtin, saved profileJSON) {
	t.Helper()
	put := func(p profileJSON, body profileJSON) answer {
		return api.do(http.MethodPut, profileURL(p), draftJSON(t, body), "If-Match", p["etag"].(string))
	}
	profileConflict(t, put(builtin, profileJSON{"name": "Forbidden"}), "builtin_immutable")
	profileConflict(t, put(saved, profileJSON{"name": "detailed"}), "name_taken")
	for _, tc := range []struct{ kind, broken string }{
		{"heading", "{{ .Labels }}"}, {"summary", "{{ env \"HOME\" }}"}, {"alerts", "{{ .Alerts.Firing }}"}, {"ack_timeout_notice", "{{ index .Alerts 99 }}"},
	} {
		doc := readProfile(api, saved)["document"].(profileJSON)
		path := "/document/ack_timeout_notice"
		if tc.kind == "ack_timeout_notice" {
			doc[tc.kind] = tc.broken
		} else {
			i, b := profileBlock(t, doc, tc.kind)
			b["settings"].(profileJSON)["template"] = tc.broken
			path = fmt.Sprintf("/document/blocks/%d/settings/template", i)
		}
		profileFieldError(t, put(saved, profileJSON{"name": "Partially saved", "document": doc}), path)
	}
	doc := readProfile(api, saved)["document"].(profileJSON)
	i, _ := profileBlock(t, doc, "labels")
	doc["blocks"] = slices.Delete(doc["blocks"].([]any), i, i+1)
	delete(doc, "profile_channels")
	profileConflict(t, put(saved, profileJSON{"document": doc}), "profile_impact_required")
	a := api.do(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": saved["id"], "source_etag": builtin["etag"], "name": "Stale copy"}))
	if a.status != http.StatusPreconditionFailed {
		t.Fatalf("stale source: %d %s", a.status, a.body)
	}
}

func checkProfileScopes(t *testing.T, r *Replica, api patClient, saved profileJSON) {
	t.Helper()
	admin := newAgentSignedIn(t, r)
	token := func(name string, permissions ...string) patClient {
		t.Helper()
		o := admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens", draftJSON(t, profileJSON{"name": name, "permissions": permissions}), http.StatusCreated)
		return patClient{t: t, base: r.App, token: o["value"].(string)}
	}
	writer := token("profile-writer", "message-profiles:write")
	const scratch = `{"name":"Write only","document":{"blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{"show_number":true}}]}}`
	only := writer.json(http.MethodPost, messageProfilesURL, scratch, http.StatusCreated)
	if only["name"] != "Write only" || !reflect.DeepEqual(readProfile(api, only), only) {
		t.Fatal("scratch creation failed")
	}
	reader := token("profile-reader", "message-profiles:read")
	viewer := saToken(t, r, "profile-viewer", "viewer")
	for _, client := range []patClient{writer, reader, viewer} {
		copyBody := draftJSON(t, profileJSON{"source_id": saved["id"], "name": "Forbidden"})
		for _, a := range []answer{client.do(http.MethodPost, messageProfilesURL, copyBody),
			client.do(http.MethodPut, profileURL(saved), "{}", "If-Match", saved["etag"].(string))} {
			if a.status != http.StatusForbidden || a.header.Get("ETag") != "" || strings.Contains(string(a.body), saved["name"].(string)) || strings.Contains(string(a.body), "ack_timeout_notice") {
				t.Fatalf("partial token: %d %s", a.status, a.body)
			}
		}
	}
	legacy := token("organization-writer", "organization:write")
	if a := putOrganization(legacy, func(m profileJSON) {
		if m["default_message_profile_id"] != nil || m["message_status_styles"] != nil || m["message_label_exclusions"] != nil {
			t.Fatal("organization writer can see profiles")
		}
		m["name"] = "Organization without profile access"
	}); a.status != http.StatusOK || strings.Contains(string(a.body), "default_message_profile_id") {
		t.Fatalf("legacy settings: %d %s", a.status, a.body)
	}
	for _, client := range []patClient{writer, legacy, reader} {
		a := putOrganization(client, func(m profileJSON) { m["default_message_profile_id"] = saved["id"] })
		if a.status != http.StatusForbidden {
			t.Fatalf("partial token set the default: %d %s", a.status, a.body)
		}
	}
}

func checkOrganizationProfiles(t *testing.T, h *Harness, api patClient, saved, team, builtin profileJSON) {
	t.Helper()
	read := func() profileJSON { return api.json(http.MethodGet, "/api/v1/organization", "", http.StatusOK) }
	storm := func(o profileJSON) profileJSON {
		return o["message_status_styles"].(profileJSON)["storm"].(profileJSON)
	}
	current := read()
	if current["default_message_profile_id"] != builtin["id"] {
		t.Fatal("previous settings input changed default")
	}
	countAudit := func() int64 {
		return h.count(t, ` SELECT count(*) FROM audit_log WHERE action='organization.updated' `)
	}
	priorAudit := countAudit()
	for _, tc := range []struct {
		path   string
		change func(profileJSON)
	}{
		{"/default_message_profile_id", func(o profileJSON) { o["default_message_profile_id"] = team["id"] }},
		{"/message_status_styles/storm/emoji", func(o profileJSON) { storm(o)["emoji"] = strings.Repeat("🔥", 9) }},
		{"/message_status_styles/storm/emoji", func(o profileJSON) { storm(o)["emoji"] = "\ufffd" }},
		{"/message_status_styles/storm/emoji", func(o profileJSON) { storm(o)["emoji"] = "🌧❄️" }},
		{"/message_label_exclusions/0", func(o profileJSON) { o["message_label_exclusions"] = []string{"invalid label"} }},
		{"/message_status_styles/storm/color", func(o profileJSON) { storm(o)["color"] = "blue" }},
		{"/message_label_exclusions/1", func(o profileJSON) { o["message_label_exclusions"] = []string{"pod", "pod"} }},
	} {
		a := putOrganization(api, func(m profileJSON) {
			m["default_message_profile_id"] = saved["id"]
			m["message_label_exclusions"] = []string{"pod_*"}
			storm(m)["color"] = "#0077aa"
			tc.change(m)
		})
		profileFieldError(t, a, tc.path)
		if !reflect.DeepEqual(read(), current) || countAudit() != priorAudit {
			t.Fatalf("partial settings after %s", tc.path)
		}
	}
	profileConflict(t, api.do(http.MethodPut, profileURL(saved), draftJSON(t, profileJSON{"owning_team_id": team["owning_team_id"]}), "If-Match", saved["etag"].(string)), "profile_impact_required")
	before := h.count(t, `SELECT count(*) FROM open_group_updates`)
	masks := []any{"pod_*", "instance", "*secret*", "app-name", "k8s.app", "app.kubernetes.io/name", "k8s.*"}
	a := putOrganization(api, func(m profileJSON) {
		m["name"] = "Visible legacy change"
		m["default_message_profile_id"], m["message_label_exclusions"] = saved["id"], masks
		storm(m)["color"], storm(m)["emoji"] = "#0077aa", "‼️"
	})
	if a.status != http.StatusOK {
		t.Fatalf("Organization presentation: %d %s", a.status, a.body)
	}
	updated := read()
	if updated["default_message_profile_id"] != saved["id"] || !reflect.DeepEqual(updated["message_label_exclusions"], masks) ||
		storm(updated)["color"] != "#0077aa" || storm(updated)["emoji"] != "‼️" || len(updated["message_status_styles"].(profileJSON)) != 5 ||
		h.count(t, `SELECT count(*) FROM open_group_updates`) != before || countAudit() != priorAudit+1 {
		t.Fatalf("saved settings: %v", updated)
	}
	catalogue := api.json(http.MethodGet, messageProfilesURL, "", http.StatusOK)
	for _, key := range []string{"default_message_profile_id", "message_label_exclusions", "message_status_styles"} {
		if !reflect.DeepEqual(catalogue[key], updated[key]) {
			t.Fatalf("catalogue and Organization disagree on %s", key)
		}
	}
	id := h.text(t, `SELECT public_id FROM routes WHERE is_default AND deleted_at IS NULL`)
	rt := layoutRoute{t: t, h: h, api: api, id: id, path: "/api/v1/routes/" + id}
	_, tag := rt.read()
	body := rt.body(func(m profileJSON) {
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["alerts_listed"] = 3
	})
	api.json(http.MethodPut, rt.path, body, http.StatusOK, "If-Match", tag)
	prior, tag := rt.read()
	profileConflict(t, putOrganization(api, func(o profileJSON) { o["default_message_profile_id"] = builtin["id"]; storm(o)["emoji"] = "✅" }), "profile_impact_required")
	after, next := rt.read()
	if !reflect.DeepEqual(updated, read()) || tag != next || !reflect.DeepEqual(prior, after) {
		t.Fatal("unconfirmed change lost a local customization")
	}
}

func checkForeignProfileWrites(t *testing.T, h *Harness, api patClient, saved profileJSON) {
	t.Helper()
	// Reuse the isolated foreign profile fixture and give that Organization a Team.
	checkForeignDraftParent(t, h, api)
	h.exec(t, `INSERT INTO teams(org_id,public_id,name,slug,created_at,updated_at)
		SELECT id,'TM0000000000BB','Foreign team','foreign-team',created_at,updated_at FROM organizations WHERE public_id='RG0000000000BB'`)
	var missing profileJSON
	for _, id := range []string{"MP0000000000ZZ", "MP0000000000BB"} {
		a := api.do(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": id, "name": "Unknown copy"}))
		var problem profileJSON
		decode(t, a, &problem)
		if a.status != http.StatusNotFound || a.header.Get("ETag") != "" || len(problem) != 5 || problem["detail"] != "No such Message profile." ||
			missing != nil && !reflect.DeepEqual(problem, missing) {
			t.Fatalf("foreign or missing source: %d %s", a.status, a.body)
		}
		missing = problem
		profileFieldError(t, putOrganization(api, func(m profileJSON) { m["default_message_profile_id"] = id }), "/default_message_profile_id")
	}
	for _, team := range []string{"TM0000000000BB", "TM0000000000ZZ"} {
		a := api.do(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": saved["id"], "name": "Unknown team", "owning_team_id": team}))
		profileFieldError(t, a, "/owning_team_id")
		a = api.do(http.MethodPut, profileURL(saved), draftJSON(t, profileJSON{"owning_team_id": team}), "If-Match", saved["etag"].(string))
		profileFieldError(t, a, "/owning_team_id")
	}
	if h.count(t, `SELECT count(*) FROM message_profiles WHERE name IN ('Unknown team','Unknown copy','Stale copy','Forbidden')`) != 0 {
		t.Fatal("bad creation left a profile")
	}
}

// A personal token can narrow its scope. Service account tokens take the
// whole Role. Exercise each through the API and compare the same saved entries.
func checkProfileAudit(t *testing.T, r *Replica, saved profileJSON) {
	t.Helper()
	admin := newAgentSignedIn(t, r)
	token := func(name string, permissions ...string) patClient {
		t.Helper()
		o := admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens", draftJSON(t, profileJSON{"name": name, "permissions": permissions}), http.StatusCreated)
		return patClient{t: t, base: r.App, token: o["value"].(string)}
	}
	auditor := token("audit-only", "audit-log:read")
	const profilePath = "/api/v1/audit-log?resource_type=message_profile"
	const orgPath = "/api/v1/audit-log?action=organization.updated&limit=1"
	read := func(client patClient, path string) []any {
		return client.json(http.MethodGet, path, "", http.StatusOK)["items"].([]any)
	}
	profiles := read(auditor, profilePath)
	if len(profiles) == 0 || len(profileUpdates(auditor, saved)) != 0 {
		t.Fatal("hidden ID matched a filter or audit activity disappeared")
	}
	for _, entry := range profiles {
		item := entry.(profileJSON)
		if item["resource_name"] != nil || item["resource_id"] != nil || len(item["diff"].([]any)) != 0 ||
			len(item["details"].(profileJSON)) != 0 || item["action"] == nil || item["actor"] == nil {
			t.Fatalf("narrow profile audit: %v", item)
		}
	}
	org := read(auditor, orgPath)[0].(profileJSON)["diff"].([]any)
	if len(org) != 1 || org[0].(profileJSON)["pointer"] != "/name" || org[0].(profileJSON)["after"] != "Visible legacy change" {
		t.Fatalf("narrow Organization audit: %v", org)
	}
	viewer := saToken(t, r, "audit-viewer", "viewer")
	if a := viewer.do(http.MethodGet, profilePath, ""); a.status != http.StatusForbidden {
		t.Fatalf("Service account without audit access: %d", a.status)
	}
	for _, client := range []patClient{token("profile-auditor", "audit-log:read", "message-profiles:read"), saToken(t, r, "profile-auditor", "admin")} {
		updates := profileUpdates(client, saved)
		if len(updates) != 2 || updates[0].(profileJSON)["resource_name"] != saved["name"] {
			t.Fatalf("profile audit: %v", updates)
		}
		doc := updates[1].(profileJSON)["diff"].([]any)[0].(profileJSON)
		if doc["pointer"] != "/document" || doc["before"] == nil || !reflect.DeepEqual(doc["after"], saved["document"]) {
			t.Fatalf("missing before/after: %v", doc)
		}
		full := read(client, orgPath)[0].(profileJSON)["diff"].([]any)
		fields := map[string]profileJSON{}
		for _, item := range full {
			d := item.(profileJSON)
			fields[d["pointer"].(string)] = d
		}
		if fields["/default_message_profile_id"]["after"] != saved["id"] || fields["/message_status_styles/storm/emoji"]["before"] != "⛈" ||
			fields["/message_status_styles/storm/emoji"]["after"] != "‼️" || !strings.Contains(draftJSON(t, fields["/message_label_exclusions"]["after"]), "k8s.*") {
			t.Fatalf("combined Organization audit: %v", full)
		}
	}
}

func TestMessageProfileWriteValidation(t *testing.T) {
	h := Start(t, DevProcess)
	api := adminAPI(t, h.Replicas[0].App)
	const alertsID = "MB0000000000AB"
	const multiline = `{{ println "first" }}second`
	document := func() profileJSON {
		return profileJSON{"blocks": []any{
			profileJSON{"id": "MB0000000000AA", "kind": "heading", "settings": profileJSON{}},
			profileJSON{"id": alertsID, "kind": "alerts", "settings": profileJSON{"format": "d", "template": multiline}},
			profileJSON{"id": "MB0000000000AC", "kind": "custom_text", "settings": profileJSON{"text": "valid"}},
		}}
	}
	saved := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Detailed rows", "document": document()}), http.StatusCreated)
	// Simulate a profile from an earlier writer. This invalid document can no
	// longer be created through the API. A copy must still validate its source.
	h.fixtureWrite(t, `INSERT INTO message_profiles(org_id,public_id,name,format_version,document,created_at,updated_at)
		SELECT id,'MP0000000000BB','Earlier document',1,
		'{"blocks":[{"id":"MB0000000000AA","kind":"heading","settings":{}},
		 {"id":"MB0000000000AB","kind":"alerts","settings":{"format":"a","template":"{{ println \"first\" }}second"}}]}',
		 created_at,updated_at FROM organizations`)
	const rows = `SELECT count(*) FROM message_profiles`
	const entries = `SELECT count(*) FROM audit_log WHERE resource_type='message_profile'`
	beforeRows, beforeEntries := h.count(t, rows), h.count(t, entries)
	for _, tc := range []struct {
		path string
		hint bool
		edit func(d, alerts, text profileJSON)
	}{
		{"/document/blocks/1/settings/template", true, func(_, a, _ profileJSON) { a["format"] = "a" }},
		{"/document/blocks/1/settings/template", true, func(_, a, _ profileJSON) { a["format"] = "b" }},
		{"/document/thread/format", true, func(d, _, _ profileJSON) { d["thread"] = profileJSON{"format": "a"} }},
		{"/document/profile_channels/slack/changes/0/settings/format", true, func(d, _, _ profileJSON) {
			d["profile_channels"] = profileJSON{"slack": profileJSON{"changes": []profileJSON{{"id": alertsID, "settings": profileJSON{"format": "a"}}}}}
		}},
		{"/document/profile_channels/bridge/thread/format", true, func(d, _, _ profileJSON) {
			d["profile_channels"] = profileJSON{"bridge": profileJSON{"thread": profileJSON{"format": "a"}}}
		}},
		{"/document/blocks/1/settings/template", false, func(_, a, _ profileJSON) { a["template"] = "A\x00B" }},
		{"/document/blocks/2/settings/text", false, func(_, _, txt profileJSON) { txt["text"] = "A\x00B" }},
		{"/document/ack_timeout_notice", false, func(d, _, _ profileJSON) { d["ack_timeout_notice"] = "A\x00B" }},
	} {
		doc := document()
		_, alerts := profileBlock(t, doc, "alerts")
		_, txt := profileBlock(t, doc, "custom_text")
		tc.edit(doc, alerts["settings"].(profileJSON), txt["settings"].(profileJSON))
		body := draftJSON(t, profileJSON{"name": "Refused", "document": doc})
		for _, a := range []answer{api.do(http.MethodPost, messageProfilesURL, body), api.do(http.MethodPut, profileURL(saved), body, "If-Match", saved["etag"].(string))} {
			profileFieldError(t, a, tc.path)
			if tc.hint && !strings.Contains(string(a.body), "Use D") {
				t.Fatalf("missing D hint: %s", a.body)
			}
		}
	}
	a := api.do(http.MethodPost, messageProfilesURL, `{"source_id":"MP0000000000BB","name":"Invalid copy"}`)
	profileFieldError(t, a, "/document/blocks/1/settings/template")
	if !strings.Contains(string(a.body), "Use D") || h.count(t, rows) != beforeRows || h.count(t, entries) != beforeEntries ||
		!reflect.DeepEqual(saved, readProfile(api, saved)) {
		t.Fatalf("failed copy or validation changed state: %s", a.body)
	}
}
