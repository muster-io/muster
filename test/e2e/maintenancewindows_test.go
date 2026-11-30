// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/devmode"
)

// TestMaintenanceWindows is S-190 against `muster dev`, as its Verification: a Service account whose Role is Responder
// opens a window on the Team payments and the Team's read names it (C-34.AC-1, FR-21); a Viewer reads windows and gets
// 403 on opening one; a window of 8 days and one on the built-in "Muster" Integration are refused at their fields; an
// active window refuses deletion and a change of its start; a planned window on a Route reads active and then ended as
// the development clock passes its times (C-34.FR-1), in its read and in the filters of the list, and its timers fire; a
// Responder who is not in the Team closes the first window; times with an offset are answered in UTC (C-34.FR-4); a
// planned window changes in every field but its object, refuses a close with maintenance_window_planned and is
// deleted, with If-Match: 428 without it, 412 when stale (C-34.AC-2); the list filters by object and by state; the Audit log records each change with its actor and Transport
// (C-34.FR-5).
func TestMaintenanceWindows(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	admin := newAgent(t, r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	perms, _ := json.Marshal(admin.json(http.MethodGet, "/api/v1/me", "", http.StatusOK)["permissions"])
	api := patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"windows","permissions":`+string(perms)+`}`, http.StatusCreated)["value"].(string)}
	petrID, petr := personWithToken(t, admin, r.App, "petr", "responder")
	_, vic := personWithToken(t, admin, r.App, "vic", "viewer")
	sa := api.json(http.MethodPost, "/api/v1/service-accounts", `{"name":"ci","role":"responder"}`,
		http.StatusCreated)["id"].(string)
	ci := patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/service-accounts/"+sa+"/tokens",
		`{"name":"pipeline"}`, http.StatusCreated)["value"].(string)}
	tp := api.json(http.MethodPost, "/api/v1/teams", `{"name":"payments","slug":"payments","own_working_hours":false}`,
		http.StatusCreated)["id"].(string)
	var defaultRoute, builtin string
	for _, item := range api.json(http.MethodGet, "/api/v1/routes", "", http.StatusOK)["items"].([]any) {
		if rt := item.(map[string]any); rt["is_default"] == true {
			defaultRoute = rt["id"].(string)
		}
	}
	for _, item := range api.json(http.MethodGet, "/api/v1/integrations", "", http.StatusOK)["items"].([]any) {
		if in := item.(map[string]any); in["builtin"] == true {
			builtin = in["id"].(string)
		}
	}
	if defaultRoute == "" || builtin == "" {
		t.Fatalf("the Default route %q, the built-in Integration %q", defaultRoute, builtin)
	}
	now := readClock(t, r).Now.UTC()
	at := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	window := func(objectType, id, start, end, extra string) string {
		return `{"object":{"type":"` + objectType + `","id":"` + id + `"},"start":"` + start + `","end":"` + end + `"` +
			extra + `}`
	}
	const path = "/api/v1/maintenance-windows"

	// C-34.AC-1: the Service account opens a 30-minute window on payments; the Team's read names it.
	a := ci.do(http.MethodPost, path, window("team", tp, at(0), at(30*time.Minute), `,"reason":"deploy"`))
	w := map[string]any{}
	decode(t, a, &w)
	wID, _ := w["id"].(string)
	if a.status != http.StatusCreated || a.header.Get("Location") != path+"/"+wID || w["state"] != "active" ||
		w["reason"] != "deploy" || w["urgent_passes"] != false || w["kept_back_count"] != 0.0 ||
		w["created_by"].(map[string]any)["kind"] != "service_account" || !strings.HasPrefix(wID, "MW") {
		t.Fatalf("the Service account's window = %d %s", a.status, a.body)
	}
	// A window opened from now starts at the second it was opened, in UTC.
	if start, err := time.Parse(time.RFC3339Nano, w["start"].(string)); err != nil || start.Nanosecond() != 0 ||
		!strings.HasSuffix(w["start"].(string), "Z") {
		t.Errorf("the start of the window opened from now %v, %v", w["start"], err)
	}
	m := api.json(http.MethodGet, "/api/v1/teams/"+tp, "", http.StatusOK)["maintenance"].(map[string]any)
	if ws := m["windows"].([]any); len(ws) != 1 || ws[0].(map[string]any)["id"] != wID || m["kept_back_count"] != 0.0 {
		t.Errorf("payments' maintenance %v", m)
	}
	if a := vic.do(http.MethodPost, path, window("team", tp, at(0), at(time.Hour), "")); a.status !=
		http.StatusForbidden {
		t.Errorf("the Viewer opens a window = %d %s", a.status, a.body)
	}
	if items := vic.json(http.MethodGet, path, "", http.StatusOK)["items"].([]any); len(items) != 1 {
		t.Errorf("the Viewer lists %d windows", len(items))
	}

	// C-34.FR-3: the refusals at their fields.
	for _, c := range []struct{ body, pointer, code string }{
		{window("team", tp, at(0), at(8*24*time.Hour), ""), "/end", "out_of_range"},
		{window("team", tp, at(91*24*time.Hour), at(92*24*time.Hour), ""), "/start", "out_of_range"},
		{window("team", tp, at(-time.Hour), at(time.Hour), ""), "/start", "out_of_range"},
		{window("team", tp, at(time.Hour), at(time.Minute), ""), "/end", "out_of_range"},
		{window("integration", builtin, at(0), at(time.Hour), ""), "/object/id", "maintenance_object_builtin"},
		{window("team", "TM0000000000ZZ", at(0), at(time.Hour), ""), "/object/id", "unknown_id"},
	} {
		a := api.do(http.MethodPost, path, c.body)
		if pointer, code := firstError(t, a); a.status != http.StatusUnprocessableEntity || pointer != c.pointer ||
			code != c.code {
			t.Errorf("%s = %d %s, want %s at %s", c.body, a.status, a.body, c.code, c.pointer)
		}
	}

	// C-34.AC-2: an active window refuses deletion and a change of its start.
	if a := api.do(http.MethodDelete, path+"/"+wID, ""); a.status != http.StatusConflict ||
		!strings.Contains(string(a.body), `"code":"maintenance_window_active"`) {
		t.Errorf("delete the active window = %d %s", a.status, a.body)
	}
	a = api.do(http.MethodPut, path+"/"+wID, window("team", tp, at(time.Minute), at(30*time.Minute), ""), "If-Match",
		`"1"`)
	if pointer, code := firstError(t, a); a.status != http.StatusUnprocessableEntity || pointer != "/start" ||
		code != "unsupported" {
		t.Errorf("move the start of the active window = %d %s", a.status, a.body)
	}

	// C-34.FR-1: a planned window on a Route reads active and then ended as the development clock passes its times.
	p := api.json(http.MethodPost, path, window("route", defaultRoute, at(10*time.Minute), at(20*time.Minute), ""),
		http.StatusCreated)["id"].(string)
	state := func(id string) string {
		t.Helper()
		return api.json(http.MethodGet, path+"/"+id, "", http.StatusOK)["state"].(string)
	}
	count := func(query string) int {
		t.Helper()
		return len(api.json(http.MethodGet, path+"?"+query, "", http.StatusOK)["items"].([]any))
	}
	if got := state(p); got != "planned" || count("state=planned&object_type=route") != 1 {
		t.Errorf("the Route window before its start: %s", got)
	}
	advance(t, r, 660)
	if got := state(p); got != "active" || count("state=active&object_type=route") != 1 ||
		count("state=active") != 2 {
		t.Errorf("the Route window after its start: %s, %d active", got, count("state=active"))
	}
	advance(t, r, 700)
	if got := state(p); got != "ended" || count("state=ended&object_type=route") != 1 ||
		count("state=active&object_type=route") != 0 {
		t.Errorf("the Route window after its end: %s", got)
	}
	eventually(t, "the timers of the Route window to fire", func() bool {
		return h.count(t, `SELECT count(*) FROM timers t JOIN maintenance_windows w ON w.id = t.maintenance_window_id
			WHERE w.public_id = '`+p+`'`) == 0
	})

	// C-34.AC-1: petr, a Responder who is not in payments, closes the first window now.
	closed := petr.json(http.MethodPost, path+"/"+wID+"/end", "", http.StatusOK)
	if closed["state"] != "ended" || closed["closed_at"] == nil || closed["end"] != closed["closed_at"] {
		t.Errorf("closed %v", closed)
	}
	if a := api.do(http.MethodPut, path+"/"+wID, window("team", tp, at(0), at(time.Hour), ""), "If-Match", "*"); a.status !=
		http.StatusConflict || !strings.Contains(string(a.body), `"code":"maintenance_window_ended"`) {
		t.Errorf("change the closed window = %d %s", a.status, a.body)
	}
	if ws := api.json(http.MethodGet, "/api/v1/teams/"+tp, "", http.StatusOK)["maintenance"].(map[string]any)["windows"].([]any); len(ws) != 0 {
		t.Errorf("payments still has %d active windows", len(ws))
	}

	// C-34.FR-4: a planned window with the offset +03:00 is answered in UTC; then it changes in every field but its
	// object, with If-Match, and is deleted.
	now = readClock(t, r).Now.UTC().Truncate(time.Second)
	moscow := time.FixedZone("MSK", 3*60*60)
	a = api.do(http.MethodPost, path, window("team", tp, now.Add(48*time.Hour).In(moscow).Format(time.RFC3339),
		now.Add(50*time.Hour).In(moscow).Format(time.RFC3339), ""))
	planned := map[string]any{}
	decode(t, a, &planned)
	pl, _ := planned["id"].(string)
	if a.status != http.StatusCreated || planned["start"] != now.Add(48*time.Hour).Format(time.RFC3339) ||
		planned["end"] != now.Add(50*time.Hour).Format(time.RFC3339) || planned["state"] != "planned" {
		t.Fatalf("the window in +03:00 = %d %s", a.status, a.body)
	}
	changed := window("team", tp, now.Add(72*time.Hour).Format(time.RFC3339), now.Add(80*time.Hour).Format(time.RFC3339),
		`,"reason":"upgrade","urgent_passes":true`)
	if a := api.do(http.MethodPut, path+"/"+pl, changed); a.status != http.StatusPreconditionRequired {
		t.Errorf("without If-Match = %d %s", a.status, a.body)
	}
	if a := api.do(http.MethodPut, path+"/"+pl, changed, "If-Match", `"7"`); a.status != http.StatusPreconditionFailed {
		t.Errorf("stale If-Match = %d %s", a.status, a.body)
	}
	a = api.do(http.MethodPut, path+"/"+pl, window("route", defaultRoute, now.Add(72*time.Hour).Format(time.RFC3339),
		now.Add(80*time.Hour).Format(time.RFC3339), ""), "If-Match", `"1"`)
	if pointer, code := firstError(t, a); a.status != http.StatusUnprocessableEntity || pointer != "/object/type" ||
		code != "unsupported" {
		t.Errorf("another object = %d %s", a.status, a.body)
	}
	a = api.do(http.MethodPut, path+"/"+pl, changed, "If-Match", `"1"`)
	got := map[string]any{}
	decode(t, a, &got)
	if a.status != http.StatusOK || a.header.Get("ETag") != `"2"` || got["reason"] != "upgrade" ||
		got["urgent_passes"] != true || got["start"] != now.Add(72*time.Hour).Format(time.RFC3339) ||
		got["end"] != now.Add(80*time.Hour).Format(time.RFC3339) {
		t.Errorf("the planned window changed = %d %s", a.status, a.body)
	}
	if count("object_id="+tp) != 2 || count("object_id="+strings.ToLower(tp)+"&state=planned") != 1 ||
		count("object_type=team&state=ended") != 1 || count("object_id="+defaultRoute) != 1 ||
		count("object_type=integration") != 0 {
		t.Errorf("the filters by object and state")
	}
	if a := api.do(http.MethodPost, path+"/"+pl+"/end", ""); a.status != http.StatusConflict ||
		!strings.Contains(string(a.body), `"code":"maintenance_window_planned"`) {
		t.Errorf("close the planned window = %d %s", a.status, a.body)
	}
	if a := api.do(http.MethodDelete, path+"/"+pl, "", "If-Match", `"1"`); a.status != http.StatusPreconditionFailed {
		t.Errorf("delete with a stale If-Match = %d %s", a.status, a.body)
	}
	if a := api.do(http.MethodDelete, path+"/"+pl, "", "If-Match", `"2"`); a.status != http.StatusNoContent {
		t.Errorf("delete the planned window = %d %s", a.status, a.body)
	}
	if a := api.do(http.MethodGet, path+"/"+pl, ""); a.status != http.StatusNotFound {
		t.Errorf("read the deleted window = %d %s", a.status, a.body)
	}

	// C-34.FR-5: the Audit log has each change, with its actor and Transport.
	entries := api.json(http.MethodGet, "/api/v1/audit-log?resource_type=maintenance_window&limit=50", "",
		http.StatusOK)["items"].([]any)
	var actions []string
	for _, e := range entries {
		e := e.(map[string]any)
		actions = append(actions, e["action"].(string)+":"+e["actor"].(map[string]any)["kind"].(string)+":"+
			e["transport"].(string))
		if e["resource_id"] == wID && e["action"] == "maintenance_window.updated" &&
			e["actor"].(map[string]any)["id"] != petrID {
			t.Errorf("the close by %v", e["actor"])
		}
	}
	want := "maintenance_window.deleted:user:api maintenance_window.updated:user:api " +
		"maintenance_window.created:user:api maintenance_window.updated:user:api " +
		"maintenance_window.created:user:api maintenance_window.created:service_account:api"
	if strings.Join(actions, " ") != want {
		t.Errorf("the Audit log %v,\nwant %s", actions, want)
	}
}
