// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build integration && e2e

package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/muster-io/muster/internal/db/dbtest"
	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakealertmanager"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
)

const (
	rabbitAlert = "RabbitMQUnroutableMessages"
	legacyLine  = "Broker {{ .Labels.instance }}"
	guideEmoji  = "🔥"
	guideColor  = "#c81320"
)

// Keep one database, both fake messengers and the original Alertmanager
// snapshots for the full walkthrough. Only the listener changes.
func TestMessageProfilesUpgrade(t *testing.T) {
	forEachServer(t, func(t *testing.T, server dbtest.Server) {
		f := openFixture(t, server)
		old, _ := f.start(previous, true)
		checkSchema(t, f.pool, baselineSchema)
		f.org = scalar[int64](f, "SELECT id FROM organizations")
		a := login(t, old)
		mm, bridge := f.destination(a), f.bridgeDestination(a)
		history := a.route(t, "history", mm, bridge)
		fixed := a.route(t, "fixed", mm, bridge)
		follow := a.route(t, "follow", mm, bridge)
		original := a.legacyUpdate(t, history, func(r object) {
			r["own_message_layout"], r["own_message_labels"] = true, true
			r["message_layout"].(object)["alerts_listed"] = 7
			r["message_labels"] = []string{"region"}
			r["policy"].(object)["templates"] = object{"line": legacyLine}
		})
		f.until("old configuration work", func() bool { return f.updates() == 0 })
		am := f.h.InProcess.Alertmanager
		if err := devmode.RegisterReceiver(am, old.Ingest); err != nil {
			t.Fatal(err)
		}
		f.rabbit("history", "firing", "A")
		f.rabbit("history", "firing", "B")
		f.waitReplies(old.Internal, 1)
		initial := f.roots("history")
		initial.checkLegacy(t, "eastRegion", "westCluster")
		before := f.deliverySnapshot()
		t.Logf("schema=%d old %s roots=%v sends=%v", baselineSchema, initial.group, initial.ids(), before.calls)

		current, _ := f.start(candidate, false)
		checkSchema(t, f.pool, schemaTip(t))
		next := a
		next.base = current.App
		f.waitForPresentations(next)
		old.Interrupt(t)
		old.WaitExit(t)
		f.finishActivationDrain(next)
		if err := devmode.RegisterReceiver(am, current.Ingest); err != nil {
			t.Fatal(err)
		}
		if f.deliverySnapshot() != before || f.roots("history") != initial {
			t.Fatal("upgrade touched a publication, edit, Thread or delivery")
		}
		pin := f.pin(initial.group)
		if !scalar[bool](f, `SELECT legacy AND document->>'template_line'=$2
			AND document->'message_labels'='["region"]' AND document->>'own_message_layout'='true'
			AND (SELECT count(*) FROM jsonb_each(document->'layouts') l
				WHERE l.value->>'alerts_listed'='7')=4
			FROM alert_group_presentations WHERE org_id=$1`, f.org, legacyLine) {
			t.Fatal("the historical template, labels or explicit layout did not survive")
		}
		t.Logf("schema=%d active, same Roots and Threads, sends=%v", schemaTip(t), before.calls)
		compact, detailed := next.chooseProfiles(t, history, fixed, follow)
		got := next.routeRead(t, history).body
		if !reflect.DeepEqual(original["message_layout"], got["message_layout"]) ||
			!reflect.DeepEqual(original["message_labels"], got["message_labels"]) ||
			!reflect.DeepEqual(original["policy"].(object)["templates"], got["policy"].(object)["templates"]) ||
			f.pin(initial.group) != pin || f.roots("history") != initial || f.deliverySnapshot() != before {
			t.Fatal("assignment, default or palette change affected historical settings or messages")
		}
		t.Logf("Compact explicit %s and pinned %s, Detailed inherited %s, palette %s %s, unchanged sends=%v",
			fixed, history, follow, guideEmoji, guideColor, before.calls)

		for _, key := range []string{"fixed", "follow"} {
			f.rabbit(key, "firing", "A", "B")
		}
		f.rabbit("follow", "resolved", "B")
		c, d := f.roots("fixed"), f.roots("follow")
		f.checkNew(c, compact, false)
		f.checkNew(d, detailed, true)
		if c.group == d.group || c.group == initial.group || d.group == initial.group {
			t.Fatal("batch_key did not separate the three Alert Groups")
		}
		f.rabbit("history", "firing", "C")
		f.waitReplies(current.Internal, 2)
		added := f.roots("history")
		f.rabbit("history", "resolved", "C")
		final := f.roots("history")
		for _, r := range []guideRoots{added, final} {
			r.checkLegacy(t, "eastRegion", "westCluster")
			if r.ids() != initial.ids() || r.heading != initial.heading || r.title != initial.title ||
				!strings.Contains(r.mmBody, "nodeC") || !strings.Contains(r.bridgeBody, "nodeC") {
				t.Fatal("Alert change lost the historical heading, addresses or template")
			}
		}
		if final.mmEdits <= added.mmEdits || final.bridgeEdits <= added.bridgeEdits ||
			added.mmEdits <= initial.mmEdits || added.bridgeEdits <= initial.bridgeEdits || f.pin(initial.group) != pin {
			t.Fatal("expected two edits of the original Roots with the original Pinned presentation")
		}
		t.Logf("added and resolved nodeC on %v, same pin, edits Mattermost=%d Bridge=%d", final.ids(), final.mmEdits, final.bridgeEdits)
		next.legacyUpdate(t, history, func(r object) { r["message_labels"] = []string{"cluster"} })
		f.until("old API edit on both Roots", func() bool {
			r := f.roots("history")
			return r.mmEdits > final.mmEdits && r.bridgeEdits > final.bridgeEdits && f.updates() == 0 && f.pending() == 0
		})
		changed := f.roots("history")
		changed.checkLegacy(t, "westCluster", "eastRegion")
		if changed.ids() != initial.ids() || f.pin(initial.group) != pin || f.roots("fixed") != c || f.roots("follow") != d ||
			!scalar[bool](f, `SELECT desired_revision=applied_revision AND desired_revision=1
				AND fields ? '/message_labels' AND fields - '/message_labels'='{}'::jsonb
				FROM alert_group_presentation_changes c JOIN alert_groups g ON g.org_id=c.org_id AND g.id=c.alert_group_id
				WHERE c.org_id=$1 AND g.public_id=$2`, f.org, initial.group) {
			t.Fatal("old API edit changed more than the selected labels on the open historical Alert Group")
		}
		t.Logf("old PUT changed /message_labels only, region to cluster, %v, sends=%v", changed.ids(), f.deliverySnapshot().calls)
		f.refuseAmbiguous(next, follow, detailed)
	})
}

