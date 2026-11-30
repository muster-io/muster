// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"
)

// TestRouteLoudEvents is S-197 against `muster dev`: the Route profiles carry the Loud and Quiet settings, Paging all
// seven Loud events and Informational new_alert_group, both without "New Alerts remove the acknowledgement"
// (C-36.FR-8, C-36.AC-1); every Route the migration found, the Default route included, reads all seven and false
// (C-36.FR-10, C-36.AC-8; on a fresh database that is the Default route, and the migration of Routes written by the
// earlier schema is TestIntegrationRouteLoudEvents in internal/db); a Route created from each profile stores its
// values, and one created without the two fields those of Paging; an update without them keeps the stored values, one with them stores them in the order of
// MentionEvent and the Audit log entry names both fields with their values before and after (C-36.FR-1); a name
// outside MentionEvent is 400, a name listed twice 422 at /policy/loud_events/{i}, a missing or stale If-Match 428 and
// 412, each changing nothing; turning the ack timeout on or off changes no stored Loud event (C-36.FR-9). The database
// agrees with the API.
func TestRouteLoudEvents(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	admin := newAgentSignedIn(t, r)
	perms, _ := json.Marshal(admin.json(http.MethodGet, "/api/v1/me", "", http.StatusOK)["permissions"])
	api := patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"loud","permissions":`+string(perms)+`}`, http.StatusCreated)["value"].(string)}
	seven := []any{"new_alert_group", "new_alerts", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent",
		"storm_started"}
	loud := func(policy any) ([]any, any) {
		t.Helper()
		p, _ := policy.(map[string]any)
		events, _ := p["loud_events"].([]any)
		return events, p["new_alerts_remove_ack"]
	}

	var profiles struct {
		Items []struct {
			ID     string         `json:"id"`
			Policy map[string]any `json:"policy"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/route-profiles", ""), &profiles)
	policies := map[string]map[string]any{}
	for _, p := range profiles.Items {
		policies[p.ID] = p.Policy
	}
	if e, remove := loud(policies["paging"]); !slices.Equal(e, seven) || remove != false {
		t.Errorf("paging %v %v", e, remove)
	}
	if e, remove := loud(policies["informational"]); !slices.Equal(e, []any{"new_alert_group"}) || remove != false {
		t.Errorf("informational %v %v", e, remove)
	}

	// C-36.FR-10: the Routes that exist, the Default route included, read the table of L1.
	routes := api.json(http.MethodGet, "/api/v1/routes", "", http.StatusOK)["items"].([]any)
	defaults := 0
	for _, it := range routes {
		rt := it.(map[string]any)
		if e, remove := loud(rt["policy"]); !slices.Equal(e, seven) || remove != false {
			t.Errorf("route %s reads %v %v", rt["name"], e, remove)
		}
		if rt["is_default"] == true {
			defaults++
		}
	}
	if defaults != 1 || h.count(t, `SELECT count(*) FROM routes WHERE deleted_at IS NULL AND (new_alerts_remove_ack
		OR loud_events <> '{new_alert_group,new_alerts,reopen,ack_timeout,snooze_ended,rise_to_urgent,storm_started}')`) != 0 {
		t.Errorf("%d Default routes, or a stored Route differs from the API", defaults)
	}

	body := func(name string, policy map[string]any) string {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"name": name, "group_key": []string{"alertname"}, "policy": policy,
			"matchers": []map[string]string{{"label": "team", "op": "=", "value": name}}})
		return string(b)
	}
	stored := func(id, events string, remove bool) bool {
		t.Helper()
		return h.count(t, fmt.Sprintf(`SELECT count(*) FROM routes WHERE public_id = '%s' AND loud_events = '%s'
			AND new_alerts_remove_ack = %t`, id, events, remove)) == 1
	}
	for _, p := range profiles.Items {
		created := api.json(http.MethodPost, "/api/v1/routes", body("loud-"+p.ID, p.Policy), http.StatusCreated)
		want, _ := loud(p.Policy)
		if e, remove := loud(created["policy"]); !slices.Equal(e, want) || remove != false {
			t.Errorf("created from %s: %v %v", p.ID, e, remove)
		}
	}
	// A client of 0.2.0 sends the policy it knows: the Informational policy without the two fields takes Paging's.
	old := maps.Clone(policies["informational"])
	delete(old, "loud_events")
	delete(old, "new_alerts_remove_ack")
	created := api.json(http.MethodPost, "/api/v1/routes", body("loud-old", old), http.StatusCreated)
	if e, remove := loud(created["policy"]); !slices.Equal(e, seven) || remove != false ||
		!stored(created["id"].(string), "{new_alert_group,new_alerts,reopen,ack_timeout,snooze_ended,rise_to_urgent,storm_started}",
			false) {
		t.Errorf("created without them: %v %v", e, remove)
	}

	routes = api.json(http.MethodGet, "/api/v1/routes", "", http.StatusOK)["items"].([]any)
	var id string
	for _, it := range routes {
		if rt := it.(map[string]any); rt["name"] == "loud-informational" {
			id = rt["id"].(string)
		}
	}
	path := "/api/v1/routes/" + id
	if id == "" || !stored(id, "{new_alert_group}", false) {
		t.Fatalf("the Route from Informational %q is not stored with its values", id)
	}
	read := func() (map[string]any, string) {
		t.Helper()
		a := api.do(http.MethodGet, path, "")
		var rt map[string]any
		decode(t, a, &rt)
		return rt, a.header.Get("ETag")
	}
	put := func(change func(p map[string]any), header ...string) answer {
		t.Helper()
		rt, _ := read()
		p := maps.Clone(rt["policy"].(map[string]any))
		change(p)
		return api.do(http.MethodPut, path, body("loud-informational", p), header...)
	}

	_, etag := read()
	stale := etag
	a := put(func(p map[string]any) {
		p["loud_events"], p["new_alerts_remove_ack"] = []string{"reopen", "ack_timeout", "new_alert_group"}, true
	}, "If-Match", etag)
	var updated map[string]any
	decode(t, a, &updated)
	if e, remove := loud(updated["policy"]); a.status != http.StatusOK ||
		!slices.Equal(e, []any{"new_alert_group", "reopen", "ack_timeout"}) || remove != true ||
		!stored(id, "{new_alert_group,reopen,ack_timeout}", true) {
		t.Fatalf("update = %d %s", a.status, a.body)
	}
	var audit struct {
		Items []struct {
			Diff []struct {
				Pointer string `json:"pointer"`
				Before  any    `json:"before"`
				After   any    `json:"after"`
			} `json:"diff"`
		} `json:"items"`
	}
	decode(t, api.do(http.MethodGet, "/api/v1/audit-log?action=route.updated&limit=1&resource_id="+id, ""), &audit)
	diff := map[string]string{}
	if len(audit.Items) == 1 {
		for _, c := range audit.Items[0].Diff {
			diff[c.Pointer] = fmt.Sprint(c.Before, " -> ", c.After)
		}
	}
	if len(diff) != 2 || diff["/policy/loud_events"] != "[new_alert_group] -> [new_alert_group reopen ack_timeout]" ||
		diff["/policy/new_alerts_remove_ack"] != "false -> true" {
		t.Errorf("audit diff %v", diff)
	}

	// An update without the two fields keeps them.
	_, etag = read()
	a = put(func(p map[string]any) {
		delete(p, "loud_events")
		delete(p, "new_alerts_remove_ack")
		p["storm_threshold"] = 25
	}, "If-Match", etag)
	decode(t, a, &updated)
	if e, remove := loud(updated["policy"]); a.status != http.StatusOK ||
		!slices.Equal(e, []any{"new_alert_group", "reopen", "ack_timeout"}) || remove != true ||
		!stored(id, "{new_alert_group,reopen,ack_timeout}", true) {
		t.Errorf("update without them = %d %s", a.status, a.body)
	}

	// The refusals change nothing.
	_, etag = read()
	for _, c := range []struct {
		events []string
		header []string
		status int
		first  string
	}{
		{[]string{"new_alert_group", "shout"}, []string{"If-Match", etag}, http.StatusBadRequest,
			"invalid_format /policy/loud_events/1"},
		{[]string{"reopen", "reopen"}, []string{"If-Match", etag}, http.StatusUnprocessableEntity,
			"duplicate /policy/loud_events/1"},
		{[]string{"reopen"}, nil, http.StatusPreconditionRequired, ""},
		{[]string{"reopen"}, []string{"If-Match", stale}, http.StatusPreconditionFailed, ""},
	} {
		a := put(func(p map[string]any) { p["loud_events"] = c.events }, c.header...)
		var problem struct {
			Errors []struct {
				Code    string `json:"code"`
				Pointer string `json:"pointer"`
			} `json:"errors"`
		}
		decode(t, a, &problem)
		if a.status != c.status || (c.first != "" && (len(problem.Errors) == 0 ||
			problem.Errors[0].Code+" "+problem.Errors[0].Pointer != c.first)) {
			t.Errorf("%v %v = %d %s", c.events, c.header, a.status, a.body)
		}
	}
	if !stored(id, "{new_alert_group,reopen,ack_timeout}", true) {
		t.Error("a refused update changed the Route")
	}

	// C-36.FR-9: turning the ack timeout on, then off, keeps ack_timeout and every other stored Loud event.
	for _, enabled := range []bool{true, false} {
		_, etag = read()
		a := put(func(p map[string]any) {
			at := maps.Clone(p["ack_timeout"].(map[string]any))
			at["enabled"] = enabled
			p["ack_timeout"] = at
		}, "If-Match", etag)
		decode(t, a, &updated)
		at, _ := updated["policy"].(map[string]any)["ack_timeout"].(map[string]any)
		if e, _ := loud(updated["policy"]); a.status != http.StatusOK || at["enabled"] != enabled ||
			!slices.Equal(e, []any{"new_alert_group", "reopen", "ack_timeout"}) ||
			!stored(id, "{new_alert_group,reopen,ack_timeout}", true) {
			t.Errorf("ack timeout %v = %d %s", enabled, a.status, a.body)
		}
	}
}
