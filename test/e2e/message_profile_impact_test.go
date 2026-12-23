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

const impactURL = "/api/v1/message-profile-changes"

func analyzeImpact(api patClient, change profileJSON) profileJSON {
	api.t.Helper()
	p := api.json(http.MethodPost, impactURL+"/preview", draftJSON(api.t, change), http.StatusOK)
	if p["applied"] != false || p["etag"] == "" || (p["complete"] == true) != (p["confirmation"] != nil) {
		api.t.Fatal("invalid preview status or confirmation")
	}
	return p
}

func confirmImpact(api patClient, change, p profileJSON) answer {
	api.t.Helper()
	body := profileJSON{"change": change}
	if token := p["confirmation"]; token != nil {
		body["confirmation"] = token
	}
	return api.do(http.MethodPost, impactURL, draftJSON(api.t, body), "If-Match", p["etag"].(string))
}

func applyImpact(api patClient, change, p profileJSON) {
	api.t.Helper()
	a := confirmImpact(api, change, p)
	if a.status != http.StatusOK {
		api.t.Fatalf("apply %d %s", a.status, a.body)
	}
	var result profileJSON
	decode(api.t, a, &result)
	if result["confirmation"] != nil || result["applied"] != true || !reflect.DeepEqual(result["routes"], p["routes"]) ||
		!reflect.DeepEqual(result["profiles"], p["profiles"]) {
		api.t.Fatal("applied plan differs from preview")
	}
}

func impactEffect(t *testing.T, p profileJSON, id, effect string) profileJSON {
	t.Helper()
	for _, raw := range p["routes"].([]any) {
		r := raw.(profileJSON)
		if r["id"] == id {
			if r["effect"] != effect || r["etag"] == "" {
				t.Fatalf("expected %s: %v", effect, r)
			}
			return r
		}
	}
	t.Fatalf("missing affected Route %s", id)
	return nil
}

// Compare changes and successful audits together. Token use and the Request
// log are independent of the configuration transaction.
func impactSnapshot(t *testing.T, h *Harness) string {
	t.Helper()
	return h.text(t, `SELECT jsonb_build_array(
       (SELECT jsonb_agg(jsonb_build_array(id,version,default_message_profile_id,managed_by) ORDER BY id) FROM organizations),
       (SELECT jsonb_agg(jsonb_build_array(id,version,content_revision,owning_team_id,managed_by,document) ORDER BY id) FROM message_profiles),
       (SELECT jsonb_agg(jsonb_build_array(id,version,message_profile_id,owning_team_id,managed_by,message_labels,
            message_layout,message_overrides,template_root_message) ORDER BY id) FROM routes),
       (SELECT count(*) FROM audit_log WHERE resource_type IN ('route','message_profile','organization','team')),
       (SELECT count(*) FROM deliveries),(SELECT sum(desired_version) FROM deliveries),
       (SELECT count(*) FROM open_group_updates))::text`)
}

func impactRoute(t *testing.T, h *Harness, api patClient, id string) layoutRoute {
	return layoutRoute{t: t, h: h, api: api, id: id, path: "/api/v1/routes/" + id}
}

