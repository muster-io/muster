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

func profileRoutePut(rt layoutRoute, client patClient, change func(profileJSON)) answer {
	rt.t.Helper()
	obj, tag := rt.read()
	for _, k := range []string{"etag", "id", "position"} {
		delete(obj, k)
	}
	change(obj)
	return client.do(http.MethodPut, rt.path, draftJSON(rt.t, obj), "If-Match", tag)
}

func savedProfileRoute(rt layoutRoute, change func(profileJSON)) profileJSON {
	rt.t.Helper()
	a := profileRoutePut(rt, rt.api, change)
	if a.status != http.StatusOK {
		rt.t.Fatalf("Route save %d %s", a.status, a.body)
	}
	var got profileJSON
	decode(rt.t, a, &got)
	read, tag := rt.read()
	if tag != a.header.Get("ETag") || !reflect.DeepEqual(got["message_profile"], read["message_profile"]) ||
		!reflect.DeepEqual(got["message_layout"], read["message_layout"]) || !reflect.DeepEqual(got["message_labels"], read["message_labels"]) {
		rt.t.Fatalf("Route response differs from read: %s vs %v", a.body, read)
	}
	return read
}

func checkProfileRouteLegacy(rt layoutRoute, writer patClient) {
	t := rt.t
	t.Helper()
	initial, tag := rt.read()
	selection := initial["message_profile"].(profileJSON)
	if choice, present := selection["profile_id"]; !present || choice != nil || initial["own_message_layout"] != false || initial["own_message_labels"] != false {
		t.Fatalf("inheritance: %v", initial)
	}
	for _, edit := range []func(profileJSON){
		func(profileJSON) {},
		func(m profileJSON) {
			delete(m, "own_message_labels")
			delete(m, "own_message_layout")
			delete(m, "message_profile")
			m["message_labels"] = []string{"ignore"}
			m["message_layout"].(profileJSON)["alerts_listed"] = 2
		},
	} {
		got := savedProfileRoute(rt, edit)
		if got["etag"] != tag || !reflect.DeepEqual(got, initial) {
			t.Fatalf("inheritance changed on read-back: %v", got)
		}
	}
	a := profileRoutePut(rt, writer, func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_labels"], m["message_labels"] = true, []string{}
		m["own_message_layout"] = true
		layout := m["message_layout"].(profileJSON)
		layout["alerts_listed"], layout["show_description"] = 3, false
		layout["order"] = []string{"alerts", "text", "labels", "fields"}
	})
	if a.status != http.StatusOK || a.header.Get("ETag") == tag || strings.Contains(string(a.body), "message_profile") {
		t.Fatalf("routes:write only: %d %s", a.status, a.body)
	}
	saved, own := rt.read()
	if saved["own_message_labels"] != true || len(saved["message_labels"].([]any)) != 0 || saved["own_message_layout"] != true ||
		saved["message_layout"].(profileJSON)["show_description"] != false || rt.stored() != "3" {
		t.Fatalf("lost explicit values %v", saved)
	}
	if again := savedProfileRoute(rt, func(profileJSON) {}); again["etag"] != own || !reflect.DeepEqual(again, saved) {
		t.Fatal("returning the owned layout wrote it again")
	}
	onlyLabels := savedProfileRoute(rt, func(m profileJSON) {
		m["own_message_layout"] = false
		m["message_layout"].(profileJSON)["alerts_listed"] = 99
	})
	if rt.stored() != "null" || onlyLabels["own_message_layout"] != false || onlyLabels["own_message_labels"] != true || len(onlyLabels["message_labels"].([]any)) != 0 ||
		!reflect.DeepEqual(initial["message_layout"], onlyLabels["message_layout"]) {
		t.Fatalf("layout reset: %v", onlyLabels)
	}
	onlyLayout := savedProfileRoute(rt, func(m profileJSON) {
		m["own_message_labels"], m["message_labels"] = false, []string{"invalid value"}
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["alerts_listed"] = 4
	})
	if rt.stored() != "4" || onlyLayout["own_message_labels"] != false || !reflect.DeepEqual(initial["message_labels"], onlyLayout["message_labels"]) {
		t.Fatalf("label reset: %v", onlyLayout)
	}
	inherited := savedProfileRoute(rt, func(m profileJSON) { m["own_message_layout"] = false })
	if !reflect.DeepEqual(initial["message_profile"], inherited["message_profile"]) || !reflect.DeepEqual(initial["message_layout"], inherited["message_layout"]) {
		t.Fatalf("reset retained a local difference: %v", inherited)
	}
	if n := rt.h.count(t, fmt.Sprintf(`SELECT count(*) FROM routes WHERE public_id='%s' AND message_profile_id IS NULL
        AND message_labels IS NULL AND message_layout IS NULL AND message_overrides IS NULL`, rt.id)); n != 1 {
		t.Fatal("reset pinned an inherited value")
	}
}

