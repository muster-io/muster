// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/devmode"
)

// attachItem is an item of listAlertGroups as the checks of S-206 read it.
type attachItem struct {
	ID         string                `json:"id"`
	Number     int                   `json:"number"`
	Status     string                `json:"status"`
	Route      struct{ Name string } `json:"route"`
	Firing     int                   `json:"firing_alert_count"`
	Resolved   int                   `json:"resolved_alert_count"`
	AttachedTo *struct {
		ID     string `json:"id"`
		Number int    `json:"number"`
		Title  string `json:"title"`
	} `json:"attached_to"`
	AttachedCount int `json:"attached_count"`
	ResolvedWith  *struct {
		Number int `json:"number"`
	} `json:"resolved_with"`
	Allowed []string `json:"allowed_commands"`
}

// TestAttachAPI is S-206 against `muster dev`, on the setup of scenario 1 of C-37: #A PostgresPrimaryDown on the Route
// databases, acknowledged by Ivan, and #B CheckoutLatencyHigh, #C PaymentsErrorRate, #D (resolved) and #E on the Route
// payments, both Routes with an outgoing webhook Destination in events mode on the fake receiver. A bulk Attach of #B,
// #D and #C to #A attaches two and refuses #D with already_resolved (C-37.AC-11); the list filters attached=only, none
// and attached_to, with every other filter at once and by cursor, the counts, the items' attached_to, attached_count
// and allowed_commands (C-37.FR-13); the Alerts of #A list its own and then those of #B and #C, unless
// include_attached is false (C-37.FR-12); a bulk Acknowledge of #B and #E refuses #B with alert_group_attached
// (C-37.AC-4); with alert_group.attach_max reached a bulk Attach refuses the rest with attach_limit_reached; after a
// Takeover of #A, a Detach of #C and the resolve of #A, the fake receiver got each event of Attach and Detach one to one
// with the Timeline, Quiet, with attached_to as the Alert Group is after the change (C-37.FR-15, C-37.AC-9). On the
// Routes stats-db and stats-pay, whose chain Pages Ivan, #M is acknowledged by Ivan and #W, #L and #O attached to it;
// #L is detached and resolved by Ivan, #O's Alert resolves while attached, and Ivan resolves #M, which resolves #W:
// every read of the statistics counts #M, #L and #O and not #W, and Ivan's acknowledgement of #W is not credited
// (C-37.FR-14, C-37.AC-10, journal D773).
func TestAttachAPI(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	admin := newAgent(t, r.App)
	if a := admin.signIn(devmode.AdminEmail, devmode.AdminPassword); a.status != http.StatusCreated {
		t.Fatalf("sign in = %d %s", a.status, a.body)
	}
	created := admin.json(http.MethodPost, "/api/v1/users", `{"name":"Ivan","login":"ivan","role":"responder"}`,
		http.StatusCreated)
	ivanID := created["user"].(map[string]any)["id"].(string)
	link, _ := url.Parse(created["password_setup_link"].(map[string]any)["url"].(string))
	setup, _ := strings.CutPrefix(link.Fragment, "token=")
	if a := admin.do(http.MethodPost, "/api/v1/password-setups", `{"token":"`+setup+`","password":"ivan-password-1"}`); a.status !=
		http.StatusNoContent {
		t.Fatalf("password setup = %d %s", a.status, a.body)
	}
	// Ivan acts in his web session, which api.rate_limit does not count.
	ivan := newAgent(t, r.App)
	if a := ivan.signIn("ivan", "ivan-password-1"); a.status != http.StatusCreated {
		t.Fatalf("ivan = %d %s", a.status, a.body)
	}

	// The outgoing webhook Destination in events mode on the fake receiver, hook attach.
	hook := admin.json(http.MethodPost, "/api/v1/destinations", fmt.Sprintf(`{"type":"webhook","name":"attach-events",
		"mode":"events","events":{"url":%q,"headers":[]},"proxy":{"enabled":false},"mentions":%s,
		"limiter":{"limit":1000,"per_seconds":1}}`, webhookBase+"/hook/attach", mentionSettings(nil)),
		http.StatusCreated)
	secret, _ := json.Marshal([]string{hook["signing_secret"].(string)})
	if a := call(t, http.MethodPut, webhookBase+"/_fake/secrets/attach", string(secret)); a.status/100 != 2 {
		t.Fatalf("secret = %d %s", a.status, a.body)
	}
	hookID := hook["destination"].(map[string]any)["id"].(string)

	// The Integration, its receiver at the fake Alertmanager, and the Routes.
	in := admin.json(http.MethodPost, "/api/v1/integrations", `{"name":"attach-api","connection_mode":"webhook_only",
		"static_labels":{},"duplicate_window_seconds":45,"heartbeat":{"enabled":false}}`, http.StatusCreated)
	intID := in["id"].(string)
	intToken := admin.json(http.MethodPost, "/api/v1/integrations/"+intID+"/tokens", `{"name":"attach-api"}`,
		http.StatusCreated)["value"].(string)
	fam := h.Fakes.Alertmanager + "/_fake"
	if a := call(t, http.MethodPost, fam+"/receivers", `{"name":"attach-api","url":"`+r.Ingest+`/api/v1/ingest",`+
		`"token":"`+intToken+`"}`); a.status != http.StatusNoContent {
		t.Fatalf("register = %d %s", a.status, a.body)
	}
	var profiles struct {
		Items []struct {
			ID     string          `json:"id"`
			Policy json.RawMessage `json:"policy"`
		} `json:"items"`
	}
	decode(t, admin.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	policy := profiles.Items[0].Policy
	for _, p := range profiles.Items {
		if p.ID == "paging" {
			policy = p.Policy
		}
	}
	chain := admin.json(http.MethodPost, "/api/v1/escalation-chains", `{"name":"stats","steps":[`+
		`{"kind":"page_people","user_ids":["`+ivanID+`"],"importance":"normal"}]}`, http.StatusCreated)["id"].(string)
	routes := map[string]string{}
	for _, rt := range [][3]string{{"databases", "db", ""}, {"payments", "pay", ""}, {"stats-db", "sdb", chain},
		{"stats-pay", "spay", chain}} {
		chains := "[]"
		if rt[2] != "" {
			chains = `[{"chain_id":"` + rt[2] + `"}]`
		}
		routes[rt[0]] = admin.json(http.MethodPost, "/api/v1/routes", `{"name":"`+rt[0]+`","matchers":[{"label":"team",`+
			`"op":"=","value":"`+rt[1]+`"}],"urgent":false,"group_key":["alertname","cluster"],"destination_ids":["`+
			hookID+`"],"chain_entries":`+chains+`,"policy":`+string(policy)+`}`, http.StatusCreated)["id"].(string)
	}
	put := func(path, body string) {
		t.Helper()
		if a := call(t, http.MethodPut, fam+path, body); a.status/100 != 2 {
			t.Fatalf("PUT %s = %d %s", path, a.status, a.body)
		}
	}
	processed := func() int64 { return h.count(t, `SELECT count(*) FROM stored_snapshots WHERE state <> 'pending'`) }
	notify := func() {
		t.Helper()
		before := processed()
		if a := call(t, http.MethodPost, fam+"/groups/s206/notify", `{"reason":"attach"}`); a.status != http.StatusOK {
			t.Fatalf("notify = %d %s", a.status, a.body)
		}
		eventually(t, "the snapshot to be processed", func() bool { return processed() > before })
	}
	put("/groups/s206", `{"receiver":"attach-api","route":"{}","labels":{}}`)
	alert := func(name, team, cluster, status string) {
		put("/groups/s206/alerts/"+name+"-"+cluster, `{"labels":{"alertname":"`+name+`","team":"`+team+
			`","cluster":"`+cluster+`","severity":"warning"}`+status+`}`)
	}
	alert("PostgresPrimaryDown", "db", "c1", "")
	alert("CheckoutLatencyHigh", "pay", "c1", "")
	alert("PaymentsErrorRate", "pay", "c1", "")
	alert("Resolved", "pay", "c1", "")
	alert("Other", "pay", "c1", "")
	notify()
	read := func(query string) []attachItem {
		t.Helper()
		var page struct {
			Items []attachItem `json:"items"`
		}
		decode(t, ivan.do(http.MethodGet, "/api/v1/alert-groups?"+query, ""), &page)
		return page.Items
	}
	byTitle := func(title string) attachItem {
		t.Helper()
		items := read("status=firing&status=acknowledged&status=snoozed&status=resolved&limit=500&q=" +
			url.QueryEscape(title))
		if len(items) != 1 {
			t.Fatalf("%d alert groups titled %s", len(items), title)
		}
		return items[0]
	}
	a, b, c, d, e := byTitle("PostgresPrimaryDown"), byTitle("CheckoutLatencyHigh"), byTitle("PaymentsErrorRate"),
		byTitle("Resolved"), byTitle("Other")
	admin.json(http.MethodPost, "/api/v1/alert-groups/"+d.ID+"/resolve", `{}`, http.StatusOK)
	ivan.json(http.MethodPost, "/api/v1/alert-groups/"+a.ID+"/acknowledge", "", http.StatusOK)
	numbers := func(items []attachItem) []int {
		out := []int{}
		for _, it := range items {
			out = append(out, it.Number)
		}
		return out
	}
	bulk := func(as *agent, body string) []map[string]any {
		t.Helper()
		res := as.json(http.MethodPost, "/api/v1/alert-groups/bulk-commands", body, http.StatusOK)["results"].([]any)
		out := make([]map[string]any, len(res))
		for i, x := range res {
			out[i] = x.(map[string]any)
		}
		return out
	}
	outcomes := func(items []map[string]any) string {
		var out []string
		for _, it := range items {
			out = append(out, fmt.Sprintf("%v %v %v", it["number"], it["outcome"], it["code"]))
		}
		return strings.Join(out, "|")
	}

	// C-37.AC-11: the bulk Attach of #B, #D and #C to #A.
	got := bulk(ivan, `{"command":"attach","main_alert_group_id":"`+a.ID+`","alert_group_ids":["`+b.ID+`","`+d.ID+
		`","`+c.ID+`"]}`)
	if want := fmt.Sprintf("%d done <nil>|%d refused already_resolved|%d done <nil>", b.Number, d.Number,
		c.Number); outcomes(got) != want {
		t.Fatalf("bulk attach %s, want %s", outcomes(got), want)
	}
	entries := admin.json(http.MethodGet, "/api/v1/audit-log?action=alert_group.attached&limit=10", "",
		http.StatusOK)["items"].([]any)
	if len(entries) != 2 {
		t.Errorf("%d audit entries of the bulk attach", len(entries))
	}
	for _, p := range []struct{ body, code string }{
		{`{"command":"attach","alert_group_ids":["` + e.ID + `"]}`, "required"},
		{`{"command":"acknowledge","main_alert_group_id":"` + a.ID + `","alert_group_ids":["` + e.ID + `"]}`,
			"unsupported"},
		{`{"command":"attach","main_alert_group_id":"AG0000000000ZZ","alert_group_ids":["` + e.ID + `"]}`, "unknown_id"},
	} {
		if ans := ivan.do(http.MethodPost, "/api/v1/alert-groups/bulk-commands", p.body); ans.status !=
			http.StatusUnprocessableEntity || !strings.Contains(string(ans.body), `"/main_alert_group_id"`) ||
			!strings.Contains(string(ans.body), p.code) {
			t.Errorf("%s = %d %s", p.code, ans.status, ans.body)
		}
	}

	// C-37.FR-13: the filters, the counts, the items and the cursor. #B and #C started together: the list goes by
	// start, newest first, then by id, which follows their numbers.
	newest, oldest := c, b
	if b.Number > c.Number {
		newest, oldest = b, c
	}
	if got := numbers(read("attached=only")); !slices.Equal(got, []int{newest.Number, oldest.Number}) {
		t.Errorf("attached=only %v", got)
	}
	if got := numbers(read("attached=none&limit=500")); slices.Contains(got, b.Number) ||
		slices.Contains(got, c.Number) || !slices.Contains(got, a.Number) || !slices.Contains(got, e.Number) {
		t.Errorf("attached=none %v", got)
	}
	of := read("attached_to=" + a.ID)
	if len(of) != 2 || of[0].Route.Name != "payments" || of[0].Status != "acknowledged" || of[0].Firing != 1 ||
		of[0].Firing+of[0].Resolved != 1 {
		t.Errorf("attached_to #A %+v", of)
	}
	every := url.Values{"attached_to": {a.ID}, "attached": {"only"}, "route": {routes["payments"]},
		"integration": {intID}, "severity": {"warning"}, "urgent": {"false"}, "reopened": {"false"},
		"status": {"acknowledged"}, "owner": {ivanID}, "label": {`team="pay"`}, "q": {"Payments"}}
	if got := numbers(read(every.Encode())); !slices.Equal(got, []int{c.Number}) {
		t.Errorf("every filter at once %v", got)
	}
	var page struct {
		Items      []attachItem `json:"items"`
		NextCursor *string      `json:"next_cursor"`
	}
	decode(t, ivan.do(http.MethodGet, "/api/v1/alert-groups?attached=only&limit=1", ""), &page)
	first := numbers(page.Items)
	if page.NextCursor == nil {
		t.Fatal("no next cursor")
	}
	decode(t, ivan.do(http.MethodGet, "/api/v1/alert-groups?attached=only&limit=1&cursor="+
		url.QueryEscape(*page.NextCursor), ""), &page)
	if !slices.Equal(append(first, numbers(page.Items)...), []int{newest.Number, oldest.Number}) ||
		page.NextCursor != nil {
		t.Errorf("pages %v then %v", first, numbers(page.Items))
	}
	for _, q := range []string{"attached=only", "attached_to=" + a.ID} {
		counts := ivan.json(http.MethodGet, "/api/v1/alert-group-counts?"+q, "", http.StatusOK)
		if counts["acknowledged"] != float64(2) || counts["all"] != float64(2) {
			t.Errorf("counts %s %v", q, counts)
		}
	}
	if m := read(fmt.Sprintf("number=%d", a.Number))[0]; m.AttachedCount != 2 || m.AttachedTo != nil ||
		slices.Contains(m.Allowed, "attach") || !slices.Contains(m.Allowed, "resolve") {
		t.Errorf("#A in the list %+v", m)
	}
	if x := read(fmt.Sprintf("number=%d", b.Number))[0]; x.AttachedTo == nil || x.AttachedTo.Number != a.Number ||
		x.AttachedTo.Title != "PostgresPrimaryDown" || !slices.Equal(x.Allowed, []string{"add_note", "detach"}) {
		t.Errorf("#B in the list %+v", x)
	}
	if x := read(fmt.Sprintf("number=%d", e.Number))[0]; !slices.Contains(x.Allowed, "attach") {
		t.Errorf("#E in the list %+v", x)
	}

	// C-37.FR-12: the Alerts of #A, its own and then those of #B and #C.
	alertsOf := func(query string) []string {
		t.Helper()
		var alerts struct {
			Items []struct {
				Labels     map[string]string `json:"labels"`
				AlertGroup *struct {
					Number int `json:"number"`
				} `json:"alert_group"`
			} `json:"items"`
		}
		decode(t, ivan.do(http.MethodGet, "/api/v1/alert-groups/"+a.ID+"/alerts"+query, ""), &alerts)
		var out []string
		for _, x := range alerts.Items {
			n := "own"
			if x.AlertGroup != nil {
				n = fmt.Sprint(x.AlertGroup.Number)
			}
			out = append(out, x.Labels["alertname"]+" "+n)
		}
		return out
	}
	name := map[string]string{b.ID: "CheckoutLatencyHigh", c.ID: "PaymentsErrorRate"}
	if got, want := alertsOf(""), []string{"PostgresPrimaryDown own",
		fmt.Sprintf("%s %d", name[oldest.ID], oldest.Number),
		fmt.Sprintf("%s %d", name[newest.ID], newest.Number)}; !slices.Equal(got, want) {
		t.Errorf("alerts of #A %v, want %v", got, want)
	}
	if got := alertsOf("?include_attached=false"); !slices.Equal(got, []string{"PostgresPrimaryDown own"}) {
		t.Errorf("own alerts of #A %v", got)
	}

	// C-37.AC-4: a bulk Acknowledge of #B and #E.
	if got, want := outcomes(bulk(ivan, `{"command":"acknowledge","alert_group_ids":["`+b.ID+`","`+e.ID+`"]}`)),
		fmt.Sprintf("%d refused alert_group_attached|%d done <nil>", b.Number, e.Number); got != want {
		t.Errorf("bulk acknowledge %s, want %s", got, want)
	}

	// A Takeover of #A by the Admin, which #B and #C follow; the Detach of #C.
	admin.json(http.MethodPost, "/api/v1/alert-groups/"+a.ID+"/acknowledge", "", http.StatusOK)
	ivan.json(http.MethodPost, "/api/v1/alert-groups/"+c.ID+"/detach", "", http.StatusOK)

	// C-37.AC-11 at the limit: #A has #B; 100 more Alert Groups, of which 99 are attached and 1 refused.
	for i := range 100 {
		alert("Limit", "pay", fmt.Sprintf("l%03d", i), "")
	}
	notify()
	limit := read(`status=firing&limit=500&label=alertname%3D%22Limit%22`)
	if len(limit) != 100 {
		t.Fatalf("%d Limit alert groups", len(limit))
	}
	ids := make([]string, len(limit))
	for i, x := range limit {
		ids[i] = `"` + x.ID + `"`
	}
	got = bulk(ivan, `{"command":"attach","main_alert_group_id":"`+a.ID+`","alert_group_ids":[`+
		strings.Join(ids, ",")+`]}`)
	n := map[string]int{}
	for _, it := range got {
		n[fmt.Sprintf("%v %v", it["outcome"], it["code"])]++
	}
	if !maps.Equal(n, map[string]int{"done <nil>": 99, "refused attach_limit_reached": 1}) ||
		got[99]["outcome"] != "refused" {
		t.Errorf("bulk attach at the limit %v", n)
	}
	if m := read(fmt.Sprintf("number=%d", a.Number))[0]; m.AttachedCount != 100 {
		t.Errorf("#A has %d attached", m.AttachedCount)
	}

	// The resolve of #A resolves #B and the 99 with it.
	ivan.json(http.MethodPost, "/api/v1/alert-groups/"+a.ID+"/resolve", `{}`, http.StatusOK)
	if x := read(fmt.Sprintf("number=%d", b.Number))[0]; x.Status != "resolved" || x.ResolvedWith == nil ||
		x.ResolvedWith.Number != a.Number || x.AttachedTo != nil {
		t.Errorf("#B after the resolve of #A %+v", x)
	}

	// C-37.FR-15, C-37.AC-9: the events of Attach and Detach one to one, with attached_to after the change.
	eventually(t, "the webhook events to settle", func() bool {
		return h.count(t, `SELECT count(*) FROM webhook_events WHERE state = 'pending'`) == 0
	})
	var received []struct {
		Body struct {
			Event      string `json:"event"`
			Notify     bool   `json:"notify"`
			AlertGroup struct {
				ID         string          `json:"id"`
				Status     string          `json:"status"`
				AttachedTo json.RawMessage `json:"attached_to"`
			} `json:"alert_group"`
		} `json:"body"`
	}
	decode(t, call(t, http.MethodGet, webhookBase+"/_fake/received/attach", ""), &received)
	five := []string{"attached", "alert_group_attached", "status_followed", "detached", "alert_group_detached"}
	ref := fmt.Sprintf(`{"id":%q,"number":%d}`, a.ID, a.Number)
	sent := map[string][]string{}
	for _, x := range received {
		if !slices.Contains(five, x.Body.Event) && x.Body.Event != "created" {
			continue
		}
		g := x.Body.AlertGroup
		if slices.Contains(five, x.Body.Event) && x.Body.Notify {
			t.Errorf("%s of %s is loud", x.Body.Event, g.ID)
		}
		sent[g.ID] = append(sent[g.ID], x.Body.Event+" "+g.Status+" "+strings.ReplaceAll(string(g.AttachedTo), " ", ""))
	}
	for id, want := range map[string][]string{
		b.ID: {"created firing null", "attached acknowledged " + ref, "status_followed acknowledged " + ref,
			"status_followed resolved null"},
		c.ID: {"created firing null", "attached acknowledged " + ref, "status_followed acknowledged " + ref,
			"detached acknowledged null"},
	} {
		if !slices.Equal(sent[id], want) {
			t.Errorf("events of %s\n got %q\nwant %q", id, sent[id], want)
		}
	}
	mainEvents := map[string]int{}
	for _, ev := range sent[a.ID] {
		mainEvents[ev]++
	}
	if !maps.Equal(mainEvents, map[string]int{"created firing null": 1, "alert_group_attached acknowledged null": 101,
		"alert_group_detached acknowledged null": 1}) {
		t.Errorf("events of #A %v", mainEvents)
	}
	// One to one with the Timeline: each of the five as often in the webhook as in the Timeline of the Alert Group.
	for _, id := range []string{a.ID, b.ID, c.ID} {
		var tl struct {
			Items []struct {
				Kind     string   `json:"kind"`
				Event    string   `json:"event"`
				Loudness string   `json:"loudness"`
				Mentions []string `json:"mentions"`
			} `json:"items"`
		}
		decode(t, admin.do(http.MethodGet, "/api/v1/alert-groups/"+id+"/timeline?limit=500", ""), &tl)
		inTimeline, inWebhook := map[string]int{}, map[string]int{}
		for _, x := range tl.Items {
			if slices.Contains(five, x.Event) {
				inTimeline[x.Event]++
				kind := map[string]string{"attached": "status", "status_followed": "status", "detached": "status",
					"alert_group_attached": "system", "alert_group_detached": "system"}[x.Event]
				if x.Kind != kind || x.Loudness != "quiet" || len(x.Mentions) != 0 {
					t.Errorf("%s of %s: %+v", x.Event, id, x)
				}
			}
		}
		for _, x := range received {
			if x.Body.AlertGroup.ID == id && slices.Contains(five, x.Body.Event) {
				inWebhook[x.Body.Event]++
			}
		}
		if !maps.Equal(inTimeline, inWebhook) || len(inTimeline) == 0 {
			t.Errorf("%s: timeline %v, webhook %v", id, inTimeline, inWebhook)
		}
	}

	// C-37.FR-14, C-37.AC-10 with every read of the statistics: #M, #W, #L and #O on stats-db and stats-pay.
	pagesBefore := h.count(t, `SELECT count(*) FROM pages`)
	alert("StatsDown", "sdb", "m", "")
	alert("StatsDown", "spay", "w", "")
	alert("StatsDown", "spay", "l", "")
	alert("StatsDown", "spay", "o", "")
	notify()
	eventually(t, "the chains to page Ivan", func() bool {
		return h.count(t, `SELECT count(*) FROM pages`) >= pagesBefore+4
	})
	group := func(cluster string) attachItem {
		t.Helper()
		items := read(url.Values{"label": {`alertname="StatsDown"`, `cluster="` + cluster + `"`}}.Encode())
		if len(items) != 1 {
			t.Fatalf("%d alert groups of cluster %s", len(items), cluster)
		}
		return items[0]
	}
	m, w, l, o := group("m"), group("w"), group("l"), group("o")
	ivan.json(http.MethodPost, "/api/v1/alert-groups/"+m.ID+"/acknowledge", "", http.StatusOK)
	if got := outcomes(bulk(ivan, `{"command":"attach","main_alert_group_id":"`+m.ID+`","alert_group_ids":["`+w.ID+
		`","`+l.ID+`","`+o.ID+`"]}`)); strings.Count(got, "done") != 3 {
		t.Fatalf("bulk attach to #M %s", got)
	}
	period := url.Values{"route": {routes["stats-db"], routes["stats-pay"]},
		"from": {time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)},
		"to":   {time.Now().Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)}}
	byRoute := func() map[string]int {
		t.Helper()
		q := maps.Clone(period)
		q.Set("group_by", "route")
		var st struct {
			Items []struct {
				Subject struct{ Name string } `json:"subject"`
				Count   int                   `json:"alert_group_count"`
			} `json:"items"`
		}
		decode(t, admin.do(http.MethodGet, "/api/v1/alert-group-statistics?"+q.Encode(), ""), &st)
		out := map[string]int{}
		for _, it := range st.Items {
			out[it.Subject.Name] = it.Count
		}
		return out
	}
	if got := byRoute(); !maps.Equal(got, map[string]int{"stats-db": 1, "stats-pay": 3}) {
		t.Errorf("while attached, by route %v", got)
	}
	ivan.json(http.MethodPost, "/api/v1/alert-groups/"+l.ID+"/detach", "", http.StatusOK)
	ivan.json(http.MethodPost, "/api/v1/alert-groups/"+l.ID+"/resolve", `{}`, http.StatusOK)
	alert("StatsDown", "spay", "o", `,"status":"resolved"`)
	notify()
	eventually(t, "#O to resolve by the system", func() bool {
		return read(fmt.Sprintf("number=%d", o.Number))[0].Status == "resolved"
	})
	ivan.json(http.MethodPost, "/api/v1/alert-groups/"+m.ID+"/resolve", `{}`, http.StatusOK)
	if x := read(fmt.Sprintf("number=%d", w.Number))[0]; x.ResolvedWith == nil || x.ResolvedWith.Number != m.Number {
		t.Errorf("#W %+v", x)
	}
	if got := byRoute(); !maps.Equal(got, map[string]int{"stats-db": 1, "stats-pay": 2}) {
		t.Errorf("by route %v", got)
	}
	q := maps.Clone(period)
	q.Set("group_by", "all")
	all := admin.json(http.MethodGet, "/api/v1/alert-group-statistics?"+q.Encode(), "", http.StatusOK)
	if it := all["items"].([]any)[0].(map[string]any); it["alert_group_count"] != float64(3) {
		t.Errorf("group_by=all %v", it)
	}
	var people struct {
		Items []struct {
			Actor *struct {
				Login string `json:"login"`
			} `json:"actor"`
			AcknowledgedFirst int `json:"acknowledged_first_count"`
			Resolved          int `json:"resolved_count"`
		} `json:"items"`
	}
	decode(t, admin.do(http.MethodGet, "/api/v1/alert-group-actor-statistics?"+period.Encode(), ""), &people)
	if len(people.Items) != 1 || people.Items[0].Actor == nil || people.Items[0].Actor.Login != "ivan" ||
		people.Items[0].AcknowledgedFirst != 3 || people.Items[0].Resolved != 2 {
		t.Errorf("by people %+v", people.Items)
	}
	var titles struct {
		Items []struct {
			Title string `json:"title"`
			Count int    `json:"alert_group_count"`
		} `json:"items"`
	}
	decode(t, admin.do(http.MethodGet, "/api/v1/alert-title-statistics?"+period.Encode(), ""), &titles)
	if len(titles.Items) != 1 || titles.Items[0].Title != "StatsDown" || titles.Items[0].Count != 3 {
		t.Errorf("noisy alert titles %+v", titles.Items)
	}
	var paged pageStats
	decode(t, admin.do(http.MethodGet, "/api/v1/page-statistics?"+period.Encode(), ""), &paged)
	pagedW := h.count(t, `SELECT count(*) FROM pages p JOIN alert_groups g ON g.id = p.alert_group_id
		WHERE g.public_id = '`+w.ID+`'`)
	pagedMLO := h.count(t, `SELECT count(*) FROM pages p JOIN alert_groups g ON g.id = p.alert_group_id
		WHERE g.public_id IN ('`+m.ID+`', '`+l.ID+`', '`+o.ID+`')`)
	if pagedW == 0 || len(paged.Items) != 1 || paged.Items[0].User.Login != "ivan" ||
		int64(paged.Items[0].Paged+paged.Items[0].Calls) != pagedMLO || paged.Items[0].AcknowledgedFirst != 3 {
		t.Errorf("people paged %+v; pages of #W %d, of #M, #L and #O %d", paged.Items, pagedW, pagedMLO)
	}
}