// TestMessageProfileImpactDefault runs the two choices on the same live system,
// with a real Alert Group and a user of the earlier Route representation.
func TestMessageProfileImpactDefault(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, dests := newCompact(t, h, r)
	api := c.api
	presets := readBuiltinProfiles(t, api)
	a, b := presets["compact"]["id"], presets["detailed"]["id"]
	route := func(name string) layoutRoute {
		return impactRoute(t, h, api, c.routeOf(name, name, []string{"alertname"}, dests, ""))
	}
	clean, pin, reset, explicit := route("clean"), route("pin"), route("reset"), route("explicit")
	for _, rt := range []layoutRoute{pin, reset} {
		savedProfileRoute(rt, func(m profileJSON) {
			delete(m, "message_profile")
			m["managed_by"] = "iac"
			m["own_message_labels"], m["message_labels"] = true, []string{}
			m["own_message_layout"] = true
			m["message_layout"].(profileJSON)["alerts_listed"] = 3
		})
	}
	savedProfileRoute(explicit, func(m profileJSON) { m["message_profile"] = profileJSON{"profile_id": a} })
	group := c.fire("pin", "ProfileImpact", map[string]string{"summary": "stable"}, map[string]string{"category": "pin", "severity": "warning"})
	c.root(c.number(group))
	c.settled()
	previews := &layoutPreview{compact: c, h: h}
	sends := previews.sends()
	_, cleanTag := clean.read()
	oldPin, pinTag := pin.read()
	_, resetTag := reset.read()
	_, explicitTag := explicit.read()
	change := profileJSON{"action": "change_default", "default_profile_id": b}
	profileConflict(t, putOrganization(api, func(m profileJSON) { m["default_message_profile_id"] = b }), "profile_impact_required")
	before := impactSnapshot(t, h)
	cancelled := analyzeImpact(api, change)
	impactEffect(t, cancelled, reset.id, "pin")
	change["reset_route_ids"] = []string{reset.id}
	p := analyzeImpact(api, change)
	if p["default_profile_id"] != a || p["new_default_profile_id"] != b || p["complete"] != true {
		t.Fatal("wrong default")
	}
	impactEffect(t, p, clean.id, "follow")
	impactEffect(t, p, explicit.id, "unchanged")
	impactEffect(t, p, pin.id, "pin")
	loss := impactEffect(t, p, reset.id, "reset")
	if !reflect.DeepEqual(loss["before"].(profileJSON)["message_labels"], []any{}) || loss["after"].(profileJSON)["route_override"] != nil ||
		len(loss["lost_block_ids"].([]any)) == 0 {
		t.Fatalf("missing losses %v", loss)
	}
	body := draftJSON(t, profileJSON{"change": change, "confirmation": p["confirmation"]})
	if api.do(http.MethodPost, impactURL, body).status != 428 || api.do(http.MethodPost, impactURL, body, "If-Match", `"999999"`).status != 412 {
		t.Fatal("missing or stale target ETag accepted")
	}
	for _, proof := range []profileJSON{cancelled, {"etag": p["etag"]}, {"etag": p["etag"], "confirmation": "tampered"}} {
		profileConflict(t, confirmImpact(api, change, proof), "profile_impact_required")
	}
	if before != impactSnapshot(t, h) || sends != previews.sends() {
		t.Fatal("cancellation or stale analysis left effects")
	}
	other := api
	if len(h.Replicas) > 1 {
		other.base = h.Replicas[1].App
	}
	applyImpact(other, change, p)
	check := func(rt layoutRoute, old string, choice any, limit float64, changed bool) profileJSON {
		t.Helper()
		m, tag := rt.read()
		if (old != tag) != changed || m["message_profile"].(profileJSON)["profile_id"] != choice || m["message_layout"].(profileJSON)["alerts_listed"] != limit {
			t.Fatalf("unexpected Route %s choice or revision: %v", rt.id, m)
		}
		return m
	}
	check(clean, cleanTag, nil, 10, false)
	check(explicit, explicitTag, a, 5, false)
	pinned := check(pin, pinTag, a, 3, true)
	cleared := check(reset, resetTag, nil, 10, true)
	if !reflect.DeepEqual(oldPin["message_layout"], pinned["message_layout"]) || !reflect.DeepEqual(pinned["message_labels"], []any{}) ||
		pinned["managed_by"] != "iac" || cleared["managed_by"] != "iac" || cleared["own_message_labels"] != false || cleared["own_message_layout"] != false ||
		sends != previews.sends() {
		t.Fatal("unexpected losses, management marks or deliveries")
	}
	if h.count(t, fmt.Sprintf(`SELECT count(*) FROM audit_log WHERE action='route.updated' AND resource_public_id IN ('%s','%s')
        AND diff::text LIKE '%%/message_profile%%'`, pin.id, reset.id)) < 2 {
		t.Fatal("missing Route audit entries")
	}
	noop := profileJSON{"action": "assign_route", "route_id": pin.id, "profile_id": a}
	snapshot := impactSnapshot(t, h)
	applyImpact(api, noop, analyzeImpact(api, noop))
	if impactSnapshot(t, h) != snapshot {
		t.Fatal("choosing the same parent again lost local differences")
	}
}

