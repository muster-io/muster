// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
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

type threadReads struct{ heavy, live atomic.Int64 }

func (r *threadReads) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.Contains(q.SQL, "thread_notice") {
		r.heavy.Add(1)
	}
	if strings.Contains(q.SQL, "ListRenderAlerts") {
		r.live.Add(1)
	}
	return ctx
}
func (*threadReads) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Compare one and two real messenger recipients and the built-in notice.
// The client trace counts the explicit reads of the captured input.
func TestProfileThreadEvents(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c := &compact{mm: newMM(t, h, r)}
	api := c.api
	conn := c.connection(100)
	first := c.destination("one", conn, fakemattermost.ChannelAlerts, nil, 100)
	second := c.destination("two", conn, fakemattermost.ChannelAlertsProd, nil, 100)
	token := api.json(http.MethodPost, "/api/v1/integrations/"+c.integration+"/tokens", `{"name":"large"}`, http.StatusCreated)["value"].(string)
	compactProfile := readBuiltinProfiles(t, api)["compact"]
	profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Notice", "source_id": compactProfile["id"]}), http.StatusCreated)
	doc := profile["document"].(profileJSON)
	const notice = "Notice {{ len .Alerts }} {{ (index .Alerts 0).Labels.pod }}"
	doc["ack_timeout_notice"] = notice
	profile = api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	noLinks := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "No links", "source_id": compactProfile["id"]}), http.StatusCreated)
	plain := noLinks["document"].(profileJSON)
	plain["thread"] = profileJSON{"links_enabled": false}
	noLinks = api.json(http.MethodPut, profileURL(noLinks), draftJSON(t, profileJSON{"document": plain}), http.StatusOK, "If-Match", noLinks["etag"].(string))
	at := readClock(t, r).Now.UTC().Add(-time.Hour).Truncate(time.Second)
	type sample struct {
		name, id   string
		recipients int
		custom     bool
	}
	cases := []sample{{name: "Single", recipients: 1, custom: true}, {name: "Double", recipients: 2, custom: true}, {name: "Builtin", recipients: 2}, {name: "Plain", recipients: 2}}
	for i, v := range cases {
		route := c.routeOf(v.name, v.name, []string{"alertname", "cluster"}, []string{first, second}[:v.recipients], "")
		if v.custom {
			savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
		} else if v.name == "Plain" {
			savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": noLinks["id"]} })
		}
		c.settled()
		alerts := make([]profileJSON, 1000)
		for j := range alerts {
			id := fmt.Sprintf("%s%d", v.name, j)
			alert := threadAlert(v.name, id, id, strings.Repeat("unselected", 818)+fmt.Sprintf("%012d", j), at.Add(-time.Duration(j)*time.Second))
			alert["labels"].(profileJSON)["category"] = v.name
			delete(alert, "generatorURL")
			alerts[j] = alert
		}
		threadSnapshot(t, h, r, token, v.name, alerts...)
		cases[i].id = c.groupOf(v.name)
		c.settled()
	}
	advance(t, r, 901)
	eventually(t, "all Ack Timeout recipients", func() bool {
		return h.count(t, `SELECT count(*) FROM thread_replies WHERE event='ack_timeout' AND state='sent'`) == 7
	})
	var sizes []int64
	cfg, err := pgxpool.ParseConfig(h.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	reads := &threadReads{}
	cfg.ConnConfig.Tracer = reads
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	renderer := messages.New(messages.Config{DB: pool, OrgID: h.count(t, "SELECT id FROM organizations"), Business: clock.NewManual(readClock(t, r).Now),
		Real: clock.Real{}, PublicURL: r.App, Log: logging.New(io.Discard, logging.LevelInfo)})
	for _, v := range cases {
		filter := ` WHERE event='ack_timeout' AND alert_group_id=(SELECT id FROM alert_groups WHERE public_id='` + v.id + `')`
		timeline := ` FROM timeline_entries` + filter
		queue := ` FROM thread_replies` + filter
		entry := threadEntries(t, c.mm, v.id, "ack_timeout")[0]
		if h.count(t, `SELECT count(*)`+queue+` AND event_data IS NOT NULL AND octet_length(event_data::text)<2048`) != int64(v.recipients) {
			t.Fatalf("%s duplicated or missing data", v.name)
		}
		stored := h.count(t, `SELECT coalesce(pg_column_size(thread_notice),0)`+timeline)
		raw := h.count(t, `SELECT coalesce(octet_length(thread_notice::text),0)`+timeline)
		switch {
		case v.custom:
			if raw < 1000*8192 || h.count(t, `SELECT jsonb_array_length(thread_notice->'alerts')`+timeline) != 1000 {
				t.Fatalf("%s: input was limited to displayed rows", v.name)
			}
			sizes = append(sizes, raw)
		case v.name == "Builtin":
			if raw == 0 || raw >= 1000*1024 || h.count(t, `SELECT count(*)`+timeline+` AND thread_notice->>'links_only'='true' AND jsonb_array_length(thread_notice->'alerts')=1000 AND position('unselected' in thread_notice::text)=0`) != 1 {
				t.Fatalf("missing or excessive Links input: %d", raw)
			}
		case stored != 0 || raw != 0:
			t.Fatalf("stored unused notice: %d", stored)
		}
		a := api.do(http.MethodGet, "/api/v1/alert-groups/"+v.id+"/timeline?limit=200", "")
		if a.status != http.StatusOK || strings.Contains(string(a.body), "unselected") || strings.Contains(string(a.body), "thread_notice") {
			t.Fatalf("private notice in Timeline for %s", v.name)
		}
		in := messages.ProfileRequest{PreviewRequest: messages.PreviewRequest{AlertGroupID: v.id, Format: messages.MarkupMarkdown}, Event: messages.EventAckTimeout, TimelineEntryID: entry}
		wantReads := int64(0)
		if v.custom {
			in.AckTimeoutNotice = new(notice)
			wantReads = 1
		} else if v.name == "Builtin" {
			in.Blocks = []messageprofiles.Block{{ID: "links", Kind: "links"}}
			wantReads = 1
		}
		before := reads.heavy.Load()
		result, err := renderer.PreviewProfile(t.Context(), in)
		if err != nil || result.ThreadEvent == nil || result.ThreadEvent.Degraded || reads.heavy.Load()-before != wantReads || reads.live.Load() != 0 {
			t.Fatalf("%s: preview reads heavy=%d live=%d: %v", v.name, reads.heavy.Load()-before, reads.live.Load(), err)
		}
		if v.custom {
			want := "Notice 1000 " + v.name + "0"
			if result.Output != want {
				t.Fatalf("notice %s: %s", v.name, result.Output)
			}
			sent := 0
			for _, post := range c.posts() {
				if strings.Contains(post.Message, want) {
					sent++
				}
			}
			if sent != v.recipients {
				t.Fatalf("%s: sent %d", want, sent)
			}
		}
		t.Logf("%s recipients=%d stored=%d raw=%d heavy_reads=%d live_alert_reads=%d", v.name, v.recipients, stored, raw, reads.heavy.Load()-before, reads.live.Load())
	}
	if sizes[1] > sizes[0]+4096 {
		t.Fatalf("input grew with recipient count: %v", sizes)
	}
}

