// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muster-io/muster/internal/clock"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/logging"
	"github.com/muster-io/muster/internal/messageprofiles"
	"github.com/muster-io/muster/internal/messages"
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
		if id == "" {
			delete(draft, "alert_group_id")
		} else {
			draft["alert_group_id"] = id
		}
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
	// This rule comes after creation. Only the draft selects its ID. The
	// two Alerts have the same fingerprint and their own episode numbers.
	link := api.json(http.MethodPost, "/api/v1/link-rules", `{"name":"Pod","matchers":[],
		"scope":{"type":"label_value","label":"pod"},"url_template":"https://pods.example.org/{{ .Value }}"}`, http.StatusCreated)
	linkSettings := profileJSON{"rules": []string{link["id"].(string)}, "placement": "label"}
	blocks = append(blocks, block("AK", "links", linkSettings))
	draft["document"].(profileJSON)["blocks"] = blocks
	checkThread := func(id string) {
		t.Helper()
		root := preview(id)
		draft["event"] = "alerts_added"
		reply := preview(id)
		delete(draft, "event")
		for _, field := range []string{"firing_count", "resolved_count"} {
			if root[8][field] != reply[8][field] {
				t.Fatalf("Thread count %s %v / %v", field, root[8], reply[8])
			}
		}
		before, after := root[8]["rows"].([]any), reply[8]["rows"].([]any)
		if len(before) != len(after) {
			t.Fatalf("Thread rows %v / %v", before, after)
		}
		for i, row := range before {
			for _, field := range []string{"fingerprint", "integration_id", "episode"} {
				if row.(profileJSON)[field] != after[i].(profileJSON)[field] {
					t.Fatalf("Thread identity %v / %v", before, after)
				}
			}
		}
		// A value in a singleton can have its first inline occurrence
		// in a Root Labels block. Only the Thread's Alerts block remains.
		urls := func(section profileJSON) []string {
			var hrefs []string
			for _, raw := range section["links"].(profileJSON)["items"].([]any) {
				hrefs = append(hrefs, raw.(profileJSON)["href"].(string))
			}
			return hrefs
		}
		if !reflect.DeepEqual(urls(root[9]), urls(reply[9])) {
			t.Fatalf("Thread URLs %v / %v", root[9], reply[9])
		}
	}
	check := func(episode float64, note string) {
		t.Helper()
		s := preview(group)
		if s[8]["firing_count"] != float64(2) || len(s[8]["rows"].([]any)) != 2 || s[5]["output"] != "pod: 2 values" ||
			!strings.Contains(s[1]["output"].(string), "cluster: prod") || s[3]["output"] != "Location: eu" || s[4]["status"] != "empty" {
			t.Fatalf("shared fingerprint, count or exclusion: %v", s)
		}
		urls := s[9]["links"].(profileJSON)["items"].([]any)
		if len(urls) != 2 {
			t.Fatalf("missing links for equal fingerprints: %v", s)
		}
		for _, item := range urls {
			l := item.(profileJSON)
			if l["block_id"] != blocks[8]["id"] || l["inline"] != true || l["row_index"] == nil {
				t.Fatalf("URL lost its row: %v", l)
			}
			row := s[8]["rows"].([]any)[int(l["row_index"].(float64))].(profileJSON)
			want := map[string]string{c.integration: "pod-a", second: "pod-b"}[row["integration_id"].(string)]
			if l["href"] != "https://pods.example.org/"+want {
				t.Fatalf("wrong Integration: %v %v", l, row)
			}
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
	checkThread(group)
	c.settled()
	if text := c.root(c.number(group)).attachment(t).Text; strings.Count(text, "pod-a") != 1 || strings.Count(text, "pod-b") != 1 || strings.Contains(text, "~~pod-") {
		t.Fatalf("Compact repeated a superseded membership: %s", text)
	}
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
	} else if items := s[9]["links"].(profileJSON)["items"].([]any); len(items) != 1 || items[0].(profileJSON)["href"] != "https://pods.example.org/pod-b" {
		t.Fatalf("moved Alert contributed a link: %v", items)
	}
	checkThread(group)
	linkSettings["enabled"] = false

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
	large[1000]["startsAt"] = start.Add(-2 * time.Hour)
	large[1000]["generatorURL"] = "https://source.example.org/first"
	send(second, "Large", large...)
	group = h.text(t, `SELECT public_id FROM alert_groups WHERE group_key_values->>'alertname'='Large'`)
	snapshot := h.text(t, `SELECT public_id FROM stored_snapshots WHERE source='webhook' AND state='processed' ORDER BY id DESC LIMIT 1`)
	s := preview(group)
	if s[8]["firing_count"] != float64(1001) || len(s[8]["rows"].([]any)) != 5 || s[5]["output"] != "pod: 1001 values" ||
		strings.Contains(s[2]["output"].(string), "node") || s[6]["status"] != "empty" {
		t.Fatalf("comparison was limited: %v", s)
	}
	another := api.json(http.MethodPost, "/api/v1/link-rules", `{"name":"Details","matchers":[],
		"scope":{"type":"label_value","label":"pod"},"url_template":"https://detail.example.org/{{ .Labels.node }}/{{ .Value }}"}`, http.StatusCreated)
	linkSettings["rules"], linkSettings["enabled"] = []string{link["id"].(string), another["id"].(string)}, true
	list["limit"], list["order"] = 1, "oldest"
	checkOldest := func(id, source string, episode float64) {
		t.Helper()
		s := preview(id)
		rows := s[8]["rows"].([]any)
		if s[8]["firing_count"] != float64(1001) || len(rows) != 1 || rows[0].(profileJSON)["fingerprint"] != "large-1000" || id != "" && rows[0].(profileJSON)["episode"] != episode {
			t.Fatalf("oldest membership: %v", s[8])
		}
		items := s[9]["links"].(profileJSON)["items"].([]any)
		want := []string{"https://pods.example.org/pod-1000", "https://detail.example.org/B/pod-1000", "https://source.example.org/" + source}
		if len(items) != len(want) {
			t.Fatalf("outside sample: %v", items)
		}
		for i, item := range items {
			l := item.(profileJSON)
			if l["href"] != want[i] || l["inline"] != (i == 0) || l["block_id"] != blocks[8]["id"] || l["row_index"] != float64(0) || strings.Count(s[8]["output"].(string), want[i]) != 1 {
				t.Fatalf("source %s: %v / %v", source, l, s[8])
			}
		}
	}
	checkOldest(group, "first", 1)
	checkThread(group)
	// Thread link visibility is independent of the Root. The same query
	// must supply Source and both label rules before any selected event.
	linkSettings["enabled"] = false
	draft["document"].(profileJSON)["thread"] = profileJSON{"links_enabled": true}
	for _, event := range []string{"alerts_added", "alert_replaced", "reopened", "snooze_ended", "resolved"} {
		draft["event"] = event
		checkOldest(group, "first", 1)
	}
	delete(draft, "event")
	delete(draft["document"].(profileJSON), "thread")
	linkSettings["enabled"] = true
	draft["stored_snapshot_id"] = snapshot
	checkOldest("", "first", 0)
	delete(draft, "stored_snapshot_id")

	// Neither the displayed row nor the template sample contains node B.
	// Its aggregate still owns both URLs and the original .Labels.pod.
	var nodeRules []string
	for _, name := range []string{"history", "charts"} {
		rule := api.json(http.MethodPost, "/api/v1/link-rules", draftJSON(t, profileJSON{
			"name": name, "matchers": []profileJSON{}, "scope": profileJSON{"type": "label_value", "label": "node"},
			"url_template": "https://" + name + ".example.org/{{ .Value }}/{{ .Labels.pod }}/{{ len .Alerts }}",
		}), http.StatusCreated)
		nodeRules = append(nodeRules, rule["id"].(string))
	}
	countSettings, podRules := blocks[5]["settings"], linkSettings["rules"]
	blocks[5]["settings"] = profileJSON{"labels": []string{"node"}, "distinct_values": "unique"}
	linkSettings["rules"], list["order"] = nodeRules, "newest"
	for _, id := range []string{group, ""} {
		if id == "" {
			draft["stored_snapshot_id"] = snapshot
		}
		s := preview(id)
		items := s[9]["links"].(profileJSON)["items"].([]any)
		if len(items) != 4 || s[8]["rows"].([]any)[0].(profileJSON)["fingerprint"] != "large-0" {
			t.Fatalf("aggregate links: %v / %v", items, s[8])
		}
		for i, name := range []string{"history", "charts"} {
			item := items[2*i+1].(profileJSON)
			want := "https://" + name + ".example.org/B/pod-1000/1000"
			if item["block_id"] != blocks[5]["id"] || item["row_index"] != nil || item["value_index"] != float64(1) ||
				item["href"] != want || item["inline"] != (i == 0) || strings.Count(s[5]["output"].(string), want) != 1 {
				t.Fatalf("missing URL on node B: %v / %v", item, s[5])
			}
		}
	}
	delete(draft, "stored_snapshot_id")
	blocks[5]["settings"], linkSettings["rules"], list["order"] = countSettings, podRules, "oldest"
	last := large[1000]
	last["status"], last["endsAt"] = "resolved", start.Add(-90*time.Minute)
	send(second, "Large", large[0], last)
	last["status"], last["endsAt"], last["startsAt"] = "firing", "0001-01-01T00:00:00Z", start.Add(-time.Hour)
	last["generatorURL"] = "https://source.example.org/refire"
	send(second, "Large", large[0], last)
	checkOldest(group, "refire", 2)

	// Both Alerts with pod-1000 fall outside the 1000 newest Alerts.
	// The newer one owns the pair, even when only the oldest is shown.
	older := alert("Large", "large-1001", "pod-1000", "shared", start.Add(-3*time.Hour))
	older["labels"].(profileJSON)["node"] = "C"
	send(second, "Large", append(large, older)...)
	snapshot = h.text(t, `SELECT public_id FROM stored_snapshots WHERE source='webhook' AND state='processed' ORDER BY id DESC LIMIT 1`)
	for _, id := range []string{group, ""} {
		if id == "" {
			draft["stored_snapshot_id"] = snapshot
		}
		list["limit"] = 1
		s := preview(id)
		if s[8]["firing_count"] != float64(1002) || s[8]["rows"].([]any)[0].(profileJSON)["fingerprint"] != "large-1001" ||
			len(s[9]["links"].(profileJSON)["items"].([]any)) != 0 {
			t.Fatalf("hidden owner transferred its URLs: %v / %v", s[8], s[9])
		}
		list["limit"] = 2
		s = preview(id)
		items := s[9]["links"].(profileJSON)["items"].([]any)
		if len(items) != 3 || items[1].(profileJSON)["href"] != "https://detail.example.org/B/pod-1000" {
			t.Fatalf("wrong shared pod owner: %v", items)
		}
		for _, item := range items {
			if item.(profileJSON)["row_index"] != float64(1) {
				t.Fatalf("wrong row for %v", item)
			}
		}
	}
}