func (f *fixture) bridgeDestination(a api) string {
	conn := a.request(f.t, http.MethodPost, "/api/v1/connections", object{"type": "bridge", "name": "guide",
		"base_url": f.h.Fakes.Bridge, "bot_token": fakebridge.SecondToken, "event_delivery": "poll",
		"proxy": object{"enabled": false}, "limiter": object{"limit": 10, "per_seconds": 1}}, http.StatusCreated)
	mentions := object{}
	for _, event := range []string{"new_alert_group", "new_alerts", "reopen", "ack_timeout", "snooze_ended", "rise_to_urgent"} {
		mentions[event] = object{"everyone": "none", "user_ids": []string{}, "groups": []string{}}
	}
	dest := a.request(f.t, http.MethodPost, "/api/v1/destinations", object{"type": "bridge", "name": "guide",
		"connection_id": conn.body["id"], "channel_id": fakebridge.ChannelAlerts, "mentions": mentions,
		"limiter": object{"limit": 30, "per_seconds": 1}}, http.StatusCreated)
	return dest.body["destination"].(object)["id"].(string)
}

func (a api) routeRead(t *testing.T, id string) response {
	return a.request(t, http.MethodGet, "/api/v1/routes/"+id, nil, http.StatusOK)
}

func legacyBody(r response) object {
	body := maps.Clone(r.body)
	for _, key := range []string{"id", "position", "etag", "message_profile"} {
		delete(body, key)
	}
	return body
}

