// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/muster-io/muster/internal/devmode"
	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/fakes/fakemattermost"
	"github.com/muster-io/muster/internal/fakes/fakeslack"
	"github.com/muster-io/muster/internal/fakes/faketelegram"
)

const targetPreview = "/api/v1/message-test-targets/preview"

func targetRequest(t *testing.T, id string, proof any) string {
	t.Helper()
	body := map[string]any{"destination_id": id, "editor_id": "active-editor"}
	if proof != nil {
		body["confirmation"] = proof
	}
	return draftJSON(t, body)
}

func messengerBody(d map[string]any) map[string]any {
	keys := []string{"connection_id", "channel_id"}
	if d["type"] == "mattermost" {
		keys = append(keys, "team_id")
	}
	return bodyOf(d["type"].(string), d, keys, nil)
}

func checkMarkerAudit(t *testing.T, api patClient, id string, mark bool) {
	t.Helper()
	page := api.json(http.MethodGet, "/api/v1/audit-log?limit=1&resource_id="+id, "", http.StatusOK)
	items := page["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("%s: missing Audit log entry", id)
	}
	entry := items[0].(map[string]any)
	diff := entry["diff"].([]any)
	if entry["action"] != "destination.updated" || len(diff) != 1 {
		t.Fatalf("%s: unexpected marker diff %v", id, diff)
	}
	change := diff[0].(map[string]any)
	if change["pointer"] != "/is_test" || change["before"] != !mark || change["after"] != mark {
		t.Fatalf("%s: marker change %v", id, change)
	}
}