// Pause the renderer at a real SQL statement boundary. The webhook goes
// through the running server and commits on a separate connection.
type profileReadBarrier struct {
	readGroup, readAlerts bool
	join                  func()
}

func (b *profileReadBarrier) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	switch {
	case strings.Contains(q.SQL, "-- name: GetRenderGroup "):
		b.readGroup = true
	case strings.Contains(q.SQL, "-- name: GetProfileAlerts ") && b.readGroup && !b.readAlerts:
		b.readAlerts = true
		b.join()
	}
	return ctx
}

func (*profileReadBarrier) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestProfilePreviewConcurrentTitleChange(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c := &compact{mm: newMM(t, h, r)}
	dest := c.destination("profile", c.connection(50), fakemattermost.ChannelAlerts, nil, 50)
	route := c.routeOf("By cluster", "links", []string{"cluster"}, []string{dest}, "")
	fire := func(name, iface string) string {
		return c.fire(iface, name, map[string]string{"summary": iface},
			map[string]string{"category": "links", "cluster": "x", "if": iface})
	}
	group := fire("LinkDown", "eth0")
	barrier := &profileReadBarrier{join: func() {
		if other := fire("HighLatency", "eth1"); other != group {
			t.Fatalf("second Alert joined %s, expected %s", other, group)
		}
	}}
	cfg, err := pgxpool.ParseConfig(h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Tracer = barrier
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	renderer := messages.New(messages.Config{DB: db, OrgID: h.count(t, "SELECT id FROM organizations"),
		Business: clock.NewManual(readClock(t, r).Now), Real: clock.Real{}, PublicURL: r.App,
		Log: logging.New(io.Discard, logging.LevelInfo)})
	blocks := []messageprofiles.Block{
		{ID: "MB0000000000AA", Kind: "heading", Settings: profileJSON{}},
		{ID: "MB0000000000AB", Kind: "labels", Settings: profileJSON{"source": "group", "aliases": profileJSON{"cluster": "Region"}}},
		{ID: "MB0000000000AC", Kind: "alerts", Settings: profileJSON{}},
	}
	in := messages.ProfileRequest{PreviewRequest: messages.PreviewRequest{AlertGroupID: group, RouteID: route, Format: messages.MarkupHTML}, Blocks: blocks}
	before, err := renderer.PreviewProfile(t.Context(), in)
	if err != nil || !barrier.readAlerts || !strings.Contains(before.Sections[0].Output, "LinkDown") ||
		!strings.Contains(before.Sections[1].Output, "Region: x") || before.Sections[2].Block.Firing != 1 {
		t.Fatalf("mixed versions in preview: %+v, %v", before.Sections, err)
	}
	var document []profileJSON
	for _, b := range blocks {
		document = append(document, profileJSON{"id": b.ID, "kind": b.Kind, "settings": b.Settings})
	}
	draft := profileJSON{"document": profileJSON{"blocks": document}, "channel": "telegram", "route_id": route, "alert_group_id": group}
	after := c.api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)["sections"].([]any)
	if !strings.Contains(after[0].(profileJSON)["output"].(string), "cluster=x") || after[1].(profileJSON)["status"] != "empty" ||
		after[2].(profileJSON)["firing_count"] != float64(2) {
		t.Fatalf("new title, pair ownership or membership: %+v", after)
	}
}
