// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/devmode"
)

// TestAttachDetach is S-202 against `muster dev`, on the setup of scenario 1 of C-37: #A PostgresPrimaryDown fires on
// the Route databases and #B CheckoutLatencyHigh and #C PaymentsErrorRate on the Route payments. Ivan, a Responder,
// attaches #B to #A through the API: #B answers attached_to #A with allowed_commands add_note and detach, #A counts one
// attached Alert Group and is offered no Attach, #B records the Quiet attached naming #A and #A alert_group_attached
// naming #B, with Ivan and the Transport api, and one Audit log entry alert_group.attached names both (C-37.AC-1). The
// refusals of C-37.FR-2 answer 409 with their codes, a pair of failed checks the first, main_is_attached naming the main
// Alert Group to attach to instead, a Viewer 403 on both operations, an unknown main Alert Group 404 and the Detach of
// an Alert Group not attached not_attached (C-37.AC-4); an Attach to #A acknowledged by Ivan takes his acknowledgement,
// and its Detach keeps it (C-37.AC-6); a Service account attaches; with alert_group.attach_max (100) Alert Groups
// attached to #A the next is refused with attach_limit_reached (C-37.AC-11); and two Attaches that cross end with one
// succeeding (C-37.FR-3). Every pair of checks is the unit test's (TestAttachRefusals); the pairs here are those whose
// states exist without the following of S-203.
func TestAttachDetach(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	admin := newAgent(t, r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	perms, _ := json.Marshal(admin.json(http.MethodGet, "/api/v1/me", "", http.StatusOK)["permissions"])
	if !strings.Contains(string(perms), `"alert-groups:attach"`) {
		t.Fatalf("the Admin lacks alert-groups:attach: %s", perms)
	}
	adminPAT := patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"attach","permissions":`+string(perms)+`}`, http.StatusCreated)["value"].(string)}

	// Ivan, a Responder, with his own Personal access token, and two Service accounts: robot, a Responder, and
	// watcher, a Viewer.
	created := admin.json(http.MethodPost, "/api/v1/users", `{"name":"Ivan","login":"ivan","role":"responder"}`,
		http.StatusCreated)
	link, _ := url.Parse(created["password_setup_link"].(map[string]any)["url"].(string))
	setup, _ := strings.CutPrefix(link.Fragment, "token=")
	if a := admin.do(http.MethodPost, "/api/v1/password-setups", `{"token":"`+setup+`","password":"ivan-password-1"}`); a.status !=
		http.StatusNoContent {
		t.Fatalf("password setup = %d %s", a.status, a.body)
	}
	ivanSession := newAgent(t, r.App)
	if a := ivanSession.signIn("ivan", "ivan-password-1"); a.status != http.StatusCreated {
		t.Fatalf("ivan = %d %s", a.status, a.body)
	}
	ivanPerms, _ := json.Marshal(ivanSession.json(http.MethodGet, "/api/v1/me", "", http.StatusOK)["permissions"])
	if !strings.Contains(string(ivanPerms), `"alert-groups:attach"`) {
		t.Fatalf("a Responder lacks alert-groups:attach: %s", ivanPerms)
	}
	ivanToken := ivanSession.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"ivan","permissions":`+string(ivanPerms)+`}`, http.StatusCreated)["value"].(string)
	ivan := patClient{t: t, base: r.App, token: ivanToken}
	account := func(name, role string) patClient {
		id := admin.json(http.MethodPost, "/api/v1/service-accounts", `{"name":"`+name+`","role":"`+role+`"}`,
			http.StatusCreated)["id"].(string)
		return patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/service-accounts/"+id+
			"/tokens", `{"name":"`+name+`"}`, http.StatusCreated)["value"].(string)}
	}
	robot, viewer := account("robot", "responder"), account("watcher", "viewer")

	// The Integration, the Routes databases and payments, and the Alerts of scenario 1.
	fam := h.Fakes.Alertmanager + "/_fake"
	register := func(name string) string {
		t.Helper()
		in := admin.json(http.MethodPost, "/api/v1/integrations", `{"name":"`+name+`","connection_mode":"webhook_only",
			"static_labels":{},"duplicate_window_seconds":45,"heartbeat":{"enabled":false}}`, http.StatusCreated)
		intID := in["id"].(string)
		intToken := admin.json(http.MethodPost, "/api/v1/integrations/"+intID+"/tokens", `{"name":"attach"}`,
			http.StatusCreated)["value"].(string)
		if a := call(t, http.MethodPost, fam+"/receivers", `{"name":"`+name+`","url":"`+r.Ingest+`/api/v1/ingest",`+
			`"token":"`+intToken+`"}`); a.status != http.StatusNoContent {
			t.Fatalf("register %s = %d", name, a.status)
		}
		return intID
	}
	intID := register("attach")
	var profiles struct {
		Items []struct {
			Policy json.RawMessage `json:"policy"`
		} `json:"items"`
	}
	decode(t, admin.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	for _, rt := range [][2]string{{"databases", "db"}, {"payments", "pay"}} {
		admin.json(http.MethodPost, "/api/v1/routes", `{"name":"`+rt[0]+`","matchers":[{"label":"team","op":"=",`+
			`"value":"`+rt[1]+`"}],"urgent":false,"group_key":["alertname","cluster"],"destination_ids":[],`+
			`"policy":`+string(profiles.Items[0].Policy)+`}`, http.StatusCreated)
	}
	put := func(path, body string) {
		t.Helper()
		if a := call(t, http.MethodPut, fam+path, body); a.status/100 != 2 {
			t.Fatalf("PUT %s = %d %s", path, a.status, a.body)
		}
	}
	processed := func() int64 {
		return h.count(t, `SELECT count(*) FROM stored_snapshots WHERE state <> 'pending'`)
	}
	notify := func() {
		t.Helper()
		before := processed()
		if a := call(t, http.MethodPost, fam+"/groups/a1/notify", `{"reason":"attach"}`); a.status != http.StatusOK {
			t.Fatalf("notify = %d %s", a.status, a.body)
		}
		eventually(t, "the snapshot to be processed", func() bool { return processed() > before })
	}
	put("/groups/a1", `{"receiver":"attach","route":"{}","labels":{}}`)
	alert := func(name, team, cluster string) {
		put("/groups/a1/alerts/"+name+"-"+cluster, `{"labels":{"alertname":"`+name+`","team":"`+team+
			`","cluster":"`+cluster+`","severity":"warning"}}`)
	}
	alert("PostgresPrimaryDown", "db", "db1")
	alert("CheckoutLatencyHigh", "pay", "c1")
	alert("PaymentsErrorRate", "pay", "c1")
	alert("PodCrashLooping", "pay", "c2")
	for _, c := range []string{"r1", "r2", "x1"} {
		alert("Spare", "pay", c)
	}
	notify()
	findIn := func(intID, name, cluster string) (string, float64) {
		t.Helper()
		items := adminPAT.json(http.MethodGet, "/api/v1/integrations/"+intID+"/alerts?"+url.Values{"label": {
			`alertname="` + name + `"`, `cluster="` + cluster + `"`}}.Encode(), "", http.StatusOK)["items"].([]any)
		if len(items) == 0 {
			t.Fatalf("no alert %s of %s", name, cluster)
		}
		g := items[0].(map[string]any)["alert_group"].(map[string]any)
		return g["id"].(string), g["number"].(float64)
	}
	groupOf := func(name, cluster string) (string, float64) { return findIn(intID, name, cluster) }
	a, na := groupOf("PostgresPrimaryDown", "db1")
	b, nb := groupOf("CheckoutLatencyHigh", "c1")
	c, _ := groupOf("PaymentsErrorRate", "c1")
	d, _ := groupOf("PodCrashLooping", "c2")
	r1, _ := groupOf("Spare", "r1")
	r2, _ := groupOf("Spare", "r2")
	x1, _ := groupOf("Spare", "x1")
	attach := func(as patClient, id, main string, want int) map[string]any {
		t.Helper()
		return as.json(http.MethodPost, "/api/v1/alert-groups/"+id+"/attach", `{"main_alert_group_id":"`+main+`"}`,
			want)
	}
	read := func(id string) map[string]any {
		t.Helper()
		return adminPAT.json(http.MethodGet, "/api/v1/alert-groups/"+id, "", http.StatusOK)
	}
	last := func(id, kind string) map[string]any {
		t.Helper()
		items := adminPAT.json(http.MethodGet, "/api/v1/alert-groups/"+id+"/timeline?kind="+kind+"&limit=1", "",
			http.StatusOK)["items"].([]any)
		if len(items) == 0 {
			t.Fatalf("no %s entry of %s", kind, id)
		}
		return items[0].(map[string]any)
	}

	checkList := func(ids ...string) {
		t.Helper()
		items := adminPAT.json(http.MethodGet, "/api/v1/alert-groups?limit=100", "", http.StatusOK)["items"].([]any)
		rows := map[string]map[string]any{}
		for _, item := range items {
			row := item.(map[string]any)
			rows[row["id"].(string)] = row
		}
		for _, id := range ids {
			want := read(id)
			for _, field := range []string{"attached_to", "attached_count", "allowed_commands"} {
				got, ok := rows[id][field]
				if !ok || !reflect.DeepEqual(got, want[field]) {
					t.Errorf("list %s.%s = %v, want %v", id, field, got, want[field])
				}
			}
		}
	}

	// C-37.AC-1: #B attached to #A across Routes.
	out := attach(ivan, b, a, http.StatusOK)["alert_group"].(map[string]any)
	to, _ := out["attached_to"].(map[string]any)
	if out["number"] != nb || to == nil || to["number"] != na || to["title"] != "PostgresPrimaryDown" ||
		fmt.Sprint(out["allowed_commands"]) != "[add_note detach]" {
		t.Fatalf("attach = %v", out)
	}
	if main := read(a); main["attached_count"] != float64(1) || strings.Contains(fmt.Sprint(main["allowed_commands"]),
		"attach") {
		t.Errorf("the main alert group = %v %v", main["attached_count"], main["allowed_commands"])
	}
	e := last(b, "status")
	m, _ := e["main_alert_group"].(map[string]any)
	actor, _ := e["actor"].(map[string]any)
	if e["event"] != "attached" || e["loudness"] != "quiet" || fmt.Sprint(e["mentions"]) != "[]" || m == nil ||
		m["number"] != na || actor["transport"] != "api" || actor["name"] != "Ivan" {
		t.Errorf("attached = %v", e)
	}
	e = last(a, "system")
	o, _ := e["attached_alert_group"].(map[string]any)
	if e["event"] != "alert_group_attached" || e["system_event"] != "alert_group_attached" || o == nil ||
		o["number"] != nb || e["loudness"] != "quiet" {
		t.Errorf("alert_group_attached = %v", e)
	}
	entries := adminPAT.json(http.MethodGet, "/api/v1/audit-log?action=alert_group.attached&limit=10", "",
		http.StatusOK)["items"].([]any)
	if len(entries) != 1 || !strings.Contains(fmt.Sprint(entries[0]), a) || !strings.Contains(fmt.Sprint(entries[0]), b) {
		t.Errorf("audit log = %v", entries)
	}

	checkList(a, b)

	// C-37.AC-4 and C-37.FR-2: the refusals, one check and pairs of checks, the first in the order of FR-2.
	adminPAT.json(http.MethodPost, "/api/v1/alert-groups/"+r1+"/resolve", `{}`, http.StatusOK)
	adminPAT.json(http.MethodPost, "/api/v1/alert-groups/"+r2+"/resolve", `{}`, http.StatusOK)
	refused := func(id, main, code string) map[string]any {
		t.Helper()
		p := attach(ivan, id, main, http.StatusConflict)
		if p["code"] != code || p["type"] != "https://muster-io.github.io/muster/problems/command-refused" {
			t.Errorf("attach %s to %s = %v, want %s", id, main, p, code)
		}
		return p
	}
	refused(a, a, "attach_to_itself")
	refused(r1, x1, "already_resolved")
	refused(b, x1, "already_attached")
	refused(a, x1, "has_attached_alert_groups")
	refused(x1, r1, "main_resolved")
	p := refused(d, b, "main_is_attached")
	if rel, _ := p["related_alert_group"].(map[string]any); rel == nil || rel["number"] != na || rel["id"] != a ||
		!strings.Contains(fmt.Sprint(p["detail"]), fmt.Sprintf("attach to #%d instead", int(na))) {
		t.Errorf("main_is_attached names %v: %v", p["related_alert_group"], p["detail"])
	}
	for _, pair := range [][3]string{
		{r1, r1, "attach_to_itself"}, {b, b, "attach_to_itself"}, {a, a, "attach_to_itself"},
		{r1, r2, "already_resolved"}, {r1, b, "already_resolved"}, {r1, a, "already_resolved"},
		{b, r1, "already_attached"}, {b, c, "already_attached"},
		{a, r1, "has_attached_alert_groups"}, {a, b, "has_attached_alert_groups"},
	} {
		refused(pair[0], pair[1], pair[2])
	}
	if nf := attach(ivan, c, "AG0000000000ZZ", http.StatusNotFound); nf["type"] !=
		"https://muster-io.github.io/muster/problems/not-found" {
		t.Errorf("an unknown main alert group = %v", nf)
	}
	for _, path := range []string{"/attach", "/detach"} {
		if ans := viewer.do(http.MethodPost, "/api/v1/alert-groups/"+c+path, `{"main_alert_group_id":"`+a+`"}`); ans.status !=
			http.StatusForbidden || !strings.Contains(string(ans.body), "alert-groups:attach") {
			t.Errorf("viewer %s = %d %s", path, ans.status, ans.body)
		}
	}
	if p := ivan.json(http.MethodPost, "/api/v1/alert-groups/"+c+"/detach", "", http.StatusConflict); p["code"] !=
		"not_attached" {
		t.Errorf("detach of a lone alert group = %v", p)
	}

	// C-37.AC-6: #A acknowledged by Ivan; #C attached takes his acknowledgement, and its Detach keeps it.
	ivan.json(http.MethodPost, "/api/v1/alert-groups/"+a+"/acknowledge", "", http.StatusOK)
	out = attach(ivan, c, a, http.StatusOK)["alert_group"].(map[string]any)
	if owner, _ := out["owner"].(map[string]any); out["status"] != "acknowledged" || owner == nil || owner["name"] != "Ivan" {
		t.Errorf("attach to an acknowledged main = %v", out)
	}
	out = ivan.json(http.MethodPost, "/api/v1/alert-groups/"+c+"/detach", "", http.StatusOK)["alert_group"].(map[string]any)
	if owner, _ := out["owner"].(map[string]any); out["status"] != "acknowledged" || owner == nil ||
		owner["name"] != "Ivan" || out["attached_to"] != nil {
		t.Errorf("detach = %v", out)
	}
	if e := last(c, "status"); e["event"] != "detached" || e["to_status"] != "acknowledged" {
		t.Errorf("detached = %v", e)
	}
	if e := last(a, "system"); e["event"] != "alert_group_detached" {
		t.Errorf("alert_group_detached = %v", e)
	}

	checkList(a, b, c)

	// A different Integration and Route: after Detach the Alert Group keeps the Snooze end and its own Alert.
	otherID := register("attach-other")
	put("/groups/a2", `{"receiver":"attach-other","route":"{}","labels":{}}`)
	put("/groups/a2/alerts/other", `{"labels":{"alertname":"OtherDatabase","team":"db","cluster":"other","severity":"warning"}}`)
	before := processed()
	if a := call(t, http.MethodPost, fam+"/groups/a2/notify", `{"reason":"attach"}`); a.status != http.StatusOK {
		t.Fatalf("notify the other Integration = %d", a.status)
	}
	eventually(t, "the other Integration's Snapshot", func() bool { return processed() > before })
	other, _ := findIn(otherID, "OtherDatabase", "other")
	until := readClock(t, r).Now.Add(time.Hour).UTC().Format(time.RFC3339)
	ivan.json(http.MethodPost, "/api/v1/alert-groups/"+other+"/snooze", `{"until":"`+until+`"}`, http.StatusOK)
	ownAlerts := func() []any {
		return adminPAT.json(http.MethodGet, "/api/v1/alert-groups/"+d+"/alerts", "", http.StatusOK)["items"].([]any)
	}
	own := ownAlerts()
	attached := attach(ivan, d, other, http.StatusOK)["alert_group"].(map[string]any)
	checkList(other, d)
	detached := ivan.json(http.MethodPost, "/api/v1/alert-groups/"+d+"/detach", "", http.StatusOK)["alert_group"].(map[string]any)
	for _, group := range []map[string]any{attached, detached} {
		if group["status"] != "snoozed" || group["snooze_until"] != until {
			t.Errorf("status %v, snooze_until %v, want snoozed until %s", group["status"], group["snooze_until"], until)
		}
	}
	if left := ownAlerts(); detached["attached_to"] != nil || len(own) != 1 || len(left) != 1 ||
		own[0].(map[string]any)["fingerprint"] != left[0].(map[string]any)["fingerprint"] {
		t.Errorf("detach of %s: attached to %v, Alerts before %v and after %v", d, detached["attached_to"], own, left)
	}
	checkList(other, d)

	// A Service account attaches and detaches.
	attach(robot, x1, a, http.StatusOK)
	if e := last(x1, "status"); e["event"] != "attached" || e["actor"].(map[string]any)["kind"] != "service_account" {
		t.Errorf("the robot's attach = %v", e)
	}
	robot.json(http.MethodPost, "/api/v1/alert-groups/"+x1+"/detach", "", http.StatusOK)

	// C-37.AC-11: 99 more firing Alert Groups attached to #A make 100 with #B; the next is refused. A token may send
	// api.rate_limit — 20 requests per second, bursts of 100 — so the 100 Alert Groups are found with one read of a page,
	// and Ivan attaches them in his web session, which the limit does not count, whatever the speed of the host.
	for i := range 100 {
		alert("Limit", "pay", fmt.Sprintf("l%03d", i))
	}
	notify()
	var page struct {
		Items []struct {
			Labels map[string]string `json:"labels"`
			Group  struct {
				ID string `json:"id"`
			} `json:"alert_group"`
		} `json:"items"`
	}
	decode(t, adminPAT.do(http.MethodGet, "/api/v1/integrations/"+intID+"/alerts?"+url.Values{
		"label": {`alertname="Limit"`}, "limit": {"200"}}.Encode(), ""), &page)
	byCluster := map[string]string{}
	for _, it := range page.Items {
		byCluster[it.Labels["cluster"]] = it.Group.ID
	}
	var limit []string
	for i := range 100 {
		id := byCluster[fmt.Sprintf("l%03d", i)]
		if id == "" {
			t.Fatalf("no alert group of Limit l%03d in %d items", i, len(page.Items))
		}
		limit = append(limit, id)
	}
	for _, id := range limit[:99] {
		ivanSession.json(http.MethodPost, "/api/v1/alert-groups/"+id+"/attach", `{"main_alert_group_id":"`+a+`"}`,
			http.StatusOK)
	}
	if main := read(a); main["attached_count"] != float64(100) {
		t.Fatalf("attached to the main alert group: %v", main["attached_count"])
	}
	refused(limit[99], a, "attach_limit_reached")
	if n := h.count(t, `SELECT count(*) FROM alert_groups WHERE attached_to_id = (SELECT id FROM alert_groups
		WHERE public_id = '`+a+`')`); n != 100 {
		t.Errorf("%d attached in the database", n)
	}

	// C-37.FR-3: two Attaches that cross end with one succeeding, run after run.
	for run := range 5 {
		alert("Cross", "db", fmt.Sprintf("p%d", run))
		alert("Cross", "pay", fmt.Sprintf("q%d", run))
		notify()
		ga, _ := groupOf("Cross", fmt.Sprintf("p%d", run))
		gb, _ := groupOf("Cross", fmt.Sprintf("q%d", run))
		var wg sync.WaitGroup
		statuses := make([]int, 2)
		for i, pair := range [][2]string{{ga, gb}, {gb, ga}} {
			wg.Go(func() { statuses[i] = post(t, r.App, ivanToken, pair[0], pair[1]) })
		}
		wg.Wait()
		one := (statuses[0] == http.StatusOK && statuses[1] == http.StatusConflict) ||
			(statuses[1] == http.StatusOK && statuses[0] == http.StatusConflict)
		if !one {
			t.Fatalf("run %d: crossing attaches = %v", run, statuses)
		}
	}
}

// post sends an Attach of id to main with the token, safe to call from a goroutine, and returns the status; 0 when the
// request failed.
func post(t *testing.T, base, token, id, main string) int {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/api/v1/alert-groups/"+id+"/attach",
		strings.NewReader(`{"main_alert_group_id":"`+main+`"}`))
	if err != nil {
		return 0
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := noFollow.Do(req)
	if err != nil {
		return 0
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode
}
