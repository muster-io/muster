// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/devmode"
)

// TestMaintenanceWindowEffects is S-242 against `muster dev`, with E2E_REPLICAS=2 on two replicas: the start, the end,
// the early close, the change and the deletion with its object of a Maintenance window on the Alert Groups it covers,
// walked in batches of the work rows by whichever replica claims each (C-34.FR-5, FR-8, FR-9, FR-13, FR-16, FR-22).
//   - C-34.AC-9, AC-17: a planned window of a Route with more open Alert Groups than one batch starts when the
//     development clock passes its start: each records one Quiet maintenance_started naming it and is counted in
//     muster_maintenance_kept_back_total of the Route; at its end each records one Loud maintenance_ended with the
//     cause window_ended; the start and the end are each logged once across the replicas with the window's
//     public_id, its object and affected_count, and no work row is left.
//   - Overlapping windows: the one closed early leaves its Alert Group kept back by the other, naming it alone, and
//     logs window_closed with nothing released.
//   - C-34.AC-4: a window closed after the Alerts of its Alert Group resolved releases it Quietly with window_closed.
//   - C-34.AC-12: a new window keeps back an Urgent Alert Group; urgent_passes turned on releases it at once with
//     window_changed, which logs nothing, while one that is not Urgent stays; urgent_passes turned off again and an
//     extended end take back nothing, and the one still kept back names the window with its new end, without an entry,
//     once the release row window_changed of the end rendered it again with the alert-group hint on the live stream.
//   - C-34.FR-6, FR-7: the windows of an Integration and of a Team keep back at their start the open Alert Groups with
//     an Alert of it and with the Team among their Teams; deleting the Team closes its window, which releases its Alert
//     Group with window_deleted.
func TestMaintenanceWindowEffects(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := newMM(t, h, r)
	api := e.api
	const windows = "/api/v1/maintenance-windows"
	body := func(objectType, id string, start, end time.Duration, urgent bool) string {
		now := readClock(t, r).Now.UTC().Truncate(time.Second)
		return `{"object":{"type":"` + objectType + `","id":"` + id + `"},"start":"` + now.Add(start).Format(time.RFC3339) +
			`","end":"` + now.Add(end).Format(time.RFC3339) + `","urgent_passes":` + strconv.FormatBool(urgent) + `}`
	}
	open := func(objectType, id string, start, end time.Duration, urgent bool) map[string]any {
		t.Helper()
		return api.json(http.MethodPost, windows, body(objectType, id, start, end, urgent), http.StatusCreated)
	}
	system := func(g string) []string {
		t.Helper()
		var page struct {
			Items []keepBackEntry `json:"items"`
		}
		decode(t, api.do(http.MethodGet, "/api/v1/alert-groups/"+g+"/timeline?kind=system&limit=100&order=asc", ""),
			&page)
		var out []string
		for _, x := range page.Items {
			if strings.HasPrefix(x.Event, "maintenance_") {
				out = append(out, x.String())
			}
		}
		return out
	}
	keptBy := func(g string) []string {
		t.Helper()
		v := e.alertGroup(g)
		ids := []string{}
		for _, w := range v["maintenance_windows"].([]any) {
			ids = append(ids, w.(map[string]any)["id"].(string))
		}
		if v["kept_back"].(bool) != (len(ids) > 0) {
			t.Errorf("%s: kept back %v by %v", g, v["kept_back"], ids)
		}
		return ids
	}
	// logged are the lines of event naming the window, across the replicas.
	logged := func(event, window string) []string {
		var out []string
		for _, x := range h.Replicas {
			for _, l := range strings.Split(x.Output(), "\n") {
				if strings.Contains(l, `"event":"`+event+`"`) && strings.Contains(l, `"window":"`+window+`"`) {
					out = append(out, l)
				}
			}
		}
		return out
	}
	done := func(window string) bool {
		return h.count(t, `SELECT count(*) FROM open_group_updates u JOIN maintenance_windows w
			ON w.id = u.maintenance_window_id WHERE w.public_id = '`+window+`'`) == 0
	}
	entries := func(route, event, extra string) int64 {
		return h.count(t, `SELECT count(*) FROM timeline_entries x JOIN alert_groups g ON g.id = x.alert_group_id
			JOIN routes r ON r.id = g.route_id WHERE r.public_id = '`+route+`' AND x.system_event = '`+event+`'`+extra)
	}

	// C-34.AC-9, AC-17: a planned window over more open Alert Groups than one batch.
	bulk := e.route("bulk", "bulk", []string{}, nil)
	e.group("bulk", "Bulk")
	const many = 51
	for i := range many {
		e.alert("bulk", strconv.Itoa(i), fmt.Sprintf(`{"team":"bulk","cluster":"b%d","severity":"warning"}`, i), "")
	}
	e.notify("bulk", "first notification")
	if n := h.count(t, `SELECT count(*) FROM alert_groups g JOIN routes r ON r.id = g.route_id
		WHERE r.public_id = '`+bulk+`' AND g.status = 'firing'`); n != many {
		t.Fatalf("%d open alert groups of the route", n)
	}
	wb := open("route", bulk, 5*time.Minute, 30*time.Minute, false)["id"].(string)
	advance(t, r, 330)
	eventually(t, "the start of the window over its alert groups", func() bool {
		return done(wb) && len(logged("maintenance_window_started", wb)) > 0
	})
	if n := entries(bulk, "maintenance_started", ` AND x.loudness = 'quiet'`); n != many {
		t.Errorf("%d maintenance_started at the start", n)
	}
	if n := h.count(t, `SELECT count(*) FROM alert_groups g JOIN routes r ON r.id = g.route_id
		WHERE r.public_id = '`+bulk+`' AND g.kept_back`); n != many {
		t.Errorf("%d alert groups kept back", n)
	}
	if got := logged("maintenance_window_started", wb); len(got) != 1 || !strings.Contains(got[0],
		`"object_type":"route","object":"`+bulk+`","affected_count":51`) {
		t.Errorf("the start logged %v", got)
	}
	counted := 0
	for _, x := range h.Replicas {
		if v, err := strconv.Atoi(x.Metric(t, `muster_maintenance_kept_back_total{route="`+bulk+`"}`)); err == nil {
			counted += v
		}
	}
	if counted != many {
		t.Errorf("muster_maintenance_kept_back_total of the route = %d", counted)
	}

	// Overlapping windows on another Route: the one closed early leaves the other keeping its Alert Group back.
	over := e.route("over", "over", []string{}, nil)
	e.group("ov", "Overlap")
	e.alert("ov", "a", `{"team":"over","cluster":"ov1","severity":"warning"}`, "")
	e.notify("ov", "first notification")
	gov := e.groupOf("ov1")
	w1 := open("route", over, 0, 10*time.Minute, false)["id"].(string)
	w2 := open("route", over, 0, 20*time.Minute, false)["id"].(string)
	eventually(t, "the starts of the overlapping windows", func() bool {
		return done(w1) && done(w2) && slices.Equal(keptBy(gov), []string{w1, w2})
	})
	if got := system(gov); len(got) != 1 || !strings.HasPrefix(got[0], "maintenance_started/quiet/") {
		t.Errorf("the overlapping windows started: %v", got)
	}
	api.json(http.MethodPost, windows+"/"+w1+"/end", "", http.StatusOK)
	eventually(t, "the early close of the first window", func() bool {
		return done(w1) && len(logged("maintenance_window_ended", w1)) > 0
	})
	if got := keptBy(gov); !slices.Equal(got, []string{w2}) || len(system(gov)) != 1 {
		t.Errorf("after the first closed: kept back by %v, %v", got, system(gov))
	}
	if got := logged("maintenance_window_ended", w1); len(got) != 1 ||
		!strings.Contains(got[0], `"cause":"window_closed","affected_count":0`) {
		t.Errorf("the early close logged %v", got)
	}

	// C-34.AC-4: closed early after the Alerts of its Alert Group resolved.
	res := e.route("resolving", "resolving", []string{}, nil)
	e.group("rs", "Resolving")
	e.alert("rs", "a", `{"team":"resolving","cluster":"rs1","severity":"warning"}`, "")
	e.notify("rs", "first notification")
	grs := e.groupOf("rs1")
	wr := open("route", res, 0, 30*time.Minute, false)["id"].(string)
	eventually(t, "the start of the window of the resolving group", func() bool { return len(keptBy(grs)) == 1 })
	e.alert("rs", "a", `{"team":"resolving","cluster":"rs1","severity":"warning"}`, `,"status":"resolved"`)
	e.notify("rs", "resolved")
	api.json(http.MethodPost, windows+"/"+wr+"/end", "", http.StatusOK)
	eventually(t, "the release after the alerts resolved", func() bool { return done(wr) && len(keptBy(grs)) == 0 })
	if got := system(grs); !slices.Equal(got, []string{"maintenance_started/quiet/" + wr,
		"maintenance_ended/quiet/window_closed/" + wr}) {
		t.Errorf("closed after the alerts resolved: %v", got)
	}

	// C-34.AC-12: Urgent Alert Groups and urgent_passes.
	urg := e.route("urgent", "urgent", []string{}, nil)
	e.group("ug", "Latency")
	e.alert("ug", "a", `{"team":"urgent","cluster":"u1","severity":"critical"}`, "")
	e.alert("ug", "b", `{"team":"urgent","cluster":"u2","severity":"warning"}`, "")
	e.notify("ug", "first notification")
	gu, gw := e.groupOf("u1"), e.groupOf("u2")
	opened := open("route", urg, 0, 30*time.Minute, false)
	wu := opened["id"].(string)
	eventually(t, "the start over the urgent group", func() bool { return done(wu) && len(keptBy(gu)) == 1 })
	change := func(urgent bool, end string, version int) {
		t.Helper()
		api.json(http.MethodPut, windows+"/"+wu, `{"object":{"type":"route","id":"`+urg+`"},"start":"`+
			opened["start"].(string)+`","end":"`+end+`","urgent_passes":`+strconv.FormatBool(urgent)+`}`,
			http.StatusOK, "If-Match", `"`+strconv.Itoa(version)+`"`)
	}
	change(true, opened["end"].(string), 1)
	eventually(t, "the release of the urgent group", func() bool { return done(wu) && len(keptBy(gu)) == 0 })
	if got := system(gu); !slices.Equal(got, []string{"maintenance_started/quiet/" + wu,
		"maintenance_ended/loud/window_changed/" + wu}) || len(keptBy(gw)) != 1 {
		t.Errorf("urgent_passes turned on: %v, the warning one kept back by %v", got, keptBy(gw))
	}
	end, _ := time.Parse(time.RFC3339, opened["end"].(string))
	extended := end.Add(time.Hour).Format(time.RFC3339)
	watcher := newAgent(t, r.App)
	if a := watcher.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	sse := openStream(t, watcher)
	eventually(t, "the live-updates stream", func() bool { return sse.first() != "" })
	change(false, extended, 2)
	eventually(t, "the release row window_changed of the extended end and the hint of the one kept back", func() bool {
		return done(wu) && slices.Contains(sse.hints(), `{"type":"alert-group","id":"`+gw+`"}`)
	})
	sse.cancel()
	ws := e.alertGroup(gw)["maintenance_windows"].([]any)
	if got := system(gu); len(got) != 2 || len(keptBy(gu)) != 0 || len(system(gw)) != 1 || len(ws) != 1 ||
		ws[0].(map[string]any)["end"] != extended || len(logged("maintenance_window_ended", wu)) != 0 {
		t.Errorf("urgent_passes turned off and the end extended: %v, the warning one %v kept back by %v", got,
			system(gw), ws)
	}

	// C-34.FR-6: the window of an Integration keeps back at its start the open Alert Groups with an Alert of it.
	other := api.json(http.MethodPost, "/api/v1/integrations", `{"name":"lab2","connection_mode":"webhook_only",
		"static_labels":{},"duplicate_window_seconds":45,"heartbeat":{"enabled":false}}`, http.StatusCreated)["id"].(string)
	token := api.json(http.MethodPost, "/api/v1/integrations/"+other+"/tokens", `{"name":"lab2"}`,
		http.StatusCreated)["value"].(string)
	e.fake(http.MethodPost, e.fam+"/receivers", `{"name":"lab2","url":"`+r.Ingest+`/api/v1/ingest","token":"`+token+`"}`)
	e.route("second", "second", []string{}, nil)
	e.fake(http.MethodPut, e.fam+"/groups/l2", `{"receiver":"lab2","route":"{}","labels":{"alertname":"QueueStuck"}}`)
	e.alert("l2", "a", `{"team":"second","cluster":"l21","severity":"warning"}`, "")
	e.notify("l2", "first notification")
	gl := h.text(t, `SELECT g.public_id FROM alert_groups g JOIN alert_group_alerts m ON m.alert_group_id = g.id
		JOIN alerts a ON a.id = m.alert_id WHERE a.labels->>'cluster' = 'l21'`)
	wi := open("integration", other, 0, 30*time.Minute, false)["id"].(string)
	eventually(t, "the start of the window of the integration", func() bool {
		return done(wi) && len(logged("maintenance_window_started", wi)) > 0
	})
	if got := keptBy(gl); !slices.Equal(got, []string{wi}) {
		t.Errorf("the alert group of the integration kept back by %v", got)
	}
	if got := logged("maintenance_window_started", wi); len(got) != 1 ||
		!strings.Contains(got[0], `"object_type":"integration","object":"`+other+`","affected_count":1`) {
		t.Errorf("the start of the integration's window logged %v", got)
	}

	// C-34.FR-7, FR-3: the window of a Team keeps back at its start the Alert Groups with the Team; deleting the Team
	// closes it, which releases them with window_deleted.
	team := api.json(http.MethodPost, "/api/v1/teams", `{"name":"payments","slug":"payments","own_working_hours":false}`,
		http.StatusCreated)["id"].(string)
	e.route("pay", "payments", []string{}, nil)
	e.group("pa", "PaymentsAPIDown")
	e.alert("pa", "a", `{"team":"payments","cluster":"pa1","severity":"warning"}`, "")
	e.notify("pa", "first notification")
	gp := e.groupOf("pa1")
	wt := open("team", team, 0, 30*time.Minute, false)["id"].(string)
	eventually(t, "the start of the window of the team", func() bool {
		return done(wt) && len(logged("maintenance_window_started", wt)) > 0
	})
	if got := keptBy(gp); !slices.Equal(got, []string{wt}) {
		t.Errorf("the alert group of the team kept back by %v", got)
	}
	api.json(http.MethodDelete, "/api/v1/teams/"+team, "", http.StatusNoContent)
	eventually(t, "the release by the deletion of the team", func() bool { return done(wt) && len(keptBy(gp)) == 0 })
	if got := system(gp); !slices.Equal(got, []string{"maintenance_started/quiet/" + wt,
		"maintenance_ended/loud/window_deleted/" + wt}) {
		t.Errorf("the team deleted: %v", got)
	}
	if got := logged("maintenance_window_ended", wt); len(got) != 1 ||
		!strings.Contains(got[0], `"object_type":"team","object":"`+team+`","cause":"window_deleted","affected_count":1`) {
		t.Errorf("the deletion logged %v", got)
	}

	// C-34.AC-9: the planned window of the Route ends; so does the second overlapping one.
	advance(t, r, 1500)
	eventually(t, "the end of the window over its alert groups", func() bool {
		return done(wb) && done(w2) && len(logged("maintenance_window_ended", wb)) > 0
	})
	if n := entries(bulk, "maintenance_ended", ` AND x.loudness = 'loud' AND x.cause = 'window_ended'`); n != many {
		t.Errorf("%d maintenance_ended at the end", n)
	}
	if n := entries(bulk, "maintenance_started", ""); n != many {
		t.Errorf("%d maintenance_started after the end", n)
	}
	if got := logged("maintenance_window_ended", wb); len(got) != 1 ||
		!strings.Contains(got[0], `"cause":"window_ended","affected_count":51`) {
		t.Errorf("the end logged %v", got)
	}
	if got := system(gov); len(got) != 2 || got[1] != "maintenance_ended/loud/window_ended/"+w2 || len(keptBy(gov)) != 0 {
		t.Errorf("the second overlapping window ended: %v", got)
	}
	if n := h.count(t, `SELECT count(*) FROM open_group_updates WHERE maintenance_window_id IS NOT NULL`); n != 0 {
		t.Errorf("%d work rows of the windows left", n)
	}
}
