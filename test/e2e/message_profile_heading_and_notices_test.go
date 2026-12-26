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
	"github.com/muster-io/muster/internal/fakes/fakeserver"
	"github.com/muster-io/muster/internal/messages"
)

// The acknowledgement time is the persisted transition, in the time zone
// pinned when the group was created. The old layout has no such line.
func (h *Harness) ackTimeLine(t *testing.T, group string, active bool) string {
	t.Helper()
	if !active {
		return ""
	}
	zone := h.text(t, `SELECT p.document->>'time_zone' FROM alert_group_presentations p
		JOIN alert_groups g ON g.id=p.alert_group_id WHERE g.public_id='`+group+"'")
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	seconds := h.count(t, "SELECT floor(extract(epoch FROM acknowledged_at))::bigint FROM alert_groups WHERE public_id='"+group+"'")
	return "\nAcknowledged at " + time.Unix(seconds, 0).In(loc).Format("2006-01-02 15:04 MST")
}

// A previous server accepted non-empty format names, even on disabled
// blocks and in Route changes. Recreate only those stored values directly.
func TestStoredCustomTextDelivery(t *testing.T) {
	h := Start(t, DevProcess)
	c := &compact{mm: newMM(t, h, h.Replicas[0])}
	dest := c.destination("stored", c.connection(50), fakemattermost.ChannelAlerts, nil, 50)
	route := c.routeOf("Stored formats", "stored", []string{"alertname"}, []string{dest}, "")
	rt := impactRoute(t, h, c.api, route)
	doc := profileJSON{"blocks": []profileJSON{
		{"id": "MB000000000001", "kind": "heading", "settings": profileJSON{}},
		{"id": "MB000000000002", "kind": "custom_text", "settings": profileJSON{"enabled": false, "text": "Disabled", "format": "plain"}},
		{"id": "MB000000000003", "kind": "custom_text", "settings": profileJSON{"text": "Unsupported"}},
		{"id": "MB000000000004", "kind": "custom_text", "settings": profileJSON{"text": "KeptText"}},
		{"id": "MB000000000007", "kind": "information", "settings": profileJSON{"fields": []string{"started_at"}}},
		{"id": "MB000000000008", "kind": "alerts", "settings": profileJSON{"limit": 12}},
		{"id": "MB000000000005", "kind": "service", "settings": profileJSON{}},
		{"id": "MB000000000006", "kind": "buttons", "settings": profileJSON{}},
	}}
	p := c.api.json(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Stored", "document": doc}), http.StatusCreated)
	assign := func(format string) func(profileJSON) {
		return func(m profileJSON) {
			change := profileJSON{"id": "MB000000000003", "settings": profileJSON{"format": format}}
			m["message_profile"] = profileJSON{"profile_id": p["id"], "route_channels": profileJSON{"mattermost": profileJSON{"changes": []profileJSON{change}}}}
		}
	}
	profileFieldError(t, profileRoutePut(rt, c.api, assign("markdow")), "/message_profile/route_channels/mattermost/changes/0/settings/format")
	savedProfileRoute(rt, assign("plain"))
	checkProjection := func() {
		t.Helper()
		current, _ := rt.read()
		_, fields, listed, _ := layoutOf(t, current)
		if current["own_message_layout"] != false || listed != float64(12) || !slices.Equal(fields, []string{"started"}) {
			t.Fatalf("stored profile lost in projection: %v", current["message_layout"])
		}
	}
	checkProjection()
	storeEarlierFormats := func() {
		t.Helper()
		h.exec(t, fmt.Sprintf(`BEGIN;
			SET LOCAL muster.message_profile_writer = '2';
			UPDATE message_profiles SET document=jsonb_set(document, '{blocks,1,settings,format}', '"htm"') WHERE public_id='%s';
			UPDATE routes SET message_overrides=jsonb_set(message_overrides, '{route_channels,mattermost,changes,0,settings,format}', '"markdow"') WHERE public_id='%s';
			COMMIT`, p["id"], route))
	}
	storeEarlierFormats()
	checkProjection()
	fire := func(key string) (string, string) {
		t.Helper()
		g := c.fire(key, key, nil, map[string]string{"category": "stored"})
		root := c.root(c.number(g))
		a := root.attachment(t)
		if !strings.Contains(a.Text, "KeptText") || strings.Contains(a.Text, "Unsupported") || strings.Contains(a.Text, "Disabled") || len(a.Actions) == 0 {
			t.Fatalf("unexpected Root %q, actions %v", a.Text, actionNames(a))
		}
		return g, root.ID
	}
	group, id := fire("FirstStored")
	if out := c.command(group, "acknowledge"); out != "done" {
		t.Fatalf("acknowledge: %s", out)
	}
	eventually(t, "edit the original Root and retain the other blocks", func() bool {
		a := c.post(id).attachment(t)
		return strings.Contains(a.Text, "KeptText") && !strings.Contains(a.Text, "Unsupported") &&
			strings.Contains(a.Text, "Acknowledged by admin") && slices.Contains(actionNames(a), "Unack")
	})
	fire("NextStored")

	// A successful Route template takes its fields from the frozen layout.
	templated := c.routeOf("Stored template", "templated", []string{"alertname"}, []string{dest}, "TemplateBody")
	savedProfileRoute(impactRoute(t, h, c.api, templated), func(m profileJSON) {
		m["message_profile"] = profileJSON{"profile_id": p["id"]}
	})
	g := c.fire("withtemplate", "WithTemplate", nil, map[string]string{"category": "templated"})
	a := c.root(c.number(g)).attachment(t)
	if !strings.Contains(a.Text, "TemplateBody") || fieldTitles(a) != "Started" {
		t.Fatalf("template frame: %s / %s", a.Text, fieldTitles(a))
	}
	if h.count(t, `SELECT count(*) FROM alert_group_presentations p JOIN alert_groups g ON g.id=p.alert_group_id
		WHERE g.public_id='`+g+`' AND p.document#>>'{layouts,mattermost,alerts_listed}'='12'`) != 1 {
		t.Fatal("missing pinned alert limit")
	}

	// Each document can be repaired first, without an impact reset. New
	// input is strict even while another stored layer contains a typo.
	fixProfile := func() {
		t.Helper()
		current := readProfile(c.api, p)
		c.api.json(http.MethodPut, profileURL(p), draftJSON(t, profileJSON{"document": doc}), http.StatusOK, "If-Match", current["etag"].(string))
		checkProjection()
	}
	fixRoute := func() {
		t.Helper()
		profileFieldError(t, profileRoutePut(rt, c.api, assign("wrong")), "/message_profile/route_channels/mattermost/changes/0/settings/format")
		savedProfileRoute(rt, assign("plain"))
		checkProjection()
	}
	fixProfile()
	fixRoute()
	storeEarlierFormats()
	fixRoute()
	fixProfile()
}

// Exercise the real group clock, dispatcher and Destination set. No preview
// creates, signs or presses an action.
func TestMessageProfileHeadingAndNotices(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c := &compact{mm: newMM(t, h, r)}
	api := c.api
	profiles := readBuiltinProfiles(t, api)
	if a := putOrganization(api, func(o profileJSON) { o["time_zone"] = "Europe/Moscow" }); a.status != http.StatusOK {
		t.Fatalf("time zone: %s", a.body)
	}
	dest := c.destination("header", c.connection(100), fakemattermost.ChannelAlerts, nil, 100)
	if a := c.putButtons(dest, `{"source":"own","items":[{"button":"acknowledge"}]}`, ""); a.status != http.StatusOK {
		t.Fatalf("buttons: %s", a.body)
	}
	buttons := c.buttonsOf(dest)
	route := c.routeOf("Heading", "head", []string{"alertname"}, []string{dest}, "")
	// Paging normally queues an ack timeout reply 15 minutes into each
	// firing period. Keep this Route's timer outside the two clock jumps.
	savedProfileRoute(impactRoute(t, h, api, route), func(o profileJSON) {
		o["policy"].(profileJSON)["ack_timeout"].(profileJSON)["first_interval_seconds"] = 3600
		o["message_profile"] = profileJSON{"profile_id": profiles["detailed"]["id"]}
	})
	advanceAll := func(seconds int) {
		t.Helper()
		clock := advance(t, r, seconds)
		for _, rep := range h.Replicas {
			eventually(t, rep.name()+" on the advanced clock", func() bool {
				return readClock(t, rep).OffsetSeconds == clock.OffsetSeconds
			})
		}
	}
	c.group("clock", "QueueDelay")
	notify := func(status, reason string) {
		t.Helper()
		for i, pod := range []string{"pod-1", "pod-2"} {
			labels := draftJSON(t, profileJSON{"cluster": "clock", "pod": pod, "category": "head"})
			extra := fmt.Sprintf(`,"status":"%s","annotations":{"summary":"Delayed","description":"detail %d","why":"<hot> @all"}`, status, i+1)
			c.alert("clock", pod, labels, extra)
		}
		c.notify("clock", reason)
	}
	notify("firing", "first notification")
	group := c.groupOf("clock")
	root := c.root(c.number(group))
	const resolvedReply = "Resolved automatically"
	resolveReplies := `SELECT count(*) FROM thread_replies t JOIN alert_groups g ON g.id = t.alert_group_id
		WHERE g.public_id = '` + group + `' AND t.event = 'resolved'`
	traffic := &layoutPreview{compact: c, h: h}
	title := c.alertGroup(group)["title"].(string)
	post := func(draft profileJSON) profileJSON {
		t.Helper()
		draft["route_id"], draft["alert_group_id"], draft["destination_id"], draft["channel"] = route, group, dest, "telegram"
		return api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
	}
	check := func(status string, minutes int64) {
		t.Helper()
		eventually(t, "profile sample "+status, func() bool { return c.alertGroup(group)["status"] == status })
		// The fake servers count both Root edits and Thread replies. Check all
		// three queues in the same snapshot before taking the baseline.
		eventually(t, "profile sample edits and Thread replies", func() bool {
			return h.count(t, `SELECT (SELECT count(*) FROM open_group_updates)
				+ (SELECT count(*) FROM deliveries WHERE state = 'pending')
				+ (SELECT count(*) FROM thread_replies WHERE state IN ('collecting','pending'))`) == 0
		})
		if minutes > 0 {
			want, replies := []int{http.StatusCreated}, int64(1)
			if minutes == 40 {
				want, replies = append(want, http.StatusTooManyRequests, http.StatusCreated), 2
			}
			var statuses []int
			for _, call := range c.calls(http.MethodPost, "/api/v4/posts") {
				if strings.Contains(call.Body, `"root_id":"`+root.ID+`"`) && strings.Contains(call.Body, resolvedReply) {
					statuses = append(statuses, call.Status)
				}
			}
			if sent := h.count(t, resolveReplies+` AND t.state = 'sent'`); sent != replies || !slices.Equal(statuses, want) {
				t.Fatalf("Resolve replies before preview under %s: %v, %d sent", root.ID, statuses, sent)
			}
		}
		before := traffic.sends()
		seconds := int64(0)
		if minutes > 0 {
			seconds = h.count(t, `SELECT floor(extract(epoch FROM resolved_at-created_at))::bigint FROM alert_groups WHERE public_id='`+group+`'`)
			if seconds/60 != minutes {
				t.Fatalf("elapsed at %d min: %ds", minutes, seconds)
			}
		}
		// The same Root must show the clock used by preview, including after Reopen.
		live := c.post(root.ID).attachment(t).Text
		if minutes > 0 {
			if !strings.Contains(live, "Duration: "+messages.Duration("en", seconds)) || !strings.Contains(live, "Resolved:") {
				t.Fatalf("original Root after %d minutes: %q", minutes, live)
			}
			sample := post(profileJSON{"document": profileJSON{"blocks": []profileJSON{
				{"id": "MB0000000000AA", "kind": "heading", "settings": profileJSON{}},
				{"id": "MB0000000000AB", "kind": "information", "settings": profileJSON{"fields": []string{"firing_total"}}},
				{"id": "MB0000000000AC", "kind": "alerts", "settings": profileJSON{"show_resolved": false}},
			}}})
			if !strings.Contains(sample["output"].(string), "0 / 2") {
				t.Fatalf("resolved Alerts missing from total: %v", sample)
			}
		} else if strings.Contains(live, "Duration:") || strings.Contains(live, "Resolved:") {
			t.Fatalf("resolution fields on open Root: %q", live)
		}
		if status == "acknowledged" && !strings.Contains(live, h.ackTimeLine(t, group, true)) {
			t.Fatalf("missing acknowledgement time: %q", live)
		}
		for _, lang := range []string{"en", "ru"} {
			for _, key := range []string{"compact", "detailed"} {
				stored := profiles[key]
				out := post(profileJSON{"language": lang, "profile_id": stored["id"], "profile_etag": stored["etag"]})
				sections := out["sections"].([]any)
				head := sections[0].(profileJSON)
				header := head["heading"].(profileJSON)
				if header["status"] != status || header["emoji"] != messages.StatusEmoji(status) || !strings.HasSuffix(header["url"].(string), "/"+group) ||
					strings.Count(head["output"].(string), header["emoji"].(string)) != 1 || strings.Contains(head["output"].(string), header["status_word"].(string)) {
					t.Fatalf("heading: %v", head)
				}
				fields := sections[3].(profileJSON)["information"].(profileJSON)["fields"].([]any)
				want := []string{"started_at"}
				if key == "detailed" && minutes > 0 {
					want = append(want, "resolved_at", "duration")
				}
				if !slices.Equal(strs(fields, "field"), want) || !strings.Contains(fields[0].(profileJSON)["value"].(string), "MSK") ||
					len(want) == 3 && fields[2].(profileJSON)["value"] != messages.Duration(lang, seconds) {
					t.Fatalf("%s %s at %d: %v", lang, key, minutes, fields)
				}
				b := sections[len(sections)-1].(profileJSON)["buttons"].(profileJSON)
				var commands []string
				switch status {
				case "firing":
					commands = []string{"acknowledge"}
				case "acknowledged":
					commands = []string{"unacknowledge"}
				case "snoozed":
					commands = []string{"acknowledge", "unsnooze"}
				}
				if !slices.Equal(strs(b["items"], "command"), commands) || strings.Contains(draftJSON(t, b), "action_id") {
					t.Fatalf("buttons for %s: %v", status, b)
				}
			}
		}
		if before != traffic.sends() || c.buttonsOf(dest) != buttons || c.alertGroup(group)["title"] != title {
			t.Fatal("preview changed delivery, title or buttons")
		}
	}
	check("firing", 0)
	blocks := []profileJSON{
		{"id": "MB0000000000AA", "kind": "heading", "settings": profileJSON{"show_number": false}},
		{"id": "MB0000000000AB", "kind": "summary", "settings": profileJSON{"source": "why", "bold": true}},
		{"id": "MB0000000000AC", "kind": "description", "settings": profileJSON{"differences": "per_alert"}},
		{"id": "MB0000000000AD", "kind": "information", "settings": profileJSON{"fields": []string{"route"}}},
		{"id": "MB0000000000AE", "kind": "information", "settings": profileJSON{"fields": []string{"started_at"}, "captions": profileJSON{"started_at": "Start"}, "icons": profileJSON{"started_at": "⏱"}}},
		{"id": "MB0000000000AF", "kind": "service", "settings": profileJSON{"enabled": false}},
		{"id": "MB0000000000AG", "kind": "buttons", "settings": profileJSON{"enabled": false}},
	}
	doc := profileJSON{"blocks": blocks}
	draft := profileJSON{"document": doc, "language": "en"}
	out := post(draft)
	parts := out["sections"].([]any)
	line := parts[0].(profileJSON)
	if line["heading"].(profileJSON)["text"] != title || strings.Contains(line["output"].(string), "#") ||
		parts[1].(profileJSON)["output"] != "<b>&lt;hot&gt; @\u200ball</b>" ||
		len(parts[2].(profileJSON)["rows"].([]any)) != 2 || !strings.Contains(out["output"].(string), "detail 1") ||
		!strings.Contains(out["output"].(string), "detail 2") || !strings.Contains(parts[4].(profileJSON)["output"].(string), "⏱ Start") ||
		parts[6].(profileJSON)["status"] != "hidden" || c.alertGroup(group)["title"] != title || c.buttonsOf(dest) != buttons {
		t.Fatalf("custom composition: %v", out)
	}
	info := blocks[4]["settings"].(profileJSON)
	info["icons"] = profileJSON{"started_at": false}
	for _, a := range []answer{api.do(http.MethodPost, profilePreviews, draftJSON(t, draft)), api.do(http.MethodPost, messageProfilesURL, draftJSON(t, profileJSON{"name": "Invalid", "document": doc}))} {
		profileFieldError(t, a, "/document/blocks/4/settings/icons/started_at")
	}
	delete(info, "icons")
	bad := profileJSON{"name": "Wrong markup", "document": profileJSON{"blocks": []profileJSON{
		blocks[0], {"id": "MB0000000000AH", "kind": "custom_text", "settings": profileJSON{"text": "notice", "format": "markdow"}},
	}}}
	profileFieldError(t, api.do(http.MethodPost, messageProfilesURL, draftJSON(t, bad)), "/document/blocks/1/settings/format")
	advanceAll(1200)
	notify("resolved", "resolved")
	check("resolved", 20)
	notify("firing", "firing again")
	check("firing", 0)
	if c.alertGroup(group)["reopen_count"] != float64(1) {
		t.Fatal("not the original Alert Group after Reopen")
	}
	advanceAll(1200)
	// A 429 holds the entire Connection. Target only the second Resolve
	// reply, then wait for its retry to commit before releasing the hold.
	c.fault(fakeserver.Fault{Path: "/api/v4/posts", BodyContains: resolvedReply,
		Status: http.StatusTooManyRequests, RetryAfterSeconds: 120, Times: 1})
	notify("resolved", "resolved")
	eventually(t, "delayed Resolve reply", func() bool {
		return h.count(t, resolveReplies+` AND t.state = 'pending' AND t.last_error_class = 'retry_after'`) == 1
	})
	advanceAll(121)
	check("resolved", 40)

	// A separate sample exercises the state-dependent actions and the
	// warning after manual resolution while the source Alert still fires.
	group = c.fire("controls", "Controls", map[string]string{}, map[string]string{"category": "head", "cluster": "controls"})
	title = c.alertGroup(group)["title"].(string)
	root = c.root(c.number(group))
	c.command(group, "acknowledge")
	check("acknowledged", 0)
	c.command(group, "unacknowledge")
	api.json(http.MethodPost, "/api/v1/alert-groups/"+group+"/snooze", `{"no_end":true}`, http.StatusOK)
	check("snoozed", 0)
	c.command(group, "unsnooze")
	c.command(group, "resolve")
	out = post(draft)
	if !strings.Contains(out["output"].(string), "still firing in Alertmanager") || out["required_service"] == nil {
		t.Fatalf("manual warning: %v", out)
	}
}

// A real Page and the last step of its chain protect both the Assignee
// and Unclaimed. A Route maintenance window protects its end time.
func TestMessageProfileRequiredService(t *testing.T) {
	h := Start(t, DevProcess)
	r := h.Replicas[0]
	c := &compact{mm: newMM(t, h, r)}
	api := c.api
	admin := newAgentSignedIn(t, r)
	ivan, session := pagedPerson(t, admin, r.App, "ivan")
	conn := c.connection(100)
	c.linkMattermost(session, conn, fakemattermost.IvanUsername, fakemattermost.IvanUserID)
	dest := c.destination("service", conn, fakemattermost.ChannelAlerts, nil, 100)
	team := (&routingTeams{mm: c.mm}).team("ops", []map[string]string{})
	api.json(http.MethodPost, "/api/v1/teams/"+team+"/users", `{"user_id":"`+ivan+`"}`, http.StatusCreated)
	chain := api.json(http.MethodPost, "/api/v1/escalation-chains", `{"name":"One page","owning_team_id":"`+team+
		`","steps":[{"kind":"page_people","user_ids":["`+ivan+`"],"importance":"normal"}]}`, http.StatusCreated)["id"].(string)
	var paging profileJSON
	for _, item := range api.json(http.MethodGet, "/api/v1/route-profiles", "", http.StatusOK)["items"].([]any) {
		if p := item.(profileJSON); p["id"] == "paging" {
			paging = p["policy"].(profileJSON)
		}
	}
	(&removal{mm: c.mm, paging: paging}).route("profilechain", []string{dest}, []string{chain}, nil)
	g := c.fire("pages", "Assignees", map[string]string{}, map[string]string{"cluster": "pages", "team": "profilechain"})
	c.waitAssignees(g, "ivan/ops")
	eventually(t, "Unclaimed with an Assignee", func() bool { people, unclaimed := c.assigneesOf(g); return len(people) == 1 && unclaimed })
	preview := func(group string, hidden bool) profileJSON {
		t.Helper()
		blocks := []profileJSON{{"id": "MB0000000000AA", "kind": "heading", "settings": profileJSON{}}}
		if hidden {
			blocks = append(blocks, profileJSON{"id": "MB0000000000AB", "kind": "service", "settings": profileJSON{"enabled": false}})
		}
		blocks = append(blocks, profileJSON{"id": "MB0000000000AC", "kind": "buttons", "settings": profileJSON{"enabled": false}})
		draft := profileJSON{"channel": "telegram", "language": "en", "alert_group_id": group, "document": profileJSON{"blocks": blocks}}
		return api.json(http.MethodPost, profilePreviews, draftJSON(t, draft), http.StatusOK)
	}
	for _, hidden := range []bool{true, false} {
		out := preview(g, hidden)
		if !strings.Contains(out["output"].(string), "ivan (ops)") || !strings.Contains(out["output"].(string), "Nobody has taken this") ||
			!slices.Equal(strs(out["required_service"].(profileJSON)["items"], "field"), []string{"unclaimed", "assignees"}) {
			t.Fatalf("protected service: %v", out)
		}
	}
	c.command(g, "acknowledge")
	if out := preview(g, true); out["required_service"] != nil || strings.Contains(out["output"].(string), "ivan") {
		t.Fatalf("stale assignment: %v", out)
	}
	route := c.routeOf("Maintenance", "maintenance", []string{"alertname"}, []string{dest}, "")
	now := readClock(t, r).Now.UTC().Truncate(time.Second)
	api.json(http.MethodPost, "/api/v1/maintenance-windows", draftJSON(t, profileJSON{"object": profileJSON{"type": "route", "id": route},
		"start": now, "end": now.Add(time.Hour), "urgent_passes": false}), http.StatusCreated)
	g = c.fire("window", "Window", map[string]string{}, map[string]string{"category": "maintenance", "cluster": "window"})
	if out := preview(g, false); !strings.Contains(out["output"].(string), "In a Maintenance window until") {
		t.Fatalf("missing maintenance: %v", out)
	}
}