// TestRouteMessageProfileCompatibility checks both independent flags on regular
// and Default routes and refuses partial mutations against a live Alert Group.
func TestRouteMessageProfileCompatibility(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	api := c.api
	presets := readBuiltinProfiles(t, api)
	detailed := presets["detailed"]
	_, alerts := profileBlock(t, detailed["document"].(profileJSON), "alerts")
	admin := newAgentSignedIn(t, r)
	token := func(name string, permissions ...string) patClient {
		t.Helper()
		value := admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens", draftJSON(t, profileJSON{"name": name, "permissions": permissions}), http.StatusCreated)["value"].(string)
		return patClient{t: t, base: r.App, token: value}
	}
	writer := token("legacy-route-writer", "routes:write")
	readOld := token("legacy-route-reader", "routes:read", "audit-log:read")
	canAssign := token("assign-profile", "routes:write", "message-profiles:read")
	noWrite := token("read-profiles", "message-profiles:read")
	viewer := saToken(t, r, "route-profile-viewer", "viewer")
	create := func(id string) layoutRoute {
		return layoutRoute{t: t, h: h, api: api, id: id, path: "/api/v1/routes/" + id}
	}
	rt := create(c.routeOf("Legacy", "legacy", []string{"alertname", "cluster"}, dests, ""))
	fallback := create(h.text(t, `SELECT public_id FROM routes WHERE is_default AND deleted_at IS NULL`))
	for _, route := range []layoutRoute{rt, fallback} {
		checkProfileRouteLegacy(route, writer)
	}
	choice := func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": detailed["id"]} }
	for _, client := range []patClient{writer, noWrite, viewer} {
		if a := profileRoutePut(rt, client, choice); a.status != http.StatusForbidden || strings.Contains(string(a.body), detailed["id"].(string)) {
			t.Fatalf("partial rights: %d %s", a.status, a.body)
		}
	}
	if a := profileRoutePut(fallback, canAssign, choice); a.status != http.StatusOK || !strings.Contains(string(a.body), detailed["id"].(string)) {
		t.Fatalf("assignment: %d %s", a.status, a.body)
	}
	inherited := savedProfileRoute(fallback, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": nil} })
	if inherited["message_profile"].(profileJSON)["profile_id"] != nil {
		t.Fatal("Default route did not return to inheritance")
	}

	group := c.fire("legacy", "ProfileGroup", map[string]string{"summary": "Stable"}, map[string]string{"category": "legacy", "severity": "warning", "cluster": "west"})
	c.root(c.number(group))
	c.settled()
	preview := &layoutPreview{compact: c, h: h}
	snapshot := func() []int64 {
		return []int64{int64(preview.sends()), h.count(t, "SELECT count(*) FROM deliveries"), h.count(t, "SELECT coalesce(sum(desired_version),0) FROM deliveries"),
			h.count(t, "SELECT count(*) FROM open_group_updates")}
	}
	before := snapshot()
	edit := func(n int) profileJSON {
		return profileJSON{"changes": []profileJSON{{"id": alerts["id"], "settings": profileJSON{"limit": n}}}}
	}
	channels := []string{"mattermost", "slack", "telegram", "bridge"}
	allChannels := func(layer profileJSON) profileJSON {
		out := profileJSON{}
		for _, ch := range channels {
			out[ch] = layer
		}
		return out
	}
	saved := savedProfileRoute(rt, func(m profileJSON) {
		m["message_profile"] = profileJSON{"profile_id": detailed["id"], "route_override": edit(12), "route_channels": allChannels(edit(7))}
	})
	if saved["message_layout"].(profileJSON)["alerts_listed"] != float64(12) || saved["own_message_layout"] != false || saved["message_profile"].(profileJSON)["profile_id"] != detailed["id"] {
		t.Fatalf("new Route projection: %v", saved)
	}
	tag := saved["etag"]
	if got := savedProfileRoute(rt, func(profileJSON) {}); got["etag"] != tag {
		t.Fatal("an extended profile cannot round-trip")
	}
	for _, path := range []string{rt.path, "/api/v1/routes", "/api/v1/audit-log?action=route.updated&resource_id=" + rt.id} {
		a := readOld.do(http.MethodGet, path, "")
		if a.status != http.StatusOK || strings.Contains(string(a.body), detailed["id"].(string)) || strings.Contains(string(a.body), alerts["id"].(string)) ||
			strings.Contains(string(a.body), "message_profile") {
			t.Fatalf("old token received the document: %d %s", a.status, a.body)
		}
	}
	auditSQL := fmt.Sprintf(`SELECT count(*) FROM audit_log WHERE action='route.updated' AND resource_public_id='%s'`, rt.id)
	audits := h.count(t, auditSQL)
	if h.count(t, auditSQL+` AND diff::text LIKE '%/message_profile%'`) == 0 {
		t.Fatal("missing complete assignment audit")
	}
	for _, tc := range []struct {
		pointer, code string
		change        func(profileJSON)
	}{
		{"/message_layout/show_labels", "ambiguous_message_profile_field", func(m profileJSON) {
			m["own_message_layout"] = true
			m["message_layout"].(profileJSON)["show_labels"] = false
			m["message_layout"].(profileJSON)["alerts_listed"] = 3
		}},
		{"/message_labels", "ambiguous_message_profile_field", func(m profileJSON) { m["own_message_labels"], m["message_labels"] = true, []string{"cluster"} }},
		{"/message_layout/alerts_listed", "invalid_format", func(m profileJSON) {
			m["message_profile"].(profileJSON)["route_override"] = edit(8)
			m["own_message_layout"] = true
			m["message_layout"].(profileJSON)["alerts_listed"] = 3
		}},
		{"/message_layout/alerts_listed", "invalid_format", func(m profileJSON) {
			m["message_profile"].(profileJSON)["route_channels"].(profileJSON)["bridge"] = edit(11)
			m["own_message_layout"] = true
			m["message_layout"].(profileJSON)["alerts_listed"] = 3
		}},
		{"/message_profile/route_override/changes/0/settings/template", "unknown_function", func(m profileJSON) {
			template := func(src string) profileJSON {
				return profileJSON{"changes": []profileJSON{{"id": alerts["id"], "settings": profileJSON{"template": src}}}}
			}
			selection := m["message_profile"].(profileJSON)
			selection["route_override"] = template("{{ env }}")
			selection["route_channels"] = allChannels(template("{{ .Labels.pod }}"))
		}},
		{"/message_profile/route_channels/bridge/changes/0/settings/limit", "out_of_range", func(m profileJSON) {
			m["message_profile"].(profileJSON)["route_channels"] = profileJSON{"bridge": edit(21)}
		}},
	} {
		a := profileRoutePut(rt, api, func(m profileJSON) { m["name"] = "Must roll back"; tc.change(m) })
		profileFieldError(t, a, tc.pointer)
		if _, code := firstError(t, a); code != tc.code || code == "ambiguous_message_profile_field" && !strings.Contains(string(a.body), "block ID") {
			t.Fatalf("wrong code or missing remedy: %s", a.body)
		}
	}
	a := profileRoutePut(rt, api, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": nil} })
	profileConflict(t, a, "profile_impact_required")
	if a := api.do(http.MethodPut, rt.path, rt.body(choice), "If-Match", `"1"`); a.status != http.StatusPreconditionFailed {
		t.Fatalf("stale write: %d %s", a.status, a.body)
	}
	if got, current := rt.read(); current != tag || !reflect.DeepEqual(saved, got) || h.count(t, auditSQL) != audits || !slices.Equal(snapshot(), before) {
		t.Fatalf("failed save or profile-only edit had effects: %v", got)
	}

	// Two Labels occurrences do not make the independent Alerts limit ambiguous.
	a = profileRoutePut(rt, writer, func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["alerts_listed"] = 3
	})
	if a.status != http.StatusOK || strings.Contains(string(a.body), "message_profile") {
		t.Fatalf("compatible update: %d %s", a.status, a.body)
	}
	now, _ := rt.read()
	selected := now["message_profile"].(profileJSON)
	layers := []profileJSON{selected["route_override"].(profileJSON)}
	for _, ch := range channels {
		layers = append(layers, selected["route_channels"].(profileJSON)[ch].(profileJSON))
	}
	for _, layer := range layers {
		change := layer["changes"].([]any)[0].(profileJSON)
		if change["id"] != alerts["id"] || change["settings"].(profileJSON)["limit"] != float64(3) {
			t.Fatalf("old edit missed a channel: %v", layer)
		}
	}
}

// TestRouteMessageProfileReferences exercises POST and PUT using a real
// Team profile, a foreign Organization and a change of the inherited choice.
func TestRouteMessageProfileReferences(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	api := adminAPI(t, r.App)
	presets := readBuiltinProfiles(t, api)
	compact, detailed := presets["compact"], presets["detailed"]
	team := api.json(http.MethodPost, "/api/v1/teams", `{"name":"Profile owner","slug":"profile-owner","own_working_hours":false}`, http.StatusCreated)["id"]
	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{
		"source_id": compact["id"], "name": "For one Team", "owning_team_id": team,
	}), http.StatusCreated)
	_, labels := profileBlock(t, p["document"].(profileJSON), "labels")
	choice := profileJSON{"profile_id": p["id"], "route_override": profileJSON{
		"changes": []profileJSON{{"id": labels["id"], "settings": profileJSON{"labels": []string{"zone"}, "enabled": false}}},
	}}
	defaultID := h.text(t, `SELECT public_id FROM routes WHERE is_default AND deleted_at IS NULL`)
	fallback := layoutRoute{t: t, h: h, api: api, id: defaultID, path: "/api/v1/routes/" + defaultID}
	initial, tag := fallback.read()
	create := func(owner any, selection profileJSON) answer {
		return api.do(http.MethodPost, "/api/v1/routes", draftJSON(t, profileJSON{"name": "Owned presentation", "owning_team_id": owner,
			"matchers": []profileJSON{{"label": "team", "op": "=", "value": "profile-owner"}}, "group_key": []string{"alertname"},
			"policy": initial["policy"], "message_profile": selection}))
	}
	profileFieldError(t, create(nil, choice), "/message_profile/profile_id")
	checkForeignDraftParent(t, h, api)
	var first profileJSON
	for _, id := range []string{"MP0000000000BB", "MP0000000000ZZ"} {
		a := create(team, profileJSON{"profile_id": id})
		profileFieldError(t, a, "/message_profile/profile_id")
		var problem profileJSON
		decode(t, a, &problem)
		if strings.Contains(string(a.body), "Foreign profile") || first != nil && !reflect.DeepEqual(problem, first) {
			t.Fatalf("foreign reference: %d %s", a.status, a.body)
		}
		first = problem
	}
	if h.count(t, `SELECT count(*) FROM routes WHERE name='Owned presentation'`) != 0 {
		t.Fatal("a refused create left a Route")
	}
	a := create(team, choice)
	if a.status != http.StatusCreated {
		t.Fatalf("create with selection: %d %s", a.status, a.body)
	}
	var obj profileJSON
	decode(t, a, &obj)
	id := obj["id"].(string)
	rt := layoutRoute{t: t, h: h, api: api, id: id, path: "/api/v1/routes/" + id}
	if obj["message_profile"].(profileJSON)["profile_id"] != p["id"] || obj["own_message_labels"] != false || obj["own_message_layout"] != false ||
		!reflect.DeepEqual(obj["message_labels"], []any{"zone"}) || obj["message_layout"].(profileJSON)["show_labels"] != false {
		t.Fatalf("wrong projected labels: %s", a.body)
	}
	profileConflict(t, profileRoutePut(rt, api, func(m profileJSON) { m["owning_team_id"] = nil }), "profile_impact_required")
	profileConflict(t, profileRoutePut(rt, api, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": nil} }), "profile_impact_required")
	if a := putOrganization(api, func(m profileJSON) { m["default_message_profile_id"] = detailed["id"] }); a.status != http.StatusOK {
		t.Fatalf("explicit choice blocked default change: %d %s", a.status, a.body)
	}
	now, current := fallback.read()
	if current != tag || now["message_layout"].(profileJSON)["alerts_listed"] != float64(10) || now["message_profile"].(profileJSON)["profile_id"] != nil {
		t.Fatalf("inherited choice: %v", now)
	}
	saved, version := rt.read()
	if version != obj["etag"] || !reflect.DeepEqual(saved["message_profile"], obj["message_profile"]) || !reflect.DeepEqual(saved["message_labels"], obj["message_labels"]) {
		t.Fatal("default change or refusal touched an explicitly assigned Route")
	}
	// Retain the assignment when only the channel layer is supplied.
	after := savedProfileRoute(rt, func(m profileJSON) {
		m["message_profile"] = profileJSON{"route_channels": profileJSON{"slack": profileJSON{"thread": profileJSON{"limit": 6}}}}
	})
	result := after["message_profile"].(profileJSON)
	if draftJSON(t, result["route_override"]) != draftJSON(t, choice["route_override"]) || result["profile_id"] != p["id"] || result["route_channels"] == nil {
		t.Fatalf("sparse write: %v", result)
	}
}

// TestRouteMessageProfileProjection checks what the four previews resolve,
// including a channel that pinned only blocks outside the old layout.
func TestRouteMessageProfileProjection(t *testing.T) {
	h := Start(t, DevProcess)
	api := adminAPI(t, h.Replicas[0].App)
	compact := readBuiltinProfiles(t, api)["compact"]
	doc := compact["document"].(profileJSON)
	_, notes := profileBlock(t, doc, "annotations")
	_, links := profileBlock(t, doc, "links")
	id := h.text(t, `SELECT public_id FROM routes WHERE is_default AND deleted_at IS NULL`)
	rt := layoutRoute{t: t, h: h, api: api, id: id, path: "/api/v1/routes/" + id}
	initial, _ := rt.read()
	pinned := savedProfileRoute(rt, func(m profileJSON) {
		m["message_profile"] = profileJSON{"route_channels": profileJSON{
			"telegram": profileJSON{"order": []any{notes["id"], links["id"]}},
		}}
	})
	ordered := savedProfileRoute(rt, func(m profileJSON) {
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["order"] = []string{"alerts", "labels", "text", "fields"}
	})
	if !reflect.DeepEqual(ordered["message_layout"].(profileJSON)["order"], []any{"alerts", "labels", "text", "fields"}) {
		t.Fatalf("wrong common order: %v", ordered)
	}
	selection := ordered["message_profile"].(profileJSON)
	for _, ch := range []string{"mattermost", "slack", "telegram", "bridge"} {
		out := api.json(http.MethodPost, profilePreviews, draftJSON(t, profileJSON{
			"channel": ch, "profile_id": compact["id"], "route_override": selection["route_override"], "route_channels": selection["route_channels"],
		}), http.StatusOK)
		var seen, extra []string
		kinds := strs(out["blocks"], "kind")
		for i, kind := range kinds {
			switch kind {
			case "summary":
				if i+1 >= len(kinds) || kinds[i+1] != "description" {
					t.Fatalf("%s split text: %v", ch, kinds)
				}
				seen = append(seen, kind)
			case "description", "information", "alerts", "labels":
				seen = append(seen, kind)
			case "links", "annotations":
				extra = append(extra, kind)
			}
		}
		if !slices.Equal(seen, []string{"alerts", "labels", "summary", "description", "information"}) ||
			!slices.Equal(extra, []string{"annotations", "links"}) {
			t.Fatalf("%s: %v", ch, kinds)
		}
	}
	if got := savedProfileRoute(rt, func(profileJSON) {}); !reflect.DeepEqual(got, ordered) {
		t.Fatal("round-trip changed the order")
	}
	extras := savedProfileRoute(rt, func(m profileJSON) {
		m["own_message_layout"] = false
		m["message_profile"].(profileJSON)["route_override"] = profileJSON{}
	})
	if !reflect.DeepEqual(extras["message_profile"], pinned["message_profile"]) ||
		!reflect.DeepEqual(extras["message_layout"], initial["message_layout"]) {
		t.Fatalf("reset changed extra pins: %v", extras)
	}
	savedProfileRoute(rt, func(m profileJSON) {
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["order"] = []string{"alerts", "labels", "text", "fields"}
	})
	cleared := savedProfileRoute(rt, func(m profileJSON) {
		m["own_message_layout"] = false
		m["message_profile"] = profileJSON{"route_override": profileJSON{}, "route_channels": profileJSON{}}
	})
	if cleared["own_message_layout"] != false || !reflect.DeepEqual(cleared["message_profile"], initial["message_profile"]) || rt.stored() != "null" {
		t.Fatalf("joint reset retained differences: %v", cleared)
	}

	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": compact["id"], "name": "Summary inheritance"}), http.StatusCreated)
	parent := p["document"].(profileJSON)
	_, summary := profileBlock(t, parent, "summary")
	settings := summary["settings"].(profileJSON)
	update := func() {
		t.Helper()
		p = api.json(http.MethodPut, profileURL(p), draftJSON(t, profileJSON{"document": parent}), http.StatusOK, "If-Match", p["etag"].(string))
	}
	settings["enabled"] = false
	update()
	savedProfileRoute(rt, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": p["id"]} })
	saved := savedProfileRoute(rt, func(m profileJSON) {
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["alerts_listed"] = 3
	})
	if saved["message_layout"].(profileJSON)["show_summary"] != false {
		t.Fatal("ignored the disabled Summary")
	}
	auditSQL := fmt.Sprintf(`SELECT count(*) FROM audit_log WHERE action='route.updated' AND resource_public_id='%s'`, rt.id)
	audits := h.count(t, auditSQL)
	const queue = `SELECT count(*) FROM open_group_updates`
	pending := h.count(t, queue)
	delete(settings, "enabled")
	update()
	inherited, tag := rt.read()
	layout := inherited["message_layout"].(profileJSON)
	if tag != saved["etag"] || layout["show_summary"] != true || layout["alerts_listed"] != float64(3) {
		t.Fatalf("stale projection %v", inherited)
	}
	if got := savedProfileRoute(rt, func(profileJSON) {}); !reflect.DeepEqual(got, inherited) || h.count(t, auditSQL) != audits || h.count(t, queue) != pending {
		t.Fatal("a parent edit or unchanged GET wrote the Route or enqueued work")
	}
	explicit := savedProfileRoute(rt, func(m profileJSON) { m["message_layout"].(profileJSON)["show_summary"] = false })
	if explicit["etag"] == tag || explicit["message_layout"].(profileJSON)["show_summary"] != false || h.count(t, auditSQL) != audits+1 {
		t.Fatal("lost explicit false")
	}
	settings["enabled"] = true
	update()
	if now, current := rt.read(); current != explicit["etag"] || now["message_layout"].(profileJSON)["show_summary"] != false {
		t.Fatalf("explicit false did not survive the next parent edit: %v", now)
	}
}

// TestRouteMessageProfileOrderReset compares the raw Route differences and
// all four previews before and after an old client's layout edit and reset.
func TestRouteMessageProfileOrderReset(t *testing.T) {
	h := Start(t, DevProcess)
	api := adminAPI(t, h.Replicas[0].App)
	compact := readBuiltinProfiles(t, api)["compact"]
	doc := compact["document"].(profileJSON)
	_, notes := profileBlock(t, doc, "annotations")
	_, links := profileBlock(t, doc, "links")
	_, alerts := profileBlock(t, doc, "alerts")
	id := h.text(t, `SELECT public_id FROM routes WHERE is_default AND deleted_at IS NULL`)
	rt := layoutRoute{t: t, h: h, api: api, id: id, path: "/api/v1/routes/" + id}
	raw := fmt.Sprintf(`SELECT message_overrides::text FROM routes WHERE public_id='%s'`, id)
	previews := func(route profileJSON) map[string][]string {
		t.Helper()
		selection := route["message_profile"].(profileJSON)
		result := map[string][]string{}
		for _, ch := range []string{"mattermost", "slack", "telegram", "bridge"} {
			draft := profileJSON{"profile_id": compact["id"], "channel": ch, "route_override": selection["route_override"]}
			if overrides, ok := selection["route_channels"]; ok {
				draft["route_channels"] = overrides
			}
			out := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
			result[ch] = strs(out["blocks"], "kind")
		}
		return result
	}
	for _, tc := range []struct {
		name  string
		input profileJSON
		want  []string
	}{
		{"opposite move", profileJSON{"order": []any{notes["id"], links["id"]}, "changes": []profileJSON{{"id": notes["id"], "after": links["id"]}}},
			[]string{"alerts", "links", "annotations", "labels", "summary", "description", "information"}},
		{"Links after Alerts", profileJSON{"changes": []profileJSON{{"id": links["id"], "after": alerts["id"]}}},
			[]string{"annotations", "alerts", "links", "labels", "summary", "description", "information"}},
	} {
		start := savedProfileRoute(rt, func(m profileJSON) { m["message_profile"] = profileJSON{"route_override": tc.input} })
		before := h.text(t, raw)
		original := previews(start)
		ordered := savedProfileRoute(rt, func(m profileJSON) {
			delete(m, "message_profile")
			m["own_message_layout"] = true
			m["message_layout"].(profileJSON)["order"] = []string{"alerts", "labels", "text", "fields"}
		})
		common := ordered["message_profile"].(profileJSON)["route_override"].(profileJSON)
		if draftJSON(t, common["changes"]) != draftJSON(t, tc.input["changes"]) {
			t.Fatalf("%s lost a move: %v", tc.name, common)
		}
		for ch, kinds := range previews(ordered) {
			if len(kinds) < len(tc.want)+1 || !slices.Equal(kinds[1:len(tc.want)+1], tc.want) {
				t.Fatalf("%s %s: %v", tc.name, ch, kinds)
			}
		}
		if again := savedProfileRoute(rt, func(profileJSON) {}); !reflect.DeepEqual(again, ordered) {
			t.Fatalf("%s changed on read-back", tc.name)
		}
		cleared := savedProfileRoute(rt, func(m profileJSON) {
			delete(m, "message_profile")
			m["own_message_layout"] = false
		})
		if cleared["own_message_layout"] != false || !reflect.DeepEqual(cleared["message_profile"], start["message_profile"]) ||
			!reflect.DeepEqual(cleared["message_layout"], start["message_layout"]) || h.text(t, raw) != before || !reflect.DeepEqual(previews(cleared), original) {
			t.Fatalf("%s reset changed the Route presentation: %v", tc.name, cleared)
		}
	}
}

// TestRouteMessageProfileResetDependencies keeps a parent block used only
// by the positions a legacy layout reset would restore.
func TestRouteMessageProfileResetDependencies(t *testing.T) {
	h := Start(t, DevProcess)
	c, dests := newCompact(t, h, h.Replicas[0])
	api := c.api
	compact := readBuiltinProfiles(t, api)["compact"]
	preview := &layoutPreview{compact: c, h: h}
	for _, layer := range []string{"common", "telegram"} {
		p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Saved " + layer, "source_id": compact["id"]}), http.StatusCreated)
		doc := p["document"].(profileJSON)
		index, notes := profileBlock(t, doc, "annotations")
		_, info := profileBlock(t, doc, "information")
		move := profileJSON{"changes": []profileJSON{{"id": info["id"], "after": notes["id"]}}}
		selection := profileJSON{"profile_id": p["id"]}
		if layer == "common" {
			selection["route_override"] = move
		} else {
			selection["route_channels"] = profileJSON{layer: move}
		}
		category := "saved" + layer
		id := c.routeOf("Saved anchor "+layer, category, []string{"alertname"}, dests, "")
		rt := layoutRoute{t: t, h: h, api: api, id: id, path: "/api/v1/routes/" + id}
		savedProfileRoute(rt, func(m profileJSON) { m["message_profile"] = selection })
		saved := savedProfileRoute(rt, func(m profileJSON) {
			delete(m, "message_profile")
			m["own_message_layout"] = true
			m["message_layout"].(profileJSON)["order"] = []string{"fields", "text", "labels", "alerts"}
		})
		raw := fmt.Sprintf(`SELECT message_overrides::text FROM routes WHERE public_id='%s'`, id)
		positions := h.text(t, raw)
		anchor := notes["id"].(string)
		if strings.Contains(draftJSON(t, saved["message_profile"]), anchor) || !strings.Contains(positions, anchor) || !strings.Contains(positions, "legacy_positions") {
			t.Fatalf("%s anchor must exist only in the saved layer: %s", layer, positions)
		}
		group := c.fire(category, "SavedAnchor"+layer, map[string]string{"summary": "stable"}, map[string]string{"category": category, "severity": "warning"})
		c.root(c.number(group))
		c.settled()
		// A first delivery can change the health of a Destination in GET.
		beforeRoute, routeTag := rt.read()
		snapshot := func() []int64 {
			return []int64{int64(preview.sends()), h.count(t, "SELECT count(*) FROM deliveries"),
				h.count(t, "SELECT coalesce(sum(desired_version),0) FROM deliveries"), h.count(t, "SELECT count(*) FROM open_group_updates"),
				h.count(t, fmt.Sprintf(`SELECT count(*) FROM audit_log WHERE resource_public_id IN ('%s','%s')`, id, p["id"]))}
		}
		before := snapshot()
		blocks := slices.Delete(slices.Clone(doc["blocks"].([]any)), index, index+1)
		body := draftJSON(t, profileJSON{"name": "Must roll back", "document": profileJSON{"blocks": blocks}})
		profileConflict(t, api.do(http.MethodPut, profileURL(p), body, "If-Match", p["etag"].(string)), "profile_impact_required")
		if now := readProfile(api, p); !reflect.DeepEqual(now, p) {
			t.Fatalf("%s changed parent or revisions: %v", layer, now)
		}
		if now, tag := rt.read(); tag != routeTag || !reflect.DeepEqual(now, beforeRoute) || h.text(t, raw) != positions || !slices.Equal(snapshot(), before) {
			t.Fatalf("%s refused deletion changed the Route, audit or delivery state: %v", layer, now)
		}
	}
}