// TestMessageProfileImpactOwnership checks profile, Team and Route changes
// through the public operations, with a stale transfer and a revoked Role.
func TestMessageProfileImpactOwnership(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	api := adminAPI(t, r.App)
	presets := readBuiltinProfiles(t, api)
	base := presets["compact"]["id"]
	team := api.json(http.MethodPost, "/api/v1/teams", `{"name":"Profile Team","slug":"profile-team","own_working_hours":false}`, http.StatusCreated)
	teamID := team["id"].(string)
	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": base, "name": "Shared", "managed_by": "iac"}), http.StatusCreated)
	profile := p["id"]
	_, labels := profileBlock(t, p["document"].(profileJSON), "labels")
	clean := profileJSON{"profile_id": profile}
	selection := profileJSON{"profile_id": profile, "route_override": profileJSON{
		"changes": []profileJSON{{"id": labels["id"], "settings": profileJSON{"labels": []string{"private_zone"}, "enabled": false}}},
	}}
	fallback := impactRoute(t, h, api, h.text(t, "SELECT public_id FROM routes WHERE is_default"))
	original, _ := fallback.read()
	create := func(name string, owner any, choice profileJSON) layoutRoute {
		t.Helper()
		row := api.json(http.MethodPost, "/api/v1/routes", draftJSON(t, profileJSON{"name": name, "owning_team_id": owner,
			"matchers": []profileJSON{{"label": "team", "op": "=", "value": "profile-team"}}, "group_key": []string{"alertname"},
			"policy": original["policy"], "message_profile": choice}), http.StatusCreated)
		return impactRoute(t, h, api, row["id"].(string))
	}
	remove := profileJSON{"action": "delete_profile", "profile_id": profile}
	unused := analyzeImpact(api, remove)
	kept := create("Keep", teamID, selection)
	profileConflict(t, confirmImpact(api, remove, unused), "profile_impact_required")
	lost := create("Replace", nil, selection)
	if a := putOrganization(api, func(m profileJSON) { m["default_message_profile_id"] = profile }); a.status != http.StatusOK {
		t.Fatalf("initial default %d %s", a.status, a.body)
	}
	transfer := profileJSON{"action": "transfer_profile", "profile_id": profile, "owning_team_id": teamID}
	incomplete := analyzeImpact(api, transfer)
	if incomplete["complete"] != false || incomplete["default_required"] != true || incomplete["confirmation"] != nil {
		t.Fatal("transfer permitted without a replacement default")
	}
	impactEffect(t, incomplete, lost.id, "needs_replacement")
	transfer["default_profile_id"] = base
	transfer["replacements"] = []profileJSON{{"route_id": lost.id, "profile_id": nil}}
	admin := newAgentSignedIn(t, r)
	pat := func(name string, permissions []string) patClient {
		t.Helper()
		row := admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens", draftJSON(t, profileJSON{"name": name, "permissions": permissions}), http.StatusCreated)
		return patClient{t: t, base: r.App, token: row["value"].(string)}
	}
	permissions := []string{"message-profiles:read", "message-profiles:write", "organization:write", "routes:read", "routes:write"}
	proof := analyzeImpact(api, transfer)
	for i, missing := range permissions {
		client := pat(fmt.Sprintf("partial-%d", i), slices.Delete(slices.Clone(permissions), i, i+1))
		for _, resp := range []answer{client.do(http.MethodPost, impactURL+"/preview", draftJSON(t, transfer)), confirmImpact(client, transfer, proof)} {
			if resp.status != http.StatusForbidden || strings.Contains(string(resp.body), "private_zone") || strings.Contains(string(resp.body), lost.id) {
				t.Fatalf("missing %s: %d %s", missing, resp.status, resp.body)
			}
		}
	}
	// A preview that discovers dependents itself must also enforce routes:read.
	onlyProfiles := pat("profile-rights", permissions[:3])
	if resp := onlyProfiles.do(http.MethodPost, impactURL+"/preview", draftJSON(t, remove)); resp.status != http.StatusForbidden || strings.Contains(string(resp.body), "private_zone") {
		t.Fatal("Route data visible through profile permissions")
	}
	combined := pat("combined", permissions)
	profileConflict(t, confirmImpact(combined, transfer, proof), "profile_impact_required")
	sa := saToken(t, r, "transfer-agent", "admin")
	saProof := analyzeImpact(sa, transfer)
	h.exec(t, `UPDATE service_accounts SET role='viewer',version=version+1 WHERE name='transfer-agent'`)
	snapshot := impactSnapshot(t, h)
	if a := confirmImpact(sa, transfer, saProof); a.status != http.StatusForbidden || impactSnapshot(t, h) != snapshot {
		t.Fatalf("revoked rights: %d %s", a.status, a.body)
	}
	third := create("Added later", teamID, clean)
	stale := func(plan profileJSON) {
		t.Helper()
		before := impactSnapshot(t, h)
		profileConflict(t, confirmImpact(api, transfer, plan), "profile_impact_required")
		if before != impactSnapshot(t, h) {
			t.Fatal("stale transfer wrote changes")
		}
	}
	stale(proof)
	proof = analyzeImpact(api, transfer)
	savedProfileRoute(third, func(m profileJSON) { m["owning_team_id"] = nil })
	stale(proof)
	transfer["replacements"] = []profileJSON{{"route_id": lost.id, "profile_id": nil}, {"route_id": third.id, "profile_id": base}}
	proof = analyzeImpact(api, transfer)
	savedProfileRoute(lost, func(m profileJSON) { m["description"] = "updated after preview" })
	stale(proof)
	keptBefore, keptTag := kept.read()
	proof = analyzeImpact(combined, transfer)
	impactEffect(t, proof, kept.id, "unchanged")
	impactEffect(t, proof, fallback.id, "follow")
	impactEffect(t, proof, lost.id, "replace")
	applyImpact(combined, transfer, proof)
	moved := readProfile(api, p)
	keptAfter, newTag := kept.read()
	replaced, _ := lost.read()
	explicit, _ := third.read()
	if moved["owning_team_id"] != teamID || moved["managed_by"] != "iac" || moved["content_revision"] != p["content_revision"] || moved["etag"] == p["etag"] ||
		keptTag != newTag || !reflect.DeepEqual(keptBefore["message_profile"], keptAfter["message_profile"]) ||
		replaced["message_profile"].(profileJSON)["profile_id"] != nil || replaced["message_profile"].(profileJSON)["route_override"] != nil ||
		explicit["message_profile"].(profileJSON)["profile_id"] != base || replaced["description"] != "updated after preview" {
		t.Fatal("transfer changed a compatible choice or kept incompatible differences")
	}
	extra := create("Team only", teamID, clean)
	profileConflict(t, profileRoutePut(extra, api, func(m profileJSON) {
		m["owning_team_id"] = nil
		m["message_profile"] = profileJSON{"profile_id": nil}
	}), "profile_impact_required")
	owner := profileJSON{"action": "change_route_owner", "route_id": kept.id, "owning_team_id": nil,
		"replacements": []profileJSON{{"route_id": kept.id, "profile_id": nil}}}
	applyImpact(api, owner, analyzeImpact(api, owner))
	now, _ := kept.read()
	if now["owning_team_id"] != nil || now["message_profile"].(profileJSON)["profile_id"] != nil || now["message_profile"].(profileJSON)["route_override"] != nil {
		t.Fatal("Route owner change left an incompatible profile")
	}
	unusedTeam := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Unused", "source_id": base, "owning_team_id": teamID}), http.StatusCreated)
	remove["replacements"] = []profileJSON{{"route_id": extra.id, "profile_id": base}}
	applyImpact(api, remove, analyzeImpact(api, remove))
	row, _ := extra.read()
	if row["message_profile"].(profileJSON)["profile_id"] != base || api.do(http.MethodGet, profileURL(p), "").status != 404 {
		t.Fatal("profile not replaced before removal")
	}
	before := impactSnapshot(t, h)
	path := "/api/v1/teams/" + teamID
	fail := api.do(http.MethodDelete, path, "", "If-Match", "*")
	profileConflict(t, fail, "team_in_use")
	if before != impactSnapshot(t, h) || strings.Contains(string(fail.body), unusedTeam["id"].(string)) {
		t.Fatal("Team refusal leaked or wrote data")
	}
	move := profileJSON{"action": "transfer_profile", "profile_id": unusedTeam["id"], "owning_team_id": nil}
	applyImpact(onlyProfiles, move, analyzeImpact(onlyProfiles, move))
	if a := api.do(http.MethodDelete, path, "", "If-Match", "*"); a.status != http.StatusNoContent {
		t.Fatalf("Team after transfer: %d %s", a.status, a.body)
	}
	profileConflict(t, api.do(http.MethodPost, impactURL+"/preview", draftJSON(t, profileJSON{"action": "delete_profile", "profile_id": base})), "builtin_immutable")
	checkForeignDraftParent(t, h, api)
	var missing profileJSON
	for _, id := range []string{"MP0000000000ZZ", "MP0000000000BB"} {
		a := api.do(http.MethodPost, impactURL+"/preview", draftJSON(t, profileJSON{"action": "delete_profile", "profile_id": id}))
		var response profileJSON
		decode(t, a, &response)
		if a.status != 404 || missing != nil && !reflect.DeepEqual(response, missing) {
			t.Fatal("foreign profile leaked in preview")
		}
		missing = response
	}
}

