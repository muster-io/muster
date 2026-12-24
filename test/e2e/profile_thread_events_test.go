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
	at := readClock(t, r).Now.UTC().Add(-time.Hour).Truncate(time.Second)
	type sample struct {
		name, id   string
		recipients int
		custom     bool
	}
	cases := []sample{{name: "Single", recipients: 1, custom: true}, {name: "Double", recipients: 2, custom: true}, {name: "Builtin", recipients: 2}}
	for i, v := range cases {
		route := c.routeOf(v.name, v.name, []string{"alertname", "cluster"}, []string{first, second}[:v.recipients], "")
		if v.custom {
			savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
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
		return h.count(t, `SELECT count(*) FROM thread_replies WHERE event='ack_timeout' AND state='sent'`) == 5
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
		seq := h.count(t, `SELECT event_seq`+timeline)
		if h.count(t, `SELECT count(*)`+queue+` AND event_data IS NOT NULL AND octet_length(event_data::text)<2048`) != int64(v.recipients) {
			t.Fatalf("%s duplicated or missing data", v.name)
		}
		stored := h.count(t, `SELECT coalesce(pg_column_size(thread_notice),0)`+timeline)
		raw := h.count(t, `SELECT coalesce(octet_length(thread_notice::text),0)`+timeline)
		if v.custom {
			if raw < 1000*8192 || h.count(t, `SELECT jsonb_array_length(thread_notice->'alerts')`+timeline) != 1000 {
				t.Fatalf("%s: input was limited to displayed rows", v.name)
			}
			sizes = append(sizes, raw)
		} else if stored != 0 || raw != 0 {
			t.Fatalf("stored unused notice: %d", stored)
		}
		a := api.do(http.MethodGet, "/api/v1/alert-groups/"+v.id+"/timeline?limit=200", "")
		if a.status != http.StatusOK || strings.Contains(string(a.body), "unselected") || strings.Contains(string(a.body), "thread_notice") {
			t.Fatalf("private notice in Timeline for %s", v.name)
		}
		in := messages.ProfileRequest{PreviewRequest: messages.PreviewRequest{AlertGroupID: v.id, Format: messages.MarkupMarkdown}, Event: messages.EventAckTimeout, EventSeq: seq}
		wantReads := int64(0)
		if v.custom {
			in.AckTimeoutNotice = new(notice)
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