// TestMarkTestDestinations runs the candidate's interactive reads against
// the four local fakes. The check opens no session and makes no messenger write.
func TestMarkTestDestinations(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c, ids := newCompact(t, h, r)
	m := markSaves{t: t, api: c.api}
	waitForEditor(c)
	admin := newAgentSignedIn(t, r)
	me := admin.json(http.MethodGet, "/api/v1/me", "", http.StatusOK)
	if me["message_profiles_ready"] != true || me["message_tests_ready"] != true {
		t.Fatal("the fresh installation did not activate both gates")
	}
	p := &layoutPreview{compact: c, h: h}
	sends := p.sends()
	before, interactive := counters(t, r)
	list := func(mark bool) []string {
		t.Helper()
		page := c.api.json(http.MethodGet, "/api/v1/destinations?is_test="+strconv.FormatBool(mark), "", http.StatusOK)
		for _, item := range page["items"].([]any) {
			if item.(map[string]any)["is_test"] != mark {
				t.Fatalf("wrong mark in list with is_test=%t", mark)
			}
		}
		return strs(page["items"], "id")
	}
	for i, tc := range []struct{ channel, chat string }{
		{"mattermost", fakemattermost.ChannelAlerts},
		{"telegram", strconv.FormatInt(faketelegram.ChannelID, 10)},
		{"slack", fakeslack.ChannelAlerts},
		{"bridge", fakebridge.ChannelAlerts},
	} {
		id := ids[i]
		path := "/api/v1/destinations/" + id
		d, etag := m.read(path)
		if d["type"] != tc.channel || d["is_test"] != false {
			t.Fatalf("%s: wrong type or default", id)
		}
		target := c.api.json(http.MethodPost, targetPreview, targetRequest(t, id, nil), http.StatusOK)
		if target["destination_id"] != id || target["destination_name"] != d["name"] || target["destination_etag"] != etag ||
			target["connection_id"] != d["connection_id"] || target["is_test"] != false || target["confirmation_required"] != true ||
			target["channel"] != tc.channel || target["chat_id"] != tc.chat || target["confirmation"] == "" || target["confirmation"] == nil {
			t.Fatalf("%s: ordinary warning does not identify the saved target", tc.channel)
		}
		caps := target["capabilities"].(map[string]any)
		if caps["publish"] != true || caps["reply"] != true || caps["edit_root"] != true || caps["delete_root"] != (tc.channel != "mattermost") ||
			caps["delete_reply"] != true || caps["edit_reply"] != (tc.channel != "bridge") {
			t.Fatalf("%s: capabilities %v", tc.channel, caps)
		}
		if tc.channel == "telegram" && (target["discussion_chat_id"] != strconv.FormatInt(faketelegram.GroupID, 10) ||
			target["discussion_name"] != faketelegram.GroupTitle || caps["delete_max_age_seconds"] != float64(172800)) {
			t.Fatal("missing Telegram discussion or removal bound")
		}
		body := messengerBody(d)
		body["is_test"] = true
		saved, now := m.saved("mark "+tc.channel, m.put(path, body, etag))
		if saved["is_test"] != true || now == etag || now == "" {
			t.Fatalf("%s: marker was not versioned", tc.channel)
		}
		checkMarkerAudit(t, c.api, id, true)
		m.stale(tc.channel, path, body, etag)
		t.Logf("%s ordinary warning chat=%s, marked %s -> %s", tc.channel, tc.chat, etag, now)
	}
	marked, ordinary := list(true), list(false)
	for _, id := range ids {
		if !slices.Contains(marked, id) || slices.Contains(ordinary, id) {
			t.Fatalf("%s: not selected exclusively by is_test=true", id)
		}
	}
	id := ids[0]
	path := "/api/v1/destinations/" + id
	d, tag := m.read(path)
	body := messengerBody(d)
	body["name"] = "legacy-save"
	saved, tag := m.saved("old client omitting is_test", m.put(path, body, tag))
	if saved["is_test"] != true || saved["name"] != "legacy-save" {
		t.Fatal("an old save lost the mark")
	}
	if out := admin.json(http.MethodPost, targetPreview, targetRequest(t, id, nil), http.StatusOK); out["is_test"] != true ||
		out["confirmation_required"] != false {
		t.Fatal("web session did not see the test Destination")
	}
	checkMarkedAccess(t, c, admin, id, tag, body)
	body["is_test"] = false
	saved, tag = m.saved("clear", m.put(path, body, tag))
	if saved["is_test"] != false || slices.Contains(list(true), id) || !slices.Contains(list(false), id) {
		t.Fatal("explicit false did not restore an ordinary Destination")
	}
	checkMarkerAudit(t, c.api, id, false)
	for _, change := range []struct{ field, value string }{
		{"channel_id", fakemattermost.ChannelAlertsProd},
		{"connection_id", c.demoConnection("mattermost", devmode.ConnectionName)},
	} {
		warning := c.api.json(http.MethodPost, targetPreview, targetRequest(t, id, nil), http.StatusOK)
		if warning["confirmation_required"] != true || warning["chat_id"] != body["channel_id"] ||
			warning["destination_etag"] != tag || warning["connection_id"] != body["connection_id"] {
			t.Fatalf("wrong ordinary target before changing %s", change.field)
		}
		proof := targetRequest(t, id, warning["confirmation"])
		c.api.json(http.MethodPost, targetPreview, proof, http.StatusOK)
		body[change.field] = change.value
		saved, tag = m.saved("change "+change.field, m.put(path, body, tag))
		checks := len(c.calls(http.MethodGet, "/api/v4/users/me"))
		rejected := c.api.do(http.MethodPost, targetPreview, proof)
		if saved["id"] != id || saved[change.field] != change.value || rejected.status != http.StatusConflict ||
			codeOf(t, rejected) != "message_test_target_changed" || len(c.calls(http.MethodGet, "/api/v4/users/me")) != checks {
			t.Fatalf("%s: expected 409 without checking another recipient, got %d", change.field, rejected.status)
		}
		t.Logf("same Destination %s, changed %s, old confirmation refused with 409", id, change.field)
	}
	after, reads := counters(t, r)
	if p.sends() != sends || after != before || reads <= interactive || h.count(t, `SELECT count(*) FROM deliveries`) != 0 ||
		h.count(t, `SELECT count(*) FROM thread_replies`) != 0 ||
		h.count(t, `SELECT count(*) FROM audit_log WHERE action='destination.tested'`) != 0 ||
		h.count(t, `SELECT count(*) FROM message_test_sessions`) != 0 ||
		h.count(t, `SELECT count(*) FROM message_test_operations`) != 0 ||
		h.count(t, `SELECT count(*) FROM message_test_posts`) != 0 ||
		h.count(t, `SELECT count(*) FROM replicas WHERE message_profile_phase=3`) != int64(len(h.Replicas)) ||
		h.count(t, `SELECT count(*) FROM message_profile_upgrade WHERE phase='active' AND editor_ready`) != 1 {
		t.Fatal("target checks changed delivery, counters or editor availability")
	}
	t.Logf("interactive reads increased, messenger writes=%d deliveries=0 editor operations=0", p.sends()-sends)
}