func (a api) legacyUpdate(t *testing.T, route string, edit func(object)) object {
	t.Helper()
	read := a.routeRead(t, route)
	body := legacyBody(read)
	edit(body)
	res := a.call(t.Context(), http.MethodPut, "/api/v1/routes/"+route, body, read.etag)
	if res.err != nil || res.status != http.StatusOK || res.etag == read.etag {
		t.Fatalf("legacy PUT %s: %d %v", route, res.status, res.err)
	}
	return res.body
}

// Wait for both actual versions to advance. A successful webhook alone does
// not imply that either messenger has displayed the Alert.
func (f *fixture) rabbit(key, status string, nodes ...string) {
	f.t.Helper()
	am := f.h.InProcess.Alertmanager
	if nodes[0] == "A" {
		if _, err := am.PutGroup(key, fakealertmanager.GroupSpec{Receiver: devmode.IntegrationReceiver, Route: "{}",
			Labels: map[string]string{"alertname": rabbitAlert, "batch_key": key}}); err != nil {
			f.t.Fatal(err)
		}
	}
	for _, node := range nodes {
		err := am.PutAlert(key, node, fakealertmanager.AlertSpec{Status: status, Labels: map[string]string{
			"team": key, "severity": "warning", "region": "eastRegion", "cluster": "westCluster",
			"pod": "worker" + node, "instance": "node" + node}})
		if err != nil {
			f.t.Fatal(err)
		}
	}
	const targets = ` FROM deliveries d JOIN alert_groups g ON g.org_id=d.org_id AND g.id=d.alert_group_id
		JOIN routes r ON r.org_id=d.org_id AND r.id=g.route_id WHERE d.org_id=$1 AND r.name=$2`
	version := scalar[int64](f, "SELECT coalesce(max(d.actual_version),0)"+targets, f.org, key)
	report, err := am.Notify(f.t.Context(), key, fakealertmanager.NotifyOptions{Reason: "changed"})
	if err != nil || len(report.Sent) != 1 || report.Sent[0].Status/100 != 2 {
		f.t.Fatalf("fake Alertmanager: %v %v", report.Sent, err)
	}
	f.until(key+" "+status+" on both messengers", func() bool {
		return scalar[int](f, "SELECT count(*)"+targets+` AND d.state='delivered'
			AND d.desired_version=d.actual_version AND d.actual_version>$3`, f.org, key, version) == 2
	})
}

func (f *fixture) waitReplies(internal string, want int) {
	(api{base: internal}).request(f.t, http.MethodPost, devmode.ClockPath, object{"advance_seconds": 125}, http.StatusOK)
	f.until("historical Thread replies", func() bool {
		r := f.roots("history")
		return r.mmReplies >= want && r.bridgeReplies >= want && r.anchor != "" &&
			scalar[int](f, "SELECT count(*) FROM thread_replies WHERE org_id=$1 AND state IN ('collecting','pending')", f.org) == 0
	})
}

func (f *fixture) pin(group string) string {
	return scalar[string](f, `SELECT to_jsonb(p)::text FROM alert_group_presentations p
		JOIN alert_groups g ON g.org_id=p.org_id AND g.id=p.alert_group_id WHERE p.org_id=$1 AND g.public_id=$2`, f.org, group)
}

type guideSnapshot struct {
	calls [2]int
	work  string
}

func (f *fixture) deliverySnapshot() guideSnapshot {
	n := 0
	for _, req := range f.h.InProcess.Bridge.Requests() {
		if strings.HasPrefix(req.Path, "/v1/messages") && req.Method != http.MethodGet {
			n++
		}
	}
	return guideSnapshot{[2]int{len(f.sends()), n}, scalar[string](f, `SELECT jsonb_build_array(
		(SELECT jsonb_agg(jsonb_build_array(id,message_id,thread_anchor_id,publications,desired_version,
			actual_version,encode(desired_hash,'hex'),state) ORDER BY id) FROM deliveries WHERE org_id=$1),
		(SELECT jsonb_agg(jsonb_build_array(id,message_id,state) ORDER BY id) FROM thread_replies WHERE org_id=$1),
		(SELECT count(*) FROM open_group_updates WHERE org_id=$1))::text`, f.org)}
}

