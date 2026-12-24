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

// threadEntries uses the same public Timeline as the editor. Event
// sequences are internal to the queue, including collected replies.
func threadEntries(t *testing.T, c *mm, group, event string) []string {
	t.Helper()
	var result struct {
		Items []struct{ ID, Event string } `json:"items"`
	}
	decode(t, c.api.do(http.MethodGet, "/api/v1/alert-groups/"+group+"/timeline?order=asc&limit=200", ""), &result)
	var ids []string
	for _, entry := range result.Items {
		if entry.Event == event {
			ids = append(ids, entry.ID)
		}
	}
	return ids
}

func threadAlert(name, fp, pod, note string, at time.Time) profileJSON {
	return profileJSON{"fingerprint": fp, "status": "firing", "startsAt": at, "endsAt": "0001-01-01T00:00:00Z",
		"generatorURL": "https://prom.example.org/" + pod,
		"labels":       profileJSON{"category": "thread", "alertname": name, "cluster": name, "pod": pod, "rack": "rack" + pod, "secret": "private"},
		"annotations":  profileJSON{"why": note}}
}

// Direct queue writes bypass delivery.Enqueue. Wake the workers on the same
// commit, since the fallback poll can outlast the test's deadline.
const wakeThreadDelivery = ` RETURNING pg_notify('muster_delivery', '')`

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
	h.fixtureWrite(t, `UPDATE deliveries SET thread_batch_until=created_at+interval '5 minutes' WHERE alert_group_id=(SELECT id FROM alert_groups WHERE public_id='`+group+`')`)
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
	entries := threadEntries(t, c.mm, group, "alerts_added")
	if len(entries) != 2 {
		t.Fatalf("public Timeline: %v", entries)
	}
	seq2 := h.count(t, `SELECT event_seqs[2]`+collect)
	path := integrations + "/" + second
	api.json(http.MethodPut, path, integration("laterzone"), http.StatusOK, "If-Match", api.do(http.MethodGet, path, "").header.Get("ETag"))
	secondAlert = threadAlert("Thread", "same", "pod2", "continued", start.Add(time.Minute))
	send(secondToken, secondAlert)
	first["status"], first["endsAt"] = "resolved", start.Add(2*time.Minute)
	send(firstToken, first)
	// Freeze the existing batch before the refire opens another collection.
	h.fixtureWrite(t, `UPDATE thread_replies SET state='pending' WHERE state='collecting'`)
	send(firstToken, threadAlert("Thread", "same", "refire", "again", start.Add(3*time.Minute)))
	c.settled()
	const waiting = ` FROM thread_replies WHERE event='alerts_added' AND cardinality(event_seqs)=2`
	if h.count(t, `SELECT count(*) FROM alerts WHERE fingerprint='same' AND (episode=2 OR labels->>'zone'='laterzone')`) != 2 {
		t.Fatal("missing refire or Static label change")
	}
	preview := func(entry, want, other, id string) {
		t.Helper()
		draft := profileJSON{"channel": "mattermost", "document": doc, "alert_group_id": group, "event": "alerts_added", "timeline_entry_id": entry}
		out := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
		body := out["output"].(string)
		event := out["thread_event"].(profileJSON)
		if event["timeline_entry_id"] != entry || event["event_seq"] != nil || event["degraded"] != false || !strings.Contains(body, want) || strings.Contains(body, other) || strings.Contains(body, "laterzone") || strings.Contains(body, "refire") || strings.Contains(body, "private") || strings.Contains(body, "continued") ||
			!strings.Contains(draftJSON(t, out["sections"]), id) || strings.Contains(draftJSON(t, out), `"alert_id"`) {
			t.Fatalf("event %s: %v", entry, out)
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
	preview(entries[0], "eastold", "westold", c.integration)
	preview(entries[1], "westold", "eastold", second)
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
	h.fixtureWrite(t, `INSERT INTO thread_replies(org_id,delivery_id,alert_group_id,destination_id,event,event_seqs,loudness,mentions,fingerprints,state,next_attempt_at,created_at)
 SELECT org_id,delivery_id,alert_group_id,destination_id,event,ARRAY[event_seqs[2]],'quiet','{}',fingerprints,'pending',created_at,created_at`+waiting+wakeThreadDelivery)
	eventually(t, "unambiguous safe text for ambiguous old event", func() bool {
		for _, reply := range c.replies(root.ID) {
			if strings.TrimSpace(reply.Message) == "New alerts arrived." {
				return true
			}
		}
		return false
	})
	h.fixtureWrite(t, fmt.Sprintf(`INSERT INTO thread_replies(org_id,delivery_id,alert_group_id,destination_id,event,event_seqs,loudness,mentions,fingerprints,state,next_attempt_at,created_at,event_data)
 SELECT org_id,delivery_id,alert_group_id,destination_id,event,ARRAY[event_seqs[2]],'quiet','{}',fingerprints,'pending',created_at,created_at,
 jsonb_build_object('%d',jsonb_set(event_data->'%d','{body}','"ready body"'))`, seq2, seq2)+waiting+wakeThreadDelivery)
	eventually(t, "a saved body takes precedence", func() bool {
		for _, reply := range c.replies(root.ID) {
			if strings.TrimSpace(reply.Message) == "ready body" {
				return true
			}
		}
		return false
	})
}

// TestLegacyThreadEvidence checks the actual old-writer boundary. Repeat a
// known queued reply without its private input and compare both consumers.
func TestLegacyThreadEvidence(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c := &compact{mm: newMM(t, h, r)}
	api := c.api
	dest := c.destination("evidence", c.connection(100), fakemattermost.ChannelAlerts, nil, 100)
	route := c.routeOf("History", "thread", []string{"alertname", "cluster"}, []string{dest}, "")
	base := readBuiltinProfiles(t, api)["compact"]
	profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "History", "source_id": base["id"]}), http.StatusCreated)
	doc := profile["document"].(profileJSON)
	_, list := profileBlock(t, doc, "alerts")
	list["settings"] = profileJSON{"labels": []string{"pod"}, "annotations": []string{"why"}, "format": "d", "single": "all"}
	_, links := profileBlock(t, doc, "links")
	links["settings"] = profileJSON{"rules": "all", "placement": "beside_alert"}
	profile = api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
	const integrations = "/api/v1/integrations"
	peer := api.json(http.MethodPost, integrations, `{"name":"other","connection_mode":"webhook_only","static_labels":{},"duplicate_window_seconds":45,"heartbeat":{"enabled":false}}`, http.StatusCreated)["id"].(string)
	token := func(id string) string {
		return api.json(http.MethodPost, integrations+"/"+id+"/tokens", `{"name":"old"}`, http.StatusCreated)["value"].(string)
	}
	main, other := token(c.integration), token(peer)
	at := readClock(t, r).Now.UTC().Add(-time.Hour).Truncate(time.Second)
	send := func(key string, alert profileJSON) { t.Helper(); threadSnapshot(t, h, r, key, "History", alert) }
	send(main, threadAlert("History", "common", "previous", "before", at))
	group := c.groupOf("History")
	root := c.root(c.number(group))
	replay := func(event, fingerprint, want string, missing bool) {
		t.Helper()
		filter := ` WHERE event='` + event + `' AND fingerprints=ARRAY['` + fingerprint + `']::text[]`
		eventually(t, "original "+event, func() bool {
			return h.count(t, `SELECT count(*) FROM thread_replies`+filter+` AND state='sent'
				AND cardinality(event_seqs)=1 AND event_data ? event_seqs[1]::text`) == 1
		})
		ids := threadEntries(t, c.mm, group, event)
		if len(ids) == 0 {
			t.Fatal("missing Timeline entry")
		}
		entry := ids[len(ids)-1]
		filter += ` AND EXISTS (SELECT FROM timeline_entries e WHERE e.org_id=thread_replies.org_id
			AND e.alert_group_id=thread_replies.alert_group_id AND e.event=thread_replies.event
			AND e.public_id='` + entry + `' AND e.event_seq=thread_replies.event_seqs[1] AND e.thread_notice IS NULL)`
		before := len(c.replies(root.ID))
		// Check the input in the same statement that wakes delivery. A
		// worker can already have cached the rendered reply by the next read.
		if h.fixtureChangeCount(t, `WITH replay AS (UPDATE thread_replies SET event_data=NULL,state='pending',
			sent_at=NULL,attempts=0,next_attempt_at=created_at`+filter+
			` AND state='sent' AND lease_owner IS NULL`+wakeThreadDelivery+`, event_data)
			SELECT count(*) FROM replay WHERE event_data IS NULL`) != 1 {
			t.Fatalf("did not enqueue exactly one old %s for %s", event, entry)
		}
		eventually(t, "old "+event, func() bool {
			return h.count(t, `SELECT count(*) FROM thread_replies`+filter+` AND state='sent' AND sent_at IS NOT NULL`) == 1
		})
		// No event key can have been restored. The only permitted addition
		// is the worker's private retry data for this exact reply.
		if h.count(t, `SELECT count(*) FROM thread_replies`+filter+` AND state='sent' AND
			(event_data IS NULL OR (event_data - '_profile' = '{}'::jsonb
				AND event_data->'_profile' @> jsonb_build_object('Version',1,'Org',org_id,'Group',alert_group_id,
					'Destination',destination_id,'Event',event,'Channel','mattermost')
				AND event_data#>'{_profile,Seqs}' = to_jsonb(event_seqs)
				AND event_data#>>'{_profile,Message,kind}' = 'reply'))`) != 1 {
			t.Fatalf("unexpected event data after replaying %s for %s", event, entry)
		}
		draft := profileJSON{"document": doc, "alert_group_id": group, "channel": "mattermost", "event": event, "timeline_entry_id": entry}
		got := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
		presentation := got["thread_event"].(profileJSON)
		if presentation["degraded"] != missing || presentation["kind"] != event || presentation["timeline_entry_id"] != entry ||
			presentation["event_seq"] != nil || strings.Contains(draftJSON(t, got), `"_profile"`) {
			t.Fatalf("bad legacy attribution %v", got)
		}
		replies := c.replies(root.ID)
		if len(replies) != before+1 {
			t.Fatalf("lost old reply %d -> %d", before, len(replies))
		}
		for _, body := range []string{got["output"].(string), replies[before].Message} {
			if !strings.Contains(body, want) || strings.Contains(body, "previous") || strings.Contains(body, "changed") ||
				missing && (strings.Contains(body, "https://prom.example.org/") || strings.Contains(body, "during") || strings.Contains(body, "initial")) {
				t.Fatalf("recovered different data for %s: %s", event, body)
			}
		}
	}
	// The pre-existing Alert A is still firing when the Snooze ends. The
	// old producer's sole fingerprint denotes B which already resolved.
	until := readClock(t, r).Now.UTC().Add(6 * time.Minute).Format(time.RFC3339)
	api.json(http.MethodPost, "/api/v1/alert-groups/"+group+"/snooze", `{"until":"`+until+`"}`, http.StatusOK)
	advance(t, r, 1)
	b := threadAlert("History", "common", "during", "joined", at)
	send(other, b)
	b["status"], b["endsAt"] = "resolved", at.Add(time.Minute)
	send(other, b)
	advance(t, r, 361)
	replay("snooze_ended", "common", "Snooze ended", true)

	// Hold the existing ingest claim, not the application clock. Both
	// receipts must precede the event and the second write must follow it.
	claim := ` WHERE integration_id=(SELECT id FROM integrations WHERE public_id='` + c.integration + `')`
	eventually(t, "hold the free ingest claim", func() bool {
		return h.fixtureChangeCount(t, `WITH held AS (UPDATE ingest_claims SET lease_owner='test_hold',lease_until='2999-01-01T00:00:00Z'`+
			claim+` AND lease_owner IS NULL RETURNING 1) SELECT count(*) FROM held`) == 1
	})
	h.fixtureWrite(t, `UPDATE deliveries SET thread_batch_until=NULL WHERE alert_group_id=(SELECT id FROM alert_groups WHERE public_id='`+group+`')`)
	for _, value := range []string{"initial", "changed"} {
		a := threadAlert("History", "queued", "queued", value, at)
		a["generatorURL"] = "https://prom.example.org/" + value
		body := profileJSON{"version": "4", "receiver": "lab", "groupKey": `{}:{alertname="History"}`, "groupLabels": profileJSON{"alertname": "History"}, "status": "firing", "alerts": []profileJSON{a}}
		if code := postIngest(t, r.Ingest+"/api/v1/ingest", main, draftJSON(t, body)); code != http.StatusAccepted {
			t.Fatalf("receipt %s: %d", value, code)
		}
		advance(t, r, 1)
	}
	if h.count(t, `SELECT count(*) FROM stored_snapshots WHERE state='pending'`) != 2 {
		t.Fatal("missing simultaneous pending receipts")
	}
	// Both receipt notifications could have arrived while the claim was held.
	h.fixtureWrite(t, `UPDATE ingest_claims SET lease_owner=NULL,lease_until=NULL`+claim+` AND lease_owner='test_hold'
		RETURNING pg_notify('muster_snapshots',json_build_object('org_id',org_id,'integration_id',integration_id)::text)`)
	eventually(t, "second update after the first event", func() bool {
		return h.count(t, `SELECT count(*) FROM alerts a JOIN timeline_entries e ON a.org_id=e.org_id AND a.fingerprint=ANY(e.fingerprints)
			WHERE a.fingerprint='queued' AND a.annotations->>'why'='changed' AND a.generator_url='https://prom.example.org/changed'
			AND e.event='alerts_added' AND a.first_seen_at<a.last_seen_at AND a.last_seen_at<e.at AND e.at<a.updated_at`) == 1
	})
	replay("alerts_added", "queued", "New alerts arrived.", true)
	h.fixtureWrite(t, `UPDATE deliveries SET thread_batch_until=NULL WHERE alert_group_id=(SELECT id FROM alert_groups WHERE public_id='`+group+`')`)
	send(main, threadAlert("History", "unchanged", "control", "original", at))
	replay("alerts_added", "unchanged", "https://prom.example.org/control", false)
}