// TestMessageProfileImpactBlock covers active and saved positions in the
// same analysis, then exercises the old reset on the edited parent.
func TestMessageProfileImpactBlock(t *testing.T) {
	h := Start(t, DevProcess)
	api := adminAPI(t, h.Replicas[0].App)
	compact := readBuiltinProfiles(t, api)["compact"]
	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": compact["id"], "name": "Delete one block"}), http.StatusCreated)
	doc := p["document"].(profileJSON)
	_, notes := profileBlock(t, doc, "annotations")
	_, info := profileBlock(t, doc, "information")
	_, labels := profileBlock(t, doc, "labels")
	doc["profile_channels"] = profileJSON{"slack": profileJSON{"changes": []profileJSON{{"id": labels["id"], "reset": []string{"enabled"}}}}}
	p = api.json(http.MethodPut, profileURL(p), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", p["etag"].(string))
	id := notes["id"].(string)
	move := profileJSON{"changes": []profileJSON{{"id": info["id"], "after": id}}}
	keep := profileJSON{"id": labels["id"], "settings": profileJSON{"enabled": false}}
	rt := impactRoute(t, h, api, h.text(t, "SELECT public_id FROM routes WHERE is_default"))
	savedProfileRoute(rt, func(m profileJSON) {
		m["message_profile"] = profileJSON{"profile_id": p["id"], "route_override": move,
			"route_channels": profileJSON{"telegram": profileJSON{"changes": []profileJSON{
				keep, {"id": id, "settings": profileJSON{"enabled": true}},
			}}}}
	})
	savedProfileRoute(rt, func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["order"] = []string{"fields", "text", "labels", "alerts"}
	})
	change := profileJSON{"action": "delete_block", "profile_id": p["id"], "block_id": id}
	snapshot := impactSnapshot(t, h)
	preview := analyzeImpact(api, change)
	effect := impactEffect(t, preview, rt.id, "remove_block")
	if !reflect.DeepEqual(effect["lost_block_ids"], []any{id}) ||
		!strings.Contains(draftJSON(t, effect["before"].(profileJSON)["legacy_positions"]), id) ||
		strings.Contains(draftJSON(t, effect["after"]), id) || !strings.Contains(draftJSON(t, effect["after"]), labels["id"].(string)) {
		t.Fatalf("wrong losses for one occurrence: %v", effect)
	}
	if impactSnapshot(t, h) != snapshot {
		t.Fatal("preview wrote configuration")
	}
	applyImpact(api, change, preview)
	replica := rt
	if len(h.Replicas) > 1 {
		replica.api.base = h.Replicas[1].App
	}
	updated := readProfile(replica.api, p)
	channels := updated["document"].(profileJSON)["profile_channels"]
	if !reflect.DeepEqual(channels, p["document"].(profileJSON)["profile_channels"]) ||
		!strings.Contains(draftJSON(t, channels), `"reset":["enabled"]`) {
		t.Fatal("unrelated Slack reset did not survive block deletion")
	}
	if updated["content_revision"] != p["content_revision"].(float64)+1 || strings.Contains(draftJSON(t, updated["document"]), id) ||
		strings.Contains(h.text(t, "SELECT message_overrides::text FROM routes WHERE is_default"), id) {
		t.Fatal("retained the deleted occurrence")
	}
	first, tag := rt.read()
	second, otherTag := replica.read()
	if tag != otherTag || !reflect.DeepEqual(first["message_profile"], second["message_profile"]) ||
		!reflect.DeepEqual(first["message_layout"], second["message_layout"]) {
		t.Fatal("Route reload differed across replicas after deletion")
	}
	restored := savedProfileRoute(replica, func(m profileJSON) { m["own_message_layout"] = false })
	layers := restored["message_profile"].(profileJSON)
	if strings.Contains(draftJSON(t, layers), id) || !strings.Contains(draftJSON(t, layers["route_channels"]), labels["id"].(string)) {
		t.Fatal("legacy reset lost an unrelated setting or restored a deleted position")
	}
}

