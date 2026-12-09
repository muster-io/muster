// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// keepBackEntry is a system entry of the Timeline as the tests of Maintenance windows read it.
type keepBackEntry struct {
	Event       string   `json:"event"`
	SystemEvent string   `json:"system_event"`
	Loudness    string   `json:"loudness"`
	Mentions    []string `json:"mentions"`
	Cause       *string  `json:"cause"`
	Window      *struct {
		ID string `json:"id"`
	} `json:"maintenance_window"`
	Team *struct {
		Slug string `json:"slug"`
	} `json:"team"`
}

// String is event/loudness[/cause][/window][/team].
func (x keepBackEntry) String() string {
	s := x.Event + "/" + x.Loudness
	if x.Cause != nil {
		s += "/" + *x.Cause
	}
	if x.Window != nil {
		s += "/" + x.Window.ID
	}
	if x.Team != nil {
		s += "/" + x.Team.Slug
	}
	return s
}

// TestMaintenanceKeepBack is S-191 against `muster dev`, with E2E_REPLICAS=2 on two replicas: which Alert Groups a
// Maintenance window keeps back at their own moments (C-34.FR-6 to FR-10, FR-13, FR-21, FR-22).
//   - C-34.AC-8, scenario 3: during a window of payments, an Alert Group of payments alone is created kept back, with
//     created and a Quiet maintenance_started naming the window, read with kept_back and its window, listed by the
//     filter kept_back, counted in the window's and the Team's kept_back_count and in
//     muster_maintenance_kept_back_total of its Route; one of payments and analytics is not; an Alert of analytics
//     joining the first releases it with a Loud maintenance_ended, cause team_joined, naming analytics.
//   - C-34.AC-3, AC-15: during a window of a Route, an Alert Group created from a webhook has its Alert on its page and
//     in the Alerts view and is kept back; moving the Route's open Alert Groups to the Default route releases it with
//     the cause moved.
//   - C-34.AC-7, FR-22: during a window of an Integration, an Alert Group whose Alerts all come from it is kept back,
//     and so is the MusterSnapshotTruncated of that Integration, which names it by its integration label; an Alert of
//     another Integration joining it releases it with the cause integration_joined.
//   - C-34.AC-12: a rise to critical of an Alert Group kept back by a window that lets Urgent Alert Groups through
//     releases it, Loud, with the cause urgent; under two overlapping windows of which one does not, the same rise keeps
//     it back; a raised Minimum severity of the Route releases as a rise does.
//   - C-34.AC-11: while kept back, a Snooze that ends makes it firing with snooze_ended and Acknowledge from a Command
//     acknowledges it; its release while acknowledged is Quiet.
func TestMaintenanceKeepBack(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := newMM(t, h, r)
	api := e.api
	const windows = "/api/v1/maintenance-windows"
	var policy json.RawMessage
	var profiles struct {
		Items []struct {
			Policy json.RawMessage `json:"policy"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	policy = profiles.Items[0].Policy
	route := func(name, service, minimum string) string {
		t.Helper()
		return api.json(http.MethodPost, "/api/v1/routes", `{"name":"`+name+`","matchers":[{"label":"service",`+
			`"op":"=","value":"`+service+`"}],"minimum_severity":"`+minimum+`","group_key":["alertname","cluster"],`+
			`"destination_ids":[],"policy":`+string(policy)+`}`, http.StatusCreated)["id"].(string)
	}
	open := func(objectType, id string, urgent bool) string {
		t.Helper()
		now := readClock(t, r).Now.UTC().Truncate(time.Second)
		return api.json(http.MethodPost, windows, `{"object":{"type":"`+objectType+`","id":"`+id+`"},"start":"`+
			now.Format(time.RFC3339)+`","end":"`+now.Add(time.Hour).Format(time.RFC3339)+`","urgent_passes":`+
			strconv.FormatBool(urgent)+`}`, http.StatusCreated)["id"].(string)
	}
	fire := func(group, alertname, name, labels string) {
		t.Helper()
		e.group(group, alertname)
		e.alert(group, name, labels, "")
		e.notify(group, "first notification")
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
	keptBack := func(g string) (bool, []string) {
		t.Helper()
		v := e.alertGroup(g)
		var ids []string
		for _, w := range v["maintenance_windows"].([]any) {
			ids = append(ids, w.(map[string]any)["id"].(string))
		}
		return v["kept_back"].(bool), ids
	}
	keptBackCount := func(path string) float64 {
		t.Helper()
		v := api.json(http.MethodGet, path, "", http.StatusOK)
		if m, ok := v["maintenance"].(map[string]any); ok {
			return m["kept_back_count"].(float64)
		}
		return v["kept_back_count"].(float64)
	}

	// C-34.AC-8, scenario 3: the Team rule.
	payments := api.json(http.MethodPost, "/api/v1/teams", `{"name":"payments","slug":"payments",`+
		`"own_working_hours":false}`, http.StatusCreated)["id"].(string)
	api.json(http.MethodPost, "/api/v1/teams", `{"name":"analytics","slug":"analytics","own_working_hours":false}`,
		http.StatusCreated)
	rp := route("pay", "pay", "none")
	wp := open("team", payments, false)
	fire("pa", "PaymentsAPIDown", "a", `{"service":"pay","cluster":"pa","team":"payments","severity":"warning"}`)
	g := e.groupOf("pa")
	if kept, ids := keptBack(g); !kept || !slices.Equal(ids, []string{wp}) {
		t.Errorf("payments alone: kept back %v by %v", kept, ids)
	}
	if got := system(g); !slices.Equal(got, []string{"maintenance_started/quiet/" + wp}) {
		t.Errorf("payments alone: %v", got)
	}
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/alert-groups?kept_back=true", ""), &page)
	if len(page.Items) != 1 || page.Items[0].ID != g {
		t.Errorf("kept_back=true lists %+v", page.Items)
	}
	if n, m := keptBackCount(windows+"/"+wp), keptBackCount("/api/v1/teams/"+payments); n != 1 || m != 1 {
		t.Errorf("kept_back_count of the window %v, of the Team %v", n, m)
	}
	e.group("sh", "KubePodCrashLooping")
	e.alert("sh", "p", `{"service":"pay","cluster":"sh","team":"payments","severity":"warning"}`, "")
	e.alert("sh", "q", `{"service":"pay","cluster":"sh","team":"analytics","severity":"warning"}`, "")
	e.notify("sh", "first notification")
	if kept, _ := keptBack(e.groupOf("sh")); kept || len(system(e.groupOf("sh"))) != 0 {
		t.Errorf("payments and analytics kept back")
	}
	e.alert("pa", "b", `{"service":"pay","cluster":"pa","team":"analytics","severity":"warning"}`, "")
	e.notify("pa", "another alert")
	if got := system(g); !slices.Equal(got, []string{"maintenance_started/quiet/" + wp,
		"maintenance_ended/loud/team_joined/" + wp + "/analytics"}) {
		t.Errorf("an alert of analytics joined: %v", got)
	}
	if kept, ids := keptBack(g); kept || len(ids) != 0 {
		t.Errorf("released: kept back %v by %v", kept, ids)
	}
	// The replica that processed the Snapshot counted it.
	counted := 0
	for _, x := range h.Replicas {
		if v, err := strconv.Atoi(x.Metric(t, `muster_maintenance_kept_back_total{route="`+rp+`"}`)); err == nil {
			counted += v
		}
	}
	if counted != 1 {
		t.Errorf("muster_maintenance_kept_back_total of the Route = %d", counted)
	}

	// C-34.AC-3, AC-15: the Route rule, and the move to the Default route.
	rd := route("databases", "db", "none")
	wd := open("route", rd, false)
	fire("db", "DiskFull", "a", `{"service":"db","cluster":"db1","severity":"warning"}`)
	gd := e.groupOf("db1")
	if kept, ids := keptBack(gd); !kept || !slices.Equal(ids, []string{wd}) {
		t.Errorf("the route's alert group: kept back %v by %v", kept, ids)
	}
	var events []string
	for _, x := range e.timeline(gd, "&order=asc") {
		if x.Event != "" {
			events = append(events, x.Event)
		}
	}
	if !slices.Equal(events, []string{"created", "maintenance_started"}) {
		t.Errorf("the timeline of the route's alert group %v", events)
	}
	var alerts struct {
		Items []any `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/alert-groups/"+gd+"/alerts", ""), &alerts)
	if len(alerts.Items) != 1 {
		t.Errorf("%d alerts on the page of the kept-back alert group", len(alerts.Items))
	}
	api.json(http.MethodPost, "/api/v1/routes/"+rd+"/move-open-alert-groups", "", http.StatusOK)
	if got := system(gd); !slices.Equal(got, []string{"maintenance_started/quiet/" + wd,
		"maintenance_ended/loud/moved/" + wd}) {
		t.Errorf("moved: %v", got)
	}

	// C-34.AC-7: the Integration rule and the Internal alerts of the Integration.
	route("lab", "lab", "none")
	wi := open("integration", e.integration, false)
	fire("li", "QueueStuck", "a", `{"service":"lab","cluster":"li1","severity":"warning"}`)
	gi := e.groupOf("li1")
	if kept, ids := keptBack(gi); !kept || !slices.Equal(ids, []string{wi}) {
		t.Errorf("an alert of the integration: kept back %v by %v", kept, ids)
	}
	e.group("tr", "PodDown")
	for _, i := range "0123" {
		e.alert("tr", "x"+string(i), `{"service":"none","cluster":"tr`+string(i)+`"}`, "")
	}
	e.notify("tr", "first notification")
	if a := call(t, http.MethodPost, e.fam+"/groups/tr/notify", `{"reason":"repeat interval elapsed","max_alerts":2}`); a.status != http.StatusOK {
		t.Fatalf("truncate = %d %s", a.status, a.body)
	}
	var truncated string
	eventually(t, "MusterSnapshotTruncated of the integration", func() bool {
		truncated = h.text(t, `SELECT coalesce(max(g.public_id), '') FROM alert_groups g
			JOIN alert_group_alerts m ON m.alert_group_id = g.id JOIN alerts a ON a.id = m.alert_id
			WHERE a.labels->>'alertname' = 'MusterSnapshotTruncated'
			AND a.labels->>'integration' = '`+e.integration+`'`)
		return truncated != ""
	})
	if kept, ids := keptBack(truncated); !kept || !slices.Equal(ids, []string{wi}) {
		t.Errorf("MusterSnapshotTruncated of the integration: kept back %v by %v", kept, ids)
	}
	other := api.json(http.MethodPost, "/api/v1/integrations", `{"name":"lab2","connection_mode":"webhook_only",
		"static_labels":{},"duplicate_window_seconds":45,"heartbeat":{"enabled":false}}`, http.StatusCreated)["id"].(string)
	token := api.json(http.MethodPost, "/api/v1/integrations/"+other+"/tokens", `{"name":"lab2"}`,
		http.StatusCreated)["value"].(string)
	e.fake(http.MethodPost, e.fam+"/receivers", `{"name":"lab2","url":"`+r.Ingest+`/api/v1/ingest","token":"`+
		token+`"}`)
	e.fake(http.MethodPut, e.fam+"/groups/l2", `{"receiver":"lab2","route":"{}","labels":{"alertname":"QueueStuck"}}`)
	e.alert("l2", "b", `{"service":"lab","cluster":"li1","severity":"warning"}`, "")
	e.notify("l2", "first notification")
	if got := system(gi); !slices.Equal(got, []string{"maintenance_started/quiet/" + wi,
		"maintenance_ended/loud/integration_joined/" + wi}) {
		t.Errorf("an alert of another integration joined: %v", got)
	}
	// The window of the Integration would keep back every later Alert Group of it: it is closed here.
	api.json(http.MethodPost, windows+"/"+wi+"/end", "", http.StatusOK)

	// C-34.AC-12: Urgent Alert Groups.
	ru := route("urgent", "urg", "none")
	wu := open("route", ru, true)
	fire("u1", "Latency", "a", `{"service":"urg","cluster":"u1","severity":"warning"}`)
	gu := e.groupOf("u1")
	e.alert("u1", "b", `{"service":"urg","cluster":"u1","severity":"critical"}`, "")
	e.notify("u1", "another alert")
	if got := system(gu); !slices.Equal(got, []string{"maintenance_started/quiet/" + wu,
		"maintenance_ended/loud/urgent/" + wu}) {
		t.Errorf("a rise to critical under a window that lets it through: %v", got)
	}
	rh := route("held", "held", "none")
	wh1 := open("route", rh, true)
	wh2 := open("route", rh, false)
	fire("h1", "Latency", "a", `{"service":"held","cluster":"h1","severity":"warning"}`)
	gh := e.groupOf("h1")
	e.alert("h1", "b", `{"service":"held","cluster":"h1","severity":"critical"}`, "")
	e.notify("h1", "another alert")
	if kept, ids := keptBack(gh); !kept || !slices.Equal(ids, []string{wh1, wh2}) || len(system(gh)) != 1 {
		t.Errorf("a rise under two windows, one of which keeps it back: kept back %v by %v, %v", kept, ids,
			system(gh))
	}
	rm := route("minimum", "min", "none")
	wm := open("route", rm, true)
	fire("m1", "Latency", "a", `{"service":"min","cluster":"m1","severity":"warning"}`)
	gm := e.groupOf("m1")
	read := api.do(http.MethodGet, "/api/v1/routes/"+rm, "")
	var full map[string]any
	decode(t, read, &full)
	body := map[string]any{"name": full["name"], "matchers": full["matchers"], "group_key": full["group_key"],
		"destination_ids": full["destination_ids"], "policy": full["policy"], "minimum_severity": "critical"}
	b, _ := json.Marshal(body)
	if a := api.do(http.MethodPut, "/api/v1/routes/"+rm, string(b), "If-Match",
		read.header.Get("ETag")); a.status != http.StatusOK {
		t.Fatalf("raise the minimum severity = %d %s", a.status, a.body)
	}
	eventually(t, "the release by the raised minimum severity", func() bool {
		return slices.Equal(system(gm), []string{"maintenance_started/quiet/" + wm, "maintenance_ended/loud/urgent/" + wm})
	})

	// C-34.AC-11: while kept back by the window of payments, a Snooze ends and Acknowledge acknowledges; the release
	// while acknowledged is Quiet.
	route("status", "st", "none")
	fire("s1", "Backlog", "a", `{"service":"st","cluster":"s1","team":"payments","severity":"warning"}`)
	gs := e.groupOf("s1")
	until := readClock(t, r).Now.Add(5 * time.Minute).UTC().Format(time.RFC3339)
	api.json(http.MethodPost, "/api/v1/alert-groups/"+gs+"/snooze", `{"until":"`+until+`"}`, http.StatusOK)
	advance(t, r, 330)
	eventually(t, "the end of the snooze", func() bool { return e.alertGroup(gs)["status"] == "firing" })
	if got := e.command(gs, "acknowledge"); got != "done" {
		t.Errorf("acknowledge = %s", got)
	}
	events = nil
	for _, x := range e.timeline(gs, "&order=asc") {
		if x.Event != "" {
			events = append(events, x.Event)
		}
	}
	if !slices.Equal(events, []string{"created", "team_joined", "maintenance_started", "snoozed", "snooze_ended",
		"acknowledged"}) {
		t.Errorf("while kept back: %v", events)
	}
	if kept, _ := keptBack(gs); !kept {
		t.Error("no longer kept back after the snooze and the acknowledgement")
	}
	e.alert("s1", "b", `{"service":"st","cluster":"s1","team":"analytics","severity":"warning"}`, "")
	e.notify("s1", "another alert")
	if got := system(gs); !slices.Equal(got, []string{"maintenance_started/quiet/" + wp,
		"maintenance_ended/quiet/team_joined/" + wp + "/analytics"}) {
		t.Errorf("released while acknowledged: %v", got)
	}
	if kept, _ := keptBack(gs); kept || e.alertGroup(gs)["status"] != "acknowledged" {
		t.Errorf("released while acknowledged: still kept back, or %v", e.alertGroup(gs)["status"])
	}
}
