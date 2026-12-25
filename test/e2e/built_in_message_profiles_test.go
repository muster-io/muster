// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const messageProfilesURL = "/api/v1/message-profiles"

// TestBuiltInMessageProfiles checks C-44.AC-1 on the development binary, including
// an upgrade of a second Organization that has never had presentation settings.
func TestBuiltInMessageProfiles(t *testing.T) {
	h := Start(t, FakesInProcess)
	r := h.StartReplica(t, ReplicaOptions{})
	admin := newAgent(t, r.App)
	if a := admin.signIn(devAdmin, devAdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in: %d", a.status)
	}
	api := adminAPI(t, r.App)
	_, responder := personWithToken(t, admin, r.App, "profiles-responder", "responder")
	_, viewer := personWithToken(t, admin, r.App, "profiles-viewer", "viewer")
	sa := admin.json(http.MethodPost, "/api/v1/service-accounts", `{"name":"catalogue","role":"viewer"}`,
		http.StatusCreated)["id"].(string)
	service := patClient{t: t, base: r.App, token: admin.json(http.MethodPost,
		"/api/v1/service-accounts/"+sa+"/tokens", `{"name":"ci"}`, http.StatusCreated)["value"].(string)}
	scoped := func(name, permission string) patClient {
		t.Helper()
		return patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
			`{"name":"`+name+`","permissions":["`+permission+`"]}`, http.StatusCreated)["value"].(string)}
	}
	reader := scoped("catalogue", "message-profiles:read")
	writer := scoped("writer", "message-profiles:write")
	roles := api.json(http.MethodGet, "/api/v1/roles", "", http.StatusOK)["items"].([]any)
	if len(roles) != 3 {
		t.Fatalf("got %d Roles", len(roles))
	}
	for _, item := range roles {
		role := item.(map[string]any)
		perms := role["permissions"].([]any)
		if !slices.Contains(perms, any("message-profiles:read")) ||
			slices.Contains(perms, any("message-profiles:write")) != (role["name"] == "admin") {
			t.Fatalf("wrong profile permissions for %v", role["name"])
		}
	}

	initial := readBuiltinProfiles(t, api)
	for _, client := range []patClient{responder, viewer, service, reader} {
		if !reflect.DeepEqual(readBuiltinProfiles(t, client), initial) {
			t.Fatal("catalogue or profile content differed between authorized readers")
		}
	}
	page := reader.json(http.MethodGet, messageProfilesURL+"?limit=1", "", http.StatusOK)
	next := reader.json(http.MethodGet, messageProfilesURL+"?limit=1&cursor="+page["next_cursor"].(string), "", http.StatusOK)
	if len(page["items"].([]any)) != 1 || len(next["items"].([]any)) != 1 || next["next_cursor"] != nil ||
		next["items"].([]any)[0].(map[string]any)["system_key"] != "detailed" ||
		next["default_message_profile_id"] != initial["compact"]["id"] {
		t.Fatal("page boundary repeated or lost a profile or its default")
	}
	for _, path := range []string{messageProfilesURL, messageProfilesURL + "/" + initial["compact"]["id"].(string)} {
		a := writer.do(http.MethodGet, path, "")
		if a.status != http.StatusForbidden || !strings.Contains(string(a.body), "message-profiles:read") {
			t.Errorf("a token without read access got %d for %s", a.status, path)
		}
	}
	for _, path := range []string{"/api/v1/organization/keyring", "/api/v1/organization/outbound-policy"} {
		if a := reader.do(http.MethodGet, path, ""); a.status != http.StatusForbidden {
			t.Errorf("catalogue reader got %d for %s", a.status, path)
		}
	}

	// No API creates a second Organization yet. Give it the pre-expansion row
	// shape, then let the real bootstrap create both of its profiles.
	h.exec(t, `INSERT INTO organizations (public_id, name, time_zone, severity_label, severity_mapping,
		severity_styles, critical_is_urgent, instance_labels, retention_stored_snapshots_days, retention_alert_details_days,
		retention_alert_group_summaries_days, retention_audit_log_days, totp_required, oidc_token_grace_seconds,
		created_at, updated_at) SELECT 'RG0000000000BB', 'Foreign', time_zone, severity_label, severity_mapping,
		severity_styles, critical_is_urgent, instance_labels, 14, 90, 730, 365, totp_required, oidc_token_grace_seconds,
		created_at, updated_at FROM organizations`)
	var foreign string
	for range 2 {
		r.Restart(t)
		if !reflect.DeepEqual(readBuiltinProfiles(t, reader), initial) {
			t.Fatal("restart changed a profile, block ID or palette")
		}
		if got := h.count(t, `SELECT count(*) FROM (SELECT org_id, system_key FROM message_profiles
			GROUP BY org_id, system_key HAVING count(*) = 1) AS keys`); got != 4 {
			t.Fatalf("after restart: %d singleton keys, want 4", got)
		}
		id := h.text(t, `SELECT p.public_id FROM message_profiles p JOIN organizations o ON p.org_id = o.id
			WHERE o.public_id = 'RG0000000000BB' AND o.default_message_profile_id = p.id AND p.system_key = 'compact'`)
		if foreign != "" && foreign != id {
			t.Fatal("the other Organization's selected profile changed")
		}
		foreign = id
	}
	for _, id := range []string{foreign, "MP0000000000ZZ"} {
		a := reader.do(http.MethodGet, messageProfilesURL+"/"+id, "")
		var p map[string]any
		decode(t, a, &p)
		if a.status != http.StatusNotFound || a.header.Get("ETag") != "" || p["detail"] != "No such Message profile." ||
			p["document"] != nil || p["owning_team_id"] != nil || p["system_key"] != nil || p["name"] != nil {
			t.Errorf("unknown or foreign profile: %d %s", a.status, a.body)
		}
	}
	if h.count(t, `SELECT count(*) FROM audit_log WHERE resource_type = 'message_profile'`) != 0 {
		t.Error("catalogue reads or startup wrote an Audit log entry")
	}
}

