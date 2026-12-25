// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
)

// TestProfileAlertLists exercises the same draft against an example, the
// original Stored Snapshot and the Alert Group after four Alerts resolve.
func TestProfileAlertLists(t *testing.T) {
	h := Start(t, FakesInProcess)
	r := h.StartReplica(t, ReplicaOptions{})
	c := &compact{mm: newMM(t, h, r)}
	api := c.api
	if a := putOrganization(api, func(o profileJSON) { o["instance_labels"] = []string{"pod"} }); a.status != http.StatusOK {
		t.Fatalf("instance labels: %s", a.body)
	}
	dest := c.destination("list", c.connection(50), fakemattermost.ChannelAlerts, nil, 50)
	route := c.routeOf("Alert lists", "profiles", []string{"alertname"}, []string{dest}, "")
	token := api.json(http.MethodPost, "/api/v1/integrations/"+c.integration+"/tokens", `{"name":"lists"}`, http.StatusCreated)["value"].(string)
	start := readClock(t, r).Now.UTC().Add(-time.Hour).Truncate(time.Second)
	send := func(name string, alerts []profileJSON) string {
		t.Helper()
		body := profileJSON{"version": "4", "receiver": "lab", "groupKey": `{}:{alertname="` + name + `"}`,
			"groupLabels": profileJSON{"alertname": name}, "status": "firing", "alerts": alerts}
		const processed = `SELECT count(*) FROM stored_snapshots WHERE source='webhook' AND state='processed'`
		before := h.count(t, processed)
		if code := postIngest(t, r.Ingest+"/api/v1/ingest", token, draftJSON(t, body)); code != http.StatusAccepted {
			t.Fatalf("ingest: %d", code)
		}
		eventually(t, "Alert list Snapshot", func() bool { return h.count(t, processed) > before })
		return h.text(t, fmt.Sprintf(`SELECT public_id FROM alert_groups WHERE group_key_values->>'alertname'='%s'`, name))
	}
	makeAlert := func(name string, i int, pod string) profileJSON {
		labels := profileJSON{"alertname": name, "category": "profiles", "node": fmt.Sprintf("node-%d", i)}
		if pod != "" {
			labels["pod"] = pod
		}
		// The last resolved Alert has a display label but no sort key.
		if i != 5 && pod != "" {
			labels["rack"] = pod
		}
		return profileJSON{"status": "firing", "fingerprint": fmt.Sprintf("%s-%d", name, i), "startsAt": start.Add(time.Duration(i) * time.Second),
			"endsAt": "0001-01-01T00:00:00Z", "labels": labels, "annotations": profileJSON{"note": fmt.Sprintf("detail %d\nnext <line>", i)}}
	}
	var mixed, ten []profileJSON
	for i, pod := range []string{"pod-10", "pod-2", "pod-11", "pod-3", "pod-1", "pod-5"} {
		mixed = append(mixed, makeAlert("Mixed", i, pod))
		if i > 0 {
			mixed[i]["labels"].(profileJSON)["site"] = "east"
		}
	}
	group := send("Mixed", mixed)
	snapshot := h.text(t, `SELECT public_id FROM stored_snapshots WHERE source='webhook' AND state='processed' ORDER BY id DESC LIMIT 1`)
	for i := 2; i < len(mixed); i++ {
		mixed[i]["status"], mixed[i]["endsAt"] = "resolved", start.Add(time.Duration(i)*time.Minute)
	}
	send("Mixed", mixed)
	// Resolving a batch gives every membership the same ended_at. Check
	// the stable tie-breaker independent of webhook insertion order.
	closed := h.text(t, `SELECT string_agg(fingerprint, ',' ORDER BY id)
		FROM alerts WHERE fingerprint IN ('Mixed-2','Mixed-3','Mixed-4','Mixed-5')`)
	wantOrder := append([]string{"Mixed-1", "Mixed-0"}, strings.Split(closed, ",")...)
	for i := range 10 {
		ten = append(ten, makeAlert("Ten", i, fmt.Sprintf("pod-%d", 10-i)))
	}
	many := send("Ten", ten)
	one := send("Single", []profileJSON{makeAlert("Single", 0, "")})
	// A legal empty label name sorts before node. The two keys imply
	// opposite orders. Both the database and the webhook must pick "".
	unnamed := []profileJSON{makeAlert("Unnamed", 0, ""), makeAlert("Unnamed", 1, "")}
	unnamed[0]["labels"].(profileJSON)[""] = "host-10"
	unnamed[1]["labels"].(profileJSON)[""] = "host-2"
	unnamedGroup := send("Unnamed", unnamed)
	unnamedSnapshot := h.text(t, `SELECT public_id FROM stored_snapshots WHERE source='webhook' AND state='processed' ORDER BY id DESC LIMIT 1`)
	for _, id := range []string{group, many, one, unnamedGroup} {
		c.root(c.number(id))
	}
	c.settled()
	traffic := &layoutPreview{compact: c, h: h}
	before := traffic.sends()
	const profiles = "SELECT count(*) FROM message_profiles"
	saved := h.count(t, profiles)
	block := profileJSON{"id": "MB0000000000AB", "kind": "alerts"}
	doc := profileJSON{"blocks": []profileJSON{{"id": "MB0000000000AA", "kind": "heading", "settings": profileJSON{}}, block}}
	draft := profileJSON{"document": doc, "route_id": route, "channel": "telegram", "language": "en"}
	preview := func(settings profileJSON) profileJSON {
		t.Helper()
		block["settings"] = settings
		out := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
		return out["sections"].([]any)[1].(profileJSON)
	}
	refuse := func(s profileJSON, field string) {
		t.Helper()
		block["settings"] = s
		for _, a := range []answer{
			api.do(http.MethodPost, profilePreviews, draftJSON(t, draft)),
			api.do(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Refused", "document": doc})),
		} {
			profileFieldError(t, a, "/document/blocks/1/settings/"+field)
			if s["format"] == "a" && !strings.Contains(string(a.body), "Use D") {
				t.Fatalf("missing D suggestion: %s", a.body)
			}
		}
	}
	if part := preview(profileJSON{}); part["status"] != "rendered" || !strings.Contains(part["output"].(string), "checkout-1") {
		t.Fatalf("example: %v", part)
	}
	draft["stored_snapshot_id"] = snapshot
	if part := preview(profileJSON{"limit": 1}); part["firing_count"] != float64(6) || part["alerts"].(profileJSON)["more_firing"] != float64(5) ||
		!strings.Contains(part["output"].(string), "pod-1") {
		t.Fatalf("original Snapshot: %v", part)
	}
	if part := preview(profileJSON{"order": "label", "order_label": "category", "limit": 1}); part["rows"].([]any)[0].(profileJSON)["fingerprint"] != "Mixed-0" {
		t.Fatalf("equal sort values changed webhook order: %v", part)
	}
	delete(draft, "stored_snapshot_id")
	for field, id := range map[string]string{"stored_snapshot_id": unnamedSnapshot, "alert_group_id": unnamedGroup} {
		draft[field] = id
		for range 3 {
			part := preview(profileJSON{"limit": 1})
			row := part["rows"].([]any)[0].(profileJSON)
			if row["fingerprint"] != "Unnamed-1" || !slices.Equal(strs(row["labels"], "key"), []string{""}) ||
				!strings.Contains(part["output"].(string), "host-2") {
				t.Fatalf("unstable identifier at %s: %v", field, part)
			}
		}
		delete(draft, field)
	}
	draft["alert_group_id"] = group
	for _, tc := range []struct {
		labels any
		inline bool
	}{
		{"distinguishing", true}, {"all_differences", false}, {[]string{"pod"}, true}, {[]string{"pod", "node"}, false}, {"all", false},
	} {
		for _, format := range []string{"a", "b", "c", "d"} {
			s := profileJSON{"format": format, "labels": tc.labels, "limit": 20, "label_priority": []string{"node"}}
			if format == "a" && !tc.inline {
				refuse(s, "labels")
				continue
			}
			part := preview(s)
			list := part["alerts"].(profileJSON)
			rows := part["rows"].([]any)
			if part["status"] != "rendered" || list["format"] != format || len(list["rows"].([]any)) != 6 ||
				!slices.Equal(strs(rows, "fingerprint"), wantOrder) {
				t.Fatalf("%v/%s: %v", tc.labels, format, part)
			}
			for i, item := range rows {
				row := item.(profileJSON)
				if row["integration_id"] != c.integration || row["episode"] != float64(1) || row["resolved"] != (i >= 2) {
					t.Fatalf("identity: %v", row)
				}
			}
		}
	}
	refuse(profileJSON{"format": "a", "annotations": []string{"note"}}, "annotations")
	refuse(profileJSON{"limit": 21}, "limit")
	refuse(profileJSON{"order": "label"}, "order")
	refuse(profileJSON{"resolved_order": "label"}, "resolved_order")
	refuse(profileJSON{"label_priority": []string{"pod", "pod"}}, "label_priority/1")
	s := profileJSON{"format": "d", "labels": []string{"pod"}, "annotations": []string{"note"}, "limit": 20,
		"order": "oldest", "resolved_order": "label", "resolved_order_label": "rack"}
	part := preview(s)
	if got := strs(part["rows"], "fingerprint"); !slices.Equal(got, []string{"Mixed-0", "Mixed-1", "Mixed-4", "Mixed-3", "Mixed-2", "Mixed-5"}) {
		t.Fatalf("named sort with missing value: %v", got)
	}
	for i, row := range part["alerts"].(profileJSON)["rows"].([]any) {
		item := row.(profileJSON)
		value := item["output"].(string)
		if item["row_index"] != float64(i) || !strings.Contains(value, "detail ") || !strings.Contains(value, "&lt;line&gt;") ||
			i >= 2 && (strings.Count(value, "<s>") != 3 || strings.Count(value, "</s>") != 3) {
			t.Fatalf("resolved lines: %v", item)
		}
	}
	s["resolved_style"] = "emoji"
	part = preview(s)
	list := part["alerts"].(profileJSON)
	if !strings.HasPrefix(list["rows"].([]any)[2].(profileJSON)["output"].(string), list["resolved_emoji"].(string)+" ") ||
		strings.Contains(part["output"].(string), "<s>") {
		t.Fatalf("resolved emoji: %v", part)
	}
	s = profileJSON{"limit": 1, "format": "a"}
	for _, tc := range []struct{ lang, want string }{{"en", "1 more firing and 4 resolved"}, {"ru", "Ещё 1 активный и 4 закрытых"}} {
		draft["language"] = tc.lang
		part = preview(s)
		list = part["alerts"].(profileJSON)
		out := part["output"].(string)
		if !strings.Contains(out, tc.want) || strings.Count(out, "</a>") != 1 || !strings.HasSuffix(list["more_url"].(string), "/"+group) ||
			list["more_firing"] != float64(1) || list["more_resolved"] != float64(4) || !strings.HasPrefix(out, "pod: pod-2") {
			t.Fatalf("mixed: %v", part)
		}
	}
	draft["language"] = "en"
	for _, tc := range []struct {
		show     bool
		resolved float64
	}{{true, 4}, {false, 0}} {
		empty := preview(profileJSON{"limit": 1, "order": "oldest", "labels": []string{"site"}, "show_resolved": tc.show})
		more := empty["alerts"].(profileJSON)
		if len(more["rows"].([]any)) != 0 || more["more_firing"] != float64(2) || more["more_resolved"] != tc.resolved ||
			!strings.HasPrefix(empty["output"].(string), "<a href=") || strings.Count(empty["output"].(string), "</a>") != 1 {
			t.Fatalf("empty first row: %v", empty)
		}
	}
	s["show_resolved"] = false
	part = preview(s)
	if part["resolved_count"] != float64(0) || part["alerts"].(profileJSON)["more_resolved"] != float64(0) ||
		strings.Contains(part["output"].(string), "resolved") {
		t.Fatalf("hidden: %v", part)
	}
	draft["alert_group_id"] = many
	part = preview(s)
	if !strings.Contains(part["output"].(string), "9 more firing") || len(part["rows"].([]any)) != 1 {
		t.Fatalf("ten: %v", part)
	}
	draft["alert_group_id"] = one
	part = preview(profileJSON{"labels": []string{"absent"}})
	if part["status"] != "empty" || part["output"] != "" || len(part["alerts"].(profileJSON)["rows"].([]any)) != 0 {
		t.Fatalf("empty single: %v", part)
	}
	if saved != h.count(t, profiles) || before != traffic.sends() {
		t.Fatal("a preview or refused save wrote a profile or sent a message")
	}
}
