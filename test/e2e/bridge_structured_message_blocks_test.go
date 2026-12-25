// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

//go:build e2e

package e2e

import (
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/muster-io/muster/internal/fakes/fakebridge"
	"github.com/muster-io/muster/internal/messages"
)

// TestBridgeStructuredMessageBlocks compares the native Root, edit, Thread
// and inert test with and without structured rendering in the same Connection.
func TestBridgeStructuredMessageBlocks(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	e := newBRD(t, h, r)
	e.people()
	c := &compact{mm: e.mm, br: e}
	caps := fakebridge.DefaultConfig().Capabilities
	caps.StructuredBlocks, caps.EditThreadReplies = new(true), new(true)
	e.configure(`{"capabilities":` + mustJSON(caps) + "}")
	e.checkEverywhere()
	api, dest := e.api, e.destination("profiles", fakebridge.ChannelAlerts)
	preset := readBuiltinProfiles(t, api)["compact"]
	if a := putOrganization(api, func(o profileJSON) {
		o["message_status_styles"].(profileJSON)["firing"].(profileJSON)["color"] = "#AbCdEf"
	}); a.status != http.StatusOK {
		t.Fatalf("Organization color %d %s", a.status, a.body)
	}
	org := api.json(http.MethodGet, "/api/v1/organization", "", http.StatusOK)
	if color := org["message_status_styles"].(profileJSON)["firing"].(profileJSON)["color"]; color != "#AbCdEf" {
		t.Fatalf("stored Organization color %v", color)
	}
	path := "/api/v1/destinations/" + dest + "/tests"
	route := c.routeOf("Bridge profiles", "brprofiles", []string{"alertname"}, []string{dest}, "")
	profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": preset["id"], "name": "Bridge blocks"}), http.StatusCreated)
	block := func(i int, kind string, settings profileJSON) profileJSON {
		return profileJSON{"id": fmt.Sprintf("MB%012d", i), "kind": kind, "settings": settings}
	}
	blocks := []profileJSON{
		block(1, "heading", profileJSON{"show_number": false}),
		block(2, "custom_text", profileJSON{"text": "First"}),
		block(3, "labels", profileJSON{"source": "common", "labels": []string{"cluster"}}),
		block(4, "labels", profileJSON{"source": "common", "labels": []string{"zone"}}),
		block(5, "alerts", profileJSON{"format": "d", "labels": []string{"pod"}, "annotations": []string{"note"}, "show_resolved": true, "resolved_style": "emoji"}),
		block(6, "buttons", profileJSON{}),
	}
	doc := profileJSON{"blocks": blocks}
	profile = api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
	rt := impactRoute(t, h, api, route)
	savedProfileRoute(rt, func(o profileJSON) { o["message_profile"] = profileJSON{"profile_id": profile["id"]} })
	labels := func(pod string) map[string]string {
		return map[string]string{"category": "brprofiles", "cluster": "east", "zone": "west", "pod": pod, "tmp_private": "never-visible"}
	}
	group := c.fire("brprof", "BridgeHigh", map[string]string{}, labels("worker"), labels("finished"))
	eventually(t, "Bridge Root", func() bool { return len(e.all()) == 1 })
	root := e.all()[0]
	post := root.Envelope
	l := post.Layout
	if post.Title != "BridgeHigh" || post.Status != "firing" || post.Color != "#abcdef" || post.Emoji == "" ||
		!strings.Contains(post.Link.Url, "/alert-groups/"+group) ||
		post.ChannelId != fakebridge.ChannelAlerts || len(post.Buttons) == 0 || l == nil || l.Blocks == nil ||
		l.ShowNumber == nil || *l.ShowNumber || l.ShowStatusWord == nil || *l.ShowStatusWord {
		t.Fatalf("unexpected Bridge Root %+v", post)
	}
	parts := *l.Blocks
	if len(parts) < 4 || parts[0].Fallback != "First" || parts[1].Kind != "labels" || parts[2].Kind != "labels" ||
		parts[1].Id == parts[2].Id || !strings.Contains(parts[1].Fallback, "east") || !strings.Contains(parts[2].Fallback, "west") ||
		parts[3].Kind != "alerts" || !strings.Contains(parts[3].Fallback, "finished") {
		t.Fatalf("unordered blocks %+v", parts)
	}
	posts := func() int { return len(e.bridgeCalls(http.MethodPost, "/v1/messages")) }
	checkWire := func() {
		t.Helper()
		for _, req := range e.bridgeCalls(http.MethodPost, "/v1/messages") {
			for _, hidden := range []string{"never-visible", "_profile", `"number":`, `"order":`, `"word":`} {
				if strings.Contains(req.Body, hidden) {
					t.Fatalf("exposed %q in %s", hidden, req.Body)
				}
			}
		}
	}
	checkWire()
	e.settled()
	c.alert("brprof", "brprof-2", draftJSON(t, labels("third")), "")
	c.notify("brprof", "new alerts added")
	advance(t, r, 61)
	eventually(t, "Bridge Thread reply", func() bool {
		ms := e.all()
		return len(ms) == 1 && ms[0].ID == root.ID && len(ms[0].Replies) == 1
	})
	reply := e.all()[0].Replies[0]
	if reply.ID == "" || reply.Input.Layout == nil || len(reply.Input.Layout.Blocks) == 0 ||
		reply.Input.Layout.Blocks[0].Kind != "thread_event" || !strings.Contains(reply.Input.Body, "third") {
		t.Fatalf("Thread reply %+v", reply)
	}
	c.alert("brprof", "brprof-1", draftJSON(t, labels("finished")), `,"status":"resolved"`)
	c.notify("brprof", "partial resolution")
	eventually(t, "resolved row under a firing Bridge Root", func() bool {
		ms := e.all()
		if len(ms) != 1 || ms[0].ID != root.ID || len(ms[0].Edits) == 0 {
			return false
		}
		edit := ms[0].Edits[len(ms[0].Edits)-1]
		if edit.Status != "firing" || edit.Color != "#abcdef" || edit.Layout == nil || edit.Layout.Blocks == nil {
			return false
		}
		for _, part := range *edit.Layout.Blocks {
			if part.Rows == nil {
				continue
			}
			for _, row := range *part.Rows {
				if row.Resolved && row.ResolvedEmoji != nil && *row.ResolvedEmoji != "" &&
					strings.Contains(part.Fallback, *row.ResolvedEmoji) && strings.Contains(part.Fallback, "finished") {
					return true
				}
			}
		}
		return false
	})
	const observations = `SELECT jsonb_build_object(
		'groups', (SELECT count(*) FROM alert_groups),
		'timeline', (SELECT count(*) FROM timeline_entries),
		'deliveries', (SELECT jsonb_agg(jsonb_build_array(id,state,desired_version,actual_version) ORDER BY id) FROM deliveries),
		'replies', (SELECT jsonb_agg(jsonb_build_array(id,state) ORDER BY id) FROM thread_replies),
		'updates', (SELECT count(*) FROM open_group_updates),
		'results', (SELECT count(*) FROM profile_template_results)
	)::text`
	var state string
	eventually(t, "Bridge publication, edit and Thread committed", func() bool {
		state = h.text(t, `SELECT coalesce((`+observations+`
			WHERE NOT EXISTS (SELECT FROM deliveries WHERE state='pending')
			AND NOT EXISTS (SELECT FROM thread_replies WHERE state IN ('collecting','pending'))
			AND NOT EXISTS (SELECT FROM open_group_updates)
			AND NOT EXISTS (SELECT FROM profile_template_results)), '')`)
		return state != ""
	})
	original := e.all()[0]
	last := original.Edits[len(original.Edits)-1]
	saved, tag := rt.read()
	draft := profileJSON{"channel": "bridge", "language": "en", "document": doc, "destination_id": dest, "route_id": route, "route_etag": tag, "alert_group_id": group}
	preview := func() profileJSON {
		t.Helper()
		return api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
	}
	before := posts()
	out := preview()
	budget := out["budget"].(profileJSON)
	if !strings.HasSuffix(out["output"].(string), "\n\n"+last.Body) || budget["fits"] != true || budget["basis"] != "payload" ||
		budget["request_bytes"].(float64) <= float64(len(last.Body)) || budget["used"] != float64(utf8.RuneCountInString(last.Body)) ||
		budget["title_length"] != float64(utf8.RuneCountInString(last.Title)) {
		t.Fatalf("preview %+v, edited Root %+v", out, last)
	}
	for _, event := range []string{"created", "acknowledged"} {
		unavailable := maps.Clone(draft)
		unavailable["event"] = event
		result := api.json(http.MethodPost, profilePreviews, draftJSON(t, unavailable), http.StatusOK)
		sections := result["sections"].([]any)
		if result["output"] != "" || result["thread_event"] != nil || len(sections) != len(blocks) {
			t.Fatalf("%s without Timeline entry: %+v", event, result)
		}
		for n, section := range sections {
			s := section.(profileJSON)
			if s["id"] != blocks[n]["id"] || s["output"] != "" || s["status"] != "unavailable" || s["diagnostic"] != "thread_renderer_unavailable" {
				t.Fatalf("%s section %d: %+v", event, n, s)
			}
		}
	}
	blocks[1]["settings"] = profileJSON{"text": "Unsaved quiet"}
	body := func(d profileJSON) string { return draftJSON(t, profileJSON{"profile_draft": d}) }
	viewer := saToken(t, r, "bridge-draft-viewer", "viewer")
	viewer.json(http.MethodPost, path, body(draft), http.StatusForbidden)
	for _, tc := range []struct {
		field, value string
		status       int
	}{
		{"channel", "telegram", 422}, {"route_etag", `"99999"`, 412}, {"event", "ack_timeout", 422},
	} {
		invalid := maps.Clone(draft)
		invalid[tc.field] = tc.value
		api.json(http.MethodPost, path, body(invalid), tc.status)
	}
	if before != posts() {
		t.Fatal("preview or refused draft sent a message")
	}
	send := func() fakebridge.Message {
		t.Helper()
		before := posts()
		out := preview()
		a := api.do(http.MethodPost, path, body(draft))
		var result destTestResult
		decode(t, a, &result)
		ms := e.testMessages()
		if a.status != http.StatusOK || classes(result) != "message:none" || header(result.Steps[0], "Authorization") != "Bearer [redacted]" ||
			posts() != before+1 || len(ms) == 0 {
			t.Fatalf("draft test %d %s", a.status, a.body)
		}
		test := ms[len(ms)-1]
		m := test.Envelope
		if m.Notify || len(m.Mentions) != 0 || len(test.Replies) != 0 || len(m.Buttons) == 0 || m.Title != last.Title || m.Color != "#abcdef" ||
			!strings.HasPrefix(m.Body, messages.TestMark("en")+"\n\nUnsaved quiet") ||
			!strings.HasSuffix(out["output"].(string), strings.TrimPrefix(m.Body, messages.TestMark("en"))) {
			t.Fatalf("draft %v, test %+v", out, m)
		}
		checkWire()
		return test
	}
	test := send()
	if layout := test.Envelope.Layout; layout == nil || layout.Blocks == nil || (*layout.Blocks)[0].Kind != "test_marker" {
		t.Fatalf("missing test marker %+v", test)
	}
	if a := e.answer(e.press(test.ID, fakebridge.BobID, test.Envelope.Buttons[0].Label)); a.Text != textTestPress {
		t.Fatalf("answer %+v", a)
	}
	// Refresh on the other replica only. A local cache must not keep sending blocks.
	caps.StructuredBlocks = new(false)
	e.configure(`{"capabilities":` + mustJSON(caps) + "}")
	other := patClient{t: t, base: h.Replicas[len(h.Replicas)-1].App, token: api.token}
	if check := other.json(http.MethodPost, "/api/v1/connections/"+e.conn+"/checks", "", http.StatusOK); check["ok"] != true {
		t.Fatalf("Bridge capability refresh %+v", check)
	}
	if legacy := send(); legacy.Envelope.Layout != nil || legacy.Envelope.Body != test.Envelope.Body {
		t.Fatalf("unsafe legacy projection %+v", legacy)
	}
	entries := api.json(http.MethodGet, "/api/v1/audit-log?action=destination.tested&limit=20", "", 200)["items"].([]any)
	if len(entries) != 2 {
		t.Fatalf("audit entries %d", len(entries))
	}
	for _, entry := range entries {
		details := draftJSON(t, entry.(profileJSON)["details"])
		if !strings.Contains(details, "profile_draft") || strings.Contains(details, "document") || strings.Contains(details, "Unsaved") {
			t.Fatalf("audit %s", details)
		}
	}
	api.json(http.MethodPost, path, `{"source":{"kind":"example"}}`, http.StatusOK)
	if tests := e.testMessages(); len(tests) != 3 || tests[2].Envelope.Layout == nil || tests[2].Envelope.Layout.Blocks != nil {
		t.Fatalf("legacy test %+v", tests)
	}
	if now, etag := rt.read(); etag != tag || !reflect.DeepEqual(now, saved) || state != h.text(t, observations) || !reflect.DeepEqual(e.all()[0], original) {
		t.Fatal("test, preview or press changed the Route, Alert Group, Root or queue")
	}
}

