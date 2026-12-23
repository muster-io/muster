// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
)

// Hold the fakes across a restart to detect even an unsolicited edit that
// happened before the API became ready.
func TestProfileLabelsAndAnnotations(t *testing.T) {
	h := Start(t, FakesInProcess)
	r := h.StartReplica(t, ReplicaOptions{})
	c := &compact{mm: newMM(t, h, r)}
	api := c.api
	if a := putOrganization(api, func(o profileJSON) { o["message_label_exclusions"] = []string{"zone", "tmp_*"} }); a.status != http.StatusOK {
		t.Fatalf("set exclusions: %d %s", a.status, a.body)
	}
	dest := c.destination("profile", c.connection(50), fakemattermost.ChannelAlerts, nil, 50)
	route := c.routeOf("Profiles", "profiles", []string{"alertname", "cluster"}, []string{dest}, "")
	legacy := &layoutPreview{compact: c, h: h}
	second := api.json(http.MethodPost, "/api/v1/integrations", `{"name":"second","connection_mode":"webhook_only","static_labels":{},"duplicate_window_seconds":45,"heartbeat":{"enabled":false}}`, http.StatusCreated)["id"].(string)
	tokens := map[string]string{}
	for _, id := range []string{c.integration, second} {
		tokens[id] = api.json(http.MethodPost, "/api/v1/integrations/"+id+"/tokens", `{"name":"profile"}`, http.StatusCreated)["value"].(string)
	}
	start := readClock(t, r).Now.UTC().Add(-time.Hour).Truncate(time.Second)
	alert := func(name, fingerprint, pod, note string, at time.Time) profileJSON {
		return profileJSON{"status": "firing", "fingerprint": fingerprint, "startsAt": at, "endsAt": "0001-01-01T00:00:00Z",
			"labels":      profileJSON{"alertname": name, "cluster": "prod", "category": "profiles", "pod": pod, "zone": "eu", "tmp_private": "masked", "node": "A"},
			"annotations": profileJSON{"note": note, "detail": "same"}}
	}
	send := func(integration, name string, alerts ...profileJSON) {
		t.Helper()
		body := profileJSON{"version": "4", "receiver": "lab", "groupKey": `{}:{alertname="` + name + `"}`,
			"groupLabels": profileJSON{"alertname": name}, "status": alerts[0]["status"], "alerts": alerts}
		const processed = `SELECT count(*) FROM stored_snapshots WHERE state='processed'`
		before := h.count(t, processed)
		if code := postIngest(t, r.Ingest+"/api/v1/ingest", tokens[integration], draftJSON(t, body)); code != http.StatusAccepted {
			t.Fatalf("ingest: %d", code)
		}
		eventually(t, "the profile Snapshot to be processed", func() bool { return h.count(t, processed) > before })
	}
	block := func(id, kind string, s profileJSON) profileJSON {
		return profileJSON{"id": "MB0000000000" + id, "kind": kind, "settings": s}
	}
	first := profileJSON{"labels": []string{"zone"}, "aliases": profileJSON{"zone": "Location"}, "allow": []string{"zone"}}
	next := profileJSON{"labels": []string{"zone", "tmp_private"}, "aliases": profileJSON{"zone": "Region", "tmp_private": "Other"}}
	list := profileJSON{"labels": []string{"pod", "zone", "tmp_private"}, "limit": 5, "show_resolved": true, "format": "d"}
	blocks := []profileJSON{
		block("AA", "heading", profileJSON{}),
		block("AB", "labels", profileJSON{"source": "group"}),
		block("AC", "labels", profileJSON{"source": "common"}),
		block("AD", "labels", first), block("AE", "labels", next),
		block("AF", "labels", profileJSON{"source": "aggregate", "labels": []string{"pod"}, "distinct_values": "count"}),
		block("AG", "annotations", profileJSON{"annotations": []string{"detail", "optional"}, "differences": "hide"}),
		block("AH", "annotations", profileJSON{"annotations": []string{"note"}}),
		block("AJ", "alerts", list),
	}
	draft := profileJSON{"document": profileJSON{"blocks": blocks}, "channel": "telegram", "route_id": route, "language": "en"}
	preview := func(id string) []profileJSON {
		t.Helper()
		draft["alert_group_id"] = id
		out := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
		sections := make([]profileJSON, len(blocks))
		for i, v := range out["sections"].([]any) {
			sections[i] = v.(profileJSON)
			if sections[i]["id"] != blocks[i]["id"] {
				t.Fatalf("changed occurrence order: %v", sections)
			}
		}
		encoded := draftJSON(t, sections)
		if strings.Contains(encoded, `"alert_id"`) || strings.Contains(encoded, "masked") {
			t.Fatalf("internal ID or excluded value reached sections: %s", encoded)
		}
		return sections
	}
	firstAlert := alert("Pods", "same", "pod-a", "one", start)
	secondAlert := alert("Pods", "same", "pod-b", "two", start)
	send(c.integration, "Pods", firstAlert)
	group := c.groupOf("prod")
	c.root(c.number(group))
	c.settled()
	const stateSQL = `SELECT jsonb_agg(jsonb_build_array(id,desired_version,encode(desired_hash,'hex'),desired_payload) ORDER BY id)::text FROM deliveries`
	state, sends := h.text(t, stateSQL), legacy.sends()
	old := legacy.of(route, group, dest, "markdown", previewLayout)
	if old["valid"] != true || sends == 0 {
		t.Fatal("missing legacy preview or delivery")
	}
	first["aliases"] = profileJSON{"zone": false}
	draft["alert_group_id"] = group
	profileFieldError(t, api.do(http.MethodPost, profilePreviews, draftJSON(t, draft)), "/document/blocks/3/settings/aliases/zone")
	first["aliases"] = profileJSON{"zone": "Location"}
	preview(group)
	r.Restart(t)
	c.settled()
	if !reflect.DeepEqual(old, legacy.of(route, group, dest, "markdown", previewLayout)) || state != h.text(t, stateSQL) || sends != legacy.sends() {
		t.Fatal("preview or restart changed a C-38 preview, a Desired state or messenger traffic")
	}
	send(second, "Pods", secondAlert)
	check := func(episode float64, note string) {
		t.Helper()
		s := preview(group)
		if s[8]["firing_count"] != float64(2) || len(s[8]["rows"].([]any)) != 2 || s[5]["output"] != "pod: 2 values" ||
			!strings.Contains(s[1]["output"].(string), "cluster: prod") || s[3]["output"] != "Location: eu" || s[4]["status"] != "empty" {
			t.Fatalf("shared fingerprint, count or exclusion: %v", s)
		}
		for _, i := range []int{7, 8} {
			seen := map[string]bool{}
			for _, item := range s[i]["rows"].([]any) {
				row := item.(profileJSON)
				id := row["integration_id"].(string)
				want, value, field := episode, note, "annotations"
				if id == second {
					want, value = 1, "two"
				}
				if i == 8 {
					field = "labels"
					value = map[string]string{c.integration: "pod-a", second: "pod-b"}[id]
				}
				values := row[field].([]any)
				if seen[id] || tokens[id] == "" || row["episode"] != want || row["fingerprint"] != "same" || len(values) != 1 ||
					values[0].(profileJSON)["values"].([]any)[0] != value {
					t.Fatalf("wrong episode or values: %v", row)
				}
				seen[id] = true
			}
			if len(seen) != 2 {
				t.Fatalf("missing membership: %v", s[i])
			}
		}
	}
	check(1, "one")
	next["allow"] = []string{"zone"}
	if s := preview(group); s[4]["status"] != "empty" {
		t.Fatalf("alias repeated: %v", s)
	}
	next["repeat"] = true
	if s := preview(group); s[4]["output"] != "Region: eu" {
		t.Fatalf("explicit repeat: %v", s)
	}
	next["repeat"] = false
	first["enabled"] = false
	if s := preview(group); s[4]["output"] != "Region: eu" {
		t.Fatalf("hidden block claimed the value: %v", s)
	}
	first["enabled"] = true
	firstAlert["status"], firstAlert["endsAt"] = "resolved", start.Add(time.Minute)
	send(c.integration, "Pods", firstAlert)
	firstAlert = alert("Pods", "same", "pod-a", "again", start.Add(2*time.Minute))
	send(c.integration, "Pods", firstAlert)
	check(2, "again")
	secondAlert["status"], secondAlert["endsAt"] = "resolved", start.Add(3*time.Minute)
	send(second, "Pods", secondAlert)
	c.command(group, "resolve")
	advance(t, r, 1+int(h.count(t, `SELECT grace_period_seconds FROM routes WHERE name='Profiles'`)))
	eventually(t, "the latest episode to move", func() bool {
		return h.count(t, `SELECT count(*) FROM alert_group_alerts WHERE state='moved' AND episode=2`) == 1
	})
	if s := preview(group); s[8]["firing_count"] != float64(0) || s[8]["resolved_count"] != float64(1) ||
		len(s[8]["rows"].([]any)) != 1 || s[8]["rows"].([]any)[0].(profileJSON)["integration_id"] != second {
		t.Fatalf("an earlier membership returned: %v", s)
	}

	// Two active Alerts agree. Only the resolved Alert, outside the limit,
	// differs. A missing optional key is not the empty string.
	mixed := []profileJSON{alert("Mixed", "m1", "p-1", "red", start), alert("Mixed", "m2", "p-2", "red", start), alert("Mixed", "m3", "p-3", "blue", start)}
	for _, a := range mixed[:2] {
		a["labels"].(profileJSON)["optional"] = ""
		a["annotations"].(profileJSON)["optional"] = ""
	}
	mixed[2]["labels"].(profileJSON)["node"] = "B"
	mixed[2]["annotations"].(profileJSON)["detail"] = "different"
	send(second, "Mixed", mixed...)
	group = h.text(t, `SELECT public_id FROM alert_groups WHERE group_key_values->>'alertname'='Mixed'`)
	mixed[2]["status"], mixed[2]["endsAt"] = "resolved", start.Add(2*time.Minute)
	send(second, "Mixed", mixed...)
	list["limit"] = 2
	for _, show := range []bool{true, false} {
		list["show_resolved"] = show
		s := preview(group)
		if len(s[8]["rows"].([]any)) != 2 || (s[8]["resolved_count"] == float64(1)) != show ||
			strings.Contains(s[2]["output"].(string), "node: A") == show || strings.Contains(s[6]["output"].(string), "detail: same") == show ||
			strings.Contains(s[2]["output"].(string), "optional") == show || strings.Contains(s[6]["output"].(string), "optional") == show {
			t.Fatalf("resolved visibility %v: %v", show, s)
		}
	}

	list["show_resolved"], list["limit"] = true, 5
	large := make([]profileJSON, 1001)
	for i := range large {
		large[i] = alert("Large", fmt.Sprintf("large-%d", i), fmt.Sprintf("pod-%d", i), "shared", start.Add(-time.Duration(i)*time.Second))
	}
	large[1000]["labels"].(profileJSON)["node"] = "B"
	large[1000]["annotations"].(profileJSON)["detail"] = "different"
	send(second, "Large", large...)
	group = h.text(t, `SELECT public_id FROM alert_groups WHERE group_key_values->>'alertname'='Large'`)
	s := preview(group)
	if s[8]["firing_count"] != float64(1001) || len(s[8]["rows"].([]any)) != 5 || s[5]["output"] != "pod: 1001 values" ||
		strings.Contains(s[2]["output"].(string), "node") || s[6]["status"] != "empty" {
		t.Fatalf("comparison was limited: %v", s)
	}
}
