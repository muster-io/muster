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
	"strings"
	"testing"
)

// layoutRoute reads and writes the message layout of one Route through the API, as the Verification of S-210 does.
type layoutRoute struct {
	t    *testing.T
	h    *Harness
	api  patClient
	id   string
	path string
}

// read is the Route as getRoute gives it, and its ETag.
func (l layoutRoute) read() (map[string]any, string) {
	l.t.Helper()
	a := l.api.do(http.MethodGet, l.path, "")
	var rt map[string]any
	decode(l.t, a, &rt)
	if a.status != http.StatusOK {
		l.t.Fatalf("read = %d %s", a.status, a.body)
	}
	return rt, a.header.Get("ETag")
}

// body is the Route as read now, without id, etag and position, changed by change.
func (l layoutRoute) body(change func(rt map[string]any)) string {
	l.t.Helper()
	rt, _ := l.read()
	delete(rt, "id")
	delete(rt, "etag")
	delete(rt, "position")
	change(rt)
	b, err := json.Marshal(rt)
	if err != nil {
		l.t.Fatal(err)
	}
	return string(b)
}

// withLayout is a change that gives the Route a layout of its own, raw JSON.
func withLayout(layout string) func(rt map[string]any) {
	return func(rt map[string]any) {
		rt["own_message_layout"], rt["message_layout"] = true, json.RawMessage(layout)
	}
}

// stored is routes.message_layout of the Route as text, "null" while it follows Muster's default.
func (l layoutRoute) stored() string {
	l.t.Helper()
	if l.h.count(l.t, fmt.Sprintf(`SELECT count(*) FROM routes WHERE public_id = '%s' AND message_layout IS NULL`,
		l.id)) == 1 {
		return "null"
	}
	return fmt.Sprint(l.h.count(l.t, fmt.Sprintf(`SELECT (message_layout->>'alerts_listed')::bigint FROM routes
		WHERE public_id = '%s'`, l.id)))
}

// lastUpdate is the diff of the newest route.updated entry of the Audit log of the Route, by pointer, with the number
// of such entries.
func (l layoutRoute) lastUpdate() (map[string][2]json.RawMessage, int) {
	l.t.Helper()
	var audit struct {
		Items []struct {
			Diff []struct {
				Pointer string          `json:"pointer"`
				Before  json.RawMessage `json:"before"`
				After   json.RawMessage `json:"after"`
			} `json:"diff"`
		} `json:"items"`
	}
	decode(l.t, l.api.do(http.MethodGet, "/api/v1/audit-log?action=route.updated&limit=100&resource_id="+l.id, ""),
		&audit)
	out := map[string][2]json.RawMessage{}
	if len(audit.Items) > 0 {
		for _, c := range audit.Items[0].Diff {
			out[c.Pointer] = [2]json.RawMessage{c.Before, c.After}
		}
	}
	return out, len(audit.Items)
}

// saToken is a token of a new Service account with the Role role, which the Admin's web session creates.
func saToken(t *testing.T, r *Replica, name, role string) patClient {
	t.Helper()
	admin := newAgentSignedIn(t, r)
	sa := admin.json(http.MethodPost, "/api/v1/service-accounts", `{"name":"`+name+`","role":"`+role+`"}`,
		http.StatusCreated)["id"].(string)
	return patClient{t: t, base: r.App, token: admin.json(http.MethodPost, "/api/v1/service-accounts/"+sa+"/tokens",
		`{"name":"`+name+`"}`, http.StatusCreated)["value"].(string)}
}

// layoutOf decodes the message_layout of a read Route.
func layoutOf(t *testing.T, rt map[string]any) (order, fields []string, listed any, description any) {
	t.Helper()
	l, _ := rt["message_layout"].(map[string]any)
	for _, b := range l["order"].([]any) {
		order = append(order, b.(string))
	}
	for _, f := range l["fields"].([]any) {
		m := f.(map[string]any)
		name := m["field"].(string)
		if label, ok := m["label"].(string); ok {
			name += ":" + label
		}
		fields = append(fields, name)
	}
	return order, fields, l["alerts_listed"], l["show_description"]
}