// The same saved profile is used by the Root, preview and inert test.
// After an ordinary Thread reply, removal must reuse that Thread even
// when the edit window has expired.
func TestBridgeProfileFinalReply(t *testing.T) {
	for _, structured := range []bool{false, true} {
		t.Run(fmt.Sprintf("blocks=%t", structured), func(t *testing.T) {
			h := Start(t, DevProcess)
			r := h.Replicas[0]
			e := newBRD(t, h, r)
			dest, route := e.windowed("final")
			caps := fakebridge.DefaultConfig().Capabilities
			caps.StructuredBlocks = new(structured)
			limit := 0
			if structured {
				limit = 2
				caps.Buttons.MaxPerMessage, caps.Buttons.MaxPerRow = limit, limit
			} else {
				caps.Buttons = nil
			}
			e.configure(`{"capabilities":` + mustJSON(caps) + "}")
			e.checkEverywhere()

			api := e.api
			rt := impactRoute(t, h, api, route)
			doc := profileJSON{"blocks": []profileJSON{
				{"id": "MB000000000001", "kind": "heading", "settings": profileJSON{}},
				{"id": "MB000000000002", "kind": "custom_text", "settings": profileJSON{"text": "Pinned text"}},
				{"id": "MB000000000003", "kind": "alerts", "settings": profileJSON{"format": "b", "labels": []string{"pod"}}},
				{"id": "MB000000000004", "kind": "buttons", "settings": profileJSON{}},
			}}
			preset := readBuiltinProfiles(t, api)["compact"]
			profile := api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"source_id": preset["id"], "name": "Final reply"}), http.StatusCreated)
			api.json(http.MethodPut, profileURL(profile), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", profile["etag"].(string))
			savedProfileRoute(rt, func(o profileJSON) {
				o["message_profile"] = profileJSON{"profile_id": profile["id"]}
				o["policy"].(profileJSON)["snooze_durations_seconds"] = []int{3600, 14400}
			})
			group := e.start("f1", "WindowedAlert", "final", "final")
			eventually(t, "initial Bridge Root", func() bool { return len(e.all()) == 1 })
			e.settled()
			root := e.all()[0]
			if len(root.Envelope.Buttons) != limit || !strings.Contains(root.Envelope.Body, "Pinned text") ||
				strings.Contains(root.Envelope.Body, "snooze 1h") != (limit == 0) {
				t.Fatalf("Root controls %+v", root.Envelope)
			}
			_, tag := rt.read()
			draft := profileJSON{"channel": "bridge", "document": doc, "language": "en", "destination_id": dest,
				"route_id": route, "route_etag": tag, "alert_group_id": group}
			out := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
			sections := out["sections"].([]any)
			buttons := sections[len(sections)-1].(profileJSON)
			items := buttons["buttons"].(profileJSON)["items"].([]any)
			if !strings.HasSuffix(out["output"].(string), "\n\n"+root.Envelope.Body) || len(items) != limit ||
				(limit == 0 && (buttons["status"] != "empty" || buttons["output"] != "")) {
				t.Fatalf("Root preview %+v", out)
			}
			api.json(http.MethodPost, "/api/v1/destinations/"+dest+"/tests", draftJSON(t, profileJSON{"profile_draft": draft}), http.StatusOK)
			tests := e.testMessages()
			if len(tests) != 1 || tests[0].Envelope.Body != messages.TestMark("en")+"\n\n"+root.Envelope.Body ||
				len(tests[0].Envelope.Buttons) != limit || tests[0].Envelope.Notify || len(tests[0].Envelope.Mentions) != 0 {
				t.Fatalf("test reply %+v", tests)
			}
			for n, item := range items {
				label := item.(profileJSON)["label"]
				if label != root.Envelope.Buttons[n].Label || label != tests[0].Envelope.Buttons[n].Label ||
					root.Envelope.Buttons[n].Data == tests[0].Envelope.Buttons[n].Data {
					t.Fatalf("button %d: %+v, %+v, %+v", n, item, root.Envelope.Buttons[n], tests[0].Envelope.Buttons[n])
				}
			}
			draft["event"] = "reminder"
			reminder := api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
			event := reminder["thread_event"].(profileJSON)
			if got := event["buttons"].(profileJSON)["items"].([]any); len(got) != limit {
				t.Fatalf("Reminder controls %+v", got)
			}

			id := e.deliveryID(group, dest)
			e.alert("f1", "other", `{"team":"final","cluster":"final","pod":"other"}`, "")
			e.notify("f1", "new alerts added")
			advance(t, r, 61)
			eventually(t, "stored Bridge profile and Thread reference", func() bool {
				return h.count(t, fmt.Sprintf(`SELECT count(*) FROM deliveries WHERE id=%d AND state='delivered'
					AND desired_payload ? '_profile' AND thread_anchor_id='t-%s'`, id, root.ID)) == 1
			})
			updated := e.all()[0]
			if len(updated.Replies) != 1 || updated.Replies[0].ThreadRef == "" {
				t.Fatalf("missing initial Thread reply %+v", updated)
			}
			advance(t, r, 660)
			removed := savedProfileRoute(rt, func(o profileJSON) { o["destination_entries"] = []profileJSON{} })
			if entries, ok := removed["destination_entries"].([]any); !ok || len(entries) != 0 {
				t.Fatalf("expected no Destinations after removing %s, got %v", dest, removed["destination_entries"])
			}
			eventually(t, "Bridge delivery retired", func() bool {
				return h.count(t, fmt.Sprintf("SELECT count(*) FROM deliveries WHERE id=%d AND state='retired'", id)) == 1
			})
			all := e.all()
			if len(all) != 2 || all[0].ID != root.ID || len(all[0].Edits) != len(updated.Edits) || len(all[0].Replies) != 2 {
				t.Fatalf("expected one extra Thread reply %+v", all)
			}
			final := all[0].Replies[1]
			reply := final.Input
			if final.SentThreadRef == nil || *final.SentThreadRef != updated.Replies[0].ThreadRef || final.Truncated ||
				reply.Notify || len(reply.Mentions) != 0 || len(reply.Buttons) != 0 || (reply.Layout != nil) != structured ||
				strings.Count(reply.Body, "WindowedAlert") != 1 || !strings.Contains(reply.Body, root.Envelope.Link.Url) ||
				strings.Count(reply.Body, "Pinned text") != 1 || strings.Count(reply.Body, "No longer updated here") != 1 ||
				strings.Contains(reply.Body, "snooze 1h") {
				t.Fatalf("final reply %+v", final)
			}
			calls := e.bridgeCalls(http.MethodPost, "/v1/messages/"+root.ID+"/thread-replies")
			if len(calls) != 2 || keyOf(calls[1]) != fmt.Sprintf("final-%s-%d", dest, id) ||
				countOf(deliveryEvents(e.timeline(group, "")), "final_edit") != 1 {
				t.Fatalf("final reply calls %+v", calls)
			}
		})
	}
}