// TestProfileAckLinkVisibility exercises both kinds of Ack Timeout through
// the worker and the same Timeline sample through the public preview.
func TestProfileAckLinkVisibility(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c := &compact{mm: newMM(t, h, r)}
	api := c.api
	dest := c.destination("ack", c.connection(100), fakemattermost.ChannelAlerts, nil, 100)
	key := api.json(http.MethodPost, "/api/v1/integrations/"+c.integration+"/tokens", `{"name":"ack"}`, http.StatusCreated)["value"].(string)
	base := readBuiltinProfiles(t, api)["compact"]
	rule := api.json(http.MethodPost, "/api/v1/link-rules", `{"name":"Logs","matchers":[],"scope":{"type":"label_value","label":"pod"},"url_template":"https://logs.example.org/{{ .Labels.node }}"}`, http.StatusCreated)
	at := readClock(t, r).Now.UTC().Add(-time.Hour).Truncate(time.Second)
	type sample struct {
		group, root string
		doc         profileJSON
	}
	cases := make(map[string]sample)
	for _, name := range []string{"BuiltinAck", "CustomAck"} {
		route := c.routeOf(name, name, []string{"alertname", "cluster"}, []string{dest}, "")
		profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": name, "source_id": base["id"]}), http.StatusCreated)
		doc := profile["document"].(profileJSON)
		_, block := profileBlock(t, doc, "links")
		block["settings"] = profileJSON{"enabled": false, "rules": []string{rule["id"].(string)}}
		doc["thread"] = profileJSON{"links_enabled": true, "show_resolved": false, "exclude": []string{"pod"}}
		if name == "CustomAck" {
			doc["ack_timeout_notice"] = "Custom notice {{ len .Alerts }}"
		}
		profile = api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
		savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
		alert := func(node string) profileJSON {
			a := threadAlert(name, name+node, "secret-"+node, "sample", at)
			l := a["labels"].(profileJSON)
			l["category"], l["node"] = name, node
			a["generatorURL"] = "https://source.example.org/" + node
			a["annotations"] = profileJSON{"runbook_url": "https://manual.example.org/" + node, "dashboard_url": "https://dashboard.example.org/" + node}
			return a
		}
		live, old := alert("live"), alert("old")
		threadSnapshot(t, h, r, key, name, live, old)
		id := c.groupOf(name)
		cases[name] = sample{id, c.root(c.number(id)).ID, doc}
		old["status"], old["endsAt"] = "resolved", at.Add(time.Minute)
		threadSnapshot(t, h, r, key, name, live, old)
		c.settled()
	}
	advance(t, r, 901)
	eventually(t, "both Ack Timeout notices", func() bool {
		return h.count(t, `SELECT count(*) FROM thread_replies WHERE event='ack_timeout' AND state='sent'`) == 2
	})
	for name, v := range cases {
		entries := threadEntries(t, c.mm, v.group, "ack_timeout")
		if len(entries) != 1 {
			t.Fatalf("missing %s timeout %v", name, entries)
		}
		draft := profileJSON{"channel": "mattermost", "document": v.doc, "event": "ack_timeout", "alert_group_id": v.group, "timeline_entry_id": entries[0]}
		got := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
		var sent []string
		for _, p := range c.replies(v.root) {
			if strings.Contains(p.Message, "https://logs.example.org/live") {
				sent = append(sent, p.Message)
			}
		}
		if len(sent) != 1 {
			t.Fatalf("%s notices %v", name, c.replies(v.root))
		}
		for _, text := range []string{sent[0], draftJSON(t, got["sections"])} {
			for _, host := range []string{"logs", "source", "manual", "dashboard"} {
				if !strings.Contains(text, "https://"+host+".example.org/live") || strings.Contains(text, ".example.org/old") || strings.Contains(text, "secret-") || name == "CustomAck" && !strings.Contains(text, "Custom notice 2") {
					t.Fatalf("%s exposed hidden data or lost %s: %s", name, host, text)
				}
			}
		}
	}
}