// TestRouteMessageLayout is the Verification of S-210 against `muster dev`: a Route that never saved a layout reads
// own_message_layout false and Muster's default, the layout of C-29.FR-1, in getRoute and listRoutes, and a read sent
// back unchanged keeps the ETag and stores nothing (C-38.FR-1, FR-15, AC-1); a saved layout reads back as given, and
// the Audit log has one route.updated entry with /message_layout whole, the default before it (C-38.FR-4, AC-4); an
// unknown block or field is 400, a field twice 422 duplicate, a label named "bad name!" 422 invalid_format, eleven
// fields 422 too_long, an Alert list of 0 or 21 values 422 out_of_range, each at its pointer, a stale If-Match 412 and
// none 428, all changing nothing (C-38.AC-4, AC-11); a Responder's token gets 403 for the write and a Viewer's reads
// the layout (C-38.FR-15, AC-7); three saves on a Route with an open Alert Group run the re-render of its open Root
// messages and leave at most one pending row at any time (C-38.FR-14); the reset stores null and leaves "Labels in the
// message" as they are (C-38.FR-5); and on a Route with a Root message template one updateRoute sets a layout and
// removes the template with one Audit log entry naming both (C-38.FR-9, AC-12). The migration of the Routes that exist
// is TestIntegrationRouteMessageLayout in internal/db.
func TestRouteMessageLayout(t *testing.T) {
	h := Start(t, DevProcess)
	e := newMM(t, h, h.Replicas[0])
	c := &compact{mm: e}
	viewer := saToken(t, h.Replicas[0], "layout-viewer", "viewer")
	responder := saToken(t, h.Replicas[0], "layout-responder", "responder")
	id := c.routeOf("Infrastructure", "infra", []string{"alertname", "system", "team"}, []string{}, "")
	rt := layoutRoute{t: t, h: h, api: e.api, id: id, path: "/api/v1/routes/" + id}

	// C-38.AC-1: the default, read back and sent back unchanged.
	read, etag := rt.read()
	if order, fields, listed, desc := layoutOf(t, read); read["own_message_layout"] != false ||
		!slices.Equal(order, []string{"fields", "text", "labels", "alerts"}) ||
		!slices.Equal(fields, []string{"severity", "route", "teams", "started"}) || listed != float64(5) ||
		desc != true {
		t.Errorf("the default reads %v %v %v %v", order, fields, listed, desc)
	}
	listed := false
	for _, it := range e.api.json(http.MethodGet, "/api/v1/routes", "", http.StatusOK)["items"].([]any) {
		r := it.(map[string]any)
		if _, ok := r["message_layout"].(map[string]any); !ok || r["own_message_layout"] != false {
			t.Errorf("listed %s without the default: %v", r["name"], r["message_layout"])
		}
		listed = listed || r["id"] == id
	}
	if !listed {
		t.Error("listRoutes misses the Route")
	}
	a := e.api.do(http.MethodPut, rt.path, rt.body(func(map[string]any) {}), "If-Match", etag)
	if a.status != http.StatusOK || a.header.Get("ETag") != etag || rt.stored() != "null" {
		t.Errorf("sent back = %d, ETag %s (was %s), stored %s", a.status, a.header.Get("ETag"), etag, rt.stored())
	}
	_, audits := rt.lastUpdate()

	// A saved layout: Severity, Started, Firing / total and the label cluster, no description, the Alert list before
	// the key labels.
	fields := `{"field":"severity"},{"field":"started"},{"field":"firing_total"},{"field":"label","label":"cluster"}`
	layout := `{"order":["fields","text","alerts","labels"],"fields":[` + fields + `],"show_summary":true,
		"show_description":false,"show_labels":true,"show_alerts":true,"alerts_listed":5,"show_links":true}`
	a = e.api.do(http.MethodPut, rt.path, rt.body(withLayout(layout)), "If-Match", etag)
	var saved map[string]any
	decode(t, a, &saved)
	if order, fields, _, desc := layoutOf(t, saved); a.status != http.StatusOK || saved["own_message_layout"] != true ||
		!slices.Equal(fields, []string{"severity", "started", "firing_total", "label:cluster"}) ||
		!slices.Equal(order, []string{"fields", "text", "alerts", "labels"}) || desc != false ||
		a.header.Get("ETag") == etag || rt.stored() != "5" {
		t.Fatalf("save = %d %s", a.status, a.body)
	}
	diff, n := rt.lastUpdate()
	change := diff["/message_layout"]
	var before, after map[string]any
	_ = json.Unmarshal(change[0], &before)
	_ = json.Unmarshal(change[1], &after)
	if n != audits+1 || before["show_description"] != true || before["alerts_listed"] != float64(5) ||
		after["show_description"] != false || string(diff["/own_message_layout"][1]) != "true" {
		t.Errorf("the audit entry %d (was %d): %s -> %s, %v", n, audits, change[0], change[1], diff)
	}
	t.Logf("audit diff pointers: %v", slices.Sorted(maps.Keys(diff)))

	// C-38.AC-4, AC-11: the refusals change nothing.
	_, etag = rt.read()
	swap := func(from, to string) string { return strings.Replace(layout, from, to, 1) }
	eleven := `{"field":"severity"}`
	for i := range 10 {
		eleven += fmt.Sprintf(`,{"field":"label","label":"l%d"}`, i)
	}
	for _, c := range []struct {
		name, layout string
		header       []string
		status       int
		first        string
	}{
		{"an unknown block", swap(`"text","alerts"`, `"text","footer"`), []string{"If-Match", etag},
			http.StatusBadRequest, "invalid_format /message_layout/order/2"},
		{"an unknown field", swap(`{"field":"severity"}`, `{"field":"colour"}`), []string{"If-Match", etag},
			http.StatusBadRequest, "invalid_format /message_layout/fields/0/field"},
		{"a field twice", swap(`{"field":"started"}`, `{"field":"severity"}`), []string{"If-Match", etag},
			http.StatusUnprocessableEntity, "duplicate /message_layout/fields/1"},
		{"a label named bad name!", `{"order":["fields","text","alerts","labels"],"fields":[{"field":"label",
			"label":"bad name!"}],"show_summary":true,"show_description":true,"show_labels":true,"show_alerts":true,
			"alerts_listed":5,"show_links":true}`, []string{"If-Match", etag}, http.StatusUnprocessableEntity,
			"invalid_format /message_layout/fields/0/label"},
		{"eleven fields", swap(fields, eleven), []string{"If-Match", etag}, http.StatusUnprocessableEntity,
			"too_long /message_layout/fields"},
		{"no values", swap(`"alerts_listed":5`, `"alerts_listed":0`), []string{"If-Match", etag},
			http.StatusUnprocessableEntity, "out_of_range /message_layout/alerts_listed"},
		{"21 values", swap(`"alerts_listed":5`, `"alerts_listed":21`), []string{"If-Match", etag},
			http.StatusUnprocessableEntity, "out_of_range /message_layout/alerts_listed"},
		{"a stale If-Match", swap(`"alerts_listed":5`, `"alerts_listed":3`), []string{"If-Match", `"1"`},
			http.StatusPreconditionFailed, ""},
		{"no If-Match", swap(`"alerts_listed":5`, `"alerts_listed":3`), nil, http.StatusPreconditionRequired, ""},
	} {
		a := e.api.do(http.MethodPut, rt.path, rt.body(withLayout(c.layout)), c.header...)
		var problem struct {
			Errors []struct {
				Code    string `json:"code"`
				Pointer string `json:"pointer"`
			} `json:"errors"`
		}
		decode(t, a, &problem)
		if a.status != c.status || (c.first != "" && (len(problem.Errors) == 0 ||
			problem.Errors[0].Code+" "+problem.Errors[0].Pointer != c.first)) {
			t.Errorf("%s = %d %s", c.name, a.status, a.body)
		}
	}
	if _, now := rt.read(); now != etag || rt.stored() != "5" {
		t.Errorf("a refusal changed the Route: ETag %s (was %s), stored %s", now, etag, rt.stored())
	}

	// C-38.FR-15, AC-7: a Responder cannot write it, a Viewer reads it.
	if a := responder.do(http.MethodPut, rt.path, rt.body(withLayout(swap(`"alerts_listed":5`, `"alerts_listed":3`))),
		"If-Match", etag); a.status != http.StatusForbidden {
		t.Errorf("a Responder's write = %d %s", a.status, a.body)
	}
	if a := viewer.do(http.MethodPut, rt.path, rt.body(withLayout(layout)), "If-Match", etag); a.status !=
		http.StatusForbidden {
		t.Errorf("a Viewer's write = %d %s", a.status, a.body)
	}
	if got := viewer.json(http.MethodGet, rt.path, "", http.StatusOK); got["own_message_layout"] != true {
		t.Errorf("a Viewer reads %v", got["own_message_layout"])
	} else if _, fields, _, _ := layoutOf(t, got); !slices.Equal(fields, []string{"severity", "started",
		"firing_total", "label:cluster"}) {
		t.Errorf("a Viewer reads the fields %v", fields)
	}

	// C-38.FR-14: three saves on a Route with an open Alert Group re-render its open Root messages through one row
	// at a time.
	c.fire("layout", "LayoutCheck", nil, map[string]string{"category": "infra", "system": "kubernetes",
		"team": "payments", "severity": "warning"})
	eventually(t, "the open alert group of the route", func() bool {
		return h.count(t, fmt.Sprintf(`SELECT count(*) FROM alert_groups g JOIN routes r ON r.id = g.route_id
			WHERE r.public_id = '%s' AND g.status <> 'resolved'`, id)) == 1
	})
	done := messageSettingsDone(h, "route_message_settings")
	most := int64(0)
	for _, values := range []string{"3", "4", "6"} {
		_, etag = rt.read()
		if a := e.api.do(http.MethodPut, rt.path, rt.body(withLayout(swap(`"alerts_listed":5`,
			`"alerts_listed":`+values))), "If-Match", etag); a.status != http.StatusOK {
			t.Fatalf("save %s = %d %s", values, a.status, a.body)
		}
		most = max(most, h.count(t, fmt.Sprintf(`SELECT count(*) FROM open_group_updates u JOIN routes r
			ON r.id = u.route_id WHERE r.public_id = '%s' AND u.leased_by IS NULL`, id)))
	}
	eventually(t, "the re-render of the open root messages", func() bool {
		return messageSettingsDone(h, "route_message_settings") > done &&
			h.count(t, `SELECT count(*) FROM open_group_updates`) == 0
	})
	if most > 1 || rt.stored() != "6" {
		t.Errorf("%d pending rows at most, stored %s", most, rt.stored())
	}

	// C-38.FR-5: the reset stores null; "Labels in the message" keep their own setting.
	read, etag = rt.read()
	labels := read["message_labels"]
	a = e.api.do(http.MethodPut, rt.path, rt.body(func(r map[string]any) { r["own_message_layout"] = false }),
		"If-Match", etag)
	var reset map[string]any
	decode(t, a, &reset)
	if _, fields, listed, _ := layoutOf(t, reset); a.status != http.StatusOK || reset["own_message_layout"] != false ||
		reset["own_message_labels"] != false || fmt.Sprint(reset["message_labels"]) != fmt.Sprint(labels) ||
		!slices.Equal(fields, []string{"severity", "route", "teams", "started"}) || listed != float64(5) ||
		rt.stored() != "null" {
		t.Errorf("reset = %d %s, stored %s", a.status, a.body, rt.stored())
	}
	if diff, _ := rt.lastUpdate(); string(diff["/own_message_layout"][0]) != "true" ||
		!strings.Contains(string(diff["/message_layout"][0]), `"alerts_listed":6`) {
		t.Errorf("the reset recorded %v", diff)
	}
	eventually(t, "the re-render after the reset", func() bool {
		return h.count(t, `SELECT count(*) FROM open_group_updates`) == 0
	})

	// C-38.FR-9, AC-12: "Remove the template" with a layout in one save.
	tid := c.routeOf("Templated", "tmpl", []string{"alertname"}, []string{}, `Custom body for {{ .AlertGroup.Title }}`)
	tr := layoutRoute{t: t, h: h, api: e.api, id: tid, path: "/api/v1/routes/" + tid}
	_, etag = tr.read()
	_, audits = tr.lastUpdate()
	a = e.api.do(http.MethodPut, tr.path, tr.body(func(r map[string]any) {
		withLayout(layout)(r)
		r["policy"].(map[string]any)["templates"].(map[string]any)["root_message"] = nil
	}), "If-Match", etag)
	var both map[string]any
	decode(t, a, &both)
	templates, _ := both["policy"].(map[string]any)["templates"].(map[string]any)
	if a.status != http.StatusOK || both["own_message_layout"] != true || templates["root_message"] != nil ||
		h.count(t, fmt.Sprintf(`SELECT count(*) FROM routes WHERE public_id = '%s' AND template_root_message IS NULL
			AND message_layout IS NOT NULL`, tid)) != 1 {
		t.Fatalf("layout with the template removed = %d %s", a.status, a.body)
	}
	diff, n = tr.lastUpdate()
	if _, ok := diff["/message_layout"]; n != audits+1 || !ok {
		t.Errorf("%d entries (was %d), diff %v", n, audits, diff)
	}
	if _, ok := diff["/policy/templates/root_message"]; !ok {
		t.Errorf("the entry does not name the template: %v", diff)
	}
}