type guideRoots struct {
	group, mm, bridge, anchor                             string
	heading, title, mmBody, bridgeBody, color, emoji, bar string
	mmEdits, bridgeEdits, mmReplies, bridgeReplies        int
}

func (r guideRoots) ids() [4]string {
	// On Mattermost the Root ID is also the Thread address.
	return [4]string{r.group, r.mm, r.bridge, r.anchor}
}

func (f *fixture) roots(key string) guideRoots {
	f.t.Helper()
	r := guideRoots{group: scalar[string](f, `SELECT g.public_id FROM alert_groups g JOIN routes r
		ON r.org_id=g.org_id AND r.id=g.route_id WHERE g.org_id=$1 AND r.name=$2`, f.org, key)}
	const addr = ` FROM deliveries d JOIN destinations s ON s.org_id=d.org_id AND s.id=d.destination_id
		JOIN alert_groups g ON g.org_id=d.org_id AND g.id=d.alert_group_id
		WHERE d.org_id=$1 AND g.public_id=$2 AND s.type=$3`
	r.mm = scalar[string](f, "SELECT d.message_id"+addr, f.org, r.group, "mattermost")
	r.bridge = scalar[string](f, "SELECT d.message_id"+addr, f.org, r.group, "bridge")
	r.anchor = scalar[string](f, "SELECT coalesce(d.thread_anchor_id,'')"+addr, f.org, r.group, "bridge")
	for _, post := range f.h.InProcess.Mattermost.Posts() {
		if post.RootID == r.mm {
			r.mmReplies++
		}
		if post.ID != r.mm {
			continue
		}
		var props struct {
			Attachments []struct {
				Title, Text, Color string
				Link               string `json:"title_link"`
			}
		}
		if json.Unmarshal(post.Props, &props) != nil || len(props.Attachments) != 1 ||
			!strings.HasSuffix(props.Attachments[0].Link, "/"+r.group) {
			f.t.Fatalf("%s: missing Mattermost link", key)
		}
		a := props.Attachments[0]
		r.heading, r.color, r.mmBody, r.mmEdits = a.Title, a.Color, a.Text, len(post.Edits)
	}
	for _, m := range f.h.InProcess.Bridge.Messages() {
		if m.ID != r.bridge {
			continue
		}
		r.title, r.bridgeBody, r.emoji, r.bar = m.Envelope.Title, m.Envelope.Body, m.Envelope.Emoji, m.Envelope.Color
		link := m.Envelope.Link.Url
		r.bridgeEdits, r.bridgeReplies = len(m.Edits), len(m.Replies)
		if len(m.Edits) > 0 {
			e := m.Edits[len(m.Edits)-1]
			r.title, r.bridgeBody, r.emoji, r.bar, link = e.Title, e.Body, e.Emoji, e.Color, e.Link.Url
		}
		if !strings.HasSuffix(link, "/"+r.group) || m.Deleted || m.Truncated {
			f.t.Fatalf("%s: missing Bridge link or incomplete Root", key)
		}
		for i, reply := range m.Replies {
			if i > 0 && (reply.SentThreadRef == nil || *reply.SentThreadRef != m.Replies[0].ThreadRef ||
				reply.ThreadRef != m.Replies[0].ThreadRef) {
				f.t.Fatal("Bridge reply left its original Thread")
			}
		}
	}
	if !strings.Contains(r.heading, rabbitAlert) || !strings.Contains(r.title, rabbitAlert) {
		f.t.Fatalf("%s: missing heading, Mattermost=%q Bridge=%q", key, r.heading, r.title)
	}
	return r
}

