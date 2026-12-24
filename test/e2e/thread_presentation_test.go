// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeserver"
)

func threadSnapshot(t *testing.T, h *Harness, r *Replica, token, name string, alerts ...profileJSON) {
	t.Helper()
	const processed = `SELECT count(*) FROM stored_snapshots WHERE state='processed'`
	before := h.count(t, processed)
	body := profileJSON{"version": "4", "receiver": "lab", "groupKey": `{}:{alertname="` + name + `"}`,
		"groupLabels": profileJSON{"alertname": name}, "status": alerts[0]["status"], "alerts": alerts}
	if code := postIngest(t, r.Ingest+"/api/v1/ingest", token, draftJSON(t, body)); code != http.StatusAccepted {
		t.Fatalf("ingest %s: %d", name, code)
	}
	eventually(t, "processed "+name, func() bool { return h.count(t, processed) > before })
}

func threadAlert(name, fp, pod, note string, at time.Time) profileJSON {
	return profileJSON{"fingerprint": fp, "status": "firing", "startsAt": at, "endsAt": "0001-01-01T00:00:00Z",
		"generatorURL": "https://prom.example.org/" + pod,
		"labels":       profileJSON{"category": "thread", "alertname": name, "cluster": name, "pod": pod, "rack": "rack" + pod, "secret": "private"},
		"annotations":  profileJSON{"why": note}}
}

