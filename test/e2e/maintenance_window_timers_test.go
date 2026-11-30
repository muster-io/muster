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

// TestMaintenanceWindowTimers is S-241 against `muster dev`, with E2E_REPLICAS=2 on two replicas: a planned window on
// a Route has the timer rows of its start and its end, and as the development clock passes them the timer worker of
// whichever replica claims each leaves one work row maintenance_window_keep_back, then one maintenance_window_release
// with the cause window_ended, with no timer row left, which no replica claims yet (C-34.FR-1, FR-16, AC-9); an active
// window closed early leaves window_closed and no timer row; a moved end moves its timer, and urgent_passes turned on
// leaves window_changed; deleting a Team, a Route and an Integration closes each one's active window with
// window_deleted and deletes its planned one, each in the Audit log (C-34.FR-3, FR-5, AC-2); the windows ended longer
// than retention.audit_log ago are pruned once their release is done, a window whose release row waits only after it
// is done, read with a Personal access token made before the advance (C-34.FR-3).
func TestMaintenanceWindowTimers(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	admin := newAgent(t, r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	perms, _ := json.Marshal(admin.json(http.MethodGet, "/api/v1/me", "", http.StatusOK)["permissions"])
	api := patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"timers","permissions":`+string(perms)+`}`, http.StatusCreated)["value"].(string)}
	var defaultRoute string
	for _, item := range api.json(http.MethodGet, "/api/v1/routes", "", http.StatusOK)["items"].([]any) {
		if rt := item.(map[string]any); rt["is_default"] == true {
			defaultRoute = rt["id"].(string)
		}
	}
	const path = "/api/v1/maintenance-windows"
	window := func(objectType, id string, start, end time.Duration, extra string) string {
		t.Helper()
		now := readClock(t, r).Now.UTC().Truncate(time.Second)
		return `{"object":{"type":"` + objectType + `","id":"` + id + `"},"start":"` +
			now.Add(start).Format(time.RFC3339) + `","end":"` + now.Add(end).Format(time.RFC3339) + `"` + extra + `}`
	}
	open := func(objectType, id string, start, end time.Duration) string {
		t.Helper()
		return api.json(http.MethodPost, path, window(objectType, id, start, end, ""), http.StatusCreated)["id"].(string)
	}
	timerKinds := func(id string) string {
		t.Helper()
		return h.text(t, `SELECT coalesce(string_agg(t.kind, ' ' ORDER BY t.kind), '') FROM timers t
			JOIN maintenance_windows w ON w.id = t.maintenance_window_id WHERE w.public_id = '`+id+`'`)
	}
	workRows := func(id string) string {
		t.Helper()
		return h.text(t, `SELECT coalesce(string_agg(u.kind || ':' || coalesce(u.cause, '-'), ' ' ORDER BY u.id), '')
			FROM open_group_updates u JOIN maintenance_windows w ON w.id = u.maintenance_window_id
			WHERE w.public_id = '`+id+`'`)
	}
	const keepBack, release = "maintenance_window_keep_back:-", "maintenance_window_release:"

	// C-34.FR-1, FR-16, AC-9: the start and the end of a planned window on a Route, once each.
	p := open("route", defaultRoute, 10*time.Minute, 20*time.Minute)
	if got := timerKinds(p); got != "maintenance_window_end maintenance_window_start" {
		t.Fatalf("the timers of the planned window: %q", got)
	}
	advance(t, r, 660)
	eventually(t, "the keep_back row of the start", func() bool { return workRows(p) == keepBack })
	if got := timerKinds(p); got != "maintenance_window_end" {
		t.Errorf("the timers after the start: %q", got)
	}
	advance(t, r, 700)
	eventually(t, "the release row of the end", func() bool { return workRows(p) == keepBack+" "+release+"window_ended" })
	if got := timerKinds(p); got != "" {
		t.Errorf("the timers after the end: %q", got)
	}
	if got := h.count(t, `SELECT count(*) FROM maintenance_windows WHERE public_id = '`+p+`'
		AND released_at IS NOT NULL`); got != 1 {
		t.Errorf("the ended window is not released")
	}
	// The worker of open_group_updates of each replica claims only the kinds it handles: these rows wait (S-242).
	if got := h.count(t, `SELECT count(*) FROM open_group_updates WHERE kind LIKE 'maintenance_window_%'
		AND leased_by IS NOT NULL`); got != 0 {
		t.Errorf("%d work rows of the windows claimed", got)
	}

	// C-34.FR-3, FR-16: an active window on a Team closed early.
	tq := api.json(http.MethodPost, "/api/v1/teams", `{"name":"quality","slug":"quality","own_working_hours":false}`,
		http.StatusCreated)["id"].(string)
	w1 := open("team", tq, 0, 30*time.Minute)
	if got := api.json(http.MethodPost, path+"/"+w1+"/end", "", http.StatusOK)["state"]; got != "ended" {
		t.Errorf("the closed window is %v", got)
	}
	if got, rows := timerKinds(w1), workRows(w1); got != "" || !strings.HasSuffix(rows, release+"window_closed") {
		t.Errorf("the closed window: timers %q, rows %s", got, rows)
	}

	// A moved end moves its timer; urgent_passes turned on in the active window leaves window_changed.
	opened := api.json(http.MethodPost, path, window("team", tq, 0, 30*time.Minute, ""), http.StatusCreated)
	w2 := opened["id"].(string)
	eventually(t, "the start of the window opened from now", func() bool { return workRows(w2) == keepBack })
	start, _ := time.Parse(time.RFC3339, opened["start"].(string))
	end := start.Add(40 * time.Minute)
	changed := func(extra string) string {
		return `{"object":{"type":"team","id":"` + tq + `"},"start":"` + start.Format(time.RFC3339) + `","end":"` +
			end.Format(time.RFC3339) + `"` + extra + `}`
	}
	api.json(http.MethodPut, path+"/"+w2, changed(""), http.StatusOK, "If-Match", `"1"`)
	if got := h.count(t, `SELECT count(*) FROM timers t JOIN maintenance_windows w ON w.id = t.maintenance_window_id
		WHERE w.public_id = '`+w2+`' AND t.kind = 'maintenance_window_end'
		AND t.deadline = '`+end.Format(time.RFC3339)+`'`); got != 1 || timerKinds(w2) != "maintenance_window_end" {
		t.Errorf("the end timer did not move to %s: %q", end, timerKinds(w2))
	}
	api.json(http.MethodPut, path+"/"+w2, changed(`,"urgent_passes":true`), http.StatusOK, "If-Match", `"2"`)
	if got := workRows(w2); got != keepBack+" "+release+"window_changed" {
		t.Errorf("urgent_passes turned on: %s", got)
	}

	// C-34.FR-3, FR-5, AC-2: deleting a Team, a Route and an Integration closes the active window and deletes the
	// planned one of each, in the Audit log; the ended one stays.
	w3 := open("team", tq, time.Hour, 2*time.Hour)
	api.json(http.MethodDelete, "/api/v1/teams/"+tq, "", http.StatusNoContent)
	check := func(object, active, planned string) {
		t.Helper()
		if got := api.json(http.MethodGet, path+"/"+active, "", http.StatusOK)["state"]; got != "ended" {
			t.Errorf("the active window of the %s is %v", object, got)
		}
		if got, rows := timerKinds(active), workRows(active); got != "" ||
			!strings.HasSuffix(rows, release+"window_deleted") {
			t.Errorf("the active window of the %s: timers %q, rows %s", object, got, rows)
		}
		if a := api.do(http.MethodGet, path+"/"+planned, ""); a.status != http.StatusNotFound {
			t.Errorf("the planned window of the %s = %d", object, a.status)
		}
		entries := api.json(http.MethodGet, "/api/v1/audit-log?resource_type=maintenance_window&limit=2", "",
			http.StatusOK)["items"].([]any)
		var got []string
		for _, e := range entries {
			e := e.(map[string]any)
			got = append(got, e["action"].(string)+" "+e["resource_id"].(string)+" "+e["transport"].(string))
		}
		want := "maintenance_window.deleted " + planned + " api,maintenance_window.updated " + active + " api"
		if strings.Join(got, ",") != want {
			t.Errorf("the Audit log of the %s: %v, want %s", object, got, want)
		}
	}
	check("team", w2, w3)
	if got := api.json(http.MethodGet, path+"/"+w1, "", http.StatusOK)["state"]; got != "ended" {
		t.Errorf("the ended window of the Team is %v", got)
	}

	var profiles struct {
		Items []struct {
			Policy json.RawMessage `json:"policy"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	rx := api.json(http.MethodPost, "/api/v1/routes", `{"name":"racks","matchers":[{"label":"team","op":"=",`+
		`"value":"racks"}],"urgent":false,"group_key":["alertname"],"destination_ids":[],"policy":`+
		string(profiles.Items[0].Policy)+`}`, http.StatusCreated)["id"].(string)
	ra, rp := open("route", rx, 0, time.Hour), open("route", rx, time.Hour, 2*time.Hour)
	api.json(http.MethodDelete, "/api/v1/routes/"+rx, "", http.StatusNoContent)
	check("route", ra, rp)

	ix := api.json(http.MethodPost, "/api/v1/integrations", `{"name":"lab","connection_mode":"webhook_only",
		"static_labels":{},"duplicate_window_seconds":45,"heartbeat":{"enabled":false}}`, http.StatusCreated)["id"].(string)
	ia, ip := open("integration", ix, 0, time.Hour), open("integration", ix, time.Hour, 2*time.Hour)
	api.json(http.MethodDelete, "/api/v1/integrations/"+ix, "", http.StatusNoContent)
	check("integration", ia, ip)

	// C-34.FR-3: past retention.audit_log the Leader prunes the ended windows whose release is done, and keeps one whose
	// release row still waits until it is done. No replica claims these rows yet (S-242): their batches are played by
	// deleting them, except those of the first window.
	if got := h.count(t, `SELECT count(*) FROM maintenance_windows`); got != 5 {
		t.Fatalf("%d windows before the pruning, want the 5 ended ones", got)
	}
	h.exec(t, `DELETE FROM open_group_updates WHERE maintenance_window_id IN (SELECT id FROM maintenance_windows
		WHERE public_id <> '`+p+`')`)
	advance(t, r, 367*24*3600)
	eventually(t, "the pruning of the released windows", func() bool {
		return h.count(t, `SELECT count(*) FROM maintenance_windows`) == 1
	})
	if got := workRows(p); got != keepBack+" "+release+"window_ended" {
		t.Errorf("the window whose rows wait: %q", got)
	}
	h.exec(t, `DELETE FROM open_group_updates WHERE maintenance_window_id IS NOT NULL`)
	advance(t, r, 60)
	eventually(t, "the pruning of the window once its rows are done", func() bool {
		return h.count(t, `SELECT count(*) FROM maintenance_windows`) == 0
	})
	if got := h.count(t, `SELECT count(*) FROM open_group_updates WHERE maintenance_window_id IS NOT NULL`) +
		h.count(t, `SELECT count(*) FROM timers WHERE maintenance_window_id IS NOT NULL`); got != 0 {
		t.Errorf("%d work rows and timers of the pruned windows", got)
	}
	if a := api.do(http.MethodGet, path+"/"+p, ""); a.status != http.StatusNotFound {
		t.Errorf("the pruned window = %d %s", a.status, a.body)
	}
}