func (r guideRoots) checkLegacy(t *testing.T, visible, absent string) {
	t.Helper()
	if r.mmReplies == 0 || r.bridgeReplies == 0 || r.anchor != "t-"+r.bridge || r.emoji == guideEmoji || r.color == guideColor {
		t.Fatal("unexpected historical Thread or palette")
	}
	for channel, body := range map[string]string{"mattermost": r.mmBody, "bridge": r.bridgeBody} {
		if !strings.Contains(body, "Broker nodeA") || !strings.Contains(body, visible) || strings.Contains(body, absent) {
			t.Fatalf("%s: missing historical line or wrong label selection: %s", channel, body)
		}
	}
}

func (f *fixture) checkNew(r guideRoots, profile string, detailed bool) {
	f.t.Helper()
	if !scalar[bool](f, `SELECT NOT p.legacy AND p.profile_id=$3 FROM alert_group_presentations p
		JOIN alert_groups g ON g.org_id=p.org_id AND g.id=p.alert_group_id WHERE p.org_id=$1 AND g.public_id=$2`,
		f.org, r.group, profile) || r.emoji != guideEmoji || r.bar != guideColor || r.color != guideColor || !strings.Contains(r.heading, guideEmoji) {
		f.t.Fatalf("%s: wrong profile or Firing palette", r.group)
	}
	for ch, body := range map[string]string{"mattermost": r.mmBody, "bridge": r.bridgeBody} {
		if !strings.Contains(body, "workerA") && !strings.Contains(body, "nodeA") {
			f.t.Fatalf("%s: missing Alert identifier: %s", ch, body)
		}
		if detailed && (strings.Count(body, "eastRegion") != 1 || strings.Count(body, "westCluster") != 1 ||
			!strings.Contains(body, "workerA") || !strings.Contains(body, "nodeA") ||
			!strings.Contains(body, "workerB") || !strings.Contains(body, "nodeB") || !strings.Contains(body, "~~")) {
			f.t.Fatalf("%s: Detailed needs shared labels once, both differences and a resolved row: %s", ch, body)
		}
		f.t.Logf("%s %s %s: %s", profile, r.group, ch, body)
	}
}

// An acceptance run can supply an absolute path to a Playwright driver.
// Both paths use the same expanded database and the same postconditions.
// The ordinary binary upgrade check needs neither Node nor a browser.
func (a api) chooseProfiles(t *testing.T, history, fixed, follow string) (string, string) {
	t.Helper()
	const org = "/api/v1/organization"
	catalogue := a.request(t, http.MethodGet, "/api/v1/message-profiles", nil, http.StatusOK).body
	ids := map[string]string{}
	for _, raw := range catalogue["items"].([]any) {
		item := raw.(object)
		ids[item["system_key"].(string)] = item["id"].(string)
	}
	compact, detailed := ids["compact"], ids["detailed"]
	if compact == "" || detailed == "" || catalogue["default_message_profile_id"] != compact {
		t.Fatal("expected both built-ins and Compact as the initial default")
	}
	if script := os.Getenv("MUSTER_UPGRADE_BROWSER"); script != "" {
		if !filepath.IsAbs(script) {
			t.Fatal("MUSTER_UPGRADE_BROWSER must be an absolute path")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "node", script, a.base, compact, detailed, history, fixed, follow) //nolint:gosec // G204: explicit test driver and fixture IDs
		cmd.Dir = "../../web"
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("browser walkthrough: %v %s", err, out)
		}
		t.Logf("browser walkthrough: %s", out)
	} else {
		change := func(op object) {
			t.Helper()
			const changes = "/api/v1/message-profile-changes"
			plan := a.request(t, http.MethodPost, changes+"/preview", op, http.StatusOK).body
			if plan["complete"] != true || plan["confirmation"] == nil {
				t.Fatal("incomplete change preview")
			}
			res := a.call(t.Context(), http.MethodPost, changes, object{"change": op, "confirmation": plan["confirmation"]}, plan["etag"].(string))
			if res.err != nil || res.status != http.StatusOK || res.body["applied"] != true ||
				!reflect.DeepEqual(res.body["routes"], plan["routes"]) {
				t.Fatalf("confirmed %s: %d %v", op["action"], res.status, res.err)
			}
		}
		change(object{"action": "assign_route", "route_id": fixed, "profile_id": compact})
		change(object{"action": "change_default", "default_profile_id": detailed})
		read := a.request(t, http.MethodGet, org, nil, http.StatusOK)
		delete(read.body, "id")
		delete(read.body, "etag")
		delete(read.body, "default_message_profile_id")
		read.body["outgoing_heartbeat"] = object{"proxy": object{"enabled": false}}
		read.body["message_status_styles"].(object)["firing"] = object{"emoji": guideEmoji, "color": guideColor}
		if res := a.call(t.Context(), http.MethodPut, org, read.body, read.etag); res.err != nil || res.status != http.StatusOK {
			t.Fatalf("Firing palette: %d %v", res.status, res.err)
		}
	}
	read := a.request(t, http.MethodGet, org, nil, http.StatusOK).body
	style := read["message_status_styles"].(object)["firing"].(object)
	if read["default_message_profile_id"] != detailed || style["color"] != guideColor || style["emoji"] != guideEmoji {
		t.Fatal("Detailed or Firing palette did not persist")
	}
	for id, want := range map[string]any{history: compact, fixed: compact, follow: nil} {
		if a.routeRead(t, id).body["message_profile"].(object)["profile_id"] != want {
			t.Fatalf("%s: expected profile %v", id, want)
		}
	}
	return compact, detailed
}