// readBuiltinProfiles follows both IDs, checking the five status styles against
// the published defaults rather than deriving expectations from the server.
func readBuiltinProfiles(t *testing.T, client patClient) map[string]map[string]any {
	t.Helper()
	page := client.json(http.MethodGet, messageProfilesURL, "", http.StatusOK)
	items := page["items"].([]any)
	if len(items) != 2 || page["next_cursor"] != nil || len(page["message_label_exclusions"].([]any)) != 0 ||
		len(page) != 5 {
		t.Fatalf("unexpected catalogue fields or count: %d fields and %d items", len(page), len(items))
	}
	styles := page["message_status_styles"].(map[string]any)
	if len(styles) != 5 {
		t.Fatalf("%d status styles", len(styles))
	}
	for key, want := range map[string][2]string{
		"firing": {"🔴", "#d32f2f"}, "acknowledged": {"🟠", "#f57c00"}, "snoozed": {"⚪", "#9e9e9e"},
		"resolved": {"🟢", "#388e3c"}, "storm": {"⛈", "#6a1b9a"},
	} {
		got, _ := styles[key].(map[string]any)
		if got["emoji"] != want[0] || got["color"] != want[1] {
			t.Errorf("%s style: %v", key, got)
		}
	}
	profiles := make(map[string]map[string]any)
	for _, item := range items {
		summary := item.(map[string]any)
		id, key := summary["id"].(string), summary["system_key"].(string)
		a := client.do(http.MethodGet, messageProfilesURL+"/"+strings.ToLower(id), "")
		var doc map[string]any
		decode(t, a, &doc)
		if a.status != http.StatusOK || doc["id"] != id || !strings.HasPrefix(id, "MP") ||
			doc["system_key"] != key || doc["etag"] != summary["etag"] || doc["etag"] != a.header.Get("ETag") ||
			doc["format_version"] != float64(1) || doc["content_revision"] != float64(1) ||
			doc["owning_team_id"] != nil || doc["managed_by"] != nil ||
			len(doc["document"].(map[string]any)["blocks"].([]any)) == 0 {
			t.Fatalf("profile %s did not match its summary or document contract", key)
		}
		profiles[key] = doc
	}
	if profiles["compact"]["name"] != "Compact" || profiles["detailed"]["name"] != "Detailed" ||
		profiles["compact"]["id"] != page["default_message_profile_id"] {
		t.Fatal("missing built-in or wrong default")
	}
	return profiles
}