func checkMarkedAccess(t *testing.T, c *compact, admin *agent, id, tag string, body map[string]any) {
	t.Helper()
	_, viewer, _ := personWithSession(t, admin, c.r.App, "target-reader", "viewer")
	reader := serviceToken(c.mm, "target-reader", "viewer")
	service := serviceToken(c.mm, "target-checker", "admin")
	token := admin.json(http.MethodPost, "/api/v1/me/personal-access-tokens",
		`{"name":"target-read","permissions":["destinations:read","templates:preview"]}`, http.StatusCreated)["value"].(string)
	narrow := patClient{t: t, base: c.r.App, token: token}
	target := targetRequest(t, id, nil)
	path := "/api/v1/destinations/" + id
	const test = `{"source":{"kind":"example"}}`
	body["is_test"] = false
	save := draftJSON(t, body)
	before := len(c.requests())
	for _, a := range []answer{
		viewer.putWithIfMatch(path, save, tag), viewer.do(http.MethodPost, targetPreview, target),
		viewer.do(http.MethodPost, path+"/tests", test),
		narrow.do(http.MethodPut, path, save, "If-Match", tag), narrow.do(http.MethodPost, targetPreview, target),
		narrow.do(http.MethodPost, path+"/tests", test),
		reader.do(http.MethodPut, path, save, "If-Match", tag), reader.do(http.MethodPost, targetPreview, target),
		reader.do(http.MethodPost, path+"/tests", test),
	} {
		if a.status != http.StatusForbidden {
			t.Fatalf("marked target without the necessary permission returned %d", a.status)
		}
	}
	if len(c.requests()) != before {
		t.Fatal("an unauthorized request reached the fake")
	}
	if out := service.json(http.MethodPost, targetPreview, target, http.StatusOK); out["is_test"] != true {
		t.Fatal("authorized Service account did not see the current mark")
	}
}

func TestMarkedDestinationBroken(t *testing.T) {
	h := Start(t, DevProcess)
	e := newMM(t, h, h.Replicas[0])
	id := e.destination("broken", e.connection(50), fakemattermost.ChannelAlerts, nil, 50)
	e.route("broken", "broken", []string{id}, nil)
	member := e.fmm + "/channels/" + fakemattermost.ChannelAlerts + "/members/" + fakemattermost.BotUserID
	e.fake(http.MethodDelete, member, "")
	e.group("failed", "Failed")
	e.alert("failed", "one", `{"team":"broken","cluster":"a"}`, "")
	e.notify("failed", "first notification")
	e.waitHealth(id, "broken")
	eventually(t, "MusterDestinationBroken", func() bool {
		return slices.Contains(e.internalAlerts(), "MusterDestinationBroken")
	})
	m := markSaves{t: t, api: e.api}
	path := "/api/v1/destinations/" + id
	d, tag := m.read(path)
	body := messengerBody(d)
	body["is_test"] = true
	before := len(e.requests())
	m.saved("mark while unreachable", m.put(path, body, tag))
	if len(e.requests()) != before {
		t.Fatal("marking a broken Destination checked it")
	}
	e.fake(http.MethodPut, member, "")
	const state = `SELECT count(*) FROM deliveries WHERE state='pending'`
	pending, attempts := h.count(t, state), len(e.calls(http.MethodPost, "/api/v4/posts"))
	beforeMetrics, _ := counters(t, e.r)
	out := e.api.json(http.MethodPost, targetPreview, targetRequest(t, id, nil), http.StatusOK)
	got, _ := m.read(path)
	afterMetrics, _ := counters(t, e.r)
	if out["is_test"] != true || !reflect.DeepEqual(got["health"], d["health"]) ||
		!slices.Contains(e.internalAlerts(), "MusterDestinationBroken") || h.count(t, state) != pending ||
		len(e.calls(http.MethodPost, "/api/v4/posts")) != attempts || beforeMetrics != afterMetrics {
		t.Fatalf("target analysis touched Broken, delivery or its Internal alert, pending=%d", pending)
	}
	t.Logf("verified reachable %s, Broken unchanged, pending=%d, no new writes", id, pending)
}