func TestMessageProfileImpactRules(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	api := adminAPI(t, r.App)
	compact := readBuiltinProfiles(t, api)["compact"]
	rule := api.json(http.MethodPost, "/api/v1/link-rules", `{"name":"Dashboard","matchers":[],"scope":{"type":"alert_group"},
		"url_template":"https://x.example.org/dashboard"}`, http.StatusCreated)
	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "With Link rule", "source_id": compact["id"]}), http.StatusCreated)
	doc := p["document"].(profileJSON)
	_, notes := profileBlock(t, doc, "annotations")
	_, links := profileBlock(t, doc, "links")
	id := rule["id"].(string)
	links["settings"].(profileJSON)["rules"] = []string{id}
	p = api.json(http.MethodPut, profileURL(p), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", p["etag"].(string))

	token := newAgentSignedIn(t, r).json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"without-rules","permissions":["message-profiles:read","message-profiles:write"]}`, http.StatusCreated)
	limited := patClient{t: t, base: r.App, token: token["value"].(string)}
	change := profileJSON{"action": "delete_block", "profile_id": p["id"], "block_id": notes["id"]}
	before := impactSnapshot(t, h)
	proof := analyzeImpact(api, change)
	for _, a := range []answer{limited.do(http.MethodPost, impactURL+"/preview", draftJSON(t, change)), confirmImpact(limited, change, proof)} {
		if a.status != http.StatusForbidden || !strings.Contains(string(a.body), "link-rules:read") || strings.Contains(string(a.body), id) {
			t.Fatalf("Link rule permission: %d %s", a.status, a.body)
		}
	}
	if before != impactSnapshot(t, h) {
		t.Fatal("denied block deletion wrote changes")
	}
	if a := api.do(http.MethodDelete, "/api/v1/link-rules/"+id, "", "If-Match", "*"); a.status != http.StatusNoContent {
		t.Fatalf("delete Link rule: %d %s", a.status, a.body)
	}
	before = impactSnapshot(t, h)
	profileConflict(t, confirmImpact(api, change, proof), "profile_impact_required")
	profileFieldError(t, api.do(http.MethodPost, impactURL+"/preview", draftJSON(t, change)), "/block_id")
	if before != impactSnapshot(t, h) {
		t.Fatal("missing Link rule left a partial profile change or success audit")
	}

	// Removing the last reference itself still works with only profile rights.
	change["block_id"] = links["id"]
	applyImpact(limited, change, analyzeImpact(limited, change))
}

func TestMessageProfileImpactSavedCycle(t *testing.T) {
	h := Start(t, DevProcess)
	api := adminAPI(t, h.Replicas[0].App)
	compact := readBuiltinProfiles(t, api)["compact"]
	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": compact["id"], "name": "Saved order"}), http.StatusCreated)
	doc := p["document"].(profileJSON)
	_, notes := profileBlock(t, doc, "annotations")
	_, info := profileBlock(t, doc, "information")
	_, labels := profileBlock(t, doc, "labels")
	rt := impactRoute(t, h, api, h.text(t, "SELECT public_id FROM routes WHERE is_default"))
	savedProfileRoute(rt, func(m profileJSON) {
		m["message_profile"] = profileJSON{"profile_id": p["id"], "route_override": profileJSON{"changes": []profileJSON{
			{"id": info["id"], "after": notes["id"], "before": labels["id"]}, {"id": labels["id"], "after": info["id"]},
		}}}
	})
	savedProfileRoute(rt, func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_layout"] = true
		m["message_layout"].(profileJSON)["order"] = []string{"fields", "text", "labels", "alerts"}
	})
	if !strings.Contains(h.text(t, "SELECT (message_overrides->'legacy_positions')::text FROM routes WHERE is_default"), notes["id"].(string)) {
		t.Fatal("missing fallback in saved positions")
	}
	change := profileJSON{"action": "delete_block", "profile_id": p["id"], "block_id": notes["id"]}
	before := impactSnapshot(t, h)
	profileFieldError(t, api.do(http.MethodPost, impactURL+"/preview", draftJSON(t, change)), "/block_id")
	if before != impactSnapshot(t, h) {
		t.Fatal("refused a cyclic reset after writing changes")
	}
	restored := savedProfileRoute(rt, func(m profileJSON) { m["own_message_layout"] = false })
	if restored["own_message_layout"] != false {
		t.Fatal("refusal left the original layout impossible to reset")
	}
}

func TestMessageProfileImpactLegacyResetAfterDelete(t *testing.T) {
	h := Start(t, DevProcess)
	api := adminAPI(t, h.Replicas[0].App)
	compact := readBuiltinProfiles(t, api)["compact"]
	p := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": compact["id"], "name": "Prune positions"}), http.StatusCreated)
	doc := p["document"].(profileJSON)
	_, labels := profileBlock(t, doc, "labels")
	_, info := profileBlock(t, doc, "information")
	_, alerts := profileBlock(t, doc, "alerts")
	rt := impactRoute(t, h, api, h.text(t, "SELECT public_id FROM routes WHERE is_default"))
	original := savedProfileRoute(rt, func(m profileJSON) {
		m["message_profile"] = profileJSON{"profile_id": p["id"], "route_override": profileJSON{"changes": []profileJSON{{"id": info["id"], "after": alerts["id"]}}}}
	})
	savedProfileRoute(rt, func(m profileJSON) {
		delete(m, "message_profile")
		m["own_message_layout"], m["own_message_labels"], m["message_labels"] = true, true, []string{}
		m["message_layout"].(profileJSON)["order"] = []string{"alerts", "labels", "fields", "text"}
	})
	change := profileJSON{"action": "delete_block", "profile_id": p["id"], "block_id": labels["id"]}
	applyImpact(api, change, analyzeImpact(api, change))
	if h.count(t, `SELECT count(*) FROM routes WHERE is_default AND message_overrides?'legacy_positions'`) != 1 {
		t.Fatal("missing saved positions after deletion")
	}
	restored := savedProfileRoute(rt, func(m profileJSON) { delete(m, "message_profile"); m["own_message_layout"] = false })
	if restored["own_message_layout"] != false || restored["own_message_labels"] != false ||
		!reflect.DeepEqual(restored["message_profile"], original["message_profile"]) ||
		h.count(t, `SELECT count(*) FROM open_group_updates WHERE presentation_work`) != 0 {
		t.Fatalf("old reset after removal failed to restore the surviving move: %v", restored)
	}
}
