// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/muster-io/muster/internal/devmode"
)

// TestProfileTheme is the Verification of S-220 against `muster dev` (C-39.FR-1, FR-2, FR-6, C-39.AC-1): the Admin, a
// User from before any choice, reads system at the top level of Me, not on User; dark is read from another session;
// an update without the theme keeps it with the time zone and the language; sepia is 400 invalid_format; a Personal
// access token and a Service account token get 403 on updateMe, and the Service account 403 on getMe; the Admins'
// reads of Users carry no theme; a change of the theme alone is user.profile_updated with the diff /theme; an Admin's
// updateUser with a theme leaves it as it is, and the table agrees with the API.
func TestProfileTheme(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	if n := h.count(t, `SELECT count(*) FROM users WHERE theme <> 'system'`); n != 0 {
		t.Fatalf("%d Users chose a theme before anyone did", n)
	}
	admin := newAgent(t, r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	me := admin.json(http.MethodGet, "/api/v1/me", "", http.StatusOK)
	if _, onUser := me["user"].(map[string]any)["theme"]; me["theme"] != "system" || onUser {
		t.Fatalf("a User who never chose: %v", me)
	}
	userID := me["user"].(map[string]any)["id"].(string)

	me = admin.json(http.MethodPut, "/api/v1/me",
		`{"name":"Dana Lee","time_zone":"Europe/Berlin","language":"ru","theme":"dark"}`, http.StatusOK)
	if me["theme"] != "dark" {
		t.Fatalf("updateMe with dark: %v", me)
	}
	second := newAgent(t, r.App)
	if a := second.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("the second sign in = %d %s", a.status, a.body)
	}
	if m := second.json(http.MethodGet, "/api/v1/me", "", http.StatusOK); m["theme"] != "dark" {
		t.Errorf("another session reads %v", m["theme"])
	}
	me = admin.json(http.MethodPut, "/api/v1/me", `{"name":"Dana Lee"}`, http.StatusOK)
	if u := me["user"].(map[string]any); me["theme"] != "dark" || u["time_zone"] != "Europe/Berlin" ||
		u["language"] != "ru" {
		t.Errorf("an update without the theme: %v", me)
	}
	refused := admin.do(http.MethodPut, "/api/v1/me", `{"name":"Dana Lee","theme":"sepia"}`)
	var problem struct {
		Status int `json:"status"`
		Errors []struct {
			Pointer string `json:"pointer"`
			Code    string `json:"code"`
		} `json:"errors"`
	}
	decode(t, refused, &problem)
	if refused.status != http.StatusBadRequest || problem.Status != http.StatusBadRequest || len(problem.Errors) != 1 ||
		problem.Errors[0].Pointer != "/theme" || problem.Errors[0].Code != "invalid_format" {
		t.Errorf("sepia = %d %s", refused.status, refused.body)
	}

	pat := patClient{t: t, base: r.App, token: admin.createToken("profile")}
	if a := pat.do(http.MethodPut, "/api/v1/me", `{"name":"x","theme":"light"}`); a.status != http.StatusForbidden ||
		codeOf(t, a) != "session_required" {
		t.Errorf("updateMe with a Personal access token = %d %s", a.status, a.body)
	}
	if m := pat.json(http.MethodGet, "/api/v1/me", "", http.StatusOK); m["theme"] != "dark" {
		t.Errorf("getMe with a Personal access token reads %v", m["theme"])
	}
	sa := admin.json(http.MethodPost, "/api/v1/service-accounts", `{"name":"robot","role":"viewer"}`,
		http.StatusCreated)["id"].(string)
	robot := patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/service-accounts/"+sa+"/tokens",
		`{"name":"robot"}`, http.StatusCreated)["value"].(string)}
	if a := robot.do(http.MethodGet, "/api/v1/me", ""); a.status != http.StatusForbidden ||
		codeOf(t, a) != "service_account_not_allowed" {
		t.Errorf("getMe with a Service account token = %d %s", a.status, a.body)
	}
	if a := robot.do(http.MethodPut, "/api/v1/me", `{"name":"x","theme":"light"}`); a.status != http.StatusForbidden ||
		codeOf(t, a) != "session_required" {
		t.Errorf("updateMe with a Service account token = %d %s", a.status, a.body)
	}
	for _, path := range []string{"/api/v1/users?limit=1", "/api/v1/users/" + userID, "/api/v1/service-accounts",
		"/api/v1/service-accounts/" + sa} {
		if a := admin.do(http.MethodGet, path, ""); a.status != http.StatusOK || strings.Contains(string(a.body), "theme") {
			t.Errorf("an Admin's read of %s = %d %s", path, a.status, a.body)
		}
	}

	if m := admin.json(http.MethodPut, "/api/v1/me", `{"name":"Dana Lee","theme":"light"}`, http.StatusOK); m["theme"] !=
		"light" {
		t.Errorf("updateMe with light: %v", m)
	}
	var page struct {
		Items []struct {
			Action string           `json:"action"`
			Diff   []map[string]any `json:"diff"`
		} `json:"items"`
	}
	decode(t, admin.do(http.MethodGet, "/api/v1/audit-log?limit=1", ""), &page)
	if len(page.Items) != 1 || page.Items[0].Action != "user.profile_updated" || len(page.Items[0].Diff) != 1 ||
		page.Items[0].Diff[0]["pointer"] != "/theme" || page.Items[0].Diff[0]["before"] != "dark" ||
		page.Items[0].Diff[0]["after"] != "light" {
		t.Errorf("the Audit log %+v", page.Items)
	}

	// An Admin's update of the User cannot set the theme: updateUser has no such field, and the theme stays.
	etag := admin.do(http.MethodGet, "/api/v1/users/"+userID, "").header.Get("ETag")
	updated := admin.putWithIfMatch("/api/v1/users/"+userID, `{"name":"Dana Lee","role":"admin","theme":"dark"}`, etag)
	if updated.status != http.StatusOK || strings.Contains(string(updated.body), "theme") {
		t.Errorf("updateUser with a theme = %d %s", updated.status, updated.body)
	}
	if m := admin.json(http.MethodGet, "/api/v1/me", "", http.StatusOK); m["theme"] != "light" {
		t.Errorf("after the Admin's update the theme is %v", m["theme"])
	}
	rows := strings.Split(h.dump(t, `SELECT login || ' ' || theme FROM users ORDER BY id`), "\n")
	if !slices.Contains(rows, devmode.AdminEmail+" light") {
		t.Errorf("the table reads %q", rows)
	}
	t.Logf("users: %q", rows)
}