func (f *fixture) refuseAmbiguous(a api, route, detailed string) {
	t := f.t
	t.Helper()
	profile := a.request(t, http.MethodGet, "/api/v1/message-profiles/"+detailed, nil, http.StatusOK).body
	var labels []string
	for _, v := range profile["document"].(object)["blocks"].([]any) {
		if b := v.(object); b["kind"] == "labels" {
			labels = append(labels, b["id"].(string))
		}
	}
	read := a.routeRead(t, route)
	layout := maps.Clone(read.body["message_layout"].(object))
	if len(labels) != 2 || layout["show_labels"] != true || read.etag == "" {
		t.Fatal("expected two Labels blocks and a visible labels projection")
	}
	body := legacyBody(read)
	layout["show_labels"] = false
	body["own_message_layout"], body["message_layout"] = true, layout
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	// The shared api.call only decodes successful responses. This check
	// needs the error code, pointer and recovery instructions from the 422.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, a.base+"/api/v1/routes/"+route, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range a.cookies {
		req.AddCookie(c)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", a.csrf)
	req.Header.Set("If-Match", read.etag)
	changes := func() string {
		return scalar[string](f, `SELECT jsonb_build_array(
			(SELECT count(*) FROM audit_log WHERE org_id=$1 AND resource_public_id=$2),
			(SELECT jsonb_agg(to_jsonb(c) ORDER BY alert_group_id) FROM alert_group_presentation_changes c WHERE org_id=$1),
			(SELECT jsonb_agg(to_jsonb(u) ORDER BY id) FROM open_group_updates u WHERE org_id=$1))::text`, f.org, route)
	}
	before, queued := changes(), f.deliverySnapshot()
	client := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err = io.ReadAll(io.LimitReader(res.Body, 1<<20))
	var problem struct {
		Errors []struct{ Code, Pointer string }
	}
	if err != nil || res.StatusCode != http.StatusUnprocessableEntity || json.Unmarshal(data, &problem) != nil ||
		len(problem.Errors) == 0 || problem.Errors[0].Code != "ambiguous_message_profile_field" ||
		problem.Errors[0].Pointer != "/message_layout/show_labels" || !bytes.Contains(data, []byte("block ID")) {
		t.Fatalf("legacy show_labels: status=%d errors=%v", res.StatusCode, problem.Errors)
	}
	after := a.routeRead(t, route)
	if after.etag != read.etag || !reflect.DeepEqual(read.body, after.body) || before != changes() || queued != f.deliverySnapshot() {
		t.Fatal("ambiguous edit changed the Route, Audit log, queue or fake requests")
	}
	t.Logf("Labels %v: 422 %v, block ID remedy, unchanged ETag %s, Audit log, work and sends=%v", labels, problem.Errors[0], read.etag, queued.calls)
}