// One collector contains two Integrations' equal fingerprints. Hold only
// this delivery's batching deadline, never the ingestion or rendering path.
func TestThreadPresentation(t *testing.T) {
	h := Start(t, FakesInProcess)
	r := h.StartReplica(t, ReplicaOptions{})
	c := &compact{mm: newMM(t, h, r)}
	api := c.api
	dest := c.destination("thread", c.connection(50), fakemattermost.ChannelAlerts, nil, 50)
	route := c.routeOf("Thread", "thread", []string{"alertname", "cluster"}, []string{dest}, "")
	preset := readBuiltinProfiles(t, api)["compact"]
	profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Thread", "source_id": preset["id"]}), http.StatusCreated)
	doc := profile["document"].(profileJSON)
	_, list := profileBlock(t, doc, "alerts")
	list["settings"] = profileJSON{"format": "d", "single": "all", "labels": []string{"pod", "zone", "secret"}, "exclude": []string{"secret"}, "annotations": []string{"why"}, "order": "label", "order_label": "pod"}
	_, links := profileBlock(t, doc, "links")
	links["settings"] = profileJSON{"rules": "all", "placement": "shared"}
	doc["thread"] = profileJSON{"placement": "beside_alert", "limit": 2}
	profile = api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
	c.settled()
	const integrations = "/api/v1/integrations"
	integration := func(zone string) string {
		return draftJSON(t, profileJSON{"name": "second", "connection_mode": "webhook_only", "static_labels": profileJSON{"zone": zone}, "duplicate_window_seconds": 45, "heartbeat": profileJSON{"enabled": false}})
	}
	second := api.json(http.MethodPost, integrations, integration("originalzone"), http.StatusCreated)["id"].(string)
	token := func(id string) string {
		return api.json(http.MethodPost, integrations+"/"+id+"/tokens", `{"name":"events"}`, http.StatusCreated)["value"].(string)
	}
	firstToken, secondToken := token(c.integration), token(second)
	start := readClock(t, r).Now.UTC().Add(-time.Hour).Truncate(time.Second)
	send := func(token string, alert profileJSON) { t.Helper(); threadSnapshot(t, h, r, token, "Thread", alert) }
	send(firstToken, threadAlert("Thread", "base", "base", "base", start))
	group := c.groupOf("Thread")
	root := c.root(c.number(group))
	c.settled()
	h.exec(t, `UPDATE deliveries SET thread_batch_until=created_at+interval '5 minutes' WHERE alert_group_id=(SELECT id FROM alert_groups WHERE public_id='`+group+`')`)
	first := threadAlert("Thread", "same", "pod10", "eastold", start)
	secondAlert := threadAlert("Thread", "same", "pod2", "westold", start)
	send(firstToken, first)
	send(secondToken, secondAlert)
	const collect = ` FROM thread_replies WHERE state='collecting' AND event='alerts_added'`
	if h.count(t, `SELECT count(*)`+collect+` AND cardinality(event_seqs)=2 AND fingerprints='{same}'
  AND (event_data->(event_seqs[1]::text)#>>'{alerts,0,alert_id}')<>(event_data->(event_seqs[2]::text)#>>'{alerts,0,alert_id}')
  AND event_data->(event_seqs[1]::text)#>>'{alerts,0,episode}'='1' AND event_data->(event_seqs[2]::text)#>>'{alerts,0,episode}'='1'`) != 1 {
		t.Fatal("collector dropped an Integration or its original episode")
	}
	seq1, seq2 := h.count(t, `SELECT event_seqs[1]`+collect), h.count(t, `SELECT event_seqs[2]`+collect)
	path := integrations + "/" + second
	api.json(http.MethodPut, path, integration("laterzone"), http.StatusOK, "If-Match", api.do(http.MethodGet, path, "").header.Get("ETag"))
	secondAlert = threadAlert("Thread", "same", "pod2", "continued", start.Add(time.Minute))
	send(secondToken, secondAlert)
	first["status"], first["endsAt"] = "resolved", start.Add(2*time.Minute)
	send(firstToken, first)
	// Freeze the existing batch before the refire opens another collection.
	h.exec(t, `UPDATE thread_replies SET state='pending' WHERE state='collecting'`)
	send(firstToken, threadAlert("Thread", "same", "refire", "again", start.Add(3*time.Minute)))
	c.settled()
	const waiting = ` FROM thread_replies WHERE event='alerts_added' AND cardinality(event_seqs)=2`
	if h.count(t, `SELECT count(*) FROM alerts WHERE fingerprint='same' AND (episode=2 OR labels->>'zone'='laterzone')`) != 2 {
		t.Fatal("missing refire or Static label change")
	}
	preview := func(seq int64, want, other, id string) {
		t.Helper()
		draft := profileJSON{"channel": "mattermost", "document": doc, "alert_group_id": group, "event": "alerts_added", "event_seq": seq}
		out := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
		body := out["output"].(string)
		event := out["thread_event"].(profileJSON)
		if event["event_seq"] != float64(seq) || event["degraded"] != false || !strings.Contains(body, want) || strings.Contains(body, other) || strings.Contains(body, "laterzone") || strings.Contains(body, "refire") || strings.Contains(body, "private") || strings.Contains(body, "continued") ||
			!strings.Contains(draftJSON(t, out["sections"]), id) || strings.Contains(draftJSON(t, out), `"alert_id"`) {
			t.Fatalf("event %d: %v", seq, out)
		}
		draft["event"] = "reminder"
		if a := api.do(http.MethodPost, profilePreviews, draftJSON(t, draft)); a.status != http.StatusNotFound {
			t.Fatalf("wrong event %d %s", a.status, a.body)
		}
	}
	const state = `SELECT jsonb_build_array((SELECT count(*) FROM timeline_entries),(SELECT count(*) FROM profile_template_results),
 (SELECT count(*) FROM profile_template_failures),(SELECT jsonb_agg(jsonb_build_array(id,state,event_seqs,event_data) ORDER BY id) FROM thread_replies))::text`
	traffic := &layoutPreview{compact: c, h: h}
	before, calls := h.text(t, state), traffic.sends()
	preview(seq1, "eastold", "westold", c.integration)
	preview(seq2, "westold", "eastold", second)
	if before != h.text(t, state) || calls != traffic.sends() {
		t.Fatal("preview changed queue, Timeline, template outcomes or traffic")
	}
	c.fault(fakeserver.Fault{Path: "/api/v4/posts", BodyContains: "eastold", Status: http.StatusTooManyRequests, RetryAfterSeconds: 120, Times: 1})
	advance(t, r, 301)
	eventually(t, "captured batch refused once", func() bool {
		return h.count(t, `SELECT count(*)`+waiting+` AND last_error_class='retry_after' AND state='pending'`) == 1
	})
	r.Stop(t)
	next := h.StartReplica(t, ReplicaOptions{})
	advance(t, next, 121)
	eventually(t, "other replica sent both episodes", func() bool { return h.count(t, `SELECT count(*)`+waiting+` AND state='sent'`) == 1 })
	count := 0
	for _, reply := range c.replies(root.ID) {
		if !strings.Contains(reply.Message, "eastold") {
			continue
		}
		count++
		body := reply.Message
		if !strings.Contains(body, "westold") || !strings.Contains(body, "originalzone") || strings.Contains(body, "laterzone") || strings.Contains(body, "continued") || strings.Contains(body, "refire") ||
			strings.Index(body, "westold") > strings.Index(body, "eastold") || !strings.Contains(body, "https://prom.example.org/pod10") || !strings.Contains(body, "https://prom.example.org/pod2") {
			t.Fatalf("replay crossed episodes: %s", body)
		}
	}
	if count != 1 {
		t.Fatalf("replayed %d times", count)
	}
	// A genuine 0.2.5 write names only the second event, when both
	// Integrations were firing. It has no body and no private columns.
	h.exec(t, `INSERT INTO thread_replies(org_id,delivery_id,alert_group_id,destination_id,event,event_seqs,loudness,mentions,fingerprints,state,next_attempt_at,created_at)
 SELECT org_id,delivery_id,alert_group_id,destination_id,event,ARRAY[event_seqs[2]],'quiet','{}',fingerprints,'pending',created_at,created_at`+waiting)
	eventually(t, "unambiguous safe text for ambiguous old event", func() bool {
		for _, reply := range c.replies(root.ID) {
			if strings.TrimSpace(reply.Message) == "New alerts arrived." {
				return true
			}
		}
		return false
	})
	h.exec(t, fmt.Sprintf(`INSERT INTO thread_replies(org_id,delivery_id,alert_group_id,destination_id,event,event_seqs,loudness,mentions,fingerprints,state,next_attempt_at,created_at,event_data)
 SELECT org_id,delivery_id,alert_group_id,destination_id,event,ARRAY[event_seqs[2]],'quiet','{}',fingerprints,'pending',created_at,created_at,
 jsonb_build_object('%d',jsonb_set(event_data->'%d','{body}','"ready body"'))`, seq2, seq2)+waiting)
	eventually(t, "a saved body takes precedence", func() bool {
		for _, reply := range c.replies(root.ID) {
			if strings.TrimSpace(reply.Message) == "ready body" {
				return true
			}
		}
		return false
	})
}
